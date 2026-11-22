//go:build !ios && !android

package main

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongd"
)

func newHostCapUITestApp(t *testing.T) *app {
	t.Helper()
	a := newApp()
	a.prefs.Interface.Language = "en"
	return a
}

func TestRemoteDesktopPanelStates(t *testing.T) {
	cases := []struct {
		name   string
		setup  func(st *remoteDesktopState)
		expect []string
		absent []string
	}{
		{
			name:   "connecting",
			setup:  func(st *remoteDesktopState) { st.phase = remoteDesktopConnecting },
			expect: []string{"Connecting to that Mac's desktop…"},
		},
		{
			name:   "unsupported",
			setup:  func(st *remoteDesktopState) { st.phase = remoteDesktopUnsupported },
			expect: []string{"This Mac does not provide desktop sharing."},
		},
		{
			name:   "needs encrypted route",
			setup:  func(st *remoteDesktopState) { st.phase = remoteDesktopNeedsEncryption },
			expect: []string{"An encrypted route is required", "TLS, QUIC, P2P or SSH"},
		},
		{
			name:   "host permission missing",
			setup:  func(st *remoteDesktopState) { st.phase = remoteDesktopPermissionNeeded },
			expect: []string{"Permission needed on that Mac", "Screen Recording and Accessibility"},
		},
		{
			name:   "host needs restart",
			setup:  func(st *remoteDesktopState) { st.phase = remoteDesktopNeedsRestart },
			expect: []string{"Permission needed on that Mac", "must restart"},
		},
		{
			name:   "device not granted",
			setup:  func(st *remoteDesktopState) { st.phase = remoteDesktopRemoteDisabled },
			expect: []string{"Desktop sharing is off for this device", "Settings > Devices"},
		},
		{
			name:   "desktop pairing required",
			setup:  func(st *remoteDesktopState) { st.phase = remoteDesktopNeedsPairing },
			expect: []string{"Pair this device for desktop sharing", "Desktop PIN", "Pairing code", "Pair"},
		},
		{
			name: "display can take control",
			setup: func(st *remoteDesktopState) {
				st.phase = remoteDesktopStreaming
				st.target = kongd.HostCapTarget{Kind: "display", DisplayID: 1}
				st.frameW, st.frameH = 1440, 900
				st.displays = []kongd.HostCapDisplay{{ID: 1, Name: "Built-in"}}
			},
			expect: []string{"Take control", "Built-in"},
		},
		{
			name: "window is view only",
			setup: func(st *remoteDesktopState) {
				st.phase = remoteDesktopStreaming
				st.target = kongd.HostCapTarget{Kind: "window", WindowID: 9, PID: 42}
				st.windows = []kongd.HostCapWindow{{ID: 9, PID: 42, AppName: "Notes", Title: "Draft"}}
			},
			expect: []string{"View only", "Notes · Draft"},
			absent: []string{"Take control"},
		},
		{
			name: "control lease conflict",
			setup: func(st *remoteDesktopState) {
				st.phase = remoteDesktopStreaming
				st.target = kongd.HostCapTarget{Kind: "display", DisplayID: 1}
				st.detail = "control_lease_conflict"
			},
			expect: []string{"Another device is controlling that Mac."},
		},
		{
			name: "holding control shows control pill and command menu",
			setup: func(st *remoteDesktopState) {
				st.phase = remoteDesktopStreaming
				st.target = kongd.HostCapTarget{Kind: "display", DisplayID: 1}
				st.leaseID = "lease_1"
				st.cmdMenuOpen = true
			},
			expect: []string{"In control", "Spotlight", "Cmd", "Esc", "Tab", "Send clipboard", "Pull clipboard"},
			absent: []string{"Take control"},
		},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			a := newHostCapUITestApp(t)
			st := a.remoteDesktopState()
			st.open = true
			st.gen = 1
			st.label = "Studio Mac"
			st.modifiers = map[string]bool{}
			tc.setup(st)
			tt := ui.NewTester(func(c *ui.Context) {
				a.remoteDesktopDialog(c, uiColors(false))
			}, 1000, 760)
			tt.Frame()
			if !tt.HasText("Studio Mac") {
				t.Fatalf("the host title is missing; texts: %v", tt.Texts())
			}
			for _, want := range tc.expect {
				if !tt.HasText(want) {
					t.Fatalf("missing %q; texts: %v", want, tt.Texts())
				}
			}
			for _, unwanted := range tc.absent {
				if tt.HasText(unwanted) {
					t.Fatalf("unexpected %q; texts: %v", unwanted, tt.Texts())
				}
			}
		})
	}
}

func TestHostCapDeviceControlsShowSwitchesForAnyPairedDevice(t *testing.T) {
	a := newHostCapUITestApp(t)
	device := kongd.PairedClientSummary{ID: "pc_1", Label: "Paired iPad"}
	tt := ui.NewTester(func(c *ui.Context) {
		a.hostCapDeviceControls(c, uiColors(false), device)
	}, 420, 200)
	tt.Frame()
	if !tt.HasText("View") || !tt.HasText("Control") {
		t.Fatalf("every paired device must expose View and Control switches directly; texts: %v", tt.Texts())
	}
}

