package devices

import (
	"fmt"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/client/gateway"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// HasVisibleDiscoveredHostsSection reports whether discovery results or errors should be shown.
func (d *Controller) HasVisibleDiscoveredHostsSection() bool {
	st := &d.RemoteHosts
	return len(st.Disc.Discovered) > 0 || st.Disc.DiscoverLoading || st.Disc.DiscoverErr != "" || st.Disc.DiscoverTimedOut
}

// discoveredHostsSection lists the Kong devices found nearby that are not
// yet the user's devices (docs/specs/devices.md 3.4): Add on a device with
// devices, Connect on one with none, and Add Back for a device its account
// still shows.
func (d *Controller) discoveredHostsSection(p kit.Palette, card s.Color) {
	live.Show(func() bool { return d.HasVisibleDiscoveredHostsSection() && !d.showsConnectPanel() }, func() {
		tx := d.host.Tx()
		st := &d.RemoteHosts
		nearby := d.nearbyAskItems()
		if live.Read(func() bool { return len(nearby) == 0 && st.Disc.DiscoverErr == "" && !st.Disc.DiscoverTimedOut }) {
			return
		}
		connect := live.Of(func() bool { return !d.connected() })

		kit.SettingsHeadingRow(p, tx.DevicesNearbyHeading(), func() {
			ui.Box().Style(s.Grow(1))
			live.Show(func() bool { return st.Disc.DiscoverLoading }, func() {
				ui.Text(tx.DevicesNearbyLooking()).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted))
			})
		}, false)

		kit.SettingsCard(card, func() {
			for i, item := range nearby {
				if i > 0 {
					kit.SettingsRule(p)
				}
				live.View(func() {
					d.renderNearbyAskRow(p, tx, item, live.Read(connect))
				})
			}
			d.renderDiscoverError(p, tx)
		})
	})
}

// renderDiscoverError says why looking for nearby devices failed, until the
// user dismisses it.
func (d *Controller) renderDiscoverError(p kit.Palette, tx locales.Messages) {
	st := &d.RemoteHosts
	msg := live.Of(func() string {
		if st.Disc.DiscoverTimedOut {
			return tx.DiscoverTimedOut()
		}
		return st.Disc.DiscoverErr
	})
	live.Show(func() bool { return msg() != "" }, func() {
		kit.ServerErrorRow("discover-err-row", p, tx, live.Read(msg), func() {
			st.Disc.DiscoverErr = ""
			st.Disc.DiscoverTimedOut = false
			d.host.InvalidateAllWindows()
		})
	})
}

// yourDevicesRows returns what Your devices lists: the user's devices with
// a saved computer, the ones only in the list, and on a phone without a
// server the computers it reaches.
func (d *Controller) yourDevicesRows() ([]kongproto.HostRecord, []kongproto.DeviceEntry, *gateway.BootstrapGatewayStore, []gateway.BootstrapGateway) {
	hosts := d.memberHostRecords()
	listOnly := d.listOnlyDevices(d.host.RemoteHostsSnapshot())
	var bootGateways []gateway.BootstrapGateway
	var bootStore *gateway.BootstrapGatewayStore
	if !d.host.IsDesktopPlatform() && len(hosts) == 0 && d.host.RemoteHostStore() == nil {
		bootStore = d.host.BootstrapStore()
		if bootStore != nil {
			bootGateways = bootStore.List()
		}
	}
	return hosts, listOnly, bootStore, bootGateways
}

// showsConnectPanel reports whether Your devices shows the Connect panel,
// which lists the nearby devices itself.
func (d *Controller) showsConnectPanel() bool {
	hosts, listOnly, _, bootGateways := d.yourDevicesRows()
	return len(hosts)+len(listOnly)+len(bootGateways) == 0
}

// RenderRemoteHostsSettings renders Your devices: every one of the user's
// devices with its status, or the Connect panel while there is no other.
func (d *Controller) RenderRemoteHostsSettings(p kit.Palette, card s.Color) {
	tx := d.host.Tx()
	t := kit.Theme()
	_, _, _, _, _, trackColor, _, _ := kit.SettingsSurfacesFor(t)
	st := &d.RemoteHosts

	gateways := live.Of(func() []gateway.BootstrapGateway {
		_, _, _, bootGateways := d.yourDevicesRows()
		return bootGateways
	})
	errorRows := func() {
		live.View(func() {
			for idx, diag := range live.Read(func() []string { return d.host.RemoteHostDiags() }) {
				kit.ServerErrorRow(fmt.Sprintf("remote-toml-diag-%d", idx), p, tx, diag, nil)
			}
		})
		live.Show(func() bool { return st.PageErr != "" }, func() {
			live.View(func() {
				kit.ServerErrorRow("remote-page-err", p, tx, live.Read(func() string { return st.PageErr }), func() {
					st.PageErr = ""
					d.host.InvalidateAllWindows()
				})
			})
		})
	}
	live.View(func() {
		switch {
		case len(live.Read(gateways)) > 0:
			kit.SettingsHeading(p, tx.DevicesYourDevicesHeading(), true)
			kit.SettingsCard(card, func() {
				d.renderMobileBootstrapGatewaysCard(p, trackColor, tx, d.host.BootstrapStore(), live.Read(gateways))
				errorRows()
			})
		case live.Read(func() bool { return d.showsConnectPanel() }):
			kit.SettingsCard(card, func() {
				ui.Column().Key("devices-connect-panel").Style(s.Width(s.Fill), s.Padding(14, 2), s.Gap(14)).Children(func() {
					d.renderConnectBody(p, connectOpts{inline: true})
				})
				errorRows()
			})
		default:
			live.View(func() {
				d.renderDeviceList(p, card, tx, live.Read(func() []deviceItem { return d.yourDeviceItems(tx) }))
			})
			live.Show(func() bool { return len(d.host.RemoteHostDiags()) > 0 || st.PageErr != "" }, func() {
				kit.SettingsCardGap()
				kit.SettingsCard(card, errorRows)
			})
		}
	})
}

