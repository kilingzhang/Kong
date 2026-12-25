//go:build !ios && !android

package kongd

import (
	"context"
	"math"
	"time"

	"kong/internal/kongproto"
	"kong/internal/transport/remotertp"
)

type viewerDiagState struct {
	attachedAt       time.Time
	lastSummaryAt    time.Time
	lastLimitsAt     time.Time
	lastQueueDropLog time.Time
	lastCapDiagAt    time.Time
	lastLimits       remotertp.StreamLimits
	lastRelay        bool
	detachedOnce     bool
	// capDiag holds the previous native counter snapshot so each summary logs
	// what changed in this interval instead of lifetime totals.
	capDiag             kongproto.RemoteHostDiagnostics
	hasCapDiag          bool
	framesSent          uint64
	keyframesSent       uint64
	qDrops              uint64
	bytesSent           uint64
	qMaxLen             int
	qMaxBytes           int64
	kfWaitStart         time.Time
	kfWaitUsMax         int64
	inputQueueUsMax     int64
	kfReqPLI            uint64
	kfReqWS             uint64
	kfReqQDrop          uint64
	kfReqSuppressed     uint64
	qPurged             uint64
	sumFrames           uint64
	sumKeyframes        uint64
	sumQDrops           uint64
	sumBytes            uint64
	sumKFReqPLI         uint64
	sumKFReqWS          uint64
	sumKFReqQDrop       uint64
	sumKFReqSuppressed  uint64
	sumQPurged          uint64
	sumSender           remotertp.SenderStats
	prevQMaxLen         int
	prevKFWaitUsMax     int64
	prevInputQueueUsMax int64
}

func (v *remoteHostViewer) noteKeyframeReqLocked(source string) {
	switch source {
	case "pli":
		v.diag.kfReqPLI++
	case "ws":
		v.diag.kfReqWS++
	case "qdrop":
		v.diag.kfReqQDrop++
	}
}

func (v *remoteHostViewer) logStreamAttached(cfg remotertp.RemoteHostStreamConfigMessage) {
	if v.mgr.logger == nil {
		return
	}
	now := time.Now()
	v.mu.Lock()
	v.diag.attachedAt = now
	v.diag.lastSummaryAt = now
	sender := v.rtp
	v.mu.Unlock()
	fields := map[string]any{
		"session_id": v.sessionID,
		"transport":  cfg.Transport,
		"codec":      cfg.Codec,
		"width":      cfg.Width,
		"height":     cfg.Height,
		"fps":        cfg.FPS,
	}
	if cfg.Transport == "" {
		fields["transport"] = "ws_frames"
	}
	if sender != nil {
		st := sender.Stats()
		fields["is_relay"] = st.Relay
		fields["rtt_ms"] = tenthMs(st.RoundTrip)
		fields["initial_bps"] = st.Limits.BitrateBps
		fields["link_bps"] = st.LinkBps
	}
	logServerDiagnostic(v.mgr.logger, "remotehost", "stream_attached", fields)
}

func tenthMs(d time.Duration) float64 { return math.Round(float64(d)/1e5) / 10 }

// logLimits records what the encoder is told when it differs clearly from the
// last record.
func (v *remoteHostViewer) logLimits(limits remotertp.StreamLimits) {
	if v.mgr.logger == nil {
		return
	}
	v.mu.Lock()
	sender := v.rtp
	v.mu.Unlock()
	if sender == nil {
		return
	}
	st := sender.Stats()
	now := time.Now()
	v.mu.Lock()
	prev := v.diag.lastLimits
	moved := prev.BitrateBps == 0 || (now.Sub(v.diag.lastLimitsAt) >= time.Second &&
		math.Abs(float64(limits.BitrateBps-prev.BitrateBps)) >= 0.15*float64(prev.BitrateBps))
	if !moved && limits.State == prev.State && limits.MaxFPS == prev.MaxFPS && limits.Scale == prev.Scale && st.Relay == v.diag.lastRelay {
		v.mu.Unlock()
		return
	}
	v.diag.lastLimits = limits
	v.diag.lastRelay = st.Relay
	v.diag.lastLimitsAt = now
	v.mu.Unlock()
	fields := senderFields(st)
	fields["session_id"] = v.sessionID
	logServerDiagnostic(v.mgr.logger, "remotehost", "limits_changed", fields)
}

