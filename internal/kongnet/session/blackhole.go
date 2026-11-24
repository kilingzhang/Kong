package session

import (
	"math/rand"
	"sync"
	"time"
)

// BlackholeAction describes what the connection supervisor should do after
// evaluating transport telemetry.
type BlackholeAction int

const (
	BlackholeActionNone BlackholeAction = iota
	BlackholeActionFallbackRelay
)

// BlackholeDetector implements 3-layer data-plane blackhole detection with
// per-path baseline reset (so previous path loss never causes false positives)
// and escalating cooldowns (30s -> 5m -> 30m) to prevent path-flapping loops.
type BlackholeDetector struct {
	mu sync.Mutex

	activePath         string
	baseSent           uint64
	baseLost           uint64
	baseBlackHoles     uint64
	hasBaseline        bool
	consecutiveTimeouts int
	tripCount          int
	cooldownUntil      time.Time
}

var blackholeCooldownSchedule = [...]time.Duration{
	30 * time.Second,
	5 * time.Minute,
	30 * time.Minute,
}

func NewBlackholeDetector() *BlackholeDetector {
	return &BlackholeDetector{}
}

// Observe evaluates a fresh TransportStats sample and optional ping outcome.
// Returns BlackholeActionFallbackRelay when any of the 3 layers trips:
//  1. QUIC/OS PathStats BlackHolesDetected increased on the current path;
//  2. Packet loss ratio >= 45% over >= 12 newly sent packets on the current path;
//  3. 3 consecutive keepalive pings timed out.
func (d *BlackholeDetector) Observe(st TransportStats, pingTimedOut bool, now time.Time) BlackholeAction {
	if now.IsZero() {
		now = time.Now()
	}
	d.mu.Lock()
	defer d.mu.Unlock()

	// Reset per-path baseline whenever path changes so historical loss on an
	// old path cannot falsely trip a freshly migrated path.
	if !d.hasBaseline || (st.PathKind != "" && st.PathKind != d.activePath) {
		d.activePath = st.PathKind
		d.baseSent = st.SentPackets
		d.baseLost = st.LostPackets
		d.baseBlackHoles = st.BlackHolesDetected
		d.hasBaseline = true
		d.consecutiveTimeouts = 0
		if !pingTimedOut {
			return BlackholeActionNone
		}
	}

	if pingTimedOut {
		d.consecutiveTimeouts++
	} else {
		d.consecutiveTimeouts = 0
	}

	tripped := false
	// Layer 1: QUIC-level PMTU/path blackhole counter incremented.
	if st.BlackHolesDetected > d.baseBlackHoles {
		tripped = true
	}
	// Layer 2: Severe packet-loss burst on the current path.
	if st.SentPackets >= d.baseSent && st.LostPackets >= d.baseLost {
		deltaSent := st.SentPackets - d.baseSent
		deltaLost := st.LostPackets - d.baseLost
		if deltaSent >= 12 {
			if float64(deltaLost)/float64(deltaSent) >= 0.45 {
				tripped = true
			}
			// Advance rolling baseline window once evaluated.
			d.baseSent = st.SentPackets
			d.baseLost = st.LostPackets
		}
	} else {
		// Counter reset (new underlying socket/conn).
		d.baseSent = st.SentPackets
		d.baseLost = st.LostPackets
	}
	d.baseBlackHoles = st.BlackHolesDetected

	// Layer 3: 3 consecutive keepalive ping timeouts.
	if d.consecutiveTimeouts >= 3 {
		tripped = true
	}

	if !tripped {
		return BlackholeActionNone
	}

	// Escalate cooldown: 30s -> 5m -> 30m.
	idx := d.tripCount
	if idx >= len(blackholeCooldownSchedule) {
		idx = len(blackholeCooldownSchedule) - 1
	}
	d.cooldownUntil = now.Add(blackholeCooldownSchedule[idx])
	d.tripCount++
	d.consecutiveTimeouts = 0
	return BlackholeActionFallbackRelay
}

// DirectAllowed reports whether direct UDP promotion is permitted right now
// (false while in post-blackhole relay cooldown).
func (d *BlackholeDetector) DirectAllowed(now time.Time) bool {
	if now.IsZero() {
		now = time.Now()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.cooldownUntil.IsZero() || !now.Before(d.cooldownUntil)
}

// ResetCooldown clears escalating blackhole penalties (e.g., on OS network
// interface change when moving from cellular to Wi-Fi).
func (d *BlackholeDetector) ResetCooldown() {
	d.mu.Lock()
	d.tripCount = 0
	d.cooldownUntil = time.Time{}
	d.hasBaseline = false
	d.consecutiveTimeouts = 0
	d.mu.Unlock()
}

// JitterBackoff returns exponential backoff capped at maxDelay with +-25%
// jitter so simultaneous reconnect storms across a mesh desynchronize cleanly.
func JitterBackoff(base, maxDelay time.Duration, attempt int) time.Duration {
	if base <= 0 {
		base = time.Second
	}
	if maxDelay < base {
		maxDelay = base
	}
	if attempt < 1 {
		attempt = 1
	}
	delay := base
	for i := 1; i < attempt && delay < maxDelay; i++ {
		delay *= 2
		if delay > maxDelay {
			delay = maxDelay
			break
		}
	}
	// Apply +-25% jitter (0.75x .. 1.25x).
	factor := 0.75 + rand.Float64()*0.50
	out := time.Duration(float64(delay) * factor)
	if out < base/2 {
		out = base / 2
	}
	return out
}
