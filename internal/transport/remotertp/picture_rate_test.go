package remotertp

import (
	"testing"
	"time"

	"kong/internal/kongproto"
)

// rateDrive feeds a rate with what a link reports, on a clock of its own.
type rateDrive struct {
	r             *pictureRate
	now           time.Time
	link          kongproto.LinkReading
	own, pictures int64
	others        float64 // bit/s other streams put on the link
	files         float64 // bit/s of anything else on it
	nothing       int64   // bit/s that keep the road busy
}

func newRateDrive(link kongproto.LinkReading, fills bool) *rateDrive {
	d := &rateDrive{now: time.Unix(1_700_000_000, 0), link: link}
	d.r = newPictureRate(link, fills, d.now)
	return d
}

// pass lets time go by, in which the stream uses a part of its rate.
func (d *rateDrive) pass(t time.Duration, use float64) {
	const step = 10 * time.Millisecond
	for end := d.now.Add(t); d.now.Before(end); {
		d.now = d.now.Add(step)
		mine := int64(d.r.rate * use / 8 * step.Seconds())
		rest := int64(d.others / 8 * step.Seconds())
		d.own += mine
		d.pictures += mine
		d.link.Handed += uint64(mine + rest)
		d.link.Sent += uint64((mine+rest)/1200 + 1)
		d.link.SentBytes += uint64(mine + rest + int64(d.files/8*step.Seconds()) + 60) // there is always a small one
		link := d.link
		link.RTT += time.Duration(d.link.Sent%7) * time.Microsecond // no two answers take the same time
		d.r.observe(d.now, link, d.own, d.pictures)
	}
}

func (d *rateDrive) want(t *testing.T, what string, low, high float64) {
	t.Helper()
	if d.r.rate < low || d.r.rate > high {
		t.Fatalf("%s: rate %.2f Mbit/s, want %.2f to %.2f", what, d.r.rate/1e6, low/1e6, high/1e6)
	}
}

// settled returns a stream that has got used to its road.
func settled(mbits float64, rtt time.Duration) *rateDrive {
	d := newRateDrive(road(5, rtt), false)
	d.link.Bandwidth = int64(mbits * 1e6)
	d.pass(3*time.Second, 1)
	return d
}

func road(mbits float64, rtt time.Duration) kongproto.LinkReading {
	return kongproto.LinkReading{Bandwidth: int64(mbits * 1e6), Window: 500_000, RTT: rtt}
}

func TestPictureRateBeginsWithWhatIsKnown(t *testing.T) {
	relay := road(1, 60*time.Millisecond)
	relay.Relay = true
	for _, c := range []struct {
		what string
		link kongproto.LinkReading
		want float64
	}{
		{"a short road nothing is known of", road(0.1, 2*time.Millisecond), 12e6},
		{"a long one", road(0.1, 90*time.Millisecond), 4e6},
		{"a very long one", road(0.1, 200*time.Millisecond), 3e6},
		{"one that has carried more", road(30, 90*time.Millisecond), 27e6},
		{"a relay", relay, 2.5e6},
	} {
		if got := newPictureRate(c.link, false, time.Time{}).rate; got != c.want {
			t.Errorf("%s: %.1f Mbit/s, want %.1f", c.what, got/1e6, c.want/1e6)
		}
	}
}

func TestPictureRateFollowsTheLink(t *testing.T) {
	d := newRateDrive(road(5, 40*time.Millisecond), false)
	d.pass(2*time.Second, 1)
	d.link.Bandwidth = 40_000_000
	d.pass(2*time.Second, 1)
	d.want(t, "the link has found more room", 30e6, 34e6)

	d.link.Bandwidth = 6_000_000
	d.pass(10*time.Millisecond, 1)
	d.want(t, "the link has just found out that the road is slow", 4.5e6, 5.2e6)

	d.link.Bandwidth = 200_000_000
	d.pass(5*time.Second, 1)
	d.want(t, "a road without limits", pictureRateMax, pictureRateMax)
}

