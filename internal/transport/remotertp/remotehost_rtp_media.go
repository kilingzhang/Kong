package remotertp

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"math"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"kong/internal/kongproto"
)

const (
	RemoteHostPayloadTypeH264 = uint8(96)
	remoteHostPayloadTypeHEVC = uint8(98)

	// linkAhead is how much of a picture the link gets before the road has
	// taken what came before. The rest waits in the sender, where sound and
	// repeated packets still pass it.
	linkAhead    = 20 * time.Millisecond
	linkAheadMin = 4 << 10
	// encoderLead is how long a picture takes from the screen to the link. The
	// encoder goes on this much before the link runs dry.
	encoderLead = 15 * time.Millisecond
	// holdAtMost ends every hold by itself, should the sender not come back.
	holdAtMost = 100 * time.Millisecond
	// roomCheck is how often a waiting picture asks the link for room, and
	// roadLook how often a stream looks at a road that has something to tell.
	roomCheck = 2 * time.Millisecond
	roadLook  = 5 * time.Millisecond
	// chooseEvery is how often the link is asked for a road that carries the
	// pictures.
	chooseEvery = 250 * time.Millisecond

	// sentPackets is how many packets a viewer can still ask for.
	sentPackets = 2048
	// repeatsAtMost is how long repeated packets may take before a full
	// picture is the quicker way, if it is smaller.
	repeatsAtMost = 150 * time.Millisecond
)

func remoteHostPayloadTypeForCodec(codec kongproto.RemoteHostCodec) uint8 {
	if codec == kongproto.RemoteHostCodecHEVC {
		return remoteHostPayloadTypeHEVC
	}
	return RemoteHostPayloadTypeH264
}

func codecOfPayloadType(pt uint8) kongproto.RemoteHostCodec {
	if pt == remoteHostPayloadTypeHEVC {
		return kongproto.RemoteHostCodecHEVC
	}
	return kongproto.RemoteHostCodecH264
}

func RandomUint32NonZero() uint32 {
	var b [4]byte
	for {
		_, _ = rand.Read(b[:])
		if v := binary.BigEndian.Uint32(b[:]); v != 0 {
			return v
		}
	}
}

type RemoteHostRTPSenderConfig struct {
	Hub        DatagramHub
	SessionTag uint32
	SSRC       uint32
	// Width, Height and FPS say what the pictures will be, so that the road is
	// looked at before the first one comes.
	Width, Height, FPS int
	// Look is what has been found out about the road so far, if anything.
	Look *RoadLook
	// OnPLI is told that the viewer needs a full picture.
	OnPLI func()
	// OnLimits is told when the encoder may use something else (see Limits).
	OnLimits func()
	// OnHold keeps the encoder from starting another picture for this long;
	// zero lets it go on at once.
	OnHold func(time.Duration)
	// Behind returns the bytes of the pictures that wait behind the one
	// being sent.
	Behind func() int64
	// OnInput gets the input events a viewer sends as datagrams.
	OnInput func(payload []byte)
}

