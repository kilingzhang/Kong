//go:build (darwin || linux) && !ios && !android

package termsvc

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

var errPTYClosed = errors.New("pty: closed")

type ptyProc struct {
	master    *os.File
	cmd       *exec.Cmd
	code      int
	waitErr   error
	exited    chan struct{}
	closeOnce sync.Once
	closeErr  error
}

func startPTY(o ptyOptions) (*ptyProc, error) {
	if o.Cols <= 0 || o.Rows <= 0 {
		o.Cols, o.Rows = 80, 24
	}
	if len(o.Args) == 0 {
		o.Args = []string{o.Path}
	}
	master, slaveName, err := openMaster()
	if err != nil {
		return nil, err
	}
	slave, err := os.OpenFile(slaveName, os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		_ = master.Close()
		return nil, fmt.Errorf("pty: opening %s: %w", slaveName, err)
	}
	if err := setPTYSize(master, o.Cols, o.Rows, o.Width, o.Height); err != nil {
		_ = slave.Close()
		_ = master.Close()
		return nil, err
	}
	cmd := &exec.Cmd{
		Path:   o.Path,
		Args:   o.Args,
		Dir:    o.Dir,
		Env:    o.Env,
		Stdin:  slave,
		Stdout: slave,
		Stderr: slave,
	}
	if o.limitReport != nil {
		cmd.ExtraFiles = []*os.File{o.limitReport}
	}
	// Own session with the PTY slave as controlling terminal so job control and
	// signals reach the foreground process group.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	if err := cmd.Start(); err != nil {
		_ = slave.Close()
		_ = master.Close()
		return nil, err
	}
	_ = slave.Close()

	p := &ptyProc{
		master: master,
		cmd:    cmd,
		exited: make(chan struct{}),
	}
	go func() {
		p.code, p.waitErr = p.wait()
		close(p.exited)
	}()
	return p, nil
}

func (p *ptyProc) wait() (int, error) {
	err := p.cmd.Wait()
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		if ws, ok := exitErr.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return 128 + int(ws.Signal()), nil
		}
		return exitErr.ExitCode(), nil
	}
	return 0, err
}

func (p *ptyProc) Wait() (int, error) {
	<-p.exited
	return p.code, p.waitErr
}

// Signal is available after Wait and comes from the kernel status, independent
// of the terminal's conventional 128+signal exit code.
func (p *ptyProc) Signal() int {
	if p.cmd.ProcessState != nil {
		if status, ok := p.cmd.ProcessState.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			return int(status.Signal())
		}
	}
	return 0
}

func (p *ptyProc) Exited() <-chan struct{} { return p.exited }

func (p *ptyProc) Read(b []byte) (int, error) {
	for {
		n, err := p.master.Read(b)
		if n > 0 {
			return n, nil
		}
		if err == nil {
			return 0, nil
		}
		if errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.EINTR) {
			if werr := p.waitReadable(); werr != nil {
				if errors.Is(werr, os.ErrClosed) {
					return 0, io.EOF
				}
				return 0, werr
			}
			continue
		}
		if errors.Is(err, syscall.EIO) || errors.Is(err, os.ErrClosed) {
			err = io.EOF
		}
		return 0, err
	}
}

func (p *ptyProc) Write(b []byte) (int, error) {
	n, err := p.master.Write(b)
	if errors.Is(err, os.ErrClosed) {
		err = errPTYClosed
	}
	return n, err
}

func (p *ptyProc) Resize(cols, rows, width, height int) error {
	return setPTYSize(p.master, cols, rows, width, height)
}

func (p *ptyProc) Pid() int {
	if p.cmd == nil || p.cmd.Process == nil {
		return 0
	}
	return p.cmd.Process.Pid
}

func (p *ptyProc) Foreground() int {
	var pgrp int32
	if ioctl(p.master, syscall.TIOCGPGRP, unsafe.Pointer(&pgrp)) != nil {
		return 0
	}
	return int(pgrp)
}

func (p *ptyProc) Close() error {
	p.closeOnce.Do(func() {
		p.closeErr = p.master.Close()
	})
	return p.closeErr
}

func (p *ptyProc) Kill() error {
	if p.cmd == nil || p.cmd.Process == nil {
		return nil
	}
	if err := syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL); err == nil {
		return nil
	}
	return p.cmd.Process.Kill()
}

func setPTYSize(f *os.File, cols, rows, width, height int) error {
	ws := struct{ row, col, xpixel, ypixel uint16 }{
		clampUint16(rows),
		clampUint16(cols),
		clampUint16(width),
		clampUint16(height),
	}
	return ioctl(f, syscall.TIOCSWINSZ, unsafe.Pointer(&ws))
}

func clampUint16(v int) uint16 {
	return uint16(max(0, min(v, 0xFFFF)))
}

func ioctl(f *os.File, req uintptr, arg unsafe.Pointer) error {
	c, err := f.SyscallConn()
	if err != nil {
		return err
	}
	var errno syscall.Errno
	err = c.Control(func(fd uintptr) {
		_, _, errno = syscall.Syscall(unix.SYS_IOCTL, fd, req, uintptr(arg))
	})
	if err != nil {
		return err
	}
	if errno != 0 {
		return errno
	}
	return nil
}

// waitReadable waits until the PTY master fd becomes readable after EAGAIN without
// hitting FD_SETSIZE limits or switching os.File out of the runtime poller.
func (p *ptyProc) waitReadable() error {
	c, err := p.master.SyscallConn()
	if err != nil {
		return err
	}
	var pollErr error
	err = c.Control(func(fd uintptr) {
		pfd := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
		for {
			_, e := unix.Poll(pfd, -1)
			if e == unix.EINTR {
				continue
			}
			pollErr = e
			return
		}
	})
	if err != nil {
		return err
	}
	return pollErr
}
