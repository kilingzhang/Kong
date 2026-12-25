package issues

import (
	"cmp"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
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
func (d *pen) propMark(c *ui.Context, prop string) {
	tone := d.tones.Secondary
	switch prop {
	case propActivity:
		nowIcon.StandardView(c, tone)
	case propStage:
		d.stageMark(c, agentproto.IssueStageBuild, agentproto.DefaultIssueStages, d.p.Text.Alpha(.55))
	case propProject:
		kit.AgentFolderIcon.StandardView(c, tone)
	case propDevice:
		computerIcon.StandardView(c, tone)
	case propAgent:
		kit.MobileBotsIcon.StandardView(c, tone)
	case propPriority:
		d.bars(c, "bars", agentproto.IssuePriorityMedium)
	case propLabel:
		labelIcon.StandardView(c, tone)
	default:
		kit.WSPullRequestIcon.StandardView(c, tone)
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
func (d *pen) filterValues(c *ui.Context, prop string) []filterValue {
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
			f.label, f.mark = activityLabel(tx, v), func() { d.actMark(c, "mark", v) }
		case propStage:
			f.label, f.mark = stageLabel(tx, v), func() { d.stageMark(c, v, agentproto.DefaultIssueStages, d.p.Text.Alpha(.55)) }
		case propProject:
			f.label = projects[v]
			if v == "" {
				f.label = tx.IssuesNoProject()
			}
			f.mark = func() { d.monogram(c, f.label, 14) }
		case propDevice:
			f.label, f.mark = ctl.host.DeviceLabel(v), func() { computerIcon.StandardView(c, d.tones.Secondary) }
		case propAgent:
			f.label = kit.EngineName(v)
			f.mark = func() { d.engine(c, "mark", v, 13) }
			if v == "" {
				f.label, f.mark = tx.IssuesNoAgent(), nil
			}
		case propPriority:
			f.label, f.mark = priorityLabel(tx, v), func() { d.bars(c, "mark", v) }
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
func (d *pen) valueItems(c *ui.Context, prop, find string, withProp bool) []item {
	var out []item
	for _, v := range d.filterValues(c, prop) {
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
func (d *pen) filterMenu(c *ui.Context, anchor ui.Element, key string) {
	d.picker(c, anchor, picker{
		key: key, title: d.tx.IssuesFilter(), width: 216, field: d.tx.IssuesFilterHint(),
		items: func(find string) []item {
			var out []item
			for _, prop := range filterProps {
				if find != "" {
					out = append(out, d.valueItems(c, prop, find, true)...)
					continue
				}
				out = append(out, item{mark: func() { d.propMark(c, prop) }, label: propLabelText(d.tx, prop), sub: func() []item {
					if vals := d.valueItems(c, prop, "", false); len(vals) > 0 {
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
func (d *pen) pickedValues(c *ui.Context, prop string) []filterValue {
	want := d.ctl.prefs().Filters[prop]
	return slices.DeleteFunc(d.filterValues(c, prop), func(v filterValue) bool { return !slices.Contains(want, v.value) })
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
func (d *pen) filterChips(c *ui.Context, _ shown) {
	p, ctl := d.p, d.ctl
	filters := ctl.prefs().Filters
	if len(filters) == 0 {
		return
	}
	ui.Row(c.Key("issues-filters")).FillWidth().Padding(7, 20, 7, 22).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
		ui.Row(c.Key("chips")).Grow(1).MinWidth(0).Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
			for _, prop := range filterProps {
				if len(filters[prop]) == 0 {
					continue
				}
				d.filterChip(c, prop)
			}
			more := d.iconButton(c, "more", kit.NewTabIcon, 24, 0, d.tx.IssuesAddFilter(), d.tones.Tertiary)
			more.OnClick(func() { ctl.openMenu("filter:more") })
			d.filterMenu(c, more, "filter:more")
		})
		clear := ui.ButtonBase(c.Key("clear")).Height(d.reach(24)).Padding(0, 6).Radius(6).Center().Shrink(0).KeepFocus().Label(d.tx.IssuesClearFilters())
		col := d.tones.Secondary
		if kit.TouchHover(c, clear) {
			col = p.Text
		}
		clear.Children(func() { d.line(c, d.tx.IssuesClearFilters(), kit.FontLabel, kit.WeightMedium, col) }).OnClick(ctl.clearFilters)
	})
	d.rule(c, "issues-filters-line")
}

// filterChip says one filter in words: "Project is Kong". Pressing the value
// opens the values, and the cross drops the filter.
func (d *pen) filterChip(c *ui.Context, prop string) {
	p, ctl := d.p, d.ctl
	key := "chip:" + prop
	chip := ui.Row(c.Key(key)).Height(d.reach(24)).Padding(0, 3, 0, 9).Radius(7).Gap(6).AlignItems(ui.Center).Shrink(0).
		Border(.5, p.Text.Alpha(.18)).Background(p.Text.Alpha(.03))
	chip.Children(func() {
		b := ui.ButtonBase(c.Key("value")).FillHeight().Gap(6).AlignItems(ui.Center).KeepFocus().FocusRing(false).Label(propLabelText(d.tx, prop))
		b.Children(func() {
			d.line(c, propLabelText(d.tx, prop), kit.FontLabel, kit.WeightRegular, d.tones.Secondary)
			d.line(c, d.tx.IssuesFilterIs(), kit.FontLabel, kit.WeightRegular, d.tones.Tertiary)
			picked := d.pickedValues(c, prop)
			if len(picked) == 1 && picked[0].mark != nil {
				ui.Box(c.Key("mark")).Size(16, 16).Center().Shrink(0).Children(picked[0].mark)
			}
			d.line(c, d.filterWords(picked), kit.FontLabel, kit.WeightMedium, p.Text).MaxWidth(260)
		})
		b.OnClick(func() { ctl.openMenu(key) })
		d.iconButton(c, "drop", crossIcon, 18, 8, d.tx.IssuesDropFilter(), d.tones.Tertiary).OnClick(func() { ctl.dropFilter(prop) })
	})
	d.picker(c, chip, picker{key: key, title: propLabelText(d.tx, prop), width: 216, items: func(find string) []item { return d.valueItems(c, prop, find, false) }})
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
func (d *pen) value(c *ui.Context, key any, label string, body func()) ui.Element {
	p := d.p
	b := ui.ButtonBase(c.Key(key)).Height(d.reach(28)).Padding(0, 6, 0, 9).Radius(8).Gap(6).AlignItems(ui.Center).MinWidth(0).
		KeepFocus().FocusRing(false).Label(label).Background(p.Text.Alpha(.055))
	if b.Pressed() || kit.TouchHover(c, b) {
		b.Background(p.Text.Alpha(.09))
	}
	return b.Children(func() {
		body()
		kit.WSChevronDownIcon.StandardView(c, d.tones.Tertiary).Shrink(0)
	})
}

// displayPanel is what Display opens: how the list is grouped and ordered, and
// what a row shows.
func (d *pen) displayPanel(c *ui.Context, anchor ui.Element) {
	p, ctl := d.p, d.ctl
	st := ctl.menu("display")
	kit.PhonePopoverOrSheet(c, anchor, kit.PhonePopoverSheetOpts{
		Key: "display", Open: &st.open, Title: d.tx.IssuesDisplay(), SheetBg: d.surf.PopoverBg, BorderCol: d.surf.PopoverBorder,
	}, func(panel ui.Element, sheet bool) {
		if !sheet {
			panel.AttachTo(anchor, ui.AnchorBottomEnd, ui.AnchorTopEnd).Margin(6, 0, 0, 0).AttachEdgeMargin(10).Label(d.tx.IssuesDisplay())
			d.menuPanel(panel, 300)
			panel.Padding(10, 14, 12, 14).Gap(8)
		}
		line := func(key, label string, body func()) {
			ui.Row(c.Key(key)).FillWidth().Height(d.reach(30)).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
				d.line(c, label, kit.FontBody, kit.WeightRegular, p.Text).Grow(1)
				body()
			})
		}
		choice := func(key, label, now string, all []string, name func(locales.Messages, string) string, set func(string)) {
			line(key, label, func() {
				b := d.value(c, "value", label, func() { d.line(c, name(d.tx, now), kit.FontLabel, kit.WeightMedium, p.Text) })
				b.OnClick(func() { ctl.openMenu("display:" + key) })
				d.picker(c, b, picker{key: "display:" + key, title: label, width: 200, end: true, items: func(string) []item {
					var out []item
					for _, v := range all {
						out = append(out, item{label: name(d.tx, v), check: v == now, do: func() { set(v) }})
					}
					return out
				}})
			})
		}
		body := func() {
			pr := ctl.prefs()
			if !pr.Board {
				choice("group", d.tx.IssuesGroupBy(), pr.Group, groupings, groupingLabel, func(v string) {
					ctl.choose(func(pr *prefs.TaskPreferences) { pr.Group = v })
				})
			}
			choice("order", d.tx.IssuesOrderBy(), pr.Order, orders, orderLabel, func(v string) {
				ctl.choose(func(pr *prefs.TaskPreferences) { pr.Order = v })
			})
			if !pr.Board && pr.Group != groupByNothing {
				line("empty", d.tx.IssuesShowEmpty(), func() {
					on := pr.ShowEmpty
					d.toggle(c, "switch", d.tx.IssuesShowEmpty(), on).OnClick(func() {
						ctl.choose(func(pr *prefs.TaskPreferences) { pr.ShowEmpty = !on })
					})
				})
			}
			d.rule(c, "line-1")
			d.line(c, d.tx.IssuesRowShows(), kit.FontCaption, kit.WeightMedium, d.tones.Tertiary)
			ui.Row(c.Key("parts")).FillWidth().Gap(6).Wrap().Shrink(0).Children(func() {
				for _, part := range rowParts {
					on := ctl.shows(part)
					label := partLabel(d.tx, part)
					chip := ui.ButtonBase(c.Key(part)).Height(d.reach(24)).Padding(0, 9).Radius(7).Center().Shrink(0).KeepFocus().FocusRing(false).Label(label).AccessSelected(on)
					col := d.tones.Tertiary
					if on {
						chip.Background(p.Text.Alpha(.075))
						col = p.Text
					} else {
						chip.Border(.5, p.Text.Alpha(.16))
					}
					if kit.TouchHover(c, chip) {
						col = p.Text
					}
					chip.Children(func() { d.line(c, label, kit.FontLabel, kit.WeightMedium, col) })
					chip.OnClick(func() {
						ctl.choose(func(pr *prefs.TaskPreferences) {
							next := pr.Clone()
							if next.Parts == nil {
								next.Parts = map[string]bool{}
							}
							next.Parts[part] = !on
							*pr = next
						})
					})
				}
			})
			d.rule(c, "line-2")
			ui.Row(c.Key("reset")).FillWidth().Justify(ui.End).Shrink(0).Children(func() {
				b := ui.ButtonBase(c.Key("b")).Height(d.reach(22)).Padding(0, 4).Center().KeepFocus().Label(d.tx.IssuesResetDisplay())
				col := d.tones.Secondary
				if kit.TouchHover(c, b) {
					col = p.Text
				}
				b.Children(func() { d.line(c, d.tx.IssuesResetDisplay(), kit.FontLabel, kit.WeightMedium, col) })
				b.OnClick(func() {
					ctl.choose(func(pr *prefs.TaskPreferences) {
						pr.Group, pr.Order, pr.ShowEmpty, pr.Parts, pr.Folded = "", "", false, nil, nil
					})
				})
			})
		}
		if sheet {
			ui.Column(c.Key("display-body")).FillWidth().Padding(4, 14, 18, 14).Gap(10).Children(body)
			return
		}
		panel.Children(body)
	})
}

// toggle is a small switch.
func (d *pen) toggle(c *ui.Context, key any, label string, on bool) ui.Element {
	p := d.p
	b := ui.ButtonBase(c.Key(key)).Size(30, 18).Radius(9).Padding(0, 2).Justify(ui.Start).AlignItems(ui.Center).Shrink(0).
		KeepFocus().Label(label).AccessSelected(on)
	x := float32(0)
	if on {
		b.Background(p.Accent)
		x = 12
	} else {
		b.Background(p.Text.Alpha(.18))
	}
	return b.Children(func() {
		knob := ui.Box(c.Key("knob")).Size(14, 14).Radius(7).Background(ui.RGB(255, 255, 255))
		if d.still {
			knob.Translate(x, 0)
			return
		}
		knob.Translate(knob.AnimateTo("x", x, kit.MotionSelectionGlideAnim(kit.MotionMode(d.ctl.host.Motion()))), 0)
	})
}
