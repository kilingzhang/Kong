// Session event replay target for the Tear model tests.
//
// It wires a real agentsvc.Service with a hermetic state directory and exposes
// EmitSessionEvent, SessionLastSeq and ReplayEventsSince over the bridge
// protocol. Events are plain "warning" events whose Title carries a generated
// payload, so the model can check that replay returns exactly the events it
// emitted, in sequence order, across ring wraparound, byte-limit eviction and
// oversized events.
package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

type streamAction struct {
	Op    string   `json:"op"`
	SID   string   `json:"sid"`
	Tag   string   `json:"tag"`
	Size  int      `json:"size"`
	Count int      `json:"count"`
	After uint64   `json:"after"`
	SIDs  []string `json:"sids"`
}

type streamEventSnap struct {
	Seq   uint64 `json:"seq"`
	Title string `json:"title"`
	Type  string `json:"type"`
}

type streamReply struct {
	Seq     uint64            `json:"seq,omitempty"`
	Last    uint64            `json:"last"`
	OK      bool              `json:"ok"`
	Events  []streamEventSnap `json:"events,omitempty"`
	Seqs    []uint64          `json:"seqs,omitempty"`
	Tags    []string          `json:"tags,omitempty"`
	LastSeq uint64            `json:"lastSeq,omitempty"`
	Lasts   map[string]uint64 `json:"lasts,omitempty"`
}

type streamServer struct {
	svc     *agentsvc.Service
	initErr error
}

func newStreamServer() *streamServer {
	s := &streamServer{}
	s.init()
	return s
}

func (s *streamServer) init() {
	stateDir := strings.TrimSpace(os.Getenv("KONG_TEAR_STATE"))
	if stateDir == "" {
		dir, err := os.MkdirTemp("", "kong-tear-stream-")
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
	if err := os.MkdirAll(home, 0o755); err != nil {
		s.initErr = err
		return
	}
	_ = os.Setenv("HOME", home)

	svc, err := agentsvc.New(agentsvc.Options{StateDir: stateDir})
	if err != nil {
		s.initErr = err
		return
	}
	s.svc = svc
}

// streamPayload builds the deterministic Title for an event: a unique tag
// followed by filler, padded or cut to exactly size bytes. Tags are ASCII and
// short, so byte length and rune count agree.
func streamPayload(tag string, size int) string {
	if size <= 0 {
		return ""
	}
	if len(tag) >= size {
		return tag[:size]
	}
	return tag + strings.Repeat("x", size-len(tag))
}

func (s *streamServer) emit(sid, tag string, size int) uint64 {
	s.svc.EmitSessionEvent(agentproto.SessionEvent{
		Type:      "warning",
		SessionID: sid,
		Title:     streamPayload(tag, size),
	})
	return s.svc.SessionLastSeq(sid)
}

func (s *streamServer) handle(req request) response {
	var a streamAction
	if len(req.Action) > 0 {
		if err := json.Unmarshal(req.Action, &a); err != nil {
			return response{ID: req.ID, OK: false, Error: "bad action: " + err.Error()}
		}
	}
	if s.initErr != nil {
		return response{ID: req.ID, OK: false, Error: "stream init: " + s.initErr.Error()}
	}
	reply := streamReply{}
	switch req.Op {
	case "emit":
		reply.Seq = s.emit(a.SID, a.Tag, a.Size)
		reply.LastSeq = s.svc.SessionLastSeq(a.SID)
	case "emit_burst":
		n := a.Count
		if n <= 0 {
			n = 1
		}
		reply.Seqs = make([]uint64, 0, n)
		reply.Tags = make([]string, 0, n)
		for i := 0; i < n; i++ {
			tag := a.Tag
			if n > 1 {
				tag = a.Tag + "-" + indexText(i)
			}
			reply.Seqs = append(reply.Seqs, s.emit(a.SID, tag, a.Size))
			reply.Tags = append(reply.Tags, tag)
		}
		reply.LastSeq = s.svc.SessionLastSeq(a.SID)
	case "replay":
		events, last, ok := s.svc.ReplayEventsSince(a.SID, a.After)
		reply.Last = last
		reply.OK = ok
		reply.Events = make([]streamEventSnap, len(events))
		for i, ev := range events {
			reply.Events[i] = streamEventSnap{Seq: ev.Seq, Title: ev.Title, Type: ev.Type}
		}
	case "last":
		reply.Last = s.svc.SessionLastSeq(a.SID)
	case "snapshot":
		reply.Lasts = make(map[string]uint64, len(a.SIDs))
		for _, sid := range a.SIDs {
			reply.Lasts[sid] = s.svc.SessionLastSeq(sid)
		}
	default:
		return response{ID: req.ID, OK: false, Error: "unknown op " + req.Op}
	}
	return response{ID: req.ID, OK: true, Result: reply}
}

// indexText formats a small non-negative loop index.
func indexText(v int) string {
	if v == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}
