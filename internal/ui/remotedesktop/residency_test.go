package remotedesktop

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/testrpc"
	"net"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/remoteview"
	"kong/internal/ui/kit"
)

func dialMockStreamSession(t *testing.T) (*kongrpc.Client, *kongrpc.RemoteHostStream, <-chan map[string]any) {
	t.Helper()
	return dialMockStreamSessionWithRPC(t, nil)
}

func dialMockStreamSessionWithRPC(
	t *testing.T,
	handle func(testrpc.Request) (any, *kongproto.APIError),
) (*kongrpc.Client, *kongrpc.RemoteHostStream, <-chan map[string]any) {
	t.Helper()
	return dialMockStreamSessionAnswering(t, handle, nil)
}

// dialMockStreamSessionAnswering also sends what answer returns for each text
// message the viewer writes on the stream.
func dialMockStreamSessionAnswering(
	t *testing.T,
	handle func(testrpc.Request) (any, *kongproto.APIError),
	answer func(map[string]any) map[string]any,
) (*kongrpc.Client, *kongrpc.RemoteHostStream, <-chan map[string]any) {
	t.Helper()
	streamMsgs := make(chan map[string]any, 32)
	if handle == nil {
		handle = func(testrpc.Request) (any, *kongproto.APIError) {
			return json.RawMessage(`{}`), nil
		}
	}
	srv := httptest.NewServer(&testrpc.Server{
		Features: []string{kongproto.FeatureRemoteHostV1},
		Other: testrpc.TakingUploads(fakeHostStreams(nil, func(ws *kongrpc.WSConn, raw []byte) {
			var m map[string]any
			if json.Unmarshal(raw, &m) != nil {
				return
			}
			if answer != nil {
				if reply := answer(m); reply != nil {
					out, _ := json.Marshal(reply)
					_ = ws.WriteText(out)
				}
			}
			select {
			case streamMsgs <- m:
			default:
			}
		})),
		Handle: handle,
	})
	t.Cleanup(srv.Close)

	addr := strings.TrimPrefix(srv.URL, "http://")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Endpoint:  "ws://" + addr,
		AutoStart: false,
		CustomDial: func(dCtx context.Context) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(dCtx, "tcp", addr)
		},
	})
	if err != nil {
		t.Fatalf("ConnectControl: %v", err)
	}
	t.Cleanup(func() { cli.Close(context.Background()) })

	stream, err := cli.StartHostStream(ctx, kongproto.RemoteHostCaptureOptions{})
	if err != nil {
		t.Fatalf("StartHostStream: %v", err)
	}
	t.Cleanup(func() { _ = stream.Close() })
	return cli, stream, streamMsgs
}

func waitStreamLimitMsg(t *testing.T, ch <-chan map[string]any, wantType string) map[string]any {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case m := <-ch:
			if m["type"] == wantType {
				return m
			}
		case <-deadline:
			t.Fatalf("timed out waiting for %q on stream", wantType)
			return nil
		}
	}
}

