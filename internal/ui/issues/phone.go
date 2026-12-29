package issues

import (
	"slices"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// The phone has the list as a tab of its home, a card each task, and a task as
// a screen of its own under the phone's bar with the back arrow.

// PhoneArgs describe the Tasks tab of the phone, below its top bar.
type PhoneArgs struct {
	Args
	// Left and Right are the room beside the cards, and Bottom what the dock
	// covers.
	Left, Right, Bottom float32
	Scroll              *ui.ScrollState
	// Refresh hangs the pull that refreshes on the list.
	Refresh func(scroll ui.Element)
	// Desktop says that the narrow window of a computer shows it.
	Desktop bool
	// Back is the colour under the tab.
	Back ui.Color
}

const (
	phoneBandH = float32(28)
	phoneCardH = float32(62)
	phoneGap   = float32(6)

	menuPhoneFilter = "phone:filter"
)

// RenderPhoneTab draws the Tasks tab: the tabs between the open and the closed
// ones, and the tasks in their groups. The dock's search finds a task by its
// words, and its filters are in the top bar (PhoneFilter).
func (ctl *Controller) RenderPhoneTab(c *ui.Context, a PhoneArgs) {
	st := &ctl.list
	ctl.showTab(tab(st.pager.Turn(int(st.tab), a.Scroll)))
	d := ctl.pen(c, a.Theme, a.Palette, a.Tx)
	scroll := ui.Scroll(c.Key("tasks-scroll")).Absolute().Fill().TrackScroll(a.Scroll).ScrollbarAxes(false, true).Label(d.tx.IssuesTitle())
	if a.Refresh != nil {
		a.Refresh(scroll)
	}
	viewH := kit.ScrollViewH(c, scroll)
	scroll.Children(func() {
		ui.Column(c.Key("tasks-content")).FillWidth().MinWidth(0).MinHeight(viewH).Padding(kit.PhonePageTabsY, 0, a.Bottom, 0).Gap(kit.PhonePageGap).Children(func() {
			var words []kit.PhonePageTab
			for _, one := range d.tabWords() {
				words = append(words, kit.PhonePageTab{Label: one.label, Count: one.count})
			}
			st.pager.Tabs(c, kit.PhonePageTabs{
				Key: "tabs", Theme: d.th, Pal: d.p, Page: int(st.tab), Tabs: words, Scroll: a.Scroll, Left: a.Left, Right: a.Right,
				Desktop: a.Desktop, Glass: ctl.host.Material() == 0, Still: d.still,
				ToTop: func() { a.Scroll.ScrollTo(0, 0, kit.ScrollGlideAnim(ctl.host.Motion())) },
			})
			st.pager.Pages(c, kit.PhonePages{
				Page: int(st.tab), Count: len(words), Scroll: a.Scroll, MinH: viewH - kit.PhonePagesY - a.Bottom, Still: d.still,
			}, func(i int, page ui.Element, at *ui.ScrollState) {
				page.Padding(0, a.Right, 0, a.Left)
				s := ctl.shown(d.tx, tab(i), "")
				switch {
				case d.nothingYet():
					d.empty(c)
				case len(s.groups) == 0:
					d.nothingHere(c, "", false)
				default:
					d.phoneList(c, at, tab(i), s, viewH)
				}
			})
		})
	})
	d.undoNotice(c, a.Bottom-12)
}

// PhoneFilter is the button in the top bar of the Tasks tab with the filters.
func (ctl *Controller) PhoneFilter(c *ui.Context, a Args) kit.PhoneTopBarUtilityItem {
	d := ctl.pen(c, a.Theme, a.Palette, a.Tx)
	return kit.PhoneTopBarUtilityItem{
		Key: "tasks-filter", Label: d.tx.IssuesFilter(), Icon: kit.AgentListFilterIcon, Active: len(ctl.prefs().Filters) > 0,
		OnClick: func() { ctl.openMenu(menuPhoneFilter) },
		Attach:  func(btn ui.Element) { d.phoneFilters(c, btn) },
	}
}

// NewTask opens the sheet where a task is written down.
func (ctl *Controller) NewTask() { ctl.newTask(agentproto.IssueOpen{}) }

// phoneCard gives something on the page the look of the phone's cards.
func (d *pen) phoneCard(el ui.Element, radius float32) ui.Element {
	bg, border := kit.PhoneCardSurface(d.th.Dark, d.p)
	el.Radius(radius).Background(bg).Border(.5, border)
	kit.ApplyPhoneCardElevation(el, d.th.Dark)
	return el
}

// phoneList draws the groups. Only the cards in and around the view are built.
func (d *pen) phoneList(c *ui.Context, scroll *ui.ScrollState, at tab, s shown, viewH float32) {
	ctl, st := d.ctl, &d.ctl.list
	var lines []listLine
	if at == st.tab {
		st.ids = st.ids[:0]
	}
	for _, g := range s.groups {
		if g.id != groupByNothing {
			lines = append(lines, listLine{g: g})
		}
		for _, t := range g.tasks {
			if at == st.tab {
				st.ids = append(st.ids, t.ID)
			}
			lines = append(lines, listLine{g: g, t: t})
		}
		if g.more > 0 {
			lines = append(lines, listLine{g: g, more: true})
		}
	}
	kit.RenderVirtualChunks(c, kit.VirtualChunkOpts{
		CacheKey: "phone-tasks-" + itoa(int64(at)), Total: len(lines), ChunkSize: 8,
		Scroll: scroll, ListY: kit.PhonePagesY, ViewH: viewH, Gap: phoneGap, FillWidth: true,
		EstRowH: func(i int) float32 {
			if lines[i].t == nil {
				return phoneBandH
			}
			return phoneCardH
		},
		RenderRow: func(i int) {
			switch l := lines[i]; {
			case l.t != nil:
				d.phoneTask(c, l.t)
			case l.more:
				b := ui.ButtonBase(c.Key(l.key())).FillWidth().Height(38).Center().Shrink(0).Label(d.tx.IssuesShowMore(min(closedStep, l.g.more)))
				b.Children(func() {
					d.line(c, d.tx.IssuesShowMore(min(closedStep, l.g.more)), kit.FontBody, kit.WeightMedium, d.tones.Secondary)
				}).OnClick(func() { ctl.showMore(l.g) })
			default:
				ui.Row(c.Key(l.key())).FillWidth().MinHeight(phoneBandH).Padding(0, 2).Gap(7).AlignItems(ui.Center).Shrink(0).Children(func() {
					d.groupMark(c, l.g)
					d.line(c, l.g.label, kit.FontBody, kit.WeightMedium, d.tones.Secondary)
					d.line(c, itoa(int64(l.g.count())), kit.FontBody, kit.WeightRegular, d.tones.Tertiary).FontFeatures("tnum")
				})
			}
		},
	})
}

// phoneTask is a task as a card of two lines: its mark, its title, and the
// time; then its name, where it stands, and its agents.
func (d *pen) phoneTask(c *ui.Context, t *task) {
	p, ctl := d.p, d.ctl
	name := ctl.name(t.IssueEntry)
	card := ui.ButtonBase(c.Key("task:"+t.ID)).Column().FillWidth().MinHeight(phoneCardH).Padding(8, 12).Gap(4).Justify(ui.Center).AlignItems(ui.Stretch).Shrink(0).
		FocusRing(false).Label(name + " " + t.Title)
	d.phoneCard(card, kit.PhoneCardRadius)
	if card.Pressed() || d.rowMenuOpen(t.ID) {
		card.Background(p.Pressed)
	}
	kit.ApplyTouchPressScale(c, card, .985, d.still)
	card.Children(func() {
		ui.Row(c.Key("top")).FillWidth().Gap(9).AlignItems(ui.Center).Children(func() {
			d.ring(c, "ring", t, 16)
			tone := p.Text
			if t.over() {
				tone = d.tones.Secondary
			}
			d.line(c, t.Title, kit.FontHeading, kit.WeightMedium, tone).Grow(1).MinWidth(0)
			if t.act == actGone {
				d.line(c, d.tx.IssuesDaysLeft(daysLeft(t, d.now)), kit.FontBody, kit.WeightRegular, d.side.Meta).FontFeatures("tnum").Shrink(0)
				d.small(c, "restore", d.tx.IssuesRestore(), true).OnClick(func() { ctl.restore(d.tx, []string{t.ID}) })
				return
			}
			text, col, weight := kit.FormatRelativeAge(d.tx, d.now, t.movedMs), d.side.Meta, kit.WeightRegular
			switch {
			case t.over():
				text = kit.ChatListTime(d.tx, endedMs(t), d.now)
			case t.act == agentproto.IssueWorking:
				col, weight = d.st.Running, kit.WeightMedium
			}
			d.line(c, text, kit.FontBody, weight, col).FontFeatures("tnum").Shrink(0)
			forwardIcon.DrawView(c, 9, d.tones.Tertiary, sfsymbols.Bold, true).Shrink(0)
		})
		ui.Row(c.Key("sub")).FillWidth().Padding(0, 0, 0, 25).Gap(6).AlignItems(ui.Center).Children(func() {
			d.line(c, name, kit.FontLabel, kit.WeightRegular, d.side.Meta).FontFeatures("tnum").MinWidth(0)
			if line := d.quietLine(t, nil); line != "" {
				d.line(c, "·", kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Shrink(0)
				d.line(c, line, kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Grow(1).Shrink(100).MinWidth(0)
			} else {
				ui.Spacer(c)
			}
			if !t.over() {
				d.agents(c, "agents", t.agents, 0)
			}
		})
	})
	card.OnClick(func() { ctl.openTask(t.ID) })
	d.rowMenus(c, card, t)
}

// phoneFilters is the sheet with the filters: a line each property with what is
// set, and its values once it is pressed.
func (d *pen) phoneFilters(c *ui.Context, anchor ui.Element) {
	p, ctl := d.p, d.ctl
	st := ctl.menu(menuPhoneFilter)
	if !st.open && !kit.PhoneSheetShown(c, menuPhoneFilter) {
		return
	}
	kit.PhonePopoverOrSheet(c, anchor, kit.PhonePopoverSheetOpts{
		Key: menuPhoneFilter, Open: &st.open, Title: d.tx.IssuesFilter(), SheetBg: d.surf.PopoverBg, BorderCol: d.surf.PopoverBorder,
	}, func(ui.Element, bool) {
		filters := ctl.prefs().Filters
		prop := ""
		if st.sub >= 0 && st.sub < len(filterProps) {
			prop = filterProps[st.sub]
		}
		word := func(key, label string, on bool, fn func()) {
			tone := p.Accent
			if !on {
				tone = d.tones.Tertiary
			}
			ui.ButtonBase(c.Key(key)).Height(34).Padding(0, 4).Center().Shrink(0).KeepFocus().Label(label).Disabled(!on).
				Children(func() { d.line(c, label, kit.FontHeading, kit.WeightMedium, tone) }).OnClick(fn)
		}
		back := func() { st.sub = -1 }
		part := func(prop string) func() {
			return func() {
				ui.Row(c.Key("head")).FillWidth().MinHeight(34).Padding(0, 0, 0, 4).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
					if prop == "" {
						d.line(c, d.tx.IssuesFilter(), kit.FontTitle, kit.WeightStrong, p.Text).Grow(1)
						word("clear", d.tx.IssuesClear(), len(filters) > 0, ctl.clearFilters)
						return
					}
					ui.ButtonBase(c.Key("back")).Grow(1).MinWidth(0).Height(34).Gap(8).Justify(ui.Start).AlignItems(ui.Center).KeepFocus().Label(d.tx.NavBack()).
						Children(func() {
							backIcon.DrawView(c, 13, d.tones.Secondary, sfsymbols.Bold, true).Shrink(0)
							d.line(c, propLabelText(d.tx, prop), kit.FontTitle, kit.WeightStrong, p.Text).MinWidth(0)
						}).OnClick(back)
					word("clear", d.tx.IssuesClear(), len(filters[prop]) > 0, func() { ctl.dropFilter(prop) })
				})
				ui.Scroll(c.Key("rows")).FillWidth().Shrink(1).MinHeight(0).Radius(14).Background(p.Text.Alpha(.04)).Children(func() {
					ui.Column(c.Key("col")).FillWidth().Children(func() {
						if prop == "" {
							d.phoneProps(c, st)
						} else {
							d.phoneValues(c, prop)
						}
					})
				})
			}
		}
		level := kit.SwipeLevel{Key: "part", Name: prop, Inset: kit.PhoneSheetPadX, Gap: 8}
		if prop != "" {
			level.Back, level.Under = back, part("")
		}
		kit.BackSwipe{Offset: &st.swipe}.Level(c, level, part(prop))
		n := ctl.shown(d.tx, ctl.list.tab, "").count()
		show := ui.ButtonBase(c.Key("show")).FillWidth().Height(46).Margin(4, 0, 0, 0).Radius(14).Center().Shrink(0).Background(p.Accent).Label(d.tx.IssuesShowTasks(n))
		if show.Pressed() {
			show.Opacity(.85)
		}
		show.Children(func() {
			d.line(c, d.tx.IssuesShowTasks(n), kit.FontHeading, kit.WeightStrong, p.AccentOnSolid).FontFeatures("tnum")
		}).OnClick(func() { st.open = false })
	})
}

// phoneRow is a line of the filter sheet, set off from the one above it.
func (d *pen) phoneRow(c *ui.Context, key any, i int, label string, mark func()) ui.Element {
	if i > 0 {
		ui.Box(c.Key("line-"+itoa(int64(i)))).FillWidth().Height(.5).Margin(0, 0, 0, 44).Background(d.p.Text.Alpha(.08)).Shrink(0)
	}
	row := ui.ButtonBase(c.Key(key)).FillWidth().MinHeight(46).Padding(0, 12, 0, 14).Gap(12).Justify(ui.Start).AlignItems(ui.Center).Shrink(0).
		KeepFocus().FocusRing(false).Label(label)
	if row.Pressed() || kit.TouchHover(c, row) {
		row.Background(d.p.Text.Alpha(.05))
	}
	return row.Children(func() {
		ui.Box(c.Key("mark")).Size(18, 18).Center().Shrink(0).Children(func() {
			if mark != nil {
				mark()
			}
		})
	})
}

func (d *pen) phoneProps(c *ui.Context, st *menuState) {
	filters := d.ctl.prefs().Filters
	for i, prop := range filterProps {
		row := d.phoneRow(c, prop, i, propLabelText(d.tx, prop), func() { d.propMark(c, prop) })
		row.Children(func() {
			d.line(c, propLabelText(d.tx, prop), kit.FontHeading, kit.WeightRegular, d.p.Text).Grow(1).Shrink(0)
			said, tone, weight := d.tx.IssuesAll(), d.tones.Tertiary, kit.WeightRegular
			if len(filters[prop]) > 0 {
				said, tone, weight = d.filterWords(d.pickedValues(c, prop)), d.p.Accent, kit.WeightMedium
			}
			d.line(c, said, kit.FontHeading, weight, tone).MinWidth(0)
			forwardIcon.DrawView(c, 10, d.tones.Tertiary, sfsymbols.Bold, true).Shrink(0)
		}).OnClick(func() { st.sub = i })
	}
}

func (d *pen) phoneValues(c *ui.Context, prop string) {
	vals := d.filterValues(c, prop)
	if len(vals) == 0 {
		ui.Box(c.Key("none")).FillWidth().Height(46).Padding(0, 14).AlignItems(ui.Center).Children(func() {
			d.line(c, d.tx.IssuesNothingFound(), kit.FontHeading, kit.WeightRegular, d.tones.Tertiary)
		})
	}
	for i, v := range vals {
		on := slices.Contains(d.ctl.prefs().Filters[prop], v.value)
		d.phoneRow(c, "value:"+v.value, i, v.label, v.mark).AccessSelected(on).Children(func() {
			d.line(c, v.label, kit.FontHeading, kit.WeightRegular, d.p.Text).Grow(1).MinWidth(0)
			d.line(c, itoa(int64(v.count)), kit.FontHeading, kit.WeightRegular, d.tones.Tertiary).FontFeatures("tnum").Shrink(0)
			d.checkbox(c, "box", on)
		}).OnClick(func() { d.ctl.setFilter(prop, v.value, !on) })
	}
}

// RenderPhoneBar draws the name of the task that is open, and what can be done
// with it, in the bar of its screen.
func (ctl *Controller) RenderPhoneBar(c *ui.Context, a Args) {
	d := ctl.pen(c, a.Theme, a.Palette, a.Tx)
	e, ok := ctl.issues().Get(ctl.phoneTaskID())
	if !ok {
		return
	}
	t, name := ctl.task(e), ctl.name(e)
	d.line(c, name, kit.FontTitle, kit.WeightStrong, d.p.Text).FontFeatures("tnum").Grow(1).MinWidth(0).Padding(0, 6)
	more := ui.ButtonBase(c.Key("task-more")).Size(kit.MinTouchTarget, kit.MinTouchTarget).Radius(kit.MinTouchTarget / 2).Center().Shrink(0).
		Label(d.tx.IssuesMore())
	if more.Pressed() || kit.TouchHover(c, more) {
		more.Background(d.p.Hover)
	}
	more.Children(func() { moreIcon.StandardView(c, d.p.Text.Alpha(.9)) }).OnClick(func() { ctl.openMenu("page:more") })
	d.picker(c, more, picker{key: "page:more", title: name, width: 224, end: true, items: func(string) []item { return d.pageMenu(t) }})
}

// phoneTaskID is the task on the phone's screen. One that was just closed there
// still shows while its screen slides away.
func (ctl *Controller) phoneTaskID() string {
	if ctl.open != "" {
		return ctl.open
	}
	return ctl.list.at
}

// phonePage is a task as a screen: one column, with the comment box at the
// bottom.
func (d *pen) phonePage(c *ui.Context, a PageArgs) {
	v, ok := d.view(TaskArgs{Args: a.Args, IssueID: d.ctl.phoneTaskID(), Place: "page", Back: a.Back})
	if !ok {
		return
	}
	v.narrow, v.compact = true, true
	const side = float32(10)
	w := min(pageNarrowCol, a.W-2*side)
	v.body(c, (a.W-w)/2, w, 8)
	d.undoNotice(c, v.dockHeight())
}
