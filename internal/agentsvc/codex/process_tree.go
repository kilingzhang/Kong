//go:build !ios && !android

// Active spec: docs/specs/scheduling-and-sessions.md

package codex

import (
	"context"
	"strconv"
	"strings"
	"syscall"
)

// ProcessEntry represents one OS process row sampled in a single batched `ps` snapshot.
type ProcessEntry struct {
	PID  int
	PPID int
	Comm string
}

// ParseProcessTable parses `ps -axo pid=,ppid=,comm=` output lines into ProcessEntry records.
func ParseProcessTable(raw string) []ProcessEntry {
	lines := strings.Split(raw, "\n")
	entries := make([]ProcessEntry, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		fields := strings.Fields(trimmed)
		if len(fields) < 2 {
			continue
		}
		pid, err1 := strconv.Atoi(fields[0])
		ppid, err2 := strconv.Atoi(fields[1])
		if err1 != nil || err2 != nil || pid <= 0 {
			continue
		}
		comm := ""
		if len(fields) >= 3 {
			comm = strings.Join(fields[2:], " ")
		}
		entries = append(entries, ProcessEntry{
			PID:  pid,
			PPID: ppid,
			Comm: comm,
		})
	}
	return entries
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
