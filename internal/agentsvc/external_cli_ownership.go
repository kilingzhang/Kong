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
	"kong/internal/pathfmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

func (s *Service) resolveExternalCLICandidate(
	ctx context.Context,
	drv string,
	cfg agentproto.ProviderBinaryConfig,
	baseEnv []string,
	mergedPath string,
) extResolvedCandidate {
	spec, ok := externalCLISpecFor(drv)
	if !ok {
		return extResolvedCandidate{}
	}
	if cfg.Mode == agentproto.BinaryModeCustom {
		trimmed := strings.TrimSpace(cfg.CustomBinaryPath)
		if trimmed == "" {
			return extResolvedCandidate{
				ErrorKind:   "custom_path_invalid",
				ErrorDetail: "No custom executable path is configured.",
			}
		}
		expanded := expandUserPath(trimmed)
		absPath, err := filepath.Abs(expanded)
		if err != nil || !isExecutableRegularFile(absPath) {
			return extResolvedCandidate{
				ExecutablePath: expanded,
				ErrorKind:      "custom_path_invalid",
				ErrorDetail:    fmt.Sprintf("Custom executable not found or not executable: %s", trimmed),
			}
		}
		realPath := absPath
		if r, rErr := filepath.EvalSymlinks(absPath); rErr == nil {
			realPath = filepath.Clean(r)
		}
		runEnv := prependPackageEnvDirs(baseEnv, absPath, realPath)
		sv, probeOK := s.probeExternalCLIVersionCached(ctx, absPath, realPath, runEnv)
		if !probeOK || !sv.Known {
			return extResolvedCandidate{
				ExecutablePath: absPath,
				RealPath:       realPath,
				ErrorKind:      "custom_path_invalid",
				ErrorDetail:    fmt.Sprintf("Custom executable did not report a valid version: %s", trimmed),
			}
		}
		cand := s.populateExternalCLIOwnership(spec, absPath, realPath, sv, baseEnv, mergedPath)
		cand.Source = agentproto.BinarySourceCustom
		return cand
	}

	exeNames := binaryCandidateNames(spec.ExeName)
	for _, dir := range splitPathList(mergedPath) {
		for _, exeName := range exeNames {
			candPath := filepath.Join(dir, exeName)
			if !isExecutableRegularFile(candPath) {
				continue
			}
			absCand, err := filepath.Abs(candPath)
			if err != nil {
				continue
			}
			absCand = filepath.Clean(absCand)
			realCand := absCand
			if r, rErr := filepath.EvalSymlinks(absCand); rErr == nil {
				realCand = filepath.Clean(r)
			}
			runEnv := prependPackageEnvDirs(baseEnv, absCand, realCand)
			sv, probeOK := s.probeExternalCLIVersionCached(ctx, absCand, realCand, runEnv)
			if !probeOK || !sv.Known {
				continue
			}
			return s.populateExternalCLIOwnership(spec, absCand, realCand, sv, baseEnv, mergedPath)
		}
	}
	return extResolvedCandidate{}
}

type extCLIOwnershipCtx struct {
	spec               externalCLISpec
	absPath            string
	realPath           string
	normResolved       string
	normReal           string
	npmPkg             string
	npmPrefix          string
	baseEnv            []string
	mergedPath         string
	miseUpgradeAllowed bool
}

func (s *Service) populateExternalCLIOwnership(
	spec externalCLISpec,
	absPath, realPath string,
	sv agentproto.Semver,
	baseEnv []string,
	mergedPath string,
) extResolvedCandidate {
	npmPkg := spec.DefaultPkg
	miseUpgradeAllowed := true
	if spec.Driver == agentproto.EngineOpenCode && sv.Known && !sv.AtLeast(2, 0, 0) {
		npmPkg = "opencode-ai"
		miseUpgradeAllowed = false
	}

	cand := extResolvedCandidate{
		Valid:          true,
		ExecutablePath: absPath,
		RealPath:       realPath,
		Source:         agentproto.BinarySourceSystem,
		Version:        sv,
		VersionRaw:     sv.Raw,
		NPMPackage:     npmPkg,
	}

	in := extCLIOwnershipCtx{
		spec:               spec,
		absPath:            absPath,
		realPath:           realPath,
		normResolved:       filepath.ToSlash(strings.ToLower(absPath)),
		normReal:           filepath.ToSlash(strings.ToLower(realPath)),
		npmPkg:             npmPkg,
		npmPrefix:          detectExactNPMGlobalPrefix(realPath, npmPkg),
		baseEnv:            baseEnv,
		mergedPath:         mergedPath,
		miseUpgradeAllowed: miseUpgradeAllowed,
	}

	if classifyExternalCLIMiseNixOrWindows(&cand, in) {
		return cand
	}
	if classifyExternalCLINativeOrGrok(&cand, in) {
		return cand
	}
	_ = classifyExternalCLIPkgManagerOrBrew(&cand, in)
	return cand
}

