package bots

import (
	"slices"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// renderTabsBar stays above the Bot's profile and its sessions list: the top
// switch between the two, and the line that parts it from the page.
func (v *profile) renderTabsBar() {
	ctl, p, tx, st := v.ctl, v.p, v.tx, v.st
	side := kit.WorkspaceControlSize(30)
	trackH, trackPad, trackRadius := float32(30), float32(2), float32(9)
	segH, segRadius, fontSize := float32(26), float32(7), kit.FontLabel
	if kit.UsesTouchControls() || v.phone {
		trackH, trackPad, trackRadius = 36, 3, 10
		segH, segRadius, fontSize = 30, 8, kit.FontBody
	}
	_, _, _, _, _, ground, _, _ := kit.SettingsSurfacesFor(kit.Theme())
	ui.Row().Key("bot-profile-tabs").Style(s.Width(s.Fill), s.Height(barHeight()), s.NoShrink(true), s.Padding(0, 2*side+pageEdge+10, 0, pageEdge), s.Align(s.Center)).Children(func() {
		barLine(p)
		tab := live.Field(func() *int { return &st.profileTab })
		parts := ui.SegmentedBase(tab)
		track := parts.Group.Label(tx.BotsProfileTabs()).
			Style(s.Height(trackH), s.Padding(trackPad), s.Gap(2), s.Radius(trackRadius), s.Background(ground), s.BorderWidth(1), s.BorderColor(p.Text.Alpha(.08)), s.Grow(1), s.MinWidth(0)).
			OnChange(func() {
				kit.PlayTouchHapticSelection()
				ctl.closeWorkDetail(st)
			})
		var segments []ui.Element
		track.Children(func() {
			for i, label := range []string{tx.BotsProfileTabProfile(), tx.BotsProfileTabSessions()} {
				b := parts.Segment().Label(label).Style(s.Height(segH), s.Padding(0, 8), s.Radius(segRadius), s.Align(s.Center), s.Justify(s.Center), s.Grow(1), s.MinWidth(0), s.Gap(5),
					s.FontSize(fontSize), s.FontWeight(kit.WeightRegular), s.TextColor(p.Muted),
					kit.Hovered(s.Background(p.Text.Alpha(.05))), s.Pressed(s.Background(p.Text.Alpha(.08))),
					s.Checked(s.Background(s.Transparent), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text)))
				kit.ApplyHoverColorTransition(b)
				b.Children(func() {
					ui.Text(label).Style(s.SingleLine(true))
					if i == profileTabSessions {
						v.renderWorkCount(kit.Smaller(fontSize))
					}
				})
				segments = append(segments, b)
			}
		})
		kit.MarkSegment(track, segments, tab, kit.MotionSelectionGlideAnim(kit.MotionContextMode()), segRadius)
	})
}

// renderWorkCount says how many sessions run or wait for the user.
func (v *profile) renderWorkCount(font float32) {
	p := v.p
	live.From(func() int {
		e := v.bot()
		return workActiveCount(v.ctl.host.BotWorkSessions(e.ServerID, e.ID))
	}, func(n int) {
		if n == 0 {
			return
		}
		ui.Row().Key("count").Style(s.Padding(1, 6), s.Radius(8), s.Background(p.Accent.Alpha(.16)), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			ui.Text(strconv.Itoa(n)).Style(s.FontSize(font), s.FontWeight(kit.WeightStrong), s.TextColor(p.Accent), s.SingleLine(true), s.FontFeatures("tnum"))
		})
	})
}

const (
	// archivedWorkPage is how many archived sessions come at a time, and
	// archivedWorkSearched how many a search goes through at least.
	archivedWorkPage     = 50
	archivedWorkSearched = 1000
)

// workFound is every session a Bot started, as the list shows it.
type workFound struct {
	groups []workGroup // those the search asks for
	total  int         // with those it does not ask for
	hidden int         // in the archive, not asked for yet
}

