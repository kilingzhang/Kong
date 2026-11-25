//go:build !ios && !android

package agentsvc

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

const (
	kongCLIShimMarker = "Written by Kong: runs the bundled kong CLI."
)

var safeShellPathPattern = regexp.MustCompile(`^[\w./-]+$`)

func shellSingleQuote(word string) string {
	return "'" + strings.ReplaceAll(word, "'", `'"'"'`) + "'"
}

func isKongCLITestProcess() bool {
	if flag.Lookup("test.v") != nil {
		return true
	}
	if len(os.Args) == 0 {
		return false
	}
	base := filepath.Base(os.Args[0])
	return strings.HasSuffix(base, ".test") || strings.HasSuffix(base, ".test.exe")
}

func productionKongStateDir() string {
	base, err := os.UserConfigDir()
	if err != nil || strings.TrimSpace(base) == "" {
		return ""
	}
	return filepath.Join(base, "Kong")
}

func sameKongStateDir(a, b string) bool {
	ta := strings.TrimSpace(a)
	tb := strings.TrimSpace(b)
	if ta == "" || tb == "" {
		return false
	}
	ca := filepath.Clean(ta)
	cb := filepath.Clean(tb)
	if ca == cb {
		return true
	}
	sa, errA := os.Stat(ca)
	sb, errB := os.Stat(cb)
	if errA == nil && errB == nil {
		return os.SameFile(sa, sb)
	}
	return evalPathPrefix(ca) == evalPathPrefix(cb)
}

func allowsDefaultKongCLIHomeDirFor(testProcess, automationActive bool, stateDir, prodStateDir string) bool {
	if testProcess || automationActive {
		return false
	}
	if strings.TrimSpace(stateDir) == "" || strings.TrimSpace(prodStateDir) == "" {
		return false
	}
	return sameKongStateDir(stateDir, prodStateDir)
}

func (s *Service) hasExplicitKongCLIHomeDir() bool {
	return s.kongCLIHomeDir != "" || strings.TrimSpace(os.Getenv("KONG_CLI_INSTALL_HOME")) != ""
}

func (s *Service) allowsDefaultKongCLIHomeDir() bool {
	return allowsDefaultKongCLIHomeDirFor(
		isKongCLITestProcess(),
		strings.TrimSpace(os.Getenv("MYGO_AUTOMATION")) != "",
		s.stateDir,
		productionKongStateDir(),
	)
}

func (s *Service) effectiveKongCLIHomeDir() string {
	if s.kongCLIHomeDir != "" {
		return s.kongCLIHomeDir
	}
	if envHome := strings.TrimSpace(os.Getenv("KONG_CLI_INSTALL_HOME")); envHome != "" {
		return envHome
	}
	if !s.allowsDefaultKongCLIHomeDir() {
		return ""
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
		if (strings.EqualFold(filepath.Base(realExe), "kong") || (runtime.GOOS == "windows" && strings.EqualFold(filepath.Base(realExe), "kong.exe"))) && isExecutableRegularFile(realExe) {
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
		binName := "kong"
		if runtime.GOOS == "windows" {
			binName = "kong.exe"
		}
		staged := filepath.Join(s.stateDir, "server", "bin", binName)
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
	launcher, _, err := s.ensureKongCLILauncherWithChanged(bundledTarget)
	return launcher, err
}

func (s *Service) ensureKongCLILauncherWithChanged(bundledTarget string) (string, bool, error) {
	launcher := s.kongCLILauncherPath()
	if launcher == "" {
		return "", false, newBinaryOpError("cli_unsupported", "Kong state directory is not configured.", nil)
	}
	if err := os.MkdirAll(filepath.Dir(launcher), 0755); err != nil {
		return "", false, newBinaryOpError("cli_launcher_failed", fmt.Sprintf("Could not create %s: %v", filepath.Dir(launcher), err), err)
	}
	content := []byte(renderKongCLILauncherShim(bundledTarget, s.stateDir))
	if info, err := os.Lstat(launcher); err == nil && info.Mode().IsRegular() {
		if existing, rErr := os.ReadFile(launcher); rErr == nil && string(existing) == string(content) {
			if runtime.GOOS != "windows" && info.Mode().Perm() != 0755 {
				_ = os.Chmod(launcher, 0755)
				return launcher, true, nil
			}
			return launcher, false, nil
		}
	}
	tmp, err := os.CreateTemp(filepath.Dir(launcher), ".kong-cli-shim-*")
	if err != nil {
		return "", false, newBinaryOpError("cli_launcher_failed", fmt.Sprintf("Could not stage launcher at %s: %v", launcher, err), err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(content); err != nil {
		_ = tmp.Close()
		return "", false, newBinaryOpError("cli_launcher_failed", err.Error(), err)
	}
	if err := tmp.Chmod(0755); err != nil {
		_ = tmp.Close()
		return "", false, newBinaryOpError("cli_launcher_failed", err.Error(), err)
	}
	if err := tmp.Close(); err != nil {
		return "", false, newBinaryOpError("cli_launcher_failed", err.Error(), err)
	}
	if err := os.Rename(tmpName, launcher); err != nil {
		return "", false, newBinaryOpError("cli_launcher_failed", err.Error(), err)
	}
	return launcher, true, nil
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

func (s *Service) kongCLIKnownDirs(home string) []string {
	if home == "" {
		return nil
	}
	dirs := kongCLIUserCandidateDirs(home)
	// Only inspect global macOS bin folders when managing the real host home.
	// Explicit KongCLIHomeDir / KONG_CLI_INSTALL_HOME overrides must stay
	// strictly inside home so tests and sandboxes never touch /opt/homebrew/bin
	// or /usr/local/bin.
	if runtime.GOOS == "darwin" && !s.hasExplicitKongCLIHomeDir() {
		dirs = append(dirs, "/opt/homebrew/bin", "/usr/local/bin")
	}
	return dirs
}

func hasKongCLIShimMarker(data []byte) bool {
	return strings.Contains(string(data), kongCLIShimMarker)
}

func evalPathPrefix(p string) string {
	clean := filepath.Clean(p)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		return filepath.Clean(resolved)
	}
	var tail []string
	cur := clean
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return clean
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, tail[i])
			}
			return filepath.Clean(resolved)
		}
	}
}

