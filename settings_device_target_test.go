package main

import (
	"context"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/internal/kongd"
	"kong/internal/testpreview"
)

func saveSettingsRedesignPNG(t *testing.T, img image.Image, name string) {
	t.Helper()
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" || img == nil {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir KONG_RENDER_DIR: %v", err)
	}
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		t.Fatalf("create %s: %v", name, err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatalf("encode %s: %v", name, err)
	}
}

func TestSettingsTwoSectionSidebarAndDeviceSwitcher(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Motion = int(motionOff)
	a.motion = int(motionOff)
	a.server.connected = true
	a.server.status = kongd.ServerStatus{
		Running:     true,
		Version:     kongd.Version,
		APIRevision: kongd.APIRevision,
		Settings: kongd.ServerSettings{
			LANEnabled:       true,
			P2PEnabled:       true,
			TailscaleEnabled: true,
			TailscaleMode:    "auto",
			Hostname:         "local-mac",
			Serve:            true,
			RestrictAccount:  true,
		},
	}
	a.server.draft = a.server.status.Settings
	a.server.draftReady = true

	// Seed two connected remote hosts in the hub.
	a.hub.mu.Lock()
	a.hub.hosts = []kongd.HostRecord{
		{ID: "mac-studio", Label: "Mac Studio", Endpoints: []string{"https://192.168.1.50:8421"}},
		{ID: "macbook-air", Label: "MacBook Air", Endpoints: []string{"p2p://endpoint-air"}},
	}
	a.hub.conns["mac-studio"] = &serverConnState{
		record:        a.hub.hosts[0],
		connected:     true,
		transportKind: "lan",
		status: kongd.ServerStatus{
			Running: true,
			Version: kongd.Version,
		},
	}
	a.hub.conns["macbook-air"] = &serverConnState{
		record:        a.hub.hosts[1],
		connected:     true,
		transportKind: "p2p",
		status: kongd.ServerStatus{
			Running: true,
			Version: kongd.Version,
		},
	}
	a.hub.mu.Unlock()

	// Seed remote device settings snapshot for Mac Studio.
	studioSt := a.remoteDeviceSettings("mac-studio")
	studioSt.statusLoaded = true
	studioSt.draftReady = true
	studioSt.status = kongd.ServerStatus{
		Running: true,
		Version: kongd.Version,
		Settings: kongd.ServerSettings{
			LANEnabled:       true,
			P2PEnabled:       true,
			TailscaleEnabled: false,
			TailscaleMode:    "off",
			Hostname:         "mac-studio",
		},
		Network: kongd.NetworkStatus{
			LANAddresses: []string{"https://192.168.1.50:8421"},
		},
	}
	studioSt.draft = studioSt.status.Settings
	studioSt.remoteHostLoaded = true
	studioSt.remoteHost = kongd.RemoteHostStatus{
		ScreenRecording:       kongd.RemoteHostPermissionGranted,
		Accessibility:         kongd.RemoteHostPermissionDenied,
		KeepAwake:             true,
		AutoUnlockEnabled:     true,
		AutoUnlockPasswordSet: true,
	}
	studioSt.codexBinaryLoaded = true
	studioSt.codexBinary = agentsvc.CodexBinaryState{
		Driver:           agentsvc.EngineCodex,
		Installed:        true,
		InstalledVersion: "0.99.0-studio",
		Phase:            agentsvc.BinaryPhaseIdle,
	}
	studioSt.profilesLoaded = true
	studioSt.profiles = []agentsvc.ExecutionProfile{
		{
			ID:                 agentsvc.ProfileSlotPlanner,
			ProviderInstanceID: "claude:default",
			Driver:             agentsvc.DriverClaude,
			Model:              "claude-opus-4-6",
			Effort:             "high",
		},
	}

	tt := testpreview.NewTester(t, a.settingsView, 920, 640)
	tt.Frame()

	// Verify unified top device switcher lists concrete devices only (no "All Connected Devices" item).
	targets := a.settingsDeviceTargets(a.msg())
	if len(targets) != 3 {
		t.Fatalf("expected 3 concrete device targets (local + 2 remotes), got %d: %+v", len(targets), targets)
	}
	if tt.HasText("All Connected Devices") {
		t.Fatalf("unexpected All Connected Devices entry in %v", tt.Texts())
	}
	for _, want := range []string{"This Mac", "Devices & Network", "General", "Appearance & Themes", "Integrations", "Terminal", "Shortcuts", "Notifications", "Archive", "Advanced & Developer"} {
		if !tt.HasText(want) {
			t.Fatalf("missing initial sidebar text %q in %v", want, tt.Texts())
		}
	}
	saveSettingsRedesignPNG(t, tt.Image(), "settings-redesign-local-en.png")

	// Switch target device to Mac Studio via the top device switcher.
	studioPrefs := defaultPreferences()
	studioPrefs.Interface.Scheme = 2
	studioPrefs.Terminal.FontSize = 18
	studioSt.prefsLoaded = true
	studioSt.prefs = studioPrefs

	a.selectSettingsTargetDevice("mac-studio")
	tt.Frame()
	for _, want := range []string{
		"Mac Studio · Kong Server",
		"Back to This Mac",
		"Requires operating on Mac Studio directly",
		"Starting and stopping Kong Server must be done on Mac Studio directly.",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing Mac Studio remote view text %q in %v", want, tt.Texts())
		}
	}
	saveSettingsRedesignPNG(t, tt.Image(), "settings-redesign-remote-studio-en.png")

	// Switch to Appearance & Themes while targeting Mac Studio -> edits Mac Studio's prefs only, NOT local!
	a.prefs.Interface.Scheme = 1 // local is Light
	a.settings.navigate(settingsCategoryIndex("appearance"))
	tt.Frame()
	saveSettingsRedesignPNG(t, tt.Image(), "settings-redesign-remote-appearance-en.png")
	click(t, tt, "Light")
	tt.Frame()
	if studioSt.prefs.Interface.Scheme != 1 {
		t.Fatalf("expected Mac Studio scheme to update to Light (1), got %d", studioSt.prefs.Interface.Scheme)
	}
	if a.prefs.Interface.Scheme != 1 {
		t.Fatalf("local scheme unexpectedly changed: %d", a.prefs.Interface.Scheme)
	}
	click(t, tt, "Dark")
	tt.Frame()
	if studioSt.prefs.Interface.Scheme != 2 {
		t.Fatalf("expected Mac Studio scheme to update to Dark (2), got %d", studioSt.prefs.Interface.Scheme)
	}
	if a.prefs.Interface.Scheme != 1 {
		t.Fatalf("editing Mac Studio Dark scheme must NOT mutate local Light scheme; got %d", a.prefs.Interface.Scheme)
	}

	// Navigate to Integrations while targeting Mac Studio -> shows Mac Studio's Codex version.
	a.settings.navigate(settingsCategoryIndex("integrations"))
	tt.Frame()
	if !tt.HasText("0.99.0-studio") {
		t.Fatalf("expected Mac Studio Codex version in Integrations, got %v", tt.Texts())
	}

	// Chinese locale verification while targeting Mac Studio (all 11 categories under unified top switcher).
	a.settings.navigate(settingsCategoryIndex("devices"))
	a.prefs.Interface.Language = "zh-Hans"
	tt.Frame()
	if tt.HasText("全部已连接设备") {
		t.Fatalf("unexpected 全部已连接设备 in %v", tt.Texts())
	}
	for _, want := range []string{"Mac Studio", "设备与网络", "通用", "外观与主题", "工作区与排版", "终端", "快捷键", "通知", "归档", "高级与开发者", "返回本机"} {
		if !tt.HasText(want) {
			t.Fatalf("missing zh-Hans text %q in %v", want, tt.Texts())
		}
	}
	saveSettingsRedesignPNG(t, tt.Image(), "settings-redesign-remote-zh.png")
}

