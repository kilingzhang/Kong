package main

import (
	"cmp"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	chat "kong/internal/ui/chat"
	issuesui "kong/internal/ui/issues"
	"kong/internal/ui/kit"
	workflowsui "kong/internal/ui/workflows"
	"kong/internal/ui/workspace"
	"kong/locales"
)

// The Workflow side of the app in the window (docs/specs/workflows.md 4.6).

type workflowsUIHost struct{ a *app }

func (a *app) workflowsUI() *workflowsui.Controller {
	if a.subsystems.workflows == nil {
		a.subsystems.workflows = workflowsui.New(&workflowsUIHost{a: a})
	}
	return a.subsystems.workflows
}

func (h *chatHost) ShownFlow() string { return h.a.workflowsUI().Place() }

// renderWorkflowDialogs draws the dialogs of Workflows over the app: the
// sheet that starts a run opens from the Workflow side and from a task.
func (a *app) renderWorkflowDialogs(c *ui.Context, t *ui.Theme, p kit.Palette) {
	a.workflowsUI().RenderDialogs(c, workflowsui.Args{Theme: t, Palette: p, Tx: a.tx(c)})
}

// The Workflow line of a chat (docs/specs/workflows.md 7).

// RenderFlowLine draws the runs that a chat started, or the Bot whose chat it
// is. A chat that is part of another and one that does a node have none.
func (h *chatHost) RenderFlowLine(c *ui.Context, t *ui.Theme, p kit.Palette, blk *kit.UIBlock, sess agentproto.Session, width float32) {
	owner, ok := sess.FlowOwner()
	if !ok || blk == nil {
		return
	}
	if owner.Kind == agentproto.FlowOwnerChat {
		_, owner.ID = splitServerEntityID(sess.ID)
	}
	h.a.workflowsUI().RenderOwner(c, workflowsui.OwnerArgs{
		Args: workflowsui.Args{Theme: t, Palette: p, Tx: h.a.tx(c), W: width}, Place: "chat:" + blk.ID, Owner: owner, Fixed: true, Compact: true, Fold: true,
	})
}

// FlowStart is what the message box of a chat starts a Workflow with.
func (h *chatHost) FlowStart() chat.FlowStart { return h.a.workflowsUI() }

// StartBotWorkflow opens the sheet that starts a run for a Bot, which works as
// the Bot's agent does. The user says its project there: the chat of a Bot
// stands in none.
func (h *chatHost) StartBotWorkflow(blk *kit.UIBlock) {
	if blk == nil {
		return
	}
	sess, ok := h.a.chatCtrl().AgentFindSession(blk.SessionID)
	if !ok {
		return
	}
	owner, ok := sess.FlowOwner()
	if !ok || owner.Kind != agentproto.FlowOwnerBot {
		return
	}
	sid, raw := splitServerEntityID(sess.ID)
	sel := sess.EffectiveUserSelection()
	h.a.workflowsUI().HandOver(workflowsui.OwnerArgs{
		Owner: owner, ServerID: normalizeServerID(sid), From: raw, Mode: sess.RuntimeModeFor(""),
		Who: agentproto.FlowAgent{Agent: agentproto.EngineForProfile(sel), Model: sel.Model, Effort: sel.Effort, ServiceTier: sel.ServiceTier},
	})
}

// The Workflow part of a task (docs/specs/tasks.md 10.5).

func (h *issuesUIHost) OwnRun(issueID string, run agentproto.Resource) bool {
	e, ok := h.a.flows().Get(run.ID)
	return ok && e.Owner.Kind == agentproto.FlowOwnerTask && e.Owner.ID == issueID
}

func (h *issuesUIHost) FlowWord(tx locales.Messages, text string) string {
	return workflowsui.Say(tx, text)
}

