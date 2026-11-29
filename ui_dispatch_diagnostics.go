package main

import (
	"os"
	"time"

	"kong/internal/resourcediag"
	"kong/internal/ui/kit"
	shellui "kong/internal/ui/shell"
)

const (
	uiDispatchSlowWait       = 250 * time.Millisecond
	uiDispatchEvidencePeriod = 30 * time.Second
	uiDispatchHighQueue      = maxQueuedUIUpdates / 4
)

// uiDispatchEvidence is protected by uiMainDispatchState.mu. The alarm runs
// independently of the main thread, and only while work or a report is pending.
type uiDispatchEvidence struct {
	stateDir        string
	alarm           *time.Timer
	writing         bool
	lastReport      time.Time
	lastDropped     uint64
	reportedPending bool
	highWater       int
	maxWait         time.Duration
}

type uiDispatchRecord struct {
	At             time.Time `json:"ts"`
	Kind           string    `json:"kind"`
	PID            int       `json:"pid"`
	State          string    `json:"state"`
	QueueDepth     int       `json:"queue_depth"`
	QueueHighWater int       `json:"queue_high_water"`
	PendingUpdates int       `json:"pending_updates"`
	PendingWaitMS  int64     `json:"pending_wait_ms"`
	MaxWaitMS      int64     `json:"max_wait_ms"`
	DroppedDelta   uint64    `json:"dropped_delta"`
	DroppedTotal   uint64    `json:"dropped_total"`
}

func (a *app) syncUIDispatchEvidence() {
	stateDir := ""
	if kit.PlatformDesktop && a.winLifecycle.runtimeReady && a.prefs.Developer.Enabled && !a.subsystems.launchOpts.Canary {
		if dir := a.server.cfg.StateDir; dir != "" && !shellui.IsProductionStateDirForTestProcess(dir) {
			stateDir = dir
		}
	}
	a.subsystems.uiDispatch.setEvidenceStateDir(stateDir)
}

func (d *uiMainDispatchState) setEvidenceStateDir(stateDir string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	e := &d.evidence
	if e.stateDir == stateDir {
		return
	}
	if e.alarm != nil && e.alarm.Stop() {
		e.alarm = nil
	}
	d.inFlight = nil
	for i := range d.queue {
		d.queue[i].queuedAt = time.Time{}
	}
	e.stateDir = stateDir
	e.lastReport = time.Time{}
	e.lastDropped = d.dropped
	e.reportedPending = false
	e.highWater = 0
	e.maxWait = 0
}

func (d *uiMainDispatchState) pendingEvidenceLocked() (time.Time, int) {
	updates := d.queue
	pending := len(updates)
	if batch := d.inFlight; batch != nil {
		next := int(batch.next.Load())
		pending += len(batch.updates) - next
		if oldest := firstTimedUIUpdate(batch.updates[next:]); !oldest.IsZero() {
			return oldest, pending
		}
	}
	return firstTimedUIUpdate(updates), pending
}

func firstTimedUIUpdate(updates []queuedUIUpdate) time.Time {
	for _, update := range updates {
		if !update.queuedAt.IsZero() {
			return update.queuedAt
		}
	}
	return time.Time{}
}

func (d *uiMainDispatchState) evidenceDeadlineLocked(now, oldest time.Time) time.Time {
	e := &d.evidence
	if !d.pumping && e.reportedPending {
		// Pair a stalled-pending sample with one recovery sample as soon as the
		// queue drains. Ongoing stalls remain subject to the reporting period.
		return now
	}
	maxWait := e.maxWait
	if batch := d.inFlight; batch != nil {
		maxWait = max(maxWait, time.Duration(batch.maxWait.Load()))
	}
	deadline := now
	if maxWait < uiDispatchSlowWait && e.highWater < uiDispatchHighQueue && d.dropped == e.lastDropped {
		if oldest.IsZero() {
			return time.Time{}
		}
		deadline = oldest.Add(uiDispatchSlowWait)
	}
	if nextReport := e.lastReport.Add(uiDispatchEvidencePeriod); nextReport.After(deadline) {
		deadline = nextReport
	}
	if !d.pumping && deadline.After(now) {
		return time.Time{}
	}
	return deadline
}

func (d *uiMainDispatchState) scheduleEvidenceLocked(now time.Time) {
	e := &d.evidence
	if e.stateDir == "" || e.alarm != nil || e.writing {
		return
	}
	oldest, _ := d.pendingEvidenceLocked()
	if deadline := d.evidenceDeadlineLocked(now, oldest); !deadline.IsZero() {
		e.alarm = time.AfterFunc(deadline.Sub(now), d.recordEvidence)
	}
}

func (d *uiMainDispatchState) finishEvidenceLocked() {
	e := &d.evidence
	if e.stateDir == "" {
		return
	}
	if e.alarm != nil && e.alarm.Stop() {
		e.alarm = nil
	}
	d.scheduleEvidenceLocked(time.Now())
}

func (d *uiMainDispatchState) recordEvidence() {
	d.mu.Lock()
	e := &d.evidence
	e.alarm = nil
	if e.stateDir == "" {
		d.mu.Unlock()
		return
	}
	now := time.Now()
	oldest, pending := d.pendingEvidenceLocked()
	deadline := d.evidenceDeadlineLocked(now, oldest)
	if deadline.IsZero() || deadline.After(now) {
		d.scheduleEvidenceLocked(now)
		d.mu.Unlock()
		return
	}
	var pendingWait time.Duration
	if !oldest.IsZero() {
		pendingWait = now.Sub(oldest)
	}
	state := "observed"
	if pendingWait >= uiDispatchSlowWait {
		state = "pending"
	} else if !d.pumping && e.reportedPending {
		state = "recovered"
	}
	maxWait := e.maxWait
	if batch := d.inFlight; batch != nil {
		maxWait = max(maxWait, time.Duration(batch.maxWait.Swap(0)))
	}
	record := uiDispatchRecord{
		At: now.UTC(), Kind: "ui_dispatch", PID: os.Getpid(), State: state,
		QueueDepth: len(d.queue), QueueHighWater: max(e.highWater, len(d.queue)), PendingUpdates: pending,
		PendingWaitMS: pendingWait.Milliseconds(), MaxWaitMS: maxWait.Milliseconds(),
		DroppedDelta: d.dropped - e.lastDropped, DroppedTotal: d.dropped,
	}
	stateDir := e.stateDir
	e.writing = true
	e.lastReport = now
	e.lastDropped = d.dropped
	e.reportedPending = state == "pending" || (e.reportedPending && d.pumping)
	e.highWater = 0
	e.maxWait = 0
	d.mu.Unlock()

	_ = resourcediag.AppendUI(stateDir, record)

	d.mu.Lock()
	e.writing = false
	d.scheduleEvidenceLocked(time.Now())
	d.mu.Unlock()
}
