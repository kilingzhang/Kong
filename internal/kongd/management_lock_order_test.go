//go:build !ios && !android

package kongd

import (
	"kong/internal/kongproto"
	"sync"
	"testing"
	"time"
)

func TestReconcileDirectAndTailnetNoDeadlock(t *testing.T) {
	s := managementServer(t)
	s.cfg.DirectListenAddr = "127.0.0.1:0"
	defer s.transports.direct.Close()
	tn := newTailnetService(s)

	const workers = 4
	const iterations = 150
	done := make(chan struct{})
	var wg sync.WaitGroup

	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				switch id {
				case 0:
					s.mu.Lock()
					s.settings.LANEnabled = i%2 == 0
					s.mu.Unlock()
					s.reconcileDirectAndAddresses()
				case 1:
					_, _ = s.transports.direct.Reconcile(i%2 == 0, true, 0)
					_, _, _ = s.transports.direct.Snapshot()
				case 2:
					tn.publish(kongproto.NetworkStatus{
						State:               "connected",
						ActiveTailscaleMode: "tailscaled",
						SignedIn:            true,
					})
				case 3:
					_ = s.buildHelpObject()
					s.mu.Lock()
					_ = s.statusLocked(nil)
					s.mu.Unlock()
				}
			}
		}(w)
	}

	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
	// The 600 lock-heavy iterations take a few seconds on an idle machine and
	// stretch under load from parallel builds, while a real lock-order deadlock
	// never finishes. Keep the deadline generous so the proof detects hangs
	// instead of slow scheduling.
	case <-time.After(30 * time.Second):
		t.Fatal("deadlock or stall across direct Reconcile, tailnet publish, and Server.mu")
	}
}
