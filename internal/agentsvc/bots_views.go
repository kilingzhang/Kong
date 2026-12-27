//go:build !ios && !android

package agentsvc

import (
	"slices"
	"sort"

	"kong/internal/agentproto"
)

// What the apps show of the bots: the list, and one bot with how it stands.

// ListBots returns every bot with its computed state.
func (s *Service) ListBots() agentproto.BotListResult {
	out := agentproto.BotListResult{Bots: []agentproto.BotView{}, TimeZone: agentproto.ServerLocalTimeZoneName()}
	if s == nil || s.bots == nil {
		return out
	}
	out.Apps, out.Secrets = s.bots.apps.Known(), s.bots.secrets.Known()
	m := s.bots
	m.mu.Lock()
	if m.meta.TimeZone != "" {
		out.TimeZone, out.TimeZoneSetting = m.meta.TimeZone, m.meta.TimeZone
	}
	if len(m.bots) == 0 {
		m.mu.Unlock()
		return out
	}
	bots := make([]agentproto.Bot, 0, len(m.bots))
	for _, b := range m.bots {
		bots = append(bots, *b)
	}
	m.mu.Unlock()
	snap := s.Index()
	for _, b := range bots {
		out.Bots = append(out.Bots, s.composeBotView(b, snap))
	}
	sort.SliceStable(out.Bots, func(i, j int) bool {
		a, b := out.Bots[i], out.Bots[j]
		switch {
		case a.Order != b.Order:
			return a.Order < b.Order
		case a.CreatedAt != b.CreatedAt:
			return a.CreatedAt < b.CreatedAt
		}
		return a.ID < b.ID
	})
	return out
}

func (s *Service) botView(botID string) (agentproto.BotView, error) {
	b, ok := s.Bot(botID)
	if !ok {
		return agentproto.BotView{}, agentproto.ErrBotNotFound
	}
	return s.composeBotView(b, s.Index()), nil
}

// composeBotView fills the values the home host computes from sessions, routines, messages, and offers.
func (s *Service) composeBotView(b agentproto.Bot, snap agentproto.IndexSnapshot) agentproto.BotView {
	v := agentproto.BotView{Bot: b, State: agentproto.BotStateQuiet}
	var chat *agentproto.Session
	working := false
	for i := range snap.Sessions {
		sess := &snap.Sessions[i]
		if sess.BotID != b.ID || sess.ArchivedAt != nil {
			continue
		}
		if sess.ID == b.ChatSessionID {
			chat = sess
		}
		working = working || sess.HasActiveWork()
	}
	for _, sess := range s.workElsewhere(b.ID) {
		working = working || sess.ArchivedAt == nil && sess.HasActiveWork()
	}
	if chat != nil {
		v.Profile = chat.EffectiveUserSelection()
		v.RuntimeMode = agentproto.NormalizeRuntimeMode(chat.RuntimeMode)
	}
	s.bots.mu.Lock()
	s.fillBotActivityLocked(&v, chat)
	v.Routines = s.botRoutineViewsLocked(b.ID)
	v.Offers = slices.Clone(s.bots.meta.Offers[b.ID])
	v.Pats = slices.Clone(s.bots.meta.Pats[b.ID])
	v.Reactions = slices.Clone(s.bots.meta.Reactions[b.ID])
	waits := s.botWaitsForUserLocked(b.ID)
	if st := s.bots.meta.CheckIns[b.ID]; st != nil {
		v.CheckedInAtMs = st.LastWokeMs
	}
	s.bots.mu.Unlock()
	if b.HasLife() {
		v.Mood, v.Awake = s.botIs(b.ID)
	}
	v.Folder, v.Files = s.bots.files.list(b.ID)
	switch {
	case v.AttentionCount > 0:
		v.State = agentproto.BotStateNeedsYou
	case working:
		v.State = agentproto.BotStateWorking
	case waits:
		v.State = agentproto.BotStateNeedsYou
	}
	return v
}
