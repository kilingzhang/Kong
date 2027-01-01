package settings

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// The list has the scheduled tasks of every computer that shows, in groups by
// what comes next for them. Pressing one opens it in the editor; what else can
// be done to it is in its menu.

// scheduleGroup is what comes next for a task, in the order of the list.
type scheduleGroup int

const (
	scheduleFailed    scheduleGroup = iota // its last run failed
	scheduleRunning                        // it runs now
	scheduleNext                           // it has a time
	scheduleOnRequest                      // its webhook waits for a request
	schedulePaused
	scheduleOver // its only time has passed
	scheduleGroups
)

func scheduleGroupOf(task agentproto.ScheduledTask, now time.Time) scheduleGroup {
	over := kit.ScheduledTaskOver(task, now)
	switch {
	case task.LastRunStatus == agentproto.ScheduledRunStatusRunning:
		return scheduleRunning
	case task.LastRunStatus == agentproto.ScheduledRunStatusFailed && (task.Enabled || over):
		return scheduleFailed
	case over:
		return scheduleOver
	case !task.Enabled:
		return schedulePaused
	case task.Schedule.Type == agentproto.ScheduleTypeWebhook:
		return scheduleOnRequest
	}
	return scheduleNext
}

// listedTask is a task in the list, with the computer that keeps it and the time
// zone there.
type listedTask struct {
	agentproto.ScheduledTask
	sid, timeZone string
}

func (t listedTask) key() string { return t.sid + ":" + t.ID }

// scheduleList is what the list shows.
type scheduleList struct {
	shown    []string // the computers
	projects []agentproto.Project
	// filter is the project it is narrowed down to, if any.
	filter string
	groups [scheduleGroups][]listedTask
	notes  []scheduleNote
	// empty is set when none of the computers has a task, and all of them said so.
	empty bool
}

// scheduleNote says something about a computer above the tasks.
type scheduleNote struct {
	key, text       string
	failed, loading bool
}

// scheduleList puts the list together from what the app has.
func (s *Controller) scheduleList(tx locales.Messages, now time.Time) scheduleList {
	l := scheduleList{shown: s.scheduledTasksShown(), filter: s.SchedTasks.FilterProjectID}
	reachable := s.host.ScheduledTasksServerIDs()
	var all []listedTask
	loading := false
	for _, sid := range l.shown {
		list := s.host.ScheduledTasksSnapshot(sid)
		name := ""
		if len(l.shown) > 1 {
			name = s.SettingsTargetLabel(tx, sid) + " · "
		}
		switch {
		case !slices.Contains(reachable, sid):
			l.notes = append(l.notes, scheduleNote{key: sid, text: tx.SchedTaskAwayFmt(s.SettingsTargetLabel(tx, sid))})
		case list.Err != "":
			l.notes = append(l.notes, scheduleNote{key: sid, text: name + list.Err, failed: true})
		case !list.Loaded:
			loading = true
			l.notes = append(l.notes, scheduleNote{key: sid, text: name + tx.SchedTaskLoading(), loading: true})
		}
		for _, task := range list.Tasks {
			all = append(all, listedTask{task, sid, list.TimeZone})
		}
	}
	l.empty = len(all) == 0 && len(l.notes) == 0
	for _, t := range all {
		id := s.scheduleProjectID(t)
		if slices.ContainsFunc(l.projects, func(proj agentproto.Project) bool { return proj.ID == id }) {
			continue
		}
		if proj, ok := s.host.FindProject(id); ok {
			proj.ID = id
			l.projects = append(l.projects, proj)
		}
	}
	if !loading && !slices.ContainsFunc(l.projects, func(proj agentproto.Project) bool { return proj.ID == l.filter }) {
		l.filter = ""
	}
	for _, t := range all {
		if l.filter == "" || s.scheduleProjectID(t) == l.filter {
			g := scheduleGroupOf(t.ScheduledTask, now)
			l.groups[g] = append(l.groups[g], t)
		}
	}
	for g := range l.groups {
		slices.SortStableFunc(l.groups[g], func(a, b listedTask) int {
			if scheduleGroup(g) == scheduleNext {
				return scheduleMoment(a.NextRunAt).Compare(scheduleMoment(b.NextRunAt))
			}
			return scheduleMoment(b.LastRunAt).Compare(scheduleMoment(a.LastRunAt))
		})
	}
	return l
}

// followSchedules reads the lists that show and are not here yet, and opens the
// task that waited for its list.
func (s *Controller) followSchedules(l scheduleList) {
	for _, sid := range l.shown {
		if list := s.host.ScheduledTasksSnapshot(sid); !list.Loaded && !list.Loading && list.Err == "" {
			s.host.RefreshScheduledTasksAsync(sid)
		}
	}
	s.SchedTasks.FilterProjectID = l.filter
	s.openAwaitedScheduledTask()
}

// scheduleMoment is a time to sort by. A task without one comes last among those
// that wait for theirs.
func scheduleMoment(iso string) time.Time {
	at, _ := agentproto.ParseScheduledISO(iso)
	return at
}