func (v *profile) findWork() workFound {
	e, st := v.bot(), v.st
	limit := archivedWorkPage * (1 + st.workMore)
	if st.workQuery != "" {
		limit = max(limit, archivedWorkSearched)
	}
	archived, total := v.ctl.host.ArchivedBotWork(e.ServerID, e.ID, limit)
	list := slices.Concat(v.ctl.host.BotWorkSessions(e.ServerID, e.ID), archived)
	return workFound{groups: workGroups(v.tx, st.foundWork(v.tx, list)), total: len(list), hidden: total - len(archived)}
}

// renderWorkList shows every session a Bot started: a search field that stays
// in place, and one line per session under what goes on with it.
func (v *profile) renderWorkList() {
	p, tx, st := v.p, v.tx, v.st
	found := live.Memo(v.findWork)
	ui.Column().Key("bot-profile-body-work").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
		live.Show(func() bool { return found().total > 0 }, func() {
			ui.Box().Key("find").Style(s.Width(s.Fill), s.NoShrink(true), s.Padding(pageEdge, pageEdge, 8, pageEdge)).Children(func() {
				pageSearch{key: "bot-work-search", label: tx.BotsSessionsSearch(), placeholder: tx.BotsSessionsSearchPlaceholder(), query: func() *string { return &st.workQuery }, enter: func() bool {
					groups := v.findWork().groups
					if len(groups) > 0 {
						v.openWork(groups[0].list[0])
					}
					return len(groups) > 0
				}}.render(p, tx)
			})
			live.Show(func() bool { return len(found().groups) > 0 }, func() { v.renderWorkRows(found) }, func() {
				renderWorkEmpty(p, tx.BotsSessionsNoMatch(), "")
			})
		}, func() {
			live.From(func() string { return v.bot().Name }, func(name string) { renderWorkEmpty(p, tx.BotsSessionsEmpty(), tx.BotsSessionsEmptyNote(name)) })
		})
	})
}

// openWork shows a session here. One in the archive opens in Sessions, for that
// brings it back.
func (v *profile) openWork(w WorkSession) {
	if w.Archived {
		v.ctl.host.OpenWorkSession(w.ID)
		return
	}
	v.ctl.openWorkDetail(v.st, w.ID)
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

// workLine is a line of the list: a heading, a session, the way to more of the
// archive, or the room at the end.
type workLine struct {
	key     string
	heading string
	count   int  // of the sessions below a heading
	first   bool // the heading stands below the search field
	more    int  // sessions a press brings
	w       WorkSession
}

func (found workFound) lines() []workLine {
	var lines []workLine
	for i, g := range found.groups {
		lines = append(lines, workLine{key: "group:" + g.key, heading: g.title, count: len(g.list), first: i == 0})
		for _, w := range g.list {
			lines = append(lines, workLine{key: w.ID, w: w})
		}
	}
	if found.hidden > 0 {
		lines = append(lines, workLine{key: "more", more: min(found.hidden, archivedWorkPage)})
	}
	return append(lines, workLine{key: "end"})
}

// renderWorkRows draws the lines that are in view.
func (v *profile) renderWorkRows(found func() workFound) {
	c := ui.Current()
	list := live.List(func() []workLine { return found().lines() }, func(l workLine) string { return l.key }, func(l workLine, _ ui.ListRow) {
		switch {
		case l.heading != "":
			renderWorkHeading(v.p, l)
		case l.more > 0:
			v.renderWorkMore(l.more)
		case l.key == "end":
			ui.Box().Style(s.Height(func() float32 { return max(16, c.SafeArea().Get().Bottom) }))
		default:
			v.renderWorkRow(l.w)
		}
	}).Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Label(v.tx.BotsProfileTabSessions())
	if !kit.MotionContextDisabled() {
		list.MoveAnimation(ui.Smooth)
	}
	list.TrackScroll(&v.st.workScroll).Key("bot-work-list").FocusRing(false)
}

func (v *profile) renderWorkMore(n int) {
	p, label := v.p, v.tx.ShowMoreFmt(n)
	ui.Box().Style(s.Width(s.Fill), s.Padding(4, pageEdge)).Children(func() {
		btn := ui.ButtonBase().Key("more").Label(label).Style(s.Height(kit.WorkspaceControlSize(30)), s.Padding(0, pageInset), s.Radius(8), s.Align(s.Center), kit.Hovered(s.Background(p.Hover)))
		btn.Children(func() {
			ui.Text(label).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(p.Muted), s.SingleLine(true))
		})
		kit.BindTouchClick(btn, func() { v.st.workMore++ })
	})
}

