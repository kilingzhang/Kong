package main

import (
	"context"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	settingsui "kong/internal/ui/settings"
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

	"kong/internal/kongd"
	"kong/internal/testpreview"

	"kong/internal/client/gateway"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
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
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)
	a.server.Connected = true
	a.server.Status = kongproto.ServerStatus{
		Running:     true,
		Version:     kongproto.Version,
		APIRevision: kongproto.APIRevision,
		Settings: kongproto.ServerSettings{
			LANEnabled:       true,
			P2PEnabled:       true,
			TailscaleEnabled: true,
			TailscaleMode:    "auto",
			Hostname:         "local-mac",
			Serve:            true,
			RestrictAccount:  true,
		},
	}
	a.server.PrefsSync.Draft = a.server.Status.Settings
	a.server.PrefsSync.DraftReady = true

	// Seed two connected remote hosts in the hub.
	a.gw.Mu.Lock()
	a.gw.Hosts = []kongproto.HostRecord{
		{ID: "mac-studio", Label: "Mac Studio", Endpoints: []string{"https://192.168.1.50:8421"}},
		{ID: "macbook-air", Label: "MacBook Air", Endpoints: []string{"p2p://endpoint-air"}},
	}
	a.gw.Nodes["mac-studio"] = &meshNodeState{ServerConnState: serverConnState{
		Record:        a.gw.Hosts[0],
		Connected:     true,
		TransportKind: "lan",
		Status: kongproto.ServerStatus{
			Running: true,
			Version: kongproto.Version,
		},
	}}
	a.gw.Nodes["macbook-air"] = &meshNodeState{ServerConnState: serverConnState{
		Record:        a.gw.Hosts[1],
		Connected:     true,
		TransportKind: "p2p",
		Status: kongproto.ServerStatus{
			Running: true,
			Version: kongproto.Version,
		},
	}}
	a.gw.Mu.Unlock()

	// Seed remote device settings snapshot for Mac Studio.
	studioSt := a.settingsCtrl().RemoteDeviceSettings("mac-studio")
	studioSt.SrvConn.StatusLoaded = true
	studioSt.FormState.DraftReady = true
	studioSt.Status = kongproto.ServerStatus{
		Running: true,
		Version: kongproto.Version,
		Settings: kongproto.ServerSettings{
			LANEnabled:       true,
			P2PEnabled:       true,
			TailscaleEnabled: false,
			TailscaleMode:    "off",
			Hostname:         "mac-studio",
		},
		Network: kongproto.NetworkStatus{
			LANAddresses: []string{"https://192.168.1.50:8421"},
		},
	}
	studioSt.FormState.Draft = studioSt.Status.Settings
	studioSt.SrvConn.RemoteHostLoaded = true
	studioSt.RemoteHost = kongproto.RemoteHostStatus{
		ScreenRecording:       kongproto.RemoteHostPermissionGranted,
		Accessibility:         kongproto.RemoteHostPermissionDenied,
		KeepAwake:             true,
		AutoUnlockEnabled:     true,
		AutoUnlockPasswordSet: true,
	}
	studioSt.CodexAgyBins.CodexBinaryLoaded = true
	studioSt.CodexAgyBins.CodexBinary = agentproto.ProviderBinaryState{
		Driver:           agentproto.EngineCodex,
		Installed:        true,
		InstalledVersion: "0.99.0-studio",
		Phase:            agentproto.BinaryPhaseIdle,
	}
	studioSt.ExtCatalogState.ProfilesLoaded = true
	studioSt.Profiles = []agentproto.ExecutionProfile{
		{
			ID:                 agentproto.ProfileSlotPlanner,
			ProviderInstanceID: "claude:default",
			Driver:             agentproto.DriverClaude,
			Model:              "claude-opus-4-6",
			Effort:             "high",
		},
	}

	tt := testpreview.NewTester(t, a.settingsView, 920, 640)
	tt.Frame()

	// Verify node device switcher lists concrete devices only (no "All Connected Devices" item, no "(local)" suffix).
	targets := a.settingsCtrl().SettingsDeviceTargets(a.msg())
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
	a.settings.Navigate(settingsui.CategoryIndex("devices"))
	tt.Frame()
	if !tt.HasText("local-mac") {
		t.Fatalf("expected local-mac header target pill on node-scoped Devices & Network page, got %v", tt.Texts())
	}

	// Switch target device to Mac Studio via the header device switcher.
	a.settingsCtrl().SelectSettingsTargetDevice("mac-studio")
	a.settings.Navigate(settingsui.CategoryIndex("devices"))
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
	a.settings.NavigateSubpage("shared_desktop")
	tt.Frame()
	if !tt.HasText("Requires operating on Mac Studio directly") {
		t.Fatalf("missing Mac Studio shared desktop text in %v", tt.Texts())
	}
	a.settings.Navigate(settingsui.CategoryIndex("devices"))
	tt.Frame()
	saveSettingsRedesignPNG(t, tt.Image(), "settings-redesign-remote-studio-en.png")

	// Switch to Appearance while targeting Mac Studio -> Appearance is a personal
	// MeshProfile category (synced across all devices in the mesh, not per-device),
	// and keeps a clean header/body with no extra sync hint banner.
	a.prefs.Interface.Scheme = 1 // Light
	a.settings.Navigate(settingsui.CategoryIndex("appearance"))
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
	a.settings.Navigate(settingsui.CategoryIndex("agents"))
	tt.Frame()
	if !tt.HasText("0.99.0-studio") {
		t.Fatalf("expected Mac Studio Codex version in Coding Agents, got %v", tt.Texts())
	}

	// Chinese locale verification while targeting Mac Studio (all 8 categories under unified top switcher).
	a.settings.Navigate(settingsui.CategoryIndex("devices"))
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
	a.gw.Mu.Lock()
	a.gw.Hosts = []kongproto.HostRecord{
		{ID: "mac-studio", Label: "Mac Studio", Endpoints: []string{"https://192.168.1.50:8421"}},
	}
	a.gw.Nodes["mac-studio"] = &meshNodeState{ServerConnState: serverConnState{
		Record:        a.gw.Hosts[0],
		Connected:     true,
		TransportKind: "lan",
	}}
	a.gw.Mu.Unlock()

	st := a.settingsCtrl().RemoteDeviceSettings("mac-studio")
	st.SrvConn.StatusLoaded = true
	st.FormState.DraftReady = true
	st.Status.Settings = kongproto.ServerSettings{
		LANEnabled: true,
		P2PEnabled: true,
		Hostname:   "mac-studio",
	}
	st.FormState.Draft = st.Status.Settings

	// Turning off LAN while connected over LAN must trigger the disconnect-risk confirmation guard.
	next := st.FormState.Draft
	next.LANEnabled = false
	a.settingsCtrl().ApplyRemoteServerSettings("mac-studio", next, false)
	if !a.subsystems.devices.ConfirmModal.ConfirmOpen {
		t.Fatal("expected disconnect-risk confirmation dialog when disabling active LAN transport")
	}
	if !strings.Contains(a.subsystems.devices.ConfirmModal.ConfirmTitle, "Mac Studio") {
		t.Fatalf("unexpected ConfirmTitle: %q", a.subsystems.devices.ConfirmModal.ConfirmTitle)
	}
	if !st.FormState.Draft.LANEnabled {
		t.Fatal("draft should revert to current server setting until user confirms")
	}

	// Turning off P2P while connected over LAN is safe (no disconnect guard).
	a.subsystems.devices.ConfirmModal.ConfirmOpen = false
	a.settingsCtrl().ApplyRemoteServerSettings("mac-studio", kongproto.ServerSettings{
		LANEnabled: true,
		P2PEnabled: false,
		Hostname:   "mac-studio",
	}, false)
	if a.subsystems.devices.ConfirmModal.ConfirmOpen {
		t.Fatal("disabling unused P2P while connected over LAN should not trigger disconnect guard")
	}
}

