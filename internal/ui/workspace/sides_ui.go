package workspace

import (
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

// The sides of the app stand in a slim column on the window's left edge, as high
// as the window: Kong's mark, then Sessions, Bots, Tasks, Workflow, and the
// scheduled tasks, each an icon whose name shows under the pointer, and at the bottom the
// buttons that are the same on every side.

// SidesHost turns the app between its sides.
type SidesHost interface {
	// ShowSide turns the app to a side: kit.WindowKindBots, kit.WindowKindTasks,
	// kit.WindowKindWorkflows, kit.WindowKindSchedules, or "" for the sessions.
	ShowSide(side string)
	// RenderSideUtilities draws the buttons at the bottom of the column.
	RenderSideUtilities(c *ui.Context, t *ui.Theme, p kit.Palette)
	// SetSideColumnHidden folds the column away or brings it back, and keeps
	// that for the next start.
	SetSideColumnHidden(hidden bool)
}

// SideColumnWidth is the width of the column. Where the title bar has the
// window's buttons, which are wider than the column, it starts under them.
const SideColumnWidth = float32(48)

// sideTileRadius is the corners of the square an icon of the column stands in.
const sideTileRadius = float32(8)

// windowButtonsWidth is what the window's own buttons take at the left of its
// title bar: nothing in full screen and on other systems. They keep their size
// when the interface is drawn smaller.
func (w *Controller) windowButtonsWidth(c *ui.Context) float32 {
	if left := float32(c.TitleBar().Left); w.IsDesktopPlatform() && left > 0 {
		return max(72, left-2)
	}
	return 0
}

// cornerFree reports whether the window's top left corner has none of its
// buttons: in full screen, and on systems that have them at the right. The
// column is as high as the window then, and the title bar starts beside it.
func (w *Controller) cornerFree(c *ui.Context) bool {
	return w.IsDesktopPlatform() && w.windowButtonsWidth(c) == 0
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

// sideColumnTogglePlace is where Kong's mark starts in the title bar while the
// column does not have it, and how much of it there is.
func (w *Controller) sideColumnTogglePlace(c *ui.Context, barH, progress float32) (left, shown float32) {
	left = max(SideColumnWidth*progress, w.windowButtonsWidth(c)) + 8
	switch {
	case !w.columnHasMark(c, barH):
		return left, 1
	case w.cornerFree(c):
		// The column goes over this place with its own mark, so this one comes
		// when that has left.
		return 8, max(0, 1-SideColumnWidth*progress/8)
	}
	return left, 1 - progress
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
			w.renderSideColumn(c, t, p, sideColumnArgs{width: SideColumnWidth, peek: true})
		})
	})
}

// Kong's mark is drawn on seven by seven squares, so it is sharp at multiples
// of seven.
const (
	columnMark   = float32(21)
	titleBarMark = float32(14)
)

// sideColumnTop is the free room at the top of the column under a title bar of
// barH, 0 for none.
func (w *Controller) sideColumnTop(barH float32) float32 {
	if w.IsDesktopPlatform() {
		return barH + 8
	}
	return 12
}

// columnHasMark reports whether the column is high enough for Kong's mark over
// its five sides and its buttons, seven at most, all at the standard size. In a
// lower window the mark is in the title bar.
func (w *Controller) columnHasMark(c *ui.Context, barH float32) bool {
	if w.cornerFree(c) {
		barH = 0
	}
	tile := kit.WorkspaceControlSize(c, kit.SideColumnTileSize)
	return w.host.Viewport().UsableH >= w.sideColumnTop(barH)+6*(tile+4)+7*(tile+2)+8
}

// sideColumnTip is what a button that folds the column says under the pointer.
func (w *Controller) sideColumnTip(label string) string {
	if sc := w.host.ShortcutDisplayFor("client.sections.toggle"); sc != "" {
		return label + "  " + sc
	}
	return label
}

// kongMark draws Kong's mark on the button b. Under the pointer it turns into
// the sidebar icon when the button folds the column.
func (w *Controller) kongMark(c *ui.Context, t *ui.Theme, p kit.Palette, b ui.Element, size float32, folds bool) {
	motionOff := kit.MotionDisabled(w.host.Motion(), c)
	turn := kit.BoolToFloat(folds && kit.TouchHover(c, b))
	if motionOff {
		turn = b.Jump("turn", turn)
	} else {
		turn = b.AnimateTo("turn", turn, ui.Animation{Duration: 140 * time.Millisecond, Ease: kit.PixelEaseOut})
	}
	ui.Box(c.Key("logo")).Absolute().Fill().Center().Opacity(1 - turn).Children(func() {
		kit.RenderPixelKongMark(c, size, t.Dark, p, w.host.AnySessionRunning(), motionOff)
	})
	if turn > 0 {
		ui.Box(c.Key("icon")).Absolute().Fill().Center().Opacity(turn).Children(func() { kit.SidebarIcon.StandardView(c, p.Text) })
	}
}

