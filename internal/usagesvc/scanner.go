package usagesvc

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/klauspost/compress/zstd"
)

const (
	scanCacheFilename = "usage_scan_cache_v4.json.zst"
	scanCacheVersion  = 4
	settingsFilename  = "usage_settings.json"
	mtimeSlack        = 36 * time.Hour
)

func defaultScanWorkers() int {
	return min(12, max(4, runtime.NumCPU()))
}

type cachedTranscriptFile struct {
	Provider     ProviderKind    `json:"provider"`
	Size         int64           `json:"size"`
	MtimeNano    int64           `json:"mtimeNano"`
	ResumeOffset int64           `json:"resumeOffset,omitempty"`
	GuardLen     int             `json:"guardLen,omitempty"`
	GuardHash    uint64          `json:"guardHash,omitempty"`
	AgentState   *AgentScanState `json:"codexState,omitempty"`
	PiState      *PiScanState    `json:"piState,omitempty"`
	Records      []UsageRecord   `json:"records,omitempty"`
	TailRecords  []UsageRecord   `json:"tailRecords,omitempty"`
}

type scanCacheDisk struct {
	Version     int                              `json:"version"`
	Files       map[string]*cachedTranscriptFile `json:"files,omitempty"`
	Antigravity map[string]*cachedAntigravityDB  `json:"antigravity,omitempty"`
	OpenCode    map[string]*cachedOpenCodeDB     `json:"opencode,omitempty"`
}

type settingsDisk struct {
	Version  int           `json:"version"`
	Settings UsageSettings `json:"settings"`
}

// ServiceTierResolver resolves missing service_tier values from session/turn metadata.
type ServiceTierResolver func(sessionID, turnID, model string) Speed

// LimitsProvider queries live provider quota snapshots (e.g. Codex rateLimits).
type LimitsProvider func(ctx context.Context, refresh bool) []ProviderAccountLimits

// CodexRedeemFunc redeems a Codex rate-limit reset credit using idempotencyKey.
type CodexRedeemFunc func(ctx context.Context, requestID string) (string, error)

// Options configures a usagesvc.Service.
type Options struct {
	StateDir                string
	HostID                  string
	HomeDir                 string
	Env                     map[string]string
	HTTPClient              *http.Client
	AllowNetworkFetch       bool
	ServiceTierResolver     ServiceTierResolver
	LimitsProvider          LimitsProvider
	CodexRedeemFunc         CodexRedeemFunc
	ClaudeBinaryPath        string
	ClaudeBinaryResolver    func(ctx context.Context) string
	ClaudeConfigDirs        func() []string
	GrokBinaryPath          string
	GrokBinaryResolver      func(ctx context.Context) string
	Now                     func() time.Time
	AntigravityOAuthURL     string
	AntigravityAPIEndpoints []string
	AntigravityKeychainRead func(ctx context.Context) (string, error)
}

