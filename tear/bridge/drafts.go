// Composer draft store target for the Tear model tests.
//
// It drives the real agentsvc draft store (PutDraft / GetDraft / ListDrafts /
// DeleteDraft) over the bridge protocol with an injectable clock. The restart
// op closes the service and reopens it on the same state directory, so the
// model can check that persisted drafts survive a restart.
package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

type draftAction struct {
	Op        string   `json:"op"`
	Key       string   `json:"key"`
	SessionID string   `json:"sessionId"`
	ProjectID string   `json:"projectId"`
	Text      string   `json:"text"`
	Engine    string   `json:"engine"`
	Model     string   `json:"model"`
	Always    *bool    `json:"alwaysThinking"`
	Attach    []string `json:"attachments"`
	UpdatedAt int64    `json:"updatedAtMs"`
	NowMs     int64    `json:"nowMs"`
	Count     int      `json:"count"`
	Prefix    string   `json:"prefix"`
	StartAt   int64    `json:"startAt"`
}

type draftView struct {
	Key       string   `json:"key"`
	SessionID string   `json:"sessionId,omitempty"`
	ProjectID string   `json:"projectId,omitempty"`
	Text      string   `json:"text,omitempty"`
	Engine    string   `json:"engine,omitempty"`
	Model     string   `json:"model,omitempty"`
	Always    *bool    `json:"alwaysThinking,omitempty"`
	Attach    []string `json:"attachments,omitempty"`
	UpdatedAt int64    `json:"updatedAtMs"`
}

type draftsReply struct {
	Changed     bool        `json:"changed,omitempty"`
	Found       bool        `json:"found,omitempty"`
	Draft       *draftView  `json:"draft,omitempty"`
	Retrieved   *draftView  `json:"retrieved,omitempty"`
	RetrievedOK bool        `json:"retrievedOK,omitempty"`
	Drafts      []draftView `json:"drafts,omitempty"`
	Count       int         `json:"count,omitempty"`
	NowMs       int64       `json:"nowMs,omitempty"`
	Put         int         `json:"put,omitempty"`
}

type draftsServer struct {
	mu     sync.Mutex
	svc    *agentsvc.Service
	opts   agentsvc.Options
	nowMs  atomic.Int64
	opened bool
	err    error
}

func draftViewOf(in agentproto.ComposerDraft) draftView {
	out := draftView{
		Key:       in.Key,
		SessionID: in.SessionID,
		ProjectID: in.ProjectID,
		Text:      in.Draft,
		Engine:    in.EngineOverride,
		Model:     in.ModelOverride,
		Attach:    append([]string(nil), in.Attachments...),
		UpdatedAt: in.UpdatedAtMs,
	}
	if in.AlwaysThinkingOverride != nil {
		v := *in.AlwaysThinkingOverride
		out.Always = &v
	}
	return out
}

func draftFromAction(a draftAction) agentproto.ComposerDraft {
	return agentproto.ComposerDraft{
		Key:                    a.Key,
		SessionID:              a.SessionID,
		ProjectID:              a.ProjectID,
		Draft:                  a.Text,
		EngineOverride:         a.Engine,
		ModelOverride:          a.Model,
		AlwaysThinkingOverride: a.Always,
		Attachments:            append([]string(nil), a.Attach...),
		UpdatedAtMs:            a.UpdatedAt,
	}
}

func newDraftsServer() *draftsServer {
	s := &draftsServer{}
	s.nowMs.Store(time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC).UnixMilli())
	s.open(true)
	return s
}

func (s *draftsServer) now() time.Time { return time.UnixMilli(s.nowMs.Load()) }

func (s *draftsServer) open(first bool) {
	stateDir := strings.TrimSpace(os.Getenv("KONG_TEAR_STATE"))
	if stateDir == "" {
		dir, err := os.MkdirTemp("", "kong-tear-drafts-")
		if err != nil {
			s.err = err
			return
		}
		stateDir = dir
	} else if first {
		if err := os.RemoveAll(stateDir); err != nil {
			s.err = err
			return
		}
	}
	home := filepath.Join(stateDir, "home")
	workspace := filepath.Join(stateDir, "workspace")
	for _, dir := range []string{home, workspace} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			s.err = err
			return
		}
	}
	_ = os.Setenv("HOME", home)
	s.opts = agentsvc.Options{
		StateDir:                    stateDir,
		Now:                         s.now,
		BinaryAutoCheckStartupDelay: 24 * time.Hour,
	}
	svc, err := agentsvc.New(s.opts)
	if err != nil {
		s.err = err
		return
	}
	s.svc = svc
	s.opened = true
}

