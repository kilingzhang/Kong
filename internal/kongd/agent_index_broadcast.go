//go:build !ios && !android

package kongd

import (
	"encoding/json"
	"reflect"
	"time"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

// agentIndexLogKey is the stored document of this server's index log. It is
// written when the server stops, so the next process knows what the clients
// of this one had.
const agentIndexLogKey = "agent_index_log"

// indexSpan is the revisions at which the clients of a server process may
// know its index: from the last one that changed something to the newest.
type indexSpan struct {
	instance string
	from, to uint64
}

func (s *Server) publishAgentIndex(snap agentproto.IndexSnapshot) {
	wireSnap := agentproto.ProjectIndexForWire(snap)
	s.mu.Lock()
	news := s.takeAgentIndexLocked(wireSnap)
	s.mu.Unlock()
	if news != indexStale {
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
}

// takeAgentIndexLocked makes wireSnap the index clients know and tells them
// what changed.
func (s *Server) takeAgentIndexLocked(wireSnap agentproto.IndexSnapshot) indexNews {
	delta, news := s.agentSubState.index.take(wireSnap, s.instanceID)
	s.sendAgentIndexLocked(delta, news)
	return news
}

// A row-only update is safe only when it immediately follows the last known
// revision and replaces an existing active row. Reload on gaps, same-revision
// changes, or membership changes: the omitted rows may have changed as well.
func (s *Server) broadcastAgentSessionIndexLocked(sess agentproto.Session, revision uint64) (agentproto.IndexSnapshot, bool) {
	log := &s.agentSubState.index
	if !log.has || log.restarted(s.instanceID) || revision == 0 {
		return agentproto.IndexSnapshot{}, false
	}
	if revision < log.Latest {
		return agentproto.IndexSnapshot{}, true
	}
	if revision != log.Latest+1 || sess.ArchivedAt != nil {
		return agentproto.IndexSnapshot{}, false
	}
	for i := range log.Index.Sessions {
		old := &log.Index.Sessions[i]
		if old.ID != sess.ID || old.ProjectID != sess.ProjectID {
			continue
		}
		delta := agentproto.IndexDelta{BaseRevision: log.Index.Revision, Revision: revision}
		if log.Latest > delta.BaseRevision {
			delta.BaseMaxRevision = log.Latest
		}
		if wireSession := agentproto.ProjectSessionForWire(sess); !reflect.DeepEqual(*old, wireSession) {
			delta.UpsertedSessions = []agentproto.Session{wireSession}
		}
		news, _ := log.apply(delta, s.instanceID)
		s.sendAgentIndexLocked(delta, news)
		return log.whole(false), true
	}
	return agentproto.IndexSnapshot{}, false
}

// sendAgentIndexLocked tells the clients what taking over an index changed
// for them.
func (s *Server) sendAgentIndexLocked(delta agentproto.IndexDelta, news indexNews) {
	if news != indexChanged && news != indexWhole {
		return
	}
	var rawDelta, rawSnap json.RawMessage
	for _, cl := range s.clients {
		if news == indexChanged && cl.supportsFeature(kongproto.FeatureAgentIndexDelta) {
			if rawDelta == nil {
				rawDelta, _ = json.Marshal(delta)
			}
			cl.enqueueEvent("agent_index_delta", rawDelta)
			continue
		}
		if rawSnap == nil {
			rawSnap, _ = json.Marshal(s.agentSubState.index.whole(false))
		}
		cl.enqueueEvent("agent_index_changed", rawSnap)
	}
}

// agentIndexSince is this server's index for a client that knows it at known:
// a delta (without changes when nothing is new), or all of it. What clients
// hear next builds on what was published last, so that is what they get.
func (s *Server) agentIndexSince(known kongproto.PeerIndexCursor, omitArchived bool) (whole agentproto.IndexSnapshot, delta *agentproto.IndexDelta) {
	wireSnap := agentproto.ProjectIndexForWire(s.agent.Index())
	s.mu.Lock()
	defer s.mu.Unlock()
	s.takeAgentIndexLocked(wireSnap)
	log := &s.agentSubState.index
	if d, ok := log.catchUp(known, omitArchived); ok {
		return agentproto.IndexSnapshot{}, &d
	}
	return log.whole(omitArchived), nil
}

// loadAgentIndexLog takes over the index log of the server process before
// this one.
func (s *Server) loadAgentIndexLog() {
	var log indexLog
	if _, found, err := s.db.GetConfigJSON(agentIndexLogKey, &log); err != nil || !found || !log.restored() {
		return
	}
	// Rows read back differ in form from the ones the agents have, such as an
	// empty list for none, and would all count as changed.
	log.Index = agentproto.ProjectIndexForWire(log.Index)
	s.mu.Lock()
	s.agentSubState.index = log
	s.agentSubState.handedIndex = indexSpan{instance: log.Instance, from: log.Index.Revision, to: log.Latest}
	s.mu.Unlock()
}

// saveAgentIndexLog stores the index log for the next server process.
func (s *Server) saveAgentIndexLog() {
	if s.db == nil {
		return
	}
	s.mu.Lock()
	log := s.agentSubState.index.copied()
	s.mu.Unlock()
	if !log.has {
		return
	}
	if err := s.db.PutConfigJSON(agentIndexLogKey, int64(log.Latest), s.hostID, time.Now().UnixMilli(), log); err != nil {
		s.logger.Printf("chat list: its changes were not kept for the next start: %v", err)
	}
}

// catchUpHandedClientsLocked tells clients a planned restart handed over what
// changed in the index since the last event the process before sent them.
func (s *Server) catchUpHandedClientsLocked(clients []*clientState) {
	log, span := &s.agentSubState.index, s.agentSubState.handedIndex
	delta, ok := log.catchUp(kongproto.PeerIndexCursor{InstanceID: span.instance, Revision: span.from}, false)
	if ok {
		delta.BaseMaxRevision = span.to
	}
	var rawDelta, rawSnap json.RawMessage
	for _, cl := range clients {
		if ok && cl.supportsFeature(kongproto.FeatureAgentIndexDelta) {
			if rawDelta == nil {
				rawDelta, _ = json.Marshal(delta)
			}
			cl.enqueueEvent("agent_index_delta", rawDelta)
			continue
		}
		if rawSnap == nil {
			rawSnap, _ = json.Marshal(log.whole(false))
		}
		cl.enqueueEvent("agent_index_changed", rawSnap)
	}
}
