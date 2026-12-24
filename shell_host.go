package main

import (
	"context"
	"kong/internal/client/gateway"
	chat "kong/internal/ui/chat"
	sidebarui "kong/internal/ui/chat/sidebar"
	"log"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	mobileclient "kong/internal/client/mobile"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	mediaui "kong/internal/ui/chat/media"
	"kong/internal/ui/kit"
	settingsui "kong/internal/ui/settings"
	shellui "kong/internal/ui/shell"
	shortcutsui "kong/internal/ui/shortcuts"
	"kong/internal/windowchrome"
	"kong/locales"
)

// DefaultFeedbackURL and DefaultFeedbackToken may be overridden at build time
// via -ldflags "-X main.DefaultFeedbackURL=https://<worker>.workers.dev" or at
// runtime via KONG_FEEDBACK_URL / KONG_FEEDBACK_TOKEN.
var (
	DefaultFeedbackURL   = "https://kong-feedback.518888.best"
	DefaultFeedbackToken = ""
)

func (a *app) isMainSurfaceHidden(c *ui.Context) bool {
	return a.backgrounded || a.winLifecycle.windowMinimized || c.WindowHidden()
}

func (a *app) pixelFluidEnv(c *ui.Context, disableMotion bool) kit.PixelFluidEnv {
	var safeTop float32
	if c != nil && !a.wsCtrl().IsDesktopPlatform() {
		safeTop = a.viewport.SafeTop
	}
	return kit.PixelFluidEnv{
		SeedOverride:  a.chatCtrl().State.CosmosSeedOverride,
		Motion:        kit.MotionMode(a.motion),
		Desktop:       a.wsCtrl().IsDesktopPlatform(),
		GlassMaterial: a.material == 0,
		SafeTop:       safeTop,
		DisableMotion: disableMotion,
	}
}

func (a *app) shell() *shellui.Controller {
	if a.subsystems.shell == nil {
		a.subsystems.shell = shellui.New(&shellHost{a: a})
	}
	return a.subsystems.shell
}

func (a *app) shellOverlayFrame(t *ui.Theme, p kit.Palette, m kit.UIMetrics, h float32, bar ui.TitleBar) shellui.OverlayFrame {
	return shellui.OverlayFrame{
		Theme:    t,
		Palette:  p,
		Metrics:  m,
		BarH:     h,
		TitleBar: bar,
	}
}

type shellHost struct {
	a *app
}

func (h *shellHost) Prefs() *prefs.Preferences               { return &h.a.prefs }
func (h *shellHost) Messages(c *ui.Context) locales.Messages { return h.a.tx(c) }
func (h *shellHost) EffectiveLocale(c *ui.Context) string    { return h.a.effectiveLocale(c) }
func (h *shellHost) IsDesktopPlatform() bool                 { return h.a.wsCtrl().IsDesktopPlatform() }
func (h *shellHost) UseTouchUI(c *ui.Context) bool           { return h.a.wsCtrl().UseTouchUI(c) }
func (h *shellHost) TouchControlSize(c *ui.Context, b float32) float32 {
	return h.a.wsCtrl().TouchControlSize(c, b)
}
func (h *shellHost) TouchHapticLight(c *ui.Context)            { h.a.wsCtrl().TouchHapticLight(c) }
func (h *shellHost) TouchHapticMedium(c *ui.Context)           { h.a.wsCtrl().TouchHapticMedium(c) }
func (h *shellHost) TouchHapticSelection(c *ui.Context)        { h.a.wsCtrl().TouchHapticSelection(c) }
func (h *shellHost) GestureNavAnim(c *ui.Context) ui.Animation { return h.a.wsCtrl().GestureNavAnim(c) }
func (h *shellHost) GestureSheetAnim(c *ui.Context) ui.Animation {
	return h.a.wsCtrl().GestureSheetAnim(c)
}
func (h *shellHost) Viewport() kit.ViewportProfile { return h.a.viewport }
func (h *shellHost) UpdateViewportProfile(c *ui.Context) kit.ViewportProfile {
	return h.a.wsCtrl().UpdateViewportProfile(c)
}
func (h *shellHost) EffectiveSidebarWidth(winW float32) float32 {
	return h.a.wsCtrl().EffectiveSidebarWidth(winW)
}

func (h *shellHost) MaterialPtr() *int                      { return &h.a.material }
func (h *shellHost) MotionPtr() *int                        { return &h.a.motion }
func (h *shellHost) MotionSegPtr() *int                     { return &h.a.motionSeg }
func (h *shellHost) MotionDisabled(c *ui.Context) bool      { return h.a.agentMotionDisabled(c) }
func (h *shellHost) IsMainSurfaceHidden(c *ui.Context) bool { return h.a.isMainSurfaceHidden(c) }
func (h *shellHost) IsBackgrounded() bool                   { return h.a.backgrounded }
func (h *shellHost) MainWindowFullScreen() bool             { return h.a.winLifecycle.fullScreen }
func (h *shellHost) IsCanary() bool                         { return h.a.subsystems.launchOpts.Canary }
func (h *shellHost) RuntimeReady() bool                     { return h.a.winLifecycle.runtimeReady }
func (h *shellHost) PersistSettings() bool                  { return h.a.persistSettings }
func (h *shellHost) DefaultTitleBarHeight() float32         { return defaultTitleBarHeight }

func (h *shellHost) ToggleMainWindowFullScreen() {
	if h.a.win != nil && !h.a.win.IsDestroyed() {
		if h.a.shortcuts().WindowSupportsFullScreen(h.a.win) {
			h.a.win.ToggleFullScreen()
		}
		return
	}
	h.a.winLifecycle.fullScreen = !h.a.winLifecycle.fullScreen
	h.a.refreshMain()
}

