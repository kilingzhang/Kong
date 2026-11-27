package agentsvc

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
)

type mockTarArchive struct {
	Data   []byte
	SHA256 string
	Size   int64
}

func makeMockCodexScript(version string, logFile string) string {
	var b strings.Builder
	b.WriteString("#!/bin/sh\n")
	if logFile != "" {
		fmt.Fprintf(&b, "echo \"$*\" >> %q\n", logFile)
	}
	b.WriteString("if [ \"$1\" = \"--version\" ]; then\n")
	fmt.Fprintf(&b, "  echo \"codex-cli %s\"\n", version)
	b.WriteString("  exit 0\n")
	b.WriteString("fi\n")
	b.WriteString("if [ \"$1\" = \"app-server\" ] && [ \"$2\" = \"--help\" ]; then\n")
	b.WriteString("  echo \"codex app-server\"\n")
	b.WriteString("  exit 0\n")
	b.WriteString("fi\n")
	b.WriteString("exit 0\n")
	return b.String()
}

func buildMockCodexPackageArchive(t *testing.T, version, target, badEntryName string, addSymlink bool) mockTarArchive {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)

	writeFile := func(name string, mode int64, body []byte) {
		t.Helper()
		hdr := &tar.Header{
			Name:     name,
			Mode:     mode,
			Size:     int64(len(body)),
			Typeflag: tar.TypeReg,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(body); err != nil {
			t.Fatal(err)
		}
	}

	manifest, _ := json.Marshal(map[string]any{
		"layoutVersion": 1,
		"version":       version,
		"target":        target,
		"entrypoint":    "bin/codex",
	})
	writeFile("codex-package.json", 0644, manifest)
	writeFile("bin/codex", 0755, []byte(makeMockCodexScript(version, "")))
	writeFile("bin/codex-code-mode-host", 0755, []byte("#!/bin/sh\nexit 0\n"))
	writeFile("codex-path/rg", 0755, []byte("#!/bin/sh\nexit 0\n"))

	if badEntryName != "" {
		writeFile(badEntryName, 0644, []byte("evil"))
	}
	if addSymlink {
		if err := tw.WriteHeader(&tar.Header{
			Name:     "bin/evil-link",
			Linkname: "/etc/passwd",
			Typeflag: tar.TypeSymlink,
			Mode:     0777,
		}); err != nil {
			t.Fatal(err)
		}
	}

	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}

	data := buf.Bytes()
	sum := sha256.Sum256(data)
	return mockTarArchive{
		Data:   data,
		SHA256: hex.EncodeToString(sum[:]),
		Size:   int64(len(data)),
	}
}

func waitBinaryState(t *testing.T, svc *Service, timeout time.Duration, pred func(CodexBinaryState) bool) CodexBinaryState {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		st := svc.CodexBinaryStatus(context.Background())
		if pred(st) {
			return st
		}
		time.Sleep(15 * time.Millisecond)
	}
	st := svc.CodexBinaryStatus(context.Background())
	t.Fatalf("timed out waiting for binary state; last=%+v", st)
	return st
}

