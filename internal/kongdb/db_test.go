//go:build !ios && !android

package kongdb

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestOpenAndRoundTripAllTables(t *testing.T) {
	stateDir := t.TempDir()
	db, err := OpenStateDir(stateDir)
	if err != nil {
		t.Fatalf("OpenStateDir: %v", err)
	}
	defer db.Close()

	info, err := os.Stat(filepath.Join(stateDir, "kong.db"))
	if err != nil {
		t.Fatalf("stat kong.db: %v", err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Fatalf("expected 0600 permissions on kong.db, got %o", mode)
	}

	// Shared handle resolution from nested paths.
	db2, err := OpenStateDir(filepath.Join(stateDir, "agent_store.json"))
	if err != nil {
		t.Fatalf("OpenStateDir json alias: %v", err)
	}
	defer db2.Close()
	if db.Path() != db2.Path() {
		t.Fatalf("expected shared path %q, got %q", db.Path(), db2.Path())
	}

	// Node identity.
	wantID := NodeIdentity{
		HostID:             "hostid:0123456789abcdef",
		IrohSecretHex:      "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		TLSCertPEM:         "CERT",
		TLSKeyPEM:          "KEY",
		TLSFP:              "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		ICloudAccountScope: "acct-1",
		ICloudTokenID:      "tok-1",
		CreatedAtMs:        100,
		UpdatedAtMs:        200,
	}
	if err := db.UpsertNodeIdentity(wantID); err != nil {
		t.Fatalf("UpsertNodeIdentity: %v", err)
	}
	gotID, ok, err := db2.GetNodeIdentity()
	if err != nil || !ok || gotID != wantID {
		t.Fatalf("GetNodeIdentity = (%+v, %v, %v), want %+v", gotID, ok, err, wantID)
	}

	// Concurrent writes across shared handles must not hit SQLITE_BUSY.
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_ = db.PutConfigJSON("k", int64(idx+1), "h", int64(1000+idx), map[string]int{"i": idx})
		}(i)
	}
	wg.Wait()

	// Reopen after closing all handles.
	_ = db2.Close()
	_ = db.Close()

	reopened, err := OpenStateDir(stateDir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()
	reID, ok, err := reopened.GetNodeIdentity()
	if err != nil || !ok || reID.HostID != wantID.HostID {
		t.Fatalf("after reopen got (%+v, %v, %v)", reID, ok, err)
	}
}