// renderColumnMark draws Kong's mark at the top of the column. It folds the
// column away, and in the drawer of a narrow window it takes the list to its top.
func (w *Controller) renderColumnMark(c *ui.Context, t *ui.Theme, p kit.Palette) {
	tx := w.host.Tx(c)
	drawer := w.NavA.CompactWorkspace
	size := kit.SideColumnTile(c, w.host.Viewport())
	btn := ui.ButtonBase(c.Key("kong")).Size(size, size).Shrink(0).Margin(0, 0, 4, 0).Radius(sideTileRadius).Center()
	if drawer {
		btn.Label("Kong").TabStop(false).FocusRing(false)
	} else {
		btn.Label(tx.HideSideColumn())
		kit.TooltipBeside(c, btn, w.sideColumnTip(tx.HideSideColumn()))
		if btn.Pressed() {
			btn.Background(p.Pressed)
		} else if kit.TouchHover(c, btn) {
			btn.Background(p.Hover)
		}
	}
	kit.ApplyTouchPressScale(c, btn, 0.94, kit.MotionDisabled(w.host.Motion(), c))
	btn.Children(func() { w.kongMark(c, t, p, btn, columnMark, !drawer) })
	btn.OnClick(func() {
		if !drawer {
			w.TouchHapticSelection(c)
			w.ToggleSideColumn()
		} else if w.host.SidebarListScrollY() > 1 {
			w.TouchHapticLight(c)
			w.host.ScrollSidebarListToTop(kit.MotionDisabled(w.host.Motion(), c))
			c.Invalidate()
		}
	})
}

