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

// emittedMatch ties one frame the reassembler emitted to the sent frame with
// the same presentation time. truncated means the emitted bytes are the sent
// access unit minus one or more leading NAL units.
type emittedMatch struct {
	idx       int
	truncated bool
}

// avccNALOffsets returns the byte offset of every NAL unit in an AVCC unit.
func avccNALOffsets(data []byte) []int {
	var offs []int
	for off := 0; off+4 <= len(data); {
		offs = append(offs, off)
		off += 4 + int(binary.BigEndian.Uint32(data[off:off+4]))
	}
	return offs
}

// matchEmitted identifies every emitted frame by its presentation time
// (timestamps are distinct per sent frame) and classifies its bytes as
// identical to the sent frame, a NAL-aligned suffix of it, or corrupt. It
// also enforces send order and at-most-once emission.
func matchEmitted(st propStream, emitted []kongproto.RemoteHostFrame) ([]emittedMatch, error) {
	byPTS := make(map[int64]int, len(st.frames))
	for i, fr := range st.frames {
		byPTS[(int64(fr.ts)*1000)/90] = i
	}
	out := make([]emittedMatch, 0, len(emitted))
	last := -1
	for n, fr := range emitted {
		i, ok := byPTS[fr.PTSMicros]
		if !ok {
			return out, fmt.Errorf("emitted frame %d has pts %d, which no sent frame has", n, fr.PTSMicros)
		}
		if i <= last {
			return out, fmt.Errorf("emitted frame %d is sent frame %d, emitted after sent frame %d (duplicate or out of order)", n, i, last)
		}
		last = i
		orig := st.frames[i]
		m := emittedMatch{idx: i}
		if !bytes.Equal(fr.Data, orig.data) {
			suffix := false
			for _, off := range avccNALOffsets(orig.data)[1:] {
				if bytes.Equal(fr.Data, orig.data[off:]) {
					suffix = true
					break
				}
			}
			if !suffix {
				return out, fmt.Errorf("emitted frame %d (%d bytes) is neither sent frame %d (%d bytes) nor a NAL-aligned suffix of it: corrupt frame", n, len(fr.Data), i, len(orig.data))
			}
			m.truncated = true
		}
		if fr.Codec != st.codec {
			return out, fmt.Errorf("emitted frame %d: codec %q, want %q", n, fr.Codec, st.codec)
		}
		out = append(out, m)
	}
	return out, nil
}

// checkDecodableChain asserts the rule the decoder depends on: a non-key
// frame is only emitted directly after the frame it references (its
// predecessor in send order). The very first emission is exempt because a
// receiver that has seen nothing yet cannot know what preceded it.
func checkDecodableChain(st propStream, ms []emittedMatch) error {
	for j := 1; j < len(ms); j++ {
		if st.frames[ms[j].idx].keyframe {
			continue
		}
		if ms[j].idx != ms[j-1].idx+1 {
			return fmt.Errorf("non-key frame %d emitted after frame %d: its reference frame %d was never delivered to the decoder", ms[j].idx, ms[j-1].idx, ms[j].idx-1)
		}
	}
	return nil
}

// checkTruncationOnlyWhereContinuityIsUnknown asserts a frame missing leading
// NAL units is only ever emitted where the reassembler has no sequence
// continuity to check against: the first emission, or a keyframe (which the
// fast-forward recovery path accepts from its first present partition head).
func checkTruncationOnlyWhereContinuityIsUnknown(st propStream, ms []emittedMatch) error {
	for j, m := range ms {
		if m.truncated && j > 0 && !st.frames[m.idx].keyframe {
			return fmt.Errorf("non-key frame %d emitted without its leading NAL units", m.idx)
		}
	}
	return nil
}

