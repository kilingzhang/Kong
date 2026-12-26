package shell

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
)

const (
	// MaxQueuedUIUpdates bounds memory if the OS main thread stalls while
	// background network readers stay alive. Excess oldest updates are dropped
	// rather than blocking network readLoops, keepalive Pongs, or RPC replies.
	MaxQueuedUIUpdates = 4096

	// maxUIUpdatesPerBatch caps how many queued updates run in one main-thread
	// hop so sustained bursts never starve native input or frame pacing.
	maxUIUpdatesPerBatch = 64
)

type queuedUIUpdate struct {
	run      func()
	queuedAt time.Time
}

type uiDispatchBatch struct {
	updates []queuedUIUpdate
	next    atomic.Int32
	maxWait atomic.Int64
}

// UIDispatcher coalesces main-thread UI work posted from background network/RPC goroutines.
type UIDispatcher struct {
	mu             sync.Mutex
	queue          []queuedUIUpdate
	pumping        bool
	dropped        uint64
	handledDropped uint64
	RunOnMainHook  func(func()) // nil uses mygo.RunOnMain; tests may override
	inFlight       *uiDispatchBatch
	evidence       uiDispatchEvidence

	// Main-thread-only coalescing state for batched UI updates.
	batchDepth       int
	batchInvalidated bool
	batchTraySync    bool
}

// DeferInvalidate records an invalidate request while a UI update batch is running.
func (d *UIDispatcher) DeferInvalidate() bool {
	if d.batchDepth > 0 {
		d.batchInvalidated = true
		return true
	}
	return false
}

// DeferTraySync records a tray menu refresh while a UI update batch is running.
func (d *UIDispatcher) DeferTraySync() bool {
	if d.batchDepth > 0 {
		d.batchTraySync = true
		return true
	}
	return false
}

// Snapshot returns internal queue and batch status under the dispatcher mutex.
func (d *UIDispatcher) Snapshot() (pumping bool, qlen int, dropped uint64, batchDepth int, batchInv, batchTray bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.pumping, len(d.queue), d.dropped, d.batchDepth, d.batchInvalidated, d.batchTraySync
}

// EvidenceStatus reports the active diagnostics directory and whether the stall timer is armed.
func (d *UIDispatcher) EvidenceStatus() (stateDir string, alarmArmed bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.evidence.stateDir, d.evidence.alarm != nil
}

// TouchEvidenceLastReport updates lastReport for tests controlling periodic sampling intervals.
func (d *UIDispatcher) TouchEvidenceLastReport(t time.Time) {
	d.mu.Lock()
	d.evidence.lastReport = t
	d.mu.Unlock()
}

// PostHubUIUpdate schedules fn to run on the UI main thread in FIFO order
// without ever blocking the caller. In headless tests (!RuntimeReady), fn
// executes synchronously for deterministic assertions.
func (ctl *Controller) PostHubUIUpdate(fn func()) {
	if ctl == nil || fn == nil {
		return
	}
	d := &ctl.Dispatch
	if !ctl.host.RuntimeReady() {
		if d.RunOnMainHook != nil {
			d.RunOnMainHook(fn)
		} else {
			fn()
		}
		return
	}
	d.mu.Lock()
	if len(d.queue) >= MaxQueuedUIUpdates {
		// Drop the oldest queued update so memory stays bounded and network
		// readers never stall.
		d.queue[0] = queuedUIUpdate{}
		d.queue = d.queue[1:]
		d.dropped++
	}
	update := queuedUIUpdate{run: fn}
	if d.evidence.stateDir != "" {
		update.queuedAt = time.Now()
	}
	d.queue = append(d.queue, update)
	startPump := !d.pumping
	if startPump {
		d.pumping = true
	}
	if !update.queuedAt.IsZero() {
		d.evidence.highWater = max(d.evidence.highWater, len(d.queue))
		d.scheduleEvidenceLocked(update.queuedAt)
	}
	d.mu.Unlock()
	if startPump {
		go ctl.drainUIUpdates()
	}
}

func (ctl *Controller) drainUIUpdates() {
	d := &ctl.Dispatch
	for {
		d.mu.Lock()
		n := len(d.queue)
		if n == 0 {
			droppedDelta := d.dropped - d.handledDropped
			if droppedDelta > 0 {
				d.handledDropped = d.dropped
			}
			d.pumping = false
			d.finishEvidenceLocked()
			runner := d.RunOnMainHook
			d.mu.Unlock()
			if droppedDelta > 0 {
				if runner == nil {
					runner = mygo.RunOnMain
				}
				runner(func() {
					ctl.host.RecoverAfterUIUpdateDrop(droppedDelta)
				})
			}
			return
		}
		if n > maxUIUpdatesPerBatch {
			n = maxUIUpdatesPerBatch
		}
		batch := &uiDispatchBatch{updates: make([]queuedUIUpdate, n)}
		copy(batch.updates, d.queue[:n])
		clear(d.queue[:n])
		if n == len(d.queue) {
			if cap(d.queue) > 256 {
				d.queue = nil
			} else {
				d.queue = d.queue[:0]
			}
		} else {
			remaining := len(d.queue) - n
			copy(d.queue[:remaining], d.queue[n:])
			clear(d.queue[remaining:])
			d.queue = d.queue[:remaining]
		}
		runner := d.RunOnMainHook
		collect := d.evidence.stateDir != ""
		if collect {
			d.inFlight = batch
		}
		d.mu.Unlock()

		if runner == nil {
			runner = mygo.RunOnMain
		}
		runner(func() {
			ctl.WithUIUpdateBatch(func() {
				for i, update := range batch.updates {
					if collect && !update.queuedAt.IsZero() {
						wait := time.Since(update.queuedAt)
						for previous := batch.maxWait.Load(); int64(wait) > previous; previous = batch.maxWait.Load() {
							if batch.maxWait.CompareAndSwap(previous, int64(wait)) {
								break
							}
						}
					}
					if collect {
						batch.next.Store(int32(i + 1))
					}
					update.run()
				}
			})
		})
		if collect {
			d.mu.Lock()
			if d.inFlight == batch {
				d.inFlight = nil
				d.evidence.maxWait = max(d.evidence.maxWait, time.Duration(batch.maxWait.Load()))
			}
			d.mu.Unlock()
		}
	}
}

// WithUIUpdateBatch coalesces window invalidations and tray syncs across a batch of updates.
func (ctl *Controller) WithUIUpdateBatch(fn func()) {
	d := &ctl.Dispatch
	d.batchDepth++
	defer func() {
		d.batchDepth--
		if d.batchDepth > 0 {
			return
		}
		needInvalidate := d.batchInvalidated
		needTray := d.batchTraySync
		d.batchInvalidated = false
		d.batchTraySync = false
		if needInvalidate {
			ctl.host.InvalidateAllWindows()
		}
		if needTray {
			ctl.SyncTrayMenu()
		}
	}()
	fn()
}

// RunOnMain executes fn on the OS main thread when native runtime is ready, or directly in tests.
func (ctl *Controller) RunOnMain(fn func()) {
	if fn == nil {
		return
	}
	if ctl != nil && ctl.host.RuntimeReady() {
		mygo.RunOnMain(fn)
		return
	}
	fn()
}
