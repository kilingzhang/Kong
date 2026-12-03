//go:build !ios && !android

package remotertp

import (
	"github.com/pion/interceptor"
	"github.com/pion/interceptor/pkg/cc"
	"github.com/pion/rtcp"
	"kong/internal/kongproto"
	"sync/atomic"
	"testing"
	"time"
)

func TestRemoteHostBudgetCongestedFloorStepsTo5FPS(t *testing.T) {
	c := NewRemoteHostProtectionBudgetController(2_500_000, RemoteHostRelayBitrateMinBps, 12_000_000)
	t0 := time.Unix(1_700_000_000, 0)

	// Seed baseline samples so Pearson r + RTT inflation classify congestion cleanly.
	for i := 0; i < 4; i++ {
		c.Observe(2_500_000, 0.0, 20.0, true, t0.Add(time.Duration(i)*100*time.Millisecond))
	}

	// Drive into congestion at minVideoBps and verify 3s step-down: 20 -> 12 -> 8 -> 5.
	congestStart := t0.Add(time.Second)
	wantFPS := []struct {
		offset time.Duration
		fps    int
	}{
		{0 * time.Second, 20},
		{2500 * time.Millisecond, 20},
		{3 * time.Second, 12},
		{6 * time.Second, 8},
		{9 * time.Second, 5},
		{15 * time.Second, 5},
	}
	for i, step := range wantFPS {
		dec := c.Observe(RemoteHostRelayBitrateMinBps, 0.05+0.01*float64(i), 50.0+float64(i)*8.0, true, congestStart.Add(step.offset))
		if dec.CongestionState != "congested" {
			t.Fatalf("step %d (%v): expected congested state, got %q", i, step.offset, dec.CongestionState)
		}
		if dec.TargetMaxFPS != step.fps {
			t.Fatalf("step %d (%v): TargetMaxFPS = %d, want %d", i, step.offset, dec.TargetMaxFPS, step.fps)
		}
	}

	// Leaving congested floor resets the hold timer.
	dec := c.Observe(2_000_000, 0.0, 20.0, true, congestStart.Add(16*time.Second))
	if dec.CongestionState != "normal" || dec.TargetMaxFPS < 20 {
		t.Fatalf("expected recovery out of 5fps floor, got %+v", dec)
	}
}

func TestRemoteHostBudgetBrokenBitrate90CeilingAnd60sProbe(t *testing.T) {
	c := NewRemoteHostProtectionBudgetController(2_500_000, RemoteHostRelayBitrateMinBps, 12_000_000)
	t0 := time.Unix(1_700_000_100, 0)

	// Baseline normal link around 20ms RTT.
	for i := 0; i < 4; i++ {
		c.Observe(2_500_000, 0.0, 20.0, false, t0.Add(time.Duration(i)*time.Second))
	}

	// Hit congestion at 2_000_000 bps -> records brokenBitrateBps (= 1_600_000 after 0.80 backoff).
	cAt := t0.Add(5 * time.Second)
	cong := c.Observe(2_000_000, 0.08, 60.0, false, cAt)
	if cong.CongestionState != "congested" {
		t.Fatalf("expected congested state, got %+v", cong)
	}

	// Subsequent drop inside same congestion episode must NOT erase the breaking threshold.
	c.Observe(700_000, 0.12, 85.0, false, cAt.Add(time.Second))

	// Recover to normal with GCC demanding 3_000_000 bps: capped at 90% of broken rate (< 1_500_000).
	recAt := cAt.Add(2 * time.Second)
	for _, offset := range []time.Duration{0, 20 * time.Second, 59 * time.Second} {
		dec := c.Observe(3_000_000, 0.0, 21.0, false, recAt.Add(offset))
		if dec.CongestionState != "normal" {
			t.Fatalf("at +%v expected normal, got %s", offset, dec.CongestionState)
		}
		if dec.VideoBitrateBps > 1_440_000 {
			t.Fatalf("at +%v bitrate %d exceeded 90%% ceiling 1_440_000", offset, dec.VideoBitrateBps)
		}
	}

	// Clean 60s window permits one conservative upward probe instead of leaping straight to 3_000_000.
	probed := c.Observe(3_000_000, 0.0, 21.0, false, recAt.Add(60*time.Second))
	if probed.VideoBitrateBps <= 1_440_000 || probed.VideoBitrateBps >= 3_000_000 {
		t.Fatalf("expected bounded 60s upward probe between 1_440_000 and 3_000_000, got %d", probed.VideoBitrateBps)
	}
	// Immediately afterward (<60s), holds at the new probed ceiling.
	held := c.Observe(3_000_000, 0.0, 21.0, false, recAt.Add(90*time.Second))
	if held.VideoBitrateBps != probed.VideoBitrateBps {
		t.Fatalf("expected probed ceiling %d held before next 60s window, got %d", probed.VideoBitrateBps, held.VideoBitrateBps)
	}
}

