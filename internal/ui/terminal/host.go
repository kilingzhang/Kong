package terminal

import (
	"context"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"

	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
)

// ClearIcon is the terminal clear-buffer icon rendered in terminal leaf headers.
var ClearIcon = kit.IconRef{
	Symbol:     "eraser",
	Weight:     sfsymbols.Medium,
	ActionSize: 15,
	SVG: ui.MustParseSVG([]byte(
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` +
			`<path d="m7.2 3.2 5.6 5.6-4.4 4.4H4.6L2.2 10.8a1.4 1.4 0 0 1 0-2L7.2 3.2z"/>` +
			`<path d="M5 6.4l4.6 4.6M8.4 13.2h5.1"/>` +
			`</svg>`,
	)),
}

// BlockMeta describes a workspace terminal pane block without coupling
// internal/ui/terminal to root layout structs.
type BlockMeta struct {
	BlockID        string
	TerminalID     string
	ServerID       string
	ProjectID      string
	AgentSessionID string
	Cwd            string
	Command        []string
}

// ActivityEvent mirrors the host activity feed entry emitted on terminal bells
// and OSC notifications.
type ActivityEvent struct {
	ID          string
	Title       string
	Body        string
	Status      string
	ActionLabel string
	OnAction    func()
}

// Host bridges internal/ui/terminal to root workspace layout, preferences,
// themes, shortcuts, gateway RPCs, and file-preview links.
type Host interface {
	MainWindow() *mygo.Window
	DesktopPlatform() bool
	UseTouchUI(c *ui.Context) bool
	MotionDisabled(c *ui.Context) bool
	TouchHapticLight(c *ui.Context)
	TouchHapticSelection(c *ui.Context)
	BlurFocusedInputs(c *ui.Context)

	Tx(c *ui.Context) locales.Messages
	Msg() locales.Messages
	Material() int
	TerminalPrefs() prefs.TerminalPreferences
	// CodeFontChoice is the font the person picked for code, "" for the
	// system's.
	CodeFontChoice() string
	NotificationPrefs() prefs.NotificationPreferences
	ApplyFontZoom(reset bool, steps int)
	ActiveAppTheme(dark bool) (prefs.AppTheme, bool)
	ShortcutBinding(actionID string) (ui.Modifiers, ui.Key, bool)

	RunOnMain(fn func())
	InvalidateAllWindows()
	RecordWorkspaceNav()
	HandleActivity(ev ActivityEvent)

	CanOpenInLocalHostShell(serverID string) bool
	HasControlBackendFor(serverID string) bool
	ServerGenFor(serverID string) uint64
	ServerLabel(serverID string) string
	TargetNodeID(serverID string) string
	ActiveKongdClient() *kongrpc.Client
	CallServerNode(ctx context.Context, serverID, method string, params, out any) error
	QualifyTerminalInfo(serverID string, info kongproto.SessionInfo) kongproto.SessionInfo
	// DeviceForServer returns the host ID of a server.
	DeviceForServer(serverID string) string
	HostNotConnectedError(serverID string) error

	FindTerminalBlock(blockID string) (meta BlockMeta, parked bool, ok bool)
	MatchingTerminalBlockIDs(terminalID string) []string
	HasOtherTerminalBlock(terminalID, exceptBlockID string) bool
	SetBlockTerminalID(blockID, terminalID string)
	SetBlockServerID(blockID, serverID string)
	SetBlockCwd(blockID, cwd string)
	SetBlockProjectID(blockID, projectID string)
	SetBlockAgentSessionID(blockID, sessionID string)
	InitBlockDefaultsIfEmpty(blockID string)
	ResolveRestartCwd(blockID string) string
	IsBlockFocusedAndActive(blockID string) bool
	FocusTerminalBySessionID(terminalID string)
	CloseBlock(blockID string) bool
	CanCloseAnyBlock() bool
	RemoveStashedPane(blockID string)
	ReconcileServerSessionTerminals(list []kongproto.SessionInfo)
	OpenFilePreviewFromBlock(blockID, baseDir string, target kit.FilePreviewTarget)
	// OpenInternalBrowserURL opens rawURL in the built-in browser beside
	// anchorBlockID, on serverID's Mac when the session runs on another one.
	OpenInternalBrowserURL(anchorBlockID, serverID, rawURL string) bool
	IsRemoteBlock(blockID string) bool
}