func (s *Controller) scheduleProjectID(t listedTask) string {
	return s.host.ScheduledTaskEntityID(t.sid, t.ProjectHost, t.ProjectID)
}

// schedulePen draws the list, and the windows over it.
type schedulePen struct {
	s                   *Controller
	p                   kit.Palette
	tx                  locales.Messages
	secondary, tertiary style.Color
	// now goes on by the minute.
	now func() time.Time
	// list is what shows. A window has none.
	list func() scheduleList
	scheduleColumns
	// inset is the room beside the rows.
	inset float32
}

// scheduleColumns are the widths of what stands beside a task's name. Without
// them everything stands under it, and without project only that does.
type scheduleColumns struct{ project, last, next float32 }

func scheduleColumnsFor(width float32) scheduleColumns {
	switch {
	case width >= 1040:
		return scheduleColumns{project: 168, last: 212, next: 148}
	case width >= 640:
		return scheduleColumns{last: 168, next: 124}
	}
	return scheduleColumns{}
}

func (s *Controller) schedulePen(p kit.Palette) *schedulePen {
	d := &schedulePen{s: s, p: p, tx: s.host.Tx(), inset: 16}
	d.secondary, d.tertiary = s.host.AgentChatTones(kit.Theme(), p)
	return d
}

// listPen is the pen of the list, which it keeps up to date.
func (s *Controller) listPen(p kit.Palette) *schedulePen {
	d := s.schedulePen(p)
	d.now = scheduleClock(s.scheduleNear)
	d.list = live.Memo(func() scheduleList { return s.scheduleList(d.tx, d.now()) })
	live.Sync(func() { s.followSchedules(d.list()) })
	return d
}

// scheduleNear reports whether a task that shows has a time that reads
// differently by the minute.
func (s *Controller) scheduleNear(now time.Time) bool {
	for _, sid := range s.scheduledTasksShown() {
		for _, t := range s.host.ScheduledTasksSnapshot(sid).Tasks {
			for _, iso := range []string{t.NextRunAt, t.LastRunAt} {
				if at, ok := agentproto.ParseScheduledISO(iso); ok && at.Sub(now).Abs() < time.Hour+time.Minute {
					return true
				}
			}
		}
	}
	return false
}

// scheduleClock tells the time as it was when the minute began, or the hour
// while there is nothing near.
func scheduleClock(near func(now time.Time) bool) func() time.Time {
	c := ui.Current()
	now := ui.NewSignal(ui.Untrack(c.Now))
	live.Sync(func() {
		at, step := c.Now(), time.Hour
		if near(at) {
			step = time.Minute
		}
		if !at.Truncate(time.Minute).Equal(now.Peek().Truncate(time.Minute)) {
			now.Set(at)
		}
		live.Again(at.Truncate(step).Add(step).Sub(at))
	})
	return now.Get
}

func (d *schedulePen) text[V ui.StringValue](text V, size float32, weight int, tone style.Color) ui.Element {
	return ui.Text(text).Style(style.FontSize(size), style.FontWeight(style.Weight(weight)), style.TextColor(tone), style.SingleLine(true))
}

// toolbar has what shows on the left and what can be done on the right.
func (d *schedulePen) toolbar() ui.Element {
	s, st := d.s, &d.s.SchedTasks
	return ui.Row().Key("sched-tasks-toolbar").Style(style.Width(style.Fill), style.Height(max(42, kit.TouchReach(26)+12)), style.Gap(4), style.NoShrink(true)).Children(func() {
		d.computerFilter()
		live.Show(func() bool { return len(d.list().projects) > 1 }, func() {
			d.filter("sched-tasks-project-filter", kit.AgentFolderIcon, d.tx.SchedTaskFieldProject(), func() []kit.SelectOption {
				options := []kit.SelectOption{{Label: d.tx.SchedTaskAllProjects()}}
				for _, proj := range d.list().projects {
					options = append(options, kit.SelectOption{Value: proj.ID, Label: kit.ProjectDisplayName(d.tx, proj)})
				}
				return options
			}, func() string { return d.list().filter }, func(id string) { st.FilterProjectID = id })
		})
		ui.Spacer()
		d.iconButton("sched-tasks-refresh", kit.RefreshIcon, d.tx.SchedTaskRefreshAction()).OnClick(func() {
			st.rowErr = nil
			s.rereadScheduledTasks()
		})
		live.Show(func() bool { return !d.list().empty }, func() {
			d.newButton("sched-tasks-new", 26, kit.FontLabel).Style(style.MarginLeft(4))
		})
	})
}

func (d *schedulePen) newButton(key string, h, font float32) ui.Element {
	return kit.PageSolidButton(key, d.p, d.tx.SchedTaskNewAction(), h, font, true).OnClick(d.s.newScheduledTask)
}

func (d *schedulePen) iconButton(key string, ic kit.IconRef, label string) ui.Element {
	return kit.PageIconButton(key, d.p, kit.PageIcon{Icon: ic, Size: 26, Tone: d.secondary}, label)
}

