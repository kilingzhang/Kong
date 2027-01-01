package browser

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// PanelOpts parameterizes rendering a browser tab in the right panel.
type PanelOpts struct {
	Theme          *ui.Theme
	Palette        kit.Palette
	SecondaryTone  style.Color
	TertiaryTone   style.Color
	PopoverBorder  style.Color
	HeaderHairline style.Color
	SegmentTrackBg style.Color
	Tx             locales.Messages
	SurfaceID      string
	ServerID       string
	AnchorBlockID  string
	HostLabel      func() string
	MonoFont       func() string
	DevServerPorts func() []int
	PaneWidth      func() float32
	OnSyncSurface  func(page *PageSurface)
}

func (c *Controller) openExternal(page *PageSurface, services *ui.Context) {
	if !c.host.RuntimeReady() || page == nil || !c.CanOpenExternal(page) {
		return
	}
	services.OpenURL(page.BrowserURL)
}

// RenderPanel renders the URL bar and WebView or local dev-server empty state for page.
func (c *Controller) RenderPanel(page *PageSurface, opts PanelOpts) {
	live.Else(&opts.HostLabel, "")
	live.Else(&opts.MonoFont, "")
	live.Else(&opts.DevServerPorts, nil)
	live.Else(&opts.PaneWidth, 0)
	live.View(func() {
		if page == nil {
			return
		}
		live.Sync(func() {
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
		})
		p, tx := opts.Palette, opts.Tx
		syncTitle := func() {
			if opts.OnSyncSurface != nil {
				opts.OnSyncSurface(page)
			}
		}
		submitAddress := func() {
			if strings.TrimSpace(page.BrowserDraft) == "" {
				page.BrowserDraft = page.BrowserURL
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
		}
		canBack, canForward := live.Two(func() (bool, bool) { return page.navState() })
		touch := live.Of(func() bool { return kit.UsesTouchControls() })
		phoneBar := live.Of(func() bool { return touch() && kit.IsPhoneWorkspace() })
		disableMotion := kit.MotionContextDisabled()
		compactBar := live.Read(func() bool { w := opts.PaneWidth(); return w > 0 && w < 320 })
		barPad := float32(10)
		if compactBar {
			barPad = 6
		}
		barH, btnSz, inputH, urlFont := float32(36), float32(26), float32(26), float32(12)
		if live.Read(touch) {
			barH, btnSz, inputH, urlFont = 44, 36, 34, 13.5
		}
		line := func() {
			if opts.HeaderHairline.A > 0 {
				ui.Box().Style(style.Width(style.Fill), style.Height(0.5), style.NoShrink(true), style.Background(opts.HeaderHairline))
			}
		}
		toolbar := func() {
			c.renderPanelToolbar(page, opts, panelToolbar{
				canBack: canBack, canForward: canForward,
				touch: touch, phoneBar: phoneBar, disableMotion: disableMotion, compactBar: compactBar,
				barPad: barPad, barH: barH, btnSz: btnSz, inputH: inputH, urlFont: urlFont,
				submitAddress: submitAddress,
			})
		}
		// On the phone the address stands at the bottom, over the tabs.
		if live.Read(phoneBar) {
			barH, inputH = barH+4, inputH+2
			defer func() {
				line()
				toolbar()
			}()
		} else {
			toolbar()
			line()
		}

		live.Show(func() bool { return page.Remote != nil && page.BrowserURL != "" }, func() {
			c.renderRemoteBody(page, remoteBodyOpts{
				key: "rp-browser-remote-" + opts.SurfaceID, palette: p, tx: tx,
				secondary: opts.SecondaryTone, tertiary: opts.TertiaryTone,
				padding: 8, radius: 8, background: p.Canvas,
			})
		}, func() {
			ui.Box().Key("rp-browser-body-"+opts.SurfaceID).Style(style.Grow(1), style.Width(style.Fill), style.MinHeight(0)).Children(func() {
				live.Show(func() bool {
					return page.BrowserView != nil && !page.BrowserView.IsDestroyed() && page.BrowserURL != ""
				}, func() {
					c.renderPanelPage(page, opts)
				}, func() {
					c.renderEmpty(page, opts, syncTitle)
				})
				live.Show(func() bool { return page.FindOpen }, func() {
					c.renderFindBar("rp-browser-find-"+opts.SurfaceID, page, p, tx, touch, func() float32 {
						if w := opts.PaneWidth(); w > 0 {
							return min(360, max(250, w-12))
						}
						return 0
					})
				})
				live.Show(func() bool { return page.Loading }, func() {
					c.renderLoadingLine("rp-browser-loading-"+opts.SurfaceID, p, disableMotion)
				})
			})
		})
	})
}

// renderPanelPage draws the page of a tab, and over it what is wrong with it.
func (c *Controller) renderPanelPage(page *PageSurface, opts PanelOpts) {
	ui.Column().Key("rp-browser-wv-"+opts.SurfaceID).Style(style.Width(style.Fill), style.Height(style.Fill), style.Padding(8)).Children(func() {
		kit.RenderResizeSmoothWebView("rp-browser-wv-inner-"+opts.SurfaceID, page.BrowserView, kit.ResizeSmoothWebViewOpts{
			Radius:     8,
			Background: opts.Palette.Canvas,
			BackSwipe:  true,
		})
		c.renderPageProblem("rp-browser-problem-"+opts.SurfaceID, opts.Tx, page, live.Just[float32](8))
	})
}

// panelToolbar carries the values RenderPanel computes once for the address bar.
type panelToolbar struct {
	canBack, canForward func() bool
	touch, phoneBar     func() bool
	disableMotion       bool
	compactBar          bool
	barPad, barH        float32
	btnSz, inputH       float32
	urlFont             float32
	submitAddress       func()
}

// renderPanelToolbar draws the back, forward, route, address, and page
// controls at the top of a browser panel.
func (c *Controller) renderPanelToolbar(page *PageSurface, opts PanelOpts, bar panelToolbar) {
	live.View(func() {
		uc := ui.Current()
		p, tx := opts.Palette, opts.Tx
		renderNavBtn := func(key, label string, icon kit.IconRef, enabled func() bool, action func()) {
			b := ui.ButtonBase().Key(key).Style(style.Width(bar.btnSz), style.Height(bar.btnSz), style.Radius(8), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true),
				style.Pressed(style.Background(p.Pressed)), kit.Hovered(style.Background(p.Hover)), style.Disabled(style.Background(style.Transparent))).
				Label(label).Tooltip(label).Disabled(live.Of(func() bool { return !enabled() })).OnClick(action)
			if live.Read(bar.touch) {
				kit.ApplyTouchPressScale(b, 0.92, bar.disableMotion)
			}
			b.Children(func() {
				icon.ActionView(live.Of(func() style.Color {
					if !enabled() {
						return opts.TertiaryTone.Alpha(0.45)
					}
					return opts.SecondaryTone
				}))
			})
		}
		ui.Row().Key("rp-browser-bar-"+opts.SurfaceID).Style(style.Width(style.Fill), style.Height(bar.barH), style.NoShrink(true), style.Padding(0, bar.barPad), style.Gap(6), style.Align(style.Center)).Children(func() {
			renderNavBtn("rp-browser-back-"+opts.SurfaceID, tx.NavBack(), kit.NavBackIcon, bar.canBack, page.goBack)
			live.Show(func() bool { return !bar.compactBar && (!bar.phoneBar() || bar.canForward()) }, func() {
				renderNavBtn("rp-browser-fwd-"+opts.SurfaceID, tx.NavForward(), kit.NavForwardIcon, bar.canForward, page.goForward)
			})

			live.View(func() {
				if live.Read(func() bool { return page.Remote != nil }) {
					live.View(func() {
						renderRemoteHostChip("rp-browser-host-"+opts.SurfaceID, page, p, opts.SecondaryTone, tx, live.Read(bar.touch))
					})
				} else if host := live.Read(func() string { return page.computerLabel() }); host != "" {
					renderRouteChip(routeChipOpts{
						key: "rp-browser-route-" + opts.SurfaceID, host: host, palette: p,
						tone: opts.SecondaryTone, tx: tx, touch: bar.touch, compact: bar.compactBar,
					})
				}
			})

			inp := kit.AsTyped(ui.TextInputBase(live.Field(func() *string { return &page.BrowserDraft })))
			inp.
				Placeholder(tx.RpBrowserURLPlaceholder()).Key("rp-browser-url-"+opts.SurfaceID).
				Style(style.PlaceholderColor(opts.TertiaryTone), style.Grow(1), style.MinWidth(0), style.Height(bar.inputH), style.Padding(0, 10), style.Radius(8), style.FontSize(bar.urlFont), style.TextColor(p.Text), style.Background(p.SurfaceSubtle), style.BorderWidth(0.5), style.BorderColor(opts.PopoverBorder)).
				Label(tx.RpBrowserAddressTooltip())
			ui.Watch(inp.Focused, func(on, _ bool) { page.address.focused = on })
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
				return true
			})
			kit.FocusWanted(inp, &page.address.focusRequested, func() string { return page.BrowserDraft })

			normDraft := live.Of(func() string { return NormalizeURL(page.BrowserDraft) })
			showGo := live.Of(func() bool { return page.BrowserURL == "" || (normDraft() != "" && normDraft() != page.BrowserURL) })
			live.Show(showGo, func() {
				goEnabled := live.Of(func() bool { return strings.TrimSpace(page.BrowserDraft) != "" })
				goBtn := ui.ButtonBase().Key("rp-browser-go-"+opts.SurfaceID).Style(style.Height(bar.inputH), style.Padding(0, 12), style.Radius(8), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true)).
					Label(tx.RpBrowserGo()).Disabled(live.Of(func() bool { return !goEnabled() }))
				goBtn.Style(style.Background(p.AccentContainer), style.Pressed(style.Background(p.AccentContainer.Mix(p.Text, 0.08))), style.Disabled(style.Background(p.SurfaceSubtle)))
				if live.Read(bar.touch) {
					kit.ApplyTouchPressScale(goBtn, 0.95, bar.disableMotion)
				}
				goBtn.Children(func() {
					ui.Text(tx.RpBrowserGo()).Style(style.FontSize(kit.FontLabel), style.FontWeight(kit.WeightStrong), style.TextColor(p.AccentOnContainer), style.SingleLine(true))
				})
				goBtn.OnClick(bar.submitAddress)
			})

			live.Show(func() bool { return page.BrowserURL != "" }, func() {
				live.Show(func() bool { return !showGo() }, func() {
					live.Show(func() bool { return page.Loading }, func() {
						stopBtn := ui.ButtonBase().Key("rp-browser-stop-"+opts.SurfaceID).Style(style.Width(bar.btnSz), style.Height(bar.btnSz), style.Radius(8), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true)).
							Label(tx.RpBrowserStop()).Tooltip(tx.RpBrowserStop())
						stopBtn.Style(kit.Hovered(style.Background(p.Hover)))
						stopBtn.Style(style.Pressed(style.Background(p.Pressed)))
						if live.Read(bar.touch) {
							kit.ApplyTouchPressScale(stopBtn, 0.92, bar.disableMotion)
						}
						stopBtn.Children(func() { kit.TdStopIcon.ActionView(opts.SecondaryTone) })
						stopBtn.OnClick(func() { c.StopLoading(page) })
					}, func() {
						reloadBtn := ui.ButtonBase().Key("rp-browser-reload-"+opts.SurfaceID).Style(style.Width(bar.btnSz), style.Height(bar.btnSz), style.Radius(8), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true)).
							Label(tx.RpBrowserReload()).Tooltip(tx.RpBrowserReload())
						reloadBtn.Style(kit.Hovered(style.Background(p.Hover)))
						reloadBtn.Style(style.Pressed(style.Background(p.Pressed)))
						if live.Read(bar.touch) {
							kit.ApplyTouchPressScale(reloadBtn, 0.92, bar.disableMotion)
						}
						reloadBtn.Children(func() { kit.RefreshIcon.ActionView(opts.SecondaryTone) })
						reloadBtn.OnClick(func() {
							c.Reload(page)
						})
					})
				})

				canExternal := live.Of(func() bool { return c.CanOpenExternal(page) })
				extTip := live.Of(func() string {
					if !canExternal() {
						return tx.RpBrowserOpenExternalRemote(page.computerLabel())
					}
					return tx.RpBrowserOpenExternal()
				})
				extTone := live.Of(func() style.Color {
					if !canExternal() {
						return opts.TertiaryTone.Alpha(0.45)
					}
					return opts.SecondaryTone
				})
				extBtn := ui.ButtonBase().Key("rp-browser-ext-"+opts.SurfaceID).Style(style.Width(bar.btnSz), style.Height(bar.btnSz), style.Radius(8), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true)).
					Label(tx.RpBrowserOpenExternal()).Tooltip(extTip).Disabled(live.Of(func() bool { return !canExternal() }))
				extBtn.Style(kit.Hovered(style.Background(p.Hover)))
				extBtn.Style(style.Pressed(style.Background(p.Pressed)))
				if live.Read(bar.touch) {
					kit.ApplyTouchPressScale(extBtn, 0.92, bar.disableMotion)
				}
				extBtn.Children(func() {
					kit.ExternalOpenIcon.ActionView(extTone)
				})
				extBtn.OnClick(func() { c.openExternal(page, uc) })
			})
		})
	})
}

