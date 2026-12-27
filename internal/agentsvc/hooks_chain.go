//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"
)

var _ HookChain = (*HookChainRunner)(nil)

// settledTierHinter is an optional internal/extension interface that a SchedulerModule
// may implement to advertise its settled cascade tier before OnTurnSettled is invoked.
type settledTierHinter interface {
	SettledTier() SettledTier
}

// guardPriorityHinter is an optional interface that a P3 StopGuard module may implement
// to advertise its GuardPriority before OnTurnSettled is invoked.
type guardPriorityHinter interface {
	GuardPriority() int
}

type guardWatermarkKey struct {
	sessionID string
	moduleID  string
	guardKey  string
}

type sessionFailoverState struct {
	origin    agentproto.ExecutionProfile
	attempted map[string]bool
}

// HookChainRunner is the concrete in-process HookChain coordinator.
// It enforces zero hook work in default single-model sessions (all three SessionSchedulers
// pointers nil), deterministic Order() dispatch (Goal=10 -> Room=20 -> Orchestrator=30),
// non-blocking AskUserQuestion passthrough, and the strict P1 -> P2 -> P3 -> P4 OnTurnSettled
// cascade with kernel (sessionID, moduleID, guardKey, stateSeq) idempotency watermarks.
type HookChainRunner struct {
	profiles *ProfileRegistry

	mu         sync.RWMutex
	modules    []SchedulerModule
	watermarks map[guardWatermarkKey]int64
	failovers  map[string]*sessionFailoverState
}

// NewHookChain constructs a HookChainRunner backed by profiles for P1 FaultRecovery failover.
func NewHookChain(profiles *ProfileRegistry) *HookChainRunner {
	return &HookChainRunner{
		profiles:   profiles,
		watermarks: make(map[guardWatermarkKey]int64),
		failovers:  make(map[string]*sessionFailoverState),
	}
}

// Register adds or replaces a SchedulerModule by normalized ID and keeps modules sorted by (Order, ID).
func (hc *HookChainRunner) Register(mod SchedulerModule) {
	if mod == nil {
		return
	}
	id := normalizeModuleID(mod.ID())
	hc.mu.Lock()
	defer hc.mu.Unlock()

	replaced := false
	if id != "" {
		for i, existing := range hc.modules {
			if normalizeModuleID(existing.ID()) == id {
				hc.modules[i] = mod
				replaced = true
				break
			}
		}
	}
	if !replaced {
		hc.modules = append(hc.modules, mod)
	}
	sort.SliceStable(hc.modules, func(i, j int) bool {
		if hc.modules[i].Order() != hc.modules[j].Order() {
			return hc.modules[i].Order() < hc.modules[j].Order()
		}
		return normalizeModuleID(hc.modules[i].ID()) < normalizeModuleID(hc.modules[j].ID())
	})
}

// Modules returns a snapshot slice of registered modules in ascending Order().
func (hc *HookChainRunner) Modules() []SchedulerModule {
	hc.mu.RLock()
	defer hc.mu.RUnlock()
	return slices.Clone(hc.modules)
}

// ResetSessionWatermarks clears all P3 StopGuard idempotency watermarks and P1 failover history for sessionID.
func (hc *HookChainRunner) ResetSessionWatermarks(sessionID string) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	hc.mu.Lock()
	defer hc.mu.Unlock()
	for k := range hc.watermarks {
		if k.sessionID == sid {
			delete(hc.watermarks, k)
		}
	}
	delete(hc.failovers, sid)
}

// RunBeforeTurnStart invokes active modules sorted by Order() (Goal=10 -> Room=20 -> Orchestrator=30),
// short-circuiting immediately when plan.AbortReason becomes non-empty.
// Default single-model sessions (all three SessionSchedulers pointers nil) invoke zero hooks.
func (hc *HookChainRunner) RunBeforeTurnStart(ctx context.Context, s *agentproto.Session, plan *TurnPlan) error {
	if allSchedulersNil(s) {
		return nil
	}
	if plan == nil {
		plan = &TurnPlan{}
	}
	mods := hc.Modules()
	for _, mod := range mods {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		if !isModuleActiveForSession(s, mod) {
			continue
		}
		if err := mod.BeforeTurnStart(ctx, s, plan); err != nil {
			return err
		}
		if strings.TrimSpace(plan.AbortReason) != "" {
			return nil
		}
	}
	return nil
}