func TestAgentBinManagedInstallCancelUpdateAndUninstall(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script mock")
	}
	target := agentHostTarget()
	if target == "" {
		t.Skip("unsupported host target")
	}

	pkg169 := buildMockCodexPackageArchive(t, "0.169.0", target, "", false)
	pkg170 := buildMockCodexPackageArchive(t, "0.170.0", target, "", false)

	var (
		mu              sync.Mutex
		activeVersion   = "0.169.0"
		activeArchive   = pkg169
		archiveURLPath  = "/pkg-0.169.0.tar.gz"
		blockDownload   bool
		downloadStarted = make(chan struct{}, 4)
		releaseBlock    = make(chan struct{})
	)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		ver := activeVersion
		urlPath := archiveURLPath
		arc := activeArchive
		shouldBlock := blockDownload
		mu.Unlock()

		switch r.URL.Path {
		case "/feed":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"version": ver,
				"assets": map[string]any{
					target: map[string]any{
						"version":       ver,
						"target":        target,
						"url":           srv.URL + urlPath,
						"sha256":        arc.SHA256,
						"archive_bytes": arc.Size,
					},
				},
			})
		case "/pkg-0.169.0.tar.gz", "/pkg-0.170.0.tar.gz":
			w.Header().Set("Content-Length", fmt.Sprintf("%d", arc.Size))
			w.WriteHeader(http.StatusOK)
			half := len(arc.Data) / 2
			_, _ = w.Write(arc.Data[:half])
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			if shouldBlock {
				select {
				case downloadStarted <- struct{}{}:
				default:
				}
				select {
				case <-r.Context().Done():
					return
				case <-releaseBlock:
				}
			}
			_, _ = w.Write(arc.Data[half:])
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	stateDir := t.TempDir()
	emptyPathDir := t.TempDir()
	t.Setenv("PATH", emptyPathDir)

	var (
		evMu   sync.Mutex
		events []CodexBinaryState
	)
	svc, err := New(Options{
		StateDir:       stateDir,
		ReleaseFeedURL: srv.URL + "/feed",
		PurePATHOnly:   true,
		OnBinaryStateChanged: func(st CodexBinaryState) {
			evMu.Lock()
			events = append(events, st)
			evMu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("New service: %v", err)
	}
	defer svc.Close()

	// 1. Initial uninstalled state.
	initSt := svc.CodexBinaryStatus(context.Background())
	if initSt.Installed || !initSt.CanInstallManaged || initSt.Phase != BinaryPhaseIdle {
		t.Fatalf("unexpected initial state: %+v", initSt)
	}

	// 2. Install 0.169.0 -> succeeds + sets active.json + prepends codex-path on resolveRuntimeEnvironment.
	if _, err := svc.StartCodexBinaryInstall(context.Background(), CodexInstallOptions{}); err != nil {
		t.Fatalf("StartCodexBinaryInstall: %v", err)
	}
	installedSt := waitBinaryState(t, svc, 5*time.Second, func(st CodexBinaryState) bool {
		return st.Phase == BinaryPhaseSucceeded && st.InstalledVersion == "0.169.0"
	})
	if installedSt.Source != BinarySourceManaged || installedSt.ProtocolMode != ProtocolModeV2 || !installedSt.CanRemoveManaged {
		t.Fatalf("unexpected installed state: %+v", installedSt)
	}
	binPath, env, err := svc.resolveRuntimeEnvironment(context.Background())
	if err != nil || !strings.HasSuffix(binPath, filepath.Join("0.169.0", "bin", "codex")) {
		t.Fatalf("resolveRuntimeEnvironment = (%q, %v)", binPath, err)
	}
	var resolvedEnvPath string
	for _, kv := range env {
		if strings.HasPrefix(kv, "PATH=") {
			resolvedEnvPath = strings.TrimPrefix(kv, "PATH=")
		}
	}
	if !strings.Contains(resolvedEnvPath, filepath.Join("0.169.0", "codex-path")) {
		t.Fatalf("expected codex-path prepended to child PATH, got %q", resolvedEnvPath)
	}

	// 3. Switch feed to 0.170.0 and check updates -> UpdateAvailable=true.
	mu.Lock()
	activeVersion = "0.170.0"
	activeArchive = pkg170
	archiveURLPath = "/pkg-0.170.0.tar.gz"
	blockDownload = true
	mu.Unlock()

	chkSt, err := svc.CheckCodexBinaryUpdates(context.Background())
	if err != nil {
		t.Fatalf("CheckCodexBinaryUpdates: %v", err)
	}
	if !chkSt.UpdateAvailable || chkSt.LatestVersion != "0.170.0" || !chkSt.CanUpdate {
		t.Fatalf("expected 0.170.0 update available, got %+v", chkSt)
	}

	// 4. Start update and cancel mid-download -> transitions to cancelled, 0.169.0 preserved!
	updSt, err := svc.StartCodexBinaryUpdate(context.Background())
	if err != nil {
		t.Fatalf("StartCodexBinaryUpdate: %v", err)
	}
	select {
	case <-downloadStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for blocked download chunk")
	}
	if _, err := svc.CancelCodexBinaryInstall(context.Background(), updSt.OperationID); err != nil {
		t.Fatalf("CancelCodexBinaryInstall: %v", err)
	}
	cancelSt := waitBinaryState(t, svc, 5*time.Second, func(st CodexBinaryState) bool {
		return st.Phase == BinaryPhaseCancelled
	})
	if cancelSt.InstalledVersion != "0.169.0" {
		t.Fatalf("cancel modified previous active version: %+v", cancelSt)
	}

	// 5. Unblock download, retry update -> upgrades cleanly to 0.170.0.
	mu.Lock()
	blockDownload = false
	mu.Unlock()
	close(releaseBlock)

	if _, err := svc.StartCodexBinaryUpdate(context.Background()); err != nil {
		t.Fatalf("StartCodexBinaryUpdate retry: %v", err)
	}
	upgradedSt := waitBinaryState(t, svc, 5*time.Second, func(st CodexBinaryState) bool {
		return st.Phase == BinaryPhaseSucceeded && st.InstalledVersion == "0.170.0"
	})
	if upgradedSt.UpdateAvailable || !upgradedSt.CanRemoveManaged {
		t.Fatalf("unexpected upgraded state: %+v", upgradedSt)
	}

	// 6. Active session guard blocks uninstall.
	svc.setActiveTurn("sess-1", "turn-1")
	if _, err := svc.UninstallCodexBinary(context.Background()); err == nil {
		t.Fatal("expected uninstall to fail while turn is active")
	} else {
		var opErr *BinaryOpError
		if !errors.As(err, &opErr) || opErr.Kind != "active_sessions" {
			t.Fatalf("expected active_sessions error, got %v", err)
		}
	}
	svc.clearActiveTurn("sess-1")

	// 7. Custom path inside managed dir blocks uninstall.
	insidePath := filepath.Join(stateDir, "tools", "codex", "0.170.0", "bin", "codex")
	if _, err := svc.ConfigureCodexBinary(context.Background(), CodexBinaryConfig{
		Mode:             BinaryModeCustom,
		CustomBinaryPath: insidePath,
	}); err != nil {
		t.Fatalf("ConfigureCodexBinary inside managed: %v", err)
	}
	if _, err := svc.UninstallCodexBinary(context.Background()); err == nil {
		t.Fatal("expected uninstall to fail when custom path points inside managed dir")
	} else {
		var opErr *BinaryOpError
		if !errors.As(err, &opErr) || opErr.Kind != "custom_path_in_managed" {
			t.Fatalf("expected custom_path_in_managed error, got %v", err)
		}
	}

	// Switch back to Managed mode and uninstall cleanly.
	if _, err := svc.ConfigureCodexBinary(context.Background(), CodexBinaryConfig{
		Mode:             BinaryModeManaged,
		CustomBinaryPath: "",
	}); err != nil {
		t.Fatalf("ConfigureCodexBinary managed: %v", err)
	}
	removedSt, err := svc.UninstallCodexBinary(context.Background())
	if err != nil {
		t.Fatalf("UninstallCodexBinary: %v", err)
	}
	if removedSt.Installed || removedSt.ManagedInstalled || removedSt.CanRemoveManaged || removedSt.Config.Mode != BinaryModeAuto {
		t.Fatalf("unexpected state after uninstall: %+v", removedSt)
	}

	evMu.Lock()
	evCount := len(events)
	evMu.Unlock()
	if evCount < 4 {
		t.Fatalf("expected streamed binary state events, got %d", evCount)
	}
}

func TestAgentBinRejectsBadChecksumAndUnsafeTar(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script mock")
	}
	target := agentHostTarget()
	if target == "" {
		t.Skip("unsupported host target")
	}

	validPkg := buildMockCodexPackageArchive(t, "0.169.0", target, "", false)
	traversalPkg := buildMockCodexPackageArchive(t, "0.169.0", target, "../escape.txt", false)
	symlinkPkg := buildMockCodexPackageArchive(t, "0.169.0", target, "", true)

	cases := []struct {
		name     string
		archive  mockTarArchive
		sha256   string
		wantKind string
	}{
		{"checksum_mismatch", validPkg, strings.Repeat("0", 64), "checksum_mismatch"},
		{"path_traversal", traversalPkg, traversalPkg.SHA256, "extract_failed"},
		{"symlink_entry", symlinkPkg, symlinkPkg.SHA256, "extract_failed"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var srv *httptest.Server
			srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/feed":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"version": "0.169.0",
						"assets": map[string]any{
							target: map[string]any{
								"version":       "0.169.0",
								"target":        target,
								"url":           srv.URL + "/pkg.tar.gz",
								"sha256":        tc.sha256,
								"archive_bytes": tc.archive.Size,
							},
						},
					})
				case "/pkg.tar.gz":
					_, _ = w.Write(tc.archive.Data)
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()

			stateDir := t.TempDir()
			t.Setenv("PATH", t.TempDir())
			svc, err := New(Options{
				StateDir:       stateDir,
				ReleaseFeedURL: srv.URL + "/feed",
				PurePATHOnly:   true,
			})
			if err != nil {
				t.Fatal(err)
			}
			defer svc.Close()

			if _, err := svc.StartCodexBinaryInstall(context.Background(), CodexInstallOptions{}); err != nil {
				t.Fatal(err)
			}
			st := waitBinaryState(t, svc, 5*time.Second, func(st CodexBinaryState) bool {
				return st.Phase == BinaryPhaseFailed
			})
			if st.ErrorKind != tc.wantKind {
				t.Fatalf("expected error kind %q, got %+v", tc.wantKind, st)
			}
			if st.Installed || st.ManagedInstalled {
				t.Fatalf("expected failed install to leave nothing installed: %+v", st)
			}
		})
	}
}

