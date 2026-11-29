//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"fmt"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

func fileContainsExactTrimmedLine(path, want string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	for _, ln := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(ln) == want {
			return true
		}
	}
	return false
}

func (s *Service) userVisiblePathEntries(ctx context.Context) []string {
	if s.envProbes.purePATHOnly {
		return splitPathList(os.Getenv("PATH"))
	}
	if runtime.GOOS == "windows" {
		return dedupeStrings(splitPathList(os.Getenv("PATH")))
	}
	var raw string
	s.envProbes.shellProbeMu.Lock()
	probed := s.envProbes.shellProbed
	cached := s.envProbes.shellProbedPath
	s.envProbes.shellProbeMu.Unlock()
	if probed && cached != "" {
		raw = cached + string(os.PathListSeparator) + os.Getenv("PATH")
	} else if os.Getenv("KONG_SKIP_SHELL_PROBE") != "1" && (!strings.EqualFold(os.Getenv("CI"), "true") || os.Getenv("KONG_FORCE_SHELL_PROBE") == "1") {
		sh := os.Getenv("SHELL")
		if sh == "" {
			sh = "/bin/zsh"
		}
		res := probeShellPath(ctx, sh)
		s.envProbes.shellProbeMu.Lock()
		s.envProbes.shellProbed = true
		s.envProbes.shellProbedPath = res
		s.envProbes.shellProbeMu.Unlock()
		if res != "" {
			raw = res + string(os.PathListSeparator) + os.Getenv("PATH")
		} else {
			raw = os.Getenv("PATH")
		}
	} else {
		raw = os.Getenv("PATH")
	}
	return dedupeStrings(splitPathList(raw))
}

func (s *Service) healKongCLILocked(bundled, home, launcher string, pathDirs []string) bool {
	if runtime.GOOS == "windows" || bundled == "" || home == "" || launcher == "" {
		return false
	}

	var ourEntries []string
	seen := make(map[string]bool)
	addEntry := func(p string) {
		clean := filepath.Clean(p)
		if !seen[clean] {
			seen[clean] = true
			ourEntries = append(ourEntries, p)
		}
	}

	for _, dir := range s.kongCLIKnownDirs(home) {
		cand := filepath.Join(dir, "kong")
		if isOurKongCLIEntry(cand, launcher, s.stateDir, bundled) {
			addEntry(cand)
		}
	}

	launcherExists := false
	if info, err := os.Lstat(launcher); err == nil && !info.IsDir() {
		launcherExists = true
	}

	needLauncher := len(ourEntries) > 0 || launcherExists
	if !needLauncher {
		for _, dir := range pathDirs {
			cand := filepath.Join(dir, "kong")
			info, err := os.Lstat(cand)
			if err != nil || info.IsDir() {
				continue
			}
			if isOurKongCLIEntry(cand, launcher, s.stateDir, bundled) {
				needLauncher = true
			}
			break
		}
	}
	if !needLauncher {
		return false
	}

	healed := false
	_, launcherChanged, err := s.ensureKongCLILauncherWithChanged(bundled)
	if err != nil {
		return false
	}
	if launcherChanged {
		healed = true
	}

	for _, entry := range ourEntries {
		if kongCLILinkLeadsTo(entry, launcher) {
			continue
		}
		if err := atomicReplaceSymlink(entry, launcher); err == nil {
			healed = true
		}
	}
	return healed
}

func (s *Service) computeKongCLIStateLocked(ctx context.Context) agentproto.KongCLICommandState {
	if runtime.GOOS == "windows" {
		return agentproto.KongCLICommandState{Supported: false}
	}
	bundled := s.resolveBundledKongExecutable()
	home := s.effectiveKongCLIHomeDir()
	launcher := s.kongCLILauncherPath()
	if bundled == "" || home == "" || launcher == "" {
		return agentproto.KongCLICommandState{Supported: false}
	}
	return s.computeKongCLIStateWithPathLocked(bundled, home, launcher, s.userVisiblePathEntries(ctx))
}

