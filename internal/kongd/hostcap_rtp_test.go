//go:build !ios && !android

package kongd

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"iter"
	"log"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/irohp2p"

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

func TestHostCapRTPH264AndHEVCRoundTrip(t *testing.T) {
	cases := []struct {
		name  string
		codec HostCapCodec
		frame []byte
	}{
		{"h264_fragmented_idr", HostCapCodecH264, makeH264IDRFrame(4200)},
		{"hevc_fragmented_idr", HostCapCodecHEVC, makeHEVCIDRFrame(4500)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pl := newHostCapRTPPayloader(tc.codec)
			pkts := pl.Packetize(1000, tc.frame)
			if len(pkts) < 4 {
				t.Fatalf("expected fragmented frame (>=4 packets), got %d", len(pkts))
			}

			// Deliver packets out-of-order to verify sequence reassembly.
			reasm := newHostCapRTPReassembler(tc.codec)
			order := []int{0, 2, 1}
			for i := 3; i < len(pkts); i++ {
				order = append(order, i)
			}
			var got []HostCapFrame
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

func TestHostCapPionNACKAndPLIOverLossyDatagramHub(t *testing.T) {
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
	sender, err := newHostCapRTPSender(hostCapRTPSenderConfig{
		SessionID:  "hcs_nack",
		Codec:      HostCapCodecHEVC,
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
		t.Fatalf("newHostCapRTPSender: %v", err)
	}
	defer sender.Close()

	recv, err := newHostCapRTPReceiver(hostCapRTPReceiverConfig{
		SessionID:   "hcs_nack",
		Codec:       HostCapCodecHEVC,
		Hub:         cliHub,
		SessionTag:  sender.sessionTag,
		SSRC:        sender.ssrc,
		PayloadType: sender.pt,
		Width:       1920,
		Height:      1080,
	})
	if err != nil {
		t.Fatalf("newHostCapRTPReceiver: %v", err)
	}
	defer recv.Close()

	// Send a multi-packet HEVC IDR frame; packet #2 is dropped, NACK must
	// recover it within ~100ms without dropping the frame!
	want := makeHEVCIDRFrame(4500)
	if err := sender.SendFrame(HostCapFrame{
		Data:      want,
		Codec:     HostCapCodecHEVC,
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
		if !got.Keyframe || got.Codec != HostCapCodecHEVC {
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

type fakeVideoHostCapBackend struct {
	fakeHostCapBackend
	frames      []HostCapFrame
	bitrates    chan int
	clipMu      sync.Mutex
	clipCount   int64
	clipText    string
	cursorShape string
}

func (f *fakeVideoHostCapBackend) GetClipboard(_ context.Context, lastChangeCount int64) (HostCapClipboardSnapshot, error) {
	f.clipMu.Lock()
	defer f.clipMu.Unlock()
	if lastChangeCount >= 0 && f.clipCount == lastChangeCount {
		return HostCapClipboardSnapshot{ChangeCount: f.clipCount, Changed: false}, nil
	}
	return HostCapClipboardSnapshot{ChangeCount: f.clipCount, Changed: true, Text: f.clipText}, nil
}

func (f *fakeVideoHostCapBackend) SetClipboard(_ context.Context, text string) error {
	f.clipMu.Lock()
	f.clipCount++
	f.clipText = text
	f.clipMu.Unlock()
	return nil
}

func (f *fakeVideoHostCapBackend) CursorShape(_ context.Context) (string, error) {
	f.clipMu.Lock()
	defer f.clipMu.Unlock()
	if f.cursorShape == "" {
		return "default", nil
	}
	return f.cursorShape, nil
}

func (f *fakeVideoHostCapBackend) Capture(ctx context.Context, _ string, opts HostCapCaptureOptions) iter.Seq2[HostCapFrame, error] {
	return func(yield func(HostCapFrame, error) bool) {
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

func (f *fakeVideoHostCapBackend) SetBitrate(_ context.Context, _ string, bps int) error {
	if f.bitrates != nil {
		select {
		case f.bitrates <- bps:
		default:
		}
	}
	return nil
}

func TestHostCapStreamEndToEndOverIrohQUICDatagrams(t *testing.T) {
	if _, err := irohp2p.NewEndpoint(); errors.Is(err, errors.ErrUnsupported) {
		t.Skip("irohp2p native module not available on this host")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	stateDir := t.TempDir()
	frame1 := makeHEVCIDRFrame(4000)
	frame2 := makeHEVCIDRFrame(3200)
	fakeHVCC := []byte{1, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0xff, 0}

	backend := &fakeVideoHostCapBackend{
		fakeHostCapBackend: fakeHostCapBackend{
			displays: []HostCapDisplay{{ID: 1, Width: 1920, Height: 1080, Scale: 2, IsMain: true}},
		},
		frames: []HostCapFrame{
			{Data: frame1, Codec: HostCapCodecHEVC, Keyframe: true, Width: 1920, Height: 1080, PTSMicros: 1_000_000, AVCC: fakeHVCC},
			{Data: frame2, Codec: HostCapCodecHEVC, Keyframe: true, Width: 1920, Height: 1080, PTSMicros: 1_033_333},
		},
		bitrates: make(chan int, 8),
	}

	srv, err := NewServer(Config{
		StateDir:                stateDir,
		ServerUI:                true,
		IrohP2PEnabled:          true,
		IrohDisableDefaultRelay: true,
		IrohDisableDiscovery:    true,
		HostCapEnv: &HostCapEnvironment{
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
	srv.hostcap.SetIndicatorReady(true, &fakeIndicator{})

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
		irohInfo = srv.p2p.IrohInfo()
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
	tok, summary, err := srv.pairing.mint("Test-iPad")
	if err != nil {
		t.Fatalf("mint: %v", err)
	}
	if _, ok, err := srv.pairing.setDesktopPermissions(summary.ID, true, true); err != nil || !ok {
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
				DirectAddrs: irohInfo.DirectAddrs,
			})
		},
	})
	if err != nil {
		t.Fatalf("ConnectControl over Iroh P2P: %v", err)
	}
	defer client.Close(context.Background())

	if !client.SupportsFeature(FeatureHostCapHEVCV1) || !client.SupportsFeature(FeatureHostCapIrohRTPV1) {
		t.Fatalf("expected server to advertise HEVC and Iroh RTP features")
	}

	var startRes HostCapStartResult
	if _, err := client.Call(ctx, "hostcap.capture.start", HostCapCaptureOptions{
		Target: HostCapTarget{Kind: "display", DisplayID: 1},
		Mode:   HostCapCaptureLive,
		Codec:  HostCapCodecHEVC,
	}, &startRes); err != nil {
		t.Fatalf("hostcap.capture.start: %v", err)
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
	if got1.Codec != HostCapCodecHEVC || !got1.Keyframe {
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
	if _, err := client.Call(ctx, "hostcap.control.acquire", map[string]any{"session_id": startRes.SessionID}, &leaseRes); err != nil {
		t.Fatalf("hostcap.control.acquire: %v", err)
	}
	if err := stream.SendInput(leaseRes.LeaseID, []HostCapInputEvent{{Kind: "mouse_down", DisplayID: 1, X: 0.5, Y: 0.5, Button: "left", Clicks: 2}}); err != nil {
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
