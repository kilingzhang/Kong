package usagesvc

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/klauspost/compress/zstd"
	"kong/internal/kongproto"
	"kong/internal/usagesvc/limits"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const (
	scanCacheFilename = "usage_scan_cache_v4.json.zst"
	scanCacheVersion  = 4
	settingsFilename  = "usage_settings.json"
	mtimeSlack        = 36 * time.Hour
)

func sha256HexString(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func defaultScanWorkers() int {
	return min(12, max(4, runtime.NumCPU()))
}

type cachedTranscriptFile struct {
	Provider     kongproto.ProviderKind `json:"provider"`
	Size         int64                  `json:"size"`
	MtimeNano    int64                  `json:"mtimeNano"`
	ResumeOffset int64                  `json:"resumeOffset,omitempty"`
	GuardLen     int                    `json:"guardLen,omitempty"`
	GuardHash    uint64                 `json:"guardHash,omitempty"`
	AgentState   *AgentScanState        `json:"codexState,omitempty"`
	PiState      *PiScanState           `json:"piState,omitempty"`
	Records      []UsageRecord          `json:"records,omitempty"`
	TailRecords  []UsageRecord          `json:"tailRecords,omitempty"`
}

type scanCacheDisk struct {
	Version     int                              `json:"version"`
	Files       map[string]*cachedTranscriptFile `json:"files,omitempty"`
	Antigravity map[string]*cachedAntigravityDB  `json:"antigravity,omitempty"`
	OpenCode    map[string]*cachedOpenCodeDB     `json:"opencode,omitempty"`
}

type settingsDisk struct {
	Version  int                     `json:"version"`
	Settings kongproto.UsageSettings `json:"settings"`
}

// ServiceTierResolver resolves missing service_tier values from session/turn metadata.
type ServiceTierResolver func(sessionID, turnID, model string) kongproto.Speed

// LimitsProvider queries live provider quota snapshots (e.g. Codex rateLimits).
type LimitsProvider func(ctx context.Context, refresh bool) []kongproto.ProviderAccountLimits

// CodexRedeemFunc redeems a Codex rate-limit reset credit using idempotencyKey.
type CodexRedeemFunc func(ctx context.Context, requestID string) (string, error)

// Options configures a usagesvc.Service.
type Options struct {
	StateDir             string
	HostID               string
	HomeDir              string
	Env                  map[string]string
	HTTPClient           *http.Client
	AllowNetworkFetch    bool
	ServiceTierResolver  ServiceTierResolver
	LimitsProvider       LimitsProvider
	CodexRedeemFunc      CodexRedeemFunc
	ClaudeBinaryPath     string
	ClaudeBinaryResolver func(ctx context.Context) string
	ClaudeConfigDirs     func() []string
	GrokBinaryPath       string
	GrokBinaryResolver   func(ctx context.Context) string
	Now                  func() time.Time
}

type inflightScan struct {
	done chan struct{}
	res  kongproto.Summary
	err  error
}

// Service scans local AI coding transcripts, computes priced usage buckets,
// caches incremental scan state, and surfaces live provider quota limits.
type Service struct {
	stateDir             string
	hostID               string
	homeDir              string
	env                  map[string]string
	httpClient           *http.Client
	allowNetworkFetch    bool
	tierResolver         ServiceTierResolver
	claudeConfigDirsFunc func() []string
	now                  func() time.Time
	mu                   sync.Mutex
	scanMu               sync.Mutex
	quotas               providerQuotaCache
	limitsMgr            *limits.Manager
	settings             kongproto.UsageSettings
	caches               transcriptCacheState
	rates                RateTable
	pricing              kongproto.UsagePricing
	ratesLoadedAt        time.Time
	lastRefreshAt        time.Time
	inflight             map[string]*inflightScan
}

// New creates a usage service rooted at opts.StateDir.
func New(opts Options) (*Service, error) {
	home := strings.TrimSpace(opts.HomeDir)
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	hostID := strings.TrimSpace(opts.HostID)
	if hostID == "" {
		hostID, _ = os.Hostname()
	}
	if hostID == "" {
		hostID = "local"
	}
	s := &Service{
		stateDir:             strings.TrimSpace(opts.StateDir),
		hostID:               hostID,
		homeDir:              home,
		env:                  maps.Clone(opts.Env),
		httpClient:           opts.HTTPClient,
		allowNetworkFetch:    opts.AllowNetworkFetch,
		tierResolver:         opts.ServiceTierResolver,
		claudeConfigDirsFunc: opts.ClaudeConfigDirs,
		now:                  nowFn,
		settings:             kongproto.UsageSettings{RetentionDays: kongproto.DefaultRetentionDays},
		inflight:             make(map[string]*inflightScan),
		caches: transcriptCacheState{
			fileCache:        make(map[string]*cachedTranscriptFile),
			antigravityCache: make(map[string]*cachedAntigravityDB),
			openCodeCache:    make(map[string]*cachedOpenCodeDB),
			openCodeRowCache: make(map[string]*openCodeTableRowCache),
		},
		quotas: providerQuotaCache{
			cursorCache:    make(map[string]*cursorAccountCacheEntry),
			cursorLastFail: make(map[string]time.Time),
			cursorSessions: make(map[string]*cursorSession),
		},
	}
	if err := s.loadSettingsLocked(); err != nil {
		return nil, err
	}
	s.loadRatesInitLocked()
	s.limitsMgr = limits.New(limits.Options{
		HostID:              hostID,
		HomeDir:             home,
		Env:                 opts.Env,
		Now:                 nowFn,
		HTTPClient:          opts.HTTPClient,
		AllowNetworkFetch:   opts.AllowNetworkFetch,
		ClaudeBin:           strings.TrimSpace(opts.ClaudeBinaryPath),
		ClaudeBinResolver:   opts.ClaudeBinaryResolver,
		GrokBin:             strings.TrimSpace(opts.GrokBinaryPath),
		GrokBinResolver:     opts.GrokBinaryResolver,
		CodexLimitsProvider: opts.LimitsProvider,
		CodexRedeemFunc:     opts.CodexRedeemFunc,
		CursorLimitsProbe:   s.probeCursorLimits,
		OpenCodeDataDirs:    s.openCodeDataDirs,
		HubLimitSources: func() map[string]kongproto.LimitSourceConfig {
			s.mu.Lock()
			defer s.mu.Unlock()
			if len(s.settings.LimitSources) == 0 {
				return nil
			}
			cp := make(map[string]kongproto.LimitSourceConfig, len(s.settings.LimitSources))
			for k, v := range s.settings.LimitSources {
				cp[k] = v
			}
			return cp
		},
	})
	return s, nil
}

func (s *Service) getenv(key string) string {
	if s.env != nil {
		return strings.TrimSpace(s.env[key])
	}
	return strings.TrimSpace(os.Getenv(key))
}

func (s *Service) expandPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if p == "~" {
		return s.homeDir
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		return filepath.Join(s.homeDir, p[2:])
	}
	return filepath.Clean(p)
}

