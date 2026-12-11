//go:build !ios && !android

package swarm

import (
	"context"
	"encoding/json"
	"fmt"
	"kong/internal/agentproto"
	"slices"
	"strings"

	"kong/internal/agentsvc"
)

// HandleToolCall dispatches one Swarm control tool invocation after authenticating callerSessionID
// strictly from the session store (never trusting caller or role claims in rawArgs).
func (m *Module) HandleToolCall(ctx context.Context, callerSessionID, toolName string, rawArgs json.RawMessage) (json.RawMessage, error) {
	switch strings.TrimSpace(toolName) {
	case ToolSwarmManage:
		var args ManageArgs
		if len(rawArgs) > 0 {
			if err := json.Unmarshal(rawArgs, &args); err != nil {
				return nil, fmt.Errorf("%w: decode %s args: %v", ErrInvalidArgument, ToolSwarmManage, err)
			}
		}
		res, err := m.HandleManage(ctx, callerSessionID, args)
		if err != nil {
			return nil, err
		}
		return json.Marshal(res)

	case ToolSwarmPost:
		var args PostMessageArgs
		if len(rawArgs) > 0 {
			if err := json.Unmarshal(rawArgs, &args); err != nil {
				return nil, fmt.Errorf("%w: decode %s args: %v", ErrInvalidArgument, ToolSwarmPost, err)
			}
		}
		res, err := m.HandlePostMessage(ctx, callerSessionID, args)
		if err != nil {
			return nil, err
		}
		return json.Marshal(res)

	case ToolSwarmBoard:
		var args ReadBoardArgs
		if len(rawArgs) > 0 {
			if err := json.Unmarshal(rawArgs, &args); err != nil {
				return nil, fmt.Errorf("%w: decode %s args: %v", ErrInvalidArgument, ToolSwarmBoard, err)
			}
		}
		res, err := m.HandleReadBoard(ctx, callerSessionID, args)
		if err != nil {
			return nil, err
		}
		return json.Marshal(res)

	case ToolSwarmWait:
		var args WaitArgs
		if len(rawArgs) > 0 {
			if err := json.Unmarshal(rawArgs, &args); err != nil {
				return nil, fmt.Errorf("%w: decode %s args: %v", ErrInvalidArgument, ToolSwarmWait, err)
			}
		}
		res, err := m.HandleWait(ctx, callerSessionID, args)
		if err != nil {
			return nil, err
		}
		return json.Marshal(res)

	default:
		return nil, fmt.Errorf("%w: unknown swarm tool %q", ErrInvalidArgument, toolName)
	}
}

type callerIdentity struct {
	session       agentproto.Session
	project       agentproto.Project
	swarmID       string
	member        MemberRecord
	isCoordinator bool
}

func (m *Module) authenticateCaller(callerSessionID string) (callerIdentity, error) {
	if m.host == nil {
		return callerIdentity{}, fmt.Errorf("%w: scheduler host unavailable", ErrCapabilityDenied)
	}
	sess, proj, ok := m.host.FindSession(callerSessionID)
	if !ok {
		return callerIdentity{}, fmt.Errorf("%w: unknown session %q", ErrCapabilityDenied, callerSessionID)
	}
	if sess.Schedulers.Swarm == nil || strings.TrimSpace(sess.Schedulers.Swarm.SwarmID) == "" {
		return callerIdentity{}, fmt.Errorf("%w: session is not bound to an active swarm", ErrCapabilityDenied)
	}
	swarmID := sess.Schedulers.Swarm.SwarmID
	member, found, err := m.board.FindMemberBySession(swarmID, sess.ID)
	if err != nil || !found {
		member, found, err = m.board.FindMember(swarmID, sess.Schedulers.Swarm.MemberName)
	}
	if err != nil || !found {
		return callerIdentity{}, fmt.Errorf("%w: caller is not a registered member of swarm %s", ErrCapabilityDenied, swarmID)
	}
	if member.Killed || sess.Status == "archived" {
		return callerIdentity{}, fmt.Errorf("%w: member %s is killed", ErrCapabilityDenied, member.Name)
	}
	return callerIdentity{
		session:       sess,
		project:       proj,
		swarmID:       swarmID,
		member:        member,
		isCoordinator: isCoordinatorSession(&sess) || member.Role == agentproto.SessionRoleCoordinator,
	}, nil
}

