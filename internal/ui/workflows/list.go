package workflows

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo/plugins/sfsymbols"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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
	// task names the task it counts for.
	task string
	// under says that it stands under the project it is of.
	under bool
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
		r := runRow{e: e, name: d.runName(e), flow: d.templateName(e), under: key.grouped}
		title := ""
		if ref, ok := e.Owner.ForTask(); ok {
			r.task, title = d.ctl.host.TaskNamed(ref)
		}
		p := named(e.ServerID, e.Project)
		if p != nil {
			r.project, p.last = p.name, max(p.last, e.StartedAtMs)
		}
		switch {
		case key.in != (place{}) && (p == nil || p.place != key.in):
		case key.of != (shown{}) && e.Template != key.of.template:
		case !found(key.find, r.name, r.project, r.flow, r.task, title):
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

// listLine is a line of the list as it shows: the head of a part, a run, a
// Workflow, or the way to the runs before them.
type listLine struct {
	key     string
	kind    lineKind
	head    lineHead
	run     runRow
	flow    flowRow
	earlier string
}

type lineKind int

const (
	lineOfHead lineKind = iota
	lineOfRun
	lineOfFlow
	lineOfEarlier
)

// lineHead heads a part of the list. A project's folds, and so does what counts
// for every project.
type lineHead struct {
	group, word, host string
	project, folds    bool
}

// lines are the lines that show, without those of a part that is folded.
func (d *pen) lines() []listLine {
	st, m := &d.ctl.list, d.listed()
	var out []listLine
	head := func(key, word string, at *placeName) (open bool) {
		h := lineHead{group: key, word: word, project: at != nil, folds: at != nil || st.flows}
		if at != nil {
			h.word, h.host = at.name, at.host
		}
		out = append(out, listLine{key: "h:" + key, head: h})
		return !h.folds || !st.shut[key]
	}
	for _, g := range m.runs {
		if !head(g.key, g.word, g.at) {
			continue
		}
		for _, r := range g.runs {
			out = append(out, listLine{key: "run-" + r.e.ID, kind: lineOfRun, run: r})
		}
	}
	if m.earlier > 0 {
		out = append(out, listLine{key: "earlier", kind: lineOfEarlier, earlier: d.tx.FlowListEarlier(m.earlier)})
	}
	for _, g := range m.flows {
		if !head(g.key, d.tx.FlowListAll(), g.at) {
			continue
		}
		for _, r := range g.rows {
			out = append(out, listLine{key: "tpl-" + r.t.ServerID + "-" + r.t.ID, kind: lineOfFlow, flow: r})
		}
	}
	return out
}

// rows are the lines of the list, or a word while there is none. How a run and a
// Workflow look, and what leads to earlier runs, is told by who shows them.
func (d *pen) rows(run func(now func() runRow), flow func(now func() flowRow), earlier func(word string)) {
	live.From(d.emptyWord, func(word string) {
		if word != "" {
			d.text(word, kit.FontLabel, kit.WeightRegular, d.side.Meta).Style(s.Margin(14, 10, 0, 10), s.LineHeight(1.5))
		}
	})
	type line struct {
		key  string
		kind lineKind
	}
	live.Each(d.lines, func(l listLine) line { return line{l.key, l.kind} }, func(at line, now func() listLine) {
		switch at.kind {
		case lineOfHead:
			live.From(func() lineHead { return now().head }, d.groupHead)
		case lineOfRun:
			run(func() runRow { return now().run })
		case lineOfFlow:
			flow(func() flowRow { return now().flow })
		case lineOfEarlier:
			live.From(func() string { return now().earlier }, earlier)
		}
	})
}

// emptyWord says why the list is empty, "" while it is not.
func (d *pen) emptyWord() string {
	st, m := &d.ctl.list, d.listed()
	switch {
	case len(m.runs)+len(m.flows) > 0:
		return ""
	case d.ctl.flows().Loading():
		return d.tx.FlowLoading()
	case st.flows || st.find != "" || st.in != (place{}) || st.of != (shown{}):
		return d.tx.FlowListNoFind()
	}
	return d.tx.FlowListNoRuns()
}

// list is the column beside the canvas.
func (d *pen) list(a PageArgs) {
	ui.Show(func() bool { return a.HeaderH() > 0 }, func() { // else the bar above has the title
		head := ui.Row().Style(wide, s.Height(a.HeaderH), live.Style(func() s.Attr { return s.Padding(0, 8, 0, a.Left()+14) }), s.Gap(6), middle, stays)
		if a.Drag {
			head.DragWindow()
		}
		head.Children(func() {
			if a.Lead != nil {
				a.Lead()
			}
			kit.WorkflowIcon.DrawView(15, d.tones.Secondary, sfsymbols.Medium, true).Style(stays)
			d.line(d.tx.FlowTitle(), kit.FontReading, kit.WeightMedium, d.p.Text).Style(s.Grow(1))
		})
		d.rule()
	})
	ui.Row().Style(wide, s.Padding(8, 8, 0, 8), s.Gap(4), middle, stays).Children(func() {
		d.searchField(28, kit.FontReading)
		d.filterButton(28)
		d.iconButton("start", kit.AgentSquarePenIcon, 28, 14, d.tx.FlowListStart(), d.tones.Secondary).OnClick(func() { d.ctl.Compose(d.tx) })
	})
	d.pills()
	d.only()
	ui.ScrollView().Style(wide, s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Column().Style(wide, s.Padding(0, 8, 12, 8), s.Gap(1)).Children(func() {
			d.rows(d.runRow, d.flowRow, func(word string) { d.earlier(word, 28, kit.FontCaption) })
		})
	})
}