// RunOnApprovalRequest synchronously evaluates tool/command approval gates across active modules.
// User-input requests (req.IsUserInput == true, PendingRequestUserInput, AskUserQuestion) are NEVER blocked.
// Short-circuits on the first ApprovalDeny or ApprovalAllow decision.
func (hc *HookChainRunner) RunOnApprovalRequest(ctx context.Context, s *agentproto.Session, req ApprovalRequest) (ApprovalDecision, error) {
	if isUserInputApprovalRequest(req) {
		return ApprovalDecision{Action: ApprovalPassThrough}, nil
	}
	if allSchedulersNil(s) {
		return ApprovalDecision{Action: ApprovalPassThrough}, nil
	}
	mods := hc.Modules()
	for _, mod := range mods {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return ApprovalDecision{}, err
			}
		}
		if !isModuleActiveForSession(s, mod) {
			continue
		}
		dec, err := mod.OnApprovalRequest(ctx, s, req)
		if err != nil {
			return ApprovalDecision{}, err
		}
		if dec.Action == ApprovalDeny || dec.Action == ApprovalAllow {
			if strings.TrimSpace(dec.HandledBy) == "" {
				dec.HandledBy = mod.ID()
			}
			return dec, nil
		}
	}
	return ApprovalDecision{Action: ApprovalPassThrough}, nil
}

// RunOnStepObserved fans out a live StepEvent to all active modules in deterministic Order().
// Default single-model sessions invoke zero hooks.
func (hc *HookChainRunner) RunOnStepObserved(ctx context.Context, s *agentproto.Session, step StepEvent) error {
	if allSchedulersNil(s) {
		return nil
	}
	mods := hc.Modules()
	var errs []error
	for _, mod := range mods {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				errs = append(errs, err)
				break
			}
		}
		if !isModuleActiveForSession(s, mod) {
			continue
		}
		if err := mod.OnStepObserved(ctx, s, step); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

type settledP3Candidate struct {
	mod       SchedulerModule
	priority  int
	evaluated bool
	action    SettledAction
}

// RunOnTurnSettled evaluates the strict P1 FaultRecovery -> P2 IntraTurnPhase -> P3 StopGuard -> P4 IdleObserver cascade.
func (hc *HookChainRunner) RunOnTurnSettled(ctx context.Context, s *agentproto.Session, outcome TurnOutcome) (SettledAction, error) {
	if s == nil {
		return SettledAction{Kind: SettledLetRest}, nil
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return SettledAction{}, err
		}
	}

	// P1: FaultRecovery (429 rate-limit or transient provider fault failover along FailoverChain).
	if outcome.IsRateLimited || outcome.IsTransientFault {
		if action, ok := hc.tryFaultRecovery(s, outcome); ok {
			return action, nil
		}
	} else {
		hc.clearSessionFailover(s.ID)
	}

	// Default single-model mode: zero SchedulerModule hook calls.
	if allSchedulersNil(s) {
		return SettledAction{Kind: SettledLetRest}, nil
	}

	mods := hc.Modules()
	activeMods := make([]SchedulerModule, 0, len(mods))
	for _, mod := range mods {
		if isModuleActiveForSettled(s, mod, outcome) {
			activeMods = append(activeMods, mod)
		}
	}
	if len(activeMods) == 0 {
		return SettledAction{Kind: SettledLetRest}, nil
	}

	var p2Mods, p3Mods, dynamicMods []SchedulerModule
	for _, mod := range activeMods {
		switch classifySettledTier(mod) {
		case TierIntraTurnPhase:
			p2Mods = append(p2Mods, mod)
		case TierStopGuard:
			p3Mods = append(p3Mods, mod)
		default:
			dynamicMods = append(dynamicMods, mod)
		}
	}

	if action, dynamicP3, handled, err := hc.evaluateSettledP2AndDynamic(ctx, s, outcome, p2Mods, dynamicMods); err != nil || handled {
		return action, err
	} else {
		if action, deferredAction, handled, err := hc.evaluateSettledP3Guards(ctx, s, outcome, activeMods, p3Mods, dynamicP3); err != nil || handled {
			return action, err
		} else {
			return hc.runSettledP4IdleObservers(ctx, s, outcome, activeMods, deferredAction)
		}
	}
}

