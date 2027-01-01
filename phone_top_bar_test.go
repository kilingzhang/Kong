package main

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

// The names and the buttons at the top of the phone's tabs stand beside one
// another at every interface scale, and none is cut off.
func TestPhoneTopBarsFitAtEveryScale(t *testing.T) {
	tabs := []kit.PhoneRootTab{kit.PhoneTabBots, kit.PhoneTabTasks, kit.PhoneTabSessions, kit.PhoneTabUsage}
	for _, lang := range []string{"en", "zh-Hans"} {
		a, gw, tt, _ := newMobileHomeTestApp(t)
		seedPhoneBots(a, gw)
		a.prefs.Interface.Language = lang
		tx := a.tx()
		tt.SetInsets(20, 0, 0, 0)
		for _, w := range []float32{375, 402} {
			tt.Resize(w, 667)
			for _, scale := range []float64{100, 110, 125, 150} {
				a.prefs.Interface.UIScale = scale
				for _, tab := range tabs {
					a.wsCtrl().PhoneShell.Tab = tab
					for range 4 {
						tt.Frame()
					}
					at := fmt.Sprintf("%s, %.0f wide at %.0f%%, tab %d", lang, w, scale, tab)
					settings, ok := tt.AccessByRole(ui.RoleButton, tx.SidebarOpenSettings())
					if !ok {
						t.Fatalf("%s: no Settings", at)
					}
					if settings.Bounds.W < kit.MinTouchTarget-.5 {
						t.Errorf("%s: Settings is cut off: %+v", at, settings.Bounds)
					}
					if tab != kit.PhoneTabTasks {
						continue
					}
					page, ok := tt.AccessByRole(ui.RoleButton, tx.FlowTitle())
					filter := settings.Bounds.X - kit.MinTouchTarget - 2
					if !ok || page.Bounds.W < 60 || page.Bounds.X+page.Bounds.W > filter {
						t.Errorf("%s: %q at %+v, the buttons begin at %.0f", at, tx.FlowTitle(), page.Bounds, filter)
					}
				}
			}
		}
	}
}

// What fits itself to its width does so again after the window changed, with
// nothing else moving.
func TestPhoneDockFitsAfterTheWindowChanged(t *testing.T) {
	a, gw, tt, tx := newMobileHomeTestApp(t)
	seedPhoneBots(a, gw)
	a.wsCtrl().PhoneShell.Tab = kit.PhoneTabSessions
	tt.Resize(430, 932)
	for range 4 {
		tt.Frame()
	}
	tt.Resize(375, 667)
	tt.Frame()
	usage, ok := tt.AccessByRole(ui.RoleTab, tx.MobileTabUsage())
	search, found := tt.AccessByRole(ui.RoleButton, tx.PaletteTitle())
	if !ok || !found {
		t.Fatalf("no Usage tab or no search button: %v %v", ok, found)
	}
	if usage.Bounds.X+usage.Bounds.W > search.Bounds.X {
		t.Fatalf("the Usage tab %+v lies on the search button %+v", usage.Bounds, search.Bounds)
	}
}