// RenderWorkflow draws what a task shows of the Workflow it is handed to. A
// new run goes to the computer of the task's project where that is in reach,
// and to the task's home otherwise.
func (h *issuesUIHost) RenderWorkflow(c *ui.Context, o issuesui.WorkflowOpts) {
	e := o.Task
	args := workflowsui.OwnerArgs{
		Args:  workflowsui.Args{Theme: o.Theme, Palette: o.Palette, Tx: o.Tx, W: o.W, H: o.H},
		Place: o.Place, Owner: agentproto.FlowOwner{Kind: agentproto.FlowOwnerTask, Device: e.Home, ID: e.ID, Title: e.Title},
		Wanted: e.Title, ServerID: normalizeServerID(e.ServerID), Fixed: o.Fixed, Compact: o.Compact,
	}
	if p := e.Project; p != nil {
		if sid := h.serverID(p.Device); sid != "" && h.a.gwMgr().HasControlBackendFor(sid) {
			args.ServerID, args.ProjectID = sid, p.ID
		}
	}
	h.a.workflowsUI().RenderOwner(c, args)
}

// ShowWorkflowsPage turns to the Workflow page with what place names, or as
// the page was for "".
func (h *chatHost) ShowWorkflowsPage(place string) {
	h.a.workflowsUI().Show(place)
	h.a.showSide(kit.WindowKindWorkflows)
}

func (h *workspaceHost) RenderWorkflowsPane(c *ui.Context, t *ui.Theme, p kit.Palette, a workspace.WorkflowsPaneArgs) {
	ws := h.a.wsCtrl()
	phone := ws.UsesPhoneSessionRoot()
	list, _, _, _ := kit.MainSurfaces(h.a.material, ws.IsDesktopPlatform(), t, p)
	h.a.workflowsUI().RenderPage(c, workflowsui.PageArgs{
		Args:    workflowsui.Args{Theme: t, Palette: p, Tx: h.a.tx(c), W: a.Width, H: a.Height},
		HeaderH: a.HeaderH, Left: a.Left, Right: a.Right, Lead: a.Lead, Drag: ws.IsDesktopPlatform(), Surface: list, Back: a.Back, Phone: phone,
	})
	if phone && !ws.NavA.PhoneOnSessionList && !h.a.workflowsUI().Opened() {
		// The phone's screen is a run's or a Workflow's, and that is gone.
		h.a.agentRunOnMain(func() {
			if !ws.NavA.PhoneOnSessionList && ws.EnsureLayout().InWorkflows() && !h.a.workflowsUI().Opened() {
				h.a.showSide(kit.WindowKindWorkflows)
			}
		})
	}
}

// MobileRenderWorkflows draws the Workflow page of the phone's Tasks tab.
func (h *workspaceHost) MobileRenderWorkflows(c *ui.Context, t *ui.Theme, p kit.Palette, a workspace.PhoneTasksArgs) {
	h.a.workflowsUI().RenderPhoneTab(c, workflowsui.PhoneArgs{
		Args: workflowsui.Args{Theme: t, Palette: p, Tx: h.a.tx(c), W: a.Width}, Left: a.Left, Right: a.Right, Bottom: a.Bottom,
		Scroll: a.Scroll, Refresh: a.Refresh,
	})
}

func (h *workspaceHost) MobileStartWorkflow() { h.a.workflowsUI().Compose(h.a.msg()) }

// The message box of the Workflow page, which is that of a new chat.

func (h *workflowsUIHost) RenderStart(c *ui.Context, a workflowsui.StartArgs) {
	h.a.chatCtrl().RenderFlowPageBox(c, chat.FlowPageBox{Theme: a.Theme, Palette: a.Palette, Tx: a.Tx, Pick: a.Pick, Width: a.W})
}

func (h *workflowsUIHost) FocusStart() { h.a.chatCtrl().FocusFlowPage() }

func (h *workflowsUIHost) StartsIn() (string, workflowsui.Project) {
	proj, ok := h.a.chatCtrl().FlowPageProject()
	if !ok {
		return "", workflowsui.Project{}
	}
	sid, raw := splitServerEntityID(proj.ID)
	return normalizeServerID(sid), workflowsui.Project{ID: raw, Name: kit.ProjectDisplayName(h.a.msg(), proj)}
}

