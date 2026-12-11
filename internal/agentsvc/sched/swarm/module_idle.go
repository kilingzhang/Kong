//go:build !ios && !android

package swarm

import (
	"context"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"sort"
	"strings"
	"time"
)

// HasPendingWork implements agentsvc.SwarmPendingInspector.
// It returns true while any non-killed, non-[done] worker is running, queued, or has unread work in flight,
// enabling Goal Guard [32] to yield with DeferredToSwarmWake so the Coordinator sleeps at zero token cost.
func (m *Module) HasPendingWork(s *agentproto.Session) bool {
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
		if rec.Role == agentproto.SessionRoleCoordinator || rec.Killed {
			continue
		}
		derived := derivedByName[strings.ToLower(rec.Name)]
		if derived == StatusKilled || derived == StatusDone {
			continue
		}
		rt := m.memberRuntimeLookup(rec)
		if rt.Found && (rt.Status == "running" || rt.ActiveWork || rt.PendingCount > 0) {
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
func (m *Module) OnSessionIdle(ctx context.Context, s *agentproto.Session, outcome agentsvc.TurnOutcome) error {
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

	derivedByName := make(map[string]agentproto.SwarmMemberStatus, len(snap.Members))
	for _, ms := range snap.Members {
		derivedByName[strings.ToLower(ms.Name)] = ms
	}

	// First check the just-idled session itself for a sleep-boundary race mention or mentions_only=false
	// wait post (arrived between P3 ParkGuard returning SettledLetRest and Status flipping to idle)
	// even if siblings are still running.
	if m.tryWakeJustIdledMember(ctx, swarmID, s.ID, outcome, derivedByName) {
		return nil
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
		if rt.Found && (rt.Status == "running" || rt.ActiveWork || rt.PendingCount > 0) {
			// At least one member is still actively running or queued; no deadlock.
			return nil
		}
		if rec.Role == agentproto.SessionRoleCoordinator {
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

	if m.tryRecoverStalledSwarmMembers(ctx, swarmIdleRecoveryInput{
		swarmID:        swarmID,
		members:        members,
		derivedByName:  derivedByName,
		activeWorkers:  activeWorkers,
		coord:          coord,
		allWorkersDone: allWorkersDone,
		coordDone:      coordDone,
	}) {
		return nil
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
	m.host.EmitSchedulerEvent(targetSessID, agentproto.SchedulerEventMeta{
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

type swarmIdleRecoveryInput struct {
	swarmID        string
	members        []MemberRecord
	derivedByName  map[string]agentproto.SwarmMemberStatus
	activeWorkers  []MemberRecord
	coord          *MemberRecord
	allWorkersDone bool
	coordDone      bool
}

func (m *Module) tryWakeJustIdledMember(ctx context.Context, swarmID, sessionID string, outcome agentsvc.TurnOutcome, derivedByName map[string]agentproto.SwarmMemberStatus) bool {
	if outcome.Status == "interrupted" || outcome.Status == "failed" {
		return false
	}
	selfMember, found, mErr := m.board.FindMemberBySession(swarmID, sessionID)
	if mErr != nil || !found || selfMember.Killed {
		return false
	}
	selfDerived := derivedByName[strings.ToLower(selfMember.Name)].DerivedStatus
	selfRT := m.memberRuntimeLookup(selfMember)
	if selfDerived == StatusDone || (selfRT.Found && (selfRT.Status == "running" || selfRT.ActiveWork || selfRT.PendingCount != 0 || selfRT.Status == "error" || selfRT.Status == "archived")) {
		return false
	}
	unread, uErr := m.unreadWakeMessagesFor(swarmID, selfMember, selfRT.LastReadSeq)
	if uErr != nil || len(unread) == 0 {
		return false
	}
	maxSeq := unread[len(unread)-1].Seq
	prevSeq, ok := m.tryClaimP4Wake(swarmID, selfMember.Name, maxSeq)
	if !ok {
		return false
	}
	wakePrompt, _ := formatUnreadMentionWake(selfMember.Name, unread)
	if err := m.host.WakeSession(ctx, selfMember.SessionID, wakePrompt, nil, nil); err == nil {
		m.clearWaiter(swarmID, selfMember.Name)
		m.host.EmitSchedulerEvent(selfMember.SessionID, agentproto.SchedulerEventMeta{
			Module:      ModuleID,
			EventKind:   "deadlock_wake",
			Title:       fmt.Sprintf("Sleep-boundary recovery woke @%s", selfMember.Name),
			Detail:      fmt.Sprintf("Delivered missed board message through #%d", maxSeq),
			TargetSeq:   maxSeq,
			CreatedAtMs: m.nowFn().UnixMilli(),
		})
		return true
	}
	m.rollbackP4Wake(swarmID, selfMember.Name, maxSeq, prevSeq)
	return false
}

func (m *Module) tryRecoverStalledSwarmMembers(ctx context.Context, in swarmIdleRecoveryInput) bool {
	// 1. Recoverable deadlock: wake any healthy non-killed, non-done member that has missed unread messages.
	for _, rec := range in.members {
		if rec.Killed || in.derivedByName[strings.ToLower(rec.Name)].DerivedStatus == StatusDone {
			continue
		}
		rt := m.memberRuntimeLookup(rec)
		if rt.Found && (rt.Status == "error" || rt.Status == "archived") {
			continue
		}
		if rt.ActiveWork {
			// The member is still finishing background work; waking it now would
			// overlap a scheduled turn with work that is already in flight.
			continue
		}
		unread, err := m.unreadWakeMessagesFor(in.swarmID, rec, rt.LastReadSeq)
		if err != nil || len(unread) == 0 {
			continue
		}
		maxSeq := unread[len(unread)-1].Seq
		prevSeq, ok := m.tryClaimP4Wake(in.swarmID, rec.Name, maxSeq)
		if !ok {
			continue
		}
		wakePrompt, _ := formatUnreadMentionWake(rec.Name, unread)
		if err := m.host.WakeSession(ctx, rec.SessionID, wakePrompt, nil, nil); err == nil {
			m.clearWaiter(in.swarmID, rec.Name)
			m.host.EmitSchedulerEvent(rec.SessionID, agentproto.SchedulerEventMeta{
				Module:      ModuleID,
				EventKind:   "deadlock_wake",
				Title:       fmt.Sprintf("Deadlock recovery woke @%s", rec.Name),
				Detail:      fmt.Sprintf("Delivered missed board message through #%d", maxSeq),
				TargetSeq:   maxSeq,
				CreatedAtMs: m.nowFn().UnixMilli(),
			})
			return true
		}
		m.rollbackP4Wake(in.swarmID, rec.Name, maxSeq, prevSeq)
	}

	// 2. Recoverable deadlock: all workers finished [done] without tagging @coordinator, and Coordinator is idle.
	if in.allWorkersDone && in.coord != nil && !in.coordDone {
		coordRT := m.memberRuntimeLookup(*in.coord)
		if coordRT.ActiveWork {
			return false
		}
		if !coordRT.Found || (coordRT.Status != "error" && coordRT.Status != "archived") {
			var maxDoneSeq int64
			for _, w := range in.activeWorkers {
				if ms := in.derivedByName[strings.ToLower(w.Name)]; ms.LastSeq > maxDoneSeq {
					maxDoneSeq = ms.LastSeq
				}
			}
			if maxDoneSeq > coordRT.LastReadSeq {
				if prevSeq, ok := m.tryClaimP4Wake(in.swarmID, in.coord.Name, maxDoneSeq); ok {
					wakePrompt := fmt.Sprintf("All Swarm workers have posted [done] (latest #%d). Review the board results and complete or conclude the Swarm.", maxDoneSeq)
					if err := m.host.WakeSession(ctx, in.coord.SessionID, wakePrompt, nil, nil); err == nil {
						m.clearWaiter(in.swarmID, in.coord.Name)
						m.host.EmitSchedulerEvent(in.coord.SessionID, agentproto.SchedulerEventMeta{
							Module:      ModuleID,
							EventKind:   "deadlock_wake",
							Title:       "Deadlock recovery woke @coordinator",
							Detail:      fmt.Sprintf("All workers completed through #%d", maxDoneSeq),
							TargetSeq:   maxDoneSeq,
							CreatedAtMs: m.nowFn().UnixMilli(),
						})
						return true
					}
					m.rollbackP4Wake(in.swarmID, in.coord.Name, maxDoneSeq, prevSeq)
				}
			}
		}
	}
	return false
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
	prof := sess.EffectiveUserSelection()
	var lastRead int64
	if sess.Schedulers.Swarm != nil {
		lastRead = sess.Schedulers.Swarm.LastReadSeq
	}
	orcEnabled := sess.Schedulers.Orchestrator != nil && sess.Schedulers.Orchestrator.Enabled
	activeWork := false
	if workHost, ok := m.host.(agentsvc.SessionWorkHost); ok {
		activeWork = workHost.SessionHasActiveWork(rec.SessionID)
	}
	return MemberRuntimeState{
		Found:                true,
		Status:               sess.Status,
		InterruptedByRestart: sess.InterruptedByRestart,
		ActiveWork:           activeWork,
		PendingCount:         sess.PendingCount,
		PendingApprovalCount: sess.PendingApprovalCount,
		LastReadSeq:          lastRead,
		LastError:            sess.LastError,
		Profile:              &prof,
		OrcEnabled:           orcEnabled,
	}
}

// ReconcilePendingSwarms scans persisted Swarms after daemon startup and wakes stalled members
// with missed unread messages (after a one-shot grace window when any member was interrupted by restart).
func (m *Module) ReconcilePendingSwarms(ctx context.Context, grace time.Duration) {
	if m == nil || m.host == nil || m.board == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if grace <= 0 {
		grace = 15 * time.Second
	}
	for _, swarmID := range m.board.ListSwarmIDs() {
		members, err := m.board.Members(swarmID)
		if err != nil || len(members) == 0 {
			continue
		}
		snap, err := m.DeriveSnapshot(swarmID)
		if err != nil {
			continue
		}
		derivedByName := make(map[string]agentproto.SwarmMemberStatus, len(snap.Members))
		for _, ms := range snap.Members {
			derivedByName[strings.ToLower(ms.Name)] = ms
		}
		var coord *MemberRecord
		var activeWorkers []MemberRecord
		anyActive := false
		anyLive := false
		hasRestartInterrupted := false
		for i := range members {
			rec := members[i]
			if rec.Killed {
				continue
			}
			rt := m.memberRuntimeLookup(rec)
			if rt.Found && rt.Status != "archived" {
				anyLive = true
			}
			if rt.Found && (rt.Status == "running" || rt.ActiveWork || rt.PendingCount > 0) {
				anyActive = true
				break
			}
			if rec.Role == agentproto.SessionRoleCoordinator {
				cp := rec
				coord = &cp
			} else {
				activeWorkers = append(activeWorkers, rec)
			}
			ms := derivedByName[strings.ToLower(rec.Name)]
			if ms.DerivedStatus != StatusDone && ms.DerivedStatus != StatusKilled &&
				rt.Found && rt.Status == "interrupted" && rt.InterruptedByRestart {
				hasRestartInterrupted = true
			}
		}
		if anyActive || !anyLive {
			continue
		}
		allWorkersDone := len(activeWorkers) > 0
		for _, w := range activeWorkers {
			if derivedByName[strings.ToLower(w.Name)].DerivedStatus != StatusDone {
				allWorkersDone = false
				break
			}
		}
		coordDone := coord != nil && derivedByName[strings.ToLower(coord.Name)].DerivedStatus == StatusDone
		if (len(activeWorkers) == 0 || allWorkersDone) && coordDone {
			continue
		}
		sid := swarmID
		waitGrace := hasRestartInterrupted
		go func() {
			if waitGrace {
				timer := time.NewTimer(grace)
				select {
				case <-ctx.Done():
					timer.Stop()
					return
				case <-timer.C:
				}
			}
			if ctx.Err() != nil {
				return
			}
			m.reconcileSwarmStartup(ctx, sid)
		}()
	}
}

func (m *Module) reconcileSwarmStartup(ctx context.Context, swarmID string) {
	if ctx.Err() != nil {
		return
	}
	members, err := m.board.Members(swarmID)
	if err != nil || len(members) == 0 {
		return
	}
	snap, err := m.DeriveSnapshot(swarmID)
	if err != nil {
		return
	}
	derivedByName := make(map[string]agentproto.SwarmMemberStatus, len(snap.Members))
	for _, ms := range snap.Members {
		derivedByName[strings.ToLower(ms.Name)] = ms
	}
	var coord *MemberRecord
	var activeWorkers []MemberRecord
	anyLive := false
	for i := range members {
		rec := members[i]
		if rec.Killed {
			continue
		}
		rt := m.memberRuntimeLookup(rec)
		if rt.Found && rt.Status != "archived" {
			anyLive = true
		}
		if rt.Found && (rt.Status == "running" || rt.ActiveWork || rt.PendingCount > 0) {
			return
		}
		if rec.Role == agentproto.SessionRoleCoordinator {
			cp := rec
			coord = &cp
		} else {
			activeWorkers = append(activeWorkers, rec)
		}
	}
	if !anyLive {
		return
	}
	allWorkersDone := len(activeWorkers) > 0
	for _, w := range activeWorkers {
		if derivedByName[strings.ToLower(w.Name)].DerivedStatus != StatusDone {
			allWorkersDone = false
			break
		}
	}
	coordDone := coord != nil && derivedByName[strings.ToLower(coord.Name)].DerivedStatus == StatusDone
	if (len(activeWorkers) == 0 || allWorkersDone) && coordDone {
		return
	}

	wokeAny := false
	for _, rec := range members {
		if ctx.Err() != nil {
			return
		}
		if rec.Killed || derivedByName[strings.ToLower(rec.Name)].DerivedStatus == StatusDone {
			continue
		}
		rt := m.memberRuntimeLookup(rec)
		if !rt.Found || rt.Status == "error" || rt.Status == "archived" || rt.ActiveWork {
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
			m.host.EmitSchedulerEvent(rec.SessionID, agentproto.SchedulerEventMeta{
				Module:      ModuleID,
				EventKind:   "deadlock_wake",
				Title:       fmt.Sprintf("Startup recovery woke @%s", rec.Name),
				Detail:      fmt.Sprintf("Delivered missed board message through #%d", maxSeq),
				TargetSeq:   maxSeq,
				CreatedAtMs: m.nowFn().UnixMilli(),
			})
			wokeAny = true
			continue
		}
		m.rollbackP4Wake(swarmID, rec.Name, maxSeq, prevSeq)
	}
	if wokeAny {
		return
	}
	m.tryRecoverStalledSwarmMembers(ctx, swarmIdleRecoveryInput{
		swarmID:        swarmID,
		members:        members,
		derivedByName:  derivedByName,
		activeWorkers:  activeWorkers,
		coord:          coord,
		allWorkersDone: allWorkersDone,
		coordDone:      coordDone,
	})
}

func (m *Module) persistSwarmBinding(sessionID string, binding *agentproto.SwarmBinding) {
	if m.host == nil || binding == nil {
		return
	}
	cp := binding.Clone()
	_, _ = m.host.UpdateSession(sessionID, func(s *agentproto.Session) {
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
		if rec.Role == agentproto.SessionRoleCoordinator {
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

func (m *Module) unreadWakeMessagesFor(swarmID string, member MemberRecord, lastReadSeq int64) ([]agentproto.SwarmBoardMessage, error) {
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
	bySeq := make(map[int64]agentproto.SwarmBoardMessage, len(unread)+len(allNew))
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
	merged := make([]agentproto.SwarmBoardMessage, 0, len(bySeq))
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

func isCoordinatorSession(s *agentproto.Session) bool {
	if s == nil {
		return false
	}
	if strings.EqualFold(s.Lineage.Role, agentproto.SessionRoleCoordinator) {
		return true
	}
	if s.Schedulers.Swarm != nil && strings.EqualFold(s.Schedulers.Swarm.MemberName, agentproto.SessionRoleCoordinator) {
		return true
	}
	return false
}

func formatSwarmTurnContext(s *agentproto.Session, snap BoardSnapshot, unread []agentproto.SwarmBoardMessage, headSeq int64, maxBytes int) (string, int64) {
	binding := s.Schedulers.Swarm
	var b strings.Builder
	b.WriteString("<swarm_context>\n")
	fmt.Fprintf(&b, "swarm_id: %s\n", binding.SwarmID)
	fmt.Fprintf(&b, "member: %s\n", binding.MemberName)
	role := s.Lineage.Role
	if role == "" {
		role = agentproto.SessionRoleWorker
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

func formatUnreadMentionWake(memberName string, unread []agentproto.SwarmBoardMessage) (string, string) {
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
