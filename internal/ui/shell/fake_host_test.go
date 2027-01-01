package shell

import (
	"context"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/internal/windowchrome"
	"kong/locales"
)

type fakeHost struct {
	unreadBots        int
	prefs             prefs.Preferences
	desktop           bool
	backgrounded      bool
	surfaceHidden     bool
	fullScreen        bool
	canary            bool
	runtimeReady      bool
	persist           bool
	allowQuit         bool
	activeTurn        bool
	updateSnap        ServerUpdateSnapshot
	updateStops       []bool
	material          int
	motion            int
	language          string
	dismissed         bool
	hasStore          bool
	envStatus         ReadyEnvSnapshot
	proj              ReadyProjectSnapshot
	mobileReady       MobileReadySnapshot
	summary           ScreensaverSummary
	serverSnap        TrayServerSnapshot
	launchEnv         LaunchEnvSnapshot
	renderEnv         RenderEnvSnapshot
	projectRedactions []ProjectRedaction
	localTarget       bool
	uiFont            string
	monoFont          string
	shortcuts         map[string]string
	serverDomain      string
	appVersion        string
	bindings          map[string]struct {
		mods ui.Modifiers
		key  ui.Key
	}
	residentRD    []TrayRemoteDesktopItem
	stateDir      string
	triageItems   []TrayTriageItem
	triageTotal   int
	triageActions []TrayTriageAction
	deckOpened    int
	onRefresh     func()
	onPrefs       func()
	// did names what was asked of the app that this host only notes down.
	did []string
}

func newFakeHost() *fakeHost {
	return &fakeHost{
		prefs:       prefs.Default(),
		desktop:     true,
		localTarget: true,
		material:    1,
		motion:      int(kit.MotionOff),
		language:    "en",
	}
}

func (f *fakeHost) Prefs() *prefs.Preferences { return &f.prefs }
func (f *fakeHost) Tx() locales.Messages      { return locales.In(f.language) }
func (f *fakeHost) EffectiveLocale() string   { return f.language }
func (f *fakeHost) IsDesktopPlatform() bool   { return f.desktop }
func (f *fakeHost) Viewport() kit.ViewportProfile {
	return kit.ViewportProfile{WindowW: 1200, WindowH: 800, UsableW: 1200, UsableH: 800}
}
func (f *fakeHost) EffectiveSidebarWidth(float32) float32 { return 240 }
func (f *fakeHost) MaterialPtr() *int                     { return &f.material }
func (f *fakeHost) MotionPtr() *int                       { return &f.motion }
func (f *fakeHost) IsMainSurfaceHidden() bool             { return f.surfaceHidden }
func (f *fakeHost) IsBackgrounded() bool                  { return f.backgrounded }
func (f *fakeHost) MainWindowFullScreen() bool            { return f.fullScreen }
func (f *fakeHost) ToggleMainWindowFullScreen()           { f.fullScreen = !f.fullScreen }
func (f *fakeHost) IsCanary() bool                        { return f.canary }
func (f *fakeHost) RuntimeReady() bool                    { return f.runtimeReady }
func (f *fakeHost) PersistSettings() bool                 { return f.persist }
func (f *fakeHost) DefaultTitleBarHeight() float32        { return 38 }
func (f *fakeHost) PreferencesChanged() {
	if f.onPrefs != nil {
		f.onPrefs()
	}
}
func (f *fakeHost) SetLanguage(lang string) { f.language = lang }
func (f *fakeHost) RefreshMain() {
	if f.onRefresh != nil {
		f.onRefresh()
	}
}
func (f *fakeHost) OpenMainWindow()               { f.did = append(f.did, "OpenMainWindow") }
func (f *fakeHost) InvalidateSettingsWindow()     {}
func (f *fakeHost) CloseQuickPalette()            {}
func (f *fakeHost) MarkVisibleActiveSessionRead() {}
func (f *fakeHost) SyncScreensaverMenus(bool)     {}
func (f *fakeHost) BindActivePaneToSession(id string) {
	f.did = append(f.did, "BindActivePaneToSession "+id)
}
func (f *fakeHost) LanguageSelectOptions(locales.Messages) []kit.SelectOption  { return nil }
func (f *fakeHost) RenderAppearanceChoice(AppearanceChoiceSpec)                {}
func (f *fakeHost) ThemePaletteNoPreview(_ bool, base kit.Palette) kit.Palette { return base }
func (f *fakeHost) ReinstallApplicationMenu()                                  { f.did = append(f.did, "ReinstallApplicationMenu") }
func (f *fakeHost) ClearAppIconErrors()                                        {}
func (f *fakeHost) SetAppIconError(string, error)                              {}
func (f *fakeHost) SparkIcon() kit.IconRef                                     { return kit.IconRef{} }
func (f *fakeHost) FolderIcon() kit.IconRef                                    { return kit.IconRef{} }
func (f *fakeHost) ForwardIcon() kit.IconRef                                   { return kit.ForwardIcon }
func (f *fakeHost) BootstrapOnboardingDismissed() (bool, bool)                 { return f.dismissed, f.hasStore }
func (f *fakeHost) SetBootstrapOnboardingDismissed(v bool)                     { f.dismissed = v }
func (f *fakeHost) IsReleaseBuild() bool                                       { return false }
func (f *fakeHost) PushLocalOnboardingCompletedAsync()                         {}
func (f *fakeHost) ReadyEnvStatus() ReadyEnvSnapshot                           { return f.envStatus }
func (f *fakeHost) ReadyProject(locales.Messages) ReadyProjectSnapshot         { return f.proj }
func (f *fakeHost) MobileReadyStatus() MobileReadySnapshot                     { return f.mobileReady }
func (f *fakeHost) RenderDevicesConnect(kit.Palette)                           {}
func (f *fakeHost) OpenProjectPicker(string)                                   {}
func (f *fakeHost) AddProjectFromDir(string)                                   {}
func (f *fakeHost) OpenProjectPickerWithDone(func())                           {}
func (f *fakeHost) ShortcutDisplayFor(id string) string                        { return f.shortcuts[id] }
func (f *fakeHost) ShortcutMenuAccelerator(id string) string                   { return f.shortcuts[id] }
func (f *fakeHost) ShortcutBindingFor(id string) (ui.Modifiers, ui.Key, bool) {
	b, ok := f.bindings[id]
	return b.mods, b.key, ok
}
func (f *fakeHost) ScreensaverSessionSummary() ScreensaverSummary { return f.summary }
func (f *fakeHost) EnsureWindowChrome() windowchrome.Service      { return nil }
func (f *fakeHost) MainWindow() *mygo.Window                      { return nil }
func (f *fakeHost) SettingsWindow() *mygo.Window                  { return nil }
func (f *fakeHost) AuxiliaryWindows() []*mygo.Window              { return nil }

