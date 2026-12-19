package main

import (
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
	chat "kong/internal/ui/chat"
	creationui "kong/internal/ui/creation"
	devicesui "kong/internal/ui/devices"
	"kong/internal/ui/kit"
	orchestratorui "kong/internal/ui/orchestrator"
	settingsui "kong/internal/ui/settings"
	shellui "kong/internal/ui/shell"
	"kong/internal/ui/threaddetails"
	"kong/locales"
)

// SettingsHost methods
func (h *chatHost) ClaudePromptCacheTTL(st agentproto.ClaudeStatus) time.Duration {
	return settingsui.ClaudePromptCacheTTL(st)
}
func (h *chatHost) FormatClaudeCompactTokenCount(n int64) string {
	return settingsui.FormatClaudeCompactTokenCount(n)
}
func (h *chatHost) ClearRemoteAntigravityCallbackURL(serverID string) {
	if r := h.a.settingsCtrl().RemoteDeviceSettings(serverID); r != nil {
		r.AgyForm.CallbackURL = ""
	}
}
func (h *chatHost) SetRemoteExecutionProfiles(serverID string, profiles []agentproto.ExecutionProfile) {
	if r := h.a.settingsCtrl().RemoteDeviceSettings(serverID); r != nil {
		r.Profiles = profiles
		r.ProfilesLoaded = true
	}
}
func (h *chatHost) InvalidateArchiveCache() { h.a.settings.ArchiveCache.Valid = false }
func (h *chatHost) ExecutionProfilesList() []agentproto.ExecutionProfile {
	return h.a.settings.ExecutionProfilesList()
}
func (h *chatHost) UsageLimitSnapshot(serverID string) (kongproto.LimitsSnapshot, bool) {
	snap, ok := h.a.usage.Limits[normalizeServerID(serverID)]
	return snap, ok
}
func (h *chatHost) EnsureUsageLimitsForServer(serverID string) {
	h.a.usage.EnsureLimitsForServer(serverID)
}
func (h *chatHost) OpenSettingsCategory(catID string) { h.a.settingsCtrl().OpenSettingsCategory(catID) }
func (h *chatHost) OpenBotReview(ruleID string)       { h.a.settingsCtrl().OpenBotReview(ruleID) }
func (h *chatHost) OpenDeviceSettingsForHost(serverID, categoryID string) {
	h.a.settingsCtrl().OpenDeviceSettingsForHost(serverID, categoryID)
}
func (h *chatHost) ProviderCapabilitiesForServer(serverID, engine string) agentproto.ProviderCapabilities {
	return h.a.settingsCtrl().ProviderCapabilitiesForServer(serverID, engine)
}
func (h *chatHost) EngineDisplayLabel(tx locales.Messages, engine string) string {
	return h.a.settingsCtrl().EngineDisplayLabel(tx, engine)
}
func (h *chatHost) EngineInstalledStatusForServer(serverID, engine string) (bool, bool) {
	return h.a.settingsCtrl().EngineInstalledStatusForServer(serverID, engine)
}
func (h *chatHost) FakeAgentSandboxEnabledForServer(serverID string) bool {
	return h.a.settingsCtrl().FakeAgentSandboxEnabledForServer(serverID)
}
func (h *chatHost) SupportedRuntimeModesForServer(serverID, engine string) []string {
	return h.a.settingsCtrl().SupportedRuntimeModesForServer(serverID, engine)
}
func (h *chatHost) SupportsManualCompactionForServer(serverID, engine string) bool {
	return h.a.settingsCtrl().SupportsManualCompactionForServer(serverID, engine)
}
func (h *chatHost) SupportsNativeReviewForServer(serverID, engine string) bool {
	return h.a.settingsCtrl().SupportsNativeReviewForServer(serverID, engine)
}
func (h *chatHost) SupportsHooksForServer(serverID, engine string) bool {
	return h.a.settingsCtrl().SupportsHooksForServer(serverID, engine)
}
func (h *chatHost) ModelsForEngine(serverID, engine string) []agentproto.ModelOption {
	return h.a.settingsCtrl().ModelsForEngine(serverID, engine)
}
func (h *chatHost) ModelCatalogLoadingForEngine(serverID, engine string) bool {
	return h.a.settingsCtrl().ModelCatalogLoadingForEngine(serverID, engine)
}
func (h *chatHost) ModelCatalogLoadedForEngine(serverID, engine string) bool {
	return h.a.settingsCtrl().ModelCatalogLoadedForEngine(serverID, engine)
}
func (h *chatHost) ModelOptionForEngine(serverID, engine, modelID string) (agentproto.ModelOption, bool) {
	return h.a.settingsCtrl().ModelOptionForEngine(serverID, engine, modelID)
}
func (h *chatHost) ModelDisplayLabelForEngine(tx locales.Messages, serverID, engine, modelID string) string {
	return h.a.settingsCtrl().ModelDisplayLabelForEngine(tx, serverID, engine, modelID)
}
func (h *chatHost) ModelSelectOptionsForEngine(tx locales.Messages, serverID, engine string) []kit.SelectOption {
	return h.a.settingsCtrl().ModelSelectOptionsForEngine(tx, serverID, engine)
}
func (h *chatHost) ModelModalitiesForEngine(serverID, engine, modelID string) []string {
	return h.a.settingsCtrl().ModelModalitiesForEngine(serverID, engine, modelID)
}
func (h *chatHost) ModelSupportsFastForEngine(serverID, engine, modelID string) bool {
	return h.a.settingsCtrl().ModelSupportsFastForEngine(serverID, engine, modelID)
}
func (h *chatHost) DefaultEffortForEngineModel(serverID, engine, modelID string) string {
	return h.a.settingsCtrl().DefaultEffortForEngineModel(serverID, engine, modelID)
}
func (h *chatHost) EffortSelectOptionsForEngine(tx locales.Messages, serverID, engine, modelID string) []kit.SelectOption {
	return h.a.settingsCtrl().EffortSelectOptionsForEngine(tx, serverID, engine, modelID)
}
func (h *chatHost) ClaudeStatusForServer(serverID string) (agentproto.ClaudeStatus, bool) {
	return h.a.settingsCtrl().ClaudeStatusForServer(serverID)
}
func (h *chatHost) ApplyClaudeStatus(serverID string, st agentproto.ClaudeStatus) {
	h.a.settingsCtrl().ApplyClaudeStatus(serverID, st)
}
func (h *chatHost) ClaudeSlashCommandsForServer(serverID string) []string {
	return h.a.settingsCtrl().ClaudeSlashCommandsForServer(serverID)
}
func (h *chatHost) ClaudeSendBlockReason(tx locales.Messages, serverID, engine, modelID string) string {
	return h.a.settingsCtrl().ClaudeSendBlockReason(tx, serverID, engine, modelID)
}
func (h *chatHost) RefreshClaudeStatusAsync() { h.a.settingsCtrl().RefreshClaudeStatusAsync() }
func (h *chatHost) RefreshClaudeStatusForServerAsync(serverID string, force bool) {
	h.a.settingsCtrl().RefreshClaudeStatusForServerAsync(serverID, force)
}
func (h *chatHost) RunClaudeRPCForServer(serverID, method string, payload any, timeout time.Duration) {
	h.a.settingsCtrl().RunClaudeRPCForServer(serverID, method, payload, timeout)
}
func (h *chatHost) RunCodexAuthRPCForServer(serverID, method string, payload any, timeout time.Duration) {
	h.a.settingsCtrl().RunCodexAuthRPCForServer(serverID, method, payload, timeout)
}
func (h *chatHost) AntigravitySlashCommandsForServer(serverID string) []string {
	return h.a.settingsCtrl().AntigravitySlashCommandsForServer(serverID)
}
func (h *chatHost) AntigravitySendBlockReason(tx locales.Messages, serverID, engine, modelID string) string {
	return h.a.settingsCtrl().AntigravitySendBlockReason(tx, serverID, engine, modelID)
}
func (h *chatHost) RunAntigravityAuthRPCForServer(serverID, method string, payload any, timeout time.Duration) {
	h.a.settingsCtrl().RunAntigravityAuthRPCForServer(serverID, method, payload, timeout)
}
func (h *chatHost) ApplyAntigravityBinaryState(st agentproto.ProviderBinaryState) {
	h.a.settingsCtrl().ApplyAntigravityBinaryState(st)
}
func (h *chatHost) CurrentAntigravityBinaryState() agentproto.ProviderBinaryState {
	return h.a.settingsCtrl().CurrentAntigravityBinaryState()
}
func (h *chatHost) ApplyCodexBinaryState(st agentproto.ProviderBinaryState) {
	h.a.settingsCtrl().ApplyCodexBinaryState(st)
}
func (h *chatHost) CurrentCodexBinaryState() agentproto.ProviderBinaryState {
	return h.a.settingsCtrl().CurrentCodexBinaryState()
}
func (h *chatHost) InstallCodexBinaryAsync(reinstall bool) {
	h.a.settingsCtrl().InstallCodexBinaryAsync(reinstall)
}
func (h *chatHost) CancelCodexBinaryInstallAsync() {
	h.a.settingsCtrl().CancelCodexBinaryInstallAsync()
}
func (h *chatHost) RunOnCodexBinaryMain(fn func()) { h.a.settingsCtrl().RunOnCodexBinaryMain(fn) }
func (h *chatHost) RefreshIntegrationsRuntimesAsync() {
	h.a.settingsCtrl().RefreshIntegrationsRuntimesAsync()
}

