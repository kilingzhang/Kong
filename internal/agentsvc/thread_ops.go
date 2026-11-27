//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"fmt"
	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
	"os"
	"strings"
	"time"
)

func (s *Service) ensureSessionLoadedProc(ctx context.Context, proc *appserver.Process, sess Session, proj Project) error {
	threadID := sess.ActiveNativeThreadID()
	if threadID == "" {
		return errors.New("session has no underlying codex thread")
	}
	if s.isThreadLoaded(threadID) {
		return nil
	}
	effRuntime := NormalizeRuntimeMode(sess.RuntimeMode)
	sandbox, _, approval := protocolSandboxConfig(effRuntime)
	var devInstr *string
	if sess.IsCreation() {
		instr := BuildCreationDeveloperInstructions(s.stateDir, proj.RootPath, os.Getenv("KONG_CREATION_HELPERS_DIR"))
		devInstr = &instr
	}
	resumeParams := protocol.ThreadResumeParams{
		ThreadID:              threadID,
		Cwd:                   protocol.Ptr(proj.RootPath),
		DeveloperInstructions: devInstr,
		ApprovalPolicy:        &approval,
		Sandbox:               &sandbox,
	}
	if s.ProtocolProfile().UsePaginatedHydration {
		resumeParams.ExcludeTurns = protocol.Ptr(true)
	}
	if sess.UserSelection.Model != "" {
		resumeParams.Model = protocol.Ptr(sess.UserSelection.Model)
	}
	if cfg := codexResumeEffortConfig(sess.UserSelection.Effort); len(cfg) > 0 {
		resumeParams.Config = cfg
	}
	resp, err := proc.Client.Thread.Resume(ctx, resumeParams)
	if err != nil {
		return err
	}
	s.markThreadLoaded(resp.Thread.ID)
	return nil
}

// ForkSession forks an existing session's Codex thread into a new session linked via Lineage.ForkedFromID.
func forkPlaceholderTitle(base string) string {
	base = strings.TrimSpace(base)
	switch {
	case base == "":
		return "Fork"
	case strings.HasSuffix(base, " (Fork)"):
		return base
	default:
		return deriveSessionTitle(base + " (Fork)")
	}
}

func (s *Service) ForkSession(ctx context.Context, opts ForkSessionOptions) (Session, IndexSnapshot, error) {
	sess, proj, ok := s.store.FindSessionAny(strings.TrimSpace(opts.SessionID))
	if !ok {
		return Session{}, IndexSnapshot{}, ErrSessionNotFound
	}
	if _, err := os.Stat(proj.RootPath); err != nil {
		return Session{}, IndexSnapshot{}, fmt.Errorf("project directory unavailable: %w", err)
	}
	if drv, ok := s.DriverForProfile(sess.UserSelection); ok && drv != nil {
		if fd, ok := drv.(SessionForkDriver); ok {
			forked, snap, err := fd.ForkSession(ctx, sess, proj, opts)
			if err == nil || !errors.Is(err, ErrUnsupportedCapability) {
				return forked, snap, err
			}
		}
	}
	if ns, ok := s.localHistoryNamespaceForSession(sess); ok {
		switch ns {
		case localHistoryNamespaceAntigravity:
			return s.forkAntigravitySession(ctx, sess, proj, opts)
		case localHistoryNamespaceClaude:
			return s.forkClaudeSession(ctx, sess, proj, opts)
		default:
			return s.forkACPSession(ctx, sess, proj, opts)
		}
	}
	return s.forkCodexSession(ctx, sess, proj, opts)
}

// ForkCodexDriverSession forks a Codex session via the unified SessionForkDriver contract.
func (s *Service) ForkCodexDriverSession(ctx context.Context, sess Session, proj Project, opts ForkSessionOptions) (Session, IndexSnapshot, error) {
	return s.forkCodexSession(ctx, sess, proj, opts)
}

