//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type persistedACPSessionData struct {
	SessionID  string              `json:"session_id"`
	ThreadID   string              `json:"thread_id,omitempty"`
	Turns      []HydrateTurn       `json:"turns,omitempty"`
	TokenUsage *TokenUsageSnapshot `json:"token_usage,omitempty"`
	TurnDiff   string              `json:"turn_diff,omitempty"`
}

func isNonAntigravityACPEngine(engine string) bool {
	switch NormalizeEngine(engine) {
	case EngineOpenCode, EngineGrok, EnginePi, EngineKimi, EngineCursor:
		return true
	default:
		return false
	}
}

func (s *Service) usesSharedAntigravityRuntime(sess Session) bool {
	if sess.EffectiveEngine() != EngineAntigravity {
		return false
	}
	drv, hasDrv := s.Driver(DriverACP)
	return s.agyConnFactory != nil || !hasDrv || isSharedAntigravityDriver(drv)
}

func (s *Service) isGenericACPSession(sess Session) bool {
	if s.usesSharedAntigravityRuntime(sess) {
		return false
	}
	drv := strings.ToLower(strings.TrimSpace(sess.UserSelection.Driver))
	inst := strings.ToLower(strings.TrimSpace(sess.UserSelection.ProviderInstanceID))
	if drv == DriverACP || strings.HasPrefix(inst, "acp:") || drv == DriverPi || strings.HasPrefix(inst, "pi:") {
		return true
	}
	return isNonAntigravityACPEngine(sess.EffectiveEngine())
}

func (s *Service) acpSessionDataPath(sessionID string) string {
	if strings.TrimSpace(s.stateDir) == "" || strings.TrimSpace(sessionID) == "" {
		return ""
	}
	cleanKey := cleanSessionMediaKey(sessionID)
	if cleanKey == "" || cleanKey == "draft" {
		return ""
	}
	return filepath.Join(filepath.Clean(s.stateDir), "acp_sessions", cleanKey+".json")
}

func cloneACPSessionData(in persistedACPSessionData) persistedACPSessionData {
	out := persistedACPSessionData{
		SessionID:  in.SessionID,
		ThreadID:   in.ThreadID,
		TokenUsage: cloneTokenUsage(in.TokenUsage),
		TurnDiff:   in.TurnDiff,
	}
	if len(in.Turns) > 0 {
		out.Turns = make([]HydrateTurn, len(in.Turns))
		for i, t := range in.Turns {
			out.Turns[i] = cloneTurnForBudget(t)
		}
	}
	return out
}

func (s *Service) loadACPSessionData(sessionID string) persistedACPSessionData {
	p := s.acpSessionDataPath(sessionID)
	if p == "" {
		s.acpHistMu.Lock()
		mem, ok := s.acpMemHistory[sessionID]
		s.acpHistMu.Unlock()
		if ok {
			return cloneACPSessionData(mem)
		}
		return persistedACPSessionData{SessionID: sessionID}
	}
	info, statErr := os.Stat(p)
	s.acpHistMu.Lock()
	genBefore := s.acpHistSaveGen
	if statErr == nil {
		stamp := sessionDiskFileStamp{modTimeUnixNano: info.ModTime().UnixNano(), size: info.Size()}
		if cur, ok := s.acpMemHistoryStamp[sessionID]; ok && cur == stamp {
			if mem, hasMem := s.acpMemHistory[sessionID]; hasMem {
				s.acpHistMu.Unlock()
				return cloneACPSessionData(mem)
			}
		}
	} else if mem, hasMem := s.acpMemHistory[sessionID]; hasMem {
		s.acpHistMu.Unlock()
		return cloneACPSessionData(mem)
	}
	s.acpHistMu.Unlock()
	if statErr != nil {
		return persistedACPSessionData{SessionID: sessionID}
	}
	if raw, err := os.ReadFile(p); err == nil {
		var doc persistedACPSessionData
		if json.Unmarshal(raw, &doc) == nil {
			stamp := sessionDiskFileStamp{modTimeUnixNano: info.ModTime().UnixNano(), size: info.Size()}
			s.acpHistMu.Lock()
			if s.acpHistSaveGen == genBefore {
				if s.acpMemHistory == nil {
					s.acpMemHistory = make(map[string]persistedACPSessionData)
				}
				if s.acpMemHistoryStamp == nil {
					s.acpMemHistoryStamp = make(map[string]sessionDiskFileStamp)
				}
				if len(s.acpMemHistory) >= maxCachedSessionDiskHistories {
					if _, exists := s.acpMemHistory[sessionID]; !exists {
						for k := range s.acpMemHistory {
							delete(s.acpMemHistory, k)
							delete(s.acpMemHistoryStamp, k)
							break
						}
					}
				}
				s.acpMemHistory[sessionID] = cloneACPSessionData(doc)
				s.acpMemHistoryStamp[sessionID] = stamp
			}
			s.acpHistMu.Unlock()
			return doc
		}
	}
	s.acpHistMu.Lock()
	mem, ok := s.acpMemHistory[sessionID]
	s.acpHistMu.Unlock()
	if ok {
		return cloneACPSessionData(mem)
	}
	return persistedACPSessionData{SessionID: sessionID}
}

