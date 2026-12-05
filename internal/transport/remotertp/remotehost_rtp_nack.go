package remotertp

import (
	"sync"
	"time"

	"github.com/pion/rtcp"
)

// remoteHostNACKPacer spaces outbound RTCP NACKs per RTP sequence number by
// roughly one path RTT so 80ms+ WAN links do not trigger duplicate retransmit
// storms before the first NACK reply can arrive, while still retrying cleanly
// across the reassembler's wait budget if a retransmission itself is lost.
type remoteHostNACKPacer struct {
	mu       sync.Mutex
	nowFn    func() time.Time
	rtt      time.Duration
	lastSent map[uint16]time.Time
}

func newRemoteHostNACKPacer(nowFn func() time.Time) *remoteHostNACKPacer {
	if nowFn == nil {
		nowFn = time.Now
	}
	return &remoteHostNACKPacer{
		nowFn:    nowFn,
		lastSent: make(map[uint16]time.Time, 64),
	}
}

func (p *remoteHostNACKPacer) SetRTT(rtt time.Duration) {
	if p == nil || rtt <= 0 {
		return
	}
	p.mu.Lock()
	p.rtt = rtt
	p.mu.Unlock()
}

func (p *remoteHostNACKPacer) cooldownLocked() time.Duration {
	const minCooldown = 15 * time.Millisecond
	const maxCooldown = 400 * time.Millisecond
	cd := time.Duration(float64(p.rtt) * 0.85)
	if cd < minCooldown {
		return minCooldown
	}
	if cd > maxCooldown {
		return maxCooldown
	}
	return cd
}

func (p *remoteHostNACKPacer) Filter(pkts []rtcp.Packet) []rtcp.Packet {
	if p == nil || len(pkts) == 0 {
		return pkts
	}
	hasNACK := false
	for _, pkt := range pkts {
		if _, ok := pkt.(*rtcp.TransportLayerNack); ok {
			hasNACK = true
			break
		}
	}
	if !hasNACK {
		return pkts
	}

	now := p.nowFn()
	p.mu.Lock()
	cooldown := p.cooldownLocked()
	out := make([]rtcp.Packet, 0, len(pkts))
	for _, pkt := range pkts {
		nackPkt, ok := pkt.(*rtcp.TransportLayerNack)
		if !ok || nackPkt == nil {
			out = append(out, pkt)
			continue
		}
		var filteredPairs []rtcp.NackPair
		for _, pair := range nackPkt.Nacks {
			seqs := pair.PacketList()
			var kept []uint16
			for _, seq := range seqs {
				prev, seen := p.lastSent[seq]
				if !seen || now.Sub(prev) >= cooldown {
					p.lastSent[seq] = now
					kept = append(kept, seq)
				}
			}
			if len(kept) > 0 {
				filteredPairs = append(filteredPairs, rtcp.NackPairsFromSequenceNumbers(kept)...)
			}
		}
		if len(filteredPairs) > 0 {
			cp := *nackPkt
			cp.Nacks = filteredPairs
			out = append(out, &cp)
		}
	}
	if len(p.lastSent) > 256 {
		cutoff := now.Add(-2 * time.Second)
		for seq, sentAt := range p.lastSent {
			if sentAt.Before(cutoff) {
				delete(p.lastSent, seq)
			}
		}
	}
	p.mu.Unlock()
	return out
}

// remoteHostNACKDeduper tracks recently reported missing RTP sequences on the
// sender so duplicate NACKs emitted by un-paced peers within ~2*RTT do not
// inflate sender loss ratios by 2-3x. Protected by RemoteHostRTPSender.mu.
type remoteHostNACKDeduper struct {
	seen map[uint16]time.Time
}

