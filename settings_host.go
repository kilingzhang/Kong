package main

import (
	"context"
	"slices"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/gateway"
	"kong/internal/client/hostsys"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	chat "kong/internal/ui/chat"
	issuesui "kong/internal/ui/issues"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	settingsui "kong/internal/ui/settings"
	shellui "kong/internal/ui/shell"
	terminalui "kong/internal/ui/terminal"
	workflowsui "kong/internal/ui/workflows"
	"kong/locales"
)

func (a *app) settingsCtrl() *settingsui.Controller {
	if a.settings == nil {
		a.settings = settingsui.New(&settingsHost{a: a})
	}
	return a.settings
}

func (a *app) settingsWindowOptions() mygo.WindowOptions {
	return mygo.WindowOptions{
		Title: a.tx().SettingsTitle(), Width: 900, Height: 556, MinWidth: 760, MinHeight: 470,
		TitleBarStyle: mygo.TitleBarHiddenInset, TitleBarHeight: 52,
		TrafficLightPosition: &mygo.Point{X: 20, Y: 20}, DisableMinimize: true,
		DisableFullScreen: true, Transparent: true, StateKey: "settings", Content: ui.View(a.settingsView),
		Page: mygo.PageOptions{DevTools: mygo.DevToolsEnabled},
	}
}

func (a *app) settingsView() {
	a.inWindowLook(nil, func(windowLook) { a.settingsCtrl().RenderView() })
}

type settingsHost struct {
	a                  *app
	modelEffortSliders map[string]*chat.AgentEffortSliderState

	// remotePerms records what the actions started from the System
	// Permissions page did on each remote device.
	remotePerms remotePermissionActions
}

func (h *settingsHost) GWMgr() *gateway.Manager { return h.a.gwMgr() }
func (h *settingsHost) KeptFilesUse() (bytes int64, known bool) {
	return h.a.gwMgr().KeptFilesUse()
}
func (h *settingsHost) ClearKeptFiles() { h.a.gwMgr().ClearKeptFiles() }
func (h *settingsHost) ProviderRuntime() settingsui.ProviderRuntime {
	a := h.a
	return settingsui.ProviderRuntime{
		GW:              &a.gw,
		Server:          &a.server,
		ProviderStat:    &a.chatCtrl().State.ProviderStat,
		Claude:          &a.chatCtrl().State.Claude,
		CodexBin:        &a.chatCtrl().State.BinCodex,
		AgyBinary:       &a.chatCtrl().State.AgyBinary,
		AgyBin:          &a.chatCtrl().State.BinExtA,
		ExtBin:          &a.chatCtrl().State.BinExtB,
		SidebarWidth:    &a.sidebarWidth,
		PersistSettings: a.persistSettings,
		RuntimeReady:    a.winLifecycle.runtimeReady,
	}
}

func (h *settingsHost) Prefs() *prefs.Preferences { return &h.a.prefs }
func (h *settingsHost) AppearanceMirrors() (*int, *int, *int, *int, *int) {
	return &h.a.material, &h.a.density, &h.a.paneStyle, &h.a.motion, &h.a.motionSeg
}
func (h *settingsHost) PreferencesChanged()           { h.a.preferencesChanged() }
func (h *settingsHost) UpdatePreferencesChanged()     { h.a.shell().UpdatePreferencesChanged() }
func (h *settingsHost) FollowUpBehavior() string      { return h.a.gwMgr().FollowUpBehavior() }
func (h *settingsHost) AppVersion() string            { return h.a.shell().AppVersion() }
func (h *settingsHost) PlatformDesktop() bool         { return h.a.wsCtrl().IsDesktopPlatform() }
func (h *settingsHost) Viewport() kit.ViewportProfile { return h.a.viewport }
func (h *settingsHost) EffectiveLocale() string       { return h.a.currentLocale() }
func (h *settingsHost) Tx() locales.Messages          { return h.a.tx() }
func (h *settingsHost) PaletteFor(dark bool) kit.Palette {
	return h.a.themePalette(dark, kit.Colors(dark))
}
func (h *settingsHost) WindowTheme() (*ui.Theme, kit.Palette, kit.UIMetrics) {
	return h.a.currentTheme()
}

func (h *settingsHost) RenderAgentMarkdown(opts settingsui.AgentMarkdownOpts) ui.Element {
	return ui.Column().Style(s.Width(s.Fill), s.MinWidth(0)).Children(func() {
		h.a.chatCtrl().RenderAgentMarkdown(chat.AgentMarkdownRenderOpts{
			Source: live.Just(opts.Source), Style: chat.AgentMarkdownChatStyle,
			Tone: opts.Tone, ToneOverride: true, MaxLines: opts.MaxLines,
			Title: true, FontSize: opts.FontSize, FontWeight: s.Weight(opts.FontWeight),
		})
	})
}

func (h *settingsHost) RegisterShortcuts()           { h.a.shortcuts().Register() }
func (h *settingsHost) ShortcutSettingsDidNavigate() { h.a.shortcutSettingsDidNavigate() }
func (h *settingsHost) CancelShortcutRecording()     { h.a.shortcuts().CancelRecording() }
func (h *settingsHost) SyncShortcutsMenu()           { h.a.shortcuts().SyncMenu() }
func (h *settingsHost) ShortcutConfigurationMenu()   { h.a.shortcuts().ConfigurationMenu() }

