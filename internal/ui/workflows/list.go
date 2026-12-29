package workflows

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// The list beside the canvas (docs/specs/workflows.md 4.6). It has two sides:
// the runs, those that wait for the user first, and the Workflows, those of a
// project under that project.

// listState is where the user is in the list.
type listState struct {
	// flows shows the Workflows in place of the runs, and grouped the runs by
	// their project in place of their state.
	flows, grouped bool
	// turned says that the side was picked. Until then a phone begins with the
	// runs where there are any.
	turned bool
	// find is what is searched for, in the one project that shows, and of the
	// one Workflow whose runs show.
	find string
	in   place
	of   shown
	// shut are the groups that are folded, and more how many times the user
	// asked for more of the runs that are over.
	shut  map[string]bool
	more  int
	field ui.Handle
	model *listModel
}

// place is a project of a computer. The zero place is every project.
type place struct{ server, project string }

// overShown is how many runs that are over the list shows at a time.
const overShown = 20

// listModel is the list as it was worked out for a key.
type listModel struct {
	key listKey
	// under is how many runs are not over, in all projects.
	under int
	runs  []runGroup
	flows []flowGroup
	// earlier is how many more runs there are.
	earlier int
	// places are the projects that have runs or Workflows.
	places []placeName
}

type listKey struct {
	rev, hostRev   uint64
	tx             locales.Messages
	find           string
	in             place
	of             shown
	flows, grouped bool
	more           int
}

type placeName struct {
	place
	name, host string
	// last is when its newest run started, 0 where it has none.
	last int64
}

type runGroup struct {
	key, word string
	// at is the project the group is of, nil where it is a state.
	at   *placeName
	runs []runRow
}

type runRow struct {
	e                   *agentchat.FlowEntry
	name, project, flow string
}

type flowGroup struct {
	key string
	// at is the project the group is of, nil for every project.
	at   *placeName
	rows []flowRow
}

type flowRow struct {
	t     agentchat.FlowTemplateEntry
	name  string
	about string
	// host names its computer, where that does not go without saying.
	host string
	used int64
}

// listed is the list for what the user looks at now.
func (d *pen) listed() *listModel {
	ctl, st := d.ctl, &d.ctl.list
	key := listKey{rev: ctl.flows().Rev(), hostRev: ctl.host.Rev(), tx: d.tx, find: strings.ToLower(strings.TrimSpace(st.find)), in: st.in, of: st.of, flows: st.flows, grouped: st.grouped, more: st.more}
	if st.model == nil || st.model.key != key {
		st.model = d.buildList(key)
	}
	return st.model
}

func (d *pen) buildList(key listKey) *listModel {
	m := &listModel{key: key}
	at := map[place]*placeName{}
	named := func(serverID string, p *agentproto.IssueProject) *placeName {
		if p == nil || p.ID == "" {
			return nil
		}
		k := place{server: serverID, project: p.ID}
		if at[k] == nil {
			at[k] = &placeName{place: k, name: d.projectName(serverID, p), host: d.hostWord(serverID)}
			m.places = append(m.places, *at[k])
		}
		return at[k]
	}
	used := map[string]int64{}
	var runs []runRow
	for _, e := range d.ctl.flows().Runs() {
		if e.Owner.Kind == agentproto.FlowOwnerNode {
			continue // a run inside a node shows on that node
		}
		if !e.Over() {
			m.under++
		}
		used[e.Template] = max(used[e.Template], e.StartedAtMs)
		r := runRow{e: e, name: d.runName(e), flow: d.templateName(e)}
		p := named(e.ServerID, e.Project)
		if p != nil {
			r.project, p.last = p.name, max(p.last, e.StartedAtMs)
		}
		switch {
		case key.in != (place{}) && (p == nil || p.place != key.in):
		case key.of != (shown{}) && e.Template != key.of.template:
		case !found(key.find, r.name, r.project, r.flow):
		default:
			runs = append(runs, r)
		}
	}
	for _, t := range d.ctl.flows().Templates() {
		named(t.ServerID, t.Project)
	}
	for i := range m.places {
		m.places[i].last = at[m.places[i].place].last
	}
	slices.SortStableFunc(m.places, d.byPlace())
	if key.flows {
		m.flows = d.flowGroups(key, m.places, used)
	} else {
		m.runs, m.earlier = d.runGroups(key, m.places, runs)
	}
	return m
}