func TestPictureRateOfARelay(t *testing.T) {
	link := road(100, 40*time.Millisecond)
	link.Relay = true
	d := newRateDrive(link, false)
	d.pass(5*time.Second, 1)
	d.want(t, "a relay others share", pictureRateRelayMax, pictureRateRelayMax)
	d.link.Relay = false
	d.pass(5*time.Second, 1)
	d.want(t, "a road of its own", 50e6, pictureRateMax)
	d.link.Relay = true
	d.link.Bandwidth = 1_000_000
	d.pass(10*time.Millisecond, 1)
	d.want(t, "back on a relay", pictureRateMin, 2.5e6)
}

// The link takes a road that is twice as long. Nothing waits on it, although
// every round trip is longer than any before.
func TestPictureRateStartsOverOnAnotherRoad(t *testing.T) {
	near := road(5, 110*time.Millisecond)
	near.Relay, near.Road = true, "near"
	d := newRateDrive(near, false)
	d.pass(3*time.Second, 1)
	d.want(t, "the near relay", 4.2e6, 4.6e6)

	d.link.Road, d.link.RTT, d.link.Bandwidth = "far", 220*time.Millisecond, 8_000_000
	d.pass(5*time.Second, 1)
	d.want(t, "the far one, which carries more", 5.4e6, 5.5e6)
	if !d.r.cutAt.IsZero() {
		t.Fatal("the longer road was taken for one on which something waits")
	}
}

// The first packets on a road wait for the answers that open the link's window.
func TestPictureRateLetsANewRoadOpen(t *testing.T) {
	link := road(5, 200*time.Millisecond)
	link.Relay = true
	d := newRateDrive(link, false)
	d.pass(2*time.Second, 1)
	d.link.Road, d.link.Bandwidth, d.link.Window, d.link.Waiting = "new", 50_000, 40_000, 20_000
	d.pass(400*time.Millisecond, 1)
	d.want(t, "before the first answers", 2.5e6, 2.5e6)
	d.pass(500*time.Millisecond, 1)
	d.want(t, "a road that never opens", pictureRateMin, pictureRateMin)
}

func TestPictureRateTellsOfAThinRoad(t *testing.T) {
	link := road(2, 110*time.Millisecond)
	link.Relay, link.Full = true, 2_000_000
	d := newRateDrive(link, false)
	want := func(what string, low, high int64) {
		t.Helper()
		if got := d.r.thin(d.now); got < low || got > high {
			t.Fatalf("%s: carries %d bit/s, want %d to %d", what, got, low, high)
		}
	}
	d.pass(2*time.Second, 1)
	want("pictures of full size pass", 0, 0)
	d.link.Bandwidth = 900_000
	d.pass(time.Second, 1)
	want("nobody has looked at the road since", 0, 0)
	d.link.Full = 900_000
	d.pass(10*time.Millisecond, 1)
	want("a thin road", 765_000, 765_000)
	d.others = 200_000
	d.pass(time.Second, 1)
	want("others use a part of it", 560_000, 570_000)
	d.others = 0
	d.pass(2*time.Second, 0)
	want("a screen that stands still", 0, 0)
	d.pass(2*time.Second, 1)
	want("a moving one", 765_000, 765_000)
	d.r.guess = true
	d.pass(10*time.Millisecond, 1)
	want("the look ended at a first sign", 0, 0)
	d.r.guess = false
	d.pass(10*time.Millisecond, 1)
	d.now = d.now.Add(2 * time.Second)
	want("a screen without pictures", 0, 0)
}

