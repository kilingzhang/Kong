//go:build !ios && !android

package kongd

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"iter"
	"log"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/irohp2p"

	"github.com/pion/rtcp"
	"github.com/pion/rtp"
)

func makeAVCCSample(nalus ...[]byte) []byte {
	var out []byte
	for _, n := range nalus {
		out = binary.BigEndian.AppendUint32(out, uint32(len(n)))
		out = append(out, n...)
	}
	return out
}

func makeH264IDRFrame(payloadLen int) []byte {
	nal := make([]byte, payloadLen)
	nal[0] = 0x65 // IDR slice (nal_unit_type = 5)
	for i := 1; i < len(nal); i++ {
		nal[i] = byte((i*31 + 7) & 0xff)
	}
	return makeAVCCSample(nal)
}

func makeHEVCIDRFrame(payloadLen int) []byte {
	nal := make([]byte, payloadLen)
	// HEVC 2-byte NAL header: nal_unit_type = 19 (IDR_W_RADL) => (19 << 1) = 0x26, tid=1
	nal[0] = 19 << 1
	nal[1] = 0x01
	for i := 2; i < len(nal); i++ {
		nal[i] = byte((i*17 + 13) & 0xff)
	}
	return makeAVCCSample(nal)
}

func TestRemoteHostRTPH264AndHEVCRoundTrip(t *testing.T) {
	cases := []struct {
		name  string
		codec RemoteHostCodec
		frame []byte
	}{
		{"h264_fragmented_idr", RemoteHostCodecH264, makeH264IDRFrame(4200)},
		{"hevc_fragmented_idr", RemoteHostCodecHEVC, makeHEVCIDRFrame(4500)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pl := newRemoteHostRTPPayloader(tc.codec)
			pkts := pl.Packetize(1000, tc.frame)
			if len(pkts) < 4 {
				t.Fatalf("expected fragmented frame (>=4 packets), got %d", len(pkts))
			}

			// Deliver packets out-of-order to verify sequence reassembly.
			reasm := newRemoteHostRTPReassembler(tc.codec)
			order := []int{0, 2, 1}
			for i := 3; i < len(pkts); i++ {
				order = append(order, i)
			}
			var got []RemoteHostFrame
			for _, idx := range order {
				pkt := &rtpPacketForTest{
					seq:    uint16(100 + idx),
					ts:     90000,
					marker: idx == len(pkts)-1,
					data:   pkts[idx],
				}
				frames, needPLI := reasm.Push(pkt.toRTP())
				if needPLI {
					t.Fatalf("unexpected PLI on reordered complete frame")
				}
				got = append(got, frames...)
			}
			if len(got) != 1 {
				t.Fatalf("expected 1 reassembled frame, got %d", len(got))
			}
			if !got[0].Keyframe {
				t.Fatalf("expected keyframe=true for %s", tc.codec)
			}
			if !bytes.Equal(got[0].Data, tc.frame) {
				t.Fatalf("reassembled payload mismatch: got %d bytes want %d bytes", len(got[0].Data), len(tc.frame))
			}
		})
	}
}

type rtpPacketForTest struct {
	seq    uint16
	ts     uint32
	marker bool
	data   []byte
}

func (p *rtpPacketForTest) toRTP() *rtp.Packet {
	return &rtp.Packet{
		Header: rtp.Header{
			Version:        2,
			SequenceNumber: p.seq,
			Timestamp:      p.ts,
			Marker:         p.marker,
		},
		Payload: p.data,
	}
}

// pipeDgramConn pairs two in-memory datagram endpoints with an optional drop
// predicate so we can deterministically test Pion NACK, TWCC, and GCC.
type pipeDgramConn struct {
	peer   *pipeDgramConn
	in     chan []byte
	closed chan struct{}
	once   sync.Once
	dropFn func(data []byte) bool
}

func newPipeDgramPair(dropSenderToReceiver func(data []byte) bool) (*pipeDgramConn, *pipeDgramConn) {
	a := &pipeDgramConn{in: make(chan []byte, 256), closed: make(chan struct{}), dropFn: dropSenderToReceiver}
	b := &pipeDgramConn{in: make(chan []byte, 256), closed: make(chan struct{})}
	a.peer = b
	b.peer = a
	return a, b
}

func (p *pipeDgramConn) SendDatagram(data []byte) error {
	if p.dropFn != nil && p.dropFn(data) {
		return nil
	}
	cp := append([]byte(nil), data...)
	select {
	case <-p.peer.closed:
		return errors.New("peer closed")
	case p.peer.in <- cp:
		return nil
	default:
		return nil
	}
}

func (p *pipeDgramConn) ReadDatagram(ctx context.Context) ([]byte, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-p.closed:
		return nil, errors.New("closed")
	case msg := <-p.in:
		return msg, nil
	}
}

func (p *pipeDgramConn) MaxDatagramSize() (int, error) { return 1200, nil }

func (p *pipeDgramConn) Close() {
	p.once.Do(func() { close(p.closed) })
}

