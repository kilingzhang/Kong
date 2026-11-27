//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
	"maps"
	"slices"
	"strings"
	"time"
)

func (s *Service) resetAllRuntimeMaps() {
	s.turnRT.runtimeMu.Lock()
	s.turnRT.activeTurnBySession = make(map[string]string)
	s.turnRT.startingTurnBySession = make(map[string]*pendingTurnStart)
	s.turnRT.turnStartedAt = make(map[turnKey]time.Time)
	s.turnRT.thoughtStartedAt = make(map[itemKey]time.Time)
	s.turnRT.liveFileChanges = make(map[itemKey][]FileChangeMeta)
	s.turnRT.runningCompactions = make(map[turnKey][]string)
	s.turnRT.stepTimingBySession = make(map[string]*stepTimingState)
	s.turnRT.turnDiffBySession = make(map[string]string)
	s.turnRT.warningsBySession = make(map[string][]string)
	s.turnRT.dismissedWarnBySess = make(map[string]map[string]bool)
	s.turnRT.modelRerouteBySession = make(map[string]string)
	cancelJobs := s.takeAllPromptSamplesLocked(true)
	s.turnRT.runtimeMu.Unlock()
	s.tokens.tokenMu.Lock()
	s.tokens.speedBySession = make(map[string]*sessionSpeedTracker)
	s.tokens.tokenMu.Unlock()
	s.streams.itemMetaMu.Lock()
	s.streams.injectedDevItemsBySess = make(map[string][]json.RawMessage)
	s.streams.awaitingContextRestore = make(map[string]bool)
	s.streams.itemMetaMu.Unlock()
	s.resetAllStreamState()
	s.finishCancelPromptSamples(cancelJobs)
}

// itemStartsAtResponseEnd reports whether an item is created the moment the
// model response that requested it finishes streaming. Tool outputs are
// excluded on purpose: they appear after the tool has already run, so treating
// their start as the response end would count execution time as decode time.
func itemStartsAtResponseEnd(kind string) bool {
	switch kind {
	case "command", "file_change", "mcp_tool", "web_search", "collab", "image_gen", "sleep":
		return true
	default:
		return false
	}
}

// seedTokenUsageIfAbsent populates the in-memory token usage map from persisted session
// history on hydrate so subsequent turns preserve prior context window & cumulative totals.
func (s *Service) seedTokenUsageIfAbsent(sessionID string, usage *TokenUsageSnapshot) {
	if sessionID == "" || usage == nil {
		return
	}
	s.tokens.tokenMu.Lock()
	defer s.tokens.tokenMu.Unlock()
	if s.tokens.tokenUsageBySession == nil {
		s.tokens.tokenUsageBySession = make(map[string]TokenUsageSnapshot)
	}
	if _, exists := s.tokens.tokenUsageBySession[sessionID]; !exists {
		s.tokens.tokenUsageBySession[sessionID] = *cloneTokenUsage(usage)
	}
}

func (s *Service) activeTurn(sessionID string) string {
	s.turnRT.runtimeMu.Lock()
	defer s.turnRT.runtimeMu.Unlock()
	return s.turnRT.activeTurnBySession[sessionID]
}

func (s *Service) clearActiveTurn(sessionID string) string {
	s.turnRT.runtimeMu.Lock()
	tid := s.turnRT.activeTurnBySession[sessionID]
	delete(s.turnRT.activeTurnBySession, sessionID)
	delete(s.turnRT.startingTurnBySession, sessionID)
	for tk := range s.turnRT.turnStartedAt {
		if tk.sessionID == sessionID {
			delete(s.turnRT.turnStartedAt, tk)
		}
	}
	for ik := range s.turnRT.thoughtStartedAt {
		if ik.sessionID == sessionID {
			delete(s.turnRT.thoughtStartedAt, ik)
		}
	}
	for ik := range s.turnRT.liveFileChanges {
		if ik.sessionID == sessionID {
			delete(s.turnRT.liveFileChanges, ik)
		}
	}
	for tk := range s.turnRT.runningCompactions {
		if tk.sessionID == sessionID {
			delete(s.turnRT.runningCompactions, tk)
		}
	}
	cancelJob := s.invalidatePromptSuggestionLocked(sessionID, true)
	idle := len(s.turnRT.activeTurnBySession) == 0 && len(s.turnRT.startingTurnBySession) == 0
	s.turnRT.runtimeMu.Unlock()
	s.recordClearedResourceTurn(sessionID, tid)
	s.finishCancelPromptSample(cancelJob)
	if idle {
		s.maybeRecycleDeferredDaemonAsync()
	}
	return tid
}

