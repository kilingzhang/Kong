package remotedesktop

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/remoteview"
	"kong/internal/ui/kit"
)

func TestRemoteDesktopMobileFullScreenStageAndKeyboard(t *testing.T) {
	mockScreen := makeMockRemoteMacScreen(1280, 720)

	// A. Desktop 1280x800 stages (controlling + popovers + connecting).
	rDesk, hDesk := newTestController(t)
	hDesk.lang = "zh-Hans"
	hDesk.desktop = true
	stD := rDesk.remoteDesktopState()
	stD.open = true
	stD.gen = 1
	stD.label = "kong-dev-remote"
	stD.phase = remoteDesktopStreaming
	stD.sessionID = "rhs_desk"
	stD.leaseID = "lease_desk"
	stD.codec = kongproto.RemoteHostCodecHEVC
	stD.decoder.measuredFPS = 60
	stD.decoder.transportName = "iroh_rtp"
	stD.quality = rdQualityHigh
	stD.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}
	stD.displays = []kongproto.RemoteHostDisplay{
		{ID: 1, Name: "Kuycon P32U", Width: 1920, Height: 1080},
		{ID: 2, Name: "Built-in Retina", Width: 1728, Height: 1117},
	}
	stD.windows = []kongproto.RemoteHostWindow{
		{ID: 101, PID: 50, AppName: "Cursor", Title: "Kong — controller.go"},
		{ID: 102, PID: 51, AppName: "Safari", Title: "Apple Developer Documentation"},
	}
	stD.decoder.frameW, stD.decoder.frameH = 1280, 720
	stD.decoder.jpeg = mockScreen
	stD.softKB.modifiers = map[string]bool{}

	ttDesk := ui.NewTester(func(c *ui.Context) {
		rDesk.remoteDesktopDesktopStage(c, kit.Colors(true), hDesk.Tx(c), true, func() {})
	}, 1280, 800)
	ttDesk.Frame()
	for _, want := range []string{"kong-dev-remote", "Kuycon P32U", "控制中"} {
		if !ttDesk.HasText(want) {
			t.Fatalf("desktop stage missing %q; texts=%v", want, ttDesk.Texts())
		}
	}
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
	r, h := newTestController(t)
	h.lang = "zh-Hans"
	h.desktop = false
	st := r.remoteDesktopState()
	st.open = true
	st.gen = 1
	st.label = "kong-dev-remote"
	st.phase = remoteDesktopStreaming
	st.sessionID = "rhs_mobile"
	st.leaseID = "lease_mobile"
	st.codec = kongproto.RemoteHostCodecHEVC
	st.decoder.measuredFPS = 60
	st.decoder.transportName = "iroh_rtp"
	st.quality = rdQualityHigh
	st.appLib.viewMode = rdViewModeDesktop
	st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}
	st.displays = []kongproto.RemoteHostDisplay{
		{ID: 1, Name: "Kuycon P32U", Width: 1920, Height: 1080},
		{ID: 2, Name: "Built-in Retina", Width: 1728, Height: 1117},
	}
	st.decoder.frameW, st.decoder.frameH = 1280, 720
	st.decoder.jpeg = mockScreen
	st.cursorClip.trackpadMode = true
	st.cursorClip.cursorNX, st.cursorClip.cursorNY = 0.56, 0.44
	st.softKB.modifiers = map[string]bool{}
	st.softKB.modLocked = map[string]bool{}

	tt := ui.NewTester(func(c *ui.Context) {
		h.ViewportSize(c)
		r.remoteDesktopDialog(c, kit.Colors(true))
	}, 390, 844)
	tt.Frame()
	for _, want := range []string{"dev-remote", "右键", "触控板区域"} {
		if !tt.HasText(want) {
			t.Fatalf("mobile portrait controlling missing %q; texts=%v", want, tt.Texts())
		}
	}
	saveRemoteHostSnapshot(t, tt, "v4-mobile-portrait-docked-zh")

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

	st.menusA.mobileSheetOpen = false
	st.zoom = 1.5
	st.menusA.mobileToolbarExpanded = false
	st.viewportHUD.lastCanvasW, st.viewportHUD.lastCanvasH = 844, 390
	ttLand := ui.NewTester(func(c *ui.Context) {
		h.ViewportSize(c)
		r.remoteDesktopDialog(c, kit.Colors(true))
	}, 844, 390)
	ttLand.Frame()
	saveRemoteHostSnapshot(t, ttLand, "v4-mobile-landscape-pullhandle-zh")

	st.menusA.mobileToolbarExpanded = true
	ttLand.Frame()
	saveRemoteHostSnapshot(t, ttLand, "v4-mobile-landscape-expanded-zh")
}

