package hostsys

import (
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestSingleInstanceActivationAndPendingDispatch(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "ktest-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmpDir) })
	sockPath := filepath.Join(tmpDir, "a.sock")
	var released atomic.Bool
	guard := newPrimarySingleInstanceGuard(sockPath, func() {
		released.Store(true)
	})
	defer guard.Release()
	if guard.ln == nil {
		t.Fatalf("expected activation listener to bind at %q", sockPath)
	}

	// Activation received before SetActivateHandler must be buffered until handler registration.
	if !trySignalExistingInstance(sockPath, time.Second) {
		t.Fatal("expected initial trySignalExistingInstance to succeed")
	}

	var count atomic.Int32
	guard.SetActivateHandler(func() {
		count.Add(1)
	})
	if count.Load() != 1 {
		t.Fatalf("expected buffered activation to invoke handler once, got %d", count.Load())
	}

	// Subsequent activation invokes the handler directly.
	if !trySignalExistingInstance(sockPath, time.Second) {
		t.Fatal("expected second trySignalExistingInstance to succeed")
	}
	deadline := time.Now().Add(time.Second)
	for count.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if count.Load() != 2 {
		t.Fatalf("expected activation count 2, got %d", count.Load())
	}

	// Releasing tears down listener, socket file, and OS hook idempotently.
	guard.Release()
	guard.Release()
	if !released.Load() {
		t.Fatal("expected releaseOS hook to fire")
	}
	if _, err := os.Lstat(sockPath); !os.IsNotExist(err) {
		t.Fatalf("expected socket to be removed after Release, err=%v", err)
	}
	if trySignalExistingInstance(sockPath, 150*time.Millisecond) {
		t.Fatal("expected trySignalExistingInstance to fail after Release")
	}
}

func TestSingleInstanceScopeHashNormalization(t *testing.T) {
	a := singleInstanceScopeHash("  /tmp/kong-state/  ")
	b := singleInstanceScopeHash("/tmp/kong-state")
	if a != b || len(a) != 16 {
		t.Fatalf("expected matching 16-char hashes for equivalent paths, got %q vs %q", a, b)
	}
	c := singleInstanceScopeHash("/tmp/other-state")
	if a == c {
		t.Fatalf("expected distinct hashes for distinct state dirs, got %q", a)
	}
}
