//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
)

// DynamicToolHandler handles a server->client OnDynamicToolCall request programmatically.
type DynamicToolHandler func(ctx context.Context, params protocol.DynamicToolCallParams) (protocol.DynamicToolCallResponse, error)

// AuthTokensRefreshHandler supplies fresh ChatGPT OAuth tokens when requested by Codex.
type AuthTokensRefreshHandler func(ctx context.Context, params protocol.ChatgptAuthTokensRefreshParams) (protocol.ChatgptAuthTokensRefreshResponse, error)

// AttestationHandler supplies a client attestation token when requested by Codex.
type AttestationHandler func(ctx context.Context) (string, error)

// RegisterDynamicTool registers a programmatic handler for a named dynamic tool call.
func (s *Service) RegisterDynamicTool(name string, fn DynamicToolHandler) {
	clean := strings.TrimSpace(name)
	if clean == "" {
		return
	}
	s.hookMu.Lock()
	if s.dynamicTools == nil {
		s.dynamicTools = make(map[string]DynamicToolHandler)
	}
	if fn == nil {
		delete(s.dynamicTools, clean)
	} else {
		s.dynamicTools[clean] = fn
	}
	s.hookMu.Unlock()
}

// SetAuthTokensRefreshHandler registers the callback for OnChatgptAuthTokensRefresh.
func (s *Service) SetAuthTokensRefreshHandler(fn AuthTokensRefreshHandler) {
	s.hookMu.Lock()
	s.authRefreshHandler = fn
	s.hookMu.Unlock()
}

// SetAttestationHandler registers the callback for OnAttestationGenerate.
func (s *Service) SetAttestationHandler(fn AttestationHandler) {
	s.hookMu.Lock()
	s.attestationHandler = fn
	s.hookMu.Unlock()
}

func (s *Service) handleDynamicToolCall(ctx context.Context, params protocol.DynamicToolCallParams) (protocol.DynamicToolCallResponse, error) {
	s.hookMu.RLock()
	handler := s.dynamicTools[strings.TrimSpace(params.Tool)]
	s.hookMu.RUnlock()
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
	s.hookMu.RLock()
	fn := s.authRefreshHandler
	s.hookMu.RUnlock()
	if fn == nil {
		return protocol.ChatgptAuthTokensRefreshResponse{}, errors.New("chatgpt auth token refresh not configured")
	}
	return fn(ctx, params)
}

func (s *Service) handleAttestationGenerate(ctx context.Context, _ protocol.AttestationGenerateParams) (protocol.AttestationGenerateResponse, error) {
	s.hookMu.RLock()
	fn := s.attestationHandler
	s.hookMu.RUnlock()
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
	s.procMu.Lock()
	delete(s.loadedThreads, threadID)
	s.procMu.Unlock()
}

func (s *Service) setSessionTurnDiff(sessionID, diff string) (string, bool) {
	if sessionID == "" {
		return "", false
	}
	capped := truncateHeadTailUTF8Bytes(diff, maxTurnDiffBytes)
	s.runtimeMu.Lock()
	defer s.runtimeMu.Unlock()
	if s.turnDiffBySession == nil {
		s.turnDiffBySession = make(map[string]string)
	}
	if s.turnDiffBySession[sessionID] == capped {
		return capped, false
	}
	if capped == "" {
		delete(s.turnDiffBySession, sessionID)
	} else {
		s.turnDiffBySession[sessionID] = capped
	}
	return capped, true
}

func (s *Service) sessionTurnDiff(sessionID string) string {
	s.runtimeMu.Lock()
	defer s.runtimeMu.Unlock()
	return s.turnDiffBySession[sessionID]
}