// HandleManage executes swarm_manage actions enforcing strict role & spawn ownership boundaries.
func (m *Module) HandleManage(ctx context.Context, callerSessionID string, args ManageArgs) (ManageResult, error) {
	caller, err := m.authenticateCaller(callerSessionID)
	if err != nil {
		return ManageResult{}, err
	}

	action := strings.ToLower(strings.TrimSpace(args.Action))
	switch action {
	case "status":
		snap, err := m.DeriveSnapshot(caller.swarmID)
		if err != nil {
			return ManageResult{}, err
		}
		mode := ModeAdaptive
		if snap.Plan != nil {
			mode = NormalizeMode(snap.Plan.Mode)
		}
		return ManageResult{
			Action:  action,
			SwarmID: caller.swarmID,
			Mode:    mode,
			Members: snap.Members,
			Plan:    snap.Plan,
		}, nil

	case "models":
		// Return current roster profiles and semantic slot summary.
		snap, err := m.DeriveSnapshot(caller.swarmID)
		if err != nil {
			return ManageResult{}, err
		}
		return ManageResult{
			Action:  action,
			SwarmID: caller.swarmID,
			Members: snap.Members,
		}, nil

	case "add":
		return m.handleAdd(ctx, caller, args)

	case "kill":
		return m.handleKill(ctx, caller, args)

	case "model":
		return m.handleModelSwitch(ctx, caller, args)

	case "title":
		if !caller.isCoordinator {
			return ManageResult{}, fmt.Errorf("%w: action %q is coordinator-only", ErrCapabilityDenied, action)
		}
		title := strings.TrimSpace(args.Title)
		if title == "" {
			return ManageResult{}, fmt.Errorf("%w: title is required", ErrInvalidArgument)
		}
		plan, err := m.board.Plan(caller.swarmID)
		if err != nil || plan == nil {
			plan = &agentproto.SwarmPlan{Mode: caller.member.Mode}
		}
		plan.Goal = title
		if err := m.board.WritePlan(caller.swarmID, *plan); err != nil {
			return ManageResult{}, err
		}
		_, _ = m.host.UpdateSession(caller.session.ID, func(s *agentproto.Session) {
			s.Title = title
		})
		head, _ := m.board.HeadSeq(caller.swarmID)
		m.emitDeltaToCoordinator(caller.swarmID, caller.session.ID, head)
		return ManageResult{
			Action:  action,
			SwarmID: caller.swarmID,
			Title:   title,
			Plan:    plan,
		}, nil

	case "plan":
		if !caller.isCoordinator {
			return ManageResult{}, fmt.Errorf("%w: action %q is coordinator-only", ErrCapabilityDenied, action)
		}
		if args.Plan == nil {
			return ManageResult{}, fmt.Errorf("%w: plan payload is required", ErrInvalidArgument)
		}
		nextPlan := clonePlan(args.Plan)
		if nextPlan.Mode == "" {
			if existing, _ := m.board.Plan(caller.swarmID); existing != nil {
				nextPlan.Mode = existing.Mode
			}
		}
		nextPlan.Mode = NormalizeMode(nextPlan.Mode)
		if err := m.board.WritePlan(caller.swarmID, *nextPlan); err != nil {
			return ManageResult{}, err
		}
		head, _ := m.board.HeadSeq(caller.swarmID)
		m.emitDeltaToCoordinator(caller.swarmID, caller.session.ID, head)
		return ManageResult{
			Action:  action,
			SwarmID: caller.swarmID,
			Mode:    nextPlan.Mode,
			Plan:    nextPlan,
		}, nil

	case "mode":
		if !caller.isCoordinator {
			return ManageResult{}, fmt.Errorf("%w: action %q is coordinator-only", ErrCapabilityDenied, action)
		}
		nextMode := NormalizeMode(args.Mode)
		plan, err := m.board.Plan(caller.swarmID)
		if err != nil || plan == nil {
			plan = &agentproto.SwarmPlan{}
		}
		plan.Mode = nextMode
		if err := m.board.WritePlan(caller.swarmID, *plan); err != nil {
			return ManageResult{}, err
		}
		_, _ = m.host.UpdateSession(caller.session.ID, func(s *agentproto.Session) {
			if s.Schedulers.Swarm != nil {
				s.Schedulers.Swarm.Mode = nextMode
			}
		})
		_, _ = m.board.UpdateMember(caller.swarmID, caller.member.Name, func(mr *MemberRecord) error {
			mr.Mode = nextMode
			return nil
		})
		head, _ := m.board.HeadSeq(caller.swarmID)
		m.emitDeltaToCoordinator(caller.swarmID, caller.session.ID, head)
		return ManageResult{
			Action:  action,
			SwarmID: caller.swarmID,
			Mode:    nextMode,
			Plan:    plan,
		}, nil

	case "end":
		if !caller.isCoordinator {
			return ManageResult{}, fmt.Errorf("%w: action %q is coordinator-only", ErrCapabilityDenied, action)
		}
		if err := m.EndCollaboration(ctx, caller.session.ID); err != nil {
			return ManageResult{}, err
		}
		return ManageResult{
			Action:  action,
			SwarmID: caller.swarmID,
			Ended:   true,
		}, nil

	default:
		return ManageResult{}, fmt.Errorf("%w: unsupported manage action %q", ErrInvalidArgument, args.Action)
	}
}