func (h *settingsHost) InvalidateAllWindows()         { h.a.invalidateAllWindows() }
func (h *settingsHost) InvalidateSettingsWindow()     { h.a.invalidateAllWindows() }
func (h *settingsHost) PostHubUIUpdate(fn func())     { h.a.postHubUIUpdate(fn) }
func (h *settingsHost) MarkVisibleActiveSessionRead() { h.a.chatCtrl().MarkVisibleActiveSessionRead() }
func (h *settingsHost) BindActivePaneToSession(id string) {
	h.a.chatCtrl().BindActivePaneToSession(id)
}
func (h *settingsHost) OpenSettings() { h.a.openSettings() }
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
func (h *settingsHost) Bots() *agentchat.BotsController { return h.a.bots() }
func (h *settingsHost) SendToPrimaryBot(text string) bool {
	e, ok := h.a.bots().Primary()
	if !ok || e.Offline {
		return false
	}
	h.a.openBotChat(e.ChatSessionID)
	h.a.chatCtrl().AgentQuickSendTurn(e.ChatSessionID, text, "", "")
	return true
}
func (h *settingsHost) MeetBot() { h.a.botsUI().MeetNew() }
func (h *settingsHost) BotAlerts() (shown, refused bool) {
	return h.a.showsPhoneAlerts(), h.a.phoneAlertsRefused()
}
func (h *settingsHost) FormatBotError(err error) string { return h.a.formatBotError(err) }
func (h *settingsHost) OpenBotAlertSettings()           { h.a.openPhoneAlertSettings() }
func (h *settingsHost) SetBotAlertsOff(off bool)        { h.a.setPhoneAlertsOff(off) }
func (h *settingsHost) QueueToast(kind, title, body string) {
	h.a.shell().QueueToast(kind, title, body)
}
func (h *settingsHost) OpenInternalBrowserURL(serverID, rawURL string) {
	if h.a.openInternalBrowserURL("", serverID, rawURL) && h.a.wsCtrl().IsDesktopPlatform() {
		h.ShowMainWindow()
	}
}

func (h *settingsHost) RenderSettingsOverlaysExtra(p kit.Palette, inWindow bool) {
	a := h.a
	target := a.settingsCtrl().EffectiveSettingsTarget
	devs := a.subsystems.devices
	devs.RenderConfirmation(p)
	a.shell().RenderServerUpdateOverlay(p)
	devs.RenderAddDeviceSheet(p)
	live.Show(func() bool { return a.gwMgr().TargetSupportsSSHOutbound(target()) }, func() { devs.RenderRemoteSSHImportDialog(p) })
	live.Show(func() bool { return a.gwMgr().TargetSupportsTailscale(target()) }, func() { devs.RenderTailnetSignInDialog(p) })
	if !inWindow {
		t := kit.Theme()
		a.worktreeUI().RenderOrphanDeleteModal(t, p, a.agentChatTones(t, p), a.agentSurfaces(t, p), a.tx())
	}
}

func (h *settingsHost) RenderStandaloneChromeOverlays(t *ui.Theme, p kit.Palette) {
	a := h.a
	a.renderGlobalRemoteModals(p, true)
	a.shell().RenderFeedbackOverlay(p, true)
	a.media().RenderImagePreviewOverlayForWindow(p, true)
	a.media().RenderEditorOverlayForWindow(p, true)
	a.shell().RenderToasts(p)
}

func (h *settingsHost) SettingsErrorText(tx locales.Messages) string {
	return h.a.settingsErrorText(tx)
}
func (h *settingsHost) ClearSettingsError()           { h.a.clearSettingsError() }
func (h *settingsHost) HasRemoteHosts() bool          { return h.a.gwMgr().HasRemoteHosts() }
func (h *settingsHost) HasIngressGatewayTarget() bool { return h.a.gwMgr().HasIngressGatewayTarget() }
func (h *settingsHost) LocalServerConnStatus() (bool, bool) {
	return h.a.server.Connected, h.a.server.Connecting
}
func (h *settingsHost) RemoteConnStatus(serverID string) (bool, bool, bool) {
	conn, ok := h.a.gwMgr().RemoteConnSnapshot(serverID)
	return ok, conn.Connected, conn.Connecting
}

func (h *settingsHost) CategoryScrollState(catID string) *ui.ScrollState {
	switch catID {
	case "devices":
		return &h.a.auxScrolls.serverScroll
	case "advanced", "creation":
		return &h.a.creation.SettingsScroll
	default:
		return nil
	}
}
func (h *settingsHost) TargetSupportsResourceProtection(serverID string) bool {
	return h.a.gwMgr().TargetSupportsResourceProtection(serverID)
}
func (h *settingsHost) TargetSupportsCreationMode(serverID string) bool {
	return h.a.gwMgr().TargetSupportsCreationMode(serverID)
}

