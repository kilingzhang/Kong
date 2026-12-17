//go:build !ios && !android

package agentsvc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

const (
	pathProbePrefix = "__KONG_PATH__="
	pathProbeSuffix = "__END__"
)

func buildMergedPathEnv(
	ctx context.Context,
	getenv func(string) string,
	environ func() []string,
	homeDirFn func() (string, error),
	shellProbe func(context.Context, string) string,
) (string, []string) {
	home, _ := homeDirFn()
	var candidates []string
	if runtime.GOOS != "windows" && shellProbe != nil {
		if shellPath := getenv("SHELL"); shellPath != "" {
			if probed := shellProbe(ctx, shellPath); probed != "" {
				candidates = append(candidates, splitPathList(probed)...)
			}
		} else if probed := shellProbe(ctx, "/bin/zsh"); probed != "" {
			candidates = append(candidates, splitPathList(probed)...)
		}
	}

	pathVal := getenv("PATH")
	if pathVal == "" && runtime.GOOS == "windows" {
		pathVal = getenv("Path")
	}
	candidates = append(candidates, splitPathList(pathVal)...)
	if runtime.GOOS == "windows" {
		if appData := strings.TrimSpace(getenv("APPDATA")); appData != "" {
			candidates = append(candidates, filepath.Join(appData, "npm"))
		}
		if localAppData := strings.TrimSpace(getenv("LOCALAPPDATA")); localAppData != "" {
			candidates = append(candidates,
				filepath.Join(localAppData, "pnpm"),
				filepath.Join(localAppData, "Volta", "bin"),
				filepath.Join(localAppData, "mise", "shims"),
				filepath.Join(localAppData, "Programs", "Git", "cmd"),
				filepath.Join(localAppData, "Programs", "nodejs"),
			)
		}
		if progFiles := strings.TrimSpace(getenv("ProgramFiles")); progFiles != "" {
			candidates = append(candidates,
				filepath.Join(progFiles, "nodejs"),
				filepath.Join(progFiles, "Git", "cmd"),
				filepath.Join(progFiles, "Git", "bin"),
			)
		}
		if home != "" {
			candidates = append(candidates,
				filepath.Join(home, ".local", "bin"),
				filepath.Join(home, "bin"),
				filepath.Join(home, ".opencode", "bin"),
				filepath.Join(home, ".grok", "bin"),
				filepath.Join(home, ".bun", "bin"),
				filepath.Join(home, ".volta", "bin"),
				filepath.Join(home, ".cargo", "bin"),
				filepath.Join(home, "scoop", "shims"),
				filepath.Join(home, "AppData", "Roaming", "npm"),
				filepath.Join(home, "AppData", "Local", "pnpm"),
			)
		}
		candidates = append(candidates, discoverNodeToolchainBinDirs(home, getenv)...)
	} else {
		candidates = append(candidates,
			"/opt/homebrew/bin",
			"/usr/local/bin",
			"/usr/bin",
			"/bin",
		)
		for _, envDir := range []struct {
			key    string
			subDir string
		}{
			{"VOLTA_HOME", "bin"},
			{"N_PREFIX", "bin"},
			{"PNPM_HOME", ""},
			{"BUN_INSTALL", "bin"},
		} {
			if base := strings.TrimSpace(getenv(envDir.key)); base != "" {
				if envDir.subDir != "" {
					base = filepath.Join(base, envDir.subDir)
				}
				candidates = append(candidates, base)
			}
		}
		if home != "" {
			candidates = append(candidates,
				filepath.Join(home, ".local", "bin"),
				filepath.Join(home, "bin"),
				filepath.Join(home, ".opencode", "bin"),
				filepath.Join(home, ".grok", "bin"),
				filepath.Join(home, ".n", "bin"),
				filepath.Join(home, ".npm-global", "bin"),
				filepath.Join(home, ".bun", "bin"),
				filepath.Join(home, ".volta", "bin"),
				filepath.Join(home, ".vite-plus", "bin"),
				filepath.Join(home, ".local", "share", "vite-plus", "bin"),
				filepath.Join(home, ".local", "share", "pnpm"),
				filepath.Join(home, "Library", "pnpm"),
				filepath.Join(home, ".local", "share", "mise", "shims"),
			)
		}
		candidates = append(candidates, discoverNodeToolchainBinDirs(home, getenv)...)
	}

	mergedPath := strings.Join(dedupeStrings(candidates), string(os.PathListSeparator))
	env := replaceOrSetEnv(environ(), "PATH", mergedPath)
	return mergedPath, env
}

