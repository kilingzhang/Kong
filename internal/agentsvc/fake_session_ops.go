//go:build !ios && !android

// Active spec: docs/specs/scheduling-and-sessions.md
package agentsvc

import (
	"context"
	"strings"
	"time"

	"kong/internal/usagesvc"
)

// NotifyProviderStatusChanged notifies listeners when a driver's capabilities, models, or commands update live.
func (s *Service) NotifyProviderStatusChanged(snap ProviderStatusSnapshot) {
	if s == nil {
		return
	}
	cb := s.callbacks.onProviderStatusChanged
	if cb != nil {
		cb(snap)
	}
}

// HydrateFakeDriverSession hydrates an EngineFake session from persisted local history and live stream state.
func (s *Service) HydrateFakeDriverSession(ctx context.Context, sess Session) (HydrateResult, error) {
	return s.hydrateLocalSession(ctx, sess, localHistoryNamespaceFake)
}

// LoadFakeDriverTurns loads persisted turns for an EngineFake session via HistoryProvider.
func (s *Service) LoadFakeDriverTurns(_ context.Context, sess Session) (HistorySnapshot, error) {
	return s.loadLocalHistorySnapshot(localHistoryNamespaceFake, sess, EngineFake), nil
}

// ForkFakeDriverSession forks an EngineFake session, copying persisted turns up to opts.LastTurnID when selected.
func (s *Service) ForkFakeDriverSession(ctx context.Context, sess Session, proj Project, opts ForkSessionOptions) (Session, IndexSnapshot, error) {
	effModel := firstNonEmptyString(opts.Model, sess.UserSelection.Model)
	effEffort := firstNonEmptyString(opts.ReasoningEffort, sess.UserSelection.Effort)
	effRuntime := NormalizeRuntimeMode(firstNonEmptyString(opts.RuntimeMode, sess.RuntimeMode))

	title := strings.TrimSpace(opts.Title)
	titleAuto := title == ""
	if titleAuto {
		title = ForkPlaceholderTitle(sess.Title)
	}

	srcHist := s.loadLocalHistory(localHistoryNamespaceFake, sess.ID)
	allTurns := srcHist.Turns
	if liveTurns, _ := s.overlayLiveStreamOnHydrate(sess.ID, "", allTurns); len(liveTurns) > len(allTurns) {
		allTurns = liveTurns
	}

	forkedTurns, isForkAtHead := sliceTurnsForFork(allTurns, opts)
	newNativeThreadID := ""
	srcNativeID := sess.ActiveNativeThreadID()
	sourceBusy := sess.Status == "running" || s.isTurnActive(sess.ID) || s.hasBackgroundWorkForSession(sess.ID, time.Now())
	if !opts.ExcludeTurns && srcNativeID != "" && isForkAtHead && !sourceBusy {
		if ps := s.activeProviderSession(sess.ID); ps != nil && ps.Alive() {
			if forkedID, err := ps.ForkSession(ctx, ProviderForkOptions{
				SourceNativeThreadID: srcNativeID,
				Cwd:                  proj.RootPath,
				Model:                effModel,
				Effort:               effEffort,
				RuntimeMode:          effRuntime,
			}); err == nil && strings.TrimSpace(forkedID) != "" {
				newNativeThreadID = strings.TrimSpace(forkedID)
			}
		}
	}

	forked, snap, err := s.store.CreateForkedSession(sess, newNativeThreadID, title, effModel, effEffort, effRuntime, titleAuto)
	if err != nil {
		return Session{}, IndexSnapshot{}, err
	}
	forked, snap = s.finalizeForkedLocalHistory(sess.ID, forked, snap, localHistoryNamespaceFake, newNativeThreadID, forkedTurns)
	s.notifyIndexChanged(snap)
	return forked, s.withPendingCounts(snap), nil
}

