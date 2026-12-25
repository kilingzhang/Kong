package remotertp

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"testing"

	"github.com/pion/rtp"
	"kong/internal/kongproto"
	"pgregory.net/rapid"
)

// The generators below produce access units shaped like encoder output:
// length-prefixed NAL units whose bodies respect the Annex B rules every
// H.264/HEVC encoder obeys (emulation prevention: no 00 00 0x with x <= 3
// inside a NAL, and no trailing zero byte). Bodies are biased towards 0/1/2/3
// bytes so near-start-code patterns are common.

func drawNALBody(t *rapid.T, n int) []byte {
	b := rapid.SliceOfN(rapid.OneOf(rapid.Byte(), rapid.SampledFrom([]byte{0, 0, 1, 2, 3})), n, n).Draw(t, "nalBody")
	sanitizeNALBody(b)
	return b
}

func sanitizeNALBody(b []byte) {
	for i := 2; i < len(b); i++ {
		if b[i-2] == 0 && b[i-1] == 0 && b[i] <= 3 {
			b[i] |= 0x80
		}
	}
	if n := len(b); n > 0 && b[n-1] == 0 {
		b[n-1] = 0x80
	}
}

func avccFromNALs(nals [][]byte) []byte {
	var out []byte
	for _, n := range nals {
		out = binary.BigEndian.AppendUint32(out, uint32(len(n)))
		out = append(out, n...)
	}
	return out
}

func h264NAL(t *rapid.T, nalType byte, maxBody int) []byte {
	nri := byte(rapid.IntRange(0, 3).Draw(t, "nri"))
	body := drawNALBody(t, rapid.IntRange(1, maxBody).Draw(t, "nalLen"))
	return append([]byte{nri<<5 | nalType}, body...)
}

func hevcNAL(t *rapid.T, nalType byte, maxBody int) []byte {
	tid := byte(rapid.IntRange(1, 7).Draw(t, "tid"))
	body := drawNALBody(t, rapid.IntRange(1, maxBody).Draw(t, "nalLen"))
	return append([]byte{nalType << 1, tid}, body...)
}

// drawEncoderFrame draws one access unit. The full pictures of a stream all
// begin alike: with parameter sets or without, and maybe with an SEI. Every
// picture ends with 1..3 slices of up to maxSlice bytes.
func drawEncoderFrame(t *rapid.T, codec kongproto.RemoteHostCodec, keyframe, sets, sei bool, maxSlice int) []byte {
	var nals [][]byte
	slices := rapid.IntRange(1, 3).Draw(t, "slices")
	if codec == kongproto.RemoteHostCodecHEVC {
		if keyframe && sets {
			nals = append(nals, hevcNAL(t, 32, 30), hevcNAL(t, 33, 60), hevcNAL(t, 34, 20))
		}
		if sei {
			nals = append(nals, hevcNAL(t, 39, 40))
		}
		sliceType := byte(1)
		if keyframe {
			sliceType = rapid.SampledFrom([]byte{19, 20, 21}).Draw(t, "irapType")
		}
		for i := 0; i < slices; i++ {
			nals = append(nals, markSlice(hevcNAL(t, sliceType, maxSlice), 2, i == 0))
		}
		return avccFromNALs(nals)
	}
	if keyframe && sets {
		nals = append(nals, h264NAL(t, 7, 60), h264NAL(t, 8, 20))
	}
	if sei {
		nals = append(nals, h264NAL(t, 6, 40))
	}
	sliceType := byte(1)
	if keyframe {
		sliceType = 5
	}
	for i := 0; i < slices; i++ {
		nals = append(nals, markSlice(h264NAL(t, sliceType, maxSlice), 1, i == 0))
	}
	return avccFromNALs(nals)
}

// markSlice sets the first bit after the header of a slice, which in both
// codecs says whether it is the first one of its picture.
func markSlice(nal []byte, header int, first bool) []byte {
	if first {
		nal[header] |= 0x80
	} else if nal[header] &= 0x7f; nal[header] == 0 {
		nal[header] = 0x40
	}
	return nal
}

func drawCodec(t *rapid.T) kongproto.RemoteHostCodec {
	return rapid.SampledFrom([]kongproto.RemoteHostCodec{kongproto.RemoteHostCodecH264, kongproto.RemoteHostCodecHEVC}).Draw(t, "codec")
}

