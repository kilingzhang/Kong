package remotertp

import (
	"testing"
	"time"

	"kong/internal/kongproto"
)

func TestFillBeginsWithTheStreamAndEndsWhenTheLinkKnowsEnough(t *testing.T) {
	d := newRateDrive(road(1, 80*time.Millisecond), true)
	d.pass(20*time.Millisecond, 0)
	if !d.r.filling.on() {
		t.Fatal("the road is not looked at although nothing is known of it")
	}
	for range 20 {
		d.link.Bandwidth = d.link.Bandwidth * 3 / 2
		d.pass(50*time.Millisecond, 0)
	}
	if d.r.filling.on() {
		t.Fatal("the road is still kept full although the link knows enough")
	}
	d.pass(time.Second, 0)
	d.want(t, "the road is known", 40e6, pictureRateMax)
}

func TestFillEndsAtTheFirstSignOfAFullRoadBeforeAnyPicture(t *testing.T) {
	d := newRateDrive(road(2, 80*time.Millisecond), true)
	d.pass(100*time.Millisecond, 0)
	d.link.RTT = 130 * time.Millisecond
	d.pass(90*time.Millisecond, 0)
	if d.r.filling.on() {
		t.Fatal("the road is still kept full although bytes wait on it")
	}
	d.want(t, "a full road", 1.6e6, 1.8e6)
}

// A single packet that was late gives a first sign as well, so nobody knows yet what
// the road carries.
func TestAFirstSignIsNoProof(t *testing.T) {
	const trip = 230 * time.Millisecond
	for _, c := range []struct {
		carries int64
		use     float64
	}{{1_200_000, 1}, {16_000_000, 1}, {16_000_000, 0.1}} {
		carries := c.carries
		link := road(1.1, trip)
		link.Relay = true
		d := newRateDrive(link, true)
		d.pass(300*time.Millisecond, 0)
		d.link.RTT = trip + 100*time.Millisecond
		if d.pass(90*time.Millisecond, 0); d.r.filling.on() {
			t.Fatal("the road is still kept full although bytes wait on it")
		}
		d.link.Full, d.link.FullAt, d.link.RTT = d.link.Bandwidth, d.now, trip
		looked := time.Duration(0)
		for from := d.now; d.now.Sub(from) < 4*time.Second; {
			d.pass(10*time.Millisecond, c.use)
			if d.r.filling.full && looked > 0 {
				d.link.Full = d.link.Bandwidth
			}
			if d.r.filling.on() {
				looked = d.now.Sub(from)
				d.link.Bandwidth = min(d.link.Bandwidth*105/100, carries)
			} else if looked == 0 && d.now.Sub(from) > fillPauseShort+trip {
				t.Fatal("the road is not looked at once more")
			}
			if told := d.r.thin(d.now); told > 0 && (d.r.filling.on() || looked == 0) {
				t.Fatalf("the road is said to carry %.1f Mbit/s, which nobody knows", float64(told)/1e6)
			}
		}
		if told := d.r.thin(d.now); (told > 0) != (carries < fullSizeRate) {
			t.Fatalf("a road that carries %.1f Mbit/s is said to carry %.1f, zero for enough", float64(carries)/1e6, float64(told)/1e6)
		}
		d.want(t, "after the second look", min(0.8*float64(carries), 5e6), pictureRateRelayMax)
	}
}

func TestFillEndsWhenARoadCarriesNoMore(t *testing.T) {
	d := newRateDrive(road(4, 40*time.Millisecond), true)
	d.pass(400*time.Millisecond, 0)
	if !d.r.filling.on() {
		t.Fatal("ended before the link could measure anything")
	}
	d.pass(300*time.Millisecond, 0)
	if d.r.filling.on() {
		t.Fatal("still kept full although nothing changes")
	}
	// It is left alone for a while then.
	d.pass(4*time.Second, 1)
	if d.r.filling.on() {
		t.Fatal("looked at again too soon")
	}
}

func TestFillOnlyWhenThePicturesNeedMore(t *testing.T) {
	d := newRateDrive(road(20, 40*time.Millisecond), true)
	d.r.fit(2560, 1600, 60)
	d.pass(time.Second, 0.3)
	d.pass(20*time.Second, 0.3)
	if d.r.filling.on() || d.now.Sub(d.r.filling.settled) < 15*time.Second {
		t.Fatal("the road was looked at although the pictures need less than it is known to carry")
	}
	for range 100 {
		d.pass(100*time.Millisecond, 0.95)
		if d.r.filling.on() {
			return
		}
	}
	t.Fatal("the road was not looked at although the pictures use all that is known")
}