func (s *Service) loadSettingsLocked() error {
	if s.stateDir == "" {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(s.stateDir, settingsFilename))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read usage settings: %w", err)
	}
	var disk settingsDisk
	if err := json.Unmarshal(raw, &disk); err != nil {
		return fmt.Errorf("decode usage settings: %w", err)
	}
	st := normalizeUsageSettings(disk.Settings)
	s.settings = st
	return nil
}

func normalizeUsageSettings(in kongproto.UsageSettings) kongproto.UsageSettings {
	out := kongproto.UsageSettings{
		RetentionDays: in.RetentionDays,
	}
	if out.RetentionDays == 0 {
		out.RetentionDays = kongproto.DefaultRetentionDays
	} else if out.RetentionDays < 0 {
		out.RetentionDays = -1
	}
	if len(in.PriceOverrides) > 0 {
		out.PriceOverrides = make(map[string]kongproto.ModelPriceOverride, len(in.PriceOverrides))
		for model, ov := range in.PriceOverrides {
			clean := strings.TrimSpace(model)
			if clean == "" {
				continue
			}
			out.PriceOverrides[clean] = ov.Clone()
		}
	}
	if len(in.ModelAliases) > 0 {
		out.ModelAliases = make(map[string]string, len(in.ModelAliases))
		for from, to := range in.ModelAliases {
			cf := strings.TrimSpace(from)
			ct := strings.TrimSpace(to)
			if cf != "" && ct != "" && cf != ct {
				out.ModelAliases[cf] = ct
			}
		}
	}
	if in.ModelFilter != nil {
		normSels := func(sels []kongproto.UsageModelSelector) []kongproto.UsageModelSelector {
			var list []kongproto.UsageModelSelector
			for _, sel := range sels {
				m := strings.TrimSpace(sel.Model)
				p := strings.TrimSpace(sel.Provider)
				if m != "" {
					list = append(list, kongproto.UsageModelSelector{Provider: p, Model: m})
				}
			}
			return list
		}
		inc := normSels(in.ModelFilter.Include)
		exc := normSels(in.ModelFilter.Exclude)
		if len(inc) > 0 || len(exc) > 0 {
			out.ModelFilter = &kongproto.UsageModelFilter{Include: inc, Exclude: exc}
		}
	}
	if len(in.LimitSources) > 0 {
		out.LimitSources = make(map[string]kongproto.LimitSourceConfig, len(in.LimitSources))
		for id, cfg := range in.LimitSources {
			cid := strings.TrimSpace(id)
			u := strings.TrimSpace(cfg.URL)
			if cid == "" || u == "" {
				continue
			}
			k := strings.TrimSpace(cfg.Kind)
			if k == "" {
				k = "cliproxy"
			}
			key := strings.TrimSpace(cfg.ManagementKey)
			out.LimitSources[cid] = kongproto.LimitSourceConfig{
				Kind:          k,
				Label:         strings.TrimSpace(cfg.Label),
				URL:           u,
				ManagementKey: key,
				HasKey:        key != "",
				Enabled:       cfg.Enabled,
			}
		}
		if len(out.LimitSources) == 0 {
			out.LimitSources = nil
		}
	}
	return out
}

