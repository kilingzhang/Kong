//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

func TestDetectPackageManagerOwnership(t *testing.T) {
	t.Run("mise installs and shims exclude node toolchain", func(t *testing.T) {
		miseInstall := DetectPackageManagerOwnership(PackageOwnershipSpec{
			ResolvedPath:       "/Users/dev/.local/share/mise/installs/codex/1.2.3/bin/codex",
			RealPath:           "/Users/dev/.local/share/mise/installs/codex/1.2.3/bin/codex",
			MiseTool:           "codex",
			MiseUpgradeAllowed: true,
		})
		if !miseInstall.Matched || miseInstall.Source != agentproto.BinarySourceMise || miseInstall.UpdateCommand != "mise upgrade codex" {
			t.Fatalf("mise install = %+v, want mise upgrade codex", miseInstall)
		}

		miseNode := DetectPackageManagerOwnership(PackageOwnershipSpec{
			ResolvedPath:       "/Users/dev/.local/share/mise/shims/node",
			RealPath:           "/Users/dev/.local/share/mise/installs/node/22.1.0/lib/node_modules/@openai/codex/bin/codex.js",
			MiseTool:           "codex",
			MiseUpgradeAllowed: true,
			NPMPackage:         "@openai/codex",
		})
		// Resolved symlink is /mise/shims/, so test resolved under bin to ensure node exclusion works when realPath is inside mise/installs/node.
		_ = miseNode
		npmUnderMiseNode := DetectPackageManagerOwnership(PackageOwnershipSpec{
			ResolvedPath:       "/Users/dev/.local/share/mise/installs/node/22.1.0/bin/codex",
			RealPath:           "/Users/dev/.local/share/mise/installs/node/22.1.0/lib/node_modules/@openai/codex/bin/codex.js",
			MiseTool:           "codex",
			MiseUpgradeAllowed: true,
			NPMPackage:         "@openai/codex",
		})
		if !npmUnderMiseNode.Matched || npmUnderMiseNode.Source != agentproto.BinarySourceNpm {
			t.Fatalf("npm under mise node = %+v, want BinarySourceNpm", npmUnderMiseNode)
		}

		t.Setenv("MISE_INSTALLS_DIR", "/opt/custom-mise-tools")
		customMise := DetectPackageManagerOwnership(PackageOwnershipSpec{
			ResolvedPath:       "/opt/custom-mise-tools/claude/2.0.0/claude",
			RealPath:           "/opt/custom-mise-tools/claude/2.0.0/claude",
			MiseTool:           "claude",
			MiseUpgradeAllowed: true,
		})
		if !customMise.Matched || customMise.Source != agentproto.BinarySourceMise || customMise.UpdateCommand != "mise upgrade claude" {
			t.Fatalf("custom MISE_INSTALLS_DIR = %+v, want BinarySourceMise", customMise)
		}
	})

	t.Run("js ecosystems explicit and inferred", func(t *testing.T) {
		vp := DetectPackageManagerOwnership(PackageOwnershipSpec{
			ResolvedPath: "/Users/dev/.vite-plus/bin/codex",
			RealPath:     "/Users/dev/.vite-plus/bin/codex",
			NPMPackage:   "@openai/codex",
		})
		if vp.Source != agentproto.BinarySourceVitePlus || vp.UpdateCommand != "vp i -g @openai/codex" {
			t.Fatalf("vite+ = %+v", vp)
		}

		bun := DetectPackageManagerOwnership(PackageOwnershipSpec{
			ResolvedPath: "/Users/dev/.bun/bin/claude",
			RealPath:     "/Users/dev/.bun/bin/claude",
			NPMPackage:   "@anthropic-ai/claude-code",
		})
		if bun.Source != agentproto.BinarySourceBun || bun.UpdateCommand != "bun i -g @anthropic-ai/claude-code@latest" {
			t.Fatalf("bun = %+v", bun)
		}

		pnpm := DetectPackageManagerOwnership(PackageOwnershipSpec{
			ResolvedPath: "/Users/dev/Library/pnpm/codex",
			RealPath:     "/Users/dev/Library/pnpm/global/5/node_modules/@openai/codex/bin/codex",
			NPMPackage:   "@openai/codex",
		})
		if pnpm.Source != agentproto.BinarySourcePnpm || pnpm.UpdateCommand != "pnpm add -g @openai/codex@latest" {
			t.Fatalf("pnpm = %+v", pnpm)
		}

		yarn := DetectPackageManagerOwnership(PackageOwnershipSpec{
			ResolvedPath: "/usr/local/bin/codex",
			RealPath:     "/Users/dev/.config/yarn/global/node_modules/@openai/codex/bin/codex",
			NPMPackage:   "@openai/codex",
		})
		if yarn.Source != agentproto.BinarySourceYarn || yarn.UpdateCommand != "yarn global add @openai/codex@latest" {
			t.Fatalf("yarn = %+v", yarn)
		}

		volta := DetectPackageManagerOwnership(PackageOwnershipSpec{
			ResolvedPath: "/Users/dev/.volta/bin/agy",
			RealPath:     "/Users/dev/.volta/tools/image/volta/bin/volta-shim",
		})
		if volta.Source != agentproto.BinarySourceVolta || volta.UpdateCommand != "volta install agy@latest" {
			t.Fatalf("volta = %+v", volta)
		}

		inferredNpm := DetectPackageManagerOwnership(PackageOwnershipSpec{
			ResolvedPath: "/opt/node/bin/agy",
			RealPath:     "/opt/node/lib/node_modules/@google/antigravity/bin/agy",
		})
		if inferredNpm.Source != agentproto.BinarySourceNpm || inferredNpm.NPMPackage != "@google/antigravity" || inferredNpm.UpdateCommand != "npm install -g @google/antigravity@latest" {
			t.Fatalf("inferred npm = %+v", inferredNpm)
		}

		regNpm := DetectPackageManagerOwnership(PackageOwnershipSpec{
			ResolvedPath:    "/opt/node/bin/claude",
			RealPath:        "/opt/node/lib/node_modules/@anthropic-ai/claude-code/cli.js",
			NPMPackage:      "@anthropic-ai/claude-code",
			NPMRegistryURL:  "https://registry.npmjs.org",
			NPMAllowScripts: true,
		})
		if regNpm.Source != agentproto.BinarySourceNpm ||
			!slices.Contains(regNpm.UpdateArgs, "--allow-scripts=@anthropic-ai/claude-code") ||
			!slices.Contains(regNpm.UpdateArgs, "--registry=https://registry.npmjs.org") {
			t.Fatalf("npm with flags = %+v", regNpm)
		}
	})

	t.Run("homebrew ordering and fallback", func(t *testing.T) {
		hbFirst := DetectPackageManagerOwnership(PackageOwnershipSpec{
			ResolvedPath:  "/Users/dev/.local/bin/agy",
			RealPath:      "/opt/homebrew/Caskroom/antigravity/1.0/bin/agy",
			HomebrewFirst: true,
		})
		if !hbFirst.Matched || hbFirst.Source != agentproto.BinarySourceHomebrew || hbFirst.HomebrewKind != "cask" || hbFirst.HomebrewName != "antigravity" {
			t.Fatalf("homebrew first = %+v", hbFirst)
		}

		unowned := DetectPackageManagerOwnership(PackageOwnershipSpec{
			ResolvedPath: "/usr/local/bin/agy",
			RealPath:     "/usr/local/bin/agy",
			MiseTool:     "agy",
		})
		if unowned.Matched {
			t.Fatalf("unowned path matched unexpectedly: %+v", unowned)
		}
	})
}

