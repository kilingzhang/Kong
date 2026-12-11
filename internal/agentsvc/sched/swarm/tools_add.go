//go:build !ios && !android

package swarm

import (
	"context"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"strings"
	"time"

	"kong/internal/agentsvc"
)

var swarmInitialWakeRetryDelay = 200 * time.Millisecond

type swarmAddTarget struct {
	name  string
	brief string
}

type swarmWorkerLaunchSpec struct {
	role            string
	archetype       string
	effectiveMode   string
	forkFromID      string
	channels        []string
	resolvedProfile agentproto.ExecutionProfile
	initialOrc      *agentproto.OrchestratorState
	verifierHandoff *agentproto.HandoffBundle
	needsWorktree   bool
}

func (m *Module) handleAdd(ctx context.Context, caller callerIdentity, args ManageArgs) (ManageResult, error) {
	baseName, err := NormalizeMemberName(args.Name)
	if err != nil {
		return ManageResult{}, fmt.Errorf("%w: valid member name is required", ErrInvalidArgument)
	}
	if baseName == agentproto.SessionRoleCoordinator {
		return ManageResult{}, fmt.Errorf("%w: reserved member name %q", ErrInvalidArgument, baseName)
	}
	archetype, err := NormalizeArchetype(args.Archetype)
	if err != nil {
		return ManageResult{}, fmt.Errorf("%w: %v", ErrInvalidArgument, err)
	}

	plan, _ := m.board.Plan(caller.swarmID)
	swarmMode := ModeAdaptive
	if plan != nil && plan.Mode != "" {
		swarmMode = NormalizeMode(plan.Mode)
	} else if caller.session.Schedulers.Swarm != nil && caller.session.Schedulers.Swarm.Mode != "" {
		swarmMode = NormalizeMode(caller.session.Schedulers.Swarm.Mode)
	}

	effectiveMode := swarmMode
	if rawMode := strings.ToLower(strings.TrimSpace(args.Mode)); rawMode == ModeStrict {
		effectiveMode = ModeStrict
	} else if rawMode == ModeAdaptive && swarmMode != ModeStrict {
		effectiveMode = ModeAdaptive
	}

	targets := buildSwarmAddTargets(baseName, args)
	// Pre-validate that none of the target names collide with an active non-killed member.
	for _, tgt := range targets {
		if existing, found, _ := m.board.FindMember(caller.swarmID, tgt.name); found && !existing.Killed {
			return ManageResult{}, fmt.Errorf("%w: %s", ErrMemberExists, tgt.name)
		}
	}

	// Resolve fork source session ID if requested.
	forkFromID := ""
	if forkName := strings.TrimSpace(args.Fork); forkName != "" {
		if rec, found, err := m.board.FindMember(caller.swarmID, forkName); err == nil && found {
			forkFromID = rec.SessionID
		} else {
			return ManageResult{}, fmt.Errorf("%w: fork source %q not found", ErrMemberNotFound, forkName)
		}
	}

	// Resolve Coordinator session for Strict-mode single-profile inheritance.
	coordSess := caller.session
	if !caller.isCoordinator {
		if coordID := m.coordinatorSessionID(caller.swarmID); coordID != "" {
			if cs, _, ok := m.host.FindSession(coordID); ok {
				coordSess = cs
			}
		}
	}

	var added []agentproto.SwarmMemberStatus
	var seqs []int64
	channels := NormalizeChannels(args.Channels)

	for _, tgt := range targets {
		spec, err := m.resolveSwarmWorkerSpec(caller, args, archetype, effectiveMode, coordSess, tgt.brief)
		if err != nil {
			return ManageResult{}, err
		}
		spec.forkFromID = forkFromID
		spec.channels = channels
		status, seq, err := m.spawnAndWakeSwarmMember(ctx, caller, tgt, spec)
		if err != nil {
			return ManageResult{}, err
		}
		seqs = append(seqs, seq)
		added = append(added, status)
	}

	if coordID := m.coordinatorSessionID(caller.swarmID); coordID != "" {
		afterSeq := int64(0)
		if len(seqs) > 0 {
			afterSeq = seqs[0] - 1
		}
		m.emitDeltaToCoordinator(caller.swarmID, coordID, afterSeq)
	}

	return ManageResult{
		Action:  "add",
		SwarmID: caller.swarmID,
		Mode:    effectiveMode,
		Added:   added,
		Seqs:    seqs,
	}, nil
}