func (s *Service) saveSettingsLocked() error {
	if s.stateDir == "" {
		return nil
	}
	data, err := json.MarshalIndent(settingsDisk{
		Version:  1,
		Settings: s.settings,
	}, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(s.stateDir, settingsFilename), data, 0o600)
}

// Settings returns the redacted server usage settings (without exposing hub management keys).
func (s *Service) Settings() kongproto.UsageSettings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.settings.Redacted()
}

// UpdateSettings applies patch atomically, persists it, and returns the redacted settings.
func (s *Service) UpdateSettings(patch kongproto.UsageSettingsPatch) (kongproto.UsageSettings, bool, error) {
	hubsInvalidated := false
	defer func() {
		if hubsInvalidated && s.limitsMgr != nil {
			s.limitsMgr.InvalidateHubCache()
		}
	}()
	s.mu.Lock()
	defer s.mu.Unlock()

	prev, _ := json.Marshal(s.settings)
	next := s.settings.Clone()
	if patch.RetentionDays != nil {
		next.RetentionDays = *patch.RetentionDays
	}
	if len(patch.PriceOverrides) > 0 {
		if next.PriceOverrides == nil {
			next.PriceOverrides = make(map[string]kongproto.ModelPriceOverride)
		}
		for model, ov := range patch.PriceOverrides {
			clean := strings.TrimSpace(model)
			if clean == "" {
				continue
			}
			if ov == nil {
				delete(next.PriceOverrides, clean)
			} else {
				next.PriceOverrides[clean] = ov.Clone()
			}
		}
		if len(next.PriceOverrides) == 0 {
			next.PriceOverrides = nil
		}
	}
	if len(patch.ModelAliases) > 0 {
		if next.ModelAliases == nil {
			next.ModelAliases = make(map[string]string)
		}
		for from, to := range patch.ModelAliases {
			cf := strings.TrimSpace(from)
			if cf == "" {
				continue
			}
			if to == nil || strings.TrimSpace(*to) == "" {
				delete(next.ModelAliases, cf)
			} else {
				ct := strings.TrimSpace(*to)
				if cf != ct {
					next.ModelAliases[cf] = ct
				}
			}
		}
		if len(next.ModelAliases) == 0 {
			next.ModelAliases = nil
		}
	}
	if patch.ClearModelFilter {
		next.ModelFilter = nil
	} else if patch.ModelFilter != nil {
		next.ModelFilter = patch.ModelFilter.Clone()
	}
	hubsTouched := false
	if len(patch.LimitSources) > 0 {
		hubsTouched = true
		if next.LimitSources == nil {
			next.LimitSources = make(map[string]kongproto.LimitSourceConfig)
		}
		for id, cfg := range patch.LimitSources {
			cid := strings.TrimSpace(id)
			if cid == "" {
				continue
			}
			if cfg == nil {
				delete(next.LimitSources, cid)
				continue
			}
			cp := *cfg
			if strings.TrimSpace(cp.ManagementKey) == "" {
				if prevCfg, exists := next.LimitSources[cid]; exists {
					cp.ManagementKey = prevCfg.ManagementKey
				}
			}
			next.LimitSources[cid] = cp
		}
		if len(next.LimitSources) == 0 {
			next.LimitSources = nil
		}
	}

	next = normalizeUsageSettings(next)
	cur, _ := json.Marshal(next)
	if string(prev) == string(cur) {
		return s.settings.Redacted(), false, nil
	}
	old := s.settings
	s.settings = next
	if err := s.saveSettingsLocked(); err != nil {
		s.settings = old
		return kongproto.UsageSettings{}, false, err
	}
	if hubsTouched {
		hubsInvalidated = true
	}
	return s.settings.Redacted(), true, nil
}

