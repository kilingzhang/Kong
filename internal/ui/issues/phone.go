package issues

import (
	"slices"

	"github.com/egoist/mygo/plugins/sfsymbols"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// The phone has the list as a tab of its home, a card each task, and a task as
// a screen of its own under the phone's bar with the back arrow.

// PhoneArgs describe the Tasks tab of the phone, below its top bar.
type PhoneArgs struct {
	Args
	// Left and Right are the room beside the cards, and Bottom what the dock
	// covers.
	Left, Right, Bottom func() float32
	Scroll              *ui.ScrollState
	// Refresh hangs the pull that refreshes on the list.
	Refresh func(scroll ui.Element)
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
func (ctl *Controller) RenderPhoneTab(a PhoneArgs) {
	d, st := ctl.pen(a.Args), &ctl.list
	at := live.Via(func() int { return int(st.tab) }, func(i int) { ctl.showTab(tab(i)) })
	shows := live.Memo(func() []shown {
		return []shown{ctl.shown(d.tx, tabOpen, ""), ctl.shown(d.tx, tabAll, ""), ctl.shown(d.tx, tabClosed, "")}
	})
	live.Sync(func() {
		st.ids = nil
		for _, g := range shows()[st.tab].groups {
			for _, t := range g.tasks {
				st.ids = append(st.ids, t.ID)
			}
		}
	})
	scroll := ui.ScrollView()
	scroll.Style(s.Position(s.Absolute), wide, s.Height(s.Fill)).TrackScroll(a.Scroll).ScrollbarAxes(false, true).Label(d.tx.IssuesTitle())
	if a.Refresh != nil {
		a.Refresh(scroll)
	}
	viewH := func() float32 { return scroll.Size().Get().Height }
	scroll.Children(func() {
		ui.Column().Style(wide, s.MinWidth(0), s.MinHeight(viewH), s.PaddingTop(kit.PhonePageTabsY), s.PaddingBottom(a.Bottom), s.Gap(kit.PhonePageGap)).Children(func() {
			var words []kit.PhonePageTab
			for _, one := range d.tabWords() {
				words = append(words, kit.PhonePageTab{Label: one.label, Count: one.count})
			}
			st.pager.Tabs(kit.PhonePageTabs{
				Key: "tabs", Pal: d.p, Page: at, Tabs: words, Scroll: a.Scroll, Left: a.Left, Right: a.Right,
			})
			st.pager.Pages(kit.PhonePages{
				Page: at, Count: len(words), Scroll: a.Scroll, MinH: func() float32 { return viewH() - kit.PhonePagesY - a.Bottom() },
			}, func(i int, page ui.Element) {
				page.Style(s.PaddingLeft(a.Left), s.PaddingRight(a.Right))
				type fill struct{ some, none bool }
				live.From(func() fill { return fill{!d.nothingYet(), len(shows()[i].groups) == 0} }, func(has fill) {
					switch {
					case !has.some:
						d.empty()
					case has.none:
						d.nothing(func() string { return d.noneWord(tab(i)) })
					default:
						d.phoneList(tab(i), a.Scroll, viewH, func() []*group { return shows()[i].groups })
					}
				})
			})
		})
	})
	d.undoNotice(func() float32 { return a.Bottom() - 12 })
}

// PhoneFilter is the button in the top bar of the Tasks tab with the filters.
func (ctl *Controller) PhoneFilter(a Args) kit.PhoneTopBarUtilityItem {
	d := ctl.pen(a)
	return kit.PhoneTopBarUtilityItem{
		Key: "tasks-filter", Label: d.tx.IssuesFilter, Icon: kit.AgentListFilterIcon, Active: live.Of(func() bool { return len(ctl.prefs().Filters) > 0 }),
		OnClick: func() { ctl.openMenu(menuPhoneFilter) },
		Attach:  d.phoneFilters,
	}
}

// NewTask opens the sheet where a task is written down.
func (ctl *Controller) NewTask() { ctl.newTask(agentproto.IssueOpen{}) }

// phoneCard gives something on the page the look of the phone's cards.
func (d *pen) phoneCard(el ui.Element, radius float32) ui.Element {
	bg, border := kit.PhoneCardSurface(d.th.Dark, d.p)
	el.Style(s.Radius(radius), s.Background(bg), s.BorderWidth(.5), s.BorderColor(border))
	kit.ApplyPhoneCardElevation(el, d.th.Dark)
	return el
}

// phoneList draws the groups of a tab. A card is made once the list was scrolled
// near it; until then there is room for it.
func (d *pen) phoneList(at tab, scroll *ui.ScrollState, viewH func() float32, groups func() []*group) {
	st := &d.ctl.list
	all, near := live.Memo(func() []listLine { return lines(groups(), nil) }), &st.near[at]
	ui.Watch(func() int { return int((scroll.Y() + 2*viewH()) / (phoneBandH + phoneGap)) }, func(n, _ int) {
		if st.tab == at && n > near.Peek() {
			near.Set(n)
		}
	})
	made := func() int { return min(len(all()), max(24, near.Get())) }
	ui.Column().Style(wide, s.Gap(phoneGap)).Children(func() {
		live.Each(func() []listLine { return all()[:made()] }, func(l listLine) string { return l.key }, func(_ string, now func() listLine) {
			switch l := live.Read(now); {
			case l.task != "":
				d.phoneTask(l.task)
			case l.more > 0:
				word := d.tx.IssuesShowMore(min(closedStep, l.more))
				ui.ButtonBase().Style(wide, s.Height(38), centre, stays).Label(word).Children(func() {
					d.line(word, kit.FontBody, kit.WeightMedium, d.tones.Secondary)
				}).OnClick(func() {
					if i := slices.IndexFunc(groups(), func(g *group) bool { return g.id == l.band.id }); i >= 0 {
						d.ctl.showMore(groups()[i])
					}
				})
			default:
				ui.Row().Style(wide, s.MinHeight(phoneBandH), s.Padding(0, 2), s.Gap(7), middle, stays).Children(func() {
					d.groupMark(l.band)
					d.line(l.band.label, kit.FontBody, kit.WeightMedium, d.tones.Secondary)
					d.line(itoa(int64(l.band.count)), kit.FontBody, kit.WeightRegular, d.tones.Tertiary).Style(digits)
				})
			}
		})
		rest := func() int { return len(all()) - made() }
		ui.Show(func() bool { return rest() > 0 }, func() {
			ui.Box().Style(wide, stays, s.Height(func() float32 { return float32(rest())*(phoneCardH+phoneGap) - phoneGap }))
		})
	})
}

// phoneTask is a task as a card of two lines: its mark, its title, and the
// time; then its name, where it stands, and its agents.
func (d *pen) phoneTask(id string) {
	ctl := d.ctl
	live.From(func() rowLook {
		t := ctl.known(d.tx, id)
		r := d.rowLook(t, nil)
		if r.agents = nil; t != nil && !r.over {
			r.agents = t.agents
		}
		return r
	}, func(t rowLook) {
		card := ui.ButtonBase().Key("task").Style(column, wide, s.MinHeight(phoneCardH), s.Padding(8, 12), s.Gap(4), s.Justify(s.Center), s.Align(s.Stretch), stays).
			FocusRing(false).Label(t.name + " " + t.title)
		d.phoneCard(card, kit.PhoneCardRadius).Style(s.Pressed(s.Background(d.p.Pressed)), s.When(live.Of(func() bool { return d.rowMenuOpen(id) }), s.Background(d.p.Pressed)))
		kit.ApplyTouchPressScale(card, .985, d.still)
		card.Children(func() {
			ui.Row().Style(wide, s.Gap(9), middle).Children(func() {
				d.ring(t.ring, 16)
				tone := d.p.Text
				if t.over {
					tone = d.tones.Secondary
				}
				d.line(t.title, kit.FontHeading, kit.WeightMedium, tone).Style(s.Grow(1), gives)
				if t.gone {
					d.daysLeft(id, kit.FontBody)
					d.restore(id)
					return
				}
				d.when(t, kit.FontBody).Style(stays)
				forwardIcon.DrawView(9, d.tones.Tertiary, sfsymbols.Bold, true).Style(stays)
			})
			ui.Row().Style(wide, s.PaddingLeft(25), s.Gap(6), middle).Children(func() {
				d.line(t.name, kit.FontLabel, kit.WeightRegular, d.side.Meta).Style(digits, gives)
				if t.quiet != "" {
					d.line("·", kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Style(stays)
					d.line(t.quiet, kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Style(s.Grow(1), s.Shrink(100), s.MinWidth(0))
				} else {
					ui.Spacer()
				}
				if !t.over {
					d.agents(t.agents)
				}
			})
		})
		card.OnClick(func() { ctl.openTask(id) })
		d.rowMenus(card, id)
	})
}

// phoneFilters hangs the sheet with the filters on their button: a line each
// property with what is set, and its values once it is pressed.
func (d *pen) phoneFilters(anchor ui.Element) {
	p, ctl := d.p, d.ctl
	kit.PhonePopoverOrSheet(anchor, kit.PhonePopoverSheetOpts{
		Key: menuPhoneFilter, Open: ctl.opens(menuPhoneFilter), Title: d.tx.IssuesFilter(), SheetBg: d.surf.PopoverBg, BorderCol: d.surf.PopoverBorder,
	}, func(ui.Element, bool) {
		st := ctl.menu(menuPhoneFilter)
		back := func() { st.sub = -1 }
		kit.SwipeLevels[string]{
			At: func() string {
				if st.sub >= 0 && st.sub < len(filterProps) {
					return filterProps[st.sub]
				}
				return ""
			},
			From: func(prop string) (string, bool) { return "", prop != "" },
			Back: back, Inset: kit.PhoneSheetPadX, Gap: 8, Foot: live.Just(float32(0)),
			Draw: func(prop string) {
				ui.Row().Style(wide, s.MinHeight(34), s.PaddingLeft(4), s.Gap(4), middle, stays).Children(func() {
					if prop == "" {
						d.line(d.tx.IssuesFilter(), kit.FontTitle, kit.WeightStrong, p.Text).Style(s.Grow(1))
						d.clearWord(func() bool { return len(ctl.prefs().Filters) > 0 }, ctl.clearFilters)
						return
					}
					ui.ButtonBase().Key("back").Style(s.Grow(1), s.MinWidth(0), s.Height(34), s.Gap(8), s.Justify(s.Start), middle).KeepFocus().Label(d.tx.NavBack()).Children(func() {
						backIcon.DrawView(13, d.tones.Secondary, sfsymbols.Bold, true).Style(stays)
						d.line(propLabelText(d.tx, prop), kit.FontTitle, kit.WeightStrong, p.Text).Style(s.MinWidth(0))
					}).OnClick(back)
					d.clearWord(func() bool { return len(ctl.prefs().Filters[prop]) > 0 }, func() { ctl.dropFilter(prop) })
				})
				ui.ScrollView().Style(wide, s.Shrink(1), s.MinHeight(0), s.Radius(14), s.Background(p.Text.Alpha(.04))).Children(func() {
					if prop == "" {
						d.phoneProps(st)
					} else {
						d.phoneValues(prop)
					}
				})
			},
		}.Show()
		words := live.Of(func() string { return d.tx.IssuesShowTasks(ctl.shown(d.tx, ctl.list.tab, "").count()) })
		ui.ButtonBase().Key("show").Style(wide, s.Height(46), s.MarginTop(4), s.Radius(14), centre, stays, s.Background(p.Accent), s.Pressed(s.Opacity(.85))).Label(words).Children(func() {
			d.line(words, kit.FontHeading, kit.WeightStrong, p.AccentOnSolid).Style(digits)
		}).OnClick(func() { st.open = false })
	})
}

// clearWord is the word that takes filters off, while there are some.
func (d *pen) clearWord(some func() bool, clear func()) {
	none, label := live.Of(func() bool { return !some() }), d.tx.IssuesClear()
	ui.ButtonBase().Key("clear").Style(s.Height(34), s.Padding(0, 4), centre, stays, s.TextColor(d.p.Accent), s.Disabled(s.TextColor(d.tones.Tertiary))).KeepFocus().Label(label).Disabled(none).
		Children(func() { d.line(label, kit.FontHeading, kit.WeightMedium, s.Color{}) }).OnClick(clear)
}

// phoneRow is a line of the filter sheet, set off from the one above it.
func (d *pen) phoneRow(key any, first bool, label string, mark, rest func()) ui.Element {
	if !first {
		ui.Box().Style(s.AlignSelf(s.Stretch), s.Height(.5), s.MarginLeft(44), s.Background(d.p.Text.Alpha(.08)), stays)
	}
	row := ui.ButtonBase().Key(key).Style(wide, s.MinHeight(46), s.Padding(0, 12, 0, 14), s.Gap(12), s.Justify(s.Start), middle, stays, lit(s.Background(d.p.Text.Alpha(.05)))).
		KeepFocus().FocusRing(false).Label(label)
	return row.Children(func() {
		ui.Box().Style(square(18)).Children(func() {
			if mark != nil {
				mark()
			}
		})
		rest()
	})
}

func (d *pen) phoneProps(st *menuState) {
	type said struct {
		words string
		set   bool
	}
	for i, prop := range filterProps {
		label := propLabelText(d.tx, prop)
		d.phoneRow(prop, i == 0, label, func() { d.propMark(prop) }, func() {
			d.line(label, kit.FontHeading, kit.WeightRegular, d.p.Text).Style(s.Grow(1), stays)
			live.From(func() said {
				if len(d.ctl.prefs().Filters[prop]) == 0 {
					return said{d.tx.IssuesAll(), false}
				}
				return said{d.filterWords(d.pickedValues(prop)), true}
			}, func(now said) {
				tone, weight := d.tones.Tertiary, s.Weight(kit.WeightRegular)
				if now.set {
					tone, weight = d.p.Accent, kit.WeightMedium
				}
				d.line(now.words, kit.FontHeading, weight, tone).Style(s.MinWidth(0))
			})
			forwardIcon.DrawView(10, d.tones.Tertiary, sfsymbols.Bold, true).Style(stays)
		}).OnClick(func() { st.sub = i })
	}
}

func (d *pen) phoneValues(prop string) {
	type line struct {
		filterValue
		first bool
	}
	all := live.Memo(func() []line {
		var out []line
		for i, v := range d.filterValues(prop) {
			out = append(out, line{v, i == 0})
		}
		return out
	})
	ui.Show(func() bool { return len(all()) == 0 }, func() {
		ui.Row().Style(wide, s.Height(46), s.Padding(0, 14), middle).Children(func() {
			d.line(d.tx.IssuesNothingFound(), kit.FontHeading, kit.WeightRegular, d.tones.Tertiary)
		})
	})
	live.Each(all, func(v line) string { return v.value }, func(value string, now func() line) {
		on := live.Of(func() bool { return slices.Contains(d.ctl.prefs().Filters[prop], value) })
		v := live.Read(now)
		d.phoneRow("value", v.first, v.label, v.mark, func() {
			d.line(v.label, kit.FontHeading, kit.WeightRegular, d.p.Text).Style(s.Grow(1), s.MinWidth(0))
			d.line(itoa(int64(v.count)), kit.FontHeading, kit.WeightRegular, d.tones.Tertiary).Style(digits, stays)
			ui.DynamicOn(on, d.checkbox)
		}).AccessSelected(on).OnClick(func() { d.ctl.setFilter(prop, value, !on()) })
	})
}

// RenderPhoneBar draws the name of the task that is open, and what can be done
// with it, in the bar of its screen.
func (ctl *Controller) RenderPhoneBar(a Args) {
	d := ctl.pen(a)
	live.From(func() string {
		if e, ok := ctl.issues().Get(ctl.phoneTaskID()); ok {
			return ctl.name(e)
		}
		return ""
	}, func(name string) {
		if name == "" {
			return
		}
		d.line(name, kit.FontTitle, kit.WeightStrong, d.p.Text).Style(digits, s.Grow(1), s.MinWidth(0), s.Padding(0, 6))
		more := ui.ButtonBase().Key("task-more").Style(square(kit.MinTouchTarget), s.Radius(kit.MinTouchTarget/2), lit(s.Background(d.p.Hover))).Label(d.tx.IssuesMore())
		more.Children(func() { moreIcon.StandardView(d.p.Text.Alpha(.9)) })
		d.opener(more, picker{key: "page:more", title: name, width: 224, end: true, items: func(string) []item {
			return d.pageMenu(ctl.find(d.tx, ctl.phoneTaskID()))
		}})
	})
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
func (d *pen) phonePage(a PageArgs) {
	ui.DynamicOn(live.Of(d.ctl.phoneTaskID), func(id string) {
		v := d.view(TaskArgs{Args: a.Args, IssueID: id, Place: "page", Back: a.Back})
		v.narrow, v.compact = true, true
		ui.Show(v.there, func() {
			v.body(inMiddle(a.W, 10), 8)
			d.undoNotice(v.dockHeight)
		})
	})
}
