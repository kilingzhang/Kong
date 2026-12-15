package main

import (
	"context"
	"errors"
	chat "kong/internal/ui/chat"
	"math"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	companionui "kong/internal/ui/chat/companion"
	translationui "kong/internal/ui/chat/translation"
	creationui "kong/internal/ui/creation"
	"kong/internal/ui/kit"
	orchestratorui "kong/internal/ui/orchestrator"
	settingsui "kong/internal/ui/settings"
	shellui "kong/internal/ui/shell"
	"kong/internal/workshopslot"
	"kong/locales"
)

type creationHost struct {
	a *app
}

func (h *creationHost) LaunchSlot() string { return h.a.subsystems.launchOpts.Slot }
func (h *creationHost) BootFallbackReason() string {
	return h.a.subsystems.launchOpts.BootFallbackReason
}
func (h *creationHost) UpgradedFromSlot() string { return h.a.subsystems.launchOpts.UpgradedFromSlot }
func (h *creationHost) CoreBuildID() string      { return CoreBuildID }
func (h *creationHost) StateDir() string         { return h.a.chatCtrl().AgentStateDir() }
func (h *creationHost) ServerGen() uint64        { return h.a.server.Gen }
func (h *creationHost) ServerConnected() bool    { return h.a.server.Connected }
func (h *creationHost) GatewayAvailable() bool   { return h.a.gateway() != nil }
func (h *creationHost) RuntimeReady() bool       { return h.a.winLifecycle.runtimeReady }

func (a *app) creationModeEnabled() bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	nc, ok := a.gwMgr().NodeConfigFor(localServerID)
	return ok && nc.CreationModeEnabled
}

func (h *creationHost) CreationModeEnabled() bool { return h.a.creationModeEnabled() }

func (h *creationHost) SetCreationModeEnabled(enabled bool, done func(error)) {
	nc, ok := h.a.gwMgr().NodeConfigFor(localServerID)
	if !ok || h.a.gateway() == nil {
		done(errors.New(h.a.msg().SidebarNotConnected()))
		return
	}
	nc.CreationModeEnabled = enabled
	h.a.profileSync().PushNodeConfigAsync(localServerID, nc, nil, false, func(saved kongproto.NodeConfig, err error) {
		if err == nil && saved.CreationModeEnabled != enabled {
			err = errors.New(h.a.msg().CreationModeSaveFailed())
		}
		if err == nil && !enabled {
			h.a.chatCtrl().ForgetDisabledCreationSelection()
		}
		done(err)
	})
}

func (h *creationHost) WithMetalHUDLaunchEnv(env []string) []string {
	return shellui.WithMetalHUDLaunchEnv(env, false)
}

func (h *creationHost) CallLocalNode(ctx context.Context, method string, params, out any) error {
	gw := h.a.gateway()
	if gw == nil {
		return hostNotConnectedError{ServerID: localServerID}
	}
	err := gw.CallNode(ctx, "", method, params, out)
	return err
}

func (h *creationHost) RunOnMain(fn func()) { mygo.RunOnMain(fn) }
func (h *creationHost) ConnectServerAsync() { h.a.gwMgr().ConnectServerAsync() }
func (h *creationHost) Tx(c *ui.Context) locales.Messages {
	return h.a.tx(c)
}
func (h *creationHost) Msg() locales.Messages { return h.a.msg() }
func (h *creationHost) InvalidateAllWindows() { h.a.invalidateAllWindows() }
func (h *creationHost) RecordLocalMutationAgentIndex(idx *agentproto.IndexSnapshot) {
	h.a.gwMgr().RecordLocalMutationAgentIndex(idx)
}

func (h *creationHost) SwitchToWorkspaceSession(sessionID, draft string) {
	h.a.section = sectionWorkspace
	h.a.chatCtrl().BindActivePaneToSession(sessionID)
	if draft != "" {
		if wl := h.a.wsCtrl().EnsureLayout(); wl != nil {
			if win := wl.ActiveWindow(); win != nil && win.FocusedBlockID != "" {
				pv := h.a.chatCtrl().State.EnsurePaneView(win.FocusedBlockID)
				pv.Draft = draft
			}
		}
	}
}

func (h *creationHost) FirstCreationSessionTitle() string {
	for _, sess := range h.a.chatCtrl().State.Index.Sessions {
		if sess.IsCreation() {
			return strings.TrimSpace(agentproto.CleanSubagentResultPreview(chat.AgentSessionTitleText(sess.Title), 0))
		}
	}
	return ""
}

func (h *creationHost) OpenMainWindow() {
	h.a.wsCtrl().OpenMainWindow()
}

func (h *creationHost) OpenWorkshopSettings() {
	h.a.settings.Navigate(settingsui.CategoryIndex("advanced"))
	h.a.settings.NavigateSubpage("creative_workshop")
	if h.a.winLifecycle.runtimeReady {
		h.a.openSettings()
	}
}

func (h *creationHost) RevealErrorInSettings() {
	h.a.settings.Navigate(settingsui.CategoryIndex("advanced"))
	if h.a.winLifecycle.runtimeReady {
		h.a.openSettings()
	}
}

func (h *creationHost) CloseSettingsSubpageAndWindow() {
	h.a.settings.NavigateSubpage("")
	if h.a.winLifecycle.settingsWin != nil && !h.a.winLifecycle.settingsWin.IsDestroyed() {
		h.a.winLifecycle.settingsWin.Close()
	}
}

