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

func TestReconcileTailscalePeersSurvivesICloudSyncAndPreservesNonTailscaleHosts(t *testing.T) {
	s := managementServer(t)

	// 1. Seed an existing iCloud peer so we verify Tailscale discovery never overwrites it.
	icloudCard := kongproto.NodeCard{
		Version: kongproto.NodeCardVersion,
		HostID:  "hostid:dev-remote",
		Label:   "kong-dev-remote",
		TLSFP:   "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		Channels: kongproto.NodeChannelManifest{
			Tailscale: kongproto.TailscaleChannelInfo{
				Enabled:   true,
				DNSName:   "dev-remote.ts.example.net",
				Endpoints: []string{"https://dev-remote.ts.example.net"},
			},
			P2P: kongproto.P2PChannelInfo{
				Enabled:    true,
				EndpointID: "ac4095fd2b0cd3e7e1cf7437a01756f15ba86d772e435e4b257734908ed25b4b",
			},
		},
	}
	icloudCardBytes, _ := json.Marshal(icloudCard)
	if changed, _ := s.transports.hosts.reconcileICloudPeers([]applecloud.CloudNodeEntry{{
		HostID:       icloudCard.HostID,
		NodeCardJSON: string(icloudCardBytes),
		AccessToken:  "icloud-secret-token",
	}}, s.hostID, nil); !changed {
		t.Fatal("expected initial iCloud peer sync to report changed=true")
	}

	// 2. Auto-mesh a Windows Tailscale peer (dev-magic) alongside the already-known iCloud peer.
	discovered := []kongproto.DiscoveredHost{
		{
			HostID:         "hostid:dev-remote",
			Label:          "dev-remote",
			Endpoints:      []string{"https://100.64.0.3:8421"},
			TLSFingerprint: icloudCard.TLSFP,
			Source:         "tailscale",
		},
		{
			HostID:         "hostid:dev-magic",
			Label:          "kong-build-pc",
			Endpoints:      []string{"https://100.64.0.5:8421", "https://dev-magic.ts.example.net"},
			TLSFingerprint: "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			Source:         "tailscale",
		},
	}
	changed, _ := s.transports.hosts.reconcileTailscalePeers(discovered, s.hostID, nil)
	if !changed {
		t.Fatal("expected reconcileTailscalePeers to add dev-magic")
	}

	// 3. Running iCloud sync again must NOT delete the Tailscale auto-meshed peer.
	if icChanged, _ := s.transports.hosts.reconcileICloudPeers([]applecloud.CloudNodeEntry{{
		HostID:       icloudCard.HostID,
		NodeCardJSON: string(icloudCardBytes),
		AccessToken:  "icloud-secret-token",
	}}, s.hostID, nil); icChanged {
		t.Fatal("expected subsequent iCloud sync to leave Tailscale peer untouched")
	}

	listed, err := s.transports.hosts.list(true)
	if err != nil {
		t.Fatalf("hosts.list: %v", err)
	}
	if len(listed.Hosts) != 2 {
		t.Fatalf("expected 2 hosts (iCloud + Tailscale), got %+v", listed.Hosts)
	}
	var magic, remote *kongproto.HostRecord
	for i := range listed.Hosts {
		switch listed.Hosts[i].HostID {
		case "hostid:dev-magic":
			magic = &listed.Hosts[i]
		case "hostid:dev-remote":
			remote = &listed.Hosts[i]
		}
	}
	if magic == nil || magic.Source != "tailscale" || !magic.RegistryManaged {
		t.Fatalf("expected dev-magic as tailscale registry-managed host, got %+v", magic)
	}
	if !slices.Equal(magic.Endpoints, []string{"https://100.64.0.5:8421", "https://dev-magic.ts.example.net"}) {
		t.Fatalf("unexpected dev-magic endpoints order: %v", magic.Endpoints)
	}
	if remote == nil || remote.Source != "icloud" || remote.Token != "icloud-secret-token" {
		t.Fatalf("expected dev-remote iCloud record preserved, got %+v", remote)
	}

	// 4. Applying bootstrap NodeCard from a tokenless Tailscale peer must NOT inject LAN/P2P channels.
	bootCard := kongproto.NodeCard{
		Version:  kongproto.NodeCardVersion,
		HostID:   "hostid:dev-magic",
		Label:    "kong-build-pc",
		Platform: "windows",
		TLSFP:    magic.TLSFingerprint,
		Capabilities: kongproto.NodeCapabilities{
			OS:       "windows",
			Arch:     "amd64",
			Hostname: "build-pc",
		},
		Channels: kongproto.NodeChannelManifest{
			LAN: kongproto.LANChannelInfo{
				Enabled:   true,
				Endpoints: []string{"https://192.168.199.169:8421"},
			},
			Tailscale: kongproto.TailscaleChannelInfo{
				Enabled:   true,
				DNSName:   "dev-magic.ts.example.net",
				Endpoints: []string{"https://dev-magic.ts.example.net", "https://100.64.0.5:8421"},
			},
			P2P: kongproto.P2PChannelInfo{
				Enabled:    true,
				EndpointID: "d92a48bafada51aae20c327c061112582df1760722ebc16c6567cba490d17582",
			},
		},
		UpdatedAtMs: time.Now().UnixMilli(),
	}
	if _, _ = s.transports.hosts.applyNodeCard(bootCard); err != nil {
		t.Fatalf("applyNodeCard: %v", err)
	}
	listed, err = s.transports.hosts.list(true)
	if err != nil {
		t.Fatalf("hosts.list after applyNodeCard: %v", err)
	}
	magic = nil
	for i := range listed.Hosts {
		if listed.Hosts[i].HostID == "hostid:dev-magic" {
			magic = &listed.Hosts[i]
		}
	}
	if magic == nil || magic.Card == nil {
		t.Fatalf("missing dev-magic after applyNodeCard")
	}
	if magic.Card.Channels.LAN.Enabled || magic.Card.Channels.P2P.Enabled {
		t.Fatalf("tokenless Tailscale peer must not adopt LAN/P2P channels: %+v", magic.Card.Channels)
	}
	if len(magic.Endpoints) == 0 || magic.Endpoints[0] != "https://100.64.0.5:8421" {
		t.Fatalf("verified working Tailscale endpoint must stay first, got %v", magic.Endpoints)
	}
	if magic.Card.Platform != "windows" || magic.Card.Capabilities.OS != "windows" {
		t.Fatalf("expected capabilities/platform updated from NodeCard, got %+v", magic.Card)
	}

	// 5. clearTailscalePeers removes only Tailscale auto-mesh entries, preserving iCloud.
	if cleared, _ := s.transports.hosts.clearTailscalePeers(); !cleared {
		t.Fatal("expected clearTailscalePeers to remove dev-magic")
	}
	listed, err = s.transports.hosts.list(true)
	if err != nil {
		t.Fatalf("hosts.list after clearTailscalePeers: %v", err)
	}
	if len(listed.Hosts) != 1 || listed.Hosts[0].HostID != "hostid:dev-remote" {
		t.Fatalf("expected only iCloud dev-remote after clearTailscalePeers, got %+v", listed.Hosts)
	}
}

