package main

import (
	"context"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	settingsui "kong/internal/ui/settings"
	shellui "kong/internal/ui/shell"
	terminalui "kong/internal/ui/terminal"
	"kong/locales"
)

type settingsDeferredState struct {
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
	a                  *app
	modelEffortSliders map[string]*agentEffortSliderState
}

func (h *settingsHost) Prefs() *prefs.Preferences { return &h.a.prefs }
func (h *settingsHost) AppearanceMirrors() (*int, *int, *int, *int, *int) {
	return &h.a.material, &h.a.density, &h.a.paneStyle, &h.a.motion, &h.a.motionSeg
}
func (h *settingsHost) PreferencesChanged()            { h.a.preferencesChanged() }
func (h *settingsHost) UpdatePreferencesChanged()      { h.a.shell().UpdatePreferencesChanged() }
func (h *settingsHost) FollowUpBehavior() string       { return h.a.gwMgr().FollowUpBehavior() }
func (h *settingsHost) AppVersion() string             { return h.a.shell().AppVersion() }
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
func (h *settingsHost) PillMotionDisabled(c *ui.Context) bool { return h.a.agentMotionDisabled(c) }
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

func (h *settingsHost) RegisterShortcuts(c *ui.Context)         { h.a.shortcuts().Register(c) }
func (h *settingsHost) ShortcutSettingsDidNavigate()            { h.a.shortcutSettingsDidNavigate() }
func (h *settingsHost) CancelShortcutRecording()                { h.a.shortcuts().CancelRecording() }
func (h *settingsHost) ShortcutConfigurationMenu(c *ui.Context) { h.a.shortcuts().ConfigurationMenu(c) }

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

func (h *settingsHost) InvalidateAllWindows() { h.a.invalidateAllWindows() }
func (h *settingsHost) InvalidateSettingsWindow() {
	if h.a.winLifecycle.settingsWin != nil && !h.a.winLifecycle.settingsWin.IsDestroyed() {
		h.a.winLifecycle.settingsWin.Invalidate()
	}
}
func (h *settingsHost) RefreshMain()                  { h.a.refreshMain() }
func (h *settingsHost) MarkVisibleActiveSessionRead() { h.a.markVisibleActiveSessionRead() }
func (h *settingsHost) BindActivePaneToSession(id string) {
	h.a.bindActivePaneToSession(id)
}
func (h *settingsHost) BackOffset() *ui.Point { return &h.a.compactNavB.settingsBackOffset }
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
func (h *settingsHost) QueueToast(kind, title, body string) {
	h.a.shell().QueueToast(kind, title, body)
}
func (h *settingsHost) OpenExternalURL(url string) {
	if h.a.winLifecycle.runtimeReady && url != "" {
		go func() { _ = mygo.Shell.OpenExternal(url) }()
	}
}

func (h *settingsHost) RenderSettingsOverlaysExtra(c *ui.Context, p kit.Palette, inWindow bool) {
	a := h.a
	a.subsystems.devices.RenderConfirmation(c, p)
	a.shell().RenderServerUpdateOverlay(c, p)
	a.subsystems.devices.RenderPairingDialog(c, p)
	a.subsystems.devices.RenderP2PDiagnosticsDialog(c, p)
	a.subsystems.devices.RenderPINPairingDialog(c, p)
	a.subsystems.devices.RenderCloudImportDialog(c, p)
	if a.gwMgr().TargetSupportsSSHOutbound(a.effectiveSettingsTarget()) {
		a.subsystems.devices.RenderRemoteSSHImportDialog(c, p)
	}
	if a.gwMgr().TargetSupportsTailscale(a.effectiveSettingsTarget()) {
		a.subsystems.devices.RenderTailnetSignInDialog(c, p)
	}
	if !inWindow {
		t := c.Theme()
		a.worktreeUI().RenderOrphanDeleteModal(c, t, p, kit.AgentTones(a.agentChatTones(t, p)), a.agentSurfaces(t, p), a.tx(c))
	}
}

func (h *settingsHost) RenderStandaloneChromeOverlays(c *ui.Context, t *ui.Theme, p kit.Palette) {
	a := h.a
	a.renderGlobalRemoteModals(c, p, true)
	a.shell().RenderFeedbackOverlay(c, p, true)
	a.media().RenderImagePreviewOverlayForWindow(c, t, p, true)
	a.media().RenderEditorOverlayForWindow(c, t, p, true)
	a.shell().RenderWindowPillToasts(c, p)
}

