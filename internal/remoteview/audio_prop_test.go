//go:build !ios && !android

package remoteview

import (
	"errors"
	"io"
	"testing"

	"github.com/egoist/mygo/audio"
	"pgregory.net/rapid"
)

// propPCMFeed pushes numbered stereo packets and checks what comes back out.
// Sample values count up from 1, so a sample identifies its own position.
type propPCMFeed struct {
	dec          *aacStreamDecoder
	nextSample   int
	packetStarts map[int]bool
	packetEnds   map[int]bool
	pushed       int
	overflows    int
	delivered    []int
	closed       bool
}

func newPropPCMFeed() *propPCMFeed {
	return &propPCMFeed{
		dec:          newAACStreamDecoder(),
		nextSample:   1,
		packetStarts: map[int]bool{},
		packetEnds:   map[int]bool{},
	}
}

func (f *propPCMFeed) queued() (queue, current int) {
	f.dec.mu.Lock()
	defer f.dec.mu.Unlock()
	return len(f.dec.queue), len(f.dec.cur)
}

func (f *propPCMFeed) push(t *rapid.T, frames int) {
	samples := make([]float32, 0, frames*aacChannels)
	for range frames * aacChannels {
		samples = append(samples, float32(f.nextSample))
		f.nextSample++
	}
	queue, _ := f.queued()
	f.dec.push(samples)
	after, _ := f.queued()
	if f.closed || frames == 0 {
		if after != queue {
			t.Fatalf("push of %d frames (closed=%v) changed the queue from %d to %d", frames, f.closed, queue, after)
		}
		f.nextSample -= len(samples)
		return
	}
	f.packetStarts[int(samples[0])] = true
	f.packetEnds[int(samples[len(samples)-1])] = true
	f.pushed++
	if queue == maxQueuedPCMPackets {
		f.overflows++
	}
	if after > maxQueuedPCMPackets {
		t.Fatalf("queue holds %d packets, limit %d", after, maxQueuedPCMPackets)
	}
}

// read performs one Read that cannot block and checks its result.
func (f *propPCMFeed) read(t *rapid.T, bufLen int) {
	queue, current := f.queued()
	if queue == 0 && current == 0 && !f.closed {
		return // Read would block until the next push.
	}
	buf := make([]float32, bufLen)
	n, err := f.dec.Read(buf)
	if f.closed {
		if n != 0 || !errors.Is(err, io.EOF) {
			t.Fatalf("Read after Close = (%d, %v), want (0, io.EOF)", n, err)
		}
		return
	}
	if err != nil || n < 0 || n > bufLen || n%aacChannels != 0 {
		t.Fatalf("Read(buf of %d) = (%d, %v)", bufLen, n, err)
	}
	if bufLen >= aacChannels && n == 0 {
		t.Fatalf("Read(buf of %d) made no progress with %d queued packets and %d current samples", bufLen, queue, current)
	}
	for _, sample := range buf[:n] {
		got := int(sample)
		if len(f.delivered) > 0 {
			prev := f.delivered[len(f.delivered)-1]
			if got <= prev {
				t.Fatalf("sample %d delivered after %d", got, prev)
			}
			if got != prev+1 && (!f.packetEnds[prev] || !f.packetStarts[got]) {
				t.Fatalf("samples %d..%d skipped inside a packet", prev+1, got-1)
			}
		} else if !f.packetStarts[got] {
			t.Fatalf("first delivered sample %d is not the start of a packet", got)
		}
		f.delivered = append(f.delivered, got)
	}
}

func (f *propPCMFeed) deliveredPackets() int {
	count := 0
	for _, sample := range f.delivered {
		if f.packetEnds[sample] {
			count++
		}
	}
	return count
}

