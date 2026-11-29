package antigravity

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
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

func buildMockAntigravityScript(version string) []byte {
	script := fmt.Sprintf(`#!/bin/sh
if [ "$1" = "--version" ]; then
  echo "%s"
  exit 0
fi
if [ "$1" = "acp" ]; then
  read -r _line || true
  printf '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true,"sessionCapabilities":{"resume":{}},"auth":{"logout":{}}},"agentInfo":{"name":"Antigravity ACP Server","version":"%s"},"authMethods":[{"id":"oauth-personal","name":"Log in with Google"}]}}\n'
  exit 0
fi
exit 0
`, version, version)
	return []byte(script)
}

func buildMockAntigravityTarGz(t *testing.T, exeName string, body []byte, extraEntry string) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)

	writeReg := func(name string, content []byte) {
		hdr := &tar.Header{
			Name:     name,
			Mode:     0755,
			Size:     int64(len(content)),
			Typeflag: tar.TypeReg,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	writeReg(exeName, body)
	if extraEntry != "" {
		writeReg(extraEntry, []byte("extra"))
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	raw := buf.Bytes()
	sum := sha512.Sum512(raw)
	return raw, hex.EncodeToString(sum[:])
}

func waitForAgyPhase(t *testing.T, svc *agentsvc.Service, wantPhases ...string) agentproto.ProviderBinaryState {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		st := mustAgyDriver(t, svc).binaryStatus(context.Background())
		for _, want := range wantPhases {
			if st.Phase == want {
				return st
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for phase in %v, last=%+v", wantPhases, mustAgyDriver(t, svc).binaryStatus(context.Background()))
	return agentproto.ProviderBinaryState{}
}

func TestParseOfficialAntigravityManifestValidation(t *testing.T) {
	sha := strings.Repeat("ab", 64) // 128 hex chars
	cases := []struct {
		goos, goarch string
		musl         bool
		wantTarget   string
		file         string
		wantExe      string
		wantFmt      string
	}{
		{"darwin", "arm64", false, "darwin_arm64", "darwin-arm/cli_mac_arm64.tar.gz", "antigravity", "tar.gz"},
		{"darwin", "amd64", false, "darwin_amd64", "darwin-x64/cli_mac_x64.tar.gz", "antigravity", "tar.gz"},
		{"linux", "arm64", false, "linux_arm64", "linux-arm/cli_linux_arm64.tar.gz", "antigravity", "tar.gz"},
		{"linux", "amd64", false, "linux_amd64", "linux-x64/cli_linux_x64.tar.gz", "antigravity", "tar.gz"},
		{"linux", "arm64", true, "linux_arm64_musl", "linux-arm-musl/cli_linux_arm64_musl.tar.gz", "antigravity", "tar.gz"},
		{"linux", "amd64", true, "linux_amd64_musl", "linux-x64-musl/cli_linux_x64_musl.tar.gz", "antigravity", "tar.gz"},
		{"windows", "arm64", false, "windows_arm64", "windows-arm/cli_windows_arm64.exe", "agy.exe", "executable"},
		{"windows", "amd64", false, "windows_amd64", "windows-x64/cli_windows_x64.exe", "agy.exe", "executable"},
	}

	for _, tc := range cases {
		payload, _ := json.Marshal(map[string]any{
			"version": "1.5.11",
			"url":     "https://storage.googleapis.com/antigravity-public/antigravity-cli/1.5.11-456/" + tc.file,
			"sha512":  strings.ToUpper(sha),
		})
		got, ok := ParseOfficialAntigravityManifest(payload, tc.goos, tc.goarch, tc.musl)
		if !ok {
			t.Fatalf("expected valid manifest for %s/%s musl=%v", tc.goos, tc.goarch, tc.musl)
		}
		if got.Target != tc.wantTarget || got.ExecutableName != tc.wantExe || got.Format != tc.wantFmt || got.SHA512 != sha {
			t.Fatalf("unexpected parsed asset: %+v", got)
		}
	}

	validURL := "https://storage.googleapis.com/antigravity-public/antigravity-cli/1.5.11-456/darwin-arm/cli_mac_arm64.tar.gz"
	rejects := []map[string]any{
		{"version": "1.4.5", "url": strings.ReplaceAll(validURL, "1.5.11", "1.4.5"), "sha512": sha},
		{"version": "1.5.11", "url": validURL, "sha512": "short"},
		{"version": "1.5.11", "url": strings.Replace(validURL, "https:", "http:", 1), "sha512": sha},
		{"version": "1.5.11", "url": strings.Replace(validURL, "storage.googleapis.com", "evil.example.com", 1), "sha512": sha},
		{"version": "1.5.11", "url": strings.Replace(validURL, "antigravity-public", "other-bucket", 1), "sha512": sha},
		{"version": "1.5.11", "url": strings.Replace(validURL, "darwin-arm", "linux-arm", 1), "sha512": sha},
		{"version": "1.5.11", "url": validURL + "?redirect=1", "sha512": sha},
		{"version": "1.5.11", "url": strings.Replace(validURL, "1.5.11-456", "1.5.10-456", 1), "sha512": sha},
	}
	for i, bad := range rejects {
		raw, _ := json.Marshal(bad)
		if got, ok := ParseOfficialAntigravityManifest(raw, "darwin", "arm64", false); ok {
			t.Fatalf("case %d: expected rejection, got %+v", i, got)
		}
	}
}

func TestAntigravitySingleCopyTakeoverShimAndFingerprintCache(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture")
	}

	pathDir := t.TempDir()
	shimsDir := filepath.Join(t.TempDir(), "mise", "shims")
	if err := os.MkdirAll(shimsDir, 0755); err != nil {
		t.Fatal(err)
	}

	// 1. Place standalone `~/.local/bin/agy` v1.5.10 on PATH.
	agyPath := filepath.Join(pathDir, "agy")
	if err := os.WriteFile(agyPath, buildMockAntigravityScript("1.5.10"), 0755); err != nil {
		t.Fatal(err)
	}

	arc1511, sha1511 := buildMockAntigravityTarGz(t, "antigravity", buildMockAntigravityScript("1.5.11"), "")
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/manifest.json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"version":       "1.5.11",
				"url":           srv.URL + "/cli.tar.gz",
				"sha512":        sha1511,
				"archive_bytes": len(arc1511),
			})
		case "/cli.tar.gz":
			_, _ = w.Write(arc1511)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	stateDir := t.TempDir()
	// Seed a leftover managed directory; single-copy takeover should remove it automatically when PATH `agy` exists.
	staleManaged := filepath.Join(stateDir, "tools", "antigravity", "1.5.9")
	if err := os.MkdirAll(staleManaged, 0755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(stateDir, "tools", "antigravity", "active.json"), []byte(`{"version":"1.5.9"}`), 0600)

	t.Setenv("PATH", pathDir)

	svc, err := agentsvc.New(agentsvc.Options{
		StateDir:                  stateDir,
		PurePATHOnly:              true,
	})
	if err == nil {
		drv := NewDriver(Options{Service: svc, ReleaseFeedURL: srv.URL + "/manifest.json"})
		svc.RegisterDriver(drv)
		t.Cleanup(func() { _ = drv.Close() })
	}
	if err != nil {
		t.Fatal(err)
	}

	st := mustAgyDriver(t, svc).binaryStatus(context.Background())
	if !st.Installed || st.Source != agentproto.BinarySourceSystem || st.InstalledVersion != "1.5.10" || st.ExecutablePath != agyPath {
		t.Fatalf("expected direct takeover of PATH agy 1.5.10, got %+v", st)
	}
	if st.CanInstallManaged || st.CanRemoveManaged {
		t.Fatalf("expected CanInstallManaged=false CanRemoveManaged=false when PATH agy is adopted, got %+v", st)
	}
	if _, statErr := os.Stat(filepath.Join(stateDir, "tools", "antigravity")); !os.IsNotExist(statErr) {
		t.Fatalf("expected stale managed copy to be cleaned up so only one copy exists on machine")
	}
	if gotProbes := mustAgyDriver(t, svc).agy.bin.probeCount.Load(); gotProbes != 1 {
		t.Fatalf("expected exactly 1 initial probe, got %d", gotProbes)
	}

	// Repeated status calls must spawn 0 subprocesses.
	for i := 0; i < 5; i++ {
		_ = mustAgyDriver(t, svc).binaryStatus(context.Background())
	}
	if gotProbes := mustAgyDriver(t, svc).agy.bin.probeCount.Load(); gotProbes != 1 {
		t.Fatalf("expected 0 repeat probes for unchanged binary, got %d", gotProbes)
	}
	_ = svc.Close()

	// Restarting Service on the same StateDir must load persisted fingerprint cache and spawn 0 subprocesses!
	svc2, err := agentsvc.New(agentsvc.Options{
		StateDir:                  stateDir,
		PurePATHOnly:              true,
	})
	if err == nil {
		drv := NewDriver(Options{Service: svc2, ReleaseFeedURL: srv.URL + "/manifest.json"})
		svc2.RegisterDriver(drv)
		t.Cleanup(func() { _ = drv.Close() })
	}
	if err != nil {
		t.Fatal(err)
	}
	defer svc2.Close()

	st2 := mustAgyDriver(t, svc2).binaryStatus(context.Background())
	if !st2.Installed || st2.InstalledVersion != "1.5.10" {
		t.Fatalf("expected cached status after restart, got %+v", st2)
	}
	if gotProbes := mustAgyDriver(t, svc2).agy.bin.probeCount.Load(); gotProbes != 0 {
		t.Fatalf("expected 0 subprocess spawns after restart with unchanged fingerprint, got %d", gotProbes)
	}

	// Check updates & update in place: must update `agyPath` directly to 1.5.11 without creating `<stateDir>/tools/antigravity`!
	checked, err := mustAgyDriver(t, svc2).checkBinaryUpdates(context.Background())
	if err != nil {
		t.Fatalf("CheckAntigravityBinaryUpdates: %v", err)
	}
	if !checked.UpdateAvailable || !checked.CanUpdate || checked.LatestVersion != "1.5.11" {
		t.Fatalf("expected update 1.5.11 available for in-place PATH agy, got %+v", checked)
	}
	if _, err := mustAgyDriver(t, svc2).startBinaryUpdate(context.Background()); err != nil {
		t.Fatalf("StartAntigravityBinaryUpdate: %v", err)
	}
	updated := waitForAgyPhase(t, svc2, agentproto.BinaryPhaseSucceeded, agentproto.BinaryPhaseFailed)
	if updated.Phase != agentproto.BinaryPhaseSucceeded || updated.InstalledVersion != "1.5.11" || updated.ExecutablePath != agyPath {
		t.Fatalf("expected in-place update of %s to 1.5.11, got %+v", agyPath, updated)
	}
	if _, statErr := os.Stat(filepath.Join(stateDir, "tools", "antigravity")); !os.IsNotExist(statErr) {
		t.Fatalf("expected no duplicate managed directory created during in-place PATH update")
	}
	entries, _ := os.ReadDir(pathDir)
	if len(entries) != 1 || entries[0].Name() != "agy" {
		t.Fatalf("expected strictly single `agy` file in %s without .old leftovers, got %v", pathDir, entries)
	}

	// Verify version-manager shim symlink keeps invoked `shims/agy` path intact and reports Mise ownership.
	miseDispatcher := filepath.Join(t.TempDir(), "mise-bin")
	dispatcherScript := `#!/bin/sh
invoked="${0##*/}"
if [ "$invoked" != "agy" ]; then
  echo "expected argv[0] basename agy, got $invoked" >&2
  exit 1
fi
if [ "$1" = "--version" ]; then
  echo "1.5.12"
  exit 0
fi
exit 0
`
	if err := os.WriteFile(miseDispatcher, []byte(dispatcherScript), 0755); err != nil {
		t.Fatal(err)
	}
	shimAgy := filepath.Join(shimsDir, "agy")
	if err := os.Symlink(miseDispatcher, shimAgy); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", shimsDir)
	shimSt := mustAgyDriver(t, svc2).binaryStatus(context.Background())
	if !shimSt.Installed || shimSt.ExecutablePath != shimAgy || shimSt.Source != agentproto.BinarySourceMise || shimSt.InstalledVersion != "1.5.12" {
		t.Fatalf("expected shim symlink path %s preserved with Mise ownership, got %+v", shimAgy, shimSt)
	}
}

func TestAntigravityManagedLifecyclePrunesOldVersionsAndHonorsLeases(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture")
	}

	arc10, sha10 := buildMockAntigravityTarGz(t, "antigravity", buildMockAntigravityScript("1.5.10"), "")
	arc11, sha11 := buildMockAntigravityTarGz(t, "antigravity", buildMockAntigravityScript("1.5.11"), "")
	badMultiArc, badMultiSHA := buildMockAntigravityTarGz(t, "antigravity", buildMockAntigravityScript("1.5.12"), "unexpected.txt")

	var (
		mu     sync.Mutex
		curVer = "1.5.10"
		curArc = arc10
		curSHA = sha10
	)
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		v, a, s := curVer, curArc, curSHA
		mu.Unlock()
		switch r.URL.Path {
		case "/manifest.json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"version":       v,
				"url":           srv.URL + "/cli.tar.gz",
				"sha512":        s,
				"archive_bytes": len(a),
			})
		case "/cli.tar.gz":
			_, _ = w.Write(a)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	t.Setenv("PATH", t.TempDir())
	stateDir := t.TempDir()

	svc, err := agentsvc.New(agentsvc.Options{
		StateDir:                  stateDir,
		PurePATHOnly:              true,
	})
	if err == nil {
		drv := NewDriver(Options{Service: svc, ReleaseFeedURL: srv.URL + "/manifest.json"})
		svc.RegisterDriver(drv)
		t.Cleanup(func() { _ = drv.Close() })
	}
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	initSt := mustAgyDriver(t, svc).binaryStatus(context.Background())
	if initSt.Installed || !initSt.CanInstallManaged {
		t.Fatalf("expected uninstalled with CanInstallManaged=true, got %+v", initSt)
	}

	// 1. Install managed 1.5.10.
	if _, err := mustAgyDriver(t, svc).startBinaryInstall(context.Background(), agentproto.ProviderInstallOptions{}); err != nil {
		t.Fatal(err)
	}
	st10 := waitForAgyPhase(t, svc, agentproto.BinaryPhaseSucceeded, agentproto.BinaryPhaseFailed)
	if st10.Phase != agentproto.BinaryPhaseSucceeded || !st10.Installed || st10.Source != agentproto.BinarySourceManaged || st10.InstalledVersion != "1.5.10" || !st10.CanRemoveManaged {
		t.Fatalf("expected managed 1.5.10 installed, got %+v", st10)
	}

	// 2. Upgrade to 1.5.11 and verify 1.5.10 directory is pruned so only 1 version copy stays on disk.
	mu.Lock()
	curVer, curArc, curSHA = "1.5.11", arc11, sha11
	mu.Unlock()
	if _, err := mustAgyDriver(t, svc).checkBinaryUpdates(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := mustAgyDriver(t, svc).startBinaryUpdate(context.Background()); err != nil {
		t.Fatal(err)
	}
	st11 := waitForAgyPhase(t, svc, agentproto.BinaryPhaseSucceeded, agentproto.BinaryPhaseFailed)
	if st11.Phase != agentproto.BinaryPhaseSucceeded || st11.InstalledVersion != "1.5.11" {
		t.Fatalf("expected managed 1.5.11 after update, got %+v", st11)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "tools", "antigravity", "1.5.10")); !os.IsNotExist(err) {
		t.Fatalf("expected superseded 1.5.10 directory to be pruned")
	}

	// 3. Multi-entry archive must fail extraction while keeping 1.5.11 intact.
	mu.Lock()
	curVer, curArc, curSHA = "1.5.12", badMultiArc, badMultiSHA
	mu.Unlock()
	_, _ = mustAgyDriver(t, svc).checkBinaryUpdates(context.Background())
	_, _ = mustAgyDriver(t, svc).startBinaryUpdate(context.Background())
	failedSt := waitForAgyPhase(t, svc, agentproto.BinaryPhaseFailed, agentproto.BinaryPhaseSucceeded)
	if failedSt.Phase != agentproto.BinaryPhaseFailed || failedSt.ErrorKind != "extract_failed" || failedSt.InstalledVersion != "1.5.11" {
		t.Fatalf("expected extract_failed while preserving 1.5.11, got %+v", failedSt)
	}

	// 4. Active lease blocks uninstall; releasing lease allows clean uninstall.
	_, _, releaseLease, err := mustAgyDriver(t, svc).AcquireAntigravityBinary(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mustAgyDriver(t, svc).uninstallManagedBinary(context.Background()); err == nil {
		t.Fatalf("expected uninstall to fail while lease is active")
	}
	releaseLease()
	afterUninstall, err := mustAgyDriver(t, svc).uninstallManagedBinary(context.Background())
	if err != nil {
		t.Fatalf("UninstallAntigravityBinary after lease release: %v", err)
	}
	if afterUninstall.Installed || afterUninstall.CanRemoveManaged {
		t.Fatalf("expected clean uninstalled state, got %+v", afterUninstall)
	}
}

