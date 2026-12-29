package overview

import (
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

const (
	wallPillH  = float32(24)
	wallPanelW = float32(252)
)

func overviewFilterColor(filter StatusFilter, colors kit.SidebarSessionColors, p kit.Palette) ui.Color {
	if filter == FilterUnread {
		return colors.Completed
	}
	kind, ok := filter.StatusKind()
	if !ok {
		return p.Text
	}
	return overviewStatusColor(kind, colors, p)
}

func (ctrl *Controller) pick(args RenderArgs, filter StatusFilter) {
	ctrl.SetFilter(filter)
	if args.OnFilterChange != nil {
		args.OnFilterChange(filter)
	}
}

func (f *overviewFrame) pageText(ctrl *Controller) string {
	return fmt.Sprintf("%d / %d", ctrl.Page+1, f.pages)
}

func (f *overviewFrame) pillText(ctrl *Controller) string {
	if ctrl.Project != "" && ctrl.Filter == FilterAll {
		return ctrl.Project
	}
	return ctrl.Filter.Label(f.style.tx)
}

// toCorner puts the pill and its panel into the same corner.
func (f *overviewFrame) toCorner(el ui.Element) {
	if f.pillLeft {
		el.Left(6)
	} else {
		el.Right(f.right + 6)
	}
}

// pillWidth is the room the title line of the corner tile keeps for the pill.
func (ctrl *Controller) pillWidth(c *ui.Context, f *overviewFrame) float32 {
	wide := func(text string, weight int) float32 {
		w, _ := c.MeasureText(0, ui.Span{Text: text, Size: kit.FontMicro, Weight: weight})
		return w
	}
	w := 14 + 11 + min(120, wide(f.pillText(ctrl), kit.WeightStrong)) + 5 + wide(fmt.Sprint(f.counts[ctrl.Filter]), kit.WeightMedium) + 5 + 9 + 26
	if f.pages > 1 {
		w += 14 + wide(f.pageText(ctrl), kit.WeightMedium)
	}
	if f.missed > 0 {
		w += 14 + 11 + wide(fmt.Sprint(f.missed), kit.WeightStrong)
	}
	return w + 2
}

// renderPill holds everything about the wall as a whole. It lies in the title
// line of a tile in a corner, so it takes no room from the sessions.
func (ctrl *Controller) renderPill(c *ui.Context, f *overviewFrame) {
	args, s := f.args, f.style
	pill := ui.Row(c.Key("session-overview-pill")).
		Absolute().Top((wallHeaderH-wallPillH)/2).Height(wallPillH).Radius(7).AlignItems(ui.Center).Clip().
		Background(s.p.SurfaceRaised).Border(0.5, s.p.BorderStrong)
	f.toCorner(pill)
	part := func(key, label string, act func()) ui.Element {
		b := ui.ButtonBase(c.Key(key)).Height(wallPillH).Padding(0, 7).Gap(5).
			AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Label(label).Tooltip(label)
		if b.Pressed() {
			b.Background(s.p.Pressed)
		} else if b.Hovered() {
			b.Background(s.p.Hover)
		}
		b.OnClick(act)
		return b
	}
	text := func(t string, weight int, color ui.Color) {
		ui.Text(c, t).MaxWidth(120).FontSize(kit.FontMicro).FontWeight(weight).FontFeatures("tnum").TextColor(color).SingleLine()
	}
	dot := func(color ui.Color) { ui.Box(c).Size(6, 6).Radius(3).Shrink(0).Background(color) }
	line := func() { ui.Box(c).Width(0.5).Height(wallPillH).Shrink(0).Background(s.p.BorderStrong) }
	pill.Children(func() {
		if f.missed > 0 {
			need := part("session-overview-missed", fmt.Sprintf("%s: %d", s.tx.OverviewWaiting(), f.missed), func() {
				ctrl.Project = ""
				ctrl.pick(args, ctrl.missedFilter(f))
			})
			need.Background(s.colors.AwaitingInput.Alpha(0.16)).Children(func() {
				dot(s.colors.AwaitingInput)
				text(fmt.Sprint(f.missed), kit.WeightStrong, s.colors.AwaitingInput)
			})
			line()
		}
		menu := part("session-overview-menu", s.tx.OverviewFilter(), func() { ctrl.Panel = !ctrl.Panel })
		if ctrl.Panel {
			menu.Background(s.p.Hover)
		}
		menu.Children(func() {
			if ctrl.Filter != FilterAll {
				dot(overviewFilterColor(ctrl.Filter, s.colors, s.p))
			}
			text(f.pillText(ctrl), kit.WeightStrong, s.p.Text)
			text(fmt.Sprint(f.counts[ctrl.Filter]), kit.WeightMedium, s.tones.Secondary)
			kit.WSChevronDownIcon.DrawView(c, 9, s.tones.Tertiary, 0, true)
		})
		if f.pages > 1 {
			line()
			part("session-overview-page-next", s.tx.OverviewNextPage(), func() { ctrl.Page = (ctrl.Page + 1) % f.pages }).Children(func() {
				text(f.pageText(ctrl), kit.WeightMedium, s.tones.Secondary)
			})
		}
		line()
		part("session-overview-close", s.tx.OverviewClose()+" · Esc", args.OnClose).Width(26).Padding(0).Children(func() {
			kit.CloseIcon.StandardView(c, s.tones.Secondary)
		})
	})
}

// missedFilter is the filter that shows the sessions waiting out of view.
func (ctrl *Controller) missedFilter(f *overviewFrame) StatusFilter {
	all := filterCounts(f.args.Sessions)
	for _, flt := range []StatusFilter{FilterNeedsYou, FilterStalled, FilterFailed} {
		if all[flt] > 0 && flt != ctrl.Filter {
			return flt
		}
	}
	return FilterNeedsYou
}

// renderPanel is the one menu of the wall: which sessions, how they are laid
// out, and the ones that are not on it.
func (ctrl *Controller) renderPanel(c *ui.Context, f *overviewFrame) {
	args, s := f.args, f.style
	ui.ButtonBase(c.Key("session-overview-panel-backdrop")).Absolute().Top(0).Left(0).Right(0).Bottom(0).
		AccessHidden(true).OnClick(func() { ctrl.Panel = false })
	panel := ui.Column(c.Key("session-overview-panel")).
		Absolute().Top(f.top+wallHeaderH).Width(min(wallPanelW, f.w-12)).MaxHeight(min(560, f.h-wallHeaderH-12)).
		Radius(11).Clip().Background(s.p.SurfaceRaised).Border(0.5, s.p.BorderStrong).
		Shadow(0, 12, 32, 0, s.shadow(0.16, 0.5))
	f.toCorner(panel)
	if !args.MotionDisabled {
		panel.Opacity(panel.AnimateTo("in", 1, ui.Animation{Duration: 130 * time.Millisecond, Ease: kit.MotionEaseOut}))
	}
	row := func(key, label, detail string, dot *ui.Color, on bool, act func()) ui.Element {
		b := ui.ButtonBase(c.Key(key)).FillWidth().Height(28).Shrink(0).Padding(0, 9).Radius(7).Gap(8).AlignItems(ui.Center).Label(label)
		weight := kit.WeightRegular
		if on {
			weight = kit.WeightStrong
			b.Background(s.p.Text.Alpha(0.06))
		} else if b.Pressed() {
			b.Background(s.p.Pressed)
		} else if b.Hovered() {
			b.Background(s.p.Hover)
		}
		b.OnClick(act)
		return b.Children(func() {
			if dot != nil {
				ui.Box(c).Size(6, 6).Radius(3).Shrink(0).Background(*dot)
			}
			ui.Text(c, label).Grow(1).Shrink(1).MinWidth(0).FontSize(kit.FontLabel).FontWeight(weight).TextColor(s.p.Text).SingleLine()
			if detail != "" {
				ui.Text(c, detail).Shrink(0).FontSize(kit.FontMicro).FontFeatures("tnum").TextColor(s.tones.Tertiary).SingleLine()
			}
		})
	}
	section := func(title string) {
		ui.Box(c).FillWidth().Height(0.5).Shrink(0).Margin(5, 8).Background(s.p.Border)
		if title != "" {
			ui.Text(c, title).Padding(3, 9).FontSize(kit.FontMicro).FontWeight(kit.WeightMedium).TextColor(s.tones.Tertiary).SingleLine()
		}
	}
	panel.Children(func() {
		ui.Scroll(c.Key("session-overview-panel-scroll")).FillWidth().Shrink(1).MinHeight(0).TrackScroll(&ctrl.PanelScroll).ScrollbarAxes(false, true).Children(func() {
			ui.Column(c).FillWidth().Padding(5).Gap(1).Children(func() {
				ctrl.renderArrange(c, f)
				for flt := FilterAll; flt <= FilterIdle; flt++ {
					if f.counts[flt] == 0 && flt != FilterAll && flt != ctrl.Filter {
						continue
					}
					var dot *ui.Color
					if flt != FilterAll {
						color := overviewFilterColor(flt, s.colors, s.p)
						dot = &color
					}
					row(fmt.Sprintf("session-overview-filter-%d", flt), flt.Label(s.tx), fmt.Sprint(f.counts[flt]), dot,
						ctrl.Filter == flt, func() { ctrl.pick(args, flt) }).
						Role(ui.RoleTab).AccessSelected(ctrl.Filter == flt).Label(s.tx.OverviewFilter() + ": " + flt.Label(s.tx))
				}
				if projects := overviewProjectCounts(args.Sessions); len(projects) > 1 {
					section(s.tx.OverviewProjectsHeading())
					row("session-overview-project-all", s.tx.OverviewAllProjects(), "", nil, ctrl.Project == "", func() { ctrl.SetProject("") })
					for _, proj := range projects {
						row("session-overview-project-"+proj.Name, proj.Name, fmt.Sprint(proj.Count), nil, ctrl.Project == proj.Name,
							func() { ctrl.SetProject(proj.Name) })
					}
				}
				if len(f.rest) > 0 {
					section(s.tx.OverviewNotShown())
					for _, card := range f.rest {
						color := overviewStatusColor(card.StatusKind, s.colors, s.p)
						row("session-overview-put-"+card.ID, card.Title, "+", &color, false, func() { ctrl.PutUp(card.ID) }).
							Label(s.tx.OverviewPutUp() + ": " + card.Title)
					}
				}
			})
		})
	})
}

// renderArrange switches between the two ready layouts. Neither is on once the
// user moved the tiles; a press on one lays them out again.
func (ctrl *Controller) renderArrange(c *ui.Context, f *overviewFrame) {
	if len(f.page) < 3 {
		return
	}
	s := f.style
	ui.Row(c).FillWidth().Height(28).Shrink(0).Padding(2).Margin(0, 0, 5, 0).Gap(2).Radius(8).Background(s.p.Text.Alpha(0.05)).Children(func() {
		for i, label := range []string{s.tx.OverviewLayoutAuto(), s.tx.OverviewLayoutFocus()} {
			arrange := Arrangement(i)
			on := ctrl.Arrange == arrange && ctrl.own[ctrl.wall.view] == nil
			b := ui.ButtonBase(c.Key("session-overview-arrange-" + label)).Grow(1).Basis(0).Height(24).Radius(6).Center().
				Label(label).AccessSelected(on)
			fg := s.tones.Secondary
			if on {
				fg = s.p.Text
				b.Background(s.p.SurfaceRaised).Shadow(0, 1, 2, 0, s.shadow(0.10, 0.3))
			}
			b.OnClick(func() { ctrl.SetArrange(arrange) })
			b.Children(func() {
				ui.Text(c, label).FontSize(kit.FontMicro).FontWeight(kit.WeightMedium).TextColor(fg).SingleLine()
			})
		}
	})
}
