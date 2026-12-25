//go:build !ios && !android

package main

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
)

// TestNewChatPageComesToRest checks that a page left open costs nothing: its
// star map stands still and nothing builds the view again, until the user is
// back.
func TestNewChatPageComesToRest(t *testing.T) {
	for _, phone := range []bool{false, true} {
		name := "desktop"
		if phone {
			name = "phone"
		}
		t.Run(name, func(t *testing.T) {
			scrubMobileHomeTestEnv(t)
			t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
			a := newApp()
			a.prefs.Interface.Motion = int(kit.MotionSnappy)
			a.motion = int(kit.MotionSnappy)
			a.setTestGateway(newFakeGateway(localServerID))
			builds := 0
			view := func(c *ui.Context) { builds++; a.view(c) }
			var tt *ui.Tester
			if phone {
				desktop := false
				a.wsCtrl().NavB.PlatformDesktopOverride = &desktop
				a.wsCtrl().EnsureLayout()
				a.wsCtrl().ReturnToPhoneSessionList(nil)
				a.chatCtrl().ApplyAgentIndex(scaleBenchIndex(5))
				tt = ui.NewTesterWith(func(c *ui.Context) {
					a.applyTheme(c)
					a.wsCtrl().UpdateViewportProfile(c)
					view(c)
				}, 390, 844, ui.TesterOptions{Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true}})
				tt.SetInsets(59, 0, 34, 0)
				tt.Frame()
				a.chatCtrl().TriggerShortcutNewSession()
			} else {
				a.chatCtrl().ApplyAgentIndex(scaleBenchIndex(5))
				tt = ui.NewTester(view, 1360, 840)
			}
			tt.Frame()
			sky := func() (elapsed float64) {
				for _, pv := range a.chatCtrl().State.Panes {
					elapsed += pv.Cosmos.Elapsed()
				}
				return elapsed
			}
			tt.Advance(5 * time.Second)
			if sky() < 1 {
				t.Fatalf("the star map moved %.2fs in 5 s, want it alive on a page just opened", sky())
			}
			tt.Advance(time.Minute)

			stood, built := sky(), builds
			tt.Advance(time.Minute)
			if sky() != stood || builds != built {
				t.Fatalf("a page left alone moved its star map by %.2fs and was built %d times in a minute, want neither", sky()-stood, builds-built)
			}
			if phone {
				return
			}
			tt.Move(700, 120)
			tt.Advance(2 * time.Second)
			if moved := sky() - stood; moved < 0.5 {
				t.Fatalf("with the pointer back the star map moved %.2fs in 2 s, want it awake", moved)
			}
		})
	}
}
