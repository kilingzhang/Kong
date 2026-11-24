//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
)

// On-demand history paging keeps the initial hydrate inside its transport
// budget while still letting a session reach its complete persisted history.
// The walk uses item-less turn pages to locate the caller's oldest loaded
// turn; only the pages that actually contain older turns are fetched in full.
const (
	olderTurnsBudgetBytes     = hydrateBudgetBytes
	olderTurnsTargetTurns     = 24
	olderTurnsMaxWalkPages    = 100
	olderTurnsPageLimit       = uint32(50)
	olderTurnsItemPageLimit   = uint32(100)
	olderTurnsItemsPerTurnMax = 50
)

type olderTurnPage struct {
	cursor string
	ids    []string
}

// LoadOlderTurns returns up to a transport-sized page of turns that precede
// beforeTurnID, ordered oldest to newest. Turns are trimmed from the older end
// when the page exceeds budget so the returned block always stays adjacent to
// the caller's loaded history.
//
// This is not an SDK restriction: Codex exposes paginated history through
// thread/turns/list, and the initial hydrate already uses it. The 450 KiB
// hydrate budget is what leaves long sessions (for example, a session whose
// tool output runs into megabytes) showing only their newest turns.
func (s *Service) LoadOlderTurns(ctx context.Context, sessionID, beforeTurnID string, budget int) (OlderTurnsResult, error) {
	sess, proj, ok := s.store.FindSessionAny(sessionID)
	if !ok {
		return OlderTurnsResult{}, ErrSessionNotFound
	}
	if sess.EffectiveEngine() == EngineAntigravity {
		return s.loadOlderAntigravityTurns(sess, beforeTurnID, budget)
	}
	if sess.EffectiveEngine() == EngineClaude {
		return s.loadOlderClaudeTurns(sess, beforeTurnID, budget)
	}
	threadID := sess.ActiveNativeThreadID()
	if threadID == "" || strings.TrimSpace(beforeTurnID) == "" {
		return OlderTurnsResult{}, nil
	}
	proc, _, err := s.ensureProcess(ctx)
	if err != nil {
		return OlderTurnsResult{}, err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	rolloutPath, err := s.ensureHistoryThread(rpcCtx, proc, sess, proj)
	if err != nil {
		return OlderTurnsResult{}, err
	}
	if budget <= 0 {
		budget = olderTurnsBudgetBytes
	}

	pages, boundaryPage, boundaryIdx, err := s.walkOlderTurnPages(rpcCtx, proc, threadID, beforeTurnID)
	if err != nil {
		return OlderTurnsResult{}, err
	}
	if boundaryPage < 0 {
		// The caller's loaded history no longer matches the persisted thread
		// (for example after a revert). Return nothing instead of looping.
		return OlderTurnsResult{}, nil
	}

	order := make(map[string]int)
	forkedSide := sess.IsSideChat() && sess.SideChat != nil && sess.SideChat.ForkedFromParent
	for i := 0; i <= boundaryPage; i++ {
		limit := len(pages[i].ids)
		if i == boundaryPage {
			limit = boundaryIdx
		}
		for _, turnID := range pages[i].ids[:limit] {
			if !forkedSide || sideChatOwnsTurn(sess, turnID) {
				order[turnID] = len(order)
			}
		}
	}
	totalOlder := len(order)
	if totalOlder == 0 {
		return OlderTurnsResult{}, nil
	}

	// Pick the newest older turns first so a budget cut always drops the very
	// oldest turns, never a turn in the middle of the returned block.
	picked := make(map[string]protocol.Turn, olderTurnsTargetTurns)
	notLoaded := protocol.TurnItemsViewNotLoaded
	pickedCount := 0
	for pageIdx := boundaryPage; pageIdx >= 0 && pickedCount < olderTurnsTargetTurns; pageIdx-- {
		params := protocol.ThreadTurnsListParams{
			ThreadID:  threadID,
			ItemsView: &notLoaded,
			Limit:     protocol.Ptr(olderTurnsPageLimit),
		}
		if pages[pageIdx].cursor != "" {
			params.Cursor = protocol.Ptr(pages[pageIdx].cursor)
		}
		asc := protocol.SortDirectionAsc
		params.SortDirection = &asc
		resp, err := proc.Client.Thread.TurnsList(rpcCtx, params)
		if err != nil {
			return OlderTurnsResult{}, err
		}
		for i := len(resp.Data) - 1; i >= 0 && pickedCount < olderTurnsTargetTurns; i-- {
			t := resp.Data[i]
			if _, older := order[t.ID]; !older {
				continue
			}
			if _, dup := picked[t.ID]; dup {
				continue
			}
			picked[t.ID] = t
			pickedCount++
		}
	}
	if pickedCount == 0 {
		return OlderTurnsResult{}, nil
	}

	rawTurns := make([]protocol.Turn, 0, pickedCount)
	for id := range picked {
		rawTurns = append(rawTurns, picked[id])
	}
	sort.Slice(rawTurns, func(i, j int) bool {
		return order[rawTurns[i].ID] < order[rawTurns[j].ID]
	})
	for i := range rawTurns {
		if rawTurns[i].ItemsView != protocol.TurnItemsViewFull &&
			(rawTurns[i].ItemsView != "" || len(rawTurns[i].Items) == 0) {
			rawTurns[i].Items = s.loadThreadTurnItems(rpcCtx, proc, threadID, rawTurns[i].ID)
		}
	}

	turns := convertTurns(rawTurns)
	s.enrichHydratedTurns(sessionID, threadID, rawTurns, turns)
	s.overlayHydratedTurnMeta(sessionID, rawTurns, turns)
	s.foldHydratedSubagentItemsWithRollout(sess, rolloutPath, rawTurns, turns)
	turns, _ = s.hydrateSubagentInputItemsFromRollout(sess, rolloutPath, "", turns)
	stripConversationContextFromTurns(turns, sess)
	res := HydrateResult{Turns: turns}
	trimHydrateResultToBudget(&res, budget)
	if s.restoreViewedImagesFromRollout(rpcCtx, sessionID, rolloutPath, res.Turns) {
		trimHydrateResultToBudget(&res, budget)
	}
	return OlderTurnsResult{
		Turns:   res.Turns,
		HasMore: len(res.Turns) < totalOlder,
	}, nil
}

// walkOlderTurnPages pages through item-less turns oldest-first and reports
// which page holds beforeTurnID and where in that page it sits.
func (s *Service) walkOlderTurnPages(ctx context.Context, proc *appserver.Process, threadID, beforeTurnID string) ([]olderTurnPage, int, int, error) {
	pages := make([]olderTurnPage, 0, 8)
	cursor := ""
	notLoaded := protocol.TurnItemsViewNotLoaded
	asc := protocol.SortDirectionAsc
	for page := 0; page < olderTurnsMaxWalkPages; page++ {
		params := protocol.ThreadTurnsListParams{
			ThreadID:      threadID,
			ItemsView:     &notLoaded,
			Limit:         protocol.Ptr(olderTurnsPageLimit),
			SortDirection: &asc,
		}
		if cursor != "" {
			params.Cursor = protocol.Ptr(cursor)
		}
		resp, err := proc.Client.Thread.TurnsList(ctx, params)
		if err != nil {
			return nil, -1, -1, err
		}
		hp := olderTurnPage{cursor: cursor}
		boundaryIdx := -1
		for _, t := range resp.Data {
			hp.ids = append(hp.ids, t.ID)
			if t.ID == beforeTurnID {
				boundaryIdx = len(hp.ids) - 1
				break
			}
		}
		pages = append(pages, hp)
		if boundaryIdx >= 0 {
			return pages, len(pages) - 1, boundaryIdx, nil
		}
		if resp.NextCursor == nil || *resp.NextCursor == "" {
			break
		}
		cursor = *resp.NextCursor
	}
	return pages, -1, -1, nil
}

// ensureHistoryThread guarantees the app-server has the thread loaded before
// paginated history is requested, resuming it when needed. It returns the
// rollout path from the same request for use by history enrichment.
func (s *Service) ensureHistoryThread(ctx context.Context, proc *appserver.Process, sess Session, proj Project) (string, error) {
	threadID := sess.NativeThreadIDForEngine(EngineCodex)
	if threadID == "" {
		return "", errors.New("no codex native thread bound")
	}
	if resp, err := proc.Client.Thread.Read(ctx, protocol.ThreadReadParams{ThreadID: threadID}); err == nil {
		return derefString(resp.Thread.Path), nil
	}
	sandbox, _, approval := protocolSandboxConfig(sess.RuntimeMode)
	params := protocol.ThreadResumeParams{
		ThreadID:       threadID,
		Cwd:            protocol.Ptr(proj.RootPath),
		ApprovalPolicy: &approval,
		Sandbox:        &sandbox,
	}
	if s.ProtocolProfile().UsePaginatedHydration {
		params.ExcludeTurns = protocol.Ptr(true)
	}
	if sess.EffectiveEngine() == EngineCodex {
		if sess.UserSelection.Model != "" {
			params.Model = protocol.Ptr(sess.UserSelection.Model)
		}
		if cfg := codexResumeEffortConfig(sess.UserSelection.Effort); len(cfg) > 0 {
			params.Config = cfg
		}
	}
	resp, err := proc.Client.Thread.Resume(ctx, params)
	if err != nil {
		return "", err
	}
	s.markThreadLoaded(resp.Thread.ID)
	return derefString(resp.Thread.Path), nil
}

// loadThreadTurnItems fetches one turn's items when a turn page omitted them.
func (s *Service) loadThreadTurnItems(ctx context.Context, proc *appserver.Process, threadID, turnID string) []protocol.ThreadItemWrapper {
	var items []protocol.ThreadItemWrapper
	var cursor *string
	asc := protocol.SortDirectionAsc
	for page := 0; page < olderTurnsItemsPerTurnMax; page++ {
		resp, err := proc.Client.Thread.ItemsList(ctx, protocol.ThreadItemsListParams{
			ThreadID:      threadID,
			TurnID:        protocol.Ptr(turnID),
			Cursor:        cursor,
			Limit:         protocol.Ptr(olderTurnsItemPageLimit),
			SortDirection: &asc,
		})
		if err != nil {
			return items
		}
		for _, entry := range resp.Data {
			if entry.TurnID == "" || entry.TurnID == turnID {
				items = append(items, entry.Item)
			}
		}
		if resp.NextCursor == nil || *resp.NextCursor == "" {
			break
		}
		cursor = resp.NextCursor
	}
	return items
}

func (s *Service) loadSingleHydratedTurn(ctx context.Context, sess Session, proj Project, turnID, itemID string, textCap, outputCap int) (HydrateTurn, bool, error) {
	cleanTurnID := strings.TrimSpace(turnID)
	cleanItemID := strings.TrimSpace(itemID)
	if len(sess.DistinctProviderEngines()) > 1 {
		return s.loadSingleHydratedTurnMultiEngine(ctx, sess, proj, cleanTurnID, cleanItemID)
	}
	threadID := sess.ActiveNativeThreadID()
	if sess.EffectiveEngine() == EngineAntigravity {
		hist := s.loadAntigravitySessionData(sess.ID)
		effThreadID := firstNonEmptyString(threadID, hist.ThreadID)
		liveOnly, liveActive := s.overlayLiveStreamOnHydrate(sess.ID, s.activeTurn(sess.ID), nil)
		if s.shouldHydrateExternalAntigravityTranscript(sess, hist, liveActive, liveOnly) {
			if imported := s.hydrateExternalAntigravityTranscript(effThreadID, hist.ExternalAppDataDir); len(imported) > 0 {
				hist.Turns = imported
			}
		}
		turns := make([]HydrateTurn, len(hist.Turns))
		for i, t := range hist.Turns {
			turns[i] = cloneTurnForBudget(t)
		}
		turns, _ = s.overlayLiveStreamOnHydrate(sess.ID, "", turns)
		turns, _ = dedupeAntigravityTranscriptShadowTurns(turns, effThreadID)
		stripConversationContextFromTurns(turns, sess)
		for _, t := range turns {
			if cleanTurnID != "" && t.TurnID != cleanTurnID {
				continue
			}
			if cleanItemID == "" {
				return t, true, nil
			}
			for _, it := range t.Items {
				if it.ID == cleanItemID {
					return t, true, nil
				}
			}
		}
		return HydrateTurn{}, false, nil
	}
	if sess.EffectiveEngine() == EngineClaude {
		hist := s.loadClaudeSessionData(sess.ID)
		turns := make([]HydrateTurn, len(hist.Turns))
		for i, t := range hist.Turns {
			turns[i] = cloneTurnForBudget(t)
		}
		if len(turns) == 0 && threadID != "" {
			cfgDir := s.ResolveClaudeConfigDirForInstance(sess.UserSelection.ProviderInstanceID)
			if nativeTurns, _ := ReadClaudeTranscriptTurns(cfgDir, threadID); len(nativeTurns) > 0 {
				turns = nativeTurns
			}
		}
		turns, _ = s.overlayLiveStreamOnHydrate(sess.ID, "", turns)
		stripConversationContextFromTurns(turns, sess)
		for _, t := range turns {
			if cleanTurnID != "" && t.TurnID != cleanTurnID {
				continue
			}
			if cleanItemID == "" {
				return t, true, nil
			}
			for _, it := range t.Items {
				if it.ID == cleanItemID {
					return t, true, nil
				}
			}
		}
		return HydrateTurn{}, false, nil
	}

	// Check live active stream first when the turn has not persisted yet.
	if liveTurns, _ := s.overlayLiveStreamOnHydrate(sess.ID, "", nil); len(liveTurns) > 0 && threadID == "" {
		stripConversationContextFromTurns(liveTurns, sess)
		for _, t := range liveTurns {
			if cleanTurnID != "" && t.TurnID != cleanTurnID {
				continue
			}
			if cleanItemID == "" {
				return t, true, nil
			}
			for _, it := range t.Items {
				if it.ID == cleanItemID {
					return t, true, nil
				}
			}
		}
		return HydrateTurn{}, false, nil
	}

	if threadID == "" {
		return HydrateTurn{}, false, nil
	}
	proc, _, err := s.ensureProcess(ctx)
	if err != nil {
		return HydrateTurn{}, false, err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	rolloutPath, err := s.ensureHistoryThread(rpcCtx, proc, sess, proj)
	if err != nil {
		return HydrateTurn{}, false, err
	}

	var rawTurns []protocol.Turn
	if cleanTurnID != "" && s.ProtocolProfile().UsePaginatedHydration {
		items := s.loadThreadTurnItems(rpcCtx, proc, threadID, cleanTurnID)
		if len(items) > 0 {
			rawTurns = []protocol.Turn{{
				ID:     cleanTurnID,
				Status: protocol.TurnStatusCompleted,
				Items:  items,
			}}
		}
	}
	if len(rawTurns) == 0 {
		if fullResp, fErr := proc.Client.Thread.Read(rpcCtx, protocol.ThreadReadParams{
			ThreadID:     threadID,
			IncludeTurns: protocol.Ptr(true),
		}); fErr == nil {
			if fullResp.Thread.Path != nil && rolloutPath == "" {
				rolloutPath = *fullResp.Thread.Path
			}
			for _, rt := range fullResp.Thread.Turns {
				if cleanTurnID == "" || rt.ID == cleanTurnID {
					rawTurns = append(rawTurns, rt)
				}
			}
		}
	}

	turns := convertTurnsWithLimits(rawTurns, textCap, outputCap)
	if len(rawTurns) > 0 {
		s.enrichHydratedTurns(sess.ID, threadID, rawTurns, turns)
		s.overlayHydratedTurnMeta(sess.ID, rawTurns, turns)
		s.foldHydratedSubagentItemsWithRollout(sess, rolloutPath, rawTurns, turns)
		hydrateCompactionItemsFromRollout(rolloutPath, turns)
	}
	turns, _ = s.overlayLiveStreamOnHydrate(sess.ID, "", turns)
	turns, _ = s.hydrateSubagentInputItemsFromRollout(sess, rolloutPath, "", turns)
	stripConversationContextFromTurns(turns, sess)
	_ = s.restoreViewedImagesFromRollout(rpcCtx, sess.ID, rolloutPath, turns)

	for _, t := range turns {
		if cleanTurnID != "" && t.TurnID != cleanTurnID {
			continue
		}
		if cleanItemID == "" {
			return t, true, nil
		}
		for _, it := range t.Items {
			if it.ID == cleanItemID {
				return t, true, nil
			}
		}
	}
	return HydrateTurn{}, false, nil
}

// LoadTurnItems returns one transport-sized page of omitted intermediate steps
// inside turnID immediately preceding beforeItemID.
func (s *Service) LoadTurnItems(ctx context.Context, sessionID, turnID, beforeItemID string, budget int) (TurnItemsPageResult, error) {
	sess, proj, ok := s.store.FindSessionAny(sessionID)
	if !ok {
		return TurnItemsPageResult{}, ErrSessionNotFound
	}
	cleanTurnID := strings.TrimSpace(turnID)
	if cleanTurnID == "" {
		return TurnItemsPageResult{}, nil
	}
	if budget <= 0 {
		budget = hydrateBudgetBytes
	}
	fullTurn, found, err := s.loadSingleHydratedTurn(ctx, sess, proj, cleanTurnID, "", maxHydrateItemTextBytes, maxItemOutputBytes)
	if err != nil {
		return TurnItemsPageResult{}, err
	}
	if !found || len(fullTurn.Items) == 0 {
		return TurnItemsPageResult{TurnID: cleanTurnID}, nil
	}

	items := fullTurn.Items
	prefixEnd := 0
	for prefixEnd < len(items) && items[prefixEnd].Kind == "user" {
		prefixEnd++
	}
	suffixStart := len(items)
	if suffixStart > prefixEnd && items[suffixStart-1].Kind == "assistant" {
		suffixStart--
	}
	endIdx := suffixStart
	if cleanBefore := strings.TrimSpace(beforeItemID); cleanBefore != "" {
		matched := -1
		for i := prefixEnd; i < len(items); i++ {
			if items[i].ID == cleanBefore {
				matched = i
				break
			}
		}
		if matched < 0 {
			return TurnItemsPageResult{TurnID: cleanTurnID}, nil
		}
		endIdx = matched
	}
	if endIdx <= prefixEnd {
		return TurnItemsPageResult{TurnID: cleanTurnID}, nil
	}

	candidates := make([]TurnItem, endIdx-prefixEnd)
	for i := range candidates {
		candidates[i] = cloneTurnItem(items[prefixEnd+i])
	}
	markExpandableItemDetails(candidates)

	fitsBudget := func(slice []TurnItem) bool {
		probe := TurnItemsPageResult{
			TurnID:        cleanTurnID,
			Items:         slice,
			HasMore:       true,
			OmittedItems:  len(candidates),
			OmittedBefore: slice[0].ID,
		}
		encoded, mErr := json.Marshal(probe)
		return mErr != nil || len(encoded) <= budget
	}

	if !fitsBudget(candidates) {
		traceSteps := []struct {
			traceLimit  int
			outputLimit int
			diffLimit   int
			maxChanges  int
		}{
			{16 * 1024, 16 * 1024, 8 * 1024, 32},
			{4 * 1024, 4 * 1024, 2 * 1024, 16},
			{1024, 1024, 512, 8},
			{256, 0, 0, 4},
		}
		for _, st := range traceSteps {
			shrinkTurnTraceFields(candidates, st.traceLimit, st.outputLimit, st.diffLimit, st.maxChanges)
			if fitsBudget(candidates) {
				break
			}
		}
	}

	start := 0
	if !fitsBudget(candidates) && len(candidates) > 1 {
		lastIdx := len(candidates) - 1
		if !fitsBudget(candidates[lastIdx:]) {
			shrinkTurnItemFields(candidates[lastIdx:], 256, 0, 2)
			start = lastIdx
		} else {
			lo, hi := 1, lastIdx
			for lo < hi {
				mid := lo + (hi-lo)/2
				if fitsBudget(candidates[mid:]) {
					hi = mid
				} else {
					lo = mid + 1
				}
			}
			start = lo
		}
	} else if !fitsBudget(candidates) && len(candidates) == 1 {
		shrinkTurnItemFields(candidates, 256, 0, 2)
	}

	page := candidates[start:]
	before := ""
	if start > 0 && len(page) > 0 {
		before = page[0].ID
	}
	return TurnItemsPageResult{
		TurnID:        cleanTurnID,
		Items:         page,
		HasMore:       start > 0,
		OmittedItems:  start,
		OmittedBefore: before,
	}, nil
}

// LoadItemDetail returns one bounded byte slice of the full JSON-encoded
// TurnItem identified by (turnID, itemID), enabling lossless chunked pulls for
// items whose prose, thought, diff, or output was abbreviated to fit a frame.
func (s *Service) LoadItemDetail(ctx context.Context, sessionID, turnID, itemID string, offset, maxBytes int) (ItemDetailChunkResult, error) {
	sess, proj, ok := s.store.FindSessionAny(sessionID)
	if !ok {
		return ItemDetailChunkResult{}, ErrSessionNotFound
	}
	cleanItemID := strings.TrimSpace(itemID)
	if cleanItemID == "" {
		return ItemDetailChunkResult{}, ErrItemNotFound
	}
	if offset < 0 {
		offset = 0
	}
	if maxBytes <= 0 {
		maxBytes = itemDetailChunkDefault
	}
	if maxBytes > itemDetailChunkMax {
		maxBytes = itemDetailChunkMax
	}
	if maxBytes < 1024 {
		maxBytes = 1024
	}

	fullTurn, found, err := s.loadSingleHydratedTurn(ctx, sess, proj, turnID, cleanItemID, maxPullItemTextBytes, maxPullItemOutputBytes)
	if err != nil {
		return ItemDetailChunkResult{}, err
	}
	if !found {
		return ItemDetailChunkResult{}, ErrItemNotFound
	}
	var target *TurnItem
	for i := range fullTurn.Items {
		if fullTurn.Items[i].ID == cleanItemID {
			cp := cloneTurnItem(fullTurn.Items[i])
			cp.DetailTruncated = false
			tmp := []TurnItem{cp}
			markExpandableItemDetails(tmp)
			cp = tmp[0]
			target = &cp
			break
		}
	}
	if target == nil {
		return ItemDetailChunkResult{}, ErrItemNotFound
	}

	encoded, err := json.Marshal(*target)
	if err != nil {
		return ItemDetailChunkResult{}, err
	}
	total := len(encoded)
	if offset >= total {
		return ItemDetailChunkResult{
			TurnID:     fullTurn.TurnID,
			ItemID:     cleanItemID,
			NextOffset: total,
			TotalBytes: total,
			HasMore:    false,
		}, nil
	}
	end := min(total, offset+maxBytes)
	chunk := append([]byte(nil), encoded[offset:end]...)
	return ItemDetailChunkResult{
		TurnID:     fullTurn.TurnID,
		ItemID:     cleanItemID,
		Chunk:      chunk,
		NextOffset: end,
		TotalBytes: total,
		HasMore:    end < total,
	}, nil
}
