package settings

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/ui/kit"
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
	groups   [scheduleGroups][]listedTask
	notes    []scheduleNote
	// empty is set when none of the computers has a task, and all of them said so.
	empty bool
}

// scheduleNote says something about a computer above the tasks.
type scheduleNote struct {
	key, text       string
	failed, loading bool
}

// readScheduleList puts the list together, and reads what the app does not have.
func (s *Controller) readScheduleList(tx locales.Messages, now time.Time) scheduleList {
	st := &s.SchedTasks
	l := scheduleList{shown: s.scheduledTasksShown()}
	reachable := s.host.ScheduledTasksServerIDs()
	var all []listedTask
	loading := false
	for _, sid := range l.shown {
		list := s.host.ScheduledTasksSnapshot(sid)
		if !list.Loaded && !list.Loading && list.Err == "" {
			s.host.RefreshScheduledTasksAsync(sid)
		}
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
	if !loading && !slices.ContainsFunc(l.projects, func(proj agentproto.Project) bool { return proj.ID == st.FilterProjectID }) {
		st.FilterProjectID = ""
	}
	for _, t := range all {
		if st.FilterProjectID == "" || s.scheduleProjectID(t) == st.FilterProjectID {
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

// scheduleMoment is a time to sort by. A task without one comes last among those
// that wait for theirs.
func scheduleMoment(iso string) time.Time {
	at, _ := agentproto.ParseScheduledISO(iso)
	return at
}

func (s *Controller) scheduleProjectID(t listedTask) string {
	return s.host.ScheduledTaskEntityID(t.sid, t.ProjectHost, t.ProjectID)
}

// schedulePen draws the list for one frame.
type schedulePen struct {
	s                   *Controller
	p                   kit.Palette
	tx                  locales.Messages
	now                 time.Time
	secondary, tertiary ui.Color
	scheduleColumns
	// named has the rows say which computer keeps the task.
	named bool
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

func (s *Controller) schedulePen(c *ui.Context, p kit.Palette, l scheduleList, now time.Time) *schedulePen {
	d := &schedulePen{s: s, p: p, tx: s.host.Tx(c), now: now, named: len(l.shown) > 1, inset: 16}
	d.secondary, d.tertiary = s.host.AgentChatTones(c.Theme(), p)
	return d
}

func (d *schedulePen) text(c *ui.Context, s string, size float32, weight int, col ui.Color) ui.Element {
	return ui.Text(c, s).FontSize(size).FontWeight(weight).TextColor(col).SingleLine().Ellipsis("…")
}

// toolbar has what shows on the left and what can be done on the right.
func (d *schedulePen) toolbar(c *ui.Context, l scheduleList) ui.Element {
	s, st := d.s, &d.s.SchedTasks
	return ui.Row(c.Key("sched-tasks-toolbar")).FillWidth().Height(max(42, kit.TouchReach(c, 26)+12)).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
		s.renderScheduledTasksComputer(c, d)
		if len(l.projects) > 1 {
			options := []kit.SelectOption{{Label: d.tx.SchedTaskAllProjects()}}
			for _, proj := range l.projects {
				options = append(options, kit.SelectOption{Value: proj.ID, Label: s.host.ProjectDisplayName(d.tx, proj)})
			}
			d.filter(c, "sched-tasks-project-filter", kit.AgentFolderIcon, d.tx.SchedTaskFieldProject(), options, st.FilterProjectID, func(id string) { st.FilterProjectID = id })
		}
		ui.Spacer(c)
		d.iconButton(c, "sched-tasks-refresh", kit.RefreshIcon, d.tx.SchedTaskRefreshAction()).OnClick(func() {
			st.rowErr = nil
			s.rereadScheduledTasks()
		})
		if !l.empty {
			d.newButton(c, "sched-tasks-new", 26, kit.FontLabel).Margin(0, 0, 0, 4)
		}
	})
}

func (d *schedulePen) newButton(c *ui.Context, key string, h, font float32) ui.Element {
	return kit.PageSolidButton(c, key, d.p, d.tx.SchedTaskNewAction(), h, font, true).OnClick(d.s.newScheduledTask)
}

func (d *schedulePen) iconButton(c *ui.Context, key string, ic kit.IconRef, label string) ui.Element {
	return kit.PageIconButton(c, key, d.p, kit.PageIcon{Icon: ic, Size: 26, Tone: d.secondary}, label)
}

// filter is a button that says what the list is narrowed down to, with a menu to
// change it.
func (d *schedulePen) filter(c *ui.Context, key string, ic kit.IconRef, name string, options []kit.SelectOption, picked string, pick func(string)) {
	label := options[0].Label
	if i := slices.IndexFunc(options, func(o kit.SelectOption) bool { return o.Value == picked }); i > 0 {
		label = options[i].Label
	}
	tone := d.secondary
	if picked != "" {
		tone = d.p.Text
	}
	b := kit.PageGhostButton(c, key, d.p, name+": "+label, func() {
		ic.StandardView(c, tone).Shrink(0)
		d.text(c, label, kit.FontLabel, kit.WeightMedium, tone).MaxWidth(150).Shrink(1).MinWidth(0)
		kit.WSChevronDownIcon.DrawView(c, 8, d.tertiary, sfsymbols.Bold, true).Shrink(0)
	}).Shrink(1).MinWidth(0)
	if picked != "" && !b.Pressed() && !b.Hovered() {
		b.Background(d.p.Text.Alpha(.065))
	}
	d.s.host.AttachMenuButtonLazy(c, d.p, b, key+"-menu", name, func() []ContextActionItem {
		items := make([]ContextActionItem, len(options))
		for i, o := range options {
			items[i] = ContextActionItem{Label: o.Label, Checked: o.Value == picked, Run: func() { pick(o.Value) }}
		}
		return items
	})
}

// columnNames says what the columns are.
func (d *schedulePen) columnNames(c *ui.Context) {
	if d.last == 0 {
		return
	}
	name := func(text string, w float32) {
		el := d.text(c, text, kit.FontCaption, kit.WeightMedium, d.tertiary)
		if w > 0 {
			el.Width(w).Shrink(0)
		} else {
			el.Grow(1).MinWidth(0)
		}
	}
	ui.Row(c.Key("sched-tasks-columns")).FillWidth().Height(28).Padding(0, d.inset+8, 0, d.inset).Gap(scheduleGap).AlignItems(ui.Center).Shrink(0).Children(func() {
		ui.Box(c).Width(scheduleMark).Shrink(0)
		name(d.tx.SchedTaskFieldName(), 0)
		if d.project > 0 {
			name(d.tx.IssueProject(), d.project)
		}
		name(d.tx.SchedTaskColumnLast(), d.last)
		name(d.tx.SchedTaskColumnNext(), d.next)
		ui.Box(c).Width(d.actionsWidth(c)).Shrink(0)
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

// groupMark is the icon in front of a group's name.
func (d *schedulePen) groupMark(c *ui.Context, g scheduleGroup) {
	ui.Box(c.Key("mark")).Size(scheduleMark, 16).Center().Shrink(0).Children(func() {
		switch g {
		case scheduleFailed:
			kit.StatusErrorIcon.DrawView(c, 13, d.p.Danger, sfsymbols.Medium, true)
		case scheduleRunning:
			kit.RenderPixelOrbitSpinner(c, 12, c.Theme().Dark, d.p, d.s.host.MotionDisabled(c))
		case scheduleOnRequest:
			kit.AgentBoltIcon.DrawView(c, 13, d.secondary, sfsymbols.Medium, true)
		case schedulePaused:
			kit.PauseIcon.DrawView(c, 11, d.tertiary, sfsymbols.Medium, true)
		case scheduleOver:
			kit.CheckIcon.DrawView(c, 11, d.tertiary, sfsymbols.Medium, true)
		default:
			kit.ClockIcon.DrawView(c, 13, d.secondary, sfsymbols.Medium, true)
		}
	})
}

// band heads a group on the page.
func (d *schedulePen) band(c *ui.Context, g scheduleGroup, count int) {
	ui.Row(c.Key("band")).FillWidth().Height(32).Padding(0, d.inset+8, 0, d.inset).Gap(scheduleGap).AlignItems(ui.Center).Shrink(0).
		Background(d.p.Text.Alpha(.035)).Children(func() {
		d.groupMark(c, g)
		d.text(c, d.groupName(g), kit.FontLabel, kit.WeightStrong, d.p.Text)
		d.text(c, strconv.Itoa(count), kit.FontLabel, kit.WeightRegular, d.tertiary).FontFeatures("tnum").Margin(0, 0, 0, -4)
	})
}

// notes says what is wrong with a computer, or that its list is on its way.
func (d *schedulePen) notes(c *ui.Context, notes []scheduleNote) {
	for _, n := range notes {
		row := ui.Row(c.Key("sched-tasks-note-"+n.key)).FillWidth().Padding(9, d.inset+8, 9, d.inset).Gap(scheduleGap).AlignItems(ui.Center)
		if n.loading {
			kit.ShowLoadingLate(c, row)
		}
		row.Children(func() {
			tone := d.secondary
			ui.Box(c).Size(scheduleMark, 16).Center().Shrink(0).Children(func() {
				switch {
				case n.loading:
					kit.RenderPixelOrbitSpinner(c, 12, c.Theme().Dark, d.p, d.s.host.MotionDisabled(c))
				case n.failed:
					tone = d.p.Danger
					kit.StatusErrorIcon.DrawView(c, 13, tone, sfsymbols.Medium, true)
				default:
					kit.WSDeviceIcon.StandardView(c, d.tertiary)
				}
			})
			ui.Text(c, n.text).FontSize(kit.FontLabel).TextColor(tone).Grow(1).MinWidth(0).Selectable()
		})
	}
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

// keepTime has the list built again when its times read differently.
func (d *schedulePen) keepTime(c *ui.Context, l scheduleList) {
	step := time.Hour
	for _, group := range l.groups {
		for _, t := range group {
			for _, iso := range []string{t.NextRunAt, t.LastRunAt} {
				if at, ok := agentproto.ParseScheduledISO(iso); ok && at.Sub(d.now).Abs() < time.Hour+time.Minute {
					step = time.Minute
				}
			}
		}
	}
	c.After(d.now.Truncate(step).Add(step).Sub(d.now))
}

// row draws a task. Pressing it opens the editor.
func (d *schedulePen) row(c *ui.Context, t listedTask, g scheduleGroup) {
	s, key := d.s, t.key()
	title := cleanAgentLabel(t.Title)
	edit := func() { s.OpenEditScheduledTaskEditor(t.sid, t.ScheduledTask) }
	row := ui.ButtonBase(c.Key("sched-task-row-"+key)).FillWidth().MinHeight(56).Padding(9, d.inset+8, 9, d.inset).Gap(scheduleGap).
		Justify(ui.Start).AlignItems(ui.Center).KeepFocus().FocusRing(false).Label(title).
		Role(ui.RoleListItem) // a screen reader finds nothing inside a button
	switch {
	case row.Pressed():
		row.Background(d.p.Text.Alpha(.05))
	case kit.TouchHover(c, row):
		row.Background(d.p.Text.Alpha(.02)) // lighter than the bands
	}
	if d.last == 0 {
		row.AlignItems(ui.Start).Padding(9, d.inset)
	}
	row.OnClick(edit)
	_, ran := d.flowRun(c, t)
	actions := func() []ContextActionItem { return d.actions(t, edit, ran) }
	s.host.AttachContextMenuLazy(c, d.p, row, "sched-task-context-"+key, title, actions)
	tone := d.p.Text
	if g == schedulePaused || g == scheduleOver {
		tone = d.secondary
	}
	row.Children(func() {
		d.agentMark(c, t, g)
		ui.Column(c.Key("about")).Grow(1).MinWidth(0).Gap(3).Children(func() {
			d.title(c, t, tone)
			if d.last > 0 {
				d.about(c, t)
			} else {
				d.underName(c, t)
			}
			d.trouble(c, t)
		})
		if d.project > 0 {
			ui.Column(c.Key("project")).Width(d.project).Shrink(0).Gap(3).Children(func() {
				d.projectName(c, t, d.secondary)
				if place, whole := d.place(t); place != "" {
					d.text(c, place, kit.FontCaption, kit.WeightRegular, d.tertiary).Tooltip(whole)
				}
			})
		}
		if d.last > 0 {
			ui.Column(c.Key("last")).Width(d.last).Shrink(0).Gap(3).AlignItems(ui.Start).Children(func() {
				d.lastRun(c, t)
				d.lastLink(c, t)
			})
			d.nextRun(c, t)
			ui.Row(c.Key("acts")).Width(d.actionsWidth(c)).Shrink(0).Gap(2).AlignItems(ui.Center).Justify(ui.End).Children(func() {
				d.mainAction(c, t)
				d.moreButton(c, t, title, actions)
				ui.Box(c).Width(8).Shrink(0)
				s.renderScheduledTaskSwitch(c, d.tx, t.sid, t.ScheduledTask)
			})
			return
		}
		ui.Column(c.Key("acts")).Shrink(0).Gap(4).AlignItems(ui.Center).Children(func() {
			s.renderScheduledTaskSwitch(c, d.tx, t.sid, t.ScheduledTask)
			d.moreButton(c, t, title, actions).Margin(0, 0, -7, 0) // it is taller than its dots
		})
	})
}

// agentMark is the mark of the agent that a task runs.
func (d *schedulePen) agentMark(c *ui.Context, t listedTask, g scheduleGroup) {
	engine := t.Engine
	if id, _ := d.s.scheduledTaskChat(d.tx, t); id != "" && t.SessionID != "" {
		if sess, ok := d.s.host.FindSessionAny(id); ok && sess.EffectiveEngine() != "" {
			engine = sess.EffectiveEngine()
		}
	}
	mark := ui.Box(c.Key("agent")).Size(scheduleMark, 20).Center().Shrink(0)
	if g == schedulePaused || g == scheduleOver {
		mark.Opacity(.5)
	}
	mark.Children(func() {
		kit.EngineBrandIcon(engine).DrawView(c, 16, kit.EngineBrandColor(engine, c.Theme().Dark, d.tertiary, true, false), 0, false)
	})
}

func (d *schedulePen) title(c *ui.Context, t listedTask, tone ui.Color) {
	lines := 1
	if d.last == 0 {
		lines = 2
	}
	ui.Row(c.Key("title")).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		if md, ok := d.s.renderAgentMarkdown(c, AgentMarkdownOpts{
			Source: citation.PromptDisplayText(t.Title), Tone: tone, ToneOverride: true, MaxLines: lines,
			Title: true, FontSize: kit.FontBody, FontWeight: kit.WeightMedium,
		}); ok {
			md.Shrink(1).MinWidth(0)
		} else {
			d.text(c, cleanAgentLabel(t.Title), kit.FontBody, kit.WeightMedium, tone).Shrink(1).MinWidth(0)
		}
		if t.Issue != nil && t.Issue.Ref != nil {
			d.s.host.RenderScheduleIssueTag(c, c.Theme(), d.p, *t.Issue.Ref)
		}
		if t.Flow != nil {
			d.s.host.RenderScheduleFlowTag(c, c.Theme(), d.p, d.s.scheduleProjectID(t), *t.Flow)
		}
	})
}

// about is the line under a task's name: when it runs and what it is asked.
func (d *schedulePen) about(c *ui.Context, t listedTask) {
	when := d.tx.SchedTaskModeOnce() // the columns have its time
	if t.Schedule.Type != agentproto.ScheduleTypeOnce {
		when = kit.FormatScheduledTaskScheduleLabel(d.tx, t.Schedule, kit.ScheduledTaskZone(t.timeZone, d.now))
	}
	if d.project == 0 {
		when = d.join(when, d.projectLabel(t), d.placeLabel(t))
	}
	ui.Row(c.Key("when")).FillWidth().Gap(5).AlignItems(ui.Center).Children(func() {
		d.text(c, when, kit.FontLabel, kit.WeightRegular, d.secondary).Shrink(0)
		if prompt := strings.Join(strings.Fields(cleanAgentLabel(t.Prompt)), " "); prompt != "" {
			d.text(c, "·", kit.FontLabel, kit.WeightRegular, d.tertiary).Shrink(0)
			d.text(c, prompt, kit.FontLabel, kit.WeightRegular, d.tertiary).Grow(1).Shrink(1).MinWidth(0)
		}
	})
}

// underName has the columns as lines, where there is no room beside the name.
func (d *schedulePen) underName(c *ui.Context, t listedTask) {
	ui.Text(c.Key("when"), kit.FormatScheduledTaskScheduleLabel(d.tx, t.Schedule, kit.ScheduledTaskZone(t.timeZone, d.now))+" · "+
		kit.ScheduledTaskState(d.tx, t.ScheduledTask, t.timeZone, d.now)).FontSize(kit.FontLabel).TextColor(d.secondary)
	ui.Row(c.Key("rest")).FillWidth().Wrap().GapX(8).GapY(3).AlignItems(ui.Center).Children(func() {
		d.lastRun(c, t)
		if where := d.join(d.projectLabel(t), d.placeLabel(t)); where != "" {
			d.text(c, where, kit.FontLabel, kit.WeightRegular, d.tertiary).Shrink(1).MinWidth(0)
		}
	})
}

func (d *schedulePen) join(parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(s string) bool { return s == "" }), " · ")
}

// trouble says why the last run, or the last thing the user did here, failed.
func (d *schedulePen) trouble(c *ui.Context, t listedTask) {
	say := func(key, text string, tone ui.Color) {
		if text = strings.TrimSpace(text); text != "" {
			ui.Text(c.Key(key), text).FontSize(kit.FontLabel).TextColor(tone).Selectable()
		}
	}
	tone := d.p.Danger
	if t.LastRunStatus == agentproto.ScheduledRunStatusSkipped {
		tone = d.tertiary
	}
	say("run-error", t.LastRunError, tone)
	say("error", d.s.SchedTasks.rowErr[t.key()], d.p.Danger)
}

func (d *schedulePen) projectLabel(t listedTask) string {
	if proj, ok := d.s.host.FindProject(d.s.scheduleProjectID(t)); ok {
		return d.s.host.ProjectDisplayName(d.tx, proj)
	}
	return ""
}

func (d *schedulePen) projectName(c *ui.Context, t listedTask, tone ui.Color) {
	name := d.projectLabel(t)
	if name == "" {
		return
	}
	ui.Row(c.Key("name")).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
		d.s.host.RenderProjectMonogram(c, ProjectMonogramOpts{Dark: c.Theme().Dark, Palette: d.p, Name: name, Size: 14, Radius: 3.5})
		d.text(c, name, kit.FontLabel, kit.WeightRegular, tone).Shrink(1).MinWidth(0)
	})
}

func (d *schedulePen) placeLabel(t listedTask) string {
	place, _ := d.place(t)
	return place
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
	case d.named:
		return kept, tx.SchedTaskFieldSavedOn() + ": " + kept
	}
	return "", ""
}

