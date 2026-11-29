package main

import (
	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	settingsui "kong/internal/ui/settings"
	"strings"
)

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/antigravity"
	"kong/internal/testpreview"
	"kong/locales"
)

func testHostTargetTriple() string {
	switch runtime.GOOS {
	case "darwin":
		if runtime.GOARCH == "arm64" {
			return "aarch64-apple-darwin"
		}
		if runtime.GOARCH == "amd64" {
			return "x86_64-apple-darwin"
		}
	case "linux":
		if runtime.GOARCH == "arm64" {
			return "aarch64-unknown-linux-musl"
		}
		if runtime.GOARCH == "amd64" {
			return "x86_64-unknown-linux-musl"
		}
	}
	return ""
}

func buildUITestCodexArchive(t *testing.T, version, target string) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	writeFile := func(name string, mode int64, body []byte) {
		hdr := &tar.Header{Name: name, Mode: mode, Size: int64(len(body)), Typeflag: tar.TypeReg}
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
	writeFile("bin/codex", 0755, []byte(fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo \"codex-cli %s\"; exit 0; fi\nexit 0\n", version)))
	writeFile("bin/codex-code-mode-host", 0755, []byte("#!/bin/sh\nexit 0\n"))
	writeFile("codex-path/rg", 0755, []byte("#!/bin/sh\nexit 0\n"))
	_ = tw.Close()
	_ = gz.Close()
	data := buf.Bytes()
	sum := sha256.Sum256(data)
	return data, hex.EncodeToString(sum[:])
}

func buildUITestAntigravityScript(version string) []byte {
	return []byte(fmt.Sprintf(`#!/bin/sh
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
`, version, version))
}

func buildUITestAntigravityArchive(t *testing.T, version string) ([]byte, string) {
	t.Helper()
	body := buildUITestAntigravityScript(version)
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	hdr := &tar.Header{Name: "antigravity", Mode: 0755, Size: int64(len(body)), Typeflag: tar.TypeReg}
	if err := tw.WriteHeader(hdr); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(body); err != nil {
		t.Fatal(err)
	}
	_ = tw.Close()
	_ = gz.Close()
	data := buf.Bytes()
	sum := sha512.Sum512(data)
	return data, hex.EncodeToString(sum[:])
}