func (h *creationHost) OpenCreationPopoverOnFocusedPane() {
	wl := h.a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	if win == nil {
		return
	}
	blk := wl.Blocks[win.FocusedBlockID]
	if blk == nil || blk.Kind != blockKindAgentChat {
		return
	}
	proj, _ := h.a.chatCtrl().AgentPaneProject(blk)
	sess, hasSess := h.a.chatCtrl().AgentFindSession(blk.SessionID)
	if !proj.IsCreation() && !(hasSess && sess.IsCreation()) {
		return
	}
	if pv := h.a.chatCtrl().State.EnsurePaneView(blk.ID); pv != nil {
		pv.ReqDeck.CreationPopoverOpen = true
	}
}

func (h *creationHost) CloseCreationPopoverOnFocusedPane() {
	if wl := h.a.wsCtrl().EnsureLayout(); wl != nil {
		if win := wl.ActiveWindow(); win != nil && win.FocusedBlockID != "" {
			if pv := h.a.chatCtrl().State.Panes[win.FocusedBlockID]; pv != nil {
				pv.ReqDeck.CreationPopoverOpen = false
			}
		}
	}
}

func (h *creationHost) HandleActivity(id, title, body, status string) {
	h.a.shell().HandleActivity(shellui.ActivityEvent{
		ID:     id,
		Title:  title,
		Body:   body,
		Status: status,
	})
}

func (h *creationHost) ClearActivity(id string) {
	h.a.shell().ClearActivity(id)
}

func (h *creationHost) SaveUISnapshot(path string) error {
	return h.a.saveCreationUISnapshot(path)
}

func (h *creationHost) DisconnectServerClient() {
	h.a.gwMgr().DisconnectServerClient()
}

func (h *creationHost) StopLocalServerForce(ctx context.Context) {
	_ = daemonctl.Stop(ctx, h.a.server.Cfg, daemonctl.StopOptions{Force: true})
}

func (h *creationHost) AllowQuitAndExit() {
	h.a.allowQuit = true
	if h.a.winLifecycle.runtimeReady {
		mygo.App.Quit()
	}
}

func (h *creationHost) AgentSurfaces(t *ui.Theme, p kit.Palette) kit.AgentSurfaceSpec {
	return h.a.agentSurfaces(t, p)
}

func (h *creationHost) ChatTones(t *ui.Theme, p kit.Palette) (secondary, tertiary, cardBorder ui.Color) {
	tones := h.a.agentChatTones(t, p)
	return tones.Secondary, tones.Tertiary, tones.CardBorder
}

func (h *creationHost) PillMotionDisabled(c *ui.Context) bool {
	return h.a.agentMotionDisabled(c)
}

func (h *creationHost) HD2DEnergyScale(c *ui.Context) float32 {
	return h.a.hd2dEnergyScale(c)
}

func (h *creationHost) MonoFontFamily() string {
	return h.a.monoFontFamily()
}

func (h *creationHost) ScaledCardMonoFont(base float32) float32 {
	return h.a.scaledCardMonoFont(base)
}

func (h *creationHost) RenderNoticeBanner(c *ui.Context, p kit.Palette, key, status, msg string) {
	h.a.chatCtrl().RenderAgentNoticeBanner(c, p, key, status, msg)
}

