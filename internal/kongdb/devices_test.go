//go:build !ios && !android

package kongdb

import (
	"path/filepath"
	"strings"
	"testing"
)

// openAtSchemaV8 returns a database path in the shape schema v8 left it,
// before the devices list replaced the credential model, holding the
// credential rows the upgrade reads.
func openAtSchemaV8(t *testing.T, seed string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), FileName)
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.core.sqlDB.Exec(`
		DROP TABLE devices;
		DELETE FROM schema_migrations WHERE version >= 9;
		CREATE TABLE paired_devices (
			id                 TEXT PRIMARY KEY,
			token_sha256       TEXT NOT NULL UNIQUE,
			token_plaintext    TEXT NOT NULL DEFAULT '',
			kind               TEXT NOT NULL CHECK (kind IN ('icloud', 'paired')),
			device_id          TEXT NOT NULL DEFAULT '',
			label              TEXT NOT NULL,
			screen_view        INTEGER NOT NULL DEFAULT 0,
			desktop_control    INTEGER NOT NULL DEFAULT 0,
			authz_version      INTEGER NOT NULL DEFAULT 1,
			created_at_ms      INTEGER NOT NULL,
			last_seen_at_ms    INTEGER NOT NULL DEFAULT 0,
			pairing_device_key TEXT NOT NULL DEFAULT '',
			remote_exec        INTEGER NOT NULL DEFAULT 1,
			link_endpoint      TEXT NOT NULL DEFAULT ''
		);
		ALTER TABLE peer_nodes ADD COLUMN access_token TEXT NOT NULL DEFAULT '';
		ALTER TABLE peer_nodes ADD COLUMN auth_failed INTEGER NOT NULL DEFAULT 0;
		ALTER TABLE peer_nodes ADD COLUMN auth_error TEXT NOT NULL DEFAULT '';
		ALTER TABLE node_identity ADD COLUMN icloud_token_id TEXT NOT NULL DEFAULT '';
		ALTER TABLE node_identity ADD COLUMN icloud_account_scope TEXT NOT NULL DEFAULT '';
	` + seed); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDevicesListUpgradeKeepsDevicesThatHadAccess(t *testing.T) {
	key := func(c string) string { return strings.Repeat(c, 64) }
	path := openAtSchemaV8(t, `
		INSERT INTO paired_devices (id, token_sha256, kind, label, screen_view, desktop_control, remote_exec, created_at_ms, link_endpoint)
		VALUES
			('phone', 'h1', 'paired', 'iPhone', 1, 1, 1, 1, '`+key("a")+`'),
			('generic', 'h2', 'paired', 'kongd-peer:hostid:0123456789abcdef', 0, 0, 1, 1, '`+key("b")+`'),
			('tailnet', 'h3', 'paired', 'tower-pc', 0, 0, 0, 1, '`+key("c")+`'),
			('shared-icloud', 'h4', 'icloud', 'iCloud', 1, 1, 1, 1, '');
		UPDATE paired_devices SET pairing_device_key = 'ts-mesh:hostid:x' WHERE id = 'tailnet';
		INSERT INTO peer_nodes (id, host_id, label, source, node_card_json, access_token, auth_failed, created_at_ms, updated_at_ms)
		VALUES
			('game', 'hostid:g', 'game', 'icloud', '{"endpoints":["p2p://`+key("d")+`"],"card":{"platform":"macos"}}', '', 0, 1, 1),
			('work', 'hostid:w', 'work', 'paired', '{"card":{"platform":"macos","channels":{"p2p":{"endpoint_id":"`+key("e")+`"}}}}', 'tok', 0, 1, 1),
			('tail', 'hostid:t', 'tail', 'paired', '{"source":"tailscale","endpoints":["p2p://`+key("f")+`"]}', 'tok', 0, 1, 1),
			('stale', 'hostid:s', 'stale', 'paired', '{"endpoints":["p2p://`+key("1")+`"]}', 'tok', 1, 1, 1);
	`)
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.ListDevices()
	if err != nil {
		t.Fatal(err)
	}
	var tables int
	if err := db.core.sqlDB.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name = 'paired_devices'`).Scan(&tables); err != nil || tables != 0 {
		t.Fatalf("paired_devices survived the upgrade: count %d, err %v", tables, err)
	}
	for _, q := range []string{`SELECT access_token FROM peer_nodes`, `SELECT icloud_token_id FROM node_identity`, `SELECT icloud_account_scope FROM node_identity`} {
		if _, err := db.core.sqlDB.Exec(q); err == nil {
			t.Fatalf("%s still works after the upgrade", q)
		}
	}
	got := map[string]DeviceRow{}
	for _, r := range rows {
		got[r.Key] = r
	}
	want := map[string]struct{ name, kind string }{
		key("a"): {"iPhone", ""},
		key("b"): {"", ""},
		key("d"): {"game", "macos"},
		key("e"): {"work", "macos"},
	}
	if len(got) != len(want) {
		t.Fatalf("devices after upgrade = %v, want keys %v", got, want)
	}
	for k, w := range want {
		r, ok := got[k]
		if !ok {
			t.Fatalf("device %s missing after upgrade", k[:4])
		}
		if r.Name != w.name || r.Kind != w.kind || r.Removed || r.AddedVia != "upgrade" || r.StateAtMs != upgradeAddedAtMs {
			t.Fatalf("device %s = %+v, want name %q kind %q", k[:4], r, w.name, w.kind)
		}
	}
}

func TestDevicesRoundTrip(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), FileName))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	in := []DeviceRow{
		{Key: strings.Repeat("a", 64), Name: "dev", Kind: "macos", InfoAtMs: 3, AddedVia: "self", StateAtMs: 2, ChangedBy: strings.Repeat("a", 64)},
		{Key: strings.Repeat("b", 64), Removed: true, StateAtMs: 9, ChangedBy: strings.Repeat("a", 64)},
	}
	if err := db.SaveDevices(in); err != nil {
		t.Fatal(err)
	}
	in[1].Removed = false
	in[1].AddedVia = "code"
	in[1].StateAtMs = 10
	if err := db.SaveDevices(in[1:]); err != nil {
		t.Fatal(err)
	}
	out, err := db.ListDevices()
	if err != nil || len(out) != 2 || out[0] != in[0] || out[1] != in[1] {
		t.Fatalf("round trip = %+v, err = %v", out, err)
	}
}
