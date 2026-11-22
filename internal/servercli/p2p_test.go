//go:build !ios && !android

package servercli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kong/internal/kongd"
)

func TestConfigureP2PClientOptionsWiresIrohEndpointAndCredentials(t *testing.T) {
	stateDir := t.TempDir()
	hostID := "hostid:0123456789abcdef0123456789abcdef"
	irohID := strings.Repeat("a1", 32)
	irohEP := kongd.FormatIrohP2PEndpoint(irohID)
	fingerprint := "sha256:" + strings.Repeat("ab", 32)
	writeP2PHostTOML(t, stateDir, hostID, irohEP, fingerprint, "paired-token")

	var gotOpts kongd.IrohDialOptions
	deps := p2pClientDependencies{
		dial: func(_ context.Context, opts kongd.IrohDialOptions) (kongd.P2PDialResult, error) {
			gotOpts = opts
			return kongd.P2PDialResult{PathKind: "p2p"}, nil
		},
	}

	opts, err := configureP2PClientOptions(kongd.ClientOptions{
		Endpoint: irohEP,
	}, kongd.Config{StateDir: stateDir}, "peer", deps)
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
	irohEP := kongd.FormatIrohP2PEndpoint(irohID)
	fingerprint := "sha256:" + strings.Repeat("ab", 32)
	store := map[string]any{
		"version": 1,
		"records": []map[string]any{{
			"id":                   "host:peer",
			"label":                "peer",
			"host_id":              hostID,
			"tls_fingerprint":      fingerprint,
			"token":                "paired-token",
			"endpoints":            []string{"https://stale-peer.example", irohEP},
			"transport_selections": []string{"p2p"},
		}},
	}
	payload, err := json.Marshal(store)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, "hosts.json"), payload, 0600); err != nil {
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
	legacyEP := kongd.FormatP2PEndpoint("hostid:0123456789abcdef0123456789abcdef")
	_, err := configureP2PClientOptions(kongd.ClientOptions{
		Endpoint: legacyEP,
	}, kongd.Config{StateDir: t.TempDir()}, "peer", p2pClientDependencies{})
	if err == nil || !strings.Contains(err.Error(), "not an Iroh endpoint ID") {
		t.Fatalf("error = %v, want non-Iroh rejection", err)
	}
}

func TestResolveClientCandidatesOrdersPreferredTransportsAndWiresP2P(t *testing.T) {
	stateDir := t.TempDir()
	hostID := "hostid:0123456789abcdef0123456789abcdef"
	irohID := strings.Repeat("c3", 32)
	irohEP := kongd.FormatIrohP2PEndpoint(irohID)
	lanEP := "https://192.168.1.99:8421"
	tsEP := "https://peer.tail123.ts.net"
	fingerprint := "sha256:" + strings.Repeat("ab", 32)
	store := map[string]any{
		"version": 1,
		"records": []map[string]any{{
			"id":              "host:peer",
			"label":           "peer",
			"host_id":         hostID,
			"tls_fingerprint": fingerprint,
			"token":           "paired-token",
			"iroh_relay_url":  "https://relay.example.com",
			"endpoints":       []string{irohEP, tsEP, lanEP},
		}},
	}
	payload, err := json.Marshal(store)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, "hosts.json"), payload, 0600); err != nil {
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

func writeP2PHostTOML(t *testing.T, stateDir, hostID, endpoint, fingerprint, token string) {
	t.Helper()
	var b strings.Builder
	b.WriteString("[[hosts]]\n")
	b.WriteString("id = \"host:peer\"\n")
	b.WriteString("label = \"peer\"\n")
	b.WriteString("host_id = \"")
	b.WriteString(hostID)
	b.WriteString("\"\n")
	if fingerprint != "" {
		b.WriteString("tls_fingerprint = \"")
		b.WriteString(fingerprint)
		b.WriteString("\"\n")
	}
	if token != "" {
		b.WriteString("token = \"")
		b.WriteString(token)
		b.WriteString("\"\n")
	}
	b.WriteString("endpoints = [\"")
	b.WriteString(endpoint)
	b.WriteString("\"]\n")
	if err := os.WriteFile(filepath.Join(stateDir, "hosts.toml"), []byte(b.String()), 0600); err != nil {
		t.Fatal(err)
	}
}
