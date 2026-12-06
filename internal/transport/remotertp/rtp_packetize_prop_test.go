package remotertp

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"testing"
	"time"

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

// drawEncoderFrame draws one access unit. Keyframes may start with parameter
// sets and an SEI; every frame ends with 1..3 slices of up to maxSlice bytes.
func drawEncoderFrame(t *rapid.T, codec kongproto.RemoteHostCodec, keyframe bool, maxSlice int) []byte {
	var nals [][]byte
	slices := rapid.IntRange(1, 3).Draw(t, "slices")
	if codec == kongproto.RemoteHostCodecHEVC {
		if keyframe && rapid.Bool().Draw(t, "paramSets") {
			nals = append(nals, hevcNAL(t, 32, 30), hevcNAL(t, 33, 60), hevcNAL(t, 34, 20))
		}
		if rapid.Bool().Draw(t, "sei") {
			nals = append(nals, hevcNAL(t, 39, 40))
		}
		sliceType := byte(1)
		if keyframe {
			sliceType = rapid.SampledFrom([]byte{19, 20, 21}).Draw(t, "irapType")
		}
		for i := 0; i < slices; i++ {
			nals = append(nals, hevcNAL(t, sliceType, maxSlice))
		}
		return avccFromNALs(nals)
	}
	if keyframe && rapid.Bool().Draw(t, "paramSets") {
		nals = append(nals, h264NAL(t, 7, 60), h264NAL(t, 8, 20))
	}
	if rapid.Bool().Draw(t, "sei") {
		nals = append(nals, h264NAL(t, 6, 40))
	}
	sliceType := byte(1)
	if keyframe {
		sliceType = 5
	}
	for i := 0; i < slices; i++ {
		nals = append(nals, h264NAL(t, sliceType, maxSlice))
	}
	return avccFromNALs(nals)
}

func drawCodec(t *rapid.T) kongproto.RemoteHostCodec {
	return rapid.SampledFrom([]kongproto.RemoteHostCodec{kongproto.RemoteHostCodecH264, kongproto.RemoteHostCodecHEVC}).Draw(t, "codec")
}

// propStream is a sender-side view of a short video stream: frames, their RTP
// packets with consecutive 16-bit sequence numbers, and distinct timestamps.
type propStream struct {
	codec  kongproto.RemoteHostCodec
	frames []propStreamFrame
	pkts   []propStreamPacket
}

type propStreamFrame struct {
	data     []byte
	keyframe bool
	ts       uint32
	firstPkt int
	numPkts  int
}

type propStreamPacket struct {
	frame int
	pkt   rtp.Packet
}

// drawStream packetizes numFrames frames exactly as SendFrame does: one
// payloader per stream, consecutive sequence numbers from an arbitrary start
// (so 16-bit wrap is routine), marker on the last packet of each frame, and a
// distinct 90 kHz timestamp per frame from an arbitrary start (32-bit wrap).
func drawStream(t *rapid.T, numFrames int, maxSlice int) propStream {
	st := propStream{codec: drawCodec(t)}
	mtu := uint16(rapid.IntRange(256, remoteHostRTPMaxMTU).Draw(t, "mtu"))
	seq := rapid.Uint16().Draw(t, "firstSeq")
	ts := rapid.Uint32().Draw(t, "firstTS")
	keyEvery := rapid.IntRange(1, 6).Draw(t, "keyframeInterval")
	payloader := NewRemoteHostRTPPayloader(st.codec)
	for f := 0; f < numFrames; f++ {
		keyframe := f%keyEvery == 0
		data := drawEncoderFrame(t, st.codec, keyframe, maxSlice)
		payloads := payloader.Packetize(mtu, data)
		if len(payloads) == 0 {
			t.Fatalf("frame %d (%d bytes) packetized into nothing", f, len(data))
		}
		fr := propStreamFrame{data: data, keyframe: keyframe, ts: ts, firstPkt: len(st.pkts), numPkts: len(payloads)}
		for i, pl := range payloads {
			if len(pl) == 0 || len(pl) > int(mtu) {
				t.Fatalf("frame %d payload %d is %d bytes for MTU %d", f, i, len(pl), mtu)
			}
			st.pkts = append(st.pkts, propStreamPacket{frame: f, pkt: rtp.Packet{
				Header:  rtp.Header{Version: 2, SequenceNumber: seq, Timestamp: ts, Marker: i == len(payloads)-1},
				Payload: pl,
			}})
			seq++
		}
		st.frames = append(st.frames, fr)
		ts += uint32(rapid.IntRange(1, 9000).Draw(t, "tsStep"))
	}
	return st
}