func TestResidencyBackgroundTierCloseAndPrefs(t *testing.T) {
	r, h := newTestController(t)
	cli, stream, streamMsgs := dialMockStreamSession(t)
	svc := &fakeRemoteViewService{surf: fakeRemoteSurface{h: 11}}

	st, _, _ := r.activatePoolKey(kongproto.HostRecord{ID: "rec-1", HostID: "host-1", Label: "Mac Studio"})
	st.open = true
	st.gen = r.allocateGen()
	st.hostID = "host-1"
	st.recordID = "rec-1"
	st.label = "Mac Studio"
	st.phase = remoteDesktopStreaming
	st.client = cli
	st.stream = stream
	st.sessionID = "rhs-test"
	st.svc = svc
	st.surface = svc.surf
	st.decoder.svcVisible = true
	st.decoder.targetFPS = 120
	st.avDisplay.audioEnabled = true
	st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}
	st.softKB.modifiers = map[string]bool{}

	// 1. Default close action parks session in background + sends 5fps/1.2Mbps/0.5x + shows one-time toast.
	if prevented := r.HandleDedicatedWindowCloseRequest(); !prevented {
		t.Fatal("default close window action must prevent destroy and park in background")
	}
	if !st.open || !st.residency.parkedInBackground || len(r.ResidentSessions()) != 1 {
		t.Fatalf("expected session resident in background: open=%v parked=%v sessions=%+v", st.open, st.residency.parkedInBackground, r.ResidentSessions())
	}
	if len(h.toasts) != 1 {
		t.Fatalf("expected 1 background toast on first close, got %d (%v)", len(h.toasts), h.toasts)
	}
	lim := waitStreamLimitMsg(t, streamMsgs, "stream.limits")
	if lim["max_fps"] != float64(5) || lim["max_bitrate_bps"] != float64(1_200_000) || lim["scale"] != 0.5 {
		t.Fatalf("unexpected background stream.limits: %+v", lim)
	}

	// Second close keeps background silently without spamming toast.
	if prevented := r.HandleDedicatedWindowCloseRequest(); !prevented {
		t.Fatal("second close should still park")
	}
	if len(h.toasts) != 1 {
		t.Fatalf("expected no duplicate background toast, got %d", len(h.toasts))
	}

	// 2. FocusSession restores full active limits + requests keyframe.
	r.FocusSession(st.connMeta.sessionKey)
	if st.residency.parkedInBackground {
		t.Fatal("FocusSession did not unpark session")
	}
	lim = waitStreamLimitMsg(t, streamMsgs, "stream.limits")
	if lim["max_fps"] != float64(0) || lim["max_bitrate_bps"] != float64(0) || lim["scale"] != float64(0) {
		t.Fatalf("unexpected active stream.limits: %+v", lim)
	}
	_ = waitStreamLimitMsg(t, streamMsgs, "stream.request_keyframe")

	// 3. KeepBackgroundFullFPS keeps 0 limits even when parked in background.
	h.keepBackgroundFullFPS = true
	if !r.HandleDedicatedWindowCloseRequest() {
		t.Fatal("expected close to park")
	}
	lim = waitStreamLimitMsg(t, streamMsgs, "stream.limits")
	if lim["max_fps"] != float64(0) || lim["max_bitrate_bps"] != float64(0) || lim["scale"] != float64(0) {
		t.Fatalf("KeepBackgroundFullFPS wire limits = %+v, want zeros", lim)
	}
	if got := r.desiredSessionResidencyTier(st); got != rdTierBackground {
		t.Fatalf("desired tier = %v, want background", got)
	}
	if fps, bps, scale := r.effectiveLimitsForTier(rdTierBackground); fps != 0 || bps != 0 || scale != 0 {
		t.Fatalf("KeepBackgroundFullFPS limits = (%d,%d,%v), want (0,0,0)", fps, bps, scale)
	}

	// 4. CloseWindowAction="pip" enters Floating PiP and pushes 24fps/4Mbps/0.75x.
	r.FocusSession(st.connMeta.sessionKey)
	_ = waitStreamLimitMsg(t, streamMsgs, "stream.limits")
	_ = waitStreamLimitMsg(t, streamMsgs, "stream.request_keyframe")
	h.closeWindowAction = "pip"
	if !r.HandleDedicatedWindowCloseRequest() {
		t.Fatal("pip close action must prevent destroy")
	}
	if !st.appLib.miniMonitor.active {
		t.Fatal("expected Floating PiP active on close action pip")
	}
	lim = waitStreamLimitMsg(t, streamMsgs, "stream.limits")
	if lim["max_fps"] != float64(24) || lim["max_bitrate_bps"] != float64(4_000_000) || lim["scale"] != 0.75 {
		t.Fatalf("unexpected PiP stream.limits: %+v", lim)
	}

	// 5. CloseWindowAction="disconnect" actually closes session.
	h.closeWindowAction = "disconnect"
	if r.HandleDedicatedWindowCloseRequest() {
		t.Fatal("disconnect close action must allow closing window")
	}
	if len(r.ResidentSessions()) != 0 {
		t.Fatalf("expected 0 resident sessions after disconnect, got %+v", r.ResidentSessions())
	}
}

