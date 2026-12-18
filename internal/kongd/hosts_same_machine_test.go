//go:build !ios && !android

package kongd

import (
	"encoding/json"
	"testing"

	"kong/internal/applecloud"
	"kong/internal/kongproto"
)

const sameMachineHostID = "hostid:b4e7c9111111"

func sameMachineEntry(t *testing.T, seed, label, token string) (applecloud.CloudNodeEntry, string) {
	t.Helper()
	key, ep := testKeyEndpoint(seed)
	card := kongproto.NodeCard{
		Version:  kongproto.NodeCardVersion,
		HostID:   sameMachineHostID,
		Label:    label,
		Channels: kongproto.NodeChannelManifest{P2P: kongproto.P2PChannelInfo{EndpointID: key}},
	}.Normalized()
	raw, err := json.Marshal(card)
	if err != nil {
		t.Fatal(err)
	}
	return applecloud.CloudNodeEntry{HostID: card.HostID, NodeCardJSON: string(raw), AccessToken: token}, ep
}

// A computer paired by hand before iCloud introduced it stays one record: the
// manual record takes over, keeping its ID, name, and settings.
func TestReconcileICloudPeersTakesOverManuallyPairedRecordOfSameMachine(t *testing.T) {
	hs := newHostStore(t.TempDir())
	entry, ep := sameMachineEntry(t, "b7", "office-mac", "icloud-token")

	manual, _, _, err := hs.put(kongproto.HostRecord{
		ID:        "host:manual-office-mac",
		HostID:    sameMachineHostID,
		Label:     "office-mac",
		Endpoints: []string{ep},
		Icon:      "desktop",
		Token:     "manual-token",
		Source:    "paired",
	}, true)
	if err != nil {
		t.Fatalf("manual put: %v", err)
	}

	for round := 0; round < 2; round++ {
		_, list := hs.reconcileICloudPeers([]applecloud.CloudNodeEntry{entry}, "hostid:self", nil)
		if len(list.Hosts) != 1 {
			t.Fatalf("round %d: the machine is listed %d times, want 1: %+v", round, len(list.Hosts), list.Hosts)
		}
		got := list.Hosts[0]
		if got.ID != manual.ID || got.Label != "office-mac" || got.Icon != "desktop" {
			t.Fatalf("round %d: record = %+v, want the manual record's ID, name, and icon", round, got)
		}
		if got.Source != "icloud" || !got.RegistryManaged {
			t.Fatalf("round %d: record = %+v, want it iCloud-managed so removing it stays removed", round, got)
		}
	}

	listed, err := hs.list(true)
	if err != nil || len(listed.Hosts) != 1 || listed.Hosts[0].Token != "icloud-token" {
		t.Fatalf("stored hosts = %+v err=%v, want one record with the iCloud token", listed.Hosts, err)
	}

	removed, list, _, err := hs.remove(manual.ID, "", true)
	if err != nil || !removed {
		t.Fatalf("remove: removed=%v err=%v", removed, err)
	}
	if len(list.Hosts) != 0 {
		t.Fatalf("after removing the machine %d records remain: %+v", len(list.Hosts), list.Hosts)
	}
}

// A store that already holds the same computer twice (a manual record and an
// iCloud record named "office-mac (b4e7c9)") becomes one record on the next sync.
func TestReconcileICloudPeersMergesAnExistingDuplicate(t *testing.T) {
	hs := newHostStore(t.TempDir())
	entry, ep := sameMachineEntry(t, "b7", "office-mac", "icloud-token")

	if err := hs.saveRecordsLocked([]kongproto.HostRecord{
		{ID: "host:manual-office-mac", HostID: sameMachineHostID, Label: "office-mac", Endpoints: []string{ep}, Token: "manual-token", Source: "paired"},
		{ID: "host:peer-b4e7c9111111", HostID: sameMachineHostID, Label: "office-mac (b4e7c9)", Endpoints: []string{ep}, Token: "icloud-token", Source: "icloud", RegistryManaged: true},
	}); err != nil {
		t.Fatal(err)
	}

	_, list := hs.reconcileICloudPeers([]applecloud.CloudNodeEntry{entry}, "hostid:self", nil)
	if len(list.Hosts) != 1 {
		t.Fatalf("the machine is still listed %d times: %+v", len(list.Hosts), list.Hosts)
	}
	if got := list.Hosts[0]; got.Label != "office-mac" || got.Source != "icloud" {
		t.Fatalf("record = %+v, want the name the user kept and iCloud-managed", got)
	}
}

// An SSH-reachable record is another road to the machine and is not merged.
func TestReconcileICloudPeersLeavesSSHRecordsApart(t *testing.T) {
	hs := newHostStore(t.TempDir())
	entry, _ := sameMachineEntry(t, "b7", "office-mac", "icloud-token")

	if _, _, _, err := hs.put(kongproto.HostRecord{
		ID:        "host:ssh-office-mac",
		HostID:    sameMachineHostID,
		Label:     "office-mac ssh",
		Endpoints: []string{"ssh://dev@office-mac.local"},
	}, true); err != nil {
		t.Fatalf("ssh put: %v", err)
	}
	_, list := hs.reconcileICloudPeers([]applecloud.CloudNodeEntry{entry}, "hostid:self", nil)
	if len(list.Hosts) != 2 {
		t.Fatalf("hosts = %+v, want the SSH record and the iCloud record", list.Hosts)
	}
}

// A computer added by its device address alone, without a host ID, is the
// computer already saved under that device key.
func TestPutHostByDeviceKeyReusesTheSavedRecord(t *testing.T) {
	hs := newHostStore(t.TempDir())
	_, ep := testKeyEndpoint("c3")
	saved, _, _, err := hs.put(kongproto.HostRecord{
		ID: "host:a", HostID: sameMachineHostID, Label: "office-mac", Endpoints: []string{ep},
		Token: "icloud-token", Source: "icloud", RegistryManaged: true,
	}, true)
	if err != nil {
		t.Fatal(err)
	}

	again, list, _, err := hs.put(kongproto.HostRecord{Label: "office-mac again", Endpoints: []string{ep}, Token: "new-token"}, true)
	if err != nil {
		t.Fatalf("put by device key: %v", err)
	}
	if len(list.Hosts) != 1 || again.ID != saved.ID || again.Label != "office-mac" {
		t.Fatalf("hosts = %+v, want the saved record reused with its name", list.Hosts)
	}
	if again.HostID != sameMachineHostID {
		t.Fatalf("host ID = %q, want %q kept", again.HostID, sameMachineHostID)
	}

	// An SSH address on the same machine is another road and stays apart.
	if _, list, _, err := hs.put(kongproto.HostRecord{Label: "office-mac ssh", Endpoints: []string{"ssh://dev@office-mac.local"}}, true); err != nil || len(list.Hosts) != 2 {
		t.Fatalf("after an SSH address: err=%v hosts=%+v, want 2", err, list.Hosts)
	}
}