func samePathOrReal(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	return evalPathPrefix(a) == evalPathPrefix(b)
}

func pathInsideDirOrReal(candidate, dir string) bool {
	if candidate == "" || dir == "" {
		return false
	}
	if isPathInsideDir(candidate, dir) {
		return true
	}
	return isPathInsideDir(evalPathPrefix(candidate), evalPathPrefix(dir))
}

func isKongStateExecutablePath(candidate, stateDir string) bool {
	if candidate == "" || stateDir == "" {
		return false
	}
	for _, sub := range []string{"bin", "server", "servers"} {
		if pathInsideDirOrReal(candidate, filepath.Join(stateDir, sub)) {
			return true
		}
	}
	return false
}

func fileHasKongCLIShimMarker(path string) bool {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 16384 {
		return false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	return hasKongCLIShimMarker(data)
}

func isOurKongCLIEntry(entryPath, launcher, stateDir, bundled string) bool {
	linfo, err := os.Lstat(entryPath)
	if err != nil {
		return false
	}
	if linfo.Mode()&os.ModeSymlink != 0 {
		if kongCLILinkLeadsTo(entryPath, launcher) {
			return true
		}
		if target, rErr := os.Readlink(entryPath); rErr == nil {
			if !filepath.IsAbs(target) {
				target = filepath.Join(filepath.Dir(entryPath), target)
			}
			if isKongStateExecutablePath(target, stateDir) || samePathOrReal(target, bundled) {
				return true
			}
		}
		return fileHasKongCLIShimMarker(entryPath)
	}
	if linfo.Mode().IsRegular() && linfo.Size() <= 16384 {
		data, rErr := os.ReadFile(entryPath)
		return rErr == nil && hasKongCLIShimMarker(data)
	}
	return false
}

func runsOurKongCLILauncher(candidate, launcher, stateDir, bundled string) bool {
	if candidate == "" || launcher == "" || !isExecutableRegularFile(candidate) {
		return false
	}
	if samePathOrReal(candidate, launcher) || samePathOrReal(candidate, bundled) || isKongStateExecutablePath(candidate, stateDir) {
		return true
	}
	return fileHasKongCLIShimMarker(candidate)
}

func kongCLILinkLeadsTo(linkPath, launcher string) bool {
	target, err := os.Readlink(linkPath)
	if err != nil {
		return false
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(linkPath), target)
	}
	return samePathOrReal(target, launcher)
}

func isDanglingSymlink(path string) bool {
	linfo, err := os.Lstat(path)
	if err != nil || linfo.Mode()&os.ModeSymlink == 0 {
		return false
	}
	_, statErr := os.Stat(path)
	return os.IsNotExist(statErr)
}

func (s *Service) setKongCLIErrorLocked(kind, path, detail string) {
	s.kongCLIErrKind = strings.TrimSpace(kind)
	s.kongCLIErrPath = strings.TrimSpace(path)
	s.kongCLIErrDetail = strings.TrimSpace(detail)
}

func (s *Service) clearKongCLIErrorLocked() {
	s.kongCLIErrKind = ""
	s.kongCLIErrPath = ""
	s.kongCLIErrDetail = ""
}

