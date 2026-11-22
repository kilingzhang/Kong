package kongd

import (
	"encoding/binary"
	"errors"
	"sort"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/rtp/codecs"
)

const (
	hostCapRTPClockRate      = 90000
	hostCapRTPMaxFrameWait   = 450 * time.Millisecond
	hostCapRTPMaxBuckets     = 16
	hostCapRTPDefaultMTU     = 1180
	hostCapRTPMinDatagramMTU = 512
)

// avccToAnnexB converts 4-byte length-prefixed NAL units (Apple VideoToolbox
// AVCC / HVCC sample format) into Annex-B start-code-prefixed NAL units for
// Pion's RFC 6184 / RFC 7798 RTP payloaders.
func avccToAnnexB(data []byte) []byte {
	if len(data) < 5 {
		return nil
	}
	out := make([]byte, 0, len(data)+16)
	off := 0
	for off+4 <= len(data) {
		n := int(binary.BigEndian.Uint32(data[off : off+4]))
		off += 4
		if n <= 0 || off+n > len(data) {
			return nil
		}
		out = append(out, 0, 0, 0, 1)
		out = append(out, data[off:off+n]...)
		off += n
	}
	return out
}

// annexBToAVCC converts Annex-B start-code-prefixed NAL units (3- or 4-byte
// start codes) into 4-byte length-prefixed NAL units expected by Apple
// VideoToolbox VTDecompressionSession.
func annexBToAVCC(data []byte) []byte {
	var out []byte
	nalStart := -1
	i := 0
	for i < len(data) {
		scLen := 0
		if i+3 < len(data) && data[i] == 0 && data[i+1] == 0 && data[i+2] == 0 && data[i+3] == 1 {
			scLen = 4
		} else if i+2 < len(data) && data[i] == 0 && data[i+1] == 0 && data[i+2] == 1 {
			scLen = 3
		}
		if scLen > 0 {
			if nalStart >= 0 && i > nalStart {
				nalu := data[nalStart:i]
				out = binary.BigEndian.AppendUint32(out, uint32(len(nalu)))
				out = append(out, nalu...)
			}
			i += scLen
			nalStart = i
			continue
		}
		i++
	}
	if nalStart >= 0 && nalStart < len(data) {
		nalu := data[nalStart:]
		out = binary.BigEndian.AppendUint32(out, uint32(len(nalu)))
		out = append(out, nalu...)
	}
	return out
}

// avccContainsKeyframe inspects 4-byte length-prefixed NAL units for an IDR
// (H.264) or IRAP/IDR/CRA (HEVC) slice.
func avccContainsKeyframe(codec HostCapCodec, data []byte) bool {
	off := 0
	for off+4 < len(data) {
		n := int(binary.BigEndian.Uint32(data[off : off+4]))
		off += 4
		if n <= 0 || off+n > len(data) {
			return false
		}
		hdr := data[off]
		switch codec {
		case HostCapCodecH264:
			if hdr&0x1f == 5 {
				return true
			}
		case HostCapCodecHEVC:
			nalType := (hdr >> 1) & 0x3f
			if nalType >= 16 && nalType <= 21 {
				return true
			}
		}
		off += n
	}
	return false
}

// hostCapRTPPayloader wraps Pion's H.264 / H.265 payloaders to packetize
// VideoToolbox AVCC/HVCC frames into MTU-bounded RTP payloads.
type hostCapRTPPayloader struct {
	codec HostCapCodec
	h264  codecs.H264Payloader
	h265  codecs.H265Payloader
}

func newHostCapRTPPayloader(codec HostCapCodec) *hostCapRTPPayloader {
	return &hostCapRTPPayloader{codec: codec}
}

func (p *hostCapRTPPayloader) Packetize(mtu uint16, avccFrame []byte) [][]byte {
	annexB := avccToAnnexB(avccFrame)
	if len(annexB) == 0 {
		return nil
	}
	if mtu < 256 {
		mtu = 256
	}
	switch p.codec {
	case HostCapCodecHEVC:
		return p.h265.Payload(mtu, annexB)
	default:
		return p.h264.Payload(mtu, annexB)
	}
}

type rtpFrameBucket struct {
	timestamp uint32
	firstSeen time.Time
	packets   map[uint16]*rtp.Packet
	hasMarker bool
	markerSeq uint16
	minSeq    uint16
	hasMinSeq bool
}

