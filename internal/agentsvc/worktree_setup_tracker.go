//go:build !ios && !android

package agentsvc

import (
	"kong/internal/agentproto"
	"slices"
	"sync"
	"time"
)

const (
	worktreeSetupTailLimit     = 4
	worktreeSetupDetailMaxLen  = 200
	worktreeSetupTailLineMax   = 400
	worktreeSetupErrorMaxLen   = 1000
	worktreeSetupDefaultRetain = 30 * time.Second
)

// WorktreeSetupBeginInput initializes tracking for a session's worktree preparation.
type WorktreeSetupBeginInput struct {
	SessionID string
	Branch    string
	BaseRef   string
	Stages    []string
	Cancel    func()
}

// WorktreeSetupStagePatch updates optional fields on a stage.
type WorktreeSetupStagePatch struct {
	Percent *int
	Detail  *string
}

type trackedWorktreeSetup struct {
	snapshot      agentproto.WorktreeSetupSnapshot
	cancelFn      func()
	retentionStop *time.Timer
}

// WorktreeSetupTracker tracks active and recently-finished async worktree setups,
// emitting monotonically sequenced snapshots to a single subscriber callback.
type WorktreeSetupTracker struct {
	onChange          func(sessionID string, snap *agentproto.WorktreeSetupSnapshot)
	retentionDuration time.Duration
	nowFn             func() time.Time

	mu      sync.Mutex
	setups  map[string]*trackedWorktreeSetup
	lastSeq map[string]int64
}

// NewWorktreeSetupTracker constructs a new tracker with 30s finished-snapshot retention.
func NewWorktreeSetupTracker(onChange func(sessionID string, snap *agentproto.WorktreeSetupSnapshot)) *WorktreeSetupTracker {
	return &WorktreeSetupTracker{
		onChange:          onChange,
		retentionDuration: worktreeSetupDefaultRetain,
		nowFn:             time.Now,
		setups:            make(map[string]*trackedWorktreeSetup),
		lastSeq:           make(map[string]int64),
	}
}

func (t *WorktreeSetupTracker) Begin(in WorktreeSetupBeginInput) {
	t.mu.Lock()
	if existing, ok := t.setups[in.SessionID]; ok && existing.retentionStop != nil {
		existing.retentionStop.Stop()
	}
	stageSet := make(map[string]bool, len(in.Stages))
	for _, s := range in.Stages {
		stageSet[s] = true
	}
	var stages []agentproto.WorktreeSetupStage
	for _, id := range agentproto.WorktreeSetupStageOrder {
		if len(stageSet) == 0 || stageSet[id] {
			stages = append(stages, agentproto.WorktreeSetupStage{
				ID:     id,
				Status: agentproto.WorktreeSetupStatusPending,
			})
		}
	}
	seq := int64(0)
	if prev, ok := t.lastSeq[in.SessionID]; ok {
		seq = prev + 1
	}
	t.lastSeq[in.SessionID] = seq

	snap := agentproto.WorktreeSetupSnapshot{
		SessionID:   in.SessionID,
		Phase:       agentproto.WorktreeSetupPhaseRunning,
		StartedAtMs: t.nowFn().UnixMilli(),
		Branch:      in.Branch,
		BaseRef:     in.BaseRef,
		Stages:      stages,
		Sequence:    seq,
		Cancellable: in.Cancel != nil,
	}
	t.setups[in.SessionID] = &trackedWorktreeSetup{
		snapshot: snap,
		cancelFn: in.Cancel,
	}
	cp := cloneWorktreeSetupSnapshot(snap)
	cb := t.onChange
	t.mu.Unlock()

	if cb != nil {
		cb(in.SessionID, &cp)
	}
}

func (t *WorktreeSetupTracker) Update(sessionID string, mutate func(*agentproto.WorktreeSetupSnapshot)) {
	t.mu.Lock()
	entry, ok := t.setups[sessionID]
	if !ok {
		t.mu.Unlock()
		return
	}
	mutate(&entry.snapshot)
	entry.snapshot.Sequence++
	t.lastSeq[sessionID] = entry.snapshot.Sequence
	cp := cloneWorktreeSetupSnapshot(entry.snapshot)
	cb := t.onChange
	t.mu.Unlock()

	if cb != nil {
		cb(sessionID, &cp)
	}
}

