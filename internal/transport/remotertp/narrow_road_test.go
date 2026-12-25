package remotertp

import (
	"fmt"
	"math"
	"math/rand/v2"
	"testing"
	"time"

	"kong/internal/kongproto"
)

// narrowRoad is a rate on a road with a narrow place. What goes out faster than
// that takes it waits in front of it, and what finds no room there is lost.
// The link knows nothing of it: it goes on believing in what it saw before.
type narrowRoad struct {
	*rateDrive
	carries float64       // bit/s
	base    time.Duration // the round trip with nothing waiting
	room    time.Duration // how long bytes can wait
	waiting float64       // bytes in front of the narrow place
	outside float64       // bit/s that someone else puts there, as far as there is room

	lost  uint64      // packets that found no room there
	drops func() bool // whether the next packet gets lost anyway

	pictureBytes                     float64 // that wait here for the link
	otherBytes, fileBytes, fillBytes float64 // that do not make a packet yet

	onWay   []answer
	longest time.Duration // that bytes had to wait since it was last asked
	filled  int           // times the road was kept full
	begun   time.Time     // when it last was
	silent  time.Time     // nothing passes until then
	jitter  func() time.Duration
}

// answer is when a packet is answered, how long that took, and how many packets
// before it are known to be lost then.
type answer struct {
	at   time.Time
	trip time.Duration
	lost uint64
}

func newNarrowRoad(mbits float64, base time.Duration, fills bool) *narrowRoad {
	return narrowRoadOf(road(mbits, base), fills)
}

func narrowRoadOf(link kongproto.LinkReading, fills bool) *narrowRoad {
	d := newRateDrive(link, fills)
	d.r.filling.next = d.now.Add(9 * time.Second)
	n := &narrowRoad{rateDrive: d, carries: float64(link.Bandwidth), base: link.RTT, room: 800 * time.Millisecond,
		drops: func() bool { return false }, jitter: func() time.Duration { return 0 }}
	n.run(2*time.Second, 1)
	return n
}

// roadPacket is the size of every packet but the smallest ones.
const roadPacket = 1200.0

// run lets time go by, in which the pictures use a part of the rate. They wait as
// a sender has them wait: the encoder for what has been made, and that for room in
// the link.
func (n *narrowRoad) run(t time.Duration, use float64) {
	const step = 5 * time.Millisecond
	for end := n.now.Add(t); n.now.Before(end); {
		n.now = n.now.Add(step)
		if !n.now.Before(n.silent) {
			n.waiting = max(0, n.waiting-n.carries/8*step.Seconds())
		}
		if n.waits() < n.room {
			n.waiting += n.outside / 8 * step.Seconds()
		}
		here := roadPacket*math.Floor(n.pictureBytes/roadPacket) + float64(n.r.waiting(n.link))
		if n.r.behind(n.now).Seconds()+here*8/n.r.leaves(n.link) <= encoderLead.Seconds() {
			n.pictureBytes += n.r.rate * use / 8 * step.Seconds()
		}
		n.fillBytes += max(0, float64(n.r.pace(n.now, n.link))-n.r.rate*use) / 8 * step.Seconds()
		n.otherBytes += n.others / 8 * step.Seconds()
		n.fileBytes += n.files / 8 * step.Seconds()
		for room := n.r.ahead(n.link); n.packet(&room); {
			n.link.Sent++
			n.link.SentBytes += roadPacket
			if n.waiting += roadPacket; n.waits() > n.room || n.drops() {
				n.waiting -= roadPacket
				n.lost++
				continue
			}
			trip := n.base + n.jitter() + n.waits() + max(0, n.silent.Sub(n.now))
			trip += time.Duration(n.link.Sent%7) * time.Microsecond // no two take the same time
			n.onWay = append(n.onWay, answer{n.now.Add(trip), trip, n.lost})
		}
		n.longest = max(n.longest, n.waits())
		if n.now.UnixMilli()%10 == 0 {
			n.link.Sent++ // a small one, as there always are
			n.link.SentBytes += 60
		}
		for len(n.onWay) > 0 && !n.onWay[0].at.After(n.now) {
			n.link.RTT, n.link.Lost, n.link.LostBytes = n.onWay[0].trip, n.onWay[0].lost, n.onWay[0].lost*roadPacket
			n.onWay = n.onWay[1:]
		}
		filling := n.r.filling.on()
		n.r.observe(n.now, n.link, n.own, n.pictures)
		if !filling && n.r.filling.on() {
			n.filled, n.begun = n.filled+1, n.now
		}
	}
}

// packet takes the next packet to go out, and reports whether there is one. The
// link has room for so many bytes of pictures.
func (n *narrowRoad) packet(room *int64) bool {
	switch {
	case n.pictureBytes >= roadPacket && *room > 0:
		n.pictureBytes -= roadPacket
		*room -= roadPacket
		n.own += roadPacket
		n.pictures += roadPacket
		n.link.Handed += roadPacket
	case n.otherBytes >= roadPacket:
		n.otherBytes -= roadPacket
		n.link.Handed += roadPacket
	case n.fileBytes >= roadPacket:
		n.fileBytes -= roadPacket
	case n.fillBytes >= roadPacket:
		n.fillBytes -= roadPacket
	default:
		return false
	}
	return true
}

