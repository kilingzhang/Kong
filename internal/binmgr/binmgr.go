package binmgr

import (
	"cmp"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"hash"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"kong/internal/silence"
)

// OpError classifies a managed CLI download, verification, extraction, or install failure.
type OpError struct {
	Kind   string
	Detail string
	Cause  error
}

func (e *OpError) Error() string {
	if e == nil {
		return ""
	}
	if e.Detail != "" {
		return e.Detail
	}
	if e.Cause != nil {
		return e.Cause.Error()
	}
	return e.Kind
}

func (e *OpError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// ProbeRecord stores a stat-fingerprinted CLI version probe result on disk and in memory.
type ProbeRecord struct {
	RealPath   string `json:"real_path"`
	VersionRaw string `json:"version_raw"`
	CheckedAt  int64  `json:"checked_at"`
}

// BuildExecutableFingerprint builds a cache key incorporating both symlink and target file metadata
// so binary upgrades or wrapper updates immediately invalidate stale version probes.
func BuildExecutableFingerprint(execPath, realPath string) (string, bool) {
	eInfo, err := os.Stat(execPath)
	if err != nil || eInfo.IsDir() {
		return "", false
	}
	rInfo := eInfo
	if realPath != "" && realPath != execPath {
		if ri, rErr := os.Stat(realPath); rErr == nil && !ri.IsDir() {
			rInfo = ri
		}
	}
	return fmt.Sprintf("%s|%s|%d|%d|%o|%d|%d",
		filepath.Clean(execPath),
		filepath.Clean(realPath),
		rInfo.Size(),
		rInfo.ModTime().UnixNano(),
		rInfo.Mode().Perm(),
		eInfo.Size(),
		eInfo.ModTime().UnixNano(),
	), true
}

// ProbeCache provides a thread-safe, size-bounded stat-fingerprint cache for CLI version probes.
type ProbeCache struct {
	mu         sync.Mutex
	maxEntries int
	entries    map[string]ProbeRecord
}

func NewProbeCache(maxEntries int) *ProbeCache {
	if maxEntries <= 0 {
		maxEntries = 64
	}
	return &ProbeCache{
		maxEntries: maxEntries,
		entries:    make(map[string]ProbeRecord),
	}
}

func (c *ProbeCache) Get(key string) (ProbeRecord, bool) {
	if c == nil || key == "" {
		return ProbeRecord{}, false
	}
	c.mu.Lock()
	rec, ok := c.entries[key]
	c.mu.Unlock()
	return rec, ok
}

func (c *ProbeCache) Put(key string, rec ProbeRecord) {
	if c == nil || key == "" {
		return
	}
	c.mu.Lock()
	if c.entries == nil {
		c.entries = make(map[string]ProbeRecord)
	}
	if len(c.entries) >= c.maxEntries {
		clear(c.entries)
	}
	c.entries[key] = rec
	c.mu.Unlock()
}

func (c *ProbeCache) Import(src map[string]ProbeRecord) {
	if c == nil || len(src) == 0 {
		return
	}
	c.mu.Lock()
	if c.entries == nil {
		c.entries = make(map[string]ProbeRecord)
	}
	for k, v := range src {
		if len(c.entries) >= c.maxEntries {
			break
		}
		c.entries[k] = v
	}
	c.mu.Unlock()
}

func (c *ProbeCache) Export() map[string]ProbeRecord {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) == 0 {
		return nil
	}
	return maps.Clone(c.entries)
}

func (c *ProbeCache) InvalidateUnder(root string) {
	if c == nil || strings.TrimSpace(root) == "" {
		return
	}
	cleanRoot := filepath.Clean(root)
	c.mu.Lock()
	for k := range c.entries {
		if strings.Contains(k, cleanRoot) {
			delete(c.entries, k)
		}
	}
	c.mu.Unlock()
}

func (c *ProbeCache) Clear() {
	if c == nil {
		return
	}
	c.mu.Lock()
	clear(c.entries)
	c.mu.Unlock()
}

// ScheduleMode specifies why the background update-check timer is being armed.
type ScheduleMode uint8

const (
	ScheduleBoot ScheduleMode = iota
	ScheduleConfigChange
	ScheduleNextInterval
)

// ShouldRunBackgroundChecks reports whether periodic background update checks are permitted.
func ShouldRunBackgroundChecks(updatePolicy, manualPolicyValue, customFeedURL string) bool {
	if updatePolicy == manualPolicyValue {
		return false
	}
	if os.Getenv("KONG_DISABLE_AUTO_UPDATE_CHECK") == "1" {
		return false
	}
	if (os.Getenv("CI") == "true" || inTest()) && strings.TrimSpace(customFeedURL) == "" && os.Getenv("KONG_FORCE_AUTO_UPDATE_CHECK") != "1" {
		return false
	}
	return true
}

