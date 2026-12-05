//go:build !ios && !android

package kongd

import (
	"bufio"
	"context"
	"encoding/json"
	"iter"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/remotertp"
	"net"
	"sync"
	"testing"
	"time"
)

type recordedStreamLimit struct {
	encoderID string
	bps       int
	maxFPS    int
	scale     float64
}

type fakeAdaptBackend struct {
	*fakeRemoteHostBackend
	mu       sync.Mutex
	limits   []recordedStreamLimit
	bitrates []int
	releases int
}

func (b *fakeAdaptBackend) SetStreamLimits(_ context.Context, encoderID string, bps, maxFPS int, scale float64) error {
	b.mu.Lock()
	b.limits = append(b.limits, recordedStreamLimit{
		encoderID: encoderID, bps: bps, maxFPS: maxFPS, scale: scale,
	})
	b.mu.Unlock()
	return nil
}

func (b *fakeAdaptBackend) SetBitrate(_ context.Context, _ string, bps int) error {
	b.mu.Lock()
	b.bitrates = append(b.bitrates, bps)
	b.mu.Unlock()
	return nil
}

func (b *fakeAdaptBackend) ReleaseInput() error {
	b.mu.Lock()
	b.releases++
	b.mu.Unlock()
	return nil
}

func (b *fakeAdaptBackend) lastLimit() (recordedStreamLimit, int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.limits) == 0 {
		return recordedStreamLimit{}, 0
	}
	return b.limits[len(b.limits)-1], len(b.limits)
}

func TestRemoteHostHighPresetLiftedTo4K(t *testing.T) {
	p := remoteHostResolvePreset("high", kongproto.RemoteHostCaptureLive, kongproto.RemoteHostCodecHEVC)
	if p.MaxWidth != 3840 || p.MaxHeight != 3840 || p.FPS != 144 {
		t.Fatalf("unexpected high preset: %+v", p)
	}
}

