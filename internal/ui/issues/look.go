package issues

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// How open tasks are grouped, how they are ordered in a group, and what a row
// shows. The empty value is the default.
const (
	groupByActivity = ""
	groupByStage    = "stage"
	groupByProject  = "project"
	groupByDevice   = "device"
	groupByNothing  = "none"

	orderByMovement = ""
	orderByCreated  = "created"
	orderByPriority = "priority"

	partNumber   = "number"
	partStanding = "standing"
	partRequest  = "request"
	partStage    = "stage"
	partProject  = "project"
	partAgent    = "agent"
	partTime     = "time"
	partPriority = "priority"
	partLabels   = "labels"
)

var (
	groupings = []string{groupByActivity, groupByStage, groupByProject, groupByDevice, groupByNothing}
	orders    = []string{orderByMovement, orderByCreated, orderByPriority}
	rowParts  = []string{partNumber, partStanding, partRequest, partStage, partProject, partAgent, partTime, partPriority, partLabels}
)

// shows reports whether a row shows a part. Priority and labels are off until
// the user turns them on.
func (ctl *Controller) shows(part string) bool {
	if on, chosen := ctl.prefs().Parts[part]; chosen {
		return on
	}
	return part != partPriority && part != partLabels
}

// actGone marks a deleted task that can still be restored, where the others
// have what they are doing or how they ended.
const actGone = "deleted"

// endings are how tasks are over, in the order of the Closed tab.
var endings = []string{agentproto.IssueCompleted, agentproto.IssueNotPlanned, agentproto.IssueDuplicate, actGone}

// task is a task with what a line says about it right now.
type task struct {
	*agentchat.IssueEntry
	// act is what it is doing, or how it ended.
	act string
	now agentproto.IssueNow
	// request is the pull or merge request to show, and agents the engines of
	// the chats that work on it.
	request *agentproto.ResourceLink
	agents  []string
	// movedMs is when something last happened to it, and for one at work since
	// when the agent has been at it.
	movedMs int64
	// run is the run of a Workflow that works on it now, or nil.
	run *agentchat.FlowEntry
}

func (t *task) over() bool { return !t.Open() }

// look is every task as it stands, kept while nothing changes.
type look struct {
	valid     bool
	rev, host uint64
	minute    int64
	tx        locales.Messages
	all       []*task
	byID      map[string]*task
}

// tasks lists every task, with those closed and those deleted a short while ago.
func (ctl *Controller) tasks(tx locales.Messages) []*task {
	st := ctl.issues()
	l := look{valid: true, rev: st.Rev(), host: ctl.host.Rev(), minute: ctl.now().Unix() / 60, tx: tx}
	if o := &ctl.look; o.valid && o.rev == l.rev && o.host == l.host && o.minute == l.minute && o.tx == tx {
		return o.all
	}
	l.byID = map[string]*task{}
	under := ctl.underWay()
	for _, e := range st.All() {
		t := ctl.task(e)
		if runs := under[e.ID]; len(runs) > 0 && !t.over() {
			t.run = runs[0]
		}
		l.all = append(l.all, t)
		l.byID[e.ID] = t
	}
	ctl.look = l
	return l.all
}

// known is a task as it stands, nil for one that nobody here knows.
func (ctl *Controller) known(tx locales.Messages, id string) *task {
	ctl.tasks(tx)
	return ctl.look.byID[id]
}

// find is a task as it stands, also one that the lists leave out.
func (ctl *Controller) find(tx locales.Messages, id string) *task {
	if t := ctl.known(tx, id); t != nil {
		return t
	}
	if e, ok := ctl.issues().Get(id); ok {
		return ctl.task(e)
	}
	return nil
}