func TestQuitClosesRemoteDesktopWindowInsteadOfParking(t *testing.T) {
	r, h := newTestController(t)
	st, _, _ := r.activatePoolKey(kongproto.HostRecord{ID: "rec-quit", HostID: "host-quit", Label: "Mac Studio"})
	st.open = true
	h.appQuitting = true
	if prevented := r.HandleDedicatedWindowCloseRequest(); prevented {
		t.Fatal("a quitting app must close the remote desktop window, not park the session")
	}
}

func TestResidencyInfiniteReconnectAndWakeup(t *testing.T) {
	r, ah := newAsyncTestController(t)
	ah.syncUI(t, func() { testInfiniteReconnectAndWakeup(t, r) })
}

func testInfiniteReconnectAndWakeup(t *testing.T, r *Controller) {
	st, key, _ := r.activatePoolKey(kongproto.HostRecord{ID: "rec-rec", HostID: "host-rec", Label: "Mac mini"})
	st.open = true
	st.gen = r.allocateGen()
	st.connMeta.sessionKey = key
	st.hostID = "host-rec"
	st.recordID = "rec-rec"
	st.phase = remoteDesktopStreaming
	st.decoder.videoBitmap = makeMockRemoteMacScreen(160, 100)
	st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}

	// Simulate 10 consecutive transient errors: backoff caps at 15s and NEVER gives up.
	var delays []time.Duration
	for i := 1; i <= 10; i++ {
		st.residency.reconnectSeq++ // cancel previous wait goroutine
		r.scheduleSessionReconnect(st, errors.New("dial tcp: connection refused"))
		if !st.residency.reconnecting || st.residency.reconnectAttempt != i {
			t.Fatalf("attempt %d: reconnecting=%v count=%d", i, st.residency.reconnecting, st.residency.reconnectAttempt)
		}
		if st.decoder.videoBitmap == nil {
			t.Fatalf("attempt %d: last decoded bitmap cleared during transient reconnect", i)
		}
		delays = append(delays, rdReconnectBackoff(i))
	}
	if delays[0] != 0 || delays[1] == 0 || delays[6] != 15*time.Second || delays[9] != 15*time.Second {
		t.Fatalf("unexpected backoff progression: %v", delays)
	}

	// Replace wakeCh after loop iterations so earlier wait goroutines cannot race-consume the signal.
	wakeCh := make(chan struct{}, 1)
	st.residency.reconnectWake = wakeCh
	r.NotifyNetworkOrHostReady("other-host")
	select {
	case <-wakeCh:
		t.Fatal("NotifyNetworkOrHostReady should not wake non-matching host")
	default:
	}
	r.NotifyNetworkOrHostReady("host-rec")
	select {
	case <-wakeCh:
	case <-time.After(300 * time.Millisecond):
		t.Fatal("NotifyNetworkOrHostReady did not signal reconnectWake")
	}

	// Terminal error clears reconnecting state immediately.
	r.scheduleSessionReconnect(st, kongproto.RemoteHostAPIError(kongproto.ErrCodeRemoteDisabled, "disabled"))
	if st.residency.reconnecting || st.phase != remoteDesktopRemoteDisabled {
		t.Fatalf("expected terminal error to stop reconnect: reconnecting=%v phase=%v", st.residency.reconnecting, st.phase)
	}
}

