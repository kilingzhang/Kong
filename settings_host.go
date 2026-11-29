package main

import (
	"context"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	settingsui "kong/internal/ui/settings"
	"kong/locales"
)

type settingsDeferredState struct {
	profiles      executionProfilesSettingsState
	schedTasks    scheduledTasksSettingsState
	remoteDevices map[string]*remoteDeviceSettingsState
}

func (a *app) settingsWindowOptions() mygo.WindowOptions {
	return mygo.WindowOptions{
		Title: a.msg().SettingsTitle(), Width: 900, Height: 556, MinWidth: 760, MinHeight: 470,
		TitleBarStyle: mygo.TitleBarHiddenInset, TitleBarHeight: 52,
		TrafficLightPosition: &mygo.Point{X: 20, Y: 20}, DisableMinimize: true,
		DisableFullScreen: true, Transparent: true, StateKey: "settings", Content: ui.View(a.settingsView),
		Page: mygo.PageOptions{DevTools: mygo.DevToolsEnabled},
	}
}

func (a *app) settingsView(c *ui.Context) {
	a.settings.RenderView(c)
}

func (a *app) renderInWindowSettings(c *ui.Context, p kit.Palette) {
	a.settings.RenderInWindow(c, p)
}

type settingsHost struct {
	a *app
}

func (h *settingsHost) Prefs() *prefs.Preferences { return &h.a.prefs }
func (h *settingsHost) AppearanceMirrors() (*int, *int, *int, *int, *int) {
	return &h.a.material, &h.a.density, &h.a.paneStyle, &h.a.motion, &h.a.metalPerf.motionSeg
}
func (h *settingsHost) PreferencesChanged()            { h.a.preferencesChanged() }
func (h *settingsHost) UpdatePreferencesChanged()      { h.a.updatePreferencesChanged() }
func (h *settingsHost) FollowUpBehavior() string       { return h.a.followUpBehavior() }
func (h *settingsHost) AppVersion() string             { return h.a.appVersion() }
func (h *settingsHost) PlatformDesktop() bool          { return h.a.isDesktopPlatform() }
func (h *settingsHost) UsesTouchUI(c *ui.Context) bool { return h.a.useTouchUI(c) }
func (h *settingsHost) Viewport() kit.ViewportProfile  { return h.a.viewport }
func (h *settingsHost) EnsureViewport(c *ui.Context) kit.ViewportProfile {
	if h.a.viewport.WindowW == 0 {
		return h.a.updateViewportProfile(c)
	}
	return h.a.viewport
}
func (h *settingsHost) TouchControlSize(c *ui.Context, base float32) float32 {
	return h.a.touchControlSize(c, base)
}
func (h *settingsHost) MotionDisabled(c *ui.Context) bool     { return h.a.agentMotionDisabled(c) }
func (h *settingsHost) PillMotionDisabled(c *ui.Context) bool { return h.a.pillMotionDisabled(c) }
func (h *settingsHost) GestureNavAnim(c *ui.Context) ui.Animation {
	return h.a.gestureNavAnim(c)
}
func (h *settingsHost) ScrollGlideAnim() ui.Animation        { return h.a.agentScrollGlideAnim() }
func (h *settingsHost) TouchHapticSelection(c *ui.Context)   { h.a.touchHapticSelection(c) }
func (h *settingsHost) TouchHapticLight(c *ui.Context)       { h.a.touchHapticLight(c) }
func (h *settingsHost) EffectiveLocale(c *ui.Context) string { return h.a.effectiveLocale(c) }
func (h *settingsHost) Tx(c *ui.Context) locales.Messages    { return h.a.tx(c) }
func (h *settingsHost) PaletteFor(dark bool) kit.Palette {
	return h.a.themePalette(dark, kit.Colors(dark))
}
func (h *settingsHost) ApplyTheme(c *ui.Context) (*ui.Theme, kit.Palette, kit.UIMetrics) {
	return h.a.applyTheme(c)
}

