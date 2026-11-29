package main

import (
	"context"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"iter"
	settingsui "kong/internal/ui/settings"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/skip2/go-qrcode"

	"kong/internal/applecloud"
	"kong/internal/daemonctl"
	"kong/internal/kongd"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/testpreview"
	"kong/internal/transport/p2p"
	"kong/internal/ui/kit"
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

func TestMobileRemoteDevicePageMarksCurrentNodeInMyDevices(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	a := newApp()
	mobile := false
	a.compactNavB.platformDesktopOverride = &mobile
	defer func() { a.compactNavB.platformDesktopOverride = nil }()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)
	a.server.connected = true
	a.server.status = kongproto.ServerStatus{Running: true, Version: kongproto.Version, HostID: "hostid:phone"}

	dev := kongproto.HostRecord{
		ID: "host:dev", HostID: "hostid:dev", Label: "dev",
		Endpoints: []string{"p2p://dev"}, Source: "icloud", RegistryManaged: true,
	}
	devRemote := kongproto.HostRecord{
		ID: "host:dev-remote", HostID: "hostid:dev-remote", Label: "dev-remote",
		Endpoints: []string{"https://192.168.32.28:8421"}, Source: "icloud", RegistryManaged: true,
	}
	a.gw.mu.Lock()
	a.gw.hosts = []kongproto.HostRecord{dev, devRemote}
	a.gw.mu.Unlock()

	view := func(c *ui.Context) {
		p := kit.Colors(false)
		ui.Column(c).Fill().Background(p.Canvas).Padding(16).Children(func() {
			a.devicesSettings(c, p, ui.Hex("#ffffff"))
		})
	}
	tt := testpreview.NewTester(t, view, 390, 1600)
	currentRowLabel := func() (string, int) {
		texts := tt.Texts()
		count := 0
		label := ""
		for i, text := range texts {
			if text != "Current node" {
				continue
			}
			count++
			if i > 0 {
				label = texts[i-1]
			}
		}
		return label, count
	}

	// The page is configuring dev, so its row in My Devices must be labelled as
	// the current node instead of reading like a separately discovered device.
	a.selectSettingsTargetDevice(dev.ID)
	a.settings.Navigate(settingsui.CategoryIndex("devices"))
	tt.Frame()
	for _, want := range []string{"My Devices", "dev", "dev-remote"} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q in %v", want, tt.Texts())
		}
	}
	if label, got := currentRowLabel(); got != 1 || label != "dev" {
		t.Fatalf("expected exactly one Current node badge on the dev row, got label=%q count=%d in %v", label, got, tt.Texts())
	}
	if !a.isCurrentSettingsDevice(kongproto.HostRecord{HostID: dev.HostID}) {
		t.Fatal("expected the current node to match by host ID as well as record ID")
	}
	if a.isCurrentSettingsDevice(devRemote) {
		t.Fatal("dev-remote must not be treated as the current node while dev is selected")
	}
	saveDevicesTestPNG(t, tt.Image(), "devices-current-node-badge-mobile.png")

	// Switching the target moves the badge to the newly selected node.
	a.selectSettingsTargetDevice(devRemote.ID)
	tt.Frame()
	if label, got := currentRowLabel(); got != 1 || label != "dev-remote" {
		t.Fatalf("expected exactly one Current node badge on the dev-remote row, got label=%q count=%d in %v", label, got, tt.Texts())
	}
	for _, want := range []string{"dev", "dev-remote"} {
		if !tt.HasText(want) {
			t.Fatalf("missing %q after switching the node in %v", want, tt.Texts())
		}
	}

	a.prefs.Interface.Language = "zh-Hans"
	a.selectSettingsTargetDevice(dev.ID)
	tt.Frame()
	if !tt.HasText("当前节点") {
		t.Fatalf("missing zh-Hans current node badge in %v", tt.Texts())
	}
	saveDevicesTestPNG(t, tt.Image(), "devices-current-node-badge-mobile-zh.png")
}