// filter is a button that says what the list is narrowed down to, with a menu to
// change it. The first of options is all of it.
func (d *schedulePen) filter(key string, ic kit.IconRef, name string, options func() []kit.SelectOption, picked func() string, pick func(string)) {
	narrowed := live.Of(func() bool { return picked() != "" })
	label := live.Of(func() string {
		all, at := options(), picked()
		if i := slices.IndexFunc(all, func(o kit.SelectOption) bool { return o.Value == at }); i > 0 {
			return all[i].Label
		}
		return all[0].Label
	})
	tone := func() style.Color {
		if narrowed() {
			return d.p.Text
		}
		return d.secondary
	}
	b := kit.PageGhostButton(key, d.p, name, func() {
		ic.StandardView(tone).Style(style.NoShrink(true))
		d.text(label, kit.FontLabel, kit.WeightMedium, d.secondary).Style(style.TextColor(tone), style.MaxWidth(150), style.Shrink(1), style.MinWidth(0))
		kit.WSChevronDownIcon.DrawView(8, d.tertiary, sfsymbols.Bold, true).Style(style.NoShrink(true))
	}).Label(func() string { return name + ": " + label() }).Style(style.Shrink(1), style.MinWidth(0), style.When(narrowed, style.Background(d.p.Text.Alpha(.065))))
	d.s.host.AttachAdaptiveMenuButtonLazy(d.p, b, key+"-menu", name, func() []kit.ActionSheetItem {
		all, at := options(), picked()
		items := make([]kit.ActionSheetItem, len(all))
		for i, o := range all {
			items[i] = kit.ActionSheetItem{Label: o.Label, Checked: o.Value == at, Run: func() { pick(o.Value) }}
		}
		return items
	})
}

// columnNames says what the columns are.
func (d *schedulePen) columnNames() {
	if d.last == 0 {
		return
	}
	name := func(text string, size style.Attr) {
		d.text(text, kit.FontCaption, kit.WeightMedium, d.tertiary).Style(size)
	}
	wide := func(w float32) style.Attr { return style.Of(style.Width(w), style.NoShrink(true)) }
	ui.Row().Key("sched-tasks-columns").Style(style.Width(style.Fill), style.Height(28), style.Padding(0, d.inset+8, 0, d.inset), style.Gap(scheduleGap), style.NoShrink(true)).Children(func() {
		ui.Box().Style(wide(scheduleMark))
		name(d.tx.SchedTaskFieldName(), style.Of(style.Grow(1), style.MinWidth(0)))
		if d.project > 0 {
			name(d.tx.IssueProject(), wide(d.project))
		}
		name(d.tx.SchedTaskColumnLast(), wide(d.last))
		name(d.tx.SchedTaskColumnNext(), wide(d.next))
		ui.Box().Style(wide(scheduleActionsWidth()))
	})
}

const (
	scheduleGap  = 12 // between the parts of a row
	scheduleMark = 20 // the width of a row's mark
)

func (d *schedulePen) groupName(g scheduleGroup) string {
	switch g {
	case scheduleFailed:
		return d.tx.SchedTaskGroupFailed()
	case scheduleRunning:
		return d.tx.SchedTaskRunStatusRunning()
	case scheduleOnRequest:
		return d.tx.SchedTaskGroupOnRequest()
	case schedulePaused:
		return d.tx.SchedTaskStatusPaused()
	case scheduleOver:
		return d.tx.SchedTaskStatusFinished()
	}
	return d.tx.SchedTaskGroupNext()
}

// mark is the box of the icon in front of a line.
func (d *schedulePen) mark(icon func()) ui.Element {
	return ui.Row().Style(style.Width(scheduleMark), style.Height(16), style.Justify(style.Center), style.NoShrink(true)).Children(icon)
}

// groupMark is the icon in front of a group's name.
func (d *schedulePen) groupMark(g scheduleGroup) {
	d.mark(func() {
		switch g {
		case scheduleFailed:
			kit.StatusErrorIcon.DrawView(13, d.p.Danger, sfsymbols.Medium, true)
		case scheduleRunning:
			d.spinner(12)
		case scheduleOnRequest:
			kit.AgentBoltIcon.DrawView(13, d.secondary, sfsymbols.Medium, true)
		case schedulePaused:
			kit.PauseIcon.DrawView(11, d.tertiary, sfsymbols.Medium, true)
		case scheduleOver:
			kit.CheckIcon.DrawView(11, d.tertiary, sfsymbols.Medium, true)
		default:
			kit.ClockIcon.DrawView(13, d.secondary, sfsymbols.Medium, true)
		}
	})
}

func (d *schedulePen) spinner(size float32) {
	kit.RenderPixelOrbitSpinner(size, kit.IsDark(), d.p, kit.MotionContextDisabled())
}

// band heads a group on the page.
func (d *schedulePen) band(g scheduleGroup) {
	ui.Row().Style(style.Width(style.Fill), style.Height(32), style.Padding(0, d.inset+8, 0, d.inset), style.Gap(scheduleGap), style.NoShrink(true), style.Background(d.p.Text.Alpha(.035))).Children(func() {
		d.groupMark(g)
		d.text(d.groupName(g), kit.FontLabel, kit.WeightStrong, d.p.Text)
		d.text(func() string { return strconv.Itoa(len(d.list().groups[g])) }, kit.FontLabel, kit.WeightRegular, d.tertiary).Style(style.FontFeatures("tnum"), style.MarginLeft(-4))
	})
}

