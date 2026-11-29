package shell

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	"kong/internal/windowchrome"
	"kong/locales"
)

type fakeHost struct {
	prefs         prefs.Preferences
	desktop       bool
	touchUI       bool
	backgrounded  bool
	surfaceHidden bool
	fullScreen    bool
	canary        bool
	runtimeReady  bool
	persist       bool
	material      int
	motion        int
	motionSeg     int
	language      string
	dismissed     bool
	hasStore      bool
	envStatus     ReadyEnvSnapshot
	proj          ReadyProjectSnapshot
	mobileReady   MobileReadySnapshot
	summary       ScreensaverSummary
	shortcuts     map[string]string
	bindings      map[string]struct {
		mods ui.Modifiers
		key  ui.Key
	}
	onRefresh func()
	onPrefs   func()
}

func newFakeHost() *fakeHost {
	return &fakeHost{
		prefs:    prefs.Default(),
		desktop:  true,
		material: 1,
		motion:   int(kit.MotionOff),
		language: "en",
	}
}

func (f *fakeHost) Prefs() *prefs.Preferences                  { return &f.prefs }
func (f *fakeHost) Messages(*ui.Context) locales.Messages    { return locales.In(f.language) }
func (f *fakeHost) EffectiveLocale(*ui.Context) string       { return f.language }
func (f *fakeHost) IsDesktopPlatform() bool                  { return f.desktop }
func (f *fakeHost) UseTouchUI(*ui.Context) bool              { return f.touchUI }
func (f *fakeHost) TouchControlSize(_ *ui.Context, b float32) float32 { return b }
func (f *fakeHost) TouchHapticLight(*ui.Context)             {}
func (f *fakeHost) TouchHapticMedium(*ui.Context)            {}
func (f *fakeHost) TouchHapticSelection(*ui.Context)         {}
func (f *fakeHost) GestureNavAnim(*ui.Context) ui.Animation  { return ui.Animation{} }
func (f *fakeHost) GestureSheetAnim(*ui.Context) ui.Animation { return ui.Animation{} }
func (f *fakeHost) Viewport() kit.ViewportProfile {
	return kit.ViewportProfile{WindowW: 1200, WindowH: 800, UsableW: 1200, UsableH: 800}
}
func (f *fakeHost) UpdateViewportProfile(*ui.Context) kit.ViewportProfile { return f.Viewport() }
func (f *fakeHost) EffectiveSidebarWidth(float32) float32    { return 240 }
func (f *fakeHost) MaterialPtr() *int                        { return &f.material }
func (f *fakeHost) MotionPtr() *int                          { return &f.motion }
func (f *fakeHost) MotionSegPtr() *int                       { return &f.motionSeg }
func (f *fakeHost) MotionDisabled(*ui.Context) bool          { return kit.MotionMode(f.motion) == kit.MotionOff }
func (f *fakeHost) IsMainSurfaceHidden(*ui.Context) bool     { return f.surfaceHidden }
func (f *fakeHost) IsBackgrounded() bool                     { return f.backgrounded }
func (f *fakeHost) MainWindowFullScreen() bool               { return f.fullScreen }
func (f *fakeHost) ToggleMainWindowFullScreen()              { f.fullScreen = !f.fullScreen }
func (f *fakeHost) IsCanary() bool                           { return f.canary }
func (f *fakeHost) RuntimeReady() bool                       { return f.runtimeReady }
func (f *fakeHost) PersistSettings() bool                    { return f.persist }
func (f *fakeHost) DefaultTitleBarHeight() float32           { return 38 }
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
func (f *fakeHost) OpenMainWindow()                                         {}
func (f *fakeHost) InvalidateSettingsWindow()                               {}
func (f *fakeHost) CloseQuickPalette()                                      {}
func (f *fakeHost) MarkVisibleActiveSessionRead()                           {}
func (f *fakeHost) SyncScreensaverMenus(bool)                               {}
func (f *fakeHost) BindActivePaneToSession(string)                          {}
func (f *fakeHost) LanguageSelectOptions(locales.Messages) []kit.SelectOption { return nil }
func (f *fakeHost) RenderAppearanceChoice(*ui.Context, AppearanceChoiceSpec) {}
func (f *fakeHost) CurrentAppIconBadge() ui.ImageSource           { return nil }
func (f *fakeHost) SparkIcon() kit.IconRef                        { return kit.IconRef{} }
func (f *fakeHost) FolderIcon() kit.IconRef                       { return kit.IconRef{} }
func (f *fakeHost) ForwardIcon() kit.IconRef                      { return kit.ForwardIcon }
func (f *fakeHost) BootstrapOnboardingDismissed() (bool, bool)    { return f.dismissed, f.hasStore }
func (f *fakeHost) SetBootstrapOnboardingDismissed(v bool)        { f.dismissed = v }
func (f *fakeHost) IsReleaseBuild() bool                          { return false }
func (f *fakeHost) PushLocalOnboardingCompletedAsync()            {}
func (f *fakeHost) ReadyEnvStatus() ReadyEnvSnapshot              { return f.envStatus }
func (f *fakeHost) ReadyProject(locales.Messages) ReadyProjectSnapshot { return f.proj }
func (f *fakeHost) MobileReadyStatus() MobileReadySnapshot        { return f.mobileReady }
func (f *fakeHost) OpenMobileQRScanner()                          {}
func (f *fakeHost) PairRemoteHostFromClipboard(string)            {}
func (f *fakeHost) OpenAddRemoteHostModal()                       {}
func (f *fakeHost) OpenProjectPicker(string)                      {}
func (f *fakeHost) AddProjectFromDir(string)                      {}
func (f *fakeHost) OpenProjectPickerWithDone(func())              {}
func (f *fakeHost) ShortcutDisplayFor(id string) string           { return f.shortcuts[id] }
func (f *fakeHost) ShortcutBindingFor(id string) (ui.Modifiers, ui.Key, bool) {
	b, ok := f.bindings[id]
	return b.mods, b.key, ok
}
func (f *fakeHost) ScreensaverSessionSummary() ScreensaverSummary { return f.summary }
func (f *fakeHost) EnsureWindowChrome() windowchrome.Service      { return nil }
func (f *fakeHost) MainWindow() *mygo.Window                      { return nil }
func (f *fakeHost) AuxiliaryWindows() []*mygo.Window              { return nil }
