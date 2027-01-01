package workspace

import (
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/glass"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// pen is what the parts of the window's frame are drawn with.
type pen struct {
	*Controller
	t  *ui.Theme
	p  kit.Palette
	m  kit.UIMetrics
	tx locales.Messages
	// touch has the controls made for fingers, and still has nothing move.
	touch, still bool
}

func (w *Controller) pen(t *ui.Theme, p kit.Palette, m kit.UIMetrics) *pen {
	return &pen{Controller: w, t: t, p: p, m: m, tx: w.host.Tx(), touch: kit.UsesTouchControls(), still: kit.MotionContextDisabled()}
}

// canvas is what a window of the layout shows: its tiled panes, and the floating
// ones over them.
type canvas struct {
	*pen
	wl  *kit.WorkspaceLayout
	win *kit.WorkspaceWindow
	// barH is the height of the window's title bar, and titleRoom what the
	// buttons at its left take of it.
	barH, titleRoom func() float32
	space           func() ui.Size
	// held is the split whose divider the pointer has, "" for none.
	held ui.Signal[string]
}

// everywhere has an element cover the one around it.
var everywhere = s.Of(s.Position(s.Absolute), s.Insets(0))

// filled has an element take the room there is.
var filled = s.Of(s.Width(s.Fill), s.Height(s.Fill), s.MinWidth(0), s.MinHeight(0))

// workspace draws the window of the layout that is in front.
func (d *pen) workspace(barH, titleRoom func() float32) {
	live.View(func() {
		win := live.Which(func() *kit.WorkspaceWindow { return d.EnsureLayout().ActiveWindow() })
		if win == nil {
			return
		}
		v := &canvas{pen: d, wl: d.EnsureLayout(), win: win, barH: barH, titleRoom: titleRoom}
		ui.Box().Key("layer-canvas-" + win.ID).Ref(&win.CanvasHandle).Style(filled).Children(func() {
			v.space = kit.Space()
			live.View(func() {
				if tiled := live.Which(v.tiledLayer); tiled != nil {
					v.renderTiled(tiled)
				}
			})
			live.Each(func() []*kit.WindowLayer { return v.floats(false) }, func(l *kit.WindowLayer) string { return l.ID }, func(id string, now func() *kit.WindowLayer) {
				v.renderFloat(now())
			})
			v.renderFloatDock()
		})
		ui.AfterFrame(v.noteBounds)
	})
}

// noteBounds keeps where the panes stand, which splitting one and going from one
// to the next look at.
func (v *canvas) noteBounds() {
	live.Quiet()
	for _, id := range kit.LeafBlockIDsInWindow(v.win) {
		if blk := v.wl.Blocks[id]; blk != nil && blk.LeafHandle.Valid() {
			if b := blk.LeafHandle.LayoutBounds(); b.W > 0 {
				blk.LastBounds = b
			}
		}
	}
	for _, l := range v.win.Layers {
		if l.FloatHandle.Valid() {
			if b := l.FloatHandle.LayoutBounds(); b.W > 0 {
				l.LastBounds = b
			}
		}
	}
}

func (v *canvas) tiledLayer() *kit.WindowLayer {
	for _, l := range slices.Backward(v.win.Layers) {
		if l.Kind == kit.LayerKindTiled {
			return l
		}
	}
	return nil
}

// floats are the floating layers from the one at the back to the one in front,
// those that show or those that are put away.
func (v *canvas) floats(minimized bool) []*kit.WindowLayer {
	var out []*kit.WindowLayer
	for _, l := range v.win.Layers {
		if l.Kind != kit.LayerKindTiled && l.Minimized == minimized {
			out = append(out, l)
		}
	}
	return out
}

func leafIDs(n *kit.SplitNode) []string {
	var ids []string
	kit.CollectLeafBlockIDs(n, &ids)
	return ids
}

// arrangement is how the tiled panes share the window.
type arrangement struct {
	ids []string
	// primary is the pane the others belong to, and single the one that has the
	// window to itself, "" while they share it.
	primary, single string
	// pages has the others come over the primary one as the pages of a phone do,
	// and aside is the one that slides over it at the right, if open.
	pages bool
	aside string
	open  bool
}

// tiles reports whether the panes lie side by side, or one of them in the place
// of all.
func (a arrangement) tiles() bool { return !a.pages && a.aside == "" }

func (v *canvas) arrangement(l *kit.WindowLayer) arrangement {
	win, blocks, vp := v.win, v.wl.Blocks, v.host.Viewport()
	a := arrangement{ids: leafIDs(l.Layout), primary: v.PhonePrimaryBlockID(win, l)}
	several := len(a.ids) > 1
	switch {
	case win.ZoomedBlockID != "" && slices.Contains(a.ids, win.ZoomedBlockID):
		a.single = win.ZoomedBlockID
	case v.NavA.PhoneWorkspace && several:
		if a.single = a.ids[0]; slices.Contains(a.ids, win.FocusedBlockID) {
			a.single = win.FocusedBlockID
		}
	case vp.SlideOverInspector && several && a.primary != "":
		a.single, a.open = a.primary, v.IsSlideOverInspectorOpen(win)
		for _, id := range a.ids {
			if id != a.primary && (a.aside == "" || id == win.FocusedBlockID) {
				a.aside = id
			}
		}
	}
	a.pages = v.NavA.PhoneWorkspace && several && a.primary != ""
	panel := func(id string) bool { blk := blocks[id]; return blk != nil && blk.Kind == kit.BlockKindRightPanel }
	if v.UsesPhoneSessionRoot() && several && panel(a.single) {
		// The workspace has a page of its own there.
		if blocks[a.primary] != nil && !panel(a.primary) {
			a.single = a.primary
		} else if i := slices.IndexFunc(a.ids, func(id string) bool { return blocks[id] != nil && !panel(id) }); i >= 0 {
			a.single = a.ids[i]
		}
	}
	return a
}

// phonePages has the pane that comes over another on a phone slide in from the
// right, and one that goes back slide out there.
type phonePages struct {
	front, other string // the pane that shows, and the one on its way out
	push         bool   // front comes over other
	in           *ui.Animated
}

// follow looks at the panes as state has changed, and tells whether one came over
// the first.
func (g *phonePages) follow(a arrangement, exists func(id string) bool, still bool) (came bool) {
	was := g.front
	switch {
	case a.pages:
		g.front = a.single
	case len(a.ids) == 1:
		g.front = a.ids[0]
	default:
		g.front = ""
	}
	if g.front == was && g.other == "" {
		return false
	}
	switch {
	case still || !a.pages || g.front == "" || was == "" || !exists(was) || g.other != "" && !exists(g.other):
		g.other = ""
	case g.front != was:
		turned := g.other == g.front // back again before it was there
		g.other, g.push = was, g.front != a.primary
		if !turned {
			g.in.Jump(kit.BoolToFloat(!g.push))
		}
		g.in.Set(kit.BoolToFloat(g.push))
	}
	if g.other == "" {
		g.in.Jump(1)
	}
	return a.pages && was != "" && g.front != was && g.front != a.primary
}

// tiles draws the panes of a layer.
type tiles struct {
	*canvas
	layer *kit.WindowLayer
	space func() ui.Size
	barH  func() float32
	stack *stack // nil in a floating window
}

// stack is what has one tiled pane come over another where there is no room for
// two.
type stack struct {
	now   func() arrangement
	pages phonePages
	// inspector is how far the pane at the right is out, and swiped how far a
	// finger has a pane out of its place.
	inspector *ui.Animated
	swiped    ui.Signal[float32]
	// covered is how much of the page beneath the one over it covers, from 0 to 1.
	covered func() float32
}

func (v *canvas) renderTiled(layer *kit.WindowLayer) {
	mode := kit.MotionContextMode()
	k := &stack{now: live.Memo(func() arrangement { return v.arrangement(layer) })}
	k.pages.in = ui.NewAnimated(1, kit.Sharing(kit.MotionNavPushAnimForMode(mode)))
	k.inspector = ui.NewAnimated(kit.BoolToFloat(k.now().open), kit.SidebarAnimation(mode))
	l := &tiles{canvas: v, layer: layer, space: v.space, barH: v.barH, stack: k}
	k.covered = live.Memo(l.covered)
	glide := newPaneGlide(mode)
	live.Sync(func() {
		a := k.now()
		if a.aside != "" {
			v.ensureSecondaryInspectorVisible(v.win, a.ids, a.primary)
			a = v.arrangement(layer)
		}
		var layout *kit.SplitNode
		if a.tiles() {
			if layout = layer.Layout; a.single != "" {
				layout = leafOf(layout, a.single)
			}
		}
		glide.follow(layout, v.wl.Blocks, v.still || kit.WorkspaceResizeMoving(), v.held.Peek() != "")
		still := v.still || v.NavB.paneSwept
		v.NavB.paneSwept = false
		if came := k.pages.follow(a, func(id string) bool { return v.wl.Blocks[id] != nil }, still); came && v.touch && v.host.Viewport().KeyboardOpen {
			v.BlurFocusedInputs()
		}
		if out := kit.BoolToFloat(a.open); still {
			k.inspector.Jump(out)
		} else if k.inspector.Target() != out {
			k.inspector.Set(out)
		}
		v.keepDockedShare(layer.Layout)
	})
	ui.Watch(func() bool { return glide.out.Settled() && k.pages.in.Settled() }, func(rest, _ bool) {
		if rest && (glide.on || k.pages.other != "") {
			glide.on, k.pages.other = false, ""
			live.Changed()
		}
	})
	l.render(live.Memo(func() frame {
		if a := k.now(); !a.tiles() {
			return frame{panes: l.stacked(a)}
		}
		return glide.frame(l.space(), true)
	}))
	l.renderShades()
}

// keepDockedShare remembers how much of the window the chat docked beside a
// workbench takes.
func (v *canvas) keepDockedShare(n *kit.SplitNode) {
	if n == nil || !isSplit(n) {
		return
	}
	if n.Percent = clampSplitPct(n.Percent); n.Direction == "horizontal" && n.Second.BlockID != "" {
		if blk := v.wl.Blocks[n.Second.BlockID]; kit.IsWorkbenchDockedChatBlock(blk) {
			if wb := v.WorkbenchContainingBlock(blk.ID); wb != nil {
				wb.ChatSplitPct = n.Percent
			}
		}
	}
	v.keepDockedShare(n.First)
	v.keepDockedShare(n.Second)
}

// stacked are the panes while one covers another: the pages of a phone, and the
// pane at the right of a window that is too narrow for two.
func (l *tiles) stacked(a arrangement) []pane {
	room := l.space()
	all := ui.Rect{W: room.Width, H: room.Height}
	page := func(id string, role paneRole) pane {
		return pane{id: id, at: all, seen: all, left: true, right: true, top: true, role: role}
	}
	if a.aside != "" {
		panes := []pane{page(a.primary, paneTiled)}
		if a.open || l.stack.inspector.Get() > 0.001 {
			side, w := page(a.aside, paneAside), l.asideW()
			side.left, side.at = false, ui.Rect{X: room.Width - w, W: w, H: room.Height}
			side.seen = side.at
			panes = append(panes, side)
		}
		return panes
	}
	g := &l.stack.pages
	switch {
	case g.other != "" && g.push:
		return []pane{page(g.other, paneUnder), page(g.front, paneOver)}
	case g.other != "":
		return []pane{page(g.front, paneUnder), page(g.other, paneOver)}
	case a.single == a.primary:
		return []pane{page(a.single, paneUnder)}
	case l.swipedBy() > 0.5:
		return []pane{page(a.primary, paneUnder), page(a.single, paneOver)}
	}
	return []pane{page(a.single, paneOver)}
}

// asideW is the width of the pane that slides over the first at the right.
func (l *tiles) asideW() float32 {
	room := l.space().Width
	return min(min(480, max(340, room*0.62)), max(280, room-24))
}

// swipedBy is how far a finger has the page over another to the right.
func (l *tiles) swipedBy() float32 { return max(0, l.stack.swiped.Get(), l.NavB.paneAside.Get()) }

func (l *tiles) covered() float32 {
	g, in := &l.stack.pages, float32(1)
	switch {
	case g.other != "":
		in = max(0, min(1, g.in.Get()))
	case g.front == l.stack.now().primary:
		return 0
	}
	return in * max(0, 1-l.swipedBy()/max(1, l.space().Width))
}

// asideOut is how much of the pane at the right shows.
func (l *tiles) asideOut() float32 {
	return max(0, min(1, l.stack.inspector.Get())) * max(0, 1-l.stack.swiped.Get()/l.asideW())
}

// moved is how far to the right of its place a pane stands, and the shadow it has
// there. A pane that a finger has moves by itself.
func (l *tiles) moved(p pane) (x float32, shadow s.BoxShadow) {
	switch p.role {
	case paneUnder:
		x = -kit.PageBelowShift * p.at.W * l.stack.covered()
	case paneOver:
		covered := l.stack.covered()
		if x = p.at.W*(1-covered) - max(0, l.stack.swiped.Get()); covered < 1 {
			dark := covered
			if l.stack.pages.push && l.stack.pages.other != "" {
				dark = 1 - 0.35*covered
			}
			shadow = s.BoxShadow{X: -10, Blur: 24, Color: s.RGBA(0, 0, 0, 0.22*dark)}
		}
	case paneAside:
		x = p.at.W * (1 - max(0, min(1, l.stack.inspector.Get())))
		shadow = s.BoxShadow{X: -10, Blur: 24, Color: s.RGBA(0, 0, 0, 0.24*l.asideOut())}
	}
	return x, shadow
}

const paneLeaves = 500 * time.Millisecond

// render draws the panes and the dividers of f.
func (l *tiles) render(f func() frame) {
	live.Each(func() []pane { return f().panes }, func(p pane) string { return p.id }, l.renderPane)
	live.Each(func() []divider { return f().dividers }, func(d divider) string { return d.split.ID }, func(_ string, now func() divider) { l.renderDivider(now) })
}

// renderShades darkens what a pane comes over.
func (l *tiles) renderShades() {
	k := l.stack
	shade := func(z int, dark func() float32) ui.Element {
		return ui.Box().Style(everywhere, s.ZIndex(z), s.Background(live.Of(func() s.Color { return s.RGBA(0, 0, 0, dark()) })))
	}
	live.Show(func() bool { c := k.covered(); return c > 0 && c < 1 }, func() {
		shade(1, func() float32 { return 0.16 * k.covered() }).IgnoreInput(true)
	})
	open := func() bool { return k.now().open }
	live.Show(func() bool { return k.now().aside != "" && (open() || k.inspector.Get() > 0.001) }, func() {
		closed := live.Of(func() bool { return !open() })
		pop := func() { l.PopToPrimaryPane() }
		shade(18, func() float32 { return 0.28 * l.asideOut() }).Key("slideover-inspector-scrim-" + l.win.ID).AccessHidden(closed).IgnoreInput(closed).OnClick(pop)
		live.Show(open, func() { ui.Shortcut(0, ui.KeyEscape, pop) })
	})
}

// renderPane draws the pane of a block where now says it stands.
func (l *tiles) renderPane(id string, now func() pane) {
	p := l.p
	slot := ui.Box().Key("pane-"+id).Style(s.Position(s.Absolute), s.Overflow(s.Clip), live.Style(func() s.Attr {
		at := now()
		r := at.shown()
		x, shadow := l.moved(at)
		ground := s.Transparent
		if at.role == paneUnder || at.role == paneOver {
			ground = p.Canvas
		}
		return s.Of(s.Left(r.X), s.Top(r.Y), s.Width(r.W), s.Height(r.H), s.ZIndex(at.role.z()), s.X(x), s.Shadow(shadow), s.Background(ground))
	}))
	away := live.Of(func() bool {
		switch at := now(); at.role {
		case paneUnder:
			return l.stack.covered() > 0
		case paneOver:
			return l.stack.pages.other == id
		case paneAside:
			return !l.stack.now().open
		default:
			return at.gone
		}
	})
	slot.IgnoreInput(away).AccessHidden(away)
	over := live.Of(func() bool { at := now(); return at.role == paneOver || at.role == paneAside })
	if l.stack != nil {
		// On a phone the page around the pane, header included, takes the finger.
		sw := kit.BackSwipe{Only: func(_, _ float32) bool { return over() && !away() && !l.UsesPhoneSessionRoot() }, Back: l.sweepPane}.Follow(slot)
		ui.Watch(sw.X, func(x, _ float32) {
			if over() {
				l.stack.swiped.Set(x)
			}
		})
	}
	aside := live.Of(func() bool { return now().role == paneAside })
	slot.Children(func() {
		live.Show(aside, func() {
			surface := p.Pane
			if surface.A < 255 {
				surface = p.Canvas.Mix(surface, float32(surface.A)/255)
			}
			kit.ApplyMobileOverlayPaneGlass(ui.Box().Style(everywhere, s.BorderWidth(0, 0, 0, 1), s.BorderColor(p.Border)).IgnoreInput(true), surface)
		})
		ui.Box().Style(s.Position(s.Absolute), live.Style(func() s.Attr {
			at := now()
			r, edge := at.shown(), kit.BoolToFloat(at.role == paneAside)
			return s.Of(s.Left(at.at.X-r.X+edge), s.Top(at.at.Y-r.Y), s.Width(max(0, at.at.W-edge)), s.Height(at.at.H))
		})).Children(func() {
			live.View(func() {
				blk := live.Which(func() *kit.UIBlock {
					if now().gone {
						return nil
					}
					return l.wl.Blocks[id]
				})
				if blk == nil {
					return
				}
				// A pane that closed leaves its picture while its room closes.
				ui.Box().Style(filled, ui.Animate(&ui.Transition{ExitDuration: paneLeaves}), s.Exit(s.Opacity(0.98))).Children(func() { l.renderLeaf(blk, now) })
			})
		})
	})
}

// sweepPane goes back to the first pane, as a finger has taken the one over it
// away.
func (w *Controller) sweepPane() {
	kit.PlayTouchHapticLight()
	w.NavB.paneSwept = true
	w.PopToPrimaryPane()
}

// renderFloat draws a floating window.
func (v *canvas) renderFloat(fl *kit.WindowLayer) {
	d, p := v.pen, v.p
	phone := v.NavA.PhoneWorkspace
	box := ui.Column().Key("float-box-"+fl.ID).Ref(&fl.FloatHandle).Style(
		s.Position(s.Absolute), s.Radius(v.m.FloatingRadius), s.BorderWidth(1), s.BorderColor(p.Rim), s.Shadow(s.BoxShadow{Y: 10, Blur: 24, Color: s.RGBA(0, 0, 0, 0.22)}), s.Overflow(s.Clip),
		live.Style(func() s.Attr {
			z := s.ZIndex(20 + slices.Index(v.floats(false), fl))
			if phone {
				return s.Of(z, s.Insets(4))
			}
			all, b := v.space(), fl.Bounds
			return s.Of(z, s.Left(b[0]*all.Width), s.Top(b[1]*all.Height), s.Width(b[2]*all.Width), s.Height(b[3]*all.Height))
		}))
	switch {
	case v.host.Material() != 0:
		box.Style(s.Background(p.Pane))
	case v.IsDesktopPlatform():
		box.Material(glass.Glass{Tint: v.host.AgentSurfaces(v.t, p).PopoverBg.Alpha(0.84), Clarity: 0.15})
	default:
		// Without the material of a computer's window, what is underneath would
		// show through as the ghost of a text.
		box.Style(s.Background(v.host.AgentSurfaces(v.t, p).PopoverBg))
	}
	over := kit.Over(box)
	box.Children(func() {
		bar := ui.Row().Key("float-drag-"+fl.ID).Style(s.Height(30), s.When(d.touch, s.Height(38)), s.NoShrink(true), s.Padding(0, 10), s.Gap(6), s.Background(p.SelectedInactive))
		if !phone {
			v.dragFloat(bar, fl)
		}
		bar.Children(func() {
			kit.LayerFloating.ActionView(p.Muted)
			ui.Text(v.tx.LayoutLayerFloating()).Style(s.FontSize(kit.FontCaption), s.TextColor(p.Muted))
			ui.Box().Style(s.Grow(1))
			live.Show(func() bool {
				return d.touch || over() || ui.Current().WindowActive().Get() && slices.Contains(leafIDs(fl.Layout), v.win.FocusedBlockID)
			}, func() {
				kit.LeafAction(p, p.Muted, "min-"+fl.ID, kit.MinimizeIcon, v.tx.LayoutMinimize(), func() { v.minimize(fl) })
				kit.LeafAction(p, p.Muted, "close-float-"+fl.ID, kit.CloseIcon, v.tx.LayoutClosePane(), func() {
					v.wl.CloseFloatingLayer(fl.ID)
					v.host.SyncAgentAttachments()
					v.host.RecordWorkspaceNav()
				})
			})
		})
		ui.Box().Style(s.Height(1), s.NoShrink(true), s.Background(p.Border))
		ui.Box().Key("float-body-"+fl.ID).Style(s.Grow(1), s.Basis(0), s.MinHeight(0)).Children(func() {
			l := &tiles{canvas: v, layer: fl, space: kit.Space(), barH: live.Just(float32(0))}
			l.render(live.Memo(func() frame {
				layout := fl.Layout
				if leaf := leafOf(layout, v.win.ZoomedBlockID); v.win.ZoomedBlockID != "" && leaf != nil {
					layout = leaf
				}
				return (&paneGlide{layout: layout}).frame(l.space(), false)
			}))
		})
	})
}

// dragFloat moves a floating window by its bar.
func (v *canvas) dragFloat(bar ui.Element, fl *kit.WindowLayer) {
	var from ui.Point
	var base [4]float32
	held := ui.NewSignal(false)
	let := func() {
		if held.Peek() {
			held.Set(false)
			kit.ClearWorkspaceResizePhase()
		}
	}
	ui.OnCleanup(let)
	bar.Style(s.Cursor(func() s.CursorShape {
		if held.Get() {
			return s.CursorGrabbing
		}
		return s.CursorGrab
	})).DragAxis().OnPointer(func(ev ui.PointerEvent) {
		all := v.space()
		switch {
		case ev.Kind == ui.PointerRelease || ev.Kind == ui.PointerCancel:
			let()
		case ev.Kind == ui.PointerPress && ev.Button == 0 && all.Width > 0 && all.Height > 0:
			v.wl.BringLayerToFront(fl.ID)
			from, base = ev.Window, fl.Bounds
			held.Set(true)
			kit.SetPointerDragShield(kit.ResizeAxisGrab)
		case ev.Kind == ui.PointerMove && held.Peek():
			fl.Bounds[0] = min(1-fl.Bounds[2], max(0, base[0]+(ev.Window.X-from.X)/all.Width))
			fl.Bounds[1] = min(1-fl.Bounds[3], max(0, base[1]+(ev.Window.Y-from.Y)/all.Height))
		}
	})
}

// minimize puts a floating window away, and the focus in one that shows.
func (v *canvas) minimize(fl *kit.WindowLayer) {
	fl.Minimized = true
	if !slices.Contains(leafIDs(fl.Layout), v.win.FocusedBlockID) {
		return
	}
	for _, l := range v.win.Layers {
		if ids := leafIDs(l.Layout); !l.Minimized && len(ids) > 0 {
			v.win.FocusedBlockID = ids[0]
			return
		}
	}
}

// renderFloatDock has a button for each floating window that is put away.
func (v *canvas) renderFloatDock() {
	live.Show(func() bool { return len(v.floats(true)) > 0 }, func() {
		ui.Row().Key("minimized-float-dock").Style(s.Position(s.Absolute), s.Right(12), s.Bottom(12), s.Gap(6), s.ZIndex(100)).Children(func() {
			live.Each(func() []*kit.WindowLayer { return v.floats(true) }, func(l *kit.WindowLayer) string { return l.ID }, func(id string, now func() *kit.WindowLayer) {
				label := live.Of(func() string {
					title := v.tx.LayoutLayerFloating()
					if ids := leafIDs(now().Layout); len(ids) > 0 {
						if blk := v.wl.Blocks[ids[0]]; blk != nil {
							title = v.BlockTitle(v.tx, blk)
						}
					}
					return v.tx.LayoutRestoreFloat(title)
				})
				h := kit.WorkspaceControlSize(26)
				btn := ui.ButtonBase().Key("restore-"+id).Style(s.Height(h), s.Padding(0, 11), s.Radius(h/2), s.NoShrink(true)).Label(label)
				kit.ApplyPillButtonSurface(btn, v.p, h/2, 0.96)
				btn.Children(func() {
					ui.Text(label).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightMedium), s.TextColor(v.p.Text), s.SingleLine(true))
				}).OnClick(func() {
					now().Minimized = false
					v.wl.BringLayerToFront(id)
				})
			})
		})
	})
}