func TestRemoteDisconnectRiskGuard(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.hub.mu.Lock()
	a.hub.hosts = []kongd.HostRecord{
		{ID: "mac-studio", Label: "Mac Studio", Endpoints: []string{"https://192.168.1.50:8421"}},
	}
	a.hub.conns["mac-studio"] = &serverConnState{
		record:        a.hub.hosts[0],
		connected:     true,
		transportKind: "lan",
	}
	a.hub.mu.Unlock()

	st := a.remoteDeviceSettings("mac-studio")
	st.statusLoaded = true
	st.draftReady = true
	st.status.Settings = kongd.ServerSettings{
		LANEnabled: true,
		P2PEnabled: true,
		Hostname:   "mac-studio",
	}
	st.draft = st.status.Settings

	// Turning off LAN while connected over LAN must trigger the disconnect-risk confirmation guard.
	next := st.draft
	next.LANEnabled = false
	a.applyRemoteServerSettings("mac-studio", next, false)
	if !a.server.confirmOpen {
		t.Fatal("expected disconnect-risk confirmation dialog when disabling active LAN transport")
	}
	if !strings.Contains(a.server.confirmTitle, "Mac Studio") {
		t.Fatalf("unexpected confirmTitle: %q", a.server.confirmTitle)
	}
	if !st.draft.LANEnabled {
		t.Fatal("draft should revert to current server setting until user confirms")
	}

	// Turning off P2P while connected over LAN is safe (no disconnect guard).
	a.server.confirmOpen = false
	risky, _ := a.remoteSettingDisconnectRisk("mac-studio", st.status.Settings, kongd.ServerSettings{
		LANEnabled: true,
		P2PEnabled: false,
		Hostname:   "mac-studio",
	})
	if risky {
		t.Fatal("disabling unused P2P while connected over LAN should not trigger disconnect guard")
	}
}