// task works out what a task is doing.
func (ctl *Controller) task(e *agentchat.IssueEntry) *task {
	st := ctl.issues()
	t := &task{IssueEntry: e, movedMs: e.UpdatedAtMs}
	switch {
	case e.DeletedAtMs != 0:
		t.act = actGone
	case e.State == agentproto.IssueClosedState:
		t.act = e.ClosedAs
	default:
		t.now = st.Now(e)
		t.act = t.now.Activity
	}
	for _, l := range e.Links {
		if seen, ok := st.Live(l.Resource); ok {
			l.ResourceSeen = seen
		}
		if sess, ok := ctl.host.Chat(l.Device, l.ID); ok && l.Kind == agentproto.ResourceSession && l.Current() && !t.over() {
			t.movedMs = max(t.movedMs, sess.UpdatedAt)
		}
		switch {
		case l.Kind == agentproto.ResourceRequest && l.Counts():
			if t.request == nil || requestWeight(l) > requestWeight(*t.request) {
				t.request = &l
			}
		case l.Kind == agentproto.ResourceSession && l.Relation == agentproto.RelationWorksOn && l.Current() && l.Agent != "":
			t.agents = append(t.agents, l.Agent)
		}
	}
	if t.act == agentproto.IssueWorking && t.now.Link != nil {
		if sess, ok := ctl.host.Chat(t.now.Link.Device, t.now.Link.ID); ok && sess.TurnStartedAt != nil {
			t.movedMs = *sess.TurnStartedAt
		}
	}
	return t
}

// requestWeight orders a task's requests by how much they say about it: the
// ones still open first.
func requestWeight(l agentproto.ResourceLink) int {
	switch l.State {
	case agentproto.SeenOpen:
		return 3
	case agentproto.SeenDraft:
		return 2
	case agentproto.SeenMerged:
		return 1
	}
	return 0
}

// stagesOf are the stages a task can have: its project's, or the usual ones.
func (ctl *Controller) stagesOf(p *agentproto.IssueProject) []string {
	if p != nil {
		for _, own := range ctl.host.Projects() {
			if len(own.Stages) > 0 && own.SameAs(p) {
				return own.Stages
			}
		}
	}
	return agentproto.DefaultIssueStages
}

// tab is one of the three views of the page.
type tab int

const (
	tabOpen tab = iota
	tabAll
	tabClosed
)

// The properties the list can be filtered by, in the order of the menu.
const (
	propActivity = "activity"
	propStage    = "stage"
	propProject  = "project"
	propDevice   = "device"
	propAgent    = "agent"
	propPriority = "priority"
	propLabel    = "label"
	propRequest  = "request"
)

var filterProps = []string{propActivity, propStage, propProject, propDevice, propAgent, propPriority, propLabel, propRequest}

// projectKey is the same for one project on all devices that have it.
func projectKey(p *agentproto.IssueProject) string {
	switch {
	case p == nil:
		return ""
	case p.Repo != "":
		return p.Repo
	}
	return p.Device + "/" + p.ID
}

// values are what a task has of a property; "" stands for having none.
func (t *task) values(prop string) []string {
	or := func(all []string) []string {
		if len(all) == 0 {
			return []string{""}
		}
		return all
	}
	switch prop {
	case propActivity:
		if t.over() {
			return nil
		}
		return []string{t.act}
	case propStage:
		return []string{t.Stage}
	case propProject:
		return []string{projectKey(t.Project)}
	case propDevice:
		return []string{t.Home}
	case propAgent:
		return or(slices.Compact(slices.Sorted(slices.Values(t.agents))))
	case propPriority:
		return []string{t.Priority}
	case propLabel:
		var all []string
		for _, l := range t.Labels {
			all = append(all, strings.ToLower(l))
		}
		return or(all)
	case propRequest:
		if t.request == nil {
			return []string{""}
		}
		return []string{t.request.State}
	}
	return nil
}

// fits reports whether a task has one of the values each filter asks for,
// leaving out the filter of one property.
func (t *task) fits(filters map[string][]string, but string) bool {
	for prop, want := range filters {
		if prop == but || len(want) == 0 {
			continue
		}
		if !slices.ContainsFunc(t.values(prop), func(v string) bool { return slices.Contains(want, v) }) {
			return false
		}
	}
	return true
}