func TestTailscaleAutoMeshSyncAndOptOutLifecycle(t *testing.T) {
	s := managementServer(t)
	s.mu.Lock()
	s.network.State = "connected"
	s.mu.Unlock()

	var calls atomic.Int32
	fake := s.transports.tailnet.(*fakeTailnet)
	fake.discoverPeers = func(context.Context) ([]kongproto.DiscoveredHost, error) {
		calls.Add(1)
		return []kongproto.DiscoveredHost{{
			HostID:         "hostid:dev-magic",
			Label:          "kong-build-pc",
			Endpoints:      []string{"https://100.64.0.5:8421"},
			TLSFingerprint: "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			Source:         "tailscale",
		}}, nil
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
	listed, err := s.transports.hosts.list(false)
	if err != nil {
		t.Fatalf("hosts.list: %v", err)
	}
	if len(listed.Hosts) != 1 || listed.Hosts[0].HostID != "hostid:dev-magic" {
		t.Fatalf("expected dev-magic auto-meshed, got %+v", listed.Hosts)
	}

	// Removing the Tailscale peer via hosts.remove opts it out of future auto-mesh syncs.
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

	// Manually re-adding via hosts.put clears opt-out.
	putPayload, _ := json.Marshal(kongproto.HostsPutInput{Host: kongproto.HostRecord{
		HostID:          "hostid:dev-magic",
		Label:           "kong-build-pc",
		Endpoints:       []string{"https://100.64.0.5:8421"},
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

func TestInboundTailscaleMeshPeerWakesAutoMesh(t *testing.T) {
	s := managementServer(t)
	s.mu.Lock()
	s.network.State = "connected"
	s.mu.Unlock()

	done := make(chan struct{}, 1)
	fake := s.transports.tailnet.(*fakeTailnet)
	fake.discoverPeers = func(context.Context) ([]kongproto.DiscoveredHost, error) {
		select {
		case done <- struct{}{}:
		default:
		}
		return []kongproto.DiscoveredHost{{
			HostID:         "hostid:inbound-magic",
			Label:          "dev-magic",
			Endpoints:      []string{"https://100.64.0.5:8421"},
			TLSFingerprint: "sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc",
			Source:         "tailscale",
		}}, nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sync := newTailscaleMeshSync(s)
	sync.debounce = 5 * time.Millisecond
	s.mu.Lock()
	s.meshSync.tailscaleMesh = sync
	s.mu.Unlock()
	sync.start(ctx)
	defer s.stopTailscaleAutoMesh()

	s.maybeWakeTailscaleAutoMeshForInboundPeer(
		kongproto.Principal{Kind: kongproto.PrincipalKindExternal, Admission: kongproto.AdmissionTailscale, Transport: "tsnet"},
		&kongproto.ClientSelfInfo{Kind: "mesh_peer", Label: "kongd-peer:hostid:inbound-magic"},
	)

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("expected inbound Tailscale mesh_peer to wake auto-mesh discovery")
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		listed, _ := s.transports.hosts.list(false)
		for _, rec := range listed.Hosts {
			if strings.EqualFold(rec.HostID, "hostid:inbound-magic") {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("expected inbound-magic peer to be reconciled into hostStore")
}