func (h *settingsHost) RegisterShortcuts(c *ui.Context)         { h.a.registerShortcuts(c) }
func (h *settingsHost) ShortcutSettingsDidNavigate()            { h.a.shortcutSettingsDidNavigate() }
func (h *settingsHost) CancelShortcutRecording()                { h.a.cancelShortcutRecording() }
func (h *settingsHost) ShortcutConfigurationMenu(c *ui.Context) { h.a.shortcutConfigurationMenu(c) }

func (h *settingsHost) ConfigureAdaptiveDialog(c *ui.Context, backdrop, panel ui.Element, maxW float32) (bool, float32) {
	return h.a.configureAdaptiveDialog(c, backdrop, panel, maxW)
}
func (h *settingsHost) StyleAdaptiveDialogPanel(c *ui.Context, panel ui.Element, opts settingsui.AdaptiveDialogPanelOpts) {
	h.a.styleAdaptiveDialogPanel(c, panel, adaptiveDialogPanelOpts{
		sheet:         opts.Sheet,
		borderColor:   opts.BorderColor,
		desktopRadius: opts.DesktopRadius,
		topPad:        opts.TopPad,
		horizPad:      opts.HorizPad,
		bottomPad:     opts.BottomPad,
	})
}
func (h *settingsHost) BindAdaptiveSheetGesture(c *ui.Context, backdrop, panel ui.Element, opts settingsui.AdaptiveSheetGestureOpts) bool {
	return h.a.bindAdaptiveSheetGesture(c, backdrop, panel, adaptiveSheetGestureArgs{
		key:         opts.Key,
		sheet:       opts.Sheet,
		open:        opts.Open,
		onDismiss:   opts.OnDismiss,
		baseAlpha:   opts.BaseAlpha,
		borderColor: opts.BorderColor,
	})
}

func (h *settingsHost) InvalidateAllWindows()             { h.a.invalidateAllWindows() }
func (h *settingsHost) RefreshMain()                      { h.a.refreshMain() }
func (h *settingsHost) MarkVisibleActiveSessionRead()     { h.a.markVisibleActiveSessionRead() }
func (h *settingsHost) BindActivePaneToSession(id string) { h.a.bindActivePaneToSession(id) }
func (h *settingsHost) BackOffset() *ui.Point             { return &h.a.compactNavB.settingsBackOffset }
func (h *settingsHost) CloseSettingsWindow() {
	if h.a.winLifecycle.settingsWin != nil && !h.a.winLifecycle.settingsWin.IsDestroyed() {
		h.a.winLifecycle.settingsWin.Close()
	}
}
func (h *settingsHost) ShowMainWindow() {
	if h.a.win != nil && !h.a.win.IsDestroyed() {
		h.a.win.Show()
		h.a.win.Focus()
	}
}

func (h *settingsHost) RenderSettingsOverlaysExtra(c *ui.Context, p kit.Palette, inWindow bool) {
	a := h.a
	a.serverConfirmation(c, p)
	a.serverUpdateOverlay(c, p)
	a.serverPairingDialog(c, p)
	a.serverP2PDiagnosticsDialog(c, p)
	a.pinPairingDialog(c, p)
	a.cloudImportDialog(c, p)
	if a.targetSupportsSSHOutbound(a.effectiveSettingsTarget()) {
		a.remoteSSHImportDialog(c, p)
	}
	if a.targetSupportsTailscale(a.effectiveSettingsTarget()) {
		a.tailnetSignInDialog(c, p)
	}
	a.codexBinaryConfirmation(c, p)
	a.antigravityBinaryConfirmation(c, p)
	a.externalCLIUninstallConfirmation(c, p)
	a.renderThemeEditorDialog(c)
	if !inWindow {
		t := c.Theme()
		a.renderOrphanWorktreeDeleteModal(c, t, p, a.agentChatTones(t, p), a.agentSurfaces(t, p), a.tx(c))
	}
	a.scheduledTasksOverlays(c, p)
}

func (h *settingsHost) RenderStandaloneChromeOverlays(c *ui.Context, t *ui.Theme, p kit.Palette) {
	a := h.a
	a.renderGlobalRemoteModals(c, p, true)
	a.renderFeedbackOverlay(c, p, true)
	a.agentImagePreviewOverlayForWindow(c, t, p, true)
	a.agentImageEditorOverlayForWindow(c, t, p, true)
	a.renderWindowPillToasts(c, p)
}

