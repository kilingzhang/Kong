package kongd

import (
	"context"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStartRefusesTestBinaryOnProductionStateDir(t *testing.T) {
	base, err := os.UserConfigDir()
	if err != nil {
		t.Skip(err)
	}
	prod := filepath.Join(base, "Kong")
	_, err = daemonctl.Start(context.Background(), daemonctl.Config{
		StateDir:   prod,
		Executable: filepath.Join(t.TempDir(), "kong.test"),
		DetachMode: "setsid",
	})
	if err == nil || !strings.Contains(err.Error(), "refusing to start test server") {
		t.Fatalf("expected production state dir guard, got %v", err)
	}
}

func TestStatusMatchesExpectedHostID(t *testing.T) {
	dir := t.TempDir()
	wantID, err := loadOrCreateHostID(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := daemonctl.ExistingHostIDLookup(dir); got != wantID {
		t.Fatalf("existingHostID: got %q, want %q", got, wantID)
	}
	if wantID == "" || wantID != (kongproto.ServerStatus{HostID: wantID}).HostID {
		t.Fatal("expected matching HostID to be accepted")
	}
	if wantID == "hostid:00000000000000000000000000000000" {
		t.Fatal("expected mismatched HostID to be rejected")
	}
}
