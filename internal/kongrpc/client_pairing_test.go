package kongrpc

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/kongproto"
	"kong/internal/transport/meshconn"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// pairingTestServer serves handler on a local socket and returns a link
// resolver that reaches it for the device key want.
func pairingTestServer(t *testing.T, want string, handler http.HandlerFunc) (LinkResolver, *atomic.Int32) {
	t.Helper()
	dir, err := os.MkdirTemp("", "kpair")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: handler}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	var dials atomic.Int32
	return func(_ context.Context, dev meshconn.Device) (meshconn.Link, func(), error) {
		if dev.Key != want {
			t.Errorf("link asked for device %q, want %q", dev.Key, want)
		}
		dials.Add(1)
		return meshconn.LocalLink(sock), func() {}, nil
	}, &dials
}

func pairingTestCard(key, hostID, label string) kongproto.NodeCard {
	return kongproto.NodeCard{
		Version: kongproto.NodeCardVersion,
		HostID:  hostID,
		Label:   label,
		Channels: kongproto.NodeChannelManifest{
			Tailscale: kongproto.TailscaleChannelInfo{Addrs: []string{"100.64.0.10:7843"}},
			P2P:       kongproto.P2PChannelInfo{EndpointID: key, RelayURLs: []string{"https://relay.example"}},
		},
	}
}

func TestPairingBundleEncodeParseAndExchangeOverLink(t *testing.T) {
	nonce := strings.Repeat("a", 64)
	credential := strings.Repeat("b", 64)
	key := strings.Repeat("c4", 32)
	card := pairingTestCard(key, "host-studio-1", "Studio Mac")

	links, dials := pairingTestServer(t, key, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.RequestURI() != "/api/pair/exchange" {
			http.NotFound(w, r)
			return
		}
		var in kongproto.PairExchangeInput
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		if in.Token != nonce && in.PIN != "123456" {
			http.Error(w, "invalid or expired", http.StatusForbidden)
			return
		}
		if in.Label != "Kong Mobile" {
			t.Errorf("label = %q", in.Label)
		}
		_ = json.NewEncoder(w).Encode(kongproto.PairExchangeResult{Token: credential, Card: card})
	})

	code, err := EncodePairingCode(kongproto.PairingBundle{HostID: "host-studio-1", Label: "Studio Mac", Token: nonce, Card: &card})
	if err != nil {
		t.Fatalf("EncodePairingCode: %v", err)
	}
	if !strings.HasPrefix(code, "kong://pair?b=") {
		t.Fatalf("unexpected pairing code format: %q", code)
	}
	parsed, err := ParsePairingCode(code)
	if err != nil {
		t.Fatalf("ParsePairingCode(deep link): %v", err)
	}
	if parsed.HostID != "host-studio-1" || parsed.Card == nil || parsed.Card.DeviceKey() != key {
		t.Fatalf("unexpected parsed bundle: %+v", parsed)
	}
	bare := strings.TrimPrefix(code, "kong://pair?b=")
	if parsedBare, err := ParsePairingCode("  " + bare + "\n"); err != nil || parsedBare.Token != nonce {
		t.Fatalf("ParsePairingCode(bare): parsed=%+v err=%v", parsedBare, err)
	}

	rec, err := exchangePairingBundle(context.Background(), parsed, "Kong Mobile", nil, links)
	if err != nil {
		t.Fatalf("exchangePairingBundle: %v", err)
	}
	if rec.HostID != "host-studio-1" || rec.Label != "Studio Mac" || rec.Token != credential {
		t.Fatalf("unexpected exchanged HostRecord: %+v", rec)
	}
	if len(rec.Endpoints) != 1 || rec.Endpoints[0] != kongproto.FormatIrohP2PEndpoint(key) || rec.Card.DeviceKey() != key {
		t.Fatalf("paired record does not name the device by its key: %+v", rec)
	}

	bad := parsed
	bad.Token = strings.Repeat("d", 64)
	if _, err := exchangePairingBundle(context.Background(), bad, "Kong Mobile", nil, links); !errors.Is(err, ErrPairingRejected) {
		t.Fatalf("expected ErrPairingRejected, got %v", err)
	}

	pinRec, err := exchangePairingPIN(context.Background(), card, "123456", "Kong Mobile", nil, links)
	if err != nil || pinRec.Token != credential || pinRec.HostID != "host-studio-1" {
		t.Fatalf("exchangePairingPIN: rec=%+v err=%v", pinRec, err)
	}
	if _, err := exchangePairingPIN(context.Background(), card, "12345x", "Kong Mobile", nil, links); !errors.Is(err, ErrPairingRejected) {
		t.Fatalf("malformed PIN error = %v, want ErrPairingRejected", err)
	}
	if got := dials.Load(); got != 3 {
		t.Fatalf("link dials = %d, want one per well-formed exchange", got)
	}
}

