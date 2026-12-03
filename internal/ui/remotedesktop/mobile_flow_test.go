package remotedesktop

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/ui/kit"
)

func TestMobileReturnPillAndInThreadPiPContinuity(t *testing.T) {
	r, h := newTestController(t)
	h.desktop = false
	h.lang = "zh-Hans"

	st, key, _ := r.activatePoolKey(kongproto.HostRecord{
		ID:     "rec-mob",
		HostID: "host-mob",
		Label:  "Studio M4",
	})
	st.open = true
	st.gen = r.allocateGen()
	st.connMeta.sessionKey = key
	st.hostID = "host-mob"
	st.recordID = "rec-mob"
	st.label = "Studio M4"
	st.phase = remoteDesktopStreaming
	st.sessionID = "rhs-mob"
	st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}
	st.displays = []kongproto.RemoteHostDisplay{{ID: 1, Width: 1920, Height: 1080, IsMain: true, Name: "Main"}}
	st.decoder.frameW, st.decoder.frameH = 1920, 1080
	st.decoder.videoBitmap = makeMockRemoteMacScreen(320, 200)
	st.appLib.viewMode = rdViewModeApp
	st.appLib.appModeHome = false
	st.softKB.modifiers = map[string]bool{}

	tt := ui.NewTester(func(c *ui.Context) {
		h.ViewportSize(c)
		r.RenderGlobalOverlays(c, kit.Colors(true), false, false)
	}, 390, 844)
	tt.Frame()

	// 1. Default compact Return-to-PiP capsule renders while full-screen mobile stage covers window.
	if !r.IsCoveringMainWindow() {
		t.Fatal("expected active full-screen mobile stage to report IsCoveringMainWindow() == true")
	}
	if !tt.HasText(h.Msg().MobileRDReturnBackToPiP()) {
		t.Fatalf("expected compact return pill %q; texts=%v", h.Msg().MobileRDReturnBackToPiP(), tt.Texts())
	}

	// 2. When active thread receives an Agent reply, return pill switches to emerald reply notice.
	h.replyNoticeLabel = h.Msg().MobileRDReturnAgentReplied()
	h.replyNoticeSessionID = "sess-active"
	tt.Frame()
	if !tt.HasText(h.Msg().MobileRDReturnAgentReplied()) {
		t.Fatalf("expected agent-replied return pill %q; texts=%v", h.Msg().MobileRDReturnAgentReplied(), tt.Texts())
	}
	saveRemoteHostSnapshot(t, tt, "rd-mobile-return-pill-reply")

	// 3. Tapping the return pill shrinks into in-thread PiP and uncovers the chat thread.
	if err := tt.Click(h.Msg().MobileRDReturnAgentReplied()); err != nil {
		t.Fatalf("click agent-replied pill: %v", err)
	}
	tt.Frame()
	if !st.appLib.miniMonitor.active || st.residency.tier != rdTierPiP || r.IsCoveringMainWindow() {
		t.Fatalf("expected active PiP uncovering main window; pip=%v tier=%v covering=%v",
			st.appLib.miniMonitor.active, st.residency.tier, r.IsCoveringMainWindow())
	}
	for _, want := range []string{"Studio M4", h.Msg().MobileRDPiPSendSnap(), h.Msg().MobileRDPiPExpand(), h.Msg().MobileRDPiPClose()} {
		if !tt.HasText(want) {
			t.Fatalf("in-thread PiP missing %q; texts=%v", want, tt.Texts())
		}
	}
	saveRemoteHostSnapshot(t, tt, "rd-mobile-inthread-pip")

	// 4. Tapping Snap to Chat encodes current frame to PNG and sends to active session.
	if err := tt.Click(h.Msg().MobileRDPiPSendSnap()); err != nil {
		t.Fatalf("click PiP snap button: %v", err)
	}
	tt.Frame()
	if len(h.sentSnapshots) != 1 || len(h.sentSnapshotTitles) != 1 {
		t.Fatalf("expected 1 sent snapshot, got %d (titles=%v)", len(h.sentSnapshots), h.sentSnapshotTitles)
	}
	if h.sentSnapshotTitles[0] != "Studio M4" {
		t.Fatalf("snapshot title = %q, want %q", h.sentSnapshotTitles[0], "Studio M4")
	}
	if _, err := png.Decode(bytes.NewReader(h.sentSnapshots[0])); err != nil {
		t.Fatalf("sent snapshot is not valid PNG: %v", err)
	}

	// 5. Dragging PiP card header moves the card within viewport bounds without losing controls.
	beforeHdr, ok := tt.Find("Studio M4")
	if !ok {
		t.Fatal("missing PiP header label before drag")
	}
	startX := beforeHdr.X + beforeHdr.W/2
	startY := beforeHdr.Y + beforeHdr.H/2
	tt.Move(startX, startY)
	tt.Press(startX, startY)
	for i := 1; i <= 5; i++ {
		tt.Advance(16 * time.Millisecond)
		k := float32(i) / 5
		tt.Move(startX-140*k, startY-260*k)
	}
	tt.Advance(16 * time.Millisecond)
	tt.Release(startX-140, startY-260)
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	afterHdr, ok := tt.Find("Studio M4")
	if !ok {
		t.Fatal("missing PiP header label after drag")
	}
	if afterHdr.X >= beforeHdr.X-20 || afterHdr.Y >= beforeHdr.Y-20 {
		t.Fatalf("expected PiP header to move left/up after drag: before=%+v after=%+v", beforeHdr, afterHdr)
	}
	if afterHdr.X < 0 || afterHdr.Y < 0 || afterHdr.X+afterHdr.W > 390 || afterHdr.Y+afterHdr.H > 844 {
		t.Fatalf("dragged PiP header escaped viewport: %+v", afterHdr)
	}

	// 6. Tapping Expand restores full screen and preserves saved App Mode.
	if err := tt.Click(h.Msg().MobileRDPiPExpand()); err != nil {
		t.Fatalf("click PiP expand button: %v", err)
	}
	tt.Frame()
	if st.appLib.miniMonitor.active || st.appLib.viewMode != rdViewModeApp || !r.IsCoveringMainWindow() {
		t.Fatalf("expected full-screen App Mode restored; pip=%v mode=%q covering=%v",
			st.appLib.miniMonitor.active, st.appLib.viewMode, r.IsCoveringMainWindow())
	}

	// 7. Re-enter PiP and tap Minimize/Close (×) to park session in background cleanly.
	if err := tt.Click(h.Msg().MobileRDReturnAgentReplied()); err != nil {
		t.Fatalf("re-enter PiP via return pill: %v", err)
	}
	tt.Frame()
	if err := tt.Click(h.Msg().MobileRDPiPClose()); err != nil {
		t.Fatalf("click PiP close button: %v", err)
	}
	tt.Frame()
	if !st.residency.parkedInBackground || r.IsCoveringMainWindow() || !st.open {
		t.Fatalf("expected session parked in background while staying open; parked=%v covering=%v open=%v",
			st.residency.parkedInBackground, r.IsCoveringMainWindow(), st.open)
	}
	if tt.HasText(h.Msg().MobileRDPiPSendSnap()) {
		t.Fatalf("expected PiP overlay hidden after minimize; texts=%v", tt.Texts())
	}
}