func TestDevicesNetworkUnifiedPageLocalesICloudAndMobile(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	// Verify legacy "remote" category was cleanly removed and "devices" represents Devices & Network.
	for _, cat := range settingsui.Categories {
		if cat.ID == "remote" {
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
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)
	a.server.connected = true
	a.server.status = kongproto.ServerStatus{
		Running:     true,
		Version:     kongproto.Version,
		APIRevision: kongproto.APIRevision,
		Settings: kongproto.ServerSettings{
			LANEnabled:       true,
			TailscaleEnabled: true,
			TailscaleMode:    "auto",
			Hostname:         "office-mac",
			Serve:            true,
			RestrictAccount:  true,
		},
		Network: kongproto.NetworkStatus{
			SignedIn:            true,
			ActiveTailscaleMode: "tailscaled",
			LoginName:           "owner@example.com",
			DNSName:             "office-mac.tail123.ts.net",
			Address:             "https://office-mac.tail123.ts.net",
			LANAddresses:        []string{"https://192.168.1.20:8421"},
		},
	}
	a.server.prefsSync.draft = a.server.status.Settings
	a.subsystems.cloudMesh.mu.Lock()
	a.subsystems.cloudMesh.status = applecloud.AccountStatus{State: "available", ContainerID: "iCloud.app.kong"}
	a.subsystems.cloudMesh.mu.Unlock()
	a.settings.Navigate(settingsui.CategoryIndex("devices"))

	// Desktop English main view
	tt := testpreview.NewTester(t, a.settingsView, 893, 1400)
	for _, want := range []string{
		"Devices & Network",
		"This Mac",
		"iCloud Auto-Mesh",
		"Synced across your Apple Account",
		"Sync Now",
		"Tailscale",
		"Using system Tailscale",
		"My Devices",
		"Paste Pairing Token",
		"Pair New Device…",
		"Network & Sharing",
		"Advanced",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing desktop en text %q in %v", want, tt.Texts())
		}
	}
	saveDevicesTestPNG(t, tt.Image(), "devices-network-en.png")

	// Drill into Network Advanced subpage and verify LAN/Relays/Private Discovery.
	a.settings.NavigateSubpage("network_advanced")
	tt.Frame()
	for _, want := range []string{
		"Local Network (LAN)",
		"Listening on https://192.168.1.20:8421",
		"Custom Iroh Relay (Optional)",
		"Private Discovery Only",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing desktop en network_advanced text %q in %v", want, tt.Texts())
		}
	}
	a.settings.Navigate(settingsui.CategoryIndex("devices"))
	tt.Frame()

	// Switch to unprovisioned iCloud state -> graceful fallback copy.
	a.subsystems.cloudMesh.mu.Lock()
	a.subsystems.cloudMesh.status = applecloud.AccountStatus{State: "not_provisioned"}
	a.subsystems.cloudMesh.mu.Unlock()
	tt.Frame()
	if !tt.HasText("Unavailable in unprovisioned build (LAN & Tailscale pairing active)") {
		t.Fatalf("missing not_provisioned fallback text in %v", tt.Texts())
	}

	// Switch to zh-Hans on desktop
	a.subsystems.cloudMesh.mu.Lock()
	a.subsystems.cloudMesh.status = applecloud.AccountStatus{State: "available", ContainerID: "iCloud.app.kong"}
	a.subsystems.cloudMesh.mu.Unlock()
	a.prefs.Interface.Language = "zh-Hans"
	tt.Frame()
	for _, want := range []string{
		"设备与网络",
		"本机服务",
		"iCloud 自动组网",
		"已复用系统 Tailscale",
		"我的设备",
		"粘贴配对口令",
		"配对新设备…",
		"高级选项",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing desktop zh-Hans text %q in %v", want, tt.Texts())
		}
	}
	saveDevicesTestPNG(t, tt.Image(), "devices-network-zh.png")

	a.settings.NavigateSubpage("network_advanced")
	tt.Frame()
	for _, want := range []string{"局域网直连", "仅使用私有发现"} {
		if !tt.HasText(want) {
			t.Fatalf("missing desktop zh-Hans network_advanced text %q in %v", want, tt.Texts())
		}
	}
	a.settings.Navigate(settingsui.CategoryIndex("devices"))
	tt.Frame()

	// Settle with Animation Style: Off -> 0 pending frames when idle.
	tt.Frame()
	if tt.FramePending() {
		t.Fatal("expected zero pending frames when idle under Animation Style: Off")
	}

	// Disconnected mobile Devices & Network view (390x844): omits server controls while offline, shows Current Ingress + iCloud/P2P + My Devices + Advanced drill row.
	mobile := false
	a.compactNavB.platformDesktopOverride = &mobile
	defer func() { a.compactNavB.platformDesktopOverride = nil }()
	a.server.connected = false
	a.prefs.Interface.Language = "en"
	ttMobile := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(false)
		ui.Column(c).Fill().Background(p.Canvas).Padding(16).Children(func() {
			a.devicesSettings(c, p, ui.Hex("#ffffff"))
		})
	}, 390, 960)
	for _, want := range []string{"This Device", "iCloud Auto-Mesh", "Cross-Network Direct (P2P)", "My Devices", "Paste Pairing Token", "Advanced"} {
		if !ttMobile.HasText(want) {
			t.Fatalf("missing mobile Devices & Network text %q in %v", want, ttMobile.Texts())
		}
	}
	for _, desktopOnly := range []string{"This Mac", "Tailscale", "Pair New Device…"} {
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
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)
	a.server.connected = true
	a.subsystems.remoteHostsUI.disc.discoverDone = true
	a.subsystems.remoteHostsUI.disc.discovered = []kongproto.DiscoveredHost{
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

	rec := kongproto.HostRecord{
		ID:                  "h-icloud-1",
		HostID:              "host-icloud-1",
		Label:               "Studio Mac",
		Endpoints:           []string{"https://192.168.1.20:8421", "https://office-mac.tail123.ts.net"},
		Source:              "icloud",
		RegistryManaged:     true,
		TransportSelections: []string{"lan", "tailscale"},
	}
	a.gw.mu.Lock()
	a.gw.hosts = []kongproto.HostRecord{rec}
	a.gw.nodes[rec.ID] = &meshNodeState{serverConnState: serverConnState{
		record:         rec,
		connected:      true,
		activeEndpoint: "https://office-mac.tail123.ts.net",
		rttMs:          18,
		transportKind:  "tailscale",
		routes: []endpointRouteState{
			{Endpoint: "https://office-mac.tail123.ts.net", Transport: "tailscale", Active: true, RTTMs: 18},
			{Endpoint: "https://192.168.1.20:8421", Transport: "lan", Active: false, LastErr: "connection refused"},
		},
	}}
	a.gw.mu.Unlock()

	a.settings.Navigate(settingsui.CategoryIndex("devices"))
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
	if !a.subsystems.remoteHostsUI.pinCloud.cloudImportOpen || a.subsystems.remoteHostsUI.pinCloud.cloudImportTarget.RecordID != rec.ID {
		t.Fatalf("connection-method editor did not open for %s: %+v", rec.ID, a.subsystems.remoteHostsUI.pinCloud.cloudImportTarget)
	}
	if !a.subsystems.remoteHostsUI.pinCloud.cloudImportSelections["lan"] || !a.subsystems.remoteHostsUI.pinCloud.cloudImportSelections["tailscale"] {
		t.Fatalf("connection-method editor lost selections: %+v", a.subsystems.remoteHostsUI.pinCloud.cloudImportSelections)
	}
	for _, want := range []string{"选择这台设备允许通过哪些已注册线路连接 Studio Mac。", "局域网", "Tailscale"} {
		if !tt.HasText(want) {
			t.Fatalf("missing connection-method editor text %q in %v", want, tt.Texts())
		}
	}
	saveDevicesTestPNG(t, tt.Image(), "connection-methods-zh.png")
	a.subsystems.remoteHostsUI.pinCloud.cloudImportOpen = false
	tt.Frame()

	// Open 6-digit PIN modal via discovered LAN host button.
	if err := tt.Click("输入配对码…"); err != nil {
		t.Fatalf("click Pair with PIN…: %v", err)
	}
	if !a.subsystems.remoteHostsUI.pinCloud.pinModalOpen || !tt.HasText("输入 6 位配对码") {
		t.Fatalf("expected PIN modal to open: open=%v texts=%v", a.subsystems.remoteHostsUI.pinCloud.pinModalOpen, tt.Texts())
	}
	submitBtn, ok := tt.AccessByRole(ui.RoleButton, "配对并连接")
	if !ok || !submitBtn.Disabled {
		t.Fatalf("expected submit button disabled before 6 digits, got %+v ok=%v", submitBtn, ok)
	}
	a.subsystems.remoteHostsUI.pinCloud.pinModalInput = "654321"
	tt.Frame()
	submitBtn, ok = tt.AccessByRole(ui.RoleButton, "配对并连接")
	if !ok || submitBtn.Disabled {
		t.Fatalf("expected submit button enabled for 6 digits, got %+v ok=%v", submitBtn, ok)
	}
	saveDevicesTestPNG(t, tt.Image(), "pin-modal-zh.png")

	// Render Pairing modal English snapshot too if KONG_RENDER_DIR set.
	a.subsystems.remoteHostsUI.pinCloud.pinModalOpen = false
	a.prefs.Interface.Language = "en"
	if code, err := qrcode.New("kong://pair?b=snapshot", qrcode.Medium); err == nil {
		a.server.pairModal.pairing = kongproto.PairingInfo{
			Code:      "kong://pair?b=snapshot",
			PIN:       "482913",
			ExpiresAt: time.Now().Add(4*time.Minute + 35*time.Second),
		}
		a.server.pairModal.qr = ui.NewBitmap(code.Image(448))
		a.server.pairModal.pairOpen = true
		tt.Frame()
		saveDevicesTestPNG(t, tt.Image(), "pairing-modal-en.png")
	}
}

