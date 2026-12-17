//go:build !ios && !android

package agentsvc

import (
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"strings"
)

// PackageOwnershipSpec configures shared package-manager ownership detection for an installed CLI binary.
type PackageOwnershipSpec struct {
	ResolvedPath       string
	RealPath           string
	MergedPath         string
	MiseTool           string
	MiseUpgradeAllowed bool
	NPMPackage         string
	NPMRegistryURL     string
	NPMAllowScripts    bool
	HomebrewFirst      bool
	SkipMise           bool
}

// PackageOwnershipResult describes the package manager (if any) owning a resolved binary.
type PackageOwnershipResult struct {
	Matched       bool
	Source        string
	UpdateCommand string
	UpdateBin     string
	UpdateArgs    []string
	HomebrewKind  string
	HomebrewName  string
	HomebrewBin   string
	MiseBin       string
	MiseTool      string
	NPMPackage    string
}

func detectMiseOwnership(resolvedPath, realPath, mergedPath, miseTool string, upgradeAllowed bool) (PackageOwnershipResult, bool) {
	normResolved := filepath.ToSlash(strings.ToLower(resolvedPath))
	normReal := filepath.ToSlash(strings.ToLower(realPath))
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
	nodeUnderMise := strings.Contains(normReal, "/mise/installs/node/")
	looksMise := isMiseShim ||
		(customMiseMatch && !nodeUnderMise) ||
		(strings.Contains(normReal, "/mise/installs/") && !nodeUnderMise) ||
		strings.Contains(normResolved, "/mise/shims/") ||
		strings.Contains(normResolved, "/mise/command-wrappers/")
	if !looksMise {
		return PackageOwnershipResult{}, false
	}
	res := PackageOwnershipResult{
		Matched: true,
		Source:  agentproto.BinarySourceMise,
	}
	if upgradeAllowed && strings.TrimSpace(miseTool) != "" {
		miseBin := findCommandNearOrPath("", "mise", mergedPath)
		res.MiseBin = miseBin
		res.MiseTool = miseTool
		res.UpdateBin = miseBin
		res.UpdateArgs = []string{"upgrade", miseTool}
		res.UpdateCommand = "mise upgrade " + miseTool
	}
	return res, true
}

func detectHomebrewResult(realPath, mergedPath string) (PackageOwnershipResult, bool) {
	hb, ok := detectHomebrewOwnership(realPath, mergedPath)
	if !ok {
		return PackageOwnershipResult{}, false
	}
	return PackageOwnershipResult{
		Matched:       true,
		Source:        agentproto.BinarySourceHomebrew,
		UpdateCommand: hb.UpdateCommand,
		UpdateBin:     hb.BrewBin,
		UpdateArgs:    hb.UpdateArgs,
		HomebrewKind:  hb.Kind,
		HomebrewName:  hb.PackageName,
		HomebrewBin:   hb.BrewBin,
	}, true
}

