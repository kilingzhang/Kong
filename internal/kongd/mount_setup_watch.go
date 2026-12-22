//go:build !ios && !android

package kongd

import (
	"sync/atomic"
	"time"
)

const (
	mountSetupCheckEvery = 2 * time.Second
	mountSetupCheckFor   = 10 * time.Minute
)

// mountSetupWatch tells the user's other computers when file access comes on
// after Set Up: the person does it in the system's own settings, which tell
// Kong nothing, and the others show this computer as not ready until then.
type mountSetupWatch struct{ running atomic.Bool }

// start checks every so often until ready holds, then sends this computer's
// card out. One watch runs at a time.
func (w *mountSetupWatch) start(s *Server, ready func() bool, every, atMost time.Duration) {
	if !w.running.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer w.running.Store(false)
		tick := time.NewTicker(every)
		defer tick.Stop()
		end := time.After(atMost)
		for {
			select {
			case <-s.lifecycle.shutdownCh:
				return
			case <-end:
				return
			case <-tick.C:
			}
			if ready() {
				s.mu.Lock()
				s.broadcastNodeCardIfChangedLocked()
				s.mu.Unlock()
				return
			}
		}
	}()
}
