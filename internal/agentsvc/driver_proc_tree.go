//go:build !ios && !android

package agentsvc

import (
	"context"
	"strings"
	"sync"
	"syscall"
	"time"

	"kong/internal/resourcediag"
)

// ProcessEntry represents one OS process row sampled in a single batched snapshot.
type ProcessEntry struct {
	PID     int
	PPID    int
	PGID    int
	Started int64
	Comm    string
}

// SampleProcessTable snapshots active OS processes in one native pass across platforms.
func SampleProcessTable(ctx context.Context) ([]ProcessEntry, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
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
			PID:     r.PID,
			PPID:    r.PPID,
			PGID:    r.PGID,
			Started: r.Started,
			Comm:    r.Comm,
		})
	}
	return out, nil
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

// ReapNewDescendants diffs a batched process snapshot against baseline and signals
// strictly newly spawned descendants of rootPID.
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

// ReapDaemonTree terminates descendants of rootPID and any detached child processes
// carrying envMarker when a shared provider daemon exits or shuts down.
func ReapDaemonTree(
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
		killFn = DefaultKillProcess
	}
	if rootPID > 1 {
		killProcessGroupWithFn(rootPID, syscall.SIGTERM, killFn)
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
			if resourcediag.ProcessHasEnvEntry(e.PID, envMarker) {
				_ = killFn(e.PID, syscall.SIGTERM)
			}
		}
	}
}

type trackedProcIdentity struct {
	pid     int
	started int64
}

type trackedSpawnMeta struct {
	marker          string
	startedAtMicros int64
}

// DescendantTracker polls process ancestry only while per-session provider CLIs
// are actively working so setsid/reparented grandchildren are reaped on exit.
type DescendantTracker struct {
	mu          sync.Mutex
	activeRoots map[int]int
	tracked     map[int]map[trackedProcIdentity]int
	markers     map[int]trackedSpawnMeta
	polling     bool
	stopPollCh  chan struct{}
}

// NewDescendantTracker constructs an idle-zero-overhead DescendantTracker.
func NewDescendantTracker() *DescendantTracker {
	return &DescendantTracker{
		activeRoots: make(map[int]int),
		tracked:     make(map[int]map[trackedProcIdentity]int),
		markers:     make(map[int]trackedSpawnMeta),
	}
}

// RegisterMarker binds a unique launch env marker (KEY=VAL) and spawn timestamp (microseconds) to rootPID.
func (t *DescendantTracker) RegisterMarker(rootPID int, marker string, fallbackStartedAtMicros int64) {
	if t == nil || !descendantTrackerSupported || rootPID <= 1 || strings.TrimSpace(marker) == "" {
		return
	}
	startedMicros := fallbackStartedAtMicros
	if rows, err := SampleProcessTable(context.Background()); err == nil {
		for _, r := range rows {
			if r.PID == rootPID && r.Started > 0 {
				startedMicros = r.Started
				break
			}
		}
	}
	t.mu.Lock()
	if t.markers == nil {
		t.markers = make(map[int]trackedSpawnMeta)
	}
	t.markers[rootPID] = trackedSpawnMeta{marker: marker, startedAtMicros: startedMicros}
	t.mu.Unlock()
}

// MarkWorking increments active work refcount for rootPID and ensures polling runs while active.
func (t *DescendantTracker) MarkWorking(rootPID int) {
	if t == nil || !descendantTrackerSupported || rootPID <= 1 {
		return
	}
	t.mu.Lock()
	if t.activeRoots == nil {
		t.activeRoots = make(map[int]int)
	}
	if t.tracked == nil {
		t.tracked = make(map[int]map[trackedProcIdentity]int)
	}
	t.activeRoots[rootPID]++
	if _, ok := t.tracked[rootPID]; !ok {
		t.tracked[rootPID] = make(map[trackedProcIdentity]int)
	}
	if !t.polling {
		t.polling = true
		stopCh := make(chan struct{})
		t.stopPollCh = stopCh
		go t.pollLoop(stopCh)
	}
	t.mu.Unlock()
}

// MarkSettled captures a final ancestry snapshot for rootPID and stops polling when idle.
func (t *DescendantTracker) MarkSettled(rootPID int) {
	if t == nil || !descendantTrackerSupported || rootPID <= 1 {
		return
	}
	t.snapshotRoot(rootPID)
	t.mu.Lock()
	if n := t.activeRoots[rootPID]; n <= 1 {
		delete(t.activeRoots, rootPID)
	} else {
		t.activeRoots[rootPID] = n - 1
	}
	t.stopPollIfIdleLocked()
	t.mu.Unlock()
}