func TestHostCapDeviceControlsDesktopSwitches(t *testing.T) {
	a := newHostCapUITestApp(t)
	device := kongd.PairedClientSummary{
		ID:                 "pc_2",
		Label:              "iPad",
		HostScreenView:     true,
		HostDesktopControl: false,
	}
	tt := ui.NewTester(func(c *ui.Context) {
		a.hostCapDeviceControls(c, uiColors(false), device)
	}, 420, 200)
	tt.Frame()
	if !tt.HasText("View") || !tt.HasText("Control") {
		t.Fatalf("a paired device must show both switches; texts: %v", tt.Texts())
	}
}

func TestRemoteDesktopEventModifiersMergeStickyAndHeld(t *testing.T) {
	st := &remoteDesktopState{modifiers: map[string]bool{"cmd": true, "shift": false}}
	got := remoteDesktopEventModifiers(st, ui.Ctrl|ui.Shift)
	want := []string{"ctrl", "shift", "cmd"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("modifiers = %v, want %v", got, want)
	}
	if dup := remoteDesktopEventModifiers(st, ui.Super); !reflect.DeepEqual(dup, []string{"cmd"}) {
		t.Fatalf("sticky cmd was duplicated: %v", dup)
	}
}

func TestRemoteDesktopReleaseEventsUseKeyTableNames(t *testing.T) {
	events := remoteDesktopReleaseEvents(map[string]bool{"cmd": true, "ctrl": true, "alt": false}, 7)
	if len(events) != 2 {
		t.Fatalf("events = %+v", events)
	}
	if events[0].Key != "command" || events[1].Key != "control" {
		t.Fatalf("key_up names = %q, %q; want command, control", events[0].Key, events[1].Key)
	}
	for _, ev := range events {
		if ev.Kind != "key_up" || ev.DisplayID != 7 {
			t.Fatalf("event = %+v", ev)
		}
	}
	mods := map[string]bool{"cmd": true}
	releaseRemoteKeys(nil, "s", "l", mods, 7)
	if len(mods) != 0 {
		t.Fatalf("sticky modifiers were not cleared: %v", mods)
	}
}

// TestPauseRemoteDesktopClearsSessionSynchronously guards the pause/resume
// race: a resume inside the grace window must not lose its new session to a
// late callback from the old one.
func TestPauseRemoteDesktopClearsSessionSynchronously(t *testing.T) {
	a := newHostCapUITestApp(t)
	st := a.remoteDesktopState()
	st.open = true
	st.gen = 1
	st.phase = remoteDesktopStreaming
	st.sessionID = "session-old"
	st.leaseID = "lease-old"
	st.target = kongd.HostCapTarget{Kind: "display", DisplayID: 1}
	a.pauseRemoteDesktop(true)
	if st.sessionID != "" {
		t.Fatalf("session id survived pause: %q", st.sessionID)
	}
	if st.leaseID != "" {
		t.Fatalf("lease survived pause: %q", st.leaseID)
	}
	if st.phase != remoteDesktopReady {
		t.Fatalf("phase = %v, want ready", st.phase)
	}
	if st.pausedAt.IsZero() || !st.pausedForBackground {
		t.Fatalf("pause was not recorded: %+v", st)
	}
}

func TestRemoteDesktopResetKeepsMonotonicGeneration(t *testing.T) {
	a := newHostCapUITestApp(t)
	st := a.remoteDesktopState()
	st.gen = 5
	st.sessionID = "session-old"
	st.leaseID = "lease-old"
	st.jpeg = &ui.Bitmap{}
	st.stream = nil
	st.reset()
	if st.gen != 6 {
		t.Fatalf("gen = %d, want 6: a reopened dialog must not reuse an old generation", st.gen)
	}
	if st.sessionID != "" || st.leaseID != "" || st.jpeg != nil {
		t.Fatalf("reset left stale session state: %+v", st)
	}
}

func TestHostCapPermissionBusyDoesNotLockOtherSettingsActions(t *testing.T) {
	a := newHostCapUITestApp(t)
	a.server.connected = true
	a.hostcap.loaded = true
	a.hostcap.status.ActiveSessions = 1
	a.hostcap.busyPerm = "screen_recording:guide"
	p := uiColors(false)
	tt := ui.NewTester(func(c *ui.Context) {
		a.hostCapSettingsSection(c, p, ui.RGB(255, 255, 255))
	}, 720, 420)
	tt.Frame()
	authBtn, ok := tt.AccessByRole(ui.RoleButton, "Authorize")
	if !ok || !authBtn.Disabled {
		t.Fatalf("expected Authorize button disabled while busyPerm is active (found=%v disabled=%v)", ok, authBtn.Disabled)
	}
	stopBtn, ok := tt.AccessByRole(ui.RoleButton, "Stop sharing")
	if !ok || stopBtn.Disabled {
		t.Fatalf("expected Stop sharing button to remain enabled while busyPerm is active (found=%v disabled=%v)", ok, stopBtn.Disabled)
	}
}

func countExactText(texts []string, want string) int {
	n := 0
	for _, s := range texts {
		if s == want {
			n++
		}
	}
	return n
}