func (h *settingsHost) SettingsErrorText(tx locales.Messages) string {
	return h.a.settingsErrorText(tx)
}
func (h *settingsHost) ClearSettingsError()             { h.a.clearSettingsError() }
func (h *settingsHost) EffectiveSettingsTarget() string { return h.a.effectiveSettingsTarget() }
func (h *settingsHost) SettingsPreviewServerID() string { return h.a.settingsPreviewServerID() }
func (h *settingsHost) RefreshActiveSettingsTargetData(force bool) {
	h.a.refreshActiveSettingsTargetData(force)
}
func (h *settingsHost) RenderSettingsTargetHeaderPill(c *ui.Context, p kit.Palette, tx locales.Messages) {
	h.a.renderSettingsTargetHeaderPill(c, p, tx)
}
func (h *settingsHost) RenderSettingsTargetBanner(c *ui.Context, p kit.Palette, card ui.Color, tx locales.Messages) {
	h.a.renderSettingsTargetBanner(c, p, card, tx)
}
func (h *settingsHost) HasRemoteHosts() bool          { return h.a.hasRemoteHosts() }
func (h *settingsHost) HasIngressGatewayTarget() bool { return h.a.hasIngressGatewayTarget() }
func (h *settingsHost) LocalServerConnStatus() (bool, bool) {
	return h.a.server.connected, h.a.server.connecting
}
func (h *settingsHost) RemoteConnStatus(serverID string) (bool, bool, bool) {
	conn, ok := h.a.remoteConnSnapshot(serverID)
	return ok, conn.connected, conn.connecting
}
func (h *settingsHost) AutoCheckCLIRuntimesForServerAsync(serverID string) {
	h.a.autoCheckCLIRuntimesForServerAsync(serverID)
}
func (h *settingsHost) CategoryScrollState(catID string) *ui.ScrollState {
	switch catID {
	case "devices":
		return &h.a.server.scroll
	case "agents":
		return &h.a.agent.binCodex.binarySettingsScroll
	case "advanced", "creation":
		return &h.a.creation.settingsScroll
	default:
		return nil
	}
}
func (h *settingsHost) TargetSupportsResourceProtection(serverID string) bool {
	return h.a.targetSupportsResourceProtection(serverID)
}
func (h *settingsHost) TargetSupportsCreationMode(serverID string) bool {
	return h.a.targetSupportsCreationMode(serverID)
}
func (h *settingsHost) NumDeviceTargets(tx locales.Messages) int {
	return len(h.a.settingsDeviceTargets(tx))
}

