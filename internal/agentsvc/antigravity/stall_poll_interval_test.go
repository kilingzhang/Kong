//go:build !ios && !android

package antigravity

import (
	"testing"
	"time"

	"kong/internal/agentproto"
)

// The watcher sleeps until the stop deadline. Waking a hair early leaves less
// than a millisecond, which must not fall back to the slow backoff interval.
func TestStallDeadlineWithinAMillisecondIsCheckedAgainSoon(t *testing.T) {
	now := time.Now()
	stall := &agentproto.SessionStallState{TimeoutAtMs: now.UnixMilli()}
	_, next := (&Driver{}).emitActiveAntigravitySubagentUpdate(nil,
		agyWatcherTickState{interval: agyDetachedSubagentPollInterval},
		agyActiveSubagentUpdateArgs{
			now: now, stallSinceMs: 1, prevStalledMs: 1, stallState: stall, prevStall: stall,
		})
	if next > 10*time.Millisecond {
		t.Fatalf("next check in %v, want at most 10ms", next)
	}
}
