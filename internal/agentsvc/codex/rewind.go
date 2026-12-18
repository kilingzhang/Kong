//go:build !ios && !android

package codex

import (
	"context"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"strings"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentsvc"
)

// ForkSession forks a Codex native thread and creates a linked Kong child session.
func (d *Driver) ForkSession(
	ctx context.Context,
	sess agentproto.Session,
	proj agentproto.Project,
	opts agentproto.ForkSessionOptions,
) (agentproto.Session, agentproto.IndexSnapshot, error) {
	if d.svc == nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	if err := d.svc.CheckCreationPolicy(sess, proj); err != nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, err
	}
	nativeSel, _ := agentsvc.ForkSelectionProfiles(sess, opts.Model, opts.ReasoningEffort)
	effModel := nativeSel.Model
	effEffort := nativeSel.Effort
	effEffort = d.effectiveCodexEffort(effModel, effEffort)
	effRuntime := agentproto.NormalizeRuntimeMode(agentsvc.FirstNonEmptyTrimmed(opts.RuntimeMode, sess.RuntimeMode))
	sandboxMode, _, approval := protocolSandboxConfig(effRuntime)

	newThreadID := ""
	upstreamTitle := ""
	srcThreadID := sess.NativeThreadIDForEngine(agentproto.EngineCodex)
	if srcThreadID != "" {
		proc, _, _, err := d.ensureProcess(ctx)
		if err != nil {
			return agentproto.Session{}, agentproto.IndexSnapshot{}, err
		}
		rpcCtx, cancel := context.WithTimeout(ctx, defaultRPCTimeout)
		defer cancel()

		_ = d.ensureSessionLoadedProc(rpcCtx, proc, sess, proj)
		params := protocol.ThreadForkParams{
			ThreadID:       srcThreadID,
			Cwd:            protocol.Ptr(proj.RootPath),
			ApprovalPolicy: &approval,
			Sandbox:        &sandboxMode,
		}
		if effModel != "" {
			params.Model = protocol.Ptr(effModel)
		}
		shellEnv := d.svc.SessionToolEnvironment(sess.ID)
		if cfg := agentsvc.BuildCodexThreadConfigWithShellEnv(effEffort, "", "", shellEnv); len(cfg) > 0 {
			params.Config = cfg
		}
		if lastTurn := strings.TrimSpace(opts.LastTurnID); lastTurn != "" {
			params.LastTurnID = protocol.Ptr(lastTurn)
		}
		// Only the new thread ID, name, and model are used from the response.
		if opts.ExcludeTurns || d.ProtocolProfile().UsePaginatedHydration {
			params.ExcludeTurns = protocol.Ptr(true)
		}
		if instr, _ := d.svc.ComposeCodexDeveloperInstructions(sess, proj, agentsvc.TurnPlan{}, nativeSel); instr != "" {
			params.DeveloperInstructions = &instr
		}
		resp, err := proc.Client.Thread.Fork(rpcCtx, params)
		if err != nil {
			return agentproto.Session{}, agentproto.IndexSnapshot{}, err
		}
		newThreadID = resp.Thread.ID
		d.markThreadLoaded(newThreadID)
		if effModel == "" && resp.Model != "" {
			effModel = resp.Model
		}
		if effEffort == "" && resp.ReasoningEffort != nil {
			effEffort = string(*resp.ReasoningEffort)
		}
		if resp.Thread.Name != nil {
			upstreamTitle = strings.TrimSpace(*resp.Thread.Name)
		}
	}

	title := strings.TrimSpace(opts.Title)
	titleAuto := title == ""
	if titleAuto {
		base := agentsvc.FirstNonEmptyTrimmed(upstreamTitle, strings.TrimSpace(sess.Title))
		title = agentsvc.ForkPlaceholderTitle(base)
	}
	forked, snap, err := d.svc.CreateForkedSession(sess, newThreadID, title, opts.Model, opts.ReasoningEffort, effRuntime, titleAuto)
	if err != nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, err
	}
	if newThreadID != "" && title != "" && title != upstreamTitle && !titleAuto {
		if proc, _, ok := d.currentProc(); ok {
			nameCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			_, _ = proc.Client.Thread.SetName(nameCtx, protocol.ThreadSetNameParams{
				ThreadID: newThreadID,
				Name:     title,
			})
			cancel()
		}
	}
	return forked, snap, nil
}