func (h *creationHost) RenderAgentMarkdown(c *ui.Context, opts creationui.AgentMarkdownOpts) ui.Element {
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

func (h *creationHost) StyleTrayFieldSurface(c *ui.Context, el ui.Element, dark bool, p kit.Palette) {
	tones := h.a.agentChatTones(c.Theme(), p)
	kit.AgentTrayFieldSurface(el, dark, p, tones, false, false)
}

func (h *creationHost) RenderPopoverActionButton(c *ui.Context, o creationui.PopoverButtonOpts) {
	t := c.Theme()
	tones := h.a.agentChatTones(t, o.Palette)
	surf := h.a.agentSurfaces(t, o.Palette)
	btn := kit.AgentReqActionButton(c, kit.AgentReqButtonOpts{
		Palette:       o.Palette,
		Tones:         tones,
		Surface:       surf,
		Key:           o.Key,
		Label:         o.Label,
		Primary:       o.Primary,
		Disabled:      o.Disabled,
		DisableMotion: o.DisableMotion,
		OnClick:       o.OnClick,
	})
	fg := o.Palette.Text
	if o.Primary {
		fg = o.Palette.AccentOnSolid
	} else if o.Disabled {
		fg = tones.Tertiary
	}
	btn.Children(func() {
		ui.Text(c, o.Label).FontSize(11.5).FontWeight(500).TextColor(fg).SingleLine()
	})
}

type uiContinuityPaneDraft struct {
	SessionID       string `json:"session_id,omitempty"`
	Draft           string `json:"draft,omitempty"`
	ModelOverride   string `json:"model_override,omitempty"`
	EffortOverride  string `json:"effort_override,omitempty"`
	SandboxOverride string `json:"sandbox_override,omitempty"`
	TargetProjectID string `json:"target_project_id,omitempty"`
	// DeviceID is the computer picked to run the agent, which the overrides
	// were chosen for.
	DeviceID            string `json:"device_id,omitempty"`
	WorkspaceAttachMode string `json:"workspace_attach_mode,omitempty"`
}

type uiContinuitySnapshot struct {
	V                int                              `json:"v"`
	SavedAt          string                           `json:"saved_at"`
	Section          string                           `json:"section,omitempty"`
	Collapsed        bool                             `json:"collapsed,omitempty"`
	ActiveWindowID   string                           `json:"active_window_id,omitempty"`
	Windows          []*WorkspaceWindow               `json:"windows,omitempty"`
	Blocks           map[string]*UIBlock              `json:"blocks,omitempty"`
	PaneDrafts       map[string]uiContinuityPaneDraft `json:"pane_drafts,omitempty"`
	SelectedProject  string                           `json:"selected_project,omitempty"`
	SettingsOpen     bool                             `json:"settings_open,omitempty"`
	SettingsSelected int                              `json:"settings_selected,omitempty"`
	SettingsSubpage  string                           `json:"settings_subpage,omitempty"`
}

func (a *app) saveCreationUISnapshot(path string) error {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	a.chatCtrl().FlushComposerDraftsNow()
	wl := a.wsCtrl().EnsureLayout()
	drafts := make(map[string]uiContinuityPaneDraft)
	for blockID, pv := range a.chatCtrl().State.Panes {
		if pv == nil {
			continue
		}
		if pv.Draft == "" && pv.PickerUI.ModelOverride == "" && pv.PickerUI.EffortOverride == "" && pv.PickerUI.SandboxOverride == "" && pv.TargetProjectID == "" && pv.DevicePlacement.Target() == "" {
			continue
		}
		var sessID string
		if blk := wl.Blocks[blockID]; blk != nil {
			sessID = blk.SessionID
		}
		drafts[blockID] = uiContinuityPaneDraft{
			SessionID:       sessID,
			Draft:           pv.Draft,
			ModelOverride:   pv.PickerUI.ModelOverride,
			EffortOverride:  pv.PickerUI.EffortOverride,
			SandboxOverride: pv.PickerUI.SandboxOverride,
			TargetProjectID: pv.TargetProjectID,

			DeviceID:            pv.DevicePlacement.Target(),
			WorkspaceAttachMode: pv.DevicePlacement.WorkspaceAttachMode,
		}
	}
	snap := uiContinuitySnapshot{
		V:                1,
		SavedAt:          time.Now().UTC().Format(time.RFC3339),
		Section:          a.section,
		Collapsed:        a.collapsed,
		ActiveWindowID:   wl.ActiveWindowID,
		Windows:          wl.Windows,
		Blocks:           wl.Blocks,
		PaneDrafts:       drafts,
		SelectedProject:  a.chatCtrl().State.SidebarSearch.SelectedProjectID,
		SettingsOpen:     a.winLifecycle.settingsWin != nil && !a.winLifecycle.settingsWin.IsDestroyed(),
		SettingsSelected: a.settings.Nav.Selected,
		SettingsSubpage:  a.settings.Nav.Subpage,
	}
	return workshopslot.WriteJSONAtomic(path, snap)
}

func (a *app) restoreCreationUISnapshot(path string) {
	path = strings.TrimSpace(path)
	if path == "" {
		return
	}
	var snap uiContinuitySnapshot
	if err := workshopslot.ReadJSONFile(path, &snap); err != nil {
		return
	}
	_ = os.Remove(path)
	if snap.V != 1 {
		return
	}
	if snap.Section != "" {
		a.section = snap.Section
	}
	a.collapsed = snap.Collapsed
	if snap.SelectedProject != "" {
		a.chatCtrl().State.SidebarSearch.SelectedProjectID = snap.SelectedProject
	}
	if len(snap.Windows) > 0 && len(snap.Blocks) > 0 {
		maxSuffix := 0
		bump := func(id string) {
			if idx := strings.LastIndexByte(id, '-'); idx >= 0 {
				if n, err := strconv.Atoi(id[idx+1:]); err == nil && n > maxSuffix {
					maxSuffix = n
				}
			}
		}
		for _, w := range snap.Windows {
			bump(w.ID)
			for _, l := range w.Layers {
				bump(l.ID)
				var walk func(n *SplitNode)
				walk = func(n *SplitNode) {
					if n == nil {
						return
					}
					bump(n.ID)
					walk(n.First)
					walk(n.Second)
				}
				walk(l.Layout)
			}
		}
		for bid := range snap.Blocks {
			bump(bid)
		}
		a.layout = &workspaceLayout{
			Windows:        snap.Windows,
			ActiveWindowID: snap.ActiveWindowID,
			Blocks:         snap.Blocks,
			NextID:         maxSuffix + 1,
			OnCloseBlock:   a.wsCtrl().ParkSideChatPanesForClosingBlock,
			OnDeleteBlock:  a.deletePaneBlock,
		}
		if a.layout.ActiveWindow() == nil && len(a.layout.Windows) > 0 {
			a.layout.ActiveWindowID = a.layout.Windows[0].ID
		}
	}
	for blockID, d := range snap.PaneDrafts {
		pv := a.chatCtrl().State.EnsurePaneView(blockID)
		pv.ScrollAnchor.LastSessionID = d.SessionID
		pv.Draft = d.Draft
		pv.PickerUI.ModelOverride = d.ModelOverride
		pv.PickerUI.EffortOverride = d.EffortOverride
		pv.PickerUI.SandboxOverride = d.SandboxOverride
		pv.TargetProjectID = d.TargetProjectID
		if d.SessionID == "" {
			pv.DevicePlacement.TargetServerID = d.DeviceID
			pv.DevicePlacement.WorkspaceAttachMode = d.WorkspaceAttachMode
			pv.ComposerSelDevice = d.DeviceID
			pv.ComposerSelProject = d.TargetProjectID
			if pv.ComposerSelProject == "" {
				if blk := a.wsCtrl().EnsureLayout().Blocks[blockID]; blk != nil {
					if proj, ok := a.chatCtrl().AgentPaneProject(blk); ok {
						pv.ComposerSelProject = proj.ID
					}
				}
			}
		}
		if blk := a.wsCtrl().EnsureLayout().Blocks[blockID]; blk != nil {
			a.chatCtrl().RestoreComposerDraftMissingFieldsForPane(blk, pv)
		}
	}
	if snap.SettingsSelected >= 0 && snap.SettingsSelected < len(settingsui.Categories) {
		a.settings.Nav.Selected = snap.SettingsSelected
	}
	a.settings.Nav.Subpage = snap.SettingsSubpage
}

type externalThreadsHost struct {
	a *app
}

func (h *externalThreadsHost) SplitServerEntityID(id string) (string, string) {
	return splitServerEntityID(id)
}
func (h *externalThreadsHost) EnsureServerReadyForAction(sid string) {
	h.a.gwMgr().EnsureServerReadyForAction(sid)
}
func (h *externalThreadsHost) ServerGenFor(sid string) uint64 { return h.a.gwMgr().ServerGenFor(sid) }
func (h *externalThreadsHost) RunAgentRPC(fn func())          { h.a.gwMgr().RunAgentRPC(fn) }
func (h *externalThreadsHost) CallAgentRPC(ctx context.Context, sid, method string, params, out any) (string, error) {
	return h.a.gwMgr().CallAgentRPC(ctx, sid, method, params, out)
}
func (h *externalThreadsHost) RunOnMain(fn func())    { h.a.agentRunOnMain(fn) }
func (h *externalThreadsHost) InterruptedErr() string { return h.a.msg().HistoryImportInterrupted() }
func (h *externalThreadsHost) BusyErr() string        { return h.a.msg().HistoryImportBusy() }
func (h *externalThreadsHost) BeginPendingSync(projectID string, timeout time.Duration) (string, bool) {
	opKey := chat.AgentPendingOpKey(chat.AgentPendingSync, projectID)
	if opKey != "" && !h.a.chatCtrl().BeginAgentPendingOp(opKey, timeout, "") {
		return "", false
	}
	return opKey, true
}
func (h *externalThreadsHost) FinishPendingOp(opKey string) {
	h.a.chatCtrl().FinishAgentPendingOp(opKey)
}
func (h *externalThreadsHost) RecordMutationAgentIndex(sid string, idx *agentproto.IndexSnapshot) {
	h.a.gwMgr().RecordMutationAgentIndex(sid, idx)
}
func (h *externalThreadsHost) InvalidateAllWindows() { h.a.invalidateAllWindows() }

func (a *app) externalThreadsHost() agentchat.ExternalThreadsHost {
	return &externalThreadsHost{a: a}
}

type scheduledTasksHost struct {
	a *app
}

func (h *scheduledTasksHost) NormalizeServerID(sid string) string { return normalizeServerID(sid) }
func (h *scheduledTasksHost) SplitServerEntityID(id string) (string, string) {
	return splitServerEntityID(id)
}
func (h *scheduledTasksHost) QualifyServerEntityID(sid, raw string) string {
	return qualifyServerEntityID(sid, raw)
}
func (h *scheduledTasksHost) HasControlBackendFor(sid string) bool {
	return h.a.gwMgr().HasControlBackendFor(sid)
}
func (h *scheduledTasksHost) ServerIDs() []string {
	ids := make([]string, 0, 4)
	hasLocal := h.a.gwMgr().HasControlBackendFor(localServerID)
	h.a.gw.Mu.RLock()
	hasHosts := len(h.a.gw.Hosts) > 0
	if hasLocal || (h.a.wsCtrl().IsDesktopPlatform() && !hasHosts) {
		ids = append(ids, localServerID)
	}
	for sid, conn := range h.a.gw.Nodes {
		if sid == "" || sid == localServerID || conn == nil || conn.Summary.IsIngress || !conn.Connected {
			continue
		}
		ids = append(ids, sid)
	}
	h.a.gw.Mu.RUnlock()
	sortRemoteServerIDs(ids, h.a.gwMgr().ServerLabel)
	return ids
}
func (h *scheduledTasksHost) RunAgentRPC(fn func()) { h.a.gwMgr().RunAgentRPC(fn) }
func (h *scheduledTasksHost) CallServerNode(ctx context.Context, sid, method string, params, out any) error {
	return h.a.gwMgr().CallServerNode(ctx, sid, method, params, out)
}
func (h *scheduledTasksHost) PostUIUpdate(fn func()) { h.a.postHubUIUpdate(fn) }
func (h *scheduledTasksHost) InvalidateAllWindows()  { h.a.invalidateAllWindows() }
func (h *scheduledTasksHost) OpenScheduledTasksSettingsUI(sid string, editTask *agentproto.ScheduledTask) {
	h.a.settingsCtrl().SelectSettingsTargetDevice(sid)
	h.a.settings.Navigate(settingsui.CategoryIndex("scheduled_tasks"))
	h.a.settings.Nav.ShowCategories = false
	h.a.openSettings()
	if editTask != nil {
		h.a.settings.OpenEditScheduledTaskEditor(sid, *editTask)
	}
	h.a.invalidateAllWindows()
}
func (h *scheduledTasksHost) IndexSnapshot() agentproto.IndexSnapshot {
	return h.a.chatCtrl().State.Index
}
func (h *scheduledTasksHost) EnsureModelCatalogsAsync(sid string) {
	if cxSt, ok := h.a.chatCtrl().CodexStatusForServer(sid); !ok || len(cxSt.Models) == 0 {
		h.a.chatCtrl().RefreshCodexStatusForServerAsync(sid)
	}
	if agySt, ok := h.a.chatCtrl().AntigravityStatusForServer(sid); !ok || !agySt.Account.SignedIn || len(agySt.Models) == 0 {
		h.a.chatCtrl().RefreshAntigravityStatusForServerAsync(sid)
	}
	if clSt, ok := h.a.settingsCtrl().ClaudeStatusForServer(sid); !ok || !clSt.Probed || len(clSt.Models) == 0 {
		h.a.settingsCtrl().RefreshClaudeStatusForServerAsync(sid, false)
	}
	if sid != localServerID {
		h.a.gwMgr().RefreshExternalCLIBinariesForServerAsync(sid)
	}
}

// botsHost adapts the app to agentchat.BotsHost. Bots use the same host set as scheduled tasks.
type botsHost struct {
	scheduledTasksHost
}

func (h *botsHost) ServerLabel(sid string) string { return h.a.gwMgr().ServerLabel(sid) }

func (a *app) bots() *agentchat.BotsController {
	if a.chatCtrl().State.Bots == nil {
		a.chatCtrl().State.Bots = agentchat.NewBotsController(&botsHost{scheduledTasksHost{a: a}})
	}
	return a.chatCtrl().State.Bots
}

func (a *app) scheduledTasks() *agentchat.ScheduledTasksController {
	if a.chatCtrl().State.ScheduledTasks == nil {
		a.chatCtrl().State.ScheduledTasks = agentchat.NewScheduledTasksController(&scheduledTasksHost{a: a})
	}
	return a.chatCtrl().State.ScheduledTasks
}

func (a *app) orchestratorPaneArgs(c *ui.Context, t *ui.Theme, p kit.Palette, blk *UIBlock) orchestratorui.PaneBlockArgs {
	tx := a.msg()
	sessID := blk.OwnerSessionID
	if sessID == "" {
		sessID = blk.SessionID
	}
	var sv *chat.SessionView
	var sess agentproto.Session
	var orc *agentproto.OrchestratorState
	var st *orchestratorui.PaneUIState
	var hasItems bool
	var softGate string
	var events []agentproto.SchedulerEventMeta
	var renderPlan func()
	if sessID != "" {
		sv = a.chatCtrl().State.EnsureSessionView(sessID)
		sess, _ = a.chatCtrl().AgentFindSession(sessID)
		orc = a.chatCtrl().EffectiveSessionOrchestrator(sv, sess)
		st = a.ensureOrchestratorPaneUIState(sessID)
		hasItems = len(sv.Items) > 0 || len(sv.Sched.SchedulerEvents) > 0
		softGate = sv.Sched.OrchestratorSoftGateNotice
		events = sv.Sched.SchedulerEvents
		if orc != nil && orc.Enabled && strings.TrimSpace(orc.ActivePlan) != "" {
			pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
			projectRoot := ""
			if proj, ok := a.chatCtrl().AgentFindProject(sess.ProjectID); ok {
				projectRoot = proj.RootPath
			}
			planText := strings.TrimSpace(orc.ActivePlan)
			renderPlan = func() {
				a.chatCtrl().RenderAgentMarkdown(c, chat.AgentMarkdownRenderOpts{
					T: t, Pv: pv, BlockID: blk.ID, ProjectRoot: projectRoot, Tx: tx,
					Source: planText, Style: chat.AgentMarkdownChatStyle,
				})
			}
		}
	}
	viewStatus := ""
	if sv != nil {
		viewStatus = sv.Status
	}
	return orchestratorui.PaneBlockArgs{
		Palette: p, BlockID: blk.ID, OwnerSessionID: blk.OwnerSessionID, SessionID: blk.SessionID,
		ViewStatus: viewStatus, SessStatus: sess.Status, HasItemsOrEvents: hasItems, MessageCount: sess.MessageCount,
		SoftGateNotice: softGate, SchedulerEvents: events, Orc: orc, State: st, RenderPlan: renderPlan,
	}
}

func (a *app) swarmBoardArgs(c *ui.Context, t *ui.Theme, p kit.Palette, blk *UIBlock, fadeContent bool) orchestratorui.SwarmBoardBlockArgs {
	sessID := blk.OwnerSessionID
	if sessID == "" {
		sessID = blk.SessionID
	}
	sv := a.chatCtrl().State.EnsureSessionView(sessID)
	st := a.ensureSwarmBoardUIState(sessID)
	return orchestratorui.SwarmBoardBlockArgs{
		Theme: t, Palette: p, Tones: a.agentChatTones(t, p), Tx: a.tx(c), BlockID: blk.ID, SessionID: sessID,
		ContentSeq: sv.ContentSeq, FadeContent: fadeContent, DisableMotion: a.agentMotionDisabled(c),
		MotionMode: kit.MotionMode(a.motion), Board: sv.SwarmBoard, State: st,
	}
}

func (a *app) findOrchestratorBlockInWindow(win *WorkspaceWindow, sessionID string) *UIBlock {
	return a.findCompanionBlockByKind(win, blockKindOrchestrator, sessionID)
}

func (a *app) findSwarmBoardBlockInWindow(win *WorkspaceWindow, sessionID string) *UIBlock {
	return a.findCompanionBlockByKind(win, blockKindSwarmBoard, sessionID)
}

func (a *app) findCompanionBlockByKind(win *WorkspaceWindow, kind, sessionID string) *UIBlock {
	if win == nil || sessionID == "" {
		return nil
	}
	wl := a.wsCtrl().EnsureLayout()
	var ids []string
	for _, layer := range win.Layers {
		kit.CollectLeafBlockIDs(layer.Layout, &ids)
	}
	for _, id := range ids {
		if blk := wl.Blocks[id]; blk != nil && blk.Kind == kind && (blk.OwnerSessionID == sessionID || blk.SessionID == sessionID) {
			return blk
		}
	}
	return nil
}

func (a *app) ensureCompanionSplitOpen(
	chatBlockID, sessionID, kind string, splitPct float32,
	findExisting func(*WorkspaceWindow, string) *UIBlock, focusExisting bool, onOpened func(),
) string {
	if strings.TrimSpace(sessionID) == "" {
		return ""
	}
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	if chatBlockID != "" {
		for _, w := range wl.Windows {
			var wIDs []string
			for _, l := range w.Layers {
				kit.CollectLeafBlockIDs(l.Layout, &wIDs)
			}
			for _, id := range wIDs {
				if id == chatBlockID {
					win = w
					break
				}
			}
		}
	}
	if win == nil {
		return ""
	}
	if existing := findExisting(win, sessionID); existing != nil {
		if onOpened != nil {
			onOpened()
		}
		if focusExisting {
			win.FocusedBlockID = existing.ID
		}
		a.invalidateAllWindows()
		return existing.ID
	}
	targetChatID := chatBlockID
	if targetChatID == "" {
		var ids []string
		for _, layer := range win.Layers {
			kit.CollectLeafBlockIDs(layer.Layout, &ids)
		}
		for _, id := range ids {
			if blk := wl.Blocks[id]; blk != nil && blk.Kind == blockKindAgentChat && blk.SessionID == sessionID {
				targetChatID = blk.ID
				break
			}
		}
	}
	if targetChatID == "" {
		return ""
	}
	newID := wl.SplitBlockSideWithPercent(targetChatID, "right", kind, splitPct)
	if newID == "" {
		return ""
	}
	if newBlk := wl.Blocks[newID]; newBlk != nil {
		newBlk.Companion = true
		newBlk.SessionID = sessionID
		newBlk.OwnerSessionID = sessionID
		newBlk.OwnerChatBlockID = targetChatID
		if chatBlk := wl.Blocks[targetChatID]; chatBlk != nil {
			newBlk.ServerID = chatBlk.ServerID
			newBlk.ProjectID = chatBlk.ProjectID
		}
	}
	if onOpened != nil {
		onOpened()
	}
	a.invalidateAllWindows()
	return newID
}

func (a *app) ensureOrchestratorSplitOpen(chatBlockID, sessionID string) string {
	return a.ensureCompanionSplitOpen(chatBlockID, sessionID, blockKindOrchestrator, orchestratorui.OrchestratorSplitPct, a.findOrchestratorBlockInWindow, true, func() {
		a.ensureOrchestratorPaneUIState(sessionID).Dismissed = false
	})
}

func (a *app) maybeAutoOpenOrchestratorSplit(sessionID string) {
	if strings.TrimSpace(sessionID) == "" || a.ensureOrchestratorPaneUIState(sessionID).Dismissed {
		return
	}
	a.autoOpenCompanionSplit(sessionID, blockKindOrchestrator, a.findOrchestratorBlockInWindow, a.ensureOrchestratorSplitOpen)
}

func (a *app) closeOrchestratorPaneBlock(blk *UIBlock) {
	if blk == nil || blk.Kind != blockKindOrchestrator {
		return
	}
	if sessID := kit.FirstNonEmptyString(blk.OwnerSessionID, blk.SessionID); sessID != "" {
		a.ensureOrchestratorPaneUIState(sessID).Dismissed = true
	}
}

func (a *app) ensureSwarmBoardSplitOpen(chatBlockID, sessionID string) string {
	return a.ensureCompanionSplitOpen(chatBlockID, sessionID, blockKindSwarmBoard, orchestratorui.SwarmBoardGoldenSplitPct, a.findSwarmBoardBlockInWindow, false, func() {
		a.ensureSwarmBoardUIState(sessionID).DismissedSwarmID = ""
	})
}

func (a *app) maybeAutoOpenSwarmBoardSplit(sessionID, swarmID string) {
	if strings.TrimSpace(sessionID) == "" || strings.TrimSpace(swarmID) == "" {
		return
	}
	if a.ensureSwarmBoardUIState(sessionID).DismissedSwarmID == swarmID {
		return
	}
	a.autoOpenCompanionSplit(sessionID, blockKindSwarmBoard, a.findSwarmBoardBlockInWindow, a.ensureSwarmBoardSplitOpen)
}

func (a *app) autoOpenCompanionSplit(sessionID, _ string, find func(*WorkspaceWindow, string) *UIBlock, open func(string, string) string) {
	wl := a.wsCtrl().EnsureLayout()
	for _, win := range wl.Windows {
		if find(win, sessionID) != nil {
			return
		}
		var ids []string
		for _, layer := range win.Layers {
			kit.CollectLeafBlockIDs(layer.Layout, &ids)
		}
		for _, id := range ids {
			if blk := wl.Blocks[id]; blk != nil && blk.Kind == blockKindAgentChat && !blk.Companion && blk.SessionID == sessionID {
				open(blk.ID, sessionID)
				return
			}
		}
	}
}

func (a *app) closeSwarmBoardBlock(blk *UIBlock) {
	if blk == nil || blk.Kind != blockKindSwarmBoard {
		return
	}
	if sessID := kit.FirstNonEmptyString(blk.OwnerSessionID, blk.SessionID); sessID != "" {
		if sv := a.chatCtrl().State.Sessions[sessID]; sv != nil && sv.SwarmBoard != nil {
			a.ensureSwarmBoardUIState(sessID).DismissedSwarmID = sv.SwarmBoard.SwarmID
		}
	}
}

func toCompanionBlockRef(blk *UIBlock) companionui.BlockRef {
	if blk == nil {
		return companionui.BlockRef{}
	}
	return companionui.BlockRef{
		ID:              blk.ID,
		SessionID:       blk.SessionID,
		OwnerSessionID:  blk.OwnerSessionID,
		KindIsAgentChat: blk.Kind == blockKindAgentChat,
		Companion:       blk.Companion,
		IsDraftSideChat: kit.IsDraftSideChatBlock(blk),
		SideChatTabs:    blk.SideChatTabs,
	}
}

func (h *companionHost) BeginPendingSideChatOp(parentSessionID string) (string, bool) {
	key := chat.AgentPendingOpKey(chat.AgentPendingSideChat, parentSessionID)
	return key, h.a.chatCtrl().BeginAgentPendingOp(key, companionui.SideChatOpTimeout, "")
}
func (h *companionHost) BeginPendingAction(kind, sessionID string, timeout time.Duration) (string, bool) {
	key := kind + ":" + sessionID
	return key, h.a.chatCtrl().BeginAgentPendingOp(key, timeout, "")
}
func (h *companionHost) IsPendingAction(c *ui.Context, kind, sessionID string) bool {
	return h.a.chatCtrl().AgentPendingOpActive(c, kind+":"+sessionID)
}
func (h *companionHost) FinishPendingOp(opKey string) { h.a.chatCtrl().FinishAgentPendingOp(opKey) }
func (h *companionHost) PanePickerOverrides(blockID string) (model, effort, sandbox string) {
	if pv := h.a.chatCtrl().State.Panes[blockID]; pv != nil {
		return pv.PickerUI.ModelOverride, pv.PickerUI.EffortOverride, pv.PickerUI.SandboxOverride
	}
	return "", "", ""
}
func (h *companionHost) ResolvePaneTurnOptions(blockID string) (model, effort, sandbox, serviceTier string) {
	blk := h.a.wsCtrl().EnsureLayout().Blocks[blockID]
	pv := h.a.chatCtrl().State.EnsurePaneView(blockID)
	return h.a.chatCtrl().AgentResolvePaneTurnOptions(blk, pv)
}
func (h *companionHost) PrepareComposerSideChatStart(parentBlockID, prompt string, fromComposer bool) (companionui.ComposerSideChatPayload, bool) {
	out := companionui.ComposerSideChatPayload{Prompt: prompt}
	if !fromComposer {
		return out, false
	}
	blk := h.a.wsCtrl().EnsureLayout().Blocks[parentBlockID]
	pv := h.a.chatCtrl().State.EnsurePaneView(parentBlockID)
	out.Media, out.Attachments = chat.AgentCombinePromptAndExplicitMedia(prompt, pv.Media, pv.Attachments)
	out.Skills = h.a.chatCtrl().AgentResolveSubmissionSkills(blk, pv, prompt, pv.SelectedSkills)
	out.OrigMentions = agentchat.CloneMentions(pv.Mentions)
	merged := out.OrigMentions
	if proj, ok := h.a.chatCtrl().AgentPaneProject(blk); ok {
		merged = chat.AgentMergeTypedFileMentions(prompt, proj.RootPath, merged)
	}
	out.Mentions = agentchat.PruneMentions(prompt, merged)
	if strings.TrimSpace(prompt) == "" && len(out.Media) == 0 && len(out.Attachments) == 0 && len(out.Skills) > 0 {
		out.Prompt = chat.AgentPrepareSubmitText(pv, "")
	}
	return out, true
}
func (h *companionHost) RestoreComposerSideChatDraft(parentBlockID, rawCommand string) {
	wl := h.a.wsCtrl().EnsureLayout()
	pv := h.a.chatCtrl().State.Panes[parentBlockID]
	blk := wl.Blocks[parentBlockID]
	if blk == nil || pv == nil || strings.TrimSpace(rawCommand) == "" || pv.Draft != "" {
		return
	}
	pv.Draft = rawCommand
	pv.TriggerUI.PendingTextReplace = &chat.AgentPendingReplace{Start: 0, End: math.MaxInt, Text: rawCommand}
	h.a.chatCtrl().SyncComposerDraftForPane(blk, pv)
	h.a.chatCtrl().FlushComposerDraftsNow()
}
func (h *companionHost) ConsumeComposerSideChatDraft(parentBlockID, rawCommand string, sent companionui.ComposerSideChatPayload) {
	wl := h.a.wsCtrl().EnsureLayout()
	pv := h.a.chatCtrl().State.Panes[parentBlockID]
	blk := wl.Blocks[parentBlockID]
	if blk == nil || pv == nil || pv.Draft != rawCommand {
		return
	}
	pv.Draft = ""
	pv.TriggerUI.PendingTextReplace = &chat.AgentPendingReplace{Start: 0, End: math.MaxInt, Text: ""}
	if len(sent.Attachments) > 0 && slices.Equal(pv.Attachments, sent.Attachments) {
		pv.Attachments = nil
	}
	if len(sent.Media) > 0 && slices.Equal(pv.Media, sent.Media) {
		pv.Media = nil
	}
	if len(sent.Skills) > 0 && slices.Equal(pv.SelectedSkills, sent.Skills) {
		pv.SelectedSkills = nil
	}
	if len(sent.OrigMentions) > 0 && slices.Equal(pv.Mentions, sent.OrigMentions) {
		pv.Mentions = nil
	}
	pv.ResetComposerTransientState()
	h.a.chatCtrl().SyncComposerDraftForPane(blk, pv)
	h.a.chatCtrl().FlushComposerDraftsNow()
}
func (h *companionHost) SubmitAgentTurn(opts companionui.SubmitTurnOpts) {
	var optItem *chat.AgentRenderItem
	if ri, ok := opts.PrebuiltOpt.(*chat.AgentRenderItem); ok {
		optItem = ri
	}
	h.a.chatCtrl().SubmitAgentTurn(chat.AgentTurnSubmitRequest{
		SessionID: opts.SessionID, BlockID: opts.BlockID, Prompt: opts.Prompt,
		Model: opts.Model, Effort: opts.Effort, SandboxMode: opts.SandboxMode, ServiceTier: opts.ServiceTier,
		Attachments: opts.Attachments, Media: opts.Media, Skills: opts.Skills, Mentions: opts.Mentions,
		PrebuiltOpt: optItem, OnStart: opts.OnStart,
	})
}
func (h *companionHost) PrepareDraftSideChatStart(opts companionui.DraftStartOpts) companionui.DraftStartPrepared {
	pv := h.a.chatCtrl().State.EnsurePaneView(opts.BlockID)
	if pv.Creating.CreatingSession {
		return companionui.DraftStartPrepared{}
	}
	cleanMedia, cleanAtts := chat.AgentNormalizeMediaAndAttachments(opts.Media, opts.Attachments)
	cleanSkills := agentchat.CleanSkills(opts.Skills)
	cleanMentions := agentchat.PruneMentions(opts.Prompt, opts.Mentions)
	optItem := h.a.chatCtrl().NewOptimisticAgentUserItem(opts.Prompt, strings.TrimSpace(opts.Prompt), cleanAtts, cleanMedia, cleanSkills, cleanMentions)
	pv.Creating.CreatingSession = true
	pv.Creating.CreatingProjectID = opts.ProjectID
	pv.Creating.CreatingModel = opts.Model
	pv.Creating.CreatingEffort = opts.Effort
	pv.Creating.CreatingSandbox = opts.SandboxMode
	pv.Creating.CreatingSessionView = &chat.SessionView{
		SessionCore: agentchat.SessionCore{
			Status:    "running",
			Items:     []*chat.AgentRenderItem{optItem},
			Hydration: chat.AgentSessionHydrateState{Hydrated: true},
		},
	}
	pv.Creating.CreatingSessionView.IndexRenderItem(optItem)
	pv.Creating.PinnedBottom = true
	pv.ScrollAnchor.HoldScrollFrames = 0
	pv.Scroll.Y = math.MaxFloat32
	return companionui.DraftStartPrepared{
		Started: true, Attachments: cleanAtts, Media: cleanMedia, Skills: cleanSkills, Mentions: cleanMentions, OptItemHandle: optItem,
	}
}
func (h *companionHost) RestoreDraftSideChatFailed(opts companionui.RestoreDraftOpts) {
	pv := h.a.chatCtrl().State.EnsurePaneView(opts.BlockID)
	pv.Creating.CreatingSession = false
	pv.Creating.CreatingSessionView = nil
	cleanMedia, cleanAtts := chat.AgentNormalizeMediaAndAttachments(opts.Media, opts.Attachments)
	chat.RestoreAgentFailedDraft(pv, opts.SentPrompt, cleanAtts, cleanMedia, agentchat.CleanSkills(opts.Skills), agentchat.PruneMentions(opts.SentPrompt, opts.Mentions))
}
func (h *companionHost) BindCreatedDraftSideChat(blockID, sessionID, sessionTitle string) bool {
	pv := h.a.chatCtrl().State.EnsurePaneView(blockID)
	pv.Creating.CreatingSession = false
	pv.Creating.CreatingSessionView = nil
	liveBlk := h.a.wsCtrl().FindBlockIncludingHidden(blockID)
	if liveBlk == nil {
		return false
	}
	sv := h.a.chatCtrl().State.EnsureSessionView(sessionID)
	sv.Hydration.Hydrated = true
	sv.Hydration.NeedsHydrate = false
	if liveBlk.SessionID == "" {
		liveBlk.SessionID = sessionID
		if rpID := h.a.wsCtrl().RightPanelOwningSubBlock(blockID); rpID != "" {
			if rp := h.a.wsCtrl().RightPanels[rpID]; rp != nil {
				for _, s := range rp.Surfaces {
					if s.SubBlockID == blockID && sessionTitle != "" {
						s.Title = chat.AgentSessionTitleText(sessionTitle)
						break
					}
				}
			}
		}
		h.a.chatCtrl().SyncAgentAttachments()
		h.a.chatCtrl().RecordWorkspaceNav()
	}
	return true
}
func (h *companionHost) UnbindDraftSideChatIfMatching(blockID, sessionID string) {
	if curBlk := h.a.wsCtrl().FindBlockIncludingHidden(blockID); curBlk != nil && curBlk.SessionID == sessionID {
		curBlk.SessionID = ""
	}
}
func (h *companionHost) DiagEnabled() bool { return h.a.shell().DiagEnabled() }
func (h *companionHost) RecordDiag(category, event string, fields map[string]any) {
	h.a.shell().RecordDiag(category, event, fields)
}
func (h *companionHost) TranslationInheritSessionOverride(fromSessionID, toSessionID string) {
	h.a.translation().InheritSessionOverride(fromSessionID, toSessionID)
}
func (h *companionHost) TranslationEnabledFor(sessionID, engine string) bool {
	return h.a.translation().EnabledFor(sessionID, engine)
}
func (h *companionHost) TranslationRunBeforeSend(ctx context.Context, serverID, sessionID, engine, prompt string) (string, *agentproto.TurnItemOverlay, string, error) {
	res, err := h.a.translation().RunBeforeSend(ctx, translationui.BeforeSendInput{
		ServerID: serverID, SessionID: sessionID, Engine: engine, Prompt: prompt,
	})
	return res.SentPrompt, res.UserOverlay, res.ExtraContext, err
}
func (h *companionHost) TranslationPostUIUpdate(fn func()) { h.a.translation().PostUIUpdate(fn) }
func (h *companionHost) TranslationRecordPendingUser(sessionID, blockID, sentPrompt string, userOverlay *agentproto.TurnItemOverlay, extraContext string) {
	h.a.translation().RecordPendingUser(sessionID, blockID, sentPrompt, userOverlay, extraContext)
}
func (h *companionHost) TranslationUserOriginalPromptForSent(sessionID, blockID, prompt string) string {
	return h.a.translation().UserOriginalPromptForSent(sessionID, blockID, prompt)
}
