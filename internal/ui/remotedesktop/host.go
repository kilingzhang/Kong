package remotedesktop

import (
	"context"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/client/gateway"
	"kong/internal/kongproto"
	"kong/internal/transport/meshconn"
	"kong/internal/transport/sshaskpass"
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
	ActiveEndpoint string
	IrohPathKind   string
	Connected      bool
	Connecting     bool
}

// CloudHostEntry represents one iCloud Mesh peer entry used to enrich direct-dial credentials.
type CloudHostEntry struct {
	HostID          string
	Label           string
	Endpoints       []string
	TLSFingerprint  string
	IrohRelayURL    string
	IrohDirectAddrs []string
	Token           string
	RelayURL        string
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
	ServerTLSFP    string
	ServerIrohURL  string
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
	ClientLabelLookup() func(context.Context) string
	LocalNetSnapshot() meshconn.LocalNetSnapshot
	FetchICloudPeerHosts(ctx context.Context)
	AskpassHandlerForHost(hostID, label string) sshaskpass.PromptHandler
	P2PDialFor(rec kongproto.HostRecord, ep string) func(context.Context) (meshconn.P2PDialResult, error)
	IngressHostSnapshot() IngressHostSnapshot
	HostEnrichmentSnapshot() HostEnrichmentSnapshot
	PersistPairedHost(rec kongproto.HostRecord)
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
	ActiveSessionReplyNotice(tx locales.Messages) (label string, sessionID string, active bool)
	SendSnapshotToActiveSession(pngBytes []byte, windowTitle string) bool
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
	IsToolbarItemHidden(id string) bool
	ToggleToolbarItemHidden(id string)
	CloseWindowAction() string
	KeepBackgroundFullFPS() bool
	SetKeepBackgroundFullFPS(enabled bool)
	AutoPiPOnMinimize() bool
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
	EmbeddedPanelPort
	PrefsAndLocalePort
	AppLifecyclePort
}
