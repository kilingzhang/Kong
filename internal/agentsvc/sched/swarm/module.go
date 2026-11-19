//go:build !ios && !android

package swarm

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"kong/internal/agentsvc"
)

// Compile-time interface conformance checks against frozen internal/agentsvc contracts.
var (
	_ agentsvc.SchedulerModule       = (*Module)(nil)
	_ agentsvc.SwarmPendingInspector = (*Module)(nil)
	_ agentsvc.IdleObserver          = (*Module)(nil)
)

// Options configures optional tuning parameters for Module.
type Options struct {
	RateLimitMax    int
	RateLimitWindow time.Duration
	Now             func() time.Time
	ContextMaxBytes int
}

type verifyFailureState struct {
	consecutive   int
	lastFailedCmd string
	lastStderr    string
	seenItemIDs   map[string]bool
}

type waitSubscription struct {
	since        int64
	mentionsOnly bool
}

// Module implements the built-in Adaptive Swarm scheduler module:
//   - agentsvc.SchedulerModule (ID="swarm", Order=agentsvc.OrderSwarm [20])
//   - agentsvc.SwarmPendingInspector (HasPendingWork for Goal Guard [32] DeferredToSwarmWake)
//   - agentsvc.IdleObserver (P4 zero-token deadlock detector)
type Module struct {
	host            agentsvc.SchedulerHost
	board           *BoardStore
	nowFn           func() time.Time
	contextMaxBytes int

	idSeq atomic.Uint64

	mu               sync.Mutex
	failureTrack     map[string]*verifyFailureState
	waiters          map[string]map[string]waitSubscription
	priorOrc         map[string]*agentsvc.OrchestratorState
	p4WakeWatermark  map[string]int64
	p4AlertWatermark map[string]string
}

