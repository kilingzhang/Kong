package kongrpc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"kong/internal/kongproto"
	"kong/internal/transport/meshconn"
	"kong/internal/transport/remotertp"
	"net"
	"sync"
	"testing"
	"time"
)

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

func (p *pipeDgramConn) MaxDatagramSize() int { return 1200 }

func (p *pipeDgramConn) OpenStream(context.Context, kongproto.Lane) (meshconn.Stream, error) {
	return nil, meshconn.ErrLinkDown
}
func (p *pipeDgramConn) AcceptStream(context.Context) (meshconn.Stream, error) {
	return nil, meshconn.ErrLinkDown
}
func (p *pipeDgramConn) State() meshconn.LinkState { return meshconn.LinkUp }
func (p *pipeDgramConn) Peer() string              { return "pipe" }
func (p *pipeDgramConn) Kind() string              { return "quic" }
func (p *pipeDgramConn) Road() uint64              { return 0 }
func (p *pipeDgramConn) Done() <-chan struct{}     { return p.closed }

func (p *pipeDgramConn) Close() error {
	p.once.Do(func() { close(p.closed) })
	return nil
}

func TestRemoteHostStreamClipboardOrderedBeforeKeyPaste(t *testing.T) {
	cConn, sConn := net.Pipe()
	defer cConn.Close()
	defer sConn.Close()

	cWS := NewWSConn(cConn, bufio.NewReader(cConn), true, kongproto.RemoteHostProtocol, false, 1<<20, kongproto.Principal{})
	sWS := NewWSConn(sConn, bufio.NewReader(sConn), false, kongproto.RemoteHostProtocol, false, 1<<20, kongproto.Principal{})

	stream := &RemoteHostStream{
		ws:        cWS,
		sessionID: "sess-clip-order",
		reasm:     remotertp.NewRemoteHostFrameReassembler("sess-clip-order"),
		frames:    make(chan kongproto.RemoteHostFrame, 4),
		done:      make(chan struct{}),
		inputSender: RemoteHostInputSender{
			inputWake: make(chan struct{}, 1),
		},
	}
	go stream.inputLoop()
	defer stream.Close()

	for i := 0; i < 20; i++ {
		text := "paste-payload"
		stream.SendClipboardAsync("lease-1", &text, nil)
		stream.SendInputAsync("lease-1", []kongproto.RemoteHostInputEvent{{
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

	cWS := NewWSConn(cConn, bufio.NewReader(cConn), true, kongproto.RemoteHostProtocol, false, 1<<20, kongproto.Principal{})
	sWS := NewWSConn(sConn, bufio.NewReader(sConn), false, kongproto.RemoteHostProtocol, false, 1<<20, kongproto.Principal{})

	aConn, bConn := newPipeDgramPair(nil)
	defer aConn.Close()
	defer bConn.Close()
	cliHub := meshconn.NewDatagramHub(aConn)
	srvHub := meshconn.NewDatagramHub(bConn)
	defer cliHub.Close()
	defer srvHub.Close()

	var dgramSeqs []uint32
	var dgramMu sync.Mutex
	unreg := srvHub.Register(0x7777, func(kind byte, payload []byte) {
		if kind == kongproto.IrohDgramKindInput {
			if seq, _, ok := remotertp.DecodeFastMouseMoveDatagram(payload); ok {
				dgramMu.Lock()
				dgramSeqs = append(dgramSeqs, seq)
				dgramMu.Unlock()
			}
		}
	})
	defer unreg()

	recv, err := remotertp.NewRemoteHostRTPReceiver(remotertp.RemoteHostRTPReceiverConfig{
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
		config:    remotertp.RemoteHostStreamConfigMessage{Transport: "iroh_rtp", SessionTag: 0x7777, SSRC: 1111},
		rtp:       recv,
		reasm:     remotertp.NewRemoteHostFrameReassembler("sess-seq"),
		frames:    make(chan kongproto.RemoteHostFrame, 4),
		done:      make(chan struct{}),
		inputSender: RemoteHostInputSender{
			inputWake: make(chan struct{}, 1),
		},
	}
	go stream.inputLoop()
	defer stream.Close()

	// 1. Scroll & keyboard events must NOT carry a pointer seq (so scrolling or
	// typing never blocks concurrent 120Hz datagram mouse moves).
	stream.SendInputAsync("lease-1", []kongproto.RemoteHostInputEvent{{Kind: "scroll", DisplayID: 1, DeltaY: -12, Precise: true}})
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
	stream.SendInputAsync("lease-1", []kongproto.RemoteHostInputEvent{{Kind: "mouse_down", DisplayID: 1, X: 0.4, Y: 0.5, Button: "left", Clicks: 1}})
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

	stream.SendInputAsync("lease-1", []kongproto.RemoteHostInputEvent{{Kind: "mouse_move", DisplayID: 1, X: 0.45, Y: 0.55}})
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
		frames:    make(chan kongproto.RemoteHostFrame, 4),
		done:      make(chan struct{}),
	}
	defer s.finish(ErrRemoteHostStreamEnded)

	// 1. Initial stream.config announces iroh_rtp transport before AVCC is ready.
	s.applyConfig(remotertp.RemoteHostStreamConfigMessage{
		Type:      "stream.config",
		SessionID: "sess-preconfig-avcc",
		Codec:     string(kongproto.RemoteHostCodecHEVC),
		Transport: "ws_frames",
		FPS:       60,
	})

	// 2. Frame 1 (IDR keyframe) and Frame 2 (P-frame) arrive before AVCC config.
	// They must be buffered instead of delivered with empty AVCC.
	f1 := kongproto.RemoteHostFrame{Data: []byte{1, 2, 3}, Codec: kongproto.RemoteHostCodecHEVC, Keyframe: true, PTSMicros: 100}
	f2 := kongproto.RemoteHostFrame{Data: []byte{4, 5, 6}, Codec: kongproto.RemoteHostCodecHEVC, Keyframe: false, PTSMicros: 200}
	s.deliverFrame(f1)
	s.deliverFrame(f2)

	select {
	case got := <-s.frames:
		t.Fatalf("expected pre-AVCC video frame to wait for stream.config AVCC, got %+v", got)
	default:
	}

	// 3. Second stream.config delivers AVCC + dimensions; both buffered frames
	// must flush in order with dimensions filled in and Config().AVCC populated.
	s.applyConfig(remotertp.RemoteHostStreamConfigMessage{
		Type:      "stream.config",
		SessionID: "sess-preconfig-avcc",
		Codec:     string(kongproto.RemoteHostCodecHEVC),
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

// A picture that is left out would spoil all those after it.
func TestRemoteHostStreamWithTooManyEarlyPicturesWaitsForAFullOne(t *testing.T) {
	s := &RemoteHostStream{frames: make(chan kongproto.RemoteHostFrame, 3), done: make(chan struct{})}
	defer s.finish(ErrRemoteHostStreamEnded)
	picture := func(n int, full bool) kongproto.RemoteHostFrame {
		return kongproto.RemoteHostFrame{Data: []byte{byte(n)}, Codec: kongproto.RemoteHostCodecHEVC, Keyframe: full, PTSMicros: int64(n)}
	}
	config := remotertp.RemoteHostStreamConfigMessage{Codec: string(kongproto.RemoteHostCodecHEVC), Transport: "ws_frames", AVCC: "AQIDBA=="}

	for n := range 6 {
		s.deliverFrame(picture(n, n == 0))
	}
	s.applyConfig(config)
	s.deliverFrame(picture(6, false))
	if n := len(s.frames); n != 0 {
		t.Fatalf("%d pictures shown that build on one that was left out", n)
	}
	s.deliverFrame(picture(7, true))
	s.deliverFrame(picture(8, false))
	if first, second := <-s.frames, <-s.frames; first.PTSMicros != 7 || second.PTSMicros != 8 {
		t.Fatalf("pictures %d and %d shown, want 7 and 8", first.PTSMicros, second.PTSMicros)
	}
}

func TestRemoteHostStreamEnqueueOverflowDropsToNextIDR(t *testing.T) {
	s := &RemoteHostStream{
		frames: make(chan kongproto.RemoteHostFrame, 2),
		done:   make(chan struct{}),
	}
	defer close(s.done)

	// Fill buffer with 2 valid frames.
	s.enqueueFrame(kongproto.RemoteHostFrame{Codec: kongproto.RemoteHostCodecH264, Keyframe: true, PTSMicros: 1, Data: []byte{1}})
	s.enqueueFrame(kongproto.RemoteHostFrame{Codec: kongproto.RemoteHostCodecH264, Keyframe: false, PTSMicros: 2, Data: []byte{2}})
	// 3rd P-frame overflows -> must enter dropWaitIDR instead of evicting frame 1 mid-GOP.
	s.enqueueFrame(kongproto.RemoteHostFrame{Codec: kongproto.RemoteHostCodecH264, Keyframe: false, PTSMicros: 3, Data: []byte{3}})
	if !s.dropWaitIDR.Load() {
		t.Fatal("expected dropWaitIDR=true after P-frame overflow")
	}
	// Drain one slot: subsequent P-frame must still be skipped until next IDR.
	<-s.frames
	s.enqueueFrame(kongproto.RemoteHostFrame{Codec: kongproto.RemoteHostCodecH264, Keyframe: false, PTSMicros: 4, Data: []byte{4}})
	if len(s.frames) != 1 {
		t.Fatalf("expected orphan P-frame to be skipped while waiting for IDR, got len=%d", len(s.frames))
	}
	// Fresh IDR clears dropWaitIDR, flushes stale backlog, and lands at the front.
	s.enqueueFrame(kongproto.RemoteHostFrame{Codec: kongproto.RemoteHostCodecH264, Keyframe: true, PTSMicros: 5, Data: []byte{5}})
	if s.dropWaitIDR.Load() {
		t.Fatal("expected dropWaitIDR=false after IDR arrived")
	}
	got := <-s.frames
	if !got.Keyframe || got.PTSMicros != 5 {
		t.Fatalf("expected fresh IDR (pts=5) at front, got keyframe=%v pts=%d", got.Keyframe, got.PTSMicros)
	}
}

func TestRemoteHostStreamSendInputAsyncCoalescesScrollAndProtectsKeyUp(t *testing.T) {
	cConn, sConn := net.Pipe()
	defer cConn.Close()
	defer sConn.Close()

	cWS := NewWSConn(cConn, bufio.NewReader(cConn), true, kongproto.RemoteHostProtocol, false, 1<<20, kongproto.Principal{})
	sWS := NewWSConn(sConn, bufio.NewReader(sConn), false, kongproto.RemoteHostProtocol, false, 1<<20, kongproto.Principal{})

	stream := &RemoteHostStream{
		ws:        cWS,
		sessionID: "sess-input-coalesce",
		reasm:     remotertp.NewRemoteHostFrameReassembler("sess-input-coalesce"),
		frames:    make(chan kongproto.RemoteHostFrame, 4),
		done:      make(chan struct{}),
		inputSender: RemoteHostInputSender{
			inputWake: make(chan struct{}, 1),
		},
	}

	// 1. Two trailing smooth scrolls coalesce into one queued batch with summed deltas.
	stream.SendInputAsync("lease-1", []kongproto.RemoteHostInputEvent{{Kind: "scroll", DisplayID: 1, DeltaY: -10, Precise: true, ScrollPhase: "changed"}})
	stream.SendInputAsync("lease-1", []kongproto.RemoteHostInputEvent{{Kind: "scroll", DisplayID: 1, DeltaY: -15, Precise: true, ScrollPhase: "changed"}})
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
		stream.inputSender.inputQueue = append(stream.inputSender.inputQueue, RemoteHostInputBatch{
			leaseID: "lease-1",
			events:  []kongproto.RemoteHostInputEvent{{Kind: "mouse_down", DisplayID: 1, Button: "left", Clicks: 1}},
		})
	}
	stream.inputSender.inputMu.Unlock()

	// 2. Sending key_up at cap=64 must evict the replaceable scroll batch (keeping len=64) instead of dropping key_up.
	stream.SendInputAsync("lease-1", []kongproto.RemoteHostInputEvent{{Kind: "key_up", DisplayID: 1, HasKeyCode: true, KeyCode: 9}})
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

	stream.SendInputAsync("lease-1", []kongproto.RemoteHostInputEvent{{Kind: "key_up", DisplayID: 1, HasKeyCode: true, KeyCode: 11}})
	stream.inputSender.inputMu.Lock()
	qLen2 := len(stream.inputSender.inputQueue)
	tailEv := stream.inputSender.inputQueue[qLen2-1].events[0]
	// Reset queue to two small batches so inputLoop merges them into one WS write.
	stream.inputSender.inputQueue = []RemoteHostInputBatch{
		{leaseID: "lease-1", events: []kongproto.RemoteHostInputEvent{{Kind: "key_down", DisplayID: 1, HasKeyCode: true, KeyCode: 0}}},
		{leaseID: "lease-1", events: []kongproto.RemoteHostInputEvent{{Kind: "key_up", DisplayID: 1, HasKeyCode: true, KeyCode: 0}}},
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
		Type   string                           `json:"type"`
		Events []kongproto.RemoteHostInputEvent `json:"events"`
	}
	if err := json.Unmarshal(raw, &msg); err != nil {
		t.Fatalf("unmarshal input msg: %v", err)
	}
	if msg.Type != "input" || len(msg.Events) != 2 || msg.Events[0].Kind != "key_down" || msg.Events[1].Kind != "key_up" {
		t.Fatalf("expected merged 2-event input batch, got %+v", msg)
	}
}

func TestRemoteHostStreamApplyConfigReplaysRecentKeyframeOnSwitchRace(t *testing.T) {
	s := &RemoteHostStream{
		sessionID: "sess-config-race",
		reasm:     remotertp.NewRemoteHostFrameReassembler("sess-config-race"),
		frames:    make(chan kongproto.RemoteHostFrame, 32),
		done:      make(chan struct{}),
	}
	defer close(s.done)

	// Initial config established.
	s.applyConfig(remotertp.RemoteHostStreamConfigMessage{
		Type:      "stream.config",
		SessionID: "sess-config-race",
		Codec:     string(kongproto.RemoteHostCodecHEVC),
		Transport: "ws_frames",
		Width:     1920,
		Height:    1080,
		FPS:       60,
		AVCC:      "AQIDBA==",
	})

	// 12-frame post-NACK burst (1 IDR + 11 P-frames) must fit without dropWaitIDR overflow.
	s.deliverFrame(kongproto.RemoteHostFrame{Codec: kongproto.RemoteHostCodecHEVC, Keyframe: true, PTSMicros: 1000, Data: []byte{0x26, 0x01}})
	for i := 1; i <= 11; i++ {
		s.deliverFrame(kongproto.RemoteHostFrame{Codec: kongproto.RemoteHostCodecHEVC, Keyframe: false, PTSMicros: int64(1000 + i*16667), Data: []byte{0x02, byte(i)}})
	}
	if len(s.frames) != 12 || s.dropWaitIDR.Load() {
		t.Fatalf("expected all 12 burst frames queued with zero overflow, len=%d dropWaitIDR=%v", len(s.frames), s.dropWaitIDR.Load())
	}
	for range 12 {
		<-s.frames
	}

	// Simulate race: new-resolution IDR arrives right before updated stream.config.
	newIDR := kongproto.RemoteHostFrame{
		Codec:     kongproto.RemoteHostCodecHEVC,
		Keyframe:  true,
		PTSMicros: 250_000,
		Data:      []byte{0x26, 0x01, 0xab},
	}
	s.deliverFrame(newIDR)
	gotEarly := <-s.frames
	if !bytes.Equal(gotEarly.Data, newIDR.Data) {
		t.Fatalf("unexpected early keyframe: %x", gotEarly.Data)
	}

	// Now updated stream.config arrives with changed scale/dimensions/HVCC: recent keyframe is replayed cleanly.
	s.applyConfig(remotertp.RemoteHostStreamConfigMessage{
		Type:      "stream.config",
		SessionID: "sess-config-race",
		Codec:     string(kongproto.RemoteHostCodecHEVC),
		Transport: "ws_frames",
		Width:     960,
		Height:    540,
		FPS:       24,
		AVCC:      "AQIDBQ==",
	})
	select {
	case replayed := <-s.frames:
		if !replayed.Keyframe || replayed.Width != 960 || replayed.Height != 540 || !bytes.Equal(replayed.Data, newIDR.Data) {
			t.Fatalf("expected replayed keyframe with 960x540 dimensions, got %+v", replayed)
		}
	default:
		t.Fatal("expected applyConfig to replay cached recent keyframe after resolution/AVCC switch")
	}
}

func TestRemoteHostStreamClipboardImageSizeCap(t *testing.T) {
	cConn, sConn := net.Pipe()
	defer cConn.Close()
	defer sConn.Close()

	cWS := NewWSConn(cConn, bufio.NewReader(cConn), true, kongproto.RemoteHostProtocol, false, kongproto.MaxMessageBytes, kongproto.Principal{})
	sWS := NewWSConn(sConn, bufio.NewReader(sConn), false, kongproto.RemoteHostProtocol, false, kongproto.MaxMessageBytes, kongproto.Principal{})

	stream := &RemoteHostStream{
		ws:        cWS,
		sessionID: "sess-clip-cap",
		frames:    make(chan kongproto.RemoteHostFrame, 4),
		done:      make(chan struct{}),
		inputSender: RemoteHostInputSender{
			inputWake: make(chan struct{}, 1),
		},
	}
	go stream.inputLoop()
	defer stream.Close()

	// Oversized image (> RemoteHostMaxClipboardImageBytes) must be dropped without breaking WS.
	oversized := bytes.Repeat([]byte{0x41}, RemoteHostMaxClipboardImageBytes+1)
	if err := stream.SetClipboardImage("lease-1", oversized); err != nil {
		t.Fatalf("SetClipboardImage oversized: %v", err)
	}
	stream.SendClipboardAsync("lease-1", nil, oversized)

	// Valid image within RemoteHostMaxClipboardImageBytes must be delivered and decoded cleanly.
	validPNG := bytes.Repeat([]byte{0x42}, 512)
	stream.SendClipboardAsync("lease-1", nil, validPNG)

	_ = sWS.SetReadDeadline(time.Now().Add(time.Second))
	_, raw, err := sWS.ReadMessage()
	_ = sWS.SetReadDeadline(time.Time{})
	if err != nil {
		t.Fatalf("ReadMessage valid clipboard: %v", err)
	}
	var msg map[string]any
	if err := json.Unmarshal(raw, &msg); err != nil {
		t.Fatalf("unmarshal clipboard message: %v", err)
	}
	if msg["type"] != "clipboard.set" {
		t.Fatalf("expected only valid clipboard.set after oversized skipped, got %s", string(raw))
	}
}

func TestRemoteHostStreamProbeAndAbortStalled(t *testing.T) {
	cConn, sConn := net.Pipe()
	defer cConn.Close()
	defer sConn.Close()

	cWS := NewWSConn(cConn, bufio.NewReader(cConn), true, kongproto.RemoteHostProtocol, false, kongproto.MaxMessageBytes, kongproto.Principal{})
	sWS := NewWSConn(sConn, bufio.NewReader(sConn), false, kongproto.RemoteHostProtocol, false, kongproto.MaxMessageBytes, kongproto.Principal{})

	stream := &RemoteHostStream{
		ws:        cWS,
		sessionID: "sess-probe",
		reasm:     remotertp.NewRemoteHostFrameReassembler("sess-probe"),
		frames:    make(chan kongproto.RemoteHostFrame, 4),
		done:      make(chan struct{}),
	}
	nowUnix := time.Now().UnixNano()
	stream.lastWSReadUnix.Store(nowUnix)
	stream.lastPongUnix.Store(nowUnix)
	go stream.wsReadLoop()
	defer stream.Close()

	pingReadCh := make(chan error, 1)
	go func() {
		// Read ping on unbuffered net.Pipe concurrently and reply pong immediately.
		_ = sWS.SetReadDeadline(time.Now().Add(time.Second))
		_, rawPing, rErr := sWS.ReadMessage()
		_ = sWS.SetReadDeadline(time.Time{})
		if rErr != nil {
			pingReadCh <- rErr
			return
		}
		var pingMsg map[string]any
		if json.Unmarshal(rawPing, &pingMsg) != nil || pingMsg["type"] != "stream.ping" {
			pingReadCh <- errors.New("unexpected ping payload: " + string(rawPing))
			return
		}
		// Once the answer is out, it may clear the probe at any moment.
		if stream.ResumeProbeAt().IsZero() {
			pingReadCh <- errors.New("expected ResumeProbeAt to be armed when the ping goes out")
			return
		}
		pongRaw, _ := json.Marshal(map[string]any{
			"type":       "stream.pong",
			"session_id": "sess-probe",
			"t":          pingMsg["t"],
		})
		pingReadCh <- sWS.WriteText(pongRaw)
	}()

	if err := stream.ProbeLiveness(); err != nil {
		t.Fatalf("ProbeLiveness: %v", err)
	}
	if rErr := <-pingReadCh; rErr != nil {
		t.Fatalf("server ping/pong exchange: %v", rErr)
	}

	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if stream.ResumeProbeAt().IsZero() {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !stream.ResumeProbeAt().IsZero() {
		t.Fatal("expected stream.pong to clear ResumeProbeAt")
	}

	// AbortStalled immediately wakes ReadFrame with the stall error.
	wantErr := errors.New("remotehost: stalled test")
	readErrCh := make(chan error, 1)
	go func() {
		_, rErr := stream.ReadFrame(context.Background())
		readErrCh <- rErr
	}()
	stream.AbortStalled(wantErr)
	select {
	case gotErr := <-readErrCh:
		if !errors.Is(gotErr, wantErr) {
			t.Fatalf("ReadFrame err = %v, want %v", gotErr, wantErr)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for ReadFrame to return after AbortStalled")
	}
}
