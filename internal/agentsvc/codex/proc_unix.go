//go:build !windows && !ios && !android

package codex

import (
	"context"
	"syscall"

	"kong/internal/resourcediag"
)

func defaultKillProcess(pid int, sig syscall.Signal) error {
	return syscall.Kill(pid, sig)
}

// SampleProcessTable snapshots active OS processes in one native kernel pass without spawning /bin/ps.
func SampleProcessTable(_ context.Context) ([]ProcessEntry, error) {
	rows, err := resourcediag.SnapshotProcessTable(false)
	if err != nil {
		return nil, err
	}
	out := make([]ProcessEntry, 0, len(rows))
	for _, r := range rows {
		if r.PID <= 0 {
			continue
		}
		out = append(out, ProcessEntry{
			PID:  r.PID,
			PPID: r.PPID,
			Comm: r.Comm,
		})
	}
	return out, nil
}

func processHasEnvMarker(pid int, marker string) bool {
	return resourcediag.ProcessHasEnvEntry(pid, marker)
}

func killProcessGroup(pid int, sig syscall.Signal, killFn func(int, syscall.Signal) error) {
	if pid > 1 && killFn != nil {
		_ = killFn(-pid, sig)
	}
}
