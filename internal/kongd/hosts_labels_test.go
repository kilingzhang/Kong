//go:build !ios && !android

package kongd

import (
	"encoding/json"
	"testing"

	"kong/internal/applecloud"
	"kong/internal/kongproto"
)

func labelsByHost(list kongproto.HostsListOutput) map[string]string {
	out := make(map[string]string, len(list.Hosts))
	for _, h := range list.Hosts {
		out[h.HostID] = h.Label
	}
	return out
}

func cloudEntry(t *testing.T, hostID, label, seed string) applecloud.CloudNodeEntry {
	t.Helper()
	key, _ := testKeyEndpoint(seed)
	card := kongproto.NodeCard{
		Version:  kongproto.NodeCardVersion,
		HostID:   hostID,
		Label:    label,
		Channels: kongproto.NodeChannelManifest{P2P: kongproto.P2PChannelInfo{EndpointID: key}},
	}.Normalized()
	raw, err := json.Marshal(card)
	if err != nil {
		t.Fatal(err)
	}
	return applecloud.CloudNodeEntry{HostID: hostID, NodeCardJSON: string(raw)}
}

// The computer that had a name first keeps it, also when iCloud syncs it
// again after a newer computer with the same name was saved; the newer one
// shows the suffix. Removing the older one gives the newer one the plain name.
func TestTheFirstComputerKeepsItsName(t *testing.T) {
	hs := newHostStore(t.TempDir())
	const oldID, newID = "hostid:111111aaaaaaaaaa", "hostid:222222bbbbbbbbbb"
	oldEntry := cloudEntry(t, oldID, "office-mac", "a1")
	if _, list := hs.reconcileICloudPeers([]applecloud.CloudNodeEntry{oldEntry}, "hostid:self"); labelsByHost(list)[oldID] != "office-mac" {
		t.Fatalf("first computer = %+v", list.Hosts)
	}

	_, newEP := testKeyEndpoint("b2")
	saved, list, _, err := hs.put(kongproto.HostRecord{HostID: newID, Label: "office-mac", Endpoints: []string{newEP}})
	if err != nil {
		t.Fatal(err)
	}
	if saved.Label != "office-mac (222222)" {
		t.Fatalf("newer computer saved as %q, want the suffix", saved.Label)
	}
	if got := labelsByHost(list); got[oldID] != "office-mac" || got[newID] != "office-mac (222222)" {
		t.Fatalf("labels after the newer one = %v", got)
	}

	for round := range 2 {
		_, list = hs.reconcileICloudPeers([]applecloud.CloudNodeEntry{oldEntry}, "hostid:self")
		if got := labelsByHost(list); got[oldID] != "office-mac" || got[newID] != "office-mac (222222)" {
			t.Fatalf("round %d: labels after an iCloud sync = %v, want the older one unchanged", round, got)
		}
	}

	var oldRecordID string
	for _, h := range list.Hosts {
		if h.HostID == oldID {
			oldRecordID = h.ID
		}
	}
	if _, list, _, err = hs.remove(oldRecordID, ""); err != nil {
		t.Fatal(err)
	}
	if got := labelsByHost(list); got[newID] != "office-mac" {
		t.Fatalf("after removing the older one = %v, want the suffix gone", got)
	}
	stored, _ := hs.list()
	if got := labelsByHost(stored); got[newID] != "office-mac" {
		t.Fatalf("stored after removing the older one = %v", got)
	}
}

// A removed device gives its name up to one still in the list, and a
// computer the tailnet introduces later with a name already shown here gets
// the suffix.
func TestARemovedDeviceGivesItsNameUp(t *testing.T) {
	hs := newHostStore(t.TempDir())
	const oldID, newID = "hostid:aaaaaa111111", "hostid:bbbbbb222222"
	oldKey, oldEP := testKeyEndpoint("c3")
	if _, _, _, err := hs.put(kongproto.HostRecord{HostID: oldID, Label: "MacBook Pro", Endpoints: []string{oldEP}}); err != nil {
		t.Fatal(err)
	}
	// The same Mac reinstalled: a new device the tailnet shows.
	_, list := hs.reconcileTailscalePeers([]kongproto.DiscoveredHost{testTailnetPeer(newID, "MacBook Pro", "d4", "100.64.0.9")}, "hostid:self")
	if got := labelsByHost(list); got[oldID] != "MacBook Pro" || got[newID] != "MacBook Pro (bbbbbb)" {
		t.Fatalf("labels after the reinstall = %v", got)
	}

	changed, list := hs.setRetired([]string{oldKey})
	if !changed {
		t.Fatal("removing the old device changed no name")
	}
	if got := labelsByHost(list); got[newID] != "MacBook Pro" || got[oldID] != "MacBook Pro (aaaaaa)" {
		t.Fatalf("labels after removing the old device = %v", got)
	}
	// The next sync keeps it that way.
	_, list = hs.reconcileTailscalePeers([]kongproto.DiscoveredHost{testTailnetPeer(newID, "MacBook Pro", "d4", "100.64.0.9")}, "hostid:self")
	if got := labelsByHost(list); got[newID] != "MacBook Pro" {
		t.Fatalf("labels after the next tailnet sync = %v", got)
	}
}

// A rename from the list replaces the name and keeps the suffix only while
// another computer still shows that name.
func TestARenameDropsTheSuffix(t *testing.T) {
	hs := newHostStore(t.TempDir())
	const aID, bID = "hostid:aaaaaa333333", "hostid:bbbbbb444444"
	_, aEP := testKeyEndpoint("e5")
	bKey, bEP := testKeyEndpoint("f6")
	for _, r := range []kongproto.HostRecord{
		{HostID: aID, Label: "studio", Endpoints: []string{aEP}},
		{HostID: bID, Label: "studio", Endpoints: []string{bEP}},
	} {
		if _, _, _, err := hs.put(r); err != nil {
			t.Fatal(err)
		}
	}
	changed, list := hs.relabelDevice(bKey, "studio-2")
	if !changed {
		t.Fatal("rename changed nothing")
	}
	if got := labelsByHost(list); got[aID] != "studio" || got[bID] != "studio-2" {
		t.Fatalf("labels after the rename = %v", got)
	}
	if changed, _ := hs.relabelDevice(bKey, "studio-2"); changed {
		t.Fatal("the same name again changed the records")
	}
}

func TestLabelBaseStripsOnlyItsOwnSuffix(t *testing.T) {
	rec := kongproto.HostRecord{ID: "host:x", HostID: "hostid:333333cccccc", Label: "office-mac (333333)"}
	if got := labelBase(rec); got != "office-mac" {
		t.Fatalf("labelBase = %q", got)
	}
	rec.Label = "Lab (2024)"
	if got := labelBase(rec); got != "Lab (2024)" {
		t.Fatalf("labelBase kept a name's own parentheses as %q", got)
	}
}
