//go:build !ios && !android

package agentsvc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/binmgr"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

const (
	antigravityManagedActiveFile        = "active.json"
	antigravityManagedCompleteFile      = ".install-complete.json"
	antigravityManifestBaseURL          = "https://antigravity-cli-auto-updater-974169037036.us-central1.run.app/manifests"
	antigravityGCSBucketPrefix          = "https://storage.googleapis.com/antigravity-public/antigravity-cli/"
	antigravityMaxDownloadBytes         = 512 * 1024 * 1024
	antigravityMaxExecutableBytes       = 512 * 1024 * 1024
	antigravityFreeSpaceMargin          = 256 * 1024 * 1024
	antigravityDefaultRequiredDiskBytes = antigravityMaxDownloadBytes + antigravityMaxExecutableBytes + antigravityFreeSpaceMargin
	antigravityMaxPersistedProbes       = 16
	antigravityACPVerifyTimeout         = 45 * time.Second
	antigravityVersionProbeTimeout      = 10 * time.Second
)

var (
	agyStrictSemverRx = regexp.MustCompile(`^\d+\.\d+\.\d+$`)
	agySHA512HexRx    = regexp.MustCompile(`^[a-fA-F0-9]{128}$`)
	agySHA256HexRx    = regexp.MustCompile(`^[a-fA-F0-9]{64}$`)
	agyNativeCLINames = map[string]bool{
		"agy":             true,
		"antigravity":     true,
		"agy.exe":         true,
		"agy.cmd":         true,
		"agy.bat":         true,
		"antigravity.exe": true,
	}
	scrubbedAntigravityEnvKeys = map[string]bool{
		"GEMINI_API_KEY":                 true,
		"GOOGLE_API_KEY":                 true,
		"GOOGLE_APPLICATION_CREDENTIALS": true,
		"GOOGLE_CLOUD_PROJECT":           true,
		"GOOGLE_CLOUD_QUOTA_PROJECT":     true,
		"GOOGLE_CLOUD_LOCATION":          true,
		"GOOGLE_GENAI_USE_VERTEXAI":      true,
		"GCLOUD_PROJECT":                 true,
		"CLOUDSDK_CORE_PROJECT":          true,
		"AGY_ACP_CCPA_PROJECT":           true,
		"AGY_ACP_ENABLE_OAUTH":           true,
		"GEMINI_HOME":                    true,
		"AGY_ACP_FORCE_FILE_STORAGE":     true,
		"ANTIGRAVITY_HARNESS_PATH":       true,
		"BROWSER":                        true,
		"PYTHONUNBUFFERED":               true,
		"ELECTRON_RUN_AS_NODE":           true,
		"CHROME_CRASHPAD_PIPE_NAME":      true,
	}
)

type persistedAgyProbe = binmgr.ProbeRecord

type persistedAntigravityBinaryConfig struct {
	Config              agentproto.ProviderBinaryConfig     `json:"config"`
	CachedLatestVersion string                              `json:"cached_latest_version,omitempty"`
	CachedAsset         *agentproto.AntigravityReleaseAsset `json:"cached_asset,omitempty"`
	LastCheckedAt       int64                               `json:"last_checked_at,omitempty"`
	ProbeCache          map[string]persistedAgyProbe        `json:"probe_cache,omitempty"`
}

type agyManagedCompleteRecord struct {
	Version         string `json:"version"`
	Target          string `json:"target"`
	SHA512          string `json:"sha512,omitempty"`
	SHA256          string `json:"sha256,omitempty"`
	ExecutableName  string `json:"executable_name"`
	ExecutableBytes int64  `json:"executable_bytes"`
}

func antigravityManagedRootDir(stateDir string) string {
	clean := strings.TrimSpace(stateDir)
	if clean == "" {
		return ""
	}
	return filepath.Join(filepath.Clean(clean), "tools", "antigravity")
}

func antigravityStagingRootDir(stateDir string) string {
	clean := strings.TrimSpace(stateDir)
	if clean == "" {
		return ""
	}
	return filepath.Join(filepath.Clean(clean), "tools", "antigravity-staging")
}

func detectHostMusl(goos, goarch string) bool {
	if goos != "linux" {
		return false
	}
	switch goarch {
	case "arm64":
		_, err := os.Stat("/lib/libc.musl-aarch64.so.1")
		return err == nil
	case "amd64":
		_, err := os.Stat("/lib/libc.musl-x86_64.so.1")
		return err == nil
	default:
		return false
	}
}

