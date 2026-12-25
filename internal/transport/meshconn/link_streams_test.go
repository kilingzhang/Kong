package meshconn

import (
	"context"
	"errors"
	"io"
	"runtime"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/irohp2p"
	"kong/internal/kongproto"
)

// streamLimitForTest is above what one connection lets the other device open.
const streamLimitForTest = 4096

// TestLinkStreamsAreFreeOnceClosed: a request gives its stream back when it
// ends, however it ends. The garbage collector is off, because it used to be
// what gave them back: a link then stood still after 100 requests, with its
// road alive, until the collector ran.
func TestLinkStreamsAreFreeOnceClosed(t *testing.T) {
	setFaults(t)
	for _, end := range []struct {
		name string
		end  func(s Stream) error
	}{
		{"reply read to its end", func(s Stream) error {
			_, err := io.ReadAll(s)
			_ = s.Close()
			return err
		}},
		{"left in the middle of the reply", func(s Stream) error {
			_, _ = s.Read(make([]byte, 10))
			return s.Close()
		}},
		{"cancelled before the reply", func(s Stream) error {
			_ = s.Reset()
			return s.Close()
		}},
	} {
		t.Run(end.name, func(t *testing.T) { useMoreStreamsThanTheLimit(t, end.end) })
	}
}

// TestLinkSendsNothingNobodyWants: a device writes a whole picture and closes
// the stream while most of it still waits for the road. Once the other device
// closes the stream as well, the rest is not sent: the next picture would wait
// behind it. Read to its end, all of it arrives.
func TestLinkSendsNothingNobodyWants(t *testing.T) {
	const size = 1 << 20
	setFaults(t, irohp2p.FaultRule{Road: "direct", DelayMs: 20, RateKbps: 8000, QueueMs: 200})
	a := newTestDevice(t)
	b := newTestDevice(t, func(c *ManagerConfig) {
		c.OnStream = func(_ Link, s Stream) {
			if _, err := s.Read(make([]byte, 64)); err == nil {
				_, _ = s.Write(make([]byte, size))
			}
			_ = s.Close()
		}
	})
	a.mgr.SetDevices([]Device{b.device(true, false)})
	b.mgr.SetDevices([]Device{a.device(true, false)})
	la, lb := a.mgr.Link(b.info.EndpointID), b.mgr.Link(a.info.EndpointID)
	waitUp(t, la, 15*time.Second)
	sent := func() int64 {
		st, ok := LinkConnStats(lb)
		if !ok {
			t.Fatal("the link has no connection")
		}
		return int64(st.SentBytes)
	}

	if err := oneRequest(la, func(s Stream) error {
		got, err := io.Copy(io.Discard, s)
		if got != size {
			t.Errorf("read to its end: %d of %d bytes", got, size)
		}
		return errors.Join(err, s.Close())
	}); err != nil {
		t.Fatal(err)
	}

	if err := oneRequest(la, func(s Stream) error {
		_, err := io.ReadFull(s, make([]byte, 10_000))
		return errors.Join(err, s.Close())
	}); err != nil {
		t.Fatal(err)
	}
	// What was on its way already, and what left until the other side knew.
	time.Sleep(300 * time.Millisecond)
	before := sent()
	time.Sleep(700 * time.Millisecond)
	if after := sent() - before; after > 50_000 {
		t.Errorf("%d bytes were sent after nobody wanted them", after)
	}
}

func useMoreStreamsThanTheLimit(t *testing.T, end func(s Stream) error) {
	a := newTestDevice(t)
	b := newTestDevice(t, func(c *ManagerConfig) {
		c.OnStream = func(_ Link, s Stream) {
			// Answers and closes without waiting for the end of the request,
			// as an HTTP server does.
			if _, err := s.Read(make([]byte, 64)); err == nil {
				_, _ = s.Write(make([]byte, 2000))
			}
			_ = s.Close()
		}
	})
	a.mgr.SetDevices([]Device{b.device(true, false)})
	b.mgr.SetDevices([]Device{a.device(true, false)})
	la := a.mgr.Link(b.info.EndpointID)
	waitUp(t, la, 15*time.Second)

	runtime.GC()
	defer debug.SetGCPercent(debug.SetGCPercent(-1))

	const together = 64
	total := streamLimitForTest + 10*together
	var next atomic.Int64
	var failed atomic.Bool
	var wg sync.WaitGroup
	for range together {
		wg.Go(func() {
			for !failed.Load() {
				i := next.Add(1)
				if i > int64(total) {
					return
				}
				if err := oneRequest(la, end); err != nil && !failed.Swap(true) {
					t.Errorf("request %d of %d: %v (link %v)", i, total, err, la.State())
				}
			}
		})
	}
	wg.Wait()
}

func oneRequest(l Link, end func(s Stream) error) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := l.OpenStream(ctx, kongproto.LaneNormal)
	if err != nil {
		return err
	}
	if _, err := s.Write([]byte("request")); err != nil {
		return err
	}
	return end(s)
}
