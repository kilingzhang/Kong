package devices

import (
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// renderNetworkThisPhone is Network › This iPhone (docs/specs/devices.md
// 3.10): the computer the phone goes through, the choice to pin one, and
// the background keep-alive.
func (d *Controller) renderNetworkThisPhone(p kit.Palette, card s.Color, tx locales.Messages) {
	switchErr := live.Of(func() string {
		_, switchErr := d.host.IngressSwitchState()
		return switchErr
	})
	live.View(func() {
		kit.SettingsHeading(p, live.Read(func() string { return d.thisDeviceBadge(tx) }))
	})
	kit.SettingsCard(card, func() {
		live.View(func() {
			d.renderGoesThroughRow(p, tx)
			live.Show(func() bool { return switchErr() != "" }, func() {
				kit.SettingsRule(p)
				live.View(func() {
					kit.ServerErrorRow("goes-through-err", p, tx, live.Read(switchErr), func() {
						d.host.ClearIngressSwitchErr()
						d.host.InvalidateAllWindows()
					})
				})
			})
			kit.SettingsRule(p)
			prefs := d.host.Prefs()
			keepAliveDetail := live.Of(func() string {
				keepAliveDetail := tx.ServerBackgroundKeepAliveDetail()
				if st := d.host.MobileKeepAliveSnapshot(); st.LastError != "" && prefs.Network.BackgroundKeepAlive {
					keepAliveDetail = st.LastError
				}
				return keepAliveDetail
			})
			kit.SettingsRow(p, tx.ServerBackgroundKeepAlive(), keepAliveDetail, func() {
				kit.SettingsSwitch(live.Field(func() *bool { return &prefs.Network.BackgroundKeepAlive })).Key("mobile-background-keepalive").
					Label(tx.ServerBackgroundKeepAlive()).
					OnChange(d.host.PreferencesChanged)
			})
		})
	})
	kit.SettingsFootnote(p, tx.NetworkGoesThroughNote())
}

// goesThroughStatus is the computer the phone goes through and how: its
// name, a dot, and a short status.
type goesThroughStatus struct {
	name      string
	dot       s.Color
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
func (d *Controller) renderGoesThroughRow(p kit.Palette, tx locales.Messages) {
	live.View(func() {
		st := live.Of(func() goesThroughStatus { return d.goesThroughStatus(tx, p) })
		// A pinned computer is the one the phone goes through, which the list
		// may name by another of its IDs.
		pinned := live.Of(func() string { return d.host.IngressPinnedID() })
		opts, selected := live.Two(func() ([]kit.SelectOption, string) {
			opts := []kit.SelectOption{{Value: "", Label: tx.NetworkGoesThroughAutomatic()}}
			selected, active := "", ""
			for _, o := range d.host.IngressGatewayCandidates(tx) {
				opts = append(opts, kit.SelectOption{Value: o.ID, Label: o.Label})
				if pinned() != "" && strings.EqualFold(o.ID, pinned()) {
					selected = o.ID
				}
				if o.Active {
					active = o.ID
				}
			}
			if pinned() != "" && selected == "" {
				selected = active
			}
			if pinned() != "" && selected == "" {
				opts = append(opts, kit.SelectOption{Value: pinned(), Label: kit.FirstNonEmptyString(st().name, tx.DevicesUnnamed())})
				selected = pinned()
			}
			return opts, selected
		})
		canRetry := live.Of(func() bool { return !st().connected && !st().pulsing && d.host.HasIngressGatewayTarget() })
		ui.Column().Key("goes-through-row").Style(s.Width(s.Fill), s.Padding(10, 0), s.Gap(8)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(10), s.Align(s.Center)).Children(func() {
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3)).Children(func() {
					ui.Text(tx.NetworkGoesThrough()).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true))
					ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(6), s.Align(s.Center)).Children(func() {
						live.View(func() {
							kit.RenderPixelStateDot(7, live.Read(func() s.Color { return st().dot }), live.Read(func() s.Color { return st().dot.Mix(s.Hex("#ffffff"), 0.28) }), live.Read(func() bool { return st().pulsing }), kit.MotionContextDisabled()).Style(s.NoShrink(true))
						})
						line := live.Of(func() string {
							if st().name != "" {
								return st().name + " · " + st().detail
							}
							return st().detail
						})
						ui.Text(line).Style(s.FontSize(kit.FontLabel), s.FontFeatures("tnum"), s.TextColor(p.Muted), s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0))
					})
				})
				choice := live.Read(selected)
				sel := kit.SettingsSelect(live.Field(func() *string { return &choice }), opts).Key("goes-through-pick").
					Label(tx.NetworkGoesThrough()).Style(s.MaxWidth(180), s.NoShrink(true))
				sel.OnChange(func() {
					kit.PlayTouchHapticSelection()
					d.host.PinIngressGateway(choice)
					d.host.InvalidateAllWindows()
				})
			})
			live.Show(canRetry, func() {
				kit.SettingsButton("goes-through-retry", p, tx.RemoteRetry()).
					OnClick(func() {
						kit.PlayTouchHapticSelection()
						d.host.StartMobileIngress(true)
					})
			})
		})
	})
}
