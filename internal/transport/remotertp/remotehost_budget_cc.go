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
	remoteHostFECSuppressHoldDur    = 8 * time.Second
	remoteHostFECResumeHeadroom     = 4 * time.Second
	remoteHostRecoveryCleanWindow   = 15 * time.Second
	remoteHostDirectCleanRecoverDur = 4 * time.Second
	remoteHostCongestCutCooldown    = 2 * time.Second
	remoteHostDirectRecoveryCeiling = 12_000_000
	RemoteHostBurstSizeMin          = 2
	remoteHostBurstSizeDefault      = 8
	remoteHostBurstSizeMax          = 16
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
	lastCongestCutAt time.Time
	lastSampleAt     time.Time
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

// BudgetObservation supplies link and traffic context to ObserveWithContext.
type BudgetObservation struct {
	TotalBps   int
	LossRatio  float64
	RTTMs      float64
	IsRelay    bool
	Now        time.Time
	NACKs      int  // 0 when caller has no NACK packet count
	AppLimited bool // true when sender is idle/background and not saturating the link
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
	return c.ObserveWithContext(BudgetObservation{
		TotalBps:  totalBps,
		LossRatio: lossRatio,
		RTTMs:     rttMs,
		IsRelay:   isRelay,
		Now:       now,
	})
}

