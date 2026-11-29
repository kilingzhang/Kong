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
	if strings.TrimSpace(npmBin) == "" {
		npmBin = findCommandNearOrPath("", "npm", mergedPath)
	}
	args := []string{"uninstall", "-g"}
	if prefix := detectExactNPMGlobalPrefix(realPath, pkg); prefix != "" {
		args = append(args, "--prefix", prefix)
	}
	args = append(args, pkg)
	return commandRemovalPlan(npmBin, args, env)
}

func nodeModulePackageNameFromPath(realPath string) string {
	slash := filepath.ToSlash(realPath)
	idx := strings.LastIndex(strings.ToLower(slash), "/lib/node_modules/")
	if idx < 0 {
		return ""
	}
	return extractNodeModulePackageName(slash[idx+len("/lib/node_modules/"):])
}

func removalPlanForExternalCLI(drv string, cand extResolvedCandidate, env []string, mergedPath string) binaryRemovalPlan {
	if !cand.Valid {
		return binaryRemovalPlan{}
	}
	spec, _ := externalCLISpecFor(drv)
	switch cand.Source {
	case agentproto.BinarySourceHomebrew:
		prefix, kind, name, ok := homebrewPackageFromPath(cand.RealPath)
		if !ok {
			return binaryRemovalPlan{}
		}
		return homebrewRemovalPlan(cand.HomebrewBin, prefix, kind, name, env, mergedPath)
	case agentproto.BinarySourceNpm:
		return npmRemovalPlan(cand.UpdateBin, cand.NPMPackage, cand.RealPath, env, mergedPath)
	case agentproto.BinarySourcePnpm:
		return commandRemovalPlan(cand.UpdateBin, []string{"remove", "-g", cand.NPMPackage}, env)
	case agentproto.BinarySourceBun:
		return commandRemovalPlan(cand.UpdateBin, []string{"remove", "-g", cand.NPMPackage}, env)
	case agentproto.BinarySourceYarn:
		return commandRemovalPlan(cand.UpdateBin, []string{"global", "remove", cand.NPMPackage}, env)
	case agentproto.BinarySourceVolta:
		return commandRemovalPlan(cand.UpdateBin, []string{"uninstall", spec.MiseTool}, env)
	case agentproto.BinarySourceMise:
		return commandRemovalPlan(cand.MiseBin, []string{"uninstall", spec.MiseTool}, env)
	case agentproto.BinarySourceNative:
		return nativeExternalRemovalPlan(drv, cand.ExecutablePath, cand.RealPath)
	case agentproto.BinarySourceSystem:
		return userLocalRemovalPlan(cand.ExecutablePath, cand.RealPath)
	default:
		return binaryRemovalPlan{}
	}
}