// propReassembly feeds packets to a reassembler under a controllable clock and
// collects what it emits.
type propReassembly struct {
	r       *remoteHostRTPReassembler
	now     time.Time
	emitted []kongproto.RemoteHostFrame
	plis    int
}

func newPropReassembly(codec kongproto.RemoteHostCodec) *propReassembly {
	p := &propReassembly{r: NewRemoteHostRTPReassembler(codec), now: time.Unix(1_700_000_000, 0)}
	p.r.nowFn = func() time.Time { return p.now }
	return p
}

func (p *propReassembly) push(pkt rtp.Packet) {
	frames, needPLI := p.r.Push(&pkt)
	p.emitted = append(p.emitted, frames...)
	if needPLI {
		p.plis++
	}
}

// frameIndexByData maps an emitted frame back to the original it must equal.
func (st propStream) frameIndexByData(data []byte, from int) int {
	for i := from; i < len(st.frames); i++ {
		if bytes.Equal(st.frames[i].data, data) {
			return i
		}
	}
	return -1
}

// checkEmittedAreOriginals asserts the reassembler only ever emits frames that
// are byte-identical to a sent frame, in sending order, each at most once,
// with the right keyframe flag and presentation time.
func checkEmittedAreOriginals(st propStream, emitted []kongproto.RemoteHostFrame) ([]int, error) {
	var idxs []int
	next := 0
	for n, fr := range emitted {
		i := st.frameIndexByData(fr.Data, next)
		if i < 0 {
			return idxs, fmt.Errorf("emitted frame %d (%d bytes, keyframe=%v) is not byte-identical to any not-yet-emitted sent frame", n, len(fr.Data), fr.Keyframe)
		}
		orig := st.frames[i]
		if fr.Keyframe != orig.keyframe {
			return idxs, fmt.Errorf("emitted frame %d: keyframe=%v, sent frame %d has keyframe=%v", n, fr.Keyframe, i, orig.keyframe)
		}
		if want := (int64(orig.ts) * 1000) / 90; fr.PTSMicros != want {
			return idxs, fmt.Errorf("emitted frame %d: pts %d, want %d", n, fr.PTSMicros, want)
		}
		if fr.Codec != st.codec {
			return idxs, fmt.Errorf("emitted frame %d: codec %q, want %q", n, fr.Codec, st.codec)
		}
		idxs = append(idxs, i)
		next = i + 1
	}
	return idxs, nil
}

