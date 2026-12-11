//go:build !ios && !android

package swarm

import (
	"context"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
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
	priorOrc         map[string]*agentproto.OrchestratorState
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
		priorOrc:         make(map[string]*agentproto.OrchestratorState),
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
func (m *Module) ReadBoardDelta(swarmID string, afterSeq int64, maxBytes int) (agentproto.SwarmBoardDelta, error) {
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

	coordProfile := coordSess.EffectiveUserSelection()
	if priorOrcOn {
		plannerSlot := strings.TrimSpace(coordSess.Schedulers.Orchestrator.PlannerSlot)
		if plannerSlot == "" {
			plannerSlot = agentproto.ProfileSlotPlanner
		}
		if resolved, err := m.host.ResolveProfile(plannerSlot, coordSess, nil); err == nil {
			coordProfile = resolved
		}
	}

	plan := agentproto.SwarmPlan{
		Goal:    strings.TrimSpace(opts.Goal),
		Mode:    mode,
		Tasks:   slices.Clone(opts.Tasks),
		Threads: slices.Clone(opts.Threads),
	}
	coordRec := MemberRecord{
		Name:        agentproto.SessionRoleCoordinator,
		SessionID:   coordSess.ID,
		Role:        agentproto.SessionRoleCoordinator,
		Mode:        mode,
		Profile:     coordProfile,
		CreatedAtMs: m.nowFn().UnixMilli(),
		UpdatedAtMs: m.nowFn().UnixMilli(),
	}
	if err := m.board.InitSwarm(swarmID, plan, []MemberRecord{coordRec}); err != nil {
		return "", err
	}

	_, err := m.host.UpdateSession(coordSessionID, func(s *agentproto.Session) {
		s.Lineage.SwarmID = swarmID
		s.Lineage.Role = agentproto.SessionRoleCoordinator
		s.Schedulers.Swarm = &agentproto.SwarmBinding{
			SwarmID:                swarmID,
			MemberName:             agentproto.SessionRoleCoordinator,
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
	m.host.EmitSchedulerEvent(coordSessionID, agentproto.SchedulerEventMeta{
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
		if rec.Role == agentproto.SessionRoleCoordinator || rec.SessionID == coordSessionID {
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

	_, err := m.host.UpdateSession(coordSessionID, func(s *agentproto.Session) {
		s.Schedulers.Swarm = nil
		if s.Lineage.SwarmID == swarmID {
			s.Lineage.SwarmID = ""
		}
		if s.Lineage.Role == agentproto.SessionRoleCoordinator {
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
	m.host.EmitSchedulerEvent(coordSessionID, agentproto.SchedulerEventMeta{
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
func (m *Module) BeforeTurnStart(ctx context.Context, s *agentproto.Session, plan *agentsvc.TurnPlan) error {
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
					plannerSlot = agentproto.ProfileSlotPlanner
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
func (m *Module) OnApprovalRequest(ctx context.Context, s *agentproto.Session, req agentsvc.ApprovalRequest) (agentsvc.ApprovalDecision, error) {
	return agentsvc.ApprovalDecision{Action: agentsvc.ApprovalPassThrough}, nil
}

// OnStepObserved tracks consecutive verification command failures on Adaptive scoped_edit workers.
// On the 2nd consecutive failure, it hot-promotes the worker in memory by instantiating
// s.Schedulers.Orchestrator at Phase="plan_review" and calling MCPGateway.NotifyToolsChanged.
func (m *Module) OnStepObserved(ctx context.Context, s *agentproto.Session, step agentsvc.StepEvent) error {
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
		st := m.failureTrack[s.ID]
		if st == nil && itemID != "" {
			// Remember successes seen before any failure too: replayed after a
			// later failure, they must not reset the count a second time.
			st = &verifyFailureState{seenItemIDs: make(map[string]bool)}
			m.failureTrack[s.ID] = st
		}
		if st != nil {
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
	orc := &agentproto.OrchestratorState{
		Enabled:                true,
		Phase:                  "plan_review",
		PlannerSlot:            agentproto.ProfileSlotPlanner,
		ExecutorSlot:           agentproto.ProfileSlotExecutor,
		ConsecutiveCmdFailures: count,
	}
	s.Schedulers.Orchestrator = orc

	if m.host != nil {
		_, _ = m.host.UpdateSession(s.ID, func(sess *agentproto.Session) {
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
		m.host.EmitSchedulerEvent(s.ID, agentproto.SchedulerEventMeta{
			Module:      ModuleID,
			EventKind:   "two_failure_escalation",
			FromPhase:   "execute",
			ToPhase:     "plan_review",
			FromSlot:    agentproto.ProfileSlotExecutor,
			ToSlot:      agentproto.ProfileSlotPlanner,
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
func (m *Module) OnTurnSettled(ctx context.Context, s *agentproto.Session, outcome agentsvc.TurnOutcome) (agentsvc.SettledAction, error) {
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

	// Merge freshest cursor values from host store in case swarm_board ran during the turn.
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
		_, _ = m.host.UpdateSession(s.ID, func(sess *agentproto.Session) {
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
