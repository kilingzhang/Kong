//go:build !ios && !android

package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/kongdb"
	"kong/internal/kongrpc"
)

func generateTestCert(t *testing.T) ([]byte, []byte, string) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "kong-test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(365 * 24 * time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	return certPEM, keyPEM, kongrpc.SPKIFingerprint(leaf)
}

func TestMigrateLegacyToSQLiteRoundTrip(t *testing.T) {
	dir := t.TempDir()
	cfg, err := kongrpc.ResolveConfig(kongrpc.Config{StateDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	srvDir := cfg.ServerDir()
	if err := os.MkdirAll(srvDir, 0o700); err != nil {
		t.Fatal(err)
	}

	// 1. Identity fixtures.
	wantHostID := "hostid:d578e8aac6faba342630ced4719f92d8"
	if err := os.WriteFile(filepath.Join(dir, "host_id"), []byte(wantHostID+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	irohSeed := make([]byte, 32)
	for i := range irohSeed {
		irohSeed[i] = byte(i + 1)
	}
	wantIrohHex := hex.EncodeToString(irohSeed)
	if err := os.WriteFile(filepath.Join(srvDir, "iroh-secret.key"), []byte(wantIrohHex+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	certPEM, keyPEM, wantFP := generateTestCert(t)
	if err := os.WriteFile(filepath.Join(srvDir, "mesh-tls.crt"), certPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srvDir, "mesh-tls.key"), keyPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "icloud-mesh-token.json"), []byte(`{"account_scope":"acct-123"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	// 2. Peer nodes + paired devices.
	if err := os.WriteFile(filepath.Join(dir, "hosts.json"), []byte(`{
		"version": 1,
		"records": [{
			"id": "host:peer1",
			"host_id": "hostid:peer1",
			"label": "kong-dev-remote",
			"endpoints": ["https://kong-dev-remote.ts.example"],
			"token": "secret-tok-1",
			"source": "icloud",
			"updated_at": "2026-11-24T12:44:21Z"
		}]
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srvDir, "paired-clients.json"), []byte(`{
		"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa": {
			"id": "pair-1",
			"label": "iPhone 16",
			"created_at": "2026-11-20T10:00:00Z",
			"host_screen_view": true,
			"host_desktop_control": true,
			"authz_version": 2
		}
	}`), 0o600); err != nil {
		t.Fatal(err)
	}

	// 3. Agent store + scheduled tasks + worktree leases + engine states + configs.
	if err := os.WriteFile(filepath.Join(dir, "agent_store.json"), []byte(`{
		"schema_version": 2,
		"revision": 42,
		"projects": [{"id":"proj-1","name":"Kong","root_path":"/tmp/kong","created_at":1000,"updated_at":2000}],
		"sessions": [{"id":"sess-1","project_id":"proj-1","title":"Hello","status":"idle","created_at":1000,"updated_at":3000}],
		"profiles": [{"id":"prof-1","name":"Fast"}],
		"dismissed_warnings": ["warn-1"]
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "scheduled_tasks.json"), []byte(`{
		"schema_version": 1,
		"tasks": [{"task":{"id":"task-1","project_id":"proj-1","enabled":true,"title":"Daily","updated_at":"2026-11-25T10:00:00Z"}}],
		"deliveries": {"task-1": []}
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "worktrees"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "worktrees", "leases.json"), []byte(`{
		"version": 1,
		"leases": [{"id":"lease-1","project_id":"proj-1","session_id":"sess-1","created_at":1234}]
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "antigravity_sessions"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "antigravity_sessions", "sess-1.json"), []byte(`{"turns":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srvDir, "mesh_profile.json"), []byte(`{"version":2,"revision":9,"origin_host_id":"hostid:d578e8aac6faba342630ced4719f92d8"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "remotehost.json"), []byte(`{"keep_awake":true}`), 0o600); err != nil {
		t.Fatal(err)
	}

	// Dry-run must not create kong.db.
	dryRep, err := runMigration(migrateOptions{StateDir: dir, DryRun: true})
	if err != nil {
		t.Fatalf("dry-run failed: %v", err)
	}
	if dryRep.Projects != 1 || dryRep.Sessions != 1 || dryRep.PeerNodes != 1 || dryRep.PairedDevices != 1 {
		t.Fatalf("unexpected dry-run report: %+v", dryRep)
	}
	if _, err := os.Stat(filepath.Join(dir, kongdb.FileName)); !os.IsNotExist(err) {
		t.Fatalf("dry-run should not create kong.db")
	}

	// Real migration.
	rep, err := runMigration(migrateOptions{StateDir: dir})
	if err != nil {
		t.Fatalf("migration failed: %v", err)
	}
	if rep.HostID != wantHostID || rep.TLSFingerprint != wantFP || !rep.HasIrohSecret {
		t.Fatalf("unexpected identity report: %+v", rep)
	}

	// Verify real kongdb + agentsvc.NewStore readback.
	db, err := kongdb.OpenStateDir(dir)
	if err != nil {
		t.Fatalf("OpenStateDir: %v", err)
	}
	defer db.Close()

	gotID, ok, err := db.GetNodeIdentity()
	if err != nil || !ok || gotID.HostID != wantHostID || gotID.IrohSecretHex != wantIrohHex || gotID.TLSFP != wantFP || gotID.ICloudAccountScope != "acct-123" {
		t.Fatalf("unexpected node_identity: %+v ok=%v err=%v", gotID, ok, err)
	}
	peers, err := db.ListPeerNodes()
	if err != nil || len(peers) != 1 || peers[0].AccessToken != "secret-tok-1" {
		t.Fatalf("unexpected peers: %+v err=%v", peers, err)
	}
	paired, err := db.ListPairedDevices()
	if err != nil || len(paired) != 1 || !paired[0].ScreenView || !paired[0].DesktopControl {
		t.Fatalf("unexpected paired_devices: %+v err=%v", paired, err)
	}
	st, err := agentsvc.NewStoreWithDB(db)
	if err != nil {
		t.Fatalf("NewStoreWithDB: %v", err)
	}
	snap := st.Snapshot()
	if len(snap.Projects) != 1 || len(snap.Sessions) != 1 || snap.Revision != 42 {
		t.Fatalf("unexpected agentsvc snapshot: projects=%d sessions=%d rev=%d", len(snap.Projects), len(snap.Sessions), snap.Revision)
	}
	var mp map[string]any
	if row, hasMP, err := db.GetConfig("mesh_profile"); err != nil || !hasMP || row.Revision != 9 || json.Unmarshal([]byte(row.ValueJSON), &mp) != nil {
		t.Fatalf("unexpected mesh_profile config: row=%+v has=%v err=%v", row, hasMP, err)
	}
	if raw, _, hasRaw, err := db.GetEngineSessionState("antigravity", "sess-1"); err != nil || !hasRaw || raw != `{"turns":[]}` {
		t.Fatalf("unexpected engine_session_state: raw=%q has=%v err=%v", raw, hasRaw, err)
	}
}