// TestHostCapPermissionRowsExposeOneActionEach keeps the permission rows on a
// single entry: Authorize while the permission is missing and Open Settings
// once it is granted. A second guide button would duplicate the same flow.
func TestHostCapPermissionRowsExposeOneActionEach(t *testing.T) {
	a := newHostCapUITestApp(t)
	a.server.connected = true
	a.hostcap.loaded = true
	a.hostcap.status.ScreenRecording = kongd.HostCapPermissionDenied
	a.hostcap.status.Accessibility = kongd.HostCapPermissionDenied
	p := uiColors(false)
	render := func() *ui.Tester {
		return ui.NewTester(func(c *ui.Context) {
			a.hostCapSettingsSection(c, p, ui.RGB(255, 255, 255))
		}, 720, 420)
	}

	tt := render()
	tt.Frame()
	texts := tt.Texts()
	// Each button contributes its accessible name and its visible label node.
	if got := countExactText(texts, "Authorize"); got != 4 {
		t.Fatalf("denied rows show %d Authorize labels, want one button per permission; texts=%v", got, texts)
	}
	if got := countExactText(texts, "Open Settings"); got != 0 {
		t.Fatalf("denied rows show %d Open Settings labels, want none; texts=%v", got, texts)
	}

	a.hostcap.status.ScreenRecording = kongd.HostCapPermissionGranted
	tt = render()
	tt.Frame()
	texts = tt.Texts()
	if got := countExactText(texts, "Authorize"); got != 2 {
		t.Fatalf("one denied row shows %d Authorize labels, want one button; texts=%v", got, texts)
	}
	if got := countExactText(texts, "Open Settings"); got != 2 {
		t.Fatalf("one granted row shows %d Open Settings labels, want one button; texts=%v", got, texts)
	}
}

func saveHostCapSnapshot(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	renderDir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR"))
	if renderDir == "" {
		return
	}
	if err := os.MkdirAll(renderDir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(renderDir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}

func TestRemoteDesktopSessionQuickEntryAndHostPicker(t *testing.T) {
	a := newHostCapUITestApp(t)
	a.hub.hosts = []kongd.HostRecord{
		{ID: "host:studio", HostID: "hostid:studio", Label: "Studio Mac", Endpoints: []string{"p2p://studio"}},
		{ID: "host:mini", HostID: "hostid:mini", Label: "Mac mini", Endpoints: []string{"p2p://mini"}},
	}
	wl := a.ensureLayout()
	win := wl.activeWindow()
	remoteBlk := wl.createBlock(blockKindAgentChat)
	remoteBlk.ServerID = "host:studio"

	// Remote session resolves directly to its host and tooltip names that Mac.
	rec, ok := a.sessionRemoteDesktopHost(remoteBlk)
	if !ok || rec.ID != "host:studio" {
		t.Fatalf("sessionRemoteDesktopHost = (%+v, %v), want host:studio", rec, ok)
	}
	if !a.canQuickOpenRemoteDesktop(remoteBlk) {
		t.Fatalf("expected canQuickOpenRemoteDesktop true for remote session")
	}

	// Desktop session header keeps top chrome minimal (Remote desktop is managed in the Right Panel).
	ttDesktop := ui.NewTester(func(c *ui.Context) {
		p := uiColors(false)
		tx := a.tx(c)
		a.renderAgentWorkspaceHeaderActions(c, c.Theme(), p, uiMetrics(false), tx, wl, win, remoteBlk, p.Muted, 6, false)
	}, 420, 44)
	ttDesktop.Frame()
	if _, found := ttDesktop.AccessByRole(ui.RoleButton, "Open Studio Mac desktop"); found {
		t.Fatalf("did not expect remote desktop button in desktop session header")
	}

	// Right Panel "Open a surface" launcher exposes Remote desktop and opens the bound host.
	win.Layers[0].Layout = &SplitNode{BlockID: remoteBlk.ID}
	rpID := a.ensureWorkspaceRightPanelOpen(remoteBlk.ID)
	rpBlk := wl.Blocks[rpID]
	ttRightPanel := ui.NewTester(func(c *ui.Context) {
		p := uiColors(false)
		a.renderRightPanelBlock(c, c.Theme(), p, uiMetrics(false), rpBlk, false, 420)
	}, 420, 640)
	ttRightPanel.Frame()
	rdBtn, found := ttRightPanel.AccessByRole(ui.RoleButton, a.msg().RpSurfaceRemoteDesktop())
	if !found {
		t.Fatalf("right panel launcher missing Remote desktop surface button; texts=%v", ttRightPanel.Texts())
	}
	ttRightPanel.ClickAt(rdBtn.Bounds.X+rdBtn.Bounds.W/2, rdBtn.Bounds.Y+rdBtn.Bounds.H/2)
	ttRightPanel.Frame()
	if !a.remoteDesktopState().open || a.remoteDesktopState().recordID != "host:studio" {
		t.Fatalf("expected clicking Remote desktop in right panel to open host:studio, got open=%v recordID=%q",
			a.remoteDesktopState().open, a.remoteDesktopState().recordID)
	}
	a.closeRemoteDesktop(false)

	// Local session with multiple remote hosts opens the host picker dialog.
	localBlk := wl.createBlock(blockKindAgentChat)
	localBlk.ServerID = localServerID
	a.openRemoteDesktopForBlock(localBlk)
	if !a.remoteDesktopState().pickerOpen {
		t.Fatalf("expected host picker to open for local session with multiple remote hosts")
	}
	ttPicker := ui.NewTester(func(c *ui.Context) {
		a.remoteDesktopHostPickerDialog(c, uiColors(false))
	}, 420, 640)
	ttPicker.Frame()
	for _, want := range []string{"Choose a Mac to control", "Studio Mac", "Mac mini", "Manage devices"} {
		if !ttPicker.HasText(want) {
			t.Fatalf("host picker missing %q; texts=%v", want, ttPicker.Texts())
		}
	}
	saveHostCapSnapshot(t, ttPicker, "rd-host-picker-en")
}

func makeMockRemoteMacScreen(w, h int) *ui.Bitmap {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		ty := float64(y) / float64(h)
		for x := 0; x < w; x++ {
			tx := float64(x) / float64(w)
			// Sonoma-style deep twilight wallpaper gradient.
			r := uint8(24 + 42*tx + 35*(1-ty))
			g := uint8(34 + 28*ty + 22*tx)
			b := uint8(68 + 64*(1-ty) + 30*tx)
			img.SetRGBA(x, y, color.RGBA{R: r, G: g, B: b, A: 255})
		}
	}
	// Simulated macOS top menu bar (28px).
	for y := 0; y < 28 && y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 28, G: 32, B: 44, A: 255})
		}
	}
	// Simulated macOS code editor window in the center.
	wx0, wy0, wx1, wy1 := w/8, h/7, w*7/8, h*5/6
	for y := wy0; y < wy1; y++ {
		for x := wx0; x < wx1; x++ {
			c := color.RGBA{R: 22, G: 25, B: 34, A: 255}
			if y < wy0+32 {
				c = color.RGBA{R: 34, G: 38, B: 50, A: 255}
			} else if x < wx0+180 {
				c = color.RGBA{R: 27, G: 31, B: 42, A: 255}
			}
			img.SetRGBA(x, y, c)
		}
	}
	// Simulated macOS Dock at bottom center.
	dw := w * 2 / 5
	dx0, dx1 := (w-dw)/2, (w+dw)/2
	for y := h - 54; y < h-8; y++ {
		for x := dx0; x < dx1; x++ {
			img.SetRGBA(x, y, color.RGBA{R: 46, G: 52, B: 68, A: 255})
		}
	}
	return ui.NewBitmap(img)
}

