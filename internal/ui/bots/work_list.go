package bots

import (
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// renderProfileTabsBar stays above the Bot's profile and its sessions list:
// the top switch between the two, and the line that parts it from the page.
func (ctl *Controller) renderProfileTabsBar(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, st *pageState, active int) {
	side := ctl.host.TouchControlSize(c, 30)
	ui.Row(c.Key("bot-profile-tabs")).FillWidth().Height(side+18).Shrink(0).Padding(8, 2*side+20, 8, 12).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Absolute().Bottom(0).Left(0).Right(0).Height(1).Background(p.Border)
		parts := ui.SegmentedBase(c, &st.profileTab, 2)
		track := parts.Track
		if track.Changed() {
			kit.PlayTouchHapticSelection(c)
			ctl.closeWorkDetail(st)
		}
		touch := kit.UsesTouchControls(c) || kit.IsPhoneWorkspace(c)
		trackH, trackPad, trackRadius := float32(30), float32(2), float32(9)
		segH, segRadius, fontSize := float32(26), float32(7), kit.FontLabel
		if touch {
			trackH, trackPad, trackRadius = 36, 3, 10
			segH, segRadius, fontSize = 30, 8, kit.FontBody
		}
		_, _, _, _, _, trackColor, segmentColor, _ := kit.SettingsSurfacesFor(c.Theme())
		track.Height(trackH).Padding(trackPad).Gap(2).Radius(trackRadius).Background(trackColor).Border(1, p.Text.Alpha(.08)).Grow(1).MinWidth(0).Label(tx.BotsProfileTabs())
		handles := ui.Local(track, "segments", func() []ui.Handle { return make([]ui.Handle, 2) })
		if len(*handles) != 2 {
			*handles = make([]ui.Handle, 2)
		}
		var position float32
		if kit.MotionContextDisabled(c) {
			position = track.Jump("selection", float32(st.profileTab))
		} else {
			position = track.AnimateTo("selection", float32(st.profileTab), kit.MotionSelectionGlideAnim(kit.MotionContextMode(c)))
		}
		labels := [2]string{tx.BotsProfileTabProfile(), tx.BotsProfileTabSessions()}
		track.Children(func() {
			for i, label := range labels {
				c.Key(i)
				b := parts.Segment(i).Bind(&(*handles)[i]).Label(label).Height(segH).Padding(0, 8).Radius(segRadius).Center().Grow(1).MinWidth(0)
				if i != st.profileTab && kit.TouchHover(c, b) {
					b.Background(p.Text.Alpha(.05))
				} else if i != st.profileTab && b.Pressed() {
					b.Background(p.Text.Alpha(.08))
				}
				kit.ApplyHoverColorTransition(c, b)
				tone, weight := p.Muted, kit.WeightRegular
				if i == st.profileTab {
					tone, weight = p.Text, kit.WeightMedium
				}
				b.Children(func() {
					ui.Row(c).AlignItems(ui.Center).Justify(ui.Center).Gap(5).MinWidth(0).Children(func() {
						ui.Text(c, label).FontSize(fontSize).FontWeight(weight).TextColor(tone).SingleLine()
						if i == profileTabSessions && active > 0 {
							ui.Row(c.Key("count")).Padding(1, 6).Radius(8).Background(p.Accent.Alpha(.16)).AlignItems(ui.Center).Shrink(0).Children(func() {
								ui.Text(c, strconv.Itoa(active)).FontSize(kit.Smaller(fontSize)).FontWeight(kit.WeightStrong).TextColor(p.Accent).SingleLine().FontFeatures("tnum")
							})
						}
					})
				})
			}
		})
		track.Draw(func(pa *ui.Painter, _ ui.Rect) {
			if len(*handles) == 0 {
				return
			}
			pos := max(0, min(position, float32(len(*handles)-1)))
			left := int(math.Floor(float64(pos)))
			right := min(left+1, len(*handles)-1)
			a, b := (*handles)[left].Bounds(c), (*handles)[right].Bounds(c)
			f := pos - float32(left)
			r := ui.Rect{X: a.X + (b.X-a.X)*f, Y: a.Y, W: a.W + (b.W-a.W)*f, H: a.H}
			rim := p.Text.Alpha(.14)
			if c.Theme().Dark {
				rim = p.Text.Alpha(.18)
			}
			pa.Shadow(r, segRadius, 0, 1, 2.5, 0, ui.RGBA(0, 0, 0, .14))
			pa.Fill(r, segmentColor, segRadius)
			pa.Stroke(r, rim, segRadius, .5)
		})
	})
}