// searchField is the field that searches the list.
func (d *pen) searchField(h, size float32) {
	st := &d.ctl.list
	find := live.Field(func() *string { return &st.find })
	box := ui.Row()
	box.Style(takesRest, s.Height(h), s.Radius(6), s.Padding(0, 7), s.Gap(7), middle, s.Background(d.p.Text.Alpha(.045)), s.BorderWidth(.5), s.BorderColor(d.p.Border.Alpha(.55)),
		s.When(func() bool { return !box.FocusWithin() }, kit.Hovered(s.Background(d.p.Text.Alpha(.075)))),
		s.When(box.FocusWithin, s.Background(d.p.Hover), s.BorderWidth(1), s.BorderColor(d.p.Accent.Alpha(.55)))).Children(func() {
		kit.AgentSearchIcon.StandardView(func() s.Color {
			if box.FocusWithin() {
				return d.p.Text
			}
			return d.side.Meta
		}).Style(stays)
		in := ui.TextInputBase(find).Placeholder(d.tx.FlowListSearch())
		in.OnTextKey(func(k ui.TextKey) bool {
			if k.Key != ui.KeyEscape || find.Peek() == "" {
				return false
			}
			find.Set("")
			return true
		})
		in.Label(d.tx.FlowListSearch()).Style(s.Grow(1), s.Height(s.Fill), s.MinWidth(0), s.FontSize(size), s.FontWeight(kit.WeightMedium), s.TextColor(d.p.Text), s.PlaceholderColor(d.side.Meta))
		ui.Show(func() bool { return find.Get() != "" }, func() {
			d.iconButton("clear", crossIcon, 18, 9, d.tx.FlowListClear(), d.side.Meta).KeepFocus().OnClick(func() { find.Set("") })
		})
	})
}

// filterButton picks the project whose runs and Workflows show.
func (d *pen) filterButton(size float32) {
	st := &d.ctl.list
	live.From(func() bool { return st.in != (place{}) }, func(part bool) {
		tone := d.tones.Secondary
		if part {
			tone = d.p.Accent
		}
		d.menu(d.iconButton("filter", kit.AgentListFilterIcon, size, 14, d.tx.FlowListFilter(), tone), "list-filter", d.tx.FlowListFilter(), func() []menuItem {
			items := []menuItem{{label: d.tx.FlowListAll(), icon: &kit.AgentFolderIcon, on: st.in == (place{}), run: func() { st.in = place{} }}, {line: true}}
			for _, p := range d.listed().places {
				items = append(items, menuItem{label: p.name, end: p.host, mono: p.name, on: st.in == p.place, run: func() { st.in = p.place }})
			}
			return items
		})
	})
}