func (h *shellHost) PreferencesChanged()           { h.a.preferencesChanged() }
func (h *shellHost) SetLanguage(lang string)       { h.a.setLanguage(lang) }
func (h *shellHost) RefreshMain()                  { h.a.refreshMain() }
func (h *shellHost) OpenMainWindow()               { h.a.wsCtrl().OpenMainWindow() }
func (h *shellHost) CloseQuickPalette()            { h.a.sidebarUI().CloseQuickPalette() }
func (h *shellHost) MarkVisibleActiveSessionRead() { h.a.chatCtrl().MarkVisibleActiveSessionRead() }
func (h *shellHost) BindActivePaneToSession(sessionID string) {
	h.a.chatCtrl().BindActivePaneToSession(sessionID)
}

func (h *shellHost) InvalidateSettingsWindow() {
	if h.a.winLifecycle.settingsWin != nil {
		h.a.winLifecycle.settingsWin.Invalidate()
	}
}

func (h *shellHost) SyncScreensaverMenus(open bool) {
	h.a.shortcuts().SetNativeMenuChecked("screensaver", open)
	h.a.shell().SyncTrayMenu()
}

func (h *shellHost) LanguageSelectOptions(tx locales.Messages) []kit.SelectOption {
	return settingsui.LanguageSelectOptions(tx)
}

func (h *shellHost) RenderAppearanceChoice(c *ui.Context, spec shellui.AppearanceChoiceSpec) {
	h.a.settings.AppearanceChoice(c, spec.Palette, settingsui.AppearanceChoiceOpts{
		Key:           spec.Key,
		Label:         spec.Label,
		Selected:      spec.Selected,
		Action:        spec.OnSelect,
		PreviewHeight: spec.PreviewHeight,
		Body: func() {
			h.a.settings.AppearancePreview(c, spec.SchemeIdx, false)
		},
	})
}

func (h *shellHost) ThemePaletteNoPreview(dark bool, base kit.Palette) kit.Palette {
	return h.a.themePaletteWithPreview(dark, base, false)
}
func (h *shellHost) ReinstallApplicationMenu() { mygo.App.SetMenu(h.a.applicationMenu()) }
func (h *shellHost) ClearAppIconErrors() {
	h.a.clearSettingsError(errCreateTrayIcon, errSetTrayIcon, errSetDockIcon)
}
func (h *shellHost) SetAppIconError(kind string, e error) {
	h.a.setSettingsError(settingsErrKind(kind), e)
}
func (h *shellHost) SparkIcon() kit.IconRef   { return agentSparkIcon }
func (h *shellHost) FolderIcon() kit.IconRef  { return agentFolderIcon }
func (h *shellHost) ForwardIcon() kit.IconRef { return navForwardIcon }

func (h *shellHost) BootstrapOnboardingDismissed() (bool, bool) {
	h.a.gw.Mu.RLock()
	store := h.a.gw.BootstrapStore
	h.a.gw.Mu.RUnlock()
	if store == nil {
		return false, false
	}
	return store.OnboardingDismissed() || len(store.List()) > 0, true
}

func (h *shellHost) SetBootstrapOnboardingDismissed(v bool) {
	h.a.gw.Mu.RLock()
	store := h.a.gw.BootstrapStore
	h.a.gw.Mu.RUnlock()
	if store != nil {
		_ = store.SetOnboardingDismissed(v)
	}
}

func (h *shellHost) IsReleaseBuild() bool {
	return h.a.creation.CurrentBundleMeta().ReleaseBuild
}

func (h *shellHost) PushLocalOnboardingCompletedAsync() {
	if h.a == nil || !h.a.wsCtrl().IsDesktopPlatform() {
		return
	}
	if nc, ok := h.a.gwMgr().NodeConfigFor(localServerID); ok && nc.OnboardingCompleted {
		return
	}
	h.a.profileSync().MutateNodeConfigAsync(localServerID, func(nc *kongproto.NodeConfig) {
		nc.OnboardingCompleted = true
	}, nil, false, nil)
}

func (h *shellHost) ReadyEnvStatus() shellui.ReadyEnvSnapshot {
	ps := &h.a.chatCtrl().State.ProviderStat
	snap := shellui.ReadyEnvSnapshot{
		DaemonLoaded:    ps.DaemonLoaded,
		AgyLoaded:       ps.AntigravityLoaded,
		ServerConnected: h.a.server.Connected,
	}
	if ps.DaemonLoaded {
		switch {
		case ps.Daemon.CodexPath == "":
			snap.CodexState = "missing"
		case ps.Daemon.Account.RequiresOpenaiAuth && !ps.Daemon.Account.SignedIn:
			snap.CodexState = "auth_needed"
		default:
			snap.CodexState = "ready"
		}
	}
	if ps.AntigravityLoaded && ps.Antigravity.Installed {
		if ps.Antigravity.Account.SignedIn {
			snap.AgyState = "ready"
		} else {
			snap.AgyState = "auth_needed"
		}
	}
	return snap
}

func (h *shellHost) ReadyProject(tx locales.Messages) shellui.ReadyProjectSnapshot {
	count := len(h.a.chatCtrl().State.Index.Projects)
	if count == 0 {
		return shellui.ReadyProjectSnapshot{}
	}
	proj, ok := h.a.chatCtrl().AgentFindProject(h.a.chatCtrl().State.SidebarSearch.SelectedProjectID)
	if !ok {
		proj = h.a.chatCtrl().State.Index.Projects[0]
	}
	return shellui.ReadyProjectSnapshot{
		Count:    count,
		Name:     kit.ProjectDisplayName(tx, proj),
		RootPath: proj.RootPath,
	}
}

