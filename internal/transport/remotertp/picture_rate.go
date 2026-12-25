package remotertp

import (
	"time"

	"kong/internal/kongproto"
)

const (
	// pictureRateMin is the least a stream asks its encoder for. A road that
	// carries less gets fewer pictures.
	pictureRateMin = 600_000
	// pictureRateMax bounds a stream on a road without limits, and
	// pictureRateRelayMax one that passes a relay, which others share.
	pictureRateMax      = 60_000_000
	pictureRateRelayMax = 12_000_000
	// relayOnWay is how many bytes a stream has on their way through a relay at
	// most. That carries the link over TCP, where one lost packet holds up all
	// behind it for a round trip, so the more there are, the more often and the
	// more pictures stand still, until the relay has no room for them and drops
	// hundreds at once. On 2026-12-26 a relay 233 ms away carried 16 Mbit/s. With 11
	// on it 95% of the pictures were newer than 320 ms and none came for 8% of the
	// time, with 5 newer than 210 ms and 2%.
	relayOnWay = 150_000
	// relayLeast is what a relay gets however far away it is.
	relayLeast = 3_000_000
	// fullSizeRate is what pictures of full size need.
	fullSizeRate = 1_500_000

	// usable is the part of what its road carries that a stream uses. What fills
	// a road to the brim waits on it.
	usable = 0.85
	// belowFull is the part of what got through when it last found the road full
	// that a stream uses until the next look.
	belowFull = 0.9

	// roadFullAfter is how long bytes wait in the link without a break
	// before the road counts as full: a single large picture passes sooner.
	roadFullAfter = 100 * time.Millisecond
	// carriedOver is how far back the rate that leaves a full link is
	// measured.
	carriedOver = 250 * time.Millisecond
	// waitingNothing is the most a link holds between two packets, bytes
	// that say nothing about the road.
	waitingNothing = 1500
	// tripsKept is how far back the quickest round trip stands for the road
	// with nothing waiting on it, and tripStep for how long one counts.
	tripsKept = 10 * time.Second
	tripStep  = 25 * time.Millisecond
	// justNow is how far back round trips tell how the road is at the moment.
	justNow = 250 * time.Millisecond
	// leftKept is how far back it is known what had left the link, longer
	// than bytes wait on any road that is still of use.
	leftKept = 3 * time.Second
	// staysOnWay is how much of a queue that grows on the way is left there
	// while the pictures wait for it: a road that runs dry shows nothing.
	staysOnWay = 60 * time.Millisecond
	// silentAfter is how long nothing may leave the link while bytes wait
	// before that is a silence, which says nothing of what the road carries.
	silentAfter = 60 * time.Millisecond
)

// ClampBitrate returns a rate an encoder can work at.
func ClampBitrate(bps int) int { return min(max(bps, pictureRateMin), pictureRateMax) }

// pictureRate sets how many bits per second a stream puts on its link, for
// the pictures and all that goes with them.
//
// The link measures what its road carries, so the rate follows the link, and
// when the pictures could use more than the link has seen, the road is kept
// full for a moment to find out (roadFill). Between two such looks the stream
// notices by itself when the road carries less: bytes wait in the link, round
// trips grow because bytes wait on the way, or packets get lost where hardly any
// can wait. The rate then goes just below what still gets through, and stays
// there until the next look.
//
// A rate that is too high for a moment costs pictures per second and not
// delay, because the sender keeps the encoder waiting while pictures do.
type pictureRate struct {
	rate  float64 // bit/s
	most  float64 // what pictures of this size can use
	relay bool
	short time.Duration // the quickest round trip of this road, see relayOnWay
	road  string
	onIt  time.Time // when the link took this road
	fills bool      // the link can keep its road full

	spell []spellMark // since bytes began to wait in the link
	left  []leftMark  // what had left the link over the last leftKept
	came  []cameMark  // and what of it had arrived, over the last second
	usage []usageMark // the last second
	trips []roundTrip // the last tripsKept
	links []linkMark  // what the link said over the last second
	loss  roadLoss    // over the last 15 s

	pictures  int64 // bytes of pictures so far
	filling   roadFill
	knee      float64 // bit/s this stream had when it last found the road full; zero for never
	guess     bool    // the road may carry more: the stream used little, or a look ended at a first sign
	owed      float64 // bytes of this stream the road has yet to take, by what it carries
	cutAt     time.Time
	movedOn   time.Time     // when bytes last left the link
	checkedAt time.Time     // when the link last let less out on purpose
	answered  time.Duration // the round trip of the last packet that was answered
	swelledAt time.Time     // when the queue on the way last grew fast
	swellFrom time.Time     // and since when it has
	lateSince time.Time     // when round trips became longer
	lateCuts  int           // cuts for that which did not shorten them
	carries   float64       // bit/s the road has for this stream, by the last look; zero while nobody knows
}