// ThreadDetails bridge
func (h *chatHost) SetTDChatPaneBounds(blockID string, r ui.Rect) {
	h.a.paneTD(blockID, true).tdLayout.ChatPaneBounds = r
}
func (h *chatHost) TDChatPaneWidth(blockID string) float32 {
	return h.a.paneTD(blockID, true).tdLayout.ChatPaneBounds.W
}
func (h *chatHost) TDBlockingOrMenuOpen(blockID string) bool {
	td := h.a.paneTD(blockID, false)
	return td != nil && (td.wsGitA.WorkspacePopoverOpen || td.tdLayout.CommitDialogOpen || td.tdMenusB.ScriptModalOpen)
}
func (h *chatHost) TDPopoverOpen(blockID string) bool {
	td := h.a.paneTD(blockID, false)
	return td != nil && td.wsGitA.WorkspacePopoverOpen
}
func (h *chatHost) ResetTDTransientState(blockID string) { h.a.resetTDTransientState(blockID) }
func (h *chatHost) ResolveTDChatLane(c *ui.Context, blk *kit.UIBlock, paneW, sidePad, colMaxW float32) kit.ChatCanvasLane {
	var id string
	if blk != nil {
		id = blk.ID
	}
	return h.a.threadDetails().ResolveChatLane(c, tdBlockRef(blk), h.a.paneTD(id, true).tdState(), paneW, sidePad, colMaxW)
}
func (h *chatHost) RenderTDResidentOverlay(c *ui.Context, opts chat.TDResidentOverlayOpts) {
	h.a.threadDetails().RenderResidentOverlay(c, threaddetails.ResidentOverlayArgs{
		Theme: opts.Theme, Palette: opts.Palette, Tx: opts.Tx, Block: tdBlockRef(opts.Block), PaneW: opts.PaneW,
	})
}

