package devices

import (
	"context"
	"time"

	"kong/internal/kongproto"
)

// AddBack adds a removed device the user's account vouches for, without
// asking.
func (d *Controller) AddBack(item kongproto.DiscoveredHost) {
	key := item.LinkCard().DeviceKey()
	if key == "" || !d.host.HasControlBackendFor(localServerID) {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out kongproto.DevicesChangeOutput
		err := d.host.CallServerNode(ctx, localServerID, kongproto.DevicesAddMethod, kongproto.DevicesAddInput{Device: key}, &out)
		d.host.RunHubUIUpdate(func() {
			if err != nil {
				d.SetDiscoverError(err)
				d.host.InvalidateAllWindows()
				return
			}
			d.removeDiscoveredHost(item)
			d.host.RefreshDevicesAsync()
			d.host.SyncRemoteHostsFromLocalServer()
		})
	}()
}

// nearbyDevices returns the devices found nearby that are not yet the
// user's devices. Phones are left out: nothing asks a phone. A device that
// was itself removed has no devices until it is added again, so the ones
// in its list are nearby too.
func (d *Controller) nearbyDevices() []kongproto.DiscoveredHost {
	list := d.host.Devices()
	members := make(map[string]bool, len(list.Devices))
	if !d.selfRemoved() {
		for _, e := range list.Devices {
			if !e.Removed {
				members[e.Key] = true
			}
		}
	}
	var out []kongproto.DiscoveredHost
	for _, item := range d.RemoteHosts.Disc.Discovered {
		card := item.LinkCard()
		key := card.DeviceKey()
		if key == "" || members[key] || key == list.Self || kongproto.IsPhoneDeviceKind(card.Platform) {
			continue
		}
		out = append(out, item)
	}
	return out
}

// hasOtherDevices reports whether this device's list holds another device:
// a device without one connects, a device with one adds.
func (d *Controller) hasOtherDevices() bool {
	list := d.host.Devices()
	for _, e := range list.Devices {
		if !e.Removed && e.Key != list.Self {
			return true
		}
	}
	return false
}