// linkMark is what the link said about its road.
type linkMark struct {
	at        time.Time
	bandwidth int64
	window    int64
}

// spellMark is how many bytes had left the link, and what it let be on the
// way.
type spellMark struct {
	at     time.Time
	left   int64
	window int64
}

// leftMark is how many bytes had left the link: all of them, those of streams,
// and those of this one.
type leftMark struct {
	at                time.Time
	all, streams, own float64
}

// cameMark is how many bytes had arrived or got lost, and how many had got lost.
type cameMark struct {
	leftMark
	lost uint64
}

// usageMark is how many bytes all streams, this stream and its pictures
// alone had put on the link, and how many of any kind had left it.
type usageMark struct {
	at                 time.Time
	all, own, pictures int64
	sent               uint64
}

type roundTrip struct {
	at  time.Time
	rtt time.Duration
}

// startPictureRate returns the rate a stream begins with: what the link has
// already measured, or a guess from the length of the road.
func startPictureRate(l kongproto.LinkReading) float64 {
	guess := 12_000_000.0
	switch {
	case l.Relay:
		guess = 2_500_000
	case l.RTT >= 120*time.Millisecond:
		guess = 3_000_000
	case l.RTT >= 60*time.Millisecond:
		guess = 4_000_000
	case l.RTT >= 30*time.Millisecond:
		guess = 6_000_000
	}
	return max(guess, 0.9*float64(l.Bandwidth))
}

func newPictureRate(l kongproto.LinkReading, fills bool, now time.Time) *pictureRate {
	r := &pictureRate{most: pictureRateMax, relay: l.Relay, short: l.RTT, road: l.Road, onIt: now, fills: fills}
	r.move(startPictureRate(l))
	return r
}

// limit returns the most a stream uses on this road.
func (r *pictureRate) limit() float64 {
	if !r.relay {
		return r.most
	}
	return min(r.most, pictureRateRelayMax, max(relayLeast, relayOnWay*8/max(r.short, time.Millisecond).Seconds()))
}

func (r *pictureRate) move(rate float64) { r.rate = min(max(rate, pictureRateMin), r.limit()) }

// room returns what the link has seen its road carry, without what the other
// streams use and with some to spare.
func (r *pictureRate) room(l kongproto.LinkReading) float64 {
	all, own, _ := r.used()
	return usable*float64(l.Bandwidth) - (all - own)
}

// known returns this stream's share of what the link says its road carries, on
// a road that is full.
func (r *pictureRate) known(l kongproto.LinkReading) float64 {
	return usable * float64(l.Bandwidth) * r.share()
}

// ceiling is how far the rate may go now.
func (r *pictureRate) ceiling(l kongproto.LinkReading) float64 {
	if r.knee > 0 {
		return min(r.room(l), belowFull*r.knee)
	}
	return r.room(l)
}

// fit bounds the rate by what pictures of this size can use: beyond about a
// tenth of a bit per pixel a screen does not look better.
func (r *pictureRate) fit(width, height, fps int) {
	if width <= 0 || height <= 0 || fps <= 0 {
		return
	}
	r.most = min(max(float64(width*height*fps)/10, 8_000_000), pictureRateMax)
	r.move(r.rate)
}

