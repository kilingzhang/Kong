//go:build !ios && !android

package main

import (
	"context"
	"encoding/json"
	"testing"

	"kong/internal/agentproto"
)

// TestBotChatSaysWhyNow: a message a Bot sent of its own accord can be asked
// why now, and called useful or not needed. A message that answers the user
// offers neither.
func TestBotChatSaysWhyNow(t *testing.T) {
	for name, open := range map[string]func(t *testing.T) *botsScene{
		"mac":   func(t *testing.T) *botsScene { return newBotsScene(t, 1060, 640, nil) },
		"phone": func(t *testing.T) *botsScene { return newPhoneBotsScene(t, nil) },
	} {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			var calls []agentproto.BotSayingReactInput
			s.gw.Handle("agent.bots.sayings.react", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
				var in agentproto.BotSayingReactInput
				err := json.Unmarshal(raw, &in)
				calls = append(calls, in)
				return map[string]any{"ok": true}, err
			})
			const said, why = "The staging deploy failed on the database step.", "You are waiting to ship and have not opened that session."
			openDesktopBotChat(s.a, s.gw, s.tt, "",
				agentproto.HydrateTurn{TurnID: "t1", Status: "completed", Items: []agentproto.TurnItem{
					userWrites("t1-user", "morning", s.at(9, 0)), botSays("t1-last", "morning. coffee first?", s.at(9, 0)),
				}},
				agentproto.HydrateTurn{TurnID: "job-1", Status: "completed", Items: []agentproto.TurnItem{
					{ID: "job-1", Kind: "scheduler_event", Status: "completed", SchedulerEvent: &agentproto.SchedulerEventMeta{
						Module: agentproto.SchedulerModuleBot, EventKind: agentproto.BotEventReport, TargetTurnID: "job-1", CreatedAtMs: s.at(9, 20),
						Bot: &agentproto.BotEventDetail{BotID: "b1", Status: agentproto.BotReportMessage, Text: said, SayingID: "say-1", Why: why},
					}},
				}})
			tx := s.a.msg()
			whys := func() (n int, x, y float32) {
				for _, info := range s.tt.AccessAll() {
					if info.Name == tx.BotsWhyNow() {
						n, x, y = n+1, info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2
					}
				}
				return
			}
			if name == "phone" {
				if err := s.tt.RightClick(said); err != nil {
					t.Fatal(err)
				}
				s.frames(30)
				if err := s.tt.Click(tx.BotsWhyNow()); err != nil {
					t.Fatalf("%v: %q", err, s.tt.Texts())
				}
			} else {
				at, ok := s.tt.Find(said)
				if !ok {
					t.Fatalf("%q does not show", said)
				}
				s.tt.Move(at.X+at.W/2, at.Y+at.H/2)
				s.tt.Frame()
				n, x, y := whys()
				if n != 1 {
					t.Fatalf("%d messages offer the reason, want only the Bot's own", n)
				}
				s.tt.ClickAt(x, y)
			}
			s.frames(30)
			if !s.tt.HasText(tx.BotsKnowWhy(why)) {
				t.Fatalf("the reason does not show: %q", s.tt.Texts())
			}
			s.shot(t, "27-why-now-"+name)
			if err := s.tt.Click(tx.BotsKnowNotNeeded()); err != nil {
				t.Fatal(err)
			}
			s.frames(6)
			if len(calls) != 1 || calls[0].BotID != "b1" || calls[0].ID != "say-1" || calls[0].Taken != agentproto.BotTakenUnneeded {
				t.Fatalf("the computer heard %+v", calls)
			}
			if !s.tt.HasText(tx.BotsWhyNoted()) || s.tt.HasText(tx.BotsKnowUseful()) {
				t.Fatalf("after calling it not needed: %q", s.tt.Texts())
			}
			s.shot(t, "27-why-noted-"+name)
		})
	}
}
