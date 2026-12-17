//go:build !ios && !android

package agentsvc

import (
	"context"
	"fmt"
	"kong/internal/agentproto"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const binaryRemovalTimeout = 2 * time.Minute

type binaryRemovalPlan struct {
	Bin     string
	Args    []string
	Env     []string
	Paths   []string
	Command string
}

func (p binaryRemovalPlan) valid() bool {
	return strings.TrimSpace(p.Bin) != "" || len(p.Paths) > 0
}

// Valid reports whether the removal plan targets an executable command or filesystem path.
func (p binaryRemovalPlan) Valid() bool {
	return p.valid()
}

func commandRemovalPlan(bin string, args []string, env []string) binaryRemovalPlan {
	if strings.TrimSpace(bin) == "" || len(args) == 0 {
		return binaryRemovalPlan{}
	}
	cmd := append([]string{filepath.Base(bin)}, args...)
	return binaryRemovalPlan{
		Bin:     bin,
		Args:    append([]string(nil), args...),
		Env:     append([]string(nil), env...),
		Command: strings.Join(cmd, " "),
	}
}

func pathsRemovalPlan(paths []string) binaryRemovalPlan {
	home, _ := os.UserHomeDir()
	seen := make(map[string]bool, len(paths))
	var clean []string
	for _, path := range paths {
		path = filepath.Clean(strings.TrimSpace(path))
		if path == "" || path == "." || path == string(filepath.Separator) || path == home {
			continue
		}
		if home != "" && !isPathWithinHome(path, home) {
			continue
		}
		key := removalPathKey(path)
		if seen[key] {
			continue
		}
		seen[key] = true
		clean = append(clean, path)
	}
	if len(clean) == 0 {
		return binaryRemovalPlan{}
	}
	display := make([]string, 0, len(clean))
	for _, path := range clean {
		display = append(display, shortHomePath(path, home))
	}
	return binaryRemovalPlan{
		Paths:   clean,
		Command: "Remove " + strings.Join(display, ", "),
	}
}

func removalPathKey(path string) string {
	path = filepath.Clean(path)
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return path
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return filepath.Clean(resolved)
	}
	return path
}

func shortHomePath(path, home string) string {
	path = filepath.Clean(path)
	sep := string(filepath.Separator)
	if home != "" && (path == home || strings.HasPrefix(path, strings.TrimRight(home, sep)+sep)) {
		return "~" + strings.TrimPrefix(path, home)
	}
	realPath, pathErr := filepath.EvalSymlinks(path)
	realHome, homeErr := filepath.EvalSymlinks(home)
	if pathErr == nil && homeErr == nil {
		realPath = filepath.Clean(realPath)
		realHome = filepath.Clean(realHome)
		if realPath == realHome || strings.HasPrefix(realPath, strings.TrimRight(realHome, sep)+sep) {
			return "~" + strings.TrimPrefix(realPath, realHome)
		}
	}
	return path
}

func isPathWithinHome(path, home string) bool {
	path = filepath.Clean(path)
	home = filepath.Clean(home)
	if path == "" || home == "" || !filepath.IsAbs(path) || !filepath.IsAbs(home) {
		return false
	}
	realHome := home
	if resolved, err := filepath.EvalSymlinks(home); err == nil {
		realHome = filepath.Clean(resolved)
	}
	probe := path
	for {
		resolved, err := filepath.EvalSymlinks(probe)
		if err == nil {
			return isPathInsideDir(resolved, realHome)
		}
		if !os.IsNotExist(err) {
			return false
		}
		parent := filepath.Dir(probe)
		if parent == probe {
			return false
		}
		probe = parent
	}
}