// observe takes one reading of the link, with the bytes this stream and its
// pictures have put on it. It is called before a picture goes to the link and
// while one waits, so bytes that wait at two readings in a row have waited
// all the time between them.
func (r *pictureRate) observe(now time.Time, l kongproto.LinkReading, own, pictures int64) {
	if l.Road != r.road || l.Relay != r.relay {
		r.changeRoad(now, l)
	}
	r.pictures = pictures
	n := len(r.usage)
	news := l.RTT != r.answered || n == 0 || l.SentBytes != r.usage[n-1].sent
	r.noteSpell(now, l)
	r.noteArrival(now, l, own)
	r.usage = append(r.usage, usageMark{now, int64(l.Handed), own, pictures, l.SentBytes})
	r.usage = since(r.usage, now.Add(-time.Second), func(m usageMark) time.Time { return m.at })
	r.links = append(r.links, linkMark{now, l.Bandwidth, l.Window})
	r.links = since(r.links, now.Add(-time.Second), func(m linkMark) time.Time { return m.at })
	if news {
		r.noteRoundTrip(now, l.RTT)
		r.short, _ = r.roundTrips(now)
	}
	if r.checking(l) {
		r.checkedAt = now
	}

	r.fill(now, l)
	r.loss.observe(now, l, r.filling.settling(now))
	if r.swells() {
		if !r.swelled(now) {
			r.swellFrom = r.trips[len(r.trips)-2].at
		}
		r.swelledAt = now
	}
	switch {
	case r.slower(l):
		r.knee, r.guess = 0, false
		r.cut(now, r.known(l))
	case r.late(now), r.drops(now) > 0:
		r.ease(now, l)
	case r.waits(now) && now.Sub(r.checkedAt) >= carriedOver && !r.opening(now, l):
		// Too much waits in the link, and nothing but its road holds it up.
		if known := r.known(l); known < r.rate && now.Sub(r.cutAt) >= max(l.RTT, 150*time.Millisecond) {
			r.cut(now, known)
		}
	default:
		r.lateSince, r.lateCuts = time.Time{}, 0
		r.move(max(r.rate, r.ceiling(l)))
	}
	r.owe(l)
	r.carries = 0
	if seenFull(l) && !r.guess {
		r.carries = max(r.room(l), 1)
	}
}

// thin returns what the road carries in bit/s when a look has shown that this is too
// little for pictures of full size. It returns zero when it is enough, while nobody
// knows, and when the stream does not need it. A road on which next to nothing gets
// through cannot be looked at. The link notices that, since it sees how the others do.
func (r *pictureRate) thin(now time.Time) int64 {
	if r.carries == 0 || r.carries >= fullSizeRate || now.Sub(r.usage[len(r.usage)-1].at) > time.Second {
		return 0
	}
	if _, own, _ := r.used(); own < 0.6*r.rate {
		return 0
	}
	return int64(r.carries)
}

// noteSpell follows what leaves the link while bytes wait in it.
func (r *pictureRate) noteSpell(now time.Time, l kongproto.LinkReading) {
	left := int64(l.Handed) - l.Waiting
	n := len(r.spell)
	switch {
	case l.Waiting <= waitingNothing:
		r.spell = r.spell[:0]
		r.movedOn = now
	case n == 0 || left > r.spell[n-1].left:
		if n > 0 && now.Sub(r.movedOn) >= silentAfter {
			// The road is back after a silence, and is measured from here on.
			r.spell = r.spell[:0]
		}
		r.movedOn = now
	case now.Sub(r.movedOn) >= silentAfter:
		return
	}
	r.spell = append(r.spell, spellMark{now, left, l.Window})
	r.spell = since(r.spell, now.Add(-2*carriedOver), func(m spellMark) time.Time { return m.at })
}

// noteArrival follows what leaves the link and what arrives. A packet that is
// answered now had left one round trip before, and so had all before it.
func (r *pictureRate) noteArrival(now time.Time, l kongproto.LinkReading, own int64) {
	if n := len(r.left); n == 0 || now.Sub(r.left[n-1].at) >= roadLook {
		waits := float64(l.Waiting)
		r.left = append(r.left, leftMark{now, float64(l.SentBytes), float64(l.Handed) - waits, float64(own) - waits*r.share()})
		r.left = since(r.left, now.Add(-leftKept), func(m leftMark) time.Time { return m.at })
	}
	if l.RTT == r.answered {
		return // nothing has been answered since
	}
	r.answered = l.RTT
	if arrived, known := r.leftBy(now.Add(-l.RTT)); known {
		arrived.at = now
		r.came = append(r.came, cameMark{arrived, l.LostBytes})
		r.came = since(r.came, now.Add(-time.Second), func(m cameMark) time.Time { return m.at })
	}
}

