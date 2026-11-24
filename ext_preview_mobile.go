package main

import "github.com/egoist/mygo/ui"

func (a *app) closeMobileExtensionPreview() {
	if tab := a.extUI.mobilePreview; tab != nil {
		a.extUI.mobilePreview = nil
		a.destroyRightPanelSurfaceResources("", tab)
		a.invalidateAllWindows()
	}
}

func (a *app) renderMobileExtensionPreview(c *ui.Context, t *ui.Theme, p uiPalette, vp ViewportProfile) {
	tab := a.extUI.mobilePreview
	tx := a.tx(c)
	ui.Column(c.Key("mobile-extension-preview")).Fill().Padding(vp.SafeTop, vp.SafeRight, vp.HWBottom, vp.SafeLeft).
		Background(p.Canvas).Children(func() {
		ui.Row(c.Key("mobile-extension-preview-header")).FillWidth().Height(48).Shrink(0).
			Padding(0, 8).Gap(6).AlignItems(ui.Center).Children(func() {
			back := ui.ButtonBase(c.Key("mobile-extension-preview-back")).Size(44, 44).Shrink(0).Center().Label(tx.NavBack())
			back.Children(func() { backIcon.standardView(c, p.Text) })
			back.OnClick(a.closeMobileExtensionPreview)
			ui.Text(c, tab.Title).FontSize(16).FontWeight(600).TextColor(p.Text).
				Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			a.renderRyugiHeaderButton(c, p, "mobile-extension-preview-refresh", tx.RpBrowserReload(), refreshIcon, 44,
				tab.BrowserRefreshing, func() { a.reloadRightPanelBrowser(tab) })
		})
		ui.Box(c).FillWidth().Height(0.5).Shrink(0).Background(p.Border)
		a.renderRyugiPage(c, t, p, tx, tab, false)
	})
}