func buildSwarmAddTargets(baseName string, args ManageArgs) []swarmAddTarget {
	// Build list of (memberName, briefText) pairs to spawn (single, n homogeneous copies, or sharded tasks).
	var targets []swarmAddTarget
	switch {
	case len(args.Tasks) > 0:
		for i, task := range args.Tasks {
			name := fmt.Sprintf("%s-%d", baseName, i+1)
			brief := strings.TrimSpace(args.Brief)
			if strings.TrimSpace(task) != "" {
				if brief != "" {
					brief = brief + "\n\nAssigned slice: " + strings.TrimSpace(task)
				} else {
					brief = strings.TrimSpace(task)
				}
			}
			targets = append(targets, swarmAddTarget{name: name, brief: brief})
		}
	case args.N > 1:
		for i := 0; i < args.N; i++ {
			targets = append(targets, swarmAddTarget{
				name:  fmt.Sprintf("%s-%d", baseName, i+1),
				brief: strings.TrimSpace(args.Brief),
			})
		}
	default:
		targets = append(targets, swarmAddTarget{
			name:  baseName,
			brief: strings.TrimSpace(args.Brief),
		})
	}
	return targets
}

func (m *Module) resolveSwarmWorkerSpec(caller callerIdentity, args ManageArgs, archetype, effectiveMode string, coordSess agentproto.Session, targetBrief string) (swarmWorkerLaunchSpec, error) {
	spec := swarmWorkerLaunchSpec{
		role:          agentproto.SessionRoleWorker,
		archetype:     archetype,
		effectiveMode: effectiveMode,
	}
	if archetype == ArchetypeVerify {
		spec.role = agentproto.SessionRoleVerifier
	}

	if effectiveMode == ModeStrict {
		// Strict mode: all workers inherit Coordinator's single profile without embedded Orchestrator or hot promotion.
		prof, err := m.host.ResolveProfile(agentproto.ProfileSlotInherit, coordSess, nil)
		if err != nil {
			prof = coordSess.EffectiveUserSelection()
		}
		spec.resolvedProfile = prof
		spec.needsWorktree = archetype == ArchetypeScopedEdit || archetype == ArchetypeComplexModule
	} else {
		switch archetype {
		case ArchetypeResearch:
			slot := firstNonEmpty(args.Profile, agentproto.ProfileSlotResearcher)
			prof, err := m.host.ResolveProfile(slot, caller.session, nil)
			if err != nil {
				return swarmWorkerLaunchSpec{}, err
			}
			spec.resolvedProfile = prof

		case ArchetypeScopedEdit:
			slot := firstNonEmpty(args.Profile, agentproto.ProfileSlotExecutor)
			prof, err := m.host.ResolveProfile(slot, caller.session, nil)
			if err != nil {
				return swarmWorkerLaunchSpec{}, err
			}
			spec.resolvedProfile = prof
			spec.needsWorktree = true

		case ArchetypeComplexModule:
			slot := firstNonEmpty(args.Profile, agentproto.ProfileSlotPlanner)
			prof, err := m.host.ResolveProfile(slot, caller.session, nil)
			if err != nil {
				return swarmWorkerLaunchSpec{}, err
			}
			spec.resolvedProfile = prof
			spec.needsWorktree = true
			spec.initialOrc = &agentproto.OrchestratorState{
				Enabled:      true,
				Phase:        "plan",
				PlannerSlot:  agentproto.ProfileSlotPlanner,
				ExecutorSlot: agentproto.ProfileSlotExecutor,
			}

		case ArchetypeVerify:
			authorProf, authorSessID := m.resolveAuthorForVerifier(caller, args.Author)
			slot := firstNonEmpty(args.Profile, agentproto.ProfileSlotVerifier)
			prof, err := m.host.ResolveProfile(slot, caller.session, authorProf)
			if err != nil {
				return swarmWorkerLaunchSpec{}, err
			}
			spec.resolvedProfile = prof
			if authorSessID != "" {
				diff, cmds, files := m.host.SessionDiffAndCommands(authorSessID)
				if diff != "" || len(cmds) > 0 || len(files) > 0 {
					hb := agentsvc.BuildHandoffBundle("to_verifier", targetBrief, diff, cmds, files, nil)
					spec.verifierHandoff = &hb
				}
			}
		}
	}

	// Allow explicit workspace override when specified.
	switch strings.ToLower(strings.TrimSpace(args.Workspace)) {
	case "inherit":
		spec.needsWorktree = false
	case "share", "branch":
		spec.needsWorktree = true
	}
	if sid := strings.TrimSpace(args.ServerID); sid != "" {
		spec.resolvedProfile.ServerID = sid
		spec.resolvedProfile.WorkspaceAttachMode = firstNonEmpty(strings.TrimSpace(args.WorkspaceAttach), kongproto.WorkspaceAttachModeAttach)
	}
	return spec, nil
}

