//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
)

// DynamicToolHandler handles a server->client OnDynamicToolCall request programmatically.
type DynamicToolHandler func(ctx context.Context, params protocol.DynamicToolCallParams) (protocol.DynamicToolCallResponse, error)

// AuthTokensRefreshHandler supplies fresh ChatGPT OAuth tokens when requested by Codex.
type AuthTokensRefreshHandler func(ctx context.Context, params protocol.ChatgptAuthTokensRefreshParams) (protocol.ChatgptAuthTokensRefreshResponse, error)

// AttestationHandler supplies a client attestation token when requested by Codex.
type AttestationHandler func(ctx context.Context) (string, error)

func (s *Service) handleDynamicToolCall(ctx context.Context, params protocol.DynamicToolCallParams) (protocol.DynamicToolCallResponse, error) {
	s.hooks.hookMu.RLock()
	handler := s.hooks.dynamicTools[strings.TrimSpace(params.Tool)]
	s.hooks.hookMu.RUnlock()
	if handler != nil {
		resp, err := handler(ctx, params)
		if resp.ContentItems == nil {
			resp.ContentItems = []protocol.DynamicToolCallOutputContentItemWrapper{}
		}
		return resp, err
	}

	declinedResp := protocol.DynamicToolCallResponse{
		Success:      false,
		ContentItems: []protocol.DynamicToolCallOutputContentItemWrapper{},
	}
	sess, _, subagent, ok := s.resolveApprovalOwnerByThreadID(params.ThreadID)
	if !ok {
		return declinedResp, nil
	}

	toolName := strings.TrimSpace(params.Tool)
	rawArgs := json.RawMessage(nil)
	if params.Arguments != nil {
		if b, mErr := json.Marshal(params.Arguments); mErr == nil {
			rawArgs = b
		}
	}

	// Codex RegisterDynamicTool fast path: route built-in scheduling control tools directly to MCPGateway.
	if gw := s.Gateway(); gw != nil && !allSchedulersNil(&sess) && isBuiltInControlToolName(toolName) {
		resJSON, callErr := gw.CallTool(ctx, sess.ID, toolName, rawArgs)
		if callErr != nil {
			return protocol.DynamicToolCallResponse{
				Success: false,
				ContentItems: []protocol.DynamicToolCallOutputContentItemWrapper{
					{Value: &protocol.InputTextDynamicToolCallOutputContentItem{Text: callErr.Error()}},
				},
			}, nil
		}
		items := []protocol.DynamicToolCallOutputContentItemWrapper{}
		if len(resJSON) > 0 {
			items = append(items, protocol.DynamicToolCallOutputContentItemWrapper{
				Value: &protocol.InputTextDynamicToolCallOutputContentItem{Text: string(resJSON)},
			})
		}
		return protocol.DynamicToolCallResponse{
			Success:      true,
			ContentItems: items,
		}, nil
	}

	if dec, aErr := s.evaluateSchedulerApproval(ctx, sess, ApprovalRequest{
		TurnID:        s.resolveTurnIDForThread(sess, params.ThreadID, params.TurnID),
		ItemID:        params.CallID,
		Kind:          PendingRequestDynamicToolCall,
		ToolName:      toolName,
		ToolNamespace: derefString(params.Namespace),
		Arguments:     rawArgs,
	}); aErr == nil {
		if dec.Action == ApprovalDeny {
			items := []protocol.DynamicToolCallOutputContentItemWrapper{}
			if strings.TrimSpace(dec.Reason) != "" {
				items = append(items, protocol.DynamicToolCallOutputContentItemWrapper{
					Value: &protocol.InputTextDynamicToolCallOutputContentItem{Text: dec.Reason},
				})
			}
			return protocol.DynamicToolCallResponse{
				Success:      false,
				ContentItems: items,
			}, nil
		}
	}

	req := PendingRequest{
		Kind:          PendingRequestDynamicToolCall,
		SessionID:     sess.ID,
		ThreadID:      params.ThreadID,
		TurnID:        s.resolveTurnIDForThread(sess, params.ThreadID, params.TurnID),
		ItemID:        params.CallID,
		ToolName:      params.Tool,
		ToolNamespace: derefString(params.Namespace),
		ToolArguments: formatToolArgumentsJSON(params.Arguments),
	}
	applySubagentAttribution(&req, subagent)

	rawResp, err := s.waitPendingRequest(ctx, req, declinedResp, func(decision RequestDecision) (any, string, error) {
		switch strings.TrimSpace(decision.Action) {
		case "accept":
			outText := ""
			if vals := decision.Answers["output"]; len(vals) > 0 {
				outText = strings.Join(vals, "\n")
			} else if vals := decision.Answers["text"]; len(vals) > 0 {
				outText = strings.Join(vals, "\n")
			}
			items := []protocol.DynamicToolCallOutputContentItemWrapper{}
			if strings.TrimSpace(outText) != "" {
				items = append(items, protocol.DynamicToolCallOutputContentItemWrapper{
					Value: &protocol.InputTextDynamicToolCallOutputContentItem{Text: outText},
				})
			}
			return protocol.DynamicToolCallResponse{
				Success:      true,
				ContentItems: items,
			}, "accepted", nil
		case "decline", "cancel":
			outcome := "declined"
			if strings.TrimSpace(decision.Action) == "cancel" {
				outcome = "cancelled"
			}
			return declinedResp, outcome, nil
		default:
			return nil, "", fmt.Errorf("invalid dynamic tool decision action %q", decision.Action)
		}
	})
	if err != nil {
		return declinedResp, err
	}
	resp, ok := rawResp.(protocol.DynamicToolCallResponse)
	if !ok {
		return declinedResp, nil
	}
	if resp.ContentItems == nil {
		resp.ContentItems = []protocol.DynamicToolCallOutputContentItemWrapper{}
	}
	return resp, nil
}

