package kongproto

import (
	"sort"
	"strings"
)

// How a device came into the user's devices list. See docs/specs/devices.md.
const (
	DeviceAddedSelf      = "self"
	DeviceAddedICloud    = "icloud"
	DeviceAddedTailscale = "tailscale"
	DeviceAddedCode      = "code"
	DeviceAddedSSH       = "ssh"
	DeviceAddedUpgrade   = "upgrade"
)

// Devices list methods and events.
const (
	DevicesListMethod    = "devices.list"
	DevicesSyncMethod    = "devices.sync"
	DevicesRemoveMethod  = "devices.remove"
	DevicesRenameMethod  = "devices.rename"
	DevicesChangedEvent  = "devices_changed"
	ErrCodeNotInDevices  = "not_in_devices"
	DeviceNameMaxRunes   = 128
	devicesListMaxLength = 4096
)

// DeviceEntry is one device of the user's devices list, as every one of the
// user's devices keeps it. Two copies of an entry merge field group by field
// group: the state (added or removed) by StateAtMs, the name and kind by
// InfoAtMs. The newest change of each group wins, so a rename made on a
// device that missed a removal does not bring the device back.
type DeviceEntry struct {
	// Key is the device key: the Ed25519 key that is the device's Iroh
	// endpoint ID, lower-case hex.
	Key string `json:"key"`

	Name     string `json:"name,omitempty"`
	Kind     string `json:"kind,omitempty"`
	InfoAtMs int64  `json:"info_at_ms,omitempty"`

	Removed   bool   `json:"removed,omitempty"`
	AddedVia  string `json:"added_via,omitempty"`
	StateAtMs int64  `json:"state_at_ms"`
	// ChangedBy is the key of the device that made the state change.
	ChangedBy string `json:"changed_by,omitempty"`
}

// Normalized returns e with its key lower-cased and its text trimmed.
func (e DeviceEntry) Normalized() DeviceEntry {
	e.Key = strings.ToLower(strings.TrimSpace(e.Key))
	e.Name = TruncateDeviceName(e.Name)
	e.Kind = strings.ToLower(strings.TrimSpace(e.Kind))
	e.AddedVia = strings.ToLower(strings.TrimSpace(e.AddedVia))
	e.ChangedBy = strings.ToLower(strings.TrimSpace(e.ChangedBy))
	if e.Removed {
		e.AddedVia = ""
	}
	return e
}

// Valid reports whether e names a device by a well-formed key.
func (e DeviceEntry) Valid() bool {
	return IsIrohEndpointID(strings.ToLower(strings.TrimSpace(e.Key)))
}

// TruncateDeviceName trims a device name and limits it to DeviceNameMaxRunes.
func TruncateDeviceName(name string) string {
	name = strings.TrimSpace(name)
	if r := []rune(name); len(r) > DeviceNameMaxRunes {
		name = strings.TrimSpace(string(r[:DeviceNameMaxRunes]))
	}
	return name
}

// stateWins reports whether a's state change wins over b's. On equal times
// a removal wins, and then the larger device key that made the change, so
// every device reaches the same result in any order.
func stateWins(a, b DeviceEntry) bool {
	if a.StateAtMs != b.StateAtMs {
		return a.StateAtMs > b.StateAtMs
	}
	if a.Removed != b.Removed {
		return a.Removed
	}
	if a.ChangedBy != b.ChangedBy {
		return a.ChangedBy > b.ChangedBy
	}
	return a.AddedVia > b.AddedVia
}

// infoWins reports whether a's name and kind win over b's.
func infoWins(a, b DeviceEntry) bool {
	if a.InfoAtMs != b.InfoAtMs {
		return a.InfoAtMs > b.InfoAtMs
	}
	if a.Name != b.Name {
		return a.Name > b.Name
	}
	return a.Kind > b.Kind
}

// MergeDeviceEntry merges two copies of one device's entry. It is
// commutative, associative, and idempotent.
func MergeDeviceEntry(a, b DeviceEntry) DeviceEntry {
	a, b = a.Normalized(), b.Normalized()
	out := a
	if stateWins(b, a) {
		out.Removed, out.AddedVia, out.StateAtMs, out.ChangedBy = b.Removed, b.AddedVia, b.StateAtMs, b.ChangedBy
	}
	if infoWins(b, a) {
		out.Name, out.Kind, out.InfoAtMs = b.Name, b.Kind, b.InfoAtMs
	}
	return out
}

// MergeDeviceLists merges incoming into current, keyed by device key, and
// returns the merged list sorted by key and the entries that changed. Invalid
// entries are dropped.
func MergeDeviceLists(current, incoming []DeviceEntry) (merged []DeviceEntry, changed []DeviceEntry) {
	byKey := make(map[string]DeviceEntry, len(current)+len(incoming))
	for _, e := range current {
		if !e.Valid() {
			continue
		}
		e = e.Normalized()
		if prev, ok := byKey[e.Key]; ok {
			e = MergeDeviceEntry(prev, e)
		}
		byKey[e.Key] = e
	}
	for i, e := range incoming {
		if i >= devicesListMaxLength {
			break
		}
		if !e.Valid() {
			continue
		}
		e = e.Normalized()
		prev, ok := byKey[e.Key]
		next := e
		if ok {
			next = MergeDeviceEntry(prev, e)
		}
		if !ok || next != prev {
			byKey[e.Key] = next
			changed = append(changed, next)
		}
	}
	merged = make([]DeviceEntry, 0, len(byKey))
	for _, e := range byKey {
		merged = append(merged, e)
	}
	sort.Slice(merged, func(i, j int) bool { return merged[i].Key < merged[j].Key })
	sort.Slice(changed, func(i, j int) bool { return changed[i].Key < changed[j].Key })
	return merged, changed
}

// DevicesListOutput is this device's copy of the user's devices list.
type DevicesListOutput struct {
	// Self is this device's key.
	Self    string        `json:"self"`
	Devices []DeviceEntry `json:"devices"`
}

// DevicesSyncInput carries a device's copy of the list to another device.
// The reply is the receiver's list after the merge.
type DevicesSyncInput struct {
	Devices []DeviceEntry `json:"devices"`
}

// DevicesRemoveInput removes one device from the user's devices. Device is a
// device key or a name.
type DevicesRemoveInput struct {
	Device string `json:"device"`
}

// DevicesRenameInput renames one device of the user's devices.
type DevicesRenameInput struct {
	Device string `json:"device"`
	Name   string `json:"name"`
}

// DevicesChangeOutput is the entry a change wrote and the list after it.
type DevicesChangeOutput struct {
	Device DeviceEntry       `json:"device"`
	List   DevicesListOutput `json:"list"`
}
