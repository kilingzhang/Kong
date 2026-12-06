//go:build !ios && !android

package kongd

import (
	"context"
	"time"

	"kong/internal/kongproto"
	"kong/internal/transport/remotertp"
)

func remoteHostAggregateLimitsLocked(enc *remoteHostEncoder) (bps, maxFPS int, scale float64) {
	for _, limitMap := range [2]map[*remoteHostViewer]remoteHostStreamLimit{enc.viewerLimits, enc.viewerPrefLimits} {
		for _, lim := range limitMap {
			if lim.bps > 0 && (bps == 0 || lim.bps < bps) {
				bps = lim.bps
			}
			if lim.maxFPS > 0 && (maxFPS == 0 || lim.maxFPS < maxFPS) {
				maxFPS = lim.maxFPS
			}
			if lim.scale > 0 && (scale == 0 || lim.scale < scale) {
				scale = lim.scale
			}
		}
	}
	for _, vBps := range enc.viewerBitrates {
		if vBps > 0 && (bps == 0 || vBps < bps) {
			bps = vBps
		}
	}
	if maxFPS == 0 {
		maxFPS = enc.opts.FPS
	}
	if scale == 0 {
		scale = 1.0
	}
	return bps, maxFPS, scale
}

func remoteHostDefaultRecoveryBitrateLocked(enc *remoteHostEncoder) int {
	var minViewerBps int
	for v := range enc.subs {
		if v == nil {
			continue
		}
		if bps := v.lastDecisionBitrate(); bps > 0 && (minViewerBps == 0 || bps < minViewerBps) {
			minViewerBps = bps
		}
	}
	if minViewerBps > 0 {
		return minViewerBps
	}
	base := 6_000_000
	if enc.opts.Preset == "high" {
		switch {
		case enc.opts.HDR:
			base = 16_000_000
		case enc.opts.Chroma444:
			base = 14_000_000
		default:
			base = 12_000_000
		}
	} else if enc.opts.Chroma444 {
		base = 7_500_000
	}
	if enc.opts.FPS > 60 {
		return min((base*3)/2, remotertp.RemoteHostBitrateMaxBps)
	}
	return base
}

func remoteHostClampLimit(maxFPS, maxBitrateBps int, scale float64, encoderFPS int) (int, int, float64) {
	if maxFPS > 0 {
		if maxFPS < 5 {
			maxFPS = 5
		}
		if encoderFPS > 0 && maxFPS > encoderFPS {
			maxFPS = encoderFPS
		}
	} else {
		maxFPS = 0
	}
	if maxBitrateBps > 0 {
		maxBitrateBps = min(max(maxBitrateBps, remotertp.RemoteHostRelayBitrateMinBps), remotertp.RemoteHostBitrateMaxBps)
	} else {
		maxBitrateBps = 0
	}
	if scale > 0 {
		scale = min(max(scale, 0.25), 1.0)
	} else {
		scale = 0
	}
	return maxFPS, maxBitrateBps, scale
}

// SetViewerPreferenceLimits applies explicit client residency-tier caps (e.g.
// active, PiP, or background) immediately without the 2s network debounce.
// Passing zero for any limit clears that preference constraint.
func (m *RemoteHostManager) SetViewerPreferenceLimits(ctx context.Context, sessionID string, maxFPS, maxBitrateBps int, scale float64) error {
	m.mu.Lock()
	sess := m.sessions[sessionID]
	if sess == nil || sess.viewer == nil {
		m.mu.Unlock()
		return nil
	}
	enc := m.encoders[sess.encoderKey]
	if enc == nil {
		m.mu.Unlock()
		return nil
	}
	maxFPS, maxBitrateBps, scale = remoteHostClampLimit(maxFPS, maxBitrateBps, scale, enc.opts.FPS)
	if maxFPS == 0 && maxBitrateBps == 0 && scale == 0 {
		delete(enc.viewerPrefLimits, sess.viewer)
	} else {
		if enc.viewerPrefLimits == nil {
			enc.viewerPrefLimits = make(map[*remoteHostViewer]remoteHostStreamLimit)
		}
		enc.viewerPrefLimits[sess.viewer] = remoteHostStreamLimit{
			bps:    maxBitrateBps,
			maxFPS: maxFPS,
			scale:  scale,
		}
	}
	applyBps, applyFPS, applyScale := remoteHostAggregateLimitsLocked(enc)
	if applyBps == 0 && enc.lastBitrate > 0 {
		applyBps = remoteHostDefaultRecoveryBitrateLocked(enc)
	}
	if applyBps == enc.lastBitrate && applyFPS == enc.lastMaxFPS && applyScale == enc.lastScale {
		m.mu.Unlock()
		return nil
	}
	if applyBps > 0 {
		enc.lastBitrate = applyBps
	}
	enc.lastMaxFPS = applyFPS
	enc.lastScale = applyScale
	enc.lastLimitAt = m.now()
	key := sess.encoderKey
	backend := m.env.Backend
	m.mu.Unlock()

	if setter, ok := backend.(kongproto.RemoteHostStreamLimitsSetter); ok {
		return setter.SetStreamLimits(ctx, key, applyBps, applyFPS, applyScale)
	}
	if applyBps > 0 {
		if setter, ok := backend.(remoteHostBitrateSetter); ok {
			return setter.SetBitrate(ctx, key, applyBps)
		}
	}
	return nil
}

