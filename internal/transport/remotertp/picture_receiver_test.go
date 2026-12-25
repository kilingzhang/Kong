package remotertp

import (
	"bytes"
	"container/heap"
	"encoding/binary"
	"slices"
	"testing"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"kong/internal/kongproto"
	"pgregory.net/rapid"
)

// testViewer drives a receiver with a clock of its own.
type testViewer struct {
	r     *RemoteHostRTPReceiver
	link  *fakeLink
	now   time.Time
	got   []kongproto.RemoteHostFrame
	asked []uint16 // packets
	full  int      // requests for a full picture
	other int      // other reports
}

func newTestViewer() *testViewer {
	link := newFakeLink()
	return &testViewer{
		r:    newReceiver(RemoteHostRTPReceiverConfig{Hub: link, SSRC: testSSRC}),
		link: link,
		now:  time.Unix(1_700_000_000, 0),
	}
}

func (v *testViewer) take(kind byte, raw []byte) {
	v.r.take(v.now, RemoteHostBufferedDatagram{Kind: kind, Payload: raw})
	v.collect()
}

func (v *testViewer) takeAll(pkts []testPacket, but ...int) {
	for i, p := range pkts {
		left := false
		for _, b := range but {
			left = left || b == i
		}
		if !left {
			v.take(kongproto.IrohDgramKindRTP, p.raw)
		}
	}
}

func (v *testViewer) collect() {
	for more := true; more; {
		select {
		case f := <-v.r.frames:
			v.got = append(v.got, f)
		default:
			more = false
		}
	}
	for _, d := range v.link.take(kongproto.IrohDgramKindRTCP) {
		pkts, _ := rtcp.Unmarshal(d.Payload)
		for _, p := range pkts {
			switch p := p.(type) {
			case *rtcp.PictureLossIndication:
				v.full++
			case *rtcp.TransportLayerNack:
				for _, pair := range p.Nacks {
					v.asked = append(v.asked, pair.PacketList()...)
				}
			default:
				v.other++
			}
		}
	}
}

// pass lets time go by.
func (v *testViewer) pass(d time.Duration) {
	for end := v.now.Add(d); v.now.Before(end); {
		v.now = v.now.Add(lookAgain)
		v.r.look(v.now)
		v.collect()
	}
}

func (v *testViewer) forget() { v.got, v.asked, v.full = nil, nil, 0 }

// slicePicture returns the bytes of a picture of one slice, other ones for every
// seed.
func slicePicture(codec kongproto.RemoteHostCodec, full bool, size, seed int) []byte {
	nal := make([]byte, size)
	for i := range nal {
		nal[i] = byte(i*31 + 7)
	}
	binary.BigEndian.PutUint32(nal[4:], uint32(seed)|1<<30)
	header := []byte{0x41, 0x9a}
	switch {
	case codec == kongproto.RemoteHostCodecHEVC && full:
		header = []byte{19 << 1, 1, 0xa0}
	case codec == kongproto.RemoteHostCodecHEVC:
		header = []byte{1 << 1, 1, 0xd0}
	case full:
		header = []byte{0x65, 0x88}
	}
	copy(nal, header)
	sanitizeNALBody(nal[len(header):])
	return avccFromNALs([][]byte{nal})
}

// next adds one picture of n packets to a stream.
func (s *testStream) next(t *testing.T, full bool, packets int) []testPacket {
	t.Helper()
	pkts, err := s.add(slicePicture(s.codec, full, packets*(s.mtu-3)-100, len(s.pictures)), full, 1500)
	if err != nil {
		t.Fatal(err)
	}
	if len(pkts) != packets {
		t.Fatalf("a picture of %d packets, want %d", len(pkts), packets)
	}
	return pkts
}

// bothCodecs runs a test with a stream whose numbers and timestamps begin again
// at zero on the way.
func bothCodecs(t *testing.T, f func(t *testing.T, s *testStream, v *testViewer)) {
	for _, codec := range []kongproto.RemoteHostCodec{kongproto.RemoteHostCodecH264, kongproto.RemoteHostCodecHEVC} {
		t.Run(string(codec), func(t *testing.T) {
			v := newTestViewer()
			v.expect(65500)
			f(t, newTestStream(codec, 1000, 65500, 1<<32-4000), v)
		})
	}
}

