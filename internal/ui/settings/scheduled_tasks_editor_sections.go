package settings

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// fields are where the task runs and with what.
func (e *editorPen) fields(c *ui.Context) {
	s, d, tx := e.s, e.draft, e.tx
	projs := s.scheduledTaskProjects(d)
	e.field(c, tx.SchedTaskFieldProject(), func() {
		if len(projs) == 0 {
			ui.Text(c, tx.SchedTaskErrNoProjects()).FontSize(kit.FontLabel).TextColor(e.p.Danger).Selectable()
			return
		}
		options := make([]kit.SelectOption, len(projs))
		for i, proj := range projs {
			_, id := kit.SplitServerEntityID(proj.ID)
			options[i] = kit.SelectOption{Value: id, Label: s.host.ProjectDisplayName(tx, proj)}
		}
		kit.SettingsSelect(c.Key("sched-ed-project"), &d.ProjectID, options).Label(tx.SchedTaskFieldProject()).FillWidth().Disabled(e.off).
			OnChange(func() { d.SessionID = "" })
	})
	e.field(c, tx.FlowTitle(), func() {
		s.host.RenderScheduleFlowField(c, c.Theme(), e.p, ScheduleFlowField{
			Flow: d.Flow, KeptOn: d.ServerID, ProjectID: s.scheduledTaskProjectID(d), Disabled: e.off,
			Set: func(f *agentproto.ScheduledFlow) { d.Flow = f },
		})
	})
	if d.Flow == nil {
		e.chat(c)
	}
	e.agent(c, projs)
	e.place(c)
	e.folder(c)
	e.field(c, tx.SchedTaskFieldIssue(), func() {
		s.host.RenderScheduleIssueField(c, c.Theme(), e.p, ScheduleIssueField{
			Issue: d.Issue, ProjectID: s.scheduledTaskProjectID(d), Disabled: e.off,
			Set: func(i *agentproto.ScheduledIssue) { d.Issue = i },
		})
	})
}

// place picks the computer the runs are on. Those of a Workflow are on the one
// of its project.
func (e *editorPen) place(c *ui.Context) {
	s, d, tx := e.s, e.draft, e.tx
	if d.Flow != nil {
		return
	}
	e.field(c, tx.RunElsewhereRunsOn(), func() {
		host := ""
		if kit.NormalizeServerID(d.ServerID) != kit.LocalServerID {
			host = s.SettingsTargetLabel(tx, d.ServerID)
		}
		kit.RenderDevicePlacementField(c, "sched-ed-placement", e.p, tx, &d.DevicePlacement, kit.DevicePlacementOptions{
			HostLabel: host, Cards: s.host.GWMgr().DeviceNodeCards, Disabled: e.off,
		})
	})
}

// chat picks whether the runs go on in one chat, and in which.
func (e *editorPen) chat(c *ui.Context) {
	d, tx := e.draft, e.tx
	e.field(c, tx.SchedTaskFieldDestination(), func() {
		kit.SettingsSelect(c.Key("sched-ed-thread-mode"), &d.ThreadMode, []kit.SelectOption{
			{Value: agentproto.ScheduledThreadModeNewThread, Label: tx.SchedTaskThreadModeNew()},
			{Value: agentproto.ScheduledThreadModeContinue, Label: tx.SchedTaskThreadModeContinue()},
			{Value: agentproto.ScheduledThreadModeFreshSession, Label: tx.SchedTaskThreadModeFresh()},
		}).Label(tx.SchedTaskFieldDestination()).FillWidth().Disabled(e.off).OnChange(func() {
			if d.ThreadMode == agentproto.ScheduledThreadModeNewThread {
				d.SessionID = ""
			}
		})
	})
	if d.ThreadMode == agentproto.ScheduledThreadModeNewThread {
		return
	}
	options := []kit.SelectOption{{Label: tx.SchedTaskThreadCreateOnFirstRun()}}
	for _, sess := range e.s.host.DestinationSessionsForProject(e.s.scheduledTaskProjectID(d)) {
		_, id := kit.SplitServerEntityID(sess.ID)
		name := cleanAgentLabel(strings.TrimSpace(sess.Title))
		if name == "" {
			name = tx.AgentUntitledSession()
		}
		options = append(options, kit.SelectOption{Value: id, Label: name})
	}
	e.field(c, tx.SchedTaskFieldThread(), func() {
		kit.SettingsSelect(c.Key("sched-ed-thread"), &d.SessionID, options).Label(tx.SchedTaskFieldThread()).FillWidth().Disabled(e.off)
	})
}