// pills switch between the runs and the Workflows, with what belongs to each
// at the end.
func (d *pen) pills() {
	st := &d.ctl.list
	pill := func(key, word string, flows bool) ui.Element {
		on := live.Of(func() bool { return st.flows == flows })
		return ui.ButtonBase().Key(key).Style(s.Height(kit.TouchReach(22)), s.Padding(0, 8), s.Radius(6), s.Gap(4), middle, stays,
			s.When(func() bool { return !on() }, lit(s.Background(d.p.Text.Alpha(.04)))), s.When(on, s.Background(d.p.Text.Alpha(.07)))).
			KeepFocus().FocusRing(false).Label(word).AccessSelected(on).OnClick(func() { st.flows, st.turned = flows, true }).Children(func() {
			d.line(word, kit.FontLabel, kit.WeightRegular, d.side.Meta).Style(s.When(on, s.FontWeight(kit.WeightStrong), s.TextColor(d.p.Text)))
			if !flows {
				under := live.Of(func() int { return d.listed().under })
				ui.Show(func() bool { return under() > 0 }, func() {
					d.line(func() string { return strconv.Itoa(under()) }, kit.FontLabel, kit.WeightRegular, d.side.Meta).Style(digits)
				})
			}
		})
	}
	ui.Row().Style(wide, s.Padding(6, 8, 2, 8), s.Gap(4), middle, stays).Children(func() {
		pill("runs", d.tx.FlowListRuns(), false)
		pill("flows", d.tx.FlowListFlows(), true)
		ui.Spacer()
		live.From(func() [2]bool { return [2]bool{st.flows, st.grouped} }, func(now [2]bool) {
			switch flows, grouped := now[0], now[1]; {
			case flows:
				d.iconButton("new", kit.NewTabIcon, 24, 12, d.tx.FlowNew(), d.tones.Secondary).OnClick(func() { d.ctl.NewWorkflow(d.tx) })
			case grouped:
				d.iconButton("group", kit.AgentFolderIcon, 24, 13, d.tx.FlowListUngroup(), d.p.Accent).OnClick(func() { st.grouped = false })
			default:
				d.iconButton("group", kit.AgentFolderIcon, 24, 13, d.tx.FlowListGroup(), d.tones.Secondary).OnClick(func() { st.grouped = true })
			}
		})
	})
}

// only says that the list shows a part: one project, or the runs of one
// Workflow. A press shows all of it again.
func (d *pen) only() {
	st := &d.ctl.list
	chip := func(key, name string, run func()) {
		label := d.tx.FlowListOnly(name)
		ui.ButtonBase().Key(key).Style(s.Height(kit.TouchReach(22)), s.Padding(0, 6, 0, 8), s.Radius(6), s.Gap(5), middle, gives, s.Background(d.p.Accent.Alpha(.12)), lit(s.Background(d.p.Accent.Alpha(.18)))).
			KeepFocus().FocusRing(false).Label(label + " " + d.tx.FlowListShowAll()).Tooltip(d.tx.FlowListShowAll()).OnClick(run).Children(func() {
			d.line(label, kit.FontCaption, kit.WeightMedium, d.p.AccentOnContainer).Style(gives)
			crossIcon.DrawView(8, d.p.AccentOnContainer, sfsymbols.Medium, true).Style(stays)
		})
	}
	type part struct {
		project, flow       bool
		projectAt, flowName string
	}
	live.From(func() (now part) {
		places := d.listed().places
		if i := slices.IndexFunc(places, func(p placeName) bool { return p.place == st.in }); i >= 0 {
			now.project, now.projectAt = true, places[i].name
		}
		if t, ok := d.ctl.flows().Template(st.of.server, st.of.template); ok && !st.flows {
			now.flow, now.flowName = true, say(d.tx, t.Name)
		}
		return now
	}, func(now part) {
		if !now.project && !now.flow {
			return
		}
		ui.Row().Style(wide, s.Padding(2, 8, 2, 8), s.Gap(4), middle, stays).Children(func() {
			if now.project {
				chip("project", now.projectAt, func() { st.in = place{} })
			}
			if now.flow {
				chip("flow", now.flowName, func() { st.of = shown{} })
			}
		})
	})
}