func (f *fakeHost) AllowQuit() bool                           { return f.allowQuit }
func (f *fakeHost) AllowQuitBeforeRelaunch()                  { f.allowQuit = true }
func (f *fakeHost) UnhideForSettings()                        { f.backgrounded = false }
func (f *fakeHost) OpenSettingsOnPage()                       {}
func (f *fakeHost) InvalidateAllWindows()                     {}
func (f *fakeHost) RunOnMain(fn func())                       { fn() }
func (f *fakeHost) RunHubUIUpdate(fn func())                  { fn() }
func (f *fakeHost) PaperclipIcon() kit.IconRef                { return kit.FileDocIcon }
func (f *fakeHost) SessionNotifyTarget(string) (string, bool) { return "", false }
func (f *fakeHost) UnreadBotCount() int                       { return f.unreadBots }
func (f *fakeHost) NotificationPositionLabel(tx locales.Messages, pos int) string {
	return ""
}
func (f *fakeHost) FormatAppError(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
func (f *fakeHost) DefaultAppVersion() string {
	if f.appVersion != "" {
		return f.appVersion
	}
	return "0.0.0-test"
}
func (f *fakeHost) CoreBuildID() string                         { return "test-core" }
func (f *fakeHost) ServerDomain() string                        { return f.serverDomain }
func (f *fakeHost) CurrentLocale() string                       { return f.language }
func (f *fakeHost) FeedbackEndpointDefaults() (string, string)  { return "", "" }
func (f *fakeHost) ActiveProjectRedactions() []ProjectRedaction { return f.projectRedactions }
func (f *fakeHost) ExportMobileCapture(context.Context, string) (string, error) {
	return "", nil
}
func (f *fakeHost) OpenFeedbackImagePreview(FeedbackPreviewRequest)      {}
func (f *fakeHost) OpenFeedbackEditor(string)                            {}
func (f *fakeHost) HasOpenMediaModal() bool                              { return false }
func (f *fakeHost) BindFeedbackAttachmentPicker(kit.Palette, ui.Element) {}
func (f *fakeHost) OnPowerResumeCLICheck()                               {}
func (f *fakeHost) IsGeneralUpdateSettingsVisible() bool                 { return false }
func (f *fakeHost) NavigateToUpdateSettings()                            { f.did = append(f.did, "NavigateToUpdateSettings") }
func (f *fakeHost) HasActiveLocalAgentTurn() bool                        { return f.activeTurn }
func (f *fakeHost) FlushComposerDraftsNow()                              {}
func (f *fakeHost) ConfigureMarkdownRichTokens(*markdown.Options)        {}
func (f *fakeHost) UpdaterMarkdownTones(_ *ui.Theme, p kit.Palette) MarkdownToneColors {
	return MarkdownToneColors{Secondary: p.Muted, CardBg: p.Hover, CardBorder: p.Border}
}
func (f *fakeHost) TrayServerSnapshot() TrayServerSnapshot          { return f.serverSnap }
func (f *fakeHost) LaunchEnv() LaunchEnvSnapshot                    { return f.launchEnv }
func (f *fakeHost) RenderEnv() RenderEnvSnapshot                    { return f.renderEnv }
func (f *fakeHost) ServerStateDir() string                          { return f.stateDir }
func (f *fakeHost) RecoverAfterUIUpdateDrop(uint64)                 {}
func (f *fakeHost) ShowDevicesSettings()                            { f.did = append(f.did, "ShowDevicesSettings") }
func (f *fakeHost) OpenAddDevice()                                  { f.did = append(f.did, "OpenAddDevice") }
func (f *fakeHost) ConnectServerAsync()                             { f.did = append(f.did, "ConnectServerAsync") }
func (f *fakeHost) ConfirmStopServer()                              { f.did = append(f.did, "ConfirmStopServer") }
func (f *fakeHost) ConfirmRestartServer()                           { f.did = append(f.did, "ConfirmRestartServer") }
func (f *fakeHost) ServerUpdateSnapshot() ServerUpdateSnapshot      { return f.updateSnap }
func (f *fakeHost) LocalServerActiveTurns() int                     { return 0 }
func (f *fakeHost) MarkServerUpdateFailed()                         {}
func (f *fakeHost) StopServerForUpdate(force bool)                  { f.updateStops = append(f.updateStops, force) }
func (f *fakeHost) RefreshServerStatus()                            { f.did = append(f.did, "RefreshServerStatus") }
func (f *fakeHost) OpenUsageFromTray()                              { f.did = append(f.did, "OpenUsageFromTray") }
func (f *fakeHost) OpenSettingsFromTray()                           { f.did = append(f.did, "OpenSettingsFromTray") }
func (f *fakeHost) QuitFromTray()                                   { f.did = append(f.did, "QuitFromTray") }
func (f *fakeHost) ResidentRemoteDesktops() []TrayRemoteDesktopItem { return f.residentRD }
func (f *fakeHost) FocusRemoteDesktopSession(string)                {}
func (f *fakeHost) ToggleRemoteDesktopPiP(string)                   {}
func (f *fakeHost) DisconnectRemoteDesktopSession(string)           {}
func (f *fakeHost) TrayTriageItems(limit int) ([]TrayTriageItem, int) {
	total := f.triageTotal
	if total < len(f.triageItems) {
		total = len(f.triageItems)
	}
	if limit > 0 && len(f.triageItems) > limit {
		return f.triageItems[:limit], total
	}
	return f.triageItems, total
}
func (f *fakeHost) ExecuteTrayTriageAction(act TrayTriageAction) {
	f.triageActions = append(f.triageActions, act)
}
func (f *fakeHost) OpenDecisionDeckFromTray() {
	f.deckOpened++
}
func (f *fakeHost) ClientDataDirFallback() string { return "" }
func (f *fakeHost) InWindowLook(view func(p kit.Palette)) {
	kit.InLook(func() { kit.SetMotionContext(kit.MotionMode(f.motion)) }, func() {
		live.From(func() string { return f.language }, func(string) {
			live.View(func() { view(kit.Colors(kit.IsDark())) })
		})
	})
}
func (f *fakeHost) RenderAgentMarkdown(opts AgentMarkdownOpts) {
	look := s.Of(s.FontSize(opts.FontSize), s.TextColor(opts.Tone), s.MaxLines(opts.MaxLines))
	if opts.FontWeight != 0 {
		look = s.Of(look, s.FontWeight(opts.FontWeight))
	}
	ui.Text(opts.Source).Style(look)
}
func (f *fakeHost) EffectiveSettingsTargetIsLocal() bool { return f.localTarget }
func (f *fakeHost) FakeAgentSessionIDs() []string        { return nil }
func (f *fakeHost) ResetFakeAgentSessions()              {}
func (f *fakeHost) ClearFakeEngineComposerOverrides()    {}
func (f *fakeHost) RefreshFakeProviderStatusAsync()      {}
func (f *fakeHost) FakeAgentSandboxFlag() *bool          { return &f.prefs.Developer.FakeAgentSandbox }
func (f *fakeHost) CaptureDiagnosticAppSnapshot() DiagnosticAppSnapshot {
	return DiagnosticAppSnapshot{}
}
func (f *fakeHost) SetDiagnosticsExportError(error) {}
func (f *fakeHost) ClearDiagnosticsExportError()    {}
func (f *fakeHost) DefaultOpenInApp() string        { return "" }
func (f *fakeHost) UIFontFamily() string {
	if f.uiFont != "" {
		return f.uiFont
	}
	return "Inter"
}
func (f *fakeHost) MonoFontFamily() string {
	if f.monoFont != "" {
		return f.monoFont
	}
	return "Menlo"
}
