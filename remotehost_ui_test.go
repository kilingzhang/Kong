//go:build !ios && !android

package main

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongd"
	"kong/internal/remoteview"
)

func newRemoteHostUITestApp(t *testing.T) *app {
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
				st.target = kongd.RemoteHostTarget{Kind: "display", DisplayID: 1}
				st.decoder.frameW, st.decoder.frameH = 1440, 900
				st.displays = []kongd.RemoteHostDisplay{{ID: 1, Name: "Built-in"}}
			},
			expect: []string{"Take control", "Built-in"},
		},
		{
			name: "window is view only",
			setup: func(st *remoteDesktopState) {
				st.phase = remoteDesktopStreaming
				st.target = kongd.RemoteHostTarget{Kind: "window", WindowID: 9, PID: 42}
				st.windows = []kongd.RemoteHostWindow{{ID: 9, PID: 42, AppName: "Notes", Title: "Draft"}}
			},
			expect: []string{"View only", "Notes · Draft"},
			absent: []string{"Take control"},
		},
		{
			name: "control lease conflict",
			setup: func(st *remoteDesktopState) {
				st.phase = remoteDesktopStreaming
				st.target = kongd.RemoteHostTarget{Kind: "display", DisplayID: 1}
				st.detail = "control_lease_conflict"
			},
			expect: []string{"Another device is controlling that Mac."},
		},
		{
			name: "holding control shows control pill and command menu",
			setup: func(st *remoteDesktopState) {
				st.phase = remoteDesktopStreaming
				st.target = kongd.RemoteHostTarget{Kind: "display", DisplayID: 1}
				st.leaseID = "lease_1"
				st.menusA.cmdMenuOpen = true
			},
			expect: []string{"In control", "Spotlight", "Cmd", "Esc", "Tab", "Send clipboard", "Pull clipboard"},
			absent: []string{"Take control"},
		},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			a := newRemoteHostUITestApp(t)
			st := a.remoteDesktopState()
			st.open = true
			st.gen = 1
			st.label = "Studio Mac"
			st.softKB.modifiers = map[string]bool{}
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

func TestRemoteHostDeviceControlsShowSwitchesForAnyPairedDevice(t *testing.T) {
	a := newRemoteHostUITestApp(t)
	device := kongd.PairedClientSummary{ID: "pc_1", Label: "Paired iPad"}
	tt := ui.NewTester(func(c *ui.Context) {
		a.remoteHostDeviceControls(c, uiColors(false), device)
	}, 420, 200)
	tt.Frame()
	if !tt.HasText("View") || !tt.HasText("Control") {
		t.Fatalf("every paired device must expose View and Control switches directly; texts: %v", tt.Texts())
	}
}

func TestRemoteHostDeviceControlsDesktopSwitches(t *testing.T) {
	a := newRemoteHostUITestApp(t)
	device := kongd.PairedClientSummary{
		ID:                 "pc_2",
		Label:              "iPad",
		HostScreenView:     true,
		HostDesktopControl: false,
	}
	tt := ui.NewTester(func(c *ui.Context) {
		a.remoteHostDeviceControls(c, uiColors(false), device)
	}, 420, 200)
	tt.Frame()
	if !tt.HasText("View") || !tt.HasText("Control") {
		t.Fatalf("a paired device must show both switches; texts: %v", tt.Texts())
	}
}

func TestRemoteDesktopEventModifiersMergeStickyAndHeld(t *testing.T) {
	st := &remoteDesktopState{
		softKB: rdSoftKeyboardState{
			modifiers: map[string]bool{"cmd": true, "shift": false},
		},
	}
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
	a := newRemoteHostUITestApp(t)
	st := a.remoteDesktopState()
	st.open = true
	st.gen = 1
	st.phase = remoteDesktopStreaming
	st.sessionID = "session-old"
	st.leaseID = "lease-old"
	st.target = kongd.RemoteHostTarget{Kind: "display", DisplayID: 1}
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
	if st.softKB.pausedAt.IsZero() || !st.softKB.pausedForBackground {
		t.Fatalf("pause was not recorded: %+v", st)
	}
}

func TestRemoteDesktopResetKeepsMonotonicGeneration(t *testing.T) {
	a := newRemoteHostUITestApp(t)
	st := a.remoteDesktopState()
	st.gen = 5
	st.sessionID = "session-old"
	st.leaseID = "lease-old"
	st.decoder.jpeg = &ui.Bitmap{}
	st.stream = nil
	st.reset()
	if st.gen != 6 {
		t.Fatalf("gen = %d, want 6: a reopened dialog must not reuse an old generation", st.gen)
	}
	if st.sessionID != "" || st.leaseID != "" || st.decoder.jpeg != nil {
		t.Fatalf("reset left stale session state: %+v", st)
	}
}

