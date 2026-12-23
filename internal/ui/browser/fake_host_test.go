package browser

import (
	"fmt"
	"slices"
	"sync"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/locales"
)

type openedBrowserCall struct {
	anchorBlockID string
	page          *PageSurface
}

type loopbackCall struct {
	nodeID  string
	port    int
	subpath string
}

type fakeHost struct {
	mu                 sync.Mutex
	desktop            bool
	remotePages        *RemotePageManager
	minimized          bool
	hasActiveKongd     bool
	openedBrowserPages []openedBrowserCall
	bridgedPorts       []loopbackCall
	closedBridgePorts  []loopbackCall
	blockExists        map[string]bool
	blockServer        map[string]string
	rpPages            []*PageSurface
	// computer and openTunnel stand in for sessions on another computer.
	computer   func(serverID string) (nodeID, label string, ok bool)
	openTunnel func(nodeID string) (RouteTunnel, error)
	diags      []map[string]any
}

func (f *fakeHost) RemotePages() *RemotePageManager { return f.remotePages }
func (f *fakeHost) RecordDiag(_, event string, fields map[string]any) {
	f.diags = append(f.diags, fields)
}
func newFakeHost() *fakeHost {
	return &fakeHost{
		desktop:     true,
		blockExists: map[string]bool{"blk-1": true},
		blockServer: map[string]string{"blk-1": kit.LocalServerID},
	}
}

func (f *fakeHost) PostUIUpdate(fn func())              { fn() }
func (f *fakeHost) InvalidateAllWindows()               {}
func (f *fakeHost) RuntimeReady() bool                  { return false }
func (f *fakeHost) IsDarkTheme() bool                   { return false }
func (f *fakeHost) IsDesktopPlatform() bool             { return f.desktop }
func (f *fakeHost) UseTouchUI(*ui.Context) bool         { return !f.desktop }
func (f *fakeHost) WindowMinimizedOrBackgrounded() bool { return f.minimized }
func (f *fakeHost) MessagesForContext(*ui.Context) locales.Messages {
	return locales.In("en")
}
func (f *fakeHost) BlockInfo(blockID string) (bool, string, string) {
	if !f.blockExists[blockID] {
		return false, "", ""
	}
	return true, "sess-1", f.blockServer[blockID]
}
func (f *fakeHost) RightPanelPages() []*PageSurface { return f.rpPages }
func (f *fakeHost) OpenRightPanelBrowserPage(anchorBlockID string, page *PageSurface) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.openedBrowserPages = append(f.openedBrowserPages, openedBrowserCall{anchorBlockID: anchorBlockID, page: page})
	f.rpPages = append(f.rpPages, page)
	return "rp-1"
}
func (f *fakeHost) ShowRightPanelBrowserPage(_ string, match func(*PageSurface) bool) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.ContainsFunc(f.rpPages, match)
}
func (f *fakeHost) MainWindow() *mygo.Window      { return nil }
func (f *fakeHost) HasActiveKongdClient() bool    { return f.hasActiveKongd }
func (f *fakeHost) TargetNodeID(id string) string { return id }
func (f *fakeHost) EnsureLoopbackPortURL(nodeID string, port int, subpath string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.bridgedPorts = append(f.bridgedPorts, loopbackCall{nodeID: nodeID, port: port, subpath: subpath})
	return fmt.Sprintf("http://127.0.0.1:%d%s", 50000+port%10000, subpath), nil
}
func (f *fakeHost) RemoteComputer(serverID string) (string, string, bool) {
	if f.computer == nil {
		return "", "", false
	}
	return f.computer(serverID)
}
func (f *fakeHost) OpenRouteTunnel(nodeID string) (RouteTunnel, error) { return f.openTunnel(nodeID) }
func (f *fakeHost) RouteEngine() RouteEngine                           { return fakeEngine{} }
func (f *fakeHost) CloseLoopbackPort(nodeID string, port int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closedBridgePorts = append(f.closedBridgePorts, loopbackCall{nodeID: nodeID, port: port})
}