func TestCodexBinarySettingsLifecycleLocalizationAndScroll(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock")
	}
	target := testHostTargetTriple()
	if target == "" {
		t.Skip("unsupported target")
	}

	arc169, sha169 := buildUITestCodexArchive(t, "0.169.0", target)
	arc170, sha170 := buildUITestCodexArchive(t, "0.170.0", target)
	agy1510, agySha1510 := buildUITestAntigravityArchive(t, "1.5.10")
	agy1511, agySha1511 := buildUITestAntigravityArchive(t, "1.5.11")

	var (
		mu         sync.Mutex
		version    = "0.169.0"
		arc        = arc169
		sha        = sha169
		agyVersion = "1.5.10"
		agyArc     = agy1510
		agySha     = agySha1510
		agyStall   = false
	)
	agyStartedCh := make(chan struct{}, 4)
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		v, d, s := version, arc, sha
		av, ad, as, stall := agyVersion, agyArc, agySha, agyStall
		mu.Unlock()
		switch r.URL.Path {
		case "/feed":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"version": v,
				"assets": map[string]any{
					target: map[string]any{
						"version":       v,
						"target":        target,
						"url":           srv.URL + "/pkg.tar.gz",
						"sha256":        s,
						"archive_bytes": len(d),
					},
				},
			})
		case "/pkg.tar.gz":
			_, _ = w.Write(d)
		case "/agy-feed":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"version":       av,
				"url":           srv.URL + "/agy.tar.gz",
				"sha512":        as,
				"archive_bytes": len(ad),
			})
		case "/agy.tar.gz":
			if stall {
				w.Header().Set("Content-Length", fmt.Sprintf("%d", len(ad)))
				w.WriteHeader(http.StatusOK)
				half := len(ad) / 2
				if half > 0 {
					_, _ = w.Write(ad[:half])
				}
				if fl, ok := w.(http.Flusher); ok {
					fl.Flush()
				}
				select {
				case agyStartedCh <- struct{}{}:
				default:
				}
				<-r.Context().Done()
				return
			}
			_, _ = w.Write(ad)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	stateDir := t.TempDir()
	pathBinDir := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_CODEX_PURE_PATH", "1")
	t.Setenv("PATH", pathBinDir)

	a := newApp()
	a.prefs.Interface.Language = "en"

	var (
		qMu   sync.Mutex
		queue []func()
	)
	enqueue := func(fn func()) {
		qMu.Lock()
		queue = append(queue, fn)
		qMu.Unlock()
	}
	drain := func() {
		for {
			qMu.Lock()
			if len(queue) == 0 {
				qMu.Unlock()
				return
			}
			cur := append([]func(){}, queue...)
			queue = nil
			qMu.Unlock()
			for _, fn := range cur {
				fn()
			}
		}
	}
	a.chatCtrl().State.BinCodex.BinaryDispatchMain = enqueue

	svc, err := agentsvc.New(agentsvc.Options{
		StateDir:       stateDir,
		ReleaseFeedURL: srv.URL + "/feed",
		PurePATHOnly:   true,
		OnBinaryStateChanged: func(st agentproto.ProviderBinaryState) {
			cp := st
			enqueue(func() {
				a.settingsCtrl().ApplyCodexBinaryState(cp)
			})
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.RegisterDriver(antigravity.NewDriver(antigravity.Options{
		Service:        svc,
		ReleaseFeedURL: srv.URL + "/agy-feed",
		OnBinaryStateChanged: func(st agentproto.ProviderBinaryState) {
			cp := st
			enqueue(func() {
				a.settingsCtrl().ApplyAntigravityBinaryState(cp)
			})
		},
	}))
	defer svc.Close()
	a.setTestAgentService(svc)

	tt := testpreview.NewTester(t, a.settingsView, 900, 580)
	pumpUntil := func(timeout time.Duration, pred func() bool) {
		t.Helper()
		deadline := time.Now().Add(timeout)
		for time.Now().Before(deadline) {
			drain()
			tt.Frame()
			if pred() {
				return
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for UI condition (agyBinary=%+v, texts=%v)", a.chatCtrl().State.AgyBinary, tt.Texts())
	}

	// 1. Navigate to Agents and verify unified Agents & Accounts card with both rows uninstalled + Orchestration & Updates.
	click(t, tt, "Agents")
	drain()
	tt.Frame()
	for _, want := range []string{
		"Agents & Accounts", "Codex CLI", "Antigravity CLI", "Not installed",
		"Install Codex", "Install Antigravity",
		"Automatic updates", "Check and notify",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing expected initial text %q (texts=%v)", want, tt.Texts())
		}
	}
	for _, unwanted := range []string{"Check Updates", "Install Managed", "Binary source", "Auto-check engine updates", "Check interval"} {
		if tt.HasText(unwanted) {
			t.Fatalf("unexpected removed control %q shown in uninstalled CLI Runtimes UI", unwanted)
		}
	}

	// 2. Click Install Codex -> upgrades to 0.169.0, then drill into Manage subpage for Check Updates + Uninstall.
	click(t, tt, "Install Codex")
	pumpUntil(5*time.Second, func() bool {
		return tt.HasText("v0.169.0 · Ready") && tt.HasText("Manage")
	})
	click(t, tt, "Manage")
	pumpUntil(5*time.Second, func() bool {
		return tt.HasText("v0.169.0 · Ready") && tt.HasText("Check Updates") && tt.HasText("Uninstall")
	})
	for _, unwanted := range []string{"Install Managed", "Reinstall"} {
		if tt.HasText(unwanted) {
			t.Fatalf("unexpected control %q shown when managed Codex is installed", unwanted)
		}
	}

	// 3. Switch Codex feed to 0.170.0, click Check Updates -> Update to 0.170.0 -> install update.
	mu.Lock()
	version, arc, sha = "0.170.0", arc170, sha170
	mu.Unlock()
	click(t, tt, "Check Updates")
	pumpUntil(5*time.Second, func() bool {
		return tt.HasText("Update to 0.170.0")
	})
	click(t, tt, "Update to 0.170.0")
	pumpUntil(5*time.Second, func() bool {
		return tt.HasText("v0.170.0 · Ready")
	})

	// 4. Verify external Homebrew install exposes package-manager uninstall with the exact command.
	a.settingsCtrl().ApplyCodexBinaryState(agentproto.ProviderBinaryState{
		Driver:            agentproto.EngineCodex,
		Installed:         true,
		ExecutablePath:    "/opt/homebrew/bin/codex",
		Source:            agentproto.BinarySourceHomebrew,
		InstalledVersion:  "0.169.0",
		Compatibility:     "supported",
		ProtocolMode:      agentsvc.ProtocolModeV2,
		CanInstallManaged: true,
		CanRemoveManaged:  false,
		CanRemove:         true,
		RemoveCommand:     "brew uninstall --cask codex",
		Phase:             agentproto.BinaryPhaseIdle,
	})
	drain()
	tt.Frame()
	for _, want := range []string{"Homebrew", "v0.169.0 · Ready", "Check Updates", "Uninstall"} {
		if !tt.HasText(want) {
			t.Fatalf("missing expected homebrew text %q", want)
		}
	}
	for _, unwanted := range []string{"Install Managed", "Binary source", "Auto-check engine updates"} {
		if tt.HasText(unwanted) {
			t.Fatalf("unexpected control %q shown in homebrew single-row UI", unwanted)
		}
	}
	click(t, tt, "Uninstall")
	drain()
	tt.Frame()
	for _, want := range []string{"Uninstall Codex CLI?", "brew uninstall --cask codex"} {
		if !tt.HasText(want) {
			t.Fatalf("missing external Codex uninstall confirmation text %q", want)
		}
	}
	click(t, tt, "Cancel")
	drain()
	tt.Frame()

	// Restore real managed Codex state and test Uninstall confirmation modal & clean uninstall.
	a.settingsCtrl().ApplyCodexBinaryState(svc.ManagedProviderBinaryStatus(context.Background()))
	drain()
	tt.Frame()
	click(t, tt, "Uninstall")
	drain()
	tt.Frame()
	if !tt.HasText("Uninstall managed Codex?") {
		t.Fatal("missing uninstall confirmation modal")
	}
	click(t, tt, "Uninstall Runtime")
	pumpUntil(5*time.Second, func() bool {
		return !a.chatCtrl().State.BinCodex.Binary.Installed && !a.settings.CLIRuntimes.CodexConfirmOpen
	})

	// Return to Agents main page before testing Antigravity install -> manage subpage.
	a.settings.Navigate(settingsui.CategoryIndex("agents"))
	tt.Frame()

	// 5. Exercise Antigravity CLI download -> cancel -> retry -> managed install -> update -> uninstall.
	mu.Lock()
	agyStall = true
	mu.Unlock()
	click(t, tt, "Install Antigravity")
	select {
	case <-agyStartedCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for stalled Antigravity download to start")
	}
	pumpUntil(5*time.Second, func() bool {
		return a.chatCtrl().State.AgyBinary.Phase == agentproto.BinaryPhaseDownloading && tt.HasText("Cancel")
	})
	click(t, tt, "Cancel Antigravity Operation")
	pumpUntil(5*time.Second, func() bool {
		return tt.HasText("Cancelled. Previous runtime kept.") && tt.HasText("Retry")
	})

	mu.Lock()
	agyStall = false
	mu.Unlock()
	click(t, tt, "Retry Antigravity Install")
	pumpUntil(5*time.Second, func() bool {
		return tt.HasText("v1.5.10 · Ready") && a.chatCtrl().State.AgyBinary.CanRemoveManaged
	})

	a.settings.NavigateSubpage("agent_antigravity")
	tt.Frame()

	mu.Lock()
	agyVersion, agyArc, agySha = "1.5.11", agy1511, agySha1511
	mu.Unlock()
	click(t, tt, "Check Antigravity Updates")
	pumpUntil(5*time.Second, func() bool {
		return tt.HasText("Update to 1.5.11")
	})
	click(t, tt, "Update Antigravity to 1.5.11")
	pumpUntil(5*time.Second, func() bool {
		return tt.HasText("v1.5.11 · Ready")
	})

	click(t, tt, "Uninstall Antigravity")
	drain()
	tt.Frame()
	if !tt.HasText("Uninstall managed Antigravity?") {
		t.Fatal("missing Antigravity uninstall confirmation modal")
	}
	click(t, tt, "Uninstall Runtime")
	pumpUntil(5*time.Second, func() bool {
		return !a.chatCtrl().State.AgyBinary.Installed && !a.settings.CLIRuntimes.AgyConfirmOpen
	})

	// 6. Exercise system $PATH agy single-copy takeover + atomic in-place update (zero managed copy).
	agy1512, agySha1512 := buildUITestAntigravityArchive(t, "1.5.12")
	pathAgy := filepath.Join(pathBinDir, "agy")
	if err := os.WriteFile(pathAgy, buildUITestAntigravityScript("1.5.11"), 0755); err != nil {
		t.Fatal(err)
	}
	agyBinSt := func() agentproto.ProviderBinaryState {
		st, _ := svc.ProviderBinaryStatus(context.Background(), agentproto.EngineAntigravity)
		return st
	}
	a.settingsCtrl().ApplyAntigravityBinaryState(agyBinSt())
	drain()
	tt.Frame()
	for _, want := range []string{"System PATH", "v1.5.11 · Ready", "Check Updates"} {
		if !tt.HasText(want) {
			t.Fatalf("missing adopted system PATH agy text %q", want)
		}
	}
	if tt.HasText("Install Antigravity") {
		t.Fatal("adopted system PATH agy must not offer duplicate Install action")
	}
	if _, hasUninstall := tt.AccessByRole(ui.RoleButton, "Uninstall Antigravity"); hasUninstall {
		t.Fatal("adopted system PATH agy must not offer duplicate Uninstall action")
	}
	mu.Lock()
	agyVersion, agyArc, agySha = "1.5.12", agy1512, agySha1512
	mu.Unlock()
	click(t, tt, "Check Antigravity Updates")
	pumpUntil(5*time.Second, func() bool {
		return tt.HasText("Update to 1.5.12")
	})
	click(t, tt, "Update Antigravity to 1.5.12")
	pumpUntil(5*time.Second, func() bool {
		return tt.HasText("v1.5.12 · Ready") && a.chatCtrl().State.AgyBinary.Source == agentproto.BinarySourceSystem
	})
	if _, err := os.Stat(filepath.Join(stateDir, "tools", "antigravity")); !os.IsNotExist(err) {
		t.Fatalf("expected zero managed duplicate copy after in-place system PATH update, got err=%v", err)
	}
	if err := os.Remove(pathAgy); err != nil {
		t.Fatal(err)
	}
	a.settingsCtrl().ApplyAntigravityBinaryState(agyBinSt())
	drain()
	tt.Frame()

	// 7. Test live language switch EN -> zh-Hans + update policy controls + IPv6/page-size error copy.
	a.settings.Navigate(settingsui.CategoryIndex("agents"))
	a.setLanguage("zh-Hans")
	drain()
	tt.Frame()
	for _, want := range []string{
		"代理与账号", "Codex CLI", "Antigravity CLI", "未安装",
		"安装 Codex", "安装 Antigravity",
		"自动更新", "自动检查并提示",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing zh-Hans translation %q", want)
		}
	}
	for _, unwanted := range []string{"可执行文件来源", "自动检查引擎更新", "托管安装", "自动检查间隔（小时）"} {
		if tt.HasText(unwanted) {
			t.Fatalf("unexpected removed zh-Hans control %q", unwanted)
		}
	}
	a.prefs.Integrations.RuntimeUpdatePolicy = agentproto.BinaryUpdatePolicyAuto
	a.prefs.Integrations.RuntimeCheckIntervalHours = 3
	a.settingsCtrl().CLIRuntimeUpdatePreferencesChanged()
	drain()
	tt.Frame()
	if got := agyBinSt().Config; got.UpdatePolicy != agentproto.BinaryUpdatePolicyAuto || got.CheckIntervalHours != 3 || !got.AutoUpdateEngines {
		t.Fatalf("expected Antigravity config synced to auto / 3h, got %+v", got)
	}
	if got := svc.ManagedProviderBinaryStatus(context.Background()).Config; got.UpdatePolicy != agentproto.BinaryUpdatePolicyAuto || got.CheckIntervalHours != 3 || !got.AutoUpdateEngines {
		t.Fatalf("expected Codex config synced to auto / 3h, got %+v", got)
	}
	a.settingsCtrl().ApplyAntigravityBinaryState(agentproto.ProviderBinaryState{
		Driver:    agentproto.EngineAntigravity,
		Phase:     agentproto.BinaryPhaseFailed,
		ErrorKind: "ipv6_required",
	})
	tt.Frame()
	if !tt.HasText("IPv6") {
		t.Fatal("expected localized IPv6 diagnostic error in zh-Hans")
	}
	a.settingsCtrl().ApplyAntigravityBinaryState(agentproto.ProviderBinaryState{
		Driver:    agentproto.EngineAntigravity,
		Phase:     agentproto.BinaryPhaseFailed,
		ErrorKind: "large_page_kernel",
	})
	tt.Frame()
	if !tt.HasText("4 KiB") {
		t.Fatal("expected localized 4 KiB page-size diagnostic error in zh-Hans")
	}
	a.prefs.Integrations.RuntimeUpdatePolicy = agentproto.BinaryUpdatePolicyCheck
	a.prefs.Integrations.RuntimeCheckIntervalHours = 1
	a.settingsCtrl().CLIRuntimeUpdatePreferencesChanged()
	a.settingsCtrl().ApplyAntigravityBinaryState(agyBinSt())
	drain()
	tt.Frame()

	// 8. Verify Animation Style Off -> zero pending frames both at rest and during active download progress.
	a.motion = int(kit.MotionOff)
	a.preferencesChanged()
	drain()
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	tt.Frame()
	if tt.FramePending() {
		t.Fatal("expected zero pending frames when idle under Animation Style: Off")
	}
	a.settingsCtrl().ApplyAntigravityBinaryState(agentproto.ProviderBinaryState{
		Driver:          agentproto.EngineAntigravity,
		Phase:           agentproto.BinaryPhaseDownloading,
		OperationID:     "agy-op-motion-off",
		DownloadedBytes: 50_000_000,
		TotalBytes:      200_000_000,
	})
	tt.Frame()
	tt.Frame()
	if tt.FramePending() {
		t.Fatal("expected zero continuous animation frames during download when Animation Style: Off")
	}
	a.settingsCtrl().ApplyAntigravityBinaryState(agyBinSt())

	// 9. Verify Integrations TrackScroll works smoothly across wheel, small swipe, and scrollbar drag (down and back up).
	a.setLanguage("en")
	drain()
	tt.SetSize(900, 220)
	tt.Frame()
	if a.settingsCtrl().BinarySettingsScroll.MaxY <= 0 {
		t.Fatalf("expected compact window to make Integrations scrollable, got MaxY=%v", a.settingsCtrl().BinarySettingsScroll.MaxY)
	}
	tt.Scroll(560, 140, 0, 80)
	tt.Frame()
	afterWheel := a.settingsCtrl().BinarySettingsScroll.Y
	tt.Scroll(560, 140, 0, 12)
	tt.Frame()
	afterSwipe := a.settingsCtrl().BinarySettingsScroll.Y
	if afterWheel <= 0 || afterSwipe <= afterWheel {
		t.Fatalf("expected Integrations TrackScroll to scroll cleanly on wheel+swipe: wheel=%v swipe=%v", afterWheel, afterSwipe)
	}
	const (
		trackTop = float32(54)
		viewH    = float32(220) - trackTop
	)
	maxY := a.settingsCtrl().BinarySettingsScroll.MaxY
	thumbLen := max(float32(28), viewH*viewH/(viewH+maxY))
	thumbY := trackTop + (afterSwipe/maxY)*(viewH-thumbLen) + thumbLen/2
	dragToY := min(float32(214), thumbY+60)
	tt.Press(895, thumbY)
	tt.Move(895, dragToY)
	tt.Release(895, dragToY)
	tt.Frame()
	if a.settingsCtrl().BinarySettingsScroll.Y <= afterSwipe {
		t.Fatalf("expected scrollbar thumb drag to advance scroll offset from %v (thumbY=%v maxY=%v), got %v", afterSwipe, thumbY, maxY, a.settingsCtrl().BinarySettingsScroll.Y)
	}
	afterDragDown := a.settingsCtrl().BinarySettingsScroll.Y
	tt.Scroll(560, 140, 0, -50)
	tt.Frame()
	if a.settingsCtrl().BinarySettingsScroll.Y >= afterDragDown {
		t.Fatalf("expected upward wheel scroll to move offset up from %v, got %v", afterDragDown, a.settingsCtrl().BinarySettingsScroll.Y)
	}

	// 10. Verify one-click Install Codex CTA in chat missing-binary banner.
	a.prefs.Interface.OnboardingCompleted = true
	if _, snap, err := svc.AddProject("demo", t.TempDir()); err != nil {
		t.Fatal(err)
	} else {
		a.chatCtrl().ApplyAgentIndex(snap)
	}
	a.chatCtrl().State.ProviderStat.DaemonLoaded = true
	a.chatCtrl().State.ProviderStat.Daemon = agentproto.DaemonStatus{Running: false, CodexPath: ""}
	chatTT := newTester(t, a)
	chatTT.Frame()
	if !chatTT.HasText("Codex CLI not found in PATH") || !chatTT.HasText("Install Codex") {
		t.Fatalf("expected missing-binary chat banner to include inline Install Codex CTA")
	}
	click(t, chatTT, "Install Codex")
	pumpUntil(5*time.Second, func() bool {
		chatTT.Frame()
		return a.chatCtrl().State.BinCodex.Binary.Installed && a.chatCtrl().State.BinCodex.Binary.InstalledVersion == "0.170.0"
	})
}

func TestCodexBinarySettingsRenderArtifacts(t *testing.T) {
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		t.Skip("KONG_RENDER_DIR not set")
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))

	save := func(name string, tt *testpreview.Tester) {
		t.Helper()
		tt.Frame()
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Light zh-Hans unified CLI Runtimes card (Homebrew Codex + System PATH Antigravity).
	a := newApp()
	a.setTestGateway(newFakeGateway(""))
	a.prefs.Interface.Language = "zh-Hans"
	a.settings.Navigate(settingsui.CategoryIndex("agents"))
	a.settingsCtrl().ApplyCodexBinaryState(agentproto.ProviderBinaryState{
		Driver:            agentproto.EngineCodex,
		Installed:         true,
		ExecutablePath:    "/opt/homebrew/bin/codex",
		Source:            agentproto.BinarySourceHomebrew,
		InstalledVersion:  "0.169.0",
		Compatibility:     "supported",
		ProtocolMode:      agentsvc.ProtocolModeV2,
		CanInstallManaged: true,
		Phase:             agentproto.BinaryPhaseIdle,
	})
	a.settingsCtrl().ApplyAntigravityBinaryState(agentproto.ProviderBinaryState{
		Driver:            agentproto.EngineAntigravity,
		Installed:         true,
		ExecutablePath:    "/Users/example/.local/bin/agy",
		Source:            agentproto.BinarySourceSystem,
		InstalledVersion:  "1.5.11",
		Compatibility:     "supported",
		ProtocolMode:      "acp-v1",
		CanInstallManaged: false,
		CanUpdate:         true,
		CanRemoveManaged:  false,
		Phase:             agentproto.BinaryPhaseIdle,
	})
	tt := testpreview.NewTester(t, a.settingsView, 900, 580)
	save("codex-bin-light-zh-homebrew.png", tt)

	// 2. Light EN managed installs (Codex update available + Antigravity managed ready).
	a.prefs.Interface.Language = "en"
	a.settingsCtrl().ApplyCodexBinaryState(agentproto.ProviderBinaryState{
		Driver:            agentproto.EngineCodex,
		Installed:         true,
		ExecutablePath:    "/Users/example/Library/Application Support/Kong/tools/codex/0.169.0/bin/codex",
		Source:            agentproto.BinarySourceManaged,
		InstalledVersion:  "0.169.0",
		ManagedInstalled:  true,
		ManagedVersion:    "0.169.0",
		Compatibility:     "supported",
		ProtocolMode:      agentsvc.ProtocolModeV2,
		LatestVersion:     "0.170.0",
		UpdateAvailable:   true,
		CanInstallManaged: true,
		CanUpdate:         true,
		CanRemoveManaged:  true,
		Phase:             agentproto.BinaryPhaseIdle,
		Config:            agentproto.ProviderBinaryConfig{Mode: agentproto.BinaryModeManaged, Channel: agentproto.BinaryChannelStable},
	})
	a.settingsCtrl().ApplyAntigravityBinaryState(agentproto.ProviderBinaryState{
		Driver:            agentproto.EngineAntigravity,
		Installed:         true,
		ExecutablePath:    "/Users/example/Library/Application Support/Kong/tools/antigravity/1.5.11/antigravity",
		Source:            agentproto.BinarySourceManaged,
		InstalledVersion:  "1.5.11",
		ManagedInstalled:  true,
		ManagedVersion:    "1.5.11",
		Compatibility:     "supported",
		ProtocolMode:      "acp-v1",
		CanInstallManaged: true,
		CanUpdate:         true,
		CanRemoveManaged:  true,
		Phase:             agentproto.BinaryPhaseIdle,
		Config:            agentproto.ProviderBinaryConfig{Mode: agentproto.BinaryModeAuto, Channel: agentproto.BinaryChannelStable},
	})
	save("codex-bin-light-en-installed.png", tt)

	// 3. Dark EN Antigravity downloading progress bar alongside ready Codex.
	a.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	a.settingsCtrl().ApplyCodexBinaryState(agentproto.ProviderBinaryState{
		Driver:            agentproto.EngineCodex,
		Installed:         true,
		ExecutablePath:    "/opt/homebrew/bin/codex",
		Source:            agentproto.BinarySourceHomebrew,
		InstalledVersion:  "0.169.0",
		Compatibility:     "supported",
		ProtocolMode:      agentsvc.ProtocolModeV2,
		CanInstallManaged: true,
		Phase:             agentproto.BinaryPhaseIdle,
	})
	a.settingsCtrl().ApplyAntigravityBinaryState(agentproto.ProviderBinaryState{
		Driver:            agentproto.EngineAntigravity,
		CanInstallManaged: true,
		Phase:             agentproto.BinaryPhaseDownloading,
		OperationID:       "agy-op-demo",
		TargetVersion:     "1.5.11",
		DownloadedBytes:   88_400_000,
		TotalBytes:        226_000_000,
		Config:            agentproto.ProviderBinaryConfig{Mode: agentproto.BinaryModeAuto, Channel: agentproto.BinaryChannelStable},
	})
	save("codex-bin-dark-en-downloading.png", tt)

	// 4. Light zh-Hans both runtimes not installed.
	a.prefs.Interface.Scheme = 1
	a.prefs.Interface.Language = "zh-Hans"
	tt.SetDark(false)
	a.settingsCtrl().ApplyCodexBinaryState(agentproto.ProviderBinaryState{
		Driver:            agentproto.EngineCodex,
		Installed:         false,
		CanInstallManaged: true,
		Phase:             agentproto.BinaryPhaseIdle,
	})
	a.settingsCtrl().ApplyAntigravityBinaryState(agentproto.ProviderBinaryState{
		Driver:            agentproto.EngineAntigravity,
		Installed:         false,
		CanInstallManaged: true,
		Phase:             agentproto.BinaryPhaseIdle,
	})
	save("codex-bin-light-zh-not-installed.png", tt)

	// 5. Light zh-Hans full Integrations view with Kong CLI + Codex + Antigravity + Claude Code + OpenCode + Pi.
	a.gwMgr().ApplyKongCLIState(agentproto.KongCLICommandState{
		Supported:     true,
		InstalledPath: "/Users/example/.local/bin/kong",
		OnPath:        true,
	})
	a.settingsCtrl().ApplyCodexBinaryState(agentproto.ProviderBinaryState{
		Driver:           agentproto.EngineCodex,
		Installed:        true,
		Source:           agentproto.BinarySourceHomebrew,
		InstalledVersion: "0.170.0",
		Compatibility:    "supported",
		Phase:            agentproto.BinaryPhaseIdle,
	})
	a.settingsCtrl().ApplyAntigravityBinaryState(agentproto.ProviderBinaryState{
		Driver:           agentproto.EngineAntigravity,
		Installed:        true,
		Source:           agentproto.BinarySourceManaged,
		InstalledVersion: "1.5.11",
		Compatibility:    "supported",
		CanRemoveManaged: true,
		Phase:            agentproto.BinaryPhaseIdle,
	})
	a.gwMgr().ApplyExternalCLIBinaryState(agentproto.ProviderBinaryState{
		Driver:           agentproto.EngineClaude,
		Installed:        true,
		Source:           agentproto.BinarySourceNative,
		InstalledVersion: "2.0.76",
		LatestVersion:    "2.0.80",
		UpdateAvailable:  true,
		CanUpdate:        true,
		Compatibility:    "supported",
		Phase:            agentproto.BinaryPhaseIdle,
	})
	a.gwMgr().ApplyExternalCLIBinaryState(agentproto.ProviderBinaryState{
		Driver:            agentproto.EngineOpenCode,
		Installed:         false,
		CanInstallManaged: true,
		Phase:             agentproto.BinaryPhaseIdle,
	})
	a.gwMgr().ApplyExternalCLIBinaryState(agentproto.ProviderBinaryState{
		Driver:           agentproto.EnginePi,
		Installed:        true,
		Source:           agentproto.BinarySourceNpm,
		InstalledVersion: "0.53.0",
		Compatibility:    "supported",
		Phase:            agentproto.BinaryPhaseIdle,
	})
	tt.SetSize(960, 780)
	save("cli-runtimes-all-clis-zh.png", tt)
}

func TestKongCLIAndExternalCLIRuntimesUISettings(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script mock")
	}
	t.Setenv("CI", "true")
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))

	homeDir := t.TempDir()
	piBinDir := filepath.Join(homeDir, "pi-bin")
	helperDir := filepath.Join(t.TempDir(), "Contents", "Helpers")
	for _, d := range []string{piBinDir, helperDir} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
	}
	helperBin := filepath.Join(helperDir, "kong")
	if err := os.WriteFile(helperBin, []byte("#!/bin/sh\necho kong\n"), 0755); err != nil {
		t.Fatal(err)
	}
	piBin := filepath.Join(piBinDir, "pi")
	piInstaller := filepath.Join(homeDir, "install-pi.sh")
	piScript := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' '#!/bin/sh' 'if [ \"$1\" = \"--version\" ]; then echo \"pi 0.52.0\"; exit 0; fi' 'exit 0' > %q\nchmod +x %q\n", piBin, piBin)
	if err := os.WriteFile(piInstaller, []byte(piScript), 0755); err != nil {
		t.Fatal(err)
	}
	grokBin := filepath.Join(piBinDir, "grok")
	grokInstaller := filepath.Join(homeDir, "install-grok.sh")
	grokScript := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' '#!/bin/sh' 'if [ \"$1\" = \"--version\" ]; then echo \"grok 0.2.1\"; exit 0; fi' 'exit 0' > %q\nchmod +x %q\n", grokBin, grokBin)
	if err := os.WriteFile(grokInstaller, []byte(grokScript), 0755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("HOME", homeDir)
	t.Setenv("SHELL", "/bin/zsh")
	t.Setenv("ZDOTDIR", "")
	t.Setenv("PATH", piBinDir+":/usr/bin:/bin")

	var qMu sync.Mutex
	var mainQueue []func()
	enqueue := func(fn func()) {
		qMu.Lock()
		mainQueue = append(mainQueue, fn)
		qMu.Unlock()
	}
	drain := func() {
		for {
			qMu.Lock()
			if len(mainQueue) == 0 {
				qMu.Unlock()
				return
			}
			batch := mainQueue
			mainQueue = nil
			qMu.Unlock()
			for _, fn := range batch {
				fn()
			}
		}
	}

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.chatCtrl().State.BinCodex.BinaryDispatchMain = enqueue

	svc, err := agentsvc.New(agentsvc.Options{
		StateDir:                 t.TempDir(),
		PurePATHOnly:             true,
		KongCLIHomeDir:           homeDir,
		KongCLIBundledExecutable: helperBin,
		ExternalInstallCommands: map[string][]string{
			agentproto.EngineClaude:   {"/bin/sh", "-c", "exit 0"},
			agentproto.EngineOpenCode: {"/bin/sh", "-c", "exit 0"},
			agentproto.EngineGrok:     {"/bin/sh", grokInstaller},
			agentproto.EnginePi:       {"/bin/sh", piInstaller},
		},
		OnExternalCLIBinaryStateChanged: func(st agentproto.ProviderBinaryState) {
			enqueue(func() { a.gwMgr().ApplyExternalCLIBinaryState(st) })
		},
		OnKongCLIStateChanged: func(st agentproto.KongCLICommandState) {
			enqueue(func() { a.gwMgr().ApplyKongCLIState(st) })
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	a.setTestAgentService(svc)

	tt := testpreview.NewTester(t, a.settingsView, 960, 860)
	pumpUntil := func(timeout time.Duration, pred func() bool) {
		t.Helper()
		deadline := time.Now().Add(timeout)
		for time.Now().Before(deadline) {
			drain()
			tt.Frame()
			if pred() {
				return
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for UI condition (agyBinary=%+v, texts=%v)", a.chatCtrl().State.AgyBinary, tt.Texts())
	}
	assertVerticalOrder := func(labels ...string) {
		t.Helper()
		prevY := float32(-1)
		for i, lbl := range labels {
			r, ok := tt.Find(lbl)
			if !ok {
				t.Fatalf("expected element %q to be visible when checking order", lbl)
			}
			if i > 0 && !(r.Y > prevY) {
				t.Fatalf("expected %q (Y=%.1f) to render below %q (Y=%.1f)", lbl, r.Y, labels[i-1], prevY)
			}
			prevY = r.Y
		}
	}

	// 1. Kong CLI lives under Plugins & Tools; install Kong CLI -> Add to PATH -> verify ~/.zshrc updated.
	click(t, tt, "Plugins & Tools")
	drain()
	tt.Frame()
	for _, want := range []string{"Command-Line & Terminal", "Kong CLI", "Install"} {
		if !tt.HasText(want) {
			t.Fatalf("missing expected Kong CLI text %q in Plugins & Tools", want)
		}
	}
	kongCLIRect, ok := tt.Find("Kong CLI")
	if !ok {
		t.Fatal("missing Kong CLI title bounds")
	}
	clickedKongInstall := false
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == "Install" && info.Bounds.Y >= kongCLIRect.Y-16 {
			tt.ClickAt(info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2)
			tt.Frame()
			clickedKongInstall = true
			break
		}
	}
	if !clickedKongInstall {
		t.Fatalf("missing Install button on Kong CLI row (kongCLIRect=%+v)", kongCLIRect)
	}
	pumpUntil(5*time.Second, func() bool {
		return tt.HasText("Add to PATH") && tt.HasText("Remove")
	})
	click(t, tt, "Add to PATH")
	pumpUntil(5*time.Second, func() bool {
		return tt.HasText("added to ~/.zshrc") && !tt.HasText("Add to PATH")
	})

	// 2. Primary CLIs (Codex, Claude, Antigravity) + "Show more CLIs (5)" live under Agents; uninstalled optional CLIs stay collapsed.
	click(t, tt, "Agents")
	drain()
	tt.Frame()
	for _, want := range []string{
		"Agents & Accounts", "Codex CLI", "Claude Code", "Antigravity CLI",
		"Install Claude Code", "Show more CLIs (5)",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing expected initial text %q", want)
		}
	}
	for _, hidden := range []string{"Pi", "OpenCode", "Grok CLI", "Cursor CLI", "Kimi CLI", "Install Pi", "Install OpenCode", "Install Grok", "Install Cursor", "Install Kimi"} {
		if tt.HasText(hidden) {
			t.Fatalf("expected uninstalled optional CLI text %q to stay collapsed initially", hidden)
		}
	}
	assertVerticalOrder("Codex CLI", "Claude Code", "Antigravity CLI")

	// 3. Expand "Show more CLIs (5)" to verify Pi/OpenCode/Grok/Cursor/Kimi order & collapse; installing Pi/Grok keeps them visible when collapsed.
	click(t, tt, "Show more CLIs (5)")
	drain()
	tt.Frame()
	for _, want := range []string{"Pi", "OpenCode", "Grok CLI", "Cursor CLI", "Kimi CLI", "Install Pi", "Install OpenCode", "Install Grok", "Install Cursor", "Install Kimi", "Hide uninstalled optional CLIs"} {
		if !tt.HasText(want) {
			t.Fatalf("missing expanded optional CLI text %q", want)
		}
	}
	assertVerticalOrder("Codex CLI", "Claude Code", "Antigravity CLI", "Pi", "OpenCode", "Grok CLI", "Cursor CLI", "Kimi CLI")

	click(t, tt, "Hide uninstalled optional CLIs")
	drain()
	tt.Frame()
	for _, hidden := range []string{"Pi", "OpenCode", "Grok CLI", "Cursor CLI", "Kimi CLI", "Install Pi", "Install OpenCode", "Install Grok", "Install Cursor", "Install Kimi"} {
		if tt.HasText(hidden) {
			t.Fatalf("expected %q to collapse again behind Show more CLIs (5)", hidden)
		}
	}
	if !tt.HasText("Show more CLIs (5)") {
		t.Fatal("expected Show more CLIs (5) after collapsing uninstalled optional CLIs")
	}

	click(t, tt, "Show more CLIs (5)")
	drain()
	tt.Frame()
	click(t, tt, "Install Pi")
	pumpUntil(5*time.Second, func() bool {
		return tt.HasText("v0.52.0 · Ready")
	})
	click(t, tt, "Hide uninstalled optional CLIs")
	drain()
	tt.Frame()
	if !tt.HasText("Pi") || !tt.HasText("v0.52.0 · Ready") || tt.HasText("OpenCode") || tt.HasText("Grok CLI") || !tt.HasText("Show more CLIs (4)") {
		t.Fatal("expected installed Pi to auto-show while uninstalled optional CLIs collapse behind Show more CLIs (4)")
	}

	click(t, tt, "Show more CLIs (4)")
	drain()
	tt.Frame()
	click(t, tt, "Install Grok")
	pumpUntil(5*time.Second, func() bool {
		return tt.HasText("v0.2.1 · Ready")
	})
	click(t, tt, "Hide uninstalled optional CLIs")
	drain()
	tt.Frame()
	if !tt.HasText("Pi") || !tt.HasText("Grok CLI") || tt.HasText("OpenCode") || !tt.HasText("Show more CLIs (3)") {
		t.Fatal("expected installed Pi and Grok CLI to auto-show while remaining uninstalled CLIs collapse behind Show more CLIs (3)")
	}

	click(t, tt, "Show more CLIs (3)")
	drain()
	tt.Frame()

	// 4. Uninstall an installed external CLI through its detected native layout, then reinstall it.
	click(t, tt, "Uninstall Pi")
	drain()
	tt.Frame()
	for _, want := range []string{"Uninstall Pi?", "Remove ~/pi-bin/pi", "Login credentials, settings, and session history are kept."} {
		if !tt.HasText(want) {
			t.Fatalf("missing Pi uninstall confirmation text %q", want)
		}
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, "external-cli-uninstall.png"))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, tt.Image()); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	click(t, tt, "Confirm uninstall Pi")
	pumpUntil(5*time.Second, func() bool {
		return tt.HasText("Install Pi") && !tt.HasText("v0.52.0 · Ready")
	})
	if _, err := os.Stat(piBin); !os.IsNotExist(err) {
		t.Fatalf("expected Pi executable to be removed, err=%v", err)
	}
	click(t, tt, "Install Pi")
	pumpUntil(5*time.Second, func() bool {
		return tt.HasText("v0.52.0 · Ready")
	})

	// 5. Uninstall an external Antigravity install and verify its row updates from its own state.
	agyBin := filepath.Join(piBinDir, "agy")
	if err := os.WriteFile(agyBin, []byte("#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo \"1.5.12\"; exit 0; fi\nexit 0\n"), 0755); err != nil {
		t.Fatal(err)
	}
	a.settingsCtrl().RefreshAntigravityBinaryStatusAsync()
	pumpUntil(5*time.Second, func() bool {
		return tt.HasText("v1.5.12 · Ready")
	})
	agyRect, ok := tt.Find("Antigravity CLI")
	if !ok {
		t.Fatal("missing Antigravity CLI row bounds")
	}
	clickedAgyManage := false
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == "Manage" && info.Bounds.Y >= agyRect.Y-16 && info.Bounds.Y <= agyRect.Y+36 {
			tt.ClickAt(info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2)
			tt.Frame()
			clickedAgyManage = true
			break
		}
	}
	if !clickedAgyManage {
		t.Fatalf("missing Manage button on Antigravity CLI row (agyRect=%+v)", agyRect)
	}
	drain()
	tt.Frame()
	click(t, tt, "Uninstall Antigravity")
	drain()
	tt.Frame()
	for _, want := range []string{"Uninstall Antigravity CLI?", "Remove ~/pi-bin/agy"} {
		if !tt.HasText(want) {
			t.Fatalf("missing Antigravity uninstall confirmation text %q", want)
		}
	}
	click(t, tt, "Confirm uninstall Antigravity CLI")
	pumpUntil(5*time.Second, func() bool {
		return tt.HasText("Install Antigravity") && !tt.HasText("v1.5.12 · Ready")
	})
	if _, err := os.Stat(agyBin); !os.IsNotExist(err) {
		t.Fatalf("expected Antigravity executable to be removed, err=%v", err)
	}
	a.settings.NavigateSubpage("")
	drain()
	tt.Frame()

	// 6. Switch to zh-Hans -> verify live localization across both Agents and Plugins & Tools sections.
	a.setLanguage("zh-Hans")
	drain()
	tt.Frame()
	for _, want := range []string{
		"代理与账号", "Claude Code", "Pi", "OpenCode", "Grok CLI", "安装 Claude Code", "安装 OpenCode",
		"v0.52.0 · 就绪", "v0.2.1 · 就绪",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing zh-Hans Agents text %q", want)
		}
	}
	click(t, tt, "插件与工具")
	drain()
	tt.Frame()
	for _, want := range []string{"命令行与终端", "Kong CLI", "移除"} {
		if !tt.HasText(want) {
			t.Fatalf("missing zh-Hans Plugins & Tools text %q", want)
		}
	}
	click(t, tt, "编码代理")
	drain()
	tt.Frame()

	// 7. Verify external CLI active phase status copy names the target CLI (never bleeds "Codex CLI") and respects Motion Off.
	a.motion = int(kit.MotionOff)
	a.gwMgr().ApplyExternalCLIBinaryState(agentproto.ProviderBinaryState{
		Driver:    agentproto.EngineClaude,
		Installed: true,
		Source:    agentproto.BinarySourceNative,
		Phase:     agentproto.BinaryPhaseUpdating,
	})
	tt.Frame()
	if !tt.HasText("正在安装或更新 Claude Code…") {
		t.Fatal("missing zh-Hans Claude Code updating status summary")
	}
	if tt.HasText("正在更新 Codex CLI…") {
		t.Fatal("external CLI updating status unexpectedly bled Codex CLI copy")
	}
	a.setLanguage("en")
	tt.Frame()
	if !tt.HasText("Updating Claude Code…") || tt.HasText("Updating Codex CLI…") {
		t.Fatal("unexpected English Claude Code updating status summary")
	}

	// 8. When all optional CLIs are installed, none stay hidden and the optional CLI toggle disappears.
	for _, extra := range []struct {
		driver string
		ver    string
	}{
		{agentproto.EngineOpenCode, "2.1.0"},
		{agentproto.EngineCursor, "2026.07.09"},
		{agentproto.EngineKimi, "0.9.1"},
	} {
		a.gwMgr().ApplyExternalCLIBinaryState(agentproto.ProviderBinaryState{
			Driver:           extra.driver,
			Installed:        true,
			Source:           agentproto.BinarySourceNative,
			InstalledVersion: extra.ver,
			Compatibility:    "supported",
			Phase:            agentproto.BinaryPhaseIdle,
		})
	}
	tt.Frame()
	if !tt.HasText("OpenCode") || !tt.HasText("Cursor CLI") || !tt.HasText("Kimi CLI") || tt.HasText("Hide uninstalled optional CLIs") || tt.HasText("Show more CLIs") {
		t.Fatal("expected optional CLI toggle to disappear when all optional CLIs are installed")
	}
}