// The more is on its way through a relay, the more pictures one lost packet holds up.
func TestPictureRateLeavesLittleOnTheWayThroughARelay(t *testing.T) {
	for _, c := range []struct {
		trip time.Duration
		want float64
	}{
		{30 * time.Millisecond, 12e6}, {120 * time.Millisecond, 10e6}, {240 * time.Millisecond, 5e6}, {800 * time.Millisecond, 3e6},
	} {
		link := road(100, c.trip)
		link.Relay = true
		d := newRateDrive(link, true)
		d.pass(2*time.Second, 1)
		d.want(t, c.trip.String()+" there and back", c.want*0.99, c.want)
		// What waits on the way for a moment makes the road no longer.
		d.link.RTT *= 3
		d.pass(time.Second, 0.5)
		if limit := d.r.limit(); limit < 0.99*c.want {
			t.Errorf("%v there and back: the limit falls to %.1f Mbit/s while something waits", c.trip, limit/1e6)
		}
	}
	// The first answer may have waited behind something.
	link := road(100, 900*time.Millisecond)
	link.Relay = true
	d := newRateDrive(link, true)
	d.pass(100*time.Millisecond, 1)
	d.link.RTT = 120 * time.Millisecond
	d.pass(2*time.Second, 1)
	d.want(t, "a relay whose first answer came late", 9.9e6, 10e6)

	d = newRateDrive(road(100, 240*time.Millisecond), true)
	d.pass(2*time.Second, 1)
	d.want(t, "a long road of its own", pictureRateMax, pictureRateMax)
}

func TestPictureRateFitsThePictures(t *testing.T) {
	d := newRateDrive(road(200, 5*time.Millisecond), false)
	d.r.fit(1920, 1080, 60)
	d.pass(5*time.Second, 1)
	d.want(t, "1920x1080 at 60", 12.4e6, 12.5e6)
	d.r.fit(640, 400, 60)
	d.want(t, "a small window", 8e6, 8e6)
	d.r.fit(3840, 2160, 60)
	d.pass(5*time.Second, 1)
	d.want(t, "3840x2160 at 60", 49e6, 50e6)
}

func TestPictureRateLeavesOthersTheirPart(t *testing.T) {
	d := newRateDrive(road(5, 20*time.Millisecond), false)
	d.others = 10e6
	d.pass(time.Second, 0.1)
	d.link.Bandwidth = 20_000_000
	d.pass(4*time.Second, 1)
	d.want(t, "10 of 20 Mbit/s are in use", 6.5e6, 12e6)
	d.others = 0
	d.pass(4*time.Second, 1)
	d.want(t, "the others are gone", 16.5e6, 17e6)
}

// A road that gets slower shows it by round trips, long before the link of a
// stream that leaves some of it free knows.
func TestPictureRateGoesDownWhenRoundTripsGrow(t *testing.T) {
	d := settled(20, 50*time.Millisecond)
	before := d.r.rate
	d.link.RTT = 150 * time.Millisecond
	d.pass(400*time.Millisecond, 1)
	if d.r.rate > 0.9*before {
		t.Fatalf("still %.1f of %.1f Mbit/s although everything waits on the way", d.r.rate/1e6, before/1e6)
	}
	low := d.r.rate
	d.link.RTT = 50 * time.Millisecond
	d.pass(3*time.Second, 1)
	if d.r.rate < low || d.r.rate > 0.91*before {
		t.Fatalf("%.1f Mbit/s once it is over, want %.1f to 90%% of the %.1f that were too much", d.r.rate/1e6, low/1e6, before/1e6)
	}
}

// Round trips can grow for other reasons than this stream.
func TestPictureRateStaysWhenOthersMakeRoundTripsGrow(t *testing.T) {
	d := settled(20, 50*time.Millisecond)
	before := d.r.rate
	d.link.RTT = 150 * time.Millisecond
	d.pass(3*time.Second, 0.1)
	if d.r.rate < before {
		t.Fatalf("%.1f of %.1f Mbit/s although the stream hardly used any", d.r.rate/1e6, before/1e6)
	}

	// A road that is longer from now on is no reason either, after a while.
	d = settled(20, 50*time.Millisecond)
	d.link.RTT = 150 * time.Millisecond
	d.pass(20*time.Second, 1)
	low := d.r.rate
	d.pass(10*time.Second, 1)
	if d.r.rate < low {
		t.Fatalf("the rate still falls (%.1f to %.1f Mbit/s) on a road that has become longer", low/1e6, d.r.rate/1e6)
	}
}