// expect has the stream begin with another number than zero.
func (v *testViewer) expect(seq uint16) {
	v.r.join(v.now, seq)
	v.r.window.begin(v.r.window.number(seq))
	v.r.needFull = false
}

// wantShown checks which pictures of the stream have been shown.
func (v *testViewer) wantShown(t *testing.T, s *testStream, want ...int) {
	t.Helper()
	shown, err := s.shown(v.got)
	if err != nil {
		t.Fatal(err)
	}
	if len(shown) != len(want) {
		t.Fatalf("pictures %v shown, want %v", shown, want)
	}
	for i := range want {
		if shown[i] != want[i] {
			t.Fatalf("pictures %v shown, want %v", shown, want)
		}
	}
}

func TestReceiverAsksForAMissingPacketOncePerRoundTrip(t *testing.T) {
	bothCodecs(t, func(t *testing.T, s *testStream, v *testViewer) {
		v.r.SetRTT(80 * time.Millisecond)
		v.takeAll(s.next(t, true, 4))
		lost := s.next(t, false, 5)
		v.takeAll(lost, 2)
		v.takeAll(s.next(t, false, 3))
		v.wantShown(t, s, 0)
		v.pass(2 * lookAgain)
		if len(v.asked) != 1 || v.asked[0] != lost[2].seq {
			t.Fatalf("asked for %v, want %d", v.asked, lost[2].seq)
		}
		v.pass(80 * time.Millisecond)
		if len(v.asked) != 1 {
			t.Fatalf("asked %d times within a round trip", len(v.asked))
		}
		v.pass(30 * time.Millisecond)
		if len(v.asked) != 2 {
			t.Fatalf("asked %d times after a round trip without an answer, want 2", len(v.asked))
		}
		v.take(kongproto.IrohDgramKindRTP, lost[2].raw)
		v.wantShown(t, s, 0, 1, 2)
		v.pass(time.Second)
		if v.full != 0 || len(v.asked) != 2 {
			t.Fatalf("asked for %d packets and %d full pictures with nothing missing", len(v.asked), v.full)
		}
		if n := v.r.NetworkStats(); n.WindowPackets != 0 && n.NACKRecoveredPkts != 1 {
			t.Fatalf("unexpected statistics %+v", n)
		}
	})
}

func TestReceiverWaitsAMomentForPacketsOutOfOrder(t *testing.T) {
	bothCodecs(t, func(t *testing.T, s *testStream, v *testViewer) {
		pkts := s.next(t, true, 6)
		for _, i := range []int{1, 0, 3, 2, 5, 5, 4, 0} {
			v.take(kongproto.IrohDgramKindRTP, pkts[i].raw)
		}
		v.wantShown(t, s, 0)
		v.pass(time.Second)
		if v.full != 0 || len(v.asked) != 0 {
			t.Fatalf("asked for %d packets and %d full pictures", len(v.asked), v.full)
		}
	})
}

func TestReceiverFetchesTheBeginningOfAStream(t *testing.T) {
	for _, codec := range []kongproto.RemoteHostCodec{kongproto.RemoteHostCodecH264, kongproto.RemoteHostCodecHEVC} {
		for _, lost := range [][]int{{0}, {0, 1, 2, 3}, {0, 1, 2, 3, 4, 5}} {
			s, v := newTestStream(codec, 1000, 0, 0), newTestViewer()
			v.r.SetRTT(100 * time.Millisecond)
			pkts := s.next(t, true, 6)
			v.takeAll(pkts, lost...)
			v.takeAll(s.next(t, false, 2))
			v.pass(2 * lookAgain)
			if len(v.asked) != len(lost) || v.full != 0 {
				t.Fatalf("%s: asked for %v and %d full pictures, want %v", codec, v.asked, v.full, lost)
			}
			for _, i := range lost {
				v.take(kongproto.IrohDgramKindRTP, pkts[i].raw)
			}
			v.wantShown(t, s, 0, 1)
		}
	}
}

func TestReceiverAsksForAStreamOfWhichNothingComes(t *testing.T) {
	v := newTestViewer()
	v.pass(silentStart)
	if v.full != 0 {
		t.Fatal("asked for a full picture while the first one may still come")
	}
	v.pass(3 * silentStart)
	if v.full == 0 {
		t.Fatal("nothing came, and nobody asked for it")
	}
	s := newTestStream(kongproto.RemoteHostCodecHEVC, 1000, 0, 0)
	v.takeAll(s.next(t, true, 3))
	v.wantShown(t, s, 0)
}