// ObserveWithContext updates the joint budget decision using NACK count and
// app-limited traffic context to avoid collapsing WAN streams on isolated NACKs.
func (c *remoteHostProtectionBudgetController) ObserveWithContext(obs BudgetObservation) StreamProtectionDecision {
	now := obs.Now
	if now.IsZero() {
		now = time.Now()
	}
	lossRatio := obs.LossRatio
	if lossRatio < 0 {
		lossRatio = 0
	}
	if lossRatio > 1 {
		lossRatio = 1
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if obs.TotalBps > 0 {
		c.totalBps = obs.TotalBps
	}
	r, rttInflation := c.recordSampleLocked(lossRatio, obs.RTTMs, now)
	corrRTTThresh := max(8.0, c.minRTTMs*0.15)
	severeRTTThresh := max(35.0, c.minRTTMs*0.50)
	cleanRTTThresh := max(12.0, c.minRTTMs*0.20)
	enoughNACKs := obs.NACKs == 0 || obs.NACKs >= 3 || (obs.NACKs >= 2 && lossRatio >= 0.04)

	state := "normal"
	fecShare := 0.0
	fecRows := 0

	switch {
	case enoughNACKs && ((lossRatio >= 0.015 && r >= 0.35 && rttInflation >= corrRTTThresh) ||
		(lossRatio >= 0.03 && rttInflation >= severeRTTThresh)):
		// True link congestion: multiple lost packets correlated with queue-delay
		// growth or severe RTT inflation above WAN jitter baseline.
		state = "congested"
		fecShare = 0.12
		fecRows = 1
	case lossRatio >= 0.015:
		// Wireless / random / isolated packet loss: protect frames with GF(256)
		// Cauchy FEC without crushing bitrate or recording a saturation limit.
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
	case obs.IsRelay:
		state = "normal"
		fecShare = 0.10
		fecRows = 1
	}

	fecSuppressed, pacingWindowMs := c.updateFECSuppressionAndBurstLocked(state, obs.IsRelay, rttInflation, cleanRTTThresh, now)
	if fecSuppressed {
		fecShare = 0
		fecRows = 0
	}

	prevTotal := c.last.VideoBitrateBps + c.last.FECBitrateBps
	effectiveTotal := c.totalBps
	if state == "congested" {
		if c.lastCongestCutAt.IsZero() || now.Sub(c.lastCongestCutAt) >= remoteHostCongestCutCooldown {
			effectiveTotal = int(float64(effectiveTotal) * 0.80)
			c.lastCongestCutAt = now
		} else if prevTotal > 0 && effectiveTotal > prevTotal {
			effectiveTotal = prevTotal
		}
	} else {
		c.lastCongestCutAt = time.Time{}
	}
	if effectiveTotal < c.minVideoBps {
		effectiveTotal = c.minVideoBps
	}
	if effectiveTotal > c.maxVideoBps {
		effectiveTotal = c.maxVideoBps
	}
	effectiveTotal = c.applyRecoveryCeilingLocked(state, lossRatio, rttInflation, severeRTTThresh, obs.AppLimited, effectiveTotal, now)
	effectiveTotal = c.applyDirectHeadroomLocked(state, obs.IsRelay, lossRatio, rttInflation, effectiveTotal, now)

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
		FECSuppressed:   fecSuppressed,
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

// recordSampleLocked updates minRTT baseline tracking, records a bounded
// rolling window sample, and returns (pearsonR, rttInflationMs).
func (c *remoteHostProtectionBudgetController) recordSampleLocked(
	lossRatio, rttMs float64,
	now time.Time,
) (r, rttInflation float64) {
	if rttMs > 0 {
		if c.minRTTMs == 0 || rttMs < c.minRTTMs {
			c.minRTTMs = rttMs
		} else {
			// Slow upward drift so route switches don't stick forever to an old min RTT.
			c.minRTTMs = c.minRTTMs*0.995 + rttMs*0.005
		}
	}

	shouldAppendSample := len(c.samples) < 4 || now.Sub(c.lastSampleAt) >= 80*time.Millisecond
	if !shouldAppendSample {
		prevSample := c.samples[len(c.samples)-1]
		if rttMs != prevSample.rttMs || lossRatio != prevSample.lossRatio {
			shouldAppendSample = true
		}
	}
	if shouldAppendSample {
		c.samples = append(c.samples, budgetSample{
			lossRatio: lossRatio,
			rttMs:     rttMs,
			at:        now,
		})
		c.lastSampleAt = now
		if len(c.samples) > c.maxSamples {
			c.samples = c.samples[len(c.samples)-c.maxSamples:]
		}
	}

	r = pearsonCorrelation(c.samples)
	if c.minRTTMs > 0 && rttMs > c.minRTTMs {
		rttInflation = rttMs - c.minRTTMs
	}
	return r, rttInflation
}

// updateFECSuppressionAndBurstLocked manages sustained-congestion FEC
// suppression hysteresis and AIMD burst sizing + pacing window selection.
func (c *remoteHostProtectionBudgetController) updateFECSuppressionAndBurstLocked(
	state string,
	isRelay bool,
	rttInflation float64,
	cleanRTTThresh float64,
	now time.Time,
) (fecSuppressed bool, pacingWindowMs int) {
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
			if state == "normal" && rttInflation < cleanRTTThresh {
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

	if c.burstSize < RemoteHostBurstSizeMin {
		c.burstSize = remoteHostBurstSizeDefault
	}
	pacingWindowMs = 4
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
		if rttInflation < cleanRTTThresh && c.burstSize < remoteHostBurstSizeMax {
			c.burstSize++
		}
		if isRelay {
			pacingWindowMs = 6
		}
	}
	return c.fecSuppressed, pacingWindowMs
}

// applyRecoveryCeilingLocked records the breaking rate when entering
// congestion (unless app-limited) and holds post-congestion recovery at 90% of
// brokenBitrateBps, stepping upward once per 15s WAN-tolerant clean window.
func (c *remoteHostProtectionBudgetController) applyRecoveryCeilingLocked(
	state string,
	lossRatio float64,
	rttInflation float64,
	severeRTTThresh float64,
	appLimited bool,
	effectiveTotal int,
	now time.Time,
) int {
	if state == "congested" {
		c.normalSince = time.Time{}
		if !appLimited && (c.last.CongestionState != "congested" || c.brokenBitrateBps == 0) {
			c.brokenBitrateBps = effectiveTotal
		}
		return effectiveTotal
	}
	if c.brokenBitrateBps <= 0 {
		c.normalSince = time.Time{}
		return effectiveTotal
	}
	recoveryRTTThresh := max(30.0, c.minRTTMs*0.50)
	if state == "normal" && lossRatio < 0.015 && rttInflation < recoveryRTTThresh {
		if c.normalSince.IsZero() {
			c.normalSince = now
		}
	} else if lossRatio >= 0.015 || rttInflation >= severeRTTThresh {
		c.normalSince = time.Time{}
	}
	ceiling := max(c.minVideoBps, min(c.maxVideoBps, (c.brokenBitrateBps*90)/100))
	if !c.normalSince.IsZero() && now.Sub(c.normalSince) >= remoteHostRecoveryCleanWindow {
		c.brokenBitrateBps += max(c.brokenBitrateBps/2, 1_000_000)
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
	c.lastCongestCutAt = time.Time{}
	c.lastSampleAt = time.Time{}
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
// floor). Only true congestion clears directBoostBps; flat-RTT random loss
// pauses probing cleanly without collapsing quality back to GCC's floor.
func (c *remoteHostProtectionBudgetController) applyDirectHeadroomLocked(
	state string,
	isRelay bool,
	lossRatio float64,
	rttInflation float64,
	effectiveTotal int,
	now time.Time,
) int {
	if isRelay || state == "congested" {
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
	if state != "normal" || lossRatio >= 0.015 {
		c.directCleanSince = time.Time{}
		return base
	}
	cleanCeilingRTT := max(30.0, c.minRTTMs*0.45)
	if lossRatio < 0.005 && rttInflation < cleanCeilingRTT && base < ceiling {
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

func isRemoteHostAppLimited(sentPackets, framesSent int, sentBytes int64, elapsedSec float64, prevTotal int) bool {
	if sentPackets < 20 || elapsedSec < 0.4 {
		return true
	}
	if float64(framesSent)/elapsedSec < 12.0 {
		return true
	}
	if prevTotal > 0 {
		actualSendBps := float64(sentBytes) * 8.0 / elapsedSec
		if actualSendBps < float64(prevTotal)*0.50 {
			return true
		}
	}
	return false
}

func (b *remoteHostAudioJitterBuffer) Stats() (received, droppedStale, gaps uint64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.received, b.droppedStale, b.gapsDetected
}