func (h *workflowsUIHost) StartIn(serverID, projectID string) {
	h.a.chatCtrl().SetFlowPageProject(qualifyServerEntityID(normalizeServerID(serverID), projectID))
}

// ScheduleWorkflow opens a new scheduled task that starts a Workflow.
func (h *workflowsUIHost) ScheduleWorkflow(serverID, projectID string, f agentproto.ScheduledFlow) {
	sid := normalizeServerID(serverID)
	h.a.openScheduledTasks(sid, "")
	h.a.settingsCtrl().OpenNewWorkflowSchedule(sid, projectID, f)
}

func (h *workflowsUIHost) Flows() *agentchat.FlowsController { return h.a.flows() }

func (h *workflowsUIHost) Rev() uint64 {
	cc := h.a.chatCtrl()
	return cc.State.Index.Revision + cc.IndexMutationSeq() + cc.GatewayStateRev()
}

func (h *workflowsUIHost) ServerLabel(serverID string) string {
	return (&issuesUIHost{a: h.a}).label(normalizeServerID(serverID))
}

func (h *workflowsUIHost) Devices() []workflowsui.Device {
	return slices.DeleteFunc(h.computers(), func(d workflowsui.Device) bool { return d.Away })
}

// computers are the user's computers, in reach or not, the one the app runs on
// first.
func (h *workflowsUIHost) computers() []workflowsui.Device {
	gw := h.a.gwMgr()
	var out []workflowsui.Device
	if id := gw.DeviceForServer(localServerID); id != "" {
		out = append(out, workflowsui.Device{
			ServerID: localServerID, ID: id, Label: h.ServerLabel(localServerID), Here: h.a.wsCtrl().IsDesktopPlatform(), Away: !gw.HasControlBackendFor(localServerID),
		})
	}
	for _, rec := range gw.RemoteHostsSnapshot() {
		sid := normalizeServerID(gw.ServerIDForDevice(rec.HostID))
		if rec.HostID == "" || rec.Disabled || slices.ContainsFunc(out, func(d workflowsui.Device) bool { return d.ServerID == sid }) {
			continue
		}
		out = append(out, workflowsui.Device{ServerID: sid, ID: rec.HostID, Label: h.ServerLabel(sid), Away: !gw.HasControlBackendFor(sid)})
	}
	return out
}

func (h *workflowsUIHost) Computer(ref string) (workflowsui.Device, bool) {
	all := h.computers()
	at := slices.IndexFunc(all, func(d workflowsui.Device) bool { return strings.EqualFold(d.ID, ref) })
	if at < 0 {
		at = slices.IndexFunc(all, func(d workflowsui.Device) bool { return strings.EqualFold(d.Label, ref) })
	}
	if at < 0 {
		return workflowsui.Device{ID: ref, Label: h.ServerLabel(h.a.gwMgr().ServerIDForDevice(ref)), Away: true}, false
	}
	return all[at], true
}

func (h *workflowsUIHost) Projects(serverID string) []workflowsui.Project {
	serverID = normalizeServerID(serverID)
	var out []workflowsui.Project
	used := map[string]int64{}
	for _, proj := range h.a.chatCtrl().State.Index.Projects {
		sid, raw := splitServerEntityID(proj.ID)
		if proj.IsSystem() || proj.IsElsewhere() || normalizeServerID(sid) != serverID {
			continue
		}
		used[raw] = max(h.a.prefs.Composer.ProjectUsedAt[proj.ID], proj.UpdatedAt)
		out = append(out, workflowsui.Project{ID: raw, Name: kit.ProjectDisplayName(h.a.msg(), proj)})
	}
	slices.SortStableFunc(out, func(x, y workflowsui.Project) int { return cmp.Compare(used[y.ID], used[x.ID]) })
	return out
}