func TestRemoteDeviceConfigAndGlobalSyncEndToEnd(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))

	startIsolated := func(name string, extraTCP bool) (*kongd.Server, *kongd.Client, string) {
		t.Helper()
		dir := t.TempDir()
		seedDeviceSettings(t, dir, kongd.ServerSettings{
			LANEnabled:       false,
			P2PEnabled:       false,
			TailscaleEnabled: false,
			TailscaleMode:    "off",
			Serve:            false,
			RestrictAccount:  true,
			Hostname:         name,
			ControlURL:       "https://controlplane.tailscale.com",
		})
		cfg := kongd.Config{StateDir: dir}
		if extraTCP {
			cfg.ExtraListeners = []string{"tcp://127.0.0.1:0"}
		}
		srv, err := kongd.NewServer(cfg, log.New(io.Discard, "", 0))
		if err != nil {
			t.Fatalf("NewServer(%s): %v", name, err)
		}
		runCtx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- srv.Run(runCtx) }()

		connectCtx, connectCancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer connectCancel()
		var cli *kongd.Client
		for i := 0; i < 60; i++ {
			c, _, cErr := kongd.Connect(connectCtx, kongd.ClientOptions{Config: kongd.Config{StateDir: dir}})
			if cErr == nil {
				cli = c
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		if cli == nil {
			cancel()
			<-done
			t.Fatalf("failed to connect to %s", name)
		}
		t.Cleanup(func() {
			cli.Close(context.Background())
			cancel()
			<-done
		})
		return srv, cli, dir
	}

	_, cliA, _ := startIsolated("device-a", false)
	_, localCliB, _ := startIsolated("device-b", true)

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	// Mint a paired bearer token on deviceB and connect over TCP as an interconnected peer!
	tokB, _, err := localCliB.MintPairedClient(ctx, "Device A")
	if err != nil {
		t.Fatalf("MintPairedClient on deviceB: %v", err)
	}
	stB, err := localCliB.GetStatus(ctx)
	if err != nil {
		t.Fatalf("GetStatus deviceB: %v", err)
	}
	var tcpEP string
	for _, ln := range stB.Listeners {
		if strings.HasPrefix(ln.Endpoint, "tcp://") {
			tcpEP = ln.Endpoint
			break
		}
	}
	if tcpEP == "" {
		t.Fatal("deviceB missing tcp listener")
	}
	remoteCliB, err := kongd.ConnectControl(ctx, kongd.ClientOptions{
		Config:      kongd.Config{StateDir: t.TempDir()},
		Endpoint:    tcpEP,
		BearerToken: tokB,
	})
	if err != nil {
		t.Fatalf("ConnectControl remote deviceB: %v", err)
	}
	defer remoteCliB.Close(context.Background())

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.server.connected = true
	a.server.client = cliA
	stA, err := cliA.GetStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	a.server.status = stA
	a.server.draft = stA.Settings
	a.server.draftReady = true

	a.hub.mu.Lock()
	a.hub.hosts = []kongd.HostRecord{{ID: "device-b", Label: "Device B", Endpoints: []string{tcpEP}}}
	a.hub.conns["device-b"] = &serverConnState{
		record:        a.hub.hosts[0],
		client:        remoteCliB,
		connected:     true,
		transportKind: "tcp",
	}
	a.hub.mu.Unlock()

	// 1. Target device-b only: configure archive policy remotely -> device-b updates, device-a stays default.
	a.selectSettingsTargetDevice("device-b")
	a.configureArchivePolicyForTargets(agentsvc.AutoArchiveSettled30d)
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		var polB agentsvc.ArchivePolicyConfig
		if _, err := localCliB.Call(ctx, "agent.archive_policy.status", nil, &polB); err == nil && polB.SettledAfter == agentsvc.AutoArchiveSettled30d {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	var polA, polB agentsvc.ArchivePolicyConfig
	if _, err := cliA.Call(ctx, "agent.archive_policy.status", nil, &polA); err != nil {
		t.Fatal(err)
	}
	if _, err := localCliB.Call(ctx, "agent.archive_policy.status", nil, &polB); err != nil {
		t.Fatal(err)
	}
	if polB.SettledAfter != agentsvc.AutoArchiveSettled30d {
		t.Fatalf("deviceB archive policy = %q, want %q", polB.SettledAfter, agentsvc.AutoArchiveSettled30d)
	}
	if polA.SettledAfter == agentsvc.AutoArchiveSettled30d {
		t.Fatalf("deviceA archive policy should remain untouched, got %q", polA.SettledAfter)
	}

	// 2. While targeting device-b: enable Experimental Prompt Suggestions & update ServerSettings -> device-b updates, device-a stays untouched!
	a.configureExperimentalPromptSuggestionsForTargets(true)
	nextB := stB.Settings
	nextB.IrohDisablePublicDiscovery = true
	a.applyRemoteServerSettings("device-b", nextB, true)

	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var eB agentsvc.ExperimentalState
		_, err1 := localCliB.Call(ctx, "agent.experimental.status", nil, &eB)
		sB, err2 := localCliB.GetStatus(ctx)
		if err1 == nil && err2 == nil && eB.Config.PromptSuggestions && sB.Settings.IrohDisablePublicDiscovery {
			break
		}
		time.Sleep(35 * time.Millisecond)
	}
	var eA, eB agentsvc.ExperimentalState
	_, _ = cliA.Call(ctx, "agent.experimental.status", nil, &eA)
	_, _ = localCliB.Call(ctx, "agent.experimental.status", nil, &eB)
	if !eB.Config.PromptSuggestions || eA.Config.PromptSuggestions {
		t.Fatalf("remote experimental mismatch: A=%v B=%v (want A=false B=true)", eA.Config.PromptSuggestions, eB.Config.PromptSuggestions)
	}
	finalA, _ := cliA.GetStatus(ctx)
	finalB, _ := localCliB.GetStatus(ctx)
	if !finalB.Settings.IrohDisablePublicDiscovery || finalA.Settings.IrohDisablePublicDiscovery {
		t.Fatalf("remote server settings isolation mismatch: A=%v B=%v (want A=false B=true)",
			finalA.Settings.IrohDisablePublicDiscovery, finalB.Settings.IrohDisablePublicDiscovery)
	}

	// 3. Full Preferences edit targeting device-b (General/Appearance/Workspace/Terminal/Shortcuts/Notifications):
	// editing device-b pushes device.preferences.set to device-b only without mutating device-a!
	a.prefs.Interface.Scheme = 1
	target, targetPrefs := a.targetSettingsPrefs()
	if target != "device-b" {
		t.Fatalf("targetSettingsPrefs target = %q, want device-b", target)
	}
	targetPrefs.Interface.Scheme = 2
	targetPrefs.Terminal.FontSize = 17
	targetPrefs.Notifications.Position = 2
	a.commitSettingsPrefsForTarget(target)
	if a.prefs.Interface.Scheme != 1 {
		t.Fatalf("editing device-b must not mutate local device-a scheme, got %d", a.prefs.Interface.Scheme)
	}

	deadline = time.Now().Add(5 * time.Second)
	var docB kongd.DevicePreferencesDocument
	for time.Now().Before(deadline) {
		if _, err := localCliB.Call(ctx, "device.preferences.get", nil, &docB); err == nil && len(docB.Preferences) > 0 {
			var pB Preferences
			if json.Unmarshal(docB.Preferences, &pB) == nil && pB.Interface.Scheme == 2 && pB.Terminal.FontSize == 17 && pB.Notifications.Position == 2 {
				break
			}
		}
		time.Sleep(35 * time.Millisecond)
	}
	var prefsB Preferences
	if err := json.Unmarshal(docB.Preferences, &prefsB); err != nil {
		t.Fatalf("decode deviceB mirrored preferences: %v", err)
	}
	if prefsB.Interface.Scheme != 2 || prefsB.Terminal.FontSize != 17 || prefsB.Notifications.Position != 2 {
		t.Fatalf("remote preferences did not reach deviceB: scheme=%d termFont=%v notifPos=%d",
			prefsB.Interface.Scheme, prefsB.Terminal.FontSize, prefsB.Notifications.Position)
	}

	// Verify live incoming push on device-b applies the remote edit while keeping
	// its own local OnboardingCompleted and Composer state intact.
	appB := newApp()
	appB.prefs.Interface.OnboardingCompleted = true
	appB.prefs.Composer.LastProjectID = "proj-b-only"
	appB.applyIncomingDevicePrefsDocument(docB)
	if appB.prefs.Interface.Scheme != 2 || appB.prefs.Terminal.FontSize != 17 || appB.prefs.Notifications.Position != 2 {
		t.Fatalf("appB did not live-apply incoming preferences: %+v", appB.prefs.Interface)
	}
	if !appB.prefs.Interface.OnboardingCompleted || appB.prefs.Composer.LastProjectID != "proj-b-only" {
		t.Fatalf("appB local transient fields were overwritten: onboarding=%v lastProj=%q",
			appB.prefs.Interface.OnboardingCompleted, appB.prefs.Composer.LastProjectID)
	}
}