// look lets time go by until the stream has looked at the road once more.
func (n *narrowRoad) look(t *testing.T, what string) {
	t.Helper()
	for before, end := n.filled, n.now.Add(fillPauseLong+time.Second); n.filled == before || n.r.filling.on(); {
		if n.run(10*time.Millisecond, 1); n.now.After(end) {
			t.Fatalf("%s: nobody looks at the road", what)
		}
	}
}

// waits returns how long the bytes in front of the narrow place need to pass it.
func (n *narrowRoad) waits() time.Duration {
	return time.Duration(n.waiting * 8 / n.carries * float64(time.Second))
}

// waited returns the longest time bytes had to wait since the last call.
func (n *narrowRoad) waited() time.Duration {
	longest := n.longest
	n.longest = 0
	return longest
}

// A road that carries far less from one moment to the next, while its link goes
// on believing in what it carried before.
func TestPictureRateTrustsWhatArrivesMoreThanItsLink(t *testing.T) {
	for _, c := range []struct {
		base   time.Duration
		use    float64 // of the rate, by the pictures
		silent time.Duration
		others float64
	}{
		{80 * time.Millisecond, 1, 0, 0},
		{80 * time.Millisecond, 0.4, 0, 0},
		{80 * time.Millisecond, 1, 200 * time.Millisecond, 0},
		{80 * time.Millisecond, 1, 0, 0.4e6},
		{20 * time.Millisecond, 1, 0, 0},
		{180 * time.Millisecond, 1, 0, 0},
	} {
		what := fmt.Sprintf("%v there and back, using %.1f, silent for %v, %.1f Mbit/s of others", c.base, c.use, c.silent, c.others/1e6)
		n := newNarrowRoad(10, c.base, true)
		n.others = c.others
		n.run(time.Second, 1)
		n.carries = 1.5e6
		n.run(700*time.Millisecond, c.use)
		n.silent = n.now.Add(c.silent)
		n.run(1800*time.Millisecond, c.use)
		// A silence counts as a part of what the road is like.
		carries := 1.5e6 - c.others
		if low := carries - 0.2e6 - 1e6*c.silent.Seconds(); n.r.knee < low || n.r.knee > carries+0.2e6 {
			t.Fatalf("%s: the stream believes in %.2f Mbit/s, want %.1f", what, n.r.knee/1e6, carries/1e6)
		}
		n.waited()
		n.run(2*time.Second, 1)
		n.want(t, what+": the road carries 1.5 Mbit/s", carries-0.6e6, carries)
		if w := n.waited(); w > 100*time.Millisecond {
			t.Fatalf("%s: pictures still wait up to %v on the way", what, w)
		}
		sent, rate := n.pictures, n.r.rate
		n.run(time.Second, 1)
		if got := float64(n.pictures-sent) * 8; got < 0.9*rate {
			t.Fatalf("%s: %.2f of %.2f Mbit/s for pictures although nothing waits", what, got/1e6, rate/1e6)
		}

		// It looks at the road again, which is as thin as before. That is no reason
		// to note that it was full with what the link believes in.
		n.look(t, what)
		if n.r.knee < carries-0.2e6 || n.r.knee > carries+0.2e6 || n.r.filling.full {
			t.Fatalf("%s: the stream believes in %.2f Mbit/s after a look, full: %v", what, n.r.knee/1e6, n.r.filling.full)
		}
		n.run(12*time.Second, 1)
		if n.filled > 4 {
			t.Fatalf("%s: a road that is thin was looked at %d times in 20 s", what, n.filled)
		}
		n.want(t, what+": the road is still thin", carries-0.6e6, carries+0.1e6)
		if w := n.waited(); w > max(250*time.Millisecond, c.base*4/3) {
			t.Fatalf("%s: pictures waited up to %v because the road was looked at", what, w)
		}

		// The road is back.
		n.carries = 10e6
		n.run(fillPauseLong+3*time.Second, 1)
		n.want(t, what+": the road carries 10 Mbit/s again", 7.5e6-c.others, 9e6-c.others)
		n.filled = 0
		if n.run(30*time.Second, 1); n.filled > 4 {
			t.Fatalf("%s: a road that carries what its link says was looked at %d times in 30 s", what, n.filled)
		}
	}
}

// How much is under way when a road suddenly carries far less is what the next
// pictures wait for, so they are kept back after a few late packets.
func TestPicturesWaitAtOnceWhenAQueueGrowsFast(t *testing.T) {
	for _, c := range []struct {
		base   time.Duration
		use    float64
		mbits  float64
		waited time.Duration
	}{
		{20 * time.Millisecond, 1, 3, 200 * time.Millisecond},
		{20 * time.Millisecond, 1, 1.5, 600 * time.Millisecond},
		{20 * time.Millisecond, 0.4, 1.5, 150 * time.Millisecond},
		{80 * time.Millisecond, 1, 3, 320 * time.Millisecond},
		{80 * time.Millisecond, 0.4, 1.5, 250 * time.Millisecond},
		{180 * time.Millisecond, 0.4, 1.5, 400 * time.Millisecond},
	} {
		for phase := range 5 { // of what the rate does every 25 ms
			n := newNarrowRoad(10, c.base, true)
			n.room = 5 * time.Second
			n.run(time.Second+time.Duration(phase)*5*time.Millisecond, c.use)
			n.waited()
			n.carries = c.mbits * 1e6
			n.run(3*time.Second, c.use)
			if w := n.waited(); w > c.waited {
				t.Errorf("%v there and back, from 10 to %.1f Mbit/s, using %.1f: %v of pictures are under way, want at most %v", c.base, c.mbits, c.use, w, c.waited)
			}
			if n.r.knee < 0.85*n.carries || n.r.knee > 1.1*n.carries {
				t.Errorf("%v there and back, using %.1f: the stream believes in %.2f Mbit/s, want %.1f", c.base, c.use, n.r.knee/1e6, c.mbits)
			}
		}
	}
}