// byPlace orders projects: the one a run started in last comes first. Those
// without a run follow, the ones of the computer the app runs on before the
// others, and by name on each.
func (d *pen) byPlace() func(x, y placeName) int {
	rank := map[string]int{}
	for i, dev := range d.ctl.host.Devices() {
		rank[dev.ServerID] = i + 1
	}
	of := func(server string) int {
		if n := rank[server]; n > 0 {
			return n
		}
		return len(rank) + 1
	}
	return func(x, y placeName) int {
		return cmp.Or(cmp.Compare(y.last, x.last), cmp.Compare(of(x.server), of(y.server)), cmp.Compare(strings.ToLower(x.name), strings.ToLower(y.name)), cmp.Compare(x.project, y.project))
	}
}

// hostWord names the computer of something, "" for the one the app runs on
// and where there is only one.
func (d *pen) hostWord(serverID string) string {
	if devices := d.ctl.host.Devices(); len(devices) > 0 && devices[0].ServerID == serverID {
		return ""
	}
	return d.ctl.host.ServerLabel(serverID)
}

func found(find string, in ...string) bool {
	return find == "" || slices.ContainsFunc(in, func(s string) bool { return strings.Contains(strings.ToLower(s), find) })
}

// runGroups sorts the runs into what waits for the user, what is under way,
// and what is over, or into their projects, each in that order. earlier is how
// many that are over it leaves out.
func (d *pen) runGroups(key listKey, places []placeName, all []runRow) (out []runGroup, earlier int) {
	var waits, goes, over []runRow
	for _, r := range all {
		switch {
		case r.e.State == agentproto.FlowWaiting:
			waits = append(waits, r)
		case !r.e.Over():
			goes = append(goes, r)
		default:
			over = append(over, r)
		}
	}
	// A run that goes on changes all the time: it keeps its place.
	slices.SortStableFunc(goes, func(x, y runRow) int { return cmp.Compare(y.e.StartedAtMs, x.e.StartedAtMs) })
	if most := overShown * (key.more + 1); len(over) > most {
		over, earlier = over[:most], len(over)-most
	}
	if !key.grouped {
		for _, g := range []runGroup{{key: "waits", word: d.tx.FlowListWaiting(), runs: waits}, {key: "goes", word: d.tx.FlowListRunning(), runs: goes}, {key: "over", word: d.tx.FlowListOver(), runs: over}} {
			if len(g.runs) > 0 {
				out = append(out, g)
			}
		}
		return out, earlier
	}
	ordered := slices.Concat(waits, goes, over)
	for i := range places {
		p := &places[i]
		g := runGroup{key: "in:" + p.server + ":" + p.project, at: p}
		for _, r := range ordered {
			if r.e.Project != nil && r.e.Project.ID == p.project && r.e.ServerID == p.server {
				g.runs = append(g.runs, r)
			}
		}
		if len(g.runs) > 0 {
			out = append(out, g)
		}
	}
	rest := slices.DeleteFunc(slices.Clone(ordered), func(r runRow) bool { return r.project != "" })
	if len(rest) > 0 {
		out = append(out, runGroup{key: "none", word: d.tx.FlowListNoProject(), runs: rest})
	}
	return out, earlier
}

// flowGroups sorts the Workflows into those of a project and those for every
// project, the user's own before the ones that come with Kong.
func (d *pen) flowGroups(key listKey, places []placeName, used map[string]int64) []flowGroup {
	ctl := d.ctl
	row := func(t agentchat.FlowTemplateEntry) flowRow {
		r := flowRow{t: t, name: say(d.tx, t.Name), about: ctl.aboutWords(d.tx, t), used: used[t.ID]}
		if t.Project == nil && !t.BuiltIn {
			r.host = d.hostWord(t.ServerID)
		}
		return r
	}
	var out []flowGroup
	for i := range places {
		p := &places[i]
		if key.in != (place{}) && p.place != key.in {
			continue
		}
		g := flowGroup{key: "of:" + p.server + ":" + p.project, at: p}
		for _, t := range ctl.flows().Templates() {
			if t.Project == nil || t.ServerID != p.server || t.Project.ID != p.project {
				continue
			}
			if r := row(t); found(key.find, r.name, r.about, p.name) {
				g.rows = append(g.rows, r)
			}
		}
		if len(g.rows) > 0 {
			out = append(out, g)
		}
	}
	all := flowGroup{key: "all"}
	for _, t := range ctl.everywhere() {
		if r := row(t); found(key.find, r.name, r.about) {
			all.rows = append(all.rows, r)
		}
	}
	if len(all.rows) > 0 {
		out = append(out, all)
	}
	return out
}

