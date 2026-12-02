//go:build !ios && !android

package remotertp

import (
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
