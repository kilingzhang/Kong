package kongproto

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

var (
	testKeyPeer  = strings.Repeat("a1", 32)
	testKeyPeerB = strings.Repeat("b2", 32)
	testKeySaved = strings.Repeat("c3", 32)
)

func TestMergeDiscoveredHostsFiltersSelfSavedAndDuplicates(t *testing.T) {
	saved := []HostRecord{{
		ID:        "host:saved",
		HostID:    "hostid:saved",
		Label:     "Saved",
		Endpoints: []string{FormatIrohP2PEndpoint(testKeySaved)},
	}}
	lan := []DiscoveredHost{
		{HostID: "hostid:self", Label: "This Mac", Source: "lan"},
		{HostID: "hostid:saved", Label: "Saved", Endpoints: []string{FormatIrohP2PEndpoint(testKeySaved)}, IrohEndpointID: testKeySaved, Source: "lan"},
		{
			HostID: "hostid:peer", Label: "Peer", Source: "lan",
			Endpoints: []string{FormatIrohP2PEndpoint(testKeyPeer)}, IrohEndpointID: testKeyPeer,
			IrohDirectAddrs: []string{"192.168.1.8:7843"},
		},
	}
	tailscale := []DiscoveredHost{{
		HostID: "hostid:peer", Label: "Peer", Source: "tailscale",
		Endpoints: []string{FormatIrohP2PEndpoint(testKeyPeer)}, IrohEndpointID: testKeyPeer,
	}}

	got := MergeDiscoveredHosts("hostid:self", saved, lan, tailscale)
	want := []DiscoveredHost{{
		HostID:          "hostid:peer",
		Label:           "Peer",
		Endpoints:       []string{FormatIrohP2PEndpoint(testKeyPeer)},
		IrohEndpointID:  testKeyPeer,
		IrohDirectAddrs: []string{"192.168.1.8:7843"},
		Source:          "tailscale",
	}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("merged discovery = %+v, want %+v", got, want)
	}
}

func TestMergeDiscoveredHostsPrefersCloudIdentityOverEarlierLAN(t *testing.T) {
	cloudCard := &NodeCard{HostID: "hostid:peer", Label: "Peer", Channels: NodeChannelManifest{P2P: P2PChannelInfo{EndpointID: testKeyPeer}}}
	lan := []DiscoveredHost{{
		HostID:         "hostid:peer",
		Label:          "peer.local",
		Endpoints:      []string{FormatIrohP2PEndpoint(testKeyPeer)},
		IrohEndpointID: testKeyPeer,
		Source:         "lan",
	}}
	cloud := []DiscoveredHost{{
		HostID:         "hostid:peer",
		Label:          "Peer",
		Endpoints:      []string{FormatIrohP2PEndpoint(testKeyPeer)},
		IrohEndpointID: testKeyPeer,
		IrohRelayURLs:  []string{"https://relay.example"},
		Source:         "icloud",
		Card:           cloudCard,
	}}

	got := MergeDiscoveredHosts("", nil, lan, cloud)
	if len(got) != 1 {
		t.Fatalf("merged discovery = %+v, want one peer", got)
	}
	peer := got[0]
	if peer.Source != "icloud" || peer.Label != "Peer" {
		t.Fatalf("merged peer = %+v, want the iCloud identity", peer)
	}
	if peer.Card != cloudCard || !slices.Equal(peer.IrohRelayURLs, []string{"https://relay.example"}) {
		t.Fatalf("iCloud card and relay did not replace the local network ones: %+v", peer)
	}
}

func TestMergeDiscoveredHostsCloudFirstKeepsCloudIdentity(t *testing.T) {
	cloud := []DiscoveredHost{{
		HostID:         "hostid:peer",
		Label:          "Cloud Peer",
		Endpoints:      []string{FormatIrohP2PEndpoint(testKeyPeer)},
		IrohEndpointID: testKeyPeer,
		Source:         "icloud",
	}}
	lan := []DiscoveredHost{{
		HostID:         "hostid:peer",
		Label:          "LAN Peer",
		Endpoints:      []string{FormatIrohP2PEndpoint(testKeyPeerB)},
		IrohEndpointID: testKeyPeerB,
		Source:         "lan",
	}}

	got := MergeDiscoveredHosts("", nil, cloud, lan)
	if len(got) != 1 {
		t.Fatalf("merged discovery = %+v, want one peer", got)
	}
	peer := got[0]
	if peer.Source != "icloud" || peer.Label != "Cloud Peer" || peer.IrohEndpointID != testKeyPeer {
		t.Fatalf("lower source replaced the iCloud identity: %+v", peer)
	}
}

func TestMergeDiscoveredHostsKeepsSameLabelPeers(t *testing.T) {
	cloud := []DiscoveredHost{
		{
			HostID:         "hostid:peer-a",
			Label:          "kong-dev-remote",
			Endpoints:      []string{FormatIrohP2PEndpoint(testKeyPeer)},
			IrohEndpointID: testKeyPeer,
			Source:         "icloud",
		},
		{
			HostID:         "hostid:peer-b",
			Label:          "kong-dev-remote",
			Endpoints:      []string{FormatIrohP2PEndpoint(testKeyPeerB)},
			IrohEndpointID: testKeyPeerB,
			Source:         "icloud",
		},
	}
	lan := []DiscoveredHost{{
		HostID:          "hostid:peer-a",
		Label:           "kong-dev-remote",
		Endpoints:       []string{FormatIrohP2PEndpoint(testKeyPeer)},
		IrohEndpointID:  testKeyPeer,
		IrohDirectAddrs: []string{"192.168.32.28:7843"},
		Source:          "lan",
	}}

	got := MergeDiscoveredHosts("", nil, cloud, lan)
	if len(got) != 2 {
		t.Fatalf("merged discovery = %+v, want two HostID-distinct peers", got)
	}
	first, second := got[0], got[1]
	if first.HostID != "hostid:peer-a" {
		first, second = second, first
	}
	if first.HostID != "hostid:peer-a" || first.Source != "icloud" {
		t.Fatalf("peer A metadata was lost during source merge: %+v", first)
	}
	if !reflect.DeepEqual(first.IrohDirectAddrs, []string{"192.168.32.28:7843"}) {
		t.Fatalf("peer A local address was lost: %v", first.IrohDirectAddrs)
	}
	if second.HostID != "hostid:peer-b" {
		t.Fatalf("same-label peer with another HostID was lost: %+v", second)
	}
}