func TestRemoteDesktopFullParityHUDAndFourStateModifiersAndPrefs(t *testing.T) {
	r, h := newTestController(t)
	h.lang = "zh-Hans"
	st := r.remoteDesktopState()

	t0 := time.Now()
	r.remoteDesktopModifierPressDown("cmd", "command", t0)
	if !st.softKB.modifiers["cmd"] || !st.softKB.modHolding["cmd"] {
		t.Fatalf("expected holding cmd on down: mods=%v holding=%v", st.softKB.modifiers, st.softKB.modHolding)
	}
	r.remoteDesktopModifierPressUp("cmd", "command", t0.Add(350*time.Millisecond))
	if st.softKB.modifiers["cmd"] || st.softKB.modLocked["cmd"] {
		t.Fatalf("expected hold release on lift after 350ms: mods=%v locked=%v", st.softKB.modifiers, st.softKB.modLocked)
	}

	t1 := t0.Add(1 * time.Second)
	r.remoteDesktopModifierPressDown("alt", "alt", t1)
	r.remoteDesktopModifierPressUp("alt", "alt", t1.Add(80*time.Millisecond))
	if !st.softKB.modifiers["alt"] || st.softKB.modLocked["alt"] {
		t.Fatalf("quick tap should set sticky alt: mods=%v locked=%v", st.softKB.modifiers, st.softKB.modLocked)
	}
	r.remoteDesktopModifierPressDown("alt", "alt", t1.Add(180*time.Millisecond))
	r.remoteDesktopModifierPressUp("alt", "alt", t1.Add(240*time.Millisecond))
	if !st.softKB.modifiers["alt"] || !st.softKB.modLocked["alt"] {
		t.Fatalf("quick second tap should lock alt: mods=%v locked=%v", st.softKB.modifiers, st.softKB.modLocked)
	}

	if h.IsToolbarItemHidden("audio") {
		t.Fatal("audio button should be visible by default")
	}
	h.ToggleToolbarItemHidden("audio")
	if !h.IsToolbarItemHidden("audio") {
		t.Fatal("audio button should be hidden after toggle")
	}
	h.ToggleToolbarItemHidden("audio")
	if h.IsToolbarItemHidden("audio") {
		t.Fatal("audio button should be visible again after second toggle")
	}
	h.AddQuickInput("Deploy", "git status")
	if len(h.quickInputs) != 1 || h.quickInputs[0].Label != "Deploy" {
		t.Fatalf("unexpected quick inputs: %+v", h.quickInputs)
	}

	h.desktop = true
	st.open = true
	st.gen = 1
	st.label = "Mac Studio"
	st.phase = remoteDesktopStreaming
	st.sessionID = "rhs_full"
	st.leaseID = "lease_full"
	st.codec = kongproto.RemoteHostCodecHEVC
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
	st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}
	st.displays = []kongproto.RemoteHostDisplay{{ID: 1, Name: "Studio Display", Width: 2560, Height: 1440}}
	st.displayModes = []kongproto.RemoteHostDisplayMode{
		{Width: 2560, Height: 1440, HiDPI: true, RefreshRate: 60, Current: true},
		{Width: 1920, Height: 1080, HiDPI: true, RefreshRate: 60},
	}
	st.unlockUI.showDebugHUD = true
	st.cursorClip.dropHover = true

	tt := ui.NewTester(func(c *ui.Context) {
		r.remoteDesktopWindowView(c)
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

	h.RemoveQuickInput(h.quickInputs[0].ID)
	if len(h.quickInputs) != 0 {
		t.Fatalf("quick input should be removed: %+v", h.quickInputs)
	}
}

func TestRemoteDesktopRouteAFeatures(t *testing.T) {
	pw, ph := remoteDesktopVirtualDisplayLogicalSize(393, 852)
	if pw >= ph || pw < 480 || ph < 800 || ph > 1280 || pw%2 != 0 || ph%2 != 0 {
		t.Fatalf("portrait virtual size = %dx%d, want even portrait >=480x800 <=1280", pw, ph)
	}
	lw, lh := remoteDesktopVirtualDisplayLogicalSize(852, 393)
	if lw <= lh || lw < 800 || lh < 480 || lw > 1280 || lw%2 != 0 || lh%2 != 0 {
		t.Fatalf("landscape virtual size = %dx%d, want even landscape >=800x480 <=1280", lw, lh)
	}

	r, h := newTestController(t)
	h.lang = "zh-Hans"
	st := r.remoteDesktopState()
	if got := remoteDesktopEffectiveCursorScale(0); got != 1.0 {
		t.Fatalf("default cursor scale = %v, want 1.0", got)
	}
	r.remoteDesktopSetCursorScale(1.5)
	if st.cursorClip.cursorScale != 1.5 {
		t.Fatalf("cursorScale = %v, want 1.5", st.cursorClip.cursorScale)
	}
	r.remoteDesktopToggleChroma444()
	if !st.avDisplay.chroma444Enabled || st.avDisplay.hdrEnabled {
		t.Fatalf("expected chroma444 on & hdr off: chroma444=%v hdr=%v", st.avDisplay.chroma444Enabled, st.avDisplay.hdrEnabled)
	}
	r.remoteDesktopToggleHDR()
	if st.avDisplay.chroma444Enabled || !st.avDisplay.hdrEnabled {
		t.Fatalf("enabling HDR must disable chroma444: chroma444=%v hdr=%v", st.avDisplay.chroma444Enabled, st.avDisplay.hdrEnabled)
	}

	st.open = true
	st.phase = remoteDesktopStreaming
	st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}
	st.displays = []kongproto.RemoteHostDisplay{{ID: 1, Name: "Built-in", Width: 1728, Height: 1117, IsMain: true}}
	st.status.RemoteDesktopControl = true
	st.status.AccessibilityReady = true
	st.leaseID = "lease-1"
	st.menusA.infoMenuOpen = true
	tt := ui.NewTester(func(c *ui.Context) {
		r.remoteDesktopWindowView(c)
	}, 1240, 780)
	tt.Frame()
	if !tt.HasText("HEVC 4:4:4 锐利文字") {
		t.Fatalf("info popover missing HEVC 4:4:4 switch; texts=%v", tt.Texts())
	}
	saveRemoteHostSnapshot(t, tt, "routea-desktop-info-zh")
	// Every button that can be hidden has its switch.
	st.appShot.toolbarCustomOpen = true
	tt.Frame()
	tt.Advance(time.Second)
	saveRemoteHostSnapshot(t, tt, "routea-desktop-toolbar-list-zh")
	for id, name := range map[string]string{"privacy": h.Tx(nil).RemoteDesktopPrivacyTitle(), "mini_monitor": h.Tx(nil).RemoteDesktopMiniMonitor()} {
		// The button in the toolbar has the same name and lies above its switch.
		var row ui.Rect
		for _, info := range tt.AccessAll() {
			if info.Name == name && info.Bounds.Y > row.Y {
				row = info.Bounds
			}
		}
		tt.ClickAt(row.X+row.W/2, row.Y+row.H/2)
		if !h.IsToolbarItemHidden(id) {
			t.Fatalf("%s has no switch; texts=%v", id, tt.Texts())
		}
		h.ToggleToolbarItemHidden(id)
	}
	// The switches make it taller than the window, and its end can be reached.
	tt.Scroll(220, 600, 0, 2000)
	tt.Advance(time.Second)
	if btn, ok := tt.Access(h.Tx(nil).RemoteDesktopReconnect()); !ok || btn.Bounds.Y+btn.Bounds.H > 780 {
		t.Fatalf("Reconnect is out of reach: %+v", btn.Bounds)
	}
	st.appShot.toolbarCustomOpen = false
	st.menusA.infoMenuOpen = false
	st.menusA.targetMenuOpen = true
	tt.Frame()
	if !tt.HasText("自适应虚拟屏") {
		t.Fatalf("target popover missing Adaptive virtual display; texts=%v", tt.Texts())
	}
	saveRemoteHostSnapshot(t, tt, "routea-desktop-target-zh")

	h.desktop = false
	st.appLib.viewMode = rdViewModeDesktop
	st.menusA.targetMenuOpen = false
	st.menusA.mobileSheetOpen = true
	ttMob := ui.NewTester(func(c *ui.Context) {
		h.ViewportSize(c)
		r.remoteDesktopDialog(c, kit.Colors(true))
	}, 393, 852)
	ttMob.Frame()
	for _, want := range []string{"指针大小", "1.5×", "自适应虚拟屏", "HEVC 4:4:4 锐利文字"} {
		if !ttMob.HasText(want) {
			t.Fatalf("mobile sheet missing %q; texts=%v", want, ttMob.Texts())
		}
	}
	saveRemoteHostSnapshot(t, ttMob, "routea-mobile-sheet-zh")
}

