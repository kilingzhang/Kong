package remoteview

import (
	"math"
	"reflect"
	"sync"
	"testing"
	"time"

	"pgregory.net/rapid"
)

// propEnvelope tracks the smallest and largest sample fed to a moving average.
type propEnvelope struct {
	lo, hi float64
	n      int
}

func (e *propEnvelope) add(v float64) {
	if e.n == 0 || v < e.lo {
		e.lo = v
	}
	if e.n == 0 || v > e.hi {
		e.hi = v
	}
	e.n++
}

// holds reports whether avg is a finite value inside the sample envelope. A
// weighted mean of samples can leave it only by floating-point rounding.
func (e *propEnvelope) holds(avg float64) bool {
	if math.IsNaN(avg) || math.IsInf(avg, 0) {
		return false
	}
	if e.n == 0 {
		return avg == 0
	}
	slack := 1e-9 * (1 + math.Abs(e.hi))
	return avg >= e.lo-slack && avg <= e.hi+slack
}

func propFinite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

// TestProp_StageTelemetryTrackerMatchesModel: for any interleaving of records
// and resets, the skipped-present counter equals the number of decode-only
// records since the last reset, and both averages stay finite inside the
// envelope of the samples recorded since then. Reset returns the zero snapshot.
func TestProp_StageTelemetryTrackerMatchesModel(t *testing.T) {
	durations := rapid.Float64Range(0, 10_000)
	rapid.Check(t, func(t *rapid.T) {
		var tracker StageTelemetryTracker
		var skipped int64
		var decode, render propEnvelope
		t.Repeat(map[string]func(*rapid.T){
			"decodeOnly": func(t *rapid.T) {
				ms := durations.Draw(t, "decodeMs")
				tracker.RecordDecodeOnly(ms)
				skipped++
				decode.add(ms)
			},
			"render": func(t *rapid.T) {
				decodeMs := durations.Draw(t, "decodeMs")
				renderMs := durations.Draw(t, "renderMs")
				tracker.RecordRender(decodeMs, renderMs)
				decode.add(decodeMs)
				render.add(renderMs)
			},
			"reset": func(t *rapid.T) {
				tracker.Reset()
				skipped, decode, render = 0, propEnvelope{}, propEnvelope{}
				if snap := tracker.Snapshot(); snap != (StageTelemetrySnapshot{}) {
					t.Fatalf("snapshot after Reset = %+v, want zero", snap)
				}
			},
			"": func(t *rapid.T) {
				snap := tracker.Snapshot()
				if snap.SkippedPresents != skipped {
					t.Fatalf("SkippedPresents=%d, want %d", snap.SkippedPresents, skipped)
				}
				if !decode.holds(snap.DecodeMs) {
					t.Fatalf("DecodeMs=%v outside sample envelope [%v, %v] (n=%d)", snap.DecodeMs, decode.lo, decode.hi, decode.n)
				}
				if !render.holds(snap.RenderMs) {
					t.Fatalf("RenderMs=%v outside sample envelope [%v, %v] (n=%d)", snap.RenderMs, render.lo, render.hi, render.n)
				}
			},
		})
	})
}

// TestProp_StageTelemetryConcurrentRecordsAreConserved: records made from many
// goroutines are all counted, none lost and none counted twice.
func TestProp_StageTelemetryConcurrentRecordsAreConserved(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		workers := rapid.IntRange(1, 8).Draw(t, "workers")
		perWorker := rapid.IntRange(0, 200).Draw(t, "perWorker")
		var tracker StageTelemetryTracker
		var wg sync.WaitGroup
		for range workers {
			wg.Go(func() {
				for range perWorker {
					tracker.RecordDecodeOnly(1)
					tracker.RecordRender(1, 1)
				}
			})
		}
		wg.Wait()
		snap := tracker.Snapshot()
		if want := int64(workers * perWorker); snap.SkippedPresents != want {
			t.Fatalf("SkippedPresents=%d, want %d", snap.SkippedPresents, want)
		}
		if perWorker > 0 && (snap.DecodeMs != 1 || snap.RenderMs != 1) {
			t.Fatalf("constant samples averaged to decode=%v render=%v", snap.DecodeMs, snap.RenderMs)
		}
	})
}

// propFrameModel is the reference bookkeeping for a frameTelemetry under test.
type propFrameModel struct {
	now          time.Time
	decoded      int64
	dropped      int64
	sinceReset   int64
	bytesSince   int64
	lastStutters int64
	decode       propEnvelope
}

