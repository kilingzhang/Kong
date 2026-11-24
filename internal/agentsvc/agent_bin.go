//go:build !ios && !android

package agentsvc

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	codexBinaryConfigFile       = "codex_binary_config.json"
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
var pinnedAgentAssets = map[string]CodexReleaseAsset{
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
	Version     Semver
	VersionRaw  string
	HelpOK      bool
	HelpChecked bool
}

type persistedBinaryConfig struct {
	Config              CodexBinaryConfig  `json:"config"`
	CachedLatestVersion string             `json:"cached_latest_version,omitempty"`
	CachedAsset         *CodexReleaseAsset `json:"cached_asset,omitempty"`
	LastCheckedAt       int64              `json:"last_checked_at,omitempty"`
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
	Version        Semver
	VersionRaw     string
	Compatibility  string
	ProtocolMode   string
	UpdateCommand  string
	UpdateBin      string
	UpdateArgs     []string
	ErrorKind      string
	ErrorDetail    string
}

func normalizeCodexBinaryConfig(cfg CodexBinaryConfig) CodexBinaryConfig {
	switch strings.ToLower(strings.TrimSpace(cfg.Mode)) {
	case BinaryModeManaged:
		cfg.Mode = BinaryModeManaged
	case BinaryModeCustom:
		cfg.Mode = BinaryModeCustom
	default:
		cfg.Mode = BinaryModeAuto
	}
	switch strings.ToLower(strings.TrimSpace(cfg.Channel)) {
	case BinaryChannelBeta, "prerelease", "pre-release":
		cfg.Channel = BinaryChannelBeta
	default:
		cfg.Channel = BinaryChannelStable
	}
	cfg.CustomBinaryPath = strings.TrimSpace(cfg.CustomBinaryPath)
	switch strings.ToLower(strings.TrimSpace(cfg.UpdatePolicy)) {
	case BinaryUpdatePolicyAuto:
		cfg.UpdatePolicy = BinaryUpdatePolicyAuto
		cfg.AutoUpdateEngines = true
	case BinaryUpdatePolicyManual, "off":
		cfg.UpdatePolicy = BinaryUpdatePolicyManual
		cfg.AutoUpdateEngines = false
	case BinaryUpdatePolicyCheck, "notify":
		cfg.UpdatePolicy = BinaryUpdatePolicyCheck
		cfg.AutoUpdateEngines = false
	default:
		if cfg.AutoUpdateEngines {
			cfg.UpdatePolicy = BinaryUpdatePolicyAuto
		} else {
			cfg.UpdatePolicy = BinaryUpdatePolicyCheck
		}
	}
	if cfg.CheckIntervalHours <= 0 {
		cfg.CheckIntervalHours = DefaultBinaryCheckIntervalHours
	}
	cfg.CheckIntervalHours = max(MinBinaryCheckIntervalHours, min(MaxBinaryCheckIntervalHours, math.Round(cfg.CheckIntervalHours)))
	return cfg
}

type binaryAutoScheduleMode uint8

const (
	binaryAutoScheduleBoot binaryAutoScheduleMode = iota
	binaryAutoScheduleConfigChange
	binaryAutoScheduleNextInterval
)

func binaryCheckInterval(cfg CodexBinaryConfig) time.Duration {
	hours := cfg.CheckIntervalHours
	if hours <= 0 {
		hours = DefaultBinaryCheckIntervalHours
	}
	hours = max(MinBinaryCheckIntervalHours, min(MaxBinaryCheckIntervalHours, math.Round(hours)))
	return time.Duration(hours * float64(time.Hour))
}

func (s *Service) effectiveBinaryCheckInterval(cfg CodexBinaryConfig) time.Duration {
	if s.binaryAutoCheckIntervalOverride > 0 {
		return s.binaryAutoCheckIntervalOverride
	}
	return binaryCheckInterval(cfg)
}

func shouldRunBackgroundBinaryChecks(cfg CodexBinaryConfig, customFeedURL string) bool {
	if cfg.UpdatePolicy == BinaryUpdatePolicyManual {
		return false
	}
	if os.Getenv("KONG_DISABLE_AUTO_UPDATE_CHECK") == "1" {
		return false
	}
	if os.Getenv("CI") == "true" && strings.TrimSpace(customFeedURL) == "" && os.Getenv("KONG_FORCE_AUTO_UPDATE_CHECK") != "1" {
		return false
	}
	return true
}