func TestRemoteDesktopEmbeddedStageToolbarAndPopOut(t *testing.T) {
	r, h := newTestController(t)
	h.lang = "zh-Hans"
	h.anchorBlockID = "chat-1"
	st := r.remoteDesktopState()
	st.open = true
	st.gen = 1
	st.label = "Studio Mac"
	st.phase = remoteDesktopStreaming
	st.codec = kongproto.RemoteHostCodecHEVC
	st.decoder.streamFPS = 60
	st.decoder.measuredFPS = 60
	st.decoder.frameW, st.decoder.frameH = 1920, 1080
	st.decoder.jpeg = makeMockRemoteMacScreen(960, 540)
	st.displays = []kongproto.RemoteHostDisplay{{ID: 1, Name: "Studio Display", Width: 1920, Height: 1080, IsMain: true}}
	st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}
	st.status.RemoteDesktopControl = true
	st.status.AccessibilityReady = true
	st.leaseID = "lease-embedded"

	poppedOut := false
	tt := ui.NewTester(func(c *ui.Context) {
		r.remoteDesktopEmbeddedStage(c, kit.Colors(false), h.Tx(c), 520, func() {}, func() { poppedOut = true })
	}, 520, 680)
	tt.Frame()
	if !tt.HasText("Studio Display") {
		t.Fatalf("expected embedded toolbar display name Studio Display; texts=%v", tt.Texts())
	}
	popBtn, found := tt.AccessByRole(ui.RoleButton, h.Msg().RemoteDesktopPopOutWindow())
	if !found {
		t.Fatalf("expected pop-out to separate window button in embedded toolbar; texts=%v", tt.Texts())
	}
	if _, foundClose := tt.AccessByRole(ui.RoleButton, h.Msg().RemoteDesktopClose()); foundClose {
		t.Fatalf("did not expect redundant modal Close button inside embedded toolbar")
	}
	tt.ClickAt(popBtn.Bounds.X+popBtn.Bounds.W/2, popBtn.Bounds.Y+popBtn.Bounds.H/2)
	if !poppedOut {
		t.Fatal("clicking pop-out button did not invoke callback")
	}

	ttWin := ui.NewTester(func(c *ui.Context) {
		r.remoteDesktopWindowView(c)
	}, 1024, 680)
	ttWin.Frame()
	if _, found := ttWin.AccessByRole(ui.RoleButton, h.Msg().RemoteDesktopDockInSidebar()); !found {
		t.Fatalf("expected Move to right panel button in standalone window; texts=%v", ttWin.Texts())
	}
}

