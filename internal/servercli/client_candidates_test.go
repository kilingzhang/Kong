//go:build !ios && !android

package servercli

import (
	"strings"
	"testing"

	"kong/internal/daemonctl"
	"kong/internal/kongd"
	"kong/internal/kongdb"
	"kong/internal/kongproto"
)

// Another of your devices is reached through this computer's server, which
// links to it with this computer's key; a server reached only by SSH is
// reached by SSH.
func TestResolveClientCandidatesReachesDeviceThroughThisServer(t *testing.T) {
	stateDir := t.TempDir()
	key := strings.Repeat("a1", 32)
	card := kongproto.NodeCard{
		Version: kongproto.NodeCardVersion,
		HostID:  "hostid:0123456789abcdef0123456789abcdef",
		Label:   "peer",
		Channels: kongproto.NodeChannelManifest{
			Tailscale: kongproto.TailscaleChannelInfo{Addrs: []string{"100.64.0.9:7843"}},
			P2P:       kongproto.P2PChannelInfo{EndpointID: key, RelayURLs: []string{"https://relay.example"}},
		},
	}
	if _, err := kongd.PutHostRecordInStateDir(stateDir, kongproto.HostRecord{
		ID:        "host:peer",
		Label:     "peer",
		HostID:    card.HostID,
		Endpoints: []string{kongproto.FormatIrohP2PEndpoint(key), "ssh://dev@peer"},
		Card:      &card,
	}); err != nil {
		t.Fatal(err)
	}

	candidates, err := resolveClientCandidates(stateDir, "peer")
	if err != nil {
		t.Fatalf("resolveClientCandidates: %v", err)
	}
	if len(candidates) != 2 || candidates[1].Endpoint != "ssh://dev@peer" {
		t.Fatalf("candidates = %+v, want this server then SSH", candidates)
	}
	c := candidates[0]
	local, err := daemonctl.ResolveConfig(daemonctl.Config{StateDir: stateDir, StageBin: true})
	if err != nil {
		t.Fatal(err)
	}
	if c.Endpoint != local.Endpoint || c.Node != "host:peer" || c.Link != nil {
		t.Fatalf("device candidate = %+v, want this server with node host:peer", c)
	}
}

func TestBuildClientOptionsRejectsHostIDEndpoint(t *testing.T) {
	_, err := buildClientOptionsForCandidate(daemonctl.Config{StateDir: t.TempDir()}, "peer", kongd.HostCandidate{
		Endpoint: "p2p://hostid:0123456789abcdef0123456789abcdef",
	})
	if err == nil || !strings.Contains(err.Error(), "not a device endpoint") {
		t.Fatalf("error = %v, want the host id endpoint rejected", err)
	}
}

func TestResolveClientCandidatesMatchesRemoteAndLocalHostID(t *testing.T) {
	stateDir := t.TempDir()
	localHostID := "hostid:fedcba9876543210fedcba9876543210"
	db, err := kongdb.OpenStateDir(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.UpsertNodeIdentity(kongdb.NodeIdentity{HostID: localHostID}); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	_ = db.Close()

	remoteHostID := "hostid:0123456789abcdef0123456789abcdef"
	deviceEP := kongproto.FormatIrohP2PEndpoint(strings.Repeat("b2", 32))
	if _, err := kongd.PutHostRecordInStateDir(stateDir, kongproto.HostRecord{
		ID:        "host:peer",
		Label:     "peer",
		HostID:    remoteHostID,
		Endpoints: []string{deviceEP},
	}); err != nil {
		t.Fatal(err)
	}

	resolvedLocal, err := daemonctl.ResolveConfig(daemonctl.Config{StateDir: stateDir, StageBin: true})
	if err != nil {
		t.Fatal(err)
	}

	for _, sel := range []string{localHostID, strings.ToUpper(localHostID)} {
		cands, err := resolveClientCandidates(stateDir, sel)
		if err != nil {
			t.Fatalf("resolveClientCandidates(local %q): %v", sel, err)
		}
		if len(cands) != 1 || cands[0].Endpoint != resolvedLocal.Endpoint || !cands[0].AutoStart {
			t.Fatalf("local HostID candidates = %+v, want Endpoint=%q AutoStart=true", cands, resolvedLocal.Endpoint)
		}
	}

	byLabel, err := resolveClientCandidates(stateDir, "peer")
	if err != nil {
		t.Fatal(err)
	}
	byHostID, err := resolveClientCandidates(stateDir, remoteHostID)
	if err != nil {
		t.Fatalf("resolveClientCandidates(remote %q): %v", remoteHostID, err)
	}
	// The device is reached through this computer's server either way.
	if len(byHostID) != 1 || len(byLabel) != 1 ||
		byHostID[0].Endpoint != resolvedLocal.Endpoint || byHostID[0].Node != "host:peer" ||
		byLabel[0].Endpoint != byHostID[0].Endpoint || byLabel[0].Node != byHostID[0].Node {
		t.Fatalf("remote HostID candidates = %+v, want match with %+v", byHostID, byLabel)
	}
}