func (h *settingsHost) RenderScheduledTasksCategory(c *ui.Context, p kit.Palette, card ui.Color) {
	h.a.scheduledTasksSettings(c, p, card)
}
func (h *settingsHost) RenderDevicesCategory(c *ui.Context, p kit.Palette, card ui.Color) {
	h.a.devicesSettings(c, p, card)
}
func (h *settingsHost) RenderCreationSettings(c *ui.Context, p kit.Palette, card ui.Color) {
	h.a.creationSettings(c, p, card)
}
func (h *settingsHost) RenderCreationWorkshopSubpage(c *ui.Context, p kit.Palette, card ui.Color) {
	h.a.creationWorkshopSubpage(c, p, card)
}
func (h *settingsHost) RenderSystemDebugAdvancedSection(c *ui.Context, p kit.Palette, card ui.Color) {
	h.a.systemDebugAdvancedSection(c, p, card)
}
func (h *settingsHost) RenderPendingCrashBanner(c *ui.Context, p kit.Palette) {
	h.a.renderPendingCrashBanner(c, p)
}
func (h *settingsHost) RenderLogsSummaryRows(c *ui.Context, p kit.Palette) {
	h.a.logsSummaryRows(c, p)
}
func (h *settingsHost) RenderUpdatesSubpage(c *ui.Context, p kit.Palette, card ui.Color) {
	h.a.updatesSubpageSettings(c, p, card)
}
func (h *settingsHost) RenderUpdatesSettingsCard(c *ui.Context, p kit.Palette, card ui.Color, first bool) {
	h.a.renderUpdatesSettingsCard(c, p, card, first)
}
func (h *settingsHost) UpdateStatusDetail(tx locales.Messages) string {
	return h.a.updateStatusDetail(tx)
}
func (h *settingsHost) UpdatePhase() (bool, bool) {
	ph := h.a.subsystems.updater.phase
	active := ph == updatePhaseAvailable || ph == updatePhaseDownloading || ph == updatePhaseReady
	return active, ph == updatePhaseChecking
}
func (h *settingsHost) CheckForUpdatesInteractive() {
	h.a.checkForUpdatesInteractive(h.a.winLifecycle.settingsWin)
}
func (h *settingsHost) UpdateAutomationOptions(tx locales.Messages) []kit.SelectOption {
	return updateAutomationOptions(tx)
}
func (h *settingsHost) RenderShortcutSettings(c *ui.Context, p kit.Palette, card ui.Color) {
	h.a.shortcutSettings(c, p, card)
}
func (h *settingsHost) RenderThemesSingleStripSection(c *ui.Context, p kit.Palette, card ui.Color) {
	h.a.themesSingleStripSection(c, p, card)
}
func (h *settingsHost) RenderCustomThemesAdvancedCard(c *ui.Context, p kit.Palette, card ui.Color) {
	h.a.renderCustomThemesAdvancedCard(c, p, card)
}
func (h *settingsHost) RenderCLIRuntimesMainSection(c *ui.Context, p kit.Palette, card ui.Color) {
	h.a.cliRuntimesMainSection(c, p, card)
}
func (h *settingsHost) RenderCLIRuntimeSingleSubpage(c *ui.Context, p kit.Palette, card ui.Color, engine string) {
	h.a.cliRuntimeSingleSubpage(c, p, card, engine)
}
func (h *settingsHost) RenderCLIRuntimesUpdatePolicyRow(c *ui.Context, p kit.Palette) {
	h.a.cliRuntimesUpdatePolicyRow(c, p)
}
func (h *settingsHost) RenderClaudeAccountMainSection(c *ui.Context, p kit.Palette, card ui.Color) {
	h.a.claudeAccountMainSection(c, p, card)
}
func (h *settingsHost) RenderClaudeAccountAdvancedSection(c *ui.Context, p kit.Palette, card ui.Color) {
	h.a.claudeAccountAdvancedSection(c, p, card)
}
func (h *settingsHost) RenderAntigravityAccountSettingsSection(c *ui.Context, p kit.Palette, card ui.Color) {
	h.a.antigravityAccountSettingsSection(c, p, card)
}
func (h *settingsHost) RenderExecutionProfilesSettingsSection(c *ui.Context, p kit.Palette, card ui.Color, first bool) {
	h.a.executionProfilesSettingsSection(c, p, card, first)
}
func (h *settingsHost) RefreshRemoteDeviceIntegrationsAsync(serverID string, force bool) {
	h.a.refreshRemoteDeviceIntegrationsAsync(serverID, force)
}
func (h *settingsHost) RenderArtideckPluginSubpage(c *ui.Context, p kit.Palette, card ui.Color) {
	h.a.artideckPluginSubpage(c, p, card)
}
func (h *settingsHost) RenderTranslationSettingsMainCard(c *ui.Context, p kit.Palette, card ui.Color) {
	h.a.renderTranslationSettingsMainCard(c, p, card)
}
func (h *settingsHost) RenderTranslationSettingsAdvancedCard(c *ui.Context, p kit.Palette, card ui.Color) {
	h.a.renderTranslationSettingsAdvancedCard(c, p, card)
}
func (h *settingsHost) EnsureTranslationSettingsDrafts(target string, prefsDoc *prefs.Preferences) {
	h.a.ensureTranslationSettingsDrafts(target, prefsDoc)
}
func (h *settingsHost) RenderExtensionBundlesSummaryRows(c *ui.Context, p kit.Palette) {
	h.a.extensionBundlesSummaryRows(c, p)
}
func (h *settingsHost) RenderMobileDevicesMainSection(c *ui.Context, p kit.Palette, card ui.Color, first bool) {
	h.a.mobileDevicesMainSection(c, p, card, first)
}
func (h *settingsHost) RenderMobileDeviceSourcesSection(c *ui.Context, p kit.Palette, card ui.Color, first bool) {
	h.a.mobileDeviceSourcesSection(c, p, card, first)
}
func (h *settingsHost) RenderMobileDevicesSummaryRow(c *ui.Context, p kit.Palette) {
	h.a.mobileDevicesSummaryRow(c, p)
}
func (h *settingsHost) RenderTranslationSummaryRow(c *ui.Context, p kit.Palette) {
	h.a.renderTranslationSummaryRow(c, p)
}
func (h *settingsHost) RenderKongCLISettingsRow(c *ui.Context, p kit.Palette) bool {
	return h.a.kongCLISettingsRow(c, p)
}
func (h *settingsHost) RenderTerminalMainSection(c *ui.Context, p kit.Palette, card ui.Color, first bool) {
	h.a.terminalMainSection(c, p, card, first)
}
func (h *settingsHost) RenderTerminalAdvancedSection(c *ui.Context, p kit.Palette, card ui.Color, first bool) {
	h.a.terminalAdvancedSection(c, p, card, first)
}
func (h *settingsHost) TerminalSummaryText(tx locales.Messages) string {
	return h.a.terminalSummaryText(tx)
}

