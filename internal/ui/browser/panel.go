package browser

import (
	"fmt"
	"strings"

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
	PaneWidth      float32
	OnSyncSurface  func(page *PageSurface)
}

func (c *Controller) openExternal(page *PageSurface, services ui.Services) {
	if !c.host.RuntimeReady() || page == nil || !c.CanOpenExternal(page) {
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
	if page.computer.label == "" && !page.computer.resolved && page.BrowserNodeID != "" &&
		page.BrowserNodeID != kit.LocalServerID && c.host.RuntimeReady() {
		page.computer.resolved = true
		page.computer.label = c.ComputerLabel(page.BrowserNodeID)
	}
	if page.Loading && !page.routePending && page.BrowserView != nil && !page.BrowserView.IsDestroyed() &&
		!page.BrowserView.Page().IsLoading() {
		page.Loading = false
	}
	p, tx := opts.Palette, opts.Tx
	syncTitle := func() {
		if opts.OnSyncSurface != nil {
			opts.OnSyncSurface(page)
		}
	}
	submitAddress := func() {
		if strings.TrimSpace(page.BrowserDraft) == "" {
			page.BrowserDraft = page.BrowserURL
			uc.Services().Invalidate()
			return
		}
		if page.BrowserURL != "" && NormalizeURL(page.BrowserDraft) == page.BrowserURL {
			c.Reload(page)
		} else {
			c.Navigate(page, page.BrowserDraft)
			syncTitle()
		}
		if page.BrowserView != nil && !page.BrowserView.IsDestroyed() {
			page.BrowserView.Focus()
		}
		uc.Services().Invalidate()
	}
	canBack, canForward := page.navState()
	touch := c.host.UseTouchUI(uc)
	phoneBar := touch && kit.IsPhoneWorkspace(uc)
	disableMotion := kit.MotionContextDisabled(uc)
	compactBar := opts.PaneWidth > 0 && opts.PaneWidth < 320
	barPad := float32(10)
	if compactBar {
		barPad = 6
	}
	barH, btnSz, inputH, urlFont := float32(36), float32(26), float32(26), float32(12)
	if touch {
		barH, btnSz, inputH, urlFont = 44, 36, 34, 13.5
	}
	line := func() {
		if opts.HeaderHairline.A > 0 {
			ui.Box(uc).FillWidth().Height(0.5).Shrink(0).Background(opts.HeaderHairline)
		}
	}
	toolbar := func() {
		c.renderPanelToolbar(uc, page, opts, panelToolbar{
			canBack: canBack, canForward: canForward,
			touch: touch, phoneBar: phoneBar, disableMotion: disableMotion, compactBar: compactBar,
			barPad: barPad, barH: barH, btnSz: btnSz, inputH: inputH, urlFont: urlFont,
			submitAddress: submitAddress,
		})
	}
	// On the phone the address stands at the bottom, over the tabs.
	if phoneBar {
		barH, inputH = barH+4, inputH+2
		defer func() {
			line()
			toolbar()
		}()
	} else {
		toolbar()
		line()
	}

	if page.Remote != nil && page.BrowserURL != "" {
		c.renderRemoteBody(uc, page, remoteBodyOpts{
			key: "rp-browser-remote-" + opts.SurfaceID, palette: p, tx: tx,
			secondary: opts.SecondaryTone, tertiary: opts.TertiaryTone,
			padding: 8, radius: 8, background: p.Canvas,
		})
		return
	}
	ui.Box(uc.Key("rp-browser-body-" + opts.SurfaceID)).Grow(1).FillWidth().MinHeight(0).Children(func() {
		if page.BrowserView != nil && !page.BrowserView.IsDestroyed() && page.BrowserURL != "" {
			c.renderPanelPage(uc, page, opts)
		} else {
			c.renderEmpty(uc, page, opts, syncTitle)
		}
		if page.FindOpen {
			findW := float32(0)
			if opts.PaneWidth > 0 {
				findW = min(360, max(250, opts.PaneWidth-12))
			}
			c.renderFindBar(uc, "rp-browser-find-"+opts.SurfaceID, page, p, tx, touch, findW)
		}
		if page.Loading {
			c.renderLoadingLine(uc, "rp-browser-loading-"+opts.SurfaceID, p, disableMotion)
		}
	})
}

// renderPanelPage draws the page of a tab, and over it what is wrong with it.
func (c *Controller) renderPanelPage(uc *ui.Context, page *PageSurface, opts PanelOpts) {
	ui.Column(uc.Key("rp-browser-wv-" + opts.SurfaceID)).Fill().Padding(8).Children(func() {
		kit.RenderResizeSmoothWebView(uc, "rp-browser-wv-inner-"+opts.SurfaceID, page.BrowserView, kit.ResizeSmoothWebViewOpts{
			Radius:     8,
			Background: opts.Palette.Canvas,
			BackSwipe:  true,
		})
		c.renderPageProblem(uc, "rp-browser-problem-"+opts.SurfaceID, opts.Tx, page, 8)
	})
}

// panelToolbar carries the values RenderPanel computes once for the address bar.
type panelToolbar struct {
	canBack, canForward bool
	touch, phoneBar     bool
	disableMotion       bool
	compactBar          bool
	barPad, barH        float32
	btnSz, inputH       float32
	urlFont             float32
	submitAddress       func()
}

// renderPanelToolbar draws the back, forward, route, address, and page
// controls at the top of a browser panel.
func (c *Controller) renderPanelToolbar(uc *ui.Context, page *PageSurface, opts PanelOpts, bar panelToolbar) {
	p, tx := opts.Palette, opts.Tx
	renderNavBtn := func(key, label string, icon kit.IconRef, enabled bool, action func()) {
		b := ui.ButtonBase(uc.Key(key)).Size(bar.btnSz, bar.btnSz).Radius(8).Center().Shrink(0).
			Label(label).Tooltip(label).Disabled(!enabled)
		tone := opts.SecondaryTone
		if !enabled {
			tone = opts.TertiaryTone.Alpha(0.45)
		} else if b.Pressed() {
			b.Background(p.Pressed)
		} else if kit.TouchHover(uc, b) {
			b.Background(p.Hover)
		}
		if bar.touch && enabled {
			kit.ApplyTouchPressScale(uc, b, 0.92, bar.disableMotion)
		}
		b.Children(func() { icon.ActionView(uc, tone) })
		b.OnClick(action)
	}
	ui.Row(uc.Key("rp-browser-bar-"+opts.SurfaceID)).FillWidth().Height(bar.barH).Shrink(0).Padding(0, bar.barPad).Gap(6).AlignItems(ui.Center).Children(func() {
		renderNavBtn("rp-browser-back-"+opts.SurfaceID, tx.NavBack(), kit.NavBackIcon, bar.canBack, page.goBack)
		if !bar.compactBar && (!bar.phoneBar || bar.canForward) {
			renderNavBtn("rp-browser-fwd-"+opts.SurfaceID, tx.NavForward(), kit.NavForwardIcon, bar.canForward, page.goForward)
		}

		if page.Remote != nil {
			renderRemoteHostChip(uc, "rp-browser-host-"+opts.SurfaceID, page, p, opts.SecondaryTone, tx, bar.touch)
		} else if host := page.computerLabel(); host != "" {
			renderRouteChip(uc, routeChipOpts{
				key: "rp-browser-route-" + opts.SurfaceID, host: host, palette: p,
				tone: opts.SecondaryTone, tx: tx, touch: bar.touch, compact: bar.compactBar,
			})
		}

		inp := ui.TextInputBase(uc.Key("rp-browser-url-"+opts.SurfaceID), &page.BrowserDraft).
			Placeholder(tx.RpBrowserURLPlaceholder()).PlaceholderColor(opts.TertiaryTone).
			Grow(1).MinWidth(0).Height(bar.inputH).Padding(0, 10).Radius(8).
			FontSize(bar.urlFont).TextColor(p.Text).Background(p.SurfaceSubtle).Border(0.5, opts.PopoverBorder).
			Label(tx.RpBrowserAddressTooltip())
		inp.Bind(&page.address.handle)
		page.address.focused = inp.Focused()
		inp.OnSubmit(bar.submitAddress)
		inp.OnTextKey(func(k ui.TextKey) bool {
			if k.Key != ui.KeyEscape {
				return false
			}
			if page.Loading {
				c.StopLoading(page)
			}
			page.BrowserDraft = page.BrowserURL
			if page.BrowserView != nil && !page.BrowserView.IsDestroyed() {
				page.BrowserView.Focus()
			}
			uc.Services().Invalidate()
			return true
		})
		if page.address.focusRequested {
			page.address.focusRequested = false
			page.address.handle.SelectAll(uc)
		}

		normDraft := NormalizeURL(page.BrowserDraft)
		showGo := page.BrowserURL == "" || (normDraft != "" && normDraft != page.BrowserURL)
		if showGo {
			goEnabled := strings.TrimSpace(page.BrowserDraft) != ""
			goBtn := ui.ButtonBase(uc.Key("rp-browser-go-"+opts.SurfaceID)).Height(bar.inputH).Padding(0, 12).Radius(8).Center().Shrink(0).
				Label(tx.RpBrowserGo()).Disabled(!goEnabled)
			if !goEnabled {
				goBtn.Background(p.SurfaceSubtle)
			} else if goBtn.Pressed() {
				goBtn.Background(p.AccentContainer.Mix(p.Text, 0.08))
			} else {
				goBtn.Background(p.AccentContainer)
			}
			if bar.touch {
				kit.ApplyTouchPressScale(uc, goBtn, 0.95, bar.disableMotion)
			}
			goBtn.Children(func() {
				ui.Text(uc, tx.RpBrowserGo()).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.AccentOnContainer).SingleLine()
			})
			goBtn.OnClick(bar.submitAddress)
		}

		if page.BrowserURL != "" {
			if !showGo {
				if page.Loading {
					stopBtn := ui.ButtonBase(uc.Key("rp-browser-stop-"+opts.SurfaceID)).Size(bar.btnSz, bar.btnSz).Radius(8).Center().Shrink(0).
						Label(tx.RpBrowserStop()).Tooltip(tx.RpBrowserStop())
					if stopBtn.Pressed() {
						stopBtn.Background(p.Pressed)
					} else if kit.TouchHover(uc, stopBtn) {
						stopBtn.Background(p.Hover)
					}
					if bar.touch {
						kit.ApplyTouchPressScale(uc, stopBtn, 0.92, bar.disableMotion)
					}
					stopBtn.Children(func() { kit.TdStopIcon.ActionView(uc, opts.SecondaryTone) })
					stopBtn.OnClick(func() { c.StopLoading(page) })
				} else {
					reloadBtn := ui.ButtonBase(uc.Key("rp-browser-reload-"+opts.SurfaceID)).Size(bar.btnSz, bar.btnSz).Radius(8).Center().Shrink(0).
						Label(tx.RpBrowserReload()).Tooltip(tx.RpBrowserReload())
					if reloadBtn.Pressed() {
						reloadBtn.Background(p.Pressed)
					} else if kit.TouchHover(uc, reloadBtn) {
						reloadBtn.Background(p.Hover)
					}
					if bar.touch {
						kit.ApplyTouchPressScale(uc, reloadBtn, 0.92, bar.disableMotion)
					}
					reloadBtn.Children(func() { kit.RefreshIcon.ActionView(uc, opts.SecondaryTone) })
					reloadBtn.OnClick(func() {
						c.Reload(page)
						uc.Services().Invalidate()
					})
				}
			}

			canExternal := c.CanOpenExternal(page)
			extTip := tx.RpBrowserOpenExternal()
			extTone := opts.SecondaryTone
			if !canExternal {
				extTip = tx.RpBrowserOpenExternalRemote(page.computerLabel())
				extTone = opts.TertiaryTone.Alpha(0.45)
			}
			extBtn := ui.ButtonBase(uc.Key("rp-browser-ext-"+opts.SurfaceID)).Size(bar.btnSz, bar.btnSz).Radius(8).Center().Shrink(0).
				Label(tx.RpBrowserOpenExternal()).Tooltip(extTip).Disabled(!canExternal)
			if extBtn.Pressed() {
				extBtn.Background(p.Pressed)
			} else if kit.TouchHover(uc, extBtn) {
				extBtn.Background(p.Hover)
			}
			if bar.touch {
				kit.ApplyTouchPressScale(uc, extBtn, 0.92, bar.disableMotion)
			}
			extBtn.Children(func() {
				kit.ExternalOpenIcon.ActionView(uc, extTone)
			})
			services := uc.Services()
			extBtn.OnClick(func() { c.openExternal(page, services) })
		}
	})
}

