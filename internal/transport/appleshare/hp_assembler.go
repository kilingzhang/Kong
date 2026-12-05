package appleshare

import (
	"bytes"
	"encoding/binary"
	"sort"
)

const (
	hpMaxPacketsPerPicture = 8192
	hpMaxBufferedBytes     = 64 << 20
	hpMaxPendingPictures   = 512
	hpCompleteStallMs      = 200
	hpIncompleteStallMs    = 1000
)

type nalChunk struct {
	b []byte
}

type hpPart struct {
	units    [][]nalChunk
	fragment []byte
}

type hpPendingPicture struct {
	don        int64
	stripe     int
	count      int
	parts      map[int]hpPart
	lastPartAt int64
	data       []byte
	key        bool
	doneAt     int64
	bytes      int64
	timestamp  uint32
}

// hpVideoAssembler reassembles Apple RTP video packets across horizontal stripes
// and emits Annex-B frames strictly in unwrapped 16-bit decoding order (DON).
type hpVideoAssembler struct {
	baseSSRC     uint32
	stripes      int
	codec        HPCodec
	canvasWidth  int
	canvasHeight int
	onPicture    func(HPStripeFrame)
	onLoss       func()

	pictures      map[int64]*hpPendingPicture
	orphanParams  map[uint64]hpPart
	bufferedBytes int64
	hasRef        bool
	refDON        int64
	hasNext       bool
	nextDON       int64
	emitted       int
	skipped       int
	malformed     int
}

func newHPVideoAssembler(baseSSRC uint32, stripes, width, height int, codec HPCodec, onPicture func(HPStripeFrame), onLoss func()) *hpVideoAssembler {
	if stripes < 1 {
		stripes = 1
	}
	return &hpVideoAssembler{
		baseSSRC:     baseSSRC,
		stripes:      stripes,
		codec:        codec,
		canvasWidth:  width,
		canvasHeight: height,
		onPicture:    onPicture,
		onLoss:       onLoss,
		pictures:     make(map[int64]*hpPendingPicture),
		orphanParams: make(map[uint64]hpPart),
	}
}

func (a *hpVideoAssembler) push(pkt rtpPacket, nowMs int64) {
	a.collect(pkt, nowMs)
	a.checkStall(nowMs)
}

func (a *hpVideoAssembler) tick(nowMs int64) {
	a.checkStall(nowMs)
}

func (a *hpVideoAssembler) collect(pkt rtpPacket, nowMs int64) {
	stripe := int(uint32(pkt.ssrc - a.baseSSRC))
	if stripe < 0 || stripe >= a.stripes || len(pkt.ext) != 8 {
		return
	}
	count := int(binary.BigEndian.Uint16(pkt.ext[4:6]))
	if count <= 0 || count > hpMaxPacketsPerPicture {
		a.malformed++
		return
	}

	if a.codec == HPCodecH264 && len(pkt.payload) > 0 && (pkt.payload[0]&0x80) != 0 && (pkt.payload[0]&0x1F) == 18 {
		units := parseH264ParamUnits(pkt.payload)
		if len(units) == 0 {
			a.malformed++
			return
		}
		part := hpPart{units: units}
		nextSeq := int((uint32(pkt.seq) + 1) & 0xFFFF)
		var owner *hpPendingPicture
		for _, pic := range a.pictures {
			if pic.stripe == stripe && pic.data == nil {
				if _, ok := pic.parts[nextSeq]; ok {
					owner = pic
					break
				}
			}
		}
		if owner != nil {
			a.addPart(owner, int(pkt.seq), part, nowMs)
		} else {
			if len(a.orphanParams) > 64 {
				clear(a.orphanParams)
			}
			a.orphanParams[(uint64(pkt.ssrc)<<16)|uint64(pkt.seq)] = part
		}
		return
	}

	wireDON, hasDON, part, ok := a.parsePayload(pkt.payload)
	if !ok {
		a.malformed++
		return
	}
	if !hasDON {
		wireDON = int(binary.BigEndian.Uint16(pkt.ext[6:8]))
	}
	if !a.hasRef {
		a.refDON = int64(wireDON)
		a.hasRef = true
	}
	reference := a.refDON
	if a.hasNext {
		reference = a.nextDON
	}
	don := reference + int64(wrappedDeltaU16(wireDON, int(reference)))
	if a.hasNext && don < a.nextDON {
		return
	}

	pic := a.pictures[don]
	if pic != nil {
		if pic.stripe != stripe || pic.count != count {
			a.malformed++
			return
		}
	} else {
		pic = &hpPendingPicture{
			don:        don,
			stripe:     stripe,
			count:      count,
			parts:      make(map[int]hpPart, count),
			lastPartAt: nowMs,
			timestamp:  pkt.timestamp,
		}
		a.pictures[don] = pic
	}

	prevSeq := (uint32(pkt.seq) - 1) & 0xFFFF
	if orphan, ok := a.orphanParams[(uint64(pkt.ssrc)<<16)|uint64(prevSeq)]; ok {
		delete(a.orphanParams, (uint64(pkt.ssrc)<<16)|uint64(prevSeq))
		a.addPart(pic, int(prevSeq), orphan, nowMs)
	}
	a.addPart(pic, int(pkt.seq), part, nowMs)
}