// When a queue has just begun to grow, nothing that left since then has been
// answered, so nobody knows what the road still carries.
func TestPicturesWaitWhileNobodyKnowsWhatStillPasses(t *testing.T) {
	n := newNarrowRoad(10, 180*time.Millisecond, false)
	n.room = 5 * time.Second
	n.carries = 1e6
	for end := n.now.Add(2 * time.Second); !n.r.swelled(n.now); {
		if n.run(5*time.Millisecond, 1); n.now.After(end) {
			t.Fatal("nobody notices that the queue grows")
		}
	}
	if b := n.r.behind(n.now); b < holdAtMost {
		t.Fatalf("pictures wait %v although nobody knows what still passes", b)
	}
	before := n.pictures
	n.run(100*time.Millisecond, 1)
	if sent := n.pictures - before; sent > 5000 {
		t.Fatalf("%d bytes of pictures went to a road of which nobody knows what still passes", sent)
	}
}

// Pictures that need only a little more than the road carries, and far less than
// the stream believes in, make a queue that grows slowly and for ever.
func TestAQueueThatGrowsSlowlyIsSeenToo(t *testing.T) {
	for _, base := range []time.Duration{20 * time.Millisecond, 80 * time.Millisecond, 180 * time.Millisecond} {
		for _, use := range []float64{0.05, 0.1, 0.3, 0.4, 0.6, 0.8} {
			for _, less := range []float64{0.95, 0.9, 0.85, 0.7} {
				n := newNarrowRoad(10, base, true)
				n.room = 5 * time.Second
				n.run(time.Second, use)
				n.carries = n.r.rate * use * less
				n.waited()
				n.run(16*time.Second, use)
				if w := n.waited(); w > 300*time.Millisecond {
					t.Errorf("%v there and back, using %.1f of the rate and %.2f of that passes: pictures wait up to %v", base, use, less, w)
				}
			}
		}
	}
}

// On a wireless road every packet takes a different time. That is no queue.
func TestJitterKeepsNoPicturesBack(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	for _, mbits := range []float64{1, 3, 10, 30} {
		for _, most := range []time.Duration{10 * time.Millisecond, 25 * time.Millisecond, 50 * time.Millisecond} {
			n := newNarrowRoad(mbits, 20*time.Millisecond, false)
			n.jitter = func() time.Duration { return time.Duration(random.Int64N(int64(most))) }
			n.run(12*time.Second, 1)
			before, waited := n.r.rate, 0
			for range 2000 {
				if n.run(5*time.Millisecond, 1); n.r.behind(n.now) > 0 {
					waited++
				}
			}
			if waited > 100 || n.r.rate < 0.9*before || n.r.rate < 0.7*n.carries {
				t.Errorf("%v of jitter on %.0f Mbit/s: pictures waited in %d of 2000 moments, %.2f and later %.2f Mbit/s", most, mbits, waited, before/1e6, n.r.rate/1e6)
			}
		}
	}
}

// Somebody goes from one window to another now and then, and nothing moves in
// between. What the road carries shows only while such a picture is on its way.
func TestASingleLargePictureTellsWhatTheRoadCarries(t *testing.T) {
	for _, base := range []time.Duration{20 * time.Millisecond, 80 * time.Millisecond, 180 * time.Millisecond} {
		n := newNarrowRoad(10, base, true)
		page := func() time.Duration {
			n.waited()
			n.run(100*time.Millisecond, 1)
			n.run(1400*time.Millisecond, 0)
			return n.waited()
		}
		for range 4 {
			page()
		}
		n.want(t, "the road carries 10 Mbit/s", 7.5e6, 9e6)
		n.carries = 1.5e6
		page()
		if n.r.knee < 1.2e6 || n.r.knee > 1.8e6 {
			t.Fatalf("%v there and back: the stream believes in %.2f Mbit/s after a large picture, want 1.5", base, n.r.knee/1e6)
		}
		for i := range 3 {
			if w := page(); w > 130*time.Millisecond {
				t.Fatalf("%v there and back: picture %d after that waited %v on the way", base, i+1, w)
			}
		}
	}
}

// The link has believed in all the road carries all the time, and that comes back
// when the road does, on a relay no more than others leave to a stream.
func TestPictureRateComesBackAfterADrop(t *testing.T) {
	for _, relay := range []bool{true, false} {
		link := road(50, 60*time.Millisecond)
		link.Relay, link.Full = relay, link.Bandwidth
		n := narrowRoadOf(link, true)
		before := min(n.r.limit(), 0.85*50e6)
		n.want(t, fmt.Sprintf("relay %v: before", relay), before, 45e6)
		n.carries = 0.8e6
		n.run(3*time.Second, 1)
		n.want(t, fmt.Sprintf("relay %v: a drop", relay), pictureRateMin, 0.9e6)
		n.carries = 50e6
		n.run(fillPauseLong+3*time.Second, 1)
		n.want(t, fmt.Sprintf("relay %v: the road is back", relay), 0.95*before, before)
	}
}