// everywhere are the Workflows that count in every project: the user's own,
// then those that come with Kong, once each, on the computer the app runs on
// where it has them. One of Kong's that the user changed for every project is
// their own.
func (ctl *Controller) everywhere() []agentchat.FlowTemplateEntry {
	var own, kongs []agentchat.FlowTemplateEntry
	first := ""
	if devices := ctl.host.Devices(); len(devices) > 0 {
		first = devices[0].ServerID
	}
	for _, t := range ctl.flows().Templates() {
		switch {
		case t.Project != nil:
		case !t.BuiltIn:
			own = append(own, t)
		default:
			if _, changed := ctl.forAll(t.ID); changed {
				continue
			}
			i := slices.IndexFunc(kongs, func(o agentchat.FlowTemplateEntry) bool { return o.ID == t.ID })
			switch {
			case i < 0:
				kongs = append(kongs, t)
			case t.ServerID == first:
				kongs[i] = t
			}
		}
	}
	return append(own, kongs...)
}

// aboutWords is what the list says of a Workflow: what a version of another
// changed in it, else what it is for, else its steps.
func (ctl *Controller) aboutWords(tx locales.Messages, t agentchat.FlowTemplateEntry) string {
	if t.Base != "" {
		if base, ok := ctl.flows().Template(t.ServerID, t.Base); ok {
			if words := diffWords(tx, base.FlowTemplate, t.FlowTemplate); words != "" {
				return words
			}
			return tx.FlowDiffSame()
		}
	}
	if about := say(tx, t.About); about != "" {
		return about
	}
	var steps []string
	for _, n := range t.Drawing.Graph().Steps() {
		steps = append(steps, say(tx, n.Name))
	}
	return strings.Join(steps, tx.FlowListSep())
}

// list is the column beside the canvas.
func (d *pen) list(c *ui.Context, a PageArgs) {
	if a.HeaderH > 0 { // else the bar above has the title
		head := ui.Row(c.Key("head")).FillWidth().Height(a.HeaderH).Padding(0, 8, 0, a.Left+14).Gap(6).AlignItems(ui.Center).Shrink(0)
		if a.Drag {
			head.DragWindow()
		}
		head.Children(func() {
			if a.Lead != nil {
				a.Lead()
			}
			kit.WorkflowIcon.DrawView(c, 15, d.tones.Secondary, sfsymbols.Medium, true).Shrink(0)
			d.line(c, d.tx.FlowTitle(), kit.FontReading, kit.WeightMedium, d.p.Text).Grow(1)
		})
		d.rule(c, "head-line")
	}
	m := d.listed()
	ui.Row(c.Key("search")).FillWidth().Padding(8, 8, 0, 8).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
		d.searchField(c, 28, kit.FontReading)
		d.filterButton(c, m, 28)
		d.iconButton(c, "start", kit.AgentSquarePenIcon, 28, 14, d.tx.FlowListStart(), d.tones.Secondary).OnClick(func() { d.ctl.Compose(d.tx) })
	})
	d.pills(c, m)
	d.only(c, m)
	ui.Scroll(c.Key("rows")).FillWidth().Grow(1).MinHeight(0).Children(func() {
		ui.Column(c.Key("in")).FillWidth().Padding(0, 8, 12, 8).Gap(1).Children(func() { d.rows(c, m) })
	})
}

