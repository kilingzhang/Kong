// Package resourcediag records bounded, local evidence for desktop resource incidents.
package resourcediag

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"runtime"
	"strings"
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
	Started   int64  `json:"start_unix_us,omitempty"`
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
	dir             string
	uiPIDs          func() []int
	enabledFn       func() bool
	onError         func(error)
	sampleOwned     func(samplingRequest) (SampleData, error)
	protection      ProtectionOptions
	discover        func([]Process, map[int]Event) map[int]MarkerOwnership
	requests        chan recheckRequest
	stopped         chan struct{}
	wake            chan struct{}
	pressure        chan struct{}
	pressureEvents  pressureBatch
	mu              sync.Mutex
	closed          bool
	roots           map[int]Event
	rebindings      map[Identity]bool
	ownership       ownershipSnapshot
	sessionActivity map[string]SessionActivity
	turns           map[turnKey]bool
	ended           map[turnKey]bool
	pending         []timedEvent
	dropped         int
	protectionLog   []any
	lostProtection  int
	settleUntil     time.Time
	wantSample      bool
	discoveryPasses int // bounded follow-up after shared tools detach from a turn
	readMemory      func() ServerMemory
	releaseMemory   func()
	releasedAt      time.Time // only the worker uses it
}

func New(dir string, uiPIDs func() []int, onError func(error)) *Recorder {
	if (runtime.GOOS != "darwin" && runtime.GOOS != "windows") || dir == "" {
		return nil
	}
	return &Recorder{dir: dir, uiPIDs: uiPIDs, onError: onError, sampleOwned: sampleOwned, requests: make(chan recheckRequest, 16), stopped: make(chan struct{}),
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
		if e.Started == 0 {
			if identity, err := ProcessIdentity(e.PID); err == nil {
				e.Started = identity.Started
			}
		}
		if e.Started > 0 {
			previous, registered := r.roots[e.PID]
			if registered && previous.Started == e.Started &&
				(previous.SessionID != e.SessionID || previous.Group != e.Group) {
				if r.rebindings == nil {
					r.rebindings = make(map[Identity]bool)
				}
				r.rebindings[Identity{PID: e.PID, Started: e.Started}] = true
				r.ownership = ownershipSnapshot{}
			}
			r.roots[e.PID] = e
		}
		r.wantSample = true
	case "root_exit":
		if e.PID <= 0 {
			return
		}
		if root, ok := r.roots[e.PID]; ok && root.Group == e.Group {
			if e.Started > 0 && e.Started == root.Started {
				delete(r.roots, e.PID)
			} else if e.Started == 0 && root.SessionID == e.SessionID {
				// An unversioned exit notification must not delete a
				// live replacement that reused this numeric PID.
				if identity, err := ProcessIdentity(e.PID); err == nil && identity.Started != root.Started {
					delete(r.roots, e.PID)
				}
			}
		}
		r.wantSample = true
	case "turn_start":
		if len(r.turns) == 0 || r.protection.Limits != nil {
			r.wantSample = true
		}
		r.turns[key] = true
	case "turn_end":
		delete(r.turns, key)
		r.ended[key] = true
		r.settleUntil = now.Add(settlePeriod)
		r.wantSample = true
	case "tool_start", "tool_end":
		r.wantSample = r.wantSample || r.protection.Limits != nil
	default:
		return
	}
	if (e.Kind == "turn_end" || e.Kind == "tool_end") && (e.Group == "codex" || e.Group == "antigravity") &&
		e.SessionID != "" && r.discover != nil && r.protection.Limits != nil && r.protection.Limits(e.SessionID).enabled() {
		// A short turn can finish between samples, before its background shell opens its marker.
		r.discoveryPasses = 2
	}
	if len(r.pending) < eventLimit {
		r.pending = append(r.pending, timedEvent{now.UTC(), e})
	} else {
		r.dropped++
	}
	r.signalWake()
}

// RecordProtectionTransition queues the new phase of a persisted incident.
func (r *Recorder) RecordProtectionTransition(event Exceedance, phase, reason string) {
	if r == nil {
		return
	}
	r.recordProtection(protectionTransition{
		At: time.Now().UTC(), Kind: "session_resource_transition", HostID: r.protection.HostID,
		SessionID: boundedID(event.SessionID), TurnID: boundedID(event.TurnID),
		TriggeredAt: event.At, Phase: boundedID(phase), Reason: boundedID(reason),
	})
}