func (hc *HookChainRunner) evaluateSettledP2AndDynamic(ctx context.Context, s *agentproto.Session, outcome TurnOutcome, p2Mods, dynamicMods []SchedulerModule) (SettledAction, []settledP3Candidate, bool, error) {
	// P2: IntraTurnPhase (Orchestrator plan <-> execute handoff).
	// If any P2 module returns SettledContinueTurn, return immediately and SKIP P3 and P4.
	for _, mod := range p2Mods {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return SettledAction{}, nil, true, err
			}
		}
		action, err := mod.OnTurnSettled(ctx, s, outcome)
		if err != nil {
			return SettledAction{}, nil, true, err
		}
		if action.Kind == SettledContinueTurn || action.Kind == SettledRetryWithFailover {
			if action.Tier == 0 {
				action.Tier = TierIntraTurnPhase
			}
			return action, nil, true, nil
		}
	}

	// Evaluate any custom/unclassified modules to honor their returned Tier before running P3 guards.
	var dynamicP3 []settledP3Candidate
	for _, mod := range dynamicMods {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return SettledAction{}, nil, true, err
			}
		}
		action, err := mod.OnTurnSettled(ctx, s, outcome)
		if err != nil {
			return SettledAction{}, nil, true, err
		}
		if action.Kind == SettledLetRest {
			continue
		}
		if action.Tier == TierFaultRecovery && action.Kind == SettledRetryWithFailover {
			return action, nil, true, nil
		}
		if action.Tier == TierIntraTurnPhase && action.Kind == SettledContinueTurn {
			return action, nil, true, nil
		}
		if action.Tier == 0 {
			action.Tier = TierStopGuard
		}
		prio := action.GuardPriority
		if prio == 0 {
			prio = defaultGuardPriority(mod)
		}
		dynamicP3 = append(dynamicP3, settledP3Candidate{
			mod:       mod,
			priority:  prio,
			evaluated: true,
			action:    action,
		})
	}
	return SettledAction{}, dynamicP3, false, nil
}

func (hc *HookChainRunner) evaluateSettledP3Guards(ctx context.Context, s *agentproto.Session, outcome TurnOutcome, activeMods, p3Mods []SchedulerModule, dynamicP3 []settledP3Candidate) (SettledAction, *SettledAction, bool, error) {
	// Populate PeerWorkPending from any active PendingWorkInspector before P3
	// guards run, so Goal Guard [32] sees work still in flight, such as its
	// room's (SettledDeferredToPeers).
	if !outcome.PeerWorkPending {
		for _, mod := range activeMods {
			if inspector, ok := mod.(PendingWorkInspector); ok && inspector.HasPendingWork(s) {
				outcome.PeerWorkPending = true
				break
			}
		}
	}

	// P3: StopGuard ordered strictly by GuardPriority (32 Goal Guard).
	p3Entries := make([]settledP3Candidate, 0, len(p3Mods)+len(dynamicP3))
	for _, mod := range p3Mods {
		p3Entries = append(p3Entries, settledP3Candidate{
			mod:      mod,
			priority: defaultGuardPriority(mod),
		})
	}
	p3Entries = append(p3Entries, dynamicP3...)
	sort.SliceStable(p3Entries, func(i, j int) bool {
		if p3Entries[i].priority != p3Entries[j].priority {
			return p3Entries[i].priority < p3Entries[j].priority
		}
		if p3Entries[i].mod.Order() != p3Entries[j].mod.Order() {
			return p3Entries[i].mod.Order() < p3Entries[j].mod.Order()
		}
		return normalizeModuleID(p3Entries[i].mod.ID()) < normalizeModuleID(p3Entries[j].mod.ID())
	})

	var deferredAction *SettledAction
	for _, entry := range p3Entries {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return SettledAction{}, nil, true, err
			}
		}
		action := entry.action
		if !entry.evaluated {
			var err error
			action, err = entry.mod.OnTurnSettled(ctx, s, outcome)
			if err != nil {
				return SettledAction{}, nil, true, err
			}
		}
		if action.Kind == SettledLetRest {
			continue
		}
		if action.Tier == 0 {
			action.Tier = TierStopGuard
		}
		if action.GuardPriority == 0 {
			action.GuardPriority = entry.priority
		}

		// Yielding cleanly without continuation (e.g. Goal Guard yielding to its room).
		if action.Kind == SettledDeferredToPeers {
			if deferredAction == nil {
				cp := action
				deferredAction = &cp
			}
			continue
		}

		// Enforce kernel (sessionID, moduleID, guardKey, stateSeq) idempotency watermark.
		if !hc.claimGuardWatermark(s.ID, entry.mod.ID(), action.GuardKey, action.StateSeq) {
			continue
		}
		return action, nil, true, nil
	}
	return SettledAction{}, deferredAction, false, nil
}