func (h *settingsHost) SetLanguage(lang string)         { h.a.setLanguage(lang) }
func (h *settingsHost) UpdateAppIcon()                  { h.a.updateAppIcon() }
func (h *settingsHost) ContentFontSizeFloat() float32   { return float32(h.a.contentFontSizeFloat()) }
func (h *settingsHost) ResolvedUIZoom() float32         { return h.a.resolvedUIZoom() }
func (h *settingsHost) ContentMaxWidthSetting() float64 { return h.a.contentMaxWidthSetting() }
func (h *settingsHost) ContentMaxWidthBounds() (float64, float64, float64) {
	return minContentMaxWidth, maxContentMaxWidth, stepContentMaxWidth
}
func (h *settingsHost) ContentWidthDisplay(tx locales.Messages) string {
	return h.a.contentWidthDisplay(tx)
}
func (h *settingsHost) HasCustomTypography() bool { return h.a.hasCustomTypography() }
func (h *settingsHost) ResetTypography()          { h.a.resetTypography() }
func (h *settingsHost) ResetAllSettingsForTarget(target string, now time.Time) {
	h.a.resetAllSettingsForTarget(target, now)
}
func (h *settingsHost) CodexBinaryStateForTarget(target string) agentproto.ProviderBinaryState {
	if target == localServerID {
		return h.a.currentCodexBinaryState()
	}
	if r := h.a.remoteDeviceSettings(target); r != nil && r.codexAgyBins.codexBinaryLoaded {
		return r.codexAgyBins.codexBinary
	}
	return agentproto.ProviderBinaryState{}
}
func (h *settingsHost) SyncAgentExperimentalSettings()  { h.a.syncAgentExperimentalSettings() }
func (h *settingsHost) SyncAgentArchivePolicySettings() { h.a.syncAgentArchivePolicySettings() }

func (h *settingsHost) NotificationPermission() (string, string, error) {
	return h.a.subsystems.notices.permission, h.a.subsystems.notices.problem, h.a.subsystems.notices.permissionErr
}
func (h *settingsHost) RunNotificationPermissionAction(c *ui.Context) {
	h.a.runNotificationPermissionAction(c)
}
func (h *settingsHost) NotificationPreferencesChanged() { h.a.notificationPreferencesChanged() }
func (h *settingsHost) PreviewNotificationSound(c *ui.Context, n *prefs.NotificationPreferences, name string) {
	h.a.previewNotificationSoundWith(c, n, name)
}
func (h *settingsHost) SetNotificationPositionPreview(pos int, previewTitle, label string) {
	n := &h.a.subsystems.notices
	n.mu.Lock()
	n.previewPos = pos
	n.instanceSeq++
	n.expanded = false
	n.toast = &ActivityEvent{ID: "notif-pos-preview", Title: previewTitle, Body: label, Status: "info"}
	n.shownAt = time.Time{}
	n.pendingReveal = true
	n.until = time.Now().Add(4 * time.Second)
	n.mu.Unlock()
	h.a.refreshMain()
}
func (h *settingsHost) RenderNotificationStatusGlyph(c *ui.Context, p kit.Palette, statusName string) {
	notificationStatusGlyph(c, p, statusName)
}

