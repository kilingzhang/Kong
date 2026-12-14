//go:build !ios && !android

package agentsvc

import (
	"context"
	"kong/internal/agentproto"
	"strings"
	"time"
)

// olderTurnsTargetTurns is the most turns in a page of older turns, which
// also ends at pageBytes. They load in pages as the person scrolls up, so a
// session reaches its whole persisted history; each page's turns are whole.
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

// LoadItemDetail returns the full TurnItem identified by (turnID, itemID),
// for an item whose prose, thought, diff, or output the session opened with
// in short. It comes whole in one reply.
func (s *Service) LoadItemDetail(ctx context.Context, sessionID, turnID, itemID string) (agentproto.ItemDetailResult, error) {
	sess, proj, ok := s.store.FindSessionAny(sessionID)
	if !ok {
		return agentproto.ItemDetailResult{}, ErrSessionNotFound
	}
	cleanItemID := strings.TrimSpace(itemID)
	if cleanItemID == "" {
		return agentproto.ItemDetailResult{}, agentproto.ErrItemNotFound
	}
	fullTurn, found, err := s.loadSingleHydratedTurn(ctx, sess, proj, strings.TrimSpace(turnID), cleanItemID, maxPullItemTextBytes, maxPullItemOutputBytes)
	if err != nil {
		return agentproto.ItemDetailResult{}, err
	}
	if !found {
		return agentproto.ItemDetailResult{}, agentproto.ErrItemNotFound
	}
	for i := range fullTurn.Items {
		if fullTurn.Items[i].ID != cleanItemID {
			continue
		}
		item := cloneTurnItem(fullTurn.Items[i])
		item.DetailTruncated = false
		tmp := []agentproto.TurnItem{item}
		markExpandableItemDetails(tmp)
		return agentproto.ItemDetailResult{TurnID: fullTurn.TurnID, ItemID: cleanItemID, Item: tmp[0]}, nil
	}
	return agentproto.ItemDetailResult{}, agentproto.ErrItemNotFound
}
