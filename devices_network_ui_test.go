package main

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/skip2/go-qrcode"

	"kong/internal/applecloud"
	"kong/internal/kongd"
	"kong/internal/testpreview"
	"kong/locales"
)

func saveDevicesTestPNG(t *testing.T, img image.Image, name string) {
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

func TestDevicesNetworkUnifiedPageLocalesICloudAndMobile(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	// Verify legacy "remote" category was cleanly removed and "devices" represents Devices & Network.
	for _, cat := range settingsCategories {
		if cat.id == "remote" {
			t.Fatalf("unexpected legacy remote settings category remaining: %+v", cat)
		}
	}
	if got := locales.In("en").CatDevices(); got != "Devices & Network" {
		t.Fatalf("en CatDevices = %q, want Devices & Network", got)
	}
	if got := locales.In("zh-Hans").CatDevices(); got != "设备与网络" {
		t.Fatalf("zh-Hans CatDevices = %q, want 设备与网络", got)
	}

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
			TailscaleEnabled: true,
			TailscaleMode:    "auto",
			Hostname:         "office-mac",
			Serve:            true,
			RestrictAccount:  true,
		},
		Network: kongd.NetworkStatus{
			SignedIn:            true,
			ActiveTailscaleMode: "tailscaled",
			LoginName:           "owner@example.com",
			DNSName:             "office-mac.tail123.ts.net",
			Address:             "https://office-mac.tail123.ts.net",
			LANAddresses:        []string{"https://192.168.1.20:8421"},
		},
	}
	a.server.draft = a.server.status.Settings
	a.cloudMesh.mu.Lock()
	a.cloudMesh.status = applecloud.AccountStatus{State: "available", ContainerID: "iCloud.app.kong"}
	a.cloudMesh.mu.Unlock()
	a.server.advancedOpen = true

	// Desktop English view
	tt := testpreview.NewTester(t, a.settingsView, 893, 1360)
	for _, want := range []string{
		"Devices & Network",
		"This Mac",
		"Local Network (LAN)",
		"Listening on https://192.168.1.20:8421",
		"iCloud Auto-Mesh",
		"Synced across your Apple Account",
		"Sync Now",
		"Tailscale Mode",
		"Using system Tailscale",
		"Nearby & Same-Account Devices",
		"My Devices",
		"Paste Pairing Token",
		"Pair New Device…",
		"Advanced Network & SSH",
		"Custom Iroh Relay (Optional)",
		"Private Discovery Only",
		"Self-Hosted Relay (Optional)",
		"Relay Source",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing desktop en text %q in %v", want, tt.Texts())
		}
	}
	saveDevicesTestPNG(t, tt.Image(), "devices-network-en.png")

	// Switch to unprovisioned iCloud state -> graceful fallback copy.
	a.cloudMesh.mu.Lock()
	a.cloudMesh.status = applecloud.AccountStatus{State: "not_provisioned"}
	a.cloudMesh.mu.Unlock()
	tt.Frame()
	if !tt.HasText("Unavailable in unprovisioned build (LAN & Tailscale pairing active)") {
		t.Fatalf("missing not_provisioned fallback text in %v", tt.Texts())
	}

	// Switch to zh-Hans on desktop
	a.cloudMesh.mu.Lock()
	a.cloudMesh.status = applecloud.AccountStatus{State: "available", ContainerID: "iCloud.app.kong"}
	a.cloudMesh.mu.Unlock()
	a.prefs.Interface.Language = "zh-Hans"
	tt.Frame()
	for _, want := range []string{
		"设备与网络",
		"本机服务",
		"局域网直连",
		"iCloud 自动组网",
		"已复用系统 Tailscale",
		"附近与同账号设备",
		"我的设备",
		"粘贴配对口令",
		"配对新设备…",
		"高级网络与 SSH",
		"仅使用私有发现",
		"中继来源",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing desktop zh-Hans text %q in %v", want, tt.Texts())
		}
	}
	saveDevicesTestPNG(t, tt.Image(), "devices-network-zh.png")

	// Settle with Animation Style: Off -> 0 pending frames when idle.
	tt.Frame()
	if tt.FramePending() {
		t.Fatal("expected zero pending frames when idle under Animation Style: Off")
	}

	// Mobile Devices & Network view (390x844): omits local macOS daemon controls, shows iCloud/P2P + Discovery + My Devices + collapsible Advanced Network.
	mobile := false
	a.platformDesktopOverride = &mobile
	defer func() { a.platformDesktopOverride = nil }()
	a.prefs.Interface.Language = "en"
	a.server.advancedOpen = true
	ttMobile := ui.NewTester(func(c *ui.Context) {
		p := uiColors(false)
		ui.Column(c).Fill().Background(p.Canvas).Padding(16).Children(func() {
			a.devicesSettings(c, p, ui.Hex("#ffffff"))
		})
	}, 390, 960)
	for _, want := range []string{"This Device", "iCloud Auto-Mesh", "Cross-Network Direct (P2P)", "Nearby & Same-Account Devices", "My Devices", "Paste Pairing Token", "Advanced Network & SSH", "Self-Hosted Relay (Optional)"} {
		if !ttMobile.HasText(want) {
			t.Fatalf("missing mobile Devices & Network text %q in %v", want, ttMobile.Texts())
		}
	}
	for _, desktopOnly := range []string{"This Mac", "Tailscale Mode", "Pair New Device…"} {
		if ttMobile.HasText(desktopOnly) {
			t.Fatalf("did not expect desktop-only control %q on mobile Devices & Network", desktopOnly)
		}
	}
	saveDevicesTestPNG(t, ttMobile.Image(), "devices-network-mobile.png")
}