func mergeRateTables(base, top RateTable) RateTable {
	out := make(RateTable, len(base)+len(top))
	for k, v := range base {
		out[k] = v
	}
	for k, v := range top {
		out[k] = v
	}
	return out
}

func (s *Service) loadRatesInitLocked() {
	base := builtinRates()
	if s.stateDir != "" {
		if tbl, pr, fetchedAt, err := loadRatesFromDisk(filepath.Join(s.stateDir, ratesCacheFilename)); err == nil && len(tbl) > 0 {
			merged := mergeRateTables(base, tbl)
			pr.KnownModels = len(merged)
			s.rates = merged
			s.pricing = pr
			s.ratesLoadedAt = fetchedAt
			return
		}
	}
	s.rates = base
	s.pricing = kongproto.UsagePricing{
		Status:      "bundled",
		Source:      "kong-builtin",
		KnownModels: len(base),
	}
}

// RefreshRates refreshes the LiteLLM pricing cache (throttled to ratesRefreshFloor unless forced or expired).
func (s *Service) RefreshRates(ctx context.Context) (kongproto.UsagePricing, error) {
	s.mu.Lock()
	allowNet := s.allowNetworkFetch || s.httpClient != nil
	client := s.httpClient
	now := s.now()
	if !s.lastRefreshAt.IsZero() && now.Sub(s.lastRefreshAt) < ratesRefreshFloor && s.pricing.KnownModels > 0 {
		pr := s.pricing
		s.mu.Unlock()
		return pr, nil
	}
	if !allowNet {
		pr := s.pricing
		s.mu.Unlock()
		return pr, nil
	}
	s.lastRefreshAt = now
	s.mu.Unlock()

	raw, err := fetchLiteLLMRates(ctx, client)
	if err != nil {
		s.mu.Lock()
		pr := s.pricing
		s.mu.Unlock()
		return pr, err
	}
	tbl, err := ParseLiteLLMRateTable(raw)
	if err != nil || len(tbl) == 0 {
		s.mu.Lock()
		pr := s.pricing
		s.mu.Unlock()
		if err == nil {
			err = errors.New("empty rate table")
		}
		return pr, err
	}
	_ = saveRatesToDisk(s.stateDir, raw, now)
	merged := mergeRateTables(builtinRates(), tbl)

	s.mu.Lock()
	s.rates = merged
	s.ratesLoadedAt = now
	s.pricing = kongproto.UsagePricing{
		Status:      "fresh",
		Source:      "litellm",
		FetchedAt:   now.UTC().Format(time.RFC3339),
		KnownModels: len(merged),
	}
	pr := s.pricing
	s.mu.Unlock()
	return pr, nil
}

