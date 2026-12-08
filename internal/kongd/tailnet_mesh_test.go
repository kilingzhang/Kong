//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"net/netip"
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
		AccessToken:  "icloud-secret-token",
	}}
	if changed, _ := s.transports.hosts.reconcileICloudPeers(entries, s.hostID, nil); !changed {
		t.Fatal("expected initial iCloud peer sync to report changed=true")
	}

	magic := testTailnetPeer("hostid:dev-magic", "kong-build-pc", "d9", "100.64.0.5")
	discovered := []kongproto.DiscoveredHost{
		testTailnetPeer("hostid:dev-remote", "dev-remote", "ac", "100.64.0.3"),
		magic,
		// A device whose card names no device key cannot be reached.
		{HostID: "hostid:keyless", Label: "keyless", Source: "tailscale", Card: &kongproto.NodeCard{HostID: "hostid:keyless"}},
	}
	if changed, _ := s.transports.hosts.reconcileTailscalePeers(discovered, s.hostID, nil); !changed {
		t.Fatal("expected reconcileTailscalePeers to add dev-magic")
	}
	// Another iCloud sync leaves the tailnet device alone.
	if changed, _ := s.transports.hosts.reconcileICloudPeers(entries, s.hostID, nil); changed {
		t.Fatal("expected a repeated iCloud sync to leave the tailnet peer untouched")
	}

	byHost := func() map[string]kongproto.HostRecord {
		listed, err := s.transports.hosts.list(true)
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
	if remote := hosts["hostid:dev-remote"]; remote.Source != "icloud" || remote.Token != "icloud-secret-token" {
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

	// Clearing tailnet peers drops only tokenless tailnet records.
	if cleared, _ := s.transports.hosts.clearTailscalePeers(); !cleared {
		t.Fatal("expected clearTailscalePeers to remove dev-magic")
	}
	if hosts := byHost(); len(hosts) != 1 || hosts["hostid:dev-remote"].HostID == "" {
		t.Fatalf("expected only the iCloud peer after clearTailscalePeers, got %+v", hosts)
	}
}

// A device reinstalled on the same machine has a new key; the token the old
// installation issued is not kept for it.
func TestReconcileTailscalePeersDropsTokenWhenDeviceKeyChanges(t *testing.T) {
	s := managementServer(t)
	peer := testTailnetPeer("hostid:dev-magic", "kong-build-pc", "d9", "100.64.0.5")
	s.transports.hosts.reconcileTailscalePeers([]kongproto.DiscoveredHost{peer}, s.hostID, nil)
	s.transports.hosts.applyTailnetToken(peer.HostID, "tok-old")
	// The same card again keeps the token.
	s.transports.hosts.reconcileTailscalePeers([]kongproto.DiscoveredHost{peer}, s.hostID, nil)
	if listed, _ := s.transports.hosts.list(true); len(listed.Hosts) != 1 || listed.Hosts[0].Token != "tok-old" {
		t.Fatalf("after the same card = %+v, want the token kept", listed.Hosts)
	}
	reinstalled := testTailnetPeer("hostid:dev-magic", "kong-build-pc", "e1", "100.64.0.5")
	s.transports.hosts.reconcileTailscalePeers([]kongproto.DiscoveredHost{reinstalled}, s.hostID, nil)
	listed, _ := s.transports.hosts.list(true)
	if len(listed.Hosts) != 1 || listed.Hosts[0].Token != "" ||
		listed.Hosts[0].Endpoints[0] != kongproto.FormatIrohP2PEndpoint(reinstalled.IrohEndpointID) {
		t.Fatalf("after a key change = %+v, want the new key and no token", listed.Hosts)
	}
}

func TestTailscaleAutoMeshSyncAndOptOutLifecycle(t *testing.T) {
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
	var asked []string
	fake.requestToken = func(_ context.Context, addrs []string) (string, error) {
		asked = addrs
		return "ts-tok", nil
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
	wantAddr := netip.AddrPortFrom(netip.MustParseAddr("100.64.0.5"), kongproto.TailnetLinkPort).String()
	if !slices.Equal(asked, []string{wantAddr}) {
		t.Fatalf("token asked at %v, want %v", asked, []string{wantAddr})
	}
	listed, err := s.transports.hosts.list(true)
	if err != nil {
		t.Fatalf("hosts.list: %v", err)
	}
	if len(listed.Hosts) != 1 || listed.Hosts[0].HostID != "hostid:dev-magic" || listed.Hosts[0].Token != "ts-tok" {
		t.Fatalf("expected dev-magic auto-meshed with its token, got %+v", listed.Hosts)
	}

	// Removing the tailnet peer via hosts.remove opts it out of future syncs.
	s.mu.Lock()
	removeFn := s.goMethods["hosts.remove"].handler
	putFn := s.goMethods["hosts.put"].handler
	s.mu.Unlock()
	rmPayload, _ := json.Marshal(kongproto.HostsRemoveInput{ID: listed.Hosts[0].ID})
	if _, apiErr := removeFn(ctx, kongproto.Principal{Kind: "internal", Transport: "internal"}, rmPayload); apiErr != nil {
		t.Fatalf("hosts.remove: %v", apiErr)
	}
	if err := s.syncTailscaleAutoMeshNow(ctx); err != nil {
		t.Fatalf("syncTailscaleAutoMeshNow after remove: %v", err)
	}
	listed, _ = s.transports.hosts.list(false)
	if len(listed.Hosts) != 0 {
		t.Fatalf("opted-out Tailscale peer should not be silently re-added: %+v", listed.Hosts)
	}

	// Adding it again by hand clears the opt-out.
	putPayload, _ := json.Marshal(kongproto.HostsPutInput{Host: kongproto.HostRecord{
		HostID:          "hostid:dev-magic",
		Label:           "kong-build-pc",
		Endpoints:       []string{kongproto.FormatIrohP2PEndpoint(peer.IrohEndpointID)},
		Source:          "tailscale",
		RegistryManaged: true,
	}})
	if _, apiErr := putFn(ctx, kongproto.Principal{Kind: "internal", Transport: "internal"}, putPayload); apiErr != nil {
		t.Fatalf("hosts.put: %v", apiErr)
	}
	if optOut := s.tailscaleOptOutSet(); optOut["hostid:dev-magic"] {
		t.Fatalf("expected hosts.put to clear opt-out, got %+v", optOut)
	}
}
