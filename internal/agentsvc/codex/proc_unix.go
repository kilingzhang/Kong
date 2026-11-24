//go:build !windows && !ios && !android

package codex

import (
	"context"
	"os/exec"
	"syscall"
	"time"
)

func defaultKillProcess(pid int, sig syscall.Signal) error {
	return syscall.Kill(pid, sig)
}

// SampleProcessTable executes a single batched `ps -axo pid=,ppid=,comm=` command to snapshot active processes.
func SampleProcessTable(ctx context.Context) ([]ProcessEntry, error) {
	sampleCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(sampleCtx, "ps", "-axo", "pid=,ppid=,comm=").Output()
	if err != nil {
		return nil, err
	}
	return ParseProcessTable(string(out)), nil
}
