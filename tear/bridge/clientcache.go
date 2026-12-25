// Client mirror cache target for the Tear model tests.
//
// It drives the real internal/clientcache SQLite store (save/load/delete,
// node-scoped session deletion, LRU eviction, reopen) with a throwaway
// database per bridge process. A fill op inserts sessions one at a time with a
// short pause so last-accessed timestamps are strictly ordered, which makes
// the LRU victim deterministic for the model.
package main

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"kong/internal/agentproto"
	"kong/internal/clientcache"
)

type clientCacheAction struct {
	Op         string `json:"op"`
	SessionID  string `json:"sessionId"`
	ServerID   string `json:"serverId"`
	InstanceID string `json:"instanceId"`
	Title      string `json:"title"`
	Text       string `json:"text"`
	LastSeq    uint64 `json:"lastSeq"`
	UpdatedAt  int64  `json:"updatedAtMs"`
	EmptyKind  string `json:"emptyKind"`
	NodeID     string `json:"nodeId"`
	Revision   uint64 `json:"revision"`
	ProjectID  string `json:"projectId"`
	Prefix     string `json:"prefix"`
	Count      int    `json:"count"`
	PauseMs    int    `json:"pauseMs"`
	HugeBytes  int    `json:"hugeBytes"`
}

type ccSessionView struct {
	SessionID   string `json:"sessionId"`
	ServerID    string `json:"serverId"`
	InstanceID  string `json:"instanceId,omitempty"`
	LastSeq     uint64 `json:"lastSeq"`
	UpdatedAtMs int64  `json:"updatedAtMs"`
	Title       string `json:"title,omitempty"`
	Text        string `json:"text,omitempty"`
}

type ccNodeView struct {
	NodeID      string   `json:"nodeId"`
	InstanceID  string   `json:"instanceId,omitempty"`
	Revision    uint64   `json:"revision"`
	UpdatedAtMs int64    `json:"updatedAtMs"`
	ProjectIDs  []string `json:"projectIds,omitempty"`
	SessionIDs  []string `json:"sessionIds,omitempty"`
}

type ccReply struct {
	Node    *ccNodeView    `json:"node,omitempty"`
	Nodes   []ccNodeView   `json:"nodes"`
	Session *ccSessionView `json:"session,omitempty"`
	Found   bool           `json:"found,omitempty"`
	Saved   bool           `json:"saved,omitempty"`
	Deleted bool           `json:"deleted,omitempty"`
	Filled  int            `json:"filled,omitempty"`
	Error   string         `json:"error,omitempty"`
}

// ccMaxSessions keeps the store small enough for the model to fill it. It must
// match MAX_SESSIONS in clientcache.tear.ts.
const ccMaxSessions = 64

type clientCacheServer struct {
	mu    sync.Mutex
	store clientcache.Store
	path  string
	err   error
}

func newClientCacheServer() *clientCacheServer {
	dir, err := os.MkdirTemp("", fmt.Sprintf("kong-tear-clientcache-%d-", os.Getpid()))
	if err != nil {
		panic("tear clientcache: temp dir: " + err.Error())
	}
	s := &clientCacheServer{path: filepath.Join(dir, clientcache.FileName)}
	s.openLocked()
	return s
}

func (s *clientCacheServer) openLocked() {
	st, err := clientcache.OpenWithLimits(s.path, ccMaxSessions, clientcache.MaxCachedBytes)
	if err != nil {
		s.store = nil
		s.err = err
		return
	}
	s.store = st
	s.err = nil
}

func (s *clientCacheServer) closeLocked() {
	if s.store != nil {
		_ = s.store.Close()
		s.store = nil
	}
}

func (s *clientCacheServer) replyLocked() ccReply {
	rep := ccReply{}
	if s.err != nil {
		rep.Error = s.err.Error()
	}
	if s.store == nil {
		return rep
	}
	nodes, err := s.store.LoadNodeIndexes()
	if err != nil {
		rep.Error = err.Error()
		return rep
	}
	rep.Nodes = make([]ccNodeView, 0, len(nodes))
	for _, n := range nodes {
		view := ccNodeView{
			NodeID:      n.NodeID,
			InstanceID:  n.InstanceID,
			Revision:    n.Revision,
			UpdatedAtMs: n.UpdatedAtMs,
		}
		for _, p := range n.AgentIndex.Projects {
			view.ProjectIDs = append(view.ProjectIDs, p.ID)
		}
		for _, sess := range n.AgentIndex.Sessions {
			view.SessionIDs = append(view.SessionIDs, sess.ID)
		}
		rep.Nodes = append(rep.Nodes, view)
	}
	return rep
}

