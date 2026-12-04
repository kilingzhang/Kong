package extensions

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/kongrpc"
	"kong/internal/nodebridge"
	"kong/internal/ui/kit"
	"kong/locales"
)

// NormalizeRightPanelBrowserURL normalizes a typed URL in the right-panel browser bar.
func NormalizeRightPanelBrowserURL(raw string) string {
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

func rightPanelBrowserMatchesLoadError(s *PageSurface, err *mygo.LoadError) bool {
	if s == nil || err == nil || err.Code == -999 || err.Code == 102 {
		return false
	}
	errURL := strings.TrimSpace(err.URL)
	if errURL == "" {
		return true
	}
	if strings.TrimRight(errURL, "/") == strings.TrimRight(strings.TrimSpace(s.BrowserURL), "/") {
		return true
	}
	if s.ExtensionPreview != nil {
		if wantOrigin := nodebridge.ViewOrigin(s.BrowserURL); wantOrigin != "" && nodebridge.ViewOrigin(errURL) == wantOrigin {
			return true
		}
	}
	return false
}

func (c *Controller) handleRightPanelBrowserRenderProcessGone(s *PageSurface, wv *mygo.WebView, reason string) {
	if s == nil || s.BrowserView != wv {
		return
	}
	if wv != nil && !wv.IsDestroyed() {
		wv.Destroy()
	}
	s.BrowserView = nil
	if s.ExtensionPreview != nil {
		if s.BrowserCrashRecoveries < 2 {
			s.BrowserCrashRecoveries++
			if s.InlineArtideck != nil && !c.InlineArtideckCanFinish(s.InlineArtideck, s.ExtensionPreview) {
				s.BrowserURL = ""
				c.InvalidateSurface(s)
				return
			}
			c.LoadArtifactPreview(s.ExtensionPreview, s)
			return
		}
		s.BrowserErr = kit.FirstNonEmptyString(strings.TrimSpace(reason), "Web view process terminated.")
		c.InvalidateSurface(s)
		return
	}
	if s.BrowserCrashRecoveries < 2 && s.BrowserURL != "" {
		s.BrowserCrashRecoveries++
		c.NavigateRightPanelBrowser(s, s.BrowserURL)
		c.InvalidateSurface(s)
		return
	}
	s.BrowserErr = kit.FirstNonEmptyString(strings.TrimSpace(reason), "Web view process terminated.")
	c.InvalidateSurface(s)
}

// DestroyRightPanelPageResources tears down WebView, preview cancellations, origins, and loopback bridges for page.
func (c *Controller) DestroyRightPanelPageResources(page *PageSurface) {
	if c == nil || page == nil {
		return
	}
	if c.DetachInlineArtideckSurface(page) {
		return
	}
	if page.BrowserView != nil && !page.BrowserView.IsDestroyed() {
		page.BrowserView.Destroy()
	}
	page.BrowserView = nil
	if page.ExtensionPreviewCancel != nil {
		page.ExtensionPreviewCancel()
		page.ExtensionPreviewCancel = nil
	}
	if page.ExtensionPreview != nil {
		originURL := page.BrowserURL
		page.BrowserURL = ""
		c.ReleaseViewOrigin(originURL)
	}
	c.releaseLoopbackBridge(page)
	page.ExtensionPreview = nil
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

func (s *PageSurface) targetContext() (anchorBlockID, serverID string) {
	if s == nil {
		return "", ""
	}
	anchorBlockID = strings.TrimSpace(s.BrowserAnchorBlockID)
	serverID = strings.TrimSpace(s.BrowserNodeID)
	if s.ExtensionPreview != nil {
		if anchorBlockID == "" {
			anchorBlockID = strings.TrimSpace(s.ExtensionPreview.AnchorBlockID)
		}
		if serverID == "" {
			serverID = strings.TrimSpace(s.ExtensionPreview.ServerID)
		}
	}
	return anchorBlockID, serverID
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
	for _, p := range c.ActionWindows {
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

// OpenInternalURL opens rawURL in Kong's internal browser bound to anchorBlockID and serverID.
func (c *Controller) OpenInternalURL(anchorBlockID, serverID, rawURL string) bool {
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
		c.NavigateRightPanelBrowser(page, norm)
		c.host.InvalidateAllWindows()
		return true
	}
	c.pushMobileBrowserSurface(page)
	c.NavigateRightPanelBrowser(page, norm)
	c.host.InvalidateAllWindows()
	return true
}

func (c *Controller) openInternalURLFromSurface(s *PageSurface, rawURL string) {
	anchorBlockID, serverID := s.targetContext()
	fromStandalone := s != nil && s.BrowserWindow != nil
	c.host.PostUIUpdate(func() {
		if c.OpenInternalURL(anchorBlockID, serverID, rawURL) && fromStandalone && c.host.IsDesktopPlatform() {
			c.host.ShowMainWindow()
		}
	})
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

func isExtensionSurface(s *PageSurface) bool {
	return s != nil && (s.ExtensionPreview != nil || s.SidebarAction != nil)
}

func (c *Controller) handleBrowserWindowOpen(s *PageSurface, req mygo.WindowOpenRequest) *mygo.WindowOptions {
	target, ok := parseWebHTTPURL(req.URL)
	if s == nil || !ok {
		return nil
	}
	if isExtensionSurface(s) {
		if req.UserInitiated || s.BrowserWindow != nil || !c.host.WindowMinimizedOrBackgrounded() {
			c.openInternalURLFromSurface(s, target)
		}
		return nil
	}
	if req.UserInitiated || (!c.host.IsDesktopPlatform() && !c.host.WindowMinimizedOrBackgrounded()) {
		c.openInternalURLFromSurface(s, target)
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
	if isExtensionSurface(s) {
		if sameOrigin {
			return
		}
		e.PreventDefault()
		if e.UserInitiated {
			if target, ok := parseWebHTTPURL(rawURL); ok {
				c.openInternalURLFromSurface(s, target)
			}
		}
		return
	}
	target, isHTTP := parseWebHTTPURL(rawURL)
	if !isHTTP {
		if !sameOrigin {
			e.PreventDefault()
		}
		return
	}
	if port, subpath, ok := nodebridge.ParseLocalhostURL(target); ok {
		if s.BrowserBridgedOrigin != "" && navOrigin == s.BrowserBridgedOrigin {
			return
		}
		if c.host.HasActiveKongdClient() {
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
					c.InvalidateSurface(s)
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
					}
				}
				c.InvalidateSurface(s)
			})
			return
		}
	}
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
		if s.BrowserView != wv || isExtensionSurface(s) {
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
			s.BrowserURL = displayURL
			s.BrowserDraft = displayURL
			s.BrowserErr = ""
			if u, err := url.Parse(displayURL); err == nil && u.Host != "" &&
				(s.Title == "" || strings.EqualFold(s.Title, prevHost)) {
				s.Title = u.Host
			}
			c.InvalidateSurface(s)
		})
	})
	page.OnDidFinishLoad(func() {
		if s.BrowserView == wv {
			s.BrowserCrashRecoveries = 0
		}
	})
	page.OnDidFailLoad(func(err *mygo.LoadError) {
		if s.BrowserView == wv && rightPanelBrowserMatchesLoadError(s, err) {
			s.BrowserErr = kit.FirstNonEmptyString(strings.TrimSpace(err.Description), "Failed to load page.")
			c.InvalidateSurface(s)
		}
	})
	page.OnRenderProcessGone(func(reason string) {
		c.handleRightPanelBrowserRenderProcessGone(s, wv, reason)
	})
	page.OnPageTitleUpdated(func(ev *mygo.TitleEvent) {
		if s.BrowserView != wv || ev == nil {
			return
		}
		title := strings.TrimSpace(ev.Title)
		if title == "" || title == s.Title {
			return
		}
		if s.ExtensionPreview != nil && s.SidebarAction == nil {
			if title == "Artideck" || title == "Artifacts · Artideck" || title == "Ryugi" || title == "Artifacts · Ryugi" {
				return
			}
			s.Title = title
			c.RememberInlineArtideckTitle(s.ExtensionPreview, title)
			c.InvalidateSurface(s)
			return
		}
		if !isExtensionSurface(s) {
			c.host.PostUIUpdate(func() {
				if s.BrowserView == wv && title != s.Title {
					s.Title = title
					c.InvalidateSurface(s)
				}
			})
		}
	})
}

