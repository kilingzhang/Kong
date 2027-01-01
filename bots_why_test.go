//go:build !ios && !android

package main

import (
	"context"
	"encoding/json"
	"github.com/egoist/mygo/ui"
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
			tx := s.a.tx()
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
				s.tt.MoveTo(ui.Point{X: at.X + at.W/2, Y: at.Y + at.H/2})
				s.tt.Frame()
				n, x, y := whys()
				if n != 1 {
					t.Fatalf("%d messages offer the reason, want only the Bot's own", n)
				}
				s.tt.ClickAt(ui.Point{X: x, Y: y})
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

// TestBotMessageNamesWhatItIsFor: what a Bot found of its own accord has a
// line under it that says what the user cares about made it look. The line
// opens the reason, where they call it useful, and nothing else asks why.
func TestBotMessageNamesWhatItIsFor(t *testing.T) {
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
			const said, subject = "I timed your last ten releases. Signing takes 40 of the 60 minutes, because every build signs twice. The fix is three lines, and I wrote them down for you.", "Releases that take an hour"
			const why = "You said three times this week that a release takes too long."
			openDesktopBotChat(s.a, s.gw, s.tt, "",
				agentproto.HydrateTurn{TurnID: "t1", Status: "completed", Items: []agentproto.TurnItem{
					userWrites("t1-user", "morning", s.at(9, 0)), botSays("t1-last", "morning. coffee first?", s.at(9, 0)),
				}},
				agentproto.HydrateTurn{TurnID: "job-1", Status: "completed", Items: []agentproto.TurnItem{
					{ID: "job-1", Kind: "scheduler_event", Status: "completed", SchedulerEvent: &agentproto.SchedulerEventMeta{
						Module: agentproto.SchedulerModuleBot, EventKind: agentproto.BotEventReport, TargetTurnID: "job-1", CreatedAtMs: s.at(9, 20),
						Bot: &agentproto.BotEventDetail{BotID: "b1", Status: agentproto.BotReportMessage, Text: said, SayingID: "say-1", Why: why, For: subject},
					}},
				}})
			tx := s.a.tx()
			line := tx.BotsBecauseCare(subject)
			if !s.tt.HasText(line) || s.tt.HasText(tx.BotsKnowWhy(why)) {
				t.Fatalf("the line does not show by itself: %q", s.tt.Texts())
			}
			s.shot(t, "28-because-"+name)
			at, _ := s.tt.Find(said)
			s.tt.MoveTo(ui.Point{X: at.X + at.W/2, Y: at.Y + at.H/2})
			s.tt.Frame()
			for _, info := range s.tt.AccessAll() {
				if info.Name == tx.BotsWhyNow() {
					t.Fatal("the reason is offered twice")
				}
				if info.Name == line && name == "phone" && info.Bounds.H < 44 {
					t.Fatalf("the line is %v high, too low for a finger", info.Bounds.H)
				}
			}
			if err := s.tt.Click(line); err != nil {
				t.Fatal(err)
			}
			s.frames(30)
			if !s.tt.HasText(tx.BotsKnowWhy(why)) {
				t.Fatalf("the reason does not show: %q", s.tt.Texts())
			}
			s.shot(t, "28-because-open-"+name)
			if err := s.tt.Click(tx.BotsKnowUseful()); err != nil {
				t.Fatal(err)
			}
			s.frames(6)
			if len(calls) != 1 || calls[0].ID != "say-1" || calls[0].Taken != agentproto.BotTakenUseful {
				t.Fatalf("the computer heard %+v", calls)
			}
			s.shot(t, "28-because-useful-"+name)
		})
	}
}