func (h *settingsHost) RenderDevicesCategory(p kit.Palette, card s.Color, subpage string) {
	h.a.subsystems.devices.RenderDevicesSettings(p, card, subpage)
}
func (h *settingsHost) DevicesPageTitle(tx locales.Messages, subpage string) string {
	return h.a.subsystems.devices.DevicePageTitle(tx, subpage)
}
func (h *settingsHost) ReachableDevices(tx locales.Messages, p kit.Palette) []kit.DeviceSummary {
	return h.a.subsystems.devices.Reachable(tx, p)
}
func (h *settingsHost) DiscoverRemoteHostsAsync() {
	h.a.subsystems.devices.DiscoverRemoteHostsAsync()
}
func (h *settingsHost) EnsureRemoteHostStatus(force bool) {
	h.a.subsystems.devices.EnsureRemoteHostStatus(force)
}
func (h *settingsHost) OpenDeviceConfirmModal(title, detail, confirm string, onConfirm func()) {
	h.a.subsystems.devices.OpenConfirmModal(title, detail, confirm, onConfirm)
}
func (h *settingsHost) ApplyServerMeshProfileLive(mp kongproto.MeshProfile) {
	h.a.applyServerMeshProfileLive(mp)
}
func (h *settingsHost) ApplyRemoteWorktreeSettings(serverID string, settings agentproto.WorktreeSettings) {
	h.a.worktreeUI().ApplyServerSettings(serverID, settings)
}
func (h *settingsHost) RenderCreationSettings(p kit.Palette, card s.Color) {
	h.a.creation.RenderSettings(p, card)
}
func (h *settingsHost) RenderCreationWorkshopSubpage(p kit.Palette, card s.Color) {
	h.a.creation.RenderWorkshopSubpage(p, card)
}
func (h *settingsHost) RenderSystemDebugAdvancedSection(p kit.Palette, card s.Color) {
	h.a.shell().SystemDebugAdvancedSection(p, card)
}
func (h *settingsHost) RenderPendingCrashBanner(p kit.Palette) {
	h.a.shell().RenderPendingCrashBanner(p)
}
func (h *settingsHost) RenderLogsSummaryRows(p kit.Palette) {
	h.a.shell().LogsSummaryRows(p)
}
func (h *settingsHost) RenderUpdatesSubpage(p kit.Palette, card s.Color) {
	h.a.shell().UpdatesSubpageSettings(p, card)
}
func (h *settingsHost) RenderUpdatesSettingsCard(p kit.Palette, card s.Color, first bool) {
	h.a.shell().RenderUpdatesSettingsCard(p, card, first)
}
func (h *settingsHost) UpdateStatusDetail(tx locales.Messages) string {
	return h.a.shell().UpdateStatusDetail(tx)
}
func (h *settingsHost) UpdatePhase() (bool, bool) {
	ph := h.a.shell().Updater.Phase
	active := ph == shellui.UpdatePhaseAvailable || ph == shellui.UpdatePhaseDownloading || ph == shellui.UpdatePhaseReady
	return active, ph == shellui.UpdatePhaseChecking
}
func (h *settingsHost) CheckForUpdatesInteractive() {
	h.a.shell().CheckForUpdatesInteractive(h.a.winLifecycle.settingsWin)
}
func (h *settingsHost) UpdateAutomationOptions(tx locales.Messages) []kit.SelectOption {
	return shellui.UpdateAutomationOptions(tx)
}
func (h *settingsHost) RenderShortcutSettings(p kit.Palette, card s.Color) {
	h.a.shortcuts().RenderSettings(p, card)
}
func (h *settingsHost) RenderTranslationSettingsMainCard(p kit.Palette, _ s.Color) {
	h.a.translation().RenderSettingsMainCard(p)
}
func (h *settingsHost) RenderTranslationSettingsAdvancedCard(p kit.Palette, _ s.Color) {
	h.a.translation().RenderSettingsAdvancedCard(p)
}
func (h *settingsHost) EnsureTranslationSettingsDrafts(target string) {
	h.a.translation().EnsureSettingsDrafts(target)
}
func (h *settingsHost) TranslationPluginEnabled(serverID string) bool {
	return h.a.gwMgr().TranslationPluginPrefsFor(serverID).Enabled
}
func (h *settingsHost) RenderMobileDevicesMainSection(p kit.Palette, card s.Color, first bool) {
	h.a.subsystems.simDevices.RenderMainSection(p, card, first)
}
func (h *settingsHost) RenderMobileDeviceSourcesSection(p kit.Palette, card s.Color, first bool) {
	h.a.subsystems.simDevices.RenderSourcesSection(p, card, first)
}
func (h *settingsHost) RenderMobileDevicesSummaryRow(p kit.Palette) {
	h.a.subsystems.simDevices.RenderSummaryRow(p)
}
func (h *settingsHost) RenderTranslationSummaryRow(p kit.Palette) {
	h.a.translation().RenderSummaryRow(p)
}