// notes says what is wrong with a computer, or that its list is on its way.
func (d *schedulePen) notes() {
	live.Each(func() []scheduleNote { return d.list().notes }, func(n scheduleNote) string { return n.key }, func(_ string, note func() scheduleNote) {
		live.From(note, d.note)
	})
}

func (d *schedulePen) note(n scheduleNote) {
	row := ui.Row().Key("sched-tasks-note-"+n.key).Style(style.Width(style.Fill), style.Padding(9, d.inset+8, 9, d.inset), style.Gap(scheduleGap))
	if n.loading {
		kit.ShowLoadingLate(row)
	}
	row.Children(func() {
		tone := d.secondary
		if n.failed {
			tone = d.p.Danger
		}
		d.mark(func() {
			switch {
			case n.loading:
				d.spinner(12)
			case n.failed:
				kit.StatusErrorIcon.DrawView(13, tone, sfsymbols.Medium, true)
			default:
				kit.WSDeviceIcon.StandardView(d.tertiary)
			}
		})
		ui.Text(n.text).Style(style.FontSize(kit.FontLabel), style.TextColor(tone), style.Grow(1), style.MinWidth(0)).Selectable()
	})
}

// away names the computers that are not connected, for the list of all.
func (d *schedulePen) away() string {
	if d.s.schedulesInSettings() || d.s.SchedTasks.Computer != "" {
		return ""
	}
	names := d.s.host.ScheduledTasksAway()
	if len(names) == 0 {
		return ""
	}
	return d.tx.SchedTaskAwayFmt(strings.Join(names, d.tx.ListSeparator()))
}

// rows are the tasks of a group, with rule between them.
func (d *schedulePen) rows(g scheduleGroup, rule func()) {
	ruledBy(rule, func() []listedTask { return d.list().groups[g] }, listedTask.key, func(_ string, t func() listedTask) {
		live.From(func() scheduleRow { return d.read(t(), g, d.now()) }, d.row)
	})
}

// scheduleRow is a task as its row shows it.
type scheduleRow struct {
	listedTask
	group  scheduleGroup
	engine string
	// name is its title in plain words, when says when it runs, and asks what the
	// agent is asked.
	name, when, asks string
	// project has it, and place is where it is kept and runs. whole says that in
	// words.
	project, place, whole string
	last                  scheduleRan
	next                  scheduleRuns
	// flow is the run of a Workflow that it started last, if the app knows it,
	// and chat the one that it goes on in or started.
	flow            ScheduleFlowRun
	flows           bool
	chat, chatTitle string
	// problem is why the last thing the user did to it failed.
	problem string
	// over says that its only time has passed, and busy that something is being
	// done to it.
	over, busy bool
}

// scheduleRan is how the last run went. ago is empty for one that never was.
type scheduleRan struct {
	label, ago, at string
	tone, mark     style.Color
	icon           *kit.IconRef
	never, runs    bool
}

// scheduleRuns is when a task runs next, or why it does not.
type scheduleRuns struct {
	main, sub string
	tone      style.Color
}

func (d *schedulePen) read(t listedTask, g scheduleGroup, now time.Time) scheduleRow {
	s, st := d.s, &d.s.SchedTasks
	r := scheduleRow{listedTask: t, group: g, engine: t.Engine, name: cleanAgentLabel(t.Title), problem: strings.TrimSpace(st.rowErr[t.key()]), over: kit.ScheduledTaskOver(t.ScheduledTask, now), busy: st.BusyTaskKeys[t.key()]}
	r.asks = strings.Join(strings.Fields(cleanAgentLabel(t.Prompt)), " ")
	if t.LastRunFlow != "" {
		r.flow, r.flows = s.host.ScheduleFlowRun(kit.Theme(), d.p, t.LastRunFlow)
	}
	r.chat, r.chatTitle = s.scheduledTaskChat(d.tx, t)
	if r.chat != "" && t.SessionID != "" {
		if sess, ok := s.host.FindSessionAny(r.chat); ok && sess.EffectiveEngine() != "" {
			r.engine = sess.EffectiveEngine()
		}
	}
	if proj, ok := s.host.FindProject(s.scheduleProjectID(t)); ok {
		r.project = kit.ProjectDisplayName(d.tx, proj)
	}
	r.place, r.whole = d.place(t)
	r.last, r.next = d.ran(r, now), d.runs(t, now)
	schedule := kit.FormatScheduledTaskScheduleLabel(d.tx, t.Schedule, kit.ScheduledTaskZone(t.timeZone, now))
	switch {
	case d.last == 0:
		r.when = schedule + " · " + kit.ScheduledTaskState(d.tx, t.ScheduledTask, t.timeZone, now)
	case t.Schedule.Type == agentproto.ScheduleTypeOnce:
		r.when = d.tx.SchedTaskModeOnce() // the columns have its time
	default:
		r.when = schedule
	}
	if d.last > 0 && d.project == 0 {
		r.when = d.join(r.when, r.project, r.place)
	}
	return r
}