// flowRun tells where the Workflow that a task started last stands, if the app
// knows it.
func (d *schedulePen) flowRun(c *ui.Context, t listedTask) (ScheduleFlowRun, bool) {
	if t.LastRunFlow == "" {
		return ScheduleFlowRun{}, false
	}
	return d.s.host.ScheduleFlowRun(c, c.Theme(), d.p, t.LastRunFlow)
}

// lastRun says how the last run went and how long ago that was. One that
// started a Workflow goes as that does.
func (d *schedulePen) lastRun(c *ui.Context, t listedTask) {
	var label string
	var icon kit.IconRef
	var run func()
	tone, mark := d.secondary, d.tertiary
	switch status := t.LastRunStatus; {
	case status == agentproto.ScheduledRunStatusSucceeded && t.LastRunFlow != "":
		label, icon = d.tx.SchedTaskRunStatusStarted(), kit.CheckIcon
		if r, ok := d.flowRun(c, t); ok {
			label, tone, run = r.State, r.Tone, r.Mark
		}
	case status == agentproto.ScheduledRunStatusRunning:
		label, mark = d.tx.SchedTaskRunStatusRunning(), d.p.Accent
	case status == agentproto.ScheduledRunStatusSucceeded:
		label, icon, mark = d.tx.SchedTaskRunStatusSucceeded(), kit.CheckIcon, d.p.Success
	case status == agentproto.ScheduledRunStatusFailed:
		label, icon, tone, mark = d.tx.SchedTaskRunStatusFailed(), kit.CloseIcon, d.p.Danger, d.p.Danger
	case status == agentproto.ScheduledRunStatusSkipped:
		label, icon = d.tx.SchedTaskRunStatusSkipped(), kit.PauseIcon
	default:
		d.text(c, d.tx.SchedTaskNeverRun(), kit.FontLabel, kit.WeightRegular, d.tertiary).Shrink(0)
		return
	}
	ui.Row(c.Key("result")).Gap(5).AlignItems(ui.Center).Shrink(0).Children(func() {
		ui.Box(c).Size(12, 12).Center().Shrink(0).Children(func() {
			switch {
			case run != nil:
				run()
			case t.LastRunStatus == agentproto.ScheduledRunStatusRunning:
				kit.RenderPixelOrbitSpinner(c, 10, c.Theme().Dark, d.p, d.s.host.MotionDisabled(c))
			default:
				icon.DrawView(c, 9, mark, sfsymbols.Bold, true)
			}
		})
		d.text(c, label, kit.FontLabel, kit.WeightMedium, tone)
		if at, ok := agentproto.ParseScheduledISO(t.LastRunAt); ok {
			ago := d.tx.SidebarRelativeNow()
			if d.now.Sub(at) >= time.Minute {
				ago = kit.FormatScheduledRelativeTime(d.tx, t.LastRunAt, d.now)
			}
			d.text(c, ago, kit.FontLabel, kit.WeightRegular, d.tertiary).FontFeatures("tnum").Tooltip(kit.ChatTime(d.tx, at, d.now))
		}
	})
}