// inTest reports whether a Go test is running. An automatic update there would
// change the agents installed on the machine itself.
func inTest() bool { return flag.Lookup("test.v") != nil }

// ComputeAutoCheckDelay computes the next timer duration without waking early when recently checked.
func ComputeAutoCheckDelay(
	mode ScheduleMode,
	lastCheckedAt int64,
	interval time.Duration,
	defaultBootDelay time.Duration,
	overrideBootDelay time.Duration,
) time.Duration {
	bootDelay := defaultBootDelay
	if overrideBootDelay > 0 {
		bootDelay = overrideBootDelay
	}
	switch mode {
	case ScheduleNextInterval:
		return interval
	case ScheduleConfigChange:
		if lastCheckedAt > 0 {
			if elapsed := time.Since(time.UnixMilli(lastCheckedAt)); elapsed >= 0 && elapsed < interval {
				return interval - elapsed
			}
		}
		if overrideBootDelay > 0 {
			return overrideBootDelay
		}
		return 150 * time.Millisecond
	default:
		if lastCheckedAt > 0 {
			if elapsed := time.Since(time.UnixMilli(lastCheckedAt)); elapsed >= 0 && elapsed < interval {
				return max(bootDelay, interval-elapsed)
			}
		}
		return bootDelay
	}
}

// DownloadSpec configures a size-bounded, cryptographically verified release download.
type DownloadSpec struct {
	Label            string
	URL              string
	UserAgent        string
	DestPath         string
	HTTPClient       *http.Client
	ExpectedBytes    int64 // > 0 enforces exact downloaded byte count
	MaxBytes         int64 // > 0 enforces ceiling when ExpectedBytes == 0
	SHA512           string
	SHA256           string
	RequireDigest    bool
	ProgressThrottle time.Duration
	// Silence ends a download from which nothing arrives any more. Zero means
	// downloadSilence.
	Silence         time.Duration
	OnTotalResolved func(totalBytes int64)
	OnProgress      func(downloaded, totalBytes int64)
}

// downloadSilence is how long nothing may arrive. A line that died without a
// word would otherwise hold the installation, and every later one, for good.
const downloadSilence = time.Minute

// DownloadAndVerify streams a release asset to DestPath (`O_EXCL`), enforces size limits,
// verifies SHA-512 or SHA-256 digests before returning, and emits throttled byte progress.
func DownloadAndVerify(ctx context.Context, spec DownloadSpec) error {
	label := strings.TrimSpace(spec.Label)
	if label == "" {
		label = "CLI"
	}
	if strings.TrimSpace(spec.URL) == "" {
		return &OpError{Kind: "download_failed", Detail: fmt.Sprintf("Missing download URL for %s.", label)}
	}
	ctx, heard, stop := silence.Watch(ctx, cmp.Or(spec.Silence, downloadSilence))
	defer stop()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, spec.URL, nil)
	if err != nil {
		return &OpError{Kind: "download_failed", Detail: fmt.Sprintf("Invalid download URL: %v", err), Cause: err}
	}
	if ua := strings.TrimSpace(spec.UserAgent); ua != "" {
		req.Header.Set("User-Agent", ua)
	}
	client := spec.HTTPClient
	if client == nil {
		client = http.DefaultClient
	}

	resp, err := client.Do(req)
	if err != nil {
		if quiet, ok := silence.Ended(ctx); ok {
			err = quiet
		}
		return &OpError{Kind: "download_failed", Detail: fmt.Sprintf("%s download failed: %v", label, err), Cause: err}
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &OpError{Kind: "download_failed", Detail: fmt.Sprintf("Download server returned HTTP %d.", resp.StatusCode)}
	}

	totalBytes := spec.ExpectedBytes
	if totalBytes <= 0 && resp.ContentLength > 0 {
		totalBytes = resp.ContentLength
	}
	if totalBytes > 0 && spec.OnTotalResolved != nil {
		spec.OnTotalResolved(totalBytes)
	}

	outFile, err := os.OpenFile(spec.DestPath, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return &OpError{Kind: "download_failed", Detail: fmt.Sprintf("Create archive file: %v", err), Cause: err}
	}
	defer outFile.Close()

	var (
		hasher      hash.Hash
		expectedHex string
		digestLabel string
	)
	if s512 := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(spec.SHA512), "sha512:")); s512 != "" {
		hasher = sha512.New()
		expectedHex = s512
		digestLabel = "checksum"
	} else if s256 := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(spec.SHA256), "sha256:")); s256 != "" {
		hasher = sha256.New()
		expectedHex = s256
		digestLabel = "SHA-256"
	} else if spec.RequireDigest {
		return &OpError{Kind: "checksum_mismatch", Detail: fmt.Sprintf("%s release metadata is missing a cryptographic checksum.", label)}
	}

	maxAllowed := spec.MaxBytes
	if spec.ExpectedBytes > 0 {
		maxAllowed = spec.ExpectedBytes
	}
	throttle := spec.ProgressThrottle
	if throttle <= 0 {
		throttle = 100 * time.Millisecond
	}

	body := silence.Reader(resp.Body, heard)
	buf := make([]byte, 64*1024)
	var downloaded int64
	lastEmit := time.Time{}

	for {
		n, readErr := body.Read(buf)
		if n > 0 {
			chunk := buf[:n]
			downloaded += int64(n)
			if maxAllowed > 0 && downloaded > maxAllowed {
				return &OpError{Kind: "checksum_mismatch", Detail: fmt.Sprintf("The %s download exceeded its allowed size.", label)}
			}
			if _, wErr := outFile.Write(chunk); wErr != nil {
				return &OpError{Kind: "download_failed", Detail: fmt.Sprintf("Write archive file: %v", wErr), Cause: wErr}
			}
			if hasher != nil {
				_, _ = hasher.Write(chunk)
			}
			if spec.OnProgress != nil && (time.Since(lastEmit) >= throttle || (totalBytes > 0 && downloaded >= totalBytes)) {
				lastEmit = time.Now()
				spec.OnProgress(downloaded, totalBytes)
			}
		}
		if readErr == io.EOF {
			break
		}
		if quiet, ok := silence.Ended(ctx); ok {
			readErr = quiet
		} else if err := ctx.Err(); err != nil {
			return err
		}
		if readErr != nil {
			return &OpError{Kind: "download_failed", Detail: fmt.Sprintf("Interrupted reading %s archive: %v", label, readErr), Cause: readErr}
		}
	}

	if err := outFile.Sync(); err != nil {
		return &OpError{Kind: "download_failed", Detail: fmt.Sprintf("Flush archive file: %v", err), Cause: err}
	}
	if spec.ExpectedBytes > 0 && downloaded != spec.ExpectedBytes {
		return &OpError{
			Kind:   "checksum_mismatch",
			Detail: fmt.Sprintf("Downloaded archive size %d bytes does not match expected %d bytes.", downloaded, spec.ExpectedBytes),
		}
	}
	if hasher != nil && expectedHex != "" {
		if actualHex := hex.EncodeToString(hasher.Sum(nil)); actualHex != expectedHex {
			return &OpError{
				Kind:   "checksum_mismatch",
				Detail: fmt.Sprintf("The %s download failed its %s verification. Nothing was installed.", label, digestLabel),
			}
		}
	}
	return nil
}