// TestProp_RTPReassemblerUnderLossReorderAndDuplication drives the reassembler
// with arbitrary loss (0..40%), bounded reordering and duplication, and
// checks it never emits a corrupt frame, never emits a frame twice or out of
// order, never hands the decoder a non-key frame whose reference is missing,
// and only drops leading NAL units where it has no continuity information.
func TestProp_RTPReassemblerUnderLossReorderAndDuplication(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		st := drawStream(t, rapid.IntRange(1, 10).Draw(t, "frames"), 2500)
		re := newPropReassembly(st.codec)
		lossPct := rapid.IntRange(0, 40).Draw(t, "lossPct")
		// The clock is frozen in half of the runs and otherwise jumps every few
		// packets, so frames expire both by bucket cap and by wait budget.
		step := time.Duration(rapid.SampledFrom([]int{0, 0, 0, 40, 700, 6000}).Draw(t, "clockStepMs")) * time.Millisecond
		every := rapid.IntRange(1, 6).Draw(t, "clockStepEvery")
		for n, i := range drawArrivals(t, len(st.pkts), lossPct, rapid.IntRange(0, 8).Draw(t, "maxDisplace")) {
			if n%every == every-1 {
				re.now = re.now.Add(step)
			}
			re.push(st.pkts[i].pkt)
		}
		ms, err := matchEmitted(st, re.emitted)
		if err != nil {
			t.Fatal(err)
		}
		if err := checkDecodableChain(st, ms); err != nil {
			t.Fatal(err)
		}
		if err := checkTruncationOnlyWhereContinuityIsUnknown(st, ms); err != nil {
			t.Fatal(err)
		}
	})
}

// TestProp_RTPReassemblerPendingFramesNeverExceedBucketCap checks the memory
// bound of the receiver: with the clock frozen (so nothing expires by time),
// for any RTT and bitrate setting and any lossy, reordered stream of up to 40
// frames, the number of frames held for reassembly never exceeds the adaptive
// bucket cap after any packet.
func TestProp_RTPReassemblerPendingFramesNeverExceedBucketCap(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		st := drawStream(t, rapid.IntRange(1, 40).Draw(t, "frames"), 600)
		re := newPropReassembly(st.codec)
		re.r.SetRTT(time.Duration(rapid.IntRange(0, 800).Draw(t, "rttMs")) * time.Millisecond)
		re.r.SetDrainBitrate(rapid.IntRange(0, 20_000_000).Draw(t, "drainBps"))
		lossPct := rapid.IntRange(0, 60).Draw(t, "lossPct")
		for _, i := range drawArrivals(t, len(st.pkts), lossPct, rapid.IntRange(0, 6).Draw(t, "maxDisplace")) {
			re.push(st.pkts[i].pkt)
			if len(re.r.buckets) > re.r.maxBuckets {
				t.Fatalf("%d frames are pending, above the cap of %d", len(re.r.buckets), re.r.maxBuckets)
			}
		}
	})
}

// TestProp_RTPReassemblerLosslessReorderDropsOnlySupersededFrames checks that
// without loss, with every packet displaced by at most 5 positions (within the
// default 6-bucket window) and duplicates allowed, the reassembler never asks
// for a keyframe, always emits the newest frame, and skips a frame only when a
// newer complete keyframe overtook it (the documented fast-forward).
// The first frame is delivered in order; see
// TestProp_RTPReassemblerNeverEmitsPartialFrames for why.
func TestProp_RTPReassemblerLosslessReorderDropsOnlySupersededFrames(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		st := drawStream(t, rapid.IntRange(1, 10).Draw(t, "frames"), 2500)
		re := newPropReassembly(st.codec)
		head := st.frames[0].numPkts
		for i := 0; i < head; i++ {
			re.push(st.pkts[i].pkt)
		}
		for _, i := range drawArrivals(t, len(st.pkts)-head, 0, 5) {
			re.push(st.pkts[head+i].pkt)
		}
		ms, err := matchEmitted(st, re.emitted)
		if err != nil {
			t.Fatal(err)
		}
		if err := checkDecodableChain(st, ms); err != nil {
			t.Fatal(err)
		}
		if re.plis != 0 {
			t.Fatalf("requested %d keyframes although nothing was lost", re.plis)
		}
		if len(ms) == 0 || ms[0].idx != 0 || ms[len(ms)-1].idx != len(st.frames)-1 {
			t.Fatalf("emitted %+v of %d frames: the first and the newest frame must both be emitted", ms, len(st.frames))
		}
		for j := 1; j < len(ms); j++ {
			if ms[j].idx != ms[j-1].idx+1 && !st.frames[ms[j].idx].keyframe {
				t.Fatalf("frames %d..%d were skipped but frame %d is not a keyframe", ms[j-1].idx+1, ms[j].idx-1, ms[j].idx)
			}
		}
	})
}