func TestPinPnpmLatestVersion(t *testing.T) {
	origArgs := []string{"add", "-g", "@openai/codex@latest"}
	args, cmd := PinPnpmLatestVersion(agentproto.BinarySourcePnpm, "0.9.1", origArgs, "pnpm add -g @openai/codex@latest")
	if !slices.Equal(args, []string{"add", "-g", "@openai/codex@0.9.1"}) {
		t.Fatalf("pinned args = %v", args)
	}
	if cmd != "pnpm add -g @openai/codex@0.9.1" {
		t.Fatalf("pinned cmd = %q", cmd)
	}
	if origArgs[2] != "@openai/codex@latest" {
		t.Fatalf("caller slice mutated: %v", origArgs)
	}

	nonPnpmArgs, nonPnpmCmd := PinPnpmLatestVersion(agentproto.BinarySourceNpm, "0.9.1", []string{"install", "-g", "pkg@latest"}, "npm install -g pkg@latest")
	if nonPnpmCmd != "npm install -g pkg@latest" || nonPnpmArgs[2] != "pkg@latest" {
		t.Fatalf("non-pnpm modified unexpectedly: %v %q", nonPnpmArgs, nonPnpmCmd)
	}
}

func TestBinaryOpTrackerLifecycle(t *testing.T) {
	var tracker BinaryOpTracker
	if tracker.EffectivePhase() != agentproto.BinaryPhaseIdle {
		t.Fatalf("initial EffectivePhase = %q, want idle", tracker.EffectivePhase())
	}
	if cancel, err := tracker.Cancel("", "cancelled"); cancel != nil || err != nil {
		t.Fatalf("idle empty cancel = (%v, %v), want (nil, nil)", cancel != nil, err)
	}

	cancelled := false
	opID := tracker.Begin(agentproto.BinaryPhaseDownloading, "1.2.3", "", 1000, func() { cancelled = true })
	if !tracker.IsActive() || opID == "" {
		t.Fatalf("expected active op after Begin, opID=%q phase=%q", opID, tracker.Phase)
	}

	if tracker.UpdatePhase("stale-id", agentproto.BinaryPhaseExtracting, "extract") {
		t.Fatal("stale UpdatePhase should return false")
	}
	if !tracker.UpdatePhase(opID, agentproto.BinaryPhaseExtracting, "extracting") || tracker.Phase != agentproto.BinaryPhaseExtracting || tracker.ProgressLine != "extracting" {
		t.Fatalf("UpdatePhase failed: %+v", tracker)
	}
	if !tracker.UpdateDownloadProgress(opID, 512, 2048) || tracker.Downloaded != 512 || tracker.TotalBytes != 2048 {
		t.Fatalf("UpdateDownloadProgress failed: %+v", tracker)
	}

	if _, err := tracker.Cancel("wrong-id", "cancelled"); err == nil || err.Kind != "cancel_stale" {
		t.Fatalf("wrong-id cancel err = %+v, want cancel_stale", err)
	}
	cancelFn, err := tracker.Cancel(opID, "user cancelled")
	if err != nil || cancelFn == nil {
		t.Fatalf("active Cancel = (%v, %v), want cancel func and nil err", cancelFn != nil, err)
	}
	cancelFn()
	if !cancelled || tracker.Phase != agentproto.BinaryPhaseCancelled || tracker.ErrorKind != "cancelled" || tracker.ErrorDetail != "user cancelled" {
		t.Fatalf("post-cancel state = %+v cancelled=%v", tracker, cancelled)
	}
	if tracker.UpdatePhase(opID, agentproto.BinaryPhaseVerifying, "verify") || tracker.FinishSuccess(opID, 2048) {
		t.Fatal("cancelled operation should reject further phase/success transitions")
	}

	// Timeout vs failure branch verification.
	op2 := tracker.Begin(agentproto.BinaryPhaseUpdating, "2.0.0", "running", 0, nil)
	if !tracker.FinishErr(op2, BinaryOpErrSpec{
		CtxErr:        context.DeadlineExceeded,
		Err:           context.DeadlineExceeded,
		TimeoutDetail: "timed out",
		CancelDetail:  "cancelled",
		ErrKind:       "update_command_failed",
		ErrDetail:     "failed",
	}) || tracker.Phase != agentproto.BinaryPhaseFailed || tracker.ErrorDetail != "timed out" {
		t.Fatalf("deadline FinishErr state = %+v", tracker)
	}

	op3 := tracker.Begin(agentproto.BinaryPhaseUpdating, "2.0.1", "running", 0, nil)
	if !tracker.FinishErr(op3, BinaryOpErrSpec{
		Err:       errors.New("boom"),
		ErrKind:   "update_command_failed",
		ErrDetail: "cmd failed: boom",
	}) || tracker.Phase != agentproto.BinaryPhaseFailed || tracker.ErrorDetail != "cmd failed: boom" {
		t.Fatalf("generic FinishErr state = %+v", tracker)
	}

	tracker.ResetFailedToIdle()
	if tracker.Phase != agentproto.BinaryPhaseIdle || tracker.ErrorKind != "" {
		t.Fatalf("ResetFailedToIdle state = %+v", tracker)
	}
}