func (s *Service) forkCodexSession(ctx context.Context, sess Session, proj Project, opts ForkSessionOptions) (Session, IndexSnapshot, error) {

	effModel := strings.TrimSpace(opts.Model)
	if effModel == "" {
		effModel = sess.UserSelection.Model
	}
	effEffort := strings.TrimSpace(opts.ReasoningEffort)
	if effEffort == "" {
		effEffort = sess.UserSelection.Effort
	}
	effRuntime := NormalizeRuntimeMode(firstNonEmptyString(opts.RuntimeMode, sess.RuntimeMode))
	sandboxMode, _, approval := protocolSandboxConfig(effRuntime)

	newThreadID := ""
	upstreamTitle := ""
	srcThreadID := sess.NativeThreadIDForEngine(EngineCodex)
	if srcThreadID != "" {
		proc, _, err := s.ensureProcess(ctx)
		if err != nil {
			return Session{}, IndexSnapshot{}, err
		}
		rpcCtx, cancel := context.WithTimeout(ctx, turnRPCWaitTimeout)
		defer cancel()

		_ = s.ensureSessionLoadedProc(rpcCtx, proc, sess, proj)
		params := protocol.ThreadForkParams{
			ThreadID:       srcThreadID,
			Cwd:            protocol.Ptr(proj.RootPath),
			ApprovalPolicy: &approval,
			Sandbox:        &sandboxMode,
		}
		if effModel != "" {
			params.Model = protocol.Ptr(effModel)
		}
		// The new Kong session is allocated after the native fork returns.
		// Its first turn attaches its own marker, never the source marker.
		if shellEnv := s.sessionToolEnvironment(sess.ID); len(shellEnv) > 0 {
			if cfg := buildCodexThreadConfigWithShellEnv("", "", "", shellEnv); len(cfg) > 0 {
				params.Config = cfg
			}
		}
		if lastTurn := strings.TrimSpace(opts.LastTurnID); lastTurn != "" {
			params.LastTurnID = protocol.Ptr(lastTurn)
		}
		if opts.ExcludeTurns {
			params.ExcludeTurns = protocol.Ptr(true)
		}
		if sess.IsCreation() {
			instr := BuildCreationDeveloperInstructions(s.stateDir, proj.RootPath, os.Getenv("KONG_CREATION_HELPERS_DIR"))
			params.DeveloperInstructions = &instr
		}
		resp, err := proc.Client.Thread.Fork(rpcCtx, params)
		if err != nil {
			return Session{}, IndexSnapshot{}, err
		}
		newThreadID = resp.Thread.ID
		s.markThreadLoaded(newThreadID)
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
		base := strings.TrimSpace(upstreamTitle)
		if base == "" {
			base = strings.TrimSpace(sess.Title)
		}
		title = forkPlaceholderTitle(base)
	}

	forked, snap, err := s.store.CreateForkedSession(sess, newThreadID, title, effModel, effEffort, effRuntime, titleAuto)
	if err != nil {
		return Session{}, IndexSnapshot{}, err
	}
	// A placeholder fork title stays local until it is generated; naming the
	// upstream thread here would mark it as a real title and block generation.
	if newThreadID != "" && title != "" && title != upstreamTitle && !titleAuto {
		if proc, _, ok := s.currentProc(); ok {
			nameCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			_, _ = proc.Client.Thread.SetName(nameCtx, protocol.ThreadSetNameParams{
				ThreadID: newThreadID,
				Name:     title,
			})
			cancel()
		}
	}
	s.notifyIndexChanged(snap)
	return forked, s.withPendingCounts(snap), nil
}