func (h *settingsHost) SettingsErrorText(tx locales.Messages) string {
	return h.a.settingsErrorText(tx)
}
func (h *settingsHost) ClearSettingsError()             { h.a.clearSettingsError() }
func (h *settingsHost) EffectiveSettingsTarget() string { return h.a.effectiveSettingsTarget() }
func (h *settingsHost) SettingsPreviewServerID() string { return h.a.settingsPreviewServerID() }
func (h *settingsHost) SettingsTargetLabel(tx locales.Messages, serverID string) string {
	return h.a.settingsTargetLabel(tx, serverID)
}
func (h *settingsHost) RefreshActiveSettingsTargetData(force bool) {
	h.a.refreshActiveSettingsTargetData(force)
}
func (h *settingsHost) RenderSettingsTargetHeaderPill(c *ui.Context, p kit.Palette, tx locales.Messages) {
	h.a.renderSettingsTargetHeaderPill(c, p, tx)
}
func (h *settingsHost) RenderSettingsTargetBanner(c *ui.Context, p kit.Palette, card ui.Color, tx locales.Messages) {
	h.a.renderSettingsTargetBanner(c, p, card, tx)
}
func (h *settingsHost) HasRemoteHosts() bool          { return h.a.gwMgr().HasRemoteHosts() }
func (h *settingsHost) HasIngressGatewayTarget() bool { return h.a.gwMgr().HasIngressGatewayTarget() }
func (h *settingsHost) LocalServerConnStatus() (bool, bool) {
	return h.a.server.Connected, h.a.server.Connecting
}
func (h *settingsHost) RemoteConnStatus(serverID string) (bool, bool, bool) {
	conn, ok := h.a.gwMgr().RemoteConnSnapshot(serverID)
	return ok, conn.Connected, conn.Connecting
}
func (h *settingsHost) AutoCheckCLIRuntimesForServerAsync(serverID string) {
	h.a.autoCheckCLIRuntimesForServerAsync(serverID)
}
func (h *settingsHost) CategoryScrollState(catID string) *ui.ScrollState {
	switch catID {
	case "devices":
		return &h.a.compactNavB.serverScroll
	case "agents":
		return &h.a.agent.binCodex.binarySettingsScroll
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
func (h *settingsHost) NumDeviceTargets(tx locales.Messages) int {
	return len(h.a.settingsDeviceTargets(tx))
}

func (h *settingsHost) RenderDevicesCategory(c *ui.Context, p kit.Palette, card ui.Color) {
	h.a.subsystems.devices.RenderDevicesSettings(c, p, card)
}
func (h *settingsHost) RenderCreationSettings(c *ui.Context, p kit.Palette, card ui.Color) {
	h.a.creation.RenderSettings(c, p, card, h.a.settings.Nav.Subpage == "creative_workshop")
}
func (h *settingsHost) RenderCreationWorkshopSubpage(c *ui.Context, p kit.Palette, card ui.Color) {
	h.a.creation.RenderWorkshopSubpage(c, p, card)
}
func (h *settingsHost) RenderSystemDebugAdvancedSection(c *ui.Context, p kit.Palette, card ui.Color) {
	h.a.shell().SystemDebugAdvancedSection(c, p, card)
}
func (h *settingsHost) RenderPendingCrashBanner(c *ui.Context, p kit.Palette) {
	h.a.shell().RenderPendingCrashBanner(c, p)
}
func (h *settingsHost) RenderLogsSummaryRows(c *ui.Context, p kit.Palette) {
	h.a.shell().LogsSummaryRows(c, p)
}
func (h *settingsHost) RenderUpdatesSubpage(c *ui.Context, p kit.Palette, card ui.Color) {
	h.a.shell().UpdatesSubpageSettings(c, p, card)
}
func (h *settingsHost) RenderUpdatesSettingsCard(c *ui.Context, p kit.Palette, card ui.Color, first bool) {
	h.a.shell().RenderUpdatesSettingsCard(c, p, card, first)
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
func (h *settingsHost) RenderShortcutSettings(c *ui.Context, p kit.Palette, card ui.Color) {
	h.a.shortcuts().RenderSettings(c, p, card)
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
func (h *settingsHost) RefreshRemoteDeviceIntegrationsAsync(serverID string, force bool) {
	h.a.refreshRemoteDeviceIntegrationsAsync(serverID, force)
}
func (h *settingsHost) RenderTranslationSettingsMainCard(c *ui.Context, p kit.Palette, card ui.Color) {
	h.a.translation().RenderSettingsMainCard(c, p, card)
}
func (h *settingsHost) RenderTranslationSettingsAdvancedCard(c *ui.Context, p kit.Palette, card ui.Color) {
	h.a.translation().RenderSettingsAdvancedCard(c, p, card)
}
func (h *settingsHost) EnsureTranslationSettingsDrafts(target string, prefsDoc *prefs.Preferences) {
	var tp *prefs.TranslationPluginPreferences
	if prefsDoc != nil {
		tp = &prefsDoc.Translation
	}
	h.a.translation().EnsureSettingsDrafts(target, tp)
}
func (h *settingsHost) RenderMobileDevicesMainSection(c *ui.Context, p kit.Palette, card ui.Color, first bool) {
	h.a.subsystems.simDevices.RenderMainSection(c, p, card, first)
}
func (h *settingsHost) RenderMobileDeviceSourcesSection(c *ui.Context, p kit.Palette, card ui.Color, first bool) {
	h.a.subsystems.simDevices.RenderSourcesSection(c, p, card, first)
}
func (h *settingsHost) RenderMobileDevicesSummaryRow(c *ui.Context, p kit.Palette) {
	h.a.subsystems.simDevices.RenderSummaryRow(c, p)
}
func (h *settingsHost) RenderTranslationSummaryRow(c *ui.Context, p kit.Palette) {
	h.a.translation().RenderSummaryRow(c, p)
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

// Terminal

func (h *settingsHost) NodeConfigFor(serverID string) (kongproto.NodeConfig, bool) {
	return h.a.gwMgr().NodeConfigFor(serverID)
}
func (h *settingsHost) SaveTerminalNodeShell(serverID, shellMode, customShell string) {
	next, _ := h.a.gwMgr().NodeConfigFor(serverID)
	next.Terminal.ShellMode = shellMode
	next.Terminal.CustomShell = customShell
	h.a.gwMgr().StoreNodeConfig(serverID, next)
	if serverID == localServerID {
		h.a.prefs.Terminal.ShellMode = shellMode
		h.a.prefs.Terminal.CustomShell = customShell
	}
	h.a.profileSync().PushNodeConfigAsync(serverID, next, nil, false, nil)
}
func (h *settingsHost) TargetNodeOS(serverID string) string {
	return h.a.gwMgr().TargetNodeCapabilities(serverID).OS
}
func (h *settingsHost) TerminalPreviewTheme(c *ui.Context, tp *prefs.TerminalPreferences, previewDark bool) settingsui.TerminalPreviewTheme {
	ctrl := h.a.term
	if ctrl == nil {
		ctrl = terminalui.New(&terminalHost{a: h.a})
	}
	light, dark := ctrl.ResolvedThemes()
	shellDark := ctrl.ResolvedShellDark(previewDark)
	th := light
	if shellDark {
		th = dark
	}
	cfg := h.a.prefs.Terminal
	if tp != nil {
		cfg = *tp
	}
	f := terminalui.FontFromConfig(cfg)
	return settingsui.TerminalPreviewTheme{
		Background:  th.Background,
		Foreground:  th.Foreground,
		Cursor:      th.Cursor,
		Palette:     th.Palette,
		Transparent: ctrl.TransparentFromPrefs(),
		Thicken:     f.Thicken,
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
	t, ok, err := settingsui.OpenImportThemeDialog(a.winLifecycle.settingsWin, a.msg())
	if err != nil {
		a.setSettingsError(errImportTheme, err)
		if a.winLifecycle.settingsWin != nil {
			a.winLifecycle.settingsWin.Invalidate()
		}
		settingsui.ShowImportThemeError(a.winLifecycle.settingsWin, a.msg(), err)
		return prefs.AppTheme{}, false
	}
	if ok {
		a.clearSettingsError(errImportTheme)
	}
	return t, ok
}
func (h *settingsHost) OpenThemeEditorWindow(view func(*ui.Context), onClosed func(w *mygo.Window)) *mygo.Window {
	a := h.a
	w := mygo.NewWindow(mygo.WindowOptions{
		Parent:        a.winLifecycle.settingsWin,
		Modal:         true,
		Title:         a.msg().ThemesWindowTitle(),
		Width:         744,
		Height:        460,
		MinWidth:      614,
		MinHeight:     380,
		TitleBarStyle: mygo.TitleBarHidden,
		Content:       ui.View(view),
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

// Shared Model·Effort popover & catalog helpers

func (h *settingsHost) AgentChatTones(t *ui.Theme, p kit.Palette) (ui.Color, ui.Color) {
	tones := h.a.agentChatTones(t, p)
	return tones.Secondary, tones.Tertiary
}
func (h *settingsHost) RenderModelEffortPopover(c *ui.Context, anchor ui.Element, opts settingsui.ModelEffortPopoverOpts) {
	a := h.a
	if h.modelEffortSliders == nil {
		h.modelEffortSliders = make(map[string]*agentEffortSliderState)
	}
	slider := h.modelEffortSliders[opts.KeyID]
	if slider == nil {
		slider = &agentEffortSliderState{}
		h.modelEffortSliders[opts.KeyID] = slider
	}
	t := c.Theme()
	p := a.themePalette(t.Dark, kit.Colors(t.Dark))
	tones := a.agentChatTones(t, p)
	tx := a.tx(c)
	a.renderModelEffortPopoverCore(c, t, p, tones, tx, anchor, modelEffortPickerProps{
		keyID:              opts.KeyID,
		attachFrom:         opts.AttachFrom,
		attachTo:           opts.AttachTo,
		serverID:           opts.ServerID,
		engine:             opts.Engine,
		canSwitchEngine:    opts.CanSwitchEngine,
		model:              opts.Model,
		shownEffort:        opts.ShownEffort,
		fastMode:           opts.FastMode,
		contextWindow:      opts.ContextWindow,
		alwaysThinking:     opts.AlwaysThinking,
		ultracode:          opts.Ultracode,
		providerInstanceID: opts.ProviderInstanceID,
		hasOverride:        opts.HasOverride,
		state: modelEffortPickerState{
			open:           opts.State.Open,
			listOpen:       opts.State.ListOpen,
			query:          opts.State.Query,
			scope:          opts.State.Scope,
			favOnly:        opts.State.FavOnly,
			expanded:       opts.State.Expanded,
			openedAt:       opts.State.OpenedAt,
			stageChangedAt: opts.State.StageChangedAt,
			effortSlider:   slider,
		},
		effortOptionsFn:          opts.EffortOptionsFn,
		recEffortFn:              opts.RecEffortFn,
		supportsFastFn:           opts.SupportsFastFn,
		modelDisplayFn:           opts.ModelDisplayFn,
		onSelectModel:            opts.OnSelectModel,
		onSelectEffort:           opts.OnSelectEffort,
		onToggleFast:             opts.OnToggleFast,
		onToggleContextWindow:    opts.OnToggleContextWindow,
		onToggleAlwaysThinking:   opts.OnToggleAlwaysThinking,
		onToggleUltracode:        opts.OnToggleUltracode,
		onSelectProviderInstance: opts.OnSelectProviderInstance,
		onReset:                  opts.OnReset,
	})
}
func (h *settingsHost) RenderSandboxSelect(c *ui.Context, key string, opts settingsui.SandboxSelectOpts) ui.Element {
	a := h.a
	t := c.Theme()
	p := a.themePalette(t.Dark, kit.Colors(t.Dark))
	tones := a.agentChatTones(t, p)
	tx := a.tx(c)
	return a.agentSandboxSelect(c.Key(key), t, p, tones, tx, agentSandboxSelectProps{
		ServerID:  opts.ServerID,
		Engine:    opts.Engine,
		Cwd:       opts.Cwd,
		Selected:  opts.Selected,
		Effective: opts.Effective,
	})
}
func (h *settingsHost) EnsureScheduledTaskModelCatalogsAsync(serverID string) {
	h.a.scheduledTasks().EnsureModelCatalogsAsync(serverID)
}
func (h *settingsHost) ModelSelectOptionsForEngine(tx locales.Messages, serverID, engine string) []kit.SelectOption {
	return h.a.modelSelectOptionsForEngine(tx, serverID, engine)
}
func (h *settingsHost) ModelOptionForEngine(serverID, engine, modelID string) (agentproto.ModelOption, bool) {
	return h.a.modelOptionForEngine(serverID, engine, modelID)
}
func (h *settingsHost) EffortSelectOptionsForEngine(tx locales.Messages, serverID, engine, modelID string) []kit.SelectOption {
	return h.a.effortSelectOptionsForEngine(tx, serverID, engine, modelID)
}
func (h *settingsHost) DefaultEffortForEngineModel(serverID, engine, modelID string) string {
	return h.a.defaultEffortForEngineModel(serverID, engine, modelID)
}
func (h *settingsHost) ModelSupportsFastForEngine(serverID, engine, modelID string) bool {
	return h.a.modelSupportsFastForEngine(serverID, engine, modelID)
}
func (h *settingsHost) ProviderSupportsPromptUltrathink(serverID, engine string) bool {
	return h.a.providerCapabilitiesForServer(serverID, engine).SupportsPromptUltrathink
}

// Execution Profiles

func (h *settingsHost) ExecutionProfilesRaw(serverID string) ([]agentproto.ExecutionProfile, bool) {
	sid := normalizeServerID(serverID)
	localEmpty := len(h.a.agent.profiles) == 0 && len(h.a.agent.index.Profiles) == 0
	if sid == localServerID {
		return h.a.agentProfiles(), localEmpty
	}
	if r := h.a.remoteDeviceSettings(sid); r != nil && len(r.profiles) > 0 {
		return r.profiles, localEmpty
	}
	if conn, ok := h.a.gwMgr().RemoteConnSnapshot(sid); ok && len(conn.AgentIndex.Profiles) > 0 {
		return conn.AgentIndex.Profiles, localEmpty
	}
	return nil, localEmpty
}
func (h *settingsHost) ListProfilesAsync(serverID string, onDone func([]agentproto.ExecutionProfile, error)) {
	h.a.agentListProfiles(serverID, onDone)
}
func (h *settingsHost) UpsertProfileAsync(serverID string, prof agentproto.ExecutionProfile, onDone func(agentproto.ExecutionProfile, error)) {
	h.a.agentUpsertProfile(serverID, prof, onDone)
}
func (h *settingsHost) StoreRemoteProfiles(serverID string, list []agentproto.ExecutionProfile) {
	if r := h.a.remoteDeviceSettings(normalizeServerID(serverID)); r != nil {
		r.profiles = list
		r.extCatalogState.profilesLoaded = true
	}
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
func (h *settingsHost) SetScheduledTasksError(serverID, errMsg string) {
	h.a.scheduledTasks().StateForServer(serverID).Err = errMsg
}
func (h *settingsHost) ScheduledTasksServerIDs() []string { return h.a.scheduledTasks().ServerIDs() }
func (h *settingsHost) DestinationSessionsForProject(serverID, rawProjectID string) []agentproto.Session {
	return h.a.scheduledTasks().DestinationSessionsForProject(serverID, rawProjectID)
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
func (h *settingsHost) CLIRuntimeBinarySnapshotForServer(serverID, driver string) settingsui.CLIRuntimeBinarySnapshot {
	sid := normalizeServerID(serverID)
	a := h.a
	switch driver {
	case agentproto.EngineCodex:
		if sid == localServerID {
			return settingsui.CLIRuntimeBinarySnapshot{
				State:   a.currentCodexBinaryState(),
				ReqBusy: a.agent.binCodex.binaryReqBusy,
				Loading: a.agent.binCodex.binaryLoading,
			}
		}
		if r := a.remoteDeviceSettings(sid); r != nil {
			st := r.codexAgyBins.codexBinary
			if st.Driver == "" {
				st.Driver = agentproto.EngineCodex
				st.Phase = agentproto.BinaryPhaseIdle
			}
			return settingsui.CLIRuntimeBinarySnapshot{
				State:   st,
				ReqBusy: r.codexAgyBins.codexBinaryBusy,
				Loading: r.codexAgyBins.codexBinaryLoading,
			}
		}
	case agentproto.EngineAntigravity:
		if sid == localServerID {
			return settingsui.CLIRuntimeBinarySnapshot{
				State:   a.currentAntigravityBinaryState(),
				ReqBusy: a.agent.binExtA.agyBinaryReqBusy,
				Loading: a.agent.binExtA.agyBinaryLoading,
			}
		}
		if r := a.remoteDeviceSettings(sid); r != nil {
			st := r.codexAgyBins.agyBinary
			if st.Driver == "" {
				st.Driver = agentproto.EngineAntigravity
				st.Phase = agentproto.BinaryPhaseIdle
			}
			return settingsui.CLIRuntimeBinarySnapshot{
				State:   st,
				ReqBusy: r.codexAgyBins.agyBinaryBusy,
				Loading: r.codexAgyBins.agyBinaryLoading,
			}
		}
	default:
		if sid == localServerID {
			a.gwMgr().EnsureExtCLIMaps()
			return settingsui.CLIRuntimeBinarySnapshot{
				State:   a.gwMgr().CurrentExternalCLIBinaryState(driver),
				ReqBusy: a.agent.binExtB.ExtBinaryReqBusy[driver],
				Loading: a.agent.binExtA.extBinaryLoading,
			}
		}
		if r := a.remoteDeviceSettings(sid); r != nil {
			st := r.extKongBins.extCLIs[driver]
			if st.Driver == "" {
				st.Driver = driver
				st.Phase = agentproto.BinaryPhaseIdle
			}
			return settingsui.CLIRuntimeBinarySnapshot{
				State:   st,
				ReqBusy: r.extKongBins.extCLIBusy[driver],
				Loading: r.extKongBins.extCLILoading,
			}
		}
	}
	return settingsui.CLIRuntimeBinarySnapshot{
		State: agentproto.ProviderBinaryState{Driver: driver, Phase: agentproto.BinaryPhaseIdle},
	}
}
func (h *settingsHost) CLIRuntimeAccountHintsForServer(tx locales.Messages, serverID string) settingsui.CLIRuntimeAccountHints {
	a := h.a
	sid := normalizeServerID(serverID)
	var out settingsui.CLIRuntimeAccountHints
	if cst, ok := a.claudeStatusForServer(sid); ok {
		if cst.AuthStatus == agentproto.ClaudeAuthStatusAuthenticated {
			out.ClaudeHint = strings.TrimSpace(cst.Account.AccountLabel)
			if out.ClaudeHint == "" {
				out.ClaudeHint = tx.ClaudeAccountStatusSignedIn()
			}
		}
		out.ClaudeAllowManage = strings.TrimSpace(cst.Config.ConfigDir) != "" ||
			len(cst.Config.Env) > 0 ||
			len(cst.Config.Instances) > 1
	}
	if ast, ok := a.antigravityStatusForServer(sid); ok {
		if ast.Account.SignedIn {
			out.AgyHint = strings.TrimSpace(ast.Account.AccountLabel)
			if out.AgyHint == "" {
				out.AgyHint = tx.ServerSignedIn()
			}
		}
		out.AgyAllowManage = ast.AuthConfig.HasAPIKey || strings.TrimSpace(ast.AuthConfig.GCPProject) != ""
	}
	return out
}
func (h *settingsHost) CLIRuntimeUpdatePolicyForServer(serverID string) (string, float64) {
	sid := normalizeServerID(serverID)
	policyVal := h.a.prefs.Integrations.RuntimeUpdatePolicy
	intervalVal := h.a.prefs.Integrations.RuntimeCheckIntervalHours
	if sid != localServerID {
		if r := h.a.remoteDeviceSettings(sid); r != nil {
			if r.codexAgyBins.codexBinary.Config.UpdatePolicy != "" {
				policyVal = r.codexAgyBins.codexBinary.Config.UpdatePolicy
			}
			if r.codexAgyBins.codexBinary.Config.CheckIntervalHours > 0 {
				intervalVal = r.codexAgyBins.codexBinary.Config.CheckIntervalHours
			}
		}
	}
	return policyVal, intervalVal
}
func (h *settingsHost) ConfigureRuntimeUpdatePolicyForTargets(policy string, intervalHours float64) {
	h.a.configureRuntimeUpdatePolicyForTargets(policy, intervalHours)
}
func (h *settingsHost) RunTargetBinaryRPC(driver, method string, payload any, timeout time.Duration) {
	h.a.runTargetBinaryRPC(driver, method, payload, timeout)
}

// Extensions / Artideck

func (h *settingsHost) ExtensionCatalogSnapshot() settingsui.ExtensionCatalogSnapshot {
	a := h.a
	previewSID := a.settingsPreviewServerID()
	snap := settingsui.ExtensionCatalogSnapshot{PreviewSID: previewSID}
	if previewSID == localServerID {
		extSnap := a.subsystems.extUI.CatalogSnapshot()
		snap.Catalog = extSnap.Catalog
		snap.Installed = extSnap.Installed
		snap.BusyID = extSnap.BusyID
		snap.BusyAction = extSnap.BusyAction
		snap.ErrPluginID = extSnap.ErrPluginID
		snap.ErrText = extSnap.ErrText
		snap.DoctorPluginID = extSnap.DoctorPluginID
		snap.DoctorChecks = extSnap.DoctorChecks
	} else if r := a.remoteDeviceSettings(previewSID); r != nil {
		snap.Catalog = r.extCatalogState.extCatalog
		snap.Installed = r.extCatalogState.extensions
		snap.BusyID = r.extCatalogState.extBusyID
		snap.BusyAction = r.extCatalogState.extBusyAction
		snap.ErrPluginID = r.extCatalogState.extErrID
		snap.ErrText = r.extCatalogState.extErrText
		snap.DoctorPluginID = r.extCatalogState.extDoctorPluginID
		snap.DoctorChecks = r.extCatalogState.extDoctorChecks
	}
	if len(snap.Catalog) == 0 {
		snap.Catalog = kongrpc.BuiltInExtensionCatalog()
	}
	return snap
}
func (h *settingsHost) RunTargetExtensionAction(pluginID, action string, timeout time.Duration, method string, payload any) {
	h.a.runTargetExtensionRPC(pluginID, action, timeout, func(ctx context.Context, cli nodeCallClient) (func(), error) {
		_, err := cli.Call(ctx, method, payload, nil)
		return nil, err
	})
}
func (h *settingsHost) RunTargetExtensionDoctor(serverID, pluginID string) {
	targetSID := normalizeServerID(serverID)
	h.a.runTargetExtensionRPC(pluginID, "doctor", 10*time.Second, func(ctx context.Context, cli nodeCallClient) (func(), error) {
		var out kongrpc.PluginDoctorOutput
		_, err := cli.Call(ctx, "plugin.doctor", kongrpc.PluginDoctorInput{ID: pluginID}, &out)
		if err != nil {
			return nil, err
		}
		return func() {
			if targetSID == localServerID {
				h.a.subsystems.extUI.SetDoctorResult(pluginID, out.Healthy, out.Checks)
			} else if r := h.a.remoteDeviceSettings(targetSID); r != nil {
				r.extCatalogState.extDoctorPluginID = pluginID
				r.extCatalogState.extDoctorHealthy = out.Healthy
				r.extCatalogState.extDoctorChecks = out.Checks
			}
		}, nil
	})
}
func (h *settingsHost) ConfigureTargetExtensionSetting(pluginID, key, value string) {
	h.a.subsystems.extUI.ConfigureTargetSetting(pluginID, key, value)
}

func (h *settingsHost) NotificationPermission() (string, string, error) {
	return h.a.shell().NotificationPermission()
}
func (h *settingsHost) RunNotificationPermissionAction(c *ui.Context) {
	h.a.shell().RunNotificationPermissionAction(c)
}
func (h *settingsHost) NotificationPreferencesChanged() {
	h.a.shell().NotificationPreferencesChanged()
}
func (h *settingsHost) PreviewNotificationSound(c *ui.Context, n *prefs.NotificationPreferences, name string) {
	h.a.shell().PreviewNotificationSoundWith(c, n, name)
}
func (h *settingsHost) SetNotificationPositionPreview(pos int, previewTitle, label string) {
	h.a.shell().SetNotificationPositionPreview(pos, previewTitle, label)
}
func (h *settingsHost) RenderNotificationStatusGlyph(c *ui.Context, p kit.Palette, statusName string) {
	kit.NotificationStatusGlyph(c, p, statusName)
}

func (h *settingsHost) EnsureArchivedSessionsLoadedAsync(serverID string) {
	h.a.gwMgr().EnsureArchivedSessionsLoadedAsync(serverID)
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
	return kit.ProjectDisplayName(tx, proj)
}
func (h *settingsHost) ServerLabel(serverID string) string           { return h.a.gwMgr().ServerLabel(serverID) }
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
	kit.RenderProjectMonogram(c, kit.ProjectMonogramOpts{
		Dark: opts.Dark, P: opts.Palette, Name: opts.Name, Size: opts.Size, Radius: opts.Radius, FontSize: opts.FontSize,
	})
}
func (h *settingsHost) UnarchiveSessions(ids []string) { h.a.agentUnarchiveSessions(ids) }
func (h *settingsHost) OpenArchivedSession(sessionID string, afterDone func()) {
	h.a.agentUnarchiveSessionWithDone(sessionID, afterDone)
}
func (h *settingsHost) SessionNeedsOrphanWorktreeConfirm(sessionID string) bool {
	return h.a.worktreeUI().SessionNeedsOrphanConfirm(sessionID)
}
func (h *settingsHost) RequestDeleteSessionWithWorktreeCheck(sessionID string) {
	h.a.worktreeUI().RequestDeleteWithCheck(sessionID)
}
func (h *settingsHost) DeleteSessions(ids []string) { h.a.agentDeleteSessions(ids) }

func (h *settingsHost) HasControlBackendFor(serverID string) bool {
	return h.a.gwMgr().HasControlBackendFor(serverID)
}
func (h *settingsHost) ServerGenFor(serverID string) uint64 {
	return h.a.gwMgr().ServerGenFor(serverID)
}
func (h *settingsHost) ProjectsOnServer(serverID string) []agentproto.Project {
	return h.a.scheduledTasks().ProjectsOnServer(serverID)
}
func (h *settingsHost) SelectedProjectID() string { return h.a.agent.sidebarSearch.SelectedProjectID }
func (h *settingsHost) ProviderListExternalThreads(agent, projectID string, onLoaded func([]agentproto.ExternalThreadCandidate, error)) {
	agentchat.ListExternalThreads(h.a.externalThreadsHost(), agent, projectID, onLoaded)
}
func (h *settingsHost) IsSyncExternalThreadsActive(projectID string) bool {
	return h.a.agentPendingOpActive(nil, agentPendingOpKey(agentPendingSync, projectID))
}
func (h *settingsHost) ProviderSyncExternalThreads(agent, projectID string, threadIDs []string, onDone func(int, error)) {
	agentchat.SyncExternalThreads(h.a.externalThreadsHost(), agent, projectID, threadIDs, onDone)
}

func (h *settingsHost) GatewayKey() any         { return h.a.gateway() }
func (h *settingsHost) RunServerMain(fn func()) { h.a.gwMgr().RunServerMain(fn) }
func (h *settingsHost) CallResourceProtection(ctx context.Context, host, method string, params, result any) error {
	_, err := h.a.gwMgr().CallServerNode(ctx, host, method, params, result)
	return err
}
func (h *settingsHost) AllSessionsIndex() ([]agentproto.Session, []agentproto.Session) {
	return h.a.agent.index.Sessions, h.a.agent.index.ArchivedSessions
}

func (h *settingsHost) MonoFontFamily() string                  { return h.a.monoFontFamily() }
func (h *settingsHost) AgentUserProjects() []agentproto.Project { return h.a.agentUserProjects() }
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
	h.a.worktreeUI().FetchSettingsForServer(serverID, nil)
}
func (h *settingsHost) HasWorktreeSettingsSaveHook() bool {
	hooks := h.a.agent.wtPrefsA.ActionHooks
	return hooks != nil && hooks.OnSettingsSaved != nil
}
func (h *settingsHost) RunWorktreeCleanupNow(serverID, projectID string, onReport func(agentproto.WorktreeCleanupReport)) {
	a := h.a
	target := strings.TrimSpace(serverID)
	if target == "" {
		target = localServerID
	}
	_, rawPID := splitServerEntityID(strings.TrimSpace(projectID))
	if a.agent.wtPrefsA.ActionHooks != nil && a.agent.wtPrefsA.ActionHooks.OnRunCleanupNow != nil {
		rep := a.agent.wtPrefsA.ActionHooks.OnRunCleanupNow(rawPID)
		if onReport != nil {
			onReport(rep)
		}
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var rep agentproto.WorktreeCleanupReport
		_, _, err := a.gwMgr().CallAgentRPCWithGeneration(ctx, target, "worktree.cleanup.run", map[string]any{
			"project_id": rawPID,
		}, &rep)
		mygo.RunOnMain(func() {
			if err != nil {
				a.settings.Worktrees.CleanupBusy = false
				a.shell().QueueErrorToast(err)
			} else if onReport != nil {
				onReport(rep)
			}
			a.invalidateAllWindows()
		})
	}()
}
