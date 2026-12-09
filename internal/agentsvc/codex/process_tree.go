//go:build !ios && !android

package codex

import (
	"context"
	"syscall"
)

// ProcessEntry represents one OS process row sampled in a single batched `ps` snapshot.
type ProcessEntry struct {
	PID  int
	PPID int
	Comm string
}

// DescendantPIDSet returns all transitive child PIDs strictly below rootPID (excluding rootPID itself).
func DescendantPIDSet(entries []ProcessEntry, rootPID int) map[int]bool {
	if rootPID <= 1 || len(entries) == 0 {
		return nil
	}
	children := make(map[int][]int, len(entries))
	for _, e := range entries {
		if e.PID > 1 && e.PPID > 0 && e.PID != e.PPID {
			children[e.PPID] = append(children[e.PPID], e.PID)
		}
	}
	desc := make(map[int]bool)
	queue := append([]int(nil), children[rootPID]...)
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if desc[cur] || cur == rootPID {
			continue
		}
		desc[cur] = true
		queue = append(queue, children[cur]...)
	}
	return desc
}

// ReapNewDescendants diffs a single batched process snapshot against baseline and sends SIGTERM
// strictly to newly spawned descendants of rootPID (never touching rootPID or unrelated system processes).
func ReapNewDescendants(
	ctx context.Context,
	rootPID int,
	baseline map[int]bool,
	psFn func(context.Context) ([]ProcessEntry, error),
	killFn func(int, syscall.Signal) error,
) ([]int, error) {
	if rootPID <= 1 || psFn == nil || killFn == nil {
		return nil, nil
	}
	entries, err := psFn(ctx)
	if err != nil {
		return nil, err
	}
	current := DescendantPIDSet(entries, rootPID)
	var reaped []int
	for pid := range current {
		if baseline != nil && baseline[pid] {
			continue
		}
		_ = killFn(pid, syscall.SIGTERM)
		reaped = append(reaped, pid)
	}
	return reaped, nil
}

// ReapCodexDaemonTree terminates descendants of rootPID and any detached child
// processes carrying envMarker when app-server exits or shuts down (#47123).
//
// Codex sessions share one long-lived app-server, so this teardown intentionally
// has a larger blast radius than per-turn subprocess reaping in engine-local
// drivers. Call it only when the shared app-server is exiting or being reset,
// never to end an individual turn.
func ReapCodexDaemonTree(
	ctx context.Context,
	rootPID int,
	envMarker string,
	psFn func(context.Context) ([]ProcessEntry, error),
	killFn func(int, syscall.Signal) error,
) {
	if rootPID <= 1 && envMarker == "" {
		return
	}
	if killFn == nil {
		killFn = defaultKillProcess
	}
	if rootPID > 1 {
		killProcessGroup(rootPID, syscall.SIGTERM, killFn)
	}
	if psFn == nil {
		psFn = SampleProcessTable
	}
	entries, err := psFn(ctx)
	if err != nil {
		return
	}
	if rootPID > 1 {
		for pid := range DescendantPIDSet(entries, rootPID) {
			_ = killFn(pid, syscall.SIGTERM)
		}
	}
	if envMarker != "" {
		for _, e := range entries {
			if e.PID <= 1 || e.PID == rootPID {
				continue
			}
			if processHasEnvMarker(e.PID, envMarker) {
				_ = killFn(e.PID, syscall.SIGTERM)
			}
		}
	}
}
