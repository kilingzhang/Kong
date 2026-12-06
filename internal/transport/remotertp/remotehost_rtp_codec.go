package remotertp

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"sort"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/rtp/codecs"
	"kong/internal/kongproto"
)

const (
	remoteHostRTPClockRate         = 90000
	RemoteHostRTPMinFrameWait      = 120 * time.Millisecond
	RemoteHostRTPMaxFrameWaitCap   = 1500 * time.Millisecond
	RemoteHostRTPMaxFrameWaitTotal = 5 * time.Second
	RemoteHostRTPMinBuckets        = 6
	RemoteHostRTPMaxBucketsCap     = 64
	remoteHostRTPMaxMTU            = 1380
	RemoteHostRTPMinDatagramMTU    = 512
	remoteHostFECGroupSize         = 4
	RemoteHostFECHeaderSize        = 6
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
	if len(data) < 3 {
		return nil
	}
	out := make([]byte, 0, len(data)+16)
	nalStart := -1
	pos := 0
	startCode3 := []byte{0, 0, 1}
	for pos <= len(data)-3 {
		rel := bytes.Index(data[pos:], startCode3)
		if rel < 0 {
			break
		}
		idx := pos + rel
		nalEnd := idx
		if idx > 0 && data[idx-1] == 0 && (nalStart < 0 || idx-1 >= nalStart) {
			nalEnd = idx - 1
		}
		if nalStart >= 0 && nalEnd > nalStart {
			nalu := data[nalStart:nalEnd]
			out = binary.BigEndian.AppendUint32(out, uint32(len(nalu)))
			out = append(out, nalu...)
		}
		pos = idx + 3
		nalStart = pos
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
func avccContainsKeyframe(codec kongproto.RemoteHostCodec, data []byte) bool {
	off := 0
	for off+4 < len(data) {
		n := int(binary.BigEndian.Uint32(data[off : off+4]))
		off += 4
		if n <= 0 || off+n > len(data) {
			return false
		}
		hdr := data[off]
		switch codec {
		case kongproto.RemoteHostCodecH264:
			if hdr&0x1f == 5 {
				return true
			}
		case kongproto.RemoteHostCodecHEVC:
			nalType := (hdr >> 1) & 0x3f
			if nalType >= 16 && nalType <= 21 {
				return true
			}
		}
		off += n
	}
	return false
}

// remoteHostRTPPayloader wraps Pion's H.264 / H.265 payloaders to packetize
// VideoToolbox AVCC/HVCC frames into MTU-bounded RTP payloads.
type remoteHostRTPPayloader struct {
	codec kongproto.RemoteHostCodec
	h264  codecs.H264Payloader
	h265  codecs.H265Payloader
}

func NewRemoteHostRTPPayloader(codec kongproto.RemoteHostCodec) *remoteHostRTPPayloader {
	return &remoteHostRTPPayloader{codec: codec}
}

func (p *remoteHostRTPPayloader) Packetize(mtu uint16, avccFrame []byte) [][]byte {
	annexB := avccToAnnexB(avccFrame)
	if len(annexB) == 0 {
		return nil
	}
	if mtu < 256 {
		mtu = 256
	}
	switch p.codec {
	case kongproto.RemoteHostCodecHEVC:
		return p.h265.Payload(mtu, annexB)
	default:
		return p.h264.Payload(mtu, annexB)
	}
}

type RtpFrameBucket struct {
	timestamp      uint32
	firstSeen      time.Time
	packets        map[uint16]*rtp.Packet
	hasMarker      bool
	markerSeq      uint16
	minSeq         uint16
	hasMinSeq      bool
	cachedForCount int
	cachedFrame    kongproto.RemoteHostFrame
	hasCachedFrame bool
	cachedValid    bool
}

// remoteHostRTPReassembler collects out-of-order and NACK-retransmitted RTP
// packets into complete, sequence-contiguous VideoToolbox AVCC/HVCC frames.
// It tolerates packet reordering and waits up to remoteHostRTPMaxFrameWait for
// Pion NACK retransmissions before dropping an incomplete frame and asking for
// a PLI keyframe.
type remoteHostRTPReassembler struct {
	codec        kongproto.RemoteHostCodec
	buckets      map[uint32]*RtpFrameBucket
	lastDoneTS   uint32
	lastDoneSeq  uint16
	hasLastDone  bool
	nextStartSeq uint16
	hasNextStart bool
	waitIDR      bool
	maxFrameWait time.Duration
	maxBuckets   int
	drainBps     int
	nowFn        func() time.Time
}

func NewRemoteHostRTPReassembler(codec kongproto.RemoteHostCodec) *remoteHostRTPReassembler {
	return &remoteHostRTPReassembler{
		codec:        codec,
		buckets:      make(map[uint32]*RtpFrameBucket),
		maxFrameWait: RemoteHostRTPMinFrameWait,
		maxBuckets:   RemoteHostRTPMinBuckets,
		// Video bitrate floors at 600 kbps; assume that until telemetry
		// reports a higher rate so large keyframes survive transmission even
		// when host telemetry is disabled.
		drainBps: 600_000,
		nowFn:    time.Now,
	}
}

// SetRTT adapts the NACK wait budget and bucket cap to the measured network RTT
// so high-RTT relays (e.g. 200-450ms) allow NACK retransmissions to complete
// instead of expiring prematurely into a PLI keyframe storm.
func (r *remoteHostRTPReassembler) SetRTT(rtt time.Duration) {
	wait := time.Duration(float64(rtt) * 2.5)
	if wait < RemoteHostRTPMinFrameWait {
		wait = RemoteHostRTPMinFrameWait
	}
	if wait > RemoteHostRTPMaxFrameWaitCap {
		wait = RemoteHostRTPMaxFrameWaitCap
	}
	buckets := int(wait/(16*time.Millisecond)) + 2
	if buckets < RemoteHostRTPMinBuckets {
		buckets = RemoteHostRTPMinBuckets
	}
	if buckets > RemoteHostRTPMaxBucketsCap {
		buckets = RemoteHostRTPMaxBucketsCap
	}
	r.maxFrameWait = wait
	r.maxBuckets = buckets
}

// SetDrainBitrate records the current video bitrate so frame-completion
// deadlines include the time needed to serialize a frame at that rate. At
// 600 kbps a full keyframe can span a second or more; an RTT-only budget of
// 120-1500 ms would discard it mid-transmission and trigger an endless PLI
// keyframe storm.
func (r *remoteHostRTPReassembler) SetDrainBitrate(bps int) {
	if r == nil {
		return
	}
	if bps < 64_000 {
		bps = 64_000
	}
	r.drainBps = bps
}

// frameWaitBudget extends the RTT-derived NACK budget by the estimated
// serialization time of the frame. Completeness is still checked on every
// incoming packet, so this only delays the decision to discard an incomplete
// frame.
func (r *remoteHostRTPReassembler) frameWaitBudget(b *RtpFrameBucket) time.Duration {
	wait := r.maxFrameWait
	if wait <= 0 {
		wait = RemoteHostRTPMinFrameWait
	}
	if b == nil || r.drainBps <= 0 {
		return wait
	}
	packets := len(b.packets)
	if b.hasMinSeq && b.hasMarker {
		if span := int(b.markerSeq - b.minSeq + 1); span > packets {
			packets = span
		}
	} else {
		packets += 4
	}
	if packets <= 0 {
		return wait
	}
	const approxPacketBytes = 1200
	serialization := time.Duration(float64(packets*approxPacketBytes*8) / float64(r.drainBps) * float64(time.Second))
	wait += serialization
	if wait > RemoteHostRTPMaxFrameWaitTotal {
		wait = RemoteHostRTPMaxFrameWaitTotal
	}
	return wait
}

func (r *remoteHostRTPReassembler) SetCodec(codec kongproto.RemoteHostCodec) {
	if r.codec == codec {
		return
	}
	r.codec = codec
	r.Reset()
}

func (r *remoteHostRTPReassembler) Reset() {
	clear(r.buckets)
	r.hasLastDone = false
	r.hasNextStart = false
	r.waitIDR = false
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
func (r *remoteHostRTPReassembler) Push(pkt *rtp.Packet) (frames []kongproto.RemoteHostFrame, needPLI bool) {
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
		b = &RtpFrameBucket{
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
	b.hasCachedFrame = false
	if !b.hasMinSeq || seqBefore(pkt.SequenceNumber, b.minSeq) {
		b.minSeq = pkt.SequenceNumber
		b.hasMinSeq = true
	}
	if pkt.Marker {
		b.hasMarker = true
		b.markerSeq = pkt.SequenceNumber
	}

	// Process buckets in timestamp order. Fast-path the common single-bucket
	// case on the stack with zero heap allocations and no sort.
	var tsStack [8]uint32
	var tss []uint32
	if len(r.buckets) <= len(tsStack) {
		tss = tsStack[:0]
	} else {
		tss = make([]uint32, 0, len(r.buckets))
	}
	for ts := range r.buckets {
		tss = append(tss, ts)
	}
	if len(tss) > 1 {
		sort.Slice(tss, func(i, j int) bool { return tsBefore(tss[i], tss[j]) })
	}

	for idx, ts := range tss {
		cur := r.buckets[ts]
		if cur == nil {
			continue
		}
		startSeq, ok := r.frameStartSeq(cur, tss[idx:])
		if ok && cur.hasMarker && r.bucketComplete(cur, startSeq, cur.markerSeq) {
			var frame kongproto.RemoteHostFrame
			var err error
			if startSeq == cur.minSeq && cur.hasCachedFrame && cur.cachedForCount == len(cur.packets) {
				frame = cur.cachedFrame
				if !cur.cachedValid {
					err = errors.New("remotehost rtp: invalid cached frame")
				}
			} else {
				frame, err = r.assembleBucket(cur, startSeq, cur.markerSeq)
			}
			delete(r.buckets, ts)
			r.lastDoneTS = ts
			r.lastDoneSeq = cur.markerSeq
			r.hasLastDone = true
			r.nextStartSeq = cur.markerSeq + 1
			r.hasNextStart = true
			if err == nil && len(frame.Data) > 0 {
				if frame.Keyframe {
					r.waitIDR = false
					frames = append(frames, frame)
				} else if !r.waitIDR {
					frames = append(frames, frame)
				}
			} else {
				r.waitIDR = true
				needPLI = true
			}
			continue
		}

		// Fast-forward recovery: if cur itself (after a completely lost prior
		// frame gap) or any newer bucket already holds a complete self-contained
		// IDR keyframe, evict obsolete pre-keyframe state immediately instead of
		// stalling up to 700ms waiting for superseded frames.
		if r.hasNextStart && cur.hasMinSeq && seqBefore(r.nextStartSeq, cur.minSeq) &&
			r.findCompleteKeyframeIndex(tss, idx) == idx {
			r.hasNextStart = false
			var frame kongproto.RemoteHostFrame
			var err error
			if cur.hasCachedFrame && cur.cachedForCount == len(cur.packets) {
				frame = cur.cachedFrame
				if !cur.cachedValid {
					err = errors.New("remotehost rtp: invalid cached frame")
				}
			} else {
				frame, err = r.assembleBucket(cur, cur.minSeq, cur.markerSeq)
			}
			if err == nil && len(frame.Data) > 0 {
				delete(r.buckets, ts)
				r.lastDoneTS = ts
				r.lastDoneSeq = cur.markerSeq
				r.hasLastDone = true
				r.nextStartSeq = cur.markerSeq + 1
				r.hasNextStart = true
				r.waitIDR = false
				frames = append(frames, frame)
				continue
			}
		}
		if kfIdx := r.findCompleteKeyframeIndex(tss, idx+1); kfIdx > idx {
			for j := idx; j < kfIdx; j++ {
				delete(r.buckets, tss[j])
				r.lastDoneTS = tss[j]
				r.hasLastDone = true
			}
			r.hasNextStart = false
			continue
		}

		// If this bucket exceeded the RTT-adapted NACK wait budget / max bucket cap,
		// evict it cleanly and request a fresh keyframe.
		waitBudget := r.frameWaitBudget(cur)
		bucketCap := r.maxBuckets
		if bucketCap <= 0 {
			bucketCap = RemoteHostRTPMinBuckets
		}
		expired := now.Sub(cur.firstSeen) >= waitBudget || len(r.buckets) > bucketCap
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
			r.waitIDR = true
			needPLI = true
			continue
		}
		// Keep waiting for NACK recovery of the oldest pending frame rather
		// than emitting out-of-order P-frames ahead of it.
		break
	}
	return frames, needPLI
}

// findCompleteKeyframeIndex scans newer buckets starting at fromIdx for any
// self-contained complete IDR keyframe so the reassembler can fast-forward
// past lost P-frames immediately without waiting out the full NACK timeout.
func (r *remoteHostRTPReassembler) findCompleteKeyframeIndex(sortedTS []uint32, fromIdx int) int {
	for j := fromIdx; j < len(sortedTS); j++ {
		b := r.buckets[sortedTS[j]]
		if b == nil || !b.hasMinSeq || !b.hasMarker {
			continue
		}
		if b.hasCachedFrame && b.cachedForCount == len(b.packets) {
			if b.cachedValid && b.cachedFrame.Keyframe && len(b.cachedFrame.Data) > 0 {
				return j
			}
			continue
		}
		first := b.packets[b.minSeq]
		if first == nil || !r.isPartitionHead(first.Payload) {
			continue
		}
		if !r.bucketComplete(b, b.minSeq, b.markerSeq) {
			continue
		}
		frame, err := r.assembleBucket(b, b.minSeq, b.markerSeq)
		b.hasCachedFrame = true
		b.cachedForCount = len(b.packets)
		b.cachedValid = err == nil && len(frame.Data) > 0
		b.cachedFrame = frame
		if b.cachedValid && frame.Keyframe {
			return j
		}
	}
	return -1
}

// frameStartSeq determines the expected first RTP sequence number of cur.
func (r *remoteHostRTPReassembler) frameStartSeq(cur *RtpFrameBucket, sortedTS []uint32) (uint16, bool) {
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

func (r *remoteHostRTPReassembler) isPartitionHead(payload []byte) bool {
	if len(payload) == 0 {
		return false
	}
	switch r.codec {
	case kongproto.RemoteHostCodecHEVC:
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

func (r *remoteHostRTPReassembler) bucketComplete(b *RtpFrameBucket, startSeq, endSeq uint16) bool {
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

func (r *remoteHostRTPReassembler) assembleBucket(b *RtpFrameBucket, startSeq, endSeq uint16) (kongproto.RemoteHostFrame, error) {
	pktCount := int(uint16(endSeq-startSeq)) + 1
	estimated := pktCount * 1024
	var raw []byte
	switch r.codec {
	case kongproto.RemoteHostCodecHEVC:
		var dep codecs.H265Depacketizer
		annexB := make([]byte, 0, estimated)
		for seq := startSeq; ; seq++ {
			pkt := b.packets[seq]
			out, err := dep.Unmarshal(pkt.Payload)
			if err != nil {
				return kongproto.RemoteHostFrame{}, err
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
		raw = make([]byte, 0, estimated)
		for seq := startSeq; ; seq++ {
			pkt := b.packets[seq]
			out, err := dep.Unmarshal(pkt.Payload)
			if err != nil {
				return kongproto.RemoteHostFrame{}, err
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
		return kongproto.RemoteHostFrame{}, errors.New("remotehost rtp: empty depacketized frame")
	}
	ptsMicros := (int64(b.timestamp) * 1000) / 90
	return kongproto.RemoteHostFrame{
		Data:      raw,
		Codec:     r.codec,
		Keyframe:  avccContainsKeyframe(r.codec, raw),
		PTSMicros: ptsMicros,
	}, nil
}

// --- Lightweight XOR FEC (0-RTT Single-Packet Recovery) ---

type remoteHostFECEntry struct {
	baseSeq   uint16
	count     int
	parityRow byte
	lenXor    uint16
	body      []byte
	used      bool
}

type remoteHostFECRingSlot struct {
	seq uint16
	raw []byte
	ok  bool
}

// remoteHostFECDecoder caches recent raw RTP packets and GF(256) Cauchy/XOR parity
// packets to reconstruct single OR multi-packet burst losses with 0-RTT delay.
type remoteHostFECDecoder struct {
	rtpRing        [512]remoteHostFECRingSlot
	fecRing        [64]remoteHostFECEntry
	fecPos         int
	activeFECCount int
	maxSeq         uint16
	hasMaxSeq      bool
}

func NewRemoteHostFECDecoder() *remoteHostFECDecoder {
	return &remoteHostFECDecoder{}
}

func (d *remoteHostFECDecoder) expireStaleFEC() {
	if !d.hasMaxSeq || d.activeFECCount == 0 {
		return
	}
	for i := range d.fecRing {
		e := &d.fecRing[i]
		if e.used || e.count < 2 || len(e.body) == 0 {
			continue
		}
		lastSeq := e.baseSeq + uint16(e.count) - 1
		if seqBefore(lastSeq+128, d.maxSeq) {
			e.used = true
			e.body = nil
			if d.activeFECCount > 0 {
				d.activeFECCount--
			}
		}
	}
}

func (d *remoteHostFECDecoder) RecordRTP(seq uint16, raw []byte) [][]byte {
	if !d.hasMaxSeq || seqBefore(d.maxSeq, seq) {
		d.maxSeq = seq
		d.hasMaxSeq = true
	}
	slot := &d.rtpRing[seq&0x1ff]
	if slot.ok && slot.seq == seq {
		return nil
	}
	slot.seq = seq
	slot.raw = append(slot.raw[:0], raw...)
	slot.ok = true
	if d.activeFECCount == 0 {
		return nil
	}
	return d.tryRecover()
}

func (d *remoteHostFECDecoder) PushFEC(fecRaw []byte) [][]byte {
	if len(fecRaw) <= RemoteHostFECHeaderSize {
		return nil
	}
	baseSeq := binary.BigEndian.Uint16(fecRaw[0:2])
	count := int(fecRaw[2])
	parityRow := fecRaw[3]
	if count < 2 || count > 16 || parityRow > 4 {
		return nil
	}
	lenXor := binary.BigEndian.Uint16(fecRaw[4:6])
	body := append([]byte(nil), fecRaw[RemoteHostFECHeaderSize:]...)
	prev := &d.fecRing[d.fecPos]
	if !prev.used && prev.count >= 2 && len(prev.body) > 0 && d.activeFECCount > 0 {
		d.activeFECCount--
	}
	d.fecRing[d.fecPos] = remoteHostFECEntry{
		baseSeq:   baseSeq,
		count:     count,
		parityRow: parityRow,
		lenXor:    lenXor,
		body:      body,
		used:      false,
	}
	d.activeFECCount++
	d.fecPos = (d.fecPos + 1) % len(d.fecRing)
	return d.tryRecover()
}

// retireFECEntries marks parity entries as consumed and releases their bodies.
func (d *remoteHostFECDecoder) retireFECEntries(entries []*remoteHostFECEntry) {
	for _, e := range entries {
		if e.used {
			continue
		}
		e.used = true
		e.body = nil
		if d.activeFECCount > 0 {
			d.activeFECCount--
		}
	}
}

func (d *remoteHostFECDecoder) tryRecover() [][]byte {
	d.expireStaleFEC()
	if d.activeFECCount == 0 {
		return nil
	}
	var recovered [][]byte
	// Group active parity entries by (baseSeq, count) on stack arrays so
	// recovery avoids per-packet map allocations.
	type groupKey struct {
		baseSeq uint16
		count   int
	}
	var groupKeys [64]groupKey
	var groupEntries [64][5]*remoteHostFECEntry
	var groupCounts [64]int
	numGroups := 0
	for i := range d.fecRing {
		e := &d.fecRing[i]
		if e.used || e.count < 2 || len(e.body) == 0 {
			continue
		}
		k := groupKey{baseSeq: e.baseSeq, count: e.count}
		gIdx := -1
		for gi := 0; gi < numGroups; gi++ {
			if groupKeys[gi] == k {
				gIdx = gi
				break
			}
		}
		if gIdx < 0 {
			gIdx = numGroups
			groupKeys[gIdx] = k
			numGroups++
		}
		cnt := groupCounts[gIdx]
		if cnt < len(groupEntries[gIdx]) {
			groupEntries[gIdx][cnt] = e
			groupCounts[gIdx] = cnt + 1
		}
	}

	for gi := 0; gi < numGroups; gi++ {
		gk := groupKeys[gi]
		entries := groupEntries[gi][:groupCounts[gi]]
		var missingBuf [16]int
		missingCols := missingBuf[:0]
		maxKnownLen := 0
		for col := 0; col < gk.count; col++ {
			s := gk.baseSeq + uint16(col)
			slot := &d.rtpRing[s&0x1ff]
			if !slot.ok || slot.seq != s {
				missingCols = append(missingCols, col)
			} else if len(slot.raw) > maxKnownLen {
				maxKnownLen = len(slot.raw)
			}
		}
		if len(missingCols) == 0 {
			d.retireFECEntries(entries)
			continue
		}
		// Deduplicate distinct parity rows available for this window.
		var seenRow [5]bool
		var eqBuf [5]*remoteHostFECEntry
		eqs := eqBuf[:0]
		maxBodyLen := 0
		for _, e := range entries {
			if int(e.parityRow) >= len(seenRow) || seenRow[e.parityRow] {
				continue
			}
			seenRow[e.parityRow] = true
			eqs = append(eqs, e)
			if len(e.body) > maxBodyLen {
				maxBodyLen = len(e.body)
			}
		}
		if maxKnownLen > maxBodyLen {
			// The encoder sizes every parity body to the longest source packet
			// of its window, so parity shorter than a received source packet was
			// not computed over these packets. Discard it: subtracting the
			// longer packet would index past the equation rows.
			d.retireFECEntries(entries)
			continue
		}
		m := len(missingCols)
		if len(eqs) < m || maxBodyLen == 0 {
			continue
		}
		eqs = eqs[:m]

		// Build m x m GF(256) system: A * X = B where X[i] = [lenHi, lenLo, body...]
		// for missingCols[i].
		aMat := make([][]byte, m)
		bMat := make([][]byte, m)
		for rowIdx, e := range eqs {
			aRow := make([]byte, m)
			for j, missCol := range missingCols {
				aRow[j] = cauchyCoeff(int(e.parityRow), missCol)
			}
			bRow := make([]byte, 2+maxBodyLen)
			bRow[0] = byte(e.lenXor >> 8)
			bRow[1] = byte(e.lenXor & 0xff)
			copy(bRow[2:], e.body)

			// Subtract known source packets from RHS.
			for col := 0; col < gk.count; col++ {
				s := gk.baseSeq + uint16(col)
				slot := &d.rtpRing[s&0x1ff]
				if !slot.ok || slot.seq != s {
					continue
				}
				c := cauchyCoeff(int(e.parityRow), col)
				l := uint16(len(slot.raw))
				bRow[0] ^= gfMul(c, byte(l>>8))
				bRow[1] ^= gfMul(c, byte(l&0xff))
				gfMulAddSlice(bRow[2:], slot.raw, c)
			}
			aMat[rowIdx] = aRow
			bMat[rowIdx] = bRow
		}

		if !solveGF256LinearSystem(aMat, bMat) {
			continue
		}
		d.retireFECEntries(entries)
		for j, missCol := range missingCols {
			recLen := int(binary.BigEndian.Uint16(bMat[j][0:2]))
			if recLen <= 0 || recLen > maxBodyLen {
				continue
			}
			pktRaw := append([]byte(nil), bMat[j][2:2+recLen]...)
			missSeq := gk.baseSeq + uint16(missCol)
			slot := &d.rtpRing[missSeq&0x1ff]
			slot.seq = missSeq
			slot.raw = append(slot.raw[:0], pktRaw...)
			slot.ok = true
			recovered = append(recovered, pktRaw)
		}
	}
	return recovered
}

const FastMouseMoveDatagramSize = 25

// encodeFastMouseMoveDatagram packs one pure mouse_move event into 25 bytes
// for zero-HOL unreliable QUIC datagram delivery over Iroh:
//
//	[0:4]   seq       (uint32 BE, monotonic; receiver drops stale seq)
//	[4:8]   displayID (uint32 BE)
//	[8:16]  x         (float64 IEEE-754 BE, normalized 0..1)
//	[16:24] y         (float64 IEEE-754 BE, normalized 0..1)
//	[24]    modBits   (bit0=cmd, bit1=ctrl, bit2=alt, bit3=shift)
func EncodeFastMouseMoveDatagram(seq, displayID uint32, x, y float64, mods []string) []byte {
	buf := make([]byte, FastMouseMoveDatagramSize)
	binary.BigEndian.PutUint32(buf[0:4], seq)
	binary.BigEndian.PutUint32(buf[4:8], displayID)
	binary.BigEndian.PutUint64(buf[8:16], math.Float64bits(x))
	binary.BigEndian.PutUint64(buf[16:24], math.Float64bits(y))
	var bits byte
	for _, m := range mods {
		switch m {
		case "cmd", "command":
			bits |= 1 << 0
		case "ctrl", "control":
			bits |= 1 << 1
		case "alt", "option":
			bits |= 1 << 2
		case "shift":
			bits |= 1 << 3
		}
	}
	buf[24] = bits
	return buf
}

func DecodeFastMouseMoveDatagram(raw []byte) (seq uint32, ev kongproto.RemoteHostInputEvent, ok bool) {
	if len(raw) < FastMouseMoveDatagramSize {
		return 0, kongproto.RemoteHostInputEvent{}, false
	}
	seq = binary.BigEndian.Uint32(raw[0:4])
	displayID := binary.BigEndian.Uint32(raw[4:8])
	x := math.Float64frombits(binary.BigEndian.Uint64(raw[8:16]))
	y := math.Float64frombits(binary.BigEndian.Uint64(raw[16:24]))
	if math.IsNaN(x) || math.IsNaN(y) || x < 0 || x > 1 || y < 0 || y > 1 {
		return 0, kongproto.RemoteHostInputEvent{}, false
	}
	bits := raw[24]
	var mods []string
	if bits&(1<<0) != 0 {
		mods = append(mods, "cmd")
	}
	if bits&(1<<1) != 0 {
		mods = append(mods, "ctrl")
	}
	if bits&(1<<2) != 0 {
		mods = append(mods, "alt")
	}
	if bits&(1<<3) != 0 {
		mods = append(mods, "shift")
	}
	return seq, kongproto.RemoteHostInputEvent{
		Kind:      "mouse_move",
		DisplayID: displayID,
		X:         x,
		Y:         y,
		Modifiers: mods,
	}, true
}
