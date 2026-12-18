//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/applecloud"
	"kong/internal/kongproto"
)

// testTailnetPeer is a device the tailnet introduced: its card carries its
// device key and its tailnet address.
func testTailnetPeer(hostID, label, seed, tailnetIP string) kongproto.DiscoveredHost {
	key := strings.Repeat(seed, 32)
	card := kongproto.NodeCard{
		Version: kongproto.NodeCardVersion,
		HostID:  hostID,
		Label:   label,
		Channels: kongproto.NodeChannelManifest{
			Tailscale: kongproto.TailscaleChannelInfo{Addrs: []string{tailnetIP}},
			P2P:       kongproto.P2PChannelInfo{EndpointID: key},
		},
	}
	return kongproto.DiscoveredHost{
		HostID:         hostID,
		Label:          label,
		IrohEndpointID: key,
		Source:         "tailscale",
		Card:           &card,
	}
}

func TestReconcileTailscalePeersKeepsICloudRecordsAndTakesNewCards(t *testing.T) {
	s := managementServer(t)

	// An iCloud peer is already known; the tailnet sees it too and must not
	// take it over.
	remoteKey := strings.Repeat("ac", 32)
	icloudCard := kongproto.NodeCard{
		Version:  kongproto.NodeCardVersion,
		HostID:   "hostid:dev-remote",
		Label:    "kong-dev-remote",
		Channels: kongproto.NodeChannelManifest{P2P: kongproto.P2PChannelInfo{EndpointID: remoteKey}},
	}
	icloudCardBytes, _ := json.Marshal(icloudCard)
	entries := []applecloud.CloudNodeEntry{{
		HostID:       icloudCard.HostID,
		NodeCardJSON: string(icloudCardBytes),
	}}
	if changed, _ := s.transports.hosts.reconcileICloudPeers(entries, s.hostID); !changed {
		t.Fatal("expected initial iCloud peer sync to report changed=true")
	}

	magic := testTailnetPeer("hostid:dev-magic", "kong-build-pc", "d9", "100.64.0.5")
	discovered := []kongproto.DiscoveredHost{
		testTailnetPeer("hostid:dev-remote", "dev-remote", "ac", "100.64.0.3"),
		magic,
		// A device whose card names no device key cannot be reached.
		{HostID: "hostid:keyless", Label: "keyless", Source: "tailscale", Card: &kongproto.NodeCard{HostID: "hostid:keyless"}},
	}
	if changed, _ := s.transports.hosts.reconcileTailscalePeers(discovered, s.hostID); !changed {
		t.Fatal("expected reconcileTailscalePeers to add dev-magic")
	}
	// Another iCloud sync leaves the tailnet device alone.
	if changed, _ := s.transports.hosts.reconcileICloudPeers(entries, s.hostID); changed {
		t.Fatal("expected a repeated iCloud sync to leave the tailnet peer untouched")
	}

	byHost := func() map[string]kongproto.HostRecord {
		listed, err := s.transports.hosts.list()
		if err != nil {
			t.Fatalf("hosts.list: %v", err)
		}
		out := map[string]kongproto.HostRecord{}
		for _, r := range listed.Hosts {
			out[r.HostID] = r
		}
		return out
	}
	hosts := byHost()
	if len(hosts) != 2 {
		t.Fatalf("expected the iCloud peer and dev-magic, got %+v", hosts)
	}
	gotMagic := hosts["hostid:dev-magic"]
	if gotMagic.Source != "tailscale" || !gotMagic.RegistryManaged {
		t.Fatalf("dev-magic = %+v, want a tailnet registry-managed host", gotMagic)
	}
	if !slices.Equal(gotMagic.Endpoints, []string{kongproto.FormatIrohP2PEndpoint(magic.IrohEndpointID)}) {
		t.Fatalf("dev-magic endpoints = %v, want only its device endpoint", gotMagic.Endpoints)
	}
	if remote := hosts["hostid:dev-remote"]; remote.Source != "icloud" {
		t.Fatalf("the iCloud record changed: %+v", remote)
	}

	// A newer card from the device replaces its capabilities.
	newer := *magic.Card
	newer.Platform = "windows"
	newer.Capabilities = kongproto.NodeCapabilities{OS: "windows", Arch: "amd64", Hostname: "build-pc"}
	newer.UpdatedAtMs = time.Now().UnixMilli()
	s.transports.hosts.applyNodeCard(newer)
	gotMagic = byHost()["hostid:dev-magic"]
	if gotMagic.Card == nil || gotMagic.Card.Platform != "windows" || gotMagic.Card.Capabilities.OS != "windows" {
		t.Fatalf("dev-magic card after applyNodeCard = %+v", gotMagic.Card)
	}
	if !slices.Equal(gotMagic.Endpoints, []string{kongproto.FormatIrohP2PEndpoint(magic.IrohEndpointID)}) {
		t.Fatalf("dev-magic endpoints after applyNodeCard = %v", gotMagic.Endpoints)
	}

	// Clearing tailnet peers drops only the tailnet's records.
	if cleared, _ := s.transports.hosts.clearTailscalePeers(); !cleared {
		t.Fatal("expected clearTailscalePeers to remove dev-magic")
	}
	if hosts := byHost(); len(hosts) != 1 || hosts["hostid:dev-remote"].HostID == "" {
		t.Fatalf("expected only the iCloud peer after clearTailscalePeers, got %+v", hosts)
	}
}