func prependPathToEnv(baseEnv []string, dirs ...string) []string {
	var currentPath string
	for _, kv := range baseEnv {
		if k, v, ok := strings.Cut(kv, "="); ok && envKeyEquals(k, "PATH") {
			currentPath = v
			break
		}
	}
	var merged []string
	for _, d := range dirs {
		if strings.TrimSpace(d) != "" {
			merged = append(merged, d)
		}
	}
	merged = append(merged, splitPathList(currentPath)...)
	return replaceOrSetEnv(baseEnv, "PATH", strings.Join(dedupeStrings(merged), string(os.PathListSeparator)))
}

func appendPathToEnv(baseEnv []string, dirs ...string) []string {
	var valid []string
	for _, d := range dirs {
		if strings.TrimSpace(d) != "" {
			valid = append(valid, d)
		}
	}
	if len(valid) == 0 {
		return baseEnv
	}
	currentPath := lookupEnvValue(baseEnv, "PATH")
	merged := append(splitPathList(currentPath), valid...)
	return replaceOrSetEnv(baseEnv, "PATH", strings.Join(dedupeStrings(merged), string(os.PathListSeparator)))
}

func lookupEnvValue(env []string, key string) string {
	for i := len(env) - 1; i >= 0; i-- {
		if k, v, ok := strings.Cut(env[i], "="); ok && envKeyEquals(k, key) {
			return v
		}
	}
	return ""
}

func isExistingDir(dir string) bool {
	if strings.TrimSpace(dir) == "" || dir == "." {
		return false
	}
	info, err := os.Stat(dir)
	return err == nil && info.IsDir()
}

func nodeExecutableFilename() string {
	if runtime.GOOS == "windows" {
		return "node.exe"
	}
	return "node"
}

func dirHasNodeExecutable(dir string) bool {
	if !isExistingDir(dir) {
		return false
	}
	return isExecutableRegularFile(filepath.Join(dir, nodeExecutableFilename()))
}

func nodeBinDirsForPrefix(prefix string) []string {
	if strings.TrimSpace(prefix) == "" {
		return nil
	}
	if runtime.GOOS == "windows" {
		return []string{prefix, filepath.Join(prefix, "bin")}
	}
	return []string{filepath.Join(prefix, "bin")}
}

// extractNPMGlobalPrefix returns the prefix root when realPath resides inside
// <prefix>/lib/node_modules/<pkg>/... or <prefix>/node_modules/<pkg>/...
// When packageName is empty, the first package segment under node_modules is used.
func extractNPMGlobalPrefix(realPath, packageName string) string {
	slashReal := filepath.ToSlash(realPath)
	normReal := strings.ToLower(slashReal)
	pkgLower := strings.ToLower(strings.TrimSpace(packageName))
	for _, infix := range []string{"/lib/node_modules/", "/node_modules/"} {
		var idx int
		if pkgLower != "" {
			idx = strings.LastIndex(normReal, infix+pkgLower+"/")
		} else {
			idx = strings.LastIndex(normReal, infix)
			if idx >= 0 {
				rest := normReal[idx+len(infix):]
				if extractNodeModulePackageName(rest) == "" {
					idx = -1
				}
			}
		}
		if idx < 0 {
			continue
		}
		before := normReal[:idx]
		if strings.Contains(before, "/node_modules/") {
			continue
		}
		if strings.Contains(before, "/mise/installs/") && !strings.Contains(before, "/mise/installs/node/") {
			continue
		}
		if idx == 0 {
			return "/"
		}
		return slashReal[:idx]
	}
	return ""
}

