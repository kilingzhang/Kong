package remotertp

import (
	"bytes"
	"encoding/binary"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/rtcp"
	"kong/internal/kongproto"
)

func startSender(t *testing.T, cfg RemoteHostRTPSenderConfig) *RemoteHostRTPSender {
	t.Helper()
	cfg.SSRC = testSSRC
	s, err := NewRemoteHostRTPSender(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

func picture(n int, full bool, size int) kongproto.RemoteHostFrame {
	return kongproto.RemoteHostFrame{
		Codec: kongproto.RemoteHostCodecHEVC, Keyframe: full, PTSMicros: int64(n+1) * 16_667,
		Width: 1920, Height: 1080, Data: slicePicture(kongproto.RemoteHostCodecHEVC, full, size, n),
	}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("not within 3 s: %s", what)
}

// joinLinks connects two ends. lose decides which datagrams get lost.
func joinLinks(delay time.Duration, lose func(kind byte, payload []byte) bool) (host, viewer *fakeLink) {
	host, viewer = newFakeLink(), newFakeLink()
	cross := func(to *fakeLink) func(kind byte, payload []byte) {
		type datagram struct {
			kind    byte
			payload []byte
			at      time.Time
		}
		way := make(chan datagram, 1<<16)
		go func() {
			for d := range way {
				time.Sleep(time.Until(d.at))
				to.deliver(d.kind, d.payload)
			}
		}()
		return func(kind byte, payload []byte) {
			if lose == nil || !lose(kind, payload) {
				way <- datagram{kind, payload, time.Now().Add(delay)}
			}
		}
	}
	host.onSend, viewer.onSend = cross(viewer), cross(host)
	for _, l := range []*fakeLink{host, viewer} {
		l.reading.RTT = 2 * delay
	}
	return host, viewer
}

func startViewer(t *testing.T, link *fakeLink) *RemoteHostRTPReceiver {
	t.Helper()
	r, err := NewRemoteHostRTPReceiver(RemoteHostRTPReceiverConfig{Hub: link, SSRC: testSSRC})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	return r
}

// Every picture that is shown is whole, and hardly any is left out: only what
// comes before a full picture, once a packet got lost over and over.
func TestPicturesCrossALossyRoad(t *testing.T) {
	const pictures = 90
	var mu sync.Mutex
	n := 0
	host, viewer := joinLinks(20*time.Millisecond, func(byte, []byte) bool {
		mu.Lock()
		defer mu.Unlock()
		n++
		return n%13 == 0 || n%53 < 3 // single ones, and three in a row
	})
	r := startViewer(t, viewer)
	r.SetRTT(40 * time.Millisecond)
	var wantsFull atomic.Bool
	wantsFull.Store(true)
	s := startSender(t, RemoteHostRTPSenderConfig{Hub: host, Width: 1920, Height: 1080, OnPLI: func() { wantsFull.Store(true) }})
	sent := make(chan kongproto.RemoteHostFrame, pictures)
	go func() {
		defer close(sent)
		for i := range pictures {
			host.change(func(l *kongproto.LinkReading) { l.Lost += l.Sent/8 - min(l.Sent/8, l.Lost) })
			p := picture(i, wantsFull.Swap(false), 2500+i*100)
			sent <- p
			_ = s.SendFrame(p)
			time.Sleep(8 * time.Millisecond)
		}
	}()
	shown := 0
	for p := range sent {
		select {
		case got := <-r.Frames():
			for got.PTSMicros/1000 != p.PTSMicros/1000 {
				next, ok := <-sent
				if !ok {
					t.Fatalf("a picture at %d that was never sent", got.PTSMicros)
				}
				p = next
			}
			if !bytes.Equal(got.Data, p.Data) || got.Keyframe != p.Keyframe {
				t.Fatalf("another picture at %d", got.PTSMicros)
			}
			shown++
		case <-time.After(3 * time.Second):
			t.Fatalf("no picture after %d", shown)
		}
		if p.PTSMicros == int64(pictures)*16_667 {
			break
		}
	}
	if shown < pictures*8/10 {
		t.Errorf("only %d of %d pictures were shown", shown, pictures)
	}
	if st := s.Stats(); st.Parity == 0 || st.Asked == 0 {
		t.Errorf("%d parity packets and %d repeats on a road that loses every eighth packet", st.Parity, st.Asked)
	}
}

// The encoder decides which codec a picture has, also in the middle of a stream.
func TestPicturesOfAnyCodecArrive(t *testing.T) {
	host, viewer := joinLinks(time.Millisecond, nil)
	r := startViewer(t, viewer)
	s := startSender(t, RemoteHostRTPSenderConfig{Hub: host})
	for i, codec := range []kongproto.RemoteHostCodec{
		kongproto.RemoteHostCodecH264, kongproto.RemoteHostCodecH264,
		kongproto.RemoteHostCodecHEVC, kongproto.RemoteHostCodecHEVC,
		kongproto.RemoteHostCodecH264,
	} {
		p := picture(i, i%2 == 0, 5000)
		p.Codec, p.Data = codec, slicePicture(codec, p.Keyframe, 5000, i)
		if err := s.SendFrame(p); err != nil {
			t.Fatal(err)
		}
		select {
		case got := <-r.Frames():
			if got.Codec != codec || got.Keyframe != p.Keyframe || !bytes.Equal(got.Data, p.Data) {
				t.Fatalf("picture %d (%s) came as another one of %d bytes (%s)", i, codec, len(got.Data), got.Codec)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("picture %d (%s) never came", i, codec)
		}
	}
}

// A link takes smaller datagrams from one moment to the next, when it tries
// another road or when many packets got lost. What got lost must fit then as well.
func TestLostPacketsStillFitWhenTheLinkTakesSmallerOnes(t *testing.T) {
	const least = 1156 // of a QUIC packet of 1200 bytes, which every road takes
	var host *fakeLink
	take := func(most int) {
		host.mu.Lock()
		host.most = most
		host.mu.Unlock()
	}
	packets := 0
	host, viewer := joinLinks(5*time.Millisecond, func(kind byte, payload []byte) bool {
		if kind == kongproto.IrohDgramKindRTP {
			packets++
		}
		if packets < 12 || packets > 16 {
			return false
		}
		take(least)
		return true
	})
	take(1408)
	r := startViewer(t, viewer)
	var full atomic.Int64
	s := startSender(t, RemoteHostRTPSenderConfig{Hub: host, OnPLI: func() { full.Add(1) }})
	for i := range 4 {
		want := picture(i, i == 0, 9000)
		if err := s.SendFrame(want); err != nil {
			t.Fatal(err)
		}
		select {
		case got := <-r.Frames():
			if !bytes.Equal(got.Data, want.Data) {
				t.Fatalf("picture %d is another one", i)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("picture %d did not come", i)
		}
	}
	if n := full.Load(); n > 0 || packets < 20 {
		t.Fatalf("%d full pictures asked for, %d packets", n, packets)
	}
}

func TestSenderKeepsTheEncoderWaitingWhilePicturesDo(t *testing.T) {
	link := newFakeLink()
	link.change(func(l *kongproto.LinkReading) { l.Bandwidth = 16_000_000 })
	var mu sync.Mutex
	var holds []time.Duration
	s := startSender(t, RemoteHostRTPSenderConfig{Hub: link, OnHold: func(d time.Duration) {
		mu.Lock()
		holds = append(holds, d)
		mu.Unlock()
	}})
	if err := s.SendFrame(picture(0, true, 2000)); err != nil {
		t.Fatal(err)
	}
	if len(holds) != 0 {
		t.Fatalf("the encoder waits %v although nothing else does", holds)
	}
	// 120 KB wait: 60 ms at 16 Mbit/s.
	link.change(func(l *kongproto.LinkReading) { l.Waiting = 120_000 })
	done := make(chan error, 1)
	go func() { done <- s.SendFrame(picture(1, false, 2000)) }()
	held := func() time.Duration {
		mu.Lock()
		defer mu.Unlock()
		if len(holds) == 0 {
			return -1
		}
		return holds[len(holds)-1]
	}
	eventually(t, "the encoder waits", func() bool { return held() > 0 })
	if d := held(); d < 30*time.Millisecond || d > 60*time.Millisecond {
		t.Errorf("the encoder waits %v, want a little less than the 60 ms the road needs", d)
	}
	select {
	case <-done:
		t.Fatal("the picture went to the link although that has enough")
	case <-time.After(30 * time.Millisecond):
	}
	link.change(func(l *kongproto.LinkReading) { l.Waiting = 0 })
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	eventually(t, "the encoder goes on", func() bool { return held() == 0 })
	if st := s.Stats(); st.Holds != 1 || st.Held <= 0 {
		t.Errorf("%d waits of %v altogether recorded, want one", st.Holds, st.Held)
	}
}

// The link has nothing left to send and knows of nothing, but every round trip
// takes longer than the one before.
func TestSenderKeepsTheEncoderWaitingForWhatIsOnTheWay(t *testing.T) {
	link := newFakeLink()
	link.change(func(l *kongproto.LinkReading) { l.Bandwidth, l.RTT = 10_000_000, 40*time.Millisecond })
	var held atomic.Int64
	s := startSender(t, RemoteHostRTPSenderConfig{Hub: link, OnHold: func(d time.Duration) { held.Store(int64(max(d, time.Duration(held.Load())))) }})
	n := 0
	send := func(while time.Duration, longer float64) {
		t.Helper()
		for began := time.Now(); time.Since(began) < while; n++ {
			link.change(func(l *kongproto.LinkReading) {
				l.RTT = 40*time.Millisecond + time.Duration(longer*float64(time.Since(began))) + time.Duration(n)
			})
			if err := s.SendFrame(picture(n, false, 8000)); err != nil {
				t.Fatal(err)
			}
			time.Sleep(8 * time.Millisecond)
		}
	}
	send(700*time.Millisecond, 0)
	if d := time.Duration(held.Load()); d != 0 {
		t.Fatalf("the encoder waits %v on a free road", d)
	}
	send(700*time.Millisecond, 0.8)
	if d := time.Duration(held.Load()); d != holdAtMost {
		t.Fatalf("the encoder waits %v while hundreds of milliseconds are on the way, want %v", d, holdAtMost)
	}

	// The next picture has begun to go to the link, which has enough for now.
	link.change(func(l *kongproto.LinkReading) { l.Waiting = 40_000 })
	done := make(chan error, 1)
	go func() { done <- s.SendFrame(picture(n, false, 8000)) }()
	eventually(t, "a picture is on its way to the link", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.sending
	})
	held.Store(0)
	time.Sleep(10 * roomCheck)
	d := time.Duration(held.Load())
	link.change(func(l *kongproto.LinkReading) { l.Waiting = 0 })
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if d < holdAtMost/2 {
		t.Fatalf("the encoder waits only %v because a picture is on its way to the link", d)
	}
}

// Nobody asks the link anything between two pictures but the sender itself, and
// only while there can be an answer.
func TestSenderWatchesTheRoadUntilAPictureIsAnswered(t *testing.T) {
	link := newFakeLink()
	link.change(func(l *kongproto.LinkReading) { l.Bandwidth, l.RTT = 10_000_000, 100*time.Millisecond })
	var held atomic.Int64
	s := startSender(t, RemoteHostRTPSenderConfig{Hub: link, OnHold: func(d time.Duration) { held.Store(int64(d)) }})
	reads := func() int {
		link.mu.Lock()
		defer link.mu.Unlock()
		return link.reads
	}
	quiet := func(what string) {
		t.Helper()
		for end := time.Now().Add(3 * time.Second); time.Now().Before(end); {
			before := reads()
			time.Sleep(100 * time.Millisecond)
			if reads() == before {
				return
			}
		}
		t.Fatalf("%s: the link is still asked", what)
	}
	for i := range 3 {
		if err := s.SendFrame(picture(i, i == 0, 8000)); err != nil {
			t.Fatal(err)
		}
		before, began := reads(), time.Now()
		time.Sleep(110 * time.Millisecond)
		if n, most := reads()-before, int(time.Since(began)/roadLook); n < most/4 || n > most+2 {
			t.Fatalf("picture %d: the link was asked %d times in %v after it, want about %d", i, n, time.Since(began), most)
		}
		quiet("a picture that has been answered")
	}

	// A large one, whose packets are answered later and later.
	if err := s.SendFrame(picture(3, false, 60_000)); err != nil {
		t.Fatal(err)
	}
	for i := range 12 {
		link.change(func(l *kongproto.LinkReading) { l.RTT = 100*time.Millisecond + time.Duration(i+1)*20*time.Millisecond })
		time.Sleep(25 * time.Millisecond)
	}
	if held.Load() == 0 {
		t.Fatal("the encoder does not wait for a picture that is stuck on the way")
	}
	quiet("a picture that took long")

	// What a stream got through while someone else filled the road may say nothing,
	// so it waits for a look at the road, also while the screen stands still.
	link.change(func(l *kongproto.LinkReading) { l.RTT = 100 * time.Millisecond })
	s.mu.Lock()
	s.rate.knee, s.rate.guess, s.rate.trips = pictureRateMin, true, nil
	s.rate.filling.next = time.Now().Add(700 * time.Millisecond)
	s.mu.Unlock()
	fills := len(link.fills())
	if err := s.SendFrame(picture(4, false, 800)); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the road is looked at", func() bool { return len(link.fills()) > fills })
}

func TestSenderRepeatsWhatTheViewerMisses(t *testing.T) {
	link := newFakeLink()
	link.change(func(l *kongproto.LinkReading) { l.RTT = 60 * time.Millisecond })
	var full atomic.Int32
	s := startSender(t, RemoteHostRTPSenderConfig{Hub: link, OnPLI: func() { full.Add(1) }})
	if err := s.SendFrame(picture(0, true, 30_000)); err != nil {
		t.Fatal(err)
	}
	sent := link.take(kongproto.IrohDgramKindRTP)
	ask := func(seqs ...uint16) []RemoteHostBufferedDatagram {
		raw, err := rtcp.Marshal([]rtcp.Packet{&rtcp.TransportLayerNack{MediaSSRC: testSSRC, Nacks: rtcp.NackPairsFromSequenceNumbers(seqs)}})
		if err != nil {
			t.Fatal(err)
		}
		link.take()
		link.deliver(kongproto.IrohDgramKindRTCP, raw)
		out := link.take(kongproto.IrohDgramKindRTP)
		// The last packet may come again by itself in between.
		return slices.DeleteFunc(out, func(d RemoteHostBufferedDatagram) bool {
			return !slices.Contains(seqs, binary.BigEndian.Uint16(d.Payload[2:]))
		})
	}
	again := ask(3, 4, 9)
	if len(again) != 3 || !bytes.Equal(again[0].Payload, sent[3].Payload) || !bytes.Equal(again[2].Payload, sent[9].Payload) {
		t.Fatalf("%d packets repeated, want 3, 4 and 9", len(again))
	}
	if n := len(ask(3, 4, 9)); n != 0 {
		t.Fatalf("%d packets repeated while the first answer is on its way", n)
	}
	time.Sleep(80 * time.Millisecond)
	if n := len(ask(4)); n != 1 {
		t.Fatalf("%d packets repeated after a round trip, want one", n)
	}
	// On a road that loses many packets some get lost again and again. A full
	// picture would lose more of them.
	for i := range 4 {
		time.Sleep(80 * time.Millisecond)
		if n := len(ask(4)); n != 1 {
			t.Fatalf("%d packets repeated when one is missing for the time %d, want that one", n, i+3)
		}
	}
	if full.Load() != 0 {
		t.Fatal("a full picture instead of a few packets")
	}
	if n := len(ask(40_000)); n != 0 {
		t.Fatalf("%d packets repeated that were never sent", n)
	}
	// On a short and thin road the answer itself takes longer than the way.
	link.change(func(l *kongproto.LinkReading) { l.RTT, l.Bandwidth, l.Waiting = 5*time.Millisecond, 600_000, 4000 })
	s.rate.rate = 600_000
	if n := len(ask(5)); n != 1 {
		t.Fatalf("%d packets repeated on a thin road, want one", n)
	}
	time.Sleep(20 * time.Millisecond)
	if n := len(ask(5)); n != 0 {
		t.Fatalf("%d packets repeated while the first answer has not left the link", n)
	}
	time.Sleep(80 * time.Millisecond)
	if n := len(ask(5)); n != 1 {
		t.Fatalf("%d packets repeated after that, want one", n)
	}
}

// What the viewer misses goes out as the road has room for it, the oldest first,
// also between two pictures.
func TestRepeatsWaitForTheRoad(t *testing.T) {
	link := newFakeLink()
	s := startSender(t, RemoteHostRTPSenderConfig{Hub: link})
	send := func(n int, full bool, size int) []uint16 {
		t.Helper()
		link.take()
		if err := s.SendFrame(picture(n, full, size)); err != nil {
			t.Fatal(err)
		}
		return numbers(link.take(kongproto.IrohDgramKindRTP))
	}
	first := send(0, true, 30_000)
	busy := func(waiting int64) { link.change(func(l *kongproto.LinkReading) { l.Waiting = waiting }) }
	ask := func(seqs ...uint16) {
		t.Helper()
		raw, err := rtcp.Marshal([]rtcp.Packet{&rtcp.TransportLayerNack{MediaSSRC: testSSRC, Nacks: rtcp.NackPairsFromSequenceNumbers(seqs)}})
		if err != nil {
			t.Fatal(err)
		}
		link.deliver(kongproto.IrohDgramKindRTCP, raw)
	}
	// repeated returns what came again within a while. The last packet of a picture
	// may do so by itself.
	repeated := func(while time.Duration, last uint16) []uint16 {
		time.Sleep(while)
		return slices.DeleteFunc(numbers(link.take(kongproto.IrohDgramKindRTP)), func(seq uint16) bool { return seq == last })
	}
	want := func(what string, got []uint16, want ...uint16) {
		t.Helper()
		if !slices.Equal(got, want) {
			t.Fatalf("%s: packets %v came again, want %v", what, got, want)
		}
	}

	last := first[len(first)-1]
	time.Sleep(100 * time.Millisecond) // nobody looks at the road any more
	busy(500_000)
	ask(first[9])
	ask(first[3], first[4])
	ask(first[9])
	want("the link has enough", repeated(4*roadLook, last))
	busy(0)
	want("it has room again", repeated(20*roadLook, last), first[3], first[4], first[9])

	// They go before a picture that waits.
	busy(500_000)
	done := make(chan error, 1)
	go func() { done <- s.SendFrame(picture(1, false, 3000)) }()
	time.Sleep(4 * roomCheck)
	ask(first[7])
	busy(0)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if out := numbers(link.take(kongproto.IrohDgramKindRTP)); len(out) < 4 || out[0] != first[7] {
		t.Fatalf("packets %v go out, want %d and then the picture that waited", out, first[7])
	}

	// A picture nobody can show any more takes what was missing of it along.
	last += 3
	busy(500_000)
	ask(first[5])
	s.Drop()
	busy(0)
	want("the viewer needs a full picture", repeated(4*roadLook, last))
	second := send(2, true, 20_000)
	last = second[len(second)-1]
	ask(first[6], second[2])
	want("the full one is there", repeated(4*roadLook, last), second[2])

	// Full pictures are rare, and so many packets later their numbers begin again.
	third := send(3, false, 1<<15*1200)
	last = third[len(third)-1]
	ask(third[len(third)-10])
	want("long after a full picture", repeated(4*roadLook, last), third[len(third)-10])

	// Another viewer of the same screen has asked for this one.
	fourth := send(4, true, 20_000)
	last = fourth[len(fourth)-1]
	ask(third[len(third)-20])
	want("one that this viewer did not ask for", repeated(4*roadLook, last))
}

// numbers returns those of RTP packets.
func numbers(sent []RemoteHostBufferedDatagram) (seqs []uint16) {
	for _, d := range sent {
		seqs = append(seqs, binary.BigEndian.Uint16(d.Payload[2:]))
	}
	return seqs
}

// Many packets are missing. On a slow road a full picture is there sooner than all
// of them, if it is smaller.
func TestSenderPrefersAFullPictureToManyRepeats(t *testing.T) {
	for _, c := range []struct {
		what           string
		mbits          float64
		first          int // bytes of the full picture before
		missing        int
		repeated, full int
	}{
		{"a slow road", 1, 10_000, 60, 0, 1},
		{"a fast road", 100, 10_000, 60, 60, 0},
		{"soon there", 1, 10_000, 7, 7, 0},
		{"less than a full picture", 1, 90_000, 60, 60, 0},
	} {
		link := newFakeLink()
		link.change(func(l *kongproto.LinkReading) { l.Bandwidth, l.Relay = int64(c.mbits*1e6), true })
		var full atomic.Int32
		var s *RemoteHostRTPSender
		s = startSender(t, RemoteHostRTPSenderConfig{Hub: link, OnPLI: func() {
			full.Add(1)
			s.Drop()
		}})
		for i := range 9 {
			bytes := 10_000
			if i == 0 {
				bytes = c.first
			}
			if err := s.SendFrame(picture(i, i == 0, bytes)); err != nil {
				t.Fatal(err)
			}
		}
		link.take()
		var missing []uint16
		for i := range c.missing {
			missing = append(missing, uint16(i))
		}
		raw, err := rtcp.Marshal([]rtcp.Packet{&rtcp.TransportLayerNack{MediaSSRC: testSSRC, Nacks: rtcp.NackPairsFromSequenceNumbers(missing)}})
		if err != nil {
			t.Fatal(err)
		}
		link.deliver(kongproto.IrohDgramKindRTCP, raw)
		time.Sleep(20 * roadLook)
		sent := numbers(link.take(kongproto.IrohDgramKindRTP))
		repeated := len(slices.DeleteFunc(sent, func(seq uint16) bool { return !slices.Contains(missing, seq) }))
		if repeated != c.repeated || int(full.Load()) != c.full {
			t.Errorf("%s: %d packets repeated and %d full pictures, want %d and %d", c.what, repeated, full.Load(), c.repeated, c.full)
		}
	}
}

func TestSenderGivesUpAPictureNobodyCanShow(t *testing.T) {
	link := newFakeLink()
	link.change(func(l *kongproto.LinkReading) { l.Bandwidth = 1_000_000 })
	var released atomic.Bool
	s := startSender(t, RemoteHostRTPSenderConfig{Hub: link, OnHold: func(d time.Duration) { released.Store(d == 0) }})
	if err := s.SendFrame(picture(0, true, 2000)); err != nil {
		t.Fatal(err)
	}
	link.take()
	link.change(func(l *kongproto.LinkReading) { l.Waiting = 100_000 })
	done := make(chan error, 1)
	go func() { done <- s.SendFrame(picture(1, false, 50_000)) }()
	time.Sleep(30 * time.Millisecond)
	s.Drop()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("the picture still waits for the road")
	}
	if !released.Load() {
		t.Error("the encoder still waits")
	}
	if n := len(link.take(kongproto.IrohDgramKindRTP)); n > 2 {
		t.Fatalf("%d packets of a picture nobody can show", n)
	}
	// Those before the next full one go nowhere, even when there is room.
	link.change(func(l *kongproto.LinkReading) { l.Waiting = 0 })
	if err := s.SendFrame(picture(2, false, 5000)); err != nil {
		t.Fatal(err)
	}
	if n := len(link.take(kongproto.IrohDgramKindRTP)); n > 1 {
		t.Fatalf("%d packets before the full picture", n)
	}
	if err := s.SendFrame(picture(3, true, 5000)); err != nil {
		t.Fatal(err)
	}
	if n := len(link.take(kongproto.IrohDgramKindRTP)); n < 5 {
		t.Fatalf("%d packets of the full picture, want all", n)
	}
}

func TestSenderMakesAFullPictureWhenManyPacketsGetLostAtOnce(t *testing.T) {
	link := newFakeLink()
	var full atomic.Int32
	s := startSender(t, RemoteHostRTPSenderConfig{Hub: link, Width: 1920, Height: 1080, OnPLI: func() { full.Add(1) }})
	for i := range 30 {
		if err := s.SendFrame(picture(i, i == 0, 3000)); err != nil {
			t.Fatal(err)
		}
		time.Sleep(4 * time.Millisecond)
	}
	link.change(func(l *kongproto.LinkReading) { l.Lost += 5 })
	if err := s.SendFrame(picture(30, false, 3000)); err != nil {
		t.Fatal(err)
	}
	if full.Load() != 0 {
		t.Fatal("a full picture for five lost packets")
	}
	link.change(func(l *kongproto.LinkReading) { l.Lost += 90 })
	if err := s.SendFrame(picture(31, false, 3000)); err != nil {
		t.Fatal(err)
	}
	if full.Load() == 0 {
		t.Fatal("no full picture although the road was silent")
	}
}

func TestSenderRepeatsTheLastPacketWhenNothingFollows(t *testing.T) {
	link := newFakeLink()
	s := startSender(t, RemoteHostRTPSenderConfig{Hub: link})
	if err := s.SendFrame(picture(0, true, 3000)); err != nil {
		t.Fatal(err)
	}
	sent := link.take(kongproto.IrohDgramKindRTP)
	last := sent[len(sent)-1].Payload
	time.Sleep(150 * time.Millisecond)
	again := link.take(kongproto.IrohDgramKindRTP)
	if len(again) != 2 {
		t.Fatalf("the last packet came %d times more within 150 ms, want 2", len(again))
	}
	for _, d := range again {
		if !bytes.Equal(d.Payload, last) {
			t.Fatal("another packet was repeated")
		}
	}
	// While pictures follow each other that is not needed.
	most := 10
	for i := range 10 {
		if err := s.SendFrame(picture(i+1, false, 500)); err != nil {
			t.Fatal(err)
		}
		sent := time.Now()
		time.Sleep(8 * time.Millisecond)
		if time.Since(sent) >= repeatWaits[0] {
			most += len(repeatWaits) // on a busy computer they do not
		}
	}
	if n := len(link.take(kongproto.IrohDgramKindRTP)); n < 10 || n > most {
		t.Fatalf("%d packets for 10 pictures of one packet each", n)
	}
}

func TestSoundPassesAPictureThatWaits(t *testing.T) {
	link := newFakeLink()
	link.change(func(l *kongproto.LinkReading) { l.Waiting = 500_000 })
	s := startSender(t, RemoteHostRTPSenderConfig{Hub: link})
	go func() { _ = s.SendFrame(picture(0, true, 50_000)) }()
	time.Sleep(10 * time.Millisecond)
	if err := s.SendAudio(kongproto.RemoteHostFrame{Codec: kongproto.RemoteHostCodecAAC, PTSMicros: 5, Data: []byte{1, 2, 3}}); err != nil {
		t.Fatal(err)
	}
	if n := len(link.take(kongproto.IrohDgramKindAudio)); n != 1 {
		t.Fatalf("%d sound packets went out", n)
	}
}

// The link chooses its road for the pictures as long as the stream lasts, also
// while the screen stands still.
func TestSenderAsksForARoadThatCarriesThePictures(t *testing.T) {
	link := newFakeLink()
	look := LookAtRoad(link)
	s, err := NewRemoteHostRTPSender(RemoteHostRTPSenderConfig{Hub: link, Look: look})
	if err != nil {
		t.Fatal(err)
	}
	asked := func() []roadAsked {
		link.mu.Lock()
		defer link.mu.Unlock()
		return append([]roadAsked(nil), link.asked...)
	}
	time.Sleep(4*chooseEvery + chooseEvery/2)
	got := asked()
	if len(got) < 4 || len(got) > 6 || got[0] != (roadAsked{fullSizeRate, 0}) || got[len(got)-1] != got[0] {
		t.Fatalf("asked for %v, want pictures of full size: before the first picture, at once and again and again", got)
	}
	// A look has shown that the road carries less.
	link.change(func(l *kongproto.LinkReading) { l.Bandwidth, l.Full = 1_000_000, 1_000_000 })
	eventually(t, "the link hears that its road is thin", func() bool {
		_ = s.SendFrame(picture(0, false, 2000))
		got := asked()
		return got[len(got)-1] == roadAsked{fullSizeRate, 850_000}
	})
	s.Close()
	time.Sleep(chooseEvery)
	n := len(asked())
	time.Sleep(2 * chooseEvery)
	if got := asked(); len(got) != n {
		t.Fatalf("asked for %v although the stream is over", got)
	}
}

func TestSenderNeedsALinkThatTakesPictures(t *testing.T) {
	if _, err := NewRemoteHostRTPSender(RemoteHostRTPSenderConfig{}); err == nil {
		t.Error("a sender without a link")
	}
	link := newFakeLink()
	link.most = RemoteHostRTPMinDatagramMTU - 1
	if _, err := NewRemoteHostRTPSender(RemoteHostRTPSenderConfig{Hub: link}); err == nil {
		t.Error("a sender on a link that takes hardly anything")
	}
	link.most = 0
	early, err := NewRemoteHostRTPSender(RemoteHostRTPSenderConfig{Hub: link})
	if err != nil {
		t.Fatalf("no sender while the link is being made anew: %v", err)
	}
	early.Close()
	link.most = 1200
	s := startSender(t, RemoteHostRTPSenderConfig{Hub: link})
	s.Close()
	s.Close()
	if err := s.SendFrame(picture(0, true, 3000)); err == nil {
		t.Error("a picture went out after the end")
	}
}
