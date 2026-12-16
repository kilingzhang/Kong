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
		if info.Role == ui.RoleButton && info.Name == s.a.msg().BotsProfileOpen("Assistant") && info.Bounds.W == 36 && info.Bounds.H == 36 {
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
			s.tt.ClickAt(pic.X+pic.W/2, pic.Y+pic.H/2)
			s.frames(3)
			if _, open := s.tt.AccessByRole(ui.RoleButton, s.a.msg().BotsProfileClose()); !open {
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