func antigravityTargetSpec(goos, goarch string, musl bool) (target, folder, file, exeName, format string, ok bool) {
	switch goos {
	case "darwin":
		switch goarch {
		case "arm64":
			return "darwin_arm64", "darwin-arm", "cli_mac_arm64.tar.gz", "antigravity", "tar.gz", true
		case "amd64":
			return "darwin_amd64", "darwin-x64", "cli_mac_x64.tar.gz", "antigravity", "tar.gz", true
		}
	case "linux":
		switch goarch {
		case "arm64":
			if musl {
				return "linux_arm64_musl", "linux-arm-musl", "cli_linux_arm64_musl.tar.gz", "antigravity", "tar.gz", true
			}
			return "linux_arm64", "linux-arm", "cli_linux_arm64.tar.gz", "antigravity", "tar.gz", true
		case "amd64":
			if musl {
				return "linux_amd64_musl", "linux-x64-musl", "cli_linux_x64_musl.tar.gz", "antigravity", "tar.gz", true
			}
			return "linux_amd64", "linux-x64", "cli_linux_x64.tar.gz", "antigravity", "tar.gz", true
		}
	case "windows":
		switch goarch {
		case "arm64":
			return "windows_arm64", "windows-arm", "cli_windows_arm64.exe", "agy.exe", "executable", true
		case "amd64":
			return "windows_amd64", "windows-x64", "cli_windows_x64.exe", "agy.exe", "executable", true
		}
	}
	return "", "", "", "", "", false
}

func antigravityHostTarget() (target, exeName, format string, ok bool) {
	musl := detectHostMusl(runtime.GOOS, runtime.GOARCH)
	target, _, _, exeName, format, ok = antigravityTargetSpec(runtime.GOOS, runtime.GOARCH, musl)
	return target, exeName, format, ok
}