func (s *Service) maybeEnsureFreshRates(ctx context.Context) {
	s.mu.Lock()
	allowNet := s.allowNetworkFetch || s.httpClient != nil
	stale := s.ratesLoadedAt.IsZero() || s.now().Sub(s.ratesLoadedAt) > ratesTTL
	recentAttempt := !s.lastRefreshAt.IsZero() && s.now().Sub(s.lastRefreshAt) < ratesRefreshFloor
	s.mu.Unlock()
	if allowNet && stale && !recentAttempt {
		_, _ = s.RefreshRates(ctx)
	}
}

func (s *Service) loadScanCacheLocked() {
	if s.caches.cacheLoaded {
		return
	}
	s.caches.cacheLoaded = true
	if s.stateDir == "" {
		return
	}
	if disk, ok := readScanCacheZstd(filepath.Join(s.stateDir, scanCacheFilename), scanCacheVersion); ok {
		s.applyScanCacheDiskLocked(disk)
		return
	}
	legacyPath := filepath.Join(s.stateDir, "usage_scan_cache_v3.json")
	raw, err := os.ReadFile(legacyPath)
	if err != nil {
		return
	}
	var disk scanCacheDisk
	if err := json.Unmarshal(raw, &disk); err != nil || disk.Version != 3 {
		return
	}
	for _, entry := range disk.Files {
		if entry == nil {
			continue
		}
		if len(entry.Records) > 0 {
			entry.Records = compactUsageRecords(entry.Records)
		}
		if len(entry.TailRecords) > 0 {
			entry.TailRecords = compactUsageRecords(entry.TailRecords)
		}
	}
	s.applyScanCacheDiskLocked(disk)
	s.caches.cacheDirty = true
}

func (s *Service) applyScanCacheDiskLocked(disk scanCacheDisk) {
	if disk.Files != nil {
		s.caches.fileCache = disk.Files
	}
	if disk.Antigravity != nil {
		s.caches.antigravityCache = disk.Antigravity
	}
	if disk.OpenCode != nil {
		s.caches.openCodeCache = disk.OpenCode
	}
}

const defaultAsyncCacheRecordThreshold = 4000

func (s *Service) shouldSyncSaveScanCacheLocked() bool {
	if !s.caches.cacheDirty || s.stateDir == "" {
		return false
	}
	thresh := s.caches.asyncCacheThreshold
	if thresh == 0 {
		thresh = defaultAsyncCacheRecordThreshold
	}
	if thresh < 0 {
		return false
	}
	n := 0
	for _, e := range s.caches.fileCache {
		if e != nil {
			n += len(e.Records) + len(e.TailRecords)
			if n > thresh {
				return false
			}
		}
	}
	for _, e := range s.caches.antigravityCache {
		if e != nil {
			n += len(e.Candidates)
			if n > thresh {
				return false
			}
		}
	}
	for _, e := range s.caches.openCodeCache {
		if e != nil {
			n += len(e.Records)
			if n > thresh {
				return false
			}
		}
	}
	return true
}