// groupHead heads a part of the list.
func (d *pen) groupHead(h lineHead) {
	st := &d.ctl.list
	if !h.folds {
		ui.Row().Style(wide, s.Height(24), s.Margin(6, 0, 0, 0), s.Padding(0, 8), middle, stays).Children(func() {
			d.line(h.word, kit.FontCaption, kit.WeightMedium, d.side.Section).Style(s.Grow(1))
		})
		return
	}
	open := live.Of(func() bool { return !st.shut[h.group] })
	ui.ButtonBase().Style(wide, s.Height(kit.TouchReach(28)), s.Margin(6, 0, 0, 0), s.Padding(0, 8), s.Radius(6), s.Gap(6), s.Justify(s.Start), middle, stays, lit(s.Background(d.p.Text.Alpha(.035)))).
		KeepFocus().FocusRing(false).Label(h.word).Expanded(open).OnClick(func() {
		if st.shut == nil {
			st.shut = map[string]bool{}
		}
		st.shut[h.group] = !st.shut[h.group]
	}).Children(func() {
		if h.project {
			kit.RenderProjectMonogram(kit.ProjectMonogramOpts{Dark: d.th.Dark, P: d.p, Name: h.word, Size: 15, Radius: 4})
		} else {
			d.mark(15, 15, kit.AgentFolderIcon, 13, d.side.Meta)
		}
		d.line(h.word, kit.FontLabel, kit.WeightStrong, d.side.TitleRecede).Style(gives)
		d.line(h.host, kit.FontCaption, kit.WeightRegular, d.side.Meta).Style(takesRest)
		kit.RenderDisclosureChevron(16, .78, 0, d.side.Meta).Style(s.When(open, s.Rotate(90)))
	})
}

// row is a line of the list to press. The one the page shows stands out, on, and
// so does one that is held as if the pointer were on it.
func (d *pen) row(key string, h float32, on, held func() bool) ui.Element {
	picked := s.Of(s.Background(d.p.SurfaceRaised), s.Shadow(s.BoxShadow{Y: 1, Blur: 2, Color: s.RGBA(23, 25, 38, .08)}))
	switch {
	case d.th.Dark:
		picked = s.Background(d.p.Text.Alpha(.10))
	case d.nested: // the list lies on white there
		picked = s.Background(d.p.Text.Alpha(.06))
	}
	over := s.Background(d.p.Hover)
	return ui.ButtonBase().Key(key).Style(wide, s.Height(kit.TouchReach(h)), s.Padding(0, 9, 0, 10), s.Radius(8), s.Gap(8), s.Justify(s.Start), middle, stays,
		s.When(func() bool { return !on() }, kit.Hovered(over)), s.When(func() bool { return held() && !on() }, over), s.When(on, picked)).
		KeepFocus().FocusRing(false).AccessSelected(on)
}

// earlier leads to the runs before those that show.
func (d *pen) earlier(word string, h, size float32) {
	d.row("earlier", h, live.Just(false), live.Just(false)).Label(word).OnClick(func() { d.ctl.list.more++ }).Children(func() {
		d.line(word, size, kit.WeightRegular, d.side.Meta)
	})
}