func (d *Controller) renderMobileBootstrapGatewaysCard(

	p kit.Palette,
	trackColor s.Color,
	tx locales.Messages,
	store *gateway.BootstrapGatewayStore,
	gateways []gateway.BootstrapGateway,
) {
	activeID := live.Of(func() string {
		activeID, _, _, _, _ := d.host.ActiveGatewaySummary()
		return activeID
	})
	selectedID := live.Of(func() string { return strings.TrimSpace(store.SelectedGatewayID()) })
	for i, gw := range gateways {
		if i > 0 {
			kit.SettingsRule(p)
		}
		live.View(func() {
			d.renderMobileBootstrapGatewayRow(live.Read(func() mobileBootstrapGatewayRowOpts {
				return mobileBootstrapGatewayRowOpts{
					p:          p,
					trackColor: trackColor,
					tx:         tx,
					store:      store,
					gw:         gw,
					activeID:   activeID(),
					selectedID: selectedID(),
				}
			}))
		})
	}
}

type mobileBootstrapGatewayRowOpts struct {
	p          kit.Palette
	trackColor s.Color
	tx         locales.Messages
	store      *gateway.BootstrapGatewayStore
	gw         gateway.BootstrapGateway
	activeID   string
	selectedID string
}

func mobileBootstrapGatewayDisplayName(gw gateway.BootstrapGateway, tx locales.Messages) string {
	var cardLabel, cardHostname string
	if gw.Card != nil {
		cardLabel = gw.Card.Label
		cardHostname = gw.Card.Capabilities.Hostname
	}
	return kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), gw.Label, cardLabel, cardHostname)
}