func (s *Service) scheduleSaveScanCacheLocked() {
	if !s.caches.cacheDirty || s.stateDir == "" || s.caches.cacheSaving {
		return
	}
	s.caches.cacheSaving = true
	s.caches.cacheFlushDone = make(chan struct{})
	go s.runSaveScanCacheWorker()
}

func (s *Service) runSaveScanCacheWorker() {
	for {
		s.mu.Lock()
		if !s.caches.cacheDirty || s.stateDir == "" {
			done := s.caches.cacheFlushDone
			s.caches.cacheSaving = false
			s.caches.cacheFlushDone = nil
			s.mu.Unlock()
			if done != nil {
				close(done)
			}
			return
		}
		stateDir := s.stateDir
		files := make(map[string]*cachedTranscriptFile, len(s.caches.fileCache))
		for k, v := range s.caches.fileCache {
			files[k] = v
		}
		agys := make(map[string]*cachedAntigravityDB, len(s.caches.antigravityCache))
		for k, v := range s.caches.antigravityCache {
			agys[k] = v
		}
		ocs := make(map[string]*cachedOpenCodeDB, len(s.caches.openCodeCache))
		for k, v := range s.caches.openCodeCache {
			ocs[k] = v
		}
		s.caches.cacheDirty = false
		s.mu.Unlock()

		target := filepath.Join(stateDir, scanCacheFilename)
		if err := writeScanCacheZstd(target, scanCacheDisk{
			Version:     scanCacheVersion,
			Files:       files,
			Antigravity: agys,
			OpenCode:    ocs,
		}); err == nil {
			for _, legacy := range []string{
				"usage_scan_cache_v1.json",
				"usage_scan_cache_v2.json",
				"usage_scan_cache_v3.json",
			} {
				_ = os.Remove(filepath.Join(stateDir, legacy))
			}
		}
	}
}

// FlushCache waits for any pending or in-flight scan cache write to finish on disk.
func (s *Service) FlushCache() {
	for {
		s.mu.Lock()
		if s.caches.cacheDirty && s.stateDir != "" && !s.caches.cacheSaving {
			s.scheduleSaveScanCacheLocked()
		}
		done := s.caches.cacheFlushDone
		saving := s.caches.cacheSaving
		s.mu.Unlock()
		if !saving || done == nil {
			return
		}
		<-done
	}
}

func readScanCacheZstd(path string, expectedVersion int) (scanCacheDisk, bool) {
	f, err := os.Open(path)
	if err != nil {
		return scanCacheDisk{}, false
	}
	defer f.Close()
	zr, err := zstd.NewReader(bufio.NewReaderSize(f, 256*1024))
	if err != nil {
		return scanCacheDisk{}, false
	}
	defer zr.Close()
	var disk scanCacheDisk
	if err := json.NewDecoder(zr).Decode(&disk); err != nil || disk.Version != expectedVersion {
		return scanCacheDisk{}, false
	}
	return disk, true
}

func writeScanCacheZstd(path string, disk scanCacheDisk) (retErr error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := f.Name()
	defer func() {
		if retErr != nil {
			_ = os.Remove(tmpName)
		}
	}()
	bw := bufio.NewWriterSize(f, 256*1024)
	zw, err := zstd.NewWriter(bw, zstd.WithEncoderLevel(zstd.SpeedFastest))
	if err != nil {
		_ = f.Close()
		return err
	}
	enc := json.NewEncoder(zw)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(disk); err != nil {
		_ = zw.Close()
		_ = f.Close()
		return err
	}
	if err := zw.Close(); err != nil {
		_ = f.Close()
		return err
	}
	if err := bw.Flush(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}
