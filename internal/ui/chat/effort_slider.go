package chat

import (
	"math"
	"time"

	"github.com/egoist/mygo/ui"
)

const (
	effortTrackHeight float32 = 22
	EffortStopInset   float32 = 14
	effortPixelPitch  float32 = 4
	EffortMoveDur             = 420 * time.Millisecond
	effortGalaxyIn            = 160 * time.Millisecond
	effortGalaxyOut           = 250 * time.Millisecond
	effortBurstDur            = 650 * time.Millisecond
	effortFlashDur            = 550 * time.Millisecond
	effortTrackIn             = 50 * time.Millisecond
)

var (
	effortMoveEase  = ui.CubicBezier(0.19, 1, 0.22, 1)
	effortBackOut   = ui.CubicBezier(0.34, 1.56, 0.64, 1)
	effortLabelEase = ui.CubicBezier(0.25, 0.1, 0.25, 1)
)

var effortShakeOffsets = [][2]float32{
	{0.75, 1}, {-0.78, 0.3}, {0.9, -1.03}, {0.4, 0.37}, {0.25, 0}, {0.15, -0.2},
	{0.15, 0.32}, {-0.5, -0.22}, {-0.22, 0}, {0.15, -0.25}, {-0.3, 0.35},
	{-0.22, -0.15}, {-0.15, -0.08}, {-0.05, -0.02},
}

// AgentEffortSliderState is where the thumb of the slider for the effort is, and
// how long ago it got there.
type AgentEffortSliderState struct {
	modelKey string
	// Level is the stop that is picked, and last the highest.
	Level, last int
	from        float64
	movedAt     time.Time
	// galaxyAt is when the highest stop was reached, and galaxyLeft when it was
	// left again.
	galaxyAt, galaxyLeft time.Time
	holding              bool
	held                 float64
	bmpCache             effortTrackBitmapCache
}

// settledAgo is before all there is to see of reaching the highest stop.
const settledAgo = 2 * time.Second

// sync has the slider stand at a stop that was picked elsewhere. For another
// model it stands there at once.
func (st *AgentEffortSliderState) sync(modelKey string, level, last int, now time.Time, still bool) {
	last = max(0, last)
	level = max(0, min(last, level))
	if st.modelKey != modelKey {
		*st = AgentEffortSliderState{modelKey: modelKey, Level: level, last: last, from: float64(level), bmpCache: st.bmpCache}
		if st.atTop() {
			st.galaxyAt = now.Add(-settledAgo)
		}
		return
	}
	st.last = last
	if !st.holding {
		st.setLevel(level, now, still)
	}
}

// atTop reports whether the highest of several stops is picked.
func (st *AgentEffortSliderState) atTop() bool { return st.last >= 1 && st.Level == st.last }

// setLevel moves the slider to a stop, and reports whether it was at another.
func (st *AgentEffortSliderState) setLevel(level int, now time.Time, still bool) bool {
	level = max(0, min(st.last, level))
	if level == st.Level {
		return false
	}
	st.from, _ = st.Thumb(now, still)
	was := st.atTop()
	st.Level, st.movedAt = level, now
	switch {
	case st.atTop():
		st.galaxyAt, st.galaxyLeft = now, time.Time{}
	case was:
		st.galaxyLeft = now
	}
	if still {
		st.from, st.movedAt = float64(level), time.Time{}
		st.galaxyAt, st.galaxyLeft = time.Time{}, time.Time{}
		if st.atTop() {
			st.galaxyAt = now.Add(-settledAgo)
		}
	}
	return true
}

// Hold has the thumb stand under a finger at pos, in stops, which picks the
// nearest one. It reports whether that is another than before.
func (st *AgentEffortSliderState) Hold(pos float64, now time.Time, still bool) bool {
	if st.last < 1 {
		st.holding = false
		return false
	}
	st.held = min(max(pos, 0), float64(st.last))
	st.holding = true
	return st.setLevel(int(math.Round(st.held)), now, still)
}

// release lets the thumb go to the stop that is picked.
func (st *AgentEffortSliderState) release(now time.Time, still bool) {
	if !st.holding {
		return
	}
	st.holding = false
	st.from, st.movedAt = st.held, now
	if still {
		st.from, st.movedAt = float64(st.Level), time.Time{}
	}
}

// Thumb is where the thumb stands, in stops, and whether it moves there.
func (st *AgentEffortSliderState) Thumb(now time.Time, still bool) (float64, bool) {
	if st.holding {
		return st.held, false
	}
	k := float32(now.Sub(st.movedAt)) / float32(EffortMoveDur)
	if still || st.movedAt.IsZero() || k >= 1 {
		return float64(st.Level), false
	}
	return st.from + (float64(st.Level)-st.from)*float64(effortMoveEase(max(k, 0))), true
}

// GalaxyLevel is how far what surrounds the highest stop shows.
func (st *AgentEffortSliderState) GalaxyLevel(now time.Time, still bool) float32 {
	switch {
	case st.galaxyAt.IsZero(), still && !st.galaxyLeft.IsZero():
		return 0
	case still:
		return 1
	case !st.galaxyLeft.IsZero():
		return max(1-float32(now.Sub(st.galaxyLeft))/float32(effortGalaxyOut), 0)
	}
	return min(float32(now.Sub(st.galaxyAt))/float32(effortGalaxyIn), 1)
}

// shakeAt is how far the card stands out of its place as the highest stop is
// reached.
func (st *AgentEffortSliderState) shakeAt(now time.Time, still bool) (x, y float32) {
	if still || st.galaxyAt.IsZero() || !st.galaxyLeft.IsZero() {
		return 0, 0
	}
	f := now.Sub(st.galaxyAt).Seconds() * 60
	i := int(f)
	if f < 0 || i >= len(effortShakeOffsets) {
		return 0, 0
	}
	a, b := effortShakeOffsets[i], [2]float32{}
	if i+1 < len(effortShakeOffsets) {
		b = effortShakeOffsets[i+1]
	}
	k := float32(f - float64(i))
	return a[0] + (b[0]-a[0])*k, a[1] + (b[1]-a[1])*k
}