func (m *Module) resolveAuthorForVerifier(caller callerIdentity, explicitAuthor string) (*agentproto.ExecutionProfile, string) {
	if name := strings.TrimSpace(explicitAuthor); name != "" {
		if rec, found, err := m.board.FindMember(caller.swarmID, name); err == nil && found {
			prof := rec.Profile.Clone()
			if sess, _, ok := m.host.FindSession(rec.SessionID); ok && hasProfileIdentity(sess.EffectiveUserSelection()) {
				prof = sess.EffectiveUserSelection()
			}
			return &prof, rec.SessionID
		}
	}
	if !caller.isCoordinator {
		prof := caller.session.EffectiveUserSelection()
		return &prof, caller.session.ID
	}
	// Coordinator did not name an author: pick the most recently updated non-killed edit worker.
	members, err := m.board.Members(caller.swarmID)
	if err == nil {
		var best *MemberRecord
		for i := range members {
			rec := members[i]
			if rec.Killed || rec.Role == agentproto.SessionRoleCoordinator || rec.Archetype == ArchetypeVerify {
				continue
			}
			if rec.Archetype == ArchetypeScopedEdit || rec.Archetype == ArchetypeComplexModule {
				if best == nil || rec.UpdatedAtMs >= best.UpdatedAtMs {
					cp := rec
					best = &cp
				}
			}
		}
		if best != nil {
			prof := best.Profile.Clone()
			if sess, _, ok := m.host.FindSession(best.SessionID); ok && hasProfileIdentity(sess.EffectiveUserSelection()) {
				prof = sess.EffectiveUserSelection()
			}
			return &prof, best.SessionID
		}
	}
	prof := caller.session.EffectiveUserSelection()
	return &prof, caller.session.ID
}

func hasProfileIdentity(p agentproto.ExecutionProfile) bool {
	return strings.TrimSpace(p.Driver) != "" ||
		strings.TrimSpace(p.ProviderInstanceID) != "" ||
		strings.TrimSpace(p.Model) != ""
}

func (m *Module) handleKill(ctx context.Context, caller callerIdentity, args ManageArgs) (ManageResult, error) {
	targetName := strings.ToLower(strings.TrimSpace(args.Name))
	if targetName == "" {
		return ManageResult{}, fmt.Errorf("%w: target member name is required", ErrInvalidArgument)
	}
	if targetName == agentproto.SessionRoleCoordinator {
		return ManageResult{}, fmt.Errorf("%w: coordinator cannot be killed", ErrCapabilityDenied)
	}
	target, found, err := m.board.FindMember(caller.swarmID, targetName)
	if err != nil {
		return ManageResult{}, err
	}
	if !found {
		return ManageResult{}, fmt.Errorf("%w: %s", ErrMemberNotFound, targetName)
	}

	// Ownership enforcement: Coordinator can kill any worker; a Worker may ONLY kill helpers it spawned.
	if !caller.isCoordinator && !strings.EqualFold(target.SpawnedBy, caller.member.Name) {
		return ManageResult{}, fmt.Errorf("%w: worker %s cannot kill %s (spawned by %s)", ErrCapabilityDenied, caller.member.Name, target.Name, target.SpawnedBy)
	}

	updated, err := m.board.UpdateMember(caller.swarmID, target.Name, func(mr *MemberRecord) error {
		mr.Killed = true
		return nil
	})
	if err != nil {
		return ManageResult{}, err
	}
	m.clearWaiter(caller.swarmID, target.Name)
	m.mu.Lock()
	delete(m.failureTrack, target.SessionID)
	m.mu.Unlock()

	_ = m.host.InterruptSession(ctx, target.SessionID)
	_ = m.host.CloseChildSession(ctx, target.SessionID, false)

	if target.WorktreeLeaseID != "" {
		if wtMgr := m.host.Worktrees(); wtMgr != nil {
			if relErr := wtMgr.Release(ctx, target.WorktreeLeaseID, false); relErr == nil {
				updated, _ = m.board.UpdateMember(caller.swarmID, target.Name, func(mr *MemberRecord) error {
					mr.WorktreeLeaseID = ""
					return nil
				})
			}
		}
	}

	if coordID := m.coordinatorSessionID(caller.swarmID); coordID != "" {
		head, _ := m.board.HeadSeq(caller.swarmID)
		m.emitDeltaToCoordinator(caller.swarmID, coordID, head)
	}

	status := agentproto.SwarmMemberStatus{
		Name:            updated.Name,
		SessionID:       updated.SessionID,
		Role:            updated.Role,
		Archetype:       updated.Archetype,
		DerivedStatus:   StatusKilled,
		Profile:         updated.Profile,
		WorktreeLeaseID: updated.WorktreeLeaseID,
		SpawnedBy:       updated.SpawnedBy,
		OrcPromoted:     updated.OrcPromoted,
	}
	return ManageResult{
		Action:  "kill",
		SwarmID: caller.swarmID,
		Member:  &status,
	}, nil
}