func TestMultiHostSessionPoolIsolation(t *testing.T) {
	r, _ := newTestController(t)

	stA, keyA, _ := r.activatePoolKey(kongproto.HostRecord{ID: "rec-a", HostID: "host-a", Label: "Kong-Kong-MacBook A"})
	stA.open = true
	stA.gen = r.allocateGen()
	stA.hostID = "host-a"
	stA.recordID = "rec-a"
	stA.label = "Kong-Kong-MacBook A"
	stA.phase = remoteDesktopStreaming
	stA.sessionID = "sess-a"
	stA.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}

	stB, keyB, _ := r.activatePoolKey(kongproto.HostRecord{ID: "rec-b", HostID: "host-b", Label: "Kong-Mac Studio B"})
	stB.open = true
	stB.gen = r.allocateGen()
	stB.hostID = "host-b"
	stB.recordID = "rec-b"
	stB.label = "Kong-Mac Studio B"
	stB.phase = remoteDesktopStreaming
	stB.sessionID = "sess-b"
	stB.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}

	if !stA.residency.parkedInBackground || r.activeKey != keyB {
		t.Fatalf("expected host A parked in background and host B active: parkedA=%v active=%q", stA.residency.parkedInBackground, r.activeKey)
	}
	list := r.ResidentSessions()
	if len(list) != 2 || list[0].Key != keyA || list[1].Key != keyB || list[0].Active || !list[1].Active {
		t.Fatalf("unexpected ResidentSessions: %+v", list)
	}
	if list[0].Label != "MacBook A" || list[1].Label != "Mac Studio B" {
		t.Fatalf("resident labels must strip kong- prefixes: %+v", list)
	}

	// Switch back to Host A: A becomes active without closing B.
	r.FocusSession(keyA)
	if r.activeKey != keyA || stA.residency.parkedInBackground || !stB.residency.parkedInBackground {
		t.Fatalf("FocusSession(%q) failed: active=%q parkedA=%v parkedB=%v", keyA, r.activeKey, stA.residency.parkedInBackground, stB.residency.parkedInBackground)
	}

	// Disconnect B only -> A remains live.
	r.DisconnectSession(keyB, false)
	list = r.ResidentSessions()
	if len(list) != 1 || list[0].Key != keyA || !stA.open {
		t.Fatalf("expected only Host A remaining after disconnecting B: %+v", list)
	}

	// CloseAll clears remaining sessions.
	r.CloseAll(false)
	if len(r.ResidentSessions()) != 0 {
		t.Fatalf("expected 0 sessions after CloseAll, got %+v", r.ResidentSessions())
	}
}

func TestFloatingPiPAndReconnectingPillRenderSnapshots(t *testing.T) {
	r, h := newTestController(t)
	h.lang = "zh-Hans"
	st, key, _ := r.activatePoolKey(kongproto.HostRecord{ID: "rec-pip", HostID: "host-pip", Label: "Studio M4"})
	st.open = true
	st.gen = r.allocateGen()
	st.connMeta.sessionKey = key
	st.hostID = "host-pip"
	st.recordID = "rec-pip"
	st.label = "Studio M4"
	st.phase = remoteDesktopStreaming
	st.sessionID = "rhs-pip"
	st.codec = kongproto.RemoteHostCodecHEVC
	st.decoder.measuredFPS = 24
	st.decoder.frameW, st.decoder.frameH = 1920, 1080
	st.decoder.videoBitmap = makeMockRemoteMacScreen(640, 360)
	st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}
	st.residency.reconnecting = true
	st.residency.reconnectAttempt = 3
	st.softKB.modifiers = map[string]bool{}

	// 1. Desktop stage with Reconnecting pill + explicit disconnect icon.
	ttDesktop := ui.NewTester(func(c *ui.Context) {
		r.remoteDesktopWindowView(c)
	}, 960, 600)
	ttDesktop.Frame()
	if !ttDesktop.HasText("正在重连（第 3 次）…") || !ttDesktop.HasText("立即重试") || !ttDesktop.HasText("断开连接") {
		t.Fatalf("desktop reconnecting pill missing localized controls; texts=%v", ttDesktop.Texts())
	}
	saveRemoteHostSnapshot(t, ttDesktop, "rd-desktop-reconnecting-pill")

	// 2. Mini monitor: compact bar, and the reconnecting pill clear of it.
	r.enterRDMiniMonitor(st)
	ttPiP := ui.NewTester(func(c *ui.Context) {
		r.remoteDesktopWindowView(c)
	}, 400, 225)
	ttPiP.Frame()
	for _, want := range []string{"Studio M4", h.Msg().RemoteDesktopMiniMonitorExit(), h.Msg().RemoteDesktopDisconnect(), "正在重连（第 3 次）…"} {
		if !ttPiP.HasText(want) {
			t.Fatalf("floating PiP missing %q; texts=%v", want, ttPiP.Texts())
		}
	}
	saveRemoteHostSnapshot(t, ttPiP, "rd-floating-pip-reconnecting")
}

