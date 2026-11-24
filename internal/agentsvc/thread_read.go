//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

const (
	defaultThreadReadLimit        = 20
	maxThreadReadLimit            = 100
	defaultThreadReadMaxChars     = 4_000
	maxThreadReadMaxChars         = 20_000
	maxThreadReadResponseBytes    = 32_000
	threadReadResponseOverheadPad = 512
)

// ErrThreadReadDenied is returned when a caller requests a session outside its readable lineage.
var ErrThreadReadDenied = errors.New("capability_denied: caller cannot read target thread outside its lineage")

// ThreadReadRequest mirrors T3 Code OrchestratorMcpThreadReadInput for `kong_thread_read`.
type ThreadReadRequest struct {
	ThreadID        string `json:"threadId"`
	ItemID          string `json:"itemId,omitempty"`
	TextOffset      int    `json:"textOffset,omitempty"`
	View            string `json:"view,omitempty"` // "messages" (default) | "activity"
	AfterPosition   *int   `json:"afterPosition,omitempty"`
	BeforePosition  *int   `json:"beforePosition,omitempty"`
	Limit           int    `json:"limit,omitempty"`
	MaxCharsPerItem int    `json:"maxCharsPerItem,omitempty"`
}

// ThreadReadSummary describes the target session returned by `kong_thread_read`.
type ThreadReadSummary struct {
	ThreadID       string `json:"threadId"`
	ProjectID      string `json:"projectId"`
	Title          string `json:"title"`
	Status         string `json:"status"`
	Engine         string `json:"engine"`
	ParentThreadID string `json:"parentThreadId,omitempty"`
	ForkedFromID   string `json:"forkedFromId,omitempty"`
	TurnCount      int    `json:"turnCount"`
	ItemCount      int    `json:"itemCount"`
}

// ThreadReadItem is one paginated timeline entry returned by `kong_thread_read`.
type ThreadReadItem struct {
	Position       int    `json:"position"`
	SourceThreadID string `json:"sourceThreadId"`
	TurnID         string `json:"turnId"`
	ItemID         string `json:"itemId"`
	Type           string `json:"type"`
	Role           string `json:"role"`
	Status         string `json:"status"`
	Text           string `json:"text"`
	TextTruncated  bool   `json:"textTruncated"`
	NextTextOffset *int   `json:"nextTextOffset"`
}

// ThreadReadResult mirrors T3 Code OrchestratorMcpThreadReadResult for `kong_thread_read`.
type ThreadReadResult struct {
	Thread          ThreadReadSummary `json:"thread"`
	Items           []ThreadReadItem  `json:"items"`
	NextPosition    *int              `json:"nextPosition"`
	EarlierPosition *int              `json:"earlierPosition"`
	HasMore         bool              `json:"hasMore"`
}