func TestRemoteHostRTPSenderOnAdaptAndTelemetrySnapshot(t *testing.T) {
	srvConn, cliConn := newPipeDgramPair(nil)
	defer srvConn.Close()
	defer cliConn.Close()

	srvHub := newTestDgramHub(srvConn)
	defer srvHub.Close()

	var adaptCalls atomic.Int32
	var lastAdapt atomic.Value
	// Intentionally pass OnAdapt WITHOUT OnBitrate to confirm GCC registration
	// works solely with OnAdapt.
	sender, err := NewRemoteHostRTPSender(RemoteHostRTPSenderConfig{
		SessionID:  "s-telemetry",
		Codec:      kongproto.RemoteHostCodecH264,
		Hub:        srvHub,
		SessionTag: 0x33445566,
		SSRC:       0x11223344,
		IsRelay:    true,
		OnAdapt: func(dec StreamProtectionDecision) {
			adaptCalls.Add(1)
			lastAdapt.Store(dec)
		},
	})
	if err != nil {
		t.Fatalf("NewRemoteHostRTPSender: %v", err)
	}
	defer sender.Close()

	sender.applyGCCBitrate(2_500_000)
	if adaptCalls.Load() == 0 {
		t.Fatal("expected OnAdapt callback to fire when OnBitrate is nil")
	}

	err = sender.SendFrame(kongproto.RemoteHostFrame{
		Codec:     kongproto.RemoteHostCodecH264,
		Keyframe:  true,
		PTSMicros: 33_333,
		Data:      makeH264IDRFrame(1400),
		Timing: kongproto.RemoteHostPipelineTiming{
			CaptureDelayUs: 1850,
			EncodeDelayUs:  4100,
		},
	})
	if err != nil {
		t.Fatalf("SendFrame: %v", err)
	}

	snap := sender.TelemetrySnapshot(StreamProtectionDecision{})
	if snap.CaptureDelayUs != 1850 || snap.EncodeDelayUs != 4100 {
		t.Fatalf("unexpected pipeline delays in telemetry snapshot: %+v", snap)
	}
	if snap.TargetBitrateBps <= 0 || snap.TargetFPS <= 0 || snap.TargetScale <= 0 {
		t.Fatalf("expected valid target limits in snapshot, got %+v", snap)
	}
	if snap.FECOverheadPct <= 0 {
		t.Fatalf("expected non-zero relay FEC overhead pct, got %+v", snap)
	}
	if snap.CongestionState != "normal" {
		t.Fatalf("CongestionState = %q, want normal", snap.CongestionState)
	}
}