// hostCapRTPReassembler collects out-of-order and NACK-retransmitted RTP
// packets into complete, sequence-contiguous VideoToolbox AVCC/HVCC frames.
// It tolerates packet reordering and waits up to hostCapRTPMaxFrameWait for
// Pion NACK retransmissions before dropping an incomplete frame and asking for
// a PLI keyframe.
type hostCapRTPReassembler struct {
	codec        HostCapCodec
	buckets      map[uint32]*rtpFrameBucket
	lastDoneTS   uint32
	lastDoneSeq  uint16
	hasLastDone  bool
	nextStartSeq uint16
	hasNextStart bool
	nowFn        func() time.Time
}

func newHostCapRTPReassembler(codec HostCapCodec) *hostCapRTPReassembler {
	return &hostCapRTPReassembler{
		codec:   codec,
		buckets: make(map[uint32]*rtpFrameBucket),
		nowFn:   time.Now,
	}
}

func (r *hostCapRTPReassembler) SetCodec(codec HostCapCodec) {
	if r.codec == codec {
		return
	}
	r.codec = codec
	r.Reset()
}

func (r *hostCapRTPReassembler) Reset() {
	clear(r.buckets)
	r.hasLastDone = false
	r.hasNextStart = false
}

// seqBefore returns true when a precedes b in 16-bit modular RTP sequence space.
func seqBefore(a, b uint16) bool {
	return int16(a-b) < 0
}

// tsBefore returns true when a precedes b in 32-bit modular RTP timestamp space.
func tsBefore(a, b uint32) bool {
	return int32(a-b) < 0
}

// Push inserts one RTP packet. It returns any newly completed frames in
// timestamp order, plus needPLI=true when an incomplete frame expired or was
// skipped and the receiver should request an IDR via RTCP PLI.
func (r *hostCapRTPReassembler) Push(pkt *rtp.Packet) (frames []HostCapFrame, needPLI bool) {
	if pkt == nil || len(pkt.Payload) == 0 {
		return nil, false
	}
	now := r.nowFn()
	if r.hasLastDone && !tsBefore(r.lastDoneTS, pkt.Timestamp) {
		// Late duplicate from an already-emitted or expired timestamp.
		return nil, false
	}
	b := r.buckets[pkt.Timestamp]
	if b == nil {
		b = &rtpFrameBucket{
			timestamp: pkt.Timestamp,
			firstSeen: now,
			packets:   make(map[uint16]*rtp.Packet, 8),
		}
		r.buckets[pkt.Timestamp] = b
	}
	// Clone packet payload so pooled/reused read buffers never alias.
	cloned := *pkt
	cloned.Payload = append([]byte(nil), pkt.Payload...)
	b.packets[pkt.SequenceNumber] = &cloned
	if !b.hasMinSeq || seqBefore(pkt.SequenceNumber, b.minSeq) {
		b.minSeq = pkt.SequenceNumber
		b.hasMinSeq = true
	}
	if pkt.Marker {
		b.hasMarker = true
		b.markerSeq = pkt.SequenceNumber
	}

	// Process buckets in timestamp order.
	tss := make([]uint32, 0, len(r.buckets))
	for ts := range r.buckets {
		tss = append(tss, ts)
	}
	sort.Slice(tss, func(i, j int) bool { return tsBefore(tss[i], tss[j]) })

	for _, ts := range tss {
		cur := r.buckets[ts]
		if cur == nil {
			continue
		}
		startSeq, ok := r.frameStartSeq(cur, tss)
		if ok && cur.hasMarker && r.bucketComplete(cur, startSeq, cur.markerSeq) {
			frame, err := r.assembleBucket(cur, startSeq, cur.markerSeq)
			delete(r.buckets, ts)
			r.lastDoneTS = ts
			r.lastDoneSeq = cur.markerSeq
			r.hasLastDone = true
			r.nextStartSeq = cur.markerSeq + 1
			r.hasNextStart = true
			if err == nil && len(frame.Data) > 0 {
				frames = append(frames, frame)
			} else {
				needPLI = true
			}
			continue
		}

		// If a newer bucket already has a complete keyframe or this bucket
		// exceeded the NACK wait budget / max bucket cap, evict it cleanly.
		expired := now.Sub(cur.firstSeen) >= hostCapRTPMaxFrameWait || len(r.buckets) > hostCapRTPMaxBuckets
		if expired {
			delete(r.buckets, ts)
			if cur.hasMarker {
				r.lastDoneTS = ts
				r.lastDoneSeq = cur.markerSeq
				r.hasLastDone = true
				r.nextStartSeq = cur.markerSeq + 1
				r.hasNextStart = true
			} else {
				r.lastDoneTS = ts
				r.hasLastDone = true
				r.hasNextStart = false
			}
			needPLI = true
			continue
		}
		// Keep waiting for NACK recovery of the oldest pending frame rather
		// than emitting out-of-order P-frames ahead of it.
		break
	}
	return frames, needPLI
}