// RecordToolLimitExit uses the protection log even with detailed diagnostics off.
func (r *Recorder) RecordToolLimitExit(outcome ToolLimitExit) {
	if r == nil {
		return
	}
	outcome.SessionID = boundedID(outcome.SessionID)
	r.recordProtection(struct {
		At     time.Time `json:"ts"`
		Kind   string    `json:"kind"`
		HostID string    `json:"host_id,omitempty"`
		ToolLimitExit
	}{At: time.Now().UTC(), Kind: "tool_limit_exit", HostID: r.protection.HostID, ToolLimitExit: outcome})
}

func (r *Recorder) recordProtection(record any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	if len(r.protectionLog) < eventLimit {
		r.protectionLog = append(r.protectionLog, record)
	} else {
		r.lostProtection++
	}
	r.signalWake()
}

// RefreshProtection re-evaluates existing work after a settings change.
func (r *Recorder) RefreshProtection() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.closed && (len(r.roots) > 0 || len(r.turns) > 0) {
		r.wantSample = true
		r.signalWake()
	}
}

func (r *Recorder) signalWake() {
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

// ConfigureProtection installs the execution host's policy before Start.
func (r *Recorder) ConfigureProtection(opts ProtectionOptions) {
	if r != nil {
		r.protection = opts
	}
}

// SetDiscovery installs the shared-provider ownership lookup before Start.
func (r *Recorder) SetDiscovery(discover func([]Process, map[int]Event) map[int]MarkerOwnership) {
	if r != nil {
		r.discover = discover
	}
}

// SetEnabledFunc installs an in-memory preference reader (such as kongd's
// MeshProfile.Developer.Enabled) so resource diagnostics never poll local JSON files.
func (r *Recorder) SetEnabledFunc(fn func() bool) {
	if r != nil {
		r.enabledFn = fn
	}
}

func (r *Recorder) notePressure(event PressureEvent) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	r.pressureEvents.add(event)
	select {
	case r.pressure <- struct{}{}:
	default:
	}
}

// Start subscribes once. Its stop function joins the worker and flushes
// pending records before the server tears down its state directory.
func (r *Recorder) Start() func() {
	if r == nil {
		return func() {}
	}
	unwatch, err := WatchPressureEvents(r.notePressure)
	if err != nil {
		r.report(err)
	}
	done := make(chan struct{})
	go func() { defer close(r.stopped); r.run(done) }()
	return sync.OnceFunc(func() {
		if unwatch != nil {
			unwatch()
		}
		r.mu.Lock()
		r.closed = true
		r.mu.Unlock()
		close(done)
		<-r.stopped
	})
}

func (r *Recorder) report(err error) {
	if r.onError != nil && err != nil {
		r.onError(err)
	}
}

type recorderTimer struct {
	timer *time.Timer
	tick  <-chan time.Time
	due   time.Time
}

func (t *recorderTimer) arm(at time.Time) {
	if t.tick != nil && !at.Before(t.due) {
		return
	}
	t.due = at
	if t.timer == nil {
		t.timer = time.NewTimer(time.Until(at))
	} else {
		t.timer.Reset(time.Until(at))
	}
	t.tick = t.timer.C
}

func (t *recorderTimer) fired() {
	if t.timer != nil {
		t.timer.Stop()
	}
	t.tick = nil
}

func (t *recorderTimer) stop() {
	if t.timer != nil {
		t.timer.Stop()
	}
}

type recorderRunState struct {
	history          sampleHistory
	monitor          protectionMonitor
	activity         activityTracker
	swap             hostSwapHistory
	retained         map[int]Process
	requests         []recheckRequest
	lastAttempt      time.Time
	nextSample       time.Time
	lastError        time.Time
	nextPressureScan time.Time
	pressured        bool
	baseline         bool
}

type recorderSamplePassInput struct {
	now              time.Time
	roots            map[int]Event
	ended            map[turnKey]bool
	turns            map[turnKey]bool
	rebindings       map[Identity]bool
	pressureEvents   pressureBatch
	details          *bytes.Buffer
	essential        *json.Encoder
	getLimits        func(string) Limits
	baseDiag         bool
	activeOrSettling bool
	finishDiscovery  bool
	noticeDue        bool
	recheck          bool
}