func TestRemoteHostBudgetPathUpgradeAndCalmDesktopRecovery(t *testing.T) {
	c := NewRemoteHostProtectionBudgetController(2_500_000, RemoteHostRelayBitrateMinBps, RemoteHostBitrateMaxBps)
	t0 := time.Unix(1_700_000_200, 0)

	// Drive congestion on relay so brokenBitrateBps is set and video bitrate drops.
	for i := 0; i < 4; i++ {
		c.Observe(2_500_000, 0.0, 200.0, true, t0.Add(time.Duration(i)*time.Second))
	}
	cong := c.Observe(1_200_000, 0.10, 320.0, true, t0.Add(5*time.Second))
	if cong.CongestionState != "congested" {
		t.Fatalf("expected congested relay state, got %+v", cong)
	}

	// Upgrading relay -> direct clears relay congestion memory and restores direct headroom.
	tUp := t0.Add(6 * time.Second)
	up := c.ResetForPathUpgrade(8_000_000, 72.0, tUp)
	if up.VideoBitrateBps != 8_000_000 || up.CongestionState != "normal" || up.FECParityRows != 0 {
		t.Fatalf("unexpected upgrade decision: %+v", up)
	}

	// Stale low GCC estimate right after upgrade keeps direct headroom while link is clean.
	clean := c.Observe(600_000, 0.0, 72.0, false, tUp.Add(time.Second))
	if clean.VideoBitrateBps != 8_000_000 {
		t.Fatalf("expected direct boost 8_000_000 to hold on clean direct link, got %d", clean.VideoBitrateBps)
	}

	// Real packet loss on direct immediately clears direct boost and backs off.
	loss := c.Observe(600_000, 0.06, 120.0, false, tUp.Add(2*time.Second))
	if loss.VideoBitrateBps >= 8_000_000 {
		t.Fatalf("expected direct boost cleared on real loss, got %+v", loss)
	}

	// Calm desktop recovery: zero loss + flat RTT steps out of 600 kbps GCC trap every 6s.
	c2 := NewRemoteHostProtectionBudgetController(12_000_000, RemoteHostRelayBitrateMinBps, RemoteHostBitrateMaxBps)
	d0 := c2.Observe(600_000, 0.0, 72.0, false, t0)
	if d0.VideoBitrateBps != 600_000 {
		t.Fatalf("t0 bitrate = %d, want 600_000", d0.VideoBitrateBps)
	}
	d3 := c2.Observe(600_000, 0.0, 72.0, false, t0.Add(3*time.Second))
	if d3.VideoBitrateBps != 600_000 {
		t.Fatalf("t+3s bitrate = %d, want 600_000", d3.VideoBitrateBps)
	}
	d6 := c2.Observe(600_000, 0.0, 72.0, false, t0.Add(6*time.Second))
	if d6.VideoBitrateBps != 2_100_000 {
		t.Fatalf("t+6s bitrate = %d, want 2_100_000", d6.VideoBitrateBps)
	}
	d12 := c2.Observe(600_000, 0.0, 72.0, false, t0.Add(12*time.Second))
	if d12.VideoBitrateBps != 3_600_000 {
		t.Fatalf("t+12s bitrate = %d, want 3_600_000", d12.VideoBitrateBps)
	}
}

func TestComputeRemoteHostRTPMTUDynamicScaling(t *testing.T) {
	cases := []struct {
		maxPayload int
		wantMTU    uint16
	}{
		{200, 256},
		{1160, 1130},
		{1380, 1350},
		{1410, 1380},
		{1450, 1380},
	}
	for _, tc := range cases {
		gotMTU, gotMax := computeRemoteHostRTPMTU(tc.maxPayload)
		if gotMTU != tc.wantMTU || gotMax != tc.maxPayload {
			t.Fatalf("computeRemoteHostRTPMTU(%d) = (%d, %d), want (%d, %d)",
				tc.maxPayload, gotMTU, gotMax, tc.wantMTU, tc.maxPayload)
		}
	}
}