// RemoteHostRTPSender cuts encoded pictures into RTP packets and puts them on
// a link as datagrams.
//
// What the link reports about its road decides everything: the rate the encoder
// gets (pictureRate), how much of a picture the link holds at a time, how long
// the encoder waits so that the next picture shows the newest screen, and how
// much parity goes along. The viewer asks for packets that are missing, which go
// out again before anything newer, and for a full picture when it cannot go on
// without one. That one needs nothing that came before it.
type RemoteHostRTPSender struct {
	hub        DatagramHub
	filler     roadFiller // nil for a link that cannot keep its road full
	sessionTag uint32
	ssrc       uint32
	fps        int
	cfg        RemoteHostRTPSenderConfig
	unregister func()
	closed     chan struct{}
	once       sync.Once

	// own counts the bytes of this stream's datagrams, pictures those of its
	// pictures alone.
	own      atomic.Int64
	pictures atomic.Int64
	// dropped is set from the moment the viewer needs a full picture until
	// that comes: nobody can show those before it.
	dropped atomic.Bool

	// Only the goroutine that sends pictures uses these.
	payloader remoteHostRTPPayloader
	pt        uint8 // of the picture on its way
	room      int64 // bytes the link takes before it is asked again

	// holding keeps the holds on the encoder in their order.
	holding   sync.Mutex
	heldFrom  time.Time
	heldUntil time.Time

	mu      sync.Mutex
	seq     uint16
	lastTS  uint32
	hasLast bool
	mtu     int
	sent    []sentPacket
	last    int      // the newest entry of sent, for repeatLast
	missing []uint16 // the viewer waits for these, the oldest first
	full    int64    // bytes of the last full picture
	repeat  *time.Timer
	repeats int
	parity  parityPlan
	rate    *pictureRate
	watched bool      // watchRoad runs
	sending bool      // a picture is on its way to the link
	sentAt  time.Time // when the last one had got there
	quality pictureQuality
	limits  StreamLimits
	stats   senderStats
}

type sentPacket struct {
	seq     uint16
	raw     []byte
	at      time.Time
	missing bool      // it waits to be repeated
	again   time.Time // not to be repeated before
}

// NewRemoteHostRTPSender starts a sender. Its first limits are ready at once
// (see Limits).
func NewRemoteHostRTPSender(cfg RemoteHostRTPSenderConfig) (*RemoteHostRTPSender, error) {
	if cfg.Hub == nil {
		return nil, errors.New("remotehost rtp sender: datagram hub is required")
	}
	// Zero says nothing yet: the link is being made anew just now.
	if most := cfg.Hub.MaxPayloadSize(); most > 0 && most < RemoteHostRTPMinDatagramMTU {
		return nil, errors.New("remotehost rtp sender: datagram MTU too small")
	}
	if cfg.SessionTag == 0 {
		cfg.SessionTag = RandomUint32NonZero()
	}
	if cfg.SSRC == 0 {
		cfg.SSRC = RandomUint32NonZero()
	}
	if cfg.FPS <= 0 {
		cfg.FPS = 60
	}
	now := time.Now()
	link, _ := readLink(cfg.Hub)
	filler, _ := cfg.Hub.(roadFiller)
	rate := cfg.Look.take()
	if rate == nil {
		rate = newPictureRate(link, filler != nil, now)
	}
	s := &RemoteHostRTPSender{
		hub:        cfg.Hub,
		filler:     filler,
		sessionTag: cfg.SessionTag,
		ssrc:       cfg.SSRC,
		fps:        cfg.FPS,
		cfg:        cfg,
		closed:     make(chan struct{}),
		sent:       make([]sentPacket, sentPackets),
		rate:       rate,
	}
	s.rate.fit(cfg.Width, cfg.Height, cfg.FPS)
	s.quality = newPictureQuality(s.rate.rate)
	s.stats.link = link
	s.nextLimitsLocked(now)
	s.unregister = cfg.Hub.Register(cfg.SessionTag, s.receive)
	s.readRoad(now)
	if c, ok := cfg.Hub.(roadChooser); ok {
		go s.chooseRoad(c)
	}
	return s, nil
}

// chooseRoad has the link take a road that carries pictures of full size for as
// long as the stream lasts. The road that is answered soonest may be a thin one.
func (s *RemoteHostRTPSender) chooseRoad(c roadChooser) {
	tick := time.NewTicker(chooseEvery)
	defer tick.Stop()
	for {
		s.mu.Lock()
		carries := s.rate.thin(time.Now())
		s.mu.Unlock()
		c.CarryScreen(fullSizeRate, carries)
		select {
		case <-s.closed:
			return
		case <-tick.C:
		}
	}
}

// SessionTag returns the datagram multiplexing tag assigned to this sender.
func (s *RemoteHostRTPSender) SessionTag() uint32 { return s.sessionTag }

// SSRC returns the RTP synchronization source identifier for this sender.
func (s *RemoteHostRTPSender) SSRC() uint32 { return s.ssrc }

