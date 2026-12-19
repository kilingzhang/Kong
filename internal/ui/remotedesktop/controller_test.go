package remotedesktop

import (
	"context"
	"net"
	"reflect"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/remoteview"
	"kong/internal/ui/kit"
)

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
			expect: []string{"Connecting to that computer's desktop…"},
		},
		{
			name:   "unsupported",
			setup:  func(st *remoteDesktopState) { st.phase = remoteDesktopUnsupported },
			expect: []string{"This computer does not provide desktop sharing."},
		},
		{
			name:   "needs encrypted route",
			setup:  func(st *remoteDesktopState) { st.phase = remoteDesktopNeedsEncryption },
			expect: []string{"An encrypted route is required", "Remote Desktop needs an encrypted connection to this computer."},
		},
		{
			name:   "host permission missing",
			setup:  func(st *remoteDesktopState) { st.phase = remoteDesktopPermissionNeeded },
			expect: []string{"Permission needed on that computer", "record the screen and control input"},
		},
		{
			name:   "host needs restart",
			setup:  func(st *remoteDesktopState) { st.phase = remoteDesktopNeedsRestart },
			expect: []string{"Permission needed on that computer", "must restart"},
		},
		{
			name:   "device not granted",
			setup:  func(st *remoteDesktopState) { st.phase = remoteDesktopRemoteDisabled },
			expect: []string{"Desktop sharing is off for this device", "In Kong Settings on that computer"},
		},
		{
			name:   "not one of your devices",
			setup:  func(st *remoteDesktopState) { st.phase = remoteDesktopNotYours },
			expect: []string{"Studio Mac isn't one of your devices yet.", "Add one of them to the other with Add Device"},
		},
		{
			name: "display can take control",
			setup: func(st *remoteDesktopState) {
				st.phase = remoteDesktopStreaming
				st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}
				st.decoder.frameW, st.decoder.frameH = 1440, 900
				st.displays = []kongproto.RemoteHostDisplay{{ID: 1, Name: "Built-in"}}
			},
			expect: []string{"Take control", "Built-in"},
		},
		{
			name: "window is view only",
			setup: func(st *remoteDesktopState) {
				st.phase = remoteDesktopStreaming
				st.target = kongproto.RemoteHostTarget{Kind: "window", WindowID: 9, PID: 42}
				st.windows = []kongproto.RemoteHostWindow{{ID: 9, PID: 42, AppName: "Notes", Title: "Draft"}}
			},
			expect: []string{"View only", "Notes · Draft"},
			absent: []string{"Take control"},
		},
		{
			name: "control lease conflict",
			setup: func(st *remoteDesktopState) {
				st.phase = remoteDesktopStreaming
				st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}
				st.detail = "control_lease_conflict"
			},
			expect: []string{"Another device is controlling that computer."},
		},
		{
			name: "holding control shows control pill and command menu",
			setup: func(st *remoteDesktopState) {
				st.phase = remoteDesktopStreaming
				st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}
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
			r, _ := newTestController(t)
			st := r.remoteDesktopState()
			st.open = true
			st.gen = 1
			st.label = "Studio Mac"
			st.softKB.modifiers = map[string]bool{}
			tc.setup(st)
			tt := ui.NewTester(func(c *ui.Context) {
				r.remoteDesktopDialog(c, kit.Colors(false))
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

func TestParkActiveToBackgroundKeepsSessionAliveSynchronously(t *testing.T) {
	r, _ := newTestController(t)
	st := r.remoteDesktopState()
	st.open = true
	st.gen = 1
	st.connMeta.sessionKey = "host-old"
	st.phase = remoteDesktopStreaming
	st.sessionID = "session-old"
	st.leaseID = "lease-old"
	st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}
	r.ParkActiveToBackground()
	if st.sessionID != "session-old" {
		t.Fatalf("session id should stay alive in background, got %q", st.sessionID)
	}
	if !st.residency.parkedInBackground || !st.open {
		t.Fatalf("expected parked background residency keeping open=true: parked=%v open=%v", st.residency.parkedInBackground, st.open)
	}
	if st.phase != remoteDesktopStreaming {
		t.Fatalf("phase = %v, want streaming", st.phase)
	}
}

func TestRemoteDesktopResetKeepsMonotonicGeneration(t *testing.T) {
	r, _ := newTestController(t)
	st := r.remoteDesktopState()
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

func TestRemoteDesktopScaleAndThreeStateModifiersAndDockMode(t *testing.T) {
	r, _ := newTestController(t)
	st := r.remoteDesktopState()
	st.decoder.frameW, st.decoder.frameH = 1920, 1080
	st.viewportHUD.lastCanvasW, st.viewportHUD.lastCanvasH = 960, 540
	st.zoom = 1
	if got := remoteDesktopActualScale(st); got < 1.99 || got > 2.01 {
		t.Fatalf("actual scale = %v, want 2.0", got)
	}
	r.remoteDesktopToggleScale()
	if !st.viewportHUD.scaleActual || st.zoom < 1.99 {
		t.Fatalf("expected 1:1 scale ~2.0, got zoom=%v scaleActual=%v", st.zoom, st.viewportHUD.scaleActual)
	}
	r.remoteDesktopToggleScale()
	if st.viewportHUD.scaleActual || st.zoom != 1 {
		t.Fatalf("expected reset to Fit (1.0), got zoom=%v scaleActual=%v", st.zoom, st.viewportHUD.scaleActual)
	}

	t0 := time.Now()
	r.remoteDesktopTapModifier("cmd", "command", t0)
	if !st.softKB.modifiers["cmd"] || st.softKB.modLocked["cmd"] {
		t.Fatalf("first tap should set sticky only: mods=%v locked=%v", st.softKB.modifiers, st.softKB.modLocked)
	}
	r.remoteDesktopTapModifier("cmd", "command", t0.Add(200*time.Millisecond))
	if !st.softKB.modifiers["cmd"] || !st.softKB.modLocked["cmd"] {
		t.Fatalf("double tap should lock modifier: mods=%v locked=%v", st.softKB.modifiers, st.softKB.modLocked)
	}
	r.remoteDesktopTapModifier("shift", "shift", t0.Add(250*time.Millisecond))
	r.remoteDesktopConsumeStickyModifiers()
	if st.softKB.modifiers["shift"] {
		t.Fatalf("one-shot shift should clear after consume")
	}
	if !st.softKB.modifiers["cmd"] || !st.softKB.modLocked["cmd"] {
		t.Fatalf("locked cmd must stay active after consume")
	}
	r.remoteDesktopTapModifier("cmd", "command", t0.Add(900*time.Millisecond))
	if st.softKB.modifiers["cmd"] || st.softKB.modLocked["cmd"] {
		t.Fatalf("tap while locked must unlock and release")
	}

	if mode, _, _ := remoteDesktopMobileDockMode(390, 844, 0, 0, 1920, 1080, 1); mode != rdDockTop {
		t.Fatalf("iPhone portrait 16:9 should dock in top letterbox, got %v", mode)
	}
	if mode, _, _ := remoteDesktopMobileDockMode(844, 390, 0, 0, 1280, 1024, 1); mode != rdDockLeft {
		t.Fatalf("wide landscape with pillarbox should dock in left letterbox, got %v", mode)
	}
	if mode, _, _ := remoteDesktopMobileDockMode(844, 390, 0, 0, 1920, 1080, 1.5); mode != rdDockOverlay {
		t.Fatalf("zoomed edge-to-edge view should use pull-handle overlay, got %v", mode)
	}

	if got := remoteDesktopWindowLabel(kongproto.RemoteHostWindow{Title: "StatusIndicator"}, "Fallback"); got != "StatusIndicator" {
		t.Fatalf("empty AppName = %q, want StatusIndicator", got)
	}
	if got := remoteDesktopWindowLabel(kongproto.RemoteHostWindow{AppName: "Finder"}, "Fallback"); got != "Finder" {
		t.Fatalf("empty Title = %q, want Finder", got)
	}
	if got := remoteDesktopWindowLabel(kongproto.RemoteHostWindow{AppName: "Finder", Title: "Users"}, "Fallback"); got != "Finder · Users" {
		t.Fatalf("both set = %q, want Finder · Users", got)
	}
	if got := remoteDesktopWindowLabel(kongproto.RemoteHostWindow{AppName: "Notes", Title: "Notes"}, "Fallback"); got != "Notes" {
		t.Fatalf("duplicate title = %q, want Notes", got)
	}
}

func TestRemoteDesktopCanvasInputDoesNotUseExpiredElement(t *testing.T) {
	r, h := newTestController(t)
	st := r.remoteDesktopState()
	st.open = true
	st.gen = 1
	st.label = "Studio Mac"
	st.phase = remoteDesktopStreaming
	st.sessionID = "rhs_1"
	st.leaseID = "lease_1"
	st.codec = kongproto.RemoteHostCodecHEVC
	st.surface = fakeRemoteSurface{h: 1}
	st.stream = &kongrpc.RemoteHostStream{}
	st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}
	st.decoder.frameW, st.decoder.frameH = 1920, 1080
	st.softKB.modifiers = map[string]bool{}

	tt := ui.NewTester(func(c *ui.Context) {
		r.remoteDesktopDesktopStage(c, kit.Colors(true), h.Tx(c), true, func() {})
	}, 1200, 760)
	tt.Frame()
	tt.Frame()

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

type fakeRemoteViewService struct {
	surf           remoteview.Surface
	configured     int
	decoded        int
	decodedStripe  int
	audioPackets   int
	lastAudioCodec string
	audioEnabled   bool
	presentedRGBA  int
	lastRGBAW      int
	lastRGBAH      int
	lastRGBA       []byte
	decodeErr      error
	closed         int
	visible        bool
	interaction    remoteview.InteractionState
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
func (f *fakeRemoteViewService) SetAudioEnabled(on bool) error {
	f.audioEnabled = on
	return nil
}
func (f *fakeRemoteViewService) SetPiPEnabled(bool) error { return nil }
func (f *fakeRemoteViewService) StartPiP() error          { return nil }
func (f *fakeRemoteViewService) DecodeAudio([]byte, int64) error {
	f.audioPackets++
	return nil
}
func (f *fakeRemoteViewService) DecodeAudioFormat(codec string, _ []byte, _ int64) error {
	f.audioPackets++
	f.lastAudioCodec = codec
	return nil
}
func (f *fakeRemoteViewService) ReadClipboardImage() ([]byte, error) { return nil, nil }
func (f *fakeRemoteViewService) WriteClipboardImage([]byte) error    { return nil }
func (f *fakeRemoteViewService) Focus() error                        { return nil }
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
func (f *fakeRemoteViewService) DecodeReference(data []byte, keyframe bool, pts int64) error {
	return f.Decode(data, keyframe, pts)
}
func (f *fakeRemoteViewService) DecodeStriped(_ remoteview.StripedFrame) error {
	if f.decodeErr != nil {
		return f.decodeErr
	}
	f.decodedStripe++
	f.decoded++
	return nil
}
func (f *fakeRemoteViewService) PresentRGBA(w, h int, rgba []byte, _ int64) error {
	f.presentedRGBA++
	f.lastRGBAW = w
	f.lastRGBAH = h
	f.lastRGBA = append(f.lastRGBA[:0], rgba...)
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
	r, h := newTestController(t)
	st := r.remoteDesktopState()
	svc := &fakeRemoteViewService{surf: fakeRemoteSurface{h: 77}}
	st.open = true
	st.gen = 1
	st.label = "lab-pc-01"
	st.phase = remoteDesktopStreaming
	st.sessionID = "rhs_wait"
	st.leaseID = "lease_wait"
	st.codec = kongproto.RemoteHostCodecHEVC
	st.decoder.streamFPS = 60
	st.svc = svc
	st.surface = svc.surf
	st.decoder.svcVisible = true
	st.stream = &kongrpc.RemoteHostStream{}
	st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}
	st.displays = []kongproto.RemoteHostDisplay{{ID: 1, Name: "DELL P2422H", Width: 1920, Height: 1080}}
	st.softKB.modifiers = map[string]bool{}

	tt := ui.NewTester(func(c *ui.Context) {
		r.remoteDesktopDesktopStageMode(c, rdDesktopStageArgs{p: kit.Colors(true), tx: h.Tx(c), embedded: true, paneW: 760})
	}, 760, 620)
	tt.Frame()
	if !tt.HasText(h.Msg().RemoteDesktopStageStarting()) {
		t.Fatalf("expected awaiting-first-frame indicator before any frame decodes; texts=%v", tt.Texts())
	}
	if tt.HasText("HEVC 60fps") {
		t.Fatalf("must not fabricate 60fps before first frame decodes; texts=%v", tt.Texts())
	}
	if !tt.HasText("· HEVC") {
		t.Fatalf("expected codec pill without fake fps while waiting for frame 1; texts=%v", tt.Texts())
	}

	confOK, decOK := r.applyRemoteDesktopFrame(st, nil, nil, remoteDesktopFrame{
		codec: kongproto.RemoteHostCodecHEVC, configure: true, width: 1920, height: 1080, data: []byte{1, 2, 3}, keyframe: true,
	})
	if confOK || decOK || st.decoder.decoderConfigured || st.decoder.hasDecodedFrame || svc.configured != 0 {
		t.Fatalf("pre-AVCC frame must not configure or decode: confOK=%v decOK=%v cfg=%v has=%v configured=%d",
			confOK, decOK, st.decoder.decoderConfigured, st.decoder.hasDecodedFrame, svc.configured)
	}

	svc.decodeErr = remoteview.ErrKeyframeRequired
	confOK, decOK = r.applyRemoteDesktopFrame(st, nil, nil, remoteDesktopFrame{
		codec: kongproto.RemoteHostCodecHEVC, configure: true, width: 1920, height: 1080, avcc: []byte{1, 2, 3, 4}, data: []byte{9}, keyframe: false,
	})
	if !confOK || decOK || !st.decoder.decoderConfigured || st.decoder.hasDecodedFrame {
		t.Fatalf("keyframe-required decode must keep hasDecodedFrame=false: confOK=%v decOK=%v cfg=%v has=%v",
			confOK, decOK, st.decoder.decoderConfigured, st.decoder.hasDecodedFrame)
	}

	svc.decodeErr = nil
	confOK, decOK = r.applyRemoteDesktopFrame(st, nil, nil, remoteDesktopFrame{
		codec: kongproto.RemoteHostCodecHEVC, data: []byte{10, 20}, keyframe: true, pts: 1000,
	})
	if !confOK || !decOK || !st.decoder.hasDecodedFrame || svc.decoded != 1 {
		t.Fatalf("first decoded IDR should mark hasDecodedFrame=true: confOK=%v decOK=%v has=%v decoded=%d",
			confOK, decOK, st.decoder.hasDecodedFrame, svc.decoded)
	}
	tt.Frame()
	if tt.HasText(h.Msg().RemoteDesktopStageStarting()) {
		t.Fatalf("awaiting-first-frame overlay should clear after first decoded frame; texts=%v", tt.Texts())
	}
	if !tt.HasText("· HEVC 60fps") {
		t.Fatalf("expected codec + fps pill after first decoded frame; texts=%v", tt.Texts())
	}

	r.ParkActiveToBackground()
	if svc.closed != 0 || svc.visible {
		t.Fatalf("ParkActiveToBackground closed=%d visible=%v, want closed=0 visible=false", svc.closed, svc.visible)
	}
	if !st.decoder.hasDecodedFrame || !st.decoder.decoderConfigured {
		t.Fatalf("ParkActiveToBackground should retain decoded state: has=%v cfg=%v", st.decoder.hasDecodedFrame, st.decoder.decoderConfigured)
	}
	r.DisconnectSession(st.connMeta.sessionKey, true)
	if svc.closed != 1 {
		t.Fatalf("DisconnectSession closed = %d, want 1", svc.closed)
	}
}

func TestCloseRemoteDesktopTeardownKeepsClientAliveForNotifyThenClosesAsync(t *testing.T) {
	mockAddr, methods := startMockControlWSServer(t)
	dial := func() *kongrpc.Client {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
			Endpoint:  "ws://" + mockAddr,
			AutoStart: false,
			CustomDial: func(dCtx context.Context) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(dCtx, "tcp", mockAddr)
			},
		})
		if err != nil {
			t.Fatalf("ConnectControl: %v", err)
		}
		return cli
	}

	// 1. teardownLocalWith(false) MUST detach st.client while keeping it usable.
	cli1 := dial()
	defer cli1.Close(context.Background())
	r, _ := newTestController(t)
	st := r.remoteDesktopState()
	st.open = true
	st.client = cli1
	st.sessionID = "sess-1"
	st.teardownLocalWith(false)
	if st.client != nil {
		t.Fatal("teardownLocalWith(false) did not detach st.client")
	}
	probeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := cli1.Call(probeCtx, "server.status", map[string]any{}, nil); err != nil {
		t.Fatalf("client closed prematurely before host notify RPCs: %v", err)
	}
	<-methods // drain server.status

	// 2. closeRemoteDesktopWith(true, false) MUST detach immediately without blocking,
	// run host cleanup RPCs on the live client, and then close it.
	cli2 := dial()
	st.open = true
	st.client = cli2
	st.sessionID = "sess-2"
	st.leaseID = "lease-2"
	start := time.Now()
	r.closeRemoteDesktopWith(true, false)
	if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
		t.Fatalf("closeRemoteDesktopWith blocked caller for %v", elapsed)
	}
	if st.client != nil || st.open {
		t.Fatalf("closeRemoteDesktopWith left state open=%v client=%v", st.open, st.client)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		cCtx, cCancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		callErr := cli2.Call(cCtx, "server.status", map[string]any{}, nil)
		cCancel()
		if callErr != nil {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatal("closeRemoteDesktopWith notify goroutine did not close client after host cleanup")
}

func TestRemoteDesktopHighRefreshRateOptionsAndPrefs(t *testing.T) {
	target := kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}

	if got := remoteDesktopCaptureOptionsForQuality(nil, target, rdQualityHigh, 0, false); got.FPS != 60 || got.Preset != "high" {
		t.Fatalf("high default fps = %d preset=%q, want 60/high", got.FPS, got.Preset)
	}
	if got := remoteDesktopCaptureOptionsForQuality(nil, target, rdQualityHigh, 144, false); got.MaxWidth != 1920 || got.MaxHeight != 1920 {
		t.Fatalf("high default size = %dx%d, want 1920x1920 bounding box", got.MaxWidth, got.MaxHeight)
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

	r, h := newTestController(t)
	r.remoteDesktopSetFPS(144)
	if r.remoteDesktopState().decoder.targetFPS != 144 || h.maxFPS != 144 {
		t.Fatalf("after SetFPS(144): state=%d pref=%d", r.remoteDesktopState().decoder.targetFPS, h.maxFPS)
	}
	r.remoteDesktopSetFPS(60)
	if r.remoteDesktopState().decoder.targetFPS != 60 || h.maxFPS != 60 {
		t.Fatalf("after SetFPS(60): state=%d pref=%d", r.remoteDesktopState().decoder.targetFPS, h.maxFPS)
	}
}