func (h *settingsHost) SetLanguage(lang string)         { h.a.setLanguage(lang) }
func (h *settingsHost) UpdateAppIcon()                  { h.a.shell().UpdateAppIcon() }
func (h *settingsHost) ContentFontSizeFloat() float32   { return float32(h.a.contentFontSizeFloat()) }
func (h *settingsHost) ResolvedUIZoom() float32         { return h.a.resolvedUIZoom() }
func (h *settingsHost) ContentMaxWidthSetting() float64 { return h.a.contentMaxWidthSetting() }
func (h *settingsHost) ContentMaxWidthBounds() (float64, float64, float64) {
	return kit.MinContentMaxWidth, kit.MaxContentMaxWidth, kit.StepContentMaxWidth
}
func (h *settingsHost) ContentWidthDisplay(tx locales.Messages) string {
	return h.a.contentWidthDisplay(tx)
}
func (h *settingsHost) HasCustomTypography() bool { return h.a.hasCustomTypography() }
func (h *settingsHost) ResetTypography()          { h.a.resetTypography() }
func (h *settingsHost) SyncAgentExperimentalSettings() {
	h.a.chatCtrl().SyncAgentExperimentalSettings()
}
func (h *settingsHost) SyncAgentArchivePolicySettings() {
	h.a.chatCtrl().SyncAgentArchivePolicySettings()
}
func (h *settingsHost) RefreshAgentArchivePolicyAsync() {
	h.a.chatCtrl().RefreshAgentArchivePolicyAsync()
}
func (h *settingsHost) RefreshAgentExperimentalStatusAsync() {
	h.a.chatCtrl().RefreshAgentExperimentalStatusAsync()
}
func (h *settingsHost) EnsureNodeConfigLoadedAsync(serverID string, force bool) {
	h.a.profileSync().EnsureNodeConfigLoadedAsync(serverID, force)
}
func (h *settingsHost) MutateNodeConfigAsync(serverID string, mutate func(*kongproto.NodeConfig)) {
	h.a.profileSync().MutateNodeConfigAsync(serverID, mutate, nil, false, nil)
}
func (h *settingsHost) MutateNodeConfigWithCallback(serverID string, mutate func(*kongproto.NodeConfig), onDone func(kongproto.NodeConfig, error)) {
	h.a.profileSync().MutateNodeConfigAsync(serverID, mutate, nil, false, onDone)
}
func (h *settingsHost) CallServerNode(ctx context.Context, serverID, method string, params, out any) error {
	err := h.a.gwMgr().CallServerNode(ctx, serverID, method, params, out)
	return err
}

func (h *settingsHost) CodexStatusForServer(serverID string) (agentproto.DaemonStatus, bool) {
	return h.a.chatCtrl().CodexStatusForServer(serverID)
}
func (h *settingsHost) CodexLoadingForServer(serverID string) bool {
	return h.a.chatCtrl().CodexLoadingForServer(serverID)
}
func (h *settingsHost) RefreshCodexStatusForServerAsync(serverID string) {
	h.a.chatCtrl().RefreshCodexStatusForServerAsync(serverID)
}
func (h *settingsHost) ApplyCodexStatus(serverID string, st agentproto.DaemonStatus) {
	h.a.chatCtrl().ApplyCodexStatus(serverID, st)
}
func (h *settingsHost) AntigravityStatusForServer(serverID string) (agentproto.AntigravityStatus, bool) {
	return h.a.chatCtrl().AntigravityStatusForServer(serverID)
}
func (h *settingsHost) AntigravityLoadingForServer(serverID string) bool {
	return h.a.chatCtrl().AntigravityLoadingForServer(serverID)
}
func (h *settingsHost) ApplyAntigravityStatus(serverID string, st agentproto.AntigravityStatus) {
	h.a.chatCtrl().ApplyAntigravityStatus(serverID, st)
}
func (h *settingsHost) RefreshAntigravityStatusForServerAsync(serverID string) {
	h.a.chatCtrl().RefreshAntigravityStatusForServerAsync(serverID)
}
func (h *settingsHost) ApplyUsageRateLimitsEvent(serverID string, lim kongproto.ProviderAccountLimits) {
	h.a.usage.ApplyRateLimitsEvent(serverID, lim)
}

// Terminal

func (h *settingsHost) NodeConfigFor(serverID string) (kongproto.NodeConfig, bool) {
	return h.a.gwMgr().NodeConfigFor(serverID)
}
func (h *settingsHost) SaveTerminalNodeShell(serverID, shellMode, customShell string) {
	if kit.NormalizeServerID(serverID) == localServerID {
		h.a.prefs.Terminal.ShellMode = shellMode
		h.a.prefs.Terminal.CustomShell = customShell
	}
	h.a.profileSync().MutateNodeConfigAsync(serverID, func(next *kongproto.NodeConfig) {
		next.Terminal.ShellMode = shellMode
		next.Terminal.CustomShell = customShell
	}, nil, false, nil)
}
func (h *settingsHost) TargetNodeOS(serverID string) string {
	return h.a.gwMgr().TargetNodeCapabilities(serverID).OS
}
func (h *settingsHost) TerminalPreviewTheme(tp *prefs.TerminalPreferences, previewDark bool) settingsui.TerminalPreviewTheme {
	ctrl := h.a.term
	if ctrl == nil {
		ctrl = terminalui.New(&terminalHost{a: h.a})
	}
	light, dark := ctrl.ResolvedThemes()
	shellDark := previewDark
	th := light
	if shellDark {
		th = dark
	}
	cfg := h.a.prefs.Terminal
	if tp != nil {
		cfg = *tp
	}
	f := terminalui.FontFromConfig(cfg, h.a.prefs.Interface.MonoFontFamily)
	return settingsui.TerminalPreviewTheme{
		Background:  th.Background,
		Foreground:  th.Foreground,
		Cursor:      th.Cursor,
		Palette:     th.Palette,
		Transparent: ctrl.TransparentFromPrefs(),
		ShellDark:   shellDark,
		FontFamily:  f.Family,
		FontSize:    f.Size,
		LineHeight:  f.LineHeight,
	}
}

// Themes