func (d *Controller) renderMobileBootstrapGatewayRow(o mobileBootstrapGatewayRowOpts) {
	live.View(func() {
		p, trackColor, tx, store, gw := o.p, o.trackColor, o.tx, o.store, o.gw

		hostDisplay := live.Of(func() string { return mobileBootstrapGatewayDisplayName(gw, tx) })
		isSelected := false
		for _, want := range []string{strings.TrimSpace(o.activeID), o.selectedID} {
			if want != "" && (strings.EqualFold(gw.ID, want) || (gw.HostID != "" && strings.EqualFold(gw.HostID, want))) {
				isSelected = true
				break
			}
		}

		now := time.Now()
		localSnap := live.Of(func() LocalServerSnapshot { return d.host.LocalServerSnapshot() })
		switching := live.Of(func() bool {
			switching, _ := d.host.IngressSwitchState()
			return switching
		})
		switch {
		case live.Read(func() bool { return isSelected && localSnap().Ops.Connecting }):
		case isSelected:
		case gw.Card != nil:
		default:
		}
		dotColor := live.Of(func() s.Color {
			isSelected := false
			for _, want := range []string{strings.TrimSpace(o.activeID), o.selectedID} {
				if want != "" && (strings.EqualFold(gw.ID, want) || (gw.HostID != "" && strings.EqualFold(gw.HostID, want))) {
					isSelected = true
					break
				}
			}
			dotColor := remotePresenceMutedDotColor(p)
			switch {
			case isSelected && localSnap().Ops.Connecting:
				dotColor = p.Warning
			case isSelected:
			case gw.Card != nil:
				effState, _, _ := live.Three(func() (kongproto.NodePresenceState, int64, string) { return gw.Card.EffectivePresence(now) })
				if effState() == kongproto.NodePresenceOnline {
					dotColor = p.Success
				} else {
					if effState() == kongproto.NodePresenceRestarting {
						dotColor = p.Warning
					}
				}
			default:
			}
			return dotColor
		})
		pulsing := live.Of(func() bool {
			isSelected := false
			for _, want := range []string{strings.TrimSpace(o.activeID), o.selectedID} {
				if want != "" && (strings.EqualFold(gw.ID, want) || (gw.HostID != "" && strings.EqualFold(gw.HostID, want))) {
					isSelected = true
					break
				}
			}
			pulsing := false
			switch {
			case isSelected && localSnap().Ops.Connecting:
				pulsing = true
			case isSelected:
			case gw.Card != nil:
				effState, _, _ := live.Three(func() (kongproto.NodePresenceState, int64, string) { return gw.Card.EffectivePresence(now) })
				if effState() == kongproto.NodePresenceOnline {
				} else {
					if effState() == kongproto.NodePresenceRestarting {
						pulsing = true
					}
				}
			default:
			}
			return pulsing
		})

		metaParts := live.Of(func() []string {
			isSelected := false
			for _, want := range []string{strings.TrimSpace(o.activeID), o.selectedID} {
				if want != "" && (strings.EqualFold(gw.ID, want) || (gw.HostID != "" && strings.EqualFold(gw.HostID, want))) {
					isSelected = true
					break
				}
			}
			var statusLabel string
			switch {
			case isSelected && localSnap().Ops.Connecting:
				statusLabel = tx.SidebarConnecting()
			case isSelected:
				statusLabel = remoteOfflineStatusLabel(tx, now, d.host.IngressPresence())
			case gw.Card != nil:
				effState, lastSeenMs, reason := live.Three(func() (kongproto.NodePresenceState, int64, string) { return gw.Card.EffectivePresence(now) })
				if effState() == kongproto.NodePresenceOnline {
					statusLabel = tx.SettingsTargetOnlineBadge()
				} else {
					statusLabel = remoteOfflineStatusLabel(tx, now, PresenceView{State: effState(), Reason: reason(), LastSeenMs: lastSeenMs()})
				}
			default:
				statusLabel = kit.RemotePresenceShortStatusLabel(tx, kongproto.NodePresenceUnknown)
			}
			metaParts := make([]string, 0, 2)
			if statusLabel != "" {
				metaParts = append(metaParts, statusLabel)
			}
			if isSelected {
				if conn, ok := d.host.RemoteConnSnapshot(gw.ID); ok && conn.Connected {
					if path := kit.TransportBadgeText(tx, conn.LinkPath); path != "" {
						metaParts = append(metaParts, path)
					}
				}
			}
			return metaParts
		})

		ui.Column().Key("bootstrap-host-row-"+gw.ID).Style(s.Width(s.Fill), s.Padding(10, 0), s.Gap(10), s.Align(s.Start)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
					ui.Text(hostDisplay).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.SingleLine(true))
					live.View(func() {
						if srcLabel := live.Read(func() string { return hostSourceBadgeText(tx, kongproto.HostRecord{Source: gw.Source}) }); srcLabel != "" {
							ui.Box().Style(s.Height(18), s.Padding(0, 6), s.Radius(5), s.Background(trackColor), s.BorderWidth(1), s.BorderColor(s.Palette.Text.Alpha(.09)), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
								ui.Text(srcLabel).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightMedium), s.TextColor(p.Muted), s.SingleLine(true))
							})
						}
					})
				})
				ui.Row().Style(s.Gap(5), s.Align(s.Center)).Children(func() {
					live.View(func() {
						remoteStatusDot(live.Read(func() remoteStatusDotOpts {
							return remoteStatusDotOpts{
								key: "bootstrap-status-dot-" + gw.ID, p: p, color: dotColor(), size: 7,
								pulsing: pulsing(), disableMotion: kit.MotionContextDisabled(),
							}
						}))
					})
					ui.Text(live.Of(func() string { return strings.Join(metaParts(), " · ") })).
						Style(s.FontSize(kit.FontLabel), s.FontFeatures("tnum"), s.TextColor(p.Muted), s.SingleLine(true), s.Ellipsis("…"))
				})
			})
			ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(6), s.Align(s.Center), s.NoShrink(true)).Children(func() {
				live.Show(func() bool { return isSelected && !localSnap().Ops.Connecting && !switching() }, func() {
					kit.SettingsButton("bootstrap-retry-"+gw.ID, p, tx.RemoteRetry()).
						OnClick(func() {
							kit.PlayTouchHapticSelection()
							d.host.StartMobileIngress(true)
						})
				})
				if !strings.EqualFold(gw.Source, "icloud") {
					kit.SettingsDangerButton("bootstrap-remove-"+gw.ID, p, tx.RemoteRemove()).
						OnClick(func() {
							d.ConfirmModal.ConfirmTitle = tx.RemoteRemoveConfirmTitle(hostDisplay())
							d.ConfirmModal.ConfirmDetail = tx.RemoteRemoveConfirmDetail()
							d.ConfirmModal.ConfirmLabel = tx.RemoteRemove()
							d.ConfirmModal.ConfirmAction = func() {
								_ = store.Remove(gw.ID)
								if isSelected {
									d.host.StartMobileIngress(false)
								}
								d.host.InvalidateAllWindows()
							}
							d.ConfirmModal.ConfirmOpen = true
							d.host.InvalidateAllWindows()
						})
				}
			})
		})
	})
}
