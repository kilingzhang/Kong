//go:build !ios && !android

package kongd

import (
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"kong/internal/kongrpc"
)

// Many changes in a row over a slow road cost two exchanges: the one under way
// and one that carries all the rest.
func TestDevicesListIsSentOnceForManyChanges(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var sends deviceListSends
		var list, sent atomic.Int64
		exchanges := 0
		exchange := func() {
			exchanges++
			carried := list.Load()
			time.Sleep(3 * time.Second)
			sent.Store(carried)
		}
		cli := new(kongrpc.Client)
		var last <-chan struct{}
		for range 30 {
			list.Add(1)
			last = sends.request(cli, exchange)
			time.Sleep(10 * time.Millisecond)
		}
		// Another device does not wait for this one.
		began := time.Now()
		<-sends.request(new(kongrpc.Client), func() {})
		if time.Since(began) != 0 {
			t.Error("a device waited for another one")
		}
		<-last
		if exchanges != 2 || sent.Load() != 30 {
			t.Errorf("%d exchanges brought change %d, want 2 and 30", exchanges, sent.Load())
		}
		synctest.Wait()
		if len(sends.waiting) != 0 {
			t.Error("a finished exchange is still remembered")
		}
	})
}
