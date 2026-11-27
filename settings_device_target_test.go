package main

import (
	"context"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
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
	a.server.prefsSync.draft = a.server.status.Settings
	a.server.prefsSync.draftReady = true

	// Seed two connected remote hosts in the hub.
	a.gw.mu.Lock()
	a.gw.hosts = []kongd.HostRecord{
		{ID: "mac-studio", Label: "Mac Studio", Endpoints: []string{"https://192.168.1.50:8421"}},
		{ID: "macbook-air", Label: "MacBook Air", Endpoints: []string{"p2p://endpoint-air"}},
	}
	a.gw.nodes["mac-studio"] = &meshNodeState{serverConnState: serverConnState{
		record:        a.gw.hosts[0],
		connected:     true,
		transportKind: "lan",
		status: kongd.ServerStatus{
			Running: true,
			Version: kongd.Version,
		},
	}}
	a.gw.nodes["macbook-air"] = &meshNodeState{serverConnState: serverConnState{
		record:        a.gw.hosts[1],
		connected:     true,
		transportKind: "p2p",
		status: kongd.ServerStatus{
			Running: true,
			Version: kongd.Version,
		},
	}}
	a.gw.mu.Unlock()

	// Seed remote device settings snapshot for Mac Studio.
	studioSt := a.remoteDeviceSettings("mac-studio")
	studioSt.srvConn.statusLoaded = true
	studioSt.formState.draftReady = true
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
	studioSt.formState.draft = studioSt.status.Settings
	studioSt.srvConn.remoteHostLoaded = true
	studioSt.remoteHost = kongd.RemoteHostStatus{
		ScreenRecording:       kongd.RemoteHostPermissionGranted,
		Accessibility:         kongd.RemoteHostPermissionDenied,
		KeepAwake:             true,
		AutoUnlockEnabled:     true,
		AutoUnlockPasswordSet: true,
	}
	studioSt.codexAgyBins.codexBinaryLoaded = true
	studioSt.codexAgyBins.codexBinary = agentsvc.CodexBinaryState{
		Driver:           agentsvc.EngineCodex,
		Installed:        true,
		InstalledVersion: "0.99.0-studio",
		Phase:            agentsvc.BinaryPhaseIdle,
	}
	studioSt.extCatalogState.profilesLoaded = true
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

	// Verify node device switcher lists concrete devices only (no "All Connected Devices" item, no "(local)" suffix).
	targets := a.settingsDeviceTargets(a.msg())
	if len(targets) != 3 {
		t.Fatalf("expected 3 concrete device targets (local + 2 remotes), got %d: %+v", len(targets), targets)
	}
	if targets[0].Label != "local-mac" {
		t.Fatalf("expected local target label %q, got %q", "local-mac", targets[0].Label)
	}
	if !strings.Contains(targets[0].Subtitle, "This device") {
		t.Fatalf("expected local target subtitle to indicate This device, got %q", targets[0].Subtitle)
	}
	if tt.HasText("All Connected Devices") {
		t.Fatalf("unexpected All Connected Devices entry in %v", tt.Texts())
	}
	// General is a global MeshProfile page, so the node switcher pill must not appear in the sidebar or header.
	if tt.HasText("local-mac") || tt.HasText("local-mac(local)") {
		t.Fatalf("did not expect node switcher label on global General page, got %v", tt.Texts())
	}
	for _, want := range []string{"General", "Appearance", "Agents", "Sessions", "Scheduled tasks", "Plugins & Tools", "Devices & Network", "System & Creation"} {
		if !tt.HasText(want) {
			t.Fatalf("missing initial sidebar text %q in %v", want, tt.Texts())
		}
	}
	saveSettingsRedesignPNG(t, tt.Image(), "settings-redesign-local-en.png")

	// Navigate to a node-scoped page (Devices & Network): the header pill now shows the active local node.
	a.settings.navigate(settingsCategoryIndex("devices"))
	tt.Frame()
	if !tt.HasText("local-mac") {
		t.Fatalf("expected local-mac header target pill on node-scoped Devices & Network page, got %v", tt.Texts())
	}

	// Switch target device to Mac Studio via the header device switcher.
	a.selectSettingsTargetDevice("mac-studio")
	a.settings.navigate(settingsCategoryIndex("devices"))
	tt.Frame()
	for _, want := range []string{
		"Mac Studio · Kong Server",
		"Starting and stopping Kong Server must be done on Mac Studio directly.",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing Mac Studio remote view text %q in %v", want, tt.Texts())
		}
	}
	for _, unwanted := range []string{"Back to This Mac", "Active Ingress Gateway"} {
		if tt.HasText(unwanted) {
			t.Fatalf("did not expect redundant %q on Devices & Network main page, got %v", unwanted, tt.Texts())
		}
	}
	a.settings.navigateSubpage("shared_desktop")
	tt.Frame()
	if !tt.HasText("Requires operating on Mac Studio directly") {
		t.Fatalf("missing Mac Studio shared desktop text in %v", tt.Texts())
	}
	a.settings.navigate(settingsCategoryIndex("devices"))
	tt.Frame()
	saveSettingsRedesignPNG(t, tt.Image(), "settings-redesign-remote-studio-en.png")

	// Switch to Appearance while targeting Mac Studio -> Appearance is a personal
	// MeshProfile category (synced across all devices in the mesh, not per-device),
	// and keeps a clean header/body with no extra sync hint banner.
	a.prefs.Interface.Scheme = 1 // Light
	a.settings.navigate(settingsCategoryIndex("appearance"))
	tt.Frame()
	if tt.HasText("Synced across all devices in your mesh") {
		t.Fatalf("did not expect mesh-synced banner on Appearance personal category, got %v", tt.Texts())
	}
	saveSettingsRedesignPNG(t, tt.Image(), "settings-redesign-remote-appearance-en.png")
	click(t, tt, "Dark")
	tt.Frame()
	if a.prefs.Interface.Scheme != 2 {
		t.Fatalf("expected unified MeshProfile scheme to update to Dark (2), got %d", a.prefs.Interface.Scheme)
	}
	click(t, tt, "Light")
	tt.Frame()
	if a.prefs.Interface.Scheme != 1 {
		t.Fatalf("expected unified MeshProfile scheme to update back to Light (1), got %d", a.prefs.Interface.Scheme)
	}

	// Navigate to Coding Agents while targeting Mac Studio -> shows Mac Studio's Codex version.
	a.settings.navigate(settingsCategoryIndex("agents"))
	tt.Frame()
	if !tt.HasText("0.99.0-studio") {
		t.Fatalf("expected Mac Studio Codex version in Coding Agents, got %v", tt.Texts())
	}

	// Chinese locale verification while targeting Mac Studio (all 8 categories under unified top switcher).
	a.settings.navigate(settingsCategoryIndex("devices"))
	a.prefs.Interface.Language = "zh-Hans"
	tt.Frame()
	if tt.HasText("全部已连接设备") {
		t.Fatalf("unexpected 全部已连接设备 in %v", tt.Texts())
	}
	for _, want := range []string{"Mac Studio", "通用", "外观", "编码代理", "会话与工作区", "定时任务", "插件与工具", "设备与网络", "系统与创造"} {
		if !tt.HasText(want) {
			t.Fatalf("missing zh-Hans text %q in %v", want, tt.Texts())
		}
	}
	saveSettingsRedesignPNG(t, tt.Image(), "settings-redesign-remote-zh.png")
}

