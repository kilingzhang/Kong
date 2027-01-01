//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"kong/internal/agentproto"
	"slices"
	"sort"
	"strings"
	"sync"
)

var _ HookChain = (*HookChainRunner)(nil)

// guardPriorityHinter is an optional interface that a SchedulerModule may implement
// to say how early it is asked when a turn settles.
type guardPriorityHinter interface {
	GuardPriority() int
}

type guardWatermarkKey struct {
	sessionID string
	moduleID  string
	guardKey  string
}

// HookChainRunner is the concrete in-process HookChain coordinator.
// It enforces zero hook work in default single-model sessions (every SessionSchedulers
// pointer nil), deterministic Order() dispatch (Goal=10 -> Room=20 -> Workflow=40),
// non-blocking AskUserQuestion passthrough, and OnTurnSettled by guard priority
// with kernel (sessionID, moduleID, guardKey, stateSeq) idempotency watermarks.
type HookChainRunner struct {
	mu         sync.RWMutex
	modules    []SchedulerModule
	watermarks map[guardWatermarkKey]int64
}

// NewHookChain constructs a HookChainRunner.
func NewHookChain() *HookChainRunner {
	return &HookChainRunner{watermarks: make(map[guardWatermarkKey]int64)}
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

// ResetSessionWatermarks clears all guard idempotency watermarks for sessionID.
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
}

// RunBeforeTurnStart invokes active modules sorted by Order() (Goal=10 -> Room=20 -> Workflow=40),
// short-circuiting immediately when plan.AbortReason becomes non-empty.
// Default single-model sessions (every SessionSchedulers pointer nil) invoke zero hooks.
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

// RunOnTurnSettled asks the active modules by guard priority whether the session goes on.
// The first that continues it wins; when none does, the idle observers run.
func (hc *HookChainRunner) RunOnTurnSettled(ctx context.Context, s *agentproto.Session, outcome TurnOutcome) (SettledAction, error) {
	if s == nil {
		return SettledAction{Kind: SettledLetRest}, nil
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return SettledAction{}, err
		}
	}
	// Default single-model mode: zero SchedulerModule hook calls.
	if allSchedulersNil(s) {
		return SettledAction{Kind: SettledLetRest}, nil
	}
	active := hc.activeForSettled(s, outcome)
	if len(active) == 0 {
		return SettledAction{Kind: SettledLetRest}, nil
	}
	action, deferred, handled, err := hc.runSettledGuards(ctx, s, outcome, active)
	if err != nil || handled {
		return action, err
	}
	return hc.runIdleObservers(ctx, s, outcome, active, deferred)
}

func (hc *HookChainRunner) activeForSettled(s *agentproto.Session, outcome TurnOutcome) []SchedulerModule {
	var active []SchedulerModule
	for _, mod := range hc.Modules() {
		if isModuleActiveForSettled(s, mod, outcome) {
			active = append(active, mod)
		}
	}
	return active
}

func (hc *HookChainRunner) runSettledGuards(ctx context.Context, s *agentproto.Session, outcome TurnOutcome, active []SchedulerModule) (SettledAction, *SettledAction, bool, error) {
	// Populate PeerWorkPending from any active PendingWorkInspector before the
	// guards run, so Goal Guard [32] sees work still in flight, such as its
	// room's (SettledDeferredToPeers).
	if !outcome.PeerWorkPending {
		for _, mod := range active {
			if inspector, ok := mod.(PendingWorkInspector); ok && inspector.HasPendingWork(s) {
				outcome.PeerWorkPending = true
				break
			}
		}
	}

	// active comes sorted by (Order, ID), which decides between equal priorities.
	guards := slices.Clone(active)
	sort.SliceStable(guards, func(i, j int) bool { return guardPriority(guards[i]) < guardPriority(guards[j]) })

	var deferred *SettledAction
	for _, mod := range guards {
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
		if action.GuardPriority == 0 {
			action.GuardPriority = guardPriority(mod)
		}

		// Yielding cleanly without continuation (e.g. Goal Guard yielding to its room).
		if action.Kind == SettledDeferredToPeers {
			if deferred == nil {
				deferred = &action
			}
			continue
		}

		// Enforce kernel (sessionID, moduleID, guardKey, stateSeq) idempotency watermark.
		if !hc.claimGuardWatermark(s.ID, mod.ID(), action.GuardKey, action.StateSeq) {
			continue
		}
		return action, nil, true, nil
	}
	return SettledAction{}, deferred, false, nil
}

// runIdleObservers runs ONLY when the guards let the turn rest (SettledLetRest or SettledDeferredToPeers).
func (hc *HookChainRunner) runIdleObservers(ctx context.Context, s *agentproto.Session, outcome TurnOutcome, active []SchedulerModule, deferred *SettledAction) (SettledAction, error) {
	var idleErrs []error
	for _, mod := range active {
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
	if deferred != nil {
		return *deferred, errors.Join(idleErrs...)
	}
	return SettledAction{Kind: SettledLetRest}, errors.Join(idleErrs...)
}

// RunOnTurnStartFailed runs only the idle observers with a failed outcome: a
// turn that never started has nothing to continue.
func (hc *HookChainRunner) RunOnTurnStartFailed(ctx context.Context, s *agentproto.Session, outcome TurnOutcome) error {
	if s == nil || allSchedulersNil(s) {
		return nil
	}
	outcome.Status = "failed"
	_, err := hc.runIdleObservers(ctx, s, outcome, hc.activeForSettled(s, outcome), nil)
	return err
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
	return s == nil || (s.Schedulers.Goal == nil && s.Schedulers.Room == nil && s.Schedulers.Flow == nil)
}

func isModuleActiveForSession(s *agentproto.Session, mod SchedulerModule) bool {
	if allSchedulersNil(s) || mod == nil {
		return false
	}
	switch normalizeModuleID(mod.ID()) {
	case "goal":
		return s.Schedulers.Goal != nil && agentproto.NormalizeThreadGoalStatus(s.Schedulers.Goal.Status) == "active"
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

func guardPriority(mod SchedulerModule) int {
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