// The link proved the key the device was introduced by, so a card naming
// another key in the reply cannot redirect the paired record.
func TestPairedRecordKeepsIntroducedDeviceKey(t *testing.T) {
	introducedKey := strings.Repeat("e5", 32)
	otherKey := strings.Repeat("f6", 32)
	rec := buildPairedHostRecord(kongproto.PairExchangeResult{
		Token: strings.Repeat("b", 64),
		Card:  pairingTestCard(otherKey, "host-x", "Other"),
	}, pairingTestCard(introducedKey, "host-x", "Studio"))
	if rec.Card.DeviceKey() != introducedKey || rec.Endpoints[0] != kongproto.FormatIrohP2PEndpoint(introducedKey) {
		t.Fatalf("paired record = %+v, want the introduced key %s", rec, introducedKey)
	}
}

func TestParsePairingCodeAndValidateRemoteEndpointRejections(t *testing.T) {
	for _, bad := range []string{
		"",
		"https://host/#pair=" + strings.Repeat("a", 64),
		"kong://pair?url=https://host/#pair=" + strings.Repeat("a", 64),
		"kong://pair?b=not-valid-base64",
	} {
		if _, err := ParsePairingCode(bad); !errors.Is(err, ErrInvalidPairing) {
			t.Errorf("ParsePairingCode(%q) = %v, want ErrInvalidPairing", bad, err)
		}
	}
	nonce := strings.Repeat("a", 64)
	keyless := pairingTestCard("", "host-a", "A")
	if _, err := EncodePairingCode(kongproto.PairingBundle{Token: nonce, Card: &keyless}); !errors.Is(err, ErrInvalidPairing) {
		t.Fatalf("a card without a device key encoded: %v", err)
	}
	if _, err := EncodePairingCode(kongproto.PairingBundle{Token: nonce}); !errors.Is(err, ErrInvalidPairing) {
		t.Fatalf("a bundle without a card encoded: %v", err)
	}
	key := strings.Repeat("ab", 32)
	for _, endpoint := range []string{"", "unix:///path", "ssh://host", "https://host", "tcp://host:8080", "p2p://hostid:abc"} {
		if err := kongproto.ValidateRemoteEndpoint(endpoint); !errors.Is(err, kongproto.ErrInvalidRemoteEndpoint) {
			t.Errorf("endpoint %s error = %v", endpoint, err)
		}
	}
	if err := kongproto.ValidateRemoteEndpoint(kongproto.FormatIrohP2PEndpoint(key)); err != nil {
		t.Errorf("device endpoint rejected: %v", err)
	}
}

func TestApplyHostsPairMetadataPinsIdentity(t *testing.T) {
	rec, err := applyHostsPairMetadata(kongproto.HostRecord{HostID: "hostid:target"}, kongproto.HostsPairInput{
		HostID:          "hostid:target",
		Source:          "LAN",
		RegistryManaged: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !rec.RegistryManaged || rec.Source != "lan" || rec.HostID != "hostid:target" {
		t.Fatalf("paired metadata = %+v", rec)
	}
	if _, err := applyHostsPairMetadata(kongproto.HostRecord{HostID: "hostid:other"}, kongproto.HostsPairInput{
		HostID: "hostid:target",
	}); err == nil {
		t.Fatal("expected mismatched paired host identity to be rejected")
	}
}
