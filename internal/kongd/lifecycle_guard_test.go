package kongd

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStartRefusesTestBinaryOnProductionStateDir(t *testing.T) {
	base, err := os.UserConfigDir()
	if err != nil {
		t.Skip(err)
	}
	prod := filepath.Join(base, "Kong")
	_, err = Start(context.Background(), Config{
		StateDir:   prod,
		Executable: filepath.Join(t.TempDir(), "kong.test"),
		DetachMode: "setsid",
	})
	if err == nil || !strings.Contains(err.Error(), "refusing to start test server") {
		t.Fatalf("expected production state dir guard, got %v", err)
	}
}

func TestAcquireFileLockHonorsContext(t *testing.T) {
	path := filepath.Join(t.TempDir(), "start.lock")
	first, err := acquireFileLock(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := acquireFileLock(ctx, path); err == nil {
		t.Fatal("expected a held start lock to time out")
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("lock wait took %v, want a bounded wait", elapsed)
	}
}

func TestStatusMatchesExpectedHostID(t *testing.T) {
	dir := t.TempDir()
	wantID, err := loadOrCreateHostID(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := existingHostID(dir); got != wantID {
		t.Fatalf("existingHostID: got %q, want %q", got, wantID)
	}
	if !statusMatchesExpectedHostID(wantID, ServerStatus{HostID: wantID}) {
		t.Fatal("expected matching HostID to be accepted")
	}
	if statusMatchesExpectedHostID(wantID, ServerStatus{HostID: "hostid:00000000000000000000000000000000"}) {
		t.Fatal("expected mismatched HostID to be rejected")
	}
}