func classifyExternalCLIMiseNixOrWindows(cand *extResolvedCandidate, in extCLIOwnershipCtx) bool {
	// 1. mise ownership (including custom MISE_DATA_DIR / MISE_INSTALLS_DIR roots)
	isMiseShim := strings.TrimSuffix(filepath.Base(in.normReal), ".exe") == "mise"
	customMiseMatch := false
	for _, envKey := range []string{"MISE_DATA_DIR", "MISE_INSTALLS_DIR"} {
		if root := strings.TrimSpace(os.Getenv(envKey)); root != "" {
			normRoot := strings.ToLower(strings.TrimRight(filepath.ToSlash(filepath.Clean(root)), "/")) + "/"
			if strings.HasPrefix(in.normReal, normRoot) || strings.HasPrefix(in.normResolved, normRoot) {
				customMiseMatch = true
				break
			}
		}
	}
	looksMise := isMiseShim || customMiseMatch ||
		(strings.Contains(in.normReal, "/mise/installs/") && !strings.Contains(in.normReal, "/mise/installs/node/")) ||
		strings.Contains(in.normResolved, "/mise/shims/") ||
		strings.Contains(in.normResolved, "/mise/command-wrappers/")
	if looksMise {
		cand.Source = agentproto.BinarySourceMise
		if in.miseUpgradeAllowed && in.spec.MiseTool != "" {
			miseBin := findCommandNearOrPath("", "mise", in.mergedPath)
			cand.MiseBin = miseBin
			cand.MiseTool = in.spec.MiseTool
			cand.UpdateBin = miseBin
			cand.UpdateArgs = []string{"upgrade", in.spec.MiseTool}
			cand.UpdateCommand = "mise upgrade " + in.spec.MiseTool
		}
		return true
	}

	// 2. Read-only Nix store -> manual only
	if strings.HasPrefix(in.normResolved, "/nix/store/") || strings.HasPrefix(in.normReal, "/nix/store/") {
		return true
	}

	// 2b. Windows WinGet & Chocolatey ownership for Claude Code (matching T3 Code maintenanceResolver).
	if in.spec.Driver == agentproto.EngineClaude {
		if strings.Contains(in.normReal, "/winget/packages/anthropic.claudecode") ||
			strings.Contains(in.normResolved, "/winget/links/claude") ||
			strings.Contains(in.normReal, "anthropic.claudecode_microsoft.winget") {
			wingetBin := findCommandNearOrPath("", "winget", in.mergedPath)
			cand.Source = agentproto.BinarySourceNative
			cand.UpdateBin = wingetBin
			cand.UpdateArgs = []string{"upgrade", "--id", "Anthropic.ClaudeCode", "-e"}
			cand.UpdateCommand = "winget upgrade --id Anthropic.ClaudeCode -e"
			return true
		}
		if strings.Contains(in.normResolved, "/chocolatey/bin/claude") || strings.Contains(in.normReal, "/chocolatey/lib/claude") {
			chocoBin := findCommandNearOrPath("", "choco", in.mergedPath)
			cand.Source = agentproto.BinarySourceNative
			cand.UpdateBin = chocoBin
			cand.UpdateArgs = []string{"upgrade", "claude-code", "-y"}
			cand.UpdateCommand = "choco upgrade claude-code -y"
			return true
		}
	}
	return false
}

