package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

func (a *app) closeMobileExtensionPreview() {
	if tab := a.subsystems.extUI.mobilePreview; tab != nil {
		a.subsystems.extUI.mobilePreview = nil
		a.destroyRightPanelSurfaceResources("", tab)
		a.invalidateAllWindows()
	}
}

func (a *app) renderMobileExtensionPreview(c *ui.Context, t *ui.Theme, p kit.Palette, vp kit.ViewportProfile) {
	tab := a.subsystems.extUI.mobilePreview
	tx := a.tx(c)
	// Render inside ui.Overlay so the WebView goes truly edge-to-edge on phones
	// and tablets: only reserve vp.SafeTop for the status bar / Dynamic Island,
	// extend flush to the bottom edge under the home indicator, and float a
	// compact Back + Reload capsule in the top-left corner without wasting a
	// full-width 48pt header bar.
	ui.Overlay(c, func() {
		ui.Box(c.Key("mobile-extension-preview")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
			Background(p.Canvas).Children(func() {
			ui.Column(c.Key("mobile-extension-preview-body")).Absolute().
				Left(vp.SafeLeft).Top(vp.SafeTop).Right(vp.SafeRight).Bottom(0).Children(func() {
				a.renderExtensionPage(c, t, p, tx, tab, false)
			})
			pillBg := p.Canvas.Alpha(0.88)
			if t.Dark {
				pillBg = p.SurfaceSubtle.Alpha(0.90)
			}
			ui.Row(c.Key("mobile-extension-preview-controls")).Absolute().
				Top(vp.SafeTop+6).Left(vp.SafeLeft+10).Height(38).Radius(19).Clip().
				Background(pillBg).Border(0.75, p.Border).AlignItems(ui.Center).
				Shadow(0, 2, 10, 0, ui.RGBA(0, 0, 0, 0.14)).Children(func() {
				back := ui.ButtonBase(c.Key("mobile-extension-preview-back")).Size(40, 38).Shrink(0).Center().Label(tx.NavBack())
				if kit.TouchHover(c, back) {
					back.Background(p.Hover)
				}
				back.Children(func() { kit.BackIcon.StandardView(c, p.Text) })
				back.OnClick(a.closeMobileExtensionPreview)
				ui.Box(c).Size(0.5, 18).Shrink(0).Background(p.Border)
				reload := ui.ButtonBase(c.Key("mobile-extension-preview-refresh")).Size(38, 38).Shrink(0).Center().
					Label(tx.RpBrowserReload()).Disabled(tab.BrowserRefreshing)
				if kit.TouchHover(c, reload) {
					reload.Background(p.Hover)
				}
				reload.Children(func() { kit.RefreshIcon.ActionView(c, p.Muted) })
				reload.OnClick(func() { a.reloadRightPanelBrowser(tab) })
			})
		})
	})
}
