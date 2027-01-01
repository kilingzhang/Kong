//go:build !ios && !android

package main

import (
	"context"
	"encoding/json"
	"github.com/egoist/mygo/ui"
	"slices"
	"testing"

	"kong/internal/agentproto"
)

// TestBotChatShowsReactions checks the emoji on what the user wrote: the one
// the Bot chose, the sign that it is at work, and none for plain talk. A reply
// that only says the last one again does not show.
func TestBotChatShowsReactions(t *testing.T) {
	for name, open := range map[string]func(t *testing.T) *botsScene{
		"mac":   func(t *testing.T) *botsScene { return newBotsScene(t, 1060, 900, nil) },
		"phone": func(t *testing.T) *botsScene { return newPhoneBotsScene(t, nil) },
	} {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			react := agentproto.TurnItem{ID: "t1-react", Kind: "mcp_tool", ToolServer: "kong-ctrlmcp", ToolName: "bot_react", Output: `{"emoji":"🎉"}`, Status: "completed"}
			side := agentproto.TurnItem{ID: "t3-side", Kind: "scheduler_event", Status: "completed", SchedulerEvent: &agentproto.SchedulerEventMeta{
				Module: agentproto.SchedulerModuleBot, EventKind: agentproto.BotEventSideReply, TargetTurnID: "t3", CreatedAtMs: s.at(9, 5),
				Bot: &agentproto.BotEventDetail{Status: agentproto.BotReportMessage, Text: "Still on it, two of three shots are done", Quote: "how far are you"},
			}}
			aside := userWrites("t3-user2", "how far are you", s.at(9, 5))
			aside.Source = agentproto.TurnItemSourceBotAside // the work that goes on is not about it
			openDesktopBotChat(s.a, s.gw, s.tt, "",
				agentproto.HydrateTurn{TurnID: "t1", Status: "completed", Items: []agentproto.TurnItem{
					userWrites("t1-user", "I got the job!!", s.at(9, 0)), react, botSays("t1-last", "WAIT. the design one??", s.at(9, 0)),
				}},
				agentproto.HydrateTurn{TurnID: "t2", Status: "completed", Items: []agentproto.TurnItem{
					userWrites("t2-user", "yes that one", s.at(9, 1)), botSays("t2-last", "knew it. dinner tonight, you're paying", s.at(9, 1)),
				}},
				agentproto.HydrateTurn{TurnID: "t3", Status: "completed", Items: []agentproto.TurnItem{
					userWrites("t3-user", "ha. find me the photos for the portfolio?", s.at(9, 3)),
					{ID: "t3-cmd", Kind: "command", Command: "ls ~/Pictures", Status: "completed", CompletedAtMs: s.at(9, 4)},
					aside, side,
					{ID: "t3-cmd2", Kind: "command", Command: "ls ~/Desktop", Status: "completed", CompletedAtMs: s.at(9, 5)},
					botSays("t3-last", "Still on it, two of three shots are done.", s.at(9, 6)),
				}})
			s.shot(t, "17-reactions-"+name)
			if !s.tt.HasText("🎉") || !s.tt.HasText("👀") {
				t.Errorf("reactions missing: %v", s.tt.Texts())
			}
			eyes, said := 0, 0
			for _, text := range s.tt.Texts() {
				switch text {
				case "👀":
					eyes++
				case "Still on it, two of three shots are done", "Still on it, two of three shots are done.":
					said++
				}
			}
			if eyes != 1 || said != 1 {
				t.Errorf("%d messages are marked as picked up and the answer shows %d times, want 1 and 1: %v", eyes, said, s.tt.Texts())
			}
		})
	}
}