func (r *Recorder) run(done <-chan struct{}) {
	st := recorderRunState{baseline: true}
	prefs := loggingPreference{path: strings.TrimSpace(os.Getenv("KONG_PREFERENCES_PATH"))}
	isEnabled := func() bool {
		if prefs.path != "" {
			return prefs.enabled()
		}
		if r.enabledFn != nil {
			return r.enabledFn()
		}
		return true
	}
	var rt recorderTimer
	defer rt.stop()
	// Capture the host level once, even if it was already critical when
	// kongd started. A host with no work has no periodic process scan.
	rt.arm(time.Now())
	notices := r.pressure
	getLimits := r.protection.Limits
	for {
		stop := false
		select {
		case <-done:
			stop = true
		case <-r.wake:
			rt.arm(time.Now().Add(eventBatchDelay))
			continue
		case <-notices:
			notices = nil
			rt.arm(st.nextPressureScan)
			continue
		case request := <-r.requests:
			if request.ctx.Err() == nil {
				if len(st.requests) == cap(r.requests) {
					request.result <- recheckResult{err: errors.New("resource sampler is busy")}
				} else {
					st.requests = append(st.requests, request)
					rt.arm(st.lastAttempt.Add(eventBatchDelay))
				}
			}
			continue
		case <-rt.tick:
		}
		rt.fired()
		now := time.Now()
		enabled := isEnabled()

		r.mu.Lock()
		events, lost := r.pending, r.dropped
		r.pending, r.dropped = nil, 0
		protectionLog, lostProtection := r.protectionLog, r.lostProtection
		r.protectionLog, r.lostProtection = nil, 0
		active := len(r.turns) > 0
		settling := now.Before(r.settleUntil)
		early := r.wantSample && (st.lastAttempt.IsZero() || now.Sub(st.lastAttempt) >= pressureInterval)
		noticePending := notices == nil
		noticeDue := noticePending && !now.Before(st.nextPressureScan)
		periodic := !st.nextSample.IsZero() && !now.Before(st.nextSample)
		recheck := len(st.requests) > 0 && !now.Before(st.lastAttempt.Add(eventBatchDelay))
		sampleNow := !stop && (st.baseline || noticeDue || early || periodic || recheck)
		var roots map[int]Event
		var ended, turns map[turnKey]bool
		var rebindings map[Identity]bool
		var pressureEvents pressureBatch
		finishDiscovery := false
		if (sampleNow && noticeDue) || stop {
			pressureEvents, r.pressureEvents = r.pressureEvents, pressureBatch{}
			select {
			case <-r.pressure:
			default:
			}
			notices = r.pressure
			st.nextPressureScan = now.Add(pressureInterval)
		}
		if sampleNow {
			finishDiscovery = r.discoveryPasses > 0
			if finishDiscovery {
				r.discoveryPasses--
			}
			roots = maps.Clone(r.roots)
			turns = maps.Clone(r.turns)
			ended, r.ended = r.ended, make(map[turnKey]bool)
			rebindings, r.rebindings = r.rebindings, nil
			r.wantSample = false
		}
		if !enabled {
			clear(r.ended)
		}
		deferredSample := r.wantSample
		r.mu.Unlock()

		var details, essentials bytes.Buffer
		essential := json.NewEncoder(&essentials)
		for _, record := range protectionLog {
			_ = essential.Encode(record)
		}
		if lostProtection > 0 {
			_ = essential.Encode(map[string]any{
				"ts": now.UTC(), "kind": "protection_records_dropped", "count": lostProtection,
			})
		}
		if enabled {
			enc := json.NewEncoder(&details)
			for _, ev := range events {
				_ = enc.Encode(ev)
			}
			if lost > 0 {
				_ = enc.Encode(map[string]any{"ts": now.UTC(), "kind": "events_dropped", "count": lost})
			}
		} else {
			st.history = sampleHistory{}
		}
		if sampleNow {
			var detailsPtr *bytes.Buffer
			if enabled {
				detailsPtr = &details
			}
			r.executeRecorderSamplePass(&st, recorderSamplePassInput{
				now:              now,
				roots:            roots,
				ended:            ended,
				turns:            turns,
				rebindings:       rebindings,
				pressureEvents:   pressureEvents,
				details:          detailsPtr,
				essential:        essential,
				getLimits:        getLimits,
				baseDiag:         st.baseline || active || settling || early || noticeDue,
				activeOrSettling: active || settling,
				finishDiscovery:  finishDiscovery,
				noticeDue:        noticeDue,
				recheck:          recheck,
			})
		}
		if stop && pressureEvents.Count > 0 {
			_ = essential.Encode(pressureRecord{
				At: now.UTC(), Kind: "host_pressure", HostID: r.protection.HostID, Pressure: PressureUnknown,
				Highest: pressureEvents.highest(), Recovery: pressureEvents.Flags&PressureFlagNormal != 0,
				pressureBatch: pressureEvents,
			})
		}
		if details.Len() > 0 {
			r.report(appendBatch(r.dir, "server", details.Bytes(), serverLogLimit))
		}
		if essentials.Len() > 0 {
			r.report(appendProtectionLog(r.dir, essentials.Bytes()))
		}
		if stop {
			return
		}
		if deferredSample {
			rt.arm(st.lastAttempt.Add(pressureInterval))
		}
		if !st.nextSample.IsZero() {
			rt.arm(st.nextSample)
		}
		if notices == nil {
			rt.arm(st.nextPressureScan)
		}
		if len(st.requests) > 0 {
			rt.arm(st.lastAttempt.Add(eventBatchDelay))
		}
	}
}