func TestDevicesNetworkTrackScrollThreeInputs(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)
	a.server.connected = true
	a.subsystems.remoteHostsUI.disc.routesExpanded = map[string]bool{"h-scroll-1": true}
	a.gw.hosts = []kongproto.HostRecord{
		{ID: "h-scroll-1", HostID: "hs1", Label: "Alpha", Endpoints: []string{"https://alpha.ts.net", "https://192.168.1.2:8421"}, Source: "icloud"},
		{ID: "h-scroll-2", HostID: "hs2", Label: "Beta", Endpoints: []string{"https://beta.ts.net"}, Source: "lan"},
	}

	a.settings.Navigate(settingsui.CategoryIndex("devices"))
	tt := testpreview.NewTester(t, a.settingsView, 893, 520)
	tt.Frame()
	if a.server.scroll.MaxY <= 120 {
		t.Fatalf("expected compact window to make Devices & Network scrollable, got MaxY=%v", a.server.scroll.MaxY)
	}
	heading, ok := tt.Find("Kong Server")
	if !ok {
		t.Fatal("missing Kong Server card in Devices & Network")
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
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)
	a.server.connected = true

	rec := kongproto.HostRecord{
		ID:        "h-offline-1",
		HostID:    "host-offline-1",
		Label:     "kong-game",
		Endpoints: []string{"https://10.0.0.231:8421"},
		Token:     "paired-secret-token",
		Source:    "icloud",
	}
	a.gw.mu.Lock()
	a.gw.hosts = []kongproto.HostRecord{rec}
	a.gw.nodes[rec.ID] = &meshNodeState{serverConnState: serverConnState{
		record:     rec,
		connected:  false,
		connecting: false,
		lastErr:    "dial tcp 10.0.0.231:8421: i/o timeout",
	}}
	a.gw.mu.Unlock()

	a.settings.Navigate(settingsui.CategoryIndex("devices"))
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
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)
	a.server.connected = true
	a.server.prefsSync.draftReady = true
	a.server.prefsSync.draft = kongproto.ServerSettings{
		LANEnabled:    true,
		P2PEnabled:    true,
		RelayURL:      "kong-relay://tok@relay.example.com:8443",
		TailscaleMode: "off",
	}
	a.server.status = kongproto.ServerStatus{
		HostID:    "hostid:localmac",
		HostLabel: "MacBook Pro",
		Settings:  a.server.prefsSync.draft,
		Network: kongproto.NetworkStatus{
			LANAddresses:       []string{"https://192.168.1.20:8421"},
			P2PEnabled:         true,
			IrohEndpointID:     strings.Repeat("ab", 32),
			IrohRelayURL:       "https://usw1-1.relay.n0.iroh.link.",
			IrohRelayConnected: true,
			P2PAddresses:       []string{"p2p://" + strings.Repeat("ab", 32)},
			RelayState:         "connected",
		},
	}

	recP2P := kongproto.HostRecord{
		ID:        "host:home-mac",
		HostID:    "hostid:homemac",
		Label:     "Home Studio",
		Endpoints: []string{"https://192.168.1.50:8421", "p2p://" + strings.Repeat("cd", 32)},
		Source:    "icloud",
	}
	recP2PRelay := kongproto.HostRecord{
		ID:        "host:travel-mac",
		HostID:    "hostid:travelmac",
		Label:     "Travel Air",
		Endpoints: []string{"p2p://" + strings.Repeat("ef", 32)},
		Source:    "icloud",
	}
	recRelay := kongproto.HostRecord{
		ID:        "host:office-mac",
		HostID:    "hostid:officemac",
		Label:     "Office Mini",
		Endpoints: []string{"relay://officemac"},
		Source:    "icloud",
	}
	a.gw.mu.Lock()
	a.gw.hosts = []kongproto.HostRecord{recP2P, recP2PRelay, recRelay}
	a.gw.nodes[recP2P.ID] = &meshNodeState{serverConnState: serverConnState{
		record:         recP2P,
		connected:      true,
		activeEndpoint: recP2P.Endpoints[1],
		transportKind:  "p2p",
		irohPathKind:   "direct",
		rttMs:          24,
	}}
	a.gw.nodes[recP2PRelay.ID] = &meshNodeState{serverConnState: serverConnState{
		record:         recP2PRelay,
		connected:      true,
		activeEndpoint: recP2PRelay.Endpoints[0],
		transportKind:  "p2p",
		irohPathKind:   "relay",
		rttMs:          52,
	}}
	a.gw.nodes[recRelay.ID] = &meshNodeState{serverConnState: serverConnState{
		record:         recRelay,
		connected:      true,
		activeEndpoint: "relay://officemac",
		transportKind:  "relay",
		rttMs:          68,
	}}
	a.gw.mu.Unlock()

	a.settings.Navigate(settingsui.CategoryIndex("devices"))
	tt := testpreview.NewTester(t, a.settingsView, 893, 1800)
	for _, want := range []string{
		"P2P 直连",
		"P2P 中继",
		"中继",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing zh-Hans P2P/Relay route badge %q in %v", want, tt.Texts())
		}
	}
	a.settings.NavigateSubpage("network_advanced")
	tt.Frame()
	for _, want := range []string{
		"跨网直连 (P2P)",
		"Iroh 已就绪 · usw1-1.relay.n0.iroh.link",
		"自定义 Iroh 中继（可选）",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing zh-Hans P2P/Relay advanced text %q in %v", want, tt.Texts())
		}
	}
	saveDevicesTestPNG(t, tt.Image(), "p2p-and-relay-zh.png")

	a.prefs.Interface.Language = "en"
	a.settings.Navigate(settingsui.CategoryIndex("devices"))
	tt.Frame()
	for _, want := range []string{
		"P2P Direct",
		"P2P Relay",
		"Relay",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing en P2P/Relay route badge %q in %v", want, tt.Texts())
		}
	}
	a.settings.NavigateSubpage("network_advanced")
	tt.Frame()
	for _, want := range []string{
		"Cross-Network Direct (P2P)",
		"Iroh ready · usw1-1.relay.n0.iroh.link",
		"Custom Iroh Relay (Optional)",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing en P2P/Relay advanced text %q in %v", want, tt.Texts())
		}
	}
	saveDevicesTestPNG(t, tt.Image(), "p2p-and-relay-en.png")
}

func TestDevicesNetworkP2PDiagnosticsUI(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)
	a.server.connected = true
	a.server.prefsSync.draftReady = true
	a.server.prefsSync.draft = kongproto.ServerSettings{
		LANEnabled:    true,
		P2PEnabled:    true,
		TailscaleMode: "off",
	}
	a.server.status = kongproto.ServerStatus{
		HostID:    "hostid:localmac",
		HostLabel: "MacBook Pro",
		Settings:  a.server.prefsSync.draft,
		Network: kongproto.NetworkStatus{
			LANAddresses:       []string{"https://192.168.1.20:8421"},
			P2PEnabled:         true,
			IrohEndpointID:     strings.Repeat("ab", 32),
			IrohRelayURL:       "https://usw1-1.relay.n0.iroh.link.",
			IrohDirectAddrs:    []string{"192.168.1.20:56607", "198.18.0.1:56607"},
			IrohHasPublicAddr:  false,
			IrohFakeIPTUN:      true,
			IrohRelayConnected: true,
			P2PAddresses:       []string{"p2p://" + strings.Repeat("ab", 32)},
		},
	}
	a.server.p2pDiag.p2pProbe = p2p.ProbeResult{
		IrohEndpointID:    strings.Repeat("ab", 32),
		IrohRelayURL:      "https://usw1-1.relay.n0.iroh.link.",
		RelayConnected:    true,
		FakeIPTUNDetected: true,
		HolePunchReady:    false,
		RelayProbes: []p2p.RelayProbeResult{
			{URL: "https://relay-cn.example.com/", Reachable: true, RTTMs: 24, ResolvedIP: "114.114.114.114"},
			{URL: "https://usw1-1.relay.n0.iroh.link/", Reachable: true, RTTMs: 560, ResolvedIP: "198.18.0.30", FakeIP: true},
		},
	}

	a.settings.Navigate(settingsui.CategoryIndex("devices"))
	a.settings.NavigateSubpage("network_advanced")
	tt := testpreview.NewTester(t, a.settingsView, 893, 1800)
	for _, want := range []string{
		"检测到 Fake-IP TUN (198.18.x.x)",
		"仅中继 · relay-cn.example.com 24ms · usw1-1.relay.n0.iroh.link 560ms (Fake-IP)",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing zh-Hans P2P diagnostics text %q in %v", want, tt.Texts())
		}
	}

	a.prefs.Interface.Language = "en"
	tt.Frame()
	for _, want := range []string{
		"Fake-IP TUN (198.18.x.x) detected",
		"Relay only · relay-cn.example.com 24ms · usw1-1.relay.n0.iroh.link 560ms (Fake-IP)",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing en P2P diagnostics text %q in %v", want, tt.Texts())
		}
	}
}