func renderWorkHeading(p kit.Palette, l workLine) {
	top := sectionGap - rowPad - 1 // the row above ends with these
	if l.first {
		top = 8 // and so does the search field
	}
	line, font := rowNote, kit.FontLabel
	if kit.IsPhoneWorkspace() {
		line, font = rowLine, kit.FontBody
	}
	ui.Row().Key("heading").Style(s.Width(s.Fill), s.Height(top+line+rowTop), s.Padding(top, pageEdge+pageInset, rowTop, pageEdge+pageInset), s.Gap(6), s.Align(s.Center)).Children(func() {
		ui.Text(l.heading).Style(s.FontSize(font), s.FontWeight(kit.WeightStrong), s.TextColor(p.Muted), s.SingleLine(true))
		ui.Text(strconv.Itoa(l.count)).Style(s.FontSize(font), s.FontFeatures("tnum"), s.TextColor(p.Tertiary), s.SingleLine(true))
	})
}

// pageSearch is a search field on a page of the profile.
type pageSearch struct {
	key, label, placeholder string

	query func() *string
	enter func() bool // handles Return, or nil
}

func (find pageSearch) render(p kit.Palette, tx locales.Messages) {
	h, font := float32(32), kit.FontBody
	if kit.IsPhoneWorkspace() {
		h, font = 42, kit.FontHeading
	}
	query := live.Field(find.query)
	box := ui.Row().Key(find.key).Style(s.Width(s.Fill), s.MinWidth(0), s.Height(h), s.Radius(9), s.Padding(0, cardPad), s.Gap(markGap), s.Align(s.Center),
		s.Background(p.Text.Alpha(.04)), s.BorderWidth(1), s.BorderColor(p.Border.Alpha(.8)), kit.Hovered(s.Background(p.Text.Alpha(.075)), s.BorderColor(p.Border)))
	box.Style(kit.Holds(box.FocusWithin, s.Background(p.SurfaceSubtle), s.BorderColor(p.Accent.Alpha(.55))))
	kit.ApplyHoverColorTransition(box)
	box.Children(func() {
		ui.Box().Style(s.Width(markWidth), s.Height(markWidth), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() { kit.AgentSearchIcon.DrawView(font, p.Tertiary, 0, true) })
		ui.TextInputBase(query).Placeholder(find.placeholder).OnTextKey(func(k ui.TextKey) bool {
			if k.Key == ui.KeyEscape && query.Peek() != "" {
				query.Set("")
				return true
			}
			return k.Key == ui.KeyEnter && k.Mods == 0 && find.enter != nil && find.enter()
		}).Key(find.key+"-in").Label(find.label).
			Style(s.Grow(1), s.Height(s.Fill), s.MinWidth(0), s.FontSize(font), s.TextColor(p.Text), s.PlaceholderColor(p.Tertiary))
		ui.Show(func() bool { return query.Get() != "" }, func() {
			clean := ui.ButtonBase().Key(find.key+"-clear").Style(s.Width(h-12), s.Height(h-12), s.Radius(7), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
				s.TextColor(p.Tertiary), kit.Hovered(s.TextColor(p.Text))).TabStop(false).Label(tx.BotsSearchClear())
			clean.Children(func() { kit.CloseIcon.DrawView(10, s.Color{}, 0, true) })
			clean.OnClick(func() { query.Set("") })
		})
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
func (v *profile) renderWorkRow(w WorkSession) {
	c, ctl, p, tx := ui.Current(), v.ctl, v.p, v.tx
	title := workSessionTitle(tx, w)
	touch := kit.UsesTouchControls() || v.phone
	size := workRowPointer
	if touch {
		size = workRowTouch
	}
	stop := w.Running && !touch
	room := size.button // what the buttons take at the end
	if stop {
		room += size.button + 2
	}
	at := live.Of(func() string { return kit.ChatListTime(tx, w.UpdatedAt, c.Now()) })
	items := func() []kit.ActionSheetItem { return ctl.workSessionMenuItems(tx, v.bot(), w) }
	ui.Box().Key("bot-work-line").Style(s.Width(s.Fill), s.Padding(0, pageEdge, 1, pageEdge)).Children(func() {
		row := ui.Box().Key("row").Style(s.Width(s.Fill), s.MinWidth(0), s.Radius(9), kit.Hovered(s.Background(p.Hover)))
		kit.ApplyHoverColorTransition(row)
		row.Children(func() {
			open := ui.ButtonBase().Key("open").Label(title).Description(workSpoken(tx, p, w)).
				Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(size.padV, pageInset), s.Gap(markGap), s.Align(s.Start), s.Radius(9))
			row.Style(kit.Holds(kit.Down(open), s.Background(p.Pressed)))
			// The last button stands right below the close button of the profile.
			end := (kit.WorkspaceControlSize(30) - size.button) / 2
			acts := ui.Row().Key("acts").Style(s.Position(s.Absolute), s.Top(size.padV+(size.line1-size.button)/2), s.Right(end), s.Gap(2), s.Align(s.Center))
			idle := live.Just(false)
			if !touch {
				over := kit.Over(row)
				idle = func() bool { return !over() && !acts.FocusWithin() }
				acts.Style(s.When(idle, s.Opacity(0)))
			}
			open.Children(func() {
				ui.Box().Key("lead").Style(s.Height(size.line1), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() { renderWorkMark(p, tx, w) })
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(size.between)).Children(func() {
					ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Height(size.line1), s.Gap(8), s.Align(s.Center)).Children(func() {
						ui.Text(title).Style(s.FontSize(size.title), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
						ui.Row().Key("end").Style(s.NoShrink(true), s.MinWidth(room), s.Justify(s.End)).Children(func() {
							if touch || w.Running {
								return
							}
							ui.Show(idle, func() {
								ui.Text(at).Style(s.FontSize(size.note), s.FontFeatures("tnum"), s.TextColor(p.Tertiary), s.SingleLine(true))
							})
						})
					})
					ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Height(size.line2), s.Align(s.Center)).Children(func() {
						live.From(func() []workNote {
							notes := workNotes(tx, p, w)
							if touch && !w.Running && at() != "" { // the menu has its place
								notes = append(notes, workNote{at(), p.Tertiary})
							}
							return notes
						}, func(notes []workNote) { renderWorkNotes(p, notes, size.note) })
					})
				})
			})
			press(open, func() { v.openWork(w) })
			ctl.host.AttachAdaptiveContextMenuLazy(p, open, "bot-work-menu-"+w.ID, title, items)
			acts.Children(func() {
				small := s.Of(s.Width(size.button), s.Height(size.button), s.Radius(7))
				if stop {
					quietButton(p, "stop", tx.BotsWorkStop(), kit.AgentStopIcon).Style(small).OnClick(func() { ctl.stopWork(tx, v.bot(), w) })
				}
				more := quietButton(p, "more", tx.BotsMoreActions(title), kit.RDMoreIcon).Style(small)
				ctl.host.AttachAdaptiveMenuButtonLazy(p, more, "bot-work-more-"+w.ID, title, items)
			})
		})
	})
}

// renderWorkEmpty stands in place of the list: under the planet with a note, or
// in words alone for a search that finds nothing.
func renderWorkEmpty(p kit.Palette, title, note string) {
	ui.Column().Key("bot-work-empty").Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(4), s.Padding(24, 12, 8, 12)).Children(func() {
		if note != "" {
			kit.RenderEmptyMark(p).Style(s.Margin(0, 0, 6, 0))
		}
		ui.Text(title).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(p.Muted), s.TextAlign(s.Center))
		if note != "" {
			ui.Text(note).Style(s.FontSize(kit.FontLabel), s.LineHeight(1.4), s.TextColor(p.Tertiary), s.TextAlign(s.Center))
		}
	})
}