// A viewer that joins later waits for the next full picture.
func TestReceiverJoinsAStreamThatRuns(t *testing.T) {
	bothCodecs(t, func(t *testing.T, s *testStream, _ *testViewer) {
		v := newTestViewer()
		s.seq = 40_000
		v.takeAll(s.next(t, false, 3), 0)
		v.takeAll(s.next(t, false, 1))
		v.pass(time.Second)
		if len(v.got) != 0 || len(v.asked) != 0 || v.full == 0 {
			t.Fatalf("%d pictures shown, asked for %d packets and %d full pictures", len(v.got), len(v.asked), v.full)
		}
		v.takeAll(s.next(t, true, 3))
		v.takeAll(s.next(t, false, 1))
		v.wantShown(t, s, 2, 3)
	})
}

func TestReceiverWorksOutALostEndFromParity(t *testing.T) {
	bothCodecs(t, func(t *testing.T, s *testStream, v *testViewer) {
		v.takeAll(s.next(t, true, 3))
		pkts := s.next(t, false, 4)
		v.takeAll(pkts, 2, 3)
		var raws [][]byte
		for _, p := range pkts {
			raws = append(raws, p.raw)
		}
		v.take(kongproto.IrohDgramKindParity, encodeParity(130, pkts[0].seq, raws))
		v.wantShown(t, s, 0)
		v.take(kongproto.IrohDgramKindParity, encodeParity(131, pkts[0].seq, raws))
		v.wantShown(t, s, 0, 1)
		v.pass(time.Second)
		if len(v.asked) != 0 {
			t.Fatalf("asked for %v although parity gave it back", v.asked)
		}
	})
}

func TestReceiverAsksForALostEndOnceParityTellsOfIt(t *testing.T) {
	bothCodecs(t, func(t *testing.T, s *testStream, v *testViewer) {
		v.takeAll(s.next(t, true, 3))
		pkts := s.next(t, false, 4)
		v.takeAll(pkts, 2, 3)
		v.take(kongproto.IrohDgramKindParity, encodeParity(130, pkts[0].seq, [][]byte{pkts[0].raw, pkts[1].raw, pkts[2].raw, pkts[3].raw}))
		v.pass(4 * lookAgain)
		if len(v.asked) != 2 {
			t.Fatalf("asked for %v, want the two packets at the end", v.asked)
		}
		// One of them is enough, together with the parity.
		v.take(kongproto.IrohDgramKindRTP, pkts[3].raw)
		v.wantShown(t, s, 0, 1)
	})
}

func TestReceiverGoesOnWithAFullPicture(t *testing.T) {
	bothCodecs(t, func(t *testing.T, s *testStream, v *testViewer) {
		v.takeAll(s.next(t, true, 3))
		late := s.next(t, false, 4)
		v.takeAll(late, 1)
		v.takeAll(s.next(t, false, 2))
		full := s.next(t, true, 5)
		v.takeAll(full, 4)
		v.wantShown(t, s, 0)
		v.takeAll(full[4:])
		v.wantShown(t, s, 0, 3)
		v.take(kongproto.IrohDgramKindRTP, late[1].raw)
		v.takeAll(s.next(t, false, 1))
		v.wantShown(t, s, 0, 3, 4)
		v.pass(time.Second)
		if len(v.asked) != 0 || v.full != 0 {
			t.Fatalf("asked for %v and %d full pictures after a full one had come", v.asked, v.full)
		}
	})
}

// Where a full picture begins may only be known from the packet before it. When
// that one comes last, nothing else follows on a still screen.
func TestReceiverShowsAFullPictureOnceItsBeginningIsKnown(t *testing.T) {
	s := newTestStream(kongproto.RemoteHostCodecH264, 1000, 0, 0)
	v := newTestViewer()
	v.takeAll(s.next(t, true, 2))
	before := s.next(t, false, 4)
	v.takeAll(before, 1, 3)
	s.codec = kongproto.RemoteHostCodecHEVC // no picture has begun like this one yet
	v.takeAll(s.next(t, true, 3))
	v.wantShown(t, s, 0)
	v.takeAll(before[3:])
	v.wantShown(t, s, 0, 2)
}

