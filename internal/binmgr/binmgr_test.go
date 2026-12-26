package binmgr

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/silence"
)

func TestDownloadAndVerifyProbeCacheAndAtomicReplace(t *testing.T) {
	payload := []byte("verified-cli-binary-payload")
	sum := sha256.Sum256(payload)
	sumHex := hex.EncodeToString(sum[:])

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	tmp := t.TempDir()
	goodDest := filepath.Join(tmp, "good.bin")
	var lastProgress int64
	err := DownloadAndVerify(context.Background(), DownloadSpec{
		Label:         "DemoCLI",
		URL:           srv.URL,
		DestPath:      goodDest,
		ExpectedBytes: int64(len(payload)),
		SHA256:        sumHex,
		RequireDigest: true,
		OnProgress: func(downloaded, _ int64) {
			lastProgress = downloaded
		},
	})
	if err != nil {
		t.Fatalf("DownloadAndVerify good: %v", err)
	}
	if lastProgress != int64(len(payload)) {
		t.Fatalf("expected final progress %d, got %d", len(payload), lastProgress)
	}

	// Tampered checksum must return OpError with Kind == "checksum_mismatch".
	badDest := filepath.Join(tmp, "bad.bin")
	err = DownloadAndVerify(context.Background(), DownloadSpec{
		Label:         "DemoCLI",
		URL:           srv.URL,
		DestPath:      badDest,
		SHA256:        "0000000000000000000000000000000000000000000000000000000000000000",
		RequireDigest: true,
	})
	var opErr *OpError
	if !errors.As(err, &opErr) || opErr.Kind != "checksum_mismatch" {
		t.Fatalf("expected checksum_mismatch OpError, got %v", err)
	}

	// ProbeCache fingerprint & prefix invalidation.
	key, ok := BuildExecutableFingerprint(goodDest, goodDest)
	if !ok {
		t.Fatal("expected valid executable fingerprint")
	}
	cache := NewProbeCache(4)
	cache.Put(key, ProbeRecord{RealPath: goodDest, VersionRaw: "1.2.3", CheckedAt: time.Now().UnixMilli()})
	if got, hit := cache.Get(key); !hit || got.VersionRaw != "1.2.3" {
		t.Fatalf("expected cache hit 1.2.3, got %+v hit=%v", got, hit)
	}
	cache.InvalidateUnder(tmp)
	if _, hit := cache.Get(key); hit {
		t.Fatal("expected InvalidateUnder to evict entry")
	}

	// AtomicReplaceDir swaps over an existing directory cleanly.
	staged := filepath.Join(tmp, "staged")
	dest := filepath.Join(tmp, "v1.2.3")
	_ = os.MkdirAll(staged, 0o755)
	_ = os.MkdirAll(dest, 0o755)
	_ = os.WriteFile(filepath.Join(staged, "new.txt"), []byte("new"), 0o644)
	_ = os.WriteFile(filepath.Join(dest, "old.txt"), []byte("old"), 0o644)
	if err := AtomicReplaceDir(tmp, staged, dest); err != nil {
		t.Fatalf("AtomicReplaceDir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, "new.txt")); err != nil {
		t.Fatalf("expected new.txt in replaced dest: %v", err)
	}
}

func TestAutoCheckSchedulerRescheduleAndStop(t *testing.T) {
	var nilSched *AutoCheckScheduler
	nilSched.Stop()
	nilSched.Reschedule(10*time.Millisecond, func() {})

	var sched AutoCheckScheduler
	var firstFired atomic.Int32
	var secondFired atomic.Int32

	sched.Reschedule(80*time.Millisecond, func() {
		firstFired.Add(1)
	})
	sched.Reschedule(15*time.Millisecond, func() {
		secondFired.Add(1)
	})

	deadline := time.Now().Add(500 * time.Millisecond)
	for secondFired.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if secondFired.Load() != 1 {
		t.Fatalf("second callback count = %d, want 1", secondFired.Load())
	}
	time.Sleep(90 * time.Millisecond)
	if firstFired.Load() != 0 {
		t.Fatalf("superseded first callback fired %d times, want 0", firstFired.Load())
	}

	var stoppedFired atomic.Int32
	sched.Reschedule(20*time.Millisecond, func() {
		stoppedFired.Add(1)
	})
	sched.Stop()
	sched.Stop()
	time.Sleep(50 * time.Millisecond)
	if stoppedFired.Load() != 0 {
		t.Fatalf("stopped timer fired %d times, want 0", stoppedFired.Load())
	}
}

func TestBroadcastDedup(t *testing.T) {
	var nilDedup *BroadcastDedup
	if !nilDedup.ShouldEmit("codex", map[string]int{"v": 1}) {
		t.Fatal("nil dedup should allow emit")
	}

	var dedup BroadcastDedup
	if !dedup.ShouldEmit("codex", map[string]int{"v": 1}) {
		t.Fatal("first emit for key should return true")
	}
	if dedup.ShouldEmit("codex", map[string]int{"v": 1}) {
		t.Fatal("identical payload for same key should be deduplicated")
	}
	if !dedup.ShouldEmit("claude", map[string]int{"v": 1}) {
		t.Fatal("identical payload for different key should emit")
	}
	if !dedup.ShouldEmit("codex", map[string]int{"v": 2}) {
		t.Fatal("changed payload for key should emit")
	}
	if dedup.ShouldEmit("codex", make(chan int)) {
		t.Fatal("unmarshalable payload should return false")
	}
}

func TestNoBackgroundUpdatesFromTests(t *testing.T) {
	t.Setenv("CI", "")
	t.Setenv("KONG_DISABLE_AUTO_UPDATE_CHECK", "")
	t.Setenv("KONG_FORCE_AUTO_UPDATE_CHECK", "")
	if ShouldRunBackgroundChecks("auto", "manual", "") {
		t.Fatal("a test may update the agents installed on this machine")
	}
	if !ShouldRunBackgroundChecks("auto", "manual", "http://127.0.0.1/feed") {
		t.Fatal("a test with its own release feed should run its checks")
	}
}

func TestDownloadEndsWhenNothingArrivesAnyMore(t *testing.T) {
	end := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("the first part"))
		w.(http.Flusher).Flush()
		<-end
	}))
	defer srv.Close()
	defer close(end)
	err := DownloadAndVerify(context.Background(), DownloadSpec{
		URL: srv.URL, DestPath: filepath.Join(t.TempDir(), "part.bin"), Silence: 100 * time.Millisecond,
	})
	var op *OpError
	var quiet silence.Error
	if !errors.As(err, &op) || op.Kind != "download_failed" || !errors.As(err, &quiet) {
		t.Fatalf("got %v", err)
	}
}