func (c *Controller) renderEmpty(page *PageSurface, opts PanelOpts, syncTitle func()) {
	p, tx := opts.Palette, opts.Tx
	ui.Column().Key("rp-browser-empty-"+opts.SurfaceID).Style(style.Grow(1), style.Width(style.Fill), style.MinHeight(0), style.Align(style.Center), style.Justify(style.Center), style.Padding(24), style.Gap(10)).Children(func() {
		live.Show(func() bool { return page.routePending && page.route != nil }, func() {
			kit.RenderPixelOrbitSpinner(18, kit.IsDark(), p, kit.MotionContextDisabled())
			ui.Text(live.Of(func() string { return tx.RpBrowserRouteConnecting(page.route.Label()) })).Style(style.FontSize(kit.FontBody), style.TextColor(opts.SecondaryTone), style.TextAlign(style.Center))
		}, func() {
			if live.Read(func() bool { return page.BrowserURL != "" }) {
				live.Show(func() bool { return page.computer.label != "" }, func() {
					kit.WSRemoteDesktopIcon.View(26, opts.TertiaryTone)
				}, func() {
					kit.RpBrowserIcon.StandardView(opts.TertiaryTone)
				})
				ui.Text(live.Of(func() string { return page.BrowserURL })).Style(live.Style(func() style.Attr { return style.Font(opts.MonoFont()) }), style.FontSize(kit.FontBody), style.FontWeight(kit.WeightStrong), style.TextColor(p.Text), style.SingleLine(true))
			} else {
				kit.RenderEmptyMark(p)
				live.View(func() {
					if host := live.Read(func() string { return page.computer.label }); host != "" {
						ui.Text(tx.RpBrowserRemoteTitle(host)).Style(style.FontSize(kit.FontBody), style.FontWeight(kit.WeightStrong), style.TextColor(p.Text), style.TextAlign(style.Center))
						ui.Text(tx.RpBrowserRemoteHint(host)).Style(style.FontSize(kit.FontLabel), style.TextColor(opts.SecondaryTone), style.TextAlign(style.Center), style.MaxWidth(340))
					} else {
						ui.Text(tx.RpBrowserEmptyTitle()).Style(style.FontSize(kit.FontBody), style.TextColor(opts.SecondaryTone), style.TextAlign(style.Center))
					}
				})
				live.Show(func() bool { return !kit.UsesTouchControls() }, func() {
					ui.Text(tx.RpBrowserShortcutHint()).Style(style.FontSize(kit.FontCaption), style.TextColor(opts.TertiaryTone), style.TextAlign(style.Center))
				})
			}
			if msg := live.Read(func() string { return page.errorText(tx) }); msg != "" {
				tip := live.Of(func() string {
					tip := msg
					if detail := page.errorDetail(); detail != "" {
						tip = msg + "\n" + detail
					}
					return tip
				})
				ui.Text(msg).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Danger), style.TextAlign(style.Center), style.MaxWidth(360)).Selectable().Tooltip(tip)
				live.Show(func() bool { return page.BrowserURL != "" }, func() {
					c.renderRetry("rp-browser-retry-"+opts.SurfaceID, p, tx, page)
				})
			}
			if live.Read(func() bool { return len(opts.DevServerPorts()) > 0 }) {
				touch := kit.UsesTouchControls()
				pillH, pillPadX, pillRad, pillFont := float32(24), float32(9), float32(12), kit.FontCaption
				if touch {
					pillH, pillPadX, pillRad, pillFont = 34, 13, 17, kit.FontLabel
				}
				remoteHost := live.Of(func() string {
					remoteHost := ""
					if c.host != nil && page.BrowserNodeID != "" && page.BrowserNodeID != kit.LocalServerID {
						if tn := c.host.TargetNodeID(page.BrowserNodeID); tn != "" && tn != kit.LocalServerID {
							remoteHost = strings.TrimSpace(opts.HostLabel())
							if remoteHost == "" {
								remoteHost = kit.FirstDisplayHostLabel(page.BrowserNodeID, opts.Tx.DevicesUnnamed())
							}
						}
					}
					return remoteHost
				})
				ui.Row().Style(style.Gap(6), style.Wrap(true), style.Justify(style.Center)).Children(func() {
					ui.For(live.Of(opts.DevServerPorts), func(port int) string { return fmt.Sprintf("rp-srv-pill-%s-%d", opts.SurfaceID, port) }, func(port int) {
						u := fmt.Sprintf("http://localhost:%d", port)
						pillLbl := live.Of(func() string {
							if remoteHost() != "" {
								return remoteHost() + " · " + u
							}
							return u
						})
						pill := ui.ButtonBase().Key(fmt.Sprintf("rp-srv-pill-%s-%d", opts.SurfaceID, port)).
							Style(style.Height(pillH), style.Padding(0, pillPadX), style.Radius(pillRad), style.Align(style.Center), style.Justify(style.Center), style.Background(opts.SegmentTrackBg)).Label(pillLbl)
						pill.Children(func() {
							ui.Text(pillLbl).Style(live.Style(func() style.Attr { return style.Font(opts.MonoFont()) }), style.FontSize(pillFont), style.TextColor(p.Accent), style.SingleLine(true))
						})
						pill.OnClick(func() {
							c.Navigate(page, u)
							syncTitle()
						})
					})
				})
			}
		})
	})
}

