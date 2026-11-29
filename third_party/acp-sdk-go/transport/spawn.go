package transport

import (
	"context"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
)

// SpawnSpec describes launching one ACP stdio backend process.
type SpawnSpec struct {
	Backend        string
	ExecutablePath string
	Args           []string
	Dir            string
	Env            []string
}

// StdioPipes abstracts an ACP child process or an in-memory test transport.
type StdioPipes struct {
	PID           int
	Stdin         io.WriteCloser
	Stdout        io.ReadCloser
	Stderr        io.ReadCloser
	ServerVersion string
	Wait          func() error
	Kill          func() error
}

// Factory overrides subprocess creation in tests or custom hosts.
type Factory func(ctx context.Context, spec SpawnSpec) (StdioPipes, error)

// groupWatchScript uses a parent-owned pipe on fd 3 so the child process group
// tears itself down (SIGTERM -> 5s -> SIGKILL) if the parent dies unexpectedly.
const groupWatchScript = `{ trap '' TERM; read -r _ <&3; kill -TERM 0; sleep 5; kill -KILL 0; } </dev/null >/dev/null 2>&1 &
cd -P -- "$1" || exit 125
shift
exec "$@" 3<&-`

// SpawnProcessGroup starts spec in its own process group (with fd-3 parent-death watchdog
// on POSIX systems when /bin/sh is available) and returns stdio pipes plus Wait and Kill hooks.
func SpawnProcessGroup(_ context.Context, spec SpawnSpec) (StdioPipes, error) {
	useWatchdog := runtime.GOOS != "windows"
	if useWatchdog {
		if _, err := os.Stat("/bin/sh"); err != nil {
			useWatchdog = false
		}
	}

	var (
		cmd        *exec.Cmd
		watchRead  *os.File
		watchWrite *os.File
	)
	if useWatchdog {
		var err error
		watchRead, watchWrite, err = os.Pipe()
		if err != nil {
			useWatchdog = false
		} else {
			cwd := strings.TrimSpace(spec.Dir)
			if cwd == "" {
				cwd = "."
			} else if !strings.HasPrefix(cwd, "/") && !strings.HasPrefix(cwd, "./") && !strings.HasPrefix(cwd, "../") {
				cwd = "./" + cwd
			}
			shArgs := make([]string, 0, len(spec.Args)+4)
			shArgs = append(shArgs, "-c", groupWatchScript, "acp-sdk", cwd, spec.ExecutablePath)
			shArgs = append(shArgs, spec.Args...)
			cmd = exec.Command("/bin/sh", shArgs...)
			cmd.ExtraFiles = []*os.File{watchRead}
		}
	}
	if !useWatchdog {
		cmd = exec.Command(spec.ExecutablePath, spec.Args...)
		if strings.TrimSpace(spec.Dir) != "" {
			cmd.Dir = spec.Dir
		}
	}
	if len(spec.Env) > 0 {
		cmd.Env = spec.Env
	} else {
		cmd.Env = os.Environ()
	}
	setProcessGroup(cmd)

	closeWatchPipes := func() {
		if watchRead != nil {
			_ = watchRead.Close()
			watchRead = nil
		}
		if watchWrite != nil {
			_ = watchWrite.Close()
			watchWrite = nil
		}
	}

	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		closeWatchPipes()
		return StdioPipes{}, err
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdinPipe.Close()
		closeWatchPipes()
		return StdioPipes{}, err
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		_ = stdinPipe.Close()
		_ = stdoutPipe.Close()
		closeWatchPipes()
		return StdioPipes{}, err
	}
	if err := cmd.Start(); err != nil {
		_ = stdinPipe.Close()
		_ = stdoutPipe.Close()
		_ = stderrPipe.Close()
		closeWatchPipes()
		return StdioPipes{}, err
	}
	if watchRead != nil {
		_ = watchRead.Close()
		watchRead = nil
	}

	pid := cmd.Process.Pid
	var killOnce sync.Once
	var killErr error
	killGroup := func() error {
		killOnce.Do(func() {
			if watchWrite != nil {
				_ = watchWrite.Close()
				watchWrite = nil
			}
			killErr = KillProcessGroupTree(pid)
		})
		return killErr
	}
	waitFn := func() error {
		err := cmd.Wait()
		if watchWrite != nil {
			_ = watchWrite.Close()
			watchWrite = nil
		}
		return err
	}

	return StdioPipes{
		PID:    pid,
		Stdin:  stdinPipe,
		Stdout: stdoutPipe,
		Stderr: stderrPipe,
		Wait:   waitFn,
		Kill:   killGroup,
	}, nil
}