func TestRemoteDesktopMobileFullScreenStageAndKeyboard(t *testing.T) {
	mockScreen := makeMockRemoteMacScreen(1280, 720)

	// A. Desktop 1280x800 stages (controlling + popovers + connecting).
	aDesk := newHostCapUITestApp(t)
	aDesk.prefs.Interface.Language = "zh-Hans"
	stD := aDesk.remoteDesktopState()
	stD.open = true
	stD.gen = 1
	stD.label = "kong-dev-remote"
	stD.phase = remoteDesktopStreaming
	stD.sessionID = "hcs_desk"
	stD.leaseID = "lease_desk"
	stD.codec = kongd.HostCapCodecHEVC
	stD.measuredFPS = 60
	stD.transportName = "iroh_rtp"
	stD.quality = rdQualityHigh
	stD.target = kongd.HostCapTarget{Kind: "display", DisplayID: 1}
	stD.displays = []kongd.HostCapDisplay{
		{ID: 1, Name: "Kuycon P32U", Width: 1920, Height: 1080},
		{ID: 2, Name: "Built-in Retina", Width: 1728, Height: 1117},
	}
	stD.windows = []kongd.HostCapWindow{
		{ID: 101, PID: 50, AppName: "Cursor", Title: "Kong — remote_desktop_ui.go"},
		{ID: 102, PID: 51, AppName: "Safari", Title: "Apple Developer Documentation"},
	}
	stD.frameW, stD.frameH = 1280, 720
	stD.jpeg = mockScreen
	stD.modifiers = map[string]bool{}

	ttDesk := ui.NewTester(func(c *ui.Context) {
		aDesk.remoteDesktopDesktopStage(c, uiColors(true), aDesk.tx(c), true, func() {})
	}, 1280, 800)
	ttDesk.Frame()
	for _, want := range []string{"kong-dev-remote", "Kuycon P32U", "控制中"} {
		if !ttDesk.HasText(want) {
			t.Fatalf("desktop stage missing %q; texts=%v", want, ttDesk.Texts())
		}
	}
	// Native macOS window must NOT render a redundant Windows-style close button
	// (macOS traffic lights on the left own Close/Minimize/Fullscreen).
	if _, found := ttDesk.AccessByRole(ui.RoleButton, "关闭"); found {
		t.Fatalf("native macOS window must not show redundant close button; texts=%v", ttDesk.Texts())
	}
	saveHostCapSnapshot(t, ttDesk, "v4-desktop-native-zh")

	stD.showDebugHUD = true
	ttDesk.Frame()
	for _, want := range []string{"HEVC", "1280x720", "60 fps"} {
		if !ttDesk.HasText(want) {
			t.Fatalf("debug HUD missing %q; texts=%v", want, ttDesk.Texts())
		}
	}
	saveHostCapSnapshot(t, ttDesk, "v4-desktop-debug-hud-zh")

	stD.showDebugHUD = false
	stD.clipMenuOpen = true
	ttDesk.Frame()
	for _, want := range []string{"自动同步剪贴板", "发送剪贴板", "拉取剪贴板"} {
		if !ttDesk.HasText(want) {
			t.Fatalf("clipboard popover missing %q; texts=%v", want, ttDesk.Texts())
		}
	}
	saveHostCapSnapshot(t, ttDesk, "v4-desktop-clipboard-pop-zh")

	stD.clipMenuOpen = false
	stD.cmdMenuOpen = true
	ttDesk.Frame()
	for _, want := range []string{"聚焦搜索", "显示桌面", "F1", "F12"} {
		if !ttDesk.HasText(want) {
			t.Fatalf("commands popover missing %q; texts=%v", want, ttDesk.Texts())
		}
	}
	saveHostCapSnapshot(t, ttDesk, "v4-desktop-cmd-fn-pop-zh")

	stD.cmdMenuOpen = false
	stD.targetMenuOpen = true
	ttDesk.Frame()
	saveHostCapSnapshot(t, ttDesk, "v4-desktop-target-pop-zh")

	stD.targetMenuOpen = false
	stD.infoMenuOpen = true
	ttDesk.Frame()
	saveHostCapSnapshot(t, ttDesk, "v4-desktop-info-pop-zh")

	// B. Mobile iPhone Portrait (390x844) & Landscape (844x390).
	a := newHostCapUITestApp(t)
	a.prefs.Interface.Language = "zh-Hans"
	mobile := false
	a.platformDesktopOverride = &mobile
	st := a.remoteDesktopState()
	st.open = true
	st.gen = 1
	st.label = "kong-dev-remote"
	st.phase = remoteDesktopStreaming
	st.sessionID = "hcs_mobile"
	st.leaseID = "lease_mobile"
	st.codec = kongd.HostCapCodecHEVC
	st.measuredFPS = 60
	st.transportName = "iroh_rtp"
	st.quality = rdQualityHigh
	st.target = kongd.HostCapTarget{Kind: "display", DisplayID: 1}
	st.displays = []kongd.HostCapDisplay{
		{ID: 1, Name: "Kuycon P32U", Width: 1920, Height: 1080},
		{ID: 2, Name: "Built-in Retina", Width: 1728, Height: 1117},
	}
	st.frameW, st.frameH = 1280, 720
	st.jpeg = mockScreen
	st.trackpadMode = true
	st.cursorNX, st.cursorNY = 0.56, 0.44
	st.modifiers = map[string]bool{}
	st.modLocked = map[string]bool{}

	// 1. Mobile Portrait: Letterbox-docked glass capsule bar in top black area + Virtual Cursor + Portrait Trackpad Zone + Thumb Capsule.
	tt := ui.NewTester(func(c *ui.Context) {
		a.updateViewportProfile(c)
		a.remoteDesktopDialog(c, uiColors(true))
	}, 390, 844)
	tt.Frame()
	for _, want := range []string{"kong-dev-remote", "右键", "触控板区域"} {
		if !tt.HasText(want) {
			t.Fatalf("mobile portrait controlling missing %q; texts=%v", want, tt.Texts())
		}
	}
	saveHostCapSnapshot(t, tt, "v4-mobile-portrait-docked-zh")

	// 2. Mobile Portrait with 4-capsule Keyboard Accessory Bar + Locked Cmd + Sticky Shift + F1–F12 row open.
	st.keyboardOpen = true
	st.fnKeysOpen = true
	st.modifiers["cmd"] = true
	st.modLocked["cmd"] = true
	st.modifiers["shift"] = true
	tt.Frame()
	for _, want := range []string{"⌘C", "⌘V", "⌘Space", "Esc", "Tab", "Fn", "F1", "F12"} {
		if !tt.HasText(want) {
			t.Fatalf("mobile keyboard bar missing %q; texts=%v", want, tt.Texts())
		}
	}
	saveHostCapSnapshot(t, tt, "v4-mobile-portrait-kb-capsules-zh")

	// 3. Mobile Portrait with Control-Center Quick Control Sheet open.
	st.keyboardOpen = false
	st.fnKeysOpen = false
	st.mobileSheetOpen = true
	tt.Frame()
	for _, want := range []string{"操作模式", "触控板", "直触", "仅观看", "画面质量", "高清 60fps", "Kuycon P32U", "性能监控面板"} {
		if !tt.HasText(want) {
			t.Fatalf("mobile control sheet missing %q; texts=%v", want, tt.Texts())
		}
	}
	saveHostCapSnapshot(t, tt, "v4-mobile-portrait-sheet-zh")

	// 4. Mobile Landscape (844x390) edge-to-edge with 34x14 chevron pull-handle + expanded glass capsule bar!
	st.mobileSheetOpen = false
	st.zoom = 1.5
	st.mobileToolbarExpanded = false
	st.lastCanvasW, st.lastCanvasH = 844, 390
	ttLand := ui.NewTester(func(c *ui.Context) {
		a.updateViewportProfile(c)
		a.remoteDesktopDialog(c, uiColors(true))
	}, 844, 390)
	ttLand.Frame()
	saveHostCapSnapshot(t, ttLand, "v4-mobile-landscape-pullhandle-zh")

	st.mobileToolbarExpanded = true
	ttLand.Frame()
	saveHostCapSnapshot(t, ttLand, "v4-mobile-landscape-expanded-zh")
}

