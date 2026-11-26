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
	"testing"
	"time"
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