func (s *Service) reconcileKongCLIErrorLocked(st *KongCLICommandState) {
	if st == nil || s.kongCLIErrKind == "" {
		return
	}
	switch s.kongCLIErrKind {
	case "cli_install_occupied", "cli_install_not_writable", "cli_install_failed", "cli_launcher_failed":
		if st.InstalledPath != "" {
			s.clearKongCLIErrorLocked()
		}
	case "cli_shadowed":
		if st.ShadowedBy == "" {
			s.clearKongCLIErrorLocked()
		}
	case "cli_not_installed":
		if st.InstalledPath != "" {
			s.clearKongCLIErrorLocked()
		}
	case "cli_remove_failed":
		if st.InstalledPath == "" {
			s.clearKongCLIErrorLocked()
		}
	case "cli_path_unsupported", "cli_path_failed":
		if st.OnPath || (st.PathSetup != nil && st.PathSetup.Added) {
			s.clearKongCLIErrorLocked()
		}
	}
	st.ErrorKind = s.kongCLIErrKind
	st.ErrorPath = s.kongCLIErrPath
	st.ErrorDetail = s.kongCLIErrDetail
}

func atomicReplaceSymlink(linkPath, target string) error {
	var rnd [4]byte
	_, _ = rand.Read(rnd[:])
	staging := fmt.Sprintf("%s.%s.tmp", linkPath, hex.EncodeToString(rnd[:]))
	if err := os.Symlink(target, staging); err != nil {
		return err
	}
	if err := os.Rename(staging, linkPath); err != nil {
		_ = os.Remove(staging)
		return err
	}
	return nil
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
	if runtime.GOOS == "windows" {
		return dedupeStrings(splitPathList(os.Getenv("PATH")))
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
	return s.computeKongCLIStateWithPathLocked(bundled, home, launcher, s.userVisiblePathEntries(ctx))
}

func (s *Service) computeKongCLIStateWithPathLocked(bundled, home, launcher string, pathDirs []string) KongCLICommandState {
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

	st := KongCLICommandState{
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

// KongCLIStatus inspects whether Kong's `kong` command is linked into the user's CLI bin directory and on PATH,
// self-healing stale or broken Kong-managed launchers and symlinks while leaving foreign `kong` binaries untouched.
func (s *Service) KongCLIStatus(ctx context.Context) KongCLICommandState {
	if ctx == nil {
		ctx = context.Background()
	}
	s.kongCLIMu.Lock()
	if runtime.GOOS == "windows" {
		s.kongCLIMu.Unlock()
		return KongCLICommandState{Supported: false}
	}
	bundled := s.resolveBundledKongExecutable()
	home := s.effectiveKongCLIHomeDir()
	launcher := s.kongCLILauncherPath()
	if bundled == "" || home == "" || launcher == "" {
		s.kongCLIMu.Unlock()
		return KongCLICommandState{Supported: false}
	}
	pathDirs := s.userVisiblePathEntries(ctx)
	healed := s.healKongCLILocked(bundled, home, launcher, pathDirs)
	st := s.computeKongCLIStateWithPathLocked(bundled, home, launcher, pathDirs)
	s.kongCLIMu.Unlock()
	if healed {
		s.maybeBroadcastKongCLIState(st)
	}
	return st
}

// InstallKongCLI writes Kong's launcher shim and links `~/.local/bin/kong` (or `~/bin/kong`) without overwriting live foreign binaries.
func (s *Service) InstallKongCLI(ctx context.Context) (KongCLICommandState, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.kongCLIMu.Lock()
	s.clearKongCLIErrorLocked()
	if runtime.GOOS == "windows" {
		s.kongCLIMu.Unlock()
		return KongCLICommandState{Supported: false, ErrorKind: "cli_unsupported"}, newBinaryOpError("cli_unsupported", "The kong CLI installer is only supported on macOS and Linux.", nil)
	}
	bundled := s.resolveBundledKongExecutable()
	home := s.effectiveKongCLIHomeDir()
	if home == "" {
		s.kongCLIMu.Unlock()
		return KongCLICommandState{Supported: false, ErrorKind: "cli_unsupported"}, newBinaryOpError("cli_unsupported", "Kong CLI installation is disabled for isolated or test state directories.", nil)
	}
	if bundled == "" {
		s.kongCLIMu.Unlock()
		return KongCLICommandState{Supported: false, ErrorKind: "cli_unsupported"}, newBinaryOpError("cli_unsupported", "Kong CLI helper executable was not found in the app bundle.", nil)
	}
	launcher, err := s.ensureKongCLILauncher(bundled)
	if err != nil {
		s.setKongCLIErrorLocked("cli_launcher_failed", filepath.Dir(s.kongCLILauncherPath()), err.Error())
		st := s.computeKongCLIStateLocked(ctx)
		s.kongCLIMu.Unlock()
		return st, err
	}

	pathDirs := s.userVisiblePathEntries(ctx)
	_ = s.healKongCLILocked(bundled, home, launcher, pathDirs)
	curBefore := s.computeKongCLIStateWithPathLocked(bundled, home, launcher, pathDirs)
	if curBefore.ShadowedBy != "" {
		detail := fmt.Sprintf("Another kong command at %s runs first in PATH. Remove it first, or run %s directly.", curBefore.ShadowedBy, launcher)
		s.setKongCLIErrorLocked("cli_shadowed", curBefore.ShadowedBy, detail)
		curBefore = s.computeKongCLIStateWithPathLocked(bundled, home, launcher, pathDirs)
		s.kongCLIMu.Unlock()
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
		s.kongCLIMu.Unlock()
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
		s.kongCLIMu.Unlock()
		return st, opErr
	}
	st := s.computeKongCLIStateWithPathLocked(bundled, home, launcher, pathDirs)
	s.kongCLIMu.Unlock()
	s.maybeBroadcastKongCLIState(st)
	return st, nil
}

// UninstallKongCLI removes Kong's `kong` symlink from user bin directories while leaving foreign `kong` binaries untouched.
func (s *Service) UninstallKongCLI(ctx context.Context) (KongCLICommandState, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.kongCLIMu.Lock()
	s.clearKongCLIErrorLocked()
	if runtime.GOOS == "windows" {
		s.kongCLIMu.Unlock()
		return KongCLICommandState{Supported: false}, nil
	}
	bundled := s.resolveBundledKongExecutable()
	home := s.effectiveKongCLIHomeDir()
	launcher := s.kongCLILauncherPath()
	if home == "" || launcher == "" {
		s.kongCLIMu.Unlock()
		return KongCLICommandState{Supported: false}, nil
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
	s.clearKongCLIErrorLocked()
	if runtime.GOOS == "windows" {
		s.kongCLIMu.Unlock()
		return KongCLICommandState{Supported: false, ErrorKind: "cli_unsupported"}, newBinaryOpError("cli_unsupported", "The kong CLI installer is only supported on macOS and Linux.", nil)
	}
	bundled := s.resolveBundledKongExecutable()
	home := s.effectiveKongCLIHomeDir()
	launcher := s.kongCLILauncherPath()
	if home == "" {
		s.kongCLIMu.Unlock()
		return KongCLICommandState{Supported: false, ErrorKind: "cli_unsupported"}, newBinaryOpError("cli_unsupported", "Kong CLI installation is disabled for isolated or test state directories.", nil)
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
		s.kongCLIMu.Unlock()
		return cur, newBinaryOpError("cli_not_installed", detail, nil)
	}
	if cur.ShadowedBy != "" {
		detail := fmt.Sprintf("Another kong command at %s runs first in PATH.", cur.ShadowedBy)
		s.setKongCLIErrorLocked("cli_shadowed", cur.ShadowedBy, detail)
		cur = s.computeKongCLIStateLocked(ctx)
		s.kongCLIMu.Unlock()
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
		s.kongCLIMu.Unlock()
		return cur, newBinaryOpError("cli_path_unsupported", detail, nil)
	}
	if !cur.OnPath && !fileContainsExactTrimmedLine(spec.AbsFile, spec.Line) {
		if err := os.MkdirAll(filepath.Dir(spec.AbsFile), 0755); err != nil {
			detail := fmt.Sprintf("Could not create %s: %v", filepath.Dir(spec.AbsFile), err)
			s.setKongCLIErrorLocked("cli_path_failed", spec.DisplayFile, detail)
			cur = s.computeKongCLIStateLocked(ctx)
			s.kongCLIMu.Unlock()
			return cur, newBinaryOpError("cli_path_failed", detail, err)
		}
		f, err := os.OpenFile(spec.AbsFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
		if err != nil {
			detail := fmt.Sprintf("Could not update %s: %v", spec.DisplayFile, err)
			s.setKongCLIErrorLocked("cli_path_failed", spec.DisplayFile, detail)
			cur = s.computeKongCLIStateLocked(ctx)
			s.kongCLIMu.Unlock()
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
			s.kongCLIMu.Unlock()
			return cur, newBinaryOpError("cli_path_failed", detail, errOut)
		}
	}
	st := s.computeKongCLIStateLocked(ctx)
	s.kongCLIMu.Unlock()
	s.maybeBroadcastKongCLIState(st)
	return st, nil
}
