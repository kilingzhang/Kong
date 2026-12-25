package workspace

import (
	"strconv"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
)

// renderPhonePulseScreens shows the remote desktops that are still open. One
// put away from its floating window keeps running, and this is where the user
// finds it again or ends it.
func (w *Controller) renderPhonePulseScreens(c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages, screens []kit.MobileResidentRDInfo, disableMotion bool) {
	if len(screens) == 0 {
		return
	}
	w.renderPhonePulseSectionHeaderTone(c, p, "phone-pulse-screens-hdr", tx.RemoteDesktopResidentSection(), len(screens), p.Accent)
	for _, screen := range screens {
		w.renderPhonePulseScreenCard(c, t, p, tx, screen, disableMotion)
	}
}

func (w *Controller) renderPhonePulseScreenCard(
	c *ui.Context,
	t *ui.Theme,
	p kit.Palette,
	tx locales.Messages,
	rd kit.MobileResidentRDInfo,
	disableMotion bool,
) {
	cardBg, _ := kit.PhoneCardSurface(t.Dark, p)
	statusCol := p.Success
	badgeText := tx.RemoteDesktopStatusLive()
	switch {
	case rd.Phase == "reconnecting":
		statusCol = p.Warning
		badgeText = tx.RemoteDesktopStatusReconnecting()
		if rd.ReconnectAttempt > 0 {
			badgeText += " #" + strconv.Itoa(rd.ReconnectAttempt)
		}
	case rd.Phase == "connecting":
		statusCol = p.Warning
		badgeText = tx.RemoteDesktopConnecting()
	case rd.PiP:
		statusCol = p.Accent
		badgeText = tx.RemoteDesktopStatusPiP()
	case rd.Tier == "background":
		statusCol = p.Muted
		badgeText = tx.RemoteDesktopStatusBackground()
	}
	label := kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), rd.Label)
	cardKey := "phone-pulse-screen-" + kit.FirstNonEmptyString(rd.Key, rd.HostID)

	resCard := kit.ApplyCollapseTransition(c, ui.Column(c.Key(cardKey)).FillWidth().MinWidth(0).Radius(kit.PhoneCardRadius).Padding(12, 14, 8, 14).Gap(6).
		Background(cardBg).Border(0.5, p.Accent.Alpha(0.28)))
	kit.ApplyPhoneCardElevation(resCard, t.Dark)
	resCard.Children(func() {
		ui.Row(c).FillWidth().MinWidth(0).Gap(10).AlignItems(ui.Center).Children(func() {
			tileBg := p.Accent.Alpha(0.12)
			tile := ui.Box(c).Size(36, 36).Radius(11).Center().Shrink(0).Background(tileBg)
			tile.Children(func() {
				kit.WSRemoteDesktopIcon.DrawView(c, 17, p.Accent, 0, true).AccessHidden(true)
				ui.Box(c).Absolute().Right(-1).Bottom(-1).Size(9, 9).Radius(4.5).
					Background(statusCol).Border(1.5, kit.PhoneCardOpaqueSurface(t.Dark, p)).AccessHidden(true)
			})
			ui.Text(c, label).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text).
				Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
			kit.ApplyContentMorphTransition(c, ui.Text(c, badgeText).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(statusCol).SingleLine().Shrink(0))
		})

		// The buttons are a finger tall and draw smaller than that.
		ui.Row(c).FillWidth().Gap(2).AlignItems(ui.Center).Children(func() {
			targetHost := kit.FirstNonEmptyString(rd.HostID, rd.Key)
			expBtn := ui.ButtonBase(c.Key(cardKey+"-expand")).Grow(1).MinHeight(kit.MinTouchTarget).Margin(0, 3, 0, 0).
				Radius(10).Center().Label(tx.MobileRDPiPExpand())
			expFg := p.AccentOnSolid
			expBtn.Children(func() {
				expBg := p.Accent
				if expBtn.Pressed() {
					expBg = p.Accent.Mix(ui.Hex("#000000"), 0.14)
				}
				vis := ui.Row(c).FillWidth().MinHeight(36).Radius(10).Padding(0, 12).Gap(6).Center().Background(expBg)
				kit.ApplyTouchPressScaleTarget(c, expBtn, vis, 0.95, disableMotion)
				vis.Children(func() {
					kit.RDFullScreenIcon.DrawView(c, 13.5, expFg, 0, true)
					ui.Text(c, tx.MobileRDPiPExpand()).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(expFg).SingleLine()
				})
			})
			expBtn.OnClick(func() {
				w.TouchHapticSelection(c)
				w.host.MobileOpenRemoteDesktopHost(targetHost)
			})

			pipBtn := ui.ButtonBase(c.Key(cardKey+"-pip")).Size(kit.MinTouchTarget, kit.MinTouchTarget).Radius(10).Center().Shrink(0).
				Label(tx.RemoteDesktopMiniMonitor()).Tooltip(tx.RemoteDesktopMiniMonitor()).AccessSelected(rd.PiP)
			pipBg := p.Text.Alpha(0.055)
			pipFg := p.Muted
			if rd.PiP {
				pipBg = p.Accent.Alpha(0.14)
				pipFg = p.Accent
			}
			if pipBtn.Pressed() {
				pipBg = p.Pressed
				if !rd.PiP {
					pipFg = p.Text
				}
			}
			pipBtn.Children(func() {
				vis := ui.Box(c).Size(38, 36).Radius(10).Center().Background(pipBg)
				kit.ApplyTouchPressScaleTarget(c, pipBtn, vis, 0.90, disableMotion)
				vis.Children(func() { kit.RDPiPIcon.StandardView(c, pipFg) })
			})
			pipBtn.OnClick(func() {
				w.TouchHapticSelection(c)
				w.host.MobileToggleRemoteDesktopPiP(rd.Key)
			})

			discBtn := ui.ButtonBase(c.Key(cardKey+"-disc")).Size(kit.MinTouchTarget, kit.MinTouchTarget).Margin(0, -3, 0, 0).Radius(10).Center().Shrink(0).
				Label(tx.RemoteDesktopDisconnect()).Tooltip(tx.RemoteDesktopDisconnect())
			discBg := p.Danger.Alpha(0.10)
			if discBtn.Pressed() {
				discBg = p.Danger.Alpha(0.20)
			}
			discBtn.Children(func() {
				vis := ui.Box(c).Size(38, 36).Radius(10).Center().Background(discBg)
				kit.ApplyTouchPressScaleTarget(c, discBtn, vis, 0.90, disableMotion)
				vis.Children(func() { kit.CloseIcon.StandardView(c, p.Danger) })
			})
			discBtn.OnClick(func() {
				w.TouchHapticWarning(c)
				w.host.MobileDisconnectRemoteDesktop(rd.Key)
			})
		})
	})
}
