//go:build !ios && !android

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// bookingPage is what the Bot's browser shows in the pictures.
var bookingPage = sync.OnceValue(func() []byte {
	img := image.NewRGBA(image.Rect(0, 0, 1280, 800))
	fill := func(x, y, w, h int, c color.Color) {
		draw.Draw(img, image.Rect(x, y, x+w, y+h), image.NewUniform(c), image.Point{}, draw.Src)
	}
	ink, soft, line := color.RGBA{44, 48, 58, 255}, color.RGBA{170, 175, 184, 255}, color.RGBA{232, 235, 241, 255}
	fill(0, 0, 1280, 800, color.White)
	fill(0, 0, 1280, 72, color.RGBA{20, 70, 140, 255})
	fill(36, 26, 120, 20, color.White)
	fill(60, 110, 420, 26, ink)
	for i := range 3 {
		y := 170 + i*200
		fill(60, y, 1160, 180, line)
		fill(76, y+16, 220, 148, color.RGBA{196, 178, 150 + uint8(i*20), 255})
		fill(320, y+24, 280, 20, ink)
		fill(320, y+58, 420, 12, soft)
		fill(320, y+82, 360, 12, soft)
		fill(1060, y+112, 140, 44, color.RGBA{20, 70, 140, 255})
	}
	var out bytes.Buffer
	_ = jpeg.Encode(&out, img, nil)
	return out.Bytes()
})

// browses puts a page in the main Bot's browser and serves its picture.
func (s *botsScene) browses(scr agentproto.BotScreen) {
	scr.SessionID, scr.BotID, scr.Open, scr.Browser = "chat-b1", "b1", true, "Keel"
	s.screen(scr)
	s.gw.Handle("agent.bots.screens.frame", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var in agentproto.BotScreenFrameInput
		_ = json.Unmarshal(params, &in)
		frame := agentproto.BotScreenFrame{Seq: 1, Width: 1280, Height: 800, Screen: scr}
		if in.After == 0 {
			frame.JPEG = bookingPage()
		}
		return frame, nil
	})
}

// settle draws until what the app asked for is there.
func (s *botsScene) settle() {
	for range 40 {
		s.tt.Frame()
		time.Sleep(5 * time.Millisecond)
	}
}

func (s *botsScene) working() []agentproto.HydrateTurn {
	return append(s.morning(), agentproto.HydrateTurn{TurnID: "t3", Status: "in_progress", Items: s.search("in_progress")})
}

// TestBotsScreenScenes draws the Bot's screen beside the chat and over it.
func TestBotsScreenScenes(t *testing.T) {
	page := agentproto.BotScreen{URL: "https://www.booking.com/lisbon", Title: "Hotels in Lisbon", LastUsedMs: 9}
	t.Run("watch", func(t *testing.T) {
		s := newBotsScene(t, 1060, 640, func(v *agentproto.BotView) { v.State = agentproto.BotStateWorking })
		s.browses(page)
		openDesktopBotChat(s.a, s.gw, s.tt, "t3", s.working()...)
		s.settle()
		s.shot(t, "05-work-closed")
		s.a.botsUI().SetProfileOpen(true)
		s.settle()
		if !s.tt.HasText(s.a.tx().BotsScreenPlace("Keel", s.a.gwMgr().ServerLabel(localServerID))) {
			t.Fatalf("texts = %v", s.tt.Texts())
		}
		s.shot(t, "05-work-profile")
		clickNamed(t, s.tt, ui.RoleButton, s.a.tx().BotsComputerOpen())
		s.settle()
		s.shot(t, "05-watch")
		s.a.shell().QueueToast("error", "The page did not load", "booking.com did not answer.")
		s.shot(t, "05-watch-toast")
	})
	t.Run("take", func(t *testing.T) {
		s := newBotsScene(t, 1060, 640, nil)
		page := page
		page.User, page.Ask = true, "Pay for Casa do Largo, 3 nights, €414"
		page.Tabs = []agentproto.BotScreenTab{{Title: "Hotels in Lisbon", URL: page.URL, Active: true}, {Title: "Payment", URL: "https://pay.example.com"}}
		s.browses(page)
		openDesktopBotChat(s.a, s.gw, s.tt, "", s.pays(agentproto.BotAskOpen)...)
		s.settle()
		s.a.botsUI().OpenScreen("chat-b1", "chat-b1", false)
		s.settle()
		s.shot(t, "05-take")
	})
	t.Run("phone", func(t *testing.T) {
		s := newPhoneBotsScene(t, nil)
		page := page
		page.User, page.Ask = true, "Pay for Casa do Largo, 3 nights, €414"
		s.browses(page)
		openDesktopBotChat(s.a, s.gw, s.tt, "", s.pays(agentproto.BotAskOpen)...)
		s.settle()
		s.a.botsUI().SetProfileOpen(true)
		s.settle()
		s.shot(t, "phone-7-profile-screen")
		s.a.botsUI().OpenScreen("chat-b1", "chat-b1", false)
		s.settle()
		s.shot(t, "phone-8-take")
		// The keyboard takes the lower part of the screen, not the buttons.
		const keyboard = 336
		s.tt.SetInsets(59, 0, keyboard, 0)
		s.frames(4)
		if b, ok := s.tt.AccessByRole(ui.RoleButton, s.a.tx().BotsComputerKeyboard()); !ok || b.Bounds.Y+b.Bounds.H > 844-keyboard {
			t.Fatalf("the buttons are under the keyboard: %+v", b.Bounds)
		}
		s.shot(t, "phone-8-keyboard")
	})
}