func computeBinaryAutoDelay(
	mode binaryAutoScheduleMode,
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
	case binaryAutoScheduleNextInterval:
		return interval
	case binaryAutoScheduleConfigChange:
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

func (s *Service) binaryConfigFilePath() string {
	if strings.TrimSpace(s.stateDir) == "" {
		return ""
	}
	return filepath.Join(filepath.Clean(s.stateDir), codexBinaryConfigFile)
}

func (s *Service) initBinaryManager() {
	s.binMu.Lock()
	s.binCfg = normalizeCodexBinaryConfig(CodexBinaryConfig{})
	if path := s.binaryConfigFilePath(); path != "" {
		if data, err := os.ReadFile(path); err == nil {
			var doc persistedBinaryConfig
			if json.Unmarshal(data, &doc) == nil {
				s.binCfg = normalizeCodexBinaryConfig(doc.Config)
				s.binCachedLatest = strings.TrimSpace(doc.CachedLatestVersion)
				s.binCachedAsset = doc.CachedAsset
				s.binLastCheckedAt = doc.LastCheckedAt
			}
		}
	}
	s.binMu.Unlock()

	if managedRoot := codexManagedRootDir(s.stateDir); managedRoot != "" {
		cleanupStaleBinaryStaging(managedRoot)
	}

	s.binMu.Lock()
	s.rescheduleCodexAutoCheckLocked(binaryAutoScheduleBoot)
	s.binMu.Unlock()
}

func (s *Service) shouldScheduleCodexAutoCheckLocked() bool {
	return shouldRunBackgroundBinaryChecks(s.binCfg, s.effectiveReleaseFeedURL())
}

func (s *Service) rescheduleCodexAutoCheckLocked(mode binaryAutoScheduleMode) {
	if s.binAutoTimer != nil {
		s.binAutoTimer.Stop()
		s.binAutoTimer = nil
	}
	if s.closed || !s.shouldScheduleCodexAutoCheckLocked() {
		return
	}
	interval := s.effectiveBinaryCheckInterval(s.binCfg)
	delay := computeBinaryAutoDelay(mode, s.binLastCheckedAt, interval, 8*time.Second, s.binaryAutoCheckStartupDelay)
	s.binAutoTimer = time.AfterFunc(delay, s.runScheduledCodexAutoCheck)
}

func (s *Service) runScheduledCodexAutoCheck() {
	s.binMu.Lock()
	if s.closed || !s.shouldScheduleCodexAutoCheckLocked() {
		s.binAutoTimer = nil
		s.binMu.Unlock()
		return
	}
	s.binMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	_, _ = s.MaybeAutoCheckCodexBinary(ctx, true)

	s.binMu.Lock()
	if !s.closed {
		s.rescheduleCodexAutoCheckLocked(binaryAutoScheduleNextInterval)
	}
	s.binMu.Unlock()
}

// MaybeAutoCheckCodexBinary checks for Codex CLI updates if installed and overdue (or force=true),
// and starts a background update when UpdatePolicy == "auto" and no sessions are active.
func (s *Service) MaybeAutoCheckCodexBinary(ctx context.Context, force bool) (CodexBinaryState, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.binMu.Lock()
	cfg := s.binCfg
	lastChecked := s.binLastCheckedAt
	active := s.isBinaryPhaseActiveLocked()
	interval := s.effectiveBinaryCheckInterval(cfg)
	s.binMu.Unlock()

	cur := s.CodexBinaryStatus(ctx)
	if cfg.UpdatePolicy == BinaryUpdatePolicyManual || !cur.Installed || active {
		return cur, nil
	}
	overdue := force || lastChecked <= 0 || time.Since(time.UnixMilli(lastChecked)) >= interval
	if !overdue {
		if cfg.UpdatePolicy == BinaryUpdatePolicyAuto && cur.UpdateAvailable && cur.CanUpdate && cur.ActiveSessionCount == 0 {
			return s.StartCodexBinaryUpdate(ctx)
		}
		return cur, nil
	}
	checked, err := s.CheckCodexBinaryUpdates(ctx)
	if err == nil && cfg.UpdatePolicy == BinaryUpdatePolicyAuto &&
		checked.Installed && checked.UpdateAvailable && checked.CanUpdate && checked.ActiveSessionCount == 0 {
		return s.StartCodexBinaryUpdate(ctx)
	}
	return checked, err
}

func (s *Service) closeBinaryManager() {
	s.binMu.Lock()
	timer := s.binAutoTimer
	s.binAutoTimer = nil
	cancel := s.binOpCancel
	s.binOpCancel = nil
	s.binMu.Unlock()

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
	path := s.binaryConfigFilePath()
	if path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	doc := persistedBinaryConfig{
		Config:              s.binCfg,
		CachedLatestVersion: s.binCachedLatest,
		CachedAsset:         s.binCachedAsset,
		LastCheckedAt:       s.binLastCheckedAt,
	}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".codex-bin-cfg-*")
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

func isBinaryPhaseActive(phase string) bool {
	switch phase {
	case BinaryPhaseChecking, BinaryPhaseDownloading, BinaryPhaseExtracting, BinaryPhaseVerifying, BinaryPhaseUpdating, BinaryPhaseRemoving:
		return true
	default:
		return false
	}
}

func (s *Service) isBinaryPhaseActiveLocked() bool {
	return isBinaryPhaseActive(s.binPhase)
}

// CodexBinaryStatus inspects the currently configured/installed Codex CLI runtime
// without triggering network requests or repeated idle subprocesses.
func (s *Service) CodexBinaryStatus(ctx context.Context) CodexBinaryState {
	if ctx == nil {
		ctx = context.Background()
	}
	st := s.buildBinaryState(ctx)
	return st
}

// ConfigureCodexBinary updates binary resolution mode, custom binary path, release channel,
// or auto-update preference, and recycles an idle app-server if the active binary changed.
func (s *Service) ConfigureCodexBinary(ctx context.Context, cfg CodexBinaryConfig) (CodexBinaryState, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	nextCfg := normalizeCodexBinaryConfig(cfg)

	s.binMu.Lock()
	prevCfg := s.binCfg
	channelChanged := prevCfg.Channel != nextCfg.Channel
	modeOrPathChanged := prevCfg.Mode != nextCfg.Mode || prevCfg.CustomBinaryPath != nextCfg.CustomBinaryPath
	scheduleChanged := prevCfg.UpdatePolicy != nextCfg.UpdatePolicy || prevCfg.CheckIntervalHours != nextCfg.CheckIntervalHours || channelChanged
	promotedToAuto := prevCfg.UpdatePolicy != BinaryUpdatePolicyAuto && nextCfg.UpdatePolicy == BinaryUpdatePolicyAuto
	s.binCfg = nextCfg
	if channelChanged {
		s.binCachedLatest = ""
		s.binCachedAsset = nil
		s.binLastCheckedAt = 0
	}
	if modeOrPathChanged && s.binPhase == BinaryPhaseFailed {
		s.binPhase = BinaryPhaseIdle
		s.binErrorKind = ""
		s.binErrorDetail = ""
	}
	if err := s.saveBinaryConfigLocked(); err != nil {
		s.binMu.Unlock()
		return s.buildBinaryState(ctx), err
	}
	if scheduleChanged {
		s.rescheduleCodexAutoCheckLocked(binaryAutoScheduleConfigChange)
	}
	s.binMu.Unlock()

	if modeOrPathChanged {
		_, _, _ = s.resolveAndSyncDaemon(ctx)
	}

	st := s.buildBinaryState(ctx)
	if promotedToAuto && st.Installed && st.UpdateAvailable && st.CanUpdate && st.ActiveSessionCount == 0 && !isBinaryPhaseActive(st.Phase) {
		if upSt, upErr := s.StartCodexBinaryUpdate(ctx); upErr == nil {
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
	s.procMu.Lock()
	proc := s.proc
	curBin := s.codexPath
	running := proc != nil && !s.closed
	if running && forceRecycle {
		s.procForceRecycle = true
	}
	needRecycle := running && (s.procForceRecycle || err != nil || !sameBinaryPath(curBin, resBin))
	if running {
		s.procNeedsRecycle = needRecycle
	}
	s.procMu.Unlock()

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

// CheckCodexBinaryUpdates queries the release feed or package manager for the newest Codex version.
func (s *Service) CheckCodexBinaryUpdates(ctx context.Context) (CodexBinaryState, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	s.binMu.Lock()
	if s.isBinaryPhaseActiveLocked() {
		s.binMu.Unlock()
		return s.buildBinaryState(ctx), newBinaryOpError("already_running", "Another Codex binary operation is already in progress.", nil)
	}
	cfg := s.binCfg
	s.binPhase = BinaryPhaseChecking
	s.binErrorKind = ""
	s.binErrorDetail = ""
	s.binProgressLine = ""
	s.binMu.Unlock()

	s.broadcastCurrentBinaryState(ctx)

	baseEnv, mergedPath := s.buildBaseEnvironment(ctx)
	managedCand := s.resolveManagedCandidate(ctx, baseEnv, false)
	localCand := s.resolveLocalCandidate(ctx, mergedPath, baseEnv, false)
	active := pickActiveCandidate(cfg, managedCand, localCand, s.customCandidate(ctx, cfg.CustomBinaryPath, baseEnv, false))

	var (
		latestVer string
		asset     *CodexReleaseAsset
		err       error
	)

	// If active binary is owned by Homebrew and no explicit test feed override is set,
	// query Homebrew first so update availability reflects what `brew upgrade` installs.
	explicitFeed := s.effectiveReleaseFeedURL() != ""
	if !explicitFeed && active.Source == BinarySourceHomebrew && active.UpdateBin != "" && len(active.UpdateArgs) > 0 {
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

	s.binMu.Lock()
	if err != nil {
		var opErr *BinaryOpError
		if errors.As(err, &opErr) {
			s.binErrorKind = opErr.Kind
			s.binErrorDetail = opErr.Detail
		} else {
			s.binErrorKind = "check_failed"
			s.binErrorDetail = err.Error()
		}
		s.binPhase = BinaryPhaseFailed
	} else {
		s.binCachedLatest = latestVer
		if asset != nil {
			s.binCachedAsset = asset
		}
		s.binLastCheckedAt = time.Now().UnixMilli()
		s.binPhase = BinaryPhaseIdle
		s.binErrorKind = ""
		s.binErrorDetail = ""
		_ = s.saveBinaryConfigLocked()
	}
	s.binMu.Unlock()

	st := s.buildBinaryState(ctx)
	s.maybeBroadcastBinaryState(st)
	return st, err
}

// StartCodexBinaryInstall starts an asynchronous download, verification, and atomic activation
// of the Kong-managed Codex CLI runtime under <stateDir>/tools/codex.
func (s *Service) StartCodexBinaryInstall(ctx context.Context, opts CodexInstallOptions) (CodexBinaryState, error) {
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

	s.binMu.Lock()
	if s.isBinaryPhaseActiveLocked() {
		st := s.buildBinaryStateLocked(ctx)
		s.binMu.Unlock()
		return st, nil
	}

	cfg := s.binCfg
	if !opts.Reinstall && strings.TrimSpace(opts.Version) == "" && cfg.Mode == BinaryModeAuto {
		baseEnv, mergedPath := s.buildBaseEnvironment(ctx)
		managedCand := s.resolveManagedCandidate(ctx, baseEnv, false)
		localCand := s.resolveLocalCandidate(ctx, mergedPath, baseEnv, false)
		if !managedCand.Valid && localCand.Valid && localCand.Compatibility == "supported" {
			s.binPhase = BinaryPhaseSucceeded
			s.binOperationID = ""
			s.binDownloaded = 0
			s.binTotalBytes = 0
			s.binProgressLine = ""
			s.binErrorKind = ""
			s.binErrorDetail = ""
			st := s.buildBinaryStateLocked(ctx)
			s.binMu.Unlock()
			s.maybeBroadcastBinaryState(st)
			return st, nil
		}
	}
	opID := newBinaryOpID()
	opCtx, opCancel := context.WithCancel(context.Background())
	var preAsset *CodexReleaseAsset
	if s.binPhase != BinaryPhaseFailed && s.binPhase != BinaryPhaseCancelled &&
		s.binCachedAsset != nil && (opts.Version == "" || opts.Version == s.binCachedAsset.Version) {
		cp := *s.binCachedAsset
		preAsset = &cp
	}

	s.binOpCancel = opCancel
	s.binOperationID = opID
	s.binPhase = BinaryPhaseDownloading
	s.binDownloaded = 0
	s.binProgressLine = ""
	s.binErrorKind = ""
	s.binErrorDetail = ""
	if preAsset != nil {
		s.binTargetVersion = preAsset.Version
		s.binTotalBytes = preAsset.ArchiveBytes
	} else {
		s.binTargetVersion = strings.TrimSpace(opts.Version)
		s.binTotalBytes = 0
	}
	st := s.buildBinaryStateLocked(ctx)
	s.binMu.Unlock()

	s.maybeBroadcastBinaryState(st)

	go s.runManagedInstallWorker(opCtx, opID, cfg.Channel, opts, preAsset, managedRoot)
	return st, nil
}

// StartCodexBinaryUpdate updates the active Codex CLI runtime:
//   - If the active binary is Kong-managed (or mode is auto/managed with managed installed or nothing installed),
//     downloads and atomically switches to the latest managed release.
//   - If a package manager (Homebrew, npm, pnpm, bun, yarn, volta, mise) owns the active binary and an
//     update command was detected, executes that upgrade command and streams progress.
func (s *Service) StartCodexBinaryUpdate(ctx context.Context) (CodexBinaryState, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	s.binMu.Lock()
	if s.isBinaryPhaseActiveLocked() {
		st := s.buildBinaryStateLocked(ctx)
		s.binMu.Unlock()
		return st, nil
	}
	cfg := s.binCfg
	baseEnv, mergedPath := s.buildBaseEnvironment(ctx)
	managedCand := s.resolveManagedCandidate(ctx, baseEnv, false)
	localCand := s.resolveLocalCandidate(ctx, mergedPath, baseEnv, false)
	customCand := s.customCandidate(ctx, cfg.CustomBinaryPath, baseEnv, false)
	active := pickActiveCandidate(cfg, managedCand, localCand, customCand)

	// Managed runtime update path
	if active.Source == BinarySourceManaged || (!active.Valid && cfg.Mode != BinaryModeCustom) || (active.Source == BinarySourceSystem && cfg.Mode == BinaryModeAuto) {
		if s.binCachedAsset != nil && active.VersionRaw != "" && compareSemverStrings(active.VersionRaw, s.binCachedAsset.Version) >= 0 {
			s.binCachedAsset = nil
		}
		s.binMu.Unlock()
		return s.StartCodexBinaryInstall(ctx, CodexInstallOptions{Reinstall: false})
	}

	// Package-manager upgrade path (homebrew, npm, pnpm, bun, yarn, volta, mise)
	if active.UpdateBin != "" && len(active.UpdateArgs) > 0 {
		opID := newBinaryOpID()
		opCtx, opCancel := context.WithTimeout(context.Background(), codexUpdateCmdTimeout)
		s.binOpCancel = opCancel
		s.binOperationID = opID
		s.binPhase = BinaryPhaseUpdating
		s.binDownloaded = 0
		s.binTotalBytes = 0
		s.binTargetVersion = s.binCachedLatest
		s.binProgressLine = active.UpdateCommand
		s.binErrorKind = ""
		s.binErrorDetail = ""
		st := s.buildBinaryStateLocked(ctx)
		s.binMu.Unlock()

		s.maybeBroadcastBinaryState(st)
		go s.runPackageUpdateWorker(opCtx, opID, active.UpdateBin, active.UpdateArgs, active.UpdateCommand, baseEnv)
		return st, nil
	}

	s.binMu.Unlock()
	if cfg.Mode == BinaryModeCustom {
		return s.buildBinaryState(ctx), newBinaryOpError("custom_not_updatable", "Custom Codex executable cannot be updated automatically.", nil)
	}
	return s.StartCodexBinaryInstall(ctx, CodexInstallOptions{Reinstall: false})
}

// CancelCodexBinaryInstall cancels an in-flight download/install/update operation
// matching operationID (or the current operation when operationID is empty).
func (s *Service) CancelCodexBinaryInstall(ctx context.Context, operationID string) (CodexBinaryState, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	s.binMu.Lock()
	if !s.isBinaryPhaseActiveLocked() {
		curID := s.binOperationID
		st := s.buildBinaryStateLocked(ctx)
		s.binMu.Unlock()
		if strings.TrimSpace(operationID) != "" && curID != operationID {
			return st, newBinaryOpError("cancel_stale", "This installation is no longer active.", nil)
		}
		return st, nil
	}
	if strings.TrimSpace(operationID) != "" && s.binOperationID != operationID {
		st := s.buildBinaryStateLocked(ctx)
		s.binMu.Unlock()
		return st, newBinaryOpError("cancel_stale", "This installation is no longer current.", nil)
	}
	cancel := s.binOpCancel
	s.binMu.Unlock()

	if cancel != nil {
		cancel()
	}
	st := s.buildBinaryState(ctx)
	return st, nil
}

// UninstallCodexBinary removes the Kong-managed Codex runtime under <stateDir>/tools/codex
// while keeping Codex auth and session history intact. Refuses while turns or installs are active,
// or when custom_binary_path points inside the managed directory.
func (s *Service) UninstallCodexBinary(ctx context.Context) (CodexBinaryState, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	managedRoot := codexManagedRootDir(s.stateDir)
	if managedRoot == "" {
		return s.buildBinaryState(ctx), newBinaryOpError("managed_unavailable", "Managed Codex installation is unavailable.", nil)
	}

	s.binMu.Lock()
	if s.isBinaryPhaseActiveLocked() {
		s.binMu.Unlock()
		return s.buildBinaryState(ctx), newBinaryOpError("remove_busy", "Finish or cancel the active Codex installation before uninstalling.", nil)
	}
	if s.activeTurnCount() > 0 {
		s.binMu.Unlock()
		return s.buildBinaryState(ctx), newBinaryOpError("active_sessions", "Stop active Codex sessions before uninstalling the managed runtime.", nil)
	}
	if custom := strings.TrimSpace(s.binCfg.CustomBinaryPath); custom != "" {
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
			s.binMu.Unlock()
			return s.buildBinaryState(ctx), newBinaryOpError("custom_path_in_managed", "Clear custom_binary_path pointing inside managed Codex before uninstalling.", nil)
		}
	}

	s.binPhase = BinaryPhaseRemoving
	s.binErrorKind = ""
	s.binErrorDetail = ""
	s.binProgressLine = ""
	s.binMu.Unlock()

	s.broadcastCurrentBinaryState(ctx)

	if _, deferred := s.recycleIdleProcess(managedRoot); deferred {
		s.binMu.Lock()
		s.binPhase = BinaryPhaseFailed
		s.binErrorKind = "active_sessions"
		s.binErrorDetail = "Stop active Codex sessions before uninstalling the managed runtime."
		st := s.buildBinaryStateLocked(ctx)
		s.binMu.Unlock()
		s.maybeBroadcastBinaryState(st)
		return st, newBinaryOpError("active_sessions", st.ErrorDetail, nil)
	}

	if err := os.RemoveAll(managedRoot); err != nil {
		s.binMu.Lock()
		s.binPhase = BinaryPhaseFailed
		s.binErrorKind = "remove_failed"
		s.binErrorDetail = fmt.Sprintf("Could not remove managed Codex directory: %v", err)
		st := s.buildBinaryStateLocked(ctx)
		s.binMu.Unlock()
		s.maybeBroadcastBinaryState(st)
		return st, newBinaryOpError("remove_failed", st.ErrorDetail, err)
	}

	s.invalidateProbeCacheUnder(managedRoot)

	s.binMu.Lock()
	if s.binCfg.Mode == BinaryModeManaged {
		s.binCfg.Mode = BinaryModeAuto
		_ = s.saveBinaryConfigLocked()
	}
	s.binPhase = BinaryPhaseIdle
	s.binOperationID = ""
	s.binTargetVersion = ""
	s.binDownloaded = 0
	s.binTotalBytes = 0
	s.binProgressLine = ""
	s.binErrorKind = ""
	s.binErrorDetail = ""
	st := s.buildBinaryStateLocked(ctx)
	s.binMu.Unlock()

	s.maybeBroadcastBinaryState(st)
	return st, nil
}

func (s *Service) runManagedInstallWorker(
	opCtx context.Context,
	opID string,
	channel string,
	opts CodexInstallOptions,
	preAsset *CodexReleaseAsset,
	managedRoot string,
) {
	defer func() {
		s.binMu.Lock()
		if s.binOperationID == opID {
			s.binOpCancel = nil
		}
		s.binMu.Unlock()
	}()

	failOrCancel := func(err error) {
		ctxErr := opCtx.Err()
		s.binMu.Lock()
		if s.binOperationID != opID {
			s.binMu.Unlock()
			return
		}
		if ctxErr != nil || errors.Is(err, context.Canceled) {
			s.binPhase = BinaryPhaseCancelled
			s.binErrorKind = "cancelled"
			s.binErrorDetail = "Installation cancelled. The previous runtime is unchanged."
		} else {
			s.binPhase = BinaryPhaseFailed
			var opErr *BinaryOpError
			if errors.As(err, &opErr) {
				s.binErrorKind = opErr.Kind
				s.binErrorDetail = opErr.Detail
			} else {
				s.binErrorKind = "install_failed"
				s.binErrorDetail = err.Error()
			}
		}
		s.binProgressLine = ""
		st := s.buildBinaryStateLocked(context.Background())
		s.binMu.Unlock()
		s.maybeBroadcastBinaryState(st)
	}

	asset := preAsset
	if asset == nil || (opts.Version != "" && asset.Version != opts.Version) {
		fetched, err := s.fetchLatestCodexRelease(opCtx, channel)
		if err != nil {
			failOrCancel(err)
			return
		}
		asset = fetched
	}

	if err := validateVersionString(asset.Version); err != nil {
		failOrCancel(newBinaryOpError("verify_failed", fmt.Sprintf("Invalid release version %q.", asset.Version), err))
		return
	}

	s.binMu.Lock()
	if s.binOperationID == opID {
		s.binTargetVersion = asset.Version
		s.binTotalBytes = asset.ArchiveBytes
		s.binCachedLatest = asset.Version
		cp := *asset
		s.binCachedAsset = &cp
	}
	s.binMu.Unlock()
	s.broadcastCurrentBinaryState(context.Background())

	if err := os.MkdirAll(managedRoot, 0700); err != nil {
		failOrCancel(newBinaryOpError("install_failed", fmt.Sprintf("Create managed Codex directory: %v", err), err))
		return
	}

	baseEnv, _ := s.buildBaseEnvironment(opCtx)
	destDir := filepath.Join(managedRoot, asset.Version)

	// Fast path: if exact release already exists on disk and !opts.Reinstall, verify and activate it.
	if !opts.Reinstall {
		if _, statErr := os.Stat(destDir); statErr == nil {
			if existing, err := s.verifyCompleteManagedRelease(opCtx, destDir, asset.Version, asset.Target, asset.SHA256, baseEnv); err == nil && existing.Valid {
				if err := atomicWriteActiveVersion(managedRoot, asset.Version); err != nil {
					failOrCancel(newBinaryOpError("install_failed", fmt.Sprintf("Activate Codex %s: %v", asset.Version, err), err))
					return
				}
				s.finishManagedInstallSuccess(opID, asset, managedRoot, baseEnv)
				return
			}
		}
	}

	stagingDir, err := os.MkdirTemp(managedRoot, ".install-*")
	if err != nil {
		failOrCancel(newBinaryOpError("install_failed", fmt.Sprintf("Create staging directory: %v", err), err))
		return
	}
	defer os.RemoveAll(stagingDir)

	archivePath := filepath.Join(stagingDir, "download.tar.gz")
	runtimeDir := filepath.Join(stagingDir, "runtime")
	if err := os.MkdirAll(runtimeDir, 0755); err != nil {
		failOrCancel(newBinaryOpError("install_failed", fmt.Sprintf("Create runtime directory: %v", err), err))
		return
	}

	if err := s.downloadAndVerifyAsset(opCtx, opID, asset, archivePath); err != nil {
		failOrCancel(err)
		return
	}

	s.setBinaryPhase(opID, BinaryPhaseExtracting, "")
	if err := extractCodexArchive(opCtx, archivePath, runtimeDir); err != nil {
		failOrCancel(err)
		return
	}

	s.setBinaryPhase(opID, BinaryPhaseVerifying, "")
	verified, err := s.verifyUnpackedPackage(opCtx, runtimeDir, asset.Version, asset.Target, baseEnv)
	if err != nil {
		failOrCancel(err)
		return
	}
	if !verified.Valid {
		failOrCancel(newBinaryOpError("verify_failed", verified.ErrorDetail, nil))
		return
	}

	completeData, err := json.MarshalIndent(managedCompleteRecord{
		Version: asset.Version,
		Target:  asset.Target,
		SHA256:  asset.SHA256,
	}, "", "  ")
	if err != nil {
		failOrCancel(err)
		return
	}
	if err := os.WriteFile(filepath.Join(runtimeDir, codexManagedCompleteFile), append(completeData, '\n'), 0600); err != nil {
		failOrCancel(newBinaryOpError("install_failed", fmt.Sprintf("Write install marker: %v", err), err))
		return
	}

	// Atomically move verified runtimeDir into destDir, backing up any existing copy of the same version.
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
		failOrCancel(newBinaryOpError("install_failed", fmt.Sprintf("Activate Codex %s: %v", asset.Version, err), err))
		return
	}

	s.finishManagedInstallSuccess(opID, asset, managedRoot, baseEnv)
}

func (s *Service) finishManagedInstallSuccess(opID string, asset *CodexReleaseAsset, managedRoot string, baseEnv []string) {
	s.invalidateProbeCacheUnder(managedRoot)

	s.binMu.Lock()
	mode := s.binCfg.Mode
	if s.binOperationID == opID {
		s.binCachedLatest = asset.Version
		cp := *asset
		s.binCachedAsset = &cp
		if s.binLastCheckedAt == 0 {
			s.binLastCheckedAt = time.Now().UnixMilli()
		}
		_ = s.saveBinaryConfigLocked()
	}
	s.binMu.Unlock()

	// If active mode resolves to managed (or auto), recycle idle daemon so next session uses new version.
	if mode == BinaryModeAuto || mode == BinaryModeManaged {
		_, _, _ = s.resolveAndSyncDaemonWithForce(context.Background(), true)
	}

	s.binMu.Lock()
	if s.binOperationID != opID {
		s.binMu.Unlock()
		return
	}
	s.binPhase = BinaryPhaseSucceeded
	s.binProgressLine = ""
	s.binErrorKind = ""
	s.binErrorDetail = ""
	if asset.ArchiveBytes > 0 {
		s.binDownloaded = asset.ArchiveBytes
		s.binTotalBytes = asset.ArchiveBytes
	}
	st := s.buildBinaryStateLocked(context.Background())
	s.binMu.Unlock()

	s.maybeBroadcastBinaryState(st)
	_ = baseEnv
}

func (s *Service) runPackageUpdateWorker(
	opCtx context.Context,
	opID string,
	binPath string,
	args []string,
	desc string,
	env []string,
) {
	defer func() {
		s.binMu.Lock()
		if s.binOperationID == opID {
			s.binOpCancel = nil
		}
		s.binMu.Unlock()
	}()

	cmd := exec.CommandContext(opCtx, binPath, args...)
	hideCmdWindow(cmd)
	cmd.Env = env
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		s.finishPackageUpdateErr(opCtx, opID, desc, err)
		return
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		s.finishPackageUpdateErr(opCtx, opID, desc, err)
		return
	}
	if err := cmd.Start(); err != nil {
		s.finishPackageUpdateErr(opCtx, opID, desc, err)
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
				s.setBinaryPhase(opID, BinaryPhaseUpdating, line)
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
		s.finishPackageUpdateErr(opCtx, opID, desc, waitErr)
		return
	}

	// Clear cached probes so the upgraded binary version is re-read cleanly.
	s.invalidateAllProbeCache()
	_, _, _ = s.resolveAndSyncDaemonWithForce(context.Background(), true)

	s.binMu.Lock()
	if s.binOperationID == opID {
		s.binPhase = BinaryPhaseSucceeded
		s.binProgressLine = ""
		s.binErrorKind = ""
		s.binErrorDetail = ""
		st := s.buildBinaryStateLocked(context.Background())
		s.binMu.Unlock()
		s.maybeBroadcastBinaryState(st)
		return
	}
	s.binMu.Unlock()
}

func (s *Service) finishPackageUpdateErr(opCtx context.Context, opID, desc string, err error) {
	ctxErr := opCtx.Err()
	s.binMu.Lock()
	if s.binOperationID != opID {
		s.binMu.Unlock()
		return
	}
	if ctxErr != nil || errors.Is(err, context.Canceled) {
		s.binPhase = BinaryPhaseCancelled
		s.binErrorKind = "cancelled"
		s.binErrorDetail = "Update cancelled."
	} else {
		s.binPhase = BinaryPhaseFailed
		s.binErrorKind = "update_command_failed"
		s.binErrorDetail = fmt.Sprintf("Failed running %q: %v", desc, err)
	}
	s.binProgressLine = ""
	st := s.buildBinaryStateLocked(context.Background())
	s.binMu.Unlock()
	s.maybeBroadcastBinaryState(st)
}

func cleanTerminalProgressLine(raw string) string {
	stripped := ansiEscapeRegexp.ReplaceAllString(raw, "")
	fields := strings.Fields(strings.TrimSpace(stripped))
	if len(fields) == 0 {
		return ""
	}
	out := strings.Join(fields, " ")
	if len(out) > 180 {
		return out[:179] + "…"
	}
	return out
}

func (s *Service) setBinaryPhase(opID, phase, progressLine string) {
	s.binMu.Lock()
	if s.binOperationID != opID {
		s.binMu.Unlock()
		return
	}
	s.binPhase = phase
	if progressLine != "" {
		s.binProgressLine = progressLine
	}
	st := s.buildBinaryStateLocked(context.Background())
	s.binMu.Unlock()
	s.maybeBroadcastBinaryState(st)
}

func (s *Service) downloadAndVerifyAsset(ctx context.Context, opID string, asset *CodexReleaseAsset, archivePath string) error {
	if strings.TrimSpace(asset.URL) == "" {
		return newBinaryOpError("download_failed", "Missing download URL for Codex package.", nil)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, asset.URL, nil)
	if err != nil {
		return newBinaryOpError("download_failed", fmt.Sprintf("Invalid download URL: %v", err), err)
	}
	req.Header.Set("User-Agent", "kong/"+s.version)

	resp, err := s.httpClientOrDefault().Do(req)
	if err != nil {
		return newBinaryOpError("download_failed", fmt.Sprintf("Codex download failed: %v", err), err)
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
		s.binMu.Lock()
		if s.binOperationID == opID {
			s.binTotalBytes = totalBytes
		}
		s.binMu.Unlock()
	}

	outFile, err := os.OpenFile(archivePath, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		return newBinaryOpError("download_failed", fmt.Sprintf("Create archive file: %v", err), err)
	}
	defer outFile.Close()

	hasher := sha256.New()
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
			if asset.ArchiveBytes > 0 && downloaded > asset.ArchiveBytes {
				return newBinaryOpError("checksum_mismatch", "The downloaded Codex archive exceeded the expected release size.", nil)
			}
			if _, wErr := outFile.Write(chunk); wErr != nil {
				return newBinaryOpError("download_failed", fmt.Sprintf("Write archive file: %v", wErr), wErr)
			}
			_, _ = hasher.Write(chunk)

			if time.Since(lastEmit) >= agentProgressThrottle || (totalBytes > 0 && downloaded >= totalBytes) {
				lastEmit = time.Now()
				s.binMu.Lock()
				if s.binOperationID == opID {
					s.binDownloaded = downloaded
					if totalBytes > 0 {
						s.binTotalBytes = totalBytes
					}
					st := s.buildBinaryStateLocked(context.Background())
					s.binMu.Unlock()
					s.maybeBroadcastBinaryState(st)
				} else {
					s.binMu.Unlock()
				}
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return newBinaryOpError("download_failed", fmt.Sprintf("Interrupted reading Codex archive: %v", readErr), readErr)
		}
	}

	if err := outFile.Sync(); err != nil {
		return newBinaryOpError("download_failed", fmt.Sprintf("Flush archive file: %v", err), err)
	}
	if asset.ArchiveBytes > 0 && downloaded != asset.ArchiveBytes {
		return newBinaryOpError("checksum_mismatch", fmt.Sprintf("Downloaded archive size %d bytes does not match expected %d bytes.", downloaded, asset.ArchiveBytes), nil)
	}
	if expectedHex := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(asset.SHA256), "sha256:")); expectedHex != "" {
		actualHex := hex.EncodeToString(hasher.Sum(nil))
		if actualHex != expectedHex {
			return newBinaryOpError("checksum_mismatch", "The Codex download failed its SHA-256 verification. Nothing was installed.", nil)
		}
	}
	return nil
}