func TestRemoteHostGuardAppLimitedBitrate(t *testing.T) {
	budget := NewRemoteHostProtectionBudgetController(12_000_000, RemoteHostRelayBitrateMinBps, RemoteHostBitrateMaxBps)
	t0 := time.Unix(1_700_000_300, 0)
	prev := budget.Observe(12_000_000, 0, 1.0, false, t0)

	// App-limited clean HEVC stream: 30fps using only ~1.6 Mbps (400 KB in 2s)
	// must NOT let GCC ALR collapse bitrate down to 600 kbps.
	guarded := guardAppLimitedBitrate(alrGuardInput{
		totalBps: 600_000, prevDec: prev, budget: budget,
		sentPackets: 320, framesSent: 60, nacks: 0, sentBytes: 400_000,
		elapsedSec: 2.0, lossRatio: 0.0, rttMs: 1.0,
	})
	if guarded != prev.VideoBitrateBps {
		t.Fatalf("expected ALR-guarded bitrate %d on clean 1.6 Mbps / 30fps stream, got %d", prev.VideoBitrateBps, guarded)
	}

	// Transient 45ms RTT glitch (< 3s, sustainedQueue=false) must stay guarded.
	transientRTT := guardAppLimitedBitrate(alrGuardInput{
		totalBps: 600_000, prevDec: prev, budget: budget,
		sentPackets: 320, framesSent: 60, nacks: 0, sentBytes: 400_000,
		elapsedSec: 2.0, lossRatio: 0.0, rttMs: 45.0,
	})
	if transientRTT != prev.VideoBitrateBps {
		t.Fatalf("expected transient RTT glitch to preserve %d, got %d", prev.VideoBitrateBps, transientRTT)
	}

	// Sustained queue growth (sustainedQueue=true) with canStepDown=true steps down smoothly by 25% (not to 600k).
	stepDown := guardAppLimitedBitrate(alrGuardInput{
		totalBps: 600_000, prevDec: prev, budget: budget,
		sustainedQueue: true, canStepDown: true,
		sentPackets: 320, framesSent: 60, nacks: 0, sentBytes: 400_000,
		elapsedSec: 2.0, lossRatio: 0.0, rttMs: 45.0,
	})
	if stepDown != 9_000_000 {
		t.Fatalf("expected sustained queue with canStepDown to step down 25%% to 9_000_000, got %d", stepDown)
	}

	// Inside the 500ms step-down cooldown (canStepDown=false), sustained queue holds prevTotal.
	heldCooldown := guardAppLimitedBitrate(alrGuardInput{
		totalBps: 600_000, prevDec: prev, budget: budget,
		sustainedQueue: true, canStepDown: false,
		sentPackets: 320, framesSent: 60, nacks: 0, sentBytes: 400_000,
		elapsedSec: 2.0, lossRatio: 0.0, rttMs: 45.0,
	})
	if heldCooldown != prev.VideoBitrateBps {
		t.Fatalf("expected canStepDown=false cooldown to hold %d, got %d", prev.VideoBitrateBps, heldCooldown)
	}

	// Correlated congestion (loss >= 1.5% + RTT inflation >= 10ms) must bypass ALR guard.
	corrCong := guardAppLimitedBitrate(alrGuardInput{
		totalBps: 2_000_000, prevDec: prev, budget: budget,
		sentPackets: 320, framesSent: 60, nacks: 6, sentBytes: 400_000,
		elapsedSec: 2.0, lossRatio: 0.02, rttMs: 13.0,
	})
	if corrCong != 2_000_000 {
		t.Fatalf("expected correlated loss+RTT inflation to allow backoff to 2_000_000, got %d", corrCong)
	}

	// Flat-RTT random packet loss (6%, nacks=4, flat RTT=1ms) is handled by Cauchy FEC
	// without allowing GCC ALR decay to crush video bitrate.
	flatRandomLoss := guardAppLimitedBitrate(alrGuardInput{
		totalBps: 600_000, prevDec: prev, budget: budget,
		sentPackets: 320, framesSent: 60, nacks: 4, sentBytes: 400_000,
		elapsedSec: 2.0, lossRatio: 0.06, rttMs: 1.0,
	})
	prevTotal := prev.VideoBitrateBps + prev.FECBitrateBps
	if flatRandomLoss != prevTotal {
		t.Fatalf("expected flat-RTT random loss (6%%) to preserve %d, got %d", prevTotal, flatRandomLoss)
	}

	// Single isolated NACK in a tiny 10-packet window (1/10 = 10%, nacks < 6) must stay guarded.
	singleNackGuarded := guardAppLimitedBitrate(alrGuardInput{
		totalBps: 600_000, prevDec: prev, budget: budget,
		sentPackets: 10, framesSent: 5, nacks: 1, sentBytes: 12_000,
		elapsedSec: 0.5, lossRatio: 0.10, rttMs: 1.0,
	})
	if singleNackGuarded != prevTotal {
		t.Fatalf("expected single NACK in small window to preserve %d, got %d", prevTotal, singleNackGuarded)
	}

	// Random-loss FEC split preserves total budget (VideoBitrateBps + FECBitrateBps).
	fecPrev := budget.Observe(12_000_000, 0.02, 1.0, false, t0.Add(time.Second))
	if fecPrev.FECBitrateBps <= 0 {
		t.Fatalf("expected FEC allocation on 2%% random loss, got %+v", fecPrev)
	}
	fecGuarded := guardAppLimitedBitrate(alrGuardInput{
		totalBps: 600_000, prevDec: fecPrev, budget: budget,
		sentPackets: 320, framesSent: 60, nacks: 2, sentBytes: 400_000,
		elapsedSec: 2.0, lossRatio: 0.02, rttMs: 1.0,
	})
	if fecGuarded != fecPrev.VideoBitrateBps+fecPrev.FECBitrateBps {
		t.Fatalf("expected FEC-split previous total (%d) preserved, got %d", fecPrev.VideoBitrateBps+fecPrev.FECBitrateBps, fecGuarded)
	}

	// Severe multi-packet loss (>= 12% and nacks >= 6) must bypass ALR guard and allow backoff.
	lossy := guardAppLimitedBitrate(alrGuardInput{
		totalBps: 2_000_000, prevDec: prev, budget: budget,
		sentPackets: 120, framesSent: 60, nacks: 20, sentBytes: 400_000,
		elapsedSec: 2.0, lossRatio: 0.15, rttMs: 1.0,
	})
	if lossy != 2_000_000 {
		t.Fatalf("expected severe NACK loss (>=12%%) to allow backoff to 2_000_000, got %d", lossy)
	}

	// Clean direct high-rate delivery (10 Mbps over 2s, zero loss) with transient 20ms RTT:
	// never let unpaced Pion GCC drop below the actually-delivered bitrate (floors at 10 Mbps).
	highRateFloor := guardAppLimitedBitrate(alrGuardInput{
		totalBps: 600_000, prevDec: prev, budget: budget,
		sentPackets: 2000, framesSent: 120, nacks: 0, sentBytes: 2_500_000,
		elapsedSec: 2.0, lossRatio: 0.0, rttMs: 20.0,
	})
	if highRateFloor != 10_000_000 {
		t.Fatalf("expected clean 10 Mbps direct delivery to floor ALR-decayed GCC at 10_000_000, got %d", highRateFloor)
	}

	// Saturated relay delivery (isRelay=true) allows GCC backoff cleanly.
	saturatedBackoff := guardAppLimitedBitrate(alrGuardInput{
		totalBps: 6_000_000, prevDec: prev, budget: budget, isRelay: true,
		sentPackets: 2000, framesSent: 120, nacks: 0, sentBytes: 2_500_000,
		elapsedSec: 2.0, lossRatio: 0.0, rttMs: 20.0,
	})
	if saturatedBackoff != 6_000_000 {
		t.Fatalf("expected saturated relay byte rate to back off to 6_000_000, got %d", saturatedBackoff)
	}
}

