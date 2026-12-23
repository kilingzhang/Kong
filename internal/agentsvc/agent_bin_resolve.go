//go:build !ios && !android

package agentsvc

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/transport/netproxy"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// resolveRuntimeEnvironment selects the effective Codex binary and enriched environment
// according to the persisted BinaryMode (auto / managed / custom).
func (s *Service) resolveRuntimeEnvironment(ctx context.Context) (string, []string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.codex.bin.mu.Lock()
	cfg := s.codex.bin.cfg
	s.codex.bin.mu.Unlock()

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
	env := s.adaptivePackageEnv(baseEnv, active.ExecutablePath, active.RealPath)
	return active.ExecutablePath, env, nil
}

// BuildBaseEnvironment returns the merged child environment and PATH for tool invocations.
func (s *Service) BuildBaseEnvironment(ctx context.Context) (env []string, mergedPath string) {
	return s.buildBaseEnvironment(ctx)
}

// MergedRuntimePath returns Kong's merged shell PATH string for probing runtimes.
func (s *Service) MergedRuntimePath(ctx context.Context) string {
	_, merged := s.buildBaseEnvironment(ctx)
	return merged
}

func (s *Service) buildBaseEnvironment(ctx context.Context) (env []string, mergedPath string) {
	if s.envProbes.purePATHOnly {
		mergedPath = s.withManagedBinPath(os.Getenv("PATH"))
		return netproxy.ApplySubprocessEnv(replaceOrSetEnv(os.Environ(), "PATH", mergedPath)), mergedPath
	}
	s.envProbes.shellProbeMu.Lock()
	probed := s.envProbes.shellProbed
	cachedShellPath := s.envProbes.shellProbedPath
	s.envProbes.shellProbeMu.Unlock()

	shellFn := func(probeCtx context.Context, sh string) string {
		if probed {
			return cachedShellPath
		}
		res := ""
		if os.Getenv("KONG_SKIP_SHELL_PROBE") != "1" && (!strings.EqualFold(os.Getenv("CI"), "true") || os.Getenv("KONG_FORCE_SHELL_PROBE") == "1") {
			res = probeShellPath(probeCtx, sh)
		}
		s.envProbes.shellProbeMu.Lock()
		s.envProbes.shellProbed = true
		s.envProbes.shellProbedPath = res
		s.envProbes.shellProbeMu.Unlock()
		return res
	}

	mergedPath, env = buildMergedPathEnv(ctx, os.Getenv, os.Environ, os.UserHomeDir, shellFn)
	mergedPath = s.withManagedBinPath(mergedPath)
	env = replaceOrSetEnv(env, "PATH", mergedPath)
	return netproxy.ApplySubprocessEnv(s.withServerEnv(env)), mergedPath
}