func (s *Service) resolveBeforeTurnIDForRollback(ctx context.Context, proc *appserver.Process, threadID string, numTurns uint32) (string, int, error) {
	if numTurns == 0 {
		numTurns = 1
	}
	dirDesc := protocol.SortDirectionDesc
	viewSummary := protocol.TurnItemsViewSummary
	limit := uint32(50)
	if needed := numTurns + 5; needed > limit {
		limit = needed
	}

	var descTurns []protocol.Turn
	var cursor *string
	for page := 0; page < 20; page++ {
		params := protocol.ThreadTurnsListParams{
			ThreadID:      threadID,
			Cursor:        cursor,
			ItemsView:     &viewSummary,
			Limit:         &limit,
			SortDirection: &dirDesc,
		}
		resp, err := proc.Client.Thread.TurnsList(ctx, params)
		if err != nil {
			if page == 0 {
				if isNoRolloutError(err) {
					return "", 0, nil
				}
				// Ephemeral threads and legacy-persisted threads do not support thread/turns/list in v2;
				// inspect metadata first before deciding whether thread/read(includeTurns: true) applies.
				if metaResp, mErr := proc.Client.Thread.Read(ctx, protocol.ThreadReadParams{
					ThreadID: threadID,
				}); mErr == nil && (metaResp.Thread.Ephemeral || metaResp.Thread.HistoryMode == protocol.ThreadHistoryModeLegacy) {
					fullResp, rErr := proc.Client.Thread.Read(ctx, protocol.ThreadReadParams{
						ThreadID:     threadID,
						IncludeTurns: protocol.Ptr(true),
					})
					if rErr != nil {
						if isNoRolloutError(rErr) {
							return "", 0, nil
						}
						return "", -1, rErr
					}
					n := len(fullResp.Thread.Turns)
					if n == 0 {
						return "", 0, nil
					}
					idx := n - int(numTurns)
					if idx < 0 {
						idx = 0
					}
					return strings.TrimSpace(fullResp.Thread.Turns[idx].ID), n, nil
				}
				return "", -1, err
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
		return "", 0, nil
	}
	idx := int(numTurns) - 1
	if idx >= len(descTurns) {
		idx = len(descTurns) - 1
	}
	return strings.TrimSpace(descTurns[idx].ID), len(descTurns), nil
}

// RollbackSession rolls back a thread by numTurns turns using v2 thread/revert
// (or legacy thread/rollback when explicitly connected to a < 0.115.0 server)
// and returns the rehydrated session snapshot.
func (s *Service) RollbackSession(ctx context.Context, sessionID string, numTurns uint32) (HydrateResult, error) {
	if numTurns == 0 {
		numTurns = 1
	}
	sess, proj, ok := s.store.FindSession(sessionID)
	if !ok {
		return HydrateResult{}, ErrSessionNotFound
	}
	if len(sess.DistinctProviderEngines()) > 1 {
		return s.rollbackMultiEngineSession(ctx, sess, proj, numTurns)
	}
	if s.usesSharedAntigravityRuntime(sess) {
		return s.rollbackAntigravitySession(ctx, sess, numTurns)
	}
	if sess.EffectiveEngine() == EngineClaude {
		return s.rollbackClaudeSession(ctx, sess, numTurns)
	}
	if s.isGenericACPSession(sess) {
		return s.rollbackACPSession(ctx, sess, numTurns)
	}
	threadID := sess.ActiveNativeThreadID()
	if threadID == "" {
		return HydrateResult{}, errors.New("session has no thread history to roll back")
	}
	proc, _, err := s.ensureProcess(ctx)
	if err != nil {
		return HydrateResult{}, err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, turnRPCWaitTimeout)
	defer cancel()
	if err := s.ensureSessionLoadedProc(rpcCtx, proc, sess, proj); err != nil {
		return HydrateResult{}, err
	}

	profile := s.ProtocolProfile()
	if !profile.UseThreadRevert {
		resp, err := proc.Client.Thread.Rollback(rpcCtx, protocol.ThreadRollbackParams{
			ThreadID: threadID,
			NumTurns: numTurns,
		})
		if err != nil {
			return HydrateResult{}, err
		}
		s.markThreadLoaded(resp.Thread.ID)
		return s.finishSessionRewind(ctx, sess, resp.Thread)
	}

	beforeTurnID, totalTurns, lookupErr := s.resolveBeforeTurnIDForRollback(rpcCtx, proc, threadID, numTurns)
	if lookupErr != nil {
		return HydrateResult{}, lookupErr
	}
	if totalTurns == 0 {
		return s.HydrateSession(ctx, sess.ID)
	}
	if beforeTurnID == "" {
		return HydrateResult{}, errors.New("unable to resolve turn id for thread/revert")
	}
	revResp, err := proc.Client.Thread.Revert(rpcCtx, protocol.ThreadRevertParams{
		ThreadID:     threadID,
		BeforeTurnID: beforeTurnID,
	})
	if err != nil {
		return HydrateResult{}, err
	}
	s.markThreadLoaded(revResp.Thread.ID)
	return s.finishSessionRewind(ctx, sess, revResp.Thread)
}

// RevertSession reverts thread history before beforeTurnID and returns the rehydrated snapshot.
func (s *Service) RevertSession(ctx context.Context, sessionID, beforeTurnID string) (HydrateResult, error) {
	cleanTurn := strings.TrimSpace(beforeTurnID)
	if cleanTurn == "" {
		return HydrateResult{}, errors.New("before_turn_id is required")
	}
	sess, proj, ok := s.store.FindSession(sessionID)
	if !ok {
		return HydrateResult{}, ErrSessionNotFound
	}
	if len(sess.DistinctProviderEngines()) > 1 {
		return s.revertMultiEngineSession(ctx, sess, proj, cleanTurn)
	}
	if s.usesSharedAntigravityRuntime(sess) {
		return s.revertAntigravitySession(ctx, sess, cleanTurn)
	}
	if sess.EffectiveEngine() == EngineClaude {
		return s.revertClaudeSession(ctx, sess, cleanTurn)
	}
	if s.isGenericACPSession(sess) {
		return s.revertACPSession(ctx, sess, cleanTurn)
	}
	threadID := sess.ActiveNativeThreadID()
	if threadID == "" {
		return HydrateResult{}, errors.New("session has no thread history to revert")
	}
	proc, _, err := s.ensureProcess(ctx)
	if err != nil {
		return HydrateResult{}, err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, turnRPCWaitTimeout)
	defer cancel()
	if err := s.ensureSessionLoadedProc(rpcCtx, proc, sess, proj); err != nil {
		return HydrateResult{}, err
	}

	profile := s.ProtocolProfile()
	if !profile.UseThreadRevert {
		numTurns := uint32(1)
		if readResp, rErr := proc.Client.Thread.Read(rpcCtx, protocol.ThreadReadParams{
			ThreadID:     threadID,
			IncludeTurns: protocol.Ptr(true),
		}); rErr == nil {
			for i, trn := range readResp.Thread.Turns {
				if trn.ID == cleanTurn {
					numTurns = uint32(len(readResp.Thread.Turns) - i)
					break
				}
			}
		}
		rbResp, rbErr := proc.Client.Thread.Rollback(rpcCtx, protocol.ThreadRollbackParams{
			ThreadID: threadID,
			NumTurns: numTurns,
		})
		if rbErr != nil {
			return HydrateResult{}, rbErr
		}
		s.markThreadLoaded(rbResp.Thread.ID)
		return s.finishSessionRewind(ctx, sess, rbResp.Thread)
	}

	resp, err := proc.Client.Thread.Revert(rpcCtx, protocol.ThreadRevertParams{
		ThreadID:     threadID,
		BeforeTurnID: cleanTurn,
	})
	if err != nil {
		return HydrateResult{}, err
	}
	s.markThreadLoaded(resp.Thread.ID)
	return s.finishSessionRewind(ctx, sess, resp.Thread)
}

func (s *Service) finishSessionRewind(ctx context.Context, sess Session, th protocol.Thread) (HydrateResult, error) {
	s.firstMessages.invalidate(sess.ID)
	s.cancelPendingRequestsForSession(sess.ID, "cancelled")
	s.clearActiveTurn(sess.ID)
	s.clearSessionRuntimeMeta(sess.ID)
	s.clearSessionTurnDiff(sess.ID)
	s.invalidatePromptSuggestion(sess.ID)

	nextStatus := threadStatusToSessionStatus(th.Status.Value)
	if _, snap, _, err := s.store.UpdateSessionAny(sess.ID, true, func(st *Session) bool {
		st.Status = nextStatus
		st.TurnStartedAt = nil
		st.LastError = ""
		st.LastErrorActionURL = ""
		return true
	}); err == nil {
		s.notifyIndexChanged(snap)
	}
	s.emitEvent(SessionEvent{
		Type:      "thread_reverted",
		SessionID: sess.ID,
		ThreadID:  sess.ActiveNativeThreadID(),
	})
	return s.HydrateSession(ctx, sess.ID)
}

// UnarchiveSession restores an archived session both locally and upstream.
func (s *Service) UnarchiveSession(ctx context.Context, sessionID string) (Session, IndexSnapshot, error) {
	for _, childID := range s.store.ChildSessionIDs(sessionID) {
		if _, _, err := s.UnarchiveSession(ctx, childID); err != nil && !errors.Is(err, ErrSessionNotFound) {
			return Session{}, IndexSnapshot{}, err
		}
	}
	sess, _, ok := s.store.FindSessionAny(sessionID)
	if !ok {
		return Session{}, IndexSnapshot{}, ErrSessionNotFound
	}
	restored, snap, err := s.store.UnarchiveSession(sessionID)
	if err != nil {
		return Session{}, IndexSnapshot{}, err
	}
	if tid := sess.ActiveNativeThreadID(); tid != "" && sess.EffectiveEngine() == EngineCodex {
		if proc, _, ok := s.currentProc(); ok {
			rpcCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			if _, uErr := proc.Client.Thread.Unarchive(rpcCtx, protocol.ThreadUnarchiveParams{ThreadID: tid}); uErr == nil {
				s.markThreadLoaded(tid)
			}
			cancel()
		}
	}
	s.notifyIndexChanged(snap)
	return restored, s.withPendingCounts(snap), nil
}

// DeleteSession permanently deletes a session locally and invokes Thread.Delete upstream.
func (s *Service) DeleteSession(ctx context.Context, sessionID string) (IndexSnapshot, error) {
	for _, childID := range s.store.ChildSessionIDs(sessionID) {
		if _, err := s.DeleteSession(ctx, childID); err != nil && !errors.Is(err, ErrSessionNotFound) {
			return IndexSnapshot{}, err
		}
	}
	sess, _, ok := s.store.FindSessionAny(sessionID)
	if !ok {
		return IndexSnapshot{}, ErrSessionNotFound
	}
	s.cancelPendingRequestsForSession(sessionID, "cancelled")
	s.clearActiveTurn(sessionID)
	s.clearTurnCycleStartedAt(sessionID)
	s.closeLiveProviderSession(sessionID)
	s.takeTurnTracking(sessionID)
	s.clearTurnSlotState(sessionID)
	s.resetSchedulerLoopCount(sessionID)
	if gw := s.Gateway(); gw != nil {
		gw.RevokeSession(sessionID)
	}
	if hc := s.HookChain(); hc != nil {
		hc.ResetSessionWatermarks(sessionID)
	}
	s.clearSessionRuntimeMeta(sessionID)
	s.clearSessionTurnDiff(sessionID)
	s.clearSessionWarnings(sessionID)
	s.clearSessionStreamState(sessionID)
	s.deletePersistedSchedulerEvents(sessionID)
	s.cleanupSessionMediaDir(sessionID)

	_, snap, err := s.store.DeleteSession(sessionID)
	if err != nil {
		return IndexSnapshot{}, err
	}
	if strings.TrimSpace(sess.WorktreePath) != "" && !sess.IsHiddenChild() {
		NewWorktreeCleanupService(s).OnSessionDeleted(ctx, sess)
	}
	if s.resourceMarkers != nil {
		s.resourceMarkers.ForgetSession(sessionID)
	}
	s.firstMessages.invalidate(sessionID)
	engines := sess.DistinctProviderEngines()
	if len(engines) == 0 {
		engines = []string{sess.EffectiveEngine()}
	}
	deletedACP := false
	for _, eng := range engines {
		switch {
		case eng == EngineAntigravity:
			s.deleteAntigravitySessionHistory(sess)
		case eng == EngineClaude:
			s.deleteLocalHistory(localHistoryNamespaceClaude, sess.ID)
		case isNonAntigravityACPEngine(eng):
			if !deletedACP {
				deletedACP = true
				s.deleteLocalHistory(localHistoryNamespaceACP, sess.ID)
			}
		case eng == EngineCodex:
			for _, pt := range sess.ProviderThreads {
				if !strings.EqualFold(strings.TrimSpace(pt.Driver), DriverCodex) {
					continue
				}
				tid := strings.TrimSpace(pt.NativeThreadID)
				if tid == "" {
					continue
				}
				s.unmarkThreadLoaded(tid)
				if proc, _, ok := s.currentProc(); ok {
					rpcCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
					_, _ = proc.Client.Thread.Delete(rpcCtx, protocol.ThreadDeleteParams{ThreadID: tid})
					cancel()
				}
			}
		}
	}
	s.DeleteScheduledTasksForSession(sessionID)
	s.rescheduleAutoArchive()
	s.notifyIndexChanged(snap)
	return s.withPendingCounts(snap), nil
}

// SetSessionSelection persists the user's chosen model, reasoning effort, and service tier
// on an existing session (matching T3 Code's thread.model-selection.set).
// Changing the engine itself is persisted immediately only when the session has not started yet
// (no messages and no native provider thread); on started sessions, cross-engine switching is
// deferred to the next turn so the live session and any open requests remain undisturbed.
func (s *Service) SetSessionSelection(sessionID, engine, model, effort, serviceTier string) (Session, IndexSnapshot, error) {
	return s.SetSessionSelectionFull(sessionID, SessionSelectionUpdate{
		Engine:      engine,
		Model:       model,
		Effort:      effort,
		ServiceTier: serviceTier,
	})
}

// SetSessionSelectionFull persists extended execution selection fields (including Claude
// context window, always-thinking, ultracode, and provider instance ID) on a session.
func (s *Service) SetSessionSelectionFull(sessionID string, upd SessionSelectionUpdate) (Session, IndexSnapshot, error) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return Session{}, IndexSnapshot{}, ErrSessionNotFound
	}
	var rejectErr error
	sess, snap, changed, err := s.store.UpdateSessionAny(sessionID, false, func(st *Session) bool {
		if st.IsProviderNativeSubagent() {
			rejectErr = errors.New("provider-native subagents run on their own")
			return false
		}
		curEngine := st.EffectiveEngine()
		wantEngine := curEngine
		if strings.TrimSpace(upd.Engine) != "" {
			wantEngine = NormalizeEngine(upd.Engine)
		}
		if wantEngine != curEngine {
			if st.HasActiveWork() || st.MessageCount > 0 || len(st.ProviderThreads) > 0 {
				rejectErr = errors.New("cross-engine switch on a started session applies on the next sent message")
				return false
			}
			drv, inst := DriverAndInstanceForEngine(wantEngine)
			st.UserSelection.Driver = drv
			st.UserSelection.ProviderInstanceID = inst
			st.UserSelection.ContextWindow = ""
			st.UserSelection.AlwaysThinking = nil
			st.UserSelection.Ultracode = false
		}
		nextInst := strings.TrimSpace(upd.ProviderInstanceID)
		nextModel := strings.TrimSpace(upd.Model)
		nextEffort := strings.TrimSpace(upd.Effort)
		nextTier := strings.TrimSpace(upd.ServiceTier)
		nextCtxWin := strings.TrimSpace(upd.ContextWindow)

		sameBoolPtr := func(a, b *bool) bool {
			if a == nil && b == nil {
				return true
			}
			if a == nil || b == nil {
				return false
			}
			return *a == *b
		}
		changedAny := wantEngine != curEngine
		if nextInst != "" && st.UserSelection.ProviderInstanceID != nextInst {
			st.UserSelection.ProviderInstanceID = nextInst
			changedAny = true
		}
		if st.UserSelection.Model != nextModel {
			st.UserSelection.Model = nextModel
			changedAny = true
		}
		if st.UserSelection.Effort != nextEffort {
			st.UserSelection.Effort = nextEffort
			changedAny = true
		}
		if (nextTier != "" || wantEngine != curEngine) && st.UserSelection.ServiceTier != nextTier {
			st.UserSelection.ServiceTier = nextTier
			changedAny = true
		}
		if nextCtxWin != "" && st.UserSelection.ContextWindow != nextCtxWin {
			st.UserSelection.ContextWindow = nextCtxWin
			changedAny = true
		}
		if upd.AlwaysThinking != nil && !sameBoolPtr(st.UserSelection.AlwaysThinking, upd.AlwaysThinking) {
			v := *upd.AlwaysThinking
			st.UserSelection.AlwaysThinking = &v
			changedAny = true
		}
		if upd.Ultracode != nil && st.UserSelection.Ultracode != *upd.Ultracode {
			st.UserSelection.Ultracode = *upd.Ultracode
			changedAny = true
		}
		return changedAny
	})
	if rejectErr != nil {
		return Session{}, IndexSnapshot{}, rejectErr
	}
	if err != nil {
		return Session{}, IndexSnapshot{}, err
	}
	if changed {
		s.notifyIndexChanged(snap)
	}
	return sess, s.withPendingCounts(snap), nil
}

