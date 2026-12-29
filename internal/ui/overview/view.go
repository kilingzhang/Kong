package overview

import (
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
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
	Active     bool
	HasUnread  bool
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
	Sessions       []SessionCard
	WindowW        float32
	WindowH        float32
	TitleBar       ui.TitleBar
	MotionDisabled bool
	Toggle         Shortcut
	Sidebar        Shortcut
	OnClose        func()
	OnSelect       func(sessionID string)
	OnFilterChange func(StatusFilter)
	OnQuickSend    func(sessionID, prompt string)
	// OnAnswer allows or declines what a session asks for.
	OnAnswer         func(sessionID, requestID string, allow bool)
	RenderTranscript func(c *ui.Context, sessionID string, width, height float32)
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
	seam   ui.Color
}

func newWallStyle(args RenderArgs) wallStyle {
	s := wallStyle{
		tx: args.Messages, p: args.Palette, tones: args.Tones, dark: args.Theme.Dark,
		colors: kit.SidebarSessionStatusColors(args.Theme.Dark),
	}
	s.seam = s.p.Canvas.Mix(s.p.Text, 0.13)
	if s.dark {
		s.seam = s.p.Canvas.Mix(s.p.Text, 0.17)
	}
	return s
}

func (s wallStyle) shadow(light, dark float32) ui.Color {
	if s.dark {
		return ui.RGBA(0, 0, 0, dark)
	}
	return ui.RGBA(15, 20, 35, light)
}

// Render draws the wall of sessions: it fills the window from edge to edge,
// and whatever its size every tile is there in full.
func (ctrl *Controller) Render(c *ui.Context, args RenderArgs) {
	if ctrl == nil || c == nil {
		return
	}
	f := ctrl.prepareFrame(args)
	ctrl.bindShortcuts(c, &f)

	root := ui.Box(c.Key(overviewContentKey)).
		Bind(&ctrl.FocusHandle).
		Fill().
		Focusable().
		Role(ui.RoleRegion).
		Label(args.Messages.OverviewTitle()).
		Background(f.style.p.Canvas).
		Clip()
	if ctrl.Open && ctrl.ComposingID == "" && (ctrl.PendingFocus || !c.Root().FocusWithin()) {
		ctrl.FocusHandle.Focus(c)
		ctrl.PendingFocus = false
	}
	if ctrl.Open {
		ctrl.FocusHeld = ctrl.FocusHandle.FocusWithin(c) || !c.Root().FocusWithin()
		if after := nextRefresh(f.page); after > 0 && !c.WindowHidden() {
			c.After(after)
		}
	}

	root.Children(func() {
		if f.top > 0 {
			ui.Box(c.Key("session-overview-window-band")).Absolute().Top(0).Left(0).Right(0).Height(f.top).DragWindow()
		}
		ui.Box(c.Key("session-overview-wall")).Absolute().Top(f.top).Left(0).Width(f.w).Height(f.h).Clip().Children(func() {
			f.pillW = ctrl.pillWidth(c, &f)
			if len(f.page) == 0 {
				ctrl.renderEmpty(c, &f)
			} else {
				ctrl.dragSeam(c, &f)
				ctrl.dragTile(c, &f)
				f.place(ctrl)
				ctrl.renderTiles(c, &f)
			}
			ctrl.renderPill(c, &f)
			if f.right > 0 {
				ui.Box(c.Key("session-overview-window-grip-right")).Absolute().Top(0).Right(0).Width(f.right).Height(wallHeaderH).
					Background(f.style.p.SurfaceSubtle).DragWindow()
			}
		})
		if ctrl.Panel {
			ctrl.renderPanel(c, &f)
		}
	})
}

