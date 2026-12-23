package devices

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// renderNetworkThisPhone is Network › This iPhone (docs/specs/devices.md
// 3.10): the computer the phone goes through, the choice to pin one, and
// the background keep-alive.
func (d *Controller) renderNetworkThisPhone(c *ui.Context, p kit.Palette, card ui.Color, tx locales.Messages) {
	_, switchErr := d.host.IngressSwitchState()
	kit.SettingsHeading(c, p, d.thisDeviceBadge(c, tx))
	kit.SettingsCard(c, card, func() {
		d.renderGoesThroughRow(c, p, tx)
		if switchErr != "" {
			kit.SettingsRule(c, p)
			kit.ServerErrorRow(c, "goes-through-err", p, tx, switchErr, func() {
				d.host.ClearIngressSwitchErr()
				d.host.InvalidateAllWindows()
			})
		}
		kit.SettingsRule(c, p)
		prefs := d.host.Prefs()
		keepAliveDetail := tx.ServerBackgroundKeepAliveDetail()
		if st := d.host.MobileKeepAliveSnapshot(); st.LastError != "" && prefs.Network.BackgroundKeepAlive {
			keepAliveDetail = st.LastError
		}
		kit.SettingsRow(c, p, tx.ServerBackgroundKeepAlive(), keepAliveDetail, func() {
			kit.SettingsSwitchKeyed(c.Key("mobile-background-keepalive"), &prefs.Network.BackgroundKeepAlive).
				Label(tx.ServerBackgroundKeepAlive()).
				OnChange(d.host.PreferencesChanged)
		})
	})
	kit.SettingsFootnote(c, p, tx.NetworkGoesThroughNote())
}

// goesThroughStatus is the computer the phone goes through and how: its
// name, a dot, and a short status.
type goesThroughStatus struct {
	name      string
	dot       ui.Color
	pulsing   bool
	detail    string
	connected bool
}

func (d *Controller) goesThroughStatus(tx locales.Messages, p kit.Palette) goesThroughStatus {
	_, label, route, rttMs, connected := d.host.ActiveGatewaySummary()
	switching, switchErr := d.host.IngressSwitchState()
	pres := d.host.IngressPresence()
	connecting := d.host.LocalServerSnapshot().Ops.Connecting
	st := goesThroughStatus{name: label, dot: remotePresenceMutedDotColor(p), connected: connected}
	switch {
	case switching:
		st.dot, st.pulsing, st.detail = p.Warning, true, tx.SidebarConnecting()
	case connected:
		st.dot = p.Success
		st.detail = kit.FirstNonEmptyString(kit.LinkSummaryText(tx, route, rttMs, d.host.ActiveGatewayLossPermille()), tx.SettingsTargetOnlineBadge())
	case pres.State == kongproto.NodePresenceRestarting:
		st.dot, st.pulsing, st.detail = p.Warning, true, tx.RemoteStatusRestarting()
	case connecting:
		st.dot, st.pulsing, st.detail = p.Warning, true, tx.SidebarConnecting()
	case switchErr != "":
		st.dot, st.detail = p.Danger, tx.GatewayIngressDisconnected()
	case d.host.HasIngressGatewayTarget():
		st.detail = remoteOfflineStatusLabel(tx, time.Now(), pres)
	default:
		st.detail = tx.GatewayIngressDisconnected()
	}
	return st
}

// renderGoesThroughRow names the computer the phone goes through, with
// Automatic or the pinned computer in a pop-up, and Retry while it is out
// of reach.
func (d *Controller) renderGoesThroughRow(c *ui.Context, p kit.Palette, tx locales.Messages) {
	st := d.goesThroughStatus(tx, p)
	opts := []kit.SelectOption{{Value: "", Label: tx.NetworkGoesThroughAutomatic()}}
	// A pinned computer is the one the phone goes through, which the list
	// may name by another of its IDs.
	pinned := d.host.IngressPinnedID()
	selected, active := "", ""
	for _, o := range d.host.IngressGatewayCandidates(tx) {
		opts = append(opts, kit.SelectOption{Value: o.ID, Label: o.Label})
		if pinned != "" && strings.EqualFold(o.ID, pinned) {
			selected = o.ID
		}
		if o.Active {
			active = o.ID
		}
	}
	if pinned != "" && selected == "" {
		selected = active
	}
	if pinned != "" && selected == "" {
		opts = append(opts, kit.SelectOption{Value: pinned, Label: kit.FirstNonEmptyString(st.name, tx.DevicesUnnamed())})
		selected = pinned
	}
	canRetry := !st.connected && !st.pulsing && d.host.HasIngressGatewayTarget()
	ui.Column(c.Key("goes-through-row")).FillWidth().Padding(10, 0).Gap(8).Children(func() {
		ui.Row(c).FillWidth().MinWidth(0).Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
				ui.Text(c, tx.NetworkGoesThrough()).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine()
				ui.Row(c).FillWidth().MinWidth(0).Gap(6).AlignItems(ui.Center).Children(func() {
					kit.RenderPixelStateDot(c, 7, st.dot, st.dot.Mix(ui.Hex("#ffffff"), 0.28), st.pulsing, d.host.MotionDisabled(c)).Shrink(0)
					line := st.detail
					if st.name != "" {
						line = st.name + " · " + st.detail
					}
					ui.Text(c, line).FontSize(kit.FontLabel).FontFeatures("tnum").TextColor(p.Muted).SingleLine().Ellipsis("…").MinWidth(0)
				})
			})
			choice := selected
			sel := kit.SettingsSelect(c.Key("goes-through-pick"), &choice, opts).
				Label(tx.NetworkGoesThrough()).MaxWidth(180).Shrink(0)
			sel.OnChange(func() {
				d.host.TouchHapticSelection(c)
				d.host.PinIngressGateway(choice)
				d.host.InvalidateAllWindows()
			})
		})
		if canRetry {
			kit.SettingsButton(c, "goes-through-retry", p, tx.RemoteRetry()).
				OnClick(func() {
					d.host.TouchHapticSelection(c)
					d.host.StartMobileIngress(true)
				})
		}
	})
}
