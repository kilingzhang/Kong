package overview

import (
	"fmt"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

const (
	wallPillH  = float32(24)
	wallPanelW = float32(252)
)

func overviewFilterColor(filter StatusFilter, colors kit.SidebarSessionColors, p kit.Palette) s.Color {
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
	el.Style(live.Style(func() s.Attr {
		if f.pillLeft {
			return s.Left(6)
		}
		return s.Right(f.right + 6)
	}))
}

// pillWidth is the room the title line of the corner tile keeps for the pill.
func (ctrl *Controller) pillWidth(f *overviewFrame) float32 {
	wide := func(text string, weight int) float32 {
		w := ui.ShapeText(text, s.Of(s.FontSize(kit.FontMicro), s.FontWeight(s.Weight(weight))), 0).Width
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
func (ctrl *Controller) renderPill(f *overviewFrame) {
	args, st := f.args, f.style
	pill := ui.Row().Key("session-overview-pill").
		Style(s.Position(s.Absolute), s.ZIndex(overTiles), s.Top((wallHeaderH-wallPillH)/2), s.Height(wallPillH), s.Radius(7), s.Align(s.Center), s.Overflow(s.Clip), s.Background(st.p.SurfaceRaised), s.BorderWidth(0.5), s.BorderColor(st.p.BorderStrong))
	f.toCorner(pill)
	part := func(key, label string, act func()) ui.Element {
		b := ui.ButtonBase().Key(key).Style(s.Height(wallPillH), s.Padding(0, 7), s.Gap(5), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Label(label).Tooltip(label)
		b.Style(kit.Hovered(s.Background(st.p.Hover)))
		b.Style(s.Pressed(s.Background(st.p.Pressed)))
		b.OnClick(act)
		return b
	}
	text := func(t string, weight int, color s.Color) {
		ui.Text(t).Style(s.MaxWidth(120), s.FontSize(kit.FontMicro), s.FontWeight(s.Weight(weight)), s.FontFeatures("tnum"), s.TextColor(color), s.SingleLine(true))
	}
	dot := func(color s.Color) { kit.RenderStatusDot(6, color) }
	line := func() {
		ui.Box().Style(s.Width(0.5), s.Height(wallPillH), s.NoShrink(true), s.Background(st.p.BorderStrong))
	}
	pill.Children(func() {
		live.Show(func() bool { return f.missed > 0 }, func() {
			need := part("session-overview-missed", live.Read(func() string { return fmt.Sprintf("%s: %d", st.tx.OverviewWaiting(), f.missed) }), func() {
				ctrl.Project = ""
				ctrl.pick(args, ctrl.missedFilter(f))
			})
			need.Style(s.Background(st.colors.Pending.Alpha(0.16))).Children(func() {
				dot(st.colors.Pending)
				live.View(func() {
					text(live.Read(func() string { return fmt.Sprint(f.missed) }), kit.WeightStrong, st.colors.Pending)
				})
			})
			line()
		})
		menu := part("session-overview-menu", st.tx.OverviewFilter(), func() { ctrl.Panel = !ctrl.Panel })
		menu.Style(live.Style(func() s.Attr {
			if ctrl.Panel {
				return s.Background(st.p.Hover)
			}
			return s.Of()
		}))
		menu.Children(func() {
			live.Show(func() bool { return ctrl.Filter != FilterAll }, func() {
				live.View(func() {
					dot(live.Read(func() s.Color { return overviewFilterColor(ctrl.Filter, st.colors, st.p) }))
				})
			})
			live.View(func() {
				text(live.Read(func() string { return f.pillText(ctrl) }), kit.WeightStrong, st.p.Text)
				text(live.Read(func() string { return fmt.Sprint(f.counts[ctrl.Filter]) }), kit.WeightMedium, st.tones.Secondary)
			})
			kit.WSChevronDownIcon.DrawView(9, st.tones.Tertiary, 0, true)
		})
		live.Show(func() bool { return f.pages > 1 }, func() {
			line()
			part("session-overview-page-next", st.tx.OverviewNextPage(), func() { ctrl.Page = (ctrl.Page + 1) % f.pages }).Children(func() {
				live.View(func() {
					text(live.Read(func() string { return f.pageText(ctrl) }), kit.WeightMedium, st.tones.Secondary)
				})
			})
		})
		line()
		part("session-overview-close", st.tx.OverviewClose()+" · Esc", args.OnClose).Style(s.Width(26), s.Padding(0)).Children(func() {
			kit.CloseIcon.StandardView(st.tones.Secondary)
		})
	})
}

// missedFilter is the filter that shows the sessions waiting out of view.
func (ctrl *Controller) missedFilter(f *overviewFrame) StatusFilter {
	all := filterCounts(f.sessions)
	for _, flt := range []StatusFilter{FilterNeedsYou, FilterStalled, FilterFailed} {
		if all[flt] > 0 && flt != ctrl.Filter {
			return flt
		}
	}
	return FilterNeedsYou
}

// renderPanel is the one menu of the wall: which sessions, how they are laid
// out, and the ones that are not on it.
func (ctrl *Controller) renderPanel(f *overviewFrame) {
	live.View(func() {
		args, st := f.args, f.style
		ui.ButtonBase().Key("session-overview-panel-backdrop").Style(s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Bottom(0)).
			AccessHidden(true).OnClick(func() { ctrl.Panel = false })
		panel := ui.Column().Key("session-overview-panel").
			Style(s.Position(s.Absolute), live.Style(func() s.Attr { return s.Top(f.top + wallHeaderH) }), live.Style(func() s.Attr { return s.Width(min(wallPanelW, f.w-12)) }), live.Style(func() s.Attr { return s.MaxHeight(min(560, f.h-wallHeaderH-12)) }), s.Radius(11), s.Overflow(s.Clip), s.Background(st.p.SurfaceRaised), s.BorderWidth(0.5), s.BorderColor(st.p.BorderStrong), s.Shadow(s.BoxShadow{X: 0, Y: 12, Blur: 32, Spread: 0, Color: st.shadow(0.16, 0.5)}))
		f.toCorner(panel)
		if !args.MotionDisabled() {
			panel.Style(ui.Animate(&ui.Transition{Animation: ui.Animation{Duration: 130 * time.Millisecond, Ease: kit.MotionEaseOut}, Opacity: true}), s.Enter(s.Opacity(0)))
		}
		row := func(key, label, detail string, dot *s.Color, on bool, act func()) ui.Element {
			b := ui.ButtonBase().Key(key).Style(s.Width(s.Fill), s.Height(28), s.NoShrink(true), s.Padding(0, 9), s.Radius(7), s.Gap(8), s.Align(s.Center)).Label(label)
			weight := kit.WeightRegular
			if on {
				weight = kit.WeightStrong
				b.Style(s.Background(st.p.Text.Alpha(0.06)))
			} else {
				b.Style(kit.Hovered(s.Background(st.p.Hover)), s.Pressed(s.Background(st.p.Pressed)))
			}
			b.OnClick(act)
			return b.Children(func() {
				if dot != nil {
					kit.RenderStatusDot(6, *dot)
				}
				ui.Text(label).Style(s.Grow(1), s.Shrink(1), s.MinWidth(0), s.FontSize(kit.FontLabel), s.FontWeight(s.Weight(weight)), s.TextColor(st.p.Text), s.SingleLine(true))
				if detail != "" {
					ui.Text(detail).Style(s.NoShrink(true), s.FontSize(kit.FontMicro), s.FontFeatures("tnum"), s.TextColor(st.tones.Tertiary), s.SingleLine(true))
				}
			})
		}
		section := func(title string) {
			ui.Box().Style(s.Width(s.Fill), s.Height(0.5), s.NoShrink(true), s.Margin(5, 8), s.Background(st.p.Border))
			if title != "" {
				ui.Text(title).Style(s.Padding(3, 9), s.FontSize(kit.FontMicro), s.FontWeight(kit.WeightMedium), s.TextColor(st.tones.Tertiary), s.SingleLine(true))
			}
		}
		panel.Children(func() {
			ui.ScrollView().Key("session-overview-panel-scroll").Style(s.Width(s.Fill), s.Shrink(1), s.MinHeight(0)).TrackScroll(&ctrl.PanelScroll).ScrollbarAxes(false, true).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(5), s.Gap(1)).Children(func() {
					ctrl.renderArrange(f)
					for flt := FilterAll; flt <= FilterIdle; flt++ {
						if live.Read(func() bool { return f.counts[flt] == 0 && flt != FilterAll && flt != ctrl.Filter }) {
							continue
						}
						var dot *s.Color
						if flt != FilterAll {
							color := overviewFilterColor(flt, st.colors, st.p)
							dot = &color
						}
						live.View(func() {
							row(fmt.Sprintf("session-overview-filter-%d", flt), live.Read(func() string { return flt.Label(st.tx) }), live.Read(func() string { return fmt.Sprint(f.counts[flt]) }), dot,
								live.Read(func() bool { return ctrl.Filter == flt }), func() { ctrl.pick(args, flt) }).
								Role(ui.RoleTab).AccessSelected(live.Of(func() bool { return ctrl.Filter == flt })).Label(live.Of(func() string { return st.tx.OverviewFilter() + ": " + flt.Label(st.tx) }))
						})
					}
					live.View(func() {
						if projects := live.Read(func() []projectCount { return overviewProjectCounts(f.sessions) }); len(projects) > 1 {
							section(st.tx.OverviewProjectsHeading())
							live.View(func() {
								row("session-overview-project-all", st.tx.OverviewAllProjects(), "", nil, live.Read(func() bool { return ctrl.Project == "" }), func() { ctrl.SetProject("") })
							})
							for _, proj := range projects {
								live.View(func() {
									row("session-overview-project-"+proj.Name, proj.Name, fmt.Sprint(proj.Count), nil, live.Read(func() bool { return ctrl.Project == proj.Name }),
										func() { ctrl.SetProject(proj.Name) })
								})
							}
						}
					})
					live.Show(func() bool { return len(f.rest) > 0 }, func() {
						section(st.tx.OverviewNotShown())
						live.View(func() {
							for _, card := range live.Read(func() []SessionCard { return f.rest }) {
								color := overviewStatusColor(card.StatusKind, st.colors, st.p)
								row("session-overview-put-"+card.ID, card.Title, "+", &color, false, func() { ctrl.PutUp(card.ID) }).
									Label(st.tx.OverviewPutUp() + ": " + card.Title)
							}
						})
					})
				})
			})
		})
	})
}

// renderArrange switches between the two ready layouts. Neither is on once the
// user moved the tiles; a press on one lays them out again.
func (ctrl *Controller) renderArrange(f *overviewFrame) {
	live.Show(func() bool { return len(f.page) >= 3 }, func() {
		st := f.style
		ui.Row().Style(s.Width(s.Fill), s.Height(28), s.NoShrink(true), s.Padding(2), s.Margin(0, 0, 5, 0), s.Gap(2), s.Radius(8), s.Background(st.p.Text.Alpha(0.05))).Children(func() {
			for i, label := range []string{st.tx.OverviewLayoutAuto(), st.tx.OverviewLayoutFocus()} {
				arrange := Arrangement(i)
				on := live.Of(func() bool { return ctrl.Arrange == arrange && ctrl.own[ctrl.wall.view] == nil })
				b := ui.ButtonBase().Key("session-overview-arrange-"+label).Style(s.Grow(1), s.Basis(0), s.Height(24), s.Radius(6), s.Align(s.Center), s.Justify(s.Center)).
					Label(label).AccessSelected(on)
				fg := live.Of(func() s.Color {
					if on() {
						return st.p.Text
					}
					return st.tones.Secondary
				})
				b.Style(live.Style(func() s.Attr {
					if on() {
						return s.Of(s.Background(st.p.SurfaceRaised), s.Shadow(s.BoxShadow{X: 0, Y: 1, Blur: 2, Spread: 0, Color: st.shadow(0.10, 0.3)}))
					}
					return s.Of()
				}))
				b.OnClick(func() { ctrl.SetArrange(arrange) })
				b.Children(func() {
					ui.Text(label).Style(s.FontSize(kit.FontMicro), s.FontWeight(kit.WeightMedium), s.TextColor(fg), s.SingleLine(true))
				})
			}
		})
	})
}
