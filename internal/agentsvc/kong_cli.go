//go:build !ios && !android

package agentsvc

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

const kongCLIShimMarker = "Written by Kong: runs the bundled kong CLI."

var safeShellPathPattern = regexp.MustCompile(`^[\w./-]+$`)

func shellSingleQuote(word string) string {
	return "'" + strings.ReplaceAll(word, "'", `'"'"'`) + "'"
}

func (s *Service) effectiveKongCLIHomeDir() string {
	if s.kongCLIHomeDir != "" {
		return s.kongCLIHomeDir
	}
	if envHome := strings.TrimSpace(os.Getenv("KONG_CLI_INSTALL_HOME")); envHome != "" {
		return envHome
	}
	home, _ := os.UserHomeDir()
	return strings.TrimSpace(home)
}

func (s *Service) resolveBundledKongExecutable() string {
	if s.kongCLIBundledExe != "" {
		if isExecutableRegularFile(s.kongCLIBundledExe) {
			return s.kongCLIBundledExe
		}
		return ""
	}
	if envBin := strings.TrimSpace(os.Getenv("KONG_CLI_TARGET_BIN")); envBin != "" {
		if isExecutableRegularFile(envBin) {
			return envBin
		}
		return ""
	}
	if s.purePATHOnly {
		return ""
	}
	if exe, err := os.Executable(); err == nil && exe != "" {
		realExe := exe
		if r, rErr := filepath.EvalSymlinks(exe); rErr == nil {
			realExe = r
		}
		for _, cand := range []string{
			filepath.Join(filepath.Dir(filepath.Dir(realExe)), "Helpers", "kong"),
			filepath.Join(filepath.Dir(filepath.Dir(exe)), "Helpers", "kong"),
		} {
			if isExecutableRegularFile(cand) {
				return cand
			}
		}
		if strings.EqualFold(filepath.Base(realExe), "kong") && isExecutableRegularFile(realExe) {
			// When running from <stateDir>/server/bin/kong on macOS, prefer /Applications/Kong.app/Contents/Helpers/kong if installed.
			if runtime.GOOS == "darwin" && isExecutableRegularFile("/Applications/Kong.app/Contents/Helpers/kong") {
				return "/Applications/Kong.app/Contents/Helpers/kong"
			}
			return realExe
		}
	}
	if runtime.GOOS == "darwin" && isExecutableRegularFile("/Applications/Kong.app/Contents/Helpers/kong") {
		return "/Applications/Kong.app/Contents/Helpers/kong"
	}
	if s.stateDir != "" {
		staged := filepath.Join(s.stateDir, "server", "bin", "kong")
		if isExecutableRegularFile(staged) {
			return staged
		}
	}
	return ""
}

func (s *Service) kongCLILauncherPath() string {
	if strings.TrimSpace(s.stateDir) == "" {
		return ""
	}
	name := "kong"
	if runtime.GOOS == "windows" {
		name = "kong.cmd"
	}
	return filepath.Join(s.stateDir, "bin", name)
}

func renderKongCLILauncherShim(bundledTarget, stateDir string) string {
	fallback := ""
	if stateDir != "" {
		fallback = filepath.Join(stateDir, "server", "bin", "kong")
	}
	if runtime.GOOS == "windows" {
		return strings.Join([]string{
			"@echo off",
			"rem " + kongCLIShimMarker,
			fmt.Sprintf(`if exist "%s" ("%s" %%* & exit /b %%ERRORLEVEL%%)`, bundledTarget, bundledTarget),
			"echo Kong has moved or been removed. Open Kong once to update this command. 1>&2",
			"exit /b 127",
			"",
		}, "\r\n")
	}
	lines := []string{
		"#!/bin/sh",
		"# " + kongCLIShimMarker,
		"primary=" + shellSingleQuote(bundledTarget),
		`if [ -x "$primary" ]; then`,
		`  exec "$primary" "$@"`,
		"fi",
	}
	if fallback != "" && fallback != bundledTarget {
		lines = append(lines,
			"fallback="+shellSingleQuote(fallback),
			`if [ -x "$fallback" ]; then`,
			`  exec "$fallback" "$@"`,
			"fi",
		)
	}
	lines = append(lines,
		`echo "Kong has moved or been removed. Open Kong once to update this command." >&2`,
		"exit 127",
		"",
	)
	return strings.Join(lines, "\n")
}