// CompactSession triggers upstream Codex thread compaction.
func (d *Driver) CompactSession(ctx context.Context, sess agentproto.Session, proj agentproto.Project) error {
	if d.svc == nil {
		return d.compactStandalone(ctx, sess)
	}
	if err := d.svc.CheckCreationPolicy(sess, proj); err != nil {
		return err
	}
	proc, _, _, err := d.ensureProcess(ctx)
	if err != nil {
		return err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, defaultRPCTimeout)
	defer cancel()

	threadID, _, _, err := d.ensureThreadForSession(rpcCtx, proc, sess, proj, sess.UserSelection.Model, sess.UserSelection.Effort, sess.RuntimeMode)
	if err != nil {
		return err
	}
	if sess.ActiveNativeThreadID() == "" && threadID != "" {
		_, _, _ = d.svc.UpdateSessionAny(sess.ID, false, func(st *agentproto.Session) bool {
			st.BindProviderThread(agentproto.DriverCodex, agentsvc.FirstNonEmptyTrimmed(sess.UserSelection.ProviderInstanceID, "codex:default"), sess.UserSelection.ServerID, threadID, 0)
			return true
		})
	}
	d.svc.NoteCompactionRequested(sess.ID)
	if _, err := proc.Client.Thread.CompactStart(rpcCtx, protocol.ThreadCompactStartParams{
		ThreadID: threadID,
	}); err != nil {
		d.svc.ClearPreCompactionTokens(sess.ID)
		return fmt.Errorf("compact session: %w", err)
	}
	d.svc.EmitSessionEvent(agentproto.SessionEvent{
		Type:      "compacted",
		SessionID: sess.ID,
		ThreadID:  threadID,
		Status:    "running",
	})
	return nil
}

func (d *Driver) compactStandalone(ctx context.Context, sess agentproto.Session) error {
	threadID := strings.TrimSpace(sess.ActiveNativeThreadID())
	if threadID == "" {
		if reg := d.resolveSessionByIDOrThread(sess.ID, ""); reg != nil {
			threadID = strings.TrimSpace(reg.NativeThreadID())
		}
	}
	if threadID == "" {
		return errors.New("codex session has no native thread id")
	}
	proc, _, _, err := d.ensureProcess(ctx)
	if err != nil {
		return err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, defaultRPCTimeout)
	defer cancel()
	if err := d.ensureClientReady(rpcCtx, proc); err != nil {
		return err
	}
	_, err = proc.Client.Thread.CompactStart(rpcCtx, protocol.ThreadCompactStartParams{
		ThreadID: threadID,
	})
	return err
}

