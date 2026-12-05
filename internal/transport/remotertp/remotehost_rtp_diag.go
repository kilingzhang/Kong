package remotertp

import "time"

// RemoteHostSenderDiagSnapshot captures rich congestion-control and transport
// internals for structured server diagnostics without exposing wire locks.
type RemoteHostSenderDiagSnapshot struct {
	RTTMs           int64
	MinRTTMs        float64
	IsRelay         bool
	LossPct         float64
	SentPackets     int
	NACKs           int
	SendKbps        int64
	RawGCCBps       int
	GuardedBps      int
	VideoBps        int
	BrokenBps       int
	FECRows         int
	BurstSize       int
	CaptureUs       int64
	EncodeUs        int64
	PacerUs         int64
	CongestionState string
	PearsonR        float64
}

// DiagSnapshot returns the sender's current rolling window, GCC/guard rates,
// and budget controller telemetry for throttled diagnostic logging.
func (s *RemoteHostRTPSender) DiagSnapshot(dec StreamProtectionDecision) RemoteHostSenderDiagSnapshot {
	if s == nil {
		return RemoteHostSenderDiagSnapshot{}
	}
	now := time.Now()
	s.mu.Lock()
	rttMs := s.lastPathRTTMs
	relayNow := s.isRelay
	rawGCC := s.lastRawGCCBps
	guarded := s.lastGuardedBps
	capUs := s.lastCaptureUs
	encUs := s.lastEncodeUs
	paceUs := s.lastPacerUs
	budget := s.budget
	sent, sentBytes, _, nacks, elapsedSec := s.sendWindow.Snapshot(now)
	s.mu.Unlock()

	if rttMs <= 0 && s.hub != nil {
		if piRTT, _, ok := hubDatagramPathInfo(s.hub); ok && piRTT > 0 {
			rttMs = piRTT
		}
	}
	var minRTT, lossRatio float64
	var brokenBps int
	if budget != nil {
		if dec.VideoBitrateBps <= 0 {
			dec = budget.Last()
		}
		minRTT = budget.MinRTTMs()
		brokenBps = budget.BrokenBitrateBps()
		lossRatio = budget.LastLossRatio()
	}
	if lossRatio == 0 && sent > 0 && nacks > 0 {
		lossRatio = float64(nacks) / float64(sent)
	}
	if rawGCC == 0 && s.estimator != nil {
		rawGCC = s.estimator.GetTargetBitrate()
	}
	if relayNow && dec.VideoBitrateBps > remoteHostRelayBitrateMaxBps {
		dec.VideoBitrateBps = remoteHostRelayBitrateMaxBps
	}
	var sendKbps int64
	if elapsedSec >= 0.1 && sentBytes > 0 {
		sendKbps = int64(float64(sentBytes)*8.0/elapsedSec) / 1000
	}
	state := dec.CongestionState
	if state == "" {
		state = "normal"
	}
	return RemoteHostSenderDiagSnapshot{
		RTTMs:           rttMs,
		MinRTTMs:        minRTT,
		IsRelay:         relayNow,
		LossPct:         lossRatio * 100.0,
		SentPackets:     sent,
		NACKs:           nacks,
		SendKbps:        sendKbps,
		RawGCCBps:       rawGCC,
		GuardedBps:      guarded,
		VideoBps:        dec.VideoBitrateBps,
		BrokenBps:       brokenBps,
		FECRows:         dec.FECParityRows,
		BurstSize:       dec.BurstSize,
		CaptureUs:       capUs,
		EncodeUs:        encUs,
		PacerUs:         paceUs,
		CongestionState: state,
		PearsonR:        dec.PearsonR,
	}
}