func TestDevicesNetworkDiscoveryPINModalAndRoutesDisclosure(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Motion = int(motionOff)
	a.motion = int(motionOff)
	a.server.connected = true
	a.remoteHostsUI.discoverDone = true
	a.remoteHostsUI.discovered = []kongd.DiscoveredHost{
		{
			HostID:          "host-ts-1",
			Label:           "Workstation TS",
			Endpoints:       []string{"https://workstation.tail123.ts.net"},
			Source:          "tailscale",
			RequiresPairing: false,
		},
		{
			HostID:          "host-lan-1",
			Label:           "Studio MacBook",
			Endpoints:       []string{"https://192.168.1.44:8421"},
			TLSFingerprint:  "abcdef1234",
			Source:          "lan",
			RequiresPairing: true,
		},
	}

	rec := kongd.HostRecord{
		ID:                  "h-icloud-1",
		HostID:              "host-icloud-1",
		Label:               "Studio Mac",
		Endpoints:           []string{"https://192.168.1.20:8421", "https://office-mac.tail123.ts.net"},
		Source:              "icloud",
		RegistryManaged:     true,
		TransportSelections: []string{"lan", "tailscale"},
	}
	a.hub.mu.Lock()
	a.hub.hosts = []kongd.HostRecord{rec}
	a.hub.conns[rec.ID] = &serverConnState{
		record:         rec,
		connected:      true,
		activeEndpoint: "https://office-mac.tail123.ts.net",
		activeRouteIdx: 1,
		rttMs:          18,
		transportKind:  "tailscale",
		routes: []endpointRouteState{
			{Endpoint: "https://office-mac.tail123.ts.net", Transport: "tailscale", Active: true, RTTMs: 18},
			{Endpoint: "https://192.168.1.20:8421", Transport: "lan", Active: false, LastErr: "connection refused"},
		},
	}
	a.hub.mu.Unlock()

	tt := testpreview.NewTester(t, a.settingsView, 893, 1280)
	for _, want := range []string{
		"Workstation TS", "同账号 Tailscale", "直接连接",
		"Studio MacBook", "局域网发现", "输入配对码…",
		"Studio Mac", "iCloud", "线路 (2)",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing discovery/device text %q in %v", want, tt.Texts())
		}
	}

	// Expand multi-route disclosure -> per-route RTT, LastErr, Up/Down, Test buttons.
	if err := tt.Click("线路 (2)"); err != nil {
		t.Fatalf("click Routes (2): %v", err)
	}
	for _, want := range []string{
		"https://office-mac.tail123.ts.net",
		"当前使用 · 18 ms",
		"https://192.168.1.20:8421",
		"connection refused",
		"测速",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing expanded route text %q in %v", want, tt.Texts())
		}
	}
	saveDevicesTestPNG(t, tt.Image(), "routes-expanded-zh.png")

	if err := tt.Click("连接方式"); err != nil {
		t.Fatalf("click connection methods: %v", err)
	}
	if !a.remoteHostsUI.cloudImportOpen || a.remoteHostsUI.cloudImportTarget.RecordID != rec.ID {
		t.Fatalf("connection-method editor did not open for %s: %+v", rec.ID, a.remoteHostsUI.cloudImportTarget)
	}
	if !a.remoteHostsUI.cloudImportSelections["lan"] || !a.remoteHostsUI.cloudImportSelections["tailscale"] {
		t.Fatalf("connection-method editor lost selections: %+v", a.remoteHostsUI.cloudImportSelections)
	}
	for _, want := range []string{"选择这台设备允许通过哪些已注册线路连接 Studio Mac。", "局域网", "Tailscale"} {
		if !tt.HasText(want) {
			t.Fatalf("missing connection-method editor text %q in %v", want, tt.Texts())
		}
	}
	saveDevicesTestPNG(t, tt.Image(), "connection-methods-zh.png")
	a.remoteHostsUI.cloudImportOpen = false
	tt.Frame()

	// Open 6-digit PIN modal via discovered LAN host button.
	if err := tt.Click("输入配对码…"); err != nil {
		t.Fatalf("click Pair with PIN…: %v", err)
	}
	if !a.remoteHostsUI.pinModalOpen || !tt.HasText("输入 6 位配对码") {
		t.Fatalf("expected PIN modal to open: open=%v texts=%v", a.remoteHostsUI.pinModalOpen, tt.Texts())
	}
	submitBtn, ok := tt.AccessByRole(ui.RoleButton, "配对并连接")
	if !ok || !submitBtn.Disabled {
		t.Fatalf("expected submit button disabled before 6 digits, got %+v ok=%v", submitBtn, ok)
	}
	a.remoteHostsUI.pinModalInput = "654321"
	tt.Frame()
	submitBtn, ok = tt.AccessByRole(ui.RoleButton, "配对并连接")
	if !ok || submitBtn.Disabled {
		t.Fatalf("expected submit button enabled for 6 digits, got %+v ok=%v", submitBtn, ok)
	}
	saveDevicesTestPNG(t, tt.Image(), "pin-modal-zh.png")

	// Render Pairing modal English snapshot too if KONG_RENDER_DIR set.
	a.remoteHostsUI.pinModalOpen = false
	a.prefs.Interface.Language = "en"
	if code, err := qrcode.New("kong://pair?b=snapshot", qrcode.Medium); err == nil {
		a.server.pairing = kongd.PairingInfo{
			Code:      "kong://pair?b=snapshot",
			PIN:       "482913",
			ExpiresAt: time.Now().Add(4*time.Minute + 35*time.Second),
		}
		a.server.qr = ui.NewBitmap(code.Image(448))
		a.server.pairOpen = true
		tt.Frame()
		saveDevicesTestPNG(t, tt.Image(), "pairing-modal-en.png")
	}
}

