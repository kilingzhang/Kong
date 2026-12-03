// Active spec: docs/specs/extensions.md
package extensions

import (
	"context"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
)

// NodeCallClient calls JSON-RPC methods on a target server node.
type NodeCallClient interface {
	Call(ctx context.Context, method string, params, out any) (uint64, error)
}

// ArtifactPreview identifies an extension artifact preview anchored to a chat block.
type ArtifactPreview struct {
	AnchorBlockID string
	ServerID      string
	Card          agentproto.ArtifactCardMeta
	viewQuery     string
}

func (p *ArtifactPreview) artifactSubpath() string {
	if p.Card.Kind == "library" {
		return ""
	}
	return p.Card.Kind + "/" + p.Card.Slug
}

// SameArtifact reports whether two previews address the same extension artifact.
func (p *ArtifactPreview) SameArtifact(other *ArtifactPreview) bool {
	return p != nil && other != nil && p.ServerID == other.ServerID && p.Card.PluginID == other.Card.PluginID &&
		p.Card.SessionID == other.Card.SessionID && p.Card.ProjectRoot == other.Card.ProjectRoot &&
		p.Card.Kind == other.Card.Kind && p.Card.Slug == other.Card.Slug
}

// PageSurface holds live WebView state shared across standalone action windows,
// mobile fullscreen previews, inline Artideck cards, and right-panel tabs.
type PageSurface struct {
	Title                       string
	RelPath                     string
	BrowserURL                  string
	BrowserDraft                string
	BrowserErr                  string
	BrowserNodeID               string
	BrowserAnchorBlockID        string
	BrowserBridgeNodeID         string
	BrowserBridgePort           int
	BrowserBridgedOrigin        string
	BrowserBridgedLogicalOrigin string
	BrowserWindow               *mygo.Window // standalone host; embedded surfaces belong to the main window
	SidebarAction          *kongrpc.ExtensionSidebarAction
	BrowserView            *mygo.WebView
	BrowserRefreshing      bool
	BrowserCrashRecoveries int
	ExtensionPreview       *ArtifactPreview
	ExtensionPreviewCancel context.CancelFunc
	ExtensionTicketErr     bool
	ExtensionLocale        string
	InlineArtideck         *InlineArtideckPreview
}

// ActionWindowKey identifies a standalone sidebar extension action window.
type ActionWindowKey struct {
	PluginID string
	ActionID string
}

// CatalogSnapshot summarizes extension catalog, status, busy, error, and doctor state.
type CatalogSnapshot struct {
	Loaded         bool
	Catalog        []kongrpc.OfficialCatalogEntry
	Installed      []kongrpc.ExtensionStatusInfo
	BusyID         string
	BusyAction     string
	ErrPluginID    string
	ErrText        string
	DoctorPluginID string
	DoctorHealthy  bool
	DoctorChecks   []kongrpc.PluginDoctorCheck
}

// InlineArtideckKey uniquely identifies an inline Artideck document or artboard per session.
type InlineArtideckKey struct {
	ServerID    string
	SessionID   string
	ProjectRoot string
	Kind        string
	Slug        string
}

// InlineArtideckRevision tracks review submission state changes for disclosure resets.
type InlineArtideckRevision struct {
	Round         int
	Submitted     bool
	ReceiptID     string
	SubmittedAtMs int64
}

// InlineArtideckChoice records manual open/dismiss selection for a session's inline preview.
type InlineArtideckChoice struct {
	Open          InlineArtideckKey
	Dismissed     InlineArtideckKey
	Revision      InlineArtideckRevision
	Latest        InlineArtideckReview
	RevealBlockID string
}

// InlineArtideckReview pairs an inline Artideck key with its review revision.
type InlineArtideckReview struct {
	Key      InlineArtideckKey
	Revision InlineArtideckRevision
}

// InlineArtideckPreview caches an inline Artideck page surface and drag-resize state.
type InlineArtideckPreview struct {
	Key              InlineArtideckKey
	Surface          *PageSurface
	RightPanelID     string
	Fullscreen       bool
	LastUsed         uint64
	CustomHeight     float32
	resizeDragBase   float32
	resizeStartY     float32
	resizeLastY      float32
	resizeLastMoveAt time.Time
	resizeMoving     bool
	resizing         bool
}

// InlineArtideckState stores per-session disclosure choices and cached previews.
type InlineArtideckState struct {
	Choices  map[string]InlineArtideckChoice
	Previews map[InlineArtideckKey]*InlineArtideckPreview
	titles   map[string]string
	sequence uint64
}

