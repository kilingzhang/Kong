//go:build !ios && !android

// Active spec: docs/specs/scheduling-and-sessions.md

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
	effModel := strings.TrimSpace(opts.Model)
	if effModel == "" {
		effModel = sess.UserSelection.Model
	}
	effEffort := strings.TrimSpace(opts.ReasoningEffort)
	if effEffort == "" {
		effEffort = sess.UserSelection.Effort
	}
	effRuntime := agentproto.NormalizeRuntimeMode(firstNonEmpty(opts.RuntimeMode, sess.RuntimeMode))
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
		if shellEnv := d.svc.SessionToolEnvironment(sess.ID); len(shellEnv) > 0 {
			if cfg := agentsvc.BuildCodexThreadConfigWithShellEnv("", "", "", shellEnv); len(cfg) > 0 {
				params.Config = cfg
			}
		}
		if lastTurn := strings.TrimSpace(opts.LastTurnID); lastTurn != "" {
			params.LastTurnID = protocol.Ptr(lastTurn)
		}
		if opts.ExcludeTurns {
			params.ExcludeTurns = protocol.Ptr(true)
		}
		if instr, _ := d.svc.ComposeCodexDeveloperInstructions(sess, proj, agentsvc.TurnPlan{}, sess.UserSelection); instr != "" {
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
		base := firstNonEmpty(upstreamTitle, strings.TrimSpace(sess.Title))
		title = agentsvc.ForkPlaceholderTitle(base)
	}
	forked, snap, err := d.svc.CreateForkedSession(sess, newThreadID, title, effModel, effEffort, effRuntime, titleAuto)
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
			st.BindProviderThread(agentproto.DriverCodex, firstNonEmpty(sess.UserSelection.ProviderInstanceID, "codex:default"), sess.UserSelection.ServerID, threadID, 0)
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

	beforeTurnID, totalTurns, droppedIDs, lookupErr := resolveBeforeTurnIDForRollback(rpcCtx, proc, threadID, numTurns)
	if lookupErr != nil {
		return agentproto.HydrateResult{}, lookupErr
	}
	if totalTurns == 0 {
		return d.svc.HydrateSession(ctx, sess.ID)
	}
	if beforeTurnID == "" {
		return agentproto.HydrateResult{}, errors.New("unable to resolve turn id for thread/revert")
	}
	d.noteLocalThreadRevert(threadID)
	revResp, err := proc.Client.Thread.Revert(rpcCtx, protocol.ThreadRevertParams{
		ThreadID:     threadID,
		BeforeTurnID: beforeTurnID,
	})
	if err != nil {
		d.clearLocalThreadRevert(threadID)
		return agentproto.HydrateResult{}, err
	}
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

func resolveBeforeTurnIDForRollback(ctx context.Context, proc *appserver.Process, threadID string, numTurns uint32) (string, int, []string, error) {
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
					return "", 0, nil, nil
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
							return "", 0, nil, nil
						}
						return "", -1, nil, rErr
					}
					n := len(fullResp.Thread.Turns)
					if n == 0 {
						return "", 0, nil, nil
					}
					idx := max(0, n-int(numTurns))
					droppedIDs := make([]string, 0, n-idx)
					for _, trn := range fullResp.Thread.Turns[idx:] {
						if id := strings.TrimSpace(trn.ID); id != "" {
							droppedIDs = append(droppedIDs, id)
						}
					}
					return strings.TrimSpace(fullResp.Thread.Turns[idx].ID), n, droppedIDs, nil
				}
				return "", -1, nil, err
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
		return "", 0, nil, nil
	}
	idx := min(int(numTurns)-1, len(descTurns)-1)
	droppedIDs := make([]string, 0, idx+1)
	for _, trn := range descTurns[:idx+1] {
		if id := strings.TrimSpace(trn.ID); id != "" {
			droppedIDs = append(droppedIDs, id)
		}
	}
	return strings.TrimSpace(descTurns[idx].ID), len(descTurns), droppedIDs, nil
}
