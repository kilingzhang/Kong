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

// pageComputer names the computer a page's session runs on.
type pageComputer struct {
	// label names the other computer the page's traffic leaves from, "" when
	// it loads from this one.
	label string
	// remote records that the page's session runs on another computer.
	remote bool
	// resolved records that label was looked up.
	resolved bool
}

// pageAddress tracks the address bar's focus across renders.
type pageAddress struct {
	handle ui.Handle
	// focusRequested focuses and selects the address bar on the next render.
	focusRequested bool
	// focused records the address bar's focus at the last render, so a
	// navigation commit does not overwrite an address the user is typing.
	focused bool
}

// PageSurface holds the live state of one browser page.
type PageSurface struct {
	Title        string
	BrowserURL   string
	BrowserDraft string
	BrowserErr   string
	// dismissedErr is the problem the user took off the page; it shows again
	// once the page has been without one.
	dismissedErr string
	BrowserView  *mygo.WebView
	// BrowserNodeID is the server whose localhost ports the page reaches.
	BrowserNodeID        string
	BrowserAnchorBlockID string
	computer             pageComputer

	BrowserBridgeNodeID         string
	BrowserBridgePort           int
	BrowserBridgedOrigin        string
	BrowserBridgedLogicalOrigin string
	BrowserCrashRecoveries      int
	// Loading is true while the page's current navigation is loading.
	Loading bool

	// FindOpen shows the find bar, FindQuery is what it looks for, and
	// FindMatches and FindActive count and point at the matches.
	FindOpen         bool
	FindQuery        string
	FindMatches      int
	FindActive       int
	FindMatchCase    bool
	FindPendingFocus bool
	FindHandle       ui.Handle

	address pageAddress

	Remote     *RemotePage
	RemoteHost string
	LocalOnly  bool
	// route is set while the page loads through the computer its session runs on.
	route *RouteLease
	// routeSeq orders the navigations waiting on the route.
	routeSeq uint64
	// routePending is set while a navigation waits on the route.
	routePending bool
	// routeFailure is why the last navigation could not go through it.
	routeFailure *routeFailure
}

// SetComputer records the computer the page's session runs on: its display
// label, "" for this computer, and whether it is remote.
func (s *PageSurface) SetComputer(label string, remote bool) {
	if s == nil {
		return
	}
	s.computer = pageComputer{label: label, remote: remote, resolved: true}
}

// computerLabel names the computer the page loads through: its route's, or
// the one it is bound to before it navigates.
func (s *PageSurface) computerLabel() string {
	if s == nil {
		return ""
	}
	if s.LocalOnly {
		return ""
	}
	if s.Remote != nil {
		return s.RemoteHost
	}
	if s.route != nil {
		if label := s.route.Label(); label != "" {
			return label
		}
	}
	return s.computer.label
}

// OpensElsewhere reports whether the page's address also works in a browser on
// this computer.
func (s *PageSurface) OpensElsewhere() bool {
	if s == nil || s.BrowserURL == "" {
		return false
	}
	_, local := loopbackPort(s.BrowserURL)
	return !(local && (s.Remote != nil || s.computer.remote || s.computerLabel() != ""))
}

// TabTitle is the title a tab shows: the page's, or the computer's name while
// the page has none.
func (s *PageSurface) TabTitle(tx locales.Messages) string {
	if s == nil {
		return ""
	}
	if title := strings.TrimSpace(s.Title); title != "" {
		return title
	}
	if host := s.computer.label; host != "" {
		return tx.RpSurfaceBrowserRemote(host)
	}
	return ""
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

	RemotePages() *RemotePageManager
	// RecordDiag adds an event to this device's log.
	RecordDiag(category, event string, fields map[string]any)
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
	// previewSwipe is a finger's swipe back from MobilePreview, and
	// previewAside how far it had taken the page as last drawn.
	previewSwipe ui.Point
	previewAside float32

	// routes are the paths to other computers in use, by node.
	routes map[string]*route
}

// New constructs a browser Controller backed by host.
func New(host Host) *Controller {
	return &Controller{host: host}
}

// ComputerLabel names the other computer that serverID's pages load through,
// "" when they load from this one.
func (c *Controller) ComputerLabel(serverID string) string {
	if c == nil || c.host == nil {
		return ""
	}
	_, label, ok := c.host.RemoteComputer(serverID)
	if !ok {
		return ""
	}
	return label
}

// RemoteServer reports whether serverID's sessions run on another computer.
func (c *Controller) RemoteServer(serverID string) bool {
	if c == nil || c.host == nil || serverID == "" || serverID == kit.LocalServerID {
		return false
	}
	node := c.host.TargetNodeID(serverID)
	return node != "" && node != kit.LocalServerID
}

// CanOpenExternal reports whether the page's address also works in a browser
// on this computer: another computer's localhost does not.
func (c *Controller) CanOpenExternal(page *PageSurface) bool {
	if c == nil || page == nil {
		return false
	}
	if !page.computer.remote && c.isRemote(page) {
		page.computer.remote = true
	}
	return page.OpensElsewhere()
}

// WorksOutside reports whether an address named on serverID opens in a browser
// on this computer: another computer's localhost does not.
func (c *Controller) WorksOutside(serverID, rawURL string) bool {
	norm, ok := parseWebHTTPURL(rawURL)
	if !ok {
		return false
	}
	_, local := loopbackPort(norm)
	return !local || !c.RemoteServer(kit.NormalizeServerID(serverID))
}

// isRemote reports whether page's session runs on another computer.
func (c *Controller) isRemote(page *PageSurface) bool {
	if page == nil {
		return false
	}
	return c.RemoteServer(page.BrowserNodeID)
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
		computer:             pageComputer{label: c.ComputerLabel(sid), remote: c.RemoteServer(sid)},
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