// A computer that does not count this phone among the user's devices says
// so in one sentence, with no code fields, and the stage still closes.
func TestRemoteDesktopMobileNotYoursStageClosable(t *testing.T) {
	r, h := newTestController(t)
	h.lang = "zh-Hans"
	h.desktop = false
	h.phone = true
	st := r.remoteDesktopState()
	st.open = true
	st.gen = 1
	st.label = "Mac Studio"
	st.phase = remoteDesktopNotYours
	st.softKB.modifiers = map[string]bool{}

	coarsePrefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	tt := ui.NewTesterWith(func(c *ui.Context) {
		h.ViewportSize(c)
		r.remoteDesktopDialog(c, kit.Colors(false))
	}, 390, 844, ui.TesterOptions{Preferences: coarsePrefs, Dark: false})
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()

	if !r.remoteDesktopIsAppMode(st) {
		t.Fatalf("expected phone viewport to default to App Mode, got viewMode=%q", st.appLib.viewMode)
	}
	tx := h.Msg()
	if !tt.HasText(tx.DevicesNotYoursFmt("Mac Studio")) || !tt.HasText(tx.RemoteDesktopNotYoursDetail()) {
		t.Fatalf("expected the not-yours notice, got %v", tt.Texts())
	}
	saveRemoteHostSnapshot(t, tt, "mobile-remote-desktop-not-yours-light")

	tt.Click("关闭")
	tt.Frame()
	if r.IsOpen() {
		t.Fatal("expected Close in the mobile App Mode notice to dismiss Remote Desktop")
	}
}

func TestRemoteDesktopWindowsNotYoursOffersNoAppleShare(t *testing.T) {
	r, h := newTestController(t)
	h.lang = "zh-Hans"
	h.desktop = false
	h.phone = true
	h.hosts = []kongproto.HostRecord{{
		ID:     "rec-win",
		HostID: "host-win",
		Label:  "build-pc",
		Card:   &kongproto.NodeCard{Platform: "windows"},
	}}

	st := r.remoteDesktopState()
	st.open = true
	st.gen = 1
	st.recordID = "rec-win"
	st.hostID = "host-win"
	st.label = "build-pc"
	st.phase = remoteDesktopNotYours

	coarsePrefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	tt := ui.NewTesterWith(func(c *ui.Context) {
		h.ViewportSize(c)
		r.remoteDesktopDialog(c, kit.Colors(false))
	}, 390, 844, ui.TesterOptions{Preferences: coarsePrefs, Dark: false})
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()

	tx := h.Msg()
	if !tt.HasText(tx.RemoteDesktopNotYoursDetail()) {
		t.Fatalf("expected the not-yours detail, got %v", tt.Texts())
	}
	if tt.HasText(tx.RemoteDesktopTryAppleShare()) {
		t.Fatalf("did not expect Apple Screen Sharing action for a Windows host, got %v", tt.Texts())
	}

	ttMode := ui.NewTester(func(c *ui.Context) {
		r.renderRDConnectionModeSwitch(c, remoteDesktopChrome(kit.Colors(false)), tx, st, false)
	}, 420, 120)
	ttMode.Frame()
	if ttMode.HasText(tx.RemoteDesktopConnModeAppleShare()) {
		t.Fatalf("did not expect Apple Screen Sharing mode for a Windows host, got %v", ttMode.Texts())
	}
	if !ttMode.HasText(tx.RemoteDesktopConnModeKong()) {
		t.Fatalf("expected Kong Server mode for a Windows host, got %v", ttMode.Texts())
	}
}