func (h *settingsHost) SortedThemesForAppearance(dark bool) []prefs.AppTheme {
	return h.a.subsystems.themes.SortedForAppearance(h.a.prefs.Themes, dark)
}
func (h *settingsHost) FindTheme(id string) (prefs.AppTheme, bool) { return h.a.findTheme(id) }
func (h *settingsHost) SelectTheme(t prefs.AppTheme) {
	settingsui.SelectTheme(&h.a.prefs.Themes, t)
	h.a.preferencesChanged()
}
func (h *settingsHost) DeleteTheme(id string) {
	settingsui.DeleteTheme(&h.a.prefs.Themes, id)
	h.a.preferencesChanged()
}
func (h *settingsHost) ImportThemeFile() (prefs.AppTheme, bool) {
	a := h.a
	t, ok, err := settingsui.OpenImportThemeDialog(a.winLifecycle.settingsWin, a.tx())
	if err != nil {
		a.setSettingsError(errImportTheme, err)
		a.invalidateAllWindows()
		settingsui.ShowImportThemeError(a.winLifecycle.settingsWin, a.tx(), err)
		return prefs.AppTheme{}, false
	}
	if ok {
		a.clearSettingsError(errImportTheme)
	}
	return t, ok
}
func (h *settingsHost) OpenThemeEditorWindow(view func(), onClosed func(w *mygo.Window)) *mygo.Window {
	a := h.a
	w := mygo.NewWindow(mygo.WindowOptions{
		Parent:        a.winLifecycle.settingsWin,
		Modal:         true,
		Title:         a.tx().ThemesWindowTitle(),
		Width:         744,
		Height:        520,
		MinWidth:      kit.PhoneWorkspaceWidth,
		MinHeight:     kit.ShortViewportHeight,
		TitleBarStyle: mygo.TitleBarHidden,
		Content: ui.View(func() {
			a.inWindowLook(nil, func(windowLook) { view() })
		}),
	})
	if a.shell().MetalHUDWanted() {
		a.shell().SyncMetalHUDWindow(w, false)
	}
	w.OnClosed(func() {
		if onClosed != nil {
			onClosed(w)
		}
	})
	w.Focus()
	return w
}

// Shared Model·Effort popover

func (h *settingsHost) AgentChatTones(t *ui.Theme, p kit.Palette) (s.Color, s.Color) {
	tones := h.a.agentChatTones(t, p)
	return tones.Secondary, tones.Tertiary
}
func (h *settingsHost) RenderModelEffortPopover(anchor ui.Element, opts settingsui.ModelEffortPopoverOpts) {
	slider := h.modelEffortSliders[opts.KeyID]
	if slider == nil {
		if h.modelEffortSliders == nil {
			h.modelEffortSliders = make(map[string]*chat.AgentEffortSliderState)
		}
		slider = &chat.AgentEffortSliderState{}
		h.modelEffortSliders[opts.KeyID] = slider
	}
	h.a.chatCtrl().RenderModelPicker(anchor, chat.ModelPicker{
		Key: opts.KeyID, UI: opts.Picker, Slider: slider, Place: kit.PickerPlace,
		// A schedule may be for an agent that the computer has no more.
		Unlisted: opts.KeyID == "sched-task",
		Now: func() chat.ModelPicked {
			n := opts.Now()
			return chat.ModelPicked{
				Server: opts.ServerID, Agent: n.Engine, Model: n.Model, Effort: n.Effort, Fast: n.Fast, Own: n.Own, CanSwitch: true,
			}
		},
		Pick: opts.OnSelectModel, PickEffort: opts.OnSelectEffort, PickFast: opts.OnToggleFast, Reset: opts.OnReset,
	})
}
func (h *settingsHost) RenderSandboxSelect(key string, opts settingsui.SandboxSelectOpts) ui.Element {
	return h.a.chatCtrl().RenderSandboxSelect(chat.SandboxSelect{
		Key: key, Labeled: true,
		Server: live.Just(opts.ServerID), Engine: opts.Engine, Cwd: live.Just(opts.Cwd),
		Mode: func() string { return *opts.Selected },
		Pick: func(mode string) { *opts.Selected = mode },
	})
}
func (h *settingsHost) EnsureScheduledTaskModelCatalogsAsync(serverID string) {
	h.a.scheduledTasks().EnsureModelCatalogsAsync(serverID)
}

// Scheduled Tasks

