package browser

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/locales"
)

// PanelOpts parameterizes rendering a browser tab in the right panel.
type PanelOpts struct {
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

func (c *Controller) openExternal(page *PageSurface, services ui.Services) {
	if !c.host.RuntimeReady() || page == nil || page.BrowserURL == "" {
		return
	}
	services.OpenURL(page.BrowserURL)
}

// RenderPanel renders the URL bar and WebView or local dev-server empty state for page.
func (c *Controller) RenderPanel(uc *ui.Context, page *PageSurface, opts PanelOpts) {
	if page == nil {
		return
	}
	if page.BrowserNodeID == "" && opts.ServerID != "" {
		page.BrowserNodeID = opts.ServerID
	}
	if page.BrowserAnchorBlockID == "" && opts.AnchorBlockID != "" {
		page.BrowserAnchorBlockID = opts.AnchorBlockID
	}
	p, tx := opts.Palette, opts.Tx
	syncTitle := func() {
		if opts.OnSyncSurface != nil {
			opts.OnSyncSurface(page)
		}
	}
	submitAddress := func() {
		if page.BrowserURL != "" && NormalizeURL(page.BrowserDraft) == page.BrowserURL {
			c.Reload(page)
		} else {
			c.Navigate(page, page.BrowserDraft)
			syncTitle()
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

		renderRouteChip(uc, "rp-browser-route-"+opts.SurfaceID, page, p, opts.SecondaryTone, tx, touch)

		inp := ui.TextInputBase(uc.Key("rp-browser-url-"+opts.SurfaceID), &page.BrowserDraft).
			Placeholder(tx.RpBrowserURLPlaceholder()).PlaceholderColor(opts.TertiaryTone).
			Grow(1).MinWidth(0).Height(inputH).Padding(0, 10).Radius(8).
			FontSize(urlFont).TextColor(p.Text).Background(p.SurfaceSubtle).Border(0.5, opts.PopoverBorder)
		inp.OnSubmit(submitAddress)

		normDraft := NormalizeURL(page.BrowserDraft)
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
					Label(tx.RpBrowserReload()).Tooltip(tx.RpBrowserReload())
				if reloadBtn.Pressed() {
					reloadBtn.Background(p.Pressed)
				} else if kit.TouchHover(uc, reloadBtn) {
					reloadBtn.Background(p.Hover)
				}
				if touch {
					kit.ApplyTouchPressScale(uc, reloadBtn, 0.92, disableMotion)
				}
				reloadBtn.Children(func() { kit.RefreshIcon.ActionView(uc, opts.SecondaryTone) })
				reloadBtn.OnClick(func() {
					c.Reload(page)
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
			extBtn.OnClick(func() { c.openExternal(page, services) })
		}
	})
	if opts.HeaderHairline.A > 0 {
		ui.Box(uc).FillWidth().Height(0.5).Shrink(0).Background(opts.HeaderHairline)
	}

	if page.BrowserView != nil && !page.BrowserView.IsDestroyed() && page.BrowserURL != "" {
		ui.Column(uc.Key("rp-browser-wv-" + opts.SurfaceID)).Grow(1).FillWidth().MinHeight(0).Padding(8).Gap(6).Children(func() {
			if msg := page.errorText(tx); msg != "" {
				ui.Text(uc, msg).FontSize(11.5).TextColor(p.Danger).SingleLine().Ellipsis("…").Tooltip(msg).Selectable()
			}
			kit.RenderResizeSmoothWebView(uc, "rp-browser-wv-inner-"+opts.SurfaceID, page.BrowserView, kit.ResizeSmoothWebViewOpts{
				Radius:     8,
				Background: p.Canvas,
			})
		})
		return
	}

	c.renderEmpty(uc, page, opts, syncTitle)
}

func (c *Controller) renderEmpty(uc *ui.Context, page *PageSurface, opts PanelOpts, syncTitle func()) {
	p, tx := opts.Palette, opts.Tx
	ui.Column(uc.Key("rp-browser-empty-" + opts.SurfaceID)).Grow(1).FillWidth().MinHeight(0).Center().Padding(24).Gap(10).Children(func() {
		if page.routePending && page.route != nil {
			kit.RenderPixelOrbitSpinner(uc, 18, uc.Theme().Dark, p, kit.MotionContextDisabled(uc))
			ui.Text(uc, tx.RpBrowserRouteConnecting(page.route.Label())).FontSize(12.5).TextColor(opts.SecondaryTone).TextAlign(ui.Center)
			return
		}
		kit.RpBrowserIcon.StandardView(uc, opts.TertiaryTone)
		if page.BrowserURL != "" {
			ui.Text(uc, page.BrowserURL).Font(opts.MonoFont).FontSize(12.5).FontWeight(600).TextColor(p.Text).SingleLine()
		} else {
			ui.Text(uc, tx.RpBrowserEmptyTitle()).FontSize(12.5).TextColor(opts.SecondaryTone).TextAlign(ui.Center)
		}
		if msg := page.errorText(tx); msg != "" {
			ui.Text(uc, msg).FontSize(11.5).TextColor(p.Danger).TextAlign(ui.Center).MaxWidth(360).Selectable()
		}
		if page.routeFailure != nil && page.route != nil {
			c.renderRetry(uc, "rp-browser-retry-"+opts.SurfaceID, p, tx, page)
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
						c.Navigate(page, u)
						syncTitle()
						uc.Services().Invalidate()
					})
				}
			})
		}
	})
}

