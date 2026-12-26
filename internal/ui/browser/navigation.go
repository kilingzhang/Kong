package browser

import (
	"net/url"
	"strings"

	"github.com/egoist/mygo"

	"kong/internal/nodebridge"
	"kong/internal/ui/kit"
)

// Navigate loads rawURL in s's WebView, creating the view and loopback bridge when needed.
func (c *Controller) Navigate(s *PageSurface, rawURL string) {
	if s == nil {
		return
	}
	norm := NormalizeURL(rawURL)
	s.BrowserURL = norm
	s.BrowserDraft = norm
	s.BrowserErr, s.routeFailure = "", nil
	if norm == "" {
		c.StopLoading(s)
		return
	}
	u, err := url.Parse(norm)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		c.StopLoading(s)
		s.BrowserErr = "Only http:// and https:// URLs are supported."
		return
	}
	if !s.LocalOnly && (c.navigateRemote(s, norm) || c.navigateThroughRoute(s, norm)) {
		if u.Host != "" {
			s.Title = u.Host
		}
		return
	}
	window := c.host.MainWindow()
	if c.host.RuntimeReady() && window != nil && !window.IsDestroyed() {
		if s.BrowserView == nil || s.BrowserView.IsDestroyed() {
			wv, wErr := window.NewWebView(mygo.WebViewOptions{BackgroundColor: c.pageBackground(), Page: c.swipePages(s, mygo.PageOptions{Untrusted: true})})
			if wErr != nil {
				s.BrowserErr = wErr.Error()
				s.Loading = false
				return
			}
			s.BrowserView = wv
			c.bindBrowserPageHandlers(s, wv)
		}
		loadTargetURL := norm
		if port, subpath, ok := nodebridge.ParseLocalhostURL(norm); ok && c.host.HasActiveKongdClient() {
			targetNode := c.host.TargetNodeID(s.BrowserNodeID)
			bridgedURL, bErr := c.ensureLoopbackBridge(s, targetNode, port, subpath, norm)
			if bErr != nil {
				s.BrowserErr = bErr.Error()
				s.Loading = false
				return
			}
			loadTargetURL = bridgedURL
		} else if s.BrowserBridgePort > 0 {
			c.releaseLoopbackBridge(s)
		}
		if lErr := s.BrowserView.Page().LoadURL(loadTargetURL); lErr != nil {
			s.BrowserErr = lErr.Error()
			s.Loading = false
			return
		}
		s.Loading = true
	}
	if u.Host != "" {
		s.Title = u.Host
	}
}

func (c *Controller) pageBackground() string {
	if c.host.IsDarkTheme() {
		return "#141414"
	}
	return "#ffffff"
}

// Reload reloads s, or navigates again when its WebView is gone.
func (c *Controller) Reload(s *PageSurface) {
	if s == nil {
		return
	}
	s.BrowserCrashRecoveries = 0
	if s.Remote != nil {
		s.BrowserErr = ""
		s.Remote.Reload()
		return
	}
	if s.route != nil && s.route.Err() != nil {
		// Try the computer again from the start.
		s.route.Release()
		s.route = nil
	}
	if s.routeFailure == nil && s.BrowserView != nil && !s.BrowserView.IsDestroyed() {
		s.BrowserErr = ""
		s.Loading = true
		s.BrowserView.Page().ReloadIgnoringCache()
		return
	}
	c.Navigate(s, s.BrowserURL)
}

// Destroy tears down page's WebView and loopback bridge.
func (c *Controller) Destroy(page *PageSurface) {
	if c == nil || page == nil {
		return
	}
	if page.Remote != nil {
		page.Remote.Close()
		page.Remote = nil
	}
	if page.BrowserView != nil && !page.BrowserView.IsDestroyed() {
		page.BrowserView.Destroy()
	}
	page.BrowserView = nil
	c.releaseLoopbackBridge(page)
	if page.route != nil {
		page.route.Release()
		page.route = nil
	}
}

func (s *PageSurface) displayURLForPageURL(pageURL string) string {
	trimmed := strings.TrimSpace(pageURL)
	if s == nil || s.BrowserBridgedOrigin == "" || s.BrowserBridgedLogicalOrigin == "" {
		return trimmed
	}
	if browserPageOrigin(trimmed) != s.BrowserBridgedOrigin {
		return trimmed
	}
	u, err := url.Parse(trimmed)
	lu, lErr := url.Parse(s.BrowserBridgedLogicalOrigin)
	if err != nil || lErr != nil || lu.Host == "" {
		return trimmed
	}
	u.Scheme = lu.Scheme
	u.Host = lu.Host
	return u.String()
}

// commitNavigatedURL records the page URL a navigation reached, keeping an
// address the user is still typing instead of replacing it.
func (s *PageSurface) commitNavigatedURL(displayURL string) {
	prev := s.BrowserURL
	s.BrowserURL = displayURL
	if !s.address.focused || strings.TrimSpace(s.BrowserDraft) == "" || s.BrowserDraft == prev {
		s.BrowserDraft = displayURL
	}
}

