package sidebar

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/locales"
)

// ResidentRemoteDesktopItem describes one open Remote Desktop session kept
// live in the foreground, Floating PiP, or background tier.
type ResidentRemoteDesktopItem struct {
	Key              string
	Label            string
	Phase            string // "live" | "reconnecting" | "connecting"
	Tier             string // "active" | "pip" | "background"
	Controlling      bool
	ReconnectAttempt int
	Active           bool
	PiP              bool
}

func (s *Controller) renderSidebarRemoteDesktopStrip(
	c *ui.Context,
	t *ui.Theme,
	p kit.Palette,
	m kit.UIMetrics,
	tx locales.Messages,
) {
	items := s.h.ResidentRemoteDesktops()
	if len(items) == 0 {
		return
	}
	sideTones := kit.AgentSidebarTextTones(t, p)
	phoneRoot := s.h.UsesPhoneSessionRoot()
	rowH := float32(28)
	if phoneRoot {
		rowH = 34
	}
	ui.Column(c.Key("sidebar-rd-strip")).FillWidth().Padding(4, 2, 2, 2).Gap(3).Shrink(0).Children(func() {
		ui.Box(c).FillWidth().Height(0.5).Margin(0, 4, 2, 4).Background(p.Border.Alpha(0.55))
		ui.Row(c).FillWidth().Padding(0, 6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.RemoteDesktopResidentSection()).FontSize(max(10.5, m.FontSize-2.5)).FontWeight(600).
				TextColor(sideTones.Section).SingleLine().Grow(1)
		})
		for _, item := range items {
			it := item
			s.renderSidebarResidentRDRow(c, p, sideTones, m, tx, it, rowH)
		}
	})
}

func (s *Controller) renderSidebarResidentRDRow(
	c *ui.Context,
	p kit.Palette,
	sideTones kit.AgentSidebarTones,
	m kit.UIMetrics,
	tx locales.Messages,
	it ResidentRemoteDesktopItem,
	rowH float32,
) {
	statusCol := p.Accent
	badgeText := tx.RemoteDesktopStatusLive()
	switch {
	case it.Phase == "reconnecting":
		statusCol = p.Warning
		badgeText = tx.RemoteDesktopStatusReconnecting()
		if it.ReconnectAttempt > 0 {
			badgeText += " #" + strconv.Itoa(it.ReconnectAttempt)
		}
	case it.Phase == "connecting":
		statusCol = p.Warning
		badgeText = tx.RemoteDesktopConnecting()
	case it.PiP:
		statusCol = p.Accent
		badgeText = tx.RemoteDesktopStatusPiP()
	case !it.Active || it.Tier == "background":
		statusCol = p.Muted
		badgeText = tx.RemoteDesktopStatusBackground()
	case it.Controlling:
		statusCol = p.Success
	}

	label := strings.TrimSpace(it.Label)
	if label == "" {
		label = tx.RemoteDesktopTitle()
	}

	ui.Row(c.Key("sidebar-rd-row-"+it.Key)).FillWidth().Height(rowH).Radius(8).
		Padding(0, 4).Gap(3).AlignItems(ui.Center).Background(p.SurfaceSubtle.Alpha(0.75)).
		Border(0.5, p.Border.Alpha(0.65)).Children(func() {
		focusBtn := ui.ButtonBase(c.Key("sidebar-rd-focus-"+it.Key)).Grow(1).MinWidth(0).Height(rowH-4).
			Padding(0, 5).Radius(6).AlignItems(ui.Center).
			Label(label).Tooltip(label)
		if focusBtn.Hovered() {
			focusBtn.Background(p.Hover)
		}
		focusBtn.Children(func() {
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(6.5, 6.5).Radius(3.25).Background(statusCol).Shrink(0)
				ui.Text(c, label).Grow(1).MinWidth(0).FontSize(max(11.5, m.FontSize-1.5)).FontWeight(500).
					TextColor(p.Text).SingleLine().Ellipsis("…")
				ui.Text(c, badgeText).FontSize(max(10, m.FontSize-3)).TextColor(sideTones.Meta).SingleLine().Shrink(0)
			})
		})
		focusBtn.OnClick(func() { s.h.FocusRemoteDesktopSession(it.Key) })

		pipBtn := ui.ButtonBase(c.Key("sidebar-rd-pip-"+it.Key)).Size(22, 22).Radius(6).Center().Shrink(0).
			Label(tx.RemoteDesktopMiniMonitor()).Tooltip(tx.RemoteDesktopMiniMonitor()).AccessSelected(it.PiP)
		pipFg := sideTones.TitleRecede
		if it.PiP {
			pipBtn.Background(p.AccentContainer)
			pipFg = p.AccentOnContainer
		} else if pipBtn.Hovered() {
			pipBtn.Background(p.Hover)
			pipFg = p.Text
		}
		pipBtn.Children(func() { kit.RDPiPIcon.StandardView(c, pipFg) })
		pipBtn.OnClick(func() { s.h.ToggleRemoteDesktopPiP(it.Key) })

		discBtn := ui.ButtonBase(c.Key("sidebar-rd-disc-"+it.Key)).Size(22, 22).Radius(6).Center().Shrink(0).
			Label(tx.RemoteDesktopDisconnect()).Tooltip(tx.RemoteDesktopDisconnect())
		discFg := sideTones.TitleRecede
		if discBtn.Hovered() {
			discBtn.Background(p.DangerContainer)
			discFg = p.Danger
		}
		discBtn.Children(func() { kit.CloseIcon.StandardView(c, discFg) })
		discBtn.OnClick(func() { s.h.DisconnectRemoteDesktopSession(it.Key) })
	})
}