// sideColumnToggle draws Kong's mark in the title bar while the column, which
// has it otherwise, is folded away or too low for it, and as much of its name as
// name says. It folds the column and brings it back. shown is how much of the
// mark there is.
func (w *Controller) sideColumnToggle(c *ui.Context, t *ui.Theme, p kit.Palette, h, left, name, shown float32) {
	if shown <= 0.001 {
		return
	}
	tx := w.host.Tx(c)
	safeTop, _, _, safeLeft := c.SafeArea()
	hidden := w.SideColumnHidden()
	label := tx.HideSideColumn()
	if hidden {
		label = tx.ShowSideColumn()
	}
	leaving := !hidden && shown < 1
	const mark = float32(16)
	height := w.TouchControlSize(c, 28)
	pad := (height - mark) / 2
	motionOff := kit.MotionDisabled(w.host.Motion(), c)
	b := ui.ButtonBase(c.Key("side-column-toggle")).Row().Absolute().Left(safeLeft+left).Top(safeTop+(h-height)/2).Height(height).Radius(8).
		Padding(0, pad).Gap(6).AlignItems(ui.Center).Label(label).Tooltip(w.sideColumnTip(label)).
		Opacity(shown).IgnoreInput(leaving).AccessHidden(leaving)
	if b.Pressed() {
		b.Background(p.Pressed)
	} else if kit.TouchHover(c, b) {
		b.Background(p.Hover)
	}
	kit.ApplyTouchPressScale(c, b, 0.96, motionOff)
	b.Children(func() {
		ui.Box(c.Key("mark")).Size(mark, mark).Shrink(0).Children(func() {
			w.kongMark(c, t, p, b, titleBarMark, true)
			if hidden && !w.sidePeek && w.EnsureLayout().Side() != kit.WindowKindBots && w.host.BotsWaiting() {
				kit.RenderStatusDot(c.Key("news"), 7, p.Info).Absolute().Top(-3).Right(-4).IgnoreInput(true).Label(tx.BotsSideNew())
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

type sideColumnArgs struct {
	// barH is the height of the title bar over the column.
	barH, width float32
	// over and under are the parts of the screen's edge the column only colors.
	over, under float32
	// beside is the color of the content's title bar when the content is next to
	// the column, so that the bar is one piece. It is clear beside a list.
	beside ui.Color
	// peek is the folded column over the list, while the title bar has the mark.
	peek bool
}

// renderSideColumn draws the column.
func (w *Controller) renderSideColumn(c *ui.Context, t *ui.Theme, p kit.Palette, a sideColumnArgs) {
	barH, over, under := a.barH, a.over, a.under
	if w.cornerFree(c) {
		barH = 0
	}
	tx := w.host.Tx(c)
	surface, _, _, _ := w.host.MainSurfaces(t, p)
	col := ui.Column(c.Key("side-column")).Width(a.width).FillHeight().Shrink(0).AlignItems(ui.Center).Padding(over, 0, under+8, 0)
	if surface.A > 0 {
		col.Background(surface)
	}
	top := w.sideColumnTop(barH)
	desktop := w.IsDesktopPlatform()

	here := w.EnsureLayout().Side()
	col.Children(func() {
		edge, edgeW := w.host.SidebarEdgeColor(t.Dark, p)
		edgeTop := float32(0)
		if desktop {
			edgeTop = over + barH
		}
		bar := ui.Box(c.Key("side-titlebar")).FillWidth().Height(top).Shrink(0)
		if desktop {
			bar.DragWindow()
		}
		if a.beside.A == 255 && barH > 0 {
			bar.Children(func() {
				ui.Box(c.Key("beside")).Absolute().Left(0).Right(0).Top(0).Height(barH).Background(a.beside).IgnoreInput(true)
			})
		}
		if desktop && barH > 0 {
			// A page has its line under the bar, a chat inside it.
			lineTop := over + barH - .5
			if w.EnsureLayout().InPage() {
				lineTop = over + barH
			}
			w.titleBarLine(c, t, p).Top(lineTop)
		}
		if !a.peek && w.columnHasMark(c, barH) {
			w.renderColumnMark(c, t, p)
		}
		ui.Column(c.Key("sides")).Shrink(0).AlignItems(ui.Center).Gap(4).Role(ui.RoleTabList).Label(tx.SidesLabel()).Children(func() {
			for _, it := range []sideItem{
				{label: tx.MobileTabSessions(), icon: kit.MobileSessionsIcon, size: 19},
				{side: kit.WindowKindBots, label: tx.BotsTitle(), icon: kit.MobileBotsIcon, size: 20, news: here != kit.WindowKindBots && w.host.BotsWaiting()},
				{side: kit.WindowKindTasks, label: tx.IssuesTitle(), icon: kit.TaskIcon, size: 18},
				{side: kit.WindowKindWorkflows, label: tx.FlowTitle(), icon: kit.WorkflowIcon, size: 18},
				{side: kit.WindowKindSchedules, label: tx.SidesSchedules(), icon: kit.TdAutomateIcon, size: 18},
			} {
				it.here, it.behind = here == it.side, surface
				w.renderSide(c, p, it)
			}
		})
		ui.Spacer(c)
		w.host.RenderSideUtilities(c, t, p)
		if edge.A > 0 {
			ui.Box(c.Key("side-edge")).Absolute().Top(edgeTop).Bottom(0).Right(0).Width(edgeW).Background(edge).IgnoreInput(true)
		}
	})
}

// titleBarLine goes on with the line under the content's title bar over the
// column and the list, so that it crosses the whole window.
func (w *Controller) titleBarLine(c *ui.Context, t *ui.Theme, p kit.Palette) ui.Element {
	return ui.Box(c.Key("titlebar-line")).Absolute().Left(0).Right(0).Height(.5).
		Background(w.host.AgentSurfaces(t, p).HeaderHairline).IgnoreInput(true)
}

type sideItem struct {
	side, label string
	icon        kit.IconRef
	// size is what the icon is drawn at, so that they look equally large.
	size float32
	here bool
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
			kit.RenderBadgeDot(c.Key("news"), 6, 2, p.Info, it.behind).Absolute().Top(3).Right(3).Label(w.host.Tx(c).BotsSideNew())
		}
	})
}

func (w *Controller) renderSideButton(c *ui.Context, p kit.Palette, it sideItem) {
	size := kit.SideColumnTile(c, w.host.Viewport())
	btn := ui.ButtonBase(c.Key("button")).Size(size, size).Shrink(0).Radius(sideTileRadius).Center().
		Role(ui.RoleTab).AccessSelected(it.here).Label(it.label)
	kit.TooltipBeside(c, btn, it.label)
	over := kit.TouchHover(c, btn)
	switch {
	case it.here:
		btn.Background(p.Text.Alpha(.07))
	case btn.Pressed():
		btn.Background(p.Pressed)
	case over:
		btn.Background(p.Hover)
	}
	tone := kit.SidebarChromeIconTone(w.host.Material(), c.Theme(), p, it.here || over || btn.Pressed())
	kit.ApplyHoverColorTransition(c, btn)
	kit.ApplyTouchPressScale(c, btn, 0.94, kit.MotionDisabled(w.host.Motion(), c))
	btn.Children(func() { it.icon.DrawView(c, it.size, tone, it.icon.Weight, true) })
	kit.BindTouchClick(c, btn, func() {
		if it.here {
			return
		}
		w.TouchHapticSelection(c)
		w.host.ShowSide(it.side)
	})
}