// row draws a task. Pressing it opens the editor.
func (d *schedulePen) row(r scheduleRow) {
	s, key := d.s, r.key()
	edit := func() { s.OpenEditScheduledTaskEditor(r.sid, r.ScheduledTask) }
	row := ui.ButtonBase().Key("sched-task-row-"+key).Style(style.Width(style.Fill), style.MinHeight(56), style.Padding(9, d.inset+8, 9, d.inset), style.Gap(scheduleGap), style.Justify(style.Start),
		kit.Hovered(style.Background(d.p.Text.Alpha(.02))), // lighter than the bands
		style.Pressed(style.Background(d.p.Text.Alpha(.05)))).
		KeepFocus().FocusRing(false).Label(r.name).
		Role(ui.RoleListItem). // a screen reader finds nothing inside a button
		OnClick(edit)
	if d.last == 0 {
		row.Style(style.Align(style.Start), style.Padding(9, d.inset))
	}
	actions := func() []kit.ActionSheetItem { return d.actions(r, edit) }
	s.host.AttachAdaptiveContextMenuLazy(d.p, row, "sched-task-context-"+key, r.name, actions)
	row.Children(func() {
		d.agentMark(r)
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(3)).Children(func() {
			d.title(r)
			if d.last > 0 {
				d.about(r)
			} else {
				d.underName(r)
			}
			d.trouble(r)
		})
		if d.project > 0 {
			ui.Column().Style(style.Width(d.project), style.NoShrink(true), style.Gap(3)).Children(func() {
				d.projectName(r)
				if r.place != "" {
					d.text(r.place, kit.FontCaption, kit.WeightRegular, d.tertiary).Tooltip(r.whole)
				}
			})
		}
		if d.last > 0 {
			ui.Column().Style(style.Width(d.last), style.NoShrink(true), style.Gap(3), style.Align(style.Start)).Children(func() {
				d.lastRun(r)
				d.lastLink(r)
			})
			d.nextRun(r)
			ui.Row().Style(style.Width(scheduleActionsWidth()), style.NoShrink(true), style.Gap(2), style.Justify(style.End)).Children(func() {
				d.mainAction(r)
				d.moreButton(r, actions)
				ui.Box().Style(style.Width(8), style.NoShrink(true))
				d.onSwitch(r)
			})
			return
		}
		ui.Column().Style(style.NoShrink(true), style.Gap(4), style.Align(style.Center)).Children(func() {
			d.onSwitch(r)
			d.moreButton(r, actions).Style(style.MarginBottom(-7)) // it is taller than its dots
		})
	})
}

// waits says that a task does not run any more, or not for now.
func (r scheduleRow) waits() bool { return r.group == schedulePaused || r.group == scheduleOver }

// agentMark is the mark of the agent that a task runs.
func (d *schedulePen) agentMark(r scheduleRow) {
	mark := ui.Row().Style(style.Width(scheduleMark), style.Height(20), style.Justify(style.Center), style.NoShrink(true))
	if r.waits() {
		mark.Style(style.Opacity(.5))
	}
	mark.Children(func() {
		kit.EngineBrandIcon(r.engine).DrawView(16, kit.EngineBrandColor(r.engine, kit.IsDark(), d.tertiary, true, false), 0, false)
	})
}

func (d *schedulePen) title(r scheduleRow) {
	lines, tone := 1, d.p.Text
	if d.last == 0 {
		lines = 2
	}
	if r.waits() {
		tone = d.secondary
	}
	ui.Row().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
		d.s.agentTitle(AgentMarkdownOpts{Source: r.Title, Tone: tone, MaxLines: lines, FontSize: kit.FontBody, FontWeight: kit.WeightMedium}, r.name)
		if r.Issue != nil && r.Issue.Ref != nil {
			d.s.host.RenderScheduleIssueTag(kit.Theme(), d.p, *r.Issue.Ref)
		}
		if r.Flow != nil {
			d.s.host.RenderScheduleFlowTag(kit.Theme(), d.p, d.s.scheduleProjectID(r.listedTask), *r.Flow)
		}
	})
}

// about is the line under a task's name: when it runs and what it is asked.
func (d *schedulePen) about(r scheduleRow) {
	ui.Row().Style(style.Width(style.Fill), style.Gap(5)).Children(func() {
		d.text(r.when, kit.FontLabel, kit.WeightRegular, d.secondary).Style(style.NoShrink(true))
		if r.asks != "" {
			d.text("·", kit.FontLabel, kit.WeightRegular, d.tertiary).Style(style.NoShrink(true))
			d.text(r.asks, kit.FontLabel, kit.WeightRegular, d.tertiary).Style(style.Grow(1), style.Shrink(1), style.MinWidth(0))
		}
	})
}

// underName has the columns as lines, where there is no room beside the name.
func (d *schedulePen) underName(r scheduleRow) {
	ui.Text(r.when).Style(style.FontSize(kit.FontLabel), style.TextColor(d.secondary))
	ui.Row().Style(style.Width(style.Fill), style.Wrap(true), style.GapX(8), style.GapY(3)).Children(func() {
		d.lastRun(r)
		if where := d.join(r.project, r.place); where != "" {
			d.text(where, kit.FontLabel, kit.WeightRegular, d.tertiary).Style(style.Shrink(1), style.MinWidth(0))
		}
	})
}

