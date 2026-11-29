//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/binmgr"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

const (
	codexManagedActiveFile      = "active.json"
	codexManagedCompleteFile    = ".install-complete.json"
	codexPackageManifestFile    = "codex-package.json"
	agentStagingStaleAfter      = 24 * time.Hour
	agentProgressThrottle       = 200 * time.Millisecond
	codexMaxArchiveEntries      = 10000
	codexMaxArchiveUnpackedSize = 1536 * 1024 * 1024 // 1.5 GiB
	codexUpdateCmdTimeout       = 15 * time.Minute
	codexGitHubLatestURL        = "https://api.github.com/repos/openai/codex/releases/latest"
	codexGitHubReleasesURL      = "https://api.github.com/repos/openai/codex/releases?per_page=10"
)

// pinnedCodexAssets mirrors the verified fallback release table from t3code so
// users retain a checksum-verified offline/rate-limit fallback archive.
var pinnedAgentAssets = map[string]agentproto.ProviderReleaseAsset{
	"aarch64-apple-darwin": {
		Version:      "0.166.0",
		Target:       "aarch64-apple-darwin",
		URL:          "https://github.com/openai/codex/releases/download/rust-v0.166.0/codex-package-aarch64-apple-darwin.tar.gz",
		SHA256:       "55a440cb579f970abe7c79ab181e54b0ea4c419be99f333bbd868eebac9c21f0",
		ArchiveBytes: 165951869,
	},
	"x86_64-apple-darwin": {
		Version:      "0.166.0",
		Target:       "x86_64-apple-darwin",
		URL:          "https://github.com/openai/codex/releases/download/rust-v0.166.0/codex-package-x86_64-apple-darwin.tar.gz",
		SHA256:       "1cb65690230be5982c654ba2655e3a3b594dce9c55b780e78bfdfeff829d7ad9",
		ArchiveBytes: 180076524,
	},
	"aarch64-unknown-linux-musl": {
		Version:      "0.166.0",
		Target:       "aarch64-unknown-linux-musl",
		URL:          "https://github.com/openai/codex/releases/download/rust-v0.166.0/codex-package-aarch64-unknown-linux-musl.tar.gz",
		SHA256:       "7821b77dda2e6283fb1f63f3165177a271da8833e857cf673c6ca1c9db3bfcc6",
		ArchiveBytes: 187370368,
	},
	"x86_64-unknown-linux-musl": {
		Version:      "0.166.0",
		Target:       "x86_64-unknown-linux-musl",
		URL:          "https://github.com/openai/codex/releases/download/rust-v0.166.0/codex-package-x86_64-unknown-linux-musl.tar.gz",
		SHA256:       "1d44b28bc4ac9937d7d3532264baa68a507ce364956a0d4ebb856f331cdee254",
		ArchiveBytes: 199694962,
	},
	"aarch64-pc-windows-msvc": {
		Version:      "0.166.0",
		Target:       "aarch64-pc-windows-msvc",
		URL:          "https://github.com/openai/codex/releases/download/rust-v0.166.0/codex-package-aarch64-pc-windows-msvc.tar.gz",
		SHA256:       "9383152a72f97bb5dd148493c8214e4fed38d805aa2c3297cb3739f7f130becf",
		ArchiveBytes: 187024318,
	},
	"x86_64-pc-windows-msvc": {
		Version:      "0.166.0",
		Target:       "x86_64-pc-windows-msvc",
		URL:          "https://github.com/openai/codex/releases/download/rust-v0.166.0/codex-package-x86_64-pc-windows-msvc.tar.gz",
		SHA256:       "d559bb88e74d471265857b93b7f19bc250dae527673b9191b33534478093f6bc",
		ArchiveBytes: 202589789,
	},
}

