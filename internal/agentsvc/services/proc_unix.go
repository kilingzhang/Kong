//go:build !windows && !ios && !android

package services

import (
	"errors"
	"os/exec"
	"syscall"
	"time"

	"kong/internal/resourcediag"
)

func configureDetached(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

func shellCommand(command string) (string, []string) {
	return "/bin/sh", []string{"-c", command}
}

func processGroupID(pid int) int {
	if pgid, err := syscall.Getpgid(pid); err == nil {
		return pgid
	}
	return pid
}

func terminateDetached(pgid, pid int, grace time.Duration) error {
	target := pgid
	if target <= 1 {
		target = pid
	}
	if target <= 1 {
		return nil
	}
	_ = syscall.Kill(-target, syscall.SIGTERM)
	if grace > 0 {
		deadline := time.Now().Add(grace)
		for time.Now().Before(deadline) {
			if err := syscall.Kill(-target, 0); errors.Is(err, syscall.ESRCH) {
				return nil
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	_ = syscall.Kill(-target, syscall.SIGKILL)
	return nil
}

func processStartedAtMicros(pid int) int64 {
	table, err := resourcediag.SnapshotProcessTable(false)
	if err != nil {
		return 0
	}
	for _, entry := range table {
		if entry.PID == pid {
			return entry.Started
		}
	}
	return 0
}

func processAliveAt(pid int, startedAtMicros int64) bool {
	if pid <= 1 {
		return false
	}
	table, err := resourcediag.SnapshotProcessTable(false)
	if err != nil {
		return false
	}
	for _, entry := range table {
		if entry.PID != pid {
			continue
		}
		if startedAtMicros > 0 && entry.Started > 0 && entry.Started != startedAtMicros {
			return false
		}
		return true
	}
	return false
}