func TestRemoteDesktopScaleAndThreeStateModifiersAndDockMode(t *testing.T) {
	// 1. Scale Fit <-> 1:1 Actual Size.
	a := newHostCapUITestApp(t)
	st := a.remoteDesktopState()
	st.frameW, st.frameH = 1920, 1080
	st.lastCanvasW, st.lastCanvasH = 960, 540
	st.zoom = 1
	if got := remoteDesktopActualScale(st); got < 1.99 || got > 2.01 {
		t.Fatalf("actual scale = %v, want 2.0", got)
	}
	a.remoteDesktopToggleScale()
	if !st.scaleActual || st.zoom < 1.99 {
		t.Fatalf("expected 1:1 scale ~2.0, got zoom=%v scaleActual=%v", st.zoom, st.scaleActual)
	}
	a.remoteDesktopToggleScale()
	if st.scaleActual || st.zoom != 1 {
		t.Fatalf("expected reset to Fit (1.0), got zoom=%v scaleActual=%v", st.zoom, st.scaleActual)
	}

	// 2. 3-state modifier keys: single tap -> sticky, double tap -> locked, consume clears sticky only.
	t0 := time.Now()
	a.remoteDesktopTapModifier("cmd", "command", t0)
	if !st.modifiers["cmd"] || st.modLocked["cmd"] {
		t.Fatalf("first tap should set sticky only: mods=%v locked=%v", st.modifiers, st.modLocked)
	}
	a.remoteDesktopTapModifier("cmd", "command", t0.Add(200*time.Millisecond))
	if !st.modifiers["cmd"] || !st.modLocked["cmd"] {
		t.Fatalf("double tap should lock modifier: mods=%v locked=%v", st.modifiers, st.modLocked)
	}
	a.remoteDesktopTapModifier("shift", "shift", t0.Add(250*time.Millisecond))
	a.remoteDesktopConsumeStickyModifiers()
	if st.modifiers["shift"] {
		t.Fatalf("one-shot shift should clear after consume")
	}
	if !st.modifiers["cmd"] || !st.modLocked["cmd"] {
		t.Fatalf("locked cmd must stay active after consume")
	}
	a.remoteDesktopTapModifier("cmd", "command", t0.Add(900*time.Millisecond))
	if st.modifiers["cmd"] || st.modLocked["cmd"] {
		t.Fatalf("tap while locked must unlock and release")
	}

	// 3. Letterbox-aware ToolbarDock geometry.
	if mode, _, _ := remoteDesktopMobileDockMode(390, 844, 0, 0, 1920, 1080, 1); mode != rdDockTop {
		t.Fatalf("iPhone portrait 16:9 should dock in top letterbox, got %v", mode)
	}
	if mode, _, _ := remoteDesktopMobileDockMode(844, 390, 0, 0, 1280, 1024, 1); mode != rdDockLeft {
		t.Fatalf("wide landscape with pillarbox should dock in left letterbox, got %v", mode)
	}
	if mode, _, _ := remoteDesktopMobileDockMode(844, 390, 0, 0, 1920, 1080, 1.5); mode != rdDockOverlay {
		t.Fatalf("zoomed edge-to-edge view should use pull-handle overlay, got %v", mode)
	}

	// 4. Clean window title formatting (never emit leading or trailing '·').
	if got := remoteDesktopWindowLabel(kongd.HostCapWindow{Title: "StatusIndicator"}, "Fallback"); got != "StatusIndicator" {
		t.Fatalf("empty AppName = %q, want StatusIndicator", got)
	}
	if got := remoteDesktopWindowLabel(kongd.HostCapWindow{AppName: "Finder"}, "Fallback"); got != "Finder" {
		t.Fatalf("empty Title = %q, want Finder", got)
	}
	if got := remoteDesktopWindowLabel(kongd.HostCapWindow{AppName: "Finder", Title: "Users"}, "Fallback"); got != "Finder · Users" {
		t.Fatalf("both set = %q, want Finder · Users", got)
	}
	if got := remoteDesktopWindowLabel(kongd.HostCapWindow{AppName: "Notes", Title: "Notes"}, "Fallback"); got != "Notes" {
		t.Fatalf("duplicate title = %q, want Notes", got)
	}
}