// NavigateRightPanelBrowser loads rawURL in s's WebView, creating the view and loopback bridge when needed.
func (c *Controller) NavigateRightPanelBrowser(s *PageSurface, rawURL string) {
	if s == nil {
		return
	}
	norm := NormalizeRightPanelBrowserURL(rawURL)
	originURL := s.BrowserURL
	sameURL := originURL != "" && originURL == norm
	s.BrowserURL = norm
	s.BrowserDraft = norm
	s.BrowserErr = ""
	s.ExtensionTicketErr = false
	if s.ExtensionPreview != nil && nodebridge.ViewOrigin(originURL) != nodebridge.ViewOrigin(norm) {
		c.ReleaseViewOrigin(originURL)
	}
	if norm == "" {
		return
	}
	u, err := url.Parse(norm)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		s.BrowserErr = "Only http:// and https:// URLs are supported."
		return
	}
	var extLocaleTag string
	if s.ExtensionPreview != nil {
		extLocaleTag, _, _ = nodebridge.BrowserLocale(c.host.CurrentLocale())
		if s.BrowserView != nil && !s.BrowserView.IsDestroyed() && s.ExtensionLocale != extLocaleTag {
			s.BrowserView.Destroy()
			s.BrowserView = nil
		}
		s.ExtensionLocale = extLocaleTag
	} else if s.ExtensionLocale != "" {
		if s.BrowserView != nil && !s.BrowserView.IsDestroyed() {
			s.BrowserView.Destroy()
			s.BrowserView = nil
		}
		s.ExtensionLocale = ""
	}
	host := s.BrowserWindow
	if host == nil {
		host = c.host.MainWindow()
	}
	if c.host.RuntimeReady() && host != nil && !host.IsDestroyed() {
		created := false
		if s.BrowserView == nil || s.BrowserView.IsDestroyed() {
			pageOpts := mygo.PageOptions{Untrusted: true}
			if s.ExtensionPreview != nil {
				pageOpts.PreloadScript = nodebridge.LocalePreloadScript(extLocaleTag)
				pageOpts.PreloadAllFrames = true
			}
			bgColor := "#ffffff"
			if c.host.IsDarkTheme() {
				bgColor = "#141414"
			}
			wv, wErr := host.NewWebView(mygo.WebViewOptions{BackgroundColor: bgColor, Page: pageOpts})
			if wErr != nil {
				s.BrowserErr = wErr.Error()
				return
			}
			s.BrowserView = wv
			created = true
			c.bindBrowserPageHandlers(s, wv)
		}
		loadTargetURL := norm
		if s.ExtensionPreview == nil {
			if port, subpath, ok := nodebridge.ParseLocalhostURL(norm); ok && c.host.HasActiveKongdClient() {
				targetNode := c.host.TargetNodeID(s.BrowserNodeID)
				bridgedURL, bErr := c.ensureLoopbackBridge(s, targetNode, port, subpath, norm)
				if bErr != nil {
					s.BrowserErr = bErr.Error()
					return
				}
				loadTargetURL = bridgedURL
			} else if s.BrowserBridgePort > 0 {
				c.releaseLoopbackBridge(s)
			}
		}
		if !created && sameURL && s.ExtensionPreview != nil {
			s.BrowserView.Page().ReloadIgnoringCache()
		} else if lErr := s.BrowserView.Page().LoadURL(loadTargetURL); lErr != nil {
			s.BrowserErr = lErr.Error()
			return
		}
	}
	if s.ExtensionPreview != nil && strings.TrimSpace(s.ExtensionPreview.Card.Title) != "" {
		s.Title = s.ExtensionPreview.Card.Title
	} else if u.Host != "" {
		s.Title = u.Host
	}
}