func TestP2PDiagnosticsModalShowsVerdictRelaysAndRemotePeers(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)
	a.server.connected = true
	a.server.prefsSync.draftReady = true
	a.server.p2pDiag.p2pDiagOpen = true
	a.server.prefsSync.draft = kongproto.ServerSettings{
		LANEnabled: true,
		P2PEnabled: true,
	}
	a.server.status = kongproto.ServerStatus{
		HostID:    "hostid:localmac",
		HostLabel: "kong-dev",
		Settings:  a.server.prefsSync.draft,
		Network: kongproto.NetworkStatus{
			P2PEnabled:         true,
			IrohEndpointID:     strings.Repeat("ab", 32),
			IrohRelayURL:       "https://usw1-1.relay.n0.iroh.link./",
			IrohDirectAddrs:    []string{"192.168.199.179:56607", "198.18.0.1:56607"},
			IrohHasPublicAddr:  false,
			IrohFakeIPTUN:      true,
			IrohRelayConnected: true,
			P2PAddresses:       []string{"p2p://" + strings.Repeat("ab", 32)},
		},
	}
	a.server.p2pDiag.p2pProbe = p2p.ProbeResult{
		IrohEndpointID:    strings.Repeat("ab", 32),
		IrohRelayURL:      "https://usw1-1.relay.n0.iroh.link./",
		RelayConnected:    true,
		DirectAddrs:       []string{"192.168.199.179:56607", "198.18.0.1:56607"},
		FakeIPTUNDetected: true,
		HolePunchReady:    false,
		Warnings:          []string{p2p.WarnFakeIPTUNBlockingQAD, p2p.WarnHighRelayLatency},
		RelayProbes: []p2p.RelayProbeResult{
			{URL: "https://aps1-1.relay.n0.iroh.link/", Reachable: true, RTTMs: 1372, ResolvedIP: "198.18.0.26", FakeIP: true},
			{URL: "https://usw1-1.relay.n0.iroh.link/", Reachable: true, RTTMs: 560, ResolvedIP: "198.18.0.30", FakeIP: true},
		},
	}

	rec117 := kongproto.HostRecord{
		ID:              "host:x1177",
		HostID:          "hostid:x1177",
		Label:           "kong-lab-pc-01",
		Endpoints:       []string{"p2p://" + strings.Repeat("cd", 32)},
		IrohRelayURL:    "https://usw1-1.relay.n0.iroh.link./",
		IrohDirectAddrs: []string{"10.0.0.231:62155", "198.18.0.1:62155"},
		Source:          "icloud",
	}
	a.gw.mu.Lock()
	a.gw.hosts = []kongproto.HostRecord{rec117}
	a.gw.nodes[rec117.ID] = &meshNodeState{serverConnState: serverConnState{
		record:               rec117,
		connected:            true,
		transportKind:        "p2p",
		irohPathKind:         "relay",
		rttMs:                481,
		disconnectCount:      4,
		lastDisconnectReason: "keepalive timeout",
	}}
	a.gw.mu.Unlock()

	a.settings.Navigate(settingsui.CategoryIndex("devices"))
	tt := testpreview.NewTester(t, a.settingsView, 920, 820)
	for _, want := range []string{
		"P2P 连接诊断",
		"检测到 Fake-IP TUN (198.18.x.x) 阻断了 UDP 打洞",
		"复制代理旁路规则",
		"中继测速与 DNS",
		"远端 P2P 主机链路",
		"lab-pc-01",
		"P2P 中继",
		"481 ms",
		"对端同样存在 Fake-IP TUN（无公网 UDP）",
		"已断连 4 次 · 最近：keepalive timeout",
		"复制诊断报告",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing zh-Hans P2P diag modal text %q in %v", want, tt.Texts())
		}
	}
	saveDevicesTestPNG(t, tt.Image(), "p2p-diag-modal-zh.png")

	a.prefs.Interface.Language = "en"
	tt.Frame()
	for _, want := range []string{
		"P2P Connection Diagnostics",
		"Fake-IP TUN (198.18.x.x) is blocking direct UDP hole punching",
		"Copy Proxy Bypass Rules",
		"Relay Latency & DNS",
		"Remote P2P Hosts",
		"Peer also has Fake-IP TUN (no public UDP)",
		"4 disconnects · last: keepalive timeout",
		"Copy Report",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing en P2P diag modal text %q in %v", want, tt.Texts())
		}
	}
	saveDevicesTestPNG(t, tt.Image(), "p2p-diag-modal-en.png")

	report := a.formatP2PDiagnosticsReport(a.effectiveP2PProbeSnapshot())
	for _, want := range []string{"lab-pc-01", "peer_fake_ip=true", "disconnects=4", "[FAKE-IP]"} {
		if !strings.Contains(report, want) {
			t.Fatalf("report missing %q:\n%s", want, report)
		}
	}
}

func TestDevicesNetworkWaitingKeychainHint(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)
	a.server.connected = true

	rec := kongproto.HostRecord{
		ID:        "h-kc-wait",
		HostID:    "host-kc-wait",
		Label:     "Mac Mini",
		Endpoints: []string{"p2p://macmini"},
		Token:     "", // missing Keychain secret!
		Source:    "icloud",
	}
	a.gw.mu.Lock()
	a.gw.hosts = []kongproto.HostRecord{rec}
	a.gw.nodes[rec.ID] = &meshNodeState{serverConnState: serverConnState{
		record:    rec,
		connected: false,
		lastErr:   "p2p connection requires a paired host token",
	}}
	a.gw.mu.Unlock()

	a.settings.Navigate(settingsui.CategoryIndex("devices"))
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
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)
	a.server.connected = true

	rec := kongproto.HostRecord{
		ID:                  "host:no-route",
		HostID:              "hostid:no-route",
		Label:               "无线路设备",
		Source:              "icloud",
		RegistryManaged:     true,
		TransportSelections: []string{"tailscale"},
	}
	a.gw.mu.Lock()
	a.gw.hosts = []kongproto.HostRecord{rec}
	a.gw.nodes[rec.ID] = &meshNodeState{serverConnState: serverConnState{
		record: rec,
	}}
	a.gw.mu.Unlock()

	a.settings.Navigate(settingsui.CategoryIndex("devices"))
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
	target := kongproto.DiscoveredHost{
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
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)
	a.server.connected = true
	a.subsystems.remoteHostsUI.disc.discoverDone = true
	a.subsystems.remoteHostsUI.disc.discovered = []kongproto.DiscoveredHost{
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

	for i, host := range a.subsystems.remoteHostsUI.disc.discovered {
		got := cloudImportTransportChoices(host, nil)
		if i == 0 && !reflect.DeepEqual(got, []string{"lan", "tailscale", "p2p", "relay"}) {
			t.Fatalf("multi-address methods = %v", got)
		}
		if i == 1 && !reflect.DeepEqual(got, []string{"lan"}) {
			t.Fatalf("same-name second HostID methods = %v", got)
		}
	}

	a.settings.Navigate(settingsui.CategoryIndex("devices"))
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

	a.openCloudImportDialog(a.subsystems.remoteHostsUI.disc.discovered[0])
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

	lan := []kongproto.DiscoveredHost{{
		HostID:          "hostid:remote-a",
		Label:           "kong-dev-remote",
		Endpoints:       []string{"https://192.168.32.28:8421"},
		Source:          "lan",
		RequiresPairing: true,
	}}
	cloud := []kongproto.DiscoveredHost{{
		HostID:    "hostid:remote-a",
		Label:     "kong-dev-remote",
		Endpoints: []string{"https://dev-remote.ts.example.net", "p2p://remote-a", "relay://remote-a"},
		Source:    "icloud",
		Token:     "registry-access-token",
		RecordID:  "/registry/remote-a",
		RelayURL:  "kong-relay://relay-secret@relay.example:8443",
	}}

	merged := kongproto.MergeDiscoveredHosts("", nil, lan, cloud)
	if len(merged) != 1 {
		t.Fatalf("merged discovery = %+v, want one host", merged)
	}
	if merged[0].Source != "icloud" || merged[0].RequiresPairing {
		t.Fatalf("merged discovery = %+v, want iCloud metadata without pairing", merged[0])
	}

	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)
	a.server.connected = true
	a.subsystems.remoteHostsUI.disc.discoverDone = true
	a.subsystems.remoteHostsUI.disc.discovered = merged

	a.settings.Navigate(settingsui.CategoryIndex("devices"))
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
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)
	a.server.connected = true
	a.gw.mu.Lock()
	a.gw.pairedClients = []kongproto.PairedClientSummary{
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
	a.gw.mu.Unlock()

	a.settings.NavigateSubpage("paired_devices")
	tt := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(false)
		ui.Column(c).Fill().Background(p.Canvas).Padding(16).Children(func() {
			a.devicesSettings(c, p, ui.Hex("#ffffff"))
		})
	}, 893, 1400)
	for _, want := range []string{"MacBook Pro", "iPhone"} {
		if !tt.HasText(want) {
			t.Fatalf("missing paired device text %q in %v", want, tt.Texts())
		}
	}
	if tt.HasText("同一 iCloud 设备") {
		t.Fatalf("expected real device names instead of generic iCloud label; texts=%v", tt.Texts())
	}
}