func extractCodexArchive(ctx context.Context, archivePath, destDir string) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return newBinaryOpError("extract_failed", fmt.Sprintf("Open archive: %v", err), err)
	}
	defer f.Close()

	gz, err := gzip.NewReader(f)
	if err != nil {
		return newBinaryOpError("extract_failed", fmt.Sprintf("Invalid gzip stream: %v", err), err)
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	cleanRoot := filepath.Clean(destDir)
	var entries int
	var totalWritten int64

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return newBinaryOpError("extract_failed", fmt.Sprintf("Read tar entry: %v", err), err)
		}
		entries++
		if entries > codexMaxArchiveEntries {
			return newBinaryOpError("extract_failed", "The Codex archive exceeds the maximum allowed entry count.", nil)
		}

		// Only regular files and directories are allowed; reject symlinks, hardlinks, and special nodes.
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeDir {
			return newBinaryOpError("extract_failed", fmt.Sprintf("The Codex archive contains an unsupported entry type (%q) at %q.", hdr.Typeflag, hdr.Name), nil)
		}

		cleanRel, ok := sanitizeTarRelPath(hdr.Name)
		if !ok {
			return newBinaryOpError("extract_failed", fmt.Sprintf("The Codex archive contains an unsafe path %q.", hdr.Name), nil)
		}
		if cleanRel == "." {
			continue
		}

		targetPath := filepath.Join(cleanRoot, filepath.FromSlash(cleanRel))
		if !isPathInsideDir(targetPath, cleanRoot) {
			return newBinaryOpError("extract_failed", fmt.Sprintf("Archive path escapes target directory: %q.", hdr.Name), nil)
		}

		if hdr.Typeflag == tar.TypeDir {
			if err := os.MkdirAll(targetPath, 0755); err != nil {
				return newBinaryOpError("extract_failed", fmt.Sprintf("Create directory %q: %v", cleanRel, err), err)
			}
			continue
		}

		if hdr.Size < 0 || totalWritten+hdr.Size > codexMaxArchiveUnpackedSize {
			return newBinaryOpError("extract_failed", "The Codex archive exceeds the maximum allowed unpacked size.", nil)
		}
		if err := os.MkdirAll(filepath.Dir(targetPath), 0755); err != nil {
			return newBinaryOpError("extract_failed", fmt.Sprintf("Create parent dir for %q: %v", cleanRel, err), err)
		}

		mode := os.FileMode(hdr.Mode) & 0o777
		if mode == 0 {
			mode = 0644
		}
		out, err := os.OpenFile(targetPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
		if err != nil {
			return newBinaryOpError("extract_failed", fmt.Sprintf("Create file %q: %v", cleanRel, err), err)
		}
		written, copyErr := io.CopyN(out, tr, hdr.Size)
		closeErr := out.Close()
		if copyErr != nil && copyErr != io.EOF {
			return newBinaryOpError("extract_failed", fmt.Sprintf("Extract file %q: %v", cleanRel, copyErr), copyErr)
		}
		if written != hdr.Size {
			return newBinaryOpError("extract_failed", fmt.Sprintf("Truncated tar entry %q.", cleanRel), nil)
		}
		if closeErr != nil {
			return newBinaryOpError("extract_failed", fmt.Sprintf("Close file %q: %v", cleanRel, closeErr), closeErr)
		}
		totalWritten += written
	}
	if entries == 0 {
		return newBinaryOpError("extract_failed", "The downloaded Codex archive is empty.", nil)
	}
	return nil
}

