package botlife

import (
	"math"
	"time"

	"kong/internal/agentproto"
)

const (
	tiredPerMessage = 1.5
	restPerMinute   = 0.8
	mostTired       = 100
	tiredFrom       = 30
	sleepyFrom      = 50
	asleepFrom      = 75
	// A night's sleep and being woken each give some of it back.
	sleepGives = 40
	wakeGives  = 30
	// ownWakeAfter is how long it sleeps before it wakes by itself, which it
	// does by day, and wokenFor how long being woken keeps it up.
	ownWakeAfter = 2 * time.Hour
	wokenFor     = 2 * time.Hour
	ownWakeFrom  = 8 // hour
	ownWakeUntil = 22
)

// Tiredness is how tired a Bot is, as last counted. The zero value is rested.
type Tiredness struct {
	Points    float64 `json:"points,omitempty"`
	CountedMs int64   `json:"counted_ms,omitempty"` // when Points was right
	SleptMs   int64   `json:"slept_ms,omitempty"`   // since when it sleeps, 0 while it does not
	WokenMs   int64   `json:"woken_ms,omitempty"`   // when somebody woke it, 0 once that is over
}

// hourTired is what the hour of the day adds.
func hourTired(hour int) float64 {
	switch {
	case hour >= 1 && hour < 6:
		return 30
	case hour >= 23 || hour < 8:
		return 15
	case hour == 13 || hour == 14:
		return 8
	}
	return 0
}

// rested is the points left at now, without what the hour adds.
func (t Tiredness) rested(now time.Time) float64 {
	if t.CountedMs == 0 {
		return t.Points
	}
	idle := now.Sub(time.UnixMilli(t.CountedMs)).Minutes()
	return max(0, t.Points-max(0, idle)*restPerMinute)
}

// At is how tired it is at now, from 0 to 100, and what that is called.
func (t Tiredness) At(now time.Time) (points int, level string) {
	points = int(math.Floor(min(mostTired, t.rested(now)+hourTired(now.Hour())) + 0.5))
	deepNight := now.Hour() >= 1 && now.Hour() < 6
	switch {
	case t.SleptMs != 0:
		return points, agentproto.BotAsleep
	case t.WokenMs != 0 && !deepNight:
		return points, agentproto.BotAwake
	case points >= asleepFrom:
		return points, agentproto.BotAsleep
	case points >= sleepyFrom:
		return points, agentproto.BotSleepy
	case points >= tiredFrom:
		return points, agentproto.BotTired
	}
	return points, agentproto.BotAwake
}

// Wakes has it wake by itself when it is day and it slept long enough. It
// reports whether it did.
func (t *Tiredness) Wakes(now time.Time) bool {
	if t.SleptMs == 0 || now.Hour() < ownWakeFrom || now.Hour() >= ownWakeUntil || now.Sub(time.UnixMilli(t.SleptMs)) <= ownWakeAfter {
		return false
	}
	t.Points, t.CountedMs, t.SleptMs = max(0, t.rested(now)-sleepGives), now.UnixMilli(), 0
	return true
}

// Message counts a message it dealt with.
func (t *Tiredness) Message(now time.Time) {
	t.Wakes(now)
	t.Points, t.CountedMs = min(mostTired, t.rested(now)+tiredPerMessage), now.UnixMilli()
	if t.WokenMs != 0 && now.Sub(time.UnixMilli(t.WokenMs)) > wokenFor {
		t.WokenMs = 0
	}
}

// Sleep, Wake, and Rest are what somebody has it do.
func (t *Tiredness) Sleep(now time.Time) {
	if t.SleptMs == 0 {
		t.SleptMs = now.UnixMilli()
	}
	t.WokenMs = 0
}

func (t *Tiredness) Wake(now time.Time) {
	*t = Tiredness{Points: max(0, t.rested(now)-wakeGives), CountedMs: now.UnixMilli(), WokenMs: now.UnixMilli()}
}

func (t *Tiredness) Rest(now time.Time) { *t = Tiredness{CountedMs: now.UnixMilli()} }