func TestRemoteDesktopModifierLabelsFollowHostOS(t *testing.T) {
	r, h := newTestController(t)
	h.desktop = true
	h.lang = "en"
	h.hosts = []kongproto.HostRecord{{
		ID:     "rec-win",
		HostID: "host-win",
		Label:  "build-pc",
		Card:   &kongproto.NodeCard{Platform: "windows"},
	}}

	st := r.remoteDesktopState()
	st.recordID = "rec-win"
	st.hostID = "host-win"
	st.status.Platform = "windows"
	st.softKB.modifiers = map[string]bool{}

	tt := ui.NewTester(func(c *ui.Context) {
		r.renderDesktopCommandModifiersAndFnKeys(c, remoteDesktopChrome(kit.Colors(false)), h.Msg(), st)
	}, 460, 240)
	tt.Frame()
	for _, want := range []string{"Win", "Ctrl", "Alt", "Shift"} {
		if !tt.HasText(want) {
			t.Fatalf("expected %q modifier for a Windows host, got %v", want, tt.Texts())
		}
	}
	for _, unwanted := range []string{"Cmd", "Opt"} {
		if tt.HasText(unwanted) {
			t.Fatalf("did not expect %q modifier for a Windows host, got %v", unwanted, tt.Texts())
		}
	}
	if got := r.remoteDesktopModifierSymbol(st, h.Msg(), "cmd"); got != "Win" {
		t.Fatalf("Windows touch cmd label = %q, want Win", got)
	}

	st.status.Platform = "darwin"
	if got := r.remoteDesktopModifierSymbol(st, h.Msg(), "cmd"); got != "⌘" {
		t.Fatalf("macOS touch cmd label = %q, want ⌘", got)
	}
	if got := r.remoteDesktopModifierLabel(st, h.Msg(), "alt"); got != "Opt" {
		t.Fatalf("macOS alt label = %q, want Opt", got)
	}
}

