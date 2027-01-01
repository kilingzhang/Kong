package workspace

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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
	RenderSideUtilities(p kit.Palette)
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
func (w *Controller) windowButtonsWidth() float32 {
	if left := w.TitleBar().Left; left > 0 {
		return max(72, left-2)
	}
	return 0
}

// cornerFree reports whether the window's top left corner has none of its
// buttons: in full screen, and on systems that have them at the right. The
// column is as high as the window then, and the title bar starts beside it.
func (w *Controller) cornerFree() bool {
	return w.IsDesktopPlatform() && w.windowButtonsWidth() == 0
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

// markPlace is where Kong's mark starts in the title bar while the
// column does not have it, and how much of it there is.
func (w *Controller) markPlace(barH, progress float32) (left, shown float32) {
	left = max(SideColumnWidth*progress, w.windowButtonsWidth()) + 8
	switch {
	case !w.columnHasMark(barH):
		return left, 1
	case w.cornerFree():
		// The column goes over this place with its own mark, so this one comes
		// when that has left.
		return 8, max(0, 1-SideColumnWidth*progress/8)
	}
	return left, 1 - progress
}

// renderPeek slides the folded column over the list while the pointer is at the
// window's left edge or on the column, until a side is picked.
func (f *shell) renderPeek() {
	live.Show(func() bool { return !f.compact() && f.SideColumnHidden() && f.column.Get() <= 0 }, func() {
		zone := ui.Box().Key("side-peek").Style(s.Position(s.Absolute), s.Left(0), s.Top(f.barH), s.Bottom(0), s.Width(func() float32 {
			if f.peeks.Get() {
				return SideColumnWidth
			}
			return 6
		}))
		type look struct {
			over bool
			side string
		}
		over, picked, from := kit.Over(zone), false, ""
		ui.Watch(live.Of(func() look { return look{over(), f.EnsureLayout().Side()} }), func(now, _ look) {
			switch {
			case !now.over:
				f.peeks.Set(false)
				picked = false
			case f.peeks.Peek() && now.side != from:
				f.peeks.Set(false)
				picked = true
			case !f.peeks.Peek() && !picked:
				f.peeks.Set(true)
				from = now.side
			}
		})
		out := kit.SidebarProgress(f.peeks.Get, kit.MotionContextMode())
		_, surface, _, _ := f.host.MainSurfaces(f.t, f.p)
		zone.Children(func() {
			ui.Show(func() bool { return out.Get() > 0.001 }, func() {
				ui.Column().Key("side-peek-panel").Style(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Bottom(0), s.Width(SideColumnWidth), s.Background(solid(f.p, surface)),
					s.X(func() float32 { return (out.Get() - 1) * (SideColumnWidth + 24) }),
					s.Dynamic(func() s.Attr {
						return s.Shadow(s.BoxShadow{X: 6, Blur: 22, Color: s.RGBA(0, 0, 0, .16*max(0, min(1, out.Get())))})
					})).Children(func() { f.renderSideColumn(sideColumn{width: live.Just(SideColumnWidth), peek: true}) })
			})
		})
	})
}

// solid is what a surface looks like over the canvas.
func solid(p kit.Palette, surface s.Color) s.Color {
	if surface.A < 255 {
		surface = p.Canvas.Mix(surface, float32(surface.A)/255)
	}
	surface.A = 255
	return surface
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
func (w *Controller) columnHasMark(barH float32) bool {
	if w.cornerFree() {
		barH = 0
	}
	tile := kit.WorkspaceControlSize(kit.SideColumnTileSize)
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
func (d *pen) kongMark(b ui.Element, size float32, folds bool) {
	over := kit.Over(b)
	turn := kit.Moving(func() float32 { return kit.BoolToFloat(folds && over()) }, ui.Animation{Duration: 140 * time.Millisecond, Ease: kit.PixelEaseOut}, d.still)
	center := s.Of(everywhere, s.Align(s.Center), s.Justify(s.Center))
	ui.Box().Key("logo").Style(center, s.Opacity(func() float32 { return 1 - turn.Get() })).Children(func() {
		kit.RenderPixelKongMark(size, d.t.Dark, d.p, live.Of(d.host.AnySessionRunning), d.still)
	})
	ui.Show(func() bool { return turn.Get() > 0 }, func() {
		ui.Box().Key("icon").Style(center, s.Opacity(turn.Get)).Children(func() { kit.SidebarIcon.StandardView(d.p.Text) })
	})
}

// renderColumnMark draws Kong's mark at the top of the column. It folds the
// column away, and in the drawer of a narrow window it takes the list to its top.
func (d *pen) renderColumnMark() {
	live.From(func() bool { return d.NavA.CompactWorkspace }, func(drawer bool) {
		size := live.Of(func() float32 { return kit.SideColumnTile(d.host.Viewport()) })
		btn := ui.ButtonBase().Key("kong").Style(s.Width(size), s.Height(size), s.NoShrink(true), s.MarginBottom(4), s.Radius(sideTileRadius))
		if drawer {
			btn.Label("Kong").TabStop(false).FocusRing(false)
		} else {
			btn.Label(d.tx.HideSideColumn()).Style(kit.Hovered(s.Background(d.p.Hover)), s.Pressed(s.Background(d.p.Pressed)))
			kit.TooltipBeside(btn, d.sideColumnTip(d.tx.HideSideColumn()))
		}
		kit.ApplyTouchPressScale(btn, 0.94, d.still)
		btn.Children(func() { d.kongMark(btn, columnMark, !drawer) }).OnClick(func() {
			if !drawer {
				kit.PlayTouchHapticSelection()
				d.ToggleSideColumn()
			} else if d.host.SidebarListScrollY() > 1 {
				kit.PlayTouchHapticLight()
				d.host.ScrollSidebarListToTop()
			}
		})
	})
}

// renderMark draws Kong's mark in the title bar while the column, which has it
// otherwise, is folded away or too low for it, and as much of its name as there
// is room for. It folds the column and brings it back.
func (f *shell) renderMark() {
	const mark = float32(16)
	tx, p := f.tx, f.p
	height := kit.WorkspaceControlSize(28)
	label := live.Of(func() string {
		if f.SideColumnHidden() {
			return tx.ShowSideColumn()
		}
		return tx.HideSideColumn()
	})
	leaving := live.Of(func() bool { return !f.SideColumnHidden() && f.at().markShown < 1 })
	b := ui.ButtonBase().Key("side-column-toggle").Style(s.Position(s.Absolute), s.Height(height), s.Radius(8), s.Padding(0, (height-mark)/2), s.Gap(6),
		s.Left(func() float32 { return f.at().mark }), s.Top(func() float32 { return (f.barH() - height) / 2 }), s.Opacity(func() float32 { return f.at().markShown }),
		kit.Hovered(s.Background(p.Hover)), s.Pressed(s.Background(p.Pressed))).
		Label(label).Tooltip(live.Of(func() string { return f.sideColumnTip(label()) })).IgnoreInput(leaving).AccessHidden(leaving)
	kit.ApplyTouchPressScale(b, 0.96, f.still)
	b.Children(func() {
		ui.Box().Key("mark").Style(s.Width(mark), s.Height(mark), s.NoShrink(true)).Children(func() {
			f.kongMark(b, titleBarMark, true)
			live.Show(func() bool {
				return f.SideColumnHidden() && !f.peeks.Get() && f.EnsureLayout().Side() != kit.WindowKindBots && f.host.BotsWaiting()
			}, func() {
				kit.RenderStatusDot(7, p.Info).Key("news").Style(s.Position(s.Absolute), s.Top(-3), s.Right(-4)).IgnoreInput(true).Label(tx.BotsSideNew())
			})
		})
		ui.Show(func() bool { return f.at().name > 0 }, func() {
			ui.Text("Kong").Style(s.FontSize(kit.FontReading), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true), s.Opacity(func() float32 { return f.at().name }))
		})
	}).OnClick(func() {
		kit.PlayTouchHapticSelection()
		f.ToggleSideColumn()
	})
}

// sideColumn is the column as one of its places shows it.
type sideColumn struct {
	// barH is the height of the title bar over the column, nil for none.
	barH, width func() float32
	// over and under are the parts of the screen's edge the column only colors.
	over, under func() float32
	// beside is the color of the content's title bar when the content is next to
	// the column, so that the bar is one piece. It is clear beside a list.
	beside func() s.Color
	// peek is the folded column over the list, while the title bar has the mark.
	peek bool
}

// renderSideColumn draws the column.
func (d *pen) renderSideColumn(a sideColumn) {
	live.Else(&a.barH, 0)
	live.Else(&a.over, 0)
	live.Else(&a.under, 0)
	live.Else(&a.beside, s.Color{})
	t, p, tx := d.t, d.p, d.tx
	barH := live.Of(func() float32 {
		if d.cornerFree() {
			return 0
		}
		return a.barH()
	})
	surface, _, _, _ := d.host.MainSurfaces(t, p)
	desktop := d.IsDesktopPlatform()
	here := live.Of(func() string { return d.EnsureLayout().Side() })
	ui.Column().Key("side-column").Style(s.Width(a.width), s.Height(s.Fill), s.NoShrink(true), s.Align(s.Center), s.Background(surface),
		s.PaddingTop(a.over), s.PaddingBottom(live.Of(func() float32 { return a.under() + 8 }))).Children(func() {
		bar := ui.Box().Key("side-titlebar").Style(s.Width(s.Fill), s.NoShrink(true), s.Height(live.Of(func() float32 { return d.sideColumnTop(barH()) })))
		if desktop {
			bar.DragWindow()
		}
		live.Show(func() bool { return barH() > 0 && a.beside().A == 255 }, func() {
			ui.Box().Key("beside").Style(s.Position(s.Absolute), s.Left(0), s.Right(0), s.Top(a.over), s.Height(barH), s.Background(live.Of(a.beside))).IgnoreInput(true)
		})
		if desktop {
			live.Show(func() bool { return barH() > 0 }, func() {
				d.titleBarLine(func() float32 {
					// A page has its line under the bar, a chat inside it.
					if d.EnsureLayout().InPage() {
						return a.over() + barH()
					}
					return a.over() + barH() - .5
				})
			})
		}
		if !a.peek {
			live.Show(func() bool { return d.columnHasMark(barH()) }, d.renderColumnMark)
		}
		ui.Column().Key("sides").Style(s.NoShrink(true), s.Align(s.Center), s.Gap(4)).Role(ui.RoleTabList).Label(tx.SidesLabel()).Children(func() {
			for _, it := range []sideItem{
				{label: tx.MobileTabSessions(), icon: kit.MobileSessionsIcon, size: 19},
				{side: kit.WindowKindBots, label: tx.BotsTitle(), icon: kit.MobileBotsIcon, size: 20, news: func() bool { return here() != kit.WindowKindBots && d.host.BotsWaiting() }},
				{side: kit.WindowKindTasks, label: tx.IssuesTitle(), icon: kit.TaskIcon, size: 18},
				{side: kit.WindowKindWorkflows, label: tx.FlowTitle(), icon: kit.WorkflowIcon, size: 18},
				{side: kit.WindowKindSchedules, label: tx.SidesSchedules(), icon: kit.TdAutomateIcon, size: 18},
			} {
				it.here, it.behind = func() bool { return here() == it.side }, surface
				d.renderSide(it)
			}
		})
		ui.Spacer()
		d.host.RenderSideUtilities(p)
		if edge, width := d.host.SidebarEdgeColor(t.Dark, p); edge.A > 0 {
			ui.Box().Key("side-edge").Style(s.Position(s.Absolute), s.Bottom(0), s.Right(0), s.Width(width), s.Background(edge), s.Top(live.Of(func() float32 {
				if desktop {
					return a.over() + barH()
				}
				return 0
			}))).IgnoreInput(true)
		}
	})
}

// titleBarLine goes on with the line under the content's title bar over the
// column and the list, so that it crosses the whole window.
func (d *pen) titleBarLine(top func() float32) {
	ui.Box().Key("titlebar-line").Style(s.Position(s.Absolute), s.Left(0), s.Right(0), s.Height(.5), s.Top(live.Of(top)), s.Background(d.host.AgentSurfaces(d.t, d.p).HeaderHairline)).IgnoreInput(true)
}

type sideItem struct {
	side, label string
	icon        kit.IconRef
	// size is what the icon is drawn at, so that they look equally large.
	size float32
	here func() bool
	// news tells whether a side has something for the user, nil for never, and
	// behind is the color under the mark that says so.
	news   func() bool
	behind s.Color
}

func (d *pen) renderSide(it sideItem) {
	p := d.p
	ui.Box().Key("side-" + it.side).Style(s.NoShrink(true)).Children(func() {
		size := live.Of(func() float32 { return kit.SideColumnTile(d.host.Viewport()) })
		here := live.Of(it.here)
		btn := ui.ButtonBase().Key("button").Style(s.Width(size), s.Height(size), s.NoShrink(true), s.Radius(sideTileRadius), s.TextColor(kit.SidebarChromeIconTone(d.host.Material(), d.t, p, false)),
			kit.Hovered(s.Background(p.Hover), s.TextColor(p.Text)), s.Pressed(s.Background(p.Pressed), s.TextColor(p.Text)),
			kit.Holds(here, s.Background(p.Text.Alpha(.07)), s.TextColor(p.Text))).
			Role(ui.RoleTab).AccessSelected(here).Label(it.label)
		kit.TooltipBeside(btn, it.label)
		kit.ApplyHoverColorTransition(btn)
		kit.ApplyTouchPressScale(btn, 0.94, d.still)
		btn.Children(func() { it.icon.DrawView(it.size, s.Color{}, it.icon.Weight, true) })
		kit.BindTouchClick(btn, func() {
			if !it.here() {
				kit.PlayTouchHapticSelection()
				d.host.ShowSide(it.side)
			}
		})
		if it.news != nil {
			live.Show(it.news, func() {
				// Over the icon's top right corner.
				kit.RenderBadgeDot(6, 2, p.Info, it.behind).Key("news").Style(s.Position(s.Absolute), s.Top(3), s.Right(3)).Label(d.tx.BotsSideNew())
			})
		}
	})
}
