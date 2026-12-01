//go:build !ios && !android

package antigravity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/binmgr"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

func normalizeAntigravityVersionString(raw string) string {
	trimmed := strings.TrimSpace(raw)
	trimmed = strings.TrimPrefix(trimmed, "v")
	trimmed = strings.TrimPrefix(trimmed, "V")
	trimmed = strings.TrimPrefix(trimmed, "agy_acp_server_")
	if sv, ok := agentproto.ParseSemverToken(trimmed); ok {
		return sv.Raw
	}
	return trimmed
}

func parseAntigravityVersionOutput(raw string) agentproto.Semver {
	for _, tok := range strings.Fields(raw) {
		cand := strings.TrimPrefix(strings.TrimSpace(tok), "agy_acp_server_")
		if slash := strings.IndexByte(cand, '/'); slash >= 0 && slash+1 < len(cand) {
			cand = cand[slash+1:]
		}
		if sv, ok := agentproto.ParseSemverToken(cand); ok {
			return sv
		}
	}
	return agentproto.Semver{}
}

func classifyAntigravityCompatibility(sv agentproto.Semver) (compat, mode string) {
	if !sv.Known {
		return "unavailable", ""
	}
	if sv.Major >= 2 {
		return "legacy", "acp"
	}
	if sv.AtLeast(1, 5, 1) {
		return "supported", "acp"
	}
	return "legacy", "acp"
}

func (d *Driver) effectiveAntigravityReleaseFeedURL() string {
	if strings.TrimSpace(d.agy.bin.releaseFeedURL) != "" {
		return strings.TrimSpace(d.agy.bin.releaseFeedURL)
	}
	return strings.TrimSpace(os.Getenv("KONG_ANTIGRAVITY_RELEASE_FEED_URL"))
}