// TestBotChatTakesReactions: the user puts an emoji on a message, theirs or the
// bot's, and takes it back with a click on it. An answer that comes after talk
// on the side, and the report of a job, say which message they are for.
func TestBotChatTakesReactions(t *testing.T) {
	for name, open := range map[string]func(t *testing.T) *botsScene{
		"mac":   func(t *testing.T) *botsScene { return newBotsScene(t, 1060, 900, nil) },
		"phone": func(t *testing.T) *botsScene { return newPhoneBotsScene(t, nil) },
	} {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			var calls []agentproto.BotReactInput
			s.gw.Handle("agent.bots.react", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
				var in agentproto.BotReactInput
				err := json.Unmarshal(raw, &in)
				calls = append(calls, in)
				return map[string]any{"ok": true}, err
			})
			aside := userWrites("t1-user2", "how was your night?", s.at(9, 2))
			aside.Source = agentproto.TurnItemSourceBotAside
			event := func(id, turn, kind, text, quote string, m int) agentproto.TurnItem {
				return agentproto.TurnItem{ID: id, Kind: "scheduler_event", Status: "completed", SchedulerEvent: &agentproto.SchedulerEventMeta{
					Module: agentproto.SchedulerModuleBot, EventKind: kind, TargetTurnID: turn, CreatedAtMs: s.at(9, m),
					Bot: &agentproto.BotEventDetail{Status: agentproto.BotReportMessage, Text: text, Quote: quote},
				}}
			}
			const ask = "Find me three flats near the park"
			openDesktopBotChat(s.a, s.gw, s.tt, "",
				agentproto.HydrateTurn{TurnID: "t1", Status: "completed", Items: []agentproto.TurnItem{
					userWrites("t1-user", ask, s.at(9, 0)),
					{ID: "t1-cmd", Kind: "command", Command: "ls", Status: "completed", CompletedAtMs: s.at(9, 1)},
					aside, event("side", "t1", agentproto.BotEventSideReply, "Slept like a log", "", 2),
					botSays("t1-last", "The list is under way in a session of its own.", s.at(9, 3)),
				}},
				agentproto.HydrateTurn{TurnID: "job-1", Status: "completed", Items: []agentproto.TurnItem{
					event("job-1", "job-1", agentproto.BotEventReport, "Three fit. The one on Elm Street has a balcony.", ask, 20),
				}})
			count := func(want string) (n int) {
				for _, text := range s.tt.Texts() {
					if text == want {
						n++
					}
				}
				return n
			}
			if n := count(ask); n != 3 {
				t.Fatalf("the message and its two quotes show %d times: %q", n, s.tt.Texts())
			}
			pick := func(message, emoji string) {
				t.Helper()
				if name == "phone" {
					if err := s.tt.RightClick(message); err != nil {
						t.Fatal(err)
					}
				} else {
					at, ok := s.tt.Find(message)
					if !ok {
						t.Fatalf("%q does not show", message)
					}
					s.tt.MoveTo(ui.Point{X: at.X + at.W/2, Y: at.Y + at.H/2})
					s.tt.Frame()
					var button *struct{ x, y, off float32 }
					for _, info := range s.tt.AccessAll() {
						if b := info.Bounds; info.Name == s.a.tx().BotsReact() {
							off := max(b.Y+b.H/2-at.Y-at.H/2, at.Y+at.H/2-b.Y-b.H/2)
							if button == nil || off < button.off {
								button = &struct{ x, y, off float32 }{b.X + b.W/2, b.Y + b.H/2, off}
							}
						}
					}
					if button == nil {
						t.Fatal("no button for emoji next to the message")
					}
					s.tt.ClickAt(ui.Point{X: button.x, Y: button.y})
				}
				for range 30 {
					s.tt.Frame()
				}
				s.shot(t, "26-pick-"+name)
				if err := s.tt.Click(s.a.tx().BotsReactionAdd(emoji)); err != nil {
					t.Fatalf("%v: %q", err, s.tt.Texts())
				}
				for range 30 {
					s.tt.Frame()
				}
			}
			const report = "Three fit. The one on Elm Street has a balcony."
			pick(report, "🎉")
			pick(ask, "👍")
			s.shot(t, "26-reacted-"+name)
			if count("🎉") != 1 || count("👍") != 1 {
				t.Fatalf("the emoji do not show: %q", s.tt.Texts())
			}
			if err := s.tt.Click(s.a.tx().BotsReactionRemove("🎉")); err != nil {
				t.Fatal(err)
			}
			s.tt.Frame()
			if count("🎉") != 0 {
				t.Fatal("it is still there after a click on it")
			}
			want := []agentproto.BotReactInput{
				{ID: "b1", Message: agentproto.ReactionKey("job-1", false, report), Emoji: "🎉"},
				{ID: "b1", Message: agentproto.ReactionKey("t1", true, ask), Emoji: "👍"},
				{ID: "b1", Message: agentproto.ReactionKey("job-1", false, report), Emoji: "🎉", Remove: true},
			}
			if !slices.Equal(calls, want) {
				t.Fatalf("the computer heard %+v", calls)
			}
		})
	}
}
