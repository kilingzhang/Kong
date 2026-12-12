//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"kong/internal/agentproto"
	"strings"
	"time"
)

// SaveLocalHistory persists doc into namespace for sessionID.
func (s *Service) SaveLocalHistory(namespace, sessionID string, doc PersistedSessionHistory) {
	s.saveLocalHistory(namespace, sessionID, doc)
}

// LoadLocalHistory loads the persisted history document in namespace for sessionID.
func (s *Service) LoadLocalHistory(namespace, sessionID string) PersistedSessionHistory {
	return s.loadLocalHistory(namespace, sessionID)
}

// SliceTurnsForFork slices persisted turns according to fork options and returns whether fork is at head.
func SliceTurnsForFork(allTurns []agentproto.HydrateTurn, opts agentproto.ForkSessionOptions) ([]agentproto.HydrateTurn, bool) {
	return sliceTurnsForFork(allTurns, opts)
}

// FinalizeForkedLocalHistory stores forked history and portable context digest when no native fork thread exists.
func (s *Service) FinalizeForkedLocalHistory(srcSessionID string, forked agentproto.Session, snap agentproto.IndexSnapshot, namespace, newNativeThreadID string, forkedTurns []agentproto.HydrateTurn) (agentproto.Session, agentproto.IndexSnapshot) {
	return s.finalizeForkedLocalHistory(srcSessionID, forked, snap, namespace, newNativeThreadID, forkedTurns)
}

// ApplyLocalHistoryRewind truncates persisted history to keep turns and commits session state.
func (s *Service) ApplyLocalHistoryRewind(ctx context.Context, sess agentproto.Session, namespace string, hist PersistedSessionHistory, keep int) (agentproto.HydrateResult, error) {
	return s.applyLocalHistoryRewind(ctx, sess, namespace, hist, keep)
}

// CommitRewoundSessionState updates session store metadata and emits thread_reverted after a rewind.
func (s *Service) CommitRewoundSessionState(sess agentproto.Session, oldThreadID string, keptTurns []agentproto.HydrateTurn, messageCount int) agentproto.Session {
	return s.commitRewoundSessionState(sess, oldThreadID, keptTurns, messageCount)
}

// ResetSessionRuntimeForRewind closes live session state before rewinding local/native history.
func (s *Service) ResetSessionRuntimeForRewind(sessionID string) {
	s.closeLiveProviderSession(sessionID)
	s.cancelPendingRequestsForSession(sessionID, "cancelled")
	s.clearActiveTurn(sessionID)
	s.clearSessionRuntimeMeta(sessionID)
	s.clearSessionTurnDiff(sessionID)
	s.invalidatePromptSuggestion(sessionID)
	s.clearLastTurnUserPrompt(sessionID)
	s.resetSessionLiveStreamBuffers(sessionID)
}

// SyncSideChatAfterRewind prunes SideChat turn ownership and completed tip metadata after history truncation.
func SyncSideChatAfterRewind(st *agentproto.Session, keptTurns []agentproto.HydrateTurn, hasEarlier bool) {
	syncSideChatAfterRewind(st, keptTurns, hasEarlier)
}

func syncSideChatAfterRewind(st *agentproto.Session, keptTurns []agentproto.HydrateTurn, hasEarlier bool) {
	if st == nil || !st.IsSideChat() || st.SideChat == nil {
		return
	}
	if !hasEarlier {
		keptSet := make(map[string]bool, len(keptTurns))
		for _, t := range keptTurns {
			if tid := strings.TrimSpace(t.TurnID); tid != "" {
				keptSet[tid] = true
			}
		}
		filtered := make([]string, 0, len(st.SideChat.OwnTurnIDs))
		for _, tid := range st.SideChat.OwnTurnIDs {
			if keptSet[strings.TrimSpace(tid)] {
				filtered = append(filtered, tid)
			}
		}
		st.SideChat.OwnTurnIDs = filtered
	}
	if idx := LatestSideChatCompletedTurn(keptTurns); idx >= 0 {
		st.SideChat.CompletedTurnID = keptTurns[idx].TurnID
	} else if !hasEarlier {
		st.SideChat.CompletedTurnID = ""
	}
}

// HydrateLocalSession hydrates any locally persisted engine session from disk and live stream state.
func (s *Service) HydrateLocalSession(ctx context.Context, sess agentproto.Session, namespace string) (agentproto.HydrateResult, error) {
	return s.hydrateLocalSession(ctx, sess, namespace)
}

// LoadLocalHistorySnapshot loads persisted turns for a locally persisted engine session.
func (s *Service) LoadLocalHistorySnapshot(namespace string, sess agentproto.Session, defaultEngine string) HistorySnapshot {
	return s.loadLocalHistorySnapshot(namespace, sess, defaultEngine)
}

