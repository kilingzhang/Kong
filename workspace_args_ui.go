package main

import (
	"context"
	"io"
	chat "kong/internal/ui/chat"
	"os"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	companionui "kong/internal/ui/chat/companion"
	markdownui "kong/internal/ui/chat/markdown"
	mediaui "kong/internal/ui/chat/media"
	toolcards "kong/internal/ui/chat/toolcards"
	worktreeui "kong/internal/ui/chat/worktree"
	"kong/internal/ui/kit"
	orchestratorui "kong/internal/ui/orchestrator"
	threaddetails "kong/internal/ui/threaddetails"
	"kong/locales"
)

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
		LastBounds: blk.LastBounds,
	}
}

func (a *app) fillTDHeaderActionsArgs(
	wl *workspaceLayout, win *WorkspaceWindow, blk *UIBlock, args threaddetails.HeaderActionsArgs,
) threaddetails.HeaderActionsArgs {
	args.Block = tdBlockRef(blk)
	args.TermOpen = a.wsCtrl().FindOwnedTerminalBlock(win, blk) != nil
	args.RightPanelOpen = a.wsCtrl().FindOwnedRightPanelBlock(win, blk) != nil && (win == nil || win.ZoomedBlockID != blk.ID)
	args.HiddenRightPanelTabs = a.wsCtrl().HiddenRightPanelTabCount(win, blk)
	args.ShowUnzoom = win != nil && blk != nil && win.ZoomedBlockID == blk.ID
	if args.ShowUnzoom && wl != nil && blk != nil {
		args.OnToggleZoom = func() {
			wl.ToggleZoom(blk.ID)
			a.invalidateAllWindows()
		}
	}
	args.OnClosePane = func() {
		wl.CloseBlock(blk.ID)
		a.chatCtrl().SyncAgentAttachments()
		a.chatCtrl().RecordWorkspaceNav()
	}
	return args
}

type threadDetailsHost struct{ a *app }