// discoverNodeToolchainBinDirs returns bin directories for installed Node version managers
// (nvm, fnm, mise node installs, nodenv, asdf) in preferred order.
func discoverNodeToolchainBinDirs(home string, getenv func(string) string) []string {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	var dirs []string
	addIfDir := func(d string) {
		if isExistingDir(d) {
			dirs = append(dirs, filepath.Clean(d))
		}
	}

	if runtime.GOOS == "windows" {
		for _, key := range []string{"NVM_SYMLINK", "NVM_HOME"} {
			if d := strings.TrimSpace(getenv(key)); d != "" {
				addIfDir(d)
			}
		}
		if fnm := strings.TrimSpace(getenv("FNM_DIR")); fnm != "" {
			dirs = append(dirs, resolveFnmNodeBinDirs(fnm)...)
		}
		if localAppData := strings.TrimSpace(getenv("LOCALAPPDATA")); localAppData != "" {
			dirs = append(dirs, resolveFnmNodeBinDirs(filepath.Join(localAppData, "fnm"))...)
		}
		if appData := strings.TrimSpace(getenv("APPDATA")); appData != "" {
			dirs = append(dirs, resolveFnmNodeBinDirs(filepath.Join(appData, "fnm"))...)
		}
		return dedupeStrings(dirs)
	}

	var nvmRoots []string
	if nvmEnv := strings.TrimSpace(getenv("NVM_DIR")); nvmEnv != "" {
		nvmRoots = append(nvmRoots, expandUserPathWithHome(nvmEnv, home))
	}
	if home != "" {
		nvmRoots = append(nvmRoots, filepath.Join(home, ".nvm"))
	}
	for _, root := range dedupeStrings(nvmRoots) {
		dirs = append(dirs, resolveNvmNodeBinDirs(root)...)
	}

	var fnmRoots []string
	if fnmEnv := strings.TrimSpace(getenv("FNM_DIR")); fnmEnv != "" {
		fnmRoots = append(fnmRoots, expandUserPathWithHome(fnmEnv, home))
	}
	if home != "" {
		fnmRoots = append(fnmRoots,
			filepath.Join(home, ".local", "share", "fnm"),
			filepath.Join(home, "Library", "Application Support", "fnm"),
		)
	}
	for _, root := range dedupeStrings(fnmRoots) {
		dirs = append(dirs, resolveFnmNodeBinDirs(root)...)
	}

	if miseData := strings.TrimSpace(getenv("MISE_DATA_DIR")); miseData != "" {
		expanded := expandUserPathWithHome(miseData, home)
		addIfDir(filepath.Join(expanded, "shims"))
		dirs = append(dirs, resolveMiseNodeBinDirs(expanded)...)
	}
	if home != "" {
		defaultMise := filepath.Join(home, ".local", "share", "mise")
		addIfDir(filepath.Join(defaultMise, "shims"))
		dirs = append(dirs, resolveMiseNodeBinDirs(defaultMise)...)
	}

	if nodenvRoot := strings.TrimSpace(getenv("NODENV_ROOT")); nodenvRoot != "" {
		addIfDir(filepath.Join(expandUserPathWithHome(nodenvRoot, home), "shims"))
	} else if home != "" {
		addIfDir(filepath.Join(home, ".nodenv", "shims"))
	}
	if asdfDir := strings.TrimSpace(getenv("ASDF_DATA_DIR")); asdfDir != "" {
		addIfDir(filepath.Join(expandUserPathWithHome(asdfDir, home), "shims"))
	} else if home != "" {
		addIfDir(filepath.Join(home, ".asdf", "shims"))
	}

	return dedupeStrings(dirs)
}

type versionedNodeBinDir struct {
	name string
	bin  string
}

func collectSortedVersionNodeBinDirs(versionsDir string, binRelParts ...string) []versionedNodeBinDir {
	entries, err := os.ReadDir(versionsDir)
	if err != nil {
		return nil
	}
	var installed []versionedNodeBinDir
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		parts := append([]string{versionsDir, ent.Name()}, binRelParts...)
		binDir := filepath.Join(parts...)
		if dirHasNodeExecutable(binDir) {
			installed = append(installed, versionedNodeBinDir{name: ent.Name(), bin: binDir})
		}
	}
	sort.Slice(installed, func(i, j int) bool {
		return compareSemverStrings(installed[i].name, installed[j].name) > 0
	})
	return installed
}

func resolveNvmNodeBinDirs(nvmDir string) []string {
	installed := collectSortedVersionNodeBinDirs(filepath.Join(nvmDir, "versions", "node"), "bin")
	if len(installed) == 0 {
		return nil
	}

	aliasTarget := resolveNvmAlias(nvmDir, "default", 0)
	var out []string
	if aliasTarget != "" {
		wantPrefix := "v" + strings.TrimPrefix(aliasTarget, "v")
		for _, item := range installed {
			if aliasTarget == "node" || aliasTarget == "stable" || item.name == wantPrefix || strings.HasPrefix(item.name, wantPrefix+".") {
				out = append(out, item.bin)
				break
			}
		}
	}
	for _, item := range installed {
		out = append(out, item.bin)
	}
	return dedupeStrings(out)
}