func (s *Service) handleChatgptAuthTokensRefresh(ctx context.Context, params protocol.ChatgptAuthTokensRefreshParams) (protocol.ChatgptAuthTokensRefreshResponse, error) {
	s.hooks.hookMu.RLock()
	fn := s.hooks.authRefreshHandler
	s.hooks.hookMu.RUnlock()
	if fn == nil {
		return protocol.ChatgptAuthTokensRefreshResponse{}, errors.New("chatgpt auth token refresh not configured")
	}
	return fn(ctx, params)
}

func (s *Service) handleAttestationGenerate(ctx context.Context, _ protocol.AttestationGenerateParams) (protocol.AttestationGenerateResponse, error) {
	s.hooks.hookMu.RLock()
	fn := s.hooks.attestationHandler
	s.hooks.hookMu.RUnlock()
	if fn == nil {
		return protocol.AttestationGenerateResponse{}, errors.New("client attestation provider not configured")
	}
	tok, err := fn(ctx)
	if err != nil {
		return protocol.AttestationGenerateResponse{}, err
	}
	return protocol.AttestationGenerateResponse{Token: tok}, nil
}

func (s *Service) unmarkThreadLoaded(threadID string) {
	if threadID == "" {
		return
	}
	s.codex.proc.mu.Lock()
	delete(s.codex.proc.loadedThreads, threadID)
	s.codex.proc.mu.Unlock()
}

func (s *Service) setSessionTurnDiff(sessionID, diff string) (string, bool) {
	if sessionID == "" {
		return "", false
	}
	capped := truncateHeadTailUTF8Bytes(diff, maxTurnDiffBytes)
	s.turnRT.runtimeMu.Lock()
	defer s.turnRT.runtimeMu.Unlock()
	if s.turnRT.turnDiffBySession == nil {
		s.turnRT.turnDiffBySession = make(map[string]string)
	}
	if s.turnRT.turnDiffBySession[sessionID] == capped {
		return capped, false
	}
	if capped == "" {
		delete(s.turnRT.turnDiffBySession, sessionID)
	} else {
		s.turnRT.turnDiffBySession[sessionID] = capped
	}
	return capped, true
}

func (s *Service) sessionTurnDiff(sessionID string) string {
	s.turnRT.runtimeMu.Lock()
	defer s.turnRT.runtimeMu.Unlock()
	return s.turnRT.turnDiffBySession[sessionID]
}

// TurnDiffForSession returns the latest recorded cumulative diff for sessionID.
func (s *Service) TurnDiffForSession(sessionID string) string {
	return s.sessionTurnDiff(sessionID)
}

func (s *Service) clearSessionTurnDiff(sessionID string) {
	s.turnRT.runtimeMu.Lock()
	delete(s.turnRT.turnDiffBySession, sessionID)
	s.turnRT.runtimeMu.Unlock()
}

