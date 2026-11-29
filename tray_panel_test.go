package main

import (
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
)

func TestTrayPanelRootZoningAndGeometry(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.server.connected = true
	a.server.status = kongproto.ServerStatus{Running: true, Version: kongproto.Version, APIRevision: 2}
	tt := testpreview.NewTester(t, a.trayPanelView, trayPanelWidth, trayPanelRootHeight)

	for _, want := range []struct {
		label     string
		height    float32
		fullWidth bool
		minRightX float32
	}{
		{"Kong Server", trayHeroRowHeight, true, 0},
		{"Copy Version Info", 26, false, 220},
		{"Open Kong", trayActionRowHeight, true, 0},
		{"ScreenSaver", trayActionRowHeight, true, 0},
		{"Check for Updates…", trayActionRowHeight, true, 0},
		{"Settings…", trayActionRowHeight, true, 0},
		{"Quit Kong", trayActionRowHeight, true, 0},
	} {
		got, ok := tt.AccessByRole(ui.RoleButton, want.label)
		if !ok {
			t.Fatalf("missing tray root action %q", want.label)
		}
		if want.fullWidth && (got.Bounds.W != trayPanelWidth-2*trayPanelPadding || got.Bounds.H != want.height) {
			t.Fatalf("%s full-row bounds=%+v", want.label, got.Bounds)
		}
		if !want.fullWidth && (got.Bounds.X < want.minRightX || got.Bounds.W > 32 || got.Bounds.H != want.height) {
			t.Fatalf("%s compact button bounds=%+v", want.label, got.Bounds)
		}
		if got.Bounds.Y < 0 || got.Bounds.Y+got.Bounds.H > trayPanelRootHeight {
			t.Fatalf("%s extends beyond root menu: %+v", want.label, got.Bounds)
		}
	}
	if !tt.HasText("⌃⌘S") {
		t.Fatalf("expected screensaver shortcut badge ⌃⌘S in tray panel: %v", tt.Texts())
	}

	sel := kit.Colors(false).Selection

	// 1. Hovering Kong Server opens cascading submenu; hovering passive version text does NOT paint a full-row selection and closes submenu.
	tt.Move(40, 28)
	tt.Advance(120 * time.Millisecond)
	if !a.subsystems.trayPanel.subOpen {
		t.Fatal("hovering Kong Server row did not open cascading submenu")
	}
	serverPixel := tt.Image().RGBAAt(12, 28)
	if serverPixel.R != sel.R || serverPixel.G != sel.G || serverPixel.B != sel.B {
		t.Fatalf("Kong Server row not highlighted while submenu open: %+v", serverPixel)
	}

	// Moving downward onto passive version text must close submenu immediately and leave version text calm (no blue slab).
	tt.Move(40, 82)
	tt.Advance(150 * time.Millisecond)
	if a.subsystems.trayPanel.subOpen {
		t.Fatal("moving pointer down onto passive version block left submenu open")
	}
	versionLeftPixel := tt.Image().RGBAAt(14, 82)
	if versionLeftPixel.R == sel.R && versionLeftPixel.G == sel.G && versionLeftPixel.B == sel.B {
		t.Fatalf("passive version text must not paint full-row selection background: %+v", versionLeftPixel)
	}

	// 2. Moving pointer from Kong Server out across the 4pt gap uses grace period before closing.
	tt.Move(40, 28)
	if !a.subsystems.trayPanel.subOpen {
		t.Fatal("expected subOpen on hover back to Kong Server")
	}
	tt.Move(-10, 28)
	tt.Advance(90 * time.Millisecond)
	if !a.subsystems.trayPanel.subOpen {
		t.Fatal("submenu closed too early inside diagonal gap grace period")
	}
	tt.Advance(90 * time.Millisecond)
	if a.subsystems.trayPanel.subOpen {
		t.Fatal("submenu did not close after diagonal grace period expired")
	}

	// 3. Moving straight down from Kong Server onto Open Kong closes submenu immediately with zero freeze.
	tt.Move(40, 28)
	if !a.subsystems.trayPanel.subOpen {
		t.Fatal("expected subOpen")
	}
	openRow, _ := tt.AccessByRole(ui.RoleButton, "Open Kong")
	tt.Move(40, openRow.Bounds.Y+openRow.Bounds.H/2)
	tt.Advance(100 * time.Millisecond)
	if a.subsystems.trayPanel.subOpen {
		t.Fatal("moving downward onto Open Kong did not close submenu immediately")
	}
	openPixel := tt.Image().RGBAAt(12, int(openRow.Bounds.Y+openRow.Bounds.H/2))
	if openPixel.R != sel.R || openPixel.G != sel.G || openPixel.B != sel.B {
		t.Fatalf("Open Kong row not highlighted after moving from Kong Server: %+v", openPixel)
	}

	// 4. Root keyboard stepping hits all 7 slots cleanly, with slot 1 highlighting ONLY the compact CopyButton.
	tt.Move(40, 28)
	tt.Key(0, ui.KeyEscape) // closes submenu, keeps selection on row 0 (Kong Server)
	tt.Key(0, ui.KeyDown)   // -> 1 (Copy Version Info)
	if !a.subsystems.trayPanel.keyboard || a.subsystems.trayPanel.selected != 1 {
		t.Fatalf("Down from Server did not select Copy Version Info: selected=%d", a.subsystems.trayPanel.selected)
	}
	copyBtn, _ := tt.AccessByRole(ui.RoleButton, "Copy Version Info")
	tt.Advance(120 * time.Millisecond)
	if leftPx := tt.Image().RGBAAt(14, int(copyBtn.Bounds.Y+copyBtn.Bounds.H/2)); leftPx.R == sel.R && leftPx.G == sel.G && leftPx.B == sel.B {
		t.Fatalf("keyboard focus on Copy Version Info must not highlight full version block: %+v", leftPx)
	}
	if btnPx := tt.Image().RGBAAt(int(copyBtn.Bounds.X+3), int(copyBtn.Bounds.Y+copyBtn.Bounds.H/2)); btnPx.R != sel.R || btnPx.G != sel.G || btnPx.B != sel.B {
		t.Fatalf("keyboard focus on Copy Version Info did not highlight compact CopyButton: %+v", btnPx)
	}
	tt.Key(0, ui.KeyUp) // -> 0
	tt.Key(0, ui.KeyUp) // wraps -> 6 (Quit Kong)
	if a.subsystems.trayPanel.selected != 6 {
		t.Fatalf("Up from Server did not wrap to Quit Kong: %d", a.subsystems.trayPanel.selected)
	}
	tt.Key(0, ui.KeyDown) // wraps -> 0
	if a.subsystems.trayPanel.selected != 0 {
		t.Fatalf("Down from Quit Kong did not wrap to Server: %d", a.subsystems.trayPanel.selected)
	}
}

