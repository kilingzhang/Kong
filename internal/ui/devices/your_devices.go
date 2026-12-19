package devices

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
)

// deviceEntries indexes the user's devices by key, removed ones included.
func (d *Controller) deviceEntries() map[string]kongproto.DeviceEntry {
	list := d.host.Devices()
	out := make(map[string]kongproto.DeviceEntry, len(list.Devices))
	for _, e := range list.Devices {
		out[e.Key] = e
	}
	return out
}

// selfRemoved reports whether another device removed this one from the
// user's devices.
func (d *Controller) selfRemoved() bool {
	list := d.host.Devices()
	if list.Self == "" {
		return false
	}
	for _, e := range list.Devices {
		if e.Key == list.Self {
			return e.Removed
		}
	}
	return false
}

// hostRecordForServer returns the saved computer a settings target names.
func (d *Controller) hostRecordForServer(serverID string) (kongproto.HostRecord, bool) {
	sid := strings.TrimSpace(serverID)
	for _, rec := range d.host.RemoteHostsSnapshot() {
		if strings.EqualFold(rec.ID, sid) || (rec.HostID != "" && strings.EqualFold(rec.HostID, sid)) {
			return rec, true
		}
	}
	return kongproto.HostRecord{}, false
}

// listOnlyDevices returns the user's devices that have no saved computer
// here, such as phones, which other devices reach but do not dial.
func (d *Controller) listOnlyDevices(records []kongproto.HostRecord) []kongproto.DeviceEntry {
	list := d.host.Devices()
	saved := make(map[string]bool, len(records))
	for _, rec := range records {
		if key := kongproto.NodeCardFromHostRecord(rec).DeviceKey(); key != "" {
			saved[key] = true
		}
	}
	var out []kongproto.DeviceEntry
	for _, e := range list.Devices {
		if e.Removed || e.Key == list.Self || saved[e.Key] {
			continue
		}
		out = append(out, e)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out
}

// addedViaText is the one line on how a device came into the user's devices.
func addedViaText(tx locales.Messages, e kongproto.DeviceEntry) string {
	switch e.AddedVia {
	case kongproto.DeviceAddedICloud:
		return tx.DevicesAddedViaICloud()
	case kongproto.DeviceAddedTailscale:
		return tx.DevicesAddedViaTailscale()
	case kongproto.DeviceAddedSSH:
		return tx.DevicesAddedViaSSH()
	case kongproto.DeviceAddedUpgrade:
		return tx.DevicesAddedViaUpgrade()
	case kongproto.DeviceAddedNearby:
		if e.StateAtMs > 1 {
			return tx.DevicesAddedViaNearbyOn(time.UnixMilli(e.StateAtMs).Local().Format("2006-01-02"))
		}
		return tx.DevicesAddedViaNearby()
	case kongproto.DeviceAddedLink:
		if e.StateAtMs > 1 {
			return tx.DevicesAddedViaLinkOn(time.UnixMilli(e.StateAtMs).Local().Format("2006-01-02"))
		}
		return tx.DevicesAddedViaLink()
	}
	return ""
}

// deviceKindText names a device's kind for a row without a saved computer.
func deviceKindText(tx locales.Messages, kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "darwin", "macos", "mac":
		return "Mac"
	case "windows":
		return "Windows"
	case "linux":
		return "Linux"
	case "ios", "iphone":
		return "iPhone"
	case "ipad", "ipados":
		return "iPad"
	case "android":
		return "Android"
	}
	return tx.DevicesUnnamed()
}

// ConfirmRemoveDevice asks before removing a device from the user's
// devices. Every one of them stops reaching it, and it stops reaching them.
func (d *Controller) ConfirmRemoveDevice(name, key string) {
	tx := d.host.Msg()
	name = kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), name)
	d.ConfirmModal.ConfirmTitle = tx.DevicesRemoveConfirmTitle(name)
	d.ConfirmModal.ConfirmDetail = tx.DevicesRemoveConfirmDetail(name)
	d.ConfirmModal.ConfirmLabel = tx.DevicesRemove()
	d.ConfirmModal.ConfirmAction = func() { d.removeDevice(key) }
	d.ConfirmModal.ConfirmOpen = true
	d.host.InvalidateAllWindows()
}

func (d *Controller) removeDevice(key string) {
	d.host.RunServerOperation(func(ctx context.Context, client *kongrpc.Client) error {
		_, err := client.DevicesRemove(ctx, key)
		mygo.RunOnMain(func() {
			if err != nil {
				d.host.QueueErrorToast(err)
				return
			}
			if rec, ok := d.recordForDeviceKey(key); ok && kit.NormalizeServerID(d.host.EffectiveSettingsTarget()) == kit.NormalizeServerID(rec.ID) {
				d.host.OpenDeviceSettingsForHost(localServerID, "devices")
			}
			d.host.RefreshDevicesAsync()
			d.host.InvalidateAllWindows()
		})
		return nil
	})
}

func (d *Controller) recordForDeviceKey(key string) (kongproto.HostRecord, bool) {
	for _, rec := range d.host.RemoteHostsSnapshot() {
		if kongproto.NodeCardFromHostRecord(rec).DeviceKey() == key {
			return rec, true
		}
	}
	return kongproto.HostRecord{}, false
}