func isExpectedOrchestratorModelResumeWarning(msg string) bool {
	low := strings.ToLower(strings.TrimSpace(msg))
	return strings.Contains(low, "this session was recorded with model") &&
		strings.Contains(low, "but is resuming with")
}

func (s *Service) appendSessionWarning(sessionID, msg string) bool {
	clean := strings.TrimSpace(msg)
	if sessionID == "" || clean == "" {
		return false
	}
	if isExpectedOrchestratorModelResumeWarning(clean) && s.store != nil {
		if sess, _, ok := s.store.FindSession(sessionID); ok &&
			sess.Schedulers.Orchestrator != nil && sess.Schedulers.Orchestrator.Enabled {
			return false
		}
	}
	key := sessionWarningKey(clean)
	s.turnRT.runtimeMu.Lock()
	defer s.turnRT.runtimeMu.Unlock()
	if s.turnRT.warningsBySession == nil {
		s.turnRT.warningsBySession = make(map[string][]string)
	}
	if s.dismissedWarnings[key] || s.turnRT.dismissedWarnBySess[sessionID][key] {
		return false
	}
	list := s.turnRT.warningsBySession[sessionID]
	for _, existing := range list {
		if sessionWarningKey(existing) == key {
			return false
		}
	}
	list = append(list, clean)
	if len(list) > 8 {
		list = list[len(list)-8:]
	}
	s.turnRT.warningsBySession[sessionID] = list
	return true
}

// persistentWarningKey reports whether dismissing this warning should apply to
// every session and survive restarts. Only stable configuration advisories
// belong here; transient provider and guardian warnings must be able to
// surface again in later work.
func persistentWarningKey(key string) bool {
	return key == "codex.project_doc_max_bytes"
}

// DismissSessionWarning removes a warning class from the session. Stable
// configuration advisories are persisted and removed from every session;
// transient warnings stay hidden only for this session. Hydration returns the
// service's warning list to every connected client, so a frontend-only
// dismissal would come back on the next hydrate.
func (s *Service) DismissSessionWarning(sessionID, msg string) bool {
	sessionID = strings.TrimSpace(sessionID)
	clean := strings.TrimSpace(msg)
	if sessionID == "" || clean == "" {
		return false
	}
	key := sessionWarningKey(clean)
	persistent := persistentWarningKey(key)
	if persistent && s.store != nil {
		if _, err := s.store.AddDismissedWarning(key); err != nil {
			s.diagEvent("agent", "warnings.dismiss_persist_error", map[string]any{
				"key":   key,
				"error": err.Error(),
			})
		}
	}
	s.turnRT.runtimeMu.Lock()
	if s.dismissedWarnings == nil {
		s.dismissedWarnings = make(map[string]bool)
	}
	if s.turnRT.dismissedWarnBySess == nil {
		s.turnRT.dismissedWarnBySess = make(map[string]map[string]bool)
	}
	if s.turnRT.dismissedWarnBySess[sessionID] == nil {
		s.turnRT.dismissedWarnBySess[sessionID] = make(map[string]bool)
	}
	s.turnRT.dismissedWarnBySess[sessionID][key] = true
	if persistent {
		s.dismissedWarnings[key] = true
	}
	affected := make(map[string]bool)
	if persistent {
		for sid, list := range s.turnRT.warningsBySession {
			kept := make([]string, 0, len(list))
			for _, existing := range list {
				if sessionWarningKey(existing) == key {
					affected[sid] = true
					continue
				}
				kept = append(kept, existing)
			}
			if len(kept) == 0 {
				delete(s.turnRT.warningsBySession, sid)
			} else {
				s.turnRT.warningsBySession[sid] = kept
			}
		}
	} else {
		list := s.turnRT.warningsBySession[sessionID]
		kept := make([]string, 0, len(list))
		for _, existing := range list {
			if sessionWarningKey(existing) == key {
				continue
			}
			kept = append(kept, existing)
		}
		if len(kept) == 0 {
			delete(s.turnRT.warningsBySession, sessionID)
		} else {
			s.turnRT.warningsBySession[sessionID] = kept
		}
	}
	s.turnRT.runtimeMu.Unlock()

	affected[sessionID] = true
	for sid := range affected {
		threadID := ""
		if s.store != nil {
			if sess, _, ok := s.store.FindSessionAny(sid); ok {
				threadID = sess.ActiveNativeThreadID()
			}
		}
		s.emitEvent(SessionEvent{
			Type:       "warning_dismissed",
			SessionID:  sid,
			ThreadID:   threadID,
			Text:       clean,
			WarningKey: key,
		})
	}
	return true
}

