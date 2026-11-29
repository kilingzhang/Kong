//go:build !ios && !android

package agentsvc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"kong/internal/agentproto"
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
	if sv.AtLeast(1, 5, 0) {
		return "supported", "acp"
	}
	return "legacy", "acp"
}

func (s *Service) effectiveAntigravityReleaseFeedURL() string {
	if strings.TrimSpace(s.agy.bin.releaseFeedURL) != "" {
		return strings.TrimSpace(s.agy.bin.releaseFeedURL)
	}
	return strings.TrimSpace(os.Getenv("KONG_ANTIGRAVITY_RELEASE_FEED_URL"))
}

func (s *Service) fetchLatestAntigravityRelease(ctx context.Context) (*agentproto.AntigravityReleaseAsset, error) {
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
	sv, _ := agentproto.ParseSemverToken(rec.Version)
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
		Source:         agentproto.BinarySourceManaged,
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
		Source:         agentproto.BinarySourceCustom,
		Version:        sv,
		VersionRaw:     sv.Raw,
		Compatibility:  compat,
		ProtocolMode:   mode,
	}
}

// pickAntigravityActiveCandidate enforces the single-copy takeover rule:
// when an external `agy` installation exists on PATH, Kong adopts it directly instead of keeping a second copy.
func pickAntigravityActiveCandidate(cfg agentproto.ProviderBinaryConfig, managed, local, custom resolvedCandidate) resolvedCandidate {
	if cfg.Mode == agentproto.BinaryModeCustom {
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
	if !localCand.Valid || s.agy.bin.cfg.Mode == agentproto.BinaryModeCustom || s.isAgyPhaseActiveLocked() || s.activeAgyLeaseCountLocked() > 0 {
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
	return binmgr.BuildExecutableFingerprint(execPath, realPath)
}

func (s *Service) recordVerifiedAgyProbe(execPath, realPath, versionRaw string) {
	key, ok := buildAgyFingerprintKey(execPath, realPath)
	if !ok || strings.TrimSpace(versionRaw) == "" {
		return
	}
	s.agy.bin.probes.Put(key, persistedAgyProbe{
		RealPath:   realPath,
		VersionRaw: versionRaw,
		CheckedAt:  time.Now().UnixMilli(),
	})
}

func (s *Service) probeAntigravityBinaryCached(ctx context.Context, execPath, realPath, harnessPath string, baseEnv []string) (agentproto.Semver, bool) {
	key, ok := buildAgyFingerprintKey(execPath, realPath)
	if !ok {
		return agentproto.Semver{}, false
	}

	if cached, hit := s.agy.bin.probes.Get(key); hit && cached.VersionRaw != "" {
		if sv, valid := agentproto.ParseSemverToken(cached.VersionRaw); valid {
			return sv, true
		}
	}

	s.agy.bin.probeCount.Add(1)
	sv := probeAntigravityVersionOnce(ctx, execPath, harnessPath, s.version, baseEnv)
	if !sv.Known {
		return agentproto.Semver{}, false
	}

	s.agy.bin.probes.Put(key, persistedAgyProbe{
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

func (s *Service) invalidateAgyProbeCacheUnder(root string) {
	s.agy.bin.probes.InvalidateUnder(root)
}

func (s *Service) invalidateAllAgyProbeCache() {
	s.agy.bin.probes.Clear()
}

func detectAntigravityBinaryOwnership(resolvedPath, realPath, mergedPath string) (source, updateCmd, updateBin string, updateArgs []string) {
	normResolved := filepath.ToSlash(strings.ToLower(resolvedPath))
	normReal := filepath.ToSlash(strings.ToLower(realPath))
	slashReal := filepath.ToSlash(realPath)

	// 1. Homebrew keg or cask (`<prefix>/(Cellar|Caskroom)/<name>/<version>/...`).
	if hb, ok := detectHomebrewOwnership(realPath, mergedPath); ok {
		return agentproto.BinarySourceHomebrew, hb.UpdateCommand, hb.BrewBin, hb.UpdateArgs
	}

	// 2. mise shim or install directory.
	if strings.Contains(normResolved, "/mise/") || strings.Contains(normReal, "/mise/") {
		miseBin := findCommandNearOrPath("", "mise", mergedPath)
		tool := filepath.Base(resolvedPath)
		if tool == "" {
			tool = "agy"
		}
		args := []string{"upgrade", tool}
		return agentproto.BinarySourceMise, "mise upgrade " + tool, miseBin, args
	}

	// 3. Volta shim.
	if strings.TrimSuffix(filepath.Base(normReal), ".exe") == "volta-shim" {
		voltaBin := findCommandNearOrPath("", "volta", mergedPath)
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
		pkg := extractNodeModulePackageName(rest)
		if pkg != "" {
			npmBin := findCommandNearOrPath(filepath.Join(prefix, "bin", "npm"), "npm", mergedPath)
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

func (s *Service) maybeBroadcastAntigravityBinaryState(st agentproto.ProviderBinaryState) {
	if s.agy.bin.onBinaryStateChanged == nil {
		return
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return
	}
	encoded := string(raw)

	s.agy.bin.mu.Lock()
	unchanged := encoded == s.agy.bin.lastBroadcast
	if !unchanged {
		s.agy.bin.lastBroadcast = encoded
	}
	s.agy.bin.mu.Unlock()

	if !unchanged {
		s.agy.bin.onBinaryStateChanged(st)
		s.maybeBroadcastAntigravityStatus(context.Background())
	}
}

func (s *Service) buildAntigravityBinaryState(ctx context.Context) agentproto.ProviderBinaryState {
	s.agy.bin.mu.Lock()
	probesBefore := s.agy.bin.probeCount.Load()
	st := s.buildAntigravityBinaryStateLocked(ctx)
	if s.agy.bin.probeCount.Load() != probesBefore {
		_ = s.saveAntigravityBinaryConfigLocked()
	}
	s.agy.bin.mu.Unlock()
	return st
}

func (s *Service) buildAntigravityBinaryStateLocked(ctx context.Context) agentproto.ProviderBinaryState {
	cfg := normalizeProviderBinaryConfig(s.agy.bin.cfg)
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

	latestVer := s.agy.bin.cachedLatest
	updateAvail := false
	if latestVer != "" && active.Valid && active.VersionRaw != "" {
		updateAvail = compareSemverStrings(active.VersionRaw, latestVer) < 0
	}

	phase := s.agy.bin.phase
	if phase == "" {
		phase = agentproto.BinaryPhaseIdle
	}

	_, _, _, supported := antigravityHostTarget()
	platformSupported := managedRoot != "" && (supported || s.effectiveAntigravityReleaseFeedURL() != "")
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

	errKind := s.agy.bin.errorKind
	errDetail := s.agy.bin.errorDetail
	if !active.Valid && active.ErrorKind != "" && errKind == "" && !s.isAgyPhaseActiveLocked() {
		errKind = active.ErrorKind
		errDetail = active.ErrorDetail
	}

	totalBytes := s.agy.bin.totalBytes
	if totalBytes == 0 && s.agy.bin.cachedAsset != nil {
		totalBytes = s.agy.bin.cachedAsset.ArchiveBytes
	}

	removePlan := binaryRemovalPlan{}
	if active.Valid && active.Source != agentproto.BinarySourceManaged && cfg.Mode != agentproto.BinaryModeCustom {
		removePlan = removalPlanForResolvedCandidate(agentproto.EngineAntigravity, active, baseEnv, mergedPath)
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
		CanRemove:             removePlan.valid(),
		RemoveCommand:         removePlan.Command,
		RemoveBin:             removePlan.Bin,
		RemoveArgs:            removePlan.Args,
		RemoveEnv:             removePlan.Env,
		RemovePaths:           removePlan.Paths,
		ActiveSessionCount:    s.activeAgyLeaseCountLocked(),
		Phase:                 phase,
		OperationID:           s.agy.bin.operationID,
		TargetVersion:         s.agy.bin.targetVersion,
		DownloadedBytes:       s.agy.bin.downloaded,
		TotalBytes:            totalBytes,
		ProgressLine:          s.agy.bin.progressLine,
		ErrorKind:             errKind,
		ErrorDetail:           errDetail,
		LastCheckedAt:         s.agy.bin.lastCheckedAt,
	}
}