// One look is enough to find a road that is back, also when it is a little longer
// than it was, or when little can wait on it and the rest gets lost.
func TestOneLookFindsTheWholeRoad(t *testing.T) {
	for _, c := range []struct {
		mbits              float64
		base, longer, room time.Duration
	}{
		{10, 80 * time.Millisecond, 0, 800 * time.Millisecond},
		{10, 80 * time.Millisecond, 25 * time.Millisecond, 800 * time.Millisecond},
		{10, 80 * time.Millisecond, 0, 40 * time.Millisecond},
		{40, 20 * time.Millisecond, 0, 800 * time.Millisecond},
		{40, 200 * time.Millisecond, 0, 800 * time.Millisecond},
	} {
		what := fmt.Sprintf("%.0f Mbit/s, %v there and back, %v longer, room for %v", c.mbits, c.base, c.longer, c.room)
		n := newNarrowRoad(c.mbits, c.base, true)
		n.carries = 1.5e6
		n.run(4*time.Second, 1)
		n.carries, n.base, n.room = c.mbits*1e6, n.base+c.longer, c.room
		n.look(t, what)
		n.run(2*time.Second, 1)
		n.want(t, what, 0.7*c.mbits*1e6, 0.9*c.mbits*1e6)
	}
}

// Mostly a road carries as much as it did when it was looked at last. That turns
// out while hardly anything waits in front of the pictures. When it carries a
// little more than that, no more waits than on the way to the next picture.
func TestALookHardlyDelaysThePictures(t *testing.T) {
	for _, c := range []struct{ base, same, more time.Duration }{
		{20 * time.Millisecond, 50 * time.Millisecond, 70 * time.Millisecond},
		{80 * time.Millisecond, 50 * time.Millisecond, 110 * time.Millisecond},
		{200 * time.Millisecond, 80 * time.Millisecond, 240 * time.Millisecond},
	} {
		for _, seen := range []bool{true, false} {
			for _, more := range []float64{1, 1.25, 2} {
				what := fmt.Sprintf("%v there and back, by the link: %v, %.2f of what is known", c.base, seen, more)
				link := road(1.5, c.base)
				link.Full = link.Bandwidth
				if !seen {
					link.Bandwidth = 10e6
				}
				n := narrowRoadOf(link, true)
				n.carries = 1.5e6
				n.run(4*time.Second, 0.85)
				if !seen {
					n.r.knee = 1.5e6
				}
				n.carries *= more
				before := n.filled
				for end := n.now.Add(12 * time.Second); n.filled == before; {
					if n.run(5*time.Millisecond, 0.85); n.now.After(end) {
						t.Fatalf("%s: nobody looks at the road", what)
					}
				}
				n.waited()
				n.run(1500*time.Millisecond, 0.85)
				most := c.same
				if more > 1 {
					most = c.more
				}
				if w := n.waited(); w > most {
					t.Errorf("%s: pictures wait up to %v because the road is looked at, want %v", what, w, most)
				}
				if more == 1 && n.r.filling.on() {
					t.Errorf("%s: the road is still looked at after 1.5 s", what)
				}
			}
		}
	}
}

// A road that carries far less from one moment to the next may do so while it is
// looked at.
func TestADropDuringALook(t *testing.T) {
	for _, base := range []time.Duration{20 * time.Millisecond, 80 * time.Millisecond, 180 * time.Millisecond} {
		for _, into := range []time.Duration{0, 100 * time.Millisecond, 250 * time.Millisecond} {
			link := road(6, base)
			link.Full = link.Bandwidth
			n := narrowRoadOf(link, true)
			for end := n.now.Add(12 * time.Second); !n.r.filling.on(); {
				if n.run(5*time.Millisecond, 0.9); n.now.After(end) {
					t.Fatal("nobody looks at the road")
				}
			}
			n.run(into, 0.9)
			n.carries = 1.5e6
			n.run(1500*time.Millisecond, 0.9)
			if n.r.knee < 1.1e6 || n.r.knee > 1.8e6 {
				t.Errorf("%v there and back, %v into the look: the stream believes in %.2f Mbit/s, want 1.5", base, into, n.r.knee/1e6)
			}
			n.waited()
			if n.run(time.Second, 0.9); n.waited() > 150*time.Millisecond {
				t.Errorf("%v there and back, %v into the look: pictures still wait", base, into)
			}
		}
	}
}

// On a wireless road nothing passes for a moment now and then. That is not the end
// of a look.
func TestALookGoesOnAfterASilence(t *testing.T) {
	random, looks := rand.New(rand.NewPCG(3, 4)), 0
	const rounds = 20
	for range rounds {
		n := newNarrowRoad(10, 40*time.Millisecond, true)
		n.carries = 1.5e6
		n.run(4*time.Second, 1)
		n.carries = 10e6
		for before := n.filled; n.filled == before; {
			n.run(10*time.Millisecond, 1)
		}
		for before := n.filled; n.r.rate < 7e6 && n.filled < before+5; {
			if n.now.After(n.silent) && random.IntN(30) == 0 {
				n.silent = n.now.Add(time.Duration(10+random.IntN(90)) * time.Millisecond)
			}
			n.run(10*time.Millisecond, 1)
		}
		looks += n.filled
	}
	if looks > rounds*3/2 {
		t.Fatalf("%d looks to find %d roads that are back", looks, rounds)
	}
}