func (s *Service) computeKongCLIStateWithPathLocked(bundled, home, launcher string, pathDirs []string) agentproto.KongCLICommandState {
	launcherPresent := ""
	if isExecutableRegularFile(launcher) {
		launcherPresent = launcher
	}

	foundOurLink := ""
	for _, dir := range s.kongCLIKnownDirs(home) {
		cand := filepath.Join(dir, "kong")
		if isOurKongCLIEntry(cand, launcher, s.stateDir, bundled) {
			foundOurLink = cand
			break
		}
	}

	installedPath := ""
	if foundOurLink != "" && kongCLILinkLeadsTo(foundOurLink, launcher) {
		installedPath = foundOurLink
	}

	firstOnPath := ""
	for _, dir := range pathDirs {
		cand := filepath.Join(dir, "kong")
		if isExecutableRegularFile(cand) {
			firstOnPath = cand
			break
		}
	}

	runsOurs := firstOnPath != "" && runsOurKongCLILauncher(firstOnPath, launcher, s.stateDir, bundled)
	shadowedBy := ""
	if firstOnPath != "" && !runsOurs && firstOnPath != foundOurLink {
		shadowedBy = firstOnPath
	}

	onPath := runsOurs

	folderAlreadyOnPath := false
	if installedPath != "" {
		instDir := strings.TrimRight(filepath.Clean(filepath.Dir(installedPath)), "/")
		for _, dir := range pathDirs {
			if strings.TrimRight(filepath.Clean(dir), "/") == instDir {
				folderAlreadyOnPath = true
				break
			}
		}
	}

	var pathSetup *agentproto.KongCLIPathSetup
	if !onPath && shadowedBy == "" && installedPath != "" && !folderAlreadyOnPath {
		if spec, ok := resolveKongCLIShellPathSetup(
			installedPath,
			home,
			os.Getenv("SHELL"),
			os.Getenv("XDG_CONFIG_HOME"),
			os.Getenv("ZDOTDIR"),
		); ok {
			pathSetup = &agentproto.KongCLIPathSetup{
				File:  spec.DisplayFile,
				Added: fileContainsExactTrimmedLine(spec.AbsFile, spec.Line),
			}
		}
	}

	st := agentproto.KongCLICommandState{
		Supported:     true,
		InstalledPath: installedPath,
		OnPath:        onPath,
		LauncherPath:  launcherPresent,
		ShadowedBy:    shadowedBy,
		PathSetup:     pathSetup,
	}
	s.reconcileKongCLIErrorLocked(&st)
	return st
}

func (s *Service) maybeBroadcastKongCLIState(st agentproto.KongCLICommandState) {
	if s.kongCLI.onStateChange == nil {
		return
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return
	}
	encoded := string(raw)
	s.kongCLI.mu.Lock()
	if s.kongCLI.lastBroadcast == encoded {
		s.kongCLI.mu.Unlock()
		return
	}
	s.kongCLI.lastBroadcast = encoded
	cb := s.kongCLI.onStateChange
	s.kongCLI.mu.Unlock()
	cb(st)
}

// KongCLIStatus inspects whether Kong's `kong` command is linked into the user's CLI bin directory and on PATH,
// self-healing stale or broken Kong-managed launchers and symlinks while leaving foreign `kong` binaries untouched.
func (s *Service) KongCLIStatus(ctx context.Context) agentproto.KongCLICommandState {
	if ctx == nil {
		ctx = context.Background()
	}
	s.kongCLI.mu.Lock()
	if runtime.GOOS == "windows" {
		s.kongCLI.mu.Unlock()
		return agentproto.KongCLICommandState{Supported: false}
	}
	bundled := s.resolveBundledKongExecutable()
	home := s.effectiveKongCLIHomeDir()
	launcher := s.kongCLILauncherPath()
	if bundled == "" || home == "" || launcher == "" {
		s.kongCLI.mu.Unlock()
		return agentproto.KongCLICommandState{Supported: false}
	}
	pathDirs := s.userVisiblePathEntries(ctx)
	healed := s.healKongCLILocked(bundled, home, launcher, pathDirs)
	st := s.computeKongCLIStateWithPathLocked(bundled, home, launcher, pathDirs)
	s.kongCLI.mu.Unlock()
	if healed {
		s.maybeBroadcastKongCLIState(st)
	}
	return st
}