func TestRemoteHostPionNACKAndPLIOverLossyDatagramHub(t *testing.T) {
	// Deliberately drop the 2nd RTP datagram (seq 1) once so Pion's NACK
	// generator must ask the sender's NACK responder to retransmit it.
	var rtpSeen atomic.Int32
	dropOnce := func(raw []byte) bool {
		if len(raw) > irohDgramHeaderSize && raw[0] == irohDgramMagic && raw[1] == irohDgramKindRTP {
			if rtpSeen.Add(1) == 2 {
				return true
			}
		}
		return false
	}

	srvConn, cliConn := newPipeDgramPair(dropOnce)
	defer srvConn.Close()
	defer cliConn.Close()

	srvHub := newIrohDatagramHub(srvConn)
	cliHub := newIrohDatagramHub(cliConn)
	defer srvHub.Close()
	defer cliHub.Close()

	pliCh := make(chan struct{}, 4)
	sender, err := newRemoteHostRTPSender(remoteHostRTPSenderConfig{
		SessionID:  "rhs_nack",
		Codec:      RemoteHostCodecHEVC,
		Hub:        srvHub,
		SessionTag: 0x11223344,
		SSRC:       0x55667788,
		OnPLI: func() {
			select {
			case pliCh <- struct{}{}:
			default:
			}
		},
	})
	if err != nil {
		t.Fatalf("newRemoteHostRTPSender: %v", err)
	}
	defer sender.Close()

	recv, err := newRemoteHostRTPReceiver(remoteHostRTPReceiverConfig{
		SessionID:   "rhs_nack",
		Codec:       RemoteHostCodecHEVC,
		Hub:         cliHub,
		SessionTag:  sender.sessionTag,
		SSRC:        sender.ssrc,
		PayloadType: sender.pt,
		Width:       1920,
		Height:      1080,
	})
	if err != nil {
		t.Fatalf("newRemoteHostRTPReceiver: %v", err)
	}
	defer recv.Close()

	// Send a multi-packet HEVC IDR frame; packet #2 is dropped, NACK must
	// recover it within ~100ms without dropping the frame!
	want := makeHEVCIDRFrame(4500)
	if err := sender.SendFrame(RemoteHostFrame{
		Data:      want,
		Codec:     RemoteHostCodecHEVC,
		Keyframe:  true,
		Width:     1920,
		Height:    1080,
		PTSMicros: 1_000_000,
	}); err != nil {
		t.Fatalf("SendFrame: %v", err)
	}

	select {
	case got := <-recv.Frames():
		if !bytes.Equal(got.Data, want) {
			t.Fatalf("NACK-recovered frame mismatch: got %d bytes want %d bytes", len(got.Data), len(want))
		}
		if !got.Keyframe || got.Codec != RemoteHostCodecHEVC {
			t.Fatalf("unexpected frame metadata: codec=%s keyframe=%v", got.Codec, got.Keyframe)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for NACK-recovered HEVC frame")
	}

	// Verify RTCP PLI triggers sender's OnPLI callback.
	if err := recv.SendPLI(); err != nil {
		t.Fatalf("SendPLI: %v", err)
	}
	select {
	case <-pliCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for RTCP PLI delivery")
	}

	if bps := sender.TargetBitrate(); bps <= 0 {
		t.Fatalf("expected positive GCC target bitrate, got %d", bps)
	}
}

type fakeVideoRemoteHostBackend struct {
	fakeRemoteHostBackend
	frames      []RemoteHostFrame
	bitrates    chan int
	clipMu      sync.Mutex
	clipCount   int64
	clipText    string
	cursorShape string
}

func (f *fakeVideoRemoteHostBackend) GetClipboard(_ context.Context, lastChangeCount int64) (RemoteHostClipboardSnapshot, error) {
	f.clipMu.Lock()
	defer f.clipMu.Unlock()
	if lastChangeCount >= 0 && f.clipCount == lastChangeCount {
		return RemoteHostClipboardSnapshot{ChangeCount: f.clipCount, Changed: false}, nil
	}
	return RemoteHostClipboardSnapshot{ChangeCount: f.clipCount, Changed: true, Text: f.clipText}, nil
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

func (f *fakeVideoRemoteHostBackend) Capture(ctx context.Context, _ string, opts RemoteHostCaptureOptions) iter.Seq2[RemoteHostFrame, error] {
	return func(yield func(RemoteHostFrame, error) bool) {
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
			displays: []RemoteHostDisplay{{ID: 1, Width: 1920, Height: 1080, Scale: 2, IsMain: true}},
		},
		frames: []RemoteHostFrame{
			{Data: frame1, Codec: RemoteHostCodecHEVC, Keyframe: true, Width: 1920, Height: 1080, PTSMicros: 1_000_000, AVCC: fakeHVCC},
			{Data: frame2, Codec: RemoteHostCodecHEVC, Keyframe: true, Width: 1920, Height: 1080, PTSMicros: 1_033_333},
		},
		bitrates: make(chan int, 8),
	}

	srv, err := NewServer(Config{
		StateDir:                stateDir,
		ServerUI:                true,
		IrohP2PEnabled:          true,
		IrohDisableDefaultRelay: true,
		IrohDisableDiscovery:    true,
		RemoteHostEnv: &RemoteHostEnvironment{
			Clock:        time.Now,
			ScreenLocked: func() bool { return false },
			SecureInput:  func() bool { return false },
			Indicator:    &fakeIndicator{},
			Confirmer:    fakeConfirmer{allow: true},
			Backend:      backend,
			Permissions:  fakePermissionChecker{granted: true},
		},
	}, log.New(io.Discard, "", 0))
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
	var localCli *Client
	var boot BootstrapOutput
	for i := 0; i < 40; i++ {
		localCli, boot, err = Connect(ctx, ClientOptions{Config: Config{StateDir: stateDir}})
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
	endpoint := FormatIrohP2PEndpoint(irohInfo.EndpointID)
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

	client, err := ConnectControl(ctx, ClientOptions{
		Config:      Config{StateDir: t.TempDir()},
		Endpoint:    endpoint,
		BearerToken: tok,
		P2PDial: func(dCtx context.Context) (P2PDialResult, error) {
			return DialIrohP2P(dCtx, cliEP, IrohDialOptions{
				EndpointID:  irohInfo.EndpointID,
				DirectAddrs: localTestIrohDirectAddrs(irohInfo.DirectAddrs),
			})
		},
	})
	if err != nil {
		t.Fatalf("ConnectControl over Iroh P2P: %v", err)
	}
	defer client.Close(context.Background())

	if !client.SupportsFeature(FeatureRemoteHostHEVCV1) || !client.SupportsFeature(FeatureRemoteHostIrohRTPV1) {
		t.Fatalf("expected server to advertise HEVC and Iroh RTP features")
	}

	var startRes RemoteHostStartResult
	if _, err := client.Call(ctx, "remotehost.capture.start", RemoteHostCaptureOptions{
		Target: RemoteHostTarget{Kind: "display", DisplayID: 1},
		Mode:   RemoteHostCaptureLive,
		Codec:  RemoteHostCodecHEVC,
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
	if got1.Codec != RemoteHostCodecHEVC || !got1.Keyframe {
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
	if err := stream.SendInput(leaseRes.LeaseID, []RemoteHostInputEvent{{Kind: "mouse_down", DisplayID: 1, X: 0.5, Y: 0.5, Button: "left", Clicks: 2}}); err != nil {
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

func TestRemoteHostXORFECZeroRTTRecovery(t *testing.T) {
	pkts := [][]byte{
		{0x80, 98, 0x00, 0x10, 0, 0, 0, 1, 0, 0, 0, 1, 0xAA, 0xBB, 0xCC},
		{0x80, 98, 0x00, 0x11, 0, 0, 0, 1, 0, 0, 0, 1, 0x11, 0x22, 0x33, 0x44, 0x55},
		{0x80, 98, 0x00, 0x12, 0, 0, 0, 1, 0, 0, 0, 1, 0x99, 0x88},
		{0x80, 98, 0x00, 0x13, 0, 0, 0, 1, 0, 0, 0, 1, 0xDE, 0xAD, 0xBE, 0xEF},
	}
	fec := encodeRemoteHostFECPacket(0x0010, pkts)
	if len(fec) == 0 {
		t.Fatal("encodeRemoteHostFECPacket returned empty")
	}
	for dropIdx := 0; dropIdx < len(pkts); dropIdx++ {
		dec := newRemoteHostFECDecoder()
		for i, raw := range pkts {
			if i == dropIdx {
				continue
			}
			if rec := dec.RecordRTP(uint16(0x0010+i), raw); len(rec) != 0 {
				t.Fatalf("unexpected recovery before parity for dropIdx=%d", dropIdx)
			}
		}
		recovered := dec.PushFEC(fec)
		if len(recovered) != 1 || !bytes.Equal(recovered[0], pkts[dropIdx]) {
			t.Fatalf("dropIdx=%d: got %x want %x", dropIdx, recovered, pkts[dropIdx])
		}
	}
}

func TestRemoteHostRTPAdaptiveRTTWait(t *testing.T) {
	r := newRemoteHostRTPReassembler(RemoteHostCodecHEVC)
	r.SetRTT(5 * time.Millisecond)
	if r.maxFrameWait != remoteHostRTPMinFrameWait || r.maxBuckets < remoteHostRTPMinBuckets || r.maxBuckets > 10 {
		t.Fatalf("low RTT should use compact bounds, got wait=%v buckets=%d", r.maxFrameWait, r.maxBuckets)
	}
	r.SetRTT(400 * time.Millisecond)
	if r.maxFrameWait != 1000*time.Millisecond || r.maxBuckets < 60 {
		t.Fatalf("400ms RTT should expand wait budget to 1000ms, got wait=%v buckets=%d", r.maxFrameWait, r.maxBuckets)
	}
	r.SetRTT(700 * time.Millisecond)
	if r.maxFrameWait != remoteHostRTPMaxFrameWaitCap || r.maxBuckets != remoteHostRTPMaxBucketsCap {
		t.Fatalf("700ms relay RTT should clamp at cap, got wait=%v buckets=%d", r.maxFrameWait, r.maxBuckets)
	}
}

func TestRemoteHostFastMouseMoveDatagramRoundTrip(t *testing.T) {
	raw := encodeFastMouseMoveDatagram(42, 7, 0.375, 0.8125, []string{"cmd", "shift"})
	if len(raw) != fastMouseMoveDatagramSize {
		t.Fatalf("unexpected datagram size %d", len(raw))
	}
	seq, ev, ok := decodeFastMouseMoveDatagram(raw)
	if !ok || seq != 42 || ev.Kind != "mouse_move" || ev.DisplayID != 7 || ev.X != 0.375 || ev.Y != 0.8125 {
		t.Fatalf("unexpected decoded move: ok=%v seq=%d ev=%+v", ok, seq, ev)
	}
	if len(ev.Modifiers) != 2 || ev.Modifiers[0] != "cmd" || ev.Modifiers[1] != "shift" {
		t.Fatalf("unexpected modifiers: %v", ev.Modifiers)
	}
	// Out-of-range coordinates must be rejected.
	bad := encodeFastMouseMoveDatagram(43, 7, 1.5, 0.2, nil)
	if _, _, ok := decodeFastMouseMoveDatagram(bad); ok {
		t.Fatal("expected out-of-range mouse_move datagram to be rejected")
	}
}

func TestRemoteHostRTPKeyframeFastForwardEviction(t *testing.T) {
	r := newRemoteHostRTPReassembler(RemoteHostCodecH264)
	r.SetRTT(400 * time.Millisecond) // 700ms wait budget

	makePFrame := func(n int) []byte {
		nal := make([]byte, n)
		nal[0] = 0x41 // non-IDR slice
		return makeAVCCSample(nal)
	}

	// Frame 1 (complete P-frame, seq 10, ts 9000) establishes nextStartSeq=11.
	f1 := makePFrame(64)
	p := newRemoteHostRTPPayloader(RemoteHostCodecH264)
	pl1 := p.Packetize(1100, f1)
	frames, _ := r.Push(&rtp.Packet{
		Header:  rtp.Header{Version: 2, PayloadType: remoteHostPayloadTypeH264, SequenceNumber: 10, Timestamp: 9000, SSRC: 1, Marker: true},
		Payload: pl1[0],
	})
	if len(frames) != 1 {
		t.Fatalf("expected initial frame, got %d", len(frames))
	}

	// Frame 2 (ts 12000) loses its first packet (seq 11 missing, only seq 12 marker arrives).
	f2 := makePFrame(2000)
	pl2 := p.Packetize(1100, f2)
	if len(pl2) < 2 {
		t.Fatalf("expected multi-packet P-frame, got %d", len(pl2))
	}
	frames, _ = r.Push(&rtp.Packet{
		Header:  rtp.Header{Version: 2, PayloadType: remoteHostPayloadTypeH264, SequenceNumber: 12, Timestamp: 12000, SSRC: 1, Marker: true},
		Payload: pl2[1],
	})
	if len(frames) != 0 {
		t.Fatalf("incomplete P-frame should wait, got %d frames", len(frames))
	}

	// Frame 3 (complete IDR keyframe, ts 15000, seq 13) arrives IMMEDIATELY (0ms elapsed,
	// far below the 700ms waitBudget). Reassembler MUST fast-forward past lost Frame 2
	// and emit the complete IDR keyframe immediately without stalling 700ms!
	f3 := makeH264IDRFrame(128)
	pl3 := p.Packetize(1100, f3)
	frames, _ = r.Push(&rtp.Packet{
		Header:  rtp.Header{Version: 2, PayloadType: remoteHostPayloadTypeH264, SequenceNumber: 13, Timestamp: 15000, SSRC: 1, Marker: true},
		Payload: pl3[0],
	})
	if len(frames) != 1 || !frames[0].Keyframe {
		t.Fatalf("expected immediate IDR fast-forward past incomplete P-frame, got len=%d frames=%+v", len(frames), frames)
	}
}

func TestRemoteHostFECNoDeadlockOnRetransmitAndFitsMTU(t *testing.T) {
	aConn, bConn := newPipeDgramPair(nil)
	defer aConn.Close()
	defer bConn.Close()
	hubA := newIrohDatagramHub(aConn)
	hubB := newIrohDatagramHub(bConn)
	defer hubA.Close()
	defer hubB.Close()

	var fecMu sync.Mutex
	var fecPackets [][]byte
	unreg := hubB.Register(0xBEEF, func(kind byte, payload []byte) {
		if kind == irohDgramKindFEC {
			fecMu.Lock()
			fecPackets = append(fecPackets, append([]byte(nil), payload...))
			fecMu.Unlock()
		}
	})
	defer unreg()

	sender, err := newRemoteHostRTPSender(remoteHostRTPSenderConfig{
		SessionID:  "fec-mtu-test",
		Codec:      RemoteHostCodecH264,
		Hub:        hubA,
		SessionTag: 0xBEEF,
		SSRC:       1234,
		IsRelay:    true,
	})
	if err != nil {
		t.Fatalf("newRemoteHostRTPSender: %v", err)
	}
	defer sender.Close()

	// Send a large multi-MTU frame so RTP packets hit full MTU; FEC parity packets
	// must strictly fit inside hubA.MaxPayloadSize() and arrive at hubB.
	bigFrame := RemoteHostFrame{
		Data:      makeH264IDRFrame(8000),
		Codec:     RemoteHostCodecH264,
		Keyframe:  true,
		PTSMicros: 1_000_000,
	}
	if err := sender.SendFrame(bigFrame); err != nil {
		t.Fatalf("SendFrame 1: %v", err)
	}

	// Simulate an out-of-order NACK retransmission hitting maybeSendFEC while
	// fecGroup is empty; it must be ignored and MUST NOT deadlock subsequent FEC.
	sender.maybeSendFEC(&rtp.Header{SequenceNumber: 0}, []byte{0x80, 96, 0, 0, 0, 0, 0, 1, 0, 0, 0, 1, 0xaa})

	bigFrame.PTSMicros = 1_033_333
	if err := sender.SendFrame(bigFrame); err != nil {
		t.Fatalf("SendFrame 2 after retransmit: %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		fecMu.Lock()
		n := len(fecPackets)
		fecMu.Unlock()
		if n >= 4 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	fecMu.Lock()
	defer fecMu.Unlock()
	if len(fecPackets) < 4 {
		t.Fatalf("expected >= 4 FEC packets across both frames (no MTU drop & no retransmit deadlock), got %d", len(fecPackets))
	}
	maxP := hubA.MaxPayloadSize()
	for i, p := range fecPackets {
		if len(p) > maxP {
			t.Fatalf("FEC packet %d len=%d exceeds MaxPayloadSize=%d", i, len(p), maxP)
		}
	}
}

func TestRemoteHostRTPReceiverIngestDatagramRecoversEarlyPacketViaFEC(t *testing.T) {
	// Drop all NACK RTCP feedback so the receiver can ONLY recover a lost early
	// startup packet through 0-RTT XOR FEC replayed via IngestDatagram.
	aConn, bConn := newPipeDgramPair(nil)
	defer aConn.Close()
	defer bConn.Close()
	bConn.dropFn = func(raw []byte) bool {
		return len(raw) > irohDgramHeaderSize && raw[1] == irohDgramKindRTCP
	}

	hubA := newIrohDatagramHub(aConn)
	hubB := newIrohDatagramHub(bConn)
	defer hubA.Close()
	defer hubB.Close()

	var preMu sync.Mutex
	var preDgrams []remoteHostBufferedDatagram
	var rtpIdx int
	unreg := hubB.Register(0xCAFE, func(kind byte, payload []byte) {
		preMu.Lock()
		defer preMu.Unlock()
		if kind == irohDgramKindRTP {
			rtpIdx++
			if rtpIdx == 2 {
				// Simulate losing packet #2 of the initial IDR keyframe before stream.config arrives.
				return
			}
		}
		preDgrams = append(preDgrams, remoteHostBufferedDatagram{
			kind:    kind,
			payload: append([]byte(nil), payload...),
		})
	})

	sender, err := newRemoteHostRTPSender(remoteHostRTPSenderConfig{
		SessionID:  "early-fec-test",
		Codec:      RemoteHostCodecHEVC,
		Hub:        hubA,
		SessionTag: 0xCAFE,
		SSRC:       0x99887766,
		IsRelay:    true,
	})
	if err != nil {
		t.Fatalf("newRemoteHostRTPSender: %v", err)
	}
	defer sender.Close()

	want := makeHEVCIDRFrame(3400)
	if err := sender.SendFrame(RemoteHostFrame{
		Data:      want,
		Codec:     RemoteHostCodecHEVC,
		Keyframe:  true,
		PTSMicros: 1_000_000,
	}); err != nil {
		t.Fatalf("SendFrame: %v", err)
	}

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		preMu.Lock()
		n := len(preDgrams)
		preMu.Unlock()
		if n >= 4 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	unreg()

	recv, err := newRemoteHostRTPReceiver(remoteHostRTPReceiverConfig{
		SessionID:   "early-fec-test",
		Codec:       RemoteHostCodecHEVC,
		Hub:         hubB,
		SessionTag:  0xCAFE,
		SSRC:        sender.ssrc,
		PayloadType: sender.pt,
		Width:       1920,
		Height:      1080,
	})
	if err != nil {
		t.Fatalf("newRemoteHostRTPReceiver: %v", err)
	}
	defer recv.Close()

	preMu.Lock()
	buffered := append([]remoteHostBufferedDatagram(nil), preDgrams...)
	preMu.Unlock()
	for _, dg := range buffered {
		recv.IngestDatagram(dg.kind, dg.payload)
	}

	select {
	case got := <-recv.Frames():
		if !bytes.Equal(got.Data, want) {
			t.Fatalf("early FEC-recovered frame mismatch: got %d bytes want %d bytes", len(got.Data), len(want))
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for 0-RTT FEC recovery from pre-buffered RTP+FEC datagrams")
	}
}

func TestRemoteHostStreamClipboardOrderedBeforeKeyPaste(t *testing.T) {
	cConn, sConn := net.Pipe()
	defer cConn.Close()
	defer sConn.Close()

	cWS := newWSConn(cConn, bufio.NewReader(cConn), true, RemoteHostProtocol, false, 1<<20, Principal{})
	sWS := newWSConn(sConn, bufio.NewReader(sConn), false, RemoteHostProtocol, false, 1<<20, Principal{})

	stream := &RemoteHostStream{
		ws:        cWS,
		sessionID: "sess-clip-order",
		reasm:     NewRemoteHostFrameReassembler("sess-clip-order"),
		frames:    make(chan RemoteHostFrame, 4),
		done:      make(chan struct{}),
		inputSender: remoteHostInputSender{
			inputWake: make(chan struct{}, 1),
		},
	}
	go stream.inputLoop()
	defer stream.Close()

	for i := 0; i < 20; i++ {
		text := "paste-payload"
		stream.SendClipboardAsync("lease-1", &text, nil)
		stream.SendInputAsync("lease-1", []RemoteHostInputEvent{{
			Kind:       "key_down",
			DisplayID:  1,
			HasKeyCode: true,
			KeyCode:    9,
			Modifiers:  []string{"cmd"},
		}})

		var first, second map[string]any
		_, raw1, err := sWS.ReadMessage()
		if err != nil {
			t.Fatalf("iter %d ReadMessage 1: %v", i, err)
		}
		_, raw2, err := sWS.ReadMessage()
		if err != nil {
			t.Fatalf("iter %d ReadMessage 2: %v", i, err)
		}
		if err := json.Unmarshal(raw1, &first); err != nil {
			t.Fatalf("unmarshal 1: %v", err)
		}
		if err := json.Unmarshal(raw2, &second); err != nil {
			t.Fatalf("unmarshal 2: %v", err)
		}
		if first["type"] != "clipboard.set" || second["type"] != "input" {
			t.Fatalf("iter %d out-of-order messages: first=%v second=%v", i, first["type"], second["type"])
		}
	}
}

func TestRemoteHostPointerCausalSeqWithoutHoldFreeze(t *testing.T) {
	cConn, sConn := net.Pipe()
	defer cConn.Close()
	defer sConn.Close()

	cWS := newWSConn(cConn, bufio.NewReader(cConn), true, RemoteHostProtocol, false, 1<<20, Principal{})
	sWS := newWSConn(sConn, bufio.NewReader(sConn), false, RemoteHostProtocol, false, 1<<20, Principal{})

	aConn, bConn := newPipeDgramPair(nil)
	defer aConn.Close()
	defer bConn.Close()
	cliHub := newIrohDatagramHub(aConn)
	srvHub := newIrohDatagramHub(bConn)
	defer cliHub.Close()
	defer srvHub.Close()

	var dgramSeqs []uint32
	var dgramMu sync.Mutex
	unreg := srvHub.Register(0x7777, func(kind byte, payload []byte) {
		if kind == irohDgramKindInput {
			if seq, _, ok := decodeFastMouseMoveDatagram(payload); ok {
				dgramMu.Lock()
				dgramSeqs = append(dgramSeqs, seq)
				dgramMu.Unlock()
			}
		}
	})
	defer unreg()

	recv, err := newRemoteHostRTPReceiver(remoteHostRTPReceiverConfig{
		SessionID:  "sess-seq",
		Codec:      RemoteHostCodecHEVC,
		Hub:        cliHub,
		SessionTag: 0x7777,
		SSRC:       1111,
		Width:      1920,
		Height:     1080,
	})
	if err != nil {
		t.Fatalf("newRemoteHostRTPReceiver: %v", err)
	}
	defer recv.Close()

	stream := &RemoteHostStream{
		ws:        cWS,
		hub:       cliHub,
		sessionID: "sess-seq",
		config:    RemoteHostStreamConfigMessage{Transport: "iroh_rtp", SessionTag: 0x7777, SSRC: 1111},
		rtp:       recv,
		reasm:     NewRemoteHostFrameReassembler("sess-seq"),
		frames:    make(chan RemoteHostFrame, 4),
		done:      make(chan struct{}),
		inputSender: remoteHostInputSender{
			inputWake: make(chan struct{}, 1),
		},
	}
	go stream.inputLoop()
	defer stream.Close()

	// 1. Scroll & keyboard events must NOT carry a pointer seq (so scrolling or
	// typing never blocks concurrent 120Hz datagram mouse moves).
	stream.SendInputAsync("lease-1", []RemoteHostInputEvent{{Kind: "scroll", DisplayID: 1, DeltaY: -12, Precise: true}})
	_, rawScroll, err := sWS.ReadMessage()
	if err != nil {
		t.Fatalf("read scroll: %v", err)
	}
	var scrollMsg map[string]any
	_ = json.Unmarshal(rawScroll, &scrollMsg)
	if _, hasSeq := scrollMsg["seq"]; hasSeq {
		t.Fatalf("expected scroll input batch to omit pointer seq, got %v", scrollMsg["seq"])
	}

	// 2. Mouse down stamps monotonic seq N, and an immediate post-click drag
	// datagram stamps seq N+1 > N (zero 80ms hold freeze!).
	stream.SendInputAsync("lease-1", []RemoteHostInputEvent{{Kind: "mouse_down", DisplayID: 1, X: 0.4, Y: 0.5, Button: "left", Clicks: 1}})
	_, rawClick, err := sWS.ReadMessage()
	if err != nil {
		t.Fatalf("read click: %v", err)
	}
	var clickMsg map[string]any
	_ = json.Unmarshal(rawClick, &clickMsg)
	clickSeqFloat, ok := clickMsg["seq"].(float64)
	if !ok || clickSeqFloat <= 0 {
		t.Fatalf("expected positive seq on mouse_down WS batch, got %v", clickMsg["seq"])
	}
	clickSeq := uint32(clickSeqFloat)

	stream.SendInputAsync("lease-1", []RemoteHostInputEvent{{Kind: "mouse_move", DisplayID: 1, X: 0.45, Y: 0.55}})
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		dgramMu.Lock()
		n := len(dgramSeqs)
		dgramMu.Unlock()
		if n >= 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	dgramMu.Lock()
	defer dgramMu.Unlock()
	if len(dgramSeqs) == 0 {
		t.Fatal("expected post-click drag mouse_move datagram")
	}
	if dgramSeqs[0] <= clickSeq {
		t.Fatalf("expected post-click drag datagram seq (%d) > click seq (%d)", dgramSeqs[0], clickSeq)
	}
}

func TestRemoteHostStreamBuffersEarlyVideoFrameUntilAVCCConfigArrives(t *testing.T) {
	s := &RemoteHostStream{
		sessionID: "sess-preconfig-avcc",
		frames:    make(chan RemoteHostFrame, 4),
		done:      make(chan struct{}),
	}
	defer s.finish(ErrRemoteHostStreamEnded)

	// 1. Initial stream.config announces iroh_rtp transport before AVCC is ready.
	s.applyConfig(RemoteHostStreamConfigMessage{
		Type:      "stream.config",
		SessionID: "sess-preconfig-avcc",
		Codec:     string(RemoteHostCodecHEVC),
		Transport: "ws_frames",
		FPS:       60,
	})

	// 2. Frame 1 (IDR keyframe) and Frame 2 (P-frame) arrive before AVCC config.
	// They must be buffered instead of delivered with empty AVCC.
	f1 := RemoteHostFrame{Data: []byte{1, 2, 3}, Codec: RemoteHostCodecHEVC, Keyframe: true, PTSMicros: 100}
	f2 := RemoteHostFrame{Data: []byte{4, 5, 6}, Codec: RemoteHostCodecHEVC, Keyframe: false, PTSMicros: 200}
	s.deliverFrame(f1)
	s.deliverFrame(f2)

	select {
	case got := <-s.frames:
		t.Fatalf("expected pre-AVCC video frame to wait for stream.config AVCC, got %+v", got)
	default:
	}

	// 3. Second stream.config delivers AVCC + dimensions; both buffered frames
	// must flush in order with dimensions filled in and Config().AVCC populated.
	s.applyConfig(RemoteHostStreamConfigMessage{
		Type:      "stream.config",
		SessionID: "sess-preconfig-avcc",
		Codec:     string(RemoteHostCodecHEVC),
		Transport: "ws_frames",
		Width:     1920,
		Height:    1080,
		FPS:       60,
		AVCC:      "AQIDBA==",
	})

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	got1, err := s.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame(1): %v", err)
	}
	got2, err := s.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame(2): %v", err)
	}
	if !got1.Keyframe || !bytes.Equal(got1.Data, f1.Data) || got1.Width != 1920 || got1.Height != 1080 {
		t.Fatalf("unexpected frame 1: %+v", got1)
	}
	if got2.Keyframe || !bytes.Equal(got2.Data, f2.Data) || got2.Width != 1920 || got2.Height != 1080 {
		t.Fatalf("unexpected frame 2: %+v", got2)
	}
	if s.Config().AVCC != "AQIDBA==" {
		t.Fatalf("expected Config().AVCC populated when ReadFrame returns, got %q", s.Config().AVCC)
	}
}

type shrinkingMTUConn struct {
	*pipeDgramConn
	maxDgram atomic.Int64
}

func (c *shrinkingMTUConn) MaxDatagramSize() (int, error) {
	return int(c.maxDgram.Load()), nil
}

func (c *shrinkingMTUConn) SendDatagram(data []byte) error {
	if len(data) > int(c.maxDgram.Load()) {
		return errors.New("datagram exceeds current path MTU")
	}
	return c.pipeDgramConn.SendDatagram(data)
}

func TestRemoteHostRTPSenderDynamicPMTUShrinkDoesNotKillStream(t *testing.T) {
	rawSrv, rawCli := newPipeDgramPair(nil)
	defer rawSrv.Close()
	defer rawCli.Close()

	srvConn := &shrinkingMTUConn{pipeDgramConn: rawSrv}
	srvConn.maxDgram.Store(1200)
	cliConn := &shrinkingMTUConn{pipeDgramConn: rawCli}
	cliConn.maxDgram.Store(1200)

	srvHub := newIrohDatagramHub(srvConn)
	cliHub := newIrohDatagramHub(cliConn)
	defer srvHub.Close()
	defer cliHub.Close()

	sender, err := newRemoteHostRTPSender(remoteHostRTPSenderConfig{
		SessionID:  "pmtu-shrink",
		Codec:      RemoteHostCodecH264,
		Hub:        srvHub,
		SessionTag: 0x4242,
		SSRC:       0x1111,
	})
	if err != nil {
		t.Fatalf("newRemoteHostRTPSender: %v", err)
	}
	defer sender.Close()

	recv, err := newRemoteHostRTPReceiver(remoteHostRTPReceiverConfig{
		SessionID:   "pmtu-shrink",
		Codec:       RemoteHostCodecH264,
		Hub:         cliHub,
		SessionTag:  sender.sessionTag,
		SSRC:        sender.ssrc,
		PayloadType: sender.pt,
		Width:       1920,
		Height:      1080,
	})
	if err != nil {
		t.Fatalf("newRemoteHostRTPReceiver: %v", err)
	}
	defer recv.Close()

	// Frame 1 at initial 1200-byte MTU succeeds.
	f1 := makeH264IDRFrame(3500)
	if err := sender.SendFrame(RemoteHostFrame{Codec: RemoteHostCodecH264, Keyframe: true, PTSMicros: 1_000_000, Data: f1}); err != nil {
		t.Fatalf("SendFrame(1) at 1200 MTU: %v", err)
	}
	select {
	case got1 := <-recv.Frames():
		if !bytes.Equal(got1.Data, f1) {
			t.Fatalf("ReadFrame(1): len=%d want=%d", len(got1.Data), len(f1))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for frame 1")
	}

	// Simulate sudden PMTU shrink (e.g. Wi-Fi -> cellular/VPN) from 1200 -> 700.
	srvConn.maxDgram.Store(700)
	cliConn.maxDgram.Store(700)

	// Frame 2 hits oversize on the first packet, adapts MTU without failing SendFrame.
	f2 := makeH264IDRFrame(3200)
	if err := sender.SendFrame(RemoteHostFrame{Codec: RemoteHostCodecH264, Keyframe: true, PTSMicros: 2_000_000, Data: f2}); err != nil {
		t.Fatalf("SendFrame(2) during PMTU shrink must not fail stream: %v", err)
	}

	// Frame 3 packetizes cleanly under the shrunk 700-byte MTU and arrives intact.
	f3 := makeH264IDRFrame(3000)
	if err := sender.SendFrame(RemoteHostFrame{Codec: RemoteHostCodecH264, Keyframe: true, PTSMicros: 3_000_000, Data: f3}); err != nil {
		t.Fatalf("SendFrame(3) after PMTU shrink: %v", err)
	}
	deadline := time.After(2 * time.Second)
	for {
		select {
		case got := <-recv.Frames():
			if bytes.Equal(got.Data, f3) {
				return
			}
		case <-deadline:
			t.Fatal("timed out waiting for frame 3 after PMTU shrink")
		}
	}
}

func TestRemoteHostRTPSenderDirectHighFPSNoPacerStall(t *testing.T) {
	srvConn, cliConn := newPipeDgramPair(nil)
	srvConn.in = make(chan []byte, 4096)
	cliConn.in = make(chan []byte, 4096)
	srvHub := newIrohDatagramHub(srvConn)
	cliHub := newIrohDatagramHub(cliConn)
	defer srvHub.Close()
	defer cliHub.Close()

	sender, err := newRemoteHostRTPSender(remoteHostRTPSenderConfig{
		SessionID: "sess-60fps",
		Codec:     RemoteHostCodecHEVC,
		Hub:       srvHub,
	})
	if err != nil {
		t.Fatalf("newRemoteHostRTPSender: %v", err)
	}
	defer sender.Close()

	recv, err := newRemoteHostRTPReceiver(remoteHostRTPReceiverConfig{
		SessionID:   "sess-60fps",
		Codec:       RemoteHostCodecHEVC,
		Hub:         cliHub,
		SessionTag:  sender.sessionTag,
		SSRC:        sender.ssrc,
		PayloadType: sender.pt,
		Width:       1920,
		Height:      1080,
	})
	if err != nil {
		t.Fatalf("newRemoteHostRTPReceiver: %v", err)
	}
	defer recv.Close()

	// Build a realistic 18 KB HEVC non-IDR P-frame (~16 RTP packets @ 1180 MTU).
	// Previously, pacing every 4 packets slept 4x per frame (~8-16ms/frame),
	// capping 60fps direct links well below 60fps.
	pFrame := make([]byte, 4+18*1024)
	binary.BigEndian.PutUint32(pFrame[:4], uint32(18*1024))
	pFrame[4] = byte(1 << 1) // HEVC TRAIL_R (non-IDR P-slice)
	pFrame[5] = 1
	for i := 6; i < len(pFrame); i++ {
		pFrame[i] = byte(i*31 + 7)
	}

	const totalFrames = 60
	received := make(chan int, 1)
	go func() {
		count := 0
		timeout := time.After(3 * time.Second)
		for count < totalFrames {
			select {
			case f := <-recv.Frames():
				if len(f.Data) == len(pFrame) {
					count++
				}
			case <-timeout:
				received <- count
				return
			}
		}
		received <- count
	}()

	start := time.Now()
	for i := 0; i < totalFrames; i++ {
		if err := sender.SendFrame(RemoteHostFrame{
			Codec:     RemoteHostCodecHEVC,
			Keyframe:  false,
			PTSMicros: int64(i+1) * 16_667,
			Data:      pFrame,
		}); err != nil {
			t.Fatalf("SendFrame(%d): %v", i, err)
		}
	}
	sendElapsed := time.Since(start)
	if sendElapsed > 350*time.Millisecond {
		t.Fatalf("60 direct 18KB P-frames took %v to send (expected <350ms without pacer stalls)", sendElapsed)
	}
	if got := <-received; got != totalFrames {
		t.Fatalf("received %d/%d frames", got, totalFrames)
	}
}

func TestRemoteHostFECDecoderIdleZeroAlloc(t *testing.T) {
	dec := newRemoteHostFECDecoder()
	pkt := make([]byte, 1200)
	// Warm the 512-slot ring once so backing slices are allocated.
	for i := 0; i < 512; i++ {
		dec.RecordRTP(uint16(i), pkt)
	}
	seq := uint16(512)
	allocs := testing.AllocsPerRun(200, func() {
		if rec := dec.RecordRTP(seq, pkt); len(rec) != 0 {
			t.Fatalf("unexpected recovery with 0 FEC packets")
		}
		seq++
	})
	if allocs > 0 {
		t.Fatalf("RecordRTP with no active FEC allocated %.1f times/op, want 0", allocs)
	}
}

func TestRemoteHostStreamEnqueueOverflowDropsToNextIDR(t *testing.T) {
	s := &RemoteHostStream{
		frames: make(chan RemoteHostFrame, 2),
		done:   make(chan struct{}),
	}
	defer close(s.done)

	// Fill buffer with 2 valid frames.
	s.enqueueFrame(RemoteHostFrame{Codec: RemoteHostCodecH264, Keyframe: true, PTSMicros: 1, Data: []byte{1}})
	s.enqueueFrame(RemoteHostFrame{Codec: RemoteHostCodecH264, Keyframe: false, PTSMicros: 2, Data: []byte{2}})
	// 3rd P-frame overflows -> must enter dropWaitIDR instead of evicting frame 1 mid-GOP.
	s.enqueueFrame(RemoteHostFrame{Codec: RemoteHostCodecH264, Keyframe: false, PTSMicros: 3, Data: []byte{3}})
	if !s.dropWaitIDR.Load() {
		t.Fatal("expected dropWaitIDR=true after P-frame overflow")
	}
	// Drain one slot: subsequent P-frame must still be skipped until next IDR.
	<-s.frames
	s.enqueueFrame(RemoteHostFrame{Codec: RemoteHostCodecH264, Keyframe: false, PTSMicros: 4, Data: []byte{4}})
	if len(s.frames) != 1 {
		t.Fatalf("expected orphan P-frame to be skipped while waiting for IDR, got len=%d", len(s.frames))
	}
	// Fresh IDR clears dropWaitIDR, flushes stale backlog, and lands at the front.
	s.enqueueFrame(RemoteHostFrame{Codec: RemoteHostCodecH264, Keyframe: true, PTSMicros: 5, Data: []byte{5}})
	if s.dropWaitIDR.Load() {
		t.Fatal("expected dropWaitIDR=false after IDR arrived")
	}
	got := <-s.frames
	if !got.Keyframe || got.PTSMicros != 5 {
		t.Fatalf("expected fresh IDR (pts=5) at front, got keyframe=%v pts=%d", got.Keyframe, got.PTSMicros)
	}
}

func TestRemoteHostViewerSendFrameOverflowRequestsKeyframeAndReleasesQBytes(t *testing.T) {
	env := newRemoteHostTestEnv(t, true)
	env.addDevice("dev-overflow", "Viewer", true, false)
	subj := env.desktop(env.mgr, "dev-overflow")
	res, err := env.mgr.StartCapture(context.Background(), subj, RemoteHostCaptureOptions{
		Target: RemoteHostTarget{Kind: "display", DisplayID: 1},
		Mode:   RemoteHostCaptureLive,
		Codec:  RemoteHostCodecH264,
	})
	if err != nil {
		t.Fatalf("StartCapture: %v", err)
	}

	viewer := newRemoteHostViewer(env.mgr, res.SessionID, subj, nil)
	viewer.SendFrame(RemoteHostFrame{Codec: RemoteHostCodecH264, Keyframe: true, PTSMicros: 1, Data: make([]byte, 100)})
	for i := 0; i < cap(viewer.q)-1; i++ {
		viewer.SendFrame(RemoteHostFrame{Codec: RemoteHostCodecH264, Keyframe: false, PTSMicros: int64(i + 2), Data: make([]byte, 100)})
	}
	if len(viewer.q) != cap(viewer.q) {
		t.Fatalf("expected viewer queue full (%d), got %d", cap(viewer.q), len(viewer.q))
	}

	// Overflowing with one more P-frame must pop an old frame (decrementing qBytes),
	// arm waitIDR, and ask backend for a fresh keyframe.
	wantLen := cap(viewer.q) - 1
	wantBytes := int64(wantLen * 100)
	viewer.SendFrame(RemoteHostFrame{Codec: RemoteHostCodecH264, Keyframe: false, PTSMicros: 99, Data: make([]byte, 100)})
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
	viewer.SendFrame(RemoteHostFrame{Codec: RemoteHostCodecH264, Keyframe: false, PTSMicros: 100, Data: make([]byte, remoteHostStreamQueueBytes+1)})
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
	viewer.SendFrame(RemoteHostFrame{Codec: RemoteHostCodecH264, Keyframe: true, PTSMicros: 100, Data: make([]byte, 64)})
	viewer.mu.Lock()
	gotBytes = viewer.qBytes
	waitIDR = viewer.waitIDR
	viewer.mu.Unlock()
	if gotBytes != 64 || waitIDR || len(viewer.q) != 1 {
		t.Fatalf("expected IDR queued cleanly (len=1 qBytes=64 waitIDR=false), got len=%d qBytes=%d waitIDR=%v", len(viewer.q), gotBytes, waitIDR)
	}
}

func TestRemoteHostStreamSendInputAsyncCoalescesScrollAndProtectsKeyUp(t *testing.T) {
	cConn, sConn := net.Pipe()
	defer cConn.Close()
	defer sConn.Close()

	cWS := newWSConn(cConn, bufio.NewReader(cConn), true, RemoteHostProtocol, false, 1<<20, Principal{})
	sWS := newWSConn(sConn, bufio.NewReader(sConn), false, RemoteHostProtocol, false, 1<<20, Principal{})

	stream := &RemoteHostStream{
		ws:        cWS,
		sessionID: "sess-input-coalesce",
		reasm:     NewRemoteHostFrameReassembler("sess-input-coalesce"),
		frames:    make(chan RemoteHostFrame, 4),
		done:      make(chan struct{}),
		inputSender: remoteHostInputSender{
			inputWake: make(chan struct{}, 1),
		},
	}

	// 1. Two trailing smooth scrolls coalesce into one queued batch with summed deltas.
	stream.SendInputAsync("lease-1", []RemoteHostInputEvent{{Kind: "scroll", DisplayID: 1, DeltaY: -10, Precise: true, ScrollPhase: "changed"}})
	stream.SendInputAsync("lease-1", []RemoteHostInputEvent{{Kind: "scroll", DisplayID: 1, DeltaY: -15, Precise: true, ScrollPhase: "changed"}})
	stream.inputSender.inputMu.Lock()
	if len(stream.inputSender.inputQueue) != 1 {
		stream.inputSender.inputMu.Unlock()
		t.Fatalf("expected 1 coalesced scroll batch, got %d", len(stream.inputSender.inputQueue))
	}
	if dy := stream.inputSender.inputQueue[0].events[0].DeltaY; dy != -25 {
		stream.inputSender.inputMu.Unlock()
		t.Fatalf("expected coalesced scroll deltaY=-25, got %v", dy)
	}
	// Fill queue to cap=64 with non-replaceable mouse_down entries after the leading scroll.
	for i := 1; i < 64; i++ {
		stream.inputSender.inputQueue = append(stream.inputSender.inputQueue, remoteHostInputBatch{
			leaseID: "lease-1",
			events:  []RemoteHostInputEvent{{Kind: "mouse_down", DisplayID: 1, Button: "left", Clicks: 1}},
		})
	}
	stream.inputSender.inputMu.Unlock()

	// 2. Sending key_up at cap=64 must evict the replaceable scroll batch (keeping len=64) instead of dropping key_up.
	stream.SendInputAsync("lease-1", []RemoteHostInputEvent{{Kind: "key_up", DisplayID: 1, HasKeyCode: true, KeyCode: 9}})
	stream.inputSender.inputMu.Lock()
	qLen := len(stream.inputSender.inputQueue)
	tailKind := stream.inputSender.inputQueue[qLen-1].events[0].Kind
	// Fill all remaining slots with non-replaceable key_down and verify a subsequent key_up still fits (<64+32).
	for i := range stream.inputSender.inputQueue {
		stream.inputSender.inputQueue[i].events[0].Kind = "key_down"
	}
	stream.inputSender.inputMu.Unlock()
	if qLen != 64 || tailKind != "key_up" {
		t.Fatalf("expected key_up to evict replaceable scroll (len=64, tail=key_up), got len=%d tail=%q", qLen, tailKind)
	}

	stream.SendInputAsync("lease-1", []RemoteHostInputEvent{{Kind: "key_up", DisplayID: 1, HasKeyCode: true, KeyCode: 11}})
	stream.inputSender.inputMu.Lock()
	qLen2 := len(stream.inputSender.inputQueue)
	tailEv := stream.inputSender.inputQueue[qLen2-1].events[0]
	// Reset queue to two small batches so inputLoop merges them into one WS write.
	stream.inputSender.inputQueue = []remoteHostInputBatch{
		{leaseID: "lease-1", events: []RemoteHostInputEvent{{Kind: "key_down", DisplayID: 1, HasKeyCode: true, KeyCode: 0}}},
		{leaseID: "lease-1", events: []RemoteHostInputEvent{{Kind: "key_up", DisplayID: 1, HasKeyCode: true, KeyCode: 0}}},
	}
	stream.inputSender.inputMu.Unlock()
	if qLen2 != 65 || tailEv.Kind != "key_up" || tailEv.KeyCode != 11 {
		t.Fatalf("expected critical key_up preserved past soft cap, got len=%d ev=%+v", qLen2, tailEv)
	}

	go stream.inputLoop()
	defer stream.Close()

	_, raw, err := sWS.ReadMessage()
	if err != nil {
		t.Fatalf("ReadMessage: %v", err)
	}
	var msg struct {
		Type   string                 `json:"type"`
		Events []RemoteHostInputEvent `json:"events"`
	}
	if err := json.Unmarshal(raw, &msg); err != nil {
		t.Fatalf("unmarshal input msg: %v", err)
	}
	if msg.Type != "input" || len(msg.Events) != 2 || msg.Events[0].Kind != "key_down" || msg.Events[1].Kind != "key_up" {
		t.Fatalf("expected merged 2-event input batch, got %+v", msg)
	}
}

func TestRemoteHostRTPReassemblerMemoizesKeyframeAndExpiresStaleFEC(t *testing.T) {
	// 1. Keyframe bucket memoization during findCompleteKeyframeIndex + fast-forward.
	r := newRemoteHostRTPReassembler(RemoteHostCodecH264)
	kfPayload := makeH264IDRFrame(2600)
	pay := newRemoteHostRTPPayloader(RemoteHostCodecH264)
	pkts := pay.Packetize(1100, kfPayload)
	if len(pkts) < 2 {
		t.Fatalf("expected fragmented H264 IDR frame, got %d pkts", len(pkts))
	}
	b := &rtpFrameBucket{
		timestamp: 9000,
		firstSeen: time.Now(),
		packets:   make(map[uint16]*rtp.Packet, len(pkts)),
		hasMinSeq: true,
		minSeq:    100,
		hasMarker: true,
		markerSeq: uint16(100 + len(pkts) - 1),
	}
	for i, pl := range pkts {
		seq := uint16(100 + i)
		b.packets[seq] = &rtp.Packet{
			Header:  rtp.Header{SequenceNumber: seq, Timestamp: 9000, Marker: i == len(pkts)-1},
			Payload: pl,
		}
	}
	r.buckets[9000] = b
	sorted := []uint32{9000}
	if idx := r.findCompleteKeyframeIndex(sorted, 0); idx != 0 {
		t.Fatalf("expected keyframe bucket index 0, got %d", idx)
	}
	if !b.hasCachedFrame || !b.cachedValid || !b.cachedFrame.Keyframe || b.cachedForCount != len(b.packets) {
		t.Fatalf("expected keyframe assembly cached on bucket, got cached=%v valid=%v kf=%v count=%d",
			b.hasCachedFrame, b.cachedValid, b.cachedFrame.Keyframe, b.cachedForCount)
	}
	// Calling again must hit cache with identical result.
	if idx := r.findCompleteKeyframeIndex(sorted, 0); idx != 0 {
		t.Fatalf("expected memoized keyframe bucket index 0, got %d", idx)
	}

	// 2. Stale FEC entries older than 128 packets behind maxSeq must expire cleanly.
	fecDec := newRemoteHostFECDecoder()
	var fecPkt [remoteHostFECHeaderSize + 8]byte
	binary.BigEndian.PutUint16(fecPkt[0:2], 10)
	fecPkt[2] = 4 // count
	fecPkt[3] = 0 // parityRow
	binary.BigEndian.PutUint16(fecPkt[4:6], 8)
	fecPkt[6] = 0xAA
	_ = fecDec.PushFEC(fecPkt[:])
	if fecDec.activeFECCount != 1 {
		t.Fatalf("expected activeFECCount=1 after PushFEC, got %d", fecDec.activeFECCount)
	}
	// Advance RTP sequence well past 10+4+128 to trigger stale FEC cleanup.
	_ = fecDec.RecordRTP(300, []byte{0x80, 96, 1, 44, 0, 0, 0, 1, 0, 0, 0, 1})
	if fecDec.activeFECCount != 0 {
		t.Fatalf("expected stale FEC entry expired (activeFECCount=0), got %d", fecDec.activeFECCount)
	}
}

func TestRemoteHostRTPSenderGCCRoutesThroughBudgetAndResetsNACKWindow(t *testing.T) {
	aConn, bConn := newPipeDgramPair(nil)
	defer aConn.Close()
	defer bConn.Close()
	hubA := newIrohDatagramHub(aConn)
	hubB := newIrohDatagramHub(bConn)
	defer hubA.Close()
	defer hubB.Close()

	var lastBps atomic.Int64
	sender, err := newRemoteHostRTPSender(remoteHostRTPSenderConfig{
		SessionID:  "gcc-budget-test",
		Codec:      RemoteHostCodecH264,
		Hub:        hubA,
		SessionTag: 0xCAFE,
		SSRC:       4321,
		OnBitrate: func(bps int) {
			lastBps.Store(int64(bps))
		},
	})
	if err != nil {
		t.Fatalf("newRemoteHostRTPSender: %v", err)
	}
	defer sender.Close()

	sender.applyGCCBitrate(4_000_000)
	gotBps := int(lastBps.Load())
	if gotBps <= 0 || gotBps != sender.budget.Last().VideoBitrateBps {
		t.Fatalf("expected applyGCCBitrate to route through budget (got %d vs budget %d)", gotBps, sender.budget.Last().VideoBitrateBps)
	}

	// NACK loss window must reset counters once sentInWindow >= 8 so loss ratio reflects delta intervals.
	sender.mu.Lock()
	sender.sentInWindow = 20
	sender.mu.Unlock()
	sender.recordNACKLoss(&rtcp.TransportLayerNack{
		MediaSSRC: 4321,
		Nacks:     []rtcp.NackPair{{PacketID: 1}},
	})
	sender.mu.Lock()
	remSent := sender.sentInWindow
	remNack := sender.nackInWindow
	sender.mu.Unlock()
	if remSent != 0 || remNack != 0 {
		t.Fatalf("expected recordNACKLoss to reset delta window counters, got sent=%d nack=%d", remSent, remNack)
	}
}
