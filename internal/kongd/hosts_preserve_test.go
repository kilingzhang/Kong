package kongd

import (
	"encoding/json"
	"kong/internal/applecloud"
	"kong/internal/kongproto"
	"slices"
	"strings"
	"testing"
)

func testKeyEndpoint(seed string) (string, string) {
	key := strings.Repeat(seed, 32)
	return key, kongproto.FormatIrohP2PEndpoint(key)
}

func TestResolveHostSelectorUsesDeviceKey(t *testing.T) {
	dir := t.TempDir()
	hs := newHostStore(dir)
	key, ep := testKeyEndpoint("a1")
	const (
		token = "host-scoped-token"
		label = "p2p-peer"
	)
	saved, _, _, err := hs.put(kongproto.HostRecord{
		HostID:    "hostid:0123456789abcdef0123456789abcdef",
		Label:     label,
		Endpoints: []string{ep},
		Token:     token,
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Card == nil || saved.Card.DeviceKey() != key {
		t.Fatalf("saved record card = %+v, want the device key", saved.Card)
	}

	for _, selector := range []string{label, saved.ID, saved.HostID} {
		endpoint, gotToken, _, err := ResolveHostSelector(dir, selector)
		if err != nil {
			t.Fatalf("resolve %q: %v", selector, err)
		}
		if endpoint != ep || gotToken != token {
			t.Fatalf("resolve %q = %q token_present=%v", selector, endpoint, gotToken != "")
		}
	}
}

func TestHostStoreRejectsEndpointsOtherThanDeviceAndSSH(t *testing.T) {
	hs := newHostStore(t.TempDir())
	for _, ep := range []string{"https://10.0.0.8:8421", "tcp://10.0.0.8:9000", "relay://peer", "p2p://hostid:abc"} {
		if _, _, _, err := hs.put(kongproto.HostRecord{Label: "peer", Endpoints: []string{ep}}, true); err == nil {
			t.Fatalf("host store accepted the endpoint %q", ep)
		}
	}
}

func TestHostStorePreservesUserEditsAgainstAutoSync(t *testing.T) {
	hs := newHostStore(t.TempDir())
	_, ep := testKeyEndpoint("b2")

	seeded, _, _, err := hs.put(kongproto.HostRecord{
		HostID:    "peer-game",
		Label:     "kong-game",
		Endpoints: []string{ep},
		Token:     "tok",
		Source:    "icloud",
	}, true)
	if err != nil {
		t.Fatalf("seed put: %v", err)
	}

	// Editing by ID the way Settings does: no source, no host id, new label.
	edited, _, _, err := hs.put(kongproto.HostRecord{
		ID:        seeded.ID,
		Label:     "game",
		Endpoints: []string{ep},
		Disabled:  true,
	}, true)
	if err != nil {
		t.Fatalf("edit put: %v", err)
	}
	if edited.Label != "game" || edited.Source != "icloud" || edited.Token != "tok" {
		t.Fatalf("edit lost the label, source or token: %+v", edited)
	}

	// A background iCloud upsert only knows HostID and the remote label.
	synced, _, _, err := hs.put(kongproto.HostRecord{
		HostID:    "peer-game",
		Label:     "kong-game",
		Endpoints: []string{ep, "ssh://dev@game"},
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
	if want := []string{ep, "ssh://dev@game"}; !slices.Equal(synced.Endpoints, want) {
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
	if public.Hosts[0].Token != "" {
		t.Fatalf("public host list leaked the token: %+v", public.Hosts[0])
	}
}

func TestHostStoreManualPutPreservesUserSource(t *testing.T) {
	dir := t.TempDir()
	hs := newHostStore(dir)
	_, ep := testKeyEndpoint("c3")

	seeded, _, _, err := hs.put(kongproto.HostRecord{
		Label:     "GPU Rig",
		Endpoints: []string{ep},
	}, true)
	if err != nil {
		t.Fatalf("seed put: %v", err)
	}
	saved, _, _, err := hs.put(kongproto.HostRecord{
		ID:        seeded.ID,
		Label:     "Renamed GPU",
		Endpoints: []string{ep},
	}, true)
	if err != nil {
		t.Fatalf("override put: %v", err)
	}
	if saved.Source != "user" {
		t.Fatalf("expected user source, got %q", saved.Source)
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
	_, ep := testKeyEndpoint("d4")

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
		Endpoints: []string{ep},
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
		Endpoints:         []string{ep},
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
		Endpoints:         []string{ep},
		RemoteDesktopMode: kongproto.RemoteDesktopModeAuto,
	}, true)
	if err != nil {
		t.Fatalf("explicit auto mode put failed: %v", err)
	}
	if autoMode.RemoteDesktopMode != kongproto.RemoteDesktopModeAuto {
		t.Fatalf("mode = %q, want auto", autoMode.RemoteDesktopMode)
	}
}

func TestReconcileICloudPeersPreservesUserSettings(t *testing.T) {
	hs := newHostStore(t.TempDir())
	macKey, macEP := testKeyEndpoint("e5")
	studioKey, _ := testKeyEndpoint("f6")

	card1 := kongproto.NodeCard{
		Version: kongproto.NodeCardVersion,
		HostID:  "hostid:peer-mac",
		Label:   "Mac-mini",
		Channels: kongproto.NodeChannelManifest{
			P2P: kongproto.P2PChannelInfo{
				EndpointID:  macKey,
				RelayURLs:   []string{"https://relay-old.example:7842/"},
				DirectAddrs: []string{"10.0.0.42:7843"},
			},
		},
	}.Normalized()

	card2 := kongproto.NodeCard{
		Version:  kongproto.NodeCardVersion,
		HostID:   "hostid:peer-studio",
		Label:    "Studio-Old",
		Channels: kongproto.NodeChannelManifest{P2P: kongproto.P2PChannelInfo{EndpointID: studioKey}},
	}.Normalized()

	marshalCard := func(c kongproto.NodeCard) string {
		t.Helper()
		b, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}

	changed, list1 := hs.reconcileICloudPeers([]applecloud.CloudNodeEntry{
		{HostID: card1.HostID, NodeCardJSON: marshalCard(card1), AccessToken: "tok-1"},
		{HostID: card2.HostID, NodeCardJSON: marshalCard(card2), AccessToken: "tok-2"},
	}, "hostid:self", nil)
	if !changed || len(list1.Hosts) != 2 {
		t.Fatalf("initial reconcile failed: changed=%v hosts=%+v", changed, list1.Hosts)
	}

	var peerMacID string
	for _, h := range list1.Hosts {
		if h.HostID == card1.HostID {
			peerMacID = h.ID
			if !slices.Equal(h.Endpoints, []string{macEP}) {
				t.Fatalf("iCloud peer endpoints = %v, want only its device endpoint", h.Endpoints)
			}
			break
		}
	}
	if peerMacID == "" {
		t.Fatal("missing peer-mac ID after initial reconcile")
	}

	edited, _, _, err := hs.put(kongproto.HostRecord{
		ID:                peerMacID,
		Label:             "GPU Rig",
		Endpoints:         []string{macEP},
		Icon:              "desktop",
		SSHAgent:          "auto",
		Disabled:          true,
		RemoteDesktopMode: kongproto.RemoteDesktopModeAppleShare,
		AppleShareAddr:    "10.0.0.42:5900",
		AppleShareUser:    "dev",
	}, true)
	if err != nil {
		t.Fatalf("user edit put failed: %v", err)
	}
	if edited.Card == nil || edited.Card.Label != "Mac-mini" || !slices.Equal(edited.IrohRelayURLs, []string{"https://relay-old.example:7842/"}) {
		t.Fatalf("hs.put dropped Card or IrohRelayURLs: card=%+v relays=%q", edited.Card, edited.IrohRelayURLs)
	}

	// Re-running reconcile with unchanged cards must report changed=false and keep every edit.
	changedAgain, _ := hs.reconcileICloudPeers([]applecloud.CloudNodeEntry{
		{HostID: card1.HostID, NodeCardJSON: marshalCard(card1), AccessToken: "tok-1"},
		{HostID: card2.HostID, NodeCardJSON: marshalCard(card2), AccessToken: "tok-2"},
	}, "hostid:self", nil)
	if changedAgain {
		t.Fatal("expected reconcile with unchanged cards to report changed=false")
	}

	// Simulate a road change on peer-mac (same remote label) and a hostname rename on unrenamed peer-studio.
	card1Updated := card1
	card1Updated.Channels.P2P.DirectAddrs = []string{"10.0.0.99:7843"}
	card1Updated = card1Updated.Normalized()
	card2Renamed := card2
	card2Renamed.Label = "Studio-New"
	card2Renamed = card2Renamed.Normalized()

	changedUpdate, _ := hs.reconcileICloudPeers([]applecloud.CloudNodeEntry{
		{HostID: card1Updated.HostID, NodeCardJSON: marshalCard(card1Updated), AccessToken: "tok-1"},
		{HostID: card2Renamed.HostID, NodeCardJSON: marshalCard(card2Renamed), AccessToken: "tok-2"},
	}, "hostid:self", nil)
	if !changedUpdate {
		t.Fatal("expected reconcile after road/label change to report changed=true")
	}

	listed, err := hs.list(true)
	if err != nil {
		t.Fatalf("hs.list: %v", err)
	}
	var gotMac, gotStudio *kongproto.HostRecord
	for i := range listed.Hosts {
		switch listed.Hosts[i].HostID {
		case card1.HostID:
			gotMac = &listed.Hosts[i]
		case card2.HostID:
			gotStudio = &listed.Hosts[i]
		}
	}
	if gotMac == nil {
		t.Fatal("missing peer-mac after update reconcile")
	}
	if gotMac.Label != "GPU Rig" {
		t.Fatalf("reconcile overwrote custom label: got %q, want %q", gotMac.Label, "GPU Rig")
	}
	if gotMac.Icon != edited.Icon || gotMac.SSHAgent != edited.SSHAgent || !gotMac.Disabled {
		t.Fatalf("reconcile lost basic edits: icon=%q sshAgent=%q disabled=%v", gotMac.Icon, gotMac.SSHAgent, gotMac.Disabled)
	}
	if gotMac.RemoteDesktopMode != kongproto.RemoteDesktopModeAppleShare ||
		gotMac.AppleShareAddr != "10.0.0.42:5900" || gotMac.AppleShareUser != "dev" {
		t.Fatalf("reconcile lost remote desktop settings: mode=%q addr=%q user=%q",
			gotMac.RemoteDesktopMode, gotMac.AppleShareAddr, gotMac.AppleShareUser)
	}
	if gotMac.Card == nil || !slices.Contains(gotMac.Card.Channels.P2P.DirectAddrs, "10.0.0.99:7843") {
		t.Fatalf("reconcile did not update the device's roads: %+v", gotMac.Card)
	}
	if gotStudio == nil || gotStudio.Label != "Studio-New" {
		t.Fatalf("expected unrenamed iCloud peer to follow remote rename to Studio-New, got %+v", gotStudio)
	}
}
