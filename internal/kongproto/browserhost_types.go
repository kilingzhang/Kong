package kongproto

import (
	"net/url"
	"path"
	"strings"
)

// FeatureBrowserHostV1 says the host can open web pages in its own Kong app
// for a paired device to stream: browserhost.open, browserhost.command and
// browserhost.state.
const FeatureBrowserHostV1 = "browserhost_v1"

// BrowserHostAction is the reverse RPC action kongd sends its local Kong app
// for every browserhost method. The app lists it in ClientSelfInfo.Actions.
const BrowserHostAction = "browser_host"

// Browser host error codes.
const (
	// ErrCodeBrowserHostAppUnavailable means Kong is not open on the host.
	ErrCodeBrowserHostAppUnavailable = "browser_host_app_unavailable"
	// ErrCodeBrowserHostAppOutdated means the host's Kong cannot host pages.
	ErrCodeBrowserHostAppOutdated = "browser_host_app_outdated"
	// ErrCodeBrowserHostPageGone means the page closed on the host.
	ErrCodeBrowserHostPageGone = "browser_host_page_gone"
)

// Browser host commands.
const (
	BrowserHostCmdNavigate = "navigate"
	BrowserHostCmdBack     = "back"
	BrowserHostCmdForward  = "forward"
	BrowserHostCmdReload   = "reload"
	BrowserHostCmdStop     = "stop"
	// BrowserHostCmdPlace moves the page onto DisplayID, filling it, and
	// brings it in front of the host's other pages there.
	BrowserHostCmdPlace = "place"
	// BrowserHostCmdHide hides the page, as before its display goes away.
	BrowserHostCmdHide  = "hide"
	BrowserHostCmdClose = "close"
)

// BrowserHostOpenInput opens URL in a new page that fills DisplayID. URL is
// an http(s) address, or the file:// URL of an HTML file on the host, which
// may load the files in its folder.
type BrowserHostOpenInput struct {
	URL       string `json:"url"`
	DisplayID uint32 `json:"display_id"`
}

// BrowserHostCommandInput drives the page PageID.
type BrowserHostCommandInput struct {
	PageID    string `json:"page_id"`
	Command   string `json:"command"`
	URL       string `json:"url,omitempty"`
	DisplayID uint32 `json:"display_id,omitempty"`
}

// BrowserHostStateInput asks for the state of PageID. Asking also keeps the
// page alive: the host closes pages nobody asked about for a while.
type BrowserHostStateInput struct {
	PageID string `json:"page_id"`
}

// BrowserHostPageState is what the streaming device needs to draw the page's
// address bar. Popups are the addresses the page tried to open in new
// windows since the last state; each is reported once.
type BrowserHostPageState struct {
	PageID       string   `json:"page_id"`
	URL          string   `json:"url"`
	Title        string   `json:"title,omitempty"`
	Loading      bool     `json:"loading,omitempty"`
	CanGoBack    bool     `json:"can_go_back,omitempty"`
	CanGoForward bool     `json:"can_go_forward,omitempty"`
	Error        string   `json:"error,omitempty"`
	Popups       []string `json:"popups,omitempty"`
	// DisplayID is the display the page fills, 0 while it is hidden because
	// its display went away.
	DisplayID uint32 `json:"display_id,omitempty"`
}

// BrowserHostRequest is the payload of the BrowserHostAction reverse RPC.
// Exactly one of Open, Command and State is set.
type BrowserHostRequest struct {
	Open    *BrowserHostOpenInput    `json:"open,omitempty"`
	Command *BrowserHostCommandInput `json:"command,omitempty"`
	State   *BrowserHostStateInput   `json:"state,omitempty"`
}

// BrowserHostFilePath returns the path of rawURL when it is the file:// URL
// of an HTML file on this host.
func BrowserHostFilePath(rawURL string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || !strings.EqualFold(u.Scheme, "file") || (u.Host != "" && !strings.EqualFold(u.Host, "localhost")) {
		return "", false
	}
	p := path.Clean(u.Path)
	if !path.IsAbs(p) {
		return "", false
	}
	switch strings.ToLower(path.Ext(p)) {
	case ".html", ".htm":
		return p, true
	}
	return "", false
}
