package remotertp

import (
	"encoding/binary"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/interceptor/pkg/twcc"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"kong/internal/kongproto"
)

const (
	// lookAgain is how often the viewer looks at what is missing.
	lookAgain = 5 * time.Millisecond
	// orderWait is how long a packet may come after a later one, and
	// parityWait how long parity may take that gives it back.
	orderWait  = 3 * time.Millisecond
	parityWait = 10 * time.Millisecond
	// tooManyMissing is how many packets are worth less than a full picture.
	tooManyMissing = 64
	// fullPictureWait is the least time between two requests for a full
	// picture.
	fullPictureWait = 350 * time.Millisecond
	// missingPerRequest bounds the packets one datagram asks for.
	missingPerRequest = 1000
	// missingTooLong is how long a packet may be missing at least before a
	// full picture is asked for as well. A host on a slow line needs a while
	// to repeat many, and sends a full one by itself when that is quicker.
	missingTooLong = 800 * time.Millisecond
	// firstPackets is how many packets into a stream a viewer still asks for
	// all of those before.
	firstPackets = 512
	// silentStart is how long nothing of a stream may arrive before a viewer
	// asks for its first picture.
	silentStart = time.Second
)

// RemoteHostRTPReceiverConfig describes the stream a viewer receives.
type RemoteHostRTPReceiverConfig struct {
	Hub           DatagramHub
	SessionTag    uint32
	SSRC          uint32
	Width         int
	Height        int
	PreBuffered   []RemoteHostBufferedDatagram
	DeferRegister bool
	OnAudio       func(data []byte, ptsMicros int64)
	// OnPLIRequested is told that a datagram has asked for a full picture, so
	// that the request can go another way too.
	OnPLIRequested func()
}

// RemoteHostRTPReceiver puts the pictures of a stream together from its
// datagrams.
//
// Every picture builds on the one before, so they leave in the order in which
// they were made and none is left out. A packet that got lost is worked out from
// parity packets, or asked for again. When too much is missing, or for too long,
// a full picture is asked for, and the stream goes on from there.
//
// Each packet says which codec its picture has. An encoder that cannot make what
// was asked for makes something else, and what the host says about that comes on
// another way, often later than the picture.
type RemoteHostRTPReceiver struct {
	hub       DatagramHub
	tag       uint32
	ssrc      uint32
	ownSSRC   uint32
	onAudio   func(data []byte, ptsMicros int64)
	onRequest func()

	datagrams  chan RemoteHostBufferedDatagram
	frames     chan kongproto.RemoteHostFrame
	audio      *remoteHostAudioJitterBuffer
	closed     chan struct{}
	once       sync.Once
	background atomic.Bool
	requests   atomic.Uint64

	mu         sync.Mutex
	unregister func()
	width      int
	height     int
	timing     kongproto.RemoteHostPipelineTiming
	window     *packetWindow
	parity     paritySolver
	parityAt   time.Time     // when parity last came
	rtt        time.Duration // of the road
	answer     time.Duration // how long the last packet took that was asked for
	needFull   bool          // nothing can be shown before a full picture
	joined     bool          // packets of the stream have come before
	requested  time.Time     // when one was last asked for
	fullAt     time.Time     // when a part of one last came
	arrivals   *twcc.Recorder
	reportedAt time.Time
}

// NewRemoteHostRTPReceiver starts a receiver.
func NewRemoteHostRTPReceiver(cfg RemoteHostRTPReceiverConfig) (*RemoteHostRTPReceiver, error) {
	if cfg.Hub == nil {
		return nil, errors.New("remotehost rtp receiver: datagram hub is required")
	}
	r := newReceiver(cfg)
	for _, d := range cfg.PreBuffered {
		r.IngestDatagram(d.Kind, d.Payload)
	}
	if !cfg.DeferRegister {
		r.RegisterHub()
	}
	go r.run()
	return r, nil
}

func newReceiver(cfg RemoteHostRTPReceiverConfig) *RemoteHostRTPReceiver {
	return &RemoteHostRTPReceiver{
		hub:       cfg.Hub,
		tag:       cfg.SessionTag,
		ssrc:      cfg.SSRC,
		ownSSRC:   RandomUint32NonZero(),
		onAudio:   cfg.OnAudio,
		onRequest: cfg.OnPLIRequested,
		datagrams: make(chan RemoteHostBufferedDatagram, 4096),
		frames:    make(chan kongproto.RemoteHostFrame, 32),
		audio:     NewRemoteHostAudioJitterBuffer(),
		closed:    make(chan struct{}),
		width:     cfg.Width,
		height:    cfg.Height,
		window:    newPacketWindow(),
		needFull:  true,
	}
}

