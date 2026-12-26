package issues

import (
	"slices"
	"strings"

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
	phoneFieldH = float32(42)
	phoneTabsH  = float32(38)
	phoneBandH  = float32(28)
	phoneCardH  = float32(62)
	phoneGap    = float32(6)

	menuPhoneFilter = "phone:filter"
)

// RenderPhoneTab draws the Tasks tab: the field to search in, the switch
// between the open and the closed ones, and the tasks in their groups.
func (ctl *Controller) RenderPhoneTab(c *ui.Context, a PhoneArgs) {
	d, st := ctl.pen(c, a.Theme, a.Palette, a.Tx), &ctl.list
	find := strings.TrimSpace(st.find)
	s := ctl.shown(d.tx, st.tab, find)
	scroll := ui.Scroll(c.Key("tasks-scroll")).Absolute().Fill().TrackScroll(a.Scroll).ScrollbarAxes(false, true).Label(d.tx.IssuesTitle())
	if a.Refresh != nil {
		a.Refresh(scroll)
	}
	scroll.Children(func() {
		content := ui.Column(c.Key("tasks-content")).FillWidth().MinWidth(0).Padding(4, a.Right, a.Bottom, a.Left).Gap(8)
		if len(s.groups) == 0 {
			content.MinHeight(kit.ScrollViewH(c, scroll))
		}
		content.Children(func() {
			field := ui.Box(c.Key("field")).FillWidth().Shrink(0).Children(func() { d.phoneField(c, a) })
			if find != "" {
				// What is searched for stays in sight above what was found.
				if field.Sticky().Top(0); a.Scroll.Y > 0 {
					field.Background(a.Back)
				}
			} else {
				d.phoneTabs(c, a)
			}
			switch {
			case d.nothingYet():
				d.empty(c)
			case len(s.groups) == 0:
				d.nothingHere(c, find, s.asking)
			default:
				d.phoneList(c, a, s, kit.ScrollViewH(c, scroll))
			}
		})
	})
	d.undoNotice(c, a.Bottom-12)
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

func (d *pen) phoneGlass(c *ui.Context, el ui.Element, a PhoneArgs, radius float32) bool {
	return kit.ApplyMobileControlGlass(c, el, d.p, kit.MobileControlGlassOpts{Radius: radius, IsDesktop: a.Desktop, GlassMaterial: d.ctl.host.Material() == 0})
}

// phoneField is the field to search in, with the filters at its end.
func (d *pen) phoneField(c *ui.Context, a PhoneArgs) {
	p, ctl, st := d.p, d.ctl, &d.ctl.list
	focused := st.field.Focused(c)
	box := ui.Row(c.Key("find-box")).FillWidth().MinHeight(phoneFieldH).Padding(0, 5, 0, 14).Gap(7).AlignItems(ui.Center)
	if box.Radius(phoneFieldH / 2); !d.phoneGlass(c, box, a, phoneFieldH/2) {
		d.phoneCard(box, phoneFieldH/2)
	}
	if focused {
		box.Border(1, p.Accent.Alpha(.62))
	}
	box.Children(func() {
		tone := d.side.Meta
		if focused {
			tone = p.Text
		}
		kit.AgentSearchIcon.StandardView(c, tone).Shrink(0)
		in := ui.TextInputBase(c.Key("find"), &st.find).Bind(&st.field).Grow(1).FillHeight().MinWidth(0).FontSize(kit.FontHeading).FontWeight(kit.WeightMedium).
			TextColor(p.Text).PlaceholderColor(d.side.Meta).Placeholder(d.tx.IssuesSearch()).Label(d.tx.IssuesSearch())
		in.OnTextKey(func(k ui.TextKey) bool {
			if k.Key == ui.KeyEscape && st.find != "" {
				st.find = ""
				return true
			}
			return false
		})
		if st.find != "" {
			d.iconButton(c, "end", crossIcon, 28, 10, d.tx.IssuesEndSearch(), d.side.Meta).KeepFocus().OnClick(func() { st.find = "" })
		}
		ui.Box(c.Key("line")).Size(.5, 18).Background(p.Border.Alpha(.65)).Shrink(0)
		if d.touch {
			d.iconButton(c, "palette", kit.AgentBoltOutlineIcon, 36, 0, d.tx.PaletteTitle(), d.side.Meta).OnClick(ctl.host.OpenPalette)
		}
		tone = d.side.Meta
		if len(ctl.prefs().Filters) > 0 {
			tone = p.Accent
		}
		filter := d.iconButton(c, "filter", kit.AgentListFilterIcon, 36, 0, d.tx.IssuesFilter(), tone).AccessSelected(len(ctl.prefs().Filters) > 0)
		filter.OnClick(func() { ctl.openMenu(menuPhoneFilter) })
		d.phoneFilters(c, filter)
	})
}

// phoneTabs switches between the open tasks, all of them, and those that are
// over.
func (d *pen) phoneTabs(c *ui.Context, a PhoneArgs) {
	p, st := d.p, &d.ctl.list
	tabs := d.tabWords()
	track := ui.Row(c.Key("tabs")).FillWidth().Height(phoneTabsH).Padding(3).Gap(2).Radius(phoneTabsH / 2).AlignItems(ui.Center).Shrink(0).
		Role(ui.RoleTabList)
	mark, edge, shade := ui.RGBA(255, 255, 255, .86), ui.RGBA(255, 255, 255, .92), ui.RGBA(0, 0, 0, .08)
	if d.th.Dark {
		mark, edge, shade = ui.RGBA(255, 255, 255, .16), ui.RGBA(255, 255, 255, .24), ui.RGBA(0, 0, 0, .28)
	}
	if !d.phoneGlass(c, track, a, phoneTabsH/2) {
		track.Background(p.Text.Alpha(.06)).Border(.5, p.Text.Alpha(.05))
	}
	w := track.LayoutBounds().W
	if w <= 40 {
		w = a.W - a.Left - a.Right
	}
	segW := (w - 6 - 2*float32(len(tabs)-1)) / float32(len(tabs))
	at := 3 + float32(st.tab)*(segW+2)
	if d.still || c.Instant() {
		at = track.Jump("at", at)
	} else {
		glide := kit.MotionSelectionGlideAnim(kit.MotionMode(d.ctl.host.Motion()))
		glide.Spring.Precision = .2
		at = track.AnimateTo("at", at, glide)
	}
	track.Children(func() {
		ui.Box(c.Key("mark")).Absolute().Top(3).Bottom(3).Left(at).Width(segW).Radius(16).Background(mark).Border(.5, edge).Shadow(0, 1, 5, 0, shade).
			PassThrough().IgnoreInput(true).AccessHidden(true)
		for i, one := range tabs {
			on := st.tab == tab(i)
			b := ui.ButtonBase(c.Key(i)).Grow(1).Basis(0).MinWidth(0).FillHeight().Radius(16).Gap(5).Center().ZIndex(1).
				Role(ui.RoleTab).AccessSelected(on).Label(one.label).FocusRing(false)
			col, weight := d.side.Section, kit.WeightMedium
			switch {
			case on && d.th.Dark:
				col, weight = p.Text, kit.WeightStrong
			case on:
				col, weight = p.Accent, kit.WeightStrong
			case b.Pressed() || kit.TouchHover(c, b):
				col = p.Text
			}
			b.Children(func() {
				d.line(c, one.label, kit.FontBody, weight, col).MinWidth(0)
				if one.count > 0 {
					d.line(c, itoa(int64(one.count)), kit.FontBody, weight, col).FontFeatures("tnum").Shrink(0)
				}
			})
			b.OnClick(func() {
				kit.PlayTouchHapticSelection(c)
				d.ctl.showTab(tab(i))
			})
		}
	})
}

// phoneList draws the groups. Only the cards in and around the view are built.
func (d *pen) phoneList(c *ui.Context, a PhoneArgs, s shown, viewH float32) {
	ctl, st := d.ctl, &d.ctl.list
	var lines []listLine
	st.ids = st.ids[:0]
	for _, g := range s.groups {
		if g.id != groupByNothing {
			lines = append(lines, listLine{g: g})
		}
		for _, t := range g.tasks {
			st.ids = append(st.ids, t.ID)
			lines = append(lines, listLine{g: g, t: t})
		}
		if g.more > 0 {
			lines = append(lines, listLine{g: g, more: true})
		}
	}
	listY := 4 + phoneFieldH + 8
	if s.found == nil {
		listY += phoneTabsH + 8
	}
	kit.RenderVirtualChunks(c, kit.VirtualChunkOpts{
		CacheKey: "phone-tasks", KeySig: itoa(int64(st.tab)), Total: len(lines), ChunkSize: 8,
		Scroll: a.Scroll, ListY: listY, ViewH: viewH, Gap: phoneGap, FillWidth: true,
		EstRowH: func(i int) float32 {
			if lines[i].t == nil {
				return phoneBandH
			}
			return phoneCardH
		},
		RenderRow: func(i int) {
			switch l := lines[i]; {
			case l.t != nil:
				d.phoneTask(c, l.t, s.found, st.find)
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
func (d *pen) phoneTask(c *ui.Context, t *task, found map[string]string, find string) {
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
			d.marked(c, "title", t.Title, find, kit.FontHeading, kit.WeightMedium, tone).Grow(1).MinWidth(0)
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
			if line := d.quietLine(t, found); line != "" {
				d.line(c, "·", kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Shrink(0)
				d.marked(c, "line", line, find, kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Grow(1).Shrink(100).MinWidth(0)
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
		n := ctl.shown(d.tx, ctl.list.tab, strings.TrimSpace(ctl.list.find)).count()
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
