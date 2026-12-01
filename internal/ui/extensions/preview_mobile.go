package extensions

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

// CloseMobilePreview closes and cleans up the active fullscreen mobile preview.
func (c *Controller) CloseMobilePreview() {
	if tab := c.MobilePreview; tab != nil {
		c.MobilePreview = nil
		c.host.DestroyPageResources(tab)
		c.host.InvalidateAllWindows()
	}
}

// RenderMobilePreview draws the edge-to-edge mobile extension preview overlay.
func (c *Controller) RenderMobilePreview(uc *ui.Context, t *ui.Theme, p kit.Palette, vp kit.ViewportProfile) {
	tab := c.MobilePreview
	if tab == nil {
		return
	}
	tx := c.host.MessagesForContext(uc)
	// Render inside ui.Overlay so the WebView goes truly edge-to-edge on phones
	// and tablets: only reserve vp.SafeTop for the status bar / Dynamic Island,
	// extend flush to the bottom edge under the home indicator, and float a
	// compact Back + Reload capsule in the top-left corner without wasting a
	// full-width 48pt header bar.
	ui.Overlay(uc, func() {
		ui.Box(uc.Key("mobile-extension-preview")).Absolute().Left(0).Top(0).Right(0).Bottom(0).
			Background(p.Canvas).Children(func() {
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
				reload := ui.ButtonBase(uc.Key("mobile-extension-preview-refresh")).Size(38, 38).Shrink(0).Center().
					Label(tx.RpBrowserReload()).Disabled(tab.BrowserRefreshing)
				if kit.TouchHover(uc, reload) {
					reload.Background(p.Hover)
				}
				reload.Children(func() { kit.RefreshIcon.ActionView(uc, p.Muted) })
				reload.OnClick(func() { c.host.ReloadBrowserPage(tab) })
				if tab.BrowserURL != "" {
					ui.Box(uc).Size(0.5, 18).Shrink(0).Background(p.Border)
					extBtn := ui.ButtonBase(uc.Key("mobile-extension-preview-external")).Size(38, 38).Shrink(0).Center().
						Label(tx.RpBrowserOpenExternal())
					if kit.TouchHover(uc, extBtn) {
						extBtn.Background(p.Hover)
					}
					extBtn.Children(func() { kit.ExternalOpenIcon.ActionView(uc, p.Muted) })
					services := uc.Services()
					extBtn.OnClick(func() { c.openRightPanelInExternalBrowser(tab, services) })
				}
			})
		})
	})
}
