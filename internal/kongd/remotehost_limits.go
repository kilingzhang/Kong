//go:build !ios && !android

package kongd

import (
	"context"
	"time"

	"kong/internal/kongproto"
	"kong/internal/transport/remotertp"
)

// limitsLocked returns what serves all viewers of an encoder: the least their
// roads carry, and the most any of them asks for. One whose window is hidden
// takes nothing from one that is looked at.
func (enc *remoteHostEncoder) limitsLocked() kongproto.RemoteHostStreamLimits {
	var out, wish kongproto.RemoteHostStreamLimits
	first := true
	for viewer := range enc.subs {
		road, asked := enc.viewerLimits[viewer], enc.viewerPrefLimits[viewer]
		out.BitrateBps = lesser(out.BitrateBps, road.BitrateBps)
		out.RoadFPS = lesser(out.RoadFPS, road.RoadFPS)
		out.RoadScale = lesser(out.RoadScale, road.RoadScale)
		if first {
			wish, first = asked, false
			continue
		}
		wish.BitrateBps = greater(wish.BitrateBps, asked.BitrateBps)
		wish.MaxFPS = greater(wish.MaxFPS, asked.MaxFPS)
		wish.Scale = greater(wish.Scale, asked.Scale)
	}
	out.BitrateBps = lesser(out.BitrateBps, wish.BitrateBps)
	if out.BitrateBps == 0 && enc.applied.BitrateBps > 0 {
		// Nothing limits the encoder any more, so it goes back to where it
		// started.
		out.BitrateBps = remoteHostPresetBitrate(enc.opts)
	}
	out.MaxFPS = lesser(wish.MaxFPS, enc.opts.FPS)
	out.Scale = lesser(wish.Scale, 1)
	return out
}

// lesser returns the smaller of two limits, of which zero is none.
func lesser[T int | float64](a, b T) T {
	if a <= 0 || b > 0 && b < a {
		return b
	}
	return a
}

// greater returns the larger of two limits, of which zero is none.
func greater[T int | float64](a, b T) T {
	if a <= 0 || b <= 0 {
		return 0
	}
	return max(a, b)
}

// remoteHostPresetBitrate is the rate a native encoder starts with.
func remoteHostPresetBitrate(opts kongproto.RemoteHostCaptureOptions) int {
	base := 6_000_000
	if opts.Preset == "high" {
		switch {
		case opts.HDR:
			base = 16_000_000
		case opts.Chroma444:
			base = 14_000_000
		default:
			base = 12_000_000
		}
	} else if opts.Chroma444 {
		base = 7_500_000
	}
	if opts.FPS > 60 {
		return base * 3 / 2
	}
	return base
}

// pushLimits brings an encoder to the limits of its viewers. One goroutine at
// a time talks to it, so the newest limits are also the last it hears.
func (m *RemoteHostManager) pushLimits(ctx context.Context, enc *remoteHostEncoder) error {
	setter, ok := m.env.Backend.(kongproto.RemoteHostStreamLimitsSetter)
	if !ok {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for !enc.pushing {
		want := enc.limitsLocked()
		if want == enc.applied && !enc.missed {
			return nil
		}
		enc.pushing, enc.missed = true, false
		enc.applied = want
		m.mu.Unlock()
		err := setter.SetStreamLimits(ctx, enc.key, want)
		m.mu.Lock()
		enc.pushing = false
		if err != nil {
			return err
		}
	}
	return nil
}

// viewerEncoderLocked returns the viewer of a session and its encoder.
func (m *RemoteHostManager) viewerEncoderLocked(sessionID string) (*remoteHostViewer, *remoteHostEncoder) {
	sess := m.sessions[sessionID]
	if sess == nil || sess.viewer == nil {
		return nil, nil
	}
	return sess.viewer, m.encoders[sess.encoderKey]
}

// setRoadLocked notes what the road to a viewer carries now.
func (enc *remoteHostEncoder) setRoadLocked(viewer *remoteHostViewer, limits remotertp.StreamLimits) {
	if enc.viewerLimits == nil {
		enc.viewerLimits = make(map[*remoteHostViewer]kongproto.RemoteHostStreamLimits)
	}
	enc.viewerLimits[viewer] = kongproto.RemoteHostStreamLimits{BitrateBps: limits.BitrateBps, RoadFPS: limits.MaxFPS, RoadScale: limits.Scale}
}

// SetStreamLimits takes what the road to a viewer carries now. Viewers that
// share an encoder get what the slowest of them can take.
func (m *RemoteHostManager) SetStreamLimits(ctx context.Context, sessionID string, limits remotertp.StreamLimits) error {
	m.mu.Lock()
	viewer, enc := m.viewerEncoderLocked(sessionID)
	if enc == nil {
		m.mu.Unlock()
		return nil
	}
	enc.setRoadLocked(viewer, limits)
	m.mu.Unlock()
	return m.pushLimits(ctx, enc)
}

// SetViewerPreferenceLimits takes what a viewer asks for itself, less while
// its window is small or hidden. Zero values take the wish back.
func (m *RemoteHostManager) SetViewerPreferenceLimits(ctx context.Context, sessionID string, maxFPS, maxBitrateBps int, scale float64) error {
	m.mu.Lock()
	viewer, enc := m.viewerEncoderLocked(sessionID)
	if enc == nil {
		m.mu.Unlock()
		return nil
	}
	var wish kongproto.RemoteHostStreamLimits
	if maxFPS > 0 {
		wish.MaxFPS = max(maxFPS, 5)
	}
	if maxBitrateBps > 0 {
		wish.BitrateBps = remotertp.ClampBitrate(maxBitrateBps)
	}
	if scale > 0 {
		wish.Scale = min(max(scale, 0.25), 1)
	}
	if wish == (kongproto.RemoteHostStreamLimits{}) {
		delete(enc.viewerPrefLimits, viewer)
	} else {
		if enc.viewerPrefLimits == nil {
			enc.viewerPrefLimits = make(map[*remoteHostViewer]kongproto.RemoteHostStreamLimits)
		}
		enc.viewerPrefLimits[viewer] = wish
	}
	m.mu.Unlock()
	return m.pushLimits(ctx, enc)
}

// HoldEncoder keeps the encoder of a session from starting another picture for
// d, because those it made still wait for the road. Zero lets it go on. An
// encoder with several viewers waits for all of them.
func (m *RemoteHostManager) HoldEncoder(ctx context.Context, sessionID string, d time.Duration) {
	holder, ok := m.env.Backend.(kongproto.RemoteHostEncoderHolder)
	if !ok {
		return
	}
	now := time.Now()
	m.mu.Lock()
	viewer, enc := m.viewerEncoderLocked(sessionID)
	if enc == nil {
		m.mu.Unlock()
		return
	}
	if enc.holds == nil {
		enc.holds = make(map[*remoteHostViewer]time.Time)
	}
	enc.holds[viewer] = now.Add(d)
	var rest time.Duration
	for _, until := range enc.holds {
		rest = max(rest, until.Sub(now))
	}
	key := enc.key
	m.mu.Unlock()
	_ = holder.HoldEncoder(ctx, key, rest)
}

// EffectiveLimits returns what the encoder behind a session was last told.
func (m *RemoteHostManager) EffectiveLimits(sessionID string) kongproto.RemoteHostStreamLimits {
	m.mu.Lock()
	defer m.mu.Unlock()
	if sess := m.sessions[sessionID]; sess != nil {
		if enc := m.encoders[sess.encoderKey]; enc != nil {
			return enc.applied
		}
	}
	return kongproto.RemoteHostStreamLimits{}
}
