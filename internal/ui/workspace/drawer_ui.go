package workspace

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// drawer has the column of sides and the list of a narrow window, which come in
// over it from the left.
type drawer struct {
	*shell
	// out is how far it is out by itself, and pulled and pushed how far a finger
	// has it from the window's edge, or back there.
	out            *ui.Animated
	pulled, pushed ui.Signal[float32]
	// width is what it takes of the window, the unsafe part at the left included.
	width func() float32
}

func (w *Controller) closeDrawer() {
	w.NavA.CompactSidebarOpen = false
	w.host.MarkVisibleActiveSessionRead()
}

func (f *shell) renderDrawer() {
	g := &drawer{shell: f, width: live.Of(func() float32 { return f.host.Viewport().SafeLeft + f.CompactDrawerWidth() })}
	open := live.Of(func() bool { return f.NavA.CompactSidebarOpen })
	g.out = kit.SidebarProgress(open, kit.MotionContextMode())
	if f.touch {
		g.renderEdge()
	}
	ui.Show(func() bool { return open() || g.shown() > 0.001 }, func() { ui.Overlay(g.render) })
}

// shown is how much of the drawer shows, from 0 to 1.
func (g *drawer) shown() float32 {
	by := g.pulled.Get()
	if live.Of(func() bool { return g.NavA.CompactSidebarOpen })() {
		by = g.pushed.Get()
	}
	return max(0, min(1, g.out.Get()+by/max(1, g.width())))
}

// swipe has a finger on el move the drawer by, to the right where way is 1, and
// to the left where it is -1. done runs once it is there.
func (g *drawer) swipe(el ui.Element, way float32, by *ui.Signal[float32], may func() bool, done func()) {
	c := ui.Current()
	offset, room := ui.NewSignal(ui.Point{}), &ui.Rect{}
	var at ui.Signal[ui.Point]
	var held ui.Signal[bool]
	ui.Watch(g.width, func(w, _ float32) { *room = ui.Rect{X: min(0, way*w), W: w} })
	el.Draggable(offset, ui.DraggableOptions{
		Axis: s.Horizontal, Bounds: room, Rigid: true, Animation: gestureNavAnim(), Dragging: &held, Shown: &at,
		Where: func(_, _ float32) bool { return may() },
		Snap:  func(p ui.Point) ui.Point { return ui.Nearest(ui.Point{}, ui.Point{X: way * room.W})(p) },
	})
	el.Style(s.X(func() float32 { return -at.Get().X }))
	ui.Watch(func() float32 { return at.Get().X }, func(x, _ float32) { by.Set(x) })
	ui.Watch(func() bool {
		w := g.width()
		return !held.Get() && way*offset.Get().X >= w/2 && way*at.Get().X >= w*0.9
	}, func(there, _ bool) {
		if there {
			done()
			g.out.Jump(kit.BoolToFloat(g.NavA.CompactSidebarOpen))
			live.Changed()
			c.Post(func() { offset.Set(ui.Point{}) })
		}
	})
}

// renderEdge draws the strip at the window's edge from which a finger pulls the
// drawer in.
func (g *drawer) renderEdge() {
	may := func() bool {
		return !g.NavA.CompactSidebarOpen && !g.CanPopCompactPane() && !g.host.OverlaysBlockingNavigation()
	}
	strip := ui.Box().Key("compact-drawer-edge-open").Style(s.Position(s.Absolute), s.Left(0), s.Top(g.barH), s.Bottom(0), s.Width(kit.CompactSidebarEdge), s.ZIndex(25)).
		IgnoreInput(live.Of(func() bool { return !may() }))
	g.swipe(strip, 1, &g.pulled, may, func() {
		g.NavA.CompactSidebarOpen = true
		g.BlurFocusedInputs()
		kit.PlayTouchHapticSelection()
	})
	ui.Watch(func() bool { return g.pulled.Get() > 16 }, func(far, _ bool) {
		if far && g.host.Viewport().KeyboardOpen {
			g.BlurFocusedInputs()
		}
	})
}

func (g *drawer) render() {
	p := g.p
	open := live.Of(func() bool { return g.NavA.CompactSidebarOpen })
	shut := func() { g.closeDrawer() }
	back := ui.Box().Key("compact-sidebar-overlay").Style(everywhere, s.Overflow(s.Clip), s.Background(func() s.Color { return s.RGBA(0, 0, 0, 0.44*g.shown()) })).Modal()
	if g.touch {
		g.swipe(back, -1, &g.pushed, open, func() {
			shut()
			kit.PlayTouchHapticLight()
		})
		// The keyboard never stays over the list.
		ui.Watch(func() bool { return g.shown() > 0.08 }, func(over, _ bool) {
			if over && g.host.Viewport().KeyboardOpen {
				g.BlurFocusedInputs()
			}
		})
	} else {
		back.OnScroll(g.swipeDrawerShut)
	}
	back.OverlayShortcut(0, ui.KeyEscape, shut)
	if mods, key, ok := g.host.SidebarToggleShortcut(); ok {
		back.OverlayShortcut(mods, key, shut)
	}
	back.Children(func() {
		ui.ButtonBase().Key("compact-sidebar-mask").Style(s.Position(s.Absolute), s.Top(0), s.Right(0), s.Bottom(0), s.Left(func() float32 { return g.width() * g.shown() })).
			AccessHidden(true).TabStop(false).KeepFocus().OnClick(func() {
			kit.PlayTouchHapticLight()
			shut()
		})
		_, surface, _, _ := g.host.MainSurfaces(g.t, p)
		panel := ui.Row().Key("sidebar-slot").Style(s.Position(s.Absolute), s.Top(0), s.Bottom(0), s.Left(0), s.Width(g.width), s.Overflow(s.Clip), s.Align(s.Stretch),
			s.PaddingLeft(live.Of(func() float32 { return g.host.Viewport().SafeLeft })),
			s.X(func() float32 { return (g.shown() - 1) * g.width() }),
			s.Dynamic(func() s.Attr {
				return s.Shadow(s.BoxShadow{X: 10, Blur: 24, Color: s.RGBA(0, 0, 0, 0.28*g.shown())})
			})).IgnoreInput(live.Of(func() bool { return !open() }))
		kit.ApplyMobileOverlayPaneGlass(panel, solid(p, surface))
		if edge, width := g.host.SidebarEdgeColor(g.t.Dark, p); edge.A > 0 {
			panel.Style(s.BorderWidth(0, width, 0, 0), s.BorderColor(edge))
		}
		panel.Children(func() {
			over := live.Of(func() float32 { return g.host.Viewport().SafeTop })
			under := live.Of(func() float32 { return g.host.Viewport().HWBottom })
			page := func() bool { return g.EnsureLayout().InPage() }
			g.renderSideColumn(sideColumn{barH: g.barH, over: over, under: under, width: live.Of(func() float32 {
				if page() {
					return g.CompactDrawerWidth()
				}
				return SideColumnWidth
			})})
			live.Show(func() bool { return !page() }, func() {
				ui.Column().Key("sidebar-list").Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.PaddingTop(over), s.PaddingBottom(under)).Children(func() { g.renderSidebar(g.barH) })
			})
		})
		g.host.TrackLayoutGuide(g.tx.LayoutGuidesSidebar, panel)
	})
}
