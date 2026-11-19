package main

import (
	"math"
	"testing"
	"time"
)

func cosmosAmbientFlightFraction(ev *cosmosEvent) float64 {
	switch ev.kind {
	case cosmosKindStarfury:
		return float64(cosmosAmbientStrikeFrac)
	case cosmosKindMeteorTrio:
		return float64(cosmosMeteorSpan(ev)) * float64(cosmosAmbientStrikeFrac)
	default:
		return 1
	}
}

func TestAmbientMeteorFlightSpeedIsReadable(t *testing.T) {
	sizes := []struct {
		name string
		w, h float32
	}{
		{name: "compact", w: 720, h: 480},
		{name: "default", w: 1024, h: 680},
		{name: "large", w: 1600, h: 1197},
	}
	kinds := []cosmosPhenomenonKind{cosmosKindStarfury, cosmosKindMeteorTrio}

	for _, size := range sizes {
		for _, kind := range kinds {
			for zone := 0; zone < 3; zone++ {
				for iter := 0; iter < 24; iter++ {
					st := cosmosDirectorState{lastBoxW: size.w, lastBoxH: size.h}
					st.rng = cosmosPRNG{state: 0x9e3779b97f4a7c15*uint64(iter+1) + uint64(zone)*0x517cc1b727220a95}
					ev := st.buildEvent(kind, zone)

					flight := ev.dur * cosmosAmbientFlightFraction(&ev)
					dist := math.Hypot(
						float64((ev.p1x-ev.p0x)*size.w),
						float64((ev.p1y-ev.p0y)*size.h),
					)
					speed := dist / flight
					if speed > 240 {
						t.Fatalf("%s kind=%d zone=%d iter=%d: ambient meteor crosses at %.0f px/s, want <= 240 (dist=%.0f flight=%.2fs)",
							size.name, kind, zone, iter, speed, dist, flight)
					}
					if flight < 1.0 {
						t.Fatalf("%s kind=%d zone=%d iter=%d: ambient flight %.2fs is too brief", size.name, kind, zone, iter, flight)
					}

					visible, total := 0, 0
					for sample := 0; sample <= 20; sample++ {
						u := float32(sample) / 20
						x := ev.p0x + (ev.p1x-ev.p0x)*u
						y := ev.p0y + (ev.p1y-ev.p0y)*u
						if x < 0 || x > 1 || y < 0 || y > 1 {
							continue
						}
						total++
						if cosmosComposerAttenuation(x*size.w, y*size.h, size.w, size.h) >= 0.35 {
							visible++
						}
					}
					if total > 0 && visible*100/total < 82 {
						t.Fatalf("%s kind=%d zone=%d iter=%d: only %d/%d path samples stay visible around the title/composer",
							size.name, kind, zone, iter, visible, total)
					}
				}
			}
		}
	}
}

func TestCosmosAmbientCadenceHasBurstsAndCalm(t *testing.T) {
	var st cosmosDirectorState
	st.lastBoxW = 1024
	st.lastBoxH = 680
	st.init(0x51a7f00d, time.Now())

	var wasActive [3]bool
	var prevAge [3]float64
	var spawnAt []float64
	var kinds []cosmosPhenomenonKind
	sawShower := false
	for i := 0; i < 24000; i++ {
		st.step(0.01)
		if st.elapsed < st.showerUntil {
			sawShower = true
		}
		for j := range st.events {
			on := st.events[j].active
			age := st.events[j].age
			reset := on && (!wasActive[j] || age < prevAge[j])
			if reset && st.elapsed > 0.2 {
				spawnAt = append(spawnAt, st.elapsed)
				kinds = append(kinds, st.events[j].kind)
			}
			wasActive[j] = on
			prevAge[j] = age
		}
	}

	if len(spawnAt) < 20 {
		t.Fatalf("expected a living ambient schedule, got only %d events in 240s", len(spawnAt))
	}
	if !sawShower {
		t.Fatal("expected at least one meteor-shower window")
	}

	minGap, maxGap := math.Inf(1), 0.0
	sum := 0.0
	gaps := make([]float64, 0, len(spawnAt)-1)
	for i := 1; i < len(spawnAt); i++ {
		gap := spawnAt[i] - spawnAt[i-1]
		gaps = append(gaps, gap)
		minGap = math.Min(minGap, gap)
		maxGap = math.Max(maxGap, gap)
		sum += gap
	}
	mean := sum / float64(len(gaps))
	variance := 0.0
	for _, gap := range gaps {
		d := gap - mean
		variance += d * d
	}
	cv := math.Sqrt(variance/float64(len(gaps))) / mean
	if minGap > 1.8 {
		t.Fatalf("expected clustered spawns, minimum gap %.2fs is too even", minGap)
	}
	if maxGap < 6.0 {
		t.Fatalf("expected a calm sky pause, maximum gap %.2fs is too short", maxGap)
	}
	if cv < 0.45 {
		t.Fatalf("ambient cadence is too regular: coefficient of variation %.2f < 0.45", cv)
	}

	distinct := map[cosmosPhenomenonKind]bool{}
	for _, kind := range kinds {
		distinct[kind] = true
	}
	if len(distinct) < 4 {
		t.Fatalf("expected varied phenomena, got only %d kinds", len(distinct))
	}
}