func homebrewRemovalPlan(brewBin, prefix, kind, name string, env []string, mergedPath string) binaryRemovalPlan {
	name = strings.TrimSpace(name)
	if name == "" {
		return binaryRemovalPlan{}
	}
	if strings.TrimSpace(brewBin) == "" && prefix != "" {
		brewBin = findCommandNearOrPath(filepath.Join(prefix, "bin", "brew"), "brew", mergedPath)
	}
	args := []string{"uninstall"}
	if strings.EqualFold(kind, "cask") {
		args = append(args, "--cask")
	}
	args = append(args, name)
	return commandRemovalPlan(brewBin, args, env)
}

func npmRemovalPlan(npmBin, pkg, realPath string, env []string, mergedPath string) binaryRemovalPlan {
	pkg = strings.TrimSpace(pkg)
	if pkg == "" {
		return binaryRemovalPlan{}
	}
	prefix := detectExactNPMGlobalPrefix(realPath, pkg)
	if strings.TrimSpace(npmBin) == "" {
		var nearDirs []string
		if prefix != "" {
			nearDirs = []string{filepath.Join(prefix, "bin"), prefix}
		}
		npmBin = findCommandNearDirs(nearDirs, "", "npm", mergedPath)
	}
	args := []string{"uninstall", "-g"}
	if prefix != "" {
		args = append(args, "--prefix", prefix)
	}
	args = append(args, pkg)
	return commandRemovalPlan(npmBin, args, env)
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

func nodeModulePackageNameFromPath(realPath string) string {
	slash := filepath.ToSlash(realPath)
	idx := strings.LastIndex(strings.ToLower(slash), "/lib/node_modules/")
	if idx < 0 {
		return ""
	}
	return extractNodeModulePackageName(slash[idx+len("/lib/node_modules/"):])
}

type removalCandidateMeta struct {
	driver         string
	source         string
	executablePath string
	realPath       string
	updateBin      string
	homebrewBin    string
	miseBin        string
	miseTool       string
	npmPackage     string
}

func removalPlanForCandidate(meta removalCandidateMeta, env []string, mergedPath string) binaryRemovalPlan {
	switch meta.source {
	case agentproto.BinarySourceHomebrew:
		prefix, kind, name, ok := homebrewPackageFromPath(meta.realPath)
		if !ok {
			return binaryRemovalPlan{}
		}
		brewBin := meta.homebrewBin
		if brewBin == "" {
			brewBin = meta.updateBin
		}
		return homebrewRemovalPlan(brewBin, prefix, kind, name, env, mergedPath)
	case agentproto.BinarySourceNpm, agentproto.BinarySourcePnpm, agentproto.BinarySourceBun, agentproto.BinarySourceYarn:
		pkg := meta.npmPackage
		if pkg == "" {
			pkg = nodeModulePackageNameFromPath(meta.realPath)
		}
		if meta.driver == agentproto.EngineCodex {
			pkg = "@openai/codex"
		}
		switch meta.source {
		case agentproto.BinarySourceNpm:
			return npmRemovalPlan(meta.updateBin, pkg, meta.realPath, env, mergedPath)
		case agentproto.BinarySourceYarn:
			return commandRemovalPlan(meta.updateBin, []string{"global", "remove", pkg}, env)
		default:
			return commandRemovalPlan(meta.updateBin, []string{"remove", "-g", pkg}, env)
		}
	case agentproto.BinarySourceVolta:
		tool := meta.miseTool
		if tool == "" {
			tool = binaryToolName(meta.executablePath)
		}
		return commandRemovalPlan(meta.updateBin, []string{"uninstall", tool}, env)
	case agentproto.BinarySourceMise:
		miseBin := meta.miseBin
		if miseBin == "" {
			miseBin = meta.updateBin
		}
		tool := meta.miseTool
		if tool == "" {
			tool = binaryToolName(meta.executablePath)
		}
		return commandRemovalPlan(miseBin, []string{"uninstall", tool}, env)
	case agentproto.BinarySourceNative:
		if agentproto.IsExternalCLIDriver(meta.driver) {
			return nativeExternalRemovalPlan(meta.driver, meta.executablePath, meta.realPath)
		}
		return userLocalRemovalPlan(meta.executablePath, meta.realPath)
	case agentproto.BinarySourceSystem:
		return userLocalRemovalPlan(meta.executablePath, meta.realPath)
	default:
		return binaryRemovalPlan{}
	}
}

func removalPlanForExternalCLI(drv string, cand extResolvedCandidate, env []string, mergedPath string) binaryRemovalPlan {
	if !cand.Valid {
		return binaryRemovalPlan{}
	}
	spec, _ := externalCLISpecFor(drv)
	return removalPlanForCandidate(removalCandidateMeta{
		driver:         drv,
		source:         cand.Source,
		executablePath: cand.ExecutablePath,
		realPath:       cand.RealPath,
		updateBin:      cand.UpdateBin,
		homebrewBin:    cand.HomebrewBin,
		miseBin:        cand.MiseBin,
		miseTool:       spec.MiseTool,
		npmPackage:     cand.NPMPackage,
	}, env, mergedPath)
}

func removalPlanForResolvedCandidate(driver string, cand resolvedCandidate, env []string, mergedPath string) binaryRemovalPlan {
	if !cand.Valid {
		return binaryRemovalPlan{}
	}
	return removalPlanForCandidate(removalCandidateMeta{
		driver:         driver,
		source:         cand.Source,
		executablePath: cand.ExecutablePath,
		realPath:       cand.RealPath,
		updateBin:      cand.UpdateBin,
	}, env, mergedPath)
}

func homebrewPackageFromPath(realPath string) (prefix, kind, name string, ok bool) {
	matches := homebrewKegRegex.FindStringSubmatch(filepath.ToSlash(realPath))
	if len(matches) != 4 {
		return "", "", "", false
	}
	kind = "formula"
	if strings.EqualFold(matches[2], "Caskroom") {
		kind = "cask"
	}
	return matches[1], kind, matches[3], true
}

func binaryToolName(executablePath string) string {
	name := filepath.Base(filepath.Clean(executablePath))
	if strings.EqualFold(filepath.Ext(name), ".exe") {
		name = strings.TrimSuffix(name, filepath.Ext(name))
	}
	return name
}

func nativeExternalRemovalPlan(driver, executablePath, realPath string) binaryRemovalPlan {
	home, _ := os.UserHomeDir()
	var paths []string
	add := func(path string) {
		path = filepath.Clean(strings.TrimSpace(path))
		if path == "" || path == "." || path == string(filepath.Separator) || path == home {
			return
		}
		if home != "" && !isPathWithinHome(path, home) {
			return
		}
		paths = append(paths, path)
	}
	add(executablePath)
	switch driver {
	case agentproto.EngineClaude:
		if versionPath := claudeVersionRemovalPath(realPath); versionPath != "" {
			add(versionPath)
		} else {
			add(realPath)
		}
	case agentproto.EngineOpenCode:
		add(realPath)
		if home != "" {
			add(filepath.Join(home, ".opencode", "bin", "opencode"))
		}
	case agentproto.EngineGrok:
		add(realPath)
		if home != "" {
			add(filepath.Join(home, ".grok", "bin", "grok"))
			add(filepath.Join(home, ".local", "bin", "grok"))
		}
	case agentproto.EngineCursor:
		add(realPath)
		if home != "" {
			add(filepath.Join(home, ".local", "bin", "cursor-agent"))
		}
	case agentproto.EngineKimi:
		add(realPath)
		if home != "" {
			add(filepath.Join(home, ".local", "bin", "kimi"))
		}
	default:
		add(realPath)
	}
	return pathsRemovalPlan(paths)
}

func claudeVersionRemovalPath(path string) string {
	path = filepath.Clean(strings.TrimSpace(path))
	if path == "" || path == "." || path == string(filepath.Separator) {
		return ""
	}
	for {
		parent := filepath.Dir(path)
		if filepath.Base(parent) == "versions" && filepath.Base(filepath.Dir(parent)) == "claude" {
			return path
		}
		if parent == path {
			return ""
		}
		path = parent
	}
}

func userLocalRemovalPlan(executablePath, realPath string) binaryRemovalPlan {
	home, _ := os.UserHomeDir()
	executablePath = filepath.Clean(strings.TrimSpace(executablePath))
	realPath = filepath.Clean(strings.TrimSpace(realPath))
	if home == "" || executablePath == "" || !isPathWithinHome(executablePath, home) {
		return binaryRemovalPlan{}
	}
	if realPath != "" && !isPathWithinHome(realPath, home) {
		return binaryRemovalPlan{}
	}
	return pathsRemovalPlan([]string{executablePath, realPath})
}

func executeBinaryRemovalPlan(ctx context.Context, plan binaryRemovalPlan, baseEnv []string) error {
	if !plan.valid() {
		return fmt.Errorf("this installation cannot be removed automatically")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if plan.Bin != "" {
		runCtx, cancel := context.WithTimeout(ctx, binaryRemovalTimeout)
		defer cancel()
		cmd := exec.CommandContext(runCtx, plan.Bin, plan.Args...)
		hideCmdWindow(cmd)
		cmdEnv := baseEnv
		if len(plan.Env) > 0 {
			cmdEnv = plan.Env
		}
		cmd.Env = withAdaptiveCommandEnv(cmdEnv, os.Getenv("KONG_CODEX_PURE_PATH") != "1", plan.Bin)
		cmd.Stdin = nil
		out, err := cmd.CombinedOutput()
		if err != nil {
			detail := strings.TrimSpace(string(out))
			if detail == "" {
				detail = err.Error()
			}
			return fmt.Errorf("%s", detail)
		}
	}
	for _, path := range plan.Paths {
		info, err := os.Lstat(path)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return err
		}
		if info.IsDir() {
			if err := os.RemoveAll(path); err != nil {
				return err
			}
			continue
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

// UninstallCLIRuntime removes one installed CLI runtime using the plan already
// attached to its resolved state. Kong-managed Codex and Antigravity runtimes
// keep their existing uninstall path so their versioned directories and leases
// remain handled by the owning subsystem.
func (s *Service) UninstallCLIRuntime(ctx context.Context, driver string) (agentproto.ProviderBinaryState, error) {
	drv := strings.ToLower(strings.TrimSpace(driver))
	switch drv {
	case agentproto.EngineCodex:
		st := s.ManagedProviderBinaryStatus(ctx)
		if st.Source == agentproto.BinarySourceManaged && st.CanRemoveManaged {
			return s.UninstallManagedProviderBinary(ctx)
		}
		if st.CanRemove {
			if st.ActiveSessionCount > 0 {
				return st, newBinaryOpError("active_sessions", "Stop active Codex sessions before uninstalling.", nil)
			}
			if _, deferred := s.recycleIdleProcess(""); deferred {
				return st, newBinaryOpError("active_sessions", "Stop active Codex sessions before uninstalling.", nil)
			}
			s.codex.bin.mu.Lock()
			if s.isBinaryPhaseActiveLocked() {
				busy := s.buildBinaryStateLocked(ctx)
				s.codex.bin.mu.Unlock()
				return busy, newBinaryOpError("remove_busy", "Finish or cancel the active Codex operation before uninstalling.", nil)
			}
			s.codex.bin.op.BeginSync(agentproto.BinaryPhaseRemoving, st.RemoveCommand)
			s.codex.bin.mu.Unlock()
			s.broadcastCurrentBinaryState(ctx)
			return s.ExecuteResolvedRemoval(ctx, ResolvedRemovalSpec{
				State:      st,
				Invalidate: func() { s.invalidateAllProbeCache() },
				Reload:     func() agentproto.ProviderBinaryState { return s.ManagedProviderBinaryStatus(ctx) },
				MarkDone: func() {
					s.codex.bin.mu.Lock()
					s.codex.bin.op.ResetIdle()
					s.codex.bin.mu.Unlock()
				},
				MarkFailed: func(detail string) {
					s.codex.bin.mu.Lock()
					s.codex.bin.op.Fail("remove_failed", detail)
					s.codex.bin.mu.Unlock()
				},
				Broadcast: s.maybeBroadcastBinaryState,
			})
		}
		if st.CanRemoveManaged {
			return s.UninstallManagedProviderBinary(ctx)
		}
		return st, newBinaryOpError("remove_unavailable", "This Codex installation cannot be removed automatically.", nil)
	case agentproto.EngineAntigravity:
		if agyDrv, ok := s.DriverForEngine(agentproto.EngineAntigravity); ok && agyDrv != nil {
			if bm, ok := agyDrv.(BinaryManagerProvider); ok {
				return bm.UninstallBinary(ctx)
			}
		}
		return agentproto.ProviderBinaryState{Driver: agentproto.EngineAntigravity}, newBinaryOpError("remove_unavailable", "Antigravity binary manager is unavailable.", nil)
	default:
		if !agentproto.IsExternalCLIDriver(drv) {
			return agentproto.ProviderBinaryState{}, newBinaryOpError("unknown_driver", "Unsupported CLI runtime driver: "+driver, nil)
		}
		return s.UninstallExternalCLIBinary(ctx, drv)
	}
}

// UninstallExternalCLIBinary removes the installation currently resolved for an
// external CLI runtime. Package-manager installations are removed through their
// owning package manager; official standalone installers remove only the
// executable or version directory and leave credentials and session data intact.
func (s *Service) UninstallExternalCLIBinary(ctx context.Context, driver string) (agentproto.ProviderBinaryState, error) {
	drv := strings.ToLower(strings.TrimSpace(driver))
	if !agentproto.IsExternalCLIDriver(drv) {
		return agentproto.ProviderBinaryState{}, newBinaryOpError("unknown_driver", "Unsupported CLI runtime driver: "+driver, nil)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	baseEnv, mergedPath := s.buildBaseEnvironment(ctx)

	s.extCLI.mu.Lock()
	rt := s.extCLI.runtimes[drv]
	if rt == nil {
		s.extCLI.mu.Unlock()
		return agentproto.ProviderBinaryState{}, newBinaryOpError("unknown_driver", "Unsupported CLI runtime driver: "+driver, nil)
	}
	if rt.Op.IsActive() {
		st := s.buildExternalCLIStateLocked(ctx, drv, baseEnv, mergedPath)
		s.extCLI.mu.Unlock()
		return st, newBinaryOpError("remove_busy", "Finish or cancel the active CLI operation before uninstalling.", nil)
	}
	if s.activeTurnCountForEngine(drv) > 0 {
		st := s.buildExternalCLIStateLocked(ctx, drv, baseEnv, mergedPath)
		s.extCLI.mu.Unlock()
		return st, newBinaryOpError("active_sessions", "Stop active agent sessions before uninstalling this CLI runtime.", nil)
	}
	if rt.Config.Mode == agentproto.BinaryModeCustom {
		st := s.buildExternalCLIStateLocked(ctx, drv, baseEnv, mergedPath)
		s.extCLI.mu.Unlock()
		return st, newBinaryOpError("remove_unavailable", "Custom CLI installations cannot be removed automatically.", nil)
	}

	cand := s.resolveExternalCLICandidate(ctx, drv, rt.Config, baseEnv, mergedPath)
	plan := removalPlanForExternalCLI(drv, cand, baseEnv, mergedPath)
	if !cand.Valid {
		st := s.buildExternalCLIStateLocked(ctx, drv, baseEnv, mergedPath)
		s.extCLI.mu.Unlock()
		return st, newBinaryOpError("remove_unavailable", "This CLI runtime is not installed.", nil)
	}
	if !plan.valid() {
		st := s.buildExternalCLIStateLocked(ctx, drv, baseEnv, mergedPath)
		s.extCLI.mu.Unlock()
		return st, newBinaryOpError("remove_unavailable", "This installation cannot be removed automatically.", nil)
	}

	opID := rt.Op.Begin(agentproto.BinaryPhaseRemoving, rt.Op.TargetVersion, plan.Command, 0, nil)
	st := s.buildExternalCLIStateLocked(ctx, drv, baseEnv, mergedPath)
	s.extCLI.mu.Unlock()

	s.maybeBroadcastExternalCLIState(st)
	if err := executeBinaryRemovalPlan(ctx, plan, baseEnv); err != nil {
		s.extCLI.mu.Lock()
		if current := s.extCLI.runtimes[drv]; current != nil && current.Op.OperationID == opID {
			current.Op.Fail("remove_failed", err.Error())
		}
		failed := s.buildExternalCLIStateLocked(context.Background(), drv, baseEnv, mergedPath)
		s.extCLI.mu.Unlock()
		s.maybeBroadcastExternalCLIState(failed)
		return failed, newBinaryOpError("remove_failed", err.Error(), err)
	}

	s.invalidateAllExtCLIProbeCache()
	bgCtx := context.Background()
	s.extCLI.mu.Lock()
	if current := s.extCLI.runtimes[drv]; current != nil && current.Op.OperationID == opID {
		current.Op.ResetIdle()
	}
	final := s.buildExternalCLIStateLocked(bgCtx, drv, baseEnv, mergedPath)
	if final.Installed {
		if current := s.extCLI.runtimes[drv]; current != nil {
			current.Op.Fail("remove_failed", fmt.Sprintf("Removed the selected installation, but another %s is still available at %s.", final.Driver, final.ExecutablePath))
		}
		final = s.buildExternalCLIStateLocked(bgCtx, drv, baseEnv, mergedPath)
	}
	s.extCLI.mu.Unlock()
	s.maybeBroadcastExternalCLIState(final)
	if final.ErrorKind == "remove_failed" {
		return final, newBinaryOpError("remove_failed", final.ErrorDetail, nil)
	}
	return final, nil
}

// ResolvedRemovalSpec describes how ExecuteResolvedRemoval executes a planned uninstall and updates UI state.
type ResolvedRemovalSpec struct {
	State      agentproto.ProviderBinaryState
	Invalidate func()
	Reload     func() agentproto.ProviderBinaryState
	MarkDone   func()
	MarkFailed func(string)
	Broadcast  func(agentproto.ProviderBinaryState)
}

// ExecuteResolvedRemoval runs the uninstall plan attached to spec.State and transitions binary state accordingly.
func (s *Service) ExecuteResolvedRemoval(ctx context.Context, spec ResolvedRemovalSpec) (agentproto.ProviderBinaryState, error) {
	plan := binaryRemovalPlan{
		Bin:   spec.State.RemoveBin,
		Args:  spec.State.RemoveArgs,
		Env:   spec.State.RemoveEnv,
		Paths: spec.State.RemovePaths,
	}
	if !plan.valid() {
		detail := "This installation cannot be removed automatically."
		spec.MarkFailed(detail)
		failed := spec.Reload()
		spec.Broadcast(failed)
		return failed, newBinaryOpError("remove_unavailable", detail, nil)
	}
	baseEnv, _ := s.buildBaseEnvironment(ctx)
	if err := executeBinaryRemovalPlan(ctx, plan, baseEnv); err != nil {
		spec.MarkFailed(err.Error())
		failed := spec.Reload()
		spec.Broadcast(failed)
		return failed, newBinaryOpError("remove_failed", err.Error(), err)
	}
	if spec.Invalidate != nil {
		spec.Invalidate()
	}
	spec.MarkDone()
	final := spec.Reload()
	if final.Installed {
		detail := fmt.Sprintf("Removed the selected installation, but another %s copy is still available at %s.", final.Driver, final.ExecutablePath)
		spec.MarkFailed(detail)
		final = spec.Reload()
		spec.Broadcast(final)
		return final, newBinaryOpError("remove_failed", detail, nil)
	}
	spec.Broadcast(final)
	return final, nil
}