func newPropTelemetry() (*frameTelemetry, *propFrameModel) {
	model := &propFrameModel{now: time.Unix(1_700_000_000, 0)}
	tel := newFrameTelemetry()
	tel.nowFn = func() time.Time { return model.now }
	return tel, model
}

func (m *propFrameModel) frame(tel *frameTelemetry, byteCount int, decodeMs float64, pts int64) {
	tel.recordFrame(byteCount, decodeMs, pts)
	m.decoded++
	m.sinceReset++
	m.bytesSince += int64(byteCount)
	m.decode.add(decodeMs)
}

func (m *propFrameModel) reset(tel *frameTelemetry) {
	tel.reset()
	m.sinceReset, m.bytesSince, m.lastStutters, m.decode = 0, 0, 0, propEnvelope{}
}

// check asserts every bound a snapshot must satisfy and returns it.
func (m *propFrameModel) check(t *rapid.T, tel *frameTelemetry) FrameStats {
	s := tel.snapshot()
	if s.Decoded != m.decoded || s.Dropped != m.dropped {
		t.Fatalf("lifetime counters decoded=%d dropped=%d, want %d and %d", s.Decoded, s.Dropped, m.decoded, m.dropped)
	}
	if s.Stutters < m.lastStutters || s.Stutters > max(0, m.sinceReset-1) {
		t.Fatalf("Stutters=%d, previous %d, frames since reset %d", s.Stutters, m.lastStutters, m.sinceReset)
	}
	m.lastStutters = s.Stutters
	if !propFinite(s.ShownFPS) || s.ShownFPS < 0 || s.ShownFPS > float64(m.sinceReset) {
		t.Fatalf("ShownFPS=%v with %d frames since reset", s.ShownFPS, m.sinceReset)
	}
	if !propFinite(s.BitrateBps) || s.BitrateBps < 0 || s.BitrateBps > float64(8*m.bytesSince) {
		t.Fatalf("BitrateBps=%v with %d bytes since reset", s.BitrateBps, m.bytesSince)
	}
	if !m.decode.holds(s.DecodeMs) {
		t.Fatalf("DecodeMs=%v outside sample envelope [%v, %v] (n=%d)", s.DecodeMs, m.decode.lo, m.decode.hi, m.decode.n)
	}
	if len(s.Timeline) != telemetryBucketCount {
		t.Fatalf("Timeline has %d bars, want %d", len(s.Timeline), telemetryBucketCount)
	}
	for i, bar := range s.Timeline {
		if !propFinite(bar) || bar < 0 || bar > telemetryMaxTimelineBarMs {
			t.Fatalf("Timeline[%d]=%v outside [0, %v]", i, bar, telemetryMaxTimelineBarMs)
		}
	}
	if again := tel.snapshot(); !reflect.DeepEqual(s, again) {
		t.Fatalf("two snapshots at the same instant differ: %+v then %+v", s, again)
	}
	return s
}

// TestProp_FrameTelemetrySnapshotBounds: for any sequence of frames, drops,
// pauses and resets, every snapshot keeps lifetime counters exact and monotone,
// keeps stutters, rates and timeline bars inside their bounds, never reports
// NaN, and hands out a timeline the caller cannot use to corrupt the tracker.
func TestProp_FrameTelemetrySnapshotBounds(t *testing.T) {
	pts := rapid.OneOf(rapid.Int64Range(-5, 5), rapid.Int64Range(1, 60_000_000), rapid.Int64())
	rapid.Check(t, func(t *rapid.T) {
		tel, model := newPropTelemetry()
		t.Repeat(map[string]func(*rapid.T){
			"advance": func(t *rapid.T) {
				model.now = model.now.Add(time.Duration(rapid.Int64Range(0, int64(3*time.Second)).Draw(t, "dt")))
			},
			"pause": func(t *rapid.T) {
				model.now = model.now.Add(time.Duration(rapid.Int64Range(0, int64(200*time.Second)).Draw(t, "pause")))
			},
			"frame": func(t *rapid.T) {
				model.frame(tel, rapid.IntRange(0, 4<<20).Draw(t, "bytes"), rapid.Float64Range(0, 500).Draw(t, "decodeMs"), pts.Draw(t, "pts"))
			},
			"drop": func(t *rapid.T) {
				tel.recordDrop()
				model.dropped++
			},
			"resetGap": func(t *rapid.T) { tel.resetGap() },
			"reset": func(t *rapid.T) {
				model.reset(tel)
				s := model.check(t, tel)
				if s.ShownFPS != 0 || s.BitrateBps != 0 || s.Stutters != 0 || s.DecodeMs != 0 {
					t.Fatalf("snapshot after reset still reports pacing: %+v", s)
				}
				for i, bar := range s.Timeline {
					if bar != 0 {
						t.Fatalf("Timeline[%d]=%v after reset", i, bar)
					}
				}
				if stage := tel.stage.Snapshot(); stage != (StageTelemetrySnapshot{}) {
					t.Fatalf("stage tracker after reset = %+v", stage)
				}
			},
			"": func(t *rapid.T) {
				s := model.check(t, tel)
				for i := range s.Timeline {
					s.Timeline[i] = -1
				}
				model.check(t, tel)
			},
		})
	})
}

