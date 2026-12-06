//go:build !windows && !ios && !android

package claude

import (
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"kong/internal/resourcediag"
)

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

type cliSpawnMeta struct {
	marker        string
	startedAtUnix int64
}

type claudeDescendantTracker struct {
	mu          sync.Mutex
	activeRoots map[int]int                  // rootPID -> active work refcount
	tracked     map[int]map[procIdentity]int // rootPID -> seen escaped (pid, lstart) -> pgid
	markers     map[int]cliSpawnMeta         // rootPID -> per-CLI env marker + spawn epoch (#49350)
	polling     bool
	stopPollCh  chan struct{}
}

var sharedDescendantTracker = &claudeDescendantTracker{
	activeRoots: make(map[int]int),
	tracked:     make(map[int]map[procIdentity]int),
	markers:     make(map[int]cliSpawnMeta),
}

// RegisterMarker binds a unique launch env marker (`KEY=VAL`) and baseline start timestamp
// to rootPID so detached/reparented jobs started after CLI launch are found on exit (#49350).
func (t *claudeDescendantTracker) RegisterMarker(rootPID int, marker string, fallbackStartedAtUnix int64) {
	if rootPID <= 1 || strings.TrimSpace(marker) == "" {
		return
	}
	startedUnix := fallbackStartedAtUnix
	for _, r := range sampleUnixProcessTable() {
		if r.pid == rootPID {
			if parsed, err := strconv.ParseInt(r.lstart, 10, 64); err == nil && parsed > 0 {
				startedUnix = parsed
			}
			break
		}
	}
	t.mu.Lock()
	t.markers[rootPID] = cliSpawnMeta{marker: marker, startedAtUnix: startedUnix}
	t.mu.Unlock()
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
	meta, hasMeta := t.markers[rootPID]
	delete(t.markers, rootPID)
	if len(t.activeRoots) == 0 && t.polling {
		t.polling = false
		if t.stopPollCh != nil {
			close(t.stopPollCh)
			t.stopPollCh = nil
		}
	}
	t.mu.Unlock()

	rows := sampleUnixProcessTable()
	if len(rows) == 0 {
		return
	}
	liveByID := make(map[procIdentity]psProcRow, len(rows))
	var startedSince []psProcRow
	for _, r := range rows {
		id := procIdentity{pid: r.pid, lstart: r.lstart}
		liveByID[id] = r
		if hasMeta && meta.marker != "" && r.pid != rootPID && r.pid > 1 {
			if _, already := seen[id]; !already {
				if rowSec, err := strconv.ParseInt(r.lstart, 10, 64); err == nil && rowSec >= meta.startedAtUnix {
					startedSince = append(startedSince, r)
				}
			}
		}
	}
	for id := range seen {
		if row, alive := liveByID[id]; alive && row.pid > 1 {
			killClaudeDescendantRow(rootPID, row)
		}
	}
	if len(startedSince) > 0 && meta.marker != "" {
		for _, row := range filterRowsWithEnvMarker(startedSince, meta.marker) {
			killClaudeDescendantRow(rootPID, row)
		}
	}
}

func killClaudeDescendantRow(rootPID int, row psProcRow) {
	// Match T3 Code #37585: only signal -pgid when row is its own process-group leader (pgid == pid);
	// otherwise kill row.pid directly so unrelated processes sharing a group are never killed.
	if row.pgid == row.pid && row.pgid != rootPID && row.pgid > 1 {
		_ = syscall.Kill(-row.pgid, syscall.SIGKILL)
	} else if row.pid > 1 {
		_ = syscall.Kill(row.pid, syscall.SIGKILL)
	}
}

func filterRowsWithEnvMarker(rows []psProcRow, marker string) []psProcRow {
	if len(rows) == 0 || marker == "" {
		return nil
	}
	var matched []psProcRow
	for _, r := range rows {
		if resourcediag.ProcessHasEnvEntry(r.pid, marker) {
			matched = append(matched, r)
		}
	}
	return matched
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
	entries, err := resourcediag.SnapshotProcessTable(false)
	if err != nil || len(entries) == 0 {
		return nil
	}
	rows := make([]psProcRow, 0, len(entries))
	for _, e := range entries {
		if e.PID <= 0 {
			continue
		}
		rows = append(rows, psProcRow{
			pid:    e.PID,
			ppid:   e.PPID,
			pgid:   e.PGID,
			lstart: strconv.FormatInt(e.Started, 10),
		})
	}
	return rows
}
