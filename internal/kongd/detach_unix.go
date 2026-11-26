//go:build unix && !ios && !android

package kongd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"syscall"
	"time"
)

type fileLock struct {
	f *os.File
}

// acquireFileLock waits for the start lock without blocking forever. A stale
// holder must not stall the app's automatic server restart indefinitely.
func acquireFileLock(ctx context.Context, path string) (*fileLock, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		f.Close()
		return nil, err
	}
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return &fileLock{f: f}, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EAGAIN) {
			f.Close()
			return nil, err
		}
		select {
		case <-ctx.Done():
			f.Close()
			return nil, fmt.Errorf("acquire start lock: %w", ctx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (l *fileLock) Close() error {
	if l == nil || l.f == nil {
		return nil
	}
	_ = syscall.Flock(int(l.f.Fd()), syscall.LOCK_UN)
	err := l.f.Close()
	l.f = nil
	return err
}

func createFIFO(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	_ = os.Remove(path)
	return syscall.Mkfifo(path, 0600)
}

func detachSpawn(job launchdJob) error {
	if len(job.ProgramArguments) == 0 {
		return fmt.Errorf("missing server executable")
	}
	if job.StandardOutPath != "" {
		if err := os.MkdirAll(filepath.Dir(job.StandardOutPath), 0700); err != nil {
			return err
		}
	}
	var outFile *os.File
	if job.StandardOutPath != "" {
		f, err := os.OpenFile(job.StandardOutPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
		if err != nil {
			return err
		}
		outFile = f
		defer outFile.Close()
	}

	devNull, err := os.Open(os.DevNull)
	if err != nil {
		return err
	}
	defer devNull.Close()

	cmd := exec.Command(job.ProgramArguments[0], job.ProgramArguments[1:]...)
	cmd.Dir = job.WorkingDirectory
	cmd.Stdin = devNull
	if outFile != nil {
		cmd.Stdout = outFile
		cmd.Stderr = outFile
	}
	env := os.Environ()
	if len(job.EnvironmentVariables) > 0 {
		keys := make([]string, 0, len(job.EnvironmentVariables))
		for k := range job.EnvironmentVariables {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			env = append(env, k+"="+job.EnvironmentVariables[k])
		}
	}
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}

func terminateProcess(pid int) {
	if pid <= 0 {
		return
	}
	if p, err := os.FindProcess(pid); err == nil && p != nil {
		_ = p.Signal(syscall.SIGTERM)
	}
}

func setExtProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func signalExtProcessGroup(pid int) {
	if pid <= 1 || pid == os.Getpid() {
		return
	}
	if pgid, err := syscall.Getpgid(pid); err == nil && pgid > 1 && pgid != os.Getpid() && pgid != syscall.Getpgrp() {
		_ = syscall.Kill(-pgid, syscall.SIGTERM)
	}
	_ = syscall.Kill(pid, syscall.SIGTERM)
}

func killExtProcessGroup(pid int) {
	if pid <= 1 || pid == os.Getpid() {
		return
	}
	if pgid, err := syscall.Getpgid(pid); err == nil && pgid > 1 && pgid != os.Getpid() && pgid != syscall.Getpgrp() {
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
}

func checkSafeUnixSocketDir(dir string) bool {
	st, err := os.Lstat(dir)
	if err != nil {
		return true
	}
	if !st.IsDir() || st.Mode().Perm()&0o022 != 0 {
		return false
	}
	if stat, ok := st.Sys().(*syscall.Stat_t); ok {
		return int(stat.Uid) == os.Getuid()
	}
	return true
}