func TestAgentBinOwnershipDetectionAndHomebrewUpgrade(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script mock")
	}

	// Verify ownership pattern detection across package managers.
	for _, tc := range []struct {
		resolved string
		real     string
		wantSrc  string
		wantCmd  string
	}{
		{"/opt/homebrew/bin/codex", "/opt/homebrew/Caskroom/codex/0.168.0/bin/codex", BinarySourceHomebrew, "brew upgrade --cask codex"},
		{"/opt/homebrew/bin/codex", "/opt/homebrew/Cellar/codex/0.168.0/bin/codex", BinarySourceHomebrew, "brew upgrade codex"},
		{"/usr/local/bin/codex", "/usr/local/lib/node_modules/@openai/codex/bin/codex.js", BinarySourceNpm, "npm install -g @openai/codex@latest"},
		{"/Users/example/Library/pnpm/codex", "/Users/example/Library/pnpm/codex", BinarySourcePnpm, "pnpm add -g @openai/codex@latest"},
		{"/Users/example/.bun/bin/codex", "/Users/example/.bun/bin/codex", BinarySourceBun, "bun i -g @openai/codex@latest"},
		{"/Users/example/.volta/bin/codex", "/Users/example/.volta/tools/shared/volta-shim", BinarySourceVolta, "volta install @openai/codex@latest"},
		{"/Users/example/.local/share/mise/shims/codex", "/Users/example/.local/share/mise/installs/codex/0.168.0/codex", BinarySourceMise, "mise upgrade codex"},
	} {
		src, cmd, _, _ := detectBinaryOwnership(tc.resolved, tc.real, nil, "")
		if src != tc.wantSrc || cmd != tc.wantCmd {
			t.Fatalf("detectBinaryOwnership(%q, %q) = (%q, %q), want (%q, %q)", tc.resolved, tc.real, src, cmd, tc.wantSrc, tc.wantCmd)
		}
	}

	// End-to-end mock Homebrew Cask upgrade with ANSI progress lines.
	prefix := t.TempDir()
	binDir := filepath.Join(prefix, "bin")
	caskBinDir := filepath.Join(prefix, "Caskroom", "codex", "0.168.0", "bin")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(caskBinDir, 0755); err != nil {
		t.Fatal(err)
	}
	realCodex := filepath.Join(caskBinDir, "codex")
	if err := os.WriteFile(realCodex, []byte(makeMockCodexScript("0.168.0", "")), 0755); err != nil {
		t.Fatal(err)
	}
	symlinkCodex := filepath.Join(binDir, "codex")
	if err := os.Symlink(realCodex, symlinkCodex); err != nil {
		t.Fatal(err)
	}

	// Mock brew command: handles `info --json=v2 --cask codex` and `upgrade --cask codex`.
	brewPath := filepath.Join(binDir, "brew")
	brewScript := fmt.Sprintf(`#!/bin/sh
if [ "$1" = "info" ]; then
  echo '{"casks":[{"version":"0.169.0"}]}'
  exit 0
fi
if [ "$1" = "upgrade" ]; then
  printf '\033[32m==> Downloading codex 0.169.0...\033[0m\n'
  sleep 0.25
  printf '#!/bin/sh\nif [ "$1" = "--version" ]; then echo "codex-cli 0.169.0"; fi\n' > %q
  chmod +x %q
  printf '==> Upgraded codex 0.169.0\n'
  exit 0
fi
exit 1
`, realCodex, realCodex)
	if err := os.WriteFile(brewPath, []byte(brewScript), 0755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("PATH", binDir)
	svc, err := New(Options{
		StateDir:     t.TempDir(),
		PurePATHOnly: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	st := svc.CodexBinaryStatus(context.Background())
	if !st.Installed || st.Source != BinarySourceHomebrew || st.InstalledVersion != "0.168.0" {
		t.Fatalf("expected detected homebrew 0.168.0 install, got %+v", st)
	}

	reuseSt, err := svc.StartCodexBinaryInstall(context.Background(), CodexInstallOptions{})
	if err != nil {
		t.Fatalf("StartCodexBinaryInstall reuse local: %v", err)
	}
	if reuseSt.Phase != BinaryPhaseSucceeded || reuseSt.Source != BinarySourceHomebrew || reuseSt.ManagedInstalled {
		t.Fatalf("expected StartCodexBinaryInstall to reuse local homebrew runtime without managed download, got %+v", reuseSt)
	}

	chkSt, err := svc.CheckCodexBinaryUpdates(context.Background())
	if err != nil {
		t.Fatalf("CheckCodexBinaryUpdates homebrew: %v", err)
	}
	if !chkSt.UpdateAvailable || chkSt.LatestVersion != "0.169.0" || !chkSt.CanUpdate {
		t.Fatalf("expected homebrew update available to 0.169.0, got %+v", chkSt)
	}

	if _, err := svc.StartCodexBinaryUpdate(context.Background()); err != nil {
		t.Fatalf("StartCodexBinaryUpdate homebrew: %v", err)
	}
	doneSt := waitBinaryState(t, svc, 5*time.Second, func(st CodexBinaryState) bool {
		return st.Phase == BinaryPhaseSucceeded && st.InstalledVersion == "0.169.0"
	})
	if doneSt.UpdateAvailable {
		t.Fatalf("expected UpdateAvailable=false after upgrade: %+v", doneSt)
	}
}

func TestAgentBinFingerprintCacheZeroDuplicateProbesAndCustomMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script mock")
	}
	binDir := t.TempDir()
	logPath := filepath.Join(t.TempDir(), "calls.log")
	codexBin := filepath.Join(binDir, "codex")
	if err := os.WriteFile(codexBin, []byte(makeMockCodexScript("0.110.0", logPath)), 0755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("PATH", t.TempDir())
	svc, err := New(Options{
		StateDir:     t.TempDir(),
		PurePATHOnly: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	// Invalid custom path fails without falling back.
	_, err = svc.ConfigureCodexBinary(context.Background(), CodexBinaryConfig{
		Mode:             BinaryModeCustom,
		CustomBinaryPath: filepath.Join(t.TempDir(), "missing-codex"),
	})
	if err != nil {
		t.Fatal(err)
	}
	badSt := svc.CodexBinaryStatus(context.Background())
	if badSt.Installed || badSt.ErrorKind != "custom_path_invalid" {
		t.Fatalf("expected custom_path_invalid, got %+v", badSt)
	}

	// Valid custom path running legacy version 0.110.0.
	legacySt, err := svc.ConfigureCodexBinary(context.Background(), CodexBinaryConfig{
		Mode:             BinaryModeCustom,
		CustomBinaryPath: codexBin,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !legacySt.Installed || legacySt.Compatibility != "legacy" || legacySt.ProtocolMode != ProtocolModeLegacy || legacySt.Source != BinarySourceCustom {
		t.Fatalf("expected legacy custom binary, got %+v", legacySt)
	}

	// Repeated idle status checks must reuse fingerprint cache (0 extra --version subprocesses).
	for range 5 {
		_ = svc.CodexBinaryStatus(context.Background())
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 1 {
		t.Fatalf("expected exactly 1 --version invocation with fingerprint cache, got %d (%v)", len(lines), lines)
	}
}

func TestAgentBinIdleRecycleVsActiveRestartFlag(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script mock")
	}
	binDirA := t.TempDir()
	binDirB := t.TempDir()
	binA := filepath.Join(binDirA, "codex-a")
	binB := filepath.Join(binDirB, "codex-b")
	if err := os.WriteFile(binA, []byte(makeMockCodexScript("0.169.0", "")), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(binB, []byte(makeMockCodexScript("0.170.0", "")), 0755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("PATH", t.TempDir())
	svc, err := New(Options{
		StateDir:     t.TempDir(),
		PurePATHOnly: true,
		ProcessFactory: func(ctx context.Context) (*appserver.Process, string, error) {
			client := protocol.NewClient(&mockTransport{})
			return appserver.NewProcessFromClient(client), binA, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	// Seed proc manually without spawning a real subprocess.
	mockProc := appserver.NewProcessFromClient(protocol.NewClient(&mockTransport{}))
	svc.codex.proc.mu.Lock()
	svc.codex.proc.proc = mockProc
	svc.codex.proc.codexPath = binA
	svc.codex.proc.mu.Unlock()

	if _, err := svc.ConfigureCodexBinary(context.Background(), CodexBinaryConfig{
		Mode:             BinaryModeCustom,
		CustomBinaryPath: binA,
	}); err != nil {
		t.Fatal(err)
	}

	// Active turn blocks immediate process close and sets RestartRequired=true.
	svc.setActiveTurn("sess-active", "turn-active")
	stActive, err := svc.ConfigureCodexBinary(context.Background(), CodexBinaryConfig{
		Mode:             BinaryModeCustom,
		CustomBinaryPath: binB,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !stActive.DaemonRunning || !stActive.RestartRequired {
		t.Fatalf("expected running daemon to stay alive with RestartRequired=true during active turn, got %+v", stActive)
	}

	// Clearing active turn and re-syncing cleanly recycles idle proc.
	svc.clearActiveTurn("sess-active")
	if _, _, err := svc.resolveAndSyncDaemon(context.Background()); err != nil {
		t.Fatal(err)
	}
	stIdle := svc.CodexBinaryStatus(context.Background())
	if stIdle.DaemonRunning || stIdle.RestartRequired {
		t.Fatalf("expected idle daemon to recycle cleanly, got %+v", stIdle)
	}
}

func TestAgentSamePathUpgradeAndAutoDeferredRecycleOnTurnEnd(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script mock")
	}

	prefixDir := t.TempDir()
	binDir := filepath.Join(prefixDir, "bin")
	pkgBinDir := filepath.Join(prefixDir, "lib", "node_modules", "@openai", "codex", "bin")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(pkgBinDir, 0755); err != nil {
		t.Fatal(err)
	}

	realCodex := filepath.Join(pkgBinDir, "codex")
	linkCodex := filepath.Join(binDir, "codex")
	if err := os.WriteFile(realCodex, []byte(makeMockCodexScript("0.169.0", "")), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realCodex, linkCodex); err != nil {
		t.Fatal(err)
	}

	nextVersionFile := filepath.Join(prefixDir, "next_version.txt")
	if err := os.WriteFile(nextVersionFile, []byte("0.170.0"), 0644); err != nil {
		t.Fatal(err)
	}

	// Mock npm overwrites realCodex in place at the exact same path using shell builtins only.
	npmScript := fmt.Sprintf(`#!/bin/sh
read -r ver < %q
printf '%%s\n' '#!/bin/sh' \
  'if [ "$1" = "--version" ]; then' \
  "  echo \"codex-cli $ver\"" \
  '  exit 0' \
  'fi' \
  'if [ "$1" = "app-server" ] && [ "$2" = "--help" ]; then' \
  '  echo "codex app-server"' \
  '  exit 0' \
  'fi' \
  'exit 0' > %q
`, nextVersionFile, realCodex)
	npmBin := filepath.Join(binDir, "npm")
	if err := os.WriteFile(npmBin, []byte(npmScript), 0755); err != nil {
		t.Fatal(err)
	}

	target := agentHostTarget()
	if target == "" {
		t.Skip("unsupported host target")
	}

	var feedMu sync.Mutex
	feedLatest := "0.170.0"
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		feedMu.Lock()
		ver := feedLatest
		feedMu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"version": ver,
			"assets": map[string]any{
				target: map[string]any{
					"version":       ver,
					"target":        target,
					"url":           srv.URL + "/pkg.tar.gz",
					"sha256":        strings.Repeat("a", 64),
					"archive_bytes": 1024,
				},
			},
		})
	}))
	defer srv.Close()

	var evMu sync.Mutex
	var events []CodexBinaryState

	t.Setenv("PATH", binDir)
	svc, err := New(Options{
		StateDir:       t.TempDir(),
		ReleaseFeedURL: srv.URL,
		PurePATHOnly:   true,
		OnBinaryStateChanged: func(st CodexBinaryState) {
			evMu.Lock()
			events = append(events, st)
			evMu.Unlock()
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	seedRunningDaemon := func(binPath string) {
		proc := appserver.NewProcessFromClient(protocol.NewClient(&mockTransport{}))
		svc.codex.proc.mu.Lock()
		svc.codex.proc.proc = proc
		svc.codex.proc.codexPath = binPath
		svc.codex.proc.needsRecycle = false
		svc.codex.proc.forceRecycle = false
		svc.codex.proc.mu.Unlock()
	}

	// 1. Same-path npm upgrade while idle MUST recycle the running daemon automatically.
	seedRunningDaemon(linkCodex)
	chk1, err := svc.CheckCodexBinaryUpdates(context.Background())
	if err != nil {
		t.Fatalf("CheckCodexBinaryUpdates(0.170.0): %v", err)
	}
	if chk1.Source != BinarySourceNpm || !chk1.UpdateAvailable || !chk1.CanUpdate {
		t.Fatalf("expected npm update available, got %+v", chk1)
	}
	if _, err := svc.StartCodexBinaryUpdate(context.Background()); err != nil {
		t.Fatalf("StartCodexBinaryUpdate(idle): %v", err)
	}
	idleUpgraded := waitBinaryState(t, svc, 5*time.Second, func(st CodexBinaryState) bool {
		return st.Phase == BinaryPhaseSucceeded && st.InstalledVersion == "0.170.0"
	})
	if idleUpgraded.DaemonRunning || idleUpgraded.RestartRequired {
		t.Fatalf("expected same-path idle upgrade to recycle daemon immediately, got %+v", idleUpgraded)
	}

	// 2. Same-path npm upgrade during an active turn defers with RestartRequired=true,
	//    and finishing the active turn via clearActiveTurn automatically recycles the daemon.
	if err := os.WriteFile(nextVersionFile, []byte("0.171.0"), 0644); err != nil {
		t.Fatal(err)
	}
	feedMu.Lock()
	feedLatest = "0.171.0"
	feedMu.Unlock()

	seedRunningDaemon(linkCodex)
	svc.setActiveTurn("sess-busy", "turn-busy")

	if _, err := svc.CheckCodexBinaryUpdates(context.Background()); err != nil {
		t.Fatalf("CheckCodexBinaryUpdates(0.171.0): %v", err)
	}
	if _, err := svc.StartCodexBinaryUpdate(context.Background()); err != nil {
		t.Fatalf("StartCodexBinaryUpdate(active): %v", err)
	}
	deferredSt := waitBinaryState(t, svc, 5*time.Second, func(st CodexBinaryState) bool {
		return st.Phase == BinaryPhaseSucceeded && st.InstalledVersion == "0.171.0"
	})
	if !deferredSt.DaemonRunning || !deferredSt.RestartRequired {
		t.Fatalf("expected active turn to keep daemon running with RestartRequired=true after same-path upgrade, got %+v", deferredSt)
	}

	// Ending the active turn without calling resolveAndSyncDaemon must auto-recycle and broadcast!
	svc.clearActiveTurn("sess-busy")
	settledAfterClear := waitBinaryState(t, svc, 5*time.Second, func(st CodexBinaryState) bool {
		return !st.DaemonRunning && !st.RestartRequired
	})
	if settledAfterClear.InstalledVersion != "0.171.0" {
		t.Fatalf("unexpected version after deferred recycle: %+v", settledAfterClear)
	}
	var lastBroadcast CodexBinaryState
	evDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(evDeadline) {
		evMu.Lock()
		if len(events) > 0 {
			lastBroadcast = events[len(events)-1]
		}
		evMu.Unlock()
		if !lastBroadcast.DaemonRunning && !lastBroadcast.RestartRequired {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if lastBroadcast.DaemonRunning || lastBroadcast.RestartRequired {
		t.Fatalf("expected OnBinaryStateChanged broadcast with DaemonRunning=false & RestartRequired=false, got %+v", lastBroadcast)
	}

	// 3. Turn completion via completeTurnRuntime + runPostTurnWithDeferredRecycle also recycles automatically.
	altDir := t.TempDir()
	altBin := filepath.Join(altDir, "codex-custom")
	if err := os.WriteFile(altBin, []byte(makeMockCodexScript("0.172.0", "")), 0755); err != nil {
		t.Fatal(err)
	}
	seedRunningDaemon(linkCodex)
	svc.setActiveTurn("sess-turn", "turn-99")

	// Switching custom path -> RestartRequired=true; switching back without in-place upgrade -> RestartRequired=false.
	swSt, err := svc.ConfigureCodexBinary(context.Background(), CodexBinaryConfig{
		Mode:             BinaryModeCustom,
		CustomBinaryPath: altBin,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !swSt.DaemonRunning || !swSt.RestartRequired {
		t.Fatalf("expected RestartRequired=true after path switch during active turn, got %+v", swSt)
	}
	revertSt, err := svc.ConfigureCodexBinary(context.Background(), CodexBinaryConfig{
		Mode: BinaryModeAuto,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !revertSt.DaemonRunning || revertSt.RestartRequired {
		t.Fatalf("expected RestartRequired=false when switching back to running binary path, got %+v", revertSt)
	}

	// Switch again to altBin during active turn, then complete turn via runPostTurnWithDeferredRecycle.
	if _, err := svc.ConfigureCodexBinary(context.Background(), CodexBinaryConfig{
		Mode:             BinaryModeCustom,
		CustomBinaryPath: altBin,
	}); err != nil {
		t.Fatal(err)
	}
	_ = svc.completeTurnRuntime("sess-turn", "turn-99")
	svc.runPostTurnWithDeferredRecycle(Session{ID: "sess-turn", ProviderSubagent: &ProviderSubagentMeta{Origin: SubagentOriginProviderNative}}, "thread-99", "turn-99", protocol.TurnStatusCompleted, false, nil)

	settledAfterTurn := waitBinaryState(t, svc, 5*time.Second, func(st CodexBinaryState) bool {
		return !st.DaemonRunning && !st.RestartRequired
	})
	if settledAfterTurn.InstalledVersion != "0.172.0" {
		t.Fatalf("unexpected state after turn completion auto-recycle: %+v", settledAfterTurn)
	}
}

func TestAgentBinSystemPathUpdateInstallsManagedAndSupersedesLocal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script mock")
	}
	target := agentHostTarget()
	if target == "" {
		t.Skip("unsupported host target")
	}

	// Verify ownership detection parity for Vite+ and non-/lib/ npm prefixes as well as mise/node separation.
	for _, tc := range []struct {
		resolved string
		real     string
		wantSrc  string
		wantCmd  string
	}{
		{"/Users/example/.vite-plus/bin/codex", "/Users/example/.vite-plus/bin/codex", BinarySourceVitePlus, "vp i -g @openai/codex"},
		{"/Users/example/.local/share/vite-plus/bin/codex", "/Users/example/.local/share/vite-plus/bin/codex", BinarySourceVitePlus, "vp i -g @openai/codex"},
		{"/Users/example/.npm-global/bin/codex", "/Users/example/.npm-global/node_modules/@openai/codex/bin/codex.js", BinarySourceNpm, "npm install -g @openai/codex@latest"},
		{"/Users/example/.local/share/mise/installs/node/22/bin/codex", "/Users/example/.local/share/mise/installs/node/22/lib/node_modules/@openai/codex/bin/codex.js", BinarySourceNpm, "npm install -g @openai/codex@latest"},
		{"/Users/example/.local/bin/codex", "/Users/example/.local/bin/codex", BinarySourceSystem, ""},
	} {
		src, cmd, _, _ := detectBinaryOwnership(tc.resolved, tc.real, nil, "")
		if src != tc.wantSrc || cmd != tc.wantCmd {
			t.Fatalf("detectBinaryOwnership(%q, %q) = (%q, %q), want (%q, %q)", tc.resolved, tc.real, src, cmd, tc.wantSrc, tc.wantCmd)
		}
	}

	pkg172 := buildMockCodexPackageArchive(t, "0.172.0", target, "", false)
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/feed":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"version": "0.172.0",
				"assets": map[string]any{
					target: map[string]any{
						"version":       "0.172.0",
						"target":        target,
						"url":           srv.URL + "/pkg-0.172.0.tar.gz",
						"sha256":        pkg172.SHA256,
						"archive_bytes": pkg172.Size,
					},
				},
			})
		case "/pkg-0.172.0.tar.gz":
			_, _ = w.Write(pkg172.Data)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	pathDir := t.TempDir()
	localCodex := filepath.Join(pathDir, "codex")
	if err := os.WriteFile(localCodex, []byte(makeMockCodexScript("0.169.0", "")), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", pathDir)

	stateDir := t.TempDir()
	svc, err := New(Options{
		StateDir:       stateDir,
		ReleaseFeedURL: srv.URL + "/feed",
		PurePATHOnly:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	// 1. Standalone PATH binary is detected as BinarySourceSystem (v0.169.0).
	initSt := svc.CodexBinaryStatus(context.Background())
	if !initSt.Installed || initSt.Source != BinarySourceSystem || initSt.InstalledVersion != "0.169.0" || initSt.ManagedInstalled {
		t.Fatalf("expected initial system PATH 0.169.0 install, got %+v", initSt)
	}

	// 2. Plain StartCodexBinaryInstall still reuses the existing supported PATH binary without downloading a duplicate.
	reuseSt, err := svc.StartCodexBinaryInstall(context.Background(), CodexInstallOptions{})
	if err != nil {
		t.Fatalf("StartCodexBinaryInstall reuse system PATH: %v", err)
	}
	if reuseSt.Phase != BinaryPhaseSucceeded || reuseSt.Source != BinarySourceSystem || reuseSt.ManagedInstalled {
		t.Fatalf("expected StartCodexBinaryInstall to reuse local system PATH binary, got %+v", reuseSt)
	}

	// 3. CheckCodexBinaryUpdates discovers 0.172.0 -> UpdateAvailable=true, CanUpdate=true.
	chkSt, err := svc.CheckCodexBinaryUpdates(context.Background())
	if err != nil {
		t.Fatalf("CheckCodexBinaryUpdates: %v", err)
	}
	if !chkSt.UpdateAvailable || !chkSt.CanUpdate || chkSt.LatestVersion != "0.172.0" {
		t.Fatalf("expected system PATH update available to 0.172.0, got %+v", chkSt)
	}

	// 4. StartCodexBinaryUpdate MUST download & activate Kong-managed 0.172.0 instead of short-circuiting on local PATH 0.169.0.
	updSt, err := svc.StartCodexBinaryUpdate(context.Background())
	if err != nil {
		t.Fatalf("StartCodexBinaryUpdate: %v", err)
	}
	if updSt.Phase == BinaryPhaseSucceeded && updSt.InstalledVersion == "0.169.0" {
		t.Fatalf("StartCodexBinaryUpdate silently no-oped on system PATH 0.169.0: %+v", updSt)
	}

	finalSt := waitBinaryState(t, svc, 5*time.Second, func(st CodexBinaryState) bool {
		return st.Phase == BinaryPhaseSucceeded && st.InstalledVersion == "0.172.0"
	})
	if finalSt.Source != BinarySourceManaged || !finalSt.ManagedInstalled || finalSt.UpdateAvailable {
		t.Fatalf("expected upgraded managed 0.172.0 superseding system PATH 0.169.0, got %+v", finalSt)
	}
	binPath, _, err := svc.resolveRuntimeEnvironment(context.Background())
	if err != nil || !strings.HasSuffix(binPath, filepath.Join("0.172.0", "bin", "codex")) {
		t.Fatalf("expected resolveRuntimeEnvironment to pick managed 0.172.0, got (%q, %v)", binPath, err)
	}
}