func TestRemoteHostRTPSenderSustainedRTTTracking(t *testing.T) {
	budget := NewRemoteHostProtectionBudgetController(12_000_000, RemoteHostRelayBitrateMinBps, RemoteHostBitrateMaxBps)
	t0 := time.Unix(1_700_000_400, 0)
	budget.Observe(12_000_000, 0, 1.0, false, t0)

	sender := &RemoteHostRTPSender{}
	if sustained, canDrop := sender.updateQueueTiming(budget, 41.0, t0); sustained || !canDrop {
		t.Fatalf("t=0s at +40ms: got sustained=%v canDrop=%v, want false/true", sustained, canDrop)
	}
	if sustained, _ := sender.updateQueueTiming(budget, 41.0, t0.Add(2500*time.Millisecond)); sustained {
		t.Fatalf("t=2.5s at +40ms (< 3s): expected sustained=false")
	}
	if sustained, _ := sender.updateQueueTiming(budget, 41.0, t0.Add(3*time.Second)); !sustained {
		t.Fatalf("t=3.0s at +40ms (>= 3s): expected sustained=true")
	}
	sender.noteGuardDrop(t0.Add(3 * time.Second))
	if _, canDrop := sender.updateQueueTiming(budget, 41.0, t0.Add(3200*time.Millisecond)); canDrop {
		t.Fatalf("t=3.2s (< 500ms after drop): expected canDrop=false")
	}
	if sustained, canDrop := sender.updateQueueTiming(budget, 10.0, t0.Add(4*time.Second)); sustained || !canDrop || !sender.highRTTSince.IsZero() {
		t.Fatalf("after recovery (< +20ms): got sustained=%v canDrop=%v highRTTSince=%v", sustained, canDrop, sender.highRTTSince)
	}
}