// confirmRemoveRecord removes a saved computer: from the user's devices
// when it is one, or only its saved address when it has no device key yet,
// such as a computer reached over SSH before Kong runs there.
func (d *Controller) confirmRemoveRecord(rec kongproto.HostRecord, name string) {
	if key := kongproto.NodeCardFromHostRecord(rec).DeviceKey(); key != "" {
		d.ConfirmRemoveDevice(name, key)
		return
	}
	tx := d.host.Msg()
	d.ConfirmModal.ConfirmTitle = tx.RemoteRemoveConfirmTitle(name)
	d.ConfirmModal.ConfirmDetail = tx.RemoteRemoveConfirmDetail()
	d.ConfirmModal.ConfirmLabel = tx.RemoteRemove()
	d.ConfirmModal.ConfirmAction = func() { d.host.RemoveRemoteHostAsync(rec) }
	d.ConfirmModal.ConfirmOpen = true
	d.host.InvalidateAllWindows()
}

// renderRemovedBanner tells the person at a removed device what happened
// and how to come back (docs/specs/devices.md 2.4).
func (d *Controller) renderRemovedBanner(c *ui.Context, p kit.Palette, card ui.Color) {
	if !d.selfRemoved() {
		return
	}
	tx := d.host.Tx(c)
	kit.SettingsCard(c, card, func() {
		ui.Row(c.Key("devices-removed-banner")).FillWidth().Padding(12, 0).Gap(10).AlignItems(ui.Center).Children(func() {
			kit.StatusErrorIcon.StandardView(c, p.Warning)
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, tx.DevicesRemovedTitle()).FontSize(13).FontWeight(600).TextColor(p.Text)
				ui.Text(c, tx.DevicesRemovedDetail()).FontSize(11.5).TextColor(p.Muted)
			})
			kit.SettingsPrimaryButton(c, "devices-removed-connect", p, tx.DevicesConnect()).
				OnClick(func() { d.OpenAddDevice("") })
		})
	})
	kit.SettingsCardGap(c)
}

// renderDeviceMembershipCard is the part of a device's page about it being
// one of the user's devices: how it was added, its connection, and Remove.
func (d *Controller) renderDeviceMembershipCard(c *ui.Context, p kit.Palette, card ui.Color, tx locales.Messages, m deviceNodeView) {
	rec, ok := d.hostRecordForServer(m.serverID)
	if !ok {
		return
	}
	key := kongproto.NodeCardFromHostRecord(rec).DeviceKey()
	entry, listed := d.deviceEntries()[key]
	name := kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), kit.HostRecordDisplayLabel(rec), m.heading)
	kit.SettingsCardGap(c)
	kit.SettingsCard(c, card, func() {
		if listed && !entry.Removed {
			if how := addedViaText(tx, entry); how != "" {
				kit.SettingsRow(c, p, tx.DevicesYourDevice(), how, nil)
				kit.SettingsRule(c, p)
			}
		}
		kit.SettingsDrillRow(c, "device-connection-"+rec.ID, p, tx.ConnMonitorButton(), tx.ConnMonitorOpenTooltip(), "", func() {
			d.OpenConnectionsMonitorInSettings(rec.ID)
		})
		kit.SettingsRule(c, p)
		removeLabel := tx.DevicesRemoveFromYourDevices()
		if key == "" {
			removeLabel = tx.RemoteRemove()
		}
		kit.SettingsRow(c, p, removeLabel, "", func() {
			kit.SettingsDangerButton(c, "device-remove-"+rec.ID, p, tx.DevicesRemove()).
				OnClick(func() { d.confirmRemoveRecord(rec, name) })
		})
	})
}

// renderListOnlyDeviceRow is a device of the user's devices that this one
// has no saved computer for, such as a phone: its kind, how it was added,
// and Remove.
func (d *Controller) renderListOnlyDeviceRow(c *ui.Context, p kit.Palette, e kongproto.DeviceEntry) {
	tx := d.host.Tx(c)
	name := kit.FirstDisplayHostLabelOr(deviceKindText(tx, e.Kind), e.Name)
	parts := []string{deviceKindText(tx, e.Kind)}
	if how := addedViaText(tx, e); how != "" {
		parts = append(parts, how)
	}
	detail := strings.Join(parts, " · ")
	remove := func() { d.ConfirmRemoveDevice(name, e.Key) }
	if !d.host.IsDesktopPlatform() {
		// The same shape as the phone's computer rows: a dot's width of
		// indent (nothing dials this device, so it has no link state), the
		// name, and what it is on the right.
		ui.Row(c.Key("device-row-"+e.Key)).FillWidth().MinWidth(0).MinHeight(58).AlignItems(ui.Center).Gap(6).Children(func() {
			ui.Row(c).Grow(1).MinWidth(0).Padding(9, 4, 9, 0).Gap(7).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(7, 7).Shrink(0)
				ui.Text(c, name).FontSize(14.5).FontWeight(600).TextColor(p.Text).SingleLine().Shrink(0)
				ui.Spacer(c)
				// The name already says what it is on a narrow screen.
				ui.Text(c, addedViaText(tx, e)).FontSize(12).TextColor(p.Muted).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
			})
			kit.SettingsButton(c, "device-remove-"+e.Key, p, tx.DevicesRemove()).OnClick(remove)
		})
		return
	}
	ui.Row(c.Key("device-row-"+e.Key)).FillWidth().Padding(10, 0).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, name).FontSize(13).FontWeight(600).TextColor(p.Text).SingleLine().Ellipsis("…")
			ui.Text(c, detail).FontSize(11.5).TextColor(p.Muted).SingleLine().Ellipsis("…")
		})
		kit.SettingsButton(c, "device-remove-"+e.Key, p, tx.DevicesRemove()).
			Tooltip(tx.DevicesRemoveFromYourDevices()).
			OnClick(remove)
	})
}
