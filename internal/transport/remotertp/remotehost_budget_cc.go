package remotertp

import (
	"math"
	"sync"
	"time"
)

// StreamProtectionDecision is the joint video-bitrate + GF(256) Cauchy FEC
// redundancy allocation computed by remoteHostProtectionBudgetController.
// Aligned with cloud-gaming congestion control: distinguish wireless random
// packet loss (allocate more FEC budget without crushing video clarity) from
// true link congestion (throttle video bitrate + drop ladder cleanly).
type StreamProtectionDecision struct {
	VideoBitrateBps int
	FECBitrateBps   int
	FECParityRows   int     // 0..3 GF(256) Cauchy parity rows per group
	FECSuppressed   bool    // true during sustained congestion overuse to stop queue amplification
	BurstSize       int     // AIMD adaptive packet burst size per pacing batch (2..6)
	PacingWindowMs  int     // adaptive pacing window for large frames (ms)
	CongestionState string  // "normal", "random_loss", "congested"
	PearsonR        float64 // correlation between loss ratio and RTT inflation
	TargetScale     float64
	TargetMaxFPS    int
}

type budgetSample struct {
	lossRatio float64
	rttMs     float64
	at        time.Time
}

const (
	remoteHostFECSuppressHoldDur     = 8 * time.Second
	remoteHostFECResumeHeadroom      = 4 * time.Second
	remoteHostRecoveryCleanWindow    = 60 * time.Second
	remoteHostDirectCleanRecoverDur  = 6 * time.Second
	remoteHostDirectRecoveryCeiling  = 12_000_000
	RemoteHostBurstSizeMin           = 2
	remoteHostBurstSizeDefault       = 8
	remoteHostBurstSizeMax           = 16
)

// remoteHostProtectionBudgetController pairs a sliding-window Pearson pressure
// channel (correlating packet loss with RTT inflation) with a joint
// video/FEC budget allocator, sustained-overuse FEC suppression, and AIMD
// adaptive burst sizing.
type remoteHostProtectionBudgetController struct {
	mu               sync.Mutex
	samples          []budgetSample
	maxSamples       int
	minRTTMs         float64
	totalBps         int
	minVideoBps      int
	maxVideoBps      int
	congestedSince   time.Time
	healthySince     time.Time
	atFloorSince     time.Time
	normalSince      time.Time
	directCleanSince time.Time
	brokenBitrateBps int
	directBoostBps   int
	fecSuppressed    bool
	burstSize        int
	last             StreamProtectionDecision
}

func NewRemoteHostProtectionBudgetController(initialBps, minBps, maxBps int) *remoteHostProtectionBudgetController {
	if initialBps <= 0 {
		initialBps = remoteHostBitrateInitialBps
	}
	if minBps <= 0 {
		minBps = RemoteHostRelayBitrateMinBps
	}
	if maxBps <= minBps {
		maxBps = RemoteHostBitrateMaxBps
	}
	scale, fps := remoteHostAdaptiveLadder(initialBps)
	return &remoteHostProtectionBudgetController{
		maxSamples:  16,
		totalBps:    initialBps,
		minVideoBps: minBps,
		maxVideoBps: maxBps,
		burstSize:   remoteHostBurstSizeDefault,
		last: StreamProtectionDecision{
			VideoBitrateBps: initialBps,
			FECParityRows:   0,
			BurstSize:       remoteHostBurstSizeDefault,
			PacingWindowMs:  4,
			CongestionState: "normal",
			TargetScale:     scale,
			TargetMaxFPS:    fps,
		},
	}
}