// ForkLocalHistorySession forks a locally persisted session (ACP, Pi, or Fake), invoking optional nativeForkFn
// when excluded turns are included and the fork targets session head while idle.
func (s *Service) ForkLocalHistorySession(
	ctx context.Context,
	sess agentproto.Session,
	proj agentproto.Project,
	namespace string,
	opts agentproto.ForkSessionOptions,
	nativeForkFn func(ctx context.Context, srcNativeID, effModel, effEffort, effRuntime string) string,
) (agentproto.Session, agentproto.IndexSnapshot, error) {
	nativeSel, _ := ForkSelectionProfiles(sess, opts.Model, opts.ReasoningEffort)
	effModel := nativeSel.Model
	effEffort := nativeSel.Effort
	effRuntime := agentproto.NormalizeRuntimeMode(firstNonEmptyString(opts.RuntimeMode, sess.RuntimeMode))

	title := strings.TrimSpace(opts.Title)
	titleAuto := title == ""
	if titleAuto {
		title = ForkPlaceholderTitle(sess.Title)
	}

	srcHist := s.loadLocalHistory(namespace, sess.ID)
	allTurns := srcHist.Turns
	if liveTurns, _ := s.overlayLiveStreamOnHydrate(sess.ID, "", allTurns); len(liveTurns) > len(allTurns) {
		allTurns = liveTurns
	}

	forkedTurns, isForkAtHead := sliceTurnsForFork(allTurns, opts)
	sourceBusy := sess.Status == "running" || s.isTurnActive(sess.ID) || s.hasBackgroundWorkForSession(sess.ID, time.Now())
	newNativeThreadID := ""
	srcNativeID := sess.ActiveNativeThreadID()
	if !opts.ExcludeTurns && srcNativeID != "" && isForkAtHead && !sourceBusy && nativeForkFn != nil {
		newNativeThreadID = strings.TrimSpace(nativeForkFn(ctx, srcNativeID, effModel, effEffort, effRuntime))
	}

	forked, snap, err := s.store.CreateForkedSession(sess, newNativeThreadID, title, opts.Model, opts.ReasoningEffort, effRuntime, titleAuto)
	if err != nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, err
	}
	forked, snap = s.finalizeForkedLocalHistory(sess.ID, forked, snap, namespace, newNativeThreadID, forkedTurns)
	s.notifyIndexChanged(snap)
	return forked, s.withPendingCounts(snap), nil
}

// NativeDriverForkFn returns a native thread-fork callback that first asks the active live
// ProviderSession to fork and optionally falls back to opening a short-lived forked session
// on fallbackDriverName when tryOpenSession is true.
func (s *Service) NativeDriverForkFn(sess agentproto.Session, proj agentproto.Project, tryOpenSession bool, fallbackDriverName string) func(ctx context.Context, srcNativeID, effModel, effEffort, effRuntime string) string {
	return func(ctx context.Context, srcNativeID, effModel, effEffort, effRuntime string) string {
		if ps := s.activeProviderSession(sess.ID); ps != nil && ps.Alive() {
			if forkedID, err := ps.ForkSession(ctx, ProviderForkOptions{
				SourceNativeThreadID: srcNativeID,
				Cwd:                  proj.RootPath,
				Model:                effModel,
				Effort:               effEffort,
				RuntimeMode:          effRuntime,
			}); err == nil && strings.TrimSpace(forkedID) != "" {
				return strings.TrimSpace(forkedID)
			} else if errors.Is(err, ErrUnsupportedCapability) {
				return ""
			}
		}
		if !tryOpenSession {
			return ""
		}
		drv, ok := s.DriverForProfile(sess.UserSelection)
		if (!ok || drv == nil) && fallbackDriverName != "" {
			drv, ok = s.Driver(fallbackDriverName)
		}
		if !ok || drv == nil {
			return ""
		}
		profile := sess.UserSelection.Clone()
		profile.Model = effModel
		profile.Effort = effEffort
		ps, err := drv.OpenSession(ctx, ProviderSessionConfig{
			SessionID:              sess.ID + "-fork-tmp",
			ProviderInstanceID:     sess.UserSelection.ProviderInstanceID,
			ServerID:               sess.UserSelection.ServerID,
			Cwd:                    proj.RootPath,
			RuntimeMode:            effRuntime,
			Profile:                profile,
			ForkFromNativeThreadID: srcNativeID,
		})
		if err != nil {
			return ""
		}
		forkedID := strings.TrimSpace(ps.NativeThreadID())
		_ = ps.Close()
		return forkedID
	}
}