// A device reinstalled on the same machine has a new key; its record follows
// the new key.
func TestReconcileTailscalePeersFollowsANewDeviceKey(t *testing.T) {
	s := managementServer(t)
	peer := testTailnetPeer("hostid:dev-magic", "kong-build-pc", "d9", "100.64.0.5")
	s.transports.hosts.reconcileTailscalePeers([]kongproto.DiscoveredHost{peer}, s.hostID)
	reinstalled := testTailnetPeer("hostid:dev-magic", "kong-build-pc", "e1", "100.64.0.5")
	s.transports.hosts.reconcileTailscalePeers([]kongproto.DiscoveredHost{reinstalled}, s.hostID)
	listed, _ := s.transports.hosts.list()
	if len(listed.Hosts) != 1 || listed.Hosts[0].Endpoints[0] != kongproto.FormatIrohP2PEndpoint(reinstalled.IrohEndpointID) {
		t.Fatalf("after a key change = %+v, want the new key", listed.Hosts)
	}
}

// A device Tailscale shows to be the user's joins the user's devices once.
// Removing it sticks: the next tailnet sync does not add it again, and only
// adding it on purpose brings it back.
func TestTailscaleIntroductionAddsOnceAndRemovalSticks(t *testing.T) {
	s := managementServer(t)
	s.mu.Lock()
	s.network.State = "connected"
	s.mu.Unlock()

	var calls atomic.Int32
	peer := testTailnetPeer("hostid:dev-magic", "kong-build-pc", "d9", "100.64.0.5")
	fake := s.transports.tailnet.(*fakeTailnet)
	fake.discoverPeers = func(context.Context) ([]kongproto.DiscoveredHost, error) {
		calls.Add(1)
		return []kongproto.DiscoveredHost{peer}, nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.startTailscaleAutoMesh(ctx)
	defer s.stopTailscaleAutoMesh()
	if err := s.syncTailscaleAutoMeshNow(ctx); err != nil {
		t.Fatalf("syncTailscaleAutoMeshNow: %v", err)
	}
	if calls.Load() == 0 {
		t.Fatal("expected DiscoverPeers to run on tailscale auto-mesh sync")
	}
	listed, err := s.transports.hosts.list()
	if err != nil {
		t.Fatalf("hosts.list: %v", err)
	}
	if len(listed.Hosts) != 1 || listed.Hosts[0].HostID != "hostid:dev-magic" {
		t.Fatalf("expected a record for dev-magic, got %+v", listed.Hosts)
	}
	entry, member := s.devicesList().member(peer.IrohEndpointID)
	if !member || entry.AddedVia != kongproto.DeviceAddedTailscale {
		t.Fatalf("dev-magic entry = %+v member=%v, want added by its Tailscale account", entry, member)
	}

	if _, err := s.devicesList().remove(peer.IrohEndpointID); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if err := s.syncTailscaleAutoMeshNow(ctx); err != nil {
		t.Fatalf("syncTailscaleAutoMeshNow after remove: %v", err)
	}
	if _, member := s.devicesList().member(peer.IrohEndpointID); member {
		t.Fatal("a removed tailnet device came back by itself")
	}

	s.devicesList().add(peer.IrohEndpointID, "kong-build-pc", "windows", kongproto.DeviceAddedTailscale)
	if _, member := s.devicesList().member(peer.IrohEndpointID); !member {
		t.Fatal("adding the device back on purpose must bring it back")
	}
}