func TestResidencyVisibilityTransitionRequestsKeyframeEvenWhenLimitsMatch(t *testing.T) {
	r, h := newTestController(t)
	h.keepBackgroundFullFPS = true
	cli, stream, streamMsgs := dialMockStreamSession(t)
	svc := &fakeRemoteViewService{surf: fakeRemoteSurface{h: 12}}

	st, _, _ := r.activatePoolKey(kongproto.HostRecord{ID: "rec-vis", HostID: "host-vis", Label: "Mac Studio"})
	st.open = true
	st.gen = r.allocateGen()
	st.hostID = "host-vis"
	st.recordID = "rec-vis"
	st.label = "Mac Studio"
	st.phase = remoteDesktopStreaming
	st.client = cli
	st.stream = stream
	st.sessionID = "rhs-test"
	st.svc = svc
	st.surface = svc.surf
	st.decoder.svcVisible = false
	st.residency.tierApplied = true
	st.residency.appliedTier = rdTierActive
	st.residency.appliedFPS = 0
	st.residency.appliedBps = 0
	st.residency.appliedScale = 0
	st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}
	st.softKB.modifiers = map[string]bool{}

	r.applySessionResidencyTier(st)
	if !st.decoder.svcVisible || !svc.visible {
		t.Fatalf("expected service visibility enabled, state=%v svc=%v", st.decoder.svcVisible, svc.visible)
	}
	_ = waitStreamLimitMsg(t, streamMsgs, "stream.request_keyframe")
}

func TestForegroundFocusCancelsPendingOcclusionTimer(t *testing.T) {
	r, _ := newTestController(t)
	st, key, _ := r.activatePoolKey(kongproto.HostRecord{ID: "rec-occ", HostID: "host-occ", Label: "Mac mini"})
	st.open = true
	st.gen = r.allocateGen()
	st.connMeta.sessionKey = key
	st.hostID = "host-occ"
	st.recordID = "rec-occ"
	st.phase = remoteDesktopStreaming
	st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}

	r.handleRemoteDesktopStateAction(st, st.gen, remoteview.InputAction{Kind: "occlusion", Active: true})
	if !st.appShot.occluded || st.appShot.occlusionGen == 0 {
		t.Fatalf("expected pending occlusion armed, occluded=%v gen=%d", st.appShot.occluded, st.appShot.occlusionGen)
	}
	armedGen := st.appShot.occlusionGen

	r.handleRemoteDesktopWindowFocus()
	if st.appShot.occluded || st.residency.occluded || st.appShot.occlusionGen <= armedGen {
		t.Fatalf("expected focus to clear occlusion and advance occlusionGen (>%d), got occluded=%v/%v gen=%d",
			armedGen, st.appShot.occluded, st.residency.occluded, st.appShot.occlusionGen)
	}

	// Verify embedded tab activation also invalidates pending occlusion.
	st.connMeta.embeddedRPBlockID = "rp-1"
	st.connMeta.embeddedSurfaceID = "surf-1"
	r.handleRemoteDesktopStateAction(st, st.gen, remoteview.InputAction{Kind: "occlusion", Active: true})
	armedGen = st.appShot.occlusionGen
	r.OnEmbeddedTabActivated("rp-1", "surf-1")
	if st.appShot.occluded || st.residency.occluded || st.appShot.occlusionGen <= armedGen {
		t.Fatalf("expected OnEmbeddedTabActivated to clear occlusion and advance gen (>%d), got occluded=%v/%v gen=%d",
			armedGen, st.appShot.occluded, st.residency.occluded, st.appShot.occlusionGen)
	}
}