func (a *hpVideoAssembler) addPart(pic *hpPendingPicture, seq int, part hpPart, nowMs int64) {
	if pic.data != nil || len(pic.parts) >= pic.count {
		return
	}
	if _, exists := pic.parts[seq]; exists {
		return
	}
	pic.parts[seq] = part
	pic.lastPartAt = nowMs
	sz := int64(len(part.fragment))
	for _, u := range part.units {
		for _, c := range u {
			sz += int64(len(c.b))
		}
	}
	pic.bytes += sz
	a.bufferedBytes += sz
	if len(pic.parts) != pic.count {
		return
	}

	seqs := make([]int, 0, len(pic.parts))
	for k := range pic.parts {
		seqs = append(seqs, k)
	}
	anchor := seqs[0]
	sort.Slice(seqs, func(i, j int) bool {
		return wrappedDeltaU16(seqs[i], anchor) < wrappedDeltaU16(seqs[j], anchor)
	})
	ordered := make([]hpPart, len(seqs))
	for i, s := range seqs {
		ordered[i] = pic.parts[s]
	}

	annexB, isKey, ok := a.assembleParts(ordered)
	if !ok {
		a.malformed++
		a.drop(pic.don)
		return
	}
	pic.data = annexB
	pic.key = isKey
	pic.doneAt = nowMs
	pic.parts = nil
	a.bufferedBytes += int64(len(annexB)) - pic.bytes
	pic.bytes = int64(len(annexB))

	if !a.hasNext && pic.key {
		a.startAt(pic.don)
	}
	a.emitReady()
}

func (a *hpVideoAssembler) parsePayload(p []byte) (don int, hasDON bool, part hpPart, ok bool) {
	if a.codec == HPCodecH264 {
		return parseH264Payload(p)
	}
	return parseHEVCPayload(p)
}

func parseHEVCPayload(p []byte) (int, bool, hpPart, bool) {
	if len(p) < 4 {
		return 0, false, hpPart{}, false
	}
	nalType := (p[0] >> 1) & 0x3F
	don := int(binary.BigEndian.Uint16(p[2:4]))
	if nalType < 48 {
		unit := []nalChunk{{b: p[:2]}, {b: p[4:]}}
		return don, true, hpPart{units: [][]nalChunk{unit}}, true
	}
	if nalType == 48 {
		units := parseAggregatedUnits(p, 4, 2)
		if len(units) == 0 {
			return 0, false, hpPart{}, false
		}
		return don, true, hpPart{units: units}, true
	}
	if nalType == 49 {
		if len(p) < 5 {
			return 0, false, hpPart{}, false
		}
		fuDON := int(binary.BigEndian.Uint16(p[3:5]))
		return fuDON, true, hpPart{fragment: p}, true
	}
	return 0, false, hpPart{}, false
}