func (s *Service) setLiveFileChanges(sessionID, turnID, itemID string, changes []FileChangeMeta) {
	if sessionID == "" || itemID == "" || len(changes) == 0 {
		return
	}
	copied := append([]FileChangeMeta(nil), changes...)
	s.turnRT.runtimeMu.Lock()
	if s.turnRT.liveFileChanges == nil {
		s.turnRT.liveFileChanges = make(map[itemKey][]FileChangeMeta)
	}
	s.turnRT.liveFileChanges[itemKey{sessionID: sessionID, turnID: turnID, itemID: itemID}] = copied
	s.turnRT.runtimeMu.Unlock()
}

func (s *Service) lookupLiveFileChanges(sessionID, turnID, itemID string) []FileChangeMeta {
	if sessionID == "" || itemID == "" {
		return nil
	}
	s.turnRT.runtimeMu.Lock()
	defer s.turnRT.runtimeMu.Unlock()
	if ch := s.turnRT.liveFileChanges[itemKey{sessionID: sessionID, turnID: turnID, itemID: itemID}]; len(ch) > 0 {
		return append([]FileChangeMeta(nil), ch...)
	}
	for ik, ch := range s.turnRT.liveFileChanges {
		if ik.sessionID == sessionID && ik.itemID == itemID && len(ch) > 0 {
			return append([]FileChangeMeta(nil), ch...)
		}
	}
	return nil
}

func (s *Service) deleteLiveFileChanges(sessionID, turnID, itemID string) {
	if sessionID == "" || itemID == "" {
		return
	}
	s.turnRT.runtimeMu.Lock()
	if turnID != "" {
		delete(s.turnRT.liveFileChanges, itemKey{sessionID: sessionID, turnID: turnID, itemID: itemID})
	} else {
		for ik := range s.turnRT.liveFileChanges {
			if ik.sessionID == sessionID && ik.itemID == itemID {
				delete(s.turnRT.liveFileChanges, ik)
			}
		}
	}
	s.turnRT.runtimeMu.Unlock()
}

func (s *Service) markThoughtStarted(sessionID, turnID, itemID string) {
	s.turnRT.runtimeMu.Lock()
	k := itemKey{sessionID: sessionID, turnID: turnID, itemID: itemID}
	if _, exists := s.turnRT.thoughtStartedAt[k]; !exists {
		s.turnRT.thoughtStartedAt[k] = time.Now()
	}
	s.turnRT.runtimeMu.Unlock()
}

func (s *Service) takeThoughtDurationMs(sessionID, turnID, itemID string) int64 {
	s.turnRT.runtimeMu.Lock()
	defer s.turnRT.runtimeMu.Unlock()
	k := itemKey{sessionID: sessionID, turnID: turnID, itemID: itemID}
	started, ok := s.turnRT.thoughtStartedAt[k]
	delete(s.turnRT.thoughtStartedAt, k)
	if !ok {
		return 0
	}
	if ms := time.Since(started).Milliseconds(); ms > 0 {
		return ms
	}
	return 1
}

// checkpointBackgroundWork records only session membership. Task counts, stalls, and
// wakeup timers belong to the live process. Serialize sampling with the write so an
// older event cannot overwrite a newer transition. Freeze before provider teardown.
func (s *Service) checkpointBackgroundWork(shuttingDown bool) {
	if s.db == nil {
		return
	}
	s.bgSearch.backgroundRecoveryMu.Lock()
	defer s.bgSearch.backgroundRecoveryMu.Unlock()
	if s.bgSearch.backgroundRecoveryFrozen {
		return
	}
	s.bgSearch.backgroundRecoveryFrozen = shuttingDown
	states := s.backgroundTaskStatesBySession()
	if err := s.store.setBackgroundSessionIDs(slices.Sorted(maps.Keys(states))); err != nil {
		s.diagEvent("agent", "background_recovery.persist_failed", map[string]any{"error": err.Error()})
	}
}