func TestDevicesNetworkTrackScrollThreeInputs(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Motion = int(motionOff)
	a.motion = int(motionOff)
	a.server.connected = true
	a.server.advancedOpen = true
	a.remoteHostsUI.routesExpanded = map[string]bool{"h-scroll-1": true}
	a.hub.hosts = []kongd.HostRecord{
		{ID: "h-scroll-1", HostID: "hs1", Label: "Alpha", Endpoints: []string{"https://alpha.ts.net", "https://192.168.1.2:8421"}, Source: "icloud"},
		{ID: "h-scroll-2", HostID: "hs2", Label: "Beta", Endpoints: []string{"https://beta.ts.net"}, Source: "lan"},
	}

	tt := testpreview.NewTester(t, a.settingsView, 893, 520)
	tt.Frame()
	if a.server.scroll.MaxY <= 120 {
		t.Fatalf("expected compact window to make Devices & Network scrollable, got MaxY=%v", a.server.scroll.MaxY)
	}
	heading, ok := tt.Find("This Mac")
	if !ok {
		t.Fatal("missing This Mac heading")
	}
	midX := heading.X + heading.W/2

	// 1. Mouse wheel downward & verify TrackScroll stays moved (not reset by frame render).
	tt.Wheel(midX, 260, 0, 140)
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	afterWheel := a.server.scroll.Y
	if afterWheel <= 0 {
		t.Fatalf("expected wheel scroll to advance Y > 0, got %v", afterWheel)
	}

	// 2. Small-step trackpad swipes continue smoothly without cancellation.
	tt.Scroll(midX, 260, 0, 14)
	tt.Frame()
	tt.Scroll(midX, 260, 0, 14)
	tt.Frame()
	afterSwipe := a.server.scroll.Y
	if afterSwipe <= afterWheel {
		t.Fatalf("expected small trackpad swipes to advance Y beyond %v, got %v", afterWheel, afterSwipe)
	}

	// 3. Scrollbar thumb drag + wheel back to top.
	const viewH = float32(520)
	maxY := a.server.scroll.MaxY
	thumbLen := max(float32(28), viewH*viewH/(viewH+maxY))
	thumbY := (afterSwipe/maxY)*(viewH-thumbLen) + thumbLen/2
	dragToY := min(viewH-6, thumbY+70)
	tt.Press(888, thumbY)
	tt.Move(888, dragToY)
	tt.Release(888, dragToY)
	tt.Frame()
	if a.server.scroll.Y <= afterSwipe {
		t.Fatalf("expected scrollbar drag to increase Y beyond %v (thumbY=%v maxY=%v), got %v", afterSwipe, thumbY, maxY, a.server.scroll.Y)
	}

	tt.Wheel(midX, 260, 0, -(maxY + 400))
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	if a.server.scroll.Y != 0 {
		t.Fatalf("expected wheeling back to top to reach Y=0, got %v", a.server.scroll.Y)
	}
}

