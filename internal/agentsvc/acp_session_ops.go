//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"kong/internal/agentproto"
	"strings"
	"time"
)

func isNonAntigravityACPEngine(engine string) bool {
	switch agentproto.NormalizeEngine(engine) {
	case agentproto.EngineOpenCode, agentproto.EngineGrok, agentproto.EnginePi, agentproto.EngineKimi, agentproto.EngineCursor:
		return true
	default:
		return false
	}
}

func (s *Service) usesSharedAntigravityRuntime(sess agentproto.Session) bool {
	if sess.EffectiveEngine() != agentproto.EngineAntigravity {
		return false
	}
	drv, ok := s.DriverForProfile(sess.UserSelection)
	if !ok || drv == nil {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(drv.Name()), DriverAntigravity)
}

func (s *Service) isGenericACPSession(sess agentproto.Session) bool {
	if s.usesSharedAntigravityRuntime(sess) {
		return false
	}
	drv := strings.ToLower(strings.TrimSpace(sess.UserSelection.Driver))
	inst := strings.ToLower(strings.TrimSpace(sess.UserSelection.ProviderInstanceID))
	if drv == agentproto.DriverACP || strings.HasPrefix(inst, "acp:") || drv == agentproto.DriverPi || strings.HasPrefix(inst, "pi:") {
		return true
	}
	return isNonAntigravityACPEngine(sess.EffectiveEngine())
}

// HydrateACPDriverSession hydrates a generic ACP/Pi session via the unified HistoryProvider contract.
func (s *Service) HydrateACPDriverSession(ctx context.Context, sess agentproto.Session) (agentproto.HydrateResult, error) {
	return s.hydrateLocalSession(ctx, sess, localHistoryNamespaceACP)
}

// LoadACPDriverTurns loads persisted generic ACP/Pi turns via the unified HistoryProvider contract.
func (s *Service) LoadACPDriverTurns(_ context.Context, sess agentproto.Session) (HistorySnapshot, error) {
	return s.loadLocalHistorySnapshot(localHistoryNamespaceACP, sess, ""), nil
}

// ForkACPDriverSession forks a generic ACP/Pi session via the unified SessionForkDriver contract.
func (s *Service) ForkACPDriverSession(ctx context.Context, sess agentproto.Session, proj agentproto.Project, opts agentproto.ForkSessionOptions) (agentproto.Session, agentproto.IndexSnapshot, error) {
	return s.forkACPSession(ctx, sess, proj, opts)
}

// resolveSessionModelContextWindow returns the last known model context window for sessionID, or 0 if unknown.
func (s *Service) resolveSessionModelContextWindow(sessionID string) int {
	if u := s.tokenUsageForSession(sessionID); u != nil && u.ModelContextWindow != nil && *u.ModelContextWindow > 0 {
		return int(*u.ModelContextWindow)
	}
	return 0
}

// enforceSessionInlineContextBudget ensures any inline context prefix delivered on a turn obeys
// T3 Code's handoff budget (<= 16 KB default / <= 64 KB hard cap, minus current user prompt & attachments).
// If a pre-persisted legacy digest exceeds the live budget and local turns are available, it re-selects
// intact messages using BuildPortableHistoryHandoff before falling back to EnforceInlineContextBudget.
func (s *Service) enforceSessionInlineContextBudget(sess agentproto.Session, sideContext string, budgetIn HandoffBudgetInput) string {
	trimmed := strings.TrimSpace(sideContext)
	if trimmed == "" {
		return ""
	}
	budget := ComputeHandoffBudget(budgetIn)
	if budget <= 0 {
		return ""
	}
	if jsonByteLength(trimmed)+handoffFramingMarginBytes <= budget {
		return trimmed
	}
	if !sess.IsSideChat() {
		if turns, _, handled := s.loadLocalPersistedTurns(sess); handled && len(turns) > 0 {
			sourceID := firstNonEmptyString(sess.Lineage.ForkedFromID, sess.ID)
			if rebuilt := BuildPortableHistoryHandoff("full_thread_summary", sourceID, turns, budgetIn); strings.TrimSpace(rebuilt) != "" {
				return rebuilt
			}
		}
	}
	return EnforceInlineContextBudget(trimmed, budgetIn)
}