func (c *Controller) forEachActiveBrowserPage(fn func(*PageSurface) bool) {
	if c == nil || fn == nil {
		return
	}
	if c.host != nil {
		for _, p := range c.host.RightPanelPages() {
			if p != nil && !fn(p) {
				return
			}
		}
	}
	if c.MobilePreview != nil && !fn(c.MobilePreview) {
		return
	}
	for _, p := range c.MobilePreviewBack {
		if p != nil && !fn(p) {
			return
		}
	}
}

func (c *Controller) releaseLoopbackBridge(page *PageSurface) {
	if c == nil || page == nil || page.BrowserBridgePort <= 0 {
		return
	}
	nodeID, port := page.BrowserBridgeNodeID, page.BrowserBridgePort
	page.BrowserBridgeNodeID = ""
	page.BrowserBridgePort = 0
	page.BrowserBridgedOrigin = ""
	page.BrowserBridgedLogicalOrigin = ""
	stillInUse := false
	c.forEachActiveBrowserPage(func(other *PageSurface) bool {
		if other != page && other.BrowserBridgePort == port && other.BrowserBridgeNodeID == nodeID {
			stillInUse = true
			return false
		}
		return true
	})
	if !stillInUse && c.host != nil {
		c.host.CloseLoopbackPort(nodeID, port)
	}
}

func (c *Controller) ensureLoopbackBridge(s *PageSurface, targetNode string, port int, subpath, logicalURL string) (string, error) {
	if s.BrowserBridgePort > 0 && (s.BrowserBridgePort != port || s.BrowserBridgeNodeID != targetNode) {
		c.releaseLoopbackBridge(s)
	}
	bridgedURL, err := c.host.EnsureLoopbackPortURL(targetNode, port, subpath)
	if err != nil {
		return "", err
	}
	s.BrowserBridgeNodeID = targetNode
	s.BrowserBridgePort = port
	s.BrowserBridgedOrigin = browserPageOrigin(bridgedURL)
	s.BrowserBridgedLogicalOrigin = browserPageOrigin(logicalURL)
	return bridgedURL, nil
}

// openFromSurface opens a link from s in a new page with the same target.
func (c *Controller) openFromSurface(s *PageSurface, rawURL string) {
	anchorBlockID, serverID := strings.TrimSpace(s.BrowserAnchorBlockID), strings.TrimSpace(s.BrowserNodeID)
	c.host.PostUIUpdate(func() { c.Open(anchorBlockID, serverID, rawURL) })
}

func (c *Controller) handleBrowserWindowOpen(s *PageSurface, req mygo.WindowOpenRequest) *mygo.WindowOptions {
	target, ok := parseWebHTTPURL(req.URL)
	if s == nil || !ok {
		return nil
	}
	if req.UserInitiated || (!c.host.IsDesktopPlatform() && !c.host.WindowMinimizedOrBackgrounded()) {
		c.openFromSurface(s, target)
	}
	return nil
}

func (c *Controller) handleBrowserWillNavigate(s *PageSurface, e *mygo.NavigateEvent) {
	if s == nil || e == nil {
		return
	}
	rawURL := strings.TrimSpace(e.URL)
	if rawURL == "" {
		return
	}
	if u, err := url.Parse(rawURL); err == nil && strings.EqualFold(u.Scheme, "about") {
		return
	}
	navOrigin := browserPageOrigin(rawURL)
	sameOrigin := navOrigin != "" && (navOrigin == browserPageOrigin(s.BrowserURL) ||
		(s.BrowserBridgedOrigin != "" && navOrigin == s.BrowserBridgedOrigin))
	target, isHTTP := parseWebHTTPURL(rawURL)
	if !isHTTP {
		if !sameOrigin {
			e.PreventDefault()
			s.Loading = false
			c.host.InvalidateAllWindows()
		}
		return
	}
	s.Loading = true
	if s.route != nil {
		// A localhost port not forwarded yet would be blocked: forward it first.
		if port, ok := loopbackPort(target); ok && !s.route.Forwards(port) {
			e.PreventDefault()
			origView := s.BrowserView
			c.host.PostUIUpdate(func() {
				if s.BrowserView == origView {
					c.Navigate(s, target)
					c.host.InvalidateAllWindows()
				}
			})
		}
		c.host.InvalidateAllWindows()
		return
	}
	port, subpath, ok := nodebridge.ParseLocalhostURL(target)
	if !ok || (s.BrowserBridgedOrigin != "" && navOrigin == s.BrowserBridgedOrigin) || !c.host.HasActiveKongdClient() {
		return
	}
	e.PreventDefault()
	origView := s.BrowserView
	c.host.PostUIUpdate(func() {
		if s.BrowserView != origView {
			return
		}
		targetNode := c.host.TargetNodeID(s.BrowserNodeID)
		bridgedURL, bErr := c.ensureLoopbackBridge(s, targetNode, port, subpath, target)
		if bErr != nil {
			s.BrowserErr = bErr.Error()
			c.host.InvalidateAllWindows()
			return
		}
		prevHost := initialBrowserTitle(s.BrowserURL)
		s.BrowserURL = target
		s.BrowserDraft = target
		s.BrowserErr = ""
		if nextHost := initialBrowserTitle(target); nextHost != "" &&
			(s.Title == "" || strings.EqualFold(s.Title, prevHost)) {
			s.Title = nextHost
		}
		if s.BrowserView != nil && !s.BrowserView.IsDestroyed() {
			if lErr := s.BrowserView.Page().LoadURL(bridgedURL); lErr != nil {
				s.BrowserErr = lErr.Error()
				s.Loading = false
			}
		}
		c.host.InvalidateAllWindows()
	})
	c.host.InvalidateAllWindows()
}