func TestDevicesNetworkOfflineHostKeepsManualRetryCTA(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Motion = int(motionOff)
	a.motion = int(motionOff)
	a.server.connected = true

	rec := kongd.HostRecord{
		ID:        "h-offline-1",
		HostID:    "host-offline-1",
		Label:     "kong-game",
		Endpoints: []string{"https://10.0.0.231:8421"},
		Token:     "paired-secret-token",
		Source:    "icloud",
	}
	a.hub.mu.Lock()
	a.hub.hosts = []kongd.HostRecord{rec}
	a.hub.conns[rec.ID] = &serverConnState{
		record:         rec,
		connected:      false,
		connecting:     false,
		retryAttempt:   100,
		activeRouteIdx: -1,
		lastErr:        "dial tcp 10.0.0.231:8421: i/o timeout",
	}
	a.hub.mu.Unlock()

	tt := testpreview.NewTester(t, a.settingsView, 893, 960)
	if !tt.HasText("https://10.0.0.231:8421") {
		t.Fatalf("missing zh-Hans offline route in %v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "重试"); !ok {
		t.Fatalf("missing zh-Hans Retry button in %v", tt.Texts())
	}
	saveDevicesTestPNG(t, tt.Image(), "retry-continues-zh.png")

	a.prefs.Interface.Language = "en"
	tt.Frame()
	if !tt.HasText("https://10.0.0.231:8421") {
		t.Fatalf("missing en offline route in %v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "Retry"); !ok {
		t.Fatalf("missing en Retry button in %v", tt.Texts())
	}
	saveDevicesTestPNG(t, tt.Image(), "retry-continues-en.png")
}

func TestDevicesNetworkP2PAndRelayViews(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Motion = int(motionOff)
	a.motion = int(motionOff)
	a.server.connected = true
	a.server.draftReady = true
	a.server.advancedOpen = true
	a.server.draft = kongd.ServerSettings{
		LANEnabled:    true,
		P2PEnabled:    true,
		RelayURL:      "kong-relay://tok@relay.example.com:8443",
		TailscaleMode: "off",
	}
	a.server.status = kongd.ServerStatus{
		HostID:    "hostid:localmac",
		HostLabel: "MacBook Pro",
		Settings:  a.server.draft,
		Network: kongd.NetworkStatus{
			LANAddresses:       []string{"https://192.168.1.20:8421"},
			P2PEnabled:         true,
			IrohEndpointID:     strings.Repeat("ab", 32),
			IrohRelayURL:       "https://usw1-1.relay.n0.iroh.link.",
			IrohRelayConnected: true,
			P2PAddresses:       []string{"p2p://" + strings.Repeat("ab", 32)},
			RelayState:         "connected",
		},
	}

	recP2P := kongd.HostRecord{
		ID:        "host:home-mac",
		HostID:    "hostid:homemac",
		Label:     "Home Studio",
		Endpoints: []string{"https://192.168.1.50:8421", "p2p://" + strings.Repeat("cd", 32)},
		Source:    "icloud",
	}
	recP2PRelay := kongd.HostRecord{
		ID:        "host:travel-mac",
		HostID:    "hostid:travelmac",
		Label:     "Travel Air",
		Endpoints: []string{"p2p://" + strings.Repeat("ef", 32)},
		Source:    "icloud",
	}
	recRelay := kongd.HostRecord{
		ID:        "host:office-mac",
		HostID:    "hostid:officemac",
		Label:     "Office Mini",
		Endpoints: []string{"relay://officemac"},
		Source:    "icloud",
	}
	a.hub.mu.Lock()
	a.hub.hosts = []kongd.HostRecord{recP2P, recP2PRelay, recRelay}
	a.hub.conns[recP2P.ID] = &serverConnState{
		record:         recP2P,
		connected:      true,
		activeRouteIdx: 1,
		activeEndpoint: recP2P.Endpoints[1],
		transportKind:  "p2p",
		irohPathKind:   "direct",
		rttMs:          24,
	}
	a.hub.conns[recP2PRelay.ID] = &serverConnState{
		record:         recP2PRelay,
		connected:      true,
		activeRouteIdx: 0,
		activeEndpoint: recP2PRelay.Endpoints[0],
		transportKind:  "p2p",
		irohPathKind:   "relay",
		rttMs:          52,
	}
	a.hub.conns[recRelay.ID] = &serverConnState{
		record:         recRelay,
		connected:      true,
		activeRouteIdx: 0,
		activeEndpoint: "relay://officemac",
		transportKind:  "relay",
		rttMs:          68,
	}
	a.hub.mu.Unlock()

	tt := testpreview.NewTester(t, a.settingsView, 893, 1460)
	for _, want := range []string{
		"跨网直连 (P2P)",
		"Iroh 已就绪 · usw1-1.relay.n0.iroh.link",
		"P2P 直连",
		"P2P 中继",
		"中继",
		"自定义 Iroh 中继（可选）",
		"自建中继（可选）",
		"已连接自建中继",
		"复制部署命令",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing zh-Hans P2P/Relay UI text %q in %v", want, tt.Texts())
		}
	}
	saveDevicesTestPNG(t, tt.Image(), "p2p-and-relay-zh.png")

	a.prefs.Interface.Language = "en"
	tt.Frame()
	for _, want := range []string{
		"Cross-Network Direct (P2P)",
		"Iroh ready · usw1-1.relay.n0.iroh.link",
		"P2P Direct",
		"P2P Relay",
		"Relay",
		"Custom Iroh Relay (Optional)",
		"Self-Hosted Relay (Optional)",
		"Connected to self-hosted relay",
		"Copy VPS Cmd",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing en P2P/Relay UI text %q in %v", want, tt.Texts())
		}
	}
	saveDevicesTestPNG(t, tt.Image(), "p2p-and-relay-en.png")
}

