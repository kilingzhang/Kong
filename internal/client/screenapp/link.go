package screenapp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"
)

// closeGrace is how long a screen app has to release the remote computer and
// quit before it is killed.
const closeGrace = 6 * time.Second

// outbox writes messages in order without making the sender wait on the pipe,
// which senders on the UI thread must not do.
type outbox struct {
	mu     sync.Mutex
	queue  [][]byte
	closed bool
	wake   chan struct{}
	done   chan struct{}
}

func newOutbox(w io.WriteCloser) *outbox {
	o := &outbox{wake: make(chan struct{}, 1), done: make(chan struct{})}
	go o.run(w)
	return o
}

func (o *outbox) run(w io.WriteCloser) {
	defer close(o.done)
	defer w.Close()
	for range o.wake {
		for {
			o.mu.Lock()
			queue, closed := o.queue, o.closed
			o.queue = nil
			o.mu.Unlock()
			for _, line := range queue {
				if _, err := w.Write(line); err != nil {
					return
				}
			}
			if len(queue) == 0 {
				if closed {
					return
				}
				break
			}
		}
	}
}

func (o *outbox) put(message any) {
	line, err := json.Marshal(message)
	if err != nil {
		return
	}
	o.mu.Lock()
	if !o.closed {
		o.queue = append(o.queue, append(line, '\n'))
	}
	o.mu.Unlock()
	o.signal()
}

// close writes what is queued, then closes the pipe.
func (o *outbox) close() {
	o.mu.Lock()
	o.closed = true
	o.mu.Unlock()
	o.signal()
}

func (o *outbox) signal() {
	select {
	case o.wake <- struct{}{}:
	default:
	}
}

// readMessages hands each message of r to fn until r ends. A line that is not
// one, such as a native library's own printing, is skipped.
func readMessages[T any](r io.Reader, fn func(T)) {
	br := bufio.NewReader(r)
	for {
		line, err := br.ReadBytes('\n')
		if line = bytes.TrimSpace(line); len(line) > 0 && line[0] == '{' {
			var message T
			if json.Unmarshal(line, &message) == nil {
				fn(message)
			}
		}
		if err != nil {
			return
		}
	}
}

// Process is a running screen app, as the main app holds it.
type Process struct {
	cmd   *exec.Cmd
	out   *outbox
	exit  chan struct{}
	close sync.Once
}

// StartOptions describes the screen app to start.
type StartOptions struct {
	// Command is the program to run, with its arguments.
	Command *exec.Cmd
	// OnEvent and OnExit are called from goroutines of the Process, OnExit
	// once, after the last event.
	OnEvent func(Event)
	OnExit  func()
}

// Start runs a screen app and links to it.
func Start(o StartOptions) (*Process, error) {
	cmd := o.Command
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if cmd.Stderr == nil {
		cmd.Stderr = os.Stderr
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p := &Process{cmd: cmd, out: newOutbox(stdin), exit: make(chan struct{})}
	go func() {
		readMessages(stdout, o.OnEvent)
		_ = cmd.Wait()
		p.out.close()
		close(p.exit)
		o.OnExit()
	}()
	return p, nil
}

// PID is the screen app's process ID.
func (p *Process) PID() int { return p.cmd.Process.Pid }

// Done closes once the app has quit.
func (p *Process) Done() <-chan struct{} { return p.exit }

// Send queues a command.
func (p *Process) Send(c Command) { p.out.put(c) }

// Close asks the app to disconnect and quit, and kills one that does not.
func (p *Process) Close() {
	p.close.Do(func() {
		p.Send(Command{Kind: CommandClose})
		p.out.close()
		go func() {
			select {
			case <-p.exit:
			case <-time.After(closeGrace):
				_ = p.cmd.Process.Kill()
			}
		}()
	})
}

// Link is the screen app's end.
type Link struct {
	out      *outbox
	commands chan Command
}

// Connect takes the process's stdin and stdout for the link. Whatever else the
// app prints goes to stderr from here on.
func Connect() *Link {
	l := newLink(os.Stdin, os.Stdout)
	os.Stdout = os.Stderr
	return l
}

func newLink(r io.Reader, w io.WriteCloser) *Link {
	l := &Link{out: newOutbox(w), commands: make(chan Command, 16)}
	go func() {
		defer close(l.commands)
		readMessages(r, func(c Command) { l.commands <- c })
	}()
	return l
}

// Commands delivers what the main app asks; it closes when the main app has
// closed the link or is gone.
func (l *Link) Commands() <-chan Command { return l.commands }

// Send queues an event.
func (l *Link) Send(e Event) { l.out.put(e) }

// Close writes the queued events, waiting up to a second for them.
func (l *Link) Close() {
	l.out.close()
	select {
	case <-l.out.done:
	case <-time.After(time.Second):
	}
}