func (c *Controller) renderEmpty(uc *ui.Context, page *PageSurface, opts PanelOpts, syncTitle func()) {
	p, tx := opts.Palette, opts.Tx
	ui.Column(uc.Key("rp-browser-empty-" + opts.SurfaceID)).Grow(1).FillWidth().MinHeight(0).Center().Padding(24).Gap(10).Children(func() {
		if page.routePending && page.route != nil {
			kit.RenderPixelOrbitSpinner(uc, 18, uc.Theme().Dark, p, kit.MotionContextDisabled(uc))
			ui.Text(uc, tx.RpBrowserRouteConnecting(page.route.Label())).FontSize(kit.FontBody).TextColor(opts.SecondaryTone).TextAlign(ui.Center)
			return
		}
		if page.BrowserURL != "" {
			if page.computer.label != "" {
				kit.WSRemoteDesktopIcon.View(uc, 26, opts.TertiaryTone)
			} else {
				kit.RpBrowserIcon.StandardView(uc, opts.TertiaryTone)
			}
			ui.Text(uc, page.BrowserURL).Font(opts.MonoFont).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine()
		} else {
			kit.RenderEmptyMark(uc, p)
			if host := page.computer.label; host != "" {
				ui.Text(uc, tx.RpBrowserRemoteTitle(host)).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(p.Text).TextAlign(ui.Center)
				ui.Text(uc, tx.RpBrowserRemoteHint(host)).FontSize(kit.FontLabel).TextColor(opts.SecondaryTone).TextAlign(ui.Center).MaxWidth(340)
			} else {
				ui.Text(uc, tx.RpBrowserEmptyTitle()).FontSize(kit.FontBody).TextColor(opts.SecondaryTone).TextAlign(ui.Center)
			}
			if !c.host.UseTouchUI(uc) {
				ui.Text(uc, tx.RpBrowserShortcutHint()).FontSize(kit.FontCaption).TextColor(opts.TertiaryTone).TextAlign(ui.Center)
			}
		}
		if msg := page.errorText(tx); msg != "" {
			tip := msg
			if detail := page.errorDetail(); detail != "" {
				tip = msg + "\n" + detail
			}
			ui.Text(uc, msg).FontSize(kit.FontLabel).TextColor(p.Danger).TextAlign(ui.Center).MaxWidth(360).Selectable().Tooltip(tip)
			if page.BrowserURL != "" {
				c.renderRetry(uc, "rp-browser-retry-"+opts.SurfaceID, p, tx, page)
			}
		}
		if len(opts.DevServerPorts) > 0 {
			touch := kit.UsesTouchControls(uc)
			pillH, pillPadX, pillRad, pillFont := float32(24), float32(9), float32(12), kit.FontCaption
			if touch {
				pillH, pillPadX, pillRad, pillFont = 34, 13, 17, kit.FontLabel
			}
			remoteHost := ""
			if c.host != nil && page.BrowserNodeID != "" && page.BrowserNodeID != kit.LocalServerID {
				if tn := c.host.TargetNodeID(page.BrowserNodeID); tn != "" && tn != kit.LocalServerID {
					remoteHost = strings.TrimSpace(opts.HostLabel)
					if remoteHost == "" {
						remoteHost = kit.FirstDisplayHostLabel(page.BrowserNodeID, opts.Tx.DevicesUnnamed())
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
	b.Children(func() { ui.Text(uc, retry).FontSize(kit.FontLabel).TextColor(p.Text) })
}

// renderRouteChip names, in the address bar, the computer a page's traffic
// leaves from. A narrow bar shows only its icon.
type routeChipOpts struct {
	key     string
	host    string
	palette kit.Palette
	tone    ui.Color
	tx      locales.Messages
	touch   bool
	compact bool
}

func renderRouteChip(uc *ui.Context, o routeChipOpts) {
	if o.host == "" {
		return
	}
	key, host, p, tone, tx, touch, compact := o.key, o.host, o.palette, o.tone, o.tx, o.touch, o.compact
	h, font := float32(22), kit.FontCaption
	if touch {
		h, font = 28, kit.FontLabel
	}
	tip := tx.RpBrowserRouteTooltip(host)
	padX, gap := float32(7), float32(4)
	if compact {
		padX, gap = 5, 0
	}
	chip := ui.Row(uc.Key(key)).Height(h).Padding(0, padX).Gap(gap).Radius(h/2).AlignItems(ui.Center).
		Background(p.SurfaceSubtle).Border(0.5, p.Border).Tooltip(tip).Label(tip)
	if compact {
		chip.Shrink(0)
	} else {
		chip.Shrink(1).MinWidth(0).MaxWidth(160)
	}
	chip.Children(func() {
		kit.WSRemoteDesktopIcon.View(uc, 12, tone)
		if !compact {
			ui.Text(uc, host).FontSize(font).FontWeight(kit.WeightMedium).TextColor(tone).SingleLine().Ellipsis("…").MinWidth(0)
		}
	})
}

// renderPage renders the WebView or retry error surface for s, which can go
// back through its own history if canBack.
func (c *Controller) renderPage(uc *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages, s *PageSurface, canBack bool) {
	switch {
	case s.Remote != nil:
		_, _, bottom, _ := uc.SafeArea()
		if bottom >= kit.KeyboardIMEThreshold {
			bottom = 0
		}
		c.renderRemoteBody(uc, s, remoteBodyOpts{
			key: "browser-page-remote", palette: p, tx: tx,
			secondary: p.Muted, tertiary: p.Muted, background: p.Canvas, safeBottom: bottom,
		})
	case s.errorText(tx) != "":
		ui.Column(uc.Key("browser-page-error")).Grow(1).FillWidth().Center().Padding(7, 12).Gap(6).Children(func() {
			ui.Text(uc, s.errorText(tx)).FontSize(kit.FontLabel).TextColor(p.Danger).TextAlign(ui.Center).Selectable()
			c.renderRetry(uc, "browser-page-retry", p, tx, s)
		})
	case s.BrowserView != nil && !s.BrowserView.IsDestroyed():
		bg := ui.Hex("#ffffff")
		if t.Dark {
			bg = ui.Hex("#141414")
		}
		kit.RenderResizeSmoothWebView(uc, "browser-page-view", s.BrowserView, kit.ResizeSmoothWebViewOpts{
			Background: bg,
			// Where the page has a history of its own, the web engine's
			// swipe goes back through that (PageOptions.SwipeNavigation).
			BackSwipe: !canBack,
		})
	}
}
