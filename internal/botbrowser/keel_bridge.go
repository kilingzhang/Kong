//go:build !ios && !android

package botbrowser

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"kong/internal/childproc"
)

// Keel says where the user's Keel is, a browser people and agents share. It
// opens a socket for agents, to which every line is a question or an answer.
type Keel struct {
	// Bridge is the file in which a running Keel names its socket.
	Bridge string
	// Installed reports whether there is a Keel to open.
	Installed func() bool
	// Open starts it without bringing it to the front.
	Open func(ctx context.Context) error
}

// UsersKeel is the Keel of the user, with everything they are signed in to.
// It is nil on systems Keel does not run on.
func UsersKeel() *Keel {
	home, err := os.UserHomeDir()
	if runtime.GOOS != "darwin" || err != nil {
		return nil
	}
	app := func() string {
		for _, dir := range []string{"/Applications", filepath.Join(home, "Applications")} {
			path := filepath.Join(dir, "Keel.app")
			if info, err := os.Stat(path); err == nil && info.IsDir() {
				return path
			}
		}
		return ""
	}
	return &Keel{
		Bridge:    filepath.Join(home, ".config", "keel", "automation", "agent-bridge.json"),
		Installed: func() bool { return app() != "" },
		Open: func(ctx context.Context) error {
			return childproc.Command(ctx, "/usr/bin/open", "-g", app()).Run()
		},
	}
}

var errKeelClosed = errors.New("the user's browser Keel is not open")

// dial connects to a running Keel.
func (k *Keel) dial(ctx context.Context) (c net.Conn, pid int, err error) {
	raw, err := os.ReadFile(k.Bridge)
	if err != nil {
		return nil, 0, errKeelClosed
	}
	var at struct {
		Socket string `json:"socketPath"`
		PID    int    `json:"pid"`
	}
	if json.Unmarshal(raw, &at) != nil || at.Socket == "" {
		return nil, 0, errKeelClosed
	}
	var d net.Dialer
	if c, err = d.DialContext(ctx, "unix", at.Socket); err != nil {
		return nil, 0, errKeelClosed
	}
	return c, at.PID, nil
}

// connect is dial, opening Keel first when it is closed.
func (k *Keel) connect(ctx context.Context) (net.Conn, int, error) {
	c, pid, err := k.dial(ctx)
	if err == nil {
		return c, pid, nil
	}
	if err := k.Open(ctx); err != nil {
		return nil, 0, errors.New("the user's browser Keel could not be opened")
	}
	for {
		select {
		case <-ctx.Done():
			return nil, 0, errors.New("the user's browser Keel did not answer. Ask the user to open it")
		case <-time.After(200 * time.Millisecond):
		}
		if c, pid, err = k.dial(ctx); err == nil {
			return c, pid, nil
		}
	}
}

// keelError is a refusal of Keel.
type keelError struct{ code, text string }

func (e *keelError) Error() string {
	if e.text == "" {
		return e.code
	}
	return e.text
}

// keelUserHasIt is the code for a Space the user controls.
const keelUserHasIt = "EGO_TASK_SPACE_USER_IN_CONTROL"

func refused(err error, code string) bool {
	var e *keelError
	return errors.As(err, &e) && e.code == code
}

// keelReply is a line from Keel: an answer, or an event without an ID.
type keelReply struct {
	ID     int64           `json:"id"`
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result"`
	Error  string          `json:"error"`
	Code   string          `json:"error_code"`
	Event  string          `json:"event"`
	Data   json.RawMessage `json:"data"`
}

// keelConn is a connection to Keel's socket.
type keelConn struct {
	c       net.Conn
	onEvent func(event string, data json.RawMessage)
	wmu     sync.Mutex

	mu      sync.Mutex
	next    int64
	waiting map[int64]chan keelReply
	done    chan struct{}
}

func newKeelConn(c net.Conn, onEvent func(string, json.RawMessage)) *keelConn {
	k := &keelConn{c: c, onEvent: onEvent, waiting: map[int64]chan keelReply{}, done: make(chan struct{})}
	go k.read()
	return k
}

func (k *keelConn) read() {
	defer func() {
		_ = k.c.Close()
		close(k.done)
	}()
	r := bufio.NewReaderSize(k.c, 1<<16)
	for {
		line, err := r.ReadBytes('\n')
		if err != nil {
			return
		}
		var got keelReply
		if json.Unmarshal(line, &got) != nil {
			continue
		}
		if got.Event != "" {
			k.onEvent(got.Event, got.Data)
			continue
		}
		k.mu.Lock()
		ch := k.waiting[got.ID]
		delete(k.waiting, got.ID)
		k.mu.Unlock()
		if ch != nil {
			ch <- got
		}
	}
}

// ask sends a question and returns how to wait for its answer.
func (k *keelConn) ask(method string, params map[string]any) func(ctx context.Context, out any) error {
	ch := make(chan keelReply, 1)
	k.mu.Lock()
	k.next++
	id := k.next
	k.waiting[id] = ch
	k.mu.Unlock()
	line, err := json.Marshal(map[string]any{"id": id, "method": method, "params": params})
	if err == nil {
		k.wmu.Lock()
		_, err = k.c.Write(append(line, '\n'))
		k.wmu.Unlock()
	}
	forget := func() {
		k.mu.Lock()
		delete(k.waiting, id)
		k.mu.Unlock()
	}
	return func(ctx context.Context, out any) error {
		if err != nil {
			forget()
			return errGone
		}
		select {
		case got := <-ch:
			if !got.OK {
				return &keelError{code: got.Code, text: got.Error}
			}
			if out == nil {
				return nil
			}
			return json.Unmarshal(got.Result, out)
		case <-k.done:
			forget()
			return errGone
		case <-ctx.Done():
			forget()
			return ctx.Err()
		}
	}
}

func (k *keelConn) call(ctx context.Context, method string, params map[string]any, out any) error {
	return k.ask(method, params)(ctx, out)
}
