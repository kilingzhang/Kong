//go:build !ios && !android

package kongd

import (
	"bytes"
	"context"
	"errors"
	"io"
	"iter"
	"kong/internal/daemonctl"
	"kong/internal/irohp2p"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/meshconn"
	"log"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRemoteHostStreamEndToEndOverIrohQUICDatagrams(t *testing.T) {
	if _, err := irohp2p.NewEndpoint(); err != nil {
		msg := err.Error()
		if errors.Is(err, errors.ErrUnsupported) ||
			strings.Contains(msg, "is not built") ||
			strings.Contains(msg, "has no build for") {
			t.Skipf("irohp2p native module not available on this host: %v", err)
		}
		t.Fatalf("irohp2p.NewEndpoint: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	stateDir := t.TempDir()
	frame1 := makeHEVCIDRFrame(4000)
	frame2 := makeHEVCIDRFrame(3200)
	fakeHVCC := []byte{1, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0xff, 0}

	backend := &fakeVideoRemoteHostBackend{
		fakeRemoteHostBackend: fakeRemoteHostBackend{
			displays: []kongproto.RemoteHostDisplay{{ID: 1, Width: 1920, Height: 1080, Scale: 2, IsMain: true}},
		},
		frames: []kongproto.RemoteHostFrame{
			{Data: frame1, Codec: kongproto.RemoteHostCodecHEVC, Keyframe: true, Width: 1920, Height: 1080, PTSMicros: 1_000_000, AVCC: fakeHVCC},
			{Data: frame2, Codec: kongproto.RemoteHostCodecHEVC, Keyframe: true, Width: 1920, Height: 1080, PTSMicros: 1_033_333},
		},
		bitrates: make(chan int, 8),
	}

	srv, err := NewServer(daemonctl.Config{
		StateDir:                stateDir,
		ServerUI:                true,
		IrohP2PEnabled:          true,
		IrohDisableDefaultRelay: true,
		IrohDisableDiscovery:    true,
	}, log.New(io.Discard, "", 0), WithServerDeps(ServerDeps{
		RemoteHostEnv: &kongproto.RemoteHostEnvironment{
			Clock:        time.Now,
			ScreenLocked: func() bool { return false },
			SecureInput:  func() bool { return false },
			Indicator:    &fakeIndicator{},
			Confirmer:    fakeConfirmer{allow: true},
			Backend:      backend,
			Permissions:  fakePermissionChecker{granted: true},
		},
	}))
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	srv.remoteHost.SetIndicatorReady(true, &fakeIndicator{})

	runCtx, cancelRun := context.WithCancel(context.Background())
	doneCh := make(chan error, 1)
	go func() { doneCh <- srv.Run(runCtx) }()
	defer func() {
		cancelRun()
		<-doneCh
	}()

	// Enable P2P listener via local control connection so Iroh starts cleanly.
	var localCli *kongrpc.Client
	var boot kongrpc.BootstrapOutput
	for i := 0; i < 40; i++ {
		localCli, boot, err = kongrpc.Connect(ctx, kongrpc.ClientOptions{Config: daemonctl.Config{StateDir: stateDir}})
		if err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("local connect: %v", err)
	}
	defer localCli.Close(context.Background())

	settings := boot.ServerStatus.Settings
	settings.P2PEnabled = true
	if _, err := localCli.UpdateSettings(ctx, settings); err != nil {
		t.Fatalf("UpdateSettings(P2PEnabled): %v", err)
	}

	// Wait briefly for Iroh endpoint to bind its local UDP socket.
	var irohInfo irohp2p.EndpointInfo
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		irohInfo = srv.transports.p2p.IrohInfo()
		if irohInfo.EndpointID != "" && len(irohInfo.DirectAddrs) > 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if irohInfo.EndpointID == "" {
		t.Fatal("server Iroh endpoint did not start")
	}

	// Mint a paired device credential with view + control permissions.
	endpoint := kongproto.FormatIrohP2PEndpoint(irohInfo.EndpointID)
	tok, summary, err := srv.transports.pairing.mint("Test-iPad")
	if err != nil {
		t.Fatalf("mint: %v", err)
	}
	if _, ok, err := srv.transports.pairing.setDesktopPermissions(summary.ID, true, true); err != nil || !ok {
		t.Fatalf("setDesktopPermissions: ok=%v err=%v", ok, err)
	}

	cliEP, err := irohp2p.NewEndpoint()
	if err != nil {
		t.Fatalf("NewEndpoint(client): %v", err)
	}
	defer cliEP.Close()
	if _, err := cliEP.Start(ctx, irohp2p.EndpointConfig{
		DisableDefaultRelays: true,
		DisableDiscovery:     true,
	}); err != nil {
		t.Fatalf("client Iroh Start: %v", err)
	}

	client, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config:      daemonctl.Config{StateDir: t.TempDir()},
		Endpoint:    endpoint,
		BearerToken: tok,
		P2PDial: func(dCtx context.Context) (meshconn.P2PDialResult, error) {
			return meshconn.DialIrohP2P(dCtx, cliEP, meshconn.IrohDialOptions{
				EndpointID:  irohInfo.EndpointID,
				DirectAddrs: localTestIrohDirectAddrs(irohInfo.DirectAddrs),
			})
		},
	})
	if err != nil {
		t.Fatalf("ConnectControl over Iroh P2P: %v", err)
	}
	defer client.Close(context.Background())

	if !client.SupportsFeature(kongproto.FeatureRemoteHostHEVCV1) || !client.SupportsFeature(kongproto.FeatureRemoteHostIrohRTPV1) {
		t.Fatalf("expected server to advertise HEVC and Iroh RTP features")
	}

	var startRes kongproto.RemoteHostStartResult
	if _, err := client.Call(ctx, "remotehost.capture.start", kongproto.RemoteHostCaptureOptions{
		Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1},
		Mode:   kongproto.RemoteHostCaptureLive,
		Codec:  kongproto.RemoteHostCodecHEVC,
	}, &startRes); err != nil {
		t.Fatalf("remoteHost.capture.start: %v", err)
	}

	stream, err := client.DialHostStream(ctx, startRes.SessionID, startRes.Ticket)
	if err != nil {
		t.Fatalf("DialHostStream: %v", err)
	}
	defer stream.Close()

	// Receive both HEVC frames over real Iroh QUIC Datagrams + Pion RTP!
	readCtx, cancelRead := context.WithTimeout(ctx, 5*time.Second)
	defer cancelRead()
	got1, err := stream.ReadFrame(readCtx)
	if err != nil {
		t.Fatalf("ReadFrame(1): %v (transport=%s)", err, stream.Transport())
	}
	got2, err := stream.ReadFrame(readCtx)
	if err != nil {
		t.Fatalf("ReadFrame(2): %v (got1_len=%d transport=%s)", err, len(got1.Data), stream.Transport())
	}
	if stream.Transport() != "iroh_rtp" {
		t.Fatalf("expected negotiated transport iroh_rtp, got %q", stream.Transport())
	}
	if !bytes.Equal(got1.Data, frame1) || !bytes.Equal(got2.Data, frame2) {
		t.Fatalf("received HEVC frame payload mismatch")
	}
	if got1.Codec != kongproto.RemoteHostCodecHEVC || !got1.Keyframe {
		t.Fatalf("unexpected frame1 metadata: codec=%s keyframe=%v", got1.Codec, got1.Keyframe)
	}

	// Verify RTCP PLI over QUIC Datagram triggers backend.RequestKeyframe.
	if err := stream.RequestKeyframe(); err != nil {
		t.Fatalf("RequestKeyframe (PLI): %v", err)
	}
	waitDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(waitDeadline) {
		backend.mu.Lock()
		kf := backend.keyframes
		backend.mu.Unlock()
		if kf > 0 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	backend.mu.Lock()
	kf := backend.keyframes
	backend.mu.Unlock()
	if kf == 0 {
		t.Fatal("expected RTCP PLI over Iroh QUIC Datagram to trigger RequestKeyframe")
	}

	// Verify isolated reliable mouse input over the WebSocket QUIC BiStream.
	var leaseRes struct {
		LeaseID string `json:"lease_id"`
	}
	if _, err := client.Call(ctx, "remotehost.control.acquire", map[string]any{"session_id": startRes.SessionID}, &leaseRes); err != nil {
		t.Fatalf("remoteHost.control.acquire: %v", err)
	}
	if err := stream.SendInput(leaseRes.LeaseID, []kongproto.RemoteHostInputEvent{{Kind: "mouse_down", DisplayID: 1, X: 0.5, Y: 0.5, Button: "left", Clicks: 2}}); err != nil {
		t.Fatalf("SendInput: %v", err)
	}
	waitDeadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(waitDeadline) {
		backend.mu.Lock()
		nInputs := len(backend.inputs)
		backend.mu.Unlock()
		if nInputs > 0 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	backend.mu.Lock()
	nInputs := len(backend.inputs)
	gotClicks := 0
	if nInputs > 0 {
		gotClicks = backend.inputs[0].Clicks
	}
	backend.mu.Unlock()
	if nInputs == 0 || gotClicks != 2 {
		t.Fatalf("expected isolated BiStream double-click input to reach host backend, got n=%d clicks=%d", nInputs, gotClicks)
	}

	// Verify bidirectional clipboard sync and remote cursor shape sync.
	cursorCh := make(chan string, 4)
	clipCh := make(chan string, 4)
	stream.OnCursorShape(func(shape string) {
		select {
		case cursorCh <- shape:
		default:
		}
	})
	stream.OnClipboard(func(text string) {
		select {
		case clipCh <- text:
		default:
		}
	})

	// Client -> Host clipboard sync (requires active lease).
	if err := stream.SetClipboard(leaseRes.LeaseID, "hello-from-ipad"); err != nil {
		t.Fatalf("SetClipboard: %v", err)
	}
	waitDeadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(waitDeadline) {
		backend.clipMu.Lock()
		txt := backend.clipText
		backend.clipMu.Unlock()
		if txt == "hello-from-ipad" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	backend.clipMu.Lock()
	if backend.clipText != "hello-from-ipad" {
		backend.clipMu.Unlock()
		t.Fatalf("host clipboard was not updated: got %q", backend.clipText)
	}
	// Simulate host copying new text + changing cursor to text I-beam.
	backend.clipCount++
	backend.clipText = "copied-on-mac"
	backend.cursorShape = "text"
	backend.clipMu.Unlock()

	if err := stream.RequestClipboard(); err != nil {
		t.Fatalf("RequestClipboard: %v", err)
	}
	select {
	case gotClip := <-clipCh:
		if gotClip != "copied-on-mac" {
			t.Fatalf("clipboard mismatch: got %q want %q", gotClip, "copied-on-mac")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for host -> client clipboard update")
	}
	gotCursor := ""
	cursorDeadline := time.After(2 * time.Second)
	for gotCursor != "text" {
		select {
		case gotCursor = <-cursorCh:
		case <-cursorDeadline:
			t.Fatalf("timed out waiting for cursor shape 'text', last=%q", gotCursor)
		}
	}
}

func makeHEVCIDRFrame(payloadLen int) []byte {
	out := make([]byte, 0, payloadLen+16)
	nal := make([]byte, payloadLen)
	nal[0] = 38
	nal[1] = 1
	for i := 2; i < len(nal); i++ {
		nal[i] = byte((i*31 + 7) & 0xff)
	}
	var sz [4]byte
	sz[0] = byte(len(nal) >> 24)
	sz[1] = byte(len(nal) >> 16)
	sz[2] = byte(len(nal) >> 8)
	sz[3] = byte(len(nal))
	out = append(out, sz[:]...)
	out = append(out, nal...)
	return out
}

func TestRemoteHostViewerSendFrameOverflowRequestsKeyframeAndReleasesQBytes(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	env.addDevice("dev-overflow", "Viewer", true, false)
	subj := env.desktop(env.mgr, "dev-overflow")
	res, err := env.mgr.StartCapture(context.Background(), subj, kongproto.RemoteHostCaptureOptions{
		Target: kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1},
		Mode:   kongproto.RemoteHostCaptureLive,
		Codec:  kongproto.RemoteHostCodecH264,
	})
	if err != nil {
		t.Fatalf("StartCapture: %v", err)
	}

	viewer := newRemoteHostViewer(env.mgr, res.SessionID, subj, nil)
	viewer.SendFrame(kongproto.RemoteHostFrame{Codec: kongproto.RemoteHostCodecH264, Keyframe: true, PTSMicros: 1, Data: make([]byte, 100)})
	for i := 0; i < cap(viewer.q)-1; i++ {
		viewer.SendFrame(kongproto.RemoteHostFrame{Codec: kongproto.RemoteHostCodecH264, Keyframe: false, PTSMicros: int64(i + 2), Data: make([]byte, 100)})
	}
	if len(viewer.q) != cap(viewer.q) {
		t.Fatalf("expected viewer queue full (%d), got %d", cap(viewer.q), len(viewer.q))
	}

	// Overflowing with one more P-frame must pop an old frame (decrementing qBytes),
	// arm waitIDR, and ask backend for a fresh keyframe.
	wantLen := cap(viewer.q) - 1
	wantBytes := int64(wantLen * 100)
	viewer.SendFrame(kongproto.RemoteHostFrame{Codec: kongproto.RemoteHostCodecH264, Keyframe: false, PTSMicros: 99, Data: make([]byte, 100)})
	viewer.mu.Lock()
	gotBytes := viewer.qBytes
	waitIDR := viewer.waitIDR
	viewer.mu.Unlock()
	if gotBytes != wantBytes || len(viewer.q) != wantLen || !waitIDR {
		t.Fatalf("after P-frame overflow expected len=%d/qBytes=%d/waitIDR=true, got len=%d qBytes=%d waitIDR=%v", wantLen, wantBytes, len(viewer.q), gotBytes, waitIDR)
	}

	// Reset waitIDR and test oversized P-frame exceeding byte limit: must drain queue,
	// release all qBytes, stay non-leaking on default branch, and still request keyframe.
	viewer.mu.Lock()
	viewer.waitIDR = false
	viewer.lastKeyframeReq = time.Time{}
	viewer.mu.Unlock()
	viewer.SendFrame(kongproto.RemoteHostFrame{Codec: kongproto.RemoteHostCodecH264, Keyframe: false, PTSMicros: 100, Data: make([]byte, remoteHostStreamQueueBytes+1)})
	viewer.mu.Lock()
	gotBytes = viewer.qBytes
	waitIDR = viewer.waitIDR
	viewer.mu.Unlock()
	if gotBytes != 0 || len(viewer.q) != 0 || !waitIDR {
		t.Fatalf("after oversized P-frame overflow expected empty queue/qBytes=0/waitIDR=true, got len=%d qBytes=%d waitIDR=%v", len(viewer.q), gotBytes, waitIDR)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		env.backend.mu.Lock()
		kf := env.backend.keyframes
		env.backend.mu.Unlock()
		if kf >= 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	env.backend.mu.Lock()
	kf := env.backend.keyframes
	env.backend.mu.Unlock()
	if kf == 0 {
		t.Fatal("expected viewer P-frame overflow to trigger RequestKeyframe")
	}

	// Fresh IDR clears waitIDR and accounts qBytes accurately.
	viewer.SendFrame(kongproto.RemoteHostFrame{Codec: kongproto.RemoteHostCodecH264, Keyframe: true, PTSMicros: 100, Data: make([]byte, 64)})
	viewer.mu.Lock()
	gotBytes = viewer.qBytes
	waitIDR = viewer.waitIDR
	viewer.mu.Unlock()
	if gotBytes != 64 || waitIDR || len(viewer.q) != 1 {
		t.Fatalf("expected IDR queued cleanly (len=1 qBytes=64 waitIDR=false), got len=%d qBytes=%d waitIDR=%v", len(viewer.q), gotBytes, waitIDR)
	}
}

type fakeVideoRemoteHostBackend struct {
	fakeRemoteHostBackend
	frames      []kongproto.RemoteHostFrame
	bitrates    chan int
	clipMu      sync.Mutex
	clipCount   int64
	clipText    string
	cursorShape string
}

func (f *fakeVideoRemoteHostBackend) GetClipboard(_ context.Context, lastChangeCount int64) (kongproto.RemoteHostClipboardSnapshot, error) {
	f.clipMu.Lock()
	defer f.clipMu.Unlock()
	if lastChangeCount >= 0 && f.clipCount == lastChangeCount {
		return kongproto.RemoteHostClipboardSnapshot{ChangeCount: f.clipCount, Changed: false}, nil
	}
	return kongproto.RemoteHostClipboardSnapshot{ChangeCount: f.clipCount, Changed: true, Text: f.clipText}, nil
}

func (f *fakeVideoRemoteHostBackend) SetClipboard(_ context.Context, text string) error {
	f.clipMu.Lock()
	f.clipCount++
	f.clipText = text
	f.clipMu.Unlock()
	return nil
}

func (f *fakeVideoRemoteHostBackend) CursorShape(_ context.Context) (string, error) {
	f.clipMu.Lock()
	defer f.clipMu.Unlock()
	if f.cursorShape == "" {
		return "default", nil
	}
	return f.cursorShape, nil
}

func (f *fakeVideoRemoteHostBackend) Capture(ctx context.Context, _ string, opts kongproto.RemoteHostCaptureOptions) iter.Seq2[kongproto.RemoteHostFrame, error] {
	return func(yield func(kongproto.RemoteHostFrame, error) bool) {
		for _, fr := range f.frames {
			cp := fr
			if cp.Codec == "" {
				cp.Codec = opts.Codec
			}
			if !yield(cp, nil) {
				return
			}
			time.Sleep(15 * time.Millisecond)
		}
		<-ctx.Done()
	}
}

func (f *fakeVideoRemoteHostBackend) SetBitrate(_ context.Context, _ string, bps int) error {
	if f.bitrates != nil {
		select {
		case f.bitrates <- bps:
		default:
		}
	}
	return nil
}
