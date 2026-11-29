package kongd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kong/internal/kongdb"
	"kong/internal/kongproto"
)

func loadOrCreateHostID(stateDir string) (string, error) {
	db, err := kongdb.OpenStateDir(stateDir)
	if err != nil {
		return "", err
	}
	defer func() { _ = db.Close() }()
	row, _, err := ensureNodeIdentity(db)
	if err != nil {
		return "", err
	}
	return row.HostID, nil
}

func readConfigValueFromDB(pathOrDir, key string) (string, bool, error) {
	db, err := kongdb.OpenStateDir(pathOrDir)
	if err != nil {
		return "", false, err
	}
	defer func() { _ = db.Close() }()
	r, ok, gErr := db.GetConfig(key)
	return r.ValueJSON, ok, gErr
}

func putRawConfigInDB(pathOrDir, key, rawJSON string) error {
	db, err := kongdb.OpenStateDir(pathOrDir)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	return db.PutConfig(kongdb.ConfigRow{Key: key, Revision: 1, UpdatedAtMs: 1, ValueJSON: rawJSON})
}

func TestLocalHostIDAndLookupHostRecordByHostID(t *testing.T) {
	emptyDir := filepath.Join(t.TempDir(), "empty-state")
	if err := os.MkdirAll(emptyDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if hid, ok := LocalHostID(emptyDir); ok || hid != "" {
		t.Fatalf("LocalHostID(emptyDir) = (%q, %v), want empty false", hid, ok)
	}
	if _, err := os.Stat(filepath.Join(emptyDir, kongdb.FileName)); !os.IsNotExist(err) {
		t.Fatalf("LocalHostID must not create kong.db in empty dir, stat err=%v", err)
	}

	stateDir := t.TempDir()
	wantLocalHID, err := loadOrCreateHostID(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := LocalHostID(stateDir); !ok || got != wantLocalHID {
		t.Fatalf("LocalHostID(stateDir) = (%q, %v), want (%q, true)", got, ok, wantLocalHID)
	}

	remoteHID := "hostid:0123456789abcdef0123456789abcdef"
	if _, err := PutHostRecordInStateDir(stateDir, kongproto.HostRecord{
		ID:        "host:peer-x",
		Label:     "Peer X",
		HostID:    remoteHID,
		Endpoints: []string{"https://192.168.1.50:8421"},
	}); err != nil {
		t.Fatal(err)
	}

	for _, sel := range []string{remoteHID, strings.ToUpper(remoteHID)} {
		rec, found, err := LookupHostRecord(stateDir, sel)
		if err != nil || !found || rec.ID != "host:peer-x" {
			t.Fatalf("LookupHostRecord(%q) = (%+v, %v, %v), want host:peer-x", sel, rec, found, err)
		}
		cands, err := ResolveHostCandidates(stateDir, sel)
		if err != nil || len(cands) != 1 || cands[0].HostID != remoteHID {
			t.Fatalf("ResolveHostCandidates(%q) = (%+v, %v), want HostID=%q", sel, cands, err, remoteHID)
		}
	}
}
