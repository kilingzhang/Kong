package remoteview

import (
	"sync"
	"time"
)

const (
	telemetryBucketCount      = 40
	telemetryBucketSeconds    = 2.0
	telemetryStutterThreshMs  = 50.0
	telemetryMaxTimelineBarMs = 200.0
)

// StageTelemetrySnapshot holds smoothed decode/present latency and catch-up counts.
type StageTelemetrySnapshot struct {
	DecodeMs        float64
	RenderMs        float64
	SkippedPresents int64
}

// StageTelemetryTracker tracks decode-only reference steps and final presentation timings.
type StageTelemetryTracker struct {
	mu              sync.Mutex
	decodeMsAvg     float64
	renderMsAvg     float64
	skippedPresents int64
}

// RecordDecodeOnly records latency for a catch-up reference decode whose presentation was skipped.
func (s *StageTelemetryTracker) RecordDecodeOnly(decodeDurationMs float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.skippedPresents++
	if s.decodeMsAvg == 0 {
		s.decodeMsAvg = decodeDurationMs
	} else {
		s.decodeMsAvg = s.decodeMsAvg*0.85 + decodeDurationMs*0.15
	}
}

// RecordRender records presentation duration alongside frame decode timing.
func (s *StageTelemetryTracker) RecordRender(decodeDurationMs, renderDurationMs float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.decodeMsAvg == 0 {
		s.decodeMsAvg = decodeDurationMs
	} else {
		s.decodeMsAvg = s.decodeMsAvg*0.85 + decodeDurationMs*0.15
	}
	if s.renderMsAvg == 0 {
		s.renderMsAvg = renderDurationMs
	} else {
		s.renderMsAvg = s.renderMsAvg*0.85 + renderDurationMs*0.15
	}
}

// Reset clears smoothed decode/render stage counters.
func (s *StageTelemetryTracker) Reset() {
	s.mu.Lock()
	s.decodeMsAvg = 0
	s.renderMsAvg = 0
	s.skippedPresents = 0
	s.mu.Unlock()
}

// Snapshot returns a consistent copy of the stage telemetry counters.
func (s *StageTelemetryTracker) Snapshot() StageTelemetrySnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return StageTelemetrySnapshot{
		DecodeMs:        s.decodeMsAvg,
		RenderMs:        s.renderMsAvg,
		SkippedPresents: s.skippedPresents,
	}
}

type frameTelemetry struct {
	mu           sync.Mutex
	decoded      int64
	dropped      int64
	stutters     int64
	decodeMsAvg  float64
	stage        StageTelemetryTracker
	windowStart  time.Time
	windowFrames int
	windowBytes  int64
	shownFPS     float64
	bitrateBps   float64
	lastFrameAt  time.Time
	lastPTSUs    int64
	hasLastPTS   bool
	bucketStart  time.Time
	buckets      []float64
	nowFn        func() time.Time
}

func newFrameTelemetry() *frameTelemetry {
	return &frameTelemetry{
		buckets: make([]float64, telemetryBucketCount),
		nowFn:   time.Now,
	}
}

func (t *frameTelemetry) now() time.Time {
	if t.nowFn != nil {
		return t.nowFn()
	}
	return time.Now()
}