// renderWorkList shows every session a Bot started: a search field, filters for
// all, active and moved sessions, and one card per session.
func (ctl *Controller) renderWorkList(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, st *pageState, list []WorkSession) {
	body := ui.Scroll(c.Key("bot-profile-body-work")).TrackScroll(&st.workScroll).FillWidth().Grow(1).MinHeight(0)
	st.view = body.LayoutBounds()
	body.Children(func() {
		ui.Column(c).FillWidth().MinWidth(0).Padding(12, 12, 24, 12).Gap(10).Children(func() {
			if len(list) == 0 {
				renderWorkEmpty(c, p, tx.BotsSessionsEmpty(), tx.BotsSessionsEmptyNote(e.Name))
				return
			}
			ctl.renderPageSearch(c, p, tx, pageSearch{key: "bot-work-search", label: tx.BotsSessionsSearch(), placeholder: tx.BotsSessionsSearchPlaceholder(), query: &st.workQuery, field: &st.workSearch, enter: func() bool {
				shown := st.filteredWork(tx, list)
				if len(shown) > 0 {
					ctl.openWorkDetail(st, shown[0].ID)
				}
				return len(shown) > 0
			}})
			ctl.renderWorkFilters(c, p, tx, st, list)
			shown := st.filteredWork(tx, list)
			if len(shown) == 0 {
				msg := tx.BotsSessionsFilterEmpty()
				if strings.TrimSpace(st.workQuery) != "" {
					msg = tx.BotsSessionsNoMatch()
				}
				renderWorkEmpty(c, p, msg, "")
				return
			}
			for _, w := range shown {
				ctl.renderWorkCard(c, p, tx, e, st, w)
			}
		})
	})
}

// pageSearch is a search field on a page of the profile.
type pageSearch struct {
	key, label, placeholder string

	query *string
	field *ui.Handle
	enter func() bool // handles Return, or nil
}

func (ctl *Controller) renderPageSearch(c *ui.Context, p kit.Palette, tx locales.Messages, s pageSearch) {
	key, query := s.key, s.query
	h, font := float32(32), kit.FontBody
	if kit.IsPhoneWorkspace(c) {
		h, font = 42, kit.FontHeading
	}
	focused := s.field.Focused(c)
	box := ui.Row(c.Key(key)).FillWidth().MinWidth(0).Height(h).Radius(9).Padding(0, 10).Gap(7).AlignItems(ui.Center)
	switch {
	case focused:
		box.Background(p.SurfaceSubtle).Border(1, p.Accent.Alpha(.55))
	case box.Hovered():
		box.Background(p.Text.Alpha(.075)).Border(1, p.Border)
	default:
		box.Background(p.Text.Alpha(.04)).Border(1, p.Border.Alpha(.8))
	}
	kit.ApplyHoverColorTransition(c, box)
	box.Children(func() {
		kit.AgentSearchIcon.DrawView(c, font, p.Tertiary, 0, true).Shrink(0)
		in := ui.TextInputBase(c.Key(key+"-in"), query).Bind(s.field).Grow(1).FillHeight().MinWidth(0).FontSize(font).
			TextColor(p.Text).PlaceholderColor(p.Tertiary).Placeholder(s.placeholder).Label(s.label)
		in.OnTextKey(func(k ui.TextKey) bool {
			if k.Key == ui.KeyEscape && *query != "" {
				*query = ""
				c.Invalidate()
				return true
			}
			return k.Key == ui.KeyEnter && k.Mods == 0 && s.enter != nil && s.enter()
		})
		if *query != "" {
			clean := ui.ButtonBase(c.Key(key+"-clear")).Size(h-12, h-12).Radius(7).Center().Shrink(0).TabStop(false).Label(tx.BotsSearchClear())
			tone := p.Tertiary
			if kit.TouchHover(c, clean) {
				tone = p.Text
			}
			clean.Children(func() { kit.CloseIcon.DrawView(c, 10, tone, 0, true) })
			clean.OnClick(func() {
				*query = ""
				c.Invalidate()
			})
		}
	})
}

func (ctl *Controller) renderWorkFilters(c *ui.Context, p kit.Palette, tx locales.Messages, st *pageState, list []WorkSession) {
	active, moved := 0, 0
	for _, w := range list {
		if w.Running || w.Waiting {
			active++
		}
		if w.ShowInSessions {
			moved++
		}
	}
	items := []struct {
		filter int
		label  string
	}{
		{workFilterAll, tx.BotsSessionsFilterAll(len(list))},
		{workFilterActive, tx.BotsSessionsFilterActive(active)},
		{workFilterMoved, tx.BotsSessionsFilterMoved(moved)},
	}
	h, font := float32(26), kit.FontLabel
	if kit.IsPhoneWorkspace(c) {
		h, font = 32, kit.FontBody
	}
	ui.Row(c.Key("bot-work-filters")).FillWidth().MinWidth(0).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
		for _, it := range items {
			selected := st.workFilter == it.filter
			b := ui.ButtonBase(c.Key("bot-work-filter-"+strconv.Itoa(it.filter))).Height(h).Padding(0, 10).Radius(h / 2).Center().Label(it.label)
			tone, weight := p.Muted, kit.WeightMedium
			switch {
			case selected:
				b.Background(p.Accent.Alpha(.14)).Border(1, p.Accent.Alpha(.35))
				tone, weight = p.Accent, kit.WeightStrong
			case b.Pressed():
				b.Background(p.Pressed)
				tone = p.Text
			case kit.TouchHover(c, b):
				b.Background(p.Hover)
				tone = p.Text
			default:
				b.Border(1, p.Border)
			}
			kit.ApplyHoverColorTransition(c, b)
			b.Children(func() {
				ui.Text(c, it.label).FontSize(font).FontWeight(weight).TextColor(tone).SingleLine().FontFeatures("tnum")
			})
			filter := it.filter
			b.OnClick(func() {
				if st.workFilter == filter {
					return
				}
				ctl.host.TouchHapticSelection(c)
				st.workFilter = filter
				st.workScroll.Y = 0
				c.Invalidate()
			})
		}
	})
}

