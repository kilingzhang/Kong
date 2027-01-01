package remotedesktop

import (
	"context"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/client/gateway"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// QuickInput is a user-defined Remote Desktop quick-text snippet.
type QuickInput struct {
	ID    string
	Label string
	Text  string
}

// HostConnInfo summarizes control-plane transport state for one remote host.
type HostConnInfo struct {
	// LinkPath is the path the link to the computer takes: "lan", "direct",
	// "tailnet", "relay", or "ssh".
	LinkPath   string
	Connected  bool
	Connecting bool
	// LastSeenMs is when a computer that is out of reach was last there.
	LastSeenMs int64
	Wake       gateway.WakeState
}

// CloudHostEntry represents one iCloud Mesh peer entry used to enrich direct-dial credentials.
type CloudHostEntry struct {
	HostID          string
	Label           string
	Endpoints       []string
	IrohRelayURLs   []string
	IrohDirectAddrs []string
	Card            kongproto.NodeCard
}

// IngressHostSnapshot captures mobile ingress gateway metadata needed for direct desktop dial.
type IngressHostSnapshot struct {
	Store          *gateway.BootstrapGatewayStore
	ActiveID       string
	ActiveLabel    string
	ServerHostID   string
	ServerLabel    string
	ServerNodeCard *kongproto.NodeCard
	// ServerRelays are the relays the ingress server holds.
	ServerRelays []string
}

// HostEnrichmentSnapshot holds local gateway/iCloud caches used to fill redacted peer credentials.
type HostEnrichmentSnapshot struct {
	Store         *gateway.BootstrapGatewayStore
	GatewayHosts  []kongproto.HostRecord
	CloudRegistry []CloudHostEntry
}

// AdaptiveDialogConfig describes styling and bottom-sheet dismiss behavior for an adaptive modal.
type AdaptiveDialogConfig struct {
	Key              string
	MaxWidth         float32
	BorderColor      ui.Color
	DesktopRadius    float32
	TopPad           float32
	HorizPad         float32
	BottomPad        float32
	Open             *bool
	OnDismiss        func()
	BaseAlpha        float32
	DragHeaderHeight float32
	TrackUnderlay    bool
}

// EmbeddedSurfaceOpts parameterizes rendering Remote Desktop inside a Right Panel split tab.
type EmbeddedSurfaceOpts struct {
	Palette      kit.Palette
	Tx           locales.Messages
	RightPanelID string
	SurfaceID    string
	ContentPaneW float32
	SetTitle     func(string)
	OnClose      func()
	OnPopOut     func()
}

// HostTransportPort provides gateway discovery, credentials, and encrypted dial primitives.
type HostTransportPort interface {
	StateDir() string
	RemoteHostsSnapshot() []kongproto.HostRecord
	HostConnSnapshot(hostID string) (HostConnInfo, bool)
	// WakeHost wakes a computer that is out of reach, when another of the
	// user's computers can.
	WakeHost(hostID string)
	ClientLabelLookup() func(context.Context) string
	IngressHostSnapshot() IngressHostSnapshot
	HostEnrichmentSnapshot() HostEnrichmentSnapshot
	AppleSharePassword(hostKey string) string
	SaveAppleSharePassword(hostKey, password string) error
	DeleteAppleSharePassword(hostKey string) error
	SaveHostRemoteDesktopPrefs(rec kongproto.HostRecord)
}

// ShellWindowPort abstracts platform windows, UI scheduling, themes, and adaptive dialogs.
type ShellWindowPort interface {
	IsDesktopPlatform() bool
	PhoneWorkspace() bool
	ViewportSize(c *ui.Context) (w, h float32)
	MotionDisabled(c *ui.Context) bool
	TouchControlSize(c *ui.Context, desktop float32) float32
	ThemePalette(dark bool, base kit.Palette) kit.Palette
	PostHubUIUpdate(fn func())
	RunHubUIUpdate(fn func())
	DeferInvalidate() bool
	InvalidateAllWindows()
	BlurFocusedInputs(c *ui.Context)
	MarkVisibleActiveSessionRead()
	OpenSettingsCategory(id string)
	CloseInWindowSettings()
	MainWindow() *mygo.Window
	DedicatedWindow() *mygo.Window
	SettingsWindow() *mygo.Window
	// HasDedicatedWindow reports whether the screen's own window exists, shown
	// or put away.
	HasDedicatedWindow() bool
	OpenDedicatedWindow(title string) bool
	CloseDedicatedWindow()
	// SetDedicatedWindowControlsHidden hides the window's own title bar
	// buttons, which would otherwise sit on the mini monitor's picture.
	SetDedicatedWindowControlsHidden(hidden bool)
	ToggleDedicatedFullScreen()
	IsDedicatedFullScreen() bool
	ResizeDedicatedWindowToAspect(frameW, frameH int)
	QueueToast(kind, title, body string)
	RecordDiagnostic(category, event string, fields map[string]any)
	BindAdaptiveDialog(c *ui.Context, backdrop, panel ui.Element, cfg AdaptiveDialogConfig) (sheet bool, bodyMaxH float32, dismissed bool)
	// ChatBehind reports whether a chat lies behind the computer's screen, and
	// whether something new waits in it.
	ChatBehind() (open, news bool)
	SendSnapshotToActiveSession(pngBytes []byte, windowTitle string) bool
	// PickPhotos and PickFiles ask for things on this device and hand on what
	// the user chose.
	PickPhotos(receive func(paths []string))
	PickFiles(receive func(paths []string))
	// SetStatusBarHidden hides the phone's own line of clock and battery, whose
	// place the screen of a computer uses.
	SetStatusBarHidden(hidden bool)
}

// DictationProblem says why speech did not become text.
type DictationProblem string

const (
	DictationNoMicrophone DictationProblem = "microphone"
	DictationNoSpeech     DictationProblem = "speech"
	DictationFailed       DictationProblem = "failed"
)

// DictationUpdate is what has been heard so far.
type DictationUpdate struct {
	Words string
	// Level is how loud it is, from 0 to 1.
	Level float64
	// Done is set once Words is complete.
	Done    bool
	Problem DictationProblem
}

// Dictation is one time of listening.
type Dictation interface {
	// Finish ends listening. The last update follows with the complete words.
	Finish()
	Cancel()
}

// DictationPort turns what the user says into text on this device.
type DictationPort interface {
	DictationAvailable() bool
	// StartDictation listens until the user is done. on may run on any
	// goroutine.
	StartDictation(on func(DictationUpdate)) Dictation
	OpenDictationSettings(problem DictationProblem)
}

// ScreenAppPort runs computers' screens as apps of their own.
type ScreenAppPort interface {
	// ScreenAppsAvailable reports whether screens can have their own apps: on a
	// desktop, outside a screen app.
	ScreenAppsAvailable() bool
	// StartScreenApp starts rec's app. onExit runs on the UI thread once the
	// app has gone.
	StartScreenApp(rec kongproto.HostRecord, onExit func()) (ScreenApp, error)
	// MainAppDock asks the main app to take this screen into its side panel; it
	// is nil outside a screen app.
	MainAppDock() func()
	// OpensInPanel reports whether the user keeps a computer in the side panel.
	OpensInPanel(key string) bool
	SetOpensInPanel(key string, inPanel bool)
}

// EmbeddedPanelPort coordinates embedding Remote Desktop inside the workspace Right Panel.
type EmbeddedPanelPort interface {
	WorkspaceAnchorBlockID() string
	BlockServerID(blockID string) string
	EnsureEmbeddedTab(anchorBlockID, title string) (rpID, surfID string, ok bool)
	DetachEmbeddedTab(rpID, surfID string)
	IsEmbeddedTabVisible(rpID, surfID string) bool
	IsEmbeddedTabFocused(rpID string) bool
	FocusEmbeddedTab(rpID string) bool
}

// PrefsAndLocalePort exposes localization and Remote Desktop user preferences.
type PrefsAndLocalePort interface {
	Msg() locales.Messages
	Tx(c *ui.Context) locales.Messages
	EffectiveLocale(c *ui.Context) string
	MaxFPS() int
	SetMaxFPS(fps int)
	QuickInputs() []QuickInput
	AddQuickInput(label, text string)
	RemoveQuickInput(id string)
	// RemoteKeys is the row of keys the user made for an app. SetRemoteKeys
	// keeps one; nil gives the app Kong's own keys again.
	RemoteKeys(app string) ([]kongproto.RemoteKey, bool)
	SetRemoteKeys(app string, keys []kongproto.RemoteKey)
	IsToolbarItemHidden(id string) bool
	ToggleToolbarItemHidden(id string)
	CloseWindowAction() string
	KeepBackgroundFullFPS() bool
	SetKeepBackgroundFullFPS(enabled bool)
	AutoPiPOnMinimize() bool
	// AutoCover covers a computer's own screen while a phone controls it and
	// nobody else uses it.
	AutoCover() bool
	SetAutoCover(enabled bool)
}

// AppLifecyclePort reports whether the app has committed to quitting, so a
// window close ends its session rather than parking it.
type AppLifecyclePort interface {
	AppQuitting() bool
}

// Host is the complete shell port required by the Remote Desktop UI feature controller.
type Host interface {
	HostTransportPort
	ShellWindowPort
	ScreenAppPort
	DictationPort
	EmbeddedPanelPort
	PrefsAndLocalePort
	AppLifecyclePort
}