func removalPlanForResolvedCandidate(driver string, cand resolvedCandidate, env []string, mergedPath string) binaryRemovalPlan {
	if !cand.Valid {
		return binaryRemovalPlan{}
	}
	switch cand.Source {
	case agentproto.BinarySourceHomebrew:
		prefix, kind, name, ok := homebrewPackageFromPath(cand.RealPath)
		if !ok {
			return binaryRemovalPlan{}
		}
		return homebrewRemovalPlan(cand.UpdateBin, prefix, kind, name, env, mergedPath)
	case agentproto.BinarySourceNpm:
		pkg := nodeModulePackageNameFromPath(cand.RealPath)
		if driver == agentproto.EngineCodex {
			pkg = "@openai/codex"
		}
		return npmRemovalPlan(cand.UpdateBin, pkg, cand.RealPath, env, mergedPath)
	case agentproto.BinarySourcePnpm:
		pkg := nodeModulePackageNameFromPath(cand.RealPath)
		if driver == agentproto.EngineCodex {
			pkg = "@openai/codex"
		}
		return commandRemovalPlan(cand.UpdateBin, []string{"remove", "-g", pkg}, env)
	case agentproto.BinarySourceBun:
		pkg := nodeModulePackageNameFromPath(cand.RealPath)
		if driver == agentproto.EngineCodex {
			pkg = "@openai/codex"
		}
		return commandRemovalPlan(cand.UpdateBin, []string{"remove", "-g", pkg}, env)
	case agentproto.BinarySourceYarn:
		pkg := nodeModulePackageNameFromPath(cand.RealPath)
		if driver == agentproto.EngineCodex {
			pkg = "@openai/codex"
		}
		return commandRemovalPlan(cand.UpdateBin, []string{"global", "remove", pkg}, env)
	case agentproto.BinarySourceVolta:
		return commandRemovalPlan(cand.UpdateBin, []string{"uninstall", binaryToolName(cand.ExecutablePath)}, env)
	case agentproto.BinarySourceMise:
		return commandRemovalPlan(cand.UpdateBin, []string{"uninstall", binaryToolName(cand.ExecutablePath)}, env)
	case agentproto.BinarySourceNative, agentproto.BinarySourceSystem:
		return userLocalRemovalPlan(cand.ExecutablePath, cand.RealPath)
	default:
		return binaryRemovalPlan{}
	}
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
		if len(plan.Env) > 0 {
			cmd.Env = plan.Env
		} else {
			cmd.Env = baseEnv
		}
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
			s.codex.bin.phase = agentproto.BinaryPhaseRemoving
			s.codex.bin.errorKind = ""
			s.codex.bin.errorDetail = ""
			s.codex.bin.progressLine = st.RemoveCommand
			s.codex.bin.mu.Unlock()
			s.broadcastCurrentBinaryState(ctx)
			return s.executeResolvedRemoval(ctx, st,
				func() { s.invalidateAllProbeCache() },
				func() agentproto.ProviderBinaryState { return s.ManagedProviderBinaryStatus(ctx) },
				func() {
					s.codex.bin.mu.Lock()
					s.codex.bin.phase = agentproto.BinaryPhaseIdle
					s.codex.bin.progressLine = ""
					s.codex.bin.errorKind = ""
					s.codex.bin.errorDetail = ""
					s.codex.bin.mu.Unlock()
				},
				func(detail string) {
					s.codex.bin.mu.Lock()
					s.codex.bin.phase = agentproto.BinaryPhaseFailed
					s.codex.bin.errorKind = "remove_failed"
					s.codex.bin.errorDetail = detail
					s.codex.bin.mu.Unlock()
				},
				s.maybeBroadcastBinaryState,
			)
		}
		if st.CanRemoveManaged {
			return s.UninstallManagedProviderBinary(ctx)
		}
		return st, newBinaryOpError("remove_unavailable", "This Codex installation cannot be removed automatically.", nil)
	case agentproto.EngineAntigravity:
		st := s.AntigravityBinaryStatus(ctx)
		if st.Source == agentproto.BinarySourceManaged && st.CanRemoveManaged {
			return s.UninstallAntigravityBinary(ctx)
		}
		if st.CanRemove {
			if st.ActiveSessionCount > 0 {
				return st, newBinaryOpError("active_sessions", "Stop active Antigravity sessions before uninstalling.", nil)
			}
			s.agy.bin.mu.Lock()
			if s.isAgyPhaseActiveLocked() {
				busy := s.buildAntigravityBinaryStateLocked(ctx)
				s.agy.bin.mu.Unlock()
				return busy, newBinaryOpError("remove_busy", "Finish or cancel the active Antigravity operation before uninstalling.", nil)
			}
			s.agy.bin.phase = agentproto.BinaryPhaseRemoving
			s.agy.bin.errorKind = ""
			s.agy.bin.errorDetail = ""
			s.agy.bin.progressLine = st.RemoveCommand
			s.agy.bin.mu.Unlock()
			s.broadcastCurrentAntigravityBinaryState(ctx)
			return s.executeResolvedRemoval(ctx, st,
				func() { s.invalidateAllAgyProbeCache() },
				func() agentproto.ProviderBinaryState { return s.AntigravityBinaryStatus(ctx) },
				func() {
					s.agy.bin.mu.Lock()
					s.agy.bin.phase = agentproto.BinaryPhaseIdle
					s.agy.bin.progressLine = ""
					s.agy.bin.errorKind = ""
					s.agy.bin.errorDetail = ""
					s.agy.bin.mu.Unlock()
				},
				func(detail string) {
					s.agy.bin.mu.Lock()
					s.agy.bin.phase = agentproto.BinaryPhaseFailed
					s.agy.bin.errorKind = "remove_failed"
					s.agy.bin.errorDetail = detail
					s.agy.bin.mu.Unlock()
				},
				s.maybeBroadcastAntigravityBinaryState,
			)
		}
		if st.CanRemoveManaged {
			return s.UninstallAntigravityBinary(ctx)
		}
		return st, newBinaryOpError("remove_unavailable", "This Antigravity installation cannot be removed automatically.", nil)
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
	if isBinaryPhaseActive(rt.Phase) {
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

	opID := newBinaryOpID()
	rt.OperationID = opID
	rt.Phase = agentproto.BinaryPhaseRemoving
	rt.ProgressLine = plan.Command
	rt.ErrorKind = ""
	rt.ErrorDetail = ""
	st := s.buildExternalCLIStateLocked(ctx, drv, baseEnv, mergedPath)
	s.extCLI.mu.Unlock()

	s.maybeBroadcastExternalCLIState(st)
	if err := executeBinaryRemovalPlan(ctx, plan, baseEnv); err != nil {
		s.extCLI.mu.Lock()
		if current := s.extCLI.runtimes[drv]; current != nil && current.OperationID == opID {
			current.Phase = agentproto.BinaryPhaseFailed
			current.ProgressLine = ""
			current.ErrorKind = "remove_failed"
			current.ErrorDetail = err.Error()
		}
		failed := s.buildExternalCLIStateLocked(context.Background(), drv, baseEnv, mergedPath)
		s.extCLI.mu.Unlock()
		s.maybeBroadcastExternalCLIState(failed)
		return failed, newBinaryOpError("remove_failed", err.Error(), err)
	}

	s.invalidateAllExtCLIProbeCache()
	bgCtx := context.Background()
	s.extCLI.mu.Lock()
	if current := s.extCLI.runtimes[drv]; current != nil && current.OperationID == opID {
		current.Phase = agentproto.BinaryPhaseIdle
		current.OperationID = ""
		current.TargetVersion = ""
		current.ProgressLine = ""
		current.ErrorKind = ""
		current.ErrorDetail = ""
	}
	final := s.buildExternalCLIStateLocked(bgCtx, drv, baseEnv, mergedPath)
	if final.Installed {
		if current := s.extCLI.runtimes[drv]; current != nil {
			current.Phase = agentproto.BinaryPhaseFailed
			current.ErrorKind = "remove_failed"
			current.ErrorDetail = fmt.Sprintf("Removed the selected installation, but another %s is still available at %s.", final.Driver, final.ExecutablePath)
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

func (s *Service) executeResolvedRemoval(
	ctx context.Context,
	st agentproto.ProviderBinaryState,
	invalidate func(),
	reload func() agentproto.ProviderBinaryState,
	markDone func(),
	markFailed func(string),
	broadcast func(agentproto.ProviderBinaryState),
) (agentproto.ProviderBinaryState, error) {
	plan := binaryRemovalPlan{
		Bin:   st.RemoveBin,
		Args:  st.RemoveArgs,
		Env:   st.RemoveEnv,
		Paths: st.RemovePaths,
	}
	if !plan.valid() {
		detail := "This installation cannot be removed automatically."
		markFailed(detail)
		failed := reload()
		broadcast(failed)
		return failed, newBinaryOpError("remove_unavailable", detail, nil)
	}
	baseEnv, _ := s.buildBaseEnvironment(ctx)
	if err := executeBinaryRemovalPlan(ctx, plan, baseEnv); err != nil {
		markFailed(err.Error())
		failed := reload()
		broadcast(failed)
		return failed, newBinaryOpError("remove_failed", err.Error(), err)
	}
	if invalidate != nil {
		invalidate()
	}
	markDone()
	final := reload()
	if final.Installed {
		detail := fmt.Sprintf("Removed the selected installation, but another %s copy is still available at %s.", final.Driver, final.ExecutablePath)
		markFailed(detail)
		final = reload()
		broadcast(final)
		return final, newBinaryOpError("remove_failed", detail, nil)
	}
	broadcast(final)
	return final, nil
}
