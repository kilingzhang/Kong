package mesh

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"path/filepath"
	"testing"
	"time"
)

// TestScenarioMultiPlatformMeshLifecycle simulates Kong's real 4-node fleet:
//   - Primary Mac Studio (mesh issuer)
//   - MacBook Pro (same-account Apple node)
//   - iPhone (same-account mobile node)
//   - Linux Build Box (one-time paired node issued a 14-day offline DeviceCert)
//
// Verifies offline LAN admission without Internet, cross-network isolation,
// subject-key binding to QUIC peer identity, and immediate revocation enforcement.
func TestScenarioMultiPlatformMeshLifecycle(t *testing.T) {
	primaryPriv, primaryPubHex := genEd25519(t)
	_, macbookPubHex := genEd25519(t)
	_, iphonePubHex := genEd25519(t)
	_, linuxPubHex := genEd25519(t)
	roguePriv, roguePubHex := genEd25519(t)

	netID := NetworkIDFromAccountScope("icloud-user-dev")
	otherNetID := NetworkIDFromAccountScope("icloud-other-user")
	now := time.Date(2026, 11, 23, 10, 0, 0, 0, time.UTC)

	roster, err := NewRosterStore(filepath.Join(t.TempDir(), "mesh-roster.json"))
	if err != nil {
		t.Fatalf("NewRosterStore: %v", err)
	}
	if err := roster.SetNetworkAndIssuer(netID, primaryPubHex); err != nil {
		t.Fatalf("SetNetworkAndIssuer: %v", err)
	}

	issueAndEnroll := func(hostID, label, pubHex, platform string, caps *NodeCapabilities) DeviceCert {
		cert, err := IssueDeviceCert(primaryPriv, DeviceCert{
			NetworkID:    netID,
			HostID:       hostID,
			Label:        label,
			IrohPubKey:   pubHex,
			Platform:     platform,
			Capabilities: caps,
		}, now, DefaultDeviceCertTTL)
		if err != nil {
			t.Fatalf("IssueDeviceCert(%s): %v", hostID, err)
		}
		if err := roster.UpsertEntry(RosterEntry{
			HostID:         hostID,
			Label:          label,
			IrohEndpointID: pubHex,
			Platform:       platform,
			Capabilities:   caps,
			Cert:           &cert,
		}); err != nil {
			t.Fatalf("UpsertEntry(%s): %v", hostID, err)
		}
		return cert
	}

	mbpCert := issueAndEnroll("host-mbp", "MacBook Pro", macbookPubHex, "macos", &NodeCapabilities{
		OS: "darwin", Arch: "arm64", Features: []string{"agent", "terminal", "fs", "remote_view"}, RemoteDesktopEnabled: true,
	})
	iphoneCert := issueAndEnroll("host-iphone", "iPhone 17 Pro", iphonePubHex, "ios", &NodeCapabilities{
		OS: "ios", Arch: "arm64", Features: []string{"client"},
	})
	linuxCert := issueAndEnroll("host-linux", "Linux Build Box", linuxPubHex, "linux", &NodeCapabilities{
		OS: "linux", Arch: "amd64", Features: []string{"agent", "terminal", "fs"},
	})

	// Day 10 offline LAN auto-admission succeeds for all 3 devices with matching QUIC Iroh ID.
	day10 := now.Add(10 * 24 * time.Hour)
	for _, tc := range []struct {
		name string
		cert DeviceCert
		id   string
	}{
		{"macbook", mbpCert, macbookPubHex},
		{"iphone", iphoneCert, iphonePubHex},
		{"linux", linuxCert, linuxPubHex},
	} {
		if err := roster.VerifyIncomingCert(tc.cert, tc.id, day10); err != nil {
			t.Fatalf("%s offline admission failed on day 10: %v", tc.name, err)
		}
	}

	// Stolen cert presented over another peer's QUIC key MUST be rejected.
	if err := roster.VerifyIncomingCert(linuxCert, roguePubHex, day10); err == nil {
		t.Fatal("expected stolen cert with mismatched QUIC Iroh ID to be rejected")
	}

	// Self-signed cert from rogue issuer or wrong network MUST be rejected.
	rogueCert, _ := IssueDeviceCert(roguePriv, DeviceCert{
		NetworkID: otherNetID, HostID: "host-rogue", IrohPubKey: roguePubHex,
	}, now, DefaultDeviceCertTTL)
	if err := roster.VerifyIncomingCert(rogueCert, roguePubHex, day10); err == nil {
		t.Fatal("expected rogue issuer/network cert to be rejected")
	}

	// Day 15 (expired >14d) MUST be rejected.
	if err := roster.VerifyIncomingCert(linuxCert, linuxPubHex, now.Add(15*24*time.Hour)); err == nil {
		t.Fatal("expected 14-day cert to expire by day 15")
	}

	// Revoking Linux immediately blocks admission even before day 14.
	if err := roster.RevokeHost("host-linux"); err != nil {
		t.Fatalf("RevokeHost: %v", err)
	}
	if err := roster.VerifyIncomingCert(linuxCert, linuxPubHex, day10); err == nil {
		t.Fatal("expected revoked Linux node to be rejected immediately")
	}
	// Other enrolled nodes remain unaffected.
	if err := roster.VerifyIncomingCert(mbpCert, macbookPubHex, day10); err != nil {
		t.Fatalf("non-revoked MacBook rejected: %v", err)
	}
}

func BenchmarkDeviceCertVerify(b *testing.B) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		b.Fatal(err)
	}
	subPub, _, _ := ed25519.GenerateKey(rand.Reader)
	now := time.Now().UTC()
	cert, err := IssueDeviceCert(priv, DeviceCert{
		NetworkID:  "net-bench",
		HostID:     "host-bench",
		IrohPubKey: hex.EncodeToString(subPub),
	}, now, DefaultDeviceCertTTL)
	if err != nil {
		b.Fatal(err)
	}
	issuers := []string{hex.EncodeToString(pub)}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := VerifyDeviceCert(cert, now.Add(time.Hour), "net-bench", issuers); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkLANBeaconSignVerify(b *testing.B) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		b.Fatal(err)
	}
	now := time.Now().UTC()
	beacon := LANBeacon{
		NetworkID:   "net-bench",
		HostID:      "host-mac",
		Label:       "Mac Studio",
		DirectPort:  49152,
		IrohUDPPort: 54321,
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		raw, err := SignLANBeacon(priv, beacon, now)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := VerifyLANBeacon(raw, now); err != nil {
			b.Fatal(err)
		}
	}
}
