package shell

import (
	"context"
	"time"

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
	Key              string
	Sheet            bool
	Open             *bool
	OnDismiss        func()
	BaseAlpha        float32
	BorderColor      ui.Color
	DragHeaderHeight float32
	TrackUnderlay    bool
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

// TrayServerSnapshot summarizes local/remote server connection status and endpoints
// displayed in the native tray menu, custom tray panel, and debug summaries.
type TrayServerSnapshot struct {
	Connected      bool
	Running        bool
	CanAddDevice   bool
	UpdatePending  bool
	Transition     string // "", "connecting", "busy", "stopping"
	IsLocalUnix    bool
	Version        string
	PID            int
	StartedAt      time.Time
	SocketPath     string
	Endpoint       string
	NetworkAddress string
	StateDir       string
	LastError      string
}

// LaunchEnvSnapshot exposes active slot and fallback metadata without importing launch slot internals.
type LaunchEnvSnapshot struct {
	Slot               string
	BootFallbackReason string
}

// ServerUpdateSnapshot exposes local server runtime fields needed to evaluate
// and prompt for pending server domain updates.
type ServerUpdateSnapshot struct {
	Connected  bool
	Connecting bool
	// Outdated marks a running server from before this protocol: not
	// connected, but known from its status page (ActiveTurns,
	// ScreenViewers, ControlLeases, ServerDomain), and replaceable.
	Outdated      bool
	Stopping      bool
	ActiveTurns   int
	ScreenViewers int
	ControlLeases int
	IndexLoaded   bool
	ServerDomain  string
}

// RenderEnvSnapshot captures root window presentation flags for render diagnostics.
type RenderEnvSnapshot struct {
	AppliedVibrancy string
	FullScreen      bool
	WindowMinimized bool
}

// DiagnosticAppSnapshot captures sanitized workspace, server, and session state for diagnostic bundles.
type DiagnosticAppSnapshot struct {
	CapturedAt    time.Time
	AppVersion    string
	CoreBuildID   string
	Slot          string
	Fallback      string
	UpgradedFrom  string
	StateDir      string
	ServerLogPath string
	CrashDir      string
	ProjectRoots  []ProjectRedaction
	Prefs         prefs.Preferences
	Appearance    map[string]any
	Server        map[string]any
	Workspace     []DiagnosticWindowSummary
	Sessions      []DiagnosticSessionSummary
}

// DiagnosticWindowSummary describes one workspace window inside a diagnostic bundle.
type DiagnosticWindowSummary struct {
	ID             string                   `json:"id"`
	Active         bool                     `json:"active"`
	FocusedBlockID string                   `json:"focused_block_id,omitempty"`
	ZoomedBlockID  string                   `json:"zoomed_block_id,omitempty"`
	Layers         []DiagnosticLayerSummary `json:"layers"`
}

// DiagnosticLayerSummary describes one workspace layer inside a diagnostic bundle.
type DiagnosticLayerSummary struct {
	ID        string                  `json:"id"`
	Kind      string                  `json:"kind"`
	Minimized bool                    `json:"minimized,omitempty"`
	Bounds    [4]float32              `json:"bounds,omitempty"`
	Panes     []DiagnosticPaneSummary `json:"panes"`
}

// DiagnosticPaneSummary describes one workspace pane inside a diagnostic bundle.
type DiagnosticPaneSummary struct {
	BlockID        string  `json:"block_id"`
	Kind           string  `json:"kind"`
	SessionID      string  `json:"session_id,omitempty"`
	ThreadID       string  `json:"thread_id,omitempty"`
	AgentSessionID string  `json:"agent_session_id,omitempty"`
	ProjectID      string  `json:"project_id,omitempty"`
	HasFilePreview bool    `json:"has_file_preview,omitempty"`
	TerminalID     string  `json:"terminal_id,omitempty"`
	Width          float32 `json:"width,omitempty"`
	Height         float32 `json:"height,omitempty"`
	ScrollY        float32 `json:"scroll_y,omitempty"`
	ScrollMaxY     float32 `json:"scroll_max_y,omitempty"`
	Scrolling      bool    `json:"scrolling,omitempty"`
	PinnedBottom   bool    `json:"pinned_bottom,omitempty"`
}

// DiagnosticTurnSummary describes per-turn metrics inside a diagnostic bundle.
type DiagnosticTurnSummary struct {
	TurnID         string         `json:"turn_id"`
	Status         string         `json:"status,omitempty"`
	Items          int            `json:"items"`
	ItemKindCounts map[string]int `json:"item_kind_counts,omitempty"`
	HasAnswer      bool           `json:"has_answer"`
	AnswerLen      int            `json:"answer_len,omitempty"`
	EmptyAnswers   int            `json:"empty_answers,omitempty"`
	LastItemKind   string         `json:"last_item_kind,omitempty"`
	DurationMs     int64          `json:"duration_ms,omitempty"`
}

// DiagnosticSessionSummary describes one coding session inside a diagnostic bundle.
type DiagnosticSessionSummary struct {
	SessionID       string                  `json:"session_id"`
	ThreadID        string                  `json:"thread_id,omitempty"`
	CopyID          string                  `json:"copy_id"`
	ProjectID       string                  `json:"project_id"`
	Engine          string                  `json:"engine,omitempty"`
	Role            string                  `json:"role,omitempty"`
	Model           string                  `json:"model,omitempty"`
	ReasoningEffort string                  `json:"reasoning_effort,omitempty"`
	SandboxMode     string                  `json:"sandbox_mode,omitempty"`
	Status          string                  `json:"status"`
	CreatedAt       int64                   `json:"created_at"`
	UpdatedAt       int64                   `json:"updated_at"`
	Pinned          bool                    `json:"pinned,omitempty"`
	Settled         bool                    `json:"settled,omitempty"`
	Archived        bool                    `json:"archived,omitempty"`
	Hydrated        bool                    `json:"hydrated,omitempty"`
	Truncated       bool                    `json:"truncated,omitempty"`
	Interrupted     bool                    `json:"interrupted,omitempty"`
	ItemCount       int                     `json:"item_count,omitempty"`
	ItemKindCounts  map[string]int          `json:"item_kind_counts,omitempty"`
	LastItemKind    string                  `json:"last_item_kind,omitempty"`
	LastItemStatus  string                  `json:"last_item_status,omitempty"`
	PendingRequests int                     `json:"pending_requests,omitempty"`
	WarningCount    int                     `json:"warning_count,omitempty"`
	RetryNotice     string                  `json:"retry_notice,omitempty"`
	LastError       string                  `json:"last_error,omitempty"`
	TurnCount       int                     `json:"turn_count,omitempty"`
	AnswerCount     int                     `json:"answer_count,omitempty"`
	EmptyAnswer     int                     `json:"empty_answer_count,omitempty"`
	ActiveTurnID    string                  `json:"active_turn_id,omitempty"`
	LatestTurnID    string                  `json:"latest_turn_id,omitempty"`
	ItemTail        string                  `json:"item_tail,omitempty"`
	Turns           []DiagnosticTurnSummary `json:"turns,omitempty"`
}

// Host supplies application services needed by onboarding, screensaver,
// layout guides, Metal HUD, notifications, toasts, feedback, updates, tray,
// and diagnostics without cross-feature imports.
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
	OpenSettingsOnPage()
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
	ThemePaletteNoPreview(dark bool, base kit.Palette) kit.Palette
	ReinstallApplicationMenu()
	ClearAppIconErrors()
	SetAppIconError(kind string, err error)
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
	JoinWithLink(text string)
	// RenderDevicesConnect renders the Connect panel (docs/specs/devices.md
	// 3.4) inline.
	RenderDevicesConnect(c *ui.Context, p kit.Palette)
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
	// UnreadBotCount counts the bots with something unread, for the Dock badge.
	UnreadBotCount() int
	NotificationPositionLabel(tx locales.Messages, pos int) string
	FormatAppError(err error) string

	DefaultAppVersion() string
	CoreBuildID() string
	ServerDomain() string
	CurrentLocale() string
	FeedbackEndpointDefaults() (defaultURL, defaultToken string)
	ActiveProjectRedactions() []ProjectRedaction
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
	HasActiveLocalAgentTurn() bool
	FlushComposerDraftsNow()
	ConfigureMarkdownRichTokens(req MarkdownRichTokensRequest)
	UpdaterMarkdownTones(t *ui.Theme, p kit.Palette) MarkdownToneColors
	UIFontFamily() string
	MonoFontFamily() string

	TrayServerSnapshot() TrayServerSnapshot
	LaunchEnv() LaunchEnvSnapshot
	RenderEnv() RenderEnvSnapshot
	ServerStateDir() string
	RecoverAfterUIUpdateDrop(dropped uint64)
	ShowDevicesSettings()
	OpenAddDevice()
	ConnectServerAsync()
	ConfirmStopServer()
	ConfirmRestartServer()
	ServerUpdateSnapshot() ServerUpdateSnapshot
	LocalServerActiveTurns() int
	MarkServerUpdateFailed()
	StopServerForUpdate(force bool)
	RefreshServerStatus()
	OpenUsageFromTray()
	OpenSettingsFromTray()
	QuitFromTray()
	ResidentRemoteDesktops() []TrayRemoteDesktopItem
	FocusRemoteDesktopSession(key string)
	ToggleRemoteDesktopPiP(key string)
	DisconnectRemoteDesktopSession(key string)
	TrayTriageItems(limit int) ([]TrayTriageItem, int)
	ExecuteTrayTriageAction(act TrayTriageAction)
	OpenDecisionDeckFromTray()

	ClientDataDirFallback() string
	ApplyTheme(c *ui.Context) (*ui.Theme, kit.Palette, kit.UIMetrics)
	EffectiveSettingsTargetIsLocal() bool
	FakeAgentSessionIDs() []string
	ResetFakeAgentSessions()
	ClearFakeEngineComposerOverrides()
	RefreshFakeProviderStatusAsync()
	FakeAgentSandboxFlag() *bool
	CaptureDiagnosticAppSnapshot() DiagnosticAppSnapshot
	SetDiagnosticsExportError(err error)
	ClearDiagnosticsExportError()
	DefaultOpenInApp() string
}
