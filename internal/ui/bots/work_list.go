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
	ui.Row(c.Key("bot-profile-tabs")).FillWidth().Height(ctl.barHeight(c)).Shrink(0).Padding(0, 2*side+pageEdge+10, 0, pageEdge).AlignItems(ui.Center).Children(func() {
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

const (
	// archivedWorkPage is how many archived sessions come at a time, and
	// archivedWorkSearched how many a search goes through at least.
	archivedWorkPage     = 50
	archivedWorkSearched = 1000
)

// renderWorkList shows every session a Bot started: a search field that stays
// in place, and one line per session under what goes on with it.
func (ctl *Controller) renderWorkList(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, st *pageState, list []WorkSession) {
	limit := archivedWorkPage * (1 + st.workMore)
	if st.workQuery != "" {
		limit = max(limit, archivedWorkSearched)
	}
	archived, total := ctl.host.ArchivedBotWork(e.ServerID, e.ID, limit)
	list, hidden := append(list, archived...), total-len(archived)
	ui.Column(c.Key("bot-profile-body-work")).FillWidth().Grow(1).MinHeight(0).Children(func() {
		if len(list) == 0 {
			renderWorkEmpty(c, p, tx.BotsSessionsEmpty(), tx.BotsSessionsEmptyNote(e.Name))
			return
		}
		groups := workGroups(tx, st.foundWork(tx, list))
		ui.Box(c.Key("find")).FillWidth().Shrink(0).Padding(pageEdge, pageEdge, 8, pageEdge).Children(func() {
			ctl.renderPageSearch(c, p, tx, pageSearch{key: "bot-work-search", label: tx.BotsSessionsSearch(), placeholder: tx.BotsSessionsSearchPlaceholder(), query: &st.workQuery, field: &st.workSearch, enter: func() bool {
				if len(groups) > 0 {
					ctl.openWork(st, groups[0].list[0])
				}
				return len(groups) > 0
			}})
		})
		if len(groups) == 0 {
			renderWorkEmpty(c, p, tx.BotsSessionsNoMatch(), "")
			return
		}
		ctl.renderWorkRows(c, p, tx, e, st, groups, hidden)
	})
}

// openWork shows a session here. One in the archive opens in Sessions, for that
// brings it back.
func (ctl *Controller) openWork(st *pageState, w WorkSession) {
	if w.Archived {
		ctl.host.OpenWorkSession(w.ID)
		return
	}
	ctl.openWorkDetail(st, w.ID)
}

// workGroup is the sessions that stand alike, under one heading.
type workGroup struct {
	key, title string
	list       []WorkSession
}

// workGroups puts what waits for the user first, then what runs, then the rest.
// Within a group the sessions keep their order.
func workGroups(tx locales.Messages, list []WorkSession) []workGroup {
	groups := []workGroup{
		{key: "waiting", title: tx.BotsWorkStatusWaiting()},
		{key: "running", title: tx.BotsWorkStatusRunning()},
		{key: "over", title: tx.BotsSessionsOver()},
	}
	for _, w := range list {
		at := 2
		switch {
		case w.Running:
			at = 1
		case w.Waiting:
			at = 0
		}
		groups[at].list = append(groups[at].list, w)
	}
	return slices.DeleteFunc(groups, func(g workGroup) bool { return len(g.list) == 0 })
}

// renderWorkRows draws the lines of the groups that are in view.
func (ctl *Controller) renderWorkRows(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, st *pageState, groups []workGroup, hidden int) {
	type line struct {
		key string
		g   *workGroup // a heading
		w   WorkSession
	}
	var lines []line
	for i := range groups {
		lines = append(lines, line{key: "group:" + groups[i].key, g: &groups[i]})
		for _, w := range groups[i].list {
			lines = append(lines, line{key: w.ID, w: w})
		}
	}
	if hidden > 0 {
		lines = append(lines, line{key: "more"})
	}
	lines = append(lines, line{key: "end"})
	_, _, bottom, _ := c.SafeArea()
	st.workRows.Key = func(i int) any { return lines[i].key }
	st.workRows.MoveAnimation = nil
	if !kit.MotionDisabled(ctl.host.Motion(), c) {
		glide := ui.Smooth
		st.workRows.MoveAnimation = &glide
	}
	ui.List(c.Key("bot-work-list"), &st.workRows, len(lines), func(i int) {
		switch l := lines[i]; {
		case l.g != nil:
			renderWorkHeading(c, p, *l.g, i == 0)
		case l.key == "more":
			label := tx.ShowMoreFmt(min(hidden, archivedWorkPage))
			ui.Box(c.Key("more")).FillWidth().Padding(4, pageEdge).Children(func() {
				btn := ui.ButtonBase(c.Key("btn")).Height(ctl.host.TouchControlSize(c, 30)).Padding(0, pageInset).Radius(8).AlignItems(ui.Center).Label(label)
				if kit.TouchHover(c, btn) {
					btn.Background(p.Hover)
				}
				btn.Children(func() {
					ui.Text(c, label).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Muted).SingleLine()
				})
				kit.BindTouchClick(c, btn, func() {
					st.workMore++
					c.Invalidate()
				})
			})
		case l.key == "end":
			ui.Box(c.Key("end")).Height(max(16, bottom))
		default:
			ctl.renderWorkRow(c, p, tx, e, st, l.w)
		}
	}).FillWidth().Grow(1).MinHeight(0).FocusRing(false).Label(tx.BotsProfileTabSessions())
}

func renderWorkHeading(c *ui.Context, p kit.Palette, g workGroup, first bool) {
	top := sectionGap - rowPad - 1 // the row above ends with these
	if first {
		top = 8 // and so does the search field
	}
	line, font := rowNote, kit.FontLabel
	if kit.IsPhoneWorkspace(c) {
		line, font = rowLine, kit.FontBody
	}
	ui.Row(c.Key("heading")).FillWidth().Height(top+line+rowTop).Padding(top, pageEdge+pageInset, rowTop, pageEdge+pageInset).Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Text(c, g.title).FontSize(font).FontWeight(kit.WeightStrong).TextColor(p.Muted).SingleLine()
		ui.Text(c, strconv.Itoa(len(g.list))).FontSize(font).FontFeatures("tnum").TextColor(p.Tertiary).SingleLine()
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
	box := ui.Row(c.Key(key)).FillWidth().MinWidth(0).Height(h).Radius(9).Padding(0, cardPad).Gap(markGap).AlignItems(ui.Center)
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
		ui.Box(c.Key(key+"-icon")).Size(markWidth, markWidth).Center().Shrink(0).Children(func() { kit.AgentSearchIcon.DrawView(c, font, p.Tertiary, 0, true) })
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

// foundWork is the sessions the search asks for, all of them without one.
func (st *pageState) foundWork(tx locales.Messages, list []WorkSession) []WorkSession {
	words := strings.Fields(strings.ToLower(st.workQuery))
	return slices.DeleteFunc(slices.Clone(list), func(w WorkSession) bool {
		text := strings.ToLower(workSessionTitle(tx, w) + " " + w.ProjectName)
		return slices.ContainsFunc(words, func(word string) bool { return !strings.Contains(text, word) })
	})
}

// workRowSize is how a session's line is laid out. Its mark, its title, its time
// and its buttons share the first line, what else there is to say has the second.
type workRowSize struct {
	title, note   float32 // font sizes
	line1, line2  float32
	padV, between float32
	button        float32
}

var (
	workRowPointer = workRowSize{title: kit.FontBody, note: kit.FontLabel, line1: rowLine, line2: rowNote, padV: rowPad, between: 1, button: 24}
	workRowTouch   = workRowSize{title: kit.FontHeading, note: kit.FontBody, line1: 22, line2: 18, padV: 9, between: 2, button: 40}
)

// renderWorkRow draws one session as a line that opens it here. Under the
// pointer its time makes room for what can be done with it; a finger, which
// cannot hover, always finds the menu at the end.
func (ctl *Controller) renderWorkRow(c *ui.Context, p kit.Palette, tx locales.Messages, e agentchat.BotEntry, st *pageState, w WorkSession) {
	sid, title := w.ID, workSessionTitle(tx, w)
	touch := kit.UsesTouchControls(c) || kit.IsPhoneWorkspace(c)
	size := workRowPointer
	if touch {
		size = workRowTouch
	}
	stop := w.Running && !touch
	room := size.button // what the buttons take at the end
	if stop {
		room += size.button + 2
	}
	at := ""
	if !w.Running {
		at = kit.ChatListTime(tx, w.UpdatedAt, c.Now())
	}
	notes := workNotes(tx, p, w)
	if touch && at != "" { // the menu has its place
		notes, at = append(notes, workNote{at, p.Tertiary}), ""
	}
	items := func() []kit.ActionSheetItem { return ctl.workSessionMenuItems(tx, e, w) }
	ui.Box(c.Key("bot-work-line")).FillWidth().Padding(0, pageEdge, 1, pageEdge).Children(func() {
		row := ui.Box(c.Key("row")).FillWidth().MinWidth(0).Radius(9)
		over := kit.TouchHover(c, row)
		row.Children(func() {
			open := ui.ButtonBase(c.Key("open")).Row().FillWidth().MinWidth(0).Padding(size.padV, pageInset).Gap(markGap).AlignItems(ui.Start).Radius(9).
				Label(title).Description(workSpoken(tx, p, w))
			switch {
			case open.Pressed():
				row.Background(p.Pressed)
			case over:
				row.Background(p.Hover)
			}
			kit.ApplyHoverColorTransition(c, row)
			// The last button stands right below the close button of the profile.
			end := (ctl.host.TouchControlSize(c, 30) - size.button) / 2
			acts := ui.Row(c.Key("acts")).Absolute().Top(size.padV + (size.line1-size.button)/2).Right(end).Gap(2).AlignItems(ui.Center)
			shown := touch || over || acts.FocusWithin()
			if !shown {
				acts.Opacity(0)
			}
			open.Children(func() {
				ui.Box(c.Key("lead")).Height(size.line1).Center().Shrink(0).Children(func() { ctl.renderWorkMark(c, p, tx, w) })
				ui.Column(c).Grow(1).MinWidth(0).Gap(size.between).Children(func() {
					ui.Row(c).FillWidth().MinWidth(0).Height(size.line1).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, title).FontSize(size.title).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
						ui.Row(c.Key("end")).Shrink(0).MinWidth(room).Justify(ui.End).Children(func() {
							if at != "" && !shown {
								ui.Text(c, at).FontSize(size.note).FontFeatures("tnum").TextColor(p.Tertiary).SingleLine()
							}
						})
					})
					ui.Row(c).FillWidth().MinWidth(0).Height(size.line2).AlignItems(ui.Center).Children(func() { renderWorkNotes(c, p, notes, size.note) })
				})
			})
			kit.BindTouchClick(c, open, func() {
				ctl.host.TouchHapticSelection(c)
				ctl.openWork(st, w)
			})
			ctl.host.AttachAdaptiveContextMenuLazy(c, p, open, "bot-work-menu-"+sid, title, items)
			acts.Children(func() {
				if stop {
					ctl.quietButton(c, p, "stop", tx.BotsWorkStop(), kit.AgentStopIcon).Size(size.button, size.button).Radius(7).OnClick(func() { ctl.stopWork(tx, e, w) })
				}
				more := ctl.quietButton(c, p, "more", tx.BotsMoreActions(title), kit.RDMoreIcon).Size(size.button, size.button).Radius(7)
				ctl.host.AttachAdaptiveMenuButtonLazy(c, p, more, "bot-work-more-"+sid, title, items)
			})
		})
	})
}

// renderWorkEmpty stands in place of the list: under the planet with a note, or
// in words alone for a search that finds nothing.
func renderWorkEmpty(c *ui.Context, p kit.Palette, title, note string) {
	ui.Column(c.Key("bot-work-empty")).FillWidth().AlignItems(ui.Center).Gap(4).Padding(24, 12, 8, 12).Children(func() {
		if note != "" {
			kit.RenderEmptyMark(c, p).Margin(0, 0, 6, 0)
		}
		ui.Text(c, title).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Muted).TextAlign(ui.Center)
		if note != "" {
			ui.Text(c, note).FontSize(kit.FontLabel).LineHeight(1.4).TextColor(p.Tertiary).TextAlign(ui.Center)
		}
	})
}
