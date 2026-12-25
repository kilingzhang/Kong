//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"slices"
	"strings"
	"time"
)

// olderTurnsTargetTurns is the most turns in a page of older turns, which
// also ends at pageBytes. They load in pages as the person scrolls up, so a
// session reaches its whole persisted history.
const olderTurnsTargetTurns = 24

// LoadOlderTurns returns the page of turns that precede beforeTurnID,
// ordered oldest to newest, adjacent to the caller's loaded history.
func (s *Service) LoadOlderTurns(ctx context.Context, sessionID, beforeTurnID string) (agentproto.OlderTurnsResult, error) {
	started := time.Now()
	sess, proj, ok := s.store.FindSessionAny(sessionID)
	if !ok {
		return agentproto.OlderTurnsResult{}, ErrSessionNotFound
	}
	res, err := s.loadOlderTurnsForSession(ctx, sess, proj, beforeTurnID)
	res.Turns = s.shownTurns(sessionID, res.Turns)
	fields := map[string]any{
		"session_id":     sessionID,
		"before_turn_id": beforeTurnID,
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

func (s *Service) loadOlderTurnsForSession(ctx context.Context, sess agentproto.Session, proj agentproto.Project, beforeTurnID string) (agentproto.OlderTurnsResult, error) {
	if len(sess.DistinctProviderEngines()) > 1 {
		return s.loadOlderMultiEngineTurns(ctx, sess, proj, beforeTurnID)
	}
	if older, handled := s.loadOlderLocalTurns(sess, beforeTurnID); handled {
		return older, nil
	}
	if (sess.ActiveNativeThreadID() == "" && len(sess.EarlierThreads) == 0) || strings.TrimSpace(beforeTurnID) == "" {
		return agentproto.OlderTurnsResult{}, nil
	}
	drv, ok := s.DriverForProfile(sess.UserSelection)
	if !ok || drv == nil {
		return agentproto.OlderTurnsResult{}, nil
	}
	hp, ok := drv.(HistoryPageProvider)
	if !ok {
		return agentproto.OlderTurnsResult{}, nil
	}
	return hp.LoadOlderTurns(ctx, sess, proj, beforeTurnID)
}

// LoadEarlierSteps returns the page of a turn's steps that precede
// beforeItemID, for a turn too large to come in one page. The computer reads
// the whole turn from its own history; only the page travels.
func (s *Service) LoadEarlierSteps(ctx context.Context, sessionID, turnID, beforeItemID string) (agentproto.OlderTurnsResult, error) {
	started := time.Now()
	sess, proj, ok := s.store.FindSessionAny(sessionID)
	if !ok {
		return agentproto.OlderTurnsResult{}, ErrSessionNotFound
	}
	turn, found, err := s.loadSingleHydratedTurn(ctx, sess, proj, strings.TrimSpace(turnID), "", maxHydrateItemTextBytes, maxItemOutputBytes)
	if err != nil {
		return agentproto.OlderTurnsResult{}, err
	}
	if !found {
		return agentproto.OlderTurnsResult{}, agentproto.ErrItemNotFound
	}
	var events []persistedSchedulerEvent
	for _, rec := range s.loadPersistedSchedulerEvents(sess.ID) {
		if firstNonEmptyString(rec.TurnID, rec.Meta.TargetTurnID) == turn.TurnID {
			events = append(events, rec)
		}
	}
	turns := overlaySchedulerEventRecords(events, []agentproto.HydrateTurn{cloneHydrateTurn(turn)})
	stripConversationContextFromTurns(turns, sess)
	page, ok := pageSteps(FoldTurns(turns)[0], beforeItemID)
	if !ok {
		return agentproto.OlderTurnsResult{}, agentproto.ErrItemNotFound
	}
	s.diagEvent("agent", "earlier_steps", map[string]any{
		"session_id": sessionID,
		"turn_id":    turnID,
		"steps":      len(page.Items),
		"elapsed_ms": time.Since(started).Milliseconds(),
	})
	return agentproto.OlderTurnsResult{Turns: []agentproto.HydrateTurn{page}, BeforeItemID: beforeItemID}, nil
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
		if len(sess.EarlierThreads) == 0 {
			return agentproto.HydrateTurn{}, false, nil
		}
	}

	if threadID == "" && len(sess.EarlierThreads) == 0 {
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

// Steps asked for together are the ones a chat shows, before anyone opened
// them. The reply holds as many as fit stepsBytes and leaves out any larger
// than stepBytes, which waits until someone does.
const (
	stepsBytes = 512 << 10
	stepBytes  = 64 << 10
)

// LoadItemDetails returns steps of a turn that the session opened with in
// short, with all they hold: one whole, however large, or as many of several
// as fit one reply.
func (s *Service) LoadItemDetails(ctx context.Context, sessionID, turnID string, itemIDs ...string) (agentproto.ItemDetailResult, error) {
	sess, proj, ok := s.store.FindSessionAny(sessionID)
	if !ok {
		return agentproto.ItemDetailResult{}, ErrSessionNotFound
	}
	one := ""
	if len(itemIDs) < 2 {
		one = strings.TrimSpace(strings.Join(itemIDs, ""))
		if one == "" {
			return agentproto.ItemDetailResult{}, agentproto.ErrItemNotFound
		}
		itemIDs = []string{one}
	}
	turn, found, err := s.loadSingleHydratedTurn(ctx, sess, proj, strings.TrimSpace(turnID), one, maxPullItemTextBytes, maxPullItemOutputBytes)
	if err != nil {
		return agentproto.ItemDetailResult{}, err
	}
	var items []agentproto.TurnItem
	size := 0
	for _, it := range turn.Items {
		if !slices.Contains(itemIDs, it.ID) {
			continue
		}
		if one == "" {
			raw, err := json.Marshal(it)
			if err != nil || len(raw) > stepBytes || size+len(raw) > stepsBytes {
				continue
			}
			size += len(raw)
		}
		it = cloneTurnItem(it)
		it.DetailTruncated = false
		items = append(items, it)
	}
	markExpandableItemDetails(items)
	res := agentproto.ItemDetailResult{TurnID: turn.TurnID, Items: items}
	if one == "" {
		return res, nil
	}
	if !found || len(items) == 0 {
		return agentproto.ItemDetailResult{}, agentproto.ErrItemNotFound
	}
	res.ItemID, res.Item, res.Items = one, items[0], nil
	return res, nil
}
