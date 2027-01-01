package shell

import (
	"strconv"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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

func trayRemoteDesktopStatus(tx locales.Messages, p kit.Palette, it TrayRemoteDesktopItem) (s.Color, string) {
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

// renderTrayRemoteDesktops shows the computers whose screens are open.
func (ctl *Controller) renderTrayRemoteDesktops(p kit.Palette, tx locales.Messages) {
	ui.Column().Key("tray-rd-section").Style(s.Width(s.Fill), s.Padding(1, 0), s.NoShrink(true)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Height(trayRDHeaderHeight), s.Padding(0, 10)).Children(func() {
			ui.Text(tx.RemoteDesktopResidentSection()).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(p.Muted), s.SingleLine(true))
		})
		live.Each(ctl.host.ResidentRemoteDesktops, func(it TrayRemoteDesktopItem) string { return it.Key }, func(key string, item func() TrayRemoteDesktopItem) {
			ui.Row().Style(s.Width(s.Fill), s.Height(trayRDRowHeight), s.Padding(0, 6), s.Gap(4)).Children(func() {
				live.From(item, func(it TrayRemoteDesktopItem) { ctl.trayRemoteDesktopRow(p, tx, key, it) })
			})
		})
	})
}

func (ctl *Controller) trayRemoteDesktopRow(p kit.Palette, tx locales.Messages, key string, it TrayRemoteDesktopItem) {
	tone, status := trayRemoteDesktopStatus(tx, p, it)
	name := kit.FirstDisplayHostLabelOr(tx.RemoteDesktopTitle(), it.Label)
	ui.ButtonBase().Key("tray-rd-focus").Label(name).OnClick(func() { ctl.host.FocusRemoteDesktopSession(key) }).
		Style(s.Grow(1), s.MinWidth(0), s.Height(trayRDRowHeight-2), s.Padding(0, 4), s.Radius(5), s.Gap(6), kit.Hovered(s.Background(p.Hover))).Children(func() {
		kit.RenderStatusDot(6, tone)
		ui.Text(name).Style(s.Grow(1), s.MinWidth(0), s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true))
		ui.Text(status).Style(s.FontSize(kit.FontCaption), s.TextColor(p.Muted), s.SingleLine(true), s.NoShrink(true))
	})
	icon := func(key, label string, look ...s.Attr) ui.Element {
		return ui.ButtonBase().Key(key).Label(label).Tooltip(label).
			Style(s.Width(22), s.Height(22), s.Radius(5), s.NoShrink(true), s.TextColor(p.Muted)).Style(look...)
	}
	small := kit.Hovered(s.Background(p.Hover), s.TextColor(p.Text))
	if it.PiP {
		small = s.Of(s.Background(p.AccentContainer), s.TextColor(p.AccentOnContainer))
	}
	icon("tray-rd-pip", tx.RemoteDesktopMiniMonitor(), small).AccessSelected(it.PiP).
		OnClick(func() { ctl.host.ToggleRemoteDesktopPiP(key) }).
		Children(func() { kit.RDPiPIcon.StandardView(s.Color{}) })
	icon("tray-rd-disc", tx.RemoteDesktopDisconnect(), kit.Hovered(s.Background(p.DangerContainer), s.TextColor(p.Danger))).
		OnClick(func() { ctl.host.DisconnectRemoteDesktopSession(key) }).
		Children(func() { kit.CloseIcon.StandardView(s.Color{}) })
}

func (ctl *Controller) appendTrayRemoteDesktopMenuItems(items []*mygo.MenuItem, m locales.Messages) []*mygo.MenuItem {
	rdItems := ctl.host.ResidentRemoteDesktops()
	if len(rdItems) == 0 {
		return items
	}
	items = append(items, mygo.Separator())
	for _, item := range rdItems {
		it := item
		label := kit.FirstDisplayHostLabelOr(m.RemoteDesktopTitle(), it.Label)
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