// leftBy returns what had left the link at a time.
func (r *pictureRate) leftBy(at time.Time) (leftMark, bool) {
	for i := len(r.left) - 1; i >= 0; i-- {
		m := r.left[i]
		if m.at.After(at) {
			continue
		}
		if i < len(r.left)-1 {
			next := r.left[i+1]
			part := at.Sub(m.at).Seconds() / next.at.Sub(m.at).Seconds()
			m.all += part * (next.all - m.all)
			m.streams += part * (next.streams - m.streams)
			m.own += part * (next.own - m.own)
		}
		return m, true
	}
	return leftMark{}, false
}

// waits reports whether bytes have waited in the link for a while.
func (r *pictureRate) waits(now time.Time) bool {
	return len(r.spell) > 1 && now.Sub(r.spell[0].at) >= roadFullAfter
}

// checking reports whether the link lets out less than the road carries for a
// moment, to find out how long the road is: its window shrinks and what it
// knows of the road does not.
func (r *pictureRate) checking(l kongproto.LinkReading) bool {
	for _, m := range r.links {
		if float64(l.Window) < 0.7*float64(m.window) && float64(l.Bandwidth) >= 0.9*float64(m.bandwidth) {
			return true
		}
	}
	return false
}

// since drops the marks before the last one that is as old as from.
func since[T any](marks []T, from time.Time, at func(T) time.Time) []T {
	cut := 0
	for cut+1 < len(marks) && !at(marks[cut+1]).After(from) {
		cut++
	}
	if cut == 0 {
		return marks
	}
	return append(marks[:0], marks[cut:]...)
}

// carried returns the rate at which bytes leave the link while others wait
// behind them.
func (r *pictureRate) carried() (float64, bool) {
	if len(r.spell) < 2 {
		return 0, false
	}
	last := r.spell[len(r.spell)-1]
	first := r.spell[0]
	for _, m := range r.spell {
		if last.at.Sub(m.at) < carriedOver {
			break
		}
		first = m
	}
	span := last.at.Sub(first.at)
	if span < 20*time.Millisecond {
		return 0, false
	}
	return float64(last.left-first.left) * 8 / span.Seconds(), true
}

// leaves returns the rate at which what waits here and in the link leaves for
// good.
func (r *pictureRate) leaves(l kongproto.LinkReading) float64 {
	leaves := max(r.rate, float64(l.Bandwidth))
	if n := len(r.spell); n > 1 && r.spell[n-1].at.Sub(r.spell[0].at) >= 50*time.Millisecond {
		if carried, ok := r.carried(); ok {
			leaves = max(carried, 100_000)
		}
	}
	if r.knee > 0 {
		leaves = min(leaves, r.knee)
	}
	return leaves
}

// owe follows how much the road still has to take of what went out. A link that
// has just begun, or believes in more than its road carries, lets all of it out at
// once, and where little can wait on the way most of that gets lost. What the link
// believes at the moment is no measure for that: it may fall with every packet that
// gets lost, and never rise again when no more than that goes out.
func (r *pictureRate) owe(l kongproto.LinkReading) {
	carries := r.knee
	if carries == 0 && seenFull(l) {
		carries = max(float64(l.Full), r.rate)
	}
	n := len(r.usage)
	if carries == 0 || n < 2 {
		r.owed = 0
		return
	}
	before, now := r.usage[n-2], r.usage[n-1]
	r.owed = max(0, r.owed-carries/8*now.at.Sub(before.at).Seconds()) + float64(now.own-before.own)
}

// waiting returns how many bytes leave before anything else can.
func (r *pictureRate) waiting(l kongproto.LinkReading) int64 { return max(l.Waiting, int64(r.owed)) }

