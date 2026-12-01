package extensions

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
)

type fakeHost struct {
	mu               sync.Mutex
	desktop            bool
	darkTheme          bool
	runtimeReady       bool
	minimized          bool
	locale             string
	openedExternalURLs []string
	hasBackend       map[string]bool
	hasGateway       bool
	catalogs         map[string][]kongrpc.ExtensionStatusInfo
	blockExists      map[string]bool
	blockSession     map[string]string
	blockServer      map[string]string
	blockRoot        map[string]string
	blockVisible     map[string]bool
	sessionLatest    map[string]*agentproto.ArtifactCardMeta
	sessionCards     map[string]*agentproto.ArtifactCardMeta
	rpPages          []*PageSurface
	openedRPID       string
	reloadedPages    []*PageSurface
	destroyedPages   []*PageSurface
	navigatedURLs    []string
	closedOrigins    []string
	closedPlugins    [][2]string
	closedRPTabs     []string
	invalidated      int
	invalidatedSkill []string
	toasts           [][2]string
	callNodeFn       func(ctx context.Context, serverID, method string, params, out any) (uint64, error)
	ensureExtURLFn   func(serverID string, req kongrpc.PluginIssueViewTicketInput, ticket kongrpc.PluginIssueViewTicketOutput) (string, error)
	postUIFn         func(fn func())
}

func newFakeHost() *fakeHost {
	return &fakeHost{
		desktop:      true,
		locale:       "en",
		hasBackend:   map[string]bool{kit.LocalServerID: true},
		blockExists:  map[string]bool{"blk-1": true},
		blockSession: map[string]string{"blk-1": "sess-1"},
		blockServer:  map[string]string{"blk-1": kit.LocalServerID},
		blockRoot:    map[string]string{"blk-1": "/repo"},
		blockVisible: map[string]bool{"blk-1": true},
		sessionCards: make(map[string]*agentproto.ArtifactCardMeta),
		openedRPID:   "rp-1",
	}
}