// testStream is what a host sends: pictures, cut into packets with numbers in a
// row.
type testStream struct {
	codec     kongproto.RemoteHostCodec
	sets, sei map[kongproto.RemoteHostCodec]bool // the full pictures begin with parameter sets, or have an SEI
	payloader remoteHostRTPPayloader
	mtu       int
	seq       uint16
	timestamp uint32
	pictures  []testPicture
	packets   []testPacket
}

type testPicture struct {
	codec     kongproto.RemoteHostCodec
	data      []byte
	full      bool
	timestamp uint32
	first     int // its first packet, and one after its last
	end       int
}

type testPacket struct {
	picture int
	seq     uint16
	raw     []byte
}

const testSSRC = 0x1111

func newTestStream(codec kongproto.RemoteHostCodec, mtu int, seq uint16, timestamp uint32) *testStream {
	return &testStream{codec: codec, mtu: mtu, seq: seq, timestamp: timestamp}
}

// add cuts one more picture into packets and returns them.
func (s *testStream) add(data []byte, full bool, step uint32) ([]testPacket, error) {
	payloads := s.payloader.packetize(s.codec, uint16(s.mtu), data)
	if len(payloads) == 0 {
		return nil, fmt.Errorf("a picture of %d bytes gave no packets", len(data))
	}
	s.timestamp += step
	p := testPicture{codec: s.codec, data: data, full: full, timestamp: s.timestamp, first: len(s.packets)}
	for i, payload := range payloads {
		if len(payload) == 0 || len(payload) > s.mtu {
			return nil, fmt.Errorf("piece %d is %d bytes at a limit of %d", i, len(payload), s.mtu)
		}
		pkt := rtp.Packet{Header: rtp.Header{
			Version: 2, PayloadType: remoteHostPayloadTypeForCodec(s.codec), SequenceNumber: s.seq,
			Timestamp: s.timestamp, SSRC: testSSRC, Marker: i == len(payloads)-1,
		}, Payload: payload}
		raw, err := pkt.Marshal()
		if err != nil {
			return nil, err
		}
		s.packets = append(s.packets, testPacket{picture: len(s.pictures), seq: s.seq, raw: raw})
		s.seq++
	}
	p.end = len(s.packets)
	s.pictures = append(s.pictures, p)
	return s.packets[p.first:], nil
}

// largestPart is the most a host puts of a picture into one packet. Those of
// versions up to 0.2.69-beta.6 choose it by what their link takes at the moment.
const largestPart = 1380

// drawStream begins a stream at zero, or where its numbers and timestamps soon
// begin again at zero.
func drawStream(t *rapid.T) *testStream {
	seq, timestamp := uint16(0), uint32(0)
	if rapid.Bool().Draw(t, "wraps") {
		seq, timestamp = -uint16(rapid.IntRange(1, 60).Draw(t, "before")), 1<<32-20_000
	}
	s := newTestStream(drawCodec(t), rapid.IntRange(256, largestPart).Draw(t, "mtu"), seq, timestamp)
	s.sets, s.sei = map[kongproto.RemoteHostCodec]bool{}, map[kongproto.RemoteHostCodec]bool{}
	for _, codec := range []kongproto.RemoteHostCodec{kongproto.RemoteHostCodecH264, kongproto.RemoteHostCodecHEVC} {
		s.sets[codec], s.sei[codec] = rapid.Bool().Draw(t, "sets"), rapid.Bool().Draw(t, "sei")
	}
	return s
}

// draw adds one picture like those of an encoder. A full one may be of another
// codec than those before.
func (s *testStream) draw(t *rapid.T, full bool, maxSlice int) []testPacket {
	if full {
		s.codec = drawCodec(t)
	}
	sei := full && s.sei[s.codec] || !full && rapid.Bool().Draw(t, "sei")
	pkts, err := s.add(drawEncoderFrame(t, s.codec, full, s.sets[s.codec], sei, maxSlice), full, uint32(rapid.IntRange(1, 9000).Draw(t, "step")))
	if err != nil {
		t.Fatal(err)
	}
	return pkts
}