// Limits returns what the encoder may use now.
func (s *RemoteHostRTPSender) Limits() StreamLimits {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.limits
}

// RoundTrip returns the newest round trip of the road.
func (s *RemoteHostRTPSender) RoundTrip() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stats.link.RTT
}

func (s *RemoteHostRTPSender) Close() {
	if s == nil {
		return
	}
	s.once.Do(func() {
		close(s.closed)
		if s.unregister != nil {
			s.unregister()
		}
		s.mu.Lock()
		if s.repeat != nil {
			s.repeat.Stop()
		}
		s.mu.Unlock()
	})
}

var errSenderClosed = errors.New("remotehost rtp sender closed")

// SendFrame puts one picture on the link and returns when the link has all of
// it. A picture the road cannot take at once waits here, with the encoder.
func (s *RemoteHostRTPSender) SendFrame(frame kongproto.RemoteHostFrame) error {
	select {
	case <-s.closed:
		return errSenderClosed
	default:
	}
	if frame.Keyframe {
		s.dropped.Store(false)
	}
	begun := time.Now()
	s.mu.Lock()
	s.sending = true
	if s.repeat != nil {
		s.repeat.Stop()
	}
	s.rate.fit(frame.Width, frame.Height, s.fps)
	if frame.Keyframe {
		s.full = int64(len(frame.Data))
		s.forgetSentLocked()
	}
	s.mu.Unlock()
	defer s.pictureSent()

	s.pt = remoteHostPayloadTypeForCodec(frame.Codec)
	payloads := s.payloader.packetize(frame.Codec, picturePart, frame.Data)
	if len(payloads) == 0 {
		return nil
	}
	var left int64
	for _, pl := range payloads {
		left += int64(len(pl)) + rtpPacketOverhead
	}
	// The link is asked before the picture reaches it: what waits there now has
	// waited since the picture before.
	s.room = 0
	if err := s.sendPackets(payloads, s.nextTimestamp(frame.PTSMicros), left); err != nil {
		return err
	}
	s.mu.Lock()
	s.stats.captureUs = keep(s.stats.captureUs, frame.Timing.CaptureDelayUs)
	s.stats.encodeUs = keep(s.stats.encodeUs, frame.Timing.EncodeDelayUs)
	s.stats.waitUs = time.Since(begun).Microseconds()
	s.repeats = 0
	s.armRepeatLocked()
	s.mu.Unlock()
	return nil
}

// pictureSent notes that nothing of a picture waits here any more. The road has
// yet to tell how it got along with it.
func (s *RemoteHostRTPSender) pictureSent() {
	s.mu.Lock()
	s.sending, s.sentAt = false, time.Now()
	s.watchLocked()
	s.mu.Unlock()
}

func keep(old, value int64) int64 {
	if value > 0 {
		return value
	}
	return old
}

// rtpPacketOverhead is what an RTP header and the link's own header add to a
// piece of a picture.
const rtpPacketOverhead = rtpHeaderSize + kongproto.IrohDgramHeaderSize

func (s *RemoteHostRTPSender) nextTimestamp(ptsMicros int64) uint32 {
	s.mu.Lock()
	defer s.mu.Unlock()
	ts := uint32((ptsMicros * 90) / 1000)
	if s.hasLast && ts == s.lastTS {
		// Every picture needs its own timestamp, or the viewer takes two of
		// them for one.
		ts++
	}
	s.lastTS, s.hasLast = ts, true
	return ts
}

// Drop gives up the picture that is on its way to the link, and those that come
// before the next full one.
func (s *RemoteHostRTPSender) Drop() {
	s.dropped.Store(true)
	s.mu.Lock()
	s.forgetSentLocked()
	s.mu.Unlock()
	if s.cfg.OnHold != nil {
		s.cfg.OnHold(0)
	}
}

