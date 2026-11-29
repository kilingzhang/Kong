package main

import (
	"bytes"
	"context"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"kong/internal/redact"
	mediaui "kong/internal/ui/chat/media"
	"kong/internal/ui/kit"
	settingsui "kong/internal/ui/settings"
	shellui "kong/internal/ui/shell"
	"kong/internal/windowchrome"
	"kong/locales"
)

// DefaultFeedbackURL and DefaultFeedbackToken may be overridden at build time
// via -ldflags "-X main.DefaultFeedbackURL=https://<worker>.workers.dev" or at
// runtime via KONG_FEEDBACK_URL / KONG_FEEDBACK_TOKEN.
var (
	DefaultFeedbackURL   = "https://kong-feedback-worker.kylecianchi.workers.dev"
	DefaultFeedbackToken = ""
)

const maxFeedbackClientLogBytes = 16 << 10

func (a *app) isMainSurfaceHidden(c *ui.Context) bool {
	return a.backgrounded || a.winLifecycle.windowMinimized || c.WindowHidden()
}

func (a *app) pixelFluidEnv(c *ui.Context, disableMotion bool) kit.PixelFluidEnv {
	var safeTop float32
	if c != nil && !a.isDesktopPlatform() {
		safeTop = a.viewport.SafeTop
	}
	return kit.PixelFluidEnv{
		SeedOverride:  a.agent.cosmosSeedOverride,
		Motion:        kit.MotionMode(a.motion),
		Desktop:       a.isDesktopPlatform(),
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

func (h *shellHost) Prefs() *prefs.Preferences                  { return &h.a.prefs }
func (h *shellHost) Messages(c *ui.Context) locales.Messages    { return h.a.tx(c) }
func (h *shellHost) EffectiveLocale(c *ui.Context) string       { return h.a.effectiveLocale(c) }
func (h *shellHost) IsDesktopPlatform() bool                  { return h.a.isDesktopPlatform() }
func (h *shellHost) UseTouchUI(c *ui.Context) bool              { return h.a.useTouchUI(c) }
func (h *shellHost) TouchControlSize(c *ui.Context, b float32) float32 { return h.a.touchControlSize(c, b) }
func (h *shellHost) TouchHapticLight(c *ui.Context)             { h.a.touchHapticLight(c) }
func (h *shellHost) TouchHapticMedium(c *ui.Context)            { h.a.touchHapticMedium(c) }
func (h *shellHost) TouchHapticSelection(c *ui.Context)         { h.a.touchHapticSelection(c) }
func (h *shellHost) GestureNavAnim(c *ui.Context) ui.Animation  { return h.a.gestureNavAnim(c) }
func (h *shellHost) GestureSheetAnim(c *ui.Context) ui.Animation { return h.a.gestureSheetAnim(c) }
func (h *shellHost) Viewport() kit.ViewportProfile              { return h.a.viewport }
func (h *shellHost) UpdateViewportProfile(c *ui.Context) kit.ViewportProfile {
	return h.a.updateViewportProfile(c)
}
func (h *shellHost) EffectiveSidebarWidth(winW float32) float32 { return h.a.effectiveSidebarWidth(winW) }

func (h *shellHost) MaterialPtr() *int                   { return &h.a.material }
func (h *shellHost) MotionPtr() *int                     { return &h.a.motion }
func (h *shellHost) MotionSegPtr() *int                  { return &h.a.motionSeg }
func (h *shellHost) MotionDisabled(c *ui.Context) bool   { return h.a.agentMotionDisabled(c) }
func (h *shellHost) IsMainSurfaceHidden(c *ui.Context) bool { return h.a.isMainSurfaceHidden(c) }
func (h *shellHost) IsBackgrounded() bool                { return h.a.backgrounded }
func (h *shellHost) MainWindowFullScreen() bool          { return h.a.winLifecycle.fullScreen }
func (h *shellHost) IsCanary() bool                      { return h.a.subsystems.launchOpts.Canary }
func (h *shellHost) RuntimeReady() bool                  { return h.a.winLifecycle.runtimeReady }
func (h *shellHost) PersistSettings() bool               { return h.a.persistSettings }
func (h *shellHost) DefaultTitleBarHeight() float32      { return defaultTitleBarHeight }

func (h *shellHost) ToggleMainWindowFullScreen() {
	if h.a.win != nil && !h.a.win.IsDestroyed() {
		if h.a.windowSupportsFullScreen(h.a.win) {
			h.a.win.ToggleFullScreen()
		}
		return
	}
	h.a.winLifecycle.fullScreen = !h.a.winLifecycle.fullScreen
	h.a.refreshMain()
}

func (h *shellHost) PreferencesChanged()     { h.a.preferencesChanged() }
func (h *shellHost) SetLanguage(lang string) { h.a.setLanguage(lang) }
func (h *shellHost) RefreshMain()            { h.a.refreshMain() }
func (h *shellHost) OpenMainWindow()         { h.a.openMainWindow() }
func (h *shellHost) CloseQuickPalette()      { h.a.closeQuickPalette() }
func (h *shellHost) MarkVisibleActiveSessionRead() { h.a.markVisibleActiveSessionRead() }
func (h *shellHost) BindActivePaneToSession(sessionID string) {
	h.a.bindActivePaneToSession(sessionID)
}

func (h *shellHost) InvalidateSettingsWindow() {
	if h.a.winLifecycle.settingsWin != nil {
		h.a.winLifecycle.settingsWin.Invalidate()
	}
}

func (h *shellHost) SyncScreensaverMenus(open bool) {
	for _, native := range h.a.subsystems.shortcuts.nativeKeys {
		if native.item != nil && native.item.ID == "screensaver" {
			native.item.SetChecked(open)
		}
	}
	h.a.syncTrayMenu()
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

func (h *shellHost) CurrentAppIconBadge() ui.ImageSource { return h.a.currentAppIconBadge() }
func (h *shellHost) SparkIcon() kit.IconRef              { return agentSparkIcon }
func (h *shellHost) FolderIcon() kit.IconRef             { return agentFolderIcon }
func (h *shellHost) ForwardIcon() kit.IconRef            { return navForwardIcon }

func (h *shellHost) BootstrapOnboardingDismissed() (bool, bool) {
	h.a.gw.mu.RLock()
	store := h.a.gw.bootstrapStore
	h.a.gw.mu.RUnlock()
	if store == nil {
		return false, false
	}
	return store.OnboardingDismissed() || len(store.List()) > 0, true
}

func (h *shellHost) SetBootstrapOnboardingDismissed(v bool) {
	h.a.gw.mu.RLock()
	store := h.a.gw.bootstrapStore
	h.a.gw.mu.RUnlock()
	if store != nil {
		_ = store.SetOnboardingDismissed(v)
	}
}

func (h *shellHost) IsReleaseBuild() bool {
	return h.a.creation.CurrentBundleMeta().ReleaseBuild
}

func (h *shellHost) PushLocalOnboardingCompletedAsync() {
	if h.a == nil || !h.a.isDesktopPlatform() {
		return
	}
	nc, _ := h.a.nodeConfigFor(localServerID)
	if nc.OnboardingCompleted {
		return
	}
	nc.OnboardingCompleted = true
	h.a.storeNodeConfig(localServerID, nc)
	h.a.pushNodeConfigToGatewayAsync(localServerID, nc, nil, false, nil)
}

func (h *shellHost) ReadyEnvStatus() shellui.ReadyEnvSnapshot {
	ps := &h.a.agent.providerStat
	snap := shellui.ReadyEnvSnapshot{
		DaemonLoaded:    ps.daemonLoaded,
		AgyLoaded:       ps.antigravityLoaded,
		ServerConnected: h.a.server.connected,
	}
	if ps.daemonLoaded {
		switch {
		case ps.daemon.CodexPath == "":
			snap.CodexState = "missing"
		case ps.daemon.Account.RequiresOpenaiAuth && !ps.daemon.Account.SignedIn:
			snap.CodexState = "auth_needed"
		default:
			snap.CodexState = "ready"
		}
	}
	if ps.antigravityLoaded && ps.antigravity.Installed {
		if ps.antigravity.Account.SignedIn {
			snap.AgyState = "ready"
		} else {
			snap.AgyState = "auth_needed"
		}
	}
	return snap
}

func (h *shellHost) ReadyProject(tx locales.Messages) shellui.ReadyProjectSnapshot {
	count := len(h.a.agent.index.Projects)
	if count == 0 {
		return shellui.ReadyProjectSnapshot{}
	}
	proj, ok := h.a.agentFindProject(h.a.agent.sidebarSearch.selectedProjectID)
	if !ok {
		proj = h.a.agent.index.Projects[0]
	}
	return shellui.ReadyProjectSnapshot{
		Count:    count,
		Name:     h.a.projectDisplayName(tx, proj),
		RootPath: proj.RootPath,
	}
}

func (h *shellHost) MobileReadyStatus() shellui.MobileReadySnapshot {
	connectedCount := len(h.a.remoteHostsSnapshot())
	if h.a.server.connected && connectedCount == 0 {
		connectedCount = 1
	}
	h.a.gw.mu.RLock()
	gwStore := h.a.gw.bootstrapStore
	h.a.gw.mu.RUnlock()
	if gwStore != nil {
		if n := len(gwStore.List()); n > connectedCount {
			connectedCount = n
		}
	}
	return shellui.MobileReadySnapshot{ConnectedCount: connectedCount}
}

func (h *shellHost) OpenMobileQRScanner()                    { h.a.openMobileQRScanner() }
func (h *shellHost) PairRemoteHostFromClipboard(text string) { h.a.subsystems.devices.PairRemoteHostFromInput(text) }
func (h *shellHost) OpenAddRemoteHostModal()                 { h.a.subsystems.devices.OpenAddRemoteHostModal() }
func (h *shellHost) OpenProjectPicker(targetBlockID string)  { h.a.agentOpenProjectPicker(targetBlockID) }

func (h *shellHost) primaryOnboardingBlockID() string {
	if wl := h.a.ensureLayout(); wl != nil {
		if win := wl.activeWindow(); win != nil {
			if blk := h.a.primaryChatBlockInWindow(win); blk != nil {
				return blk.ID
			}
		}
	}
	return ""
}

func (h *shellHost) AddProjectFromDir(dirPath string) {
	h.a.agentAddProject(filepath.Base(dirPath), dirPath, h.primaryOnboardingBlockID())
}

func (h *shellHost) OpenProjectPickerWithDone(onDone func()) {
	h.a.agentOpenProjectPickerWithDone(h.primaryOnboardingBlockID(), onDone)
}

func (h *shellHost) ShortcutDisplayFor(id string) string {
	return h.a.shortcutDisplayFor(id)
}

func (h *shellHost) ShortcutBindingFor(id string) (ui.Modifiers, ui.Key, bool) {
	return parseShortcut(shortcutKey(h.a.prefs.Shortcuts, id))
}

func (h *shellHost) ScreensaverSessionSummary() shellui.ScreensaverSummary {
	var runningCount, pendingTotal int
	var firstPendingID, fallbackPendingID string
	for _, sess := range h.a.agent.index.Sessions {
		if sess.HasActiveWork() {
			runningCount++
		}
		pc := sess.PendingCount
		if sv := h.a.agent.sessions[sess.ID]; sv != nil && len(sv.pendingRequests) > pc {
			pc = len(sv.pendingRequests)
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

func (h *shellHost) AllowQuit() bool          { return h.a.allowQuit }
func (h *shellHost) AllowQuitBeforeRelaunch() { h.a.allowQuit = true }
func (h *shellHost) UnhideForSettings() {
	h.a.backgrounded = false
	h.a.updateDockVisibility()
}
func (h *shellHost) OpenSettings()                     { h.a.openSettings() }
func (h *shellHost) InvalidateAllWindows()             { h.a.invalidateAllWindows() }
func (h *shellHost) RunOnMain(fn func())               { h.a.agentRunOnMain(fn) }
func (h *shellHost) RunHubUIUpdate(fn func())          { h.a.runHubUIUpdate(fn) }
func (h *shellHost) PaperclipIcon() kit.IconRef        { return agentPaperclipIcon }
func (h *shellHost) DefaultAppVersion() string         { return kongproto.Version }
func (h *shellHost) CoreBuildID() string               { return CoreBuildID }
func (h *shellHost) CurrentLocale() string             { return h.a.currentLocale() }
func (h *shellHost) SyncTrayMenu()                     { h.a.syncTrayMenu() }
func (h *shellHost) ShortcutMenuAccelerator(id string) string {
	return h.a.shortcutMenuAccelerator(id)
}
func (h *shellHost) FlushComposerDraftsNow() { h.a.flushComposerDraftsNow() }
func (h *shellHost) OnPowerResumeCLICheck()  { h.a.autoCheckCLIRuntimesAsync() }
func (h *shellHost) UIFontFamily() string    { return h.a.uiFontFamily() }
func (h *shellHost) MonoFontFamily() string  { return h.a.monoFontFamily() }

func (h *shellHost) SessionNotifyTarget(sessionID string) (string, bool) {
	sess, ok := h.a.agentFindSession(sessionID)
	if !ok || sess.IsHiddenChild() {
		return "", false
	}
	body := strings.TrimSpace(sess.Title)
	if body == "" {
		if project, ok := h.a.agentFindProject(sess.ProjectID); ok {
			body = strings.TrimSpace(project.Name)
		}
	}
	return body, true
}

func (h *shellHost) NotificationPositionLabel(tx locales.Messages, pos int) string {
	return settingsui.NotificationPositionLabel(tx, pos)
}

func (h *shellHost) FormatAndRecordErrorToast(err error) string {
	msg := h.a.formatAppError(err)
	if msg != "" && h.a.diag.enabled.Load() {
		h.a.recordDiag("ui", "error_toast", diagnosticErrorFields(err))
	}
	return msg
}

func (h *shellHost) OSVersion() string {
	h.a.diag.mu.Lock()
	osVer := h.a.diag.osVersion
	h.a.diag.mu.Unlock()
	if osVer == "" && kit.PlatformDesktop {
		osVer = probeMacOSVersion()
	}
	return osVer
}

func (h *shellHost) FeedbackEndpointDefaults() (string, string) {
	return DefaultFeedbackURL, DefaultFeedbackToken
}

func (h *shellHost) DiagnosticsCrashContext() shellui.CrashEnvContext {
	a := h.a
	home, _ := os.UserHomeDir()
	crashDir := a.diag.crashDir
	if crashDir == "" && kit.PlatformDesktop && home != "" {
		crashDir = filepath.Join(home, "Library", "Logs", "DiagnosticReports")
	}
	var projects []shellui.ProjectRedaction
	for _, p := range a.agent.index.Projects {
		if strings.TrimSpace(p.RootPath) != "" {
			projects = append(projects, shellui.ProjectRedaction{ID: p.ID, RootPath: p.RootPath})
		}
	}
	return shellui.CrashEnvContext{
		StateDir: a.diagnosticsStateDir(),
		CrashDir: crashDir,
		Home:     home,
		Projects: projects,
	}
}

func (h *shellHost) BuildFeedbackDiagnosticsText() string {
	a := h.a
	home, _ := os.UserHomeDir()
	var projects []diagProjectRedaction
	for _, p := range a.agent.index.Projects {
		if strings.TrimSpace(p.RootPath) != "" {
			projects = append(projects, diagProjectRedaction{ID: p.ID, RootPath: p.RootPath})
		}
	}
	var parts []string
	if summary := strings.TrimSpace(a.debugSummaryClipboardText()); summary != "" {
		parts = append(parts, summary)
	}
	if stateDir := a.diagnosticsStateDir(); stateDir != "" {
		clientLog := filepath.Join(stateDir, "diagnostics", "client.log")
		if raw, err := readRegularTailNoFollow(clientLog, maxFeedbackClientLogBytes); err == nil && len(bytes.TrimSpace(raw)) > 0 {
			parts = append(parts, "--- recent client.log ---\n"+strings.TrimSpace(string(raw)))
		}
	}
	joined := strings.Join(parts, "\n\n")
	return strings.TrimSpace(redact.Secrets(redactDiagnosticPaths(joined, home, projects)))
}

func (h *shellHost) ExportMobileCapture(ctx context.Context, kind string) (string, error) {
	svc := h.a.ensureMobileKeepAliveBackend()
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
	return h.a.configureAdaptiveDialog(c, backdrop, panel, maxW)
}

func (h *shellHost) StyleAdaptiveDialogPanel(c *ui.Context, panel ui.Element, opts shellui.AdaptiveDialogPanelOpts) {
	h.a.styleAdaptiveDialogPanel(c, panel, adaptiveDialogPanelOpts{
		sheet:         opts.Sheet,
		borderColor:   opts.BorderColor,
		desktopRadius: opts.DesktopRadius,
		topPad:        opts.TopPad,
		horizPad:      opts.HorizPad,
		bottomPad:     opts.BottomPad,
	})
}

func (h *shellHost) BindAdaptiveSheetGesture(c *ui.Context, backdrop, panel ui.Element, opts shellui.AdaptiveSheetGestureOpts) bool {
	return h.a.bindAdaptiveSheetGesture(c, backdrop, panel, adaptiveSheetGestureArgs{
		key:         opts.Key,
		sheet:       opts.Sheet,
		open:        opts.Open,
		onDismiss:   opts.OnDismiss,
		baseAlpha:   opts.BaseAlpha,
		borderColor: opts.BorderColor,
	})
}

func (h *shellHost) BindFeedbackAttachmentPicker(c *ui.Context, p kit.Palette, btn ui.Element) {
	h.a.bindFeedbackAttachmentPicker(c, p, btn)
}

func (h *shellHost) IsGeneralUpdateSettingsVisible() bool {
	return h.a.effectiveSettingsTarget() == localServerID &&
		h.a.settings.Nav.Selected >= 0 && h.a.settings.Nav.Selected < len(settingsui.Categories) &&
		settingsui.Categories[h.a.settings.Nav.Selected].ID == "general" &&
		(h.a.settings.Nav.Subpage == "" || h.a.settings.Nav.Subpage == "updates")
}

func (h *shellHost) NavigateToUpdateSettings() {
	h.a.selectSettingsTargetDevice(localServerID)
	h.a.settings.Navigate(settingsui.CategoryIndex("general"))
	h.a.settings.NavigateSubpage("updates")
	h.a.shortcutSettingsDidNavigate()
}

func (h *shellHost) HasActiveLocalAgentTurn() bool {
	return h.a.hasActiveAgentTurn()
}

func (a *app) hasActiveAgentTurn() bool {
	if a.localServerActiveTurns() > 0 {
		return true
	}
	for id, sv := range a.agent.sessions {
		if sid, _ := splitServerEntityID(id); sid != localServerID {
			continue
		}
		if sv != nil && (sv.status == "running" || sv.activeTurnID != "" || sv.isCompacting()) {
			return true
		}
	}
	return false
}

func (h *shellHost) ConfigureMarkdownRichTokens(req shellui.MarkdownRichTokensRequest) {
	h.a.configureMarkdownRichTokens(req.Opts, req.GetServices, req.GetTx, req.Dark, req.Palette)
}

func (h *shellHost) UpdaterMarkdownTones(t *ui.Theme, p kit.Palette) shellui.MarkdownToneColors {
	tones := h.a.agentChatTones(t, p)
	return shellui.MarkdownToneColors{
		Secondary:  tones.Secondary,
		CardBg:     tones.CardBg,
		CardBorder: tones.CardBorder,
	}
}