func (s *Service) notifyBackgroundWorkChanged() {
	s.checkpointBackgroundWork(false)
	s.notifyIndexChanged(s.store.BumpRuntimeRevisionSnapshot())
}

func (s *Service) notifyIndexChanged(snap IndexSnapshot) {
	if s.callbacks.onIndexChanged != nil {
		s.callbacks.onIndexChanged(s.withPendingCounts(snap))
	}
}

func (s *Service) emitEvent(ev SessionEvent) {
	if s.batcher != nil {
		s.batcher.EmitOrdered(ev)
		return
	}
	s.deliverSessionEvent(ev)
}

// diagEvent records a low-noise diagnostic record. It is a no-op unless a Diag
// sink is configured, so callers may invoke it freely from event handlers.
func (s *Service) diagEvent(category, event string, fields map[string]any) {
	if s == nil || s.diag == nil {
		return
	}
	s.diag(category, event, fields)
}

// diagTurnItemStats summarizes one turn's items without exposing any text: item
// kinds, whether a final assistant answer exists, and that answer's byte length.
// It also returns the last item kind so a missing answer is easy to spot.
func diagTurnItemStats(items []TurnItem) (kinds map[string]int, hasAnswer bool, answerLen int, lastKind string) {
	kinds = make(map[string]int)
	answerLen = -1
	for i := range items {
		it := &items[i]
		kind := it.Kind
		if kind == "" {
			kind = "unknown"
		}
		kinds[kind]++
		lastKind = kind
		if kind == "assistant" && it.Phase != "commentary" {
			hasAnswer = true
			answerLen = len(it.Text)
		}
	}
	return kinds, hasAnswer, answerLen, lastKind
}

// diagHydrateFields builds the record logged for each hydrate so an empty
// transcript can be explained from the diagnostics bundle alone.
func diagHydrateFields(sess Session, res HydrateResult, historyMode protocol.ThreadHistoryMode, ephemeral bool, rolloutPath string, elapsedMs int64) map[string]any {
	kinds := make(map[string]int)
	items := 0
	for i := range res.Turns {
		k, _, _, _ := diagTurnItemStats(res.Turns[i].Items)
		for key, v := range k {
			kinds[key] += v
		}
		items += len(res.Turns[i].Items)
	}
	fields := map[string]any{
		"session_id":   sess.ID,
		"thread_id":    sess.ActiveNativeThreadID(),
		"turns":        len(res.Turns),
		"items":        items,
		"item_kinds":   kinds,
		"active_turn":  res.ActiveTurnID,
		"status":       res.Session.Status,
		"history_mode": string(historyMode),
		"ephemeral":    ephemeral,
		"rollout":      rolloutPath != "",
		"truncated":    res.Truncated,
		"elapsed_ms":   elapsedMs,
	}
	if n := len(res.Turns); n > 0 {
		last := res.Turns[n-1]
		k, hasAnswer, answerLen, lastKind := diagTurnItemStats(last.Items)
		fields["last_turn_id"] = last.TurnID
		fields["last_turn_status"] = last.Status
		fields["last_turn_items"] = len(last.Items)
		fields["last_turn_item_kinds"] = k
		fields["last_turn_has_answer"] = hasAnswer
		fields["last_turn_last_kind"] = lastKind
		if hasAnswer {
			fields["last_turn_answer_len"] = answerLen
		}
	}
	return fields
}