// RegisterHub begins to receive the datagrams of the stream. With
// DeferRegister the caller hands over those that came before, and calls this
// afterwards.
func (r *RemoteHostRTPReceiver) RegisterHub() {
	if r == nil {
		return
	}
	unregister := r.hub.Register(r.tag, r.IngestDatagram)
	r.mu.Lock()
	before := r.unregister
	r.unregister = unregister
	r.mu.Unlock()
	if before != nil {
		before()
	}
	select {
	case <-r.closed:
		unregister()
	default:
	}
}

// IngestDatagram takes one datagram of the stream. It never waits: the link's
// reader calls it.
func (r *RemoteHostRTPReceiver) IngestDatagram(kind byte, payload []byte) {
	if r == nil || len(payload) == 0 {
		return
	}
	switch kind {
	case kongproto.IrohDgramKindRTP, kongproto.IrohDgramKindParity, kongproto.IrohDgramKindAudio:
	default:
		return
	}
	select {
	case r.datagrams <- RemoteHostBufferedDatagram{Kind: kind, Payload: append([]byte(nil), payload...)}:
	default:
	}
}

func (r *RemoteHostRTPReceiver) run() {
	look := time.NewTicker(lookAgain)
	defer look.Stop()
	for {
		select {
		case <-r.closed:
			return
		case d := <-r.datagrams:
			r.take(time.Now(), d)
		case now := <-look.C:
			r.look(now)
		}
	}
}

func (r *RemoteHostRTPReceiver) take(now time.Time, d RemoteHostBufferedDatagram) {
	switch d.Kind {
	case kongproto.IrohDgramKindRTP:
		r.takePacket(now, d.Payload)
	case kongproto.IrohDgramKindParity:
		r.takeParity(now, d.Payload)
	case kongproto.IrohDgramKindAudio:
		pts, _, _, data, ok := decodeRemoteHostAudioDatagram(d.Payload)
		if !ok || len(data) == 0 || r.onAudio == nil {
			return
		}
		if accept, _ := r.audio.Accept(pts); accept {
			r.onAudio(data, pts)
		}
	}
}

func (r *RemoteHostRTPReceiver) takePacket(now time.Time, raw []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	pkt, ok := r.parse(raw)
	if !ok {
		return
	}
	r.noteArrival(now, pkt)
	if !r.joined {
		r.join(now, pkt.SequenceNumber)
	}
	n := r.window.number(pkt.SequenceNumber)
	if !r.window.put(now, n, raw, pkt, packetArrived) {
		return
	}
	s := r.window.slot(n)
	if s.asks == 1 {
		r.answer = now.Sub(s.asked)
	}
	if s.full {
		r.fullAt = now
	}
	r.parity.arrived(n, raw)
	r.follow(now, n)
	r.workOut(now)
}

// join takes in that the stream has begun, with a full picture. Its packets are
// numbered from zero, so those before the first one to arrive are known.
func (r *RemoteHostRTPReceiver) join(now time.Time, seq uint16) {
	r.joined = true
	r.requested = now
	if seq < firstPackets {
		r.window.begin(r.window.number(0))
		r.needFull = false
	}
}

func (r *RemoteHostRTPReceiver) takeParity(now time.Time, raw []byte) {
	if len(raw) <= parityHeaderSize || raw[2] == 0 || raw[2] > parityReach || raw[3] < 128 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.parityAt = now
	w := r.window
	if !w.begun {
		return
	}
	first := w.number(binary.BigEndian.Uint16(raw))
	if first < w.first-packetsKept {
		return
	}
	// The packets it covers were sent before it, so those that are not here
	// are missing, also at the end of a picture nothing follows.
	w.expect(now, first+int64(raw[2]))
	r.parity.add(now, first, raw, w.have)
	r.workOut(now)
}

// workOut takes in the packets parity gives back.
func (r *RemoteHostRTPReceiver) workOut(now time.Time) {
	for {
		n, raw, ok := r.parity.solved()
		if !ok {
			return
		}
		pkt, ok := r.parse(raw)
		if !ok || pkt.SequenceNumber != uint16(n) || !r.window.put(now, n, raw, pkt, packetWorkedOut) {
			continue
		}
		r.follow(now, n)
	}
}

func (r *RemoteHostRTPReceiver) parse(raw []byte) (*rtp.Packet, bool) {
	pkt := new(rtp.Packet)
	if pkt.Unmarshal(raw) != nil || pkt.SSRC != r.ssrc || len(pkt.Payload) == 0 {
		return nil, false
	}
	return pkt, true
}