type fakeRemoteSurface struct{ h uintptr }

func (f fakeRemoteSurface) NativeView() uintptr { return f.h }

// TestRemoteDesktopCanvasInputDoesNotUseExpiredElement guards against capturing
// the transient ui.Element inside HandleInput (which panics in MyGo when
// handleChecks/MYGO_INSPECTOR is active on the first pointer/key event) and
// verifies pointer/keyboard input reaches the canvas even when a NativeView
// video layer is active.
func TestRemoteDesktopCanvasInputDoesNotUseExpiredElement(t *testing.T) {
	a := newHostCapUITestApp(t)
	st := a.remoteDesktopState()
	st.open = true
	st.gen = 1
	st.label = "Studio Mac"
	st.phase = remoteDesktopStreaming
	st.sessionID = "hcs_1"
	st.leaseID = "lease_1"
	st.codec = kongd.HostCapCodecHEVC
	st.surface = fakeRemoteSurface{h: 1}
	st.stream = &kongd.HostCapStream{}
	st.target = kongd.HostCapTarget{Kind: "display", DisplayID: 1}
	st.frameW, st.frameH = 1920, 1080
	st.modifiers = map[string]bool{}

	tt := ui.NewTester(func(c *ui.Context) {
		a.remoteDesktopDesktopStage(c, uiColors(true), a.tx(c), true, func() {})
	}, 1200, 760)
	tt.Frame()
	// Advance a second pass so any captured element from pass 1 is expired.
	tt.Frame()

	// Exercise hover, click, right-click, drag, scroll, pinch, and keyboard input
	// directly on the video canvas across frames.
	tt.Move(600, 400)
	tt.ClickAt(600, 400)
	if st.cursorNX <= 0.45 || st.cursorNX >= 0.55 || st.cursorNY <= 0.45 || st.cursorNY >= 0.55 {
		t.Fatalf("expected click at canvas center to update cursorNX/Y near (0.5, 0.5), got (%v, %v)", st.cursorNX, st.cursorNY)
	}
	tt.RightClickAt(620, 410)
	tt.Press(500, 350)
	tt.Move(580, 420)
	tt.Release(580, 420)
	tt.Scroll(600, 400, 0, -24)
	tt.Pinch(600, 400, 1.25)
	tt.Key(0, ui.KeyA)
	tt.Type("hello")
	tt.Frame()
}