func (s *Service) saveACPSessionData(sessionID string, doc persistedACPSessionData) {
	doc.SessionID = sessionID
	s.acpHistMu.Lock()
	defer s.acpHistMu.Unlock()
	s.acpHistSaveGen++
	if s.acpMemHistory == nil {
		s.acpMemHistory = make(map[string]persistedACPSessionData)
	}
	p := s.acpSessionDataPath(sessionID)
	if p != "" && len(s.acpMemHistory) >= maxCachedSessionDiskHistories {
		if _, exists := s.acpMemHistory[sessionID]; !exists {
			for k := range s.acpMemHistory {
				delete(s.acpMemHistory, k)
				delete(s.acpMemHistoryStamp, k)
				break
			}
		}
	}
	s.acpMemHistory[sessionID] = cloneACPSessionData(doc)
	if p != "" {
		if raw, err := json.Marshal(doc); err == nil {
			if writeAtomicSecretFile(p, raw) == nil {
				if info, statErr := os.Stat(p); statErr == nil {
					if s.acpMemHistoryStamp == nil {
						s.acpMemHistoryStamp = make(map[string]sessionDiskFileStamp)
					}
					s.acpMemHistoryStamp[sessionID] = sessionDiskFileStamp{
						modTimeUnixNano: info.ModTime().UnixNano(),
						size:            info.Size(),
					}
					return
				}
			}
		}
		delete(s.acpMemHistoryStamp, sessionID)
	}
}

func (s *Service) deleteACPSessionHistory(sess Session) {
	s.acpHistMu.Lock()
	s.acpHistSaveGen++
	delete(s.acpMemHistory, sess.ID)
	delete(s.acpMemHistoryStamp, sess.ID)
	if p := s.acpSessionDataPath(sess.ID); p != "" {
		_ = os.Remove(p)
	}
	s.acpHistMu.Unlock()
}

