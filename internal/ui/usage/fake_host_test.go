package usage

import (
	"context"
	"sync"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	"kong/locales"
)

type fakeHost struct {
	mu                    sync.Mutex
	prefs                 prefs.UsagePreferences
	material              int
	isDesktop             bool
	embeddedVisible       bool
	canActivateEmbedded   bool
	activateEmbeddedCalls int
	viewport              kit.ViewportProfile
	hostIDs               []string
	hostReady             map[string]bool
	serverLabels          map[string]string
	rpcCalls              []string
	rpcHandler            func(ctx context.Context, hostID, method string, params, out any) error
	invalidated           int
	closedSide            int
	shownWin              int
	openedURLs            [][2]string
	markRead              int
}

func newFakeHost() *fakeHost {
	return &fakeHost{
		prefs:        prefs.Default().Usage,
		material:     1,
		hostIDs:      []string{kit.LocalServerID},
		hostReady:    map[string]bool{kit.LocalServerID: true},
		serverLabels: map[string]string{kit.LocalServerID: "Local"},
	}
}

func (f *fakeHost) UsagePrefs() *prefs.UsagePreferences { return &f.prefs }
func (f *fakeHost) PreferencesChanged()                 {}
func (f *fakeHost) Material() int                       { return f.material }
func (f *fakeHost) PopoverSurface(_ *ui.Theme, p kit.Palette) (s.Color, s.Color) {
	return p.SurfaceRaised, p.Border
}
func (f *fakeHost) IsDesktopPlatform() bool { return f.isDesktop }
func (f *fakeHost) EmbeddedVisible() bool   { return f.embeddedVisible }
func (f *fakeHost) ActivateEmbeddedHost() bool {
	if !f.canActivateEmbedded {
		return false
	}
	f.activateEmbeddedCalls++
	f.embeddedVisible = true
	return true
}
func (f *fakeHost) Viewport() kit.ViewportProfile {
	if f.viewport.WindowW == 0 {
		return kit.ViewportProfile{WindowW: 1180, UsableW: 1180, WindowH: 780, UsableH: 780}
	}
	return f.viewport
}
func (f *fakeHost) Tx() locales.Messages { return locales.In("en") }
func (f *fakeHost) FormatAppError(_ locales.Messages, err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
func (f *fakeHost) PaletteOpen() bool { return false }

func (f *fakeHost) CloseCompactSidebar()    { f.closedSide++ }
func (f *fakeHost) ShowMainWindow()         { f.shownWin++ }
func (f *fakeHost) MobileToggleAppearance() {}
func (f *fakeHost) OpenSettings()           {}
func (f *fakeHost) AnySessionRunning() bool { return false }
func (f *fakeHost) OpenInternalBrowserURL(serverID, rawURL string) {
	f.mu.Lock()
	f.openedURLs = append(f.openedURLs, [2]string{serverID, rawURL})
	f.mu.Unlock()
}
func (f *fakeHost) InvalidateAllWindows()         { f.invalidated++ }
func (f *fakeHost) MarkVisibleActiveSessionRead() { f.markRead++ }

func (f *fakeHost) AllHostIDs() []string { return f.hostIDs }
func (f *fakeHost) HostReady(serverID string) (bool, bool, string) {
	return f.hostReady[serverID], false, ""
}
func (f *fakeHost) ServerLabel(serverID string) string {
	if lbl := f.serverLabels[serverID]; lbl != "" {
		return lbl
	}
	return serverID
}
func (f *fakeHost) CallUsageRPC(ctx context.Context, hostID, method string, params, out any) error {
	f.mu.Lock()
	f.rpcCalls = append(f.rpcCalls, hostID+":"+method)
	fn := f.rpcHandler
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, hostID, method, params, out)
	}
	return nil
}
func (f *fakeHost) RunAsync(fn func())  { fn() }
func (f *fakeHost) RunRPC(fn func())    { fn() }
func (f *fakeHost) PublishUI(fn func()) { fn() }
