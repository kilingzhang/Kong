//go:build !ios && !android

package kongd

import (
	"maps"
	"slices"
	"sync"
	"time"

	"kong/internal/agentproto"
)

// flowEvents holds the runs that changed since the last agent_flow_changed,
// and whether the Workflows or the user's own kinds of nodes did.
type flowEvents struct {
	mu      sync.Mutex
	pending map[string]agentproto.FlowSummary
	shelf   bool
	timer   *time.Timer
}

// noteFlowChanged marks a run changed. It is called under the lock of the
// runs, so it only notes the change and leaves the rest to a timer.
func (s *Server) noteFlowChanged(sum agentproto.FlowSummary, _ []agentproto.FlowRecord) {
	ev := &s.agentSubState.flows
	ev.mu.Lock()
	defer ev.mu.Unlock()
	if ev.pending == nil {
		ev.pending = map[string]agentproto.FlowSummary{}
	}
	ev.pending[sum.ID] = sum
	if ev.timer == nil {
		ev.timer = time.AfterFunc(issueChangedDelay, s.flushFlowChanges)
	}
}

// noteFlowShelfChanged marks the Workflows of this computer changed.
func (s *Server) noteFlowShelfChanged() {
	ev := &s.agentSubState.flows
	ev.mu.Lock()
	defer ev.mu.Unlock()
	ev.shelf = true
	if ev.timer == nil {
		ev.timer = time.AfterFunc(issueChangedDelay, s.flushFlowChanges)
	}
}

// flushFlowChanges tells every client each changed run as its list shows it;
// a client that has the run open reads it again. A removed run comes with
// ended_at_ms -1.
func (s *Server) flushFlowChanges() {
	ev := &s.agentSubState.flows
	ev.mu.Lock()
	changed, shelf := ev.pending, ev.shelf
	ev.pending, ev.shelf, ev.timer = nil, false, nil
	ev.mu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range slices.Sorted(maps.Keys(changed)) {
		s.broadcastAllLocked("agent_flow_changed", changed[id])
	}
	if shelf {
		s.broadcastAllLocked("agent_flow_shelf_changed", struct{}{})
	}
}