func TestMobileSettingsAllowsIntegrationsForConnectedMac(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))

	a := newApp()
	mobile := false
	a.platformDesktopOverride = &mobile
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Motion = int(motionOff)
	a.motion = int(motionOff)

	if !a.isSettingsCategoryAvailable(settingsCategories[settingsCategoryIndex("integrations")]) {
		t.Fatal("Integrations must be available on mobile for configuring connected remote Macs")
	}
	if a.isSettingsCategoryAvailable(settingsCategories[settingsCategoryIndex("shortcuts")]) {
		t.Fatal("Shortcuts should remain desktop-only on mobile")
	}

	// Open mobile in-window settings; verify unified top device switcher and tap Integrations.
	a.settings.inWindowOpen = true
	tt := testpreview.NewTester(t, func(c *ui.Context) {
		_, p, _ := a.applyTheme(c)
		a.renderInWindowSettings(c, p)
	}, 393, 852)
	tt.Frame()
	if !tt.HasText("Integrations") {
		t.Fatalf("missing Integrations in %v", tt.Texts())
	}
	if tt.HasText("This Device") {
		t.Fatalf("expected single-device top switcher to stay hidden when no remote Mac is paired, got %v", tt.Texts())
	}
	click(t, tt, "Integrations")
	tt.Frame()
	if !tt.HasText("Connect a Mac under Devices & Network to configure it here.") {
		t.Fatalf("expected mobile guidance text when no Mac connected, got %v", tt.Texts())
	}

	// Once a remote Mac is connected, mobile defaults to targeting it and shows its integrations!
	a.hub.mu.Lock()
	a.hub.hosts = []kongd.HostRecord{{ID: "office-mac", Label: "Office Mac", Endpoints: []string{"p2p://office"}}}
	a.hub.conns["office-mac"] = &serverConnState{
		record:        a.hub.hosts[0],
		connected:     true,
		transportKind: "p2p",
	}
	a.hub.mu.Unlock()
	officeSt := a.remoteDeviceSettings("office-mac")
	officeSt.codexBinaryLoaded = true
	officeSt.codexBinary = agentsvc.CodexBinaryState{
		Driver:           agentsvc.EngineCodex,
		Installed:        true,
		InstalledVersion: "0.98.0-office",
		Phase:            agentsvc.BinaryPhaseIdle,
	}
	tt.Frame()
	if got := a.effectiveSettingsTarget(); got != "office-mac" {
		t.Fatalf("mobile effectiveSettingsTarget = %q, want office-mac", got)
	}
	if !tt.HasText("0.98.0-office") {
		t.Fatalf("expected Office Mac Codex version on mobile Integrations, got %v", tt.Texts())
	}
}
