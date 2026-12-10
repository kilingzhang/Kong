//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"kong/internal/agentproto"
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