// frameStartSeq determines the expected first RTP sequence number of cur.
func (r *hostCapRTPReassembler) frameStartSeq(cur *rtpFrameBucket, sortedTS []uint32) (uint16, bool) {
	if !cur.hasMinSeq {
		return 0, false
	}
	// If we know the exact next sequence number after the previous completed
	// frame, require cur to begin at that sequence number (so missing leading
	// packets trigger NACK recovery instead of false completion).
	if r.hasNextStart && len(sortedTS) > 0 && sortedTS[0] == cur.timestamp {
		if !seqBefore(cur.minSeq, r.nextStartSeq) {
			return r.nextStartSeq, true
		}
	}
	// Otherwise (very first frame or post-gap recovery), verify the earliest
	// packet in cur is actually a valid partition/NAL start.
	first := cur.packets[cur.minSeq]
	if first == nil || !r.isPartitionHead(first.Payload) {
		return 0, false
	}
	return cur.minSeq, true
}

func (r *hostCapRTPReassembler) isPartitionHead(payload []byte) bool {
	if len(payload) == 0 {
		return false
	}
	switch r.codec {
	case HostCapCodecHEVC:
		if len(payload) < 2 {
			return false
		}
		nalType := (payload[0] >> 1) & 0x3f
		if nalType == 49 { // FU
			return len(payload) >= 3 && (payload[2]&0x80) != 0 // S bit set
		}
		return true
	default:
		var hc codecs.H264PartitionHeadChecker
		return hc.IsPartitionHead(payload)
	}
}

func (r *hostCapRTPReassembler) bucketComplete(b *rtpFrameBucket, startSeq, endSeq uint16) bool {
	if seqBefore(endSeq, startSeq) {
		return false
	}
	expected := int(uint16(endSeq-startSeq)) + 1
	if len(b.packets) < expected {
		return false
	}
	for seq := startSeq; ; seq++ {
		if b.packets[seq] == nil {
			return false
		}
		if seq == endSeq {
			break
		}
	}
	return true
}

func (r *hostCapRTPReassembler) assembleBucket(b *rtpFrameBucket, startSeq, endSeq uint16) (HostCapFrame, error) {
	var raw []byte
	switch r.codec {
	case HostCapCodecHEVC:
		var dep codecs.H265Depacketizer
		var annexB []byte
		for seq := startSeq; ; seq++ {
			pkt := b.packets[seq]
			out, err := dep.Unmarshal(pkt.Payload)
			if err != nil {
				return HostCapFrame{}, err
			}
			if len(out) > 0 {
				annexB = append(annexB, out...)
			}
			if seq == endSeq {
				break
			}
		}
		raw = annexBToAVCC(annexB)
	default:
		dep := codecs.H264Packet{IsAVC: true}
		for seq := startSeq; ; seq++ {
			pkt := b.packets[seq]
			out, err := dep.Unmarshal(pkt.Payload)
			if err != nil {
				return HostCapFrame{}, err
			}
			if len(out) > 0 {
				raw = append(raw, out...)
			}
			if seq == endSeq {
				break
			}
		}
	}
	if len(raw) == 0 {
		return HostCapFrame{}, errors.New("hostcap rtp: empty depacketized frame")
	}
	ptsMicros := (int64(b.timestamp) * 1000) / 90
	return HostCapFrame{
		Data:      raw,
		Codec:     r.codec,
		Keyframe:  avccContainsKeyframe(r.codec, raw),
		PTSMicros: ptsMicros,
	}, nil
}