// ParseOfficialAntigravityManifest validates Google's official Antigravity CLI updater manifest
// against the exact target platform, semver >= 1.5.0, SHA-512 digest, and GCS bucket layout.
func ParseOfficialAntigravityManifest(body []byte, goos, goarch string, musl bool) (*agentproto.AntigravityReleaseAsset, bool) {
	target, folder, file, exeName, format, ok := antigravityTargetSpec(goos, goarch, musl)
	if !ok {
		return nil, false
	}
	var doc struct {
		Version string `json:"version"`
		URL     string `json:"url"`
		SHA512  string `json:"sha512"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(body), &doc); err != nil {
		return nil, false
	}
	ver := strings.TrimSpace(doc.Version)
	if !agyStrictSemverRx.MatchString(ver) {
		return nil, false
	}
	sv, ok := agentproto.ParseSemverToken(ver)
	if !ok || !sv.AtLeast(1, 5, 0) {
		return nil, false
	}
	sha := strings.TrimSpace(doc.SHA512)
	if !agySHA512HexRx.MatchString(sha) {
		return nil, false
	}
	rawURL := strings.TrimSpace(doc.URL)
	prefix := antigravityGCSBucketPrefix + ver + "-"
	if !strings.HasPrefix(rawURL, prefix) {
		return nil, false
	}
	rest := rawURL[len(prefix):]
	buildNum, tail, hasSlash := strings.Cut(rest, "/")
	if !hasSlash || buildNum == "" {
		return nil, false
	}
	for i := 0; i < len(buildNum); i++ {
		if buildNum[i] < '0' || buildNum[i] > '9' {
			return nil, false
		}
	}
	if tail != folder+"/"+file {
		return nil, false
	}
	return &agentproto.AntigravityReleaseAsset{
		Version:        ver,
		Target:         target,
		URL:            rawURL,
		SHA512:         strings.ToLower(sha),
		Format:         format,
		ExecutableName: exeName,
	}, true
}

func parseCustomAntigravityFeed(body []byte, target, defaultExe, defaultFormat string) (*agentproto.AntigravityReleaseAsset, bool) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil, false
	}
	var doc struct {
		Version        string                                        `json:"version"`
		URL            string                                        `json:"url"`
		SHA512         string                                        `json:"sha512"`
		SHA256         string                                        `json:"sha256"`
		ArchiveBytes   int64                                         `json:"archive_bytes"`
		Format         string                                        `json:"format"`
		ExecutableName string                                        `json:"executable_name"`
		Assets         map[string]agentproto.AntigravityReleaseAsset `json:"assets"`
	}
	if err := json.Unmarshal(trimmed, &doc); err != nil {
		return nil, false
	}
	normalize := func(a agentproto.AntigravityReleaseAsset) (*agentproto.AntigravityReleaseAsset, bool) {
		if a.Version == "" {
			a.Version = strings.TrimSpace(doc.Version)
		}
		a.Version = strings.TrimSpace(a.Version)
		a.URL = strings.TrimSpace(a.URL)
		if !versionTokenRx.MatchString(a.Version) || a.URL == "" {
			return nil, false
		}
		a.SHA512 = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(a.SHA512), "sha512:"))
		a.SHA256 = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(a.SHA256), "sha256:"))
		if a.SHA512 != "" && !agySHA512HexRx.MatchString(a.SHA512) {
			return nil, false
		}
		if a.SHA256 != "" && !agySHA256HexRx.MatchString(a.SHA256) {
			return nil, false
		}
		if a.SHA512 == "" && a.SHA256 == "" {
			return nil, false
		}
		if a.Target == "" {
			a.Target = target
		}
		if a.Format == "" {
			a.Format = defaultFormat
		}
		if a.ExecutableName == "" {
			a.ExecutableName = defaultExe
		}
		return &a, true
	}
	if len(doc.Assets) > 0 {
		if asset, ok := doc.Assets[target]; ok {
			return normalize(asset)
		}
	}
	return normalize(agentproto.AntigravityReleaseAsset{
		Version:        doc.Version,
		Target:         target,
		URL:            doc.URL,
		SHA512:         doc.SHA512,
		SHA256:         doc.SHA256,
		ArchiveBytes:   doc.ArchiveBytes,
		Format:         doc.Format,
		ExecutableName: doc.ExecutableName,
	})
}

const antigravityBinaryConfigKey = "antigravity_binary_config"

func (s *Service) initAntigravityBinaryManager() {
	s.agy.bin.mu.Lock()
	s.agy.bin.cfg = normalizeProviderBinaryConfig(agentproto.ProviderBinaryConfig{})
	var loadedProbes map[string]persistedAgyProbe
	var doc persistedAntigravityBinaryConfig
	if s.readConfigJSON(antigravityBinaryConfigKey, &doc) {
		s.agy.bin.cfg = normalizeProviderBinaryConfig(doc.Config)
		s.agy.bin.cachedLatest = strings.TrimSpace(doc.CachedLatestVersion)
		s.agy.bin.cachedAsset = doc.CachedAsset
		s.agy.bin.lastCheckedAt = doc.LastCheckedAt
		loadedProbes = doc.ProbeCache
	}
	s.agy.bin.mu.Unlock()

	s.agy.bin.probes.Import(loadedProbes)

	if managedRoot := antigravityManagedRootDir(s.stateDir); managedRoot != "" {
		cleanupStaleBinaryStaging(managedRoot)
	}
	if stagingRoot := antigravityStagingRootDir(s.stateDir); stagingRoot != "" {
		cleanupStaleBinaryStaging(stagingRoot)
	}

	s.agy.bin.mu.Lock()
	s.rescheduleAntigravityAutoCheckLocked(binaryAutoScheduleBoot)
	s.agy.bin.mu.Unlock()
}

func (s *Service) shouldScheduleAntigravityAutoCheckLocked() bool {
	return shouldRunBackgroundBinaryChecks(s.agy.bin.cfg, s.effectiveAntigravityReleaseFeedURL())
}

func (s *Service) rescheduleAntigravityAutoCheckLocked(mode binaryAutoScheduleMode) {
	if s.agy.bin.autoTimer != nil {
		s.agy.bin.autoTimer.Stop()
		s.agy.bin.autoTimer = nil
	}
	if s.closed.Load() || !s.shouldScheduleAntigravityAutoCheckLocked() {
		return
	}
	interval := s.effectiveBinaryCheckInterval(s.agy.bin.cfg)
	delay := computeBinaryAutoDelay(mode, s.agy.bin.lastCheckedAt, interval, 10*time.Second, s.envProbes.binaryAutoCheckStartupDelay)
	s.agy.bin.autoTimer = time.AfterFunc(delay, s.runScheduledAntigravityAutoCheck)
}

func (s *Service) runScheduledAntigravityAutoCheck() {
	s.agy.bin.mu.Lock()
	if s.closed.Load() || !s.shouldScheduleAntigravityAutoCheckLocked() {
		s.agy.bin.autoTimer = nil
		s.agy.bin.mu.Unlock()
		return
	}
	s.agy.bin.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	_, _ = s.MaybeAutoCheckAntigravityBinary(ctx, true)

	s.agy.bin.mu.Lock()
	if !s.closed.Load() {
		s.rescheduleAntigravityAutoCheckLocked(binaryAutoScheduleNextInterval)
	}
	s.agy.bin.mu.Unlock()
}

// MaybeAutoCheckAntigravityBinary checks for Antigravity CLI updates if installed and overdue (or force=true),
// and starts a background update when UpdatePolicy == "auto" and no sessions/leases are active.
func (s *Service) MaybeAutoCheckAntigravityBinary(ctx context.Context, force bool) (agentproto.ProviderBinaryState, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.agy.bin.mu.Lock()
	cfg := s.agy.bin.cfg
	lastChecked := s.agy.bin.lastCheckedAt
	active := s.isAgyPhaseActiveLocked()
	leases := s.activeAgyLeaseCountLocked()
	interval := s.effectiveBinaryCheckInterval(cfg)
	s.agy.bin.mu.Unlock()

	cur := s.AntigravityBinaryStatus(ctx)
	if cfg.UpdatePolicy == agentproto.BinaryUpdatePolicyManual || !cur.Installed || active {
		return cur, nil
	}
	overdue := force || lastChecked <= 0 || time.Since(time.UnixMilli(lastChecked)) >= interval
	if !overdue {
		if cfg.UpdatePolicy == agentproto.BinaryUpdatePolicyAuto && cur.UpdateAvailable && cur.CanUpdate && cur.ActiveSessionCount == 0 && leases == 0 {
			return s.StartAntigravityBinaryUpdate(ctx)
		}
		return cur, nil
	}
	checked, err := s.CheckAntigravityBinaryUpdates(ctx)
	if err == nil && cfg.UpdatePolicy == agentproto.BinaryUpdatePolicyAuto &&
		checked.Installed && checked.UpdateAvailable && checked.CanUpdate && checked.ActiveSessionCount == 0 {
		s.agy.bin.mu.Lock()
		curLeases := s.activeAgyLeaseCountLocked()
		s.agy.bin.mu.Unlock()
		if curLeases == 0 {
			return s.StartAntigravityBinaryUpdate(ctx)
		}
	}
	return checked, err
}

func (s *Service) closeAntigravityBinaryManager() {
	s.agy.bin.mu.Lock()
	timer := s.agy.bin.autoTimer
	s.agy.bin.autoTimer = nil
	cancel := s.agy.bin.opCancel
	s.agy.bin.opCancel = nil
	s.agy.bin.mu.Unlock()

	if timer != nil {
		timer.Stop()
	}
	if cancel != nil {
		cancel()
	}
}

func (s *Service) saveAntigravityBinaryConfigLocked() error {
	doc := persistedAntigravityBinaryConfig{
		Config:              s.agy.bin.cfg,
		CachedLatestVersion: s.agy.bin.cachedLatest,
		CachedAsset:         s.agy.bin.cachedAsset,
		LastCheckedAt:       s.agy.bin.lastCheckedAt,
		ProbeCache:          s.agy.bin.probes.Export(),
	}
	return s.writeConfigJSON(antigravityBinaryConfigKey, doc)
}

func (s *Service) isAgyPhaseActiveLocked() bool {
	switch s.agy.bin.phase {
	case agentproto.BinaryPhaseChecking, agentproto.BinaryPhaseDownloading, agentproto.BinaryPhaseExtracting, agentproto.BinaryPhaseVerifying, agentproto.BinaryPhaseUpdating, agentproto.BinaryPhaseRemoving:
		return true
	default:
		return false
	}
}

func (s *Service) activeAgyLeaseCountLocked() int {
	total := 0
	for _, n := range s.agy.bin.leases {
		if n > 0 {
			total += n
		}
	}
	return total
}

// AntigravityProbeCount returns the number of subprocess probes executed by this Service instance.
func (s *Service) AntigravityProbeCount() int64 {
	return s.agy.bin.probeCount.Load()
}

// AntigravityBinaryStatus inspects the active Antigravity CLI runtime (`agy` on PATH or Kong-managed)
// using the persisted file-fingerprint probe cache so unchanged binaries spawn 0 subprocesses.
func (s *Service) AntigravityBinaryStatus(ctx context.Context) agentproto.ProviderBinaryState {
	if ctx == nil {
		ctx = context.Background()
	}
	return s.buildAntigravityBinaryState(ctx)
}

// AcquireAntigravityBinary resolves the active Antigravity executable and holds a reference-counted
// directory lease on a Kong-managed version until releaseFn is invoked.
func (s *Service) AcquireAntigravityBinary(ctx context.Context) (executablePath string, env []string, releaseFn func(), err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.agy.bin.mu.Lock()
	cfg := s.agy.bin.cfg
	s.agy.bin.mu.Unlock()

	baseEnv, mergedPath := s.buildBaseEnvironment(ctx)
	managedCand := s.resolveAntigravityManagedCandidate(ctx, baseEnv)
	localCand := s.resolveAntigravityLocalCandidate(ctx, mergedPath, baseEnv)
	customCand := s.customAntigravityCandidate(ctx, cfg.CustomBinaryPath, baseEnv)
	active := pickAntigravityActiveCandidate(cfg, managedCand, localCand, customCand)
	if !active.Valid {
		if active.ErrorDetail != "" {
			return "", baseEnv, func() {}, errors.New(active.ErrorDetail)
		}
		return "", baseEnv, func() {}, errors.New("antigravity CLI (agy) not found")
	}

	leaseDir := active.PackageRoot
	if leaseDir != "" {
		s.agy.bin.mu.Lock()
		s.agy.bin.leases[leaseDir]++
		s.agy.bin.mu.Unlock()
	}
	released := false
	release := func() {
		if leaseDir == "" {
			return
		}
		s.agy.bin.mu.Lock()
		defer s.agy.bin.mu.Unlock()
		if released {
			return
		}
		released = true
		rem := s.agy.bin.leases[leaseDir] - 1
		if rem > 0 {
			s.agy.bin.leases[leaseDir] = rem
		} else {
			delete(s.agy.bin.leases, leaseDir)
		}
	}
	return active.ExecutablePath, baseEnv, release, nil
}

// ConfigureAntigravityBinary persists Antigravity binary resolution mode, custom binary path,
// release channel, and auto-update settings.
func (s *Service) ConfigureAntigravityBinary(ctx context.Context, cfg agentproto.ProviderBinaryConfig) (agentproto.ProviderBinaryState, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	nextCfg := normalizeProviderBinaryConfig(cfg)

	s.agy.bin.mu.Lock()
	prevCfg := s.agy.bin.cfg
	channelChanged := prevCfg.Channel != nextCfg.Channel
	modeOrPathChanged := prevCfg.Mode != nextCfg.Mode || prevCfg.CustomBinaryPath != nextCfg.CustomBinaryPath
	scheduleChanged := prevCfg.UpdatePolicy != nextCfg.UpdatePolicy || prevCfg.CheckIntervalHours != nextCfg.CheckIntervalHours || channelChanged
	promotedToAuto := prevCfg.UpdatePolicy != agentproto.BinaryUpdatePolicyAuto && nextCfg.UpdatePolicy == agentproto.BinaryUpdatePolicyAuto
	s.agy.bin.cfg = nextCfg
	if channelChanged {
		s.agy.bin.cachedLatest = ""
		s.agy.bin.cachedAsset = nil
		s.agy.bin.lastCheckedAt = 0
	}
	if modeOrPathChanged && s.agy.bin.phase == agentproto.BinaryPhaseFailed {
		s.agy.bin.phase = agentproto.BinaryPhaseIdle
		s.agy.bin.errorKind = ""
		s.agy.bin.errorDetail = ""
	}
	err := s.saveAntigravityBinaryConfigLocked()
	if err == nil && scheduleChanged {
		s.rescheduleAntigravityAutoCheckLocked(binaryAutoScheduleConfigChange)
	}
	leases := s.activeAgyLeaseCountLocked()
	s.agy.bin.mu.Unlock()

	st := s.buildAntigravityBinaryState(ctx)
	if err == nil && promotedToAuto && st.Installed && st.UpdateAvailable && st.CanUpdate && st.ActiveSessionCount == 0 && leases == 0 && !isBinaryPhaseActive(st.Phase) {
		if upSt, upErr := s.StartAntigravityBinaryUpdate(ctx); upErr == nil {
			return upSt, nil
		}
	}
	s.maybeBroadcastAntigravityBinaryState(st)
	return st, err
}

// CheckAntigravityBinaryUpdates queries Google's official Antigravity CLI manifest (or Homebrew when brew-owned).
func (s *Service) CheckAntigravityBinaryUpdates(ctx context.Context) (agentproto.ProviderBinaryState, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	s.agy.bin.mu.Lock()
	if s.isAgyPhaseActiveLocked() {
		s.agy.bin.mu.Unlock()
		return s.buildAntigravityBinaryState(ctx), newBinaryOpError("already_running", "Another Antigravity binary operation is already in progress.", nil)
	}
	cfg := s.agy.bin.cfg
	s.agy.bin.phase = agentproto.BinaryPhaseChecking
	s.agy.bin.errorKind = ""
	s.agy.bin.errorDetail = ""
	s.agy.bin.progressLine = ""
	s.agy.bin.mu.Unlock()

	s.broadcastCurrentAntigravityBinaryState(ctx)

	baseEnv, mergedPath := s.buildBaseEnvironment(ctx)
	managedCand := s.resolveAntigravityManagedCandidate(ctx, baseEnv)
	localCand := s.resolveAntigravityLocalCandidate(ctx, mergedPath, baseEnv)
	active := pickAntigravityActiveCandidate(cfg, managedCand, localCand, s.customAntigravityCandidate(ctx, cfg.CustomBinaryPath, baseEnv))

	var (
		latestVer string
		asset     *agentproto.AntigravityReleaseAsset
		err       error
	)

	explicitFeed := s.effectiveAntigravityReleaseFeedURL() != ""
	if !explicitFeed && active.Source == agentproto.BinarySourceHomebrew && active.UpdateBin != "" && len(active.UpdateArgs) > 0 {
		formula := active.UpdateArgs[len(active.UpdateArgs)-1]
		cask := len(active.UpdateArgs) >= 3 && active.UpdateArgs[1] == "--cask"
		if brewVer, bErr := s.queryHomebrewLatestVersion(ctx, active.UpdateBin, formula, cask, baseEnv); bErr == nil && brewVer != "" {
			latestVer = brewVer
		}
	}

	fetched, fErr := s.fetchLatestAntigravityRelease(ctx)
	if fErr != nil {
		if latestVer == "" {
			err = fErr
		}
	} else {
		asset = fetched
		if latestVer == "" || explicitFeed {
			latestVer = fetched.Version
		}
	}

	s.agy.bin.mu.Lock()
	if err != nil {
		var opErr *BinaryOpError
		if errors.As(err, &opErr) {
			s.agy.bin.errorKind = opErr.Kind
			s.agy.bin.errorDetail = opErr.Detail
		} else {
			s.agy.bin.errorKind = "check_failed"
			s.agy.bin.errorDetail = err.Error()
		}
		s.agy.bin.phase = agentproto.BinaryPhaseFailed
	} else {
		s.agy.bin.cachedLatest = latestVer
		if asset != nil {
			s.agy.bin.cachedAsset = asset
		}
		s.agy.bin.lastCheckedAt = time.Now().UnixMilli()
		s.agy.bin.phase = agentproto.BinaryPhaseIdle
		s.agy.bin.errorKind = ""
		s.agy.bin.errorDetail = ""
		_ = s.saveAntigravityBinaryConfigLocked()
	}
	s.agy.bin.mu.Unlock()

	st := s.buildAntigravityBinaryState(ctx)
	s.maybeBroadcastAntigravityBinaryState(st)
	return st, err
}

// StartAntigravityBinaryInstall adopts an existing PATH `agy` installation directly if present,
// or downloads, verifies (SHA-512 + ACP initialize), and activates a single Kong-managed copy.
func (s *Service) StartAntigravityBinaryInstall(ctx context.Context, opts agentproto.ProviderInstallOptions) (agentproto.ProviderBinaryState, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	managedRoot := antigravityManagedRootDir(s.stateDir)
	if managedRoot == "" {
		return s.buildAntigravityBinaryState(ctx), newBinaryOpError("managed_unavailable", "Managed Antigravity installation requires a state directory.", nil)
	}
	_, _, _, supported := antigravityHostTarget()
	if !supported && s.effectiveAntigravityReleaseFeedURL() == "" {
		return s.buildAntigravityBinaryState(ctx), newBinaryOpError("unsupported_platform", fmt.Sprintf("Google does not publish an Antigravity CLI runtime for %s/%s.", runtime.GOOS, runtime.GOARCH), nil)
	}
	if runtime.GOOS == "linux" && runtime.GOARCH == "arm64" && os.Getpagesize() > 4096 {
		return s.buildAntigravityBinaryState(ctx), newBinaryOpError("large_page_kernel", "Google's linux-arm64 Antigravity runtime requires a kernel with 4 KiB memory pages.", nil)
	}

	s.agy.bin.mu.Lock()
	if s.isAgyPhaseActiveLocked() {
		st := s.buildAntigravityBinaryStateLocked(ctx)
		s.agy.bin.mu.Unlock()
		return st, nil
	}

	cfg := s.agy.bin.cfg
	baseEnv, mergedPath := s.buildBaseEnvironment(ctx)
	localCand := s.resolveAntigravityLocalCandidate(ctx, mergedPath, baseEnv)
	// Single-copy invariant: if `agy` is already installed on PATH, adopt it directly instead of downloading a duplicate.
	if !opts.Reinstall && strings.TrimSpace(opts.Version) == "" && cfg.Mode != agentproto.BinaryModeCustom && localCand.Valid {
		s.reconcileAntigravitySingleCopyLocked(localCand)
		s.agy.bin.phase = agentproto.BinaryPhaseSucceeded
		s.agy.bin.operationID = ""
		s.agy.bin.downloaded = 0
		s.agy.bin.totalBytes = 0
		s.agy.bin.progressLine = ""
		s.agy.bin.errorKind = ""
		s.agy.bin.errorDetail = ""
		st := s.buildAntigravityBinaryStateLocked(ctx)
		s.agy.bin.mu.Unlock()
		s.maybeBroadcastAntigravityBinaryState(st)
		return st, nil
	}

	return s.launchAntigravityDownloadLocked(ctx, opts, managedRoot, "", "")
}

func (s *Service) launchAntigravityDownloadLocked(
	ctx context.Context,
	opts agentproto.ProviderInstallOptions,
	managedRoot string,
	inPlaceRealPath string,
	inPlaceExecPath string,
) (agentproto.ProviderBinaryState, error) {
	opID := newBinaryOpID()
	opCtx, opCancel := context.WithCancel(context.Background())
	var preAsset *agentproto.AntigravityReleaseAsset
	if s.agy.bin.phase != agentproto.BinaryPhaseFailed && s.agy.bin.phase != agentproto.BinaryPhaseCancelled &&
		s.agy.bin.cachedAsset != nil && (opts.Version == "" || opts.Version == s.agy.bin.cachedAsset.Version) {
		cp := *s.agy.bin.cachedAsset
		preAsset = &cp
	}

	s.agy.bin.opCancel = opCancel
	s.agy.bin.operationID = opID
	s.agy.bin.phase = agentproto.BinaryPhaseDownloading
	s.agy.bin.downloaded = 0
	s.agy.bin.progressLine = ""
	s.agy.bin.errorKind = ""
	s.agy.bin.errorDetail = ""
	if preAsset != nil {
		s.agy.bin.targetVersion = preAsset.Version
		s.agy.bin.totalBytes = preAsset.ArchiveBytes
	} else {
		s.agy.bin.targetVersion = strings.TrimSpace(opts.Version)
		s.agy.bin.totalBytes = 0
	}
	st := s.buildAntigravityBinaryStateLocked(ctx)
	s.agy.bin.mu.Unlock()

	s.maybeBroadcastAntigravityBinaryState(st)

	go s.runAntigravityInstallWorker(opCtx, opID, opts, preAsset, managedRoot, inPlaceRealPath, inPlaceExecPath)
	return st, nil
}

// StartAntigravityBinaryUpdate updates the single active Antigravity CLI copy in place:
//   - Package-manager installs (Homebrew, mise, npm, etc.) run their native upgrade command.
//   - Adopted standalone PATH installs (such as ~/.local/bin/agy) atomically update that exact binary in place
//     after SHA-512 and ACP initialize verification (or fall back to `agy update` if the directory is root-owned),
//     keeping strictly one copy on the machine.
//   - Kong-managed installs update `<stateDir>/tools/antigravity` and prune superseded unleased versions.
func (s *Service) StartAntigravityBinaryUpdate(ctx context.Context) (agentproto.ProviderBinaryState, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	managedRoot := antigravityManagedRootDir(s.stateDir)

	s.agy.bin.mu.Lock()
	if s.isAgyPhaseActiveLocked() {
		st := s.buildAntigravityBinaryStateLocked(ctx)
		s.agy.bin.mu.Unlock()
		return st, nil
	}
	cfg := s.agy.bin.cfg
	baseEnv, mergedPath := s.buildBaseEnvironment(ctx)
	managedCand := s.resolveAntigravityManagedCandidate(ctx, baseEnv)
	localCand := s.resolveAntigravityLocalCandidate(ctx, mergedPath, baseEnv)
	customCand := s.customAntigravityCandidate(ctx, cfg.CustomBinaryPath, baseEnv)
	active := pickAntigravityActiveCandidate(cfg, managedCand, localCand, customCand)

	if s.agy.bin.cachedAsset != nil && active.VersionRaw != "" && compareSemverStrings(active.VersionRaw, s.agy.bin.cachedAsset.Version) >= 0 {
		s.agy.bin.cachedAsset = nil
	}

	// 1. Adopted package-manager upgrade path (Homebrew, npm, pnpm, bun, yarn, volta, mise).
	if active.Valid && active.Source != agentproto.BinarySourceManaged && active.Source != agentproto.BinarySourceSystem && active.Source != agentproto.BinarySourceCustom &&
		active.UpdateBin != "" && len(active.UpdateArgs) > 0 {
		return s.startAntigravityCommandUpdateLocked(ctx, active.UpdateBin, active.UpdateArgs, active.UpdateCommand, baseEnv)
	}

	// 2. Adopted standalone PATH binary (e.g. ~/.local/bin/agy): update that single file in place.
	if active.Valid && active.Source == agentproto.BinarySourceSystem {
		targetReal := active.RealPath
		if targetReal == "" {
			targetReal = active.ExecutablePath
		}
		if targetReal != "" && isDirectoryWritable(filepath.Dir(targetReal)) && managedRoot != "" {
			return s.launchAntigravityDownloadLocked(ctx, agentproto.ProviderInstallOptions{Reinstall: true}, managedRoot, targetReal, active.ExecutablePath)
		}
		// Directory requires elevated/external updater: run `agy update` on the existing binary.
		if active.ExecutablePath != "" {
			desc := filepath.Base(active.ExecutablePath) + " update"
			return s.startAntigravityCommandUpdateLocked(ctx, active.ExecutablePath, []string{"update"}, desc, baseEnv)
		}
	}

	// 3. Kong-managed runtime (or uninstalled state).
	if active.Source == agentproto.BinarySourceManaged || (!active.Valid && cfg.Mode != agentproto.BinaryModeCustom) {
		if managedRoot == "" {
			s.agy.bin.mu.Unlock()
			return s.buildAntigravityBinaryState(ctx), newBinaryOpError("managed_unavailable", "Managed Antigravity installation requires a state directory.", nil)
		}
		return s.launchAntigravityDownloadLocked(ctx, agentproto.ProviderInstallOptions{Reinstall: false}, managedRoot, "", "")
	}

	s.agy.bin.mu.Unlock()
	return s.buildAntigravityBinaryState(ctx), newBinaryOpError("custom_not_updatable", "Custom Antigravity executable cannot be updated automatically.", nil)
}

func (s *Service) startAntigravityCommandUpdateLocked(
	ctx context.Context,
	binPath string,
	args []string,
	desc string,
	env []string,
) (agentproto.ProviderBinaryState, error) {
	opID := newBinaryOpID()
	opCtx, opCancel := context.WithTimeout(context.Background(), codexUpdateCmdTimeout)
	s.agy.bin.opCancel = opCancel
	s.agy.bin.operationID = opID
	s.agy.bin.phase = agentproto.BinaryPhaseUpdating
	s.agy.bin.downloaded = 0
	s.agy.bin.totalBytes = 0
	s.agy.bin.targetVersion = s.agy.bin.cachedLatest
	s.agy.bin.progressLine = desc
	s.agy.bin.errorKind = ""
	s.agy.bin.errorDetail = ""
	st := s.buildAntigravityBinaryStateLocked(ctx)
	s.agy.bin.mu.Unlock()

	s.maybeBroadcastAntigravityBinaryState(st)
	go s.runAntigravityPackageUpdateWorker(opCtx, opID, binPath, args, desc, env)
	return st, nil
}

// CancelAntigravityBinaryInstall cancels an in-flight Antigravity download, verification, or update operation.
func (s *Service) CancelAntigravityBinaryInstall(ctx context.Context, operationID string) (agentproto.ProviderBinaryState, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	s.agy.bin.mu.Lock()
	if !s.isAgyPhaseActiveLocked() {
		curID := s.agy.bin.operationID
		st := s.buildAntigravityBinaryStateLocked(ctx)
		s.agy.bin.mu.Unlock()
		if strings.TrimSpace(operationID) != "" && curID != operationID {
			return st, newBinaryOpError("cancel_stale", "This installation is no longer active.", nil)
		}
		return st, nil
	}
	if strings.TrimSpace(operationID) != "" && s.agy.bin.operationID != operationID {
		st := s.buildAntigravityBinaryStateLocked(ctx)
		s.agy.bin.mu.Unlock()
		return st, newBinaryOpError("cancel_stale", "This installation is no longer current.", nil)
	}
	cancel := s.agy.bin.opCancel
	s.agy.bin.opCancel = nil
	s.agy.bin.phase = agentproto.BinaryPhaseCancelled
	s.agy.bin.errorKind = "cancelled"
	s.agy.bin.errorDetail = "Installation cancelled. The previous runtime is unchanged."
	s.agy.bin.progressLine = ""
	st := s.buildAntigravityBinaryStateLocked(ctx)
	s.agy.bin.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	s.maybeBroadcastAntigravityBinaryState(st)
	return st, nil
}

// UninstallAntigravityBinary removes the Kong-managed Antigravity runtime under <stateDir>/tools/antigravity
// while keeping Google credentials and session history untouched.
func (s *Service) UninstallAntigravityBinary(ctx context.Context) (agentproto.ProviderBinaryState, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	managedRoot := antigravityManagedRootDir(s.stateDir)
	if managedRoot == "" {
		return s.buildAntigravityBinaryState(ctx), newBinaryOpError("managed_unavailable", "Managed Antigravity installation is unavailable.", nil)
	}

	s.agy.bin.mu.Lock()
	if s.isAgyPhaseActiveLocked() {
		s.agy.bin.mu.Unlock()
		return s.buildAntigravityBinaryState(ctx), newBinaryOpError("remove_busy", "Finish or cancel the active Antigravity installation before uninstalling.", nil)
	}
	if s.activeAgyLeaseCountLocked() > 0 {
		s.agy.bin.mu.Unlock()
		return s.buildAntigravityBinaryState(ctx), newBinaryOpError("active_sessions", "Stop active Antigravity sessions before uninstalling the managed runtime.", nil)
	}
	if customBinaryPointsInsideDir(s.agy.bin.cfg.CustomBinaryPath, managedRoot) {
		s.agy.bin.mu.Unlock()
		return s.buildAntigravityBinaryState(ctx), newBinaryOpError("custom_path_in_managed", "Clear custom_binary_path pointing inside managed Antigravity before uninstalling.", nil)
	}

	s.agy.bin.phase = agentproto.BinaryPhaseRemoving
	s.agy.bin.errorKind = ""
	s.agy.bin.errorDetail = ""
	s.agy.bin.progressLine = ""
	s.agy.bin.mu.Unlock()

	s.broadcastCurrentAntigravityBinaryState(ctx)

	if err := os.RemoveAll(managedRoot); err != nil {
		s.agy.bin.mu.Lock()
		s.agy.bin.phase = agentproto.BinaryPhaseFailed
		s.agy.bin.errorKind = "remove_failed"
		s.agy.bin.errorDetail = fmt.Sprintf("Could not remove managed Antigravity directory: %v", err)
		st := s.buildAntigravityBinaryStateLocked(ctx)
		s.agy.bin.mu.Unlock()
		s.maybeBroadcastAntigravityBinaryState(st)
		return st, newBinaryOpError("remove_failed", st.ErrorDetail, err)
	}

	s.invalidateAgyProbeCacheUnder(managedRoot)

	s.agy.bin.mu.Lock()
	if s.agy.bin.cfg.Mode == agentproto.BinaryModeManaged {
		s.agy.bin.cfg.Mode = agentproto.BinaryModeAuto
	}
	s.agy.bin.phase = agentproto.BinaryPhaseIdle
	s.agy.bin.operationID = ""
	s.agy.bin.targetVersion = ""
	s.agy.bin.downloaded = 0
	s.agy.bin.totalBytes = 0
	s.agy.bin.progressLine = ""
	s.agy.bin.errorKind = ""
	s.agy.bin.errorDetail = ""
	_ = s.saveAntigravityBinaryConfigLocked()
	st := s.buildAntigravityBinaryStateLocked(ctx)
	s.agy.bin.mu.Unlock()

	s.maybeBroadcastAntigravityBinaryState(st)
	return st, nil
}