func (d *remoteHostNACKDeduper) CountNew(nackPkt *rtcp.TransportLayerNack, now time.Time, rtt time.Duration) int {
	if nackPkt == nil {
		return 0
	}
	minWindow := remoteHostSenderBucketDur * remoteHostSenderBucketCount
	window := rtt * 2
	if window < minWindow {
		window = minWindow
	}
	if window > 3*time.Second {
		window = 3 * time.Second
	}
	if d.seen == nil {
		d.seen = make(map[uint16]time.Time, 64)
	}
	fresh := 0
	for _, pair := range nackPkt.Nacks {
		for _, seq := range pair.PacketList() {
			prev, ok := d.seen[seq]
			if !ok || now.Sub(prev) >= window {
				d.seen[seq] = now
				fresh++
			}
		}
	}
	if len(d.seen) > 2048 {
		cutoff := now.Add(-window)
		for seq, at := range d.seen {
			if at.Before(cutoff) {
				delete(d.seen, seq)
			}
		}
	}
	return fresh
}

// computeRemoteHostFramePacing chooses inter-batch pacing for SendFrame. On WAN
// keyframes, packets are spread into small batches (<= 6 packets) across a
// 12-16ms window instead of 4 large bursts so ISP queues and UDP receive buffers
// do not drop the tail of large IDRs.
func computeRemoteHostFramePacing(
	payloadCount int,
	keyframe, relayNow bool,
	pathRTTMs int64,
	budget *remoteHostProtectionBudgetController,
) (batchSize int, paceInterval, maxPaceWindow time.Duration) {
	batchSize = remoteHostBurstSizeDefault
	baseWindowMs := 4
	congState := "normal"
	maxFPS := 0
	if budget != nil {
		dec := budget.Last()
		if dec.BurstSize >= RemoteHostBurstSizeMin {
			batchSize = dec.BurstSize
		}
		if dec.PacingWindowMs > 0 {
			baseWindowMs = dec.PacingWindowMs
		}
		if dec.CongestionState != "" {
			congState = dec.CongestionState
		}
		maxFPS = dec.TargetMaxFPS
	}

	wanDirect := !relayNow && pathRTTMs >= 25
	if wanDirect && batchSize > 5 {
		batchSize = 5
	}
	wanKeyframe := keyframe && (relayNow || wanDirect) && payloadCount >= 12
	if wanKeyframe {
		if batchSize > 6 {
			batchSize = 6
		}
		targetWindow := time.Duration(baseWindowMs) * time.Millisecond
		if targetWindow < 12*time.Millisecond {
			targetWindow = 12 * time.Millisecond
		}
		if payloadCount >= 60 && maxFPS <= 60 && targetWindow < 16*time.Millisecond {
			targetWindow = 16 * time.Millisecond
		}
		if maxFPS > 60 {
			budgetCap := (time.Second / time.Duration(maxFPS)) / 3
			if budgetCap < time.Millisecond {
				budgetCap = time.Millisecond
			}
			if targetWindow > budgetCap {
				targetWindow = budgetCap
			}
		}
		batches := (payloadCount + batchSize - 1) / batchSize
		if batches > 1 {
			interval := targetWindow / time.Duration(batches-1)
			if interval < 250*time.Microsecond {
				interval = 250 * time.Microsecond
			}
			if interval > 2*time.Millisecond {
				interval = 2 * time.Millisecond
			}
			return batchSize, interval, targetWindow
		}
		return batchSize, 0, 0
	}

	shouldPace := keyframe || relayNow || congState != "normal" || payloadCount >= 24 || (wanDirect && payloadCount >= 10)
	if !shouldPace || payloadCount < batchSize*2 {
		return batchSize, 0, 0
	}

	// Cap non-WAN-keyframe pacing to at most 4 sleep batches per frame so timer
	// jitter never caps steady 60-144Hz P-frames.
	batchSize = max(batchSize, (payloadCount+3)/4)
	batches := (payloadCount + batchSize - 1) / batchSize
	if batches <= 1 {
		return batchSize, 0, 0
	}
	targetWindow := time.Duration(baseWindowMs) * time.Millisecond
	if keyframe {
		targetWindow = time.Duration(baseWindowMs+2) * time.Millisecond
	}
	if congState == "normal" && !relayNow && targetWindow > 6*time.Millisecond {
		targetWindow = 6 * time.Millisecond
	}
	if maxFPS > 60 {
		budgetCap := (time.Second / time.Duration(maxFPS)) / 3
		if budgetCap < time.Millisecond {
			budgetCap = time.Millisecond
		}
		if targetWindow > budgetCap {
			targetWindow = budgetCap
		}
	}
	interval := targetWindow / time.Duration(batches-1)
	if interval > 1500*time.Microsecond {
		interval = 1500 * time.Microsecond
	}
	return batchSize, interval, targetWindow
}