// CleanupOnExit reaps tracked escaped descendants and env-marker survivors for rootPID.
func (t *DescendantTracker) CleanupOnExit(rootPID int) {
	if t == nil || !descendantTrackerSupported || rootPID <= 1 {
		return
	}
	t.snapshotRoot(rootPID)
	t.mu.Lock()
	delete(t.activeRoots, rootPID)
	seen := t.tracked[rootPID]
	delete(t.tracked, rootPID)
	meta, hasMeta := t.markers[rootPID]
	delete(t.markers, rootPID)
	t.stopPollIfIdleLocked()
	t.mu.Unlock()

	rows, err := SampleProcessTable(context.Background())
	if err != nil || len(rows) == 0 {
		return
	}
	liveByID := make(map[trackedProcIdentity]ProcessEntry, len(rows))
	var startedSince []ProcessEntry
	for _, r := range rows {
		id := trackedProcIdentity{pid: r.PID, started: r.Started}
		liveByID[id] = r
		if hasMeta && meta.marker != "" && r.PID != rootPID && r.PID > 1 {
			if _, already := seen[id]; !already && r.Started > 0 && r.Started >= meta.startedAtMicros {
				startedSince = append(startedSince, r)
			}
		}
	}
	for id := range seen {
		if row, alive := liveByID[id]; alive && row.PID > 1 {
			killEscapedDescendant(rootPID, row.PID, row.PGID)
		}
	}
	if len(startedSince) > 0 && meta.marker != "" {
		for _, r := range startedSince {
			if resourcediag.ProcessHasEnvEntry(r.PID, meta.marker) {
				killEscapedDescendant(rootPID, r.PID, r.PGID)
			}
		}
	}
}

// Stop halts background polling cleanly during driver shutdown.
func (t *DescendantTracker) Stop() {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.activeRoots = make(map[int]int)
	t.stopPollIfIdleLocked()
	t.mu.Unlock()
}

func (t *DescendantTracker) stopPollIfIdleLocked() {
	if len(t.activeRoots) == 0 && t.polling {
		t.polling = false
		if t.stopPollCh != nil {
			close(t.stopPollCh)
			t.stopPollCh = nil
		}
	}
}

func (t *DescendantTracker) snapshotRoot(rootPID int) {
	if rootPID <= 1 {
		return
	}
	rows, err := SampleProcessTable(context.Background())
	if err != nil || len(rows) == 0 {
		return
	}
	byPPID := make(map[int][]ProcessEntry, len(rows))
	for _, r := range rows {
		byPPID[r.PPID] = append(byPPID[r.PPID], r)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.tracked == nil {
		t.tracked = make(map[int]map[trackedProcIdentity]int)
	}
	bucket := t.tracked[rootPID]
	if bucket == nil {
		bucket = make(map[trackedProcIdentity]int)
		t.tracked[rootPID] = bucket
	}
	recordTrackedDescendantsLocked(rootPID, bucket, byPPID)
}

func recordTrackedDescendantsLocked(rootPID int, bucket map[trackedProcIdentity]int, byPPID map[int][]ProcessEntry) {
	queue := make([]int, 0, len(bucket)+1)
	visited := make(map[int]bool, len(bucket)+1)
	queue = append(queue, rootPID)
	visited[rootPID] = true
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
			if visited[child.PID] {
				continue
			}
			visited[child.PID] = true
			queue = append(queue, child.PID)
			if child.PGID != rootPID {
				bucket[trackedProcIdentity{pid: child.PID, started: child.Started}] = child.PGID
			}
		}
	}
}

func (t *DescendantTracker) pollLoop(stopCh chan struct{}) {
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
			rows, err := SampleProcessTable(context.Background())
			if err != nil || len(rows) == 0 {
				continue
			}
			byPPID := make(map[int][]ProcessEntry, len(rows))
			for _, r := range rows {
				byPPID[r.PPID] = append(byPPID[r.PPID], r)
			}
			t.mu.Lock()
			for _, rootPID := range roots {
				bucket := t.tracked[rootPID]
				if bucket == nil {
					continue
				}
				recordTrackedDescendantsLocked(rootPID, bucket, byPPID)
			}
			t.mu.Unlock()
		}
	}
}
