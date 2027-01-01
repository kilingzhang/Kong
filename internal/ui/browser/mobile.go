package browser

import (
	"slices"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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
	c.MobilePreview, c.previewAside = page, false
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
	return !c.previewAside || len(c.MobilePreviewBack) > 0
}

// CloseMobilePreview closes the fullscreen page and restores the one beneath it.
func (c *Controller) CloseMobilePreview() {
	if tab := c.MobilePreview; tab != nil {
		c.MobilePreview, c.previewAside = nil, false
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
	tone       style.Color
	click      func()
}

func renderMobileActionButton(p kit.Palette, opts mobileActionOpts) {
	b := ui.ButtonBase().Key(opts.key).Style(style.Width(38), style.Height(38), style.NoShrink(true), style.Align(style.Center), style.Justify(style.Center)).Label(opts.label)
	b.Style(kit.Hovered(style.Background(p.Hover)))
	b.Children(func() { opts.icon.ActionView(opts.tone) })
	b.OnClick(opts.click)
}

// RenderMobilePreview draws the edge-to-edge phone browser overlay. A swipe to
// the right closes a page that has no history to go back through.
func (c *Controller) RenderMobilePreview(t *ui.Theme, p kit.Palette, vp func() kit.ViewportProfile) {
	all := style.Of(style.Position(style.Absolute), style.Width(style.Fill), style.Height(style.Fill))
	live.From(func() *PageSurface { return c.MobilePreview }, func(tab *PageSurface) {
		if tab == nil {
			return
		}
		tx := c.host.MessagesForContext()
		page := func(tab *PageSurface) ui.Element {
			return ui.Box().Key(tab).Style(all, style.Background(p.Canvas)).Children(func() {
				c.renderMobileBrowser(t, p, tx, vp, tab)
			})
		}
		ui.Overlay(func() {
			ui.Box().Key("mobile-browser-preview").Style(all).Children(func() {
				front := page(tab).Style(style.ZIndex(1))
				swiped := kit.BackSwipe{
					Only: func(x, y float32) bool {
						if back, _ := tab.navState(); back {
							return false // the swipe goes through the page's own history
						}
						// a page that is a picture takes the finger itself
						return tab.Remote == nil || y >= vp().SafeTop && x <= vp().SafeLeft+kit.BackSwipeEdge
					},
					Back: func() {
						kit.PlayTouchHapticLight()
						c.CloseMobilePreview()
					},
				}.Follow(front)
				var under func()
				if n := len(c.MobilePreviewBack); n > 0 {
					under = func() { page(c.MobilePreviewBack[n-1]) }
				}
				swiped.Beneath(under)
				ui.Watch(func() bool { return swiped.X() > 0.5 }, func(aside, _ bool) {
					c.previewAside = aside
					live.Changed() // for the app to show beneath
				})
			})
		})
	})
}

func (c *Controller) renderMobileBrowser(
	t *ui.Theme, p kit.Palette, tx locales.Messages, vp func() kit.ViewportProfile, tab *PageSurface,
) {
	uc := ui.Current()
	canBack, canForward := live.Two(func() (bool, bool) { return tab.navState() })
	title := live.Of(func() string {
		title := strings.TrimSpace(tab.Title)
		if title == "" {
			title = strings.TrimSpace(tab.BrowserURL)
		}
		return title
	})
	ui.Column().Key("mobile-internal-browser-shell").Style(style.Position(style.Absolute), live.Style(func() style.Attr { return style.Left(vp().SafeLeft) }), live.Style(func() style.Attr { return style.Top(vp().SafeTop) }), live.Style(func() style.Attr { return style.Right(vp().SafeRight) }), live.Style(func() style.Attr { return style.Bottom(vp().SafeBottom) })).Children(func() {
		ui.Column().Key("mobile-internal-browser-body").Style(style.Grow(1), style.Width(style.Fill), style.MinHeight(0)).Children(func() {
			c.renderPage(t, p, tx, tab, canBack)
		})
		ui.Box().Style(style.Width(style.Fill), style.Height(0.5), style.NoShrink(true), style.Background(p.Border))
		// The buttons stand at the bottom, where the thumb is.
		ui.Row().Key("mobile-internal-browser-bar").Style(style.Width(style.Fill), style.Height(mobileBrowserBarHeight), style.NoShrink(true), style.Padding(0, 6), style.Gap(4), style.Align(style.Center), style.Background(p.Canvas)).Children(func() {
			renderMobileActionButton(p, mobileActionOpts{
				key: "mobile-browser-back", label: tx.NavBack(), icon: kit.BackIcon, tone: p.Text,
				click: func() {
					if canBack() {
						tab.goBack()
						return
					}
					c.CloseMobilePreview()
				},
			})
			live.Show(canForward, func() {
				renderMobileActionButton(p, mobileActionOpts{
					key: "mobile-browser-forward", label: tx.NavForward(), icon: kit.ForwardIcon, tone: p.Text,
					click: tab.goForward,
				})
			})
			live.Show(canBack, func() {
				renderMobileActionButton(p, mobileActionOpts{
					key: "mobile-browser-close", label: tx.RpTabClose(), icon: kit.CloseIcon, tone: p.Muted,
					click: c.CloseMobilePreview,
				})
			})
			live.Show(func() bool { return tab.Remote != nil }, func() {
				ui.Column().Key("mobile-browser-title").Style(style.Grow(1), style.MinWidth(0), style.Padding(0, 4)).Children(func() {
					ui.Text(title).Style(style.FontSize(kit.FontBody), style.FontWeight(kit.WeightStrong), style.TextColor(p.Text), style.SingleLine(true), style.Ellipsis("…"))
					ui.Text(live.Of(func() string { return tab.RemoteHost })).Style(style.FontSize(kit.FontCaption), style.TextColor(p.Muted), style.SingleLine(true), style.Ellipsis("…"))
				})
			}, func() {
				ui.Text(title).Style(style.Padding(0, 4), style.Grow(1), style.MinWidth(0), style.FontSize(kit.FontBody), style.FontWeight(kit.WeightStrong), style.TextColor(p.Text), style.SingleLine(true), style.Ellipsis("…"))
			})
			live.Show(func() bool { rp := tab.Remote; return rp != nil && rp.Phase() == RemoteStreaming && rp.svc != nil }, func() {
				live.From(func() bool { return tab.Remote != nil && tab.Remote.keyboardVisible }, func(up bool) {
					icon, label := kit.RDKeyboardIcon, tx.RemoteDesktopKeyboard()
					if up {
						icon, label = kit.RDKeyboardHideIcon, tx.RemoteDesktopHideKeyboard()
					}
					renderMobileActionButton(p, mobileActionOpts{key: "mobile-browser-keyboard", label: label, icon: icon, tone: p.Muted, click: func() {
						if rp := tab.Remote; rp != nil && rp.svc != nil && rp.svc.SetKeyboardVisible(!up) == nil {
							rp.keyboardVisible = !up
							c.host.InvalidateAllWindows()
						}
					}})
				})
			})
			renderMobileActionButton(p, mobileActionOpts{
				key: "mobile-browser-reload", label: tx.RpBrowserReload(), icon: kit.RefreshIcon, tone: p.Muted,
				click: func() { c.Reload(tab) },
			})
			live.Show(func() bool { return c.CanOpenExternal(tab) }, func() {
				renderMobileActionButton(p, mobileActionOpts{
					key: "mobile-browser-external", label: tx.RpBrowserOpenExternal(), icon: kit.ExternalOpenIcon, tone: p.Muted,
					click: func() { c.openExternal(tab, uc) },
				})
			})
		})
	})
}
