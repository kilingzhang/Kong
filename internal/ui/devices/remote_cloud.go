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
// yet the user's devices (docs/specs/devices.md 3.1). A device whose
// account vouches for it comes back with Add Back; any other is added with a
// code: this device shows one when it has devices of its own, or joins the
// other's when it has none.
func (d *Controller) discoveredHostsSection(c *ui.Context, p kit.Palette, card ui.Color) {
	if !d.HasVisibleDiscoveredHostsSection() {
		return
	}
	tx := d.host.Tx(c)
	t := c.Theme()
	_, _, _, _, _, trackColor, _, _ := kit.SettingsSurfacesFor(t)
	st := &d.RemoteHosts
	nearby := d.nearbyDevices()
	if len(nearby) == 0 && !st.Disc.DiscoverLoading && st.Disc.DiscoverErr == "" && !st.Disc.DiscoverTimedOut {
		return
	}
	adds := d.hasOtherDevices()

	kit.SettingsHeadingRow(c, p, tx.DevicesNearbyHeading(), func() {
		ui.Box(c).Grow(1)
		scanLabel := tx.DiscoverRefresh()
		if st.Disc.DiscoverLoading {
			scanLabel = tx.DiscoverScanning()
		}
		kit.SettingsButton(c, "discover-scan-btn", p, scanLabel).
			MinHeight(kit.WorkspaceControlSize(c, 28)).
			Disabled(st.Disc.DiscoverLoading || d.host.RemoteHostStore() == nil).
			OnClick(d.DiscoverRemoteHostsAsync)
	}, false)

	kit.SettingsCard(c, card, func() {
		if len(nearby) == 0 {
			ui.Row(c).FillWidth().Padding(10, 0).Children(func() {
				ui.Text(c, tx.DiscoverScanning()).FontSize(12).TextColor(p.Muted)
			})
		}
		for i, item := range nearby {
			cur := item
			if i > 0 {
				kit.SettingsRule(c, p)
			}
			key := cur.LinkCard().DeviceKey()
			name := kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), cur.Label)
			ui.Row(c.Key("discovered-row-"+key)).FillWidth().Padding(9, 0).Gap(10).AlignItems(ui.Center).Children(func() {
				ui.Row(c).Grow(1).MinWidth(0).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, name).FontSize(13).FontWeight(600).TextColor(p.Text).SingleLine().Ellipsis("…")
					if badge := discoverySourceBadgeText(tx, cur.Source); badge != "" {
						ui.Box(c).Height(18).Padding(0, 6).Radius(5).Background(trackColor).Border(1, t.Text.Alpha(.09)).Center().Shrink(0).Children(func() {
							ui.Text(c, badge).FontSize(10.5).FontWeight(500).TextColor(p.Muted).SingleLine()
						})
					}
				})
				switch {
				case cur.Vouched && d.host.IsDesktopPlatform():
					kit.SettingsPrimaryButton(c, "discover-add-back-"+key, p, tx.DevicesNearbyAddBack()).
						MinHeight(kit.WorkspaceControlSize(c, 28)).
						OnClick(func() { d.AddBack(cur) })
				case adds && d.host.IsDesktopPlatform():
					kit.SettingsPrimaryButton(c, "discover-add-"+key, p, tx.DevicesNearbyAdd()).
						MinHeight(kit.WorkspaceControlSize(c, 28)).
						OnClick(func() { d.OpenAddDevice(name) })
				default:
					kit.SettingsPrimaryButton(c, "discover-join-"+key, p, tx.DevicesNearbyJoin()).
						MinHeight(kit.WorkspaceControlSize(c, 28)).
						OnClick(func() { d.OpenJoin(cur) })
				}
			})
		}
		if errMsg := func() string {
			if st.Disc.DiscoverTimedOut {
				return tx.DiscoverTimedOut()
			}
			return st.Disc.DiscoverErr
		}(); errMsg != "" {
			kit.ServerErrorRow(c, "discover-err-row", p, tx, errMsg, func() {
				st.Disc.DiscoverErr = ""
				st.Disc.DiscoverTimedOut = false
				d.host.InvalidateAllWindows()
			})
		}
	})
}

// RenderRemoteHostsSettings renders Your devices: every one of the user's
// devices with its status, and the saved computers reached over SSH.
func (d *Controller) RenderRemoteHostsSettings(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := d.host.Tx(c)
	t := c.Theme()
	_, _, _, _, _, trackColor, _, _ := kit.SettingsSurfacesFor(t)
	st := &d.RemoteHosts

	hosts := d.memberHostRecords()
	listOnly := d.listOnlyDevices(d.host.RemoteHostsSnapshot())
	diags := d.host.RemoteHostDiags()

	var bootGateways []gateway.BootstrapGateway
	var bootStore *gateway.BootstrapGatewayStore
	if !d.host.IsDesktopPlatform() && len(hosts) == 0 && d.host.RemoteHostStore() == nil {
		bootStore = d.host.BootstrapStore()
		if bootStore != nil {
			bootGateways = bootStore.List()
		}
	}
	hostCount := len(hosts) + len(listOnly)
	if len(bootGateways) > 0 {
		hostCount = len(bootGateways)
	}

	d.renderRemoteHostsHeaderAndActions(c, p, tx, hostCount)
	kit.SettingsCard(c, card, func() {
		switch {
		case len(bootGateways) > 0:
			d.renderMobileBootstrapGatewaysCard(c, p, trackColor, tx, bootStore, bootGateways)
		case hostCount == 0:
			d.renderRemoteHostsEmptyCard(c, p, tx)
		default:
			for i, rec := range hosts {
				if i > 0 {
					kit.SettingsRule(c, p)
				}
				d.renderRemoteHostRow(c, p, card, trackColor, rec)
			}
			for i, e := range listOnly {
				if i > 0 || len(hosts) > 0 {
					kit.SettingsRule(c, p)
				}
				d.renderListOnlyDeviceRow(c, p, e)
			}
		}
		for idx, diag := range diags {
			kit.ServerErrorRow(c, fmt.Sprintf("remote-toml-diag-%d", idx), p, tx, diag, nil)
		}
		if st.PageErr != "" {
			kit.ServerErrorRow(c, "remote-page-err", p, tx, st.PageErr, func() {
				st.PageErr = ""
				d.host.InvalidateAllWindows()
			})
		}
	})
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
