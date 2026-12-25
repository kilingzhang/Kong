//go:build !ios && !android

package kongd

import (
	"context"
	"kong/internal/kongproto"
	"time"
)

// keyframeLeftQueue clears the in-flight keyframe marker once a keyframe has
// been handed to the transport, so later loss requests are honored again.
func (v *remoteHostViewer) keyframeLeftQueue(frame kongproto.RemoteHostFrame) {
	if !frame.Keyframe {
		return
	}
	v.mu.Lock()
	v.kfPending, v.kfLeftAt = false, time.Now()
	if !v.diag.kfWaitStart.IsZero() {
		if waitUs := time.Since(v.diag.kfWaitStart).Microseconds(); waitUs > v.diag.kfWaitUsMax {
			v.diag.kfWaitUsMax = waitUs
		}
		v.diag.kfWaitStart = time.Time{}
	}
	needRetry := v.waitIDR
	v.mu.Unlock()
	if needRetry {
		v.requestKeyframe("qdrop")
	}
}

const remoteHostWaitIDRRetryInterval = 1500 * time.Millisecond

func remoteHostKeyframeThrottle(rttMs int64) time.Duration {
	throttle := 300 * time.Millisecond
	if rttMs > 0 {
		rttDur := time.Duration(rttMs) * time.Millisecond
		if rttDur > throttle {
			throttle = rttDur
		}
		if throttle > 900*time.Millisecond {
			throttle = 900 * time.Millisecond
		}
	}
	return throttle
}

// remoteHostKeyframeArrives is how long after a full picture has left the viewer
// may still ask for one without knowing of it: what gets lost on the way comes a
// round trip later, when it was asked for. Another full picture would begin all
// of that again.
func remoteHostKeyframeArrives(rttMs int64) time.Duration {
	return min(time.Duration(rttMs)*time.Millisecond*9/4, 900*time.Millisecond)
}

// remoteHostKeyframePendingLimit bounds how long one honored keyframe request
// stays in flight. Asking again before that IDR has left the queue only stacks
// redundant IDRs, but a stalled encoder must not block recovery forever.
func remoteHostKeyframePendingLimit(rttMs int64) time.Duration {
	limit := 3 * time.Duration(rttMs) * time.Millisecond
	if limit < time.Second {
		limit = time.Second
	}
	if limit > 2500*time.Millisecond {
		limit = 2500 * time.Millisecond
	}
	return limit
}

func remoteHostWaitIDRRetryLimit(rttMs int64) time.Duration {
	return max(remoteHostWaitIDRRetryInterval, remoteHostKeyframePendingLimit(rttMs))
}

func (v *remoteHostViewer) isClosed() bool {
	if v == nil || v.closed == nil {
		return false
	}
	select {
	case <-v.closed:
		return true
	default:
		return false
	}
}

// roundTripMs returns the round trip of the road to the viewer, 0 when unknown.
func (v *remoteHostViewer) roundTripMs() int64 {
	v.mu.Lock()
	sender := v.rtp
	v.mu.Unlock()
	if sender == nil {
		return 0
	}
	return sender.RoundTrip().Milliseconds()
}

func (v *remoteHostViewer) maybeRetryWaitIDR(now time.Time) {
	if v == nil || v.isClosed() {
		return
	}
	v.mu.Lock()
	if !v.waitIDR {
		v.mu.Unlock()
		return
	}
	kfPending := v.kfPending
	lastReq := v.lastKeyframeReq
	waitSince := v.waitIDRSince
	v.mu.Unlock()
	rttMs := v.roundTripMs()
	if !kfPending {
		if lastReq.IsZero() || now.Sub(lastReq) >= remoteHostKeyframeThrottle(rttMs) {
			v.requestKeyframe("qdrop")
		}
		return
	}
	ref := lastReq
	if ref.IsZero() {
		ref = waitSince
	}
	if !ref.IsZero() && now.Sub(ref) >= remoteHostWaitIDRRetryLimit(rttMs) {
		v.requestKeyframe("qdrop")
	}
}

func (v *remoteHostViewer) requestKeyframe(source string) {
	if v == nil || v.isClosed() {
		return
	}
	rttMs := v.roundTripMs()
	throttle := remoteHostKeyframeThrottle(rttMs)

	v.mu.Lock()
	now := time.Now()
	if v.kfPending && !v.lastKeyframeReq.IsZero() && now.Sub(v.lastKeyframeReq) < remoteHostKeyframePendingLimit(rttMs) {
		v.diag.kfReqSuppressed++
		v.mu.Unlock()
		return
	}
	// What was thrown away here is known to be missing after the last full one.
	unaware := source != "qdrop" && now.Sub(v.kfLeftAt) < remoteHostKeyframeArrives(rttMs)
	if unaware || !v.lastKeyframeReq.IsZero() && now.Sub(v.lastKeyframeReq) < throttle {
		v.mu.Unlock()
		return
	}
	v.lastKeyframeReq = now
	v.kfPending = true
	v.diag.kfWaitStart = now
	v.noteKeyframeReqLocked(source)
	// The viewer can show none of the pictures before the full one.
	v.purgeLocked()
	if !v.waitIDR {
		v.waitIDR, v.waitIDRSince = true, now
	}
	sender := v.rtp
	v.mu.Unlock()
	if v.isClosed() {
		return
	}
	if sender != nil {
		sender.Drop()
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = v.mgr.RequestKeyframe(ctx, v.sessionID)
	}()
}