func TestRemoteDeviceConfigAndGlobalSyncEndToEnd(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))

	startIsolated := func(name string, extraTCP bool) (*kongd.Server, *kongrpc.Client, string) {
		t.Helper()
		dir := t.TempDir()
		seedDeviceSettings(t, dir, kongproto.ServerSettings{
			LANEnabled:       false,
			P2PEnabled:       false,
			TailscaleEnabled: false,
			TailscaleMode:    "off",
			Serve:            false,
			RestrictAccount:  true,
			Hostname:         name,
			ControlURL:       "https://controlplane.tailscale.com",
		})
		cfg := daemonctl.Config{StateDir: dir}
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
		var cli *kongrpc.Client
		for i := 0; i < 60; i++ {
			c, _, cErr := kongrpc.Connect(connectCtx, kongrpc.ClientOptions{Config: daemonctl.Config{StateDir: dir}})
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
	putOut, err := cliA.PutHost(ctx, kongproto.HostRecord{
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
		var list kongrpc.MeshNodesListOutput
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
	a.server.Connected = true
	a.server.Client = cliA
	a.gwMgr().SetActiveGateway(gateway.WrapKongdClient(cliA), localServerID, "Device A", "local", 0)
	stA, err := cliA.GetStatus(ctx)
	if err != nil {
		t.Fatal(err)
	}
	a.server.Status = stA
	a.server.PrefsSync.Draft = stA.Settings
	a.server.PrefsSync.DraftReady = true

	a.gw.Mu.Lock()
	a.gw.Hosts = []kongproto.HostRecord{putOut.Host}
	a.gw.Nodes[peerID] = &meshNodeState{
		Summary: kongrpc.MeshNodeSummary{ID: peerID, HostID: stB.HostID, Label: "Device B", Online: true},
		ServerConnState: serverConnState{
			Record:        putOut.Host,
			Connected:     true,
			TransportKind: "tcp",
		},
	}
	a.gw.Mu.Unlock()

	// 1. While targeting device-b: update node-scoped ServerSettings -> device-b updates, device-a stays untouched!
	a.settingsCtrl().SelectSettingsTargetDevice(peerID)
	nextB := stB.Settings
	nextB.IrohDisablePublicDiscovery = true
	a.settingsCtrl().ApplyRemoteServerSettings(peerID, nextB, true)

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
	a.gwMgr().SetActiveGateway(gateway.WrapKongdClient(cliA), localServerID, "Mac A", "local", 0)
	var initMP kongproto.MeshProfile
	if _, err := cliA.Call(ctx, "config.mesh.get", struct{}{}, &initMP); err != nil {
		t.Fatalf("config.mesh.get on A: %v", err)
	}
	a.applyServerMeshProfileLive(initMP)
	a.prefs.Interface.Scheme = 2
	a.prefs.Terminal.FontSize = 17
	a.prefs.Notifications.Position = 2
	a.prefs.Archive.AutoArchiveSettledAfter = agentproto.AutoArchiveSettled30d
	a.prefs.Developer.PromptSuggestions = true
	a.preferencesChanged()

	deadline = time.Now().Add(5 * time.Second)
	var mpA kongproto.MeshProfile
	for time.Now().Before(deadline) {
		if _, err := cliA.Call(ctx, "config.mesh.get", struct{}{}, &mpA); err == nil &&
			mpA.Interface.Scheme == 2 && mpA.Terminal.FontSize == 17 && mpA.Notifications.Position == 2 &&
			mpA.Archive.AutoArchiveSettledAfter == agentproto.AutoArchiveSettled30d && mpA.Developer.PromptSuggestions {
			break
		}
		time.Sleep(35 * time.Millisecond)
	}
	if mpA.Interface.Scheme != 2 || mpA.Terminal.FontSize != 17 || mpA.Notifications.Position != 2 ||
		mpA.Archive.AutoArchiveSettledAfter != agentproto.AutoArchiveSettled30d || !mpA.Developer.PromptSuggestions {
		t.Fatalf("MeshProfile edit did not reach kongd: scheme=%d termFont=%v notifPos=%d archive=%q prompt=%v",
			mpA.Interface.Scheme, mpA.Terminal.FontSize, mpA.Notifications.Position,
			mpA.Archive.AutoArchiveSettledAfter, mpA.Developer.PromptSuggestions)
	}

	appB := newApp()
	appB.applyServerMeshProfileLive(mpA)
	if appB.prefs.Interface.Scheme != 2 || appB.prefs.Terminal.FontSize != 17 || appB.prefs.Notifications.Position != 2 ||
		appB.prefs.Archive.AutoArchiveSettledAfter != agentproto.AutoArchiveSettled30d || !appB.prefs.Developer.PromptSuggestions {
		t.Fatalf("appB did not live-apply incoming MeshProfile: %+v", appB.prefs.Interface)
	}
}

func TestMobileSettingsAllowsIntegrationsForConnectedMac(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))

	a := newApp()
	mobile := false
	a.wsCtrl().NavB.PlatformDesktopOverride = &mobile
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)

	// Open mobile in-window settings; verify unified top device switcher and tap Coding Agents.
	a.settings.Window.InWindowOpen = true
	tt := testpreview.NewTester(t, func(c *ui.Context) {
		_, p, _ := a.applyTheme(c)
		a.renderInWindowSettings(c, p)
	}, 393, 852)
	tt.Frame()
	if !tt.HasText("Agents") {
		t.Fatalf("missing Agents in %v", tt.Texts())
	}
	if tt.HasText("This Device") || tt.HasText(a.settingsCtrl().LocalSettingsTargetLabel(a.msg())) {
		t.Fatalf("expected single-device top switcher to stay hidden when no remote Mac is paired, got %v", tt.Texts())
	}
	click(t, tt, "Agents")
	tt.Frame()
	if !tt.HasText("Connect a Mac under Devices & Network to configure it here.") {
		t.Fatalf("expected mobile guidance text when no Mac connected, got %v", tt.Texts())
	}

	// Once a remote Mac is connected, mobile defaults to targeting it and shows its integrations!
	a.gw.Mu.Lock()
	a.gw.Hosts = []kongproto.HostRecord{{ID: "office-mac", Label: "Office Mac", Endpoints: []string{"p2p://office"}}}
	a.gw.Nodes["office-mac"] = &meshNodeState{ServerConnState: serverConnState{
		Record:        a.gw.Hosts[0],
		Connected:     true,
		TransportKind: "p2p",
	}}
	a.gw.Mu.Unlock()
	officeSt := a.settingsCtrl().RemoteDeviceSettings("office-mac")
	officeSt.CodexAgyBins.CodexBinaryLoaded = true
	officeSt.CodexAgyBins.CodexBinary = agentproto.ProviderBinaryState{
		Driver:           agentproto.EngineCodex,
		Installed:        true,
		InstalledVersion: "0.98.0-office",
		Phase:            agentproto.BinaryPhaseIdle,
	}
	tt.Frame()
	if got := a.settingsCtrl().EffectiveSettingsTarget(); got != "office-mac" {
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
	seedDeviceSettings(t, remoteDir, kongproto.ServerSettings{
		LANEnabled:       false,
		P2PEnabled:       false,
		TailscaleEnabled: false,
		TailscaleMode:    "off",
		Serve:            false,
		RestrictAccount:  true,
		Hostname:         "dev-remote",
		ControlURL:       "https://controlplane.tailscale.com",
	})
	srv, err := kongd.NewServer(daemonctl.Config{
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
	var localRemoteCli *kongrpc.Client
	for range 60 {
		c, _, cErr := kongrpc.Connect(connectCtx, kongrpc.ClientOptions{Config: daemonctl.Config{StateDir: remoteDir}})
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
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)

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

	remoteCli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config:      daemonctl.Config{StateDir: t.TempDir()},
		Endpoint:    tcpEP,
		BearerToken: tok,
		OnEvent: func(ev kongrpc.SequencedEvent) {
			e := ev
			enqueue(func() {
				a.gwMgr().HandleMeshNodeEvent("dev-remote", e)
			})
		},
	})
	if err != nil {
		t.Fatalf("ConnectControl: %v", err)
	}
	defer remoteCli.Close(context.Background())

	a.gw.Mu.Lock()
	a.gw.Hosts = []kongproto.HostRecord{{ID: "dev-remote", Label: "dev-remote", Endpoints: []string{tcpEP}}}
	a.gw.Nodes["dev-remote"] = &meshNodeState{ServerConnState: serverConnState{
		Record:        a.gw.Hosts[0],
		Client:        remoteCli,
		Gen:           1,
		Connected:     true,
		TransportKind: "tcp",
		Status:        stRemote,
	}}
	a.gw.Mu.Unlock()

	// Pre-populate unrelated remote sections so this test focuses on Codex CLI binary RPCs without concurrent unrelated refreshes.
	remSt := a.settingsCtrl().RemoteDeviceSettings("dev-remote")
	remSt.ExtCatalogState.ProfilesLoaded = true
	remSt.ExtCatalogState.ExtLoaded = true
	remSt.CodexAgyBins.AgyBinaryLoaded = true
	remSt.CodexAgyBins.AgyBinary = agentproto.ProviderBinaryState{Driver: agentproto.EngineAntigravity, Phase: agentproto.BinaryPhaseIdle}
	remSt.ExtKongBins.ExtCLILoaded = true
	remSt.ExtKongBins.ExtCLIs = map[string]agentproto.ProviderBinaryState{
		agentproto.EngineClaude: {Driver: agentproto.EngineClaude, Phase: agentproto.BinaryPhaseIdle},
	}
	a.chatCtrl().ApplyCodexStatus("dev-remote", agentproto.DaemonStatus{Models: []agentproto.ModelOption{{ID: "gpt-5", DisplayName: "GPT-5"}}})
	a.settingsCtrl().ApplyClaudeStatus("dev-remote", agentproto.ClaudeStatus{})
	a.chatCtrl().ApplyAntigravityStatus("dev-remote", agentproto.AntigravityStatus{})

	a.settingsCtrl().SelectSettingsTargetDevice("dev-remote")
	a.settings.Navigate(settingsui.CategoryIndex("agents"))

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
		r := a.settingsCtrl().RemoteDeviceSettings("dev-remote")
		t.Fatalf("timed out waiting for remote Codex update UI (codexBinary=%+v, texts=%v)", r.CodexAgyBins.CodexBinary, tt.Texts())
	}

	// 1. Remote status loads as System PATH v0.169.0.
	pumpUntil(5*time.Second, func() bool {
		r := a.settingsCtrl().RemoteDeviceSettings("dev-remote")
		return r.CodexAgyBins.CodexBinaryLoaded && tt.HasText("System PATH") && tt.HasText("v0.169.0 · Ready")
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
		r := a.settingsCtrl().RemoteDeviceSettings("dev-remote")
		return r.CodexAgyBins.CodexBinary.InstalledVersion == "0.172.0" &&
			r.CodexAgyBins.CodexBinary.Source == agentproto.BinarySourceManaged &&
			!r.CodexAgyBins.CodexBinary.UpdateAvailable &&
			tt.HasText("v0.172.0 · Ready")
	})

	// 4. Verify stale RPC response does not overwrite a newer terminal state and RPC errors are surfaced.
	r := a.settingsCtrl().RemoteDeviceSettings("dev-remote")
	if agentchat.ShouldApplyBinaryRPCState(
		agentproto.ProviderBinaryState{Driver: agentproto.EngineCodex, OperationID: "op-1", Phase: agentproto.BinaryPhaseSucceeded},
		agentproto.ProviderBinaryState{Driver: agentproto.EngineCodex, OperationID: "op-1", Phase: agentproto.BinaryPhaseDownloading},
	) {
		t.Fatal("stale active RPC response must not overwrite terminal state")
	}
	a.settingsCtrl().RunTargetBinaryRPC(agentproto.EngineCodex, "provider.binary.nonexistent_method", map[string]any{"driver": agentproto.EngineCodex}, 5*time.Second)
	pumpUntil(5*time.Second, func() bool {
		return !r.CodexAgyBins.CodexBinaryBusy && r.CodexAgyBins.CodexBinary.ErrorKind != "" && r.CodexAgyBins.CodexBinary.ErrorDetail != ""
	})
}

