package kongd

import (
	"context"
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
	if err := writeFileAtomic(exe, []byte("host-bin"), 0755); err != nil {
		t.Fatal(err)
	}
	resource := filepath.Join(contents, "Resources", "libRuntimeFixture.dylib")
	if err := writeFileAtomic(resource, []byte("dylib-fixture"), 0755); err != nil {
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
	if err := writeFileAtomic(exe, data, 0755); err != nil {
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
		if err := writeFileAtomic(resource, data, 0755); err != nil {
			t.Fatal(err)
		}
	} else {
		if err := os.WriteFile(resource, []byte("fixture"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := writeFileAtomic(filepath.Join(contents, "Resources", "AppIcon.icns"), []byte("icns-fixture"), 0644); err != nil {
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
	if err := writeFileAtomic(bundle, []byte("schema"), 0644); err != nil {
		t.Fatal(err)
	}
	framework := filepath.Join(contents, "Frameworks", "Example.framework")
	if err := writeFileAtomic(filepath.Join(framework, "Versions", "A", "Example"), []byte("framework"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("A", filepath.Join(framework, "Versions", "Current")); err != nil {
		t.Fatal(err)
	}
	if err := writeFileAtomic(filepath.Join(contents, "Resources", "unrelated-ui.png"), []byte("artwork"), 0644); err != nil {
		t.Fatal(err)
	}
	files, err := helperRuntimeFiles(exe)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]helperFile{}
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
	if _, err := helperRuntimeFiles(exe); err == nil {
		t.Fatal("external native resource symlink accepted")
	}
}

func TestHelperRuntimeSelectionSkipsCoreDylibAndKongServerDeps(t *testing.T) {
	t.Parallel()
	_, exe := stageTreeFixture(t)
	contents := filepath.Dir(filepath.Dir(exe))
	coreDylib := filepath.Join(contents, "Frameworks", "libKongCore.dylib")
	if err := writeFileAtomic(coreDylib, []byte("core-ui-dylib"), 0755); err != nil {
		t.Fatal(err)
	}
	files, err := helperRuntimeFiles(exe)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if filepath.Base(f.path) == "libKongCore.dylib" {
			t.Fatalf("libKongCore.dylib must be omitted from staged server helper, got %s", f.path)
		}
	}

	serverBin := filepath.Join(contents, "Helpers", "kong")
	if err := writeFileAtomic(serverBin, []byte("server-bin"), 0755); err != nil {
		t.Fatal(err)
	}
	serverDeps, err := helperRuntimeFiles(serverBin)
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
	if err := writeFileAtomic(serverBin, []byte("server-bin"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := writeFileAtomic(filepath.Join(contents, "Frameworks", "libKongCore.dylib"), []byte("core"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := writeFileAtomic(filepath.Join(contents, "Resources", "NativeAssets.bundle", "data.bin"), []byte("asset"), 0644); err != nil {
		t.Fatal(err)
	}
	ghostty := filepath.Join(contents, "Resources", "libghostty-vt.dylib")
	if err := writeFileAtomic(ghostty, []byte("ghostty-vt"), 0755); err != nil {
		t.Fatal(err)
	}
	deps, err := helperRuntimeFiles(serverBin)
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
	if err := writeFileAtomic(hostExe, []byte("host"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := writeFileAtomic(filepath.Join(hostContents, "Resources", "AppIcon.icns"), []byte("host-icon"), 0644); err != nil {
		t.Fatal(err)
	}
	selfDevExe := filepath.Join(root, "self-dev", "builds", "slot-a", "kong")
	if err := writeFileAtomic(selfDevExe, []byte("server"), 0755); err != nil {
		t.Fatal(err)
	}

	icon, err := helperAppIcon(selfDevExe, hostExe)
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
	if err := writeFileAtomic(serverExe, []byte("server"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := writeFileAtomic(filepath.Join(root, "lib", "AppIcon.icns"), []byte("server-icon"), 0644); err != nil {
		t.Fatal(err)
	}

	icon, err := helperAppIcon(serverExe)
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
	staged, err := stageServerHelperBundle(cfg, exe)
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
		"<string>" + ServerDevBundleID + "</string>",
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
	if strings.Contains(string(plist), "<string>"+ServerBundleID+"</string>") {
		t.Fatalf("ad-hoc staged helper must not reuse production bundle id %q", ServerBundleID)
	}
	if out, err := exec.Command("/usr/bin/codesign", "-dv", filepath.Dir(stagedContents)).CombinedOutput(); err != nil || !strings.Contains(string(out), "Identifier="+ServerDevBundleID) {
		t.Fatalf("ad-hoc staged helper code identifier mismatch: %v\n%s", err, out)
	}
	again, err := stageServerHelperBundle(cfg, exe)
	if err != nil || again != staged {
		t.Fatal("valid cached helper not reused", again, err)
	}
	// Change a native resource without changing the Go executable.
	asset := filepath.Join(filepath.Dir(filepath.Dir(exe)), "Resources", "NativeAssets.bundle", "data.bin")
	if err := writeFileAtomic(asset, []byte("runtime-v2"), 0644); err != nil {
		t.Fatal(err)
	}
	next, err := stageServerHelperBundle(cfg, exe)
	if err != nil || next == staged {
		t.Fatal("runtime-only change reused old version", next, err)
	}
	if _, err := os.Stat(staged); err != nil {
		t.Fatal("previous helper version was overwritten")
	}
	if err := os.Remove(filepath.Join(filepath.Dir(filepath.Dir(next)), "Resources", "libRuntimeFixture.dylib")); err != nil {
		t.Fatal(err)
	}
	if _, err := stageServerHelperBundle(cfg, exe); err == nil {
		t.Fatal("incomplete cached runtime accepted")
	}
	if err := os.Symlink("/missing/runtime", filepath.Join(filepath.Dir(filepath.Dir(exe)), "Resources", "broken.dylib")); err != nil {
		t.Fatal(err)
	}
	if _, err := stageServerHelperBundle(cfg, exe); err == nil {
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
	if err := writeFileAtomic(helperBin, data, 0755); err != nil {
		t.Fatal(err)
	}
	prebuilt := filepath.Join(contents, serverHelperAppResourceDir, serverHelperAppName)
	prebuiltContents := filepath.Join(prebuilt, "Contents")
	if err := writeFileAtomic(filepath.Join(prebuiltContents, "MacOS", "kong"), data, 0755); err != nil {
		t.Fatal(err)
	}
	if err := writeFileAtomic(filepath.Join(prebuiltContents, "Info.plist"), []byte(helperAppInfoPlist), 0644); err != nil {
		t.Fatal(err)
	}
	if err := writeFileAtomic(filepath.Join(prebuiltContents, "Resources", "AppIcon.icns"), []byte("prebuilt-icon"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{
		filepath.Join(prebuiltContents, "MacOS", "kong"),
		prebuilt,
	} {
		out, err := exec.Command("/usr/bin/codesign", "--force", "--identifier", ServerBundleID, "--sign", "-", target).CombinedOutput()
		if err != nil {
			t.Fatalf("sign prebuilt helper fixture: %v: %s", err, out)
		}
	}
	before := helperCDHash(t, prebuilt)

	staged, err := stageServerHelperBundle(cfg, helperBin)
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
	if current != filepath.Join(tag, serverHelperAppName) {
		t.Fatalf("Current points to %q, want %q", current, filepath.Join(tag, serverHelperAppName))
	}
	if _, err := os.Stat(filepath.Join(cfg.HelperVersionsDir(), tag, "runtime-manifest.json")); err != nil {
		t.Fatal("staged helper manifest missing", err)
	}
	again, err := stageServerHelperBundle(cfg, helperBin)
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
		if err := writeFileAtomic(filepath.Join(prebuiltContents, "MacOS", "kong"), data, 0755); err != nil {
			t.Fatal(err)
		}
		if err := writeFileAtomic(filepath.Join(prebuiltContents, "Info.plist"), []byte(helperAppInfoPlist), 0644); err != nil {
			t.Fatal(err)
		}
		if err := writeFileAtomic(filepath.Join(prebuiltContents, "Resources", "AppIcon.icns"), []byte("prebuilt-icon"), 0644); err != nil {
			t.Fatal(err)
		}
		for _, target := range []string{
			filepath.Join(prebuiltContents, "MacOS", "kong"),
			prebuilt,
		} {
			out, err := exec.Command("/usr/bin/codesign", "--force", "--identifier", ServerBundleID, "--sign", "-", target).CombinedOutput()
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
		prebuilt := filepath.Join(contents, serverHelperAppResourceDir, serverHelperAppName)
		before := makeSignedHelper(prebuilt)

		helperDir := filepath.Join(contents, "Helpers")
		if err := os.MkdirAll(helperDir, 0755); err != nil {
			t.Fatal(err)
		}
		helperLink := filepath.Join(helperDir, "kong")
		if err := os.Symlink(filepath.Join("..", "Resources", "KongServer", serverHelperAppName, "Contents", "MacOS", "kong"), helperLink); err != nil {
			t.Fatal(err)
		}
		if got := prebuiltServerHelperApp(helperLink); got == "" {
			t.Fatalf("prebuiltServerHelperApp(%s) returned empty", helperLink)
		}
		staged, err := stageServerHelperBundle(cfg, helperLink)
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
		prebuilt := filepath.Join(installRoot, serverHelperAppName)
		before := makeSignedHelper(prebuilt)

		binDir := filepath.Join(installRoot, "bin")
		if err := os.MkdirAll(binDir, 0755); err != nil {
			t.Fatal(err)
		}
		binLink := filepath.Join(binDir, "kong")
		if err := os.Symlink(filepath.Join("..", serverHelperAppName, "Contents", "MacOS", "kong"), binLink); err != nil {
			t.Fatal(err)
		}
		if got := prebuiltServerHelperApp(binLink); got == "" {
			t.Fatalf("prebuiltServerHelperApp(%s) returned empty", binLink)
		}
		staged, err := stageServerHelperBundle(cfg, binLink)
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
		if err := writeFileAtomic(slotBin, data, 0755); err != nil {
			t.Fatal(err)
		}
		if got := prebuiltServerHelperApp(slotBin); got != "" {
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
func TestServerRefusesCorruptPersistentState(t *testing.T) {
	t.Parallel()
	cfg, err := ResolveConfig(Config{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if err := putRawConfigInDB(cfg.StateDir, sharedStateConfigKey, "{broken"); err != nil {
		t.Fatal(err)
	}
	if _, err := NewServer(cfg, nil); err == nil || !strings.Contains(err.Error(), "shared state") {
		t.Fatal("corrupt state ignored", err)
	}
	if _, err := os.Stat(cfg.SocketPath); !os.IsNotExist(err) {
		t.Fatal("listener created despite load failure", err)
	}
	if _, err := os.Stat(cfg.RuntimePath()); !os.IsNotExist(err) {
		t.Fatal("running status published despite load failure", err)
	}
}

func TestResolveConfigPrefersBundledKongServerInSplitHostApp(t *testing.T) {
	t.Setenv(EnvServerBin, "")
	root := t.TempDir()
	contents := filepath.Join(root, "Kong.app", "Contents")
	exe := filepath.Join(contents, "MacOS", "Kong")
	if err := writeFileAtomic(exe, []byte("host-bin"), 0755); err != nil {
		t.Fatal(err)
	}
	if got := resolveDefaultServerExecutable(exe); got != exe {
		t.Fatalf("without libKongCore/kong: got %q, want %q", got, exe)
	}
	coreDylib := filepath.Join(contents, "Frameworks", "libKongCore.dylib")
	if err := writeFileAtomic(coreDylib, []byte("core-dylib"), 0755); err != nil {
		t.Fatal(err)
	}
	if got := resolveDefaultServerExecutable(exe); got != exe {
		t.Fatalf("without Helpers/kong: got %q, want %q", got, exe)
	}
	serverBin := filepath.Join(contents, "Helpers", "kong")
	if err := writeFileAtomic(serverBin, []byte("server-bin"), 0755); err != nil {
		t.Fatal(err)
	}
	if got := resolveDefaultServerExecutable(exe); got != serverBin {
		t.Fatalf("with split host bundle: got %q, want %q", got, serverBin)
	}
}