// RollbackLocalHistorySession rolls back numTurns turns in a locally persisted session.
func (s *Service) RollbackLocalHistorySession(ctx context.Context, sess agentproto.Session, namespace string, numTurns uint32) (agentproto.HydrateResult, error) {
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

// RevertLocalHistorySession reverts locally persisted session history strictly before beforeTurnID.
func (s *Service) RevertLocalHistorySession(ctx context.Context, sess agentproto.Session, namespace, engineLabel, beforeTurnID string) (agentproto.HydrateResult, error) {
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

// AppendLocalCompactionItem persists and emits a compaction timeline card in namespace.
func (s *Service) AppendLocalCompactionItem(namespace, sessionID string, fromTokens, toTokens int64) {
	if s == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	nowMs := time.Now().UnixMilli()
	itemID := newID("compact")
	item := agentproto.TurnItem{
		ID:                  itemID,
		Kind:                "compaction",
		Status:              "completed",
		StartedAtMs:         nowMs,
		CompletedAtMs:       nowMs,
		CompactedFromTokens: fromTokens,
		CompactedToTokens:   toTokens,
	}
	doc := s.loadLocalHistory(namespace, sessionID)
	turnID := newID("turn")
	if len(doc.Turns) > 0 {
		last := &doc.Turns[len(doc.Turns)-1]
		turnID = last.TurnID
		last.Items = append(last.Items, item)
	} else {
		doc.Turns = append(doc.Turns, agentproto.HydrateTurn{
			TurnID:        turnID,
			Status:        "completed",
			StartedAtMs:   nowMs,
			CompletedAtMs: nowMs,
			Items:         []agentproto.TurnItem{item},
		})
	}
	s.saveLocalHistory(namespace, sessionID, doc)
	s.emitEvent(agentproto.SessionEvent{
		Type:      "compacted",
		SessionID: sessionID,
		TurnID:    turnID,
		Status:    "completed",
	})
}

// UpdatePersistedLocalItem updates an already-persisted timeline item in namespace.
func (s *Service) UpdatePersistedLocalItem(namespace, sessionID, turnID string, item agentproto.TurnItem) {
	if s == nil || strings.TrimSpace(sessionID) == "" || item.ID == "" {
		return
	}
	doc := s.loadLocalHistory(namespace, sessionID)
	for ti := len(doc.Turns) - 1; ti >= 0; ti-- {
		if turnID != "" && doc.Turns[ti].TurnID != turnID {
			continue
		}
		for ii := range doc.Turns[ti].Items {
			if doc.Turns[ti].Items[ii].ID == item.ID {
				doc.Turns[ti].Items[ii] = cloneTurnItem(item)
				s.saveLocalHistory(namespace, sessionID, doc)
				return
			}
		}
	}
}

func (s *Service) resolveSessionModelContextWindow(sessionID string) int {
	if u := s.tokenUsageForSession(sessionID); u != nil && u.ModelContextWindow != nil && *u.ModelContextWindow > 0 {
		return int(*u.ModelContextWindow)
	}
	if s != nil && s.store != nil {
		if sess, _, ok := s.store.FindSession(sessionID); ok {
			return int(DefaultModelContextWindow(sess.ActiveEngine(), sess.UserSelection.Model, sess.UserSelection.ContextWindow))
		}
	}
	return 0
}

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
			forkedTurns[i] = cloneHydrateTurn(allTurns[i])
		}
	} else {
		limit = 0
	}
	isForkAtHead := strings.TrimSpace(opts.LastTurnID) == "" || limit == len(allTurns)
	return forkedTurns, isForkAtHead
}

func (s *Service) finalizeForkedLocalHistory(srcSessionID string, forked agentproto.Session, snap agentproto.IndexSnapshot, namespace, newNativeThreadID string, forkedTurns []agentproto.HydrateTurn) (agentproto.Session, agentproto.IndexSnapshot) {
	if len(forkedTurns) > 0 {
		s.saveLocalHistory(namespace, forked.ID, PersistedSessionHistory{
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

func (s *Service) applyLocalHistoryRewind(ctx context.Context, sess agentproto.Session, namespace string, hist PersistedSessionHistory, keep int) (agentproto.HydrateResult, error) {
	s.ResetSessionRuntimeForRewind(sess.ID)
	dropped := append([]agentproto.HydrateTurn(nil), hist.Turns[keep:]...)
	s.prunePersistedSchedulerEventsForTurns(sess.ID, dropped)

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
		st.AwaitingInput = false
		st.TurnStartedAt = nil
		st.ClearErrorState()
		st.UsageLimitRecovery = nil
		st.PendingHandoff = nil
		st.MessageCount = messageCount
		syncSideChatAfterRewind(st, keptTurns, false)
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