// renderRetry offers to load s again.
func (c *Controller) renderRetry(key string, p kit.Palette, tx locales.Messages, s *PageSurface) {
	retry := tx.UpdatesActionRetry()
	ht := live.Of(func() float32 {
		if !c.host.IsDesktopPlatform() || kit.UsesTouchControls() {
			return 44
		}
		return 25
	})
	b := ui.ButtonBase().Key(key).Style(style.MinHeight(ht), style.Padding(0, 12), style.Radius(8), style.Align(style.Center), style.Justify(style.Center), style.Background(p.Canvas), style.BorderWidth(0.5), style.BorderColor(p.Border)).Label(retry).
		OnClick(func() { c.Reload(s) })
	b.Style(kit.Hovered(style.Background(p.Hover)))
	b.Style(style.Pressed(style.Background(p.Pressed)))
	b.Children(func() { ui.Text(retry).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Text)) })
}

// renderRouteChip names, in the address bar, the computer a page's traffic
// leaves from. A narrow bar shows only its icon.
type routeChipOpts struct {
	key     string
	host    string
	palette kit.Palette
	tone    style.Color
	tx      locales.Messages
	touch   func() bool
	compact bool
}

func renderRouteChip(o routeChipOpts) {
	if o.host == "" {
		return
	}
	key := o.key
	host := o.host
	p := o.palette
	tone := o.tone
	tx := o.tx
	touch := live.Of(o.touch)
	compact := o.compact
	h, font := live.Two(func() (float32, float32) {
		h, font := float32(22), kit.FontCaption
		if touch() {
			h, font = 28, kit.FontLabel
		}
		return h, font
	})
	tip := tx.RpBrowserRouteTooltip(host)
	padX, gap := float32(7), float32(4)
	if compact {
		padX, gap = 5, 0
	}
	chip := ui.Row().Key(key).Style(style.Height(h), style.Padding(0, padX), style.Gap(gap), live.Style(func() style.Attr { return style.Radius(h() / 2) }), style.Align(style.Center), style.Background(p.SurfaceSubtle), style.BorderWidth(0.5), style.BorderColor(p.Border)).Tooltip(tip).Label(tip)
	if compact {
		chip.Style(style.NoShrink(true))
	} else {
		chip.Style(style.Shrink(1), style.MinWidth(0), style.MaxWidth(160))
	}
	chip.Children(func() {
		kit.WSRemoteDesktopIcon.View(12, tone)
		if !compact {
			ui.Text(host).Style(style.FontSize(font), style.FontWeight(kit.WeightMedium), style.TextColor(tone), style.SingleLine(true), style.Ellipsis("…"), style.MinWidth(0))
		}
	})
}