// searchField is the field that searches the list.
func (d *pen) searchField(c *ui.Context, h, size float32) {
	st := &d.ctl.list
	box := ui.Row(c.Key("box")).Grow(1).Basis(0).MinWidth(0).Height(h).Radius(6).Padding(0, 7).Gap(7).AlignItems(ui.Center)
	focused := st.field.Focused(c)
	switch {
	case focused:
		box.Background(d.p.Hover).Border(1, d.p.Accent.Alpha(.55))
	case box.Hovered():
		box.Background(d.p.Text.Alpha(.075)).Border(.5, d.p.Border.Alpha(.55))
	default:
		box.Background(d.p.Text.Alpha(.045)).Border(.5, d.p.Border.Alpha(.55))
	}
	box.Children(func() {
		tone := d.side.Meta
		if focused {
			tone = d.p.Text
		}
		kit.AgentSearchIcon.StandardView(c, tone).Shrink(0)
		in := ui.TextInputBase(c.Key("find"), &st.find).Bind(&st.field).Grow(1).FillHeight().MinWidth(0).FontSize(size).FontWeight(kit.WeightMedium).
			TextColor(d.p.Text).PlaceholderColor(d.side.Meta).Placeholder(d.tx.FlowListSearch()).Label(d.tx.FlowListSearch())
		in.OnTextKey(func(k ui.TextKey) bool {
			if k.Key != ui.KeyEscape || st.find == "" {
				return false
			}
			st.find = ""
			return true
		})
		if st.find != "" {
			d.iconButton(c, "clear", crossIcon, 18, 9, d.tx.FlowListClear(), d.side.Meta).KeepFocus().OnClick(func() { st.find = "" })
		}
	})
}

// filterButton picks the project whose runs and Workflows show.
func (d *pen) filterButton(c *ui.Context, m *listModel, size float32) {
	st, tone := &d.ctl.list, d.tones.Secondary
	if st.in != (place{}) {
		tone = d.p.Accent
	}
	btn := d.iconButton(c, "filter", kit.AgentListFilterIcon, size, 14, d.tx.FlowListFilter(), tone)
	d.menu(c, btn, "list-filter", d.tx.FlowListFilter(), func() []menuItem {
		items := []menuItem{{label: d.tx.FlowListAll(), icon: &kit.AgentFolderIcon, on: st.in == (place{}), run: func() { st.in = place{} }}, {line: true}}
		for _, p := range m.places {
			items = append(items, menuItem{label: p.name, end: p.host, mono: p.name, on: st.in == p.place, run: func() { st.in = p.place }})
		}
		return items
	})
}

// pills switch between the runs and the Workflows, with what belongs to each
// at the end.
func (d *pen) pills(c *ui.Context, m *listModel) {
	st := &d.ctl.list
	pill := func(key, word string, n int, on bool, run func()) {
		b := ui.ButtonBase(c.Key(key)).Height(kit.TouchReach(c, 22)).Padding(0, 8).Radius(6).Gap(4).AlignItems(ui.Center).Shrink(0).KeepFocus().FocusRing(false).Label(word).AccessSelected(on)
		tone, weight := d.side.Meta, kit.WeightRegular
		switch {
		case on:
			tone, weight = d.p.Text, kit.WeightStrong
			b.Background(d.p.Text.Alpha(.07))
		case b.Pressed() || kit.TouchHover(c, b):
			b.Background(d.p.Text.Alpha(.04))
		}
		b.OnClick(run).Children(func() {
			d.line(c, word, kit.FontLabel, weight, tone)
			if n > 0 {
				d.line(c, strconv.Itoa(n), kit.FontLabel, kit.WeightRegular, d.side.Meta).FontFeatures("tnum")
			}
		})
	}
	ui.Row(c.Key("pills")).FillWidth().Padding(6, 8, 2, 8).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
		pill("runs", d.tx.FlowListRuns(), m.under, !st.flows, func() { st.flows, st.turned = false, true })
		pill("flows", d.tx.FlowListFlows(), 0, st.flows, func() { st.flows, st.turned = true, true })
		ui.Spacer(c)
		if st.flows {
			d.iconButton(c, "new", kit.NewTabIcon, 24, 12, d.tx.FlowNew(), d.tones.Secondary).OnClick(func() { d.ctl.NewWorkflow(d.tx) })
			return
		}
		label, tone := d.tx.FlowListGroup(), d.tones.Secondary
		if st.grouped {
			label, tone = d.tx.FlowListUngroup(), d.p.Accent
		}
		d.iconButton(c, "group", kit.AgentFolderIcon, 24, 13, label, tone).OnClick(func() { st.grouped = !st.grouped })
	})
}