type stubALRBWE struct{ bps int }

func (s *stubALRBWE) AddStream(_ *interceptor.StreamInfo, w interceptor.RTPWriter) interceptor.RTPWriter {
	return w
}
func (s *stubALRBWE) WriteRTCP(_ []rtcp.Packet, _ interceptor.Attributes) error { return nil }
func (s *stubALRBWE) GetTargetBitrate() int                                     { return s.bps }
func (s *stubALRBWE) OnTargetBitrateChange(func(int))                           {}
func (s *stubALRBWE) GetStats() map[string]any                                  { return nil }
func (s *stubALRBWE) Close() error                                              { return nil }

func TestRemoteHostRTPSenderRecordNACKLossGuardsALR(t *testing.T) {
	var _ cc.BandwidthEstimator = (*stubALRBWE)(nil)
	budget := NewRemoteHostProtectionBudgetController(12_000_000, RemoteHostRelayBitrateMinBps, RemoteHostBitrateMaxBps)
	t0 := time.Now().Add(-10 * time.Second)
	budget.Observe(12_000_000, 0, 1.0, false, t0)

	var lastAdapt StreamProtectionDecision
	sender := &RemoteHostRTPSender{
		budget:             budget,
		estimator:          &stubALRBWE{bps: 600_000},
		sentInWindow:       100,
		sentBytesInWindow:  300_000, // 2.4 Mbps (< 75% of 12 Mbps)
		framesSentInWindow: 60,
		gccWindowStart:     time.Now().Add(-time.Second),
		onAdapt: func(dec StreamProtectionDecision) {
			lastAdapt = dec
		},
	}

	// Single isolated NACK must not collapse stream from 12 Mbps down to GCC's ALR 600 kbps.
	sender.recordNACKLoss(&rtcp.TransportLayerNack{
		MediaSSRC: 4321,
		Nacks:     []rtcp.NackPair{{PacketID: 1}},
	})
	if lastAdapt.VideoBitrateBps < 10_000_000 {
		t.Fatalf("expected recordNACKLoss under isolated NACK + ALR to stay >= 10 Mbps, got %+v", lastAdapt)
	}
}