// inTab reports whether a tab shows a task. A deleted one is in Closed alone.
func (t *task) inTab(at tab) bool {
	switch at {
	case tabOpen:
		return !t.over()
	case tabClosed:
		return t.over()
	}
	return t.act != actGone
}

// group is a band of the list, or a column of the board, with its tasks.
type group struct {
	id string
	// act is what the band's mark shows, and stage the stage of all its tasks.
	act, stage string
	label      string
	tasks      []*task
	// more counts the tasks that are not shown yet.
	more int
	// add makes a new task that belongs to this group.
	add *agentproto.IssueOpen
}

func (g *group) count() int { return len(g.tasks) + g.more }

// The Closed tab starts with the newest of each group and shows more on a press.
const (
	closedAtFirst = 10
	closedStep    = 50
)

// shown is what the page shows: the tasks of a tab that fit the filters and the
// search, in groups.
type shown struct {
	groups []*group
	// found has the sentence a search found, by task, and is nil without one;
	// asking says that a computer still looks.
	found  map[string]string
	asking bool
}

// count is how many tasks show.
func (s shown) count() int {
	n := 0
	for _, g := range s.groups {
		n += g.count()
	}
	return n
}

// tasks lists the tasks in the order they show.
func (s shown) tasks() []*task {
	var out []*task
	for _, g := range s.groups {
		out = append(out, g.tasks...)
	}
	return out
}

// shown works out what a tab shows.
func (ctl *Controller) shown(tx locales.Messages, at tab, search string) shown {
	pr := ctl.prefs()
	var out shown
	if strings.TrimSpace(search) != "" {
		out.found, out.asking = ctl.issues().Search(search)
	}
	var open, over []*task
	for _, t := range ctl.tasks(tx) {
		if !t.fits(pr.Filters, "") {
			continue
		}
		if out.found != nil {
			// A search looks through the tasks that are over as well.
			if _, hit := out.found[t.ID]; !hit || t.act == actGone {
				continue
			}
		} else if !t.inTab(at) {
			continue
		}
		if t.over() {
			over = append(over, t)
		} else {
			open = append(open, t)
		}
	}
	ctl.order(open)
	if at != tabClosed || len(open) > 0 {
		out.groups = ctl.openGroups(tx, open)
	}
	slices.SortStableFunc(over, func(a, b *task) int { return cmp.Compare(endedMs(b), endedMs(a)) })
	if out.found != nil {
		if len(over) > 0 {
			out.groups = append(out.groups, &group{id: "closed", act: agentproto.IssueCompleted, label: tx.IssuesClosed(), tasks: over})
		}
		return out
	}
	for _, end := range endings {
		g := &group{id: end, act: end, label: endingLabel(tx, end)}
		for _, t := range over {
			if t.act == end {
				g.tasks = append(g.tasks, t)
			}
		}
		if limit := max(closedAtFirst, ctl.list.limit[end]); len(g.tasks) > limit {
			g.more = len(g.tasks) - limit
			g.tasks = g.tasks[:limit]
		}
		if len(g.tasks) > 0 {
			out.groups = append(out.groups, g)
		}
	}
	return out
}

func endedMs(t *task) int64 {
	if t.act == actGone {
		return t.DeletedAtMs
	}
	return t.ClosedAtMs
}

// order sorts the tasks of a list; groups keep the order.
func (ctl *Controller) order(all []*task) {
	by := func(a, b *task) int { return cmp.Compare(b.movedMs, a.movedMs) }
	switch ctl.prefs().Order {
	case orderByCreated:
		by = func(a, b *task) int { return cmp.Compare(b.CreatedAtMs, a.CreatedAtMs) }
	case orderByPriority:
		moved := by
		by = func(a, b *task) int {
			return cmp.Or(cmp.Compare(priorityRank(a.Priority), priorityRank(b.Priority)), moved(a, b))
		}
	}
	slices.SortStableFunc(all, func(a, b *task) int { return cmp.Or(by(a, b), cmp.Compare(a.ID, b.ID)) })
}

func priorityRank(p string) int { return slices.Index(agentproto.IssuePriorities, p) }