func TestRemoteHostPermissionBusyDoesNotLockOtherSettingsActions(t *testing.T) {
	a := newRemoteHostUITestApp(t)
	a.server.connected = true
	a.setTestGateway(newFakeGateway("host:local"))
	a.remoteHost.loaded = true
	a.remoteHost.status.ActiveSessions = 1
	a.remoteHost.busyPerm = "screen_recording:guide"
	p := uiColors(false)
	tt := ui.NewTester(func(c *ui.Context) {
		a.remoteHostSettingsSection(c, p, ui.RGB(255, 255, 255))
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

// TestRemoteHostPermissionRowsExposeOneActionEach keeps the permission rows on a
// single entry: Authorize while the permission is missing and Open Settings
// once it is granted. A second guide button would duplicate the same flow.
func TestRemoteHostPermissionRowsExposeOneActionEach(t *testing.T) {
	a := newRemoteHostUITestApp(t)
	a.server.connected = true
	a.remoteHost.loaded = true
	a.remoteHost.status.ScreenRecording = kongd.RemoteHostPermissionDenied
	a.remoteHost.status.Accessibility = kongd.RemoteHostPermissionDenied
	p := uiColors(false)
	render := func() *ui.Tester {
		return ui.NewTester(func(c *ui.Context) {
			a.remoteHostSettingsSection(c, p, ui.RGB(255, 255, 255))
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

	a.remoteHost.status.ScreenRecording = kongd.RemoteHostPermissionGranted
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

func TestRemoteHostAutoUnlockAndKeepAwakeSettingsRows(t *testing.T) {
	a := newRemoteHostUITestApp(t)
	a.server.connected = true
	a.setTestGateway(newFakeGateway("host:local"))
	a.remoteHost.loaded = true
	a.remoteHost.status.KeepAwake = true
	p := uiColors(false)
	render := func() *ui.Tester {
		tt := ui.NewTester(func(c *ui.Context) {
			a.remoteHostSettingsSection(c, p, ui.RGB(255, 255, 255))
		}, 760, 720)
		tt.Frame()
		return tt
	}

	// Off state: shows a single Enable button, zero plumbing rows or open inputs.
	tt := render()
	texts := tt.Texts()
	for _, want := range []string{"Keep Mac awake", "Auto-unlock when locked", "Enable"} {
		if countExactText(texts, want) == 0 {
			t.Fatalf("missing expected settings label %q; texts=%v", want, texts)
		}
	}
	for _, unwanted := range []string{"Install", "LoginWindow service", "macOS Screen Sharing", "Save", "Disable"} {
		if countExactText(texts, unwanted) != 0 {
			t.Fatalf("unexpected label %q in off state; texts=%v", unwanted, texts)
		}
	}

	// Clicking Enable opens the password prompt dialog.
	if _, ok := tt.AccessByRole(ui.RoleButton, "Enable"); !ok {
		t.Fatalf("Enable button not found")
	}
	tt.Click("Enable")
	tt.Frame()
	if !a.remoteHost.unlockEditing {
		t.Fatal("clicking Enable must open the password prompt dialog")
	}
	texts = tt.Texts()
	for _, want := range []string{"Enable auto-unlock", "Mac login password", "Cancel"} {
		if countExactText(texts, want) == 0 {
			t.Fatalf("missing password modal label %q; texts=%v", want, texts)
		}
	}

	// Enabled + ready state: shows Password + Disable buttons, zero plumbing rows.
	a.remoteHost.unlockEditing = false
	a.remoteHost.status.AutoUnlockEnabled = true
	a.remoteHost.status.AutoUnlockPasswordSet = true
	a.remoteHost.status.ScreenSharingEnabled = true
	tt = render()
	texts = tt.Texts()
	for _, want := range []string{
		"Enabled · password saved in this Mac's Keychain",
		"Password",
		"Disable",
	} {
		if countExactText(texts, want) == 0 {
			t.Fatalf("missing enabled-state label %q; texts=%v", want, texts)
		}
	}
}

func saveRemoteHostSnapshot(t *testing.T, tt *ui.Tester, name string) {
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
	a := newRemoteHostUITestApp(t)
	a.gw.hosts = []kongd.HostRecord{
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
		a.renderAgentWorkspaceHeaderActions(c, c.Theme(), p, uiMetrics(false), tx, wl, win, remoteBlk, p.Muted, 6, false, 420)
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
		a.renderRightPanelBlock(c, c.Theme(), p, uiMetrics(false), rpBlk, false, 420, false)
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
	saveRemoteHostSnapshot(t, ttPicker, "rd-host-picker-en")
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
	aDesk := newRemoteHostUITestApp(t)
	aDesk.prefs.Interface.Language = "zh-Hans"
	stD := aDesk.remoteDesktopState()
	stD.open = true
	stD.gen = 1
	stD.label = "kong-dev-remote"
	stD.phase = remoteDesktopStreaming
	stD.sessionID = "rhs_desk"
	stD.leaseID = "lease_desk"
	stD.codec = kongd.RemoteHostCodecHEVC
	stD.decoder.measuredFPS = 60
	stD.decoder.transportName = "iroh_rtp"
	stD.quality = rdQualityHigh
	stD.target = kongd.RemoteHostTarget{Kind: "display", DisplayID: 1}
	stD.displays = []kongd.RemoteHostDisplay{
		{ID: 1, Name: "Kuycon P32U", Width: 1920, Height: 1080},
		{ID: 2, Name: "Built-in Retina", Width: 1728, Height: 1117},
	}
	stD.windows = []kongd.RemoteHostWindow{
		{ID: 101, PID: 50, AppName: "Cursor", Title: "Kong — remote_desktop_ui.go"},
		{ID: 102, PID: 51, AppName: "Safari", Title: "Apple Developer Documentation"},
	}
	stD.decoder.frameW, stD.decoder.frameH = 1280, 720
	stD.decoder.jpeg = mockScreen
	stD.softKB.modifiers = map[string]bool{}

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
	saveRemoteHostSnapshot(t, ttDesk, "v4-desktop-native-zh")

	stD.unlockUI.showDebugHUD = true
	ttDesk.Frame()
	for _, want := range []string{"HEVC", "1280x720", "60 fps"} {
		if !ttDesk.HasText(want) {
			t.Fatalf("debug HUD missing %q; texts=%v", want, ttDesk.Texts())
		}
	}
	saveRemoteHostSnapshot(t, ttDesk, "v4-desktop-debug-hud-zh")

	stD.unlockUI.showDebugHUD = false
	stD.menusA.clipMenuOpen = true
	ttDesk.Frame()
	for _, want := range []string{"自动同步剪贴板", "发送剪贴板", "拉取剪贴板"} {
		if !ttDesk.HasText(want) {
			t.Fatalf("clipboard popover missing %q; texts=%v", want, ttDesk.Texts())
		}
	}
	saveRemoteHostSnapshot(t, ttDesk, "v4-desktop-clipboard-pop-zh")

	stD.menusA.clipMenuOpen = false
	stD.menusA.cmdMenuOpen = true
	ttDesk.Frame()
	for _, want := range []string{"聚焦搜索", "显示桌面", "F1", "F12"} {
		if !ttDesk.HasText(want) {
			t.Fatalf("commands popover missing %q; texts=%v", want, ttDesk.Texts())
		}
	}
	saveRemoteHostSnapshot(t, ttDesk, "v4-desktop-cmd-fn-pop-zh")

	stD.menusA.cmdMenuOpen = false
	stD.menusA.targetMenuOpen = true
	ttDesk.Frame()
	saveRemoteHostSnapshot(t, ttDesk, "v4-desktop-target-pop-zh")

	stD.menusA.targetMenuOpen = false
	stD.menusA.infoMenuOpen = true
	ttDesk.Frame()
	saveRemoteHostSnapshot(t, ttDesk, "v4-desktop-info-pop-zh")

	// B. Mobile iPhone Portrait (390x844) & Landscape (844x390).
	a := newRemoteHostUITestApp(t)
	a.prefs.Interface.Language = "zh-Hans"
	mobile := false
	a.compactNavB.platformDesktopOverride = &mobile
	st := a.remoteDesktopState()
	st.open = true
	st.gen = 1
	st.label = "kong-dev-remote"
	st.phase = remoteDesktopStreaming
	st.sessionID = "rhs_mobile"
	st.leaseID = "lease_mobile"
	st.codec = kongd.RemoteHostCodecHEVC
	st.decoder.measuredFPS = 60
	st.decoder.transportName = "iroh_rtp"
	st.quality = rdQualityHigh
	st.appLib.viewMode = rdViewModeDesktop
	st.target = kongd.RemoteHostTarget{Kind: "display", DisplayID: 1}
	st.displays = []kongd.RemoteHostDisplay{
		{ID: 1, Name: "Kuycon P32U", Width: 1920, Height: 1080},
		{ID: 2, Name: "Built-in Retina", Width: 1728, Height: 1117},
	}
	st.decoder.frameW, st.decoder.frameH = 1280, 720
	st.decoder.jpeg = mockScreen
	st.cursorClip.trackpadMode = true
	st.cursorClip.cursorNX, st.cursorClip.cursorNY = 0.56, 0.44
	st.softKB.modifiers = map[string]bool{}
	st.softKB.modLocked = map[string]bool{}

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
	saveRemoteHostSnapshot(t, tt, "v4-mobile-portrait-docked-zh")

	// 2. Mobile Portrait with 4-capsule Keyboard Accessory Bar + Locked Cmd + Sticky Shift + F1–F12 row open.
	st.softKB.keyboardOpen = true
	st.unlockUI.fnKeysOpen = true
	st.softKB.modifiers["cmd"] = true
	st.softKB.modLocked["cmd"] = true
	st.softKB.modifiers["shift"] = true
	tt.Frame()
	for _, want := range []string{"⌘C", "⌘V", "⌘Space", "Esc", "Tab", "Fn", "F1", "F12"} {
		if !tt.HasText(want) {
			t.Fatalf("mobile keyboard bar missing %q; texts=%v", want, tt.Texts())
		}
	}
	saveRemoteHostSnapshot(t, tt, "v4-mobile-portrait-kb-capsules-zh")

	// 3. Mobile Portrait with Control-Center Quick Control Sheet open.
	st.softKB.keyboardOpen = false
	st.unlockUI.fnKeysOpen = false
	st.menusA.mobileSheetOpen = true
	tt.Frame()
	for _, want := range []string{"操作模式", "触控板", "直触", "仅观看", "画面质量", "高清", "帧率上限", "60 fps", "120 fps", "144 fps", "Kuycon P32U", "性能监控面板"} {
		if !tt.HasText(want) {
			t.Fatalf("mobile control sheet missing %q; texts=%v", want, tt.Texts())
		}
	}
	saveRemoteHostSnapshot(t, tt, "v4-mobile-portrait-sheet-zh")

	// 4. Mobile Landscape (844x390) edge-to-edge with 34x14 chevron pull-handle + expanded glass capsule bar!
	st.menusA.mobileSheetOpen = false
	st.zoom = 1.5
	st.menusA.mobileToolbarExpanded = false
	st.viewportHUD.lastCanvasW, st.viewportHUD.lastCanvasH = 844, 390
	ttLand := ui.NewTester(func(c *ui.Context) {
		a.updateViewportProfile(c)
		a.remoteDesktopDialog(c, uiColors(true))
	}, 844, 390)
	ttLand.Frame()
	saveRemoteHostSnapshot(t, ttLand, "v4-mobile-landscape-pullhandle-zh")

	st.menusA.mobileToolbarExpanded = true
	ttLand.Frame()
	saveRemoteHostSnapshot(t, ttLand, "v4-mobile-landscape-expanded-zh")
}

func TestRemoteDesktopScaleAndThreeStateModifiersAndDockMode(t *testing.T) {
	// 1. Scale Fit <-> 1:1 Actual Size.
	a := newRemoteHostUITestApp(t)
	st := a.remoteDesktopState()
	st.decoder.frameW, st.decoder.frameH = 1920, 1080
	st.viewportHUD.lastCanvasW, st.viewportHUD.lastCanvasH = 960, 540
	st.zoom = 1
	if got := remoteDesktopActualScale(st); got < 1.99 || got > 2.01 {
		t.Fatalf("actual scale = %v, want 2.0", got)
	}
	a.remoteDesktopToggleScale()
	if !st.viewportHUD.scaleActual || st.zoom < 1.99 {
		t.Fatalf("expected 1:1 scale ~2.0, got zoom=%v scaleActual=%v", st.zoom, st.viewportHUD.scaleActual)
	}
	a.remoteDesktopToggleScale()
	if st.viewportHUD.scaleActual || st.zoom != 1 {
		t.Fatalf("expected reset to Fit (1.0), got zoom=%v scaleActual=%v", st.zoom, st.viewportHUD.scaleActual)
	}

	// 2. 3-state modifier keys: single tap -> sticky, double tap -> locked, consume clears sticky only.
	t0 := time.Now()
	a.remoteDesktopTapModifier("cmd", "command", t0)
	if !st.softKB.modifiers["cmd"] || st.softKB.modLocked["cmd"] {
		t.Fatalf("first tap should set sticky only: mods=%v locked=%v", st.softKB.modifiers, st.softKB.modLocked)
	}
	a.remoteDesktopTapModifier("cmd", "command", t0.Add(200*time.Millisecond))
	if !st.softKB.modifiers["cmd"] || !st.softKB.modLocked["cmd"] {
		t.Fatalf("double tap should lock modifier: mods=%v locked=%v", st.softKB.modifiers, st.softKB.modLocked)
	}
	a.remoteDesktopTapModifier("shift", "shift", t0.Add(250*time.Millisecond))
	a.remoteDesktopConsumeStickyModifiers()
	if st.softKB.modifiers["shift"] {
		t.Fatalf("one-shot shift should clear after consume")
	}
	if !st.softKB.modifiers["cmd"] || !st.softKB.modLocked["cmd"] {
		t.Fatalf("locked cmd must stay active after consume")
	}
	a.remoteDesktopTapModifier("cmd", "command", t0.Add(900*time.Millisecond))
	if st.softKB.modifiers["cmd"] || st.softKB.modLocked["cmd"] {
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
	if got := remoteDesktopWindowLabel(kongd.RemoteHostWindow{Title: "StatusIndicator"}, "Fallback"); got != "StatusIndicator" {
		t.Fatalf("empty AppName = %q, want StatusIndicator", got)
	}
	if got := remoteDesktopWindowLabel(kongd.RemoteHostWindow{AppName: "Finder"}, "Fallback"); got != "Finder" {
		t.Fatalf("empty Title = %q, want Finder", got)
	}
	if got := remoteDesktopWindowLabel(kongd.RemoteHostWindow{AppName: "Finder", Title: "Users"}, "Fallback"); got != "Finder · Users" {
		t.Fatalf("both set = %q, want Finder · Users", got)
	}
	if got := remoteDesktopWindowLabel(kongd.RemoteHostWindow{AppName: "Notes", Title: "Notes"}, "Fallback"); got != "Notes" {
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
	a := newRemoteHostUITestApp(t)
	st := a.remoteDesktopState()
	st.open = true
	st.gen = 1
	st.label = "Studio Mac"
	st.phase = remoteDesktopStreaming
	st.sessionID = "rhs_1"
	st.leaseID = "lease_1"
	st.codec = kongd.RemoteHostCodecHEVC
	st.surface = fakeRemoteSurface{h: 1}
	st.stream = &kongd.RemoteHostStream{}
	st.target = kongd.RemoteHostTarget{Kind: "display", DisplayID: 1}
	st.decoder.frameW, st.decoder.frameH = 1920, 1080
	st.softKB.modifiers = map[string]bool{}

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
	if st.cursorClip.cursorNX <= 0.45 || st.cursorClip.cursorNX >= 0.55 || st.cursorClip.cursorNY <= 0.45 || st.cursorClip.cursorNY >= 0.55 {
		t.Fatalf("expected click at canvas center to update cursorNX/Y near (0.5, 0.5), got (%v, %v)", st.cursorClip.cursorNX, st.cursorClip.cursorNY)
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
	a := newRemoteHostUITestApp(t)
	a.prefs.Interface.Language = "zh-Hans"
	st := a.remoteDesktopState()

	// 1. 4-state modifier: press-and-hold >= 300ms releases immediately on lift.
	t0 := time.Now()
	a.remoteDesktopModifierPressDown("cmd", "command", t0)
	if !st.softKB.modifiers["cmd"] || !st.softKB.modHolding["cmd"] {
		t.Fatalf("expected holding cmd on down: mods=%v holding=%v", st.softKB.modifiers, st.softKB.modHolding)
	}
	a.remoteDesktopModifierPressUp("cmd", "command", t0.Add(350*time.Millisecond))
	if st.softKB.modifiers["cmd"] || st.softKB.modLocked["cmd"] {
		t.Fatalf("expected hold release on lift after 350ms: mods=%v locked=%v", st.softKB.modifiers, st.softKB.modLocked)
	}

	// Quick tap -> sticky, quick double-tap -> locked.
	t1 := t0.Add(1 * time.Second)
	a.remoteDesktopModifierPressDown("alt", "alt", t1)
	a.remoteDesktopModifierPressUp("alt", "alt", t1.Add(80*time.Millisecond))
	if !st.softKB.modifiers["alt"] || st.softKB.modLocked["alt"] {
		t.Fatalf("quick tap should set sticky alt: mods=%v locked=%v", st.softKB.modifiers, st.softKB.modLocked)
	}
	a.remoteDesktopModifierPressDown("alt", "alt", t1.Add(180*time.Millisecond))
	a.remoteDesktopModifierPressUp("alt", "alt", t1.Add(240*time.Millisecond))
	if !st.softKB.modifiers["alt"] || !st.softKB.modLocked["alt"] {
		t.Fatalf("quick second tap should lock alt: mods=%v locked=%v", st.softKB.modifiers, st.softKB.modLocked)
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
	a.compactNavB.platformDesktopOverride = &desktop
	st.open = true
	st.gen = 1
	st.label = "Mac Studio"
	st.phase = remoteDesktopStreaming
	st.sessionID = "rhs_full"
	st.leaseID = "lease_full"
	st.codec = kongd.RemoteHostCodecHEVC
	st.avDisplay.hdrEnabled = true
	st.avDisplay.audioEnabled = true
	st.decoder.frameW, st.decoder.frameH = 2560, 1440
	st.viewportHUD.shownFPS = 60
	st.viewportHUD.rttMs = 14
	st.viewportHUD.decodeMs = 2.4
	st.viewportHUD.bitrateBps = 12_500_000
	st.viewportHUD.frameDecoded = 420
	st.viewportHUD.frameDrops = 1
	st.viewportHUD.stutters = 2
	st.viewportHUD.stutterTimeline = []float64{16, 16, 17, 65, 16, 18, 92, 16}
	st.target = kongd.RemoteHostTarget{Kind: "display", DisplayID: 1}
	st.displays = []kongd.RemoteHostDisplay{{ID: 1, Name: "Studio Display", Width: 2560, Height: 1440}}
	st.displayModes = []kongd.RemoteHostDisplayMode{
		{Width: 2560, Height: 1440, HiDPI: true, RefreshRate: 60, Current: true},
		{Width: 1920, Height: 1080, HiDPI: true, RefreshRate: 60},
	}
	st.unlockUI.showDebugHUD = true
	st.cursorClip.dropHover = true

	tt := ui.NewTester(func(c *ui.Context) {
		a.remoteDesktopWindowView(c)
	}, 1240, 780)
	tt.Frame()
	for _, want := range []string{"HEVC HDR", "14 ms", "2.4 ms", "12.5 Mbps", "卡顿次数", "松开以发送到远端桌面"} {
		if !tt.HasText(want) {
			t.Fatalf("full parity desktop view missing %q; texts=%v", want, tt.Texts())
		}
	}
	st.cursorClip.dropHover = false
	st.menusA.cmdMenuOpen = true
	tt.Frame()
	for _, want := range []string{"快捷输入", "Deploy"} {
		if !tt.HasText(want) {
			t.Fatalf("commands popover missing %q; texts=%v", want, tt.Texts())
		}
	}
	st.menusA.cmdMenuOpen = false
	st.menusA.targetMenuOpen = true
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
	a := newRemoteHostUITestApp(t)
	a.prefs.Interface.Language = "zh-Hans"
	st := a.remoteDesktopState()
	if got := remoteDesktopEffectiveCursorScale(0); got != 1.0 {
		t.Fatalf("default cursor scale = %v, want 1.0", got)
	}
	a.remoteDesktopSetCursorScale(1.5)
	if st.cursorClip.cursorScale != 1.5 {
		t.Fatalf("cursorScale = %v, want 1.5", st.cursorClip.cursorScale)
	}
	a.remoteDesktopToggleChroma444()
	if !st.avDisplay.chroma444Enabled || st.avDisplay.hdrEnabled {
		t.Fatalf("expected chroma444 on & hdr off: chroma444=%v hdr=%v", st.avDisplay.chroma444Enabled, st.avDisplay.hdrEnabled)
	}
	a.remoteDesktopToggleHDR()
	if st.avDisplay.chroma444Enabled || !st.avDisplay.hdrEnabled {
		t.Fatalf("enabling HDR must disable chroma444: chroma444=%v hdr=%v", st.avDisplay.chroma444Enabled, st.avDisplay.hdrEnabled)
	}

	// 3. Desktop Info Popover & Target Popover render HEVC 4:4:4 and Adaptive Virtual Display.
	st.open = true
	st.phase = remoteDesktopStreaming
	st.target = kongd.RemoteHostTarget{Kind: "display", DisplayID: 1}
	st.displays = []kongd.RemoteHostDisplay{{ID: 1, Name: "Built-in", Width: 1728, Height: 1117, IsMain: true}}
	st.status.RemoteDesktopControl = true
	st.status.AccessibilityReady = true
	st.leaseID = "lease-1"
	st.menusA.infoMenuOpen = true
	tt := ui.NewTester(func(c *ui.Context) {
		a.remoteDesktopWindowView(c)
	}, 1240, 780)
	tt.Frame()
	if !tt.HasText("HEVC 4:4:4 锐利文字") {
		t.Fatalf("info popover missing HEVC 4:4:4 switch; texts=%v", tt.Texts())
	}
	saveRemoteHostSnapshot(t, tt, "routea-desktop-info-zh")
	st.menusA.infoMenuOpen = false
	st.menusA.targetMenuOpen = true
	tt.Frame()
	if !tt.HasText("自适应虚拟屏") {
		t.Fatalf("target popover missing Adaptive virtual display; texts=%v", tt.Texts())
	}
	saveRemoteHostSnapshot(t, tt, "routea-desktop-target-zh")

	// 4. Mobile sheet renders Pointer Size (1x/1.5x/2x), Adaptive Virtual Display, and HEVC 4:4:4.
	mobile := false
	a.compactNavB.platformDesktopOverride = &mobile
	defer func() { a.compactNavB.platformDesktopOverride = nil }()
	st.appLib.viewMode = rdViewModeDesktop
	st.menusA.targetMenuOpen = false
	st.menusA.mobileSheetOpen = true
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
	saveRemoteHostSnapshot(t, ttMob, "routea-mobile-sheet-zh")
}

func TestRemoteDesktopEmbeddedInRightPanelSplit(t *testing.T) {
	a := newRemoteHostUITestApp(t)
	a.setLanguage("zh-Hans")
	a.gw.hosts = []kongd.HostRecord{
		{ID: "host:studio", HostID: "hostid:studio", Label: "Studio Mac", Endpoints: []string{"p2p://studio"}},
		{ID: "host:mini", HostID: "hostid:mini", Label: "Mac mini", Endpoints: []string{"p2p://mini"}},
	}
	wl := a.ensureLayout()
	win := wl.activeWindow()
	remoteBlk := wl.createBlock(blockKindAgentChat)
	remoteBlk.ServerID = "host:studio"
	win.Layers[0].Layout = &SplitNode{BlockID: remoteBlk.ID}
	win.FocusedBlockID = remoteBlk.ID

	// 1. Opening Remote Desktop for a remote session embeds it as a tab in the Right Panel split (not fullscreen/window).
	a.openRemoteDesktopForBlock(remoteBlk)
	rpBlk := a.findOwnedRightPanelBlock(win, remoteBlk)
	if rpBlk == nil {
		t.Fatal("expected Right Panel split block to open for embedded Remote Desktop")
	}
	rp := a.paneMaps.rightPanels[rpBlk.ID]
	st := a.remoteDesktopState()
	if !st.open || st.recordID != "host:studio" {
		t.Fatalf("expected embedded remote desktop open for host:studio, got open=%v recordID=%q", st.open, st.recordID)
	}
	if st.connMeta.embeddedRPBlockID != rpBlk.ID || st.connMeta.embeddedSurfaceID == "" {
		t.Fatalf("expected embeddedRPBlockID=%q and non-empty embeddedSurfaceID, got rp=%q surf=%q", rpBlk.ID, st.connMeta.embeddedRPBlockID, st.connMeta.embeddedSurfaceID)
	}
	if rp == nil || len(rp.surfaces) != 1 || rp.surfaces[0].Kind != rpKindRemoteDesktop || rp.activeSurfaceID != st.connMeta.embeddedSurfaceID {
		t.Fatalf("expected active rpKindRemoteDesktop tab in Right Panel, got %+v", rp)
	}

	// Simulate live streaming state with a rendered remote frame (bump gen so async connect doesn't overwrite).
	st.gen++
	st.phase = remoteDesktopStreaming
	st.codec = kongd.RemoteHostCodecHEVC
	st.decoder.streamFPS = 60
	st.decoder.measuredFPS = 60
	st.decoder.frameW, st.decoder.frameH = 1920, 1080
	st.decoder.jpeg = makeMockRemoteMacScreen(960, 540)
	st.displays = []kongd.RemoteHostDisplay{{ID: 1, Name: "Studio Display", Width: 1920, Height: 1080, IsMain: true}}
	st.target = kongd.RemoteHostTarget{Kind: "display", DisplayID: 1}
	st.status.RemoteDesktopControl = true
	st.status.AccessibilityReady = true
	st.leaseID = "lease-embedded"

	// 2. Render full global modals + Right Panel at 520pt split width:
	//    - remoteDesktopDialog must NOT render as a fullscreen modal overlay while embedded.
	//    - Embedded toolbar and pop-out button render cleanly inside the Right Panel.
	tt := ui.NewTester(func(c *ui.Context) {
		p := uiColors(false)
		a.renderRightPanelBlock(c, c.Theme(), p, uiMetrics(false), rpBlk, false, 520, false)
		a.renderGlobalRemoteModals(c, p, false)
	}, 520, 680)
	tt.Frame()
	if !tt.HasText("Studio Mac") {
		t.Fatalf("expected embedded Remote Desktop tab/header to show host label Studio Mac; texts=%v", tt.Texts())
	}
	if _, found := tt.AccessByRole(ui.RoleButton, a.msg().RemoteDesktopPopOutWindow()); !found {
		t.Fatalf("expected pop-out to separate window button in embedded Remote Desktop toolbar; texts=%v", tt.Texts())
	}
	if _, found := tt.AccessByRole(ui.RoleButton, a.msg().RemoteDesktopClose()); found {
		t.Fatalf("did not expect redundant modal Close button inside embedded Remote Desktop toolbar")
	}
	saveRemoteHostSnapshot(t, tt, "rd-embedded-right-panel-zh")

	// 3. Focus coordination: when chat pane is focused, embedded RD is unfocused (won't steal keyboard);
	//    focusing the Right Panel re-enables embedded RD focus.
	win.FocusedBlockID = remoteBlk.ID
	if a.isEmbeddedRemoteDesktopFocused() {
		t.Fatal("expected isEmbeddedRemoteDesktopFocused=false while left chat pane is focused")
	}
	win.FocusedBlockID = rpBlk.ID
	if !a.isEmbeddedRemoteDesktopFocused() {
		t.Fatal("expected isEmbeddedRemoteDesktopFocused=true while Right Panel with active RD tab is focused")
	}

	// 4. Pop-out transfers the live session out of the Right Panel tab without closing it,
	//    and standalone window view exposes "Move to right panel" to dock back cleanly.
	a.popOutRemoteDesktopToWindow()
	if !st.open || st.connMeta.embeddedRPBlockID != "" || st.connMeta.embeddedSurfaceID != "" {
		t.Fatalf("expected pop-out to keep session open and clear embedded bindings, got open=%v rp=%q surf=%q",
			st.open, st.connMeta.embeddedRPBlockID, st.connMeta.embeddedSurfaceID)
	}
	if len(rp.surfaces) != 0 {
		t.Fatalf("expected pop-out to remove embedded tab from Right Panel, got %d surfaces", len(rp.surfaces))
	}
	if a.findOwnedRightPanelBlock(win, remoteBlk) != nil {
		t.Fatal("expected popping out the only Right Panel tab to auto-close the Right Panel")
	}
	ttWin := ui.NewTester(func(c *ui.Context) {
		a.remoteDesktopWindowView(c)
	}, 1024, 680)
	ttWin.Frame()
	if _, found := ttWin.AccessByRole(ui.RoleButton, a.msg().RemoteDesktopDockInSidebar()); !found {
		t.Fatalf("expected Move to right panel button in standalone Remote Desktop window; texts=%v", ttWin.Texts())
	}
	a.dockRemoteDesktopToRightPanel()
	dockedRP := a.findOwnedRightPanelBlock(win, remoteBlk)
	if dockedRP == nil {
		t.Fatal("expected dockRemoteDesktopToRightPanel to reopen Right Panel")
	}
	dockedPane := a.paneMaps.rightPanels[dockedRP.ID]
	if !st.open || st.connMeta.embeddedRPBlockID != dockedRP.ID || st.connMeta.embeddedSurfaceID == "" || dockedPane == nil || len(dockedPane.surfaces) != 1 {
		t.Fatalf("expected dockRemoteDesktopToRightPanel to re-embed live session in Right Panel, got open=%v rp=%q surf=%q pane=%+v",
			st.open, st.connMeta.embeddedRPBlockID, st.connMeta.embeddedSurfaceID, dockedPane)
	}
	a.closeRemoteDesktop(false)
	if a.findOwnedRightPanelBlock(win, remoteBlk) != nil {
		t.Fatal("expected closing embedded Remote Desktop as the only tab to auto-close the Right Panel")
	}

	// 5. Picking a host from the Host Picker dialog embeds it in the Right Panel split on desktop.
	localBlk := wl.createBlock(blockKindAgentChat)
	localBlk.ServerID = localServerID
	win.Layers[0].Layout = &SplitNode{BlockID: localBlk.ID}
	win.FocusedBlockID = localBlk.ID
	a.openRemoteDesktopForBlock(localBlk)
	if !st.pickerOpen {
		t.Fatal("expected host picker dialog to open for local session with multiple hosts")
	}
	ttPicker := ui.NewTester(func(c *ui.Context) {
		a.remoteDesktopHostPickerDialog(c, uiColors(false))
	}, 460, 620)
	ttPicker.Frame()
	miniBtn, ok := ttPicker.AccessByRole(ui.RoleButton, "Mac mini")
	if !ok {
		t.Fatalf("host picker missing Mac mini button; texts=%v", ttPicker.Texts())
	}
	ttPicker.ClickAt(miniBtn.Bounds.X+miniBtn.Bounds.W/2, miniBtn.Bounds.Y+miniBtn.Bounds.H/2)
	ttPicker.Frame()
	if !st.open || st.recordID != "host:mini" || st.connMeta.embeddedRPBlockID == "" {
		t.Fatalf("expected host picker choice to open Mac mini embedded in Right Panel, got open=%v recordID=%q rp=%q",
			st.open, st.recordID, st.connMeta.embeddedRPBlockID)
	}

	// 6. Closing the Right Panel Remote Desktop tab disconnects Remote Desktop cleanly and closes the Right Panel.
	rp2 := a.paneMaps.rightPanels[st.connMeta.embeddedRPBlockID]
	a.closeRightPanelSurface(st.connMeta.embeddedRPBlockID, rp2, st.connMeta.embeddedSurfaceID)
	if st.open {
		t.Fatal("expected closing Right Panel Remote Desktop tab to close Remote Desktop session")
	}
	if a.findOwnedRightPanelBlock(win, localBlk) != nil {
		t.Fatal("expected closing the last Remote Desktop tab to auto-close the Right Panel")
	}
}

type fakeRemoteViewService struct {
	surf        remoteview.Surface
	configured  int
	decoded     int
	decodeErr   error
	closed      int
	visible     bool
	interaction remoteview.InteractionState
}

func (f *fakeRemoteViewService) Surface() (remoteview.Surface, error)       { return f.surf, nil }
func (f *fakeRemoteViewService) OnInput(func(remoteview.InputAction)) error { return nil }
func (f *fakeRemoteViewService) SetInteraction(st remoteview.InteractionState) error {
	f.interaction = st
	return nil
}
func (f *fakeRemoteViewService) SetRemoteCursor(float64, float64, string, bool) error { return nil }
func (f *fakeRemoteViewService) SetScaleMode(bool) error                              { return nil }
func (f *fakeRemoteViewService) StepZoom(float64) error                               { return nil }
func (f *fakeRemoteViewService) SetKeyboardVisible(bool) error                        { return nil }
func (f *fakeRemoteViewService) SetAudioEnabled(bool) error                           { return nil }
func (f *fakeRemoteViewService) SetPiPEnabled(bool) error                             { return nil }
func (f *fakeRemoteViewService) StartPiP() error                                      { return nil }
func (f *fakeRemoteViewService) DecodeAudio([]byte, int64) error                      { return nil }
func (f *fakeRemoteViewService) ReadClipboardImage() ([]byte, error)                  { return nil, nil }
func (f *fakeRemoteViewService) WriteClipboardImage([]byte) error                     { return nil }
func (f *fakeRemoteViewService) Focus() error                                         { return nil }
func (f *fakeRemoteViewService) Configure(w, h int, avcc []byte) error {
	return f.ConfigureCodec("h264", w, h, avcc)
}
func (f *fakeRemoteViewService) ConfigureCodec(_ string, _, _ int, _ []byte) error {
	f.configured++
	return nil
}
func (f *fakeRemoteViewService) Decode(_ []byte, _ bool, _ int64) error {
	if f.decodeErr != nil {
		return f.decodeErr
	}
	f.decoded++
	return nil
}
func (f *fakeRemoteViewService) SetVisible(v bool) error {
	f.visible = v
	return nil
}
func (f *fakeRemoteViewService) SetViewport(float64, float64, float64) error { return nil }
func (f *fakeRemoteViewService) Reset() error                                { return nil }
func (f *fakeRemoteViewService) Stats() remoteview.FrameStats                { return remoteview.FrameStats{} }
func (f *fakeRemoteViewService) Close() error {
	f.closed++
	return nil
}

func TestRemoteDesktopAwaitingFirstFrameAndPauseClosesService(t *testing.T) {
	a := newRemoteHostUITestApp(t)
	st := a.remoteDesktopState()
	svc := &fakeRemoteViewService{surf: fakeRemoteSurface{h: 77}}
	st.open = true
	st.gen = 1
	st.label = "lab-pc-01"
	st.phase = remoteDesktopStreaming
	st.sessionID = "rhs_wait"
	st.leaseID = "lease_wait"
	st.codec = kongd.RemoteHostCodecHEVC
	st.decoder.streamFPS = 60
	st.svc = svc
	st.surface = svc.surf
	st.decoder.svcVisible = true
	st.stream = &kongd.RemoteHostStream{}
	st.target = kongd.RemoteHostTarget{Kind: "display", DisplayID: 1}
	st.displays = []kongd.RemoteHostDisplay{{ID: 1, Name: "DELL P2422H", Width: 1920, Height: 1080}}
	st.softKB.modifiers = map[string]bool{}

	tt := ui.NewTester(func(c *ui.Context) {
		a.remoteDesktopDesktopStageMode(c, uiColors(true), a.tx(c), false, true, 760, nil, nil)
	}, 760, 620)
	tt.Frame()
	if !tt.HasText(a.msg().RemoteDesktopStageStarting()) {
		t.Fatalf("expected awaiting-first-frame indicator before any frame decodes; texts=%v", tt.Texts())
	}
	if tt.HasText("HEVC 60fps") {
		t.Fatalf("must not fabricate 60fps before first frame decodes; texts=%v", tt.Texts())
	}
	if !tt.HasText("· HEVC") {
		t.Fatalf("expected codec pill without fake fps while waiting for frame 1; texts=%v", tt.Texts())
	}

	// Pre-AVCC frame must NOT mark decoderConfigured or hasDecodedFrame.
	confOK, decOK := a.applyRemoteDesktopFrame(st, nil, nil, remoteDesktopFrame{
		codec: kongd.RemoteHostCodecHEVC, configure: true, width: 1920, height: 1080, data: []byte{1, 2, 3}, keyframe: true,
	})
	if confOK || decOK || st.decoder.decoderConfigured || st.decoder.hasDecodedFrame || svc.configured != 0 {
		t.Fatalf("pre-AVCC frame must not configure or decode: confOK=%v decOK=%v cfg=%v has=%v configured=%d",
			confOK, decOK, st.decoder.decoderConfigured, st.decoder.hasDecodedFrame, svc.configured)
	}

	// Valid AVCC with ErrKeyframeRequired configures decoder but keeps hasDecodedFrame=false.
	svc.decodeErr = remoteview.ErrKeyframeRequired
	confOK, decOK = a.applyRemoteDesktopFrame(st, nil, nil, remoteDesktopFrame{
		codec: kongd.RemoteHostCodecHEVC, configure: true, width: 1920, height: 1080, avcc: []byte{1, 2, 3, 4}, data: []byte{9}, keyframe: false,
	})
	if !confOK || decOK || !st.decoder.decoderConfigured || st.decoder.hasDecodedFrame {
		t.Fatalf("keyframe-required decode must keep hasDecodedFrame=false: confOK=%v decOK=%v cfg=%v has=%v",
			confOK, decOK, st.decoder.decoderConfigured, st.decoder.hasDecodedFrame)
	}

	// First decoded IDR clears awaiting overlay and allows FPS display.
	svc.decodeErr = nil
	confOK, decOK = a.applyRemoteDesktopFrame(st, nil, nil, remoteDesktopFrame{
		codec: kongd.RemoteHostCodecHEVC, data: []byte{10, 20}, keyframe: true, pts: 1000,
	})
	if !confOK || !decOK || !st.decoder.hasDecodedFrame || svc.decoded != 1 {
		t.Fatalf("first decoded IDR should mark hasDecodedFrame=true: confOK=%v decOK=%v has=%v decoded=%d",
			confOK, decOK, st.decoder.hasDecodedFrame, svc.decoded)
	}
	tt.Frame()
	if tt.HasText(a.msg().RemoteDesktopStageStarting()) {
		t.Fatalf("awaiting-first-frame overlay should clear after first decoded frame; texts=%v", tt.Texts())
	}
	if !tt.HasText("· HEVC 60fps") {
		t.Fatalf("expected codec + fps pill after first decoded frame; texts=%v", tt.Texts())
	}

	// Pausing must close the native remoteview.Service instead of leaking it.
	a.pauseRemoteDesktop(true)
	if svc.closed != 1 {
		t.Fatalf("pauseRemoteDesktop closed = %d, want 1", svc.closed)
	}
	if st.decoder.hasDecodedFrame || st.decoder.decoderConfigured {
		t.Fatalf("pauseRemoteDesktop left decode state set: has=%v cfg=%v", st.decoder.hasDecodedFrame, st.decoder.decoderConfigured)
	}
}

func TestCloseRemoteDesktopTeardownKeepsClientAliveForNotifyThenClosesAsync(t *testing.T) {
	dir := t.TempDir()
	srv, err := kongd.NewServer(kongd.Config{
		StateDir:         dir,
		DirectListenAddr: "127.0.0.1:0",
	}, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatalf("kongd.NewServer: %v", err)
	}
	srvCtx, srvCancel := context.WithCancel(context.Background())
	srvDone := make(chan error, 1)
	go func() { srvDone <- srv.Run(srvCtx) }()
	t.Cleanup(func() {
		srvCancel()
		<-srvDone
	})

	dial := func() *kongd.Client {
		var lastErr error
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			cli, _, cErr := kongd.Connect(srvCtx, kongd.ClientOptions{
				Config:    kongd.Config{StateDir: dir},
				AutoStart: false,
			})
			if cErr == nil {
				return cli
			}
			lastErr = cErr
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("failed to connect to isolated test server: %v", lastErr)
		return nil
	}

	// 1. teardownLocalWith(false) MUST detach st.client while keeping it usable
	// so closeRemoteDesktopWith(true, ...) can send host release/stop RPCs.
	cli1 := dial()
	defer cli1.Close(context.Background())
	a := newRemoteHostUITestApp(t)
	st := a.remoteDesktopState()
	st.open = true
	st.client = cli1
	st.sessionID = "sess-1"
	st.teardownLocalWith(false)
	if st.client != nil {
		t.Fatal("teardownLocalWith(false) did not detach st.client")
	}
	probeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := cli1.Call(probeCtx, "server.status", map[string]any{}, nil); err != nil {
		t.Fatalf("client closed prematurely before host notify RPCs: %v", err)
	}

	// 2. closeRemoteDesktopWith(true, false) MUST detach immediately without
	// blocking, run host cleanup RPCs on the live client, and then close it.
	cli2 := dial()
	st.open = true
	st.client = cli2
	st.sessionID = "sess-2"
	st.leaseID = "lease-2"
	start := time.Now()
	a.closeRemoteDesktopWith(true, false)
	if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
		t.Fatalf("closeRemoteDesktopWith blocked caller for %v", elapsed)
	}
	if st.client != nil || st.open {
		t.Fatalf("closeRemoteDesktopWith left state open=%v client=%v", st.open, st.client)
	}
	// Background notify goroutine should complete and close cli2 shortly.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		cCtx, cCancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		_, callErr := cli2.Call(cCtx, "server.status", map[string]any{}, nil)
		cCancel()
		if callErr != nil {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatal("closeRemoteDesktopWith notify goroutine did not close client after host cleanup")
}

func TestRemoteDesktopHighRefreshRateOptionsAndPrefs(t *testing.T) {
	target := kongd.RemoteHostTarget{Kind: "display", DisplayID: 1}

	// Default (0) maps to 120 FPS on High and Balanced; Low stays at 30 FPS.
	if got := remoteDesktopCaptureOptionsForQuality(nil, target, rdQualityHigh, 0, false); got.FPS != 120 || got.Preset != "high" {
		t.Fatalf("high default fps = %d preset=%q, want 120/high", got.FPS, got.Preset)
	}
	if got := remoteDesktopCaptureOptionsForQuality(nil, target, rdQualityBalanced, 144, false); got.FPS != 144 || got.Preset != "standard" {
		t.Fatalf("balanced 144fps = %d preset=%q, want 144/standard", got.FPS, got.Preset)
	}
	if got := remoteDesktopCaptureOptionsForQuality(nil, target, rdQualityHigh, 144, false); got.FPS != 144 {
		t.Fatalf("high 144fps = %d, want 144", got.FPS)
	}
	if got := remoteDesktopCaptureOptionsForQuality(nil, target, rdQualityHigh, 60, false); got.FPS != 60 {
		t.Fatalf("high 60fps = %d, want 60", got.FPS)
	}
	if got := remoteDesktopCaptureOptionsForQuality(nil, target, rdQualityLow, 144, false); got.FPS != 30 {
		t.Fatalf("low quality fps = %d, want 30", got.FPS)
	}

	// Preferences normalization preserves 60/120/144 and clears invalid values.
	for _, tc := range []struct{ in, want int }{{60, 60}, {120, 120}, {144, 144}, {90, 0}, {-1, 0}} {
		p := remoteDesktopPreferences{MaxFPS: tc.in}
		p.normalize()
		if p.MaxFPS != tc.want {
			t.Fatalf("normalize(%d) = %d, want %d", tc.in, p.MaxFPS, tc.want)
		}
	}

	// remoteDesktopSetFPS updates both active state and saved preferences.
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	a := newApp()
	a.remoteDesktopSetFPS(144)
	if a.remoteDesktopState().decoder.targetFPS != 144 || a.prefs.RemoteDesktop.MaxFPS != 144 {
		t.Fatalf("after SetFPS(144): state=%d pref=%d", a.remoteDesktopState().decoder.targetFPS, a.prefs.RemoteDesktop.MaxFPS)
	}
	a.remoteDesktopSetFPS(60)
	if a.remoteDesktopState().decoder.targetFPS != 60 || a.prefs.RemoteDesktop.MaxFPS != 60 {
		t.Fatalf("after SetFPS(60): state=%d pref=%d", a.remoteDesktopState().decoder.targetFPS, a.prefs.RemoteDesktop.MaxFPS)
	}
}

func TestRemoteDesktopMobilePairingStageClosableAndNoTextInputAutoFocus(t *testing.T) {
	a, _, _, _, _, _ := newMobileAdaptiveTestApp(t, false)
	a.prefs.Interface.Language = "zh-Hans"
	st := a.remoteDesktopState()
	st.open = true
	st.gen = 1
	st.label = "Mac Studio"
	st.phase = remoteDesktopNeedsPairing
	st.softKB.modifiers = map[string]bool{}

	coarsePrefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	tt := ui.NewTesterWith(func(c *ui.Context) {
		a.remoteDesktopDialog(c, uiColors(false))
	}, 390, 844, ui.TesterOptions{Preferences: coarsePrefs, Dark: false})
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()

	// Phone defaults to App Mode where the top desktop toolbar is hidden;
	// the pairing card must stay non-input focused initially and remain closable.
	if !a.remoteDesktopIsAppMode(st) {
		t.Fatalf("expected phone viewport to default to App Mode, got viewMode=%q", st.appLib.viewMode)
	}
	if tt.Focused("桌面配对码") || tt.Focused("配对码") {
		t.Fatal("pairing modal auto-focused a TextInput on open, which triggers iOS keyboard bounce loops")
	}

	// Focus the PIN field explicitly, then tap outside on the dark stage backdrop:
	// DialogBase's modal focus trap must settle on the Close button rather than
	// snapping focus right back into the PIN TextInput.
	tt.Click("桌面配对码")
	tt.Frame()
	if !tt.Focused("桌面配对码") {
		t.Fatal("expected tapping PIN input to focus it")
	}
	tt.ClickAt(20, 760)
	tt.Frame()
	if tt.Focused("桌面配对码") || tt.Focused("配对码") {
		t.Fatal("tapping outside the pairing card bounced focus back into a TextInput")
	}

	if dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR")); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir KONG_RENDER_DIR: %v", err)
		}
		img := tt.Image()
		f, err := os.Create(filepath.Join(dir, "mobile-remote-desktop-pairing-light.png"))
		if err != nil {
			t.Fatalf("create snapshot: %v", err)
		}
		if err := png.Encode(f, img); err != nil {
			_ = f.Close()
			t.Fatalf("encode snapshot: %v", err)
		}
		_ = f.Close()
	}

	// Clicking Close must dismiss the pairing modal cleanly in App Mode.
	tt.Click("关闭")
	tt.Frame()
	if a.remoteDesktopState().open {
		t.Fatal("expected Close button in mobile App Mode pairing stage to dismiss Remote Desktop")
	}
}

type fakeSinkRemoteViewService struct {
	fakeRemoteViewService
	onFrame func()
	yuvW    int
	yuvH    int
	hasYUV  bool
	clipErr error
}

func (f *fakeSinkRemoteViewService) Surface() (remoteview.Surface, error) {
	return nil, errors.ErrUnsupported
}
func (f *fakeSinkRemoteViewService) ReadClipboardImage() ([]byte, error) {
	if f.clipErr != nil {
		return nil, f.clipErr
	}
	return nil, nil
}
func (f *fakeSinkRemoteViewService) WriteClipboardImage([]byte) error { return f.clipErr }
func (f *fakeSinkRemoteViewService) AttachFrameSink(onFrame func())   { f.onFrame = onFrame }
func (f *fakeSinkRemoteViewService) SupportsCodec(codec string) bool {
	return codec == "h264"
}
func (f *fakeSinkRemoteViewService) Decode(data []byte, keyframe bool, pts int64) error {
	if err := f.fakeRemoteViewService.Decode(data, keyframe, pts); err != nil {
		return err
	}
	f.hasYUV = true
	return nil
}
func (f *fakeSinkRemoteViewService) ApplyLatestFrame(bmp *ui.Bitmap) (int, int, bool) {
	if !f.hasYUV || bmp == nil {
		return 0, 0, false
	}
	f.hasYUV = false
	w, h := f.yuvW, f.yuvH
	if w <= 0 || h <= 0 {
		w, h = 4, 4
	}
	yPlane := make([]byte, w*h)
	uvPlane := make([]byte, w*((h+1)/2))
	for i := range yPlane {
		yPlane[i] = 200
	}
	for i := range uvPlane {
		uvPlane[i] = 128
	}
	bmp.UpdateYUV(&ui.YUVImage{
		Format:  ui.NV12,
		Width:   w,
		Height:  h,
		Planes:  [3][]byte{yPlane, uvPlane},
		Strides: [3]int{w, w},
		Matrix:  ui.BT709,
	})
	return w, h, true
}

func TestRemoteDesktopFrameSinkYUVAndZoomMode(t *testing.T) {
	a := newRemoteHostUITestApp(t)
	st := a.remoteDesktopState()
	svc := &fakeSinkRemoteViewService{yuvW: 4, yuvH: 4}
	st.open = true
	st.gen = 1
	st.label = "win-client"
	st.phase = remoteDesktopStreaming
	st.codec = kongd.RemoteHostCodecH264
	st.stream = &kongd.RemoteHostStream{}
	st.target = kongd.RemoteHostTarget{Kind: "display", DisplayID: 1}
	st.leaseID = "lease_1"
	st.decoder.newSvc = func() (remoteview.Service, error) { return svc, nil }

	okCfg, okDec := a.applyRemoteDesktopFrame(st, nil, st.stream, remoteDesktopFrame{
		codec:     kongd.RemoteHostCodecH264,
		configure: true,
		width:     4,
		height:    4,
		avcc:      []byte{1, 0x64, 0, 0x28, 0xff},
		data:      []byte{0, 0, 0, 2, 0x65, 0x88},
		keyframe:  true,
		pts:       100,
	})
	if !okCfg || !okDec {
		t.Fatalf("applyRemoteDesktopFrame = (%v, %v), want (true, true)", okCfg, okDec)
	}
	if st.surface != nil {
		t.Fatal("FrameSink mode must keep st.surface == nil")
	}
	if st.decoder.jpeg != nil {
		t.Fatal("FrameSink mode must not populate JPEG bitmap")
	}
	if st.decoder.videoBitmap == nil || !st.decoder.hasDecodedFrame || st.decoder.frameW != 4 || st.decoder.frameH != 4 {
		t.Fatalf("unexpected decoder bitmap state: bmp=%v hasFrame=%v %dx%d",
			st.decoder.videoBitmap != nil, st.decoder.hasDecodedFrame, st.decoder.frameW, st.decoder.frameH)
	}

	tt := ui.NewTester(func(c *ui.Context) {
		a.remoteDesktopWindowView(c)
	}, 960, 600)
	tt.Frame()

	// Exercise Zoom Mode: double-click toggles 1x -> 2x, drag pans, scroll wheel zooms.
	st.viewportHUD.zoomMode = true
	view := ui.Rect{W: 960, H: 560}
	if !a.remoteDesktopInput(ui.InputEvent{Kind: ui.InputPointerDown, Button: 0, Clicks: 2, X: 480, Y: 280}, view) {
		t.Fatal("double-click in zoom mode was not handled")
	}
	if st.zoom < 1.99 {
		t.Fatalf("zoom after double-click = %v, want 2.0", st.zoom)
	}
	if !a.remoteDesktopInput(ui.InputEvent{Kind: ui.InputPointerDown, Button: 0, Clicks: 1, X: 400, Y: 240}, view) {
		t.Fatal("pointer down for pan drag in zoom mode was not handled")
	}
	if !a.remoteDesktopInput(ui.InputEvent{Kind: ui.InputPointerMove, X: 496, Y: 296}, view) {
		t.Fatal("pointer move for pan drag in zoom mode was not handled")
	}
	if st.softKB.panX <= 0 || st.softKB.panY <= 0 {
		t.Fatalf("expected positive pan offsets after right/down drag, got (%v, %v)", st.softKB.panX, st.softKB.panY)
	}
	a.remoteDesktopInput(ui.InputEvent{Kind: ui.InputPointerUp, Button: 0}, view)
	prevZoom := st.zoom
	if !a.remoteDesktopInput(ui.InputEvent{Kind: ui.InputScroll, X: 480, Y: 280, DY: -2}, view) || st.zoom <= prevZoom {
		t.Fatalf("scroll wheel zoom-in failed: prev=%v cur=%v", prevZoom, st.zoom)
	}
	if !a.remoteDesktopInput(ui.InputEvent{Kind: ui.InputPointerDown, Button: 0, Clicks: 2, X: 480, Y: 280}, view) {
		t.Fatal("second double-click reset in zoom mode was not handled")
	}
	if st.zoom != 1.0 || st.softKB.panX != 0 || st.softKB.panY != 0 {
		t.Fatalf("expected reset to fit (1.0, 0, 0), got zoom=%v pan=(%v,%v)", st.zoom, st.softKB.panX, st.softKB.panY)
	}
}

func TestRemoteDesktopCrossOSModifiersAndNoDoubleType(t *testing.T) {
	if got := remoteDesktopMapModifiersForOS("windows", "darwin", ui.Ctrl|ui.Shift); !reflect.DeepEqual(got, []string{"cmd", "shift"}) {
		t.Fatalf("windows->darwin Ctrl+Shift = %v, want [cmd shift]", got)
	}
	if got := remoteDesktopMapModifiersForOS("windows", "", ui.Ctrl|ui.Super); !reflect.DeepEqual(got, []string{"cmd", "ctrl"}) {
		t.Fatalf("windows->empty Ctrl+Super = %v, want [cmd ctrl]", got)
	}
	if got := remoteDesktopMapModifiersForOS("windows", "windows", ui.Ctrl|ui.Alt); !reflect.DeepEqual(got, []string{"ctrl", "alt"}) {
		t.Fatalf("windows->windows Ctrl+Alt = %v, want [ctrl alt]", got)
	}
	if !remoteDesktopHasPrimaryClipboardMod("darwin", []string{"cmd"}) || remoteDesktopHasPrimaryClipboardMod("windows", []string{"cmd"}) {
		t.Fatal("primary clipboard modifier mismatch")
	}
	if !remoteDesktopHasPrimaryClipboardMod("windows", []string{"ctrl"}) {
		t.Fatal("windows host must use ctrl as primary clipboard modifier")
	}
	if !remoteDesktopKeyShouldUseTextInput(ui.KeyA, nil) || !remoteDesktopKeyShouldUseTextInput(ui.KeyA, []string{"shift"}) {
		t.Fatal("printable key without command/ctrl/alt must delegate to text input")
	}
	if remoteDesktopKeyShouldUseTextInput(ui.KeyA, []string{"cmd"}) || remoteDesktopKeyShouldUseTextInput(ui.KeyA, []string{"ctrl"}) {
		t.Fatal("hotkey with cmd/ctrl must go through key_down/key_up")
	}
	if remoteDesktopKeyShouldUseTextInput(ui.KeyEnter, nil) || remoteDesktopKeyShouldUseTextInput(ui.KeySpace, nil) {
		t.Fatal("control/navigation keys must go through key_down/key_up")
	}

	a := newRemoteHostUITestApp(t)
	st := a.remoteDesktopState()
	st.open = true
	st.phase = remoteDesktopStreaming
	st.stream = &kongd.RemoteHostStream{}
	st.leaseID = "lease_1"
	st.target = kongd.RemoteHostTarget{Kind: "display", DisplayID: 1}
	st.softKB.modifiers = map[string]bool{"shift": true}

	view := ui.Rect{W: 800, H: 600}
	if !a.remoteDesktopInput(ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyA}, view) {
		t.Fatal("InputKeyDown(KeyA) not handled")
	}
	// Sticky shift must still be armed because KeyA key_down delegated to InputText.
	if !st.softKB.modifiers["shift"] {
		t.Fatal("InputKeyDown(KeyA) unexpectedly emitted key event instead of deferring to InputText")
	}
	if !a.remoteDesktopInput(ui.InputEvent{Kind: ui.InputText, Text: "A"}, view) {
		t.Fatal("InputText(\"A\") not handled")
	}
	if st.softKB.modifiers["shift"] {
		t.Fatal("InputText should consume sticky shift modifier")
	}
	if a.remoteDesktopInput(ui.InputEvent{Kind: ui.InputText, Text: " "}, view) {
		t.Fatal("control whitespace InputText(\" \") should be ignored so KeySpace does not double type")
	}
}

func TestRemoteDesktopIMEClientAndClipboardImageFallback(t *testing.T) {
	a := newRemoteHostUITestApp(t)
	st := a.remoteDesktopState()
	svc := &fakeSinkRemoteViewService{clipErr: errors.ErrUnsupported}
	st.open = true
	st.gen = 1
	st.phase = remoteDesktopStreaming
	st.stream = &kongd.RemoteHostStream{}
	st.svc = svc
	st.leaseID = "lease_1"
	st.target = kongd.RemoteHostTarget{Kind: "display", DisplayID: 1}
	st.cursorClip.cursorNX, st.cursorClip.cursorNY = 0.5, 0.5
	st.decoder.frameW, st.decoder.frameH = 1920, 1080
	st.viewportHUD.lastCanvasW, st.viewportHUD.lastCanvasH = 960, 540

	client := a.ensureRemoteDesktopIMEClient(st)
	client.SetMarkedText(nil, "ni", ui.TextInputRange{Start: 2, End: 2})
	if rng, ok := client.MarkedRange(); !ok || rng.Start != 0 || rng.End != 2 {
		t.Fatalf("MarkedRange = (%+v, %v), want (0..2, true)", rng, ok)
	}
	if txt, _ := client.TextForRange(ui.TextInputRange{Start: 0, End: 2}); txt != "ni" {
		t.Fatalf("TextForRange = %q, want \"ni\"", txt)
	}
	if rect, _, ok := client.BoundsForRange(ui.TextInputRange{}); !ok || rect.W <= 0 || rect.H <= 0 {
		t.Fatalf("BoundsForRange = (%+v, %v), want valid anchor rect", rect, ok)
	}
	client.ReplaceText(nil, "你好")
	if _, ok := client.MarkedRange(); ok {
		t.Fatal("ReplaceText should clear marked composition state")
	}

	var buf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	pngBytes := buf.Bytes()

	tt := ui.NewTester(func(c *ui.Context) {
		a.remoteDesktopWindowView(c)
	}, 960, 600)
	tt.Frame()
	tt.SetClipboardData(transfer.New(transfer.NewItem(transfer.Bytes(transfer.PNG, pngBytes))))
	tt.Frame()

	// st.svc.ReadClipboardImage returns ErrUnsupported; fallback reads from MyGo Services.
	a.remoteDesktopSyncClipboardToHost()
	if st.softKB.toastText != a.msg().RemoteDesktopToastClipboardImageSent() {
		t.Fatalf("toast after image sync = %q, want %q", st.softKB.toastText, a.msg().RemoteDesktopToastClipboardImageSent())
	}

	// Verify writeClipboardImage fallback writes PNG back to MyGo clipboard.
	tt.SetClipboardData(transfer.TextData("clear"))
	tt.Frame()
	if st.cursorClip.writeClipboardImage == nil {
		t.Fatal("writeClipboardImage not bound")
	}
	st.cursorClip.writeClipboardImage(pngBytes)
	tt.Frame()
	gotPNG := st.cursorClip.readClipboardImage()
	if !bytes.Equal(gotPNG, pngBytes) {
		t.Fatalf("roundtrip clipboard PNG len = %d, want %d", len(gotPNG), len(pngBytes))
	}
}