// ReloadRightPanelBrowser reloads or re-navigates s cleanly.
func (c *Controller) ReloadRightPanelBrowser(s *PageSurface) {
	if s == nil {
		return
	}
	s.BrowserCrashRecoveries = 0
	if s.ExtensionPreview != nil {
		c.LoadArtifactPreview(s.ExtensionPreview, s)
		return
	}
	if s.BrowserView != nil && !s.BrowserView.IsDestroyed() {
		s.BrowserErr = ""
		s.BrowserView.Page().ReloadIgnoringCache()
		return
	}
	c.NavigateRightPanelBrowser(s, s.BrowserURL)
}

func (s *PageSurface) currentExtensionURL() string {
	if s.BrowserView != nil && !s.BrowserView.IsDestroyed() {
		pageURL := strings.TrimSpace(s.BrowserView.Page().URL())
		if origin := nodebridge.ViewOrigin(s.BrowserURL); origin != "" && nodebridge.ViewOrigin(pageURL) == origin {
			return pageURL
		}
	}
	return s.BrowserURL
}

func sameExtensionPreview(a, b *ArtifactPreview) bool {
	if a == b {
		return true
	}
	return a != nil && b != nil && a.SameArtifact(b) && a.viewQuery == b.viewQuery
}

func (c *Controller) openRightPanelInExternalBrowser(page *PageSurface, services ui.Services) {
	if !c.host.RuntimeReady() || page == nil || page.BrowserURL == "" {
		return
	}
	fallbackURL, preview := page.BrowserURL, page.ExtensionPreview
	c.openArtideckArtifactExternal(preview, page.currentExtensionURL(), fallbackURL, func() bool {
		return sameExtensionPreview(page.ExtensionPreview, preview) && page.BrowserURL == fallbackURL
	}, services.OpenURL)
}