func TestCloudMethodEditorPersistsEnablingLastTransport(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "kong-methods-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sockPath := filepath.Join(dir, "s.sock")

	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(dir, "preferences.json"))
	t.Setenv("KONG_STATE_DIR", dir)
	t.Setenv("KONG_SERVER_SOCK", "")
	t.Setenv("KONG_SERVER", "")

	srvCfg := daemonctl.Config{
		StateDir:         dir,
		SocketPath:       sockPath,
		DirectListenAddr: "127.0.0.1:0",
	}
	srv, err := kongd.NewServer(srvCfg, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	runCtx, cancelRun := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Run(runCtx) }()
	t.Cleanup(func() {
		cancelRun()
		<-done
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var cli *kongrpc.Client
	var lastErr error
	for i := 0; i < 80; i++ {
		c, _, cErr := kongrpc.Connect(ctx, kongrpc.ClientOptions{
			Config:    srvCfg,
			AutoStart: false,
		})
		if cErr == nil {
			cli = c
			break
		}
		lastErr = cErr
		time.Sleep(25 * time.Millisecond)
	}
	if cli == nil {
		t.Fatalf("failed to connect to test local server: %v", lastErr)
	}
	defer cli.Close(context.Background())

	const (
		lanEP = "https://192.168.199.179:50127"
		tsEP  = "https://dev.tail123.ts.net"
		p2pEP = "p2p://dev-peer"
	)
	putOut, err := cli.PutHost(ctx, kongproto.HostRecord{
		HostID:              "hostid:dev-peer",
		Label:               "dev",
		Endpoints:           []string{lanEP, tsEP},
		Source:              "icloud",
		RegistryManaged:     true,
		TransportSelections: []string{"lan", "tailscale"},
	})
	if err != nil {
		t.Fatalf("seed PutHost: %v", err)
	}

	a := newApp()
	a.server.cfg = daemonctl.Config{StateDir: dir}
	a.server.client = cli
	a.server.connected = true
	a.subsystems.cloudMesh.mu.Lock()
	a.subsystems.cloudMesh.registry = []cloudRegistryHost{{
		HostID:    "hostid:dev-peer",
		Label:     "dev",
		Endpoints: []string{lanEP, tsEP, p2pEP},
	}}
	a.subsystems.cloudMesh.mu.Unlock()
	a.applyHostsListOutput(kongproto.HostsListOutput{Hosts: putOut.Hosts, Hash: putOut.Hash})
	defer a.shutdownRemoteHub()

	a.openCloudMethodEditor(putOut.Host)
	if !reflect.DeepEqual(a.subsystems.remoteHostsUI.pinCloud.cloudImportChoices, []string{"lan", "tailscale", "p2p"}) {
		t.Fatalf("choices = %v, want [lan tailscale p2p]", a.subsystems.remoteHostsUI.pinCloud.cloudImportChoices)
	}
	if !a.subsystems.remoteHostsUI.pinCloud.cloudImportSelections["lan"] || !a.subsystems.remoteHostsUI.pinCloud.cloudImportSelections["tailscale"] || a.subsystems.remoteHostsUI.pinCloud.cloudImportSelections["p2p"] {
		t.Fatalf("initial selections = %+v, want lan=true tailscale=true p2p=false", a.subsystems.remoteHostsUI.pinCloud.cloudImportSelections)
	}

	a.subsystems.remoteHostsUI.pinCloud.cloudImportSelections["p2p"] = true
	a.submitCloudImport()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if !a.subsystems.remoteHostsUI.pinCloud.cloudImportSaving && !a.subsystems.remoteHostsUI.pinCloud.cloudImportOpen {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if a.subsystems.remoteHostsUI.pinCloud.cloudImportErr != "" || a.subsystems.remoteHostsUI.pinCloud.cloudImportOpen {
		t.Fatalf("submitCloudImport did not finish cleanly: open=%v saving=%v err=%q",
			a.subsystems.remoteHostsUI.pinCloud.cloudImportOpen, a.subsystems.remoteHostsUI.pinCloud.cloudImportSaving, a.subsystems.remoteHostsUI.pinCloud.cloudImportErr)
	}

	listed, err := cli.ListHosts(ctx)
	if err != nil {
		t.Fatalf("ListHosts after save: %v", err)
	}
	if len(listed.Hosts) != 1 {
		t.Fatalf("expected 1 host, got %+v", listed.Hosts)
	}
	saved := listed.Hosts[0]
	if !slices.Equal(saved.TransportSelections, []string{"lan", "p2p", "tailscale"}) {
		t.Fatalf("persisted TransportSelections = %v, want [lan p2p tailscale]", saved.TransportSelections)
	}
	if !slices.Contains(saved.Endpoints, p2pEP) {
		t.Fatalf("persisted Endpoints = %v, missing %q", saved.Endpoints, p2pEP)
	}

	a.openCloudMethodEditor(saved)
	if !a.subsystems.remoteHostsUI.pinCloud.cloudImportSelections["lan"] || !a.subsystems.remoteHostsUI.pinCloud.cloudImportSelections["tailscale"] || !a.subsystems.remoteHostsUI.pinCloud.cloudImportSelections["p2p"] {
		t.Fatalf("reopened selections lost last option: %+v", a.subsystems.remoteHostsUI.pinCloud.cloudImportSelections)
	}
}

type stubDiscoveryRemoteHostStore struct {
	discoverFn func(context.Context) (kongproto.HostsDiscoverOutput, error)
	hosts      []kongproto.HostRecord
}

func (s *stubDiscoveryRemoteHostStore) ListHosts(context.Context) (kongproto.HostsListOutput, error) {
	return kongproto.HostsListOutput{Hosts: slices.Clone(s.hosts), Hash: "h1"}, nil
}

func (s *stubDiscoveryRemoteHostStore) PutHost(_ context.Context, host kongproto.HostRecord) (kongproto.HostsPutOutput, error) {
	s.hosts = append(s.hosts, host)
	return kongproto.HostsPutOutput{Host: host, Hosts: slices.Clone(s.hosts), Hash: "h2", Changed: true}, nil
}

func (s *stubDiscoveryRemoteHostStore) PairHost(context.Context, kongproto.HostsPairInput) (kongproto.HostsPutOutput, error) {
	return kongproto.HostsPutOutput{}, nil
}

func (s *stubDiscoveryRemoteHostStore) RemoveHost(context.Context, string, string) (kongproto.HostsRemoveOutput, error) {
	return kongproto.HostsRemoveOutput{}, nil
}

func (s *stubDiscoveryRemoteHostStore) DiscoverHosts(ctx context.Context) (kongproto.HostsDiscoverOutput, error) {
	if s.discoverFn != nil {
		return s.discoverFn(ctx)
	}
	return kongproto.HostsDiscoverOutput{}, nil
}

type slowDiscoveryCloudBackend struct {
	applecloud.Service
	mu        sync.Mutex
	fetchGate chan struct{}
	entries   []applecloud.CloudNodeEntry
	statusErr error
}

func (b *slowDiscoveryCloudBackend) Status(context.Context) (applecloud.AccountStatus, error) {
	if b.statusErr != nil {
		return applecloud.AccountStatus{}, b.statusErr
	}
	return applecloud.AccountStatus{
		State:        "available",
		ContainerID:  "iCloud.app.kong",
		AccountScope: "test-scope",
	}, nil
}

func (b *slowDiscoveryCloudBackend) FetchNodeCards(ctx context.Context, _ string, _ bool) ([]applecloud.CloudNodeEntry, error) {
	if b.fetchGate != nil {
		select {
		case <-b.fetchGate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.entries), nil
}

func (b *slowDiscoveryCloudBackend) WatchNetwork(context.Context) iter.Seq2[string, error] {
	return func(func(string, error) bool) {}
}

func (b *slowDiscoveryCloudBackend) DeviceName(context.Context) (string, error) {
	return "Test Mac", nil
}

func TestDiscoverRemoteHostsSlowCloudKitDoesNotSurfaceDeadlineExceeded(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	prevGrace := discoverCloudGraceTimeout
	discoverCloudGraceTimeout = 40 * time.Millisecond
	t.Cleanup(func() { discoverCloudGraceTimeout = prevGrace })

	gate := make(chan struct{})
	cardBytes, _ := json.Marshal(kongproto.NodeCard{
		Version: kongproto.NodeCardVersion,
		HostID:  "hostid:cloud-peer",
		Label:   "Cloud Mac",
		TLSFP:   "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		Channels: kongproto.NodeChannelManifest{
			LAN: kongproto.LANChannelInfo{Enabled: true, Endpoints: []string{"https://10.0.0.55:8421"}},
		},
	})
	cloudBackend := &slowDiscoveryCloudBackend{
		fetchGate: gate,
		entries: []applecloud.CloudNodeEntry{{
			HostID:       "hostid:cloud-peer",
			NodeCardJSON: string(cardBytes),
			AccessToken:  strings.Repeat("ab", 32),
			UpdatedAtMs:  time.Now().UnixMilli(),
		}},
	}

	a := newApp()
	a.server.connected = true
	a.subsystems.cloudMesh.backend = cloudBackend
	store := &stubDiscoveryRemoteHostStore{
		discoverFn: func(context.Context) (kongproto.HostsDiscoverOutput, error) {
			return kongproto.HostsDiscoverOutput{Hosts: []kongproto.DiscoveredHost{}}, nil
		},
	}

	a.discoverRemoteHostsWithStore(store)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !a.subsystems.remoteHostsUI.disc.discoverLoading && a.subsystems.remoteHostsUI.disc.discoverDone {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if a.subsystems.remoteHostsUI.disc.discoverLoading || !a.subsystems.remoteHostsUI.disc.discoverDone {
		t.Fatalf("expected scan spinner to settle after grace window while CloudKit is slow; loading=%v done=%v",
			a.subsystems.remoteHostsUI.disc.discoverLoading, a.subsystems.remoteHostsUI.disc.discoverDone)
	}
	if a.subsystems.remoteHostsUI.disc.discoverErr != "" || a.subsystems.remoteHostsUI.disc.discoverTimedOut {
		t.Fatalf("slow CloudKit polluted local discovery error: err=%q timedOut=%v",
			a.subsystems.remoteHostsUI.disc.discoverErr, a.subsystems.remoteHostsUI.disc.discoverTimedOut)
	}

	// Unblock CloudKit in the background and verify the late peer merges cleanly.
	close(gate)
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(a.subsystems.remoteHostsUI.disc.discovered) == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(a.subsystems.remoteHostsUI.disc.discovered) != 1 || a.subsystems.remoteHostsUI.disc.discovered[0].HostID != "hostid:cloud-peer" {
		t.Fatalf("expected background CloudKit peer to merge after grace window, got %+v", a.subsystems.remoteHostsUI.disc.discovered)
	}
}

func TestDiscoverRemoteHostsLocalTimeoutRendersLocalizedMessage(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	prevLocal := localDiscoveryTimeout
	prevGrace := discoverCloudGraceTimeout
	localDiscoveryTimeout = 30 * time.Millisecond
	discoverCloudGraceTimeout = 30 * time.Millisecond
	t.Cleanup(func() {
		localDiscoveryTimeout = prevLocal
		discoverCloudGraceTimeout = prevGrace
	})

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)
	a.server.connected = true
	a.subsystems.cloudMesh.backend = &slowDiscoveryCloudBackend{}
	store := &stubDiscoveryRemoteHostStore{
		discoverFn: func(ctx context.Context) (kongproto.HostsDiscoverOutput, error) {
			<-ctx.Done()
			return kongproto.HostsDiscoverOutput{}, ctx.Err()
		},
	}

	a.discoverRemoteHostsWithStore(store)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !a.subsystems.remoteHostsUI.disc.discoverLoading && a.subsystems.remoteHostsUI.disc.discoverDone {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !a.subsystems.remoteHostsUI.disc.discoverTimedOut || a.subsystems.remoteHostsUI.disc.discoverErr != "" {
		t.Fatalf("expected discoverTimedOut=true with empty raw discoverErr, got timedOut=%v err=%q",
			a.subsystems.remoteHostsUI.disc.discoverTimedOut, a.subsystems.remoteHostsUI.disc.discoverErr)
	}

	a.settings.Navigate(settingsui.CategoryIndex("devices"))
	tt := testpreview.NewTester(t, a.settingsView, 893, 900)
	if tt.HasText("context deadline exceeded") {
		t.Fatalf("raw context deadline exceeded leaked to UI: %v", tt.Texts())
	}
	if !tt.HasText("Device scan timed out. Try scanning again.") {
		t.Fatalf("missing localized discovery timeout text in %v", tt.Texts())
	}
}

func TestDevicesNetworkRoutesDisclosurePolishAndInteractions(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())
	t.Setenv("KONG_SERVER_SOCK", "")
	t.Setenv("KONG_SERVER", "")

	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)
	a.server.connected = true

	p2pFullEP := "p2p://cfdcf1fc15325baa6835637335fee7321a4e178227e50e557e5b147211b957ab"
	recDevRemote := kongproto.HostRecord{
		ID:              "h-dev-remote",
		HostID:          "host-dev-remote",
		Label:           "dev-remote",
		Endpoints:       []string{"https://kong-dev-remote.ts.example.net"},
		Source:          "icloud",
		RegistryManaged: true,
	}
	recP2P := kongproto.HostRecord{
		ID:              "h-p2p-1",
		HostID:          "host-p2p-1",
		Label:           "lab-pc-01",
		Endpoints:       []string{p2pFullEP},
		Source:          "icloud",
		RegistryManaged: true,
	}
	recMulti := kongproto.HostRecord{
		ID:        "h-multi-1",
		HostID:    "host-multi-1",
		Label:     "Studio Mac",
		Endpoints: []string{"https://office-mac.tail123.ts.net", "https://192.168.1.20:8421", "p2p://abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"},
		Source:    "manual",
	}

	a.gw.mu.Lock()
	a.gw.hosts = []kongproto.HostRecord{recDevRemote, recP2P, recMulti}
	a.gw.nodes[recDevRemote.ID] = &meshNodeState{serverConnState: serverConnState{
		record:         recDevRemote,
		connected:      true,
		activeEndpoint: recDevRemote.Endpoints[0],
		rttMs:          2056,
		transportKind:  "tailscale",
		routes: []endpointRouteState{
			{Endpoint: recDevRemote.Endpoints[0], Transport: "tailscale", Active: true, RTTMs: 2056},
		},
	}}
	a.gw.nodes[recP2P.ID] = &meshNodeState{serverConnState: serverConnState{
		record:         recP2P,
		connected:      true,
		activeEndpoint: p2pFullEP,
		rttMs:          83,
		transportKind:  "p2p",
		irohPathKind:   "direct",
		routes: []endpointRouteState{
			{Endpoint: p2pFullEP, Transport: "p2p", IrohPathKind: "direct", Active: true, RTTMs: 83},
		},
	}}
	a.gw.nodes[recMulti.ID] = &meshNodeState{serverConnState: serverConnState{
		record:         recMulti,
		connected:      true,
		activeEndpoint: recMulti.Endpoints[0],
		rttMs:          18,
		transportKind:  "tailscale",
		routes: []endpointRouteState{
			{Endpoint: recMulti.Endpoints[0], Transport: "tailscale", Active: true, RTTMs: 18},
			{Endpoint: recMulti.Endpoints[1], Transport: "lan", Active: false, LastErr: "connection refused"},
			{Endpoint: recMulti.Endpoints[2], Transport: "p2p", Active: false},
		},
	}}
	a.gw.mu.Unlock()

	renderMyDevices := func(dark bool) func(c *ui.Context) {
		return func(c *ui.Context) {
			p := kit.Colors(dark)
			_, contentBg, cardBg, _, _, _, _, _ := kit.AppSettingsSurfaces(dark, p)
			ui.Column(c).Fill().Background(contentBg).Padding(20).Children(func() {
				a.remoteHostsSettings(c, p, cardBg)
			})
		}
	}

	tt := ui.NewTester(renderMyDevices(false), 760, 720)
	titleRect, ok := tt.Find("dev-remote")
	if !ok {
		t.Fatalf("missing dev-remote title in %v", tt.Texts())
	}
	toggleCollapsed, ok := tt.AccessByRole(ui.RoleButton, "线路 (1)")
	if !ok {
		t.Fatalf("missing Routes (1) button in %v", tt.Texts())
	}
	// Disclosure trigger must stay compact and left-aligned with the device title, not stretched/centered across the card.
	if toggleCollapsed.Bounds.X > titleRect.X+4 || toggleCollapsed.Bounds.W > 180 {
		t.Fatalf("expected compact left-aligned disclosure near title.X=%.1f, got bounds=%+v", titleRect.X, toggleCollapsed.Bounds)
	}
	saveDevicesTestPNG(t, tt.Image(), "routes-polish-collapsed-light-zh.png")

	// Expand dev-remote and verify toggle does not shift position when opened.
	tt.ClickAt(toggleCollapsed.Bounds.X+toggleCollapsed.Bounds.W/2, toggleCollapsed.Bounds.Y+toggleCollapsed.Bounds.H/2)
	toggleExpanded, ok := tt.AccessByRole(ui.RoleButton, "线路 (1)")
	if !ok || !toggleExpanded.Expanded {
		t.Fatalf("expected Routes (1) expanded after click, got ok=%v info=%+v", ok, toggleExpanded)
	}
	if toggleExpanded.Bounds.X != toggleCollapsed.Bounds.X || toggleExpanded.Bounds.Y != toggleCollapsed.Bounds.Y {
		t.Fatalf("disclosure button shifted on expand: before=%+v after=%+v", toggleCollapsed.Bounds, toggleExpanded.Bounds)
	}
	// Single-route devices should not show noisy #1 index or redundant Test All action.
	if tt.HasText("#1") {
		t.Fatalf("unexpected redundant #1 index on single-route host: %v", tt.Texts())
	}
	if tt.HasText("全部测速") {
		t.Fatalf("unexpected Test All button when only single-route host is expanded: %v", tt.Texts())
	}

	// Expand lab-pc-01 and Studio Mac as well for full multi-state snapshot and copy interaction.
	a.subsystems.remoteHostsUI.disc.routesExpanded[recP2P.ID] = true
	a.subsystems.remoteHostsUI.disc.routesExpanded[recMulti.ID] = true
	tt.Frame()

	for _, want := range []string{"全部测速", "当前使用 · 2056 ms", "当前使用 · 83 ms", "当前使用 · 18 ms", "connection refused", "备用"} {
		if !tt.HasText(want) {
			t.Fatalf("missing expanded routes text %q in %v", want, tt.Texts())
		}
	}
	saveDevicesTestPNG(t, tt.Image(), "routes-polish-expanded-light-zh.png")

	// Copy the long truncated P2P endpoint and verify clipboard receives the full untruncated URL + temporary Copied confirmation.
	var copyButtons []ui.AccessInfo
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == "复制地址" {
			copyButtons = append(copyButtons, info)
		}
	}
	if len(copyButtons) < 2 {
		t.Fatalf("expected Copy Address buttons for expanded routes, got %d", len(copyButtons))
	}
	p2pCopyBtn := copyButtons[1]
	tt.ClickAt(p2pCopyBtn.Bounds.X+p2pCopyBtn.Bounds.W/2, p2pCopyBtn.Bounds.Y+p2pCopyBtn.Bounds.H/2)
	if got := tt.Clipboard(); got != p2pFullEP {
		t.Fatalf("clipboard after copying truncated P2P route = %q, want %q", got, p2pFullEP)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "已复制"); !ok {
		t.Fatalf("expected Copy button to switch to Copied confirmation")
	}
	tt.Advance(2100 * time.Millisecond)
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, "已复制"); ok {
		t.Fatalf("expected Copied confirmation to revert after 2s")
	}
	tt.Frame()
	if tt.FramePending() {
		t.Fatalf("expected zero pending frames at rest under Animation Style: Off")
	}

	// Dark mode snapshot (zh-Hans) + single-route Probing state (no duplicate Testing label in Test All header) with zero idle timers under MotionOff.
	a.gw.mu.Lock()
	a.gw.nodes[recMulti.ID].routes[2].Probing = true
	a.gw.mu.Unlock()
	ttDark := ui.NewTester(renderMyDevices(true), 760, 720)
	ttDark.SetDark(true)
	ttDark.Frame()
	if !ttDark.HasText("测速中…") {
		t.Fatalf("expected probing route to show Testing label in %v", ttDark.Texts())
	}
	testAllBtn, ok := ttDark.AccessByRole(ui.RoleButton, "全部测速")
	if !ok || !testAllBtn.Disabled {
		t.Fatalf("expected Test All button to remain labeled 全部测速 and disabled while a single route probes, got ok=%v info=%+v", ok, testAllBtn)
	}
	saveDevicesTestPNG(t, ttDark.Image(), "routes-polish-expanded-dark-zh.png")

	// English locale snapshot (light).
	a.gw.mu.Lock()
	a.gw.nodes[recMulti.ID].routes[2].Probing = false
	a.gw.mu.Unlock()
	a.prefs.Interface.Language = "en"
	ttEn := ui.NewTester(renderMyDevices(false), 860, 720)
	for _, want := range []string{"Routes (1)", "Routes (3)", "Test All", "Active · 18 ms", "Standby", "Test"} {
		if !ttEn.HasText(want) {
			t.Fatalf("missing English routes text %q in %v", want, ttEn.Texts())
		}
	}
	saveDevicesTestPNG(t, ttEn.Image(), "routes-polish-expanded-light-en.png")

	// Mobile narrow viewport (390pt) snapshot: expanded routes must stay inside 390pt without clipping.
	mobile := false
	a.compactNavB.platformDesktopOverride = &mobile
	defer func() { a.compactNavB.platformDesktopOverride = nil }()
	a.prefs.Interface.Language = "zh-Hans"
	ttMobile := ui.NewTester(renderMyDevices(false), 390, 1040)
	for _, info := range ttMobile.AccessAll() {
		if info.Role == ui.RoleButton && info.Bounds.W > 0 && info.Bounds.X+info.Bounds.W > 391 {
			t.Fatalf("mobile button %q overflows 390pt width: %+v", info.Name, info.Bounds)
		}
	}
	saveDevicesTestPNG(t, ttMobile.Image(), "routes-polish-expanded-mobile-zh.png")
}

