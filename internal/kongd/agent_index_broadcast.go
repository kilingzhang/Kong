//go:build !ios && !android

package kongd

import (
	"encoding/json"
	"reflect"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

func (s *Server) publishAgentIndex(snap agentproto.IndexSnapshot) {
	wireSnap := agentproto.ProjectIndexForWire(snap)
	s.mu.Lock()
	accepted := s.broadcastAgentIndexLocked(wireSnap)
	s.mu.Unlock()
	if accepted {
		s.notifyAgentIndexObservers(wireSnap)
	}
}

func (s *Server) publishAgentSessionIndex(sess agentproto.Session, revision uint64) bool {
	s.mu.Lock()
	wireSnap, handled := s.broadcastAgentSessionIndexLocked(sess, revision)
	s.mu.Unlock()
	if wireSnap.Revision != 0 {
		s.notifyAgentIndexObservers(wireSnap)
	}
	return handled
}

func (s *Server) notifyAgentIndexObservers(wireSnap agentproto.IndexSnapshot) {
	if s.transports.liveActivity != nil {
		s.transports.liveActivity.NotifyIndex(wireSnap)
	}
	if s.extMgr != nil && s.extMgr.IsWaitingForArtideckUpdate() && s.agent != nil && s.agent.ActiveTurnCount() == 0 {
		s.signalArtideckIdle()
	}
}

func (s *Server) broadcastAgentIndexLocked(wireSnap agentproto.IndexSnapshot) bool {
	state := &s.agentSubState
	if !state.hasLastWireIndex {
		state.deltaRing.reset(wireSnap.Revision)
		s.sendAgentIndexLocked(wireSnap, agentproto.IndexDelta{}, false)
		return true
	}
	if wireSnap.Revision > 0 && wireSnap.Revision < state.lastWireMaxRev {
		return false
	}
	delta, changed := agentproto.ComputeIndexDelta(state.lastWireIndex, wireSnap)
	if !changed {
		state.advanceAgentIndexNoOp(wireSnap.Revision)
		return true
	}
	s.commitAgentIndexLocked(wireSnap, delta)
	return true
}

// A row-only update is safe only when it immediately follows the last known
// revision and replaces an existing active row. Reload on gaps, same-revision
// changes, or membership changes: the omitted rows may have changed as well.
func (s *Server) broadcastAgentSessionIndexLocked(sess agentproto.Session, revision uint64) (agentproto.IndexSnapshot, bool) {
	state := &s.agentSubState
	if !state.hasLastWireIndex || revision == 0 {
		return agentproto.IndexSnapshot{}, false
	}
	if revision < state.lastWireMaxRev {
		return agentproto.IndexSnapshot{}, true
	}
	if revision != state.lastWireMaxRev+1 || sess.ArchivedAt != nil {
		return agentproto.IndexSnapshot{}, false
	}
	previous := state.lastWireIndex
	for i := range previous.Sessions {
		old := &previous.Sessions[i]
		if old.ID != sess.ID || old.ProjectID != sess.ProjectID {
			continue
		}
		wireSession := agentproto.ProjectSessionForWire(sess)
		if reflect.DeepEqual(*old, wireSession) {
			state.advanceAgentIndexNoOp(revision)
			previous.Revision = revision
			return previous, true
		}
		delta := agentproto.IndexDelta{
			BaseRevision: previous.Revision, Revision: revision,
			UpsertedSessions: []agentproto.Session{wireSession},
		}
		next, _ := agentproto.ApplyIndexDelta(previous, delta)
		s.commitAgentIndexLocked(next, delta)
		return next, true
	}
	return agentproto.IndexSnapshot{}, false
}

func (state *agentSubscriptionState) advanceAgentIndexNoOp(revision uint64) {
	state.lastWireMaxRev = max(state.lastWireMaxRev, revision)
	state.deltaRing.advanceNoOp(revision)
}

func (s *Server) commitAgentIndexLocked(wireSnap agentproto.IndexSnapshot, delta agentproto.IndexDelta) {
	state := &s.agentSubState
	hasDelta := wireSnap.Revision > state.lastWireMaxRev
	if hasDelta {
		if state.lastWireMaxRev > delta.BaseRevision {
			delta.BaseMaxRevision = state.lastWireMaxRev
		}
		state.deltaRing.record(delta)
	} else {
		state.deltaRing.reset(0)
	}
	s.sendAgentIndexLocked(wireSnap, delta, hasDelta)
}

func (s *Server) sendAgentIndexLocked(wireSnap agentproto.IndexSnapshot, delta agentproto.IndexDelta, hasDelta bool) {
	state := &s.agentSubState
	state.lastWireIndex = wireSnap
	state.lastWireMaxRev = max(state.lastWireMaxRev, wireSnap.Revision)
	state.hasLastWireIndex = true

	var rawDelta, rawSnap json.RawMessage
	for _, cl := range s.clients {
		cc := cl.ActiveConn
		if cc == nil {
			continue
		}
		if hasDelta && cc.supportsFeature(kongproto.FeatureAgentIndexDelta) {
			if rawDelta == nil {
				rawDelta, _ = json.Marshal(delta)
			}
			cc.enqueueEvent("agent_index_delta", rawDelta)
			continue
		}
		if rawSnap == nil {
			rawSnap, _ = json.Marshal(wireSnap)
		}
		cc.enqueueEvent("agent_index_changed", rawSnap)
	}
}
