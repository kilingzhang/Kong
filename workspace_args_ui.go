package main

import (
	"context"
	"os"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	orchestratorui "kong/internal/ui/orchestrator"
	threaddetails "kong/internal/ui/threaddetails"
	"kong/locales"
)

type adaptiveSheetGestureArgs struct {
	key         string
	sheet       bool
	open        *bool
	onDismiss   func()
	baseAlpha   float32
	borderColor ui.Color
}

type splitTreeLeafOpts struct {
	targetBlockID string
	newBlockID    string
	direction     string
	newFirst      bool
	splitID       string
	firstLeafID   string
	secondLeafID  string
	percent       float32
}

type floatingLayerRenderArgs struct {
	t   *ui.Theme
	p   kit.Palette
	m   kit.UIMetrics
	wl  *workspaceLayout
	win *WorkspaceWindow
	fl  *WindowLayer
	z   int
}

type phoneRootNavArgs struct {
	t       *ui.Theme
	p       kit.Palette
	m       kit.UIMetrics
	vp      kit.ViewportProfile
	windowW float32
	h       float32
}

type adaptiveDialogPanelOpts struct {
	sheet         bool
	borderColor   ui.Color
	desktopRadius float32
	topPad        float32
	horizPad      float32
	bottomPad     float32
}

type rightPanelBlockOpts struct {
	t                  *ui.Theme
	p                  kit.Palette
	m                  kit.UIMetrics
	fadeContent        bool
	contentPaneW       float32
	reserveTitleBarRgt bool
}

type scheduledPromptCardArgs struct {
	tones       agentTones
	p           kit.Palette
	tx          locales.Messages
	sv          *agentSessionView
	blockID     string
	sessionID   string
	projectRoot string
	item        *agentRenderItem
	paneW       float32
}

type desktopWorkspaceArgs struct {
	t       *ui.Theme
	p       kit.Palette
	m       kit.UIMetrics
	windowW float32
	h       float32
}

type agentHeaderContextMenuArgs struct {
	p               kit.Palette
	tx              locales.Messages
	wl              *workspaceLayout
	win             *WorkspaceWindow
	layer           *WindowLayer
	blk             *UIBlock
	isTiled         bool
	isSingleInLayer bool
}

func (a *app) threadDetails() *threaddetails.Controller {
	if a.subsystems.threadDetails == nil {
		a.subsystems.threadDetails = threaddetails.NewController(&threadDetailsHost{a: a})
	}
	return a.subsystems.threadDetails
}

func tdBlockRef(blk *UIBlock) threaddetails.BlockRef {
	if blk == nil {
		return threaddetails.BlockRef{}
	}
	return threaddetails.BlockRef{
		ID:         blk.ID,
		ProjectID:  blk.ProjectID,
		SessionID:  blk.SessionID,
		LastBounds: blk.lastBounds,
	}
}

func (a *app) fillTDHeaderActionsArgs(
	wl *workspaceLayout, win *WorkspaceWindow, blk *UIBlock, args threaddetails.HeaderActionsArgs,
) threaddetails.HeaderActionsArgs {
	args.Block = tdBlockRef(blk)
	args.TermOpen = a.findOwnedTerminalBlock(win, blk) != nil
	args.RightPanelOpen = a.findOwnedRightPanelBlock(win, blk) != nil && (win == nil || win.ZoomedBlockID != blk.ID)
	args.HiddenRightPanelTabs = a.hiddenRightPanelTabCount(win, blk)
	args.OnClosePane = func() {
		wl.closeBlock(blk.ID)
		a.syncAgentAttachments()
		a.recordWorkspaceNav()
	}
	return args
}

type threadDetailsHost struct{ a *app }