// Observe updates the joint budget decision from the latest estimated link
// bitrate (bps), packet loss ratio (0.0..1.0), and measured RTT (ms).
func (c *remoteHostProtectionBudgetController) Observe(
	totalBps int,
	lossRatio float64,
	rttMs float64,
	isRelay bool,
	now time.Time,
) StreamProtectionDecision {
	if now.IsZero() {
		now = time.Now()
	}
	if lossRatio < 0 {
		lossRatio = 0
	}
	if lossRatio > 1 {
		lossRatio = 1
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if totalBps > 0 {
		c.totalBps = totalBps
	}
	if rttMs > 0 {
		if c.minRTTMs == 0 || rttMs < c.minRTTMs {
			c.minRTTMs = rttMs
		} else {
			// Slow upward drift so route switches don't stick forever to an old min RTT.
			c.minRTTMs = c.minRTTMs*0.995 + rttMs*0.005
		}
	}

	c.samples = append(c.samples, budgetSample{
		lossRatio: lossRatio,
		rttMs:     rttMs,
		at:        now,
	})
	if len(c.samples) > c.maxSamples {
		c.samples = c.samples[len(c.samples)-c.maxSamples:]
	}

	r := pearsonCorrelation(c.samples)
	rttInflation := 0.0
	if c.minRTTMs > 0 && rttMs > c.minRTTMs {
		rttInflation = rttMs - c.minRTTMs
	}

	state := "normal"
	fecShare := 0.0
	fecRows := 0

	switch {
	case lossRatio >= 0.015 && ((r >= 0.35 && rttInflation >= 6.0) || rttInflation >= 25.0):
		// True link congestion: loss correlates with meaningful queue-delay
		// growth (>= 6ms above baseline RTT) or severe RTT inflation (>= 25ms).
		// Throttle video aggressively and keep minimal 1-row FEC so we don't
		// amplify queue buildup.
		state = "congested"
		fecShare = 0.12
		fecRows = 1
	case lossRatio >= 0.015:
		// Wireless / random packet loss (low correlation with RTT inflation):
		// protect video frames with multi-row GF(256) Cauchy FEC instead of
		// crushing visual quality!
		state = "random_loss"
		switch {
		case lossRatio >= 0.08:
			fecShare = 0.35
			fecRows = 3
		case lossRatio >= 0.03:
			fecShare = 0.25
			fecRows = 2
		default:
			fecShare = 0.15
			fecRows = 1
		}
	case isRelay:
		state = "normal"
		fecShare = 0.10
		fecRows = 1
	}

	// Sustained-overuse FEC suppression: if true congestion persists beyond
	// remoteHostFECSuppressHoldDur, suppress FEC completely (0 rows) so parity
	// packets stop amplifying queue buildup; resume only after sustained safe
	// headroom (state == "normal" with low RTT inflation).
	if state == "congested" {
		c.healthySince = time.Time{}
		if c.congestedSince.IsZero() {
			c.congestedSince = now
		} else if now.Sub(c.congestedSince) >= remoteHostFECSuppressHoldDur {
			c.fecSuppressed = true
		}
	} else {
		c.congestedSince = time.Time{}
		if c.fecSuppressed {
			if state == "normal" && rttInflation < 8.0 {
				if c.healthySince.IsZero() {
					c.healthySince = now
				} else if now.Sub(c.healthySince) >= remoteHostFECResumeHeadroom {
					c.fecSuppressed = false
					c.healthySince = time.Time{}
				}
			} else {
				c.healthySince = time.Time{}
			}
		}
	}
	if c.fecSuppressed {
		fecShare = 0
		fecRows = 0
	}

	// AIMD adaptive burst sizing + pacing window: shrink burst size
	// multiplicatively on congestion to protect shallow router queues, and
	// grow additively back when RTT headroom is clean.
	if c.burstSize < RemoteHostBurstSizeMin {
		c.burstSize = remoteHostBurstSizeDefault
	}
	pacingWindowMs := 4
	switch state {
	case "congested":
		c.burstSize = max(RemoteHostBurstSizeMin, c.burstSize/2)
		pacingWindowMs = 10
		if c.fecSuppressed {
			pacingWindowMs = 12
		}
	case "random_loss":
		if c.burstSize > 3 {
			c.burstSize = 3
		}
		pacingWindowMs = 6
	default:
		if rttInflation < 8.0 && c.burstSize < remoteHostBurstSizeMax {
			c.burstSize++
		}
		if isRelay {
			pacingWindowMs = 6
		}
	}

	effectiveTotal := c.totalBps
	if state == "congested" {
		effectiveTotal = int(float64(effectiveTotal) * 0.80)
	}
	if effectiveTotal < c.minVideoBps {
		effectiveTotal = c.minVideoBps
	}
	if effectiveTotal > c.maxVideoBps {
		effectiveTotal = c.maxVideoBps
	}
	effectiveTotal = c.applyRecoveryCeilingLocked(state, rttInflation, effectiveTotal, now)
	effectiveTotal = c.applyDirectHeadroomLocked(state, isRelay, lossRatio, rttInflation, effectiveTotal, now)

	fecBps := int(float64(effectiveTotal) * fecShare)
	videoBps := effectiveTotal - fecBps
	if videoBps < c.minVideoBps {
		videoBps = c.minVideoBps
	}
	scale, maxFPS := remoteHostAdaptiveLadder(videoBps)
	maxFPS = c.applyCongestedFloorLocked(state, videoBps, maxFPS, now)

	dec := StreamProtectionDecision{
		VideoBitrateBps: videoBps,
		FECBitrateBps:   fecBps,
		FECParityRows:   fecRows,
		FECSuppressed:   c.fecSuppressed,
		BurstSize:       c.burstSize,
		PacingWindowMs:  pacingWindowMs,
		CongestionState: state,
		PearsonR:        r,
		TargetScale:     scale,
		TargetMaxFPS:    maxFPS,
	}
	c.last = dec
	return dec
}

// applyRecoveryCeilingLocked records the breaking rate when entering
// congestion and holds post-congestion recovery at 90% of brokenBitrateBps,
// probing upward once per 60s clean normal window.
func (c *remoteHostProtectionBudgetController) applyRecoveryCeilingLocked(
	state string,
	rttInflation float64,
	effectiveTotal int,
	now time.Time,
) int {
	if state == "congested" {
		c.normalSince = time.Time{}
		if c.last.CongestionState != "congested" || c.brokenBitrateBps == 0 {
			c.brokenBitrateBps = effectiveTotal
		}
		return effectiveTotal
	}
	if c.brokenBitrateBps <= 0 {
		c.normalSince = time.Time{}
		return effectiveTotal
	}
	if state == "normal" && rttInflation < 8.0 {
		if c.normalSince.IsZero() {
			c.normalSince = now
		}
	} else {
		c.normalSince = time.Time{}
	}
	ceiling := max(c.minVideoBps, min(c.maxVideoBps, (c.brokenBitrateBps*90)/100))
	if !c.normalSince.IsZero() && now.Sub(c.normalSince) >= remoteHostRecoveryCleanWindow {
		c.brokenBitrateBps += max(c.brokenBitrateBps/5, 300_000)
		ceiling = max(c.minVideoBps, min(c.maxVideoBps, (c.brokenBitrateBps*90)/100))
		if ceiling >= c.maxVideoBps {
			c.brokenBitrateBps = 0
			c.normalSince = time.Time{}
			return effectiveTotal
		}
		c.normalSince = now
	}
	if effectiveTotal > ceiling {
		return ceiling
	}
	return effectiveTotal
}

// applyCongestedFloorLocked steps FPS down through [20, 12, 8, 5] every 3s
// when stuck at minVideoBps under congestion.
func (c *remoteHostProtectionBudgetController) applyCongestedFloorLocked(
	state string,
	videoBps int,
	maxFPS int,
	now time.Time,
) int {
	if state != "congested" || videoBps > c.minVideoBps {
		c.atFloorSince = time.Time{}
		return maxFPS
	}
	if c.atFloorSince.IsZero() {
		c.atFloorSince = now
	}
	floorFPS := remoteHostCongestedFloorFPS(now.Sub(c.atFloorSince))
	if floorFPS < maxFPS {
		return floorFPS
	}
	return maxFPS
}

// ResetForPathUpgrade clears relay-era congestion memory and seeds fresh direct
// bitrate headroom when Iroh upgrades an active session from relay to direct P2P.
func (c *remoteHostProtectionBudgetController) ResetForPathUpgrade(
	newInitialBps int,
	rttMs float64,
	now time.Time,
) StreamProtectionDecision {
	if now.IsZero() {
		now = time.Now()
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	target := newInitialBps
	if target < c.minVideoBps {
		target = c.minVideoBps
	}
	if target > c.maxVideoBps {
		target = c.maxVideoBps
	}
	c.samples = c.samples[:0]
	c.minRTTMs = rttMs
	c.totalBps = target
	c.congestedSince = time.Time{}
	c.healthySince = time.Time{}
	c.atFloorSince = time.Time{}
	c.normalSince = time.Time{}
	c.directCleanSince = now
	c.brokenBitrateBps = 0
	c.directBoostBps = target
	c.fecSuppressed = false
	c.burstSize = remoteHostBurstSizeDefault

	scale, maxFPS := remoteHostAdaptiveLadder(target)
	dec := StreamProtectionDecision{
		VideoBitrateBps: target,
		FECBitrateBps:   0,
		FECParityRows:   0,
		FECSuppressed:   false,
		BurstSize:       c.burstSize,
		PacingWindowMs:  4,
		CongestionState: "normal",
		TargetScale:     scale,
		TargetMaxFPS:    maxFPS,
	}
	c.last = dec
	return dec
}

// applyDirectHeadroomLocked prevents a healthy direct P2P desktop stream from
// remaining pinned at a low Pion GCC estimate after a relay->direct upgrade or
// a calm static screen (where GCC's 1.5*receivedRate cap traps bitrate near the
// floor). Any real loss or congestion clears the boost immediately.
func (c *remoteHostProtectionBudgetController) applyDirectHeadroomLocked(
	state string,
	isRelay bool,
	lossRatio float64,
	rttInflation float64,
	effectiveTotal int,
	now time.Time,
) int {
	if isRelay || state != "normal" || lossRatio >= 0.015 {
		c.directBoostBps = 0
		c.directCleanSince = time.Time{}
		return effectiveTotal
	}
	ceiling := min(c.maxVideoBps, remoteHostDirectRecoveryCeiling)
	if c.brokenBitrateBps > 0 {
		brokenCeiling := max(c.minVideoBps, min(c.maxVideoBps, (c.brokenBitrateBps*90)/100))
		ceiling = min(ceiling, brokenCeiling)
		if c.directBoostBps > ceiling {
			c.directBoostBps = ceiling
		}
	}
	if c.directBoostBps > 0 && effectiveTotal >= c.directBoostBps {
		c.directBoostBps = 0
	}
	base := effectiveTotal
	if c.directBoostBps > base {
		base = min(c.maxVideoBps, c.directBoostBps)
	}
	if lossRatio < 0.005 && rttInflation < 25.0 && base < ceiling {
		if c.directCleanSince.IsZero() {
			c.directCleanSince = now
		} else if now.Sub(c.directCleanSince) >= remoteHostDirectCleanRecoverDur {
			next := min(ceiling, max((base*3)/2, base+1_500_000))
			c.directBoostBps = next
			c.directCleanSince = now
			return next
		}
	} else {
		c.directCleanSince = time.Time{}
	}
	return base
}

func (c *remoteHostProtectionBudgetController) Last() StreamProtectionDecision {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.last
}

func (c *remoteHostProtectionBudgetController) LastLossRatio() float64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.samples) == 0 {
		return 0
	}
	return c.samples[len(c.samples)-1].lossRatio
}

