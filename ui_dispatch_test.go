package main

import (
	"encoding/json"
	"kong/internal/ui/kit"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestUIDispatchNonBlockingAndFIFOOrder(t *testing.T) {
	a := newApp()
	a.winLifecycle.runtimeReady = true

	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var batchCalls atomic.Int32
	a.subsystems.uiDispatch.runOnMain = func(fn func()) {
		if batchCalls.Add(1) == 1 {
			select {
			case entered <- struct{}{}:
			default:
			}
			<-release
		}
		fn()
	}

	var mu sync.Mutex
	var got []int
	done := make(chan struct{})

	// First enqueue triggers the pump and blocks inside runOnMain.
	a.postHubUIUpdate(func() {
		mu.Lock()
		got = append(got, 0)
		mu.Unlock()
	})
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("pump did not enter runOnMain")
	}

	// Subsequent enqueues MUST return immediately even while runOnMain is stalled.
	start := time.Now()
	const total = 20
	for i := 1; i < total; i++ {
		idx := i
		a.postHubUIUpdate(func() {
			mu.Lock()
			got = append(got, idx)
			if len(got) == total {
				close(done)
			}
			mu.Unlock()
		})
	}
	if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
		t.Fatalf("postHubUIUpdate blocked caller for %v while main thread was stalled", elapsed)
	}

	close(release)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("queued UI updates did not drain after main thread resumed")
	}

	want := make([]int, total)
	for i := range want {
		want[i] = i
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(got, want) {
		t.Fatalf("FIFO order mismatch: got=%v want=%v", got, want)
	}

	// Verify zero idle pump goroutine remains after queue drains.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		a.subsystems.uiDispatch.mu.Lock()
		pumping := a.subsystems.uiDispatch.pumping
		qlen := len(a.subsystems.uiDispatch.queue)
		a.subsystems.uiDispatch.mu.Unlock()
		if !pumping && qlen == 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("pump goroutine stayed active after queue drained")
}

func TestUIDispatchCoalescesInvalidationAndTraySync(t *testing.T) {
	a := newApp()

	var invalidatesDuringBatch int
	var traySyncsDuringBatch int
	a.withUIUpdateBatch(func() {
		for range 12 {
			if a.subsystems.uiDispatch.deferInvalidate() {
				invalidatesDuringBatch++
			}
			if a.subsystems.uiDispatch.deferTraySync() {
				traySyncsDuringBatch++
			}
		}
		if !a.subsystems.uiDispatch.batchInvalidated || !a.subsystems.uiDispatch.batchTraySync {
			t.Fatalf("expected batch flags set during batch: inv=%v tray=%v",
				a.subsystems.uiDispatch.batchInvalidated, a.subsystems.uiDispatch.batchTraySync)
		}
	})
	if invalidatesDuringBatch != 12 || traySyncsDuringBatch != 12 {
		t.Fatalf("expected 12 deferred invalidations and tray syncs, got inv=%d tray=%d",
			invalidatesDuringBatch, traySyncsDuringBatch)
	}
	if a.subsystems.uiDispatch.batchDepth != 0 || a.subsystems.uiDispatch.batchInvalidated || a.subsystems.uiDispatch.batchTraySync {
		t.Fatalf("batch flags not cleared after flush: depth=%d inv=%v tray=%v",
			a.subsystems.uiDispatch.batchDepth, a.subsystems.uiDispatch.batchInvalidated, a.subsystems.uiDispatch.batchTraySync)
	}
}

func TestUIDispatchBoundedQueueDropsOldest(t *testing.T) {
	a := newApp()
	a.winLifecycle.runtimeReady = true

	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var once sync.Once
	a.subsystems.uiDispatch.runOnMain = func(fn func()) {
		once.Do(func() {
			entered <- struct{}{}
			<-release
		})
		fn()
	}

	// Stall the first hop so subsequent enqueues accumulate in the queue.
	a.postHubUIUpdate(func() {})
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("pump did not enter runOnMain")
	}

	const overflow = 50
	const totalQueued = maxQueuedUIUpdates + overflow
	var lastExecuted atomic.Int64
	done := make(chan struct{})
	for i := 1; i <= totalQueued; i++ {
		val := int64(i)
		a.postHubUIUpdate(func() {
			lastExecuted.Store(val)
			if val == totalQueued {
				close(done)
			}
		})
	}

	a.subsystems.uiDispatch.mu.Lock()
	dropped := a.subsystems.uiDispatch.dropped
	qlen := len(a.subsystems.uiDispatch.queue)
	a.subsystems.uiDispatch.mu.Unlock()
	if dropped != overflow {
		t.Fatalf("dropped = %d, want %d", dropped, overflow)
	}
	if qlen != maxQueuedUIUpdates {
		t.Fatalf("queue length = %d, want %d", qlen, maxQueuedUIUpdates)
	}

	close(release)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("latest queued update did not execute after release")
	}
	if got := lastExecuted.Load(); got != totalQueued {
		t.Fatalf("lastExecuted = %d, want %d", got, totalQueued)
	}
}