func (h *threadDetailsHost) PaneState(blockID string, create bool) threaddetails.PaneState {
	return h.a.paneTD(blockID, create).tdState()
}
func (h *threadDetailsHost) BlockEffectiveServerAndRoot(blockID string) (string, string, agentproto.Project, bool) {
	blk := h.a.wsCtrl().EnsureLayout().Blocks[blockID]
	return h.a.wsCtrl().AgentBlockEffectiveServerAndRoot(blk)
}
func (h *threadDetailsHost) FindProject(id string) (agentproto.Project, bool) {
	return h.a.chatCtrl().AgentFindProject(id)
}
func (h *threadDetailsHost) UserProjects() []agentproto.Project {
	return h.a.chatCtrl().AgentUserProjects()
}
func (h *threadDetailsHost) ProjectDisplayName(tx locales.Messages, p agentproto.Project) string {
	return kit.ProjectDisplayName(tx, p)
}
func (h *threadDetailsHost) FindSession(id string) (agentproto.Session, bool) {
	return h.a.chatCtrl().AgentFindSession(id)
}
func (h *threadDetailsHost) SessionViewInfo(sessionID string) threaddetails.SessionViewInfo {
	sv := h.a.chatCtrl().State.Sessions[sessionID]
	if sv == nil {
		return threaddetails.SessionViewInfo{}
	}
	return threaddetails.SessionViewInfo{
		Status:          sv.Status,
		HasItems:        len(sv.Items) > 0 || len(sv.Sched.SchedulerEvents) > 0,
		ForceRefreshing: sv.Hydration.ForceRefreshing,
		Orchestrator:    sv.Orchestrator,
		TokenUsage:      sv.TokenUsage,
	}
}
func (h *threadDetailsHost) SubagentsFor(sid string) []agentproto.Session {
	return h.a.companion().SubagentsFor(sid)
}
func (h *threadDetailsHost) SideChatsFor(sid string) []agentproto.Session {
	return h.a.companion().SideChatsFor(sid)
}
func (h *threadDetailsHost) SideChatAttentionKind(sessionID string) string {
	sess, ok := h.a.chatCtrl().AgentFindSession(sessionID)
	if !ok {
		return ""
	}
	return h.a.companion().SideChatAttentionKind(sess)
}
func (h *threadDetailsHost) SideChatDisabledReason(tx locales.Messages, blockID string) string {
	return h.a.companion().SideChatDisabledReason(tx, blockID)
}
func (h *threadDetailsHost) CanShowThreadDetails(blockID string) bool {
	if h.a == nil {
		return false
	}
	blk := h.a.wsCtrl().EnsureLayout().Blocks[blockID]
	if blk == nil || blk.Kind != blockKindAgentChat || h.a.wsCtrl().IsCompanionBlock(blk) || h.a.wsCtrl().RightPanelOwningSubBlock(blockID) != "" {
		return false
	}
	// A bot chat is only a conversation: no workspace card beside it.
	if sess, ok := h.a.chatCtrl().AgentFindSession(blk.SessionID); ok && sess.IsBotChat() {
		return false
	}
	_, _, proj, hasProj := h.a.wsCtrl().AgentBlockEffectiveServerAndRoot(blk)
	return !(hasProj && proj.IsCreation())
}
func (h *threadDetailsHost) RenderAgentMarkdown(c *ui.Context, opts threaddetails.AgentMarkdownOpts) ui.Element {
	style := chat.AgentMarkdownChatStyle
	if opts.Preview {
		style = chat.AgentMarkdownPreviewStyle
	}
	return h.a.chatCtrl().RenderAgentMarkdown(c, chat.AgentMarkdownRenderOpts{
		BlockID: opts.BlockID, Source: opts.Source, Style: style,
		Tone: opts.Tone, ToneOverride: opts.ToneOverride, MaxLines: opts.MaxLines,
		Title: opts.Title, FontSize: opts.FontSize, FontWeight: opts.FontWeight,
	})
}
func (h *threadDetailsHost) CanOpenInLocalHostShell(sid string) bool {
	return h.a.gwMgr().CanOpenInLocalHostShell(sid)
}
func (h *threadDetailsHost) HasRemoteHosts() bool                { return h.a.gwMgr().HasRemoteHosts() }
func (h *threadDetailsHost) ServerLabel(sid string) string       { return h.a.gwMgr().ServerLabel(sid) }
func (h *threadDetailsHost) LocalServerID() string               { return localServerID }
func (h *threadDetailsHost) NormalizeServerID(sid string) string { return normalizeServerID(sid) }
func (h *threadDetailsHost) SplitServerEntityID(id string) (string, string) {
	return splitServerEntityID(id)
}
func (h *threadDetailsHost) EnvOptions() []threaddetails.EnvOption {
	localLabel := h.a.gwMgr().ServerLabel(localServerID)
	if hostName, err := os.Hostname(); err == nil {
		hostName = strings.TrimSuffix(strings.TrimSpace(hostName), ".local")
		if hostName != "" && h.a.prefs.Interface.Language != "zh-Hans" {
			if lbl := kit.FirstDisplayHostLabel(hostName); lbl != "" {
				localLabel = lbl
			}
		}
	}
	out := []threaddetails.EnvOption{{ServerID: localServerID, Label: localLabel, IsLocal: true}}
	for _, rec := range h.a.gwMgr().RemoteHostsSnapshot() {
		if rec.Disabled {
			continue
		}
		lbl := kit.HostRecordDisplayLabel(rec)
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
func (h *threadDetailsHost) IsItemVisible(id string) bool {
	return h.a.gwMgr().IsThreadDetailsItemVisible(id)
}
func (h *threadDetailsHost) SetItemVisible(id string, v bool) {
	h.a.gwMgr().SetThreadDetailsItemVisible(id, v)
}
func (h *threadDetailsHost) IsDefaultVisibility() bool {
	return h.a.gwMgr().IsDefaultThreadDetailsVisibility()
}
func (h *threadDetailsHost) ResetVisibility() { h.a.gwMgr().ResetThreadDetailsVisibility() }
func (h *threadDetailsHost) PreferredProjectScriptID(pid string) string {
	return h.a.gwMgr().PreferredProjectScriptID(pid)
}
func (h *threadDetailsHost) SetPreferredProjectScriptID(pid, scID string) {
	h.a.gwMgr().SetPreferredProjectScriptID(pid, scID)
}
func (h *threadDetailsHost) IsCompactOrPhoneWorkspace() bool {
	return h.a.wsCtrl().NavA.CompactWorkspace || h.a.wsCtrl().NavA.PhoneWorkspace
}
func (h *threadDetailsHost) IsDesktopPlatform() bool       { return h.a.wsCtrl().IsDesktopPlatform() }
func (h *threadDetailsHost) UseTouchUI(c *ui.Context) bool { return h.a.wsCtrl().UseTouchUI(c) }
func (h *threadDetailsHost) TouchControlSize(c *ui.Context, b float32) float32 {
	return h.a.wsCtrl().TouchControlSize(c, b)
}
func (h *threadDetailsHost) TouchHapticSelection(c *ui.Context) { h.a.wsCtrl().TouchHapticSelection(c) }
func (h *threadDetailsHost) TouchHapticLight(c *ui.Context)     { h.a.wsCtrl().TouchHapticLight(c) }
func (h *threadDetailsHost) MotionDisabled(c *ui.Context) bool  { return h.a.agentMotionDisabled(c) }
func (h *threadDetailsHost) MonoFontFamily() string             { return h.a.monoFontFamily() }
func (h *threadDetailsHost) EstimatedCanvasWidth(c *ui.Context) float32 {
	return h.a.wsCtrl().EstimatedCanvasWidth(c)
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
func (h *threadDetailsHost) CollabIcon() kit.IconRef    { return kit.AgentCollabIcon }
func (h *threadDetailsHost) Messages() locales.Messages { return h.a.msg() }
func (h *threadDetailsHost) InvalidateAllWindows()      { h.a.invalidateAllWindows() }
func (h *threadDetailsHost) PostHubUIUpdate(fn func())  { h.a.postHubUIUpdate(fn) }
func (h *threadDetailsHost) HasGateway() bool           { return h.a.gateway() != nil }
func (h *threadDetailsHost) CallNodeWorkspacePortsList(ctx context.Context, sid, root string) ([]threaddetails.LocalDevServerEntry, error) {
	var out kongrpc.WorkspacePortsListOutput
	if err := h.a.gwMgr().CallNode(ctx, sid, "workspace.ports.list", kongrpc.WorkspacePortsListInput{RootPath: root}, &out); err != nil {
		return nil, err
	}
	found := make([]threaddetails.LocalDevServerEntry, 0, len(out.Ports))
	for _, p := range out.Ports {
		found = append(found, threaddetails.LocalDevServerEntry{PID: p.PID, Port: p.Port, Command: p.Command})
	}
	return found, nil
}
func (h *threadDetailsHost) CallNodeWorkspacePortStop(ctx context.Context, sid, root string, pid int) error {
	_, err := h.a.gwMgr().CallNodeRaw(ctx, sid, "workspace.ports.stop", kongrpc.WorkspacePortStopInput{RootPath: root, PID: pid})
	return err
}
func (h *threadDetailsHost) CallNodeSessionServicesList(ctx context.Context, sid, sessionID string) ([]agentproto.SessionService, error) {
	sessionID = rawSessionServiceEntityID(sessionID)
	var out kongrpc.SessionServicesListOutput
	if err := h.a.gwMgr().CallNode(ctx, sid, "agent.services.list", kongrpc.SessionServicesListInput{SessionID: sessionID}, &out); err != nil {
		return nil, err
	}
	return out.Services, nil
}
func (h *threadDetailsHost) CallNodeSessionServiceStop(ctx context.Context, sid, sessionID, serviceID string) (agentproto.SessionService, error) {
	sessionID = rawSessionServiceEntityID(sessionID)
	var out kongrpc.SessionServiceStopOutput
	err := h.a.gwMgr().CallNode(ctx, sid, "agent.services.stop", kongrpc.SessionServiceStopInput{SessionID: sessionID, Service: serviceID}, &out)
	return out.Service, err
}
func (h *threadDetailsHost) CallNodeSessionServiceLogs(ctx context.Context, sid, sessionID, serviceID string, tail int) (kongrpc.SessionServiceLogsOutput, error) {
	sessionID = rawSessionServiceEntityID(sessionID)
	var out kongrpc.SessionServiceLogsOutput
	err := h.a.gwMgr().CallNode(ctx, sid, "agent.services.logs", kongrpc.SessionServiceLogsInput{SessionID: sessionID, Service: serviceID, Tail: tail}, &out)
	return out, err
}

func rawSessionServiceEntityID(sessionID string) string {
	_, raw := splitServerEntityID(sessionID)
	return strings.TrimSpace(raw)
}

func (h *threadDetailsHost) GitSummaryForServer(sid, root, base string, force bool) (kongrpc.FSGitSummaryOutput, bool, string) {
	return h.a.chatCtrl().AgentGitSummaryForServer(sid, root, base, force)
}
func (h *threadDetailsHost) FetchGitBranchesForServer(sid, root string, onDone func(kongrpc.FSGitBranchesOutput, error)) {
	h.a.chatCtrl().FetchGitBranchesForServer(sid, root, onDone)
}
func (h *threadDetailsHost) CheckoutGitBranchForServer(sid string, in kongrpc.FSGitCheckoutInput, onDone func(kongrpc.FSGitCheckoutOutput, error)) {
	h.a.chatCtrl().CheckoutGitBranchForServer(sid, in, onDone)
}
func (h *threadDetailsHost) ExecGitActionForServer(sid string, in kongrpc.FSGitActionInput, onDone func(kongrpc.FSGitActionOutput, error)) {
	h.a.chatCtrl().ExecGitActionForServer(sid, in, onDone)
}
func (h *threadDetailsHost) ToastGitActionSuccess(out kongrpc.FSGitActionOutput, tx locales.Messages) {
	h.a.chatCtrl().ToastGitActionSuccess(out, tx)
}
func (h *threadDetailsHost) SetProjectScripts(pid string, scripts []agentproto.ProjectScript, onDone func(error)) {
	h.a.chatCtrl().AgentSetProjectScripts(pid, scripts, onDone)
}
func (h *threadDetailsHost) RunProjectScriptInTerminal(blockID string, script agentproto.ProjectScript) {
	h.a.wsCtrl().RunProjectScriptInWorkspaceTerminal(blockID, script)
}
func (h *threadDetailsHost) SelectProjectForPane(blockID, pid string) {
	h.a.chatCtrl().AgentSelectProjectForPane(blockID, pid)
}
func (h *threadDetailsHost) OpenProjectPicker(blockID string) {
	h.a.chatCtrl().AgentOpenProjectPicker(blockID)
}
func (h *threadDetailsHost) CheckoutPRInWorktree(blockID, sid, root, pid, sessionID, ref string) {
	h.a.worktreeUI().CheckoutPR(blockID, sid, root, pid, sessionID, ref)
}
func (h *threadDetailsHost) RebindSessionToWorktree(blockID, sessionID, wtPath, branch string) {
	h.a.worktreeUI().RebindSession(blockID, sessionID, wtPath, branch)
}
func (h *threadDetailsHost) ForceRefreshSession(sid string) {
	h.a.chatCtrl().AgentForceRefreshSession(sid)
}
func (h *threadDetailsHost) ToggleTerminalSplit(blockID string) {
	h.a.wsCtrl().ToggleWorkspaceTerminalSplit(blockID)
}
func (h *threadDetailsHost) ToggleRightPanel(blockID string) {
	h.a.wsCtrl().ToggleWorkspaceRightPanel(blockID)
}
func (h *threadDetailsHost) OpenRightPanelSurface(blockID, kind, target string) {
	h.a.wsCtrl().OpenRightPanelSurface(blockID, kind, target)
}
func (h *threadDetailsHost) SwitchBlockSession(blockID, sessionID string) {
	h.a.chatCtrl().BindWorkspaceSession(sessionID, blockID)
}
func (h *threadDetailsHost) OpenSubagentPane(subID, parentBlockID string) {
	h.a.companion().OpenSubagentPane(subID, parentBlockID)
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
	if pv := h.a.chatCtrl().State.Panes[blockID]; pv != nil {
		pv.PickerUI.ModelPickerOpen = false
		pv.ReqDeck.ReviewPopoverOpen = false
		pv.ReqDeck.ContextPopoverOpen = false
		pv.ReqDeck.CreationPopoverOpen = false
	}
}
func (h *threadDetailsHost) ClearComposerFocus(blockID string) {
	if pv := h.a.chatCtrl().State.Panes[blockID]; pv != nil {
		pv.CompFocus.ComposerFocused = false
	}
}
func (h *threadDetailsHost) ScheduledTasksForSession(sessionID string) []agentchat.TaskOnServer {
	return h.a.scheduledTasks().TasksForSession(sessionID)
}
func (h *threadDetailsHost) OpenScheduledTaskSettings(srvID, taskID string) {
	h.a.scheduledTasks().Open(srvID, taskID)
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
	return h.a.usage.Limits[normalizeServerID(sid)]
}
func (h *threadDetailsHost) OrchestratorStatusLabel(
	tx locales.Messages, viewStatus, sessStatus string, hasItems bool, msgCount int, state *agentproto.OrchestratorState,
) string {
	return orchestratorui.SessionStatusLabel(tx, viewStatus, sessStatus, hasItems, msgCount, state)
}
func (h *threadDetailsHost) SubagentStatusLabel(tx locales.Messages, status string) string {
	return companionui.SubagentStatusLabel(tx, status)
}
func (h *threadDetailsHost) SubagentStatusTone(p kit.Palette, tones kit.AgentTones, status string) ui.Color {
	return companionui.SubagentStatusTone(p, tones, status)
}
func (h *threadDetailsHost) IsWorkflowSession(sub agentproto.Session) bool {
	return companionui.IsWorkflowSession(sub)
}
func (h *threadDetailsHost) RenderWorkflowLineageRow(c *ui.Context, args threaddetails.WorkflowLineageRowArgs) {
	h.a.companion().RenderTDWorkflowLineageRow(c, companionui.WorkflowLineageRowArgs{
		Palette: args.Palette,
		Tones:   args.Tones,
		Surface: args.Surface,
		Tx:      args.Tx,
		BlockID: args.BlockID,
		Session: args.Session,
	})
}
func (h *threadDetailsHost) RenderWorktreeRepoSwitcher(c *ui.Context, args threaddetails.WorktreeRepoSwitcherArgs) {
	var picker *worktreeui.PickerState
	if pv := h.a.chatCtrl().State.Panes[args.BlockID]; pv != nil {
		picker = &pv.WtPicker
	}
	h.a.worktreeUI().RenderRepoSwitcher(c, worktreeui.PopoverCtrlArgs{
		Palette: args.Palette, Tones: args.Tones, Surface: args.Surface, Tx: args.Tx,
		BlockID: args.BlockID, Picker: picker, RepoPaths: args.RepoPaths,
	})
}
func (h *threadDetailsHost) RenderProjectMonogram(c *ui.Context, dark bool, p kit.Palette, name string) {
	kit.RenderProjectMonogram(c, kit.ProjectMonogramOpts{Dark: dark, P: p, Name: name, Size: 17, Radius: 4})
}
func (h *threadDetailsHost) AttachAdaptiveContextMenu(c *ui.Context, p kit.Palette, el ui.Element, key, title string, items []threaddetails.MenuActionItem) {
	mapped := make([]kit.ActionSheetItem, len(items))
	for i, it := range items {
		mapped[i] = kit.ActionSheetItem{
			Label: it.Label, Icon: it.Icon, Disabled: it.Disabled, Checked: it.Checked, Separator: it.Separator, Run: it.Run,
		}
	}
	h.a.wsCtrl().AttachAdaptiveContextMenu(c, p, el, key, title, mapped)
}
func (h *threadDetailsHost) ConfigureAdaptiveDialog(c *ui.Context, backdrop, panel ui.Element, maxDesktopW float32) (bool, float32) {
	return h.a.wsCtrl().ConfigureAdaptiveDialog(c, backdrop, panel, maxDesktopW)
}
func (h *threadDetailsHost) StyleAdaptiveDialogPanel(c *ui.Context, panel ui.Element, opts threaddetails.AdaptiveDialogPanelOpts) {
	h.a.wsCtrl().StyleAdaptiveDialogPanel(c, panel, kit.AdaptiveDialogPanelOpts{
		Sheet: opts.Sheet, BorderColor: opts.BorderColor, DesktopRadius: opts.DesktopRadius,
		TopPad: opts.TopPad, HorizPad: opts.HorizPad, BottomPad: opts.BottomPad,
	})
}
func (h *threadDetailsHost) BindAdaptiveSheetGesture(c *ui.Context, backdrop, panel ui.Element, args threaddetails.AdaptiveSheetGestureArgs) bool {
	return h.a.wsCtrl().BindAdaptiveSheetGesture(c, backdrop, panel, kit.AdaptiveSheetGestureOpts{
		Key: args.Key, Sheet: args.Sheet, Open: args.Open, OnDismiss: args.OnDismiss,
		BaseAlpha: args.BaseAlpha, BorderColor: args.BorderColor,
		DragHeaderHeight: args.DragHeaderHeight, TrackUnderlay: args.TrackUnderlay,
	})
}

func (a *app) toolCards() *toolcards.Controller {
	if a != nil && a.subsystems.toolCards == nil {
		a.subsystems.toolCards = toolcards.NewController(&toolCardsHost{a: a})
	}
	if a == nil {
		return toolcards.NewController(nil)
	}
	return a.subsystems.toolCards
}

func (a *app) agentCardColors(t *ui.Theme, p kit.Palette, tones agentTones) agentCardPalette {
	_, paneActive, _, _ := a.mainSurfaces(t, p)
	return kit.AgentCardColors(a.material, t, p, tones, paneActive)
}

type toolCardsHost struct{ a *app }

func (h *toolCardsHost) BlockSessionID(blockID string) string {
	if blk := h.a.wsCtrl().EnsureLayout().Blocks[blockID]; blk != nil {
		return blk.SessionID
	}
	return ""
}
func (h *toolCardsHost) FilesServerID(blockID string) string {
	return h.a.chatCtrl().FilesServerID(blockID)
}
func (h *toolCardsHost) FileServerID(blockID, path string) string {
	return h.a.chatCtrl().FileServerID(blockID, path)
}
func (h *toolCardsHost) UsesGatewayFS(serverID string) bool {
	return h.a.gwMgr().UsesGatewayFS(serverID)
}
func (h *toolCardsHost) CanOpenInLocalHostShell(serverID string) bool {
	return h.a.gwMgr().CanOpenInLocalHostShell(serverID)
}
func (h *toolCardsHost) HasControlBackendFor(serverID string) bool {
	return h.a.gwMgr().HasControlBackendFor(serverID)
}
func (h *toolCardsHost) ReadNodeImage(ctx context.Context, serverID string, ask kongrpc.ImageAsk, dst io.Writer) (kongrpc.ImagePreviewMeta, bool, error) {
	return h.a.gwMgr().ReadNodeImage(ctx, serverID, ask, dst)
}
func (h *toolCardsHost) ReadNodeFileBytes(ctx context.Context, serverID, path string, maxBytes int64) ([]byte, int64, bool, error) {
	return h.a.gwMgr().ReadNodeFileBytes(ctx, serverID, path, maxBytes)
}
func (h *toolCardsHost) KeptNodeImage(serverID string, ask kongrpc.ImageAsk) ([]byte, kongrpc.ImagePreviewMeta, bool) {
	return h.a.gwMgr().KeptNodeImage(serverID, ask)
}
func (h *toolCardsHost) RemoteMediaStreamURL(serverID, remotePath string) string {
	return h.a.gwMgr().RemoteMediaStreamURL(serverID, remotePath)
}
func (h *toolCardsHost) CachedFileExistsForServer(serverID, path string) (bool, bool) {
	return h.a.gwMgr().AgentCachedFileExistsForServer(serverID, path)
}
func (h *toolCardsHost) RuntimeReady() bool    { return h.a.winLifecycle.runtimeReady }
func (h *toolCardsHost) InvalidateAllWindows() { h.a.invalidateAllWindows() }
func (h *toolCardsHost) CardColors(t *ui.Theme, p kit.Palette, tones kit.AgentTones) kit.CardPalette {
	return h.a.agentCardColors(t, p, tones)
}
func (h *toolCardsHost) MonoFontFamily() string                  { return h.a.monoFontFamily() }
func (h *toolCardsHost) ScaledCardMonoFont(base float32) float32 { return h.a.scaledCardMonoFont(base) }
func (h *toolCardsHost) MotionDisabled(c *ui.Context) bool       { return h.a.agentMotionDisabled(c) }
func (h *toolCardsHost) ScrollGlideAnim() ui.Animation           { return h.a.agentScrollGlideAnim() }
func (h *toolCardsHost) AgentProgress(el ui.Element, key string, active bool, c *ui.Context) float32 {
	return h.a.agentProgress(el, key, active, c)
}
func (h *toolCardsHost) TouchHapticSelection(c *ui.Context) { h.a.wsCtrl().TouchHapticSelection(c) }
func (h *toolCardsHost) TrackDisclosureAnchor(blockID, anchorKey string, el ui.Element) {
	chat.TrackAgentDisclosureAnchor(h.a.chatCtrl().State.Panes[blockID], anchorKey, el)
}
func (h *toolCardsHost) ArmDisclosureAnchor(blockID, anchorKey string, el ui.Element, disableMotion bool) {
	chat.ArmAgentDisclosureAnchor(h.a.chatCtrl().State.Panes[blockID], anchorKey, el, disableMotion)
}
func (h *toolCardsHost) SetDisclosureAnimating(blockID string) {
	if pv := h.a.chatCtrl().State.Panes[blockID]; pv != nil {
		pv.ScrollAnchor.DisclosureAnimating = true
	}
}
func (h *toolCardsHost) HoldScrollFrames(blockID string, frames int) {
	if pv := h.a.chatCtrl().State.Panes[blockID]; pv != nil && pv.ScrollAnchor.HoldScrollFrames < frames {
		pv.ScrollAnchor.HoldScrollFrames = frames
	}
}
func (h *toolCardsHost) CardMarkdownOptions(c *ui.Context, args toolcards.MarkdownOptsArgs) *markdown.Options {
	return h.a.chatCtrl().AgentCardMarkdownOptions(c, chat.AgentMarkdownOptsArgs{
		T: args.T, P: args.P, Tones: args.Tones, Ct: args.CardPalette,
		Pv: h.a.chatCtrl().State.Panes[args.BlockID], BlockID: args.BlockID,
		ProjectRoot: args.ProjectRoot, Tx: args.Tx,
	})
}
func (h *toolCardsHost) PrepareTraceStepCard(c *ui.Context, args toolcards.TraceStepCardArgs) (toolcards.CardPrep, bool) {
	var rawItem *chat.AgentRenderItem
	if args.Item != nil {
		if sessID := h.BlockSessionID(args.BlockID); sessID != "" {
			if sv := h.a.chatCtrl().State.Sessions[sessID]; sv != nil {
				rawItem = sv.LookupRenderItem(args.Item.TurnID, args.Item.ID)
			}
		}
		if rawItem == nil {
			rawItem = &chat.AgentRenderItem{
				UIKey: args.Item.ItemKey, ID: args.Item.ID, TurnID: args.Item.TurnID,
				Kind: args.Item.Kind, Source: args.Item.Source, Text: args.Item.Text,
				Output: args.Item.Output, Query: args.Item.Query, Status: args.Item.Status,
				Media: args.Item.Media, ApprovalOutcome: args.Item.ApprovalOutcome,
			}
		}
	}
	rc := chat.AgentTraceCardRenderCtx{
		Palette: args.Palette, Tones: args.Tones, CardPalette: args.CardPalette,
		Tx: args.Tx, CardMdOpts: args.CardMdOpts,
	}
	return h.a.chatCtrl().PrepareAgentTraceStepCard(c, rc, args.BlockID, args.ProjectRoot, rawItem)
}
func (h *toolCardsHost) ResolveMediaCandidates(raw, baseDir string, remote bool, extOK func(string) bool) []string {
	return markdownui.ResolveMediaCandidates(raw, baseDir, remote, extOK)
}
func (h *toolCardsHost) OpenFilePreviewFromBlock(blockID, projectRoot string, target kit.FilePreviewTarget) {
	h.a.explorer().OpenFilePreviewFromBlock(blockID, projectRoot, target)
}
func (h *toolCardsHost) OpenImagePreviewFromThumb(label string, thumb *toolcards.ThumbEntry) {
	h.a.openImagePreviewFromThumb(label, thumb, nil)
}

func (h *toolCardsHost) OpenImagePreviewSet(images []toolcards.PreviewImage, index int) {
	h.a.openThumbPreviewSet(len(images), index, func(i int) (string, *chat.AgentThumbEntry) {
		return images[i].Label, images[i].Load()
	})
}
func (h *toolCardsHost) OpenVideoPreview(title, path, blockID, baseDir string) {
	h.a.media().OpenVideoPreview(mediaui.VideoPreviewOpenOpts{
		Title: title, Path: path, BlockID: blockID, BaseDir: baseDir,
	})
}
func (h *toolCardsHost) PreviewMedia(blockID, projectRoot string, m agentproto.MediaInput, label string) {
	h.a.agentPreviewMedia(blockID, projectRoot, m, label)
}
func (h *toolCardsHost) MediaDisplayName(tx locales.Messages, m agentproto.MediaInput) string {
	return chat.AgentMediaDisplayName(tx, m)
}
func (h *toolCardsHost) ActionBlockedToast(title, detail string) {
	h.a.shell().ActionBlockedToast(title, detail)
}
func (h *toolCardsHost) ResolveSchedulerEventCopy(tx locales.Messages, meta *agentproto.SchedulerEventMeta, title, detail string) (string, string) {
	return orchestratorui.ResolveSchedulerEventCopy(tx, meta, title, detail)
}
func (h *toolCardsHost) ParseGoalCompletedDetail(raw string) (summary, evidence string, ok bool) {
	return chat.ParseGoalCompletedDetail(raw)
}

func (h *threadDetailsHost) SessionDevices(tx locales.Messages, sess agentproto.Session) kit.SessionDevices {
	return h.a.chatCtrl().SessionDevices(tx, sess)
}