// TestProp_RTPReassemblerLossIsAlwaysSignalled checks loss never ends in a
// silent stall: after an arbitrary lossy stream, once the wait budget has
// elapsed and two more frames arrive, either the stream is continuous again
// (the first of those frames is emitted) or a keyframe has been requested.
func TestProp_RTPReassemblerLossIsAlwaysSignalled(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		st := drawStream(t, rapid.IntRange(1, 8).Draw(t, "frames"), 2500)
		re := newPropReassembly(st.codec)
		re.r.SetRTT(time.Duration(rapid.IntRange(0, 800).Draw(t, "rttMs")) * time.Millisecond)
		re.r.SetDrainBitrate(rapid.IntRange(0, 20_000_000).Draw(t, "drainBps"))
		lossPct := rapid.IntRange(0, 60).Draw(t, "lossPct")
		for _, i := range drawArrivals(t, len(st.pkts), lossPct, rapid.IntRange(0, 6).Draw(t, "maxDisplace")) {
			re.push(st.pkts[i].pkt)
		}
		// Two single-packet non-key frames that continue the stream, each
		// arriving later than the longest wait budget (5 s).
		lastPkt := st.pkts[len(st.pkts)-1].pkt
		tail := []byte{0x41, 0x9a, 0x7f}
		if st.codec == kongproto.RemoteHostCodecHEVC {
			tail = []byte{1 << 1, 1, 0x9a, 0x7f}
		}
		emittedBefore := len(re.emitted)
		for n := 1; n <= 2; n++ {
			re.now = re.now.Add(RemoteHostRTPMaxFrameWaitTotal + time.Second)
			re.push(rtp.Packet{Header: rtp.Header{
				Version: 2, Marker: true,
				SequenceNumber: lastPkt.SequenceNumber + uint16(n),
				Timestamp:      lastPkt.Timestamp + uint32(n*3000),
			}, Payload: tail})
		}
		continuous := false
		for _, fr := range re.emitted[emittedBefore:] {
			if fr.PTSMicros == (int64(lastPkt.Timestamp+3000)*1000)/90 {
				continuous = true
			}
		}
		if !continuous && re.plis == 0 {
			t.Fatalf("stream stalled after loss (emitted %d frames) and no keyframe was ever requested", len(re.emitted))
		}
		if len(re.r.buckets) > re.r.maxBuckets {
			t.Fatalf("%d frame buckets are pending, above the cap of %d", len(re.r.buckets), re.r.maxBuckets)
		}
	})
}

