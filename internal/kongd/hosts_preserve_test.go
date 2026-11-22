package kongd

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestHostsApplyRegistryRequiresLocalTrustedCaller(t *testing.T) {
	uid := os.Getuid()
	local := Principal{Kind: "peer", Transport: "unix", UID: &uid}
	internal := Principal{Kind: "system", Transport: "internal"}
	owner := Principal{Kind: "tailscale_owner", Transport: "tsnet"}
	if !canApplyRegistryHosts(local) || !canApplyRegistryHosts(internal) {
		t.Fatal("local and internal callers must be able to apply registry updates")
	}
	if canApplyRegistryHosts(owner) || canApplyRegistryHosts(Principal{Kind: "paired_bearer", Transport: "tsnet"}) {
		t.Fatal("remote principals must not be able to apply registry updates")
	}
}

func TestResolveHostSelectorUsesP2PHostIdentity(t *testing.T) {
	dir := t.TempDir()
	hs := newHostStore(dir)
	const (
		hostID = "hostid:0123456789abcdef0123456789abcdef"
		token  = "host-scoped-token"
		label  = "p2p-peer"
	)
	saved, _, _, err := hs.put(HostRecord{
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

	seeded, _, _, err := hs.put(HostRecord{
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
	edited, _, _, err := hs.put(HostRecord{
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
	synced, _, _, err := hs.put(HostRecord{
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

func TestHostStoreDeclarativeOverrideStillBecomesUser(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "hosts.toml"), []byte(`
[[hosts]]
label = "GPU Rig"
endpoints = ["https://gpu.tail.ts.net"]
`), 0600); err != nil {
		t.Fatalf("write hosts.toml: %v", err)
	}
	hs := newHostStore(dir)

	listed, err := hs.list(true)
	if err != nil || len(listed.Hosts) != 1 || listed.Hosts[0].Source != "declarative" {
		t.Fatalf("expected declarative host, err=%v out=%+v", err, listed.Hosts)
	}
	saved, _, _, err := hs.put(HostRecord{
		ID:        listed.Hosts[0].ID,
		Label:     "Renamed GPU",
		Endpoints: []string{"https://gpu.tail.ts.net"},
	}, true)
	if err != nil {
		t.Fatalf("override put: %v", err)
	}
	if saved.Source != "user" {
		t.Fatalf("expected declarative override to become user, got %q", saved.Source)
	}
}

func TestHostStoreRegistrySyncOnlyUpdatesExplicitImports(t *testing.T) {
	dir := t.TempDir()
	hs := newHostStore(dir)
	oldFingerprint := "sha256:" + strings.Repeat("a", 64)
	newFingerprint := "sha256:" + strings.Repeat("b", 64)
	oldRelayURL := "kong-relay://old-secret@relay.example:8443"
	newRelayURL := "kong-relay://new-secret@relay.example:8443"

	manual, _, _, err := hs.put(HostRecord{
		ID:        "host:manual-peer",
		HostID:    "hostid:manual",
		Label:     "Manual Peer",
		Endpoints: []string{"https://192.168.1.9:8421"},
		Source:    "user",
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, changed, err := hs.applyRegistry(HostRecord{
		ID:             manual.ID,
		HostID:         manual.HostID,
		Label:          "Cloud Rename",
		Endpoints:      []string{"https://peer.tail.ts.net"},
		TLSFingerprint: newFingerprint,
	}, false, true); err != nil || changed {
		t.Fatalf("manual host was changed by registry sync: changed=%v err=%v", changed, err)
	}

	imported, _, _, err := hs.put(HostRecord{
		HostID:              "hostid:peer",
		Label:               "Custom Peer",
		Endpoints:           []string{"https://192.168.1.8:8421"},
		TLSFingerprint:      oldFingerprint,
		Token:               "old-token",
		RelayURL:            oldRelayURL,
		Disabled:            true,
		Source:              "tailscale",
		RegistryManaged:     true,
		RegistryAccount:     "account-a",
		TransportSelections: []string{"lan"},
	}, true)
	if err != nil {
		t.Fatal(err)
	}

	updated, _, changed, err := hs.applyRegistry(HostRecord{
		ID:                             imported.ID,
		HostID:                         imported.HostID,
		Label:                          "Cloud Label",
		Endpoints:                      []string{"https://192.168.1.8:8421", "https://peer.tail.ts.net", "p2p://peer", "relay://peer"},
		TLSFingerprint:                 newFingerprint,
		Token:                          "new-token",
		RelayURL:                       newRelayURL,
		SSHAgent:                       "ssh-agent:forward",
		RegistryAccount:                "account-a",
		RegistryCredentialVersion:      "v2",
		RegistryCredentialIssuedAtUnix: 200,
	}, true, true)
	if err != nil {
		t.Fatal(err)
	}
	if !changed || updated.ID != imported.ID || updated.Label != "Custom Peer" || !updated.Disabled {
		t.Fatalf("registry sync lost local fields: imported=%+v updated=%+v changed=%v", imported, updated, changed)
	}
	if !slices.Equal(updated.Endpoints, []string{"https://192.168.1.8:8421"}) ||
		updated.TLSFingerprint != newFingerprint ||
		updated.Token != "new-token" ||
		updated.RelayURL != newRelayURL ||
		updated.Source != "icloud" {
		t.Fatalf("registry full update = %+v", updated)
	}

	edited, _, _, err := hs.put(HostRecord{
		ID:                  updated.ID,
		Label:               "Renamed Peer",
		Endpoints:           slices.Clone(updated.Endpoints),
		Disabled:            updated.Disabled,
		RegistryManaged:     true,
		TransportSelections: slices.Clone(updated.TransportSelections),
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	if edited.Label != "Renamed Peer" || edited.TLSFingerprint != newFingerprint || edited.Token != "new-token" || edited.RelayURL != newRelayURL {
		t.Fatalf("normal edit lost credentials: %+v", edited)
	}

	rotated, rotatedList, changed, err := hs.applyRegistry(HostRecord{
		ID:              edited.ID,
		HostID:          edited.HostID,
		Endpoints:       []string{"https://192.168.1.8:8421", "relay://peer"},
		TLSFingerprint:  "sha256:" + strings.Repeat("c", 64),
		RegistryAccount: "account-a",
	}, true, true)
	if err != nil || !changed {
		t.Fatalf("identity rotation: changed=%v err=%v", changed, err)
	}
	if rotated.Token != "" || rotated.RelayURL != "" || rotated.Label != "Renamed Peer" || !rotated.Disabled {
		t.Fatalf("old secrets survived identity rotation: %+v", rotated)
	}
	if !rotatedList.PublicChanged {
		t.Fatal("identity rotation did not mark the public registry card as changed")
	}

	lateCredential, lateList, changed, err := hs.applyRegistry(HostRecord{
		ID:                             rotated.ID,
		HostID:                         rotated.HostID,
		Endpoints:                      []string{"https://192.168.1.8:8421", "relay://peer"},
		TLSFingerprint:                 rotated.TLSFingerprint,
		Token:                          "rotated-token",
		RelayURL:                       newRelayURL,
		RegistryAccount:                "account-a",
		RegistryCredentialVersion:      "v2",
		RegistryCredentialIssuedAtUnix: 200,
	}, true, true)
	if err != nil || !changed || lateCredential.Token != "rotated-token" || lateCredential.RelayURL != newRelayURL {
		t.Fatalf("late credential update = %+v changed=%v err=%v", lateCredential, changed, err)
	}
	if lateList.PublicChanged {
		t.Fatal("credential-only update triggered a public host directory change")
	}

	staleRelayURL := "kong-relay://stale-secret@relay.example:8443"
	staleCredential, staleList, changed, err := hs.applyRegistry(HostRecord{
		ID:                             lateCredential.ID,
		HostID:                         lateCredential.HostID,
		Endpoints:                      []string{"https://192.168.1.8:8421", "relay://peer"},
		TLSFingerprint:                 lateCredential.TLSFingerprint,
		Token:                          "stale-token",
		RelayURL:                       staleRelayURL,
		RegistryAccount:                "account-a",
		RegistryCredentialVersion:      "v1",
		RegistryCredentialIssuedAtUnix: 100,
	}, true, true)
	if err != nil || changed || staleList.PublicChanged {
		t.Fatalf("stale grant changed host state: changed=%v publicChanged=%v err=%v", changed, staleList.PublicChanged, err)
	}
	if staleCredential.Token != lateCredential.Token ||
		staleCredential.RelayURL != lateCredential.RelayURL ||
		staleCredential.RegistryCredentialVersion != "v2" ||
		staleCredential.RegistryCredentialIssuedAtUnix != 200 {
		t.Fatalf("stale grant partially replaced accepted credential: %+v", staleCredential)
	}

	sameTimeConflict, sameTimeList, changed, err := hs.applyRegistry(HostRecord{
		ID:                             lateCredential.ID,
		HostID:                         lateCredential.HostID,
		Endpoints:                      []string{"https://192.168.1.8:8421", "relay://peer"},
		TLSFingerprint:                 lateCredential.TLSFingerprint,
		Token:                          "fqjzb-aymvu",
		RelayURL:                       staleRelayURL,
		RegistryAccount:                "account-a",
		RegistryCredentialVersion:      "v2-conflict",
		RegistryCredentialIssuedAtUnix: 200,
	}, true, true)
	if err != nil || changed || sameTimeList.PublicChanged {
		t.Fatalf("same-time conflicting grant changed host state: changed=%v publicChanged=%v err=%v",
			changed, sameTimeList.PublicChanged, err)
	}
	if sameTimeConflict.Token != lateCredential.Token ||
		sameTimeConflict.RelayURL != lateCredential.RelayURL ||
		sameTimeConflict.RegistryCredentialVersion != "v2" ||
		sameTimeConflict.RegistryCredentialIssuedAtUnix != 200 {
		t.Fatalf("same-time conflicting grant replaced accepted credential: %+v", sameTimeConflict)
	}

	revokedRelay, _, changed, err := hs.applyRegistry(HostRecord{
		ID:              lateCredential.ID,
		HostID:          lateCredential.HostID,
		Endpoints:       []string{"https://192.168.1.8:8421"},
		TLSFingerprint:  lateCredential.TLSFingerprint,
		Token:           lateCredential.Token,
		RegistryAccount: lateCredential.RegistryAccount,
	}, false, true)
	if err != nil || !changed || revokedRelay.RelayURL != "" || slices.Contains(revokedRelay.Endpoints, "relay://peer") {
		t.Fatalf("revoked relay survived: %+v changed=%v err=%v", revokedRelay, changed, err)
	}

	reloaded, err := newHostStore(dir).list(true)
	if err != nil {
		t.Fatal(err)
	}
	if len(reloaded.Hosts) != 2 {
		t.Fatalf("persisted hosts = %+v, want manual and one explicit import", reloaded.Hosts)
	}
	var persisted *HostRecord
	for i := range reloaded.Hosts {
		if reloaded.Hosts[i].ID == imported.ID {
			persisted = &reloaded.Hosts[i]
			break
		}
	}
	if persisted == nil || persisted.RelayURL != "" || persisted.Token != "rotated-token" || persisted.Label != "Renamed Peer" {
		t.Fatalf("persisted registry import = %+v", persisted)
	}

	if _, _, _, err := hs.remove(imported.ID, "", true); err != nil {
		t.Fatal(err)
	}
	if _, _, changed, err := hs.applyRegistry(HostRecord{
		ID:             imported.ID,
		HostID:         imported.HostID,
		Endpoints:      []string{"https://192.168.1.8:8421"},
		TLSFingerprint: newFingerprint,
	}, true, true); err != nil || changed {
		t.Fatalf("removed import was recreated: changed=%v err=%v", changed, err)
	}
}
