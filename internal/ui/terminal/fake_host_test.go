package terminal

import (
	"context"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
)

type fakeHost struct {
	desktopPlatform bool
	material        int
	termPrefs       prefs.TerminalPreferences
	notifPrefs      prefs.NotificationPreferences
	activities      []ActivityEvent
	cwds            map[string]string
	focusedSession  string
	blocks          map[string]BlockMeta
	invalidations   int
	remote          map[string]bool
	fileOpens       []kit.FilePreviewTarget
	browserOpens    [][3]string
}

func newFakeHost() *fakeHost {
	d := prefs.Default()
	return &fakeHost{
		desktopPlatform: true,
		material:        1,
		termPrefs:       d.Terminal,
		notifPrefs:      d.Notifications,
		cwds:            make(map[string]string),
		blocks:          make(map[string]BlockMeta),
	}
}

func (f *fakeHost) MainWindow() *mygo.Window                 { return nil }
func (f *fakeHost) DesktopPlatform() bool                    { return f.desktopPlatform }
func (f *fakeHost) UseTouchUI(*ui.Context) bool              { return !f.desktopPlatform }
func (f *fakeHost) MotionDisabled(*ui.Context) bool          { return true }
func (f *fakeHost) TouchHapticLight(*ui.Context)             {}
func (f *fakeHost) TouchHapticSelection(*ui.Context)         {}
func (f *fakeHost) BlurFocusedInputs(*ui.Context)            {}
func (f *fakeHost) Tx(*ui.Context) locales.Messages          { return locales.In("en") }
func (f *fakeHost) Msg() locales.Messages                    { return locales.In("en") }
func (f *fakeHost) Material() int                            { return f.material }
func (f *fakeHost) TerminalPrefs() prefs.TerminalPreferences { return f.termPrefs }
func (f *fakeHost) CodeFontChoice() string                   { return "" }
func (f *fakeHost) NotificationPrefs() prefs.NotificationPreferences {
	return f.notifPrefs
}
func (f *fakeHost) ApplyFontZoom(bool, int)                    {}
func (f *fakeHost) ActiveAppTheme(bool) (prefs.AppTheme, bool) { return prefs.AppTheme{}, false }
func (f *fakeHost) ShortcutBinding(string) (ui.Modifiers, ui.Key, bool) {
	return 0, ui.KeyUnknown, false
}
func (f *fakeHost) RunOnMain(fn func())                 { fn() }
func (f *fakeHost) InvalidateAllWindows()               { f.invalidations++ }
func (f *fakeHost) RecordWorkspaceNav()                 {}
func (f *fakeHost) HandleActivity(ev ActivityEvent)     { f.activities = append(f.activities, ev) }
func (f *fakeHost) CanOpenInLocalHostShell(string) bool { return true }
func (f *fakeHost) HasControlBackendFor(string) bool    { return false }
func (f *fakeHost) ServerGenFor(string) uint64          { return 1 }
func (f *fakeHost) ServerLabel(s string) string         { return s }
func (f *fakeHost) TargetNodeID(string) string          { return "" }
func (f *fakeHost) ActiveKongdClient() *kongrpc.Client  { return nil }
func (f *fakeHost) CallServerNode(context.Context, string, string, any, any) error {
	return context.Canceled
}
func (f *fakeHost) QualifyTerminalInfo(_ string, info kongproto.SessionInfo) kongproto.SessionInfo {
	return info
}
func (f *fakeHost) DeviceForServer(string) string               { return "" }
func (f *fakeHost) HostNotConnectedError(serverID string) error { return context.Canceled }
func (f *fakeHost) FindTerminalBlock(blockID string) (BlockMeta, bool, bool) {
	m, ok := f.blocks[blockID]
	return m, false, ok
}
func (f *fakeHost) MatchingTerminalBlockIDs(terminalID string) []string {
	var ids []string
	for id, m := range f.blocks {
		if m.TerminalID == terminalID {
			ids = append(ids, id)
		}
	}
	return ids
}
func (f *fakeHost) HasOtherTerminalBlock(string, string) bool { return false }
func (f *fakeHost) SetBlockTerminalID(id, tid string) {
	m := f.blocks[id]
	m.TerminalID = tid
	f.blocks[id] = m
}
func (f *fakeHost) SetBlockServerID(string, string)                         {}
func (f *fakeHost) SetBlockCwd(id, cwd string)                              { f.cwds[id] = cwd }
func (f *fakeHost) SetBlockProjectID(string, string)                        {}
func (f *fakeHost) SetBlockAgentSessionID(string, string)                   {}
func (f *fakeHost) InitBlockDefaultsIfEmpty(string)                         {}
func (f *fakeHost) ResolveRestartCwd(string) string                         { return "" }
func (f *fakeHost) IsBlockFocusedAndActive(string) bool                     { return false }
func (f *fakeHost) FocusTerminalBySessionID(tid string)                     { f.focusedSession = tid }
func (f *fakeHost) CloseBlock(string) bool                                  { return false }
func (f *fakeHost) CanCloseAnyBlock() bool                                  { return false }
func (f *fakeHost) RemoveStashedPane(string)                                {}
func (f *fakeHost) ReconcileServerSessionTerminals([]kongproto.SessionInfo) {}
func (f *fakeHost) OpenFilePreviewFromBlock(_, _ string, target kit.FilePreviewTarget) {
	f.fileOpens = append(f.fileOpens, target)
}
func (f *fakeHost) IsRemoteBlock(blockID string) bool { return f.remote[blockID] }
func (f *fakeHost) OpenInternalBrowserURL(anchorBlockID, serverID, rawURL string) bool {
	f.browserOpens = append(f.browserOpens, [3]string{anchorBlockID, serverID, rawURL})
	return true
}