func (s *Service) clearSessionTurnDiff(sessionID string) {
	s.runtimeMu.Lock()
	delete(s.turnDiffBySession, sessionID)
	s.runtimeMu.Unlock()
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
	s.runtimeMu.Lock()
	defer s.runtimeMu.Unlock()
	if s.warningsBySession == nil {
		s.warningsBySession = make(map[string][]string)
	}
	if s.dismissedWarnings[key] || s.dismissedWarnBySess[sessionID][key] {
		return false
	}
	list := s.warningsBySession[sessionID]
	for _, existing := range list {
		if sessionWarningKey(existing) == key {
			return false
		}
	}
	list = append(list, clean)
	if len(list) > 8 {
		list = list[len(list)-8:]
	}
	s.warningsBySession[sessionID] = list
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
	s.runtimeMu.Lock()
	if s.dismissedWarnings == nil {
		s.dismissedWarnings = make(map[string]bool)
	}
	if s.dismissedWarnBySess == nil {
		s.dismissedWarnBySess = make(map[string]map[string]bool)
	}
	if s.dismissedWarnBySess[sessionID] == nil {
		s.dismissedWarnBySess[sessionID] = make(map[string]bool)
	}
	s.dismissedWarnBySess[sessionID][key] = true
	if persistent {
		s.dismissedWarnings[key] = true
	}
	affected := make(map[string]bool)
	if persistent {
		for sid, list := range s.warningsBySession {
			kept := make([]string, 0, len(list))
			for _, existing := range list {
				if sessionWarningKey(existing) == key {
					affected[sid] = true
					continue
				}
				kept = append(kept, existing)
			}
			if len(kept) == 0 {
				delete(s.warningsBySession, sid)
			} else {
				s.warningsBySession[sid] = kept
			}
		}
	} else {
		list := s.warningsBySession[sessionID]
		kept := make([]string, 0, len(list))
		for _, existing := range list {
			if sessionWarningKey(existing) == key {
				continue
			}
			kept = append(kept, existing)
		}
		if len(kept) == 0 {
			delete(s.warningsBySession, sessionID)
		} else {
			s.warningsBySession[sessionID] = kept
		}
	}
	s.runtimeMu.Unlock()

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
	s.runtimeMu.Lock()
	defer s.runtimeMu.Unlock()
	src := s.warningsBySession[sessionID]
	if len(src) == 0 {
		return nil
	}
	return append([]string(nil), src...)
}

func (s *Service) clearSessionWarnings(sessionID string) {
	s.runtimeMu.Lock()
	delete(s.warningsBySession, sessionID)
	delete(s.dismissedWarnBySess, sessionID)
	s.runtimeMu.Unlock()
}

func (s *Service) setSessionModelReroute(sessionID, desc string) bool {
	clean := strings.TrimSpace(desc)
	if sessionID == "" || clean == "" {
		return false
	}
	s.runtimeMu.Lock()
	defer s.runtimeMu.Unlock()
	if s.modelRerouteBySession == nil {
		s.modelRerouteBySession = make(map[string]string)
	}
	if s.modelRerouteBySession[sessionID] == clean {
		return false
	}
	s.modelRerouteBySession[sessionID] = clean
	return true
}

func (s *Service) sessionModelReroute(sessionID string) string {
	s.runtimeMu.Lock()
	defer s.runtimeMu.Unlock()
	return s.modelRerouteBySession[sessionID]
}

func (s *Service) clearSessionExtraRuntime(sessionID string) {
	if sessionID == "" {
		return
	}
	var cancelJob cancelPromptSampleJob
	s.runtimeMu.Lock()
	delete(s.turnDiffBySession, sessionID)
	delete(s.warningsBySession, sessionID)
	delete(s.dismissedWarnBySess, sessionID)
	delete(s.modelRerouteBySession, sessionID)
	cancelJob = s.invalidatePromptSuggestionLocked(sessionID, true)
	s.runtimeMu.Unlock()
	s.finishCancelPromptSample(cancelJob)
	s.clearSessionQueue(sessionID)
}

func (s *Service) resetAllExtraRuntime() {
	var cancelJobs []cancelPromptSampleJob
	s.runtimeMu.Lock()
	s.turnDiffBySession = make(map[string]string)
	s.warningsBySession = make(map[string][]string)
	s.dismissedWarnBySess = make(map[string]map[string]bool)
	s.modelRerouteBySession = make(map[string]string)
	cancelJobs = s.takeAllPromptSamplesLocked(true)
	s.runtimeMu.Unlock()
	s.finishCancelPromptSamples(cancelJobs)
}