func (m *Module) handleModelSwitch(ctx context.Context, caller callerIdentity, args ManageArgs) (ManageResult, error) {
	targetName := strings.ToLower(strings.TrimSpace(args.Name))
	if targetName == "" {
		targetName = caller.member.Name
	}
	target, found, err := m.board.FindMember(caller.swarmID, targetName)
	if err != nil {
		return ManageResult{}, err
	}
	if !found {
		return ManageResult{}, fmt.Errorf("%w: %s", ErrMemberNotFound, targetName)
	}
	if target.Killed {
		return ManageResult{}, fmt.Errorf("%w: cannot switch model on killed member %s", ErrCapabilityDenied, target.Name)
	}

	// Ownership enforcement: Workers may switch ONLY their own model or helpers they spawned.
	if !caller.isCoordinator &&
		!strings.EqualFold(target.Name, caller.member.Name) &&
		!strings.EqualFold(target.SpawnedBy, caller.member.Name) {
		return ManageResult{}, fmt.Errorf("%w: worker %s cannot change model of %s", ErrCapabilityDenied, caller.member.Name, target.Name)
	}

	targetSess, _, ok := m.host.FindSession(target.SessionID)
	if !ok {
		return ManageResult{}, agentsvc.ErrSessionNotFound
	}

	nextProf := targetSess.EffectiveUserSelection()
	if slotOrID := strings.TrimSpace(args.Profile); slotOrID != "" {
		resolved, err := m.host.ResolveProfile(slotOrID, targetSess, nil)
		if err != nil {
			return ManageResult{}, err
		}
		nextProf = resolved
	}
	if model := strings.TrimSpace(args.Model); model != "" {
		nextProf.Model = model
	}
	if effort := strings.TrimSpace(args.Effort); effort != "" {
		nextProf.Effort = effort
	}
	nextProf = agentproto.NormalizeExecutionProfile(nextProf)

	if _, err := m.host.UpdateSession(target.SessionID, func(s *agentproto.Session) {
		s.UserSelection = nextProf.Clone()
		s.PendingSelection = nil
	}); err != nil {
		return ManageResult{}, err
	}
	updated, err := m.board.UpdateMember(caller.swarmID, target.Name, func(mr *MemberRecord) error {
		mr.Profile = nextProf.Clone()
		return nil
	})
	if err != nil {
		return ManageResult{}, err
	}

	if coordID := m.coordinatorSessionID(caller.swarmID); coordID != "" {
		head, _ := m.board.HeadSeq(caller.swarmID)
		m.emitDeltaToCoordinator(caller.swarmID, coordID, head)
	}

	status := agentproto.SwarmMemberStatus{
		Name:            updated.Name,
		SessionID:       updated.SessionID,
		Role:            updated.Role,
		Archetype:       updated.Archetype,
		DerivedStatus:   StatusIdle,
		Profile:         updated.Profile,
		WorktreeLeaseID: updated.WorktreeLeaseID,
		SpawnedBy:       updated.SpawnedBy,
		OrcPromoted:     updated.OrcPromoted,
	}
	return ManageResult{
		Action:  "model",
		SwarmID: caller.swarmID,
		Member:  &status,
	}, nil
}