// Orchestrator & Swarm bridge
func (h *chatHost) RenderOrchestratorTopStrip(c *ui.Context, opts chat.OrchestratorTopStripOpts) {
	h.a.orchestrator().RenderTopStrip(c, orchestratorui.TopStripArgs{
		Palette: opts.Palette, Tones: opts.Tones, Tx: opts.Tx, BlockID: opts.BlockID, SessionID: opts.SessionID,
		ViewStatus: opts.ViewStatus, SessStatus: opts.SessStatus, HasItemsOrEvents: opts.HasItemsOrEvents,
		MessageCount: opts.MessageCount, Orc: opts.Orc,
	})
}
func (h *chatHost) ParseOrchestratorCommand(prompt string) (action, plannerSlot, executorSlot string, ok bool) {
	return orchestratorui.ParseOrchestratorCommand(prompt)
}
func (h *chatHost) HandleOrchestratorCommand(blockID, sessionID, action, plannerSlot, executorSlot, orchID string) {
	h.a.orchestrator().HandleOrchestratorCommand(blockID, sessionID, action, plannerSlot, executorSlot, orchID)
}
func (h *chatHost) ParseSwarmCommand(prompt string) (action, argText, mode string, ok bool) {
	return orchestratorui.ParseSwarmCommand(prompt)
}
func (h *chatHost) HandleSwarmCommand(blockID, sessionID, action, argText, mode string) {
	h.a.orchestrator().HandleSwarmCommand(blockID, sessionID, action, argText, mode)
}
func (h *chatHost) ResolveSchedulerEventCopy(tx locales.Messages, meta *agentproto.SchedulerEventMeta, fallbackTitle, fallbackDetail string) (title, detail string) {
	return orchestratorui.ResolveSchedulerEventCopy(tx, meta, fallbackTitle, fallbackDetail)
}
func (h *chatHost) EnsureOrchestratorSplitOpen(chatBlockID, sessionID string) string {
	return h.a.ensureOrchestratorSplitOpen(chatBlockID, sessionID)
}
func (h *chatHost) MaybeAutoOpenOrchestratorSplit(sessionID string) {
	h.a.maybeAutoOpenOrchestratorSplit(sessionID)
}
func (h *chatHost) EnsureSwarmBoardSplitOpen(chatBlockID, sessionID string) string {
	return h.a.ensureSwarmBoardSplitOpen(chatBlockID, sessionID)
}
func (h *chatHost) MaybeAutoOpenSwarmBoardSplit(sessionID, swarmID string) {
	h.a.maybeAutoOpenSwarmBoardSplit(sessionID, swarmID)
}
func (h *chatHost) FindSwarmBoardBlockInWindow(win *kit.WorkspaceWindow, sessionID string) *kit.UIBlock {
	return h.a.findSwarmBoardBlockInWindow(win, sessionID)
}
func (h *chatHost) SwarmBoardJumpToSeq(sessionID string, seq int64) {
	if sessionID == "" || seq <= 0 {
		return
	}
	st := h.a.ensureSwarmBoardUIState(sessionID)
	st.HighlightSeq = seq
	st.PendingJumpSeq = seq
	st.PinnedBottom = false
}

