//go:build !ios && !android

package main

import (
	"os"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// The arrow beside Keep waiting offers other waits and one of the user's own,
// and the button then repeats the last choice.
func TestKeepWaitingOffersOtherWaits(t *testing.T) {
	dir := os.Getenv("KONG_RENDER_DIR")
	for _, c := range []struct {
		name          string
		desktop, dark bool
		lang          string
		w, h          float32
	}{
		{"desktop", true, false, "zh-Hans", 1200, 840},
		{"desktop-dark", true, true, "en", 1200, 840},
		{"phone", false, false, "zh-Hans", 393, 852},
	} {
		t.Run(c.name, func(t *testing.T) {
			a, _, _, sess, blk, _ := newMobileAdaptiveTestApp(t, c.desktop)
			a.prefs.Interface.Language = c.lang
			a.setLanguage(c.lang)
			a.prefs.Interface.Scheme = 1
			if c.dark {
				a.prefs.Interface.Scheme = 2
			}
			a.invalidateThemeCache()
			tx := a.tx()
			seedLongScrollSession(t, a, sess.ID, t.TempDir(), 4)
			a.chatCtrl().SwitchBlockSession(blk, sess.ID)
			prefs := ui.Preferences{Pointer: ui.PointerFine, ReduceMotion: true}
			if !c.desktop {
				prefs = ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
			}
			tt := ui.NewTesterWith(a.inWindow(), c.w, c.h, ui.TesterOptions{Now: time.Now(), Preferences: prefs, Dark: c.dark})
			t.Cleanup(tt.Close)
			if dir != "" {
				tt.SetScale(2)
			}
			sessions := a.chatCtrl().State.Index.Sessions
			for i := range sessions {
				if s := &sessions[i]; s.ID == sess.ID {
					s.Status = "running"
					s.TurnStall = &agentproto.SessionStallState{SinceMs: tt.Now().Add(-31 * time.Minute).UnixMilli(), Command: "Run schedule"}
				}
			}
			frames := func() {
				for range 4 {
					tt.Frame()
				}
			}
			click := func(name string) {
				t.Helper()
				b, ok := tt.AccessByRole(ui.RoleButton, name)
				if !ok {
					t.Fatalf("no button %q", name)
				}
				tt.ClickAt(ui.Point{X: b.Bounds.X + b.Bounds.W/2, Y: b.Bounds.Y + b.Bounds.H/2})
				frames()
			}
			frames()
			saveMobileRenderPNG(t, dir, "keep-waiting-"+c.name+"-closed", tt)

			click(tx.AgentKeepWaitingMore())
			saveMobileRenderPNG(t, dir, "keep-waiting-"+c.name+"-menu", tt)
			for _, n := range tt.AccessAll() {
				if n.Role == ui.RoleButton && n.Name == tx.AgentKeepWaitingHours(8) && (n.Bounds.X < 0 || n.Bounds.X+n.Bounds.W > c.w || n.Bounds.Y+n.Bounds.H > c.h) {
					t.Fatalf("the menu leaves the window: %+v", n.Bounds)
				}
			}
			line, _ := tt.AccessByRole(ui.RoleButton, tx.AgentKeepWaitingHours(8))
			start, ok := tt.AccessByRole(ui.RoleButton, tx.AgentKeepWaitingStart())
			if !ok || start.Bounds.X+start.Bounds.W > line.Bounds.X+line.Bounds.W {
				t.Fatalf("the start button is cut off: start=%+v line=%+v", start.Bounds, line.Bounds)
			}
			click(tx.AgentKeepWaitingHours(2))
			if got := a.prefs.Interface.KeepWaitingMinutes; got != 120 {
				t.Fatalf("picking 2 hours kept %d minutes", got)
			}
			if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentTurnStallContinueButton("2h")); !ok {
				t.Fatal("the button should offer the last choice")
			}

			click(tx.AgentKeepWaitingMore())
			// A wait that is too short cannot be started.
			field, ok := tt.AccessByRole(ui.RoleTextField, tx.AgentKeepWaitingCustom())
			if !ok {
				t.Fatal("no field for the user's own wait")
			}
			tt.ClickAt(ui.Point{X: field.Bounds.X + field.Bounds.W/2, Y: field.Bounds.Y + field.Bounds.H/2})
			frames()
			tt.Type("5")
			frames()
			click(tx.AgentKeepWaitingStart())
			if got := a.prefs.Interface.KeepWaitingMinutes; got != 120 {
				t.Fatalf("5 minutes should not be taken, kept %d", got)
			}
			tt.ClickAt(ui.Point{X: field.Bounds.X + field.Bounds.W/2, Y: field.Bounds.Y + field.Bounds.H/2})
			tt.Type("0")
			frames()
			saveMobileRenderPNG(t, dir, "keep-waiting-"+c.name+"-own", tt)
			click(tx.AgentKeepWaitingStart())
			if got := a.prefs.Interface.KeepWaitingMinutes; got != 50 {
				t.Fatalf("typing 50 minutes kept %d", got)
			}
			if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentTurnStallContinueButton(kit.FormatSidebarDuration(tx, 50*time.Minute))); !ok {
				t.Fatal("the button should offer the user's own wait")
			}
		})
	}
}