func (r *Recorder) executeRecorderSamplePass(st *recorderRunState, in recorderSamplePassInput) {
	// Measure from the actual sample, not the time its timer fired.
	now := time.Now()
	st.lastAttempt = now
	st.nextSample = time.Time{}
	enabled := in.details != nil
	for pid, process := range st.retained {
		if in.rebindings[Identity{PID: process.RootPID, Started: process.RootStarted}] {
			delete(st.retained, pid)
		}
	}
	protected := in.finishDiscovery || (in.getLimits != nil && protectionActive(in.roots, in.turns, st.retained, in.getLimits))
	diagnostic := enabled && (in.baseDiag || protected)
	request := samplingRequest{
		roots: in.roots, retained: st.retained, diagnostic: diagnostic,
		withTable: diagnostic || in.recheck || (protected && (len(in.roots) > 0 || len(st.retained) > 0)),
	}
	if protected || in.recheck {
		request.discover = r.discover
	}
	if in.recheck {
		request.discover = newRecoveryDiscovery(request.discover, st.requests)
	}
	if diagnostic {
		if r.uiPIDs != nil {
			for _, pid := range r.uiPIDs() {
				addDiagnosticRoot(in.roots, pid, "ui")
			}
		}
		addDiagnosticRoot(in.roots, os.Getpid(), "server")
	}
	data, err := r.sampleOwned(request)
	r.mu.Lock()
	liveRoots := maps.Clone(r.roots)
	moreDiscovery := r.discoveryPasses > 0
	if err != nil {
		r.ownership = ownershipSnapshot{}
		r.sessionActivity = nil
	} else if request.withTable && in.getLimits != nil {
		discardChangedOwnership(data.Processes, in.roots, liveRoots, r.rebindings)
		r.ownership = newOwnershipSnapshot(now, data.Processes)
	}
	r.mu.Unlock()
	st.pressured = data.Pressure == PressureWarning || data.Pressure == PressureCritical
	if st.pressured && (in.noticeDue || st.baseline) {
		r.releaseUnderPressure(now)
	}
	swapIn, swapOut := st.swap.update(now, data)
	if in.noticeDue || (st.baseline && st.pressured) {
		_ = in.essential.Encode(pressureRecord{
			At: now.UTC(), Kind: "host_pressure", HostID: r.protection.HostID, Pressure: data.Pressure,
			Highest: in.pressureEvents.highest(), Recovery: in.pressureEvents.Flags&PressureFlagNormal != 0,
			SwapInPerSecond: swapIn, SwapOutPerSecond: swapOut, pressureBatch: in.pressureEvents,
		})
	}
	st.baseline = false
	if err == nil {
		var actSnap map[string]SessionActivity
		if request.withTable {
			st.retained = retainProcesses(data, enabled)
			r.forgetExitedRoots(liveRoots, data.Live, in.roots)
			actSnap = st.activity.update(now, data)
		} else {
			st.activity.invalidate()
		}
		r.mu.Lock()
		r.sessionActivity = actSnap
		r.mu.Unlock()
		var readings map[string]sessionReading
		if in.getLimits != nil && request.withTable {
			var exceeded []Exceedance
			readings, exceeded = st.monitor.evaluate(now, data, in.turns, in.getLimits)
			for _, e := range exceeded {
				record := e
				record.Processes = record.Processes[:min(32, len(record.Processes))]
				_ = in.essential.Encode(struct {
					Kind   string `json:"kind"`
					HostID string `json:"host_id,omitempty"`
					Exceedance
				}{"session_resource_exceeded", r.protection.HostID, record})
				if e.Mode == ModeEnforce && r.protection.OnExceeded != nil {
					r.protection.OnExceeded(e)
				}
			}
		}
		if enabled {
			row := st.history.summarize(now, data, in.roots, in.ended)
			row.PressureNotification = in.noticeDue
			row.SwapInPerSecond, row.SwapOutPerSecond = swapIn, swapOut
			row.setActiveTurns(in.turns)
			row.setSessionReadings(readings)
			if r.readMemory != nil {
				memory := r.readMemory()
				row.ServerMemory = &memory
			}
			_ = json.NewEncoder(in.details).Encode(row)
		}
		if in.recheck {
			for _, request := range st.requests {
				event := request.event
				limits := in.getLimits(event.SessionID)
				if limits.cpuEnabled() || limits.MemoryBytes > 0 {
					event.Limits = limits
				}
				request.result <- checkReading(event, data.Live, readings[event.SessionID])
			}
		}
	} else {
		st.monitor.invalidate()
		st.activity.invalidate()
		st.swap = hostSwapHistory{}
		if enabled {
			// A failed table read cannot show that a child exited.
			r.mu.Lock()
			maps.Copy(r.ended, in.ended)
			r.mu.Unlock()
			_ = json.NewEncoder(in.details).Encode(map[string]any{"ts": now.UTC(), "kind": "sample_unavailable", "pressure": data.Pressure})
		}
		if st.lastError.IsZero() || now.Sub(st.lastError) >= time.Minute {
			r.report(err)
			st.lastError = now
		}
		if in.recheck {
			for _, request := range st.requests {
				request.result <- recheckResult{err: err}
			}
		}
	}
	if in.recheck {
		st.requests = nil
	}
	// Check the post-sample set so the protection timer stops as
	// soon as the last confirmed background or terminal job exits.
	stillProtected := in.getLimits != nil && protectionActive(liveRoots, in.turns, st.retained, in.getLimits)
	switch {
	case st.monitor.needsMemoryConfirmation() && stillProtected:
		st.nextSample = now.Add(memoryConfirmInterval)
	case stillProtected || moreDiscovery, enabled && st.pressured && in.activeOrSettling:
		st.nextSample = now.Add(pressureInterval)
	case enabled && in.activeOrSettling:
		st.nextSample = now.Add(activeInterval)
	}
}

