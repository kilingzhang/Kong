package session

import (
	"testing"
	"time"
)

func TestBlackholeDetectorThreeLayersBaselineResetAndCooldown(t *testing.T) {
	d := NewBlackholeDetector()
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)

	// Initial baseline on direct path.
	if act := d.Observe(TransportStats{PathKind: "direct", SentPackets: 100, LostPackets: 2}, false, now); act != BlackholeActionNone {
		t.Fatalf("unexpected trip on initial sample: %v", act)
	}

	// Layer 2: >=12 sent packets with >=45% loss trips fallback + 30s cooldown.
	if act := d.Observe(TransportStats{PathKind: "direct", SentPackets: 120, LostPackets: 14}, false, now.Add(time.Second)); act != BlackholeActionFallbackRelay {
		t.Fatalf("expected Layer 2 packet loss trip, got %v", act)
	}
	if d.DirectAllowed(now.Add(15 * time.Second)) {
		t.Fatal("expected direct to be in 30s cooldown")
	}
	if !d.DirectAllowed(now.Add(35 * time.Second)) {
		t.Fatal("expected 30s cooldown to expire")
	}

	// Path migration to relay resets baseline so prior counters don't falsely trip.
	if act := d.Observe(TransportStats{PathKind: "relay", SentPackets: 500, LostPackets: 200}, false, now.Add(36*time.Second)); act != BlackholeActionNone {
		t.Fatalf("path migration should reset baseline cleanly, got %v", act)
	}

	// Layer 1: QUIC blackhole counter increment trips + 5m cooldown.
	if act := d.Observe(TransportStats{PathKind: "relay", SentPackets: 505, LostPackets: 200, BlackHolesDetected: 1}, false, now.Add(40*time.Second)); act != BlackholeActionFallbackRelay {
		t.Fatalf("expected Layer 1 blackhole counter trip, got %v", act)
	}
	if d.DirectAllowed(now.Add(3 * time.Minute)) {
		t.Fatal("expected 5m escalated cooldown")
	}

	// Layer 3: 3 consecutive ping timeouts trip + 30m cooldown.
	t3 := now.Add(6 * time.Minute)
	if act := d.Observe(TransportStats{PathKind: "direct", SentPackets: 10, LostPackets: 0}, true, t3); act != BlackholeActionNone {
		t.Fatalf("1st timeout should not trip yet")
	}
	if act := d.Observe(TransportStats{PathKind: "direct", SentPackets: 12, LostPackets: 0}, true, t3.Add(time.Second)); act != BlackholeActionNone {
		t.Fatalf("2nd timeout should not trip yet")
	}
	if act := d.Observe(TransportStats{PathKind: "direct", SentPackets: 14, LostPackets: 0}, true, t3.Add(2*time.Second)); act != BlackholeActionFallbackRelay {
		t.Fatalf("3rd consecutive timeout should trip")
	}
	if d.DirectAllowed(t3.Add(20 * time.Minute)) {
		t.Fatal("expected 30m escalated cooldown")
	}

	// ResetCooldown on network change immediately restores direct eligibility.
	d.ResetCooldown()
	if !d.DirectAllowed(t3.Add(3 * time.Second)) {
		t.Fatal("ResetCooldown should clear cooldown immediately")
	}
}

func TestJitterBackoffBounds(t *testing.T) {
	for i := 0; i < 64; i++ {
		d := JitterBackoff(2*time.Second, 30*time.Second, 3) // nominal 8s -> [6s, 10s]
		if d < 6*time.Second || d > 10*time.Second {
			t.Fatalf("JitterBackoff(2s, 30s, 3) = %v out of [6s, 10s]", d)
		}
	}
}