// sendPackets sends the pieces of one picture and their parity.
func (s *RemoteHostRTPSender) sendPackets(payloads [][]byte, ts uint32, left int64) error {
	for i, payload := range payloads {
		if err := s.waitForRoom(left); err != nil {
			return err
		}
		if s.dropped.Load() {
			return nil
		}
		last := i == len(payloads)-1
		if err := s.sendPacket(payload, ts, last); err != nil {
			return err
		}
		left -= int64(len(payload)) + rtpPacketOverhead
		s.sendParity(last)
	}
	s.look(time.Now(), left)
	return nil
}

func (s *RemoteHostRTPSender) sendPacket(payload []byte, ts uint32, last bool) error {
	s.mu.Lock()
	seq := s.seq
	s.seq++
	pkt := rtp.Packet{Header: rtp.Header{
		Version: 2, PayloadType: s.pt, SequenceNumber: seq, Timestamp: ts, SSRC: s.ssrc, Marker: last,
	}, Payload: payload}
	raw, err := pkt.Marshal()
	if err == nil {
		s.last = int(seq) % sentPackets
		s.sent[s.last] = sentPacket{seq: seq, raw: raw, at: time.Now()}
		s.stats.packets++
	}
	s.mu.Unlock()
	if err != nil {
		return err
	}
	if err := s.send(kongproto.IrohDgramKindRTP, raw); err != nil {
		return err
	}
	s.pictures.Add(int64(len(raw) + kongproto.IrohDgramHeaderSize))
	return nil
}

func (s *RemoteHostRTPSender) send(kind byte, raw []byte) error {
	if err := s.hub.Send(s.sessionTag, kind, raw); err != nil {
		return err
	}
	n := int64(len(raw) + kongproto.IrohDgramHeaderSize)
	s.own.Add(n)
	s.room -= n
	return nil
}

// sendParity sends the parity packets that are due after a packet of a picture,
// or after its last one.
func (s *RemoteHostRTPSender) sendParity(last bool) {
	s.mu.Lock()
	rows := s.parity.due(last, s.rate.loss.share(), s.stats.link.RTT, s.rate.rate)
	if rows == 0 {
		s.mu.Unlock()
		return
	}
	// The last packets, as far as they are of the last moments.
	var raws [][]byte
	now := time.Now()
	for seq := s.seq - 1; len(raws) < parityReach; seq-- {
		p := &s.sent[int(seq)%sentPackets]
		if p.seq != seq || len(p.raw) == 0 || now.Sub(p.at) > parityAge {
			break
		}
		raws = append(raws, p.raw)
	}
	slices.Reverse(raws)
	first := s.seq - uint16(len(raws))
	s.stats.parity += rows
	number := s.parity.number
	s.parity.number += byte(rows)
	s.mu.Unlock()
	for i := range rows {
		if p := encodeParity(128|(number+byte(i)), first, raws); len(p) > 0 {
			_ = s.send(kongproto.IrohDgramKindParity, p)
		}
	}
}

// waitForRoom returns once the link takes another packet. left is what still
// has to go of this picture.
func (s *RemoteHostRTPSender) waitForRoom(left int64) error {
	for s.room <= 0 && !s.dropped.Load() {
		if s.look(time.Now(), left) {
			return nil
		}
		time.Sleep(roomCheck)
		select {
		case <-s.closed:
			return errSenderClosed
		default:
		}
	}
	return nil
}

// look asks the link how it does and draws the conclusions: the rate, the hold
// on the encoder, and whether there is room for more of the picture, of which
// left bytes still have to go.
func (s *RemoteHostRTPSender) look(now time.Time, left int64) bool {
	road, ok := s.readRoad(now)
	if !ok {
		s.room = math.MaxInt64
		return true
	}
	if s.dropped.Load() {
		return true
	}
	s.hold(now, s.gone(road, left))
	s.room = s.repeatMissing(now, road.ahead)
	return s.room > 0
}

// roadNow is what a look at the road has shown.
type roadNow struct {
	link    kongproto.LinkReading
	leaves  float64       // bit/s at which what waits leaves for good
	waiting int64         // bytes that do, in the link and to be repeated
	behind  time.Duration // how long the road still needs for what is on the way
	ahead   int64         // bytes the link may get now
}

