package resourcediag

import (
	"cmp"
	"slices"
	"time"
)

const maxActivityInterval = 3 * activeInterval

var activityStaticWindow = 30 * time.Second

// SessionActivity summarizes recent verified process-tree activity for one session.
type SessionActivity struct {
	SampledAt         time.Time
	ProcessCount      int
	TotalCPUPercent   float64
	TotalMemoryBytes  uint64
	TopProcessName    string
	TopProcessPID     int
	TopProcessCPU     float64
	SingleCoreSpinFor time.Duration
	IdleHungFor       time.Duration
	LastProgressAt    time.Time
}

type sessionActivityWindow struct {
	treeHash          uint64
	lastTreeChangeAt  time.Time
	anchorMemory      uint64
	lastMemShiftAt    time.Time
	singleCoreSpinFor time.Duration
	idleHungFor       time.Duration
	lastProgressAt    time.Time
}

type sessionProcessAggregate struct {
	identities  []Identity
	count       int
	totalCPU    float64
	allCPUKnown bool
	totalMemory uint64
	topName     string
	topPID      int
	topCPU      float64
	topMemory   uint64
}

type activityTracker struct {
	at       time.Time
	previous map[int]Process
	sessions map[string]*sessionActivityWindow
}

func (t *activityTracker) invalidate() {
	t.at = time.Time{}
	t.previous = nil
	for _, w := range t.sessions {
		w.singleCoreSpinFor = 0
		w.idleHungFor = 0
	}
}

func (t *activityTracker) update(now time.Time, data SampleData) map[string]SessionActivity {
	interval := now.Sub(t.at)
	validInterval := saneInterval(now, t.at, maxActivityInterval)
	if !validInterval {
		t.invalidate()
	}

	current, aggs := aggregateSessionProcesses(data.Processes, t.previous, interval, validInterval)
	t.at = now
	t.previous = current

	if len(aggs) == 0 {
		clear(t.sessions)
		return nil
	}
	if t.sessions == nil {
		t.sessions = make(map[string]*sessionActivityWindow, len(aggs))
	}

	out := make(map[string]SessionActivity, len(aggs))
	for sid, agg := range aggs {
		out[sid] = t.evaluateSessionWindow(sid, now, interval, validInterval, agg)
	}
	for sid := range t.sessions {
		if _, alive := out[sid]; !alive {
			delete(t.sessions, sid)
		}
	}
	return out
}

func aggregateSessionProcesses(
	processes []Process,
	previous map[int]Process,
	interval time.Duration,
	validInterval bool,
) (map[int]Process, map[string]*sessionProcessAggregate) {
	current := make(map[int]Process, len(processes))
	var aggs map[string]*sessionProcessAggregate
	for _, p := range processes {
		if p.SessionID == "" || p.Unverified || p.Started <= 0 {
			continue
		}
		if _, dup := current[p.PID]; dup {
			continue
		}
		current[p.PID] = p

		if aggs == nil {
			aggs = make(map[string]*sessionProcessAggregate)
		}
		agg := aggs[p.SessionID]
		if agg == nil {
			agg = &sessionProcessAggregate{allCPUKnown: true}
			aggs[p.SessionID] = agg
		}
		agg.count++
		agg.identities = append(agg.identities, Identity{PID: p.PID, Started: p.Started})
		if p.FootprintAvailable {
			agg.totalMemory += p.Footprint
		}

		procCPU := 0.0
		procCPUKnown := false
		if old, seen := previous[p.PID]; validInterval && seen &&
			p.Started == old.Started && p.SessionID == old.SessionID &&
			p.CPUAvailable && old.CPUAvailable && p.CPUNanos >= old.CPUNanos {
			procCPU = 100 * float64(p.CPUNanos-old.CPUNanos) / float64(interval)
			procCPUKnown = true
			agg.totalCPU += procCPU
		} else {
			agg.allCPUKnown = false
		}
		if isHigherTopProcess(p, procCPU, procCPUKnown, agg) {
			agg.topName = p.Name
			agg.topPID = p.PID
			agg.topCPU = procCPU
			agg.topMemory = p.Footprint
		}
	}
	return current, aggs
}