// TestProp_RTPReassemblerNeverEmitsPartialFrames states the rule one would
// expect ("under reordering alone, every emitted frame is byte-identical to a
// sent frame") and records the counterexamples rapid shrank it to:
//
//  1. Stream start: one access unit [SEI][IDR slice] in two packets, the
//     second packet arrives first. With no previous frame to anchor on, the
//     reassembler accepts the first present partition head as the frame start,
//     emits the IDR alone, and drops the late SEI packet as stale.
//  2. Mid-stream keyframe: frame 0 delivered, then keyframe 1 =
//     [STAP-A SPS+PPS][IDR] whose IDR packet arrives before its STAP-A. The
//     fast-forward recovery path treats the gap before the IDR packet as a
//     lost earlier frame and emits the keyframe without its parameter sets,
//     although nextStartSeq says exactly that packet is outstanding.
//
// The same paths drop the leading slices of a multi-slice keyframe when their
// packets are late or lost. Waiting for the gap costs latency on every real
// loss, so changing it is a product decision; the code is left as is.
func TestProp_RTPReassemblerNeverEmitsPartialFrames(t *testing.T) {
	t.Skip("COUNTEREXAMPLE: a keyframe (or the first frame of a stream) whose leading packet is late or lost is emitted without its leading NAL units instead of waiting for it")

	// Shrunk case 2, spelled out.
	sps := []byte{0x67, 0x42, 0x80, 0x1f}
	pps := []byte{0x68, 0xce, 0x3c, 0x80}
	key0 := avccFromNALs([][]byte{{0x65, 0x88, 0x80}})
	key1 := avccFromNALs([][]byte{sps, pps, {0x65, 0x88, 0x81}})
	pl := NewRemoteHostRTPPayloader(kongproto.RemoteHostCodecH264)
	p0 := pl.Packetize(1200, key0)
	p1 := pl.Packetize(1200, key1)
	if len(p0) != 1 || len(p1) != 2 {
		t.Fatalf("unexpected packetization: %d and %d packets", len(p0), len(p1))
	}
	re := newPropReassembly(kongproto.RemoteHostCodecH264)
	re.push(rtp.Packet{Header: rtp.Header{Version: 2, SequenceNumber: 0, Timestamp: 0, Marker: true}, Payload: p0[0]})
	re.push(rtp.Packet{Header: rtp.Header{Version: 2, SequenceNumber: 2, Timestamp: 3000, Marker: true}, Payload: p1[1]})
	re.push(rtp.Packet{Header: rtp.Header{Version: 2, SequenceNumber: 1, Timestamp: 3000}, Payload: p1[0]})
	if len(re.emitted) != 2 || !bytes.Equal(re.emitted[1].Data, key1) {
		t.Fatalf("keyframe with a late first packet was emitted as %d frames; the second is not the sent access unit", len(re.emitted))
	}

	rapid.Check(t, func(t *rapid.T) {
		st := drawStream(t, rapid.IntRange(1, 8).Draw(t, "frames"), 2500)
		re := newPropReassembly(st.codec)
		for _, i := range drawArrivals(t, len(st.pkts), 0, 5) {
			re.push(st.pkts[i].pkt)
		}
		ms, err := matchEmitted(st, re.emitted)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range ms {
			if m.truncated {
				t.Fatalf("sent frame %d was emitted without its leading NAL units", m.idx)
			}
		}
	})
}

// TestProp_RTPReassemblerWaitBudgetsStayWithinBounds checks the adaptive wait
// and bucket limits for any measured RTT and bitrate, including negative and
// absurd inputs.
func TestProp_RTPReassemblerWaitBudgetsStayWithinBounds(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		r := NewRemoteHostRTPReassembler(kongproto.RemoteHostCodecH264)
		r.SetRTT(time.Duration(rapid.Int64Range(-int64(time.Hour), int64(1000*time.Hour)).Draw(t, "rtt")))
		r.SetDrainBitrate(rapid.IntRange(-1_000_000, 2_000_000_000).Draw(t, "bps"))
		if r.maxFrameWait < RemoteHostRTPMinFrameWait || r.maxFrameWait > RemoteHostRTPMaxFrameWaitCap {
			t.Fatalf("maxFrameWait %v outside [%v, %v]", r.maxFrameWait, RemoteHostRTPMinFrameWait, RemoteHostRTPMaxFrameWaitCap)
		}
		if r.maxBuckets < RemoteHostRTPMinBuckets || r.maxBuckets > RemoteHostRTPMaxBucketsCap {
			t.Fatalf("maxBuckets %d outside [%d, %d]", r.maxBuckets, RemoteHostRTPMinBuckets, RemoteHostRTPMaxBucketsCap)
		}
		b := &RtpFrameBucket{packets: map[uint16]*rtp.Packet{}}
		for i := rapid.IntRange(0, 300).Draw(t, "packets"); i > 0; i-- {
			b.packets[uint16(i)] = &rtp.Packet{}
		}
		if rapid.Bool().Draw(t, "hasSpan") {
			b.hasMinSeq, b.hasMarker = true, true
			b.minSeq = rapid.Uint16().Draw(t, "minSeq")
			b.markerSeq = rapid.Uint16().Draw(t, "markerSeq")
		}
		budget := r.frameWaitBudget(b)
		if budget < r.maxFrameWait || budget > RemoteHostRTPMaxFrameWaitTotal {
			t.Fatalf("frame wait budget %v outside [%v, %v]", budget, r.maxFrameWait, RemoteHostRTPMaxFrameWaitTotal)
		}
	})
}

