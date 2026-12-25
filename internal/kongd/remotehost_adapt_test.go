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

type fakeAdaptBackend struct {
	*fakeRemoteHostBackend
	mu       sync.Mutex
	limits   []kongproto.RemoteHostStreamLimits
	holds    []time.Duration
	releases int
}

func (b *fakeAdaptBackend) SetStreamLimits(_ context.Context, _ string, limits kongproto.RemoteHostStreamLimits) error {
	b.mu.Lock()
	b.limits = append(b.limits, limits)
	b.mu.Unlock()
	return nil
}

func (b *fakeAdaptBackend) HoldEncoder(_ context.Context, _ string, d time.Duration) error {
	b.mu.Lock()
	b.holds = append(b.holds, d)
	b.mu.Unlock()
	return nil
}

func (b *fakeAdaptBackend) ReleaseInput() error {
	b.mu.Lock()
	b.releases++
	b.mu.Unlock()
	return nil
}

func (b *fakeAdaptBackend) lastLimit() (kongproto.RemoteHostStreamLimits, int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.limits) == 0 {
		return kongproto.RemoteHostStreamLimits{}, 0
	}
	return b.limits[len(b.limits)-1], len(b.limits)
}

func TestRemoteHostHighPresetLiftedTo4K(t *testing.T) {
	p := remoteHostResolvePreset("high", kongproto.RemoteHostCaptureLive, kongproto.RemoteHostCodecHEVC)
	if p.MaxWidth != 3840 || p.MaxHeight != 3840 || p.FPS != 144 {
		t.Fatalf("unexpected high preset: %+v", p)
	}
}

// startRemoteHostViewers attaches one viewer per device to one shared encoder.
func startRemoteHostViewers(t *testing.T, env *remoteHostTestEnv, devices ...string) []*remoteHostViewer {
	t.Helper()
	viewers := make([]*remoteHostViewer, 0, len(devices))
	for _, device := range devices {
		subj := env.desktop(env.mgr, device)
		res, err := env.mgr.StartCapture(context.Background(), subj, kongproto.RemoteHostCaptureOptions{
			Preset: "high",
			Mode:   kongproto.RemoteHostCaptureLive,
			Codec:  kongproto.RemoteHostCodecHEVC,
			Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1},
		})
		if err != nil {
			t.Fatalf("StartCapture for %s: %v", device, err)
		}
		v := newRemoteHostViewer(env.mgr, res.SessionID, subj, nil)
		if err := env.mgr.AttachViewer(v); err != nil {
			t.Fatalf("AttachViewer for %s: %v", device, err)
		}
		t.Cleanup(func() { env.mgr.DetachViewer(v) })
		viewers = append(viewers, v)
	}
	waitForRemoteHostFrames(t, env, 1)
	return viewers
}

func TestRemoteHostManagerLimitsFollowSlowestViewer(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	adapt := &fakeAdaptBackend{fakeRemoteHostBackend: env.backend}
	env.mgr.env.Backend = adapt
	viewers := startRemoteHostViewers(t, env, "dd_1", "dd_2")

	set := func(v *remoteHostViewer, bps, fps int, scale float64) {
		t.Helper()
		if err := env.mgr.SetStreamLimits(context.Background(), v.sessionID, remotertp.StreamLimits{
			BitrateBps: bps, MaxFPS: fps, Scale: scale, State: "normal",
		}); err != nil {
			t.Fatalf("SetStreamLimits: %v", err)
		}
	}
	// What a road is good for stays apart from what the viewers want, since not
	// every encoder needs it.
	expect := func(what string, calls, bps, fps int, scale float64) {
		t.Helper()
		last, count := adapt.lastLimit()
		want := kongproto.RemoteHostStreamLimits{BitrateBps: bps, MaxFPS: 144, Scale: 1, RoadFPS: fps, RoadScale: scale}
		if count != calls || last != want {
			t.Fatalf("%s: got %+v after %d calls, want %+v after %d", what, last, count, want, calls)
		}
	}

	set(viewers[0], 5_000_000, 144, 1)
	expect("one viewer", 1, 5_000_000, 144, 1)
	// The sender decides what is worth telling, so a small change goes on too.
	set(viewers[0], 4_800_000, 45, 1)
	expect("small change", 2, 4_800_000, 45, 1)
	set(viewers[1], 700_000, 12, 0.55)
	expect("slow second viewer", 3, 700_000, 12, 0.55)
	// More room on the fast road changes nothing while the other is slower.
	set(viewers[0], 9_000_000, 144, 1)
	expect("fast viewer gets faster", 3, 700_000, 12, 0.55)

	env.mgr.DetachViewer(viewers[1])
	waitUntil(t, "limits of the viewer that stays", func() bool {
		last, _ := adapt.lastLimit()
		return last.BitrateBps == 9_000_000 && last.RoadFPS == 144 && last.RoadScale == 1
	})
}

