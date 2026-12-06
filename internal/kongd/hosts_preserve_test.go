package kongd

import (
	"kong/internal/kongproto"
	"slices"
	"testing"
)

func TestResolveHostSelectorUsesP2PHostIdentity(t *testing.T) {
	dir := t.TempDir()
	hs := newHostStore(dir)
	const (
		hostID = "hostid:0123456789abcdef0123456789abcdef"
		token  = "host-scoped-token"
		label  = "p2p-peer"
	)
	saved, _, _, err := hs.put(kongproto.HostRecord{
		HostID:              hostID,
		Label:               label,
		Endpoints:           []string{"https://peer.example:8421"},
		Token:               token,
		TransportSelections: []string{"p2p"},
	}, true)
	if err != nil {
		t.Fatal(err)
	}

	for _, selector := range []string{label, saved.ID} {
		endpoint, gotToken, _, err := ResolveHostSelector(dir, selector)
		if err != nil {
			t.Fatalf("resolve %q: %v", selector, err)
		}
		if endpoint != "p2p://0123456789abcdef0123456789abcdef" || gotToken != token {
			t.Fatalf("resolve %q = %q token_present=%v", selector, endpoint, gotToken != "")
		}
	}
}

func TestHostStorePreservesUserEditsAgainstAutoSync(t *testing.T) {
	hs := newHostStore(t.TempDir())

	seeded, _, _, err := hs.put(kongproto.HostRecord{
		HostID:    "peer-game",
		Label:     "kong-game",
		Endpoints: []string{"https://10.0.0.231:8421"},
		Token:     "tok",
		RelayURL:  "kong-relay://relay-token@relay.example:8443",
		Source:    "icloud",
	}, true)
	if err != nil {
		t.Fatalf("seed put: %v", err)
	}

	// Editing by ID the way Settings does: no source, no host id, new label.
	edited, _, _, err := hs.put(kongproto.HostRecord{
		ID:        seeded.ID,
		Label:     "game",
		Endpoints: []string{"https://10.0.0.231:8421"},
		Disabled:  true,
	}, true)
	if err != nil {
		t.Fatalf("edit put: %v", err)
	}
	if edited.Label != "game" {
		t.Fatalf("expected rename to stick, got %q", edited.Label)
	}
	if edited.Source != "icloud" {
		t.Fatalf("expected source preserved on edit, got %q", edited.Source)
	}
	if edited.Token != "tok" {
		t.Fatalf("expected token preserved on edit, got %q", edited.Token)
	}
	if edited.RelayURL != "kong-relay://relay-token@relay.example:8443" {
		t.Fatalf("expected relay credential preserved on edit, got %q", edited.RelayURL)
	}

	// A background iCloud upsert only knows HostID and the remote label.
	synced, _, _, err := hs.put(kongproto.HostRecord{
		HostID:    "peer-game",
		Label:     "kong-game",
		Endpoints: []string{"https://10.0.0.231:8421", "https://game.tail.ts.net"},
		Token:     "tok",
		Source:    "icloud",
	}, true)
	if err != nil {
		t.Fatalf("auto sync put: %v", err)
	}
	if synced.Label != "game" {
		t.Fatalf("auto sync overwrote the custom label: %q", synced.Label)
	}
	if synced.Source != "icloud" {
		t.Fatalf("auto sync overwrote the source: %q", synced.Source)
	}
	if !synced.Disabled {
		t.Fatal("auto sync re-enabled a host the user disconnected")
	}
	wantEPs := []string{"https://10.0.0.231:8421", "https://game.tail.ts.net"}
	if !slices.Equal(synced.Endpoints, wantEPs) {
		t.Fatalf("unexpected endpoints after sync: %+v", synced.Endpoints)
	}

	out, err := hs.list(true)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(out.Hosts) != 1 {
		t.Fatalf("expected automatic sync to update in place, got %+v", out.Hosts)
	}
	public, err := hs.list(false)
	if err != nil {
		t.Fatalf("public list: %v", err)
	}
	if public.Hosts[0].Token != "" || public.Hosts[0].RelayURL != "" {
		t.Fatalf("public host list leaked connection secrets: %+v", public.Hosts[0])
	}
}

func TestHostStoreManualPutPreservesUserSource(t *testing.T) {
	dir := t.TempDir()
	hs := newHostStore(dir)

	seeded, _, _, err := hs.put(kongproto.HostRecord{
		Label:     "GPU Rig",
		Endpoints: []string{"https://gpu.tail.ts.net"},
	}, true)
	if err != nil {
		t.Fatalf("seed put: %v", err)
	}
	saved, _, _, err := hs.put(kongproto.HostRecord{
		ID:        seeded.ID,
		Label:     "Renamed GPU",
		Endpoints: []string{"https://gpu.tail.ts.net"},
	}, true)
	if err != nil {
		t.Fatalf("override put: %v", err)
	}
	if saved.Source != "user" {
		t.Fatalf("expected user source, got %q", saved.Source)
	}
}

