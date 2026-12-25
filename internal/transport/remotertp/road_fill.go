package remotertp

import (
	"math"
	"time"

	"kong/internal/kongproto"
)

const (
	// fillLook is how often a stream looks at a road it keeps full.
	fillLook = 20 * time.Millisecond
	// fillAtMost bounds the time a road is kept full.
	fillAtMost = 5 * time.Second
	// fillPause is how long a stream leaves its road alone when a look has
	// shown that it carries something else than the link believes, and
	// fillPauseLong when it has not.
	fillPause     = 5 * time.Second
	fillPauseLong = 10 * time.Second
	// fillPauseShort is the same after a look that ended at a first sign.
	fillPauseShort = 500 * time.Millisecond
	// fillPackets is how many packets the first round trip gets when a stream
	// begins on a road of which nothing is known.
	fillPackets = 16
	// fillFeel is how much more than it is known to carry goes out at first on
	// a road that has been full before. Mostly it carries no more than it did
	// then, and that shows while hardly anything waits in front of the pictures.
	fillFeel = 1.2
	// fillGrowth is how much busier the road is kept from one round trip to
	// the next while nothing waits on it, and fillGrowthKnown the same on a road
	// that has been full before: what goes out too much until that shows waits in
	// front of the pictures. On a short road that takes fillStep: a round trip is
	// over there before anything can be seen to wait.
	fillGrowth      = 2.0
	fillGrowthKnown = 1.5
	fillStep        = 50 * time.Millisecond
	// fullStays is how long a stream that begins relies on what another one
	// has found out about the road.
	fullStays = 10 * time.Minute
)

// roadFill finds out what a road carries.
//
// A stream uses the rate it has, so its link never sees more of the road than
// that. When the pictures could use more than the link knows of, the road is
// kept full for a moment, with packets of nothing where there are no others,
// and the link measures it. That ends as soon as the link knows enough or the
// road turns out to be full.
//
// Nobody knows how much fills a road until it is full, and what went out too
// much waits in front of the pictures. So the road gets hardly more than it is
// known to carry at first, evenly, and more in every round trip as long as
// nothing waits (pace).
type roadFill struct {
	from   time.Time // when it began; zero while the road is left alone
	before float64   // what the road was known to carry then, in bit/s
	best   float64   // the most it has turned out to carry since, and when
	bestAt time.Time
	sent   uint64 // the link's counts when it began
	lost   uint64
	usual  time.Duration // the quickest round trip just before, with pictures on the road
	waits  bool          // something waits on the way now
	piled  time.Time     // since when much has

	pace     float64   // how busy the road is kept in bit/s; zero before that begins
	paceFrom time.Time // when it began, and when the pace was last raised
	paceAt   time.Time

	settled time.Time // until then packets of nothing may get lost
	next    time.Time // the road is left alone until then
	full    bool      // it ended because the road carries no more than the link knows
}

func (f *roadFill) on() bool { return !f.from.IsZero() }

// settling reports whether the packets that get lost may still be those of nothing.
func (f *roadFill) settling(now time.Time) bool { return now.Before(f.settled) }

