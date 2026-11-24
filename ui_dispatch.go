package main

import (
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
)

const (
	// maxQueuedUIUpdates bounds memory if the OS main thread stalls while
	// background network readers stay alive. Excess oldest updates are dropped
	// rather than blocking network readLoops, keepalive Pongs, or RPC replies.
	maxQueuedUIUpdates = 4096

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

type uiMainDispatchState struct {
	mu        sync.Mutex
	queue     []queuedUIUpdate
	pumping   bool
	dropped   uint64
	runOnMain func(func()) // nil uses mygo.RunOnMain; tests may override
	inFlight  *uiDispatchBatch
	evidence  uiDispatchEvidence

	// Main-thread-only coalescing state for batched UI updates.
	batchDepth       int
	batchInvalidated bool
	batchTraySync    bool
}

func (d *uiMainDispatchState) deferInvalidate() bool {
	if d.batchDepth > 0 {
		d.batchInvalidated = true
		return true
	}
	return false
}

func (d *uiMainDispatchState) deferTraySync() bool {
	if d.batchDepth > 0 {
		d.batchTraySync = true
		return true
	}
	return false
}

// postHubUIUpdate schedules fn to run on the UI main thread in FIFO order
// without ever blocking the caller. It is the required bridge for network
// readLoops (kongd.Client OnEvent/OnDisconnect, RemoteHostStream callbacks) and
// background sync loops so a main-thread hiccup never cascades into keepalive
// timeouts, RPC stalls, or server write-buffer drops.
//
// When idle, the pump and stall watchdog stop. In headless tests
// (!runtimeReady), fn executes synchronously to preserve deterministic tests.
func (a *app) postHubUIUpdate(fn func()) {
	if a == nil || fn == nil {
		return
	}
	if !a.runtimeReady {
		fn()
		return
	}
	d := &a.uiDispatch
	d.mu.Lock()
	if len(d.queue) >= maxQueuedUIUpdates {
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
		go a.drainUIUpdates()
	}
}

func (a *app) drainUIUpdates() {
	d := &a.uiDispatch
	for {
		d.mu.Lock()
		n := len(d.queue)
		if n == 0 {
			d.pumping = false
			d.finishEvidenceLocked()
			d.mu.Unlock()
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
		runner := d.runOnMain
		collect := d.evidence.stateDir != ""
		if collect {
			d.inFlight = batch
		}
		d.mu.Unlock()

		if runner == nil {
			runner = mygo.RunOnMain
		}
		runner(func() {
			a.withUIUpdateBatch(func() {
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

func (a *app) withUIUpdateBatch(fn func()) {
	d := &a.uiDispatch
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
			a.invalidateAllWindows()
		}
		if needTray {
			a.syncTrayMenu()
		}
	}()
	fn()
}