func TestHostStorePreservesRouteAndP2PPolicies(t *testing.T) {
	hs := newHostStore(t.TempDir())
	seeded, _, _, err := hs.put(kongproto.HostRecord{
		HostID:    "peer-route",
		Label:     "route-peer",
		Endpoints: []string{"https://10.1.1.9:8421"},
		Token:     "tok",
		Source:    "icloud",
		RoutePolicy: kongproto.HostRoutePolicy{
			Mode:    kongproto.HostRouteModeFixed,
			Channel: kongproto.HostRouteChannelP2P,
		},
		P2PPolicy: kongproto.HostP2PPolicy{
			Mode:     kongproto.HostP2PRouteModeRelayOnly,
			RelayURL: "https://relay-a.example:7842/",
		},
	}, true)
	if err != nil {
		t.Fatalf("seed put: %v", err)
	}

	// An iCloud refresh knows nothing about this device's local route choice.
	synced, _, _, err := hs.put(kongproto.HostRecord{
		HostID:    "peer-route",
		Label:     "route-peer",
		Endpoints: []string{"https://10.1.1.9:8421", "https://route-peer.tail.ts.net"},
		Token:     "tok",
		Source:    "icloud",
	}, true)
	if err != nil {
		t.Fatalf("sync put: %v", err)
	}
	if synced.RoutePolicy != seeded.RoutePolicy {
		t.Fatalf("sync overwrote route policy: %+v", synced.RoutePolicy)
	}
	if synced.P2PPolicy != seeded.P2PPolicy {
		t.Fatalf("sync overwrote P2P policy: %+v", synced.P2PPolicy)
	}

	// An explicit user edit must replace both policies.
	updated, _, _, err := hs.put(kongproto.HostRecord{
		ID:          seeded.ID,
		Label:       "route-peer",
		Endpoints:   []string{"https://10.1.1.9:8421"},
		RoutePolicy: kongproto.HostRoutePolicy{Mode: kongproto.HostRouteModeAuto},
		P2PPolicy:   kongproto.HostP2PPolicy{Mode: kongproto.HostP2PRouteModeAuto},
	}, true)
	if err != nil {
		t.Fatalf("update put: %v", err)
	}
	if updated.RoutePolicy.FixedChannel() != "" {
		t.Fatalf("expected auto route after explicit update, got %+v", updated.RoutePolicy)
	}
	if updated.P2PPolicy.RelayOnly() {
		t.Fatalf("expected auto P2P after explicit update, got %+v", updated.P2PPolicy)
	}
}

func TestFilterSelfHostRecords(t *testing.T) {
	in := []kongproto.HostRecord{
		{ID: "host:self", HostID: "hostid:abc", Label: "dev-remote"},
		{ID: "host:peer", HostID: "hostid:def", Label: "dev"},
		{ID: "host:noid", Label: "lab-pc-01"},
	}
	got := filterSelfHostRecords(in, "HOSTID:ABC")
	if len(got) != 2 || got[0].ID != "host:peer" || got[1].ID != "host:noid" {
		t.Fatalf("filterSelfHostRecords() = %+v, want peer + noid", got)
	}
}

func TestHostStorePreservesRemoteDesktopModeAndAllowsAppleShareOnly(t *testing.T) {
	hs := newHostStore(t.TempDir())

	saved, _, _, err := hs.put(kongproto.HostRecord{
		Label:             "Mac mini Screen Sharing",
		RemoteDesktopMode: kongproto.RemoteDesktopModeAppleShare,
		AppleShareAddr:    "10.0.0.42:5900",
		AppleShareUser:    "dev",
	}, true)
	if err != nil {
		t.Fatalf("apple-only put failed: %v", err)
	}
	if saved.RemoteDesktopMode != kongproto.RemoteDesktopModeAppleShare || saved.AppleShareAddr != "10.0.0.42:5900" || saved.AppleShareUser != "dev" {
		t.Fatalf("unexpected saved record: %+v", saved)
	}

	// Subsequent update leaving Apple Share fields empty must preserve them.
	updated, _, _, err := hs.put(kongproto.HostRecord{
		ID:        saved.ID,
		Label:     "Mac mini",
		Endpoints: []string{"https://10.0.0.42:8421"},
	}, true)
	if err != nil {
		t.Fatalf("partial put failed: %v", err)
	}
	if updated.RemoteDesktopMode != kongproto.RemoteDesktopModeAppleShare || updated.AppleShareAddr != "10.0.0.42:5900" || updated.AppleShareUser != "dev" {
		t.Fatalf("expected appleshare prefs preserved, got %+v", updated)
	}

	// Explicit mode change to kong overrides appleshare.
	switched, _, _, err := hs.put(kongproto.HostRecord{
		ID:                saved.ID,
		Label:             "Mac mini",
		Endpoints:         []string{"https://10.0.0.42:8421"},
		RemoteDesktopMode: kongproto.RemoteDesktopModeKong,
	}, true)
	if err != nil {
		t.Fatalf("explicit kong mode put failed: %v", err)
	}
	if switched.RemoteDesktopMode != kongproto.RemoteDesktopModeKong {
		t.Fatalf("mode = %q, want kong", switched.RemoteDesktopMode)
	}

	autoMode, _, _, err := hs.put(kongproto.HostRecord{
		ID:                saved.ID,
		Label:             "Mac mini",
		Endpoints:         []string{"https://10.0.0.42:8421"},
		RemoteDesktopMode: kongproto.RemoteDesktopModeAuto,
	}, true)
	if err != nil {
		t.Fatalf("explicit auto mode put failed: %v", err)
	}
	if autoMode.RemoteDesktopMode != kongproto.RemoteDesktopModeAuto {
		t.Fatalf("mode = %q, want auto", autoMode.RemoteDesktopMode)
	}
}
