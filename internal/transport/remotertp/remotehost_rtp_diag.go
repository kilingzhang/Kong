package remotertp

import (
	"time"

	"kong/internal/kongproto"
)

// senderStats is what a sender keeps about itself, under its lock.
type senderStats struct {
	link      kongproto.LinkReading
	packets   int // of pictures
	parity    int // packets that protect them
	asked     int // packets a viewer missed
	holds     int // times the encoder had to wait
	held      time.Duration
	captureUs int64
	encodeUs  int64
	waitUs    int64
}

// SenderStats is how a stream does, for the server's records and for the
// viewer's panel.
type SenderStats struct {
	Limits StreamLimits
	// RateBps is what the stream may put on the link, KneeBps what the road
	// carried when it was last full, LinkBps what the link has measured.
	RateBps, KneeBps, LinkBps int
	RoundTrip                 time.Duration
	Relay                     bool
	WaitingBytes              int64
	Loss                      float64 // lost part of the link's packets, 0 to 1
	Packets, Parity, Asked    int     // since the stream began
	Holds                     int     // times the encoder had to wait
	Held                      time.Duration
	CaptureUs, EncodeUs       int64 // of the last picture
	WaitUs                    int64 // how long the link took to take it
}

// Stats returns how the stream does now.
func (s *RemoteHostRTPSender) Stats() SenderStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return SenderStats{
		Limits:       s.limits,
		RateBps:      int(s.rate.rate),
		KneeBps:      int(s.rate.knee),
		LinkBps:      int(s.stats.link.Bandwidth),
		RoundTrip:    s.stats.link.RTT,
		Relay:        s.stats.link.Relay,
		WaitingBytes: s.stats.link.Waiting,
		Loss:         s.rate.loss.share(),
		Packets:      s.stats.packets,
		Parity:       s.stats.parity,
		Asked:        s.stats.asked,
		Holds:        s.stats.holds,
		Held:         s.stats.held,
		CaptureUs:    s.stats.captureUs,
		EncodeUs:     s.stats.encodeUs,
		WaitUs:       s.stats.waitUs,
	}
}

// Telemetry returns the same for the viewer's panel.
func (s SenderStats) Telemetry() kongproto.RemoteHostStreamTelemetry {
	t := kongproto.RemoteHostStreamTelemetry{
		CaptureDelayUs:   s.CaptureUs,
		EncodeDelayUs:    s.EncodeUs,
		PacerDelayUs:     s.WaitUs,
		SenderLossPct:    s.Loss * 100,
		TargetBitrateBps: int64(s.Limits.BitrateBps),
		TargetFPS:        s.Limits.MaxFPS,
		TargetScale:      s.Limits.Scale,
		CongestionState:  s.Limits.State,
	}
	if s.Packets > 0 {
		t.FECOverheadPct = float64(s.Parity) * 100 / float64(s.Packets)
	}
	return t
}