func TestReceiverFollowsAHostThatGivesAPictureUp(t *testing.T) {
	bothCodecs(t, func(t *testing.T, s *testStream, v *testViewer) {
		v.takeAll(s.next(t, true, 3))
		given := s.next(t, false, 6)
		v.takeAll(given[:3])
		// The host stops there: the numbers go on with the next picture.
		s.packets, s.seq = s.packets[:len(s.packets)-3], s.seq-3
		full := s.next(t, true, 4)
		v.takeAll(full, 0)
		v.wantShown(t, s, 0)
		v.take(kongproto.IrohDgramKindRTP, full[0].raw)
		v.wantShown(t, s, 0, 2)
		v.takeAll(s.next(t, false, 2))
		v.wantShown(t, s, 0, 2, 3)
		v.pass(time.Second)
		if len(v.asked) != 0 || v.full != 0 {
			t.Fatalf("asked for %v and %d full pictures", v.asked, v.full)
		}
	})
}

func TestReceiverAsksForAFullPictureWhenTooMuchIsMissing(t *testing.T) {
	bothCodecs(t, func(t *testing.T, s *testStream, v *testViewer) {
		v.r.SetRTT(40 * time.Millisecond)
		v.takeAll(s.next(t, true, 3))
		v.pass(time.Second)
		v.forget()
		for range 20 {
			s.next(t, false, 4) // none of them arrives
		}
		v.takeAll(s.next(t, false, 2))
		v.pass(2 * lookAgain)
		if v.full != 1 {
			t.Fatalf("%d requests for a full picture, want 1", v.full)
		}
		v.pass(200 * time.Millisecond)
		if v.full != 1 {
			t.Fatalf("%d requests before the first could be answered", v.full)
		}
		if len(v.asked) != 0 {
			t.Fatalf("asked for %v, which the host does not repeat before the full picture", v.asked)
		}
		v.pass(500 * time.Millisecond)
		if v.full < 2 {
			t.Fatal("no second request although nothing came")
		}
		v.got = nil
		v.takeAll(s.next(t, true, 5))
		v.takeAll(s.next(t, false, 1))
		v.wantShown(t, s, len(s.pictures)-2, len(s.pictures)-1)
	})
}

// Once a part of a full picture has come, nothing before it is of use any more.
// However much is missing there, that is no reason for another full one.
func TestReceiverAsksForNothingBeforeTheNewestFullPicture(t *testing.T) {
	bothCodecs(t, func(t *testing.T, s *testStream, v *testViewer) {
		v.r.SetRTT(100 * time.Millisecond)
		v.takeAll(s.next(t, true, 3))
		v.pass(time.Second)
		v.forget()
		for range 20 {
			s.next(t, false, 4) // none of them arrives
		}
		full := s.next(t, true, 6)
		v.takeAll(full, 2, 4)
		after := s.next(t, false, 3)
		v.takeAll(after, 1)
		v.pass(300 * time.Millisecond)
		lost := []uint16{full[2].seq, full[4].seq, after[1].seq}
		for _, seq := range v.asked {
			if !slices.Contains(lost, seq) {
				t.Fatalf("asked for %d, want only %v", seq, lost)
			}
		}
		if len(v.asked) < len(lost) || v.full != 0 {
			t.Fatalf("asked for %v and %d full pictures, want %v", v.asked, v.full, lost)
		}
		v.takeAll([]testPacket{full[2], full[4], after[1]})
		v.wantShown(t, s, len(s.pictures)-2, len(s.pictures)-1)
	})
}

func TestReceiverBeginsAgainAfterASilence(t *testing.T) {
	bothCodecs(t, func(t *testing.T, s *testStream, v *testViewer) {
		v.takeAll(s.next(t, true, 3))
		v.takeAll(s.next(t, false, 1))
		v.forget()
		for range 100 {
			s.next(t, false, 50)
		}
		v.takeAll(s.next(t, false, 2))
		v.takeAll(s.next(t, true, 4))
		v.takeAll(s.next(t, false, 2))
		v.wantShown(t, s, len(s.pictures)-2, len(s.pictures)-1)
	})
}