func parseH264Payload(p []byte) (int, bool, hpPart, bool) {
	if len(p) < 2 {
		return 0, false, hpPart{}, false
	}
	nalType := p[0] & 0x1F
	switch {
	case nalType >= 1 && nalType <= 23:
		return 0, false, hpPart{units: [][]nalChunk{{{b: p}}}}, true
	case nalType == 24:
		units := parseAggregatedUnits(p, 1, 1)
		return 0, false, hpPart{units: units}, len(units) > 0
	case nalType == 25:
		if len(p) < 4 {
			return 0, false, hpPart{}, false
		}
		units := parseAggregatedUnits(p, 3, 1)
		return int(binary.BigEndian.Uint16(p[1:3])), true, hpPart{units: units}, len(units) > 0
	case nalType == 28:
		if len(p) < 3 {
			return 0, false, hpPart{}, false
		}
		return 0, false, hpPart{fragment: p}, true
	case nalType == 29:
		if len(p) < 5 {
			return 0, false, hpPart{}, false
		}
		return int(binary.BigEndian.Uint16(p[2:4])), true, hpPart{fragment: p}, true
	default:
		return 0, false, hpPart{}, false
	}
}

func parseAggregatedUnits(p []byte, start, minNAL int) [][]nalChunk {
	var units [][]nalChunk
	off := start
	for off < len(p) {
		if off+2 > len(p) {
			return nil
		}
		sz := int(binary.BigEndian.Uint16(p[off : off+2]))
		off += 2
		if sz < minNAL || off+sz > len(p) {
			return nil
		}
		units = append(units, []nalChunk{{b: p[off : off+sz]}})
		off += sz
	}
	return units
}

func parseH264ParamUnits(p []byte) [][]nalChunk {
	idx := bytes.Index(p, []byte("avcC"))
	if idx < 0 {
		return nil
	}
	off := idx + 4 + 5
	if off >= len(p) {
		return nil
	}
	var units [][]nalChunk
	readSets := func(n int) bool {
		for i := 0; i < n; i++ {
			if off+2 > len(p) {
				return false
			}
			sz := int(binary.BigEndian.Uint16(p[off : off+2]))
			off += 2
			if sz < 1 || off+sz > len(p) {
				return false
			}
			units = append(units, []nalChunk{{b: p[off : off+sz]}})
			off += sz
		}
		return true
	}
	numSPS := int(p[off] & 0x1F)
	off++
	if !readSets(numSPS) {
		return nil
	}
	if off < len(p) {
		numPPS := int(p[off])
		off++
		if !readSets(numPPS) {
			return nil
		}
	}
	return units
}

func (a *hpVideoAssembler) assembleParts(parts []hpPart) ([]byte, bool, bool) {
	var units [][]nalChunk
	openType := -1
	var open []nalChunk
	h264 := a.codec == HPCodecH264

	for _, part := range parts {
		if part.fragment == nil {
			if open != nil {
				return nil, false, false
			}
			units = append(units, part.units...)
			continue
		}
		p := part.fragment
		fuIdx := 2
		mask := byte(0x3F)
		if h264 {
			fuIdx = 1
			mask = 0x1F
		}
		if len(p) <= fuIdx {
			return nil, false, false
		}
		fu := p[fuIdx]
		nalType := int(fu & mask)
		if (fu & 0x80) != 0 {
			if open != nil {
				return nil, false, false
			}
			var hdr []byte
			if h264 {
				hdr = []byte{(p[0] & 0xE0) | byte(nalType)}
			} else {
				hdr = []byte{(p[0] & 0x81) | byte(nalType<<1), p[1]}
			}
			open = []nalChunk{{b: hdr}}
			openType = nalType
		} else if open == nil || openType != nalType {
			return nil, false, false
		}
		dataStart := 5
		if h264 {
			if (p[0] & 0x1F) == 29 {
				dataStart = 4
			} else {
				dataStart = 2
			}
		}
		if dataStart > len(p) {
			return nil, false, false
		}
		open = append(open, nalChunk{b: p[dataStart:]})
		if (fu & 0x40) != 0 {
			units = append(units, open)
			open = nil
		}
	}
	if open != nil || len(units) == 0 {
		return nil, false, false
	}

	var total int64
	for _, u := range units {
		total += 4
		for _, c := range u {
			total += int64(len(c.b))
		}
	}
	if total > hpMaxBufferedBytes {
		return nil, false, false
	}

	out := make([]byte, int(total))
	pos := 0
	isKey := false
	for _, u := range units {
		out[pos+3] = 1
		pos += 4
		for _, c := range u {
			copy(out[pos:], c.b)
			pos += len(c.b)
		}
		firstByte := u[0].b[0]
		if h264 {
			nt := firstByte & 0x1F
			if nt == 5 || nt == 7 {
				isKey = true
			}
		} else {
			nt := (firstByte >> 1) & 0x3F
			if nt >= 16 && nt <= 21 {
				isKey = true
			}
		}
	}
	return out, isKey, true
}

