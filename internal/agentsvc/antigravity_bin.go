//go:build !ios && !android

package agentsvc

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

const (
	antigravityBinaryConfigFile         = "antigravity_binary_config.json"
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

type persistedAgyProbe struct {
	RealPath   string `json:"real_path"`
	VersionRaw string `json:"version_raw"`
	CheckedAt  int64  `json:"checked_at"`
}

type persistedAntigravityBinaryConfig struct {
	Config              CodexBinaryConfig            `json:"config"`
	CachedLatestVersion string                       `json:"cached_latest_version,omitempty"`
	CachedAsset         *AntigravityReleaseAsset     `json:"cached_asset,omitempty"`
	LastCheckedAt       int64                        `json:"last_checked_at,omitempty"`
	ProbeCache          map[string]persistedAgyProbe `json:"probe_cache,omitempty"`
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

func (s *Service) antigravityBinaryConfigFilePath() string {
	if strings.TrimSpace(s.stateDir) == "" {
		return ""
	}
	return filepath.Join(filepath.Clean(s.stateDir), antigravityBinaryConfigFile)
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
func ParseOfficialAntigravityManifest(body []byte, goos, goarch string, musl bool) (*AntigravityReleaseAsset, bool) {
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
	sv, ok := parseSemverToken(ver)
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
	return &AntigravityReleaseAsset{
		Version:        ver,
		Target:         target,
		URL:            rawURL,
		SHA512:         strings.ToLower(sha),
		Format:         format,
		ExecutableName: exeName,
	}, true
}

func parseCustomAntigravityFeed(body []byte, target, defaultExe, defaultFormat string) (*AntigravityReleaseAsset, bool) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil, false
	}
	var doc struct {
		Version        string                             `json:"version"`
		URL            string                             `json:"url"`
		SHA512         string                             `json:"sha512"`
		SHA256         string                             `json:"sha256"`
		ArchiveBytes   int64                              `json:"archive_bytes"`
		Format         string                             `json:"format"`
		ExecutableName string                             `json:"executable_name"`
		Assets         map[string]AntigravityReleaseAsset `json:"assets"`
	}
	if err := json.Unmarshal(trimmed, &doc); err != nil {
		return nil, false
	}
	normalize := func(a AntigravityReleaseAsset) (*AntigravityReleaseAsset, bool) {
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
	return normalize(AntigravityReleaseAsset{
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

func (s *Service) initAntigravityBinaryManager() {
	s.agyMu.Lock()
	s.agyCfg = normalizeCodexBinaryConfig(CodexBinaryConfig{})
	var loadedProbes map[string]persistedAgyProbe
	if path := s.antigravityBinaryConfigFilePath(); path != "" {
		if data, err := os.ReadFile(path); err == nil {
			var doc persistedAntigravityBinaryConfig
			if json.Unmarshal(data, &doc) == nil {
				s.agyCfg = normalizeCodexBinaryConfig(doc.Config)
				s.agyCachedLatest = strings.TrimSpace(doc.CachedLatestVersion)
				s.agyCachedAsset = doc.CachedAsset
				s.agyLastCheckedAt = doc.LastCheckedAt
				loadedProbes = doc.ProbeCache
			}
		}
	}
	s.agyMu.Unlock()

	if len(loadedProbes) > 0 {
		s.agyProbeMu.Lock()
		for k, v := range loadedProbes {
			if len(s.agyProbeCache) >= antigravityMaxPersistedProbes {
				break
			}
			s.agyProbeCache[k] = v
		}
		s.agyProbeMu.Unlock()
	}

	if managedRoot := antigravityManagedRootDir(s.stateDir); managedRoot != "" {
		cleanupStaleBinaryStaging(managedRoot)
	}
	if stagingRoot := antigravityStagingRootDir(s.stateDir); stagingRoot != "" {
		cleanupStaleBinaryStaging(stagingRoot)
	}

	s.agyMu.Lock()
	s.rescheduleAntigravityAutoCheckLocked(binaryAutoScheduleBoot)
	s.agyMu.Unlock()
}

func (s *Service) shouldScheduleAntigravityAutoCheckLocked() bool {
	return shouldRunBackgroundBinaryChecks(s.agyCfg, s.effectiveAntigravityReleaseFeedURL())
}

func (s *Service) rescheduleAntigravityAutoCheckLocked(mode binaryAutoScheduleMode) {
	if s.agyAutoTimer != nil {
		s.agyAutoTimer.Stop()
		s.agyAutoTimer = nil
	}
	if s.closed || !s.shouldScheduleAntigravityAutoCheckLocked() {
		return
	}
	interval := s.effectiveBinaryCheckInterval(s.agyCfg)
	delay := computeBinaryAutoDelay(mode, s.agyLastCheckedAt, interval, 10*time.Second, s.binaryAutoCheckStartupDelay)
	s.agyAutoTimer = time.AfterFunc(delay, s.runScheduledAntigravityAutoCheck)
}

func (s *Service) runScheduledAntigravityAutoCheck() {
	s.agyMu.Lock()
	if s.closed || !s.shouldScheduleAntigravityAutoCheckLocked() {
		s.agyAutoTimer = nil
		s.agyMu.Unlock()
		return
	}
	s.agyMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	_, _ = s.MaybeAutoCheckAntigravityBinary(ctx, true)

	s.agyMu.Lock()
	if !s.closed {
		s.rescheduleAntigravityAutoCheckLocked(binaryAutoScheduleNextInterval)
	}
	s.agyMu.Unlock()
}

// MaybeAutoCheckAntigravityBinary checks for Antigravity CLI updates if installed and overdue (or force=true),
// and starts a background update when UpdatePolicy == "auto" and no sessions/leases are active.
func (s *Service) MaybeAutoCheckAntigravityBinary(ctx context.Context, force bool) (CodexBinaryState, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.agyMu.Lock()
	cfg := s.agyCfg
	lastChecked := s.agyLastCheckedAt
	active := s.isAgyPhaseActiveLocked()
	leases := s.activeAgyLeaseCountLocked()
	interval := s.effectiveBinaryCheckInterval(cfg)
	s.agyMu.Unlock()

	cur := s.AntigravityBinaryStatus(ctx)
	if cfg.UpdatePolicy == BinaryUpdatePolicyManual || !cur.Installed || active {
		return cur, nil
	}
	overdue := force || lastChecked <= 0 || time.Since(time.UnixMilli(lastChecked)) >= interval
	if !overdue {
		if cfg.UpdatePolicy == BinaryUpdatePolicyAuto && cur.UpdateAvailable && cur.CanUpdate && cur.ActiveSessionCount == 0 && leases == 0 {
			return s.StartAntigravityBinaryUpdate(ctx)
		}
		return cur, nil
	}
	checked, err := s.CheckAntigravityBinaryUpdates(ctx)
	if err == nil && cfg.UpdatePolicy == BinaryUpdatePolicyAuto &&
		checked.Installed && checked.UpdateAvailable && checked.CanUpdate && checked.ActiveSessionCount == 0 {
		s.agyMu.Lock()
		curLeases := s.activeAgyLeaseCountLocked()
		s.agyMu.Unlock()
		if curLeases == 0 {
			return s.StartAntigravityBinaryUpdate(ctx)
		}
	}
	return checked, err
}

func (s *Service) closeAntigravityBinaryManager() {
	s.agyMu.Lock()
	timer := s.agyAutoTimer
	s.agyAutoTimer = nil
	cancel := s.agyOpCancel
	s.agyOpCancel = nil
	s.agyMu.Unlock()

	if timer != nil {
		timer.Stop()
	}
	if cancel != nil {
		cancel()
	}
}

func (s *Service) saveAntigravityBinaryConfigLocked() error {
	path := s.antigravityBinaryConfigFilePath()
	if path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	s.agyProbeMu.Lock()
	probesCopy := make(map[string]persistedAgyProbe, len(s.agyProbeCache))
	for k, v := range s.agyProbeCache {
		probesCopy[k] = v
	}
	s.agyProbeMu.Unlock()

	doc := persistedAntigravityBinaryConfig{
		Config:              s.agyCfg,
		CachedLatestVersion: s.agyCachedLatest,
		CachedAsset:         s.agyCachedAsset,
		LastCheckedAt:       s.agyLastCheckedAt,
		ProbeCache:          probesCopy,
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".agy-bin-cfg-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}

func (s *Service) isAgyPhaseActiveLocked() bool {
	switch s.agyPhase {
	case BinaryPhaseChecking, BinaryPhaseDownloading, BinaryPhaseExtracting, BinaryPhaseVerifying, BinaryPhaseUpdating, BinaryPhaseRemoving:
		return true
	default:
		return false
	}
}

func (s *Service) activeAgyLeaseCountLocked() int {
	total := 0
	for _, n := range s.agyLeases {
		if n > 0 {
			total += n
		}
	}
	return total
}

// AntigravityProbeCount returns the number of subprocess probes executed by this Service instance.
func (s *Service) AntigravityProbeCount() int64 {
	return s.agyProbeCount.Load()
}

// AntigravityBinaryStatus inspects the active Antigravity CLI runtime (`agy` on PATH or Kong-managed)
// using the persisted file-fingerprint probe cache so unchanged binaries spawn 0 subprocesses.
func (s *Service) AntigravityBinaryStatus(ctx context.Context) CodexBinaryState {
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
	s.agyMu.Lock()
	cfg := s.agyCfg
	s.agyMu.Unlock()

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
		s.agyMu.Lock()
		s.agyLeases[leaseDir]++
		s.agyMu.Unlock()
	}
	released := false
	release := func() {
		if leaseDir == "" {
			return
		}
		s.agyMu.Lock()
		defer s.agyMu.Unlock()
		if released {
			return
		}
		released = true
		rem := s.agyLeases[leaseDir] - 1
		if rem > 0 {
			s.agyLeases[leaseDir] = rem
		} else {
			delete(s.agyLeases, leaseDir)
		}
	}
	return active.ExecutablePath, baseEnv, release, nil
}

// ConfigureAntigravityBinary persists Antigravity binary resolution mode, custom binary path,
// release channel, and auto-update settings.
func (s *Service) ConfigureAntigravityBinary(ctx context.Context, cfg CodexBinaryConfig) (CodexBinaryState, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	nextCfg := normalizeCodexBinaryConfig(cfg)

	s.agyMu.Lock()
	prevCfg := s.agyCfg
	channelChanged := prevCfg.Channel != nextCfg.Channel
	modeOrPathChanged := prevCfg.Mode != nextCfg.Mode || prevCfg.CustomBinaryPath != nextCfg.CustomBinaryPath
	scheduleChanged := prevCfg.UpdatePolicy != nextCfg.UpdatePolicy || prevCfg.CheckIntervalHours != nextCfg.CheckIntervalHours || channelChanged
	promotedToAuto := prevCfg.UpdatePolicy != BinaryUpdatePolicyAuto && nextCfg.UpdatePolicy == BinaryUpdatePolicyAuto
	s.agyCfg = nextCfg
	if channelChanged {
		s.agyCachedLatest = ""
		s.agyCachedAsset = nil
		s.agyLastCheckedAt = 0
	}
	if modeOrPathChanged && s.agyPhase == BinaryPhaseFailed {
		s.agyPhase = BinaryPhaseIdle
		s.agyErrorKind = ""
		s.agyErrorDetail = ""
	}
	err := s.saveAntigravityBinaryConfigLocked()
	if err == nil && scheduleChanged {
		s.rescheduleAntigravityAutoCheckLocked(binaryAutoScheduleConfigChange)
	}
	leases := s.activeAgyLeaseCountLocked()
	s.agyMu.Unlock()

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
func (s *Service) CheckAntigravityBinaryUpdates(ctx context.Context) (CodexBinaryState, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	s.agyMu.Lock()
	if s.isAgyPhaseActiveLocked() {
		s.agyMu.Unlock()
		return s.buildAntigravityBinaryState(ctx), newBinaryOpError("already_running", "Another Antigravity binary operation is already in progress.", nil)
	}
	cfg := s.agyCfg
	s.agyPhase = BinaryPhaseChecking
	s.agyErrorKind = ""
	s.agyErrorDetail = ""
	s.agyProgressLine = ""
	s.agyMu.Unlock()

	s.broadcastCurrentAntigravityBinaryState(ctx)

	baseEnv, mergedPath := s.buildBaseEnvironment(ctx)
	managedCand := s.resolveAntigravityManagedCandidate(ctx, baseEnv)
	localCand := s.resolveAntigravityLocalCandidate(ctx, mergedPath, baseEnv)
	active := pickAntigravityActiveCandidate(cfg, managedCand, localCand, s.customAntigravityCandidate(ctx, cfg.CustomBinaryPath, baseEnv))

	var (
		latestVer string
		asset     *AntigravityReleaseAsset
		err       error
	)

	explicitFeed := s.effectiveAntigravityReleaseFeedURL() != ""
	if !explicitFeed && active.Source == BinarySourceHomebrew && active.UpdateBin != "" && len(active.UpdateArgs) > 0 {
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

	s.agyMu.Lock()
	if err != nil {
		var opErr *BinaryOpError
		if errors.As(err, &opErr) {
			s.agyErrorKind = opErr.Kind
			s.agyErrorDetail = opErr.Detail
		} else {
			s.agyErrorKind = "check_failed"
			s.agyErrorDetail = err.Error()
		}
		s.agyPhase = BinaryPhaseFailed
	} else {
		s.agyCachedLatest = latestVer
		if asset != nil {
			s.agyCachedAsset = asset
		}
		s.agyLastCheckedAt = time.Now().UnixMilli()
		s.agyPhase = BinaryPhaseIdle
		s.agyErrorKind = ""
		s.agyErrorDetail = ""
		_ = s.saveAntigravityBinaryConfigLocked()
	}
	s.agyMu.Unlock()

	st := s.buildAntigravityBinaryState(ctx)
	s.maybeBroadcastAntigravityBinaryState(st)
	return st, err
}

// StartAntigravityBinaryInstall adopts an existing PATH `agy` installation directly if present,
// or downloads, verifies (SHA-512 + ACP initialize), and activates a single Kong-managed copy.
func (s *Service) StartAntigravityBinaryInstall(ctx context.Context, opts CodexInstallOptions) (CodexBinaryState, error) {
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

	s.agyMu.Lock()
	if s.isAgyPhaseActiveLocked() {
		st := s.buildAntigravityBinaryStateLocked(ctx)
		s.agyMu.Unlock()
		return st, nil
	}

	cfg := s.agyCfg
	baseEnv, mergedPath := s.buildBaseEnvironment(ctx)
	localCand := s.resolveAntigravityLocalCandidate(ctx, mergedPath, baseEnv)
	// Single-copy invariant: if `agy` is already installed on PATH, adopt it directly instead of downloading a duplicate.
	if !opts.Reinstall && strings.TrimSpace(opts.Version) == "" && cfg.Mode != BinaryModeCustom && localCand.Valid {
		s.reconcileAntigravitySingleCopyLocked(localCand)
		s.agyPhase = BinaryPhaseSucceeded
		s.agyOperationID = ""
		s.agyDownloaded = 0
		s.agyTotalBytes = 0
		s.agyProgressLine = ""
		s.agyErrorKind = ""
		s.agyErrorDetail = ""
		st := s.buildAntigravityBinaryStateLocked(ctx)
		s.agyMu.Unlock()
		s.maybeBroadcastAntigravityBinaryState(st)
		return st, nil
	}

	return s.launchAntigravityDownloadLocked(ctx, opts, managedRoot, "", "")
}

func (s *Service) launchAntigravityDownloadLocked(
	ctx context.Context,
	opts CodexInstallOptions,
	managedRoot string,
	inPlaceRealPath string,
	inPlaceExecPath string,
) (CodexBinaryState, error) {
	opID := newBinaryOpID()
	opCtx, opCancel := context.WithCancel(context.Background())
	var preAsset *AntigravityReleaseAsset
	if s.agyPhase != BinaryPhaseFailed && s.agyPhase != BinaryPhaseCancelled &&
		s.agyCachedAsset != nil && (opts.Version == "" || opts.Version == s.agyCachedAsset.Version) {
		cp := *s.agyCachedAsset
		preAsset = &cp
	}

	s.agyOpCancel = opCancel
	s.agyOperationID = opID
	s.agyPhase = BinaryPhaseDownloading
	s.agyDownloaded = 0
	s.agyProgressLine = ""
	s.agyErrorKind = ""
	s.agyErrorDetail = ""
	if preAsset != nil {
		s.agyTargetVersion = preAsset.Version
		s.agyTotalBytes = preAsset.ArchiveBytes
	} else {
		s.agyTargetVersion = strings.TrimSpace(opts.Version)
		s.agyTotalBytes = 0
	}
	st := s.buildAntigravityBinaryStateLocked(ctx)
	s.agyMu.Unlock()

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
func (s *Service) StartAntigravityBinaryUpdate(ctx context.Context) (CodexBinaryState, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	managedRoot := antigravityManagedRootDir(s.stateDir)

	s.agyMu.Lock()
	if s.isAgyPhaseActiveLocked() {
		st := s.buildAntigravityBinaryStateLocked(ctx)
		s.agyMu.Unlock()
		return st, nil
	}
	cfg := s.agyCfg
	baseEnv, mergedPath := s.buildBaseEnvironment(ctx)
	managedCand := s.resolveAntigravityManagedCandidate(ctx, baseEnv)
	localCand := s.resolveAntigravityLocalCandidate(ctx, mergedPath, baseEnv)
	customCand := s.customAntigravityCandidate(ctx, cfg.CustomBinaryPath, baseEnv)
	active := pickAntigravityActiveCandidate(cfg, managedCand, localCand, customCand)

	if s.agyCachedAsset != nil && active.VersionRaw != "" && compareSemverStrings(active.VersionRaw, s.agyCachedAsset.Version) >= 0 {
		s.agyCachedAsset = nil
	}

	// 1. Adopted package-manager upgrade path (Homebrew, npm, pnpm, bun, yarn, volta, mise).
	if active.Valid && active.Source != BinarySourceManaged && active.Source != BinarySourceSystem && active.Source != BinarySourceCustom &&
		active.UpdateBin != "" && len(active.UpdateArgs) > 0 {
		return s.startAntigravityCommandUpdateLocked(ctx, active.UpdateBin, active.UpdateArgs, active.UpdateCommand, baseEnv)
	}

	// 2. Adopted standalone PATH binary (e.g. ~/.local/bin/agy): update that single file in place.
	if active.Valid && active.Source == BinarySourceSystem {
		targetReal := active.RealPath
		if targetReal == "" {
			targetReal = active.ExecutablePath
		}
		if targetReal != "" && isDirectoryWritable(filepath.Dir(targetReal)) && managedRoot != "" {
			return s.launchAntigravityDownloadLocked(ctx, CodexInstallOptions{Reinstall: true}, managedRoot, targetReal, active.ExecutablePath)
		}
		// Directory requires elevated/external updater: run `agy update` on the existing binary.
		if active.ExecutablePath != "" {
			desc := filepath.Base(active.ExecutablePath) + " update"
			return s.startAntigravityCommandUpdateLocked(ctx, active.ExecutablePath, []string{"update"}, desc, baseEnv)
		}
	}

	// 3. Kong-managed runtime (or uninstalled state).
	if active.Source == BinarySourceManaged || (!active.Valid && cfg.Mode != BinaryModeCustom) {
		if managedRoot == "" {
			s.agyMu.Unlock()
			return s.buildAntigravityBinaryState(ctx), newBinaryOpError("managed_unavailable", "Managed Antigravity installation requires a state directory.", nil)
		}
		return s.launchAntigravityDownloadLocked(ctx, CodexInstallOptions{Reinstall: false}, managedRoot, "", "")
	}

	s.agyMu.Unlock()
	return s.buildAntigravityBinaryState(ctx), newBinaryOpError("custom_not_updatable", "Custom Antigravity executable cannot be updated automatically.", nil)
}

func (s *Service) startAntigravityCommandUpdateLocked(
	ctx context.Context,
	binPath string,
	args []string,
	desc string,
	env []string,
) (CodexBinaryState, error) {
	opID := newBinaryOpID()
	opCtx, opCancel := context.WithTimeout(context.Background(), codexUpdateCmdTimeout)
	s.agyOpCancel = opCancel
	s.agyOperationID = opID
	s.agyPhase = BinaryPhaseUpdating
	s.agyDownloaded = 0
	s.agyTotalBytes = 0
	s.agyTargetVersion = s.agyCachedLatest
	s.agyProgressLine = desc
	s.agyErrorKind = ""
	s.agyErrorDetail = ""
	st := s.buildAntigravityBinaryStateLocked(ctx)
	s.agyMu.Unlock()

	s.maybeBroadcastAntigravityBinaryState(st)
	go s.runAntigravityPackageUpdateWorker(opCtx, opID, binPath, args, desc, env)
	return st, nil
}

// CancelAntigravityBinaryInstall cancels an in-flight Antigravity download, verification, or update operation.
func (s *Service) CancelAntigravityBinaryInstall(ctx context.Context, operationID string) (CodexBinaryState, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	s.agyMu.Lock()
	if !s.isAgyPhaseActiveLocked() {
		curID := s.agyOperationID
		st := s.buildAntigravityBinaryStateLocked(ctx)
		s.agyMu.Unlock()
		if strings.TrimSpace(operationID) != "" && curID != operationID {
			return st, newBinaryOpError("cancel_stale", "This installation is no longer active.", nil)
		}
		return st, nil
	}
	if strings.TrimSpace(operationID) != "" && s.agyOperationID != operationID {
		st := s.buildAntigravityBinaryStateLocked(ctx)
		s.agyMu.Unlock()
		return st, newBinaryOpError("cancel_stale", "This installation is no longer current.", nil)
	}
	cancel := s.agyOpCancel
	s.agyOpCancel = nil
	s.agyPhase = BinaryPhaseCancelled
	s.agyErrorKind = "cancelled"
	s.agyErrorDetail = "Installation cancelled. The previous runtime is unchanged."
	s.agyProgressLine = ""
	st := s.buildAntigravityBinaryStateLocked(ctx)
	s.agyMu.Unlock()

	if cancel != nil {
		cancel()
	}
	s.maybeBroadcastAntigravityBinaryState(st)
	return st, nil
}

// UninstallAntigravityBinary removes the Kong-managed Antigravity runtime under <stateDir>/tools/antigravity
// while keeping Google credentials and session history untouched.
func (s *Service) UninstallAntigravityBinary(ctx context.Context) (CodexBinaryState, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	managedRoot := antigravityManagedRootDir(s.stateDir)
	if managedRoot == "" {
		return s.buildAntigravityBinaryState(ctx), newBinaryOpError("managed_unavailable", "Managed Antigravity installation is unavailable.", nil)
	}

	s.agyMu.Lock()
	if s.isAgyPhaseActiveLocked() {
		s.agyMu.Unlock()
		return s.buildAntigravityBinaryState(ctx), newBinaryOpError("remove_busy", "Finish or cancel the active Antigravity installation before uninstalling.", nil)
	}
	if s.activeAgyLeaseCountLocked() > 0 {
		s.agyMu.Unlock()
		return s.buildAntigravityBinaryState(ctx), newBinaryOpError("active_sessions", "Stop active Antigravity sessions before uninstalling the managed runtime.", nil)
	}
	if custom := strings.TrimSpace(s.agyCfg.CustomBinaryPath); custom != "" {
		expanded := expandUserPath(custom)
		absCustom, _ := filepath.Abs(expanded)
		realCustom := absCustom
		if r, err := filepath.EvalSymlinks(absCustom); err == nil {
			realCustom = r
		}
		absManaged, _ := filepath.Abs(managedRoot)
		realManaged := absManaged
		if r, err := filepath.EvalSymlinks(absManaged); err == nil {
			realManaged = r
		}
		if isPathInsideDir(absCustom, absManaged) || isPathInsideDir(realCustom, realManaged) {
			s.agyMu.Unlock()
			return s.buildAntigravityBinaryState(ctx), newBinaryOpError("custom_path_in_managed", "Clear custom_binary_path pointing inside managed Antigravity before uninstalling.", nil)
		}
	}

	s.agyPhase = BinaryPhaseRemoving
	s.agyErrorKind = ""
	s.agyErrorDetail = ""
	s.agyProgressLine = ""
	s.agyMu.Unlock()

	s.broadcastCurrentAntigravityBinaryState(ctx)

	if err := os.RemoveAll(managedRoot); err != nil {
		s.agyMu.Lock()
		s.agyPhase = BinaryPhaseFailed
		s.agyErrorKind = "remove_failed"
		s.agyErrorDetail = fmt.Sprintf("Could not remove managed Antigravity directory: %v", err)
		st := s.buildAntigravityBinaryStateLocked(ctx)
		s.agyMu.Unlock()
		s.maybeBroadcastAntigravityBinaryState(st)
		return st, newBinaryOpError("remove_failed", st.ErrorDetail, err)
	}

	s.invalidateAgyProbeCacheUnder(managedRoot)

	s.agyMu.Lock()
	if s.agyCfg.Mode == BinaryModeManaged {
		s.agyCfg.Mode = BinaryModeAuto
	}
	s.agyPhase = BinaryPhaseIdle
	s.agyOperationID = ""
	s.agyTargetVersion = ""
	s.agyDownloaded = 0
	s.agyTotalBytes = 0
	s.agyProgressLine = ""
	s.agyErrorKind = ""
	s.agyErrorDetail = ""
	_ = s.saveAntigravityBinaryConfigLocked()
	st := s.buildAntigravityBinaryStateLocked(ctx)
	s.agyMu.Unlock()

	s.maybeBroadcastAntigravityBinaryState(st)
	return st, nil
}

func (s *Service) runAntigravityInstallWorker(
	opCtx context.Context,
	opID string,
	opts CodexInstallOptions,
	preAsset *AntigravityReleaseAsset,
	managedRoot string,
	inPlaceRealPath string,
	inPlaceExecPath string,
) {
	defer func() {
		s.agyMu.Lock()
		if s.agyOperationID == opID {
			s.agyOpCancel = nil
		}
		s.agyMu.Unlock()
	}()

	failOrCancel := func(err error) {
		ctxErr := opCtx.Err()
		s.agyMu.Lock()
		if s.agyOperationID != opID {
			s.agyMu.Unlock()
			return
		}
		if ctxErr != nil || errors.Is(err, context.Canceled) {
			s.agyPhase = BinaryPhaseCancelled
			s.agyErrorKind = "cancelled"
			s.agyErrorDetail = "Installation cancelled. The previous runtime is unchanged."
		} else {
			s.agyPhase = BinaryPhaseFailed
			var opErr *BinaryOpError
			if errors.As(err, &opErr) {
				s.agyErrorKind = opErr.Kind
				s.agyErrorDetail = opErr.Detail
			} else {
				s.agyErrorKind = "install_failed"
				s.agyErrorDetail = err.Error()
			}
		}
		s.agyProgressLine = ""
		st := s.buildAntigravityBinaryStateLocked(context.Background())
		s.agyMu.Unlock()
		s.maybeBroadcastAntigravityBinaryState(st)
	}

	asset := preAsset
	if asset == nil || (opts.Version != "" && asset.Version != opts.Version) {
		fetched, err := s.fetchLatestAntigravityRelease(opCtx)
		if err != nil {
			failOrCancel(err)
			return
		}
		asset = fetched
	}

	if err := validateVersionString(asset.Version); err != nil {
		failOrCancel(newBinaryOpError("verify_failed", fmt.Sprintf("Invalid Antigravity release version %q.", asset.Version), err))
		return
	}

	s.agyMu.Lock()
	if s.agyOperationID == opID {
		s.agyTargetVersion = asset.Version
		s.agyTotalBytes = asset.ArchiveBytes
		s.agyCachedLatest = asset.Version
		cp := *asset
		s.agyCachedAsset = &cp
	}
	s.agyMu.Unlock()
	s.broadcastCurrentAntigravityBinaryState(context.Background())

	baseEnv, _ := s.buildBaseEnvironment(opCtx)

	// Fast path for managed install when exact release already exists on disk.
	if inPlaceRealPath == "" && !opts.Reinstall {
		destDir := filepath.Join(managedRoot, asset.Version)
		if _, statErr := os.Stat(destDir); statErr == nil {
			if existing, err := s.verifyCompleteAntigravityManagedRelease(opCtx, destDir, asset.Version, asset.SHA512, asset.SHA256, baseEnv); err == nil && existing.Valid {
				if err := atomicWriteActiveVersion(managedRoot, asset.Version); err != nil {
					failOrCancel(newBinaryOpError("install_failed", fmt.Sprintf("Activate Antigravity %s: %v", asset.Version, err), err))
					return
				}
				s.pruneSupersededAntigravityVersions(managedRoot, asset.Version)
				s.finishAntigravityInstallSuccess(opID, asset, managedRoot)
				return
			}
		}
	}

	stageParent := managedRoot
	if inPlaceRealPath != "" {
		stageParent = antigravityStagingRootDir(s.stateDir)
	}
	if err := os.MkdirAll(stageParent, 0700); err != nil {
		failOrCancel(newBinaryOpError("install_failed", fmt.Sprintf("Create staging root: %v", err), err))
		return
	}
	if inPlaceRealPath != "" {
		defer func() {
			_ = os.Remove(stageParent)
		}()
	}

	// Disk free-space check (1.25 GiB for full production CLI, scaled down for small test fixtures).
	requiredBytes := uint64(antigravityDefaultRequiredDiskBytes)
	if asset.ArchiveBytes > 0 && asset.ArchiveBytes < 64*1024*1024 {
		requiredBytes = uint64(asset.ArchiveBytes)*2 + 16*1024*1024
	}
	if os.Getenv("KONG_SKIP_DISK_SPACE_CHECK") != "1" {
		if avail, ok := availableDiskBytes(stageParent); ok && avail < requiredBytes {
			needMiB := (requiredBytes + 1024*1024 - 1) / (1024 * 1024)
			failOrCancel(newBinaryOpError("download_failed", fmt.Sprintf("Antigravity needs at least %d MiB of free disk space to install.", needMiB), nil))
			return
		}
	}

	stagingDir, err := os.MkdirTemp(stageParent, ".install-*")
	if err != nil {
		failOrCancel(newBinaryOpError("install_failed", fmt.Sprintf("Create staging directory: %v", err), err))
		return
	}
	defer os.RemoveAll(stagingDir)

	archivePath := filepath.Join(stagingDir, "download.pkg")
	runtimeDir := filepath.Join(stagingDir, "runtime")
	if err := os.MkdirAll(runtimeDir, 0755); err != nil {
		failOrCancel(newBinaryOpError("install_failed", fmt.Sprintf("Create runtime directory: %v", err), err))
		return
	}

	if err := s.downloadAndVerifyAntigravityAsset(opCtx, opID, asset, archivePath); err != nil {
		failOrCancel(err)
		return
	}

	s.setAntigravityBinaryPhase(opID, BinaryPhaseExtracting, "")
	exeName := asset.ExecutableName
	if exeName == "" {
		if runtime.GOOS == "windows" {
			exeName = "agy.exe"
		} else {
			exeName = "antigravity"
		}
	}
	extractedExe, exeBytes, err := extractAntigravityArchive(opCtx, archivePath, runtimeDir, asset.Format, exeName)
	if err != nil {
		failOrCancel(err)
		return
	}
	_ = os.Remove(archivePath)

	s.setAntigravityBinaryPhase(opID, BinaryPhaseVerifying, "")
	if err := verifyAntigravityACP(opCtx, extractedExe, "", asset.Version, s.version, baseEnv); err != nil {
		failOrCancel(err)
		return
	}

	// Single-copy in-place update over an adopted standalone PATH binary (such as ~/.local/bin/agy).
	if inPlaceRealPath != "" {
		if err := atomicReplaceExecutableFile(extractedExe, inPlaceRealPath); err != nil {
			failOrCancel(newBinaryOpError("install_failed", fmt.Sprintf("Update %s in place: %v", inPlaceRealPath, err), err))
			return
		}
		s.invalidateAgyProbeCacheUnder(inPlaceRealPath)
		if inPlaceExecPath != "" {
			s.invalidateAgyProbeCacheUnder(inPlaceExecPath)
		}
		probeTarget := inPlaceExecPath
		if probeTarget == "" {
			probeTarget = inPlaceRealPath
		}
		s.recordVerifiedAgyProbe(probeTarget, inPlaceRealPath, asset.Version)
		s.finishAntigravityInstallSuccess(opID, asset, "")
		return
	}

	completeData, err := json.MarshalIndent(agyManagedCompleteRecord{
		Version:         asset.Version,
		Target:          asset.Target,
		SHA512:          asset.SHA512,
		SHA256:          asset.SHA256,
		ExecutableName:  filepath.Base(extractedExe),
		ExecutableBytes: exeBytes,
	}, "", "  ")
	if err != nil {
		failOrCancel(err)
		return
	}
	if err := os.WriteFile(filepath.Join(runtimeDir, antigravityManagedCompleteFile), append(completeData, '\n'), 0600); err != nil {
		failOrCancel(newBinaryOpError("install_failed", fmt.Sprintf("Write install marker: %v", err), err))
		return
	}

	destDir := filepath.Join(managedRoot, asset.Version)
	var backupDir string
	if _, statErr := os.Stat(destDir); statErr == nil {
		tmpBackup, bErr := os.MkdirTemp(managedRoot, ".backup-*")
		if bErr != nil {
			failOrCancel(bErr)
			return
		}
		_ = os.RemoveAll(tmpBackup)
		if rErr := os.Rename(destDir, tmpBackup); rErr != nil {
			failOrCancel(newBinaryOpError("install_failed", fmt.Sprintf("Replace existing version %s: %v", asset.Version, rErr), rErr))
			return
		}
		backupDir = tmpBackup
	}

	if err := os.Rename(runtimeDir, destDir); err != nil {
		if backupDir != "" {
			_ = os.Rename(backupDir, destDir)
		}
		failOrCancel(newBinaryOpError("install_failed", fmt.Sprintf("Promote version %s: %v", asset.Version, err), err))
		return
	}
	if backupDir != "" {
		_ = os.RemoveAll(backupDir)
	}

	if err := atomicWriteActiveVersion(managedRoot, asset.Version); err != nil {
		failOrCancel(newBinaryOpError("install_failed", fmt.Sprintf("Activate Antigravity %s: %v", asset.Version, err), err))
		return
	}

	s.pruneSupersededAntigravityVersions(managedRoot, asset.Version)
	s.finishAntigravityInstallSuccess(opID, asset, managedRoot)
}

func atomicReplaceExecutableFile(srcExe, dstPath string) error {
	perm := os.FileMode(0755)
	if info, err := os.Stat(dstPath); err == nil && !info.IsDir() {
		if m := info.Mode().Perm(); m&0o111 != 0 {
			perm = m
		}
	}
	dir := filepath.Dir(dstPath)
	tmpFile, err := os.CreateTemp(dir, ".agy-update-*")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	defer func() {
		_ = os.Remove(tmpPath)
	}()

	in, err := os.Open(srcExe)
	if err != nil {
		_ = tmpFile.Close()
		return err
	}
	_, copyErr := io.Copy(tmpFile, in)
	_ = in.Close()
	if copyErr != nil {
		_ = tmpFile.Close()
		return copyErr
	}
	if err := tmpFile.Chmod(perm); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Close(); err != nil {
		return err
	}
	return os.Rename(tmpPath, dstPath)
}

func isDirectoryWritable(dir string) bool {
	if strings.TrimSpace(dir) == "" {
		return false
	}
	f, err := os.CreateTemp(dir, ".kong-agy-writecheck-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}

func (s *Service) pruneSupersededAntigravityVersions(managedRoot, keepVersion string) {
	entries, err := os.ReadDir(managedRoot)
	if err != nil {
		return
	}
	s.agyMu.Lock()
	leased := make(map[string]bool, len(s.agyLeases))
	for dir, n := range s.agyLeases {
		if n > 0 {
			leased[filepath.Clean(dir)] = true
		}
	}
	s.agyMu.Unlock()

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if name == keepVersion || strings.HasPrefix(name, ".") {
			continue
		}
		full := filepath.Clean(filepath.Join(managedRoot, name))
		if leased[full] {
			continue
		}
		_ = os.RemoveAll(full)
	}
}

func (s *Service) finishAntigravityInstallSuccess(opID string, asset *AntigravityReleaseAsset, managedRoot string) {
	if managedRoot != "" {
		s.invalidateAgyProbeCacheUnder(managedRoot)
	}

	s.agyMu.Lock()
	if s.agyOperationID != opID || s.agyPhase == BinaryPhaseCancelled {
		s.agyMu.Unlock()
		return
	}
	s.agyCachedLatest = asset.Version
	cp := *asset
	s.agyCachedAsset = &cp
	if s.agyLastCheckedAt == 0 {
		s.agyLastCheckedAt = time.Now().UnixMilli()
	}
	s.agyPhase = BinaryPhaseSucceeded
	s.agyProgressLine = ""
	s.agyErrorKind = ""
	s.agyErrorDetail = ""
	if asset.ArchiveBytes > 0 {
		s.agyDownloaded = asset.ArchiveBytes
		s.agyTotalBytes = asset.ArchiveBytes
	}
	_ = s.saveAntigravityBinaryConfigLocked()
	st := s.buildAntigravityBinaryStateLocked(context.Background())
	s.agyMu.Unlock()

	s.maybeBroadcastAntigravityBinaryState(st)
}

func (s *Service) runAntigravityPackageUpdateWorker(
	opCtx context.Context,
	opID string,
	binPath string,
	args []string,
	desc string,
	env []string,
) {
	defer func() {
		s.agyMu.Lock()
		if s.agyOperationID == opID {
			s.agyOpCancel = nil
		}
		s.agyMu.Unlock()
	}()

	cmd := exec.CommandContext(opCtx, binPath, args...)
	hideCmdWindow(cmd)
	cmd.Env = env
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		s.finishAntigravityPackageUpdateErr(opCtx, opID, desc, err)
		return
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		s.finishAntigravityPackageUpdateErr(opCtx, opID, desc, err)
		return
	}
	if err := cmd.Start(); err != nil {
		s.finishAntigravityPackageUpdateErr(opCtx, opID, desc, err)
		return
	}

	linesCh := make(chan string, 32)
	scanStream := func(r io.Reader) {
		scanner := bufio.NewScanner(r)
		scanner.Buffer(make([]byte, 0, 16*1024), 128*1024)
		for scanner.Scan() {
			line := cleanTerminalProgressLine(scanner.Text())
			if line != "" {
				select {
				case linesCh <- line:
				default:
				}
			}
		}
	}

	doneStreams := make(chan struct{})
	go func() {
		defer close(doneStreams)
		subDone := make(chan struct{}, 2)
		go func() { scanStream(stdoutPipe); subDone <- struct{}{} }()
		go func() { scanStream(stderrPipe); subDone <- struct{}{} }()
		<-subDone
		<-subDone
	}()

	lastLine := ""
	lastEmit := time.Time{}
drainLoop:
	for {
		select {
		case line := <-linesCh:
			lastLine = line
			if time.Since(lastEmit) >= agentProgressThrottle {
				lastEmit = time.Now()
				s.setAntigravityBinaryPhase(opID, BinaryPhaseUpdating, line)
			}
		case <-doneStreams:
			break drainLoop
		}
	}

	waitErr := cmd.Wait()
	if waitErr != nil {
		if lastLine != "" {
			waitErr = fmt.Errorf("%w (%s)", waitErr, lastLine)
		}
		s.finishAntigravityPackageUpdateErr(opCtx, opID, desc, waitErr)
		return
	}

	s.invalidateAllAgyProbeCache()

	s.agyMu.Lock()
	if s.agyOperationID == opID {
		s.agyPhase = BinaryPhaseSucceeded
		s.agyProgressLine = ""
		s.agyErrorKind = ""
		s.agyErrorDetail = ""
		st := s.buildAntigravityBinaryStateLocked(context.Background())
		_ = s.saveAntigravityBinaryConfigLocked()
		s.agyMu.Unlock()
		s.maybeBroadcastAntigravityBinaryState(st)
		return
	}
	s.agyMu.Unlock()
}

func (s *Service) finishAntigravityPackageUpdateErr(opCtx context.Context, opID, desc string, err error) {
	ctxErr := opCtx.Err()
	s.agyMu.Lock()
	if s.agyOperationID != opID || s.agyPhase == BinaryPhaseCancelled {
		s.agyMu.Unlock()
		return
	}
	if ctxErr != nil || errors.Is(err, context.Canceled) {
		s.agyPhase = BinaryPhaseCancelled
		s.agyErrorKind = "cancelled"
		s.agyErrorDetail = "Update cancelled."
	} else {
		s.agyPhase = BinaryPhaseFailed
		s.agyErrorKind = "update_command_failed"
		s.agyErrorDetail = fmt.Sprintf("Failed running %q: %v", desc, err)
	}
	s.agyProgressLine = ""
	st := s.buildAntigravityBinaryStateLocked(context.Background())
	s.agyMu.Unlock()
	s.maybeBroadcastAntigravityBinaryState(st)
}

func (s *Service) setAntigravityBinaryPhase(opID, phase, progressLine string) {
	s.agyMu.Lock()
	if s.agyOperationID != opID || s.agyPhase == BinaryPhaseCancelled {
		s.agyMu.Unlock()
		return
	}
	s.agyPhase = phase
	if progressLine != "" {
		s.agyProgressLine = progressLine
	}
	st := s.buildAntigravityBinaryStateLocked(context.Background())
	s.agyMu.Unlock()
	s.maybeBroadcastAntigravityBinaryState(st)
}

func (s *Service) downloadAndVerifyAntigravityAsset(ctx context.Context, opID string, asset *AntigravityReleaseAsset, archivePath string) error {
	if strings.TrimSpace(asset.URL) == "" {
		return newBinaryOpError("download_failed", "Missing download URL for Antigravity CLI.", nil)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, asset.URL, nil)
	if err != nil {
		return newBinaryOpError("download_failed", fmt.Sprintf("Invalid download URL: %v", err), err)
	}
	req.Header.Set("User-Agent", "kong/"+s.version)

	resp, err := s.httpClientOrDefault().Do(req)
	if err != nil {
		return newBinaryOpError("download_failed", fmt.Sprintf("Antigravity download failed: %v", err), err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return newBinaryOpError("download_failed", fmt.Sprintf("Download server returned HTTP %d.", resp.StatusCode), nil)
	}

	totalBytes := asset.ArchiveBytes
	if totalBytes <= 0 && resp.ContentLength > 0 {
		totalBytes = resp.ContentLength
	}
	if totalBytes > 0 {
		s.agyMu.Lock()
		if s.agyOperationID == opID {
			s.agyTotalBytes = totalBytes
		}
		s.agyMu.Unlock()
	}

	outFile, err := os.OpenFile(archivePath, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		return newBinaryOpError("download_failed", fmt.Sprintf("Create archive file: %v", err), err)
	}
	defer outFile.Close()

	var hasher hash.Hash
	expectedHex := ""
	if s512 := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(asset.SHA512), "sha512:")); s512 != "" {
		hasher = sha512.New()
		expectedHex = s512
	} else if s256 := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(asset.SHA256), "sha256:")); s256 != "" {
		hasher = sha256.New()
		expectedHex = s256
	} else {
		return newBinaryOpError("checksum_mismatch", "Antigravity release metadata is missing a cryptographic checksum.", nil)
	}

	maxAllowed := int64(antigravityMaxDownloadBytes)
	if asset.ArchiveBytes > 0 {
		maxAllowed = asset.ArchiveBytes
	}

	buf := make([]byte, 64*1024)
	var downloaded int64
	lastEmit := time.Time{}

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			chunk := buf[:n]
			downloaded += int64(n)
			if downloaded > maxAllowed {
				return newBinaryOpError("checksum_mismatch", "The Antigravity download exceeded its allowed size.", nil)
			}
			if _, wErr := outFile.Write(chunk); wErr != nil {
				return newBinaryOpError("download_failed", fmt.Sprintf("Write archive file: %v", wErr), wErr)
			}
			_, _ = hasher.Write(chunk)

			if time.Since(lastEmit) >= agentProgressThrottle || (totalBytes > 0 && downloaded >= totalBytes) {
				lastEmit = time.Now()
				s.agyMu.Lock()
				if s.agyOperationID == opID && s.isAgyPhaseActiveLocked() {
					s.agyDownloaded = downloaded
					if totalBytes > 0 {
						s.agyTotalBytes = totalBytes
					}
					st := s.buildAntigravityBinaryStateLocked(context.Background())
					s.agyMu.Unlock()
					s.maybeBroadcastAntigravityBinaryState(st)
				} else {
					s.agyMu.Unlock()
				}
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return newBinaryOpError("download_failed", fmt.Sprintf("Interrupted reading Antigravity archive: %v", readErr), readErr)
		}
	}

	if err := outFile.Sync(); err != nil {
		return newBinaryOpError("download_failed", fmt.Sprintf("Flush archive file: %v", err), err)
	}
	if asset.ArchiveBytes > 0 && downloaded != asset.ArchiveBytes {
		return newBinaryOpError("checksum_mismatch", fmt.Sprintf("Downloaded archive size %d bytes does not match expected %d bytes.", downloaded, asset.ArchiveBytes), nil)
	}
	if actualHex := hex.EncodeToString(hasher.Sum(nil)); actualHex != expectedHex {
		return newBinaryOpError("checksum_mismatch", "The Antigravity download failed its checksum verification. Nothing was installed.", nil)
	}
	return nil
}

func extractAntigravityArchive(ctx context.Context, archivePath, destDir, format, expectedExeName string) (string, int64, error) {
	if format == "executable" {
		targetPath := filepath.Join(destDir, expectedExeName)
		in, err := os.Open(archivePath)
		if err != nil {
			return "", 0, newBinaryOpError("extract_failed", fmt.Sprintf("Open executable download: %v", err), err)
		}
		defer in.Close()
		out, err := os.OpenFile(targetPath, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0755)
		if err != nil {
			return "", 0, newBinaryOpError("extract_failed", fmt.Sprintf("Create executable file: %v", err), err)
		}
		written, copyErr := io.Copy(out, io.LimitReader(in, antigravityMaxExecutableBytes+1))
		closeErr := out.Close()
		if copyErr != nil {
			return "", 0, newBinaryOpError("extract_failed", fmt.Sprintf("Write executable file: %v", copyErr), copyErr)
		}
		if closeErr != nil {
			return "", 0, newBinaryOpError("extract_failed", fmt.Sprintf("Close executable file: %v", closeErr), closeErr)
		}
		if written <= 0 || written > antigravityMaxExecutableBytes {
			return "", 0, newBinaryOpError("extract_failed", "The Antigravity executable exceeded its size limit.", nil)
		}
		return targetPath, written, nil
	}

	f, err := os.Open(archivePath)
	if err != nil {
		return "", 0, newBinaryOpError("extract_failed", fmt.Sprintf("Open archive: %v", err), err)
	}
	defer f.Close()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return "", 0, newBinaryOpError("extract_failed", fmt.Sprintf("Invalid gzip stream: %v", err), err)
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	var extractedPath string
	var extractedBytes int64
	var regCount int

	for {
		if err := ctx.Err(); err != nil {
			return "", 0, err
		}
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", 0, newBinaryOpError("extract_failed", fmt.Sprintf("Read tar entry: %v", err), err)
		}
		cleanRel, ok := sanitizeTarRelPath(hdr.Name)
		if !ok {
			return "", 0, newBinaryOpError("extract_failed", fmt.Sprintf("The Antigravity archive contains an unsafe path %q.", hdr.Name), nil)
		}
		if cleanRel == "." && hdr.Typeflag == tar.TypeDir {
			continue
		}
		if hdr.Typeflag != tar.TypeReg {
			return "", 0, newBinaryOpError("extract_failed", "The Antigravity archive must contain one regular executable.", nil)
		}
		regCount++
		if regCount > 1 || cleanRel != expectedExeName {
			return "", 0, newBinaryOpError("extract_failed", fmt.Sprintf("The Antigravity archive must contain solely %q (got %q).", expectedExeName, cleanRel), nil)
		}
		if hdr.Size <= 0 || hdr.Size > antigravityMaxExecutableBytes {
			return "", 0, newBinaryOpError("extract_failed", "The Antigravity executable exceeded its size limit.", nil)
		}

		targetPath := filepath.Join(destDir, expectedExeName)
		out, err := os.OpenFile(targetPath, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0755)
		if err != nil {
			return "", 0, newBinaryOpError("extract_failed", fmt.Sprintf("Create executable: %v", err), err)
		}
		written, copyErr := io.CopyN(out, tr, hdr.Size)
		closeErr := out.Close()
		if copyErr != nil && copyErr != io.EOF {
			return "", 0, newBinaryOpError("extract_failed", fmt.Sprintf("Extract executable: %v", copyErr), copyErr)
		}
		if written != hdr.Size {
			return "", 0, newBinaryOpError("extract_failed", "Truncated Antigravity executable in archive.", nil)
		}
		if closeErr != nil {
			return "", 0, newBinaryOpError("extract_failed", fmt.Sprintf("Close executable: %v", closeErr), closeErr)
		}
		if runtime.GOOS != "windows" {
			_ = os.Chmod(targetPath, 0755)
		}
		extractedPath = targetPath
		extractedBytes = written
	}

	if regCount != 1 || extractedPath == "" {
		return "", 0, newBinaryOpError("extract_failed", "The Antigravity archive must contain one regular executable.", nil)
	}
	return extractedPath, extractedBytes, nil
}

func resolveLinuxCABundlePath(baseEnv []string) string {
	if runtime.GOOS != "linux" {
		return ""
	}
	var nixCert string
	for _, kv := range baseEnv {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		switch k {
		case "SSL_CERT_FILE", "SSL_CERT_DIR":
			if strings.TrimSpace(v) != "" {
				return ""
			}
		case "NIX_SSL_CERT_FILE":
			nixCert = strings.TrimSpace(v)
		}
	}
	for _, cand := range []string{
		nixCert,
		"/etc/ssl/certs/ca-bundle.crt",
		"/etc/ssl/certs/ca-certificates.crt",
		"/etc/pki/tls/certs/ca-bundle.crt",
		"/etc/ssl/cert.pem",
	} {
		if cand != "" && filepath.IsAbs(cand) {
			if st, err := os.Stat(cand); err == nil && !st.IsDir() {
				return cand
			}
		}
	}
	return ""
}

func buildIsolatedAntigravityEnv(baseEnv []string, geminiHome, tmpDir, harnessPath string) []string {
	out := make([]string, 0, len(baseEnv)+9)
	for _, kv := range baseEnv {
		k, _, _ := strings.Cut(kv, "=")
		if scrubbedAntigravityEnvKeys[strings.ToUpper(k)] {
			continue
		}
		out = append(out, kv)
	}
	browserSuppress := "/usr/bin/true"
	if runtime.GOOS == "windows" {
		browserSuppress = "cmd /c exit 0"
	} else if _, err := os.Stat(browserSuppress); err != nil {
		browserSuppress = "true"
	}
	if caBundle := resolveLinuxCABundlePath(baseEnv); caBundle != "" {
		out = append(out, "SSL_CERT_FILE="+caBundle)
	}
	out = append(out,
		"GEMINI_HOME="+geminiHome,
		"AGY_ACP_FORCE_FILE_STORAGE=1",
		"BROWSER="+browserSuppress,
		"PYTHONUNBUFFERED=1",
		"ELECTRON_RUN_AS_NODE=1",
	)
	if runtime.GOOS == "windows" {
		out = replaceOrSetEnv(out, "TEMP", tmpDir)
		out = replaceOrSetEnv(out, "TMP", tmpDir)
	} else {
		out = replaceOrSetEnv(out, "TMPDIR", tmpDir)
	}
	if harnessPath != "" {
		out = append(out, "ANTIGRAVITY_HARNESS_PATH="+harnessPath)
	}
	return out
}

type agyACPInitResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id"`
	Error   *map[string]any `json:"error,omitempty"`
	Result  *struct {
		ProtocolVersion   int `json:"protocolVersion"`
		AgentCapabilities struct {
			LoadSession         bool `json:"loadSession"`
			SessionCapabilities struct {
				Resume map[string]any `json:"resume"`
			} `json:"sessionCapabilities"`
			Auth *struct {
				Logout map[string]any `json:"logout"`
			} `json:"auth,omitempty"`
		} `json:"agentCapabilities"`
		AgentInfo struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"agentInfo"`
		AuthMethods []struct {
			ID string `json:"id"`
		} `json:"authMethods"`
	} `json:"result,omitempty"`
}

func runAntigravityACPInitialize(ctx context.Context, exePath, harnessPath, clientVersion string, baseEnv []string) (response *agyACPInitResponse, stderrText string, err error) {
	verifyDir, err := os.MkdirTemp("", "kong-agy-acp-*")
	if err != nil {
		return nil, "", err
	}
	defer os.RemoveAll(verifyDir)

	geminiHome := filepath.Join(verifyDir, "gemini")
	acpDir := filepath.Join(geminiHome, "antigravity-acp")
	tmpDir := filepath.Join(verifyDir, "tmp")
	for _, d := range []string{geminiHome, acpDir, tmpDir} {
		if err := os.MkdirAll(d, 0700); err != nil {
			return nil, "", err
		}
	}

	var args []string
	if harnessPath == "" {
		args = []string{"acp", "--gemini-dir", geminiHome, "--app-data-dir", "antigravity-acp"}
	} else if runtime.GOOS == "linux" {
		args = []string{"--uid="}
	}

	cmd := exec.CommandContext(ctx, exePath, args...)
	hideCmdWindow(cmd)
	cmd.Dir = verifyDir
	cmd.Env = buildIsolatedAntigravityEnv(baseEnv, geminiHome, tmpDir, harnessPath)
	// A runtime child can inherit stderr and keep its copy goroutine alive.
	cmd.WaitDelay = time.Second

	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		return nil, "", err
	}
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, "", err
	}
	stderrBuf := newStderrTail(64 * 1024)
	cmd.Stderr = stderrBuf

	if err := cmd.Start(); err != nil {
		return nil, "", err
	}
	waited := false
	finishCmd := func(kill bool) {
		if waited {
			return
		}
		waited = true
		if kill && cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}
	defer finishCmd(true)

	clientInfo := antigravityClientInfo(clientVersion)
	initReq := map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": 2,
			"info":            clientInfo,
			"capabilities":    map[string]any{},
			"clientCapabilities": map[string]any{
				"fs":       map[string]any{"readTextFile": false, "writeTextFile": false},
				"terminal": false,
				"session":  map[string]any{"notices": map[string]any{}, "compaction": map[string]any{}},
			},
			"clientInfo": clientInfo,
		},
	}
	reqBytes, _ := json.Marshal(initReq)
	if _, err := stdinPipe.Write(append(reqBytes, '\n')); err != nil {
		_ = stdinPipe.Close()
		finishCmd(true)
		return nil, stderrBuf.Tail(), err
	}

	type readResult struct {
		resp *agyACPInitResponse
		err  error
	}
	resCh := make(chan readResult, 1)
	go func() {
		scanner := bufio.NewScanner(stdoutPipe)
		scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		for scanner.Scan() {
			line := bytes.TrimSpace(scanner.Bytes())
			if len(line) == 0 || line[0] != '{' {
				continue
			}
			var msg agyACPInitResponse
			if json.Unmarshal(line, &msg) == nil && msg.Result != nil {
				resCh <- readResult{resp: &msg}
				return
			}
		}
		if err := scanner.Err(); err != nil {
			resCh <- readResult{err: err}
			return
		}
		resCh <- readResult{err: io.EOF}
	}()

	select {
	case <-ctx.Done():
		_ = stdinPipe.Close()
		finishCmd(true)
		return nil, stderrBuf.Tail(), ctx.Err()
	case r := <-resCh:
		_ = stdinPipe.Close()
		// When stdout hit EOF/error, let cmd.Wait flush os/exec's stderr copy goroutine
		// before reading stderrBuf.Tail() (bounded by CommandContext's deadline).
		finishCmd(r.err == nil)
		return r.resp, stderrBuf.Tail(), r.err
	}
}

func verifyAntigravityACP(ctx context.Context, exePath, harnessPath, expectedVersion, clientVersion string, baseEnv []string) error {
	vCtx, cancel := context.WithTimeout(ctx, antigravityACPVerifyTimeout)
	defer cancel()

	resp, stderrText, err := runAntigravityACPInitialize(vCtx, exePath, harnessPath, clientVersion, baseEnv)
	if err != nil || resp == nil || resp.Error != nil || resp.Result == nil {
		if strings.Contains(stderrText, "AF_INET6") || strings.Contains(stderrText, "enforce_kernel_ipv6_support") {
			return newBinaryOpError("ipv6_required", "Antigravity requires IPv6 socket support. Enable IPv6 in this environment (on WSL, remove ipv6.disable=1 from .wslconfig and run wsl --shutdown).", err)
		}
		if strings.Contains(stderrText, "page-size.cc") || strings.Contains(stderrText, "Compile-time page size does not match") {
			return newBinaryOpError("large_page_kernel", "Google's linux-arm64 Antigravity runtime requires a kernel with 4 KiB memory pages; this kernel uses larger pages (such as Asahi Linux or Raspberry Pi 5).", err)
		}
		return newBinaryOpError("verify_failed", "The downloaded Antigravity runtime could not start or answer ACP initialize.", err)
	}
	res := resp.Result
	expectedName := "Antigravity ACP Server"
	if harnessPath != "" {
		expectedName = "antigravity-acp"
	}
	gotVer := normalizeAntigravityVersionString(res.AgentInfo.Version)
	hasOAuth := false
	for _, m := range res.AuthMethods {
		if m.ID == "oauth-personal" {
			hasOAuth = true
			break
		}
	}
	hasResume := res.AgentCapabilities.SessionCapabilities.Resume != nil
	hasLogout := res.AgentCapabilities.Auth != nil && res.AgentCapabilities.Auth.Logout != nil
	if res.AgentInfo.Name != expectedName ||
		(expectedVersion != "" && gotVer != expectedVersion) ||
		(res.ProtocolVersion != 1 && res.ProtocolVersion != 2) ||
		!res.AgentCapabilities.LoadSession ||
		!hasResume ||
		!hasLogout ||
		!hasOAuth {
		return newBinaryOpError("verify_failed", fmt.Sprintf("The downloaded runtime did not identify as Google Antigravity %s (got %q %q).", expectedVersion, res.AgentInfo.Name, res.AgentInfo.Version), nil)
	}
	return nil
}

func normalizeAntigravityVersionString(raw string) string {
	trimmed := strings.TrimSpace(raw)
	trimmed = strings.TrimPrefix(trimmed, "v")
	trimmed = strings.TrimPrefix(trimmed, "V")
	trimmed = strings.TrimPrefix(trimmed, "agy_acp_server_")
	if sv, ok := parseSemverToken(trimmed); ok {
		return sv.Raw
	}
	return trimmed
}

func parseAntigravityVersionOutput(raw string) Semver {
	for _, tok := range strings.Fields(raw) {
		cand := strings.TrimPrefix(strings.TrimSpace(tok), "agy_acp_server_")
		if slash := strings.IndexByte(cand, '/'); slash >= 0 && slash+1 < len(cand) {
			cand = cand[slash+1:]
		}
		if sv, ok := parseSemverToken(cand); ok {
			return sv
		}
	}
	return Semver{}
}

func classifyAntigravityCompatibility(sv Semver) (compat, mode string) {
	if !sv.Known {
		return "unavailable", ""
	}
	if sv.Major >= 2 {
		return "legacy", "acp"
	}
	if sv.AtLeast(1, 5, 0) {
		return "supported", "acp"
	}
	return "legacy", "acp"
}

func (s *Service) effectiveAntigravityReleaseFeedURL() string {
	if strings.TrimSpace(s.agyReleaseFeedURL) != "" {
		return strings.TrimSpace(s.agyReleaseFeedURL)
	}
	return strings.TrimSpace(os.Getenv("KONG_ANTIGRAVITY_RELEASE_FEED_URL"))
}

func (s *Service) fetchLatestAntigravityRelease(ctx context.Context) (*AntigravityReleaseAsset, error) {
	musl := detectHostMusl(runtime.GOOS, runtime.GOARCH)
	target, _, _, exeName, format, ok := antigravityTargetSpec(runtime.GOOS, runtime.GOARCH, musl)
	if !ok && s.effectiveAntigravityReleaseFeedURL() == "" {
		return nil, newBinaryOpError("unsupported_platform", fmt.Sprintf("Google does not publish an Antigravity CLI runtime for %s/%s.", runtime.GOOS, runtime.GOARCH), nil)
	}

	feedURL := s.effectiveAntigravityReleaseFeedURL()
	customFeed := feedURL != ""
	if !customFeed {
		feedURL = antigravityManifestBaseURL + "/" + target + ".json"
	}

	reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, feedURL, nil)
	if err != nil {
		return nil, newBinaryOpError("check_failed", fmt.Sprintf("Invalid Antigravity manifest URL: %v", err), err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "kong/"+s.version)

	resp, err := s.httpClientOrDefault().Do(req)
	if err != nil {
		return nil, newBinaryOpError("check_failed", fmt.Sprintf("Failed to check latest Antigravity release: %v", err), err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1024*1024))
	if err != nil {
		return nil, newBinaryOpError("check_failed", fmt.Sprintf("Read Antigravity manifest response: %v", err), err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, newBinaryOpError("check_failed", fmt.Sprintf("Antigravity manifest server returned HTTP %d.", resp.StatusCode), nil)
	}

	if customFeed {
		if parsed, ok := parseCustomAntigravityFeed(body, target, exeName, format); ok {
			return parsed, nil
		}
		return nil, newBinaryOpError("check_failed", "Custom Antigravity release feed returned invalid metadata.", nil)
	}

	if parsed, ok := ParseOfficialAntigravityManifest(body, runtime.GOOS, runtime.GOARCH, musl); ok {
		return parsed, nil
	}
	return nil, newBinaryOpError("check_failed", "Official Antigravity manifest returned invalid or unsupported release metadata.", nil)
}

func isAntigravityNativeCLI(candidates ...string) bool {
	for _, c := range candidates {
		base := strings.ToLower(filepath.Base(strings.TrimSpace(c)))
		if agyNativeCLINames[base] {
			return true
		}
	}
	return false
}

func legacyHarnessSiblingName() string {
	if runtime.GOOS == "windows" {
		return "localharness_external.exe"
	}
	return "localharness_external"
}

func (s *Service) verifyCompleteAntigravityManagedRelease(
	_ context.Context,
	versionDir string,
	expectedVersion string,
	expectedSHA512 string,
	expectedSHA256 string,
	_ []string,
) (resolvedCandidate, error) {
	completeData, err := os.ReadFile(filepath.Join(versionDir, antigravityManagedCompleteFile))
	if err != nil {
		return resolvedCandidate{}, err
	}
	var rec agyManagedCompleteRecord
	if err := json.Unmarshal(completeData, &rec); err != nil {
		return resolvedCandidate{}, err
	}
	if rec.Version != expectedVersion || rec.ExecutableName == "" || rec.ExecutableBytes <= 0 {
		return resolvedCandidate{}, errors.New("managed antigravity record mismatch")
	}
	if expectedSHA512 != "" && rec.SHA512 != "" && !strings.EqualFold(rec.SHA512, expectedSHA512) {
		return resolvedCandidate{}, errors.New("managed antigravity sha512 mismatch")
	}
	if expectedSHA256 != "" && rec.SHA256 != "" && !strings.EqualFold(rec.SHA256, expectedSHA256) {
		return resolvedCandidate{}, errors.New("managed antigravity sha256 mismatch")
	}
	exePath := filepath.Join(versionDir, filepath.Base(rec.ExecutableName))
	info, err := os.Stat(exePath)
	if err != nil || info.IsDir() || info.Size() != rec.ExecutableBytes {
		return resolvedCandidate{}, errors.New("managed antigravity binary missing or size mismatch")
	}
	if runtime.GOOS != "windows" && info.Mode()&0o111 == 0 {
		return resolvedCandidate{}, errors.New("managed antigravity binary is not executable")
	}
	sv, _ := parseSemverToken(rec.Version)
	compat, mode := classifyAntigravityCompatibility(sv)
	realExe := exePath
	if r, rErr := filepath.EvalSymlinks(exePath); rErr == nil {
		realExe = filepath.Clean(r)
	}
	return resolvedCandidate{
		Valid:          true,
		ExecutablePath: exePath,
		RealPath:       realExe,
		PackageRoot:    versionDir,
		Source:         BinarySourceManaged,
		Version:        sv,
		VersionRaw:     rec.Version,
		Compatibility:  compat,
		ProtocolMode:   mode,
	}, nil
}

func (s *Service) resolveAntigravityManagedCandidate(ctx context.Context, baseEnv []string) resolvedCandidate {
	managedRoot := antigravityManagedRootDir(s.stateDir)
	if managedRoot == "" {
		return resolvedCandidate{}
	}
	activeData, err := os.ReadFile(filepath.Join(managedRoot, antigravityManagedActiveFile))
	if err != nil {
		return resolvedCandidate{}
	}
	var active managedActiveRecord
	if err := json.Unmarshal(activeData, &active); err != nil || validateVersionString(active.Version) != nil {
		return resolvedCandidate{}
	}
	versionDir := filepath.Join(managedRoot, active.Version)
	cand, err := s.verifyCompleteAntigravityManagedRelease(ctx, versionDir, active.Version, "", "", baseEnv)
	if err != nil {
		return resolvedCandidate{}
	}
	return cand
}

func antigravityPathExecutableNames() []string {
	if runtime.GOOS == "windows" {
		return []string{"agy.exe", "agy.cmd", "agy.bat", "antigravity.exe", "agy_acp_server.exe"}
	}
	return []string{"agy", "antigravity", "agy_acp_server.par"}
}

func (s *Service) resolveAntigravityLocalCandidate(ctx context.Context, mergedPath string, baseEnv []string) resolvedCandidate {
	managedRoot := antigravityManagedRootDir(s.stateDir)
	absManaged, realManaged := "", ""
	if managedRoot != "" {
		absManaged, _ = filepath.Abs(managedRoot)
		if r, err := filepath.EvalSymlinks(absManaged); err == nil {
			realManaged = r
		}
	}

	dirs := splitPathList(mergedPath)
	for _, exeName := range antigravityPathExecutableNames() {
		for _, dir := range dirs {
			cand := filepath.Join(dir, exeName)
			if !isExecutableRegularFile(cand) {
				continue
			}
			absCand, err := filepath.Abs(cand)
			if err != nil {
				continue
			}
			absCand = filepath.Clean(absCand)
			realCand := absCand
			if r, err := filepath.EvalSymlinks(absCand); err == nil {
				realCand = filepath.Clean(r)
			}
			if absManaged != "" && (isPathInsideDir(absCand, absManaged) || (realManaged != "" && isPathInsideDir(realCand, absManaged)) || (realManaged != "" && isPathInsideDir(realCand, realManaged))) {
				continue
			}
			harnessPath := ""
			if !isAntigravityNativeCLI(absCand, realCand) {
				sibling := filepath.Join(filepath.Dir(realCand), legacyHarnessSiblingName())
				if !isExecutableRegularFile(sibling) {
					continue
				}
				harnessPath = sibling
			}
			sv, ok := s.probeAntigravityBinaryCached(ctx, absCand, realCand, harnessPath, baseEnv)
			if !ok || !sv.Known {
				continue
			}
			source, updateCmd, updateBin, updateArgs := detectAntigravityBinaryOwnership(absCand, realCand, mergedPath)
			compat, mode := classifyAntigravityCompatibility(sv)
			// Keep absCand intact so version-manager shims (e.g. mise/volta) dispatch by invoked name `agy`.
			return resolvedCandidate{
				Valid:          true,
				ExecutablePath: absCand,
				RealPath:       realCand,
				Source:         source,
				Version:        sv,
				VersionRaw:     sv.Raw,
				Compatibility:  compat,
				ProtocolMode:   mode,
				UpdateCommand:  updateCmd,
				UpdateBin:      updateBin,
				UpdateArgs:     updateArgs,
			}
		}
	}
	return resolvedCandidate{}
}

func (s *Service) customAntigravityCandidate(ctx context.Context, rawPath string, baseEnv []string) resolvedCandidate {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" {
		return resolvedCandidate{
			ErrorKind:   "custom_path_invalid",
			ErrorDetail: "No custom Antigravity binary path is configured.",
		}
	}
	expanded := expandUserPath(trimmed)
	absPath, err := filepath.Abs(expanded)
	if err != nil || !isExecutableRegularFile(absPath) {
		return resolvedCandidate{
			ExecutablePath: expanded,
			ErrorKind:      "custom_path_invalid",
			ErrorDetail:    fmt.Sprintf("Custom Antigravity executable not found or not executable: %s", trimmed),
		}
	}
	absPath = filepath.Clean(absPath)
	realPath := absPath
	if r, rErr := filepath.EvalSymlinks(absPath); rErr == nil {
		realPath = filepath.Clean(r)
	}
	harnessPath := ""
	if !isAntigravityNativeCLI(absPath, realPath) {
		sibling := filepath.Join(filepath.Dir(realPath), legacyHarnessSiblingName())
		if !isExecutableRegularFile(sibling) {
			return resolvedCandidate{
				ExecutablePath: absPath,
				RealPath:       realPath,
				ErrorKind:      "custom_path_invalid",
				ErrorDetail:    "Custom Antigravity ACP server requires an adjacent localharness_external executable (or use the standalone agy CLI).",
			}
		}
		harnessPath = sibling
	}
	sv, ok := s.probeAntigravityBinaryCached(ctx, absPath, realPath, harnessPath, baseEnv)
	if !ok || !sv.Known {
		return resolvedCandidate{
			ExecutablePath: absPath,
			RealPath:       realPath,
			ErrorKind:      "custom_path_invalid",
			ErrorDetail:    fmt.Sprintf("Custom executable did not report a valid Antigravity version: %s", trimmed),
		}
	}
	compat, mode := classifyAntigravityCompatibility(sv)
	return resolvedCandidate{
		Valid:          true,
		ExecutablePath: absPath,
		RealPath:       realPath,
		Source:         BinarySourceCustom,
		Version:        sv,
		VersionRaw:     sv.Raw,
		Compatibility:  compat,
		ProtocolMode:   mode,
	}
}

// pickAntigravityActiveCandidate enforces the single-copy takeover rule:
// when an external `agy` installation exists on PATH, Kong adopts it directly instead of keeping a second copy.
func pickAntigravityActiveCandidate(cfg CodexBinaryConfig, managed, local, custom resolvedCandidate) resolvedCandidate {
	if cfg.Mode == BinaryModeCustom {
		return custom
	}
	if local.Valid {
		return local
	}
	if managed.Valid {
		return managed
	}
	return resolvedCandidate{}
}

func (s *Service) reconcileAntigravitySingleCopyLocked(localCand resolvedCandidate) {
	if !localCand.Valid || s.agyCfg.Mode == BinaryModeCustom || s.isAgyPhaseActiveLocked() || s.activeAgyLeaseCountLocked() > 0 {
		return
	}
	managedRoot := antigravityManagedRootDir(s.stateDir)
	if managedRoot == "" {
		return
	}
	if _, err := os.Stat(managedRoot); err == nil {
		_ = os.RemoveAll(managedRoot)
		s.invalidateAgyProbeCacheUnder(managedRoot)
	}
}

func buildAgyFingerprintKey(execPath, realPath string) (string, bool) {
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

func (s *Service) recordVerifiedAgyProbe(execPath, realPath, versionRaw string) {
	key, ok := buildAgyFingerprintKey(execPath, realPath)
	if !ok || strings.TrimSpace(versionRaw) == "" {
		return
	}
	s.agyProbeMu.Lock()
	if len(s.agyProbeCache) >= antigravityMaxPersistedProbes {
		clear(s.agyProbeCache)
	}
	s.agyProbeCache[key] = persistedAgyProbe{
		RealPath:   realPath,
		VersionRaw: versionRaw,
		CheckedAt:  time.Now().UnixMilli(),
	}
	s.agyProbeMu.Unlock()
}

func (s *Service) probeAntigravityBinaryCached(ctx context.Context, execPath, realPath, harnessPath string, baseEnv []string) (Semver, bool) {
	key, ok := buildAgyFingerprintKey(execPath, realPath)
	if !ok {
		return Semver{}, false
	}

	s.agyProbeMu.Lock()
	cached, hit := s.agyProbeCache[key]
	s.agyProbeMu.Unlock()
	if hit && cached.VersionRaw != "" {
		if sv, valid := parseSemverToken(cached.VersionRaw); valid {
			return sv, true
		}
	}

	s.agyProbeCount.Add(1)
	sv := probeAntigravityVersionOnce(ctx, execPath, harnessPath, s.version, baseEnv)
	if !sv.Known {
		return Semver{}, false
	}

	s.agyProbeMu.Lock()
	if len(s.agyProbeCache) >= antigravityMaxPersistedProbes {
		clear(s.agyProbeCache)
	}
	s.agyProbeCache[key] = persistedAgyProbe{
		RealPath:   realPath,
		VersionRaw: sv.Raw,
		CheckedAt:  time.Now().UnixMilli(),
	}
	s.agyProbeMu.Unlock()

	return sv, true
}

func probeAntigravityVersionOnce(ctx context.Context, execPath, harnessPath, clientVersion string, baseEnv []string) Semver {
	if ctx == nil {
		ctx = context.Background()
	}
	if harnessPath == "" {
		tmpDir, err := os.MkdirTemp("", "kong-agy-ver-*")
		if err != nil {
			return Semver{}
		}
		defer os.RemoveAll(tmpDir)
		geminiHome := filepath.Join(tmpDir, "gemini")
		runTmp := filepath.Join(tmpDir, "tmp")
		_ = os.MkdirAll(geminiHome, 0700)
		_ = os.MkdirAll(runTmp, 0700)

		pCtx, cancel := context.WithTimeout(ctx, antigravityVersionProbeTimeout)
		cmd := exec.CommandContext(pCtx, execPath, "--version")
		hideCmdWindow(cmd)
		cmd.Env = buildIsolatedAntigravityEnv(baseEnv, geminiHome, runTmp, "")
		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &out
		err = cmd.Run()
		cancel()
		if err == nil {
			if sv := parseAntigravityVersionOutput(out.String()); sv.Known {
				return sv
			}
		}
		// Never spawn `agy acp` during passive CLI version probing.
		return Semver{}
	}

	// Legacy ACP bundles with a separate localharness_external sibling lack `--version`.
	initCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	resp, _, err := runAntigravityACPInitialize(initCtx, execPath, harnessPath, clientVersion, baseEnv)
	if err == nil && resp != nil && resp.Result != nil {
		norm := normalizeAntigravityVersionString(resp.Result.AgentInfo.Version)
		if sv, ok := parseSemverToken(norm); ok {
			return sv
		}
	}
	return Semver{}
}

func (s *Service) invalidateAgyProbeCacheUnder(root string) {
	cleanRoot := filepath.Clean(root)
	s.agyProbeMu.Lock()
	for k := range s.agyProbeCache {
		if strings.Contains(k, cleanRoot) {
			delete(s.agyProbeCache, k)
		}
	}
	s.agyProbeMu.Unlock()
}

func (s *Service) invalidateAllAgyProbeCache() {
	s.agyProbeMu.Lock()
	clear(s.agyProbeCache)
	s.agyProbeMu.Unlock()
}

func detectAntigravityBinaryOwnership(resolvedPath, realPath, mergedPath string) (source, updateCmd, updateBin string, updateArgs []string) {
	normResolved := filepath.ToSlash(strings.ToLower(resolvedPath))
	normReal := filepath.ToSlash(strings.ToLower(realPath))
	slashReal := filepath.ToSlash(realPath)

	// 1. Homebrew keg or cask (`<prefix>/(Cellar|Caskroom)/<name>/<version>/...`).
	if matches := homebrewKegRegex.FindStringSubmatch(slashReal); len(matches) == 4 {
		prefix, kind, pkgName := matches[1], strings.ToLower(matches[2]), matches[3]
		brewBin := findCommandNearOrPath(filepath.Join(prefix, "bin", "brew"), "brew", mergedPath)
		var args []string
		if kind == "caskroom" {
			args = []string{"upgrade", "--cask", pkgName}
		} else {
			args = []string{"upgrade", pkgName}
		}
		return BinarySourceHomebrew, "brew " + strings.Join(args, " "), brewBin, args
	}

	// 2. mise shim or install directory.
	if strings.Contains(normResolved, "/mise/") || strings.Contains(normReal, "/mise/") {
		miseBin := findCommandNearOrPath("", "mise", mergedPath)
		tool := filepath.Base(resolvedPath)
		if tool == "" {
			tool = "agy"
		}
		args := []string{"upgrade", tool}
		return BinarySourceMise, "mise upgrade " + tool, miseBin, args
	}

	// 3. Volta shim.
	if strings.TrimSuffix(filepath.Base(normReal), ".exe") == "volta-shim" {
		voltaBin := findCommandNearOrPath("", "volta", mergedPath)
		pkg := filepath.Base(resolvedPath)
		args := []string{"install", pkg + "@latest"}
		return BinarySourceVolta, "volta install " + pkg + "@latest", voltaBin, args
	}

	// 4. npm / pnpm / bun / yarn global installs (if packaged via JS toolchains).
	if idx := strings.LastIndex(normReal, "/lib/node_modules/"); idx >= 0 {
		prefix := "/"
		if idx > 0 {
			prefix = slashReal[:idx]
		}
		rest := slashReal[idx+len("/lib/node_modules/"):]
		pkg := extractNodeModulePackageName(rest)
		if pkg != "" {
			npmBin := findCommandNearOrPath(filepath.Join(prefix, "bin", "npm"), "npm", mergedPath)
			args := []string{"install", "-g", "--prefix", prefix, pkg + "@latest"}
			return BinarySourceNpm, "npm install -g " + pkg + "@latest", npmBin, args
		}
	}
	if strings.Contains(normResolved, "/pnpm/") || strings.Contains(normReal, "/pnpm/") {
		return BinarySourcePnpm, "", "", nil
	}
	if strings.Contains(normResolved, "/.bun/bin/") || strings.Contains(normReal, "/.bun/bin/") {
		return BinarySourceBun, "", "", nil
	}
	if strings.Contains(normReal, "/yarn/") && strings.Contains(normReal, "/global/node_modules/") {
		return BinarySourceYarn, "", "", nil
	}

	return BinarySourceSystem, "", "", nil
}

func extractNodeModulePackageName(rest string) string {
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		return ""
	}
	if strings.HasPrefix(parts[0], "@") {
		if len(parts) < 2 || parts[1] == "" {
			return ""
		}
		return parts[0] + "/" + parts[1]
	}
	return parts[0]
}

func (s *Service) broadcastCurrentAntigravityBinaryState(ctx context.Context) {
	st := s.buildAntigravityBinaryState(ctx)
	s.maybeBroadcastAntigravityBinaryState(st)
}

func (s *Service) maybeBroadcastAntigravityBinaryState(st CodexBinaryState) {
	if s.onAgyBinaryStateChanged == nil {
		return
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return
	}
	encoded := string(raw)

	s.agyMu.Lock()
	unchanged := encoded == s.agyLastBroadcast
	if !unchanged {
		s.agyLastBroadcast = encoded
	}
	s.agyMu.Unlock()

	if !unchanged {
		s.onAgyBinaryStateChanged(st)
		s.maybeBroadcastAntigravityStatus(context.Background())
	}
}

func (s *Service) buildAntigravityBinaryState(ctx context.Context) CodexBinaryState {
	s.agyMu.Lock()
	probesBefore := s.agyProbeCount.Load()
	st := s.buildAntigravityBinaryStateLocked(ctx)
	if s.agyProbeCount.Load() != probesBefore {
		_ = s.saveAntigravityBinaryConfigLocked()
	}
	s.agyMu.Unlock()
	return st
}

func (s *Service) buildAntigravityBinaryStateLocked(ctx context.Context) CodexBinaryState {
	cfg := normalizeCodexBinaryConfig(s.agyCfg)
	baseEnv, mergedPath := s.buildBaseEnvironment(ctx)
	localCand := s.resolveAntigravityLocalCandidate(ctx, mergedPath, baseEnv)
	if localCand.Valid {
		s.reconcileAntigravitySingleCopyLocked(localCand)
	}
	managedCand := s.resolveAntigravityManagedCandidate(ctx, baseEnv)
	customCand := s.customAntigravityCandidate(ctx, cfg.CustomBinaryPath, baseEnv)
	active := pickAntigravityActiveCandidate(cfg, managedCand, localCand, customCand)

	managedRoot := antigravityManagedRootDir(s.stateDir)
	managedExists := false
	if managedRoot != "" {
		if entries, err := os.ReadDir(managedRoot); err == nil && len(entries) > 0 {
			managedExists = true
		}
	}

	latestVer := s.agyCachedLatest
	updateAvail := false
	if latestVer != "" && active.Valid && active.VersionRaw != "" {
		updateAvail = compareSemverStrings(active.VersionRaw, latestVer) < 0
	}

	phase := s.agyPhase
	if phase == "" {
		phase = BinaryPhaseIdle
	}

	_, _, _, supported := antigravityHostTarget()
	platformSupported := managedRoot != "" && (supported || s.effectiveAntigravityReleaseFeedURL() != "")
	// Single-copy rule: managed installation is offered only when no external `agy` is already adopted.
	canInstallManaged := platformSupported && !localCand.Valid && cfg.Mode != BinaryModeCustom

	canUpdate := false
	if updateAvail {
		switch {
		case active.Source == BinarySourceManaged:
			canUpdate = platformSupported
		case active.Source == BinarySourceSystem:
			canUpdate = platformSupported || active.ExecutablePath != ""
		case active.UpdateBin != "":
			canUpdate = true
		}
	}

	errKind := s.agyErrorKind
	errDetail := s.agyErrorDetail
	if !active.Valid && active.ErrorKind != "" && errKind == "" && !s.isAgyPhaseActiveLocked() {
		errKind = active.ErrorKind
		errDetail = active.ErrorDetail
	}

	totalBytes := s.agyTotalBytes
	if totalBytes == 0 && s.agyCachedAsset != nil {
		totalBytes = s.agyCachedAsset.ArchiveBytes
	}

	removePlan := binaryRemovalPlan{}
	if active.Valid && active.Source != BinarySourceManaged && cfg.Mode != BinaryModeCustom {
		removePlan = removalPlanForResolvedCandidate(EngineAntigravity, active, baseEnv, mergedPath)
	}

	return CodexBinaryState{
		Driver:                EngineAntigravity,
		Config:                cfg,
		Installed:             active.Valid,
		ExecutablePath:        active.ExecutablePath,
		RealExecutablePath:    active.RealPath,
		Source:                active.Source,
		InstalledVersion:      active.VersionRaw,
		ManagedInstalled:      managedCand.Valid,
		ManagedVersion:        managedCand.VersionRaw,
		ManagedExecutablePath: managedCand.ExecutablePath,
		Compatibility:         active.Compatibility,
		ProtocolMode:          active.ProtocolMode,
		LatestVersion:         latestVer,
		UpdateAvailable:       updateAvail,
		UpdateCommand:         active.UpdateCommand,
		CanInstallManaged:     canInstallManaged,
		CanUpdate:             canUpdate,
		CanRemoveManaged:      (managedExists || managedCand.Valid) && !localCand.Valid,
		CanRemove:             removePlan.valid(),
		RemoveCommand:         removePlan.Command,
		RemoveBin:             removePlan.Bin,
		RemoveArgs:            removePlan.Args,
		RemoveEnv:             removePlan.Env,
		RemovePaths:           removePlan.Paths,
		ActiveSessionCount:    s.activeAgyLeaseCountLocked(),
		Phase:                 phase,
		OperationID:           s.agyOperationID,
		TargetVersion:         s.agyTargetVersion,
		DownloadedBytes:       s.agyDownloaded,
		TotalBytes:            totalBytes,
		ProgressLine:          s.agyProgressLine,
		ErrorKind:             errKind,
		ErrorDetail:           errDetail,
		LastCheckedAt:         s.agyLastCheckedAt,
	}
}
