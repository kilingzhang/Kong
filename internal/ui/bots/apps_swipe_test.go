package bots

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
)

// TestPhoneAppsSwipeBack swipes from an app and from the form for any other one
// to the list of the apps, which is where it was.
func TestPhoneAppsSwipeBack(t *testing.T) {
	a := newFakeApp(bot("a1", "Assistant", primary))
	a.list.Apps = []agentproto.BotApp{{ID: "n1", CatalogID: "notion", Name: "Notion", Type: agentproto.BotAppRemote, Accounts: []agentproto.BotAppAccount{{ID: "1", State: agentproto.BotAppReady}}}}
	ctl := New(a)
	ctl.OpenApps()
	tt := appsTester(t, a, ctl, false)
	tt.Resize(390, 844)
	tt.SetPreferences(ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true})
	run := func(n int) {
		for range n {
			tt.Advance(16 * time.Millisecond)
			tt.Frame()
		}
	}
	drag := func(x, y, dx float32) {
		tt.FingerDown(ui.Point{X: x, Y: y})
		run(3)
		for i := range 10 {
			tt.Advance(16 * time.Millisecond)
			tt.FingerMove(ui.Point{X: x + dx*float32(i+1)/10, Y: y + 4})
			tt.Frame()
		}
	}
	// A small phone, whose list scrolls.
	tt.Resize(390, 620)
	run(4)
	ctl.apps.listScroll.ScrollTo(0, 40)
	run(4)
	for _, part := range []struct {
		name string
		open func()
	}{{appsCustom, func() { ctl.showApps(appsCustom) }}, {appsApp, func() { ctl.showApp("n1") }}} {
		for _, from := range [][3]float32{{130, 400, 230}, {6, 400, 240}, {130, 240, 230}} {
			part.open()
			run(30)
			if ctl.apps.view != part.name {
				t.Fatalf("on %q, want %q", ctl.apps.view, part.name)
			}
			drag(from[0], from[1], 150)
			shot(tt, "bots-apps-swipe-"+part.name+".png")
			tt.FingerCancel()
			run(30)
			if ctl.apps.view != part.name {
				t.Fatalf("a swipe the system took away left %q", part.name)
			}
			drag(from[0], from[1], from[2])
			tt.FingerUp(ui.Point{X: from[0] + from[2], Y: from[1] + 4})
			run(30)
			if ctl.apps.view != appsList || !ctl.apps.open {
				t.Fatalf("%s: a swipe from %v leads to %q, open %v", part.name, from[:2], ctl.apps.view, ctl.apps.open)
			}
		}
	}
	if y := ctl.apps.listScroll.Y(); y < 20 {
		t.Errorf("the list is at %v, not where it was left", y)
	}
}