// follow hands on the pictures that are complete now that packet n is there.
func (r *RemoteHostRTPReceiver) follow(now time.Time, n int64) {
	if r.window.broken {
		r.window.broken = false
		r.needFull = true
	}
	for !r.needFull {
		from, to, ok, dropped := r.window.complete()
		if ok {
			r.finish(now, from, to)
			continue
		}
		r.needFull = dropped
		break
	}
	if r.needFull || r.window.missing > 0 {
		// A full picture needs nothing that came before. The one after packet n may
		// have waited for it, to know that it begins there.
		from, to, ok := r.window.around(n)
		if !ok {
			from, to, ok = r.window.around(n + 1)
		}
		if ok && (r.needFull || from > r.window.first) {
			r.window.goOn(from)
			r.needFull = false
			r.finish(now, from, to)
			r.follow(now, to-1)
		}
	}
}

// finish puts one picture together and hands it on.
func (r *RemoteHostRTPReceiver) finish(now time.Time, from, to int64) {
	w := r.window
	begun := w.slot(from).at
	for n := from; n < to; n++ {
		if at := w.slot(n).at; at.Before(begun) {
			begun = at
		}
	}
	timestamp, codec := w.slot(from).timestamp, w.slot(from).codec
	data, err := joinPicture(codec, w.payloads(from, to))
	w.goOn(to)
	if err != nil {
		r.requestFull(now, true)
		return
	}
	r.timing.AssemblyDelayUs = now.Sub(begun).Microseconds()
	r.deliver(now, kongproto.RemoteHostFrame{
		Data:      data,
		Codec:     codec,
		Keyframe:  avccContainsKeyframe(codec, data),
		PTSMicros: int64(timestamp) * 1000 / 90,
		Width:     r.width,
		Height:    r.height,
		Timing:    kongproto.RemoteHostPipelineTiming{AssemblyDelayUs: r.timing.AssemblyDelayUs},
	})
}

func (r *RemoteHostRTPReceiver) deliver(now time.Time, frame kongproto.RemoteHostFrame) {
	select {
	case r.frames <- frame:
		return
	default:
	}
	// Nobody took the last pictures. Without this one those after it are of no
	// use, so the stream goes on with a full one, and that waits for nobody.
	if !frame.Keyframe {
		r.requestFull(now, true)
		return
	}
	for {
		select {
		case <-r.frames:
			continue
		default:
		}
		break
	}
	select {
	case r.frames <- frame:
	default:
	}
}

// look asks for what is missing.
func (r *RemoteHostRTPReceiver) look(now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reportArrivals(now)
	if !r.joined {
		if r.requested.IsZero() {
			r.requested = now
		}
		if now.Sub(r.requested) >= silentStart {
			r.requestFull(now, true)
		}
		return
	}
	w := r.window
	trip := r.trip()
	if r.needFull && now.Sub(r.fullAt) >= trip+trip/4 {
		r.requestFull(now, true)
	}
	if w.missing == 0 {
		return
	}
	// A full picture needs nothing that came before, so the host repeats nothing
	// older than the last one, and nothing at all until one comes that it was
	// asked for.
	from, to, full := w.newestFull()
	if !full {
		from, to = w.first, w.first
	}
	if !r.needFull && w.missingSince(to) > tooManyMissing {
		r.requestFull(now, true)
	}
	if r.needFull && !full {
		return
	}
	wait := orderWait
	if now.Sub(r.parityAt) < 2*time.Second {
		wait = parityWait
	}
	var ask []uint16
	for n := from; n < w.end && len(ask) < missingPerRequest; n++ {
		s := w.slot(n)
		if s.source != packetMissing {
			continue
		}
		if s.asks >= 2 && now.Sub(s.at) >= max(4*trip, missingTooLong) {
			r.requestFull(now, false)
		}
		if s.asks == 0 && now.Sub(s.at) < wait || s.asks > 0 && now.Sub(s.asked) < trip+trip/8+lookAgain {
			continue
		}
		s.asks++
		s.asked = now
		ask = append(ask, uint16(n))
	}
	if len(ask) > 0 {
		r.send(&rtcp.TransportLayerNack{
			SenderSSRC: r.ownSSRC, MediaSSRC: r.ssrc, Nacks: rtcp.NackPairsFromSequenceNumbers(ask),
		})
	}
}

// trip returns how long the host takes to answer.
func (r *RemoteHostRTPReceiver) trip() time.Duration {
	switch {
	case r.rtt == 0 && r.answer == 0:
		return 100 * time.Millisecond // nobody knows yet
	case r.rtt == 0:
		return max(r.answer, lookAgain)
	}
	return max(r.rtt, min(r.answer, 2*r.rtt), lookAgain)
}

// requestFull asks for a full picture. With giveUp nothing older is shown any
// more; without, the missing packets may still come first.
func (r *RemoteHostRTPReceiver) requestFull(now time.Time, giveUp bool) {
	r.needFull = r.needFull || giveUp
	if r.background.Load() || now.Sub(r.requested) < max(fullPictureWait, 2*r.rtt+100*time.Millisecond) {
		return
	}
	r.requestNow(now)
}