func (s *clientCacheServer) handle(req request) response {
	var a clientCacheAction
	if err := json.Unmarshal(req.Action, &a); err != nil {
		return response{ID: req.ID, Error: err.Error()}
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	switch a.Op {
	case "save_session", "load_session", "delete_session":
		return s.handleSessionOp(req, a)
	case "save_node", "save_huge_node", "delete_node":
		return s.handleNodeOp(req, a)
	case "fill_sessions", "reopen", "close", "snapshot":
		return s.handleStoreOp(req, a)
	default:
		return response{ID: req.ID, Error: fmt.Sprintf("unknown op %q", a.Op)}
	}
}

// ccSessionEntry builds the session payload most ops persist. EmptyKind lets
// the model produce the malformed rows the real store must reject.
func ccSessionEntry(a clientCacheAction) clientcache.CachedSessionHydrate {
	entry := clientcache.CachedSessionHydrate{
		SessionID:   a.SessionID,
		ServerID:    a.ServerID,
		InstanceID:  a.InstanceID,
		LastSeq:     a.LastSeq,
		UpdatedAtMs: a.UpdatedAt,
		Hydrate: agentproto.HydrateResult{
			Session: agentproto.Session{ID: a.SessionID, ProjectID: a.ProjectID, Title: a.Title},
			LastSeq: a.LastSeq,
			Turns: []agentproto.HydrateTurn{{
				TurnID: "turn-1",
				Status: "completed",
				Items: []agentproto.TurnItem{{
					ID: "item-1", Kind: "assistant", Text: a.Text, Status: "completed",
				}},
			}},
		},
	}
	switch a.EmptyKind {
	case "session_id":
		entry.SessionID = ""
	case "hydrate":
		entry.Hydrate.Session.ID = ""
	}
	return entry
}

// handleSessionOp serves session save/load/delete with the server lock held.
func (s *clientCacheServer) handleSessionOp(req request, a clientCacheAction) response {
	switch a.Op {
	case "save_session":
		if s.store == nil {
			return response{ID: req.ID, OK: true, Result: ccReply{Error: "store closed"}}
		}
		err := s.store.SaveSession(ccSessionEntry(a))
		rep := s.replyLocked()
		if err != nil {
			rep.Error = err.Error()
		} else {
			rep.Saved = true
		}
		return response{ID: req.ID, OK: true, Result: rep}
	case "load_session":
		if s.store == nil {
			return response{ID: req.ID, OK: true, Result: ccReply{Error: "store closed"}}
		}
		entry, found, err := s.store.LoadSession(a.SessionID)
		rep := s.replyLocked()
		if err != nil {
			rep.Error = err.Error()
			return response{ID: req.ID, OK: true, Result: rep}
		}
		rep.Found = found
		if found {
			view := ccSessionView{
				SessionID:   entry.SessionID,
				ServerID:    entry.ServerID,
				InstanceID:  entry.InstanceID,
				LastSeq:     entry.LastSeq,
				UpdatedAtMs: entry.UpdatedAtMs,
				Title:       entry.Hydrate.Session.Title,
			}
			if len(entry.Hydrate.Turns) > 0 && len(entry.Hydrate.Turns[0].Items) > 0 {
				view.Text = entry.Hydrate.Turns[0].Items[0].Text
			}
			rep.Session = &view
		}
		return response{ID: req.ID, OK: true, Result: rep}
	case "delete_session":
		if s.store == nil {
			return response{ID: req.ID, OK: true, Result: ccReply{Error: "store closed"}}
		}
		err := s.store.DeleteSession(a.SessionID)
		rep := s.replyLocked()
		if err != nil {
			rep.Error = err.Error()
		} else {
			rep.Deleted = true
		}
		return response{ID: req.ID, OK: true, Result: rep}
	}
	return response{ID: req.ID, Error: fmt.Sprintf("unknown op %q", a.Op)}
}

// handleNodeOp serves node-index save/delete ops with the server lock held.
func (s *clientCacheServer) handleNodeOp(req request, a clientCacheAction) response {
	switch a.Op {
	case "save_node":
		if s.store == nil {
			return response{ID: req.ID, OK: true, Result: ccReply{Error: "store closed"}}
		}
		entry := clientcache.CachedNodeIndex{
			NodeID:      a.NodeID,
			InstanceID:  a.InstanceID,
			Revision:    a.Revision,
			UpdatedAtMs: a.UpdatedAt,
			AgentIndex: agentproto.IndexSnapshot{
				Revision: a.Revision,
				Projects: []agentproto.Project{{ID: a.ProjectID, Name: "tear-" + a.ProjectID, RootPath: "/tmp/" + a.ProjectID}},
				Sessions: []agentproto.Session{{ID: a.SessionID, ProjectID: a.ProjectID, Title: a.Title}},
			},
		}
		err := s.store.SaveNodeIndex(entry)
		rep := s.replyLocked()
		if err != nil {
			rep.Error = err.Error()
		} else {
			rep.Saved = true
		}
		return response{ID: req.ID, OK: true, Result: rep}
	case "save_huge_node":
		if s.store == nil {
			return response{ID: req.ID, OK: true, Result: ccReply{Error: "store closed"}}
		}
		raw := make([]byte, a.HugeBytes)
		_, _ = rand.Read(raw)
		blob := base64.StdEncoding.EncodeToString(raw)
		err := s.store.SaveNodeIndex(clientcache.CachedNodeIndex{
			NodeID:     a.NodeID,
			InstanceID: a.InstanceID,
			Revision:   a.Revision,
			AgentIndex: agentproto.IndexSnapshot{
				Revision: a.Revision,
				Sessions: []agentproto.Session{{ID: "huge", Title: blob}},
			},
		})
		rep := s.replyLocked()
		if err != nil {
			rep.Error = err.Error()
		} else {
			rep.Saved = true
		}
		return response{ID: req.ID, OK: true, Result: rep}
	case "delete_node":
		if s.store == nil {
			return response{ID: req.ID, OK: true, Result: ccReply{Error: "store closed"}}
		}
		err := s.store.DeleteNodeIndex(a.NodeID)
		rep := s.replyLocked()
		if err != nil {
			rep.Error = err.Error()
		} else {
			rep.Deleted = true
		}
		return response{ID: req.ID, OK: true, Result: rep}
	}
	return response{ID: req.ID, Error: fmt.Sprintf("unknown op %q", a.Op)}
}

// handleStoreOp serves bulk fill plus store lifecycle ops with the lock held.
func (s *clientCacheServer) handleStoreOp(req request, a clientCacheAction) response {
	switch a.Op {
	case "fill_sessions":
		if s.store == nil {
			return response{ID: req.ID, OK: true, Result: ccReply{Error: "store closed"}}
		}
		pause := time.Duration(a.PauseMs) * time.Millisecond
		filled := 0
		for i := 0; i < a.Count; i++ {
			id := fmt.Sprintf("%s%d", a.Prefix, i)
			err := s.store.SaveSession(clientcache.CachedSessionHydrate{
				SessionID:  id,
				ServerID:   a.ServerID,
				InstanceID: a.InstanceID,
				Hydrate: agentproto.HydrateResult{
					Session: agentproto.Session{ID: id, ProjectID: a.ProjectID, Title: id},
					Turns:   []agentproto.HydrateTurn{{TurnID: "t", Status: "completed", Items: []agentproto.TurnItem{{ID: "i", Kind: "assistant", Text: a.Text, Status: "completed"}}}},
				},
			})
			if err != nil {
				rep := s.replyLocked()
				rep.Error = err.Error()
				rep.Filled = filled
				return response{ID: req.ID, OK: true, Result: rep}
			}
			filled++
			time.Sleep(pause)
		}
		rep := s.replyLocked()
		rep.Filled = filled
		return response{ID: req.ID, OK: true, Result: rep}
	case "reopen":
		s.closeLocked()
		s.openLocked()
		rep := s.replyLocked()
		return response{ID: req.ID, OK: true, Result: rep}
	case "close":
		s.closeLocked()
		return response{ID: req.ID, OK: true, Result: ccReply{}}
	case "snapshot":
		return response{ID: req.ID, OK: true, Result: s.replyLocked()}
	default:
		return response{ID: req.ID, Error: fmt.Sprintf("unknown op %q", a.Op)}
	}
}