func (h *workflowsUIHost) LacksGit(serverID, projectID string) bool {
	cc := h.a.chatCtrl()
	proj, ok := cc.AgentFindProject(qualifyServerEntityID(normalizeServerID(serverID), projectID))
	return ok && cc.AgentProjectLacksGit(proj)
}

// ProjectAgent is what the last chat of a project ran on: a node that names
// no agent gets the same from its computer. Codex where no chat says.
func (h *workflowsUIHost) ProjectAgent(serverID, projectID string) agentproto.FlowAgent {
	pid := qualifyServerEntityID(normalizeServerID(serverID), projectID)
	var last agentproto.Session
	for _, sess := range h.a.chatCtrl().State.Index.Sessions {
		if sess.ProjectID == pid && sess.Lineage.Kind == agentproto.LineageKindRoot && sess.BotID == "" && sess.UpdatedAt > last.UpdatedAt {
			last = sess
		}
	}
	sel := last.EffectiveUserSelection()
	if engine := agentproto.EngineForProfile(sel); last.ID != "" && engine != "" {
		return agentproto.FlowAgent{Agent: engine, Model: sel.Model, Effort: sel.Effort, ServiceTier: sel.ServiceTier}
	}
	return agentproto.FlowAgent{Agent: agentproto.EngineCodex}
}

func (h *workflowsUIHost) UserPicture() kit.UserPicture { return h.a.userPicture() }

func (h *workflowsUIHost) Moved() {
	if ws := h.a.wsCtrl(); ws.UsesPhoneSessionRoot() && (ws.NavA.PhoneOnSessionList || ws.EnsureLayout().InWorkflows()) {
		// The phone's list and a run or a Workflow are two screens.
		h.a.showSide(kit.WindowKindWorkflows)
		return
	}
	h.a.chatCtrl().RecordWorkspaceNav()
	h.a.invalidateAllWindows()
}

func (h *workflowsUIHost) Settled() { h.a.chatCtrl().AmendWorkspaceNav() }

func (h *workflowsUIHost) ShowSide() { h.a.showSide(kit.WindowKindWorkflows) }

// OpenChat shows the session of a node beside the canvas, or in the sessions
// where the page has no room beside it.
func (h *workflowsUIHost) OpenChat(serverID string, ref agentproto.SessionRef) bool {
	sid := normalizeServerID(serverID)
	if ref.Device != "" {
		sid = normalizeServerID(h.a.gwMgr().ServerIDForDevice(ref.Device))
	}
	id := qualifyServerEntityID(sid, ref.SessionID)
	cc, ws := h.a.chatCtrl(), h.a.wsCtrl()
	if _, ok := cc.AgentFindSessionAny(id); !ok {
		return false
	}
	wl := ws.EnsureLayout()
	page := wl.PageBlock(wl.SideWindow(kit.WindowKindWorkflows))
	if page == nil || !wl.InWorkflows() || ws.UsesPhoneSessionRoot() || ws.OpenRightPanelSurface(page.ID, workspace.RPKindChat, id) == "" {
		cc.BindActivePaneToSession(id)
		return true
	}
	cc.AgentMarkSessionRead(id)
	return true
}

// ownerServer is the computer that keeps what a run of serverID belongs to.
func (h *workflowsUIHost) ownerServer(serverID string, owner agentproto.FlowOwner) string {
	if owner.Device != "" {
		serverID = h.a.gwMgr().ServerIDForDevice(owner.Device)
	}
	return normalizeServerID(serverID)
}

func (h *workflowsUIHost) OpenOwner(serverID string, owner agentproto.FlowOwner) {
	switch owner.Kind {
	case agentproto.FlowOwnerTask:
		h.a.showTasks(owner.ID)
		h.a.invalidateAllWindows()
	case agentproto.FlowOwnerChat:
		h.OpenChat(serverID, agentproto.SessionRef{Device: owner.Device, SessionID: owner.ID})
	case agentproto.FlowOwnerSchedule:
		h.a.openScheduledTasks(h.ownerServer(serverID, owner), owner.ID)
	case agentproto.FlowOwnerBot:
		if b, ok := h.a.bots().Find(h.ownerServer(serverID, owner), owner.ID); ok {
			h.a.openBotChat(b.ChatSessionID)
			h.a.invalidateAllWindows()
		}
	}
}