func (t *WorktreeSetupTracker) SetStageStatus(sessionID, stageID, status, detail string) {
	nowMs := t.nowFn().UnixMilli()
	t.Update(sessionID, func(s *agentproto.WorktreeSetupSnapshot) {
		for i := range s.Stages {
			if s.Stages[i].ID != stageID {
				continue
			}
			if s.Stages[i].StartedAtMs == 0 && status != agentproto.WorktreeSetupStatusPending {
				s.Stages[i].StartedAtMs = nowMs
			}
			if status == agentproto.WorktreeSetupStatusRunning || status == agentproto.WorktreeSetupStatusPending {
				s.Stages[i].EndedAtMs = 0
			} else if s.Stages[i].EndedAtMs == 0 {
				s.Stages[i].EndedAtMs = nowMs
			}
			s.Stages[i].Status = status
			if detail != "" {
				s.Stages[i].Detail = clampSetupRunes(detail, worktreeSetupDetailMaxLen)
			}
			break
		}
	})
}

func (t *WorktreeSetupTracker) PatchStage(sessionID, stageID string, patch WorktreeSetupStagePatch) {
	t.Update(sessionID, func(s *agentproto.WorktreeSetupSnapshot) {
		for i := range s.Stages {
			if s.Stages[i].ID != stageID {
				continue
			}
			if patch.Percent != nil {
				p := max(0, min(100, *patch.Percent))
				s.Stages[i].Percent = &p
			}
			if patch.Detail != nil {
				s.Stages[i].Detail = clampSetupRunes(*patch.Detail, worktreeSetupDetailMaxLen)
			}
			break
		}
	})
}

func (t *WorktreeSetupTracker) AppendTail(sessionID, stageID, line string) {
	clamped := clampSetupRunes(line, worktreeSetupTailLineMax)
	t.Update(sessionID, func(s *agentproto.WorktreeSetupSnapshot) {
		for i := range s.Stages {
			if s.Stages[i].ID != stageID {
				continue
			}
			s.Stages[i].Tail = append(s.Stages[i].Tail, clamped)
			if len(s.Stages[i].Tail) > worktreeSetupTailLimit {
				s.Stages[i].Tail = s.Stages[i].Tail[len(s.Stages[i].Tail)-worktreeSetupTailLimit:]
			}
			break
		}
	})
}

// MarkUncancellable clears the cancel handle right before releasing the agent turn.
func (t *WorktreeSetupTracker) MarkUncancellable(sessionID string) {
	t.mu.Lock()
	entry, ok := t.setups[sessionID]
	if !ok {
		t.mu.Unlock()
		return
	}
	entry.cancelFn = nil
	entry.snapshot.Cancellable = false
	entry.snapshot.Sequence++
	t.lastSeq[sessionID] = entry.snapshot.Sequence
	cp := cloneWorktreeSetupSnapshot(entry.snapshot)
	cb := t.onChange
	t.mu.Unlock()

	if cb != nil {
		cb(sessionID, &cp)
	}
}

// Cancel interrupts an active, cancellable setup preparation.
func (t *WorktreeSetupTracker) Cancel(sessionID string) bool {
	t.mu.Lock()
	entry, ok := t.setups[sessionID]
	if !ok || entry.snapshot.Phase != agentproto.WorktreeSetupPhaseRunning || entry.cancelFn == nil {
		t.mu.Unlock()
		return false
	}
	fn := entry.cancelFn
	entry.cancelFn = nil
	entry.snapshot.Cancellable = false
	t.mu.Unlock()

	fn()
	return true
}