// lastLink opens what the last run started: the chat of a task, or the run of
// its Workflow, called after what that is at.
func (d *schedulePen) lastLink(c *ui.Context, t listedTask) {
	if r, ok := d.flowRun(c, t); ok {
		d.link(c, "sched-task-flow-"+t.key(), kit.WorkflowIcon, cmp.Or(r.At, d.tx.SchedTaskFlowOpenRun()), func() { d.s.host.OpenFlowRun(t.LastRunFlow) })
		return
	}
	if id, title := d.s.scheduledTaskChat(d.tx, t); id != "" {
		d.link(c, "sched-task-thread-"+t.key(), kit.MessageIcon, title, func() { d.s.openScheduledTaskChat(id) })
	}
}

func (d *schedulePen) link(c *ui.Context, key string, icon kit.IconRef, title string, open func()) {
	b := ui.ButtonBase(c.Key(key)).Label(title).Tooltip(title).MaxWidth(d.last).Gap(5).AlignItems(ui.Center).KeepFocus().FocusRing(false)
	tone := d.tertiary
	if b.Pressed() || kit.TouchHover(c, b) {
		tone = d.p.Accent
	}
	b.Children(func() {
		ui.Box(c).Size(12, 12).Center().Shrink(0).Children(func() { icon.DrawView(c, 11, tone, sfsymbols.Medium, true) })
		d.text(c, title, kit.FontCaption, kit.WeightRegular, tone).Shrink(1).MinWidth(0)
	})
	b.OnClick(open)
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
	s.host.InvalidateAllWindows()
}

