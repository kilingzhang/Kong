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