func (c *Controller) bindBrowserPageHandlers(s *PageSurface, wv *mygo.WebView) {
	page := wv.Page()
	page.SetWindowOpenHandler(func(req mygo.WindowOpenRequest) *mygo.WindowOptions {
		if s.BrowserView != wv {
			return nil
		}
		return c.handleBrowserWindowOpen(s, req)
	})
	page.OnWillNavigate(func(e *mygo.NavigateEvent) {
		if s.BrowserView != wv {
			return
		}
		c.handleBrowserWillNavigate(s, e)
	})
	page.OnDidNavigate(func(navURL string) {
		if s.BrowserView != wv {
			return
		}
		trimmed := strings.TrimSpace(navURL)
		if trimmed == "" {
			return
		}
		if u, err := url.Parse(trimmed); err == nil && strings.EqualFold(u.Scheme, "about") {
			return
		}
		c.host.PostUIUpdate(func() {
			if s.BrowserView != wv {
				return
			}
			prevHost := initialBrowserTitle(s.BrowserURL)
			displayURL := s.displayURLForPageURL(trimmed)
			s.commitNavigatedURL(displayURL)
			s.BrowserErr, s.routeFailure = "", nil
			s.FindMatches, s.FindActive = 0, 0
			if u, err := url.Parse(displayURL); err == nil && u.Host != "" &&
				(s.Title == "" || strings.EqualFold(s.Title, prevHost)) {
				s.Title = u.Host
			}
			c.host.InvalidateAllWindows()
		})
	})
	page.OnDidFinishLoad(func() {
		if s.BrowserView != wv {
			return
		}
		current := strings.TrimSpace(wv.Page().URL())
		if current == "" || current == "about:blank" {
			return
		}
		if origin := browserPageOrigin(current); origin != "" &&
			origin != browserPageOrigin(s.BrowserURL) && origin != s.BrowserBridgedOrigin {
			return
		}
		s.BrowserCrashRecoveries = 0
		s.Loading = false
		if s.FindOpen && strings.TrimSpace(s.FindQuery) != "" {
			c.find(s, mygo.FindOptions{FindNext: true, MatchCase: s.FindMatchCase})
			c.host.InvalidateAllWindows()
		}
	})
	page.OnDidFailLoad(func(err *mygo.LoadError) {
		if s.BrowserView == wv && matchesLoadError(s, err) {
			c.loadFailed(s, err)
			c.host.InvalidateAllWindows()
		}
	})
	page.OnRenderProcessGone(func(reason string) {
		c.handleRenderProcessGone(s, wv, reason)
	})
	page.OnPageTitleUpdated(func(ev *mygo.TitleEvent) {
		if s.BrowserView != wv || ev == nil {
			return
		}
		title := strings.TrimSpace(ev.Title)
		if title == "" || title == s.Title {
			return
		}
		c.host.PostUIUpdate(func() {
			if s.BrowserView == wv && title != s.Title {
				s.Title = title
				c.host.InvalidateAllWindows()
			}
		})
	})
}

// matchesLoadError reports whether err belongs to the page s is showing, ignoring cancellations.
func matchesLoadError(s *PageSurface, err *mygo.LoadError) bool {
	if s == nil || err == nil || err.Code == -999 || err.Code == 102 {
		return false
	}
	errURL := strings.TrimSpace(err.URL)
	return errURL == "" || strings.TrimRight(errURL, "/") == strings.TrimRight(strings.TrimSpace(s.BrowserURL), "/")
}

func (c *Controller) handleRenderProcessGone(s *PageSurface, wv *mygo.WebView, reason string) {
	if s == nil || s.BrowserView != wv {
		return
	}
	if wv != nil && !wv.IsDestroyed() {
		wv.Destroy()
	}
	s.BrowserView = nil
	s.Loading = false
	if s.BrowserCrashRecoveries < 2 && s.BrowserURL != "" {
		s.BrowserCrashRecoveries++
		c.Navigate(s, s.BrowserURL)
	} else {
		s.BrowserErr = kit.FirstNonEmptyString(strings.TrimSpace(reason), "Web view process terminated.")
	}
	c.host.InvalidateAllWindows()
}
