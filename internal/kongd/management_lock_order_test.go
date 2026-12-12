//go:build !kong_core && !kong_no_tailscale && !ios && !android

package kongd

import (
	"context"
	"fmt"
	"kong/internal/kongproto"
	"sync"
	"testing"
	"time"
)

// Tailnet status publishing, card broadcasts, link statistics and status
// reads all take Server.mu; none of them may wait on another while holding it.
func TestTailnetPublishCardAndStatusNoDeadlock(t *testing.T) {
	s := managementServer(t)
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
					s.settings.Hostname = fmt.Sprintf("kong-%d", i%2)
					s.broadcastNodeCardIfChangedLocked()
					s.mu.Unlock()
				case 1:
					_ = s.collectMeshLinksStats(context.Background())
				case 2:
					tn.publish(kongproto.NetworkStatus{
						State:               "connected",
						ActiveTailscaleMode: "tailscaled",
						SignedIn:            true,
					})
				case 3:
					_ = s.buildHelpObject()
					_ = s.status(nil)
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
	// instead of slow scheduling; the release suite runs it beside the iOS build.
	case <-time.After(90 * time.Second):
		t.Fatal("deadlock or stall across card broadcast, tailnet publish, and Server.mu")
	}
}