func TestDesktopRemoteIngressGatewayHidesLocalOnlyControls(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())
	t.Setenv("KONG_SERVER_SOCK", "")
	t.Setenv("KONG_SERVER", "")

	a := newApp()
	desktop := true
	a.compactNavB.platformDesktopOverride = &desktop
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)

	gw := newFakeGateway("host:dev")
	a.setActiveGateway(gw, "gw:dev", "dev", "tailscale", 24)
	a.server.connected = true
	a.server.status = kongproto.ServerStatus{
		Running:   true,
		HostID:    "host:dev",
		HostLabel: "dev",
		Version:   "0.2.33",
		StartedAt: time.Now().Add(-time.Hour),
	}
	a.settings.Navigate(settingsui.CategoryIndex("devices"))

	tt := testpreview.NewTester(t, a.settingsView, 893, 900)
	if !tt.HasText("dev · Kong Server") {
		t.Fatalf("expected remote ingress heading 'dev · Kong Server' in %v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "Stop"); ok {
		t.Fatalf("unexpected local-only Stop button when desktop is connected to a remote ingress gateway")
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "Import ~/.ssh/config"); ok {
		t.Fatalf("unexpected local-only Import ~/.ssh/config button when desktop is connected to a remote ingress gateway")
	}
	if !tt.HasText("Starting and stopping Kong Server must be done on dev directly.") {
		t.Fatalf("expected remote server lifecycle hint in %v", tt.Texts())
	}

	// Non-empty host list also hides Import ~/.ssh/config.
	a.gw.mu.Lock()
	a.gw.hosts = []kongproto.HostRecord{{ID: "h1", Label: "dev-remote", Endpoints: []string{"https://kong-dev-remote.ts.example"}}}
	a.gw.mu.Unlock()
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, "Import ~/.ssh/config"); ok {
		t.Fatalf("unexpected Import ~/.ssh/config button in non-empty host list under remote ingress gateway")
	}

	// Shared desktop subpage shows local-Mac-only notice instead of remote host admin controls.
	a.settings.NavigateSubpage("shared_desktop")
	tt.Frame()
	if !tt.HasText("Requires operating on dev directly") {
		t.Fatalf("expected local-Mac-only notice on shared_desktop subpage, got %v", tt.Texts())
	}

	// Tray submenu disables local-only Stop and Restart actions under remote ingress gateway.
	tx := a.msg()
	actions := a.traySubmenuActions(tx)
	for _, item := range actions {
		if (item.key == "tray-sub-toggle" || item.key == "tray-sub-restart") && !item.disabled {
			t.Fatalf("expected tray action %q to be disabled under remote ingress gateway", item.key)
		}
	}

	// Extension sidebar action window is blocked under remote ingress gateway.
	action := kongrpc.ExtensionSidebarAction{ID: "home", Label: "Artideck", Icon: "artideck", RouteKind: "hub"}
	a.subsystems.extUI.ApplySnapshot([]kongrpc.ExtensionStatusInfo{{
		Record: kongrpc.ExtensionRecord{ID: "artideck", Enabled: true},
		Manifest: &kongrpc.ExtensionManifest{UI: &kongrpc.ExtensionUISpec{
			SidebarActions: []kongrpc.ExtensionSidebarAction{action},
		}},
	}}, nil)
	a.subsystems.extUI.OpenActionWindow("artideck", action)
	if len(a.subsystems.extUI.ActionWindows) != 0 {
		t.Fatalf("expected extension sidebar action window to be blocked under remote ingress gateway")
	}
}

