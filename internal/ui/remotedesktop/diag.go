package remotedesktop

import (
	"errors"
	"math"
	"sync/atomic"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/remoteview"
)

type rdStreamConnectDiag struct {
	hostID    string
	sessionID string
	transport string
	pathKind  string
	codec     string
	fps       int
	reconnect bool
}

type rdPathChangeInput struct {
	transport     string
	prevTransport string
	pathKind      string
	prevPathKind  string
	rttMs         int64
}

type rdStallDiagInput struct {
	kind          string
	stalledMs     int64
	lastPongAgeMs int64
	transport     string
	pathKind      string
}

func (r *Controller) recordRDDiag(event string, fields map[string]any) {
	if r == nil || r.host == nil {
		return
	}
	r.host.RecordDiagnostic("remotedesktop", event, fields)
}

func (r *Controller) recordRDStreamConnected(in rdStreamConnectDiag) {
	r.recordRDDiag("stream_connected", map[string]any{
		"host_id":    in.hostID,
		"session_id": in.sessionID,
		"transport":  in.transport,
		"path_kind":  in.pathKind,
		"codec":      in.codec,
		"fps":        in.fps,
		"reconnect":  in.reconnect,
	})
}

func (r *Controller) recordRDPathChanged(in rdPathChangeInput) {
	r.recordRDDiag("path_changed", map[string]any{
		"transport":      in.transport,
		"prev_transport": in.prevTransport,
		"path_kind":      in.pathKind,
		"prev_path_kind": in.prevPathKind,
		"rtt_ms":         in.rttMs,
	})
}

func (r *Controller) recordRDOcclusionChanged(occluded bool, source, tier string) {
	r.recordRDDiag("occlusion_changed", map[string]any{
		"occluded": occluded,
		"source":   source,
		"tier":     tier,
	})
}

func (r *Controller) recordRDStallDetected(in rdStallDiagInput) {
	r.recordRDDiag("stall_detected", map[string]any{
		"kind":             in.kind,
		"stalled_ms":       in.stalledMs,
		"last_pong_age_ms": in.lastPongAgeMs,
		"transport":        in.transport,
		"path_kind":        in.pathKind,
	})
}

func (r *Controller) recordRDStreamError(sessionID, transport string, err error, reconnecting, snapshot bool) {
	code := ""
	errText := ""
	if err != nil {
		errText = err.Error()
		var apiErr *kongproto.APIError
		if errors.As(err, &apiErr) {
			code = apiErr.Code
		}
	}
	r.recordRDDiag("stream_error", map[string]any{
		"session_id":   sessionID,
		"transport":    transport,
		"api_code":     code,
		"error":        errText,
		"reconnecting": reconnecting,
		"snapshot":     snapshot,
	})
}

func (r *Controller) recordRDKeyframeRequest(throttle *atomic.Int64, reason string, reliable bool) {
	if r == nil || r.host == nil {
		return
	}
	if throttle != nil {
		nowMs := time.Now().UnixMilli()
		prev := throttle.Load()
		if prev > 0 && nowMs-prev < 2000 {
			return
		}
		if !throttle.CompareAndSwap(prev, nowMs) {
			return
		}
	}
	r.recordRDDiag("keyframe_requested", map[string]any{
		"reason":   reason,
		"reliable": reliable,
	})
}

// rdStreamSummaryInput is one ten-second client-side view of the stream.
type rdStreamSummaryInput struct {
	h            rdReadLoopHandle
	fps          int
	transport    string
	pathKind     string
	rttMs        int64
	stats        *remoteview.FrameStats
	pliSent      uint64
	decodedDelta int64
	droppedDelta int64
}

func (r *Controller) recordRDStreamSummary(in rdStreamSummaryInput) {
	if r == nil || r.host == nil {
		return
	}
	h := in.h
	var (
		stats    remoteview.FrameStats
		hasStats bool
	)
	if in.stats != nil {
		stats = *in.stats
		hasStats = true
	} else if h.activeSvcPtr != nil {
		if p := h.activeSvcPtr.Load(); p != nil && *p != nil {
			stats = (*p).Stats()
			hasStats = true
		}
	}
	fields := map[string]any{
		"fps":       in.fps,
		"transport": in.transport,
		"path_kind": in.pathKind,
		"rtt_ms":    in.rttMs,
	}
	if hasStats {
		fields["shown_fps"] = math.Round(stats.ShownFPS*10) / 10
		fields["decode_ms"] = math.Round(stats.DecodeMs*10) / 10
		fields["bitrate_kbps"] = stats.BitrateBps / 1000
		fields["decoded"] = stats.Decoded
		fields["dropped"] = stats.Dropped
		fields["stutters"] = stats.Stutters
		fields["decoded_delta"] = in.decodedDelta
		fields["dropped_delta"] = in.droppedDelta
	}
	if h.stream != nil {
		netStats := h.stream.NetworkStats()
		pipeTiming := h.stream.PipelineTiming()
		srvTel := h.stream.ServerTelemetry()
		fields["raw_loss_pct"] = math.Round(netStats.RawLossPct*100) / 100
		fields["eff_loss_pct"] = math.Round(netStats.EffectiveLossPct*100) / 100
		fields["fec_rec"] = netStats.FECRecoveredPkts
		fields["nack_rec"] = netStats.NACKRecoveredPkts
		fields["pli_sent"] = in.pliSent
		fields["asm_ms"] = math.Round(float64(pipeTiming.AssemblyDelayUs)/100.0) / 10
		fields["srv_cap_ms"] = math.Round(float64(srvTel.CaptureDelayUs)/100.0) / 10
		fields["srv_enc_ms"] = math.Round(float64(srvTel.EncodeDelayUs)/100.0) / 10
		fields["srv_pace_ms"] = math.Round(float64(srvTel.PacerDelayUs)/100.0) / 10
		if srvTel.TargetBitrateBps > 0 {
			fields["srv_target_kbps"] = srvTel.TargetBitrateBps / 1000
			fields["srv_state"] = srvTel.CongestionState
			fields["srv_loss_pct"] = math.Round(srvTel.SenderLossPct*100) / 100
			fields["srv_fec_pct"] = math.Round(srvTel.FECOverheadPct*100) / 100
		}
	}
	r.recordRDDiag("stream_summary", fields)
}

func rdLastPongAgeMs(stream *kongrpc.RemoteHostStream, now time.Time) int64 {
	if stream == nil {
		return -1
	}
	last := stream.LastPongAt()
	if last.IsZero() {
		return -1
	}
	return now.Sub(last).Milliseconds()
}