// only says that the list shows a part: one project, or the runs of one
// Workflow. A press shows all of it again.
func (d *pen) only(c *ui.Context, m *listModel) {
	st := &d.ctl.list
	chip := func(key, name string, run func()) {
		label := d.tx.FlowListOnly(name)
		b := ui.ButtonBase(c.Key(key)).Height(kit.TouchReach(c, 22)).Padding(0, 6, 0, 8).Radius(6).Gap(5).AlignItems(ui.Center).Shrink(1).MinWidth(0).KeepFocus().FocusRing(false).
			Label(label + " " + d.tx.FlowListShowAll()).Tooltip(d.tx.FlowListShowAll()).Background(d.p.Accent.Alpha(.12))
		if b.Pressed() || kit.TouchHover(c, b) {
			b.Background(d.p.Accent.Alpha(.18))
		}
		b.OnClick(run).Children(func() {
			d.line(c, label, kit.FontCaption, kit.WeightMedium, d.p.AccentOnContainer).Shrink(1).MinWidth(0)
			crossIcon.DrawView(c, 8, d.p.AccentOnContainer, sfsymbols.Medium, true).Shrink(0)
		})
	}
	project := slices.IndexFunc(m.places, func(p placeName) bool { return p.place == st.in })
	t, flow := d.ctl.flows().Template(st.of.server, st.of.template)
	flow = flow && !st.flows
	if project < 0 && !flow {
		return
	}
	ui.Row(c.Key("only")).FillWidth().Padding(2, 8, 2, 8).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
		if project >= 0 {
			chip("project", m.places[project].name, func() { st.in = place{} })
		}
		if flow {
			chip("flow", say(d.tx, t.Name), func() { st.of = shown{} })
		}
	})
}

func (d *pen) rows(c *ui.Context, m *listModel) {
	st := &d.ctl.list
	if len(m.runs)+len(m.flows) == 0 {
		word := d.tx.FlowListNoRuns()
		switch {
		case d.ctl.flows().Loading():
			word = d.tx.FlowLoading()
		case st.flows || st.find != "" || st.in != (place{}) || st.of != (shown{}):
			word = d.tx.FlowListNoFind()
		}
		d.text(c, word, kit.FontLabel, kit.WeightRegular, d.side.Meta).Margin(14, 10, 0, 10).LineHeight(1.5)
		return
	}
	for _, g := range m.runs {
		if !d.groupHead(c, g.key, g.word, g.at) {
			continue
		}
		for _, r := range g.runs {
			d.runRow(c, r)
		}
	}
	if m.earlier > 0 {
		word := d.tx.FlowListEarlier(m.earlier)
		d.row(c, "earlier", word, 28, false, func(bool) {
			d.line(c, word, kit.FontCaption, kit.WeightRegular, d.side.Meta)
		}).OnClick(func() { st.more++ })
	}
	for _, g := range m.flows {
		if !d.groupHead(c, g.key, d.tx.FlowListAll(), g.at) {
			continue
		}
		for _, r := range g.rows {
			d.flowRow(c, r)
		}
	}
	if m.under > 0 && !st.flows {
		c.After(20 * time.Second) // how long they have gone on
	}
}

// groupHead heads a part of the list, and reports whether the part shows: a
// project's folds, and so does what counts for every project.
func (d *pen) groupHead(c *ui.Context, key, word string, at *placeName) (open bool) {
	st := &d.ctl.list
	if at == nil && !st.flows {
		ui.Row(c.Key("h:"+key)).FillWidth().Height(24).Margin(6, 0, 0, 0).Padding(0, 8).AlignItems(ui.Center).Shrink(0).Children(func() {
			d.line(c, word, kit.FontCaption, kit.WeightMedium, d.side.Section).Grow(1)
		})
		return true
	}
	host := ""
	if at != nil {
		word, host = at.name, at.host
	}
	shut := st.shut[key]
	b := ui.ButtonBase(c.Key("h:"+key)).FillWidth().Height(kit.TouchReach(c, 28)).Margin(6, 0, 0, 0).Padding(0, 8).Radius(6).Gap(6).Justify(ui.Start).AlignItems(ui.Center).Shrink(0).KeepFocus().FocusRing(false).Label(word).Expanded(!shut)
	if b.Pressed() || kit.TouchHover(c, b) {
		b.Background(d.p.Text.Alpha(.035))
	}
	b.OnClick(func() {
		if st.shut == nil {
			st.shut = map[string]bool{}
		}
		st.shut[key] = !shut
	})
	b.Children(func() {
		if at == nil {
			ui.Box(c.Key("mark")).Size(15, 15).Center().Shrink(0).Children(func() { kit.AgentFolderIcon.DrawView(c, 13, d.side.Meta, sfsymbols.Medium, true) })
		} else {
			kit.RenderProjectMonogram(c, kit.ProjectMonogramOpts{Dark: d.th.Dark, P: d.p, Name: word, Size: 15, Radius: 4})
		}
		d.line(c, word, kit.FontLabel, kit.WeightStrong, d.side.TitleRecede).Shrink(1).MinWidth(0)
		d.line(c, host, kit.FontCaption, kit.WeightRegular, d.side.Meta).Grow(1).Basis(0).MinWidth(0)
		turn := float32(90)
		if shut {
			turn = 0
		}
		kit.RenderDisclosureChevron(c, 16, .78, turn, d.side.Meta)
	})
	return !shut
}

