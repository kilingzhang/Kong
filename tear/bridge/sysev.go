// System event queue target for the Tear model tests.
//
// It wires a real agentsvc.Service with a hermetic state directory, a caller
// session and a target session, then exposes the system-notification channel
// (HandleSessionSendMCP -> deliverSystemEventTurn/enqueuePendingSystemEvent)
// and the unified drain (DrainNextQueuedTurn) over the bridge protocol.
//
// The model checks cross-channel priority, the 20-event / 128 KiB batch limits,
// and that no event is lost or reordered by a drain or a priority insert.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

type sysevAction struct {
	Op             string `json:"op"`
	Body           string `json:"body"`
	Priority       bool   `json:"priority"`
	Count          int    `json:"count"`
	Fail           bool   `json:"fail"`
	Interleave     bool   `json:"interleave"`
	InterleaveUser bool   `json:"interleaveUser"`
}

type sysevSysItem struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"`
	Title  string `json:"title"`
	Source string `json:"source"`
	Body   string `json:"body"`
}

type sysevUserItem struct {
	ID       string `json:"id"`
	Prompt   string `json:"prompt"`
	Priority bool   `json:"priority"`
}

type sysevSnap struct {
	Sys        []sysevSysItem  `json:"sys"`
	User       []sysevUserItem `json:"user"`
	Status     string          `json:"status"`
	ActiveTurn string          `json:"activeTurn"`
	Busy       bool            `json:"busy"`
	CallerID   string          `json:"callerID"`
	CallerTtl  string          `json:"callerTitle"`
}

type sysevReply struct {
	Snapshot sysevSnap `json:"snapshot"`
	Error    string    `json:"error,omitempty"`

	// Send outcome (the first send when a burst op enqueues several).
	Dispatched bool   `json:"dispatched,omitempty"`
	TurnID     string `json:"turnID,omitempty"`
	QueueLen   int    `json:"queueLen,omitempty"`

	// Drain outcome.
	Started       bool   `json:"started,omitempty"`
	StartedTurn   string `json:"startedTurn,omitempty"`
	StartedPrompt string `json:"startedPrompt,omitempty"`
}

type sysevServer struct {
	svc      *agentsvc.Service
	driver   *tearMockDriver
	sid      string
	callerID string
	initErr  error
}

func newSysevServer() *sysevServer {
	s := &sysevServer{}
	s.init()
	return s
}

func (s *sysevServer) init() {
	stateDir := strings.TrimSpace(os.Getenv("KONG_TEAR_STATE"))
	if stateDir == "" {
		dir, err := os.MkdirTemp("", "kong-tear-sysev-")
		if err != nil {
			s.initErr = err
			return
		}
		stateDir = dir
	} else {
		if err := os.RemoveAll(stateDir); err != nil {
			s.initErr = err
			return
		}
		if err := os.MkdirAll(stateDir, 0o755); err != nil {
			s.initErr = err
			return
		}
	}
	home := filepath.Join(stateDir, "home")
	workspace := filepath.Join(stateDir, "workspace")
	for _, dir := range []string{home, workspace} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			s.initErr = err
			return
		}
	}
	_ = os.Setenv("HOME", home)

	svc, err := agentsvc.New(agentsvc.Options{
		StateDir:                    stateDir,
		BinaryAutoCheckStartupDelay: 24 * time.Hour,
	})
	if err != nil {
		s.initErr = err
		return
	}
	s.svc = svc
	s.driver = newTearMockDriver()
	svc.RegisterDriver(s.driver)

	project, _, err := svc.AddProject("tear-sysev", workspace)
	if err != nil {
		s.initErr = err
		return
	}
	caller, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:   project.ID,
		Title:       "Coordinator",
		Engine:      agentproto.EngineClaude,
		Model:       "claude-opus-4-6",
		RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
	})
	if err != nil {
		s.initErr = err
		return
	}
	target, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:   project.ID,
		Title:       "Worker",
		Engine:      agentproto.EngineClaude,
		Model:       "claude-opus-4-6",
		RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
	})
	if err != nil {
		s.initErr = err
		return
	}
	s.callerID = caller.ID
	s.sid = target.ID

	// Start busy so sends take the queue path; drains make the session idle.
	if _, err := svc.UpdateSession(s.sid, func(st *agentproto.Session) {
		st.Status = "running"
	}); err != nil {
		s.initErr = err
	}
}

func (s *sysevServer) snapshot() sysevSnap {
	out := sysevSnap{CallerID: s.callerID, CallerTtl: "Coordinator"}
	if s.svc == nil {
		return out
	}
	for _, ev := range s.svc.PendingSystemEvents(s.sid) {
		out.Sys = append(out.Sys, sysevSysItem{
			ID: ev.ID, Kind: ev.Kind, Title: ev.Title, Source: ev.SourceSessionID, Body: ev.Body,
		})
	}
	for _, qt := range s.svc.QueuedTurns(s.sid) {
		out.User = append(out.User, sysevUserItem{ID: qt.ID, Prompt: qt.Prompt, Priority: qt.Priority})
	}
	if sess, _, ok := s.svc.FindSession(s.sid); ok {
		out.Status = sess.Status
	}
	out.ActiveTurn = s.svc.ActiveTurnForSession(s.sid)
	out.Busy = out.Status == "running" || out.ActiveTurn != "" || s.svc.HasActiveOrStartingTurn(s.sid)
	return out
}