func (st *pageState) filteredWork(tx locales.Messages, list []WorkSession) []WorkSession {
	words := strings.Fields(strings.ToLower(st.workQuery))
	out := make([]WorkSession, 0, len(list))
	for _, w := range list {
		if st.workFilter == workFilterActive && !(w.Running || w.Waiting) {
			continue
		}
		if st.workFilter == workFilterMoved && !w.ShowInSessions {
			continue
		}
		if len(words) > 0 {
			text := strings.ToLower(workSessionTitle(tx, w) + " " + w.ProjectName)
			if slices.ContainsFunc(words, func(word string) bool { return !strings.Contains(text, word) }) {
				continue
			}
		}
		out = append(out, w)
	}
	return out
}

func (ctl *Controller) renderWorkCard(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, st *pageState, w WorkSession) {
	title := workSessionTitle(tx, w)
	status, tone := workSessionStatus(tx, p, w)
	sub := status
	if w.ProjectName != "" {
		sub = w.ProjectName + " · " + status
	}
	card := ui.Column(c.Key("bot-work-card-"+w.ID)).FillWidth().MinWidth(0).Radius(12).Clip().
		Background(p.Text.Alpha(.028)).Border(1, p.Border.Alpha(.85))
	card.Children(func() {
		row := ui.ButtonBase(c.Key("open")).Row().FillWidth().MinWidth(0).MinHeight(ctl.host.TouchControlSize(c, 52)).Padding(10, 10, 10, 8).Gap(9).AlignItems(ui.Center).Label(title).Description(sub)
		if row.Pressed() {
			row.Background(p.Pressed)
		} else if kit.TouchHover(c, row) {
			row.Background(p.Hover)
		}
		kit.ApplyHoverColorTransition(c, row)
		row.Children(func() {
			ui.Box(c).Size(14, 14).Center().Shrink(0).Children(func() {
				if w.Running {
					kit.RenderPixelOrbitSpinner(c, 11, c.Theme().Dark, kit.SidebarStatusSpritePalette(tone), kit.MotionDisabled(ctl.host.Motion(), c))
				} else {
					ui.Box(c).Size(7, 7).Radius(3.5).Background(tone)
				}
			})
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, title).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…")
				ui.Row(c).FillWidth().MinWidth(0).Gap(5).AlignItems(ui.Center).Wrap().Children(func() {
					subTone := p.Tertiary
					if w.Running || w.Waiting || w.Failed {
						subTone = tone
					}
					ui.Text(c, sub).FontSize(kit.FontLabel).FontFeatures("tnum").TextColor(subTone).SingleLine().Ellipsis("…").MaxWidthPercent(100)
					if w.ShowInSessions {
						workTag(c, p, tx.BotsWorkInSessions())
					}
				})
			})
			kit.ChevronRightIcon.DrawView(c, 12, p.Tertiary, 0, true).Shrink(0)
		})
		sid := w.ID
		kit.BindTouchClick(c, row, func() {
			ctl.host.TouchHapticSelection(c)
			ctl.openWorkDetail(st, sid)
		})
		ctl.host.AttachAdaptiveContextMenuLazy(c, p, row, "bot-work-menu-"+w.ID, title, func() []kit.ActionSheetItem {
			return ctl.workSessionMenuItems(tx, w)
		})
		ui.Row(c.Key("actions")).FillWidth().MinWidth(0).Padding(0, 10, 9, 33).Gap(6).Wrap().AlignItems(ui.Center).Children(func() {
			ctl.renderWorkActions(c, p, tx, e, w, true, func() {
				ctl.openWorkDetail(st, sid)
			})
		})
	})
}

func renderWorkEmpty(c *ui.Context, p kit.Palette, title, note string) {
	ui.Column(c.Key("bot-work-empty")).FillWidth().AlignItems(ui.Center).Gap(4).Padding(24, 12, 8, 12).Children(func() {
		ui.Text(c, title).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Muted).TextAlign(ui.Center)
		if note != "" {
			ui.Text(c, note).FontSize(kit.FontLabel).LineHeight(1.4).TextColor(p.Tertiary).TextAlign(ui.Center)
		}
	})
}