func TestRemoteDisconnectRiskGuard(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.gw.mu.Lock()
	a.gw.hosts = []kongd.HostRecord{
		{ID: "mac-studio", Label: "Mac Studio", Endpoints: []string{"https://192.168.1.50:8421"}},
	}
	a.gw.nodes["mac-studio"] = &meshNodeState{serverConnState: serverConnState{
		record:        a.gw.hosts[0],
		connected:     true,
		transportKind: "lan",
	}}
	a.gw.mu.Unlock()

	st := a.remoteDeviceSettings("mac-studio")
	st.srvConn.statusLoaded = true
	st.formState.draftReady = true
	st.status.Settings = kongd.ServerSettings{
		LANEnabled: true,
		P2PEnabled: true,
		Hostname:   "mac-studio",
	}
	st.formState.draft = st.status.Settings

	// Turning off LAN while connected over LAN must trigger the disconnect-risk confirmation guard.
	next := st.formState.draft
	next.LANEnabled = false
	a.applyRemoteServerSettings("mac-studio", next, false)
	if !a.server.confirmModal.confirmOpen {
		t.Fatal("expected disconnect-risk confirmation dialog when disabling active LAN transport")
	}
	if !strings.Contains(a.server.confirmModal.confirmTitle, "Mac Studio") {
		t.Fatalf("unexpected confirmTitle: %q", a.server.confirmModal.confirmTitle)
	}
	if !st.formState.draft.LANEnabled {
		t.Fatal("draft should revert to current server setting until user confirms")
	}

	// Turning off P2P while connected over LAN is safe (no disconnect guard).
	a.server.confirmModal.confirmOpen = false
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
	// Pair device-b into device-a's PeerHub so the stateless client talks ONLY to
	// single ingress gateway cliA and routes all device-b RPCs through A -> B mesh.
	putOut, err := cliA.PutHost(ctx, kongd.HostRecord{
		ID:        "host:device-b",
		HostID:    stB.HostID,
		Label:     "Device B",
		Endpoints: []string{tcpEP},
		Token:     tokB,
	})
	if err != nil {
		t.Fatalf("PutHost device-b on device-a: %v", err)
	}
	peerID := putOut.Host.ID
	peerDeadline := time.Now().Add(8 * time.Second)
	peerOnline := false
	for time.Now().Before(peerDeadline) {
		var list kongd.MeshNodesListOutput
		if _, err := cliA.Call(ctx, "mesh.nodes.list", struct{}{}, &list); err == nil {
			for _, n := range list.Nodes {
				if n.ID == peerID && n.Online {
					peerOnline = true
					break
				}
			}
			if peerOnline {
				break
			}
		}
		time.Sleep(40 * time.Millisecond)
	}
	if !peerOnline {
		t.Fatalf("timed out waiting for peer %q to come online in device-a PeerHub", peerID)
	}

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.server.connected = true
	a.server.client = cliA
	a.setActiveGateway(wrapKongdClient(cliA), localServerID, "Device A", "local", 0)
	stA, err := cliA.GetStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	a.server.status = stA
	a.server.prefsSync.draft = stA.Settings
	a.server.prefsSync.draftReady = true

	a.gw.mu.Lock()
	a.gw.hosts = []kongd.HostRecord{putOut.Host}
	a.gw.nodes[peerID] = &meshNodeState{
		Summary: kongd.MeshNodeSummary{ID: peerID, HostID: stB.HostID, Label: "Device B", Online: true},
		serverConnState: serverConnState{
			record:        putOut.Host,
			connected:     true,
			transportKind: "tcp",
		},
	}
	a.gw.mu.Unlock()

	// 1. While targeting device-b: update node-scoped ServerSettings -> device-b updates, device-a stays untouched!
	a.selectSettingsTargetDevice(peerID)
	nextB := stB.Settings
	nextB.IrohDisablePublicDiscovery = true
	a.applyRemoteServerSettings(peerID, nextB, true)

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		sB, err2 := localCliB.GetStatus(ctx)
		if err2 == nil && sB.Settings.IrohDisablePublicDiscovery {
			break
		}
		time.Sleep(35 * time.Millisecond)
	}
	finalA, _ := cliA.GetStatus(ctx)
	finalB, _ := localCliB.GetStatus(ctx)
	if !finalB.Settings.IrohDisablePublicDiscovery || finalA.Settings.IrohDisablePublicDiscovery {
		t.Fatalf("remote server settings isolation mismatch: A=%v B=%v (want A=false B=true)",
			finalA.Settings.IrohDisablePublicDiscovery, finalB.Settings.IrohDisablePublicDiscovery)
	}

	// 2. Personal preferences (including Archive & PromptSuggestions) live in MeshProfile (synced mesh-wide via config.mesh.set).
	a.persistSettings = true
	a.setActiveGateway(wrapKongdClient(cliA), localServerID, "Mac A", "local", 0)
	var initMP kongd.MeshProfile
	if _, err := cliA.Call(ctx, "config.mesh.get", struct{}{}, &initMP); err != nil {
		t.Fatalf("config.mesh.get on A: %v", err)
	}
	a.applyServerMeshProfileLive(initMP)
	a.prefs.Interface.Scheme = 2
	a.prefs.Terminal.FontSize = 17
	a.prefs.Notifications.Position = 2
	a.prefs.Archive.AutoArchiveSettledAfter = agentsvc.AutoArchiveSettled30d
	a.prefs.Developer.PromptSuggestions = true
	a.preferencesChanged()

	deadline = time.Now().Add(5 * time.Second)
	var mpA kongd.MeshProfile
	for time.Now().Before(deadline) {
		if _, err := cliA.Call(ctx, "config.mesh.get", struct{}{}, &mpA); err == nil &&
			mpA.Interface.Scheme == 2 && mpA.Terminal.FontSize == 17 && mpA.Notifications.Position == 2 &&
			mpA.Archive.AutoArchiveSettledAfter == agentsvc.AutoArchiveSettled30d && mpA.Developer.PromptSuggestions {
			break
		}
		time.Sleep(35 * time.Millisecond)
	}
	if mpA.Interface.Scheme != 2 || mpA.Terminal.FontSize != 17 || mpA.Notifications.Position != 2 ||
		mpA.Archive.AutoArchiveSettledAfter != agentsvc.AutoArchiveSettled30d || !mpA.Developer.PromptSuggestions {
		t.Fatalf("MeshProfile edit did not reach kongd: scheme=%d termFont=%v notifPos=%d archive=%q prompt=%v",
			mpA.Interface.Scheme, mpA.Terminal.FontSize, mpA.Notifications.Position,
			mpA.Archive.AutoArchiveSettledAfter, mpA.Developer.PromptSuggestions)
	}

	appB := newApp()
	appB.applyServerMeshProfileLive(mpA)
	if appB.prefs.Interface.Scheme != 2 || appB.prefs.Terminal.FontSize != 17 || appB.prefs.Notifications.Position != 2 ||
		appB.prefs.Archive.AutoArchiveSettledAfter != agentsvc.AutoArchiveSettled30d || !appB.prefs.Developer.PromptSuggestions {
		t.Fatalf("appB did not live-apply incoming MeshProfile: %+v", appB.prefs.Interface)
	}
}