func (a *hpVideoAssembler) startAt(keyDON int64) {
	for don := range a.pictures {
		if don < keyDON {
			a.drop(don)
		}
	}
	a.nextDON = keyDON
	a.hasNext = true
}

func (a *hpVideoAssembler) emitReady() {
	if !a.hasNext {
		return
	}
	for {
		pic := a.pictures[a.nextDON]
		if pic == nil || pic.data == nil {
			break
		}
		a.drop(a.nextDON)
		a.nextDON++
		a.emitted++
		if a.onPicture != nil {
			a.onPicture(HPStripeFrame{
				Codec:        a.codec,
				CanvasWidth:  a.canvasWidth,
				CanvasHeight: a.canvasHeight,
				Stripes:      a.stripes,
				Stripe:       pic.stripe,
				Keyframe:     pic.key,
				DON:          uint16(pic.don & 0xFFFF),
				PTSMicros:    int64(pic.timestamp) * 1_000_000 / 90000,
				AnnexB:       pic.data,
			})
		}
	}
}

func (a *hpVideoAssembler) drop(don int64) {
	if pic, ok := a.pictures[don]; ok {
		a.bufferedBytes -= pic.bytes
		delete(a.pictures, don)
	}
}

func (a *hpVideoAssembler) dropAll() {
	clear(a.pictures)
	a.bufferedBytes = 0
}

func (a *hpVideoAssembler) checkStall(nowMs int64) {
	overflow := len(a.pictures) > hpMaxPendingPictures || a.bufferedBytes > hpMaxBufferedBytes
	stall := overflow
	if !stall && a.hasNext {
		for _, pic := range a.pictures {
			if pic.data != nil {
				if nowMs-pic.doneAt > hpCompleteStallMs {
					stall = true
					break
				}
			} else if nowMs-pic.lastPartAt > hpIncompleteStallMs {
				stall = true
				break
			}
		}
	}
	if !stall {
		return
	}
	if a.hasNext {
		var bestKeyDON int64
		hasBest := false
		for _, pic := range a.pictures {
			if pic.data != nil && pic.key && pic.don > a.nextDON {
				if !hasBest || pic.don < bestKeyDON {
					bestKeyDON = pic.don
					hasBest = true
				}
			}
		}
		if hasBest {
			keyStripes := make(map[int]bool, a.stripes)
			for _, pic := range a.pictures {
				if pic.data != nil && pic.key && pic.don >= bestKeyDON {
					keyStripes[pic.stripe] = true
				}
			}
			orphaned := false
			for d := a.nextDON; d < bestKeyDON; d++ {
				stripe := -1
				if pic, ok := a.pictures[d]; ok {
					stripe = pic.stripe
				} else if a.stripes == 1 {
					stripe = 0
				}
				if !keyStripes[stripe] {
					orphaned = true
					break
				}
			}
			for don := range a.pictures {
				if don < bestKeyDON {
					a.drop(don)
					a.skipped++
				}
			}
			a.nextDON = bestKeyDON
			if orphaned && a.onLoss != nil {
				a.onLoss()
			}
			a.emitReady()
			return
		}
		a.dropAll()
		clear(a.orphanParams)
		a.hasNext = false
		a.hasRef = false
		if a.onLoss != nil {
			a.onLoss()
		}
		return
	}
	if overflow {
		a.dropAll()
		clear(a.orphanParams)
		a.hasRef = false
	}
}

func depayloadHPAudio(pkt rtpPacket) (HPAudioPacket, bool) {
	if pkt.pt != hpAudioPT || len(pkt.payload) < 8 {
		return HPAudioPacket{}, false
	}
	cp := make([]byte, len(pkt.payload))
	copy(cp, pkt.payload)
	return HPAudioPacket{
		Codec:      "aac_eld",
		SampleRate: 48000,
		Channels:   2,
		PTSMicros:  int64(pkt.timestamp) * 1_000_000 / 48000,
		Data:       cp,
	}, true
}

func wrappedDeltaU16(to, from int) int {
	d := ((to - from) % 0x10000 + 0x10000) % 0x10000
	if d >= 0x8000 {
		d -= 0x10000
	}
	return d
}
