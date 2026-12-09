//go:build !ios && !android

package kongd

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kong/internal/daemonctl"
	"kong/internal/kongdb"
)

func TestPruneObsoletePreSQLiteFilesKeepsFeedbackDispatchConfig(t *testing.T) {
	stateDir := t.TempDir()
	db, err := kongdb.OpenStateDir(stateDir)
	if err != nil {
		t.Fatalf("OpenStateDir: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.UpsertNodeIdentity(kongdb.NodeIdentity{
		HostID:        "hostid:test",
		IrohSecretHex: strings.Repeat("ab", 32),
	}); err != nil {
		t.Fatalf("UpsertNodeIdentity: %v", err)
	}

	legacyPath := filepath.Join(stateDir, "preferences.json")
	dispatchPath := filepath.Join(stateDir, "feedback-dispatch.json")
	if err := os.WriteFile(legacyPath, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dispatchPath, []byte(`{"webhook_path":"/api/hooks/x","hmac_secret":"y"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	s := &Server{db: db, cfg: daemonctl.Config{StateDir: stateDir}}
	s.pruneObsoletePreSQLiteFiles()

	if _, err := os.Stat(legacyPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected legacy preferences.json to be pruned, got %v", err)
	}
	if _, err := os.Stat(dispatchPath); err != nil {
		t.Fatalf("feedback dispatch config must survive startup prune: %v", err)
	}
}