// gone returns how long it takes until what waits has left, with left bytes of
// the picture on its way and the pictures behind it.
func (s *RemoteHostRTPSender) gone(road roadNow, left int64) time.Duration {
	left += road.waiting
	if s.cfg.Behind != nil {
		left += s.cfg.Behind()
	}
	return time.Duration(float64(left*8)/road.leaves*float64(time.Second)) + road.behind
}

// readRoad asks the link how it does and lets the rate follow.
func (s *RemoteHostRTPSender) readRoad(now time.Time) (road roadNow, ok bool) {
	link, ok := readLink(s.hub)
	if !ok {
		return road, false
	}
	s.mu.Lock()
	// So many packets lost at once mean that the road was silent for a moment.
	// The viewer hears of it only by the next picture, and would ask for a full
	// one then.
	gone := float64(link.Lost)-float64(s.stats.link.Lost) >= tooManyMissing/s.rate.share() && !s.rate.filling.settling(now)
	s.stats.link = link
	s.rate.observe(now, link, s.own.Load(), s.pictures.Load())
	road = roadNow{link, s.rate.leaves(link), s.rate.waiting(link) + s.missingLocked(), s.rate.behind(now), s.rate.ahead(link)}
	changed := s.nextLimitsLocked(now)
	if s.rate.filling.on() {
		s.watchLocked()
	}
	s.mu.Unlock()
	if changed && s.cfg.OnLimits != nil {
		s.cfg.OnLimits()
	}
	if gone && s.cfg.OnPLI != nil {
		s.cfg.OnPLI()
	}
	return road, true
}

func (s *RemoteHostRTPSender) watchLocked() {
	if !s.watched {
		s.watched = true
		go s.watchRoad()
	}
}

// watchRoad looks at the road for as long as it has something to tell: while it
// is kept full, also when the screen stands still, and after a picture until all
// of it has been answered. A single large one says what the road carries, and
// nobody else asks before the next one comes. Packets that have to be repeated
// go out in between, as the road has room for them.
func (s *RemoteHostRTPSender) watchRoad() {
	tick := time.NewTicker(roadLook)
	defer tick.Stop()
	filled := false
	for {
		now := time.Now()
		road, ok := s.readRoad(now)
		s.mu.Lock()
		filling, full, pace, sending := s.rate.filling.on(), s.rate.filling.full, s.rate.pace(now, road.link), s.sending
		s.watched = filling || ok && (sending || len(s.missing) > 0 || s.rate.unanswered(now, s.sentAt) || s.rate.guess)
		on := s.watched
		s.mu.Unlock()
		if filling || filled {
			s.filler.FillRoad(holdAtMost, pace)
			if full {
				s.filler.RoadWasFull()
			}
		}
		filled = filling
		if ok && !sending && !s.dropped.Load() {
			s.hold(now, s.gone(road, 0))
			s.repeatMissing(now, road.ahead)
		}
		if !on {
			return
		}
		select {
		case <-s.closed:
			if filling {
				s.filler.FillRoad(0, 0)
			}
			return
		case <-tick.C:
		}
	}
}

// hold keeps the encoder waiting until what waits here is nearly gone.
func (s *RemoteHostRTPSender) hold(now time.Time, gone time.Duration) {
	if s.cfg.OnHold == nil {
		return
	}
	s.holding.Lock()
	defer s.holding.Unlock()
	rest := max(0, min(gone-encoderLead, holdAtMost))
	held := now.Before(s.heldUntil)
	if rest == 0 && !held {
		return
	}
	until := now.Add(rest)
	if d := until.Sub(s.heldUntil); rest > 0 && d > -4*time.Millisecond && d < 4*time.Millisecond {
		return
	}
	s.mu.Lock()
	if held {
		s.stats.held += now.Sub(s.heldFrom)
	} else {
		s.stats.held += s.heldUntil.Sub(s.heldFrom)
		s.stats.holds++
	}
	s.mu.Unlock()
	s.heldFrom, s.heldUntil = now, until
	s.cfg.OnHold(rest)
}

