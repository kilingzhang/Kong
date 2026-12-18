//go:build !ios && !android

package kongdb

import (
	"path/filepath"
	"strings"
	"testing"
)

// openAtSchemaV8 returns a database path whose schema stops before the
// devices list, holding the credential rows the upgrade reads.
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
		if r.Name != w.name || r.Kind != w.kind || r.Removed || r.AddedVia != "upgrade" || r.StateAtMs <= 0 {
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