func (d *schedulePen) join(parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(s string) bool { return s == "" }), " · ")
}

// trouble says why the last run, or the last thing the user did here, failed.
func (d *schedulePen) trouble(r scheduleRow) {
	say := func(text string, tone style.Color) {
		if text != "" {
			ui.Text(text).Style(style.FontSize(kit.FontLabel), style.TextColor(tone)).Selectable()
		}
	}
	tone := d.p.Danger
	if r.LastRunStatus == agentproto.ScheduledRunStatusSkipped {
		tone = d.tertiary
	}
	say(strings.TrimSpace(r.LastRunError), tone)
	say(r.problem, d.p.Danger)
}

func (d *schedulePen) projectName(r scheduleRow) {
	if r.project == "" {
		return
	}
	ui.Row().Style(style.Width(style.Fill), style.Gap(6)).Children(func() {
		kit.RenderProjectMonogram(kit.ProjectMonogramOpts{Dark: kit.IsDark(), P: d.p, Name: r.project, Size: 14, Radius: 3.5})
		d.text(r.project, kit.FontLabel, kit.WeightRegular, d.secondary).Style(style.Shrink(1), style.MinWidth(0))
	})
}

// place is the computer that keeps a task, and the one its runs are on where
// that is another. whole says it in words.
func (d *schedulePen) place(t listedTask) (place, whole string) {
	s, tx := d.s, d.tx
	kept := s.SettingsTargetLabel(tx, t.sid)
	placement := scheduledTaskPlacement(t.ScheduledTask)
	picked := placement.Target()
	runs := ""
	switch {
	case t.Flow != nil:
		sid, _ := kit.SplitServerEntityID(s.scheduleProjectID(t))
		runs = s.SettingsTargetLabel(tx, sid)
	case picked != "":
		runs = s.SettingsTargetLabel(tx, s.host.GWMgr().ServerIDForDevice(picked))
	case t.DeviceRequirements != nil:
		runs = tx.RunElsewhereKongPicks()
		if t.SessionID != "" {
			if sess, ok := s.host.FindSessionAny(s.host.ScheduledTaskEntityID(t.sid, t.SessionHost, t.SessionID)); ok {
				runs = s.SettingsTargetLabel(tx, kit.AgentSessionServerID(sess))
			}
		}
	}
	switch {
	case runs != "" && runs != kept:
		return kept + " → " + runs, tx.SchedTaskFieldSavedOn() + ": " + kept + "\n" + tx.RunElsewhereRunsOn() + ": " + runs
	case len(d.list().shown) > 1:
		return kept, tx.SchedTaskFieldSavedOn() + ": " + kept
	}
	return "", ""
}

// ran says how the last run of a task went and how long ago that was. One that
// started a Workflow goes as that does.
func (d *schedulePen) ran(r scheduleRow, now time.Time) scheduleRan {
	run := scheduleRan{tone: d.secondary, mark: d.tertiary}
	switch status := r.LastRunStatus; {
	case status == agentproto.ScheduledRunStatusSucceeded && r.flows:
		run.label, run.tone = r.flow.State, r.flow.Tone
	case status == agentproto.ScheduledRunStatusSucceeded && r.LastRunFlow != "":
		run.label, run.icon = d.tx.SchedTaskRunStatusStarted(), &kit.CheckIcon
	case status == agentproto.ScheduledRunStatusRunning:
		run.label, run.mark, run.runs = d.tx.SchedTaskRunStatusRunning(), d.p.Accent, true
	case status == agentproto.ScheduledRunStatusSucceeded:
		run.label, run.icon, run.mark = d.tx.SchedTaskRunStatusSucceeded(), &kit.CheckIcon, d.p.Success
	case status == agentproto.ScheduledRunStatusFailed:
		run.label, run.icon, run.tone, run.mark = d.tx.SchedTaskRunStatusFailed(), &kit.CloseIcon, d.p.Danger, d.p.Danger
	case status == agentproto.ScheduledRunStatusSkipped:
		run.label, run.icon = d.tx.SchedTaskRunStatusSkipped(), &kit.PauseIcon
	default:
		return scheduleRan{label: d.tx.SchedTaskNeverRun(), tone: d.tertiary, never: true}
	}
	if at, ok := agentproto.ParseScheduledISO(r.LastRunAt); ok {
		run.at, run.ago = kit.ChatTime(d.tx, at, now), d.tx.SidebarRelativeNow()
		if now.Sub(at) >= time.Minute {
			run.ago = kit.FormatScheduledRelativeTime(d.tx, r.LastRunAt, now)
		}
	}
	return run
}