func TestRemoteDesktopTelemetryHUDCompactExpandedAndThresholds(t *testing.T) {
	r, h := newTestController(t)
	h.lang = "zh-Hans"
	h.desktop = true
	st := r.remoteDesktopState()
	st.open = true
	st.gen = 1
	st.label = "Mac Studio"
	st.phase = remoteDesktopStreaming
	st.sessionID = "rhs_hud"
	st.leaseID = "lease_hud"
	st.codec = kongproto.RemoteHostCodecHEVC
	st.decoder.transportName = "iroh_rtp"
	st.decoder.irohPathKind = "direct"
	st.decoder.frameW, st.decoder.frameH = 1920, 1080
	st.viewportHUD.streamConnectedAt = time.Now().Add(-65 * time.Second)
	st.viewportHUD.shownFPS = 60
	st.viewportHUD.hasRTT = true
	st.viewportHUD.rttUs = 14_000
	st.viewportHUD.rttMs = 14
	st.viewportHUD.decodeMs = 2.4
	st.viewportHUD.bitrateBps = 12_500_000
	st.viewportHUD.frameLatencyMs = 22.4
	st.viewportHUD.link = rdHUDLinkTelemetry{
		capDelayMs:        1.5,
		encodeDelayMs:     3.2,
		pacerDelayMs:      0.8,
		halfRTTMs:         7.0,
		assemblyDelayMs:   1.5,
		decodeRenderMs:    8.4,
		rawLossPct:        3.5,
		effectiveLossPct:  0.0,
		fecRecoveredPkts:  12,
		nackRecoveredPkts: 2,
		fecOverheadPct:    10.0,
		targetBitrateBps:  16_000_000,
		targetFPS:         60,
		targetScale:       1.0,
	}
	st.unlockUI.showDebugHUD = true

	tt := ui.NewTester(func(c *ui.Context) {
		r.remoteDesktopWindowView(c)
	}, 1240, 780)
	tt.Frame()
	for _, want := range []string{
		"00:01:05", "QUIC P2P", "22.4 ms", "1.5 / 3.2 / 0.8 ms", "7.0 / 1.5 / 8.4 ms",
		"3.5% → 0.0%", "+10.0% · 12/2", "16.0 Mbps · 60fps · 100%",
	} {
		if !tt.HasText(want) {
			t.Fatalf("expanded HUD missing %q; texts=%v", want, tt.Texts())
		}
	}
	saveRemoteHostSnapshot(t, tt, "remote-desktop-hud-expanded")

	// Click HUD surface to toggle to Compact 8-line Corner HUD.
	tt.Click(h.Msg().RemoteDesktopHUDCollapseTip())
	tt.Frame()
	if st.viewportHUD.hudMode != rdHUDModeCompact {
		t.Fatalf("expected hudMode=%q after click, got %q", rdHUDModeCompact, st.viewportHUD.hudMode)
	}
	for _, want := range []string{"00:01:05", "QUIC P2P", "60 fps", "12.5 Mbps", "14 ms", "22 ms frm.", "0.0% loss", "1080P"} {
		if !tt.HasText(want) {
			t.Fatalf("compact 8-line HUD missing %q; texts=%v", want, tt.Texts())
		}
	}
	if tt.HasText("1.5 / 3.2 / 0.8 ms") {
		t.Fatalf("compact HUD must hide expanded breakdown; texts=%v", tt.Texts())
	}
	saveRemoteHostSnapshot(t, tt, "remote-desktop-hud-compact")

	// Verify QUIC Relay / WSS, Kbps, and 2K/4K resolution tier mapping.
	st.decoder.irohPathKind = "relay"
	st.decoder.frameW, st.decoder.frameH = 2560, 1440
	st.viewportHUD.bitrateBps = 850_000
	tt.Frame()
	for _, want := range []string{"QUIC Relay", "850 Kbps", "2K"} {
		if !tt.HasText(want) {
			t.Fatalf("compact relay/2K HUD missing %q; texts=%v", want, tt.Texts())
		}
	}

	// A link on its Tailscale path is named so, not called a relay; the
	// window's route line and the Connections Monitor say the same.
	st.decoder.irohPathKind = "tailnet"
	tt.Frame()
	if !tt.HasText("QUIC Tailscale") || tt.HasText("QUIC Relay") {
		t.Fatalf("tailnet HUD should say QUIC Tailscale; texts=%v", tt.Texts())
	}
	if got := r.remoteDesktopRouteSummary(h.Msg()); got != "Iroh P2P · Tailscale" {
		t.Fatalf("route summary on the tailnet path = %q", got)
	}
	if got := r.remoteDesktopLinkPath(st); got != "tailnet" {
		t.Fatalf("link path reported to the Connections Monitor = %q, want tailnet", got)
	}

	st.decoder.transportName = "ws_frames"
	st.decoder.frameW, st.decoder.frameH = 3840, 2160
	tt.Frame()
	for _, want := range []string{"WSS", "4K"} {
		if !tt.HasText(want) {
			t.Fatalf("compact WSS/4K HUD missing %q; texts=%v", want, tt.Texts())
		}
	}

	// Click Compact HUD to switch back to Expanded HUD.
	tt.Click(h.Msg().RemoteDesktopHUDExpandTip())
	tt.Frame()
	if st.viewportHUD.hudMode != rdHUDModeExpanded {
		t.Fatalf("expected hudMode=%q after second click, got %q", rdHUDModeExpanded, st.viewportHUD.hudMode)
	}
}

func TestRemoteDesktopPrivacyLabelsLocalizedAndMiniMonitorToggle(t *testing.T) {
	r, h := newTestController(t)
	h.lang = "zh-Hans"
	h.desktop = true
	st := r.remoteDesktopState()
	st.open = true
	st.gen = 1
	st.label = "Mac mini"
	st.phase = remoteDesktopStreaming
	st.sessionID = "rhs_mm"
	st.leaseID = "lease_mm"
	st.stream = &kongrpc.RemoteHostStream{}
	st.decoder.targetFPS = 120
	st.decoder.frameW, st.decoder.frameH = 1920, 1080
	st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}
	st.displays = []kongproto.RemoteHostDisplay{{ID: 1, Name: "Studio Display", Width: 1920, Height: 1080}}

	ps := r.privacyUIState()
	ps.menuOpen = true
	tt := ui.NewTester(func(c *ui.Context) {
		r.remoteDesktopWindowView(c)
	}, 1240, 780)
	tt.Frame()
	for _, want := range []string{"被控端防窥", "关闭防窥", "防窥遮罩", "熄灭物理屏幕", "静音被控端扬声器"} {
		if !tt.HasText(want) {
			t.Fatalf("privacy popover missing localized zh-Hans label %q; texts=%v", want, tt.Texts())
		}
	}
	for _, raw := range []string{"curtain", "screen_off"} {
		if tt.HasText(raw) {
			t.Fatalf("privacy popover leaked raw fallback %q; texts=%v", raw, tt.Texts())
		}
	}
	ps.menuOpen = false

	// Toggle Mini Monitor via toolbar button.
	tt.Click(h.Msg().RemoteDesktopMiniMonitor())
	tt.Frame()
	if !st.appLib.miniMonitor.active || !st.decoder.userViewOnly || st.leaseID != "" {
		t.Fatalf("mini monitor state mismatch: active=%v viewOnly=%v lease=%q", st.appLib.miniMonitor.active, st.decoder.userViewOnly, st.leaseID)
	}
	if st.decoder.targetFPS < 15 || st.decoder.targetFPS > 30 {
		t.Fatalf("mini monitor fps = %d, want in [15, 30]", st.decoder.targetFPS)
	}
	for _, want := range []string{"Mac mini", h.Msg().RemoteDesktopMiniMonitorExit(), h.Msg().RemoteDesktopDisconnect()} {
		if !tt.HasText(want) {
			t.Fatalf("mini monitor bar missing %q; texts=%v", want, tt.Texts())
		}
	}

	// Restore full window via Mini Monitor exit button.
	tt.Click(h.Msg().RemoteDesktopMiniMonitorExit())
	tt.Frame()
	if st.appLib.miniMonitor.active || st.decoder.userViewOnly || st.decoder.targetFPS != 120 {
		t.Fatalf("expected mini monitor exit to restore state: active=%v viewOnly=%v fps=%d", st.appLib.miniMonitor.active, st.decoder.userViewOnly, st.decoder.targetFPS)
	}
}