func resolveNvmAlias(nvmDir, alias string, depth int) string {
	if depth >= 4 || strings.TrimSpace(alias) == "" {
		return ""
	}
	cleanAlias := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(alias)), "/")
	if cleanAlias == "" || strings.Contains(cleanAlias, "..") {
		return ""
	}
	raw, err := os.ReadFile(filepath.Join(nvmDir, "alias", filepath.FromSlash(cleanAlias)))
	if err != nil {
		return ""
	}
	val := strings.TrimSpace(string(raw))
	if val == "" {
		return ""
	}
	if next := resolveNvmAlias(nvmDir, val, depth+1); next != "" {
		return next
	}
	return val
}

func resolveFnmNodeBinDirs(fnmDir string) []string {
	if !isExistingDir(fnmDir) {
		return nil
	}
	var out []string
	defaultBin := filepath.Join(fnmDir, "aliases", "default", "bin")
	if dirHasNodeExecutable(defaultBin) {
		out = append(out, defaultBin)
	}
	for _, item := range collectSortedVersionNodeBinDirs(filepath.Join(fnmDir, "node-versions"), "installation", "bin") {
		out = append(out, item.bin)
	}
	return dedupeStrings(out)
}

func resolveMiseNodeBinDirs(miseDataDir string) []string {
	installed := collectSortedVersionNodeBinDirs(filepath.Join(miseDataDir, "installs", "node"), "bin")
	out := make([]string, 0, len(installed))
	for _, item := range installed {
		out = append(out, item.bin)
	}
	return out
}