type inflightScan struct {
	done chan struct{}
	res  Summary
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
	limitsProvider       LimitsProvider
	codexRedeemFunc      CodexRedeemFunc
	claudeBin            string
	claudeBinResolver    func(ctx context.Context) string
	claudeConfigDirsFunc func() []string
	grokBin              string
	grokBinResolver      func(ctx context.Context) string
	now                  func() time.Time
	agyOAuthURL          string
	agyAPIEndpoints      []string
	agyKeychainRead      func(ctx context.Context) (string, error)

	mu                      sync.Mutex
	scanMu                  sync.Mutex
	redeemMu                sync.Mutex
	settings                UsageSettings
	fileCache               map[string]*cachedTranscriptFile
	antigravityCache        map[string]*cachedAntigravityDB
	openCodeCache           map[string]*cachedOpenCodeDB
	openCodeRowCache        map[string]*openCodeTableRowCache
	agyTokenCache           map[string]*antigravityCachedToken
	agyLastLimits           []ProviderAccountLimits
	agyLimitsAt             time.Time
	cursorCache             map[string]*cursorAccountCacheEntry
	cursorLastFail          map[string]time.Time
	cursorCacheLoaded       bool
	cursorSessions          map[string]*cursorSession
	cursorLastLimits        []ProviderAccountLimits
	cursorLimitsAt          time.Time
	claudeLastLimits        []ProviderAccountLimits
	claudeLimitsAt          time.Time
	claudeProbedCLIVer      string
	claudePendingRedeemReqs map[string]string // creditID -> idempotent request_id across unsettled failures
	grokRefreshMu           sync.Mutex
	grokLastLimits          []ProviderAccountLimits
	grokLimitsAt            time.Time
	grokMemToken            *grokCachedToken
	grokFailedRefreshFP     string
	openCodeLastLimits      []ProviderAccountLimits
	openCodeLimitsAt        time.Time
	hubLastLimits           []ProviderAccountLimits
	hubLastErrors           []string
	hubLimitsAt             time.Time
	cacheLoaded             bool
	cacheDirty              bool
	cacheSaving             bool
	cacheFlushDone          chan struct{}
	asyncCacheThreshold     int
	coveredSinceMs          *int64
	rates                   RateTable
	pricing                 UsagePricing
	ratesLoadedAt           time.Time
	lastRefreshAt           time.Time
	inflight                map[string]*inflightScan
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
	agyKeychainRead := opts.AntigravityKeychainRead
	if agyKeychainRead == nil {
		agyKeychainRead = readAntigravityKeychain
	}
	s := &Service{
		stateDir:             strings.TrimSpace(opts.StateDir),
		hostID:               hostID,
		homeDir:              home,
		env:                  maps.Clone(opts.Env),
		httpClient:           opts.HTTPClient,
		allowNetworkFetch:    opts.AllowNetworkFetch,
		tierResolver:         opts.ServiceTierResolver,
		limitsProvider:       opts.LimitsProvider,
		codexRedeemFunc:      opts.CodexRedeemFunc,
		claudeBin:            strings.TrimSpace(opts.ClaudeBinaryPath),
		claudeBinResolver:    opts.ClaudeBinaryResolver,
		claudeConfigDirsFunc: opts.ClaudeConfigDirs,
		grokBin:              strings.TrimSpace(opts.GrokBinaryPath),
		grokBinResolver:      opts.GrokBinaryResolver,
		now:                  nowFn,
		agyOAuthURL:          strings.TrimSpace(opts.AntigravityOAuthURL),
		agyAPIEndpoints:      append([]string(nil), opts.AntigravityAPIEndpoints...),
		agyKeychainRead:      agyKeychainRead,
		settings:             UsageSettings{RetentionDays: DefaultRetentionDays},
		fileCache:            make(map[string]*cachedTranscriptFile),
		antigravityCache:     make(map[string]*cachedAntigravityDB),
		openCodeCache:        make(map[string]*cachedOpenCodeDB),
		openCodeRowCache:     make(map[string]*openCodeTableRowCache),
		agyTokenCache:        make(map[string]*antigravityCachedToken),
		cursorCache:          make(map[string]*cursorAccountCacheEntry),
		cursorLastFail:       make(map[string]time.Time),
		cursorSessions:       make(map[string]*cursorSession),
		inflight:             make(map[string]*inflightScan),
	}
	if err := s.loadSettingsLocked(); err != nil {
		return nil, err
	}
	s.loadRatesInitLocked()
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

func normalizeUsageSettings(in UsageSettings) UsageSettings {
	out := UsageSettings{
		RetentionDays: in.RetentionDays,
	}
	if out.RetentionDays == 0 {
		out.RetentionDays = DefaultRetentionDays
	} else if out.RetentionDays < 0 {
		out.RetentionDays = -1
	}
	if len(in.PriceOverrides) > 0 {
		out.PriceOverrides = make(map[string]ModelPriceOverride, len(in.PriceOverrides))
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
		normSels := func(sels []UsageModelSelector) []UsageModelSelector {
			var list []UsageModelSelector
			for _, sel := range sels {
				m := strings.TrimSpace(sel.Model)
				p := strings.TrimSpace(sel.Provider)
				if m != "" {
					list = append(list, UsageModelSelector{Provider: p, Model: m})
				}
			}
			return list
		}
		inc := normSels(in.ModelFilter.Include)
		exc := normSels(in.ModelFilter.Exclude)
		if len(inc) > 0 || len(exc) > 0 {
			out.ModelFilter = &UsageModelFilter{Include: inc, Exclude: exc}
		}
	}
	if len(in.LimitSources) > 0 {
		out.LimitSources = make(map[string]LimitSourceConfig, len(in.LimitSources))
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
			out.LimitSources[cid] = LimitSourceConfig{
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
func (s *Service) Settings() UsageSettings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.settings.Redacted()
}

// UpdateSettings applies patch atomically, persists it, and returns the redacted settings.
func (s *Service) UpdateSettings(patch UsageSettingsPatch) (UsageSettings, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	prev, _ := json.Marshal(s.settings)
	next := s.settings.Clone()
	if patch.RetentionDays != nil {
		next.RetentionDays = *patch.RetentionDays
	}
	if len(patch.PriceOverrides) > 0 {
		if next.PriceOverrides == nil {
			next.PriceOverrides = make(map[string]ModelPriceOverride)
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
			next.LimitSources = make(map[string]LimitSourceConfig)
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
		return UsageSettings{}, false, err
	}
	if hubsTouched {
		s.hubLimitsAt = time.Time{}
		s.hubLastLimits = nil
		s.hubLastErrors = nil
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
	s.pricing = UsagePricing{
		Status:      "bundled",
		Source:      "kong-builtin",
		KnownModels: len(base),
	}
}

// RefreshRates refreshes the LiteLLM pricing cache (throttled to ratesRefreshFloor unless forced or expired).
func (s *Service) RefreshRates(ctx context.Context) (UsagePricing, error) {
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
	s.pricing = UsagePricing{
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
	if s.cacheLoaded {
		return
	}
	s.cacheLoaded = true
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
	s.cacheDirty = true
}

func (s *Service) applyScanCacheDiskLocked(disk scanCacheDisk) {
	if disk.Files != nil {
		s.fileCache = disk.Files
	}
	if disk.Antigravity != nil {
		s.antigravityCache = disk.Antigravity
	}
	if disk.OpenCode != nil {
		s.openCodeCache = disk.OpenCode
	}
}

const defaultAsyncCacheRecordThreshold = 4000

func (s *Service) shouldSyncSaveScanCacheLocked() bool {
	if !s.cacheDirty || s.stateDir == "" {
		return false
	}
	thresh := s.asyncCacheThreshold
	if thresh == 0 {
		thresh = defaultAsyncCacheRecordThreshold
	}
	if thresh < 0 {
		return false
	}
	n := 0
	for _, e := range s.fileCache {
		if e != nil {
			n += len(e.Records) + len(e.TailRecords)
			if n > thresh {
				return false
			}
		}
	}
	for _, e := range s.antigravityCache {
		if e != nil {
			n += len(e.Candidates)
			if n > thresh {
				return false
			}
		}
	}
	for _, e := range s.openCodeCache {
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
	if !s.cacheDirty || s.stateDir == "" || s.cacheSaving {
		return
	}
	s.cacheSaving = true
	s.cacheFlushDone = make(chan struct{})
	go s.runSaveScanCacheWorker()
}

func (s *Service) runSaveScanCacheWorker() {
	for {
		s.mu.Lock()
		if !s.cacheDirty || s.stateDir == "" {
			done := s.cacheFlushDone
			s.cacheSaving = false
			s.cacheFlushDone = nil
			s.mu.Unlock()
			if done != nil {
				close(done)
			}
			return
		}
		stateDir := s.stateDir
		files := make(map[string]*cachedTranscriptFile, len(s.fileCache))
		for k, v := range s.fileCache {
			files[k] = v
		}
		agys := make(map[string]*cachedAntigravityDB, len(s.antigravityCache))
		for k, v := range s.antigravityCache {
			agys[k] = v
		}
		ocs := make(map[string]*cachedOpenCodeDB, len(s.openCodeCache))
		for k, v := range s.openCodeCache {
			ocs[k] = v
		}
		s.cacheDirty = false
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
		if s.cacheDirty && s.stateDir != "" && !s.cacheSaving {
			s.scheduleSaveScanCacheLocked()
		}
		done := s.cacheFlushDone
		saving := s.cacheSaving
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

type providerDirSpec struct {
	provider ProviderKind
	homePath string
	scanDir  string
	fileName string // optional exact basename filter (e.g. "updates.jsonl")
	ext      string // ".jsonl" (plus ".jsonl.zst") or ".json"
}

func (s *Service) providerDirs() []providerDirSpec {
	var specs []providerDirSpec

	// 1. Codex
	codexHome := s.getenv("CODEX_HOME")
	if codexHome == "" {
		codexHome = filepath.Join(s.homeDir, ".codex")
	} else {
		codexHome = s.expandPath(codexHome)
	}
	specs = append(specs, providerDirSpec{
		provider: ProviderCodex,
		homePath: codexHome,
		scanDir:  filepath.Join(codexHome, "sessions"),
		ext:      ".jsonl",
	})

	// 2. Claude Code (default/env dir + all configured multi-instance CLAUDE_CONFIG_DIRs)
	claudeHome := s.getenv("CLAUDE_CONFIG_DIR")
	if claudeHome == "" {
		claudeHome = filepath.Join(s.homeDir, ".claude")
	} else {
		claudeHome = s.expandPath(claudeHome)
	}
	seenClaudeHomes := make(map[string]bool)
	addClaudeHome := func(dir string) {
		clean := strings.TrimSpace(dir)
		if clean == "" {
			return
		}
		clean = filepath.Clean(s.expandPath(clean))
		if seenClaudeHomes[clean] {
			return
		}
		seenClaudeHomes[clean] = true
		specs = append(specs, providerDirSpec{
			provider: ProviderClaude,
			homePath: clean,
			scanDir:  filepath.Join(clean, "projects"),
			ext:      ".jsonl",
		})
	}
	addClaudeHome(claudeHome)
	if s.claudeConfigDirsFunc != nil {
		for _, extra := range s.claudeConfigDirsFunc() {
			addClaudeHome(extra)
		}
	}

	// 3. Grok
	grokHome := s.getenv("GROK_HOME")
	if grokHome == "" {
		grokHome = filepath.Join(s.homeDir, ".grok")
	} else {
		grokHome = s.expandPath(grokHome)
	}
	specs = append(specs, providerDirSpec{
		provider: ProviderGrok,
		homePath: grokHome,
		scanDir:  filepath.Join(grokHome, "sessions"),
		fileName: "updates.jsonl",
		ext:      ".jsonl",
	})

	// 4. Pi
	piHome := s.homeDir
	if runtime.GOOS == "windows" {
		if up := s.getenv("USERPROFILE"); up != "" {
			piHome = up
		}
	} else if h := s.getenv("HOME"); h != "" {
		piHome = h
	}
	piSessions := s.getenv("PI_CODING_AGENT_SESSION_DIR")
	if piSessions != "" {
		piSessions = s.expandPath(piSessions)
	} else {
		piAgentDir := s.getenv("PI_CODING_AGENT_DIR")
		if piAgentDir != "" {
			piAgentDir = s.expandPath(piAgentDir)
		} else {
			piAgentDir = filepath.Join(piHome, ".pi", "agent")
		}
		piSessions = filepath.Join(piAgentDir, "sessions")
	}
	specs = append(specs, providerDirSpec{
		provider: ProviderPi,
		homePath: filepath.Dir(piSessions),
		scanDir:  piSessions,
		ext:      ".jsonl",
	})

	// 5. Muse
	museHome := s.getenv("MUSE_HOME")
	if !strings.EqualFold(museHome, "off") && !strings.EqualFold(museHome, "none") {
		if museHome != "" {
			museHome = s.expandPath(museHome)
		} else {
			defMuse := filepath.Join(s.homeDir, ".muse")
			if fi, err := os.Stat(defMuse); err == nil && fi.IsDir() {
				museHome = defMuse
			} else {
				cfgHome := strings.TrimSpace(s.getenv("XDG_CONFIG_HOME"))
				if cfgHome == "" || !filepath.IsAbs(cfgHome) {
					cfgHome = filepath.Join(s.homeDir, ".config")
				}
				altMuse := filepath.Join(cfgHome, "muse")
				if fi, err := os.Stat(altMuse); err == nil && fi.IsDir() {
					museHome = altMuse
				} else {
					museHome = defMuse
				}
			}
		}
		specs = append(specs, providerDirSpec{
			provider: ProviderMuse,
			homePath: museHome,
			scanDir:  filepath.Join(museHome, "sessions"),
			fileName: "session.jsonl",
			ext:      ".jsonl",
		})
	}

	return specs
}

type transcriptFileCandidate struct {
	path      string
	size      int64
	mtimeNano int64
}

func collectProviderFiles(spec providerDirSpec, sinceMs int64) (candidates []transcriptFileCandidate, volumeID string, status SourceStatus, msg string) {
	info, err := os.Stat(spec.scanDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, "", SourceStatusMissing, ""
		}
		return nil, "", SourceStatusFailed, err.Error()
	}
	if !info.IsDir() {
		return nil, "", SourceStatusMissing, ""
	}
	volumeID = statVolumeID(spec.scanDir, info)

	type rawEntry struct {
		path string
		info fs.FileInfo
	}
	var rawFiles []rawEntry
	walkErr := filepath.WalkDir(spec.scanDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			return nil
		}
		name := d.Name()
		if spec.fileName != "" {
			if name != spec.fileName {
				return nil
			}
		} else if spec.ext == ".jsonl" {
			lower := strings.ToLower(name)
			if !strings.HasSuffix(lower, ".jsonl") && !strings.HasSuffix(lower, ".jsonl.zst") {
				return nil
			}
		} else if spec.ext != "" {
			if !strings.HasSuffix(strings.ToLower(name), spec.ext) {
				return nil
			}
		}
		fi, fErr := d.Info()
		if fErr != nil {
			return nil
		}
		if sinceMs > 0 && fi.ModTime().UnixMilli() < sinceMs {
			return nil
		}
		rawFiles = append(rawFiles, rawEntry{path: path, info: fi})
		return nil
	})
	if walkErr != nil {
		msg = walkErr.Error()
		status = SourceStatusPartial
	} else {
		status = SourceStatusOK
	}
	sort.Slice(rawFiles, func(i, j int) bool {
		return rawFiles[i].path < rawFiles[j].path
	})
	candidates = make([]transcriptFileCandidate, len(rawFiles))
	for i, rf := range rawFiles {
		candidates[i] = transcriptFileCandidate{
			path:      rf.path,
			size:      rf.info.Size(),
			mtimeNano: rf.info.ModTime().UnixNano(),
		}
	}
	return candidates, volumeID, status, msg
}

func scanKey(in SummaryInput, st UsageSettings) string {
	b, _ := json.Marshal([]any{in.SinceDay, in.UntilDay, in.TimeZone, in.Resolution, in.SinceTime, in.UntilTime, in.ModelFilter, st.RetentionDays, st.PriceOverrides, st.ModelAliases, st.ModelFilter})
	return string(b)
}

// GetSummary scans/reads usage transcripts for the requested window and returns host buckets.
func (s *Service) GetSummary(ctx context.Context, in SummaryInput) (Summary, error) {
	if in.ForceRefresh {
		_, _ = s.RefreshRates(ctx)
	} else {
		s.maybeEnsureFreshRates(ctx)
	}

	s.mu.Lock()
	settings := s.settings.Clone()
	key := scanKey(in, settings)
	if !in.ForceRefresh {
		if flight, ok := s.inflight[key]; ok {
			s.mu.Unlock()
			select {
			case <-flight.done:
				return flight.res, flight.err
			case <-ctx.Done():
				return Summary{}, ctx.Err()
			}
		}
	}
	flight := &inflightScan{done: make(chan struct{})}
	s.inflight[key] = flight
	s.mu.Unlock()

	res, err := s.computeSummary(ctx, in, settings)

	s.mu.Lock()
	if cur, ok := s.inflight[key]; ok && cur == flight {
		delete(s.inflight, key)
	}
	flight.res = res
	flight.err = err
	close(flight.done)
	s.mu.Unlock()

	return res, err
}

func (s *Service) computeSummary(ctx context.Context, in SummaryInput, settings UsageSettings) (Summary, error) {
	if err := ctx.Err(); err != nil {
		return Summary{}, err
	}
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	if err := ctx.Err(); err != nil {
		return Summary{}, err
	}
	scanCtx, cancelScan := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancelScan()

	startedAt := s.now()
	loc, tzName := ResolveLocation(in.TimeZone)

	resMode := in.Resolution
	if resMode == "" {
		resMode = ResolutionDay
	}
	var sinceTimeMs, untilTimeMs int64
	var windowStartMs int64
	if resMode == ResolutionHour {
		t1, err1 := time.Parse(time.RFC3339, in.SinceTime)
		t2, err2 := time.Parse(time.RFC3339, in.UntilTime)
		if err1 != nil || err2 != nil || !t2.After(t1) {
			w := MakeWindow(1, startedAt, loc)
			t1, t2 = w.SinceTime, w.UntilTime
			in.SinceDay, in.UntilDay = w.SinceDay, w.UntilDay
		}
		sinceTimeMs = t1.UnixMilli()
		untilTimeMs = t2.UnixMilli()
		windowStartMs = sinceTimeMs
	} else {
		if t, err := time.ParseInLocation("2006-01-02", in.SinceDay, loc); err == nil {
			windowStartMs = t.UnixMilli()
		}
	}

	mtimeSinceMs := int64(0)
	if windowStartMs > 0 {
		mtimeSinceMs = max(0, windowStartMs-mtimeSlack.Milliseconds())
	}

	s.mu.Lock()
	s.loadScanCacheLocked()
	rates := s.rates
	pricing := s.pricing
	s.mu.Unlock()

	effectiveFilter := settings.ModelFilter
	if in.ModelFilter != nil {
		effectiveFilter = in.ModelFilter
	}

	specs := s.providerDirs()
	sources := make([]UsageSource, 0, len(specs))
	agg := newAggregator(aggregateConfig{
		loc:            loc,
		sinceDay:       in.SinceDay,
		untilDay:       in.UntilDay,
		resolution:     resMode,
		sinceTimeMs:    sinceTimeMs,
		untilTimeMs:    untilTimeMs,
		rates:          rates,
		priceOverrides: CreateOverrideRateTable(settings.PriceOverrides),
		modelAliases:   resolveModelAliases(settings.ModelAliases),
		modelFilter:    effectiveFilter,
	})

	type fileJob struct {
		idx      int
		cand     transcriptFileCandidate
		provider ProviderKind
		prev     *cachedTranscriptFile
	}
	type fileOut struct {
		idx      int
		path     string
		provider ProviderKind
		size     int64
		mtime    int64
		res      transcriptReadOutput
		cached   *cachedTranscriptFile
		err      error
	}

	var retentionCutoffMs int64
	if settings.RetentionDays > 0 {
		retentionCutoffMs = startedAt.Add(-time.Duration(settings.RetentionDays) * 24 * time.Hour).UnixMilli()
	}

	for _, spec := range specs {
		cands, volID, status, statusMsg := collectProviderFiles(spec, mtimeSinceMs)
		src := UsageSource{
			Fingerprint: SourceFingerprint{
				HostID:           s.hostID,
				Provider:         spec.provider,
				ResolvedHomePath: spec.homePath,
				VolumeID:         volID,
			},
			Status:  status,
			Message: statusMsg,
		}
		if status == SourceStatusMissing || status == SourceStatusFailed {
			sources = append(sources, src)
			continue
		}

		// Collect live paths so retained deleted files within retentionDays remain counted.
		livePaths := make(map[string]bool, len(cands))
		for _, c := range cands {
			livePaths[c.path] = true
		}

		var jobs []fileJob
		cachedResults := make([]*cachedTranscriptFile, len(cands))

		s.mu.Lock()
		for i, c := range cands {
			prev := s.fileCache[c.path]
			if prev != nil && prev.Provider == spec.provider && prev.Size == c.size && prev.MtimeNano == c.mtimeNano {
				cachedResults[i] = prev
			} else {
				jobs = append(jobs, fileJob{
					idx:      i,
					cand:     c,
					provider: spec.provider,
					prev:     prev,
				})
			}
		}
		// Include deleted files still within retention window.
		var retainedFiles []*cachedTranscriptFile
		for path, entry := range s.fileCache {
			if entry == nil || entry.Provider != spec.provider || livePaths[path] {
				continue
			}
			// If .jsonl was compressed into .jsonl.zst, evict the .jsonl cache entry.
			if strings.HasSuffix(strings.ToLower(path), ".jsonl") && livePaths[path+".zst"] {
				delete(s.fileCache, path)
				s.cacheDirty = true
				continue
			}
			mtimeMs := entry.MtimeNano / int64(time.Millisecond)
			if retentionCutoffMs > 0 && mtimeMs < retentionCutoffMs {
				delete(s.fileCache, path)
				s.cacheDirty = true
				continue
			}
			if mtimeSinceMs == 0 || mtimeMs >= mtimeSinceMs {
				retainedFiles = append(retainedFiles, entry)
			}
		}
		s.mu.Unlock()

		outputs := make([]fileOut, len(jobs))
		if len(jobs) > 0 {
			jobCh := make(chan int, len(jobs))
			for j := range jobs {
				jobCh <- j
			}
			close(jobCh)

			var wg sync.WaitGroup
			workers := min(defaultScanWorkers(), len(jobs))
			for w := 0; w < workers; w++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					for j := range jobCh {
						if scanCtx.Err() != nil {
							outputs[j] = fileOut{idx: jobs[j].idx, err: scanCtx.Err()}
							continue
						}
						job := jobs[j]
						prevArg := job.prev
						res, rErr := readTranscriptFile(job.cand.path, job.provider, job.cand.size, prevArg)
						outputs[j] = fileOut{
							idx:      job.idx,
							path:     job.cand.path,
							provider: job.provider,
							size:     job.cand.size,
							mtime:    job.cand.mtimeNano,
							res:      res,
							cached:   job.prev,
							err:      rErr,
						}
					}
				}()
			}
			wg.Wait()
		}

		// Merge new file reads back into s.fileCache cleanly and feed aggregator in deterministic path order.
		s.mu.Lock()
		for _, out := range outputs {
			if out.err != nil {
				src.SkippedFiles++
				continue
			}
			var combined []UsageRecord
			if out.res.resumed && out.cached != nil && len(out.cached.Records) > 0 {
				combined = make([]UsageRecord, 0, len(out.cached.Records)+len(out.res.records))
				combined = append(combined, out.cached.Records...)
				combined = append(combined, out.res.records...)
			} else {
				combined = out.res.records
			}
			combined = compactUsageRecords(combined)
			if s.tierResolver != nil && out.provider == ProviderCodex {
				for k := range combined {
					if combined[k].UnresolvedServiceTierTurnID != "" {
						sp := s.tierResolver(combined[k].SessionID, combined[k].UnresolvedServiceTierTurnID, combined[k].Model)
						if sp != "" {
							combined[k].Speed = sp
						}
					}
				}
				for k := range out.res.tailRecords {
					if out.res.tailRecords[k].UnresolvedServiceTierTurnID != "" {
						sp := s.tierResolver(out.res.tailRecords[k].SessionID, out.res.tailRecords[k].UnresolvedServiceTierTurnID, out.res.tailRecords[k].Model)
						if sp != "" {
							out.res.tailRecords[k].Speed = sp
						}
					}
				}
			}
			entry := &cachedTranscriptFile{
				Provider:     out.provider,
				Size:         out.size,
				MtimeNano:    out.mtime,
				ResumeOffset: out.res.resumeOffset,
				GuardLen:     out.res.guardLen,
				GuardHash:    out.res.guardHash,
				AgentState:   out.res.agentState,
				PiState:      out.res.piState,
				Records:      combined,
				TailRecords:  out.res.tailRecords,
			}
			s.fileCache[out.path] = entry
			s.cacheDirty = true
			cachedResults[out.idx] = entry
		}
		s.mu.Unlock()

		providerSessions := make(map[string]struct{})
		feedRecords := func(recs []UsageRecord) {
			for _, rec := range recs {
				if s.tierResolver != nil && rec.Provider == ProviderCodex && rec.Speed == "" && rec.UnresolvedServiceTierTurnID != "" {
					if sp := s.tierResolver(rec.SessionID, rec.UnresolvedServiceTierTurnID, rec.Model); sp != "" {
						rec.Speed = sp
					}
				}
				if agg.add(rec) && rec.SessionID != "" {
					providerSessions[rec.SessionID] = struct{}{}
				}
			}
		}
		for _, entry := range cachedResults {
			if entry == nil {
				continue
			}
			src.ScannedFiles++
			if entry.AgentState != nil {
				src.MalformedRecords += entry.AgentState.MalformedRecords
			}
			feedRecords(entry.Records)
			feedRecords(entry.TailRecords)
		}
		for _, entry := range retainedFiles {
			src.ScannedFiles++
			feedRecords(entry.Records)
			feedRecords(entry.TailRecords)
		}
		src.DistinctSessions = len(providerSessions)
		if src.SkippedFiles > 0 && src.Status == SourceStatusOK {
			src.Status = SourceStatusPartial
		}
		sources = append(sources, src)
	}

	if ocSources := s.scanOpenCode(scanCtx, agg, mtimeSinceMs, retentionCutoffMs, in.ForceRefresh); len(ocSources) > 0 {
		sources = append(sources, ocSources...)
	}
	if agSources := s.scanAntigravity(scanCtx, agg, in.ForceRefresh); len(agSources) > 0 {
		sources = append(sources, agSources...)
	}
	if curSources := s.scanCursor(ctx, agg, windowStartMs, retentionCutoffMs, in.ForceRefresh); len(curSources) > 0 {
		sources = append(sources, curSources...)
	}

	s.mu.Lock()
	if s.coveredSinceMs == nil || windowStartMs < *s.coveredSinceMs {
		v := windowStartMs
		s.coveredSinceMs = &v
	}
	syncFlush := s.shouldSyncSaveScanCacheLocked()
	s.scheduleSaveScanCacheLocked()
	s.mu.Unlock()
	if syncFlush {
		s.FlushCache()
	}
	if err := ctx.Err(); err != nil {
		return Summary{}, err
	}
	if err := scanCtx.Err(); err != nil {
		return Summary{}, err
	}

	buckets := agg.finish()
	elapsedMs := s.now().Sub(startedAt).Milliseconds()
	return Summary{
		ContractVersion: ContractVersion,
		ReadAt:          s.now().UTC().Format(time.RFC3339Nano),
		TimeZone:        tzName,
		SinceDay:        in.SinceDay,
		UntilDay:        in.UntilDay,
		Resolution:      resMode,
		SinceTime:       in.SinceTime,
		UntilTime:       in.UntilTime,
		Buckets:         buckets,
		Sources:         sources,
		Pricing:         pricing,
		ScanDurationMs:  elapsedMs,
		Settings:        settings.Redacted(),
	}, nil
}

// Limits returns live quota limits for all configured providers and CLIProxyAPI hubs on this host.
func (s *Service) Limits(ctx context.Context, refresh bool) LimitsSnapshot {
	now := s.now().UTC().Format(time.RFC3339Nano)
	probeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	var (
		codexAccounts    []ProviderAccountLimits
		claudeAccounts   []ProviderAccountLimits
		agyAccounts      []ProviderAccountLimits
		cursorAccounts   []ProviderAccountLimits
		grokAccounts     []ProviderAccountLimits
		openCodeAccounts []ProviderAccountLimits
		hubAccounts      []ProviderAccountLimits
		hubErrors        []string
	)
	var wg sync.WaitGroup

	wg.Add(7)
	go func() {
		defer wg.Done()
		if s.limitsProvider != nil {
			codexAccounts = s.limitsProvider(probeCtx, refresh)
			needsFallback := false
			for _, acc := range codexAccounts {
				if acc.Driver == ProviderCodex &&
					(acc.UnavailableReason == "probeFailed" || acc.UnavailableReason == "unavailable") &&
					len(acc.Windows) == 0 && !HasDisplayableCredits(acc.Credits) {
					needsFallback = true
					break
				}
			}
			if needsFallback {
				codexAccounts = applyCodexRolloutFallback(codexAccounts, s.readFallbackCodexRolloutLimits(), s.now().UTC())
			}
		} else {
			codexAccounts = s.readFallbackCodexRolloutLimits()
		}
	}()
	go func() {
		defer wg.Done()
		claudeAccounts = s.probeClaudeLimits(probeCtx, refresh)
	}()
	go func() {
		defer wg.Done()
		agyAccounts = s.probeAntigravityLimits(probeCtx, refresh)
	}()
	go func() {
		defer wg.Done()
		cursorAccounts = s.probeCursorLimits(probeCtx, refresh)
	}()
	go func() {
		defer wg.Done()
		grokAccounts = s.probeGrokLimits(probeCtx, refresh)
	}()
	go func() {
		defer wg.Done()
		openCodeAccounts = s.probeOpenCodeGoLimits(probeCtx, refresh)
	}()
	go func() {
		defer wg.Done()
		hubAccounts, hubErrors = s.probeCliproxyLimitSources(probeCtx, refresh)
	}()
	wg.Wait()

	var accounts []ProviderAccountLimits
	for _, list := range [][]ProviderAccountLimits{
		codexAccounts, claudeAccounts, grokAccounts, cursorAccounts, openCodeAccounts, agyAccounts, hubAccounts,
	} {
		for _, a := range list {
			if a.Driver != "" {
				accounts = append(accounts, a)
			}
		}
	}
	return LimitsSnapshot{
		HostID:       s.hostID,
		ReadAt:       now,
		Accounts:     accounts,
		SourceErrors: hubErrors,
	}
}

// ConsumeResetCredit redeems a rate-limit reset credit for a native provider or CLIProxyAPI hub.
func (s *Service) ConsumeResetCredit(ctx context.Context, in ConsumeResetCreditInput) (ConsumeResetCreditResult, error) {
	s.redeemMu.Lock()
	defer s.redeemMu.Unlock()

	if in.SourceID != "" {
		return s.consumeCliproxyResetCredit(ctx, in)
	}
	reqID := strings.TrimSpace(in.RequestID)
	if reqID == "" {
		var b [16]byte
		_, _ = rand.Read(b[:])
		reqID = hex.EncodeToString(b[:])
	}
	switch in.Driver {
	case ProviderCodex:
		if s.codexRedeemFunc == nil {
			return ConsumeResetCreditResult{}, errors.New("Codex reset credit redemption is unavailable.")
		}
		outcome, err := s.codexRedeemFunc(ctx, reqID)
		if err != nil {
			return ConsumeResetCreditResult{}, err
		}
		return ConsumeResetCreditResult{Outcome: outcome}, nil
	case ProviderClaude:
		return s.consumeClaudeResetCredit(ctx, in.CreditID, reqID)
	default:
		return ConsumeResetCreditResult{}, fmt.Errorf("reset credits are not supported for %s", in.Driver)
	}
}

type aggregateConfig struct {
	loc            *time.Location
	sinceDay       string
	untilDay       string
	resolution     Resolution
	sinceTimeMs    int64
	untilTimeMs    int64
	rates          RateTable
	priceOverrides RateTable
	modelAliases   map[string]string
	modelFilter    *UsageModelFilter
}

type bucketKey struct {
	day       string
	hourStart string
	provider  ProviderKind
	model     string
}

type mutableBucket struct {
	key              bucketKey
	totals           TokenTotals
	costUSD          float64
	cacheSavingsUSD  float64
	categoryCost     *CategoryCost
	fastCostUSD      float64
	ultrafastCostUSD float64
	speedPremiumUSD  float64
	records          int
	unpricedRecords  int
	unpricedTokens   int64
	providerReported int
	sessions         map[string]struct{}
}

type seenCopy struct {
	rec    UsageRecord
	bucket *mutableBucket
}

type aggregator struct {
	cfg          aggregateConfig
	seen         map[string]*seenCopy
	buckets      map[bucketKey]*mutableBucket
	hasDayStart  bool
	dayStartMs   int64
	hasDayEnd    bool
	dayEndExclMs int64
	hourDayCache map[int64]string
}

func newAggregator(cfg aggregateConfig) *aggregator {
	loc := cfg.loc
	if loc == nil {
		loc = time.UTC
	}
	var hasDayStart, hasDayEnd bool
	var dayStartMs, dayEndExclMs int64
	if cfg.sinceDay != "" {
		if t, err := time.ParseInLocation("2006-01-02", cfg.sinceDay, loc); err == nil {
			hasDayStart = true
			dayStartMs = t.UnixMilli()
		}
	}
	if cfg.untilDay != "" {
		if t, err := time.ParseInLocation("2006-01-02", cfg.untilDay, loc); err == nil {
			hasDayEnd = true
			dayEndExclMs = t.AddDate(0, 0, 1).UnixMilli()
		}
	}
	return &aggregator{
		cfg:          cfg,
		seen:         make(map[string]*seenCopy),
		buckets:      make(map[bucketKey]*mutableBucket),
		hasDayStart:  hasDayStart,
		dayStartMs:   dayStartMs,
		hasDayEnd:    hasDayEnd,
		dayEndExclMs: dayEndExclMs,
		hourDayCache: make(map[int64]string),
	}
}

func (a *aggregator) dayForTimestampMs(tsMs int64) string {
	loc := a.cfg.loc
	if loc == nil {
		loc = time.UTC
	}
	hourKey := tsMs / 3_600_000
	if tsMs < 0 && tsMs%3_600_000 != 0 {
		hourKey--
	}
	if cached, ok := a.hourDayCache[hourKey]; ok {
		if cached != "" {
			return cached
		}
		return time.UnixMilli(tsMs).In(loc).Format("2006-01-02")
	}
	startMs := hourKey * 3_600_000
	d0 := time.UnixMilli(startMs).In(loc).Format("2006-01-02")
	d1 := time.UnixMilli(startMs + 3_599_999).In(loc).Format("2006-01-02")
	if d0 == d1 {
		a.hourDayCache[hourKey] = d0
		return d0
	}
	a.hourDayCache[hourKey] = ""
	return time.UnixMilli(tsMs).In(loc).Format("2006-01-02")
}

func resolveModelAliases(aliases map[string]string) map[string]string {
	if len(aliases) == 0 {
		return nil
	}
	memo := make(map[string]*string, len(aliases))
	for model := range aliases {
		if _, done := memo[model]; done {
			continue
		}
		var path []string
		cur := model
		for {
			next, hasAlias := aliases[cur]
			if !hasAlias {
				term := cur
				for _, p := range path {
					t := term
					memo[p] = &t
				}
				break
			}
			if cached, seen := memo[cur]; seen {
				for _, p := range path {
					memo[p] = cached
				}
				break
			}
			memo[cur] = nil // cycle guard
			path = append(path, cur)
			cur = next
		}
	}
	out := make(map[string]string, len(aliases))
	for model, target := range memo {
		if target != nil {
			out[model] = *target
		}
	}
	return out
}

func (a *aggregator) mapModel(rec UsageRecord) UsageRecord {
	if len(a.cfg.modelAliases) == 0 {
		return rec
	}
	mapped, ok := a.cfg.modelAliases[rec.Model]
	if !ok || mapped == "" || mapped == rec.Model {
		return rec
	}
	cp := rec
	cp.Model = mapped
	if _, hasRate := LookupRate(a.cfg.rates, mapped); hasRate {
		cp.RateModel = ""
	} else if cp.Provider == ProviderPi {
		if idx := strings.IndexByte(mapped, '/'); idx != -1 {
			cp.RateModel = mapped[idx+1:]
		}
	} else if cp.Provider == ProviderAntigravity {
		if rm := antigravityRateModel(mapped); rm != mapped {
			cp.RateModel = rm
		} else {
			cp.RateModel = ""
		}
	} else if cp.Provider == ProviderCursor {
		if rm := cursorRateModel(mapped); rm != mapped {
			cp.RateModel = rm
		} else {
			cp.RateModel = ""
		}
	} else {
		cp.RateModel = ""
	}
	return cp
}

func keepsUsageRecord(filter *UsageModelFilter, provider ProviderKind, rawModel string) bool {
	if filter == nil {
		return true
	}
	canonical := strings.ToLower(strings.TrimSpace(rawModel))
	matches := func(sel UsageModelSelector) bool {
		if sel.Provider != "" && ProviderKind(strings.TrimSpace(sel.Provider)) != provider {
			return false
		}
		return strings.ToLower(strings.TrimSpace(sel.Model)) == canonical
	}
	for _, ex := range filter.Exclude {
		if matches(ex) {
			return false
		}
	}
	if len(filter.Include) == 0 {
		return true
	}
	for _, inc := range filter.Include {
		if matches(inc) {
			return true
		}
	}
	return false
}

func mergeUsageCopies(held, copy UsageRecord) UsageRecord {
	out := held
	out.Totals.UncachedInputTokens = max(held.Totals.UncachedInputTokens, copy.Totals.UncachedInputTokens)
	out.Totals.CachedInputTokens = max(held.Totals.CachedInputTokens, copy.Totals.CachedInputTokens)
	out.Totals.CacheCreationTokens = max(held.Totals.CacheCreationTokens, copy.Totals.CacheCreationTokens)
	out.Totals.OutputTokens = max(held.Totals.OutputTokens, copy.Totals.OutputTokens)
	out.Totals.ReasoningTokens = max(held.Totals.ReasoningTokens, copy.Totals.ReasoningTokens)
	out.CacheCreation1hTokens = max(held.CacheCreation1hTokens, copy.CacheCreation1hTokens)
	if held.ReportedCostUSD == nil {
		out.ReportedCostUSD = copy.ReportedCostUSD
	} else if copy.ReportedCostUSD != nil {
		v := max(*held.ReportedCostUSD, *copy.ReportedCostUSD)
		out.ReportedCostUSD = &v
	}
	return out
}

func smallestGrokCopy(held, copy UsageRecord) UsageRecord {
	aTot := held.Totals.Total()
	bTot := copy.Totals.Total()
	if bTot < aTot {
		return copy
	}
	if bTot == aTot && copy.ReportedCostUSD != nil {
		if held.ReportedCostUSD == nil || *copy.ReportedCostUSD < *held.ReportedCostUSD {
			return copy
		}
	}
	return held
}

func (a *aggregator) bucketFor(rec UsageRecord) *mutableBucket {
	if a.cfg.resolution == ResolutionHour {
		if rec.TimestampMs < a.cfg.sinceTimeMs || rec.TimestampMs >= a.cfg.untilTimeMs {
			return nil
		}
		day := a.dayForTimestampMs(rec.TimestampMs)
		hourIdx := (rec.TimestampMs - a.cfg.sinceTimeMs) / int64(time.Hour/time.Millisecond)
		hs := time.UnixMilli(a.cfg.sinceTimeMs).UTC().Add(time.Duration(hourIdx) * time.Hour).Format(time.RFC3339)
		k := bucketKey{day: day, hourStart: hs, provider: rec.Provider, model: rec.Model}
		if b, ok := a.buckets[k]; ok {
			return b
		}
		b := &mutableBucket{key: k, sessions: make(map[string]struct{})}
		a.buckets[k] = b
		return b
	}

	if (a.hasDayStart && rec.TimestampMs < a.dayStartMs) || (a.hasDayEnd && rec.TimestampMs >= a.dayEndExclMs) {
		return nil
	}
	day := a.dayForTimestampMs(rec.TimestampMs)
	if (a.cfg.sinceDay != "" && day < a.cfg.sinceDay) || (a.cfg.untilDay != "" && day > a.cfg.untilDay) {
		return nil
	}
	k := bucketKey{day: day, provider: rec.Provider, model: rec.Model}
	if b, ok := a.buckets[k]; ok {
		return b
	}
	b := &mutableBucket{key: k, sessions: make(map[string]struct{})}
	a.buckets[k] = b
	return b
}

func (a *aggregator) add(input UsageRecord) bool {
	if !keepsUsageRecord(a.cfg.modelFilter, input.Provider, input.Model) {
		return false
	}
	rec := a.mapModel(input)
	if rec.DedupeKey != "" {
		if held, ok := a.seen[rec.DedupeKey]; ok {
			if held.bucket != nil {
				if rec.Provider == ProviderGrok {
					held.rec = smallestGrokCopy(held.rec, rec)
				} else {
					held.rec = mergeUsageCopies(held.rec, rec)
				}
			}
			return false
		}
	}
	b := a.bucketFor(rec)
	if rec.DedupeKey != "" {
		a.seen[rec.DedupeKey] = &seenCopy{rec: rec, bucket: b}
	}
	if b == nil {
		return false
	}
	if rec.DedupeKey == "" {
		a.accumulate(b, rec)
	}
	if rec.SessionID != "" {
		b.sessions[rec.SessionID] = struct{}{}
	}
	return true
}

func (a *aggregator) accumulate(b *mutableBucket, rec UsageRecord) {
	priced := PriceRecord(a.cfg.rates, rec, a.cfg.priceOverrides)
	b.totals.Add(rec.Totals)
	b.costUSD += priced.CostUSD
	if priced.CategoryCostUSD != nil {
		if b.categoryCost == nil {
			cp := *priced.CategoryCostUSD
			b.categoryCost = &cp
		} else {
			b.categoryCost.Add(*priced.CategoryCostUSD)
		}
	}
	switch rec.Speed {
	case SpeedFast:
		b.fastCostUSD += priced.CostUSD
	case SpeedUltrafast:
		b.ultrafastCostUSD += priced.CostUSD
	}
	b.speedPremiumUSD += priced.SpeedPremiumUSD
	b.cacheSavingsUSD += CacheSavingsUSD(a.cfg.rates, rec, a.cfg.priceOverrides)
	b.records++
	if priced.CostSource == CostSourceUnpriced {
		b.unpricedRecords++
		b.unpricedTokens += rec.Totals.Total()
	}
	if priced.CostSource == CostSourceProviderReported {
		b.providerReported++
	}
}

func (a *aggregator) finish() []UsageBucket {
	for _, sc := range a.seen {
		if sc.bucket != nil {
			a.accumulate(sc.bucket, sc.rec)
		}
	}
	out := make([]UsageBucket, 0, len(a.buckets))
	for _, b := range a.buckets {
		cs := CostSourceModelPriced
		if b.records > 0 && b.unpricedRecords >= b.records {
			cs = CostSourceUnpriced
		} else if b.providerReported > 0 {
			cs = CostSourceProviderReported
		}
		out = append(out, UsageBucket{
			Day:              b.key.day,
			HourStart:        b.key.hourStart,
			Provider:         b.key.provider,
			Model:            b.key.model,
			Totals:           b.totals,
			CostUSD:          b.costUSD,
			CacheSavingsUSD:  b.cacheSavingsUSD,
			CategoryCostUSD:  b.categoryCost,
			FastCostUSD:      b.fastCostUSD,
			UltrafastCostUSD: b.ultrafastCostUSD,
			SpeedPremiumUSD:  b.speedPremiumUSD,
			CostSource:       cs,
			Records:          b.records,
			UnpricedRecords:  b.unpricedRecords,
			UnpricedTokens:   b.unpricedTokens,
			Sessions:         len(b.sessions),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Day != out[j].Day {
			return out[i].Day < out[j].Day
		}
		if out[i].HourStart != out[j].HourStart {
			return out[i].HourStart < out[j].HourStart
		}
		if out[i].Provider != out[j].Provider {
			return out[i].Provider < out[j].Provider
		}
		return out[i].Model < out[j].Model
	})
	return out
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	var rnd [6]byte
	_, _ = rand.Read(rnd[:])
	tmp := filepath.Join(dir, "."+filepath.Base(path)+".tmp-"+hex.EncodeToString(rnd[:]))
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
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
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}
