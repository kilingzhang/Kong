//go:build windows

package botbrowser

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"syscall"
)

// startPiped starts the browser with a pair of pipes for the DevTools
// protocol, whose handles it inherits.
func startPiped(exe string, args []string) (cmd *exec.Cmd, r io.ReadCloser, w io.WriteCloser, err error) {
	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, nil, nil, err
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		_, _ = inR.Close(), inW.Close()
		return nil, nil, nil, err
	}
	fail := func(err error) (*exec.Cmd, io.ReadCloser, io.WriteCloser, error) {
		for _, f := range []*os.File{inR, inW, outR, outW} {
			_ = f.Close()
		}
		return nil, nil, nil, err
	}
	handles := []syscall.Handle{syscall.Handle(inR.Fd()), syscall.Handle(outW.Fd())}
	for _, h := range handles {
		if err := syscall.SetHandleInformation(h, syscall.HANDLE_FLAG_INHERIT, 1); err != nil {
			return fail(err)
		}
	}
	pipes := fmt.Sprintf("--remote-debugging-io-pipes=%d,%d", handles[0], handles[1])
	cmd = exec.Command(exe, append([]string{"--remote-debugging-pipe", pipes}, args...)...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, AdditionalInheritedHandles: handles}
	if err := cmd.Start(); err != nil {
		return fail(err)
	}
	_, _ = inR.Close(), outW.Close()
	return cmd, outR, inW, nil
}

// ownGroup has nothing to do: killTree ends the browser by its own process.
func ownGroup(*exec.Cmd) {}

// askToQuit has the browser save its state and end, as closing its windows does.
func askToQuit(cmd *exec.Cmd) {
	quit := exec.Command("taskkill", "/PID", strconv.Itoa(cmd.Process.Pid))
	quit.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	_ = quit.Run()
}

// killTree ends the browser. Its own processes follow when it is gone.
func killTree(cmd *exec.Cmd) { _ = cmd.Process.Kill() }