// PickProject does what the user picked in the list of projects over a chat: it
// gives the chat that project, or opens what adds one.
func (w *Controller) PickProject(blk *kit.UIBlock, value string) {
	if sid, ok := strings.CutPrefix(value, kit.PickRemoteProject); ok {
		w.host.OpenRemoteProjectPicker(sid, blk.ID)
		return
	}
	switch value {
	case kit.PickNewProject:
		w.host.OpenProjectPicker(blk.ID)
	case w.host.CreationVirtualProjectID():
		if win := w.EnsureLayout().ActiveWindow(); win != nil {
			win.FocusedBlockID = blk.ID
		}
		w.host.OpenCreationSession()
	default:
		w.host.SelectProjectForPane(blk.ID, value)
	}
}

func (w *Controller) BlockTitle(tx locales.Messages, blk *kit.UIBlock) string {
	if blk != nil && blk.Kind == kit.BlockKindTerminal {
		return w.host.TerminalBlockTitle(tx, blk)
	}
	if blk != nil && blk.Kind == kit.BlockKindWireInspector {
		return tx.WireInspectorPaneTitle()
	}
	if blk != nil && blk.Kind == kit.BlockKindGitChanges {
		return tx.GitChangesPaneTitle()
	}
	if blk != nil && blk.Kind == kit.BlockKindRightPanel {
		return tx.WorkspaceToggleChangesTooltip()
	}
	if blk != nil && blk.RoomID != "" {
		return kit.FirstNonEmptyString(w.host.RoomTitle(blk.RoomID), tx.RoomOpenTitle())
	}
	if blk != nil && blk.SessionID != "" {
		if sess, ok := w.host.FindSession(blk.SessionID); ok {
			if title := strings.TrimSpace(sess.Title); title != "" {
				return cleanAgentLabel(title)
			}
			if sess.IsSubagent() {
				return w.host.FormatSubagentSessionTitle(sess)
			}
			if sess.IsSideChat() {
				return tx.AgentSideChatFleeting()
			}
			return tx.AgentUntitledSession()
		}
	}
	return tx.AgentPaneTitle()
}