// RollbackSession rewinds the last numTurns turns using v2 thread/revert or legacy thread/rollback.
func (d *Driver) RollbackSession(
	ctx context.Context,
	sess agentproto.Session,
	proj agentproto.Project,
	numTurns uint32,
) (agentproto.HydrateResult, error) {
	if d.svc == nil {
		return agentproto.HydrateResult{}, agentsvc.ErrUnsupportedCapability
	}
	if numTurns == 0 {
		numTurns = 1
	}
	threadID := sess.ActiveNativeThreadID()
	if threadID == "" {
		return agentproto.HydrateResult{}, errors.New("session has no thread history to roll back")
	}
	proc, _, _, err := d.ensureProcess(ctx)
	if err != nil {
		return agentproto.HydrateResult{}, err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, defaultRPCTimeout)
	defer cancel()
	if err := d.ensureSessionLoadedProc(rpcCtx, proc, sess, proj); err != nil {
		return agentproto.HydrateResult{}, err
	}
	if err := d.stopRunningSubagentsBeforeRewind(rpcCtx, proc, sess, threadID); err != nil {
		return agentproto.HydrateResult{}, err
	}

	if !d.ProtocolProfile().UseThreadRevert {
		d.noteLocalThreadRevert(threadID)
		resp, rbErr := proc.Client.Thread.Rollback(rpcCtx, protocol.ThreadRollbackParams{
			ThreadID: threadID,
			NumTurns: numTurns,
		})
		if rbErr != nil {
			d.clearLocalThreadRevert(threadID)
			return agentproto.HydrateResult{}, rbErr
		}
		d.markThreadLoaded(resp.Thread.ID)
		return d.svc.FinishSessionRewind(ctx, sess, threadStatusToSessionStatus(resp.Thread.Status.Value))
	}

	if anchored := d.turnTrack.lookupRollbackAnchor(threadID, numTurns); anchored != "" {
		present, checkErr := codexThreadContainsTurn(rpcCtx, proc, threadID, anchored)
		if checkErr == nil && !present {
			// Prior revert attempt already landed on Codex; return idempotently (#44109).
			d.turnTrack.clearRollbackState(threadID, anchored)
			return d.svc.FinishSessionRewind(ctx, sess, "idle")
		}
		if checkErr == nil && present {
			d.noteLocalThreadRevert(threadID)
			revResp, revErr := proc.Client.Thread.Revert(rpcCtx, protocol.ThreadRevertParams{
				ThreadID:     threadID,
				BeforeTurnID: anchored,
			})
			if revErr != nil {
				d.clearLocalThreadRevert(threadID)
				return agentproto.HydrateResult{}, revErr
			}
			d.turnTrack.clearRollbackState(threadID, anchored)
			d.markThreadLoaded(revResp.Thread.ID)
			return d.svc.FinishSessionRewind(ctx, sess, threadStatusToSessionStatus(revResp.Thread.Status.Value))
		}
	}

	beforeTurnID, totalTurns, droppedIDs, ascIDs, lookupErr := resolveBeforeTurnIDForRollback(rpcCtx, proc, threadID, numTurns)
	if lookupErr != nil {
		return agentproto.HydrateResult{}, lookupErr
	}
	if len(ascIDs) > 0 {
		d.turnTrack.recordKnownTurns(threadID, ascIDs, false)
	}
	if totalTurns == 0 {
		return d.svc.HydrateSession(ctx, sess.ID)
	}
	if beforeTurnID == "" {
		return agentproto.HydrateResult{}, errors.New("unable to resolve turn id for thread/revert")
	}
	d.turnTrack.saveRollbackAnchor(threadID, numTurns, beforeTurnID)
	d.noteLocalThreadRevert(threadID)
	revResp, err := proc.Client.Thread.Revert(rpcCtx, protocol.ThreadRevertParams{
		ThreadID:     threadID,
		BeforeTurnID: beforeTurnID,
	})
	if err != nil {
		d.clearLocalThreadRevert(threadID)
		return agentproto.HydrateResult{}, err
	}
	d.turnTrack.clearRollbackState(threadID, beforeTurnID)
	d.markThreadLoaded(revResp.Thread.ID)
	if len(droppedIDs) > 0 {
		droppedMap := make(map[string]bool, len(droppedIDs))
		for _, id := range droppedIDs {
			if id != "" {
				droppedMap[id] = true
			}
		}
		d.svc.PrunePersistedSchedulerEvents(sess.ID, droppedMap, 0)
	}
	return d.svc.FinishSessionRewind(ctx, sess, threadStatusToSessionStatus(revResp.Thread.Status.Value))
}

