package remotertp

import (
	"errors"
	"sync"
	"time"

	"kong/internal/kongproto"
)

// fakeLink is one end of a link that keeps what it is given. onSend, if set,
// sees every datagram.
type fakeLink struct {
	mu      sync.Mutex
	most    int
	reading kongproto.LinkReading
	reads   int // times the reading was asked for
	sent    []RemoteHostBufferedDatagram
	filled  []roadFilled
	asked   []roadAsked
	receive func(kind byte, payload []byte)
	onSend  func(kind byte, payload []byte)
}

func newFakeLink() *fakeLink {
	return &fakeLink{most: 1200, reading: kongproto.LinkReading{Bandwidth: 40_000_000, Window: 200_000, RTT: 5 * time.Millisecond}}
}

func (l *fakeLink) Register(_ uint32, fn func(kind byte, payload []byte)) func() {
	l.mu.Lock()
	l.receive = fn
	l.mu.Unlock()
	return func() {
		l.mu.Lock()
		l.receive = nil
		l.mu.Unlock()
	}
}

func (l *fakeLink) Send(_ uint32, kind byte, payload []byte) error {
	l.mu.Lock()
	if len(payload) > l.most {
		l.mu.Unlock()
		return errors.New("datagram too large")
	}
	payload = append([]byte(nil), payload...)
	l.sent = append(l.sent, RemoteHostBufferedDatagram{Kind: kind, Payload: payload})
	l.reading.Handed += uint64(len(payload) + kongproto.IrohDgramHeaderSize)
	l.reading.Sent++
	l.reading.SentBytes += uint64(len(payload) + kongproto.IrohDgramHeaderSize)
	onSend := l.onSend
	l.mu.Unlock()
	if onSend != nil {
		onSend(kind, payload)
	}
	return nil
}

func (l *fakeLink) MaxPayloadSize() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.most
}

func (l *fakeLink) DatagramLink() (kongproto.LinkReading, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.reads++
	return l.reading, true
}

// roadFilled is one call of FillRoad.
type roadFilled struct {
	d   time.Duration
	bps int64
}

func (l *fakeLink) FillRoad(d time.Duration, bps int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.filled = append(l.filled, roadFilled{d, bps})
}

// roadAsked is one call of CarryScreen.
type roadAsked struct{ bps, carries int64 }

func (l *fakeLink) CarryScreen(bps, carries int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.asked = append(l.asked, roadAsked{bps, carries})
}

func (l *fakeLink) RoadWasFull() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.reading.Full, l.reading.FullAt = l.reading.Bandwidth, time.Now()
}

// deliver hands a datagram to whoever listens at this end.
func (l *fakeLink) deliver(kind byte, payload []byte) {
	l.mu.Lock()
	fn := l.receive
	l.mu.Unlock()
	if fn != nil {
		fn(kind, payload)
	}
}

func (l *fakeLink) change(f func(r *kongproto.LinkReading)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	f(&l.reading)
}

// take returns what was sent since the last call.
func (l *fakeLink) take(kinds ...byte) []RemoteHostBufferedDatagram {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []RemoteHostBufferedDatagram
	for _, d := range l.sent {
		for _, k := range kinds {
			if d.Kind == k {
				out = append(out, d)
			}
		}
	}
	l.sent = nil
	return out
}

func (l *fakeLink) fills() []roadFilled {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]roadFilled(nil), l.filled...)
}