func (hc *HookChainRunner) runSettledP4IdleObservers(ctx context.Context, s *agentproto.Session, outcome TurnOutcome, activeMods []SchedulerModule, deferredAction *SettledAction) (SettledAction, error) {
	// P4: IdleObserver runs ONLY when P1..P3 let the turn rest (SettledLetRest or SettledDeferredToPeers).
	var idleErrs []error
	for _, mod := range activeMods {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				idleErrs = append(idleErrs, err)
				break
			}
		}
		if obs, ok := mod.(IdleObserver); ok {
			if err := obs.OnSessionIdle(ctx, s, outcome); err != nil {
				idleErrs = append(idleErrs, err)
			}
		}
	}
	if deferredAction != nil {
		return *deferredAction, errors.Join(idleErrs...)
	}
	return SettledAction{Kind: SettledLetRest}, errors.Join(idleErrs...)
}

func (hc *HookChainRunner) tryFaultRecovery(s *agentproto.Session, outcome TurnOutcome) (SettledAction, bool) {
	if hc.profiles == nil || s == nil {
		return SettledAction{}, false
	}
	current := outcome.ActiveProfile
	if strings.TrimSpace(current.ID) == "" && strings.TrimSpace(current.Driver) == "" {
		current = s.EffectiveUserSelection()
	}
	currentID := strings.TrimSpace(current.ID)
	sid := strings.TrimSpace(s.ID)

	hc.mu.Lock()
	st := hc.failovers[sid]
	if st == nil {
		st = &sessionFailoverState{
			origin:    current.Clone(),
			attempted: make(map[string]bool),
		}
		if sid != "" {
			hc.failovers[sid] = st
		}
	}
	if currentID != "" {
		st.attempted[currentID] = true
	}
	attemptedCopy := maps.Clone(st.attempted)
	originCopy := st.origin.Clone()
	hc.mu.Unlock()

	next, ok := hc.profiles.NextFailover(current, attemptedCopy, *s)
	if !ok && strings.TrimSpace(originCopy.ID) != "" && originCopy.ID != current.ID {
		next, ok = hc.profiles.NextFailover(originCopy, attemptedCopy, *s)
	}
	if !ok {
		return SettledAction{}, false
	}

	if sid != "" && strings.TrimSpace(next.ID) != "" {
		hc.mu.Lock()
		if cur := hc.failovers[sid]; cur != nil {
			cur.attempted[strings.TrimSpace(next.ID)] = true
		}
		hc.mu.Unlock()
	}

	nextCopy := next.Clone()
	reason := strings.TrimSpace(outcome.ErrorText)
	if reason == "" {
		if outcome.IsRateLimited {
			reason = "rate limited"
		} else {
			reason = "transient provider fault"
		}
	}
	handoff := BuildHandoffBundle(
		"failover",
		fmt.Sprintf("Failover from %s to %s after %s", firstNonEmptySlot(currentID, current.Model, "active"), firstNonEmptySlot(nextCopy.ID, nextCopy.Model, "failover"), reason),
		outcome.UnifiedDiff,
		outcome.RecentCommands,
		outcome.TouchedFiles,
		nil,
	)
	ev := agentproto.SchedulerEventMeta{
		Module:    "switch",
		EventKind: "failover",
		FromSlot:  currentID,
		ToSlot:    nextCopy.ID,
		Title:     fmt.Sprintf("Failover %s -> %s", firstNonEmptySlot(currentID, current.Model, "active"), firstNonEmptySlot(nextCopy.ID, nextCopy.Model, "fallback")),
		Detail:    reason,
	}
	return SettledAction{
		Kind:            SettledRetryWithFailover,
		Tier:            TierFaultRecovery,
		ProfileOverride: &nextCopy,
		Handoff:         &handoff,
		TimelineEvent:   &ev,
	}, true
}

func (hc *HookChainRunner) clearSessionFailover(sessionID string) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return
	}
	hc.mu.Lock()
	delete(hc.failovers, sid)
	hc.mu.Unlock()
}