// sendSys enqueues one system message per body. The first send may dispatch a
// turn directly when the session is idle; later sends queue because that turn
// is now active.
func (s *sysevServer) sendSys(bodies []string, priority bool) (dispatched bool, turnID string, queueLen int, err error) {
	for i, body := range bodies {
		args, mErr := json.Marshal(map[string]any{
			"session_id": s.sid,
			"action":     "message",
			"prompt":     body,
			"priority":   priority,
		})
		if mErr != nil {
			return false, "", 0, mErr
		}
		raw, sendErr := s.svc.HandleSessionSendMCP(context.Background(), s.callerID, args)
		if sendErr != nil {
			return false, "", 0, sendErr
		}
		var res struct {
			Dispatched bool   `json:"dispatched"`
			TurnID     string `json:"turn_id"`
			QueueLen   int    `json:"queue_len"`
		}
		if uErr := json.Unmarshal(raw, &res); uErr != nil {
			return false, "", 0, uErr
		}
		if i == 0 {
			dispatched, turnID = res.Dispatched, res.TurnID
		}
		queueLen = res.QueueLen
	}
	return dispatched, turnID, queueLen, nil
}

func (s *sysevServer) sendUser(prompt string, priority bool, count int) (dispatched bool, turnID string, queueLen int, err error) {
	if count < 1 {
		count = 1
	}
	for i := 0; i < count; i++ {
		p := prompt
		if count > 1 {
			p = prompt + "#" + indexText(i)
		}
		res, enqErr := s.svc.EnqueueTurn(context.Background(), agentproto.StartTurnOptions{
			SessionID:       s.sid,
			Prompt:          p,
			Priority:        priority,
			SkipTranslation: true,
		})
		if enqErr != nil {
			return false, "", 0, enqErr
		}
		if i == 0 {
			dispatched = res.Dispatched
			turnID = res.TurnID
		}
		queueLen = len(res.QueuedTurns)
	}
	return dispatched, turnID, queueLen, nil
}

// drain makes the session idle, clears any active turn, and runs one real
// unified drain synchronously. It reports the turn the mock driver started, if
// any, with the exact prompt the service sent.
func (s *sysevServer) drain(reply *sysevReply) {
	if _, err := s.svc.UpdateSession(s.sid, func(st *agentproto.Session) {
		st.Status = "idle"
	}); err != nil {
		reply.Error = err.Error()
		return
	}
	if active := s.svc.ActiveTurnForSession(s.sid); active != "" {
		s.svc.CompleteTurnRuntime(s.sid, active)
	}
	s.svc.ClearActiveTurn(s.sid)

	before := s.driver.startCount()
	s.svc.DrainNextQueuedTurn(s.sid)
	if starts := s.driver.startsSince(before); len(starts) > 0 {
		reply.Started = true
		reply.StartedTurn = starts[0].turnID
		reply.StartedPrompt = starts[0].prompt
	}
}

func (s *sysevServer) handle(req request) response {
	var a sysevAction
	if len(req.Action) > 0 {
		if err := json.Unmarshal(req.Action, &a); err != nil {
			return response{ID: req.ID, OK: false, Error: "bad action: " + err.Error()}
		}
	}
	if s.initErr != nil {
		return response{ID: req.ID, OK: false, Error: "sysev init: " + s.initErr.Error()}
	}
	reply := sysevReply{}
	switch req.Op {
	case "send_sys":
		n := a.Count
		if n < 1 {
			n = 1
		}
		bodies := make([]string, 0, n)
		for i := 0; i < n; i++ {
			body := a.Body
			if n > 1 {
				body = a.Body + "#" + indexText(i)
			}
			bodies = append(bodies, body)
		}
		d, tid, ql, err := s.sendSys(bodies, a.Priority)
		if err != nil {
			reply.Error = err.Error()
		}
		reply.Dispatched, reply.TurnID, reply.QueueLen = d, tid, ql
	case "send_user":
		d, tid, ql, err := s.sendUser(a.Body, a.Priority, a.Count)
		if err != nil {
			reply.Error = err.Error()
		}
		reply.Dispatched, reply.TurnID, reply.QueueLen = d, tid, ql
	case "drain":
		if a.Fail {
			s.driver.setErr(errors.New("tear mock start failure"))
			if a.Interleave || a.InterleaveUser {
				body := a.Body
				user := a.InterleaveUser
				s.driver.setBeforeErrStart(func() {
					// A priority notification arrives while the failed dispatch
					// is in flight.
					if user {
						_, _, _, _ = s.sendUser(body, true, 1)
					} else {
						_, _, _, _ = s.sendSys([]string{body}, true)
					}
				})
			}
		}
		s.drain(&reply)
		s.driver.clearErr()
		s.driver.setBeforeErrStart(nil)
	case "pause":
		if _, err := s.svc.UpdateSession(s.sid, func(st *agentproto.Session) {
			st.Status = "idle"
		}); err != nil {
			reply.Error = err.Error()
		} else {
			if active := s.svc.ActiveTurnForSession(s.sid); active != "" {
				s.svc.CompleteTurnRuntime(s.sid, active)
			}
			s.svc.ClearActiveTurn(s.sid)
		}
	case "snapshot":
	default:
		return response{ID: req.ID, OK: false, Error: "unknown op " + req.Op}
	}
	reply.Snapshot = s.snapshot()
	return response{ID: req.ID, OK: true, Result: reply}
}