// hydratePaginatedTurns loads the newest turns of a paginated thread without
// resuming it or requesting full history. Paginated stores only support the
// summary and notLoaded turn views, so items are paged separately with
// thread/items/list. Older turns stay available through LoadOlderTurns.
func (s *Service) hydratePaginatedTurns(ctx context.Context, proc *appserver.Process, threadID string) ([]protocol.Turn, bool) {
	turns, truncated, _ := s.hydratePaginatedTurnsWithPrev(ctx, proc, threadID)
	return turns, truncated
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

func (s *Service) registerBatch1Listeners(client *protocol.Client) []func() {
	return []func(){
		client.AddTurnDiffUpdatedListener(func(n protocol.TurnDiffUpdatedNotification) {
			sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID)
			if !ok {
				return
			}
			cappedDiff, changed := s.setSessionTurnDiff(sess.ID, n.Diff)
			if !changed {
				return
			}
			s.emitEvent(SessionEvent{
				Type:      "turn_diff_updated",
				SessionID: sess.ID,
				ThreadID:  n.ThreadID,
				TurnID:    n.TurnID,
				Text:      cappedDiff,
			})
		}),
		client.AddThreadRevertedListener(func(n protocol.ThreadRevertedNotification) {
			sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID)
			if !ok {
				return
			}
			s.cancelPendingRequestsForSession(sess.ID, "cancelled")
			s.clearActiveTurn(sess.ID)
			s.clearSessionRuntimeMeta(sess.ID)
			s.clearSessionTurnDiff(sess.ID)
			s.emitEvent(SessionEvent{
				Type:      "thread_reverted",
				SessionID: sess.ID,
				ThreadID:  n.ThreadID,
			})
		}),
		client.AddThreadDeletedListener(func(n protocol.ThreadDeletedNotification) {
			sess, _, ok := s.store.FindSessionByThreadIDAny(n.ThreadID)
			if !ok {
				return
			}
			s.cancelPendingRequestsForSession(sess.ID, "cancelled")
			s.clearActiveTurn(sess.ID)
			s.clearSessionRuntimeMeta(sess.ID)
			s.clearSessionExtraRuntime(sess.ID)
			s.clearSessionStreamState(sess.ID)
			s.cleanupSessionMediaDir(sess.ID)
			s.unmarkThreadLoaded(n.ThreadID)
			if _, snap, err := s.store.DeleteSession(sess.ID); err == nil {
				s.notifyIndexChanged(snap)
			}
		}),
		client.AddThreadArchivedListener(func(n protocol.ThreadArchivedNotification) {
			sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID)
			if !ok {
				return
			}
			nowMs := time.Now().UnixMilli()
			s.cancelPendingRequestsForSession(sess.ID, "cancelled")
			s.clearActiveTurn(sess.ID)
			if _, snap, err := s.store.UpdateSession(sess.ID, func(st *Session) {
				st.ArchivedAt = &nowMs
				st.Status = "archived"
				st.TurnStartedAt = nil
				st.PinnedAt = nil
				st.PinOrderKey = ""
				st.SettledAt = nil
			}); err == nil {
				s.notifyIndexChanged(snap)
			}
		}),
		client.AddThreadUnarchivedListener(func(n protocol.ThreadUnarchivedNotification) {
			sess, _, ok := s.store.FindSessionByThreadIDAny(n.ThreadID)
			if !ok || sess.ArchivedAt == nil {
				return
			}
			if _, snap, err := s.store.UnarchiveSession(sess.ID); err == nil {
				s.notifyIndexChanged(snap)
			}
		}),
		client.AddThreadClosedListener(func(n protocol.ThreadClosedNotification) {
			s.unmarkThreadLoaded(n.ThreadID)
		}),
		client.AddThreadStatusChangedListener(func(n protocol.ThreadStatusChangedNotification) {
			sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID)
			if !ok {
				return
			}
			nextStatus := threadStatusToSessionStatus(n.Status.Value)
			if sess.Status == nextStatus {
				return
			}
			if _, snap, err := s.store.UpdateSession(sess.ID, func(st *Session) {
				st.Status = nextStatus
				if nextStatus != "running" {
					st.TurnStartedAt = nil
				}
			}); err == nil {
				s.notifyIndexChanged(snap)
			}
		}),
		client.AddThreadGoalUpdatedListener(func(n protocol.ThreadGoalUpdatedNotification) {
			if s.hasRegisteredSlashHandlers() {
				return
			}
			sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID)
			if !ok {
				return
			}
			g := n.Goal
			s.applyGoalUpdate(sess.ID, n.ThreadID, convertProtocolGoal(&g), true)
		}),
		client.AddThreadGoalClearedListener(func(n protocol.ThreadGoalClearedNotification) {
			if s.hasRegisteredSlashHandlers() {
				return
			}
			sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID)
			if !ok {
				return
			}
			s.applyGoalUpdate(sess.ID, n.ThreadID, nil, true)
		}),
		client.AddThreadReadStateChangedListener(func(n protocol.ThreadReadStateChangedNotification) {
			sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID)
			if !ok {
				return
			}
			key := threadUnreadPositionKey(n.ReadState.FirstUnread)
			if _, snap, changed, err := s.store.UpdateSessionAny(sess.ID, false, func(st *Session) bool {
				prevUnread := st.HasUnread
				prevLast := st.LastUnreadKey
				prevAcked := st.AckedUnreadKey
				if key == "" {
					st.HasUnread = false
					st.LastUnreadKey = ""
					st.AckedUnreadKey = ""
				} else {
					st.LastUnreadKey = key
					if st.Status == "running" || st.Status == "interrupted" || s.hasBackgroundWorkForSession(sess.ID, time.Now()) || key == st.AckedUnreadKey {
						st.HasUnread = false
					} else {
						st.HasUnread = true
					}
				}
				return st.HasUnread != prevUnread || st.LastUnreadKey != prevLast || st.AckedUnreadKey != prevAcked
			}); err == nil && changed {
				s.notifyIndexChanged(snap)
			}
		}),
		client.AddWarningListener(func(n protocol.WarningNotification) {
			if n.ThreadID == nil || strings.TrimSpace(*n.ThreadID) == "" {
				return
			}
			sess, _, ok := s.store.FindSessionByThreadID(*n.ThreadID)
			if !ok {
				return
			}
			if !s.appendSessionWarning(sess.ID, n.Message) {
				return
			}
			s.emitEvent(SessionEvent{
				Type:      "warning",
				SessionID: sess.ID,
				ThreadID:  *n.ThreadID,
				Text:      n.Message,
			})
		}),
		client.AddGuardianWarningListener(func(n protocol.GuardianWarningNotification) {
			sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID)
			if !ok {
				return
			}
			if !s.appendSessionWarning(sess.ID, n.Message) {
				return
			}
			s.emitEvent(SessionEvent{
				Type:      "guardian_warning",
				SessionID: sess.ID,
				ThreadID:  n.ThreadID,
				Text:      n.Message,
			})
		}),
		client.AddStrictReviewRequiredListener(func(n protocol.StrictReviewRequiredNotification) {
			sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID)
			if !ok {
				return
			}
			s.emitEvent(SessionEvent{
				Type:      "strict_review_required",
				SessionID: sess.ID,
				ThreadID:  n.ThreadID,
				TurnID:    n.TurnID,
			})
		}),
		client.AddItemGuardianApprovalReviewStartedListener(func(n protocol.ItemGuardianApprovalReviewStartedNotification) {
			sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID)
			if !ok {
				return
			}
			rawAction, _ := json.Marshal(n.Action)
			s.emitEvent(SessionEvent{
				Type:      "guardian_review",
				SessionID: sess.ID,
				ThreadID:  n.ThreadID,
				TurnID:    n.TurnID,
				ItemID:    derefString(n.TargetItemID),
				Status:    string(n.Review.Status),
				Text:      derefString(n.Review.Rationale),
				RawEvent:  rawAction,
			})
		}),
		client.AddItemGuardianApprovalReviewCompletedListener(func(n protocol.ItemGuardianApprovalReviewCompletedNotification) {
			sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID)
			if !ok {
				return
			}
			rationale := derefString(n.Review.Rationale)
			if strings.EqualFold(string(n.Review.Status), "denied") && rationale != "" {
				if s.appendSessionWarning(sess.ID, rationale) {
					rawAction, _ := json.Marshal(n.Action)
					s.emitEvent(SessionEvent{
						Type:      "guardian_warning",
						SessionID: sess.ID,
						ThreadID:  n.ThreadID,
						TurnID:    n.TurnID,
						ItemID:    derefString(n.TargetItemID),
						Status:    string(n.Review.Status),
						Text:      rationale,
						RawEvent:  rawAction,
					})
					return
				}
			}
			s.emitEvent(SessionEvent{
				Type:      "guardian_review",
				SessionID: sess.ID,
				ThreadID:  n.ThreadID,
				TurnID:    n.TurnID,
				ItemID:    derefString(n.TargetItemID),
				Status:    string(n.Review.Status),
				Text:      rationale,
			})
		}),
		client.AddModelReroutedListener(func(n protocol.ModelReroutedNotification) {
			sess, _, ok := s.store.FindSessionByThreadID(n.ThreadID)
			if !ok {
				return
			}
			summary := fmt.Sprintf("%s → %s (%s)", n.FromModel, n.ToModel, string(n.Reason))
			if !s.setSessionModelReroute(sess.ID, summary) {
				return
			}
			s.emitEvent(SessionEvent{
				Type:      "model_rerouted",
				SessionID: sess.ID,
				ThreadID:  n.ThreadID,
				TurnID:    n.TurnID,
				Text:      summary,
			})
		}),
		client.AddThreadPredictionUpdatedListener(func(n protocol.ThreadPredictionUpdatedNotification) {
			s.applyServerPredictionUpdated(n)
		}),
		client.AddThreadStartedListener(func(n protocol.ThreadStartedNotification) {
			if parent := extractParentThreadFromThread(n.Thread); parent != "" {
				s.registerChildThread(parent, n.Thread.ID)
				if parentSess, _, found := s.store.FindSessionByThreadIDAny(parent); found {
					agentPath, role, nickname := extractSubagentMetaFromThread(n.Thread)
					model := strings.TrimSpace(derefString(n.Thread.Model))
					var effort string
					if n.Thread.ReasoningEffort != nil {
						effort = string(*n.Thread.ReasoningEffort)
					}
					title := firstNonEmptyString(
						strings.TrimSpace(derefString(n.Thread.Name)),
						FormatSubagentDisplayTitle(agentPath, firstNonEmptyString(role, nickname), "", n.Thread.ID),
					)
					_, _, _, _ = s.store.UpsertSubagentSession(UpsertSubagentSessionOptions{
						ParentSessionID: parentSess.ID,
						ParentThreadID:  parent,
						ParentTurnID:    s.activeTurn(parentSess.ID),
						ThreadID:        n.Thread.ID,
						SubagentID:      "codex:" + n.Thread.ID,
						AgentPath:       agentPath,
						Role:            firstNonEmptyString(role, nickname),
						Title:           title,
						Origin:          SubagentOriginProviderNative,
						Status:          SubagentStatusSpawning,
						Model:           model,
						ReasoningEffort: effort,
						StartedAtMs:     unixSecOrMsToMs(n.Thread.CreatedAt),
					})
				}
			}
		}),
		client.AddTerminalInteractionListener(func(n protocol.TerminalInteractionNotification) {
			sess, _, ok := s.resolveSessionByThreadID(n.ThreadID)
			if !ok || strings.TrimSpace(n.Stdin) == "" {
				return
			}
			turnID := s.resolveTurnIDForThread(sess, n.ThreadID, n.TurnID)
			stdinLine := n.Stdin
			if !strings.HasSuffix(stdinLine, "\n") {
				stdinLine += "\n"
			}
			s.batcher.Add(SessionEvent{
				Type:      "command_output_delta",
				SessionID: sess.ID,
				ThreadID:  sess.ActiveNativeThreadID(),
				TurnID:    turnID,
				ItemID:    n.ItemID,
				Delta:     "stdin> " + stdinLine,
			})
		}),
		client.AddHookStartedListener(func(n protocol.HookStartedNotification) {
			sess, _, ok := s.resolveSessionByThreadID(n.ThreadID)
			if !ok {
				return
			}
			turnID := s.resolveTurnIDForThread(sess, n.ThreadID, derefString(n.TurnID))
			itemID := "hook-" + strings.TrimSpace(n.Run.ID)
			if itemID == "hook-" {
				return
			}
			ti := TurnItem{
				ID:       itemID,
				Kind:     "hook_prompt",
				Source:   "hook_run",
				ToolName: string(n.Run.EventName),
				Query:    n.Run.SourcePath,
				Text:     strings.TrimSpace(derefString(n.Run.StatusMessage)),
				Status:   "running",
			}
			tiCopy := ti
			s.emitEvent(SessionEvent{
				Type:      "item_started",
				SessionID: sess.ID,
				ThreadID:  sess.ActiveNativeThreadID(),
				TurnID:    turnID,
				ItemID:    ti.ID,
				Status:    ti.Kind,
				Text:      ti.Text,
				Item:      &tiCopy,
			})
		}),
		client.AddHookCompletedListener(func(n protocol.HookCompletedNotification) {
			sess, _, ok := s.resolveSessionByThreadID(n.ThreadID)
			if !ok {
				return
			}
			turnID := s.resolveTurnIDForThread(sess, n.ThreadID, derefString(n.TurnID))
			itemID := "hook-" + strings.TrimSpace(n.Run.ID)
			if itemID == "hook-" {
				return
			}
			var outLines []string
			for _, entry := range n.Run.Entries {
				if t := strings.TrimSpace(entry.Text); t != "" {
					outLines = append(outLines, t)
				}
			}
			var durMs int64
			if n.Run.DurationMs != nil && *n.Run.DurationMs > 0 {
				durMs = *n.Run.DurationMs
			}
			status := "completed"
			switch strings.ToLower(string(n.Run.Status)) {
			case "failed", "error", "blocked":
				status = "failed"
			}
			ti := TurnItem{
				ID:         itemID,
				Kind:       "hook_prompt",
				Source:     "hook_run",
				ToolName:   string(n.Run.EventName),
				Query:      n.Run.SourcePath,
				Text:       strings.TrimSpace(derefString(n.Run.StatusMessage)),
				Output:     truncateHeadTailUTF8Bytes(strings.Join(outLines, "\n"), maxItemOutputBytes),
				DurationMs: durMs,
				Status:     status,
			}
			tiCopy := ti
			s.emitEvent(SessionEvent{
				Type:       "item_completed",
				SessionID:  sess.ID,
				ThreadID:   sess.ActiveNativeThreadID(),
				TurnID:     turnID,
				ItemID:     ti.ID,
				Status:     ti.Kind,
				Text:       ti.Text,
				DurationMs: durMs,
				Item:       &tiCopy,
			})
		}),
		client.AddConfigWarningListener(func(n protocol.ConfigWarningNotification) {
			msg := strings.TrimSpace(n.Summary)
			if d := strings.TrimSpace(derefString(n.Details)); d != "" {
				if msg != "" {
					msg += ": " + d
				} else {
					msg = d
				}
			}
			if msg == "" {
				return
			}
			s.broadcastGlobalWarning("warning", msg)
		}),
		client.AddDeprecationNoticeListener(func(n protocol.DeprecationNoticeNotification) {
			msg := strings.TrimSpace(n.Summary)
			if d := strings.TrimSpace(derefString(n.Details)); d != "" {
				if msg != "" {
					msg += ": " + d
				} else {
					msg = d
				}
			}
			if msg == "" {
				return
			}
			s.broadcastGlobalWarning("warning", msg)
		}),
	}
}