func (h *shellHost) MobileReadyStatus() shellui.MobileReadySnapshot {
	connectedCount := len(h.a.gwMgr().RemoteHostsSnapshot())
	if h.a.server.Connected && connectedCount == 0 {
		connectedCount = 1
	}
	h.a.gw.Mu.RLock()
	gwStore := h.a.gw.BootstrapStore
	h.a.gw.Mu.RUnlock()
	if gwStore != nil {
		if n := len(gwStore.List()); n > connectedCount {
			connectedCount = n
		}
	}
	return shellui.MobileReadySnapshot{ConnectedCount: connectedCount}
}

func (h *shellHost) OpenMobileQRScanner() { h.a.openMobileQRScanner() }
func (h *shellHost) JoinWithLink(text string) {
	h.a.subsystems.devices.JoinWithLink(text)
}
func (h *shellHost) RenderDevicesConnect(c *ui.Context, p kit.Palette) {
	h.a.subsystems.devices.RenderConnectPanel(c, p)
}
func (h *shellHost) OpenProjectPicker(targetBlockID string) {
	h.a.chatCtrl().AgentOpenProjectPicker(targetBlockID)
}

func (h *shellHost) primaryOnboardingBlockID() string {
	if wl := h.a.wsCtrl().EnsureLayout(); wl != nil {
		if win := wl.ActiveWindow(); win != nil {
			if blk := h.a.chatCtrl().PrimaryChatBlockInWindow(win); blk != nil {
				return blk.ID
			}
		}
	}
	return ""
}

func (h *shellHost) AddProjectFromDir(dirPath string) {
	h.a.chatCtrl().AgentAddProject(filepath.Base(dirPath), dirPath, h.primaryOnboardingBlockID())
}

func (h *shellHost) OpenProjectPickerWithDone(onDone func()) {
	h.a.chatCtrl().AgentOpenProjectPickerWithDone(h.primaryOnboardingBlockID(), onDone)
}

func (h *shellHost) ShortcutDisplayFor(id string) string {
	return h.a.shortcutDisplayFor(id)
}

func (h *shellHost) ShortcutBindingFor(id string) (ui.Modifiers, ui.Key, bool) {
	return shortcutsui.Parse(shortcutsui.Key(h.a.prefs.Shortcuts, id))
}

func (h *shellHost) ScreensaverSessionSummary() shellui.ScreensaverSummary {
	var runningCount, pendingTotal int
	var firstPendingID, fallbackPendingID string
	for _, sess := range h.a.chatCtrl().State.Index.Sessions {
		if sess.HasActiveWork() {
			runningCount++
		}
		pc := sess.PendingCount
		if sv := h.a.chatCtrl().State.Sessions[sess.ID]; sv != nil && len(sv.PendingRequests) > pc {
			pc = len(sv.PendingRequests)
		}
		if pc > 0 {
			pendingTotal += pc
			if firstPendingID == "" && sess.HasActiveWork() {
				firstPendingID = sess.ID
			}
			if fallbackPendingID == "" {
				fallbackPendingID = sess.ID
			}
		}
	}
	if firstPendingID == "" {
		firstPendingID = fallbackPendingID
	}
	return shellui.ScreensaverSummary{
		RunningCount:          runningCount,
		PendingTotal:          pendingTotal,
		FirstPendingSessionID: firstPendingID,
	}
}

func (h *shellHost) EnsureWindowChrome() windowchrome.Service { return h.a.ensureWindowChrome() }

func (a *app) ensureWindowChrome() windowchrome.Service {
	if a.winLifecycle.windowChrome == nil {
		chrome, err := windowchrome.NewService()
		if err != nil {
			log.Printf("Initialize native window chrome: %v", err)
			return nil
		}
		a.winLifecycle.windowChrome = chrome
	}
	return a.winLifecycle.windowChrome
}
func (h *shellHost) MainWindow() *mygo.Window     { return h.a.win }
func (h *shellHost) SettingsWindow() *mygo.Window { return h.a.winLifecycle.settingsWin }
func (h *shellHost) AuxiliaryWindows() []*mygo.Window {
	return []*mygo.Window{h.a.winLifecycle.settingsWin, h.a.settings.ThemeEditor.Editor}
}

func (h *shellHost) AllowQuit() bool { return h.a.allowQuit }
func (h *shellHost) AllowQuitBeforeRelaunch() {
	h.a.allowQuit = true
	h.a.releaseSingleInstance()
}
func (h *shellHost) UnhideForSettings() {
	h.a.backgrounded = false
	h.a.shell().UpdateDockVisibility()
}
func (h *shellHost) OpenSettings()              { h.a.openSettings() }
func (h *shellHost) InvalidateAllWindows()      { h.a.invalidateAllWindows() }
func (h *shellHost) RunOnMain(fn func())        { h.a.agentRunOnMain(fn) }
func (h *shellHost) RunHubUIUpdate(fn func())   { h.a.gwMgr().RunHubUIUpdate(fn) }
func (h *shellHost) PaperclipIcon() kit.IconRef { return agentPaperclipIcon }
func (h *shellHost) DefaultAppVersion() string  { return kongproto.Version }
func (h *shellHost) CoreBuildID() string        { return CoreBuildID }
func (h *shellHost) ServerDomain() string       { return strings.TrimSpace(KongServerDomainSHA256) }
func (h *shellHost) CurrentLocale() string      { return h.a.currentLocale() }
func (h *shellHost) ShortcutMenuAccelerator(id string) string {
	return h.a.shortcuts().MenuAccelerator(id)
}
func (h *shellHost) FlushComposerDraftsNow() {
	h.a.chatCtrl().FlushComposerDraftsSync(1500 * time.Millisecond)
}
func (h *shellHost) OnPowerResumeCLICheck() { h.a.settingsCtrl().AutoCheckCLIRuntimesAsync() }
func (h *shellHost) UIFontFamily() string   { return h.a.uiFontFamily() }
func (h *shellHost) MonoFontFamily() string { return h.a.monoFontFamily() }