func (s *Service) persistACPTurnSnapshot(sessionID string, sess Session, ev SessionEvent, userPrompt string) {
	if !s.isGenericACPSession(sess) {
		return
	}
	turnID := strings.TrimSpace(ev.TurnID)
	liveTurns, _ := s.overlayLiveStreamOnHydrate(sessionID, turnID, nil)

	var completedTurn *HydrateTurn
	for i := range liveTurns {
		if turnID == "" || liveTurns[i].TurnID == turnID {
			cp := cloneTurnForBudget(liveTurns[i])
			completedTurn = &cp
			break
		}
	}
	if completedTurn == nil && len(ev.TurnItems) > 0 {
		items := make([]TurnItem, len(ev.TurnItems))
		for i, it := range ev.TurnItems {
			items[i] = cloneTurnItem(it)
		}
		completedTurn = &HydrateTurn{
			TurnID: firstNonEmptyString(turnID, newID("turn")),
			Status: firstNonEmptyString(ev.Status, "completed"),
			Items:  items,
		}
	}
	if completedTurn == nil && strings.TrimSpace(userPrompt) == "" {
		return
	}
	if completedTurn == nil {
		completedTurn = &HydrateTurn{
			TurnID: firstNonEmptyString(turnID, newID("turn")),
			Status: firstNonEmptyString(ev.Status, "completed"),
		}
	}
	if strings.TrimSpace(ev.Status) != "" {
		completedTurn.Status = strings.TrimSpace(ev.Status)
	}
	if ev.DurationMs > 0 {
		completedTurn.DurationMs = ev.DurationMs
	}
	if completedTurn.CompletedAtMs <= 0 {
		completedTurn.CompletedAtMs = time.Now().UnixMilli()
	}
	hasUser := false
	for i := range completedTurn.Items {
		if completedTurn.Items[i].Kind == "user" {
			hasUser = true
			completedTurn.Items[i].Text = StripConversationContext(completedTurn.Items[i].Text, sess)
		}
	}
	if !hasUser && strings.TrimSpace(userPrompt) != "" {
		userItem := TurnItem{
			ID:          completedTurn.TurnID + "-user",
			Kind:        "user",
			Text:        StripConversationContext(userPrompt, sess),
			StartedAtMs: completedTurn.StartedAtMs,
			Status:      "completed",
		}
		completedTurn.Items = append([]TurnItem{userItem}, completedTurn.Items...)
	}

	doc := s.loadACPSessionData(sessionID)
	if tid := sess.ActiveNativeThreadID(); tid != "" {
		doc.ThreadID = tid
	}
	replaced := false
	for i, t := range doc.Turns {
		if t.TurnID == completedTurn.TurnID {
			doc.Turns[i] = cloneTurnForBudget(*completedTurn)
			replaced = true
			break
		}
	}
	if !replaced {
		doc.Turns = append(doc.Turns, cloneTurnForBudget(*completedTurn))
	}
	if usage := s.tokenUsageForSession(sessionID); usage != nil {
		doc.TokenUsage = cloneTokenUsage(usage)
	}
	if diff := s.sessionTurnDiff(sessionID); diff != "" {
		doc.TurnDiff = diff
	}
	s.saveACPSessionData(sessionID, doc)
}

func (s *Service) hydrateACPSession(ctx context.Context, sess Session) (HydrateResult, error) {
	_ = ctx
	sess.PendingCount = s.pendingCountForSession(sess.ID)
	hist := s.loadACPSessionData(sess.ID)
	turns := make([]HydrateTurn, len(hist.Turns))
	for i, t := range hist.Turns {
		turns[i] = cloneTurnForBudget(t)
	}
	turns, _ = s.overlayLiveStreamOnHydrate(sess.ID, s.activeTurn(sess.ID), turns)
	turns = s.overlayPersistedSchedulerEvents(sess.ID, turns)
	stripConversationContextFromTurns(turns, sess)

	usage := s.tokenUsageForSession(sess.ID)
	if usage == nil && hist.TokenUsage != nil {
		usage = cloneTokenUsage(hist.TokenUsage)
		s.seedTokenUsageIfAbsent(sess.ID, usage)
	}
	s.applySessionBackgroundState(&sess, s.backgroundTaskStateForSession(sess.ID))
	res := HydrateResult{
		Session:          sess,
		Turns:            turns,
		ActiveTurnID:     s.activeTurn(sess.ID),
		PendingRequests:  s.PendingRequests(sess.ID),
		AnsweredInputs:   s.answeredInputsForSession(sess.ID),
		QueuedTurns:      s.QueuedTurns(sess.ID),
		TokenUsage:       usage,
		TurnDiff:         firstNonEmptyString(s.sessionTurnDiff(sess.ID), hist.TurnDiff),
		Goal:             cloneGoal(sess.Schedulers.Goal),
		LastSeq:          s.SessionLastSeq(sess.ID),
	}
	res.PromptSuggestion = s.PromptSuggestionForHydrate(sess.ID, res)
	trimHydrateResultToBudget(&res, hydrateBudgetBytes)
	return res, nil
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
func (s *Service) enforceSessionInlineContextBudget(sess Session, sideContext string, budgetIn HandoffBudgetInput) string {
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
		var turns []HydrateTurn
		switch {
		case s.usesSharedAntigravityRuntime(sess):
			turns = s.loadAntigravitySessionData(sess.ID).Turns
		case s.isGenericACPSession(sess):
			turns = s.loadACPSessionData(sess.ID).Turns
		}
		if len(turns) > 0 {
			sourceID := firstNonEmptyString(sess.Lineage.ForkedFromID, sess.ID)
			if rebuilt := BuildPortableHistoryHandoff("full_thread_summary", sourceID, turns, budgetIn); strings.TrimSpace(rebuilt) != "" {
				return rebuilt
			}
		}
	}
	return EnforceInlineContextBudget(trimmed, budgetIn)
}