// Finish finalizes a setup attempt and schedules retention cleanup after retentionDuration.
func (t *WorktreeSetupTracker) Finish(sessionID, phase, errMsg string) *agentproto.WorktreeSetupSnapshot {
	nowMs := t.nowFn().UnixMilli()
	t.mu.Lock()
	entry, ok := t.setups[sessionID]
	if !ok {
		t.mu.Unlock()
		return nil
	}
	entry.cancelFn = nil
	entry.snapshot.Cancellable = false
	entry.snapshot.Phase = phase
	entry.snapshot.EndedAtMs = nowMs
	if errMsg != "" {
		entry.snapshot.Error = clampSetupRunes(errMsg, worktreeSetupErrorMaxLen)
	} else {
		entry.snapshot.Error = ""
	}
	for i := range entry.snapshot.Stages {
		if entry.snapshot.Stages[i].Status == agentproto.WorktreeSetupStatusRunning {
			switch phase {
			case agentproto.WorktreeSetupPhaseDone:
				entry.snapshot.Stages[i].Status = agentproto.WorktreeSetupStatusDone
			case agentproto.WorktreeSetupPhaseCancelled:
				entry.snapshot.Stages[i].Status = agentproto.WorktreeSetupStatusSkipped
			default:
				entry.snapshot.Stages[i].Status = agentproto.WorktreeSetupStatusFailed
			}
			entry.snapshot.Stages[i].EndedAtMs = nowMs
		}
	}
	entry.snapshot.Sequence++
	t.lastSeq[sessionID] = entry.snapshot.Sequence
	cp := cloneWorktreeSetupSnapshot(entry.snapshot)

	if entry.retentionStop != nil {
		entry.retentionStop.Stop()
	}
	seqAtFinish := entry.snapshot.Sequence
	retain := t.retentionDuration
	if retain <= 0 {
		retain = worktreeSetupDefaultRetain
	}
	entry.retentionStop = time.AfterFunc(retain, func() {
		t.evict(sessionID, seqAtFinish)
	})
	cb := t.onChange
	t.mu.Unlock()

	if cb != nil {
		cb(sessionID, &cp)
	}
	return &cp
}

func (t *WorktreeSetupTracker) evict(sessionID string, expectedSeq int64) {
	t.mu.Lock()
	entry, ok := t.setups[sessionID]
	if !ok || entry.snapshot.Sequence != expectedSeq {
		t.mu.Unlock()
		return
	}
	delete(t.setups, sessionID)
	delete(t.lastSeq, sessionID)
	cb := t.onChange
	t.mu.Unlock()

	if cb != nil {
		cb(sessionID, nil)
	}
}

// Get returns a copy of the tracked snapshot for sessionID, or nil if none is active/retained.
func (t *WorktreeSetupTracker) Get(sessionID string) *agentproto.WorktreeSetupSnapshot {
	t.mu.Lock()
	defer t.mu.Unlock()
	entry, ok := t.setups[sessionID]
	if !ok {
		return nil
	}
	cp := cloneWorktreeSetupSnapshot(entry.snapshot)
	return &cp
}

// Remove immediately clears any tracked snapshot for sessionID.
func (t *WorktreeSetupTracker) Remove(sessionID string) {
	t.mu.Lock()
	entry, ok := t.setups[sessionID]
	if ok {
		if entry.retentionStop != nil {
			entry.retentionStop.Stop()
		}
		delete(t.setups, sessionID)
		delete(t.lastSeq, sessionID)
	}
	cb := t.onChange
	t.mu.Unlock()

	if ok && cb != nil {
		cb(sessionID, nil)
	}
}

func cloneWorktreeSetupSnapshot(in agentproto.WorktreeSetupSnapshot) agentproto.WorktreeSetupSnapshot {
	out := in
	if in.SetupScript != nil {
		sc := *in.SetupScript
		out.SetupScript = &sc
	}
	if len(in.Stages) > 0 {
		out.Stages = make([]agentproto.WorktreeSetupStage, len(in.Stages))
		for i, st := range in.Stages {
			copied := st
			if st.Percent != nil {
				p := *st.Percent
				copied.Percent = &p
			}
			copied.Tail = slices.Clone(st.Tail)
			out.Stages[i] = copied
		}
	}
	return out
}

func clampSetupRunes(s string, maxRunes int) string {
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	if maxRunes <= 1 {
		return "…"
	}
	return string(runes[:maxRunes-1]) + "…"
}