func TestActiveWatchdogAbortsStalledStreamIntoReconnect(t *testing.T) {
	origTick := rdTelemetryTickPeriod
	origPing := rdActivePingInterval
	origStall := rdActiveStallTimeout
	origResume := rdResumeStallTimeout
	rdTelemetryTickPeriod = 20 * time.Millisecond
	rdActivePingInterval = 40 * time.Millisecond
	rdActiveStallTimeout = 100 * time.Millisecond
	rdResumeStallTimeout = 100 * time.Millisecond
	defer func() {
		rdTelemetryTickPeriod = origTick
		rdActivePingInterval = origPing
		rdActiveStallTimeout = origStall
		rdResumeStallTimeout = origResume
	}()

	r, ah := newAsyncTestController(t)
	cli, stream, streamMsgs := dialMockStreamSession(t)
	defer ah.syncUI(t, func() { r.Close(false) })

	var (
		st             *remoteDesktopState
		gen            uint64
		audioSvcPtr    *atomic.Pointer[remoteview.Service]
		telemetryFlags *atomic.Uint32
	)
	ah.syncUI(t, func() {
		var key string
		st, key, _ = r.activatePoolKey(kongproto.HostRecord{ID: "rec-stall", HostID: "host-stall", Label: "Mac Studio"})
		st.open = true
		st.gen = r.allocateGen()
		gen = st.gen
		st.connMeta.sessionKey = key
		st.hostID = "host-stall"
		st.recordID = "rec-stall"
		st.phase = remoteDesktopStreaming
		st.client = cli
		st.stream = stream
		st.sessionID = "rhs-stall"
		st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}
		st.unlockUI.showDebugHUD = false
		audioSvcPtr = st.ensureAudioSvcPtr()
		telemetryFlags = st.ensureTelemetryFlags()
		st.syncTelemetryFlags()
	})

	go r.remoteDesktopReadLoop(gen, cli, stream, audioSvcPtr, telemetryFlags, false)

	// Verify active heartbeat pings run even with Debug HUD closed.
	_ = waitStreamLimitMsg(t, streamMsgs, "stream.ping")

	// Because the mock server never replies stream.pong, the watchdog must abort
	// the stalled stream and reconnect within < 1s. The first attempt begins at
	// once, so another stream may be there already.
	waitUntilOnAsyncUI(t, ah, func() bool {
		return st.residency.reconnectSeq > 0 && st.stream != stream
	})
}