func (c *Controller) openArtideckArtifactExternal(
	preview *ArtifactPreview, currentURL, fallbackURL string, stillValid func() bool, openURL func(string),
) {
	if openURL == nil {
		openURL = c.host.OpenExternalURL
	}
	if preview == nil || agentproto.CanonicalArtideckPluginID(preview.Card.PluginID) != agentproto.ArtideckPluginID || preview.ServerID == "" {
		if fallbackURL != "" {
			openURL(fallbackURL)
		}
		return
	}
	installed, loaded := c.host.ExtensionCatalogForServer(preview.ServerID)
	lan := artideckLANStatus(installed)
	known, enabled := loaded || lan != nil, lan != nil && lan.Enabled
	if known && !enabled {
		if fallbackURL != "" {
			openURL(fallbackURL)
		}
		return
	}
	finish := func(rawURL string, err error) {
		if stillValid != nil && !stillValid() {
			return
		}
		if err != nil {
			c.host.QueueErrorToast(c.host.Messages().RpBrowserOpenExternal(), err.Error())
			c.host.InvalidateAllWindows()
			return
		}
		if target := kit.FirstNonEmptyString(rawURL, fallbackURL); target != "" {
			openURL(target)
		}
	}
	call := c.host.CaptureServerNodeCall(preview.ServerID)
	if call == nil {
		if enabled {
			finish("", errors.New(c.host.Messages().RpBrowserConnectionUnavailable()))
		} else {
			finish("", nil)
		}
		return
	}
	request := kongrpc.ArtideckLANLinkInput{
		ProjectRoot: preview.Card.ProjectRoot, SessionID: preview.Card.SessionID,
		Subpath: preview.artifactSubpath(), ViewQuery: artideckViewQuery(currentURL),
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if !known {
			// A remote catalog may be unknown until visiting that host's settings.
			var snap kongrpc.PluginCatalogOutput
			if _, err := call(ctx, "plugin.catalog", nil, &snap); err == nil {
				status := artideckLANStatus(snap.Extensions)
				enabled = status != nil && status.Enabled
			}
		}
		var out kongrpc.ArtideckLANLinkOutput
		var err error
		if enabled {
			_, err = call(ctx, "plugin.artideck_lan_link", request, &out)
		}
		c.host.PostUIUpdate(func() { finish(out.URL, err) })
	}()
}

