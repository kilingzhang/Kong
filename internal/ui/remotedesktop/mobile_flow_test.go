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