func TestRemoteHostManagerHoldsEncoderForEveryViewer(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	adapt := &fakeAdaptBackend{fakeRemoteHostBackend: env.backend}
	env.mgr.env.Backend = adapt
	viewers := startRemoteHostViewers(t, env, "dd_1", "dd_2")

	hold := func(v *remoteHostViewer, d time.Duration) time.Duration {
		t.Helper()
		env.mgr.HoldEncoder(context.Background(), v.sessionID, d)
		adapt.mu.Lock()
		defer adapt.mu.Unlock()
		if len(adapt.holds) == 0 {
			t.Fatal("the encoder heard of no hold")
		}
		return adapt.holds[len(adapt.holds)-1]
	}
	if got := hold(viewers[0], 80*time.Millisecond); got != 80*time.Millisecond {
		t.Fatalf("first hold = %v, want 80ms", got)
	}
	if got := hold(viewers[1], 20*time.Millisecond); got < 50*time.Millisecond || got > 80*time.Millisecond {
		t.Fatalf("a shorter hold of a second viewer gave %v, want what is left of 80ms", got)
	}
	if got := hold(viewers[0], 0); got <= 0 || got > 20*time.Millisecond {
		t.Fatalf("first viewer ready: hold = %v, want what is left of the other's 20ms", got)
	}
	hold(viewers[1], 90*time.Millisecond)
	env.mgr.DetachViewer(viewers[1])
	if got := hold(viewers[0], 0); got != 0 {
		t.Fatalf("a viewer that left still holds the encoder for %v", got)
	}
}

// waitUntil waits up to two seconds for cond.
func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(2 * time.Second); !cond(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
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

// gatedLimitBackend is a host whose encoder takes until release to be made. It
// does not know the encoder before, and forgets what it is told of it.
type gatedLimitBackend struct {
	*fakeRemoteHostBackend
	asked   chan kongproto.RemoteHostStreamLimits // what an encoder starts with
	release chan struct{}
	mu      sync.Mutex
	ready   bool
	applied []kongproto.RemoteHostStreamLimits
	dropped int
}

func newGatedLimitBackend(env *remoteHostTestEnv) *gatedLimitBackend {
	b := &gatedLimitBackend{
		fakeRemoteHostBackend: env.backend,
		asked:                 make(chan kongproto.RemoteHostStreamLimits, 1),
		release:               make(chan struct{}),
	}
	env.mgr.env.Backend = b
	return b
}

func (b *gatedLimitBackend) Capture(ctx context.Context, key string, opts kongproto.RemoteHostCaptureOptions, limits kongproto.RemoteHostStreamLimits) iter.Seq2[kongproto.RemoteHostFrame, error] {
	return func(yield func(kongproto.RemoteHostFrame, error) bool) {
		b.asked <- limits
		select {
		case <-b.release:
		case <-ctx.Done():
			return
		}
		b.mu.Lock()
		b.ready = true
		b.mu.Unlock()
		b.fakeRemoteHostBackend.Capture(ctx, key, opts, limits)(yield)
	}
}

func (b *gatedLimitBackend) SetStreamLimits(_ context.Context, _ string, limits kongproto.RemoteHostStreamLimits) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.ready {
		b.dropped++
		return nil
	}
	b.applied = append(b.applied, limits)
	return nil
}

// startsWith returns what the encoder was asked to start with.
func (b *gatedLimitBackend) startsWith(t *testing.T) kongproto.RemoteHostStreamLimits {
	t.Helper()
	select {
	case limits := <-b.asked:
		return limits
	case <-time.After(2 * time.Second):
		t.Fatal("no encoder was started")
		return kongproto.RemoteHostStreamLimits{}
	}
}

func startHighDisplay(t *testing.T, env *remoteHostTestEnv, device string, hub remotertp.DatagramHub) *remoteHostViewer {
	t.Helper()
	subj := env.desktop(env.mgr, device)
	res, err := env.mgr.StartCapture(context.Background(), subj, kongproto.RemoteHostCaptureOptions{
		Preset: "high",
		Mode:   kongproto.RemoteHostCaptureLive,
		Codec:  kongproto.RemoteHostCodecHEVC,
		FPS:    60,
		Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1},
	})
	if err != nil {
		t.Fatalf("StartCapture: %v", err)
	}
	v := newRemoteHostViewer(env.mgr, res.SessionID, subj, nil)
	if hub != nil {
		sender, err := remotertp.NewRemoteHostRTPSender(remotertp.RemoteHostRTPSenderConfig{Hub: hub, FPS: 60})
		if err != nil {
			t.Fatalf("NewRemoteHostRTPSender: %v", err)
		}
		t.Cleanup(sender.Close)
		v.rtp = sender
	}
	if err := env.mgr.AttachViewer(v); err != nil {
		t.Fatalf("AttachViewer: %v", err)
	}
	t.Cleanup(func() { env.mgr.DetachViewer(v) })
	return v
}