// row is a line of the list; the one the page shows stands out. body draws what
// is in it, and is told whether the pointer is over it.
func (d *pen) row(c *ui.Context, key, label string, h float32, on bool, body func(over bool)) ui.Element {
	b := ui.ButtonBase(c.Key(key)).FillWidth().Height(kit.TouchReach(c, h)).Padding(0, 9, 0, 10).Radius(8).Gap(8).Justify(ui.Start).AlignItems(ui.Center).Shrink(0).
		KeepFocus().FocusRing(false).Label(label).AccessSelected(on)
	over := kit.TouchHover(c, b)
	switch {
	case on && d.th.Dark:
		b.Background(d.p.Text.Alpha(.10))
	case on && d.ctl.openMenu == switchMenu: // the list lies on white there
		b.Background(d.p.Text.Alpha(.06))
	case on:
		b.Background(d.p.SurfaceRaised).Shadow(0, 1, 2, 0, ui.RGBA(23, 25, 38, .08))
	case over:
		b.Background(d.p.Hover)
	}
	return b.Children(func() { body(over) })
}

// runRow is a run: what it is for and how long it goes on, then its project,
// its Workflow, the node it is at, and how far it has come.
func (d *pen) runRow(c *ui.Context, r runRow) {
	e, id := r.e, r.e.ID
	row := d.row(c, "run-"+id, r.name, 44, d.ctl.at.run == id, func(bool) {
		ui.Column(c.Key("words")).Grow(1).Basis(0).MinWidth(0).Gap(3).Children(func() {
			ui.Row(c.Key("top")).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				d.line(c, r.name, kit.FontBody, kit.WeightMedium, d.p.Text).Grow(1).MinWidth(0)
				d.runTime(c, e, kit.FontCaption)
			})
			ui.Row(c.Key("meta")).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() { d.runMeta(c, r, kit.FontCaption) })
		})
	}).OnClick(func() { d.ctl.ShowRun(id) })
	menu := "flow-run-" + id
	d.rowMenu(c, row, menu, r.name, func() []menuItem { return d.runItems(e) })
	if d.ctl.rightMenu == menu && d.ctl.at.run != id {
		row.Background(d.p.Hover) // the row the menu is of
	}
}

// runTime says that a run waits for the user, how long it has gone on, or
// how long ago it ended.
func (d *pen) runTime(c *ui.Context, e *agentchat.FlowEntry, size float32) {
	word, tone, weight := d.ago(cmp.Or(e.EndedAtMs, e.UpdatedAtMs)), d.side.Meta, kit.WeightRegular
	switch {
	case e.State == agentproto.FlowWaiting:
		word, tone, weight = d.tx.FlowListWaits(), d.st.Pending, kit.WeightMedium
	case e.State == agentproto.FlowPaused:
		word = d.tx.FlowRunPaused()
	case !e.Over():
		word, tone, weight = d.ago(e.StartedAtMs), d.st.Running, kit.WeightMedium
	}
	d.line(c, word, size, weight, tone).FontFeatures("tnum").Shrink(0)
}