// New constructs a built-in Swarm scheduler Module bound to host.
func New(host agentsvc.SchedulerHost, opts ...Options) *Module {
	var cfg Options
	if len(opts) > 0 {
		cfg = opts[0]
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	ctxMax := cfg.ContextMaxBytes
	if ctxMax <= 0 {
		ctxMax = DefaultContextMaxBytes
	}
	stateDir := ""
	if host != nil {
		stateDir = host.StateDir()
	}
	rl := NewRateLimiter(cfg.RateLimitMax, cfg.RateLimitWindow, nowFn)
	return &Module{
		host:             host,
		board:            NewBoardStore(stateDir, rl, nowFn),
		nowFn:            nowFn,
		contextMaxBytes:  ctxMax,
		failureTrack:     make(map[string]*verifyFailureState),
		waiters:          make(map[string]map[string]waitSubscription),
		priorOrc:         make(map[string]*agentsvc.OrchestratorState),
		p4WakeWatermark:  make(map[string]int64),
		p4AlertWatermark: make(map[string]string),
	}
}

// ID returns "swarm".
func (m *Module) ID() string {
	return ModuleID
}

// Order returns agentsvc.OrderSwarm (20), running after Goal (10) and before Orchestrator (30).
func (m *Module) Order() int {
	return agentsvc.OrderSwarm
}

// Board returns the underlying thread-safe BoardStore.
func (m *Module) Board() *BoardStore {
	return m.board
}

// DeriveSnapshot derives live narrator-free board state enriched with live session statuses from host.
func (m *Module) DeriveSnapshot(swarmID string) (BoardSnapshot, error) {
	return m.board.DeriveSnapshot(swarmID, m.memberRuntimeLookup)
}

// ReadBoardDelta returns a cursor-paged SwarmBoardDelta strictly bounded to <= 32 KiB per frame,
// enriched with live member statuses from host.
func (m *Module) ReadBoardDelta(swarmID string, afterSeq int64, maxBytes int) (agentsvc.SwarmBoardDelta, error) {
	return m.board.ReadBoardDelta(swarmID, afterSeq, maxBytes, m.memberRuntimeLookup)
}

// StartCollaboration enables Swarm on coordSessionID, writes static plan.json and members.json,
// records CoordinatorPassthrough if Orchestrator is co-enabled, and emits the initial board delta.
func (m *Module) StartCollaboration(ctx context.Context, coordSessionID string, opts StartOptions) (string, error) {
	if m.host == nil {
		return "", fmt.Errorf("%w: scheduler host unavailable", ErrInvalidArgument)
	}
	coordSess, _, ok := m.host.FindSession(coordSessionID)
	if !ok {
		return "", agentsvc.ErrSessionNotFound
	}
	if coordSess.IsSwarmChild() {
		return "", fmt.Errorf("%w: child worker cannot start a top-level swarm", ErrCapabilityDenied)
	}

	swarmID := strings.TrimSpace(opts.SwarmID)
	if swarmID == "" {
		seq := m.idSeq.Add(1)
		swarmID = fmt.Sprintf("swarm-%d-%d", m.nowFn().UnixMilli(), seq)
	}
	if _, err := validateSwarmID(swarmID); err != nil {
		return "", err
	}

	mode := NormalizeMode(opts.Mode)
	priorOrcOn := coordSess.Schedulers.Orchestrator != nil && coordSess.Schedulers.Orchestrator.Enabled
	if priorOrcOn {
		m.mu.Lock()
		m.priorOrc[coordSessionID] = coordSess.Schedulers.Orchestrator.Clone()
		m.mu.Unlock()
	}

	coordProfile := coordSess.UserSelection.Clone()
	if priorOrcOn {
		plannerSlot := strings.TrimSpace(coordSess.Schedulers.Orchestrator.PlannerSlot)
		if plannerSlot == "" {
			plannerSlot = agentsvc.ProfileSlotPlanner
		}
		if resolved, err := m.host.ResolveProfile(plannerSlot, coordSess, nil); err == nil {
			coordProfile = resolved
		}
	}

	plan := agentsvc.SwarmPlan{
		Goal:    strings.TrimSpace(opts.Goal),
		Mode:    mode,
		Tasks:   slices.Clone(opts.Tasks),
		Threads: slices.Clone(opts.Threads),
	}
	coordRec := MemberRecord{
		Name:        agentsvc.SessionRoleCoordinator,
		SessionID:   coordSess.ID,
		Role:        agentsvc.SessionRoleCoordinator,
		Mode:        mode,
		Profile:     coordProfile,
		CreatedAtMs: m.nowFn().UnixMilli(),
		UpdatedAtMs: m.nowFn().UnixMilli(),
	}
	if err := m.board.InitSwarm(swarmID, plan, []MemberRecord{coordRec}); err != nil {
		return "", err
	}

	_, err := m.host.UpdateSession(coordSessionID, func(s *agentsvc.Session) {
		s.Lineage.SwarmID = swarmID
		s.Lineage.Role = agentsvc.SessionRoleCoordinator
		s.Schedulers.Swarm = &agentsvc.SwarmBinding{
			SwarmID:                swarmID,
			MemberName:             agentsvc.SessionRoleCoordinator,
			Mode:                   mode,
			CoordinatorPassthrough: priorOrcOn,
			PriorOrchestratorOn:    priorOrcOn,
			LastReadSeq:            0,
			LastParkBlockedSeq:     0,
		}
	})
	if err != nil {
		return "", err
	}

	if gw := m.host.Gateway(); gw != nil {
		gw.NotifyToolsChanged(coordSessionID)
	}
	m.host.EmitSchedulerEvent(coordSessionID, agentsvc.SchedulerEventMeta{
		Module:      ModuleID,
		EventKind:   "swarm_started",
		Title:       "Swarm collaboration started",
		Detail:      fmt.Sprintf("swarm=%s mode=%s", swarmID, mode),
		CreatedAtMs: m.nowFn().UnixMilli(),
	})
	m.emitDeltaToCoordinator(swarmID, coordSessionID, 0)
	return swarmID, nil
}

// EndCollaboration stops active workers, releases clean worktrees via WorktreeManager.Release,
// clears the Swarm binding on the Coordinator, and cleanly restores prior Orchestrator state.
func (m *Module) EndCollaboration(ctx context.Context, coordSessionID string) error {
	if m.host == nil {
		return fmt.Errorf("%w: scheduler host unavailable", ErrInvalidArgument)
	}
	coordSess, _, ok := m.host.FindSession(coordSessionID)
	if !ok {
		return agentsvc.ErrSessionNotFound
	}
	if coordSess.Schedulers.Swarm == nil || strings.TrimSpace(coordSess.Schedulers.Swarm.SwarmID) == "" {
		return ErrSwarmNotFound
	}
	if !isCoordinatorSession(&coordSess) {
		return fmt.Errorf("%w: only coordinator may end swarm collaboration", ErrCapabilityDenied)
	}

	swarmID := coordSess.Schedulers.Swarm.SwarmID

	members, _ := m.board.Members(swarmID)

	// Sample worktree statuses in one batched call (zero serial git loops) so dirty worktrees are preserved.
	wtMgr := m.host.Worktrees()
	var wtStatuses map[string]agentsvc.WorktreeStatus
	if wtMgr != nil && strings.TrimSpace(coordSess.ProjectID) != "" {
		wtStatuses, _ = wtMgr.SampleStatuses(ctx, coordSess.ProjectID)
	}

	for _, rec := range members {
		if rec.Role == agentsvc.SessionRoleCoordinator || rec.SessionID == coordSessionID {
			continue
		}
		if !rec.Killed {
			_ = m.host.InterruptSession(ctx, rec.SessionID)
			_ = m.host.CloseChildSession(ctx, rec.SessionID, false)
			_, _ = m.board.UpdateMember(swarmID, rec.Name, func(mr *MemberRecord) error {
				mr.Killed = true
				return nil
			})
		}
		if rec.WorktreeLeaseID != "" && wtMgr != nil {
			if st, hasStatus := wtStatuses[rec.WorktreeLeaseID]; !hasStatus || !st.Dirty {
				_ = wtMgr.Release(ctx, rec.WorktreeLeaseID, false)
			}
		}
		m.mu.Lock()
		delete(m.failureTrack, rec.SessionID)
		m.mu.Unlock()
	}

	// Pop snapshotted prior Orchestrator state and clear swarm-scoped runtime watermarks.
	m.mu.Lock()
	savedOrc := m.priorOrc[coordSessionID]
	delete(m.priorOrc, coordSessionID)
	delete(m.waiters, swarmID)
	delete(m.p4AlertWatermark, swarmID)
	prefix := strings.ToLower(swarmID) + "\x00"
	for k := range m.p4WakeWatermark {
		if strings.HasPrefix(k, prefix) {
			delete(m.p4WakeWatermark, k)
		}
	}
	m.mu.Unlock()
	m.board.Limiter().ResetSwarm(swarmID)
	_ = m.board.SetNeedsYouAlert(swarmID, "")

	_, err := m.host.UpdateSession(coordSessionID, func(s *agentsvc.Session) {
		s.Schedulers.Swarm = nil
		if s.Lineage.SwarmID == swarmID {
			s.Lineage.SwarmID = ""
		}
		if s.Lineage.Role == agentsvc.SessionRoleCoordinator {
			s.Lineage.Role = ""
		}
		// Only restore saved Orchestrator metadata when Orchestrator is still enabled on the session;
		// never resurrect an Orchestrator the user explicitly disabled mid-swarm.
		if s.Schedulers.Orchestrator != nil && s.Schedulers.Orchestrator.Enabled && savedOrc != nil {
			s.Schedulers.Orchestrator = savedOrc.Clone()
		}
	})
	if err != nil {
		return err
	}

	if gw := m.host.Gateway(); gw != nil {
		gw.NotifyToolsChanged(coordSessionID)
	}
	m.host.EmitSchedulerEvent(coordSessionID, agentsvc.SchedulerEventMeta{
		Module:      ModuleID,
		EventKind:   "swarm_ended",
		Title:       "Swarm collaboration ended",
		Detail:      fmt.Sprintf("swarm=%s", swarmID),
		CreatedAtMs: m.nowFn().UnixMilli(),
	})
	head, _ := m.board.HeadSeq(swarmID)
	m.emitDeltaToCoordinator(swarmID, coordSessionID, head)
	return nil
}

// BeforeTurnStart injects role brief + unread board slice (afterSeq = LastReadSeq).
// When Coordinator has Orchestrator co-enabled, it sets CoordinatorPassthrough = true and resolves
// the planner slot directly so Coordinator does not detour through exit_plan_mode per board message.
func (m *Module) BeforeTurnStart(ctx context.Context, s *agentsvc.Session, plan *agentsvc.TurnPlan) error {
	if s == nil || s.Schedulers.Swarm == nil || strings.TrimSpace(s.Schedulers.Swarm.SwarmID) == "" {
		return nil
	}
	binding := s.Schedulers.Swarm
	swarmID := binding.SwarmID

	// Clear any active wait subscription since this member is starting a turn.
	m.clearWaiter(swarmID, binding.MemberName)

	// CoordinatorPassthrough handling when Orchestrator is co-enabled on root Coordinator.
	bindingMutated := false
	if isCoordinatorSession(s) {
		if s.Schedulers.Orchestrator != nil && s.Schedulers.Orchestrator.Enabled {
			if !binding.CoordinatorPassthrough {
				binding.CoordinatorPassthrough = true
				bindingMutated = true
			}
			if !binding.PriorOrchestratorOn {
				binding.PriorOrchestratorOn = true
				bindingMutated = true
			}
			m.mu.Lock()
			if _, exists := m.priorOrc[s.ID]; !exists {
				m.priorOrc[s.ID] = s.Schedulers.Orchestrator.Clone()
			}
			m.mu.Unlock()

			if m.host != nil && plan != nil {
				plannerSlot := strings.TrimSpace(s.Schedulers.Orchestrator.PlannerSlot)
				if plannerSlot == "" {
					plannerSlot = agentsvc.ProfileSlotPlanner
				}
				if resolved, err := m.host.ResolveProfile(plannerSlot, *s, nil); err == nil {
					cp := resolved.Clone()
					plan.ProfileOverride = &cp
				}
			}
		} else if binding.CoordinatorPassthrough {
			binding.CoordinatorPassthrough = false
			binding.PriorOrchestratorOn = false
			bindingMutated = true
			m.mu.Lock()
			delete(m.priorOrc, s.ID)
			m.mu.Unlock()
		}
	}

	// Read latest board snapshot and unread slice since LastReadSeq.
	afterSeq := binding.LastReadSeq
	unread, headSeq, _, err := m.board.ReadMessagesSince(swarmID, afterSeq, DefaultReadLimit)
	if err != nil {
		// If swarm directory is not yet initialized in board store, still persist passthrough updates and return cleanly.
		if bindingMutated && m.host != nil {
			m.persistSwarmBinding(s.ID, binding)
		}
		return nil
	}
	snap, _ := m.DeriveSnapshot(swarmID)

	injected, lastIncludedSeq := formatSwarmTurnContext(s, snap, unread, headSeq, m.contextMaxBytes)
	if plan != nil && injected != "" {
		plan.AppendContext = append(plan.AppendContext, injected)
	}
	if lastIncludedSeq > binding.LastReadSeq {
		binding.LastReadSeq = lastIncludedSeq
		bindingMutated = true
	}
	if bindingMutated && m.host != nil {
		m.persistSwarmBinding(s.ID, binding)
	}
	return nil
}

// OnApprovalRequest passes through interactive approval requests; soft-gating belongs to Orchestrator.
func (m *Module) OnApprovalRequest(ctx context.Context, s *agentsvc.Session, req agentsvc.ApprovalRequest) (agentsvc.ApprovalDecision, error) {
	return agentsvc.ApprovalDecision{Action: agentsvc.ApprovalPassThrough}, nil
}

// OnStepObserved tracks consecutive verification command failures on Adaptive scoped_edit workers.
// On the 2nd consecutive failure, it hot-promotes the worker in memory by instantiating
// s.Schedulers.Orchestrator at Phase="plan_review" and calling MCPGateway.NotifyToolsChanged.
func (m *Module) OnStepObserved(ctx context.Context, s *agentsvc.Session, step agentsvc.StepEvent) error {
	if s == nil || s.Schedulers.Swarm == nil || strings.TrimSpace(s.Schedulers.Swarm.SwarmID) == "" {
		return nil
	}
	binding := s.Schedulers.Swarm
	if isCoordinatorSession(s) {
		return nil
	}
	// Strict mode disables hot promotion; only Adaptive scoped_edit workers promote.
	if binding.Archetype != ArchetypeScopedEdit || NormalizeMode(binding.Mode) != ModeAdaptive {
		return nil
	}
	// Already promoted or running embedded Orchestrator.
	if s.Schedulers.Orchestrator != nil && s.Schedulers.Orchestrator.Enabled {
		return nil
	}
	if step.Kind != agentsvc.StepKindCommand || step.ExitCode == nil {
		return nil
	}
	normCmd := normalizeCommand(step.Command)
	if normCmd == "" {
		return nil
	}

	itemID := strings.TrimSpace(step.ItemID)

	if *step.ExitCode == 0 {
		m.mu.Lock()
		if st := m.failureTrack[s.ID]; st != nil {
			if itemID != "" {
				if st.seenItemIDs == nil {
					st.seenItemIDs = make(map[string]bool)
				}
				if st.seenItemIDs[itemID] {
					m.mu.Unlock()
					return nil
				}
				st.seenItemIDs[itemID] = true
			}
			if isVerificationCommand(normCmd) || normCmd == st.lastFailedCmd {
				st.consecutive = 0
				st.lastFailedCmd = ""
				st.lastStderr = ""
			}
		}
		m.mu.Unlock()
		return nil
	}

	// Non-zero exit code: ignore read-only search probes (e.g. rg/grep exiting 1 on no matches).
	if isReadOnlyProbeCommand(normCmd) && !isVerificationCommand(normCmd) {
		return nil
	}

	m.mu.Lock()
	st := m.failureTrack[s.ID]
	if st == nil {
		st = &verifyFailureState{seenItemIDs: make(map[string]bool)}
		m.failureTrack[s.ID] = st
	}
	if itemID != "" {
		if st.seenItemIDs == nil {
			st.seenItemIDs = make(map[string]bool)
		}
		if st.seenItemIDs[itemID] {
			m.mu.Unlock()
			return nil
		}
		st.seenItemIDs[itemID] = true
	}
	st.consecutive++
	st.lastFailedCmd = normCmd
	st.lastStderr = step.StderrTail
	count := st.consecutive
	shouldPromote := count >= ScopedEditPromoteFailureThreshold
	if shouldPromote {
		delete(m.failureTrack, s.ID)
	}
	m.mu.Unlock()

	if !shouldPromote {
		return nil
	}

	// Hot-promote child session in memory without restarting or changing its Session.ID.
	orc := &agentsvc.OrchestratorState{
		Enabled:                true,
		Phase:                  "plan_review",
		PlannerSlot:            agentsvc.ProfileSlotPlanner,
		ExecutorSlot:           agentsvc.ProfileSlotExecutor,
		ConsecutiveCmdFailures: count,
	}
	s.Schedulers.Orchestrator = orc

	if m.host != nil {
		_, _ = m.host.UpdateSession(s.ID, func(sess *agentsvc.Session) {
			sess.Schedulers.Orchestrator = orc.Clone()
		})
	}
	_, _ = m.board.UpdateMember(binding.SwarmID, binding.MemberName, func(mr *MemberRecord) error {
		mr.OrcPromoted = true
		return nil
	})
	if m.host != nil {
		if gw := m.host.Gateway(); gw != nil {
			gw.NotifyToolsChanged(s.ID)
		}
		m.host.EmitSchedulerEvent(s.ID, agentsvc.SchedulerEventMeta{
			Module:      ModuleID,
			EventKind:   "two_failure_escalation",
			FromPhase:   "execute",
			ToPhase:     "plan_review",
			FromSlot:    agentsvc.ProfileSlotExecutor,
			ToSlot:      agentsvc.ProfileSlotPlanner,
			Title:       fmt.Sprintf("Worker @%s promoted to Orchestrator plan_review", binding.MemberName),
			Detail:      fmt.Sprintf("%d consecutive verification failures on %q", count, normCmd),
			CreatedAtMs: m.nowFn().UnixMilli(),
		})
		if coordID := m.coordinatorSessionID(binding.SwarmID); coordID != "" {
			head, _ := m.board.HeadSeq(binding.SwarmID)
			m.emitDeltaToCoordinator(binding.SwarmID, coordID, head)
		}
	}
	return nil
}

// OnTurnSettled implements P3 Swarm ParkGuard (GuardPrioritySwarmPark = 31).
// If unread mentions targeting this member arrived after LastReadSeq, it idempotently blocks parking
// at most once per maxMentionSeq (recording LastParkBlockedSeq) and returns SettledContinueTurn.
func (m *Module) OnTurnSettled(ctx context.Context, s *agentsvc.Session, outcome agentsvc.TurnOutcome) (agentsvc.SettledAction, error) {
	if s == nil || s.Schedulers.Swarm == nil || strings.TrimSpace(s.Schedulers.Swarm.SwarmID) == "" {
		return agentsvc.SettledAction{Kind: agentsvc.SettledLetRest}, nil
	}
	// Never force-continue an explicitly interrupted or failed turn.
	if outcome.Status == "interrupted" || outcome.Status == "failed" {
		return agentsvc.SettledAction{Kind: agentsvc.SettledLetRest}, nil
	}

	binding := s.Schedulers.Swarm
	swarmID := binding.SwarmID

	member, found, err := m.board.FindMember(swarmID, binding.MemberName)
	if err != nil || !found {
		member, found, err = m.board.FindMemberBySession(swarmID, s.ID)
	}
	if err != nil || !found || member.Killed {
		return agentsvc.SettledAction{Kind: agentsvc.SettledLetRest}, nil
	}

	// Merge freshest cursor values from host store in case swarm_read_board ran during the turn.
	lastReadSeq := binding.LastReadSeq
	lastBlockedSeq := binding.LastParkBlockedSeq
	if m.host != nil {
		if live, _, ok := m.host.FindSession(s.ID); ok && live.Schedulers.Swarm != nil {
			if live.Schedulers.Swarm.LastReadSeq > lastReadSeq {
				lastReadSeq = live.Schedulers.Swarm.LastReadSeq
			}
			if live.Schedulers.Swarm.LastParkBlockedSeq > lastBlockedSeq {
				lastBlockedSeq = live.Schedulers.Swarm.LastParkBlockedSeq
			}
		}
	}

	unread, err := m.unreadWakeMessagesFor(swarmID, member, lastReadSeq)
	if err != nil {
		return agentsvc.SettledAction{Kind: agentsvc.SettledLetRest}, nil
	}

	if len(unread) == 0 {
		return agentsvc.SettledAction{Kind: agentsvc.SettledLetRest}, nil
	}

	maxMentionSeq := unread[len(unread)-1].Seq
	if maxMentionSeq <= lastReadSeq || maxMentionSeq <= lastBlockedSeq {
		return agentsvc.SettledAction{Kind: agentsvc.SettledLetRest}, nil
	}

	// Record idempotency watermark before returning SettledContinueTurn.
	binding.LastParkBlockedSeq = maxMentionSeq
	if m.host != nil {
		_, _ = m.host.UpdateSession(s.ID, func(sess *agentsvc.Session) {
			if sess.Schedulers.Swarm != nil && maxMentionSeq > sess.Schedulers.Swarm.LastParkBlockedSeq {
				sess.Schedulers.Swarm.LastParkBlockedSeq = maxMentionSeq
			}
		})
	}

	nextPrompt, block := formatUnreadMentionWake(member.Name, unread)
	return agentsvc.SettledAction{
		Kind:          agentsvc.SettledContinueTurn,
		Tier:          agentsvc.TierStopGuard,
		GuardPriority: agentsvc.GuardPrioritySwarmPark,
		GuardKey:      ParkGuardKey,
		StateSeq:      maxMentionSeq,
		NextPrompt:    nextPrompt,
		AppendContext: []string{block},
	}, nil
}

// HasPendingWork implements agentsvc.SwarmPendingInspector.
// It returns true while any non-killed, non-[done] worker is running, queued, or has unread work in flight,
// enabling Goal Guard [32] to yield with DeferredToSwarmWake so the Coordinator sleeps at zero token cost.
func (m *Module) HasPendingWork(s *agentsvc.Session) bool {
	if s == nil || s.Schedulers.Swarm == nil || strings.TrimSpace(s.Schedulers.Swarm.SwarmID) == "" {
		return false
	}
	swarmID := s.Schedulers.Swarm.SwarmID
	members, err := m.board.Members(swarmID)
	if err != nil || len(members) == 0 {
		return false
	}
	snap, err := m.DeriveSnapshot(swarmID)
	if err != nil {
		return false
	}
	derivedByName := make(map[string]string, len(snap.Members))
	for _, ms := range snap.Members {
		derivedByName[strings.ToLower(ms.Name)] = ms.DerivedStatus
	}

	for _, rec := range members {
		if rec.Role == agentsvc.SessionRoleCoordinator || rec.Killed {
			continue
		}
		derived := derivedByName[strings.ToLower(rec.Name)]
		if derived == StatusKilled || derived == StatusDone {
			continue
		}
		rt := m.memberRuntimeLookup(rec)
		if rt.Found && (rt.Status == "running" || rt.PendingCount > 0) {
			return true
		}
		if derived == StatusWorking {
			return true
		}
		// Errored or escalated workers require Coordinator intervention rather than Coordinator sleep.
		if (rt.Found && rt.Status == "error") || derived == StatusWaitingOnCoordinator {
			continue
		}
		if unread, _, err := m.board.UnreadMentionsFor(swarmID, rec, rt.LastReadSeq); err == nil && len(unread) > 0 {
			return true
		}
	}
	return false
}

// OnSessionIdle implements P4 agentsvc.IdleObserver: a zero-token deadlock detector.
// When all non-system, non-killed members are settled without [done], it scans the board tail for
// missed mentions, unread backlog, or crashed siblings and either wakes the stalling member or
// emits a Needs you alert card without consuming LLM tokens.
func (m *Module) OnSessionIdle(ctx context.Context, s *agentsvc.Session, outcome agentsvc.TurnOutcome) error {
	if s == nil || s.Schedulers.Swarm == nil || strings.TrimSpace(s.Schedulers.Swarm.SwarmID) == "" {
		return nil
	}
	if m.host == nil {
		return nil
	}
	swarmID := s.Schedulers.Swarm.SwarmID
	members, err := m.board.Members(swarmID)
	if err != nil || len(members) == 0 {
		return nil
	}
	snap, err := m.DeriveSnapshot(swarmID)
	if err != nil {
		return nil
	}

	derivedByName := make(map[string]agentsvc.SwarmMemberStatus, len(snap.Members))
	for _, ms := range snap.Members {
		derivedByName[strings.ToLower(ms.Name)] = ms
	}

	// First check the just-idled session itself for a sleep-boundary race mention or mentions_only=false
	// wait post (arrived between P3 ParkGuard returning SettledLetRest and Status flipping to idle)
	// even if siblings are still running.
	if outcome.Status != "interrupted" && outcome.Status != "failed" {
		if selfMember, found, mErr := m.board.FindMemberBySession(swarmID, s.ID); mErr == nil && found && !selfMember.Killed {
			selfDerived := derivedByName[strings.ToLower(selfMember.Name)].DerivedStatus
			selfRT := m.memberRuntimeLookup(selfMember)
			if selfDerived != StatusDone && (!selfRT.Found || (selfRT.Status != "running" && selfRT.PendingCount == 0 && selfRT.Status != "error" && selfRT.Status != "archived")) {
				if unread, uErr := m.unreadWakeMessagesFor(swarmID, selfMember, selfRT.LastReadSeq); uErr == nil && len(unread) > 0 {
					maxSeq := unread[len(unread)-1].Seq
					if prevSeq, ok := m.tryClaimP4Wake(swarmID, selfMember.Name, maxSeq); ok {
						wakePrompt, _ := formatUnreadMentionWake(selfMember.Name, unread)
						if err := m.host.WakeSession(ctx, selfMember.SessionID, wakePrompt, nil, nil); err == nil {
							m.clearWaiter(swarmID, selfMember.Name)
							m.host.EmitSchedulerEvent(selfMember.SessionID, agentsvc.SchedulerEventMeta{
								Module:      ModuleID,
								EventKind:   "deadlock_wake",
								Title:       fmt.Sprintf("Sleep-boundary recovery woke @%s", selfMember.Name),
								Detail:      fmt.Sprintf("Delivered missed board message through #%d", maxSeq),
								TargetSeq:   maxSeq,
								CreatedAtMs: m.nowFn().UnixMilli(),
							})
							return nil
						} else {
							m.rollbackP4Wake(swarmID, selfMember.Name, maxSeq, prevSeq)
						}
					}
				}
			}
		}
	}

	var coord *MemberRecord
	var activeWorkers []MemberRecord
	var crashed []string
	var stalled []string
	var waitingCoord []string

	for i := range members {
		rec := members[i]
		if rec.Killed {
			continue
		}
		rt := m.memberRuntimeLookup(rec)
		if rt.Found && (rt.Status == "running" || rt.PendingCount > 0) {
			// At least one member is still actively running or queued; no deadlock.
			return nil
		}
		if rec.Role == agentsvc.SessionRoleCoordinator {
			cp := rec
			coord = &cp
		} else {
			activeWorkers = append(activeWorkers, rec)
		}
		ms := derivedByName[strings.ToLower(rec.Name)]
		if rt.Found && rt.Status == "error" {
			detail := rec.Name
			if strings.TrimSpace(rt.LastError) != "" {
				detail = fmt.Sprintf("%s (%s)", rec.Name, strings.TrimSpace(rt.LastError))
			}
			crashed = append(crashed, detail)
		} else if ms.DerivedStatus == StatusWaitingOnCoordinator {
			waitingCoord = append(waitingCoord, rec.Name)
		} else if ms.DerivedStatus != StatusDone && ms.DerivedStatus != StatusKilled {
			stalled = append(stalled, rec.Name)
		}
	}

	// If all active workers are done and coordinator is also done, the swarm completed cleanly.
	allWorkersDone := len(activeWorkers) > 0
	for _, w := range activeWorkers {
		if derivedByName[strings.ToLower(w.Name)].DerivedStatus != StatusDone {
			allWorkersDone = false
			break
		}
	}
	coordDone := coord != nil && derivedByName[strings.ToLower(coord.Name)].DerivedStatus == StatusDone
	if (len(activeWorkers) == 0 || allWorkersDone) && coordDone {
		return nil
	}

	// 1. Recoverable deadlock: wake any healthy non-killed, non-done member that has missed unread messages.
	for _, rec := range members {
		if rec.Killed {
			continue
		}
		if derivedByName[strings.ToLower(rec.Name)].DerivedStatus == StatusDone {
			continue
		}
		rt := m.memberRuntimeLookup(rec)
		if rt.Found && (rt.Status == "error" || rt.Status == "archived") {
			continue
		}
		unread, err := m.unreadWakeMessagesFor(swarmID, rec, rt.LastReadSeq)
		if err != nil || len(unread) == 0 {
			continue
		}
		maxSeq := unread[len(unread)-1].Seq
		prevSeq, ok := m.tryClaimP4Wake(swarmID, rec.Name, maxSeq)
		if !ok {
			continue
		}
		wakePrompt, _ := formatUnreadMentionWake(rec.Name, unread)
		if err := m.host.WakeSession(ctx, rec.SessionID, wakePrompt, nil, nil); err == nil {
			m.clearWaiter(swarmID, rec.Name)
			m.host.EmitSchedulerEvent(rec.SessionID, agentsvc.SchedulerEventMeta{
				Module:      ModuleID,
				EventKind:   "deadlock_wake",
				Title:       fmt.Sprintf("Deadlock recovery woke @%s", rec.Name),
				Detail:      fmt.Sprintf("Delivered missed board message through #%d", maxSeq),
				TargetSeq:   maxSeq,
				CreatedAtMs: m.nowFn().UnixMilli(),
			})
			return nil
		}
		m.rollbackP4Wake(swarmID, rec.Name, maxSeq, prevSeq)
	}

	// 2. Recoverable deadlock: all workers finished [done] without tagging @coordinator, and Coordinator is idle.
	if allWorkersDone && coord != nil && !coordDone {
		coordRT := m.memberRuntimeLookup(*coord)
		if !coordRT.Found || (coordRT.Status != "error" && coordRT.Status != "archived") {
			var maxDoneSeq int64
			for _, w := range activeWorkers {
				if ms := derivedByName[strings.ToLower(w.Name)]; ms.LastSeq > maxDoneSeq {
					maxDoneSeq = ms.LastSeq
				}
			}
			if maxDoneSeq > coordRT.LastReadSeq {
				if prevSeq, ok := m.tryClaimP4Wake(swarmID, coord.Name, maxDoneSeq); ok {
					wakePrompt := fmt.Sprintf("All Swarm workers have posted [done] (latest #%d). Review the board results and complete or conclude the Swarm.", maxDoneSeq)
					if err := m.host.WakeSession(ctx, coord.SessionID, wakePrompt, nil, nil); err == nil {
						m.clearWaiter(swarmID, coord.Name)
						m.host.EmitSchedulerEvent(coord.SessionID, agentsvc.SchedulerEventMeta{
							Module:      ModuleID,
							EventKind:   "deadlock_wake",
							Title:       "Deadlock recovery woke @coordinator",
							Detail:      fmt.Sprintf("All workers completed through #%d", maxDoneSeq),
							TargetSeq:   maxDoneSeq,
							CreatedAtMs: m.nowFn().UnixMilli(),
						})
						return nil
					}
					m.rollbackP4Wake(swarmID, coord.Name, maxDoneSeq, prevSeq)
				}
			}
		}
	}

	// Do not raise a deadlock alert if no workers exist yet and there are no crashed members.
	if len(activeWorkers) == 0 && len(crashed) == 0 {
		return nil
	}

	// 3. Unrecoverable stall or crashed sibling: emit zero-token Needs you alert card on Coordinator.
	sort.Strings(crashed)
	sort.Strings(waitingCoord)
	sort.Strings(stalled)

	var reason string
	switch {
	case len(crashed) > 0:
		reason = fmt.Sprintf("Swarm stalled: crashed member(s) %s while all other members are idle", strings.Join(crashed, ", "))
	case len(waitingCoord) > 0:
		reason = fmt.Sprintf("Swarm stalled: worker(s) waiting on @coordinator (%s) while all members are idle", strings.Join(waitingCoord, ", "))
	default:
		reason = fmt.Sprintf("Swarm deadlock: all members idle without [done] (%s)", strings.Join(stalled, ", "))
	}

	if !m.tryClaimP4Alert(swarmID, snap.HeadSeq, reason) {
		return nil
	}
	_ = m.board.SetNeedsYouAlert(swarmID, reason)

	targetSessID := s.ID
	if coord != nil && coord.SessionID != "" {
		targetSessID = coord.SessionID
	}
	m.host.EmitSchedulerEvent(targetSessID, agentsvc.SchedulerEventMeta{
		Module:      ModuleID,
		EventKind:   "needs_you",
		Title:       "Needs you: Swarm stalled",
		Detail:      reason,
		TargetSeq:   snap.HeadSeq,
		CreatedAtMs: m.nowFn().UnixMilli(),
	})
	m.emitDeltaToCoordinator(swarmID, targetSessID, snap.HeadSeq)
	return nil
}

func (m *Module) memberRuntimeLookup(rec MemberRecord) MemberRuntimeState {
	if m.host == nil || strings.TrimSpace(rec.SessionID) == "" {
		return MemberRuntimeState{}
	}
	sess, _, ok := m.host.FindSession(rec.SessionID)
	if !ok {
		sess, _, ok = m.host.FindSessionAny(rec.SessionID)
		if !ok {
			return MemberRuntimeState{}
		}
	}
	prof := sess.UserSelection.Clone()
	var lastRead int64
	if sess.Schedulers.Swarm != nil {
		lastRead = sess.Schedulers.Swarm.LastReadSeq
	}
	orcEnabled := sess.Schedulers.Orchestrator != nil && sess.Schedulers.Orchestrator.Enabled
	return MemberRuntimeState{
		Found:                true,
		Status:               sess.Status,
		PendingCount:         sess.PendingCount,
		PendingApprovalCount: sess.PendingApprovalCount,
		LastReadSeq:          lastRead,
		LastError:            sess.LastError,
		Profile:              &prof,
		OrcEnabled:           orcEnabled,
	}
}

func (m *Module) persistSwarmBinding(sessionID string, binding *agentsvc.SwarmBinding) {
	if m.host == nil || binding == nil {
		return
	}
	cp := binding.Clone()
	_, _ = m.host.UpdateSession(sessionID, func(s *agentsvc.Session) {
		if s.Schedulers.Swarm == nil {
			s.Schedulers.Swarm = cp.Clone()
			return
		}
		s.Schedulers.Swarm.CoordinatorPassthrough = cp.CoordinatorPassthrough
		s.Schedulers.Swarm.PriorOrchestratorOn = cp.PriorOrchestratorOn
		if cp.LastReadSeq > s.Schedulers.Swarm.LastReadSeq {
			s.Schedulers.Swarm.LastReadSeq = cp.LastReadSeq
		}
		if cp.LastParkBlockedSeq > s.Schedulers.Swarm.LastParkBlockedSeq {
			s.Schedulers.Swarm.LastParkBlockedSeq = cp.LastParkBlockedSeq
		}
	})
}

func (m *Module) coordinatorSessionID(swarmID string) string {
	members, err := m.board.Members(swarmID)
	if err != nil {
		return ""
	}
	for _, rec := range members {
		if rec.Role == agentsvc.SessionRoleCoordinator {
			return rec.SessionID
		}
	}
	return ""
}

func (m *Module) emitDeltaToCoordinator(swarmID, coordSessionID string, afterSeq int64) {
	if m.host == nil || coordSessionID == "" {
		return
	}
	delta, err := m.ReadBoardDelta(swarmID, afterSeq, MaxBoardDeltaBytes)
	if err != nil {
		return
	}
	m.host.EmitSwarmBoardDelta(coordSessionID, delta)
}

func (m *Module) setWaiter(swarmID, memberName string, sub waitSubscription) {
	m.mu.Lock()
	defer m.mu.Unlock()
	bySwarm := m.waiters[swarmID]
	if bySwarm == nil {
		bySwarm = make(map[string]waitSubscription)
		m.waiters[swarmID] = bySwarm
	}
	bySwarm[strings.ToLower(memberName)] = sub
}

func (m *Module) getWaiter(swarmID, memberName string) (waitSubscription, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	bySwarm := m.waiters[swarmID]
	if bySwarm == nil {
		return waitSubscription{}, false
	}
	sub, ok := bySwarm[strings.ToLower(memberName)]
	return sub, ok
}

func (m *Module) clearWaiter(swarmID, memberName string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if bySwarm := m.waiters[swarmID]; bySwarm != nil {
		delete(bySwarm, strings.ToLower(memberName))
	}
}

func (m *Module) unreadWakeMessagesFor(swarmID string, member MemberRecord, lastReadSeq int64) ([]agentsvc.SwarmBoardMessage, error) {
	unread, _, err := m.board.UnreadMentionsFor(swarmID, member, lastReadSeq)
	if err != nil {
		return nil, err
	}
	sub, ok := m.getWaiter(swarmID, member.Name)
	if !ok || sub.mentionsOnly {
		return unread, nil
	}
	allNew, _, _, err := m.board.ReadMessagesSince(swarmID, max(lastReadSeq, sub.since), DefaultReadLimit)
	if err != nil || len(allNew) == 0 {
		return unread, nil
	}
	bySeq := make(map[int64]agentsvc.SwarmBoardMessage, len(unread)+len(allNew))
	for _, msg := range unread {
		bySeq[msg.Seq] = msg
	}
	for _, msg := range allNew {
		if !strings.EqualFold(msg.Sender, member.Name) {
			bySeq[msg.Seq] = msg
		}
	}
	if len(bySeq) == len(unread) {
		return unread, nil
	}
	merged := make([]agentsvc.SwarmBoardMessage, 0, len(bySeq))
	for _, msg := range bySeq {
		merged = append(merged, msg)
	}
	sort.Slice(merged, func(i, j int) bool { return merged[i].Seq < merged[j].Seq })
	return merged, nil
}

func (m *Module) tryClaimP4Wake(swarmID, memberName string, seq int64) (prev int64, claimed bool) {
	key := strings.ToLower(swarmID) + "\x00" + strings.ToLower(memberName)
	m.mu.Lock()
	defer m.mu.Unlock()
	prev = m.p4WakeWatermark[key]
	if seq <= prev {
		return prev, false
	}
	m.p4WakeWatermark[key] = seq
	return prev, true
}

func (m *Module) rollbackP4Wake(swarmID, memberName string, claimedSeq, prevSeq int64) {
	key := strings.ToLower(swarmID) + "\x00" + strings.ToLower(memberName)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.p4WakeWatermark[key] == claimedSeq {
		if prevSeq == 0 {
			delete(m.p4WakeWatermark, key)
		} else {
			m.p4WakeWatermark[key] = prevSeq
		}
	}
}

func (m *Module) tryClaimP4Alert(swarmID string, headSeq int64, reason string) bool {
	sig := fmt.Sprintf("%d:%s", headSeq, reason)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.p4AlertWatermark[swarmID] == sig {
		return false
	}
	m.p4AlertWatermark[swarmID] = sig
	return true
}

func isCoordinatorSession(s *agentsvc.Session) bool {
	if s == nil {
		return false
	}
	if strings.EqualFold(s.Lineage.Role, agentsvc.SessionRoleCoordinator) {
		return true
	}
	if s.Schedulers.Swarm != nil && strings.EqualFold(s.Schedulers.Swarm.MemberName, agentsvc.SessionRoleCoordinator) {
		return true
	}
	return false
}

func formatSwarmTurnContext(s *agentsvc.Session, snap BoardSnapshot, unread []agentsvc.SwarmBoardMessage, headSeq int64, maxBytes int) (string, int64) {
	binding := s.Schedulers.Swarm
	var b strings.Builder
	b.WriteString("<swarm_context>\n")
	fmt.Fprintf(&b, "swarm_id: %s\n", binding.SwarmID)
	fmt.Fprintf(&b, "member: %s\n", binding.MemberName)
	role := s.Lineage.Role
	if role == "" {
		role = agentsvc.SessionRoleWorker
	}
	fmt.Fprintf(&b, "role: %s\n", role)
	if binding.Archetype != "" {
		fmt.Fprintf(&b, "archetype: %s\n", binding.Archetype)
	}
	fmt.Fprintf(&b, "mode: %s\n", NormalizeMode(binding.Mode))
	if snap.Plan != nil && strings.TrimSpace(snap.Plan.Goal) != "" {
		fmt.Fprintf(&b, "goal: %s\n", strings.TrimSpace(snap.Plan.Goal))
	}
	if len(snap.Members) > 0 {
		b.WriteString("roster:\n")
		for _, ms := range snap.Members {
			fmt.Fprintf(&b, "- %s (%s, %s)\n", ms.Name, ms.Role, ms.DerivedStatus)
		}
	}
	fmt.Fprintf(&b, "board_head_seq: %d\n", headSeq)

	var lastSeq int64
	if len(unread) > 0 {
		b.WriteString("unread_board:\n")
		for _, msg := range unread {
			line := fmt.Sprintf("#%d %s: %s\n", msg.Seq, msg.Sender, strings.TrimSpace(msg.Text))
			if maxBytes > 0 && b.Len()+len(line)+len("</swarm_context>") > maxBytes {
				if lastSeq == 0 {
					rem := maxBytes - b.Len() - len("</swarm_context>") - 16
					if rem > 0 {
						b.WriteString(truncateUTF8(line, rem))
						b.WriteString("...[truncated]\n")
					}
					lastSeq = msg.Seq
				}
				break
			}
			b.WriteString(line)
			lastSeq = msg.Seq
		}
	}
	b.WriteString("</swarm_context>")
	return b.String(), lastSeq
}

func formatUnreadMentionWake(memberName string, unread []agentsvc.SwarmBoardMessage) (string, string) {
	var prompt strings.Builder
	fmt.Fprintf(&prompt, "Unread Swarm board messages addressing @%s arrived before parking:", memberName)
	var ctx strings.Builder
	ctx.WriteString("<swarm_unread_mentions>\n")
	for _, msg := range unread {
		line := fmt.Sprintf("#%d %s: %s", msg.Seq, msg.Sender, strings.TrimSpace(msg.Text))
		prompt.WriteString("\n- ")
		prompt.WriteString(line)
		ctx.WriteString(line)
		ctx.WriteByte('\n')
	}
	ctx.WriteString("</swarm_unread_mentions>")
	return prompt.String(), ctx.String()
}

func normalizeCommand(cmd string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(cmd)), " ")
}

func isVerificationCommand(normCmd string) bool {
	low := strings.ToLower(normCmd)
	indicators := []string{
		"go test", "go vet", "go build",
		"pytest", "unittest", "nosetests",
		"npm test", "pnpm test", "yarn test", "bun test", "vitest", "jest", "playwright", "cypress",
		"cargo test", "cargo check", "cargo clippy",
		"make test", "make check", "make verify", "make lint",
		"golangci-lint", "eslint", "tsc ", "mypy", "ruff", "flake8",
		"test.sh", "verify", "check", "lint",
	}
	for _, tok := range indicators {
		if strings.Contains(low, tok) {
			return true
		}
	}
	return false
}

func isReadOnlyProbeCommand(normCmd string) bool {
	fields := strings.Fields(strings.ToLower(normCmd))
	if len(fields) == 0 {
		return false
	}
	head := fields[0]
	switch head {
	case "rg", "grep", "egrep", "fgrep", "diff", "cmp", "test", "[", "which", "command":
		return true
	case "git":
		if len(fields) >= 2 && (fields[1] == "diff" || fields[1] == "grep" || fields[1] == "status" || fields[1] == "rev-parse") {
			return true
		}
	}
	return false
}