func TestDevicesSettingsPairedClientsSharedICloudAndPeerFallback(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)
	a.setActiveGateway(newFakeGateway("host:dev"), "gw:dev", "dev", "tailscale", 24)
	a.server.connected = true
	a.server.status.You = &kongproto.Principal{PairedClientID: "shared-1"}

	a.gw.mu.Lock()
	a.gw.hosts = []kongproto.HostRecord{{
		ID:     "host:peer-294",
		HostID: "hostid:294ce8dcb5ea37356201ba9b13882535",
		Label:  "kong-dev-remote",
	}}
	a.gw.pairedClients = []kongproto.PairedClientSummary{
		{
			ID:                 "shared-1",
			Label:              "kongd-peer:hostid:294ce8dcb5ea37356201ba9b13882535",
			Kind:               "icloud",
			CreatedAt:          time.Date(2026, 11, 25, 20, 52, 0, 0, time.Local),
			LastSeenAt:         time.Date(2026, 11, 27, 0, 39, 0, 0, time.Local),
			HostScreenView:     true,
			HostDesktopControl: true,
		},
		{
			ID:                 "legacy-peer",
			Label:              "kongd-peer:hostid:294ce8dcb5ea37356201ba9b13882535",
			Kind:               "icloud",
			ICloudPeerID:       "client:abc",
			CreatedAt:          time.Date(2026, 11, 24, 4, 18, 0, 0, time.Local),
			HostScreenView:     true,
			HostDesktopControl: false,
		},
		{
			ID:                 "manual-1",
			Label:              "Kong Mobile",
			Kind:               "paired",
			CreatedAt:          time.Date(2026, 11, 25, 15, 9, 0, 0, time.Local),
			HostScreenView:     true,
			HostDesktopControl: true,
		},
	}
	a.gw.mu.Unlock()

	a.settings.NavigateSubpage("paired_devices")

	assertPage := func(tt *ui.Tester) {
		t.Helper()
		for _, want := range []string{
			"同一 iCloud 设备 · 当前设备",
			"同一 iCloud 自动互联 · 最近使用 2026-11-27 00:39",
			"重置",
			"kong-dev-remote",
			"iCloud 配对 · 创建于 2026-11-24 04:18",
			"Kong Mobile",
			"手动配对 · 创建于 2026-11-25 15:09",
			"撤销",
			"这里显示可连接到此主机的访问凭证",
		} {
			if !tt.HasText(want) {
				t.Fatalf("missing expected paired-devices text %q in %v", want, tt.Texts())
			}
		}
		if tt.HasText("kongd-peer:hostid:294ce8dcb5ea37356201ba9b13882535") {
			t.Fatalf("raw kongd-peer prefix should not appear in UI: %v", tt.Texts())
		}
	}

	desktop := true
	a.compactNavB.platformDesktopOverride = &desktop
	ttDesktop := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(true)
		ui.Column(c).Fill().Background(p.Canvas).Padding(16).Children(func() {
			a.devicesSettings(c, p, ui.Hex("#1e2028"))
		})
	}, 893, 900)
	assertPage(ttDesktop)
	saveDevicesTestPNG(t, ttDesktop.Image(), "paired-devices-desktop.png")

	mobile := false
	a.compactNavB.platformDesktopOverride = &mobile
	ttMobile := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(true)
		ui.Column(c).Fill().Background(p.Canvas).Padding(16).Children(func() {
			a.devicesSettings(c, p, ui.Hex("#1e2028"))
		})
	}, 390, 844)
	assertPage(ttMobile)
	saveDevicesTestPNG(t, ttMobile.Image(), "paired-devices-mobile.png")
}