// fill begins and ends the time in which the road is kept full.
func (r *pictureRate) fill(now time.Time, l kongproto.LinkReading) {
	f, passes := &r.filling, r.passes(now, l)
	if !f.on() {
		if now.Before(f.next) || !r.wantsMore(now, l) {
			return
		}
		f.from, f.bestAt = now, now
		f.before, f.best = passes, passes
		f.sent, f.lost = l.Sent, l.Lost
		f.waits, f.piled, f.usual, f.pace, f.full = false, time.Time{}, 0, 0, false
		if n := len(r.came); r.pictures > 0 && n > 0 && now.Sub(r.came[n-1].at) < justNow {
			f.usual = r.quickest(now, justNow)
		}
		return
	}
	if passes >= 1.08*f.best {
		f.best, f.bestAt = passes, now
	}
	if r.knee > 0 {
		// The pictures get at once what the road turns out to carry.
		r.knee = max(r.knee, passes-r.others())
	}
	if now.Sub(f.from) <= l.RTT+fillStep {
		// What turns out to be lost with the first answers went out before the look.
		f.sent, f.lost = l.Sent, l.Lost
	}
	f.settled = now.Add(l.RTT + fillStep)
	if !r.piled(now) {
		f.piled = time.Time{}
	} else if f.piled.IsZero() {
		f.piled = now
	}
	usual, late := r.usualTrip(now)
	waited := f.waits
	f.waits = r.quickest(now, fillStep) > usual+late
	// Hardly more went out than the road is known to carry, and what waits there
	// has become more bit by bit.
	nothingNew := f.waits && !waited && r.wasFull(l) && r.longer(now, 2*fillStep) >= (fillFeel-1)/2
	if room := r.ceiling(l); f.waits && room < r.rate {
		// More goes out than the road carries, so the rate no longer is a guess.
		r.move(room)
	}
	hasty := false
	switch {
	case nothingNew, l.Lost-f.lost > max(10, (l.Sent-f.sent)/25):
		f.full = true
	case !f.piled.IsZero() && now.Sub(f.piled) >= r.fullFor(l):
		f.full, hasty = true, r.pictures == 0
	case usable*passes-r.others() >= r.limit():
		// More than that is of no use.
	case now.Sub(f.bestAt) >= max(6*l.RTT, 500*time.Millisecond),
		now.Sub(f.from) >= fillAtMost:
		f.full = true
	default:
		return
	}

	more := passes >= 1.08*f.before
	if r.knee > 0 && r.room(l) > 1.5*r.knee {
		// The link still believes in what the road carried before.
		f.full = false
	} else {
		// It knows its road now, so what the stream found out by itself no
		// longer counts.
		r.knee = 0
	}
	pause := fillPauseLong
	if hasty {
		pause = fillPauseShort
	} else if more || r.knee > 0 {
		pause = fillPause
	}
	r.guess = hasty
	f.from, f.next = time.Time{}, now.Add(pause)
}

// wantsMore reports whether the pictures could use more than the link has
// seen its road carry.
func (r *pictureRate) wantsMore(now time.Time, l kongproto.LinkReading) bool {
	if !r.fills || r.ceiling(l) >= 0.9*r.limit() {
		return false
	}
	if r.pictures == 0 {
		// The stream begins, maybe where another one ended a moment ago.
		return !seenFull(l) || now.Sub(l.FullAt) >= fullStays
	}
	// While something waits on the way nobody can tell how long a round trip takes
	// otherwise.
	_, own, _ := r.used()
	return (r.guess || own >= 0.6*r.rate) && !r.late(now)
}

// passes returns what the road is known to carry for all that goes over it: what
// the link says, or less when the stream has found out by itself that less gets
// through now. What arrives while the road is kept full may show more again.
func (r *pictureRate) passes(now time.Time, l kongproto.LinkReading) float64 {
	link := float64(l.Bandwidth)
	if r.knee == 0 {
		return link
	}
	passes := r.knee + r.others()
	if r.filling.on() {
		base, _ := r.roundTrips(now)
		passes = max(passes, r.arrives(now, max(base, arrivesOver/2)).all)
	}
	return min(link, passes)
}

// seenFull reports whether what the link knows of its road is what it had
// measured when the road was full.
func seenFull(l kongproto.LinkReading) bool {
	known, full := float64(l.Bandwidth), float64(l.Full)
	return full > 0 && known >= 0.5*full && known <= 1.33*full
}