// The road has yet to get what still waits in the link, so nothing of that is on the
// way.
func TestWhatWaitsInTheLinkIsNotOnTheWay(t *testing.T) {
	d := settled(20, 50*time.Millisecond)
	d.link.RTT = 110 * time.Millisecond
	d.pass(260*time.Millisecond, 1)
	d.r.knee = 5e6
	before := d.r.behind(d.now)
	d.own, d.pictures = d.own+60_000, d.pictures+60_000
	d.link.Handed, d.link.Waiting = d.link.Handed+60_000, 60_000
	d.pass(10*time.Millisecond, 0)
	if b := d.r.behind(d.now); before == 0 || b > before {
		t.Fatalf("the road needs %v for what is on the way, and %v once something waits in the link", before, b)
	}
}

func TestPictureRateGoesDownWhenBytesWaitInTheLink(t *testing.T) {
	d := settled(20, 20*time.Millisecond)
	d.want(t, "before", 16.5e6, 17.1e6)
	// The link knows of less now, not of so little that it is a jump.
	d.link.Bandwidth = 15_000_000
	for range 15 {
		d.link.Waiting = min(d.link.Waiting+4_000, 60_000)
		d.pass(10*time.Millisecond, 1)
	}
	d.pass(300*time.Millisecond, 1)
	d.want(t, "bytes wait in the link", 11e6, 13e6)
}

func TestPictureRateIsNotMisledByASilence(t *testing.T) {
	d := settled(20, 20*time.Millisecond)
	before := d.r.rate
	// Nothing leaves the link for half a second: a radio that is away.
	waiting := int64(0)
	for range 50 {
		handed := d.link.Handed
		d.pass(10*time.Millisecond, 0.5)
		waiting += int64(d.link.Handed - handed)
		d.link.Waiting = waiting
	}
	if d.r.rate < before {
		t.Fatalf("%.1f of %.1f Mbit/s in a silence, which says nothing about the road", d.r.rate/1e6, before/1e6)
	}
	d.link.Waiting = 0
	d.pass(time.Second, 1)
	if d.r.rate < before {
		t.Fatalf("%.1f of %.1f Mbit/s after a silence", d.r.rate/1e6, before/1e6)
	}
}

// The last answer may have been a late one. While pictures wait here for that no
// other comes, so it counts for a while, but not for ever.
func TestAnAnswerCountsOnce(t *testing.T) {
	d := settled(20, 50*time.Millisecond)
	before := d.r.rate
	d.link.RTT = 150 * time.Millisecond
	for i := range 110 {
		d.now = d.now.Add(10 * time.Millisecond)
		d.r.observe(d.now, d.link, d.own, d.pictures)
		if i == 70 && !d.r.late(d.now) {
			t.Fatal("a road counts as empty because it has not been used since the last answer was late")
		}
	}
	if d.r.late(d.now) || d.r.rate < before {
		t.Fatalf("late: %v, %.1f of %.1f Mbit/s because of one answer a second ago", d.r.late(d.now), d.r.rate/1e6, before/1e6)
	}
}

func TestAQueueGrowsFastWhenEachRoundTripTakesLonger(t *testing.T) {
	for _, c := range []struct {
		trips []int // ms, one every 25 ms
		want  bool
	}{
		{[]int{50, 60}, false},
		{[]int{50, 60, 70}, true},
		{[]int{50, 50, 80}, false}, // one that is late
		{[]int{50, 80, 80}, false}, // a road that is longer now
		{[]int{50, 80, 70}, false},
		{[]int{50, 55, 60}, false}, // slowly
		{[]int{90, 50, 60, 70}, true},
	} {
		r := &pictureRate{}
		for i, ms := range c.trips {
			r.noteRoundTrip(time.Unix(1_700_000_000, 0).Add(time.Duration(i)*tripStep), time.Duration(ms)*time.Millisecond)
		}
		if got := r.swells(); got != c.want {
			t.Errorf("round trips of %v ms: a queue that grows fast: %v, want %v", c.trips, got, c.want)
		}
	}
}