func (s *Service) broadcastGlobalWarning(evType, msg string) {
	for _, sess := range s.store.Snapshot().Sessions {
		if sess.Status != "running" {
			continue
		}
		if !s.appendSessionWarning(sess.ID, msg) {
			continue
		}
		s.emitEvent(SessionEvent{
			Type:      evType,
			SessionID: sess.ID,
			ThreadID:  sess.ActiveNativeThreadID(),
			Text:      msg,
		})
	}
}

func convertExtraThreadItem(raw protocol.ThreadItem) (TurnItem, bool) {
	switch it := raw.(type) {
	case *protocol.EnteredReviewModeThreadItem:
		return TurnItem{
			ID:         it.ID,
			Kind:       "review_entered",
			Text:       it.Review,
			DurationMs: durationFromMsPtrs(it.StartedAtMs, it.CompletedAtMs),
			Status:     "completed",
		}, true
	case *protocol.ExitedReviewModeThreadItem:
		return TurnItem{
			ID:         it.ID,
			Kind:       "review_exited",
			Text:       it.Review,
			DurationMs: durationFromMsPtrs(it.StartedAtMs, it.CompletedAtMs),
			Status:     "completed",
		}, true
	case *protocol.ImageGenerationThreadItem:
		savedPath := derefString(it.SavedPath)
		query := firstNonEmptyString(savedPath, derefString(it.FileID))
		out := formatImageGenOutput(it)
		var media []MediaInput
		if savedPath != "" {
			media = []MediaInput{{
				Kind: MediaKindLocalImage,
				Path: savedPath,
				Name: savedPath,
			}}
		}
		return TurnItem{
			ID:         it.ID,
			Kind:       "image_gen",
			Query:      query,
			Text:       derefString(it.RevisedPrompt),
			Output:     out,
			Media:      media,
			DurationMs: durationFromMsPtrs(it.StartedAtMs, it.CompletedAtMs),
			Status:     mapImageGenStatus(it.Status, it.Failure),
		}, true
	case *protocol.HookPromptThreadItem:
		var texts []string
		firstRun := ""
		for _, frag := range it.Fragments {
			if firstRun == "" && strings.TrimSpace(frag.HookRunID) != "" {
				firstRun = frag.HookRunID
			}
			if strings.TrimSpace(frag.Text) != "" {
				texts = append(texts, frag.Text)
			}
		}
		return TurnItem{
			ID:         it.ID,
			Kind:       "hook_prompt",
			Query:      firstRun,
			Text:       truncateUTF8Bytes(strings.Join(texts, "\n"), maxHydrateItemTextBytes),
			DurationMs: durationFromMsPtrs(it.StartedAtMs, it.CompletedAtMs),
			Status:     "completed",
		}, true
	case *protocol.SleepThreadItem:
		dur := int64(it.DurationMs)
		if d := durationFromMsPtrs(it.StartedAtMs, it.CompletedAtMs); d > 0 {
			dur = d
		}
		st := "completed"
		if it.CompletedAtMs == nil {
			st = "running"
		}
		return TurnItem{
			ID:         it.ID,
			Kind:       "sleep",
			Query:      strconv.FormatInt(dur, 10),
			DurationMs: dur,
			Status:     st,
		}, true
	case *protocol.FunctionCallOutputThreadItem:
		return TurnItem{
			ID:         it.ID,
			Kind:       "tool_output",
			ToolServer: derefString(it.Namespace),
			ToolName:   it.Name,
			Output:     truncateHeadTailUTF8Bytes(formatFunctionCallOutputBody(it.Output), maxItemOutputBytes),
			DurationMs: durationFromMsPtrs(it.StartedAtMs, it.CompletedAtMs),
			Status:     "completed",
		}, true
	case *protocol.UnknownThreadItem:
		if it.Type == "" || it.Type == protocol.UnmarshalErrorItemType {
			return TurnItem{}, false
		}
		return TurnItem{
			ID:       unknownThreadItemID(it),
			Kind:     "unknown_item",
			ToolName: it.Type,
			Output:   truncateHeadTailUTF8Bytes(string(it.Raw), maxItemOutputBytes),
			Status:   "completed",
		}, true
	default:
		return TurnItem{}, false
	}
}

