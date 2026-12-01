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
	if page.BrowserBridgePort > 0 {
		c.host.CloseLoopbackPort(page.BrowserBridgeNodeID, page.BrowserBridgePort)
		page.BrowserBridgeNodeID = ""
		page.BrowserBridgePort = 0
	}
	page.ExtensionPreview = nil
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
			wv.Page().OnDidFinishLoad(func() {
				if s.BrowserView == wv {
					s.BrowserCrashRecoveries = 0
				}
			})
			wv.Page().OnDidFailLoad(func(err *mygo.LoadError) {
				if s.BrowserView == wv && rightPanelBrowserMatchesLoadError(s, err) {
					s.BrowserErr = kit.FirstNonEmptyString(strings.TrimSpace(err.Description), "Failed to load page.")
					c.InvalidateSurface(s)
				}
			})
			wv.Page().OnRenderProcessGone(func(reason string) {
				c.handleRightPanelBrowserRenderProcessGone(s, wv, reason)
			})
			wv.Page().OnPageTitleUpdated(func(ev *mygo.TitleEvent) {
				if s.BrowserView != wv || s.ExtensionPreview == nil || s.SidebarAction != nil || ev == nil {
					return
				}
				title := strings.TrimSpace(ev.Title)
				if title == "" || title == "Artideck" || title == "Artifacts · Artideck" || title == "Ryugi" || title == "Artifacts · Ryugi" || title == s.Title {
					return
				}
				s.Title = title
				c.RememberInlineArtideckTitle(s.ExtensionPreview, title)
				c.InvalidateSurface(s)
			})
		}
		loadTargetURL := norm
		if s.ExtensionPreview == nil {
			if port, subpath, ok := nodebridge.ParseLocalhostURL(norm); ok && c.host.HasActiveKongdClient() {
				targetNode := c.host.TargetNodeID(s.BrowserNodeID)
				if s.BrowserBridgePort > 0 && (s.BrowserBridgePort != port || s.BrowserBridgeNodeID != targetNode) {
					c.host.CloseLoopbackPort(s.BrowserBridgeNodeID, s.BrowserBridgePort)
					s.BrowserBridgePort = 0
					s.BrowserBridgeNodeID = ""
				}
				bridgedURL, bErr := c.host.EnsureLoopbackPortURL(targetNode, port, subpath)
				if bErr != nil {
					s.BrowserErr = bErr.Error()
					return
				}
				s.BrowserBridgeNodeID = targetNode
				s.BrowserBridgePort = port
				loadTargetURL = bridgedURL
			} else if s.BrowserBridgePort > 0 {
				c.host.CloseLoopbackPort(s.BrowserBridgeNodeID, s.BrowserBridgePort)
				s.BrowserBridgePort = 0
				s.BrowserBridgeNodeID = ""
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

func (c *Controller) openRightPanelInExternalBrowser(page *PageSurface, services ui.Services) {
	if !c.host.RuntimeReady() || page == nil || page.BrowserURL == "" {
		return
	}
	fallbackURL, preview := page.BrowserURL, page.ExtensionPreview
	c.openArtideckArtifactExternal(preview, page.currentExtensionURL(), fallbackURL, func() bool {
		return page.ExtensionPreview == preview && page.BrowserURL == fallbackURL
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
	MonoFont       string
	DevServerPorts []int
	OnSyncSurface  func(page *PageSurface)
}

// RenderRightPanelBrowserSurface renders the URL bar and WebView or local dev-server empty state for page.
func (c *Controller) RenderRightPanelBrowserSurface(uc *ui.Context, page *PageSurface, opts RightPanelBrowserRenderOpts) {
	if page == nil {
		return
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
	ui.Row(uc.Key("rp-browser-bar-"+opts.SurfaceID)).FillWidth().Height(36).Shrink(0).Padding(0, 10).Gap(6).AlignItems(ui.Center).Children(func() {
		inp := ui.TextInputBase(uc.Key("rp-browser-url-"+opts.SurfaceID), &page.BrowserDraft).
			Placeholder(tx.RpBrowserURLPlaceholder()).PlaceholderColor(opts.TertiaryTone).
			Grow(1).MinWidth(0).Height(26).Padding(0, 8).Radius(6).
			FontSize(12).TextColor(p.Text).Background(p.SurfaceSubtle).Border(0.5, opts.PopoverBorder)
		inp.OnSubmit(submitAddress)

		goBtn := ui.ButtonBase(uc.Key("rp-browser-go-"+opts.SurfaceID)).Height(26).Padding(0, 10).Radius(6).Center().Shrink(0).
			Label(tx.RpBrowserGo()).Background(p.AccentContainer)
		goBtn.Children(func() {
			ui.Text(uc, tx.RpBrowserGo()).FontSize(11.5).FontWeight(600).TextColor(p.AccentOnContainer).SingleLine()
		})
		goBtn.OnClick(submitAddress)

		if page.BrowserURL != "" {
			reloadBtn := ui.ButtonBase(uc.Key("rp-browser-reload-"+opts.SurfaceID)).Size(26, 26).Radius(6).Center().Shrink(0).
				Label(tx.RpBrowserReload()).Tooltip(tx.RpBrowserReload()).Disabled(page.BrowserRefreshing)
			if reloadBtn.Hovered() {
				reloadBtn.Background(p.Hover)
			}
			reloadBtn.Children(func() { kit.RefreshIcon.ActionView(uc, opts.SecondaryTone) })
			reloadBtn.OnClick(func() {
				c.ReloadRightPanelBrowser(page)
				uc.Services().Invalidate()
			})

			extBtn := ui.ButtonBase(uc.Key("rp-browser-ext-"+opts.SurfaceID)).Size(26, 26).Radius(6).Center().Shrink(0).
				Label(tx.RpBrowserOpenExternal()).Tooltip(tx.RpBrowserOpenExternal())
			if extBtn.Hovered() {
				extBtn.Background(p.Hover)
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
			ui.WebView(uc, page.BrowserView).Grow(1).MinHeight(0).Radius(8).Clip()
		})
		return
	}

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
			ui.Row(uc).Gap(6).Wrap().Justify(ui.Center).Children(func() {
				for _, port := range opts.DevServerPorts {
					u := fmt.Sprintf("http://localhost:%d", port)
					pill := ui.ButtonBase(uc.Key(fmt.Sprintf("rp-srv-pill-%s-%d", opts.SurfaceID, port))).
						Height(24).Padding(0, 9).Radius(12).Center().Label(u).Background(opts.SegmentTrackBg)
					pill.Children(func() {
						ui.Text(uc, u).Font(opts.MonoFont).FontSize(11).TextColor(p.Accent).SingleLine()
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