func TestRemoteDesktopFullParityHUDAndFourStateModifiersAndPrefs(t *testing.T) {
	a := newHostCapUITestApp(t)
	a.prefs.Interface.Language = "zh-Hans"
	st := a.remoteDesktopState()

	// 1. 4-state modifier: press-and-hold >= 300ms releases immediately on lift.
	t0 := time.Now()
	a.remoteDesktopModifierPressDown("cmd", "command", t0)
	if !st.modifiers["cmd"] || !st.modHolding["cmd"] {
		t.Fatalf("expected holding cmd on down: mods=%v holding=%v", st.modifiers, st.modHolding)
	}
	a.remoteDesktopModifierPressUp("cmd", "command", t0.Add(350*time.Millisecond))
	if st.modifiers["cmd"] || st.modLocked["cmd"] {
		t.Fatalf("expected hold release on lift after 350ms: mods=%v locked=%v", st.modifiers, st.modLocked)
	}

	// Quick tap -> sticky, quick double-tap -> locked.
	t1 := t0.Add(1 * time.Second)
	a.remoteDesktopModifierPressDown("alt", "alt", t1)
	a.remoteDesktopModifierPressUp("alt", "alt", t1.Add(80*time.Millisecond))
	if !st.modifiers["alt"] || st.modLocked["alt"] {
		t.Fatalf("quick tap should set sticky alt: mods=%v locked=%v", st.modifiers, st.modLocked)
	}
	a.remoteDesktopModifierPressDown("alt", "alt", t1.Add(180*time.Millisecond))
	a.remoteDesktopModifierPressUp("alt", "alt", t1.Add(240*time.Millisecond))
	if !st.modifiers["alt"] || !st.modLocked["alt"] {
		t.Fatalf("quick second tap should lock alt: mods=%v locked=%v", st.modifiers, st.modLocked)
	}

	// 2. Customizable toolbar & Quick Input preferences.
	if a.isRDToolbarItemHidden("audio") {
		t.Fatal("audio button should be visible by default")
	}
	a.toggleRDToolbarItemHidden("audio")
	if !a.isRDToolbarItemHidden("audio") {
		t.Fatal("audio button should be hidden after toggle")
	}
	a.toggleRDToolbarItemHidden("audio")
	if a.isRDToolbarItemHidden("audio") {
		t.Fatal("audio button should be visible again after second toggle")
	}
	a.addRDQuickInput("Deploy", "git status")
	if len(a.prefs.RemoteDesktop.QuickInputs) != 1 || a.prefs.RemoteDesktop.QuickInputs[0].Label != "Deploy" {
		t.Fatalf("unexpected quick inputs: %+v", a.prefs.RemoteDesktop.QuickInputs)
	}

	// 3. Render full DebugInfoView (with RTT, Decode, Bitrate, Stutters, 40-bar StutterTimeline) + Drop overlay.
	desktop := true
	a.platformDesktopOverride = &desktop
	st.open = true
	st.gen = 1
	st.label = "Mac Studio"
	st.phase = remoteDesktopStreaming
	st.sessionID = "hcs_full"
	st.leaseID = "lease_full"
	st.codec = kongd.HostCapCodecHEVC
	st.hdrEnabled = true
	st.audioEnabled = true
	st.frameW, st.frameH = 2560, 1440
	st.shownFPS = 60
	st.rttMs = 14
	st.decodeMs = 2.4
	st.bitrateBps = 12_500_000
	st.frameDecoded = 420
	st.frameDrops = 1
	st.stutters = 2
	st.stutterTimeline = []float64{16, 16, 17, 65, 16, 18, 92, 16}
	st.target = kongd.HostCapTarget{Kind: "display", DisplayID: 1}
	st.displays = []kongd.HostCapDisplay{{ID: 1, Name: "Studio Display", Width: 2560, Height: 1440}}
	st.displayModes = []kongd.HostCapDisplayMode{
		{Width: 2560, Height: 1440, HiDPI: true, RefreshRate: 60, Current: true},
		{Width: 1920, Height: 1080, HiDPI: true, RefreshRate: 60},
	}
	st.showDebugHUD = true
	st.dropHover = true

	tt := ui.NewTester(func(c *ui.Context) {
		a.remoteDesktopWindowView(c)
	}, 1240, 780)
	tt.Frame()
	for _, want := range []string{"HEVC HDR", "14 ms", "2.4 ms", "12.5 Mbps", "卡顿次数", "松开以发送到远端桌面"} {
		if !tt.HasText(want) {
			t.Fatalf("full parity desktop view missing %q; texts=%v", want, tt.Texts())
		}
	}
	st.dropHover = false
	st.cmdMenuOpen = true
	tt.Frame()
	for _, want := range []string{"快捷输入", "Deploy"} {
		if !tt.HasText(want) {
			t.Fatalf("commands popover missing %q; texts=%v", want, tt.Texts())
		}
	}
	st.cmdMenuOpen = false
	st.targetMenuOpen = true
	tt.Frame()
	for _, want := range []string{"分辨率", "恢复默认分辨率", "1920 × 1080"} {
		if !tt.HasText(want) {
			t.Fatalf("target popover missing %q; texts=%v", want, tt.Texts())
		}
	}

	a.removeRDQuickInput(a.prefs.RemoteDesktop.QuickInputs[0].ID)
	if len(a.prefs.RemoteDesktop.QuickInputs) != 0 {
		t.Fatalf("quick input should be removed: %+v", a.prefs.RemoteDesktop.QuickInputs)
	}
}