// agent picks the model and the permissions. A chat that is there already has
// its own.
func (e *editorPen) agent(c *ui.Context, projs []agentproto.Project) {
	s, d := e.s, e.draft
	bound := d.Flow == nil && d.ThreadMode != agentproto.ScheduledThreadModeNewThread && d.SessionID != ""
	if (bound || e.off) && e.ed.Picker.Open {
		e.ed.Picker.Close()
	}
	serverID, cwd := s.scheduledTaskAgentServerID(d), scheduledTaskResolvedCwd(d, projs)
	if folder, _ := kit.SplitServerEntityID(s.scheduledTaskProjectID(d)); serverID != kit.NormalizeServerID(folder) {
		cwd = "" // the folder is on the project's computer
	}
	ui.Column(c.Key("agent")).FillWidth().Gap(6).Shrink(0).Children(func() {
		s.RenderModelRuntimeFields(c, e.p, e.tx, kit.ModelRuntimeFieldsOpts{
			Key: "sched-ed", ServerID: serverID, Cwd: cwd,
			Engine: &d.Engine, Model: &d.Model, Effort: &d.Effort, ServiceTier: &d.ServiceTier, RuntimeMode: &d.RuntimeMode,
			Picker: &e.ed.Picker, Disabled: e.off || bound,
		})
		if bound {
			e.hint(c, e.tx.SchedTaskBoundModelHint())
		}
	})
}

// folder picks the copy of the project that new chats work in.
func (e *editorPen) folder(c *ui.Context) {
	d, tx := e.draft, e.tx
	e.field(c, tx.SchedTaskFieldWorkspace(), func() {
		kit.SettingsSelect(c.Key("sched-ed-workspace"), &d.WorkspaceMode, []kit.SelectOption{
			{Value: agentproto.ScheduledWorkspaceWorktree, Label: tx.SchedTaskWorkspaceWorktree()},
			{Value: agentproto.ScheduledWorkspaceRoot, Label: tx.SchedTaskWorkspaceRoot()},
			{Value: agentproto.ScheduledWorkspaceExistingWorktree, Label: tx.SchedTaskWorkspaceExisting()},
		}).Label(tx.SchedTaskFieldWorkspace()).FillWidth().Disabled(e.off)
	})
	switch d.WorkspaceMode {
	case agentproto.ScheduledWorkspaceWorktree:
		e.field(c, tx.SchedTaskFieldBaseBranch(), func() {
			kit.SettingsTextField(c, "sched-ed-base-ref", &d.BaseRef, tx.SchedTaskFieldBaseBranch(), tx.SchedTaskFieldBaseBranchPlaceholder(), 0).FillWidth().Disabled(e.off)
			ui.Row(c).FillWidth().MinHeight(26).Gap(8).AlignItems(ui.Center).Children(func() {
				e.text(c, tx.SchedTaskFieldStartFromOrigin(), kit.FontLabel, kit.WeightRegular, e.secondary).Grow(1).MinWidth(0)
				kit.SettingsSwitchKeyed(c.Key("sched-ed-start-origin"), &d.StartFromOrigin).Label(tx.SchedTaskFieldStartFromOrigin()).Disabled(e.off).Shrink(0)
			})
		})
	case agentproto.ScheduledWorkspaceExistingWorktree:
		e.field(c, tx.SchedTaskFieldCheckoutPath(), func() {
			box := kit.SettingsTextField(c, "sched-ed-checkout-path", &d.CheckoutPath, tx.SchedTaskFieldCheckoutPath(), tx.SchedTaskFieldCheckoutPathPlaceholder(), 0).FillWidth().Disabled(e.off)
			e.wrong(draftCheckout, box)
			e.here(draftCheckout, box)
		})
	}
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
