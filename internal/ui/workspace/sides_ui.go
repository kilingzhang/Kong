package workspace

import (
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

// The sides of the app stand in a column on the window's left edge, as high as
// the window: Sessions, Bots, Tasks, and the scheduled tasks, each a square with its name under it,
// and at the bottom the buttons that are the same on every side.

// SidesHost turns the app between its sides.
type SidesHost interface {
	// ShowSide turns the app to a side: kit.WindowKindBots, kit.WindowKindTasks,
	// kit.WindowKindSchedules, or "" for the sessions.
	ShowSide(side string)
	// RenderSideUtilities draws the buttons at the bottom of the column.
	RenderSideUtilities(c *ui.Context, t *ui.Theme, p kit.Palette)
	// SetSideColumnHidden folds the column away or brings it back, and keeps
	// that for the next start.
	SetSideColumnHidden(hidden bool)
}

// SideColumnWidth is the width of the column. On the desktop it starts under the
// title bar, whose buttons are wider than it.
const SideColumnWidth = float32(56)

const (
	sideSquare = float32(36)
	sideItemH  = sideSquare + 4 + 15
	sideGap    = float32(10)
	// sideButtons is how many buttons the column has at its bottom at most.
	sideButtons = 7
)

// windowButtonsWidth is what the window's own buttons take at the left of its
// title bar: nothing in full screen and on other systems. They keep their size
// when the interface is drawn smaller.
func (w *Controller) windowButtonsWidth(c *ui.Context) float32 {
	if left := float32(c.TitleBar().Left); w.IsDesktopPlatform() && left > 0 {
		return max(72, left-2)
	}
	return 0
}

// SideWidth is what the column and the session list take of a window.
func (w *Controller) SideWidth(windowW float32) float32 {
	if w.NavA.CompactWorkspace {
		return 0
	}
	if w.host.Collapsed() || w.EnsureLayout().InPage() {
		return w.SideColumnTaken()
	}
	return w.SideColumnTaken() + w.EffectiveSidebarWidth(windowW)
}

// SideColumnHidden reports whether the user folded the column away. The drawer
// of a narrow window always has it.
func (w *Controller) SideColumnHidden() bool { return w.host.InterfacePrefs().SideColumnHidden }

// SideColumnTaken is what the column takes of a wide window.
func (w *Controller) SideColumnTaken() float32 {
	if w.SideColumnHidden() {
		return 0
	}
	return SideColumnWidth
}

// ToggleSideColumn folds the column away or brings it back. In a narrow window
// it opens and closes the drawer the column is in.
func (w *Controller) ToggleSideColumn() {
	if w.UsesPhoneSessionRoot() || w.NavA.CompactWorkspace {
		w.ToggleSidebar()
		return
	}
	w.host.SetSideColumnHidden(!w.SideColumnHidden())
	w.host.RefreshMain()
}

// sideColumnToggleLeft is where Kong's mark starts, which folds the column.
// Beside the window's own buttons it is the same place with and without it.
func (w *Controller) sideColumnToggleLeft(c *ui.Context, progress float32) float32 {
	return max(SideColumnWidth*progress, w.windowButtonsWidth(c)) + 8
}

// renderSidePeek slides the folded column over the list while the pointer is at
// the window's left edge or on the column, until a side is picked.
func (w *Controller) renderSidePeek(c *ui.Context, shell ui.Element, t *ui.Theme, p kit.Palette, h, columnShown float32) {
	if !w.SideColumnHidden() || columnShown > 0 {
		w.sidePeek, w.peekDone = false, false
		return
	}
	zone := ui.Box(c.Key("side-peek")).Absolute().Left(0).Top(h).Bottom(0)
	over := zone.Hovered()
	side := w.EnsureLayout().Side()
	switch {
	case !over:
		w.sidePeek, w.peekDone = false, false
	case !w.sidePeek && !w.peekDone:
		w.sidePeek, w.peekSide = true, side
	case w.sidePeek && side != w.peekSide:
		w.sidePeek, w.peekDone = false, true
	}
	if w.sidePeek {
		zone.Width(SideColumnWidth)
	} else {
		zone.Width(6)
	}
	progress := kit.BoolToFloat(w.sidePeek)
	if kit.MotionDisabled(w.host.Motion(), c) {
		progress = shell.Jump("side-peek", progress)
	} else {
		progress = shell.AnimateTo("side-peek", progress, kit.SidebarAnimation(kit.MotionMode(w.host.Motion())))
	}
	if progress <= 0.001 {
		return
	}
	_, surface, _, _ := w.host.MainSurfaces(t, p)
	if surface.A < 255 {
		surface = p.Canvas.Mix(surface, float32(surface.A)/255)
	}
	surface.A = 255
	zone.Children(func() {
		ui.Column(c.Key("side-peek-panel")).Absolute().Left(0).Top(0).Bottom(0).Width(SideColumnWidth).Background(surface).
			Translate((progress-1)*(SideColumnWidth+24), 0).Shadow(6, 0, 22, 0, ui.RGBA(0, 0, 0, .16*progress)).Children(func() {
			w.renderSideColumn(c, t, p, sideColumnArgs{height: max(0, w.host.Viewport().UsableH-h), width: SideColumnWidth})
		})
	})
}

// sideColumnToggle draws Kong's mark, and as much of its name as name says, as
// the button that folds the column away and brings it back. Under the pointer
// the mark turns into the sidebar icon.
func (w *Controller) sideColumnToggle(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, h, left, name float32) {
	tx := w.host.Tx(c)
	safeTop, _, _, safeLeft := c.SafeArea()
	hidden := w.SideColumnHidden()
	label := tx.HideSideColumn()
	if hidden {
		label = tx.ShowSideColumn()
	}
	tip := label
	if sc := w.host.ShortcutDisplayFor("client.sections.toggle"); sc != "" {
		tip += "  " + sc
	}
	const mark = float32(16)
	height := w.TouchControlSize(c, 28)
	pad := (height - mark) / 2
	motionOff := kit.MotionDisabled(w.host.Motion(), c)
	b := ui.ButtonBase(c.Key("side-column-toggle")).Row().Absolute().Left(safeLeft+left).Top(safeTop+(h-height)/2).Height(height).Radius(8).
		Padding(0, pad).Gap(6).AlignItems(ui.Center).Label(label).Tooltip(tip)
	over := kit.TouchHover(c, b)
	if b.Pressed() {
		b.Background(p.Pressed)
	} else if over {
		b.Background(p.Hover)
	}
	turn := kit.BoolToFloat(over)
	if motionOff {
		turn = b.Jump("turn", turn)
	} else {
		turn = b.AnimateTo("turn", turn, ui.Animation{Duration: 140 * time.Millisecond, Ease: kit.PixelEaseOut})
	}
	kit.ApplyTouchPressScale(c, b, 0.96, motionOff)
	b.Children(func() {
		ui.Box(c.Key("mark")).Size(mark, mark).Shrink(0).Children(func() {
			ui.Box(c.Key("logo")).Absolute().Fill().Center().Opacity(1 - turn).Children(func() {
				kit.RenderPixelKongMark(c, 14, t.Dark, p, w.host.AnySessionRunning(), motionOff)
			})
			ui.Box(c.Key("icon")).Absolute().Fill().Center().Opacity(turn).Children(func() { kit.SidebarIcon.StandardView(c, p.Text) })
			if hidden && !w.sidePeek && w.EnsureLayout().Side() != kit.WindowKindBots && w.host.BotsWaiting() {
				ui.Box(c.Key("news")).Absolute().Top(-3).Right(-4).Size(7, 7).Radius(3.5).Background(p.Accent).IgnoreInput(true).Label(tx.BotsSideNew())
			}
		})
		if name > 0 {
			ui.Text(c, "Kong").FontSize(kit.FontReading).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Opacity(name)
		}
	})
	b.OnClick(func() {
		w.TouchHapticSelection(c)
		w.ToggleSideColumn()
	})
}

// SideColumnShade sets the column off from the session list beside it.
func SideColumnShade(dark bool) ui.Color {
	if dark {
		return ui.RGBA(0, 0, 0, .14)
	}
	return ui.RGBA(0, 0, 0, .035)
}

type sideColumnArgs struct {
	// barH is the height of the title bar over the column, and height what the
	// column has with it.
	barH, height, width float32
	// over and under are the parts of the screen's edge the column only colors.
	over, under float32
	// beside is the color of the content's title bar when the content is next to
	// the column, so that the bar is one piece. It is clear beside a list.
	beside ui.Color
}

// renderSideColumn draws the column.
func (w *Controller) renderSideColumn(c *ui.Context, t *ui.Theme, p kit.Palette, a sideColumnArgs) {
	barH, height, over, under := a.barH, a.height, a.over, a.under
	tx := w.host.Tx(c)
	surface, _, _, _ := w.host.MainSurfaces(t, p)
	col := ui.Column(c.Key("side-column")).Width(a.width).FillHeight().Shrink(0).AlignItems(ui.Center).Padding(over, 0, under+8, 0)
	if surface.A > 0 {
		col.Background(surface)
	}
	behind := ui.Transparent
	if surface.A == 255 {
		shade := SideColumnShade(t.Dark)
		behind = surface.Mix(ui.RGB(shade.R, shade.G, shade.B), float32(shade.A)/255)
	}
	top := float32(14)
	desktop := w.IsDesktopPlatform()
	if desktop {
		top = barH + 8
	}
	button := kit.WorkspaceControlSize(c, 32) + 2
	// A very low window leaves the names out.
	named := height <= 0 || height >= top+4*sideItemH+3*sideGap+sideButtons*button+16

	here := w.EnsureLayout().Side()
	col.Children(func() {
		shadeTop := float32(0)
		if desktop {
			shadeTop = over + barH
		}
		ui.Box(c.Key("side-shade")).Absolute().Left(0).Right(0).Top(shadeTop).Bottom(0).Background(SideColumnShade(t.Dark)).IgnoreInput(true)
		bar := ui.Box(c.Key("side-titlebar")).FillWidth().Height(top).Shrink(0)
		if desktop {
			bar.DragWindow()
		}
		if a.beside.A == 255 && barH > 0 {
			bar.Children(func() {
				ui.Box(c.Key("beside")).Absolute().Left(0).Right(0).Top(0).Height(barH).Background(a.beside).IgnoreInput(true)
			})
		}
		sides := ui.Column(c.Key("sides")).Shrink(0).AlignItems(ui.Center).Role(ui.RoleTabList).Label(tx.SidesLabel())
		if named {
			sides.Gap(sideGap)
		} else {
			sides.Gap(6)
		}
		sides.Children(func() {
			w.renderSide(c, p, sideItem{side: "", label: tx.MobileTabSessions(), icon: kit.MobileSessionsIcon, size: 21, here: here == "", named: named})
			w.renderSide(c, p, sideItem{side: kit.WindowKindBots, label: tx.BotsTitle(), icon: kit.MobileBotsIcon, size: 22, here: here == kit.WindowKindBots, named: named,
				news: here != kit.WindowKindBots && w.host.BotsWaiting(), behind: behind})
			w.renderSide(c, p, sideItem{side: kit.WindowKindTasks, label: tx.IssuesTitle(), icon: kit.TaskIcon, size: 20, here: here == kit.WindowKindTasks, named: named})
			w.renderSide(c, p, sideItem{side: kit.WindowKindSchedules, label: tx.SidesSchedules(), icon: kit.TdAutomateIcon, size: 20, here: here == kit.WindowKindSchedules, named: named})
		})
		ui.Spacer(c)
		w.host.RenderSideUtilities(c, t, p)
		if edge, edgeW := w.host.SidebarEdgeColor(t.Dark, p); edge.A > 0 {
			ui.Box(c.Key("side-edge")).Absolute().Top(shadeTop).Bottom(0).Right(0).Width(edgeW).Background(edge).IgnoreInput(true)
		}
	})
}

type sideItem struct {
	side, label string
	icon        kit.IconRef
	// size is what the icon is drawn at, so that they look equally large.
	size        float32
	here, named bool
	// news marks a side that has something for the user, and behind is the
	// color under the mark.
	news   bool
	behind ui.Color
}

func (w *Controller) renderSide(c *ui.Context, p kit.Palette, it sideItem) {
	ui.Box(c.Key("side-" + it.side)).Shrink(0).Children(func() {
		w.renderSideButton(c, p, it)
		if it.news {
			// Over the icon's top right corner.
			ui.Box(c.Key("news")).Absolute().Top(5).Left(SideColumnWidth/2+5).Size(10, 10).Radius(5).Background(it.behind).Center().
				IgnoreInput(true).Label(w.host.Tx(c).BotsSideNew()).Children(func() {
				ui.Box(c.Key("dot")).Size(6, 6).Radius(3).Background(p.Accent)
			})
		}
	})
}

func (w *Controller) renderSideButton(c *ui.Context, p kit.Palette, it sideItem) {
	btn := ui.ButtonBase(c.Key("button")).Column().Width(SideColumnWidth).Shrink(0).AlignItems(ui.Center).Gap(4).
		Role(ui.RoleTab).AccessSelected(it.here).Label(it.label)
	if !it.named {
		btn.Tooltip(it.label)
	}
	tone, weight := kit.SidebarChromeIconTone(w.host.Material(), c.Theme(), p, false), kit.WeightMedium
	hover := kit.TouchHover(c, btn)
	switch {
	case it.here:
		tone, weight = p.Text, kit.WeightStrong
	case hover || btn.Pressed():
		tone = p.Text
	}
	kit.ApplyTouchPressScale(c, btn, 0.94, kit.MotionDisabled(w.host.Motion(), c))
	btn.Children(func() {
		square := ui.Box(c.Key("square")).Size(sideSquare, sideSquare).Radius(10).Center()
		switch {
		case it.here:
			square.Background(p.Text.Alpha(.075))
		case btn.Pressed():
			square.Background(p.Pressed)
		case hover:
			square.Background(p.Hover)
		}
		square.Children(func() {
			ui.Box(c.Key("glyph")).Size(24, 22).Center().Children(func() {
				it.icon.DrawView(c, it.size, tone, it.icon.Weight, true)
			})
		})
		if it.named {
			ui.Text(c, it.label).FontSize(kit.FontCaption).FontWeight(weight).TextColor(tone).SingleLine()
		}
	})
	kit.BindTouchClick(c, btn, func() {
		if it.here {
			return
		}
		w.TouchHapticSelection(c)
		w.host.ShowSide(it.side)
	})
}
