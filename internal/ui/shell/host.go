package shell

import (
	"context"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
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

// ProjectRedaction describes a project root path to mask in crash logs and feedback bundles.
type ProjectRedaction struct {
	ID       string
	RootPath string
}

// CrashEnvContext supplies filesystem locations and workspace projects inspected
// for pending crash logs without pulling root diagnostics state into shell.
type CrashEnvContext struct {
	StateDir string
	CrashDir string
	Home     string
	Projects []ProjectRedaction
}

// AdaptiveDialogPanelOpts configures responsive dialog vs bottom-sheet styling.
type AdaptiveDialogPanelOpts struct {
	Sheet         bool
	BorderColor   ui.Color
	DesktopRadius float32
	TopPad        float32
	HorizPad      float32
	BottomPad     float32
}

// AdaptiveSheetGestureOpts configures drag-to-dismiss behavior for adaptive dialogs.
type AdaptiveSheetGestureOpts struct {
	Key         string
	Sheet       bool
	Open        *bool
	OnDismiss   func()
	BaseAlpha   float32
	BorderColor ui.Color
}

// FeedbackPreviewRequest carries decoded thumbnail metadata to open lightbox preview.
type FeedbackPreviewRequest struct {
	AttID            string
	AttName          string
	Src              ui.ImageSource
	Width            int
	Height           int
	Size             int64
	GIFData          []byte
	InSettingsWindow bool
}

// MarkdownRichTokensRequest configures interactive markdown tokens on opts.
type MarkdownRichTokensRequest struct {
	Opts        *markdown.Options
	GetServices func() ui.Services
	GetTx       func() locales.Messages
	Dark        bool
	Palette     kit.Palette
}

// MarkdownToneColors supplies theme colors for release-notes markdown rendering.
type MarkdownToneColors struct {
	Secondary  ui.Color
	CardBg     ui.Color
	CardBorder ui.Color
}

// Host supplies application services needed by onboarding, screensaver,
// layout guides, Metal HUD, notifications, toasts, feedback, and updates
// without cross-feature imports.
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
	AllowQuit() bool
	AllowQuitBeforeRelaunch()

	PreferencesChanged()
	SetLanguage(lang string)
	RefreshMain()
	OpenMainWindow()
	OpenSettings()
	UnhideForSettings()
	InvalidateSettingsWindow()
	InvalidateAllWindows()
	CloseQuickPalette()
	MarkVisibleActiveSessionRead()
	SyncScreensaverMenus(open bool)
	BindActivePaneToSession(sessionID string)
	RunOnMain(fn func())
	RunHubUIUpdate(fn func())

	LanguageSelectOptions(tx locales.Messages) []kit.SelectOption
	RenderAppearanceChoice(c *ui.Context, spec AppearanceChoiceSpec)
	CurrentAppIconBadge() ui.ImageSource
	SparkIcon() kit.IconRef
	FolderIcon() kit.IconRef
	ForwardIcon() kit.IconRef
	PaperclipIcon() kit.IconRef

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
	ShortcutMenuAccelerator(id string) string

	ScreensaverSessionSummary() ScreensaverSummary

	EnsureWindowChrome() windowchrome.Service
	MainWindow() *mygo.Window
	SettingsWindow() *mygo.Window
	AuxiliaryWindows() []*mygo.Window

	SessionNotifyTarget(sessionID string) (title string, ok bool)
	NotificationPositionLabel(tx locales.Messages, pos int) string
	FormatAndRecordErrorToast(err error) string

	DefaultAppVersion() string
	CoreBuildID() string
	OSVersion() string
	CurrentLocale() string
	FeedbackEndpointDefaults() (defaultURL, defaultToken string)
	DiagnosticsCrashContext() CrashEnvContext
	BuildFeedbackDiagnosticsText() string
	ExportMobileCapture(ctx context.Context, kind string) (string, error)
	OpenFeedbackImagePreview(req FeedbackPreviewRequest)
	OpenFeedbackEditor(attID string)
	HasOpenMediaModal() bool
	ConfigureAdaptiveDialog(c *ui.Context, backdrop, panel ui.Element, maxW float32) (sheet bool, bodyMaxH float32)
	StyleAdaptiveDialogPanel(c *ui.Context, panel ui.Element, opts AdaptiveDialogPanelOpts)
	BindAdaptiveSheetGesture(c *ui.Context, backdrop, panel ui.Element, opts AdaptiveSheetGestureOpts) bool
	BindFeedbackAttachmentPicker(c *ui.Context, p kit.Palette, btn ui.Element)

	OnPowerResumeCLICheck()
	IsGeneralUpdateSettingsVisible() bool
	NavigateToUpdateSettings()
	SyncTrayMenu()
	HasActiveLocalAgentTurn() bool
	FlushComposerDraftsNow()
	ConfigureMarkdownRichTokens(req MarkdownRichTokensRequest)
	UpdaterMarkdownTones(t *ui.Theme, p kit.Palette) MarkdownToneColors
	UIFontFamily() string
	MonoFontFamily() string
}