func TestMobileSettingsIngressServerNoFakeLocalAndNoDuplicateGateway(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	a := newApp()
	mobile := false
	a.wsCtrl().NavB.PlatformDesktopOverride = &mobile
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)

	// 1. Unpaired mobile has zero node targets (never a fake "此设备" / "This Device" server).
	if got := a.settingsCtrl().SettingsDeviceTargets(a.msg()); len(got) != 0 {
		t.Fatalf("expected 0 targets on unpaired mobile, got %+v", got)
	}

	// 2. Connect mobile to ingress gateway "kong-dev" (display name "dev") via Tailscale,
	//    with peers "dev-remote" and "lab-pc-01" in BOTH bootstrapStore (icloud IDs) and hosts.list (peer IDs).
	store := gateway.NewBootstrapGatewayStore(filepath.Join(t.TempDir(), "bootstrap_gateways.json"), nil)
	_ = store.Put(gateway.BootstrapGateway{ID: "icloud:hostid-dev", HostID: "hostid-dev", Label: "kong-dev", Endpoints: []string{"https://kong-dev.ts.net"}, Source: "icloud"})
	_ = store.Put(gateway.BootstrapGateway{ID: "icloud:hostid-remote", HostID: "hostid-remote", Label: "dev-remote", Endpoints: []string{"https://kong-dev-remote.ts.net"}, Source: "icloud"})
	_ = store.Put(gateway.BootstrapGateway{ID: "icloud:hostid-lab", HostID: "hostid-lab", Label: "lab-pc-01", Endpoints: []string{"p2p://node-lab"}, Source: "icloud"})
	// Putting a duplicate HostID with a different ID must merge instead of duplicating.
	_ = store.Put(gateway.BootstrapGateway{ID: "host-remote-dup", HostID: "hostid-remote", Label: "dev-remote", Endpoints: []string{"https://kong-dev-remote.ts.net"}, Source: "paired"})
	if got := len(store.List()); got != 3 {
		t.Fatalf("expected BootstrapGatewayStore to deduplicate by HostID to 3 entries, got %d: %+v", got, store.List())
	}

	gw := newFakeGateway("hostid-dev")
	a.gwMgr().SetActiveGateway(gw, "icloud:hostid-dev", "kong-dev", "tailscale", 42)
	a.gw.Mu.Lock()
	a.gw.BootstrapStore = store
	a.gw.Mu.Unlock()
	a.server.Connected = true
	a.server.Status = kongproto.ServerStatus{
		Running:   true,
		HostID:    "hostid-dev",
		HostLabel: "kong-dev",
		Version:   kongproto.Version,
	}

	a.gw.Mu.Lock()
	a.gw.Hosts = []kongproto.HostRecord{
		{ID: "peer-remote", HostID: "hostid-remote", Label: "dev-remote", Endpoints: []string{"https://kong-dev-remote.ts.net"}},
		{ID: "peer-lab", HostID: "hostid-lab", Label: "lab-pc-01", Endpoints: []string{"p2p://node-lab"}},
	}
	a.gw.Nodes["peer-remote"] = &meshNodeState{ServerConnState: serverConnState{Record: a.gw.Hosts[0], Connected: true, TransportKind: "tailscale", RttMs: 55}}
	a.gw.Nodes["peer-lab"] = &meshNodeState{ServerConnState: serverConnState{Record: a.gw.Hosts[1], Connected: true, TransportKind: "p2p", RttMs: 80}}
	a.gw.Mu.Unlock()
	a.gwMgr().ApplyMeshNodesSnapshot([]kongrpc.MeshNodeSummary{
		{ID: "self", HostID: "hostid-dev", Label: "kong-dev", IsIngress: true, Online: true, Direct: true, ActiveRoute: "ingress"},
		{ID: "peer-remote", HostID: "hostid-remote", Label: "dev-remote", Online: true, Direct: true, ActiveRoute: "tailscale", RTTMs: 55, Endpoints: []string{"https://kong-dev-remote.ts.net"}},
		{ID: "peer-lab", HostID: "hostid-lab", Label: "lab-pc-01", Online: true, Direct: true, ActiveRoute: "p2p", RTTMs: 80, Endpoints: []string{"p2p://node-lab"}},
	})

	tx := a.msg()

	// Active gateway summary must strip "kong-" prefix so it matches switcher & node labels ("dev", not "kong-dev").
	_, gwLabel, _, _, gwConn := a.gwMgr().ActiveGatewaySummary()
	if !gwConn || gwLabel != "dev" {
		t.Fatalf("activeGatewaySummary() label=%q connected=%v, want \"dev\"/true", gwLabel, gwConn)
	}

	// Node switcher targets must list [dev, dev-remote, lab-pc-01] with NO "此设备" and NO "(local)".
	targets := a.settingsCtrl().SettingsDeviceTargets(tx)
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
	a.settingsCtrl().SelectSettingsTargetDevice("peer-remote")
	if got := a.settingsCtrl().EffectiveSettingsTarget(); got != "peer-remote" {
		t.Fatalf("effectiveSettingsTarget after selecting peer-remote = %q", got)
	}
	a.settingsCtrl().SelectSettingsTargetDevice(localServerID)
	if got := a.settingsCtrl().EffectiveSettingsTarget(); got != localServerID {
		t.Fatalf("effectiveSettingsTarget after selecting ingress dev = %q, want %q", got, localServerID)
	}

	// Ingress gateway switch candidates must deduplicate bootstrapStore + MeshNodes by HostID
	// into explicit server options only (dev + dev-remote + lab-pc-01 = 3 total, no Auto racing).
	opts := a.gwMgr().IngressGatewayCandidates(tx)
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
	a.settings.Navigate(settingsui.CategoryIndex("devices"))
	tt := testpreview.NewTester(t, func(c *ui.Context) {
		p := kit.Colors(false)
		ui.Column(c).Fill().Background(p.Canvas).Padding(16).Children(func() {
			a.subsystems.devices.RenderDevicesSettings(c, p, ui.Hex("#ffffff"))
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
	a.wsCtrl().NavB.PlatformDesktopOverride = &desktop
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)

	gw := newFakeGateway("hostid-remote")
	a.gwMgr().SetActiveGateway(gw, localServerID, "dev-remote", "local", 0)
	a.server.Connected = true
	a.gwMgr().AcceptServerStatus(kongproto.ServerStatus{
		Running:   true,
		HostID:    "hostid-remote",
		HostLabel: "kong-dev-remote",
		Version:   kongproto.Version,
	})

	// Server delivers the authoritative MeshNodes list directly.
	a.gwMgr().ApplyMeshNodesSnapshot([]kongrpc.MeshNodeSummary{
		{ID: "self", HostID: "hostid-remote", Label: "kong-dev-remote", IsIngress: true, IsLocalMachine: true, Online: true, Direct: true, ActiveRoute: "ingress"},
		{ID: "host:peer-dev", HostID: "hostid-dev", Label: "kong-dev", Online: true, Direct: true, ActiveRoute: "tailscale", Endpoints: []string{"https://kong-dev.ts.net"}},
		{ID: "host:peer-lab", HostID: "hostid-lab", Label: "kong-lab-pc-01", Online: true, Direct: true, ActiveRoute: "lan", Endpoints: []string{"https://10.0.0.231:8421"}},
	})

	tx := a.msg()
	opts := a.gwMgr().IngressGatewayCandidates(tx)
	if len(opts) != 1 || !opts[0].IsLocal || !opts[0].Active || opts[0].Label != "dev-remote" {
		t.Fatalf("expected desktop ingressGatewayCandidates to stay fixed to local server, got %+v", opts)
	}

	targets := a.settingsCtrl().SettingsDeviceTargets(tx)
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
	a.wsCtrl().NavB.PlatformDesktopOverride = &mobile
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)

	gw := newFakeGateway("hostid-dev")
	a.gwMgr().ApplyConnectedGateway(gw, kongrpc.BootstrapOutput{
		ServerStatus: kongproto.ServerStatus{
			Running:   true,
			HostID:    "hostid-dev",
			HostLabel: "kong-dev",
			Version:   kongproto.Version,
		},
		MeshNodes: []kongrpc.MeshNodeSummary{
			{ID: "self", HostID: "hostid-dev", Label: "kong-dev", IsIngress: true, Online: true, Direct: true, ActiveRoute: "ingress"},
			{ID: "peer-remote", HostID: "hostid-remote", Label: "dev-remote", Online: true, Direct: true, ActiveRoute: "p2p", RTTMs: 42, Endpoints: []string{"p2p://node-remote"}},
		},
	}, "icloud:hostid-dev", "kong-dev", "p2p", 42)
	if a.server.Connecting {
		t.Fatalf("applyConnectedGateway must clear a.server.Connecting")
	}

	a.settings.Window.InWindowOpen = true
	a.settings.Nav.WasStacked = true
	a.settings.Nav.ShowCategories = false
	a.settings.Navigate(settingsui.CategoryIndex("devices"))

	coarse := ui.Preferences{Pointer: ui.PointerCoarse}
	tt := ui.NewTesterWith(func(c *ui.Context) {
		a.wsCtrl().UpdateViewportProfile(c)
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
	a.wsCtrl().NavB.PlatformDesktopOverride = &desktop
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)

	var installedNode string
	var statusNode string
	var mu sync.Mutex
	fg := newFakeGateway("host:local-dev")
	remoteCaps := kongproto.NodeCapabilities{OS: "darwin", Arch: "arm64", SupportsKongCLI: true}
	fg.SetBootstrap(kongrpc.BootstrapOutput{
		ServerStatus: kongproto.ServerStatus{
			Running:      true,
			HostID:       "host:local-dev",
			HostLabel:    "kong-dev",
			Version:      kongproto.Version,
			Capabilities: &remoteCaps,
		},
		MeshNodes: []kongrpc.MeshNodeSummary{
			{ID: "self", HostID: "host:local-dev", Label: "kong-dev", IsIngress: true, IsLocalMachine: true, Online: true, Direct: true, ActiveRoute: "ingress", Capabilities: &remoteCaps},
			{ID: "peer-remote", HostID: "host:dev-remote", Label: "dev-remote", Online: true, Direct: true, ActiveRoute: "tailscale", Capabilities: &remoteCaps},
		},
	})
	fg.HandleNode("peer-remote", "kong.cli.status", func(_ context.Context, nodeID string, _ json.RawMessage) (any, error) {
		mu.Lock()
		statusNode = nodeID
		mu.Unlock()
		return agentproto.KongCLICommandState{Supported: true}, nil
	})
	fg.HandleNode("peer-remote", "kong.cli.install", func(_ context.Context, nodeID string, _ json.RawMessage) (any, error) {
		mu.Lock()
		installedNode = nodeID
		mu.Unlock()
		return agentproto.KongCLICommandState{
			Supported:     true,
			InstalledPath: "/Users/dev/.local/bin/kong",
			OnPath:        true,
		}, nil
	})
	a.setTestGateway(fg)
	a.gw.Mu.Lock()
	a.gw.Hosts = []kongproto.HostRecord{{ID: "peer-remote", HostID: "host:dev-remote", Label: "dev-remote", Endpoints: []string{"https://dev-remote.ts.net"}}}
	a.gw.Nodes["peer-remote"].Connected = true
	a.gw.Nodes["peer-remote"].Status = kongproto.ServerStatus{Running: true, Capabilities: &remoteCaps}
	a.gw.Mu.Unlock()

	a.settingsCtrl().SelectSettingsTargetDevice("peer-remote")
	a.settings.Navigate(settingsui.CategoryIndex("tools"))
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

func (a *app) invalidateRemoteDeviceSettingsCache(serverID string) {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return
	}
	if a.chatCtrl().State.BinExtB.ExtBinariesServerLoaded != nil {
		a.chatCtrl().State.BinExtB.ExtBinariesServerLoaded[sid] = false
	}
	if a.settingsCtrl().RemoteDevices != nil {
		if st := a.settingsCtrl().RemoteDevices[sid]; st != nil {
			st.SrvConn.StatusLoaded = false
			st.SrvConn.PairedLoaded = false
			st.SrvConn.RemoteHostLoaded = false
			st.CodexAgyBins.CodexBinaryLoaded = false
			st.CodexAgyBins.AgyBinaryLoaded = false
			st.ExtKongBins.ExtCLILoaded = false
			st.ExtKongBins.KongCLILoaded = false
			st.ExtCatalogState.ProfilesLoaded = false
			st.ExtCatalogState.ExtLoaded = false
		}
	}
	a.invalidateThemeCache()
}