func TestRemoteHostBrokenBitrateDoesNotTrapStaticStream(t *testing.T) {
	budget := NewRemoteHostProtectionBudgetController(12_000_000, RemoteHostRelayBitrateMinBps, RemoteHostBitrateMaxBps)
	t0 := time.Unix(1_700_000_500, 0)
	for i := 0; i < 4; i++ {
		budget.Observe(12_000_000, 0.0, 2.0, false, t0.Add(time.Duration(i)*time.Second))
	}

	// One congestion event at 10 Mbps sets brokenBitrateBps = 8_000_000 (90% ceiling = 7_200_000).
	cong := budget.Observe(10_000_000, 0.08, 40.0, false, t0.Add(5*time.Second))
	if cong.CongestionState != "congested" || budget.BrokenBitrateBps() != 8_000_000 {
		t.Fatalf("unexpected congestion state=%+v broken=%d", cong, budget.BrokenBitrateBps())
	}

	// Return to calm direct link: guardAppLimitedBitrate must NOT abandon protection
	// just because brokenBitrateBps != 0, and applyGCCBitrate with zero NACKs in a
	// tiny window must ignore stale LastLossRatio().
	normalAt := t0.Add(7 * time.Second)
	prev := budget.Observe(8_000_000, 0.0, 2.0, false, normalAt)
	if prev.VideoBitrateBps != 7_200_000 {
		t.Fatalf("expected 90%% ceiling 7_200_000, got %+v", prev)
	}
	guarded := guardAppLimitedBitrate(alrGuardInput{
		totalBps:    600_000,
		prevDec:     prev,
		budget:      budget,
		sentPackets: 4,
		framesSent:  2,
		nacks:       0,
		sentBytes:   12_000,
		elapsedSec:  1.0,
		lossRatio:   0.0,
		rttMs:       2.0,
	})
	if guarded != 7_200_000 {
		t.Fatalf("expected calm static stream to stay guarded at 7_200_000 while brokenBitrateBps>0, got %d", guarded)
	}

	// Direct headroom recovery still recovers out of 600 kbps up to the 90% ceiling
	// (never above 7_200_000 until 60s clean windows relax brokenBitrateBps).
	c2 := NewRemoteHostProtectionBudgetController(12_000_000, RemoteHostRelayBitrateMinBps, RemoteHostBitrateMaxBps)
	for i := 0; i < 4; i++ {
		c2.Observe(12_000_000, 0.0, 2.0, false, t0.Add(time.Duration(i)*time.Second))
	}
	c2.Observe(10_000_000, 0.08, 40.0, false, t0.Add(5*time.Second))
	recBase := t0.Add(7 * time.Second)
	c2.Observe(600_000, 0.0, 2.0, false, recBase)
	step6 := c2.Observe(600_000, 0.0, 2.0, false, recBase.Add(6*time.Second))
	if step6.VideoBitrateBps != 2_100_000 {
		t.Fatalf("expected direct headroom recovery +6s = 2_100_000 under brokenCeiling, got %d", step6.VideoBitrateBps)
	}
	for k := 1; k <= 5; k++ {
		dec := c2.Observe(600_000, 0.0, 2.0, false, recBase.Add(time.Duration(6*(k+1))*time.Second))
		if dec.VideoBitrateBps > 7_200_000 {
			t.Fatalf("direct headroom step %d exceeded 90%% ceiling 7_200_000: got %d", k, dec.VideoBitrateBps)
		}
	}

	// Even when effectiveTotal stays below ceiling on a calm static screen, clean
	// 60s windows step brokenBitrateBps up and clear it.
	staticAt := recBase.Add(70 * time.Second)
	c2.Observe(3_000_000, 0.0, 2.0, false, staticAt)
	if got := c2.BrokenBitrateBps(); got <= 8_000_000 {
		t.Fatalf("expected clean 60s static window to raise brokenBitrateBps above 8_000_000, got %d", got)
	}

	// Stale loss in budget paired with zero current NACKs in a tiny window must stay guarded.
	var lastAdapt StreamProtectionDecision
	sender := &RemoteHostRTPSender{
		budget:             budget,
		estimator:          &stubALRBWE{bps: 600_000},
		sentInWindow:       2,
		sentBytesInWindow:  8_000,
		framesSentInWindow: 1,
		nackInWindow:       0,
		gccWindowStart:     time.Now().Add(-time.Second),
		onAdapt: func(dec StreamProtectionDecision) {
			lastAdapt = dec
		},
	}
	budget.Observe(7_200_000, 0.25, 2.0, false, normalAt.Add(time.Second))
	sender.applyGCCBitrate(600_000)
	if lastAdapt.VideoBitrateBps < 7_000_000 {
		t.Fatalf("expected applyGCCBitrate with 0 current NACKs to ignore stale loss and hold >= 7 Mbps, got %+v", lastAdapt)
	}
}