// SetSessionUnread marks or clears an active session's unread state.
// Marking a settled session unread clears SettledAt while preserving UpdatedAt.
func (s *Service) SetSessionUnread(sessionID string, unread bool) (Session, IndexSnapshot, error) {
	if !unread {
		sess, snap, changed, err := s.store.UpdateSessionAny(sessionID, false, func(st *Session) bool {
			return st.ClearUnread()
		})
		if err != nil {
			return Session{}, IndexSnapshot{}, err
		}
		if changed {
			s.notifyIndexChanged(snap)
		}
		return sess, s.withPendingCounts(snap), nil
	}

	var rejectErr error
	reopened := false
	sess, snap, changed, err := s.store.UpdateSessionAny(sessionID, false, func(st *Session) bool {
		if st.ArchivedAt != nil {
			rejectErr = ErrSessionNotFound
			return false
		}
		if st.HasActiveWork() || s.hasBackgroundWorkForSession(sessionID, time.Now()) {
			return false
		}
		nowMs := time.Now().UnixMilli()
		if nowMs <= 0 {
			nowMs = 1
		}
		changedAny := false
		if !st.HasUnread {
			st.HasUnread = true
			changedAny = true
		}
		if st.ManualUnreadAt == 0 {
			st.ManualUnreadAt = nowMs
			changedAny = true
		}
		if st.SettledAt != nil {
			st.SettledAt = nil
			reopened = true
			changedAny = true
		}
		return changedAny
	})
	if rejectErr != nil {
		return Session{}, IndexSnapshot{}, rejectErr
	}
	if err != nil {
		return Session{}, IndexSnapshot{}, err
	}
	if reopened {
		s.rescheduleAutoArchive()
		if sess.ScheduledTaskID != "" {
			s.rescheduleScheduledTasks()
		}
	}
	if changed {
		s.notifyIndexChanged(snap)
	}
	return sess, s.withPendingCounts(snap), nil
}

// MarkSessionRead clears unread status on a session when viewed.
func (s *Service) MarkSessionRead(sessionID string) (Session, IndexSnapshot, error) {
	return s.SetSessionUnread(sessionID, false)
}

func existingNativeThreadSet(snap IndexSnapshot, engine string) map[string]bool {
	normEngine := NormalizeEngine(engine)
	existing := make(map[string]bool)
	record := func(sessions []Session) {
		for _, sess := range sessions {
			if sess.EffectiveEngine() != normEngine {
				continue
			}
			for _, pt := range sess.ProviderThreads {
				if tid := strings.TrimSpace(pt.NativeThreadID); tid != "" {
					existing[tid] = true
				}
			}
			if tid := strings.TrimSpace(sess.ActiveNativeThreadID()); tid != "" {
				existing[tid] = true
			}
		}
	}
	record(snap.Sessions)
	record(snap.ArchivedSessions)
	return existing
}
