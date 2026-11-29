package shell

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	"kong/internal/windowchrome"
	"kong/locales"
)

// OverlayFrame bundles theme, palette, metrics, and window titlebar geometry
// passed into onboarding and screensaver overlay renders.
type OverlayFrame struct {
	Theme    *ui.Theme
	Palette  kit.Palette
	Metrics  kit.UIMetrics
	BarH     float32
	TitleBar ui.TitleBar
}

// ReadyEnvSnapshot describes local coding agent and server readiness for
// onboarding Step 3 without exposing internal agent state to internal/ui/shell.
type ReadyEnvSnapshot struct {
	DaemonLoaded    bool
	CodexState      string // "", "missing", "auth_needed", "ready"
	AgyLoaded       bool
	AgyState        string // "", "optional", "auth_needed", "ready"
	ServerConnected bool
}

// ReadyProjectSnapshot describes the currently active workspace project summary
// rendered on desktop onboarding Step 3.
type ReadyProjectSnapshot struct {
	Count    int
	Name     string
	RootPath string
}

// MobileReadySnapshot summarizes saved or connected remote hosts for mobile onboarding.
type MobileReadySnapshot struct {
	ConnectedCount int
}

// ScreensaverSummary summarizes active sessions and pending approval requests
// displayed inside the screensaver HUD.
type ScreensaverSummary struct {
	RunningCount          int
	PendingTotal          int
	FirstPendingSessionID string
}

// AppearanceChoiceSpec configures one scheme card rendered by Host.RenderAppearanceChoice.
type AppearanceChoiceSpec struct {
	Palette       kit.Palette
	Key           string
	Label         string
	SchemeIdx     int
	Selected      bool
	PreviewHeight float32
	OnSelect      func()
}

// Host supplies application services needed by onboarding, screensaver,
// layout guides, and the Metal performance HUD without cross-feature imports.
type Host interface {
	Prefs() *prefs.Preferences
	Messages(c *ui.Context) locales.Messages
	EffectiveLocale(c *ui.Context) string

	IsDesktopPlatform() bool
	UseTouchUI(c *ui.Context) bool
	TouchControlSize(c *ui.Context, base float32) float32
	TouchHapticLight(c *ui.Context)
	TouchHapticMedium(c *ui.Context)
	TouchHapticSelection(c *ui.Context)
	GestureNavAnim(c *ui.Context) ui.Animation
	GestureSheetAnim(c *ui.Context) ui.Animation
	Viewport() kit.ViewportProfile
	UpdateViewportProfile(c *ui.Context) kit.ViewportProfile
	EffectiveSidebarWidth(winW float32) float32

	MaterialPtr() *int
	MotionPtr() *int
	MotionSegPtr() *int
	MotionDisabled(c *ui.Context) bool
	IsMainSurfaceHidden(c *ui.Context) bool
	IsBackgrounded() bool
	MainWindowFullScreen() bool
	ToggleMainWindowFullScreen()
	IsCanary() bool
	RuntimeReady() bool
	PersistSettings() bool
	DefaultTitleBarHeight() float32

	PreferencesChanged()
	SetLanguage(lang string)
	RefreshMain()
	OpenMainWindow()
	InvalidateSettingsWindow()
	CloseQuickPalette()
	MarkVisibleActiveSessionRead()
	SyncScreensaverMenus(open bool)
	BindActivePaneToSession(sessionID string)

	LanguageSelectOptions(tx locales.Messages) []kit.SelectOption
	RenderAppearanceChoice(c *ui.Context, spec AppearanceChoiceSpec)
	CurrentAppIconBadge() ui.ImageSource
	SparkIcon() kit.IconRef
	FolderIcon() kit.IconRef
	ForwardIcon() kit.IconRef

	BootstrapOnboardingDismissed() (dismissed bool, hasStore bool)
	SetBootstrapOnboardingDismissed(v bool)
	IsReleaseBuild() bool
	PushLocalOnboardingCompletedAsync()
	ReadyEnvStatus() ReadyEnvSnapshot
	ReadyProject(tx locales.Messages) ReadyProjectSnapshot
	MobileReadyStatus() MobileReadySnapshot

	OpenMobileQRScanner()
	PairRemoteHostFromClipboard(text string)
	OpenAddRemoteHostModal()
	OpenProjectPicker(targetBlockID string)
	AddProjectFromDir(dirPath string)
	OpenProjectPickerWithDone(onDone func())

	ShortcutDisplayFor(id string) string
	ShortcutBindingFor(id string) (ui.Modifiers, ui.Key, bool)

	ScreensaverSessionSummary() ScreensaverSummary

	EnsureWindowChrome() windowchrome.Service
	MainWindow() *mygo.Window
	AuxiliaryWindows() []*mygo.Window
}