// ahead returns how many more bytes the link may get now. The rest waits in the
// sender, where sound and repeated packets still pass it.
func (r *pictureRate) ahead(l kongproto.LinkReading) int64 {
	return max(int64(r.leaves(l)/8*linkAhead.Seconds()), linkAheadMin) - r.waiting(l)
}

// used returns the rates at which all streams, this stream and its pictures
// put bytes on the link over the last second.
func (r *pictureRate) used() (all, own, pictures float64) {
	if len(r.usage) < 2 {
		return 0, 0, 0
	}
	first, last := r.usage[0], r.usage[len(r.usage)-1]
	span := last.at.Sub(first.at)
	if span < 50*time.Millisecond {
		return 0, 0, 0
	}
	per := 8 / span.Seconds()
	return float64(last.all-first.all) * per, float64(last.own-first.own) * per, float64(last.pictures-first.pictures) * per
}

// others returns the rate at which other streams put bytes on the link.
func (r *pictureRate) others() float64 {
	all, own, _ := r.used()
	return max(0, all-own)
}

// share returns the part of what all streams put on the link that belongs to
// this one.
func (r *pictureRate) share() float64 {
	if all, own, _ := r.used(); all > 0 {
		return min(1, own/all)
	}
	return 1
}

// cut lowers the rate on a road that carries less than the stream used. It has
// no say in when the road is looked at next: where packets get lost a link may
// lower what it knows every second or two, and nothing but a look raises it.
func (r *pictureRate) cut(now time.Time, rate float64) {
	r.cutAt = now
	r.move(rate)
}

// slower reports whether the link has just found out that its road carries much
// less than a moment ago.
func (r *pictureRate) slower(l kongproto.LinkReading) bool {
	return l.Bandwidth > 0 && float64(l.Bandwidth) <= 0.7*float64(r.links[0].bandwidth) && r.known(l) < r.rate
}

// ease handles bytes that wait on the way or get lost there, which the link may
// know nothing of: less goes out until that is over.
func (r *pictureRate) ease(now time.Time, l kongproto.LinkReading) {
	if r.lateSince.IsZero() {
		r.lateSince = now
	}
	_, recent := r.roundTrips(now)
	longer := r.longer(now, arrivesOver)
	held := r.swelled(now)
	drops := r.drops(now)
	while := drops
	if drops == 0 {
		while = min(max(arrivesOver, now.Sub(r.lateSince)+arrivesOver/2), time.Second)
	}
	came := r.arrives(now, while)
	if now.Sub(r.filling.paceAt) < time.Second+recent {
		// The packets of nothing arrived instead of pictures.
		came.own += came.all - came.streams
		came.streams = came.all
	}
	// A file that uses the same link fills whatever the streams leave, and its
	// bytes are the ones that wait on the way.
	alone := came.streams > 0.6*came.all
	_, own, _ := r.used()
	slowly := r.longer(now, 4*arrivesOver) >= 0.03
	if alone && (longer >= 0.15 || held || slowly || came.lost >= r.loss.share()+dropPart/2) {
		// More waits than a moment ago, or would if the pictures did not wait
		// here, or it finds no room any more: what arrives is all the road
		// carries. A link may go on believing in what it carried before for many
		// seconds.
		r.lateCuts = 0
		went := came.own / (1 - came.lost) / (1 - longer)
		if soon := r.knee == 0 && drops == 0 && now.Sub(r.lateSince) < 2*arrivesOver; went < 0.5*r.rate && (soon || came.own < 0.5*came.streams) {
			// Little of it comes from this stream, so it may be someone else who
			// fills the road.
			return
		}
		if now.Sub(r.cutAt) >= arrivesOver/3 {
			r.guess = r.fills && (r.guess || went < 0.5*r.rate)
			r.full(now, came.own)
		}
		return
	}
	if now.Sub(r.cutAt) < max(2*l.RTT, 300*time.Millisecond) {
		return
	}
	if own < 0.8*r.rate && now.Sub(r.lateSince) < max(4*l.RTT, time.Second) {
		// The stream uses less than its rate, so this is one large picture on
		// its way, or someone else, and passes.
		return
	}
	if r.lateCuts >= 3 {
		// Less did not help, so the road itself is longer now.
		r.trips = r.trips[:0]
		r.lateCuts = 0
		return
	}
	r.lateCuts++
	r.cutAt = now
	if own < 0.5*r.rate || !alone {
		return // it is not this stream that fills the road
	}
	r.full(now, min(own, r.rate))
}

