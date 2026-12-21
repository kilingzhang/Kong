//go:build !ios && !android

package daemonctl

import (
	"kong/internal/kongproto"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func writeOwnerBundleFixture(t *testing.T, app, bundleID string) string {
	t.Helper()
	exe := filepath.Join(app, "Contents", "MacOS", "Kong")
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, []byte("fixture"), 0o755); err != nil {
		t.Fatal(err)
	}
	plist := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>CFBundleIdentifier</key><string>` + bundleID + `</string>
</dict></plist>`
	if err := os.WriteFile(filepath.Join(app, "Contents", "Info.plist"), []byte(plist), 0o644); err != nil {
		t.Fatal(err)
	}
	return exe
}

func TestOwnerBundleIDFollowsCustomHostApp(t *testing.T) {
	root := t.TempDir()
	app := filepath.Join(root, "Kong Beta.app")
	exe := writeOwnerBundleFixture(t, app, "app.kong.beta")
	if got := ownerBundleIDFromExecutable(exe); got != "app.kong.beta" {
		t.Fatalf("owner bundle id = %q, want app.kong.beta", got)
	}
	cfg := Config{OwnerBundleID: "app.kong.beta"}
	if got := cfg.associatedBundleIdentifiers(); !slices.Equal(got, []string{"app.kong.beta"}) {
		t.Fatalf("associated bundles = %v", got)
	}
}

func TestOwnerBundleIDSkipsNestedServerHelper(t *testing.T) {
	root := t.TempDir()
	hostApp := filepath.Join(root, "Kong Beta.app")
	writeOwnerBundleFixture(t, hostApp, "app.kong.beta")
	helperApp := filepath.Join(hostApp, "Contents", "Resources", "KongServer", "Kong Server.app")
	helperExe := writeOwnerBundleFixture(t, helperApp, kongproto.ServerBundleID)
	if got := ownerBundleIDFromExecutable(helperExe); got != "app.kong.beta" {
		t.Fatalf("nested helper owner = %q, want app.kong.beta", got)
	}
}

func TestStandaloneServerHelperHasNoOwnerBundle(t *testing.T) {
	root := t.TempDir()
	helperApp := filepath.Join(root, "Kong Server.app")
	helperExe := writeOwnerBundleFixture(t, helperApp, kongproto.ServerBundleID)
	if got := ownerBundleIDFromExecutable(helperExe); got != "" {
		t.Fatalf("standalone helper owner = %q, want none", got)
	}
	if got := (Config{OwnerBundleID: kongproto.ServerBundleID}).associatedBundleIdentifiers(); got != nil {
		t.Fatalf("helper bundle must never own its own launch agent: %v", got)
	}
}

func TestOwnerFSKitAppexEnvFindsExtensionFromNestedHelper(t *testing.T) {
	root := t.TempDir()
	hostApp := filepath.Join(root, "Kong Beta.app")
	writeOwnerBundleFixture(t, hostApp, "app.kong.beta")
	appex := filepath.Join(hostApp, "Contents", "Extensions", fskitExtensionBundleName)
	if err := os.MkdirAll(appex, 0o755); err != nil {
		t.Fatal(err)
	}
	// The launcher resolves symlinks, so a temp dir under /var reports /private/var.
	if resolved, err := filepath.EvalSymlinks(appex); err == nil {
		appex = resolved
	}
	helperApp := filepath.Join(hostApp, "Contents", "Resources", "KongServer", "Kong Server.app")
	helperExe := writeOwnerBundleFixture(t, helperApp, kongproto.ServerBundleID)

	got := ownerFSKitAppexEnv(helperExe)
	if got[kongproto.EnvFSKitAppexPath] != appex {
		t.Fatalf("env = %v, want %s=%s", got, kongproto.EnvFSKitAppexPath, appex)
	}

	// Helpers/kong is a relative symlink into the nested helper, as in a real bundle.
	link := filepath.Join(hostApp, "Contents", "Helpers", "kong")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("..", "Resources", "KongServer", "Kong Server.app", "Contents", "MacOS", "Kong"), link); err != nil {
		t.Fatal(err)
	}
	if got := ownerFSKitAppexEnv(link); got[kongproto.EnvFSKitAppexPath] != appex {
		t.Fatalf("symlinked helper env = %v, want %s", got, appex)
	}
}

func TestOwnerFSKitAppexEnvIsEmptyWithoutExtension(t *testing.T) {
	root := t.TempDir()
	hostApp := filepath.Join(root, "Kong Beta.app")
	exe := writeOwnerBundleFixture(t, hostApp, "app.kong.beta")
	if got := ownerFSKitAppexEnv(exe); len(got) != 0 {
		t.Fatalf("build without the extension must set nothing, got %v", got)
	}
	if got := ownerFSKitAppexEnv(""); len(got) != 0 {
		t.Fatalf("empty executable must set nothing, got %v", got)
	}
}

func TestOwnerWinFspMSIEnvFindsInstallerBesideServer(t *testing.T) {
	install := t.TempDir()
	exe := filepath.Join(install, "KongServer.exe")
	if err := os.WriteFile(exe, []byte("fixture"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := ownerMountComponentEnv(exe); len(got) != 0 {
		t.Fatalf("install without the bundled installer must set nothing, got %v", got)
	}
	msi := filepath.Join(install, "drivers", "winfsp", winfspMSIFileName)
	if err := os.MkdirAll(filepath.Dir(msi), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(msi, []byte("msi"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := ownerMountComponentEnv(exe); got[kongproto.EnvWinFspMSIPath] != msi {
		t.Fatalf("env = %v, want %s=%s", got, kongproto.EnvWinFspMSIPath, msi)
	}
}

func TestOwnerAppExecutableFindsTheAppAroundTheServer(t *testing.T) {
	root := t.TempDir()
	hostApp := filepath.Join(root, "Kong Beta.app")
	writeOwnerBundleFixture(t, hostApp, "app.kong.beta")
	plist := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>CFBundleIdentifier</key><string>app.kong.beta</string>
<key>CFBundleExecutable</key><string>Kong</string>
</dict></plist>`
	if err := os.WriteFile(filepath.Join(hostApp, "Contents", "Info.plist"), []byte(plist), 0o644); err != nil {
		t.Fatal(err)
	}
	helperApp := filepath.Join(hostApp, "Contents", "Resources", "KongServer", "Kong Server.app")
	helperExe := writeOwnerBundleFixture(t, helperApp, kongproto.ServerBundleID)

	// Without the app's code the bundle is not Kong's app.
	if got := ownerAppExecutable("darwin", helperExe); got != "" {
		t.Fatalf("app without libKongCore.dylib = %q, want none", got)
	}
	core := filepath.Join(hostApp, "Contents", "Frameworks", "libKongCore.dylib")
	if err := os.MkdirAll(filepath.Dir(core), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(core, []byte("fixture"), 0o644); err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(hostApp, "Contents", "MacOS", "Kong")
	if got := ownerAppExecutable("darwin", helperExe); got != want {
		t.Fatalf("app = %q, want %q past the nested server app", got, want)
	}
	if got := ownerAppExecutableEnv(""); len(got) != 0 {
		t.Fatalf("empty executable must set nothing, got %v", got)
	}

	install := t.TempDir()
	server := filepath.Join(install, ServerHelperExeName)
	if got := ownerAppExecutable("windows", server); got != "" {
		t.Fatalf("windows without Kong.exe = %q", got)
	}
	if err := os.WriteFile(filepath.Join(install, appExeName), []byte("fixture"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := ownerAppExecutable("windows", server); got != filepath.Join(install, appExeName) {
		t.Fatalf("windows app = %q", got)
	}
}