// AppendFakeCompactionItem persists and emits a compaction timeline card for manual /compact on an EngineFake session.
func (s *Service) AppendFakeCompactionItem(sessionID string, fromTokens, toTokens int64) {
	if s == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	nowMs := time.Now().UnixMilli()
	itemID := newID("compact")
	item := TurnItem{
		ID:                  itemID,
		Kind:                "compaction",
		Status:              "completed",
		StartedAtMs:         nowMs,
		CompletedAtMs:       nowMs,
		CompactedFromTokens: fromTokens,
		CompactedToTokens:   toTokens,
	}
	doc := s.loadLocalHistory(localHistoryNamespaceFake, sessionID)
	turnID := newID("turn")
	if len(doc.Turns) > 0 {
		last := &doc.Turns[len(doc.Turns)-1]
		turnID = last.TurnID
		last.Items = append(last.Items, item)
	} else {
		doc.Turns = append(doc.Turns, HydrateTurn{
			TurnID:        turnID,
			Status:        "completed",
			StartedAtMs:   nowMs,
			CompletedAtMs: nowMs,
			Items:         []TurnItem{item},
		})
	}
	s.saveLocalHistory(localHistoryNamespaceFake, sessionID, doc)
	s.emitEvent(SessionEvent{
		Type:      "item_completed",
		SessionID: sessionID,
		TurnID:    turnID,
		ItemID:    itemID,
		Status:    "completed",
		Item:      &item,
	})
	s.emitEvent(SessionEvent{
		Type:      "compacted",
		SessionID: sessionID,
		TurnID:    turnID,
		Status:    "completed",
	})
}

// UpdatePersistedFakeItem updates an already-persisted timeline item (such as a background command settling after turn_completed).
func (s *Service) UpdatePersistedFakeItem(sessionID, turnID string, item TurnItem) {
	if s == nil || strings.TrimSpace(sessionID) == "" || item.ID == "" {
		return
	}
	doc := s.loadLocalHistory(localHistoryNamespaceFake, sessionID)
	for ti := len(doc.Turns) - 1; ti >= 0; ti-- {
		if turnID != "" && doc.Turns[ti].TurnID != turnID {
			continue
		}
		for ii := range doc.Turns[ti].Items {
			if doc.Turns[ti].Items[ii].ID == item.ID {
				doc.Turns[ti].Items[ii] = cloneTurnItem(item)
				s.saveLocalHistory(localHistoryNamespaceFake, sessionID, doc)
				return
			}
		}
	}
}

// ReportFakeRateLimitWindow caches and notifies rate-limit listeners of a simulated Fake Agent quota window update.
func (s *Service) ReportFakeRateLimitWindow(label string, usedPct float64, resetAt string) {
	if s == nil {
		return
	}
	if strings.TrimSpace(label) == "" {
		label = "5h window"
	}
	lim := usagesvc.ProviderAccountLimits{
		Driver:     usagesvc.ProviderKind(EngineFake),
		AccountKey: "fake-demo",
		PlanType:   "sandbox",
		CheckedAt:  time.Now().Format(time.RFC3339),
		Windows: []usagesvc.LimitWindow{{
			ID:                 "session",
			Kind:               usagesvc.LimitWindowSession,
			Label:              label,
			UsedPercent:        usedPct,
			WindowDurationMins: 300,
			ResetsAt:           strings.TrimSpace(resetAt),
		}},
	}
	s.tokens.tokenMu.Lock()
	cp := lim
	cp.Windows = append([]usagesvc.LimitWindow(nil), lim.Windows...)
	s.tokens.fakeLimits = &cp
	s.tokens.tokenMu.Unlock()
	if s.callbacks.onRateLimitsUpdated != nil {
		s.callbacks.onRateLimitsUpdated(lim)
	}
}

// FakeUsageLimitsSnapshot returns the latest cached simulated Fake Agent quota window, if any.
func (s *Service) FakeUsageLimitsSnapshot() *usagesvc.ProviderAccountLimits {
	if s == nil {
		return nil
	}
	s.tokens.tokenMu.Lock()
	defer s.tokens.tokenMu.Unlock()
	if s.tokens.fakeLimits == nil {
		return nil
	}
	cp := *s.tokens.fakeLimits
	cp.Windows = append([]usagesvc.LimitWindow(nil), s.tokens.fakeLimits.Windows...)
	return &cp
}