func TestTrayPanelSubmenuZoningAndLocalization(t *testing.T) {
	for _, tc := range []struct {
		lang      string
		openKong  string
		local     string
		remote    string
		pair      string
		stop      string
		restart   string
		reconnect string
		srvSett   string
	}{
		{"en", "Open Kong", "Local Endpoint", "Remote Address", "Pair…", "Stop Server…", "Restart Server…", "Reconnect", "Devices & Network…"},
		{"zh-Hans", "打开 Kong", "本地端点", "远程地址", "配对…", "停止服务器…", "重启服务器…", "重连", "设备与网络…"},
	} {
		t.Run(tc.lang, func(t *testing.T) {
			a := newApp()
			a.prefs.Interface.Language = tc.lang
			a.motion = int(kit.MotionOff)

			// 1. Submenu contains ONLY server-scoped items, never Open Kong, with clean ellipsis & zero question marks.
			a.server.connected = true
			a.server.status = kongproto.ServerStatus{
				Running:    true,
				Version:    kongproto.Version,
				SocketPath: "/tmp/kong-test/server.sock",
				Network:    kongproto.NetworkStatus{Address: "macbook.tail1234.ts.net"},
			}
			subTT := testpreview.NewTester(t, a.trayServerSubmenuView, traySubmenuWidth, traySubmenuHeight)
			if subTT.HasText(tc.openKong) {
				t.Fatalf("Open Kong (%q) must live in Root menu, not Server submenu", tc.openKong)
			}
			for _, label := range []string{tc.local, tc.remote, tc.pair, tc.stop, tc.restart, tc.reconnect, tc.srvSett} {
				row, ok := subTT.AccessByRole(ui.RoleButton, label)
				if !ok {
					t.Fatalf("missing submenu item %q", label)
				}
				if row.Bounds.W != traySubmenuWidth-2*trayPanelPadding || row.Bounds.Y+row.Bounds.H > traySubmenuHeight {
					t.Fatalf("submenu row %q out of bounds: %+v", label, row.Bounds)
				}
			}
			for _, txt := range subTT.Texts() {
				if strings.Contains(txt, "……") {
					t.Fatalf("double ellipsis in submenu text: %q", txt)
				}
				if (strings.Contains(txt, "Restart") && strings.Contains(txt, "?")) || (strings.Contains(txt, "重启") && strings.Contains(txt, "？")) {
					t.Fatalf("unexpected question mark in restart action: %q", txt)
				}
			}

			// 2. When stopped without endpoints, disabled items (0:Local, 1:Remote, 2:Pair, 4:Restart) are skipped by KeyDown.
			a.server.connected = false
			a.server.status = kongproto.ServerStatus{}
			a.subsystems.trayPanel.subOpen = true
			a.subsystems.trayPanel.subKeyboard = true
			a.subsystems.trayPanel.subSelected = a.firstEnabledSubmenuIndex()
			subTT.Frame()
			if a.subsystems.trayPanel.subSelected != 3 {
				t.Fatalf("expected first enabled stopped submenu index 3 (Start Server), got %d", a.subsystems.trayPanel.subSelected)
			}
			subTT.Key(0, ui.KeyDown) // -> 5 (skips 4 Restart disabled)
			if a.subsystems.trayPanel.subSelected != 5 {
				t.Fatalf("expected Down to skip disabled Restart Server and land on 5 (Reconnect), got %d", a.subsystems.trayPanel.subSelected)
			}
			subTT.Key(0, ui.KeyDown) // -> 6 (Server…)
			if a.subsystems.trayPanel.subSelected != 6 {
				t.Fatalf("expected Down to land on 6 (Server…), got %d", a.subsystems.trayPanel.subSelected)
			}
			subTT.Key(0, ui.KeyDown) // wraps skipping 0,1,2 -> 3
			if a.subsystems.trayPanel.subSelected != 3 {
				t.Fatalf("expected Down wrap to 3, got %d", a.subsystems.trayPanel.subSelected)
			}

			// 3. Root KeyRight opens submenu in keyboard mode; KeyLeft & Escape close submenu returning to Server row 0.
			a.subsystems.trayPanel.subOpen = false
			a.subsystems.trayPanel.subKeyboard = false
			a.subsystems.trayPanel.keyboard = true
			a.subsystems.trayPanel.selected = 0
			rootTT := testpreview.NewTester(t, a.trayPanelView, trayPanelWidth, trayPanelRootHeight)
			rootTT.Key(0, ui.KeyRight)
			if !a.subsystems.trayPanel.subOpen || !a.subsystems.trayPanel.subKeyboard {
				t.Fatalf("KeyRight on Server row did not open submenu in keyboard mode")
			}
			rootTT.Key(0, ui.KeyLeft)
			if a.subsystems.trayPanel.subOpen || a.subsystems.trayPanel.selected != 0 || !a.subsystems.trayPanel.keyboard {
				t.Fatalf("KeyLeft did not close submenu and restore Server selection: subOpen=%v sel=%d", a.subsystems.trayPanel.subOpen, a.subsystems.trayPanel.selected)
			}
			rootTT.Key(0, ui.KeyRight)
			rootTT.Key(0, ui.KeyEscape)
			if a.subsystems.trayPanel.subOpen || a.subsystems.trayPanel.selected != 0 {
				t.Fatalf("KeyEscape did not close open submenu first: subOpen=%v sel=%d", a.subsystems.trayPanel.subOpen, a.subsystems.trayPanel.selected)
			}
		})
	}
}