// openGroups puts open tasks into the groups the user chose. A group without
// tasks shows only on request.
func (ctl *Controller) openGroups(tx locales.Messages, open []*task) []*group {
	pr := ctl.prefs()
	var groups []*group
	byID := map[string]*group{}
	add := func(g *group) *group {
		if byID[g.id] == nil {
			byID[g.id] = g
			groups = append(groups, g)
		}
		return byID[g.id]
	}
	switch pr.Group {
	case groupByNothing:
		if len(open) == 0 {
			return nil
		}
		return []*group{{id: groupByNothing, tasks: open}}
	case groupByStage:
		for _, s := range ctl.stagesShown(open) {
			add(&group{id: "stage:" + s, stage: s, label: stageLabel(tx, s), add: &agentproto.IssueOpen{Stage: s}})
		}
		for _, t := range open {
			g := byID["stage:"+t.Stage]
			g.tasks = append(g.tasks, t)
		}
	case groupByProject:
		for _, t := range open {
			label := tx.IssuesNoProject()
			if t.Project != nil {
				label = t.Project.Name
			}
			g := add(&group{id: "project:" + projectKey(t.Project), label: label, add: &agentproto.IssueOpen{Project: cmp.Or(t.Project, &agentproto.IssueProject{})}})
			g.tasks = append(g.tasks, t)
		}
		slices.SortStableFunc(groups, func(a, b *group) int {
			// The tasks without a project come last.
			return cmp.Or(cmp.Compare(kit.BoolToFloat(a.id == "project:"), kit.BoolToFloat(b.id == "project:")), strings.Compare(a.label, b.label))
		})
	case groupByDevice:
		for _, d := range ctl.host.Devices() {
			add(&group{id: "device:" + d.Host, label: d.Label})
		}
		for _, t := range open {
			g := add(&group{id: "device:" + t.Home, label: ctl.host.DeviceLabel(t.Home)})
			g.tasks = append(g.tasks, t)
		}
	default:
		for _, act := range agentproto.IssueActivities {
			g := add(&group{id: act, act: act, label: activityLabel(tx, act)})
			if act == agentproto.IssueNotStarted {
				g.add = &agentproto.IssueOpen{}
			}
		}
		for _, t := range open {
			byID[t.act].tasks = append(byID[t.act].tasks, t)
		}
	}
	if !pr.ShowEmpty {
		groups = slices.DeleteFunc(groups, func(g *group) bool { return len(g.tasks) == 0 })
	}
	return groups
}

// stagesShown are the stages of some tasks in order: none first, then those of
// their projects, each name once, and last what a task kept from a list that
// changed.
func (ctl *Controller) stagesShown(all []*task) []string {
	out := []string{""}
	add := func(names ...string) {
		for _, n := range names {
			if !slices.Contains(out, n) {
				out = append(out, n)
			}
		}
	}
	projects := map[string]bool{}
	for _, t := range all {
		if key := projectKey(t.Project); !projects[key] {
			projects[key] = true
			add(ctl.stagesOf(t.Project)...)
		}
	}
	if len(all) == 0 {
		add(agentproto.DefaultIssueStages...)
	}
	for _, t := range all {
		add(t.Stage)
	}
	return out
}

// columns puts the tasks of the board into its columns, one for each stage.
func (ctl *Controller) columns(tx locales.Messages, all []*task) []*group {
	var out []*group
	for _, s := range ctl.stagesShown(all) {
		g := &group{id: "stage:" + s, stage: s, label: stageLabel(tx, s), add: &agentproto.IssueOpen{Stage: s}}
		for _, t := range all {
			if t.Stage == s {
				g.tasks = append(g.tasks, t)
			}
		}
		out = append(out, g)
	}
	return out
}

// daysLeft is how many days a deleted task can still be restored.
func daysLeft(t *task, now time.Time) int {
	end := time.UnixMilli(t.DeletedAtMs).AddDate(0, 0, agentproto.IssueRestoreDays)
	return max(0, int((end.Sub(now)+24*time.Hour-1)/(24*time.Hour)))
}
