package transport

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/kilingzhang/claude-sdk-go/protocol"
)

type pendingControlCall struct {
	ch chan controlCallReply
}

type controlCallReply struct {
	response json.RawMessage
	err      error
}

// Options configures a live bidirectional NDJSON transport connection.
type Options struct {
	// RequestPrefix overrides the generated control_request ID prefix (defaults to "claude-sdk-ctl-").
	RequestPrefix string
	// MaxLineBytes overrides the per-line NDJSON read limit (defaults to protocol.MaxStreamJSONLineBytes).
	MaxLineBytes int
	// OnLine handles every incoming JSON line other than matched control_response frames.
	OnLine func(line []byte)
	// OnExit runs once after the stdout loop finishes and pending control calls are failed.
	OnExit func(conn *Conn, err error)
}

// Conn manages a single persistent bidirectional stream-json Claude CLI connection.
type Conn struct {
	pipes      ProcessPipes
	stderrTail *RingTailBuffer
	reqPrefix  string
	maxLine    int

	writeMu sync.Mutex

	mu      sync.Mutex
	exited  bool
	exitErr error
	pending map[string]*pendingControlCall
	reqSeq  atomic.Int64
	doneCh  chan struct{}
	reqCtx  context.Context
	reqStop context.CancelFunc

	onLine func(line []byte)
	onExit func(conn *Conn, err error)
}

// Start launches the child process using factory (defaulting to SpawnProcessGroup when nil)
// and begins reading stderr and stdout NDJSON frames.
func Start(ctx context.Context, factory ProcessFactory, spec LaunchSpec, opts Options) (*Conn, error) {
	if factory == nil {
		factory = SpawnProcessGroup
	}
	pipes, err := factory(ctx, spec)
	if err != nil {
		return nil, err
	}
	reqPrefix := opts.RequestPrefix
	if reqPrefix == "" {
		reqPrefix = "claude-sdk-ctl-"
	}
	maxLine := opts.MaxLineBytes
	if maxLine <= 0 {
		maxLine = protocol.MaxStreamJSONLineBytes
	}
	reqCtx, reqStop := context.WithCancel(context.Background())
	c := &Conn{
		pipes:      pipes,
		stderrTail: NewRingTailBuffer(8 * 1024),
		reqPrefix:  reqPrefix,
		maxLine:    maxLine,
		pending:    make(map[string]*pendingControlCall),
		doneCh:     make(chan struct{}),
		reqCtx:     reqCtx,
		reqStop:    reqStop,
		onLine:     opts.OnLine,
		onExit:     opts.OnExit,
	}
	go c.readStderrLoop()
	go c.readStdoutLoop()
	return c, nil
}

// PID returns the spawned child process ID, or 0 for in-memory test pipes.
func (c *Conn) PID() int {
	return c.pipes.PID
}

// StderrTail returns the trimmed tail of stderr output captured so far.
func (c *Conn) StderrTail() string {
	return c.stderrTail.String()
}

// ReqContext returns a context that is canceled when the connection exits or closes.
func (c *Conn) ReqContext() context.Context {
	return c.reqCtx
}

// Done returns a channel closed once stdout reading and process Wait complete.
func (c *Conn) Done() <-chan struct{} {
	return c.doneCh
}

// ExitErr returns the recorded exit error once the connection has terminated.
func (c *Conn) ExitErr() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.exitErr
}

// Alive reports whether the child process has not yet exited.
func (c *Conn) Alive() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.exited
}

func (c *Conn) readStderrLoop() {
	if c.pipes.Stderr == nil {
		return
	}
	defer func() { _ = c.pipes.Stderr.Close() }()
	sc := bufio.NewScanner(c.pipes.Stderr)
	sc.Buffer(make([]byte, 0, 16*1024), 256*1024)
	for sc.Scan() {
		_, _ = c.stderrTail.Write([]byte(sc.Text() + "\n"))
	}
}

func (c *Conn) readStdoutLoop() {
	var exitErr error
	defer func() {
		// Fail pending control calls and announce exit before reaping the child:
		// Wait can block behind a lingering pipe writer or the OS process reaper,
		// which would leave callers waiting on responses that can never arrive.
		notifyErr, ownsExitErr := c.failAllPending(exitErr)
		close(c.doneCh)
		if c.onExit != nil {
			c.onExit(c, notifyErr)
		}
		c.reapPipes(ownsExitErr)
	}()

	if c.pipes.Stdout == nil {
		exitErr = io.EOF
		return
	}
	reader := bufio.NewReaderSize(c.pipes.Stdout, 64*1024)
	for {
		lineBytes, err := ReadBoundedNDJSONLine(reader, c.maxLine)
		trimmed := bytes.TrimSpace(lineBytes)
		if len(trimmed) > 0 {
			c.dispatchStdoutLine(trimmed)
		}
		if err != nil {
			exitErr = err
			return
		}
	}
}

func (c *Conn) dispatchStdoutLine(line []byte) {
	if line[0] != '{' {
		return
	}
	var head struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(line, &head) != nil {
		return
	}
	if head.Type == "control_response" {
		var env protocol.ControlResponseEnvelope
		if json.Unmarshal(line, &env) == nil && env.Response.RequestID != "" {
			c.mu.Lock()
			pend := c.pending[env.Response.RequestID]
			delete(c.pending, env.Response.RequestID)
			c.mu.Unlock()
			if pend != nil {
				if env.Response.Subtype == "error" {
					msg := strings.TrimSpace(env.Response.Error)
					if msg == "" {
						msg = "claude control request failed"
					}
					pend.ch <- controlCallReply{err: errors.New(msg)}
				} else {
					pend.ch <- controlCallReply{response: env.Response.Response}
				}
			}
			return
		}
	}
	if c.onLine != nil {
		c.onLine(line)
	}
}