// shown checks that got holds only whole pictures of the stream, in the order in
// which they were sent and each once, and returns which.
func (s *testStream) shown(got []kongproto.RemoteHostFrame) ([]int, error) {
	var out []int
	next := 0
	for n, f := range got {
		for next < len(s.pictures) && int64(s.pictures[next].timestamp)*1000/90 != f.PTSMicros {
			next++
		}
		if next == len(s.pictures) {
			return out, fmt.Errorf("picture %d shown (at %d) was not sent after the one before", n, f.PTSMicros)
		}
		p := s.pictures[next]
		if f.Keyframe != p.full || f.Codec != p.codec || !bytes.Equal(f.Data, p.data) {
			return out, fmt.Errorf("picture %d shown: %d bytes, full=%v, %s; sent: %d bytes, full=%v, %s",
				n, len(f.Data), f.Keyframe, f.Codec, len(p.data), p.full, p.codec)
		}
		// Every picture builds on the one before it, a full one on none.
		if len(out) > 0 && out[len(out)-1] != next-1 && !p.full || len(out) == 0 && !p.full {
			return out, fmt.Errorf("picture %d was shown without the one before it", next)
		}
		out = append(out, next)
		next++
	}
	return out, nil
}

// TestProof_PacketizeFitsAndRoundTripsForEveryLegalMTU proves, for a fixed set
// of representative pictures, that for every packet size a host can choose the
// pieces are not empty, fit, and give back the same picture.
// Domain: all 1,125 sizes 256..1380 x 2 codecs x 4 pictures = 9,000.
func TestProof_PacketizeFitsAndRoundTripsForEveryLegalMTU(t *testing.T) {
	fill := func(n int, hdr ...byte) []byte {
		b := make([]byte, n)
		for i := range b {
			b[i] = byte(i*37 + 11)
		}
		copy(b, hdr)
		sanitizeNALBody(b[len(hdr):])
		return b
	}
	pictures := map[kongproto.RemoteHostCodec][][]byte{
		kongproto.RemoteHostCodecH264: {
			avccFromNALs([][]byte{fill(31, 0x67), fill(9, 0x68), fill(4000, 0x65)}),
			avccFromNALs([][]byte{fill(2, 0x65)}),
			avccFromNALs([][]byte{fill(20, 0x06), fill(1379, 0x65), fill(1381, 0x65)}),
			avccFromNALs([][]byte{fill(257, 0x65), fill(255, 0x65), fill(2763, 0x65)}),
		},
		kongproto.RemoteHostCodecHEVC: {
			avccFromNALs([][]byte{fill(24, 32<<1, 1), fill(40, 33<<1, 1), fill(8, 34<<1, 1), fill(4000, 19<<1, 1)}),
			avccFromNALs([][]byte{fill(3, 19<<1, 1)}),
			avccFromNALs([][]byte{fill(20, 39<<1, 1), fill(1378, 19<<1, 1), fill(1381, 19<<1, 1)}),
			avccFromNALs([][]byte{fill(254, 21<<1, 2), fill(255, 21<<1, 2), fill(2763, 21<<1, 2)}),
		},
	}
	cases := 0
	for codec, all := range pictures {
		s := newTestStream(codec, 0, 0, 1<<32-90000)
		v := newTestViewer()
		for mtu := 256; mtu <= largestPart; mtu++ {
			s.mtu = mtu
			for i, data := range all {
				cases++
				pkts, err := s.add(data, true, 1500)
				if err != nil {
					t.Fatalf("%s size=%d picture=%d: %v", codec, mtu, i, err)
				}
				v.takeAll(pkts)
				if len(v.got) != 1 || !bytes.Equal(v.got[0].Data, data) || !v.got[0].Keyframe {
					t.Fatalf("%s size=%d picture=%d: %d pictures shown, or another one", codec, mtu, i, len(v.got))
				}
				v.got = v.got[:0]
			}
		}
		if v.full != 0 || len(v.asked) != 0 {
			t.Fatalf("%s: asked for %d packets and %d full pictures on a road that loses nothing", codec, len(v.asked), v.full)
		}
	}
	if cases != 9000 {
		t.Fatalf("%d cases, want 9000", cases)
	}
}
