package settings

import (
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// choice is a field that picks one of a few values of the draft.
func (e *editorPen) choice(key, label string, value *string, options func() []kit.SelectOption, picked func()) ui.Element {
	return pick(key, label, func() string { return *value }, options, func(to string) {
		*value = to
		if picked != nil {
			picked()
		}
	}).Disabled(e.off).Style(style.Width(style.Fill))
}

// entry is a field with a line of text of the draft.
func (e *editorPen) entry(key string, value func() *string, label, example string, width float32) *ui.TextInputElement {
	box := kit.Sentences(kit.SettingsTextField(key, live.Field(value), label, example, width))
	box.Disabled(e.off)
	return box
}

// fields are where the task runs and with what.
func (e *editorPen) fields() {
	s, d, tx := e.s, e.draft, e.tx
	e.field(tx.SchedTaskFieldProject(), func() {
		live.Show(func() bool { return len(s.scheduledTaskProjects(d)) == 0 }, func() {
			ui.Text(tx.SchedTaskErrNoProjects()).Style(style.FontSize(kit.FontLabel), style.TextColor(e.p.Danger)).Selectable()
		}, func() {
			e.choice("sched-ed-project", tx.SchedTaskFieldProject(), &d.ProjectID, func() (options []kit.SelectOption) {
				for _, proj := range s.scheduledTaskProjects(d) {
					_, id := kit.SplitServerEntityID(proj.ID)
					options = append(options, kit.SelectOption{Value: id, Label: kit.ProjectDisplayName(tx, proj)})
				}
				return options
			}, func() { d.SessionID = "" })
		})
	})
	project := func() string { return s.scheduledTaskProjectID(d) }
	e.field(tx.FlowTitle(), func() {
		live.From(project, func(project string) {
			s.host.RenderScheduleFlowField(kit.Theme(), e.p, ScheduleFlowField{
				Flow: func() *agentproto.ScheduledFlow { return d.Flow }, KeptOn: func() string { return d.ServerID }, ProjectID: project, Disabled: e.off,
				Set: func(f *agentproto.ScheduledFlow) { d.Flow = f },
			})
		})
	})
	live.Show(func() bool { return d.Flow == nil }, e.chat)
	e.who()
	e.folder()
	e.field(tx.SchedTaskFieldIssue(), func() {
		live.From(project, func(project string) {
			s.host.RenderScheduleIssueField(kit.Theme(), e.p, ScheduleIssueField{
				Issue: func() *agentproto.ScheduledIssue { return d.Issue }, ProjectID: project, Disabled: e.off,
				Set: func(i *agentproto.ScheduledIssue) { d.Issue = i },
			})
		})
	})
	e.runs()
}

// chat picks whether the runs go on in one chat, and in which.
func (e *editorPen) chat() {
	d, tx := e.draft, e.tx
	newChat := func() bool { return d.ThreadMode == agentproto.ScheduledThreadModeNewThread }
	e.field(tx.SchedTaskFieldDestination(), func() {
		e.choice("sched-ed-thread-mode", tx.SchedTaskFieldDestination(), &d.ThreadMode, live.Just([]kit.SelectOption{
			{Value: agentproto.ScheduledThreadModeNewThread, Label: tx.SchedTaskThreadModeNew()},
			{Value: agentproto.ScheduledThreadModeContinue, Label: tx.SchedTaskThreadModeContinue()},
			{Value: agentproto.ScheduledThreadModeFreshSession, Label: tx.SchedTaskThreadModeFresh()},
		}), func() {
			if newChat() {
				d.SessionID = ""
			}
		})
	})
	live.Show(func() bool { return !newChat() }, func() {
		e.field(tx.SchedTaskFieldThread(), func() {
			e.choice("sched-ed-thread", tx.SchedTaskFieldThread(), &d.SessionID, func() []kit.SelectOption {
				options := []kit.SelectOption{{Label: tx.SchedTaskThreadCreateOnFirstRun()}}
				for _, sess := range e.s.host.DestinationSessionsForProject(e.s.scheduledTaskProjectID(d), d.SessionID) {
					_, id := kit.SplitServerEntityID(sess.ID)
					name := cleanAgentLabel(strings.TrimSpace(sess.Title))
					if name == "" {
						name = tx.AgentUntitledSession()
					}
					options = append(options, kit.SelectOption{Value: id, Label: name})
				}
				return options
			}, nil)
		})
	})
}

// bound reports whether the runs go on in a chat that is there already, which
// has its own agent.
func (e *editorPen) bound() bool {
	d := e.draft
	return d.Flow == nil && d.ThreadMode != agentproto.ScheduledThreadModeNewThread && d.SessionID != ""
}

// draftAgentAt is where the agent of the draft works.
type draftAgentAt struct {
	serverID, cwd string
	disabled      bool
}

func (e *editorPen) agentAt() draftAgentAt {
	s, d := e.s, e.draft
	at := draftAgentAt{s.scheduledTaskAgentServerID(d), scheduledTaskResolvedCwd(d, s.scheduledTaskProjects(d)), e.off() || e.bound()}
	if folder, _ := kit.SplitServerEntityID(s.scheduledTaskProjectID(d)); at.serverID != kit.NormalizeServerID(folder) {
		at.cwd = "" // the folder is on the project's computer
	}
	return at
}

// who is the agent that does the work, with its model and the computer it is
// on, and what it may do. The runs of a Workflow are on the computer of its
// project.
func (e *editorPen) who() {
	s, d, tx := e.s, e.draft, e.tx
	bound, flow := live.Of(e.bound), live.Of(func() bool { return d.Flow != nil })
	fields := func(at draftAgentAt) kit.ModelRuntimeFieldsOpts {
		return kit.ModelRuntimeFieldsOpts{
			Key: "sched-ed", ServerID: at.serverID, Cwd: at.cwd,
			Engine: &d.Engine, Model: &d.Model, Effort: &d.Effort, ServiceTier: &d.ServiceTier,
			Picker: &e.ed.Picker, Disabled: at.disabled,
		}
	}
	places := func() kit.DevicePlacementOptions {
		place := kit.DevicePlacementOptions{Cards: s.host.GWMgr().DeviceNodeCards, Disabled: e.off()}
		if kit.NormalizeServerID(d.ServerID) != kit.LocalServerID {
			place.HostLabel = s.SettingsTargetLabel(tx, d.ServerID)
		}
		return place
	}
	type draftAgent struct {
		engine, runs, about string
		off                 bool
	}
	e.field(tx.FlowPanelWho(), func() {
		live.From(func() draftAgent {
			on, engine := "", agentproto.NormalizeEngine(d.Engine)
			if d.Flow == nil {
				on = kit.DevicePlacementName(tx, &d.DevicePlacement, places())
			}
			return draftAgent{engine, kit.JoinWords(on, s.ModelWords(tx, s.scheduledTaskAgentServerID(d), engine, d.Model, d.Effort)), e.about(), e.off()}
		}, func(a draftAgent) {
			line := kit.WhoLine{Key: "who", Palette: e.p, Field: true, Look: kit.WhoLook{Agent: a.engine}, Name: kit.EngineName(a.engine), Runs: a.runs, Faded: a.off}
			if !a.off {
				line.Card = &kit.WhoCard{Key: "sched-ed", Surface: kit.AgentSurfaces(1, kit.Theme(), e.p), Build: func(func()) {
					kit.RenderWhoHead(e.p, line.Look, line.Name, a.about)
					ui.Show(bound, func() { kit.RenderWhoHint(e.p, tx.SchedTaskBoundModelHint()) }, func() {
						live.From(e.agentAt, func(at draftAgentAt) { s.RenderAgentChoice(e.p, tx, fields(at)) })
					})
					ui.Show(func() bool { return !flow() }, func() {
						kit.RenderDevicePlacementPicks("sched-ed-placement", e.p, tx, &d.DevicePlacement, places)
					})
				}}
			}
			line.Render()
		})
		ui.Show(bound, func() { e.hint(tx.SchedTaskBoundModelHint()) })
	})
	live.From(e.agentAt, func(at draftAgentAt) {
		f := &modelFields{s, e.p, tx, fields(at)}
		f.RuntimeMode = &d.RuntimeMode
		f.runtimeMode()
	})
}

// about says what the agent is there for: a chat of its own every time, one
// that goes on, or the Workflow it does.
func (e *editorPen) about() string {
	switch d, tx := e.draft, e.tx; {
	case d.Flow != nil:
		return d.Flow.Name
	case d.ThreadMode == agentproto.ScheduledThreadModeContinue:
		return tx.SchedTaskThreadModeContinue()
	case d.ThreadMode == agentproto.ScheduledThreadModeFreshSession:
		return tx.SchedTaskThreadModeFresh()
	default:
		return tx.SchedTaskThreadModeNew()
	}
}

// folder picks the copy of the project that new chats work in.
func (e *editorPen) folder() {
	d, tx := e.draft, e.tx
	e.field(tx.SchedTaskFieldWorkspace(), func() {
		e.choice("sched-ed-workspace", tx.SchedTaskFieldWorkspace(), &d.WorkspaceMode, live.Just([]kit.SelectOption{
			{Value: agentproto.ScheduledWorkspaceWorktree, Label: tx.SchedTaskWorkspaceWorktree()},
			{Value: agentproto.ScheduledWorkspaceRoot, Label: tx.SchedTaskWorkspaceRoot()},
			{Value: agentproto.ScheduledWorkspaceExistingWorktree, Label: tx.SchedTaskWorkspaceExisting()},
		}), nil)
	})
	live.From(func() string { return d.WorkspaceMode }, func(mode string) {
		switch mode {
		case agentproto.ScheduledWorkspaceWorktree:
			e.field(tx.SchedTaskFieldBaseBranch(), func() {
				e.entry("sched-ed-base-ref", func() *string { return &d.BaseRef }, tx.SchedTaskFieldBaseBranch(), tx.SchedTaskFieldBaseBranchPlaceholder(), 0).Style(style.Width(style.Fill))
				ui.Row().Style(style.Width(style.Fill), style.MinHeight(26), style.Gap(8)).Children(func() {
					e.text(tx.SchedTaskFieldStartFromOrigin(), kit.FontLabel, kit.WeightRegular, e.secondary).Style(style.Grow(1), style.MinWidth(0))
					e.switchFor("sched-ed-start-origin", tx.SchedTaskFieldStartFromOrigin(), &d.StartFromOrigin)
				})
			})
		case agentproto.ScheduledWorkspaceExistingWorktree:
			e.field(tx.SchedTaskFieldCheckoutPath(), func() {
				box := e.entry("sched-ed-checkout-path", func() *string { return &d.CheckoutPath }, tx.SchedTaskFieldCheckoutPath(), tx.SchedTaskFieldCheckoutPathPlaceholder(), 0).Style(style.Width(style.Fill))
				e.wrong(draftCheckout, box)
				e.here(draftCheckout, box, nil)
			})
		}
	})
}

func scheduledTaskResolvedCwd(d *ScheduledTaskDraft, projs []agentproto.Project) string {
	if checkout := strings.TrimSpace(d.CheckoutPath); d.WorkspaceMode == agentproto.ScheduledWorkspaceExistingWorktree && checkout != "" {
		return checkout
	}
	for _, proj := range projs {
		if _, id := kit.SplitServerEntityID(proj.ID); id == d.ProjectID {
			return proj.RootPath
		}
	}
	return ""
}

// scheduledTaskAgentServerID returns the computer that runs the task's agent,
// whose agents and models the editor offers.
func (s *Controller) scheduledTaskAgentServerID(d *ScheduledTaskDraft) string {
	if d.Flow != nil {
		sid, _ := kit.SplitServerEntityID(s.scheduledTaskProjectID(d))
		return kit.NormalizeServerID(sid)
	}
	if gw, target := s.host.GWMgr(), d.DevicePlacement.Target(); gw != nil && target != "" {
		return gw.ServerIDForDevice(target)
	}
	return kit.NormalizeServerID(d.ServerID)
}

// syncScheduledTaskModels starts over with the models of the computer that is
// to run the agent now: it may not have the one that was chosen.
func (s *Controller) syncScheduledTaskModels(d *ScheduledTaskDraft) {
	sid := s.scheduledTaskAgentServerID(d)
	if sid == d.modelServer {
		return
	}
	d.modelServer = sid
	d.Model, d.Effort, d.ServiceTier = "", "", ""
	s.SchedTasks.EditorUI.Picker.Close()
	s.host.EnsureScheduledTaskModelCatalogsAsync(sid)
}

// scheduledTaskDeviceSelection names the device picked for the task.
func scheduledTaskDeviceSelection(d *ScheduledTaskDraft) *agentproto.ExecutionProfile {
	target := d.DevicePlacement.Target()
	if target == "" {
		return nil
	}
	return &agentproto.ExecutionProfile{ServerID: target}
}