func classifyExternalCLINativeOrGrok(cand *extResolvedCandidate, in extCLIOwnershipCtx) bool {
	// 3. Official native installer paths for Claude Code and OpenCode (checked before node_modules fallback,
	//    but yielding to proven npm global installs)
	if in.npmPrefix == "" {
		switch in.spec.Driver {
		case agentproto.EngineClaude:
			// Match T3 Code ClaudeMaintenance.ts: only classify as official native installer when the
			// real target lives in Claude's native directories (never misclassify ~/.local/bin/claude
			// symlinks pointing to Homebrew/nvm/etc. or custom wrapper scripts).
			if strings.HasSuffix(in.normResolved, "/.local/bin/claude.exe") ||
				strings.Contains(in.normReal, "/.local/share/claude/") ||
				strings.Contains(in.normReal, "/claude/versions/") {
				cand.Source = agentproto.BinarySourceNative
				cand.UpdateBin = in.absPath
				cand.UpdateArgs = []string{"update"}
				cand.UpdateCommand = "claude update"
				return true
			}
		case agentproto.EngineOpenCode:
			if strings.HasSuffix(in.normResolved, "/.opencode/bin/opencode") ||
				strings.HasSuffix(in.normResolved, "/.opencode/bin/opencode.exe") ||
				strings.HasSuffix(in.normReal, "/.opencode/bin/opencode") ||
				strings.HasSuffix(in.normReal, "/.opencode/bin/opencode.exe") {
				cand.Source = agentproto.BinarySourceNative
				cand.UpdateBin = in.absPath
				cand.UpdateArgs = []string{"upgrade", "--method", "curl"}
				cand.UpdateCommand = "opencode upgrade --method curl"
				if home := extractOpenCodeNativeHome(in.realPath, in.absPath); home != "" {
					cand.UpdateEnv = replaceOrSetEnv(in.baseEnv, "HOME", home)
				}
				return true
			}
		case agentproto.EngineCursor:
			if strings.HasSuffix(in.normResolved, "/.local/bin/cursor-agent") ||
				strings.HasSuffix(in.normResolved, "/.local/bin/cursor-agent.exe") ||
				strings.Contains(in.normReal, "/.local/share/cursor-agent/") ||
				strings.Contains(in.normReal, "/cursor-agent/") {
				cand.Source = agentproto.BinarySourceNative
				cand.UpdateBin = in.absPath
				cand.UpdateArgs = []string{"update"}
				cand.UpdateCommand = "cursor-agent update"
				return true
			}
		case agentproto.EngineKimi:
			if strings.Contains(in.normReal, "/uv/tools/kimi-cli/") || strings.HasSuffix(in.normResolved, "/.local/bin/kimi") {
				cand.Source = agentproto.BinarySourceNative
				if uvBin := findCommandNearOrPath("", "uv", in.mergedPath); uvBin != "" {
					cand.UpdateBin = uvBin
					cand.UpdateArgs = []string{"tool", "upgrade", "kimi-cli"}
					cand.UpdateCommand = "uv tool upgrade kimi-cli"
				}
				return true
			}
		}
	}

	// 4. Grok special handling: Homebrew cask or Grok's own `grok update`
	if in.spec.Driver == agentproto.EngineGrok {
		if hb, ok := detectHomebrewOwnership(in.realPath, in.mergedPath); ok && hb.Kind == "cask" {
			cand.Source = agentproto.BinarySourceHomebrew
			cand.HomebrewKind = hb.Kind
			cand.HomebrewName = hb.PackageName
			cand.HomebrewBin = hb.BrewBin
			cand.UpdateBin = hb.BrewBin
			cand.UpdateArgs = hb.UpdateArgs
			cand.UpdateCommand = hb.UpdateCommand
			return true
		}
		if in.npmPrefix != "" {
			cand.Source = agentproto.BinarySourceNpm
		} else {
			cand.Source = agentproto.BinarySourceNative
		}
		cand.UpdateBin = in.absPath
		cand.UpdateArgs = []string{"update"}
		cand.UpdateCommand = "grok update"
		grokEnv := removeEnvKey(in.baseEnv, "npm_config_user_agent")
		grokEnv = replaceOrSetEnv(grokEnv, "npm_config_allow_scripts", in.npmPkg)
		if grokHome := detectGrokScriptHome(in.realPath); grokHome != "" {
			grokEnv = replaceOrSetEnv(grokEnv, "GROK_HOME", grokHome)
		}
		cand.UpdateEnv = grokEnv
		return true
	}
	return false
}