// On a wireless road every packet takes a different time. Late ones do not end a
// look unless they come later bit by bit.
func TestALookGoesOnDespiteJitter(t *testing.T) {
	for _, base := range []time.Duration{20 * time.Millisecond, 40 * time.Millisecond, 80 * time.Millisecond} {
		random, looks := rand.New(rand.NewPCG(3, 4)), 0
		const rounds = 20
		for range rounds {
			n := newNarrowRoad(10, base, true)
			n.jitter = func() time.Duration { return time.Duration(random.Int64N(int64(25 * time.Millisecond))) }
			n.carries = 1.5e6
			n.run(4*time.Second, 1)
			n.carries = 10e6
			for before := n.filled; n.r.rate < 7e6 && n.filled < before+5; {
				n.run(10*time.Millisecond, 1)
			}
			looks += n.filled
		}
		if looks > rounds*3/2 {
			t.Errorf("%v there and back: %d looks to find %d roads that are back", base, looks, rounds)
		}
	}
}

// While a road is looked at more goes out than it takes, and what gets lost then
// says nothing about how many packets it loses otherwise.
func TestLostPacketsOfNothingDoNotCount(t *testing.T) {
	n := newNarrowRoad(1, 180*time.Millisecond, true)
	n.room = 30 * time.Millisecond
	n.carries = 3e6
	n.r.filling.next = n.now
	n.run(3*time.Second, 0.9)
	if n.filled != 1 || n.lost < 20 {
		t.Fatalf("%d looks, %d packets lost, want one that loses many", n.filled, n.lost)
	}
	if part := n.r.loss.share(); part > 0.01 {
		t.Errorf("the road loses %.0f%% of its packets, want none", 100*part)
	}
}

// On a road that loses packets a link may lower what it knows every second or
// two. Nothing but a look at the road raises it again, so that is not put off
// each time.
func TestALinkThatForgetsGetsItsLook(t *testing.T) {
	n := newNarrowRoad(10, 80*time.Millisecond, true)
	for range 20 {
		n.link.Bandwidth = n.link.Bandwidth * 2 / 3
		before := n.filled
		n.run(1500*time.Millisecond, 1)
		if n.filled > before {
			n.link.Bandwidth = 10e6
		}
	}
	if n.filled < 2 || n.filled > 4 {
		t.Fatalf("%d looks at the road in 30 s, want one every 10 s", n.filled)
	}
}

// Where hardly anything finds room to wait, a road that carries less makes no
// packet late. It loses them.
func TestANarrowPlaceWithoutRoomIsSeenToo(t *testing.T) {
	for _, base := range []time.Duration{20 * time.Millisecond, 80 * time.Millisecond, 180 * time.Millisecond} {
		for _, use := range []float64{0.4, 1} {
			n := newNarrowRoad(10, base, true)
			n.room = 40 * time.Millisecond
			n.run(time.Second, use)
			n.carries = 1.5e6
			lost, goes := n.lost, n.r.rate*use
			n.run(time.Second, use)
			// Until the first answers from the thin road and a few more are there.
			most := (goes - n.carries) / 8 / roadPacket * (base + 250*time.Millisecond).Seconds()
			if got := n.lost - lost; float64(got) > most {
				t.Errorf("%v there and back, using %.1f: %d packets lost before the stream sends less, want %.0f at most", base, use, got, most)
			}
			n.run(time.Second, use)
			lost, sent := n.lost, n.link.Sent
			n.run(2*time.Second, use)
			if part := float64(n.lost-lost) / float64(n.link.Sent-sent); part > 0.1 || n.r.knee < 1e6 || n.r.knee > 1.9e6 {
				t.Errorf("%v there and back, using %.1f: the stream believes in %.2f Mbit/s, want 1.5, and %.0f%% gets lost", base, use, n.r.knee/1e6, 100*part)
			}
		}
	}
}

// Some roads lose many packets, mostly several in a row, and on others nothing
// passes for a moment. Both say nothing about how much a road carries.
func TestLostPacketsAloneMakeNoRoadThin(t *testing.T) {
	for _, base := range []time.Duration{20 * time.Millisecond, 80 * time.Millisecond, 180 * time.Millisecond} {
		for _, use := range []float64{0.3, 1} {
			for _, part := range []float64{0.05, 0.1, 0.2} {
				n := newNarrowRoad(10, base, false)
				before := n.r.rate
				n.drops = bursts(part)
				for range 120 {
					n.run(time.Second, use)
				}
				if n.r.rate < 0.95*before {
					t.Errorf("%v there and back, using %.1f: %.1f of %.1f Mbit/s because %.0f%% of the packets get lost", base, use, n.r.rate/1e6, before/1e6, 100*part)
				}
			}
			for _, silent := range []time.Duration{50 * time.Millisecond, 150 * time.Millisecond, 400 * time.Millisecond} {
				n := newNarrowRoad(10, base, false)
				before, until := n.r.rate, n.now.Add(silent)
				n.drops = func() bool { return n.now.Before(until) }
				if n.run(2*time.Second, use); n.r.rate < 0.95*before {
					t.Errorf("%v there and back, using %.1f: %.1f of %.1f Mbit/s because nothing passed for %v", base, use, n.r.rate/1e6, before/1e6, silent)
				}
			}
		}
	}
}

// A road that begins to lose many packets may lose most of a few by chance.
func TestAFewLostPacketsSayLittle(t *testing.T) {
	cuts := 0
	for seed := range 60 {
		random := rand.New(rand.NewPCG(uint64(seed), 7))
		n := newNarrowRoad(10, 80*time.Millisecond, false)
		before := n.r.rate
		n.run(time.Second, 0.3)
		n.drops = func() bool { return random.Float64() < 0.25 }
		if n.run(4*time.Second, 0.3); n.r.rate < 0.9*before {
			cuts++
		}
	}
	if cuts > 2 {
		t.Fatalf("%d of 60 roads that lose a quarter of all packets count as thin", cuts)
	}
}