// Browser & Translation hooks
func (h *chatHost) OpenInternalBrowserURL(anchorBlockID, serverID, rawURL string) bool {
	return h.a.openInternalBrowserURL(anchorBlockID, serverID, rawURL)
}
func (h *chatHost) RecordComposerTranslationSendFailure(blockID, prompt string, steerNow bool, errMsg string) {
	h.a.recordComposerTranslationSendFailure(blockID, prompt, steerNow, errMsg)
}
func (h *chatHost) RecordFollowUpSendError(sv *chat.SessionView, blockID, prompt string, steerNow bool, err error) {
	h.a.recordFollowUpSendError(sv, blockID, prompt, steerNow, err)
}
func (h *chatHost) SelectionTranslationTargetNode(blk *kit.UIBlock, pv *chat.PaneView, sessionID string) string {
	return h.a.selectionTranslationTargetNode(blk, pv, sessionID)
}

// Explorer bridge
func (h *chatHost) OpenFilePreviewFromBlock(sourceBlockID, projectRoot string, target kit.FilePreviewTarget) {
	h.a.explorer().OpenFilePreviewFromBlock(sourceBlockID, projectRoot, target)
}
func (h *chatHost) SyncTurnDiffPreviewPanes(sessionID, diff string) {
	h.a.explorer().SyncTurnDiffPreviewPanes(sessionID, diff)
}
func (h *chatHost) SyncFilePreviewAfterFileChange(sessionID string, changes []agentproto.FileChangeMeta, completed bool) {
	h.a.explorer().SyncFilePreviewAfterFileChange(sessionID, changes, completed)
}
func (h *chatHost) InvalidatePreviewGitCacheForRepo(serverID, repoRoot string) {
	h.a.explorer().InvalidatePreviewGitCacheForRepo(serverID, repoRoot)
}
func (h *chatHost) RenderMermaidBlock(c *ui.Context, p kit.Palette, b *markdown.CodeBlockView) {
	h.a.explorer().RenderMermaidBlock(c, p, b)
}
func (h *chatHost) PreviewSnapshot(blockID string) (chat.PreviewSnapshotRef, bool) {
	snap, ok := h.a.explorer().PreviewSnapshot(blockID)
	if !ok {
		return chat.PreviewSnapshotRef{}, false
	}
	return chat.PreviewSnapshotRef{
		ProjectRoot: snap.ProjectRoot, TargetLine: snap.TargetLine,
		TargetEndLine: snap.TargetEndLine, TargetCol: snap.TargetCol,
	}, true
}