// SetBitrate adapts the shared encoder's target bitrate in response to GCC
// bandwidth estimation. When multiple viewers share an encoder, the lowest
// active viewer budget wins so slower links are never overwhelmed.
func (m *RemoteHostManager) SetBitrate(ctx context.Context, sessionID string, bps int) error {
	if bps < remotertp.RemoteHostRelayBitrateMinBps {
		bps = remotertp.RemoteHostRelayBitrateMinBps
	}
	if bps > remotertp.RemoteHostBitrateMaxBps {
		bps = remotertp.RemoteHostBitrateMaxBps
	}
	m.mu.Lock()
	sess := m.sessions[sessionID]
	if sess == nil || sess.viewer == nil {
		m.mu.Unlock()
		return nil
	}
	enc := m.encoders[sess.encoderKey]
	if enc == nil {
		m.mu.Unlock()
		return nil
	}
	if enc.viewerBitrates == nil {
		enc.viewerBitrates = make(map[*remoteHostViewer]int)
	}
	enc.viewerBitrates[sess.viewer] = bps
	target := bps
	for _, vBps := range enc.viewerBitrates {
		if vBps > 0 && vBps < target {
			target = vBps
		}
	}
	// Avoid thrashing VideoToolbox for tiny GCC fluctuations (<8%).
	if enc.lastBitrate > 0 {
		diff := target - enc.lastBitrate
		if diff < 0 {
			diff = -diff
		}
		if diff*100 < enc.lastBitrate*8 {
			m.mu.Unlock()
			return nil
		}
	}
	enc.lastBitrate = target
	key := sess.encoderKey
	backend := m.env.Backend
	m.mu.Unlock()

	if setter, ok := backend.(remoteHostBitrateSetter); ok {
		return setter.SetBitrate(ctx, key, target)
	}
	return nil
}

