// Package browser implements Kong's built-in web browser: right-panel tabs on
// desktop and a fullscreen stack on phones.
package browser

import (
	"net/url"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/locales"
)

// PageSurface holds the live state of one browser page.
type PageSurface struct {
	Title        string
	BrowserURL   string
	BrowserDraft string
	BrowserErr   string
	BrowserView  *mygo.WebView
	// BrowserNodeID is the server whose localhost ports the page reaches.
	BrowserNodeID        string
	BrowserAnchorBlockID string

	BrowserBridgeNodeID         string
	BrowserBridgePort           int
	BrowserBridgedOrigin        string
	BrowserBridgedLogicalOrigin string
	BrowserCrashRecoveries      int

	// route is set while the page loads through the computer its session runs on.
	route *RouteLease
	// routeSeq orders the navigations waiting on the route.
	routeSeq uint64
	// routePending is set while a navigation waits on the route.
	routePending bool
	// routeFailure is why the last navigation could not go through it.
	routeFailure *routeFailure
}

// Host provides narrow shell, workspace, and loopback bridges to Controller.
type Host interface {
	PostUIUpdate(fn func())
	InvalidateAllWindows()
	RuntimeReady() bool
	IsDarkTheme() bool
	IsDesktopPlatform() bool
	UseTouchUI(c *ui.Context) bool
	WindowMinimizedOrBackgrounded() bool
	MessagesForContext(c *ui.Context) locales.Messages

	BlockInfo(blockID string) (exists bool, sessionID, workspaceServerID string)
	RightPanelPages() []*PageSurface
	OpenRightPanelBrowserPage(anchorBlockID string, page *PageSurface) string
	// ShowRightPanelBrowserPage switches to an open tab whose page match accepts.
	ShowRightPanelBrowserPage(anchorBlockID string, match func(*PageSurface) bool) bool

	MainWindow() *mygo.Window
	HasActiveKongdClient() bool
	TargetNodeID(serverID string) string
	EnsureLoopbackPortURL(nodeID string, port int, subpath string) (string, error)
	CloseLoopbackPort(nodeID string, port int)

	// RemoteComputer names the computer serverID's sessions run on, when it is
	// not this one and web views here can load through it.
	RemoteComputer(serverID string) (nodeID, label string, ok bool)
	OpenRouteTunnel(nodeID string) (RouteTunnel, error)
	RouteEngine() RouteEngine
}

// Controller owns the phone browser stack and drives every browser page.
type Controller struct {
	host Host

	MobilePreview     *PageSurface
	MobilePreviewBack []*PageSurface

	// routes are the paths to other computers in use, by node.
	routes map[string]*route
}

// New constructs a browser Controller backed by host.
func New(host Host) *Controller {
	return &Controller{host: host}
}

// NormalizeURL completes a URL typed into the address bar.
func NormalizeURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if !strings.Contains(s, "://") {
		if strings.HasPrefix(s, "localhost") || strings.HasPrefix(s, "127.0.0.1") || strings.HasPrefix(s, "[::1]") || strings.HasPrefix(s, "0.0.0.0") {
			s = "http://" + s
		} else {
			s = "https://" + s
		}
	}
	return s
}

func parseWebHTTPURL(rawURL string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u == nil || u.Host == "" {
		return "", false
	}
	if !strings.EqualFold(u.Scheme, "http") && !strings.EqualFold(u.Scheme, "https") {
		return "", false
	}
	return u.String(), true
}

func initialBrowserTitle(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if u, err := url.Parse(trimmed); err == nil && u.Host != "" {
		return u.Host
	}
	return trimmed
}

func browserPageOrigin(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	if strings.EqualFold(u.Scheme, "blob") {
		if u, err = url.Parse(u.Opaque); err != nil {
			return ""
		}
	}
	if u.Scheme == "" || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Scheme + "://" + u.Host)
}

// sameWebPage compares addresses the way a browser shows them, where a bare
// host and its root path are one page.
func sameWebPage(a, b string) bool {
	ua, errA := url.Parse(a)
	ub, errB := url.Parse(b)
	if errA != nil || errB != nil {
		return false
	}
	for _, u := range []*url.URL{ua, ub} {
		u.Host = strings.ToLower(u.Host)
		if u.Path == "" {
			u.Path = "/"
		}
	}
	return ua.String() == ub.String()
}

// Open shows rawURL beside anchorBlockID on serverID: in the tab already on it,
// or else in a new browser page.
func (c *Controller) Open(anchorBlockID, serverID, rawURL string) bool {
	if c == nil || c.host == nil {
		return false
	}
	norm, ok := parseWebHTTPURL(rawURL)
	if !ok {
		return false
	}
	sid := strings.TrimSpace(serverID)
	if sid != "" {
		sid = kit.NormalizeServerID(sid)
	} else if anchorBlockID != "" {
		if exists, _, wsSID := c.host.BlockInfo(anchorBlockID); exists && wsSID != "" {
			sid = kit.NormalizeServerID(wsSID)
		}
	}
	if sid == "" {
		sid = kit.LocalServerID
	}
	if c.host.IsDesktopPlatform() && c.host.ShowRightPanelBrowserPage(anchorBlockID, func(open *PageSurface) bool {
		return kit.NormalizeServerID(open.BrowserNodeID) == sid && sameWebPage(open.BrowserURL, norm)
	}) {
		return true
	}
	page := &PageSurface{
		Title:                initialBrowserTitle(norm),
		BrowserNodeID:        sid,
		BrowserAnchorBlockID: anchorBlockID,
		BrowserURL:           norm,
		BrowserDraft:         norm,
	}
	if c.host.IsDesktopPlatform() {
		if rpID := c.host.OpenRightPanelBrowserPage(anchorBlockID, page); rpID == "" {
			return false
		}
	} else {
		c.pushMobileBrowserSurface(page)
	}
	c.Navigate(page, norm)
	c.host.InvalidateAllWindows()
	return true
}