// withAdaptiveCommandEnv ensures command/CLI subprocesses resolve their own sibling tools
// (such as a paired `node` binary under the same prefix or `codex-path`), and fall back
// to discovered Node toolchains if no `node` executable is present on PATH.
func withAdaptiveCommandEnv(baseEnv []string, allowHostFallback bool, paths ...string) []string {
	var prependDirs []string
	for _, raw := range paths {
		clean := strings.TrimSpace(raw)
		if clean == "" {
			continue
		}
		if strings.ContainsAny(clean, `/\`) {
			binDir := filepath.Dir(clean)
			if isExistingDir(binDir) {
				prependDirs = append(prependDirs, binDir)
				codexPathDir := filepath.Join(filepath.Dir(binDir), "codex-path")
				if isExistingDir(codexPathDir) {
					prependDirs = append(prependDirs, codexPathDir)
				}
			}
		}
		cands := []string{clean}
		if r, err := filepath.EvalSymlinks(clean); err == nil {
			r = filepath.Clean(r)
			if r != clean {
				cands = append(cands, r)
			}
		}
		for _, cand := range cands {
			if strings.ContainsAny(cand, `/\`) {
				candDir := filepath.Dir(cand)
				if dirHasNodeExecutable(candDir) {
					prependDirs = append(prependDirs, candDir)
				}
			}
			if prefix := extractNPMGlobalPrefix(cand, ""); prefix != "" {
				for _, nodeDir := range nodeBinDirsForPrefix(prefix) {
					if dirHasNodeExecutable(nodeDir) {
						prependDirs = append(prependDirs, nodeDir)
					}
				}
			}
		}
	}

	out := baseEnv
	if len(prependDirs) > 0 {
		out = prependPathToEnv(baseEnv, prependDirs...)
	}

	if !allowHostFallback {
		return out
	}
	currentPath := lookupEnvValue(out, "PATH")
	if _, err := findBinaryInPath(currentPath, "node"); err == nil {
		return out
	}

	home := userHomeFromEnv(out)
	getenv := func(key string) string {
		if v := lookupEnvValue(out, key); v != "" {
			return v
		}
		return os.Getenv(key)
	}
	var fallbackDirs []string
	fallbackDirs = append(fallbackDirs, discoverNodeToolchainBinDirs(home, getenv)...)
	if runtime.GOOS == "windows" {
		if progFiles := strings.TrimSpace(getenv("ProgramFiles")); progFiles != "" {
			fallbackDirs = append(fallbackDirs, filepath.Join(progFiles, "nodejs"))
		}
		if localAppData := strings.TrimSpace(getenv("LOCALAPPDATA")); localAppData != "" {
			fallbackDirs = append(fallbackDirs, filepath.Join(localAppData, "Programs", "nodejs"))
		}
	} else {
		fallbackDirs = append(fallbackDirs, "/opt/homebrew/bin", "/usr/local/bin")
		if home != "" {
			fallbackDirs = append(fallbackDirs,
				filepath.Join(home, ".n", "bin"),
				filepath.Join(home, ".volta", "bin"),
				filepath.Join(home, ".local", "share", "mise", "shims"),
				filepath.Join(home, ".bun", "bin"),
			)
		}
	}
	var nodeDirs []string
	for _, dir := range dedupeStrings(fallbackDirs) {
		if dirHasNodeExecutable(dir) {
			nodeDirs = append(nodeDirs, dir)
		}
	}
	return appendPathToEnv(out, nodeDirs...)
}

func probeShellPath(ctx context.Context, shellPath string) string {
	base := filepath.Base(shellPath)
	var cmdStr string
	switch base {
	case "fish":
		cmdStr = `printf "` + pathProbePrefix + `%s` + pathProbeSuffix + `\n" (string join ":" $PATH)`
	case "zsh", "bash", "sh", "ksh":
		cmdStr = `printf "` + pathProbePrefix + `%s` + pathProbeSuffix + `\n" "$PATH"`
	default:
		shellPath = "/bin/zsh"
		cmdStr = `printf "` + pathProbePrefix + `%s` + pathProbeSuffix + `\n" "$PATH"`
	}

	probeCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()

	cmd := exec.CommandContext(probeCtx, shellPath, "-ilc", cmdStr)
	hideCmdWindow(cmd)
	cmd.Stdin = nil
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = nil
	if err := cmd.Run(); err != nil {
		return ""
	}
	raw := out.String()
	start := strings.Index(raw, pathProbePrefix)
	if start < 0 {
		return ""
	}
	rest := raw[start+len(pathProbePrefix):]
	end := strings.Index(rest, pathProbeSuffix)
	if end < 0 {
		return ""
	}
	return strings.TrimSpace(rest[:end])
}

func binaryCandidateNames(binary string) []string {
	if runtime.GOOS != "windows" {
		return []string{binary}
	}
	lower := strings.ToLower(binary)
	if strings.HasSuffix(lower, ".exe") || strings.HasSuffix(lower, ".cmd") || strings.HasSuffix(lower, ".bat") || strings.HasSuffix(lower, ".com") {
		base := binary[:len(binary)-4]
		if strings.HasSuffix(lower, ".exe") {
			// Also accept npm/pnpm/scoop .cmd/.bat shims when searching for a CLI on Windows.
			return []string{binary, base + ".cmd", base + ".bat", base + ".com"}
		}
		return []string{binary}
	}
	return []string{binary + ".exe", binary + ".cmd", binary + ".bat", binary + ".com", binary}
}

func findBinaryInPath(pathList, binary string) (string, error) {
	names := binaryCandidateNames(binary)
	for _, dir := range splitPathList(pathList) {
		for _, name := range names {
			cand := filepath.Join(dir, name)
			info, err := os.Stat(cand)
			if err != nil || info.IsDir() {
				continue
			}
			if runtime.GOOS != "windows" && info.Mode()&0o111 == 0 {
				continue
			}
			abs, err := filepath.Abs(cand)
			if err != nil {
				continue
			}
			return filepath.Clean(abs), nil
		}
	}
	return "", fmt.Errorf("%w: %s", errors.New("codex CLI binary not found in PATH"), binary)
}

func envKeyEquals(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func splitPathList(raw string) []string {
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, string(os.PathListSeparator))
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if runtime.GOOS != "windows" && !filepath.IsAbs(p) {
			continue
		}
		out = append(out, p)
	}
	return out
}

func dedupeStrings(items []string) []string {
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, item := range items {
		clean := filepath.Clean(item)
		if clean == "." || clean == "" {
			continue
		}
		key := clean
		if runtime.GOOS == "windows" {
			key = strings.ToLower(clean)
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, clean)
	}
	return out
}

func replaceOrSetEnv(base []string, key, value string) []string {
	out := make([]string, 0, len(base)+1)
	replaced := false
	for _, kv := range base {
		if k, _, ok := strings.Cut(kv, "="); ok && envKeyEquals(k, key) {
			if !replaced {
				out = append(out, k+"="+value)
				replaced = true
			}
			continue
		}
		out = append(out, kv)
	}
	if !replaced {
		out = append(out, key+"="+value)
	}
	return out
}