func TestReceiverAsksForNoFullPictureWhileNobodyLooks(t *testing.T) {
	bothCodecs(t, func(t *testing.T, s *testStream, v *testViewer) {
		v.r.SetBackground(true)
		v.takeAll(s.next(t, true, 3))
		for range 40 {
			s.next(t, false, 4)
		}
		v.takeAll(s.next(t, false, 1))
		v.pass(3 * time.Second)
		if v.full != 0 {
			t.Fatalf("%d requests for a full picture in the background", v.full)
		}
		v.r.SetBackground(false)
		v.pass(2 * lookAgain)
		if v.full != 1 {
			t.Fatalf("%d requests for a full picture once someone looks, want 1", v.full)
		}
	})
}

func TestReceiverGoesOnWithAFullPictureWhenNobodyTookTheLastOnes(t *testing.T) {
	s := newTestStream(kongproto.RemoteHostCodecHEVC, 1000, 0, 0)
	v := newTestViewer()
	now := v.now
	take := func(pkts []testPacket) {
		for _, p := range pkts {
			v.r.take(now, RemoteHostBufferedDatagram{Kind: kongproto.IrohDgramKindRTP, Payload: p.raw})
		}
	}
	take(s.next(t, true, 2))
	for range cap(v.r.frames) + 5 {
		take(s.next(t, false, 1))
	}
	take(s.next(t, true, 2))
	take(s.next(t, false, 1))
	v.collect()
	v.wantShown(t, s, len(s.pictures)-2, len(s.pictures)-1)
}

// An encoder that cannot make what was asked for makes something else, from the
// first picture or later. The packets say so, and nothing is asked for again.
func TestReceiverTakesAnotherCodec(t *testing.T) {
	s := newTestStream(kongproto.RemoteHostCodecHEVC, 1000, 0, 0)
	v := newTestViewer()
	v.takeAll(s.next(t, true, 2))
	v.takeAll(s.next(t, false, 2))
	v.r.SetSize(1280, 720)
	s.codec = kongproto.RemoteHostCodecH264
	last := s.next(t, true, 3)
	v.takeAll(last, 1)
	v.takeAll(s.next(t, false, 2))
	v.takeAll(last[1:2])
	v.wantShown(t, s, 0, 1, 2, 3)
	if v.got[3].Width != 1280 || v.got[3].Height != 720 {
		t.Fatalf("pictures of %dx%d", v.got[3].Width, v.got[3].Height)
	}
	if v.full != 0 {
		t.Fatalf("asked for %d full pictures", v.full)
	}
}

func TestReceiverHandsOnSoundInOrder(t *testing.T) {
	var heard []int64
	v := newTestViewer()
	v.r.onAudio = func(data []byte, pts int64) {
		if !bytes.Equal(data, []byte{1, 2, 3}) {
			t.Errorf("wrong sound % x", data)
		}
		heard = append(heard, pts)
	}
	for _, pts := range []int64{100, 200, 150, 200, 300} {
		v.take(kongproto.IrohDgramKindAudio, encodeRemoteHostAudioDatagram(pts, 48000, 2, []byte{1, 2, 3}))
	}
	if len(heard) != 3 || heard[0] != 100 || heard[1] != 200 || heard[2] != 300 {
		t.Fatalf("heard %v", heard)
	}
}

// Hosts up to 0.2.69-beta.6 set their rate by reports of when packets arrived.
func TestReceiverReportsArrivalsToOlderHosts(t *testing.T) {
	s := newTestStream(kongproto.RemoteHostCodecHEVC, 1000, 0, 0)
	v := newTestViewer()
	v.takeAll(s.next(t, true, 2))
	v.pass(200 * time.Millisecond)
	if v.other != 0 {
		t.Fatalf("%d reports to a host that asks for none", v.other)
	}
	for i, p := range s.next(t, false, 5) {
		var pkt rtp.Packet
		if err := pkt.Unmarshal(p.raw); err != nil {
			t.Fatal(err)
		}
		number, err := rtp.TransportCCExtension{TransportSequence: uint16(i)}.Marshal()
		if err != nil {
			t.Fatal(err)
		}
		if err := pkt.SetExtension(arrivalExtension, number); err != nil {
			t.Fatal(err)
		}
		raw, err := pkt.Marshal()
		if err != nil {
			t.Fatal(err)
		}
		v.take(kongproto.IrohDgramKindRTP, raw)
	}
	v.pass(200 * time.Millisecond)
	if v.other == 0 {
		t.Fatal("no report of the arrivals")
	}
	v.wantShown(t, s, 0, 1)
}