// Host provides narrow shell, workspace, session, and RPC bridges to Controller.
type Host interface {
	PostUIUpdate(fn func())
	RunServerMain(fn func())
	InvalidateAllWindows()
	RuntimeReady() bool
	IsDarkTheme() bool
	IsDesktopPlatform() bool
	UseTouchUI(c *ui.Context) bool
	MotionDisabled(c *ui.Context) bool
	WindowMinimizedOrBackgrounded() bool
	Messages() locales.Messages
	MessagesForContext(c *ui.Context) locales.Messages
	CurrentLocale() string
	ThemePalette(dark bool, cs kit.Palette) kit.Palette
	SidebarChromeIconTone(t *ui.Theme, p kit.Palette, active bool) ui.Color
	TouchHapticSelection(c *ui.Context)
	DismissCompactSidebar()
	QueueErrorToast(title, body string)
	ShowMainWindow()
	OpenExternalURL(rawURL string)

	CanOpenInLocalHostShell(serverID string) bool
	SyncWindowFullScreenSpace(w *mygo.Window)
	BlockInfo(blockID string) (exists bool, sessionID, workspaceServerID string)
	BlockEffectiveProjectRoot(blockID string) string
	BlockVisibleForInlineArtideck(blockID string) bool
	RightPanelOwningSubBlock(blockID string) (rpBlockID string, activeMatches bool)
	ChatViewportInfo(blockID string) (availH float32, dockedComposer bool, composerH float32)
	UnpinChatBottom(blockID string)

	SessionLatestArtideckCard(sessionID string) *agentproto.ArtifactCardMeta
	SessionHasArtideckReviews(sessionID string) bool
	SessionArtideckReviewCard(sessionID, kind, slug string) *agentproto.ArtifactCardMeta

	RightPanelPages() []*PageSurface
	OpenRightPanelBrowserPage(anchorBlockID string, page *PageSurface) string
	OpenRightPanelSurfaceWithPreview(anchorBlockID, url string, preview *ArtifactPreview) string
	CloseRightPanelPage(rightPanelID string, page *PageSurface)
	CloseExtensionRightPanelTabs(pluginID string)
	NavigateBrowserPage(page *PageSurface, rawURL string)
	ReloadBrowserPage(page *PageSurface)
	DestroyPageResources(page *PageSurface)

	HasControlBackendFor(serverID string) bool
	CallServerNode(ctx context.Context, serverID, method string, params, out any) (uint64, error)
	CaptureServerNodeCall(serverID string) func(context.Context, string, any, any) (uint64, error)
	ExtensionCatalogForServer(serverID string) (installed []kongrpc.ExtensionStatusInfo, loaded bool)
	HasGateway() bool
	CallGatewayLocal(ctx context.Context, method string, params, out any) (uint64, error)
	MainWindow() *mygo.Window
	HasActiveKongdClient() bool
	TargetNodeID(serverID string) string
	EnsureLoopbackPortURL(nodeID string, port int, subpath string) (string, error)
	CloseLoopbackPort(nodeID string, port int)
	EnsureExtURL(serverID string, req kongrpc.PluginIssueViewTicketInput, ticket kongrpc.PluginIssueViewTicketOutput) (string, error)
	SetBridgeLocale(locale string)
	CloseExtServerPlugin(serverID, pluginID string)
	CloseExtOrigin(origin string)
	InvalidateAgentSkillsForServer(serverID string)
	SetServerPlugins(plugins []kongproto.PluginInfo)

	SettingsMutationServerIDs() []string
	FanOutDeviceMutationTimeout(sids []string, timeout time.Duration, fn func(ctx context.Context, sid string) error)
	SetRemoteExtensionSetting(serverID, pluginID, key, value string)
	ClearRemoteExtensionError(serverID string)
	SetRemoteExtensionError(serverID, pluginID, errText string)
	ApplyRemoteExtensionCatalog(serverID string, extensions []kongrpc.ExtensionStatusInfo, catalog []kongrpc.OfficialCatalogEntry)
}

// Controller owns client extension catalog state, action windows, and preview surfaces.
type Controller struct {
	host Host

	loaded         bool
	extensions     []kongrpc.ExtensionStatusInfo
	catalog        []kongrpc.OfficialCatalogEntry
	busyID         string
	busyAction     string
	configureSeq   uint64
	errText        string
	errPluginID    string
	doctorPluginID string
	doctorHealthy  bool
	doctorChecks   []kongrpc.PluginDoctorCheck

	MobilePreview     *PageSurface
	MobilePreviewBack []*PageSurface
	InlineArtideck    InlineArtideckState
	ActionWindows     map[ActionWindowKey]*PageSurface
}

// New constructs an extensions Controller backed by host.
func New(host Host) *Controller {
	return &Controller{host: host}
}