// ReadThreadHistory implements T3 Code-aligned `kong_thread_read` for recovering omitted handoff
// items by itemId/textOffset or paginating conversation history within a strict MCP response budget.
func (s *Service) ReadThreadHistory(ctx context.Context, callerSessionID string, req ThreadReadRequest) (ThreadReadResult, error) {
	callerID := strings.TrimSpace(callerSessionID)
	if callerID == "" {
		return ThreadReadResult{}, ErrThreadReadDenied
	}
	caller, _, ok := s.store.FindSessionAny(callerID)
	if !ok {
		return ThreadReadResult{}, ErrSessionNotFound
	}
	targetID := strings.TrimSpace(req.ThreadID)
	if targetID == "" {
		targetID = callerID
	}
	if !s.canSessionReadThread(caller, targetID) {
		return ThreadReadResult{}, fmt.Errorf("%w (%s)", ErrThreadReadDenied, targetID)
	}
	target, _, ok := s.store.FindSessionAny(targetID)
	if !ok {
		return ThreadReadResult{}, ErrSessionNotFound
	}

	turns, err := s.loadTurnsForThreadRead(ctx, target)
	if err != nil {
		return ThreadReadResult{}, err
	}

	view := strings.ToLower(strings.TrimSpace(req.View))
	if view == "" {
		view = "messages"
	}
	if view != "messages" && view != "activity" {
		return ThreadReadResult{}, fmt.Errorf("invalid view %q: want \"messages\" or \"activity\"", req.View)
	}

	limit := req.Limit
	if limit <= 0 {
		limit = defaultThreadReadLimit
	}
	if limit > maxThreadReadLimit {
		limit = maxThreadReadLimit
	}
	maxChars := req.MaxCharsPerItem
	if maxChars <= 0 {
		maxChars = defaultThreadReadMaxChars
	}
	if maxChars > maxThreadReadMaxChars {
		maxChars = maxThreadReadMaxChars
	}
	textOffset := req.TextOffset
	if textOffset < 0 {
		textOffset = 0
	}

	allMsgs := HistoricalMessagesFromTurns(target.ID, turns)
	type indexedMsg struct {
		pos int
		msg HistoricalMessage
	}
	filtered := make([]indexedMsg, 0, len(allMsgs))
	for i, m := range allMsgs {
		if view == "messages" && !isMessageViewKind(m.Kind) {
			continue
		}
		filtered = append(filtered, indexedMsg{pos: i, msg: m})
	}

	summary := ThreadReadSummary{
		ThreadID:       target.ID,
		ProjectID:      target.ProjectID,
		Title:          target.Title,
		Status:         target.Status,
		Engine:         target.EffectiveEngine(),
		ParentThreadID: strings.TrimSpace(target.Lineage.ParentSessionID),
		ForkedFromID:   strings.TrimSpace(target.Lineage.ForkedFromID),
		TurnCount:      len(turns),
		ItemCount:      len(filtered),
	}

	// Direct itemId lookup (used to recover omitted handoff items or page long text with textOffset).
	wantItemID := strings.TrimSpace(req.ItemID)
	if wantItemID != "" {
		var matched *indexedMsg
		for i := range filtered {
			if filtered[i].msg.ItemID == wantItemID {
				matched = &filtered[i]
				break
			}
		}
		// Fallback: if caller queried view="messages" for an activity itemId, search full activity list.
		if matched == nil && view == "messages" {
			for i, m := range allMsgs {
				if m.ItemID == wantItemID {
					matched = &indexedMsg{pos: i, msg: m}
					break
				}
			}
		}
		if matched == nil {
			return ThreadReadResult{
				Thread: summary,
				Items:  []ThreadReadItem{},
			}, nil
		}
		item := buildThreadReadItem(matched.pos, matched.msg, textOffset, maxChars)
		pos := matched.pos
		return ThreadReadResult{
			Thread:       summary,
			Items:        []ThreadReadItem{item},
			NextPosition: &pos,
			HasMore:      false,
		}, nil
	}

	// Positional pagination aligned with T3 Code:
	// - newestFirst when beforePosition is set OR neither cursor is provided.
	// - oldestFirst when afterPosition is set (e.g. afterPosition=-1 to start from position 0).
	newestFirst := req.BeforePosition != nil || req.AfterPosition == nil

	var candidates []indexedMsg
	var hasEarlier, hasMore bool
	if newestFirst {
		upper := len(allMsgs)
		if req.BeforePosition != nil && *req.BeforePosition < upper {
			upper = *req.BeforePosition
		}
		lower := -1
		if req.AfterPosition != nil {
			lower = *req.AfterPosition
		}
		for _, entry := range filtered {
			if entry.pos > lower && entry.pos < upper {
				candidates = append(candidates, entry)
			}
		}
		if len(candidates) > limit {
			hasEarlier = true
			candidates = candidates[len(candidates)-limit:]
		}
		if len(candidates) > 0 && candidates[0].pos > 0 {
			for _, entry := range filtered {
				if entry.pos < candidates[0].pos {
					hasEarlier = true
					break
				}
			}
		}
	} else {
		lower := *req.AfterPosition
		for _, entry := range filtered {
			if entry.pos > lower {
				candidates = append(candidates, entry)
			}
		}
		if len(candidates) > limit {
			hasMore = true
			candidates = candidates[:limit]
		}
		if len(candidates) > 0 {
			for _, entry := range filtered {
				if entry.pos < candidates[0].pos {
					hasEarlier = true
					break
				}
			}
		}
	}

	// Enforce hard MCP response byte budget (matching T3 Code timelineItemsWithinBudget).
	baseCost := jsonByteLength(ThreadReadResult{Thread: summary, Items: []ThreadReadItem{}}) + threadReadResponseOverheadPad
	budget := maxThreadReadResponseBytes - baseCost
	if budget < 1024 {
		budget = 1024
	}

	selected := make([]ThreadReadItem, 0, len(candidates))
	if newestFirst {
		// Fit newest items first, then reverse back to chronological order.
		var rev []ThreadReadItem
		used := 0
		for i := len(candidates) - 1; i >= 0; i-- {
			item := buildThreadReadItem(candidates[i].pos, candidates[i].msg, 0, maxChars)
			cost := jsonByteLength(item) + 4
			if len(rev) > 0 && used+cost > budget {
				hasEarlier = true
				break
			}
			rev = append(rev, item)
			used += cost
		}
		for i := len(rev) - 1; i >= 0; i-- {
			selected = append(selected, rev[i])
		}
	} else {
		used := 0
		for _, cand := range candidates {
			item := buildThreadReadItem(cand.pos, cand.msg, 0, maxChars)
			cost := jsonByteLength(item) + 4
			if len(selected) > 0 && used+cost > budget {
				hasMore = true
				break
			}
			selected = append(selected, item)
			used += cost
		}
	}

	var nextPos, earlierPos *int
	if len(selected) > 0 {
		last := selected[len(selected)-1].Position
		nextPos = &last
		if hasEarlier {
			first := selected[0].Position
			earlierPos = &first
		}
	}

	return ThreadReadResult{
		Thread:          summary,
		Items:           selected,
		NextPosition:    nextPos,
		EarlierPosition: earlierPos,
		HasMore:         hasMore,
	}, nil
}