func TestAcquireControlDoesNotBlockReconnect(t *testing.T) {
	acquiredCalled := make(chan struct{}, 1)
	releaseHandler := make(chan struct{})
	t.Cleanup(func() { close(releaseHandler) })

	srv := httptest.NewServer(&testrpc.Server{
		Features: []string{kongproto.FeatureRemoteHostV1},
		Handle: func(req testrpc.Request) (any, *kongproto.APIError) {
			if req.Method == "remotehost.control.acquire" {
				select {
				case acquiredCalled <- struct{}{}:
				default:
				}
				select {
				case <-releaseHandler:
				case <-req.Ctx.Done():
				}
			}
			return nil, nil
		},
	})
	defer srv.Close()

	addr := strings.TrimPrefix(srv.URL, "http://")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Endpoint:  "ws://" + addr,
		AutoStart: false,
		CustomDial: func(dCtx context.Context) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(dCtx, "tcp", addr)
		},
	})
	if err != nil {
		t.Fatalf("ConnectControl: %v", err)
	}
	defer cli.Close(context.Background())

	r, _ := newTestController(t)
	st := r.remoteDesktopState()
	st.open = true
	st.gen = r.allocateGen()
	st.phase = remoteDesktopStreaming
	st.client = cli
	st.sessionID = "rhs-acq"
	st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}

	r.remoteDesktopAcquireControl()
	select {
	case <-acquiredCalled:
	case <-time.After(time.Second):
		t.Fatal("expected control.acquire RPC")
	}
	if !st.leaseInput.acquiringLease {
		t.Fatal("expected acquiringLease=true during in-flight acquire")
	}
	if st.busy {
		t.Fatal("remoteDesktopAcquireControl must not set st.busy (would block stream reconnect)")
	}
}

func TestAcquireControlDeadlineKeepsStreamLive(t *testing.T) {
	r, h := newTestController(t)
	updateDone := make(chan struct{}, 1)
	r.host = &rdAcquireSyncHost{fakeHost: h, updateDone: updateDone}
	cli, stream, _ := dialMockStreamSessionWithRPC(t, func(req testrpc.Request) (any, *kongproto.APIError) {
		if req.Method == "remotehost.control.acquire" {
			return nil, kongproto.ErrDeadlineExceeded("no reply within the budget")
		}
		return json.RawMessage(`{}`), nil
	})

	st := r.remoteDesktopState()
	st.open = true
	st.gen = r.allocateGen()
	st.phase = remoteDesktopStreaming
	st.client = cli
	st.stream = stream
	st.sessionID = "rhs-acquire-deadline"
	st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}

	r.remoteDesktopAcquireControl()
	select {
	case <-updateDone:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for control acquisition to finish")
	}
	if err := stream.Ping(time.Now().UnixMicro()); err != nil {
		t.Fatalf("control acquisition deadline closed the screen stream: %v", err)
	}
}

type rdAcquireSyncHost struct {
	*fakeHost
	updateDone chan struct{}
}

func (h *rdAcquireSyncHost) PostHubUIUpdate(fn func()) {
	h.fakeHost.PostHubUIUpdate(fn)
	h.updateDone <- struct{}{}
}

func TestRenderEmbeddedSurfacePreservesOSOcclusionAndVisibility(t *testing.T) {
	r, h := newTestController(t)
	svc := &fakeRemoteViewService{surf: fakeRemoteSurface{h: 19}}
	st, _, _ := r.activatePoolKey(kongproto.HostRecord{ID: "rec-emb-occ", HostID: "host-emb-occ", Label: "Mac Studio"})
	st.open = true
	st.gen = r.allocateGen()
	st.hostID = "host-emb-occ"
	st.recordID = "rec-emb-occ"
	st.label = "Mac Studio"
	st.phase = remoteDesktopStreaming
	st.sessionID = "rhs-emb-occ"
	st.svc = svc
	st.surface = svc.surf
	st.decoder.svcVisible = false
	st.connMeta.embeddedRPBlockID = "rp-1"
	st.connMeta.embeddedSurfaceID = "surf-1"
	st.residency.occluded = true
	st.appShot.occluded = true
	st.residency.tier = rdTierBackground
	st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}
	st.softKB.modifiers = map[string]bool{}

	tt := ui.NewTester(func(c *ui.Context) {
		r.RenderEmbeddedSurface(c, EmbeddedSurfaceOpts{
			Palette:      kit.Colors(true),
			Tx:           h.Tx(c),
			RightPanelID: "rp-1",
			SurfaceID:    "surf-1",
			ContentPaneW: 520,
			OnClose:      func() {},
			OnPopOut:     func() {},
		})
	}, 640, 480)
	tt.Frame()

	if !st.residency.occluded || !st.appShot.occluded {
		t.Fatalf("passive RenderEmbeddedSurface cleared OS occlusion: residency=%v appShot=%v",
			st.residency.occluded, st.appShot.occluded)
	}
	if got := r.desiredSessionResidencyTier(st); got != rdTierBackground {
		t.Fatalf("desired tier while occluded = %v, want background", got)
	}
	if err := r.ensureRemoteDesktopVideoService(st); err != nil {
		t.Fatalf("ensureRemoteDesktopVideoService: %v", err)
	}
	if st.decoder.svcVisible || svc.visible {
		t.Fatalf("ensureRemoteDesktopVideoService forced SetVisible(true) while occluded: state=%v svc=%v",
			st.decoder.svcVisible, svc.visible)
	}
}