func TestMobileSettingsAllowsIntegrationsForConnectedMac(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))

	a := newApp()
	mobile := false
	a.compactNavB.platformDesktopOverride = &mobile
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Motion = int(motionOff)
	a.motion = int(motionOff)

	// Open mobile in-window settings; verify unified top device switcher and tap Coding Agents.
	a.settings.inWindowOpen = true
	tt := testpreview.NewTester(t, func(c *ui.Context) {
		_, p, _ := a.applyTheme(c)
		a.renderInWindowSettings(c, p)
	}, 393, 852)
	tt.Frame()
	if !tt.HasText("Agents") {
		t.Fatalf("missing Agents in %v", tt.Texts())
	}
	if tt.HasText("This Device") || tt.HasText(a.localSettingsTargetLabel(a.msg())) {
		t.Fatalf("expected single-device top switcher to stay hidden when no remote Mac is paired, got %v", tt.Texts())
	}
	click(t, tt, "Agents")
	tt.Frame()
	if !tt.HasText("Connect a Mac under Devices & Network to configure it here.") {
		t.Fatalf("expected mobile guidance text when no Mac connected, got %v", tt.Texts())
	}

	// Once a remote Mac is connected, mobile defaults to targeting it and shows its integrations!
	a.gw.mu.Lock()
	a.gw.hosts = []kongd.HostRecord{{ID: "office-mac", Label: "Office Mac", Endpoints: []string{"p2p://office"}}}
	a.gw.nodes["office-mac"] = &meshNodeState{serverConnState: serverConnState{
		record:        a.gw.hosts[0],
		connected:     true,
		transportKind: "p2p",
	}}
	a.gw.mu.Unlock()
	officeSt := a.remoteDeviceSettings("office-mac")
	officeSt.codexAgyBins.codexBinaryLoaded = true
	officeSt.codexAgyBins.codexBinary = agentsvc.CodexBinaryState{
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

func TestRemoteDeviceCodexSystemPathUpdateEndToEnd(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script mock")
	}
	target := testHostTargetTriple()
	if target == "" {
		t.Skip("unsupported target")
	}

	arc172, sha172 := buildUITestCodexArchive(t, "0.172.0", target)
	var feedSrv *httptest.Server
	feedSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/feed":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"version": "0.172.0",
				"assets": map[string]any{
					target: map[string]any{
						"version":       "0.172.0",
						"target":        target,
						"url":           feedSrv.URL + "/pkg-0.172.0.tar.gz",
						"sha256":        sha172,
						"archive_bytes": len(arc172),
					},
				},
			})
		case "/pkg-0.172.0.tar.gz":
			_, _ = w.Write(arc172)
		default:
			http.NotFound(w, r)
		}
	}))
	defer feedSrv.Close()

	pathDir := t.TempDir()
	pathCodex := filepath.Join(pathDir, "codex")
	mock0169 := "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo \"codex-cli 0.169.0\"; exit 0; fi\nif [ \"$1\" = \"app-server\" ] && [ \"$2\" = \"--help\" ]; then echo \"codex app-server\"; exit 0; fi\nexit 0\n"
	if err := os.WriteFile(pathCodex, []byte(mock0169), 0755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("KONG_SERVER_SOCK", "")
	t.Setenv("KONG_SERVER", "")
	t.Setenv("KONG_STATE_DIR", t.TempDir())
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_CODEX_PURE_PATH", "1")
	t.Setenv("KONG_CODEX_RELEASE_FEED_URL", feedSrv.URL+"/feed")
	t.Setenv("PATH", pathDir)

	remoteDir, err := os.MkdirTemp("/tmp", "kngrem-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(remoteDir) })
	seedDeviceSettings(t, remoteDir, kongd.ServerSettings{
		LANEnabled:       false,
		P2PEnabled:       false,
		TailscaleEnabled: false,
		TailscaleMode:    "off",
		Serve:            false,
		RestrictAccount:  true,
		Hostname:         "dev-remote",
		ControlURL:       "https://controlplane.tailscale.com",
	})
	srv, err := kongd.NewServer(kongd.Config{
		StateDir:       remoteDir,
		DisableMCPHTTP: true,
		ExtraListeners: []string{"tcp://127.0.0.1:0"},
	}, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("NewServer(dev-remote): %v", err)
	}
	runCtx, cancelSrv := context.WithCancel(context.Background())
	doneSrv := make(chan error, 1)
	go func() { doneSrv <- srv.Run(runCtx) }()

	connectCtx, cancelConnect := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancelConnect()
	var localRemoteCli *kongd.Client
	for range 60 {
		c, _, cErr := kongd.Connect(connectCtx, kongd.ClientOptions{Config: kongd.Config{StateDir: remoteDir}})
		if cErr == nil {
			localRemoteCli = c
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if localRemoteCli == nil {
		cancelSrv()
		<-doneSrv
		t.Fatal("failed to connect to isolated dev-remote kongd")
	}
	t.Cleanup(func() {
		localRemoteCli.Close(context.Background())
		cancelSrv()
		<-doneSrv
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tok, _, err := localRemoteCli.MintPairedClient(ctx, "Local Mac")
	if err != nil {
		t.Fatalf("MintPairedClient: %v", err)
	}
	stRemote, err := localRemoteCli.GetStatus(ctx)
	if err != nil {
		t.Fatalf("GetStatus: %v", err)
	}
	var tcpEP string
	for _, ln := range stRemote.Listeners {
		if strings.HasPrefix(ln.Endpoint, "tcp://") {
			tcpEP = ln.Endpoint
			break
		}
	}
	if tcpEP == "" {
		t.Fatal("dev-remote missing tcp listener")
	}

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Motion = int(motionOff)
	a.motion = int(motionOff)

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
	a.agent.binCodex.binaryDispatchMain = enqueue

	remoteCli, err := kongd.ConnectControl(ctx, kongd.ClientOptions{
		Config:      kongd.Config{StateDir: t.TempDir()},
		Endpoint:    tcpEP,
		BearerToken: tok,
		OnEvent: func(ev kongd.SequencedEvent) {
			e := ev
			enqueue(func() {
				a.handleMeshNodeEvent("dev-remote", e)
			})
		},
	})
	if err != nil {
		t.Fatalf("ConnectControl: %v", err)
	}
	defer remoteCli.Close(context.Background())

	a.gw.mu.Lock()
	a.gw.hosts = []kongd.HostRecord{{ID: "dev-remote", Label: "dev-remote", Endpoints: []string{tcpEP}}}
	a.gw.nodes["dev-remote"] = &meshNodeState{serverConnState: serverConnState{
		record:        a.gw.hosts[0],
		client:        remoteCli,
		gen:           1,
		connected:     true,
		transportKind: "tcp",
		status:        stRemote,
	}}
	a.gw.mu.Unlock()

	// Pre-populate unrelated remote sections so this test focuses on Codex CLI binary RPCs without concurrent unrelated refreshes.
	remSt := a.remoteDeviceSettings("dev-remote")
	remSt.extCatalogState.profilesLoaded = true
	remSt.extCatalogState.extLoaded = true
	remSt.codexAgyBins.agyBinaryLoaded = true
	remSt.codexAgyBins.agyBinary = agentsvc.CodexBinaryState{Driver: agentsvc.EngineAntigravity, Phase: agentsvc.BinaryPhaseIdle}
	remSt.extKongBins.extCLILoaded = true
	remSt.extKongBins.extCLIs = map[string]agentsvc.CodexBinaryState{
		agentsvc.EngineClaude: {Driver: agentsvc.EngineClaude, Phase: agentsvc.BinaryPhaseIdle},
	}
	a.applyCodexStatus("dev-remote", agentsvc.DaemonStatus{Models: []agentsvc.ModelOption{{ID: "gpt-5", DisplayName: "GPT-5"}}})
	a.applyClaudeStatus("dev-remote", agentsvc.ClaudeStatus{})
	a.applyAntigravityStatus("dev-remote", agentsvc.AntigravityStatus{})

	a.selectSettingsTargetDevice("dev-remote")
	a.settings.navigate(settingsCategoryIndex("agents"))

	tt := testpreview.NewTester(t, a.settingsView, 920, 640)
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
		r := a.remoteDeviceSettings("dev-remote")
		t.Fatalf("timed out waiting for remote Codex update UI (codexBinary=%+v, texts=%v)", r.codexAgyBins.codexBinary, tt.Texts())
	}

	// 1. Remote status loads as System PATH v0.169.0.
	pumpUntil(5*time.Second, func() bool {
		r := a.remoteDeviceSettings("dev-remote")
		return r.codexAgyBins.codexBinaryLoaded && tt.HasText("System PATH") && tt.HasText("v0.169.0 · Ready")
	})

	// 2. Drill into Codex detail subpage and click Check Updates -> displays Update to 0.172.0.
	click(t, tt, "Manage")
	tt.Frame()
	click(t, tt, "Check Updates")
	pumpUntil(5*time.Second, func() bool {
		return tt.HasText("Update to 0.172.0")
	})

	// 3. Click Update to 0.172.0 -> updates remote host to Kong Managed v0.172.0 via live WS events.
	click(t, tt, "Update to 0.172.0")
	pumpUntil(6*time.Second, func() bool {
		r := a.remoteDeviceSettings("dev-remote")
		return r.codexAgyBins.codexBinary.InstalledVersion == "0.172.0" &&
			r.codexAgyBins.codexBinary.Source == agentsvc.BinarySourceManaged &&
			!r.codexAgyBins.codexBinary.UpdateAvailable &&
			tt.HasText("v0.172.0 · Ready")
	})

	// 4. Verify stale RPC response does not overwrite a newer terminal state and RPC errors are surfaced.
	r := a.remoteDeviceSettings("dev-remote")
	if shouldApplyBinaryRPCState(
		agentsvc.CodexBinaryState{Driver: agentsvc.EngineCodex, OperationID: "op-1", Phase: agentsvc.BinaryPhaseSucceeded},
		agentsvc.CodexBinaryState{Driver: agentsvc.EngineCodex, OperationID: "op-1", Phase: agentsvc.BinaryPhaseDownloading},
	) {
		t.Fatal("stale active RPC response must not overwrite terminal state")
	}
	a.runTargetBinaryRPC(agentsvc.EngineCodex, "provider.binary.nonexistent_method", map[string]any{"driver": agentsvc.EngineCodex}, 5*time.Second)
	pumpUntil(5*time.Second, func() bool {
		return !r.codexAgyBins.codexBinaryBusy && r.codexAgyBins.codexBinary.ErrorKind != "" && r.codexAgyBins.codexBinary.ErrorDetail != ""
	})
}

func TestMobileSettingsIngressServerNoFakeLocalAndNoDuplicateGateway(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	a := newApp()
	mobile := false
	a.compactNavB.platformDesktopOverride = &mobile
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Motion = int(motionOff)
	a.motion = int(motionOff)

	// 1. Unpaired mobile has zero node targets (never a fake "此设备" / "This Device" server).
	if got := a.settingsDeviceTargets(a.msg()); len(got) != 0 {
		t.Fatalf("expected 0 targets on unpaired mobile, got %+v", got)
	}

	// 2. Connect mobile to ingress gateway "kong-dev" (display name "dev") via Tailscale,
	//    with peers "dev-remote" and "lab-pc-01" in BOTH bootstrapStore (icloud IDs) and hosts.list (peer IDs).
	store := newBootstrapGatewayStore(filepath.Join(t.TempDir(), "bootstrap_gateways.json"), nil)
	_ = store.Put(BootstrapGateway{ID: "icloud:hostid-dev", HostID: "hostid-dev", Label: "kong-dev", Endpoints: []string{"https://kong-dev.ts.net"}, Source: "icloud"})
	_ = store.Put(BootstrapGateway{ID: "icloud:hostid-remote", HostID: "hostid-remote", Label: "dev-remote", Endpoints: []string{"https://kong-dev-remote.ts.net"}, Source: "icloud"})
	_ = store.Put(BootstrapGateway{ID: "icloud:hostid-lab", HostID: "hostid-lab", Label: "lab-pc-01", Endpoints: []string{"p2p://node-lab"}, Source: "icloud"})
	// Putting a duplicate HostID with a different ID must merge instead of duplicating.
	_ = store.Put(BootstrapGateway{ID: "host-remote-dup", HostID: "hostid-remote", Label: "dev-remote", Endpoints: []string{"https://kong-dev-remote.ts.net"}, Source: "paired"})
	if got := len(store.List()); got != 3 {
		t.Fatalf("expected BootstrapGatewayStore to deduplicate by HostID to 3 entries, got %d: %+v", got, store.List())
	}

	gw := newFakeGateway("hostid-dev")
	a.setActiveGateway(gw, "icloud:hostid-dev", "kong-dev", "tailscale", 42)
	a.gw.mu.Lock()
	a.gw.bootstrapStore = store
	a.gw.mu.Unlock()
	a.server.connected = true
	a.server.status = kongd.ServerStatus{
		Running:   true,
		HostID:    "hostid-dev",
		HostLabel: "kong-dev",
		Version:   kongd.Version,
	}

	a.gw.mu.Lock()
	a.gw.hosts = []kongd.HostRecord{
		{ID: "peer-remote", HostID: "hostid-remote", Label: "dev-remote", Endpoints: []string{"https://kong-dev-remote.ts.net"}},
		{ID: "peer-lab", HostID: "hostid-lab", Label: "lab-pc-01", Endpoints: []string{"p2p://node-lab"}},
	}
	a.gw.nodes["peer-remote"] = &meshNodeState{serverConnState: serverConnState{record: a.gw.hosts[0], connected: true, transportKind: "tailscale", rttMs: 55}}
	a.gw.nodes["peer-lab"] = &meshNodeState{serverConnState: serverConnState{record: a.gw.hosts[1], connected: true, transportKind: "p2p", rttMs: 80}}
	a.gw.mu.Unlock()
	a.applyMeshNodesSnapshot([]kongd.MeshNodeSummary{
		{ID: "self", HostID: "hostid-dev", Label: "kong-dev", IsIngress: true, Online: true, Direct: true, ActiveRoute: "ingress"},
		{ID: "peer-remote", HostID: "hostid-remote", Label: "dev-remote", Online: true, Direct: true, ActiveRoute: "tailscale", RTTMs: 55, Endpoints: []string{"https://kong-dev-remote.ts.net"}},
		{ID: "peer-lab", HostID: "hostid-lab", Label: "lab-pc-01", Online: true, Direct: true, ActiveRoute: "p2p", RTTMs: 80, Endpoints: []string{"p2p://node-lab"}},
	})

	tx := a.msg()

	// Active gateway summary must strip "kong-" prefix so it matches switcher & node labels ("dev", not "kong-dev").
	_, gwLabel, _, _, gwConn := a.activeGatewaySummary()
	if !gwConn || gwLabel != "dev" {
		t.Fatalf("activeGatewaySummary() label=%q connected=%v, want \"dev\"/true", gwLabel, gwConn)
	}

	// Node switcher targets must list [dev, dev-remote, lab-pc-01] with NO "此设备" and NO "(local)".
	targets := a.settingsDeviceTargets(tx)
	if len(targets) != 3 {
		t.Fatalf("expected 3 mobile server targets, got %d: %+v", len(targets), targets)
	}
	wantLabels := []string{"dev", "dev-remote", "lab-pc-01"}
	for i, want := range wantLabels {
		if targets[i].Label != want {
			t.Fatalf("targets[%d].Label = %q, want %q (all=%+v)", i, targets[i].Label, want, targets)
		}
		if strings.Contains(targets[i].Label, "此设备") || strings.Contains(targets[i].Label, "(local)") {
			t.Fatalf("unexpected local/device label on mobile: %+v", targets[i])
		}
	}
	if targets[0].Subtitle != "Tailscale" {
		t.Fatalf("expected ingress target subtitle Tailscale, got %q", targets[0].Subtitle)
	}

	// Selecting ingress server "dev" (localServerID) must stick on mobile instead of bouncing to dev-remote.
	a.selectSettingsTargetDevice("peer-remote")
	if got := a.effectiveSettingsTarget(); got != "peer-remote" {
		t.Fatalf("effectiveSettingsTarget after selecting peer-remote = %q", got)
	}
	a.selectSettingsTargetDevice(localServerID)
	if got := a.effectiveSettingsTarget(); got != localServerID {
		t.Fatalf("effectiveSettingsTarget after selecting ingress dev = %q, want %q", got, localServerID)
	}

	// Ingress gateway switch candidates must deduplicate bootstrapStore + MeshNodes by HostID
	// into explicit server options only (dev + dev-remote + lab-pc-01 = 3 total, no Auto racing).
	opts := a.ingressGatewayCandidates(tx)
	if len(opts) != 3 {
		t.Fatalf("expected 3 deduplicated explicit ingress gateway options, got %d: %+v", len(opts), opts)
	}
	seenLabel := make(map[string]int)
	activeCount := 0
	for _, opt := range opts {
		seenLabel[opt.Label]++
		if seenLabel[opt.Label] > 1 {
			t.Fatalf("duplicate ingress gateway candidate %q in %+v", opt.Label, opts)
		}
		if opt.Active {
			activeCount++
			if opt.Label != "dev" || opt.Subtitle != "Tailscale" {
				t.Fatalf("unexpected active ingress option: %+v", opt)
			}
		}
		if opt.Label == "dev-remote" && opt.Subtitle != "Tailscale" {
			t.Fatalf("expected merged dev-remote option to retain Tailscale subtitle, got %+v", opt)
		}
		if opt.Label == "lab-pc-01" && opt.Subtitle != tx.RemoteTransportP2P() {
			t.Fatalf("expected merged lab-pc-01 option to retain P2P subtitle, got %+v", opt)
		}
	}
	if activeCount != 1 {
		t.Fatalf("expected exactly 1 active ingress option, got %d in %+v", activeCount, opts)
	}

	// Mobile Devices & Network view when targeting ingress "dev" must render "dev · Kong Server".
	a.settings.navigate(settingsCategoryIndex("devices"))
	tt := testpreview.NewTester(t, func(c *ui.Context) {
		p := uiColors(false)
		ui.Column(c).Fill().Background(p.Canvas).Padding(16).Children(func() {
			a.devicesSettings(c, p, ui.Hex("#ffffff"))
		})
	}, 393, 852)
	tt.Frame()
	if !tt.HasText("dev · Kong Server") {
		t.Fatalf("expected mobile Devices & Network for ingress target to show 'dev · Kong Server', got %v", tt.Texts())
	}
	if !tt.HasText("当前接入网关") {
		t.Fatalf("expected Active Ingress Gateway selector at top of mobile Devices & Network page, got %v", tt.Texts())
	}
	for _, txt := range tt.Texts() {
		if txt == "kong-dev" || strings.HasPrefix(txt, "kong-dev ") {
			t.Fatalf("did not expect raw 'kong-dev' label in mobile Devices & Network, got %v", tt.Texts())
		}
	}
}

func TestDesktopRendersServerMeshNodesDirectly(t *testing.T) {
	a := newApp()
	desktop := true
	a.compactNavB.platformDesktopOverride = &desktop
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Motion = int(motionOff)
	a.motion = int(motionOff)

	gw := newFakeGateway("hostid-remote")
	a.setActiveGateway(gw, localServerID, "dev-remote", "local", 0)
	a.server.connected = true
	a.acceptServerStatus(kongd.ServerStatus{
		Running:   true,
		HostID:    "hostid-remote",
		HostLabel: "kong-dev-remote",
		Version:   kongd.Version,
	})

	// Server delivers the authoritative MeshNodes list directly.
	a.applyMeshNodesSnapshot([]kongd.MeshNodeSummary{
		{ID: "self", HostID: "hostid-remote", Label: "kong-dev-remote", IsIngress: true, IsLocalMachine: true, Online: true, Direct: true, ActiveRoute: "ingress"},
		{ID: "host:peer-dev", HostID: "hostid-dev", Label: "kong-dev", Online: true, Direct: true, ActiveRoute: "tailscale", Endpoints: []string{"https://kong-dev.ts.net"}},
		{ID: "host:peer-lab", HostID: "hostid-lab", Label: "kong-lab-pc-01", Online: true, Direct: true, ActiveRoute: "lan", Endpoints: []string{"https://10.0.0.231:8421"}},
	})

	tx := a.msg()
	opts := a.ingressGatewayCandidates(tx)
	if len(opts) != 1 || !opts[0].IsLocal || !opts[0].Active || opts[0].Label != "dev-remote" {
		t.Fatalf("expected desktop ingressGatewayCandidates to stay fixed to local server, got %+v", opts)
	}

	targets := a.settingsDeviceTargets(tx)
	if len(targets) != 3 {
		t.Fatalf("expected 3 server-driven desktop device targets, got %d: %+v", len(targets), targets)
	}
	if !targets[0].IsLocal || targets[0].Label != "dev-remote" || !strings.Contains(targets[0].Subtitle, tx.SettingsRemoteThisDeviceBadge()) {
		t.Fatalf("unexpected targets[0]: %+v", targets[0])
	}
	if targets[1].Label != "dev" || targets[2].Label != "lab-pc-01" {
		t.Fatalf("unexpected remote targets: %+v", targets)
	}
}

func TestMobileSettingsHeaderNodePillPopoverBelowAndNoDuplicateBar(t *testing.T) {
	a := newApp()
	mobile := false
	a.compactNavB.platformDesktopOverride = &mobile
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Motion = int(motionOff)
	a.motion = int(motionOff)

	gw := newFakeGateway("hostid-dev")
	a.applyConnectedGateway(gw, kongd.BootstrapOutput{
		ServerStatus: kongd.ServerStatus{
			Running:   true,
			HostID:    "hostid-dev",
			HostLabel: "kong-dev",
			Version:   kongd.Version,
		},
		MeshNodes: []kongd.MeshNodeSummary{
			{ID: "self", HostID: "hostid-dev", Label: "kong-dev", IsIngress: true, Online: true, Direct: true, ActiveRoute: "ingress"},
			{ID: "peer-remote", HostID: "hostid-remote", Label: "dev-remote", Online: true, Direct: true, ActiveRoute: "p2p", RTTMs: 42, Endpoints: []string{"p2p://node-remote"}},
		},
	}, "icloud:hostid-dev", "kong-dev", "p2p", 42)
	if a.server.connecting {
		t.Fatalf("applyConnectedGateway must clear a.server.connecting")
	}

	a.settings.inWindowOpen = true
	a.settings.wasStacked = true
	a.settings.showCategories = false
	a.settings.navigate(settingsCategoryIndex("devices"))

	coarse := ui.Preferences{Pointer: ui.PointerCoarse}
	tt := ui.NewTesterWith(func(c *ui.Context) {
		a.updateViewportProfile(c)
		_, p, _ := a.applyTheme(c)
		a.renderInWindowSettings(c, p)
	}, 393, 852, ui.TesterOptions{Preferences: coarse, Dark: true})
	tt.SetScale(2)
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()
	tt.Frame()

	if tt.HasText("组网节点") {
		t.Fatalf("did not expect redundant mobile target bar label '组网节点', got %v", tt.Texts())
	}
	if tt.HasText("正在启动…") || tt.HasText("正在连接…") {
		t.Fatalf("did not expect connecting/starting text when gateway is already connected, got %v", tt.Texts())
	}
	pill, ok := tt.AccessByRole(ui.RoleButton, "目标设备: dev")
	if !ok {
		t.Fatalf("expected header node pill button '目标设备: dev', got texts=%v", tt.Texts())
	}
	if err := tt.Click("目标设备: dev"); err != nil {
		t.Fatalf("click header node pill: %v", err)
	}
	tt.Frame()
	tt.Frame()
	opt, ok := tt.AccessByRole(ui.RoleButton, "dev-remote")
	if !ok {
		t.Fatalf("expected popover option 'dev-remote' after clicking header pill, got %v", tt.Texts())
	}
	if opt.Bounds.Y < pill.Bounds.Y+pill.Bounds.H {
		t.Fatalf("expected node switcher popover option (Y=%.1f) to open BELOW pill (bottom=%.1f), not upward into Dynamic Island", opt.Bounds.Y, pill.Bounds.Y+pill.Bounds.H)
	}
	saveSettingsRedesignPNG(t, tt.Image(), "mobile-devices-header-popover-zh.png")
}

func TestRemoteNodeKongCLIVisibleAndInstallRoutesToRemote(t *testing.T) {
	a := newApp()
	desktop := true
	a.compactNavB.platformDesktopOverride = &desktop
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Motion = int(motionOff)
	a.motion = int(motionOff)

	var installedNode string
	var statusNode string
	var mu sync.Mutex
	fg := newFakeGateway("host:local-dev")
	remoteCaps := kongd.NodeCapabilities{OS: "darwin", Arch: "arm64", SupportsKongCLI: true}
	fg.SetBootstrap(kongd.BootstrapOutput{
		ServerStatus: kongd.ServerStatus{
			Running:      true,
			HostID:       "host:local-dev",
			HostLabel:    "kong-dev",
			Version:      kongd.Version,
			Capabilities: &remoteCaps,
		},
		MeshNodes: []kongd.MeshNodeSummary{
			{ID: "self", HostID: "host:local-dev", Label: "kong-dev", IsIngress: true, IsLocalMachine: true, Online: true, Direct: true, ActiveRoute: "ingress", Capabilities: &remoteCaps},
			{ID: "peer-remote", HostID: "host:dev-remote", Label: "dev-remote", Online: true, Direct: true, ActiveRoute: "tailscale", Capabilities: &remoteCaps},
		},
	})
	fg.HandleNode("peer-remote", "kong.cli.status", func(_ context.Context, nodeID string, _ json.RawMessage) (any, error) {
		mu.Lock()
		statusNode = nodeID
		mu.Unlock()
		return agentsvc.KongCLICommandState{Supported: true}, nil
	})
	fg.HandleNode("peer-remote", "kong.cli.install", func(_ context.Context, nodeID string, _ json.RawMessage) (any, error) {
		mu.Lock()
		installedNode = nodeID
		mu.Unlock()
		return agentsvc.KongCLICommandState{
			Supported:     true,
			InstalledPath: "/Users/dev/.local/bin/kong",
			OnPath:        true,
		}, nil
	})
	a.setTestGateway(fg)
	a.gw.mu.Lock()
	a.gw.hosts = []kongd.HostRecord{{ID: "peer-remote", HostID: "host:dev-remote", Label: "dev-remote", Endpoints: []string{"https://dev-remote.ts.net"}}}
	a.gw.nodes["peer-remote"].connected = true
	a.gw.nodes["peer-remote"].status = kongd.ServerStatus{Running: true, Capabilities: &remoteCaps}
	a.gw.mu.Unlock()

	a.selectSettingsTargetDevice("peer-remote")
	a.settings.navigate(settingsCategoryIndex("tools"))
	tt := testpreview.NewTester(t, a.settingsView, 920, 640)
	tt.Frame()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if tt.HasText("Kong CLI") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !tt.HasText("Kong CLI") {
		t.Fatalf("expected Kong CLI row when targeting remote node peer-remote in Tools settings, got %v", tt.Texts())
	}
	mu.Lock()
	gotStatusNode := statusNode
	mu.Unlock()
	if gotStatusNode != "peer-remote" {
		t.Fatalf("expected kong.cli.status routed to peer-remote, got %q", gotStatusNode)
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
		t.Fatalf("did not find Kong CLI Install button on remote node Tools page")
	}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		mu.Lock()
		done := installedNode == "peer-remote"
		mu.Unlock()
		if done && tt.HasText("PATH") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	mu.Lock()
	gotInstallNode := installedNode
	mu.Unlock()
	if gotInstallNode != "peer-remote" {
		t.Fatalf("expected kong.cli.install routed to peer-remote, got %q", gotInstallNode)
	}
}

func TestRemoteDeviceTailscaleSignInAuthKeyControlURLAndTags(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Motion = int(motionOff)
	a.motion = int(motionOff)
	a.agent.binCodex.binaryDispatchMain = func(fn func()) { fn() }

	remoteCaps := kongd.NodeCapabilities{OS: "windows", Arch: "amd64", SupportsTailscale: true, SupportsKongCLI: true}
	fg := newFakeGateway("host:local-dev")
	fg.SetBootstrap(kongd.BootstrapOutput{
		ServerStatus: kongd.ServerStatus{
			Running:      true,
			HostID:       "host:local-dev",
			HostLabel:    "kong-dev",
			Version:      kongd.Version,
			Capabilities: &remoteCaps,
		},
		MeshNodes: []kongd.MeshNodeSummary{
			{ID: "self", HostID: "host:local-dev", Label: "kong-dev", IsIngress: true, IsLocalMachine: true, Online: true, Direct: true, ActiveRoute: "ingress", Capabilities: &remoteCaps},
			{ID: "peer-win", HostID: "host:win-magic", Label: "magic-win", Online: true, Direct: true, ActiveRoute: "lan", Capabilities: &remoteCaps},
		},
	})
	var (
		mu         sync.Mutex
		savedPrefs kongd.ServerSettings
		doneCh     = make(chan struct{}, 2)
	)
	currentStatus := kongd.ServerStatus{
		Running: true,
		Settings: kongd.ServerSettings{
			LANEnabled:       true,
			P2PEnabled:       true,
			TailscaleEnabled: true,
			TailscaleMode:    "auto",
			Hostname:         "magic-win",
			ControlURL:       "https://controlplane.tailscale.com",
		},
		Capabilities: &remoteCaps,
	}
	fg.HandleNode("peer-win", "management.status", func(_ context.Context, _ string, _ json.RawMessage) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		return currentStatus, nil
	})
	fg.HandleNode("peer-win", "management.settings.update", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		var next kongd.ServerSettings
		if err := json.Unmarshal(raw, &next); err != nil {
			return nil, err
		}
		mu.Lock()
		savedPrefs = next
		currentStatus.Settings = next
		currentStatus.Settings.AuthKey = ""
		currentStatus.Network = kongd.NetworkStatus{
			SignedIn:            true,
			ActiveTailscaleMode: "tsnet",
			DNSName:             next.Hostname + ".ts.example.net",
			Tags:                parseDisplayTags(next.AdvertiseTags),
		}
		st := currentStatus
		mu.Unlock()
		select {
		case doneCh <- struct{}{}:
		default:
		}
		return st, nil
	})
	a.setTestGateway(fg)
	a.gw.mu.Lock()
	a.gw.hosts = []kongd.HostRecord{{ID: "peer-win", HostID: "host:win-magic", Label: "magic-win", Endpoints: []string{"https://192.168.199.169:8421"}}}
	a.gw.nodes["peer-win"].connected = true
	a.gw.nodes["peer-win"].status = currentStatus
	a.gw.mu.Unlock()

	a.selectSettingsTargetDevice("peer-win")
	a.settings.navigate(settingsCategoryIndex("devices"))
	tt := testpreview.NewTester(t, a.settingsView, 920, 700)
	tt.Frame()

	// Remote device uses the full TailnetSignInSheet with Hostname, Tags, ControlURL, and AuthKey.
	a.openTailnetSignInSheetFor("peer-win")
	tt.Frame()
	if !a.server.tsSignIn.signInOpen || a.server.tsSignIn.signInTargetServerID != "peer-win" {
		t.Fatalf("expected TailnetSignInSheet open for peer-win, got open=%v target=%q", a.server.tsSignIn.signInOpen, a.server.tsSignIn.signInTargetServerID)
	}
	a.server.tsSignIn.signInHostname = "magic-box"
	a.server.tsSignIn.signInTags = "tag:win,tag:lab"
	a.server.tsSignIn.signInControlURL = "https://hs.example.net"
	a.server.tsSignIn.signInAuthKey = "tskey-auth-secret"
	a.submitTailnetSignIn()

	select {
	case <-doneCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for remote management.settings.update")
	}
	tt.Frame()

	mu.Lock()
	got := savedPrefs
	mu.Unlock()
	if got.Hostname != "magic-box" || got.AdvertiseTags != "tag:win,tag:lab" ||
		got.ControlURL != "https://hs.example.net" || got.AuthKey != "tskey-auth-secret" {
		t.Fatalf("remote sign-in did not send expected Tailscale fields: %+v", got)
	}

	// Navigating to network_advanced on the remote node exposes Tags and Control Server parity.
	a.settings.navigateSubpage("network_advanced")
	tt.Frame()
	if !tt.HasText("https://hs.example.net") || !tt.HasText("tag:win") || !tt.HasText("tag:lab") {
		t.Fatalf("remote network_advanced missing ControlURL or Tags: %v", tt.Texts())
	}
}

func (a *app) invalidateRemoteDeviceSettingsCache(serverID string) {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return
	}
	if a.agent.binExtB.extBinariesServerLoaded != nil {
		a.agent.binExtB.extBinariesServerLoaded[sid] = false
	}
	if a.settings.remoteDevices != nil {
		if st := a.settings.remoteDevices[sid]; st != nil {
			st.srvConn.statusLoaded = false
			st.srvConn.pairedLoaded = false
			st.srvConn.remoteHostLoaded = false
			st.codexAgyBins.codexBinaryLoaded = false
			st.codexAgyBins.agyBinaryLoaded = false
			st.extKongBins.extCLILoaded = false
			st.extKongBins.kongCLILoaded = false
			st.extCatalogState.profilesLoaded = false
			st.extCatalogState.extLoaded = false
		}
	}
	a.invalidateThemeCache()
}
