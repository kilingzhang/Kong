package meshconn

import (
	"context"
	"errors"
	"net"
	"sync"
	"time"
)

// A planned stop of this device: it tells every linked device, lets their
// requests in flight finish, and ends its links; after a suspend it comes
// back.

// Leave announces a planned stop to every linked device: why, and when this
// device expects to be back (0: not known). From now on it refuses new
// connections and streams from other devices and dials nobody, while the
// streams in flight go on. Drain waits for those; Close, or Disconnect for
// a suspend, ends the links; Return undoes Leave.
func (m *Manager) Leave(reason string, backIn time.Duration) {
	m.streamsMu.Lock()
	if m.back == nil {
		m.back = make(chan struct{})
	}
	m.streamsMu.Unlock()
	f := controlFrame{Type: "going_away", Reason: reason, BackInMs: backIn.Milliseconds()}
	var wg sync.WaitGroup
	for _, l := range m.allLinks() {
		l.mu.Lock()
		c := l.conn
		l.mu.Unlock()
		if c == nil || c.closed() {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = c.sendControl(f)
		}()
	}
	wg.Wait()
}

// Drain waits until no stream another device opened is still open, or ctx
// ends. It reports whether they all finished.
func (m *Manager) Drain(ctx context.Context) bool {
	m.streamsMu.Lock()
	idle := m.idle
	m.streamsMu.Unlock()
	select {
	case <-idle:
		return true
	case <-ctx.Done():
		return false
	}
}

// Disconnect ends every connection but keeps the registry, for a device
// going to sleep after Leave: nobody is dialed until Return.
func (m *Manager) Disconnect() {
	for _, l := range m.allLinks() {
		l.mu.Lock()
		c := l.conn
		l.mu.Unlock()
		if c != nil {
			l.connEnded(c, errors.New("this device went away"))
		}
	}
}

// Return undoes Leave after a suspend: connections and streams are taken
// again and every device is dialed at once. Without a Leave it does nothing.
func (m *Manager) Return() {
	m.streamsMu.Lock()
	back := m.back
	m.back = nil
	m.streamsMu.Unlock()
	if back == nil {
		return
	}
	close(back)
	for _, l := range m.allLinks() {
		l.kickNow()
	}
}

// Leaving reports whether Leave was called and Return not yet.
func (m *Manager) Leaving() bool { return m.leavingUntil() != nil }

// leavingUntil returns a channel closed on Return while the device is
// leaving, or nil.
func (m *Manager) leavingUntil() <-chan struct{} {
	m.streamsMu.Lock()
	defer m.streamsMu.Unlock()
	if m.back == nil {
		return nil
	}
	return m.back
}

// admitStream counts a stream another device opened, unless the device is
// leaving; the returned stream uncounts itself when it closes.
func (m *Manager) admitStream(s Stream) (Stream, bool) {
	m.streamsMu.Lock()
	defer m.streamsMu.Unlock()
	if m.back != nil {
		return nil, false
	}
	if m.inflight == 0 {
		m.idle = make(chan struct{})
	}
	m.inflight++
	return &trackedStream{Stream: s, m: m}, true
}

func (m *Manager) streamEnded() {
	m.streamsMu.Lock()
	m.inflight--
	if m.inflight == 0 {
		close(m.idle)
	}
	m.streamsMu.Unlock()
}

// trackedStream is a stream another device opened, counted while open.
type trackedStream struct {
	Stream
	m    *Manager
	once sync.Once
}

func (t *trackedStream) Close() error {
	err := t.Stream.Close()
	t.once.Do(t.m.streamEnded)
	return err
}

func (t *trackedStream) Reset() error {
	err := t.Stream.Reset()
	t.once.Do(t.m.streamEnded)
	return err
}

// Unwrap returns the stream, so lane changes reach it.
func (t *trackedStream) Unwrap() net.Conn { return t.Stream }