// InstallKongCLI writes Kong's launcher shim and links `~/.local/bin/kong` (or `~/bin/kong`) without overwriting live foreign binaries.
func (s *Service) InstallKongCLI(ctx context.Context) (agentproto.KongCLICommandState, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.kongCLI.mu.Lock()
	s.clearKongCLIErrorLocked()
	if runtime.GOOS == "windows" {
		s.kongCLI.mu.Unlock()
		return agentproto.KongCLICommandState{Supported: false, ErrorKind: "cli_unsupported"}, newBinaryOpError("cli_unsupported", "The kong CLI installer is only supported on macOS and Linux.", nil)
	}
	bundled := s.resolveBundledKongExecutable()
	home := s.effectiveKongCLIHomeDir()
	if home == "" {
		s.kongCLI.mu.Unlock()
		return agentproto.KongCLICommandState{Supported: false, ErrorKind: "cli_unsupported"}, newBinaryOpError("cli_unsupported", "Kong CLI installation is disabled for isolated or test state directories.", nil)
	}
	if bundled == "" {
		s.kongCLI.mu.Unlock()
		return agentproto.KongCLICommandState{Supported: false, ErrorKind: "cli_unsupported"}, newBinaryOpError("cli_unsupported", "Kong CLI helper executable was not found in the app bundle.", nil)
	}
	launcher, err := s.ensureKongCLILauncher(bundled)
	if err != nil {
		s.setKongCLIErrorLocked("cli_launcher_failed", filepath.Dir(s.kongCLILauncherPath()), err.Error())
		st := s.computeKongCLIStateLocked(ctx)
		s.kongCLI.mu.Unlock()
		return st, err
	}

	pathDirs := s.userVisiblePathEntries(ctx)
	_ = s.healKongCLILocked(bundled, home, launcher, pathDirs)
	curBefore := s.computeKongCLIStateWithPathLocked(bundled, home, launcher, pathDirs)
	if curBefore.ShadowedBy != "" {
		detail := fmt.Sprintf("Another kong command at %s runs first in PATH. Remove it first, or run %s directly.", curBefore.ShadowedBy, launcher)
		s.setKongCLIErrorLocked("cli_shadowed", curBefore.ShadowedBy, detail)
		curBefore = s.computeKongCLIStateWithPathLocked(bundled, home, launcher, pathDirs)
		s.kongCLI.mu.Unlock()
		return curBefore, newBinaryOpError("cli_shadowed", detail, nil)
	}

	replaced := ""
	for _, dir := range s.kongCLIKnownDirs(home) {
		cand := filepath.Join(dir, "kong")
		if isOurKongCLIEntry(cand, launcher, s.stateDir, bundled) {
			replaced = cand
			break
		}
	}
	if replaced != "" && kongCLILinkLeadsTo(replaced, launcher) {
		st := s.computeKongCLIStateWithPathLocked(bundled, home, launcher, pathDirs)
		s.kongCLI.mu.Unlock()
		s.maybeBroadcastKongCLIState(st)
		return st, nil
	}

	onPathSet := make(map[string]bool, len(pathDirs))
	for _, d := range pathDirs {
		onPathSet[strings.TrimRight(filepath.Clean(d), "/")] = true
	}

	candidates := kongCLIUserCandidateDirs(home)
	var orderedDirs []string
	seen := make(map[string]bool)
	pushDir := func(d string) {
		clean := strings.TrimRight(filepath.Clean(d), "/")
		if clean != "" && !seen[clean] {
			seen[clean] = true
			orderedDirs = append(orderedDirs, clean)
		}
	}
	if replaced != "" {
		pushDir(filepath.Dir(replaced))
	}
	for _, c := range candidates {
		if onPathSet[strings.TrimRight(filepath.Clean(c), "/")] {
			pushDir(c)
		}
	}
	for _, c := range candidates {
		pushDir(c)
	}

	var occupiedPaths []string
	var firstWriteDir string
	var firstWriteErr error
	firstFailureKind := ""
	linked := false
	for _, dir := range orderedDirs {
		if err := os.MkdirAll(dir, 0755); err != nil {
			if firstWriteErr == nil {
				firstWriteDir = dir
				firstWriteErr = err
			}
			if firstFailureKind == "" {
				firstFailureKind = "cli_install_not_writable"
			}
			continue
		}
		link := filepath.Join(dir, "kong")
		if link == replaced || isDanglingSymlink(link) {
			if err := atomicReplaceSymlink(link, launcher); err != nil {
				if firstWriteErr == nil {
					firstWriteDir = dir
					firstWriteErr = err
				}
				if firstFailureKind == "" {
					firstFailureKind = "cli_install_not_writable"
				}
				continue
			}
			if replaced != "" && replaced != link {
				_ = os.Remove(replaced)
			}
			linked = true
			break
		}
		// Refuse to overwrite any live non-Kong file, directory, or symlink at link.
		if _, lerr := os.Lstat(link); lerr == nil {
			occupiedPaths = append(occupiedPaths, link)
			if firstFailureKind == "" {
				firstFailureKind = "cli_install_occupied"
			}
			continue
		}
		if err := os.Symlink(launcher, link); err != nil {
			if firstWriteErr == nil {
				firstWriteDir = dir
				firstWriteErr = err
			}
			if firstFailureKind == "" {
				firstFailureKind = "cli_install_not_writable"
			}
			continue
		}
		if replaced != "" && replaced != link {
			_ = os.Remove(replaced)
		}
		linked = true
		break
	}

	if !linked {
		var opErr *BinaryOpError
		switch {
		case len(occupiedPaths) > 0 && (firstWriteErr == nil || firstFailureKind == "cli_install_occupied"):
			joined := strings.Join(occupiedPaths, ", ")
			detail := fmt.Sprintf("Another kong file already exists at %s. Remove or rename it, or run %s directly.", joined, launcher)
			s.setKongCLIErrorLocked("cli_install_occupied", joined, detail)
			opErr = newBinaryOpError("cli_install_occupied", detail, nil)
		case firstWriteErr != nil:
			detail := fmt.Sprintf("Cannot write kong command to %s (%v). Run %s directly.", firstWriteDir, firstWriteErr, launcher)
			s.setKongCLIErrorLocked("cli_install_not_writable", firstWriteDir, detail)
			opErr = newBinaryOpError("cli_install_not_writable", detail, firstWriteErr)
		default:
			detail := fmt.Sprintf("Could not install the kong command. Run %s directly.", launcher)
			s.setKongCLIErrorLocked("cli_install_failed", "", detail)
			opErr = newBinaryOpError("cli_install_failed", detail, nil)
		}
		st := s.computeKongCLIStateWithPathLocked(bundled, home, launcher, pathDirs)
		s.kongCLI.mu.Unlock()
		return st, opErr
	}
	st := s.computeKongCLIStateWithPathLocked(bundled, home, launcher, pathDirs)
	s.kongCLI.mu.Unlock()
	s.maybeBroadcastKongCLIState(st)
	return st, nil
}