func (d *schedulePen) lastRun(r scheduleRow) {
	run := r.last
	if run.never {
		d.text(run.label, kit.FontLabel, kit.WeightRegular, run.tone).Style(style.NoShrink(true))
		return
	}
	ui.Row().Style(style.Gap(5), style.NoShrink(true)).Children(func() {
		d.smallMark(func() {
			switch {
			case run.runs:
				d.spinner(10)
			case run.icon != nil:
				run.icon.DrawView(9, run.mark, sfsymbols.Bold, true)
			default:
				r.flow.Mark()
			}
		})
		d.text(run.label, kit.FontLabel, kit.WeightMedium, run.tone)
		if run.ago != "" {
			d.text(run.ago, kit.FontLabel, kit.WeightRegular, d.tertiary).Style(style.FontFeatures("tnum")).Tooltip(run.at)
		}
	})
}

func (d *schedulePen) smallMark(icon func()) {
	ui.Row().Style(style.Width(12), style.Height(12), style.Justify(style.Center), style.NoShrink(true)).Children(icon)
}

// lastLink opens what the last run started: the chat of a task, or the run of
// its Workflow, called after what that is at.
func (d *schedulePen) lastLink(r scheduleRow) {
	switch {
	case r.flows:
		d.link("sched-task-flow-"+r.key(), kit.WorkflowIcon, cmp.Or(r.flow.At, d.tx.SchedTaskFlowOpenRun()), func() { d.s.host.OpenFlowRun(r.LastRunFlow) })
	case r.chat != "":
		d.link("sched-task-thread-"+r.key(), kit.MessageIcon, r.chatTitle, func() { d.s.openScheduledTaskChat(r.chat) })
	}
}

func (d *schedulePen) link(key string, icon kit.IconRef, title string, open func()) {
	lit := style.TextColor(d.p.Accent)
	ui.ButtonBase().Key(key).Label(title).Tooltip(title).KeepFocus().FocusRing(false).
		Style(style.MaxWidth(d.last), style.Gap(5), style.TextColor(d.tertiary), kit.Hovered(lit), style.Pressed(lit)).
		Children(func() {
			d.smallMark(func() { icon.DrawView(11, style.Color{}, sfsymbols.Medium, true) })
			d.text(title, kit.FontCaption, kit.WeightRegular, style.Color{}).Style(style.Shrink(1), style.MinWidth(0))
		}).OnClick(open)
}

// scheduledTaskChat is the chat a task goes on in, or else the one of its last
// run, if the app knows it.
func (s *Controller) scheduledTaskChat(tx locales.Messages, t listedTask) (id, title string) {
	bound := t.SessionID != "" && agentproto.EffectiveScheduledTaskThreadMode(t.ThreadMode, t.SessionID) != agentproto.ScheduledThreadModeNewThread
	switch {
	case bound:
		id = s.host.ScheduledTaskEntityID(t.sid, t.SessionHost, t.SessionID)
	case strings.TrimSpace(t.LastRunSessionID) != "":
		id = s.host.ScheduledTaskEntityID(t.sid, t.LastRunSessionHost, strings.TrimSpace(t.LastRunSessionID))
	default:
		return "", ""
	}
	sess, ok := s.host.FindSessionAny(id)
	if !ok && !bound {
		return "", ""
	}
	return id, cmp.Or(cleanAgentLabel(sess.Title), tx.SchedTaskOpenThread())
}

func (s *Controller) openScheduledTaskChat(id string) {
	s.host.BindActivePaneToSession(id)
	if s.schedulesInSettings() {
		s.host.LeaveSettings()
	}
}

func (d *schedulePen) runs(t listedTask, now time.Time) scheduleRuns {
	next := scheduleRuns{tone: d.tertiary}
	in, at, timed := kit.ScheduledTaskNextRun(d.tx, t.ScheduledTask, now)
	switch {
	case kit.ScheduledTaskOver(t.ScheduledTask, now):
		next.main = d.tx.SchedTaskStatusFinished()
		if ran, ok := agentproto.ParseScheduledISO(t.Schedule.RunAt); ok {
			next.sub = kit.ChatTime(d.tx, ran, now)
		}
	case !t.Enabled:
		next.main = d.tx.SchedTaskStatusPaused()
	case t.Schedule.Type == agentproto.ScheduleTypeWebhook:
		next.main, next.tone = d.tx.SchedTaskStatusListening(), d.secondary
	case timed:
		next.main, next.sub, next.tone = in, at, d.p.Text
	default:
		next.main = d.tx.SchedTaskStatusNotScheduled()
	}
	return next
}

func (d *schedulePen) nextRun(r scheduleRow) {
	ui.Column().Style(style.Width(d.next), style.NoShrink(true), style.Gap(3)).Children(func() {
		d.text(r.next.main, kit.FontLabel, kit.WeightMedium, r.next.tone).Style(style.FontFeatures("tnum"))
		if r.next.sub != "" {
			d.text(r.next.sub, kit.FontCaption, kit.WeightRegular, d.tertiary).Style(style.FontFeatures("tnum"))
		}
	})
}

// scheduleActionsWidth is the room for a row's two buttons and its switch.
func scheduleActionsWidth() float32 {
	sw := float32(36)
	if kit.UsesTouchControls() {
		sw = 46
	}
	return 2*kit.TouchReach(26) + 14 + sw
}