// senderFields names what a sender knows about its road and its rate.
func senderFields(st remotertp.SenderStats) map[string]any {
	return map[string]any{
		"rtt_ms":      tenthMs(st.RoundTrip),
		"is_relay":    st.Relay,
		"loss_pct":    math.Round(st.Loss*1e4) / 100,
		"link_kbps":   st.LinkBps / 1000,
		"road_kbps":   st.KneeBps / 1000,
		"rate_kbps":   st.RateBps / 1000,
		"target_kbps": st.Limits.BitrateBps / 1000,
		"max_fps":     st.Limits.MaxFPS,
		"scale":       st.Limits.Scale,
		"state":       st.Limits.State,
	}
}

// noteQueueDropLocked counts pictures that never reached the road and reports
// whether to record it now.
func (v *remoteHostViewer) noteQueueDropLocked(now time.Time, pictures int) (bool, uint64) {
	v.diag.qDrops += uint64(pictures)
	if !v.diag.lastQueueDropLog.IsZero() && now.Sub(v.diag.lastQueueDropLog) < 2*time.Second {
		return false, v.diag.qDrops
	}
	v.diag.lastQueueDropLog = now
	return true, v.diag.qDrops
}

func (v *remoteHostViewer) emitQueueDrop(purged int, totalDrops uint64) {
	if v.mgr.logger == nil {
		return
	}
	logServerDiagnostic(v.mgr.logger, "remotehost", "queue_drop", map[string]any{
		"session_id":  v.sessionID,
		"purged":      purged,
		"total_drops": totalDrops,
	})
}

func (v *remoteHostViewer) logSlowInput(dur time.Duration, count int, firstKind string) {
	if v == nil || v.mgr == nil || v.mgr.logger == nil || dur < 25*time.Millisecond {
		return
	}
	logServerDiagnostic(v.mgr.logger, "remotehost", "slow_input", map[string]any{
		"session_id": v.sessionID,
		"dur_ms":     dur.Milliseconds(),
		"count":      count,
		"first_kind": firstKind,
	})
}

func (v *remoteHostViewer) logStreamSummary() {
	if v == nil || v.mgr == nil || v.mgr.logger == nil {
		return
	}
	now := time.Now()
	v.mu.Lock()
	if v.diag.lastSummaryAt.IsZero() {
		v.diag.lastSummaryAt = now
	}
	elapsed := now.Sub(v.diag.lastSummaryAt).Seconds()
	dFrames := v.diag.framesSent - v.diag.sumFrames
	dKeyframes := v.diag.keyframesSent - v.diag.sumKeyframes
	dQDrops := v.diag.qDrops - v.diag.sumQDrops
	dBytes := v.diag.bytesSent - v.diag.sumBytes
	dKFPLI := v.diag.kfReqPLI - v.diag.sumKFReqPLI
	dKFWS := v.diag.kfReqWS - v.diag.sumKFReqWS
	dKFQDrop := v.diag.kfReqQDrop - v.diag.sumKFReqQDrop
	dKFDedup := v.diag.kfReqSuppressed - v.diag.sumKFReqSuppressed
	dQPurged := v.diag.qPurged - v.diag.sumQPurged
	v.diag.sumFrames = v.diag.framesSent
	v.diag.sumKeyframes = v.diag.keyframesSent
	v.diag.sumQDrops = v.diag.qDrops
	v.diag.sumBytes = v.diag.bytesSent
	v.diag.sumKFReqPLI = v.diag.kfReqPLI
	v.diag.sumKFReqWS = v.diag.kfReqWS
	v.diag.sumKFReqQDrop = v.diag.kfReqQDrop
	v.diag.sumKFReqSuppressed = v.diag.kfReqSuppressed
	v.diag.sumQPurged = v.diag.qPurged
	v.diag.lastSummaryAt = now
	capUs := v.lastCaptureUs
	encUs := v.lastEncodeUs
	qLen := len(v.q)
	qBytes := v.qBytes
	qMax := 0
	if v.diag.qMaxLen > v.diag.prevQMaxLen {
		qMax = v.diag.qMaxLen
		v.diag.prevQMaxLen = v.diag.qMaxLen
	}
	kfWaitMs := 0.0
	if v.diag.kfWaitUsMax > v.diag.prevKFWaitUsMax {
		kfWaitMs = math.Round(float64(v.diag.kfWaitUsMax)/100.0) / 10
		v.diag.prevKFWaitUsMax = v.diag.kfWaitUsMax
	}
	inputQueueMs := 0.0
	if v.diag.inputQueueUsMax > v.diag.prevInputQueueUsMax {
		inputQueueMs = math.Round(float64(v.diag.inputQueueUsMax)/100.0) / 10
		v.diag.prevInputQueueUsMax = v.diag.inputQueueUsMax
	}
	sender := v.rtp
	v.mu.Unlock()

	var sentFPS, sendKbps float64
	if elapsed > 0.1 {
		sentFPS = math.Round((float64(dFrames)/elapsed)*10) / 10
		sendKbps = math.Round((float64(dBytes)*8.0/1000.0/elapsed)*10) / 10
	}
	fields := map[string]any{
		"session_id":  v.sessionID,
		"cap_ms":      math.Round(float64(capUs)/100.0) / 10,
		"enc_ms":      math.Round(float64(encUs)/100.0) / 10,
		"sent_fps":    sentFPS,
		"send_kbps":   sendKbps,
		"q_drops":     dQDrops,
		"q_len":       qLen,
		"q_bytes":     qBytes,
		"q_max":       qMax,
		"kf_wait_ms":  kfWaitMs,
		"in_queue_ms": inputQueueMs,
		"keyframes":   dKeyframes,
		"kf_pli":      dKFPLI,
		"kf_ws":       dKFWS,
		"kf_qdrop":    dKFQDrop,
		"kf_dedup":    dKFDedup,
		"q_purged":    dQPurged,
	}
	if sender != nil {
		st := sender.Stats()
		v.mu.Lock()
		was := v.diag.sumSender
		v.diag.sumSender = st
		v.mu.Unlock()
		for k, val := range senderFields(st) {
			fields[k] = val
		}
		fields["wait_ms"] = math.Round(float64(st.WaitUs)/100) / 10
		fields["packets"] = st.Packets - was.Packets
		fields["parity"] = st.Parity - was.Parity
		fields["asked_again"] = st.Asked - was.Asked
		fields["holds"] = st.Holds - was.Holds
		fields["held_ms"] = (st.Held - was.Held).Milliseconds()
	}
	if limits := v.mgr.EffectiveLimits(v.sessionID); limits.BitrateBps > 0 {
		fields["eff_kbps"] = limits.BitrateBps / 1000
		fields["eff_fps"] = limits.MaxFPS
		fields["eff_scale"] = limits.Scale
		fields["road_fps"] = limits.RoadFPS
		fields["road_scale"] = limits.RoadScale
	}
	logServerDiagnostic(v.mgr.logger, "remotehost", "stream_summary", fields)
}