func TestTrayPanelLocalEndpointUsesHomeAbbreviation(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Skip("home directory unavailable")
	}
	sock := filepath.Join(home, "Library", "Application Support", "Kong", "server.sock")

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.server.connected = true
	a.server.status = kongproto.ServerStatus{Running: true, SocketPath: sock}

	subTT := testpreview.NewTester(t, a.trayServerSubmenuView, traySubmenuWidth, traySubmenuHeight)
	if !subTT.HasText("~/Library/Application Support/Kong/server.sock") {
		t.Fatalf("local endpoint row should abbreviate the home folder")
	}
	if subTT.HasText(sock) {
		t.Fatalf("local endpoint row should not render the full home path: %q", sock)
	}
	if got := a.serverLocalEndpoint(); got != sock {
		t.Fatalf("copy payload must stay the full socket path, got %q", got)
	}
}

func TestTrayPanelStatusReflectsBusyAndConnection(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	if got := a.trayPanelServerStatus(); got != "Stopped" {
		t.Fatal(got)
	}
	a.server.connected = true
	if got := a.trayPanelServerStatus(); got != "Running" {
		t.Fatal(got)
	}
	now := time.Now()
	a.server.status.StartedAt = now.Add(-24 * time.Minute)
	if got := a.trayPanelServerStatusText(a.msg(), now); got != "Running · 24m" {
		t.Fatalf("unexpected status+uptime: %q", got)
	}
	a.server.confirmModal.stopping = true
	if got := a.trayPanelServerStatus(); got != "Stopping…" {
		t.Fatal(got)
	}
}

