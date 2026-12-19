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
	const label = "p2p-peer"
	saved, _, _, err := hs.put(kongproto.HostRecord{
		HostID:    "hostid:0123456789abcdef0123456789abcdef",
		Label:     label,
		Endpoints: []string{ep},
	})
	if err != nil {
		t.Fatal(err)
	}
	if saved.Card == nil || saved.Card.DeviceKey() != key {
		t.Fatalf("saved record card = %+v, want the device key", saved.Card)
	}

	for _, selector := range []string{label, saved.ID, saved.HostID} {
		endpoint, _, err := ResolveHostSelector(dir, selector)
		if err != nil {
			t.Fatalf("resolve %q: %v", selector, err)
		}
		if endpoint != ep {
			t.Fatalf("resolve %q = %q", selector, endpoint)
		}
	}
}

func TestHostStoreRejectsEndpointsOtherThanDeviceAndSSH(t *testing.T) {
	hs := newHostStore(t.TempDir())
	for _, ep := range []string{"https://10.0.0.8:8421", "tcp://10.0.0.8:9000", "relay://peer", "p2p://hostid:abc"} {
		if _, _, _, err := hs.put(kongproto.HostRecord{Label: "peer", Endpoints: []string{ep}}); err == nil {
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
		Source:    "icloud",
	})
	if err != nil {
		t.Fatalf("seed put: %v", err)
	}

	// Editing by ID the way Settings does: no source, no host id, new label.
	edited, _, _, err := hs.put(kongproto.HostRecord{
		ID:        seeded.ID,
		Label:     "game",
		Endpoints: []string{ep},
		Disabled:  true,
	})
	if err != nil {
		t.Fatalf("edit put: %v", err)
	}
	if edited.Label != "game" || edited.Source != "icloud" {
		t.Fatalf("edit lost the label or source: %+v", edited)
	}

	// A background iCloud upsert only knows HostID and the remote label.
	synced, _, _, err := hs.put(kongproto.HostRecord{
		HostID:    "peer-game",
		Label:     "kong-game",
		Endpoints: []string{ep, "ssh://dev@game"},
		Source:    "icloud",
	})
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

	out, err := hs.list()
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(out.Hosts) != 1 {
		t.Fatalf("expected automatic sync to update in place, got %+v", out.Hosts)
	}
}

func TestHostStoreManualPutPreservesUserSource(t *testing.T) {
	dir := t.TempDir()
	hs := newHostStore(dir)
	_, ep := testKeyEndpoint("c3")

	seeded, _, _, err := hs.put(kongproto.HostRecord{
		Label:     "GPU Rig",
		Endpoints: []string{ep},
	})
	if err != nil {
		t.Fatalf("seed put: %v", err)
	}
	saved, _, _, err := hs.put(kongproto.HostRecord{
		ID:        seeded.ID,
		Label:     "Renamed GPU",
		Endpoints: []string{ep},
	})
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
	})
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
	})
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
	})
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
	})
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
		{HostID: card1.HostID, NodeCardJSON: marshalCard(card1)},
		{HostID: card2.HostID, NodeCardJSON: marshalCard(card2)},
	}, "hostid:self")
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
	})
	if err != nil {
		t.Fatalf("user edit put failed: %v", err)
	}
	if edited.Card == nil || edited.Card.Label != "Mac-mini" || !slices.Equal(edited.IrohRelayURLs, []string{"https://relay-old.example:7842/"}) {
		t.Fatalf("hs.put dropped Card or IrohRelayURLs: card=%+v relays=%q", edited.Card, edited.IrohRelayURLs)
	}

	// Re-running reconcile with unchanged cards must report changed=false and keep every edit.
	changedAgain, _ := hs.reconcileICloudPeers([]applecloud.CloudNodeEntry{
		{HostID: card1.HostID, NodeCardJSON: marshalCard(card1)},
		{HostID: card2.HostID, NodeCardJSON: marshalCard(card2)},
	}, "hostid:self")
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
		{HostID: card1Updated.HostID, NodeCardJSON: marshalCard(card1Updated)},
		{HostID: card2Renamed.HostID, NodeCardJSON: marshalCard(card2Renamed)},
	}, "hostid:self")
	if !changedUpdate {
		t.Fatal("expected reconcile after road/label change to report changed=true")
	}

	listed, err := hs.list()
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

// Two of the user's devices may share a name: saving the second keeps the
// first, and each keeps its own key.
func TestHostStoreKeepsTwoDevicesWithOneName(t *testing.T) {
	hs := newHostStore(t.TempDir())
	keyA, epA := testKeyEndpoint("a3")
	keyB, epB := testKeyEndpoint("b4")
	first, _, _, err := hs.put(kongproto.HostRecord{HostID: "mac-one", Label: "MacBook Pro", Endpoints: []string{epA}})
	if err != nil {
		t.Fatal(err)
	}
	second, _, _, err := hs.put(kongproto.HostRecord{HostID: "mac-two", Label: "MacBook Pro", Endpoints: []string{epB}})
	if err != nil {
		t.Fatalf("a second device with the same name was refused: %v", err)
	}
	if first.ID == second.ID {
		t.Fatalf("the second device replaced the first: %s", first.ID)
	}
	listed, err := hs.list()
	if err != nil {
		t.Fatal(err)
	}
	keys := map[string]bool{}
	for _, rec := range listed.Hosts {
		keys[recordDeviceKey(rec)] = true
	}
	if !keys[keyA] || !keys[keyB] || len(listed.Hosts) != 2 {
		t.Fatalf("records = %+v, want one for each key", listed.Hosts)
	}
	// A record without a key, such as one typed by its name, is still the
	// same computer as the record of that name.
	if _, _, _, err := hs.put(kongproto.HostRecord{Label: "build box", Endpoints: []string{"ssh://dev@build"}}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := hs.put(kongproto.HostRecord{Label: "Build Box", Endpoints: []string{"ssh://dev@build2"}}); err != nil {
		t.Fatalf("an edit by name was refused: %v", err)
	}
	if listed, _ := hs.list(); len(listed.Hosts) != 3 {
		t.Fatalf("an edit by name added a record: %+v", listed.Hosts)
	}
}
