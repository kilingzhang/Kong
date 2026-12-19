package kongproto

import (
	"reflect"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

var propDeviceKeys = []string{
	strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64), strings.Repeat("d", 64),
}

func propDeviceEntryGen() *rapid.Generator[DeviceEntry] {
	return rapid.Custom(func(t *rapid.T) DeviceEntry {
		e := DeviceEntry{
			Key:       rapid.SampledFrom(propDeviceKeys).Draw(t, "key"),
			Name:      rapid.SampledFrom([]string{"", "dev", "game", "tower-pc"}).Draw(t, "name"),
			Kind:      rapid.SampledFrom([]string{"", "macos", "windows"}).Draw(t, "kind"),
			InfoAtMs:  rapid.Int64Range(0, 5).Draw(t, "info_at"),
			Removed:   rapid.Bool().Draw(t, "removed"),
			AddedVia:  rapid.SampledFrom([]string{DeviceAddedNearby, DeviceAddedICloud, DeviceAddedUpgrade}).Draw(t, "via"),
			StateAtMs: rapid.Int64Range(0, 5).Draw(t, "state_at"),
			ChangedBy: rapid.SampledFrom(propDeviceKeys).Draw(t, "by"),
		}
		return e.Normalized()
	})
}

func mergeAll(lists ...[]DeviceEntry) []DeviceEntry {
	var out []DeviceEntry
	for _, l := range lists {
		out, _ = MergeDeviceLists(out, l)
	}
	return out
}

// Every one of the user's devices must reach the same list whatever order
// copies arrive in and however often they arrive.
func TestMergeDeviceListsConvergesInAnyOrder(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		a := rapid.SliceOfN(propDeviceEntryGen(), 0, 6).Draw(t, "a")
		b := rapid.SliceOfN(propDeviceEntryGen(), 0, 6).Draw(t, "b")
		c := rapid.SliceOfN(propDeviceEntryGen(), 0, 6).Draw(t, "c")
		abc := mergeAll(a, b, c)
		if got := mergeAll(c, b, a); !reflect.DeepEqual(got, abc) {
			t.Fatalf("order changed the result:\n%v\n%v", abc, got)
		}
		if got := mergeAll(b, a, c, a, b); !reflect.DeepEqual(got, abc) {
			t.Fatalf("repeated copies changed the result:\n%v\n%v", abc, got)
		}
		if got := mergeAll(a, mergeAll(b, c)); !reflect.DeepEqual(got, abc) {
			t.Fatalf("grouping changed the result:\n%v\n%v", abc, got)
		}
		if _, changed := MergeDeviceLists(abc, abc); len(changed) != 0 {
			t.Fatalf("merging a list into itself changed %v", changed)
		}
	})
}

func TestMergeDeviceEntryRemovalAndRename(t *testing.T) {
	key := propDeviceKeys[0]
	added := DeviceEntry{Key: key, Name: "game", AddedVia: DeviceAddedNearby, StateAtMs: 10}
	removed := DeviceEntry{Key: key, Removed: true, StateAtMs: 20}
	// A device that missed the removal renames the device afterwards.
	staleRename := DeviceEntry{Key: key, Name: "game 2", InfoAtMs: 30, AddedVia: DeviceAddedNearby, StateAtMs: 10}

	got := MergeDeviceEntry(MergeDeviceEntry(added, removed), staleRename)
	if !got.Removed {
		t.Fatal("a rename made on a device that missed the removal brought the device back")
	}
	if got.Name != "game 2" {
		t.Fatalf("name = %q, want the newer name", got.Name)
	}
	if got := MergeDeviceEntry(removed, added); !got.Removed {
		t.Fatal("an older add overwrote a removal")
	}
	readded := DeviceEntry{Key: key, AddedVia: DeviceAddedNearby, StateAtMs: 40}
	if got := MergeDeviceEntry(removed, readded); got.Removed || got.AddedVia != DeviceAddedNearby {
		t.Fatalf("a newer add did not bring the device back: %+v", got)
	}
	tie := DeviceEntry{Key: key, AddedVia: DeviceAddedNearby, StateAtMs: 20}
	if got := MergeDeviceEntry(tie, removed); !got.Removed {
		t.Fatal("on equal times a removal must win")
	}
}

func TestMergeDeviceListsDropsInvalidEntries(t *testing.T) {
	merged, changed := MergeDeviceLists(nil, []DeviceEntry{
		{Key: "not-a-key", StateAtMs: 1},
		{Key: strings.ToUpper(propDeviceKeys[1]), Name: "  dev  ", StateAtMs: 1},
	})
	if len(merged) != 1 || len(changed) != 1 {
		t.Fatalf("merged %v changed %v", merged, changed)
	}
	if merged[0].Key != propDeviceKeys[1] || merged[0].Name != "dev" {
		t.Fatalf("entry not normalized: %+v", merged[0])
	}
}
