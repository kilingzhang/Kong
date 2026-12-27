//go:build !ios && !android

package workflow

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"sync"
	"time"
)

// maxShellTail is how much of a command's output Kong keeps: its end.
const maxShellTail = 16 * 1024

// OSShell runs commands with the system's shell. A command has no limit on
// how long it runs; it is stopped, with everything it started, when Kong
// calls the node off or stops itself.
type OSShell struct {
	// Env gives the environment of a command; nil is Kong's own.
	Env func(ctx context.Context) []string
}

var _ Shell = OSShell{}

// Run runs a command line in dir.
func (s OSShell) Run(ctx context.Context, dir, command string) ShellResult {
	began := time.Now()
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return ShellResult{Err: "The run's folder is not there: " + dir}
	}
	name, args := shellCommand(command)
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	if s.Env != nil {
		cmd.Env = s.Env(ctx)
	}
	configureGroup(cmd)
	out := &tail{max: maxShellTail}
	cmd.Stdout, cmd.Stderr = out, out
	// Something the command left running may hold its output open: the
	// command has ended all the same.
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Start(); err != nil {
		return ShellResult{Err: "The command could not start: " + err.Error(), DurationMs: time.Since(began).Milliseconds()}
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var err error
	stopped := false
	select {
	case err = <-done:
	case <-ctx.Done():
		stopped = true
		killGroup(cmd)
		err = <-done
	}
	if errors.Is(err, exec.ErrWaitDelay) && cmd.ProcessState != nil && cmd.ProcessState.Success() {
		err = nil // it ended well; only its output was still held open
	}
	res := ShellResult{OK: err == nil && !stopped, Output: out.String(), DurationMs: time.Since(began).Milliseconds(), Stopped: stopped}
	if err != nil && !stopped {
		if _, exited := err.(*exec.ExitError); !exited {
			res.Err = err.Error()
		}
	}
	return res
}

// tail keeps the end of what is written to it.
type tail struct {
	mu  sync.Mutex
	max int
	buf []byte
	cut bool
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if over := len(t.buf) - t.max; over > 0 {
		t.buf = append(t.buf[:0], t.buf[over:]...)
		t.cut = true
	}
	return len(p), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	buf := t.buf
	// A cut may have split a character.
	for t.cut && len(buf) > 0 && buf[0]&0xC0 == 0x80 {
		buf = buf[1:]
	}
	return string(buf)
}