func isHigherTopProcess(p Process, procCPU float64, procCPUKnown bool, agg *sessionProcessAggregate) bool {
	if agg.topPID == 0 {
		return true
	}
	if procCPUKnown && procCPU != agg.topCPU {
		return procCPU > agg.topCPU
	}
	if p.Footprint != agg.topMemory {
		return p.Footprint > agg.topMemory
	}
	return p.PID < agg.topPID
}

func (t *activityTracker) evaluateSessionWindow(
	sid string,
	now time.Time,
	interval time.Duration,
	validInterval bool,
	agg *sessionProcessAggregate,
) SessionActivity {
	treeHash := hashSessionIdentities(agg.identities)
	w := t.sessions[sid]
	if w == nil {
		w = &sessionActivityWindow{
			treeHash:         treeHash,
			lastTreeChangeAt: now,
			anchorMemory:     agg.totalMemory,
			lastMemShiftAt:   now,
			lastProgressAt:   now,
		}
		t.sessions[sid] = w
	} else {
		if treeHash != w.treeHash {
			w.treeHash = treeHash
			w.lastTreeChangeAt = now
			w.lastProgressAt = now
		}
		if memoryShifted(agg.totalMemory, w.anchorMemory) {
			w.anchorMemory = agg.totalMemory
			w.lastMemShiftAt = now
			w.lastProgressAt = now
		}
	}

	treeStatic := now.Sub(w.lastTreeChangeAt) >= activityStaticWindow
	memStatic := now.Sub(w.lastMemShiftAt) >= activityStaticWindow
	switch {
	case !treeStatic || !memStatic:
		w.singleCoreSpinFor = 0
		w.idleHungFor = 0
	case validInterval && agg.allCPUKnown:
		switch {
		case agg.topCPU >= 85.0 && agg.topCPU <= 115.0 && agg.totalCPU <= 125.0:
			w.singleCoreSpinFor += interval
			w.idleHungFor = 0
		case agg.totalCPU < 1.0:
			w.idleHungFor += interval
			w.singleCoreSpinFor = 0
		default:
			w.singleCoreSpinFor = 0
			w.idleHungFor = 0
			w.lastProgressAt = now
		}
	}

	return SessionActivity{
		SampledAt:         now,
		ProcessCount:      agg.count,
		TotalCPUPercent:   agg.totalCPU,
		TotalMemoryBytes:  agg.totalMemory,
		TopProcessName:    agg.topName,
		TopProcessPID:     agg.topPID,
		TopProcessCPU:     agg.topCPU,
		SingleCoreSpinFor: w.singleCoreSpinFor,
		IdleHungFor:       w.idleHungFor,
		LastProgressAt:    w.lastProgressAt,
	}
}

func hashSessionIdentities(ids []Identity) uint64 {
	slices.SortFunc(ids, func(a, b Identity) int {
		if c := cmp.Compare(a.PID, b.PID); c != 0 {
			return c
		}
		return cmp.Compare(a.Started, b.Started)
	})
	var h uint64 = 14695981039346656037
	mixUint := func(v uint64) {
		for i := 0; i < 8; i++ {
			h ^= uint64(byte(v >> (i * 8)))
			h *= 1099511628211
		}
	}
	mixUint(uint64(len(ids)))
	for _, id := range ids {
		mixUint(uint64(id.PID))
		mixUint(uint64(id.Started))
	}
	return h
}

func memoryShifted(cur, anchor uint64) bool {
	diff := cur - anchor
	if anchor > cur {
		diff = anchor - cur
	}
	threshold := max(uint64(4<<20), anchor/20)
	return diff >= threshold
}
