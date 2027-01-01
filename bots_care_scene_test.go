//go:build !ios && !android

package main

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
)

// TestBotCareScenes draws what the user cares about on a Bot's profile, and
// follows their words into the chat they wrote them in.
func TestBotCareScenes(t *testing.T) {
	for name, open := range map[string]func(t *testing.T) *botsScene{
		"mac":   func(t *testing.T) *botsScene { return newBotsScene(t, 1060, 760, nil) },
		"phone": func(t *testing.T) *botsScene { return newPhoneBotsScene(t, nil) },
	} {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			tx := s.a.msg()
			s.gw.Handle("agent.bots.interests.list", func(context.Context, string, json.RawMessage) (any, error) {
				ago := func(days int64) int64 { return s.at(10, 0) - days*86_400_000 }
				return agentproto.BotInterestsView{Reader: "b1", ReadMs: s.at(4, 6), Interests: []agentproto.Interest{
					{ID: "1", Subject: "Releases that go out without a hand on them", About: "One command, no surprises, and a word when it stops.", Kind: agentproto.InterestProject, State: agentproto.InterestActive,
						Days: []string{"2026-12-20", "2026-12-23", "2026-12-24"}, Quotes: []agentproto.InterestQuote{
							{Text: "the release stopped half way again", AtMs: ago(4), SessionID: "sess-1"},
							{Text: "can it go on by itself after the upload?", AtMs: ago(1), SessionID: "sess-1"},
						}},
					{ID: "2", Subject: "Moving to the new flat in Osaka", Kind: agentproto.InterestPlan, State: agentproto.InterestActive,
						Days: []string{"2026-12-19", "2026-12-22"}, Quotes: []agentproto.InterestQuote{{Text: "still no answer about the window", AtMs: ago(2), BotID: "b1", SessionID: "chat-b1"}}},
					{ID: "3", Subject: "Running again without a sore knee", Kind: agentproto.InterestWorry, State: agentproto.InterestActive, BotID: "b1", ByUser: true, UserMs: ago(3)},
					{ID: "4", Subject: "A heat pump that is quiet at night", Kind: agentproto.InterestQuestion, State: agentproto.InterestResting,
						Days: []string{"2026-12-10", "2026-12-11"}, Quotes: []agentproto.InterestQuote{{Text: "good, we take the quiet one", AtMs: ago(9), SessionID: "sess-1"}}},
				}}, nil
			})
			openDesktopBotChat(s.a, s.gw, s.tt, "", s.morning()...)
			s.a.botsUI().SetProfileOpen(true)
			s.frames(4)
			clickNamed(t, s.tt, ui.RoleButton, tx.BotsCare())
			s.shot(t, "22-care-"+name)
			clickNamed(t, s.tt, ui.RoleButton, "Releases that go out without a hand on them")
			s.shot(t, "22-care-why-"+name)
			if !s.tt.HasText(tx.BotsCareQuote("the release stopped half way again")) {
				t.Fatalf("the row does not say why: %q", s.tt.Texts())
			}
			clickNamed(t, s.tt, ui.RoleButton, tx.BotsCareAdd())
			s.shot(t, "22-care-add-"+name)
			clickNamed(t, s.tt, ui.RoleButton, tx.BotsCancel())
			clickNamed(t, s.tt, ui.RoleButton, tx.BotsCareOpenChat())
			s.frames(6)
			if got := phoneFocusedChatSession(s.a); got != "sess-1" || s.a.wsCtrl().EnsureLayout().InBots() {
				t.Fatalf("the words lead to %q", got)
			}
			s.shot(t, "22-care-chat-"+name)
		})
	}
}
