package browser

import (
	"slices"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/locales"
)

const (
	maxMobileBrowserBackStack = 8
	mobileBrowserBarHeight    = float32(44)
)

func (c *Controller) pushMobileBrowserSurface(page *PageSurface) {
	if c == nil || page == nil {
		return
	}
	if c.MobilePreview != nil {
		if len(c.MobilePreviewBack) >= maxMobileBrowserBackStack {
			dropped := c.MobilePreviewBack[0]
			c.MobilePreviewBack = slices.Delete(c.MobilePreviewBack, 0, 1)
			c.Destroy(dropped)
		}
		c.MobilePreviewBack = append(c.MobilePreviewBack, c.MobilePreview)
	}
	c.MobilePreview, c.previewSwipe, c.previewAside = page, ui.Point{}, 0
}

// swipePages has the web engine's own swipe go through the history of a page
// the phone shows full screen.
func (c *Controller) swipePages(s *PageSurface, opts mygo.PageOptions) mygo.PageOptions {
	opts.SwipeNavigation = s == c.MobilePreview
	return opts
}

// MobilePreviewHides reports whether the full screen page covers all of the
// app, which then need not draw. While a finger takes the page aside it does
// not.
func (c *Controller) MobilePreviewHides() bool {
	return c.previewAside <= 0.5 || len(c.MobilePreviewBack) > 0
}

// CloseMobilePreview closes the fullscreen page and restores the one beneath it.
func (c *Controller) CloseMobilePreview() {
	if tab := c.MobilePreview; tab != nil {
		c.MobilePreview, c.previewSwipe, c.previewAside = nil, ui.Point{}, 0
		if n := len(c.MobilePreviewBack); n > 0 {
			c.MobilePreview = c.MobilePreviewBack[n-1]
			c.MobilePreviewBack = c.MobilePreviewBack[:n-1]
		}
		c.Destroy(tab)
		c.host.InvalidateAllWindows()
	}
}

type mobileActionOpts struct {
	key, label string
	icon       kit.IconRef
	tone       ui.Color
	click      func()
}

func renderMobileActionButton(uc *ui.Context, p kit.Palette, opts mobileActionOpts) {
	b := ui.ButtonBase(uc.Key(opts.key)).Size(38, 38).Shrink(0).Center().Label(opts.label)
	if kit.TouchHover(uc, b) {
		b.Background(p.Hover)
	}
	b.Children(func() { opts.icon.ActionView(uc, opts.tone) })
	b.OnClick(opts.click)
}

// RenderMobilePreview draws the edge-to-edge phone browser overlay. A swipe to
// the right closes a page that has no history to go back through.
func (c *Controller) RenderMobilePreview(uc *ui.Context, t *ui.Theme, p kit.Palette, vp kit.ViewportProfile) {
	tab := c.MobilePreview
	if tab == nil {
		return
	}
	tx := c.host.MessagesForContext(uc)
	ui.Overlay(uc, func() {
		ui.Box(uc.Key("mobile-browser-preview")).Absolute().Fill().Children(func() {
			page := func(tab *PageSurface) ui.Element {
				return ui.Box(uc.Key(tab)).Absolute().Fill().Background(p.Canvas).Children(func() {
					c.renderMobileBrowser(uc, t, p, tx, vp, tab)
				})
			}
			front, x, back := page(tab).ZIndex(1), float32(0), false
			swipe := kit.BackSwipe{Offset: &c.previewSwipe}
			if tab.Remote != nil { // the page is a picture that takes the finger
				swipe.Edge, swipe.Top = kit.BackSwipeEdge, vp.SafeTop
			}
			if canBack, _ := tab.navState(); !canBack {
				x, back = swipe.Follow(uc, front)
			}
			var under func()
			if n := len(c.MobilePreviewBack); n > 0 {
				under = func() { page(c.MobilePreviewBack[n-1]) }
			}
			swipe.Beneath(uc, "mobile-browser", x, under)
			if x > 0.5 && c.previewAside <= 0.5 {
				uc.Invalidate() // for the app to show beneath
			}
			c.previewAside = x
			if back {
				kit.PlayTouchHapticLight(uc)
				c.CloseMobilePreview()
			}
		})
	})
}

