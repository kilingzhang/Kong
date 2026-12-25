//go:build !windows && !ios && !android

package botbrowser

import (
	"io"
	"os"
	"os/exec"
	"syscall"
)

// startPiped starts the browser with a pair of pipes for the DevTools
// protocol: it reads from its file 3 and writes to its file 4.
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
	cmd = exec.Command(exe, append([]string{"--remote-debugging-pipe"}, args...)...)
	cmd.ExtraFiles = []*os.File{inR, outW}
	ownGroup(cmd)
	err = cmd.Start()
	_, _ = inR.Close(), outW.Close()
	if err != nil {
		_, _ = inW.Close(), outR.Close()
		return nil, nil, nil, err
	}
	return cmd, outR, inW, nil
}

// ownGroup lets killTree reach every process of the browser.
func ownGroup(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }

// askToQuit has the browser save its state and end.
func askToQuit(cmd *exec.Cmd) { _ = cmd.Process.Signal(syscall.SIGTERM) }

func killTree(cmd *exec.Cmd) { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