func (w *Controller) BlockIcon(blk *kit.UIBlock) kit.IconRef {
	if blk != nil && blk.Kind == kit.BlockKindTerminal {
		return kit.TerminalIcon
	}
	if blk != nil && blk.Kind == kit.BlockKindWireInspector {
		return kit.WireInspectorIcon
	}
	if blk != nil && blk.Kind == kit.BlockKindGitChanges {
		return kit.DiffIcon
	}
	if blk != nil && blk.Kind == kit.BlockKindRightPanel {
		return kit.WSChangesPanelIcon
	}
	if blk != nil && blk.SessionID != "" {
		if sess, ok := w.host.FindSession(blk.SessionID); ok {
			if sess.IsSubagent() {
				return w.host.SubagentProviderIcon(sess)
			}
			if sess.IsSideChat() {
				return kit.AgentSideChatIcon
			}
		}
		return kit.TerminalIcon
	}
	return kit.WorkspaceIcon
}

// PaneSurface returns the surface of a tiled pane, which is as far as dim on its way
// from that of the pane in use, lifted above the window's base, to a step below it.
// In the Glass style both washes remain translucent with tightly matched
// transmission, so desktop and split-view backdrops scale together cleanly.
func (w *Controller) PaneSurface(t *ui.Theme, p kit.Palette, dim float32) s.Color {
	_, active, inactive, _ := w.host.MainSurfaces(t, p)
	switch dim {
	case 0:
		return active
	case 1:
		return inactive
	}
	return active.Mix(inactive, dim)
}