// RightPanelBrowserRenderOpts parameterizes rendering a browser/extension tab in the right panel.
type RightPanelBrowserRenderOpts struct {
	Theme          *ui.Theme
	Palette        kit.Palette
	SecondaryTone  ui.Color
	TertiaryTone   ui.Color
	PopoverBorder  ui.Color
	HeaderHairline ui.Color
	SegmentTrackBg ui.Color
	Tx             locales.Messages
	SurfaceID      string
	ServerID       string
	AnchorBlockID  string
	HostLabel      string
	MonoFont       string
	DevServerPorts []int
	OnSyncSurface  func(page *PageSurface)
}

// RenderRightPanelBrowserSurface renders the URL bar and WebView or local dev-server empty state for page.
func (c *Controller) RenderRightPanelBrowserSurface(uc *ui.Context, page *PageSurface, opts RightPanelBrowserRenderOpts) {
	if page == nil {
		return
	}
	if page.BrowserNodeID == "" && opts.ServerID != "" {
		page.BrowserNodeID = opts.ServerID
	}
	if page.BrowserAnchorBlockID == "" && opts.AnchorBlockID != "" {
		page.BrowserAnchorBlockID = opts.AnchorBlockID
	}
	t, p, tx := opts.Theme, opts.Palette, opts.Tx
	if page.InlineArtideck != nil || page.SidebarAction != nil {
		ui.Column(uc).Grow(1).FillWidth().MinHeight(0).Children(func() {
			c.RenderPage(uc, t, p, tx, page, true)
		})
		return
	}
	syncTitle := func() {
		if opts.OnSyncSurface != nil {
			opts.OnSyncSurface(page)
		}
	}
	submitAddress := func() {
		if page.BrowserURL != "" && NormalizeRightPanelBrowserURL(page.BrowserDraft) == page.BrowserURL {
			c.ReloadRightPanelBrowser(page)
		} else {
			originURL := page.BrowserURL
			if page.ExtensionPreviewCancel != nil {
				page.ExtensionPreviewCancel()
				page.ExtensionPreviewCancel = nil
			}
			page.ExtensionPreview = nil
			page.BrowserRefreshing = false
			page.RelPath = ""
			c.NavigateRightPanelBrowser(page, page.BrowserDraft)
			syncTitle()
			c.ReleaseViewOrigin(originURL)
		}
		uc.Services().Invalidate()
	}
	var canBack, canForward bool
	if page.BrowserView != nil && !page.BrowserView.IsDestroyed() {
		pg := page.BrowserView.Page()
		canBack = pg.CanGoBack()
		canForward = pg.CanGoForward()
	}
	touch := c.host.UseTouchUI(uc)
	phoneBar := touch && kit.IsPhoneWorkspace(uc)
	disableMotion := kit.MotionContextDisabled(uc)
	barH, btnSz, inputH, urlFont := float32(36), float32(26), float32(26), float32(12)
	if touch {
		barH, btnSz, inputH, urlFont = 44, 36, 34, 13.5
	}
	renderNavBtn := func(key, label string, icon kit.IconRef, enabled bool, action func(*mygo.Page)) {
		b := ui.ButtonBase(uc.Key(key)).Size(btnSz, btnSz).Radius(8).Center().Shrink(0).
			Label(label).Tooltip(label).Disabled(!enabled)
		tone := opts.SecondaryTone
		if !enabled {
			tone = opts.TertiaryTone.Alpha(0.45)
		} else if b.Pressed() {
			b.Background(p.Pressed)
		} else if kit.TouchHover(uc, b) {
			b.Background(p.Hover)
		}
		if touch && enabled {
			kit.ApplyTouchPressScale(uc, b, 0.92, disableMotion)
		}
		b.Children(func() { icon.ActionView(uc, tone) })
		b.OnClick(func() {
			if page.BrowserView != nil && !page.BrowserView.IsDestroyed() {
				action(page.BrowserView.Page())
			}
		})
	}
	ui.Row(uc.Key("rp-browser-bar-"+opts.SurfaceID)).FillWidth().Height(barH).Shrink(0).Padding(0, 10).Gap(6).AlignItems(ui.Center).Children(func() {
		renderNavBtn("rp-browser-back-"+opts.SurfaceID, tx.NavBack(), kit.NavBackIcon, canBack, func(pg *mygo.Page) { pg.GoBack() })
		if !phoneBar || canForward {
			renderNavBtn("rp-browser-fwd-"+opts.SurfaceID, tx.NavForward(), kit.NavForwardIcon, canForward, func(pg *mygo.Page) { pg.GoForward() })
		}

		inp := ui.TextInputBase(uc.Key("rp-browser-url-"+opts.SurfaceID), &page.BrowserDraft).
			Placeholder(tx.RpBrowserURLPlaceholder()).PlaceholderColor(opts.TertiaryTone).
			Grow(1).MinWidth(0).Height(inputH).Padding(0, 10).Radius(8).
			FontSize(urlFont).TextColor(p.Text).Background(p.SurfaceSubtle).Border(0.5, opts.PopoverBorder)
		inp.OnSubmit(submitAddress)

		normDraft := NormalizeRightPanelBrowserURL(page.BrowserDraft)
		showGo := !phoneBar || page.BrowserURL == "" || inp.Focused() || (normDraft != "" && normDraft != page.BrowserURL)
		if showGo {
			goBtn := ui.ButtonBase(uc.Key("rp-browser-go-"+opts.SurfaceID)).Height(inputH).Padding(0, 12).Radius(8).Center().Shrink(0).
				Label(tx.RpBrowserGo()).Background(p.AccentContainer)
			if goBtn.Pressed() {
				goBtn.Background(p.AccentContainer.Mix(p.Text, 0.08))
			}
			if touch {
				kit.ApplyTouchPressScale(uc, goBtn, 0.95, disableMotion)
			}
			goBtn.Children(func() {
				ui.Text(uc, tx.RpBrowserGo()).FontSize(12).FontWeight(600).TextColor(p.AccentOnContainer).SingleLine()
			})
			goBtn.OnClick(submitAddress)
		}

		if page.BrowserURL != "" {
			if !phoneBar || !showGo {
				reloadBtn := ui.ButtonBase(uc.Key("rp-browser-reload-"+opts.SurfaceID)).Size(btnSz, btnSz).Radius(8).Center().Shrink(0).
					Label(tx.RpBrowserReload()).Tooltip(tx.RpBrowserReload()).Disabled(page.BrowserRefreshing)
				if !page.BrowserRefreshing {
					if reloadBtn.Pressed() {
						reloadBtn.Background(p.Pressed)
					} else if kit.TouchHover(uc, reloadBtn) {
						reloadBtn.Background(p.Hover)
					}
					if touch {
						kit.ApplyTouchPressScale(uc, reloadBtn, 0.92, disableMotion)
					}
				}
				reloadBtn.Children(func() { kit.RefreshIcon.ActionView(uc, opts.SecondaryTone) })
				reloadBtn.OnClick(func() {
					c.ReloadRightPanelBrowser(page)
					uc.Services().Invalidate()
				})
			}

			extBtn := ui.ButtonBase(uc.Key("rp-browser-ext-"+opts.SurfaceID)).Size(btnSz, btnSz).Radius(8).Center().Shrink(0).
				Label(tx.RpBrowserOpenExternal()).Tooltip(tx.RpBrowserOpenExternal())
			if extBtn.Pressed() {
				extBtn.Background(p.Pressed)
			} else if kit.TouchHover(uc, extBtn) {
				extBtn.Background(p.Hover)
			}
			if touch {
				kit.ApplyTouchPressScale(uc, extBtn, 0.92, disableMotion)
			}
			extBtn.Children(func() {
				kit.ExternalOpenIcon.ActionView(uc, opts.SecondaryTone)
			})
			services := uc.Services()
			extBtn.OnClick(func() { c.openRightPanelInExternalBrowser(page, services) })
		}
	})
	if opts.HeaderHairline.A > 0 {
		ui.Box(uc).FillWidth().Height(0.5).Shrink(0).Background(opts.HeaderHairline)
	}

	if page.BrowserView != nil && !page.BrowserView.IsDestroyed() && page.BrowserURL != "" {
		ui.Column(uc.Key("rp-browser-wv-" + opts.SurfaceID)).Grow(1).FillWidth().MinHeight(0).Padding(8).Gap(6).Children(func() {
			if page.BrowserErr != "" {
				ui.Text(uc, page.BrowserErr).FontSize(11.5).TextColor(p.Danger).SingleLine().Ellipsis("…").Selectable()
			}
			kit.RenderResizeSmoothWebView(uc, "rp-browser-wv-inner-"+opts.SurfaceID, page.BrowserView, kit.ResizeSmoothWebViewOpts{
				Radius:     8,
				Background: p.Canvas,
			})
		})
		return
	}

	c.renderRightPanelBrowserEmpty(uc, page, opts, syncTitle)
}