func (h *settingsHost) ScheduledTasksSnapshot(serverID string) settingsui.ScheduledTasksServerSnapshot {
	st := h.a.scheduledTasks().StateForServer(serverID)
	return settingsui.ScheduledTasksServerSnapshot{
		Tasks:    st.Tasks,
		TimeZone: st.TimeZone,
		Loaded:   st.Loaded,
		Loading:  st.Loading,
		Err:      st.Err,
	}
}
func (h *settingsHost) ScheduledTasksServerIDs() []string { return h.a.scheduledTasks().ServerIDs() }
func (h *settingsHost) ScheduledTasksAway() []string {
	var out []string
	here := h.a.scheduledTasks().ServerIDs()
	for _, d := range (&issuesUIHost{a: h.a}).Devices() {
		if !slices.Contains(here, d.ServerID) {
			out = append(out, d.Label)
		}
	}
	return out
}
func (h *settingsHost) ScheduledTasksPageShows() bool { return h.a.schedulesPageShows() }
func (h *settingsHost) DestinationSessionsForProject(projectID, current string) []agentproto.Session {
	return h.a.scheduledTasks().DestinationSessionsForProject(projectID, current)
}
func (h *settingsHost) ScheduledTaskEntityID(serverID, device, rawID string) string {
	return h.a.scheduledTasks().EntityOf(serverID, device, rawID)
}
func (h *settingsHost) RefreshScheduledTasksAsync(serverID string) {
	h.a.scheduledTasks().RefreshForServerAsync(serverID)
}
func (h *settingsHost) UpsertScheduledTaskAsync(serverID string, input agentproto.ScheduledTaskUpsertInput, onDone func(agentproto.ScheduledTask, error)) {
	h.a.scheduledTasks().UpsertAsync(serverID, input, onDone)
}
func (h *settingsHost) SetScheduledTaskEnabledAsync(serverID, taskID string, enabled bool, onDone func(agentproto.ScheduledTask, error)) {
	h.a.scheduledTasks().SetEnabledAsync(serverID, taskID, enabled, onDone)
}
func (h *settingsHost) DeleteScheduledTaskAsync(serverID, taskID string, onDone func(error)) {
	h.a.scheduledTasks().DeleteAsync(serverID, taskID, onDone)
}
func (h *settingsHost) RunScheduledTaskNowAsync(serverID, taskID string, onDone func(agentproto.ScheduledTaskRunNowResult, error)) {
	h.a.scheduledTasks().RunNowAsync(serverID, taskID, onDone)
}
func (h *settingsHost) RotateScheduledTaskWebhookTokenAsync(serverID, taskID string, onDone func(agentproto.ScheduledTask, error)) {
	h.a.scheduledTasks().RotateWebhookTokenAsync(serverID, taskID, onDone)
}
func (h *settingsHost) ListScheduledTaskWebhookDeliveriesAsync(serverID, taskID string, onDone func(agentproto.ScheduledTaskListWebhookDeliveriesResult, error)) {
	h.a.scheduledTasks().ListWebhookDeliveriesAsync(serverID, taskID, onDone)
}
func (h *settingsHost) GetScheduledTaskWebhookDeliveryAsync(serverID, taskID, deliveryID string, onDone func(agentproto.ScheduledTaskGetWebhookDeliveryResult, error)) {
	h.a.scheduledTasks().GetWebhookDeliveryAsync(serverID, taskID, deliveryID, onDone)
}
func (h *settingsHost) DeleteScheduledTaskWebhookDeliveriesAsync(serverID string, input agentproto.ScheduledTaskDeleteWebhookDeliveriesInput, onDone func(agentproto.ScheduledTaskDeleteWebhookDeliveriesResult, error)) {
	h.a.scheduledTasks().DeleteWebhookDeliveriesAsync(serverID, input, onDone)
}

func (h *settingsHost) RenderScheduleIssueField(t *ui.Theme, p kit.Palette, f settingsui.ScheduleIssueField) {
	tasks := &issuesUIHost{a: h.a}
	h.a.issuesUI().RenderScheduleField(issuesui.ScheduleArgs{
		Args: issuesui.Args{Theme: t, Palette: p, Tx: h.a.tx()}, Place: "editor", Set: f.Set,
		Now: func() issuesui.Scheduled {
			return issuesui.Scheduled{Issue: f.Issue(), Project: tasks.project(f.ProjectID), Disabled: f.Disabled()}
		},
	})
}
func (h *settingsHost) RenderScheduleIssueTag(t *ui.Theme, p kit.Palette, ref agentproto.IssueRef) {
	h.a.issuesUI().RenderScheduleTag(issuesui.Args{Theme: t, Palette: p, Tx: h.a.tx()}, ref, func() {
		h.LeaveSettings()
		h.a.showTasks(ref.ID)
		h.InvalidateAllWindows()
	})
}

// projectPlace is the computer of a project and what it calls the project.
func (h *settingsHost) projectPlace(projectID string) (serverID, id string) {
	sid, id := splitServerEntityID(projectID)
	return normalizeServerID(sid), id
}
func (h *settingsHost) RenderScheduleFlowField(t *ui.Theme, p kit.Palette, f settingsui.ScheduleFlowField) {
	sid, id := h.projectPlace(f.ProjectID)
	h.a.workflowsUI().RenderScheduleField(workflowsui.ScheduleArgs{
		Args: h.flowArgs(t, p), Set: f.Set,
		Now: func() workflowsui.Scheduled {
			return workflowsui.Scheduled{
				KeptOn: normalizeServerID(f.KeptOn()), ServerID: sid, ProjectID: id, Flow: f.Flow(), Disabled: f.Disabled(),
			}
		},
	})
}
func (h *settingsHost) RenderScheduleFlowTag(t *ui.Theme, p kit.Palette, projectID string, f agentproto.ScheduledFlow) {
	sid, _ := h.projectPlace(projectID)
	h.a.workflowsUI().RenderScheduleTag(h.flowArgs(t, p), sid, f.Template, f.Name, h.LeaveSettings)
}
func (h *settingsHost) ScheduleFlowRun(t *ui.Theme, p kit.Palette, id string) (settingsui.ScheduleFlowRun, bool) {
	r, ok := h.a.workflowsUI().ScheduleRun(h.flowArgs(t, p), id)
	return settingsui.ScheduleFlowRun(r), ok
}
func (h *settingsHost) ScheduledTaskRuns(taskID string, limit int) ([]agentproto.Session, int) {
	return h.a.chatCtrl().AgentScheduleRuns(taskID, limit)
}
func (h *settingsHost) OpenFlowRun(id string) {
	h.LeaveSettings()
	h.a.workflowsUI().LeadToRun(id)
	h.InvalidateAllWindows()
}