func classifyExternalCLIPkgManagerOrBrew(cand *extResolvedCandidate, in extCLIOwnershipCtx) bool {
	// 5. Vite+ global
	if strings.Contains(in.normResolved, "/.vite-plus/bin/") || strings.Contains(in.normResolved, "/.local/share/vite-plus/bin/") {
		vpBin := findCommandNearOrPath("", "vp", in.mergedPath)
		cand.Source = agentproto.BinarySourceVitePlus
		cand.UpdateBin = vpBin
		cand.UpdateArgs = []string{"i", "-g", in.npmPkg}
		cand.UpdateCommand = "vp i -g " + in.npmPkg
		return true
	}

	// 6. Bun global
	if strings.Contains(in.normResolved, "/.bun/bin/") || strings.Contains(in.normReal, "/.bun/bin/") {
		bunBin := findCommandNearOrPath("", "bun", in.mergedPath)
		cand.Source = agentproto.BinarySourceBun
		cand.UpdateBin = bunBin
		cand.UpdateArgs = []string{"i", "-g", in.npmPkg + "@latest"}
		cand.UpdateCommand = "bun i -g " + in.npmPkg + "@latest"
		return true
	}

	// 7. pnpm global
	if strings.Contains(in.normResolved, "/pnpm/") || strings.Contains(in.normReal, "/pnpm/") {
		pnpmBin := findCommandNearOrPath("", "pnpm", in.mergedPath)
		cand.Source = agentproto.BinarySourcePnpm
		cand.UpdateBin = pnpmBin
		cand.UpdateArgs = []string{"add", "-g", in.npmPkg + "@latest"}
		cand.UpdateCommand = "pnpm add -g " + in.npmPkg + "@latest"
		return true
	}

	// 8. Yarn global
	if strings.Contains(in.normReal, "/yarn/") && strings.Contains(in.normReal, "/global/node_modules/") {
		yarnBin := findCommandNearOrPath("", "yarn", in.mergedPath)
		cand.Source = agentproto.BinarySourceYarn
		cand.UpdateBin = yarnBin
		cand.UpdateArgs = []string{"global", "add", in.npmPkg + "@latest"}
		cand.UpdateCommand = "yarn global add " + in.npmPkg + "@latest"
		return true
	}

	// 9. Volta shim
	if strings.TrimSuffix(filepath.Base(in.normReal), ".exe") == "volta-shim" {
		voltaBin := findCommandNearOrPath("", "volta", in.mergedPath)
		cand.Source = agentproto.BinarySourceVolta
		cand.UpdateBin = voltaBin
		cand.UpdateArgs = []string{"install", in.npmPkg + "@latest"}
		cand.UpdateCommand = "volta install " + in.npmPkg + "@latest"
		return true
	}

	// 10. npm global (`<prefix>/lib/node_modules/<pkg>/...`)
	if in.npmPrefix != "" {
		npmBin := findCommandNearOrPath(filepath.Join(in.npmPrefix, "bin", "npm"), "npm", in.mergedPath)
		cand.Source = agentproto.BinarySourceNpm
		cand.UpdateBin = npmBin
		cand.UpdateArgs = []string{"install", "-g", "--prefix", in.npmPrefix, "--allow-scripts=" + in.npmPkg, in.npmPkg + "@latest"}
		cand.UpdateCommand = "npm install -g " + in.npmPkg + "@latest"
		return true
	}

	// 11. Homebrew formula or cask
	if hb, ok := detectHomebrewOwnership(in.realPath, in.mergedPath); ok {
		cand.Source = agentproto.BinarySourceHomebrew
		cand.HomebrewBin = hb.BrewBin
		cand.HomebrewName = hb.PackageName
		cand.HomebrewKind = hb.Kind
		cand.UpdateArgs = hb.UpdateArgs
		cand.UpdateBin = hb.BrewBin
		cand.UpdateCommand = hb.UpdateCommand
		return true
	}

	// 12. Standalone Pi binary supports `pi update --self` outside foreign node_modules
	if in.spec.Driver == agentproto.EnginePi && !strings.Contains(in.normReal, "/node_modules/") && !strings.Contains(in.normResolved, "/node_modules/") {
		cand.Source = agentproto.BinarySourceNative
		cand.UpdateBin = in.absPath
		cand.UpdateArgs = []string{"update", "--self"}
		cand.UpdateCommand = "pi update --self"
		return true
	}
	return false
}