func (h *shellHost) SessionNotifyTarget(sessionID string) (string, bool) {
	sess, ok := h.a.chatCtrl().AgentFindSession(sessionID)
	// Unmoved bot sessions stay in the background; only the bot's messages notify (bot_notices.go).
	if !ok || sess.IsHiddenChild() || sess.IsHiddenBotSession() {
		return "", false
	}
	// The members of a hive wake each other all the time; the hive's own row
	// and title say who is at work.
	if _, _, inHive := h.a.rooms().ForSession(sessionID); inHive {
		return "", false
	}
	body := strings.TrimSpace(agentproto.CleanSubagentResultPreview(chat.AgentSessionTitleText(sess.Title), 0))
	if body == "" {
		if project, ok := h.a.chatCtrl().AgentFindProject(sess.ProjectID); ok {
			body = strings.TrimSpace(project.Name)
		}
	}
	return body, true
}

func (h *shellHost) UnreadBotCount() int {
	if !h.a.wsCtrl().IsDesktopPlatform() {
		return 0
	}
	return h.a.bots().Roster().Unread()
}

func (h *shellHost) NotificationPositionLabel(tx locales.Messages, pos int) string {
	return settingsui.NotificationPositionLabel(tx, pos)
}

func (h *shellHost) FormatAppError(err error) string {
	return h.a.gwMgr().FormatAppError(err)
}

func (h *shellHost) FeedbackEndpointDefaults() (string, string) {
	return DefaultFeedbackURL, DefaultFeedbackToken
}

func (h *shellHost) ActiveProjectRedactions() []shellui.ProjectRedaction {
	var projects []shellui.ProjectRedaction
	for _, p := range h.a.chatCtrl().State.Index.Projects {
		if strings.TrimSpace(p.RootPath) != "" {
			projects = append(projects, shellui.ProjectRedaction{ID: p.ID, RootPath: p.RootPath})
		}
	}
	return projects
}

// canAddDevice reports whether this computer's server can make a code for
// Add device.
func (a *app) canAddDevice() bool {
	if a == nil || !a.wsCtrl().IsDesktopPlatform() || !a.server.Connected || !a.server.Status.Running || a.server.Connecting || a.server.Ops.Busy || a.server.Ops.Stopping {
		return false
	}
	n := a.server.Status.Network
	return len(n.TailscaleAddresses) > 0 || len(n.P2PAddresses) > 0 || strings.TrimSpace(n.Address) != ""
}

func (a *app) showDevicesSettings() {
	a.settings.Navigate(settingsui.CategoryIndex("devices"))
	a.auxScrolls.serverScroll.ScrollTo(0, 0, ui.Animation{})
	a.backgrounded = false
	a.shell().UpdateDockVisibility()
	a.openSettings()
	a.subsystems.devices.DiscoverRemoteHostsAsync()
}

func (h *shellHost) TrayServerSnapshot() shellui.TrayServerSnapshot {
	a := h.a
	transition := ""
	switch {
	case a.server.Ops.Stopping:
		transition = "stopping"
	case a.server.Connecting:
		transition = "connecting"
	case a.server.Ops.Busy:
		transition = "busy"
	}
	return shellui.TrayServerSnapshot{
		Connected:      a.server.Connected,
		Running:        a.server.Status.Running,
		CanAddDevice:   a.canAddDevice(),
		UpdatePending:  a.shell().ServerUpdate.UpdatePending,
		Transition:     transition,
		IsLocalUnix:    a.gwMgr().CanOpenInLocalHostShell(localServerID),
		Version:        a.server.Status.Version,
		PID:            a.server.Status.PID,
		StartedAt:      a.server.Status.StartedAt,
		SocketPath:     a.server.Status.SocketPath,
		Endpoint:       a.server.Status.Endpoint,
		NetworkAddress: a.server.Status.Network.Address,
		StateDir:       a.server.Cfg.StateDir,
		LastError:      a.server.LastErr,
	}
}

func (h *shellHost) LaunchEnv() shellui.LaunchEnvSnapshot {
	return shellui.LaunchEnvSnapshot{
		Slot:               h.a.subsystems.launchOpts.Slot,
		BootFallbackReason: h.a.subsystems.launchOpts.BootFallbackReason,
	}
}

func (h *shellHost) RenderEnv() shellui.RenderEnvSnapshot {
	return shellui.RenderEnvSnapshot{
		AppliedVibrancy: string(h.a.winLifecycle.appliedVibrancy),
		FullScreen:      h.a.winLifecycle.fullScreen,
		WindowMinimized: h.a.winLifecycle.windowMinimized,
	}
}