// mainAction runs a task now, or shows the requests that a webhook got.
func (d *schedulePen) mainAction(r scheduleRow) {
	if r.Schedule.Type == agentproto.ScheduleTypeWebhook {
		d.iconButton("sched-task-deliveries-"+r.key(), kit.FileDocIcon, d.tx.SchedTaskDeliveriesAction()).
			Disabled(r.busy).OnClick(func() { d.s.OpenScheduledTaskDeliveries(r.sid, r.ScheduledTask) })
		return
	}
	d.iconButton("sched-task-run-"+r.key(), kit.WSPlayOutlineIcon, d.tx.SchedTaskRunNowAction()).Style(style.Disabled(style.Opacity(.2))).
		Disabled(r.runs()).OnClick(func() { d.s.runScheduledTaskNow(d.tx, r.listedTask) })
}

// runs says that a task runs now, or is asked to.
func (r scheduleRow) runs() bool {
	return r.busy || r.LastRunStatus == agentproto.ScheduledRunStatusRunning
}

func (d *schedulePen) moreButton(r scheduleRow, actions func() []kit.ActionSheetItem) ui.Element {
	b := d.iconButton("sched-task-more-"+r.key(), kit.RDMoreIcon, d.tx.SchedTaskMoreActions())
	d.s.host.AttachAdaptiveMenuButtonLazy(d.p, b, "sched-task-menu-"+r.key(), r.name, actions)
	return b
}

// actions are the menu of a task.
func (d *schedulePen) actions(r scheduleRow, edit func()) []kit.ActionSheetItem {
	s, st, tx := d.s, &d.s.SchedTasks, d.tx
	items := []kit.ActionSheetItem{{Label: tx.SchedTaskEditAction(), Icon: &kit.WSEditIcon, Run: edit}}
	if r.Schedule.Type == agentproto.ScheduleTypeWebhook {
		items = append(items, kit.ActionSheetItem{Label: tx.SchedTaskDeliveriesAction(), Icon: &kit.FileDocIcon, Run: func() { s.OpenScheduledTaskDeliveries(r.sid, r.ScheduledTask) }})
	} else {
		items = append(items, kit.ActionSheetItem{Label: tx.SchedTaskRunNowAction(), Icon: &kit.WSPlayOutlineIcon, Disabled: r.runs(), Run: func() { s.runScheduledTaskNow(tx, r.listedTask) }})
	}
	if r.flows {
		items = append(items, kit.ActionSheetItem{Label: tx.SchedTaskFlowOpenRun(), Icon: &kit.WorkflowIcon, Run: func() { s.host.OpenFlowRun(r.LastRunFlow) }})
	} else if r.chat != "" {
		items = append(items, kit.ActionSheetItem{Label: tx.SchedTaskOpenThread(), Icon: &kit.MessageIcon, Run: func() { s.openScheduledTaskChat(r.chat) }})
	}
	return append(items, kit.ActionSheetItem{Separator: true}, kit.ActionSheetItem{
		Label: tx.SchedTaskDeleteAction(), Icon: &kit.WSTrashIcon, Destructive: true, Run: func() {
			st.DeleteServerID, st.DeleteTaskID, st.DeleteTitle, st.DeleteOpen = r.sid, r.ID, r.name, true
		},
	})
}

// actOnScheduledTask marks a task as busy until what was asked for it is done,
// and says under its name why that failed. The caller calls done.
func (s *Controller) actOnScheduledTask(serverID, taskID string) (done func(error)) {
	st, key := &s.SchedTasks, serverID+":"+taskID
	if st.BusyTaskKeys == nil {
		st.BusyTaskKeys = map[string]bool{}
	}
	st.BusyTaskKeys[key] = true
	delete(st.rowErr, key)
	return func(err error) {
		delete(st.BusyTaskKeys, key)
		if err == nil {
			return
		}
		if st.rowErr == nil {
			st.rowErr = map[string]string{}
		}
		st.rowErr[key] = err.Error()
	}
}

func (s *Controller) runScheduledTaskNow(tx locales.Messages, t listedTask) {
	done := s.actOnScheduledTask(t.sid, t.ID)
	s.host.RunScheduledTaskNowAsync(t.sid, t.ID, func(_ agentproto.ScheduledTaskRunNowResult, err error) {
		if done(err); err == nil {
			s.host.QueueToast("info", tx.SchedTaskRunNowStartedFmt(cleanAgentLabel(t.Title)), "")
		}
	})
}

// onSwitch turns a task on or off.
func (d *schedulePen) onSwitch(r scheduleRow) {
	s, ed := d.s, &d.s.SchedTasks.EditorUI
	toggle("sched-task-enable-"+r.key(), d.tx.SchedTaskEnableLabelFmt(r.name), live.Just(r.Enabled && !r.over), func(on bool) {
		if on && r.over {
			// It needs a new time first.
			s.OpenEditScheduledTaskEditor(r.sid, r.ScheduledTask)
			ed.Draft.Enabled, ed.Draft.saved.enabled = true, false
			return
		}
		done := s.actOnScheduledTask(r.sid, r.ID)
		s.host.SetScheduledTaskEnabledAsync(r.sid, r.ID, on, func(_ agentproto.ScheduledTask, err error) { done(err) })
	}).Disabled(r.busy)
}