// AtomicReplaceDir atomically swaps stagedDir into destDir inside parentRoot,
// rolling back any prior destDir copy if the final rename fails.
func AtomicReplaceDir(parentRoot, stagedDir, destDir string) error {
	if parentRoot == "" || stagedDir == "" || destDir == "" {
		return errors.New("invalid directory replacement arguments")
	}
	var backupDir string
	if _, statErr := os.Stat(destDir); statErr == nil {
		tmpBackup, bErr := os.MkdirTemp(parentRoot, ".backup-*")
		if bErr != nil {
			return bErr
		}
		_ = os.RemoveAll(tmpBackup)
		if rErr := os.Rename(destDir, tmpBackup); rErr != nil {
			return rErr
		}
		backupDir = tmpBackup
	}
	if err := os.Rename(stagedDir, destDir); err != nil {
		if backupDir != "" {
			_ = os.Rename(backupDir, destDir)
		}
		return err
	}
	if backupDir != "" {
		_ = os.RemoveAll(backupDir)
	}
	return nil
}

// AutoCheckScheduler manages a debounced or interval background timer for periodic update checks.
type AutoCheckScheduler struct {
	mu    sync.Mutex
	timer *time.Timer
}

// Reschedule replaces any active timer with a new one firing after delay, or stops when delay <= 0 or fn == nil.
func (s *AutoCheckScheduler) Reschedule(delay time.Duration, fn func()) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	if delay > 0 && fn != nil {
		s.timer = time.AfterFunc(delay, fn)
	}
	s.mu.Unlock()
}

// Stop cancels any pending timer and clears scheduler state.
func (s *AutoCheckScheduler) Stop() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	s.mu.Unlock()
}

// BroadcastDedup suppresses consecutive identical JSON state broadcasts per key.
type BroadcastDedup struct {
	mu   sync.Mutex
	last map[string]string
}

// ShouldEmit marshals payload as JSON and reports true if the encoded value changed for key.
func (d *BroadcastDedup) ShouldEmit(key string, payload any) bool {
	if d == nil {
		return true
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return false
	}
	encoded := string(raw)
	d.mu.Lock()
	if d.last == nil {
		d.last = make(map[string]string)
	}
	unchanged := d.last[key] == encoded
	if !unchanged {
		d.last[key] = encoded
	}
	d.mu.Unlock()
	return !unchanged
}
