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
	env := prependPackageEnvDirs(baseEnv, active.ExecutablePath, active.RealPath)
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
	if s.serverSocketPath != "" {
		env = replaceOrSetEnv(env, "KONG_SERVER_SOCK", s.serverSocketPath)
	}
	if s.serverEndpoint != "" {
		env = replaceOrSetEnv(env, "KONG_SERVER", s.serverEndpoint)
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

// ProbeCodexCLI runs `<binPath> --version` once with a short timeout to determine the CLI semver.
func ProbeCodexCLI(ctx context.Context, binPath string, env []string) agentproto.Semver {
	cleanPath := strings.TrimSpace(binPath)
	if cleanPath == "" {
		return agentproto.Semver{}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	cmd := exec.CommandContext(probeCtx, cleanPath, "--version")
	HideCmdWindow(cmd)
	if len(env) > 0 {
		cmd.Env = env
	}
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		return agentproto.Semver{}
	}
	return agentproto.ParseCodexServerVersion("", out.String())
}

func (s *Service) probeBinaryVersionCached(ctx context.Context, binPath string, env []string) agentproto.Semver {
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

	s.codex.bin.probeMu.Lock()
	cached, ok := s.codex.bin.probeCache[key]
	s.codex.bin.probeMu.Unlock()
	if ok && (!runHelp || cached.HelpChecked) {
		return cached, cached.Version.Known
	}

	sv := cached.Version
	if !ok {
		sv = ProbeCodexCLI(ctx, binPath, env)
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

	s.codex.bin.probeMu.Lock()
	if len(s.codex.bin.probeCache) > 64 {
		clear(s.codex.bin.probeCache)
	}
	s.codex.bin.probeCache[key] = entry
	s.codex.bin.probeMu.Unlock()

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
	normResolved := filepath.ToSlash(strings.ToLower(resolvedPath))
	normReal := filepath.ToSlash(strings.ToLower(realPath))

	// 1. mise (excluding npm global installs under mise's Node toolchain)
	isMiseShim := strings.TrimSuffix(filepath.Base(normReal), ".exe") == "mise"
	customMiseMatch := false
	for _, envKey := range []string{"MISE_DATA_DIR", "MISE_INSTALLS_DIR"} {
		if root := strings.TrimSpace(os.Getenv(envKey)); root != "" {
			normRoot := strings.ToLower(strings.TrimRight(filepath.ToSlash(filepath.Clean(root)), "/")) + "/"
			if strings.HasPrefix(normReal, normRoot) || strings.HasPrefix(normResolved, normRoot) {
				customMiseMatch = true
				break
			}
		}
	}
	if isMiseShim || (customMiseMatch && !strings.Contains(normReal, "/mise/installs/node/")) ||
		(strings.Contains(normReal, "/mise/installs/") && !strings.Contains(normReal, "/mise/installs/node/")) ||
		strings.Contains(normResolved, "/mise/shims/") ||
		strings.Contains(normResolved, "/mise/command-wrappers/") {
		miseBin := findCommandNearOrPath("", "mise", mergedPath)
		args := []string{"upgrade", "codex"}
		return agentproto.BinarySourceMise, "mise upgrade codex", miseBin, args
	}

	// 2. Vite+ global
	if strings.Contains(normResolved, "/.vite-plus/bin/") || strings.Contains(normResolved, "/.local/share/vite-plus/bin/") {
		vpBin := findCommandNearOrPath("", "vp", mergedPath)
		args := []string{"i", "-g", "@openai/codex"}
		return agentproto.BinarySourceVitePlus, "vp i -g @openai/codex", vpBin, args
	}

	// 3. bun global
	if strings.Contains(normResolved, "/.bun/bin/") || strings.Contains(normReal, "/.bun/bin/") {
		bunBin := findCommandNearOrPath("", "bun", mergedPath)
		args := []string{"i", "-g", "@openai/codex@latest"}
		return agentproto.BinarySourceBun, "bun i -g @openai/codex@latest", bunBin, args
	}

	// 4. pnpm global
	if strings.Contains(normResolved, "/pnpm/") || strings.Contains(normReal, "/pnpm/") {
		pnpmBin := findCommandNearOrPath("", "pnpm", mergedPath)
		args := []string{"add", "-g", "@openai/codex@latest"}
		return agentproto.BinarySourcePnpm, "pnpm add -g @openai/codex@latest", pnpmBin, args
	}

	// 5. yarn global
	if strings.Contains(normReal, "/yarn/") && strings.Contains(normReal, "/global/node_modules/") {
		yarnBin := findCommandNearOrPath("", "yarn", mergedPath)
		args := []string{"global", "add", "@openai/codex@latest"}
		return agentproto.BinarySourceYarn, "yarn global add @openai/codex@latest", yarnBin, args
	}

	// 6. Volta shim
	if strings.TrimSuffix(filepath.Base(normReal), ".exe") == "volta-shim" {
		voltaBin := findCommandNearOrPath("", "volta", mergedPath)
		args := []string{"install", "@openai/codex@latest"}
		return agentproto.BinarySourceVolta, "volta install @openai/codex@latest", voltaBin, args
	}

	// 7. npm global package (`<prefix>/lib/node_modules/@openai/codex/...` or `<prefix>/node_modules/@openai/codex/...`)
	if prefix := detectExactNPMGlobalPrefix(realPath, "@openai/codex"); prefix != "" {
		npmBin := findCommandNearOrPath(filepath.Join(prefix, "bin", "npm"), "npm", mergedPath)
		args := []string{"install", "-g", "--prefix", prefix, "@openai/codex@latest"}
		return agentproto.BinarySourceNpm, "npm install -g @openai/codex@latest", npmBin, args
	}

	// 8. Homebrew keg or cask (`<prefix>/(Cellar|Caskroom)/<name>/<version>/...`)
	if hb, ok := detectHomebrewOwnership(realPath, mergedPath); ok {
		return agentproto.BinarySourceHomebrew, hb.UpdateCommand, hb.BrewBin, hb.UpdateArgs
	}

	_ = env
	return agentproto.BinarySourceSystem, "", "", nil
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

func (s *Service) maybeBroadcastBinaryState(st agentproto.ProviderBinaryState) {
	if s.codex.bin.onStateChanged == nil {
		return
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return
	}
	encoded := string(raw)

	s.codex.bin.mu.Lock()
	unchanged := encoded == s.codex.bin.lastBroadcast
	if !unchanged {
		s.codex.bin.lastBroadcast = encoded
	}
	s.codex.bin.mu.Unlock()

	if !unchanged {
		s.codex.bin.onStateChanged(st)
	}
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

	phase := s.codex.bin.phase
	if phase == "" {
		phase = agentproto.BinaryPhaseIdle
	}

	target := agentHostTarget()
	canInstallManaged := managedRoot != "" && (target != "" || s.effectiveReleaseFeedURL() != "")
	canUpdate := false
	if active.Source == agentproto.BinarySourceManaged || (active.Source == agentproto.BinarySourceSystem && cfg.Mode == agentproto.BinaryModeAuto) {
		canUpdate = canInstallManaged && updateAvail
	} else if active.UpdateCommand != "" {
		canUpdate = updateAvail
	}

	errKind := s.codex.bin.errorKind
	errDetail := s.codex.bin.errorDetail
	if !active.Valid && active.ErrorKind != "" && errKind == "" && !s.isBinaryPhaseActiveLocked() {
		errKind = active.ErrorKind
		errDetail = active.ErrorDetail
	}

	totalBytes := s.codex.bin.totalBytes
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
		OperationID:           s.codex.bin.operationID,
		TargetVersion:         s.codex.bin.targetVersion,
		DownloadedBytes:       s.codex.bin.downloaded,
		TotalBytes:            totalBytes,
		ProgressLine:          s.codex.bin.progressLine,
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