// full has the stream use a little less than it had when it found the road full.
// It may have used next to nothing while someone else filled the road, and a page
// that comes after that would take seconds at such a rate.
func (r *pictureRate) full(now time.Time, had float64) {
	r.knee = max(had, pictureRateMin)
	r.cut(now, min(r.rate, belowFull*r.knee))
}

// arrivesOver is the least time from which something can be said of what
// arrives.
const arrivesOver = 300 * time.Millisecond

// arrived is what gets through in bit/s, all of it, the part of streams and that
// of this one, and which part gets lost.
type arrived struct {
	all, streams, own float64
	lost              float64
}

// arrives returns what has arrived over a while, nothing when that is not known.
func (r *pictureRate) arrives(now time.Time, while time.Duration) (came arrived) {
	for _, first := range r.came {
		if now.Sub(first.at) <= while {
			return first.until(r.came[len(r.came)-1])
		}
	}
	return came
}

// until returns what has arrived between two marks.
func (first cameMark) until(last cameMark) (came arrived) {
	span, all := last.at.Sub(first.at), last.all-first.all
	if span <= 0 || all <= 0 {
		return came
	}
	lost := min(1, float64(last.lost-first.lost)/all)
	per := (1 - lost) * 8 / span.Seconds()
	return arrived{per * all, per * (last.streams - first.streams), per * (last.own - first.own), lost}
}

const (
	// dropSteps is in how many moments in a row a road must lose dropPart more
	// than it usually does before it counts as one that has no room for what goes
	// out. Such a moment takes dropStep, or as long as dropPackets need.
	dropSteps   = 3
	dropStep    = 50 * time.Millisecond
	dropPackets = 20
	dropPart    = 0.4
)

// drops returns for how long at least the road has lost much more than usual,
// evenly, and zero when it does not. Where hardly anything can wait, that is all
// that shows when a road carries less. One that is silent for a moment loses
// everything at once instead.
func (r *pictureRate) drops(now time.Time) (while time.Duration) {
	i := len(r.came) - 1
	if i < 0 {
		return 0
	}
	for range dropSteps {
		last := r.came[i]
		for i--; i >= 0; i-- {
			if first := r.came[i]; last.at.Sub(first.at) >= dropStep && last.all-first.all >= dropPackets*1200 {
				break
			}
		}
		// What had left before the last cut says nothing about the rate since then.
		if i < 0 || r.came[i].until(last).lost < r.loss.share()+dropPart || r.came[i].at.Sub(r.cutAt) < r.answered {
			return 0
		}
		while = now.Sub(r.came[i].at)
	}
	return while
}

// unanswered reports whether answers may still come to what had reached the link
// by a time.
func (r *pictureRate) unanswered(now, sent time.Time) bool {
	return now.Sub(sent) < min(r.answered+60*time.Millisecond, leftKept)
}

// longer returns how much longer the way has become over a while, as a part of
// that time. Bytes that pile up make it longer bit by bit. Another way through
// the network does so at once, and that does not count.
func (r *pictureRate) longer(now time.Time, over time.Duration) float64 {
	trip := func(ago time.Duration) time.Duration { return r.quickestIn(now.Add(-ago-over/3), now.Add(-ago)) }
	before, between, after := trip(over), trip(over/2), trip(0)
	change := after - before
	if before == 0 || between == 0 || change == 0 || (between-before)*4/change < 1 || (after-between)*4/change < 1 {
		return 0
	}
	return min(change.Seconds()/over.Seconds(), 0.95)
}

// swells reports whether the queue on the way grows fast: a round trip after the
// other takes clearly longer. That shows after a few packets, long before anybody
// can say what the road carries now (ease).
func (r *pictureRate) swells() bool {
	n := len(r.trips)
	if n < 3 {
		return false
	}
	a, b, c := r.trips[n-3], r.trips[n-2], r.trips[n-1]
	const least = tripStep / 3
	return b.rtt >= a.rtt+least && c.rtt >= b.rtt+least
}