func TestDevicesNetworkWaitingKeychainHint(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Motion = int(motionOff)
	a.motion = int(motionOff)
	a.server.connected = true

	rec := kongd.HostRecord{
		ID:        "h-kc-wait",
		HostID:    "host-kc-wait",
		Label:     "Mac Mini",
		Endpoints: []string{"p2p://macmini"},
		Token:     "", // missing Keychain secret!
		Source:    "icloud",
	}
	a.hub.mu.Lock()
	a.hub.hosts = []kongd.HostRecord{rec}
	a.hub.conns[rec.ID] = &serverConnState{
		record:         rec,
		connected:      false,
		activeRouteIdx: -1,
		lastErr:        "p2p connection requires a paired host token",
	}
	a.hub.mu.Unlock()

	tt := testpreview.NewTester(t, a.settingsView, 893, 960)
	if !tt.HasText("等待 Kong 配对密钥 · p2p://macmini") {
		t.Fatalf("missing zh-Hans waiting-keychain status in %v", tt.Texts())
	}
	saveDevicesTestPNG(t, tt.Image(), "waiting-keychain-zh.png")

	a.prefs.Interface.Language = "en"
	tt.Frame()
	if !tt.HasText("Waiting for Kong pairing credential · p2p://macmini") {
		t.Fatalf("missing en waiting-keychain status in %v", tt.Texts())
	}
	saveDevicesTestPNG(t, tt.Image(), "waiting-keychain-en.png")
}