func TestRemoteDesktopTelemetryCollectionRespectsDebugHUDFlag(t *testing.T) {
	var timing remoteview.StageTelemetryTracker
	timing.RecordRender(3.0, 1.0)
	sampleOff := collectRDTelemetrySample(rdReadLoopHandle{stageTiming: &timing}, false, false)
	if sampleOff.hasStats || sampleOff.hasStage {
		t.Fatalf("expected zero telemetry polling when HUD is off, got %+v", sampleOff)
	}
	sampleOn := collectRDTelemetrySample(rdReadLoopHandle{stageTiming: &timing}, true, true)
	if !sampleOn.hasStage || sampleOn.stage.DecodeMs != 3.0 || sampleOn.stage.RenderMs != 1.0 {
		t.Fatalf("expected StageTelemetryTracker snapshot when debugHUD is on, got %+v", sampleOn.stage)
	}

	var st remoteDesktopState
	st.viewportHUD.rttUs = 20_000 // ½RTT = 10ms
	sampleOn.srvTel = kongproto.RemoteHostStreamTelemetry{
		CaptureDelayUs:   2_000,
		EncodeDelayUs:    4_000,
		PacerDelayUs:     1_000,
		FECOverheadPct:   12.5,
		TargetBitrateBps: 8_000_000,
		TargetFPS:        45,
		TargetScale:      0.75,
	}
	sampleOn.pipeTiming = kongproto.RemoteHostPipelineTiming{AssemblyDelayUs: 1_500}
	sampleOn.netStats = kongproto.RemoteHostReceiverNetStats{RawLossPct: 4.0, EffectiveLossPct: 0.2, FECRecoveredPkts: 9}
	applyRDDebugTelemetry(&st, sampleOn)
	// 2.0 + 4.0 + 1.0 + 10.0 + 1.5 + 4.0 = 22.5 ms
	if st.viewportHUD.frameLatencyMs < 22.49 || st.viewportHUD.frameLatencyMs > 22.51 {
		t.Fatalf("frameLatencyMs = %v, want 22.5", st.viewportHUD.frameLatencyMs)
	}
	if st.viewportHUD.link.rawLossPct != 4.0 || st.viewportHUD.link.effectiveLossPct != 0.2 || st.viewportHUD.link.targetFPS != 45 {
		t.Fatalf("unexpected link telemetry: %+v", st.viewportHUD.link)
	}
}