func detectExactNPMGlobalPrefix(realPath, packageName string) string {
	if packageName == "" {
		return ""
	}
	slashReal := filepath.ToSlash(realPath)
	normReal := strings.ToLower(slashReal)
	pkgLower := strings.ToLower(packageName)
	for _, infix := range []string{"/lib/node_modules/", "/node_modules/"} {
		seg := infix + pkgLower + "/"
		idx := strings.LastIndex(normReal, seg)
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

func extractOpenCodeNativeHome(paths ...string) string {
	for _, p := range paths {
		slashed := filepath.ToSlash(p)
		lower := strings.ToLower(slashed)
		for _, suffix := range []string{"/.opencode/bin/opencode", "/.opencode/bin/opencode.exe"} {
			if strings.HasSuffix(lower, suffix) {
				idx := len(slashed) - len(suffix)
				if idx == 0 {
					return "/"
				}
				return slashed[:idx]
			}
		}
	}
	return ""
}

func detectGrokScriptHome(realPath string) string {
	dir := filepath.Dir(realPath)
	dirName := strings.ToLower(filepath.Base(dir))
	base := strings.ToLower(filepath.Base(realPath))
	home := filepath.Dir(dir)
	if dirName == "downloads" && strings.HasPrefix(base, "grok-") {
		return home
	}
	if dirName == "bin" && (base == "grok" || base == "grok.exe") {
		if info, err := os.Stat(filepath.Join(home, "downloads")); err == nil && info.IsDir() {
			return home
		}
	}
	return ""
}

func removeEnvKey(env []string, key string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env))
	for _, kv := range env {
		if !strings.HasPrefix(kv, prefix) {
			out = append(out, kv)
		}
	}
	return out
}

func (s *Service) resolveExternalCLIInstallCommand(drv string, baseEnv []string, mergedPath string) (binPath string, args []string, desc string, runEnv []string, ok bool) {
	if custom, exists := s.extCLI.installCmds[drv]; exists && len(custom) > 0 {
		return custom[0], custom[1:], strings.Join(custom, " "), baseEnv, true
	}

	npmBin, npmErr := findBinaryInPath(mergedPath, "npm")
	bunBin, bunErr := findBinaryInPath(mergedPath, "bun")
	pnpmBin, pnpmErr := findBinaryInPath(mergedPath, "pnpm")
	pkgInstall := func(pkg string, allowScripts bool) (string, []string, string, []string, bool) {
		if npmErr == nil {
			if runtime.GOOS == "windows" {
				// Fresh Node/npm installs on Windows leave %APPDATA%\npm absent,
				// causing `npm install -g` to fail with ENOENT on lstat.
				if appData := envLookup(baseEnv, "APPDATA"); appData != "" {
					_ = os.MkdirAll(filepath.Join(appData, "npm"), 0o755)
				}
			}
			a := []string{"install", "-g"}
			if allowScripts {
				a = append(a, "--allow-scripts="+pkg)
			}
			a = append(a, pkg+"@latest")
			return npmBin, a, "npm install -g " + pkg + "@latest", baseEnv, true
		}
		if bunErr == nil {
			return bunBin, []string{"i", "-g", pkg + "@latest"}, "bun i -g " + pkg + "@latest", baseEnv, true
		}
		if pnpmErr == nil {
			return pnpmBin, []string{"add", "-g", pkg + "@latest"}, "pnpm add -g " + pkg + "@latest", baseEnv, true
		}
		return "", nil, "Install Node.js (npm, pnpm, or bun) first to install " + pkg + ".", nil, false
	}

	switch drv {
	case agentproto.EngineClaude:
		if runtime.GOOS != "windows" {
			if _, cErr := findBinaryInPath(mergedPath, "curl"); cErr == nil && isExecutableRegularFile("/bin/bash") {
				return "/bin/bash", []string{"-c", "curl -fsSL https://claude.ai/install.sh | bash"}, "curl -fsSL https://claude.ai/install.sh | bash", baseEnv, true
			}
		}
		return pkgInstall("@anthropic-ai/claude-code", true)

	case agentproto.EngineOpenCode:
		if runtime.GOOS != "windows" {
			if _, cErr := findBinaryInPath(mergedPath, "curl"); cErr == nil && isExecutableRegularFile("/bin/bash") {
				return "/bin/bash", []string{"-c", "curl -fsSL https://opencode.ai/install | bash -s -- --no-modify-path"}, "curl -fsSL https://opencode.ai/install | bash", baseEnv, true
			}
		}
		return pkgInstall("opencode-ai", false)

	case agentproto.EngineGrok:
		return pkgInstall("@xai-official/grok", true)

	case agentproto.EnginePi:
		return pkgInstall("@earendil-works/pi-coding-agent", false)

	case agentproto.EngineCursor:
		if runtime.GOOS != "windows" {
			if _, cErr := findBinaryInPath(mergedPath, "curl"); cErr == nil && isExecutableRegularFile("/bin/bash") {
				return "/bin/bash", []string{"-c", "curl -fsSL https://cursor.com/install | bash"}, "curl -fsSL https://cursor.com/install | bash", baseEnv, true
			}
		}
		return "", nil, "Install Cursor CLI via https://cursor.com/cli.", nil, false

	case agentproto.EngineKimi:
		if uvBin, uvErr := findBinaryInPath(mergedPath, "uv"); uvErr == nil {
			return uvBin, []string{"tool", "install", "--python", "3.13", "kimi-cli"}, "uv tool install --python 3.13 kimi-cli", baseEnv, true
		}
		if runtime.GOOS != "windows" {
			if _, cErr := findBinaryInPath(mergedPath, "curl"); cErr == nil && isExecutableRegularFile("/bin/bash") {
				return "/bin/bash", []string{"-c", "curl -LsSf https://code.kimi.com/install.sh | bash"}, "curl -LsSf https://code.kimi.com/install.sh | bash", baseEnv, true
			}
		}
		return "", nil, "Install uv or curl first to install kimi-cli.", nil, false

	default:
		return "", nil, "Unsupported CLI driver.", nil, false
	}
}