// LeaveSettings puts Settings away, if it is open, for what a link in it shows
// in the main window.
func (h *settingsHost) LeaveSettings() {
	h.a.settingsCtrl().Window.InWindowOpen = false
	h.CloseSettingsWindow()
	h.ShowMainWindow()
}

// CLI Runtimes & Kong CLI

func (h *settingsHost) KongCLIStatusForServer(serverID string) settingsui.KongCLIStatusSnapshot {
	sid := normalizeServerID(serverID)
	supported := h.a.gwMgr().TargetSupportsKongCLI(sid)
	st, loaded, loading, reqBusy, errFallback := h.a.gwMgr().KongCLIStateForServer(sid)
	return settingsui.KongCLIStatusSnapshot{
		State:           st,
		SupportedTarget: supported,
		Loaded:          loaded,
		Loading:         loading,
		ReqBusy:         reqBusy,
		ErrFallback:     errFallback,
	}
}
func (h *settingsHost) RefreshKongCLIStatusAsync(serverID string, force bool) {
	h.a.gwMgr().RefreshKongCLIStatusForServerAsync(serverID, force)
}
func (h *settingsHost) RunKongCLIRPC(serverID, method string) {
	h.a.gwMgr().RunKongCLIRPCForServer(serverID, method)
}

func (h *settingsHost) NotificationPermission() (string, string, error) {
	return h.a.shell().NotificationPermission()
}
func (h *settingsHost) RunNotificationPermissionAction() {
	h.a.shell().RunNotificationPermissionAction()
}
func (h *settingsHost) NotificationPreferencesChanged() {
	h.a.shell().NotificationPreferencesChanged()
}
func (h *settingsHost) PreviewNotificationSound(n *prefs.NotificationPreferences, name string) {
	h.a.shell().PreviewNotificationSoundWith(n, name)
}
func (h *settingsHost) SetNotificationPositionPreview(pos int, previewTitle, label string) {
	h.a.shell().SetNotificationPositionPreview(pos, previewTitle, label)
}
func (h *settingsHost) RenderNotificationStatusGlyph(p kit.Palette, statusName string) {
	kit.NotificationStatusGlyph(p, statusName)
}

func (h *settingsHost) EnsureArchivedSessionsLoadedAsync(serverID string) {
	h.a.gwMgr().EnsureArchivedSessionsLoadedAsync(serverID)
}
func (h *settingsHost) ArchivedSessionsIndex() (uint64, []agentproto.Session, int) {
	idx := &h.a.chatCtrl().State.Index
	return idx.Revision, idx.ArchivedSessions, len(idx.Projects)
}
func (h *settingsHost) FindProject(projectID string) (agentproto.Project, bool) {
	return h.a.chatCtrl().AgentFindProject(projectID)
}
func (h *settingsHost) FindSessionAny(sessionID string) (agentproto.Session, bool) {
	return h.a.chatCtrl().AgentFindSessionAny(sessionID)
}
func (h *settingsHost) ServerLabel(serverID string) string           { return h.a.gwMgr().ServerLabel(serverID) }
func (h *settingsHost) SessionCopyID(sess agentproto.Session) string { return agentSessionCopyID(sess) }
func (h *settingsHost) ActiveSessionsAndGroups() ([]agentproto.Session, map[string]string) {
	return h.a.chatCtrl().State.Index.Sessions, h.a.chatCtrl().AgentSidebarSessionGroups()
}
func (h *settingsHost) UnarchiveSessions(ids []string) { h.a.chatCtrl().AgentUnarchiveSessions(ids) }
func (h *settingsHost) OpenArchivedSession(sessionID string, afterDone func()) {
	h.a.chatCtrl().AgentUnarchiveSessionWithDone(sessionID, afterDone)
}
func (h *settingsHost) SessionNeedsOrphanWorktreeConfirm(sessionID string) bool {
	return h.a.worktreeUI().SessionNeedsOrphanConfirm(sessionID)
}
func (h *settingsHost) RequestDeleteSessionWithWorktreeCheck(sessionID string) {
	h.a.worktreeUI().RequestDeleteWithCheck(sessionID)
}
func (h *settingsHost) DeleteSessions(ids []string) { h.a.chatCtrl().AgentDeleteSessions(ids) }

func (h *settingsHost) HasControlBackendFor(serverID string) bool {
	return h.a.gwMgr().HasControlBackendFor(serverID)
}
func (h *settingsHost) ServerGenFor(serverID string) uint64 {
	return h.a.gwMgr().ServerGenFor(serverID)
}
func (h *settingsHost) ProjectsOnServer(serverID string) []agentproto.Project {
	return h.a.scheduledTasks().ProjectsOnServer(serverID)
}
func (h *settingsHost) SelectedProjectID() string {
	return h.a.chatCtrl().State.SidebarSearch.SelectedProjectID
}
func (h *settingsHost) ProviderListExternalThreads(agent, projectID string, onLoaded func([]agentproto.ExternalThreadCandidate, error)) {
	agentchat.ListExternalThreads(h.a.externalThreadsHost(), agent, projectID, onLoaded)
}
func (h *settingsHost) IsSyncExternalThreadsActive(projectID string) bool {
	return h.a.chatCtrl().AgentPendingOpActive(chat.AgentPendingOpKey(chat.AgentPendingSync, projectID))
}
func (h *settingsHost) ProviderSyncExternalThreads(agent, projectID string, threadIDs []string, onDone func(int, error)) {
	agentchat.SyncExternalThreads(h.a.externalThreadsHost(), agent, projectID, threadIDs, onDone)
}