func TestDevicesNetworkRegistryNoRouteStatus(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Motion = int(motionOff)
	a.motion = int(motionOff)
	a.server.connected = true

	rec := kongd.HostRecord{
		ID:                  "host:no-route",
		HostID:              "hostid:no-route",
		Label:               "无线路设备",
		Source:              "icloud",
		RegistryManaged:     true,
		TransportSelections: []string{"tailscale"},
	}
	a.hub.mu.Lock()
	a.hub.hosts = []kongd.HostRecord{rec}
	a.hub.conns[rec.ID] = &serverConnState{
		record:         rec,
		activeRouteIdx: -1,
	}
	a.hub.mu.Unlock()

	tt := testpreview.NewTester(t, a.settingsView, 893, 960)
	if !tt.HasText("没有可用注册线路") {
		t.Fatalf("missing registry no-route status in %v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "连接方式"); !ok {
		t.Fatalf("missing connection-method editor action in %v", tt.Texts())
	}
	saveDevicesTestPNG(t, tt.Image(), "registry-no-route-zh.png")
}

func TestCloudImportEditorKeepsRevokedSelectedTransport(t *testing.T) {
	target := kongd.DiscoveredHost{
		Endpoints: []string{
			"https://10.0.0.8:8421",
			"https://100.64.0.8:8421",
			"p2p://peer",
			"relay://peer",
		},
	}
	choices := cloudImportTransportChoices(target, []string{"tailscale", "lan", "tailscale", "relay"})
	if !reflect.DeepEqual(choices, []string{"lan", "tailscale", "p2p", "relay"}) {
		t.Fatalf("connection method choices = %v, want [lan tailscale p2p relay]", choices)
	}
}

func TestDevicesNetworkDiscoveryShowsSourceAndEveryRegisteredMethod(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Motion = int(motionOff)
	a.motion = int(motionOff)
	a.server.connected = true
	a.remoteHostsUI.discoverDone = true
	a.remoteHostsUI.discovered = []kongd.DiscoveredHost{
		{
			HostID:    "hostid:remote-a",
			Label:     "kong-dev-remote",
			Endpoints: []string{"https://192.168.32.28:8421", "https://dev-remote.ts.example.net", "https://100.64.0.3:8421", "p2p://remote-a", "relay://remote-a"},
			Source:    "icloud",
			Token:     "token-a",
			RelayURL:  "kong-relay://relay-secret@relay.example:8443",
		},
		{
			HostID:    "hostid:remote-b",
			Label:     "kong-dev-remote",
			Endpoints: []string{"https://192.168.32.28:63274"},
			Source:    "icloud",
		},
		{
			HostID:    "hostid:game",
			Label:     "kong-game",
			Endpoints: []string{"https://10.0.0.231:8421"},
			Source:    "lan",
		},
	}

	for i, host := range a.remoteHostsUI.discovered {
		got := cloudImportTransportChoices(host, nil)
		if i == 0 && !reflect.DeepEqual(got, []string{"lan", "tailscale", "p2p", "relay"}) {
			t.Fatalf("multi-address methods = %v", got)
		}
		if i == 1 && !reflect.DeepEqual(got, []string{"lan"}) {
			t.Fatalf("same-name second HostID methods = %v", got)
		}
	}

	tt := testpreview.NewTester(t, a.settingsView, 893, 1000)
	for _, want := range []string{
		"dev-remote",
		"iCloud",
		"局域网 · Tailscale · P2P 直连 · 中继",
		"game",
		"局域网",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing discovery source/method text %q in %v", want, tt.Texts())
		}
	}
	iCloudCount := 0
	remoteNameCount := 0
	for _, text := range tt.Texts() {
		switch text {
		case "iCloud":
			iCloudCount++
		case "dev-remote":
			remoteNameCount++
		}
	}
	if iCloudCount < 2 || remoteNameCount < 2 {
		t.Fatalf("same-name HostIDs or iCloud source label were collapsed: iCloud=%d name=%d texts=%v", iCloudCount, remoteNameCount, tt.Texts())
	}
	saveDevicesTestPNG(t, tt.Image(), "discovery-methods-list-zh.png")

	a.openCloudImportDialog(a.remoteHostsUI.discovered[0])
	tt.Frame()
	for _, want := range []string{"局域网", "Tailscale", "P2P 直连", "中继"} {
		if !tt.HasText(want) {
			t.Fatalf("import dialog did not reuse discovery methods, missing %q in %v", want, tt.Texts())
		}
	}
	saveDevicesTestPNG(t, tt.Image(), "discovery-methods-zh.png")
}