func (s *Service) lookupExternalCLILatestVersion(
	ctx context.Context,
	drv string,
	cand extResolvedCandidate,
	baseEnv []string,
	mergedPath string,
) (string, error) {
	_ = mergedPath
	spec, ok := externalCLISpecFor(drv)
	if !ok {
		return "", errors.New("unsupported driver")
	}

	// 1. Homebrew install: trust brew's formula/cask version
	if cand.Valid && cand.Source == agentproto.BinarySourceHomebrew && cand.HomebrewBin != "" && cand.HomebrewName != "" {
		ver, err := s.queryHomebrewLatestVersion(ctx, cand.HomebrewBin, cand.HomebrewName, cand.HomebrewKind == "cask", baseEnv)
		if err == nil && ver != "" {
			return ver, nil
		}
	}

	// 2. mise install: query `mise latest <tool>`
	if cand.Valid && cand.Source == agentproto.BinarySourceMise && cand.MiseBin != "" && cand.MiseTool != "" {
		probeCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
		cmd := exec.CommandContext(probeCtx, cand.MiseBin, "latest", cand.MiseTool)
		hideCmdWindow(cmd)
		cmd.Env = baseEnv
		cmd.Stdin = nil
		out, err := cmd.Output()
		cancel()
		if err == nil {
			if sv := agentproto.ParseCodexServerVersion("", strings.TrimSpace(string(out))); sv.Known {
				return sv.Raw, nil
			}
		}
	}

	// 3. Claude Code native install: query official Claude Code release channel (`latest` or `stable`)
	if drv == agentproto.EngineClaude && (!cand.Valid || cand.Source == agentproto.BinarySourceNative) {
		ch := readClaudeAutoUpdatesChannel(baseEnv)
		if ver, err := s.fetchClaudeNativeLatestVersion(ctx, ch); err == nil && ver != "" {
			return ver, nil
		} else if cand.Source == agentproto.BinarySourceNative && err != nil {
			return "", err
		}
	}

	// 4. npm package registry lookup (`@anthropic-ai/claude-code`, `@opencode/cli` / `opencode-ai`, `@xai-official/grok`, `@earendil-works/pi-coding-agent`)
	pkg := cand.NPMPackage
	if pkg == "" {
		pkg = spec.DefaultPkg
	}
	if pkg == "" {
		return "", nil
	}
	ver, err := s.fetchNPMPackageLatestVersion(ctx, pkg)
	if err != nil && drv == agentproto.EngineOpenCode && pkg == "@opencode/cli" {
		if fbVer, fbErr := s.fetchNPMPackageLatestVersion(ctx, "opencode-ai"); fbErr == nil && fbVer != "" {
			return fbVer, nil
		}
	}
	return ver, err
}