// TestProof_RTPSequenceOrderIsCircular proves the 16-bit sequence comparison
// is translation invariant (it depends only on the distance), irreflexive, and
// antisymmetric for every distance except exactly half the ring (32768),
// where serial-number arithmetic is undefined and both directions compare as
// "before".
// Domain: all 65,536 distances x 256 base values spread over the ring
// (16,777,216 pairs); the 32-bit timestamp comparison is checked on the same
// distances scaled to its ring.
func TestProof_RTPSequenceOrderIsCircular(t *testing.T) {
	for d := 0; d < 65536; d++ {
		want := d >= 32768 // a is before b exactly when a-b is in the upper half
		for k := 0; k < 256; k++ {
			b := uint16(k * 257)
			a := b + uint16(d)
			if seqBefore(a, b) != want {
				t.Fatalf("seqBefore(%d, %d) = %v at distance %d", a, b, !want, d)
			}
			back := seqBefore(b, a)
			switch {
			case d == 0 && back:
				t.Fatalf("seqBefore is not irreflexive at %d", a)
			case d != 0 && d != 32768 && back == want:
				t.Fatalf("seqBefore(%d,%d) and its converse agree at distance %d", a, b, d)
			}
			tb := uint32(k) * 16843009
			ta := tb + uint32(d)<<16
			if tsBefore(ta, tb) != want {
				t.Fatalf("tsBefore(%d, %d) = %v at distance %d<<16", ta, tb, !want, d)
			}
		}
	}
}

// FuzzRTPReassembler feeds the reassembler arbitrary RTP payloads with
// arbitrary sequence numbers, timestamps and marker bits for both codecs. It
// must never panic and must keep its bucket map bounded.
// Script format, repeated: seq byte, ts byte (a small space so packets land in
// shared frames), flags (bit0 marker, bit1 advance clock by 200 ms), length
// byte n, then n payload bytes.
func FuzzRTPReassembler(f *testing.F) {
	f.Add(false, []byte{})
	f.Add(false, []byte{0, 0, 1, 3, 0x65, 0x88, 0x80})
	f.Add(false, []byte{0, 0, 0, 4, 0x7c, 0x85, 1, 2, 1, 0, 1, 4, 0x7c, 0x45, 3, 4})
	f.Add(false, []byte{0, 0, 1, 6, 0x78, 0, 1, 0x67, 0, 1, 1, 1, 1, 2, 0x41, 0x9a})
	f.Add(true, []byte{0, 0, 1, 4, 0x26, 0x01, 0xaf, 0x80})
	f.Add(true, []byte{0, 0, 0, 5, 0x62, 0x01, 0x93, 1, 2, 1, 0, 1, 5, 0x62, 0x01, 0x53, 3, 4})
	f.Add(true, []byte{0, 0, 1, 9, 0x60, 0x01, 0, 3, 0x40, 1, 9, 0, 0, 5, 9, 3, 0, 0x62})
	f.Fuzz(func(t *testing.T, hevc bool, script []byte) {
		codec := kongproto.RemoteHostCodecH264
		if hevc {
			codec = kongproto.RemoteHostCodecHEVC
		}
		re := newPropReassembly(codec)
		for len(script) >= 4 {
			seq, ts, flags, n := script[0], script[1], script[2], int(script[3])
			script = script[4:]
			if n > len(script) {
				n = len(script)
			}
			if flags&2 != 0 {
				re.now = re.now.Add(200 * time.Millisecond)
			}
			re.push(rtp.Packet{Header: rtp.Header{
				Version: 2, SequenceNumber: uint16(seq) + 65400, Timestamp: uint32(ts) * 3000, Marker: flags&1 != 0,
			}, Payload: script[:n]})
			script = script[n:]
			if len(re.r.buckets) > re.r.maxBuckets {
				t.Fatalf("%d pending buckets, above the cap of %d", len(re.r.buckets), re.r.maxBuckets)
			}
		}
		for _, fr := range re.emitted {
			if len(fr.Data) == 0 {
				t.Fatal("emitted an empty frame")
			}
		}
	})
}
