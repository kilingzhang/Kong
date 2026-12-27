package workflows

import (
	"slices"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// ScheduleArgs is a schedule being edited, whose runs can start a Workflow in
// place of a chat (docs/specs/workflows.md 7).
type ScheduleArgs struct {
	Args
	// KeptOn is the computer that keeps the schedule. ServerID is the one that
	// has its project, which keeps its runs, and ProjectID the project there.
	KeptOn, ServerID, ProjectID string
	// Flow is the Workflow it has now, nil for none.
	Flow     *agentproto.ScheduledFlow
	Disabled bool
	Set      func(*agentproto.ScheduledFlow)
}

// RenderScheduleField draws the field that picks the Workflow of a schedule,
// and under it what the runs do when nobody is there to answer.
func (ctl *Controller) RenderScheduleField(c *ui.Context, a ScheduleArgs) {
	d, tx := ctl.pen(c, a.Theme, a.Palette, a.Tx), a.Tx
	k := flowPick{key: "schedule-workflow", none: tx.SchedTaskFlowNone(), hint: tx.SchedTaskFlowHint(), all: ctl.offered(a.ServerID, false), lacks: a.ServerID, server: a.ServerID, project: a.ProjectID, off: a.Disabled}
	if len(ctl.offered(a.KeptOn, false)) == 0 {
		// Its Kong would take the schedule for one that starts a chat.
		k.all, k.lacks = nil, a.KeptOn
	}
	if a.Flow != nil {
		k.template, k.name = a.Flow.Template, a.Flow.Name
	}
	k.set = func(t *agentchat.FlowTemplateEntry) {
		if t == nil {
			a.Set(nil)
			return
		}
		next := &agentproto.ScheduledFlow{Template: t.ID, Name: t.Name}
		if a.Flow != nil {
			next.OneAtATime = a.Flow.OneAtATime
		}
		a.Set(next)
	}
	now := d.pickFlow(c, k)
	if a.Flow == nil {
		return
	}
	d.scheduleSwitch(c, "one-at-a-time", tx.SchedTaskFlowOneAtATime(), a.Flow.OneAtATime, a.Disabled, func(on bool) {
		next := a.Flow.Clone()
		next.OneAtATime = on
		a.Set(next)
	})
	d.hint(c, tx.SchedTaskFlowOneAtATimeHint())
	d.yesAhead(c, now, a.Flow.Allowed, a.Disabled, func(allowed []string) {
		next := a.Flow.Clone()
		next.Allowed = allowed
		a.Set(next)
	})
}

// RoutineArgs is a routine of a Bot being edited, whose runs can start a
// Workflow in place of a helper (docs/specs/workflows.md 7).
type RoutineArgs struct {
	Args
	// ServerID is the Bot's computer, which keeps the runs too.
	ServerID string
	// Flow is the Workflow it has now, nil for none.
	Flow     *agentproto.BotRoutineFlow
	Disabled bool
	Set      func(*agentproto.BotRoutineFlow)
}

// RenderRoutineField draws the field that picks the Workflow of a routine, with
// the project its runs work in: a routine has none otherwise.
func (ctl *Controller) RenderRoutineField(c *ui.Context, a RoutineArgs) {
	d, tx := ctl.pen(c, a.Theme, a.Palette, a.Tx), a.Tx
	k := flowPick{key: "routine-workflow", none: tx.BotsRoutineFlowNone(), hint: tx.BotsRoutineFlowHint(), all: ctl.offered(a.ServerID, false), lacks: a.ServerID, server: a.ServerID, off: a.Disabled}
	if a.Flow != nil {
		k.template, k.name, k.project = a.Flow.Template, a.Flow.Name, a.Flow.ProjectID
	}
	k.set = func(t *agentchat.FlowTemplateEntry) {
		if t == nil {
			a.Set(nil)
			return
		}
		next := &agentproto.BotRoutineFlow{Template: t.ID, Name: t.Name}
		if a.Flow != nil {
			next.ProjectID, next.Project = a.Flow.ProjectID, a.Flow.Project
		}
		a.Set(next)
	}
	now := d.pickFlow(c, k)
	if a.Flow == nil {
		return
	}
	d.projectField(c, a.ServerID, a.Flow.ProjectID, a.Flow.Project, true, a.Disabled, func(p Project) {
		next := a.Flow.Clone()
		next.ProjectID, next.Project = p.ID, p.Name
		a.Set(next)
	})
	d.yesAhead(c, now, a.Flow.Allowed, a.Disabled, func(allowed []string) {
		next := a.Flow.Clone()
		next.Allowed = allowed
		a.Set(next)
	})
}

// projectField is the line that picks the project a run works in, or, for what
// a Bot starts, none: then it works in the Bot's own folder. name is what the
// project was called when the list does not have it.
func (d *pen) projectField(c *ui.Context, serverID, projectID, name string, ofBot, off bool, set func(Project)) {
	tx, projects := d.tx, d.ctl.host.Projects(serverID)
	word := tx.FlowBeginNoProjects()
	switch i := slices.IndexFunc(projects, func(p Project) bool { return p.ID == projectID }); {
	case i >= 0:
		word = projects[i].Name
	case projectID != "" && name != "":
		word = name
	case ofBot:
		word = tx.FlowBeginBotFolder()
	}
	d.field(c, "project", tx.FlowBeginProject(), func() {
		d.choice(c, "project", tx.FlowBeginProject(), word, func() []kit.ActionSheetItem {
			var items []kit.ActionSheetItem
			if ofBot {
				items = []kit.ActionSheetItem{{Label: tx.FlowBeginBotFolder(), Checked: projectID == "", Run: func() { set(Project{}) }}, {Separator: true}}
			}
			for _, p := range projects {
				items = append(items, kit.ActionSheetItem{Label: p.Name, Checked: p.ID == projectID, Run: func() { set(p) }})
			}
			return items
		}).Disabled(off)
	})
}

// flowPick is what the menu that picks the Workflow of something that starts
// runs by itself goes by.
type flowPick struct {
	// key tells the menus apart, none says what happens without a Workflow,
	// and hint what a run of one is to reach.
	key, none, hint string
	// template and name are the Workflow it has now, "" for none.
	template, name string
	// server keeps the runs, in project there. all are the Workflows to pick
	// from, and lacks is the computer that offers none.
	server, project, lacks string
	all                    []agentchat.FlowTemplateEntry
	off                    bool
	// set takes what was picked, nil for none.
	set func(*agentchat.FlowTemplateEntry)
}

func (d *pen) hint(c *ui.Context, text string) {
	d.text(c, text, kit.FontCaption, kit.WeightRegular, d.tones.Tertiary).LineHeight(1.45)
}

// pickFlow draws the menu and what is to say about what is picked. It returns
// the Workflow the runs start: the project's own version where there is one.
func (d *pen) pickFlow(c *ui.Context, k flowPick) agentchat.FlowTemplateEntry {
	tx, ctl := d.tx, d.ctl
	now, there := agentchat.FlowTemplateEntry{}, false
	label := k.none
	if k.template != "" {
		label = say(tx, k.name)
		if now, there = ctl.flows().Template(k.server, k.template); there {
			label = say(tx, now.Name)
		}
	}
	b := ui.ButtonBase(c.Key(k.key)).Role(ui.RolePopUpButton).Label(tx.FlowTitle() + ": " + label).FillWidth().Disabled(k.off)
	kit.SettingsSelectLook(c, b, label)
	ctl.host.AttachMenu(c, d.p, b, k.key, tx.FlowTitle(), func() []kit.ActionSheetItem {
		items := []kit.ActionSheetItem{{Label: k.none, Checked: k.template == "", Run: func() { k.set(nil) }}, {Separator: true}}
		if k.template != "" && !there {
			items = append(items, kit.ActionSheetItem{Label: label, Checked: true, Run: func() {}})
		}
		for _, t := range k.all {
			on := k.template == t.ID
			items = append(items, kit.ActionSheetItem{Label: say(tx, t.Name), Subtitle: say(tx, t.About), Checked: on, Run: func() {
				if !on {
					k.set(&t)
				}
			}})
		}
		return items
	})
	switch {
	case k.template == "":
		if len(k.all) == 0 && !ctl.flows().Loading() {
			d.hint(c, tx.SchedTaskFlowNoneThere(ctl.host.ServerLabel(k.lacks)))
		}
		return now
	case !there && len(k.all) > 0:
		d.text(c, tx.SchedTaskFlowGone(label, ctl.host.ServerLabel(k.server)), kit.FontCaption, kit.WeightRegular, d.p.Danger).LineHeight(1.45)
	default:
		d.hint(c, k.hint)
	}
	if own, has := ctl.flows().Stands(k.server, k.template, k.project); has {
		if now = own; own.Project != nil {
			d.hint(c, tx.FlowBeginProjectVersion(d.projectName(k.server, own.Project)))
		}
	}
	return now
}

// yesAhead lists the nodes of a Workflow that cannot be undone. Each run asks
// before one of them, unless the user says yes here for all runs.
func (d *pen) yesAhead(c *ui.Context, t agentchat.FlowTemplateEntry, allowed []string, off bool, set func([]string)) {
	first := true
	for _, n := range t.Drawing.Nodes {
		if !n.Reaches || n.Off {
			continue
		}
		if first {
			first = false
			d.text(c, d.tx.SchedTaskFlowYes(), kit.FontLabel, kit.WeightMedium, d.p.Text).Margin(6, 0, 0, 0)
			d.hint(c, d.tx.SchedTaskFlowYesHint())
		}
		d.scheduleSwitch(c, "yes:"+n.ID, say(d.tx, n.Name), slices.Contains(allowed, n.ID), off, func(on bool) {
			next := slices.DeleteFunc(slices.Clone(allowed), func(id string) bool { return id == n.ID })
			if on {
				next = append(next, n.ID)
			}
			set(next)
		})
	}
}

// scheduleSwitch is a line of the field that is on or off.
func (d *pen) scheduleSwitch(c *ui.Context, key, label string, on, off bool, set func(bool)) {
	ui.Row(c.Key(key)).FillWidth().MinHeight(26).Gap(8).AlignItems(ui.Center).Children(func() {
		d.line(c, label, kit.FontLabel, kit.WeightRegular, d.tones.Secondary).Grow(1).MinWidth(0)
		if kit.SettingsSwitchKeyed(c.Key("switch"), &on).Label(label).Disabled(off).Shrink(0).Changed() {
			set(on)
		}
	})
}

// RenderScheduleTag draws the Workflow that a schedule or a routine starts, by
// its ID and the name it had. A press shows it on the Workflow side, once open
// has put away what is over it.
func (ctl *Controller) RenderScheduleTag(c *ui.Context, a Args, serverID, template, name string, open func()) {
	name, about := say(a.Tx, name), ""
	t, ok := ctl.flows().Template(serverID, template)
	if ok {
		name, about = say(a.Tx, t.Name), say(a.Tx, t.About)
	}
	kit.LinkTag(c, "schedule-workflow-tag", a.Palette, kit.WorkflowIcon, name, about).Disabled(!ok).OnClick(func() {
		open()
		ctl.lead(shown{server: t.ServerID, template: t.ID}, "")
	})
}

// ScheduleRun is where a run that a schedule started stands, for the schedule's
// line in a list.
type ScheduleRun struct {
	// State says how the run goes, and At what it is at: a node and its round,
	// or the end it came to.
	State, At string
	Tone      ui.Color
	// Mark draws the mark of the state.
	Mark func()
}

// ScheduleRun tells where a run stands, if the app knows it.
func (ctl *Controller) ScheduleRun(c *ui.Context, a Args, id string) (ScheduleRun, bool) {
	e, ok := ctl.flows().Get(id)
	if !ok {
		return ScheduleRun{}, false
	}
	d := ctl.pen(c, a.Theme, a.Palette, a.Tx)
	out := ScheduleRun{State: stateWord(a.Tx, e), At: d.templateName(e), Tone: d.tones.Secondary, Mark: func() { d.runMark(c, e) }}
	if e.State == agentproto.FlowWaiting {
		out.Tone = d.st.Pending.Mix(d.p.Text, .35)
	}
	switch {
	case e.Over():
		if e.EndName != "" && e.EndedHow != agentproto.FlowStopped {
			out.At = say(a.Tx, e.EndName)
		}
	case len(e.At) > 0:
		out.At = say(a.Tx, e.At[0])
		if e.Round > 1 {
			out.At = a.Tx.FlowRunAtRound(out.At, e.Round)
		}
	}
	return out, true
}

// stateWord is the state of a run in a word.
func stateWord(tx locales.Messages, e *agentchat.FlowEntry) string {
	switch {
	case e.State == agentproto.FlowWaiting:
		return tx.FlowRunAsks()
	case e.State == agentproto.FlowPaused:
		return tx.FlowRunPaused()
	case e.Over() && e.EndedHow == agentproto.FlowStopped:
		return tx.FlowRunStopped()
	case e.Over():
		return tx.FlowRunEnded()
	}
	return tx.FlowRunRunning()
}

// LeadToRun turns the app to the Workflow side with a run on its canvas.
func (ctl *Controller) LeadToRun(id string) { ctl.showRun(id, "") }