// nextRun says when a task runs next, or why it does not.
func (d *schedulePen) nextRun(c *ui.Context, t listedTask) {
	main, sub, tone := "", "", d.tertiary
	in, at, timed := kit.ScheduledTaskNextRun(d.tx, t.ScheduledTask, d.now)
	switch {
	case kit.ScheduledTaskOver(t.ScheduledTask, d.now):
		main = d.tx.SchedTaskStatusFinished()
		if ran, ok := agentproto.ParseScheduledISO(t.Schedule.RunAt); ok {
			sub = kit.ChatTime(d.tx, ran, d.now)
		}
	case !t.Enabled:
		main = d.tx.SchedTaskStatusPaused()
	case t.Schedule.Type == agentproto.ScheduleTypeWebhook:
		main, tone = d.tx.SchedTaskStatusListening(), d.secondary
	case timed:
		main, sub, tone = in, at, d.p.Text
	default:
		main = d.tx.SchedTaskStatusNotScheduled()
	}
	ui.Column(c.Key("next")).Width(d.next).Shrink(0).Gap(3).Children(func() {
		d.text(c, main, kit.FontLabel, kit.WeightMedium, tone).FontFeatures("tnum")
		if sub != "" {
			d.text(c, sub, kit.FontCaption, kit.WeightRegular, d.tertiary).FontFeatures("tnum")
		}
	})
}

