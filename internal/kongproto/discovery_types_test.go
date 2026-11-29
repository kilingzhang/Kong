package kongproto

import (
	"reflect"
	"strings"
	"testing"
)

func TestMergeDiscoveredHostsFiltersSelfSavedAndDuplicates(t *testing.T) {
	saved := []HostRecord{{
		ID:        "host:saved",
		HostID:    "hostid:saved",
		Label:     "Saved",
		Endpoints: []string{"https://10.0.0.3:8421"},
	}}
	lan := []DiscoveredHost{
		{HostID: "hostid:self", Label: "This Mac", Endpoints: []string{"https://10.0.0.2:8421"}, Source: "lan"},
		{HostID: "hostid:saved", Label: "Saved", Endpoints: []string{"https://10.0.0.3:8421"}, Source: "lan"},
		{HostID: "hostid:peer", Label: "Peer", Endpoints: []string{"https://10.0.0.8:8421"}, Source: "lan", RequiresPairing: true},
	}
	tailscale := []DiscoveredHost{
		{HostID: "hostid:peer", Label: "Peer", Endpoints: []string{"https://peer.tail.ts.net"}, Source: "tailscale"},
	}

	got := MergeDiscoveredHosts("hostid:self", saved, lan, tailscale)
	want := []DiscoveredHost{{
		HostID:    "hostid:peer",
		Label:     "Peer",
		Endpoints: []string{"https://10.0.0.8:8421", "https://peer.tail.ts.net"},
		Source:    "tailscale",
	}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("merged discovery = %+v, want %+v", got, want)
	}
}

func TestMergeDiscoveredHostsPrefersCloudIdentityOverEarlierLAN(t *testing.T) {
	cloudFingerprint := "sha256:" + strings.Repeat("ab", 32)
	lan := []DiscoveredHost{{
		HostID:          "hostid:peer",
		Label:           "Peer",
		Endpoints:       []string{"https://192.168.1.8:8421"},
		TLSFingerprint:  "untrusted-lan-fingerprint",
		Source:          "lan",
		RequiresPairing: true,
		Token:           "untrusted-lan-token",
		RelayURL:        "kong-relay://untrusted@relay.example:8443",
		RecordID:        "/untrusted/lan",
	}}
	cloud := []DiscoveredHost{{
		HostID:          "hostid:peer",
		Label:           "Peer",
		Endpoints:       []string{"https://peer.tail.ts.net", "p2p://peer", "relay://peer"},
		TLSFingerprint:  cloudFingerprint,
		Source:          "icloud",
		Token:           "registry-access-token",
		RecordID:        "/registry/peer",
		RelayURL:        "kong-relay://secret@relay.example:8443",
		RequiresPairing: false,
	}}

	got := MergeDiscoveredHosts("", nil, lan, cloud)
	if len(got) != 1 {
		t.Fatalf("merged discovery = %+v, want one peer", got)
	}
	peer := got[0]
	if peer.Source != "icloud" || peer.RequiresPairing {
		t.Fatalf("merged source = %q requires pairing = %v, want icloud without pairing", peer.Source, peer.RequiresPairing)
	}
	if peer.Token != "registry-access-token" || peer.RecordID != "/registry/peer" || peer.RelayURL == "" {
		t.Fatalf("merged registry metadata was lost: %+v", peer)
	}
	if peer.TLSFingerprint != cloudFingerprint {
		t.Fatalf("iCloud fingerprint did not replace lower-trust fingerprint: %+v", peer)
	}
	if want := []string{
		"https://192.168.1.8:8421",
		"https://peer.tail.ts.net",
		"p2p://peer",
		"relay://peer",
	}; !reflect.DeepEqual(peer.Endpoints, want) {
		t.Fatalf("merged endpoints = %v, want %v", peer.Endpoints, want)
	}
}

func TestMergeDiscoveredHostsRejectsCloudCredentialsWithoutTrustedFingerprint(t *testing.T) {
	lanFingerprint := "sha256:" + strings.Repeat("cd", 32)
	lan := []DiscoveredHost{{
		HostID:          "hostid:peer",
		Label:           "LAN Peer",
		Endpoints:       []string{"https://192.168.1.8:8421"},
		TLSFingerprint:  lanFingerprint,
		Source:          "lan",
		RequiresPairing: true,
	}}
	cloud := []DiscoveredHost{{
		HostID:         "hostid:peer",
		Label:          "Cloud Peer",
		Endpoints:      []string{"relay://peer"},
		TLSFingerprint: "invalid-cloud-fingerprint",
		Source:         "icloud",
		Token:          "must-not-cross-lan-identity",
		RecordID:       "/registry/peer",
		RelayURL:       "kong-relay://secret@relay.example:8443",
	}}

	got := MergeDiscoveredHosts("", nil, lan, cloud)
	if len(got) != 1 {
		t.Fatalf("merged discovery = %+v, want one peer", got)
	}
	peer := got[0]
	if peer.Source != "icloud" || peer.TLSFingerprint != "" ||
		peer.Token != "" || peer.RelayURL != "" {
		t.Fatalf("cloud credential used LAN identity: %+v", peer)
	}
	if want := []string{"https://192.168.1.8:8421", "relay://peer"}; !reflect.DeepEqual(peer.Endpoints, want) {
		t.Fatalf("merged endpoints = %v, want %v", peer.Endpoints, want)
	}
}

