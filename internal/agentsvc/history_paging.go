//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"strings"
	"time"
)

// On-demand history paging keeps the initial hydrate inside its transport
// budget while still letting a session reach its complete persisted history.
const (
	olderTurnsBudgetBytes     = hydrateBudgetBytes
	olderTurnsTargetTurns     = 24
	olderTurnsMaxWalkPages    = 100
	olderTurnsPageLimit       = uint32(50)
	olderTurnsItemPageLimit   = uint32(100)
	olderTurnsItemsPerTurnMax = 50
)

// LoadOlderTurns returns up to a transport-sized page of turns that precede
// beforeTurnID, ordered oldest to newest. Turns are trimmed from the older end
// when the page exceeds budget so the returned block always stays adjacent to
// the caller's loaded history.
func (s *Service) LoadOlderTurns(ctx context.Context, sessionID, beforeTurnID string, budget int) (agentproto.OlderTurnsResult, error) {
	started := time.Now()
	sess, proj, ok := s.store.FindSessionAny(sessionID)
	if !ok {
		return agentproto.OlderTurnsResult{}, ErrSessionNotFound
	}
	res, err := s.loadOlderTurnsForSession(ctx, sess, proj, beforeTurnID, budget)
	fields := map[string]any{
		"session_id":     sessionID,
		"before_turn_id": beforeTurnID,
		"budget_bytes":   budget,
		"turns":          len(res.Turns),
		"has_more":       res.HasMore,
		"elapsed_ms":     time.Since(started).Milliseconds(),
	}
	if err != nil {
		fields["error"] = err.Error()
	}
	s.diagEvent("agent", "older_turns", fields)
	return res, err
}

func (s *Service) loadOlderTurnsForSession(ctx context.Context, sess agentproto.Session, proj agentproto.Project, beforeTurnID string, budget int) (agentproto.OlderTurnsResult, error) {
	if len(sess.DistinctProviderEngines()) > 1 {
		return s.loadOlderMultiEngineTurns(ctx, sess, proj, beforeTurnID, budget)
	}
	if older, handled := s.loadOlderLocalTurns(sess, beforeTurnID, budget); handled {
		return older, nil
	}
	if sess.ActiveNativeThreadID() == "" || strings.TrimSpace(beforeTurnID) == "" {
		return agentproto.OlderTurnsResult{}, nil
	}
	if budget <= 0 {
		budget = olderTurnsBudgetBytes
	}
	drv, ok := s.DriverForProfile(sess.UserSelection)
	if !ok || drv == nil {
		return agentproto.OlderTurnsResult{}, nil
	}
	hp, ok := drv.(HistoryPageProvider)
	if !ok {
		return agentproto.OlderTurnsResult{}, nil
	}
	return hp.LoadOlderTurns(ctx, sess, proj, beforeTurnID, budget)
}

func (s *Service) loadSingleHydratedTurn(ctx context.Context, sess agentproto.Session, proj agentproto.Project, turnID, itemID string, textCap, outputCap int) (agentproto.HydrateTurn, bool, error) {
	cleanTurnID := strings.TrimSpace(turnID)
	cleanItemID := strings.TrimSpace(itemID)
	if len(sess.DistinctProviderEngines()) > 1 {
		return s.loadSingleHydratedTurnMultiEngine(ctx, sess, proj, cleanTurnID, cleanItemID, textCap, outputCap)
	}
	threadID := sess.ActiveNativeThreadID()
	if turns, _, handled := s.loadLocalPersistedTurns(sess); handled {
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
		return agentproto.HydrateTurn{}, false, nil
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
		return agentproto.HydrateTurn{}, false, nil
	}

	if threadID == "" {
		return agentproto.HydrateTurn{}, false, nil
	}
	drv, ok := s.DriverForProfile(sess.UserSelection)
	if !ok || drv == nil {
		return agentproto.HydrateTurn{}, false, nil
	}
	hp, ok := drv.(HistoryPageProvider)
	if !ok {
		return agentproto.HydrateTurn{}, false, nil
	}
	return hp.LoadSingleHydratedTurn(ctx, sess, proj, cleanTurnID, cleanItemID, textCap, outputCap)
}