func readClaudeAutoUpdatesChannel(baseEnv []string) string {
	lookupEnv := func(key string) string {
		for i := len(baseEnv) - 1; i >= 0; i-- {
			if k, v, ok := strings.Cut(baseEnv[i], "="); ok && envKeyEquals(k, key) {
				return strings.TrimSpace(v)
			}
		}
		return strings.TrimSpace(os.Getenv(key))
	}
	home := lookupEnv("HOME")
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	claudeDir := lookupEnv("CLAUDE_CONFIG_DIR")
	if claudeDir == "" && home != "" {
		claudeDir = filepath.Join(home, ".claude")
	}
	var managedDirs []string
	switch runtime.GOOS {
	case "darwin":
		managedDirs = []string{"/Library/Application Support/ClaudeCode"}
	case "windows":
		pd := lookupEnv("PROGRAMDATA")
		if pd == "" {
			pd = `C:\ProgramData`
		}
		pf := lookupEnv("PROGRAMFILES")
		if pf == "" {
			pf = `C:\Program Files`
		}
		managedDirs = []string{filepath.Join(pd, "ClaudeCode"), filepath.Join(pf, "ClaudeCode")}
	default:
		managedDirs = []string{"/etc/claude-code"}
	}

	var paths []string
	if claudeDir != "" {
		paths = append(paths, filepath.Join(claudeDir, "settings.json"))
	}
	for _, managedDir := range managedDirs {
		paths = append(paths, filepath.Join(managedDir, "managed-settings.json"))
		if entries, err := os.ReadDir(filepath.Join(managedDir, "managed-settings.d")); err == nil {
			var names []string
			for _, e := range entries {
				name := e.Name()
				if !e.IsDir() && strings.HasSuffix(name, ".json") && !strings.HasPrefix(name, ".") {
					names = append(names, name)
				}
			}
			sort.Strings(names)
			for _, name := range names {
				paths = append(paths, filepath.Join(managedDir, "managed-settings.d", name))
			}
		}
	}

	channel := "latest"
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var doc struct {
			AutoUpdatesChannel string `json:"autoUpdatesChannel"`
		}
		if pathfmt.UnmarshalLenientJSON(data, &doc) == nil {
			switch strings.ToLower(strings.TrimSpace(doc.AutoUpdatesChannel)) {
			case "stable":
				channel = "stable"
			case "latest":
				channel = "latest"
			}
		}
	}
	return channel
}

func (s *Service) fetchClaudeNativeLatestVersion(ctx context.Context, channel string) (string, error) {
	if channel != "stable" {
		channel = "latest"
	}
	reqCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	endpoint := s.effectiveClaudeReleasesURL() + "/" + channel
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	resp, err := s.httpClientOrDefault().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("Claude release feed returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		return "", err
	}
	ver := strings.TrimSpace(string(body))
	if !strictPlainSemverRegex.MatchString(ver) {
		return "", fmt.Errorf("unexpected Claude release version %q", ver)
	}
	return ver, nil
}

func (s *Service) fetchNPMPackageLatestVersion(ctx context.Context, pkgName string) (string, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	escaped := strings.ReplaceAll(url.PathEscape(pkgName), "%40", "@")
	endpoint := s.effectiveNPMRegistryURL() + "/" + escaped + "/latest"
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/vnd.npm.install-v1+json, application/json")
	resp, err := s.httpClientOrDefault().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("npm registry returned HTTP %d for %s", resp.StatusCode, pkgName)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return "", err
	}
	var doc struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return "", err
	}
	sv := agentproto.ParseCodexServerVersion("", strings.TrimSpace(doc.Version))
	if !sv.Known {
		return "", fmt.Errorf("npm registry did not return a valid version for %s", pkgName)
	}
	return sv.Raw, nil
}

func (s *Service) probeExternalCLIVersionCached(ctx context.Context, execPath, realPath string, env []string) (agentproto.Semver, bool) {
	fpKey, ok := buildAgyFingerprintKey(execPath, realPath)
	if !ok {
		return agentproto.Semver{}, false
	}

	if cached, hit := s.extCLI.probes.Get(fpKey); hit {
		sv := agentproto.ParseCodexServerVersion("", cached.VersionRaw)
		if sv.Known {
			return sv, true
		}
	}

	if ctx == nil {
		ctx = context.Background()
	}
	timeout := externalCLIProbeTimeout
	if runtime.GOOS == "windows" && timeout < 15*time.Second {
		timeout = 15 * time.Second
	}
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	cmd := exec.CommandContext(probeCtx, execPath, "--version")
	hideCmdWindow(cmd)
	cmd.Stdin = nil
	if len(env) > 0 {
		cmd.Env = replaceOrSetEnv(env, "MISE_OFFLINE", "1")
	} else {
		cmd.Env = replaceOrSetEnv(os.Environ(), "MISE_OFFLINE", "1")
	}
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	runErr := cmd.Run()
	cancel()
	if runErr != nil {
		return agentproto.Semver{}, false
	}
	sv := agentproto.ParseCodexServerVersion("", out.String())
	if !sv.Known {
		return agentproto.Semver{}, false
	}

	s.extCLI.probes.Put(fpKey, persistedAgyProbe{
		RealPath:   realPath,
		VersionRaw: sv.Raw,
	})
	return sv, true
}

func (s *Service) invalidateAllExtCLIProbeCache() {
	s.extCLI.probes.Clear()
}