// runMeta is the second line of a run.
func (d *pen) runMeta(c *ui.Context, r runRow, size float32) {
	var words []string
	add := func(s string) {
		if s != "" && s != r.name {
			words = append(words, s)
		}
	}
	switch {
	case r.project == "":
		add(r.e.Owner.Title)
	case !d.ctl.list.grouped: // else the row stands under its project
		d.monogram(c, r.project, 12)
		add(r.project)
	}
	add(r.flow)
	switch {
	case r.e.Over():
		if r.e.EndedHow == agentproto.FlowStopped {
			add(d.tx.FlowRunStopped())
		}
	case len(r.e.At) > 0:
		at := say(d.tx, r.e.At[0])
		if r.e.Round > 1 {
			at = d.tx.FlowRunAtRound(at, r.e.Round)
		}
		add(at)
	}
	d.line(c, strings.Join(words, " · "), size, kit.WeightRegular, d.side.Meta).Grow(1).Basis(0).MinWidth(0)
	if !r.e.Over() {
		d.steps(c, r.e.Steps)
	}
}

// steps show how far a run has come, a stroke for each of its steps.
func (d *pen) steps(c *ui.Context, steps string) {
	if steps == "" {
		return
	}
	// A run of many steps has shorter ones.
	w := max(2, min(6, (76-2*float32(len(steps)))/float32(len(steps)+1)))
	ui.Row(c.Key("steps")).Gap(2).AlignItems(ui.Center).Shrink(0).AccessHidden(true).Children(func() {
		for i, s := range []byte(steps) {
			col, long := d.p.Text.Alpha(.13), w
			switch s {
			case agentproto.FlowStepDone:
				col = d.p.Success.Alpha(.75)
			case agentproto.FlowStepNow:
				col, long = d.st.Running, 2*w
			case agentproto.FlowStepAsks:
				col, long = d.st.Pending, 2*w
			}
			ui.Box(c.Key(i)).Size(long, 3).Radius(1.5).Background(col)
		}
	})
}

// runItems are what can be done with a run from the list.
func (d *pen) runItems(e *agentchat.FlowEntry) []menuItem {
	var items []menuItem
	if owner, ok := d.owner(e); ok && !owner.gone {
		items = append(items, menuItem{icon: &owner.icon, label: owner.open, run: owner.show})
	}
	if !d.ctl.flows().Reachable(e) {
		return items
	}
	if len(items) > 0 {
		items = append(items, menuItem{line: true})
	}
	id := e.ID
	do := func(what string) func() { return func() { d.ctl.doRun(d.tx, id, what) } }
	switch e.State {
	case agentproto.FlowOver:
		return append(items, menuItem{icon: &trashIcon, label: d.tx.FlowRemove(), danger: true, run: func() { d.ctl.asked = id }})
	case agentproto.FlowPaused:
		items = append(items, menuItem{icon: &playIcon, label: d.tx.FlowResume(), run: do(agentproto.FlowDoResume)})
	default:
		items = append(items, menuItem{icon: &pauseIcon, label: d.tx.FlowPause(), run: do(agentproto.FlowDoPause)})
	}
	return append(items, menuItem{icon: &stopIcon, label: d.tx.FlowEnd(), danger: true, run: do(agentproto.FlowDoEnd)})
}

// flowRow is a Workflow: its name and when it ran last, then what it does. The
// one the page shows and the one under the pointer have their menu in place of
// the time.
func (d *pen) flowRow(c *ui.Context, r flowRow) {
	ctl, t := d.ctl, r.t
	sid, id := t.ServerID, t.ID
	on := ctl.at.template == id && (t.BuiltIn || ctl.at.server == sid)
	menu := "flow-row:" + sid + ":" + id
	row := d.row(c, "tpl-"+sid+"-"+id, r.name, 42, on, func(over bool) {
		ui.Column(c.Key("words")).Grow(1).Basis(0).MinWidth(0).Gap(2).Children(func() {
			ui.Row(c.Key("top")).FillWidth().Height(16).Gap(6).AlignItems(ui.Center).Children(func() {
				d.line(c, r.name, kit.FontBody, kit.WeightMedium, d.p.Text).Shrink(1).MinWidth(0)
				d.flowTag(c, r)
				ui.Spacer(c)
				if on || over || *d.slot() == menu || ctl.rightMenu == menu {
					more := d.iconButton(c, "more", moreIcon, 20, 14, d.tx.FlowMore(), d.tones.Secondary).Margin(-2, -3)
					d.menu(c, more, menu, r.name, func() []menuItem { return d.flowItems(t) })
				} else if r.used > 0 {
					d.line(c, d.ago(r.used), kit.FontCaption, kit.WeightRegular, d.side.Meta).FontFeatures("tnum").Shrink(0)
				}
			})
			about, tone := d.aboutNow(r)
			d.line(c, about, kit.FontCaption, kit.WeightRegular, tone).MinWidth(0)
		})
	}).OnClick(func() { ctl.ShowWorkflow(sid, id) })
	d.rowMenu(c, row, menu, r.name, func() []menuItem { return d.flowItems(t) })
	if ctl.rightMenu == menu && !on {
		row.Background(d.p.Hover)
	}
}