func isMessageViewKind(kind string) bool {
	switch kind {
	case "user", "assistant", "commentary", "error":
		return true
	default:
		return false
	}
}

// buildThreadReadItem slices text strictly on Unicode rune boundaries (never splitting multi-byte
// CJK or emoji sequences across pages, matching T3 Code's emoji-safe textOffset paging).
func buildThreadReadItem(pos int, msg HistoricalMessage, textOffset, maxChars int) ThreadReadItem {
	runes := []rune(msg.Text)
	total := len(runes)
	if textOffset > total {
		textOffset = total
	}
	end := textOffset + maxChars
	truncated := false
	var nextOffset *int
	if end < total {
		truncated = true
		next := end
		nextOffset = &next
	} else {
		end = total
	}
	return ThreadReadItem{
		Position:       pos,
		SourceThreadID: msg.SessionID,
		TurnID:         msg.TurnID,
		ItemID:         msg.ItemID,
		Type:           msg.Kind,
		Role:           msg.Role,
		Status:         msg.Status,
		Text:           string(runes[textOffset:end]),
		TextTruncated:  truncated,
		NextTextOffset: nextOffset,
	}
}

// canSessionReadThread enforces lineage-scoped read access: a session may read itself,
// any ancestor along its ForkedFromID / ParentSessionID chain, or any direct child session.
func (s *Service) canSessionReadThread(caller Session, targetID string) bool {
	if caller.ID == targetID {
		return true
	}
	seen := map[string]bool{caller.ID: true}
	queue := make([]string, 0, 4)
	enqueue := func(id string) {
		id = strings.TrimSpace(id)
		if id != "" && !seen[id] {
			seen[id] = true
			queue = append(queue, id)
		}
	}
	enqueue(caller.Lineage.ForkedFromID)
	enqueue(caller.Lineage.ParentSessionID)
	for len(queue) > 0 {
		curID := queue[0]
		queue = queue[1:]
		if curID == targetID {
			return true
		}
		if cur, _, ok := s.store.FindSessionAny(curID); ok {
			enqueue(cur.Lineage.ForkedFromID)
			enqueue(cur.Lineage.ParentSessionID)
		}
	}
	if target, _, ok := s.store.FindSessionAny(targetID); ok {
		if strings.TrimSpace(target.Lineage.ParentSessionID) == caller.ID ||
			strings.TrimSpace(target.Lineage.ForkedFromID) == caller.ID {
			return true
		}
	}
	return false
}