func (s *Service) sessionWarnings(sessionID string) []string {
	s.turnRT.runtimeMu.Lock()
	defer s.turnRT.runtimeMu.Unlock()
	src := s.turnRT.warningsBySession[sessionID]
	if len(src) == 0 {
		return nil
	}
	return append([]string(nil), src...)
}

// WarningsForSession returns a copy of active non-dismissed session warnings.
func (s *Service) WarningsForSession(sessionID string) []string {
	return s.sessionWarnings(sessionID)
}

func (s *Service) clearSessionWarnings(sessionID string) {
	s.turnRT.runtimeMu.Lock()
	delete(s.turnRT.warningsBySession, sessionID)
	delete(s.turnRT.dismissedWarnBySess, sessionID)
	s.turnRT.runtimeMu.Unlock()
}

func (s *Service) setSessionModelReroute(sessionID, desc string) bool {
	clean := strings.TrimSpace(desc)
	if sessionID == "" || clean == "" {
		return false
	}
	s.turnRT.runtimeMu.Lock()
	defer s.turnRT.runtimeMu.Unlock()
	if s.turnRT.modelRerouteBySession == nil {
		s.turnRT.modelRerouteBySession = make(map[string]string)
	}
	if s.turnRT.modelRerouteBySession[sessionID] == clean {
		return false
	}
	s.turnRT.modelRerouteBySession[sessionID] = clean
	return true
}

func (s *Service) sessionModelReroute(sessionID string) string {
	s.turnRT.runtimeMu.Lock()
	defer s.turnRT.runtimeMu.Unlock()
	return s.turnRT.modelRerouteBySession[sessionID]
}

// ModelRerouteForSession returns any active model reroute description for sessionID.
func (s *Service) ModelRerouteForSession(sessionID string) string {
	return s.sessionModelReroute(sessionID)
}

func (s *Service) clearSessionExtraRuntime(sessionID string) {
	if sessionID == "" {
		return
	}
	var cancelJob cancelPromptSampleJob
	s.turnRT.runtimeMu.Lock()
	delete(s.turnRT.turnDiffBySession, sessionID)
	delete(s.turnRT.warningsBySession, sessionID)
	delete(s.turnRT.dismissedWarnBySess, sessionID)
	delete(s.turnRT.modelRerouteBySession, sessionID)
	cancelJob = s.invalidatePromptSuggestionLocked(sessionID, true)
	s.turnRT.runtimeMu.Unlock()
	s.finishCancelPromptSample(cancelJob)
	s.clearSessionQueue(sessionID)
}

func (s *Service) hydratePaginatedTurnsWithPrev(ctx context.Context, proc *appserver.Process, threadID string) ([]protocol.Turn, bool, string) {
	turns, truncated, prevTurnID, _ := s.hydratePaginatedTurnsWithKnown(ctx, proc, threadID, nil)
	return turns, truncated, prevTurnID
}

// matchPaginatedKnownTurnPrefix checks whether the oldest turns in newestFirst
// match a contiguous chronological slice of settled client-cached turns without
// any rolled-back trailing turns in known. It returns the number of oldest turns
// whose thread/items/list RPCs can be skipped safely.
func matchPaginatedKnownTurnPrefix(newestFirst []protocol.Turn, known []KnownTurnFingerprint) int {
	n := len(newestFirst)
	if n == 0 || len(known) == 0 {
		return 0
	}
	oldestID := strings.TrimSpace(newestFirst[n-1].ID)
	if oldestID == "" {
		return 0
	}
	startIdx := -1
	for i := range known {
		if strings.TrimSpace(known[i].TurnID) == oldestID {
			startIdx = i
			break
		}
	}
	if startIdx < 0 {
		return 0
	}
	matched := 0
	for c := 0; c < n && startIdx+c < len(known); c++ {
		st := newestFirst[n-1-c]
		kt := known[startIdx+c]
		if strings.TrimSpace(st.ID) == "" || st.ID != kt.TurnID || kt.ItemCount <= 0 {
			break
		}
		status := strings.TrimSpace(string(st.Status))
		if !isSettledTurnStatus(status) || !strings.EqualFold(status, strings.TrimSpace(kt.Status)) {
			break
		}
		matched++
	}
	if matched == 0 {
		return 0
	}
	// If the client cached additional turns after the server's newest turn (for
	// example after rollback/revert), do not skip so the client receives the full
	// authoritative window and discards rolled-back turns cleanly.
	if matched == n && startIdx+matched < len(known) {
		return 0
	}
	return matched
}