// swelled reports whether that was so a moment ago. What then piled up needs a
// while to leave, and ease a while to learn from it.
func (r *pictureRate) swelled(now time.Time) bool { return now.Sub(r.swelledAt) < 2*arrivesOver }

// behind returns how long the pictures should wait for what is on the way, on
// a road that carries less than its link believes. A link that knows its road
// lets no more out than that takes; until it does, they have to wait here.
func (r *pictureRate) behind(now time.Time) time.Duration {
	if len(r.trips) == 0 {
		return 0
	}
	base, recent := r.roundTrips(now)
	carries, stays := r.knee, time.Duration(0)
	if r.swelled(now) {
		// What has arrived since then is what the road carries now.
		if own := r.arrives(now, min(now.Sub(r.swellFrom), time.Second)).own; carries == 0 || own < carries {
			carries = own
		}
		stays, recent = staysOnWay, r.trips[len(r.trips)-1].rtt
	} else if carries == 0 || !r.late(now) {
		return 0
	}
	there, known := r.leftBy(now.Add(-recent))
	left, _ := r.leftBy(now)
	onWay := (left.own - there.own) * 8
	switch {
	case !known || onWay < 1:
		return 0
	case carries == 0:
		return arrivesOver // nothing has arrived yet, so nobody can say
	}
	takes := time.Duration(onWay / carries * float64(time.Second))
	return max(0, takes-base-stays)
}

// opening reports whether the link let clearly more be on the way over the
// last round trip, as it does on a road it has just begun to use. The first
// packets there take a round trip to be answered, and the link opens after that.
func (r *pictureRate) opening(now time.Time, l kongproto.LinkReading) bool {
	if now.Sub(r.onIt) < 2*l.RTT+carriedOver {
		return true
	}
	before := r.spell[0]
	for _, m := range r.spell {
		if now.Sub(m.at) < max(l.RTT, carriedOver) {
			break
		}
		before = m
	}
	return float64(l.Window) > 1.15*float64(before.window)
}

func (r *pictureRate) noteRoundTrip(now time.Time, rtt time.Duration) {
	if rtt <= 0 {
		return
	}
	if n := len(r.trips); n > 0 && now.Sub(r.trips[n-1].at) < tripStep {
		r.trips[n-1].rtt = min(r.trips[n-1].rtt, rtt)
		return
	}
	r.trips = append(r.trips, roundTrip{now, rtt})
	r.trips = since(r.trips, now.Add(-tripsKept), func(t roundTrip) time.Time { return t.at })
}

// roundTrips returns the quickest round trip of the last while, the road with
// nothing waiting on it, and that of the last moments, or the newest one when
// nothing has been answered in them: pictures that wait here bring no answers.
func (r *pictureRate) roundTrips(now time.Time) (base, recent time.Duration) {
	base, recent = r.quickest(now, tripsKept+time.Second), r.quickest(now, justNow)
	if n := len(r.trips); n > 0 && recent == 0 && now.Sub(r.trips[n-1].at) < time.Second {
		recent = r.trips[n-1].rtt
	}
	return base, recent
}

// late reports whether even the quickest round trip of the last moments took
// clearly longer than the road does when it is empty: something waits on the
// way, and more would only wait behind it.
func (r *pictureRate) late(now time.Time) bool {
	base, recent := r.roundTrips(now)
	return recent > base+max(30*time.Millisecond, base/4)
}

// changeRoad starts over on another road: how long the one before was and what
// it carried says nothing about this one.
func (r *pictureRate) changeRoad(now time.Time, l kongproto.LinkReading) {
	r.relay, r.short, r.road, r.onIt = l.Relay, l.RTT, l.Road, now
	r.spell = r.spell[:0]
	r.left = r.left[:0]
	r.came = r.came[:0]
	r.trips = r.trips[:0]
	r.links = r.links[:0]
	r.knee, r.guess = 0, false
	r.lateCuts = 0
	r.swelledAt = time.Time{}
	r.filling = roadFill{}
	if start := startPictureRate(l); l.Relay {
		r.move(start)
	} else {
		r.move(max(r.rate, start))
	}
}