var (
	ansiEscapeRegexp = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\a]*(?:\a|\x1b\\)`)
	homebrewKegRegex = regexp.MustCompile(`^(.*)/(Cellar|Caskroom)/([^/]+)/[^/]+/`)
	versionTokenRx   = regexp.MustCompile(`^\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?$`)
)

// BinaryOpError carries a stable, machine-readable error kind alongside detail text.
type BinaryOpError struct {
	Kind   string
	Detail string
	Cause  error
}

func (e *BinaryOpError) Error() string {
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

func (e *BinaryOpError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

func newBinaryOpError(kind, detail string, cause error) *BinaryOpError {
	return &BinaryOpError{Kind: kind, Detail: detail, Cause: cause}
}

type cachedBinaryProbe struct {
	RealPath    string
	Version     agentproto.Semver
	VersionRaw  string
	HelpOK      bool
	HelpChecked bool
}

type persistedBinaryConfig struct {
	Config              agentproto.ProviderBinaryConfig  `json:"config"`
	CachedLatestVersion string                           `json:"cached_latest_version,omitempty"`
	CachedAsset         *agentproto.ProviderReleaseAsset `json:"cached_asset,omitempty"`
	LastCheckedAt       int64                            `json:"last_checked_at,omitempty"`
}

type managedActiveRecord struct {
	Version string `json:"version"`
}

type managedCompleteRecord struct {
	Version string `json:"version"`
	Target  string `json:"target"`
	SHA256  string `json:"sha256,omitempty"`
}

type codexPackageManifest struct {
	LayoutVersion int    `json:"layoutVersion"`
	Version       string `json:"version"`
	Target        string `json:"target"`
	Entrypoint    string `json:"entrypoint"`
}

type resolvedCandidate struct {
	Valid          bool
	ExecutablePath string
	RealPath       string
	PackageRoot    string
	Source         string
	Version        agentproto.Semver
	VersionRaw     string
	Compatibility  string
	ProtocolMode   string
	UpdateCommand  string
	UpdateBin      string
	UpdateArgs     []string
	ErrorKind      string
	ErrorDetail    string
}

func normalizeProviderBinaryConfig(cfg agentproto.ProviderBinaryConfig) agentproto.ProviderBinaryConfig {
	switch strings.ToLower(strings.TrimSpace(cfg.Mode)) {
	case agentproto.BinaryModeManaged:
		cfg.Mode = agentproto.BinaryModeManaged
	case agentproto.BinaryModeCustom:
		cfg.Mode = agentproto.BinaryModeCustom
	default:
		cfg.Mode = agentproto.BinaryModeAuto
	}
	switch strings.ToLower(strings.TrimSpace(cfg.Channel)) {
	case agentproto.BinaryChannelBeta, "prerelease", "pre-release":
		cfg.Channel = agentproto.BinaryChannelBeta
	default:
		cfg.Channel = agentproto.BinaryChannelStable
	}
	cfg.CustomBinaryPath = strings.TrimSpace(cfg.CustomBinaryPath)
	switch strings.ToLower(strings.TrimSpace(cfg.UpdatePolicy)) {
	case agentproto.BinaryUpdatePolicyAuto:
		cfg.UpdatePolicy = agentproto.BinaryUpdatePolicyAuto
		cfg.AutoUpdateEngines = true
	case agentproto.BinaryUpdatePolicyManual, "off":
		cfg.UpdatePolicy = agentproto.BinaryUpdatePolicyManual
		cfg.AutoUpdateEngines = false
	case agentproto.BinaryUpdatePolicyCheck, "notify":
		cfg.UpdatePolicy = agentproto.BinaryUpdatePolicyCheck
		cfg.AutoUpdateEngines = false
	default:
		if cfg.AutoUpdateEngines {
			cfg.UpdatePolicy = agentproto.BinaryUpdatePolicyAuto
		} else {
			cfg.UpdatePolicy = agentproto.BinaryUpdatePolicyCheck
		}
	}
	if cfg.CheckIntervalHours <= 0 {
		cfg.CheckIntervalHours = agentproto.DefaultBinaryCheckIntervalHours
	}
	cfg.CheckIntervalHours = max(agentproto.MinBinaryCheckIntervalHours, min(agentproto.MaxBinaryCheckIntervalHours, math.Round(cfg.CheckIntervalHours)))
	return cfg
}

type binaryAutoScheduleMode = binmgr.ScheduleMode

const (
	binaryAutoScheduleBoot         = binmgr.ScheduleBoot
	binaryAutoScheduleConfigChange = binmgr.ScheduleConfigChange
	binaryAutoScheduleNextInterval = binmgr.ScheduleNextInterval
)

func binaryCheckInterval(cfg agentproto.ProviderBinaryConfig) time.Duration {
	hours := cfg.CheckIntervalHours
	if hours <= 0 {
		hours = agentproto.DefaultBinaryCheckIntervalHours
	}
	hours = max(agentproto.MinBinaryCheckIntervalHours, min(agentproto.MaxBinaryCheckIntervalHours, math.Round(hours)))
	return time.Duration(hours * float64(time.Hour))
}

func (s *Service) effectiveBinaryCheckInterval(cfg agentproto.ProviderBinaryConfig) time.Duration {
	if s.envProbes.binaryAutoCheckIntervalOverride > 0 {
		return s.envProbes.binaryAutoCheckIntervalOverride
	}
	return binaryCheckInterval(cfg)
}

func shouldRunBackgroundBinaryChecks(cfg agentproto.ProviderBinaryConfig, customFeedURL string) bool {
	return binmgr.ShouldRunBackgroundChecks(cfg.UpdatePolicy, agentproto.BinaryUpdatePolicyManual, customFeedURL)
}

func computeBinaryAutoDelay(
	mode binaryAutoScheduleMode,
	lastCheckedAt int64,
	interval time.Duration,
	defaultBootDelay time.Duration,
	overrideBootDelay time.Duration,
) time.Duration {
	return binmgr.ComputeAutoCheckDelay(mode, lastCheckedAt, interval, defaultBootDelay, overrideBootDelay)
}

func agentHostTarget() string {
	switch runtime.GOOS {
	case "darwin":
		switch runtime.GOARCH {
		case "arm64":
			return "aarch64-apple-darwin"
		case "amd64":
			return "x86_64-apple-darwin"
		}
	case "linux":
		switch runtime.GOARCH {
		case "arm64":
			return "aarch64-unknown-linux-musl"
		case "amd64":
			return "x86_64-unknown-linux-musl"
		}
	case "windows":
		switch runtime.GOARCH {
		case "arm64":
			return "aarch64-pc-windows-msvc"
		case "amd64":
			return "x86_64-pc-windows-msvc"
		}
	}
	return ""
}

func codexExecutableFilename() string {
	if runtime.GOOS == "windows" {
		return "codex.exe"
	}
	return "codex"
}

func codexManagedRootDir(stateDir string) string {
	clean := strings.TrimSpace(stateDir)
	if clean == "" {
		return ""
	}
	return filepath.Join(filepath.Clean(clean), "tools", "codex")
}

const codexBinaryConfigKey = "codex_binary_config"

func (s *Service) initBinaryManager() {
	s.codex.bin.mu.Lock()
	s.codex.bin.cfg = normalizeProviderBinaryConfig(agentproto.ProviderBinaryConfig{})
	var doc persistedBinaryConfig
	if s.readConfigJSON(codexBinaryConfigKey, &doc) {
		s.codex.bin.cfg = normalizeProviderBinaryConfig(doc.Config)
		s.codex.bin.cachedLatest = strings.TrimSpace(doc.CachedLatestVersion)
		s.codex.bin.cachedAsset = doc.CachedAsset
		s.codex.bin.lastCheckedAt = doc.LastCheckedAt
	}
	s.codex.bin.mu.Unlock()

	if managedRoot := codexManagedRootDir(s.stateDir); managedRoot != "" {
		cleanupStaleBinaryStaging(managedRoot)
	}

	s.codex.bin.mu.Lock()
	s.rescheduleCodexAutoCheckLocked(binaryAutoScheduleBoot)
	s.codex.bin.mu.Unlock()
}

func (s *Service) shouldScheduleCodexAutoCheckLocked() bool {
	return shouldRunBackgroundBinaryChecks(s.codex.bin.cfg, s.effectiveReleaseFeedURL())
}

func (s *Service) rescheduleCodexAutoCheckLocked(mode binaryAutoScheduleMode) {
	if s.codex.bin.autoTimer != nil {
		s.codex.bin.autoTimer.Stop()
		s.codex.bin.autoTimer = nil
	}
	if s.closed.Load() || !s.shouldScheduleCodexAutoCheckLocked() {
		return
	}
	interval := s.effectiveBinaryCheckInterval(s.codex.bin.cfg)
	delay := computeBinaryAutoDelay(mode, s.codex.bin.lastCheckedAt, interval, 8*time.Second, s.envProbes.binaryAutoCheckStartupDelay)
	s.codex.bin.autoTimer = time.AfterFunc(delay, s.runScheduledCodexAutoCheck)
}

func (s *Service) runScheduledCodexAutoCheck() {
	s.codex.bin.mu.Lock()
	if s.closed.Load() || !s.shouldScheduleCodexAutoCheckLocked() {
		s.codex.bin.autoTimer = nil
		s.codex.bin.mu.Unlock()
		return
	}
	s.codex.bin.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	_, _ = s.MaybeAutoCheckManagedProviderBinary(ctx, true)

	s.codex.bin.mu.Lock()
	if !s.closed.Load() {
		s.rescheduleCodexAutoCheckLocked(binaryAutoScheduleNextInterval)
	}
	s.codex.bin.mu.Unlock()
}

// MaybeAutoCheckManagedProviderBinary checks for Codex CLI updates if installed and overdue (or force=true),
// and starts a background update when UpdatePolicy == "auto" and no sessions are active.
func (s *Service) MaybeAutoCheckManagedProviderBinary(ctx context.Context, force bool) (agentproto.ProviderBinaryState, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.codex.bin.mu.Lock()
	cfg := s.codex.bin.cfg
	lastChecked := s.codex.bin.lastCheckedAt
	active := s.isBinaryPhaseActiveLocked()
	interval := s.effectiveBinaryCheckInterval(cfg)
	s.codex.bin.mu.Unlock()

	cur := s.ManagedProviderBinaryStatus(ctx)
	if cfg.UpdatePolicy == agentproto.BinaryUpdatePolicyManual || !cur.Installed || active {
		return cur, nil
	}
	overdue := force || lastChecked <= 0 || time.Since(time.UnixMilli(lastChecked)) >= interval
	if !overdue {
		if cfg.UpdatePolicy == agentproto.BinaryUpdatePolicyAuto && cur.UpdateAvailable && cur.CanUpdate && cur.ActiveSessionCount == 0 {
			return s.StartManagedProviderBinaryUpdate(ctx)
		}
		return cur, nil
	}
	checked, err := s.CheckManagedProviderBinaryUpdates(ctx)
	if err == nil && cfg.UpdatePolicy == agentproto.BinaryUpdatePolicyAuto &&
		checked.Installed && checked.UpdateAvailable && checked.CanUpdate && checked.ActiveSessionCount == 0 {
		return s.StartManagedProviderBinaryUpdate(ctx)
	}
	return checked, err
}

func (s *Service) closeBinaryManager() {
	s.codex.bin.mu.Lock()
	timer := s.codex.bin.autoTimer
	s.codex.bin.autoTimer = nil
	cancel := s.codex.bin.opCancel
	s.codex.bin.opCancel = nil
	s.codex.bin.mu.Unlock()

	if timer != nil {
		timer.Stop()
	}
	if cancel != nil {
		cancel()
	}
}

func cleanupStaleBinaryStaging(managedRoot string) {
	entries, err := os.ReadDir(managedRoot)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-agentStagingStaleAfter)
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, ".install-") && !strings.HasPrefix(name, ".active-") && !strings.HasPrefix(name, ".backup-") {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if info.ModTime().Before(cutoff) {
			_ = os.RemoveAll(filepath.Join(managedRoot, name))
		}
	}
}

func (s *Service) saveBinaryConfigLocked() error {
	doc := persistedBinaryConfig{
		Config:              s.codex.bin.cfg,
		CachedLatestVersion: s.codex.bin.cachedLatest,
		CachedAsset:         s.codex.bin.cachedAsset,
		LastCheckedAt:       s.codex.bin.lastCheckedAt,
	}
	return s.writeConfigJSON(codexBinaryConfigKey, doc)
}

func isBinaryPhaseActive(phase string) bool {
	switch phase {
	case agentproto.BinaryPhaseChecking, agentproto.BinaryPhaseDownloading, agentproto.BinaryPhaseExtracting, agentproto.BinaryPhaseVerifying, agentproto.BinaryPhaseUpdating, agentproto.BinaryPhaseRemoving:
		return true
	default:
		return false
	}
}

func (s *Service) isBinaryPhaseActiveLocked() bool {
	return isBinaryPhaseActive(s.codex.bin.phase)
}

// ManagedProviderBinaryStatus inspects the currently configured/installed Codex CLI runtime
// without triggering network requests or repeated idle subprocesses.
func (s *Service) ManagedProviderBinaryStatus(ctx context.Context) agentproto.ProviderBinaryState {
	if ctx == nil {
		ctx = context.Background()
	}
	st := s.buildBinaryState(ctx)
	return st
}

// ConfigureManagedProviderBinary updates binary resolution mode, custom binary path, release channel,
// or auto-update preference, and recycles an idle app-server if the active binary changed.
func (s *Service) ConfigureManagedProviderBinary(ctx context.Context, cfg agentproto.ProviderBinaryConfig) (agentproto.ProviderBinaryState, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	nextCfg := normalizeProviderBinaryConfig(cfg)

	s.codex.bin.mu.Lock()
	prevCfg := s.codex.bin.cfg
	channelChanged := prevCfg.Channel != nextCfg.Channel
	modeOrPathChanged := prevCfg.Mode != nextCfg.Mode || prevCfg.CustomBinaryPath != nextCfg.CustomBinaryPath
	scheduleChanged := prevCfg.UpdatePolicy != nextCfg.UpdatePolicy || prevCfg.CheckIntervalHours != nextCfg.CheckIntervalHours || channelChanged
	promotedToAuto := prevCfg.UpdatePolicy != agentproto.BinaryUpdatePolicyAuto && nextCfg.UpdatePolicy == agentproto.BinaryUpdatePolicyAuto
	s.codex.bin.cfg = nextCfg
	if channelChanged {
		s.codex.bin.cachedLatest = ""
		s.codex.bin.cachedAsset = nil
		s.codex.bin.lastCheckedAt = 0
	}
	if modeOrPathChanged && s.codex.bin.phase == agentproto.BinaryPhaseFailed {
		s.codex.bin.phase = agentproto.BinaryPhaseIdle
		s.codex.bin.errorKind = ""
		s.codex.bin.errorDetail = ""
	}
	if err := s.saveBinaryConfigLocked(); err != nil {
		s.codex.bin.mu.Unlock()
		return s.buildBinaryState(ctx), err
	}
	if scheduleChanged {
		s.rescheduleCodexAutoCheckLocked(binaryAutoScheduleConfigChange)
	}
	s.codex.bin.mu.Unlock()

	if modeOrPathChanged {
		_, _, _ = s.resolveAndSyncDaemon(ctx)
	}

	st := s.buildBinaryState(ctx)
	if promotedToAuto && st.Installed && st.UpdateAvailable && st.CanUpdate && st.ActiveSessionCount == 0 && !isBinaryPhaseActive(st.Phase) {
		if upSt, upErr := s.StartManagedProviderBinaryUpdate(ctx); upErr == nil {
			return upSt, nil
		}
	}
	s.maybeBroadcastBinaryState(st)
	return st, nil
}

func (s *Service) resolveAndSyncDaemon(ctx context.Context) (string, []string, error) {
	return s.resolveAndSyncDaemonWithForce(ctx, false)
}

func (s *Service) resolveAndSyncDaemonWithForce(ctx context.Context, forceRecycle bool) (string, []string, error) {
	resBin, env, err := s.resolveRuntimeEnvironment(ctx)
	needRecycle := false
	if ctrl, ok := s.codexProcessRecycleController(); ok {
		needRecycle = ctrl.NotifyBinaryPathChanged(resBin, err != nil, forceRecycle)
	}
	if needRecycle {
		_, _ = s.recycleIdleProcess("")
	}
	return resBin, env, err
}

func sameBinaryPath(a, b string) bool {
	ca, cb := strings.TrimSpace(a), strings.TrimSpace(b)
	if ca == "" || cb == "" {
		return ca == cb
	}
	if filepath.Clean(ca) == filepath.Clean(cb) {
		return true
	}
	ra, errA := filepath.EvalSymlinks(ca)
	rb, errB := filepath.EvalSymlinks(cb)
	if errA == nil && errB == nil {
		return filepath.Clean(ra) == filepath.Clean(rb)
	}
	return false
}

// CheckManagedProviderBinaryUpdates queries the release feed or package manager for the newest Codex version.
func (s *Service) CheckManagedProviderBinaryUpdates(ctx context.Context) (agentproto.ProviderBinaryState, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	s.codex.bin.mu.Lock()
	if s.isBinaryPhaseActiveLocked() {
		s.codex.bin.mu.Unlock()
		return s.buildBinaryState(ctx), newBinaryOpError("already_running", "Another Codex binary operation is already in progress.", nil)
	}
	cfg := s.codex.bin.cfg
	s.codex.bin.phase = agentproto.BinaryPhaseChecking
	s.codex.bin.errorKind = ""
	s.codex.bin.errorDetail = ""
	s.codex.bin.progressLine = ""
	s.codex.bin.mu.Unlock()

	s.broadcastCurrentBinaryState(ctx)

	baseEnv, mergedPath := s.buildBaseEnvironment(ctx)
	managedCand := s.resolveManagedCandidate(ctx, baseEnv, false)
	localCand := s.resolveLocalCandidate(ctx, mergedPath, baseEnv, false)
	active := pickActiveCandidate(cfg, managedCand, localCand, s.customCandidate(ctx, cfg.CustomBinaryPath, baseEnv, false))

	var (
		latestVer string
		asset     *agentproto.ProviderReleaseAsset
		err       error
	)

	// If active binary is owned by Homebrew and no explicit test feed override is set,
	// query Homebrew first so update availability reflects what `brew upgrade` installs.
	explicitFeed := s.effectiveReleaseFeedURL() != ""
	if !explicitFeed && active.Source == agentproto.BinarySourceHomebrew && active.UpdateBin != "" && len(active.UpdateArgs) > 0 {
		formula := active.UpdateArgs[len(active.UpdateArgs)-1]
		cask := len(active.UpdateArgs) >= 3 && active.UpdateArgs[1] == "--cask"
		if brewVer, bErr := s.queryHomebrewLatestVersion(ctx, active.UpdateBin, formula, cask, baseEnv); bErr == nil && brewVer != "" {
			latestVer = brewVer
		}
	}

	if explicitFeed || asset == nil {
		fetched, fErr := s.fetchLatestCodexRelease(ctx, cfg.Channel)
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
	}

	s.codex.bin.mu.Lock()
	if err != nil {
		var opErr *BinaryOpError
		if errors.As(err, &opErr) {
			s.codex.bin.errorKind = opErr.Kind
			s.codex.bin.errorDetail = opErr.Detail
		} else {
			s.codex.bin.errorKind = "check_failed"
			s.codex.bin.errorDetail = err.Error()
		}
		s.codex.bin.phase = agentproto.BinaryPhaseFailed
	} else {
		s.codex.bin.cachedLatest = latestVer
		if asset != nil {
			s.codex.bin.cachedAsset = asset
		}
		s.codex.bin.lastCheckedAt = time.Now().UnixMilli()
		s.codex.bin.phase = agentproto.BinaryPhaseIdle
		s.codex.bin.errorKind = ""
		s.codex.bin.errorDetail = ""
		_ = s.saveBinaryConfigLocked()
	}
	s.codex.bin.mu.Unlock()

	st := s.buildBinaryState(ctx)
	s.maybeBroadcastBinaryState(st)
	return st, err
}

// StartManagedProviderBinaryInstall starts an asynchronous download, verification, and atomic activation
// of the Kong-managed Codex CLI runtime under <stateDir>/tools/codex.
func (s *Service) StartManagedProviderBinaryInstall(ctx context.Context, opts agentproto.ProviderInstallOptions) (agentproto.ProviderBinaryState, error) {
	return s.startCodexBinaryInstall(ctx, opts, true, "")
}

func (s *Service) startCodexBinaryInstall(ctx context.Context, opts agentproto.ProviderInstallOptions, allowLocalReuse bool, minVersion string) (agentproto.ProviderBinaryState, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	managedRoot := codexManagedRootDir(s.stateDir)
	if managedRoot == "" {
		return s.buildBinaryState(ctx), newBinaryOpError("managed_unavailable", "Managed Codex installation requires a state directory.", nil)
	}
	target := agentHostTarget()
	if target == "" && s.effectiveReleaseFeedURL() == "" {
		return s.buildBinaryState(ctx), newBinaryOpError("unsupported_platform", fmt.Sprintf("OpenAI does not publish a managed Codex package for %s/%s.", runtime.GOOS, runtime.GOARCH), nil)
	}

	s.codex.bin.mu.Lock()
	if s.isBinaryPhaseActiveLocked() {
		st := s.buildBinaryStateLocked(ctx)
		s.codex.bin.mu.Unlock()
		return st, nil
	}

	cfg := s.codex.bin.cfg
	if allowLocalReuse && !opts.Reinstall && strings.TrimSpace(opts.Version) == "" && cfg.Mode == agentproto.BinaryModeAuto {
		baseEnv, mergedPath := s.buildBaseEnvironment(ctx)
		managedCand := s.resolveManagedCandidate(ctx, baseEnv, false)
		localCand := s.resolveLocalCandidate(ctx, mergedPath, baseEnv, false)
		if !managedCand.Valid && localCand.Valid && localCand.Compatibility == "supported" {
			s.codex.bin.phase = agentproto.BinaryPhaseSucceeded
			s.codex.bin.operationID = ""
			s.codex.bin.downloaded = 0
			s.codex.bin.totalBytes = 0
			s.codex.bin.progressLine = ""
			s.codex.bin.errorKind = ""
			s.codex.bin.errorDetail = ""
			st := s.buildBinaryStateLocked(ctx)
			s.codex.bin.mu.Unlock()
			s.maybeBroadcastBinaryState(st)
			return st, nil
		}
	}
	opID := newBinaryOpID()
	opCtx, opCancel := context.WithCancel(context.Background())
	var preAsset *agentproto.ProviderReleaseAsset
	if s.codex.bin.phase != agentproto.BinaryPhaseFailed && s.codex.bin.phase != agentproto.BinaryPhaseCancelled &&
		s.codex.bin.cachedAsset != nil && (opts.Version == "" || opts.Version == s.codex.bin.cachedAsset.Version) {
		cp := *s.codex.bin.cachedAsset
		preAsset = &cp
	}

	s.codex.bin.opCancel = opCancel
	s.codex.bin.operationID = opID
	s.codex.bin.phase = agentproto.BinaryPhaseDownloading
	s.codex.bin.downloaded = 0
	s.codex.bin.progressLine = ""
	s.codex.bin.errorKind = ""
	s.codex.bin.errorDetail = ""
	if preAsset != nil {
		s.codex.bin.targetVersion = preAsset.Version
		s.codex.bin.totalBytes = preAsset.ArchiveBytes
	} else {
		s.codex.bin.targetVersion = strings.TrimSpace(opts.Version)
		s.codex.bin.totalBytes = 0
	}
	st := s.buildBinaryStateLocked(ctx)
	s.codex.bin.mu.Unlock()

	s.maybeBroadcastBinaryState(st)

	go s.runManagedInstallWorker(opCtx, opID, cfg.Channel, opts, preAsset, managedRoot, minVersion)
	return st, nil
}

// StartManagedProviderBinaryUpdate updates the active Codex CLI runtime:
//   - If the active binary is Kong-managed (or mode is auto/managed with managed installed or nothing installed,
//     or a standalone System PATH binary in auto mode), downloads and atomically switches to the latest managed release.
//   - If a package manager (Homebrew, npm, pnpm, bun, yarn, volta, mise, vite-plus) owns the active binary and an
//     update command was detected, executes that upgrade command and streams progress.
func (s *Service) StartManagedProviderBinaryUpdate(ctx context.Context) (agentproto.ProviderBinaryState, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	s.codex.bin.mu.Lock()
	if s.isBinaryPhaseActiveLocked() {
		st := s.buildBinaryStateLocked(ctx)
		s.codex.bin.mu.Unlock()
		return st, nil
	}
	cfg := s.codex.bin.cfg
	baseEnv, mergedPath := s.buildBaseEnvironment(ctx)
	managedCand := s.resolveManagedCandidate(ctx, baseEnv, false)
	localCand := s.resolveLocalCandidate(ctx, mergedPath, baseEnv, false)
	customCand := s.customCandidate(ctx, cfg.CustomBinaryPath, baseEnv, false)
	active := pickActiveCandidate(cfg, managedCand, localCand, customCand)

	// Managed runtime update path (also supersedes outdated standalone System PATH installs in auto mode).
	if active.Source == agentproto.BinarySourceManaged || (!active.Valid && cfg.Mode != agentproto.BinaryModeCustom) || (active.Source == agentproto.BinarySourceSystem && cfg.Mode == agentproto.BinaryModeAuto) {
		if s.codex.bin.cachedAsset != nil && ((active.VersionRaw != "" && compareSemverStrings(active.VersionRaw, s.codex.bin.cachedAsset.Version) >= 0) ||
			(s.codex.bin.cachedLatest != "" && compareSemverStrings(s.codex.bin.cachedAsset.Version, s.codex.bin.cachedLatest) < 0)) {
			s.codex.bin.cachedAsset = nil
		}
		s.codex.bin.mu.Unlock()
		return s.startCodexBinaryInstall(ctx, agentproto.ProviderInstallOptions{Reinstall: false}, false, active.VersionRaw)
	}

	// Package-manager upgrade path (homebrew, npm, pnpm, bun, yarn, volta, mise, vite-plus)
	if active.UpdateBin != "" && len(active.UpdateArgs) > 0 {
		updateArgs := append([]string(nil), active.UpdateArgs...)
		updateCmd := active.UpdateCommand
		// Work around pnpm 11 `minimumReleaseAge` silently no-oping `@latest` by pinning the exact version when known.
		if active.Source == agentproto.BinarySourcePnpm && s.codex.bin.cachedLatest != "" && len(updateArgs) > 0 {
			last := updateArgs[len(updateArgs)-1]
			if strings.HasSuffix(last, "@latest") {
				pinned := strings.TrimSuffix(last, "@latest") + "@" + s.codex.bin.cachedLatest
				updateArgs[len(updateArgs)-1] = pinned
				updateCmd = strings.Replace(updateCmd, last, pinned, 1)
			}
		}
		opID := newBinaryOpID()
		opCtx, opCancel := context.WithTimeout(context.Background(), codexUpdateCmdTimeout)
		s.codex.bin.opCancel = opCancel
		s.codex.bin.operationID = opID
		s.codex.bin.phase = agentproto.BinaryPhaseUpdating
		s.codex.bin.downloaded = 0
		s.codex.bin.totalBytes = 0
		s.codex.bin.targetVersion = s.codex.bin.cachedLatest
		s.codex.bin.progressLine = updateCmd
		s.codex.bin.errorKind = ""
		s.codex.bin.errorDetail = ""
		st := s.buildBinaryStateLocked(ctx)
		s.codex.bin.mu.Unlock()

		s.maybeBroadcastBinaryState(st)
		go s.runPackageUpdateWorker(opCtx, opID, active.UpdateBin, updateArgs, updateCmd, baseEnv)
		return st, nil
	}

	s.codex.bin.mu.Unlock()
	if cfg.Mode == agentproto.BinaryModeCustom {
		return s.buildBinaryState(ctx), newBinaryOpError("custom_not_updatable", "Custom Codex executable cannot be updated automatically.", nil)
	}
	return s.startCodexBinaryInstall(ctx, agentproto.ProviderInstallOptions{Reinstall: false}, false, active.VersionRaw)
}

// CancelManagedProviderBinaryInstall cancels an in-flight download/install/update operation
// matching operationID (or the current operation when operationID is empty).
func (s *Service) CancelManagedProviderBinaryInstall(ctx context.Context, operationID string) (agentproto.ProviderBinaryState, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	s.codex.bin.mu.Lock()
	if !s.isBinaryPhaseActiveLocked() {
		curID := s.codex.bin.operationID
		st := s.buildBinaryStateLocked(ctx)
		s.codex.bin.mu.Unlock()
		if strings.TrimSpace(operationID) != "" && curID != operationID {
			return st, newBinaryOpError("cancel_stale", "This installation is no longer active.", nil)
		}
		return st, nil
	}
	if strings.TrimSpace(operationID) != "" && s.codex.bin.operationID != operationID {
		st := s.buildBinaryStateLocked(ctx)
		s.codex.bin.mu.Unlock()
		return st, newBinaryOpError("cancel_stale", "This installation is no longer current.", nil)
	}
	cancel := s.codex.bin.opCancel
	s.codex.bin.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	st := s.buildBinaryState(ctx)
	return st, nil
}

// UninstallManagedProviderBinary removes the Kong-managed Codex runtime under <stateDir>/tools/codex
// while keeping Codex auth and session history intact. Refuses while turns or installs are active,
// or when custom_binary_path points inside the managed directory.
func (s *Service) UninstallManagedProviderBinary(ctx context.Context) (agentproto.ProviderBinaryState, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	managedRoot := codexManagedRootDir(s.stateDir)
	if managedRoot == "" {
		return s.buildBinaryState(ctx), newBinaryOpError("managed_unavailable", "Managed Codex installation is unavailable.", nil)
	}

	s.codex.bin.mu.Lock()
	if s.isBinaryPhaseActiveLocked() {
		s.codex.bin.mu.Unlock()
		return s.buildBinaryState(ctx), newBinaryOpError("remove_busy", "Finish or cancel the active Codex installation before uninstalling.", nil)
	}
	if s.activeTurnCount() > 0 {
		s.codex.bin.mu.Unlock()
		return s.buildBinaryState(ctx), newBinaryOpError("active_sessions", "Stop active Codex sessions before uninstalling the managed runtime.", nil)
	}
	if customBinaryPointsInsideDir(s.codex.bin.cfg.CustomBinaryPath, managedRoot) {
		s.codex.bin.mu.Unlock()
		return s.buildBinaryState(ctx), newBinaryOpError("custom_path_in_managed", "Clear custom_binary_path pointing inside managed Codex before uninstalling.", nil)
	}

	s.codex.bin.phase = agentproto.BinaryPhaseRemoving
	s.codex.bin.errorKind = ""
	s.codex.bin.errorDetail = ""
	s.codex.bin.progressLine = ""
	s.codex.bin.mu.Unlock()

	s.broadcastCurrentBinaryState(ctx)

	if _, deferred := s.recycleIdleProcess(managedRoot); deferred {
		s.codex.bin.mu.Lock()
		s.codex.bin.phase = agentproto.BinaryPhaseFailed
		s.codex.bin.errorKind = "active_sessions"
		s.codex.bin.errorDetail = "Stop active Codex sessions before uninstalling the managed runtime."
		st := s.buildBinaryStateLocked(ctx)
		s.codex.bin.mu.Unlock()
		s.maybeBroadcastBinaryState(st)
		return st, newBinaryOpError("active_sessions", st.ErrorDetail, nil)
	}

	if err := os.RemoveAll(managedRoot); err != nil {
		s.codex.bin.mu.Lock()
		s.codex.bin.phase = agentproto.BinaryPhaseFailed
		s.codex.bin.errorKind = "remove_failed"
		s.codex.bin.errorDetail = fmt.Sprintf("Could not remove managed Codex directory: %v", err)
		st := s.buildBinaryStateLocked(ctx)
		s.codex.bin.mu.Unlock()
		s.maybeBroadcastBinaryState(st)
		return st, newBinaryOpError("remove_failed", st.ErrorDetail, err)
	}

	s.invalidateProbeCacheUnder(managedRoot)

	s.codex.bin.mu.Lock()
	if s.codex.bin.cfg.Mode == agentproto.BinaryModeManaged {
		s.codex.bin.cfg.Mode = agentproto.BinaryModeAuto
		_ = s.saveBinaryConfigLocked()
	}
	s.codex.bin.phase = agentproto.BinaryPhaseIdle
	s.codex.bin.operationID = ""
	s.codex.bin.targetVersion = ""
	s.codex.bin.downloaded = 0
	s.codex.bin.totalBytes = 0
	s.codex.bin.progressLine = ""
	s.codex.bin.errorKind = ""
	s.codex.bin.errorDetail = ""
	st := s.buildBinaryStateLocked(ctx)
	s.codex.bin.mu.Unlock()

	s.maybeBroadcastBinaryState(st)
	return st, nil
}
