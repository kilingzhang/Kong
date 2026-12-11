package devices

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
)

func pairedDeviceCount(paired []kongproto.PairedClientSummary) int {
	count := 0
	for _, credential := range paired {
		if credential.IsSharedICloud() {
			count += len(credential.ConnectedDevices)
		} else {
			count++
		}
	}
	return count
}

func (d *Controller) pairedDeviceLabel(tx locales.Messages, label, platform string) string {
	label = strings.TrimSpace(label)
	isMobile := platform == "ios" || platform == "android" || strings.EqualFold(label, "Kong Mobile")
	hostID := ""
	for _, prefix := range []string{"kongd-peer:", "paired:", "icloud:"} {
		if strings.HasPrefix(strings.ToLower(label), prefix) {
			hostID = strings.TrimSpace(label[len(prefix):])
			break
		}
	}
	if hostID != "" {
		for _, node := range d.host.MeshNodesSnapshot() {
			if strings.EqualFold(strings.TrimSpace(node.HostID), hostID) || strings.EqualFold(strings.TrimSpace(node.ID), hostID) {
				if label := meshNodeSummaryDisplayLabel(node); label != "" {
					return label
				}
			}
		}
		for _, host := range d.host.RemoteHostsSnapshot() {
			if strings.EqualFold(strings.TrimSpace(host.HostID), hostID) || strings.EqualFold(strings.TrimSpace(host.ID), hostID) {
				if label := kit.HostRecordDisplayLabel(host); label != "" {
					return label
				}
			}
		}
		if resolved := kit.FirstDisplayHostLabel(d.host.ServerLabel(hostID)); resolved != "" &&
			!strings.EqualFold(resolved, tx.DevicesPairedUnnamed()) {
			return resolved
		}
		label = ""
	}
	label = kit.DisplayHostLabel(label)
	if label != "" && !kongproto.IsGenericPairedClientLabel(label) {
		return label
	}
	if isMobile {
		return tx.DevicesPairedUnnamedMobile()
	}
	return tx.DevicesPairedUnnamed()
}

func meshNodeSummaryDisplayLabel(node kongrpc.MeshNodeSummary) string {
	values := []string{node.Label}
	if node.Capabilities != nil {
		values = append(values, node.Capabilities.Hostname)
	}
	if node.NodeCard != nil {
		values = append(values, node.NodeCard.Label, node.NodeCard.Capabilities.Hostname)
	}
	return kit.FirstDisplayHostLabel(values...)
}

func pairedDeviceSubtitle(tx locales.Messages, device kongproto.PairedClientSummary) string {
	source := tx.DevicesPairedSourceManual()
	if strings.TrimSpace(device.ICloudPeerID) != "" || strings.EqualFold(strings.TrimSpace(device.Kind), "icloud") {
		source = tx.DevicesPairedSourceICloud()
	} else if strings.EqualFold(strings.TrimSpace(device.Kind), "tailscale") {
		source = "Tailscale"
	} else if device.AutoPaired {
		source = tx.DevicesPairedSourceAuto()
	}
	switch {
	case !device.LastSeenAt.IsZero():
		return source + " · " + tx.DevicesPairedLastUsedFmt(device.LastSeenAt.Local().Format("2006-01-02 15:04"))
	case !device.CreatedAt.IsZero():
		return source + " · " + tx.DevicesPairedAddedFmt(device.CreatedAt.Local().Format("2006-01-02 15:04"))
	default:
		return source
	}
}

func (d *Controller) nodePairedDevicesSubpage(c *ui.Context, p kit.Palette, card ui.Color, m deviceNodeView) {
	tx := d.host.Tx(c)
	kit.SettingsCard(c, card, func() {
		count := 0
		separator := func() {
			if count > 0 {
				kit.SettingsRule(c, p)
			}
			count++
		}
		for _, device := range m.pairView.pairedClients {
			if device.IsSharedICloud() {
				for _, connected := range device.ConnectedDevices {
					separator()
					label := d.pairedDeviceLabel(tx, connected.Label, connected.Platform)
					kit.SettingsRow(c, p, label, tx.DevicesPairedSourceICloud(), nil)
				}
				continue
			}
			separator()
			label := d.pairedDeviceLabel(tx, device.Label, "")
			title := label
			if device.ID == m.pairView.selfPairedID {
				title += " · " + tx.SettingsRemoteThisDeviceBadge()
			}
			revoke := func() { m.pairView.onRevokePaired(device.ID) }
			kit.SettingsRow(c, p, title, pairedDeviceSubtitle(tx, device), func() {
				d.renderPairedDeviceControls(c, p, m, device, func() {
					if m.isIngress {
						d.ConfirmServerAction(tx.ServerRevoke()+" · "+label, tx.ServerRevokeConfirmDetail(label), tx.ServerRevoke(), revoke)
						return
					}
					revoke()
				})
			})
		}
		if count == 0 {
			kit.SettingsRow(c, p, tx.DevicesPairedEmpty(), "", nil)
		}
		if m.lastErr != "" && m.lastErrScope == kit.ServerErrScopeServer {
			kit.SettingsRule(c, p)
			kit.ServerErrorRow(c, "server-error-paired-"+m.serverID, p, tx, m.lastErr, m.clearErr)
		}
	})
}

func (d *Controller) renderPairedDeviceControls(c *ui.Context, p kit.Palette, m deviceNodeView, credential kongproto.PairedClientSummary, onRevoke func()) {
	tx := d.host.Tx(c)
	key := m.serverID + "-" + credential.ID
	// Grants belong to the computer that shares its desktop. A paired device
	// must not be able to restore a grant the owner turned off, so the three
	// switches appear only in the local UI on that computer.
	localOwner := m.isIngress && m.isLocalUnix
	showViewControl := localOwner && d.host.TargetSupportsRemoteDesktop(m.serverID)
	showExec := localOwner && m.pairView.onSetRemoteExec != nil
	ui.Row(c).Gap(10).AlignItems(ui.Center).Shrink(0).Children(func() {
		if showViewControl || showExec {
			view, control := credential.HostScreenView, credential.HostDesktopControl
			ui.Column(c).Gap(4).Children(func() {
				if showViewControl {
					ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, tx.RemoteHostAllowView()).FontSize(11.5).TextColor(p.Muted)
						kit.SettingsSwitchKeyed(c.Key("node-paired-view-"+key), &view).
							Disabled(m.disabled).OnChange(func() {
							m.pairView.onSetDevicePerms(credential.ID, view, control && view)
						})
					})
					ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, tx.RemoteHostAllowControl()).FontSize(11.5).TextColor(p.Muted)
						kit.SettingsSwitchKeyed(c.Key("node-paired-ctrl-"+key), &control).
							Disabled(m.disabled).OnChange(func() {
							m.pairView.onSetDevicePerms(credential.ID, view || control, control)
						})
					})
				}
				if showExec {
					exec := credential.RemoteExec
					ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, tx.DevicesPairedAllowExec()).FontSize(11.5).TextColor(p.Muted)
						kit.SettingsSwitchKeyed(c.Key("node-paired-exec-"+key), &exec).
							Disabled(m.disabled).OnChange(func() {
							m.pairView.onSetRemoteExec(credential.ID, exec)
						})
					})
				}
			})
		}
		kit.SettingsDangerButton(c, "server-revoke-paired-"+key, p, tx.ServerRevoke()).
			Disabled(m.disabled).OnClick(onRevoke)
	})
}