func TestTrayPanelKeyboardHighlightAndGlidingSelection(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionSnappy)
	tt := testpreview.NewTester(t, a.trayPanelView, trayPanelWidth, trayPanelRootHeight)
	tt.Key(0, ui.KeyDown) // 1 Copy Version Info
	tt.Key(0, ui.KeyDown) // 2 Open Kong
	tt.Advance(200 * time.Millisecond)

	selection := kit.Colors(false).Selection
	openRow, _ := tt.AccessByRole(ui.RoleButton, "Open Kong")
	saverRow, _ := tt.AccessByRole(ui.RoleButton, "ScreenSaver")

	// Open Kong -> ScreenSaver shares Zone 3a: verify smooth glide at ~30ms and settle at 200ms.
	tt.Key(0, ui.KeyDown) // 3 ScreenSaver
	tt.Advance(30 * time.Millisecond)
	openSaverBoundary := tt.Image().RGBAAt(20, int(openRow.Bounds.Y+openRow.Bounds.H))
	if openSaverBoundary.R != selection.R || openSaverBoundary.G != selection.G || openSaverBoundary.B != selection.B {
		t.Fatalf("expected gliding pill crossing boundary between open and screensaver at 30ms, got %+v", openSaverBoundary)
	}
	tt.Advance(200 * time.Millisecond)
	saverSettled := tt.Image().RGBAAt(12, int(saverRow.Bounds.Y+saverRow.Bounds.H/2))
	if saverSettled.R != selection.R || saverSettled.G != selection.G || saverSettled.B != selection.B {
		t.Fatalf("expected settled pill on Screensaver row, got %+v", saverSettled)
	}

	tt.Key(0, ui.KeyDown) // 4 Check for Updates…
	tt.Advance(200 * time.Millisecond)

	updatesRow, _ := tt.AccessByRole(ui.RoleButton, "Check for Updates…")
	settingsRow, _ := tt.AccessByRole(ui.RoleButton, "Settings…")

	// Check for Updates… -> Settings… shares Zone 3b: verify smooth glide at ~30ms and settle at 200ms.
	tt.Key(0, ui.KeyDown) // 5 Settings…
	tt.Advance(30 * time.Millisecond)
	boundaryPixel := tt.Image().RGBAAt(20, int(updatesRow.Bounds.Y+updatesRow.Bounds.H))
	if boundaryPixel.R != selection.R || boundaryPixel.G != selection.G || boundaryPixel.B != selection.B {
		t.Fatalf("expected gliding pill crossing boundary between updates and settings at 30ms, got %+v", boundaryPixel)
	}
	tt.Advance(200 * time.Millisecond)
	settledPixel := tt.Image().RGBAAt(12, int(settingsRow.Bounds.Y+settingsRow.Bounds.H/2))
	if settledPixel.R != selection.R || settledPixel.G != selection.G || settledPixel.B != selection.B {
		t.Fatalf("expected settled pill on Settings… row, got %+v", settledPixel)
	}

	// Dark-mode selected row text uses bright white foreground on deepened selection fill.
	a.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	tt.Frame()
	darkWhites := 0
	darkImg := tt.Image()
	for y := int(settingsRow.Bounds.Y); y < int(settingsRow.Bounds.Y+settingsRow.Bounds.H); y++ {
		for x := 12; x < trayPanelWidth-12; x++ {
			px := darkImg.RGBAAt(x, y)
			if px.R > 220 && px.G > 220 && px.B > 220 {
				darkWhites++
			}
		}
	}
	if darkWhites < 15 {
		t.Fatal("dark-mode selected row text does not have crisp white foreground")
	}

	tt.Move(30, settingsRow.Bounds.Y+settingsRow.Bounds.H/2)
	tt.Advance(150 * time.Millisecond)
	if a.subsystems.trayPanel.keyboard {
		t.Fatal("actual pointer movement did not leave keyboard selection mode")
	}
}

