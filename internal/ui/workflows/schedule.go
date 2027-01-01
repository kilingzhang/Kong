package workflows

import (
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// ScheduleArgs is a schedule being edited, whose runs can start a Workflow in
// place of a chat (docs/specs/workflows.md 7).
type ScheduleArgs struct {
	Args
	Now func() Scheduled
	Set func(*agentproto.ScheduledFlow)
}

// Scheduled is that schedule as it is now.
type Scheduled struct {
	// KeptOn is the computer that keeps the schedule. ServerID is the one that
	// has its project, which keeps its runs, and ProjectID the project there.
	KeptOn, ServerID, ProjectID string
	// Flow is the Workflow it has now, nil for none.
	Flow     *agentproto.ScheduledFlow
	Disabled bool
}

// RenderScheduleField draws the field that picks the Workflow of a schedule,
// and under it what the runs do when nobody is there to answer.
func (ctl *Controller) RenderScheduleField(a ScheduleArgs) {
	d, tx := ctl.pen(a.Theme, a.Palette, a.Tx), a.Tx
	live.From(a.Now, func(at Scheduled) {
		k := flowPick{key: "schedule-workflow", none: tx.SchedTaskFlowNone(), hint: tx.SchedTaskFlowHint(), from: at.ServerID, server: at.ServerID, project: at.ProjectID, off: at.Disabled}
		if live.Read(func() bool { return len(ctl.offered(at.KeptOn, false)) == 0 }) {
			// Its Kong would take the schedule for one that starts a chat.
			k.from = at.KeptOn
		}
		if at.Flow != nil {
			k.template, k.name = at.Flow.Template, at.Flow.Name
		}
		// change hands over the Workflow it has with something about it changed.
		change := func(do func(*agentproto.ScheduledFlow)) {
			next := at.Flow.Clone()
			do(next)
			a.Set(next)
		}
		k.set = func(t *agentchat.FlowTemplateEntry) {
			if t == nil {
				a.Set(nil)
				return
			}
			next := &agentproto.ScheduledFlow{Template: t.ID, Name: t.Name}
			if at.Flow != nil {
				next.OneAtATime = at.Flow.OneAtATime
			}
			a.Set(next)
		}
		now := d.pickFlow(k)
		if at.Flow == nil {
			return
		}
		d.scheduleSwitch("one-at-a-time", tx.SchedTaskFlowOneAtATime(), at.Disabled, func() bool {
			f := a.Now().Flow
			return f != nil && f.OneAtATime
		}, func(on bool) {
			change(func(f *agentproto.ScheduledFlow) { f.OneAtATime = on })
		})
		d.hint(tx.SchedTaskFlowOneAtATimeHint())
		d.yesAhead(now, at.Disabled, func() []string {
			if f := a.Now().Flow; f != nil {
				return f.Allowed
			}
			return nil
		}, func(allowed []string) {
			change(func(f *agentproto.ScheduledFlow) { f.Allowed = allowed })
		})
	})
}

// RoutineArgs is a routine of a Bot being edited, whose runs can start a
// Workflow in place of a helper (docs/specs/workflows.md 7).
type RoutineArgs struct {
	Args
	// ServerID is the Bot's computer, which keeps the runs too.
	ServerID string
	Now      func() Routine
	Set      func(*agentproto.BotRoutineFlow)
}

// Routine is that routine as it is now.
type Routine struct {
	// Flow is the Workflow it has, nil for none.
	Flow     *agentproto.BotRoutineFlow
	Disabled bool
}

// RenderRoutineField draws the field that picks the Workflow of a routine, with
// the project its runs work in: a routine has none otherwise.
func (ctl *Controller) RenderRoutineField(a RoutineArgs) {
	d, tx := ctl.pen(a.Theme, a.Palette, a.Tx), a.Tx
	live.From(a.Now, func(at Routine) {
		flow, off := at.Flow, at.Disabled
		k := flowPick{key: "routine-workflow", none: tx.BotsRoutineFlowNone(), hint: tx.BotsRoutineFlowHint(), from: a.ServerID, server: a.ServerID, off: off}
		if flow != nil {
			k.template, k.name, k.project = flow.Template, flow.Name, flow.ProjectID
		}
		change := func(do func(*agentproto.BotRoutineFlow)) {
			next := flow.Clone()
			do(next)
			a.Set(next)
		}
		k.set = func(t *agentchat.FlowTemplateEntry) {
			if t == nil {
				a.Set(nil)
				return
			}
			next := &agentproto.BotRoutineFlow{Template: t.ID, Name: t.Name}
			if flow != nil {
				next.ProjectID, next.Project = flow.ProjectID, flow.Project
			}
			a.Set(next)
		}
		picked := d.pickFlow(k)
		if flow == nil {
			return
		}
		d.projectField(a.ServerID, flow.ProjectID, flow.Project, off, func(p Project) {
			change(func(f *agentproto.BotRoutineFlow) { f.ProjectID, f.Project = p.ID, p.Name })
		})
		d.yesAhead(picked, off, func() []string {
			if f := a.Now().Flow; f != nil {
				return f.Allowed
			}
			return nil
		}, func(allowed []string) {
			change(func(f *agentproto.BotRoutineFlow) { f.Allowed = allowed })
		})
	})
}

// projectField is the line that picks the project a run of a Bot works in, or
// none: then it works in the Bot's own folder. name is what the project was
// called when the list does not have it.
func (d *pen) projectField(serverID, projectID, name string, off bool, set func(Project)) {
	tx, projects := d.tx, live.Read(func() []Project { return d.ctl.host.Projects(serverID) })
	word := tx.FlowBeginBotFolder()
	switch i := slices.IndexFunc(projects, func(p Project) bool { return p.ID == projectID }); {
	case i >= 0:
		word = projects[i].Name
	case projectID != "" && name != "":
		word = name
	}
	d.field("project", tx.FlowBeginProject(), func() {
		pick := d.choice("project", tx.FlowBeginProject(), word).Disabled(off)
		d.ctl.host.AttachMenu(d.p, pick, "flows-project", tx.FlowBeginProject(), func() []kit.ActionSheetItem {
			items := []kit.ActionSheetItem{{Label: tx.FlowBeginBotFolder(), Checked: projectID == "", Run: func() { set(Project{}) }}, {Separator: true}}
			for _, p := range projects {
				items = append(items, kit.ActionSheetItem{Label: p.Name, Checked: p.ID == projectID, Run: func() { set(p) }})
			}
			return items
		})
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
	// server keeps the runs, in project there. The Workflows to pick are those
	// that from offers.
	server, project, from string
	off                   bool
	// set takes what was picked, nil for none.
	set func(*agentchat.FlowTemplateEntry)
}

func (d *pen) hint(text string) {
	d.text(text, kit.FontCaption, kit.WeightRegular, d.tones.Tertiary).Style(s.LineHeight(1.45))
}

// pickFlow draws the menu and what is to say about what is picked. It returns
// the Workflow the runs start: the project's own version where there is one.
func (d *pen) pickFlow(k flowPick) agentchat.FlowTemplateEntry {
	tx, ctl := d.tx, d.ctl
	type offer struct {
		all        []agentchat.FlowTemplateEntry
		now, own   agentchat.FlowTemplateEntry
		there, has bool
		loading    bool
	}
	at := live.Read(func() offer {
		o := offer{all: ctl.offered(k.from, false), loading: ctl.flows().Loading()}
		if k.template != "" {
			o.now, o.there = ctl.flows().Template(k.server, k.template)
			o.own, o.has = ctl.flows().Stands(k.server, k.template, k.project)
		}
		return o
	})
	label := k.none
	switch {
	case at.there:
		label = say(tx, at.now.Name)
	case k.template != "":
		label = say(tx, k.name)
	}
	b := ui.ButtonBase().Key(k.key).Role(ui.RolePopUpButton).Label(tx.FlowTitle() + ": " + label).Style(wide).Disabled(k.off)
	kit.SettingsSelectLook(b, live.Just(label))
	ctl.host.AttachMenu(d.p, b, k.key, tx.FlowTitle(), func() []kit.ActionSheetItem {
		items := []kit.ActionSheetItem{{Label: k.none, Checked: k.template == "", Run: func() { k.set(nil) }}, {Separator: true}}
		if k.template != "" && !at.there {
			items = append(items, kit.ActionSheetItem{Label: label, Checked: true, Run: func() {}})
		}
		for _, t := range at.all {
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
		if len(at.all) == 0 && !at.loading {
			d.hint(tx.SchedTaskFlowNoneThere(ctl.host.ServerLabel(k.from)))
		}
		return at.now
	case !at.there && len(at.all) > 0:
		d.text(tx.SchedTaskFlowGone(label, ctl.host.ServerLabel(k.server)), kit.FontCaption, kit.WeightRegular, d.p.Danger).Style(s.LineHeight(1.45))
	default:
		d.hint(k.hint)
	}
	if !at.has {
		return at.now
	}
	if at.own.Project != nil {
		d.hint(tx.FlowBeginProjectVersion(d.projectName(k.server, at.own.Project)))
	}
	return at.own
}

// yesAhead lists the nodes of a Workflow that cannot be undone. Each run asks
// before one of them, unless the user says yes here for all runs.
func (d *pen) yesAhead(t agentchat.FlowTemplateEntry, off bool, allowed func() []string, set func([]string)) {
	first := true
	for _, n := range t.Drawing.Nodes {
		if !n.Reaches || n.Off {
			continue
		}
		if first {
			first = false
			d.text(d.tx.SchedTaskFlowYes(), kit.FontLabel, kit.WeightMedium, d.p.Text).Style(s.Margin(6, 0, 0, 0))
			d.hint(d.tx.SchedTaskFlowYesHint())
		}
		d.scheduleSwitch("yes:"+n.ID, say(d.tx, n.Name), off, func() bool { return slices.Contains(allowed(), n.ID) }, func(on bool) {
			next := slices.DeleteFunc(slices.Clone(allowed()), func(id string) bool { return id == n.ID })
			if on {
				next = append(next, n.ID)
			}
			set(next)
		})
	}
}

// scheduleSwitch is a line of the field that is on or off.
func (d *pen) scheduleSwitch(key, label string, off bool, on func() bool, set func(bool)) {
	ui.Row().Key(key).Style(wide, s.MinHeight(26), s.Gap(8), middle).Children(func() {
		d.line(label, kit.FontLabel, kit.WeightRegular, d.tones.Secondary).Style(s.Grow(1), s.MinWidth(0))
		d.toggle(label, on, set).Disabled(off)
	})
}

// RenderScheduleTag draws the Workflow that a schedule or a routine starts, by
// its ID and the name it had. A press shows it on the Workflow side, once open
// has put away what is over it.
func (ctl *Controller) RenderScheduleTag(a Args, serverID, template, name string, open func()) {
	type tag struct {
		at          shown
		name, about string
	}
	live.From(func() tag {
		if t, ok := ctl.flows().Template(serverID, template); ok {
			return tag{shown{server: t.ServerID, template: t.ID}, say(a.Tx, t.Name), say(a.Tx, t.About)}
		}
		return tag{name: say(a.Tx, name)}
	}, func(now tag) {
		kit.LinkTag("schedule-workflow-tag", a.Palette, kit.WorkflowIcon, now.name, now.about).Disabled(now.at == shown{}).OnClick(func() {
			open()
			ctl.lead(now.at, "")
		})
	})
}

// ScheduleRun is where a run that a schedule started stands, for the schedule's
// line in a list.
type ScheduleRun struct {
	// State says how the run goes, and At what it is at: a node and its round,
	// or the end it came to.
	State, At string
	Tone      s.Color
	// Mark draws the mark of the state.
	Mark func()
}

// ScheduleRun tells where a run stands, if the app knows it.
func (ctl *Controller) ScheduleRun(a Args, id string) (ScheduleRun, bool) {
	e, ok := ctl.flows().Get(id)
	if !ok {
		return ScheduleRun{}, false
	}
	d := ctl.pen(a.Theme, a.Palette, a.Tx)
	out := ScheduleRun{State: stateWord(a.Tx, e), At: d.templateName(e), Tone: d.tones.Secondary, Mark: func() { d.runMark(e) }}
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