func TestReceiverStatistics(t *testing.T) {
	s := newTestStream(kongproto.RemoteHostCodecHEVC, 1000, 0, 0)
	v := newTestViewer()
	v.now = time.Now()
	v.takeAll(s.next(t, true, 10))
	lost := s.next(t, false, 10)
	v.takeAll(lost, 3, 8)
	v.pass(2 * lookAgain)
	v.take(kongproto.IrohDgramKindRTP, lost[3].raw)
	n := v.r.NetworkStats()
	if n.WindowPackets != 20 || n.NACKRecoveredPkts != 1 || n.EffectiveLossPct != 5 || n.RawLossPct != 10 {
		t.Fatalf("unexpected statistics %+v", n)
	}
}

// roadEvent is something that happens at a time.
type roadEvent struct {
	at    time.Time
	order int
	do    func()
}

type roadEvents []roadEvent

func (q roadEvents) Len() int { return len(q) }
func (q roadEvents) Less(i, j int) bool {
	if q[i].at.Equal(q[j].at) {
		return q[i].order < q[j].order
	}
	return q[i].at.Before(q[j].at)
}
func (q roadEvents) Swap(i, j int) { q[i], q[j] = q[j], q[i] }
func (q *roadEvents) Push(x any)   { *q = append(*q, x.(roadEvent)) }
func (q *roadEvents) Pop() any {
	last := (*q)[len(*q)-1]
	*q = (*q)[:len(*q)-1]
	return last
}

// TestProp_ReceiverShowsTheNewestPictureOverAnyRoad sends pictures over a road
// that loses, repeats and swaps packets in both directions, with and without
// parity. Whatever is shown is whole, in order and never without the picture it
// builds on, and in the end the newest one is there. A road that does not lose
// anything shows all of them, and nobody asks for anything.
func TestProp_ReceiverShowsTheNewestPictureOverAnyRoad(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		s := drawStream(t)
		v := newTestViewer()
		if s.seq != 0 {
			v.expect(s.seq)
		}
		trip := time.Duration(rapid.IntRange(2, 200).Draw(t, "trip")) * time.Millisecond
		if rapid.Bool().Draw(t, "tripKnown") {
			v.r.SetRTT(trip)
		}
		loss := rapid.SampledFrom([]int{0, 0, 1, 5, 20}).Draw(t, "loss")
		jitter := rapid.IntRange(0, 25).Draw(t, "jitter")
		if loss == 0 {
			jitter = min(jitter, 2)
		}
		parity := rapid.IntRange(0, 2).Draw(t, "parity")

		var queue roadEvents
		order := 0
		later := func(d time.Duration, do func()) {
			order++
			heap.Push(&queue, roadEvent{v.now.Add(d), order, do})
		}
		// The same packet or request gets lost three times in a row at most.
		type item struct {
			kind byte
			seq  uint16
		}
		lost := map[item]int{}
		cross := func(what item, arrive func()) {
			copies := 1
			if rapid.IntRange(0, 19).Draw(t, "twice") == 0 {
				copies = 2
			}
			for range copies {
				if rapid.IntRange(0, 99).Draw(t, "roll") < loss && lost[what] < 3 {
					lost[what]++
					continue
				}
				lost[what] = 0
				later(trip/2+time.Duration(rapid.IntRange(0, jitter).Draw(t, "late"))*time.Millisecond, arrive)
			}
		}
		send := func(kind byte, raw []byte) {
			what := item{kind: kind}
			if kind == kongproto.IrohDgramKindRTP {
				what.seq = binary.BigEndian.Uint16(raw[2:])
			}
			cross(what, func() { v.take(kind, raw) })
		}
		wantsFull := false
		number := byte(0)
		picture := func(full bool) {
			pkts := s.draw(t, full, 3000)
			newest, after := len(s.pictures), time.Duration(0)
			for _, wait := range repeatWaits {
				after += wait
				later(after, func() {
					if len(s.pictures) == newest {
						send(kongproto.IrohDgramKindRTP, pkts[len(pkts)-1].raw)
					}
				})
			}
			for _, p := range pkts {
				send(kongproto.IrohDgramKindRTP, p.raw)
			}
			for range parity {
				last := s.packets[max(0, len(s.packets)-rapid.IntRange(1, 20).Draw(t, "covered")):]
				var raws [][]byte
				for _, p := range last {
					raws = append(raws, p.raw)
				}
				send(kongproto.IrohDgramKindParity, encodeParity(128|number, last[0].seq, raws))
				number++
			}
		}
		for i := range rapid.IntRange(1, 25).Draw(t, "pictures") {
			later(time.Duration(i)*17*time.Millisecond, func() {
				picture(i == 0 || wantsFull)
				wantsFull = false
			})
		}
		lastSent := v.now.Add(25 * 17 * time.Millisecond)

		newest := func() bool {
			last := len(s.pictures) - 1
			return last >= 0 && len(v.got) > 0 && v.got[len(v.got)-1].PTSMicros == int64(s.pictures[last].timestamp)*1000/90
		}
		answered := 0
		for end := v.now.Add(time.Minute); v.now.Before(end) && (len(queue) > 0 || !newest()); {
			step := v.now.Add(lookAgain)
			for len(queue) > 0 && !queue[0].at.After(step) {
				e := heap.Pop(&queue).(roadEvent)
				if e.at.After(v.now) {
					v.now = e.at
				}
				e.do()
			}
			v.now = step
			v.r.look(v.now)
			v.collect()
			for ; answered < len(v.asked); answered++ {
				seq := v.asked[answered]
				cross(item{kongproto.IrohDgramKindRTCP, seq}, func() {
					for i := len(s.packets) - 1; i >= 0; i-- {
						if s.packets[i].seq == seq {
							send(kongproto.IrohDgramKindRTP, s.packets[i].raw)
							return
						}
					}
				})
			}
			for ; v.full > 0; v.full-- {
				cross(item{kind: kongproto.IrohDgramKindInput}, func() {
					if v.now.Before(lastSent) {
						wantsFull = true
					} else {
						picture(true)
					}
				})
			}
		}

		shown, err := s.shown(v.got)
		if err != nil {
			t.Fatal(err)
		}
		if len(shown) == 0 || shown[len(shown)-1] != len(s.pictures)-1 {
			t.Fatalf("pictures %v of %d shown: the newest is missing", shown, len(s.pictures))
		}
		if loss == 0 && (len(shown) != len(s.pictures) || len(v.asked) > 0) {
			t.Fatalf("%d of %d pictures shown and %d packets asked for on a road that loses nothing", len(shown), len(s.pictures), len(v.asked))
		}
	})
}