func sanitizeTarRelPath(raw string) (string, bool) {
	if raw == "" || strings.Contains(raw, "\\") || strings.HasPrefix(raw, "/") || strings.Contains(raw, ":") {
		return "", false
	}
	trimmed := strings.TrimSuffix(raw, "/")
	if trimmed == "" || trimmed == "." {
		return ".", true
	}
	trimmed = strings.TrimPrefix(trimmed, "./")
	parts := strings.Split(trimmed, "/")
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return "", false
		}
	}
	return strings.Join(parts, "/"), true
}

func (s *Service) effectiveReleaseFeedURL() string {
	if strings.TrimSpace(s.releaseFeedURL) != "" {
		return strings.TrimSpace(s.releaseFeedURL)
	}
	return strings.TrimSpace(os.Getenv("KONG_CODEX_RELEASE_FEED_URL"))
}

type githubReleaseJSON struct {
	TagName    string `json:"tag_name"`
	Name       string `json:"name"`
	Prerelease bool   `json:"prerelease"`
	Draft      bool   `json:"draft"`
	Assets     []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
		Size               int64  `json:"size"`
		Digest             string `json:"digest"`
	} `json:"assets"`
}

type customReleaseFeedJSON struct {
	Version    string                       `json:"version"`
	Prerelease bool                         `json:"prerelease"`
	Assets     map[string]CodexReleaseAsset `json:"assets"`
	Releases   []customReleaseFeedJSON      `json:"releases,omitempty"`
}