func TestKongCLIErrorLocalizationAndAPIErrorStripping(t *testing.T) {
	if got := gateway.APIErrorMessage(kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "Custom detail")); got != "Custom detail" {
		t.Fatalf("expected gateway.APIErrorMessage to strip code/status prefix, got %q", got)
	}

	homeDir, err := os.UserHomeDir()
	if err != nil || homeDir == "" {
		homeDir = "/Users/example"
	}
	stOccupied := agentproto.KongCLICommandState{
		Supported:    true,
		LauncherPath: filepath.Join(homeDir, "Library", "Application Support", "Kong", "bin", "kong"),
		ErrorKind:    "cli_install_occupied",
		ErrorPath:    filepath.Join(homeDir, ".local", "bin", "kong"),
	}
	zhMsg := kit.KongCLIErrorMessage(locales.In("zh-Hans"), stOccupied, "")
	if zhMsg == "" || bytes.Contains([]byte(zhMsg), []byte("bad_request")) || !bytes.Contains([]byte(zhMsg), []byte("~/.local/bin/kong")) || !bytes.Contains([]byte(zhMsg), []byte("已存在其他 kong 文件")) {
		t.Fatalf("unexpected zh-Hans occupied message: %q", zhMsg)
	}
	enMsg := kit.KongCLIErrorMessage(locales.In("en"), stOccupied, "")
	if enMsg == "" || bytes.Contains([]byte(enMsg), []byte("bad_request")) || !bytes.Contains([]byte(enMsg), []byte("~/.local/bin/kong")) || !bytes.Contains([]byte(enMsg), []byte("Another kong file already exists")) {
		t.Fatalf("unexpected en occupied message: %q", enMsg)
	}

	stNotWritable := agentproto.KongCLICommandState{
		Supported:    true,
		LauncherPath: filepath.Join(homeDir, "Library", "Application Support", "Kong", "bin", "kong"),
		ErrorKind:    "cli_install_not_writable",
		ErrorPath:    filepath.Join(homeDir, ".local", "bin"),
	}
	zhRO := kit.KongCLIErrorMessage(locales.In("zh-Hans"), stNotWritable, "")
	if !bytes.Contains([]byte(zhRO), []byte("无法写入目录")) || !bytes.Contains([]byte(zhRO), []byte("~/.local/bin")) {
		t.Fatalf("unexpected zh-Hans not-writable message: %q", zhRO)
	}

	// Verify UI renders localized Kong CLI error and switches live between zh-Hans and en.
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.gwMgr().ApplyKongCLIState(stOccupied)
	tt := testpreview.NewTester(t, a.settingsView, 960, 860)
	click(t, tt, "插件与工具")
	tt.Frame()
	if !tt.HasText(zhMsg) {
		t.Fatalf("expected zh-Hans Kong CLI error %q in settings UI, texts=%v", zhMsg, tt.Texts())
	}
	a.setLanguage("en")
	tt.Frame()
	if !tt.HasText(enMsg) {
		t.Fatalf("expected en Kong CLI error %q after live language switch, texts=%v", enMsg, tt.Texts())
	}
}

func (a *app) clearExternalEngineModelsCacheForServer(serverID string) {
	sid := normalizeServerID(serverID)
	prefix := sid + "::"
	a.gwMgr().EnsureExtCLIMaps()
	for k := range a.chatCtrl().State.BinExtB.ExtModelsLoaded {
		if strings.HasPrefix(k, prefix) {
			delete(a.chatCtrl().State.BinExtB.ExtModelsLoaded, k)
		}
	}
	for k := range a.chatCtrl().State.BinExtB.ExtModelsFailedAt {
		if strings.HasPrefix(k, prefix) {
			delete(a.chatCtrl().State.BinExtB.ExtModelsFailedAt, k)
		}
	}
}