func (h *settingsHost) EnsureArchivedSessionsLoadedAsync(serverID string) {
	h.a.ensureArchivedSessionsLoadedAsync(serverID)
}
func (h *settingsHost) ArchivedSessionsIndex() (uint64, []agentproto.Session, int) {
	idx := &h.a.agent.index
	return idx.Revision, idx.ArchivedSessions, len(idx.Projects)
}
func (h *settingsHost) FindProject(projectID string) (agentproto.Project, bool) {
	return h.a.agentFindProject(projectID)
}
func (h *settingsHost) FindSessionAny(sessionID string) (agentproto.Session, bool) {
	return h.a.agentFindSessionAny(sessionID)
}
func (h *settingsHost) ProjectDisplayName(tx locales.Messages, proj agentproto.Project) string {
	return h.a.projectDisplayName(tx, proj)
}
func (h *settingsHost) ServerLabel(serverID string) string           { return h.a.serverLabel(serverID) }
func (h *settingsHost) SessionCopyID(sess agentproto.Session) string { return agentSessionCopyID(sess) }
func (h *settingsHost) AttachContextMenuLazy(c *ui.Context, p kit.Palette, target ui.Element, key, title string, build func() []settingsui.ContextActionItem) {
	h.a.attachAdaptiveContextMenuLazy(c, p, target, key, title, func() []phoneActionSheetItem {
		src := build()
		out := make([]phoneActionSheetItem, len(src))
		for i, item := range src {
			out[i] = phoneActionSheetItem{
				label:       item.Label,
				icon:        item.Icon,
				destructive: item.Destructive,
				separator:   item.Separator,
				run:         item.Run,
			}
		}
		return out
	})
}
func (h *settingsHost) RenderProjectMonogram(c *ui.Context, opts settingsui.ProjectMonogramOpts) {
	renderProjectMonogram(c, projectMonogramOpts{
		dark: opts.Dark, p: opts.Palette, name: opts.Name, size: opts.Size, radius: opts.Radius, fontSize: opts.FontSize,
	})
}
func (h *settingsHost) UnarchiveSessions(ids []string) { h.a.agentUnarchiveSessions(ids) }
func (h *settingsHost) OpenArchivedSession(sessionID string, afterDone func()) {
	h.a.agentUnarchiveSessionWithDone(sessionID, afterDone)
}
func (h *settingsHost) SessionNeedsOrphanWorktreeConfirm(sessionID string) bool {
	return h.a.sessionNeedsOrphanWorktreeConfirm(sessionID)
}
func (h *settingsHost) RequestDeleteSessionWithWorktreeCheck(sessionID string) {
	h.a.requestDeleteSessionWithWorktreeCheck(sessionID)
}
func (h *settingsHost) DeleteSessions(ids []string) { h.a.agentDeleteSessions(ids) }

func (h *settingsHost) HasControlBackendFor(serverID string) bool {
	return h.a.hasControlBackendFor(serverID)
}
func (h *settingsHost) ServerGenFor(serverID string) uint64 { return h.a.serverGenFor(serverID) }
func (h *settingsHost) ProjectsOnServer(serverID string) []agentproto.Project {
	return h.a.projectsOnServer(serverID)
}
func (h *settingsHost) SelectedProjectID() string { return h.a.agent.sidebarSearch.selectedProjectID }
func (h *settingsHost) ProviderListExternalThreads(agent, projectID string, onLoaded func([]agentproto.ExternalThreadCandidate, error)) {
	h.a.providerListExternalThreads(agent, projectID, onLoaded)
}
func (h *settingsHost) IsSyncExternalThreadsActive(projectID string) bool {
	return h.a.agentPendingOpActive(nil, agentPendingOpKey(agentPendingSync, projectID))
}
func (h *settingsHost) ProviderSyncExternalThreads(agent, projectID string, threadIDs []string, onDone func(int, error)) {
	h.a.providerSyncExternalThreads(agent, projectID, threadIDs, onDone)
}