// TestBotsStateScenes draws the moments between the main ones.
func TestBotsStateScenes(t *testing.T) {
	hello := "Hi, I'm Assistant. I keep an eye on your sessions on all your computers and tell you only what needs you.\n\nNothing needs you right now. What can I take off your hands first?"
	greet := func(s *botsScene) {
		openDesktopBotChat(s.a, s.gw, s.tt, "", botHelloTurn(time.Now().Add(-8*time.Second), hello))
	}
	t.Run("hello", func(t *testing.T) {
		s := newBotsScene(t, 1060, 640, func(v *agentproto.BotView) { v.Routines = nil })
		greet(s)
		s.shot(t, "09-hello")
	})
	t.Run("new-bot", func(t *testing.T) {
		s := newBotsScene(t, 1060, 640, nil)
		tx := s.a.tx()
		openDesktopBotChat(s.a, s.gw, s.tt, "")
		s.a.openBotChat(kit.QualifyServerEntityID(localServerID, "chat-b5"))
		s.settle()
		if !s.tt.HasText(tx.BotsMeetDoneHello("Fern")) || s.tt.HasText(tx.BotsSuggestNeedsMe()) {
			t.Fatalf("a new Bot asks for its job, and nothing else: %v", s.tt.Texts())
		}
		s.shot(t, "09-new-bot")
	})
	t.Run("phone-hello", func(t *testing.T) {
		s := newPhoneBotsScene(t, func(v *agentproto.BotView) { v.Routines = nil })
		greet(s)
		s.shot(t, "phone-9-hello")
	})
	t.Run("phone-unsent", func(t *testing.T) {
		s := newPhoneBotsScene(t, nil)
		openDesktopBotChat(s.a, s.gw, s.tt, "", s.morning()...)
		s.a.setTestGateway(nil)
		blk := s.a.wsCtrl().EnsureLayout().BotChatBlock()
		s.a.chatCtrl().AgentSubmitPrompt(blk.ID, "And book a table for two on Friday", false)
		s.shot(t, "phone-10-unsent")
	})
	t.Run("steps", func(t *testing.T) {
		s := newBotsScene(t, 1060, 640, nil)
		openDesktopBotChat(s.a, s.gw, s.tt, "", s.hotel()...)
		clickNamed(t, s.tt, ui.RoleButton, s.a.tx().BotsDidSites(3))
		s.shot(t, "14-steps")
	})
	t.Run("narrow", func(t *testing.T) {
		s := newBotsScene(t, 700, 640, nil)
		openDesktopBotChat(s.a, s.gw, s.tt, "", s.hotel()...)
		s.shot(t, "10-narrow")
		s.a.botsUI().SetProfileOpen(true)
		s.shot(t, "10-narrow-profile")
	})
	t.Run("chinese", func(t *testing.T) {
		s := newBotsScene(t, 1060, 640, func(v *agentproto.BotView) { v.State, v.AttentionCount = agentproto.BotStateNeedsYou, 1 })
		s.a.prefs.Interface.Language = "zh-Hans"
		openDesktopBotChat(s.a, s.gw, s.tt, "", s.pays(agentproto.BotAskOpen)...)
		s.a.botsUI().SetProfileOpen(true)
		s.shot(t, "11-chinese")
	})
	t.Run("glass", func(t *testing.T) {
		s := newBotsScene(t, 1060, 640, nil)
		s.a.material = 0
		s.a.prefs.Interface.SetEffectiveMaterial(kit.PlatformDesktop, 0)
		openDesktopBotChat(s.a, s.gw, s.tt, "", s.paid()...)
		s.a.botsUI().SetProfileOpen(true)
		s.shot(t, "12-glass")
	})
	t.Run("long", func(t *testing.T) {
		s := newBotsScene(t, 1060, 640, nil)
		openDesktopBotChat(s.a, s.gw, s.tt, "", s.hotel()...)
		blk := s.a.wsCtrl().EnsureLayout().BotChatBlock()
		dir := t.TempDir()
		for _, name := range []string{"passport.png", "balcony.png"} {
			img := image.NewRGBA(image.Rect(0, 0, 160, 120))
			draw.Draw(img, img.Bounds(), image.NewUniform(color.RGBA{120, 160, 200, 255}), image.Point{}, draw.Src)
			var out bytes.Buffer
			_ = png.Encode(&out, img)
			if err := os.WriteFile(filepath.Join(dir, name), out.Bytes(), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		s.a.chatCtrl().AgentAttachFiles(blk.ID, filepath.Join(dir, "passport.png"), filepath.Join(dir, "balcony.png"))
		pv := s.a.chatCtrl().State.EnsurePaneView(blk.ID)
		pv.Draft = strings.Repeat("Could you also check if the second one has a balcony and a late check-in? ", 5)
		s.settle()
		if !strings.Contains(pv.Draft, "passport.png") || !strings.Contains(pv.Draft, "late check-in") {
			t.Fatalf("the files and the words given in one moment are not both in the box: %q", pv.Draft)
		}
		s.shot(t, "13-long")
	})
}
