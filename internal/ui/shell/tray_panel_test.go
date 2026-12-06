package shell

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

func newTrayTestController(lang string, motion kit.MotionMode) (*Controller, *fakeHost) {
	fh := newFakeHost()
	fh.prefs.Interface.Language = lang
	fh.language = lang
	fh.motion = int(motion)
	fh.shortcuts = map[string]string{
		"client.screensaver": "⌃⌘S",
	}
	return New(fh), fh
}

func TestTrayPanelRootZoningAndGeometry(t *testing.T) {
	ctl, fh := newTrayTestController("en", kit.MotionSnappy)
	fh.serverSnap = TrayServerSnapshot{Connected: true, Running: true, Version: kongproto.Version, APIRevision: 2}
	tt := testpreview.NewTester(t, ctl.TrayPanelView, TrayPanelWidth, TrayPanelRootHeight)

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
		if want.fullWidth && (got.Bounds.W != TrayPanelWidth-2*trayPanelPadding || got.Bounds.H != want.height) {
			t.Fatalf("%s full-row bounds=%+v", want.label, got.Bounds)
		}
		if !want.fullWidth && (got.Bounds.X < want.minRightX || got.Bounds.W > 32 || got.Bounds.H != want.height) {
			t.Fatalf("%s compact button bounds=%+v", want.label, got.Bounds)
		}
		if got.Bounds.Y < 0 || got.Bounds.Y+got.Bounds.H > TrayPanelRootHeight {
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
	if !ctl.TrayPanel.SubOpen {
		t.Fatal("hovering Kong Server row did not open cascading submenu")
	}
	serverPixel := tt.Image().RGBAAt(12, 28)
	if serverPixel.R != sel.R || serverPixel.G != sel.G || serverPixel.B != sel.B {
		t.Fatalf("Kong Server row not highlighted while submenu open: %+v", serverPixel)
	}

	// Moving downward onto passive version text must close submenu immediately and leave version text calm (no blue slab).
	tt.Move(40, 82)
	tt.Advance(150 * time.Millisecond)
	if ctl.TrayPanel.SubOpen {
		t.Fatal("moving pointer down onto passive version block left submenu open")
	}
	versionLeftPixel := tt.Image().RGBAAt(14, 82)
	if versionLeftPixel.R == sel.R && versionLeftPixel.G == sel.G && versionLeftPixel.B == sel.B {
		t.Fatalf("passive version text must not paint full-row selection background: %+v", versionLeftPixel)
	}

	// 2. Moving pointer from Kong Server out across the 4pt gap uses grace period before closing.
	tt.Move(40, 28)
	if !ctl.TrayPanel.SubOpen {
		t.Fatal("expected SubOpen on hover back to Kong Server")
	}
	tt.Move(-10, 28)
	tt.Advance(90 * time.Millisecond)
	if !ctl.TrayPanel.SubOpen {
		t.Fatal("submenu closed too early inside diagonal gap grace period")
	}
	tt.Advance(90 * time.Millisecond)
	if ctl.TrayPanel.SubOpen {
		t.Fatal("submenu did not close after diagonal grace period expired")
	}

	// 3. Moving straight down from Kong Server onto Open Kong closes submenu immediately with zero freeze.
	tt.Move(40, 28)
	if !ctl.TrayPanel.SubOpen {
		t.Fatal("expected SubOpen")
	}
	openRow, _ := tt.AccessByRole(ui.RoleButton, "Open Kong")
	tt.Move(40, openRow.Bounds.Y+openRow.Bounds.H/2)
	tt.Advance(100 * time.Millisecond)
	if ctl.TrayPanel.SubOpen {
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
	if !ctl.TrayPanel.Keyboard || ctl.TrayPanel.Selected != 1 {
		t.Fatalf("Down from Server did not select Copy Version Info: selected=%d", ctl.TrayPanel.Selected)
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
	if ctl.TrayPanel.Selected != 6 {
		t.Fatalf("Up from Server did not wrap to Quit Kong: %d", ctl.TrayPanel.Selected)
	}
	tt.Key(0, ui.KeyDown) // wraps -> 0
	if ctl.TrayPanel.Selected != 0 {
		t.Fatalf("Down from Quit Kong did not wrap to Server: %d", ctl.TrayPanel.Selected)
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
			ctl, fh := newTrayTestController(tc.lang, kit.MotionOff)

			// 1. Submenu contains ONLY server-scoped items, never Open Kong, with clean ellipsis & zero question marks.
			fh.serverSnap = TrayServerSnapshot{
				Connected:      true,
				Running:        true,
				IsLocalUnix:    true,
				CanPairServer:  true,
				Version:        kongproto.Version,
				SocketPath:     "/tmp/kong-test/server.sock",
				NetworkAddress: "macbook.tail1234.ts.net",
			}
			subTT := testpreview.NewTester(t, ctl.trayServerSubmenuView, traySubmenuWidth, traySubmenuHeight)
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
			fh.serverSnap = TrayServerSnapshot{IsLocalUnix: true}
			ctl.TrayPanel.SubOpen = true
			ctl.TrayPanel.SubKeyboard = true
			ctl.TrayPanel.SubSelected = ctl.firstEnabledSubmenuIndex()
			subTT.Frame()
			if ctl.TrayPanel.SubSelected != 3 {
				t.Fatalf("expected first enabled stopped submenu index 3 (Start Server), got %d", ctl.TrayPanel.SubSelected)
			}
			subTT.Key(0, ui.KeyDown) // -> 5 (skips 4 Restart disabled)
			if ctl.TrayPanel.SubSelected != 5 {
				t.Fatalf("expected Down to skip disabled Restart Server and land on 5 (Reconnect), got %d", ctl.TrayPanel.SubSelected)
			}
			subTT.Key(0, ui.KeyDown) // -> 6 (Server…)
			if ctl.TrayPanel.SubSelected != 6 {
				t.Fatalf("expected Down to land on 6 (Server…), got %d", ctl.TrayPanel.SubSelected)
			}
			subTT.Key(0, ui.KeyDown) // wraps skipping 0,1,2 -> 3
			if ctl.TrayPanel.SubSelected != 3 {
				t.Fatalf("expected Down wrap to 3, got %d", ctl.TrayPanel.SubSelected)
			}

			// 3. Root KeyRight opens submenu in keyboard mode; KeyLeft & Escape close submenu returning to Server row 0.
			ctl.TrayPanel.SubOpen = false
			ctl.TrayPanel.SubKeyboard = false
			ctl.TrayPanel.Keyboard = true
			ctl.TrayPanel.Selected = 0
			rootTT := testpreview.NewTester(t, ctl.TrayPanelView, TrayPanelWidth, TrayPanelRootHeight)
			rootTT.Key(0, ui.KeyRight)
			if !ctl.TrayPanel.SubOpen || !ctl.TrayPanel.SubKeyboard {
				t.Fatalf("KeyRight on Server row did not open submenu in keyboard mode")
			}
			rootTT.Key(0, ui.KeyLeft)
			if ctl.TrayPanel.SubOpen || ctl.TrayPanel.Selected != 0 || !ctl.TrayPanel.Keyboard {
				t.Fatalf("KeyLeft did not close submenu and restore Server selection: subOpen=%v sel=%d", ctl.TrayPanel.SubOpen, ctl.TrayPanel.Selected)
			}
			rootTT.Key(0, ui.KeyRight)
			rootTT.Key(0, ui.KeyEscape)
			if ctl.TrayPanel.SubOpen || ctl.TrayPanel.Selected != 0 {
				t.Fatalf("KeyEscape did not close open submenu first: subOpen=%v sel=%d", ctl.TrayPanel.SubOpen, ctl.TrayPanel.Selected)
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

	ctl, fh := newTrayTestController("en", kit.MotionOff)
	fh.serverSnap = TrayServerSnapshot{Connected: true, Running: true, SocketPath: sock}

	subTT := testpreview.NewTester(t, ctl.trayServerSubmenuView, traySubmenuWidth, traySubmenuHeight)
	if !subTT.HasText("~/Library/Application Support/Kong/server.sock") {
		t.Fatalf("local endpoint row should abbreviate the home folder")
	}
	if subTT.HasText(sock) {
		t.Fatalf("local endpoint row should not render the full home path: %q", sock)
	}
	if got := serverLocalEndpointFrom(fh.serverSnap); got != sock {
		t.Fatalf("copy payload must stay the full socket path, got %q", got)
	}
}

func TestTrayPanelStatusReflectsBusyAndConnection(t *testing.T) {
	_, fh := newTrayTestController("en", kit.MotionOff)
	tx := fh.Messages(nil)
	if got := trayPanelServerStatusFor(fh.serverSnap, tx); got != "Stopped" {
		t.Fatal(got)
	}
	fh.serverSnap.Connected = true
	if got := trayPanelServerStatusFor(fh.serverSnap, tx); got != "Running" {
		t.Fatal(got)
	}
	now := time.Now()
	fh.serverSnap.StartedAt = now.Add(-24 * time.Minute)
	if got := trayPanelServerStatusText(fh.serverSnap, tx, now); got != "Running · 24m" {
		t.Fatalf("unexpected status+uptime: %q", got)
	}
	fh.serverSnap.Transition = "stopping"
	if got := trayPanelServerStatusFor(fh.serverSnap, tx); got != "Stopping…" {
		t.Fatal(got)
	}
}

func TestTrayPanelKeyboardHighlightAndGlidingSelection(t *testing.T) {
	ctl, fh := newTrayTestController("en", kit.MotionSnappy)
	tt := testpreview.NewTester(t, ctl.TrayPanelView, TrayPanelWidth, TrayPanelRootHeight)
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
	fh.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	tt.Frame()
	darkWhites := 0
	darkImg := tt.Image()
	for y := int(settingsRow.Bounds.Y); y < int(settingsRow.Bounds.Y+settingsRow.Bounds.H); y++ {
		for x := 12; x < TrayPanelWidth-12; x++ {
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
	if ctl.TrayPanel.Keyboard {
		t.Fatal("actual pointer movement did not leave keyboard selection mode")
	}
}

func TestTrayPanelLeavesNativeMaterialVisible(t *testing.T) {
	ctl, _ := newTrayTestController("en", kit.MotionOff)
	tt := ui.NewTester(ctl.TrayPanelView, TrayPanelWidth, TrayPanelRootHeight)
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
	ctl, fh := newTrayTestController("en", kit.MotionOff)
	rootTT := testpreview.NewTester(t, ctl.TrayPanelView, TrayPanelWidth, TrayPanelRootHeight)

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
	fh.serverSnap = TrayServerSnapshot{
		Connected:      true,
		Running:        true,
		Version:        kongproto.Version,
		SocketPath:     "/tmp/kong-test/server.sock",
		NetworkAddress: "kong-mini.tail1234.ts.net",
	}
	ctl.TrayPanel.SubOpen = true
	subTT := testpreview.NewTester(t, ctl.trayServerSubmenuView, traySubmenuWidth, traySubmenuHeight)

	if err := subTT.Click("Local Endpoint"); err != nil {
		t.Fatal(err)
	}
	if got := subTT.Clipboard(); got != "/tmp/kong-test/server.sock" {
		t.Fatalf("unexpected local endpoint clipboard: %q", got)
	}
	if !subTT.HasText("Copied") || !ctl.TrayPanel.SubOpen {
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
	if !subTT.HasText("Copied") || !ctl.TrayPanel.SubOpen {
		t.Fatalf("Remote Address copy did not stay open with Copied badge")
	}
	subTT.Advance(trayCopyFeedbackTTL + 100*time.Millisecond)
	if subTT.HasText("Copied") {
		t.Fatal("Remote Address Copied badge did not clear after TTL")
	}
}

func TestTrayPanelMotionOffAndReduceMotion(t *testing.T) {
	// 1. Animation Style: Off settles immediately in 1 frame with zero pending frames even while connecting.
	ctlA, fhA := newTrayTestController("en", kit.MotionOff)
	fhA.serverSnap = TrayServerSnapshot{Transition: "connecting"}
	tt := ui.NewTester(ctlA.TrayPanelView, TrayPanelWidth, TrayPanelRootHeight)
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
	ctlB, fhB := newTrayTestController("en", kit.MotionNatural)
	fhB.serverSnap = TrayServerSnapshot{
		Connected:      true,
		Running:        true,
		SocketPath:     "/tmp/kong-test/server.sock",
		NetworkAddress: "macbook.tail1234.ts.net",
	}
	subTT := ui.NewTesterWith(ctlB.trayServerSubmenuView, traySubmenuWidth, traySubmenuHeight, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true},
	})
	localText, ok := subTT.Find("Local Endpoint")
	if !ok {
		t.Fatal("missing Local Endpoint under ReduceMotion")
	}
	if localText.X > 18 {
		t.Fatalf("ReduceMotion unexpectedly applied lateral X slide-in on submenu: %+v", localText)
	}
	ctlB.TrayPanel.SubKeyboard = true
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

	ctlA, fhA := newTrayTestController("en", kit.MotionNatural)
	fhA.serverSnap = TrayServerSnapshot{
		Connected:      true,
		Running:        true,
		Version:        kongproto.Version,
		APIRevision:    2,
		StartedAt:      time.Now().Add(-24 * time.Minute),
		SocketPath:     "/tmp/office-mac/server.sock",
		NetworkAddress: "macbook.tail1234.ts.net",
	}
	ctlA.TrayPanel.resources = &trayResourceMonitor{readout: trayResourceReadout{
		app:    trayProcessReadout{cpu: "0.8%", memory: "122.6 MB"},
		server: trayProcessReadout{cpu: "125.7%", memory: "83.1 MB"},
	}}
	rootTT := ui.NewTester(ctlA.TrayPanelView, TrayPanelWidth, TrayPanelRootHeight)
	save("tray-root-en-light", rootTT)

	fhA.language = "zh-Hans"
	fhA.prefs.Interface.Language = "zh-Hans"
	rootTT.Frame()
	hero, _ := rootTT.AccessByRole(ui.RoleButton, "Kong Server")
	rootTT.Move(20, hero.Bounds.Y+hero.Bounds.H/2)
	rootTT.Advance(200 * time.Millisecond)
	save("tray-root-zh-light-server-expanded", rootTT)

	_ = rootTT.Click("复制版本信息")
	fhA.prefs.Interface.Scheme = 2
	rootTT.SetDark(true)
	rootTT.Advance(200 * time.Millisecond)
	save("tray-root-zh-dark-copied", rootTT)

	ctlB, fhB := newTrayTestController("zh-Hans", kit.MotionNatural)
	fhB.serverSnap = TrayServerSnapshot{
		Connected:      true,
		Running:        true,
		Version:        kongproto.Version,
		APIRevision:    2,
		SocketPath:     "/tmp/office-mac/server.sock",
		NetworkAddress: "macbook.tail1234.ts.net",
	}
	subTT := ui.NewTester(ctlB.trayServerSubmenuView, traySubmenuWidth, traySubmenuHeight)
	subTT.Advance(220 * time.Millisecond)
	localRow, _ := subTT.AccessByRole(ui.RoleButton, "本地端点")
	subTT.Move(24, localRow.Bounds.Y+localRow.Bounds.H/2)
	subTT.Advance(150 * time.Millisecond)
	save("tray-submenu-zh-light-running", subTT)

	fhB.language = "en"
	fhB.prefs.Interface.Language = "en"
	subTT.Frame()
	_ = subTT.Click("Local Endpoint")
	subTT.Advance(50 * time.Millisecond)
	save("tray-submenu-en-light-copied", subTT)

	fhB.language = "zh-Hans"
	fhB.prefs.Interface.Language = "zh-Hans"
	fhB.prefs.Interface.Scheme = 2
	subTT.SetDark(true)
	fhB.serverSnap = TrayServerSnapshot{}
	subTT.Move(24, 150)
	subTT.Advance(200 * time.Millisecond)
	save("tray-submenu-zh-dark-stopped", subTT)
}

func TestTrayPanelSubmenuDisablesLocalActionsWhenNotLocalUnix(t *testing.T) {
	ctl, fh := newTrayTestController("en", kit.MotionOff)
	fh.serverSnap = TrayServerSnapshot{Connected: true, Running: true, IsLocalUnix: false}
	disabledByKey := make(map[string]bool)
	for _, item := range ctl.traySubmenuActions(fh.Messages(nil)) {
		disabledByKey[item.key] = item.disabled
	}
	if !disabledByKey["tray-sub-toggle"] || !disabledByKey["tray-sub-restart"] {
		t.Fatalf("expected tray-sub-toggle and tray-sub-restart disabled when !IsLocalUnix, got %+v", disabledByKey)
	}
}

func TestTrayPanelResidentRemoteDesktopSection(t *testing.T) {
	ctl, fh := newTrayTestController("zh-Hans", kit.MotionOff)
	fh.serverSnap = TrayServerSnapshot{Connected: true, Running: true, Version: kongproto.Version, APIRevision: 2}
	if extra := ctl.trayRemoteDesktopExtraHeight(); extra != 0 {
		t.Fatalf("expected 0 extra height when no resident remote desktops, got %d", extra)
	}
	if menu := ctl.TrayMenu(); menu != nil {
		for _, it := range menu.Items() {
			if strings.HasPrefix(it.ID, "tray-rd-") {
				t.Fatalf("unexpected tray-rd menu item when empty: %+v", it)
			}
		}
	}

	fh.residentRD = []TrayRemoteDesktopItem{
		{Key: "mac-studio", Label: "Kong-Kong-Mac Studio M4", Phase: "live", Tier: "background", Active: false},
		{Key: "mac-mini", Label: "Kong-Mac mini", Phase: "reconnecting", Tier: "pip", ReconnectAttempt: 2, PiP: true},
	}
	wantExtra := trayRDHeaderHeight + 2*trayRDRowHeight + trayDividerHeight
	if got := ctl.trayRemoteDesktopExtraHeight(); got != wantExtra {
		t.Fatalf("trayRemoteDesktopExtraHeight = %d, want %d", got, wantExtra)
	}
	var rdMenuFound int
	for _, it := range ctl.TrayMenu().Items() {
		if strings.HasPrefix(it.ID, "tray-rd-") {
			rdMenuFound++
		}
	}
	if rdMenuFound != 2 {
		t.Fatalf("expected 2 tray-rd menu items, got %d", rdMenuFound)
	}

	totalH := TrayPanelRootHeight + wantExtra
	tt := testpreview.NewTester(t, ctl.TrayPanelView, TrayPanelWidth, totalH)
	for _, want := range []string{"远程操控", "Mac Studio M4", "后台", "Mac mini", "重连中 #2", "Kong Server", "打开 Kong", "退出 Kong"} {
		if !tt.HasText(want) {
			t.Fatalf("tray panel missing %q; texts=%v", want, tt.Texts())
		}
	}
	quitBtn, ok := tt.AccessByRole(ui.RoleButton, "退出 Kong")
	if !ok || quitBtn.Bounds.Y+quitBtn.Bounds.H > float32(totalH) {
		t.Fatalf("Quit Kong button out of bounds: ok=%v bounds=%+v totalH=%v", ok, quitBtn.Bounds, totalH)
	}

	if dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR")); dir != "" {
		_ = os.MkdirAll(dir, 0o755)
		if f, err := os.Create(filepath.Join(dir, "tray-panel-resident-rd.png")); err == nil {
			_ = png.Encode(f, tt.Image())
			_ = f.Close()
		}
	}
}

func TestTrayPanelMiniTriageStripAndActions(t *testing.T) {
	ctl, fh := newTrayTestController("zh-Hans", kit.MotionOff)
	fh.serverSnap = TrayServerSnapshot{Connected: true, Running: true, Version: kongproto.Version, APIRevision: 2}
	fh.triageTotal = 4
	fh.triageItems = []TrayTriageItem{
		{
			SessionID:          "sess-pending-1",
			Title:              "签名并验证 Release 构建",
			StatusKind:         "pending",
			StatusLabel:        "等待审批",
			Snippet:            "$ codesign --force --deep Kong.app",
			RequestID:          "req-1",
			RiskLevel:          "high",
			CanQuickApprove:    true,
			CanRememberRule:    true,
			PendingRulePattern: "prefix:codesign --force",
		},
		{
			SessionID:   "sess-error-2",
			Title:       "修复 scheduler 测试失败",
			StatusKind:  "error",
			StatusLabel: "执行出错",
			Snippet:     "命令连续 3 次失败: go test ./internal/agentsvc",
			CanRetry:    true,
		},
		{
			SessionID:   "sess-plan-3",
			Title:       "完成决策流交互卡片与单测",
			StatusKind:  "plan_ready",
			StatusLabel: "计划就绪",
			DiffSummary: "+142 / -38",
			Snippet:     "6 个文件已改 · 所有单元测试通过",
			CanSettle:   true,
		},
	}

	wantExtra := trayTriageHeaderHeight + 3*trayTriageItemHeight + trayDividerHeight
	if got := ctl.trayTriageExtraHeight(); got != wantExtra {
		t.Fatalf("trayTriageExtraHeight = %d, want %d", got, wantExtra)
	}

	totalH := TrayPanelRootHeight + wantExtra
	tt := testpreview.NewTester(t, ctl.TrayPanelView, TrayPanelWidth, totalH)
	for _, want := range []string{"待处理 · 4", "拍板流", "签名并验证 Release 构建", "修复 scheduler 测试失败", "完成决策流交互卡片与单测", "+142 / -38", "Kong Server", "退出 Kong"} {
		if !tt.HasText(want) {
			t.Fatalf("mini-triage tray missing %q; texts=%v", want, tt.Texts())
		}
	}
	quitBtn, ok := tt.AccessByRole(ui.RoleButton, "退出 Kong")
	if !ok || quitBtn.Bounds.Y+quitBtn.Bounds.H > float32(totalH) {
		t.Fatalf("Quit Kong out of bounds with mini-triage strip: ok=%v bounds=%+v totalH=%v", ok, quitBtn.Bounds, totalH)
	}

	if dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR")); dir != "" {
		_ = os.MkdirAll(dir, 0o755)
		saveTray := func(name string) {
			f, err := os.Create(filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if err := png.Encode(f, tt.Image()); err != nil {
				t.Fatal(err)
			}
		}
		saveTray("tray-triage-light.png")
		fh.prefs.Interface.Scheme = 2
		tt.SetDark(true)
		tt.Frame()
		saveTray("tray-triage-dark.png")
		fh.prefs.Interface.Scheme = 1
		tt.SetDark(false)
		tt.Frame()
	}

	clickBtn := func(label string) {
		btn, found := tt.AccessByRole(ui.RoleButton, label)
		if !found {
			t.Fatalf("missing button %q; texts=%v", label, tt.Texts())
		}
		tt.ClickAt(btn.Bounds.X+btn.Bounds.W/2, btn.Bounds.Y+btn.Bounds.H/2)
		tt.Frame()
	}
	clickBtn("允许")
	clickBtn("拒绝")
	clickBtn("重试")
	clickBtn("结束")
	if len(fh.triageActions) != 4 {
		t.Fatalf("expected 4 tray triage actions, got %+v", fh.triageActions)
	}
	if fh.triageActions[0].Kind != "approve" || fh.triageActions[0].SessionID != "sess-pending-1" {
		t.Fatalf("unexpected approve action: %+v", fh.triageActions[0])
	}
	if fh.triageActions[1].Kind != "deny" || fh.triageActions[2].Kind != "retry" || fh.triageActions[3].Kind != "settle" {
		t.Fatalf("unexpected action sequence: %+v", fh.triageActions)
	}
	clickBtn("拍板流")
	if fh.deckOpened != 1 {
		t.Fatalf("expected clicking Deck button to call OpenDecisionDeckFromTray, got %d", fh.deckOpened)
	}
}