func (c *Controller) renderMobileBrowser(
	uc *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages, vp kit.ViewportProfile, tab *PageSurface,
) {
	canBack, canForward := tab.navState()
	title := strings.TrimSpace(tab.Title)
	if title == "" {
		title = strings.TrimSpace(tab.BrowserURL)
	}
	ui.Column(uc.Key("mobile-internal-browser-shell")).Absolute().
		Left(vp.SafeLeft).Top(vp.SafeTop).Right(vp.SafeRight).Bottom(vp.SafeBottom).Children(func() {
		ui.Column(uc.Key("mobile-internal-browser-body")).Grow(1).FillWidth().MinHeight(0).Children(func() {
			c.renderPage(uc, t, p, tx, tab, canBack)
		})
		ui.Box(uc).FillWidth().Height(0.5).Shrink(0).Background(p.Border)
		// The buttons stand at the bottom, where the thumb is.
		ui.Row(uc.Key("mobile-internal-browser-bar")).FillWidth().Height(mobileBrowserBarHeight).Shrink(0).
			Padding(0, 6).Gap(4).AlignItems(ui.Center).Background(p.Canvas).Children(func() {
			renderMobileActionButton(uc, p, mobileActionOpts{
				key: "mobile-browser-back", label: tx.NavBack(), icon: kit.BackIcon, tone: p.Text,
				click: func() {
					if canBack {
						tab.goBack()
						return
					}
					c.CloseMobilePreview()
				},
			})
			if canForward {
				renderMobileActionButton(uc, p, mobileActionOpts{
					key: "mobile-browser-forward", label: tx.NavForward(), icon: kit.ForwardIcon, tone: p.Text,
					click: tab.goForward,
				})
			}
			if canBack {
				renderMobileActionButton(uc, p, mobileActionOpts{
					key: "mobile-browser-close", label: tx.RpTabClose(), icon: kit.CloseIcon, tone: p.Muted,
					click: c.CloseMobilePreview,
				})
			}
			if tab.Remote != nil {
				ui.Column(uc.Key("mobile-browser-title")).Grow(1).MinWidth(0).Padding(0, 4).Children(func() {
					ui.Text(uc, title).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine().Ellipsis("…")
					ui.Text(uc, tab.RemoteHost).FontSize(kit.FontCaption).TextColor(p.Muted).SingleLine().Ellipsis("…")
				})
			} else {
				ui.Text(uc, title).Padding(0, 4).Grow(1).MinWidth(0).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).
					TextColor(p.Text).SingleLine().Ellipsis("…")
			}
			if rp := tab.Remote; rp != nil && rp.Phase() == RemoteStreaming && rp.svc != nil {
				icon, label := kit.RDKeyboardIcon, tx.RemoteDesktopKeyboard()
				if rp.keyboardVisible {
					icon, label = kit.RDKeyboardHideIcon, tx.RemoteDesktopHideKeyboard()
				}
				renderMobileActionButton(uc, p, mobileActionOpts{key: "mobile-browser-keyboard", label: label, icon: icon, tone: p.Muted, click: func() {
					if rp.svc != nil && rp.svc.SetKeyboardVisible(!rp.keyboardVisible) == nil {
						rp.keyboardVisible = !rp.keyboardVisible
						c.host.InvalidateAllWindows()
					}
				}})
			}
			renderMobileActionButton(uc, p, mobileActionOpts{
				key: "mobile-browser-reload", label: tx.RpBrowserReload(), icon: kit.RefreshIcon, tone: p.Muted,
				click: func() { c.Reload(tab) },
			})
			if c.CanOpenExternal(tab) {
				services := uc.Services()
				renderMobileActionButton(uc, p, mobileActionOpts{
					key: "mobile-browser-external", label: tx.RpBrowserOpenExternal(), icon: kit.ExternalOpenIcon, tone: p.Muted,
					click: func() { c.openExternal(tab, services) },
				})
			}
		})
	})
}