func unknownThreadItemID(it *protocol.UnknownThreadItem) string {
	if it == nil || it.Type == "" || it.Type == protocol.UnmarshalErrorItemType {
		return ""
	}
	if len(it.Raw) > 0 {
		var meta struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(it.Raw, &meta) == nil && strings.TrimSpace(meta.ID) != "" {
			return strings.TrimSpace(meta.ID)
		}
	}
	return "unknown:" + it.Type
}

func extraThreadItemID(item protocol.ThreadItem) string {
	switch it := item.(type) {
	case *protocol.EnteredReviewModeThreadItem:
		return it.ID
	case *protocol.ExitedReviewModeThreadItem:
		return it.ID
	case *protocol.ImageGenerationThreadItem:
		return it.ID
	case *protocol.HookPromptThreadItem:
		return it.ID
	case *protocol.SleepThreadItem:
		return it.ID
	case *protocol.FunctionCallOutputThreadItem:
		return it.ID
	case *protocol.UnknownThreadItem:
		return unknownThreadItemID(it)
	default:
		return ""
	}
}

func mapImageGenStatus(raw string, failure *protocol.ImageGenerationFailureWrapper) string {
	if failure != nil && failure.Value != nil {
		return "failed"
	}
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "failed", "error":
		return "failed"
	case "inprogress", "in_progress", "running":
		return "running"
	default:
		return "completed"
	}
}

