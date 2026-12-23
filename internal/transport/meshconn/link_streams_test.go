package meshconn

import (
	"context"
	"io"
	"runtime"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"testing"
	"time"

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
