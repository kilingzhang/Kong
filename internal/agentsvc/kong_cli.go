//go:build !ios && !android

package agentsvc

import (
	"crypto/rand"
	"encoding/hex"
	"flag"
	"fmt"
	"kong/internal/agentproto"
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
	return s.kongCLI.homeDir != "" || strings.TrimSpace(os.Getenv("KONG_CLI_INSTALL_HOME")) != ""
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
	if s.kongCLI.homeDir != "" {
		return s.kongCLI.homeDir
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
	if s.kongCLI.bundledExe != "" {
		if isExecutableRegularFile(s.kongCLI.bundledExe) {
			return s.kongCLI.bundledExe
		}
		return ""
	}
	if envBin := strings.TrimSpace(os.Getenv("KONG_CLI_TARGET_BIN")); envBin != "" {
		if isExecutableRegularFile(envBin) {
			return envBin
		}
		return ""
	}
	if s.envProbes.purePATHOnly {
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

func renderKongCLILauncherScript(bundledTarget, stateDir string) string {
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
	content := []byte(renderKongCLILauncherScript(bundledTarget, s.stateDir))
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
	s.kongCLI.errKind = strings.TrimSpace(kind)
	s.kongCLI.errPath = strings.TrimSpace(path)
	s.kongCLI.errDetail = strings.TrimSpace(detail)
}

func (s *Service) clearKongCLIErrorLocked() {
	s.kongCLI.errKind = ""
	s.kongCLI.errPath = ""
	s.kongCLI.errDetail = ""
}

func (s *Service) reconcileKongCLIErrorLocked(st *agentproto.KongCLICommandState) {
	if st == nil || s.kongCLI.errKind == "" {
		return
	}
	switch s.kongCLI.errKind {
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
	st.ErrorKind = s.kongCLI.errKind
	st.ErrorPath = s.kongCLI.errPath
	st.ErrorDetail = s.kongCLI.errDetail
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