func TestTrayPanelLeavesNativeMaterialVisible(t *testing.T) {
	a := newApp()
	tt := ui.NewTester(a.trayPanelView, trayPanelWidth, trayPanelRootHeight)
	tt.SetVibrancy(true)
	tt.Frame()
	if pixel := tt.Image().RGBAAt(200, 10); pixel.A != 0 {
		t.Fatalf("native menu material covered by opaque root: %+v", pixel)
	}
	tt.SetVibrancy(false)
	tt.Frame()
	if pixel := tt.Image().RGBAAt(200, 10); pixel.A != 255 {
		t.Fatalf("non-vibrant fallback has no opaque background: %+v", pixel)
	}
}

func TestTrayPanelCopyFeedbackAndTimers(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	rootTT := testpreview.NewTester(t, a.trayPanelView, trayPanelWidth, trayPanelRootHeight)

	// 1. Copy Version Info keeps panel open, fills Not started, shows "Copied", and reverts after TTL.
	if err := rootTT.Click("Copy Version Info"); err != nil {
		t.Fatal(err)
	}
	if got := rootTT.Clipboard(); !strings.Contains(got, "Kong Server Not started") {
		t.Fatalf("unexpected clipboard content: %q", got)
	}
	if !rootTT.HasText("Copied") {
		t.Fatal("missing Copied confirmation badge on version row")
	}
	rootTT.Advance(trayCopyFeedbackTTL + 100*time.Millisecond)
	if rootTT.HasText("Copied") {
		t.Fatal("Copied confirmation badge did not clear after TTL")
	}

	// 2. Local Endpoint and Remote Address in Server submenu copy in place without closing submenu.
	a.server.connected = true
	a.server.status = kongproto.ServerStatus{
		Running:    true,
		Version:    kongproto.Version,
		SocketPath: "/tmp/kong-test/server.sock",
		Network:    kongproto.NetworkStatus{Address: "kong-mini.tail1234.ts.net"},
	}
	a.subsystems.trayPanel.subOpen = true
	subTT := testpreview.NewTester(t, a.trayServerSubmenuView, traySubmenuWidth, traySubmenuHeight)

	if err := subTT.Click("Local Endpoint"); err != nil {
		t.Fatal(err)
	}
	if got := subTT.Clipboard(); got != "/tmp/kong-test/server.sock" {
		t.Fatalf("unexpected local endpoint clipboard: %q", got)
	}
	if !subTT.HasText("Copied") || !a.subsystems.trayPanel.subOpen {
		t.Fatalf("Local Endpoint copy did not stay open with Copied badge")
	}
	subTT.Advance(trayCopyFeedbackTTL + 100*time.Millisecond)
	if subTT.HasText("Copied") {
		t.Fatal("Local Endpoint Copied badge did not clear after TTL")
	}

	if err := subTT.Click("Remote Address"); err != nil {
		t.Fatal(err)
	}
	if got := subTT.Clipboard(); got != "kong-mini.tail1234.ts.net" {
		t.Fatalf("unexpected remote address clipboard: %q", got)
	}
	if !subTT.HasText("Copied") || !a.subsystems.trayPanel.subOpen {
		t.Fatalf("Remote Address copy did not stay open with Copied badge")
	}
	subTT.Advance(trayCopyFeedbackTTL + 100*time.Millisecond)
	if subTT.HasText("Copied") {
		t.Fatal("Remote Address Copied badge did not clear after TTL")
	}
}