// The link lets less out now and then, to find out how long the road is.
func TestPictureRateIsNotMisledByTheLinksOwnCheck(t *testing.T) {
	d := settled(20, 100*time.Millisecond)
	before := d.r.rate
	d.link.Window /= 2
	for range 20 {
		d.link.Waiting += 3_000
		d.pass(10*time.Millisecond, 1)
	}
	d.link.Window *= 2
	d.link.Waiting = 0
	d.pass(300*time.Millisecond, 1)
	if d.r.rate < before {
		t.Fatalf("%.1f of %.1f Mbit/s after the link has looked how long the road is", d.r.rate/1e6, before/1e6)
	}
}

func TestPictureRateWithoutWhatElseGoesAlong(t *testing.T) {
	d := newRateDrive(road(10, 20*time.Millisecond), false)
	d.pass(time.Second, 1)
	if got := d.r.forPictures(); got < 0.95*d.r.rate {
		t.Fatalf("%.2f of %.2f Mbit/s for pictures with nothing else on the way", got/1e6, d.r.rate/1e6)
	}
	for range 100 {
		d.own += 1250 // 1 Mbit/s of parity
		d.pass(10*time.Millisecond, 0.8)
	}
	if got, want := d.r.forPictures(), d.r.rate-1e6; got < 0.95*want || got > 1.05*want {
		t.Fatalf("%.2f Mbit/s for pictures, want %.2f", got/1e6, want/1e6)
	}
}

func TestRoadLoss(t *testing.T) {
	var p roadLoss
	now := time.Unix(1_700_000_000, 0)
	var link kongproto.LinkReading
	pass := func(d time.Duration, lost uint64, skip bool) {
		for end := now.Add(d); now.Before(end); now = now.Add(50 * time.Millisecond) {
			link.Sent += 100
			link.Lost += lost
			p.observe(now, link, skip)
		}
	}
	pass(5*time.Second, 0, false)
	if got := p.share(); got != 0 {
		t.Fatalf("%.3f lost, want none", got)
	}
	pass(20*time.Second, 2, false)
	if got := p.share(); got < 0.019 || got > 0.021 {
		t.Fatalf("%.3f lost, want 0.02", got)
	}
	pass(2*time.Second, 50, true)
	pass(5*time.Second, 2, false)
	if got := p.share(); got < 0.019 || got > 0.021 {
		t.Fatalf("%.3f lost, want 0.02 without what was dropped while the road was full on purpose", got)
	}
	link = kongproto.LinkReading{}
	pass(5*time.Second, 0, false)
	if got := p.share(); got != 0 {
		t.Fatalf("%.3f lost on a new link, want none", got)
	}
}

func TestPictureQualityFollowsSlowly(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	q := newPictureQuality(10e6)
	follow := func(d time.Duration, bps float64) {
		for end := now.Add(d); now.Before(end); now = now.Add(20 * time.Millisecond) {
			q.follow(now, bps)
		}
	}
	want := func(what string, scale float64, fps int) {
		t.Helper()
		if q.scale != scale || q.fps != fps {
			t.Fatalf("%s: scale %.2f at %d, want %.2f at %d", what, q.scale, q.fps, scale, fps)
		}
	}
	want("a fast road", 1, 60)
	follow(time.Second, 1e6)
	want("a dip", 1, 60)
	follow(2*time.Second, 1e6)
	want("a slow road", 0.75, 30)
	follow(3*time.Second, 1.6e6)
	want("hardly better", 0.75, 30)
	follow(4*time.Second, 10e6)
	want("better for a moment", 0.75, 30)
	follow(3*time.Second, 10e6)
	want("better", 1, 60)
	follow(3*time.Second, 2e6)
	want("enough for the size", 1, 45)
}
