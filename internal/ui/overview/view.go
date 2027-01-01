package overview

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// SessionCard is the immutable presentation snapshot for one session.
type SessionCard struct {
	ID      string
	Title   string
	Project string
	// Devices are the computers of a session, drawn as a capsule with the
	// agent's logo. A hive's card names its members in Engine instead.
	Devices         kit.SessionDevices
	Engine          string
	StatusLabel     string
	StatusKind      StatusKind
	Elapsed         string
	BackgroundLabel string
	// Ask is what a session that waits for the user wants to know. AskID names
	// the request when a plain yes or no answers it.
	Ask, AskID string
	// AskedBy is the helper with the request, empty when it is this session.
	AskedBy   string
	Active    bool
	HasUnread bool
	// CanQuickSend enables the message box of the tile.
	CanQuickSend bool
	// Quiet marks a session with no live transcript to preview yet.
	Quiet bool
	// RefreshAfter is when the card changes without a session event.
	RefreshAfter time.Duration
}

// RenderArgs supplies resolved theme, layout, localized copy, and callbacks.
type RenderArgs struct {
	Theme          *ui.Theme
	Palette        kit.Palette
	Tones          kit.AgentTones
	Messages       locales.Messages
	Sessions       func() []SessionCard
	WindowW        func() float32
	WindowH        func() float32
	TitleBar       func() ui.TitleBar
	MotionDisabled func() bool
	Toggle         Shortcut
	Sidebar        Shortcut
	OnClose        func()
	OnSelect       func(sessionID string)
	OnFilterChange func(StatusFilter)
	OnQuickSend    func(sessionID, prompt string)
	// OnAnswer allows or declines what a session asks for.
	OnAnswer         func(sessionID, requestID string, allow bool)
	RenderTranscript func(sessionID string, width, height func() float32)
}

// Shortcut is one of the user's keyboard shortcuts, none with Set false.
type Shortcut struct {
	Mods ui.Modifiers
	Key  ui.Key
	Set  bool
}

// wallStyle is the look all parts of the wall share.
type wallStyle struct {
	tx     locales.Messages
	p      kit.Palette
	tones  kit.AgentTones
	colors kit.SidebarSessionColors
	dark   bool
	seam   s.Color
}

func newWallStyle(args RenderArgs) wallStyle {
	st := wallStyle{
		tx: args.Messages, p: args.Palette, tones: args.Tones, dark: args.Theme.Dark,
		colors: kit.SidebarSessionStatusColors(args.Theme.Dark),
	}
	st.seam = st.p.Canvas.Mix(st.p.Text, 0.13)
	if st.dark {
		st.seam = st.p.Canvas.Mix(st.p.Text, 0.17)
	}
	return st
}

func (st wallStyle) shadow(light, dark float32) s.Color {
	if st.dark {
		return s.RGBA(0, 0, 0, dark)
	}
	return s.RGBA(15, 20, 35, light)
}

// Render draws the wall of sessions: it fills the window from edge to edge,
// and whatever its size every tile is there in full.
func (ctrl *Controller) Render(args RenderArgs) {
	if ctrl == nil {
		return
	}
	c, f := ui.Current(), &overviewFrame{args: args, style: newWallStyle(args)}
	live.Sync(func() {
		ctrl.lay(f)
		if after := nextRefresh(f.page); ctrl.Open && after > 0 && !c.WindowHidden().Peek() {
			live.Again(after)
		}
	})
	ctrl.bindShortcuts(f)

	root := ui.Box().Key(overviewContentKey).Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(f.style.p.Canvas), s.Overflow(s.Clip)).
		Focusable().Role(ui.RoleRegion).Label(args.Messages.OverviewTitle())
	focused := c.Root().FocusWithin
	ui.Watch(live.Of(func() bool { return ctrl.Open && ctrl.ComposingID == "" && (ctrl.PendingFocus || !focused()) }), func(wants, _ bool) {
		if wants {
			ctrl.PendingFocus = false
			root.Focus()
		}
	})
	ui.Watch(func() bool { return root.FocusWithin() || !focused() }, func(held, _ bool) {
		if ctrl.Open {
			ctrl.FocusHeld = held
		}
	})

	root.Children(func() {
		ui.Box().Key("session-overview-window-band").Style(s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), live.Style(func() s.Attr { return s.Height(f.top) })).DragWindow()
		wall := ui.Box().Key("session-overview-wall").Style(s.Position(s.Absolute), s.Left(0), s.Overflow(s.Clip),
			live.Style(func() s.Attr { return s.Of(s.Top(f.top), s.Width(f.w), s.Height(f.h)) }))
		wall.Children(func() {
			live.Show(func() bool { return len(f.page) == 0 }, func() { ctrl.renderEmpty(f) }, func() { ctrl.renderTiles(f) })
			ctrl.renderPill(f)
			ui.Box().Key("session-overview-window-grip-right").Style(s.Position(s.Absolute), s.Top(0), s.Right(0), s.Height(wallHeaderH), s.ZIndex(overTiles), s.Background(f.style.p.SurfaceSubtle),
				live.Style(func() s.Attr { return s.Width(f.right) })).DragWindow()
		})
		live.Show(func() bool { return ctrl.Panel }, func() { ctrl.renderPanel(f) })
	})
}