// flowTag says that a Workflow comes with Kong, or which computer keeps it.
func (d *pen) flowTag(c *ui.Context, r flowRow) {
	switch {
	case r.t.BuiltIn:
		ui.Row(c.Key("tag")).Padding(1, 5).Radius(4).Background(d.p.Text.Alpha(.055)).Shrink(0).Children(func() {
			d.line(c, d.tx.FlowListBuiltIn(), kit.FontMicro, kit.WeightMedium, d.side.Meta)
		})
	case r.host != "":
		d.line(c, r.host, kit.FontCaption, kit.WeightRegular, d.side.Meta).Shrink(1).MinWidth(0)
	}
}

// aboutNow is the second line of a Workflow: what it does, or what the user
// changed on its canvas and has not said yet where that counts.
func (d *pen) aboutNow(r flowRow) (string, ui.Color) {
	if b := d.ctl.changedBoard(shown{server: r.t.ServerID, template: r.t.ID}); b != nil {
		return d.tx.FlowPlaceLater(b.ed.what), d.st.Pending
	}
	return r.about, d.side.Meta
}

// runName is what a run is called in the list: what it belongs to, or its
// own name. A Bot has many runs, and each says itself what it is for.
func (d *pen) runName(e *agentchat.FlowEntry) string {
	if e.Owner.Title != "" && e.Owner.Kind != agentproto.FlowOwnerBot {
		return e.Owner.Title
	}
	return say(d.tx, e.Name)
}

// runWords say in a line where a run stands.
func (d *pen) runWords(e *agentchat.FlowEntry) (words string, tone ui.Color) {
	tx, tone := d.tx, d.side.Meta
	at := ""
	if len(e.At) > 0 {
		at = say(tx, e.At[0])
	}
	switch e.State {
	case agentproto.FlowWaiting:
		tone = d.st.Pending
		if at != "" {
			return tx.FlowRunAsksAt(at), tone
		}
		return tx.FlowRunAsks(), tone
	case agentproto.FlowPaused:
		return tx.FlowRunPaused(), tone
	case agentproto.FlowOver:
		if e.EndedHow == agentproto.FlowStopped {
			return tx.FlowRunStopped(), tone
		}
		return tx.FlowRunEnded(), tone
	}
	switch {
	case at != "" && e.Round > 1:
		return tx.FlowRunAtRound(at, e.Round), tone
	case at != "":
		return at, tone
	}
	return tx.FlowRunRunning(), tone
}

// templateName is the name of the Workflow a run was started from, "" when
// the run has its own nodes.
func (d *pen) templateName(e *agentchat.FlowEntry) string {
	if e.Template == "" {
		return ""
	}
	if t, _, ok := d.ctl.flows().TemplateOf(e); ok {
		return say(d.tx, t.Name)
	}
	return ""
}

// runMark is the small mark of where a run stands.
func (d *pen) runMark(c *ui.Context, e *agentchat.FlowEntry) {
	ui.Box(c.Key("mark")).Size(16, 16).Center().Shrink(0).Children(func() {
		switch e.State {
		case agentproto.FlowWaiting:
			ui.Image(c, askMark).Size(15, 15).TextColor(d.st.Pending)
		case agentproto.FlowPaused:
			ui.Image(c, pauseMark).Size(14, 14).TextColor(d.p.Text.Alpha(.42))
		case agentproto.FlowOver:
			if e.EndedHow == agentproto.FlowStopped {
				ui.Image(c, endMark).Size(14, 14).TextColor(d.p.Text.Alpha(.42))
				return
			}
			ui.Image(c, doneMark).Size(14, 14).TextColor(d.p.Success)
		default:
			kit.RenderPixelOrbitSpinner(c, 11, d.th.Dark, kit.SidebarStatusSpritePalette(d.st.Running), d.still)
		}
	})
}