// SessionActivity returns the latest verified process-activity snapshot for sessionID
// when a recent process table sample is available.
func (r *Recorder) SessionActivity(sessionID string) (SessionActivity, bool) {
	if r == nil || sessionID == "" {
		return SessionActivity{}, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || len(r.sessionActivity) == 0 {
		return SessionActivity{}, false
	}
	act, ok := r.sessionActivity[sessionID]
	if !ok || !saneInterval(time.Now(), act.SampledAt, maxActivityInterval) {
		return SessionActivity{}, false
	}
	return act, true
}

func addDiagnosticRoot(roots map[int]Event, pid int, group string) {
	if _, ok := roots[pid]; !ok {
		if identity, err := ProcessIdentity(pid); err == nil && identity.Started > 0 {
			roots[pid] = Event{PID: pid, Started: identity.Started, Group: group}
		}
	}
}

func protectionActive(roots map[int]Event, turns map[turnKey]bool, retained map[int]Process, limits func(string) Limits) bool {
	for key := range turns {
		if key.session != "" && limits(key.session).enabled() {
			return true
		}
	}
	for _, root := range roots {
		if root.SessionID != "" && root.Started > 0 && limits(root.SessionID).enabled() {
			return true
		}
	}
	for _, process := range retained {
		if process.SessionID != "" && limits(process.SessionID).enabled() {
			return true
		}
	}
	return false
}

func retainProcesses(data SampleData, diagnostic bool) map[int]Process {
	retained := make(map[int]Process)
	for _, p := range data.Processes {
		if !p.recoveredMarker && (p.SessionID != "" || diagnostic) {
			retained[p.PID] = p
		}
	}
	return retained
}

func discardChangedOwnership(processes []Process, sampled, current map[int]Event, rebindings map[Identity]bool) {
	for i := range processes {
		process := &processes[i]
		root, live := current[process.RootPID]
		if rebindings[Identity{PID: process.RootPID, Started: process.RootStarted}] ||
			(live && root != sampled[process.RootPID]) {
			// A newer registration may belong to a different session.
			// Exclude this reading from both decisions and work handles.
			process.Unverified = true
			process.CPUAvailable, process.FootprintAvailable = false, false
		}
	}
}

func (r *Recorder) forgetExitedRoots(current map[int]Event, live map[int]int64, roots map[int]Event) {
	if live == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for pid, root := range roots {
		if started, present := live[pid]; (!present || (started > 0 && started != root.Started)) && r.roots[pid] == root {
			delete(r.roots, pid)
			delete(current, pid)
		}
	}
}