func (s *Service) fetchLatestCodexRelease(ctx context.Context, channel string) (*CodexReleaseAsset, error) {
	target := agentHostTarget()
	if target == "" {
		return nil, newBinaryOpError("unsupported_platform", fmt.Sprintf("Unsupported OS/arch %s/%s.", runtime.GOOS, runtime.GOARCH), nil)
	}

	feedURL := s.effectiveReleaseFeedURL()
	customFeed := feedURL != ""
	if !customFeed {
		if channel == BinaryChannelBeta {
			feedURL = codexGitHubReleasesURL
		} else {
			feedURL = codexGitHubLatestURL
		}
	}

	reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, feedURL, nil)
	if err != nil {
		return nil, newBinaryOpError("check_failed", fmt.Sprintf("Invalid release feed URL: %v", err), err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "kong/"+s.version)

	resp, err := s.httpClientOrDefault().Do(req)
	if err != nil {
		if !customFeed {
			if fb, ok := pinnedFallbackAsset(target); ok {
				return &fb, nil
			}
		}
		return nil, newBinaryOpError("check_failed", fmt.Sprintf("Failed to check latest Codex release: %v", err), err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return nil, newBinaryOpError("check_failed", fmt.Sprintf("Read release feed response: %v", err), err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if !customFeed {
			if fb, ok := pinnedFallbackAsset(target); ok {
				return &fb, nil
			}
		}
		return nil, newBinaryOpError("check_failed", fmt.Sprintf("Release feed returned HTTP %d.", resp.StatusCode), nil)
	}

	if parsed, ok := parseReleaseFeedPayload(body, target, channel); ok {
		return parsed, nil
	}
	return nil, newBinaryOpError("check_failed", fmt.Sprintf("No matching Codex package asset found for %s.", target), nil)
}

func pinnedFallbackAsset(target string) (CodexReleaseAsset, bool) {
	asset, ok := pinnedAgentAssets[target]
	return asset, ok
}

func parseReleaseFeedPayload(body []byte, target, channel string) (*CodexReleaseAsset, bool) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil, false
	}

	// 1. Custom test/mirror manifest format: single object or {"releases": [...]}.
	var customFeed customReleaseFeedJSON
	if json.Unmarshal(trimmed, &customFeed) == nil {
		if len(customFeed.Releases) > 0 {
			for _, rel := range customFeed.Releases {
				if channel != BinaryChannelBeta && rel.Prerelease {
					continue
				}
				if asset, ok := assetFromCustomRelease(rel, target); ok {
					return asset, true
				}
			}
		}
		if asset, ok := assetFromCustomRelease(customFeed, target); ok {
			return asset, true
		}
	}

	// 2. GitHub releases array (e.g. channel == "beta").
	if trimmed[0] == '[' {
		var rels []githubReleaseJSON
		if json.Unmarshal(trimmed, &rels) == nil {
			for _, rel := range rels {
				if rel.Draft {
					continue
				}
				if channel != BinaryChannelBeta && rel.Prerelease {
					continue
				}
				if asset, ok := assetFromGitHubRelease(rel, target); ok {
					return asset, true
				}
			}
		}
		return nil, false
	}

	// 3. Single GitHub release object (e.g. /releases/latest).
	var rel githubReleaseJSON
	if json.Unmarshal(trimmed, &rel) == nil {
		if !rel.Draft {
			if asset, ok := assetFromGitHubRelease(rel, target); ok {
				return asset, true
			}
		}
	}
	return nil, false
}

func assetFromCustomRelease(rel customReleaseFeedJSON, target string) (*CodexReleaseAsset, bool) {
	if asset, ok := rel.Assets[target]; ok && strings.TrimSpace(asset.URL) != "" {
		if asset.Version == "" {
			asset.Version = strings.TrimSpace(rel.Version)
		}
		if asset.Target == "" {
			asset.Target = target
		}
		return &asset, true
	}
	return nil, false
}

func assetFromGitHubRelease(rel githubReleaseJSON, target string) (*CodexReleaseAsset, bool) {
	ver := parseReleaseVersionFromTag(rel.TagName)
	if ver == "" {
		ver = parseReleaseVersionFromTag(rel.Name)
	}
	if ver == "" {
		return nil, false
	}
	wantName := "codex-package-" + target + ".tar.gz"
	for _, item := range rel.Assets {
		if item.Name != wantName || strings.TrimSpace(item.BrowserDownloadURL) == "" {
			continue
		}
		return &CodexReleaseAsset{
			Version:      ver,
			Target:       target,
			URL:          item.BrowserDownloadURL,
			SHA256:       strings.TrimPrefix(strings.TrimSpace(item.Digest), "sha256:"),
			ArchiveBytes: item.Size,
		}, true
	}
	return nil, false
}

func parseReleaseVersionFromTag(tag string) string {
	clean := strings.TrimSpace(tag)
	clean = strings.TrimPrefix(clean, "rust-v")
	clean = strings.TrimPrefix(clean, "v")
	clean = strings.TrimPrefix(clean, "V")
	if !versionTokenRx.MatchString(clean) {
		return ""
	}
	return clean
}

func validateVersionString(ver string) error {
	if !versionTokenRx.MatchString(strings.TrimSpace(ver)) {
		return fmt.Errorf("invalid version format %q", ver)
	}
	return nil
}