// nextLimitsLocked works out what the encoder may use and reports whether that
// differs enough from before to tell it.
func (s *RemoteHostRTPSender) nextLimitsLocked(now time.Time) bool {
	bps := s.rate.forPictures()
	s.quality.follow(now, bps)
	next := StreamLimits{BitrateBps: int(bps), MaxFPS: s.fps, Scale: s.quality.scale, State: "normal"}
	if s.quality.fps < 60 {
		next.MaxFPS = min(s.quality.fps, s.fps)
	}
	switch {
	case s.rate.eased(now):
		next.State = "congested"
	case s.rate.loss.share() >= 0.01:
		next.State = "random_loss"
	}
	was := s.limits
	if math.Abs(float64(next.BitrateBps-was.BitrateBps)) < 0.04*float64(was.BitrateBps) &&
		next.MaxFPS == was.MaxFPS && next.Scale == was.Scale && next.State == was.State {
		return false
	}
	s.limits = next
	return true
}

// SendAudio sends one encoded piece of sound. It may run beside SendFrame, so
// sound passes a picture that waits.
func (s *RemoteHostRTPSender) SendAudio(frame kongproto.RemoteHostFrame) error {
	if s == nil || len(frame.Data) == 0 {
		return errors.New("audio datagram unavailable")
	}
	sr := uint32(frame.Width)
	if sr == 0 {
		sr = 48_000
	}
	ch := uint16(frame.Height)
	if ch == 0 {
		ch = 2
	}
	pkt := encodeRemoteHostAudioDatagram(frame.PTSMicros, sr, ch, frame.Data)
	if len(pkt) > s.hub.MaxPayloadSize() {
		return errors.New("audio datagram exceeds MTU")
	}
	if err := s.hub.Send(s.sessionTag, kongproto.IrohDgramKindAudio, pkt); err != nil {
		return err
	}
	s.own.Add(int64(len(pkt) + kongproto.IrohDgramHeaderSize))
	return nil
}

// receive takes the viewer's datagrams.
func (s *RemoteHostRTPSender) receive(kind byte, payload []byte) {
	switch kind {
	case kongproto.IrohDgramKindInput:
		if s.cfg.OnInput != nil && len(payload) > 0 {
			s.cfg.OnInput(append([]byte(nil), payload...))
		}
	case kongproto.IrohDgramKindRTCP:
		pkts, err := rtcp.Unmarshal(append([]byte(nil), payload...))
		if err != nil {
			return
		}
		for _, pkt := range pkts {
			switch p := pkt.(type) {
			case *rtcp.PictureLossIndication, *rtcp.FullIntraRequest:
				if s.cfg.OnPLI != nil {
					s.cfg.OnPLI()
				}
			case *rtcp.TransportLayerNack:
				s.sendAgain(p)
			}
		}
	}
}

// sendAgain repeats the packets a viewer misses. They pass a picture that
// waits: the viewer can show nothing newer without them.
func (s *RemoteHostRTPSender) sendAgain(asked *rtcp.TransportLayerNack) {
	if s.dropped.Load() {
		return
	}
	now := time.Now()
	s.mu.Lock()
	for _, pair := range asked.Nacks {
		for _, seq := range pair.PacketList() {
			p := &s.sent[int(seq)%sentPackets]
			if p.seq != seq || len(p.raw) == 0 || p.missing || now.Before(p.again) {
				continue
			}
			p.missing = true
			s.missing = append(s.missing, seq)
			s.stats.asked++
		}
	}
	slices.SortFunc(s.missing, func(a, b uint16) int { return int(s.seq-b) - int(s.seq-a) })
	bytes := s.missingLocked()
	full := s.full > 0 && bytes > s.full
	s.mu.Unlock()

	road, ok := s.readRoad(now)
	if !ok {
		road.ahead = math.MaxInt64
	} else if full && road.leaves*repeatsAtMost.Seconds() < float64(8*road.waiting) && s.cfg.OnPLI != nil {
		s.cfg.OnPLI()
	}
	s.repeatMissing(now, road.ahead)
	s.mu.Lock()
	if len(s.missing) > 0 {
		s.watchLocked()
	}
	s.mu.Unlock()
}