// The person at the computer ended the privacy screen: the viewer watches, and
// neither the message nor later input takes control back. A click does.
func TestPrivacyEscapeLeavesTheViewerWatching(t *testing.T) {
	r, h := newTestController(t)
	host := &rdAcquireSyncHost{fakeHost: h, updateDone: make(chan struct{}, 32)}
	r.host = host
	var acquires atomic.Int32
	cli, stream, _ := dialMockStreamSessionAnswering(t, func(req testrpc.Request) (any, *kongproto.APIError) {
		if req.Method == "remotehost.control.acquire" {
			acquires.Add(1)
			return map[string]any{"lease_id": "lease-2"}, nil
		}
		return json.RawMessage(`{}`), nil
	}, func(m map[string]any) map[string]any {
		if m["type"] != "stream.ping" && m["type"] != "ping" {
			return nil
		}
		return map[string]any{"type": "control.released", "lease_id": "lease-1", "reason": kongproto.RemoteHostReleasePrivacyEscape}
	})

	st := r.remoteDesktopState()
	st.open = true
	st.gen = r.allocateGen()
	st.phase = remoteDesktopStreaming
	st.client = cli
	st.stream = stream
	st.sessionID = "rhs-escape"
	st.leaseID = "lease-1"
	st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}
	st.status.RemoteDesktopControl = true
	st.status.AccessibilityReady = true
	r.bindRemoteDesktopStreamCallbacks(st.gen, cli, stream)

	go func() {
		for {
			if _, err := stream.ReadFrame(context.Background()); err != nil {
				return
			}
		}
	}()
	if err := stream.Ping(time.Now().UnixMicro()); err != nil {
		t.Fatal(err)
	}
	// One update for the message, one for the status asked after it, and one for
	// the privacy status.
	for range 3 {
		select {
		case <-host.updateDone:
		case <-time.After(5 * time.Second):
			t.Fatal("the viewer did not hear that control ended")
		}
	}
	if st.leaseID != "" || !st.decoder.userViewOnly || st.detail != "privacy_escape" {
		t.Fatalf("lease=%q viewOnly=%v detail=%q", st.leaseID, st.decoder.userViewOnly, st.detail)
	}
	st.clearPassingDetail()
	if st.detail != "privacy_escape" {
		t.Fatal("the next picture cleared the notice")
	}
	if r.remoteDesktopQueuePendingInput(st, []kongproto.RemoteHostInputEvent{{Kind: "mouse_move"}}) || acquires.Load() != 0 {
		t.Fatalf("control was taken back without a click (%d requests)", acquires.Load())
	}

	r.remoteDesktopAcquireControl()
	select {
	case <-host.updateDone:
	case <-time.After(5 * time.Second):
		t.Fatal("Take control had no effect")
	}
	if st.leaseID != "lease-2" || st.decoder.userViewOnly || st.detail != "" {
		t.Fatalf("after Take control: lease=%q viewOnly=%v detail=%q", st.leaseID, st.decoder.userViewOnly, st.detail)
	}
}