func TestAntigravityAutoCheckScheduleIdleUpdateAndEnvDiagnostics(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture")
	}

	arc10, sha10 := buildMockAntigravityTarGz(t, "antigravity", buildMockAntigravityScript("1.5.10"), "")
	arc11, sha11 := buildMockAntigravityTarGz(t, "antigravity", buildMockAntigravityScript("1.5.11"), "")
	arc12, sha12 := buildMockAntigravityTarGz(t, "antigravity", buildMockAntigravityScript("1.5.12"), "")

	ipv6FailScript := []byte(`#!/bin/sh
if [ "$1" = "--version" ]; then echo "1.5.13"; exit 0; fi
echo "fatal: enforce_kernel_ipv6_support AF_INET6 unavailable" >&2
exit 1
`)
	pageFailScript := []byte(`#!/bin/sh
if [ "$1" = "--version" ]; then echo "1.5.14"; exit 0; fi
echo "v8/src/base/platform/page-size.cc: Compile-time page size does not match" >&2
exit 1
`)
	arcIPv6, shaIPv6 := buildMockAntigravityTarGz(t, "antigravity", ipv6FailScript, "")
	arcPage, shaPage := buildMockAntigravityTarGz(t, "antigravity", pageFailScript, "")

	var (
		mu           sync.Mutex
		curVer       = "1.5.10"
		curArc       = arc10
		curSHA       = sha10
		manifestHits int
	)
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		v, a, s := curVer, curArc, curSHA
		if r.URL.Path == "/manifest.json" {
			manifestHits++
		}
		mu.Unlock()
		switch r.URL.Path {
		case "/manifest.json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"version":       v,
				"url":           srv.URL + "/cli.tar.gz",
				"sha512":        s,
				"archive_bytes": len(a),
			})
		case "/cli.tar.gz":
			_, _ = w.Write(a)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	t.Setenv("PATH", t.TempDir())
	t.Setenv("KONG_FORCE_AUTO_UPDATE_CHECK", "1")
	stateDir := t.TempDir()

	svc, err := agentsvc.New(agentsvc.Options{
		StateDir:                        stateDir,
		PurePATHOnly:                    true,
		BinaryAutoCheckStartupDelay:     35 * time.Millisecond,
		BinaryAutoCheckIntervalOverride: 65 * time.Millisecond,
	})
	if err == nil {
		drv := NewDriver(Options{Service: svc, ReleaseFeedURL: srv.URL + "/manifest.json"})
		svc.RegisterDriver(drv)
		t.Cleanup(func() { _ = drv.Close() })
	}
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	// Default policy must be "check" with 1-hour interval.
	initSt := mustAgyDriver(t, svc).binaryStatus(context.Background())
	if initSt.Config.UpdatePolicy != agentproto.BinaryUpdatePolicyCheck || initSt.Config.CheckIntervalHours != 1 {
		t.Fatalf("expected default UpdatePolicy=check CheckIntervalHours=1, got %+v", initSt.Config)
	}

	// Install 1.5.10 first, then bump feed to 1.5.11: scheduled "check" must detect 1.5.11 without overwriting 1.5.10.
	if _, err := mustAgyDriver(t, svc).startBinaryInstall(context.Background(), agentproto.ProviderInstallOptions{}); err != nil {
		t.Fatal(err)
	}
	installDeadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(installDeadline) {
		st := mustAgyDriver(t, svc).binaryStatus(context.Background())
		if st.Phase == agentproto.BinaryPhaseFailed {
			t.Fatalf("install failed: %+v", st)
		}
		if st.Installed && st.InstalledVersion == "1.5.10" && (st.Phase == agentproto.BinaryPhaseSucceeded || st.Phase == agentproto.BinaryPhaseIdle) {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	mu.Lock()
	curVer, curArc, curSHA = "1.5.11", arc11, sha11
	mu.Unlock()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		st := mustAgyDriver(t, svc).binaryStatus(context.Background())
		if st.UpdateAvailable && st.LatestVersion == "1.5.11" {
			if st.InstalledVersion != "1.5.10" {
				t.Fatalf("check policy must not auto-install, got InstalledVersion=%s", st.InstalledVersion)
			}
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if st := mustAgyDriver(t, svc).binaryStatus(context.Background()); !st.UpdateAvailable || st.InstalledVersion != "1.5.10" {
		t.Fatalf("expected scheduled check to surface 1.5.11 while keeping 1.5.10, got %+v", st)
	}

	// Hold an active lease and switch policy to "auto": must NOT overwrite while lease is active.
	_, _, releaseLease, err := mustAgyDriver(t, svc).AcquireAntigravityBinary(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mustAgyDriver(t, svc).configureBinary(context.Background(), agentproto.ProviderBinaryConfig{
		Mode:               agentproto.BinaryModeAuto,
		Channel:            agentproto.BinaryChannelStable,
		UpdatePolicy:       agentproto.BinaryUpdatePolicyAuto,
		CheckIntervalHours: 2,
	}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(110 * time.Millisecond)
	if st := mustAgyDriver(t, svc).binaryStatus(context.Background()); st.InstalledVersion != "1.5.10" {
		t.Fatalf("expected leased runtime 1.5.10 to remain untouched while active, got %+v", st)
	}

	// Release lease -> next scheduled tick must auto-update idle runtime to 1.5.11!
	releaseLease()
	deadline = time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		st := mustAgyDriver(t, svc).binaryStatus(context.Background())
		if st.InstalledVersion == "1.5.11" && !st.UpdateAvailable {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if st := mustAgyDriver(t, svc).binaryStatus(context.Background()); st.InstalledVersion != "1.5.11" {
		t.Fatalf("expected idle auto-update to upgrade to 1.5.11 after lease release, got %+v", st)
	}

	// Switch to "manual" -> timer stops, bumping feed to 1.5.12 triggers 0 manifest hits.
	if _, err := mustAgyDriver(t, svc).configureBinary(context.Background(), agentproto.ProviderBinaryConfig{
		Mode:               agentproto.BinaryModeAuto,
		Channel:            agentproto.BinaryChannelStable,
		UpdatePolicy:       agentproto.BinaryUpdatePolicyManual,
		CheckIntervalHours: 4,
	}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	curVer, curArc, curSHA = "1.5.12", arc12, sha12
	hitsBefore := manifestHits
	mu.Unlock()
	time.Sleep(150 * time.Millisecond)
	mu.Lock()
	hitsAfter := manifestHits
	mu.Unlock()
	if hitsAfter != hitsBefore {
		t.Fatalf("expected 0 scheduled checks in manual mode, got %d -> %d", hitsBefore, hitsAfter)
	}

	// Verify specific ACP startup diagnostics: ipv6_required and large_page_kernel.
	mu.Lock()
	curVer, curArc, curSHA = "1.5.13", arcIPv6, shaIPv6
	mu.Unlock()
	_, _ = mustAgyDriver(t, svc).checkBinaryUpdates(context.Background())
	_, _ = mustAgyDriver(t, svc).startBinaryUpdate(context.Background())
	ipv6St := waitForAgyPhase(t, svc, agentproto.BinaryPhaseFailed, agentproto.BinaryPhaseSucceeded)
	if ipv6St.ErrorKind != "ipv6_required" {
		t.Fatalf("expected ErrorKind=ipv6_required, got %+v", ipv6St)
	}

	mu.Lock()
	curVer, curArc, curSHA = "1.5.14", arcPage, shaPage
	mu.Unlock()
	_, _ = mustAgyDriver(t, svc).checkBinaryUpdates(context.Background())
	_, _ = mustAgyDriver(t, svc).startBinaryUpdate(context.Background())
	pageSt := waitForAgyPhase(t, svc, agentproto.BinaryPhaseFailed, agentproto.BinaryPhaseSucceeded)
	if pageSt.ErrorKind != "large_page_kernel" {
		t.Fatalf("expected ErrorKind=large_page_kernel, got %+v", pageSt)
	}
}