// missingLocked returns how many bytes wait to be repeated.
func (s *RemoteHostRTPSender) missingLocked() (bytes int64) {
	for _, seq := range s.missing {
		if p := &s.sent[int(seq)%sentPackets]; p.seq == seq {
			bytes += int64(len(p.raw) + kongproto.IrohDgramHeaderSize)
		}
	}
	return bytes
}

// forgetSentLocked forgets what has gone out so far. A full picture needs nothing
// that came before it, so nobody gets any of that again.
func (s *RemoteHostRTPSender) forgetSentLocked() {
	clear(s.sent)
	s.missing = s.missing[:0]
}

// repeatMissing repeats packets as long as there is room for them, and returns
// what is left of it.
func (s *RemoteHostRTPSender) repeatMissing(now time.Time, room int64) int64 {
	s.mu.Lock()
	var raws [][]byte
	taken := 0
	for _, seq := range s.missing {
		if room <= 0 {
			break
		}
		taken++
		p := &s.sent[int(seq)%sentPackets]
		if p.seq != seq {
			continue // so many others have gone out since
		}
		n := int64(len(p.raw) + kongproto.IrohDgramHeaderSize)
		room -= n
		// The viewer asks again when a round trip has passed, but the answer to
		// the first time may still wait in the link.
		p.missing = false
		p.again = now.Add(s.takes(n) + max(s.stats.link.RTT*3/4, 5*time.Millisecond))
		raws = append(raws, p.raw)
	}
	s.missing = slices.Delete(s.missing, 0, taken)
	s.mu.Unlock()
	for _, raw := range raws {
		if s.hub.Send(s.sessionTag, kongproto.IrohDgramKindRTP, raw) == nil {
			n := int64(len(raw) + kongproto.IrohDgramHeaderSize)
			s.own.Add(n)
			s.pictures.Add(n)
		}
	}
	return room
}

// takes returns how long it takes until so many bytes have left, behind those
// that wait.
func (s *RemoteHostRTPSender) takes(bytes int64) time.Duration {
	link := s.stats.link
	return time.Duration(float64((s.rate.waiting(link)+bytes)*8) / s.rate.leaves(link) * float64(time.Second))
}

// repeatWaits are the times between the repeats of a last packet. They reach
// beyond the silences a road comes back from.
var repeatWaits = [...]time.Duration{
	20 * time.Millisecond, 60 * time.Millisecond, 300 * time.Millisecond, time.Second, 3 * time.Second,
}

// armRepeatLocked sends the last packet of a picture once more when no other
// picture follows. A viewer notices a missing packet by the one after it, so
// without this a lost end of the last picture stays unseen until the screen
// changes again.
func (s *RemoteHostRTPSender) armRepeatLocked() {
	if s.repeats == len(repeatWaits) {
		return
	}
	wait := repeatWaits[s.repeats]
	if s.repeats == 1 {
		wait = max(wait, s.stats.link.RTT)
	}
	s.repeats++
	if s.repeat == nil {
		s.repeat = time.AfterFunc(wait, s.repeatLast)
		return
	}
	s.repeat.Reset(wait)
}

func (s *RemoteHostRTPSender) repeatLast() {
	select {
	case <-s.closed:
		return
	default:
	}
	s.mu.Lock()
	raw := s.sent[s.last].raw
	s.armRepeatLocked()
	s.mu.Unlock()
	if len(raw) > 0 && s.hub.Send(s.sessionTag, kongproto.IrohDgramKindRTP, raw) == nil {
		s.own.Add(int64(len(raw) + kongproto.IrohDgramHeaderSize))
	}
}