// propWarmStream records steady 60 fps frames whose timestamps match the wall
// clock and returns the next presentation timestamp.
func propWarmStream(tel *frameTelemetry, model *propFrameModel, frames int) int64 {
	pts := int64(1)
	for range frames {
		model.now = model.now.Add(16667 * time.Microsecond)
		pts += 16667
		model.frame(tel, 9000, 2, pts)
	}
	return pts
}

// TestProp_FrameTelemetryOnTimeStreamNeverStutters: a stream whose frames
// arrive exactly as far apart as their timestamps say (a static desktop that
// sends a frame only when something changes) never counts a stutter.
func TestProp_FrameTelemetryOnTimeStreamNeverStutters(t *testing.T) {
	gaps := rapid.SliceOfN(rapid.Int64Range(1_000, 4_999_000), 1, 60)
	rapid.Check(t, func(t *rapid.T) {
		tel, model := newPropTelemetry()
		pts := rapid.Int64Range(1, 1<<40).Draw(t, "firstPTS")
		model.frame(tel, 9000, 2, pts)
		for _, gapMicros := range gaps.Draw(t, "gapsMicros") {
			model.now = model.now.Add(time.Duration(gapMicros) * time.Microsecond)
			pts += gapMicros
			model.frame(tel, 9000, 2, pts)
		}
		if s := model.check(t, tel); s.Stutters != 0 {
			t.Fatalf("on-time stream counted %d stutters", s.Stutters)
		}
	})
}

// TestProp_FrameTelemetryNonMonotonicPTSNeverStutters: frames whose timestamp
// does not advance (stream switch or RTP wrap) realign the baseline and never
// count a stutter, however late they arrive.
func TestProp_FrameTelemetryNonMonotonicPTSNeverStutters(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		tel, model := newPropTelemetry()
		pts := rapid.Int64Range(1_000_000, 1<<40).Draw(t, "firstPTS")
		model.frame(tel, 9000, 2, pts)
		for range rapid.IntRange(1, 40).Draw(t, "frames") {
			model.now = model.now.Add(time.Duration(rapid.Int64Range(0, int64(5*time.Second)).Draw(t, "wallGap")))
			pts -= rapid.Int64Range(0, min(pts-1, 50_000)).Draw(t, "ptsBackstep")
			model.frame(tel, 9000, 2, pts)
		}
		if s := model.check(t, tel); s.Stutters != 0 {
			t.Fatalf("non-advancing timestamps counted %d stutters", s.Stutters)
		}
	})
}

// TestProp_FrameTelemetryStallCountsExactlyOnce: on a running stream, one frame
// that arrives 100 ms to just under 2 s late against a normal timestamp step
// adds exactly one stutter and a newest timeline bar of at least the stutter
// threshold. A gap of 2 s or more is a pause and adds none.
func TestProp_FrameTelemetryStallCountsExactlyOnce(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		tel, model := newPropTelemetry()
		pts := propWarmStream(tel, model, rapid.IntRange(2, 90).Draw(t, "warmFrames"))
		before := model.check(t, tel).Stutters

		model.now = model.now.Add(time.Duration(rapid.Int64Range(100_000, 1_999_000).Draw(t, "stallMicros")) * time.Microsecond)
		pts += rapid.Int64Range(1, 40_000).Draw(t, "ptsStep")
		model.frame(tel, 9000, 2, pts)
		stalled := model.check(t, tel)
		if stalled.Stutters != before+1 {
			t.Fatalf("stall changed stutters from %d to %d, want +1", before, stalled.Stutters)
		}
		if newest := stalled.Timeline[telemetryBucketCount-1]; newest < telemetryStutterThreshMs {
			t.Fatalf("newest timeline bar %v is below the stutter threshold", newest)
		}

		model.now = model.now.Add(time.Duration(rapid.Int64Range(2_000_000, 30_000_000).Draw(t, "pauseMicros")) * time.Microsecond)
		pts += rapid.Int64Range(1, 40_000).Draw(t, "ptsStep")
		model.frame(tel, 9000, 2, pts)
		if after := model.check(t, tel).Stutters; after != before+1 {
			t.Fatalf("pause changed stutters from %d to %d", before+1, after)
		}
	})
}

