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

func TestRemoteHostBudgetBrokenBitrate90CeilingAndCleanProbe(t *testing.T) {
	c := NewRemoteHostProtectionBudgetController(2_500_000, RemoteHostRelayBitrateMinBps, 12_000_000)
	t0 := time.Unix(1_700_000_100, 0)

	// Baseline normal link around 80ms WAN RTT.
	for i := 0; i < 4; i++ {
		c.Observe(2_500_000, 0.0, 80.0, false, t0.Add(time.Duration(i)*time.Second))
	}

	// Hit congestion at 2_000_000 bps -> records brokenBitrateBps (= 1_600_000 after 0.80 backoff).
	cAt := t0.Add(5 * time.Second)
	cong := c.Observe(2_000_000, 0.08, 125.0, false, cAt)
	if cong.CongestionState != "congested" {
		t.Fatalf("expected congested state, got %+v", cong)
	}

	// Subsequent drop inside same congestion episode must NOT erase the breaking threshold.
	c.Observe(700_000, 0.12, 150.0, false, cAt.Add(time.Second))

	// Recover to normal with natural +-14ms WAN jitter (< 16ms = 20% of 80ms) and GCC demanding 3_000_000 bps:
	// held at 90% of broken rate (< 1_500_000) across the 15s recovery window without jitter resetting timer.
	recAt := cAt.Add(2 * time.Second)
	for _, offset := range []time.Duration{0, 5 * time.Second, 14 * time.Second} {
		dec := c.Observe(3_000_000, 0.0, 94.0, false, recAt.Add(offset))
		if dec.CongestionState != "normal" {
			t.Fatalf("at +%v expected normal, got %s", offset, dec.CongestionState)
		}
		if dec.VideoBitrateBps > 1_440_000 {
			t.Fatalf("at +%v bitrate %d exceeded 90%% ceiling 1_440_000", offset, dec.VideoBitrateBps)
		}
	}

	// Clean 15s WAN window permits one conservative upward probe even with +-14ms jitter.
	probed := c.Observe(3_000_000, 0.0, 94.0, false, recAt.Add(15*time.Second))
	if probed.VideoBitrateBps <= 1_440_000 || probed.VideoBitrateBps >= 3_000_000 {
		t.Fatalf("expected bounded 15s upward probe between 1_440_000 and 3_000_000, got %d", probed.VideoBitrateBps)
	}
	// Immediately afterward (<15s), holds at the new probed ceiling.
	held := c.Observe(3_000_000, 0.0, 82.0, false, recAt.Add(22*time.Second))
	if held.VideoBitrateBps != probed.VideoBitrateBps {
		t.Fatalf("expected probed ceiling %d held before next 15s window, got %d", probed.VideoBitrateBps, held.VideoBitrateBps)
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

	// Flat-RTT random packet loss (2% loss at flat 72ms RTT): pauses upward probe and splits
	// FEC without clearing directBoostBps down to 600 kbps.
	rnd := c.Observe(600_000, 0.02, 72.0, false, tUp.Add(1500*time.Millisecond))
	if rnd.CongestionState != "random_loss" || rnd.VideoBitrateBps+rnd.FECBitrateBps != 8_000_000 {
		t.Fatalf("expected flat-RTT random_loss to preserve 8_000_000 total budget, got %+v", rnd)
	}

	// Real congestion (correlated loss + RTT jump) clears direct boost and backs off.
	loss := c.Observe(600_000, 0.06, 120.0, false, tUp.Add(2*time.Second))
	if loss.VideoBitrateBps >= 8_000_000 {
		t.Fatalf("expected direct boost cleared on real congestion, got %+v", loss)
	}

	// Calm desktop recovery: zero loss + flat RTT steps out of 600 kbps GCC trap every 4s.
	c2 := NewRemoteHostProtectionBudgetController(12_000_000, RemoteHostRelayBitrateMinBps, RemoteHostBitrateMaxBps)
	d0 := c2.Observe(600_000, 0.0, 72.0, false, t0)
	if d0.VideoBitrateBps != 600_000 {
		t.Fatalf("t0 bitrate = %d, want 600_000", d0.VideoBitrateBps)
	}
	d2 := c2.Observe(600_000, 0.0, 72.0, false, t0.Add(2*time.Second))
	if d2.VideoBitrateBps != 600_000 {
		t.Fatalf("t+2s bitrate = %d, want 600_000", d2.VideoBitrateBps)
	}
	d4 := c2.Observe(600_000, 0.0, 72.0, false, t0.Add(4*time.Second))
	if d4.VideoBitrateBps != 2_100_000 {
		t.Fatalf("t+4s bitrate = %d, want 2_100_000", d4.VideoBitrateBps)
	}
	d8 := c2.Observe(600_000, 0.0, 72.0, false, t0.Add(8*time.Second))
	if d8.VideoBitrateBps != 3_600_000 {
		t.Fatalf("t+8s bitrate = %d, want 3_600_000", d8.VideoBitrateBps)
	}
}

func TestRemoteHostInitialBitrateFollowsPathRTT(t *testing.T) {
	cases := []struct {
		rttMs   int64
		isRelay bool
		want    int
	}{
		{rttMs: 0, want: remoteHostBitrateInitialBps},
		{rttMs: 29, want: remoteHostBitrateInitialBps},
		{rttMs: 30, want: 6_000_000},
		{rttMs: 59, want: 6_000_000},
		{rttMs: 60, want: 2_000_000},
		{rttMs: 87, want: 2_000_000},
		{rttMs: 119, want: 2_000_000},
		{rttMs: 120, want: 1_000_000},
		{rttMs: 87, isRelay: true, want: remoteHostRelayBitrateInitialBps},
	}
	for _, tc := range cases {
		if got := RemoteHostInitialBitrateForPath(tc.rttMs, tc.isRelay); got != tc.want {
			t.Fatalf("RemoteHostInitialBitrateForPath(rtt=%d relay=%v) = %d, want %d", tc.rttMs, tc.isRelay, got, tc.want)
		}
	}
}

type pathInfoDgramHub struct {
	testDgramHub *testDgramHub
	rttMs        int64
	pathKind     string
}

func (h *pathInfoDgramHub) Register(tag uint32, fn func(kind byte, payload []byte)) func() {
	return h.testDgramHub.Register(tag, fn)
}

func (h *pathInfoDgramHub) Send(tag uint32, kind byte, payload []byte) error {
	return h.testDgramHub.Send(tag, kind, payload)
}

func (h *pathInfoDgramHub) MaxPayloadSize() int {
	return h.testDgramHub.MaxPayloadSize()
}

func (h *pathInfoDgramHub) Close() {
	h.testDgramHub.Close()
}

func (h *pathInfoDgramHub) DatagramPathInfo() (int64, string, bool) {
	return h.rttMs, h.pathKind, true
}

func TestRemoteHostRTPSenderSeedsBudgetFromPathRTT(t *testing.T) {
	cases := []struct {
		name     string
		rttMs    int64
		pathKind string
		isRelay  bool
		wantBps  int
		wantFPS  int
	}{
		{name: "wan_direct", rttMs: 87, pathKind: "direct", wantBps: 2_000_000, wantFPS: 45},
		{name: "relay", rttMs: 87, pathKind: "relay", isRelay: true, wantBps: remoteHostRelayBitrateInitialBps, wantFPS: 60},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srvConn, cliConn := newPipeDgramPair(nil)
			defer srvConn.Close()
			defer cliConn.Close()
			hub := &pathInfoDgramHub{testDgramHub: newTestDgramHub(srvConn), rttMs: tc.rttMs, pathKind: tc.pathKind}
			defer hub.Close()

			sender, err := NewRemoteHostRTPSender(RemoteHostRTPSenderConfig{
				SessionID:  "rhs_init_" + tc.name,
				Codec:      kongproto.RemoteHostCodecH264,
				Hub:        hub,
				SessionTag: 0x01020304,
				SSRC:       0x05060708,
				IsRelay:    tc.isRelay,
			})
			if err != nil {
				t.Fatalf("NewRemoteHostRTPSender: %v", err)
			}
			defer sender.Close()

			dec := sender.InitialDecision()
			if dec.VideoBitrateBps != tc.wantBps || dec.TargetMaxFPS != tc.wantFPS || dec.TargetScale != 1.0 {
				t.Fatalf("initial decision = %+v, want %d bps / %d fps / 1.0 scale", dec, tc.wantBps, tc.wantFPS)
			}
			if got := sender.estimator.GetTargetBitrate(); got != tc.wantBps {
				t.Fatalf("gcc initial target = %d, want %d", got, tc.wantBps)
			}
		})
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

	// Correlated congestion (loss >= 2.5%, nacks >= 3, sent >= 20, RTT inflation >= 10ms) steps down
	// smoothly by 25% (never teleporting 12 Mbps -> 2 Mbps / 600 kbps in one shot).
	corrCong := guardAppLimitedBitrate(alrGuardInput{
		totalBps: 2_000_000, prevDec: prev, budget: budget, canStepDown: true,
		sentPackets: 320, framesSent: 60, nacks: 8, sentBytes: 400_000,
		elapsedSec: 2.0, lossRatio: 0.03, rttMs: 13.0,
	})
	if corrCong != 9_000_000 {
		t.Fatalf("expected correlated loss+RTT inflation smooth 25%% step-down to 9_000_000, got %d", corrCong)
	}

	// Active direct scroll with 3% flat-RTT random loss must preserve prevTotal (Cauchy FEC handles it).
	activeFlatLoss := guardAppLimitedBitrate(alrGuardInput{
		totalBps: 600_000, prevDec: prev, budget: budget, canStepDown: true,
		sentPackets: 2000, framesSent: 120, nacks: 60, sentBytes: 3_000_000,
		elapsedSec: 2.0, lossRatio: 0.03, rttMs: 1.0,
	})
	if activeFlatLoss != prev.VideoBitrateBps {
		t.Fatalf("expected active direct stream with 3%% flat-RTT loss to preserve %d, got %d", prev.VideoBitrateBps, activeFlatLoss)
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

	// Severe multi-packet loss (>= 12% and nacks >= 6) backs off smoothly by 25% per 500ms step.
	lossy := guardAppLimitedBitrate(alrGuardInput{
		totalBps: 2_000_000, prevDec: prev, budget: budget, canStepDown: true,
		sentPackets: 120, framesSent: 60, nacks: 20, sentBytes: 400_000,
		elapsedSec: 2.0, lossRatio: 0.15, rttMs: 1.0,
	})
	if lossy != 9_000_000 {
		t.Fatalf("expected severe NACK loss (>=12%%) smooth 25%% step-down to 9_000_000, got %d", lossy)
	}

	// Clean direct high-rate delivery (10 Mbps over 2s, zero loss) with transient 20ms RTT:
	// never let unpaced Pion GCC drop below the actually-delivered bitrate (floors at 10 Mbps).
	highRateFloor := guardAppLimitedBitrate(alrGuardInput{
		totalBps: 600_000, prevDec: prev, budget: budget, canStepDown: true,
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
	sender.mu.Lock()
	sender.lastGuardDropAt = t0.Add(3 * time.Second)
	sender.mu.Unlock()
	if _, canDrop := sender.updateQueueTiming(budget, 41.0, t0.Add(3200*time.Millisecond)); canDrop {
		t.Fatalf("t=3.2s (< 2s after drop): expected canDrop=false")
	}
	if _, canDrop := sender.updateQueueTiming(budget, 41.0, t0.Add(4*time.Second)); canDrop {
		t.Fatalf("t=4.0s (1s < 2s after drop): expected canDrop=false")
	}
	if sustained, canDrop := sender.updateQueueTiming(budget, 10.0, t0.Add(5*time.Second)); sustained || !canDrop || !sender.highRTTSince.IsZero() {
		t.Fatalf("after recovery (>= 2s after drop, < +20ms): got sustained=%v canDrop=%v highRTTSince=%v", sustained, canDrop, sender.highRTTSince)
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
		budget:    budget,
		estimator: &stubALRBWE{bps: 600_000},
		onAdapt: func(dec StreamProtectionDecision) {
			lastAdapt = dec
		},
	}
	sender.sendWindow.AddSent(time.Now().Add(-time.Second), 100, 300_000, 60)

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
	// (never above 7_200_000 until 15s clean windows relax brokenBitrateBps).
	c2 := NewRemoteHostProtectionBudgetController(12_000_000, RemoteHostRelayBitrateMinBps, RemoteHostBitrateMaxBps)
	for i := 0; i < 4; i++ {
		c2.Observe(12_000_000, 0.0, 2.0, false, t0.Add(time.Duration(i)*time.Second))
	}
	c2.Observe(10_000_000, 0.08, 40.0, false, t0.Add(5*time.Second))
	recBase := t0.Add(7 * time.Second)
	c2.Observe(600_000, 0.0, 2.0, false, recBase)
	step4 := c2.Observe(600_000, 0.0, 2.0, false, recBase.Add(4*time.Second))
	if step4.VideoBitrateBps != 2_100_000 {
		t.Fatalf("expected direct headroom recovery +4s = 2_100_000 under brokenCeiling, got %d", step4.VideoBitrateBps)
	}
	for k := 1; k <= 2; k++ {
		dec := c2.Observe(600_000, 0.0, 2.0, false, recBase.Add(time.Duration(4*(k+1))*time.Second))
		if dec.VideoBitrateBps > 7_200_000 {
			t.Fatalf("direct headroom step %d exceeded 90%% ceiling 7_200_000: got %d", k, dec.VideoBitrateBps)
		}
	}

	// Even when effectiveTotal stays below ceiling on a calm static screen, clean
	// 15s windows step brokenBitrateBps up and clear it.
	staticAt := recBase.Add(20 * time.Second)
	c2.Observe(3_000_000, 0.0, 2.0, false, staticAt)
	if got := c2.BrokenBitrateBps(); got <= 8_000_000 {
		t.Fatalf("expected clean 15s static window to raise brokenBitrateBps above 8_000_000, got %d", got)
	}

	// Stale loss in budget paired with zero current NACKs in a tiny window must stay guarded.
	var lastAdapt StreamProtectionDecision
	sender := &RemoteHostRTPSender{
		budget:    budget,
		estimator: &stubALRBWE{bps: 600_000},
		onAdapt: func(dec StreamProtectionDecision) {
			lastAdapt = dec
		},
	}
	sender.sendWindow.AddSent(time.Now().Add(-time.Second), 2, 8_000, 1)
	budget.Observe(7_200_000, 0.25, 2.0, false, normalAt.Add(time.Second))
	sender.applyGCCBitrate(600_000)
	if lastAdapt.VideoBitrateBps < 7_000_000 {
		t.Fatalf("expected applyGCCBitrate with 0 current NACKs to ignore stale loss and hold >= 7 Mbps, got %+v", lastAdapt)
	}
}

func TestRemoteHostSenderNACKDeduplicationAndFlatRTTVBRGuard(t *testing.T) {
	budget := NewRemoteHostProtectionBudgetController(8_000_000, RemoteHostRelayBitrateMinBps, RemoteHostBitrateMaxBps)
	t0 := time.Unix(1_700_000_600, 0)
	prev := budget.Observe(8_000_000, 0.0, 80.0, false, t0)

	// Flat-RTT direct VBR motion (81% of target, 0% loss, rttInflation=2ms) must NOT ratchet target down.
	guarded := guardAppLimitedBitrate(alrGuardInput{
		totalBps:    600_000,
		prevDec:     prev,
		budget:      budget,
		sentPackets: 200,
		framesSent:  60,
		nacks:       0,
		sentBytes:   1_625_000, // 6.5 Mbps over 2s
		elapsedSec:  2.0,
		lossRatio:   0.0,
		rttMs:       82.0,
	})
	if guarded != 8_000_000 {
		t.Fatalf("expected flat-RTT clean VBR motion to preserve 8_000_000 without ratchet decay, got %d", guarded)
	}

	// Duplicate NACKs within 2*RTT on the sender count each sequence once, not 3x,
	// and rolling window preserves prior packets so applyGCCBitrate never fabricates 37.5% spikes.
	sender := &RemoteHostRTPSender{
		budget:        budget,
		lastPathRTTMs: 80,
		onBitrate:     func(int) {},
	}
	now := time.Now()
	sender.sendWindow.AddSent(now.Add(-time.Second), 4, 2_000, 2)
	nackPkt := &rtcp.TransportLayerNack{
		MediaSSRC: 4321,
		Nacks:     []rtcp.NackPair{{PacketID: 50, LostPackets: 0x01}}, // seqs 50, 51
	}
	sender.recordNACKLoss(nackPkt)
	sender.recordNACKLoss(nackPkt)
	sender.recordNACKLoss(nackPkt)
	sender.mu.Lock()
	_, _, _, nacks, _ := sender.sendWindow.Snapshot(now)
	sender.mu.Unlock()
	if nacks != 2 {
		t.Fatalf("expected 3 duplicate NACKs within 2*RTT to count 2 unique seqs once, got %d", nacks)
	}

	// applyGCCBitrate must never reset the rolling sent-packet count (prevents fake N/8 loss spikes).
	sender.sendWindow.Reset()
	sender.sendWindow.AddSent(now.Add(-time.Second), 200, 400_000, 30)
	sender.applyGCCBitrate(600_000)
	sender.mu.Lock()
	sentAfterGCC, _, _, _, _ := sender.sendWindow.Snapshot(now)
	sender.mu.Unlock()
	if sentAfterGCC != 200 {
		t.Fatalf("expected rolling window to preserve sentPackets=200 across applyGCCBitrate, got %d", sentAfterGCC)
	}

	budget.Observe(8_000_000, 0.02, 80.0, false, now.Add(time.Second))
	if got := remoteHostWindowLossRatio(2, 2, budget); got != budget.LastLossRatio() || got >= 1.0 {
		t.Fatalf("expected small-sample loss ratio to reuse budget.LastLossRatio() (%v), got %v", budget.LastLossRatio(), got)
	}
	if got := remoteHostWindowLossRatio(8, 20, budget); got != 1.0 {
		t.Fatalf("expected oversubscribed NACK ratio to clamp to 1.0, got %v", got)
	}
}

func TestRemoteHostCongestionDoesNotCascadeInCooldown(t *testing.T) {
	budget := NewRemoteHostProtectionBudgetController(8_000_000, RemoteHostRelayBitrateMinBps, RemoteHostBitrateMaxBps)
	t0 := time.Unix(1_700_000_700, 0)
	// Seed oscillating WAN jitter uncorrelated with loss (jitter spikes at 0% loss)
	// so subsequent uncorrelated +30ms RTT jitter at 2% loss has r <= 0.
	seed := []struct {
		loss float64
		rtt  float64
	}{
		{0.012, 80.0},
		{0.0, 114.0},
		{0.012, 82.0},
		{0.0, 115.0},
	}
	for i, s := range seed {
		budget.Observe(8_000_000, s.loss, s.rtt, false, t0.Add(time.Duration(i)*time.Second))
	}

	// Uncorrelated +30ms WAN jitter (80ms -> 110ms) with 2% loss and non-positive
	// correlation must stay in random_loss FEC protection instead of congested collapse.
	jitter := budget.Observe(8_000_000, 0.02, 110.0, false, t0.Add(4*time.Second))
	if jitter.CongestionState != "random_loss" || jitter.PearsonR > 0 {
		t.Fatalf("expected uncorrelated +30ms WAN jitter (r<=0) at 2%% loss to classify as random_loss, got %+v", jitter)
	}

	// Simulate 20 rapid NACK/TWCC Observe calls over 500ms at rtt=125ms (+45ms >= severe 40ms)
	// and 5% loss: backoff must apply once (~20% cut) inside the 2s cooldown rather than
	// compounding 0.80^20 down below 1.5 Mbps.
	base := t0.Add(5 * time.Second)
	var latest StreamProtectionDecision
	for i := 0; i < 20; i++ {
		now := base.Add(time.Duration(i*25) * time.Millisecond)
		inBps := 8_000_000
		if i > 0 {
			inBps = latest.VideoBitrateBps + latest.FECBitrateBps
		}
		latest = budget.Observe(inBps, 0.05, 125.0, false, now)
	}
	totalAlloc := latest.VideoBitrateBps + latest.FECBitrateBps
	if totalAlloc < 6_000_000 {
		t.Fatalf("expected 20 callbacks within 500ms cooldown to stay >= 6_000_000 total budget, got %+v (total=%d)", latest, totalAlloc)
	}
}

func TestRemoteHostIdleWANQueueAndSingleNACKRecovery(t *testing.T) {
	// 1. Idle background stream (5 fps, ~96 kbps, 21 pkts, 0% loss) with WAN RTT inflation
	// must NOT get slashed to 600k by sustainedQueue.
	b := NewRemoteHostProtectionBudgetController(1_410_552, RemoteHostRelayBitrateMinBps, RemoteHostBitrateMaxBps)
	t0 := time.Unix(1_700_000_800, 0)
	prev := b.Observe(1_410_552, 0.0, 80.0, false, t0)
	guardedIdle := guardAppLimitedBitrate(alrGuardInput{
		totalBps: 600_000, prevDec: prev, budget: b,
		sustainedQueue: true, canStepDown: true,
		sentPackets: 21, framesSent: 10, nacks: 0, sentBytes: 24_000,
		elapsedSec: 2.0, lossRatio: 0.0, rttMs: 185.0,
	})
	if guardedIdle != 1_410_552 {
		t.Fatalf("expected idle 5fps WAN stream with sustainedQueue to hold 1_410_552, got %d", guardedIdle)
	}

	// Zero-loss active direct stream with sustainedQueue keeps >= 1.5 Mbps floor instead of crashing to 600k.
	bZeroLoss := NewRemoteHostProtectionBudgetController(1_410_552, RemoteHostRelayBitrateMinBps, RemoteHostBitrateMaxBps)
	prevZL := bZeroLoss.Observe(1_410_552, 0.0, 80.0, false, t0)
	floored := guardAppLimitedBitrate(alrGuardInput{
		totalBps: 600_000, prevDec: prevZL, budget: bZeroLoss,
		sustainedQueue: true, canStepDown: true,
		sentPackets: 80, framesSent: 60, nacks: 0, sentBytes: 200_000,
		elapsedSec: 2.0, lossRatio: 0.0, rttMs: 185.0,
	})
	if floored != 1_410_552 {
		t.Fatalf("expected zero-loss direct sustainedQueue at 1.41M not to drop below 1.5M floor, got %d", floored)
	}

	// 2. Single isolated NACK on 80ms WAN must classify as random_loss without setting broken_bps.
	bSingle := NewRemoteHostProtectionBudgetController(4_000_000, RemoteHostRelayBitrateMinBps, RemoteHostBitrateMaxBps)
	bSingle.Observe(4_000_000, 0.0, 80.0, false, t0)
	single := bSingle.ObserveWithContext(BudgetObservation{
		TotalBps:  4_000_000,
		LossRatio: 0.03,
		RTTMs:     130.0,
		Now:       t0.Add(time.Second),
		NACKs:     1,
	})
	if single.CongestionState != "random_loss" || bSingle.BrokenBitrateBps() != 0 {
		t.Fatalf("expected single NACK -> random_loss with brokenBitrateBps=0, got state=%s broken=%d",
			single.CongestionState, bSingle.BrokenBitrateBps())
	}

	// 3. AppLimited congestion must NOT overwrite brokenBitrateBps down to 600k.
	bAppLim := NewRemoteHostProtectionBudgetController(1_000_000, RemoteHostRelayBitrateMinBps, RemoteHostBitrateMaxBps)
	bAppLim.Observe(1_000_000, 0.0, 80.0, false, t0)
	congAppLim := bAppLim.ObserveWithContext(BudgetObservation{
		TotalBps:   750_000,
		LossRatio:  0.08,
		RTTMs:      135.0,
		Now:        t0.Add(time.Second),
		NACKs:      4,
		AppLimited: true,
	})
	if congAppLim.CongestionState != "congested" || bAppLim.BrokenBitrateBps() != 0 {
		t.Fatalf("expected AppLimited congestion not to set brokenBitrateBps, got state=%s broken=%d",
			congAppLim.CongestionState, bAppLim.BrokenBitrateBps())
	}

	// 4. brokenBitrateBps must recover across +/-28ms WAN RTT jitter on an 80ms baseline.
	bRec := NewRemoteHostProtectionBudgetController(2_500_000, RemoteHostRelayBitrateMinBps, RemoteHostBitrateMaxBps)
	for i := 0; i < 4; i++ {
		bRec.Observe(2_500_000, 0.0, 80.0, false, t0.Add(time.Duration(i)*time.Second))
	}
	bRec.ObserveWithContext(BudgetObservation{
		TotalBps: 2_000_000, LossRatio: 0.08, RTTMs: 130.0, Now: t0.Add(5 * time.Second), NACKs: 6,
	})
	recStart := t0.Add(7 * time.Second)
	for s := 0; s < 15; s++ {
		rtt := 80.0
		if s%3 == 1 {
			rtt = 108.0 // +28ms WAN jitter (< recoveryRTTThresh = 40ms)
		}
		bRec.Observe(3_000_000, 0.0, rtt, false, recStart.Add(time.Duration(s)*time.Second))
	}
	after15 := bRec.Observe(3_000_000, 0.0, 108.0, false, recStart.Add(15*time.Second))
	if after15.VideoBitrateBps <= 1_440_000 {
		t.Fatalf("expected brokenBitrateBps recovery after 15s despite +/-28ms WAN jitter, got %d", after15.VideoBitrateBps)
	}
}
