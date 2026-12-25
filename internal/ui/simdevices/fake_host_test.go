package simdevices

import (
	"context"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/nodebridge"
	"kong/internal/ui/kit"
	"kong/locales"
)

type closedSessionCall struct {
	serverID        string
	threadID        string
	hostID          string
	deviceID        string
	deviceRemaining bool
}

type fakeHost struct {
	desktopPlatform  bool
	autoShowFloating bool
	previewServerID  string
	focusedBlockID   string
	chatBlockBySess  map[string]string
	openedRightPanel []TargetRef
	reconciled       []closedSessionCall
	toasts           []string
	devicesOn        []string // whose Mobile Devices page opened
	invalidations    int
}

func newFakeHost() *fakeHost {
	return &fakeHost{
		desktopPlatform:  true,
		autoShowFloating: true,
		previewServerID:  kit.LocalServerID,
		chatBlockBySess:  make(map[string]string),
	}
}

func (f *fakeHost) RuntimeReady() bool                 { return false }
func (f *fakeHost) MainWindow() *mygo.Window           { return nil }
func (f *fakeHost) DesktopPlatform() bool              { return f.desktopPlatform }
func (f *fakeHost) AutoShowFloatingPreview() bool      { return f.autoShowFloating }
func (f *fakeHost) MotionDisabled(*ui.Context) bool    { return false }
func (f *fakeHost) MonoFontFamily() string             { return "monospace" }
func (f *fakeHost) Tx(*ui.Context) locales.Messages    { return locales.In("en") }
func (f *fakeHost) Msg() locales.Messages              { return locales.In("en") }
func (f *fakeHost) InvalidateAllWindows()              { f.invalidations++ }
func (f *fakeHost) PostUIUpdate(fn func())             { fn() }
func (f *fakeHost) HasControlBackendFor(string) bool   { return false }
func (f *fakeHost) TargetNodeID(string) string         { return "" }
func (f *fakeHost) ActiveWindowFocusedBlockID() string { return f.focusedBlockID }
func (f *fakeHost) SettingsPreviewServerID() string    { return f.previewServerID }
func (f *fakeHost) NavigateSettingsSubpage(string)     {}
func (f *fakeHost) OpenSettingsCategory(string)        {}
func (f *fakeHost) OpenMobileDevicesOn(sid string)     { f.devicesOn = append(f.devicesOn, sid) }
func (f *fakeHost) ConfigureDeviceViewerBridge(string, func(string, nodebridge.DeviceViewerEvent)) {
}
func (f *fakeHost) EnsureDeviceViewerURL(nodebridge.DeviceViewerParams) (string, error) {
	return "", nil
}
func (f *fakeHost) CallServerNode(context.Context, string, string, any, any) error {
	return context.Canceled
}
func (f *fakeHost) QueueToast(kind, title, body string) {
	f.toasts = append(f.toasts, kind+":"+title+":"+body)
}
func (f *fakeHost) ChatTones(_ *ui.Theme, p kit.Palette) ChatTones {
	return ChatTones{Secondary: p.Muted, Tertiary: p.Muted}
}
func (f *fakeHost) Surfaces(_ *ui.Theme, p kit.Palette) kit.AgentSurfaceSpec {
	return kit.AgentSurfaceSpec{PopoverBg: p.SurfaceSubtle, PopoverBorder: p.Border}
}
func (f *fakeHost) FindChatBlockIDForSession(serverID, sessionID string) string {
	if id := f.chatBlockBySess[serverID+"\x00"+sessionID]; id != "" {
		return id
	}
	return f.focusedBlockID
}
func (f *fakeHost) OpenRightPanelDeviceTarget(_ string, target TargetRef) string {
	f.openedRightPanel = append(f.openedRightPanel, target)
	return "rps-1"
}
func (f *fakeHost) CloseRightPanelSurface(string, string, bool) {}
func (f *fakeHost) ReconcileClosedSession(serverID, threadID, hostID, deviceID string, deviceRemaining bool, _ func(*SurfaceViewerState)) {
	f.reconciled = append(f.reconciled, closedSessionCall{
		serverID: serverID, threadID: threadID, hostID: hostID, deviceID: deviceID, deviceRemaining: deviceRemaining,
	})
}
func (f *fakeHost) SettingsDeviceTargets(locales.Messages) []SettingsDeviceTarget {
	return nil
}