func atomicWriteActiveVersion(managedRoot, version string) error {
	stageDir, err := os.MkdirTemp(managedRoot, ".active-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stageDir)

	data, err := json.MarshalIndent(managedActiveRecord{Version: version}, "", "  ")
	if err != nil {
		return err
	}
	tmpPath := filepath.Join(stageDir, codexManagedActiveFile)
	if err := os.WriteFile(tmpPath, append(data, '\n'), 0600); err != nil {
		return err
	}
	return os.Rename(tmpPath, filepath.Join(managedRoot, codexManagedActiveFile))
}

func (s *Service) verifyCompleteManagedRelease(
	ctx context.Context,
	versionDir string,
	expectedVersion string,
	expectedTarget string,
	expectedSHA string,
	env []string,
) (resolvedCandidate, error) {
	completeData, err := os.ReadFile(filepath.Join(versionDir, codexManagedCompleteFile))
	if err != nil {
		return resolvedCandidate{}, err
	}
	var rec managedCompleteRecord
	if err := json.Unmarshal(completeData, &rec); err != nil {
		return resolvedCandidate{}, err
	}
	if rec.Version != expectedVersion {
		return resolvedCandidate{}, errors.New("managed release version mismatch")
	}
	if expectedTarget != "" && rec.Target != "" && rec.Target != expectedTarget {
		return resolvedCandidate{}, errors.New("managed release target mismatch")
	}
	if expectedSHA != "" && rec.SHA256 != "" && !strings.EqualFold(strings.TrimPrefix(rec.SHA256, "sha256:"), strings.TrimPrefix(expectedSHA, "sha256:")) {
		return resolvedCandidate{}, errors.New("managed release sha256 mismatch")
	}
	cand, err := s.verifyUnpackedPackage(ctx, versionDir, rec.Version, rec.Target, env)
	if err != nil {
		return resolvedCandidate{}, err
	}
	cand.Source = BinarySourceManaged
	return cand, nil
}

func (s *Service) verifyUnpackedPackage(
	ctx context.Context,
	pkgDir string,
	expectedVersion string,
	expectedTarget string,
	env []string,
) (resolvedCandidate, error) {
	manifestData, err := os.ReadFile(filepath.Join(pkgDir, codexPackageManifestFile))
	if err != nil {
		return resolvedCandidate{}, newBinaryOpError("verify_failed", "The Codex package is missing codex-package.json.", err)
	}
	var manifest codexPackageManifest
	if err := json.Unmarshal(manifestData, &manifest); err != nil {
		return resolvedCandidate{}, newBinaryOpError("verify_failed", "The Codex package manifest is malformed.", err)
	}
	exeName := codexExecutableFilename()
	wantEntrypoint := "bin/" + exeName
	if manifest.LayoutVersion != 1 ||
		manifest.Version != expectedVersion ||
		(expectedTarget != "" && manifest.Target != expectedTarget) ||
		manifest.Entrypoint != wantEntrypoint {
		return resolvedCandidate{}, newBinaryOpError("verify_failed", "The downloaded Codex package manifest does not match the expected release.", nil)
	}

	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	requiredFiles := []string{
		filepath.Join("bin", exeName),
		filepath.Join("bin", "codex-code-mode-host"+ext),
		filepath.Join("codex-path", "rg"+ext),
	}
	for _, rel := range requiredFiles {
		full := filepath.Join(pkgDir, rel)
		if !isExecutableRegularFile(full) {
			return resolvedCandidate{}, newBinaryOpError("verify_failed", fmt.Sprintf("The downloaded Codex package is missing executable %s.", filepath.ToSlash(rel)), nil)
		}
	}

	binPath := filepath.Join(pkgDir, "bin", exeName)
	runEnv := prependPackageEnvDirs(env, binPath)
	probe, ok := s.probeBinaryCached(ctx, binPath, runEnv, true)
	if !ok || !probe.Version.Known || !probe.HelpOK {
		return resolvedCandidate{}, newBinaryOpError("verify_failed", "The downloaded Codex runtime failed self-check (--version / app-server --help).", nil)
	}
	if probe.Version.Raw != expectedVersion {
		return resolvedCandidate{}, newBinaryOpError("verify_failed", fmt.Sprintf("Downloaded Codex reported version %s instead of %s.", probe.Version.Raw, expectedVersion), nil)
	}
	compat, mode := classifyBinaryCompatibility(probe.Version)
	return resolvedCandidate{
		Valid:          true,
		ExecutablePath: binPath,
		RealPath:       probe.RealPath,
		PackageRoot:    pkgDir,
		Source:         BinarySourceManaged,
		Version:        probe.Version,
		VersionRaw:     probe.Version.Raw,
		Compatibility:  compat,
		ProtocolMode:   mode,
	}, nil
}

// resolveRuntimeEnvironment selects the effective Codex binary and enriched environment
// according to the persisted BinaryMode (auto / managed / custom).
func (s *Service) resolveRuntimeEnvironment(ctx context.Context) (string, []string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.binMu.Lock()
	cfg := s.binCfg
	s.binMu.Unlock()

	baseEnv, mergedPath := s.buildBaseEnvironment(ctx)
	managedCand := s.resolveManagedCandidate(ctx, baseEnv, false)
	localCand := s.resolveLocalCandidate(ctx, mergedPath, baseEnv, false)
	customCand := s.customCandidate(ctx, cfg.CustomBinaryPath, baseEnv, false)
	active := pickActiveCandidate(cfg, managedCand, localCand, customCand)

	if !active.Valid {
		if active.ErrorDetail != "" {
			return "", baseEnv, errors.New(active.ErrorDetail)
		}
		return "", baseEnv, errors.New("codex CLI binary not found")
	}
	env := prependPackageEnvDirs(baseEnv, active.ExecutablePath, active.RealPath)
	return active.ExecutablePath, env, nil
}

func (s *Service) buildBaseEnvironment(ctx context.Context) (env []string, mergedPath string) {
	if s.purePATHOnly {
		mergedPath = s.withManagedBinPath(os.Getenv("PATH"))
		return replaceOrSetEnv(os.Environ(), "PATH", mergedPath), mergedPath
	}
	s.shellProbeMu.Lock()
	probed := s.shellProbed
	cachedShellPath := s.shellProbedPath
	s.shellProbeMu.Unlock()

	shellFn := func(probeCtx context.Context, sh string) string {
		if probed {
			return cachedShellPath
		}
		res := ""
		if os.Getenv("KONG_SKIP_SHELL_PROBE") != "1" && (!strings.EqualFold(os.Getenv("CI"), "true") || os.Getenv("KONG_FORCE_SHELL_PROBE") == "1") {
			res = probeShellPath(probeCtx, sh)
		}
		s.shellProbeMu.Lock()
		s.shellProbed = true
		s.shellProbedPath = res
		s.shellProbeMu.Unlock()
		return res
	}

	mergedPath, env = buildMergedPathEnv(ctx, os.Getenv, os.Environ, os.UserHomeDir, shellFn)
	mergedPath = s.withManagedBinPath(mergedPath)
	env = replaceOrSetEnv(env, "PATH", mergedPath)
	return s.withServerEnv(env), mergedPath
}

// withServerEnv points processes this service spawns at the Kong server that
// owns them. The shared codex app-server is not started from a Kong-managed
// terminal, so without this it would inherit no endpoint at all.
func (s *Service) withServerEnv(env []string) []string {
	if s.stateDir != "" {
		env = replaceOrSetEnv(env, "KONG_STATE_DIR", s.stateDir)
	}
	if s.serverSocketPath != "" {
		env = replaceOrSetEnv(env, "KONG_SERVER_SOCK", s.serverSocketPath)
	}
	if s.serverEndpoint != "" {
		env = replaceOrSetEnv(env, "KONG_SERVER", s.serverEndpoint)
	}
	for k, v := range s.extensionAgentEnv() {
		if k != "" && v != "" {
			env = replaceOrSetEnv(env, k, v)
		}
	}
	return env
}

// withManagedBinPath puts <StateDir>/bin first so managed children can run the
// `kong` launcher without a user PATH install.
func (s *Service) withManagedBinPath(raw string) string {
	entries := dedupeStrings(splitPathList(raw))
	if dir := strings.TrimSpace(s.stateDir); dir != "" {
		binDir := filepath.Join(dir, "bin")
		out := make([]string, 0, len(entries)+1)
		out = append(out, binDir)
		for _, e := range entries {
			if strings.TrimRight(e, "/") != strings.TrimRight(binDir, "/") {
				out = append(out, e)
			}
		}
		entries = out
	}
	return strings.Join(entries, string(os.PathListSeparator))
}

func (s *Service) resolveManagedCandidate(ctx context.Context, baseEnv []string, runHelp bool) resolvedCandidate {
	managedRoot := codexManagedRootDir(s.stateDir)
	if managedRoot == "" {
		return resolvedCandidate{}
	}
	activeData, err := os.ReadFile(filepath.Join(managedRoot, codexManagedActiveFile))
	if err != nil {
		return resolvedCandidate{}
	}
	var active managedActiveRecord
	if err := json.Unmarshal(activeData, &active); err != nil || validateVersionString(active.Version) != nil {
		return resolvedCandidate{}
	}
	versionDir := filepath.Join(managedRoot, active.Version)
	completeData, err := os.ReadFile(filepath.Join(versionDir, codexManagedCompleteFile))
	if err != nil {
		return resolvedCandidate{}
	}
	var rec managedCompleteRecord
	if err := json.Unmarshal(completeData, &rec); err != nil || rec.Version != active.Version {
		return resolvedCandidate{}
	}
	binPath := filepath.Join(versionDir, "bin", codexExecutableFilename())
	if !isExecutableRegularFile(binPath) {
		return resolvedCandidate{}
	}
	runEnv := prependPackageEnvDirs(baseEnv, binPath)
	probe, ok := s.probeBinaryCached(ctx, binPath, runEnv, runHelp)
	if !ok || !probe.Version.Known {
		return resolvedCandidate{}
	}
	compat, mode := classifyBinaryCompatibility(probe.Version)
	return resolvedCandidate{
		Valid:          true,
		ExecutablePath: binPath,
		RealPath:       probe.RealPath,
		PackageRoot:    versionDir,
		Source:         BinarySourceManaged,
		Version:        probe.Version,
		VersionRaw:     probe.Version.Raw,
		Compatibility:  compat,
		ProtocolMode:   mode,
	}
}

func (s *Service) resolveLocalCandidate(ctx context.Context, mergedPath string, baseEnv []string, runHelp bool) resolvedCandidate {
	managedRoot := codexManagedRootDir(s.stateDir)
	absManaged := ""
	realManaged := ""
	if managedRoot != "" {
		absManaged, _ = filepath.Abs(managedRoot)
		if r, err := filepath.EvalSymlinks(absManaged); err == nil {
			realManaged = r
		}
	}

	exeNames := binaryCandidateNames(codexExecutableFilename())
	for _, dir := range splitPathList(mergedPath) {
		for _, exeName := range exeNames {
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
			if absManaged != "" && (isPathInsideDir(absCand, absManaged) || (realManaged != "" && isPathInsideDir(realCand, realManaged))) {
				continue
			}
			runEnv := prependPackageEnvDirs(baseEnv, absCand, realCand)
			probe, ok := s.probeBinaryCached(ctx, absCand, runEnv, runHelp)
			if !ok || !probe.Version.Known {
				continue
			}
			source, updateCmd, updateBin, updateArgs := detectBinaryOwnership(absCand, probe.RealPath, baseEnv, mergedPath)
			compat, mode := classifyBinaryCompatibility(probe.Version)
			return resolvedCandidate{
				Valid:          true,
				ExecutablePath: absCand,
				RealPath:       probe.RealPath,
				Source:         source,
				Version:        probe.Version,
				VersionRaw:     probe.Version.Raw,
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

func (s *Service) customCandidate(ctx context.Context, rawPath string, baseEnv []string, runHelp bool) resolvedCandidate {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" {
		return resolvedCandidate{
			ErrorKind:   "custom_path_invalid",
			ErrorDetail: "No custom Codex binary path is configured.",
		}
	}
	expanded := expandUserPath(trimmed)
	absPath, err := filepath.Abs(expanded)
	if err != nil || !isExecutableRegularFile(absPath) {
		return resolvedCandidate{
			ExecutablePath: expanded,
			ErrorKind:      "custom_path_invalid",
			ErrorDetail:    fmt.Sprintf("Custom Codex executable not found or not executable: %s", trimmed),
		}
	}
	runEnv := prependPackageEnvDirs(baseEnv, absPath)
	probe, ok := s.probeBinaryCached(ctx, absPath, runEnv, runHelp)
	if !ok || !probe.Version.Known {
		return resolvedCandidate{
			ExecutablePath: absPath,
			RealPath:       probe.RealPath,
			ErrorKind:      "custom_path_invalid",
			ErrorDetail:    fmt.Sprintf("Custom executable did not report a valid Codex version: %s", trimmed),
		}
	}
	compat, mode := classifyBinaryCompatibility(probe.Version)
	return resolvedCandidate{
		Valid:          true,
		ExecutablePath: absPath,
		RealPath:       probe.RealPath,
		Source:         BinarySourceCustom,
		Version:        probe.Version,
		VersionRaw:     probe.Version.Raw,
		Compatibility:  compat,
		ProtocolMode:   mode,
	}
}

func pickActiveCandidate(cfg CodexBinaryConfig, managed, local, custom resolvedCandidate) resolvedCandidate {
	switch cfg.Mode {
	case BinaryModeCustom:
		return custom
	case BinaryModeManaged:
		return managed
	default: // BinaryModeAuto
		if managed.Valid && local.Valid {
			if compareSemverStrings(managed.VersionRaw, local.VersionRaw) >= 0 {
				return managed
			}
			return local
		}
		if managed.Valid {
			return managed
		}
		if local.Valid {
			return local
		}
		return resolvedCandidate{}
	}
}

func (s *Service) probeBinaryVersionCached(ctx context.Context, binPath string, env []string) Semver {
	probe, _ := s.probeBinaryCached(ctx, binPath, env, false)
	return probe.Version
}

func (s *Service) probeBinaryCached(ctx context.Context, binPath string, env []string, runHelp bool) (cachedBinaryProbe, bool) {
	info, err := os.Stat(binPath)
	if err != nil || info.IsDir() {
		return cachedBinaryProbe{}, false
	}
	realPath := filepath.Clean(binPath)
	if r, rErr := filepath.EvalSymlinks(binPath); rErr == nil {
		realPath = filepath.Clean(r)
	}
	key := fmt.Sprintf("%s|%s|%d|%d|%d", filepath.Clean(binPath), realPath, info.Size(), info.ModTime().UnixNano(), info.Mode())

	s.binProbeMu.Lock()
	cached, ok := s.binProbeCache[key]
	s.binProbeMu.Unlock()
	if ok && (!runHelp || cached.HelpChecked) {
		return cached, cached.Version.Known
	}

	sv := cached.Version
	if !ok {
		sv = ProbeBinaryVersion(ctx, binPath, env)
	}
	helpChecked := cached.HelpChecked
	helpOK := cached.HelpOK
	if sv.Known && runHelp && !helpChecked {
		helpOK = probeAppServerHelp(ctx, binPath, env)
		helpChecked = true
	}

	entry := cachedBinaryProbe{
		RealPath:    realPath,
		Version:     sv,
		VersionRaw:  sv.Raw,
		HelpOK:      helpOK,
		HelpChecked: helpChecked,
	}

	s.binProbeMu.Lock()
	if len(s.binProbeCache) > 64 {
		clear(s.binProbeCache)
	}
	s.binProbeCache[key] = entry
	s.binProbeMu.Unlock()

	return entry, sv.Known
}

func probeAppServerHelp(ctx context.Context, binPath string, env []string) bool {
	if ctx == nil {
		ctx = context.Background()
	}
	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(probeCtx, binPath, "app-server", "--help")
	hideCmdWindow(cmd)
	if len(env) > 0 {
		cmd.Env = env
	}
	return cmd.Run() == nil
}

func (s *Service) invalidateProbeCacheUnder(root string) {
	cleanRoot := filepath.Clean(root)
	s.binProbeMu.Lock()
	for k := range s.binProbeCache {
		if strings.Contains(k, cleanRoot) {
			delete(s.binProbeCache, k)
		}
	}
	s.binProbeMu.Unlock()
}

func (s *Service) invalidateAllProbeCache() {
	s.binProbeMu.Lock()
	clear(s.binProbeCache)
	s.binProbeMu.Unlock()
}

func classifyBinaryCompatibility(sv Semver) (compat, mode string) {
	if !sv.Known {
		return "unavailable", ""
	}
	if sv.AtLeast(0, 115, 0) {
		return "supported", ProtocolModeV2
	}
	return "legacy", ProtocolModeLegacy
}

func detectBinaryOwnership(resolvedPath, realPath string, env []string, mergedPath string) (source, updateCmd, updateBin string, updateArgs []string) {
	normResolved := filepath.ToSlash(strings.ToLower(resolvedPath))
	normReal := filepath.ToSlash(strings.ToLower(realPath))
	slashReal := filepath.ToSlash(realPath)

	// 1. npm global package (`<prefix>/lib/node_modules/@openai/codex/...`)
	const npmPkgSeg = "/lib/node_modules/@openai/codex/"
	if idx := strings.LastIndex(normReal, npmPkgSeg); idx >= 0 {
		prefix := "/"
		if idx > 0 {
			prefix = slashReal[:idx]
		}
		if !strings.Contains(normReal[:idx], "/node_modules/") && (!strings.Contains(normReal[:idx], "/mise/installs/") || strings.Contains(normReal[:idx], "/mise/installs/node/")) {
			npmBin := findCommandNearOrPath(filepath.Join(prefix, "bin", "npm"), "npm", mergedPath)
			args := []string{"install", "-g", "--prefix", prefix, "@openai/codex@latest"}
			return BinarySourceNpm, "npm install -g @openai/codex@latest", npmBin, args
		}
	}

	// 2. Homebrew keg or cask (`<prefix>/(Cellar|Caskroom)/<name>/<version>/...`)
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

	// 3. pnpm global
	if strings.Contains(normResolved, "/pnpm/") || strings.Contains(normReal, "/pnpm/") {
		pnpmBin := findCommandNearOrPath("", "pnpm", mergedPath)
		args := []string{"add", "-g", "@openai/codex@latest"}
		return BinarySourcePnpm, "pnpm add -g @openai/codex@latest", pnpmBin, args
	}

	// 4. bun global
	if strings.Contains(normResolved, "/.bun/bin/") || strings.Contains(normReal, "/.bun/bin/") {
		bunBin := findCommandNearOrPath("", "bun", mergedPath)
		args := []string{"i", "-g", "@openai/codex@latest"}
		return BinarySourceBun, "bun i -g @openai/codex@latest", bunBin, args
	}

	// 5. yarn global
	if strings.Contains(normReal, "/yarn/") && strings.Contains(normReal, "/global/node_modules/") {
		yarnBin := findCommandNearOrPath("", "yarn", mergedPath)
		args := []string{"global", "add", "@openai/codex@latest"}
		return BinarySourceYarn, "yarn global add @openai/codex@latest", yarnBin, args
	}

	// 6. Volta shim
	if strings.TrimSuffix(filepath.Base(normReal), ".exe") == "volta-shim" {
		voltaBin := findCommandNearOrPath("", "volta", mergedPath)
		args := []string{"install", "@openai/codex@latest"}
		return BinarySourceVolta, "volta install @openai/codex@latest", voltaBin, args
	}

	// 7. mise
	if strings.Contains(normResolved, "/mise/") || strings.Contains(normReal, "/mise/") {
		miseBin := findCommandNearOrPath("", "mise", mergedPath)
		args := []string{"upgrade", "codex"}
		return BinarySourceMise, "mise upgrade codex", miseBin, args
	}

	_ = env
	return BinarySourceSystem, "", "", nil
}

func findCommandNearOrPath(preferred, name, mergedPath string) string {
	if preferred != "" && isExecutableRegularFile(preferred) {
		return preferred
	}
	if p, err := findBinaryInPath(mergedPath, name); err == nil {
		return p
	}
	return name
}

func (s *Service) queryHomebrewLatestVersion(ctx context.Context, brewBin, pkgName string, cask bool, env []string) (string, error) {
	infoCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	args := []string{"info", "--json=v2", pkgName}
	if cask {
		args = []string{"info", "--json=v2", "--cask", pkgName}
	}
	cmd := exec.CommandContext(infoCtx, brewBin, args...)
	hideCmdWindow(cmd)
	cmd.Env = env
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	var parsed struct {
		Formulae []struct {
			Versions struct {
				Stable string `json:"stable"`
			} `json:"versions"`
		} `json:"formulae"`
		Casks []struct {
			Version string `json:"version"`
		} `json:"casks"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		return "", err
	}
	if cask && len(parsed.Casks) > 0 {
		v := strings.TrimSpace(strings.Split(parsed.Casks[0].Version, ",")[0])
		if v != "" && v != "latest" {
			return v, nil
		}
	}
	if len(parsed.Formulae) > 0 {
		v := strings.TrimSpace(parsed.Formulae[0].Versions.Stable)
		if v != "" && v != "latest" {
			return v, nil
		}
	}
	return "", nil
}

func (s *Service) broadcastCurrentBinaryState(ctx context.Context) {
	st := s.buildBinaryState(ctx)
	s.maybeBroadcastBinaryState(st)
}

func (s *Service) maybeBroadcastBinaryState(st CodexBinaryState) {
	if s.onBinaryStateChanged == nil {
		return
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return
	}
	encoded := string(raw)

	s.binMu.Lock()
	unchanged := encoded == s.binLastBroadcast
	if !unchanged {
		s.binLastBroadcast = encoded
	}
	s.binMu.Unlock()

	if !unchanged {
		s.onBinaryStateChanged(st)
	}
}

func (s *Service) buildBinaryState(ctx context.Context) CodexBinaryState {
	s.binMu.Lock()
	defer s.binMu.Unlock()
	return s.buildBinaryStateLocked(ctx)
}

func (s *Service) buildBinaryStateLocked(ctx context.Context) CodexBinaryState {
	cfg := normalizeCodexBinaryConfig(s.binCfg)
	baseEnv, mergedPath := s.buildBaseEnvironment(ctx)
	managedCand := s.resolveManagedCandidate(ctx, baseEnv, false)
	localCand := s.resolveLocalCandidate(ctx, mergedPath, baseEnv, false)
	customCand := s.customCandidate(ctx, cfg.CustomBinaryPath, baseEnv, false)
	active := pickActiveCandidate(cfg, managedCand, localCand, customCand)

	managedRoot := codexManagedRootDir(s.stateDir)
	managedExists := false
	if managedRoot != "" {
		if entries, err := os.ReadDir(managedRoot); err == nil && len(entries) > 0 {
			managedExists = true
		}
	}

	s.procMu.Lock()
	daemonRunning := s.proc != nil && !s.closed
	daemonBin := s.codexPath
	daemonForceRecycle := s.procForceRecycle
	s.procMu.Unlock()

	restartReq := false
	if daemonRunning && (daemonForceRecycle || (daemonBin != "" && active.Valid && !sameBinaryPath(daemonBin, active.ExecutablePath))) {
		restartReq = true
	}

	latestVer := s.binCachedLatest
	updateAvail := false
	if latestVer != "" && active.Valid && active.VersionRaw != "" {
		updateAvail = compareSemverStrings(active.VersionRaw, latestVer) < 0
	}

	phase := s.binPhase
	if phase == "" {
		phase = BinaryPhaseIdle
	}

	target := agentHostTarget()
	canInstallManaged := managedRoot != "" && (target != "" || s.effectiveReleaseFeedURL() != "")
	canUpdate := false
	if active.Source == BinarySourceManaged || (active.Source == BinarySourceSystem && cfg.Mode == BinaryModeAuto) {
		canUpdate = canInstallManaged && updateAvail
	} else if active.UpdateCommand != "" {
		canUpdate = updateAvail
	}

	errKind := s.binErrorKind
	errDetail := s.binErrorDetail
	if !active.Valid && active.ErrorKind != "" && errKind == "" && !s.isBinaryPhaseActiveLocked() {
		errKind = active.ErrorKind
		errDetail = active.ErrorDetail
	}

	totalBytes := s.binTotalBytes
	if totalBytes == 0 && s.binCachedAsset != nil {
		totalBytes = s.binCachedAsset.ArchiveBytes
	} else if totalBytes == 0 && target != "" && s.effectiveReleaseFeedURL() == "" {
		if fb, ok := pinnedFallbackAsset(target); ok {
			totalBytes = fb.ArchiveBytes
			if latestVer == "" && active.Source == BinarySourceManaged && active.VersionRaw != "" && compareSemverStrings(active.VersionRaw, fb.Version) < 0 {
				latestVer = fb.Version
				updateAvail = true
				canUpdate = canInstallManaged
			}
		}
	}

	removePlan := binaryRemovalPlan{}
	if active.Valid && active.Source != BinarySourceManaged && cfg.Mode != BinaryModeCustom {
		removePlan = removalPlanForResolvedCandidate(EngineCodex, active, baseEnv, mergedPath)
	}

	return CodexBinaryState{
		Driver:                EngineCodex,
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
		CanRemoveManaged:      managedExists || managedCand.Valid,
		CanRemove:             removePlan.valid(),
		RemoveCommand:         removePlan.Command,
		RemoveBin:             removePlan.Bin,
		RemoveArgs:            removePlan.Args,
		RemoveEnv:             removePlan.Env,
		RemovePaths:           removePlan.Paths,
		ActiveSessionCount:    s.activeTurnCount(),
		DaemonRunning:         daemonRunning,
		DaemonBinaryPath:      daemonBin,
		RestartRequired:       restartReq,
		Phase:                 phase,
		OperationID:           s.binOperationID,
		TargetVersion:         s.binTargetVersion,
		DownloadedBytes:       s.binDownloaded,
		TotalBytes:            totalBytes,
		ProgressLine:          s.binProgressLine,
		ErrorKind:             errKind,
		ErrorDetail:           errDetail,
		LastCheckedAt:         s.binLastCheckedAt,
	}
}

func (s *Service) httpClientOrDefault() *http.Client {
	if s.httpClient != nil {
		return s.httpClient
	}
	return http.DefaultClient
}

func (s *Service) activeTurnCount() int {
	return s.ActiveTurnCount()
}

func (s *Service) activeTurnCountForEngine(engine string) int {
	if s == nil || s.store == nil {
		return 0
	}
	seen := s.activeSessionIDs(time.Now())
	if len(seen) == 0 {
		return 0
	}
	engine = strings.ToLower(strings.TrimSpace(engine))
	count := 0
	for id := range seen {
		sess, _, ok := s.store.FindSessionAny(id)
		if !ok {
			continue
		}
		sessEngine := strings.ToLower(strings.TrimSpace(sess.EffectiveEngine()))
		if sessEngine == "" {
			sessEngine = EngineCodex
		}
		if sessEngine == engine {
			count++
		}
	}
	return count
}

func (s *Service) recycleIdleProcess(onlyIfInside string) (recycled bool, deferred bool) {
	if s.activeTurnCount() > 0 {
		return false, true
	}
	s.procMu.Lock()
	proc := s.proc
	binPath := s.codexPath
	if proc == nil || s.closed {
		s.procMu.Unlock()
		return false, false
	}
	if onlyIfInside != "" {
		absInside, _ := filepath.Abs(onlyIfInside)
		absBin, _ := filepath.Abs(binPath)
		realInside := absInside
		if r, err := filepath.EvalSymlinks(absInside); err == nil {
			realInside = r
		}
		realBin := absBin
		if r, err := filepath.EvalSymlinks(absBin); err == nil {
			realBin = r
		}
		if !isPathInsideDir(absBin, absInside) && !isPathInsideDir(realBin, realInside) {
			s.procMu.Unlock()
			return false, false
		}
	}
	unsubs := s.unsubs
	s.proc = nil
	s.procNeedsRecycle = false
	s.procForceRecycle = false
	s.codexPath = ""
	s.unsubs = nil
	s.loadedThreads = make(map[string]bool)
	s.procMu.Unlock()

	for _, unsub := range unsubs {
		if unsub != nil {
			unsub()
		}
	}
	s.invalidateSkillsCache()
	_ = proc.Close()
	return true, false
}

func (s *Service) hasPendingDaemonRecycle() bool {
	if s == nil {
		return false
	}
	s.procMu.Lock()
	pending := s.proc != nil && !s.closed && (s.procNeedsRecycle || s.procForceRecycle)
	s.procMu.Unlock()
	return pending
}

func (s *Service) maybeRecycleDeferredDaemon() bool {
	if !s.hasPendingDaemonRecycle() || s.activeTurnCount() > 0 {
		return false
	}
	s.procMu.Lock()
	force := s.procForceRecycle
	s.procMu.Unlock()

	_, _, _ = s.resolveAndSyncDaemonWithForce(context.Background(), force)
	s.procMu.Lock()
	recycled := s.proc == nil && !s.closed
	s.procMu.Unlock()
	s.maybeBroadcastBinaryState(s.buildBinaryState(context.Background()))
	return recycled
}

func (s *Service) maybeRecycleDeferredDaemonAsync() {
	if !s.hasPendingDaemonRecycle() {
		return
	}
	go func() {
		_ = s.maybeRecycleDeferredDaemon()
	}()
}

func prependPackageEnvDirs(baseEnv []string, paths ...string) []string {
	var extra []string
	for _, p := range paths {
		clean := strings.TrimSpace(p)
		if clean == "" {
			continue
		}
		binDir := filepath.Dir(clean)
		if info, err := os.Stat(binDir); err == nil && info.IsDir() {
			extra = append(extra, binDir)
		}
		pkgRoot := filepath.Dir(binDir)
		codexPathDir := filepath.Join(pkgRoot, "codex-path")
		if info, err := os.Stat(codexPathDir); err == nil && info.IsDir() {
			extra = append(extra, codexPathDir)
		}
	}
	if len(extra) == 0 {
		return baseEnv
	}
	return prependPathToEnv(baseEnv, extra...)
}

func isExecutableRegularFile(path string) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	if runtime.GOOS != "windows" && info.Mode()&0o111 == 0 {
		return false
	}
	return info.Size() > 0 || runtime.GOOS == "windows"
}

func isPathInsideDir(candidate, dir string) bool {
	if candidate == "" || dir == "" {
		return false
	}
	cleanCand := filepath.Clean(candidate)
	cleanDir := filepath.Clean(dir)
	rel, err := filepath.Rel(cleanDir, cleanCand)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func expandUserPath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			return home
		}
	}
	if strings.HasPrefix(trimmed, "~/") || strings.HasPrefix(trimmed, "~\\") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, trimmed[2:])
		}
	}
	return trimmed
}

func compareSemverStrings(a, b string) int {
	aCore, aPre, _ := strings.Cut(strings.TrimPrefix(strings.TrimSpace(a), "v"), "-")
	bCore, bPre, _ := strings.Cut(strings.TrimPrefix(strings.TrimSpace(b), "v"), "-")
	aParts := strings.Split(aCore, ".")
	bParts := strings.Split(bCore, ".")
	for i := 0; i < 3; i++ {
		var av, bv int
		if i < len(aParts) {
			av, _ = strconv.Atoi(aParts[i])
		}
		if i < len(bParts) {
			bv, _ = strconv.Atoi(bParts[i])
		}
		if av != bv {
			if av < bv {
				return -1
			}
			return 1
		}
	}
	if aPre == bPre {
		return 0
	}
	if aPre == "" {
		return 1
	}
	if bPre == "" {
		return -1
	}
	if aPre < bPre {
		return -1
	}
	return 1
}

func newBinaryOpID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err == nil {
		return "binop-" + hex.EncodeToString(b[:])
	}
	return fmt.Sprintf("binop-%d", time.Now().UnixNano())
}