// TestProp_ReceiverTakesAnyDatagrams has a peer send anything at all.
func TestProp_ReceiverTakesAnyDatagrams(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		v := newTestViewer()
		for range rapid.IntRange(1, 60).Draw(t, "datagrams") {
			kind := rapid.SampledFrom([]byte{kongproto.IrohDgramKindRTP, kongproto.IrohDgramKindParity, kongproto.IrohDgramKindAudio, 0}).Draw(t, "kind")
			raw := rapid.SliceOfN(rapid.Byte(), 0, 60).Draw(t, "bytes")
			switch {
			case kind == kongproto.IrohDgramKindRTP && rapid.IntRange(0, 9).Draw(t, "whole") > 0:
				pkt := rtp.Packet{Header: rtp.Header{
					Version: 2, SSRC: testSSRC,
					PayloadType:    remoteHostPayloadTypeForCodec(drawCodec(t)),
					SequenceNumber: uint16(rapid.IntRange(0, 40).Draw(t, "seq")),
					Timestamp:      uint32(rapid.IntRange(0, 5).Draw(t, "timestamp")),
					Marker:         rapid.Bool().Draw(t, "last"),
				}, Payload: raw}
				raw, _ = pkt.Marshal()
			case kind == kongproto.IrohDgramKindParity && len(raw) > 3 && rapid.IntRange(0, 9).Draw(t, "whole") > 0:
				raw[0], raw[1] = 0, byte(rapid.IntRange(0, 40).Draw(t, "seq"))
				raw[2] = byte(rapid.IntRange(0, 20).Draw(t, "count"))
				raw[3] |= 0x80
			}
			v.take(kind, raw)
			v.pass(time.Duration(rapid.IntRange(0, 3).Draw(t, "wait")) * lookAgain)
			missing := 0
			for n := v.r.window.first; n < v.r.window.end; n++ {
				if v.r.window.slot(n).source == packetMissing {
					missing++
				}
			}
			if missing != v.r.window.missing {
				t.Fatalf("%d packets are missing, the window says %d", missing, v.r.window.missing)
			}
		}
	})
}
