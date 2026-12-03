package extensions

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
)

const maxMobileBrowserBackStack = 8

func (c *Controller) pushMobileBrowserSurface(page *PageSurface) {
	if c == nil || page == nil {
		return
	}
	if c.MobilePreview != nil {
		if len(c.MobilePreviewBack) >= maxMobileBrowserBackStack {
			dropIdx := 0
			for i, prev := range c.MobilePreviewBack {
				if prev != nil && prev.ExtensionPreview == nil {
					dropIdx = i
					break
				}
			}
			dropped := c.MobilePreviewBack[dropIdx]
			c.MobilePreviewBack = slices.Delete(c.MobilePreviewBack, dropIdx, dropIdx+1)
			c.host.DestroyPageResources(dropped)
		}
		c.MobilePreviewBack = append(c.MobilePreviewBack, c.MobilePreview)
	}
	c.MobilePreview = page
}

// CloseMobilePreview closes and cleans up the active fullscreen mobile preview,
// restoring any underlying stacked preview surface when present.
func (c *Controller) CloseMobilePreview() {
	if tab := c.MobilePreview; tab != nil {
		c.MobilePreview = nil
		if n := len(c.MobilePreviewBack); n > 0 {
			c.MobilePreview = c.MobilePreviewBack[n-1]
			c.MobilePreviewBack = c.MobilePreviewBack[:n-1]
		}
		c.host.DestroyPageResources(tab)
		c.host.InvalidateAllWindows()
	}
}

func (c *Controller) closeAllMobilePreviews() {
	top := c.MobilePreview
	back := c.MobilePreviewBack
	c.MobilePreview = nil
	c.MobilePreviewBack = nil
	for i := len(back) - 1; i >= 0; i-- {
		if back[i] != nil {
			c.host.DestroyPageResources(back[i])
		}
	}
	if top != nil {
		c.host.DestroyPageResources(top)
	}
	if top != nil || len(back) > 0 {
		c.host.InvalidateAllWindows()
	}
}

func (c *Controller) removeMobilePreviewSurface(target *PageSurface) {
	if c == nil || target == nil {
		return
	}
	if c.MobilePreview == target {
		c.CloseMobilePreview()
		return
	}
	for i, prev := range c.MobilePreviewBack {
		if prev == target {
			c.MobilePreviewBack = slices.Delete(c.MobilePreviewBack, i, i+1)
			c.host.DestroyPageResources(prev)
			c.host.InvalidateAllWindows()
			return
		}
	}
}

type mobilePreviewActionOpts struct {
	key, label string
	w, h       float32
	icon       kit.IconRef
	tone       ui.Color
	disabled   bool
	click      func()
}

func renderMobilePreviewActionButton(uc *ui.Context, p kit.Palette, opts mobilePreviewActionOpts) {
	b := ui.ButtonBase(uc.Key(opts.key)).Size(opts.w, opts.h).Shrink(0).Center().Label(opts.label).Disabled(opts.disabled)
	if !opts.disabled && kit.TouchHover(uc, b) {
		b.Background(p.Hover)
	}
	b.Children(func() { opts.icon.ActionView(uc, opts.tone) })
	b.OnClick(opts.click)
}

