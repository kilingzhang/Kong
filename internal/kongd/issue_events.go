//go:build !ios && !android

package kongd

import (
	"maps"
	"slices"
	"sync"
	"time"

	"kong/internal/agentproto"
)

// issueChangedDelay gathers the changes one action makes into one
// agent_issue_changed per task.
const issueChangedDelay = 80 * time.Millisecond

// issueEvents holds the tasks that changed since the last agent_issue_changed.
type issueEvents struct {
	mu      sync.Mutex
	pending map[string]agentproto.IssueSummary
	timer   *time.Timer
}

// noteIssueChanged marks a task changed. It is called under the lock of the
// tasks, so it only notes the change and leaves the rest to a timer.
func (s *Server) noteIssueChanged(sum agentproto.IssueSummary) {
	ev := &s.agentSubState.issues
	ev.mu.Lock()
	defer ev.mu.Unlock()
	if ev.pending == nil {
		ev.pending = map[string]agentproto.IssueSummary{}
	}
	ev.pending[sum.ID] = sum
	if ev.timer == nil {
		ev.timer = time.AfterFunc(issueChangedDelay, s.flushIssueChanges)
	}
}

// flushIssueChanges tells every client each changed task as its list shows it.
// A client that has the task open reads it again.
func (s *Server) flushIssueChanges() {
	ev := &s.agentSubState.issues
	ev.mu.Lock()
	changed := ev.pending
	ev.pending, ev.timer = nil, nil
	ev.mu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range slices.Sorted(maps.Keys(changed)) {
		s.broadcastAllLocked("agent_issue_changed", changed[id])
	}
}