// HandlePostMessage appends a rate-limited board message, wakes sleeping recipients matched by
// @name / @prefix / @all / @#channel (or mentions_only=false waiters), and emits a bounded delta.
func (m *Module) HandlePostMessage(ctx context.Context, callerSessionID string, args PostMessageArgs) (PostMessageResult, error) {
	caller, err := m.authenticateCaller(callerSessionID)
	if err != nil {
		return PostMessageResult{}, err
	}
	text := strings.TrimSpace(args.Text)
	if text == "" {
		return PostMessageResult{}, fmt.Errorf("%w: text is required", ErrInvalidArgument)
	}

	msg, err := m.board.AppendMessage(caller.swarmID, agentproto.SwarmBoardMessage{
		Sender:          caller.member.Name,
		SenderSessionID: caller.session.ID,
		Text:            text,
	}, true)
	if err != nil {
		return PostMessageResult{}, err
	}

	// Determine recipients to wake outside board locks to avoid deadlocks with host.WakeSession.
	members, _ := m.board.Members(caller.swarmID)
	plan, _ := m.board.Plan(caller.swarmID)

	var toWake []MemberRecord
	for _, rec := range members {
		if rec.Killed || strings.EqualFold(rec.Name, caller.member.Name) {
			continue
		}
		matched := MatchesMention(msg.Mentions, rec.Name, rec.Channels, plan)
		if !matched {
			if sub, ok := m.getWaiter(caller.swarmID, rec.Name); ok && !sub.mentionsOnly && msg.Seq > sub.since {
				matched = true
			}
		}
		if matched {
			toWake = append(toWake, rec)
		}
	}

	var woken []string
	for _, rec := range toWake {
		sess, _, ok := m.host.FindSession(rec.SessionID)
		if !ok {
			continue
		}
		// Only wake sleeping/idle sessions immediately; running sessions are protected by P3 ParkGuard [31]
		// and P4 IdleObserver so duplicate overlapping turns are never dispatched.
		if sess.Status == "running" || sess.Status == "archived" {
			continue
		}
		m.clearWaiter(caller.swarmID, rec.Name)
		wakePrompt := fmt.Sprintf("[swarm #%d from @%s] %s", msg.Seq, msg.Sender, msg.Text)
		if err := m.host.WakeSession(ctx, rec.SessionID, wakePrompt, nil, nil); err == nil {
			woken = append(woken, rec.Name)
		}
	}

	if coordID := m.coordinatorSessionID(caller.swarmID); coordID != "" {
		m.emitDeltaToCoordinator(caller.swarmID, coordID, msg.Seq-1)
	}

	return PostMessageResult{
		Message: msg,
		Woken:   woken,
	}, nil
}

// HandleReadBoard reads messages from board.jsonl (by seqs, since cursor, or recent tail) and
// advances caller's LastReadSeq on sequential reads.
func (m *Module) HandleReadBoard(ctx context.Context, callerSessionID string, args ReadBoardArgs) (ReadBoardResult, error) {
	caller, err := m.authenticateCaller(callerSessionID)
	if err != nil {
		return ReadBoardResult{}, err
	}

	var (
		msgs    []agentproto.SwarmBoardMessage
		headSeq int64
		hasMore bool
	)

	if len(args.Seqs) > 0 {
		msgs, headSeq, err = m.board.ReadMessagesBySeqs(caller.swarmID, args.Seqs)
	} else if args.Since > 0 {
		msgs, headSeq, hasMore, err = m.board.ReadMessagesSince(caller.swarmID, args.Since, args.Limit)
	} else {
		msgs, headSeq, hasMore, err = m.board.ReadRecentMessages(caller.swarmID, args.Limit)
	}
	if err != nil {
		return ReadBoardResult{}, err
	}

	// Enforce 32 KiB wire cap on tool return payload too.
	msgs, hasMore = capMessageSliceBytes(msgs, hasMore, MaxBoardDeltaBytes-1024)

	lastRead := caller.session.Schedulers.Swarm.LastReadSeq
	if len(args.Seqs) == 0 && len(msgs) > 0 {
		if highest := msgs[len(msgs)-1].Seq; highest > lastRead {
			lastRead = highest
			_, _ = m.host.UpdateSession(caller.session.ID, func(s *agentproto.Session) {
				if s.Schedulers.Swarm != nil && lastRead > s.Schedulers.Swarm.LastReadSeq {
					s.Schedulers.Swarm.LastReadSeq = lastRead
				}
			})
		}
	}
	if msgs == nil {
		msgs = []agentproto.SwarmBoardMessage{}
	}
	return ReadBoardResult{
		SwarmID:     caller.swarmID,
		Messages:    msgs,
		HeadSeq:     headSeq,
		HasMore:     hasMore,
		LastReadSeq: lastRead,
	}, nil
}

