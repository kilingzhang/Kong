//go:build !ios && !android

package devicesvc

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"kong/internal/kongproto"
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

func makeTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: 0x33, G: 0x66, B: 0xee, A: 0xff})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestExtractPNGFormats(t *testing.T) {
	raw := makeTestPNG(t, 12, 20)

	// 1. Raw PNG bytes
	got, w, h, ok := ExtractPNG(raw)
	if !ok || !bytes.Equal(got, raw) || w != 12 || h != 20 {
		t.Fatalf("raw png failed: w=%d h=%d ok=%v", w, h, ok)
	}

	// 2. Leading noise before PNG signature
	prefixed := append([]byte("log line\n"), raw...)
	got, w, h, ok = ExtractPNG(prefixed)
	if !ok || !bytes.Equal(got, raw) || w != 12 || h != 20 {
		t.Fatalf("prefixed png failed: w=%d h=%d ok=%v", w, h, ok)
	}

	// 3. Invalid payload rejected
	if _, _, _, ok := ExtractPNG([]byte("not a png")); ok {
		t.Fatal("expected ok=false for invalid PNG bytes")
	}
}

func TestToolchainSentinelAndInspect(t *testing.T) {
	stateDir := t.TempDir()
	tc := NewToolchain(stateDir)

	// Initially empty
	tv := tc.InspectVersions("", "")
	if tv.Hub.RequiredVersion != DeviceHubVersion || tv.Agent.RequiredVersion != AgentDeviceVersion {
		t.Fatalf("unexpected required versions: %+v", tv)
	}
	if len(tv.Hub.InstalledVersions) != 0 || len(tv.Agent.InstalledVersions) != 0 {
		t.Fatalf("expected no installed versions in fresh temp dir, got %+v", tv)
	}

	// Simulate an incomplete version dir without sentinel + entry — must be ignored!
	vDir := filepath.Join(stateDir, "device", "tools", DeviceHubPackage, "0.25.0")
	entry := filepath.Join(vDir, "node_modules", DeviceHubPackage, "dist", "server", "cli.mjs")
	if err := os.MkdirAll(filepath.Dir(entry), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(entry, []byte("export {};\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tv = tc.InspectVersions("", "")
	if len(tv.Hub.InstalledVersions) != 0 {
		t.Fatalf("expected incomplete install without sentinel to be ignored, got %v", tv.Hub.InstalledVersions)
	}

	// Write matching sentinel -> detected as installed
	if err := os.WriteFile(filepath.Join(vDir, ".install-complete"), []byte("0.25.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tv = tc.InspectVersions("", "")
	if len(tv.Hub.InstalledVersions) != 1 || tv.Hub.InstalledVersions[0] != "0.25.0" {
		t.Fatalf("expected installed hub version [0.25.0], got %+v", tv.Hub.InstalledVersions)
	}
	msg := kongproto.ToolInstallMessage(DeviceHubPackage, &tv.Hub)
	if !strings.Contains(msg, "Updating expo-device-hub from 0.25.0 to "+DeviceHubVersion) {
		t.Fatalf("unexpected update message: %q", msg)
	}
}

func TestHubOperationsListBootAttachShutdownScreenshot(t *testing.T) {
	pngBytes := makeTestPNG(t, 64, 128)
	var mu sync.Mutex
	var calls []string

	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, r.Method+" "+r.URL.Path)
		mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/devices":
			_ = json.NewEncoder(w).Encode(hubDeviceListPayload{
				Simulators: []HostDevice{
					{ID: "IOS-1", Name: "iPhone 18", Platform: kongproto.PlatformIOS, Version: "iOS 27.0", Booted: false},
					{ID: "IOS-2", Name: "iPad Pro", Platform: kongproto.PlatformIOS, Version: "iOS 27.0", Booted: true},
				},
				Emulators: []HostDevice{
					{ID: "emulator-5554", Name: "Pixel 9", Platform: kongproto.PlatformAndroid, Version: "Android 15", Booted: true},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/devices/boot":
			_ = json.NewEncoder(w).Encode(hubActionPayload{OK: true, ID: "IOS-1"})
		case r.Method == http.MethodPost && r.URL.Path == "/vendor/serve-sim/grid/api/start":
			_ = json.NewEncoder(w).Encode(hubActionPayload{OK: true})
		case r.Method == http.MethodPost && r.URL.Path == "/vendor/serve-sim/grid/api/shutdown":
			_ = json.NewEncoder(w).Encode(hubActionPayload{OK: true})
		case r.Method == http.MethodPost && r.URL.Path == "/vendor/serve-sim/api/screenshot":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(pngBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(hub.Close)

	fakeRun := func(ctx context.Context, cmd string, args []string, opts RunOptions) RunResult {
		if cmd == "emulator" {
			return RunResult{Code: 0, Stdout: "Pixel_9_AVD\n"}
		}
		return RunResult{Code: 0}
	}
	ops := NewHubOperations(kongproto.LocalHostID, hub.URL, hub.Client(), fakeRun, func(ctx context.Context, p kongproto.Platform) bool {
		return true
	})

	ctx := t.Context()
	listed, err := ops.List(ctx)
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}
	if len(listed.Devices) != 4 { // 2 iOS + 1 running Android + 1 stopped AVD merged from emulator -list-avds
		t.Fatalf("expected 4 devices including merged AVD, got %d: %+v", len(listed.Devices), listed.Devices)
	}

	if _, err := ops.Boot(ctx, HostDevice{ID: "IOS-1", Name: "iPhone 18", Platform: kongproto.PlatformIOS}); err != nil {
		t.Fatalf("Boot failed: %v", err)
	}
	if err := ops.Shutdown(ctx, "IOS-1", kongproto.PlatformIOS); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
	shotRaw, err := ops.Screenshot(ctx, HostDevice{ID: "IOS-2", Platform: kongproto.PlatformIOS, Version: "iOS 27.0"})
	if err != nil {
		t.Fatalf("Screenshot failed: %v", err)
	}
	got, w, h, ok := ExtractPNG(shotRaw)
	if !ok || !bytes.Equal(got, pngBytes) || w != 64 || h != 128 {
		t.Fatalf("unexpected screenshot result: ok=%v w=%d h=%d len=%d", ok, w, h, len(shotRaw))
	}

	mu.Lock()
	defer mu.Unlock()
	joined := strings.Join(calls, " | ")
	if !strings.Contains(joined, "POST /api/devices/boot") || !strings.Contains(joined, "POST /vendor/serve-sim/grid/api/start") {
		t.Fatalf("expected iOS boot to also attach stream, calls=%v", calls)
	}
}

func TestRunDeviceActionCommands(t *testing.T) {
	var recorded [][]string
	fakeRun := func(ctx context.Context, name string, args []string, opts RunOptions) RunResult {
		cmd := append([]string{name}, args...)
		recorded = append(recorded, cmd)
		return RunResult{Code: 0}
	}
	ready := &HostReady{HostID: kongproto.LocalHostID, Run: fakeRun}

	ctx := t.Context()
	if err := RunDeviceAction(ctx, ready, kongproto.PlatformIOS, kongproto.ActionInput{DeviceID: "IOS-1", Type: "setAppearance", Value: "dark"}); err != nil {
		t.Fatalf("iOS setAppearance failed: %v", err)
	}
	if err := RunDeviceAction(ctx, ready, kongproto.PlatformIOS, kongproto.ActionInput{DeviceID: "IOS-1", Type: "openUrl", URL: "https://example.com"}); err != nil {
		t.Fatalf("iOS openUrl failed: %v", err)
	}
	if err := RunDeviceAction(ctx, ready, kongproto.PlatformIOS, kongproto.ActionInput{
		DeviceID: "IOS-1",
		Type:     "sendPush",
		AppID:    "com.example.app",
		Payload:  map[string]any{"aps": map[string]any{"alert": "Hello"}},
	}); err != nil {
		t.Fatalf("iOS sendPush failed: %v", err)
	}
	if err := RunDeviceAction(ctx, ready, kongproto.PlatformIOS, kongproto.ActionInput{DeviceID: "IOS-1", Type: "relaunchApp", AppID: "com.example.app"}); err != nil {
		t.Fatalf("iOS relaunchApp failed: %v", err)
	}

	netOff := false
	if err := RunDeviceAction(ctx, ready, kongproto.PlatformAndroid, kongproto.ActionInput{DeviceID: "emulator-5554", Type: "setOrientation", Value: "landscape_left"}); err != nil {
		t.Fatalf("Android setOrientation failed: %v", err)
	}
	if err := RunDeviceAction(ctx, ready, kongproto.PlatformAndroid, kongproto.ActionInput{DeviceID: "emulator-5554", Type: "setPermission", AppID: "com.example.app", Permission: "camera", Decision: "grant"}); err != nil {
		t.Fatalf("Android setPermission failed: %v", err)
	}
	if err := RunDeviceAction(ctx, ready, kongproto.PlatformAndroid, kongproto.ActionInput{DeviceID: "emulator-5554", Type: "setToggle", Setting: "networkEnabled", BoolValue: &netOff}); err != nil {
		t.Fatalf("Android setToggle networkEnabled failed: %v", err)
	}

	var all strings.Builder
	for _, c := range recorded {
		all.WriteString(strings.Join(c, " "))
		all.WriteByte('\n')
	}
	s := all.String()
	for _, want := range []string{
		"xcrun simctl ui IOS-1 appearance dark",
		"xcrun simctl openurl IOS-1 https://example.com",
		"xcrun simctl push IOS-1 com.example.app -",
		"xcrun simctl terminate IOS-1 com.example.app",
		"xcrun simctl launch IOS-1 com.example.app",
		"adb -s emulator-5554 emu sensor set acceleration 9.81:0:0",
		"adb -s emulator-5554 shell pm grant com.example.app android.permission.CAMERA",
		"adb -s emulator-5554 shell svc wifi disable",
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("expected command %q in recorded commands:\n%s", want, s)
		}
	}
}

func TestAgentDeviceShimAndQuickStart(t *testing.T) {
	stateDir := t.TempDir()
	cfgPath := AgentDeviceConfigPath(stateDir, kongproto.LocalHostID)
	if err := WriteAgentDeviceConfig(cfgPath, AgentEndpoint{BaseURL: "http://127.0.0.1:4567", Token: "tok-1"}); err != nil {
		t.Fatalf("WriteAgentDeviceConfig failed: %v", err)
	}
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read config failed: %v", err)
	}
	if !strings.Contains(string(data), "http://127.0.0.1:4567") || !strings.Contains(string(data), "tok-1") {
		t.Fatalf("unexpected agent-device config content: %s", string(data))
	}

	sessName := AgentDeviceSessionName("thread-1", kongproto.LocalHostID, "IOS-1")
	launcher, err := BindAgentDeviceLauncher(stateDir, "/usr/bin/node", "/tmp/entry.mjs", sessName, []string{"--platform", "ios", "--udid", "IOS-1", "--config", cfgPath, "--session", sessName})
	if err != nil {
		t.Fatalf("BindAgentDeviceLauncher failed: %v", err)
	}
	if _, err := os.Stat(launcher); err != nil {
		t.Fatalf("launcher missing: %v", err)
	}

	qs := AgentDeviceQuickStart(kongproto.DeviceSummary{Name: "iPhone 18", Version: "iOS 27.0", Platform: kongproto.PlatformIOS}, launcher)
	if !strings.Contains(qs, "snapshot -i") || !strings.Contains(qs, "press @e3") {
		t.Fatalf("unexpected quickstart: %s", qs)
	}

	// Prune removes stale launchers
	PruneAgentDeviceLaunchers(stateDir, map[string]struct{}{})
	if _, err := os.Stat(launcher); !os.IsNotExist(err) {
		t.Fatalf("expected pruned launcher to be removed")
	}
}

func TestServiceDisabledZeroSubprocessAndSettingsPersist(t *testing.T) {
	stateDir := t.TempDir()
	var changed int
	svc, err := NewService(ServiceOptions{
		StateDir: stateDir,
		OnStateChange: func(kongproto.ServiceState) {
			changed++
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.CloseAll(context.Background()) })

	st := svc.State()
	if st.HostStatus != kongproto.HostStatusDisabled {
		t.Fatalf("expected fresh service to start disabled (zero footprint), got %q", st.HostStatus)
	}
	if st.OnboardingCompleted || st.AgentAccessEnabled {
		t.Fatalf("expected onboarding & agent access off by default: %+v", st)
	}

	ctx := t.Context()
	disabled := false
	onboarded := true
	st, err = svc.Configure(ctx, kongproto.ConfigureInput{
		Enabled:             &disabled,
		OnboardingCompleted: &onboarded,
	})
	if err != nil {
		t.Fatalf("Configure failed: %v", err)
	}
	if !st.OnboardingCompleted || st.HostStatus != kongproto.HostStatusDisabled {
		t.Fatalf("unexpected state after Configure: %+v", st)
	}
	if changed == 0 {
		t.Fatal("expected onChange callback to fire on state mutation")
	}

	// Reload from disk into a fresh Service instance -> settings persist
	svc2, err := NewService(ServiceOptions{StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc2.CloseAll(context.Background()) })
	st2 := svc2.State()
	if !st2.OnboardingCompleted || st2.HostStatus != kongproto.HostStatusDisabled {
		t.Fatalf("expected settings to persist across restarts, got %+v", st2)
	}
}

func TestConfigureRestoresSettingsWhenSaveFails(t *testing.T) {
	stateDir := t.TempDir()
	svc, err := NewService(ServiceOptions{StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.CloseAll(context.Background()) })

	ctx := t.Context()
	enabled := true
	onboarded := true
	if _, err := svc.Configure(ctx, kongproto.ConfigureInput{
		Enabled:             &enabled,
		OnboardingCompleted: &onboarded,
	}); err != nil {
		t.Fatalf("initial Configure failed: %v", err)
	}

	if err := svc.db.Close(); err != nil {
		t.Fatalf("closing settings db: %v", err)
	}

	disabled := false
	notOnboarded := false
	if _, err := svc.Configure(ctx, kongproto.ConfigureInput{
		Enabled:             &disabled,
		OnboardingCompleted: &notOnboarded,
	}); err == nil {
		t.Fatal("expected Configure to fail after the settings store was closed")
	}

	svc.mu.RLock()
	got := svc.settings
	svc.mu.RUnlock()
	if !got.Enabled || !got.OnboardingCompleted {
		t.Fatalf("failed save left unpersisted settings in memory: %+v", got)
	}
}

func TestDetectXcodeDeveloperDirOnDarwin(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("darwin only")
	}
	if _, err := os.Stat("/Applications/Xcode.app/Contents/Developer/usr/bin/simctl"); err != nil {
		t.Skip("Xcode.app not installed on this host")
	}
	// Simulate xcode-select pointing at CommandLineTools: this fake xcrun fails unless
	// DEVELOPER_DIR is set, so only the installed Xcode.app fallback can make simctl work.
	// Stripping DEVELOPER_DIR alone is not enough on hosts where xcode-select already
	// points at Xcode, because the inherited toolchain keeps working.
	binDir := t.TempDir()
	xcrunPath := filepath.Join(binDir, "xcrun")
	xcrunScript := "#!/bin/sh\nif [ -z \"$DEVELOPER_DIR\" ]; then exit 1; fi\nexec /usr/bin/xcrun \"$@\"\n"
	if err := os.WriteFile(xcrunPath, []byte(xcrunScript), 0o755); err != nil {
		t.Fatal(err)
	}
	baseEnv := deleteEnvValue(os.Environ(), "DEVELOPER_DIR")
	baseEnv = setEnvValue(baseEnv, "PATH", binDir+string(os.PathListSeparator)+envValue(baseEnv, "PATH"))
	devDir, ok := DetectXcodeDeveloperDir(t.Context(), baseEnv)
	if !ok || devDir == "" {
		t.Fatalf("expected DetectXcodeDeveloperDir to locate installed Xcode.app, got dir=%q ok=%v", devDir, ok)
	}
	pa := LocalPlatformAvailability(t.Context(), baseEnv, kongproto.PlatformIOS)
	if !pa.Available {
		t.Fatalf("expected iOS platform available when Xcode.app is installed, got reason=%q", pa.Reason)
	}
}

func TestToolchainPruneKeepsRequiredPreviousAndInUse(t *testing.T) {
	stateDir := t.TempDir()
	tc := NewToolchain(stateDir)
	makeInstalled := func(ver string, mtime time.Time) ToolPaths {
		spec := hubSpec
		spec.version = ver
		p := tc.toolPaths(spec)
		if err := os.MkdirAll(filepath.Dir(p.EntryPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p.EntryPath, []byte("export {};\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p.SentinelPath, []byte(ver+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p.SentinelPath, mtime, mtime); err != nil {
			t.Fatal(err)
		}
		return p
	}

	now := time.Now()
	pInUse := makeInstalled("0.20.0", now.Add(-4*time.Hour))
	pStale := makeInstalled("0.22.0", now.Add(-3*time.Hour))
	pPrev := makeInstalled("0.24.0", now.Add(-2*time.Hour))

	origList := listRunningProcessCommands
	t.Cleanup(func() { listRunningProcessCommands = origList })
	listRunningProcessCommands = func() (string, bool) {
		return "node " + pInUse.EntryPath + " --port 9999\n", true
	}

	// Without required version installed, pruning must be a no-op.
	tc.pruneOldVersionsLocked(hubSpec)
	if _, err := os.Stat(pStale.InstallDir); err != nil {
		t.Fatalf("expected stale version to stay before required version is installed: %v", err)
	}

	// Install required version -> keeps required, most recent previous (0.24.0), and in-use (0.20.0); removes 0.22.0.
	pReq := makeInstalled(DeviceHubVersion, now)
	tc.pruneOldVersionsLocked(hubSpec)

	for _, keep := range []struct {
		label string
		path  string
	}{
		{"required", pReq.InstallDir},
		{"previous", pPrev.InstallDir},
		{"in-use", pInUse.InstallDir},
	} {
		if _, err := os.Stat(keep.path); err != nil {
			t.Fatalf("expected %s version %s to be retained, err=%v", keep.label, keep.path, err)
		}
	}
	if _, err := os.Stat(pStale.InstallDir); !os.IsNotExist(err) {
		t.Fatalf("expected stale unused version %s to be pruned", pStale.InstallDir)
	}
}

func TestBuildHostEnvironmentPreservesUserPathPrecedence(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("darwin only")
	}
	userNodeDir := "/Users/example/.n/bin"
	base := []string{"PATH=" + userNodeDir + ":/usr/bin:/bin"}

	env := BuildHostEnvironment(base, "/Applications/Xcode.app/Contents/Developer", "", "")
	gotPath := envValue(env, "PATH")
	userIdx := strings.Index(gotPath, userNodeDir)
	brewIdx := strings.Index(gotPath, "/opt/homebrew/bin")
	if userIdx < 0 || brewIdx < 0 || userIdx > brewIdx {
		t.Fatalf("expected user PATH %q before /opt/homebrew/bin fallback, got %q", userNodeDir, gotPath)
	}

	explicitNodeDir := "/Users/example/.nvm/versions/node/v24.0.0/bin"
	envWithNode := BuildHostEnvironment(base, "", "", filepath.Join(explicitNodeDir, "node"))
	gotPathWithNode := envValue(envWithNode, "PATH")
	explicitIdx := strings.Index(gotPathWithNode, explicitNodeDir)
	userIdx2 := strings.Index(gotPathWithNode, userNodeDir)
	if explicitIdx < 0 || userIdx2 < 0 || explicitIdx > userIdx2 {
		t.Fatalf("expected explicit nodePath dir %q before user PATH %q, got %q", explicitNodeDir, userNodeDir, gotPathWithNode)
	}
}

func TestWithNodeExtraCACerts(t *testing.T) {
	tmp := t.TempDir()
	customCA := filepath.Join(tmp, "custom.pem")
	if err := os.WriteFile(customCA, []byte("test-ca\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sslCert := filepath.Join(tmp, "ssl.pem")
	if err := os.WriteFile(sslCert, []byte("ssl-ca\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Explicit NODE_EXTRA_CA_CERTS must be preserved verbatim.
	preserved := withNodeExtraCACerts([]string{"NODE_EXTRA_CA_CERTS=" + customCA, "SSL_CERT_FILE=" + sslCert})
	if got := envValue(preserved, "NODE_EXTRA_CA_CERTS"); got != customCA {
		t.Fatalf("expected existing NODE_EXTRA_CA_CERTS %q preserved, got %q", customCA, got)
	}

	// When unset, SSL_CERT_FILE takes precedence if it points to an existing file.
	fromSSL := withNodeExtraCACerts([]string{"SSL_CERT_FILE=" + sslCert})
	if got := envValue(fromSSL, "NODE_EXTRA_CA_CERTS"); got != sslCert {
		t.Fatalf("expected NODE_EXTRA_CA_CERTS from SSL_CERT_FILE %q, got %q", sslCert, got)
	}

	// On darwin, falls back to the OS CA bundle (/etc/ssl/cert.pem) when nothing is set.
	if runtime.GOOS == "darwin" {
		if info, err := os.Stat("/etc/ssl/cert.pem"); err == nil && !info.IsDir() {
			fallback := withNodeExtraCACerts(nil)
			if got := envValue(fallback, "NODE_EXTRA_CA_CERTS"); got != "/etc/ssl/cert.pem" {
				t.Fatalf("expected darwin fallback /etc/ssl/cert.pem, got %q", got)
			}
		}
	}
}