// pace returns how many bit/s keep the road as busy as it should be now, and
// zero while it should be left alone.
func (r *pictureRate) pace(now time.Time, l kongproto.LinkReading) int64 {
	f := &r.filling
	if !f.on() {
		return 0
	}
	if f.waits {
		// The link measures the road while that arrives, and the pictures get it
		// back empty.
		f.pace = 0
		return 0
	}
	base, _ := r.roundTrips(now)
	base = max(base, time.Millisecond)
	usual, late := r.usualTrip(now)
	known, wasFull := r.passes(now, l), r.wasFull(l)
	if f.pace == 0 {
		f.pace, f.paceFrom, f.paceAt = known, now, now
		if wasFull {
			f.pace = fillFeel * known
		} else if r.pictures == 0 {
			f.pace = max(known, fillPackets*1200*8/base.Seconds())
		}
	}
	feels, growth := time.Duration(0), fillGrowth
	if wasFull {
		growth = fillGrowthKnown
		// So long that a queue shows if there is one.
		feels = 2*fillStep + time.Duration(float64(late)/(fillFeel-1))
	}
	since, passed := now.Sub(f.paceFrom), now.Sub(f.paceAt)
	f.paceAt = now
	switch {
	case since < feels:
	case since < feels+base:
		// Nothing has come back yet of what went out last.
		if feels > 0 {
			return 0
		}
	case l.RTT > usual+late:
		// One late packet says little, but until the next no more goes out than is
		// known to pass.
		return int64(min(f.pace, known))
	case r.leaving(now) > 0.6*f.pace:
		// It is no use to ask for more than the link lets out.
		f.pace = max(known, f.pace*math.Pow(growth, passed.Seconds()/max(base, fillStep).Seconds()))
	}
	f.pace = min(f.pace, 1.1*r.limit()/usable+r.others())
	return int64(f.pace)
}

// leaving returns the rate at which bytes of all kinds have left the link over
// the last round trip.
func (r *pictureRate) leaving(now time.Time) float64 {
	base, _ := r.roundTrips(now)
	while := max(base, fillStep)
	before, ok := r.leftBy(now.Add(-while))
	if !ok {
		return 0
	}
	return (r.left[len(r.left)-1].all - before.all) * 8 / while.Seconds()
}

// wasFull reports whether what is known of the road is what it carried when it
// was full, and no guess.
func (r *pictureRate) wasFull(l kongproto.LinkReading) bool { return r.knee > 0 || seenFull(l) }

// usualTrip returns how long a round trip took before the road was kept full,
// and how much longer one takes that had to wait.
func (r *pictureRate) usualTrip(now time.Time) (usual, late time.Duration) {
	base, _ := r.roundTrips(now)
	return max(base, r.filling.usual), max(10*time.Millisecond, base/8)
}

// quickest returns the quickest round trip of the last while.
func (r *pictureRate) quickest(now time.Time, while time.Duration) time.Duration {
	return r.quickestIn(now.Add(-while), now)
}

// quickestIn returns the quickest round trip between two times, zero if there
// was none.
func (r *pictureRate) quickestIn(from, to time.Time) (quickest time.Duration) {
	for _, t := range r.trips {
		if !t.at.Before(from) && !t.at.After(to) && (quickest == 0 || t.rtt < quickest) {
			quickest = t.rtt
		}
	}
	return quickest
}

// fullFor is how long bytes must have waited on the way before a road that is
// kept full counts as full. The first picture of a stream waits behind them, so
// before that comes a first sign is enough, though a single packet that was late
// gives one as well. So the road is looked at again soon (fillPauseShort).
func (r *pictureRate) fullFor(l kongproto.LinkReading) time.Duration {
	if r.pictures == 0 {
		return fillLook
	}
	return max(l.RTT/2, 40*time.Millisecond)
}

// piled reports whether bytes already wait on the way: the quickest round
// trip of the last moment took longer than before the road was kept full.
func (r *pictureRate) piled(now time.Time) bool {
	usual, late := r.usualTrip(now)
	moment := max(usual, 60*time.Millisecond)
	if r.pictures == 0 {
		moment = 2 * fillLook
	}
	return r.quickest(now, moment) > usual+late
}