func TestUIDispatchPersistsStallAndRecovery(t *testing.T) {
	a := newApp()
	a.winLifecycle.runtimeReady = true
	stateDir := t.TempDir()
	a.subsystems.uiDispatch.evidence.stateDir = stateDir
	path := filepath.Join(stateDir, "resource-diagnostics", "ui.jsonl")
	entered := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	var stallOnce sync.Once
	a.subsystems.uiDispatch.runOnMain = func(fn func()) {
		stallOnce.Do(func() {
			close(entered)
			<-release
		})
		fn()
	}

	a.postHubUIUpdate(func() {})
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("UI pump did not start")
	}
	for range maxQueuedUIUpdates + 3 {
		a.postHubUIUpdate(func() {})
	}

	pending := waitForUIDispatchRecord(t, path, "pending", 2*time.Second)
	if pending.PID != os.Getpid() || pending.Kind != "ui_dispatch" || pending.PendingWaitMS < uiDispatchSlowWait.Milliseconds() ||
		pending.QueueHighWater != maxQueuedUIUpdates || pending.PendingUpdates != 1+maxQueuedUIUpdates || pending.DroppedDelta != 3 || pending.MaxWaitMS != 0 {
		t.Fatalf("unexpected stalled UI record: %+v", pending)
	}

	unblock()
	recovered := waitForUIDispatchRecord(t, path, "recovered", 2*time.Second)
	if recovered.PendingUpdates != 0 || recovered.QueueDepth != 0 || recovered.MaxWaitMS < pending.PendingWaitMS || recovered.DroppedDelta != 0 || recovered.DroppedTotal != 3 {
		t.Fatalf("unexpected recovered UI record: %+v", recovered)
	}
	a.subsystems.uiDispatch.mu.Lock()
	defer a.subsystems.uiDispatch.mu.Unlock()
	if a.subsystems.uiDispatch.pumping || a.subsystems.uiDispatch.evidence.alarm != nil {
		t.Fatal("UI dispatcher retained an idle alarm or pump")
	}
}

func TestUIDispatchDiagnosticsFollowCollectionPreference(t *testing.T) {
	if !kit.PlatformDesktop {
		t.Skip("UI resource collection is desktop-only")
	}
	a := newApp()
	a.winLifecycle.runtimeReady = true
	stateDir := t.TempDir()
	a.server.cfg.StateDir = stateDir
	a.shell().Diag.HostProbed = true
	t.Cleanup(a.shell().CloseDiagnostics)
	entered := make(chan struct{})
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	var once sync.Once
	a.subsystems.uiDispatch.runOnMain = func(fn func()) {
		once.Do(func() {
			close(entered)
			<-release
		})
		fn()
	}
	checkAlarm := func(want bool) {
		t.Helper()
		a.subsystems.uiDispatch.mu.Lock()
		defer a.subsystems.uiDispatch.mu.Unlock()
		e := &a.subsystems.uiDispatch.evidence
		if (e.stateDir != "") != want || (e.alarm != nil) != want {
			t.Fatalf("unexpected UI collection state: directory %q, armed %t, want enabled %t", e.stateDir, e.alarm != nil, want)
		}
	}

	a.prefs.Developer.Enabled = false
	a.shell().SyncDiagnosticsCollection()
	a.postHubUIUpdate(func() {})
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("UI pump did not start")
	}
	checkAlarm(false)

	a.prefs.Developer.Enabled = true
	a.shell().SyncDiagnosticsCollection()
	a.subsystems.uiDispatch.mu.Lock()
	// Keep this test's alarm pending until the preference is turned off.
	a.subsystems.uiDispatch.evidence.lastReport = time.Now()
	a.subsystems.uiDispatch.mu.Unlock()
	a.postHubUIUpdate(func() {})
	checkAlarm(true)

	a.prefs.Developer.Enabled = false
	a.shell().SyncDiagnosticsCollection()
	checkAlarm(false)

	a.subsystems.launchOpts.Canary = true
	a.prefs.Developer.Enabled = true
	a.shell().SyncDiagnosticsCollection()
	a.postHubUIUpdate(func() {})
	checkAlarm(false)
	if _, err := os.Stat(filepath.Join(stateDir, "resource-diagnostics")); !os.IsNotExist(err) {
		t.Fatalf("disabled collection created resource diagnostic files: %v", err)
	}
}

func waitForUIDispatchRecord(t *testing.T, path, state string, timeout time.Duration) uiDispatchRecord {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		f, err := os.Open(path)
		if err == nil {
			var record uiDispatchRecord
			dec := json.NewDecoder(f)
			for dec.Decode(&record) == nil {
				if record.State == state {
					_ = f.Close()
					return record
				}
			}
			_ = f.Close()
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("did not persist UI dispatch %q", state)
	return uiDispatchRecord{}
}