// bursts loses a part of all packets, three in a row on average.
func bursts(part float64) func() bool {
	const long = 3
	random, losing := rand.New(rand.NewPCG(9, 9)), false
	return func() bool {
		if losing {
			losing = random.Float64() >= 1.0/long
		} else {
			losing = random.Float64() < part/(1-part)/long
		}
		return losing
	}
}

// The link would let a large picture out at once, which is far more than such a
// road takes, and most of it would find no room there. What the road carried when
// it was last full counts no longer.
func TestALargePictureGoesNoFasterThanTheRoadTakesIt(t *testing.T) {
	for _, base := range []time.Duration{20 * time.Millisecond, 80 * time.Millisecond, 180 * time.Millisecond} {
		n := newNarrowRoad(10, base, false)
		n.link.Full = n.link.Bandwidth
		n.room = 40 * time.Millisecond
		n.carries = 1.5e6
		n.run(4*time.Second, 1)
		n.run(300*time.Millisecond, 0)
		n.link.Bandwidth = n.link.Full // the link believes in that once more
		lost := n.lost
		n.pictureBytes = 40_000
		n.run(100*time.Millisecond, 0)
		if out := 40_000 - n.pictureBytes; out > 27_000 {
			t.Errorf("%v there and back: %.0f of 40000 bytes left within 100 ms, on a road that takes 19000", base, out)
		}
		n.run(250*time.Millisecond, 0)
		if n.lost > lost+4 || n.pictureBytes >= roadPacket {
			t.Errorf("%v there and back: %d packets lost and %.0f bytes still here after 350 ms, want all of it on its way", base, n.lost-lost, n.pictureBytes)
		}
	}
}

// Nor does the first one, on a road whose link has only just found out what it
// carries and lets everything out at once.
func TestTheFirstPictureGoesNoFasterThanTheRoadTakesIt(t *testing.T) {
	for _, base := range []time.Duration{20 * time.Millisecond, 80 * time.Millisecond, 180 * time.Millisecond} {
		link := road(1.5, base)
		link.Full = link.Bandwidth
		n := narrowRoadOf(link, false)
		n.room = 40 * time.Millisecond
		n.run(300*time.Millisecond, 0)
		n.r.knee = 0 // a stream that has just begun has found out nothing by itself
		lost := n.lost
		n.pictureBytes = 30_000
		n.run(250*time.Millisecond, 0)
		if n.lost > lost || n.pictureBytes >= roadPacket {
			t.Errorf("%v there and back: %d packets lost and %.0f bytes still here after 250 ms, want all of it on its way", base, n.lost-lost, n.pictureBytes)
		}

		// A link that lowers what it believes with every lost packet makes no
		// picture slower.
		n.link.Bandwidth = n.link.Full / 2
		n.pictureBytes = 30_000
		n.run(250*time.Millisecond, 0)
		if n.pictureBytes >= roadPacket {
			t.Errorf("%v there and back: %.0f bytes still here after 250 ms", base, n.pictureBytes)
		}
	}
}

// Two streams that are alike share what a road still carries. Nothing they do not
// know of each other makes them give up more and more.
func TestTwoStreamsShareAThinRoad(t *testing.T) {
	for _, base := range []time.Duration{20 * time.Millisecond, 80 * time.Millisecond, 180 * time.Millisecond} {
		for _, room := range []time.Duration{40 * time.Millisecond, 800 * time.Millisecond} {
			what := fmt.Sprintf("%v there and back, room for %v", base, room)
			n := newNarrowRoad(10, base, true)
			n.room = room
			both := func(while time.Duration) {
				for end := n.now.Add(while); n.now.Before(end); {
					n.others = n.r.rate
					n.run(10*time.Millisecond, 1)
				}
			}
			both(2 * time.Second)
			n.want(t, what+": half of the road", 2.8e6, 5e6)
			n.carries = 4e6
			both(4 * time.Second)
			n.want(t, what+": half of a thin road", 1.2e6, 2.1e6)
		}
	}
}

// What waits on the way comes first, and the pictures wait here meanwhile.
func TestPicturesWaitForWhatIsOnTheWay(t *testing.T) {
	n := newNarrowRoad(10, 80*time.Millisecond, false)
	if b := n.r.behind(n.now); b != 0 {
		t.Fatalf("pictures wait %v on a free road", b)
	}
	n.carries = 1.5e6
	for range 100 {
		if n.run(10*time.Millisecond, 1); n.r.knee > 0 && n.r.knee < 2e6 {
			break
		}
	}
	waits := n.waits()
	if b := n.r.behind(n.now); b < waits/2 || b > 2*waits {
		t.Fatalf("pictures wait %v while the road needs %v for what is on the way", b, waits)
	}
	n.run(waits+300*time.Millisecond, 1)
	if left := n.waits(); left > 50*time.Millisecond {
		t.Fatalf("%v of the %v are still on the way", left, waits)
	}
	n.run(500*time.Millisecond, 1)
	n.pictureBytes += 30_000
	n.run(10*time.Millisecond, 1)
	if b := n.r.behind(n.now); b != 0 {
		t.Fatalf("pictures wait %v because one of them has just left, with a road that is on time", b)
	}
}