func (h *settingsHost) GatewayKey() any         { return h.a.gateway() }
func (h *settingsHost) RunServerMain(fn func()) { h.a.gwMgr().RunServerMain(fn) }
func (h *settingsHost) CallResourceProtection(ctx context.Context, host, method string, params, result any) error {
	err := h.a.gwMgr().CallServerNode(ctx, host, method, params, result)
	return err
}
func (h *settingsHost) AllSessionsIndex() ([]agentproto.Session, []agentproto.Session) {
	return h.a.chatCtrl().State.Index.Sessions, h.a.chatCtrl().State.Index.ArchivedSessions
}

func (h *settingsHost) MonoFontFamily() string { return h.a.monoFontFamily() }
func (h *settingsHost) AgentUserProjects() []agentproto.Project {
	return h.a.chatCtrl().AgentUserProjects()
}
func (h *settingsHost) ResolvedWorktreeSettingsForProject(projectID string) agentproto.ResolvedWorktreeSettings {
	return h.a.worktreeUI().ResolvedSettingsForProject(projectID)
}
func (h *settingsHost) CurrentWorktreeSettingsForServer(serverID string) agentproto.WorktreeSettings {
	return h.a.worktreeUI().CurrentSettingsForServer(serverID)
}
func (h *settingsHost) SaveWorktreeSettingsChangeForServer(serverID string, next agentproto.WorktreeSettings) {
	h.a.worktreeUI().SaveSettingsChangeForServer(serverID, next)
}
func (h *settingsHost) FetchWorktreeSettingsForServer(serverID string) {
	h.a.settings.Worktrees.FetchErr = ""
	h.a.worktreeUI().FetchSettingsForServer(serverID, func(_ agentproto.WorktreeSettings, err error) {
		if err != nil {
			h.a.settings.Worktrees.FetchErr = err.Error()
		} else {
			h.a.settings.Worktrees.FetchErr = ""
		}
	})
}
func (h *settingsHost) HasWorktreeSettingsSaveHook() bool {
	hooks := h.a.chatCtrl().State.WtPrefsA.ActionHooks
	return hooks != nil && hooks.OnSettingsSaved != nil
}
func (h *settingsHost) RunWorktreeCleanupNow(serverID, projectID string, onReport func(agentproto.WorktreeCleanupReport)) {
	a := h.a
	target := strings.TrimSpace(serverID)
	if target == "" {
		target = localServerID
	}
	_, rawPID := splitServerEntityID(strings.TrimSpace(projectID))
	if a.chatCtrl().State.WtPrefsA.ActionHooks != nil && a.chatCtrl().State.WtPrefsA.ActionHooks.OnRunCleanupNow != nil {
		rep := a.chatCtrl().State.WtPrefsA.ActionHooks.OnRunCleanupNow(rawPID)
		if onReport != nil {
			onReport(rep)
		}
		return
	}
	go func() {
		ctx := context.Background()
		var rep agentproto.WorktreeCleanupReport
		_, _, err := a.gwMgr().CallAgentRPCWithGeneration(ctx, target, "worktree.cleanup.run", map[string]any{
			"project_id": rawPID,
		}, &rep)
		mygo.RunOnMain(func() {
			if err != nil {
				a.settingsCtrl().Worktrees.CleanupBusy = false
				a.shell().QueueErrorToast(err)
			} else if onReport != nil {
				onReport(rep)
			}
			a.invalidateAllWindows()
		})
	}()
}

func toSettingsFileAssocStatus(info hostsys.FileAssociationInfo) settingsui.FileAssociationStatus {
	return settingsui.FileAssociationStatus{
		Extension:       info.Extension,
		UTI:             info.UTI,
		DefaultAppName:  info.DefaultAppName,
		DefaultBundleID: info.DefaultBundleID,
		IsKongDefault:   info.IsKongDefault,
		CanSetDefault:   info.CanSetDefault,
	}
}

func (h *settingsHost) InspectFileExtensionDefault(ext string) (settingsui.FileAssociationStatus, error) {
	info, err := hostsys.InspectFileExtensionDefault(ext)
	return toSettingsFileAssocStatus(info), err
}

func (h *settingsHost) SetKongDefaultForExtension(ext string) (settingsui.FileAssociationStatus, error) {
	info, err := hostsys.SetKongDefaultForExtension(ext)
	return toSettingsFileAssocStatus(info), err
}

func (h *settingsHost) flowArgs(t *ui.Theme, p kit.Palette) workflowsui.Args {
	return workflowsui.Args{W: live.Just(float32(0)), Theme: t, Palette: p, Tx: h.a.tx()}
}

func (h *settingsHost) AttachAdaptiveContextMenuLazy(p kit.Palette, target ui.Element, key, title string, build func() []kit.ActionSheetItem) {
	h.a.wsCtrl().AttachAdaptiveContextMenuLazy(p, target, key, title, build)
}

func (h *settingsHost) AttachAdaptiveMenuButtonLazy(p kit.Palette, button ui.Element, key, title string, build func() []kit.ActionSheetItem) {
	h.a.wsCtrl().AttachAdaptiveMenuButtonLazy(p, button, key, title, build)
}