// RevertSession reverts Codex thread history strictly before beforeTurnID.
func (d *Driver) RevertSession(
	ctx context.Context,
	sess agentproto.Session,
	proj agentproto.Project,
	beforeTurnID string,
) (agentproto.HydrateResult, error) {
	if d.svc == nil {
		return agentproto.HydrateResult{}, agentsvc.ErrUnsupportedCapability
	}
	cleanTurn := strings.TrimSpace(beforeTurnID)
	if cleanTurn == "" {
		return agentproto.HydrateResult{}, errors.New("before_turn_id is required")
	}
	threadID := sess.ActiveNativeThreadID()
	if threadID == "" {
		return agentproto.HydrateResult{}, errors.New("session has no thread history to revert")
	}
	proc, _, _, err := d.ensureProcess(ctx)
	if err != nil {
		return agentproto.HydrateResult{}, err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, defaultRPCTimeout)
	defer cancel()
	if err := d.ensureSessionLoadedProc(rpcCtx, proc, sess, proj); err != nil {
		return agentproto.HydrateResult{}, err
	}
	if err := d.stopRunningSubagentsBeforeRewind(rpcCtx, proc, sess, threadID); err != nil {
		return agentproto.HydrateResult{}, err
	}

	if !d.ProtocolProfile().UseThreadRevert {
		readResp, rErr := proc.Client.Thread.Read(rpcCtx, protocol.ThreadReadParams{
			ThreadID:     threadID,
			IncludeTurns: protocol.Ptr(true),
		})
		if rErr != nil {
			return agentproto.HydrateResult{}, rErr
		}
		foundIdx := -1
		for i, trn := range readResp.Thread.Turns {
			if trn.ID == cleanTurn {
				foundIdx = i
				break
			}
		}
		if foundIdx < 0 {
			return agentproto.HydrateResult{}, errors.New("turn not found in Codex thread history")
		}
		turnsNum := uint32(len(readResp.Thread.Turns) - foundIdx)
		droppedMap := make(map[string]bool, turnsNum)
		for _, trn := range readResp.Thread.Turns[foundIdx:] {
			if id := strings.TrimSpace(trn.ID); id != "" {
				droppedMap[id] = true
			}
		}
		d.noteLocalThreadRevert(threadID)
		rbResp, rbErr := proc.Client.Thread.Rollback(rpcCtx, protocol.ThreadRollbackParams{
			ThreadID: threadID,
			NumTurns: turnsNum,
		})
		if rbErr != nil {
			d.clearLocalThreadRevert(threadID)
			return agentproto.HydrateResult{}, rbErr
		}
		d.markThreadLoaded(rbResp.Thread.ID)
		d.svc.PrunePersistedSchedulerEvents(sess.ID, droppedMap, 0)
		return d.svc.FinishSessionRewind(ctx, sess, threadStatusToSessionStatus(rbResp.Thread.Status.Value))
	}

	d.noteLocalThreadRevert(threadID)
	resp, err := proc.Client.Thread.Revert(rpcCtx, protocol.ThreadRevertParams{
		ThreadID:     threadID,
		BeforeTurnID: cleanTurn,
	})
	if err != nil {
		d.clearLocalThreadRevert(threadID)
		return agentproto.HydrateResult{}, err
	}
	d.turnTrack.clearRollbackState(threadID, cleanTurn)
	d.markThreadLoaded(resp.Thread.ID)
	d.svc.PrunePersistedSchedulerEvents(sess.ID, map[string]bool{cleanTurn: true}, 0)
	return d.svc.FinishSessionRewind(ctx, sess, threadStatusToSessionStatus(resp.Thread.Status.Value))
}

// RewindNativeThread best-effort rewinds a native thread for multi-engine history rollback.
func (d *Driver) RewindNativeThread(
	ctx context.Context,
	sess agentproto.Session,
	proj agentproto.Project,
	beforeTurnID string,
	numTurns uint32,
) bool {
	if numTurns == 0 {
		return false
	}
	threadID := strings.TrimSpace(sess.NativeThreadIDForEngine(agentproto.EngineCodex))
	if threadID == "" {
		return false
	}
	proc, _, _, err := d.ensureProcess(ctx)
	if err != nil {
		return false
	}
	if err := d.ensureSessionLoadedProc(ctx, proc, sess, proj); err != nil {
		return false
	}
	if err := d.stopRunningSubagentsBeforeRewind(ctx, proc, sess, threadID); err != nil {
		return false
	}
	if d.ProtocolProfile().UseThreadRevert && strings.TrimSpace(beforeTurnID) != "" {
		d.noteLocalThreadRevert(threadID)
		resp, rErr := proc.Client.Thread.Revert(ctx, protocol.ThreadRevertParams{
			ThreadID:     threadID,
			BeforeTurnID: beforeTurnID,
		})
		if rErr != nil {
			d.clearLocalThreadRevert(threadID)
			return false
		}
		d.turnTrack.clearRollbackState(threadID, beforeTurnID)
		d.markThreadLoaded(resp.Thread.ID)
		return true
	}
	d.noteLocalThreadRevert(threadID)
	resp, rErr := proc.Client.Thread.Rollback(ctx, protocol.ThreadRollbackParams{
		ThreadID: threadID,
		NumTurns: numTurns,
	})
	if rErr != nil {
		d.clearLocalThreadRevert(threadID)
		return false
	}
	d.markThreadLoaded(resp.Thread.ID)
	return true
}