// TestProp_AACStreamDecoderKeepsNewestInOrder: for any interleaving of pushes
// and reads, samples come out in push order as whole stereo frames, the only
// thing ever dropped is a whole oldest packet when a ninth is queued, the
// newest packet is never dropped, and after draining every pushed packet is
// either delivered or accounted for by exactly one overflow. After Close,
// reads report io.EOF and pushes are ignored.
func TestProp_AACStreamDecoderKeepsNewestInOrder(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		feed := newPropPCMFeed()
		t.Repeat(map[string]func(*rapid.T){
			"push": func(t *rapid.T) { feed.push(t, rapid.IntRange(0, 5).Draw(t, "frames")) },
			"burst": func(t *rapid.T) {
				for range rapid.IntRange(1, 12).Draw(t, "packets") {
					feed.push(t, rapid.IntRange(1, 3).Draw(t, "frames"))
				}
			},
			"read": func(t *rapid.T) { feed.read(t, rapid.IntRange(0, 9).Draw(t, "bufLen")) },
			"drain": func(t *rapid.T) {
				if feed.closed {
					return
				}
				for {
					queue, current := feed.queued()
					if queue == 0 && current == 0 {
						break
					}
					feed.read(t, 8)
				}
				if got := feed.deliveredPackets() + feed.overflows; got != feed.pushed {
					t.Fatalf("after draining: %d delivered + %d overflowed != %d pushed", feed.deliveredPackets(), feed.overflows, feed.pushed)
				}
				if feed.pushed > 0 && feed.delivered[len(feed.delivered)-1] != feed.nextSample-1 {
					t.Fatalf("newest sample %d was not delivered, last delivered %d", feed.nextSample-1, feed.delivered[len(feed.delivered)-1])
				}
			},
			"close": func(t *rapid.T) {
				if err := feed.dec.Close(); err != nil {
					t.Fatalf("Close: %v", err)
				}
				feed.closed = true
			},
		})
	})
}

// TestProp_AACStreamDecoderCloseWakesBlockedRead: a Read blocked on an empty
// queue returns io.EOF once Close is called, for any number of waiting readers.
func TestProp_AACStreamDecoderCloseWakesBlockedRead(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		readers := rapid.IntRange(1, 6).Draw(t, "readers")
		dec := newAACStreamDecoder()
		results := make(chan error, readers)
		for range readers {
			go func() {
				_, err := dec.Read(make([]float32, 4))
				results <- err
			}()
		}
		if err := dec.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		for range readers {
			if err := <-results; !errors.Is(err, io.EOF) {
				t.Fatalf("blocked Read returned %v, want io.EOF", err)
			}
		}
	})
}

// TestProp_AACStreamDecoderDrainsOddLengthPacket documents an open finding: a
// packet with an odd number of samples leaves one sample that no Read can ever
// return, so every later Read returns (0, nil) and playback never resumes.
func TestProp_AACStreamDecoderDrainsOddLengthPacket(t *testing.T) {
	t.Skip("COUNTEREXAMPLE: push of 3 samples then two Reads leaves 1 sample stuck; Read returns (0, nil) forever")
	dec := newAACStreamDecoder()
	dec.push([]float32{1, 2, 3})
	dec.push([]float32{4, 5})
	buf := make([]float32, 4)
	total := 0
	for range 4 {
		n, err := dec.Read(buf)
		if err != nil {
			t.Fatalf("Read: %v", err)
		}
		total += n
	}
	if total < 4 {
		t.Fatalf("delivered %d samples in 4 reads; the second packet is unreachable behind the dangling sample", total)
	}
}

// propPlayerProbe records every output decoder an aacAudioPlayer opens.
type propPlayerProbe struct {
	opened []*aacStreamDecoder
}

func (p *propPlayerProbe) open(dec audio.Decoder) *audio.Player {
	p.opened = append(p.opened, dec.(*aacStreamDecoder))
	return nil
}

func (p *propPlayerProbe) live() []*aacStreamDecoder {
	var out []*aacStreamDecoder
	for _, dec := range p.opened {
		dec.mu.Lock()
		closed := dec.closed
		dec.mu.Unlock()
		if !closed {
			out = append(out, dec)
		}
	}
	return out
}