// forkACPSession aligns with T3 Code AcpAdapterV2.forkThread + ProviderTurnStartService:
//  1. Try native ACP `session/fork` when forking from session head and the ACP backend negotiated sessionCapabilities.fork.
//  2. If `session/fork` is not supported (ErrUnsupportedCapability), unavailable, fails, or forking mid-history,
//     automatically fall back to a fresh native session carrying a strictly budgeted portable history handoff.
func (s *Service) forkACPSession(ctx context.Context, sess agentproto.Session, proj agentproto.Project, opts agentproto.ForkSessionOptions) (agentproto.Session, agentproto.IndexSnapshot, error) {
	effModel := firstNonEmptyString(opts.Model, sess.UserSelection.Model)
	effEffort := firstNonEmptyString(opts.ReasoningEffort, sess.UserSelection.Effort)
	effRuntime := agentproto.NormalizeRuntimeMode(firstNonEmptyString(opts.RuntimeMode, sess.RuntimeMode))

	title := strings.TrimSpace(opts.Title)
	titleAuto := title == ""
	if titleAuto {
		title = ForkPlaceholderTitle(sess.Title)
	}

	srcHist := s.loadLocalHistory(localHistoryNamespaceACP, sess.ID)
	allTurns := srcHist.Turns
	if liveTurns, _ := s.overlayLiveStreamOnHydrate(sess.ID, "", allTurns); len(liveTurns) > len(allTurns) {
		allTurns = liveTurns
	}

	forkedTurns, isForkAtHead := sliceTurnsForFork(allTurns, opts)
	// Match T3 Code ProviderTurnStartService.ts:1239: never invoke native session/fork on a busy source session.
	sourceBusy := sess.Status == "running" || s.isTurnActive(sess.ID) || s.hasBackgroundWorkForSession(sess.ID, time.Now())
	newNativeThreadID := ""
	srcNativeID := sess.ActiveNativeThreadID()
	if !opts.ExcludeTurns && srcNativeID != "" && isForkAtHead && !sourceBusy {
		newNativeThreadID = s.tryNativeACPFork(ctx, sess, proj, srcNativeID, effRuntime)
	}

	forked, snap, err := s.store.CreateForkedSession(sess, newNativeThreadID, title, effModel, effEffort, effRuntime, titleAuto)
	if err != nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, err
	}
	forked, snap = s.finalizeForkedLocalHistory(sess.ID, forked, snap, localHistoryNamespaceACP, newNativeThreadID, forkedTurns)
	s.notifyIndexChanged(snap)
	return forked, s.withPendingCounts(snap), nil
}

func sliceTurnsForFork(allTurns []agentproto.HydrateTurn, opts agentproto.ForkSessionOptions) ([]agentproto.HydrateTurn, bool) {
	limit := len(allTurns)
	var forkedTurns []agentproto.HydrateTurn
	if !opts.ExcludeTurns {
		if lastTurn := strings.TrimSpace(opts.LastTurnID); lastTurn != "" {
			for i, t := range allTurns {
				if t.TurnID == lastTurn {
					limit = i + 1
					break
				}
			}
		}
		forkedTurns = make([]agentproto.HydrateTurn, limit)
		for i := 0; i < limit; i++ {
			forkedTurns[i] = cloneTurnForBudget(allTurns[i])
		}
	} else {
		limit = 0
	}
	isForkAtHead := strings.TrimSpace(opts.LastTurnID) == "" || limit == len(allTurns)
	return forkedTurns, isForkAtHead
}

func (s *Service) finalizeForkedLocalHistory(srcSessionID string, forked agentproto.Session, snap agentproto.IndexSnapshot, namespace, newNativeThreadID string, forkedTurns []agentproto.HydrateTurn) (agentproto.Session, agentproto.IndexSnapshot) {
	if len(forkedTurns) > 0 {
		s.saveLocalHistory(namespace, forked.ID, persistedSessionHistory{
			SessionID: forked.ID,
			ThreadID:  newNativeThreadID,
			Turns:     forkedTurns,
		})
	}
	if newNativeThreadID == "" && len(forkedTurns) > 0 {
		handoffCtx := BuildPortableHistoryHandoff(
			"full_thread_summary",
			srcSessionID,
			forkedTurns,
			HandoffBudgetInput{
				TokenCap:           ResolveHandoffTokenCap(),
				ModelContextWindow: s.resolveSessionModelContextWindow(srcSessionID),
			},
		)
		if strings.TrimSpace(handoffCtx) != "" {
			if updated, snap2, uErr := s.store.UpdateSession(forked.ID, func(st *agentproto.Session) {
				sc := st.EnsureSideChatState()
				sc.ContextFraming = "This session was forked from an earlier conversation. Continue using the prior conversation history below."
				sc.ContextDigest = handoffCtx
				sc.ContextDelivered = false
			}); uErr == nil {
				forked = updated
				snap = snap2
			}
		}
	}
	return forked, snap
}

func (s *Service) tryNativeACPFork(ctx context.Context, sess agentproto.Session, proj agentproto.Project, srcNativeID, effRuntime string) string {
	// 1. Prefer the active live ProviderSession if alive (avoids spawning an extra ACP process).
	s.providers.providerMu.Lock()
	managed := s.providers.providerSessions[sess.ID]
	s.providers.providerMu.Unlock()
	if managed != nil && managed.ps != nil && managed.ps.Alive() {
		if forkedID, err := managed.ps.ForkSession(ctx, ProviderForkOptions{
			SourceNativeThreadID: srcNativeID,
			Cwd:                  proj.RootPath,
		}); err == nil && strings.TrimSpace(forkedID) != "" {
			return strings.TrimSpace(forkedID)
		} else if errors.Is(err, ErrUnsupportedCapability) {
			return ""
		}
	}
	// 2. Otherwise try opening a forked session via the registered ACP ProviderDriver.
	drv, ok := s.Driver(agentproto.DriverACP)
	if !ok || drv == nil {
		return ""
	}
	ps, err := drv.OpenSession(ctx, ProviderSessionConfig{
		SessionID:              sess.ID + "-fork-tmp",
		ProviderInstanceID:     sess.UserSelection.ProviderInstanceID,
		ServerID:               sess.UserSelection.ServerID,
		Cwd:                    proj.RootPath,
		RuntimeMode:            effRuntime,
		Profile:                sess.UserSelection.Clone(),
		ForkFromNativeThreadID: srcNativeID,
	})
	if err != nil {
		return ""
	}
	forkedID := strings.TrimSpace(ps.NativeThreadID())
	_ = ps.Close()
	return forkedID
}