// LoadTurnItems returns one transport-sized page of omitted intermediate steps
// inside turnID immediately preceding beforeItemID.
func (s *Service) LoadTurnItems(ctx context.Context, sessionID, turnID, beforeItemID string, budget int) (agentproto.TurnItemsPageResult, error) {
	sess, proj, ok := s.store.FindSessionAny(sessionID)
	if !ok {
		return agentproto.TurnItemsPageResult{}, ErrSessionNotFound
	}
	cleanTurnID := strings.TrimSpace(turnID)
	if cleanTurnID == "" {
		return agentproto.TurnItemsPageResult{}, nil
	}
	if budget <= 0 {
		budget = hydrateBudgetBytes
	}
	fullTurn, found, err := s.loadSingleHydratedTurn(ctx, sess, proj, cleanTurnID, "", maxHydrateItemTextBytes, maxItemOutputBytes)
	if err != nil {
		return agentproto.TurnItemsPageResult{}, err
	}
	if !found || len(fullTurn.Items) == 0 {
		return agentproto.TurnItemsPageResult{TurnID: cleanTurnID}, nil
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
			return agentproto.TurnItemsPageResult{TurnID: cleanTurnID}, nil
		}
		endIdx = matched
	}
	if endIdx <= prefixEnd {
		return agentproto.TurnItemsPageResult{TurnID: cleanTurnID}, nil
	}

	candidates := make([]agentproto.TurnItem, endIdx-prefixEnd)
	for i := range candidates {
		candidates[i] = cloneTurnItem(items[prefixEnd+i])
	}
	markExpandableItemDetails(candidates)

	fitsBudget := func(slice []agentproto.TurnItem) bool {
		probe := agentproto.TurnItemsPageResult{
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
	return agentproto.TurnItemsPageResult{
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
func (s *Service) LoadItemDetail(ctx context.Context, sessionID, turnID, itemID string, offset, maxBytes int) (agentproto.ItemDetailChunkResult, error) {
	sess, proj, ok := s.store.FindSessionAny(sessionID)
	if !ok {
		return agentproto.ItemDetailChunkResult{}, ErrSessionNotFound
	}
	cleanItemID := strings.TrimSpace(itemID)
	if cleanItemID == "" {
		return agentproto.ItemDetailChunkResult{}, agentproto.ErrItemNotFound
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

	cleanTurnID := strings.TrimSpace(turnID)
	now := s.currentTime()
	resolvedTurnID := ""
	var encoded []byte
	var cachedHit bool
	if offset > 0 {
		resolvedTurnID, encoded, cachedHit = s.localHist.getItemDetail(sessionID, cleanTurnID, cleanItemID, now)
	}
	if !cachedHit {
		fullTurn, found, err := s.loadSingleHydratedTurn(ctx, sess, proj, cleanTurnID, cleanItemID, maxPullItemTextBytes, maxPullItemOutputBytes)
		if err != nil {
			return agentproto.ItemDetailChunkResult{}, err
		}
		if !found {
			return agentproto.ItemDetailChunkResult{}, agentproto.ErrItemNotFound
		}
		var target *agentproto.TurnItem
		for i := range fullTurn.Items {
			if fullTurn.Items[i].ID == cleanItemID {
				cp := cloneTurnItem(fullTurn.Items[i])
				cp.DetailTruncated = false
				tmp := []agentproto.TurnItem{cp}
				markExpandableItemDetails(tmp)
				cp = tmp[0]
				target = &cp
				break
			}
		}
		if target == nil {
			return agentproto.ItemDetailChunkResult{}, agentproto.ErrItemNotFound
		}
		encoded, err = json.Marshal(*target)
		if err != nil {
			return agentproto.ItemDetailChunkResult{}, err
		}
		resolvedTurnID = fullTurn.TurnID
	}

	total := len(encoded)
	if offset >= total {
		s.localHist.deleteItemDetail(sessionID, resolvedTurnID, cleanItemID)
		return agentproto.ItemDetailChunkResult{
			TurnID:     resolvedTurnID,
			ItemID:     cleanItemID,
			NextOffset: total,
			TotalBytes: total,
			HasMore:    false,
		}, nil
	}
	end := min(total, offset+maxBytes)
	hasMore := end < total
	if hasMore && !cachedHit {
		s.localHist.putItemDetail(sessionID, resolvedTurnID, cleanItemID, encoded, now)
	} else if !hasMore {
		s.localHist.deleteItemDetail(sessionID, resolvedTurnID, cleanItemID)
	}
	chunk := append([]byte(nil), encoded[offset:end]...)
	return agentproto.ItemDetailChunkResult{
		TurnID:     resolvedTurnID,
		ItemID:     cleanItemID,
		Chunk:      chunk,
		NextOffset: end,
		TotalBytes: total,
		HasMore:    hasMore,
	}, nil
}