func TestDevicesNetworkDiscoveryMergesLANIntoCloudIdentity(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	lan := []kongd.DiscoveredHost{{
		HostID:          "hostid:remote-a",
		Label:           "kong-dev-remote",
		Endpoints:       []string{"https://192.168.32.28:8421"},
		Source:          "lan",
		RequiresPairing: true,
	}}
	cloud := []kongd.DiscoveredHost{{
		HostID:    "hostid:remote-a",
		Label:     "kong-dev-remote",
		Endpoints: []string{"https://dev-remote.ts.example.net", "p2p://remote-a", "relay://remote-a"},
		Source:    "icloud",
		Token:     "registry-access-token",
		RecordID:  "/registry/remote-a",
		RelayURL:  "kong-relay://relay-secret@relay.example:8443",
	}}

	merged := kongd.MergeDiscoveredHosts("", nil, lan, cloud)
	if len(merged) != 1 {
		t.Fatalf("merged discovery = %+v, want one host", merged)
	}
	if merged[0].Source != "icloud" || merged[0].RequiresPairing {
		t.Fatalf("merged discovery = %+v, want iCloud metadata without pairing", merged[0])
	}

	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Motion = int(motionOff)
	a.motion = int(motionOff)
	a.server.connected = true
	a.remoteHostsUI.discoverDone = true
	a.remoteHostsUI.discovered = merged

	tt := testpreview.NewTester(t, a.settingsView, 893, 700)
	for _, want := range []string{"dev-remote", "iCloud", "引入"} {
		if !tt.HasText(want) {
			t.Fatalf("missing merged discovery text %q in %v", want, tt.Texts())
		}
	}
	for _, unwanted := range []string{"局域网发现", "输入配对码…"} {
		if tt.HasText(unwanted) {
			t.Fatalf("merged cloud identity rendered stale LAN action %q in %v", unwanted, tt.Texts())
		}
	}
}

func TestDevicesSettingsPairedClientsShowDeviceNames(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Motion = int(motionOff)
	a.motion = int(motionOff)
	a.server.connected = true
	a.hub.mu.Lock()
	a.hub.pairedClients = []kongd.PairedClientSummary{
		{
			ID:                 "pc-1",
			Label:              "MacBook Pro",
			ICloudPeerID:       "client:1111",
			CreatedAt:          time.Date(2026, 11, 20, 23, 42, 0, 0, time.Local),
			HostScreenView:     true,
			HostDesktopControl: true,
		},
		{
			ID:                 "pc-2",
			Label:              "iPhone",
			ICloudPeerID:       "client:2222",
			CreatedAt:          time.Date(2026, 11, 19, 10, 47, 0, 0, time.Local),
			HostScreenView:     true,
			HostDesktopControl: false,
		},
	}
	a.hub.mu.Unlock()

	tt := ui.NewTester(func(c *ui.Context) {
		p := uiColors(false)
		ui.Column(c).Fill().Background(p.Canvas).Padding(16).Children(func() {
			a.devicesSettings(c, p, ui.Hex("#ffffff"))
		})
	}, 893, 1400)
	for _, want := range []string{"已配对的网页与移动设备", "MacBook Pro", "iPhone"} {
		if !tt.HasText(want) {
			t.Fatalf("missing paired device text %q in %v", want, tt.Texts())
		}
	}
	if tt.HasText("同一 iCloud 设备") {
		t.Fatalf("expected real device names instead of generic iCloud label; texts=%v", tt.Texts())
	}
}