// actionsWidth is the room for a row's two buttons and its switch.
func (d *schedulePen) actionsWidth(c *ui.Context) float32 {
	sw := float32(36)
	if kit.UsesTouchControls(c) {
		sw = 46
	}
	return 2*kit.TouchReach(c, 26) + 14 + sw
}

// mainAction runs a task now, or shows the requests that a webhook got.
func (d *schedulePen) mainAction(c *ui.Context, t listedTask) {
	busy := d.s.SchedTasks.BusyTaskKeys[t.key()]
	if t.Schedule.Type == agentproto.ScheduleTypeWebhook {
		d.iconButton(c, "sched-task-deliveries-"+t.key(), kit.FileDocIcon, d.tx.SchedTaskDeliveriesAction()).
			Disabled(busy).OnClick(func() { d.s.OpenScheduledTaskDeliveries(t.sid, t.ScheduledTask) })
		return
	}
	busy = busy || t.LastRunStatus == agentproto.ScheduledRunStatusRunning
	b := d.iconButton(c, "sched-task-run-"+t.key(), kit.WSPlayOutlineIcon, d.tx.SchedTaskRunNowAction()).
		Disabled(busy).OnClick(func() { d.s.runScheduledTaskNow(d.tx, t) })
	if busy {
		b.Opacity(.4)
	}
}

