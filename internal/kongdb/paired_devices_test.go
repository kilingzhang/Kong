//go:build !ios && !android

package kongdb

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func TestPairedDeviceKeyMigrationPreservesExistingPairings(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	legacy, err := sql.Open("sqlite", buildSQLiteDSN(path))
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Close()
	if _, err := legacy.Exec(schemaV1DDL + `
		INSERT INTO schema_migrations VALUES (1, 1);
		INSERT INTO paired_devices (id, token_sha256, kind, label, screen_view, desktop_control, created_at_ms)
		VALUES ('old-phone', 'old-hash', 'paired', 'Kong Mobile', 1, 1, 1);
	`); err != nil {
		t.Fatal(err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}

	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var version int
	if err := db.core.sqlDB.QueryRow(`SELECT MAX(version) FROM schema_migrations`).Scan(&version); err != nil || version != CurrentSchemaVersion {
		t.Fatalf("schema version = %d, err = %v", version, err)
	}
	rows, err := db.ListPairedDevices()
	if err != nil || len(rows) != 1 {
		t.Fatalf("old pairing not preserved: %d rows, err = %v", len(rows), err)
	}
	row := rows[0]
	if row.ID != "old-phone" || row.PairingDeviceKey != "" || !row.ScreenView || !row.DesktopControl || !row.RemoteExec {
		t.Fatal("migration must keep the old credential and grants without guessing its device key")
	}
	row.PairingDeviceKey = "verified-device-key"
	if err := db.UpsertPairedDevice(row); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	loaded, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer loaded.Close()
	rows, err = loaded.ListPairedDevices()
	if err != nil || len(rows) != 1 || rows[0].PairingDeviceKey != row.PairingDeviceKey {
		t.Fatalf("could not reopen the migrated database with the bound device key: %v", err)
	}
}

func TestPairedDeviceLinkEndpointIsKeptAcrossWritesAndReloads(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	row := PairedDeviceRow{ID: "ipad", TokenSHA256: "hash-1", Kind: "paired", Label: "iPad", ScreenView: true, CreatedAtMs: 1, LinkEndpoint: " abab "}
	if err := db.UpsertPairedDevice(row); err != nil {
		t.Fatal(err)
	}
	// A later write that names no endpoint must not forget the one already known.
	row.LinkEndpoint = ""
	row.TokenSHA256 = "hash-2"
	if err := db.UpsertPairedDevice(row); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	loaded, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := loaded.ListPairedDevices()
	if err != nil || len(rows) != 1 {
		t.Fatalf("paired devices after reload: %d rows, err = %v", len(rows), err)
	}
	if rows[0].LinkEndpoint != "abab" || rows[0].TokenSHA256 != "hash-2" {
		t.Fatalf("link endpoint or token hash lost on reload: %+v", rows[0])
	}

	// The pairing service rewrites the whole table on every change.
	phone := PairedDeviceRow{ID: "phone", TokenSHA256: "hash-3", Kind: "paired", Label: "Phone", RemoteExec: true, CreatedAtMs: 2, LinkEndpoint: "cdcd"}
	if err := loaded.ReplacePairedDevices([]PairedDeviceRow{phone}); err != nil {
		t.Fatal(err)
	}
	if err := loaded.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	rows, err = again.ListPairedDevices()
	if err != nil || len(rows) != 1 || rows[0].ID != "phone" || rows[0].LinkEndpoint != "cdcd" || !rows[0].RemoteExec {
		t.Fatalf("rewritten table after reload: %+v, err = %v", rows, err)
	}
}