func TestFillEndsWhenTheRoadDropsPackets(t *testing.T) {
	d := newRateDrive(road(4, 10*time.Millisecond), true)
	d.pass(20*time.Millisecond, 0)
	d.link.Lost += 60
	d.pass(80*time.Millisecond, 0)
	if !d.r.filling.on() {
		t.Fatal("the road is not looked at because of what got lost before")
	}
	d.link.Lost += 60
	d.pass(10*time.Millisecond, 0)
	if d.r.filling.on() {
		t.Fatal("still kept full although it drops packets")
	}
}

// pace lets time go by with the road kept as busy as the rate wants it, and
// returns how busy that is in Mbit/s, zero when the road is left alone.
func (d *rateDrive) pace(t time.Duration) float64 {
	for end := d.now.Add(t); d.now.Before(end); {
		d.link.SentBytes += uint64(float64(d.nothing) / 8 * fillLook.Seconds())
		d.pass(fillLook, 0)
		d.nothing = d.r.pace(d.now, d.link)
	}
	return float64(d.nothing) / 1e6
}

func wantPace(t *testing.T, what string, got, low, high float64) {
	t.Helper()
	if got < low || got > high {
		t.Fatalf("%s: %.2f Mbit/s, want %.2f to %.2f", what, got, low, high)
	}
}

func TestARoadIsKeptBusierInEveryRoundTrip(t *testing.T) {
	const trip = 80 * time.Millisecond
	d := newRateDrive(road(0.2, trip), true)
	wantPace(t, "nothing is known of the road", d.pace(fillLook), 1.9, 1.95)
	wantPace(t, "nothing has come back yet", d.pace(trip-fillLook), 1.9, 1.95)
	wantPace(t, "one round trip later", d.pace(trip), 3.7, 3.9)
	wantPace(t, "and another", d.pace(trip), 7.4, 7.8)

	// A late packet among others says little, but nothing more is tried.
	d.link.Bandwidth = 5_000_000
	d.link.RTT = trip + 40*time.Millisecond
	wantPace(t, "a late packet", d.pace(fillLook), 5, 5)
	d.link.RTT = trip
	wantPace(t, "the next one is in time", d.pace(fillLook), 8, 9.5)

	d.pictures = 1
	d.link.Bandwidth = 9_000_000
	d.link.RTT = trip + 40*time.Millisecond
	wantPace(t, "packets wait on the way", d.pace(4*fillLook), 0, 0)
	if !d.r.filling.on() {
		t.Fatal("a moment is enough to call the road full, with pictures on it")
	}
	d.link.RTT = trip
	wantPace(t, "they are gone", d.pace(fillLook), 9, 11)

	d.link.RTT = trip + 40*time.Millisecond
	d.pace(200 * time.Millisecond)
	if d.r.filling.on() || !d.r.filling.full {
		t.Fatalf("on: %v, full: %v on a full road", d.r.filling.on(), d.r.filling.full)
	}
}

// Pictures that flow already know better than any guess what passes.
func TestARoadWithPicturesIsKeptAsBusyAsItIsKnownToBe(t *testing.T) {
	d := newRateDrive(road(2, 10*time.Millisecond), true)
	d.pass(fillLook, 0)
	if !d.r.filling.on() {
		t.Fatal("the road is not looked at")
	}
	d.pictures = 1
	wantPace(t, "the first moment", d.pace(fillLook), 2, 2)
}

// A road that has turned out to carry something else is looked at again sooner than
// one of which the look told nothing new.
func TestTheNextLookComesSoonWhenTheRoadHasChanged(t *testing.T) {
	for _, c := range []struct {
		what   string
		change func(d *rateDrive)
		want   time.Duration
	}{
		{"it carries what was known", func(*rateDrive) {}, fillPauseLong},
		{"it carries more", func(d *rateDrive) { d.link.Bandwidth *= 2 }, fillPause},
		{"it carries less than the link believes", func(d *rateDrive) { d.r.knee = 1e6 }, fillPause},
	} {
		d := newRateDrive(road(4, 40*time.Millisecond), true)
		d.pass(fillLook, 0)
		if !d.r.filling.on() {
			t.Fatalf("%s: the road is not looked at", c.what)
		}
		for c.change(d); d.r.filling.on(); {
			d.pass(10*time.Millisecond, 0)
		}
		if got := d.r.filling.next.Sub(d.now); got != c.want {
			t.Errorf("%s: the next look comes after %v, want %v", c.what, got, c.want)
		}
	}
}