func (v *remoteHostViewer) logStreamDetached(reason string) {
	if v == nil || v.mgr == nil || v.mgr.logger == nil {
		return
	}
	now := time.Now()
	v.mu.Lock()
	if v.diag.detachedOnce {
		v.mu.Unlock()
		return
	}
	v.diag.detachedOnce = true
	frames := v.diag.framesSent
	keyframes := v.diag.keyframesSent
	qDrops := v.diag.qDrops
	bytes := v.diag.bytesSent
	var durMs int64
	if !v.diag.attachedAt.IsZero() {
		durMs = now.Sub(v.diag.attachedAt).Milliseconds()
	}
	v.mu.Unlock()

	logServerDiagnostic(v.mgr.logger, "remotehost", "stream_detached", map[string]any{
		"session_id":  v.sessionID,
		"reason":      reason,
		"duration_ms": durMs,
		"frames_sent": frames,
		"keyframes":   keyframes,
		"q_drops":     qDrops,
		"bytes_sent":  bytes,
	})
}

// logCaptureDiag reports the native helper's cumulative counters as deltas
// since the previous summary, so a stalled or delayed frame can be traced to
// ScreenCaptureKit delivery, the encoder loop, VideoToolbox, the pre-IDR gate,
// the output buffer, or synthetic input injection.
func (v *remoteHostViewer) logCaptureDiag() {
	if v == nil || v.mgr == nil || v.mgr.logger == nil {
		return
	}
	backend, ok := v.mgr.env.Backend.(kongproto.RemoteHostDiagnosticsBackend)
	if !ok {
		return
	}
	encoderKey, ok := v.mgr.encoderKeyForSession(v.sessionID)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	diag, err := backend.Diagnostics(ctx, encoderKey)
	cancel()
	if err != nil {
		return
	}

	now := time.Now()
	v.mu.Lock()
	prev := v.diag.capDiag
	hasPrev := v.diag.hasCapDiag
	elapsed := 0.0
	if !v.diag.lastCapDiagAt.IsZero() {
		elapsed = now.Sub(v.diag.lastCapDiagAt).Seconds()
	}
	v.diag.capDiag = diag
	v.diag.hasCapDiag = true
	v.diag.lastCapDiagAt = now
	v.mu.Unlock()
	// Without a previous snapshot the totals since helper start are the only
	// data; a short session must not end with no counters at all.

	delta := func(cur, old int64) int64 {
		if !hasPrev {
			return cur
		}
		if cur < old {
			// The helper restarted, so the lifetime counter went back to zero.
			return cur
		}
		return cur - old
	}
	ms := func(us int64) float64 { return math.Round(float64(us)/100.0) / 10 }
	peak := func(cur, old int64) float64 {
		if hasPrev && cur <= old {
			return 0
		}
		return ms(cur)
	}
	cap := diag.Capture
	prevCap := prev.Capture
	in := diag.Input
	prevIn := prev.Input
	fields := map[string]any{
		"session_id": v.sessionID,
		"elapsed_s":  math.Round(elapsed*10) / 10,
		"first":      !hasPrev,
		"codec":      cap.Codec,
		"hw":         cap.Hardware,
		"llrc":       cap.LowLatencyRateControl,

		// Frame accounting, in the order a frame travels: ScreenCaptureKit
		// delivery, the encoder loop, VideoToolbox, then the helper's output.
		"sck_frames":     delta(cap.SCKFrames, prevCap.SCKFrames),
		"sck_static":     delta(cap.SCKStatic, prevCap.SCKStatic),
		"sck_incomplete": delta(cap.SCKIncomplete, prevCap.SCKIncomplete),
		"sck_dropped":    delta(cap.SCKDropped, prevCap.SCKDropped),
		"sck_reconfigs":  delta(cap.SCKReconfigs, prevCap.SCKReconfigs),
		"sck_errors":     delta(cap.SCKErrors, prevCap.SCKErrors),
		"enc_in":         delta(cap.EncSubmitted, prevCap.EncSubmitted),
		"enc_out":        delta(cap.EncOutputs, prevCap.EncOutputs),
		"vt_drop":        delta(cap.VTDropped, prevCap.VTDropped),
		"pre_idr_drop":   delta(cap.PreIDRDropped, prevCap.PreIDRDropped),
		"yield_drop":     delta(cap.YieldDropped, prevCap.YieldDropped),
		"enc_rebuilds":   delta(cap.EncRebuilds, prevCap.EncRebuilds),
		"gate_ms":        ms(cap.GateWaitUsLast),
		"gate_peak_ms":   peak(cap.GateWaitUsMax, prevCap.GateWaitUsMax),
		"gap_ms":         ms(cap.SampleGapUsLast),
		"gap_peak_ms":    peak(cap.SampleGapUsMax, prevCap.SampleGapUsMax),

		// Synthetic input, split by the stage that blocked.
		"in_batches":  delta(in.Batches, prevIn.Batches),
		"in_events":   delta(in.Events, prevIn.Events),
		"in_rejected": delta(in.Rejected, prevIn.Rejected),
		"in_lock_ms":  peak(in.LockUsMax, prevIn.LockUsMax),
		"in_wake_ms":  peak(in.WakeUsMax, prevIn.WakeUsMax),
		"in_focus_ms": peak(in.FocusUsMax, prevIn.FocusUsMax),
		"in_hit_ms":   peak(in.HitUsMax, prevIn.HitUsMax),
		"in_post_ms":  peak(in.PostUsMax, prevIn.PostUsMax),
		"in_total_ms": peak(in.TotalUsMax, prevIn.TotalUsMax),

		"thermal_state": diag.Host.ThermalState,
		"low_power":     diag.Host.LowPowerMode,
		"swap_mb":       diag.Host.SwapUsedBytes / (1 << 20),
		"compressor_mb": diag.Host.CompressorBytes / (1 << 20),
		"free_mb":       diag.Host.FreeBytes / (1 << 20),
		"load1":         diag.Host.Load1,
		"load5":         diag.Host.Load5,
		"load15":        diag.Host.Load15,
	}
	if cap.LastError != "" {
		fields["capture_error"] = cap.LastError
	}
	if in.LastRejectReason != "" {
		fields["in_reject"] = in.LastRejectReason
	}
	logServerDiagnostic(v.mgr.logger, "remotehost", "capture_diag", fields)
}

func remoteHostInputFirstKind(events []kongproto.RemoteHostInputEvent) string {
	if len(events) == 0 {
		return ""
	}
	return events[0].Kind
}
