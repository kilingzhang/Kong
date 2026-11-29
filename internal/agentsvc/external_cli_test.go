package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestKongCLICommandLifecyclePathAndShadowSafety(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX symlink and shell profile test")
	}

	homeDir := t.TempDir()
	stateDir := t.TempDir()
	bundleDir := t.TempDir()
	foreignDir := t.TempDir()

	bundledKong := filepath.Join(bundleDir, "Contents", "Helpers", "kong")
	if err := os.MkdirAll(filepath.Dir(bundledKong), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bundledKong, []byte("#!/bin/sh\necho kong-helper-ok\n"), 0755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("SHELL", "/bin/zsh")
	t.Setenv("ZDOTDIR", "")
	t.Setenv("PATH", "/usr/bin:/bin")

	var evMu sync.Mutex
	var events []agentproto.KongCLICommandState

	svc, err := New(Options{
		StateDir:                 stateDir,
		PurePATHOnly:             true,
		KongCLIHomeDir:           homeDir,
		KongCLIBundledExecutable: bundledKong,
		OnKongCLIStateChanged: func(st agentproto.KongCLICommandState) {
			evMu.Lock()
			events = append(events, st)
			evMu.Unlock()
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	// 1. Initially supported and not installed
	st0 := svc.KongCLIStatus(context.Background())
	if !st0.Supported || st0.InstalledPath != "" || st0.OnPath {
		t.Fatalf("expected initial uninstalled supported Kong CLI state, got %+v", st0)
	}

	// 2. Install creates ~/.local/bin/kong symlink and reports ~/.zshrc PATH setup
	st1, err := svc.InstallKongCLI(context.Background())
	if err != nil {
		t.Fatalf("InstallKongCLI: %v", err)
	}
	wantLink := filepath.Join(homeDir, ".local", "bin", "kong")
	if st1.InstalledPath != wantLink || st1.OnPath {
		t.Fatalf("expected installed at %s (off PATH), got %+v", wantLink, st1)
	}
	if st1.PathSetup == nil || st1.PathSetup.File != "~/.zshrc" || st1.PathSetup.Added {
		t.Fatalf("expected ~/.zshrc PathSetup(Added=false), got %+v", st1.PathSetup)
	}

	// 3. AddKongCLIToPath appends idempotently to ~/.zshrc
	st2, err := svc.AddKongCLIToPath(context.Background())
	if err != nil {
		t.Fatalf("AddKongCLIToPath: %v", err)
	}
	if st2.PathSetup == nil || !st2.PathSetup.Added {
		t.Fatalf("expected PathSetup.Added=true, got %+v", st2)
	}
	if _, err := svc.AddKongCLIToPath(context.Background()); err != nil {
		t.Fatalf("second AddKongCLIToPath: %v", err)
	}
	zshrcBytes, err := os.ReadFile(filepath.Join(homeDir, ".zshrc"))
	if err != nil {
		t.Fatal(err)
	}
	if count := strings.Count(string(zshrcBytes), `export PATH="$PATH:$HOME/.local/bin"`); count != 1 {
		t.Fatalf("expected exact PATH line once in .zshrc, got %d in:\n%s", count, string(zshrcBytes))
	}

	// 4. Once ~/.local/bin is on PATH, OnPath=true
	t.Setenv("PATH", filepath.Join(homeDir, ".local", "bin")+":/usr/bin:/bin")
	st3 := svc.KongCLIStatus(context.Background())
	if !st3.OnPath || st3.PathSetup != nil {
		t.Fatalf("expected OnPath=true and nil PathSetup when folder is on PATH, got %+v", st3)
	}

	// 5. Uninstall removes our symlink cleanly
	st4, err := svc.UninstallKongCLI(context.Background())
	if err != nil {
		t.Fatalf("UninstallKongCLI: %v", err)
	}
	if st4.InstalledPath != "" || st4.OnPath {
		t.Fatalf("expected uninstalled Kong CLI state, got %+v", st4)
	}

	// 6. Foreign `kong` binary earlier on PATH (e.g. Kong API Gateway) blocks clobbering and stays untouched on uninstall
	foreignKong := filepath.Join(foreignDir, "kong")
	if err := os.WriteFile(foreignKong, []byte("#!/bin/sh\necho foreign-kong-gateway\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", foreignDir+":"+filepath.Join(homeDir, ".local", "bin")+":/usr/bin:/bin")
	stShadow := svc.KongCLIStatus(context.Background())
	if stShadow.ShadowedBy != foreignKong {
		t.Fatalf("expected ShadowedBy=%s, got %+v", foreignKong, stShadow)
	}
	if _, err := svc.InstallKongCLI(context.Background()); err == nil {
		t.Fatal("expected InstallKongCLI to refuse when shadowed by foreign kong")
	} else {
		var opErr *BinaryOpError
		if !errors.As(err, &opErr) || opErr.Kind != "cli_shadowed" {
			t.Fatalf("expected cli_shadowed error, got %v", err)
		}
	}
	if _, err := svc.UninstallKongCLI(context.Background()); err != nil {
		t.Fatalf("UninstallKongCLI with foreign kong: %v", err)
	}
	if !isExecutableRegularFile(foreignKong) {
		t.Fatal("UninstallKongCLI must never remove a foreign kong binary")
	}

	evMu.Lock()
	evCount := len(events)
	evMu.Unlock()
	if evCount < 3 {
		t.Fatalf("expected Kong CLI state broadcasts, got %d", evCount)
	}
}

func TestKongCLISelfHealsLegacyLauncherDanglingAndMigratedEntries(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX symlink test")
	}

	homeDir := t.TempDir()
	stateDir := t.TempDir()
	bundleDir := t.TempDir()
	localBin := filepath.Join(homeDir, ".local", "bin")
	launcherDir := filepath.Join(stateDir, "bin")
	launcher := filepath.Join(launcherDir, "kong")
	linkPath := filepath.Join(localBin, "kong")

	if err := os.MkdirAll(localBin, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(launcherDir, 0755); err != nil {
		t.Fatal(err)
	}

	bundledKong := filepath.Join(bundleDir, "Contents", "Helpers", "kong")
	if err := os.MkdirAll(filepath.Dir(bundledKong), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bundledKong, []byte("#!/bin/sh\necho kong-helper-v1\n"), 0755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("SHELL", "/bin/zsh")
	t.Setenv("ZDOTDIR", "")
	t.Setenv("PATH", localBin+":"+launcherDir+":/usr/bin:/bin")

	svc, err := New(Options{
		StateDir:                 stateDir,
		PurePATHOnly:             true,
		KongCLIHomeDir:           homeDir,
		KongCLIBundledExecutable: bundledKong,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	// 1. Outdated Kong CLI launcher at <stateDir>/bin/kong with ~/.local/bin/kong -> launcher must self-heal instead of reporting shadowed.
	legacyShim := "#!/bin/sh\n# " + kongCLIShimMarker + "\nexec '/old/Kong Server.app/Contents/MacOS/kong' \"$@\"\n"
	if err := os.WriteFile(launcher, []byte(legacyShim), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(launcher, linkPath); err != nil {
		t.Fatal(err)
	}

	st1 := svc.KongCLIStatus(context.Background())
	if st1.ShadowedBy != "" || st1.InstalledPath != linkPath || !st1.OnPath {
		t.Fatalf("expected legacy launcher to self-heal cleanly, got %+v", st1)
	}
	healedBytes, err := os.ReadFile(launcher)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(healedBytes), kongCLIShimMarker) || !strings.Contains(string(healedBytes), bundledKong) {
		t.Fatalf("expected launcher to be rewritten with current shim marker and bundled target, got:\n%s", string(healedBytes))
	}

	// 2. Dangling symlink ~/.local/bin/kong -> <stateDir>/bin/kong (launcher deleted) self-heals by recreating launcher.
	if err := os.Remove(launcher); err != nil {
		t.Fatal(err)
	}
	st2 := svc.KongCLIStatus(context.Background())
	if st2.ShadowedBy != "" || st2.InstalledPath != linkPath || !st2.OnPath || !isExecutableRegularFile(launcher) {
		t.Fatalf("expected dangling symlink to self-heal launcher, got %+v", st2)
	}

	// 3. Direct symlink to bundled executable or regular-file legacy shim at ~/.local/bin/kong migrates to symlink -> launcher.
	if err := os.Remove(linkPath); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(linkPath, []byte(legacyShim), 0755); err != nil {
		t.Fatal(err)
	}
	st3 := svc.KongCLIStatus(context.Background())
	if st3.ShadowedBy != "" || st3.InstalledPath != linkPath || !st3.OnPath {
		t.Fatalf("expected regular-file legacy shim to migrate cleanly, got %+v", st3)
	}
	if !kongCLILinkLeadsTo(linkPath, launcher) {
		t.Fatalf("expected %s to become a symlink to %s", linkPath, launcher)
	}

	// 4. Direct symlink to bundled binary migrates to symlink -> launcher.
	if err := os.Remove(linkPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(bundledKong, linkPath); err != nil {
		t.Fatal(err)
	}
	st4 := svc.KongCLIStatus(context.Background())
	if st4.ShadowedBy != "" || st4.InstalledPath != linkPath || !st4.OnPath || !kongCLILinkLeadsTo(linkPath, launcher) {
		t.Fatalf("expected direct bundled symlink to migrate to launcher, got %+v", st4)
	}

	// 5. Uninstalled with legacy launcher still on PATH (<stateDir>/bin) heals launcher and does NOT report self-shadowing.
	if err := os.Remove(linkPath); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(launcher, []byte(legacyShim), 0755); err != nil {
		t.Fatal(err)
	}
	st5 := svc.KongCLIStatus(context.Background())
	if st5.InstalledPath != "" || st5.ShadowedBy != "" {
		t.Fatalf("expected uninstalled legacy launcher on PATH not to self-shadow, got %+v", st5)
	}
	stInstalled, err := svc.InstallKongCLI(context.Background())
	if err != nil || stInstalled.InstalledPath != linkPath || !stInstalled.OnPath || stInstalled.ShadowedBy != "" {
		t.Fatalf("expected InstallKongCLI to succeed after self-heal, got st=%+v err=%v", stInstalled, err)
	}

	// 6. Foreign binary placed directly at ~/.local/bin/kong is still treated as foreign and never overwritten.
	if err := os.Remove(linkPath); err != nil {
		t.Fatal(err)
	}
	foreignContent := "#!/bin/sh\necho foreign-kong-gateway\n"
	if err := os.WriteFile(linkPath, []byte(foreignContent), 0755); err != nil {
		t.Fatal(err)
	}
	stForeign := svc.KongCLIStatus(context.Background())
	if stForeign.ShadowedBy != linkPath || stForeign.InstalledPath != "" {
		t.Fatalf("expected foreign binary at ~/.local/bin/kong to be reported as shadowed, got %+v", stForeign)
	}
	gotForeign, err := os.ReadFile(linkPath)
	if err != nil || string(gotForeign) != foreignContent {
		t.Fatalf("foreign kong binary must never be modified during self-heal, got %q err=%v", string(gotForeign), err)
	}
}

func TestKongCLIIsolatedAndTestProcessesNeverHijackUserHome(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX symlink test")
	}

	// 1. Unit-test the production vs isolated home decision matrix.
	prodDir := filepath.Join(t.TempDir(), "Kong")
	if err := os.MkdirAll(prodDir, 0755); err != nil {
		t.Fatal(err)
	}
	prodAlias := filepath.Join(t.TempDir(), "KongAlias")
	if err := os.Symlink(prodDir, prodAlias); err != nil {
		t.Fatal(err)
	}
	isolatedDir := t.TempDir()

	if !allowsDefaultKongCLIHomeDirFor(false, false, prodDir, prodDir) {
		t.Fatal("expected production non-test process to allow default user home")
	}
	if !allowsDefaultKongCLIHomeDirFor(false, false, prodAlias, prodDir) {
		t.Fatal("expected symlinked production state dir to allow default user home")
	}
	if allowsDefaultKongCLIHomeDirFor(false, false, isolatedDir, prodDir) {
		t.Fatal("expected isolated state dir (e.g. canary/temp dir) to deny default user home")
	}
	if allowsDefaultKongCLIHomeDirFor(true, false, prodDir, prodDir) {
		t.Fatal("expected test binary to deny default user home even for production state dir")
	}
	if allowsDefaultKongCLIHomeDirFor(false, true, prodDir, prodDir) {
		t.Fatal("expected MYGO_AUTOMATION run to deny default user home")
	}
	if allowsDefaultKongCLIHomeDirFor(false, false, "", prodDir) || allowsDefaultKongCLIHomeDirFor(false, false, prodDir, "") {
		t.Fatal("expected empty state dir or production dir to fail closed")
	}

	// 2. End-to-end guard: an isolated test Service without explicit KongCLIHomeDir /
	// KONG_CLI_INSTALL_HOME must never rewrite or remove existing Kong symlinks in $HOME.
	fakeUserHome := t.TempDir()
	fakeProdState := filepath.Join(fakeUserHome, "Library", "Application Support", "Kong")
	fakeProdLauncher := filepath.Join(fakeProdState, "bin", "kong")
	localBinLink := filepath.Join(fakeUserHome, ".local", "bin", "kong")
	homeBinLink := filepath.Join(fakeUserHome, "bin", "kong")
	for _, d := range []string{filepath.Dir(fakeProdLauncher), filepath.Dir(localBinLink), filepath.Dir(homeBinLink)} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
	}
	bundledKong := filepath.Join(t.TempDir(), "Contents", "Helpers", "kong")
	if err := os.MkdirAll(filepath.Dir(bundledKong), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bundledKong, []byte("#!/bin/sh\necho kong-helper\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fakeProdLauncher, []byte(renderKongCLILauncherScript(bundledKong, fakeProdState)), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(fakeProdLauncher, localBinLink); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(fakeProdLauncher, homeBinLink); err != nil {
		t.Fatal(err)
	}

	t.Setenv("HOME", fakeUserHome)
	t.Setenv("KONG_CLI_INSTALL_HOME", "")
	t.Setenv("SHELL", "/bin/zsh")
	t.Setenv("ZDOTDIR", "")
	t.Setenv("PATH", filepath.Dir(localBinLink)+":/usr/bin:/bin")

	tempStateDir := t.TempDir()
	svc, err := New(Options{
		StateDir:                 tempStateDir,
		PurePATHOnly:             true,
		KongCLIBundledExecutable: bundledKong,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	if st := svc.KongCLIStatus(context.Background()); st.Supported {
		t.Fatalf("expected KongCLIStatus to report Supported=false in isolated test service, got %+v", st)
	}
	if _, err := os.Lstat(filepath.Join(tempStateDir, "bin", "kong")); !os.IsNotExist(err) {
		t.Fatalf("expected isolated KongCLIStatus not to create temp launcher shim, err=%v", err)
	}
	if _, err := svc.InstallKongCLI(context.Background()); err == nil {
		t.Fatal("expected InstallKongCLI to refuse in isolated test service without explicit home")
	} else {
		var opErr *BinaryOpError
		if !errors.As(err, &opErr) || opErr.Kind != "cli_unsupported" {
			t.Fatalf("expected cli_unsupported from InstallKongCLI, got %v", err)
		}
	}
	if st, err := svc.UninstallKongCLI(context.Background()); err != nil || st.Supported {
		t.Fatalf("expected UninstallKongCLI to no-op cleanly in isolated test service, got st=%+v err=%v", st, err)
	}
	if _, err := svc.AddKongCLIToPath(context.Background()); err == nil {
		t.Fatal("expected AddKongCLIToPath to refuse in isolated test service without explicit home")
	} else {
		var opErr *BinaryOpError
		if !errors.As(err, &opErr) || opErr.Kind != "cli_unsupported" {
			t.Fatalf("expected cli_unsupported from AddKongCLIToPath, got %v", err)
		}
	}

	for _, link := range []string{localBinLink, homeBinLink} {
		gotTarget, rErr := os.Readlink(link)
		if rErr != nil {
			t.Fatalf("expected %s to remain intact, got error: %v", link, rErr)
		}
		if gotTarget != fakeProdLauncher {
			t.Fatalf("expected %s to still point to %s, got %s", link, fakeProdLauncher, gotTarget)
		}
	}
	if _, err := os.Stat(filepath.Join(fakeUserHome, ".zshrc")); !os.IsNotExist(err) {
		t.Fatalf("expected isolated service never to create ~/.zshrc, err=%v", err)
	}

	// 3. Explicit KongCLIHomeDir stays strictly inside home (never scans /opt/homebrew/bin or /usr/local/bin).
	explicitHome := t.TempDir()
	explicitSvc, err := New(Options{
		StateDir:                 t.TempDir(),
		PurePATHOnly:             true,
		KongCLIHomeDir:           explicitHome,
		KongCLIBundledExecutable: bundledKong,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer explicitSvc.Close()
	for _, dir := range explicitSvc.kongCLIKnownDirs(explicitHome) {
		if dir == "/opt/homebrew/bin" || dir == "/usr/local/bin" {
			t.Fatalf("explicit KongCLIHomeDir must never scan global macOS dir %q", dir)
		}
	}
}

func TestKongCLIInstallReplacesDanglingSymlinksAndReportsExactFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX symlink and chmod test")
	}

	homeDir := t.TempDir()
	stateDir := t.TempDir()
	bundleDir := t.TempDir()
	localBin := filepath.Join(homeDir, ".local", "bin")
	homeBin := filepath.Join(homeDir, "bin")
	for _, d := range []string{localBin, homeBin} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
	}
	bundledKong := filepath.Join(bundleDir, "Contents", "Helpers", "kong")
	if err := os.MkdirAll(filepath.Dir(bundledKong), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bundledKong, []byte("#!/bin/sh\necho kong-helper-ok\n"), 0755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("SHELL", "/bin/zsh")
	t.Setenv("ZDOTDIR", "")
	t.Setenv("PATH", localBin+":/usr/bin:/bin")

	svc, err := New(Options{
		StateDir:                 stateDir,
		PurePATHOnly:             true,
		KongCLIHomeDir:           homeDir,
		KongCLIBundledExecutable: bundledKong,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	// 1. Dangling symlinks in both ~/.local/bin/kong and ~/bin/kong (e.g. stale temp-dir links)
	// must be replaced atomically on explicit InstallKongCLI instead of failing as foreign binaries.
	localLink := filepath.Join(localBin, "kong")
	homeLink := filepath.Join(homeBin, "kong")
	if err := os.Symlink(filepath.Join(homeDir, "deleted-test-run", "state", "bin", "kong"), localLink); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/tmp/deleted-test-run-2/state/bin/kong", homeLink); err != nil {
		t.Fatal(err)
	}

	st0 := svc.KongCLIStatus(context.Background())
	if st0.ShadowedBy != "" || st0.InstalledPath != "" {
		t.Fatalf("expected dangling symlinks to report uninstalled and unshadowed, got %+v", st0)
	}
	st1, err := svc.InstallKongCLI(context.Background())
	if err != nil {
		t.Fatalf("InstallKongCLI should replace dangling symlink, got err=%v st=%+v", err, st1)
	}
	if st1.InstalledPath != localLink || !st1.OnPath || st1.ErrorKind != "" {
		t.Fatalf("expected installed at %s on PATH with no error, got %+v", localLink, st1)
	}
	if !kongCLILinkLeadsTo(localLink, filepath.Join(stateDir, "bin", "kong")) {
		t.Fatalf("expected %s to point to launcher", localLink)
	}

	// 2. Live non-executable foreign files in both candidate dirs must NOT be overwritten and must
	// report structured cli_install_occupied with the exact blocking paths.
	if _, err := svc.UninstallKongCLI(context.Background()); err != nil {
		t.Fatalf("UninstallKongCLI: %v", err)
	}
	_ = os.Remove(homeLink)
	if err := os.WriteFile(localLink, []byte("not-kong-1"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(homeLink, []byte("not-kong-2"), 0644); err != nil {
		t.Fatal(err)
	}
	stOcc, err := svc.InstallKongCLI(context.Background())
	if err == nil {
		t.Fatalf("expected InstallKongCLI to refuse overwriting live foreign files, got %+v", stOcc)
	}
	var opErr *BinaryOpError
	if !errors.As(err, &opErr) || opErr.Kind != "cli_install_occupied" {
		t.Fatalf("expected cli_install_occupied error, got %v", err)
	}
	if stOcc.ErrorKind != "cli_install_occupied" || !strings.Contains(stOcc.ErrorPath, localLink) || !strings.Contains(stOcc.ErrorPath, homeLink) {
		t.Fatalf("expected structured occupied paths in state, got %+v", stOcc)
	}
	if got, _ := os.ReadFile(localLink); string(got) != "not-kong-1" {
		t.Fatalf("live foreign file at %s was modified: %q", localLink, string(got))
	}
	// Status polling returns the recorded structured error until resolved.
	stAfterOcc := svc.KongCLIStatus(context.Background())
	if stAfterOcc.ErrorKind != "cli_install_occupied" || !strings.Contains(stAfterOcc.ErrorPath, localLink) {
		t.Fatalf("expected KongCLIStatus to expose recorded error, got %+v", stAfterOcc)
	}

	// 3. Removing the blocking file and installing clears the structured error.
	if err := os.Remove(localLink); err != nil {
		t.Fatal(err)
	}
	stFixed, err := svc.InstallKongCLI(context.Background())
	if err != nil || stFixed.InstalledPath != localLink || stFixed.ErrorKind != "" {
		t.Fatalf("expected clean install after removing blocking file, got st=%+v err=%v", stFixed, err)
	}

	// 4. Unwritable candidate directories report cli_install_not_writable (not cli_install_occupied).
	if _, err := svc.UninstallKongCLI(context.Background()); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(homeLink)
	if os.Geteuid() != 0 {
		if err := os.Chmod(localBin, 0555); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(localBin, 0755)
		if err := os.Chmod(homeBin, 0555); err != nil {
			t.Fatal(err)
		}
		defer os.Chmod(homeBin, 0755)

		stRO, err := svc.InstallKongCLI(context.Background())
		if err == nil {
			t.Fatalf("expected InstallKongCLI to fail on read-only dirs, got %+v", stRO)
		}
		var roErr *BinaryOpError
		if !errors.As(err, &roErr) || roErr.Kind != "cli_install_not_writable" {
			t.Fatalf("expected cli_install_not_writable, got %v", err)
		}
		if stRO.ErrorKind != "cli_install_not_writable" || stRO.ErrorPath != localBin {
			t.Fatalf("expected ErrorKind=cli_install_not_writable ErrorPath=%s, got %+v", localBin, stRO)
		}
	}
}

func TestExternalCLIRuntimesClaudeOpenCodeGrokPiLifecycle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script mock")
	}

	homeDir := t.TempDir()
	stateDir := t.TempDir()
	localBin := filepath.Join(homeDir, ".local", "bin")
	claudeVerDir := filepath.Join(homeDir, ".local", "share", "claude", "versions")
	openCodeBinDir := filepath.Join(homeDir, ".opencode", "bin")
	grokHome := filepath.Join(homeDir, ".grok")
	grokBinDir := filepath.Join(grokHome, "bin")
	grokDownloads := filepath.Join(grokHome, "downloads")
	piBinDir := filepath.Join(homeDir, "pi-bin")

	for _, d := range []string{localBin, claudeVerDir, openCodeBinDir, grokBinDir, grokDownloads, piBinDir} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Seed native Claude Code 2.0.70 (`claude update` upgrades in place to 2.0.80)
	claudeReal := filepath.Join(claudeVerDir, "2.0.70")
	claudeScript := fmt.Sprintf(`#!/bin/sh
if [ "$1" = "--version" ]; then
  echo "2.0.70 (Claude Code)"
  exit 0
fi
if [ "$1" = "update" ]; then
  printf '%%s\n' '#!/bin/sh' 'if [ "$1" = "--version" ]; then echo "2.0.80 (Claude Code)"; exit 0; fi' 'exit 0' > %q
  chmod +x %q
  echo "Updated Claude Code to 2.0.80"
  exit 0
fi
exit 0
`, claudeReal, claudeReal)
	if err := os.WriteFile(claudeReal, []byte(claudeScript), 0755); err != nil {
		t.Fatal(err)
	}
	claudeLink := filepath.Join(localBin, "claude")
	if err := os.Symlink(claudeReal, claudeLink); err != nil {
		t.Fatal(err)
	}

	// 2. Seed OpenCode 1.2.10 curl install (`opencode upgrade --method curl` upgrades to 1.2.12 and checks HOME)
	openCodeBin := filepath.Join(openCodeBinDir, "opencode")
	openCodeHomeLog := filepath.Join(homeDir, "opencode_home.txt")
	openCodeScript := fmt.Sprintf(`#!/bin/sh
if [ "$1" = "--version" ]; then
  echo "opencode 1.2.10"
  exit 0
fi
if [ "$1" = "upgrade" ] && [ "$2" = "--method" ] && [ "$3" = "curl" ]; then
  printf '%%s' "$HOME" > %q
  printf '%%s\n' '#!/bin/sh' 'if [ "$1" = "--version" ]; then echo "opencode 1.2.12"; exit 0; fi' 'exit 0' > %q
  chmod +x %q
  exit 0
fi
exit 1
`, openCodeHomeLog, openCodeBin, openCodeBin)
	if err := os.WriteFile(openCodeBin, []byte(openCodeScript), 0755); err != nil {
		t.Fatal(err)
	}

	// 3. Seed Grok 0.1.8 script install (`grok update` checks GROK_HOME and stripped npm_config_user_agent)
	grokBin := filepath.Join(grokBinDir, "grok")
	grokEnvLog := filepath.Join(homeDir, "grok_env.txt")
	grokScript := fmt.Sprintf(`#!/bin/sh
if [ "$1" = "--version" ]; then
  echo "grok 0.1.8"
  exit 0
fi
if [ "$1" = "update" ]; then
  printf 'GROK_HOME=%%s|UA=%%s|ALLOW=%%s' "$GROK_HOME" "$npm_config_user_agent" "$npm_config_allow_scripts" > %q
  printf '%%s\n' '#!/bin/sh' 'if [ "$1" = "--version" ]; then echo "grok 0.1.9"; exit 0; fi' 'exit 0' > %q
  chmod +x %q
  exit 0
fi
exit 1
`, grokEnvLog, grokBin, grokBin)
	if err := os.WriteFile(grokBin, []byte(grokScript), 0755); err != nil {
		t.Fatal(err)
	}

	// 4. Pi starts NOT installed; custom install command writes pi 0.52.0, and `pi update --self` upgrades to 0.53.0
	piBin := filepath.Join(piBinDir, "pi")
	piInstaller := filepath.Join(homeDir, "install-pi.sh")
	piInstallerScript := fmt.Sprintf(`#!/bin/sh
printf '%%s\n' '#!/bin/sh' \
  'if [ "$1" = "--version" ]; then echo "pi 0.52.0"; exit 0; fi' \
  'if [ "$1" = "update" ] && [ "$2" = "--self" ]; then' \
  '  printf "%%s\n" "#!/bin/sh" "if [ \"\$1\" = \"--version\" ]; then echo \"pi 0.53.0\"; exit 0; fi" "exit 0" > %q' \
  '  chmod +x %q' \
  '  exit 0' \
  'fi' \
  'exit 0' > %q
chmod +x %q
`, piBin, piBin, piBin, piBin)
	if err := os.WriteFile(piInstaller, []byte(piInstallerScript), 0755); err != nil {
		t.Fatal(err)
	}

	// Mock Claude releases + npm registry server
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/claude/latest":
			_, _ = w.Write([]byte("2.0.80\n"))
		case "/npm/opencode-ai/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{"version": "1.2.12"})
		case "/npm/@xai-official/grok/latest", "/npm/@xai-official%2Fgrok/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{"version": "0.1.9"})
		case "/npm/@earendil-works/pi-coding-agent/latest", "/npm/@earendil-works%2Fpi-coding-agent/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{"version": "0.53.0"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	t.Setenv("HOME", homeDir)
	t.Setenv("npm_config_user_agent", "npm/10.9.0 node/v22.0.0")
	t.Setenv("PATH", strings.Join([]string{localBin, openCodeBinDir, grokBinDir, piBinDir, "/usr/bin", "/bin"}, ":"))

	svc, err := New(Options{
		StateDir:          stateDir,
		PurePATHOnly:      true,
		ClaudeReleasesURL: srv.URL + "/claude",
		NPMRegistryURL:    srv.URL + "/npm",
		ExternalInstallCommands: map[string][]string{
			agentproto.EnginePi: {"/bin/sh", piInstaller},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	waitExt := func(driver string, pred func(agentproto.ProviderBinaryState) bool) agentproto.ProviderBinaryState {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		var last agentproto.ProviderBinaryState
		for time.Now().Before(deadline) {
			st, err := svc.ExternalCLIBinaryStatus(context.Background(), driver)
			if err != nil {
				t.Fatal(err)
			}
			last = st
			if pred(st) {
				return st
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s state; last=%+v", driver, last)
		return last
	}

	// Verify initial detection across all 4 drivers
	all := svc.ExternalCLIRuntimesStatus(context.Background())
	if !all[agentproto.EngineClaude].Installed || all[agentproto.EngineClaude].Source != agentproto.BinarySourceNative || all[agentproto.EngineClaude].InstalledVersion != "2.0.70" {
		t.Fatalf("unexpected initial Claude state: %+v", all[agentproto.EngineClaude])
	}
	if !all[agentproto.EngineOpenCode].Installed || all[agentproto.EngineOpenCode].Source != agentproto.BinarySourceNative || all[agentproto.EngineOpenCode].InstalledVersion != "1.2.10" {
		t.Fatalf("unexpected initial OpenCode state: %+v", all[agentproto.EngineOpenCode])
	}
	if !all[agentproto.EngineGrok].Installed || all[agentproto.EngineGrok].InstalledVersion != "0.1.8" {
		t.Fatalf("unexpected initial Grok state: %+v", all[agentproto.EngineGrok])
	}
	if all[agentproto.EnginePi].Installed || !all[agentproto.EnginePi].CanInstallManaged {
		t.Fatalf("expected Pi uninstalled & installable, got %+v", all[agentproto.EnginePi])
	}

	// Check & update Claude Code (2.0.70 -> 2.0.80)
	chkClaude, err := svc.CheckExternalCLIBinaryUpdates(context.Background(), agentproto.EngineClaude)
	if err != nil || !chkClaude.UpdateAvailable || chkClaude.LatestVersion != "2.0.80" || !chkClaude.CanUpdate {
		t.Fatalf("CheckExternalCLIBinaryUpdates(claude): st=%+v err=%v", chkClaude, err)
	}
	if _, err := svc.StartExternalCLIBinaryUpdate(context.Background(), agentproto.EngineClaude); err != nil {
		t.Fatal(err)
	}
	waitExt(agentproto.EngineClaude, func(st agentproto.ProviderBinaryState) bool {
		return st.Phase == agentproto.BinaryPhaseSucceeded && st.InstalledVersion == "2.0.80"
	})

	// Check & update OpenCode 1.x (1.2.10 -> 1.2.12 via opencode-ai feed & HOME preservation)
	chkOC, err := svc.CheckExternalCLIBinaryUpdates(context.Background(), agentproto.EngineOpenCode)
	if err != nil || !chkOC.UpdateAvailable || chkOC.LatestVersion != "1.2.12" {
		t.Fatalf("CheckExternalCLIBinaryUpdates(opencode): st=%+v err=%v", chkOC, err)
	}
	if _, err := svc.StartExternalCLIBinaryUpdate(context.Background(), agentproto.EngineOpenCode); err != nil {
		t.Fatal(err)
	}
	waitExt(agentproto.EngineOpenCode, func(st agentproto.ProviderBinaryState) bool {
		return st.Phase == agentproto.BinaryPhaseSucceeded && st.InstalledVersion == "1.2.12"
	})
	if gotHome, _ := os.ReadFile(openCodeHomeLog); !sameBinaryPath(string(gotHome), homeDir) {
		t.Fatalf("expected OpenCode upgrade HOME=%s, got %q", homeDir, string(gotHome))
	}

	// Check & update Grok (0.1.8 -> 0.1.9 with GROK_HOME and stripped npm_config_user_agent)
	chkGrok, err := svc.CheckExternalCLIBinaryUpdates(context.Background(), agentproto.EngineGrok)
	if err != nil || !chkGrok.UpdateAvailable || chkGrok.LatestVersion != "0.1.9" {
		t.Fatalf("CheckExternalCLIBinaryUpdates(grok): st=%+v err=%v", chkGrok, err)
	}
	if _, err := svc.StartExternalCLIBinaryUpdate(context.Background(), agentproto.EngineGrok); err != nil {
		t.Fatal(err)
	}
	waitExt(agentproto.EngineGrok, func(st agentproto.ProviderBinaryState) bool {
		return st.Phase == agentproto.BinaryPhaseSucceeded && st.InstalledVersion == "0.1.9"
	})
	realGrokHome := grokHome
	if r, err := filepath.EvalSymlinks(grokHome); err == nil {
		realGrokHome = r
	}
	wantGrokEnv := fmt.Sprintf("GROK_HOME=%s|UA=|ALLOW=@xai-official/grok", realGrokHome)
	if gotEnv, _ := os.ReadFile(grokEnvLog); string(gotEnv) != wantGrokEnv && string(gotEnv) != fmt.Sprintf("GROK_HOME=%s|UA=|ALLOW=@xai-official/grok", grokHome) {
		t.Fatalf("expected Grok update env %q, got %q", wantGrokEnv, string(gotEnv))
	}

	// Install Pi (0.52.0), then auto-update when idle (`UpdatePolicy == "auto"`) -> 0.53.0!
	if _, err := svc.StartExternalCLIBinaryInstall(context.Background(), agentproto.EnginePi); err != nil {
		t.Fatalf("StartExternalCLIBinaryInstall(pi): %v", err)
	}
	waitExt(agentproto.EnginePi, func(st agentproto.ProviderBinaryState) bool {
		return st.Phase == agentproto.BinaryPhaseSucceeded && st.Installed && st.InstalledVersion == "0.52.0"
	})
	_ = svc.ConfigureExternalCLISharedPolicy(context.Background(), agentproto.BinaryUpdatePolicyAuto, 2)
	_ = svc.MaybeAutoCheckExternalCLIBinaries(context.Background(), true)
	waitExt(agentproto.EnginePi, func(st agentproto.ProviderBinaryState) bool {
		return st.Phase == agentproto.BinaryPhaseSucceeded && st.InstalledVersion == "0.53.0" && !st.UpdateAvailable
	})
}