func (d *Driver) stopRunningSubagentsBeforeRewind(
	ctx context.Context,
	proc *appserver.Process,
	sess agentproto.Session,
	threadID string,
) error {
	if d.svc == nil {
		return nil
	}
	d.svc.InterruptSubagentDescendants(ctx, sess.ID)
	if proc == nil || proc.Client == nil {
		return nil
	}
	_ = proc.Client.Thread.CleanBackgroundTerminals(ctx, protocol.ThreadBackgroundTerminalsCleanParams{
		ThreadID: threadID,
	})
	childThreads := d.descendantChildThreads(threadID)
	deadline := time.Now().Add(10 * time.Second)
	for {
		activeChildren := d.svc.ActiveProviderSubagentDescendants(sess.ID)
		seenThreads := make(map[string]bool, len(activeChildren)+len(childThreads))
		for _, ch := range activeChildren {
			subTID := strings.TrimSpace(ch.NativeThreadIDForEngine(agentproto.EngineCodex))
			if subTID == "" || subTID == threadID {
				continue
			}
			seenThreads[subTID] = true
			activeTID := strings.TrimSpace(d.svc.ActiveTurnForSession(ch.ID))
			if activeTID != "" {
				intCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
				_, iErr := proc.Client.Turn.Interrupt(intCtx, protocol.TurnInterruptParams{
					ThreadID: subTID,
					TurnID:   activeTID,
				})
				cancel()
				if iErr != nil && !isInactiveTurnError(iErr) && time.Now().After(deadline) {
					return iErr
				}
			}
			_ = proc.Client.Thread.CleanBackgroundTerminals(ctx, protocol.ThreadBackgroundTerminalsCleanParams{
				ThreadID: subTID,
			})
		}
		for _, subTID := range childThreads {
			if subTID == "" || subTID == threadID || seenThreads[subTID] {
				continue
			}
			_ = proc.Client.Thread.CleanBackgroundTerminals(ctx, protocol.ThreadBackgroundTerminalsCleanParams{
				ThreadID: subTID,
			})
		}
		if len(activeChildren) == 0 {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("timed out stopping running subagents before rewind")
		}
		timer := time.NewTimer(100 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func codexThreadContainsTurn(ctx context.Context, proc *appserver.Process, threadID, targetTurnID string) (bool, error) {
	dirDesc := protocol.SortDirectionDesc
	viewSummary := protocol.TurnItemsViewSummary
	limit := uint32(100)
	var cursor *string
	for page := 0; page < 20; page++ {
		resp, err := proc.Client.Thread.TurnsList(ctx, protocol.ThreadTurnsListParams{
			ThreadID:      threadID,
			Cursor:        cursor,
			ItemsView:     &viewSummary,
			Limit:         &limit,
			SortDirection: &dirDesc,
		})
		if err != nil {
			return false, err
		}
		for _, trn := range resp.Data {
			if trn.ID == targetTurnID {
				return true, nil
			}
		}
		if resp.NextCursor == nil || strings.TrimSpace(*resp.NextCursor) == "" {
			return false, nil
		}
		cursor = resp.NextCursor
	}
	return false, nil
}

// RevertOwnedThreadToStart rewinds only the turns recorded as created in Kong (#44207).
func (d *Driver) RevertOwnedThreadToStart(ctx context.Context, sess agentproto.Session, proj agentproto.Project) (agentproto.HydrateResult, error) {
	if d.svc == nil {
		return agentproto.HydrateResult{}, agentsvc.ErrUnsupportedCapability
	}
	threadID := sess.ActiveNativeThreadID()
	if threadID == "" {
		return agentproto.HydrateResult{}, errors.New("session has no thread history to revert")
	}
	known := d.turnTrack.knownTurnsForThread(threadID)
	if len(known) == 0 {
		return agentproto.HydrateResult{}, errors.New("cannot roll back unrecorded pre-existing Codex turns without a turn boundary")
	}
	proc, _, _, err := d.ensureProcess(ctx)
	if err != nil {
		return agentproto.HydrateResult{}, err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, defaultRPCTimeout)
	defer cancel()
	if err := d.ensureSessionLoadedProc(rpcCtx, proc, sess, proj); err != nil {
		return agentproto.HydrateResult{}, err
	}
	if err := d.stopRunningSubagentsBeforeRewind(rpcCtx, proc, sess, threadID); err != nil {
		return agentproto.HydrateResult{}, err
	}
	remaining := make(map[string]bool, len(known))
	for _, id := range known {
		if id != "" {
			remaining[id] = true
		}
	}
	dirDesc := protocol.SortDirectionDesc
	viewSummary := protocol.TurnItemsViewSummary
	limit := uint32(100)
	var beforeTurnID string
	var cursor *string
	for page := 0; page < 20 && len(remaining) > 0; page++ {
		resp, lErr := proc.Client.Thread.TurnsList(rpcCtx, protocol.ThreadTurnsListParams{
			ThreadID:      threadID,
			Cursor:        cursor,
			ItemsView:     &viewSummary,
			Limit:         &limit,
			SortDirection: &dirDesc,
		})
		if lErr != nil {
			return agentproto.HydrateResult{}, lErr
		}
		for _, trn := range resp.Data {
			if remaining[trn.ID] {
				delete(remaining, trn.ID)
				beforeTurnID = trn.ID
			}
		}
		if resp.NextCursor == nil || strings.TrimSpace(*resp.NextCursor) == "" {
			break
		}
		cursor = resp.NextCursor
	}
	if beforeTurnID == "" {
		return d.svc.HydrateSession(ctx, sess.ID)
	}
	d.noteLocalThreadRevert(threadID)
	revResp, revErr := proc.Client.Thread.Revert(rpcCtx, protocol.ThreadRevertParams{
		ThreadID:     threadID,
		BeforeTurnID: beforeTurnID,
	})
	if revErr != nil {
		d.clearLocalThreadRevert(threadID)
		return agentproto.HydrateResult{}, revErr
	}
	d.turnTrack.clearRollbackState(threadID, beforeTurnID)
	d.markThreadLoaded(revResp.Thread.ID)
	return d.svc.FinishSessionRewind(ctx, sess, threadStatusToSessionStatus(revResp.Thread.Status.Value))
}

func resolveBeforeTurnIDForRollback(ctx context.Context, proc *appserver.Process, threadID string, numTurns uint32) (string, int, []string, []string, error) {
	if numTurns == 0 {
		numTurns = 1
	}
	dirDesc := protocol.SortDirectionDesc
	viewSummary := protocol.TurnItemsViewSummary
	limit := max(uint32(50), numTurns+5)

	var descTurns []protocol.Turn
	var cursor *string
	for page := 0; page < 20; page++ {
		resp, err := proc.Client.Thread.TurnsList(ctx, protocol.ThreadTurnsListParams{
			ThreadID:      threadID,
			Cursor:        cursor,
			ItemsView:     &viewSummary,
			Limit:         &limit,
			SortDirection: &dirDesc,
		})
		if err != nil {
			if page == 0 {
				if agentsvc.IsNoRolloutError(err) {
					return "", 0, nil, nil, nil
				}
				if metaResp, mErr := proc.Client.Thread.Read(ctx, protocol.ThreadReadParams{
					ThreadID: threadID,
				}); mErr == nil && (metaResp.Thread.Ephemeral || metaResp.Thread.HistoryMode == protocol.ThreadHistoryModeLegacy) {
					fullResp, rErr := proc.Client.Thread.Read(ctx, protocol.ThreadReadParams{
						ThreadID:     threadID,
						IncludeTurns: protocol.Ptr(true),
					})
					if rErr != nil {
						if agentsvc.IsNoRolloutError(rErr) {
							return "", 0, nil, nil, nil
						}
						return "", -1, nil, nil, rErr
					}
					n := len(fullResp.Thread.Turns)
					if n == 0 {
						return "", 0, nil, nil, nil
					}
					ascIDs := make([]string, 0, n)
					for _, trn := range fullResp.Thread.Turns {
						if id := strings.TrimSpace(trn.ID); id != "" {
							ascIDs = append(ascIDs, id)
						}
					}
					idx := max(0, n-int(numTurns))
					droppedIDs := make([]string, 0, n-idx)
					for _, trn := range fullResp.Thread.Turns[idx:] {
						if id := strings.TrimSpace(trn.ID); id != "" {
							droppedIDs = append(droppedIDs, id)
						}
					}
					return strings.TrimSpace(fullResp.Thread.Turns[idx].ID), n, droppedIDs, ascIDs, nil
				}
				return "", -1, nil, nil, err
			}
			break
		}
		descTurns = append(descTurns, resp.Data...)
		if uint32(len(descTurns)) >= numTurns || resp.NextCursor == nil || strings.TrimSpace(*resp.NextCursor) == "" {
			break
		}
		cursor = resp.NextCursor
	}
	if len(descTurns) == 0 {
		return "", 0, nil, nil, nil
	}
	ascIDs := make([]string, 0, len(descTurns))
	for i := len(descTurns) - 1; i >= 0; i-- {
		if id := strings.TrimSpace(descTurns[i].ID); id != "" {
			ascIDs = append(ascIDs, id)
		}
	}
	idx := min(int(numTurns)-1, len(descTurns)-1)
	droppedIDs := make([]string, 0, idx+1)
	for _, trn := range descTurns[:idx+1] {
		if id := strings.TrimSpace(trn.ID); id != "" {
			droppedIDs = append(droppedIDs, id)
		}
	}
	return strings.TrimSpace(descTurns[idx].ID), len(descTurns), droppedIDs, ascIDs, nil
}