// WriteJSON marshals msg as a single NDJSON line and writes it synchronously to stdin.
func (c *Conn) WriteJSON(msg any) error {
	raw, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.pipes.Stdin == nil {
		return io.ErrClosedPipe
	}
	_, err = c.pipes.Stdin.Write(raw)
	return err
}

// SendControlRequest sends a bidirectional `control_request` and waits for its matching `control_response`.
func (c *Conn) SendControlRequest(ctx context.Context, request map[string]any) (json.RawMessage, error) {
	reqID := fmt.Sprintf("%s%d", c.reqPrefix, c.reqSeq.Add(1))
	pend := &pendingControlCall{ch: make(chan controlCallReply, 1)}

	c.mu.Lock()
	if c.exited {
		err := c.exitErr
		c.mu.Unlock()
		if err == nil {
			err = errors.New("claude process exited")
		}
		return nil, err
	}
	c.pending[reqID] = pend
	c.mu.Unlock()

	err := c.WriteJSON(map[string]any{
		"type":       "control_request",
		"request_id": reqID,
		"request":    request,
	})
	if err != nil {
		c.mu.Lock()
		delete(c.pending, reqID)
		c.mu.Unlock()
		return nil, err
	}

	select {
	case rep := <-pend.ch:
		return rep.response, rep.err
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, reqID)
		c.mu.Unlock()
		return nil, ctx.Err()
	}
}

// SendControlResponse replies to an incoming CLI-initiated `control_request`.
func (c *Conn) SendControlResponse(requestID string, response any, errMsg string) error {
	payload := map[string]any{
		"request_id": requestID,
	}
	if errMsg != "" {
		payload["subtype"] = "error"
		payload["error"] = errMsg
	} else {
		payload["subtype"] = "success"
		payload["response"] = response
	}
	return c.WriteJSON(map[string]any{
		"type":     "control_response",
		"response": payload,
	})
}

func (c *Conn) failAllPending(err error) (error, bool) {
	if err == nil || errors.Is(err, io.EOF) {
		tail := c.stderrTail.String()
		if tail != "" {
			err = fmt.Errorf("claude process exited: %s", tail)
		} else {
			err = errors.New("claude process exited")
		}
	}
	c.mu.Lock()
	c.exited = true
	ownsExitErr := c.exitErr == nil
	if ownsExitErr {
		c.exitErr = err
	}
	pending := c.pending
	c.pending = make(map[string]*pendingControlCall)
	c.mu.Unlock()

	c.reqStop()
	for _, pend := range pending {
		pend.ch <- controlCallReply{err: err}
	}
	return err, ownsExitErr
}

// reapPipes waits for the child process after teardown has already been
// announced. It runs in its own goroutine so a blocked Wait cannot delay
// pending calls, and records the eventual process status when it owns the
// recorded exit error.
func (c *Conn) reapPipes(ownsExitErr bool) {
	if c.pipes.Wait == nil {
		return
	}
	go func() {
		waitErr := c.pipes.Wait()
		if waitErr == nil {
			return
		}
		c.mu.Lock()
		if ownsExitErr {
			err := error(waitErr)
			if tail := c.stderrTail.String(); tail != "" {
				err = fmt.Errorf("%w (%s)", waitErr, tail)
			}
			c.exitErr = err
		}
		c.mu.Unlock()
	}()
}

// Close closes stdin, waits briefly for graceful exit, then tears down the child process group.
func (c *Conn) Close() error {
	c.mu.Lock()
	alreadyExited := c.exited
	c.mu.Unlock()

	c.reqStop()
	// TryLock keeps Close from deadlocking behind a writer stuck in Stdin.Write.
	// When a write is in progress we skip closing stdin and rely on the kill
	// path below to unblock the writer and tear the process down.
	if c.writeMu.TryLock() {
		if c.pipes.Stdin != nil {
			_ = c.pipes.Stdin.Close()
		}
		c.writeMu.Unlock()
	}

	if !alreadyExited {
		select {
		case <-c.doneCh:
			if c.pipes.Kill != nil {
				_ = c.pipes.Kill()
			}
			return nil
		case <-time.After(300 * time.Millisecond):
		}
	}
	if c.pipes.Kill != nil {
		_ = c.pipes.Kill()
	}
	select {
	case <-c.doneCh:
	case <-time.After(2 * time.Second):
	}
	return nil
}

// ReadBoundedNDJSONLine reads one line from r, rejecting lines longer than maxBytes.
func ReadBoundedNDJSONLine(r *bufio.Reader, maxBytes int) ([]byte, error) {
	var buf []byte
	for {
		frag, isPrefix, err := r.ReadLine()
		if len(frag) > 0 {
			if len(buf)+len(frag) > maxBytes {
				return nil, errors.New("claude stream-json line exceeded 16 MiB limit")
			}
			buf = append(buf, frag...)
		}
		if !isPrefix || err != nil {
			return buf, err
		}
	}
}

// RingTailBuffer retains the most recent max bytes written to it, safe for concurrent reads.
type RingTailBuffer struct {
	mu  sync.Mutex
	max int
	buf []byte
}

// NewRingTailBuffer allocates a RingTailBuffer keeping up to maxBytes (default 8 KiB).
func NewRingTailBuffer(maxBytes int) *RingTailBuffer {
	if maxBytes <= 0 {
		maxBytes = 8192
	}
	return &RingTailBuffer{max: maxBytes}
}

func (b *RingTailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf = append(b.buf, p...)
	if len(b.buf) > b.max {
		b.buf = append([]byte(nil), b.buf[len(b.buf)-b.max:]...)
	}
	return len(p), nil
}

func (b *RingTailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.TrimSpace(string(b.buf))
}