// runRow is a run: what it is for and how long it goes on, then its project,
// its Workflow, the node it is at, and how far it has come.
func (d *pen) runRow(now func() runRow) {
	ctl := d.ctl
	live.From(func() [2]string { return [2]string{now().e.ID, now().name} }, func(at [2]string) {
		id, name := at[0], at[1]
		menu := "flow-run-" + id
		row := d.row("run-"+id, 44, live.Of(func() bool { return ctl.at.run == id }), live.Of(func() bool { return ctl.rightMenu == menu })).
			Label(name).OnClick(func() { ctl.ShowRun(id) }).Children(func() {
			ui.Column().Style(takesRest, s.Gap(3)).Children(func() {
				live.From(now, func(r runRow) {
					ui.Row().Style(wide, s.Gap(6), middle).Children(func() {
						d.line(name, kit.FontBody, kit.WeightMedium, d.p.Text).Style(s.Grow(1), s.MinWidth(0))
						d.runTime(r.e, kit.FontCaption)
					})
					ui.Row().Style(wide, s.Gap(5), middle).Children(func() { d.runMeta(r, kit.FontCaption) })
				})
			})
		})
		d.rowMenu(row, menu, name, func() []menuItem { return d.runItems(now().e) })
	})
}

// runTime says that a run waits for the user, how long it has gone on, or
// how long ago it ended.
func (d *pen) runTime(e *agentchat.FlowEntry, size float32) {
	word, tone, weight := d.age(cmp.Or(e.EndedAtMs, e.UpdatedAtMs)), d.side.Meta, kit.WeightRegular
	switch {
	case e.State == agentproto.FlowWaiting:
		word, tone, weight = d.tx.FlowListWaits, d.st.Pending, kit.WeightMedium
	case e.State == agentproto.FlowPaused:
		word = d.tx.FlowRunPaused
	case !e.Over():
		word, tone, weight = d.age(e.StartedAtMs), d.st.Running, kit.WeightMedium
	}
	d.line(word, size, s.Weight(weight), tone).Style(digits, stays)
}

// runMeta is the second line of a run.
func (d *pen) runMeta(r runRow, size float32) {
	var words []string
	add := func(s string) {
		if s != "" && s != r.name {
			words = append(words, s)
		}
	}
	switch {
	case r.project == "":
		add(r.e.Owner.Title)
	case !r.under:
		d.monogram(r.project, 12)
		add(r.project)
	}
	if r.task != "" {
		if r.project != "" && !r.under {
			d.line(r.project, size, kit.WeightRegular, d.side.Meta).Style(s.Shrink(1), s.MinWidth(20))
			words = nil
		}
		kit.TaskIcon.DrawView(10, d.side.Meta, sfsymbols.Medium, true).Style(stays)
		d.line(r.task, size, kit.WeightRegular, d.side.Meta).Style(digits, s.Shrink(1), s.MinWidth(28))
	} else {
		add(r.flow)
	}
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
	d.line(strings.Join(words, " · "), size, kit.WeightRegular, d.side.Meta).Style(takesRest)
	if !r.e.Over() {
		kit.FlowSteps(d.p, d.st, r.e.Steps)
	}
}