// What lies over what on the wall: the tiles at 0, the grips of the seams, the
// tile that is held or fills the wall, and what belongs to the wall as a whole.
const (
	overSeams = 1
	topTile   = 2
	overTiles = 3
)

// top is the tile over all others, "" for none.
func (ctrl *Controller) top() string {
	if ctrl.MaximizedID == "" && ctrl.tile.moved {
		return ctrl.tile.id
	}
	return ctrl.MaximizedID
}

func (ctrl *Controller) renderTiles(f *overviewFrame) {
	covered := func() bool { return ctrl.MaximizedID != "" && ctrl.wall.covered }
	cards, id := func() []SessionCard { return f.page }, func(card SessionCard) string { return card.ID }
	live.Show(func() bool { return !covered() }, func() {
		ui.Box().Key("session-overview-seams").Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(f.style.seam)).IgnoreInput(true).Children(func() {
			// The place of a tile that is held or on its way.
			live.Each(cards, id, func(id string, _ func() SessionCard) {
				ui.Box().Style(s.Position(s.Absolute), s.Background(f.style.p.SurfaceSubtle), live.Style(func() s.Attr { return f.rects[id].place() }))
			})
		})
	})
	live.Each(cards, id, func(id string, card func() SessionCard) {
		live.Show(func() bool { return !covered() || ctrl.MaximizedID == id }, func() { ctrl.renderTile(f, id, card) })
	})
	live.Show(func() bool { return ctrl.MaximizedID == "" }, func() { ctrl.renderSeams(f) })
}

func (ctrl *Controller) bindShortcuts(f *overviewFrame) {
	args := f.args
	live.Show(func() bool { return ctrl.Open && args.OnClose != nil }, func() {
		ui.Shortcut(0, ui.KeyEscape, func() {
			switch {
			case ctrl.ComposingID != "":
				ctrl.StopComposing()
			case ctrl.Panel:
				ctrl.Panel = false
			case ctrl.MaximizedID != "":
				ctrl.ToggleMaximize(ctrl.MaximizedID)
			default:
				args.OnClose()
			}
		})
		if t := args.Toggle; t.Set && (t.Mods != 0 || t.Key != ui.KeyEscape) {
			ui.Shortcut(t.Mods, t.Key, args.OnClose)
		}
		if s := args.Sidebar; s.Set {
			ui.Shortcut(s.Mods, s.Key, func() { ctrl.Panel = !ctrl.Panel })
		}
		live.Show(func() bool { return f.pages > 1 && ctrl.ComposingID == "" && !ctrl.Panel && ctrl.MaximizedID == "" }, func() {
			ui.Shortcut(0, ui.KeyLeft, func() { ctrl.Page = max(0, ctrl.Page-1) })
			ui.Shortcut(0, ui.KeyRight, func() { ctrl.Page = min(f.pages-1, ctrl.Page+1) })
		})
	})
}

func (ctrl *Controller) renderEmpty(f *overviewFrame) {
	tx, p, tones := f.style.tx, f.style.p, f.style.tones
	others := live.Of(func() bool { return len(f.sessions) > 0 })
	title, body := live.Two(func() (string, string) {
		title, body := tx.OverviewEmptyTitle(), tx.OverviewEmptyBody()
		if others() {
			title, body = tx.OverviewFilterEmptyTitle(), tx.OverviewFilterEmptyBody()
		}
		return title, body
	})
	live.Show(func() bool { return f.left > 0 }, func() {
		ui.Box().Key("session-overview-window-grip").Style(s.Position(s.Absolute), s.Top(0), s.Left(0), live.Style(func() s.Attr { return s.Right(f.right + f.pillW) }), s.Height(wallHeaderH)).DragWindow()
	})
	ui.Column().Key("session-overview-empty").Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(24), s.Align(s.Center), s.Justify(s.Center), s.Gap(12)).Children(func() {
		kit.RenderEmptyMark(p)
		ui.Text(title).Style(s.FontSize(kit.FontTitle), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.SingleLine(true))
		ui.Text(body).Style(s.FontSize(kit.FontBody), s.TextColor(tones.Secondary), s.MaxLines(2))
		live.Show(others, func() {
			btn := ui.ButtonBase().Key("session-overview-filter-empty-reset").
				Style(s.Height(28), s.Padding(0, 12), s.Radius(7), s.Align(s.Center), s.Justify(s.Center), s.Background(p.SurfaceRaised), s.BorderWidth(0.5), s.BorderColor(p.BorderStrong)).Label(tx.OverviewShowAll())
			btn.Style(kit.Hovered(s.Background(p.Hover)))
			btn.Style(s.Pressed(s.Background(p.Pressed)))
			btn.OnClick(func() {
				ctrl.Project = ""
				ctrl.pick(f.args, FilterAll)
			})
			btn.Children(func() {
				ui.Text(tx.OverviewShowAll()).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true))
			})
		})
	})
}