func (c *Controller) renderRightPanelBrowserEmpty(uc *ui.Context, page *PageSurface, opts RightPanelBrowserRenderOpts, syncTitle func()) {
	p, tx := opts.Palette, opts.Tx
	ui.Column(uc.Key("rp-browser-empty-" + opts.SurfaceID)).Grow(1).FillWidth().MinHeight(0).Center().Padding(24).Gap(10).Children(func() {
		kit.RpBrowserIcon.StandardView(uc, opts.TertiaryTone)
		if page.BrowserURL != "" {
			ui.Text(uc, page.BrowserURL).Font(opts.MonoFont).FontSize(12.5).FontWeight(600).TextColor(p.Text).SingleLine()
		} else {
			ui.Text(uc, tx.RpBrowserEmptyTitle()).FontSize(12.5).TextColor(opts.SecondaryTone).TextAlign(ui.Center)
		}
		if page.BrowserErr != "" {
			ui.Text(uc, page.BrowserErr).FontSize(11.5).TextColor(p.Danger).TextAlign(ui.Center).Selectable()
		}
		if len(opts.DevServerPorts) > 0 {
			touch := kit.UsesTouchControls(uc)
			pillH, pillPadX, pillRad, pillFont := float32(24), float32(9), float32(12), float32(11)
			if touch {
				pillH, pillPadX, pillRad, pillFont = 34, 13, 17, 12
			}
			remoteHost := ""
			if c.host != nil && page.BrowserNodeID != "" && page.BrowserNodeID != kit.LocalServerID {
				if tn := c.host.TargetNodeID(page.BrowserNodeID); tn != "" && tn != kit.LocalServerID {
					remoteHost = strings.TrimSpace(opts.HostLabel)
					if remoteHost == "" {
						remoteHost = kit.FirstDisplayHostLabel(page.BrowserNodeID, opts.Tx.DevicesPairedUnnamed())
					}
				}
			}
			ui.Row(uc).Gap(6).Wrap().Justify(ui.Center).Children(func() {
				for _, port := range opts.DevServerPorts {
					u := fmt.Sprintf("http://localhost:%d", port)
					pillLbl := u
					if remoteHost != "" {
						pillLbl = remoteHost + " · " + u
					}
					pill := ui.ButtonBase(uc.Key(fmt.Sprintf("rp-srv-pill-%s-%d", opts.SurfaceID, port))).
						Height(pillH).Padding(0, pillPadX).Radius(pillRad).Center().Label(pillLbl).Background(opts.SegmentTrackBg)
					pill.Children(func() {
						ui.Text(uc, pillLbl).Font(opts.MonoFont).FontSize(pillFont).TextColor(p.Accent).SingleLine()
					})
					pill.OnClick(func() {
						c.NavigateRightPanelBrowser(page, u)
						syncTitle()
						uc.Services().Invalidate()
					})
				}
			})
		}
	})
}