// SetStreamLimits applies GCC+budget bitrate, max FPS, and capture scale limits
// for one session. When multiple viewers share an encoder, each dimension uses
// the conservative minimum across active viewers, debounced by 8% bitrate and 2s
// FPS/scale intervals.
func (m *RemoteHostManager) SetStreamLimits(ctx context.Context, sessionID string, dec remotertp.StreamProtectionDecision) error {
	bps := dec.VideoBitrateBps
	if bps < remotertp.RemoteHostRelayBitrateMinBps {
		bps = remotertp.RemoteHostRelayBitrateMinBps
	}
	if bps > remotertp.RemoteHostBitrateMaxBps {
		bps = remotertp.RemoteHostBitrateMaxBps
	}
	scale := dec.TargetScale
	if scale <= 0 || scale > 1.0 {
		scale = 1.0
	} else if scale < 0.25 {
		scale = 0.25
	}

	m.mu.Lock()
	sess := m.sessions[sessionID]
	if sess == nil || sess.viewer == nil {
		m.mu.Unlock()
		return nil
	}
	enc := m.encoders[sess.encoderKey]
	if enc == nil {
		m.mu.Unlock()
		return nil
	}
	maxFPS := dec.TargetMaxFPS
	if maxFPS <= 0 {
		maxFPS = enc.opts.FPS
		if maxFPS <= 0 {
			maxFPS = 60
		}
	}
	if maxFPS >= 60 && enc.opts.FPS > 60 && dec.CongestionState != "congested" {
		maxFPS = enc.opts.FPS
	} else if enc.opts.FPS > 0 && maxFPS > enc.opts.FPS {
		maxFPS = enc.opts.FPS
	}
	if maxFPS < 5 {
		maxFPS = 5
	}

	if enc.viewerBitrates == nil {
		enc.viewerBitrates = make(map[*remoteHostViewer]int)
	}
	if enc.viewerLimits == nil {
		enc.viewerLimits = make(map[*remoteHostViewer]remoteHostStreamLimit)
	}
	now := m.now()
	committed := remoteHostStreamLimit{bps: bps, maxFPS: maxFPS, scale: scale}
	if prev, hadPrev := enc.viewerLimits[sess.viewer]; hadPrev {
		if !remoteHostBitrateDelta8Pct(prev.bps, bps) && !remoteHostBitrateDelta8Pct(enc.lastBitrate, bps) {
			committed.bps = prev.bps
		}
		if !enc.lastLimitAt.IsZero() && now.Sub(enc.lastLimitAt) < 2*time.Second {
			committed.maxFPS = prev.maxFPS
			committed.scale = prev.scale
		}
	}
	enc.viewerBitrates[sess.viewer] = committed.bps
	enc.viewerLimits[sess.viewer] = committed
	targetBps, targetFPS, targetScale := remoteHostAggregateLimitsLocked(enc)

	bpsChanged := enc.lastBitrate == 0 || (targetBps > 0 && remoteHostBitrateDelta8Pct(enc.lastBitrate, targetBps))
	scaleDiff := targetScale - enc.lastScale
	if scaleDiff < 0 {
		scaleDiff = -scaleDiff
	}
	fpsScaleChanged := enc.lastLimitAt.IsZero() ||
		((targetFPS != enc.lastMaxFPS || scaleDiff >= 0.01) && now.Sub(enc.lastLimitAt) >= 2*time.Second)

	if !bpsChanged && !fpsScaleChanged {
		m.mu.Unlock()
		return nil
	}
	if bpsChanged && targetBps > 0 {
		enc.lastBitrate = targetBps
	}
	if fpsScaleChanged {
		enc.lastMaxFPS = targetFPS
		enc.lastScale = targetScale
		enc.lastLimitAt = now
	}
	applyBps := enc.lastBitrate
	if applyBps == 0 {
		applyBps = targetBps
	}
	applyFPS := enc.lastMaxFPS
	if applyFPS == 0 {
		applyFPS = targetFPS
	}
	applyScale := enc.lastScale
	if applyScale == 0 {
		applyScale = targetScale
	}
	key := sess.encoderKey
	backend := m.env.Backend
	logger := m.logger
	m.mu.Unlock()

	if fpsScaleChanged && (applyScale < 1.0 || applyFPS < 60) && logger != nil {
		logger.Printf("remotehost stream limits degraded: session=%s bps=%d max_fps=%d scale=%.2f state=%s fec_rows=%d r=%.2f",
			sessionID, applyBps, applyFPS, applyScale, dec.CongestionState, dec.FECParityRows, dec.PearsonR)
	}
	if setter, ok := backend.(kongproto.RemoteHostStreamLimitsSetter); ok {
		return setter.SetStreamLimits(ctx, key, applyBps, applyFPS, applyScale)
	}
	if setter, ok := backend.(remoteHostBitrateSetter); ok && bpsChanged {
		return setter.SetBitrate(ctx, key, applyBps)
	}
	return nil
}

func remoteHostBitrateDelta8Pct(base, next int) bool {
	if base <= 0 {
		return next > 0
	}
	diff := next - base
	if diff < 0 {
		diff = -diff
	}
	return diff*100 >= base*8
}

// pushRemoteHostEncoderLimits sends already-resolved limits to the backend. Limits set
// before a capture attempt created its host encoder never reached it, so the
// capture loop re-sends them on the first frame of every attempt.
func pushRemoteHostEncoderLimits(ctx context.Context, backend kongproto.RemoteHostBackend, key string, bps, maxFPS int, scale float64) error {
	if bps <= 0 && maxFPS <= 0 && scale <= 0 {
		return nil
	}
	if setter, ok := backend.(kongproto.RemoteHostStreamLimitsSetter); ok {
		return setter.SetStreamLimits(ctx, key, bps, maxFPS, scale)
	}
	if bps > 0 {
		if setter, ok := backend.(remoteHostBitrateSetter); ok {
			return setter.SetBitrate(ctx, key, bps)
		}
	}
	return nil
}

// EffectiveLimits returns the most recently applied encoder bitrate, max FPS,
// and scale for the encoder backing sessionID.
func (m *RemoteHostManager) EffectiveLimits(sessionID string) (bps, maxFPS int, scale float64) {
	if m == nil {
		return 0, 0, 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	sess := m.sessions[sessionID]
	if sess == nil {
		return 0, 0, 0
	}
	enc := m.encoders[sess.encoderKey]
	if enc == nil {
		return 0, 0, 0
	}
	return enc.lastBitrate, enc.lastMaxFPS, enc.lastScale
}