func TestTrayPanelMotionOffAndReduceMotion(t *testing.T) {
	// 1. Animation Style: Off settles immediately in 1 frame with zero pending frames even while connecting.
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.server.connecting = true
	tt := ui.NewTester(a.trayPanelView, trayPanelWidth, trayPanelRootHeight)
	if tt.FramePending() {
		t.Fatal("motionOff requested animation frames for busy dot")
	}
	tt.Key(0, ui.KeyDown) // 1 Copy Version Info
	tt.Key(0, ui.KeyDown) // 2 Open Kong
	if tt.FramePending() {
		t.Fatal("motionOff left animation frames pending after KeyDown")
	}
	openRow, _ := tt.AccessByRole(ui.RoleButton, "Open Kong")
	sel := kit.Colors(false).Selection
	pixel := tt.Image().RGBAAt(12, int(openRow.Bounds.Y+openRow.Bounds.H/2))
	if pixel.R != sel.R || pixel.G != sel.G || pixel.B != sel.B {
		t.Fatalf("motionOff did not jump selection immediately to Open Kong: %+v", pixel)
	}

	// 2. ReduceMotion skips gliding interpolation and lateral submenu slide-in while keeping pure opacity fade.
	b := newApp()
	b.prefs.Interface.Language = "en"
	b.motion = int(kit.MotionNatural)
	b.server.connected = true
	b.server.status = kongproto.ServerStatus{
		Running:    true,
		SocketPath: "/tmp/kong-test/server.sock",
		Network:    kongproto.NetworkStatus{Address: "macbook.tail1234.ts.net"},
	}
	subTT := ui.NewTesterWith(b.trayServerSubmenuView, traySubmenuWidth, traySubmenuHeight, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true},
	})
	localText, ok := subTT.Find("Local Endpoint")
	if !ok {
		t.Fatal("missing Local Endpoint under ReduceMotion")
	}
	if localText.X > 18 {
		t.Fatalf("ReduceMotion unexpectedly applied lateral X slide-in on submenu: %+v", localText)
	}
	b.subsystems.trayPanel.subKeyboard = true
	subTT.Key(0, ui.KeyDown) // -> 1 Remote Address (same section)
	remoteRow, _ := subTT.AccessByRole(ui.RoleButton, "Remote Address")
	p2 := subTT.Image().RGBAAt(12, int(remoteRow.Bounds.Y+remoteRow.Bounds.H/2))
	if p2.R != sel.R || p2.G != sel.G || p2.B != sel.B {
		t.Fatalf("ReduceMotion did not suppress gliding movement: %+v", p2)
	}
}

func TestTrayPanelRenderArtifacts(t *testing.T) {
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		t.Skip("KONG_RENDER_DIR not set")
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	save := func(name string, tt *ui.Tester) {
		t.Helper()
		tt.Frame()
		f, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.server.connected = true
	a.server.status = kongproto.ServerStatus{
		Running:     true,
		Version:     kongproto.Version,
		APIRevision: 2,
		StartedAt:   time.Now().Add(-24 * time.Minute),
		SocketPath:  "/tmp/office-mac/server.sock",
		Network:     kongproto.NetworkStatus{Address: "macbook.tail1234.ts.net"},
	}
	rootTT := ui.NewTester(a.trayPanelView, trayPanelWidth, trayPanelRootHeight)
	save("tray-root-en-light", rootTT)

	a.prefs.Interface.Language = "zh-Hans"
	rootTT.Frame()
	hero, _ := rootTT.AccessByRole(ui.RoleButton, "Kong Server")
	rootTT.Move(20, hero.Bounds.Y+hero.Bounds.H/2)
	rootTT.Advance(200 * time.Millisecond)
	save("tray-root-zh-light-server-expanded", rootTT)

	_ = rootTT.Click("复制版本信息")
	a.prefs.Interface.Scheme = 2
	rootTT.SetDark(true)
	rootTT.Advance(200 * time.Millisecond)
	save("tray-root-zh-dark-copied", rootTT)

	b := newApp()
	b.prefs.Interface.Language = "zh-Hans"
	b.server.connected = true
	b.server.status = kongproto.ServerStatus{
		Running:     true,
		Version:     kongproto.Version,
		APIRevision: 2,
		SocketPath:  "/tmp/office-mac/server.sock",
		Network:     kongproto.NetworkStatus{Address: "macbook.tail1234.ts.net"},
	}
	subTT := ui.NewTester(b.trayServerSubmenuView, traySubmenuWidth, traySubmenuHeight)
	subTT.Advance(220 * time.Millisecond)
	localRow, _ := subTT.AccessByRole(ui.RoleButton, "本地端点")
	subTT.Move(24, localRow.Bounds.Y+localRow.Bounds.H/2)
	subTT.Advance(150 * time.Millisecond)
	save("tray-submenu-zh-light-running", subTT)

	b.prefs.Interface.Language = "en"
	subTT.Frame()
	_ = subTT.Click("Local Endpoint")
	subTT.Advance(50 * time.Millisecond)
	save("tray-submenu-en-light-copied", subTT)

	b.prefs.Interface.Language = "zh-Hans"
	b.prefs.Interface.Scheme = 2
	subTT.SetDark(true)
	b.server.connected = false
	b.server.status = kongproto.ServerStatus{}
	subTT.Move(24, 150)
	subTT.Advance(200 * time.Millisecond)
	save("tray-submenu-zh-dark-stopped", subTT)
}

func (a *app) trayPanelServerStatus() string {
	return a.trayPanelServerStatusFor(a.msg())
}