func (r *RemoteHostRTPReceiver) requestNow(now time.Time) {
	r.requested = now
	r.requests.Add(1)
	r.send(&rtcp.PictureLossIndication{SenderSSRC: r.ownSSRC, MediaSSRC: r.ssrc})
	if r.onRequest != nil {
		go r.onRequest()
	}
}

func (r *RemoteHostRTPReceiver) send(pkts ...rtcp.Packet) {
	if raw, err := rtcp.Marshal(pkts); err == nil {
		_ = r.hub.Send(r.tag, kongproto.IrohDgramKindRTCP, raw)
	}
}

// arrivalExtension is the RTP header extension in which hosts of versions up to
// 0.2.69-beta.6 number their packets. They set their rate by reports of when
// each of these arrived.
const arrivalExtension = 1

func (r *RemoteHostRTPReceiver) noteArrival(now time.Time, pkt *rtp.Packet) {
	ext := pkt.GetExtension(arrivalExtension)
	if ext == nil {
		return
	}
	var number rtp.TransportCCExtension
	if number.Unmarshal(ext) != nil {
		return
	}
	if r.arrivals == nil {
		r.arrivals = twcc.NewRecorder(r.ownSSRC)
	}
	r.arrivals.Record(r.ssrc, number.TransportSequence, now.UnixMicro())
}

func (r *RemoteHostRTPReceiver) reportArrivals(now time.Time) {
	if r.arrivals == nil || now.Sub(r.reportedAt) < 50*time.Millisecond {
		return
	}
	r.reportedAt = now
	if report := r.arrivals.BuildFeedbackPacket(); len(report) > 0 {
		r.send(report...)
	}
}

// Frames returns the pictures, in order and complete.
func (r *RemoteHostRTPReceiver) Frames() <-chan kongproto.RemoteHostFrame { return r.frames }

// LatestTiming returns how long the newest picture took to arrive.
func (r *RemoteHostRTPReceiver) LatestTiming() kongproto.RemoteHostPipelineTiming {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.timing
}

// SetSize takes in how large the pictures to come are.
func (r *RemoteHostRTPReceiver) SetSize(width, height int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if width > 0 {
		r.width = width
	}
	if height > 0 {
		r.height = height
	}
}

// SetRTT takes in the newest round trip of the road.
func (r *RemoteHostRTPReceiver) SetRTT(rtt time.Duration) {
	if r == nil || rtt <= 0 {
		return
	}
	r.mu.Lock()
	r.rtt = rtt
	r.mu.Unlock()
}

// SetBackground tells whether anyone sees the stream. While nobody does, no
// full picture is asked for.
func (r *RemoteHostRTPReceiver) SetBackground(background bool) {
	if r != nil {
		r.background.Store(background)
	}
}

// PLISentCount returns how often a full picture was asked for.
func (r *RemoteHostRTPReceiver) PLISentCount() uint64 {
	if r == nil {
		return 0
	}
	return r.requests.Load()
}

// SendPLI asks for a full picture, unless that has just happened.
func (r *RemoteHostRTPReceiver) SendPLI() error {
	if r == nil {
		return nil
	}
	now := time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	if now.Sub(r.requested) >= max(fullPictureWait, 2*r.rtt+100*time.Millisecond) {
		r.requestNow(now)
	}
	return nil
}

const netStatsTime = 2 * time.Second

// NetworkStats says what became of the packets of the last two seconds.
func (r *RemoteHostRTPReceiver) NetworkStats() kongproto.RemoteHostReceiverNetStats {
	if r == nil {
		return kongproto.RemoteHostReceiverNetStats{}
	}
	now := time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	var out kongproto.RemoteHostReceiverNetStats
	var never uint64
	w := r.window
	for n := w.end - 1; w.begun && n > w.end-windowPackets; n-- {
		s := w.slot(n)
		if s.n != n || now.Sub(s.at) > netStatsTime {
			break
		}
		out.WindowPackets++
		switch s.source {
		case packetRepeated:
			out.NACKRecoveredPkts++
		case packetWorkedOut:
			out.FECRecoveredPkts++
		case packetMissing, packetGivenUp:
			never++
		}
	}
	if out.WindowPackets > 0 {
		all := float64(out.WindowPackets)
		out.EffectiveLossPct = 100 * float64(never) / all
		out.RawLossPct = 100 * float64(never+out.NACKRecoveredPkts+out.FECRecoveredPkts) / all
	}
	return out
}

// Close ends the stream.
func (r *RemoteHostRTPReceiver) Close() {
	if r == nil {
		return
	}
	r.once.Do(func() {
		close(r.closed)
		r.mu.Lock()
		unregister := r.unregister
		r.unregister = nil
		r.mu.Unlock()
		if unregister != nil {
			unregister()
		}
	})
}