func TestRemoteHostManagerSetStreamLimitsMultiViewerAndDebounce(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	env.addDevice("dd_1", "MacBook 1", true, false)
	env.addDevice("dd_2", "MacBook 2", true, false)

	adapt := &fakeAdaptBackend{fakeRemoteHostBackend: env.backend}
	env.mgr.env.Backend = adapt

	d1 := env.desktop(env.mgr, "dd_1")
	d2 := env.desktop(env.mgr, "dd_2")
	opts := kongproto.RemoteHostCaptureOptions{
		Preset: "high",
		Mode:   kongproto.RemoteHostCaptureLive,
		Codec:  kongproto.RemoteHostCodecHEVC,
		Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1},
	}
	res1, err := env.mgr.StartCapture(context.Background(), d1, opts)
	if err != nil {
		t.Fatalf("StartCapture 1: %v", err)
	}
	res2, err := env.mgr.StartCapture(context.Background(), d2, opts)
	if err != nil {
		t.Fatalf("StartCapture 2: %v", err)
	}
	v1 := newRemoteHostViewer(env.mgr, res1.SessionID, d1, nil)
	v2 := newRemoteHostViewer(env.mgr, res2.SessionID, d2, nil)
	if err := env.mgr.AttachViewer(v1); err != nil {
		t.Fatalf("AttachViewer 1: %v", err)
	}
	if err := env.mgr.AttachViewer(v2); err != nil {
		t.Fatalf("AttachViewer 2: %v", err)
	}
	defer env.mgr.DetachViewer(v1)
	waitForRemoteHostFrames(t, env, 1)

	// Viewer 1 healthy at 5 Mbps / ladder TargetMaxFPS=60 -> preserves user 144 FPS cap.
	if err := env.mgr.SetStreamLimits(context.Background(), res1.SessionID, remotertp.StreamProtectionDecision{
		VideoBitrateBps: 5_000_000,
		TargetMaxFPS:    60,
		TargetScale:     1.0,
		CongestionState: "normal",
	}); err != nil {
		t.Fatalf("SetStreamLimits v1: %v", err)
	}
	last, count := adapt.lastLimit()
	if count != 1 || last.bps != 5_000_000 || last.maxFPS != 144 || last.scale != 1.0 {
		t.Fatalf("first apply got %+v count=%d", last, count)
	}

	// <8% bitrate delta and <2s elapsed: debounced (no call).
	env.clock.Advance(500 * time.Millisecond)
	if err := env.mgr.SetStreamLimits(context.Background(), res1.SessionID, remotertp.StreamProtectionDecision{
		VideoBitrateBps: 4_800_000,
		TargetMaxFPS:    45,
		TargetScale:     1.0,
		CongestionState: "normal",
	}); err != nil {
		t.Fatalf("SetStreamLimits debounced: %v", err)
	}
	if _, newCount := adapt.lastLimit(); newCount != 1 {
		t.Fatalf("expected debounced no-op, got count=%d", newCount)
	}

	// Advance past 2s and congest viewer 2: conservative minimum wins across viewers.
	env.clock.Advance(2 * time.Second)
	if err := env.mgr.SetStreamLimits(context.Background(), res2.SessionID, remotertp.StreamProtectionDecision{
		VideoBitrateBps: 700_000,
		TargetMaxFPS:    12,
		TargetScale:     0.55,
		CongestionState: "congested",
	}); err != nil {
		t.Fatalf("SetStreamLimits v2: %v", err)
	}
	last, count = adapt.lastLimit()
	if count != 2 || last.bps != 700_000 || last.maxFPS != 12 || last.scale != 0.55 {
		t.Fatalf("expected multi-viewer minimum (700k, 12fps, 0.55), got %+v count=%d", last, count)
	}

	// Detach congested viewer 2 -> limits recover asynchronously to viewer 1's healthy cap.
	env.mgr.DetachViewer(v2)
	deadline := time.Now().Add(2 * time.Second)
	for {
		cur, _ := adapt.lastLimit()
		if cur.bps == 5_000_000 && cur.maxFPS == 144 && cur.scale == 1.0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected limits restored after slow viewer detach, got %+v", cur)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// waitForRemoteHostFrames blocks until the fake backend's capture pipelines have
// each delivered a frame through runCapture, so later limit calls are not
// racing against the first-frame limit replay.
func waitForRemoteHostFrames(t *testing.T, env *remoteHostTestEnv, want int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for env.backend.framesYielded() < want {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %d processed frames, got %d", want, env.backend.framesYielded())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// gatedLimitBackend models a host encoder that does not exist until the
// capture pipeline is pulled: SetStreamLimits before that moment is dropped.
type gatedLimitBackend struct {
	*fakeRemoteHostBackend
	release chan struct{}
	mu      sync.Mutex
	ready   bool
	applied []recordedStreamLimit
	dropped int
}

func (b *gatedLimitBackend) Capture(ctx context.Context, key string, opts kongproto.RemoteHostCaptureOptions) iter.Seq2[kongproto.RemoteHostFrame, error] {
	return func(yield func(kongproto.RemoteHostFrame, error) bool) {
		select {
		case <-b.release:
		case <-ctx.Done():
			return
		}
		b.mu.Lock()
		b.ready = true
		b.mu.Unlock()
		b.fakeRemoteHostBackend.Capture(ctx, key, opts)(yield)
	}
}

func (b *gatedLimitBackend) SetStreamLimits(_ context.Context, encoderID string, bps, maxFPS int, scale float64) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.ready {
		b.dropped++
		return nil
	}
	b.applied = append(b.applied, recordedStreamLimit{encoderID: encoderID, bps: bps, maxFPS: maxFPS, scale: scale})
	return nil
}

func TestRemoteHostLimitsRecordedBeforeEncoderStartReachFirstFrame(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	env.addDevice("dd_1", "MacBook 1", true, false)
	gated := &gatedLimitBackend{fakeRemoteHostBackend: env.backend, release: make(chan struct{})}
	env.mgr.env.Backend = gated

	d1 := env.desktop(env.mgr, "dd_1")
	res, err := env.mgr.StartCapture(context.Background(), d1, kongproto.RemoteHostCaptureOptions{
		Preset: "standard",
		Mode:   kongproto.RemoteHostCaptureLive,
		Codec:  kongproto.RemoteHostCodecH264,
		FPS:    60,
		Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1},
	})
	if err != nil {
		t.Fatalf("StartCapture: %v", err)
	}
	v := newRemoteHostViewer(env.mgr, res.SessionID, d1, nil)
	if err := env.mgr.AttachViewer(v); err != nil {
		t.Fatalf("AttachViewer: %v", err)
	}
	defer env.mgr.DetachViewer(v)

	// The encoder is gated, so this call is recorded by the manager but the
	// host never sees it. The first frame must replay it.
	dec := remotertp.StreamProtectionDecision{
		VideoBitrateBps: 2_000_000,
		TargetMaxFPS:    45,
		TargetScale:     0.75,
		CongestionState: "normal",
	}
	if err := env.mgr.SetStreamLimits(context.Background(), res.SessionID, dec); err != nil {
		t.Fatalf("SetStreamLimits: %v", err)
	}
	gated.mu.Lock()
	dropped, applied := gated.dropped, len(gated.applied)
	gated.mu.Unlock()
	if dropped != 1 || applied != 0 {
		t.Fatalf("expected gated call to be dropped, got dropped=%d applied=%d", dropped, applied)
	}

	close(gated.release)
	deadline := time.Now().Add(2 * time.Second)
	for {
		gated.mu.Lock()
		applied = len(gated.applied)
		got := recordedStreamLimit{}
		if applied > 0 {
			got = gated.applied[applied-1]
		}
		gated.mu.Unlock()
		if applied > 0 {
			if got.bps != 2_000_000 || got.maxFPS != 45 || got.scale != 0.75 {
				t.Fatalf("replayed limits = %+v, want 2000000/45/0.75", got)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("expected first frame to replay recorded limits to the encoder")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestRemoteHostViewerTelemetryPiggybackOnlyWhenRequested(t *testing.T) {
	cConn, sConn := net.Pipe()

	cWS := kongrpc.NewWSConn(cConn, bufio.NewReader(cConn), true, kongproto.RemoteHostProtocol, false, 1<<20, kongproto.Principal{})
	sWS := kongrpc.NewWSConn(sConn, bufio.NewReader(sConn), false, kongproto.RemoteHostProtocol, false, 1<<20, kongproto.Principal{})

	env := newRemoteHostTestEnv(t, true)
	v := newRemoteHostViewer(env.mgr, "sess-tel", env.desktop(env.mgr, "dd_t"), sWS)
	defer v.Close("test")
	defer cConn.Close()
	defer sConn.Close()
	v.setLastDecision(remotertp.StreamProtectionDecision{
		VideoBitrateBps: 2_400_000,
		TargetMaxFPS:    45,
		TargetScale:     0.75,
		CongestionState: "random_loss",
	})
	v.SendFrame(kongproto.RemoteHostFrame{
		Codec: kongproto.RemoteHostCodecH264,
		Timing: kongproto.RemoteHostPipelineTiming{
			CaptureDelayUs: 1350,
			EncodeDelayUs:  2800,
		},
	})
	go v.readLoop()

	// HUD off: stream.pong must NOT include telemetry key.
	pingNoTel, _ := json.Marshal(map[string]any{"type": "stream.ping", "session_id": "sess-tel", "t": 1111})
	if err := cWS.WriteText(pingNoTel); err != nil {
		t.Fatalf("write ping without telemetry: %v", err)
	}
	_, raw, err := cWS.ReadMessage()
	if err != nil {
		t.Fatalf("read pong without telemetry: %v", err)
	}
	var pongMap map[string]any
	if err := json.Unmarshal(raw, &pongMap); err != nil {
		t.Fatalf("unmarshal pong: %v", err)
	}
	if _, hasTel := pongMap["telemetry"]; hasTel {
		t.Fatalf("expected no telemetry field when HUD ping disabled, got %s", string(raw))
	}

	// HUD on: stream.pong carries telemetry object.
	pingTel, _ := json.Marshal(map[string]any{"type": "stream.ping", "session_id": "sess-tel", "t": 2222, "telemetry": true})
	if err := cWS.WriteText(pingTel); err != nil {
		t.Fatalf("write ping with telemetry: %v", err)
	}
	_, raw, err = cWS.ReadMessage()
	if err != nil {
		t.Fatalf("read pong with telemetry: %v", err)
	}
	var pongEnv struct {
		T         int64                                `json:"t"`
		Telemetry *kongproto.RemoteHostStreamTelemetry `json:"telemetry"`
	}
	if err := json.Unmarshal(raw, &pongEnv); err != nil {
		t.Fatalf("unmarshal pong with telemetry: %v", err)
	}
	if pongEnv.Telemetry == nil || pongEnv.Telemetry.CaptureDelayUs != 1350 || pongEnv.Telemetry.EncodeDelayUs != 2800 ||
		pongEnv.Telemetry.TargetBitrateBps != 2_400_000 || pongEnv.Telemetry.TargetFPS != 45 || pongEnv.Telemetry.CongestionState != "random_loss" {
		t.Fatalf("unexpected piggybacked telemetry: %+v", pongEnv.Telemetry)
	}
}

func TestRemoteHostManagerStopWithEmptyLeaseCallsReleaseInput(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	env.addDevice("dd_ctrl", "Controller", true, true)
	adapt := &fakeAdaptBackend{fakeRemoteHostBackend: env.backend}
	env.mgr.env.Backend = adapt

	subj := env.desktop(env.mgr, "dd_ctrl")
	res, err := env.mgr.StartCapture(context.Background(), subj, kongproto.RemoteHostCaptureOptions{
		Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1},
	})
	if err != nil {
		t.Fatalf("StartCapture: %v", err)
	}
	viewer := newRemoteHostViewer(env.mgr, res.SessionID, subj, nil)
	if err := env.mgr.AttachViewer(viewer); err != nil {
		t.Fatalf("AttachViewer: %v", err)
	}
	if _, _, err := env.mgr.ControlAcquire(context.Background(), subj, res.SessionID); err != nil {
		t.Fatalf("ControlAcquire: %v", err)
	}

	// Even with empty Go pressedKeys tracking, StopCapture ensures native ReleaseInput fires.
	if err := env.mgr.StopCapture(subj, res.SessionID); err != nil {
		t.Fatalf("StopCapture: %v", err)
	}
	adapt.mu.Lock()
	rel := adapt.releases
	adapt.mu.Unlock()
	if rel != 1 {
		t.Fatalf("ReleaseInput count = %d, want 1", rel)
	}
}

func TestRemoteHostViewerPreferenceLimitsHotSwitch(t *testing.T) {
	cConn, sConn := net.Pipe()
	defer cConn.Close()
	defer sConn.Close()

	cWS := kongrpc.NewWSConn(cConn, bufio.NewReader(cConn), true, kongproto.RemoteHostProtocol, false, 1<<20, kongproto.Principal{})
	sWS := kongrpc.NewWSConn(sConn, bufio.NewReader(sConn), false, kongproto.RemoteHostProtocol, false, 1<<20, kongproto.Principal{})

	env := newRemoteHostTestEnv(t, true)
	env.addDevice("dd_pref", "MacBook Pro", true, false)
	adapt := &fakeAdaptBackend{fakeRemoteHostBackend: env.backend}
	env.mgr.env.Backend = adapt

	subj := env.desktop(env.mgr, "dd_pref")
	res, err := env.mgr.StartCapture(context.Background(), subj, kongproto.RemoteHostCaptureOptions{
		Preset: "high",
		Mode:   kongproto.RemoteHostCaptureLive,
		Codec:  kongproto.RemoteHostCodecHEVC,
		Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1},
	})
	if err != nil {
		t.Fatalf("StartCapture: %v", err)
	}
	v := newRemoteHostViewer(env.mgr, res.SessionID, subj, sWS)
	if err := env.mgr.AttachViewer(v); err != nil {
		t.Fatalf("AttachViewer: %v", err)
	}
	defer env.mgr.DetachViewer(v)
	go v.readLoop()

	// Send stream.limits WebSocket message for background tier -> immediate apply without 2s debounce.
	msg, _ := json.Marshal(map[string]any{
		"type":            "stream.limits",
		"session_id":      res.SessionID,
		"max_fps":         5,
		"max_bitrate_bps": 1_200_000,
		"scale":           0.5,
	})
	if err := cWS.WriteText(msg); err != nil {
		t.Fatalf("write stream.limits: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		last, cnt := adapt.lastLimit()
		if cnt >= 1 && last.maxFPS == 5 && last.bps == 1_200_000 && last.scale == 0.5 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for background limits, got %+v count=%d", last, cnt)
		}
		time.Sleep(10 * time.Millisecond)
	}

	// GCC reporting healthy 60fps/5Mbps must not override viewer background 5fps/0.5x cap.
	env.clock.Advance(3 * time.Second)
	if err := env.mgr.SetStreamLimits(context.Background(), res.SessionID, remotertp.StreamProtectionDecision{
		VideoBitrateBps: 5_000_000,
		TargetMaxFPS:    60,
		TargetScale:     1.0,
		CongestionState: "normal",
	}); err != nil {
		t.Fatalf("SetStreamLimits: %v", err)
	}
	last, _ := adapt.lastLimit()
	if last.maxFPS != 5 || last.bps != 1_200_000 || last.scale != 0.5 {
		t.Fatalf("expected background cap preserved under healthy GCC, got %+v", last)
	}

	// Clear viewer preference limits -> immediately restores 144fps / 1.0x / 5Mbps immediately (<2s).
	if err := env.mgr.SetViewerPreferenceLimits(context.Background(), res.SessionID, 0, 0, 0); err != nil {
		t.Fatalf("clear viewer preference limits: %v", err)
	}
	last, _ = adapt.lastLimit()
	if last.maxFPS != 144 || last.bps != 5_000_000 || last.scale != 1.0 {
		t.Fatalf("expected active limits restored immediately, got %+v", last)
	}
}

type blockingInputBackend struct {
	*fakeAdaptBackend
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (b *blockingInputBackend) SendInput(ctx context.Context, events []kongproto.RemoteHostInputEvent) error {
	b.once.Do(func() { close(b.entered) })
	select {
	case <-b.release:
	case <-ctx.Done():
		return ctx.Err()
	}
	return b.fakeAdaptBackend.SendInput(ctx, events)
}

func TestRemoteHostViewerPreferenceLimitsClearUsesPresetBitrate(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	env.addDevice("dd_clear_preset", "MacBook Pro", true, false)
	adapt := &fakeAdaptBackend{fakeRemoteHostBackend: env.backend}
	env.mgr.env.Backend = adapt

	subj := env.desktop(env.mgr, "dd_clear_preset")
	res, err := env.mgr.StartCapture(context.Background(), subj, kongproto.RemoteHostCaptureOptions{
		Preset: "high",
		Mode:   kongproto.RemoteHostCaptureLive,
		Codec:  kongproto.RemoteHostCodecHEVC,
		Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1},
	})
	if err != nil {
		t.Fatalf("StartCapture: %v", err)
	}
	v := newRemoteHostViewer(env.mgr, res.SessionID, subj, nil)
	if err := env.mgr.AttachViewer(v); err != nil {
		t.Fatalf("AttachViewer: %v", err)
	}
	defer env.mgr.DetachViewer(v)

	if err := env.mgr.SetViewerPreferenceLimits(context.Background(), res.SessionID, 5, 1_200_000, 0.5); err != nil {
		t.Fatalf("set background preference limits: %v", err)
	}
	// Clear background caps without any prior GCC SetBitrate sample: must recover to
	// preset/WAN-safe bitrate (<=18 Mbps for >60fps high SDR), never 60 Mbps max.
	if err := env.mgr.SetViewerPreferenceLimits(context.Background(), res.SessionID, 0, 0, 0); err != nil {
		t.Fatalf("clear viewer preference limits: %v", err)
	}
	last, _ := adapt.lastLimit()
	if last.bps >= remotertp.RemoteHostBitrateMaxBps || last.bps != 18_000_000 {
		t.Fatalf("expected preset initial recovery bitrate 18000000 (< max %d), got %+v", remotertp.RemoteHostBitrateMaxBps, last)
	}

	// When viewer initial decision is seeded (e.g. 8 Mbps WAN floor), clearing must honor it.
	v.setLastDecision(remotertp.StreamProtectionDecision{VideoBitrateBps: 8_000_000})
	if err := env.mgr.SetViewerPreferenceLimits(context.Background(), res.SessionID, 5, 1_200_000, 0.5); err != nil {
		t.Fatalf("set background preference limits again: %v", err)
	}
	if err := env.mgr.SetViewerPreferenceLimits(context.Background(), res.SessionID, 0, 0, 0); err != nil {
		t.Fatalf("clear viewer preference limits second time: %v", err)
	}
	last, _ = adapt.lastLimit()
	if last.bps != 8_000_000 {
		t.Fatalf("expected seeded viewer bitrate 8000000 on clear, got %+v", last)
	}
}

func TestRemoteHostReadLoopPingNotBlockedBySlowInput(t *testing.T) {
	cConn, sConn := net.Pipe()
	defer cConn.Close()
	defer sConn.Close()

	cWS := kongrpc.NewWSConn(cConn, bufio.NewReader(cConn), true, kongproto.RemoteHostProtocol, false, 1<<20, kongproto.Principal{})
	sWS := kongrpc.NewWSConn(sConn, bufio.NewReader(sConn), false, kongproto.RemoteHostProtocol, false, 1<<20, kongproto.Principal{})

	env := newRemoteHostTestEnv(t, true)
	env.addDevice("dd_slow_in", "MacBook Pro", true, true)
	blocking := &blockingInputBackend{
		fakeAdaptBackend: &fakeAdaptBackend{fakeRemoteHostBackend: env.backend},
		entered:          make(chan struct{}),
		release:          make(chan struct{}),
	}
	env.mgr.env.Backend = blocking

	subj := env.desktop(env.mgr, "dd_slow_in")
	res, err := env.mgr.StartCapture(context.Background(), subj, kongproto.RemoteHostCaptureOptions{
		Preset: "high",
		Mode:   kongproto.RemoteHostCaptureLive,
		Codec:  kongproto.RemoteHostCodecHEVC,
		Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1},
	})
	if err != nil {
		t.Fatalf("StartCapture: %v", err)
	}
	v := newRemoteHostViewer(env.mgr, res.SessionID, subj, sWS)
	if err := env.mgr.AttachViewer(v); err != nil {
		t.Fatalf("AttachViewer: %v", err)
	}
	defer env.mgr.DetachViewer(v)
	leaseID, _, err := env.mgr.ControlAcquire(context.Background(), subj, res.SessionID)
	if err != nil {
		t.Fatalf("ControlAcquire: %v", err)
	}
	go v.readLoop()

	inputMsg, _ := json.Marshal(map[string]any{
		"type":       "input",
		"session_id": res.SessionID,
		"lease_id":   leaseID,
		"events":     []kongproto.RemoteHostInputEvent{{Kind: "text", Text: "a"}},
	})
	if err := cWS.WriteText(inputMsg); err != nil {
		t.Fatalf("write input: %v", err)
	}
	select {
	case <-blocking.entered:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for SendInput to start")
	}

	pingMsg, _ := json.Marshal(map[string]any{
		"type":       "stream.ping",
		"session_id": res.SessionID,
		"t":          4242,
	})
	if err := cWS.WriteText(pingMsg); err != nil {
		t.Fatalf("write ping while input blocked: %v", err)
	}
	_ = cWS.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	op, raw, err := cWS.ReadMessage()
	_ = cWS.SetReadDeadline(time.Time{})
	close(blocking.release)
	if err != nil {
		t.Fatalf("expected stream.pong while SendInput blocked, got err=%v", err)
	}
	if op != kongrpc.WsOpText {
		t.Fatalf("unexpected opcode %v", op)
	}
	var pong map[string]any
	if err := json.Unmarshal(raw, &pong); err != nil || pong["type"] != "stream.pong" || pong["t"] != float64(4242) {
		t.Fatalf("unexpected pong while input blocked: %s", string(raw))
	}
}