func (m *Module) spawnAndWakeSwarmMember(ctx context.Context, caller callerIdentity, tgt swarmAddTarget, spec swarmWorkerLaunchSpec) (agentproto.SwarmMemberStatus, int64, error) {
	var leaseID string
	wtMgr := m.host.Worktrees()
	if spec.needsWorktree && wtMgr != nil {
		lease, err := wtMgr.Acquire(ctx, agentsvc.WorktreeAcquireOptions{
			ProjectID:   caller.session.ProjectID,
			ProjectRoot: caller.project.RootPath,
			MemberName:  tgt.name,
			Branch:      fmt.Sprintf("swarm/%s/%s", caller.swarmID, tgt.name),
		})
		if err != nil {
			return agentproto.SwarmMemberStatus{}, 0, fmt.Errorf("acquire worktree for %s: %w", tgt.name, err)
		}
		leaseID = lease.ID
	}

	spawnOpts := agentsvc.SpawnChildSessionOptions{
		ParentSessionID:   caller.session.ID,
		ForkFromSessionID: spec.forkFromID,
		Title:             fmt.Sprintf("Swarm @%s", tgt.name),
		SwarmID:           caller.swarmID,
		MemberName:        tgt.name,
		Role:              spec.role,
		Archetype:         spec.archetype,
		Mode:              spec.effectiveMode,
		Profile:           spec.resolvedProfile,
		WorktreeLeaseID:   leaseID,
		InitialSchedulers: agentproto.SessionSchedulers{
			Orchestrator: spec.initialOrc,
			Swarm: &agentproto.SwarmBinding{
				SwarmID:    caller.swarmID,
				MemberName: tgt.name,
				Archetype:  spec.archetype,
				Mode:       spec.effectiveMode,
			},
		},
	}
	childSess, err := m.host.SpawnChildSession(ctx, spawnOpts)
	if err != nil {
		if leaseID != "" && wtMgr != nil {
			_ = wtMgr.Release(ctx, leaseID, true)
		}
		return agentproto.SwarmMemberStatus{}, 0, fmt.Errorf("spawn worker %s: %w", tgt.name, err)
	}

	nowMs := m.nowFn().UnixMilli()
	rec := MemberRecord{
		Name:            tgt.name,
		SessionID:       childSess.ID,
		Role:            spec.role,
		Archetype:       spec.archetype,
		Mode:            spec.effectiveMode,
		Profile:         spec.resolvedProfile,
		WorktreeLeaseID: leaseID,
		SpawnedBy:       caller.member.Name,
		Channels:        spec.channels,
		CreatedAtMs:     nowMs,
		UpdatedAtMs:     nowMs,
	}
	if err := m.board.UpsertMember(caller.swarmID, rec); err != nil {
		_ = m.host.CloseChildSession(ctx, childSess.ID, true)
		if leaseID != "" && wtMgr != nil {
			_ = wtMgr.Release(ctx, leaseID, true)
		}
		return agentproto.SwarmMemberStatus{}, 0, err
	}

	briefText := fmt.Sprintf("@%s %s", tgt.name, tgt.brief)
	if tgt.brief == "" {
		briefText = fmt.Sprintf("@%s joined as %s (%s)", tgt.name, spec.archetype, spec.effectiveMode)
	}
	msg, err := m.board.AppendMessage(caller.swarmID, agentproto.SwarmBoardMessage{
		Sender:          caller.member.Name,
		SenderSessionID: caller.session.ID,
		Kind:            MessageKindBrief,
		Text:            briefText,
	}, false)
	if err != nil {
		_, _ = m.board.UpdateMember(caller.swarmID, rec.Name, func(mr *MemberRecord) error {
			mr.Killed = true
			mr.WorktreeLeaseID = ""
			return nil
		})
		_ = m.host.CloseChildSession(ctx, childSess.ID, true)
		if leaseID != "" && wtMgr != nil {
			_ = wtMgr.Release(ctx, leaseID, true)
		}
		return agentproto.SwarmMemberStatus{}, 0, err
	}

	if gw := m.host.Gateway(); gw != nil {
		gw.NotifyToolsChanged(childSess.ID)
	}

	// Wake newly spawned child outside any board lock.
	profCopy := spec.resolvedProfile.Clone()
	wakeErr := m.host.WakeSession(ctx, childSess.ID, briefText, &profCopy, spec.verifierHandoff)
	if wakeErr != nil && (ctx == nil || ctx.Err() == nil) {
		timer := time.NewTimer(swarmInitialWakeRetryDelay)
		var doneCh <-chan struct{}
		if ctx != nil {
			doneCh = ctx.Done()
		}
		select {
		case <-doneCh:
			timer.Stop()
		case <-timer.C:
			wakeErr = m.host.WakeSession(ctx, childSess.ID, briefText, &profCopy, spec.verifierHandoff)
		}
	}
	if wakeErr != nil {
		m.host.EmitSchedulerEvent(caller.session.ID, agentproto.SchedulerEventMeta{
			Module:      ModuleID,
			EventKind:   "wake_failed",
			Title:       fmt.Sprintf("Initial wake failed for @%s", rec.Name),
			Detail:      wakeErr.Error(),
			TargetSeq:   msg.Seq,
			CreatedAtMs: m.nowFn().UnixMilli(),
		})
	}

	return agentproto.SwarmMemberStatus{
		Name:            rec.Name,
		SessionID:       rec.SessionID,
		Role:            rec.Role,
		Archetype:       rec.Archetype,
		DerivedStatus:   StatusIdle,
		Profile:         spec.resolvedProfile,
		WorktreeLeaseID: leaseID,
		SpawnedBy:       rec.SpawnedBy,
	}, msg.Seq, nil
}