// UninstallKongCLI removes Kong's `kong` symlink from user bin directories while leaving foreign `kong` binaries untouched.
func (s *Service) UninstallKongCLI(ctx context.Context) (agentproto.KongCLICommandState, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.kongCLI.mu.Lock()
	s.clearKongCLIErrorLocked()
	if runtime.GOOS == "windows" {
		s.kongCLI.mu.Unlock()
		return agentproto.KongCLICommandState{Supported: false}, nil
	}
	bundled := s.resolveBundledKongExecutable()
	home := s.effectiveKongCLIHomeDir()
	launcher := s.kongCLILauncherPath()
	if home == "" || launcher == "" {
		s.kongCLI.mu.Unlock()
		return agentproto.KongCLICommandState{Supported: false}, nil
	}
	var removeErr error
	var failLink string
	for _, dir := range s.kongCLIKnownDirs(home) {
		link := filepath.Join(dir, "kong")
		if isOurKongCLIEntry(link, launcher, s.stateDir, bundled) {
			if err := os.Remove(link); err != nil && !os.IsNotExist(err) && removeErr == nil {
				failLink = link
				removeErr = newBinaryOpError("cli_remove_failed", fmt.Sprintf("Could not remove %s: %v", link, err), err)
			}
		}
	}
	if removeErr != nil {
		s.setKongCLIErrorLocked("cli_remove_failed", failLink, removeErr.Error())
	}
	st := s.computeKongCLIStateLocked(ctx)
	s.kongCLI.mu.Unlock()
	if removeErr != nil {
		return st, removeErr
	}
	s.maybeBroadcastKongCLIState(st)
	return st, nil
}