func TestMergeDiscoveredHostsRejectsCloudCredentialsWithEmptyFingerprint(t *testing.T) {
	cloud := []DiscoveredHost{{
		HostID:         "hostid:peer",
		Label:          "Cloud Peer",
		Endpoints:      []string{"relay://peer"},
		TLSFingerprint: "",
		Source:         "icloud",
		Token:          "must-not-be-used",
		RecordID:       "/registry/peer",
		RelayURL:       "kong-relay://secret@relay.example:8443",
	}}

	got := MergeDiscoveredHosts("", nil, cloud)
	if len(got) != 1 {
		t.Fatalf("merged discovery = %+v, want one peer", got)
	}
	peer := got[0]
	if peer.Source != "icloud" || peer.TLSFingerprint != "" ||
		peer.Token != "" || peer.RecordID != "" || peer.RelayURL != "" {
		t.Fatalf("empty fingerprint retained cloud credentials: %+v", peer)
	}
}

func TestMergeDiscoveredHostsCloudFirstRejectsLowerSourceSecrets(t *testing.T) {
	cloudFingerprint := "sha256:" + strings.Repeat("ef", 32)
	cloud := []DiscoveredHost{{
		HostID:         "hostid:peer",
		Label:          "Cloud Peer",
		Endpoints:      []string{"https://peer.tail.ts.net"},
		TLSFingerprint: cloudFingerprint,
		Source:         "icloud",
		Token:          "trusted-token",
		RecordID:       "/registry/peer",
		RelayURL:       "kong-relay://secret@relay.example:8443",
	}}
	lan := []DiscoveredHost{{
		HostID:          "hostid:peer",
		Label:           "LAN Peer",
		Endpoints:       []string{"https://192.168.1.8:8421"},
		TLSFingerprint:  "sha256:" + strings.Repeat("12", 32),
		Source:          "lan",
		RequiresPairing: true,
		Token:           "untrusted-lan-token",
		RecordID:        "/untrusted/lan",
		RelayURL:        "kong-relay://untrusted@relay.example:8443",
	}}

	got := MergeDiscoveredHosts("", nil, cloud, lan)
	if len(got) != 1 {
		t.Fatalf("merged discovery = %+v, want one peer", got)
	}
	peer := got[0]
	if peer.Source != "icloud" || peer.TLSFingerprint != cloudFingerprint ||
		peer.Token != "trusted-token" || peer.RelayURL == "" ||
		peer.RecordID != "/registry/peer" {
		t.Fatalf("lower source replaced cloud identity: %+v", peer)
	}
}

func TestMergeDiscoveredHostsKeepsIdentityMetadataAndSameLabelPeers(t *testing.T) {
	cloudFingerprint := "sha256:" + strings.Repeat("ab", 32)
	saved := []HostRecord{{
		ID:        "host:saved",
		HostID:    "hostid:saved",
		Label:     "Shared IP Only",
		Endpoints: []string{"https://10.0.0.9:8421"},
	}}
	cloud := []DiscoveredHost{
		{
			HostID:         "hostid:peer-a",
			Label:          "kong-dev-remote",
			Endpoints:      []string{"https://10.0.0.9:8421", "https://100.64.0.8:8421", "p2p://peer-a"},
			TLSFingerprint: cloudFingerprint,
			Source:         "icloud",
			Token:          "token-a",
			RelayURL:       "kong-relay://secret@relay.example:8443",
			RecordID:       "/registry/peer-a",
		},
		{
			HostID:         "hostid:peer-b",
			Label:          "kong-dev-remote",
			TLSFingerprint: cloudFingerprint,
			Source:         "icloud",
			Token:          "token-b",
			RelayURL:       "kong-relay://secret@relay.example:8443",
		},
	}
	lan := []DiscoveredHost{{
		HostID:          "hostid:peer-a",
		Label:           "kong-dev-remote",
		Endpoints:       []string{"https://192.168.32.28:8421"},
		Source:          "lan",
		RequiresPairing: true,
	}}

	got := MergeDiscoveredHosts("", saved, cloud, lan)
	if len(got) != 2 {
		t.Fatalf("merged discovery = %+v, want two HostID-distinct peers", got)
	}
	first, second := got[0], got[1]
	if first.HostID != "hostid:peer-a" || second.HostID != "hostid:peer-b" {
		// Sorting by label ties on HostID, so the identity set is what matters here.
		first, second = got[1], got[0]
	}
	if first.HostID != "hostid:peer-a" {
		t.Fatalf("peer A not retained: %+v", got)
	}
	if first.Token != "token-a" || first.RelayURL == "" || first.RecordID != "/registry/peer-a" {
		t.Fatalf("peer metadata was lost during source merge: %+v", first)
	}
	if !reflect.DeepEqual(first.Endpoints, []string{
		"https://192.168.32.28:8421",
		"https://10.0.0.9:8421",
		"https://100.64.0.8:8421",
		"p2p://peer-a",
	}) {
		t.Fatalf("peer endpoints = %v", first.Endpoints)
	}
	if second.HostID != "hostid:peer-b" || second.Token != "token-b" {
		t.Fatalf("same-label peer with another HostID was lost: %+v", second)
	}
}
