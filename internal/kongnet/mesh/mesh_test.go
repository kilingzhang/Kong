package mesh

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"net"
	"path/filepath"
	"testing"
	"time"
)

func genEd25519(t *testing.T) (ed25519.PrivateKey, string) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	return priv, hex.EncodeToString(pub)
}

func TestDeviceCertIssueVerifyAndTamperRejection(t *testing.T) {
	issuerPriv, issuerPubHex := genEd25519(t)
	_, subjectPubHex := genEd25519(t)
	_, otherIssuerPubHex := genEd25519(t)

	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	netID := NetworkIDFromAccountScope("apple-account-scope-1")

	cert, err := IssueDeviceCert(issuerPriv, DeviceCert{
		NetworkID:  netID,
		HostID:     "host-linux-1",
		Label:      "Linux Build Box",
		IrohPubKey: subjectPubHex,
		TLSFP:      "sha256:abcd",
		Platform:   "linux",
		Capabilities: &NodeCapabilities{
			OS:       "linux",
			Arch:     "amd64",
			Features: []string{"agent", "terminal", "fs"},
		},
	}, now, DefaultDeviceCertTTL)
	if err != nil {
		t.Fatalf("IssueDeviceCert: %v", err)
	}

	if err := VerifyDeviceCert(cert, now.Add(7*24*time.Hour), netID, []string{issuerPubHex}); err != nil {
		t.Fatalf("VerifyDeviceCert mid-life: %v", err)
	}

	// Header round-trip.
	hdr, err := EncodeDeviceCertHeader(cert)
	if err != nil {
		t.Fatalf("EncodeDeviceCertHeader: %v", err)
	}
	decoded, err := DecodeDeviceCertHeader(hdr)
	if err != nil {
		t.Fatalf("DecodeDeviceCertHeader: %v", err)
	}
	if err := VerifyDeviceCert(decoded, now.Add(time.Hour), netID, []string{issuerPubHex}); err != nil {
		t.Fatalf("VerifyDeviceCert decoded: %v", err)
	}

	// Reject expired after 14 days + skew.
	if err := VerifyDeviceCert(cert, now.Add(14*24*time.Hour+10*time.Minute), netID, []string{issuerPubHex}); err == nil {
		t.Fatalf("expected expired cert to fail verification")
	}

	// Reject untrusted issuer.
	if err := VerifyDeviceCert(cert, now.Add(time.Hour), netID, []string{otherIssuerPubHex}); err == nil {
		t.Fatalf("expected untrusted issuer to fail verification")
	}

	// Reject tampered host ID.
	tampered := cert
	tampered.HostID = "host-evil"
	if err := VerifyDeviceCert(tampered, now.Add(time.Hour), netID, []string{issuerPubHex}); err == nil {
		t.Fatalf("expected tampered cert to fail verification")
	}

	// Roster persistence + revocation + QUIC subject binding.
	rosterPath := filepath.Join(t.TempDir(), "mesh-roster.json")
	store, err := NewRosterStore(rosterPath)
	if err != nil {
		t.Fatalf("NewRosterStore: %v", err)
	}
	if err := store.SetNetworkAndIssuer(netID, issuerPubHex); err != nil {
		t.Fatalf("SetNetworkAndIssuer: %v", err)
	}
	if err := store.UpsertEntry(RosterEntry{
		HostID:         cert.HostID,
		Label:          cert.Label,
		IrohEndpointID: subjectPubHex,
		Cert:           &cert,
	}); err != nil {
		t.Fatalf("UpsertEntry: %v", err)
	}

	reloaded, err := NewRosterStore(rosterPath)
	if err != nil {
		t.Fatalf("reload NewRosterStore: %v", err)
	}
	if err := reloaded.VerifyIncomingCert(cert, subjectPubHex, now.Add(time.Hour)); err != nil {
		t.Fatalf("VerifyIncomingCert: %v", err)
	}
	if err := reloaded.VerifyIncomingCert(cert, otherIssuerPubHex, now.Add(time.Hour)); err == nil {
		t.Fatalf("expected mismatched authenticated Iroh ID to fail")
	}
	if err := reloaded.RevokeHost(cert.HostID); err != nil {
		t.Fatalf("RevokeHost: %v", err)
	}
	if err := reloaded.VerifyIncomingCert(cert, subjectPubHex, now.Add(time.Hour)); err == nil {
		t.Fatalf("expected revoked host cert to fail")
	}
}

func TestLANBeaconSignVerifyAndDiscoveryLoopback(t *testing.T) {
	privA, pubA := genEd25519(t)
	now := time.Now().UTC()

	raw, err := SignLANBeacon(privA, LANBeacon{
		NetworkID:   "net-1",
		HostID:      "host-a",
		Label:       "Mac Studio",
		DirectPort:  49152,
		IrohUDPPort: 54321,
		TLSFP:       "sha256:1234",
	}, now)
	if err != nil {
		t.Fatalf("SignLANBeacon: %v", err)
	}

	verified, err := VerifyLANBeacon(raw, now.Add(3*time.Second))
	if err != nil {
		t.Fatalf("VerifyLANBeacon: %v", err)
	}
	if verified.IrohEndpointID != pubA || verified.IrohUDPPort != 54321 {
		t.Fatalf("unexpected verified beacon: %+v", verified)
	}
	if _, err := VerifyLANBeacon(raw, now.Add(30*time.Second)); err == nil {
		t.Fatalf("expected stale beacon to fail")
	}

	// Test live UDP receive + observed source IP + replay dedup on loopback.
	probeSock, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatalf("ListenUDP probe: %v", err)
	}
	listenAddr := probeSock.LocalAddr().String()
	_ = probeSock.Close()

	gotCh := make(chan LANDiscoveredPeer, 4)
	disc := NewLANDiscovery(LANDiscoveryOptions{
		GroupAddr:         listenAddr,
		ListenAddr:        listenAddr,
		Interval:          50 * time.Millisecond,
		SelfHostID:        "host-b",
		ExpectedNetworkID: "net-1",
		BuildBeacon: func() (ed25519.PrivateKey, LANBeacon, bool) {
			return privA, LANBeacon{
				NetworkID:   "net-1",
				HostID:      "host-a",
				Label:       "Mac Studio",
				DirectPort:  49152,
				IrohUDPPort: 54321,
			}, true
		},
		OnPeer: func(p LANDiscoveredPeer) {
			select {
			case gotCh <- p:
			default:
			}
		},
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := disc.Start(ctx); err != nil {
		t.Fatalf("disc.Start: %v", err)
	}
	defer disc.Stop()

	select {
	case peer := <-gotCh:
		if peer.HostID != "host-a" || peer.IrohEndpointID != pubA {
			t.Fatalf("unexpected peer: %+v", peer)
		}
		if peer.SourceIP != "127.0.0.1" {
			t.Fatalf("expected observed source IP 127.0.0.1, got %q", peer.SourceIP)
		}
		if peer.IrohDirectAddr() != "127.0.0.1:54321" {
			t.Fatalf("unexpected IrohDirectAddr: %q", peer.IrohDirectAddr())
		}
		if peer.DirectEndpoint() != "https://127.0.0.1:49152" {
			t.Fatalf("unexpected DirectEndpoint: %q", peer.DirectEndpoint())
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for signed LAN beacon")
	}
}
