// Package resourcediag records bounded, local evidence for desktop resource incidents.
package resourcediag

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"
)

// Event contains identifiers and tool categories only. Commands, arguments,
// paths, results and conversation text do not belong here.
type Event struct {
	Kind      string `json:"kind"`
	Group     string `json:"group,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	TurnID    string `json:"turn_id,omitempty"`
	Tool      string `json:"tool,omitempty"`
	ToolID    string `json:"tool_id,omitempty"`
	PID       int    `json:"pid,omitempty"`
}

type timedEvent struct {
	TS time.Time `json:"ts"`
	Event
}

type turnKey struct{ session, turn string }

const (
	activeInterval   = 15 * time.Second
	pressureInterval = 2 * time.Second
	settlePeriod     = time.Minute
	eventBatchDelay  = 250 * time.Millisecond
	eventLimit       = 512
)

// Recorder keeps launch callbacks free of disk I/O. One worker batches
// lifecycle records and owns all process sampling for a server instance.
type Recorder struct {
	dir         string
	uiPIDs      func() []int
	onError     func(error)
	sample      func(map[int]string, map[int]Process) (SampleData, error)
	wake        chan struct{}
	pressure    chan struct{}
	mu          sync.Mutex
	closed      bool
	roots       map[int]Event
	turns       map[turnKey]bool
	ended       map[turnKey]bool
	pending     []timedEvent
	dropped     int
	settleUntil time.Time
	wantSample  bool
}

func New(dir string, uiPIDs func() []int, onError func(error)) *Recorder {
	if runtime.GOOS != "darwin" || dir == "" {
		return nil
	}
	return &Recorder{dir: dir, uiPIDs: uiPIDs, onError: onError, sample: SampleTracked,
		roots: map[int]Event{}, turns: map[turnKey]bool{}, ended: map[turnKey]bool{},
		wake: make(chan struct{}, 1), pressure: make(chan struct{}, 1)}
}

// Record may run inside provider locks. Maintain authoritative lifecycle state
// even if an event flood exceeds the bounded detail queue.
func (r *Recorder) Record(e Event) {
	if r == nil {
		return
	}
	e.SessionID = boundedID(e.SessionID)
	e.TurnID = boundedID(e.TurnID)
	e.ToolID = boundedID(e.ToolID)
	now := time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	key := turnKey{e.SessionID, e.TurnID}
	switch e.Kind {
	case "root_start":
		if e.PID <= 0 {
			return
		}
		r.roots[e.PID] = e
		r.wantSample = true
	case "root_exit":
		if e.PID <= 0 {
			return
		}
		if root, ok := r.roots[e.PID]; ok && root.Group == e.Group && root.SessionID == e.SessionID {
			delete(r.roots, e.PID)
		}
		r.wantSample = true
	case "turn_start":
		if len(r.turns) == 0 {
			r.wantSample = true
		}
		r.turns[key] = true
	case "turn_end":
		delete(r.turns, key)
		r.ended[key] = true
		r.settleUntil = now.Add(settlePeriod)
		r.wantSample = true
	case "tool_start", "tool_end":
	default:
		return
	}
	if len(r.pending) < eventLimit {
		r.pending = append(r.pending, timedEvent{now.UTC(), e})
	} else {
		r.dropped++
	}
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// Keep malformed provider identifiers from filling a whole log batch while
// preserving correlation across start, end and process observations.
func boundedID(id string) string {
	if len(id) <= 192 {
		return id
	}
	sum := sha256.Sum256([]byte(id))
	return "sha256-" + hex.EncodeToString(sum[:])
}

// Start subscribes once. Its stop function joins the worker and flushes
// pending records before the server tears down its state directory.
func (r *Recorder) Start() func() {
	if r == nil {
		return func() {}
	}
	unwatch, err := WatchPressure(func() {
		select {
		case r.pressure <- struct{}{}:
		default:
		}
	})
	if err != nil {
		r.report(err)
	}
	done := make(chan struct{})
	stopped := make(chan struct{})
	go func() { defer close(stopped); r.run(done) }()
	return sync.OnceFunc(func() {
		if unwatch != nil {
			unwatch()
		}
		r.mu.Lock()
		r.closed = true
		r.mu.Unlock()
		close(done)
		<-stopped
	})
}

func (r *Recorder) report(err error) {
	if r.onError != nil && err != nil {
		r.onError(err)
	}
}

func (r *Recorder) run(done <-chan struct{}) {
	var history sampleHistory
	var lastAttempt time.Time
	var nextSample time.Time
	prefsPath := os.Getenv("KONG_PREFERENCES_PATH")
	if prefsPath == "" {
		prefsPath = filepath.Join(r.dir, "preferences.json")
	}
	prefs := loggingPreference{path: prefsPath}
	var timer *time.Timer
	var tick <-chan time.Time
	var due time.Time
	arm := func(at time.Time) {
		if tick != nil && !at.Before(due) {
			return
		}
		due = at
		if timer == nil {
			timer = time.NewTimer(time.Until(at))
		} else {
			timer.Reset(time.Until(at))
		}
		tick = timer.C
	}
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	// One baseline also detects a server launched during an existing incident.
	arm(time.Now())
	pressured := false
	notices := r.pressure
	var nextPressureScan time.Time
	var lastError time.Time
	for {
		stop := false
		select {
		case <-done:
			stop = true
		case <-r.wake:
			arm(time.Now().Add(eventBatchDelay))
			continue
		case <-notices:
			// Keep one pending notification until its scan. Additional
			// callbacks coalesce in the buffered channel without waking us.
			notices = nil
			arm(nextPressureScan)
			continue
		case <-tick:
		}
		if timer != nil {
			timer.Stop()
		}
		tick = nil
		now := time.Now()
		enabled := prefs.enabled()
		r.mu.Lock()
		events, lost := r.pending, r.dropped
		r.pending, r.dropped = nil, 0
		active := len(r.turns) > 0
		settling := now.Before(r.settleUntil)
		// Do not turn a burst of child launches into a burst of whole-machine scans.
		early := r.wantSample && (lastAttempt.IsZero() || now.Sub(lastAttempt) >= pressureInterval)
		noticePending := notices == nil
		noticeDue := noticePending && !now.Before(nextPressureScan)
		sampleNow := !stop && enabled && (noticeDue || early || nextSample.IsZero() || !now.Before(nextSample))
		var roots map[int]Event
		var ended map[turnKey]bool
		var turns map[turnKey]bool
		if sampleNow {
			roots = maps.Clone(r.roots)
			turns = maps.Clone(r.turns)
			ended, r.ended = r.ended, make(map[turnKey]bool)
			r.wantSample = false
		}
		if !enabled {
			clear(r.ended)
			r.wantSample = false
		}
		deferredSample := r.wantSample
		r.mu.Unlock()
		if noticePending && (sampleNow || !enabled) {
			select {
			case <-r.pressure:
			default:
			}
			notices = r.pressure
			nextPressureScan = now.Add(pressureInterval)
		}
		if !enabled {
			if stop {
				return
			}
			history = sampleHistory{}
			nextSample = time.Time{}
			pressured = false
			continue
		}

		var batch bytes.Buffer
		enc := json.NewEncoder(&batch)
		for _, ev := range events {
			_ = enc.Encode(ev)
		}
		if lost > 0 {
			_ = enc.Encode(map[string]any{"ts": now.UTC(), "kind": "events_dropped", "count": lost})
		}
		if sampleNow {
			pids := make(map[int]string, len(roots)+1)
			for pid, e := range roots {
				pids[pid] = e.Group
			}
			if r.uiPIDs != nil {
				for _, pid := range r.uiPIDs() {
					pids[pid] = "ui"
				}
			}
			pids[os.Getpid()] = "server"
			lastAttempt = now
			data, err := r.sample(pids, history.processes)
			pressured = data.Pressure == PressureWarning || data.Pressure == PressureCritical
			if err == nil {
				row := history.summarize(now, data, roots, ended)
				row.PressureNotification = noticePending
				row.setActiveTurns(turns)
				_ = enc.Encode(row)
			} else {
				// A failed process-table read cannot establish that a child exited.
				// Retain identities and ended turns until the next successful read.
				r.mu.Lock()
				maps.Copy(r.ended, ended)
				r.mu.Unlock()
				_ = enc.Encode(map[string]any{"ts": now.UTC(), "kind": "sample_unavailable", "pressure": data.Pressure})
			}
			if err != nil && (lastError.IsZero() || now.Sub(lastError) >= time.Minute) {
				r.report(err)
				lastError = now
			}
			interval := activeInterval
			if pressured {
				interval = pressureInterval
				nextPressureScan = now.Add(pressureInterval)
			}
			nextSample = now.Add(interval)
		}
		if batch.Len() > 0 {
			r.report(appendBatch(r.dir, "server", batch.Bytes(), serverLogLimit))
		}
		if stop {
			return
		}
		if deferredSample {
			arm(lastAttempt.Add(pressureInterval))
		}
		if active || settling || pressured {
			arm(nextSample)
		}
		if notices == nil {
			arm(nextPressureScan)
		}
	}
}