// A road that becomes longer carries as much as before. That is found out by
// sending less for a moment, which must not last.
func TestALongerRoadIsNotAThinOne(t *testing.T) {
	n := newNarrowRoad(10, 50*time.Millisecond, true)
	before := n.r.rate
	n.base = 150 * time.Millisecond
	n.run(600*time.Millisecond, 1)
	if n.r.knee > 0 && n.r.knee < 0.9*before {
		t.Fatalf("the stream believes in %.1f of %.1f Mbit/s because the road is longer", n.r.knee/1e6, before/1e6)
	}
	n.run(12*time.Second, 1)
	if n.r.rate < 0.9*before {
		t.Fatalf("%.1f of %.1f Mbit/s on a road that is only longer", n.r.rate/1e6, before/1e6)
	}
}

// A silence says nothing of what a road carries.
func TestASilentRoadIsNotAThinOne(t *testing.T) {
	n := newNarrowRoad(10, 50*time.Millisecond, true)
	before := n.r.rate
	for range 5 {
		n.silent = n.now.Add(200 * time.Millisecond)
		n.run(time.Second, 0.6)
	}
	if n.r.rate < 0.75*before {
		t.Fatalf("%.1f of %.1f Mbit/s on a road that is silent now and then", n.r.rate/1e6, before/1e6)
	}
}

// Someone else on the road slows a stream that uses little of its rate, and is
// gone again soon.
func TestAMomentOfOthersTakesNoRateAway(t *testing.T) {
	n := newNarrowRoad(10, 80*time.Millisecond, false)
	n.run(1500*time.Millisecond, 0.3)
	before := n.r.rate
	n.carries = 1.5e6
	n.run(300*time.Millisecond, 0.3)
	n.carries = 10e6
	n.run(3*time.Second, 0.3)
	if n.r.rate < before {
		t.Fatalf("%.1f of %.1f Mbit/s because of 300 ms", n.r.rate/1e6, before/1e6)
	}
}

// A screen that hardly changes keeps its rate when others fill the road, also
// when nothing passes it for a moment now and then.
func TestAQuietStreamKeepsItsRateBesideOthers(t *testing.T) {
	random := rand.New(rand.NewPCG(5, 6))
	for _, c := range []struct {
		use, carries float64
		pauses       bool
	}{{0.02, 5e6, false}, {0.05, 10e6, true}} {
		for _, base := range []time.Duration{20 * time.Millisecond, 80 * time.Millisecond, 180 * time.Millisecond} {
			n := newNarrowRoad(10, base, false)
			n.run(1500*time.Millisecond, c.use)
			before := n.r.rate
			n.others, n.carries = 9e6, c.carries
			for range 300 {
				if c.pauses && n.now.After(n.silent) && random.IntN(40) == 0 {
					n.silent = n.now.Add(time.Duration(60+random.IntN(240)) * time.Millisecond)
				}
				n.run(10*time.Millisecond, c.use)
			}
			if n.r.rate < before {
				t.Errorf("%v there and back, pauses: %v: %.1f of %.1f Mbit/s because of what others put on the road", base, c.pauses, n.r.rate/1e6, before/1e6)
			}
		}
	}
}

// Someone the link knows nothing of fills the road while the screen hardly
// changes. What little of it gets through then is no measure for the next page,
// also when nothing moves until that comes.
func TestAPageComesSoonAfterSomeoneElseFilledTheRoad(t *testing.T) {
	for _, base := range []time.Duration{20 * time.Millisecond, 80 * time.Millisecond, 180 * time.Millisecond} {
		for _, typing := range []float64{0.1e6, 0.4e6, 2e6} {
			for _, outside := range []float64{12e6, 20e6} {
				for _, after := range []float64{typing, 0} {
					what := fmt.Sprintf("%v there and back, typing with %.1f and then %.1f Mbit/s, %.0f Mbit/s of someone else", base, typing/1e6, after/1e6, outside/1e6)
					n, use := newNarrowRoad(10, base, true), typing
					n.room = 300 * time.Millisecond
					run := func(t time.Duration) {
						for end := n.now.Add(t); n.now.Before(end); {
							n.run(5*time.Millisecond, min(1, use/n.r.rate))
						}
					}
					run(2 * time.Second)
					n.outside = outside
					run(4 * time.Second)
					n.outside, use = 0, after
					for i, most := range []time.Duration{400 * time.Millisecond, 100 * time.Millisecond} {
						run(500 * time.Millisecond)
						n.waited() // for what someone else had left there
						run(time.Duration(500+1000*i) * time.Millisecond)
						const page = 30_000
						n.pictureBytes += page
						begun, before := n.now, n.pictures
						for n.pictures < before+page && n.now.Sub(begun) < 5*time.Second {
							run(5 * time.Millisecond)
						}
						if took := n.now.Sub(begun); took > most {
							t.Errorf("%s: page %d leaves within %v, want %v", what, i+1, took, most)
						}
						if w := n.waited(); w > max(50*time.Millisecond, base*5/4) {
							t.Errorf("%s: %v wait on the way because the road was looked at, page %d", what, w, i+1)
						}
					}
				}
			}
		}
	}
}

