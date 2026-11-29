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

// LaunchSpec describes how to spawn one persistent bidirectional Claude CLI process.
type LaunchSpec struct {
	ExecutablePath          string
	Args                    []string
	Dir                     string
	Env                     []string
	RequestedPermissionMode string
}

// ProcessPipes abstracts a spawned child process or an in-memory NDJSON test double.
type ProcessPipes struct {
	PID    int
	Stdin  io.WriteCloser
	Stdout io.ReadCloser
	Stderr io.ReadCloser
	Wait   func() error
	Kill   func() error
}

// ProcessFactory overrides subprocess creation in tests or custom hosts.
type ProcessFactory func(ctx context.Context, spec LaunchSpec) (ProcessPipes, error)

// groupWatchScript uses a parent-owned pipe on fd 3 so the child process group
// tears itself down (SIGTERM -> 5s -> SIGKILL) if the parent dies unexpectedly.
const groupWatchScript = `{ trap '' TERM; read -r _ <&3; kill -TERM 0; sleep 5; kill -KILL 0; } </dev/null >/dev/null 2>&1 &
cd -P -- "$1" || exit 125
shift
exec "$@" 3<&-`

// SpawnProcessGroup starts spec in its own process group (with fd-3 parent-death watchdog
// on POSIX systems when /bin/sh is available) and returns handles for stdio, Wait, and Kill.
func SpawnProcessGroup(_ context.Context, spec LaunchSpec) (ProcessPipes, error) {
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
			shArgs = append(shArgs, "-c", groupWatchScript, "claude-sdk", cwd, spec.ExecutablePath)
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
	cmd.Env = spec.Env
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
		return ProcessPipes{}, err
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdinPipe.Close()
		closeWatchPipes()
		return ProcessPipes{}, err
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		_ = stdinPipe.Close()
		_ = stdoutPipe.Close()
		closeWatchPipes()
		return ProcessPipes{}, err
	}
	if err := cmd.Start(); err != nil {
		_ = stdinPipe.Close()
		_ = stdoutPipe.Close()
		_ = stderrPipe.Close()
		closeWatchPipes()
		return ProcessPipes{}, err
	}
	if watchRead != nil {
		_ = watchRead.Close()
		watchRead = nil
	}

	pid := cmd.Process.Pid
	var killOnce sync.Once
	killGroup := func() error {
		killOnce.Do(func() {
			if watchWrite != nil {
				_ = watchWrite.Close()
				watchWrite = nil
			}
			KillProcessGroupTree(pid)
		})
		return nil
	}
	waitFn := func() error {
		err := cmd.Wait()
		if watchWrite != nil {
			_ = watchWrite.Close()
			watchWrite = nil
		}
		return err
	}

	return ProcessPipes{
		PID:    pid,
		Stdin:  stdinPipe,
		Stdout: stdoutPipe,
		Stderr: stderrPipe,
		Wait:   waitFn,
		Kill:   killGroup,
	}, nil
}
