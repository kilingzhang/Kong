//go:build !ios && !android

package kongd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/agentsvc/steplock"
	"kong/internal/childproc"
	"kong/internal/fdlimit"
	"kong/internal/kongproto"
)

// runRemoteExec starts one child process without a TTY, captures both output
// streams up to the per-stream cap and waits for it to exit or time out. A
// timed-out run comes back with TimedOut set and no error; every other failure
// to start or wait comes back as an error.
func runRemoteExec(ctx context.Context, resolved kongproto.ResolvedRemoteExec, baseEnv []string, lock *steplock.Lock) (kongproto.RemoteExecOutput, error) {
	out := kongproto.RemoteExecOutput{ExitCode: -1}
	env := applyRemoteExecEnv(baseEnv, resolved.Env)
	program, args, err := remoteExecInvocation(resolved, env)
	if err != nil {
		return out, err
	}
	if lock != nil {
		if program, args, err = lock.Wrap(steplock.Agent{}, program, args); err != nil {
			return out, err
		}
		env = applyRemoteExecEnv(env, lock.Env())
	}
	dir := resolved.Cwd
	if dir == "" {
		if home, homeErr := os.UserHomeDir(); homeErr == nil {
			dir = home
		}
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := childproc.Command(runCtx, program, args...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.Stdin = strings.NewReader(resolved.Stdin)
	stdout := &remoteExecLimitedBuffer{limit: resolved.MaxOutputBytes}
	stderr := &remoteExecLimitedBuffer{limit: resolved.MaxOutputBytes}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	configureRemoteExecProcess(cmd)

	started := time.Now()
	// Commands from other devices are how a computer without files left is
	// looked into, so they may use the ones held back.
	if err := fdlimit.WithSpare(cmd.Start); err != nil {
		return out, fmt.Errorf("start command: %w", err)
	}
	timedOut := make(chan struct{})
	timer := time.AfterFunc(resolved.Timeout, func() {
		close(timedOut)
		cancel()
	})
	defer timer.Stop()

	waitErr := cmd.Wait()
	out.DurationMs = time.Since(started).Milliseconds()
	out.Stdout = strings.ToValidUTF8(stdout.String(), "\uFFFD")
	out.Stderr = strings.ToValidUTF8(stderr.String(), "\uFFFD")
	out.Truncated = stdout.Overflowed() || stderr.Overflowed()
	select {
	case <-timedOut:
		out.TimedOut = true
		return out, nil
	default:
	}
	if cmd.ProcessState == nil {
		if waitErr != nil {
			return out, fmt.Errorf("wait for command: %w", waitErr)
		}
		return out, errors.New("command finished without a process state")
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	remoteExecApplyExitState(cmd.ProcessState, &out)
	if waitErr != nil {
		var exitErr *exec.ExitError
		if !errors.As(waitErr, &exitErr) {
			return out, fmt.Errorf("wait for command: %w", waitErr)
		}
	}
	return out, nil
}

// configureRemoteExecProcess isolates the child in its own process group and
// makes a context cancellation kill that whole group, so a timed-out run does
// not leave background children of the command running.
func configureRemoteExecProcess(cmd *childproc.Cmd) {
	agentsvc.SetProcessGroup(cmd.Cmd)
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return agentsvc.KillProcessGroup(cmd.Process.Pid, 0)
	}
}

// remoteExecApplyExitState copies the exit status. A process ended by a signal
// gets the conventional 128+signal code that shells report for it.
func remoteExecApplyExitState(state *os.ProcessState, out *kongproto.RemoteExecOutput) {
	out.ExitCode = state.ExitCode()
	if out.ExitCode >= 0 {
		return
	}
	signaled, ok := state.Sys().(interface {
		Signaled() bool
		Signal() syscall.Signal
	})
	if !ok || !signaled.Signaled() {
		return
	}
	out.Signaled = true
	out.ExitCode = 128 + int(signaled.Signal())
}

func remoteExecInvocation(resolved kongproto.ResolvedRemoteExec, env []string) (string, []string, error) {
	if resolved.Shell == "" {
		program, err := remoteExecResolveProgram(resolved.Command[0], env)
		if err != nil {
			return "", nil, err
		}
		return program, resolved.Command[1:], nil
	}
	shellName := resolved.Shell
	if shellName == kongproto.RemoteExecDefaultShell {
		shellName = remoteExecDefaultShell()
	}
	shell, err := remoteExecResolveProgram(shellName, env)
	if err != nil {
		return "", nil, err
	}
	return shell, []string{remoteExecShellFlag(shellName), resolved.Command[0]}, nil
}

// remoteExecDefaultShell picks the shell a user on this device expects for a
// script: the login shell on Unix and cmd.exe on Windows.
func remoteExecDefaultShell() string {
	if runtime.GOOS == "windows" {
		if comspec := strings.TrimSpace(os.Getenv("ComSpec")); comspec != "" {
			return comspec
		}
		return "cmd.exe"
	}
	if shell := strings.TrimSpace(os.Getenv("SHELL")); strings.HasPrefix(shell, "/") && agentsvc.IsExecutableRegularFile(shell) {
		return shell
	}
	return "/bin/sh"
}

// remoteExecShellFlag picks the "run this script text" switch from the shell
// name, so cmd, PowerShell and POSIX shells all take one script element.
func remoteExecShellFlag(shellName string) string {
	base := strings.TrimSpace(shellName)
	// Both separators are honored so a Windows style path is understood on
	// every platform that evaluates it.
	if idx := strings.LastIndexAny(base, `/\`); idx >= 0 {
		base = base[idx+1:]
	}
	base = strings.TrimSuffix(strings.ToLower(base), ".exe")
	switch base {
	case "cmd":
		return "/C"
	case "powershell", "pwsh":
		return "-Command"
	default:
		return "-c"
	}
}

// remoteExecResolveProgram resolves a bare program name against the PATH of the
// child environment. The daemon may run under launchd with a minimal PATH, so
// os/exec would otherwise miss tools that a login shell can find.
func remoteExecResolveProgram(program string, env []string) (string, error) {
	if strings.ContainsAny(program, `/\`) {
		return program, nil
	}
	for _, dir := range agentsvc.SplitPathList(remoteExecEnvValue(env, "PATH")) {
		if !filepath.IsAbs(dir) {
			continue
		}
		for _, name := range remoteExecProgramNames(program) {
			candidate := filepath.Join(dir, name)
			if agentsvc.IsExecutableRegularFile(candidate) {
				return candidate, nil
			}
		}
	}
	return "", fmt.Errorf("%q was not found in PATH on the target device", program)
}

func remoteExecProgramNames(program string) []string {
	if runtime.GOOS != "windows" {
		return []string{program}
	}
	switch strings.ToLower(filepath.Ext(program)) {
	case ".exe", ".cmd", ".bat", ".com":
		return []string{program}
	default:
		return []string{program, program + ".exe", program + ".cmd", program + ".bat", program + ".com"}
	}
}

func remoteExecEnvValue(env []string, key string) string {
	for _, entry := range env {
		if name, value, ok := strings.Cut(entry, "="); ok && remoteExecEnvKeysEqual(name, key) {
			return value
		}
	}
	return ""
}

func remoteExecEnvKeysEqual(left, right string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(left, right)
	}
	return left == right
}

func applyRemoteExecEnv(base []string, overrides map[string]string) []string {
	if len(overrides) == 0 {
		return base
	}
	env := base
	keys := make([]string, 0, len(overrides))
	for key := range overrides {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		env = agentsvc.ReplaceOrSetEnv(env, key, overrides[key])
	}
	return env
}

// remoteExecLimitedBuffer keeps the first limit bytes and only counts the rest,
// so a chatty child can never block on a full capture buffer.
type remoteExecLimitedBuffer struct {
	mu       sync.Mutex
	buf      bytes.Buffer
	limit    int
	overflow int64
}

func (b *remoteExecLimitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	remaining := b.limit - b.buf.Len()
	switch {
	case remaining <= 0:
		b.overflow += int64(len(p))
	case len(p) <= remaining:
		b.buf.Write(p)
	default:
		b.buf.Write(p[:remaining])
		b.overflow += int64(len(p) - remaining)
	}
	b.mu.Unlock()
	return len(p), nil
}

func (b *remoteExecLimitedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *remoteExecLimitedBuffer) Overflowed() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.overflow > 0
}