// RenderMobilePreview draws the edge-to-edge mobile extension or internal browser preview overlay.
func (c *Controller) RenderMobilePreview(uc *ui.Context, t *ui.Theme, p kit.Palette, vp kit.ViewportProfile) {
	tab := c.MobilePreview
	if tab == nil {
		return
	}
	tx := c.host.MessagesForContext(uc)
	ui.Overlay(uc, func() {
		ui.Box(uc.Key("mobile-extension-preview")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
			Background(p.Canvas).Children(func() {
			if tab.ExtensionPreview == nil {
				c.renderMobileInternalBrowser(uc, t, p, tx, vp, tab)
				return
			}
			// Render extension previews edge-to-edge under status bar / Dynamic Island
			// with a floating top-left capsule instead of a full-width header bar.
			ui.Column(uc.Key("mobile-extension-preview-body")).Absolute().
				Left(vp.SafeLeft).Top(vp.SafeTop).Right(vp.SafeRight).Bottom(0).Children(func() {
				c.RenderPage(uc, t, p, tx, tab, false)
			})
			pillBg := p.Canvas.Alpha(0.88)
			if t.Dark {
				pillBg = p.SurfaceSubtle.Alpha(0.90)
			}
			ui.Row(uc.Key("mobile-extension-preview-controls")).Absolute().
				Top(vp.SafeTop+6).Left(vp.SafeLeft+10).Height(38).Radius(19).Clip().
				Background(pillBg).Border(0.75, p.Border).AlignItems(ui.Center).
				Shadow(0, 2, 10, 0, ui.RGBA(0, 0, 0, 0.14)).Children(func() {
				back := ui.ButtonBase(uc.Key("mobile-extension-preview-back")).Size(40, 38).Shrink(0).Center().Label(tx.NavBack())
				if kit.TouchHover(uc, back) {
					back.Background(p.Hover)
				}
				back.Children(func() { kit.BackIcon.StandardView(uc, p.Text) })
				back.OnClick(c.CloseMobilePreview)
				if title := strings.TrimSpace(tab.Title); title != "" {
					ui.Box(uc).Size(0.5, 18).Shrink(0).Background(p.Border)
					ui.Text(uc, title).Padding(0, 10).MaxWidth(160).FontSize(12).FontWeight(600).
						TextColor(p.Text).SingleLine().Ellipsis("…")
				}
				ui.Box(uc).Size(0.5, 18).Shrink(0).Background(p.Border)
				renderMobilePreviewActionButton(uc, p, mobilePreviewActionOpts{
					key: "mobile-extension-preview-refresh", label: tx.RpBrowserReload(),
					w: 38, h: 38, icon: kit.RefreshIcon, tone: p.Muted, disabled: tab.BrowserRefreshing,
					click: func() { c.host.ReloadBrowserPage(tab) },
				})
				if tab.BrowserURL != "" {
					ui.Box(uc).Size(0.5, 18).Shrink(0).Background(p.Border)
					services := uc.Services()
					renderMobilePreviewActionButton(uc, p, mobilePreviewActionOpts{
						key: "mobile-extension-preview-external", label: tx.RpBrowserOpenExternal(),
						w: 38, h: 38, icon: kit.ExternalOpenIcon, tone: p.Muted,
						click: func() { c.openRightPanelInExternalBrowser(tab, services) },
					})
				}
			})
		})
	})
}

func (c *Controller) closeMobileExtensionPlugin(serverID, pluginID string) {
	if c == nil {
		return
	}
	matches := func(tab *PageSurface) bool {
		return tab != nil && tab.ExtensionPreview != nil &&
			tab.ExtensionPreview.ServerID == serverID &&
			tab.ExtensionPreview.Card.PluginID == pluginID
	}
	var closing []*PageSurface
	if matches(c.MobilePreview) {
		closing = append(closing, c.MobilePreview)
	}
	for _, tab := range c.MobilePreviewBack {
		if matches(tab) {
			closing = append(closing, tab)
		}
	}
	for _, tab := range closing {
		c.removeMobilePreviewSurface(tab)
	}
}

func (c *Controller) renderMobileInternalBrowser(
	uc *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages, vp kit.ViewportProfile, tab *PageSurface,
) {
	var canBack, canForward bool
	if tab.BrowserView != nil && !tab.BrowserView.IsDestroyed() {
		pg := tab.BrowserView.Page()
		canBack = pg.CanGoBack()
		canForward = pg.CanGoForward()
	}
	title := strings.TrimSpace(tab.Title)
	if title == "" {
		title = strings.TrimSpace(tab.BrowserURL)
	}
	ui.Column(uc.Key("mobile-internal-browser-shell")).Absolute().
		Left(vp.SafeLeft).Top(vp.SafeTop).Right(vp.SafeRight).Bottom(0).Children(func() {
		ui.Row(uc.Key("mobile-internal-browser-bar")).FillWidth().Height(44).Shrink(0).
			Padding(0, 6).Gap(4).AlignItems(ui.Center).Background(p.Canvas).Children(func() {
			renderMobilePreviewActionButton(uc, p, mobilePreviewActionOpts{
				key: "mobile-browser-back", label: tx.NavBack(), w: 38, h: 38, icon: kit.BackIcon, tone: p.Text,
				click: func() {
					if canBack && tab.BrowserView != nil && !tab.BrowserView.IsDestroyed() {
						tab.BrowserView.Page().GoBack()
						return
					}
					c.CloseMobilePreview()
				},
			})
			if canForward {
				renderMobilePreviewActionButton(uc, p, mobilePreviewActionOpts{
					key: "mobile-browser-forward", label: tx.NavForward(), w: 38, h: 38, icon: kit.ForwardIcon, tone: p.Text,
					click: func() {
						if tab.BrowserView != nil && !tab.BrowserView.IsDestroyed() {
							tab.BrowserView.Page().GoForward()
						}
					},
				})
			}
			if canBack {
				renderMobilePreviewActionButton(uc, p, mobilePreviewActionOpts{
					key: "mobile-browser-close", label: tx.RpTabClose(), w: 38, h: 38, icon: kit.CloseIcon, tone: p.Muted,
					click: c.CloseMobilePreview,
				})
			}
			ui.Text(uc, title).Padding(0, 4).Grow(1).MinWidth(0).FontSize(13).FontWeight(600).
				TextColor(p.Text).SingleLine().Ellipsis("…")
			renderMobilePreviewActionButton(uc, p, mobilePreviewActionOpts{
				key: "mobile-browser-reload", label: tx.RpBrowserReload(), w: 38, h: 38, icon: kit.RefreshIcon, tone: p.Muted,
				disabled: tab.BrowserRefreshing, click: func() { c.host.ReloadBrowserPage(tab) },
			})
			if tab.BrowserURL != "" {
				services := uc.Services()
				renderMobilePreviewActionButton(uc, p, mobilePreviewActionOpts{
					key: "mobile-browser-external", label: tx.RpBrowserOpenExternal(), w: 38, h: 38, icon: kit.ExternalOpenIcon, tone: p.Muted,
					click: func() { c.openRightPanelInExternalBrowser(tab, services) },
				})
			}
		})
		ui.Box(uc).FillWidth().Height(0.5).Shrink(0).Background(p.Border)
		ui.Column(uc.Key("mobile-internal-browser-body")).Grow(1).FillWidth().MinHeight(0).Children(func() {
			c.RenderPage(uc, t, p, tx, tab, false)
		})
	})
}
