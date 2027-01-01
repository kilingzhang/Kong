package main

import (
	"math"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/internal/ui/workspace"
)

const (
	// historySwipeTravel is how far two fingers move to go back or forth.
	historySwipeTravel = 80
	// historySwipeRests is how long they may rest and go on with it.
	historySwipeRests = 280 * time.Millisecond
)

// historySwipe is what two fingers on a trackpad have moved over the panes, to go
// back and forth through what those showed.
type historySwipe struct {
	// dir is where it leads, -1 back and 1 forward, and 0 while it leads nowhere.
	dir  int
	x, y float32
	at   time.Time
	// locked is set once it is clear where the fingers go, and ignored for the
	// rest of a movement that does not go back or forth.
	locked, ignored bool
}

// swipeLeads reports whether there is something to go to in the direction dir. At
// phone width back leaves the chat for the list, as the back button does.
func (a *app) swipeLeads(dir int) bool {
	if w := a.wsCtrl(); w.UsesPhoneSessionRoot() {
		return dir < 0 && w.CanPopPhoneRoot()
	}
	return a.chatCtrl().CanNavigateHistory(dir)
}

// handleContentHistoryGesture goes back and forth with two fingers on a trackpad.
// A wide block of code, a diff or a table under them keeps the movement, also at
// its end.
func (a *app) handleContentHistoryGesture(ev ui.ScrollEvent) bool {
	live.Quiet()
	c, w, g := ui.Current(), a.wsCtrl(), &a.swipe
	if w.NavB.TouchInputActive || !w.IsDesktopPlatform() || kit.HasTouchPointer() || !ev.Precise || ev.Mods != 0 || ev.Momentum {
		return false
	}
	now := c.Now()
	switch {
	case ev.Phase == ui.ScrollEnded || ev.Phase == ui.ScrollCanceled:
		took := g.dir != 0
		if *g = (historySwipe{}); took {
			live.Changed()
		}
		return took
	case ev.Phase == ui.ScrollBegan || now.Sub(g.at) > historySwipeRests:
		*g = historySwipe{}
	}
	if !g.locked && w.SwipesSidebar(ev) {
		return false
	}
	g.at = now
	if g.ignored {
		return false
	}
	if !g.locked && ev.DX != 0 && c.CanScrollUnderPointer(ev.DX, 0) {
		g.ignored = true
		return false
	}
	g.x, g.y = g.x+workspace.TrackpadSwipeDX(ev), g.y+ev.DY
	if !g.locked {
		x, y := math.Abs(float64(g.x)), math.Abs(float64(g.y))
		if x < 12 && y < 12 {
			return false
		}
		dir := 1
		if g.x < 0 {
			dir = -1
		}
		g.locked = true
		if x <= y*2 || !a.swipeLeads(dir) {
			g.ignored = true
			return false
		}
		g.dir = dir
	}
	if dir := g.dir; g.x*float32(dir) >= historySwipeTravel {
		*g = historySwipe{at: now}
		if w.UsesPhoneSessionRoot() {
			w.PopPhoneScreen()
		} else {
			a.chatCtrl().NavigateHistory(dir)
		}
	}
	live.Changed()
	return true
}

// historySwipeOverlay shows at the edge where a swipe leads, and how far it is.
func (a *app) historySwipeOverlay(p kit.Palette) {
	c, g := ui.Current(), &a.swipe
	far := func() float32 { return min(1, float32(math.Abs(float64(g.x)))/historySwipeTravel) }
	live.Sync(func() {
		if g.dir == 0 {
			return
		}
		if left := historySwipeRests - c.Now().Sub(g.at); left > 0 {
			live.Again(left)
		} else {
			*g = historySwipe{}
		}
	})
	live.From(func() int {
		if g.dir == 0 || far() < .12 || !a.swipeLeads(g.dir) {
			return 0
		}
		return g.dir
	}, func(dir int) {
		if dir == 0 {
			return
		}
		far := live.Of(far)
		in := func() float32 { return 10 + 12*far() }
		icon, side := navForwardIcon, s.Right(in)
		if dir < 0 {
			icon, side = kit.NavBackIcon, s.Left(in)
		}
		there := live.Of(func() bool { return far() >= .85 })
		ui.Row().Style(s.Position(s.Absolute), s.Top(0), s.Bottom(0), side).IgnoreInput(true).Children(func() {
			ui.Box().Style(
				s.Size(34, 34), s.Radius(17), s.Align(s.Center), s.Justify(s.Center), s.BorderWidth(1),
				s.Opacity(func() float32 { return min(1, .35+.65*far()) }),
				s.Shadow(s.BoxShadow{Y: 4, Blur: 14, Color: s.RGBA(0, 0, 0, .18)}),
				s.Background(p.SurfaceRaised), s.BorderColor(p.BorderStrong),
				s.When(there, s.Background(p.AccentContainer), s.BorderColor(p.Accent.Alpha(.5))),
			).Children(func() {
				icon.StandardView(func() s.Color {
					if there() {
						return p.AccentOnContainer
					}
					return p.Text
				})
			})
		})
	})
}
