package daemonctl

import (
	"context"
	"kong/internal/kongproto"
	"kong/internal/pathfmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func stageTreeFixture(t *testing.T) (Config, string) {
	t.Helper()
	root := t.TempDir()
	cfg, err := ResolveConfig(Config{StateDir: filepath.Join(root, "state")})
	if err != nil {
		t.Fatal(err)
	}
	contents := filepath.Join(root, "Kong.app", "Contents")
	exe := filepath.Join(contents, "MacOS", "Kong")
	if err := pathfmt.WriteFileAtomic(exe, []byte("host-bin"), 0755); err != nil {
		t.Fatal(err)
	}
	resource := filepath.Join(contents, "Resources", "libRuntimeFixture.dylib")
	if err := pathfmt.WriteFileAtomic(resource, []byte("dylib-fixture"), 0755); err != nil {
		t.Fatal(err)
	}
	return cfg, exe
}

func stageFixture(t *testing.T) (Config, string) {
	t.Helper()
	root := t.TempDir()
	cfg, err := ResolveConfig(Config{StateDir: filepath.Join(root, "state")})
	if err != nil {
		t.Fatal(err)
	}
	contents := filepath.Join(root, "Kong.app", "Contents")
	exe := filepath.Join(contents, "MacOS", "Kong")
	running, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(running)
	if err != nil {
		t.Fatal(err)
	}
	if err := pathfmt.WriteFileAtomic(exe, data, 0755); err != nil {
		t.Fatal(err)
	}
	resource := filepath.Join(contents, "Resources", "libRuntimeFixture.dylib")
	if err := os.MkdirAll(filepath.Dir(resource), 0755); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "darwin" && exec.Command("/usr/bin/clang", "--version").Run() == nil {
		cmd := exec.Command("/usr/bin/clang", "-dynamiclib", "-x", "c", "-o", resource, "-")
		cmd.Stdin = strings.NewReader("int fixture_value(void) { return 7; }\n")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build native fixture: %v: %s", err, out)
		}
	} else if runtime.GOOS == "darwin" {
		if err := pathfmt.WriteFileAtomic(resource, data, 0755); err != nil {
			t.Fatal(err)
		}
	} else {
		if err := os.WriteFile(resource, []byte("fixture"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := pathfmt.WriteFileAtomic(filepath.Join(contents, "Resources", "AppIcon.icns"), []byte("icns-fixture"), 0644); err != nil {
		t.Fatal(err)
	}
	return cfg, exe
}
func TestHelperRuntimeSelectionPreservesNativeTrees(t *testing.T) {
	t.Parallel()
	cfg, exe := stageTreeFixture(t)
	_ = cfg
	contents := filepath.Dir(filepath.Dir(exe))
	bundle := filepath.Join(contents, "Resources", "NativeAssets.bundle", "nested", "schema.bin")
	if err := pathfmt.WriteFileAtomic(bundle, []byte("schema"), 0644); err != nil {
		t.Fatal(err)
	}
	framework := filepath.Join(contents, "Frameworks", "Example.framework")
	if err := pathfmt.WriteFileAtomic(filepath.Join(framework, "Versions", "A", "Example"), []byte("framework"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("A", filepath.Join(framework, "Versions", "Current")); err != nil {
		t.Fatal(err)
	}
	if err := pathfmt.WriteFileAtomic(filepath.Join(contents, "Resources", "unrelated-ui.png"), []byte("artwork"), 0644); err != nil {
		t.Fatal(err)
	}
	files, err := HelperRuntimeFiles(exe)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]HelperFile{}
	for _, f := range files {
		found[filepath.ToSlash(f.path)] = f
	}
	if found["Resources/libRuntimeFixture.dylib"].data == nil || string(found["Resources/NativeAssets.bundle/nested/schema.bin"].data) != "schema" || found["Frameworks/Example.framework/Versions/Current"].link != "A" {
		t.Fatal("native runtime tree incomplete")
	}
	if _, ok := found["Resources/unrelated-ui.png"]; ok {
		t.Fatal("copied unrelated UI resources")
	}
	if err := os.Symlink("/tmp", filepath.Join(contents, "Resources", "escape.bundle")); err != nil {
		t.Fatal(err)
	}
	if _, err := HelperRuntimeFiles(exe); err == nil {
		t.Fatal("external native resource symlink accepted")
	}
}

func TestHelperRuntimeSelectionSkipsCoreDylibAndKongServerDeps(t *testing.T) {
	t.Parallel()
	_, exe := stageTreeFixture(t)
	contents := filepath.Dir(filepath.Dir(exe))
	coreDylib := filepath.Join(contents, "Frameworks", "libKongCore.dylib")
	if err := pathfmt.WriteFileAtomic(coreDylib, []byte("core-ui-dylib"), 0755); err != nil {
		t.Fatal(err)
	}
	files, err := HelperRuntimeFiles(exe)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if filepath.Base(f.path) == "libKongCore.dylib" {
			t.Fatalf("libKongCore.dylib must be omitted from staged server helper, got %s", f.path)
		}
	}

	serverBin := filepath.Join(contents, "Helpers", "kong")
	if err := pathfmt.WriteFileAtomic(serverBin, []byte("server-bin"), 0755); err != nil {
		t.Fatal(err)
	}
	serverDeps, err := HelperRuntimeFiles(serverBin)
	if err != nil {
		t.Fatal(err)
	}
	if len(serverDeps) != 0 {
		t.Fatalf("kong must stage zero runtime dependencies when libghostty-vt.dylib is absent, got %d", len(serverDeps))
	}
}

func TestHelperRuntimeSelectionStagesGhosttyVTForKongServer(t *testing.T) {
	t.Parallel()
	_, exe := stageTreeFixture(t)
	contents := filepath.Dir(filepath.Dir(exe))
	serverBin := filepath.Join(contents, "Helpers", "kong")
	if err := pathfmt.WriteFileAtomic(serverBin, []byte("server-bin"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := pathfmt.WriteFileAtomic(filepath.Join(contents, "Frameworks", "libKongCore.dylib"), []byte("core"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := pathfmt.WriteFileAtomic(filepath.Join(contents, "Resources", "NativeAssets.bundle", "data.bin"), []byte("asset"), 0644); err != nil {
		t.Fatal(err)
	}
	ghostty := filepath.Join(contents, "Resources", "libghostty-vt.dylib")
	if err := pathfmt.WriteFileAtomic(ghostty, []byte("ghostty-vt"), 0755); err != nil {
		t.Fatal(err)
	}
	deps, err := HelperRuntimeFiles(serverBin)
	if err != nil {
		t.Fatal(err)
	}
	if len(deps) != 1 || filepath.ToSlash(deps[0].path) != "Resources/libghostty-vt.dylib" || string(deps[0].data) != "ghostty-vt" {
		t.Fatalf("expected only Resources/libghostty-vt.dylib for kong, got %+v", deps)
	}
}

func TestHelperAppIconFallsBackToHostBundle(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	hostContents := filepath.Join(root, "Kong.app", "Contents")
	hostExe := filepath.Join(hostContents, "MacOS", "Kong")
	if err := pathfmt.WriteFileAtomic(hostExe, []byte("host"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := pathfmt.WriteFileAtomic(filepath.Join(hostContents, "Resources", "AppIcon.icns"), []byte("host-icon"), 0644); err != nil {
		t.Fatal(err)
	}
	selfDevExe := filepath.Join(root, "self-dev", "builds", "slot-a", "kong")
	if err := pathfmt.WriteFileAtomic(selfDevExe, []byte("server"), 0755); err != nil {
		t.Fatal(err)
	}

	icon, err := HelperAppIcon(selfDevExe, hostExe)
	if err != nil {
		t.Fatal(err)
	}
	if icon == nil || icon.path != filepath.Join("Resources", "AppIcon.icns") || string(icon.data) != "host-icon" {
		t.Fatalf("expected host bundle icon fallback, got %+v", icon)
	}
}

func TestHelperAppIconFindsStandaloneServerIcon(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	serverExe := filepath.Join(root, "bin", "kong")
	if err := pathfmt.WriteFileAtomic(serverExe, []byte("server"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := pathfmt.WriteFileAtomic(filepath.Join(root, "lib", "AppIcon.icns"), []byte("server-icon"), 0644); err != nil {
		t.Fatal(err)
	}

	icon, err := HelperAppIcon(serverExe)
	if err != nil {
		t.Fatal(err)
	}
	if icon == nil || icon.path != filepath.Join("Resources", "AppIcon.icns") || string(icon.data) != "server-icon" {
		t.Fatalf("expected standalone server icon, got %+v", icon)
	}
}

func TestStageHelperPublishesCompleteVersionAndInvalidatesRuntimeChanges(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "darwin" {
		t.Skip("AppKit bundle staging is macOS-specific")
	}
	cfg, exe := stageFixture(t)
	staged, err := StageServerHelperBundle(cfg, exe)
	if err != nil {
		t.Fatal(err)
	}
	resource := filepath.Join(filepath.Dir(filepath.Dir(staged)), "Resources", "libRuntimeFixture.dylib")
	if _, err := os.Stat(resource); err != nil {
		t.Fatal("native runtime omitted", err)
	}
	if out, err := exec.Command("/usr/bin/codesign", "--verify", "--deep", "--strict", filepath.Dir(filepath.Dir(filepath.Dir(staged)))).CombinedOutput(); err != nil {
		t.Fatalf("helper signature invalid: %v: %s", err, out)
	}
	stagedContents := filepath.Dir(filepath.Dir(staged))
	icon, err := os.ReadFile(filepath.Join(stagedContents, "Resources", "AppIcon.icns"))
	if err != nil || string(icon) != "icns-fixture" {
		t.Fatalf("helper app icon missing or changed: %v", err)
	}
	plist, err := os.ReadFile(filepath.Join(stagedContents, "Info.plist"))
	if err != nil || !strings.Contains(string(plist), "<key>CFBundleIconFile</key>") {
		t.Fatalf("helper plist does not declare its app icon: %v", err)
	}
	for _, want := range []string{
		"<key>CFBundleDevelopmentRegion</key>",
		"<key>CFBundleLocalizations</key>",
		"<string>" + kongproto.ServerDevBundleID + "</string>",
		"<key>NSLocalNetworkUsageDescription</key>",
		"<key>NSBonjourServices</key>",
		"<string>_kong._tcp</string>",
		"<key>NSPrincipalClass</key>",
		"<string>NSApplication</string>",
	} {
		if !strings.Contains(string(plist), want) {
			t.Fatalf("helper plist does not declare %q", want)
		}
	}
	if strings.Contains(string(plist), "<string>"+kongproto.ServerBundleID+"</string>") {
		t.Fatalf("ad-hoc staged helper must not reuse production bundle id %q", kongproto.ServerBundleID)
	}
	if out, err := exec.Command("/usr/bin/codesign", "-dv", filepath.Dir(stagedContents)).CombinedOutput(); err != nil || !strings.Contains(string(out), "Identifier="+kongproto.ServerDevBundleID) {
		t.Fatalf("ad-hoc staged helper code identifier mismatch: %v\n%s", err, out)
	}
	again, err := StageServerHelperBundle(cfg, exe)
	if err != nil || again != staged {
		t.Fatal("valid cached helper not reused", again, err)
	}
	// Change a native resource without changing the Go executable.
	asset := filepath.Join(filepath.Dir(filepath.Dir(exe)), "Resources", "NativeAssets.bundle", "data.bin")
	if err := pathfmt.WriteFileAtomic(asset, []byte("runtime-v2"), 0644); err != nil {
		t.Fatal(err)
	}
	next, err := StageServerHelperBundle(cfg, exe)
	if err != nil || next == staged {
		t.Fatal("runtime-only change reused old version", next, err)
	}
	if _, err := os.Stat(staged); err != nil {
		t.Fatal("previous helper version was overwritten")
	}
	if err := os.Remove(filepath.Join(filepath.Dir(filepath.Dir(next)), "Resources", "libRuntimeFixture.dylib")); err != nil {
		t.Fatal(err)
	}
	if _, err := StageServerHelperBundle(cfg, exe); err == nil {
		t.Fatal("incomplete cached runtime accepted")
	}
	if err := os.Symlink("/missing/runtime", filepath.Join(filepath.Dir(filepath.Dir(exe)), "Resources", "broken.dylib")); err != nil {
		t.Fatal(err)
	}
	if _, err := StageServerHelperBundle(cfg, exe); err == nil {
		t.Fatal("unreadable source native dependency accepted")
	}
	entries, err := os.ReadDir(cfg.HelperVersionsDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".staging-") {
			t.Fatal("partial version left published", e.Name())
		}
	}
}

func helperCDHash(t *testing.T, app string) string {
	t.Helper()
	out, err := exec.Command("/usr/bin/codesign", "-dvvv", app).CombinedOutput()
	if err != nil {
		t.Fatalf("read helper signature: %v: %s", err, out)
	}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, "CDHash=") {
			return strings.TrimPrefix(line, "CDHash=")
		}
	}
	t.Fatalf("helper signature has no CDHash:\n%s", out)
	return ""
}

func TestStagePrebuiltServerHelperPreservesSignatureAndIcon(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "darwin" {
		t.Skip("AppKit bundle staging is macOS-specific")
	}
	root := t.TempDir()
	cfg, err := ResolveConfig(Config{StateDir: filepath.Join(root, "state")})
	if err != nil {
		t.Fatal(err)
	}
	contents := filepath.Join(root, "Kong.app", "Contents")
	helperBin := filepath.Join(contents, "Helpers", "kong")
	running, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(running)
	if err != nil {
		t.Fatal(err)
	}
	if err := pathfmt.WriteFileAtomic(helperBin, data, 0755); err != nil {
		t.Fatal(err)
	}
	prebuilt := filepath.Join(contents, ServerHelperAppResourceDir, ServerHelperAppName)
	prebuiltContents := filepath.Join(prebuilt, "Contents")
	if err := pathfmt.WriteFileAtomic(filepath.Join(prebuiltContents, "MacOS", "kong"), data, 0755); err != nil {
		t.Fatal(err)
	}
	if err := pathfmt.WriteFileAtomic(filepath.Join(prebuiltContents, "Info.plist"), []byte(HelperAppInfoPlist), 0644); err != nil {
		t.Fatal(err)
	}
	if err := pathfmt.WriteFileAtomic(filepath.Join(prebuiltContents, "Resources", "AppIcon.icns"), []byte("prebuilt-icon"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{
		filepath.Join(prebuiltContents, "MacOS", "kong"),
		prebuilt,
	} {
		out, err := exec.Command("/usr/bin/codesign", "--force", "--identifier", kongproto.ServerBundleID, "--sign", "-", target).CombinedOutput()
		if err != nil {
			t.Fatalf("sign prebuilt helper fixture: %v: %s", err, out)
		}
	}
	before := helperCDHash(t, prebuilt)

	staged, err := StageServerHelperBundle(cfg, helperBin)
	if err != nil {
		t.Fatal(err)
	}
	stagedContents := filepath.Dir(filepath.Dir(staged))
	stagedApp := filepath.Dir(stagedContents)
	if after := helperCDHash(t, stagedApp); after != before {
		t.Fatalf("staging re-signed the prebuilt helper: CDHash %s -> %s", before, after)
	}
	icon, err := os.ReadFile(filepath.Join(stagedContents, "Resources", "AppIcon.icns"))
	if err != nil || string(icon) != "prebuilt-icon" {
		t.Fatalf("staged helper icon missing or changed: %v", err)
	}
	rel, err := filepath.Rel(cfg.HelperVersionsDir(), staged)
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	if len(parts) < 2 {
		t.Fatalf("unexpected staged helper path: %s", staged)
	}
	tag := parts[0]
	current, err := os.Readlink(filepath.Join(cfg.HelperVersionsDir(), "Current"))
	if err != nil {
		t.Fatal(err)
	}
	if current != filepath.Join(tag, ServerHelperAppName) {
		t.Fatalf("Current points to %q, want %q", current, filepath.Join(tag, ServerHelperAppName))
	}
	if _, err := os.Stat(filepath.Join(cfg.HelperVersionsDir(), tag, "runtime-manifest.json")); err != nil {
		t.Fatal("staged helper manifest missing", err)
	}
	again, err := StageServerHelperBundle(cfg, helperBin)
	if err != nil || again != staged {
		t.Fatalf("valid prebuilt helper not reused: %s, %v", again, err)
	}
}

func TestStagePrebuiltServerHelperSymlinkedLayouts(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "darwin" {
		t.Skip("AppKit bundle staging is macOS-specific")
	}
	running, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(running)
	if err != nil {
		t.Fatal(err)
	}
	makeSignedHelper := func(prebuilt string) string {
		prebuiltContents := filepath.Join(prebuilt, "Contents")
		if err := pathfmt.WriteFileAtomic(filepath.Join(prebuiltContents, "MacOS", "kong"), data, 0755); err != nil {
			t.Fatal(err)
		}
		if err := pathfmt.WriteFileAtomic(filepath.Join(prebuiltContents, "Info.plist"), []byte(HelperAppInfoPlist), 0644); err != nil {
			t.Fatal(err)
		}
		if err := pathfmt.WriteFileAtomic(filepath.Join(prebuiltContents, "Resources", "AppIcon.icns"), []byte("prebuilt-icon"), 0644); err != nil {
			t.Fatal(err)
		}
		for _, target := range []string{
			filepath.Join(prebuiltContents, "MacOS", "kong"),
			prebuilt,
		} {
			out, err := exec.Command("/usr/bin/codesign", "--force", "--identifier", kongproto.ServerBundleID, "--sign", "-", target).CombinedOutput()
			if err != nil {
				t.Fatalf("sign prebuilt helper fixture: %v: %s", err, out)
			}
		}
		return helperCDHash(t, prebuilt)
	}

	t.Run("AppBundleHelpersSymlink", func(t *testing.T) {
		root := t.TempDir()
		cfg, err := ResolveConfig(Config{StateDir: filepath.Join(root, "state")})
		if err != nil {
			t.Fatal(err)
		}
		contents := filepath.Join(root, "Kong.app", "Contents")
		prebuilt := filepath.Join(contents, ServerHelperAppResourceDir, ServerHelperAppName)
		before := makeSignedHelper(prebuilt)

		helperDir := filepath.Join(contents, "Helpers")
		if err := os.MkdirAll(helperDir, 0755); err != nil {
			t.Fatal(err)
		}
		helperLink := filepath.Join(helperDir, "kong")
		if err := os.Symlink(filepath.Join("..", "Resources", "KongServer", ServerHelperAppName, "Contents", "MacOS", "kong"), helperLink); err != nil {
			t.Fatal(err)
		}
		if got := PrebuiltServerHelperApp(helperLink); got == "" {
			t.Fatalf("prebuiltServerHelperApp(%s) returned empty", helperLink)
		}
		staged, err := StageServerHelperBundle(cfg, helperLink)
		if err != nil {
			t.Fatal(err)
		}
		stagedApp := filepath.Dir(filepath.Dir(filepath.Dir(staged)))
		if after := helperCDHash(t, stagedApp); after != before {
			t.Fatalf("staging re-signed symlinked bundle helper: CDHash %s -> %s", before, after)
		}
	})

	t.Run("StandaloneBinSymlink", func(t *testing.T) {
		root := t.TempDir()
		cfg, err := ResolveConfig(Config{StateDir: filepath.Join(root, "state")})
		if err != nil {
			t.Fatal(err)
		}
		installRoot := filepath.Join(root, "install")
		prebuilt := filepath.Join(installRoot, ServerHelperAppName)
		before := makeSignedHelper(prebuilt)

		binDir := filepath.Join(installRoot, "bin")
		if err := os.MkdirAll(binDir, 0755); err != nil {
			t.Fatal(err)
		}
		binLink := filepath.Join(binDir, "kong")
		if err := os.Symlink(filepath.Join("..", ServerHelperAppName, "Contents", "MacOS", "kong"), binLink); err != nil {
			t.Fatal(err)
		}
		if got := PrebuiltServerHelperApp(binLink); got == "" {
			t.Fatalf("prebuiltServerHelperApp(%s) returned empty", binLink)
		}
		staged, err := StageServerHelperBundle(cfg, binLink)
		if err != nil {
			t.Fatal(err)
		}
		stagedApp := filepath.Dir(filepath.Dir(filepath.Dir(staged)))
		if after := helperCDHash(t, stagedApp); after != before {
			t.Fatalf("staging re-signed standalone symlinked helper: CDHash %s -> %s", before, after)
		}
	})

	t.Run("SelfEditedSlotIgnored", func(t *testing.T) {
		root := t.TempDir()
		slotBin := filepath.Join(root, "creation", "builds", "slot-a", "kong")
		if err := pathfmt.WriteFileAtomic(slotBin, data, 0755); err != nil {
			t.Fatal(err)
		}
		if got := PrebuiltServerHelperApp(slotBin); got != "" {
			t.Fatalf("self-edited slot must not match prebuilt helper, got %q", got)
		}
	})
}
func TestStartDoesNotFallbackAfterStagingFailure(t *testing.T) {
	t.Parallel()
	cfg, err := ResolveConfig(Config{StateDir: t.TempDir(), Executable: "/missing/kong", StageBin: true, DetachMode: "setsid"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Start(context.Background(), cfg); err == nil || !strings.Contains(err.Error(), "stage server helper") {
		t.Fatal("stage error was hidden", err)
	}
	if _, err := os.Stat(cfg.RuntimePath()); !os.IsNotExist(err) {
		t.Fatal("runtime published after staging failure", err)
	}
}

func TestResolveConfigPrefersBundledKongServerInSplitHostApp(t *testing.T) {
	t.Setenv(kongproto.EnvServerBin, "")
	root := t.TempDir()
	contents := filepath.Join(root, "Kong.app", "Contents")
	exe := filepath.Join(contents, "MacOS", "Kong")
	if err := pathfmt.WriteFileAtomic(exe, []byte("host-bin"), 0755); err != nil {
		t.Fatal(err)
	}
	if got := resolveDefaultServerExecutable("darwin", exe); got != exe {
		t.Fatalf("without libKongCore/kong: got %q, want %q", got, exe)
	}
	coreDylib := filepath.Join(contents, "Frameworks", "libKongCore.dylib")
	if err := pathfmt.WriteFileAtomic(coreDylib, []byte("core-dylib"), 0755); err != nil {
		t.Fatal(err)
	}
	if got := resolveDefaultServerExecutable("darwin", exe); got != exe {
		t.Fatalf("without Helpers/kong: got %q, want %q", got, exe)
	}
	serverBin := filepath.Join(contents, "Helpers", "kong")
	if err := pathfmt.WriteFileAtomic(serverBin, []byte("server-bin"), 0755); err != nil {
		t.Fatal(err)
	}
	if got := resolveDefaultServerExecutable("darwin", exe); got != serverBin {
		t.Fatalf("with split host bundle: got %q, want %q", got, serverBin)
	}
}

func TestResolveDefaultServerExecutablePrefersBundledWindowsServer(t *testing.T) {
	root := t.TempDir()
	exe := filepath.Join(root, "Kong.exe")
	if err := pathfmt.WriteFileAtomic(exe, []byte("desktop-bin"), 0755); err != nil {
		t.Fatal(err)
	}
	if got := resolveDefaultServerExecutable("windows", exe); got != exe {
		t.Fatalf("without %s: got %q, want %q", ServerHelperExeName, got, exe)
	}
	helper := filepath.Join(root, ServerHelperExeName)
	if err := pathfmt.WriteFileAtomic(helper, []byte("server-bin"), 0755); err != nil {
		t.Fatal(err)
	}
	if got := resolveDefaultServerExecutable("windows", exe); got != helper {
		t.Fatalf("with bundled helper: got %q, want %q", got, helper)
	}
	// Linux and other platforms keep the desktop executable.
	if got := resolveDefaultServerExecutable("linux", exe); got != exe {
		t.Fatalf("linux: got %q, want %q", got, exe)
	}
}