func (h *workflowsUIHost) HasOwner(serverID string, owner agentproto.FlowOwner) bool {
	sid, ok := h.ownerServer(serverID, owner), false
	switch owner.Kind {
	case agentproto.FlowOwnerTask:
		_, ok = h.a.issues().Get(owner.ID)
	case agentproto.FlowOwnerChat:
		_, ok = h.a.chatCtrl().AgentFindSessionAny(qualifyServerEntityID(sid, owner.ID))
	case agentproto.FlowOwnerBot:
		_, ok = h.a.bots().Find(sid, owner.ID)
	case agentproto.FlowOwnerSchedule:
		// The schedules are read once something shows them.
		st := h.a.scheduledTasks().StateForServer(sid)
		ok = !st.Loaded || slices.ContainsFunc(st.Tasks, func(t agentproto.ScheduledTask) bool { return t.ID == owner.ID })
	}
	return ok
}

func (h *workflowsUIHost) QueueToast(kind, title, detail string) {
	h.a.shell().QueueToast(kind, title, detail)
}
func (h *workflowsUIHost) FormatError(err error) string { return h.a.gwMgr().FormatAppError(err) }
func (h *workflowsUIHost) LoadAgents(serverID string) {
	h.a.scheduledTasks().EnsureModelCatalogsAsync(normalizeServerID(serverID))
}
func (h *workflowsUIHost) RenderAgentFields(c *ui.Context, p kit.Palette, o kit.ModelRuntimeFieldsOpts) {
	h.a.settingsCtrl().RenderModelRuntimeFields(c, p, h.a.tx(c), o)
}
func (h *workflowsUIHost) Agents(serverID string) []string {
	var out []string
	for _, engine := range agentproto.AgentEngines {
		if has, _ := h.a.settingsCtrl().EngineInstalledStatusForServer(serverID, engine); has {
			out = append(out, engine)
		}
	}
	return out
}
func (h *workflowsUIHost) AttachMenu(c *ui.Context, p kit.Palette, btn ui.Element, key, title string, build func() []kit.ActionSheetItem) {
	h.a.wsCtrl().AttachAdaptiveMenuButtonLazy(c, p, btn, key, title, build)
}
func (h *workflowsUIHost) AttachContextMenu(c *ui.Context, p kit.Palette, el ui.Element, key, title string, build func() []kit.ActionSheetItem) {
	h.a.wsCtrl().AttachAdaptiveContextMenuLazy(c, p, el, key, title, build)
}

func (h *workflowsUIHost) AgentTones(t *ui.Theme, p kit.Palette) kit.AgentTones {
	return h.a.agentChatTones(t, p)
}
func (h *workflowsUIHost) Material() int          { return h.a.material }
func (h *workflowsUIHost) Motion() int            { return h.a.motion }
func (h *workflowsUIHost) MonoFontFamily() string { return h.a.monoFontFamily() }
func (h *workflowsUIHost) ConfigureAdaptiveDialog(c *ui.Context, backdrop, panel ui.Element, maxW float32) (sheet bool, width float32) {
	return h.a.wsCtrl().ConfigureAdaptiveDialog(c, backdrop, panel, maxW)
}
func (h *workflowsUIHost) StyleAdaptiveDialogPanel(c *ui.Context, panel ui.Element, opts kit.AdaptiveDialogPanelOpts) {
	h.a.wsCtrl().StyleAdaptiveDialogPanel(c, panel, opts)
}
func (h *workflowsUIHost) BindAdaptiveSheetGesture(c *ui.Context, backdrop, panel ui.Element, opts kit.AdaptiveSheetGestureOpts) bool {
	return h.a.wsCtrl().BindAdaptiveSheetGesture(c, backdrop, panel, opts)
}