// TestProof_RTPPacketizeFitsAndRoundTripsForEveryLegalMTU proves, for a fixed
// set of representative access units, that for EVERY packetization MTU the
// sender can select the payloads are non-empty, never exceed the MTU, and
// reassemble to the identical access unit.
// Domain: all 1,125 MTU values 256..1380 (the exact range of
// computeRemoteHostRTPMTU) x 2 codecs x 4 access units = 9,000 packetizations.
func TestProof_RTPPacketizeFitsAndRoundTripsForEveryLegalMTU(t *testing.T) {
	fill := func(n int, hdr ...byte) []byte {
		b := make([]byte, n)
		for i := range b {
			b[i] = byte(i*37 + 11)
		}
		copy(b, hdr)
		sanitizeNALBody(b[len(hdr):])
		return b
	}
	units := map[kongproto.RemoteHostCodec][][]byte{
		kongproto.RemoteHostCodecH264: {
			avccFromNALs([][]byte{fill(31, 0x67), fill(9, 0x68), fill(4000, 0x65)}),
			avccFromNALs([][]byte{fill(2, 0x41)}),
			avccFromNALs([][]byte{fill(20, 0x06), fill(1379, 0x41), fill(1381, 0x41)}),
			avccFromNALs([][]byte{fill(257, 0x65), fill(255, 0x65), fill(2763, 0x65)}),
		},
		kongproto.RemoteHostCodecHEVC: {
			avccFromNALs([][]byte{fill(24, 32<<1, 1), fill(40, 33<<1, 1), fill(8, 34<<1, 1), fill(4000, 19<<1, 1)}),
			avccFromNALs([][]byte{fill(3, 1<<1, 1)}),
			avccFromNALs([][]byte{fill(20, 39<<1, 1), fill(1378, 1<<1, 1), fill(1381, 1<<1, 1)}),
			avccFromNALs([][]byte{fill(254, 21<<1, 2), fill(255, 21<<1, 2), fill(2763, 21<<1, 2)}),
		},
	}
	cases := 0
	for codec, frames := range units {
		for mtu := 256; mtu <= remoteHostRTPMaxMTU; mtu++ {
			for fi, frame := range frames {
				cases++
				payloads := NewRemoteHostRTPPayloader(codec).Packetize(uint16(mtu), frame)
				if len(payloads) == 0 {
					t.Fatalf("%s mtu=%d unit=%d: no payloads", codec, mtu, fi)
				}
				re := newPropReassembly(codec)
				for i, pl := range payloads {
					if len(pl) == 0 || len(pl) > mtu {
						t.Fatalf("%s mtu=%d unit=%d: payload %d is %d bytes", codec, mtu, fi, i, len(pl))
					}
					re.push(rtp.Packet{Header: rtp.Header{Version: 2, SequenceNumber: uint16(65530 + i), Timestamp: 90000, Marker: i == len(payloads)-1}, Payload: pl})
				}
				if len(re.emitted) != 1 || !bytes.Equal(re.emitted[0].Data, frame) || re.plis != 0 {
					t.Fatalf("%s mtu=%d unit=%d: emitted %d frames (plis=%d), want the identical access unit", codec, mtu, fi, len(re.emitted), re.plis)
				}
			}
		}
	}
	if cases != 9000 {
		t.Fatalf("enumerated %d packetizations, want 9000", cases)
	}
}

// TestProp_RTPStreamRoundTripsInOrder checks packetize -> in-order delivery ->
// reassemble is the identity for arbitrary encoder-shaped streams, MTUs,
// sequence-number and timestamp origins (16-bit and 32-bit wrap included), and
// never asks for a keyframe.
func TestProp_RTPStreamRoundTripsInOrder(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		st := drawStream(t, rapid.IntRange(1, 8).Draw(t, "frames"), 4000)
		re := newPropReassembly(st.codec)
		for _, p := range st.pkts {
			re.push(p.pkt)
		}
		idxs, err := checkEmittedAreOriginals(st, re.emitted)
		if err != nil {
			t.Fatal(err)
		}
		if len(idxs) != len(st.frames) {
			t.Fatalf("emitted %d of %d frames on a lossless in-order stream", len(idxs), len(st.frames))
		}
		if re.plis != 0 {
			t.Fatalf("requested %d keyframes on a lossless in-order stream", re.plis)
		}
	})
}

// drawArrivals turns the sender's packet list into an arrival schedule:
// each packet may be dropped (lossPct percent), duplicated, and displaced by
// at most maxDisplace positions (a bounded-jitter reordering model).
func drawArrivals(t *rapid.T, numPkts, lossPct, maxDisplace int) []int {
	type slot struct{ key, idx int }
	var slots []slot
	for i := 0; i < numPkts; i++ {
		if lossPct > 0 && rapid.IntRange(0, 99).Draw(t, "lossRoll") < lossPct {
			continue
		}
		copies := 1
		if rapid.IntRange(0, 9).Draw(t, "dupRoll") == 0 {
			copies = 2
		}
		for c := 0; c < copies; c++ {
			slots = append(slots, slot{key: i + rapid.IntRange(0, maxDisplace).Draw(t, "displace"), idx: i})
		}
	}
	// Stable insertion sort by key keeps equal keys in sending order.
	for i := 1; i < len(slots); i++ {
		for j := i; j > 0 && slots[j-1].key > slots[j].key; j-- {
			slots[j-1], slots[j] = slots[j], slots[j-1]
		}
	}
	out := make([]int, len(slots))
	for i, s := range slots {
		out[i] = s.idx
	}
	return out
}