// AddKongCLIToPath idempotently appends the installed `kong` folder to the user's shell startup file (`~/.zshrc`, `~/.bashrc`, or `config.fish`).
func (s *Service) AddKongCLIToPath(ctx context.Context) (agentproto.KongCLICommandState, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.kongCLI.mu.Lock()
	s.clearKongCLIErrorLocked()
	if runtime.GOOS == "windows" {
		s.kongCLI.mu.Unlock()
		return agentproto.KongCLICommandState{Supported: false, ErrorKind: "cli_unsupported"}, newBinaryOpError("cli_unsupported", "The kong CLI installer is only supported on macOS and Linux.", nil)
	}
	bundled := s.resolveBundledKongExecutable()
	home := s.effectiveKongCLIHomeDir()
	launcher := s.kongCLILauncherPath()
	if home == "" {
		s.kongCLI.mu.Unlock()
		return agentproto.KongCLICommandState{Supported: false, ErrorKind: "cli_unsupported"}, newBinaryOpError("cli_unsupported", "Kong CLI installation is disabled for isolated or test state directories.", nil)
	}
	if bundled != "" && launcher != "" {
		pathDirs := s.userVisiblePathEntries(ctx)
		_ = s.healKongCLILocked(bundled, home, launcher, pathDirs)
	}
	cur := s.computeKongCLIStateLocked(ctx)
	if cur.InstalledPath == "" {
		detail := "Install the kong command first."
		s.setKongCLIErrorLocked("cli_not_installed", "", detail)
		cur = s.computeKongCLIStateLocked(ctx)
		s.kongCLI.mu.Unlock()
		return cur, newBinaryOpError("cli_not_installed", detail, nil)
	}
	if cur.ShadowedBy != "" {
		detail := fmt.Sprintf("Another kong command at %s runs first in PATH.", cur.ShadowedBy)
		s.setKongCLIErrorLocked("cli_shadowed", cur.ShadowedBy, detail)
		cur = s.computeKongCLIStateLocked(ctx)
		s.kongCLI.mu.Unlock()
		return cur, newBinaryOpError("cli_shadowed", detail, nil)
	}
	spec, ok := resolveKongCLIShellPathSetup(
		cur.InstalledPath,
		home,
		os.Getenv("SHELL"),
		os.Getenv("XDG_CONFIG_HOME"),
		os.Getenv("ZDOTDIR"),
	)
	if !ok {
		detail := "Kong cannot automatically edit PATH for the current login shell."
		s.setKongCLIErrorLocked("cli_path_unsupported", "", detail)
		cur = s.computeKongCLIStateLocked(ctx)
		s.kongCLI.mu.Unlock()
		return cur, newBinaryOpError("cli_path_unsupported", detail, nil)
	}
	if !cur.OnPath && !fileContainsExactTrimmedLine(spec.AbsFile, spec.Line) {
		if err := os.MkdirAll(filepath.Dir(spec.AbsFile), 0755); err != nil {
			detail := fmt.Sprintf("Could not create %s: %v", filepath.Dir(spec.AbsFile), err)
			s.setKongCLIErrorLocked("cli_path_failed", spec.DisplayFile, detail)
			cur = s.computeKongCLIStateLocked(ctx)
			s.kongCLI.mu.Unlock()
			return cur, newBinaryOpError("cli_path_failed", detail, err)
		}
		f, err := os.OpenFile(spec.AbsFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
		if err != nil {
			detail := fmt.Sprintf("Could not update %s: %v", spec.DisplayFile, err)
			s.setKongCLIErrorLocked("cli_path_failed", spec.DisplayFile, detail)
			cur = s.computeKongCLIStateLocked(ctx)
			s.kongCLI.mu.Unlock()
			return cur, newBinaryOpError("cli_path_failed", detail, err)
		}
		_, wErr := f.WriteString("\n# Added by Kong\n" + spec.Line + "\n")
		cErr := f.Close()
		if wErr != nil || cErr != nil {
			errOut := wErr
			if errOut == nil {
				errOut = cErr
			}
			detail := fmt.Sprintf("Could not update %s: %v", spec.DisplayFile, errOut)
			s.setKongCLIErrorLocked("cli_path_failed", spec.DisplayFile, detail)
			cur = s.computeKongCLIStateLocked(ctx)
			s.kongCLI.mu.Unlock()
			return cur, newBinaryOpError("cli_path_failed", detail, errOut)
		}
	}
	st := s.computeKongCLIStateLocked(ctx)
	s.kongCLI.mu.Unlock()
	s.maybeBroadcastKongCLIState(st)
	return st, nil
}
