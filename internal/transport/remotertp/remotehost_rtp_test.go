//go:build !ios && !android

package remotertp

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"kong/internal/kongproto"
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
		codec kongproto.RemoteHostCodec
		frame []byte
	}{
		{"h264_fragmented_idr", kongproto.RemoteHostCodecH264, makeH264IDRFrame(4200)},
		{"hevc_fragmented_idr", kongproto.RemoteHostCodecHEVC, makeHEVCIDRFrame(4500)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pl := NewRemoteHostRTPPayloader(tc.codec)
			pkts := pl.Packetize(1000, tc.frame)
			if len(pkts) < 4 {
				t.Fatalf("expected fragmented frame (>=4 packets), got %d", len(pkts))
			}

			// Deliver packets out-of-order to verify sequence reassembly.
			reasm := NewRemoteHostRTPReassembler(tc.codec)
			order := []int{0, 2, 1}
			for i := 3; i < len(pkts); i++ {
				order = append(order, i)
			}
			var got []kongproto.RemoteHostFrame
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
		if len(raw) > kongproto.IrohDgramHeaderSize && raw[0] == kongproto.IrohDgramMagic && raw[1] == kongproto.IrohDgramKindRTP {
			if rtpSeen.Add(1) == 2 {
				return true
			}
		}
		return false
	}

	srvConn, cliConn := newPipeDgramPair(dropOnce)
	defer srvConn.Close()
	defer cliConn.Close()

	srvHub := newTestDgramHub(srvConn)
	cliHub := newTestDgramHub(cliConn)
	defer srvHub.Close()
	defer cliHub.Close()

	pliCh := make(chan struct{}, 4)
	sender, err := NewRemoteHostRTPSender(RemoteHostRTPSenderConfig{
		SessionID:  "rhs_nack",
		Codec:      kongproto.RemoteHostCodecHEVC,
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

	recv, err := NewRemoteHostRTPReceiver(RemoteHostRTPReceiverConfig{
		SessionID:   "rhs_nack",
		Codec:       kongproto.RemoteHostCodecHEVC,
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
	if err := sender.SendFrame(kongproto.RemoteHostFrame{
		Data:      want,
		Codec:     kongproto.RemoteHostCodecHEVC,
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
		if !got.Keyframe || got.Codec != kongproto.RemoteHostCodecHEVC {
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
		dec := NewRemoteHostFECDecoder()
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
	r := NewRemoteHostRTPReassembler(kongproto.RemoteHostCodecHEVC)
	r.SetRTT(5 * time.Millisecond)
	if r.maxFrameWait != RemoteHostRTPMinFrameWait || r.maxBuckets < RemoteHostRTPMinBuckets || r.maxBuckets > 10 {
		t.Fatalf("low RTT should use compact bounds, got wait=%v buckets=%d", r.maxFrameWait, r.maxBuckets)
	}
	r.SetRTT(400 * time.Millisecond)
	if r.maxFrameWait != 1000*time.Millisecond || r.maxBuckets < 60 {
		t.Fatalf("400ms RTT should expand wait budget to 1000ms, got wait=%v buckets=%d", r.maxFrameWait, r.maxBuckets)
	}
	r.SetRTT(700 * time.Millisecond)
	if r.maxFrameWait != RemoteHostRTPMaxFrameWaitCap || r.maxBuckets != RemoteHostRTPMaxBucketsCap {
		t.Fatalf("700ms relay RTT should clamp at cap, got wait=%v buckets=%d", r.maxFrameWait, r.maxBuckets)
	}
}

func TestRemoteHostFastMouseMoveDatagramRoundTrip(t *testing.T) {
	raw := EncodeFastMouseMoveDatagram(42, 7, 0.375, 0.8125, []string{"cmd", "shift"})
	if len(raw) != FastMouseMoveDatagramSize {
		t.Fatalf("unexpected datagram size %d", len(raw))
	}
	seq, ev, ok := DecodeFastMouseMoveDatagram(raw)
	if !ok || seq != 42 || ev.Kind != "mouse_move" || ev.DisplayID != 7 || ev.X != 0.375 || ev.Y != 0.8125 {
		t.Fatalf("unexpected decoded move: ok=%v seq=%d ev=%+v", ok, seq, ev)
	}
	if len(ev.Modifiers) != 2 || ev.Modifiers[0] != "cmd" || ev.Modifiers[1] != "shift" {
		t.Fatalf("unexpected modifiers: %v", ev.Modifiers)
	}
	// Out-of-range coordinates must be rejected.
	bad := EncodeFastMouseMoveDatagram(43, 7, 1.5, 0.2, nil)
	if _, _, ok := DecodeFastMouseMoveDatagram(bad); ok {
		t.Fatal("expected out-of-range mouse_move datagram to be rejected")
	}
}

func TestRemoteHostRTPKeyframeFastForwardEviction(t *testing.T) {
	r := NewRemoteHostRTPReassembler(kongproto.RemoteHostCodecH264)
	r.SetRTT(400 * time.Millisecond) // 700ms wait budget

	makePFrame := func(n int) []byte {
		nal := make([]byte, n)
		nal[0] = 0x41 // non-IDR slice
		return makeAVCCSample(nal)
	}

	// Frame 1 (complete P-frame, seq 10, ts 9000) establishes nextStartSeq=11.
	f1 := makePFrame(64)
	p := NewRemoteHostRTPPayloader(kongproto.RemoteHostCodecH264)
	pl1 := p.Packetize(1100, f1)
	frames, _ := r.Push(&rtp.Packet{
		Header:  rtp.Header{Version: 2, PayloadType: RemoteHostPayloadTypeH264, SequenceNumber: 10, Timestamp: 9000, SSRC: 1, Marker: true},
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
		Header:  rtp.Header{Version: 2, PayloadType: RemoteHostPayloadTypeH264, SequenceNumber: 12, Timestamp: 12000, SSRC: 1, Marker: true},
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
		Header:  rtp.Header{Version: 2, PayloadType: RemoteHostPayloadTypeH264, SequenceNumber: 13, Timestamp: 15000, SSRC: 1, Marker: true},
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
	hubA := newTestDgramHub(aConn)
	hubB := newTestDgramHub(bConn)
	defer hubA.Close()
	defer hubB.Close()

	var fecMu sync.Mutex
	var fecPackets [][]byte
	unreg := hubB.Register(0xBEEF, func(kind byte, payload []byte) {
		if kind == kongproto.IrohDgramKindFEC {
			fecMu.Lock()
			fecPackets = append(fecPackets, append([]byte(nil), payload...))
			fecMu.Unlock()
		}
	})
	defer unreg()

	sender, err := NewRemoteHostRTPSender(RemoteHostRTPSenderConfig{
		SessionID:  "fec-mtu-test",
		Codec:      kongproto.RemoteHostCodecH264,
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
	bigFrame := kongproto.RemoteHostFrame{
		Data:      makeH264IDRFrame(8000),
		Codec:     kongproto.RemoteHostCodecH264,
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
		return len(raw) > kongproto.IrohDgramHeaderSize && raw[1] == kongproto.IrohDgramKindRTCP
	}

	hubA := newTestDgramHub(aConn)
	hubB := newTestDgramHub(bConn)
	defer hubA.Close()
	defer hubB.Close()

	var preMu sync.Mutex
	var preDgrams []RemoteHostBufferedDatagram
	var rtpIdx int
	unreg := hubB.Register(0xCAFE, func(kind byte, payload []byte) {
		preMu.Lock()
		defer preMu.Unlock()
		if kind == kongproto.IrohDgramKindRTP {
			rtpIdx++
			if rtpIdx == 2 {
				// Simulate losing packet #2 of the initial IDR keyframe before stream.config arrives.
				return
			}
		}
		preDgrams = append(preDgrams, RemoteHostBufferedDatagram{
			Kind:    kind,
			Payload: append([]byte(nil), payload...),
		})
	})

	sender, err := NewRemoteHostRTPSender(RemoteHostRTPSenderConfig{
		SessionID:  "early-fec-test",
		Codec:      kongproto.RemoteHostCodecHEVC,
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
	if err := sender.SendFrame(kongproto.RemoteHostFrame{
		Data:      want,
		Codec:     kongproto.RemoteHostCodecHEVC,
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

	recv, err := NewRemoteHostRTPReceiver(RemoteHostRTPReceiverConfig{
		SessionID:   "early-fec-test",
		Codec:       kongproto.RemoteHostCodecHEVC,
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
	buffered := append([]RemoteHostBufferedDatagram(nil), preDgrams...)
	preMu.Unlock()
	for _, dg := range buffered {
		recv.IngestDatagram(dg.Kind, dg.Payload)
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

type testDgramConn interface {
	SendDatagram([]byte) error
	ReadDatagram(context.Context) ([]byte, error)
	MaxDatagramSize() (int, error)
}

type testDgramHub struct {
	conn     testDgramConn
	mu       sync.Mutex
	handlers map[uint32]func(kind byte, payload []byte)
	cancel   context.CancelFunc
	closed   bool
}

func newTestDgramHub(conn testDgramConn) *testDgramHub {
	return &testDgramHub{
		conn:     conn,
		handlers: make(map[uint32]func(kind byte, payload []byte)),
	}
}

func (h *testDgramHub) Register(tag uint32, fn func(kind byte, payload []byte)) func() {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return func() {}
	}
	h.handlers[tag] = fn
	if h.cancel == nil {
		ctx, cancel := context.WithCancel(context.Background())
		h.cancel = cancel
		go func() {
			for {
				raw, err := h.conn.ReadDatagram(ctx)
				if err != nil {
					return
				}
				if len(raw) <= kongproto.IrohDgramHeaderSize || raw[0] != kongproto.IrohDgramMagic {
					continue
				}
				rTag := binary.BigEndian.Uint32(raw[2:6])
				h.mu.Lock()
				cb := h.handlers[rTag]
				h.mu.Unlock()
				if cb != nil {
					cb(raw[1], raw[kongproto.IrohDgramHeaderSize:])
				}
			}
		}()
	}
	h.mu.Unlock()
	return func() {
		h.mu.Lock()
		delete(h.handlers, tag)
		h.mu.Unlock()
	}
}

func (h *testDgramHub) Send(tag uint32, kind byte, payload []byte) error {
	buf := make([]byte, kongproto.IrohDgramHeaderSize+len(payload))
	buf[0] = kongproto.IrohDgramMagic
	buf[1] = kind
	binary.BigEndian.PutUint32(buf[2:6], tag)
	copy(buf[kongproto.IrohDgramHeaderSize:], payload)
	return h.conn.SendDatagram(buf)
}

func (h *testDgramHub) MaxPayloadSize() int {
	n, err := h.conn.MaxDatagramSize()
	if err != nil || n <= kongproto.IrohDgramHeaderSize {
		return 1200 - kongproto.IrohDgramHeaderSize
	}
	return n - kongproto.IrohDgramHeaderSize
}

func (h *testDgramHub) Close() {
	h.mu.Lock()
	h.closed = true
	cancel := h.cancel
	h.cancel = nil
	clear(h.handlers)
	h.mu.Unlock()
	if cancel != nil {
		cancel()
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

	srvHub := newTestDgramHub(srvConn)
	cliHub := newTestDgramHub(cliConn)
	defer srvHub.Close()
	defer cliHub.Close()

	sender, err := NewRemoteHostRTPSender(RemoteHostRTPSenderConfig{
		SessionID:  "pmtu-shrink",
		Codec:      kongproto.RemoteHostCodecH264,
		Hub:        srvHub,
		SessionTag: 0x4242,
		SSRC:       0x1111,
	})
	if err != nil {
		t.Fatalf("newRemoteHostRTPSender: %v", err)
	}
	defer sender.Close()

	recv, err := NewRemoteHostRTPReceiver(RemoteHostRTPReceiverConfig{
		SessionID:   "pmtu-shrink",
		Codec:       kongproto.RemoteHostCodecH264,
		Hub:         cliHub,
		SessionTag:  sender.SessionTag(),
		SSRC:        sender.SSRC(),
		PayloadType: sender.PayloadType(),
		Width:       1920,
		Height:      1080,
	})
	if err != nil {
		t.Fatalf("newRemoteHostRTPReceiver: %v", err)
	}
	defer recv.Close()

	// Frame 1 at initial 1200-byte MTU succeeds.
	f1 := makeH264IDRFrame(3500)
	if err := sender.SendFrame(kongproto.RemoteHostFrame{Codec: kongproto.RemoteHostCodecH264, Keyframe: true, PTSMicros: 1_000_000, Data: f1}); err != nil {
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
	if err := sender.SendFrame(kongproto.RemoteHostFrame{Codec: kongproto.RemoteHostCodecH264, Keyframe: true, PTSMicros: 2_000_000, Data: f2}); err != nil {
		t.Fatalf("SendFrame(2) during PMTU shrink must not fail stream: %v", err)
	}

	// Frame 3 packetizes cleanly under the shrunk 700-byte MTU and arrives intact.
	f3 := makeH264IDRFrame(3000)
	if err := sender.SendFrame(kongproto.RemoteHostFrame{Codec: kongproto.RemoteHostCodecH264, Keyframe: true, PTSMicros: 3_000_000, Data: f3}); err != nil {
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
	srvHub := newTestDgramHub(srvConn)
	cliHub := newTestDgramHub(cliConn)
	defer srvHub.Close()
	defer cliHub.Close()

	sender, err := NewRemoteHostRTPSender(RemoteHostRTPSenderConfig{
		SessionID: "sess-60fps",
		Codec:     kongproto.RemoteHostCodecHEVC,
		Hub:       srvHub,
	})
	if err != nil {
		t.Fatalf("newRemoteHostRTPSender: %v", err)
	}
	defer sender.Close()

	recv, err := NewRemoteHostRTPReceiver(RemoteHostRTPReceiverConfig{
		SessionID:   "sess-60fps",
		Codec:       kongproto.RemoteHostCodecHEVC,
		Hub:         cliHub,
		SessionTag:  sender.SessionTag(),
		SSRC:        sender.SSRC(),
		PayloadType: sender.PayloadType(),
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
		if err := sender.SendFrame(kongproto.RemoteHostFrame{
			Codec:     kongproto.RemoteHostCodecHEVC,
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
	dec := NewRemoteHostFECDecoder()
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

func TestRemoteHostRTPReassemblerMemoizesKeyframeAndExpiresStaleFEC(t *testing.T) {
	// 1. Keyframe bucket memoization during findCompleteKeyframeIndex + fast-forward.
	r := NewRemoteHostRTPReassembler(kongproto.RemoteHostCodecH264)
	kfPayload := makeH264IDRFrame(2600)
	pay := NewRemoteHostRTPPayloader(kongproto.RemoteHostCodecH264)
	pkts := pay.Packetize(1100, kfPayload)
	if len(pkts) < 2 {
		t.Fatalf("expected fragmented H264 IDR frame, got %d pkts", len(pkts))
	}
	b := &RtpFrameBucket{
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
	fecDec := NewRemoteHostFECDecoder()
	var fecPkt [RemoteHostFECHeaderSize + 8]byte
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
	hubA := newTestDgramHub(aConn)
	hubB := newTestDgramHub(bConn)
	defer hubA.Close()
	defer hubB.Close()

	var lastBps atomic.Int64
	sender, err := NewRemoteHostRTPSender(RemoteHostRTPSenderConfig{
		SessionID:  "gcc-budget-test",
		Codec:      kongproto.RemoteHostCodecH264,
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

type fakeAlignDgramConn struct {
	tx     chan []byte
	rx     chan []byte
	maxMTU int
}

func (c *fakeAlignDgramConn) SendDatagram(data []byte) error {
	cp := append([]byte(nil), data...)
	select {
	case c.tx <- cp:
	default:
	}
	return nil
}

func (c *fakeAlignDgramConn) ReadDatagram(ctx context.Context) ([]byte, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case b := <-c.rx:
		return b, nil
	}
}

func (c *fakeAlignDgramConn) MaxDatagramSize() (int, error) { return c.maxMTU, nil }

func newPairedFakeDatagramHubs(maxMTU int) (*testDgramHub, *testDgramHub) {
	aToB := make(chan []byte, 64)
	bToA := make(chan []byte, 64)
	return newTestDgramHub(&fakeAlignDgramConn{tx: aToB, rx: bToA, maxMTU: maxMTU}),
		newTestDgramHub(&fakeAlignDgramConn{tx: bToA, rx: aToB, maxMTU: maxMTU})
}

func TestRemoteHostRTPSenderRespectsFECSuppression(t *testing.T) {
	aToB := make(chan []byte, 32)
	bToA := make(chan []byte, 32)
	hubA := newTestDgramHub(&fakeAlignDgramConn{tx: aToB, rx: bToA, maxMTU: 1200})
	defer hubA.Close()

	sender, err := NewRemoteHostRTPSender(RemoteHostRTPSenderConfig{
		SessionID:  "s-fec-suppress",
		Codec:      kongproto.RemoteHostCodecH264,
		Hub:        hubA,
		SessionTag: 0x2233,
		SSRC:       0x7788,
	})
	if err != nil {
		t.Fatalf("newRemoteHostRTPSender: %v", err)
	}
	defer sender.Close()

	// Force relay + active FEC timer, then drive budget into sustained-overuse FEC suppression.
	sender.mu.Lock()
	sender.isRelay = true
	sender.fecActiveUntil = time.Now().Add(30 * time.Second)
	sender.mu.Unlock()
	now := time.Now()
	for i := 0; i < 12; i++ {
		sender.budget.Observe(4_000_000, 0.03+0.005*float64(i), 20.0+float64(i)*12.0, true, now.Add(time.Duration(i)*time.Second))
	}
	if !sender.budget.Last().FECSuppressed {
		t.Fatal("expected budget to enter FECSuppressed")
	}

	// Send a multi-packet frame: RTP packets must be emitted, but zero FEC datagrams during suppression.
	if err := sender.SendFrame(kongproto.RemoteHostFrame{
		Codec:     kongproto.RemoteHostCodecH264,
		Keyframe:  true,
		PTSMicros: 100_000,
		Data:      makeH264IDRFrame(4800),
	}); err != nil {
		t.Fatalf("SendFrame: %v", err)
	}

	rtpCount := 0
	fecCount := 0
drain:
	for {
		select {
		case raw := <-aToB:
			if len(raw) >= 2 && raw[0] == kongproto.IrohDgramMagic {
				switch raw[1] {
				case kongproto.IrohDgramKindRTP:
					rtpCount++
				case kongproto.IrohDgramKindFEC:
					fecCount++
				}
			}
		default:
			break drain
		}
	}
	if rtpCount < 3 {
		t.Fatalf("expected >= 3 RTP datagrams, got %d", rtpCount)
	}
	if fecCount != 0 {
		t.Fatalf("expected 0 FEC datagrams during FECSuppressed, got %d", fecCount)
	}

	// Lift suppression via safe headroom -> FEC emission must resume on relay.
	for i := 12; i < 18; i++ {
		sender.budget.Observe(4_000_000, 0.0, 20.0, true, now.Add(time.Duration(i)*time.Second))
	}
	if sender.budget.Last().FECSuppressed {
		t.Fatal("expected safe headroom to lift FECSuppressed")
	}
	if err := sender.SendFrame(kongproto.RemoteHostFrame{
		Codec:     kongproto.RemoteHostCodecH264,
		Keyframe:  true,
		PTSMicros: 133_000,
		Data:      makeH264IDRFrame(4800),
	}); err != nil {
		t.Fatalf("SendFrame after recovery: %v", err)
	}
	fecResumed := 0
drainResumed:
	for {
		select {
		case raw := <-aToB:
			if len(raw) >= 2 && raw[0] == kongproto.IrohDgramMagic && raw[1] == kongproto.IrohDgramKindFEC {
				fecResumed++
			}
		default:
			break drainResumed
		}
	}
	if fecResumed == 0 {
		t.Fatal("expected FEC datagrams to resume once FECSuppressed is cleared")
	}
}

func TestRemoteHostRTPReceiverNetworkStatsFECRecoveryAndWrap(t *testing.T) {
	srvConn, cliConn := newPipeDgramPair(nil)
	defer srvConn.Close()
	defer cliConn.Close()

	cliHub := newTestDgramHub(cliConn)
	defer cliHub.Close()

	var now atomic.Int64
	t0 := time.Unix(1_700_001_000, 0)
	now.Store(t0.UnixNano())

	const ssrc = uint32(0x42424242)
	recv, err := NewRemoteHostRTPReceiver(RemoteHostRTPReceiverConfig{
		SessionID:  "s-netstats-fec",
		Codec:      kongproto.RemoteHostCodecH264,
		Hub:        cliHub,
		SessionTag: 0x99887766,
		SSRC:       ssrc,
	})
	if err != nil {
		t.Fatalf("NewRemoteHostRTPReceiver: %v", err)
	}
	defer recv.Close()
	recv.nowFn = func() time.Time { return time.Unix(0, now.Load()) }

	// Build 40 packets wrapping cleanly across 65535 -> 0 and drop 2 (5% raw loss),
	// recovering both dropped packets via GF(256) Cauchy FEC parity packets.
	baseSeq := uint16(65528)
	dropped := map[uint16]bool{
		65535: true,
		15:    true,
	}
	var fecGroup [][]byte
	var fecBase uint16
	for i := 0; i < 40; i++ {
		seq := baseSeq + uint16(i)
		pkt := rtp.Packet{
			Header: rtp.Header{
				Version:        2,
				PayloadType:    RemoteHostPayloadTypeH264,
				SequenceNumber: seq,
				Timestamp:      90000 + uint32(i/4)*3000,
				SSRC:           ssrc,
				Marker:         i%4 == 3,
			},
			Payload: []byte{0x65, byte(i), 0xaa, 0xbb},
		}
		raw, mErr := pkt.Marshal()
		if mErr != nil {
			t.Fatalf("marshal rtp: %v", mErr)
		}
		if len(fecGroup) == 0 {
			fecBase = seq
		}
		fecGroup = append(fecGroup, raw)
		if !dropped[seq] {
			recv.processDatagram(kongproto.IrohDgramKindRTP, raw)
		}
		if len(fecGroup) == 4 {
			if fecPkt := encodeRemoteHostCauchyFECPacket(fecBase, 0, fecGroup); len(fecPkt) > 0 {
				recv.processDatagram(kongproto.IrohDgramKindFEC, fecPkt)
			}
			fecGroup = fecGroup[:0]
		}
	}

	stats := recv.NetworkStats()
	if stats.WindowPackets != 40 {
		t.Fatalf("WindowPackets = %d, want 40", stats.WindowPackets)
	}
	if stats.FECRecoveredPkts != 2 {
		t.Fatalf("FECRecoveredPkts = %d, want 2", stats.FECRecoveredPkts)
	}
	if stats.RawLossPct < 4.9 || stats.RawLossPct > 5.1 {
		t.Fatalf("RawLossPct = %.2f, want ~5.0", stats.RawLossPct)
	}
	if stats.EffectiveLossPct != 0 {
		t.Fatalf("EffectiveLossPct = %.2f, want 0", stats.EffectiveLossPct)
	}

	// Advancing past the 2s sliding window expires older slots cleanly.
	now.Store(t0.Add(2500 * time.Millisecond).UnixNano())
	expired := recv.NetworkStats()
	if expired.WindowPackets != 0 {
		t.Fatalf("expected 2s window pruning to expire old packets, got %+v", expired)
	}
}

func TestRemoteHostRTPReceiverNetworkStatsNACKRecovery(t *testing.T) {
	var rtpSeen atomic.Int32
	dropOnce := func(raw []byte) bool {
		if len(raw) > kongproto.IrohDgramHeaderSize && raw[0] == kongproto.IrohDgramMagic && raw[1] == kongproto.IrohDgramKindRTP {
			if rtpSeen.Add(1) == 2 {
				return true
			}
		}
		return false
	}

	srvConn, cliConn := newPipeDgramPair(dropOnce)
	defer srvConn.Close()
	defer cliConn.Close()

	srvHub := newTestDgramHub(srvConn)
	cliHub := newTestDgramHub(cliConn)
	defer srvHub.Close()
	defer cliHub.Close()

	sender, err := NewRemoteHostRTPSender(RemoteHostRTPSenderConfig{
		SessionID:  "s-netstats-nack",
		Codec:      kongproto.RemoteHostCodecH264,
		Hub:        srvHub,
		SessionTag: 0x55667788,
		SSRC:       0x99aabbcc,
	})
	if err != nil {
		t.Fatalf("NewRemoteHostRTPSender: %v", err)
	}
	defer sender.Close()

	recv, err := NewRemoteHostRTPReceiver(RemoteHostRTPReceiverConfig{
		SessionID:   "s-netstats-nack",
		Codec:       kongproto.RemoteHostCodecH264,
		Hub:         cliHub,
		SessionTag:  sender.sessionTag,
		SSRC:        sender.ssrc,
		PayloadType: sender.pt,
	})
	if err != nil {
		t.Fatalf("NewRemoteHostRTPReceiver: %v", err)
	}
	defer recv.Close()

	want := makeH264IDRFrame(4500)
	if err := sender.SendFrame(kongproto.RemoteHostFrame{
		Data:      want,
		Codec:     kongproto.RemoteHostCodecH264,
		Keyframe:  true,
		PTSMicros: 100_000,
	}); err != nil {
		t.Fatalf("SendFrame: %v", err)
	}

	select {
	case got := <-recv.Frames():
		if !bytes.Equal(got.Data, want) {
			t.Fatalf("recovered frame mismatch: got %d want %d", len(got.Data), len(want))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for NACK-recovered frame")
	}

	stats := recv.NetworkStats()
	if stats.NACKRecoveredPkts == 0 || stats.RawLossPct <= 0 {
		t.Fatalf("expected NACK recovery recorded in NetworkStats, got %+v", stats)
	}
	if stats.EffectiveLossPct != 0 {
		t.Fatalf("EffectiveLossPct = %.2f, want 0 after NACK recovery", stats.EffectiveLossPct)
	}
}
