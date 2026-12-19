package devices

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/client/gateway"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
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
func (d *Controller) discoveredHostsSection(c *ui.Context, p kit.Palette, card ui.Color) {
	if !d.HasVisibleDiscoveredHostsSection() || d.showsConnectPanel() {
		return
	}
	tx := d.host.Tx(c)
	st := &d.RemoteHosts
	nearby := d.nearbyAskItems()
	if len(nearby) == 0 && st.Disc.DiscoverErr == "" && !st.Disc.DiscoverTimedOut {
		return
	}
	connect := !d.connected()

	kit.SettingsHeadingRow(c, p, tx.DevicesNearbyHeading(), func() {
		ui.Box(c).Grow(1)
		if st.Disc.DiscoverLoading {
			ui.Text(c, tx.DevicesNearbyLooking()).FontSize(11.5).TextColor(p.Muted)
		}
	}, false)

	kit.SettingsCard(c, card, func() {
		for i, item := range nearby {
			if i > 0 {
				kit.SettingsRule(c, p)
			}
			d.renderNearbyAskRow(c, p, tx, item, connect)
		}
		d.renderDiscoverError(c, p, tx)
	})
}

// renderDiscoverError says why looking for nearby devices failed, until the
// user dismisses it.
func (d *Controller) renderDiscoverError(c *ui.Context, p kit.Palette, tx locales.Messages) {
	st := &d.RemoteHosts
	msg := st.Disc.DiscoverErr
	if st.Disc.DiscoverTimedOut {
		msg = tx.DiscoverTimedOut()
	}
	if msg == "" {
		return
	}
	kit.ServerErrorRow(c, "discover-err-row", p, tx, msg, func() {
		st.Disc.DiscoverErr = ""
		st.Disc.DiscoverTimedOut = false
		d.host.InvalidateAllWindows()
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
func (d *Controller) RenderRemoteHostsSettings(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := d.host.Tx(c)
	t := c.Theme()
	_, _, _, _, _, trackColor, _, _ := kit.SettingsSurfacesFor(t)
	st := &d.RemoteHosts

	_, _, bootStore, bootGateways := d.yourDevicesRows()
	errorRows := func() {
		for idx, diag := range d.host.RemoteHostDiags() {
			kit.ServerErrorRow(c, fmt.Sprintf("remote-toml-diag-%d", idx), p, tx, diag, nil)
		}
		if st.PageErr != "" {
			kit.ServerErrorRow(c, "remote-page-err", p, tx, st.PageErr, func() {
				st.PageErr = ""
				d.host.InvalidateAllWindows()
			})
		}
	}
	switch {
	case len(bootGateways) > 0:
		kit.SettingsHeading(c, p, tx.DevicesYourDevicesHeading(), true)
		kit.SettingsCard(c, card, func() {
			d.renderMobileBootstrapGatewaysCard(c, p, trackColor, tx, bootStore, bootGateways)
			errorRows()
		})
	case d.showsConnectPanel():
		kit.SettingsCard(c, card, func() {
			ui.Column(c.Key("devices-connect-panel")).FillWidth().Padding(14, 2).Gap(14).Children(func() {
				d.renderConnectBody(c, p, connectOpts{inline: true})
			})
			errorRows()
		})
	default:
		d.renderDeviceList(c, p, card, tx, d.yourDeviceItems(tx))
		if len(d.host.RemoteHostDiags()) > 0 || st.PageErr != "" {
			kit.SettingsCardGap(c)
			kit.SettingsCard(c, card, errorRows)
		}
	}
}

func (d *Controller) renderMobileBootstrapGatewaysCard(
	c *ui.Context,
	p kit.Palette,
	trackColor ui.Color,
	tx locales.Messages,
	store *gateway.BootstrapGatewayStore,
	gateways []gateway.BootstrapGateway,
) {
	activeID, _, _, _, _ := d.host.ActiveGatewaySummary()
	selectedID := strings.TrimSpace(store.SelectedGatewayID())
	for i, gw := range gateways {
		if i > 0 {
			kit.SettingsRule(c, p)
		}
		d.renderMobileBootstrapGatewayRow(c, mobileBootstrapGatewayRowOpts{
			p:          p,
			trackColor: trackColor,
			tx:         tx,
			store:      store,
			gw:         gw,
			activeID:   activeID,
			selectedID: selectedID,
		})
	}
}

type mobileBootstrapGatewayRowOpts struct {
	p          kit.Palette
	trackColor ui.Color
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

func (d *Controller) renderMobileBootstrapGatewayRow(c *ui.Context, o mobileBootstrapGatewayRowOpts) {
	p, trackColor, tx, store, gw := o.p, o.trackColor, o.tx, o.store, o.gw
	t := c.Theme()
	hostDisplay := mobileBootstrapGatewayDisplayName(gw, tx)
	isSelected := false
	for _, want := range []string{strings.TrimSpace(o.activeID), o.selectedID} {
		if want != "" && (strings.EqualFold(gw.ID, want) || (gw.HostID != "" && strings.EqualFold(gw.HostID, want))) {
			isSelected = true
			break
		}
	}

	now := time.Now()
	localSnap := d.host.LocalServerSnapshot()
	_, switching, _ := d.host.IngressSwitchState()
	dotColor := remotePresenceMutedDotColor(p)
	pulsing := false
	var statusLabel string
	switch {
	case isSelected && localSnap.Ops.Connecting:
		dotColor = p.Warning
		pulsing = true
		statusLabel = tx.SidebarConnecting()
	case isSelected:
		statusLabel = remoteOfflineStatusLabel(tx, now, d.host.IngressPresence())
	case gw.Card != nil:
		effState, lastSeenMs, reason := gw.Card.EffectivePresence(now)
		if effState == kongproto.NodePresenceOnline {
			dotColor = p.Success
			statusLabel = tx.SettingsTargetOnlineBadge()
		} else {
			if effState == kongproto.NodePresenceRestarting {
				dotColor = p.Warning
				pulsing = true
			}
			statusLabel = remoteOfflineStatusLabel(tx, now, PresenceView{State: effState, Reason: reason, LastSeenMs: lastSeenMs})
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

	ui.Column(c.Key("bootstrap-host-row-"+gw.ID)).FillWidth().Padding(10, 0).Gap(10).AlignItems(ui.Start).Children(func() {
		ui.Column(c).FillWidth().MinWidth(0).Gap(2).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, hostDisplay).FontSize(13).FontWeight(600).TextColor(p.Text).SingleLine()
				if isSelected {
					ui.Box(c).Height(18).Padding(0, 6).Radius(5).Background(p.Accent.Alpha(.16)).Center().Shrink(0).Children(func() {
						ui.Text(c, tx.RemoteHostCurrentNodeBadge()).FontSize(10.5).FontWeight(600).TextColor(p.Accent).SingleLine()
					})
				}
				if srcLabel := hostSourceBadgeText(tx, kongproto.HostRecord{Source: gw.Source}); srcLabel != "" {
					ui.Box(c).Height(18).Padding(0, 6).Radius(5).Background(trackColor).Border(1, t.Text.Alpha(.09)).Center().Children(func() {
						ui.Text(c, srcLabel).FontSize(10.5).FontWeight(500).TextColor(p.Muted).SingleLine()
					})
				}
			})
			ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
				remoteStatusDot(c, remoteStatusDotOpts{
					key: "bootstrap-status-dot-" + gw.ID, p: p, color: dotColor, size: 7,
					pulsing: pulsing, disableMotion: d.host.MotionDisabled(c),
				})
				ui.Text(c, strings.Join(metaParts, " · ")).
					FontSize(11.5).FontFeatures("tnum").TextColor(p.Muted).SingleLine().Ellipsis("…")
			})
		})
		ui.Row(c).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
			if !isSelected {
				kit.SettingsButton(c, "bootstrap-switch-"+gw.ID, p, tx.GatewayIngressSwitch()).
					Disabled(switching).
					OnClick(func() {
						d.host.TouchHapticSelection(c)
						d.host.SwitchIngressGatewayAsync(gw.ID)
					})
			} else if !localSnap.Ops.Connecting && !switching {
				kit.SettingsButton(c, "bootstrap-retry-"+gw.ID, p, tx.RemoteRetry()).
					OnClick(func() {
						d.host.TouchHapticSelection(c)
						d.host.StartMobileIngress(true)
					})
			}
			if !strings.EqualFold(gw.Source, "icloud") {
				kit.SettingsDangerButton(c, "bootstrap-remove-"+gw.ID, p, tx.RemoteRemove()).
					OnClick(func() {
						d.ConfirmModal.ConfirmTitle = tx.RemoteRemoveConfirmTitle(hostDisplay)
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
}