func (s *Service) buildExternalCLIStateLocked(ctx context.Context, drv string, baseEnv []string, mergedPath string) agentproto.ProviderBinaryState {
	rt := s.extCLI.runtimes[drv]
	if rt == nil {
		return agentproto.ProviderBinaryState{Driver: drv, Phase: agentproto.BinaryPhaseIdle}
	}
	cfg := rt.Config
	cfg.UpdatePolicy = s.extCLI.updatePolicy
	cfg.CheckIntervalHours = s.extCLI.checkIntervalHrs

	cand := s.resolveExternalCLICandidate(ctx, drv, cfg, baseEnv, mergedPath)
	_, _, _, _, canInstall := s.resolveExternalCLIInstallCommand(drv, baseEnv, mergedPath)
	removePlan := removalPlanForExternalCLI(drv, cand, baseEnv, mergedPath)

	latestVer := rt.CachedLatest
	updateAvail := false
	if latestVer != "" && cand.Valid && cand.VersionRaw != "" {
		updateAvail = compareSemverStrings(cand.VersionRaw, latestVer) < 0
	}
	canUpdate := cand.Valid && updateAvail && cand.UpdateBin != "" && len(cand.UpdateArgs) > 0

	phase := rt.Phase
	if phase == "" {
		phase = agentproto.BinaryPhaseIdle
	}

	errKind := rt.ErrorKind
	errDetail := rt.ErrorDetail
	if !cand.Valid && cand.ErrorKind != "" && errKind == "" && !isBinaryPhaseActive(phase) {
		errKind = cand.ErrorKind
		errDetail = cand.ErrorDetail
	}

	compat := "unavailable"
	authStatus := ""
	if cand.Valid {
		compat = "supported"
		if drv != agentproto.EngineClaude {
			authStatus = detectExternalCLIAuthStatus(drv, baseEnv)
		}
	}

	return agentproto.ProviderBinaryState{
		Driver:             drv,
		Config:             cfg,
		Installed:          cand.Valid,
		ExecutablePath:     cand.ExecutablePath,
		RealExecutablePath: cand.RealPath,
		Source:             cand.Source,
		InstalledVersion:   cand.VersionRaw,
		AuthStatus:         authStatus,
		Compatibility:      compat,
		LatestVersion:      latestVer,
		UpdateAvailable:    updateAvail,
		UpdateCommand:      cand.UpdateCommand,
		CanInstallManaged:  canInstall && cfg.Mode != agentproto.BinaryModeCustom,
		CanUpdate:          canUpdate,
		CanRemoveManaged:   false,
		CanRemove:          removePlan.valid() && cfg.Mode != agentproto.BinaryModeCustom,
		RemoveCommand:      removePlan.Command,
		RemoveBin:          removePlan.Bin,
		RemoveArgs:         removePlan.Args,
		RemoveEnv:          removePlan.Env,
		RemovePaths:        removePlan.Paths,
		ActiveSessionCount: s.activeTurnCountForEngine(drv),
		Phase:              phase,
		OperationID:        rt.OperationID,
		TargetVersion:      rt.TargetVersion,
		ProgressLine:       rt.ProgressLine,
		ErrorKind:          errKind,
		ErrorDetail:        errDetail,
		LastCheckedAt:      rt.LastCheckedAt,
	}
}

func (s *Service) maybeBroadcastExternalCLIState(st agentproto.ProviderBinaryState) {
	if s.extCLI.onStateChanged == nil || st.Driver == "" {
		return
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return
	}
	encoded := string(raw)
	s.extCLI.mu.Lock()
	if s.extCLI.lastBroadcast[st.Driver] == encoded {
		s.extCLI.mu.Unlock()
		return
	}
	s.extCLI.lastBroadcast[st.Driver] = encoded
	cb := s.extCLI.onStateChanged
	s.extCLI.mu.Unlock()
	cb(st)
	if st.Driver == agentproto.EngineClaude && (st.Phase == "" || st.Phase == agentproto.BinaryPhaseIdle) {
		s.claude.mu.Lock()
		changed := s.claude.cachedProbe == nil || s.claude.cachedProbe.Installed != st.Installed || strings.TrimSpace(s.claude.cachedProbe.BinaryPath) != strings.TrimSpace(st.ExecutablePath)
		s.claude.mu.Unlock()
		if changed {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), claudeProbeTimeout)
				defer cancel()
				_, _ = s.RefreshClaudeStatus(ctx, true)
			}()
		}
	}
}