func TestMobileSnapshotSendToAgentFromThumbAndCrop(t *testing.T) {
	r, h := newTestController(t)
	h.desktop = false
	h.lang = "zh-Hans"

	st, key, _ := r.activatePoolKey(kongproto.HostRecord{
		ID:     "rec-snap",
		HostID: "host-snap",
		Label:  "Studio M4",
	})
	st.open = true
	st.gen = r.allocateGen()
	st.connMeta.sessionKey = key
	st.hostID = "host-snap"
	st.recordID = "rec-snap"
	st.label = "Studio M4"
	st.phase = remoteDesktopStreaming
	st.sessionID = "rhs-snap"
	st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}
	st.appLib.viewMode = rdViewModeApp
	st.appLib.appModeHome = false
	win := kongproto.RemoteHostWindow{
		ID:         42,
		PID:        777,
		AppName:    "Safari",
		Title:      "PR #42",
		Width:      1000,
		Height:     700,
		IsOnScreen: true,
	}
	st.appLib.activeAppWindow = &win
	st.softKB.modifiers = map[string]bool{}

	populateShot := func() {
		img := image.NewRGBA(image.Rect(0, 0, 120, 180))
		for y := 0; y < 180; y++ {
			for x := 0; x < 120; x++ {
				img.SetRGBA(x, y, color.RGBA{R: 32, G: 140, B: 220, A: 255})
			}
		}
		st.appShot.appShotPNG = encodeImageToPNGBytes(img)
		st.appShot.appShotImg = img
		st.appShot.appShotBmp = ui.NewBitmap(img)
		st.appShot.appShotW, st.appShot.appShotH = 120, 180
		st.appShot.appShotCropRect = rdCropRect{X: 0, Y: 0, W: 1, H: 1}
		st.appShot.appShotCropping = false
	}
	populateShot()

	tt := ui.NewTester(func(c *ui.Context) {
		h.ViewportSize(c)
		r.RenderGlobalOverlays(c, kit.Colors(true), false, false)
	}, 390, 844)
	tt.Frame()

	// 1. Floating screenshot card shows both Tap-to-crop and Send-to-Agent button.
	if !tt.HasText(h.Msg().RemoteDesktopAppSnapshotTapToCrop()) || !tt.HasText(h.Msg().MobileRDSnapshotSendToAgent()) {
		t.Fatalf("expected thumbnail card with TapToCrop & SendToAgent; texts=%v", tt.Texts())
	}
	saveRemoteHostSnapshot(t, tt, "rd-mobile-snapshot-card")
	if err := tt.Click(h.Msg().MobileRDSnapshotSendToAgent()); err != nil {
		t.Fatalf("click Send to Agent on thumbnail card: %v", err)
	}
	tt.Frame()
	if len(h.sentSnapshots) != 1 || h.sentSnapshotTitles[0] != "Safari · PR #42" {
		t.Fatalf("expected full snapshot sent for Safari · PR #42, got count=%d titles=%v",
			len(h.sentSnapshots), h.sentSnapshotTitles)
	}
	if st.appShot.appShotBmp != nil || !st.appLib.miniMonitor.active || r.IsCoveringMainWindow() {
		t.Fatalf("expected screenshot dismissed and PiP entered; bmp=%v pip=%v covering=%v",
			st.appShot.appShotBmp != nil, st.appLib.miniMonitor.active, r.IsCoveringMainWindow())
	}

	// 2. Expand back from PiP, enter CropView, adjust crop rect, and tap Send to Agent from CropView top bar.
	r.exitRDFloatingPiP(st)
	populateShot()
	tt.Frame()
	if err := tt.Click(h.Msg().RemoteDesktopAppSnapshotTapToCrop()); err != nil {
		t.Fatalf("open crop view from thumbnail: %v", err)
	}
	tt.Frame()
	if !st.appShot.appShotCropping || !tt.HasText(h.Msg().RemoteDesktopAppSnapshotCropDone()) || !tt.HasText(h.Msg().MobileRDSnapshotSendToAgent()) {
		t.Fatalf("expected CropView with Done & SendToAgent; cropping=%v texts=%v", st.appShot.appShotCropping, tt.Texts())
	}
	st.appShot.appShotCropRect = rdCropRect{X: 0.25, Y: 0.25, W: 0.5, H: 0.5}
	tt.Frame()
	saveRemoteHostSnapshot(t, tt, "rd-mobile-crop-send")
	if err := tt.Click(h.Msg().MobileRDSnapshotSendToAgent()); err != nil {
		t.Fatalf("click Send to Agent in CropView: %v", err)
	}
	tt.Frame()
	if len(h.sentSnapshots) != 2 || h.sentSnapshotTitles[1] != "Safari · PR #42" {
		t.Fatalf("expected cropped snapshot sent, got count=%d titles=%v",
			len(h.sentSnapshots), h.sentSnapshotTitles)
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(h.sentSnapshots[1]))
	if err != nil || cfg.Width != 60 || cfg.Height != 90 {
		t.Fatalf("cropped PNG size = %dx%d (err=%v), want 60x90", cfg.Width, cfg.Height, err)
	}
	if st.appShot.appShotCropping || st.appShot.appShotBmp != nil || !st.appLib.miniMonitor.active {
		t.Fatalf("expected CropView dismissed and PiP active; cropping=%v bmp=%v pip=%v",
			st.appShot.appShotCropping, st.appShot.appShotBmp != nil, st.appLib.miniMonitor.active)
	}
}

