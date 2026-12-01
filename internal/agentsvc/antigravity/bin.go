//go:build !ios && !android

package antigravity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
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
		"GEMINI_HOME":                       true,
		"AGY_ACP_FORCE_FILE_STORAGE":        true,
		"AGY_CLI_FORCE_FILE_TOKEN_STORAGE":  true,
		"ANTIGRAVITY_HARNESS_PATH":          true,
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
// against the exact target platform, semver >= 1.5.1, SHA-512 digest, and GCS bucket layout.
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
	if !ok || !sv.AtLeast(1, 5, 1) {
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
		if agentsvc.ExtractVersionToken(a.Version) == "" || a.URL == "" {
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

func (d *Driver) initAntigravityBinaryManager() {
	d.agy.bin.mu.Lock()
	d.agy.bin.cfg = agentsvc.NormalizeProviderBinaryConfig(agentproto.ProviderBinaryConfig{})
	var loadedProbes map[string]persistedAgyProbe
	var doc persistedAntigravityBinaryConfig
	if d.svc.ReadConfigJSON(antigravityBinaryConfigKey, &doc) {
		d.agy.bin.cfg = agentsvc.NormalizeProviderBinaryConfig(doc.Config)
		d.agy.bin.cachedLatest = strings.TrimSpace(doc.CachedLatestVersion)
		d.agy.bin.cachedAsset = doc.CachedAsset
		d.agy.bin.lastCheckedAt = doc.LastCheckedAt
		loadedProbes = doc.ProbeCache
	}
	d.agy.bin.mu.Unlock()

	d.agy.bin.probes.Import(loadedProbes)

	if managedRoot := antigravityManagedRootDir(d.svc.StateDir()); managedRoot != "" {
		agentsvc.CleanupStaleBinaryStaging(managedRoot)
	}
	if stagingRoot := antigravityStagingRootDir(d.svc.StateDir()); stagingRoot != "" {
		agentsvc.CleanupStaleBinaryStaging(stagingRoot)
	}

	d.agy.bin.mu.Lock()
	d.rescheduleAntigravityAutoCheckLocked(agentsvc.BinaryAutoScheduleBoot)
	d.agy.bin.mu.Unlock()
}

func (d *Driver) shouldScheduleAntigravityAutoCheckLocked() bool {
	return agentsvc.ShouldRunBackgroundBinaryChecks(d.agy.bin.cfg, d.effectiveAntigravityReleaseFeedURL())
}

func (d *Driver) rescheduleAntigravityAutoCheckLocked(mode agentsvc.BinaryAutoScheduleMode) {
	if d.agy.bin.autoTimer != nil {
		d.agy.bin.autoTimer.Stop()
		d.agy.bin.autoTimer = nil
	}
	if d.svc.Closed() || !d.shouldScheduleAntigravityAutoCheckLocked() {
		return
	}
	interval := d.svc.EffectiveBinaryCheckInterval(d.agy.bin.cfg)
	delay := agentsvc.ComputeBinaryAutoDelay(mode, d.agy.bin.lastCheckedAt, interval, 10*time.Second, d.svc.BinaryAutoCheckStartupDelay())
	d.agy.bin.autoTimer = time.AfterFunc(delay, d.runScheduledAntigravityAutoCheck)
}

func (d *Driver) runScheduledAntigravityAutoCheck() {
	d.agy.bin.mu.Lock()
	if d.svc.Closed() || !d.shouldScheduleAntigravityAutoCheckLocked() {
		d.agy.bin.autoTimer = nil
		d.agy.bin.mu.Unlock()
		return
	}
	d.agy.bin.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	_, _ = d.autoCheckBinary(ctx, true)

	d.agy.bin.mu.Lock()
	if !d.svc.Closed() {
		d.rescheduleAntigravityAutoCheckLocked(agentsvc.BinaryAutoScheduleNextInterval)
	}
	d.agy.bin.mu.Unlock()
}

// autoCheckBinary checks for Antigravity CLI updates if installed and overdue (or force=true),
// and starts a background update when UpdatePolicy == "auto" and no sessions/leases are active.
func (d *Driver) autoCheckBinary(ctx context.Context, force bool) (agentproto.ProviderBinaryState, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	d.agy.bin.mu.Lock()
	cfg := d.agy.bin.cfg
	lastChecked := d.agy.bin.lastCheckedAt
	active := d.isAgyPhaseActiveLocked()
	leases := d.activeAgyLeaseCountLocked()
	interval := d.svc.EffectiveBinaryCheckInterval(cfg)
	d.agy.bin.mu.Unlock()

	cur := d.binaryStatus(ctx)
	if cfg.UpdatePolicy == agentproto.BinaryUpdatePolicyManual || !cur.Installed || active {
		return cur, nil
	}
	overdue := force || lastChecked <= 0 || time.Since(time.UnixMilli(lastChecked)) >= interval
	if !overdue {
		if cfg.UpdatePolicy == agentproto.BinaryUpdatePolicyAuto && cur.UpdateAvailable && cur.CanUpdate && cur.ActiveSessionCount == 0 && leases == 0 {
			return d.startBinaryUpdate(ctx)
		}
		return cur, nil
	}
	checked, err := d.checkBinaryUpdates(ctx)
	if err == nil && cfg.UpdatePolicy == agentproto.BinaryUpdatePolicyAuto &&
		checked.Installed && checked.UpdateAvailable && checked.CanUpdate && checked.ActiveSessionCount == 0 {
		d.agy.bin.mu.Lock()
		curLeases := d.activeAgyLeaseCountLocked()
		d.agy.bin.mu.Unlock()
		if curLeases == 0 {
			return d.startBinaryUpdate(ctx)
		}
	}
	return checked, err
}

func (d *Driver) closeAntigravityBinaryManager() {
	d.agy.bin.mu.Lock()
	timer := d.agy.bin.autoTimer
	d.agy.bin.autoTimer = nil
	cancel := d.agy.bin.opCancel
	d.agy.bin.opCancel = nil
	d.agy.bin.mu.Unlock()

	if timer != nil {
		timer.Stop()
	}
	if cancel != nil {
		cancel()
	}
}

func (d *Driver) saveAntigravityBinaryConfigLocked() error {
	doc := persistedAntigravityBinaryConfig{
		Config:              d.agy.bin.cfg,
		CachedLatestVersion: d.agy.bin.cachedLatest,
		CachedAsset:         d.agy.bin.cachedAsset,
		LastCheckedAt:       d.agy.bin.lastCheckedAt,
		ProbeCache:          d.agy.bin.probes.Export(),
	}
	return d.svc.WriteConfigJSON(antigravityBinaryConfigKey, doc)
}

func (d *Driver) isAgyPhaseActiveLocked() bool {
	switch d.agy.bin.phase {
	case agentproto.BinaryPhaseChecking, agentproto.BinaryPhaseDownloading, agentproto.BinaryPhaseExtracting, agentproto.BinaryPhaseVerifying, agentproto.BinaryPhaseUpdating, agentproto.BinaryPhaseRemoving:
		return true
	default:
		return false
	}
}

func (d *Driver) activeAgyLeaseCountLocked() int {
	total := 0
	for _, n := range d.agy.bin.leases {
		if n > 0 {
			total += n
		}
	}
	return total
}

// AntigravityProbeCount returns the number of subprocess probes executed by this Service instance.
func (d *Driver) AntigravityProbeCount() int64 {
	return d.agy.bin.probeCount.Load()
}

// binaryStatus inspects the active Antigravity CLI runtime (`agy` on PATH or Kong-managed)
// using the persisted file-fingerprint probe cache so unchanged binaries spawn 0 subprocesses.
func (d *Driver) binaryStatus(ctx context.Context) agentproto.ProviderBinaryState {
	if ctx == nil {
		ctx = context.Background()
	}
	return d.buildAntigravityBinaryState(ctx)
}

// AcquireAntigravityBinary resolves the active Antigravity executable and holds a reference-counted
// directory lease on a Kong-managed version until releaseFn is invoked.
func (d *Driver) AcquireAntigravityBinary(ctx context.Context) (executablePath string, env []string, releaseFn func(), err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	d.agy.bin.mu.Lock()
	cfg := d.agy.bin.cfg
	d.agy.bin.mu.Unlock()

	baseEnv, mergedPath := d.svc.BuildBaseEnvironment(ctx)
	managedCand := d.resolveAntigravityManagedCandidate(ctx, baseEnv)
	localCand := d.resolveAntigravityLocalCandidate(ctx, mergedPath, baseEnv)
	customCand := d.customAntigravityCandidate(ctx, cfg.CustomBinaryPath, baseEnv)
	active := pickAntigravityActiveCandidate(cfg, managedCand, localCand, customCand)
	if !active.Valid {
		if active.ErrorDetail != "" {
			return "", baseEnv, func() {}, errors.New(active.ErrorDetail)
		}
		return "", baseEnv, func() {}, errors.New("antigravity CLI (agy) not found")
	}
	if active.Compatibility == "legacy" {
		return "", baseEnv, func() {}, antigravityIncompatibleVersionError(active.VersionRaw)
	}

	leaseDir := active.PackageRoot
	if leaseDir != "" {
		d.agy.bin.mu.Lock()
		d.agy.bin.leases[leaseDir]++
		d.agy.bin.mu.Unlock()
	}
	released := false
	release := func() {
		if leaseDir == "" {
			return
		}
		d.agy.bin.mu.Lock()
		defer d.agy.bin.mu.Unlock()
		if released {
			return
		}
		released = true
		rem := d.agy.bin.leases[leaseDir] - 1
		if rem > 0 {
			d.agy.bin.leases[leaseDir] = rem
		} else {
			delete(d.agy.bin.leases, leaseDir)
		}
	}
	return active.ExecutablePath, baseEnv, release, nil
}

// configureBinary persists Antigravity binary resolution mode, custom binary path,
// release channel, and auto-update settings.
func (d *Driver) configureBinary(ctx context.Context, cfg agentproto.ProviderBinaryConfig) (agentproto.ProviderBinaryState, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	nextCfg := agentsvc.NormalizeProviderBinaryConfig(cfg)

	d.agy.bin.mu.Lock()
	prevCfg := d.agy.bin.cfg
	channelChanged := prevCfg.Channel != nextCfg.Channel
	modeOrPathChanged := prevCfg.Mode != nextCfg.Mode || prevCfg.CustomBinaryPath != nextCfg.CustomBinaryPath
	scheduleChanged := prevCfg.UpdatePolicy != nextCfg.UpdatePolicy || prevCfg.CheckIntervalHours != nextCfg.CheckIntervalHours || channelChanged
	promotedToAuto := prevCfg.UpdatePolicy != agentproto.BinaryUpdatePolicyAuto && nextCfg.UpdatePolicy == agentproto.BinaryUpdatePolicyAuto
	d.agy.bin.cfg = nextCfg
	if channelChanged {
		d.agy.bin.cachedLatest = ""
		d.agy.bin.cachedAsset = nil
		d.agy.bin.lastCheckedAt = 0
	}
	if modeOrPathChanged && d.agy.bin.phase == agentproto.BinaryPhaseFailed {
		d.agy.bin.phase = agentproto.BinaryPhaseIdle
		d.agy.bin.errorKind = ""
		d.agy.bin.errorDetail = ""
	}
	err := d.saveAntigravityBinaryConfigLocked()
	if err == nil && scheduleChanged {
		d.rescheduleAntigravityAutoCheckLocked(agentsvc.BinaryAutoScheduleConfigChange)
	}
	leases := d.activeAgyLeaseCountLocked()
	d.agy.bin.mu.Unlock()

	st := d.buildAntigravityBinaryState(ctx)
	if err == nil && promotedToAuto && st.Installed && st.UpdateAvailable && st.CanUpdate && st.ActiveSessionCount == 0 && leases == 0 && !agentsvc.IsBinaryPhaseActive(st.Phase) {
		if upSt, upErr := d.startBinaryUpdate(ctx); upErr == nil {
			return upSt, nil
		}
	}
	d.maybeBroadcastAntigravityBinaryState(st)
	return st, err
}

// checkBinaryUpdates queries Google's official Antigravity CLI manifest (or Homebrew when brew-owned).
func (d *Driver) checkBinaryUpdates(ctx context.Context) (agentproto.ProviderBinaryState, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	d.agy.bin.mu.Lock()
	if d.isAgyPhaseActiveLocked() {
		d.agy.bin.mu.Unlock()
		return d.buildAntigravityBinaryState(ctx), agentsvc.NewBinaryOpError("already_running", "Another Antigravity binary operation is already in progress.", nil)
	}
	cfg := d.agy.bin.cfg
	d.agy.bin.phase = agentproto.BinaryPhaseChecking
	d.agy.bin.errorKind = ""
	d.agy.bin.errorDetail = ""
	d.agy.bin.progressLine = ""
	d.agy.bin.mu.Unlock()

	d.broadcastCurrentAntigravityBinaryState(ctx)

	baseEnv, mergedPath := d.svc.BuildBaseEnvironment(ctx)
	managedCand := d.resolveAntigravityManagedCandidate(ctx, baseEnv)
	localCand := d.resolveAntigravityLocalCandidate(ctx, mergedPath, baseEnv)
	active := pickAntigravityActiveCandidate(cfg, managedCand, localCand, d.customAntigravityCandidate(ctx, cfg.CustomBinaryPath, baseEnv))

	var (
		latestVer string
		asset     *agentproto.AntigravityReleaseAsset
		err       error
	)

	explicitFeed := d.effectiveAntigravityReleaseFeedURL() != ""
	if !explicitFeed && active.Source == agentproto.BinarySourceHomebrew && active.UpdateBin != "" && len(active.UpdateArgs) > 0 {
		formula := active.UpdateArgs[len(active.UpdateArgs)-1]
		cask := len(active.UpdateArgs) >= 3 && active.UpdateArgs[1] == "--cask"
		if brewVer, bErr := d.svc.QueryHomebrewLatestVersion(ctx, active.UpdateBin, formula, cask, baseEnv); bErr == nil && brewVer != "" {
			latestVer = brewVer
		}
	}

	fetched, fErr := d.fetchLatestAntigravityRelease(ctx)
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

	d.agy.bin.mu.Lock()
	if err != nil {
		var opErr *agentsvc.BinaryOpError
		if errors.As(err, &opErr) {
			d.agy.bin.errorKind = opErr.Kind
			d.agy.bin.errorDetail = opErr.Detail
		} else {
			d.agy.bin.errorKind = "check_failed"
			d.agy.bin.errorDetail = err.Error()
		}
		d.agy.bin.phase = agentproto.BinaryPhaseFailed
	} else {
		d.agy.bin.cachedLatest = latestVer
		if asset != nil {
			d.agy.bin.cachedAsset = asset
		}
		d.agy.bin.lastCheckedAt = time.Now().UnixMilli()
		d.agy.bin.phase = agentproto.BinaryPhaseIdle
		d.agy.bin.errorKind = ""
		d.agy.bin.errorDetail = ""
		_ = d.saveAntigravityBinaryConfigLocked()
	}
	d.agy.bin.mu.Unlock()

	st := d.buildAntigravityBinaryState(ctx)
	d.maybeBroadcastAntigravityBinaryState(st)
	return st, err
}

// startBinaryInstall adopts an existing PATH `agy` installation directly if present,
// or downloads, verifies (SHA-512 + ACP initialize), and activates a single Kong-managed copy.
func (d *Driver) startBinaryInstall(ctx context.Context, opts agentproto.ProviderInstallOptions) (agentproto.ProviderBinaryState, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	managedRoot := antigravityManagedRootDir(d.svc.StateDir())
	if managedRoot == "" {
		return d.buildAntigravityBinaryState(ctx), agentsvc.NewBinaryOpError("managed_unavailable", "Managed Antigravity installation requires a state directory.", nil)
	}
	_, _, _, supported := antigravityHostTarget()
	if !supported && d.effectiveAntigravityReleaseFeedURL() == "" {
		return d.buildAntigravityBinaryState(ctx), agentsvc.NewBinaryOpError("unsupported_platform", fmt.Sprintf("Google does not publish an Antigravity CLI runtime for %s/%s.", runtime.GOOS, runtime.GOARCH), nil)
	}
	if runtime.GOOS == "linux" && runtime.GOARCH == "arm64" && os.Getpagesize() > 4096 {
		return d.buildAntigravityBinaryState(ctx), agentsvc.NewBinaryOpError("large_page_kernel", "Google's linux-arm64 Antigravity runtime requires a kernel with 4 KiB memory pages.", nil)
	}

	d.agy.bin.mu.Lock()
	if d.isAgyPhaseActiveLocked() {
		st := d.buildAntigravityBinaryStateLocked(ctx)
		d.agy.bin.mu.Unlock()
		return st, nil
	}

	cfg := d.agy.bin.cfg
	baseEnv, mergedPath := d.svc.BuildBaseEnvironment(ctx)
	localCand := d.resolveAntigravityLocalCandidate(ctx, mergedPath, baseEnv)
	// Single-copy invariant: if `agy` is already installed on PATH, adopt it directly instead of downloading a duplicate.
	if !opts.Reinstall && strings.TrimSpace(opts.Version) == "" && cfg.Mode != agentproto.BinaryModeCustom && localCand.Valid {
		d.reconcileAntigravitySingleCopyLocked(localCand)
		d.agy.bin.phase = agentproto.BinaryPhaseSucceeded
		d.agy.bin.operationID = ""
		d.agy.bin.downloaded = 0
		d.agy.bin.totalBytes = 0
		d.agy.bin.progressLine = ""
		d.agy.bin.errorKind = ""
		d.agy.bin.errorDetail = ""
		st := d.buildAntigravityBinaryStateLocked(ctx)
		d.agy.bin.mu.Unlock()
		d.maybeBroadcastAntigravityBinaryState(st)
		return st, nil
	}

	return d.launchAntigravityDownloadLocked(ctx, opts, managedRoot, "", "")
}

func (d *Driver) launchAntigravityDownloadLocked(
	ctx context.Context,
	opts agentproto.ProviderInstallOptions,
	managedRoot string,
	inPlaceRealPath string,
	inPlaceExecPath string,
) (agentproto.ProviderBinaryState, error) {
	opID := agentsvc.NewBinaryOpID()
	opCtx, opCancel := context.WithCancel(context.Background())
	var preAsset *agentproto.AntigravityReleaseAsset
	if d.agy.bin.phase != agentproto.BinaryPhaseFailed && d.agy.bin.phase != agentproto.BinaryPhaseCancelled &&
		d.agy.bin.cachedAsset != nil && (opts.Version == "" || opts.Version == d.agy.bin.cachedAsset.Version) {
		cp := *d.agy.bin.cachedAsset
		preAsset = &cp
	}

	d.agy.bin.opCancel = opCancel
	d.agy.bin.operationID = opID
	d.agy.bin.phase = agentproto.BinaryPhaseDownloading
	d.agy.bin.downloaded = 0
	d.agy.bin.progressLine = ""
	d.agy.bin.errorKind = ""
	d.agy.bin.errorDetail = ""
	if preAsset != nil {
		d.agy.bin.targetVersion = preAsset.Version
		d.agy.bin.totalBytes = preAsset.ArchiveBytes
	} else {
		d.agy.bin.targetVersion = strings.TrimSpace(opts.Version)
		d.agy.bin.totalBytes = 0
	}
	st := d.buildAntigravityBinaryStateLocked(ctx)
	d.agy.bin.mu.Unlock()

	d.maybeBroadcastAntigravityBinaryState(st)

	go d.runAntigravityInstallWorker(opCtx, opID, opts, preAsset, managedRoot, inPlaceRealPath, inPlaceExecPath)
	return st, nil
}

// startBinaryUpdate updates the single active Antigravity CLI copy in place:
//   - Package-manager installs (Homebrew, mise, npm, etc.) run their native upgrade command.
//   - Adopted standalone PATH installs (such as ~/.local/bin/agy) atomically update that exact binary in place
//     after SHA-512 and ACP initialize verification (or fall back to `agy update` if the directory is root-owned),
//     keeping strictly one copy on the machine.
//   - Kong-managed installs update `<stateDir>/tools/antigravity` and prune superseded unleased versions.
func (d *Driver) startBinaryUpdate(ctx context.Context) (agentproto.ProviderBinaryState, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	managedRoot := antigravityManagedRootDir(d.svc.StateDir())

	d.agy.bin.mu.Lock()
	if d.isAgyPhaseActiveLocked() {
		st := d.buildAntigravityBinaryStateLocked(ctx)
		d.agy.bin.mu.Unlock()
		return st, nil
	}
	cfg := d.agy.bin.cfg
	baseEnv, mergedPath := d.svc.BuildBaseEnvironment(ctx)
	managedCand := d.resolveAntigravityManagedCandidate(ctx, baseEnv)
	localCand := d.resolveAntigravityLocalCandidate(ctx, mergedPath, baseEnv)
	customCand := d.customAntigravityCandidate(ctx, cfg.CustomBinaryPath, baseEnv)
	active := pickAntigravityActiveCandidate(cfg, managedCand, localCand, customCand)

	if d.agy.bin.cachedAsset != nil && active.VersionRaw != "" && agentsvc.CompareSemverStrings(active.VersionRaw, d.agy.bin.cachedAsset.Version) >= 0 {
		d.agy.bin.cachedAsset = nil
	}

	// 1. Adopted package-manager upgrade path (Homebrew, npm, pnpm, bun, yarn, volta, mise).
	if active.Valid && active.Source != agentproto.BinarySourceManaged && active.Source != agentproto.BinarySourceSystem && active.Source != agentproto.BinarySourceCustom &&
		active.UpdateBin != "" && len(active.UpdateArgs) > 0 {
		return d.startAntigravityCommandUpdateLocked(ctx, active.UpdateBin, active.UpdateArgs, active.UpdateCommand, baseEnv)
	}

	// 2. Adopted standalone PATH binary (e.g. ~/.local/bin/agy): update that single file in place.
	if active.Valid && active.Source == agentproto.BinarySourceSystem {
		targetReal := active.RealPath
		if targetReal == "" {
			targetReal = active.ExecutablePath
		}
		if targetReal != "" && isDirectoryWritable(filepath.Dir(targetReal)) && managedRoot != "" {
			return d.launchAntigravityDownloadLocked(ctx, agentproto.ProviderInstallOptions{Reinstall: true}, managedRoot, targetReal, active.ExecutablePath)
		}
		// Directory requires elevated/external updater: run `agy update` on the existing binary.
		if active.ExecutablePath != "" {
			desc := filepath.Base(active.ExecutablePath) + " update"
			return d.startAntigravityCommandUpdateLocked(ctx, active.ExecutablePath, []string{"update"}, desc, baseEnv)
		}
	}

	// 3. Kong-managed runtime (or uninstalled state).
	if active.Source == agentproto.BinarySourceManaged || (!active.Valid && cfg.Mode != agentproto.BinaryModeCustom) {
		if managedRoot == "" {
			d.agy.bin.mu.Unlock()
			return d.buildAntigravityBinaryState(ctx), agentsvc.NewBinaryOpError("managed_unavailable", "Managed Antigravity installation requires a state directory.", nil)
		}
		return d.launchAntigravityDownloadLocked(ctx, agentproto.ProviderInstallOptions{Reinstall: false}, managedRoot, "", "")
	}

	d.agy.bin.mu.Unlock()
	return d.buildAntigravityBinaryState(ctx), agentsvc.NewBinaryOpError("custom_not_updatable", "Custom Antigravity executable cannot be updated automatically.", nil)
}

func (d *Driver) startAntigravityCommandUpdateLocked(
	ctx context.Context,
	binPath string,
	args []string,
	desc string,
	env []string,
) (agentproto.ProviderBinaryState, error) {
	opID := agentsvc.NewBinaryOpID()
	opCtx, opCancel := context.WithTimeout(context.Background(), agentsvc.BinaryUpdateCmdTimeout())
	d.agy.bin.opCancel = opCancel
	d.agy.bin.operationID = opID
	d.agy.bin.phase = agentproto.BinaryPhaseUpdating
	d.agy.bin.downloaded = 0
	d.agy.bin.totalBytes = 0
	d.agy.bin.targetVersion = d.agy.bin.cachedLatest
	d.agy.bin.progressLine = desc
	d.agy.bin.errorKind = ""
	d.agy.bin.errorDetail = ""
	st := d.buildAntigravityBinaryStateLocked(ctx)
	d.agy.bin.mu.Unlock()

	d.maybeBroadcastAntigravityBinaryState(st)
	go d.runAntigravityPackageUpdateWorker(opCtx, opID, binPath, args, desc, env)
	return st, nil
}

// cancelBinaryInstall cancels an in-flight Antigravity download, verification, or update operation.
func (d *Driver) cancelBinaryInstall(ctx context.Context, operationID string) (agentproto.ProviderBinaryState, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	d.agy.bin.mu.Lock()
	if !d.isAgyPhaseActiveLocked() {
		curID := d.agy.bin.operationID
		st := d.buildAntigravityBinaryStateLocked(ctx)
		d.agy.bin.mu.Unlock()
		if strings.TrimSpace(operationID) != "" && curID != operationID {
			return st, agentsvc.NewBinaryOpError("cancel_stale", "This installation is no longer active.", nil)
		}
		return st, nil
	}
	if strings.TrimSpace(operationID) != "" && d.agy.bin.operationID != operationID {
		st := d.buildAntigravityBinaryStateLocked(ctx)
		d.agy.bin.mu.Unlock()
		return st, agentsvc.NewBinaryOpError("cancel_stale", "This installation is no longer current.", nil)
	}
	cancel := d.agy.bin.opCancel
	d.agy.bin.opCancel = nil
	d.agy.bin.phase = agentproto.BinaryPhaseCancelled
	d.agy.bin.errorKind = "cancelled"
	d.agy.bin.errorDetail = "Installation cancelled. The previous runtime is unchanged."
	d.agy.bin.progressLine = ""
	st := d.buildAntigravityBinaryStateLocked(ctx)
	d.agy.bin.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	d.maybeBroadcastAntigravityBinaryState(st)
	return st, nil
}

// uninstallManagedBinary removes the Kong-managed Antigravity runtime under <stateDir>/tools/antigravity
// while keeping Google credentials and session history untouched.
func (d *Driver) uninstallManagedBinary(ctx context.Context) (agentproto.ProviderBinaryState, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	managedRoot := antigravityManagedRootDir(d.svc.StateDir())
	if managedRoot == "" {
		return d.buildAntigravityBinaryState(ctx), agentsvc.NewBinaryOpError("managed_unavailable", "Managed Antigravity installation is unavailable.", nil)
	}

	d.agy.bin.mu.Lock()
	if d.isAgyPhaseActiveLocked() {
		d.agy.bin.mu.Unlock()
		return d.buildAntigravityBinaryState(ctx), agentsvc.NewBinaryOpError("remove_busy", "Finish or cancel the active Antigravity installation before uninstalling.", nil)
	}
	if d.activeAgyLeaseCountLocked() > 0 {
		d.agy.bin.mu.Unlock()
		return d.buildAntigravityBinaryState(ctx), agentsvc.NewBinaryOpError("active_sessions", "Stop active Antigravity sessions before uninstalling the managed runtime.", nil)
	}
	if agentsvc.CustomBinaryPointsInsideDir(d.agy.bin.cfg.CustomBinaryPath, managedRoot) {
		d.agy.bin.mu.Unlock()
		return d.buildAntigravityBinaryState(ctx), agentsvc.NewBinaryOpError("custom_path_in_managed", "Clear custom_binary_path pointing inside managed Antigravity before uninstalling.", nil)
	}

	d.agy.bin.phase = agentproto.BinaryPhaseRemoving
	d.agy.bin.errorKind = ""
	d.agy.bin.errorDetail = ""
	d.agy.bin.progressLine = ""
	d.agy.bin.mu.Unlock()

	d.broadcastCurrentAntigravityBinaryState(ctx)

	if err := os.RemoveAll(managedRoot); err != nil {
		d.agy.bin.mu.Lock()
		d.agy.bin.phase = agentproto.BinaryPhaseFailed
		d.agy.bin.errorKind = "remove_failed"
		d.agy.bin.errorDetail = fmt.Sprintf("Could not remove managed Antigravity directory: %v", err)
		st := d.buildAntigravityBinaryStateLocked(ctx)
		d.agy.bin.mu.Unlock()
		d.maybeBroadcastAntigravityBinaryState(st)
		return st, agentsvc.NewBinaryOpError("remove_failed", st.ErrorDetail, err)
	}

	d.invalidateAgyProbeCacheUnder(managedRoot)

	d.agy.bin.mu.Lock()
	if d.agy.bin.cfg.Mode == agentproto.BinaryModeManaged {
		d.agy.bin.cfg.Mode = agentproto.BinaryModeAuto
	}
	d.agy.bin.phase = agentproto.BinaryPhaseIdle
	d.agy.bin.operationID = ""
	d.agy.bin.targetVersion = ""
	d.agy.bin.downloaded = 0
	d.agy.bin.totalBytes = 0
	d.agy.bin.progressLine = ""
	d.agy.bin.errorKind = ""
	d.agy.bin.errorDetail = ""
	_ = d.saveAntigravityBinaryConfigLocked()
	st := d.buildAntigravityBinaryStateLocked(ctx)
	d.agy.bin.mu.Unlock()

	d.maybeBroadcastAntigravityBinaryState(st)
	return st, nil
}