func TestARoadThatWasFullIsNotFloodedAgain(t *testing.T) {
	const trip = 100 * time.Millisecond
	link := road(4, trip)
	link.Full, link.FullAt = 4_000_000, time.Unix(1_700_000_000, 0).Add(-fullStays)
	d := newRateDrive(link, true)
	// A queue of 12.5 ms counts, and takes 62.5 ms to become one then.
	wantPace(t, "at first a little more than the road carries", d.pace(160*time.Millisecond), 4.8, 4.8)
	wantPace(t, "nothing until its answers are there", d.pace(trip), 0, 0)
	d.pace(fillLook)
	before := d.pace(fillLook)
	wantPace(t, "it passed, so more", before, 4.8, 5.8)
	wantPace(t, "and more in every round trip", d.pace(2*trip), 1.7*before, 2.3*before)

	// The link knows of much more than it did, so nobody knows the end of it.
	d.link.Bandwidth = 6_000_000
	before = d.pace(fillLook)
	wantPace(t, "the road is faster now", d.pace(trip), 1.9*before, 2.1*before)
}

// What a link does not let out waits in front of the pictures, so it is no use to
// ask for more and more.
func TestNoMoreIsAskedForThanTheLinkLetsOut(t *testing.T) {
	const trip = 100 * time.Millisecond
	d := newRateDrive(road(3, trip), true)
	d.pass(fillLook, 0)
	for range 40 {
		d.link.SentBytes += uint64(3e6 / 8 * fillLook.Seconds())
		d.pass(fillLook, 0)
		if pace := float64(d.r.pace(d.now, d.link)); pace > 5.5e6 {
			t.Fatalf("%.1f Mbit/s asked for although 3 leave", pace/1e6)
		}
	}
}

// A stream that begins just after another needs no look at the road.
func TestAStreamReliesOnWhatAnotherHasFoundOut(t *testing.T) {
	link := road(4, 100*time.Millisecond)
	link.Full, link.FullAt = 4_000_000, time.Unix(1_700_000_000, 0).Add(-time.Minute)
	d := newRateDrive(link, true)
	if d.pass(time.Second, 0); !d.r.filling.settled.IsZero() || d.r.filling.on() {
		t.Fatal("the road was looked at although it is known")
	}
	// The link connected again, or takes another road now.
	link.Bandwidth = 1_000_000
	d = newRateDrive(link, true)
	if d.pass(fillLook, 0); !d.r.filling.on() {
		t.Fatal("the road was not looked at although nothing is known of it")
	}
}

func TestARoadIsKeptNoBusierThanPicturesNeed(t *testing.T) {
	d := newRateDrive(road(5, time.Millisecond), true)
	d.r.fit(1920, 1080, 60)
	wantPace(t, "a road without limits", d.pace(5*fillLook), 16, 17)
}

type linkWithoutFill struct{ DatagramHub }

func TestRoadLook(t *testing.T) {
	if l := LookAtRoad(linkWithoutFill{newFakeLink()}); l != nil {
		t.Fatal("a look at the road of a link that cannot fill it")
	}
	var none *RoadLook
	none.Stop()
	if none.take() != nil {
		t.Fatal("a look that never was knows something")
	}

	link := newFakeLink()
	link.change(func(r *kongproto.LinkReading) { r.Bandwidth, r.RTT = 1_000_000, 80*time.Millisecond })
	l := LookAtRoad(link)
	time.Sleep(3 * fillLook)
	if fills := link.fills(); len(fills) == 0 || fills[0].d <= 0 || fills[0].bps < 1_000_000 {
		t.Fatalf("the road was not kept busy: %v", fills)
	}
	l.Stop()
	l.Stop()
	fills := link.fills()
	if fills[len(fills)-1].bps != 0 {
		t.Fatal("the road was not left alone after the look")
	}
	time.Sleep(2 * fillLook)
	if len(link.fills()) != len(fills) {
		t.Fatal("the look goes on after its end")
	}

	// A sender takes over what the look has found out.
	link.change(func(r *kongproto.LinkReading) { r.Bandwidth = 1_000_000 })
	l = LookAtRoad(link)
	time.Sleep(2 * fillLook)
	link.change(func(r *kongproto.LinkReading) { r.Bandwidth = 200_000_000 })
	time.Sleep(10 * fillLook)
	s, err := NewRemoteHostRTPSender(RemoteHostRTPSenderConfig{Hub: link, Look: l})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got := s.Limits().BitrateBps; got < 40_000_000 {
		t.Fatalf("the sender begins with %.1f Mbit/s although the look has found out more", float64(got)/1e6)
	}
	l.Stop()
}
