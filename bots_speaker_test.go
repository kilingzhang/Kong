//go:build !ios && !android

package main

import (
	"image"
	"image/color"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
)

// botPictures are the pictures of the Bot beside what it says, top to bottom.
func botPictures(s *botsScene) []ui.AccessInfo {
	var out []ui.AccessInfo
	for _, info := range s.tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == s.a.tx().BotsProfileOpen("Assistant") && info.Bounds.W > 35.9 && info.Bounds.H > 35.9 && info.Bounds.H < 36.1 {
			out = append(out, info)
		}
	}
	return out
}

func showsColor(img image.Image, want color.RGBA) bool {
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if color.RGBAModel.Convert(img.At(x, y)) == want {
				return true
			}
		}
	}
	return false
}

// TestBotChatShowsWhoSpeaks checks the pictures beside the bubbles: one for
// everything said in one go, and the Bot's opens its profile.
func TestBotChatShowsWhoSpeaks(t *testing.T) {
	for name, open := range map[string]func(t *testing.T) *botsScene{
		"mac":   func(t *testing.T) *botsScene { return newBotsScene(t, 1060, 900, nil) },
		"phone": func(t *testing.T) *botsScene { return newPhoneBotsScene(t, nil) },
	} {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			openDesktopBotChat(s.a, s.gw, s.tt, "", s.morning()...)
			s.frames(6)
			if got := len(botPictures(s)); got != 2 {
				t.Fatalf("the Bot spoke twice and has %d pictures", got)
			}
			if asked := s.gw.CallCount("agent.bots.user_picture.get"); asked != 1 {
				t.Errorf("asked %d times for the user's picture, want once", asked)
			}
			if !showsColor(s.tt.Image(), color.RGBA{R: 214, G: 232, B: 240, A: 255}) {
				t.Error("the user's picture does not show")
			}
			pic := botPictures(s)[0].Bounds
			s.tt.ClickAt(ui.Point{X: pic.X + pic.W/2, Y: pic.Y + pic.H/2})
			s.frames(3)
			if _, open := s.tt.AccessByRole(ui.RoleButton, s.a.tx().BotsProfileClose()); !open {
				t.Error("the Bot's picture does not open its profile")
			}
		})
	}
	// A card is nothing anybody said, so it has no picture.
	s := newBotsScene(t, 1060, 1200, nil)
	openDesktopBotChat(s.a, s.gw, s.tt, "", s.pays(agentproto.BotAskDone)...)
	s.frames(6)
	if got := len(botPictures(s)); got != 5 {
		t.Errorf("the Bot spoke five times, the last time with a card, and has %d pictures", got)
	}
}

// TestBotChatKeepsWhatTheBotMadeOnItsSide draws a picture the Bot made in a
// turn that began on another agent: the picture stands with what the Bot says,
// and the chat does not mention the agent.
func TestBotChatKeepsWhatTheBotMadeOnItsSide(t *testing.T) {
	for name, open := range map[string]func(t *testing.T) *botsScene{
		"mac":   func(t *testing.T) *botsScene { return newBotsScene(t, 1060, 900, nil) },
		"phone": func(t *testing.T) *botsScene { return newPhoneBotsScene(t, nil) },
	} {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			openDesktopBotChat(s.a, s.gw, s.tt, "", agentproto.HydrateTurn{TurnID: "t1", Status: "completed", Items: []agentproto.TurnItem{
				userWrites("t1-user", "Draw me the lighthouse.", s.at(9, 0)),
				{ID: "t1-switch", Kind: "scheduler_event", Status: "completed", SchedulerEvent: &agentproto.SchedulerEventMeta{
					Module: "switch", EventKind: agentproto.EventKindProviderSwitch, FromPhase: agentproto.EngineCodex, ToPhase: agentproto.EnginePi, CreatedAtMs: s.at(9, 0),
				}},
				{ID: "t1-img", Kind: "image_gen", Output: "Generated lighthouse.png", Status: "completed", CompletedAtMs: s.at(9, 1)},
				botSays("t1-last", "Here it is, at dusk.", s.at(9, 1)),
			}})
			s.shot(t, "16-made-"+name)
			said, ok := s.tt.Find("Here it is, at dusk.")
			made, shown := s.tt.Find(s.a.tx().AgentStepImageGenDone())
			if !ok || !shown || made.X > said.X || made.X < said.X-20 { // a bubble insets its text
				t.Errorf("the picture starts at %v (shown=%v), what the Bot says at %v", made.X, shown, said.X)
			}
			if got := len(botPictures(s)); got != 1 {
				t.Errorf("the Bot made a picture and spoke in one go, and has %d pictures", got)
			}
			for _, agent := range []string{s.a.tx().ComposerEngineCodex(), s.a.tx().ComposerEnginePi()} {
				if s.tt.HasText(agent) {
					t.Errorf("the chat mentions %s: %v", agent, s.tt.Texts())
				}
			}
		})
	}
}