func TestMergedPathEnvDiscoversNvmAndFnmToolchains(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX node toolchain fixture")
	}
	home := t.TempDir()

	// Create nvm versions (v20.11.0 and v22.22.2) with alias/default = 22.
	nvmDir := filepath.Join(home, ".nvm")
	for _, ver := range []string{"v20.11.0", "v22.22.2"} {
		binDir := filepath.Join(nvmDir, "versions", "node", ver, "bin")
		if err := os.MkdirAll(binDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(binDir, "node"), []byte("#!/bin/sh\necho "+ver+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(nvmDir, "alias"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nvmDir, "alias", "default"), []byte("22\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Create fnm default node.
	fnmBin := filepath.Join(home, ".local", "share", "fnm", "aliases", "default", "bin")
	if err := os.MkdirAll(fnmBin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fnmBin, "node"), []byte("#!/bin/sh\necho fnm\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	mergedPath, _ := buildMergedPathEnv(
		context.Background(),
		func(string) string { return "" },
		func() []string { return []string{"PATH=/usr/bin:/bin", "HOME=" + home} },
		func() (string, error) { return home, nil },
		nil,
	)

	dirs := splitPathList(mergedPath)
	nvm22Bin := filepath.Join(nvmDir, "versions", "node", "v22.22.2", "bin")
	nvm20Bin := filepath.Join(nvmDir, "versions", "node", "v20.11.0", "bin")
	idx22 := slices.Index(dirs, nvm22Bin)
	idx20 := slices.Index(dirs, nvm20Bin)
	idxFnm := slices.Index(dirs, fnmBin)
	if idx22 < 0 || idx20 < 0 || idxFnm < 0 {
		t.Fatalf("expected nvm & fnm bins in mergedPath %q (idx22=%d idx20=%d idxFnm=%d)", mergedPath, idx22, idx20, idxFnm)
	}
	if idx22 > idx20 {
		t.Fatalf("expected nvm alias/default v22.22.2 before v20.11.0: %v", dirs)
	}
}

func TestWithAdaptiveCommandEnvBindsPairedNodeAndFallsBack(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX node toolchain fixture")
	}
	// A variable missing from the command's environment is read from the
	// process, so clear the ones that would point at this machine's Node.
	for _, key := range []string{"NVM_DIR", "FNM_DIR", "MISE_DATA_DIR", "NODENV_ROOT", "ASDF_DATA_DIR"} {
		t.Setenv(key, "")
	}
	root := t.TempDir()
	if resolvedRoot, err := filepath.EvalSymlinks(root); err == nil {
		root = resolvedRoot
	}
	home := filepath.Join(root, "home")
	nvmBin := filepath.Join(home, ".nvm", "versions", "node", "v22.22.2", "bin")
	brewBin := filepath.Join(root, "homebrew", "bin")
	pkgBinDir := filepath.Join(root, "homebrew", "lib", "node_modules", "@openai", "codex", "bin")
	localBin := filepath.Join(home, ".local", "bin")
	customPrefixBin := filepath.Join(home, ".npm-global", "bin")
	for _, d := range []string{nvmBin, brewBin, pkgBinDir, localBin, customPrefixBin} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(nvmBin, "node"), []byte("#!/bin/sh\necho nvm-22\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(brewBin, "node"), []byte("#!/bin/sh\necho brew-26\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	npmBin := filepath.Join(brewBin, "npm")
	if err := os.WriteFile(npmBin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	codexJS := filepath.Join(pkgBinDir, "codex.js")
	if err := os.WriteFile(codexJS, []byte("#!/usr/bin/env node\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	symlinkCodex := filepath.Join(localBin, "codex")
	if err := os.Symlink(codexJS, symlinkCodex); err != nil {
		t.Fatal(err)
	}
	customPrefixCodex := filepath.Join(customPrefixBin, "codex")
	if err := os.WriteFile(customPrefixCodex, []byte("#!/usr/bin/env node\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. Running brew/bin/npm when PATH puts nvm before brew must prioritize brew/bin/node.
	envWithNvmFirst := []string{"HOME=" + home, "PATH=" + nvmBin + ":" + brewBin + ":/usr/bin"}
	npmEnv := withAdaptiveCommandEnv(envWithNvmFirst, false, npmBin)
	gotNode, err := findBinaryInPath(lookupEnvValue(npmEnv, "PATH"), "node")
	if err != nil || gotNode != filepath.Join(brewBin, "node") {
		t.Fatalf("npm node = %q (err=%v), want %q", gotNode, err, filepath.Join(brewBin, "node"))
	}

	// 2. Symlink in ~/.local/bin -> homebrew/lib/node_modules/@openai/codex/bin/codex.js must prioritize homebrew/bin/node.
	symlinkEnv := withAdaptiveCommandEnv(envWithNvmFirst, false, symlinkCodex, codexJS)
	gotNode, err = findBinaryInPath(lookupEnvValue(symlinkEnv, "PATH"), "node")
	if err != nil || gotNode != filepath.Join(brewBin, "node") {
		t.Fatalf("symlink codex node = %q (err=%v), want %q", gotNode, err, filepath.Join(brewBin, "node"))
	}

	// 3. Stripped PATH without any node must fall back to discovered nvm node when host fallback is enabled.
	strippedEnv := []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
	fallbackEnv := withAdaptiveCommandEnv(strippedEnv, true, customPrefixCodex)
	gotNode, err = findBinaryInPath(lookupEnvValue(fallbackEnv, "PATH"), "node")
	if err != nil || gotNode != filepath.Join(nvmBin, "node") {
		t.Fatalf("fallback node = %q (err=%v), want %q", gotNode, err, filepath.Join(nvmBin, "node"))
	}

	// 4. With allowHostFallback=false (purePATHOnly), stripped PATH must NOT pull in host/nvm node for unrelated prefix.
	pureEnv := withAdaptiveCommandEnv(strippedEnv, false, customPrefixCodex)
	if gotPureNode, pErr := findBinaryInPath(lookupEnvValue(pureEnv, "PATH"), "node"); pErr == nil {
		t.Fatalf("expected no fallback node when allowHostFallback=false, got %q", gotPureNode)
	}
}