func summarizeAccount(resp protocol.GetAccountResponse) AccountStatus {
	out := AccountStatus{
		RequiresOpenaiAuth: resp.RequiresOpenaiAuth,
	}
	if resp.Account == nil || resp.Account.Value == nil {
		return out
	}
	switch acc := resp.Account.Value.(type) {
	case *protocol.ChatgptAccount:
		out.SignedIn = true
		out.AuthMode = "chatgpt"
		if acc.Email != nil && *acc.Email != "" {
			out.AccountLabel = *acc.Email
		} else if acc.WorkspaceName != nil && *acc.WorkspaceName != "" {
			out.AccountLabel = *acc.WorkspaceName
		}
	case *protocol.ApiKeyAccount:
		out.SignedIn = true
		out.AuthMode = "apiKey"
	case *protocol.AmazonBedrockAccount:
		out.SignedIn = true
		out.AuthMode = "bedrock"
	case *protocol.GcpAccount:
		out.SignedIn = true
		out.AuthMode = "gcp"
	}
	return out
}

const codexModelsCacheConfigKey = "codex_models_cache"

type persistedCodexModelsCache struct {
	CodexPath     string        `json:"codex_path,omitempty"`
	ServerVersion string        `json:"server_version,omitempty"`
	Account       AccountStatus `json:"account,omitempty"`
	Models        []ModelOption `json:"models,omitempty"`
	UpdatedAt     int64         `json:"updated_at,omitempty"`
}

func (s *Service) initCodexModelsCache() {
	var cached persistedCodexModelsCache
	if !s.readConfigJSON(codexModelsCacheConfigKey, &cached) {
		return
	}
	s.codex.catalog.mu.Lock()
	if len(cached.Models) > 0 {
		s.codex.catalog.cachedModels = cloneModelOptions(cached.Models)
		s.codex.catalog.modelsLoaded = true
	}
	s.codex.catalog.cachedAccount = cached.Account
	s.codex.catalog.cachedBinPath = strings.TrimSpace(cached.CodexPath)
	s.codex.catalog.cachedVersion = strings.TrimSpace(cached.ServerVersion)
	s.codex.catalog.mu.Unlock()
}

func (s *Service) saveCodexModelsCacheLocked() {
	if len(s.codex.catalog.cachedModels) == 0 {
		return
	}
	doc := persistedCodexModelsCache{
		CodexPath:     s.codex.catalog.cachedBinPath,
		ServerVersion: s.codex.catalog.cachedVersion,
		Account:       s.codex.catalog.cachedAccount,
		Models:        cloneModelOptions(s.codex.catalog.cachedModels),
		UpdatedAt:     time.Now().UnixMilli(),
	}
	_ = s.writeConfigJSON(codexModelsCacheConfigKey, doc)
}

func (s *Service) recordCodexStatusCache(binPath, serverVer string, acct AccountStatus, models []ModelOption) {
	s.codex.catalog.mu.Lock()
	s.codex.catalog.cachedModels = cloneModelOptions(models)
	s.codex.catalog.modelsLoaded = true
	if strings.TrimSpace(binPath) != "" {
		s.codex.catalog.cachedBinPath = strings.TrimSpace(binPath)
	}
	if strings.TrimSpace(serverVer) != "" {
		s.codex.catalog.cachedVersion = strings.TrimSpace(serverVer)
	}
	s.codex.catalog.cachedAccount = acct
	s.saveCodexModelsCacheLocked()
	s.codex.catalog.mu.Unlock()
}

func (s *Service) maybeBroadcastCodexStatus(status DaemonStatus) {
	cb := s.codex.catalog.onStatusChange
	if cb == nil {
		return
	}
	fpBytes, err := json.Marshal(status)
	if err != nil {
		return
	}
	fp := string(fpBytes)
	s.codex.catalog.mu.Lock()
	if s.codex.catalog.lastBroadcast == fp {
		s.codex.catalog.mu.Unlock()
		return
	}
	s.codex.catalog.lastBroadcast = fp
	s.codex.catalog.mu.Unlock()
	cb(status)
}

func (s *Service) setCachedCodexModels(models []ModelOption) {
	s.codex.catalog.mu.Lock()
	s.codex.catalog.cachedModels = cloneModelOptions(models)
	s.codex.catalog.modelsLoaded = true
	s.saveCodexModelsCacheLocked()
	s.codex.catalog.mu.Unlock()
}

func (s *Service) clearCachedCodexModels() {
	s.codex.catalog.mu.Lock()
	s.codex.catalog.cachedModels = nil
	s.codex.catalog.modelsLoaded = false
	s.codex.catalog.mu.Unlock()
}