// A road mostly carries as much as when it was last full. The first bytes that
// wait say so, and nobody has to go on for longer.
func TestALookIsOverOnceItShowsNothingNew(t *testing.T) {
	n := newNarrowRoad(10, 180*time.Millisecond, true)
	n.carries = 1.5e6
	n.run(6*time.Second, 1)
	for i := range 4 {
		n.look(t, "a thin road")
		if took := n.now.Sub(n.begun); took > 500*time.Millisecond {
			t.Errorf("look %d takes %v and shows nothing new", i+1, took)
		}
	}
}

// Nobody has to look at the road for a stream any more once its link has found
// out what that carries, and a link that cannot fill its road never can.
func TestARoadIsWatchedOnlyUntilItIsKnown(t *testing.T) {
	quiet := func(fills bool) *narrowRoad {
		n := newNarrowRoad(10, 80*time.Millisecond, fills)
		n.room = 300 * time.Millisecond
		n.outside = 12e6
		n.run(3*time.Second, 0.02)
		return n
	}
	n := quiet(true)
	if n.r.knee == 0 || !n.r.guess {
		t.Fatalf("the stream believes in %.2f Mbit/s, a guess: %v", n.r.knee/1e6, n.r.guess)
	}
	n.link.Bandwidth = 0.5e6
	n.run(5*time.Millisecond, 0.02)
	if n.r.knee != 0 || n.r.guess {
		t.Errorf("the link knows its road, and the stream still goes by %.2f Mbit/s, a guess: %v", n.r.knee/1e6, n.r.guess)
	}
	if n = quiet(false); n.r.knee == 0 || n.r.guess {
		t.Errorf("a road that cannot be filled: %.2f Mbit/s, a guess: %v", n.r.knee/1e6, n.r.guess)
	}
}

// A file fills what a stream leaves of the road, and its bytes are the ones that
// wait on the way. Fewer pictures would only leave more to it.
func TestAFileTakesNoRateAway(t *testing.T) {
	n := newNarrowRoad(10, 80*time.Millisecond, false)
	before := n.r.rate
	n.files = 8e6
	n.run(3*time.Second, 1)
	if n.r.rate < before {
		t.Fatalf("%.1f of %.1f Mbit/s because of a file", n.r.rate/1e6, before/1e6)
	}
}

// Whatever a road has been through, the pictures get what is let out for them, and
// all of the road soon after it is fine again.
func TestTheRoadIsFoundAgainWhateverHappened(t *testing.T) {
	for seed := range 60 {
		random := rand.New(rand.NewPCG(uint64(seed), 11))
		n := newNarrowRoad(10, time.Duration(10+random.IntN(190))*time.Millisecond, true)
		n.room = time.Duration(30+random.IntN(800)) * time.Millisecond
		loses, use, pauses := 0.0, 1.0, false
		n.drops = func() bool { return random.Float64() < loses }
		run := func(while time.Duration) {
			for end := n.now.Add(while); n.now.Before(end); {
				if pauses && n.now.After(n.silent) && random.IntN(80) == 0 {
					n.silent = n.now.Add(time.Duration(60+random.IntN(240)) * time.Millisecond)
				}
				n.run(5*time.Millisecond, use)
				if n.r.knee > 0 && n.r.rate > n.r.knee {
					t.Fatalf("%d: a rate of %.2f Mbit/s, of which %.2f are let out", seed, n.r.rate/1e6, n.r.knee/1e6)
				}
			}
		}
		for range 8 {
			switch random.IntN(7) {
			case 0:
				n.carries = []float64{0.3e6, 1e6, 3e6, 10e6, 20e6}[random.IntN(5)]
			case 1:
				n.others = []float64{0, 0.5e6, 3e6, 9e6}[random.IntN(4)]
			case 2:
				n.files = []float64{0, 2e6, 8e6}[random.IntN(3)]
			case 3:
				n.outside = []float64{0, 5e6, 12e6}[random.IntN(3)]
			case 4:
				loses = []float64{0, 0.05, 0.3}[random.IntN(3)]
			case 5:
				use = []float64{0.02, 0.2, 0.7, 1}[random.IntN(4)]
			case 6:
				pauses = !pauses
			}
			run(time.Duration(200+random.IntN(2500)) * time.Millisecond)
		}
		n.carries, n.others, n.files, n.outside, loses, use, pauses = 10e6, 0, 0, 0, 0, 1, false
		for fine := n.now; n.r.rate < 7e6; {
			if run(10 * time.Millisecond); n.now.Sub(fine) > 15*time.Second {
				t.Errorf("%d: %.2f of 10 Mbit/s 15 s after the road has been fine again", seed, n.r.rate/1e6)
				break
			}
		}
	}
}

// What went out over one road has not arrived over another.
func TestNothingHasArrivedYetOnANewRoad(t *testing.T) {
	n := newNarrowRoad(10, 200*time.Millisecond, false)
	n.carries = 3e6
	n.run(500*time.Millisecond, 1)
	if len(n.r.came) == 0 || !n.r.swelled(n.now) {
		t.Fatal("nothing is known of what arrives")
	}
	n.r.knee = 3e6
	n.link.Road, n.link.RTT, n.onWay = "new", 45*time.Millisecond, nil
	n.run(5*time.Millisecond, 1)
	if len(n.r.came) > 0 || n.r.knee != 0 {
		t.Fatal("what the old road has carried counts for the new one")
	}
	n.carries, n.waiting = 10e6, 0
	for range 40 {
		if b := n.r.behind(n.now); b > 0 {
			t.Fatalf("pictures wait %v for a queue on the old road", b)
		}
		n.run(5*time.Millisecond, 1)
	}
}
