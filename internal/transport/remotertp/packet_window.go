package remotertp

import (
	"time"

	"github.com/pion/rtp"
	"kong/internal/kongproto"
)

const (
	// windowPackets is how many packets a viewer knows of at a time. More
	// than that is missing only after a silence of seconds, when the stream
	// has to begin again anyway.
	windowPackets = 4096
	// packetsKept is how many packets of finished pictures stay, for parity
	// that also covers them.
	packetsKept = 2 * parityReach
)

// packetSource says how a packet came.
type packetSource uint8

const (
	packetMissing packetSource = iota
	packetArrived
	packetRepeated // after it was asked for
	packetWorkedOut
	packetGivenUp
)

type packetSlot struct {
	n      int64
	source packetSource
	at     time.Time // when it came, or when it turned out to be missing
	asked  time.Time
	asks   int

	raw       []byte
	payload   []byte
	timestamp uint32
	codec     kongproto.RemoteHostCodec // of its picture
	last      bool                      // of its picture
	full      bool                      // part of a picture that needs no other
}

// packetWindow puts the packets of a stream in the order in which they were
// sent, knows which are missing, and finds the pictures that are complete.
type packetWindow struct {
	slots []packetSlot

	begun   bool
	first   int64 // the picture to show next begins here
	next    int64 // everything from first up to here is there
	end     int64 // one after the newest packet known of
	missing int   // packets missing from first to end
	full    int64 // the newest packet of a full picture; before first if there is none
	broken  bool  // so much was missing that the window began again
	opens   opening
}

// opening is what the last full picture began with.
type opening struct {
	codec kongproto.RemoteHostCodec
	kind  byte // as from opener; zero for unknown
}

func newPacketWindow() *packetWindow {
	return &packetWindow{slots: make([]packetSlot, windowPackets)}
}

func (w *packetWindow) slot(n int64) *packetSlot { return &w.slots[n&(windowPackets-1)] }

// number returns the full number of a packet from the 16 bits on the wire.
func (w *packetWindow) number(seq uint16) int64 {
	if !w.begun {
		return int64(seq) + 1<<16
	}
	return w.end + int64(int16(seq-uint16(w.end)))
}

// have returns the bytes of packet n, or nil.
func (w *packetWindow) have(n int64) []byte {
	if s := w.slot(n); s.n == n && w.begun && n < w.end {
		return s.raw
	}
	return nil
}

// expect takes in that all packets before end have been sent.
func (w *packetWindow) expect(now time.Time, end int64) {
	if !w.begun {
		return
	}
	if end-w.first > windowPackets-packetsKept {
		// The stream went on far beyond what the window holds.
		w.begin(end)
		w.broken = true
		return
	}
	for ; w.end < end; w.end++ {
		*w.slot(w.end) = packetSlot{n: w.end, at: now}
		w.missing++
	}
}

// begin has the window start at packet n.
func (w *packetWindow) begin(n int64) {
	w.begun = true
	w.first, w.next, w.end = n, n, n
	w.missing, w.full = 0, n-1
}

// put takes in one packet and reports whether it is new and wanted.
func (w *packetWindow) put(now time.Time, n int64, raw []byte, pkt *rtp.Packet, source packetSource) bool {
	if !w.begun {
		w.begin(n)
	}
	if n < w.first {
		return false
	}
	w.expect(now, n+1)
	if n < w.first {
		// The window has just begun again behind this packet.
		w.begin(n)
		w.expect(now, n+1)
	}
	s := w.slot(n)
	if s.source != packetMissing {
		return false
	}
	if source == packetArrived && s.asks > 0 {
		source = packetRepeated
	}
	s.source, s.at = source, now
	s.raw, s.payload = raw, pkt.Payload
	s.timestamp, s.last = pkt.Timestamp, pkt.Marker
	s.codec = codecOfPayloadType(pkt.PayloadType)
	if s.full = isFullPicturePart(s.codec, pkt.Payload); s.full {
		w.full = max(w.full, n)
	}
	w.missing--
	return true
}

func (s *packetSlot) there() bool { return s.raw != nil }

// complete returns the range of the picture to show next once all of it is
// there. dropped is set when the host stopped in the middle of that picture and
// went on with another, which it does only for a full one.
func (w *packetWindow) complete() (from, to int64, ok, dropped bool) {
	for w.next < w.end {
		s := w.slot(w.next)
		if !s.there() {
			return 0, 0, false, false
		}
		if s.timestamp != w.slot(w.first).timestamp {
			w.goOn(w.next)
			return 0, 0, false, true
		}
		w.next++
		if s.last {
			return w.first, w.next, true, false
		}
	}
	return 0, 0, false, false
}

// around returns the range of the picture that packet n belongs to, if it is a
// full one and all of it is there.
func (w *packetWindow) around(n int64) (from, to int64, ok bool) {
	if n < w.first || n >= w.end || !w.slot(n).there() {
		return 0, 0, false
	}
	timestamp := w.slot(n).timestamp
	for from = n; ; from-- {
		if from == w.first {
			// Nothing is known of the packet before.
			if s := w.slot(from); !isPictureStart(s.codec, s.payload) {
				return 0, 0, false
			}
			break
		}
		before := w.slot(from - 1)
		if !before.there() {
			if !w.begins(from) {
				return 0, 0, false
			}
			break
		}
		if before.last || before.timestamp != timestamp {
			break
		}
	}
	full := false
	for to = from; to < w.end; {
		s := w.slot(to)
		if !s.there() || s.timestamp != timestamp {
			return 0, 0, false
		}
		full = full || s.full
		to++
		if s.last {
			return from, to, full
		}
	}
	return 0, 0, false
}