func formatImageGenOutput(it *protocol.ImageGenerationThreadItem) string {
	if it == nil {
		return ""
	}
	if it.Failure != nil && it.Failure.Value != nil {
		if lim, ok := it.Failure.Value.(protocol.UsageLimitExceededImageGenerationFailure); ok {
			if lim.LimitID != "" {
				return "limit exceeded: " + lim.LimitID
			}
			return "usage limit exceeded"
		}
		if lim, ok := it.Failure.Value.(*protocol.UsageLimitExceededImageGenerationFailure); ok && lim != nil {
			if lim.LimitID != "" {
				return "limit exceeded: " + lim.LimitID
			}
			return "usage limit exceeded"
		}
		return "image generation failed"
	}
	if s := derefString(it.SavedPath); s != "" {
		return s
	}
	if s := derefString(it.FileID); s != "" {
		return "fileId:" + s
	}
	if it.Result != nil && *it.Result != "" {
		return fmt.Sprintf("inline image (%d bytes)", len(*it.Result))
	}
	return ""
}

func formatFunctionCallOutputBody(body protocol.FunctionCallOutputBody) string {
	if body.Text != nil {
		return *body.Text
	}
	if len(body.Content) == 0 {
		return ""
	}
	var parts []string
	for _, w := range body.Content {
		switch item := w.Value.(type) {
		case *protocol.InputTextFunctionCallOutputContentItem:
			if item != nil && item.Text != "" {
				parts = append(parts, item.Text)
			}
		case *protocol.InputImageFunctionCallOutputContentItem:
			if item != nil {
				parts = append(parts, firstNonEmptyString(derefString(item.ImageURL), derefString(item.FileID), "[image]"))
			}
		case *protocol.InputAudioFunctionCallOutputContentItem:
			if item != nil {
				parts = append(parts, firstNonEmptyString(derefString(item.AudioURL), derefString(item.FileID), "[audio]"))
			}
		case *protocol.EncryptedContentFunctionCallOutputContentItem:
			if item != nil && item.EncryptedContent != "" {
				parts = append(parts, "[encrypted content]")
			}
		}
	}
	return strings.Join(parts, "\n")
}

func threadUnreadPositionKey(pos protocol.OptionalNullable[protocol.ThreadUnreadPositionWrapper]) string {
	if !pos.Present || pos.Value == nil {
		return ""
	}
	switch v := pos.Value.Value.(type) {
	case protocol.ThreadStartThreadUnreadPosition, *protocol.ThreadStartThreadUnreadPosition:
		return "threadStart"
	case protocol.TurnThreadUnreadPosition:
		if v.TurnID != "" {
			return "turn:" + v.TurnID
		}
		return "turn"
	case *protocol.TurnThreadUnreadPosition:
		if v != nil && v.TurnID != "" {
			return "turn:" + v.TurnID
		}
		return "turn"
	default:
		return "unread"
	}
}