func (ctrl *Controller) renderTiles(c *ui.Context, f *overviewFrame) {
	// The one on top is drawn last, over the seams.
	top := ctrl.MaximizedID
	if top == "" && ctrl.tile.moved {
		top = ctrl.tile.id
	}
	covered := ctrl.MaximizedID != "" && ctrl.wall.covered
	if !covered {
		ui.Box(c.Key("session-overview-seams")).Fill().IgnoreInput(true).Background(f.style.seam).Children(func() {
			// The place of a tile that is held or on its way.
			for _, card := range f.page {
				r := f.rects[card.ID]
				ui.Box(c.Key("session-overview-place-" + card.ID)).Absolute().
					Left(r.X).Top(r.Y).Width(r.W).Height(r.H).Background(f.style.p.SurfaceSubtle)
			}
		})
		for _, card := range f.page {
			if card.ID != top {
				ctrl.renderTile(c, f, card)
			}
		}
		if ctrl.MaximizedID == "" {
			ctrl.renderSeams(c, f)
		}
	}
	for _, card := range f.page {
		if card.ID == top {
			ctrl.renderTile(c, f, card)
		}
	}
}

func (ctrl *Controller) bindShortcuts(c *ui.Context, f *overviewFrame) {
	args := f.args
	if !ctrl.Open || args.OnClose == nil {
		return
	}
	c.OnWindowShortcut(0, ui.KeyEscape, func() {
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
		c.OnWindowShortcut(t.Mods, t.Key, args.OnClose)
	}
	if s := args.Sidebar; s.Set {
		c.OnWindowShortcut(s.Mods, s.Key, func() { ctrl.Panel = !ctrl.Panel })
	}
	if f.pages > 1 && ctrl.ComposingID == "" && !ctrl.Panel && ctrl.MaximizedID == "" {
		c.OnWindowShortcut(0, ui.KeyLeft, func() { ctrl.Page = max(0, ctrl.Page-1) })
		c.OnWindowShortcut(0, ui.KeyRight, func() { ctrl.Page = min(f.pages-1, ctrl.Page+1) })
	}
}

func (ctrl *Controller) renderEmpty(c *ui.Context, f *overviewFrame) {
	tx, p, tones := f.style.tx, f.style.p, f.style.tones
	title, body := tx.OverviewEmptyTitle(), tx.OverviewEmptyBody()
	others := len(f.args.Sessions) > 0
	if others {
		title, body = tx.OverviewFilterEmptyTitle(), tx.OverviewFilterEmptyBody()
	}
	if f.left > 0 {
		ui.Box(c.Key("session-overview-window-grip")).Absolute().Top(0).Left(0).Right(f.right + f.pillW).Height(wallHeaderH).DragWindow()
	}
	ui.Column(c.Key("session-overview-empty")).Fill().Padding(24).Center().Gap(12).Children(func() {
		renderOverviewMark(c, p, 56, 15, 5)
		ui.Text(c, title).FontSize(kit.FontTitle).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine()
		ui.Text(c, body).FontSize(kit.FontBody).TextColor(tones.Secondary).MaxLines(2)
		if !others {
			return
		}
		btn := ui.ButtonBase(c.Key("session-overview-filter-empty-reset")).
			Height(28).Padding(0, 12).Radius(7).Center().
			Background(p.SurfaceRaised).Border(0.5, p.BorderStrong).Label(tx.OverviewShowAll())
		if btn.Pressed() {
			btn.Background(p.Pressed)
		} else if btn.Hovered() {
			btn.Background(p.Hover)
		}
		btn.OnClick(func() {
			ctrl.Project = ""
			ctrl.pick(f.args, FilterAll)
		})
		btn.Children(func() {
			ui.Text(c, tx.OverviewShowAll()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine()
		})
	})
}

func renderOverviewMark(c *ui.Context, p kit.Palette, size, radius, gap float32) {
	cell := size * 0.17
	dot := func(color ui.Color) { ui.Box(c).Size(cell, cell).Radius(1.5).Background(color) }
	ui.Box(c).Size(size, size).Radius(radius).Center().Background(p.SurfaceSubtle).Border(0.5, p.Border).Children(func() {
		ui.Column(c).Gap(gap).Children(func() {
			ui.Row(c).Gap(gap).Children(func() { dot(p.Accent); dot(p.PixelSecondary) })
			ui.Row(c).Gap(gap).Children(func() { dot(p.PixelTertiary); dot(p.Accent.Alpha(0.55)) })
		})
	})
}
