//go:build !ios && !android

package kongd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"time"

	"kong/internal/kongproto"
	"kong/internal/pathfmt"
)

// A planned restart hands every client's session to the next server process:
// who the client is, its epoch, the events it may not have read, and the
// sessions it follows. A client that reopens its events stream within its
// grace period resumes from its cursor, as if the server had not gone.

const (
	clientHandoverFile = "client-handover.json"
	// clientHandoverMaxAge: a handover older than this belongs to a restart
	// that did not come back; its clients start over.
	clientHandoverMaxAge = 2 * time.Minute
)

type clientHandover struct {
	WrittenAt time.Time      `json:"written_at"`
	Clients   []handedClient `json:"clients"`
}

type handedClient struct {
	ID             string                    `json:"id"`
	Epoch          string                    `json:"epoch"`
	Principal      kongproto.Principal       `json:"principal"`
	Info           *kongproto.ClientSelfInfo `json:"info,omitempty"`
	Features       []string                  `json:"features,omitempty"`
	RemoteControl  bool                      `json:"remote_control,omitempty"`
	Outbox         outboxState               `json:"outbox"`
	AgentSessions  []string                  `json:"agent_sessions,omitempty"`
	RemoteSessions []handedRemoteSession     `json:"remote_sessions,omitempty"`
}

// handedRemoteSession is a session on another computer the client follows
// through this server, and the last event of it the server passed on.
type handedRemoteSession struct {
	Node    string `json:"node"`
	Session string `json:"session"`
	LastSeq uint64 `json:"last_seq,omitempty"`
}

func (s *Server) clientHandoverPath() string {
	return filepath.Join(s.cfg.StateDir, clientHandoverFile)
}

// handOverClients writes every client's session for the next server
// process. remote holds the remote sessions each client followed, taken
// before the peer hub stopped.
func (s *Server) handOverClients(remote map[*clientState][]handedRemoteSession) {
	s.agentSubState.agentSubMu.RLock()
	agentSessions := make(map[*clientState][]string, len(s.agentSubState.clientSubs))
	for cl, set := range s.agentSubState.clientSubs {
		for sid := range set {
			agentSessions[cl] = append(agentSessions[cl], sid)
		}
	}
	s.agentSubState.agentSubMu.RUnlock()

	h := clientHandover{WrittenAt: time.Now()}
	s.mu.Lock()
	for _, cl := range s.clients {
		hc := handedClient{
			ID: cl.ID, Epoch: cl.Epoch, Principal: cl.Principal, Info: cl.Info,
			RemoteControl: cl.RemoteControl, Outbox: cl.out.state(),
			AgentSessions: agentSessions[cl], RemoteSessions: remote[cl],
		}
		for f := range cl.features {
			hc.Features = append(hc.Features, f)
		}
		slices.Sort(hc.Features)
		slices.Sort(hc.AgentSessions)
		h.Clients = append(h.Clients, hc)
	}
	s.mu.Unlock()
	if len(h.Clients) == 0 {
		return
	}
	raw, err := json.Marshal(h)
	if err == nil {
		err = pathfmt.WriteFileAtomic(s.clientHandoverPath(), raw, 0o600)
	}
	if err != nil {
		s.logger.Printf("client handover: %v", err)
		return
	}
	s.logger.Printf("client handover: %d client sessions for the next server", len(h.Clients))
}

// takeClientHandover restores the client sessions a planned restart handed
// over, before any client can connect. Each waits for its client for the
// usual grace period. The handover is read once.
func (s *Server) takeClientHandover() {
	path := s.clientHandoverPath()
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	_ = os.Remove(path)
	var h clientHandover
	if json.Unmarshal(raw, &h) != nil || len(h.Clients) == 0 {
		return
	}
	if age := time.Since(h.WrittenAt); age < 0 || age > clientHandoverMaxAge {
		s.logger.Printf("client handover: ignored, written %v ago", age.Round(time.Second))
		return
	}
	now := time.Now()
	presence, _ := json.Marshal(kongproto.ServerPresenceEvent{
		State: kongproto.NodePresenceOnline, Epoch: s.instanceID, ChangedAtMs: now.UnixMilli(),
	})
	type restoredClient struct {
		cl *clientState
		hc *handedClient
	}
	var restored []restoredClient
	s.mu.Lock()
	for i := range h.Clients {
		hc := &h.Clients[i]
		if hc.ID == "" || hc.Epoch == "" || s.clients[hc.ID] != nil {
			continue
		}
		cl := &clientState{
			ID: hc.ID, Epoch: hc.Epoch, Principal: hc.Principal, Info: hc.Info,
			RemoteControl: hc.RemoteControl, out: outboxFromState(hc.Outbox), DisconnectedAt: now,
		}
		cl.setFeatures(hc.Features)
		// The server is back: the first event after the restart says so.
		cl.enqueueEvent("server_presence_changed", presence)
		s.clients[cl.ID] = cl
		restored = append(restored, restoredClient{cl, hc})
	}
	if len(restored) == 0 {
		s.mu.Unlock()
		return
	}
	s.lifecycle.sawClient = true
	s.lifecycle.emptySince = time.Time{}
	// What the clients hold of the session list may differ from what this
	// process loaded: the next index goes to them whole.
	s.agentSubState.hasLastWireIndex = false
	s.mu.Unlock()

	s.agentSubState.agentSubMu.Lock()
	for _, r := range restored {
		for _, sid := range r.hc.AgentSessions {
			s.attachAgentSessionLocked(r.cl, sid)
		}
	}
	s.agentSubState.agentSubMu.Unlock()
	if hub := s.transports.peerHub; hub != nil {
		for _, r := range restored {
			hub.restoreRemoteSubs(r.cl, r.hc.RemoteSessions)
		}
	}

	// The session list and terminals as this process has them, with a
	// revision above anything the clients saw.
	if s.agent != nil {
		s.agent.NotifyRuntimeRevisionIndexChanged()
	}
	if s.terms != nil {
		raw, _ := json.Marshal(map[string]any{"terminals": s.terms.List()})
		s.mu.Lock()
		for _, r := range restored {
			if s.clients[r.cl.ID] == r.cl {
				r.cl.enqueueEvent("terminal_index_changed", raw)
			}
		}
		s.mu.Unlock()
	}
	s.logger.Printf("client handover: restored %d client sessions", len(restored))
}