const (
	remoteHostSenderBucketDur   = 500 * time.Millisecond
	remoteHostSenderBucketCount = 4
)

type remoteHostSenderBucket struct {
	slot    int64
	packets int
	bytes   int64
	frames  int
	nacks   int
}

// remoteHostSenderWindow tracks packets, bytes, frames, and deduplicated NACKs
// over a rolling 2s window (4 x 500ms buckets) without destructive resets.
// Protected by RemoteHostRTPSender.mu.
type remoteHostSenderWindow struct {
	buckets   [remoteHostSenderBucketCount]remoteHostSenderBucket
	startedAt time.Time
}

func remoteHostSenderSlot(now time.Time) int64 {
	return now.UnixNano() / int64(remoteHostSenderBucketDur)
}

func (w *remoteHostSenderWindow) hasActive(curSlot int64) bool {
	minSlot := curSlot - int64(remoteHostSenderBucketCount-1)
	for i := range w.buckets {
		b := &w.buckets[i]
		if b.packets > 0 && b.slot >= minSlot && b.slot <= curSlot {
			return true
		}
	}
	return false
}

func (w *remoteHostSenderWindow) touchBucket(slot int64) *remoteHostSenderBucket {
	idx := int(slot % remoteHostSenderBucketCount)
	if idx < 0 {
		idx += remoteHostSenderBucketCount
	}
	b := &w.buckets[idx]
	if b.slot != slot {
		*b = remoteHostSenderBucket{slot: slot}
	}
	return b
}

func (w *remoteHostSenderWindow) AddSent(now time.Time, packets int, bytes int64, frames int) {
	if now.IsZero() {
		now = time.Now()
	}
	slot := remoteHostSenderSlot(now)
	if w.startedAt.IsZero() || now.Before(w.startedAt) || !w.hasActive(slot) {
		w.startedAt = now
	}
	b := w.touchBucket(slot)
	b.packets += packets
	b.bytes += bytes
	b.frames += frames
}

func (w *remoteHostSenderWindow) AddNACK(now time.Time, nacks int) {
	if nacks <= 0 {
		return
	}
	if now.IsZero() {
		now = time.Now()
	}
	slot := remoteHostSenderSlot(now)
	if w.startedAt.IsZero() || now.Before(w.startedAt) {
		w.startedAt = now
	}
	b := w.touchBucket(slot)
	b.nacks += nacks
}

func (w *remoteHostSenderWindow) Snapshot(now time.Time) (sentPackets int, sentBytes int64, framesSent int, nacks int, elapsedSec float64) {
	if w.startedAt.IsZero() {
		return 0, 0, 0, 0, 0
	}
	if now.IsZero() {
		now = time.Now()
	}
	curSlot := remoteHostSenderSlot(now)
	minSlot := curSlot - int64(remoteHostSenderBucketCount-1)
	for i := range w.buckets {
		b := &w.buckets[i]
		if b.slot >= minSlot && b.slot <= curSlot {
			sentPackets += b.packets
			sentBytes += b.bytes
			framesSent += b.frames
			nacks += b.nacks
		}
	}
	elapsedSec = now.Sub(w.startedAt).Seconds()
	if elapsedSec < 0 {
		elapsedSec = 0
	}
	maxWindowSec := float64(remoteHostSenderBucketCount) * remoteHostSenderBucketDur.Seconds()
	if elapsedSec > maxWindowSec {
		elapsedSec = maxWindowSec
	}
	return sentPackets, sentBytes, framesSent, nacks, elapsedSec
}

func (w *remoteHostSenderWindow) Reset() {
	w.buckets = [remoteHostSenderBucketCount]remoteHostSenderBucket{}
	w.startedAt = time.Time{}
}