func (s *Service) loadTurnsForThreadRead(ctx context.Context, target Session) ([]HydrateTurn, error) {
	if len(target.DistinctProviderEngines()) > 1 {
		_, proj, _ := s.store.FindSessionAny(target.ID)
		buckets, _, _ := s.loadMultiEngineTurnBuckets(ctx, target, proj, true)
		turns := mergeChronologicalMultiEngineTurns(buckets)
		turns, _ = s.overlayLiveStreamOnHydrate(target.ID, s.activeTurn(target.ID), turns)
		return turns, nil
	}
	switch {
	case s.usesSharedAntigravityRuntime(target):
		hist := s.loadAntigravitySessionData(target.ID)
		turns := hist.Turns
		if len(turns) == 0 && target.ActiveNativeThreadID() != "" {
			if imported := s.hydrateExternalAntigravityTranscript(target.ActiveNativeThreadID(), hist.ExternalAppDataDir); len(imported) > 0 {
				turns = imported
			}
		}
		turns, _ = s.overlayLiveStreamOnHydrate(target.ID, s.activeTurn(target.ID), turns)
		return turns, nil
	case target.EffectiveEngine() == EngineClaude:
		hist := s.loadClaudeSessionData(target.ID)
		turns := hist.Turns
		if len(turns) == 0 && target.ActiveNativeThreadID() != "" {
			cfgDir := s.ResolveClaudeConfigDirForInstance(target.UserSelection.ProviderInstanceID)
			if nativeTurns, _ := ReadClaudeTranscriptTurns(cfgDir, target.ActiveNativeThreadID()); len(nativeTurns) > 0 {
				turns = nativeTurns
			}
		}
		turns, _ = s.overlayLiveStreamOnHydrate(target.ID, s.activeTurn(target.ID), turns)
		return turns, nil
	case s.isGenericACPSession(target):
		hist := s.loadACPSessionData(target.ID)
		turns, _ := s.overlayLiveStreamOnHydrate(target.ID, s.activeTurn(target.ID), hist.Turns)
		return turns, nil
	default:
		hyd, err := s.HydrateSession(ctx, target.ID)
		if err != nil {
			return nil, err
		}
		return hyd.Turns, nil
	}
}

// HandleThreadReadMCP parses a JSON-RPC MCP tool call payload and executes ReadThreadHistory.
func (s *Service) HandleThreadReadMCP(ctx context.Context, callerSessionID string, rawArgs json.RawMessage) (json.RawMessage, error) {
	var req ThreadReadRequest
	if len(strings.TrimSpace(string(rawArgs))) > 0 {
		if err := json.Unmarshal(rawArgs, &req); err != nil {
			return nil, fmt.Errorf("invalid kong_thread_read arguments: %w", err)
		}
	}
	res, err := s.ReadThreadHistory(ctx, callerSessionID, req)
	if err != nil {
		return nil, err
	}
	out, err := json.Marshal(res)
	if err != nil {
		return nil, err
	}
	return out, nil
}
