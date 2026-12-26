// Package childproc starts other programs in a way that always ends.
//
// A program can leave another one behind that keeps its output open: Git starts
// a file watcher or a credential helper, a shell profile starts an agent, an
// updater goes on by itself. os/exec then waits for that one, also when the time
// limit has long passed and the program itself was killed. Whoever asked waits
// with it, and so does everybody behind them.
package childproc

import (
	"context"
	"errors"
	"io"
	"os/exec"
	"sync"
	"time"
)

// lingerTime is how long the output may stay open after the program ended or
// its context did. What it wrote by then has arrived long before.
const lingerTime = 2 * time.Second

// Cmd is an exec.Cmd whose Wait returns within lingerTime of the end of the
// program or of its context. A program that did its work counts as done even
// when one it left behind keeps the output open.
type Cmd struct {
	*exec.Cmd
	ctx  context.Context
	mu   sync.Mutex
	outs []io.Closer
	// ended is closed once Wait has returned.
	ended chan struct{}
	once  sync.Once
}

// Command is exec.CommandContext for a program that shows no window.
func Command(ctx context.Context, name string, args ...string) *Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = lingerTime
	hideWindow(cmd)
	return &Cmd{Cmd: cmd, ctx: ctx, ended: make(chan struct{})}
}

// StdoutPipe is that of exec.Cmd, but reading from it ends within lingerTime of
// the end of the context.
func (c *Cmd) StdoutPipe() (io.ReadCloser, error) { return c.closedInTime(c.Cmd.StdoutPipe()) }

// StderrPipe is to errors what StdoutPipe is to output.
func (c *Cmd) StderrPipe() (io.ReadCloser, error) { return c.closedInTime(c.Cmd.StderrPipe()) }

func (c *Cmd) closedInTime(out io.ReadCloser, err error) (io.ReadCloser, error) {
	if err == nil {
		c.mu.Lock()
		c.outs = append(c.outs, out)
		c.mu.Unlock()
	}
	return out, err
}

// Start is that of exec.Cmd.
func (c *Cmd) Start() error {
	if err := c.Cmd.Start(); err != nil {
		return err
	}
	c.mu.Lock()
	outs := c.outs
	c.mu.Unlock()
	if len(outs) > 0 && c.ctx.Done() != nil {
		go c.closeInTime(outs)
	}
	return nil
}

// closeInTime ends the reading of outputs once the context is over. Whoever
// reads them only calls Wait afterwards, so nothing else would.
func (c *Cmd) closeInTime(outs []io.Closer) {
	select {
	case <-c.ended:
		return
	case <-c.ctx.Done():
	}
	select {
	case <-c.ended:
	case <-time.After(lingerTime):
		for _, out := range outs {
			_ = out.Close()
		}
	}
}

// Wait is that of exec.Cmd.
func (c *Cmd) Wait() error {
	err := c.Cmd.Wait()
	c.once.Do(func() { close(c.ended) })
	if errors.Is(err, exec.ErrWaitDelay) {
		return nil // the program itself succeeded
	}
	return err
}

// Run is that of exec.Cmd.
func (c *Cmd) Run() error {
	if err := c.Start(); err != nil {
		return err
	}
	return c.Wait()
}

// Output is that of exec.Cmd.
func (c *Cmd) Output() ([]byte, error) { return done(c.Cmd.Output()) }

// CombinedOutput is that of exec.Cmd.
func (c *Cmd) CombinedOutput() ([]byte, error) { return done(c.Cmd.CombinedOutput()) }

func done(out []byte, err error) ([]byte, error) {
	if errors.Is(err, exec.ErrWaitDelay) {
		return out, nil
	}
	return out, err
}
