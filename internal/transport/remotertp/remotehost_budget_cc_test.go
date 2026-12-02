//go:build !ios && !android

package remotertp

import (
	"testing"
	"time"
)

func TestRemoteHostBudgetPathUpgradeAndCalmDesktopRecovery(t *testing.T) {
	c := NewRemoteHostProtectionBudgetController(2_500_000, RemoteHostRelayBitrateMinBps, RemoteHostBitrateMaxBps)
	t0 := time.Unix(1_700_000_200, 0)

	for i := 0; i < 4; i++ {
		c.Observe(2_500_000, 0.0, 200.0, true, t0.Add(time.Duration(i)*time.Second))
	}
	cong := c.Observe(1_200_000, 0.10, 320.0, true, t0.Add(5*time.Second))
	if cong.CongestionState != "congested" {
		t.Fatalf("expected congested relay state, got %+v", cong)
	}

	tUp := t0.Add(6 * time.Second)
	up := c.ResetForPathUpgrade(8_000_000, 72.0, tUp)
	if up.VideoBitrateBps != 8_000_000 || up.CongestionState != "normal" || up.FECParityRows != 0 {
		t.Fatalf("unexpected upgrade decision: %+v", up)
	}

	clean := c.Observe(600_000, 0.0, 72.0, false, tUp.Add(time.Second))
	if clean.VideoBitrateBps != 8_000_000 {
		t.Fatalf("expected direct boost 8_000_000 to hold on clean direct link, got %d", clean.VideoBitrateBps)
	}

	loss := c.Observe(600_000, 0.06, 120.0, false, tUp.Add(2*time.Second))
	if loss.VideoBitrateBps >= 8_000_000 {
		t.Fatalf("expected direct boost cleared on real loss, got %+v", loss)
	}

	c2 := NewRemoteHostProtectionBudgetController(12_000_000, RemoteHostRelayBitrateMinBps, RemoteHostBitrateMaxBps)
	if d := c2.Observe(600_000, 0.0, 72.0, false, t0); d.VideoBitrateBps != 600_000 {
		t.Fatalf("t0 bitrate = %d, want 600_000", d.VideoBitrateBps)
	}
	if d := c2.Observe(600_000, 0.0, 72.0, false, t0.Add(3*time.Second)); d.VideoBitrateBps != 600_000 {
		t.Fatalf("t+3s bitrate = %d, want 600_000", d.VideoBitrateBps)
	}
	if d := c2.Observe(600_000, 0.0, 72.0, false, t0.Add(6*time.Second)); d.VideoBitrateBps != 2_100_000 {
		t.Fatalf("t+6s bitrate = %d, want 2_100_000", d.VideoBitrateBps)
	}
	if d := c2.Observe(600_000, 0.0, 72.0, false, t0.Add(12*time.Second)); d.VideoBitrateBps != 3_600_000 {
		t.Fatalf("t+12s bitrate = %d, want 3_600_000", d.VideoBitrateBps)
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
