package shell

import (
	"strconv"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
)

const (
	trayRDHeaderHeight = 18
	trayRDRowHeight    = 28
)

// TrayRemoteDesktopItem describes one live or reconnecting Remote Desktop session for tray UI.
type TrayRemoteDesktopItem struct {
	Key              string
	Label            string
	Phase            string // "live" | "reconnecting" | "connecting"
	Tier             string // "active" | "pip" | "background"
	Controlling      bool
	ReconnectAttempt int
	Active           bool
	PiP              bool
}

func (ctl *Controller) trayRemoteDesktopExtraHeight() int {
	if ctl == nil || ctl.host == nil {
		return 0
	}
	items := ctl.host.ResidentRemoteDesktops()
	if len(items) == 0 {
		return 0
	}
	return trayRDHeaderHeight + len(items)*trayRDRowHeight + trayDividerHeight
}

func (ctl *Controller) trayRemoteDesktopStatus(tx locales.Messages, p kit.Palette, it TrayRemoteDesktopItem) (ui.Color, string) {
	switch {
	case it.Phase == "reconnecting":
		lbl := tx.RemoteDesktopStatusReconnecting()
		if it.ReconnectAttempt > 0 {
			lbl += " #" + strconv.Itoa(it.ReconnectAttempt)
		}
		return p.Warning, lbl
	case it.Phase == "connecting":
		return p.Warning, tx.RemoteDesktopConnecting()
	case it.PiP:
		return p.Accent, tx.RemoteDesktopStatusPiP()
	case !it.Active || it.Tier == "background":
		return p.Muted, tx.RemoteDesktopStatusBackground()
	case it.Controlling:
		return p.Success, tx.RemoteDesktopStatusLive()
	default:
		return p.Accent, tx.RemoteDesktopStatusLive()
	}
}

func (ctl *Controller) renderTrayRemoteDesktops(c *ui.Context, fc *trayPanelFrameCtx) bool {
	items := ctl.host.ResidentRemoteDesktops()
	if len(items) == 0 {
		return false
	}
	p, tx := fc.p, fc.tx
	ui.Column(c.Key("tray-rd-section")).FillWidth().Padding(1, 0, 1, 0).Gap(0).Shrink(0).Children(func() {
		ui.Row(c).FillWidth().Height(trayRDHeaderHeight).Padding(0, 10).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.RemoteDesktopResidentSection()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).
				TextColor(p.Muted).SingleLine()
		})
		for _, item := range items {
			it := item
			dotCol, statusLbl := ctl.trayRemoteDesktopStatus(tx, p, it)
			label := kit.FirstDisplayHostLabel(it.Label)
			if label == "" {
				label = tx.RemoteDesktopTitle()
			}
			ui.Row(c.Key("tray-rd-row-"+it.Key)).FillWidth().Height(trayRDRowHeight).Radius(trayRowRadius).
				Padding(0, 6).Gap(4).AlignItems(ui.Center).Children(func() {
				focusBtn := ui.ButtonBase(c.Key("tray-rd-focus-"+it.Key)).Grow(1).MinWidth(0).Height(trayRDRowHeight-2).
					Padding(0, 4).Radius(5).AlignItems(ui.Center).Label(label)
				if focusBtn.Hovered() {
					focusBtn.Background(p.Hover)
				}
				focusBtn.Children(func() {
					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Box(c).Size(6.5, 6.5).Radius(3.25).Background(dotCol).Shrink(0)
						ui.Text(c, label).Grow(1).MinWidth(0).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…")
						ui.Text(c, statusLbl).FontSize(kit.FontCaption).TextColor(p.Muted).SingleLine().Shrink(0)
					})
				})
				focusBtn.OnClick(func() { ctl.host.FocusRemoteDesktopSession(it.Key) })

				pipBtn := ui.ButtonBase(c.Key("tray-rd-pip-"+it.Key)).Size(22, 22).Radius(5).Center().Shrink(0).
					Label(tx.RemoteDesktopMiniMonitor()).Tooltip(tx.RemoteDesktopMiniMonitor()).AccessSelected(it.PiP)
				pipFg := p.Muted
				if it.PiP {
					pipBtn.Background(p.AccentContainer)
					pipFg = p.AccentOnContainer
				} else if pipBtn.Hovered() {
					pipBtn.Background(p.Hover)
					pipFg = p.Text
				}
				pipBtn.Children(func() { kit.RDPiPIcon.StandardView(c, pipFg) })
				pipBtn.OnClick(func() { ctl.host.ToggleRemoteDesktopPiP(it.Key) })

				discBtn := ui.ButtonBase(c.Key("tray-rd-disc-"+it.Key)).Size(22, 22).Radius(5).Center().Shrink(0).
					Label(tx.RemoteDesktopDisconnect()).Tooltip(tx.RemoteDesktopDisconnect())
				discFg := p.Muted
				if discBtn.Hovered() {
					discBtn.Background(p.DangerContainer)
					discFg = p.Danger
				}
				discBtn.Children(func() { kit.CloseIcon.StandardView(c, discFg) })
				discBtn.OnClick(func() { ctl.host.DisconnectRemoteDesktopSession(it.Key) })
			})
		}
	})
	return true
}

func (ctl *Controller) appendTrayRemoteDesktopMenuItems(items []*mygo.MenuItem, m locales.Messages) []*mygo.MenuItem {
	rdItems := ctl.host.ResidentRemoteDesktops()
	if len(rdItems) == 0 {
		return items
	}
	items = append(items, mygo.Separator())
	for _, item := range rdItems {
		it := item
		label := kit.FirstDisplayHostLabel(it.Label)
		if label == "" {
			label = m.RemoteDesktopTitle()
		}
		pipLabel := m.RemoteDesktopMiniMonitor()
		if it.PiP {
			pipLabel = m.RemoteDesktopMiniMonitorExit()
		}
		items = append(items, &mygo.MenuItem{
			ID:    "tray-rd-" + it.Key,
			Label: m.RemoteDesktopResidentSection() + ": " + label,
			Submenu: []*mygo.MenuItem{
				{ID: "tray-rd-focus-" + it.Key, Label: m.RemoteDesktopMiniMonitorExit(), Click: func(*mygo.MenuItem, *mygo.Window) { ctl.host.FocusRemoteDesktopSession(it.Key) }},
				{ID: "tray-rd-pip-" + it.Key, Label: pipLabel, Click: func(*mygo.MenuItem, *mygo.Window) { ctl.host.ToggleRemoteDesktopPiP(it.Key) }},
				mygo.Separator(),
				{ID: "tray-rd-disc-" + it.Key, Label: m.RemoteDesktopDisconnect(), Click: func(*mygo.MenuItem, *mygo.Window) { ctl.host.DisconnectRemoteDesktopSession(it.Key) }},
			},
		})
	}
	return items
}