// HandleWait checks whether matching messages already exist after args.Since (avoiding sleep-through);
// if none exist yet, it parks the caller and records its wait subscription.
func (m *Module) HandleWait(ctx context.Context, callerSessionID string, args WaitArgs) (WaitResult, error) {
	caller, err := m.authenticateCaller(callerSessionID)
	if err != nil {
		return WaitResult{}, err
	}
	mentionsOnly := true
	if args.MentionsOnly != nil {
		mentionsOnly = *args.MentionsOnly
	}
	since := args.Since
	if since < 0 {
		since = 0
	}

	var matched []agentproto.SwarmBoardMessage
	var headSeq int64
	if mentionsOnly {
		matched, headSeq, err = m.board.UnreadMentionsFor(caller.swarmID, caller.member, since)
	} else {
		var all []agentproto.SwarmBoardMessage
		all, headSeq, _, err = m.board.ReadMessagesSince(caller.swarmID, since, DefaultReadLimit)
		for _, msg := range all {
			if !strings.EqualFold(msg.Sender, caller.member.Name) {
				matched = append(matched, msg)
			}
		}
	}
	if err != nil {
		return WaitResult{}, err
	}

	lastRead := caller.session.Schedulers.Swarm.LastReadSeq
	if len(matched) > 0 {
		if highest := matched[len(matched)-1].Seq; highest > lastRead {
			lastRead = highest
			_, _ = m.host.UpdateSession(caller.session.ID, func(s *agentproto.Session) {
				if s.Schedulers.Swarm != nil && lastRead > s.Schedulers.Swarm.LastReadSeq {
					s.Schedulers.Swarm.LastReadSeq = lastRead
				}
			})
		}
		m.clearWaiter(caller.swarmID, caller.member.Name)
		return WaitResult{
			SwarmID:     caller.swarmID,
			Parked:      false,
			HeadSeq:     headSeq,
			LastReadSeq: lastRead,
			Messages:    matched,
		}, nil
	}

	// Safe to park: advance LastReadSeq at most up to min(since, headSeq) and register waiter subscription.
	ackSeq := since
	if ackSeq > headSeq {
		ackSeq = headSeq
	}
	if ackSeq > lastRead {
		lastRead = ackSeq
		_, _ = m.host.UpdateSession(caller.session.ID, func(s *agentproto.Session) {
			if s.Schedulers.Swarm != nil && lastRead > s.Schedulers.Swarm.LastReadSeq {
				s.Schedulers.Swarm.LastReadSeq = lastRead
			}
		})
	}
	m.setWaiter(caller.swarmID, caller.member.Name, waitSubscription{
		since:        since,
		mentionsOnly: mentionsOnly,
	})
	return WaitResult{
		SwarmID:     caller.swarmID,
		Parked:      true,
		HeadSeq:     headSeq,
		LastReadSeq: lastRead,
	}, nil
}

func capMessageSliceBytes(msgs []agentproto.SwarmBoardMessage, hasMore bool, limit int) ([]agentproto.SwarmBoardMessage, bool) {
	if limit <= 0 || len(msgs) == 0 {
		return msgs, hasMore
	}
	if sz, ok := marshaledSize(msgs); ok && sz <= limit {
		return msgs, hasMore
	}
	out := make([]agentproto.SwarmBoardMessage, 0, len(msgs))
	for i, msg := range msgs {
		cand := append(slices.Clone(out), msg)
		if sz, ok := marshaledSize(cand); ok && sz <= limit {
			out = cand
			continue
		}
		if len(out) == 0 {
			truncated := msg
			truncated.Text = truncateUTF8(msg.Text, max(limit/2, 64)) + "...[truncated]"
			out = append(out, truncated)
		}
		if i < len(msgs)-1 || len(out) < len(msgs) {
			hasMore = true
		}
		break
	}
	return out, hasMore
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}