func (d *schedulePen) moreButton(c *ui.Context, t listedTask, title string, actions func() []ContextActionItem) ui.Element {
	b := d.iconButton(c, "sched-task-more-"+t.key(), kit.RDMoreIcon, d.tx.SchedTaskMoreActions())
	d.s.host.AttachMenuButtonLazy(c, d.p, b, "sched-task-menu-"+t.key(), title, actions)
	return b
}

// actions are the menu of a task. ran says that the run of a Workflow it
// started last can be opened.
func (d *schedulePen) actions(t listedTask, edit func(), ran bool) []ContextActionItem {
	s, st, tx := d.s, &d.s.SchedTasks, d.tx
	items := []ContextActionItem{{Label: tx.SchedTaskEditAction(), Icon: &kit.WSEditIcon, Run: edit}}
	if t.Schedule.Type == agentproto.ScheduleTypeWebhook {
		items = append(items, ContextActionItem{Label: tx.SchedTaskDeliveriesAction(), Icon: &kit.FileDocIcon, Run: func() { s.OpenScheduledTaskDeliveries(t.sid, t.ScheduledTask) }})
	} else {
		items = append(items, ContextActionItem{
			Label: tx.SchedTaskRunNowAction(), Icon: &kit.WSPlayOutlineIcon, Run: func() { s.runScheduledTaskNow(tx, t) },
			Disabled: st.BusyTaskKeys[t.key()] || t.LastRunStatus == agentproto.ScheduledRunStatusRunning,
		})
	}
	if ran {
		items = append(items, ContextActionItem{Label: tx.SchedTaskFlowOpenRun(), Icon: &kit.WorkflowIcon, Run: func() { s.host.OpenFlowRun(t.LastRunFlow) }})
	} else if id, _ := s.scheduledTaskChat(tx, t); id != "" {
		items = append(items, ContextActionItem{Label: tx.SchedTaskOpenThread(), Icon: &kit.MessageIcon, Run: func() { s.openScheduledTaskChat(id) }})
	}
	return append(items, ContextActionItem{Separator: true}, ContextActionItem{
		Label: tx.SchedTaskDeleteAction(), Icon: &kit.WSTrashIcon, Destructive: true, Run: func() {
			st.DeleteServerID, st.DeleteTaskID, st.DeleteTitle, st.DeleteOpen = t.sid, t.ID, cleanAgentLabel(t.Title), true
			s.host.InvalidateAllWindows()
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

// renderScheduledTaskSwitch turns a task on or off.
func (s *Controller) renderScheduledTaskSwitch(c *ui.Context, tx locales.Messages, serverID string, task agentproto.ScheduledTask) {
	st, taskKey := &s.SchedTasks, serverID+":"+task.ID
	over := kit.ScheduledTaskOver(task, time.Now())
	enabledVal := task.Enabled && !over
	sw := kit.SettingsSwitchKeyed(c.Key("sched-task-enable-"+taskKey), &enabledVal).
		Label(tx.SchedTaskEnableLabelFmt(cleanAgentLabel(task.Title))).Disabled(st.BusyTaskKeys[taskKey])
	sw.OnChange(func() {
		if over && enabledVal {
			// It needs a new time first.
			s.OpenEditScheduledTaskEditor(serverID, task)
			st.EditorUI.Draft.Enabled, st.EditorUI.Draft.saved.enabled = true, false
			return
		}
		done := s.actOnScheduledTask(serverID, task.ID)
		s.host.SetScheduledTaskEnabledAsync(serverID, task.ID, enabledVal, func(_ agentproto.ScheduledTask, err error) { done(err) })
	})
}