// DetectPackageManagerOwnership classifies whether a resolved CLI binary is owned by
// Homebrew, mise, Vite+, Bun, pnpm, Yarn, Volta, or npm global installation.
func DetectPackageManagerOwnership(spec PackageOwnershipSpec) PackageOwnershipResult {
	normResolved := filepath.ToSlash(strings.ToLower(spec.ResolvedPath))
	normReal := filepath.ToSlash(strings.ToLower(spec.RealPath))

	if spec.HomebrewFirst {
		if hb, ok := detectHomebrewResult(spec.RealPath, spec.MergedPath); ok {
			return hb
		}
	}
	if !spec.SkipMise {
		if m, ok := detectMiseOwnership(spec.ResolvedPath, spec.RealPath, spec.MergedPath, spec.MiseTool, spec.MiseUpgradeAllowed); ok {
			return m
		}
	}

	pkg := strings.TrimSpace(spec.NPMPackage)
	if pkg == "" {
		pkg = nodeModulePackageNameFromPath(spec.RealPath)
	}
	npmPrefix := ""
	if pkg != "" {
		npmPrefix = detectExactNPMGlobalPrefix(spec.RealPath, pkg)
	}

	// Vite+ global
	if strings.Contains(normResolved, "/.vite-plus/bin/") || strings.Contains(normResolved, "/.local/share/vite-plus/bin/") {
		res := PackageOwnershipResult{Matched: true, Source: agentproto.BinarySourceVitePlus, NPMPackage: pkg}
		if pkg != "" {
			res.UpdateBin = findCommandNearOrPath("", "vp", spec.MergedPath)
			res.UpdateArgs = []string{"i", "-g", pkg}
			res.UpdateCommand = "vp i -g " + pkg
		}
		return res
	}
	// Bun global
	if strings.Contains(normResolved, "/.bun/bin/") || strings.Contains(normReal, "/.bun/bin/") {
		res := PackageOwnershipResult{Matched: true, Source: agentproto.BinarySourceBun, NPMPackage: pkg}
		if pkg != "" {
			res.UpdateBin = findCommandNearOrPath("", "bun", spec.MergedPath)
			res.UpdateArgs = []string{"i", "-g", pkg + "@latest"}
			res.UpdateCommand = "bun i -g " + pkg + "@latest"
		}
		return res
	}
	// pnpm global
	if strings.Contains(normResolved, "/pnpm/") || strings.Contains(normReal, "/pnpm/") {
		res := PackageOwnershipResult{Matched: true, Source: agentproto.BinarySourcePnpm, NPMPackage: pkg}
		if pkg != "" {
			res.UpdateBin = findCommandNearOrPath("", "pnpm", spec.MergedPath)
			res.UpdateArgs = []string{"add", "-g", pkg + "@latest"}
			res.UpdateCommand = "pnpm add -g " + pkg + "@latest"
		}
		return res
	}
	// Yarn global
	if strings.Contains(normReal, "/yarn/") && strings.Contains(normReal, "/global/node_modules/") {
		res := PackageOwnershipResult{Matched: true, Source: agentproto.BinarySourceYarn, NPMPackage: pkg}
		if pkg != "" {
			res.UpdateBin = findCommandNearOrPath("", "yarn", spec.MergedPath)
			res.UpdateArgs = []string{"global", "add", pkg + "@latest"}
			res.UpdateCommand = "yarn global add " + pkg + "@latest"
		}
		return res
	}
	// Volta shim
	if strings.TrimSuffix(filepath.Base(normReal), ".exe") == "volta-shim" {
		voltaPkg := pkg
		if voltaPkg == "" {
			voltaPkg = filepath.Base(spec.ResolvedPath)
		}
		res := PackageOwnershipResult{Matched: true, Source: agentproto.BinarySourceVolta, NPMPackage: pkg}
		if voltaPkg != "" {
			res.UpdateBin = findCommandNearOrPath("", "volta", spec.MergedPath)
			res.UpdateArgs = []string{"install", voltaPkg + "@latest"}
			res.UpdateCommand = "volta install " + voltaPkg + "@latest"
		}
		return res
	}
	// npm global (`<prefix>/lib/node_modules/<pkg>/...` or `<prefix>/node_modules/<pkg>/...`)
	if npmPrefix != "" && pkg != "" {
		npmBin := findCommandNearDirs([]string{filepath.Join(npmPrefix, "bin"), npmPrefix}, "", "npm", spec.MergedPath)
		args := []string{"install", "-g", "--prefix", npmPrefix}
		if spec.NPMAllowScripts {
			args = append(args, "--allow-scripts="+pkg)
		}
		cmdDesc := "npm install -g "
		if reg := strings.TrimSpace(spec.NPMRegistryURL); reg != "" {
			args = append(args, "--registry="+reg)
			cmdDesc += "--registry=" + reg + " "
		}
		args = append(args, pkg+"@latest")
		cmdDesc += pkg + "@latest"
		return PackageOwnershipResult{
			Matched:       true,
			Source:        agentproto.BinarySourceNpm,
			UpdateCommand: cmdDesc,
			UpdateBin:     npmBin,
			UpdateArgs:    args,
			NPMPackage:    pkg,
		}
	}

	if !spec.HomebrewFirst {
		if hb, ok := detectHomebrewResult(spec.RealPath, spec.MergedPath); ok {
			return hb
		}
	}
	return PackageOwnershipResult{}
}

// PinPnpmLatestVersion replaces a trailing `@latest` spec with a resolved version string
// so pnpm bypasses short metadata TTL caches during upgrades.
func PinPnpmLatestVersion(source, latestVer string, args []string, cmdDesc string) ([]string, string) {
	pinnedVer := strings.TrimSpace(latestVer)
	if source != agentproto.BinarySourcePnpm || pinnedVer == "" || len(args) == 0 {
		return args, cmdDesc
	}
	last := args[len(args)-1]
	if !strings.HasSuffix(last, "@latest") {
		return args, cmdDesc
	}
	pinned := strings.TrimSuffix(last, "@latest") + "@" + pinnedVer
	out := append([]string(nil), args...)
	out[len(out)-1] = pinned
	return out, strings.Replace(cmdDesc, last, pinned, 1)
}