func (h *threadDetailsHost) PaneState(blockID string, create bool) threaddetails.PaneState {
	if create {
		return h.a.agent.ensurePaneView(blockID).tdState()
	}
	return h.a.agent.panes[blockID].tdState()
}
func (h *threadDetailsHost) BlockEffectiveServerAndRoot(blockID string) (string, string, agentproto.Project, bool) {
	blk := h.a.ensureLayout().Blocks[blockID]
	return h.a.agentBlockEffectiveServerAndRoot(blk)
}
func (h *threadDetailsHost) FindProject(id string) (agentproto.Project, bool) {
	return h.a.agentFindProject(id)
}
func (h *threadDetailsHost) UserProjects() []agentproto.Project { return h.a.agentUserProjects() }
func (h *threadDetailsHost) ProjectDisplayName(tx locales.Messages, p agentproto.Project) string {
	return h.a.projectDisplayName(tx, p)
}
func (h *threadDetailsHost) FindSession(id string) (agentproto.Session, bool) {
	return h.a.agentFindSession(id)
}
func (h *threadDetailsHost) SessionViewInfo(sessionID string) threaddetails.SessionViewInfo {
	sv := h.a.agent.sessions[sessionID]
	if sv == nil {
		return threaddetails.SessionViewInfo{}
	}
	return threaddetails.SessionViewInfo{
		Status:          sv.status,
		HasItems:        len(sv.items) > 0 || len(sv.schedUI.schedulerEvents) > 0,
		ForceRefreshing: sv.hydration.forceRefreshing,
		Orchestrator:    sv.orchestrator,
		TokenUsage:      sv.tokenUsage,
	}
}
func (h *threadDetailsHost) SubagentsFor(sid string) []agentproto.Session {
	return h.a.agentSubagentsFor(sid)
}
func (h *threadDetailsHost) SideChatsFor(sid string) []agentproto.Session {
	return h.a.agentSideChatsFor(sid)
}
func (h *threadDetailsHost) SideChatDisabledReason(tx locales.Messages, blockID string) string {
	return h.a.agentSideChatDisabledReason(tx, h.a.ensureLayout().Blocks[blockID])
}
func (h *threadDetailsHost) CanShowThreadDetails(blockID string) bool {
	blk := h.a.ensureLayout().Blocks[blockID]
	if h.a == nil || blk == nil || blk.Kind != blockKindAgentChat || h.a.isCompanionBlock(blk) {
		return false
	}
	_, _, proj, hasProj := h.a.agentBlockEffectiveServerAndRoot(blk)
	return !(hasProj && proj.IsCreation())
}
func (h *threadDetailsHost) CanOpenInLocalHostShell(sid string) bool {
	return h.a.canOpenInLocalHostShell(sid)
}
func (h *threadDetailsHost) HasRemoteHosts() bool                  { return h.a.hasRemoteHosts() }
func (h *threadDetailsHost) ServerLabel(sid string) string         { return h.a.serverLabel(sid) }
func (h *threadDetailsHost) LocalServerID() string                 { return localServerID }
func (h *threadDetailsHost) NormalizeServerID(sid string) string   { return normalizeServerID(sid) }
func (h *threadDetailsHost) SplitServerEntityID(id string) (string, string) {
	return splitServerEntityID(id)
}
func (h *threadDetailsHost) EnvOptions() []threaddetails.EnvOption {
	localLabel := h.a.serverLabel(localServerID)
	if hostName, err := os.Hostname(); err == nil {
		hostName = strings.TrimSuffix(strings.TrimSpace(hostName), ".local")
		if hostName != "" && h.a.prefs.Interface.Language != "zh-Hans" {
			localLabel = hostName
		}
	}
	out := []threaddetails.EnvOption{{ServerID: localServerID, Label: localLabel, IsLocal: true}}
	for _, rec := range h.a.remoteHostsSnapshot() {
		if rec.Disabled {
			continue
		}
		lbl := strings.TrimSpace(rec.Label)
		if lbl == "" {
			lbl = rec.ID
		}
		out = append(out, threaddetails.EnvOption{ServerID: rec.ID, Label: lbl})
	}
	return out
}
func (h *threadDetailsHost) ThreadDetailsOpen() bool { return h.a.prefs.Interface.ThreadDetailsOpen }
func (h *threadDetailsHost) SetThreadDetailsOpen(open bool) {
	h.a.prefs.Interface.ThreadDetailsOpen = open
	h.a.preferencesChanged()
}
func (h *threadDetailsHost) DefaultGitAction() string { return h.a.prefs.Interface.DefaultGitAction }
func (h *threadDetailsHost) SetDefaultGitAction(mode string) {
	h.a.prefs.Interface.DefaultGitAction = mode
	h.a.preferencesChanged()
}
func (h *threadDetailsHost) SetDefaultOpenInApp(id string) {
	h.a.prefs.Interface.DefaultOpenInApp = id
	h.a.preferencesChanged()
}
func (h *threadDetailsHost) IsItemVisible(id string) bool     { return h.a.isThreadDetailsItemVisible(id) }
func (h *threadDetailsHost) SetItemVisible(id string, v bool) { h.a.setThreadDetailsItemVisible(id, v) }
func (h *threadDetailsHost) IsDefaultVisibility() bool        { return h.a.isDefaultThreadDetailsVisibility() }
func (h *threadDetailsHost) ResetVisibility()                 { h.a.resetThreadDetailsVisibility() }
func (h *threadDetailsHost) PreferredProjectScriptID(pid string) string {
	return h.a.preferredProjectScriptID(pid)
}
func (h *threadDetailsHost) SetPreferredProjectScriptID(pid, scID string) {
	h.a.setPreferredProjectScriptID(pid, scID)
}
func (h *threadDetailsHost) IsCompactOrPhoneWorkspace() bool {
	return h.a.compactNavA.compactWorkspace || h.a.compactNavA.phoneWorkspace
}
func (h *threadDetailsHost) IsDesktopPlatform() bool                  { return h.a.isDesktopPlatform() }
func (h *threadDetailsHost) UseTouchUI(c *ui.Context) bool            { return h.a.useTouchUI(c) }
func (h *threadDetailsHost) TouchControlSize(c *ui.Context, b float32) float32 {
	return h.a.touchControlSize(c, b)
}
func (h *threadDetailsHost) TouchHapticSelection(c *ui.Context) { h.a.touchHapticSelection(c) }
func (h *threadDetailsHost) TouchHapticLight(c *ui.Context)     { h.a.touchHapticLight(c) }
func (h *threadDetailsHost) MotionDisabled(c *ui.Context) bool  { return h.a.agentMotionDisabled(c) }
func (h *threadDetailsHost) MonoFontFamily() string             { return h.a.monoFontFamily() }
func (h *threadDetailsHost) EstimatedCanvasWidth(c *ui.Context) float32 {
	return h.a.estimatedCanvasWidth(c)
}
func (h *threadDetailsHost) ViewportKeyboardState() (bool, float32, float32, float32) {
	return h.a.viewport.KeyboardOpen, h.a.viewport.UsableH, h.a.viewport.IMEHeight, h.a.viewport.SafeBottom
}
func (h *threadDetailsHost) AgentSurfaces(t *ui.Theme, p kit.Palette) kit.AgentSurfaceSpec {
	return h.a.agentSurfaces(t, p)
}
func (h *threadDetailsHost) AgentChatTones(t *ui.Theme, p kit.Palette) kit.AgentTones {
	return h.a.agentChatTones(t, p)
}
func (h *threadDetailsHost) SparkIcon() kit.IconRef     { return agentSparkIcon }
func (h *threadDetailsHost) FolderIcon() kit.IconRef    { return agentFolderIcon }
func (h *threadDetailsHost) CollabIcon() kit.IconRef    { return agentCollabIcon }
func (h *threadDetailsHost) Messages() locales.Messages { return h.a.msg() }
func (h *threadDetailsHost) InvalidateAllWindows()      { h.a.invalidateAllWindows() }
func (h *threadDetailsHost) PostHubUIUpdate(fn func())  { h.a.postHubUIUpdate(fn) }
func (h *threadDetailsHost) HasGateway() bool           { return h.a.gateway() != nil }
func (h *threadDetailsHost) CallNodeWorkspacePortsList(ctx context.Context, sid, root string) ([]threaddetails.LocalDevServerEntry, error) {
	var out kongrpc.WorkspacePortsListOutput
	if _, err := h.a.callNode(ctx, sid, "workspace.ports.list", kongrpc.WorkspacePortsListInput{RootPath: root}, &out); err != nil {
		return nil, err
	}
	found := make([]threaddetails.LocalDevServerEntry, 0, len(out.Ports))
	for _, p := range out.Ports {
		found = append(found, threaddetails.LocalDevServerEntry{PID: p.PID, Port: p.Port, Command: p.Command})
	}
	return found, nil
}
func (h *threadDetailsHost) CallNodeWorkspacePortStop(ctx context.Context, sid, root string, pid int) {
	_, _, _ = h.a.callNodeRaw(ctx, sid, "workspace.ports.stop", kongrpc.WorkspacePortStopInput{RootPath: root, PID: pid})
}
func (h *threadDetailsHost) GitSummaryForServer(sid, root, base string, force bool) (kongrpc.FSGitSummaryOutput, bool, string) {
	return h.a.agentGitSummaryForServer(sid, root, base, force)
}
func (h *threadDetailsHost) FetchGitBranchesForServer(sid, root string, onDone func(kongrpc.FSGitBranchesOutput, error)) {
	h.a.fetchGitBranchesForServer(sid, root, onDone)
}
func (h *threadDetailsHost) CheckoutGitBranchForServer(sid string, in kongrpc.FSGitCheckoutInput, onDone func(kongrpc.FSGitCheckoutOutput, error)) {
	h.a.checkoutGitBranchForServer(sid, in, onDone)
}
func (h *threadDetailsHost) ExecGitActionForServer(sid string, in kongrpc.FSGitActionInput, onDone func(kongrpc.FSGitActionOutput, error)) {
	h.a.execGitActionForServer(sid, in, onDone)
}
func (h *threadDetailsHost) ToastGitActionSuccess(out kongrpc.FSGitActionOutput, tx locales.Messages) {
	h.a.toastGitActionSuccess(out, tx)
}
func (h *threadDetailsHost) SetProjectScripts(pid string, scripts []agentproto.ProjectScript, onDone func(error)) {
	h.a.agentSetProjectScripts(pid, scripts, onDone)
}
func (h *threadDetailsHost) RunProjectScriptInTerminal(blockID string, script agentproto.ProjectScript) {
	h.a.runProjectScriptInWorkspaceTerminal(blockID, script)
}
func (h *threadDetailsHost) SelectProjectForPane(blockID, pid string) {
	h.a.agentSelectProjectForPane(blockID, pid)
}
func (h *threadDetailsHost) OpenProjectPicker(blockID string) { h.a.agentOpenProjectPicker(blockID) }
func (h *threadDetailsHost) CheckoutPRInWorktree(blockID, sid, root, pid, sessionID, ref string) {
	h.a.agentCheckoutPRInWorktree(blockID, sid, root, pid, sessionID, ref)
}
func (h *threadDetailsHost) RebindSessionToWorktree(blockID, sid, sessionID, wtPath, branch string) {
	h.a.agentRebindSessionToWorktree(blockID, sid, sessionID, wtPath, branch)
}
func (h *threadDetailsHost) ForceRefreshSession(sid string) { h.a.agentForceRefreshSession(sid) }
func (h *threadDetailsHost) ToggleTerminalSplit(blockID string) {
	h.a.toggleWorkspaceTerminalSplit(blockID)
}
func (h *threadDetailsHost) ToggleRightPanel(blockID string) {
	h.a.toggleWorkspaceRightPanel(blockID)
}
func (h *threadDetailsHost) OpenRightPanelSurface(blockID, kind, target string) {
	h.a.openRightPanelSurface(blockID, kind, target)
}
func (h *threadDetailsHost) SwitchBlockSession(blockID, sessionID string) {
	h.a.switchBlockSession(h.a.ensureLayout().Blocks[blockID], sessionID)
}
func (h *threadDetailsHost) OpenSubagentPane(subID, parentBlockID string) {
	h.a.agentOpenSubagentPane(subID, parentBlockID)
}
func (h *threadDetailsHost) EnsureOrchestratorSplitOpen(blockID, sessionID string) {
	h.a.ensureOrchestratorSplitOpen(blockID, sessionID)
}
func (h *threadDetailsHost) SelectedOpenInApp() threaddetails.OpenInApp {
	appOpt := h.a.shell().SelectedOpenInApp()
	return threaddetails.OpenInApp{ID: appOpt.ID, Name: appOpt.Name, Icon: appOpt.Icon}
}
func (h *threadDetailsHost) ResolvedOpenInApps() []threaddetails.OpenInApp {
	raw := h.a.shell().ResolvedOpenInApps()
	out := make([]threaddetails.OpenInApp, len(raw))
	for i, item := range raw {
		out[i] = threaddetails.OpenInApp{ID: item.ID, Name: item.Name, Icon: item.Icon}
	}
	return out
}
func (h *threadDetailsHost) LaunchOpenInApp(appID, root string) error {
	return h.a.shell().LaunchOpenInApp(appID, root)
}
func (h *threadDetailsHost) QueueToast(kind, title, detail string) {
	h.a.shell().QueueToast(kind, title, detail)
}
func (h *threadDetailsHost) QueueErrorToast(err error) { h.a.shell().QueueErrorToast(err) }
func (h *threadDetailsHost) ClearComposerOverlaysOnPopoverOpen(blockID string) {
	if pv := h.a.agent.panes[blockID]; pv != nil {
		pv.pickerUI.modelPickerOpen = false
		pv.reqDeck.reviewPopoverOpen = false
		pv.reqDeck.contextPopoverOpen = false
		pv.reqDeck.creationPopoverOpen = false
	}
}
func (h *threadDetailsHost) ClearComposerFocus(blockID string) {
	if pv := h.a.agent.panes[blockID]; pv != nil {
		pv.compFocus.composerFocused = false
	}
}
func (h *threadDetailsHost) ScheduledTasksForSession(sessionID string) (string, []agentproto.ScheduledTask, string) {
	return h.a.scheduledTasks().TasksForSession(sessionID)
}
func (h *threadDetailsHost) OpenScheduledTaskSettings(srvID, taskID string) {
	h.a.scheduledTasks().OpenSettings(srvID, taskID)
}
func (h *threadDetailsHost) RunScheduledTaskNow(srvID, taskID string, onDone func(error)) {
	h.a.scheduledTasks().RunNowAsync(srvID, taskID, func(_ agentproto.ScheduledTaskRunNowResult, err error) {
		if onDone != nil {
			onDone(err)
		}
	})
}
func (h *threadDetailsHost) SetScheduledTaskEnabled(srvID, taskID string, enabled bool, onDone func(error)) {
	h.a.scheduledTasks().SetEnabledAsync(srvID, taskID, enabled, func(_ agentproto.ScheduledTask, err error) {
		if onDone != nil {
			onDone(err)
		}
	})
}
func (h *threadDetailsHost) IsScheduledTaskBusy(taskKey string) bool {
	if h.a.settings.SchedTasks.BusyTaskKeys == nil {
		return false
	}
	return h.a.settings.SchedTasks.BusyTaskKeys[taskKey]
}
func (h *threadDetailsHost) SetScheduledTaskBusy(taskKey string, busy bool) {
	if busy {
		if h.a.settings.SchedTasks.BusyTaskKeys == nil {
			h.a.settings.SchedTasks.BusyTaskKeys = make(map[string]bool)
		}
		h.a.settings.SchedTasks.BusyTaskKeys[taskKey] = true
		return
	}
	delete(h.a.settings.SchedTasks.BusyTaskKeys, taskKey)
}
func (h *threadDetailsHost) FetchUsageLimits(force bool) { h.a.usage.FetchLimits(force) }
func (h *threadDetailsHost) UsageLimitsSnapshot(sid string) kongproto.LimitsSnapshot {
	return h.a.usage.Limits[sid]
}
func (h *threadDetailsHost) OrchestratorStatusLabel(
	tx locales.Messages, viewStatus, sessStatus string, hasItems bool, msgCount int, state *agentproto.OrchestratorState,
) string {
	return orchestratorui.SessionStatusLabel(tx, viewStatus, sessStatus, hasItems, msgCount, state)
}
func (h *threadDetailsHost) SubagentStatusLabel(tx locales.Messages, status string) string {
	return agentSubagentStatusLabel(tx, status)
}
func (h *threadDetailsHost) SubagentStatusTone(p kit.Palette, tones kit.AgentTones, status string) ui.Color {
	return agentSubagentStatusTone(p, tones, status)
}
func (h *threadDetailsHost) IsWorkflowSession(sub agentproto.Session) bool {
	return isAgentWorkflowSession(sub)
}
func (h *threadDetailsHost) RenderWorkflowLineageRow(c *ui.Context, args threaddetails.WorkflowLineageRowArgs) {
	h.a.renderTDWorkflowLineageRow(c, args)
}
func (h *threadDetailsHost) RenderWorktreeRepoSwitcher(c *ui.Context, args threaddetails.WorktreeRepoSwitcherArgs) {
	h.a.renderWorktreeRepoSwitcher(c, worktreePopoverCtrlArgs{
		p: args.Palette, tones: args.Tones, surf: args.Surface, tx: args.Tx,
		blk: h.a.ensureLayout().Blocks[args.BlockID], pv: h.a.agent.panes[args.BlockID], repoPaths: args.RepoPaths,
	})
}
func (h *threadDetailsHost) RenderProjectMonogram(c *ui.Context, dark bool, p kit.Palette, name string) {
	renderProjectMonogram(c, projectMonogramOpts{dark: dark, p: p, name: name, size: 17, radius: 4, fontSize: 9.5})
}
func (h *threadDetailsHost) AttachAdaptiveContextMenu(c *ui.Context, p kit.Palette, el ui.Element, key, title string, items []threaddetails.MenuActionItem) {
	mapped := make([]phoneActionSheetItem, len(items))
	for i, it := range items {
		mapped[i] = phoneActionSheetItem{
			label: it.Label, icon: it.Icon, disabled: it.Disabled, checked: it.Checked, separator: it.Separator, run: it.Run,
		}
	}
	h.a.attachAdaptiveContextMenu(c, p, el, key, title, mapped)
}
func (h *threadDetailsHost) ConfigureAdaptiveDialog(c *ui.Context, backdrop, panel ui.Element, maxDesktopW float32) (bool, float32) {
	return h.a.configureAdaptiveDialog(c, backdrop, panel, maxDesktopW)
}
func (h *threadDetailsHost) StyleAdaptiveDialogPanel(c *ui.Context, panel ui.Element, opts threaddetails.AdaptiveDialogPanelOpts) {
	h.a.styleAdaptiveDialogPanel(c, panel, adaptiveDialogPanelOpts{
		sheet: opts.Sheet, borderColor: opts.BorderColor, desktopRadius: opts.DesktopRadius,
		topPad: opts.TopPad, horizPad: opts.HorizPad, bottomPad: opts.BottomPad,
	})
}
func (h *threadDetailsHost) BindAdaptiveSheetGesture(c *ui.Context, backdrop, panel ui.Element, args threaddetails.AdaptiveSheetGestureArgs) bool {
	return h.a.bindAdaptiveSheetGesture(c, backdrop, panel, adaptiveSheetGestureArgs{
		key: args.Key, sheet: args.Sheet, open: args.Open, onDismiss: args.OnDismiss,
		baseAlpha: args.BaseAlpha, borderColor: args.BorderColor,
	})
}