func TestRemoteDesktopRouteAFeatures(t *testing.T) {
	// 1. Virtual display logical sizing preserves portrait/landscape aspect and HiDPI bounds.
	pw, ph := remoteDesktopVirtualDisplayLogicalSize(393, 852)
	if pw >= ph || pw < 480 || ph < 800 || ph > 1280 || pw%2 != 0 || ph%2 != 0 {
		t.Fatalf("portrait virtual size = %dx%d, want even portrait >=480x800 <=1280", pw, ph)
	}
	lw, lh := remoteDesktopVirtualDisplayLogicalSize(852, 393)
	if lw <= lh || lw < 800 || lh < 480 || lw > 1280 || lw%2 != 0 || lh%2 != 0 {
		t.Fatalf("landscape virtual size = %dx%d, want even landscape >=800x480 <=1280", lw, lh)
	}

	// 2. Cursor scale clamping and Chroma444 <-> HDR mutual exclusion.
	a := newHostCapUITestApp(t)
	a.prefs.Interface.Language = "zh-Hans"
	st := a.remoteDesktopState()
	if got := remoteDesktopEffectiveCursorScale(0); got != 1.0 {
		t.Fatalf("default cursor scale = %v, want 1.0", got)
	}
	a.remoteDesktopSetCursorScale(1.5)
	if st.cursorScale != 1.5 {
		t.Fatalf("cursorScale = %v, want 1.5", st.cursorScale)
	}
	a.remoteDesktopToggleChroma444()
	if !st.chroma444Enabled || st.hdrEnabled {
		t.Fatalf("expected chroma444 on & hdr off: chroma444=%v hdr=%v", st.chroma444Enabled, st.hdrEnabled)
	}
	a.remoteDesktopToggleHDR()
	if st.chroma444Enabled || !st.hdrEnabled {
		t.Fatalf("enabling HDR must disable chroma444: chroma444=%v hdr=%v", st.chroma444Enabled, st.hdrEnabled)
	}

	// 3. Desktop Info Popover & Target Popover render HEVC 4:4:4 and Adaptive Virtual Display.
	st.open = true
	st.phase = remoteDesktopStreaming
	st.target = kongd.HostCapTarget{Kind: "display", DisplayID: 1}
	st.displays = []kongd.HostCapDisplay{{ID: 1, Name: "Built-in", Width: 1728, Height: 1117, IsMain: true}}
	st.status.RemoteDesktopControl = true
	st.status.AccessibilityReady = true
	st.leaseID = "lease-1"
	st.infoMenuOpen = true
	tt := ui.NewTester(func(c *ui.Context) {
		a.remoteDesktopWindowView(c)
	}, 1240, 780)
	tt.Frame()
	if !tt.HasText("HEVC 4:4:4 锐利文字") {
		t.Fatalf("info popover missing HEVC 4:4:4 switch; texts=%v", tt.Texts())
	}
	saveHostCapSnapshot(t, tt, "routea-desktop-info-zh")
	st.infoMenuOpen = false
	st.targetMenuOpen = true
	tt.Frame()
	if !tt.HasText("自适应虚拟屏") {
		t.Fatalf("target popover missing Adaptive virtual display; texts=%v", tt.Texts())
	}
	saveHostCapSnapshot(t, tt, "routea-desktop-target-zh")

	// 4. Mobile sheet renders Pointer Size (1x/1.5x/2x), Adaptive Virtual Display, and HEVC 4:4:4.
	st.targetMenuOpen = false
	st.mobileSheetOpen = true
	ttMob := ui.NewTester(func(c *ui.Context) {
		a.updateViewportProfile(c)
		a.remoteDesktopDialog(c, uiColors(true))
	}, 393, 852)
	ttMob.Frame()
	for _, want := range []string{"指针大小", "1.5×", "自适应虚拟屏", "HEVC 4:4:4 锐利文字"} {
		if !ttMob.HasText(want) {
			t.Fatalf("mobile sheet missing %q; texts=%v", want, ttMob.Texts())
		}
	}
	saveHostCapSnapshot(t, ttMob, "routea-mobile-sheet-zh")
}