// forkACPSession aligns with T3 Code AcpAdapterV2.forkThread + ProviderTurnStartService:
// 1) Try native ACP `session/fork` when forking from session head and the ACP backend negotiated sessionCapabilities.fork.
// 2) If `session/fork` is not supported (ErrUnsupportedCapability), unavailable, fails, or forking mid-history,
//    automatically fall back to a fresh native session carrying a strictly budgeted portable history handoff.
func (s *Service) forkACPSession(ctx context.Context, sess Session, proj Project, opts ForkSessionOptions) (Session, IndexSnapshot, error) {
	effModel := firstNonEmptyString(opts.Model, sess.UserSelection.Model)
	effEffort := firstNonEmptyString(opts.ReasoningEffort, sess.UserSelection.Effort)
	effRuntime := NormalizeRuntimeMode(firstNonEmptyString(opts.RuntimeMode, sess.RuntimeMode))

	title := strings.TrimSpace(opts.Title)
	titleAuto := title == ""
	if titleAuto {
		title = forkPlaceholderTitle(sess.Title)
	}

	srcHist := s.loadACPSessionData(sess.ID)
	allTurns := srcHist.Turns
	if liveTurns, _ := s.overlayLiveStreamOnHydrate(sess.ID, "", allTurns); len(liveTurns) > len(allTurns) {
		allTurns = liveTurns
	}

	var forkedTurns []HydrateTurn
	limit := len(allTurns)
	if !opts.ExcludeTurns {
		if lastTurn := strings.TrimSpace(opts.LastTurnID); lastTurn != "" {
			for i, t := range allTurns {
				if t.TurnID == lastTurn {
					limit = i + 1
					break
				}
			}
		}
		forkedTurns = make([]HydrateTurn, limit)
		for i := 0; i < limit; i++ {
			forkedTurns[i] = cloneTurnForBudget(allTurns[i])
		}
	} else {
		limit = 0
	}

	isForkAtHead := strings.TrimSpace(opts.LastTurnID) == "" || limit == len(allTurns)
	// Match T3 Code ProviderTurnStartService.ts:1239: never invoke native session/fork on a busy source session.
	sourceBusy := sess.Status == "running" || s.isTurnActive(sess.ID) || s.hasBackgroundWorkForSession(sess.ID, time.Now())
	newNativeThreadID := ""
	srcNativeID := sess.ActiveNativeThreadID()
	if !opts.ExcludeTurns && srcNativeID != "" && isForkAtHead && !sourceBusy {
		newNativeThreadID = s.tryNativeACPFork(ctx, sess, proj, srcNativeID, effRuntime)
	}

	forked, snap, err := s.store.CreateForkedSession(sess, newNativeThreadID, title, effModel, effEffort, effRuntime, titleAuto)
	if err != nil {
		return Session{}, IndexSnapshot{}, err
	}
	if len(forkedTurns) > 0 {
		s.saveACPSessionData(forked.ID, persistedACPSessionData{
			SessionID: forked.ID,
			ThreadID:  newNativeThreadID,
			Turns:     forkedTurns,
		})
	}
	// When native ACP session/fork is unsupported or unavailable, carry strictly budgeted portable history
	// (matching T3 Code ProviderTurnStartService portableForkFallback + handoffBudget).
	if newNativeThreadID == "" && len(forkedTurns) > 0 {
		handoffCtx := BuildPortableHistoryHandoff(
			"full_thread_summary",
			sess.ID,
			forkedTurns,
			HandoffBudgetInput{
				TokenCap:           ResolveHandoffTokenCap(),
				ModelContextWindow: s.resolveSessionModelContextWindow(sess.ID),
			},
		)
		if strings.TrimSpace(handoffCtx) != "" {
			if updated, snap2, uErr := s.store.UpdateSession(forked.ID, func(st *Session) {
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
	s.notifyIndexChanged(snap)
	return forked, s.withPendingCounts(snap), nil
}

func (s *Service) tryNativeACPFork(ctx context.Context, sess Session, proj Project, srcNativeID, effRuntime string) string {
	// 1. Prefer the active live ProviderSession if alive (avoids spawning an extra ACP process).
	s.providerMu.Lock()
	managed := s.providerSessions[sess.ID]
	s.providerMu.Unlock()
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
	drv, ok := s.Driver(DriverACP)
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

func (s *Service) rollbackACPSession(ctx context.Context, sess Session, numTurns uint32) (HydrateResult, error) {
	if numTurns == 0 {
		numTurns = 1
	}
	hist := s.loadACPSessionData(sess.ID)
	if len(hist.Turns) == 0 {
		return s.hydrateACPSession(ctx, sess)
	}
	keep := len(hist.Turns) - int(numTurns)
	if keep < 0 {
		keep = 0
	}
	return s.applyACPRewind(ctx, sess, hist, keep)
}

func (s *Service) revertACPSession(ctx context.Context, sess Session, beforeTurnID string) (HydrateResult, error) {
	hist := s.loadACPSessionData(sess.ID)
	keep := -1
	for i, t := range hist.Turns {
		if t.TurnID == beforeTurnID {
			keep = i
			break
		}
	}
	if keep < 0 {
		return HydrateResult{}, errors.New("turn not found in ACP session history")
	}
	return s.applyACPRewind(ctx, sess, hist, keep)
}

func (s *Service) applyACPRewind(ctx context.Context, sess Session, hist persistedACPSessionData, keep int) (HydrateResult, error) {
	s.closeLiveProviderSession(sess.ID)
	s.firstMessages.invalidate(sess.ID)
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
	s.saveACPSessionData(sess.ID, hist)

	handoffCtx := BuildPortableHistoryHandoff(
		"rewind_history",
		sess.ID,
		hist.Turns,
		HandoffBudgetInput{
			TokenCap:           ResolveHandoffTokenCap(),
			ModelContextWindow: s.resolveSessionModelContextWindow(sess.ID),
		},
	)
	updated, snap, _, err := s.store.UpdateSessionAny(sess.ID, true, func(st *Session) bool {
		st.ClearActiveProviderThread()
		st.Status = "idle"
		st.TurnStartedAt = nil
		st.LastError = ""
		st.MessageCount = len(hist.Turns)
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
	s.emitEvent(SessionEvent{
		Type:      "thread_reverted",
		SessionID: sess.ID,
		ThreadID:  oldThreadID,
	})
	return s.hydrateACPSession(ctx, sess)
}