// The first picture is the largest one of a stream, so it has to know the road.
func TestRemoteHostEncoderStartsWithWhatTheRoadCarries(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	gated := newGatedLimitBackend(env)
	v := startHighDisplay(t, env, "dd_1", slowRoadHub{})
	road := v.rtp.Limits()
	want := kongproto.RemoteHostStreamLimits{BitrateBps: road.BitrateBps, MaxFPS: 60, Scale: 1, RoadFPS: road.MaxFPS, RoadScale: road.Scale}
	if got := gated.startsWith(t); got != want || got.BitrateBps >= 12_000_000 {
		t.Fatalf("the encoder starts with %+v, want %+v", got, want)
	}
}

func TestRemoteHostLimitsReachAnEncoderThatIsBeingMade(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	gated := newGatedLimitBackend(env)
	v := startHighDisplay(t, env, "dd_1", nil)
	if got, want := gated.startsWith(t), (kongproto.RemoteHostStreamLimits{MaxFPS: 60, Scale: 1}); got != want {
		t.Fatalf("without a road the encoder starts with %+v, want %+v", got, want)
	}
	limits := remotertp.StreamLimits{BitrateBps: 2_000_000, MaxFPS: 45, Scale: 0.75, State: "normal"}
	if err := env.mgr.SetStreamLimits(context.Background(), v.sessionID, limits); err != nil {
		t.Fatalf("SetStreamLimits: %v", err)
	}
	gated.mu.Lock()
	dropped := gated.dropped
	gated.mu.Unlock()
	if dropped != 1 {
		t.Fatalf("the host heard %d changes before it had the encoder, want 1", dropped)
	}
	close(gated.release)
	waitUntil(t, "the limits after the first picture", func() bool {
		gated.mu.Lock()
		defer gated.mu.Unlock()
		want := kongproto.RemoteHostStreamLimits{BitrateBps: 2_000_000, MaxFPS: 60, Scale: 1, RoadFPS: 45, RoadScale: 0.75}
		return len(gated.applied) == 1 && gated.applied[0] == want
	})
}

func TestRemoteHostViewerThatJoinsBringsItsRoad(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	adapt := &fakeAdaptBackend{fakeRemoteHostBackend: env.backend}
	env.mgr.env.Backend = adapt
	startHighDisplay(t, env, "dd_1", nil)
	waitForRemoteHostFrames(t, env, 1)
	slow := startHighDisplay(t, env, "dd_2", slowRoadHub{})
	waitUntil(t, "the road of the second viewer", func() bool {
		last, _ := adapt.lastLimit()
		return last.BitrateBps == slow.rtp.Limits().BitrateBps
	})
}

// A window that is hidden on one computer asks for little. Whoever looks at the
// same screen on another one still gets all of it.
func TestRemoteHostHiddenViewerTakesNothingFromAnother(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	adapt := &fakeAdaptBackend{fakeRemoteHostBackend: env.backend}
	env.mgr.env.Backend = adapt
	viewers := startRemoteHostViewers(t, env, "dd_1", "dd_2")
	wish := func(v *remoteHostViewer, fps, bps int, scale float64) kongproto.RemoteHostStreamLimits {
		t.Helper()
		if err := env.mgr.SetViewerPreferenceLimits(context.Background(), v.sessionID, fps, bps, scale); err != nil {
			t.Fatalf("SetViewerPreferenceLimits: %v", err)
		}
		return env.mgr.EffectiveLimits(v.sessionID)
	}
	all := wish(viewers[0], 0, 0, 0)
	if got := wish(viewers[0], 5, 1_200_000, 0.5); got != all {
		t.Fatalf("with one of two viewers hidden the encoder has %+v, want %+v", got, all)
	}
	want := kongproto.RemoteHostStreamLimits{BitrateBps: 4_000_000, MaxFPS: 24, Scale: 0.75}
	if got := wish(viewers[1], 24, 4_000_000, 0.75); got != want {
		t.Fatalf("with two small viewers the encoder has %+v, want %+v", got, want)
	}
	// The one that needs more leaves.
	env.mgr.DetachViewer(viewers[1])
	waitUntil(t, "the wish of the viewer that stays", func() bool {
		last, _ := adapt.lastLimit()
		return last == kongproto.RemoteHostStreamLimits{BitrateBps: 1_200_000, MaxFPS: 5, Scale: 0.5}
	})
}

// slowRoadHub is a link over a relay that takes everything.
type slowRoadHub struct{}

