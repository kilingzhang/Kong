//go:build !ios && !android

package services

import (
	"io"
	"os"
	"os/exec"
	"time"
)

type execCmd struct {
	cmd     *exec.Cmd
	pid     int
	pgid    int
	state   *os.ProcessState
	waitErr error
}

func newDetachedCommand(command, cwd string, env []string, out io.Writer) (*execCmd, error) {
	shell, args := shellCommand(command)
	cmd := exec.Command(shell, args...)
	cmd.Dir = cwd
	cmd.Env = env
	cmd.Stdout = out
	cmd.Stderr = out
	cmd.Stdin = nil
	configureDetached(cmd)
	return &execCmd{cmd: cmd}, nil
}

func (c *execCmd) Start() error {
	if err := c.cmd.Start(); err != nil {
		return err
	}
	c.pid = c.cmd.Process.Pid
	c.pgid = processGroupID(c.pid)
	return nil
}

func (c *execCmd) PID() int { return c.pid }

func (c *execCmd) PGID() int {
	if c.pgid > 0 {
		return c.pgid
	}
	return c.pid
}

func (c *execCmd) Wait() error {
	c.waitErr = c.cmd.Wait()
	c.state = c.cmd.ProcessState
	return c.waitErr
}

func (c *execCmd) ProcessState() *os.ProcessState { return c.state }

func (c *execCmd) Terminate(grace time.Duration) error {
	return terminateDetached(c.PGID(), c.PID(), grace)
}

func (c *execCmd) Kill(force bool) error {
	grace := time.Duration(0)
	if !force {
		grace = stopGrace
	}
	return terminateDetached(c.PGID(), c.PID(), grace)
}