// ClearSessionFailover forgets failover attempts for a session after the user
// explicitly changes the execution selection. The new selection must become the
// origin of any later automatic retry instead of inheriting the previous
// profile's fallback chain.
// RunOnTurnStartFailed runs only the P4 IdleObservers with a failed
// outcome: a turn that never started has nothing to recover or continue.
func (hc *HookChainRunner) RunOnTurnStartFailed(ctx context.Context, s *agentproto.Session, outcome TurnOutcome) error {
	if s == nil || allSchedulersNil(s) {
		return nil
	}
	outcome.Status = "failed"
	var active []SchedulerModule
	for _, mod := range hc.Modules() {
		if isModuleActiveForSettled(s, mod, outcome) {
			active = append(active, mod)
		}
	}
	_, err := hc.runSettledP4IdleObservers(ctx, s, outcome, active, nil)
	return err
}

func (hc *HookChainRunner) ClearSessionFailover(sessionID string) {
	hc.clearSessionFailover(sessionID)
}

// claimGuardWatermark checks and atomically advances the (sessionID, moduleID, guardKey, stateSeq)
// idempotency watermark. Returns false if the exact (or newer) sequence already intercepted.
func (hc *HookChainRunner) claimGuardWatermark(sessionID, moduleID, guardKey string, stateSeq int64) bool {
	trimmedKey := strings.TrimSpace(guardKey)
	if trimmedKey == "" && stateSeq <= 0 {
		return true
	}
	key := guardWatermarkKey{
		sessionID: strings.TrimSpace(sessionID),
		moduleID:  normalizeModuleID(moduleID),
		guardKey:  trimmedKey,
	}
	hc.mu.Lock()
	defer hc.mu.Unlock()
	if prev, ok := hc.watermarks[key]; ok && stateSeq <= prev {
		return false
	}
	hc.watermarks[key] = stateSeq
	return true
}

func allSchedulersNil(s *agentproto.Session) bool {
	return s == nil || (s.Schedulers.Goal == nil && s.Schedulers.Orchestrator == nil && s.Schedulers.Room == nil && s.Schedulers.Flow == nil)
}

func isModuleActiveForSession(s *agentproto.Session, mod SchedulerModule) bool {
	if allSchedulersNil(s) || mod == nil {
		return false
	}
	switch normalizeModuleID(mod.ID()) {
	case "goal":
		return s.Schedulers.Goal != nil && agentproto.NormalizeThreadGoalStatus(s.Schedulers.Goal.Status) == "active"
	case "orchestrator":
		return s.Schedulers.Orchestrator != nil && s.Schedulers.Orchestrator.Enabled
	case "room":
		return s.Schedulers.Room != nil && strings.TrimSpace(s.Schedulers.Room.RoomID) != ""
	case "workflow":
		return s.Schedulers.Flow != nil && strings.TrimSpace(s.Schedulers.Flow.Flow) != ""
	default:
		return true
	}
}

func isModuleActiveForSettled(s *agentproto.Session, mod SchedulerModule, outcome TurnOutcome) bool {
	if isModuleActiveForSession(s, mod) {
		return true
	}
	if s != nil && mod != nil && normalizeModuleID(mod.ID()) == "goal" &&
		s.Schedulers.Goal != nil && (outcome.GoalCompleted || strings.TrimSpace(outcome.ControlSignal) == "goal_complete") {
		return true
	}
	return false
}

func isUserInputApprovalRequest(req ApprovalRequest) bool {
	if req.IsUserInput || req.Kind == agentproto.PendingRequestUserInput {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(req.ToolName), "AskUserQuestion")
}

func classifySettledTier(mod SchedulerModule) SettledTier {
	if h, ok := mod.(settledTierHinter); ok {
		if tier := h.SettledTier(); tier != 0 {
			return tier
		}
	}
	switch normalizeModuleID(mod.ID()) {
	case "orchestrator":
		return TierIntraTurnPhase
	case "goal":
		return TierStopGuard
	default:
		return 0
	}
}

func defaultGuardPriority(mod SchedulerModule) int {
	if h, ok := mod.(guardPriorityHinter); ok {
		if prio := h.GuardPriority(); prio > 0 {
			return prio
		}
	}
	switch normalizeModuleID(mod.ID()) {
	case "goal":
		return GuardPriorityGoal
	default:
		return 100 + mod.Order()
	}
}

func normalizeModuleID(id string) string {
	return strings.ToLower(strings.TrimSpace(id))
}

func firstNonEmptySlot(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}