func (slowRoadHub) Register(uint32, func(byte, []byte)) func() { return func() {} }
func (slowRoadHub) Send(uint32, byte, []byte) error            { return nil }
func (slowRoadHub) MaxPayloadSize() int                        { return 1150 }
func (slowRoadHub) DatagramLink() (kongproto.LinkReading, bool) {
	return kongproto.LinkReading{RTT: 90 * time.Millisecond, Relay: true}, true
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
	sender, err := remotertp.NewRemoteHostRTPSender(remotertp.RemoteHostRTPSenderConfig{
		Hub: slowRoadHub{},
		FPS: 60,
	})
	if err != nil {
		t.Fatalf("NewRemoteHostRTPSender: %v", err)
	}
	v.rtp = sender
	v.SendFrame(kongproto.RemoteHostFrame{
		Codec: kongproto.RemoteHostCodecH264,
		Timing: kongproto.RemoteHostPipelineTiming{
			CaptureDelayUs: 1350,
			EncodeDelayUs:  2800,
		},
		Data: []byte{0, 0, 0, 1, 0x41, 0x9a, 0x01},
	})
	if err := sender.SendFrame(<-v.q); err != nil {
		t.Fatalf("SendFrame: %v", err)
	}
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
		pongEnv.Telemetry.TargetBitrateBps != 2_500_000 || pongEnv.Telemetry.TargetFPS != 45 || pongEnv.Telemetry.CongestionState != "normal" {
		t.Fatalf("unexpected piggybacked telemetry: %+v", pongEnv.Telemetry)
	}
}

func TestRemoteHostManagerStopWithEmptyLeaseCallsReleaseInput(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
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
	waitForRemoteHostFrames(t, env, 1)
	go v.readLoop()

	// A viewer in the background asks for less.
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
		if cnt >= 1 && last.MaxFPS == 5 && last.BitrateBps == 1_200_000 && last.Scale == 0.5 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for background limits, got %+v count=%d", last, cnt)
		}
		time.Sleep(10 * time.Millisecond)
	}

	// A road with room for more does not lift what the viewer asked for.
	if err := env.mgr.SetStreamLimits(context.Background(), res.SessionID, remotertp.StreamLimits{
		BitrateBps: 5_000_000, MaxFPS: 144, Scale: 1, State: "normal",
	}); err != nil {
		t.Fatalf("SetStreamLimits: %v", err)
	}
	last, _ := adapt.lastLimit()
	if last.MaxFPS != 5 || last.BitrateBps != 1_200_000 || last.Scale != 0.5 {
		t.Fatalf("expected the viewer's wish to stay in force, got %+v", last)
	}

	// Without the wish the encoder gets what the road carries, at once.
	if err := env.mgr.SetViewerPreferenceLimits(context.Background(), res.SessionID, 0, 0, 0); err != nil {
		t.Fatalf("clear viewer preference limits: %v", err)
	}
	last, _ = adapt.lastLimit()
	if last.MaxFPS != 144 || last.BitrateBps != 5_000_000 || last.Scale != 1 {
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
	waitForRemoteHostFrames(t, env, 1)

	wish := func(maxFPS, bps int, scale float64) kongproto.RemoteHostStreamLimits {
		t.Helper()
		if err := env.mgr.SetViewerPreferenceLimits(context.Background(), res.SessionID, maxFPS, bps, scale); err != nil {
			t.Fatalf("SetViewerPreferenceLimits: %v", err)
		}
		last, _ := adapt.lastLimit()
		return last
	}
	// Nothing is known of the road yet, so the encoder goes back to the rate
	// it started with.
	wish(5, 1_200_000, 0.5)
	if last := wish(0, 0, 0); last.BitrateBps != 18_000_000 {
		t.Fatalf("without the wish got %+v, want the preset's 18000000", last)
	}
	// Once the road is known, to what it carries.
	if err := env.mgr.SetStreamLimits(context.Background(), res.SessionID, remotertp.StreamLimits{
		BitrateBps: 8_000_000, MaxFPS: 144, Scale: 1, State: "normal",
	}); err != nil {
		t.Fatalf("SetStreamLimits: %v", err)
	}
	wish(5, 1_200_000, 0.5)
	if last := wish(0, 0, 0); last.BitrateBps != 8_000_000 {
		t.Fatalf("without the wish got %+v, want the road's 8000000", last)
	}
}

func TestRemoteHostReadLoopPingNotBlockedBySlowInput(t *testing.T) {
	cConn, sConn := net.Pipe()
	defer cConn.Close()
	defer sConn.Close()

	cWS := kongrpc.NewWSConn(cConn, bufio.NewReader(cConn), true, kongproto.RemoteHostProtocol, false, 1<<20, kongproto.Principal{})
	sWS := kongrpc.NewWSConn(sConn, bufio.NewReader(sConn), false, kongproto.RemoteHostProtocol, false, 1<<20, kongproto.Principal{})

	env := newRemoteHostTestEnv(t, true)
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