// renderPage renders the WebView or retry error surface for s, which can go
// back through its own history if canBack.
func (c *Controller) renderPage(t *ui.Theme, p kit.Palette, tx locales.Messages, s *PageSurface, canBack func() bool) {
	live.View(func() {
		uc := ui.Current()
		switch {
		case live.Read(func() bool { return s.Remote != nil }):
			bottom := func() float32 {
				if at := uc.SafeArea().Get().Bottom; at < kit.KeyboardIMEThreshold {
					return at
				}
				return 0
			}
			c.renderRemoteBody(s, remoteBodyOpts{
				key: "browser-page-remote", palette: p, tx: tx,
				secondary: p.Muted, tertiary: p.Muted, background: p.Canvas, safeBottom: bottom,
			})
		case live.Read(func() bool { return s.errorText(tx) != "" }):
			ui.Column().Key("browser-page-error").Style(style.Grow(1), style.Width(style.Fill), style.Align(style.Center), style.Justify(style.Center), style.Padding(7, 12), style.Gap(6)).Children(func() {
				ui.Text(live.Of(func() string { return s.errorText(tx) })).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Danger), style.TextAlign(style.Center)).Selectable()
				c.renderRetry("browser-page-retry", p, tx, s)
			})
		case live.Read(func() bool { return s.BrowserView != nil && !s.BrowserView.IsDestroyed() }):
			bg := style.Hex("#ffffff")
			if t.Dark {
				bg = style.Hex("#141414")
			}
			kit.RenderResizeSmoothWebView("browser-page-view", s.BrowserView, live.Read(func() kit.ResizeSmoothWebViewOpts {
				return kit.ResizeSmoothWebViewOpts{
					Background: bg,
					// Where the page has a history of its own, the web engine's
					// swipe goes back through that (PageOptions.SwipeNavigation).
					BackSwipe: !canBack(),
				}
			}))
		}
	})
}