func (s *Service) hydratePaginatedTurnsWithKnown(ctx context.Context, proc *appserver.Process, threadID string, known []KnownTurnFingerprint) ([]protocol.Turn, bool, string, int) {
	const (
		pageLimit   = uint32(50)
		maxPages    = 20
		maxTurns    = 50
		fetchBudget = hydrateBudgetBytes * 2
		itemWaveMax = 4
	)
	desc := protocol.SortDirectionDesc
	notLoaded := protocol.TurnItemsViewNotLoaded
	newestFirst := make([]protocol.Turn, 0, pageLimit)
	var cursor *string
	exhausted := false
	stopped := false
	for page := 0; page < maxPages && len(newestFirst) < maxTurns; page++ {
		limit := pageLimit
		if remaining := maxTurns - len(newestFirst); remaining < int(limit) {
			limit = uint32(remaining)
		}
		resp, err := proc.Client.Thread.TurnsList(ctx, protocol.ThreadTurnsListParams{
			ThreadID:      threadID,
			Cursor:        cursor,
			ItemsView:     &notLoaded,
			Limit:         protocol.Ptr(limit),
			SortDirection: &desc,
		})
		if err != nil {
			break
		}
		for _, t := range resp.Data {
			if len(newestFirst) >= maxTurns {
				stopped = true
				break
			}
			newestFirst = append(newestFirst, t)
		}
		if stopped {
			break
		}
		if resp.NextCursor == nil || *resp.NextCursor == "" {
			exhausted = true
			break
		}
		cursor = resp.NextCursor
	}
	if len(newestFirst) == 0 {
		return nil, false, "", 0
	}
	truncated := !exhausted || stopped

	matchedKnown := matchPaginatedKnownTurnPrefix(newestFirst, known)
	loadLimit := len(newestFirst) - matchedKnown
	if matchedKnown > 0 && loadLimit == 0 {
		// Every turn in the authoritative window is already settled in the client
		// cache: skip all thread/items/list RPCs completely.
		return nil, truncated, newestFirst[0].ID, matchedKnown
	}

	// Items are not embedded in paginated turn pages. Fetch remaining turns
	// newest-first in small concurrent waves until the initial hydrate budget is
	// covered; older candidates are dropped and remain available via paging.
	kept := 0
	fetchedBytes := 0
	for waveStart := 0; waveStart < loadLimit; waveStart += itemWaveMax {
		waveEnd := min(waveStart+itemWaveMax, loadLimit)
		var wg sync.WaitGroup
		for i := waveStart; i < waveEnd; i++ {
			turn := &newestFirst[i]
			if turn.ItemsView != protocol.TurnItemsViewFull &&
				(turn.ItemsView != "" || len(turn.Items) == 0) {
				if waveEnd-waveStart == 1 {
					turn.Items = s.loadThreadTurnItems(ctx, proc, threadID, turn.ID)
				} else {
					wg.Add(1)
					go func(dst *protocol.Turn) {
						defer wg.Done()
						dst.Items = s.loadThreadTurnItems(ctx, proc, threadID, dst.ID)
					}(turn)
				}
			}
		}
		wg.Wait()

		budgetHit := false
		for i := waveStart; i < waveEnd; i++ {
			turn := &newestFirst[i]
			kept = i + 1
			if b, err := json.Marshal(turn); err == nil {
				fetchedBytes += len(b)
			} else {
				fetchedBytes += 4096
			}
			if fetchedBytes >= fetchBudget {
				budgetHit = true
				break
			}
		}
		if budgetHit {
			break
		}
	}
	prevTurnID := ""
	incrementalPrefix := 0
	if matchedKnown > 0 && kept == loadLimit {
		prevTurnID = newestFirst[loadLimit].ID
		incrementalPrefix = matchedKnown
	} else if kept < len(newestFirst) {
		truncated = true
		prevTurnID = newestFirst[kept].ID
	}
	turns := make([]protocol.Turn, kept)
	for i := 0; i < kept; i++ {
		turns[kept-1-i] = newestFirst[i]
	}
	return turns, truncated, prevTurnID, incrementalPrefix
}
