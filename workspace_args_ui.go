package main

import (
	"context"
	"kong/internal/client/agentchat"
	"os"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/agentproto"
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
	return kit.ProjectDisplayName(tx, p)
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
func (h *threadDetailsHost) SideChatDisabledReason(tx locales.Messages, blockID string) string {
	return h.a.companion().SideChatDisabledReason(tx, blockID)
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
			localLabel = hostName
		}
	}
	out := []threaddetails.EnvOption{{ServerID: localServerID, Label: localLabel, IsLocal: true}}
	for _, rec := range h.a.gwMgr().RemoteHostsSnapshot() {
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
	return h.a.compactNavA.compactWorkspace || h.a.compactNavA.phoneWorkspace
}
func (h *threadDetailsHost) IsDesktopPlatform() bool       { return h.a.isDesktopPlatform() }
func (h *threadDetailsHost) UseTouchUI(c *ui.Context) bool { return h.a.useTouchUI(c) }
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
func (h *threadDetailsHost) CollabIcon() kit.IconRef    { return kit.AgentCollabIcon }
func (h *threadDetailsHost) Messages() locales.Messages { return h.a.msg() }
func (h *threadDetailsHost) InvalidateAllWindows()      { h.a.invalidateAllWindows() }
func (h *threadDetailsHost) PostHubUIUpdate(fn func())  { h.a.postHubUIUpdate(fn) }
func (h *threadDetailsHost) HasGateway() bool           { return h.a.gateway() != nil }
func (h *threadDetailsHost) CallNodeWorkspacePortsList(ctx context.Context, sid, root string) ([]threaddetails.LocalDevServerEntry, error) {
	var out kongrpc.WorkspacePortsListOutput
	if _, err := h.a.gwMgr().CallNode(ctx, sid, "workspace.ports.list", kongrpc.WorkspacePortsListInput{RootPath: root}, &out); err != nil {
		return nil, err
	}
	found := make([]threaddetails.LocalDevServerEntry, 0, len(out.Ports))
	for _, p := range out.Ports {
		found = append(found, threaddetails.LocalDevServerEntry{PID: p.PID, Port: p.Port, Command: p.Command})
	}
	return found, nil
}
func (h *threadDetailsHost) CallNodeWorkspacePortStop(ctx context.Context, sid, root string, pid int) {
	_, _, _ = h.a.gwMgr().CallNodeRaw(ctx, sid, "workspace.ports.stop", kongrpc.WorkspacePortStopInput{RootPath: root, PID: pid})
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
	h.a.worktreeUI().CheckoutPR(blockID, sid, root, pid, sessionID, ref)
}
func (h *threadDetailsHost) RebindSessionToWorktree(blockID, sid, sessionID, wtPath, branch string) {
	h.a.worktreeUI().RebindSession(blockID, sid, sessionID, wtPath, branch)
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
	if pv := h.a.agent.panes[args.BlockID]; pv != nil {
		picker = &pv.wtPicker
	}
	h.a.worktreeUI().RenderRepoSwitcher(c, worktreeui.PopoverCtrlArgs{
		Palette: args.Palette, Tones: args.Tones, Surface: args.Surface, Tx: args.Tx,
		BlockID: args.BlockID, Picker: picker, RepoPaths: args.RepoPaths,
	})
}
func (h *threadDetailsHost) RenderProjectMonogram(c *ui.Context, dark bool, p kit.Palette, name string) {
	kit.RenderProjectMonogram(c, kit.ProjectMonogramOpts{Dark: dark, P: p, Name: name, Size: 17, Radius: 4, FontSize: 9.5})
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

func toToolCardItem(it *agentRenderItem) *toolcards.Item {
	if it == nil {
		return nil
	}
	return &toolcards.Item{
		ItemKey:            agentchat.ItemKey(it),
		ID:                 it.ID,
		TurnID:             it.TurnID,
		Kind:               it.Kind,
		Source:             it.Source,
		Text:               it.Text,
		Command:            it.Command,
		Cwd:                it.Cwd,
		Output:             it.Output,
		ExitCode:           it.ExitCode,
		Actions:            it.Actions,
		Changes:            it.Changes,
		Query:              it.Query,
		Status:             it.Status,
		Completed:          it.Completed,
		Media:              it.Media,
		Subagents:          it.Subagents,
		SchedulerEvent:     it.SchedulerEvent,
		ApprovalOutcome:    it.ApprovalOutcome,
		HandlerAttribution: it.HandlerAttribution,
		DetailTruncated:    it.DetailMeta.DetailTruncated,
	}
}

type toolCardSession struct {
	a    *app
	sv   *agentSessionView
	item *agentRenderItem
}

func (s *toolCardSession) IsToolFullExpanded(itemKey, itemID string) bool {
	if s == nil || s.sv == nil || len(s.sv.Disclosures.ExpandedToolFull) == 0 {
		return false
	}
	if itemKey != "" && s.sv.Disclosures.ExpandedToolFull[itemKey] {
		return true
	}
	return itemID != "" && s.sv.Disclosures.ExpandedToolFull[itemID]
}
func (s *toolCardSession) SetToolFullExpanded(itemKey, itemID string, expanded bool) {
	if s == nil || s.sv == nil {
		return
	}
	if s.sv.Disclosures.ExpandedToolFull == nil {
		s.sv.Disclosures.ExpandedToolFull = make(map[string]bool)
	}
	if expanded {
		if itemKey != "" {
			s.sv.Disclosures.ExpandedToolFull[itemKey] = true
		}
		if itemID != "" {
			s.sv.Disclosures.ExpandedToolFull[itemID] = true
		}
		return
	}
	if itemKey != "" {
		delete(s.sv.Disclosures.ExpandedToolFull, itemKey)
	}
	if itemID != "" {
		delete(s.sv.Disclosures.ExpandedToolFull, itemID)
	}
}
func (s *toolCardSession) IsToolExpanded(itemKey, itemID string) bool {
	if s == nil || s.sv == nil || len(s.sv.Disclosures.ExpandedTools) == 0 {
		return false
	}
	if itemKey != "" && s.sv.Disclosures.ExpandedTools[itemKey] {
		return true
	}
	return itemID != "" && s.sv.Disclosures.ExpandedTools[itemID]
}
func (s *toolCardSession) SetToolExpanded(itemKey, itemID string, expanded bool) {
	if s == nil || s.sv == nil {
		return
	}
	if s.sv.Disclosures.ExpandedTools == nil {
		s.sv.Disclosures.ExpandedTools = make(map[string]bool)
	}
	if itemKey != "" {
		s.sv.Disclosures.ExpandedTools[itemKey] = expanded
	}
	if itemID != "" {
		s.sv.Disclosures.ExpandedTools[itemID] = expanded
	}
}
func (s *toolCardSession) ToolScrollState(key string) *ui.ScrollState {
	return s.sv.toolScrollState(key)
}
func (s *toolCardSession) PeekToolScrollState(key string) *ui.ScrollState {
	if s == nil || s.sv == nil || s.sv.toolScrolls == nil {
		return nil
	}
	return s.sv.toolScrolls[key]
}
func (s *toolCardSession) ToolCompactHeight(key string) float32 {
	if s == nil || s.sv == nil || s.sv.Disclosures.ToolCompactHeights == nil {
		return 0
	}
	return s.sv.Disclosures.ToolCompactHeights[key]
}
func (s *toolCardSession) SetToolCompactHeight(key string, h float32) {
	if s == nil || s.sv == nil {
		return
	}
	if s.sv.Disclosures.ToolCompactHeights == nil {
		s.sv.Disclosures.ToolCompactHeights = make(map[string]float32)
	}
	s.sv.Disclosures.ToolCompactHeights[key] = h
}
func (s *toolCardSession) CloseToolNavsForItem(key string) { s.sv.closeToolNavsForItem(key) }
func (s *toolCardSession) ToolNavOpenPtr(navKey string) *bool {
	return s.sv.toolNavOpenPtr(navKey)
}
func (s *toolCardSession) ToggleToolNav(navKey string) { s.sv.toggleToolNav(navKey) }
func (s *toolCardSession) ToolSectionOffset(itemID string, idx int) float32 {
	return s.sv.getToolSectionOffset(itemID, idx)
}
func (s *toolCardSession) SetToolSectionOffsets(itemID string, offsets []float32) {
	s.sv.setToolSectionOffsets(itemID, offsets)
}
func (s *toolCardSession) CopiedToolState() (string, time.Time) {
	if s == nil || s.sv == nil {
		return "", time.Time{}
	}
	return s.sv.Disclosures.CopiedToolKey, s.sv.Disclosures.CopiedToolAt
}
func (s *toolCardSession) SetCopiedToolState(key string, at time.Time) {
	if s == nil || s.sv == nil {
		return
	}
	s.sv.Disclosures.CopiedToolKey = key
	s.sv.Disclosures.CopiedToolAt = at
}
func (s *toolCardSession) BumpDisclosureExpandSeq() {
	if s != nil && s.sv != nil {
		s.sv.Disclosures.DisclosureExpandSeq++
	}
}
func (s *toolCardSession) PullItemDetail(sessionID, turnID, itemID string) {
	if s == nil || s.a == nil {
		return
	}
	if s.item != nil {
		s.item.DetailMeta.DetailError = false
	} else if s.sv != nil {
		if target := s.sv.LookupRenderItem(turnID, itemID); target != nil {
			target.DetailMeta.DetailError = false
		}
	}
	s.a.agentPullItemDetail(sessionID, turnID, itemID)
}
func (s *toolCardSession) RenderItemPullStatus(c *ui.Context, args toolcards.PullStatusArgs) {
	if s == nil || s.a == nil || s.item == nil {
		return
	}
	s.a.renderAgentItemPullStatus(c, agentItemPullStatusArgs{
		t: args.T, p: args.P, tones: args.Tones, tx: args.Tx,
		sessionID: args.SessionID, sv: s.sv, item: s.item, key: args.Key,
	})
}
func (s *toolCardSession) IsMergedGoalCompleted(blockID, itemID string) bool {
	if s == nil || s.a == nil || s.sv == nil {
		return false
	}
	var sess agentproto.Session
	if blk := s.a.ensureLayout().Blocks[blockID]; blk != nil && blk.SessionID != "" {
		sess, _ = s.a.agentFindSession(blk.SessionID)
	}
	mergedItem, _ := agentMergedGoalCompletedEvent(s.sv, s.a.effectiveSessionGoal(s.sv, sess))
	return mergedItem != nil && ((s.item != nil && mergedItem == s.item) || (mergedItem.ID != "" && mergedItem.ID == itemID))
}

type toolCardsHost struct{ a *app }

func (h *toolCardsHost) BlockSessionID(blockID string) string {
	if blk := h.a.ensureLayout().Blocks[blockID]; blk != nil {
		return blk.SessionID
	}
	return ""
}
func (h *toolCardsHost) BlockWorkspaceServerID(blockID string) string {
	return h.a.blockWorkspaceServerIDByID(blockID)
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
func (h *toolCardsHost) ActiveGatewayClient() *kongrpc.Client {
	return h.a.activeKongdClient()
}
func (h *toolCardsHost) TargetNodeID(serverID string) string {
	return h.a.gwMgr().TargetNodeID(serverID)
}
func (h *toolCardsHost) ReadNodeFileBytes(ctx context.Context, serverID, path string, maxBytes int64) ([]byte, int64, bool, error) {
	return h.a.gwMgr().ReadNodeFileBytes(ctx, serverID, path, maxBytes)
}
func (h *toolCardsHost) RemoteMediaCacheRoot() string { return h.a.gwMgr().RemoteMediaCacheRoot() }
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
func (h *toolCardsHost) TouchHapticSelection(c *ui.Context) { h.a.touchHapticSelection(c) }
func (h *toolCardsHost) TrackDisclosureAnchor(blockID, anchorKey string, el ui.Element) {
	trackAgentDisclosureAnchor(h.a.agent.panes[blockID], anchorKey, el)
}
func (h *toolCardsHost) ArmDisclosureAnchor(blockID, anchorKey string, el ui.Element, disableMotion bool) {
	armAgentDisclosureAnchor(h.a.agent.panes[blockID], anchorKey, el, disableMotion)
}
func (h *toolCardsHost) SetDisclosureAnimating(blockID string) {
	if pv := h.a.agent.panes[blockID]; pv != nil {
		pv.scrollAnchor.disclosureAnimating = true
	}
}
func (h *toolCardsHost) HoldScrollFrames(blockID string, frames int) {
	if pv := h.a.agent.panes[blockID]; pv != nil && pv.scrollAnchor.holdScrollFrames < frames {
		pv.scrollAnchor.holdScrollFrames = frames
	}
}
func (h *toolCardsHost) CardMarkdownOptions(c *ui.Context, args toolcards.MarkdownOptsArgs) *markdown.Options {
	return h.a.agentCardMarkdownOptions(c, agentMarkdownOptsArgs{
		t: args.T, p: args.P, tones: args.Tones, ct: args.CardPalette,
		pv: h.a.agent.panes[args.BlockID], blockID: args.BlockID,
		projectRoot: args.ProjectRoot, tx: args.Tx,
	})
}
func (h *toolCardsHost) PrepareTraceStepCard(c *ui.Context, args toolcards.TraceStepCardArgs) (toolcards.CardPrep, bool) {
	var rawItem *agentRenderItem
	if args.Item != nil {
		if sessID := h.BlockSessionID(args.BlockID); sessID != "" {
			if sv := h.a.agent.sessions[sessID]; sv != nil {
				rawItem = sv.LookupRenderItem(args.Item.TurnID, args.Item.ID)
			}
		}
		if rawItem == nil {
			rawItem = &agentRenderItem{
				UIKey: args.Item.ItemKey, ID: args.Item.ID, TurnID: args.Item.TurnID,
				Kind: args.Item.Kind, Source: args.Item.Source, Text: args.Item.Text,
				Output: args.Item.Output, Query: args.Item.Query, Status: args.Item.Status,
				Media: args.Item.Media, ApprovalOutcome: args.Item.ApprovalOutcome,
			}
		}
	}
	rc := agentTraceCardRenderCtx{
		palette: args.Palette, tones: args.Tones, cardPalette: args.CardPalette,
		tx: args.Tx, cardMdOpts: args.CardMdOpts,
	}
	return h.a.prepareAgentTraceStepCard(c, rc, args.BlockID, args.ProjectRoot, rawItem)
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
func (h *toolCardsHost) OpenVideoPreview(title, path, blockID, baseDir string) {
	h.a.media().OpenVideoPreview(mediaui.VideoPreviewOpenOpts{
		Title: title, Path: path, BlockID: blockID, BaseDir: baseDir,
	})
}
func (h *toolCardsHost) PreviewMedia(blockID, projectRoot string, m agentproto.MediaInput, label string) {
	h.a.agentPreviewMedia(blockID, projectRoot, m, label)
}
func (h *toolCardsHost) MediaDisplayName(tx locales.Messages, m agentproto.MediaInput) string {
	return agentMediaDisplayName(tx, m)
}
func (h *toolCardsHost) ActionBlockedToast(title, detail string) {
	h.a.shell().ActionBlockedToast(title, detail)
}
func (h *toolCardsHost) ResolveSchedulerEventCopy(tx locales.Messages, meta *agentproto.SchedulerEventMeta, title, detail string) (string, string) {
	return orchestratorui.ResolveSchedulerEventCopy(tx, meta, title, detail)
}
func (h *toolCardsHost) ParseGoalCompletedDetail(raw string) (summary, evidence string, ok bool) {
	return parseGoalCompletedDetail(raw)
}
func (h *toolCardsHost) OpenSwarmBoardAtSeq(blockID string, seq int64) {
	if blk := h.a.ensureLayout().Blocks[blockID]; blk != nil && blk.SessionID != "" {
		h.a.ensureSwarmBoardSplitOpen(blockID, blk.SessionID)
		h.a.swarmBoardJumpToSeq(blk.SessionID, seq)
	}
}
