package simdevices

import (
	"context"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/nodebridge"
	"kong/internal/ui/kit"
	"kong/locales"
)

// TargetRef identifies a target iOS simulator or Android emulator hosted by a
// local or remote server node.
type TargetRef struct {
	ServerID string
	HostID   string
	DeviceID string
	Platform kongproto.Platform
	Name     string
}

// Key returns a stable composite key for deduplicating device tabs and caches.
func (r *TargetRef) Key() string {
	if r == nil {
		return ""
	}
	return kit.NormalizeServerID(r.ServerID) + "\x00" + r.HostID + "\x00" + r.DeviceID
}

// ChatTones carries the subset of theme text tones needed by device panels and
// floating overlays without depending on root theme structs.
type ChatTones struct {
	Secondary ui.Color
	Tertiary  ui.Color
}

// SurfaceViewerState stores per-tab WebView streaming and overlay state inside
// a right-panel device surface.
type SurfaceViewerState struct {
	DeviceTarget         *TargetRef
	DeviceViewID         string
	DeviceView           *mygo.WebView
	DeviceViewURL        string
	DeviceViewTheme      string
	DeviceViewPaused     bool
	DeviceToolsOpen      bool
	DeviceAxOverlay      bool
	DevicePresentation   string // "phone" | "flat"
	DeviceScreenshotBusy bool
}

// SurfaceToolsDraftState holds transient popover visibility and draft inputs
// for the per-device tools drawer and picker scroll container.
type SurfaceToolsDraftState struct {
	DeviceEventLogOpen     bool
	DeviceMoreMenuOpen     bool
	DeviceTextSizeMenuOpen bool
	DeviceRotateMenuOpen   bool
	DeviceToolsScroll      ui.ScrollState
	DevicePickerScroll     ui.ScrollState
	DeviceURLDraft         string
	DeviceLaunchAppDraft   string
	DeviceLatDraft         string
	DeviceLngDraft         string
	DevicePermAppDraft     string
	DevicePermSelected     string
	DevicePushDraft        string
}

// PanelSurfaceCtx binds a host right-panel tab slot into Controller.RenderPanelSurface.
type PanelSurfaceCtx struct {
	Theme     *ui.Theme
	Palette   kit.Palette
	Tones     ChatTones
	Surfaces  kit.AgentSurfaceSpec
	Tx        locales.Messages
	RPID      string
	SurfaceID string
	Title     *string
	View      *SurfaceViewerState
	Menus     *SurfaceToolsDraftState
	ThreadID  string
	AnchorID  string
	ServerID  string
}

// SettingsDeviceTarget describes a selectable Kong server node in Device Sources.
type SettingsDeviceTarget struct {
	ID       string
	Label    string
	Subtitle string
}

// Host bridges internal/ui/simdevices to root shell state, gateway RPCs,
// NodeBridge viewer streaming, right-panel tabs, and settings navigation.
type Host interface {
	RuntimeReady() bool
	MainWindow() *mygo.Window
	DesktopPlatform() bool
	AutoShowFloatingPreview() bool
	MotionDisabled(c *ui.Context) bool
	MonoFontFamily() string

	Tx(c *ui.Context) locales.Messages
	Msg() locales.Messages
	ChatTones(t *ui.Theme, p kit.Palette) ChatTones
	Surfaces(t *ui.Theme, p kit.Palette) kit.AgentSurfaceSpec

	InvalidateAllWindows()
	PostUIUpdate(fn func())
	QueueToast(kind, title, body string)

	HasControlBackendFor(serverID string) bool
	CallServerNode(ctx context.Context, serverID, method string, params, out any) error
	ConfigureDeviceViewerBridge(pageHTML string, onEvent func(nodeID string, ev nodebridge.DeviceViewerEvent))
	EnsureDeviceViewerURL(params nodebridge.DeviceViewerParams) (string, error)
	TargetNodeID(serverID string) string

	FindChatBlockIDForSession(serverID, sessionID string) string
	ActiveWindowFocusedBlockID() string
	OpenRightPanelDeviceTarget(anchorBlockID string, target TargetRef) string
	CloseRightPanelSurface(rpID, surfID string, closeEmptyBlock bool)
	ReconcileClosedSession(serverID, threadID, hostID, deviceID string, deviceRemaining bool, detach func(*SurfaceViewerState))

	SettingsPreviewServerID() string
	NavigateSettingsSubpage(subpage string)
	OpenSettingsCategory(catID string)
	SettingsDeviceTargets(tx locales.Messages) []SettingsDeviceTarget
	// OpenMobileDevicesOn opens Tools › Mobile Devices of a device.
	OpenMobileDevicesOn(serverID string)
}