func (d *Driver) fetchLatestAntigravityRelease(ctx context.Context) (*agentproto.AntigravityReleaseAsset, error) {
	musl := detectHostMusl(runtime.GOOS, runtime.GOARCH)
	target, _, _, exeName, format, ok := antigravityTargetSpec(runtime.GOOS, runtime.GOARCH, musl)
	if !ok && d.effectiveAntigravityReleaseFeedURL() == "" {
		return nil, agentsvc.NewBinaryOpError("unsupported_platform", fmt.Sprintf("Google does not publish an Antigravity CLI runtime for %s/%s.", runtime.GOOS, runtime.GOARCH), nil)
	}

	feedURL := d.effectiveAntigravityReleaseFeedURL()
	customFeed := feedURL != ""
	if !customFeed {
		feedURL = antigravityManifestBaseURL + "/" + target + ".json"
	}

	reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, feedURL, nil)
	if err != nil {
		return nil, agentsvc.NewBinaryOpError("check_failed", fmt.Sprintf("Invalid Antigravity manifest URL: %v", err), err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "kong/"+d.svc.ServiceVersion())

	resp, err := d.svc.HTTPClientOrDefault().Do(req)
	if err != nil {
		return nil, agentsvc.NewBinaryOpError("check_failed", fmt.Sprintf("Failed to check latest Antigravity release: %v", err), err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1024*1024))
	if err != nil {
		return nil, agentsvc.NewBinaryOpError("check_failed", fmt.Sprintf("Read Antigravity manifest response: %v", err), err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, agentsvc.NewBinaryOpError("check_failed", fmt.Sprintf("Antigravity manifest server returned HTTP %d.", resp.StatusCode), nil)
	}

	if customFeed {
		if parsed, ok := parseCustomAntigravityFeed(body, target, exeName, format); ok {
			return parsed, nil
		}
		return nil, agentsvc.NewBinaryOpError("check_failed", "Custom Antigravity release feed returned invalid metadata.", nil)
	}

	if parsed, ok := ParseOfficialAntigravityManifest(body, runtime.GOOS, runtime.GOARCH, musl); ok {
		return parsed, nil
	}
	return nil, agentsvc.NewBinaryOpError("check_failed", "Official Antigravity manifest returned invalid or unsupported release metadata.", nil)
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

func (d *Driver) verifyCompleteAntigravityManagedRelease(
	_ context.Context,
	versionDir string,
	expectedVersion string,
	expectedSHA512 string,
	expectedSHA256 string,
	_ []string,
) (agentsvc.ResolvedCandidate, error) {
	completeData, err := os.ReadFile(filepath.Join(versionDir, antigravityManagedCompleteFile))
	if err != nil {
		return agentsvc.ResolvedCandidate{}, err
	}
	var rec agyManagedCompleteRecord
	if err := json.Unmarshal(completeData, &rec); err != nil {
		return agentsvc.ResolvedCandidate{}, err
	}
	if rec.Version != expectedVersion || rec.ExecutableName == "" || rec.ExecutableBytes <= 0 {
		return agentsvc.ResolvedCandidate{}, errors.New("managed antigravity record mismatch")
	}
	if expectedSHA512 != "" && rec.SHA512 != "" && !strings.EqualFold(rec.SHA512, expectedSHA512) {
		return agentsvc.ResolvedCandidate{}, errors.New("managed antigravity sha512 mismatch")
	}
	if expectedSHA256 != "" && rec.SHA256 != "" && !strings.EqualFold(rec.SHA256, expectedSHA256) {
		return agentsvc.ResolvedCandidate{}, errors.New("managed antigravity sha256 mismatch")
	}
	exePath := filepath.Join(versionDir, filepath.Base(rec.ExecutableName))
	info, err := os.Stat(exePath)
	if err != nil || info.IsDir() || info.Size() != rec.ExecutableBytes {
		return agentsvc.ResolvedCandidate{}, errors.New("managed antigravity binary missing or size mismatch")
	}
	if runtime.GOOS != "windows" && info.Mode()&0o111 == 0 {
		return agentsvc.ResolvedCandidate{}, errors.New("managed antigravity binary is not executable")
	}
	sv, _ := agentproto.ParseSemverToken(rec.Version)
	compat, mode := classifyAntigravityCompatibility(sv)
	realExe := exePath
	if r, rErr := filepath.EvalSymlinks(exePath); rErr == nil {
		realExe = filepath.Clean(r)
	}
	return agentsvc.ResolvedCandidate{
		Valid:          true,
		ExecutablePath: exePath,
		RealPath:       realExe,
		PackageRoot:    versionDir,
		Source:         agentproto.BinarySourceManaged,
		Version:        sv,
		VersionRaw:     rec.Version,
		Compatibility:  compat,
		ProtocolMode:   mode,
	}, nil
}

func (d *Driver) resolveAntigravityManagedCandidate(ctx context.Context, baseEnv []string) agentsvc.ResolvedCandidate {
	managedRoot := antigravityManagedRootDir(d.svc.StateDir())
	if managedRoot == "" {
		return agentsvc.ResolvedCandidate{}
	}
	activeData, err := os.ReadFile(filepath.Join(managedRoot, antigravityManagedActiveFile))
	if err != nil {
		return agentsvc.ResolvedCandidate{}
	}
	var active agyManagedActiveRecord
	if err := json.Unmarshal(activeData, &active); err != nil || agentsvc.ValidateVersionString(active.Version) != nil {
		return agentsvc.ResolvedCandidate{}
	}
	versionDir := filepath.Join(managedRoot, active.Version)
	cand, err := d.verifyCompleteAntigravityManagedRelease(ctx, versionDir, active.Version, "", "", baseEnv)
	if err != nil {
		return agentsvc.ResolvedCandidate{}
	}
	return cand
}

func antigravityPathExecutableNames() []string {
	if runtime.GOOS == "windows" {
		return []string{"agy.exe", "agy.cmd", "agy.bat", "antigravity.exe", "agy_acp_server.exe"}
	}
	return []string{"agy", "antigravity", "agy_acp_server.par"}
}

func (d *Driver) resolveAntigravityLocalCandidate(ctx context.Context, mergedPath string, baseEnv []string) agentsvc.ResolvedCandidate {
	managedRoot := antigravityManagedRootDir(d.svc.StateDir())
	absManaged, realManaged := "", ""
	if managedRoot != "" {
		absManaged, _ = filepath.Abs(managedRoot)
		if r, err := filepath.EvalSymlinks(absManaged); err == nil {
			realManaged = r
		}
	}

	dirs := agentsvc.SplitPathList(mergedPath)
	for _, exeName := range antigravityPathExecutableNames() {
		for _, dir := range dirs {
			cand := filepath.Join(dir, exeName)
			if !agentsvc.IsExecutableRegularFile(cand) {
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
			if absManaged != "" && (agentsvc.IsPathInsideDir(absCand, absManaged) || (realManaged != "" && agentsvc.IsPathInsideDir(realCand, absManaged)) || (realManaged != "" && agentsvc.IsPathInsideDir(realCand, realManaged))) {
				continue
			}
			harnessPath := ""
			if !isAntigravityNativeCLI(absCand, realCand) {
				sibling := filepath.Join(filepath.Dir(realCand), legacyHarnessSiblingName())
				if !agentsvc.IsExecutableRegularFile(sibling) {
					continue
				}
				harnessPath = sibling
			}
			sv, ok := d.probeAntigravityBinaryCached(ctx, absCand, realCand, harnessPath, baseEnv)
			if !ok || !sv.Known {
				continue
			}
			source, updateCmd, updateBin, updateArgs := detectAntigravityBinaryOwnership(absCand, realCand, mergedPath)
			compat, mode := classifyAntigravityCompatibility(sv)
			// Keep absCand intact so version-manager shims (e.g. mise/volta) dispatch by invoked name `agy`.
			return agentsvc.ResolvedCandidate{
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
	return agentsvc.ResolvedCandidate{}
}

func (d *Driver) customAntigravityCandidate(ctx context.Context, rawPath string, baseEnv []string) agentsvc.ResolvedCandidate {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" {
		return agentsvc.ResolvedCandidate{
			ErrorKind:   "custom_path_invalid",
			ErrorDetail: "No custom Antigravity binary path is configured.",
		}
	}
	expanded := agentsvc.ExpandUserPath(trimmed)
	absPath, err := filepath.Abs(expanded)
	if err != nil || !agentsvc.IsExecutableRegularFile(absPath) {
		return agentsvc.ResolvedCandidate{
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
		if !agentsvc.IsExecutableRegularFile(sibling) {
			return agentsvc.ResolvedCandidate{
				ExecutablePath: absPath,
				RealPath:       realPath,
				ErrorKind:      "custom_path_invalid",
				ErrorDetail:    "Custom Antigravity ACP server requires an adjacent localharness_external executable (or use the standalone agy CLI).",
			}
		}
		harnessPath = sibling
	}
	sv, ok := d.probeAntigravityBinaryCached(ctx, absPath, realPath, harnessPath, baseEnv)
	if !ok || !sv.Known {
		return agentsvc.ResolvedCandidate{
			ExecutablePath: absPath,
			RealPath:       realPath,
			ErrorKind:      "custom_path_invalid",
			ErrorDetail:    fmt.Sprintf("Custom executable did not report a valid Antigravity version: %s", trimmed),
		}
	}
	compat, mode := classifyAntigravityCompatibility(sv)
	return agentsvc.ResolvedCandidate{
		Valid:          true,
		ExecutablePath: absPath,
		RealPath:       realPath,
		Source:         agentproto.BinarySourceCustom,
		Version:        sv,
		VersionRaw:     sv.Raw,
		Compatibility:  compat,
		ProtocolMode:   mode,
	}
}

// pickAntigravityActiveCandidate enforces the single-copy takeover rule:
// when an external `agy` installation exists on PATH, Kong adopts it directly instead of keeping a second copy.
func pickAntigravityActiveCandidate(cfg agentproto.ProviderBinaryConfig, managed, local, custom agentsvc.ResolvedCandidate) agentsvc.ResolvedCandidate {
	if cfg.Mode == agentproto.BinaryModeCustom {
		return custom
	}
	if local.Valid {
		return local
	}
	if managed.Valid {
		return managed
	}
	return agentsvc.ResolvedCandidate{}
}

func (d *Driver) reconcileAntigravitySingleCopyLocked(localCand agentsvc.ResolvedCandidate) {
	if !localCand.Valid || d.agy.bin.cfg.Mode == agentproto.BinaryModeCustom || d.isAgyPhaseActiveLocked() || d.activeAgyLeaseCountLocked() > 0 {
		return
	}
	managedRoot := antigravityManagedRootDir(d.svc.StateDir())
	if managedRoot == "" {
		return
	}
	if _, err := os.Stat(managedRoot); err == nil {
		_ = os.RemoveAll(managedRoot)
		d.invalidateAgyProbeCacheUnder(managedRoot)
	}
}

func buildAgyFingerprintKey(execPath, realPath string) (string, bool) {
	return binmgr.BuildExecutableFingerprint(execPath, realPath)
}

func (d *Driver) recordVerifiedAgyProbe(execPath, realPath, versionRaw string) {
	key, ok := buildAgyFingerprintKey(execPath, realPath)
	if !ok || strings.TrimSpace(versionRaw) == "" {
		return
	}
	d.agy.bin.probes.Put(key, persistedAgyProbe{
		RealPath:   realPath,
		VersionRaw: versionRaw,
		CheckedAt:  time.Now().UnixMilli(),
	})
}

func (d *Driver) probeAntigravityBinaryCached(ctx context.Context, execPath, realPath, harnessPath string, baseEnv []string) (agentproto.Semver, bool) {
	key, ok := buildAgyFingerprintKey(execPath, realPath)
	if !ok {
		return agentproto.Semver{}, false
	}

	if cached, hit := d.agy.bin.probes.Get(key); hit && cached.VersionRaw != "" {
		if sv, valid := agentproto.ParseSemverToken(cached.VersionRaw); valid {
			return sv, true
		}
	}

	d.agy.bin.probeCount.Add(1)
	sv := probeAntigravityVersionOnce(ctx, execPath, harnessPath, d.svc.ServiceVersion(), baseEnv)
	if !sv.Known {
		return agentproto.Semver{}, false
	}

	d.agy.bin.probes.Put(key, persistedAgyProbe{
		RealPath:   realPath,
		VersionRaw: sv.Raw,
		CheckedAt:  time.Now().UnixMilli(),
	})

	return sv, true
}

func probeAntigravityVersionOnce(ctx context.Context, execPath, harnessPath, clientVersion string, baseEnv []string) agentproto.Semver {
	if ctx == nil {
		ctx = context.Background()
	}
	if harnessPath == "" {
		tmpDir, err := os.MkdirTemp("", "kong-agy-ver-*")
		if err != nil {
			return agentproto.Semver{}
		}
		defer os.RemoveAll(tmpDir)
		geminiHome := filepath.Join(tmpDir, "gemini")
		_ = os.MkdirAll(geminiHome, 0700)

		pCtx, cancel := context.WithTimeout(ctx, antigravityVersionProbeTimeout)
		cmd := exec.CommandContext(pCtx, execPath, "--version")
		agentsvc.HideExecCmdWindow(cmd)
		cmd.Env = buildIsolatedAntigravityEnv(baseEnv, geminiHome, "")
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
		return agentproto.Semver{}
	}

	// Legacy ACP bundles with a separate localharness_external sibling lack `--version`.
	initCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	resp, _, err := runAntigravityACPInitialize(initCtx, execPath, harnessPath, clientVersion, baseEnv)
	if err == nil && resp != nil && resp.Result != nil {
		norm := normalizeAntigravityVersionString(resp.Result.AgentInfo.Version)
		if sv, ok := agentproto.ParseSemverToken(norm); ok {
			return sv
		}
	}
	return agentproto.Semver{}
}

func (d *Driver) invalidateAgyProbeCacheUnder(root string) {
	d.agy.bin.probes.InvalidateUnder(root)
}

func (d *Driver) invalidateAllAgyProbeCache() {
	d.agy.bin.probes.Clear()
}

func detectAntigravityBinaryOwnership(resolvedPath, realPath, mergedPath string) (source, updateCmd, updateBin string, updateArgs []string) {
	normResolved := filepath.ToSlash(strings.ToLower(resolvedPath))
	normReal := filepath.ToSlash(strings.ToLower(realPath))
	slashReal := filepath.ToSlash(realPath)

	// 1. Homebrew keg or cask (`<prefix>/(Cellar|Caskroom)/<name>/<version>/...`).
	if hb, ok := agentsvc.DetectHomebrewOwnership(realPath, mergedPath); ok {
		return agentproto.BinarySourceHomebrew, hb.UpdateCommand, hb.BrewBin, hb.UpdateArgs
	}

	// 2. mise shim or install directory.
	if strings.Contains(normResolved, "/mise/") || strings.Contains(normReal, "/mise/") {
		miseBin := agentsvc.FindCommandNearOrPath("", "mise", mergedPath)
		tool := filepath.Base(resolvedPath)
		if tool == "" {
			tool = "agy"
		}
		args := []string{"upgrade", tool}
		return agentproto.BinarySourceMise, "mise upgrade " + tool, miseBin, args
	}

	// 3. Volta shim.
	if strings.TrimSuffix(filepath.Base(normReal), ".exe") == "volta-shim" {
		voltaBin := agentsvc.FindCommandNearOrPath("", "volta", mergedPath)
		pkg := filepath.Base(resolvedPath)
		args := []string{"install", pkg + "@latest"}
		return agentproto.BinarySourceVolta, "volta install " + pkg + "@latest", voltaBin, args
	}

	// 4. npm / pnpm / bun / yarn global installs (if packaged via JS toolchains).
	if idx := strings.LastIndex(normReal, "/lib/node_modules/"); idx >= 0 {
		prefix := "/"
		if idx > 0 {
			prefix = slashReal[:idx]
		}
		rest := slashReal[idx+len("/lib/node_modules/"):]
		pkg := agentsvc.ExtractNodeModulePackageName(rest)
		if pkg != "" {
			npmBin := agentsvc.FindCommandNearOrPath(filepath.Join(prefix, "bin", "npm"), "npm", mergedPath)
			args := []string{"install", "-g", "--prefix", prefix, pkg + "@latest"}
			return agentproto.BinarySourceNpm, "npm install -g " + pkg + "@latest", npmBin, args
		}
	}
	if strings.Contains(normResolved, "/pnpm/") || strings.Contains(normReal, "/pnpm/") {
		return agentproto.BinarySourcePnpm, "", "", nil
	}
	if strings.Contains(normResolved, "/.bun/bin/") || strings.Contains(normReal, "/.bun/bin/") {
		return agentproto.BinarySourceBun, "", "", nil
	}
	if strings.Contains(normReal, "/yarn/") && strings.Contains(normReal, "/global/node_modules/") {
		return agentproto.BinarySourceYarn, "", "", nil
	}

	return agentproto.BinarySourceSystem, "", "", nil
}

func (d *Driver) broadcastCurrentAntigravityBinaryState(ctx context.Context) {
	st := d.buildAntigravityBinaryState(ctx)
	d.maybeBroadcastAntigravityBinaryState(st)
}

func (d *Driver) maybeBroadcastAntigravityBinaryState(st agentproto.ProviderBinaryState) {
	raw, err := json.Marshal(st)
	if err != nil {
		return
	}
	encoded := string(raw)

	d.agy.bin.mu.Lock()
	unchanged := encoded == d.agy.bin.lastBroadcast
	if !unchanged {
		d.agy.bin.lastBroadcast = encoded
	}
	d.agy.bin.mu.Unlock()

	if !unchanged {
		if d.agy.bin.onBinaryStateChanged != nil {
			d.agy.bin.onBinaryStateChanged(st)
		} else if d.svc != nil {
			d.svc.NotifyProviderBinaryStateChanged(st)
		}
		d.maybeBroadcastAntigravityStatus(context.Background())
	}
}

func (d *Driver) buildAntigravityBinaryState(ctx context.Context) agentproto.ProviderBinaryState {
	d.agy.bin.mu.Lock()
	probesBefore := d.agy.bin.probeCount.Load()
	st := d.buildAntigravityBinaryStateLocked(ctx)
	if d.agy.bin.probeCount.Load() != probesBefore {
		_ = d.saveAntigravityBinaryConfigLocked()
	}
	d.agy.bin.mu.Unlock()
	return st
}

func (d *Driver) buildAntigravityBinaryStateLocked(ctx context.Context) agentproto.ProviderBinaryState {
	cfg := agentsvc.NormalizeProviderBinaryConfig(d.agy.bin.cfg)
	baseEnv, mergedPath := d.svc.BuildBaseEnvironment(ctx)
	localCand := d.resolveAntigravityLocalCandidate(ctx, mergedPath, baseEnv)
	if localCand.Valid {
		d.reconcileAntigravitySingleCopyLocked(localCand)
	}
	managedCand := d.resolveAntigravityManagedCandidate(ctx, baseEnv)
	customCand := d.customAntigravityCandidate(ctx, cfg.CustomBinaryPath, baseEnv)
	active := pickAntigravityActiveCandidate(cfg, managedCand, localCand, customCand)

	managedRoot := antigravityManagedRootDir(d.svc.StateDir())
	managedExists := false
	if managedRoot != "" {
		if entries, err := os.ReadDir(managedRoot); err == nil && len(entries) > 0 {
			managedExists = true
		}
	}

	latestVer := d.agy.bin.cachedLatest
	updateAvail := false
	if latestVer != "" && active.Valid && active.VersionRaw != "" {
		updateAvail = agentsvc.CompareSemverStrings(active.VersionRaw, latestVer) < 0
	}

	phase := d.agy.bin.phase
	if phase == "" {
		phase = agentproto.BinaryPhaseIdle
	}

	_, _, _, supported := antigravityHostTarget()
	platformSupported := managedRoot != "" && (supported || d.effectiveAntigravityReleaseFeedURL() != "")
	// Single-copy rule: managed installation is offered only when no external `agy` is already adopted.
	canInstallManaged := platformSupported && !localCand.Valid && cfg.Mode != agentproto.BinaryModeCustom

	canUpdate := false
	if updateAvail {
		switch {
		case active.Source == agentproto.BinarySourceManaged:
			canUpdate = platformSupported
		case active.Source == agentproto.BinarySourceSystem:
			canUpdate = platformSupported || active.ExecutablePath != ""
		case active.UpdateBin != "":
			canUpdate = true
		}
	}

	errKind := d.agy.bin.errorKind
	errDetail := d.agy.bin.errorDetail
	if !active.Valid && active.ErrorKind != "" && errKind == "" && !d.isAgyPhaseActiveLocked() {
		errKind = active.ErrorKind
		errDetail = active.ErrorDetail
	} else if active.Valid && active.Compatibility == "legacy" && errKind == "" && !d.isAgyPhaseActiveLocked() {
		errKind = "incompatible_version"
		errDetail = antigravityIncompatibleVersionError(active.VersionRaw).Error()
	}

	totalBytes := d.agy.bin.totalBytes
	if totalBytes == 0 && d.agy.bin.cachedAsset != nil {
		totalBytes = d.agy.bin.cachedAsset.ArchiveBytes
	}

	removePlan := agentsvc.BinaryRemovalPlan{}
	if active.Valid && active.Source != agentproto.BinarySourceManaged && cfg.Mode != agentproto.BinaryModeCustom {
		removePlan = agentsvc.RemovalPlanForResolvedCandidate(agentproto.EngineAntigravity, active, baseEnv, mergedPath)
	}

	return agentproto.ProviderBinaryState{
		Driver:                agentproto.EngineAntigravity,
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
		CanRemove:             removePlan.Valid(),
		RemoveCommand:         removePlan.Command,
		RemoveBin:             removePlan.Bin,
		RemoveArgs:            removePlan.Args,
		RemoveEnv:             removePlan.Env,
		RemovePaths:           removePlan.Paths,
		ActiveSessionCount:    d.activeAgyLeaseCountLocked(),
		Phase:                 phase,
		OperationID:           d.agy.bin.operationID,
		TargetVersion:         d.agy.bin.targetVersion,
		DownloadedBytes:       d.agy.bin.downloaded,
		TotalBytes:            totalBytes,
		ProgressLine:          d.agy.bin.progressLine,
		ErrorKind:             errKind,
		ErrorDetail:           errDetail,
		LastCheckedAt:         d.agy.bin.lastCheckedAt,
	}
}