// Devices bridge
func (h *chatHost) RenderChatHostOfflineStrip(c *ui.Context, opts chat.ChatHostOfflineStripOpts) bool {
	return h.a.subsystems.devices.RenderChatHostOfflineStrip(c, devicesui.OfflineStripOpts{
		Palette: opts.Palette, Tx: opts.Tx, CardBorder: opts.CardBorder, TextSecondary: opts.TextSecondary,
		BlockID: opts.BlockID, ServerID: opts.ServerID, SidePad: opts.SidePad,
		InsetStart: opts.InsetStart, InsetEnd: opts.InsetEnd, ColMaxW: opts.ColMaxW,
	})
}
func (h *chatHost) OpenRemoteFolderPicker(serverID string, onPick func(chosenSID, chosenPath string)) {
	h.a.subsystems.devices.OpenRemoteFolderPicker(serverID, onPick)
}
func (h *chatHost) JoinWithLink(raw string) {
	h.a.subsystems.devices.JoinWithLink(raw)
}
func (h *chatHost) DeviceSummary(tx locales.Messages, p kit.Palette, serverID string) (kit.DeviceSummary, bool) {
	return h.a.subsystems.devices.Summary(tx, p, serverID)
}
func (h *chatHost) OpenDevicePage(serverID string) {
	h.a.subsystems.devices.OpenDevicePage(normalizeServerID(serverID))
}
func (h *chatHost) AddRemoteProjectForBlock(serverID, remotePath, bindBlockID string) {
	h.a.addRemoteProjectForBlock(serverID, remotePath, bindBlockID)
}
func (h *chatHost) OpenRemoteProjectPicker(serverID, bindBlockID string) {
	h.a.openRemoteProjectPicker(serverID, bindBlockID)
}

// Shell, Creation, RemoteDesktop bridge
func (h *chatHost) DiagEnabled() bool { return h.a.shell().DiagEnabled() }
func (h *chatHost) IsBlockingOverlayOpen() bool {
	return h.a.shell().Screensaver.Open || h.a.shell().Onboarding.Open || h.a.shell().Feedback.Open || h.a.settings.Window.InWindowOpen || h.a.usage.IsBlockingOverlayOpen()
}
func (h *chatHost) IsRemoteDesktopCoveringMainWindow() bool {
	return h.a.remoteDesktop().IsCoveringMainWindow()
}
func (h *chatHost) ShowDevicesSettings() { h.a.showDevicesSettings() }
func (h *chatHost) RecordDiag(category, event string, fields map[string]any) {
	h.a.shell().RecordDiag(category, event, fields)
}
func (h *chatHost) ClearAgentWorkingActivity(sessionID string) {
	h.a.shell().ClearActivityIfPresent(shellui.AgentWorkingActivityID(sessionID))
}
func (h *chatHost) NotifyAgentTurnStarted(sessionID, workingTitle string) bool {
	return h.a.shell().NotifyAgentTurnStarted(sessionID, workingTitle)
}
func (h *chatHost) MaybeApplyUpdateWhenIdle()           { h.a.shell().MaybeApplyUpdateWhenIdle() }
func (h *chatHost) MaybeAdvanceServerUpdate()           { h.a.shell().MaybeAdvanceServerUpdate() }
func (h *chatHost) QueueToast(kind, title, body string) { h.a.shell().QueueToast(kind, title, body) }
func (h *chatHost) ActionBlockedToast(title, reason string) {
	h.a.shell().ActionBlockedToast(title, reason)
}
func (h *chatHost) QueueErrorToast(err error) { h.a.shell().QueueErrorToast(err) }
func (h *chatHost) QueueToastID(id, kind, title, body string, timeout time.Duration) {
	h.a.shell().QueueToastID(id, kind, title, body, timeout)
}
func (h *chatHost) QueueToastSpec(t ui.Toast)         { h.a.shell().QueueToastSpec(t) }
func (h *chatHost) CloseToastID(id string)            { h.a.shell().CloseToastID(id) }
func (h *chatHost) CreationModeEnabled() bool         { return h.a.creationModeEnabled() }
func (h *chatHost) CreationVirtualProjectID() string  { return creationui.VirtualProjectID }
func (h *chatHost) OpenCreationSession(forceNew bool) { h.a.creation.OpenSession(forceNew) }
