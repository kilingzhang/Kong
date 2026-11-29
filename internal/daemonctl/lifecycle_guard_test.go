//go:build !ios && !android

package daemonctl

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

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
