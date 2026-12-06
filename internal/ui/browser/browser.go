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

	MainWindow() *mygo.Window
	HasActiveKongdClient() bool
	TargetNodeID(serverID string) string
	EnsureLoopbackPortURL(nodeID string, port int, subpath string) (string, error)
	CloseLoopbackPort(nodeID string, port int)
}

// Controller owns the phone browser stack and drives every browser page.
type Controller struct {
	host Host

	MobilePreview     *PageSurface
	MobilePreviewBack []*PageSurface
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

// Open opens rawURL in a new browser page bound to anchorBlockID and serverID.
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