// renderRetry offers to load s again.
func (c *Controller) renderRetry(uc *ui.Context, key string, p kit.Palette, tx locales.Messages, s *PageSurface) {
	retry := tx.UpdatesActionRetry()
	ht := float32(25)
	if !c.host.IsDesktopPlatform() || c.host.UseTouchUI(uc) {
		ht = 44
	}
	b := ui.ButtonBase(uc.Key(key)).MinHeight(ht).Padding(0, 12).
		Radius(8).Center().Background(p.Canvas).Border(0.5, p.Border).Label(retry).
		OnClick(func() { c.Reload(s) })
	if b.Pressed() {
		b.Background(p.Pressed)
	} else if kit.TouchHover(uc, b) {
		b.Background(p.Hover)
	}
	b.Children(func() { ui.Text(uc, retry).FontSize(12).TextColor(p.Text) })
}

// renderRouteChip names, in the address bar, the computer a page's traffic
// leaves from.
func renderRouteChip(uc *ui.Context, key string, page *PageSurface, p kit.Palette, tone ui.Color, tx locales.Messages, touch bool) {
	if page.route == nil || page.route.Label() == "" {
		return
	}
	h, font := float32(22), float32(11)
	if touch {
		h, font = 28, 12
	}
	tip := tx.RpBrowserRouteTooltip(page.route.Label())
	ui.Row(uc.Key(key)).Height(h).Padding(0, 7).Gap(4).Radius(h/2).AlignItems(ui.Center).Shrink(1).MinWidth(0).
		MaxWidth(160).Background(p.SurfaceSubtle).Border(0.5, p.Border).Tooltip(tip).Label(tip).Children(func() {
		kit.WSRemoteDesktopIcon.View(uc, 12, tone)
		ui.Text(uc, page.route.Label()).FontSize(font).FontWeight(500).TextColor(tone).SingleLine().Ellipsis("…").MinWidth(0)
	})
}

// renderPage renders the WebView or retry error surface for s.
func (c *Controller) renderPage(uc *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages, s *PageSurface) {
	switch {
	case s.errorText(tx) != "":
		ui.Column(uc.Key("browser-page-error")).Grow(1).FillWidth().Center().Padding(7, 12).Gap(6).Children(func() {
			ui.Text(uc, s.errorText(tx)).FontSize(12).TextColor(p.Danger).TextAlign(ui.Center).Selectable()
			c.renderRetry(uc, "browser-page-retry", p, tx, s)
		})
	case s.BrowserView != nil && !s.BrowserView.IsDestroyed():
		bg := ui.Hex("#ffffff")
		if t.Dark {
			bg = ui.Hex("#141414")
		}
		kit.RenderResizeSmoothWebView(uc, "browser-page-view", s.BrowserView, kit.ResizeSmoothWebViewOpts{
			Background: bg,
		})
	}
}