// eased reports whether the rate was cut in the last two seconds.
func (r *pictureRate) eased(now time.Time) bool {
	return !r.cutAt.IsZero() && now.Sub(r.cutAt) < 2*time.Second
}

// forPictures returns what the encoder may use: the rate without the parts
// that sound, parity and repeats take.
func (r *pictureRate) forPictures() float64 {
	_, own, pictures := r.used()
	return max(r.rate-max(0, own-pictures), pictureRateMin)
}

// roadLoss follows how many packets a road loses.
type roadLoss struct {
	marks   []lossMark
	skipped bool
}

type lossMark struct {
	at         time.Time
	sent, lost uint64
}

// observe takes one reading of the link. While skip is set the road is kept
// full on purpose, and what it drops then says nothing about it.
func (p *roadLoss) observe(now time.Time, l kongproto.LinkReading, skip bool) {
	if n := len(p.marks); n > 0 && (l.Sent < p.marks[n-1].sent || l.Lost < p.marks[n-1].lost) {
		p.marks = p.marks[:0] // the link connected again
	}
	n := len(p.marks)
	if skip {
		p.skipped = p.skipped || n > 0
		return
	}
	if p.skipped {
		p.skipped = false
		sent, lost := l.Sent-p.marks[n-1].sent, l.Lost-p.marks[n-1].lost
		for i := range p.marks {
			p.marks[i].sent += sent
			p.marks[i].lost += lost
		}
	}
	if n > 0 && now.Sub(p.marks[n-1].at) < 250*time.Millisecond {
		return
	}
	p.marks = append(p.marks, lossMark{now, l.Sent, l.Lost})
	p.marks = since(p.marks, now.Add(-15*time.Second), func(m lossMark) time.Time { return m.at })
}

// share returns the lost part of the packets of the last seconds, 0 to 1.
func (p *roadLoss) share() float64 {
	if len(p.marks) < 2 {
		return 0
	}
	first, last := p.marks[0], p.marks[len(p.marks)-1]
	sent := last.sent - first.sent
	if sent < 50 {
		return 0
	}
	return min(1, float64(last.lost-first.lost)/float64(sent))
}

// StreamLimits is what the encoder of a stream may use now.
type StreamLimits struct {
	BitrateBps int
	MaxFPS     int
	Scale      float64
	// State names the road for people: "normal", "random_loss" for one that
	// loses packets, "congested" for one that carries less than it did.
	State string
}

// pictureQuality picks how many pictures per second, and of what size, a
// rate is good for. A new size costs a full picture and is easily seen, so it
// comes only when the rate stays where it is.
type pictureQuality struct {
	scale     float64
	fps       int
	lessSince time.Time
	moreSince time.Time
}

func qualityFor(bps float64) (scale float64, fps int) {
	switch {
	case bps >= 3_000_000:
		return 1, 60
	case bps >= fullSizeRate:
		return 1, 45
	case bps >= 900_000:
		return 0.75, 30
	default:
		return 0.55, 20
	}
}

func newPictureQuality(bps float64) pictureQuality {
	scale, fps := qualityFor(bps)
	return pictureQuality{scale: scale, fps: fps}
}

func (q *pictureQuality) follow(now time.Time, bps float64) {
	lowScale, lowFPS := qualityFor(bps)
	highScale, highFPS := qualityFor(bps / 1.3)
	switch {
	case lowScale < q.scale || lowFPS < q.fps:
		q.moreSince = time.Time{}
		if q.lessSince.IsZero() {
			q.lessSince = now
		}
		if now.Sub(q.lessSince) >= 2*time.Second {
			q.scale, q.fps, q.lessSince = lowScale, lowFPS, time.Time{}
		}
	case highScale > q.scale || highFPS > q.fps:
		q.lessSince = time.Time{}
		if q.moreSince.IsZero() {
			q.moreSince = now
		}
		if wait := 5 * time.Second; now.Sub(q.moreSince) >= wait || (highScale == q.scale && now.Sub(q.moreSince) >= wait/2) {
			q.scale, q.fps, q.moreSince = highScale, highFPS, time.Time{}
		}
	default:
		q.lessSince, q.moreSince = time.Time{}, time.Time{}
	}
}