func (f *fakeHost) PostUIUpdate(fn func()) {
	if f.postUIFn != nil {
		f.postUIFn(fn)
		return
	}
	fn()
}
func (f *fakeHost) RunServerMain(fn func()) { fn() }
func (f *fakeHost) InvalidateAllWindows()   { f.invalidated++ }
func (f *fakeHost) RuntimeReady() bool      { return f.runtimeReady }
func (f *fakeHost) IsDarkTheme() bool       { return f.darkTheme }
func (f *fakeHost) IsDesktopPlatform() bool { return f.desktop }
func (f *fakeHost) UseTouchUI(*ui.Context) bool {
	return !f.desktop
}
func (f *fakeHost) MotionDisabled(*ui.Context) bool { return true }
func (f *fakeHost) WindowMinimizedOrBackgrounded() bool {
	return f.minimized
}
func (f *fakeHost) Messages() locales.Messages {
	return locales.In(f.CurrentLocale())
}
func (f *fakeHost) MessagesForContext(*ui.Context) locales.Messages {
	return locales.In(f.CurrentLocale())
}
func (f *fakeHost) CurrentLocale() string {
	if f.locale == "" {
		return "en"
	}
	return f.locale
}
func (f *fakeHost) ThemePalette(dark bool, cs kit.Palette) kit.Palette {
	return cs
}
func (f *fakeHost) SidebarChromeIconTone(_ *ui.Theme, p kit.Palette, active bool) ui.Color {
	if active {
		return p.Text
	}
	return p.Muted
}
func (f *fakeHost) TouchHapticSelection(*ui.Context) {}
func (f *fakeHost) DismissCompactSidebar()           {}
func (f *fakeHost) QueueErrorToast(title, body string) {
	f.toasts = append(f.toasts, [2]string{title, body})
}
func (f *fakeHost) OpenExternalURL(rawURL string) {
	f.mu.Lock()
	f.openedExternalURLs = append(f.openedExternalURLs, rawURL)
	f.mu.Unlock()
}
func (f *fakeHost) CanOpenInLocalHostShell(serverID string) bool {
	return kit.NormalizeServerID(serverID) == kit.LocalServerID
}
func (f *fakeHost) SyncWindowFullScreenSpace(*mygo.Window) {}
func (f *fakeHost) BlockInfo(blockID string) (bool, string, string) {
	if !f.blockExists[blockID] {
		return false, "", ""
	}
	sid := f.blockServer[blockID]
	if sid == "" {
		sid = kit.LocalServerID
	}
	return true, f.blockSession[blockID], sid
}
func (f *fakeHost) BlockEffectiveProjectRoot(blockID string) string {
	return f.blockRoot[blockID]
}
func (f *fakeHost) BlockVisibleForInlineArtideck(blockID string) bool {
	return f.blockVisible[blockID]
}
func (f *fakeHost) RightPanelOwningSubBlock(string) (string, bool) { return "", false }
func (f *fakeHost) ChatViewportInfo(string) (float32, bool, float32) {
	return 800, true, 100
}
func (f *fakeHost) UnpinChatBottom(string) {}
func (f *fakeHost) SessionLatestArtideckCard(sessionID string) *agentproto.ArtifactCardMeta {
	return f.sessionLatest[sessionID]
}
func (f *fakeHost) SessionHasArtideckReviews(sessionID string) bool {
	return f.sessionLatest[sessionID] != nil
}
func (f *fakeHost) SessionArtideckReviewCard(sessionID, kind, slug string) *agentproto.ArtifactCardMeta {
	return f.sessionCards[sessionID+":"+kind+"/"+slug]
}
func (f *fakeHost) RightPanelPages() []*PageSurface { return f.rpPages }
func (f *fakeHost) OpenRightPanelBrowserPage(string, *PageSurface) string {
	return f.openedRPID
}
func (f *fakeHost) OpenRightPanelSurfaceWithPreview(string, string, *ArtifactPreview) string {
	return f.openedRPID
}
func (f *fakeHost) CloseRightPanelPage(string, *PageSurface) {}
func (f *fakeHost) CloseExtensionRightPanelTabs(pluginID string) {
	f.closedRPTabs = append(f.closedRPTabs, pluginID)
}
func (f *fakeHost) NavigateBrowserPage(page *PageSurface, rawURL string) {
	page.BrowserURL = rawURL
	page.BrowserDraft = rawURL
	f.navigatedURLs = append(f.navigatedURLs, rawURL)
}
func (f *fakeHost) ReloadBrowserPage(page *PageSurface) {
	f.reloadedPages = append(f.reloadedPages, page)
}
func (f *fakeHost) DestroyPageResources(page *PageSurface) {
	f.destroyedPages = append(f.destroyedPages, page)
}
func (f *fakeHost) HasControlBackendFor(serverID string) bool {
	return f.hasBackend[kit.NormalizeServerID(serverID)]
}
func (f *fakeHost) CallServerNode(ctx context.Context, serverID, method string, params, out any) (uint64, error) {
	if f.callNodeFn != nil {
		return f.callNodeFn(ctx, serverID, method, params, out)
	}
	if method == "plugin.catalog" {
		if dst, ok := out.(*kongrpc.PluginCatalogOutput); ok {
			b, _ := json.Marshal(kongrpc.PluginCatalogOutput{})
			_ = json.Unmarshal(b, dst)
		}
	}
	return 1, nil
}
func (f *fakeHost) CaptureServerNodeCall(serverID string) func(context.Context, string, any, any) (uint64, error) {
	if !f.HasControlBackendFor(serverID) {
		return nil
	}
	return func(ctx context.Context, method string, params, out any) (uint64, error) {
		return f.CallServerNode(ctx, serverID, method, params, out)
	}
}
func (f *fakeHost) ExtensionCatalogForServer(serverID string) ([]kongrpc.ExtensionStatusInfo, bool) {
	installed, loaded := f.catalogs[serverID]
	return installed, loaded
}
func (f *fakeHost) HasGateway() bool { return f.hasGateway }
func (f *fakeHost) CallGatewayLocal(context.Context, string, any, any) (uint64, error) {
	return 1, nil
}
func (f *fakeHost) MainWindow() *mygo.Window      { return nil }
func (f *fakeHost) HasActiveKongdClient() bool    { return false }
func (f *fakeHost) TargetNodeID(id string) string { return id }
func (f *fakeHost) EnsureLoopbackPortURL(_ string, port int, subpath string) (string, error) {
	return "http://127.0.0.1" + subpath, nil
}
func (f *fakeHost) CloseLoopbackPort(string, int) {}
func (f *fakeHost) EnsureExtURL(serverID string, req kongrpc.PluginIssueViewTicketInput, ticket kongrpc.PluginIssueViewTicketOutput) (string, error) {
	if f.ensureExtURLFn != nil {
		return f.ensureExtURLFn(serverID, req, ticket)
	}
	return "http://127.0.0.1:41234/" + req.Subpath, nil
}
func (f *fakeHost) SetBridgeLocale(string) {}
func (f *fakeHost) CloseExtServerPlugin(serverID, pluginID string) {
	f.closedPlugins = append(f.closedPlugins, [2]string{serverID, pluginID})
}
func (f *fakeHost) CloseExtOrigin(origin string) {
	f.closedOrigins = append(f.closedOrigins, origin)
}
func (f *fakeHost) InvalidateAgentSkillsForServer(serverID string) {
	f.invalidatedSkill = append(f.invalidatedSkill, serverID)
}
func (f *fakeHost) SetServerPlugins([]kongproto.PluginInfo) {}
func (f *fakeHost) SettingsMutationServerIDs() []string {
	return []string{kit.LocalServerID}
}
func (f *fakeHost) FanOutDeviceMutationTimeout([]string, time.Duration, func(context.Context, string) error) {
}
func (f *fakeHost) SetRemoteExtensionSetting(string, string, string, string) {}
func (f *fakeHost) ClearRemoteExtensionError(string)                         {}
func (f *fakeHost) SetRemoteExtensionError(string, string, string)           {}
func (f *fakeHost) ApplyRemoteExtensionCatalog(string, []kongrpc.ExtensionStatusInfo, []kongrpc.OfficialCatalogEntry) {
}