// runItems are what can be done with a run from the list.
func (d *pen) runItems(e *agentchat.FlowEntry) []menuItem {
	items := d.linkItems(e)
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
func (d *pen) flowRow(now func() flowRow) {
	ctl := d.ctl
	type named struct{ server, template, name string }
	live.From(func() named { r := now(); return named{r.t.ServerID, r.t.ID, r.name} }, func(at named) {
		name, menu := at.name, "flow-row:"+at.server+":"+at.template
		items := func() []menuItem { return d.flowItems(now().t) }
		on := live.Of(func() bool { return ctl.at.template == at.template && (now().t.BuiltIn || ctl.at.server == at.server) })
		row := d.row("tpl-"+at.server+"-"+at.template, 42, on, live.Of(func() bool { return ctl.rightMenu == menu })).
			Label(name).OnClick(func() { ctl.ShowWorkflow(at.server, at.template) })
		over, opened := kit.Over(row), live.Of(func() bool { return *d.slot() == menu || ctl.rightMenu == menu })
		row.Children(func() {
			ui.Column().Style(takesRest, s.Gap(2)).Children(func() {
				ui.Row().Style(wide, s.Height(16), s.Gap(6), middle).Children(func() {
					d.line(name, kit.FontBody, kit.WeightMedium, d.p.Text).Style(gives)
					live.From(now, d.flowTag)
					ui.Spacer()
					ui.Show(func() bool { return on() || over() || opened() }, func() {
						more := d.iconButton("more", moreIcon, 20, 14, d.tx.FlowMore(), d.tones.Secondary).Style(s.Margin(-2, -3))
						d.menu(more, menu, name, items)
					}, func() { d.flowUsed(now, kit.FontCaption) })
				})
				d.flowAbout(now, kit.FontCaption).Style(s.MinWidth(0))
			})
		})
		d.rowMenu(row, menu, name, items)
	})
}

// flowUsed says when a Workflow ran last.
func (d *pen) flowUsed(now func() flowRow, size float32) {
	live.From(func() int64 { return now().used }, func(ms int64) {
		if ms > 0 {
			d.line(d.age(ms), size, kit.WeightRegular, d.side.Meta).Style(digits, stays)
		}
	})
}

// flowAbout is the second line of a Workflow: what it does, or what the user
// changed on its canvas and has not said yet where that counts.
func (d *pen) flowAbout(now func() flowRow, size float32) ui.Element {
	changed := live.Of(func() string {
		t := now().t
		if b := d.ctl.changedBoard(shown{server: t.ServerID, template: t.ID}); b != nil {
			return d.tx.FlowPlaceLater(b.ed.what)
		}
		return ""
	})
	about := live.Of(func() string { return now().about })
	return d.line(func() string { return cmp.Or(changed(), about()) }, size, kit.WeightRegular, d.side.Meta).
		Style(s.When(func() bool { return changed() != "" }, s.TextColor(d.st.Pending)))
}

// flowTag says that a Workflow comes with Kong, or which computer keeps it.
func (d *pen) flowTag(r flowRow) {
	switch {
	case r.t.BuiltIn:
		ui.Row().Style(s.Padding(1, 5), s.Radius(4), s.Background(d.p.Text.Alpha(.055)), stays).Children(func() {
			d.line(d.tx.FlowListBuiltIn(), kit.FontMicro, kit.WeightMedium, d.side.Meta)
		})
	case r.host != "":
		d.line(r.host, kit.FontCaption, kit.WeightRegular, d.side.Meta).Style(gives)
	}
}

// runName is what a run is called in the list: what it belongs to, or its
// own name. A Bot has many runs, and each says itself what it is for.
func (d *pen) runName(e *agentchat.FlowEntry) string { return runName(d.tx, e) }

func runName(tx locales.Messages, e *agentchat.FlowEntry) string {
	if name := e.Called(); name != e.Name {
		return name
	}
	return say(tx, e.Name)
}

// runWords say in a line where a run stands.
func (d *pen) runWords(e *agentchat.FlowEntry) (words string, tone s.Color) {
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
func (d *pen) runMark(e *agentchat.FlowEntry) {
	ui.Box().Style(square(16, 16)).Children(func() {
		switch e.State {
		case agentproto.FlowWaiting:
			ui.Image(askMark).Style(s.Width(15), s.Height(15), s.TextColor(d.st.Pending))
		case agentproto.FlowPaused:
			ui.Image(pauseMark).Style(s.Width(14), s.Height(14), s.TextColor(d.p.Text.Alpha(.42)))
		case agentproto.FlowOver:
			if e.EndedHow == agentproto.FlowStopped {
				ui.Image(endMark).Style(s.Width(14), s.Height(14), s.TextColor(d.p.Text.Alpha(.42)))
				return
			}
			ui.Image(doneMark).Style(s.Width(14), s.Height(14), s.TextColor(d.p.Success))
		default:
			kit.RenderPixelOrbitSpinner(11, d.th.Dark, kit.SidebarStatusSpritePalette(d.st.Running), d.still)
		}
	})
}