func TestRemoteDesktopMobileEmbeddedStageAndHUDState(t *testing.T) {
	r, h := newTestController(t)
	h.lang = "en"
	h.desktop = false
	h.phone = true
	st := r.remoteDesktopState()
	st.open = true
	st.gen = 1
	st.label = "Mac Studio"
	st.sessionID = "sess-emb-mob"
	st.phase = remoteDesktopStreaming
	st.codec = kongproto.RemoteHostCodecHEVC
	st.decoder.streamFPS = 60
	st.decoder.hasDecodedFrame = false
	st.displays = []kongproto.RemoteHostDisplay{{ID: 1, Name: "Studio Display", Width: 1920, Height: 1080, IsMain: true}}
	st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}
	st.status.RemoteDesktopControl = true
	st.status.AccessibilityReady = true
	st.leaseID = "lease-pending-frame"
	st.softKB.modifiers = map[string]bool{}
	st.softKB.modLocked = map[string]bool{}

	coarsePrefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	tt := ui.NewTesterWith(func(c *ui.Context) {
		r.remoteDesktopEmbeddedStage(c, kit.Colors(true), h.Tx(c), 402, func() {}, func() {})
	}, 402, 720, ui.TesterOptions{Preferences: coarsePrefs, Dark: true})
	tt.SetInsets(0, 0, 34, 0)
	tt.Frame()

	// Embedded mobile defaults to Desktop mode with trackpad + zoom (never stretched portrait App mode).
	if st.appLib.viewMode != rdViewModeDesktop || st.appLib.appModeHome || !st.cursorClip.trackpadMode {
		t.Fatalf("expected embedded mobile to default to desktop trackpad mode, got mode=%q home=%v trackpad=%v",
			st.appLib.viewMode, st.appLib.appModeHome, st.cursorClip.trackpadMode)
	}

	// Video stream without a decoded frame must not falsely show emerald Controlling.
	if tt.HasText(h.Msg().RemoteDesktopControlling()) {
		t.Fatalf("did not expect In control badge before first video frame decodes; texts=%v", tt.Texts())
	}
	if !tt.HasText(h.Msg().RemoteDesktopConnecting()) {
		t.Fatalf("expected honest connecting indicator while awaiting first frame; texts=%v", tt.Texts())
	}

	// Once a video frame has decoded, Controlling state and trackpad capsule appear cleanly within 402pt width.
	st.decoder.hasDecodedFrame = true
	st.decoder.jpeg = makeMockRemoteMacScreen(960, 540)
	st.detail = "control_lease_conflict"
	tt.Frame()

	if !tt.HasText(h.Msg().RemoteDesktopControlling()) {
		t.Fatalf("expected In control badge once video frame decoded; texts=%v", tt.Texts())
	}
	if !tt.HasText(h.Msg().RemoteDesktopRightClick()) {
		t.Fatalf("expected embedded desktop trackpad floating right-click control; texts=%v", tt.Texts())
	}
	if _, found := tt.AccessByRole(ui.RoleButton, h.Msg().RemoteDesktopMoreControls()); !found {
		t.Fatalf("expected mobile embedded More controls button; texts=%v", tt.Texts())
	}
	if !tt.HasText(h.Msg().RemoteDesktopLeaseConflict()) {
		t.Fatalf("expected wrapped lease conflict banner; texts=%v", tt.Texts())
	}
	saveRemoteHostSnapshot(t, tt, "rd-mobile-embedded-402")

	// Open the mobile control sheet from embedded stage and verify DialogBase overlay presentation.
	st.menusA.mobileSheetOpen = true
	for i := 0; i < 10; i++ {
		tt.Advance(25 * time.Millisecond)
		tt.Frame()
	}
	if !tt.HasText(h.Msg().RemoteDesktopClose()) {
		t.Fatalf("expected full-window mobile control sheet close label %q; texts=%v", h.Msg().RemoteDesktopClose(), tt.Texts())
	}
	if !tt.HasText("Studio Display") {
		t.Fatalf("expected display name inside mobile control sheet; texts=%v", tt.Texts())
	}
	saveRemoteHostSnapshot(t, tt, "rd-mobile-embedded-sheet-402")

	// Manual switch to App Mode inside embedded stage renders the full interactive App Library & Home Bar.
	st.menusA.mobileSheetOpen = false
	st.windows = []kongproto.RemoteHostWindow{
		{ID: 11, PID: 202, AppName: "Safari", BundleID: "com.apple.Safari", Title: "GitHub — embedded", Width: 1200, Height: 800, IsOnScreen: true},
	}
	st.appLib.remoteApps = []kongproto.RemoteHostApp{
		{Name: "Safari", BundleID: "com.apple.Safari", Running: true, PID: 202, IconPNG: testSyntheticAppIconPNG()},
	}
	r.remoteDesktopSetViewMode(rdViewModeApp)
	tt.Frame()
	if !st.appLib.appModeHome || !tt.HasText(h.Msg().RemoteDesktopAppLibraryTitle()) || !tt.HasText("GitHub — embedded") {
		t.Fatalf("expected embedded App Library with selectable Safari window; home=%v texts=%v", st.appLib.appModeHome, tt.Texts())
	}
	saveRemoteHostSnapshot(t, tt, "rd-mobile-embedded-app-library-402")

	if err := tt.Click("GitHub — embedded"); err != nil {
		t.Fatalf("click embedded App window: %v", err)
	}
	tt.Frame()
	if st.appLib.appModeHome || st.appLib.activeAppWindow == nil || st.appLib.activeAppWindow.ID != 11 {
		t.Fatalf("expected embedded window click to place Safari and show Home Bar; home=%v active=%+v", st.appLib.appModeHome, st.appLib.activeAppWindow)
	}
	if !tt.HasText("Safari") {
		t.Fatalf("expected embedded bottom Home Bar after placing window; texts=%v", tt.Texts())
	}

	// Switching embedded stage back to Desktop restores trackpad mode.
	r.remoteDesktopSetViewMode(rdViewModeDesktop)
	tt.Frame()
	if st.appLib.viewMode != rdViewModeDesktop || st.appLib.appModeHome || !st.cursorClip.trackpadMode {
		t.Fatalf("expected embedded desktop switchback to restore trackpad mode; mode=%q home=%v trackpad=%v",
			st.appLib.viewMode, st.appLib.appModeHome, st.cursorClip.trackpadMode)
	}
}