// withServerEnv points processes this service spawns at the Kong server that
// owns them. The shared codex app-server is not started from a Kong-managed
// terminal, so without this it would inherit no endpoint at all.
func (s *Service) withServerEnv(env []string) []string {
	if s.stateDir != "" {
		env = replaceOrSetEnv(env, "KONG_STATE_DIR", s.stateDir)
	}
	if s.endpoints.socketPath != "" {
		env = replaceOrSetEnv(env, "KONG_SERVER_SOCK", s.endpoints.socketPath)
	}
	if s.endpoints.endpoint != "" {
		env = replaceOrSetEnv(env, "KONG_SERVER", s.endpoints.endpoint)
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
	runEnv := s.adaptivePackageEnv(baseEnv, binPath)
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
		Source:         agentproto.BinarySourceManaged,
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
			runEnv := s.adaptivePackageEnv(baseEnv, absCand, realCand)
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
	realPath := absPath
	if r, rErr := filepath.EvalSymlinks(absPath); rErr == nil {
		realPath = filepath.Clean(r)
	}
	runEnv := s.adaptivePackageEnv(baseEnv, absPath, realPath)
	probe, ok := s.probeBinaryCached(ctx, absPath, runEnv, runHelp)
	if !ok || !probe.Version.Known {
		return resolvedCandidate{
			ExecutablePath: absPath,
			RealPath:       realPath,
			ErrorKind:      "custom_path_invalid",
			ErrorDetail:    fmt.Sprintf("Custom executable did not report a valid Codex version: %s", trimmed),
		}
	}
	compat, mode := classifyBinaryCompatibility(probe.Version)
	return resolvedCandidate{
		Valid:          true,
		ExecutablePath: absPath,
		RealPath:       probe.RealPath,
		Source:         agentproto.BinarySourceCustom,
		Version:        probe.Version,
		VersionRaw:     probe.Version.Raw,
		Compatibility:  compat,
		ProtocolMode:   mode,
	}
}

func pickActiveCandidate(cfg agentproto.ProviderBinaryConfig, managed, local, custom resolvedCandidate) resolvedCandidate {
	switch cfg.Mode {
	case agentproto.BinaryModeCustom:
		return custom
	case agentproto.BinaryModeManaged:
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

const (
	codexVersionProbeTimeout = 10 * time.Second
	codexVerifyProbeTimeout  = 15 * time.Second
)

func defaultCodexProbeTimeout() time.Duration {
	if runtime.GOOS == "windows" {
		return 15 * time.Second
	}
	return codexVersionProbeTimeout
}

func truncateProbeOutput(raw string) string {
	cleaned := cleanTerminalProgressLine(raw)
	if cleaned == "" {
		return ""
	}
	return cleaned
}

func runCodexProbeCmd(ctx context.Context, binPath string, args, env []string, timeout time.Duration) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout <= 0 {
		timeout = defaultCodexProbeTimeout()
	}
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(probeCtx, binPath, args...)
	HideCmdWindow(cmd)
	if len(env) > 0 {
		cmd.Env = env
	}
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	if err != nil {
		if errors.Is(probeCtx.Err(), context.DeadlineExceeded) {
			return out.String(), fmt.Errorf("%s timed out after %s", strings.Join(args, " "), timeout.Round(time.Second))
		}
		if detail := truncateProbeOutput(out.String()); detail != "" {
			return out.String(), fmt.Errorf("%s failed (%v: %s)", strings.Join(args, " "), err, detail)
		}
		return out.String(), fmt.Errorf("%s failed (%v)", strings.Join(args, " "), err)
	}
	return out.String(), nil
}

func probeCodexVersion(ctx context.Context, binPath string, env []string, timeout time.Duration) (agentproto.Semver, error) {
	cleanPath := strings.TrimSpace(binPath)
	if cleanPath == "" {
		return agentproto.Semver{}, errors.New("empty Codex binary path")
	}
	out, err := runCodexProbeCmd(ctx, cleanPath, []string{"--version"}, env, timeout)
	if err != nil {
		return agentproto.Semver{}, err
	}
	sv := agentproto.ParseCodexServerVersion("", out)
	if !sv.Known {
		if detail := truncateProbeOutput(out); detail != "" {
			return agentproto.Semver{}, fmt.Errorf("--version returned unrecognized output (%s)", detail)
		}
		return agentproto.Semver{}, errors.New("--version returned no recognizable version")
	}
	return sv, nil
}

// ProbeCodexCLI runs `<binPath> --version` once with a bounded timeout to determine the CLI semver.
func ProbeCodexCLI(ctx context.Context, binPath string, env []string) agentproto.Semver {
	sv, _ := probeCodexVersion(ctx, binPath, env, defaultCodexProbeTimeout())
	return sv
}

func (s *Service) probeBinaryVersionCached(ctx context.Context, binPath string, env []string) agentproto.Semver {
	probe, _ := s.probeBinaryCached(ctx, binPath, env, false)
	return probe.Version
}

func (s *Service) probeBinaryCached(ctx context.Context, binPath string, env []string, runHelp bool) (cachedBinaryProbe, bool) {
	probe, ok, _ := s.probeBinaryCachedDetailed(ctx, binPath, env, runHelp, defaultCodexProbeTimeout())
	return probe, ok
}

func (s *Service) probeBinaryCachedDetailed(ctx context.Context, binPath string, env []string, runHelp bool, timeout time.Duration) (cachedBinaryProbe, bool, error) {
	info, err := os.Stat(binPath)
	if err != nil || info.IsDir() {
		return cachedBinaryProbe{}, false, err
	}
	realPath := filepath.Clean(binPath)
	if r, rErr := filepath.EvalSymlinks(binPath); rErr == nil {
		realPath = filepath.Clean(r)
	}
	key := fmt.Sprintf("%s|%s|%d|%d|%d", filepath.Clean(binPath), realPath, info.Size(), info.ModTime().UnixNano(), info.Mode())

	s.codex.bin.probeMu.Lock()
	cached, ok := s.codex.bin.probeCache[key]
	s.codex.bin.probeMu.Unlock()
	if ok && cached.Version.Known && (!runHelp || (cached.HelpChecked && cached.HelpOK)) {
		return cached, true, nil
	}

	sv := cached.Version
	if !ok || !sv.Known {
		var verErr error
		sv, verErr = probeCodexVersion(ctx, binPath, env, timeout)
		if !sv.Known {
			return cachedBinaryProbe{RealPath: realPath}, false, verErr
		}
	}
	helpChecked := cached.HelpChecked
	helpOK := cached.HelpOK
	var helpErr error
	if runHelp && (!helpChecked || !helpOK) {
		helpOK, helpErr = probeAppServerHelpWithDetail(ctx, binPath, env, timeout)
		helpChecked = true
	}

	entry := cachedBinaryProbe{
		RealPath:    realPath,
		Version:     sv,
		VersionRaw:  sv.Raw,
		HelpOK:      helpOK,
		HelpChecked: helpChecked,
	}

	// Never cache transient probe failures (e.g. cold Gatekeeper scan timeouts or missing optional deps).
	if !runHelp || helpOK {
		s.codex.bin.probeMu.Lock()
		if len(s.codex.bin.probeCache) > 64 {
			clear(s.codex.bin.probeCache)
		}
		s.codex.bin.probeCache[key] = entry
		s.codex.bin.probeMu.Unlock()
	}

	return entry, sv.Known, helpErr
}

func probeAppServerHelpWithDetail(ctx context.Context, binPath string, env []string, timeout time.Duration) (bool, error) {
	_, err := runCodexProbeCmd(ctx, binPath, []string{"app-server", "--help"}, env, timeout)
	return err == nil, err
}

func (s *Service) invalidateProbeCacheUnder(root string) {
	cleanRoot := filepath.Clean(root)
	s.codex.bin.probeMu.Lock()
	for k := range s.codex.bin.probeCache {
		if strings.Contains(k, cleanRoot) {
			delete(s.codex.bin.probeCache, k)
		}
	}
	s.codex.bin.probeMu.Unlock()
}

func (s *Service) invalidateAllProbeCache() {
	s.codex.bin.probeMu.Lock()
	clear(s.codex.bin.probeCache)
	s.codex.bin.probeMu.Unlock()
}

func classifyBinaryCompatibility(sv agentproto.Semver) (compat, mode string) {
	if !sv.Known {
		return "unavailable", ""
	}
	if sv.AtLeast(0, 115, 0) {
		return "supported", ProtocolModeV2
	}
	return "legacy", ProtocolModeLegacy
}

func detectBinaryOwnership(resolvedPath, realPath string, env []string, mergedPath string) (source, updateCmd, updateBin string, updateArgs []string) {
	_ = env
	if res := DetectPackageManagerOwnership(PackageOwnershipSpec{
		ResolvedPath:       resolvedPath,
		RealPath:           realPath,
		MergedPath:         mergedPath,
		MiseTool:           "codex",
		MiseUpgradeAllowed: true,
		NPMPackage:         "@openai/codex",
	}); res.Matched {
		return res.Source, res.UpdateCommand, res.UpdateBin, res.UpdateArgs
	}
	return agentproto.BinarySourceSystem, "", "", nil
}

func findCommandNearOrPath(preferred, name, mergedPath string) string {
	return findCommandNearDirs([]string{filepath.Dir(preferred)}, preferred, name, mergedPath)
}

func findCommandNearDirs(dirs []string, preferred, name, mergedPath string) string {
	if preferred != "" && isExecutableRegularFile(preferred) {
		return preferred
	}
	exeNames := binaryCandidateNames(name)
	for _, dir := range dirs {
		if strings.TrimSpace(dir) == "" || dir == "." {
			continue
		}
		for _, exe := range exeNames {
			cand := filepath.Join(dir, exe)
			if isExecutableRegularFile(cand) {
				return cand
			}
		}
	}
	if p, err := findBinaryInPath(mergedPath, name); err == nil {
		return p
	}
	return name
}

func (s *Service) queryHomebrewLatestVersion(ctx context.Context, brewBin, pkgName string, cask bool, env []string) (string, error) {
	s.envProbes.brewLists.refresh(ctx, brewBin, env)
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

func (s *Service) maybeBroadcastBinaryState(st agentproto.ProviderBinaryState) {
	if s.codex.bin.onStateChanged == nil || !s.codex.bin.dedup.ShouldEmit("codex", st) {
		return
	}
	s.codex.bin.onStateChanged(st)
}

func (s *Service) buildBinaryState(ctx context.Context) agentproto.ProviderBinaryState {
	s.codex.bin.mu.Lock()
	defer s.codex.bin.mu.Unlock()
	return s.buildBinaryStateLocked(ctx)
}

func (s *Service) buildBinaryStateLocked(ctx context.Context) agentproto.ProviderBinaryState {
	cfg := normalizeProviderBinaryConfig(s.codex.bin.cfg)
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

	var daemonRunning, daemonForceRecycle bool
	var daemonBin string
	if ctrl, ok := s.codexProcessRecycleController(); ok {
		daemonRunning, daemonBin, daemonForceRecycle = ctrl.RunningProcessInfo()
	}
	daemonRunning = daemonRunning && !s.closed.Load()

	restartReq := false
	if daemonRunning && (daemonForceRecycle || (daemonBin != "" && active.Valid && !sameBinaryPath(daemonBin, active.ExecutablePath))) {
		restartReq = true
	}

	latestVer := s.codex.bin.cachedLatest
	updateAvail := false
	if latestVer != "" && active.Valid && active.VersionRaw != "" {
		updateAvail = compareSemverStrings(active.VersionRaw, latestVer) < 0
	}

	phase := s.codex.bin.op.EffectivePhase()

	target := agentHostTarget()
	canInstallManaged := managedRoot != "" && (target != "" || s.effectiveReleaseFeedURL() != "")
	canUpdate := false
	if active.Source == agentproto.BinarySourceManaged || (active.Source == agentproto.BinarySourceSystem && cfg.Mode == agentproto.BinaryModeAuto) {
		canUpdate = canInstallManaged && updateAvail
	} else if active.UpdateCommand != "" {
		canUpdate = updateAvail
	}

	errKind := s.codex.bin.op.ErrorKind
	errDetail := s.codex.bin.op.ErrorDetail
	if !active.Valid && active.ErrorKind != "" && errKind == "" && !s.isBinaryPhaseActiveLocked() {
		errKind = active.ErrorKind
		errDetail = active.ErrorDetail
	}

	totalBytes := s.codex.bin.op.TotalBytes
	if totalBytes == 0 && s.codex.bin.cachedAsset != nil {
		totalBytes = s.codex.bin.cachedAsset.ArchiveBytes
	} else if totalBytes == 0 && target != "" && s.effectiveReleaseFeedURL() == "" {
		if fb, ok := pinnedFallbackAsset(target); ok {
			totalBytes = fb.ArchiveBytes
			if latestVer == "" && active.Source == agentproto.BinarySourceManaged && active.VersionRaw != "" && compareSemverStrings(active.VersionRaw, fb.Version) < 0 {
				latestVer = fb.Version
				updateAvail = true
				canUpdate = canInstallManaged
			}
		}
	}

	removePlan := binaryRemovalPlan{}
	if active.Valid && active.Source != agentproto.BinarySourceManaged && cfg.Mode != agentproto.BinaryModeCustom {
		removePlan = removalPlanForResolvedCandidate(agentproto.EngineCodex, active, baseEnv, mergedPath)
	}

	return agentproto.ProviderBinaryState{
		Driver:                agentproto.EngineCodex,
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
		OperationID:           s.codex.bin.op.OperationID,
		TargetVersion:         s.codex.bin.op.TargetVersion,
		DownloadedBytes:       s.codex.bin.op.Downloaded,
		TotalBytes:            totalBytes,
		ProgressLine:          s.codex.bin.op.ProgressLine,
		ErrorKind:             errKind,
		ErrorDetail:           errDetail,
		LastCheckedAt:         s.codex.bin.lastCheckedAt,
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
			sessEngine = agentproto.EngineCodex
		}
		if sessEngine == engine {
			count++
		}
	}
	return count
}

func (s *Service) codexProcessRecycleController() (ProcessRecycleController, bool) {
	if s == nil {
		return nil, false
	}
	drv, ok := s.DriverForEngine(agentproto.EngineCodex)
	if !ok || drv == nil {
		return nil, false
	}
	ctrl, ok := drv.(ProcessRecycleController)
	return ctrl, ok && ctrl != nil
}

func (s *Service) recycleIdleProcess(onlyIfInside string) (recycled bool, deferred bool) {
	if s.activeTurnCount() > 0 {
		return false, true
	}
	if s.closed.Load() {
		return false, false
	}
	ctrl, ok := s.codexProcessRecycleController()
	if !ok {
		return false, false
	}
	recycled, deferred = ctrl.RecycleIdleProcess(onlyIfInside)
	if recycled {
		s.invalidateSkillsCache()
		s.clearCachedCodexModels()
		s.clearCodexRateLimits()
		s.maybeBroadcastBinaryState(s.buildBinaryState(context.Background()))
	}
	return recycled, deferred
}

func (s *Service) hasPendingDaemonRecycle() bool {
	if s == nil || s.closed.Load() {
		return false
	}
	ctrl, ok := s.codexProcessRecycleController()
	return ok && ctrl.HasPendingRecycle()
}

func (s *Service) maybeRecycleDeferredDaemon() bool {
	if !s.hasPendingDaemonRecycle() || s.activeTurnCount() > 0 {
		return false
	}
	ctrl, ok := s.codexProcessRecycleController()
	if !ok {
		return false
	}
	_, _, force := ctrl.RunningProcessInfo()
	_, _, _ = s.resolveAndSyncDaemonWithForce(context.Background(), force)
	running, _, _ := ctrl.RunningProcessInfo()
	recycled := !running && !s.closed.Load()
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

func (s *Service) adaptivePackageEnv(baseEnv []string, paths ...string) []string {
	allowHostFallback := s == nil || !s.envProbes.purePATHOnly
	return withAdaptiveCommandEnv(baseEnv, allowHostFallback, paths...)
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
	return expandUserPathWithHome(raw, "")
}

func expandUserPathWithHome(raw, home string) string {
	trimmed := strings.TrimSpace(raw)
	resolveHome := func() string {
		if home != "" {
			return home
		}
		h, _ := os.UserHomeDir()
		return h
	}
	if trimmed == "~" {
		if h := resolveHome(); h != "" {
			return h
		}
	}
	if strings.HasPrefix(trimmed, "~/") || strings.HasPrefix(trimmed, "~\\") {
		if h := resolveHome(); h != "" {
			return filepath.Join(h, trimmed[2:])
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