func (s *draftsServer) handle(req request) response {
	var a draftAction
	if len(req.Action) > 0 {
		if err := json.Unmarshal(req.Action, &a); err != nil {
			return response{ID: req.ID, OK: false, Error: "bad action: " + err.Error()}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return response{ID: req.ID, OK: false, Error: s.err.Error()}
	}
	if s.svc == nil {
		return response{ID: req.ID, OK: false, Error: "service unavailable"}
	}
	switch req.Op {
	case "put":
		return s.put(a, req.ID)
	case "get":
		draft, ok := s.svc.GetDraft(a.Key)
		reply := draftsReply{Found: ok}
		if ok {
			v := draftViewOf(draft)
			reply.Draft = &v
		}
		return response{ID: req.ID, OK: true, Result: reply}
	case "delete":
		changed, err := s.svc.DeleteDraft(a.Key)
		if err != nil {
			return response{ID: req.ID, OK: false, Error: err.Error()}
		}
		return response{ID: req.ID, OK: true, Result: draftsReply{Changed: changed}}
	case "list":
		return response{ID: req.ID, OK: true, Result: s.listReply()}
	case "set_now":
		if a.NowMs > 0 {
			s.nowMs.Store(a.NowMs)
		}
		return response{ID: req.ID, OK: true, Result: draftsReply{NowMs: s.nowMs.Load()}}
	case "put_burst":
		return s.putBurst(a, req.ID)
	case "restart":
		if s.svc != nil {
			_ = s.svc.Close()
			s.svc = nil
		}
		s.open(false)
		if s.err != nil {
			return response{ID: req.ID, OK: false, Error: s.err.Error()}
		}
		return response{ID: req.ID, OK: true, Result: s.listReply()}
	case "snapshot":
		return response{ID: req.ID, OK: true, Result: s.listReply()}
	default:
		return response{ID: req.ID, OK: false, Error: "unknown op " + req.Op}
	}
}

func (s *draftsServer) put(a draftAction, id int) response {
	draft, changed, err := s.svc.PutDraft(draftFromAction(a))
	if err != nil {
		return response{ID: id, OK: false, Error: err.Error()}
	}
	v := draftViewOf(draft)
	reply := draftsReply{Changed: changed, Draft: &v}
	// Immediate read-back: a put that reports changed must be retrievable.
	if got, ok := s.svc.GetDraft(draft.Key); ok {
		rv := draftViewOf(got)
		reply.Retrieved = &rv
		reply.RetrievedOK = true
	}
	return response{ID: id, OK: true, Result: reply}
}

func (s *draftsServer) putBurst(a draftAction, id int) response {
	n := a.Count
	if n <= 0 {
		n = 4
	}
	put := 0
	for i := 0; i < n; i++ {
		in := draftFromAction(a)
		in.Key = a.Prefix + indexText(i)
		in.Draft = a.Text + indexText(i)
		if a.StartAt > 0 {
			in.UpdatedAtMs = a.StartAt + int64(i)
		}
		if _, _, err := s.svc.PutDraft(in); err != nil {
			return response{ID: id, OK: false, Error: err.Error()}
		}
		put++
	}
	reply := s.listReply()
	reply.Put = put
	return response{ID: id, OK: true, Result: reply}
}

func (s *draftsServer) listReply() draftsReply {
	all := s.svc.ListDrafts()
	keys := make([]string, 0, len(all))
	for k := range all {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	reply := draftsReply{Count: len(keys), NowMs: s.nowMs.Load()}
	for _, k := range keys {
		reply.Drafts = append(reply.Drafts, draftViewOf(all[k]))
	}
	return reply
}