// TestProp_FrameTelemetryGapResetSuppressesResumeStutter: the first frame after
// resetGap (visibility pause) or reset never counts a stutter, whatever the
// wall-clock gap and timestamp are. resetGap keeps the stutter count, reset
// clears it.
func TestProp_FrameTelemetryGapResetSuppressesResumeStutter(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		tel, model := newPropTelemetry()
		pts := propWarmStream(tel, model, rapid.IntRange(1, 30).Draw(t, "warmFrames"))
		model.now = model.now.Add(300 * time.Millisecond)
		model.frame(tel, 9000, 2, pts+16667)
		before := model.check(t, tel).Stutters
		if before != 1 {
			t.Fatalf("setup stall counted %d stutters, want 1", before)
		}

		want := before
		if rapid.Bool().Draw(t, "fullReset") {
			model.reset(tel)
			want = 0
		} else {
			tel.resetGap()
		}
		model.now = model.now.Add(time.Duration(rapid.Int64Range(0, int64(1999*time.Millisecond)).Draw(t, "resumeGap")))
		model.frame(tel, 9000, 2, rapid.Int64Range(1, 1<<41).Draw(t, "resumePTS"))
		if after := model.check(t, tel).Stutters; after != want {
			t.Fatalf("first frame after the reset changed stutters to %d, want %d", after, want)
		}
	})
}

func propShiftTimeline(bars []float64, steps int) []float64 {
	out := make([]float64, len(bars))
	if steps < len(bars) {
		copy(out, bars[steps:])
	}
	return out
}

// TestProp_FrameTelemetryTimelineSlidesWithTime: with no new frames, waiting
// only slides the stutter timeline left by one bar per 2 s bucket and fills it
// with zeros; it never invents, reorders or resizes bars, and counters do not
// move. After 40 buckets the timeline is empty.
func TestProp_FrameTelemetryTimelineSlidesWithTime(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		tel, model := newPropTelemetry()
		pts := propWarmStream(tel, model, 3)
		for range rapid.IntRange(1, 25).Draw(t, "stalls") {
			model.now = model.now.Add(time.Duration(rapid.Int64Range(60_000, 1_900_000).Draw(t, "stallMicros")) * time.Microsecond)
			pts += 16667
			model.frame(tel, 9000, 2, pts)
			model.now = model.now.Add(time.Duration(rapid.Int64Range(0, int64(9*time.Second)).Draw(t, "spacing")))
			pts += 16667
			model.frame(tel, 9000, 2, pts)
		}
		before := model.check(t, tel)

		wait := time.Duration(rapid.Int64Range(0, int64(100*time.Second)).Draw(t, "wait"))
		model.now = model.now.Add(wait)
		after := model.check(t, tel)
		if after.Stutters != before.Stutters || after.Decoded != before.Decoded {
			t.Fatalf("waiting changed counters: %+v then %+v", before, after)
		}
		steps := int(wait / (2 * time.Second))
		if !reflect.DeepEqual(after.Timeline, propShiftTimeline(before.Timeline, steps)) &&
			!reflect.DeepEqual(after.Timeline, propShiftTimeline(before.Timeline, steps+1)) {
			t.Fatalf("after %v the timeline is not the old one shifted by %d or %d bars:\nold %v\nnew %v", wait, steps, steps+1, before.Timeline, after.Timeline)
		}
		if wait >= time.Duration(telemetryBucketCount)*2*time.Second {
			for i, bar := range after.Timeline {
				if bar != 0 {
					t.Fatalf("Timeline[%d]=%v after waiting %v", i, bar, wait)
				}
			}
		}
	})
}