func (s *Service) agentModelSupportsFast(ctx context.Context, proc *appserver.Process, modelID string) bool {
	s.codex.catalog.mu.RLock()
	loaded := s.codex.catalog.modelsLoaded
	cached := s.codex.catalog.cachedModels
	if loaded {
		m, ok := FindModelOption(cached, modelID)
		s.codex.catalog.mu.RUnlock()
		if ok {
			return m.SupportsFast()
		}
		return true
	}
	s.codex.catalog.mu.RUnlock()

	if proc != nil && proc.Client != nil {
		listCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		models, err := listAllModels(listCtx, proc.Client)
		cancel()
		if err == nil {
			s.setCachedCodexModels(models)
			if m, ok := FindModelOption(models, modelID); ok {
				return m.SupportsFast()
			}
		}
	}
	return true
}

func listAllModels(ctx context.Context, client *protocol.Client) ([]ModelOption, error) {
	var all []ModelOption
	var cursor *string
	for page := 0; page < maxModelListPages; page++ {
		resp, err := client.Model.List(ctx, protocol.ModelListParams{
			Cursor: cursor,
		})
		if err != nil {
			return all, err
		}
		for _, m := range resp.Data {
			if m.Hidden {
				continue
			}
			opt := ModelOption{
				ID:                     m.ID,
				Model:                  m.Model,
				DisplayName:            m.DisplayName,
				IsDefault:              m.IsDefault,
				DefaultReasoningEffort: string(m.DefaultReasoningEffort),
			}
			for _, re := range m.SupportedReasoningEfforts {
				opt.SupportedEfforts = append(opt.SupportedEfforts, string(re.ReasoningEffort))
			}
			if m.InputModalities == nil {
				opt.InputModalities = []string{string(protocol.InputModalityText), string(protocol.InputModalityImage)}
			} else {
				opt.InputModalities = make([]string, len(m.InputModalities))
				for i, mod := range m.InputModalities {
					opt.InputModalities[i] = string(mod)
				}
			}
			if m.ServiceTiers != nil || m.AdditionalSpeedTiers != nil {
				seenTiers := make(map[string]bool, len(m.ServiceTiers)+len(m.AdditionalSpeedTiers))
				tiers := make([]string, 0, len(m.ServiceTiers)+len(m.AdditionalSpeedTiers))
				for _, st := range m.ServiceTiers {
					id := strings.ToLower(strings.TrimSpace(st.ID))
					if id != "" && !seenTiers[id] {
						seenTiers[id] = true
						tiers = append(tiers, id)
					}
				}
				for _, raw := range m.AdditionalSpeedTiers {
					id := strings.ToLower(strings.TrimSpace(raw))
					if id != "" && !seenTiers[id] {
						seenTiers[id] = true
						tiers = append(tiers, id)
					}
				}
				opt.ServiceTiers = tiers
			}
			all = append(all, opt)
		}
		if resp.NextCursor == nil || *resp.NextCursor == "" {
			break
		}
		cursor = resp.NextCursor
	}
	return all, nil
}

func (s *Service) enrichHydratedTurns(sessionID, threadID string, rawTurns []protocol.Turn, turns []HydrateTurn) {
	if len(rawTurns) == 0 || len(turns) == 0 {
		return
	}
	rawByTurnAndID := make(map[string]protocol.ThreadItem)
	for _, rt := range rawTurns {
		for _, wrapped := range rt.Items {
			if wrapped.Value == nil {
				continue
			}
			if id := threadItemID(wrapped.Value); id != "" {
				rawByTurnAndID[streamItemMapKey(rt.ID, id)] = wrapped.Value
			}
		}
	}
	for i := range turns {
		tid := turns[i].TurnID
		for j := range turns[i].Items {
			it := &turns[i].Items[j]
			if raw, ok := rawByTurnAndID[streamItemMapKey(tid, it.ID)]; ok {
				s.enrichSessionThreadItem(sessionID, threadID, raw, it)
			}
		}
	}
}

func convertTurns(turns []protocol.Turn) []HydrateTurn {
	return convertTurnsWithLimits(turns, maxHydrateItemTextBytes, maxItemOutputBytes)
}