func (s *Service) rollbackACPSession(ctx context.Context, sess agentproto.Session, numTurns uint32) (agentproto.HydrateResult, error) {
	return s.rollbackLocalHistorySession(ctx, sess, localHistoryNamespaceACP, numTurns)
}

func (s *Service) revertACPSession(ctx context.Context, sess agentproto.Session, beforeTurnID string) (agentproto.HydrateResult, error) {
	return s.revertLocalHistorySession(ctx, sess, localHistoryNamespaceACP, "ACP", beforeTurnID)
}

func (s *Service) rollbackLocalHistorySession(ctx context.Context, sess agentproto.Session, namespace string, numTurns uint32) (agentproto.HydrateResult, error) {
	if numTurns == 0 {
		numTurns = 1
	}
	hist := s.loadLocalHistory(namespace, sess.ID)
	if len(hist.Turns) == 0 {
		return s.hydrateLocalSession(ctx, sess, namespace)
	}
	keep := max(0, len(hist.Turns)-int(numTurns))
	return s.applyLocalHistoryRewind(ctx, sess, namespace, hist, keep)
}

func (s *Service) revertLocalHistorySession(ctx context.Context, sess agentproto.Session, namespace, engineLabel, beforeTurnID string) (agentproto.HydrateResult, error) {
	hist := s.loadLocalHistory(namespace, sess.ID)
	keep := -1
	for i, t := range hist.Turns {
		if t.TurnID == beforeTurnID {
			keep = i
			break
		}
	}
	if keep < 0 {
		return agentproto.HydrateResult{}, errors.New("turn not found in " + engineLabel + " session history")
	}
	return s.applyLocalHistoryRewind(ctx, sess, namespace, hist, keep)
}

func (s *Service) applyLocalHistoryRewind(ctx context.Context, sess agentproto.Session, namespace string, hist persistedSessionHistory, keep int) (agentproto.HydrateResult, error) {
	s.closeLiveProviderSession(sess.ID)
	s.cancelPendingRequestsForSession(sess.ID, "cancelled")
	s.clearActiveTurn(sess.ID)
	s.clearSessionRuntimeMeta(sess.ID)
	s.clearSessionTurnDiff(sess.ID)

	oldThreadID := sess.ActiveNativeThreadID()
	hist.Turns = hist.Turns[:keep]
	hist.ThreadID = ""
	hist.TurnDiff = ""
	if keep == 0 {
		hist.TokenUsage = nil
	}
	s.saveLocalHistory(namespace, sess.ID, hist)
	sess = s.commitRewoundSessionState(sess, oldThreadID, hist.Turns, len(hist.Turns))
	return s.hydrateLocalSession(ctx, sess, namespace)
}

func (s *Service) commitRewoundSessionState(sess agentproto.Session, oldThreadID string, keptTurns []agentproto.HydrateTurn, messageCount int) agentproto.Session {
	handoffCtx := BuildPortableHistoryHandoff(
		"rewind_history",
		sess.ID,
		keptTurns,
		HandoffBudgetInput{
			TokenCap:           ResolveHandoffTokenCap(),
			ModelContextWindow: s.resolveSessionModelContextWindow(sess.ID),
		},
	)
	updated, snap, _, err := s.store.UpdateSessionAny(sess.ID, true, func(st *agentproto.Session) bool {
		st.ClearActiveProviderThread()
		st.Status = "idle"
		st.TurnStartedAt = nil
		st.LastError = ""
		st.LastErrorActionURL = ""
		st.MessageCount = messageCount
		sc := st.EnsureSideChatState()
		if strings.TrimSpace(handoffCtx) != "" {
			sc.ContextFraming = "Conversation rewound to an earlier point. Use the kept history below as context."
			sc.ContextDigest = handoffCtx
			sc.ContextDelivered = false
		} else {
			sc.ContextFraming = ""
			sc.ContextDigest = ""
			sc.ContextDelivered = false
		}
		return true
	})
	if err == nil {
		sess = updated
		s.notifyIndexChanged(s.withPendingCounts(snap))
	}
	s.emitEvent(agentproto.SessionEvent{
		Type:      "thread_reverted",
		SessionID: sess.ID,
		ThreadID:  oldThreadID,
	})
	return sess
}