func (t *frameTelemetry) recordFrame(byteCount int, decodeDurationMs float64, ptsMicros int64) {
	now := t.now()
	t.mu.Lock()
	defer t.mu.Unlock()

	t.decoded++
	if t.decodeMsAvg == 0 {
		t.decodeMsAvg = decodeDurationMs
	} else {
		t.decodeMsAvg = t.decodeMsAvg*0.85 + decodeDurationMs*0.15
	}
	t.stage.RecordRender(decodeDurationMs, 0)

	if t.windowStart.IsZero() {
		t.windowStart = now
		t.bucketStart = now
	}
	t.windowFrames++
	t.windowBytes += int64(byteCount)
	if winElapsed := now.Sub(t.windowStart).Seconds(); winElapsed >= 1.0 {
		t.shownFPS = float64(t.windowFrames) / winElapsed
		t.bitrateBps = float64(t.windowBytes*8) / winElapsed
		t.windowFrames = 0
		t.windowBytes = 0
		t.windowStart = now
	}

	t.advanceBucketsLocked(now)
	if !t.lastFrameAt.IsZero() {
		if t.hasLastPTS && ptsMicros > 0 && ptsMicros <= t.lastPTSUs {
			// Non-monotonic PTS (stream switch or 32-bit RTP wrap):
			// realign gap baseline instead of counting a false stutter.
		} else {
			wallGapMs := now.Sub(t.lastFrameAt).Seconds() * 1000.0
			expectedMs := 33.3
			if t.shownFPS > 10 {
				fps := t.shownFPS
				if fps < 24.0 {
					fps = 24.0
				}
				expectedMs = 1000.0 / fps
			}
			if t.hasLastPTS && ptsMicros > t.lastPTSUs {
				ptsGapMs := float64(ptsMicros-t.lastPTSUs) / 1000.0
				if ptsGapMs > 0 && ptsGapMs < 5000.0 && ptsGapMs > expectedMs {
					expectedMs = ptsGapMs
				}
			}
			if wallGapMs < 2000.0 {
				lateness := wallGapMs - expectedMs
				if lateness < 0 {
					lateness = 0
				}
				if lateness >= telemetryStutterThreshMs {
					t.stutters++
				}
				idx := len(t.buckets) - 1
				if lateness > t.buckets[idx] {
					if lateness > telemetryMaxTimelineBarMs {
						t.buckets[idx] = telemetryMaxTimelineBarMs
					} else {
						t.buckets[idx] = lateness
					}
				}
			}
		}
	}
	t.lastFrameAt = now
	if ptsMicros > 0 {
		t.lastPTSUs = ptsMicros
		t.hasLastPTS = true
	}
}

func (t *frameTelemetry) recordDrop() {
	t.mu.Lock()
	t.dropped++
	t.mu.Unlock()
}

func (t *frameTelemetry) resetGap() {
	t.mu.Lock()
	t.lastFrameAt = time.Time{}
	t.lastPTSUs = 0
	t.hasLastPTS = false
	t.mu.Unlock()
}

func (t *frameTelemetry) reset() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.windowStart = time.Time{}
	t.windowFrames = 0
	t.windowBytes = 0
	t.shownFPS = 0
	t.bitrateBps = 0
	t.lastFrameAt = time.Time{}
	t.lastPTSUs = 0
	t.hasLastPTS = false
	t.bucketStart = time.Time{}
	t.stutters = 0
	t.decodeMsAvg = 0
	t.stage.Reset()
	if len(t.buckets) != telemetryBucketCount {
		t.buckets = make([]float64, telemetryBucketCount)
	} else {
		clear(t.buckets)
	}
}

func (t *frameTelemetry) snapshot() FrameStats {
	now := t.now()
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.windowStart.IsZero() {
		if winElapsed := now.Sub(t.windowStart).Seconds(); winElapsed >= 1.5 {
			t.shownFPS = float64(t.windowFrames) / winElapsed
			t.bitrateBps = float64(t.windowBytes*8) / winElapsed
			t.windowFrames = 0
			t.windowBytes = 0
			t.windowStart = now
		}
	}
	t.advanceBucketsLocked(now)
	tl := make([]float64, len(t.buckets))
	copy(tl, t.buckets)
	return FrameStats{
		Decoded:    t.decoded,
		Dropped:    t.dropped,
		ShownFPS:   t.shownFPS,
		DecodeMs:   t.decodeMsAvg,
		BitrateBps: t.bitrateBps,
		Stutters:   t.stutters,
		Timeline:   tl,
	}
}

func (t *frameTelemetry) advanceBucketsLocked(now time.Time) {
	if t.bucketStart.IsZero() {
		return
	}
	steps := int(now.Sub(t.bucketStart).Seconds() / telemetryBucketSeconds)
	if steps <= 0 {
		return
	}
	if steps >= telemetryBucketCount {
		clear(t.buckets)
	} else {
		copy(t.buckets, t.buckets[steps:])
		clear(t.buckets[telemetryBucketCount-steps:])
	}
	t.bucketStart = t.bucketStart.Add(time.Duration(float64(steps)*telemetryBucketSeconds) * time.Second)
}
