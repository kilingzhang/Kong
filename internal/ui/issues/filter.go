package issues

import (
	"cmp"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

func propLabelText(tx locales.Messages, prop string) string {
	switch prop {
	case propActivity:
		return tx.IssueNow()
	case propStage:
		return tx.IssueStage()
	case propProject:
		return tx.IssueProject()
	case propDevice:
		return tx.IssueDevice()
	case propAgent:
		return tx.IssueAgent()
	case propPriority:
		return tx.IssuePriority()
	case propLabel:
		return tx.IssueLabels()
	}
	return tx.IssueRequest()
}

// propMark is the icon of a property.
func (d *pen) propMark(prop string) {
	tone := d.tones.Secondary
	switch prop {
	case propActivity:
		nowIcon.StandardView(tone)
	case propStage:
		d.stageMark(agentproto.IssueStageBuild, agentproto.DefaultIssueStages, d.p.Text.Alpha(.55))
	case propProject:
		kit.AgentFolderIcon.StandardView(tone)
	case propDevice:
		computerIcon.StandardView(tone)
	case propAgent:
		kit.MobileBotsIcon.StandardView(tone)
	case propPriority:
		d.bars(agentproto.IssuePriorityMedium)
	case propLabel:
		labelIcon.StandardView(tone)
	default:
		kit.WSPullRequestIcon.StandardView(tone)
	}
}

// filterValue is one value the list can be filtered by, with how many tasks
// have it.
type filterValue struct {
	value, label string
	count        int
	mark         func()
}

// filterValues lists the values of a property that the tasks of this tab have,
// counted among those that fit the other filters. A value in use is always
// there, so it can be taken out again.
func (d *pen) filterValues(prop string) []filterValue {
	ctl, tx := d.ctl, d.tx
	filters := ctl.prefs().Filters
	count := map[string]int{}
	projects := map[string]string{}
	labels := map[string]string{}
	for _, t := range ctl.tasks(tx) {
		for _, l := range t.Labels {
			if labels[strings.ToLower(l)] == "" {
				labels[strings.ToLower(l)] = l
			}
		}
		if t.Project != nil {
			projects[projectKey(t.Project)] = t.Project.Name
		}
		if !t.inTab(ctl.list.tab) || !t.fits(filters, prop) {
			continue
		}
		for _, v := range t.values(prop) {
			count[v]++
		}
	}
	var order []string
	switch prop {
	case propActivity:
		order = agentproto.IssueActivities
	case propStage:
		order = ctl.stagesShown(ctl.tasks(tx))
	case propPriority:
		order = agentproto.IssuePriorities
	case propRequest:
		order = []string{agentproto.SeenOpen, agentproto.SeenDraft, agentproto.SeenMerged, agentproto.SeenClosed, ""}
	}
	var out []filterValue
	add := func(v string) {
		if count[v] == 0 && !slices.Contains(filters[prop], v) {
			return
		}
		f := filterValue{value: v, count: count[v]}
		switch prop {
		case propActivity:
			f.label, f.mark = activityLabel(tx, v), func() { d.actMark(v) }
		case propStage:
			f.label, f.mark = stageLabel(tx, v), func() { d.stageMark(v, agentproto.DefaultIssueStages, d.p.Text.Alpha(.55)) }
		case propProject:
			f.label = projects[v]
			if v == "" {
				f.label = tx.IssuesNoProject()
			}
			f.mark = func() { d.monogram(f.label, 14) }
		case propDevice:
			f.label, f.mark = ctl.host.DeviceLabel(v), func() { computerIcon.StandardView(d.tones.Secondary) }
		case propAgent:
			f.label = kit.EngineName(v)
			f.mark = func() { d.engine(v, 13) }
			if v == "" {
				f.label, f.mark = tx.IssuesNoAgent(), nil
			}
		case propPriority:
			f.label, f.mark = priorityLabel(tx, v), func() { d.bars(v) }
		case propLabel:
			if f.label = labels[v]; v == "" {
				f.label = tx.IssueNoLabel()
			}
		case propRequest:
			if f.label = requestStateLabel(tx, v); v == "" {
				f.label = tx.IssuesNoRequest()
			}
		}
		out = append(out, f)
	}
	if order != nil {
		for _, v := range order {
			add(v)
		}
		return out
	}
	for v := range count {
		add(v)
	}
	for _, v := range filters[prop] {
		if count[v] == 0 {
			add(v)
		}
	}
	slices.SortFunc(out, func(a, b filterValue) int {
		// Those without a value come last.
		return cmp.Or(cmp.Compare(kit.BoolToFloat(a.value == ""), kit.BoolToFloat(b.value == "")), cmp.Compare(b.count, a.count), strings.Compare(a.label, b.label))
	})
	return out
}

// setFilter lets a value of a property through, or no longer.
func (ctl *Controller) setFilter(prop, value string, on bool) {
	ctl.choose(func(pr *prefs.TaskPreferences) {
		next := pr.Clone()
		vals := slices.DeleteFunc(next.Filters[prop], func(v string) bool { return v == value })
		if on {
			vals = append(vals, value)
		}
		if next.Filters == nil {
			next.Filters = map[string][]string{}
		}
		if next.Filters[prop] = vals; len(vals) == 0 {
			delete(next.Filters, prop)
		}
		*pr = next
	})
	ctl.list.picked = nil
}

func (ctl *Controller) dropFilter(prop string) {
	ctl.choose(func(pr *prefs.TaskPreferences) {
		next := pr.Clone()
		delete(next.Filters, prop)
		*pr = next
	})
}

func (ctl *Controller) clearFilters() {
	ctl.choose(func(pr *prefs.TaskPreferences) { pr.Filters = nil })
}

// valueItems are the values of a property as boxes.
func (d *pen) valueItems(prop, find string, withProp bool) []item {
	var out []item
	for _, v := range d.filterValues(prop) {
		label := v.label
		if find != "" && !strings.Contains(strings.ToLower(label), strings.ToLower(find)) {
			continue
		}
		if withProp {
			label = propLabelText(d.tx, prop) + " · " + label
		}
		on := slices.Contains(d.ctl.prefs().Filters[prop], v.value)
		out = append(out, item{box: ticked(on), mark: v.mark, label: label, hint: itoa(int64(v.count)), keep: true, do: func() { d.ctl.setFilter(prop, v.value, !on) }})
	}
	return out
}

// filterMenu is what Filter opens: the properties, each with its values beside
// it. Typing finds a value of any of them.
func (d *pen) filterMenu(anchor ui.Element, key string) {
	d.opener(anchor, picker{
		key: key, title: d.tx.IssuesFilter(), width: 216, field: d.tx.IssuesFilterHint(),
		items: func(find string) []item {
			var out []item
			for _, prop := range filterProps {
				if find != "" {
					out = append(out, d.valueItems(prop, find, true)...)
					continue
				}
				out = append(out, item{mark: func() { d.propMark(prop) }, label: propLabelText(d.tx, prop), sub: func() []item {
					if vals := d.valueItems(prop, "", false); len(vals) > 0 {
						return vals
					}
					return []item{{head: d.tx.IssuesNothingFound()}}
				}})
			}
			if len(out) == 0 {
				out = append(out, item{head: d.tx.IssuesNothingFound()})
			}
			return out
		},
	})
}

// pickedValues are the values of a property that a filter lets through.
func (d *pen) pickedValues(prop string) []filterValue {
	want := d.ctl.prefs().Filters[prop]
	return slices.DeleteFunc(d.filterValues(prop), func(v filterValue) bool { return !slices.Contains(want, v.value) })
}

// filterWords names them, or says how many there are.
func (d *pen) filterWords(picked []filterValue) string {
	if len(picked) > 3 {
		return d.tx.IssuesFilterAny(len(picked))
	}
	var names []string
	for _, v := range picked {
		names = append(names, v.label)
	}
	return strings.Join(names, d.tx.IssuesFilterOr())
}

// filterChips is the row of the filters in use.
func (d *pen) filterChips() {
	ctl := d.ctl
	inUse := func() []string {
		filters := ctl.prefs().Filters
		return slices.DeleteFunc(slices.Clone(filterProps), func(prop string) bool { return len(filters[prop]) == 0 })
	}
	live.Show(func() bool { return len(ctl.prefs().Filters) > 0 }, func() {
		ui.Row().Key("issues-filters").Style(wide, s.Padding(7, 20, 7, 22), s.Gap(8), middle, stays).Children(func() {
			ui.Row().Style(s.Grow(1), s.MinWidth(0), s.Gap(8), s.Wrap(true), middle).Children(func() {
				live.Each(inUse, func(prop string) string { return prop }, func(prop string, _ func() string) { d.filterChip(prop) })
				d.filterMenu(d.iconButton("more", kit.NewTabIcon, 24, 0, d.tx.IssuesAddFilter(), d.tones.Tertiary), "filter:more")
			})
			d.plain("clear", d.tx.IssuesClearFilters(), 24, 6).OnClick(ctl.clearFilters)
		})
		d.rule()
	})
}

// plain is a word to press, which gets darker under the pointer.
func (d *pen) plain(key, label string, h, side float32) ui.Element {
	b := ui.ButtonBase().Key(key).Style(s.Height(kit.TouchReach(h)), s.Padding(0, side), s.Radius(6), centre, stays, s.TextColor(d.tones.Secondary), kit.Hovered(s.TextColor(d.p.Text))).KeepFocus().Label(label)
	return b.Children(func() { d.line(label, kit.FontLabel, kit.WeightMedium, s.Color{}) })
}

// filterChip says one filter in words: "Project is Kong". Pressing the value
// opens the values, and the cross drops the filter.
func (d *pen) filterChip(prop string) {
	p, ctl, key, label := d.p, d.ctl, "chip:"+prop, propLabelText(d.tx, prop)
	chip := ui.Row().Style(s.Height(kit.TouchReach(24)), s.Padding(0, 3, 0, 9), s.Radius(7), s.Gap(6), middle, stays,
		s.BorderWidth(.5), s.BorderColor(p.Text.Alpha(.18)), s.Background(p.Text.Alpha(.03)))
	chip.Children(func() {
		ui.ButtonBase().Style(s.Height(s.Fill), s.Gap(6), middle).KeepFocus().FocusRing(false).Label(label).Children(func() {
			d.line(label, kit.FontLabel, kit.WeightRegular, d.tones.Secondary)
			d.line(d.tx.IssuesFilterIs(), kit.FontLabel, kit.WeightRegular, d.tones.Tertiary)
			// The one value it has shows with its mark.
			live.From(func() string {
				if want := ctl.prefs().Filters[prop]; len(want) == 1 {
					return "=" + want[0]
				}
				return ""
			}, func(string) {
				if picked := d.pickedValues(prop); len(picked) == 1 && picked[0].mark != nil {
					ui.Box().Style(square(16)).Children(picked[0].mark)
				}
			})
			d.line(live.Of(func() string { return d.filterWords(d.pickedValues(prop)) }), kit.FontLabel, kit.WeightMedium, p.Text).Style(s.MaxWidth(260))
		}).OnClick(func() { ctl.openMenu(key) })
		d.iconButton("drop", crossIcon, 18, 8, d.tx.IssuesDropFilter(), d.tones.Tertiary).OnClick(func() { ctl.dropFilter(prop) })
	})
	d.picker(chip, picker{key: key, title: label, width: 216, items: func(find string) []item { return d.valueItems(prop, find, false) }})
}

func groupingLabel(tx locales.Messages, g string) string {
	switch g {
	case groupByStage:
		return tx.IssueStage()
	case groupByProject:
		return tx.IssueProject()
	case groupByDevice:
		return tx.IssueDevice()
	case groupByNothing:
		return tx.IssuesNoGroups()
	}
	return tx.IssueNow()
}

func orderLabel(tx locales.Messages, o string) string {
	switch o {
	case orderByCreated:
		return tx.IssuesOrderCreated()
	case orderByPriority:
		return tx.IssuePriority()
	}
	return tx.IssuesOrderMoved()
}

func partLabel(tx locales.Messages, part string) string {
	switch part {
	case partNumber:
		return tx.IssuesPartNumber()
	case partStanding:
		return tx.IssuesPartStanding()
	case partRequest:
		return tx.IssueRequest()
	case partStage:
		return tx.IssueStage()
	case partProject:
		return tx.IssueProject()
	case partAgent:
		return tx.IssueAgent()
	case partTime:
		return tx.IssuesPartTime()
	case partPriority:
		return tx.IssuePriority()
	}
	return tx.IssueLabels()
}

// value is a small button that shows a value and opens what it can be.
func (d *pen) value(key any, label string, body func()) ui.Element {
	b := ui.ButtonBase().Key(key).Style(s.Height(kit.TouchReach(28)), s.Padding(0, 6, 0, 9), s.Radius(8), s.Gap(6), middle, s.MinWidth(0),
		s.Background(d.p.Text.Alpha(.055)), lit(s.Background(d.p.Text.Alpha(.09)))).KeepFocus().FocusRing(false).Label(label)
	return b.Children(func() {
		body()
		kit.WSChevronDownIcon.StandardView(d.tones.Tertiary).Style(stays)
	})
}

// displayMenu is what Display opens: how the list is grouped and ordered, and
// what a row shows.
func (d *pen) displayMenu(anchor ui.Element) {
	ctl := d.ctl
	anchor.OnClick(func() { ctl.openMenu("display") })
	kit.PhonePopoverOrSheet(anchor, kit.PhonePopoverSheetOpts{
		Key: "display", Open: ctl.opens("display"), Title: d.tx.IssuesDisplay(), SheetBg: d.surf.PopoverBg, BorderCol: d.surf.PopoverBorder,
		Place: ui.Placement{Align: s.End, Offset: 6, EdgeMargin: 10},
	}, func(panel ui.Element, sheet bool) {
		if sheet {
			ui.Column().Style(wide, s.Padding(4, 14, 18, 14), s.Gap(10)).Children(d.display)
			return
		}
		d.menuPanel(panel, 300).Style(s.Padding(10, 14, 12, 14), s.Gap(8)).Children(d.display)
	})
}

func (d *pen) display() {
	p, ctl := d.p, d.ctl
	line := func(label string, body func()) {
		ui.Row().Style(wide, s.Height(kit.TouchReach(30)), s.Gap(8), middle, stays).Children(func() {
			d.line(label, kit.FontBody, kit.WeightRegular, p.Text).Style(s.Grow(1))
			body()
		})
	}
	choice := func(key, label string, all []string, name func(locales.Messages, string) string, at func(*prefs.TaskPreferences) *string) {
		now := func() string { return *at(ctl.prefs()) }
		line(label, func() {
			d.opener(d.value(key, label, func() {
				d.line(live.Of(func() string { return name(d.tx, now()) }), kit.FontLabel, kit.WeightMedium, p.Text)
			}), picker{key: "display:" + key, title: label, width: 200, end: true, items: func(string) []item {
				var out []item
				for _, v := range all {
					out = append(out, item{label: name(d.tx, v), check: v == now(), do: func() {
						ctl.choose(func(pr *prefs.TaskPreferences) { *at(pr) = v })
					}})
				}
				return out
			}})
		})
	}
	board := func() bool { return ctl.prefs().Board }
	live.Show(func() bool { return !board() }, func() {
		choice("group", d.tx.IssuesGroupBy(), groupings, groupingLabel, func(pr *prefs.TaskPreferences) *string { return &pr.Group })
	})
	choice("order", d.tx.IssuesOrderBy(), orders, orderLabel, func(pr *prefs.TaskPreferences) *string { return &pr.Order })
	live.Show(func() bool { return !board() && ctl.prefs().Group != groupByNothing }, func() {
		line(d.tx.IssuesShowEmpty(), func() {
			d.toggle("empty", d.tx.IssuesShowEmpty(), func() bool { return ctl.prefs().ShowEmpty }).OnClick(func() {
				ctl.choose(func(pr *prefs.TaskPreferences) { pr.ShowEmpty = !pr.ShowEmpty })
			})
		})
	})
	d.rule()
	d.line(d.tx.IssuesRowShows(), kit.FontCaption, kit.WeightMedium, d.tones.Tertiary)
	ui.Row().Style(wide, s.Gap(6), s.Wrap(true), stays).Children(func() {
		for _, part := range rowParts {
			d.partChip(part)
		}
	})
	d.rule()
	ui.Row().Style(wide, s.Justify(s.End), stays).Children(func() {
		d.plain("reset", d.tx.IssuesResetDisplay(), 22, 4).OnClick(func() {
			ctl.choose(func(pr *prefs.TaskPreferences) {
				pr.Group, pr.Order, pr.ShowEmpty, pr.Parts, pr.Folded = "", "", false, nil, nil
			})
		})
	})
}

// partChip turns a part of the rows on and off.
func (d *pen) partChip(part string) {
	p, ctl, label := d.p, d.ctl, partLabel(d.tx, part)
	on := live.Of(func() bool { return ctl.shows(part) })
	chip := ui.ButtonBase().Key(part).Style(s.Height(kit.TouchReach(24)), s.Padding(0, 9), s.Radius(7), centre, stays, s.BorderWidth(.5), s.BorderColor(p.Text.Alpha(.16)), s.TextColor(d.tones.Tertiary),
		kit.Hovered(s.TextColor(p.Text)), s.When(on, s.BorderWidth(0), s.Background(p.Text.Alpha(.075)), s.TextColor(p.Text))).KeepFocus().FocusRing(false).Label(label).AccessSelected(on)
	chip.Children(func() { d.line(label, kit.FontLabel, kit.WeightMedium, s.Color{}) })
	chip.OnClick(func() {
		ctl.choose(func(pr *prefs.TaskPreferences) {
			next := pr.Clone()
			if next.Parts == nil {
				next.Parts = map[string]bool{}
			}
			next.Parts[part] = !on()
			*pr = next
		})
	})
}

// toggle is a small switch.
func (d *pen) toggle(key any, label string, on func() bool) ui.Element {
	on = live.Of(on)
	b := ui.ButtonBase().Key(key).Style(s.Width(30), s.Height(18), s.Radius(9), s.Padding(0, 2), s.Justify(s.Start), middle, stays,
		s.Background(d.p.Text.Alpha(.18)), s.When(on, s.Background(d.p.Accent))).KeepFocus().Label(label).AccessSelected(on)
	at := kit.Moving(func() float32 { return 12 * kit.BoolToFloat(on()) }, kit.MotionSelectionGlideAnim(kit.MotionMode(d.ctl.host.Motion())), d.still)
	return b.Children(func() {
		ui.Box().Style(s.Width(14), s.Height(14), s.Radius(7), s.Background(s.RGB(255, 255, 255)), s.X(at.Get))
	})
}