func (c *remoteHostProtectionBudgetController) MinRTTMs() float64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.minRTTMs
}

func (c *remoteHostProtectionBudgetController) BrokenBitrateBps() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.brokenBitrateBps
}

func pearsonCorrelation(samples []budgetSample) float64 {
	n := len(samples)
	if n < 4 {
		return 0
	}
	var sumX, sumY float64
	for _, s := range samples {
		sumX += s.lossRatio
		sumY += s.rttMs
	}
	meanX := sumX / float64(n)
	meanY := sumY / float64(n)
	var num, denX, denY float64
	for _, s := range samples {
		dx := s.lossRatio - meanX
		dy := s.rttMs - meanY
		num += dx * dy
		denX += dx * dx
		denY += dy * dy
	}
	den := math.Sqrt(denX * denY)
	if den < 1e-9 {
		return 0
	}
	r := num / den
	if r > 1 {
		r = 1
	} else if r < -1 {
		r = -1
	}
	return r
}

// remoteHostAudioJitterBuffer provides lightweight PTS-ordered deduplication and
// packet-loss tracking for zero-HOL QUIC audio datagrams (kongproto.IrohDgramKindAudio).
type remoteHostAudioJitterBuffer struct {
	mu           sync.Mutex
	lastPTS      int64
	hasLast      bool
	received     uint64
	droppedStale uint64
	gapsDetected uint64
}

func NewRemoteHostAudioJitterBuffer() *remoteHostAudioJitterBuffer {
	return &remoteHostAudioJitterBuffer{}
}

// Accept validates a freshly arrived audio datagram's PTS. Stale/duplicate
// datagrams are dropped cleanly; forward PTS jumps > 55ms (~2.5 AAC frames)
// increment gapsDetected so diagnostics can track audio loss accurately.
func (b *remoteHostAudioJitterBuffer) Accept(ptsMicros int64) (ok bool, gapFrames int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.hasLast {
		if ptsMicros <= b.lastPTS {
			b.droppedStale++
			return false, 0
		}
		deltaUs := ptsMicros - b.lastPTS
		// Standard 48kHz 1024-sample AAC frame is 21,333 us.
		if deltaUs > 55_000 && deltaUs < 2_000_000 {
			gapFrames = int(deltaUs/21_333) - 1
			if gapFrames > 0 {
				b.gapsDetected += uint64(gapFrames)
			}
		}
	}
	b.lastPTS = ptsMicros
	b.hasLast = true
	b.received++
	return true, gapFrames
}

func (b *remoteHostAudioJitterBuffer) Stats() (received, droppedStale, gaps uint64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.received, b.droppedStale, b.gapsDetected
}
