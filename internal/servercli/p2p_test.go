//go:build !ios && !android

package servercli

import (
	"context"
	"strings"
	"testing"

	"kong/internal/daemonctl"
	"kong/internal/kongd"
	"kong/internal/kongdb"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/meshconn"
)

func TestConfigureP2PClientOptionsWiresIrohEndpointAndCredentials(t *testing.T) {
	stateDir := t.TempDir()
	hostID := "hostid:0123456789abcdef0123456789abcdef"
	irohID := strings.Repeat("a1", 32)
	irohEP := kongproto.FormatIrohP2PEndpoint(irohID)
	fingerprint := "sha256:" + strings.Repeat("ab", 32)
	if _, err := kongd.PutHostRecordInStateDir(stateDir, kongproto.HostRecord{
		ID:             "host:peer",
		Label:          "peer",
		HostID:         hostID,
		TLSFingerprint: fingerprint,
		Token:          "paired-token",
		Endpoints:      []string{irohEP},
	}); err != nil {
		t.Fatal(err)
	}

	var gotOpts meshconn.IrohDialOptions
	deps := p2pClientDependencies{
		dial: func(_ context.Context, opts meshconn.IrohDialOptions) (meshconn.P2PDialResult, error) {
			gotOpts = opts
			return meshconn.P2PDialResult{PathKind: "p2p"}, nil
		},
	}

	opts, err := configureP2PClientOptions(kongrpc.ClientOptions{
		Endpoint: irohEP,
	}, daemonctl.Config{StateDir: stateDir}, "peer", deps)
	if err != nil {
		t.Fatalf("configure P2P options: %v", err)
	}
	if opts.P2PDial == nil {
		t.Fatal("p2p:// endpoint did not install a P2PDial")
	}
	if opts.TLSFingerprint != fingerprint {
		t.Fatalf("TLSFingerprint = %q, want %q", opts.TLSFingerprint, fingerprint)
	}
	if opts.BearerToken != "paired-token" {
		t.Fatalf("BearerToken = %q, want paired-token", opts.BearerToken)
	}
	res, err := opts.P2PDial(t.Context())
	if err != nil {
		t.Fatalf("invoke P2PDial: %v", err)
	}
	if res.PathKind != "p2p" {
		t.Fatalf("PathKind = %q, want p2p", res.PathKind)
	}
	if gotOpts.EndpointID != irohID {
		t.Fatalf("IrohDialOptions.EndpointID = %q, want %q", gotOpts.EndpointID, irohID)
	}
}

func TestResolveClientOptionsAttachesP2PDialerForSavedIrohSelection(t *testing.T) {
	stateDir := t.TempDir()
	hostID := "hostid:0123456789abcdef0123456789abcdef"
	irohID := strings.Repeat("b2", 32)
	irohEP := kongproto.FormatIrohP2PEndpoint(irohID)
	fingerprint := "sha256:" + strings.Repeat("ab", 32)
	if _, err := kongd.PutHostRecordInStateDir(stateDir, kongproto.HostRecord{
		ID:                  "host:peer",
		Label:               "peer",
		HostID:              hostID,
		TLSFingerprint:      fingerprint,
		Token:               "paired-token",
		Endpoints:           []string{"https://stale-peer.example", irohEP},
		TransportSelections: []string{"p2p"},
	}); err != nil {
		t.Fatal(err)
	}

	opts, err := resolveClientOptions(stateDir, "peer")
	if err != nil {
		t.Fatalf("resolve client options: %v", err)
	}
	if opts.Endpoint != irohEP {
		t.Fatalf("Endpoint = %q, want %q", opts.Endpoint, irohEP)
	}
	if opts.P2PDial == nil {
		t.Fatal("saved P2P-only selection did not reach the CLI Iroh P2P dialer")
	}
	if opts.TLSFingerprint != fingerprint {
		t.Fatalf("TLSFingerprint = %q, want %q", opts.TLSFingerprint, fingerprint)
	}
}

func TestConfigureP2PClientOptionsRejectsLegacyNonIrohEndpoint(t *testing.T) {
	legacyEP := kongproto.FormatP2PEndpoint("hostid:0123456789abcdef0123456789abcdef")
	_, err := configureP2PClientOptions(kongrpc.ClientOptions{
		Endpoint: legacyEP,
	}, daemonctl.Config{StateDir: t.TempDir()}, "peer", p2pClientDependencies{})
	if err == nil || !strings.Contains(err.Error(), "not an Iroh endpoint ID") {
		t.Fatalf("error = %v, want non-Iroh rejection", err)
	}
}

func TestResolveClientCandidatesOrdersPreferredTransportsAndWiresP2P(t *testing.T) {
	stateDir := t.TempDir()
	hostID := "hostid:0123456789abcdef0123456789abcdef"
	irohID := strings.Repeat("c3", 32)
	irohEP := kongproto.FormatIrohP2PEndpoint(irohID)
	lanEP := "https://192.168.1.99:8421"
	tsEP := "https://peer.tail123.ts.net"
	fingerprint := "sha256:" + strings.Repeat("ab", 32)
	if _, err := kongd.PutHostRecordInStateDir(stateDir, kongproto.HostRecord{
		ID:             "host:peer",
		Label:          "peer",
		HostID:         hostID,
		TLSFingerprint: fingerprint,
		Token:          "paired-token",
		IrohRelayURL:   "https://relay.example.com",
		Endpoints:      []string{irohEP, tsEP, lanEP},
	}); err != nil {
		t.Fatal(err)
	}

	candidates, err := resolveClientCandidates(stateDir, "peer")
	if err != nil {
		t.Fatalf("resolveClientCandidates: %v", err)
	}
	if len(candidates) != 3 {
		t.Fatalf("expected 3 ordered candidates, got %d", len(candidates))
	}
	if candidates[0].Endpoint != lanEP || candidates[1].Endpoint != tsEP || candidates[2].Endpoint != irohEP {
		t.Fatalf("unexpected candidate order: %q, %q, %q", candidates[0].Endpoint, candidates[1].Endpoint, candidates[2].Endpoint)
	}
	if candidates[2].P2PDial == nil {
		t.Fatal("expected Iroh P2PDial attached to p2p:// fallback candidate")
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
	lanEP := "https://192.168.1.99:8421"
	if _, err := kongd.PutHostRecordInStateDir(stateDir, kongproto.HostRecord{
		ID:        "host:peer",
		Label:     "peer",
		HostID:    remoteHostID,
		Endpoints: []string{lanEP},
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
	if len(byHostID) != len(byLabel) || byHostID[0].Endpoint != lanEP || byHostID[0].Endpoint != byLabel[0].Endpoint {
		t.Fatalf("remote HostID candidates = %+v, want match with %+v", byHostID, byLabel)
	}
}
