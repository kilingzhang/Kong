package devices

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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
	tx := d.host.Tx()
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
			if rec, ok := d.recordForDeviceKey(key); ok {
				d.leaveRemovedDevicePage(rec.ID)
			}
			d.leaveRemovedDevicePage(deviceKeyPagePrefx + key)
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
	tx := d.host.Tx()
	d.ConfirmModal.ConfirmTitle = tx.RemoteRemoveConfirmTitle(name)
	d.ConfirmModal.ConfirmDetail = tx.RemoteRemoveConfirmDetail()
	d.ConfirmModal.ConfirmLabel = tx.RemoteRemove()
	d.ConfirmModal.ConfirmAction = func() {
		d.leaveRemovedDevicePage(rec.ID)
		d.host.RemoveRemoteHostAsync(rec)
	}
	d.ConfirmModal.ConfirmOpen = true
	d.host.InvalidateAllWindows()
}

// renderRemovedBanner tells the person at a removed device what happened
// and how to come back (docs/specs/devices.md 2.4).
func (d *Controller) renderRemovedBanner(p kit.Palette, card s.Color) {
	live.Show(func() bool { return d.selfRemoved() }, func() {
		tx := d.host.Tx()
		kit.SettingsCard(card, func() {
			ui.Row().Key("devices-removed-banner").Style(s.Width(s.Fill), s.Padding(12, 0), s.Gap(10), s.Align(s.Center)).Children(func() {
				kit.StatusErrorIcon.StandardView(p.Warning)
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
					ui.Text(tx.DevicesRemovedTitle()).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text))
					ui.Text(tx.DevicesRemovedDetail()).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted))
				})
				kit.SettingsPrimaryButton("devices-removed-connect", p, tx.DevicesConnect()).
					OnClick(func() { d.OpenAddDevice("") })
			})
		})
		kit.SettingsCardGap()
	})
}

// leaveRemovedDevicePage goes back to Your devices when the page shown is
// of a device that was just removed.
func (d *Controller) leaveRemovedDevicePage(id string) {
	if cur, _, ok := parseDeviceSubpage(d.host.SettingsSubpage()); ok && cur == id {
		d.host.NavigateSettingsSubpage("")
	}
}