func (h *shellHost) ServerStateDir() string { return h.a.server.Cfg.StateDir }
func (h *shellHost) RecoverAfterUIUpdateDrop(dropped uint64) {
	h.a.gwMgr().RecoverAfterUIUpdateDrop(dropped)
}
func (h *shellHost) ShowDevicesSettings()  { h.a.showDevicesSettings() }
func (h *shellHost) OpenAddDevice()        { h.a.subsystems.devices.OpenAddDevice("") }
func (h *shellHost) ConnectServerAsync()   { h.a.gwMgr().ConnectServerAsync() }
func (h *shellHost) ConfirmStopServer()    { h.a.gwMgr().ConfirmStopServer() }
func (h *shellHost) ConfirmRestartServer() { h.a.gwMgr().ConfirmRestartServer() }
func (h *shellHost) ServerUpdateSnapshot() shellui.ServerUpdateSnapshot {
	s := &h.a.server
	return shellui.ServerUpdateSnapshot{
		Connected:     s.Connected,
		Connecting:    s.Connecting,
		Outdated:      s.Outdated,
		Stopping:      s.Ops.Stopping,
		ActiveTurns:   s.Status.ActiveTurns,
		ScreenViewers: s.Status.ScreenViewers,
		ControlLeases: s.Status.ControlLeases,
		IndexLoaded:   h.a.chatCtrl().State.IndexLoaded,
		ServerDomain:  s.Status.ServerDomain,
	}
}
func (h *shellHost) LocalServerActiveTurns() int { return h.a.gwMgr().LocalServerActiveTurns() }
func (h *shellHost) MarkServerUpdateFailed() {
	s := &h.a.server
	s.LastErrScope = serverErrScopeServer
	s.LastErr = h.a.msg().ServerUpdateFailed()
}
func (h *shellHost) StopServerForUpdate(force bool) {
	if force {
		h.a.gwMgr().RestartServerAsync()
		return
	}
	h.a.server.Ops.RestartRequested = true
	h.a.gwMgr().StopServerAsyncWithForce(false)
}
func (h *shellHost) RefreshServerStatus() { h.a.gwMgr().RefreshServerStatus() }
func (h *shellHost) OpenUsageFromTray() {
	h.a.backgrounded = false
	h.a.shell().UpdateDockVisibility()
	h.a.wsCtrl().OpenMainWindow()
	h.a.usage.OpenModal()
}
func (h *shellHost) OpenSettingsFromTray() {
	h.a.backgrounded = false
	h.a.shell().UpdateDockVisibility()
	h.a.openSettings()
}
func (h *shellHost) QuitFromTray() { h.a.quitFromTray() }
func (h *shellHost) TrayTriageItems(limit int) ([]shellui.TrayTriageItem, int) {
	ranked := h.a.chatCtrl().RankedAttentionSessions()
	total := len(ranked)
	if total == 0 {
		return nil, 0
	}
	if limit > 0 && len(ranked) > limit {
		ranked = ranked[:limit]
	}
	tx := h.Messages(nil)
	out := make([]shellui.TrayTriageItem, 0, len(ranked))
	for _, sess := range ranked {
		prev := h.a.chatCtrl().AgentSessionPreviewInfo(sess.ID)
		statusLabel := prev.StatusTitle
		diffSummary := ""
		if prev.AddedLines > 0 || prev.DeletedLines > 0 {
			diffSummary = tx.DecisionDeckDiffStats(prev.AddedLines, prev.DeletedLines)
		}
		out = append(out, shellui.TrayTriageItem{
			SessionID:          sess.ID,
			Title:              kit.FirstNonEmptyString(chat.AgentSessionTitleText(sess.Title), tx.AgentUntitledSession()),
			StatusKind:         prev.StatusKind,
			StatusLabel:        statusLabel,
			Snippet:            prev.Snippet,
			SnippetMarkdown:    prev.SnippetMarkdown,
			DiffSummary:        diffSummary,
			RequestID:          prev.PendingRequestID,
			RiskLevel:          string(prev.RiskLevel),
			CanQuickApprove:    prev.CanQuickApprove,
			CanRememberRule:    prev.CanRememberRule,
			PendingRulePattern: prev.PendingRulePattern,
			CanRetry:           prev.CanRetry,
			CanSettle:          prev.CanSettle,
		})
	}
	return out, total
}
func (h *shellHost) RenderAgentMarkdown(c *ui.Context, opts shellui.AgentMarkdownOpts) ui.Element {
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
func (h *shellHost) ExecuteTrayTriageAction(act shellui.TrayTriageAction) {
	switch act.Kind {
	case "approve":
		h.a.chatCtrl().AgentQuickRespondPending(sidebarui.QuickRespondRequest{
			SessionID: act.SessionID, RequestID: act.RequestID, Action: "accept",
		})
	case "allow_remember":
		h.a.chatCtrl().AgentQuickRespondPending(sidebarui.QuickRespondRequest{
			SessionID: act.SessionID, RequestID: act.RequestID, Action: "accept",
			RememberForProject: true, RulePattern: act.RulePattern,
		})
	case "deny":
		h.a.chatCtrl().AgentQuickRespondPending(sidebarui.QuickRespondRequest{
			SessionID: act.SessionID, RequestID: act.RequestID, Action: "decline",
		})
	case "retry":
		h.a.chatCtrl().AgentRetrySession(act.SessionID, "", "", "")
	case "settle":
		h.a.chatCtrl().AgentSetSessionSettled(act.SessionID, true)
	case "open":
		h.a.backgrounded = false
		h.a.shell().UpdateDockVisibility()
		h.a.wsCtrl().OpenMainWindow()
		h.a.chatCtrl().BindActivePaneToSession(act.SessionID)
	}
	h.a.shell().SyncTrayMenu()
}
func (h *shellHost) OpenDecisionDeckFromTray() {
	h.a.shell().CloseTrayPanel()
	h.a.backgrounded = false
	h.a.shell().UpdateDockVisibility()
	h.a.wsCtrl().OpenMainWindow()
	h.a.sidebarUI().OpenDecisionDeck()
	h.a.invalidateAllWindows()
}
func (h *shellHost) ResidentRemoteDesktops() []shellui.TrayRemoteDesktopItem {
	src := h.a.remoteDesktop().ResidentSessions()
	if len(src) == 0 {
		return nil
	}
	out := make([]shellui.TrayRemoteDesktopItem, len(src))
	for i, s := range src {
		out[i] = shellui.TrayRemoteDesktopItem{
			Key:              s.Key,
			Label:            s.Label,
			Phase:            s.Phase,
			Tier:             s.Tier,
			Controlling:      s.Controlling,
			ReconnectAttempt: s.ReconnectAttempt,
			Active:           s.Active,
			PiP:              s.PiP,
		}
	}
	return out
}
func (h *shellHost) FocusRemoteDesktopSession(key string) {
	h.a.remoteDesktop().FocusSession(key)
	h.a.shell().CloseTrayPanel()
}
func (h *shellHost) ToggleRemoteDesktopPiP(key string) {
	h.a.remoteDesktop().ToggleFloatingPiPForSession(key)
	h.a.shell().CloseTrayPanel()
}
func (h *shellHost) DisconnectRemoteDesktopSession(key string) {
	h.a.remoteDesktop().DisconnectSession(key, true)
	h.a.shell().SyncTrayMenu()
}
func (h *shellHost) ClientDataDirFallback() string { return gateway.ClientDataDir() }
func (h *shellHost) ApplyTheme(c *ui.Context) (*ui.Theme, kit.Palette, kit.UIMetrics) {
	return h.a.applyTheme(c)
}
func (h *shellHost) EffectiveSettingsTargetIsLocal() bool {
	return h.a.settingsCtrl().EffectiveSettingsTarget() == localServerID
}
func (h *shellHost) FakeAgentSessionIDs() []string     { return h.a.fakeAgentSessionIDs() }
func (h *shellHost) ResetFakeAgentSessions()           { h.a.resetFakeAgentSessions() }
func (h *shellHost) ClearFakeEngineComposerOverrides() { h.a.clearFakeEngineComposerOverrides() }
func (h *shellHost) RefreshFakeProviderStatusAsync() {
	h.a.chatCtrl().RefreshFakeProviderStatusForServerAsync(localServerID)
}
func (h *shellHost) FakeAgentSandboxFlag() *bool {
	return &h.a.prefs.Developer.FakeAgentSandbox
}
func (h *shellHost) CaptureDiagnosticAppSnapshot() shellui.DiagnosticAppSnapshot {
	return h.a.captureDiagnosticSnapshot()
}
func (h *shellHost) SetDiagnosticsExportError(err error) {
	h.a.setSettingsError(errExportDiagnostics, err)
}
func (h *shellHost) ClearDiagnosticsExportError() {
	h.a.clearSettingsError(errExportDiagnostics)
}

func (h *shellHost) ExportMobileCapture(ctx context.Context, kind string) (string, error) {
	svc := h.a.mobileRuntime().EnsureKeepAliveBackend()
	if svc == nil {
		return "", nil
	}
	// Request Photos read access just-in-time on this explicit user action so
	// full-res OS screenshots and ReplayKit screen recordings can be auto-imported.
	_ = ensureMobilePhotosPermission(ctx)
	return svc.ExportRecentCapture(ctx, kind)
}

func (h *shellHost) OpenFeedbackImagePreview(req shellui.FeedbackPreviewRequest) {
	h.a.media().OpenImagePreview(mediaui.ImagePreviewOpenOpts{
		Label:            req.AttName,
		Src:              req.Src,
		Width:            req.Width,
		Height:           req.Height,
		Size:             req.Size,
		GIFData:          req.GIFData,
		EditTarget:       &mediaui.EditTarget{FeedbackAttID: req.AttID},
		InSettingsWindow: req.InSettingsWindow,
	})
}

func (h *shellHost) OpenFeedbackEditor(attID string) {
	h.a.media().OpenEditorForFeedbackAttachment(attID)
}

func (h *shellHost) HasOpenMediaModal() bool {
	return h.a.media().HasOpenModal()
}

func (h *shellHost) ConfigureAdaptiveDialog(c *ui.Context, backdrop, panel ui.Element, maxW float32) (bool, float32) {
	return h.a.wsCtrl().ConfigureAdaptiveDialog(c, backdrop, panel, maxW)
}

func (h *shellHost) StyleAdaptiveDialogPanel(c *ui.Context, panel ui.Element, opts shellui.AdaptiveDialogPanelOpts) {
	h.a.wsCtrl().StyleAdaptiveDialogPanel(c, panel, kit.AdaptiveDialogPanelOpts{
		Sheet:         opts.Sheet,
		BorderColor:   opts.BorderColor,
		DesktopRadius: opts.DesktopRadius,
		TopPad:        opts.TopPad,
		HorizPad:      opts.HorizPad,
		BottomPad:     opts.BottomPad,
	})
}

func (h *shellHost) BindAdaptiveSheetGesture(c *ui.Context, backdrop, panel ui.Element, opts shellui.AdaptiveSheetGestureOpts) bool {
	return h.a.wsCtrl().BindAdaptiveSheetGesture(c, backdrop, panel, kit.AdaptiveSheetGestureOpts{
		Key:              opts.Key,
		Sheet:            opts.Sheet,
		Open:             opts.Open,
		OnDismiss:        opts.OnDismiss,
		BaseAlpha:        opts.BaseAlpha,
		BorderColor:      opts.BorderColor,
		DragHeaderHeight: opts.DragHeaderHeight,
		TrackUnderlay:    opts.TrackUnderlay,
	})
}

func (h *shellHost) BindFeedbackAttachmentPicker(c *ui.Context, p kit.Palette, btn ui.Element) {
	h.a.bindFeedbackAttachmentPicker(c, p, btn)
}

func (h *shellHost) IsGeneralUpdateSettingsVisible() bool {
	return h.a.settingsCtrl().EffectiveSettingsTarget() == localServerID &&
		h.a.settings.Nav.Selected >= 0 && h.a.settings.Nav.Selected < len(settingsui.Categories) &&
		settingsui.Categories[h.a.settings.Nav.Selected].ID == "general" &&
		(h.a.settings.Nav.Subpage == "" || h.a.settings.Nav.Subpage == "updates")
}

func (h *shellHost) NavigateToUpdateSettings() {
	h.a.settings.Navigate(settingsui.CategoryIndex("general"))
	h.a.settings.NavigateSubpage("updates")
	h.a.shortcutSettingsDidNavigate()
}

func (h *shellHost) HasActiveLocalAgentTurn() bool {
	return h.a.hasActiveAgentTurn()
}

func (a *app) hasActiveAgentTurn() bool {
	if a.gwMgr().LocalServerActiveTurns() > 0 {
		return true
	}
	for id, sv := range a.chatCtrl().State.Sessions {
		if sid, _ := splitServerEntityID(id); sid != localServerID {
			continue
		}
		if sv != nil && (sv.Status == "running" || sv.ActiveTurnID != "" || sv.IsCompacting()) {
			return true
		}
	}
	return false
}

func (h *shellHost) ConfigureMarkdownRichTokens(req shellui.MarkdownRichTokensRequest) {
	h.a.markdown().ConfigureRichTokens(req.Opts, req.GetServices, req.GetTx, req.Dark, req.Palette)
}

func (h *shellHost) UpdaterMarkdownTones(t *ui.Theme, p kit.Palette) shellui.MarkdownToneColors {
	tones := h.a.agentChatTones(t, p)
	return shellui.MarkdownToneColors{
		Secondary:  tones.Secondary,
		CardBg:     tones.CardBg,
		CardBorder: tones.CardBorder,
	}
}

func (h *shellHost) DefaultOpenInApp() string {
	return h.a.prefs.Interface.DefaultOpenInApp
}

func (a *app) mobileRuntime() *mobileclient.Controller {
	if a.subsystems.mobile == nil {
		a.subsystems.mobile = mobileclient.NewController(&mobileRuntimeHost{a: a})
	}
	return a.subsystems.mobile
}

type mobileRuntimeHost struct {
	a *app
}

func (h *mobileRuntimeHost) IsDesktopPlatform() bool { return h.a.wsCtrl().IsDesktopPlatform() }
func (h *mobileRuntimeHost) RuntimeReady() bool      { return h.a.winLifecycle.runtimeReady }
func (h *mobileRuntimeHost) AllowQuit() bool         { return h.a.allowQuit }
func (h *mobileRuntimeHost) ServerGen() uint64       { return h.a.server.Gen }
func (h *mobileRuntimeHost) AgentStateDir() string   { return h.a.chatCtrl().AgentStateDir() }
func (h *mobileRuntimeHost) CurrentLocale() string   { return h.a.currentLocale() }
func (h *mobileRuntimeHost) Msg() locales.Messages   { return h.a.msg() }
func (h *mobileRuntimeHost) BackgroundKeepAliveEnabled() bool {
	return h.a.prefs.Network.BackgroundKeepAlive
}
func (h *mobileRuntimeHost) RecordDiag(category, event string, fields map[string]any) {
	h.a.shell().RecordDiag(category, event, fields)
}
func (h *mobileRuntimeHost) RunUI(fn func())       { h.a.gwMgr().RunHubUIUpdate(fn) }
func (h *mobileRuntimeHost) InvalidateAllWindows() { h.a.invalidateAllWindows() }
func (h *mobileRuntimeHost) MarkVisibleActiveSessionRead() {
	h.a.chatCtrl().MarkVisibleActiveSessionRead()
}
func (h *mobileRuntimeHost) OnMobileCaptureEvent(event string, at time.Time) {
	h.a.shell().OnMobileCaptureEvent(event, at)
}
func (h *mobileRuntimeHost) ActiveRemoteHostConnectionCount() int {
	if h.a.server.Connected || h.a.server.Connecting {
		return 1
	}
	if gw := h.a.gateway(); gw != nil && gw.Connected() {
		return 1
	}
	return 0
}
func (h *mobileRuntimeHost) ActiveKongdClient() *kongrpc.Client { return h.a.activeKongdClient() }
func (h *mobileRuntimeHost) TriggerCloudMeshSync()              { h.a.cloudMesh().TriggerSync() }
func (h *mobileRuntimeHost) NotifyNetworkPathChanged() {
	h.a.gwMgr().NotifyNetworkPathChanged()
	h.a.remoteDesktop().NotifyNetworkOrHostReady("")
}
func (h *mobileRuntimeHost) ProbeMobileIngressIfOffline() {
	h.a.gwMgr().ProbeMobileIngressIfOffline()
}
func (h *mobileRuntimeHost) DrainMobileOutboxForAllConnected() {
	h.a.outbox().DrainForAllConnected()
}
func (h *mobileRuntimeHost) ConnectServerAsync() { h.a.gwMgr().ConnectServerAsync() }
func (h *mobileRuntimeHost) IsLocalMachineNode(serverID string) bool {
	return h.a.gwMgr().IsLocalMachineNode(serverID)
}
func (h *mobileRuntimeHost) ServerLabel(serverID string) string {
	return h.a.gwMgr().ServerLabel(serverID)
}
func (h *mobileRuntimeHost) HasControlBackendFor(serverID string) bool {
	return h.a.gwMgr().HasControlBackendFor(serverID)
}
func (h *mobileRuntimeHost) ServerClientFor(serverID string) *kongrpc.Client {
	return h.a.gwMgr().ServerClientFor(serverID)
}
func (h *mobileRuntimeHost) CallServerNode(ctx context.Context, serverID, method string, params, out any) error {
	return h.a.gwMgr().CallServerNode(ctx, serverID, method, params, out)
}

func (h *mobileRuntimeHost) LiveActivityMeshSnapshot() mobileclient.MeshSnapshot {
	snap := mobileclient.MeshSnapshot{
		IsInlineTestGateway: h.a.gwMgr().IsInlineTestGateway(),
		ServerConnected:     h.a.server.Connected,
		ServerStatusHostID:  strings.TrimSpace(h.a.server.Status.HostID),
	}
	if gw := h.a.gateway(); gw != nil {
		snap.GatewayConnected = gw.Connected()
		snap.GatewayHostID = strings.TrimSpace(gw.HostID())
	}
	h.a.gw.Mu.RLock()
	defer h.a.gw.Mu.RUnlock()
	snap.ActiveGatewayID = strings.TrimSpace(h.a.gw.ActiveGatewayID)
	snap.Nodes = make([]mobileclient.MeshNodeSnapshot, 0, len(h.a.gw.Nodes))
	for sid, st := range h.a.gw.Nodes {
		if st == nil {
			continue
		}
		snap.Nodes = append(snap.Nodes, mobileclient.MeshNodeSnapshot{
			ServerID:  sid,
			HostID:    firstNonEmptyString(st.Summary.HostID, st.Record.HostID),
			IsIngress: st.Summary.IsIngress,
			Online:    st.Summary.Online,
			Connected: st.Connected,
			HasClient: st.Client != nil,
		})
	}
	snap.Hosts = make([]mobileclient.MeshHostSnapshot, 0, len(h.a.gw.Hosts))
	for _, host := range h.a.gw.Hosts {
		snap.Hosts = append(snap.Hosts, mobileclient.MeshHostSnapshot{
			ServerID: host.ID,
			HostID:   host.HostID,
			Disabled: host.Disabled,
		})
	}
	return snap
}

func (h *mobileRuntimeHost) LiveActivitySessionsSnapshot() []mobileclient.SessionActivityInfo {
	sessions := h.a.chatCtrl().State.Index.Sessions
	out := make([]mobileclient.SessionActivityInfo, 0, len(sessions))
	for _, sess := range sessions {
		if sess.ArchivedAt != nil || sess.IsHiddenChild() {
			continue
		}
		sv := h.a.chatCtrl().State.Sessions[sess.ID]
		pendingApprovals, pendingInputs := 0, 0
		if sv != nil && len(sv.PendingRequests) > 0 {
			for _, req := range sv.PendingRequests {
				if req.Kind == "user_input" || req.Kind == "ask_user" {
					pendingInputs++
				} else {
					pendingApprovals++
				}
			}
		} else if cnt := h.a.sidebarUI().SessionPendingCount(sess); cnt > 0 {
			pendingApprovals = cnt
		}
		effStatus := sess.Status
		if sv != nil && (sv.Status == "running" || (effStatus != "running" && sv.Status == "error")) {
			effStatus = sv.Status
		}
		var turnStartedAtMs int64
		if sess.TurnStartedAt != nil {
			turnStartedAtMs = *sess.TurnStartedAt
		}
		projName := ""
		if proj, ok := h.a.chatCtrl().AgentFindProject(sess.ProjectID); ok {
			projName = proj.Name
		}
		out = append(out, mobileclient.SessionActivityInfo{
			ID:                sess.ID,
			Title:             strings.TrimSpace(agentproto.CleanSubagentResultPreview(chat.AgentSessionTitleText(sess.Title), 0)),
			ProjectName:       projName,
			Status:            effStatus,
			HasActiveWork:     sess.HasActiveWork(),
			SettledAtPresent:  sess.SettledAt != nil,
			HasUnread:         sess.HasUnread,
			TurnStartedAtMs:   turnStartedAtMs,
			UpdatedAtMs:       sess.UpdatedAt,
			PendingApprovals:  pendingApprovals,
			PendingUserInputs: pendingInputs,
		})
	}
	return out
}

func (h *mobileRuntimeHost) ResolveSessionID(rawID string) (string, bool) {
	if rawID == "" {
		return "", false
	}
	if _, exists := h.a.chatCtrl().AgentFindSession(rawID); exists {
		return rawID, true
	}
	if !strings.HasPrefix(rawID, "@") {
		suffix := "/" + rawID
		for _, s := range h.a.chatCtrl().State.Index.Sessions {
			if strings.HasSuffix(s.ID, suffix) {
				return s.ID, true
			}
		}
	}
	return "", false
}

func (h *mobileRuntimeHost) OpenSessionDeepLink(resolved string) {
	h.a.wsCtrl().EnterPhoneThreadView()
	h.a.chatCtrl().BindActivePaneToSession(resolved)
	h.a.invalidateAllWindows()
}

// leaveSettingsForMain brings the main window forward for what a Settings
// page started there: it closes Settings shown inside the window, and on a
// computer raises the main window over the Settings window.
func (a *app) leaveSettingsForMain() {
	if a.settings.Window.InWindowOpen {
		a.settings.Window.InWindowOpen = false
	}
	if a.win != nil && !a.win.IsDestroyed() {
		a.win.Show()
		a.win.Focus()
	}
	a.invalidateAllWindows()
}