// begins reports whether packet n is the first of its picture, when the one
// before is missing. Only some hosts begin a full picture with parameter sets,
// so what another one began with tells.
func (w *packetWindow) begins(n int64) bool {
	s := w.slot(n)
	kind := opener(s.codec, s.payload)
	return isPictureStart(s.codec, s.payload) && (kind == nalSPS || kind == nalVPS || w.opens == opening{s.codec, kind})
}

// newestFull returns the range of the newest full picture of which anything has
// come, and false when there is none. Packets that are missing next to it may
// belong to it.
func (w *packetWindow) newestFull() (from, to int64, ok bool) {
	if w.full < w.first {
		return 0, 0, false
	}
	timestamp := w.slot(w.full).timestamp
	for from = w.full; from > w.first; from-- {
		before := w.slot(from - 1)
		if before.there() && before.timestamp != timestamp || !before.there() && w.slot(from).there() && w.begins(from) {
			break
		}
	}
	for to = w.full + 1; to < w.end; to++ {
		if s := w.slot(to); s.there() && s.timestamp != timestamp {
			break
		}
	}
	return from, to, true
}

// missingSince returns how many packets are missing from n on.
func (w *packetWindow) missingSince(n int64) (missing int) {
	for ; n < w.end; n++ {
		if w.slot(n).source == packetMissing {
			missing++
		}
	}
	return missing
}

// payloads returns the pieces of a picture.
func (w *packetWindow) payloads(from, to int64) [][]byte {
	out := make([][]byte, 0, to-from)
	for n := from; n < to; n++ {
		out = append(out, w.slot(n).payload)
	}
	return out
}

// goOn has the next picture begin at n, and gives up what is missing before.
func (w *packetWindow) goOn(n int64) {
	if s := w.slot(w.first); s.n == w.first && s.there() && s.full && n > w.first {
		w.opens = opening{s.codec, opener(s.codec, s.payload)}
	}
	for i := w.first; i < n; i++ {
		if s := w.slot(i); s.source == packetMissing {
			s.source = packetGivenUp
			w.missing--
		}
	}
	for i := max(w.first-packetsKept, 0); i < n-packetsKept; i++ {
		if s := w.slot(i); s.n == i {
			s.raw, s.payload = nil, nil
		}
	}
	w.first, w.next = n, n
}

// isPictureStart reports whether a piece is the first of its picture.
func isPictureStart(codec kongproto.RemoteHostCodec, payload []byte) bool {
	_, begins, first := nalOf(codec, payload)
	return begins && (first || opener(codec, payload) != nalSlice)
}

const (
	nalSlice = 1  // of any kind, from opener
	nalSPS   = 7  // the first of the parameter sets in H.264
	nalVPS   = 32 // and in HEVC
)

// opener returns the type of the NAL unit a piece belongs to, or of the first
// one it holds, with one value for all slices.
func opener(codec kongproto.RemoteHostCodec, payload []byte) byte {
	kind, _, _ := nalOf(codec, payload)
	if codec == kongproto.RemoteHostCodecHEVC && kind < 32 || codec != kongproto.RemoteHostCodecHEVC && kind <= 5 {
		return nalSlice
	}
	return kind
}

// isFullPicturePart reports whether a piece belongs to a picture that needs no
// other.
func isFullPicturePart(codec kongproto.RemoteHostCodec, payload []byte) bool {
	kind, _, _ := nalOf(codec, payload)
	if codec == kongproto.RemoteHostCodecHEVC {
		return kind >= 16 && kind <= 21 || kind >= 32 && kind <= 34 // IRAP slices, parameter sets
	}
	return kind == 5 || kind == 7 || kind == 8 // IDR slices, parameter sets
}

// nalOf returns the type of the NAL unit a piece belongs to, or of the first
// one it holds, whether that begins here, and for a slice whether it is the
// first of its picture: both codecs say so in the first bit of its header.
func nalOf(codec kongproto.RemoteHostCodec, p []byte) (kind byte, begins, first bool) {
	bit := func(i int) bool { return len(p) > i && p[i]&0x80 != 0 }
	at := func(i int) byte {
		if len(p) > i {
			return p[i]
		}
		return 0
	}
	if codec == kongproto.RemoteHostCodecHEVC {
		switch kind = at(0) >> 1 & 0x3f; kind {
		case 48: // several NAL units, each after its length
			return at(4) >> 1 & 0x3f, len(p) > 4, bit(6)
		case 49: // a fragment
			return at(2) & 0x3f, bit(2), bit(2) && bit(3)
		}
		return kind, true, bit(2)
	}
	switch kind = at(0) & 0x1f; kind {
	case 24:
		return at(3) & 0x1f, len(p) > 3, bit(4)
	case 28:
		return at(1) & 0x1f, bit(1), bit(1) && bit(2)
	}
	return kind, true, bit(1)
}