func (h *settingsHost) GatewayKey() any         { return h.a.gateway() }
func (h *settingsHost) RunServerMain(fn func()) { h.a.runServerMain(fn) }
func (h *settingsHost) CallResourceProtection(ctx context.Context, host, method string, params, result any) error {
	_, err := h.a.callServerNode(ctx, host, method, params, result)
	return err
}
func (h *settingsHost) AllSessionsIndex() ([]agentproto.Session, []agentproto.Session) {
	return h.a.agent.index.Sessions, h.a.agent.index.ArchivedSessions
}

func (h *settingsHost) MonoFontFamily() string                  { return h.a.monoFontFamily() }
func (h *settingsHost) AgentUserProjects() []agentproto.Project { return h.a.agentUserProjects() }
func (h *settingsHost) ResolvedWorktreeSettingsForProject(projectID string) agentproto.ResolvedWorktreeSettings {
	return h.a.resolvedWorktreeSettingsForProject(projectID)
}
func (h *settingsHost) CurrentWorktreeSettingsForServer(serverID string) agentproto.WorktreeSettings {
	return h.a.currentWorktreeSettingsForServer(serverID)
}
func (h *settingsHost) SaveWorktreeSettingsChangeForServer(serverID string, next agentproto.WorktreeSettings) {
	h.a.saveWorktreeSettingsChangeForServer(serverID, next)
}
func (h *settingsHost) FetchWorktreeSettingsForServer(serverID string) {
	h.a.agentFetchWorktreeSettingsForServer(serverID, nil)
}
func (h *settingsHost) HasWorktreeSettingsSaveHook() bool {
	hooks := h.a.agent.wtPrefsA.worktreeActionHooks
	return hooks != nil && hooks.onSettingsSaved != nil
}
func (h *settingsHost) RunWorktreeCleanupNow(serverID, projectID string, onReport func(agentproto.WorktreeCleanupReport)) {
	a := h.a
	target := strings.TrimSpace(serverID)
	if target == "" {
		target = localServerID
	}
	_, rawPID := splitServerEntityID(strings.TrimSpace(projectID))
	if a.agent.wtPrefsA.worktreeActionHooks != nil && a.agent.wtPrefsA.worktreeActionHooks.onRunCleanupNow != nil {
		rep := a.agent.wtPrefsA.worktreeActionHooks.onRunCleanupNow(rawPID)
		if onReport != nil {
			onReport(rep)
		}
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var rep agentproto.WorktreeCleanupReport
		_, _, err := a.callAgentRPCWithGeneration(ctx, target, "worktree.cleanup.run", map[string]any{
			"project_id": rawPID,
		}, &rep)
		mygo.RunOnMain(func() {
			if err != nil {
				a.settings.Worktrees.CleanupBusy = false
				a.queueErrorToast(err)
			} else if onReport != nil {
				onReport(rep)
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) resetAllSettingsForTarget(target string, now time.Time) {
	target = normalizeServerID(target)
	customThemes := a.prefs.Themes.Custom
	onboarded := a.prefs.Interface.OnboardingCompleted
	skippedVersion := a.prefs.Updates.SkippedVersion
	lastCheckedAt := a.prefs.Updates.LastCheckedAt
	lastProjectID := a.prefs.Composer.LastProjectID
	projectSelections := a.prefs.Composer.Projects
	lastReportedCrashKey := a.prefs.Developer.LastReportedCrashKey
	integrationsChanged := a.prefs.Integrations != prefs.DefaultIntegrationPreferences()

	a.prefs = prefs.Default()
	a.prefs.Network.RelaySource = prefs.RelaySourceOff
	a.prefs.Network.RelayURL = ""
	a.prefs.Themes.Custom = customThemes
	a.prefs.Interface.OnboardingCompleted = onboarded
	a.prefs.Updates.SkippedVersion = skippedVersion
	a.prefs.Updates.LastCheckedAt = lastCheckedAt
	a.prefs.Composer.LastProjectID = lastProjectID
	a.prefs.Composer.Projects = projectSelections
	a.prefs.Developer.LastReportedCrashKey = lastReportedCrashKey

	a.material = a.prefs.Interface.Material
	a.density = a.prefs.Interface.Density
	a.paneStyle = 1 - a.density
	a.motion = a.prefs.Interface.Motion
	a.sidebarWidth = a.prefs.Interface.SidebarWidth

	a.setLanguage(a.prefs.Interface.Language)
	a.cancelShortcutRecording()
	a.updateAppIcon()
	a.syncShortcutMenu()
	if target != localServerID {
		a.resetRemoteRuntimePolicies(target)
		a.settings.ResetConfirm.DoneTarget = target
		a.settings.ResetConfirm.DoneUntil = now.Add(2400 * time.Millisecond)
		a.invalidateAllWindows()
		return
	}
	if nc, hasNC := a.nodeConfigFor(localServerID); hasNC && len(nc.Integrations.FavoriteModels) > 0 {
		nc.Integrations.FavoriteModels = nil
		a.storeNodeConfig(localServerID, nc)
		if a.persistSettings && a.gateway() != nil {
			a.pushNodeConfigToGatewayAsync(localServerID, nc, nil, false, nil)
		}
	}
	if integrationsChanged && a.hasControlBackendFor(localServerID) {
		a.configureCodexBinaryConfig(agentproto.ProviderBinaryConfig{
			Mode:               agentproto.BinaryModeAuto,
			Channel:            agentproto.BinaryChannelStable,
			UpdatePolicy:       agentproto.BinaryUpdatePolicyCheck,
			CheckIntervalHours: agentproto.DefaultBinaryCheckIntervalHours,
		})
		a.configureAntigravityBinaryConfig(agentproto.ProviderBinaryConfig{
			Mode:               agentproto.BinaryModeAuto,
			Channel:            agentproto.BinaryChannelStable,
			UpdatePolicy:       agentproto.BinaryUpdatePolicyCheck,
			CheckIntervalHours: agentproto.DefaultBinaryCheckIntervalHours,
		})
		a.configureExternalCLISharedPolicy(agentproto.BinaryUpdatePolicyCheck, agentproto.DefaultBinaryCheckIntervalHours)
	}
	a.syncAgentExperimentalSettings()
	a.syncAgentArchivePolicySettings()
	a.syncRelaySelectionIfNeeded()
	a.settings.ResetConfirm.DoneTarget = localServerID
	a.settings.ResetConfirm.DoneUntil = now.Add(2400 * time.Millisecond)
	a.invalidateAllWindows()
}

func (a *app) currentWorktreeSettingsForServer(serverID string) agentproto.WorktreeSettings {
	target := strings.TrimSpace(serverID)
	if target == "" {
		target = localServerID
	}
	if a.agent.wtPrefsA.worktreeSettingsByServer != nil {
		if s := a.agent.wtPrefsA.worktreeSettingsByServer[target]; s != nil {
			return *s
		}
	}
	if target == localServerID && a.agent.wtPrefsA.worktreeSettings != nil {
		return *a.agent.wtPrefsA.worktreeSettings
	}
	return agentproto.DefaultWorktreeSettings()
}

func (a *app) saveWorktreeSettingsChangeForServer(serverID string, next agentproto.WorktreeSettings) {
	target := strings.TrimSpace(serverID)
	if target == "" {
		target = localServerID
	}
	cp := next
	if a.agent.wtPrefsA.worktreeSettingsByServer == nil {
		a.agent.wtPrefsA.worktreeSettingsByServer = make(map[string]*agentproto.WorktreeSettings)
	}
	a.agent.wtPrefsA.worktreeSettingsByServer[target] = &cp
	if target == localServerID {
		localCopy := cp
		a.agent.wtPrefsA.worktreeSettings = &localCopy
	}
	if a.agent.wtPrefsA.worktreeActionHooks != nil && a.agent.wtPrefsA.worktreeActionHooks.onSettingsSaved != nil {
		a.agent.wtPrefsA.worktreeActionHooks.onSettingsSaved(cp)
		return
	}
	a.agentUpdateWorktreeSettingsForServer(target, cp, nil)
}