func (s *Service) ensureKongCLILauncher(bundledTarget string) (string, error) {
	launcher := s.kongCLILauncherPath()
	if launcher == "" {
		return "", newBinaryOpError("cli_unsupported", "Kong state directory is not configured.", nil)
	}
	if err := os.MkdirAll(filepath.Dir(launcher), 0755); err != nil {
		return "", newBinaryOpError("cli_launcher_failed", fmt.Sprintf("Could not create %s: %v", filepath.Dir(launcher), err), err)
	}
	content := []byte(renderKongCLILauncherShim(bundledTarget, s.stateDir))
	if existing, err := os.ReadFile(launcher); err == nil && string(existing) == string(content) {
		_ = os.Chmod(launcher, 0755)
		return launcher, nil
	}
	tmp, err := os.CreateTemp(filepath.Dir(launcher), ".kong-cli-shim-*")
	if err != nil {
		return "", newBinaryOpError("cli_launcher_failed", fmt.Sprintf("Could not stage launcher at %s: %v", launcher, err), err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(content); err != nil {
		_ = tmp.Close()
		return "", newBinaryOpError("cli_launcher_failed", err.Error(), err)
	}
	if err := tmp.Chmod(0755); err != nil {
		_ = tmp.Close()
		return "", newBinaryOpError("cli_launcher_failed", err.Error(), err)
	}
	if err := tmp.Close(); err != nil {
		return "", newBinaryOpError("cli_launcher_failed", err.Error(), err)
	}
	if err := os.Rename(tmpName, launcher); err != nil {
		return "", newBinaryOpError("cli_launcher_failed", err.Error(), err)
	}
	return launcher, nil
}

func kongCLIUserCandidateDirs(home string) []string {
	if home == "" {
		return nil
	}
	return []string{
		filepath.Join(home, ".local", "bin"),
		filepath.Join(home, "bin"),
	}
}

func kongCLIKnownDirs(home string) []string {
	dirs := kongCLIUserCandidateDirs(home)
	if runtime.GOOS == "darwin" {
		dirs = append(dirs, "/opt/homebrew/bin", "/usr/local/bin")
	}
	return dirs
}

func isOurKongCLILink(linkPath string) bool {
	if _, err := os.Readlink(linkPath); err != nil {
		return false
	}
	info, err := os.Stat(linkPath)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 16384 {
		return false
	}
	data, err := os.ReadFile(linkPath)
	if err != nil {
		return false
	}
	return strings.Contains(string(data), kongCLIShimMarker)
}

func runsOurKongCLILauncher(candidate, launcher string) bool {
	if candidate == "" || launcher == "" {
		return false
	}
	realCand, err1 := filepath.EvalSymlinks(candidate)
	realLaunch, err2 := filepath.EvalSymlinks(launcher)
	if err1 != nil || err2 != nil || filepath.Clean(realCand) != filepath.Clean(realLaunch) {
		return false
	}
	info, err := os.Stat(candidate)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 16384 {
		return false
	}
	data, err := os.ReadFile(candidate)
	if err != nil {
		return false
	}
	return strings.Contains(string(data), kongCLIShimMarker)
}

func kongCLILinkLeadsTo(linkPath, launcher string) bool {
	target, err := os.Readlink(linkPath)
	if err != nil {
		return false
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(linkPath), target)
	}
	if filepath.Clean(target) == filepath.Clean(launcher) {
		return true
	}
	realTarget, err1 := filepath.EvalSymlinks(target)
	realLaunch, err2 := filepath.EvalSymlinks(launcher)
	return err1 == nil && err2 == nil && filepath.Clean(realTarget) == filepath.Clean(realLaunch)
}

type shellPathSetupSpec struct {
	DisplayFile string
	AbsFile     string
	Line        string
}

func resolveKongCLIShellPathSetup(installedLink, home, shellEnv, configHome, zdotdir string) (shellPathSetupSpec, bool) {
	if runtime.GOOS == "windows" || installedLink == "" || home == "" {
		return shellPathSetupSpec{}, false
	}
	dir := filepath.Clean(filepath.Dir(installedLink))
	if !strings.HasPrefix(dir, "/") {
		return shellPathSetupSpec{}, false
	}
	cleanHome := strings.TrimRight(filepath.Clean(home), "/")
	underHome := strings.HasPrefix(dir, cleanHome+"/")
	rest := dir
	if underHome {
		rest = dir[len(cleanHome):]
	}
	if !safeShellPathPattern.MatchString(rest) {
		return shellPathSetupSpec{}, false
	}
	dirExpr := rest
	if underHome {
		dirExpr = "$HOME" + rest
	}

	shellName := filepath.Base(strings.TrimSpace(shellEnv))
	if shellName == "" || shellName == "." || shellName == "/" {
		if runtime.GOOS == "darwin" {
			shellName = "zsh"
		} else {
			shellName = "bash"
		}
	}

	readSafeDir := func(val, fallbackDisplay string) (display, abs string, ok bool) {
		trimmed := strings.TrimSpace(val)
		if trimmed == "" {
			if strings.HasPrefix(fallbackDisplay, "~/") {
				return fallbackDisplay, filepath.Join(cleanHome, fallbackDisplay[2:]), true
			}
			if fallbackDisplay == "~" {
				return "~", cleanHome, true
			}
			return fallbackDisplay, fallbackDisplay, true
		}
		if !strings.HasPrefix(trimmed, "/") || !safeShellPathPattern.MatchString(trimmed) {
			return "", "", false
		}
		disp := trimmed
		if strings.HasPrefix(trimmed, cleanHome+"/") {
			disp = "~" + trimmed[len(cleanHome):]
		}
		return disp, trimmed, true
	}

	switch shellName {
	case "fish":
		dispBase, absBase, ok := readSafeDir(configHome, "~/.config")
		if !ok {
			return shellPathSetupSpec{}, false
		}
		return shellPathSetupSpec{
			DisplayFile: dispBase + "/fish/config.fish",
			AbsFile:     filepath.Join(absBase, "fish", "config.fish"),
			Line:        "fish_add_path --append --path " + dirExpr,
		}, true
	case "zsh":
		dispBase, absBase, ok := readSafeDir(zdotdir, "~")
		if !ok {
			return shellPathSetupSpec{}, false
		}
		return shellPathSetupSpec{
			DisplayFile: dispBase + "/.zshrc",
			AbsFile:     filepath.Join(absBase, ".zshrc"),
			Line:        fmt.Sprintf(`export PATH="$PATH:%s"`, dirExpr),
		}, true
	case "bash":
		if runtime.GOOS == "darwin" {
			return shellPathSetupSpec{}, false
		}
		return shellPathSetupSpec{
			DisplayFile: "~/.bashrc",
			AbsFile:     filepath.Join(cleanHome, ".bashrc"),
			Line:        fmt.Sprintf(`export PATH="$PATH:%s"`, dirExpr),
		}, true
	default:
		return shellPathSetupSpec{}, false
	}
}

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
	if s.purePATHOnly {
		return splitPathList(os.Getenv("PATH"))
	}
	var raw string
	s.shellProbeMu.Lock()
	probed := s.shellProbed
	cached := s.shellProbedPath
	s.shellProbeMu.Unlock()
	if probed && cached != "" {
		raw = cached + string(os.PathListSeparator) + os.Getenv("PATH")
	} else if os.Getenv("KONG_SKIP_SHELL_PROBE") != "1" && (!strings.EqualFold(os.Getenv("CI"), "true") || os.Getenv("KONG_FORCE_SHELL_PROBE") == "1") {
		sh := os.Getenv("SHELL")
		if sh == "" {
			sh = "/bin/zsh"
		}
		res := probeShellPath(ctx, sh)
		s.shellProbeMu.Lock()
		s.shellProbed = true
		s.shellProbedPath = res
		s.shellProbeMu.Unlock()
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

func (s *Service) computeKongCLIStateLocked(ctx context.Context) KongCLICommandState {
	if runtime.GOOS == "windows" {
		return KongCLICommandState{Supported: false}
	}
	bundled := s.resolveBundledKongExecutable()
	home := s.effectiveKongCLIHomeDir()
	launcher := s.kongCLILauncherPath()
	if bundled == "" || home == "" || launcher == "" {
		return KongCLICommandState{Supported: false}
	}

	launcherPresent := ""
	if isExecutableRegularFile(launcher) {
		launcherPresent = launcher
	}

	foundOurLink := ""
	for _, dir := range kongCLIKnownDirs(home) {
		cand := filepath.Join(dir, "kong")
		if isOurKongCLILink(cand) {
			foundOurLink = cand
			break
		}
	}

	installedPath := ""
	if foundOurLink != "" && kongCLILinkLeadsTo(foundOurLink, launcher) {
		installedPath = foundOurLink
	}

	pathDirs := s.userVisiblePathEntries(ctx)
	firstOnPath := ""
	for _, dir := range pathDirs {
		cand := filepath.Join(dir, "kong")
		if isExecutableRegularFile(cand) {
			firstOnPath = cand
			break
		}
	}

	shadowedBy := ""
	if firstOnPath != "" && !runsOurKongCLILauncher(firstOnPath, launcher) && firstOnPath != foundOurLink {
		shadowedBy = firstOnPath
	}

	onPath := firstOnPath != "" && runsOurKongCLILauncher(firstOnPath, launcher)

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

	var pathSetup *KongCLIPathSetup
	if !onPath && shadowedBy == "" && installedPath != "" && !folderAlreadyOnPath {
		if spec, ok := resolveKongCLIShellPathSetup(
			installedPath,
			home,
			os.Getenv("SHELL"),
			os.Getenv("XDG_CONFIG_HOME"),
			os.Getenv("ZDOTDIR"),
		); ok {
			pathSetup = &KongCLIPathSetup{
				File:  spec.DisplayFile,
				Added: fileContainsExactTrimmedLine(spec.AbsFile, spec.Line),
			}
		}
	}

	return KongCLICommandState{
		Supported:     true,
		InstalledPath: installedPath,
		OnPath:        onPath,
		LauncherPath:  launcherPresent,
		ShadowedBy:    shadowedBy,
		PathSetup:     pathSetup,
	}
}

func (s *Service) maybeBroadcastKongCLIState(st KongCLICommandState) {
	if s.onKongCLIStateChange == nil {
		return
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return
	}
	encoded := string(raw)
	s.kongCLIMu.Lock()
	if s.kongCLILastBroadcast == encoded {
		s.kongCLIMu.Unlock()
		return
	}
	s.kongCLILastBroadcast = encoded
	cb := s.onKongCLIStateChange
	s.kongCLIMu.Unlock()
	cb(st)
}

// KongCLIStatus inspects whether Kong's `kong` command is linked into the user's CLI bin directory and on PATH.
func (s *Service) KongCLIStatus(ctx context.Context) KongCLICommandState {
	if ctx == nil {
		ctx = context.Background()
	}
	s.kongCLIMu.Lock()
	st := s.computeKongCLIStateLocked(ctx)
	s.kongCLIMu.Unlock()
	return st
}

// InstallKongCLI writes Kong's launcher shim and links `~/.local/bin/kong` (or `~/bin/kong`) without overwriting foreign binaries.
func (s *Service) InstallKongCLI(ctx context.Context) (KongCLICommandState, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.kongCLIMu.Lock()
	if runtime.GOOS == "windows" {
		s.kongCLIMu.Unlock()
		return KongCLICommandState{Supported: false}, newBinaryOpError("cli_unsupported", "The kong CLI installer is only supported on macOS and Linux.", nil)
	}
	bundled := s.resolveBundledKongExecutable()
	home := s.effectiveKongCLIHomeDir()
	if bundled == "" || home == "" {
		s.kongCLIMu.Unlock()
		return KongCLICommandState{Supported: false}, newBinaryOpError("cli_unsupported", "Kong CLI helper executable was not found in the app bundle.", nil)
	}
	launcher, err := s.ensureKongCLILauncher(bundled)
	if err != nil {
		st := s.computeKongCLIStateLocked(ctx)
		s.kongCLIMu.Unlock()
		return st, err
	}

	curBefore := s.computeKongCLIStateLocked(ctx)
	if curBefore.ShadowedBy != "" {
		s.kongCLIMu.Unlock()
		return curBefore, newBinaryOpError("cli_shadowed", fmt.Sprintf("Another kong command at %s runs first in PATH. Remove it first, or run %s directly.", curBefore.ShadowedBy, launcher), nil)
	}

	replaced := ""
	for _, dir := range kongCLIKnownDirs(home) {
		cand := filepath.Join(dir, "kong")
		if isOurKongCLILink(cand) {
			replaced = cand
			break
		}
	}
	if replaced != "" && kongCLILinkLeadsTo(replaced, launcher) {
		st := s.computeKongCLIStateLocked(ctx)
		s.kongCLIMu.Unlock()
		s.maybeBroadcastKongCLIState(st)
		return st, nil
	}

	pathDirs := s.userVisiblePathEntries(ctx)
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

	linked := false
	for _, dir := range orderedDirs {
		if err := os.MkdirAll(dir, 0755); err != nil {
			continue
		}
		link := filepath.Join(dir, "kong")
		if link == replaced {
			var rnd [4]byte
			_, _ = rand.Read(rnd[:])
			staging := fmt.Sprintf("%s.%s.tmp", link, hex.EncodeToString(rnd[:]))
			if err := os.Symlink(launcher, staging); err != nil {
				continue
			}
			if err := os.Rename(staging, link); err != nil {
				_ = os.Remove(staging)
				continue
			}
			linked = true
			break
		}
		// Refuse to overwrite any non-Kong file or symlink at link.
		if _, lerr := os.Lstat(link); lerr == nil {
			continue
		}
		if err := os.Symlink(launcher, link); err != nil {
			continue
		}
		if replaced != "" && replaced != link {
			_ = os.Remove(replaced)
		}
		linked = true
		break
	}

	st := s.computeKongCLIStateLocked(ctx)
	s.kongCLIMu.Unlock()
	if !linked {
		return st, newBinaryOpError("cli_install_occupied", fmt.Sprintf("Another kong command already exists in ~/.local/bin and ~/bin, or neither folder is writable. Run %s directly.", launcher), nil)
	}
	s.maybeBroadcastKongCLIState(st)
	return st, nil
}

// UninstallKongCLI removes Kong's `kong` symlink from user bin directories while leaving foreign `kong` binaries untouched.
func (s *Service) UninstallKongCLI(ctx context.Context) (KongCLICommandState, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.kongCLIMu.Lock()
	home := s.effectiveKongCLIHomeDir()
	var removeErr error
	for _, dir := range kongCLIKnownDirs(home) {
		link := filepath.Join(dir, "kong")
		if isOurKongCLILink(link) {
			if err := os.Remove(link); err != nil && !os.IsNotExist(err) && removeErr == nil {
				removeErr = newBinaryOpError("cli_remove_failed", fmt.Sprintf("Could not remove %s: %v", link, err), err)
			}
		}
	}
	st := s.computeKongCLIStateLocked(ctx)
	s.kongCLIMu.Unlock()
	if removeErr != nil {
		return st, removeErr
	}
	s.maybeBroadcastKongCLIState(st)
	return st, nil
}

// AddKongCLIToPath idempotently appends the installed `kong` folder to the user's shell startup file (`~/.zshrc`, `~/.bashrc`, or `config.fish`).
func (s *Service) AddKongCLIToPath(ctx context.Context) (KongCLICommandState, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.kongCLIMu.Lock()
	cur := s.computeKongCLIStateLocked(ctx)
	if cur.InstalledPath == "" {
		s.kongCLIMu.Unlock()
		return cur, newBinaryOpError("cli_not_installed", "Install the kong command first.", nil)
	}
	if cur.ShadowedBy != "" {
		s.kongCLIMu.Unlock()
		return cur, newBinaryOpError("cli_shadowed", fmt.Sprintf("Another kong command at %s runs first in PATH.", cur.ShadowedBy), nil)
	}
	home := s.effectiveKongCLIHomeDir()
	spec, ok := resolveKongCLIShellPathSetup(
		cur.InstalledPath,
		home,
		os.Getenv("SHELL"),
		os.Getenv("XDG_CONFIG_HOME"),
		os.Getenv("ZDOTDIR"),
	)
	if !ok {
		s.kongCLIMu.Unlock()
		return cur, newBinaryOpError("cli_path_unsupported", "Kong cannot automatically edit PATH for the current login shell.", nil)
	}
	if !cur.OnPath && !fileContainsExactTrimmedLine(spec.AbsFile, spec.Line) {
		if err := os.MkdirAll(filepath.Dir(spec.AbsFile), 0755); err != nil {
			s.kongCLIMu.Unlock()
			return cur, newBinaryOpError("cli_path_failed", fmt.Sprintf("Could not create %s: %v", filepath.Dir(spec.AbsFile), err), err)
		}
		f, err := os.OpenFile(spec.AbsFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
		if err != nil {
			s.kongCLIMu.Unlock()
			return cur, newBinaryOpError("cli_path_failed", fmt.Sprintf("Could not update %s: %v", spec.DisplayFile, err), err)
		}
		_, wErr := f.WriteString("\n# Added by Kong\n" + spec.Line + "\n")
		cErr := f.Close()
		if wErr != nil || cErr != nil {
			errOut := wErr
			if errOut == nil {
				errOut = cErr
			}
			s.kongCLIMu.Unlock()
			return cur, newBinaryOpError("cli_path_failed", fmt.Sprintf("Could not update %s: %v", spec.DisplayFile, errOut), errOut)
		}
	}
	st := s.computeKongCLIStateLocked(ctx)
	s.kongCLIMu.Unlock()
	s.maybeBroadcastKongCLIState(st)
	return st, nil
}
