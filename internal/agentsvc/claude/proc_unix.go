//go:build !windows && !ios && !android

package claude

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

func setProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// KillProcessGroupTree sends SIGTERM followed by SIGKILL to the dedicated process group `-pgid`
// so Claude and every child tool/MCP process spawned under it are completely terminated.
func KillProcessGroupTree(pgid int) {
	if pgid <= 1 {
		return
	}
	_ = syscall.Kill(-pgid, syscall.SIGTERM)
	deadline := time.Now().Add(250 * time.Millisecond)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(-pgid, 0); errors.Is(err, syscall.ESRCH) {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	_ = syscall.Kill(-pgid, syscall.SIGKILL)
}

func isProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// --- Shared macOS Process-Table Descendant Tracker (#37585, #41174) ---
// Polls `ps -A -o pid=,ppid=,pgid=,lstart=` at most once per second ONLY while at least one
// Claude session is actively running a turn (0 subprocess spawns when all sessions are idle),
// tracking (pid, lstart) identities so `setsid`-escaped grandchildren are reaped on process exit.

type psProcRow struct {
	pid    int
	ppid   int
	pgid   int
	lstart string
}

type procIdentity struct {
	pid    int
	lstart string
}

type claudeDescendantTracker struct {
	mu           sync.Mutex
	activeRoots  map[int]int                  // rootPID -> active work refcount
	tracked      map[int]map[procIdentity]int // rootPID -> seen escaped (pid, lstart) -> pgid
	polling      bool
	stopPollCh   chan struct{}
}

var sharedDescendantTracker = &claudeDescendantTracker{
	activeRoots: make(map[int]int),
	tracked:     make(map[int]map[procIdentity]int),
}

func (t *claudeDescendantTracker) MarkWorking(rootPID int) {
	if rootPID <= 1 {
		return
	}
	t.mu.Lock()
	t.activeRoots[rootPID]++
	if _, ok := t.tracked[rootPID]; !ok {
		t.tracked[rootPID] = make(map[procIdentity]int)
	}
	if !t.polling {
		t.polling = true
		stopCh := make(chan struct{})
		t.stopPollCh = stopCh
		go t.pollLoop(stopCh)
	}
	t.mu.Unlock()
}

func (t *claudeDescendantTracker) snapshotRoot(rootPID int) {
	if rootPID <= 1 {
		return
	}
	rows := sampleUnixProcessTable()
	if len(rows) == 0 {
		return
	}
	byPPID := make(map[int][]psProcRow, len(rows))
	for _, r := range rows {
		byPPID[r.ppid] = append(byPPID[r.ppid], r)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	bucket := t.tracked[rootPID]
	if bucket == nil {
		bucket = make(map[procIdentity]int)
		t.tracked[rootPID] = bucket
	}
	t.recordDescendantsLocked(rootPID, bucket, byPPID)
}

func (t *claudeDescendantTracker) recordDescendantsLocked(rootPID int, bucket map[procIdentity]int, byPPID map[int][]psProcRow) {
	queue := make([]int, 0, len(bucket)+1)
	visited := make(map[int]bool, len(bucket)+1)
	queue = append(queue, rootPID)
	visited[rootPID] = true
	// Also seed BFS from already-tracked escaped PIDs so grandchildren whose intermediate parent exited are still captured.
	for id := range bucket {
		if id.pid > 1 && !visited[id.pid] {
			visited[id.pid] = true
			queue = append(queue, id.pid)
		}
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, child := range byPPID[cur] {
			if visited[child.pid] {
				continue
			}
			visited[child.pid] = true
			queue = append(queue, child.pid)
			if child.pgid != rootPID {
				bucket[procIdentity{pid: child.pid, lstart: child.lstart}] = child.pgid
			}
		}
	}
}

func (t *claudeDescendantTracker) MarkSettled(rootPID int) {
	if rootPID <= 1 {
		return
	}
	// Take a final snapshot before turning off polling so sub-1s setsid daemons are never missed.
	t.snapshotRoot(rootPID)
	t.mu.Lock()
	if n := t.activeRoots[rootPID]; n <= 1 {
		delete(t.activeRoots, rootPID)
	} else {
		t.activeRoots[rootPID] = n - 1
	}
	if len(t.activeRoots) == 0 && t.polling {
		t.polling = false
		if t.stopPollCh != nil {
			close(t.stopPollCh)
			t.stopPollCh = nil
		}
	}
	t.mu.Unlock()
}

func (t *claudeDescendantTracker) CleanupOnExit(rootPID int) {
	if rootPID <= 1 {
		return
	}
	// Final snapshot catches any escaped child spawned right before process teardown.
	t.snapshotRoot(rootPID)
	t.mu.Lock()
	delete(t.activeRoots, rootPID)
	seen := t.tracked[rootPID]
	delete(t.tracked, rootPID)
	if len(t.activeRoots) == 0 && t.polling {
		t.polling = false
		if t.stopPollCh != nil {
			close(t.stopPollCh)
			t.stopPollCh = nil
		}
	}
	t.mu.Unlock()

	if len(seen) == 0 {
		return
	}
	rows := sampleUnixProcessTable()
	if len(rows) == 0 {
		return
	}
	liveByID := make(map[procIdentity]psProcRow, len(rows))
	for _, r := range rows {
		liveByID[procIdentity{pid: r.pid, lstart: r.lstart}] = r
	}
	for id := range seen {
		if row, alive := liveByID[id]; alive && row.pid > 1 {
			// Match T3 Code #37585: only signal -pgid when row is its own process-group leader (pgid == pid);
			// otherwise kill row.pid directly so unrelated processes sharing a group are never killed.
			if row.pgid == row.pid && row.pgid != rootPID && row.pgid > 1 {
				_ = syscall.Kill(-row.pgid, syscall.SIGKILL)
			} else {
				_ = syscall.Kill(row.pid, syscall.SIGKILL)
			}
		}
	}
}

func (t *claudeDescendantTracker) pollLoop(stopCh chan struct{}) {
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-stopCh:
			return
		case <-ticker.C:
			t.mu.Lock()
			roots := make([]int, 0, len(t.activeRoots))
			for pid := range t.activeRoots {
				roots = append(roots, pid)
			}
			t.mu.Unlock()
			if len(roots) == 0 {
				return
			}
			rows := sampleUnixProcessTable()
			if len(rows) == 0 {
				continue
			}
			byPPID := make(map[int][]psProcRow, len(rows))
			for _, r := range rows {
				byPPID[r.ppid] = append(byPPID[r.ppid], r)
			}
			t.mu.Lock()
			for _, rootPID := range roots {
				bucket := t.tracked[rootPID]
				if bucket == nil {
					continue
				}
				t.recordDescendantsLocked(rootPID, bucket, byPPID)
			}
			t.mu.Unlock()
		}
	}
}

func sampleUnixProcessTable() []psProcRow {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = runtime.GOOS
	out, err := exec.CommandContext(ctx, "ps", "-A", "-o", "pid=,ppid=,pgid=,lstart=").Output()
	if err != nil {
		return nil
	}
	var rows []psProcRow
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		pid, err1 := strconv.Atoi(fields[0])
		ppid, err2 := strconv.Atoi(fields[1])
		pgid, err3 := strconv.Atoi(fields[2])
		if err1 != nil || err2 != nil || err3 != nil || pid <= 0 {
			continue
		}
		lstart := strings.Join(fields[3:], " ")
		rows = append(rows, psProcRow{pid: pid, ppid: ppid, pgid: pgid, lstart: lstart})
	}
	return rows
}