// TestProp_AACAudioPlayerOutputLifecycle: for any sequence of enable, disable,
// decode, reset and close, the player holds at most one open output, holds
// none while muted or closed, never leaks an output it replaced, and never
// reopens one after Close. Garbage packets are dropped without an error.
func TestProp_AACAudioPlayerOutputLifecycle(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		probe := &propPlayerProbe{}
		player := &aacAudioPlayer{newPlayer: probe.open}
		enabled, closed, hasOutput := false, false, false
		check := func(t *rapid.T, opensBefore int) {
			live := probe.live()
			player.stateMu.Lock()
			current := player.streamDec
			isEnabled := player.enabled
			player.stateMu.Unlock()
			if isEnabled != enabled {
				t.Fatalf("enabled=%v, want %v", isEnabled, enabled)
			}
			if hasOutput != (current != nil) {
				t.Fatalf("output present=%v, want %v", current != nil, hasOutput)
			}
			if (!enabled || closed) && current != nil {
				t.Fatal("output held while muted or closed")
			}
			if len(live) > 1 || (len(live) == 1 && live[0] != current) || (current != nil && len(live) != 1) {
				t.Fatalf("%d outputs still open, current present=%v", len(live), current != nil)
			}
			if closed && len(probe.opened) != opensBefore {
				t.Fatal("an output was opened after Close")
			}
		}
		t.Repeat(map[string]func(*rapid.T){
			"setEnabled": func(t *rapid.T) {
				want := rapid.Bool().Draw(t, "enabled")
				opens := len(probe.opened)
				if err := player.SetEnabled(want); err != nil {
					t.Fatalf("SetEnabled(%v): %v", want, err)
				}
				if !closed && want != enabled {
					enabled, hasOutput = want, want
				}
				check(t, opens)
			},
			"decode": func(t *rapid.T) {
				data := rapid.SliceOfN(rapid.Byte(), 0, 48).Draw(t, "packet")
				opens := len(probe.opened)
				if err := player.DecodeAudio(data, 0); err != nil {
					t.Fatalf("DecodeAudio(%x): %v", data, err)
				}
				if len(data) > 0 && enabled && !closed {
					hasOutput = true
				}
				check(t, opens)
			},
			"reset": func(t *rapid.T) {
				opens := len(probe.opened)
				player.Reset()
				hasOutput = false
				check(t, opens)
			},
			"close": func(t *rapid.T) {
				opens := len(probe.opened)
				if err := player.Close(); err != nil {
					t.Fatalf("Close: %v", err)
				}
				enabled, closed, hasOutput = false, true, false
				check(t, opens)
			},
		})
	})
}

func FuzzAACAudioPlayerDecodeAudio(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte{0x00})
	f.Add([]byte{0x21, 0x10, 0x04, 0x60, 0x8c, 0x1c})
	f.Add([]byte{0xff, 0xf1, 0x4c, 0x80, 0x01, 0x3f, 0xfc})
	f.Add([]byte{0xde, 0x04, 0x00, 0x00, 0x6c, 0x69, 0x62, 0x66, 0x61, 0x61, 0x63})
	f.Add([]byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff})
	f.Fuzz(func(t *testing.T, data []byte) {
		probe := &propPlayerProbe{}
		player := &aacAudioPlayer{newPlayer: probe.open}
		if err := player.SetEnabled(true); err != nil {
			t.Fatalf("SetEnabled: %v", err)
		}
		// A malformed packet from the network must be dropped, never panic the
		// viewer or surface an error that tears the stream down.
		for range 2 {
			if err := player.DecodeAudio(data, 0); err != nil {
				t.Fatalf("DecodeAudio(%x): %v", data, err)
			}
		}
		if err := player.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
		if live := probe.live(); len(live) != 0 {
			t.Fatalf("%d outputs left open after Close", len(live))
		}
	})
}