func TestRemoteDesktopMobileWave2AndPiPRegressions(t *testing.T) {
	t.Run("modifier_pointer_click_dedup_and_cancel", func(t *testing.T) {
		r, h := newTestController(t)
		h.desktop = false
		h.phone = true
		st := r.remoteDesktopState()
		st.open = true
		st.gen = r.allocateGen()
		st.phase = remoteDesktopStreaming
		st.sessionID = "rhs-mod"
		st.leaseID = "lease-mod"
		st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}
		st.decoder.frameW, st.decoder.frameH = 1920, 1080
		st.decoder.videoBitmap = makeMockRemoteMacScreen(320, 180)
		st.appLib.viewMode = rdViewModeDesktop
		st.softKB.keyboardOpen = true
		st.softKB.modifiers = map[string]bool{}

		tt := ui.NewTester(func(c *ui.Context) {
			h.ViewportSize(c)
			r.remoteDesktopMobileStage(c, kit.Colors(true), h.Tx(c), func() {})
		}, 390, 844)
		tt.Frame()

		// Click toggles cmd sticky once (InputPointerDown + InputPointerUp must NOT double-toggle with OnClick).
		if err := tt.Click("⌘"); err != nil {
			t.Fatalf("click cmd modifier: %v", err)
		}
		tt.Frame()
		if !st.softKB.modifiers["cmd"] {
			t.Fatalf("expected cmd modifier active after single tap (no double toggle), mods=%v", st.softKB.modifiers)
		}

		// Canceled hold on ctrl releases cleanly without sticking.
		t0 := time.Now()
		r.remoteDesktopModifierPressDown("ctrl", "control", t0)
		if !st.softKB.modifiers["ctrl"] {
			t.Fatal("expected ctrl held on down")
		}
		r.remoteDesktopModifierPressCancel("ctrl", "control")
		if st.softKB.modifiers["ctrl"] || st.softKB.modLocked["ctrl"] {
			t.Fatalf("expected canceled hold to clear ctrl cleanly, mods=%v locked=%v", st.softKB.modifiers, st.softKB.modLocked)
		}
	})

	t.Run("sticky_shift_and_shifted_symbol_dispatch", func(t *testing.T) {
		r, h := newTestController(t)
		h.desktop = false
		cli, stream, streamMsgs := dialMockStreamSession(t)
		st := r.remoteDesktopState()
		st.open = true
		st.gen = r.allocateGen()
		st.phase = remoteDesktopStreaming
		st.client = cli
		st.stream = stream
		st.sessionID = "rhs-kb"
		st.leaseID = "lease-kb"
		st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}
		st.softKB.modifiers = map[string]bool{"shift": true}
		st.softKB.modLocked = map[string]bool{}

		collectUntilKeyUp := func(wantUpKey string) []map[string]any {
			var out []map[string]any
			deadline := time.Now().Add(2 * time.Second)
			for time.Now().Before(deadline) {
				msg := waitStreamLimitMsg(t, streamMsgs, "input")
				evList, _ := msg["events"].([]any)
				for _, raw := range evList {
					if m, ok := raw.(map[string]any); ok {
						out = append(out, m)
						if m["kind"] == "key_up" && m["key"] == wantUpKey {
							return out
						}
					}
				}
			}
			t.Fatalf("timed out waiting for key_up %q; got=%+v", wantUpKey, out)
			return nil
		}

		r.remoteDesktopDispatchVirtualText("a")
		evsA := collectUntilKeyUp("shift")
		if len(evsA) < 3 || evsA[0]["kind"] != "key_down" || evsA[0]["key"] != "a" {
			t.Fatalf("expected key_down 'a' followed by key_up 'shift', got %+v", evsA)
		}
		if st.softKB.modifiers["shift"] {
			t.Fatal("expected one-shot sticky shift consumed after dispatch")
		}

		st.softKB.modifiers["cmd"] = true
		r.remoteDesktopDispatchVirtualText("+")
		evsPlus := collectUntilKeyUp("command")
		if len(evsPlus) < 3 || evsPlus[0]["kind"] != "key_down" || evsPlus[0]["key"] != "=" {
			t.Fatalf("expected shifted symbol '+' mapped to base key '=' followed by key_up 'command', got %+v", evsPlus)
		}
	})

	t.Run("pip_restores_app_home_and_cancels_resize_timer", func(t *testing.T) {
		r, h := newTestController(t)
		h.desktop = false
		h.phone = true
		st := r.remoteDesktopState()
		st.open = true
		st.gen = r.allocateGen()
		st.phase = remoteDesktopStreaming
		st.appLib.viewMode = rdViewModeApp
		st.appLib.appModeHome = true
		st.avDisplay.virtualResizeTimer = time.AfterFunc(time.Hour, func() {})

		r.enterRDFloatingPiP(st)
		if !st.appLib.miniMonitor.active || st.appLib.appModeHome {
			t.Fatalf("expected PiP active with appModeHome hidden: active=%v home=%v", st.appLib.miniMonitor.active, st.appLib.appModeHome)
		}
		if st.avDisplay.virtualResizeTimer != nil {
			t.Fatal("expected enterRDFloatingPiP to stop and clear virtualResizeTimer")
		}

		r.exitRDFloatingPiP(st)
		if st.appLib.miniMonitor.active || st.appLib.viewMode != rdViewModeApp || !st.appLib.appModeHome {
			t.Fatalf("expected exitRDFloatingPiP to restore appModeHome=true: active=%v mode=%q home=%v",
				st.appLib.miniMonitor.active, st.appLib.viewMode, st.appLib.appModeHome)
		}
	})

	t.Run("keyboard_mutual_exclusion_and_chrome_blocking", func(t *testing.T) {
		r, h := newTestController(t)
		h.desktop = false
		h.phone = true
		svc := &fakeRemoteViewService{surf: fakeRemoteSurface{h: 9}}
		cli, _, _ := dialMockStreamSession(t)
		st := r.remoteDesktopState()
		st.open = true
		st.gen = r.allocateGen()
		st.client = cli
		st.phase = remoteDesktopStreaming
		st.svc = svc
		st.surface = svc.surf
		st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}

		st.softKB.keyboardOpen = true
		r.openMobileControlSheet(nil, st)
		if st.softKB.keyboardOpen || !st.menusA.mobileSheetOpen {
			t.Fatalf("expected opening sheet to close soft keyboard: kb=%v sheet=%v", st.softKB.keyboardOpen, st.menusA.mobileSheetOpen)
		}
		st.menusA.mobileSheetOpen = false

		st.softKB.keyboardOpen = true
		r.remoteDesktopOpenUnlockModal("unlock")
		if st.softKB.keyboardOpen || !st.unlockUI.unlockModalOpen {
			t.Fatalf("expected opening unlock modal to close soft keyboard: kb=%v unlock=%v", st.softKB.keyboardOpen, st.unlockUI.unlockModalOpen)
		}
		st.unlockUI.unlockModalOpen = false

		st.softKB.keyboardOpen = true
		r.remoteDesktopOpenAppLibrary(st)
		if st.softKB.keyboardOpen || !st.appLib.appModeHome {
			t.Fatalf("expected opening App Library to close soft keyboard: kb=%v home=%v", st.softKB.keyboardOpen, st.appLib.appModeHome)
		}
		st.appLib.appModeHome = false

		// Verify ChromeBlocking mirrors toolbar, crop, picker, and privacy menu states.
		checkChrome := func(label string, set func(bool)) {
			set(true)
			r.syncRemoteDesktopNativeInteraction()
			if !svc.interaction.ChromeBlocking {
				t.Fatalf("%s: expected ChromeBlocking=true", label)
			}
			set(false)
			r.syncRemoteDesktopNativeInteraction()
			if svc.interaction.ChromeBlocking {
				t.Fatalf("%s: expected ChromeBlocking=false after clear", label)
			}
		}
		checkChrome("mobileToolbarExpanded", func(v bool) { st.menusA.mobileToolbarExpanded = v })
		checkChrome("appShotCropping", func(v bool) { st.appShot.appShotCropping = v })
		checkChrome("pickerOpen", func(v bool) { st.pickerOpen = v })
		checkChrome("privacyMenuOpen", func(v bool) {
			ps := st.ensurePrivacyUIState()
			ps.mu.Lock()
			ps.menuOpen = v
			ps.mu.Unlock()
		})
	})

	t.Run("pull_handle_horizontally_centered", func(t *testing.T) {
		r, h := newTestController(t)
		h.desktop = false
		h.phone = true
		st := r.remoteDesktopState()
		st.open = true
		st.phase = remoteDesktopStreaming
		st.appLib.viewMode = rdViewModeDesktop
		st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}
		st.decoder.frameW, st.decoder.frameH = 390, 844
		st.decoder.jpeg = ui.NewBitmap(makeSyntheticTestRGBA(390, 844, color.RGBA{R: 255, G: 255, B: 255, A: 255}))
		st.zoom = 1.0 // full-bleed portrait frame forces rdDockOverlay collapsed pull handle over white pixels
		st.menusA.mobileToolbarExpanded = false

		tt := ui.NewTester(func(c *ui.Context) {
			h.ViewportSize(c)
			r.remoteDesktopDialog(c, kit.Colors(true))
		}, 390, 844)
		tt.Frame()

		img := tt.Image()
		// Inner 44x16 dark pill inside centered 88x44 button spans x=[173..217], y=[4..20].
		outsideLeft := img.RGBAAt(165, 12)
		insideRight := img.RGBAAt(205, 12)
		if outsideLeft.R < 180 || insideRight.R > 100 {
			t.Fatalf("expected pull handle dark pill centered at x=195 (outside=%+v, insideRight=%+v)", outsideLeft, insideRight)
		}
	})

	t.Run("soft_keyboard_uses_mygo_input_focus_bind", func(t *testing.T) {
		r, h := newTestController(t)
		h.desktop = false
		h.phone = true
		st := r.remoteDesktopState()
		st.open = true
		st.phase = remoteDesktopStreaming
		st.leaseID = "lease-kb"
		st.codec = kongproto.RemoteHostCodecHEVC
		st.svc = &fakeRemoteViewService{}
		st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}
		st.decoder.frameW, st.decoder.frameH = 1920, 1080
		st.decoder.videoBitmap = makeMockRemoteMacScreen(320, 180)

		var capturedCtx *ui.Context
		tt := ui.NewTester(func(c *ui.Context) {
			capturedCtx = c
			ch := remoteDesktopChrome(kit.Colors(true))
			tx := h.Msg()
			ui.Box(c).Fill().Children(func() {
				if st.softKB.keyboardOpen {
					ui.Box(c.Key("rd-mobile-kb-float")).Absolute().Left(0).Right(0).Bottom(0).Children(func() {
						r.renderRDMobileKBInput(c, ch, tx, st, true)
						r.remoteDesktopMobileShortcutBar(c, ch, tx)
					})
				}
			})
		}, 390, 844)
		tt.Frame()

		r.toggleMobileSoftKeyboard(capturedCtx, st)
		if !st.softKB.keyboardOpen || !st.softKB.kbPendingFocus || !st.softKB.kbFocusBind {
			t.Fatalf("expected toggleMobileSoftKeyboard to request MyGo FocusBind even on video stream: %+v", st.softKB)
		}
		tt.Frame() // consumes kbPendingFocus and calls kbHandle.Focus(c)
		tt.Frame() // observes kbFocusBind == true and stamps kbFocusedAt
		if st.softKB.kbFocusedAt.IsZero() {
			t.Fatalf("expected kbFocusedAt stamped after acquiring focus")
		}
		if el, ok := tt.Find(h.Msg().RemoteDesktopKeyboardInput()); !ok || el.W <= 0 {
			t.Fatalf("expected rd-mobile-kb-input mounted inside rd-mobile-kb-float, found=%v rect=%+v", ok, el)
		}

		// Simulate external keyboard dismissal (e.g., iOS keyboard Hide) clearing FocusBind.
		st.softKB.kbFocusBind = false
		tt.Frame()
		if st.softKB.keyboardOpen {
			t.Fatalf("expected external focus loss to close st.softKB.keyboardOpen cleanly")
		}
	})
}

func makeSyntheticTestRGBA(w, h int, col color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, col)
		}
	}
	return img
}
