// Queue and client-turn dedup target for the Tear model tests.
//
// It wires a real agentsvc.Service with a hermetic state directory and a mock
// Claude driver, then exposes EnqueueTurnWithClientMessageID, RemoveQueuedTurn,
// MoveQueuedTurn, ExistingClientTurn, and DrainNextQueuedTurn over the bridge
// protocol. The mock driver makes DrainNextQueuedTurn start a turn
// synchronously without a real provider process.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

type queueAction struct {
	Op       string `json:"op"`
	Key      string `json:"key"`
	Prompt   string `json:"prompt"`
	Priority bool   `json:"priority"`
	QueueID  string `json:"queueID"`
	TargetID string `json:"targetID"`
	Before   bool   `json:"before"`
	Count    int    `json:"count"`
	MS       int64  `json:"ms"`
}

type queueItemSnap struct {
	ID              string `json:"id"`
	Prompt          string `json:"prompt"`
	ClientMessageID string `json:"clientMessageID"`
	Priority        bool   `json:"priority"`
}

type queueSnapshot struct {
	Queue      []queueItemSnap `json:"queue"`
	Status     string          `json:"status"`
	ActiveTurn string          `json:"activeTurn"`
	Busy       bool            `json:"busy"`
}

type queueOutcome struct {
	QueuedID   string `json:"queuedID,omitempty"`
	TurnID     string `json:"turnID,omitempty"`
	Dispatched bool   `json:"dispatched,omitempty"`
	Error      string `json:"error,omitempty"`
}

type queueReply struct {
	Snapshot queueSnapshot `json:"snapshot"`
	Error    string        `json:"error,omitempty"`

	// Enqueue outcome.
	QueuedID   string `json:"queuedID,omitempty"`
	TurnID     string `json:"turnID,omitempty"`
	Dispatched bool   `json:"dispatched,omitempty"`

	// ExistingClientTurn outcome.
	Found            bool   `json:"found,omitempty"`
	ExistingQueuedID string `json:"existingQueuedID,omitempty"`
	ExistingTurnID   string `json:"existingTurnID,omitempty"`

	// Remove outcome.
	RemovedID string `json:"removedID,omitempty"`
	Removed   bool   `json:"removed,omitempty"`

	// Drain outcome.
	DrainedID   string `json:"drainedID,omitempty"`
	DrainedKey  string `json:"drainedKey,omitempty"`
	DrainedTurn string `json:"drainedTurn,omitempty"`

	// Steer outcome.
	Steered      bool   `json:"steered,omitempty"`
	SteerLive    bool   `json:"steerLive,omitempty"`
	SteerKey     string `json:"steerKey,omitempty"`
	SteerQueueID string `json:"steerQueueID,omitempty"`
	SteerTurnID  string `json:"steerTurnID,omitempty"`

	// ExistingClientTurn probe after a successful steer, so the model can
	// check that a delivered steer stays deduplicated.
	SteerExistingFound   bool   `json:"steerExistingFound,omitempty"`
	SteerExistingTurnID  string `json:"steerExistingTurnID,omitempty"`
	SteerExistingQueueID string `json:"steerExistingQueueID,omitempty"`

	// Concurrent enqueue outcomes.
	Concurrent []queueOutcome `json:"concurrent,omitempty"`
	Stress     []stressRound  `json:"stress,omitempty"`
}

type stressRound struct {
	Key         string   `json:"key"`
	QueueCount  int      `json:"queueCount"`
	DistinctIDs int      `json:"distinctIDs"`
	Errors      []string `json:"errors,omitempty"`
}

type queueServer struct {
	svc     *agentsvc.Service
	sid     string
	driver  *tearMockDriver
	initErr error

	nowBase time.Time
	nowOff  atomic.Int64

	stressSeq int
}

func newQueueServer() *queueServer {
	s := &queueServer{nowBase: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	s.init()
	return s
}

func (s *queueServer) now() time.Time {
	return s.nowBase.Add(time.Duration(s.nowOff.Load()))
}

func (s *queueServer) init() {
	stateDir := strings.TrimSpace(os.Getenv("KONG_TEAR_STATE"))
	if stateDir == "" {
		dir, err := os.MkdirTemp("", "kong-tear-queue-")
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
		Now:                         s.now,
		BinaryAutoCheckStartupDelay: 24 * time.Hour,
	})
	if err != nil {
		s.initErr = err
		return
	}
	s.svc = svc
	s.driver = newTearMockDriver()
	svc.RegisterDriver(s.driver)

	project, _, err := svc.AddProject("tear-queue", workspace)
	if err != nil {
		s.initErr = err
		return
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: project.ID,
		Title:     "tear-queue",
		Engine:    agentproto.EngineClaude,
		Model:     "claude-opus-4-6",
	})
	if err != nil {
		s.initErr = err
		return
	}
	s.sid = sess.ID

	// A fresh session is idle. Start it "running" so sends take the queue path;
	// the model drives draining explicitly.
	if _, err := svc.UpdateSession(s.sid, func(st *agentproto.Session) {
		st.Status = "running"
	}); err != nil {
		s.initErr = err
	}
}

func (s *queueServer) snapshot() queueSnapshot {
	out := queueSnapshot{}
	if s.svc == nil {
		return out
	}
	queued := s.svc.QueuedTurns(s.sid)
	out.Queue = make([]queueItemSnap, 0, len(queued))
	for _, qt := range queued {
		out.Queue = append(out.Queue, queueItemSnap{
			ID:              qt.ID,
			Prompt:          qt.Prompt,
			ClientMessageID: qt.ClientMessageID,
			Priority:        qt.Priority,
		})
	}
	if sess, _, ok := s.svc.FindSession(s.sid); ok {
		out.Status = sess.Status
	}
	out.ActiveTurn = s.svc.ActiveTurnForSession(s.sid)
	out.Busy = out.Status == "running" || out.ActiveTurn != "" || s.svc.HasActiveOrStartingTurn(s.sid)
	return out
}

func (s *queueServer) existing(key string) (agentproto.EnqueueTurnResult, bool) {
	return s.svc.ExistingClientTurn(s.sid, key)
}

func (s *queueServer) enqueue(key, prompt string, priority bool) queueOutcome {
	res, err := s.svc.EnqueueTurnWithClientMessageID(context.Background(), agentproto.StartTurnOptions{
		SessionID:       s.sid,
		Prompt:          prompt,
		ClientMessageID: key,
		Priority:        priority,
		SkipTranslation: true,
	})
	if err != nil {
		return queueOutcome{Error: err.Error()}
	}
	out := queueOutcome{TurnID: res.TurnID, Dispatched: res.Dispatched}
	if res.Queued != nil {
		out.QueuedID = res.Queued.ID
	}
	return out
}

func (s *queueServer) handle(req request) response {
	var a queueAction
	if len(req.Action) > 0 {
		if err := json.Unmarshal(req.Action, &a); err != nil {
			return response{ID: req.ID, OK: false, Error: "bad action: " + err.Error()}
		}
	}
	if s.initErr != nil {
		return response{ID: req.ID, OK: false, Error: "queue init: " + s.initErr.Error()}
	}
	reply := queueReply{}
	switch req.Op {
	case "snapshot":
	case "enqueue":
		out := s.enqueue(a.Key, a.Prompt, a.Priority)
		reply.QueuedID, reply.TurnID, reply.Dispatched = out.QueuedID, out.TurnID, out.Dispatched
		reply.Error = out.Error
	case "enqueue_concurrent":
		reply.Concurrent = s.concurrent(a)
	case "stress_concurrent":
		reply.Stress = s.stress(a)
	case "existing":
		res, ok := s.existing(a.Key)
		if ok {
			reply.Found = true
			reply.ExistingTurnID = res.TurnID
			if res.Queued != nil {
				reply.ExistingQueuedID = res.Queued.ID
			}
		}
	case "remove":
		removed, _, ok, err := s.svc.RemoveQueuedTurn(s.sid, a.QueueID)
		if err != nil {
			reply.Error = err.Error()
		} else {
			reply.Removed = ok
			reply.RemovedID = removed.ID
		}
	case "move":
		if err := s.svc.MoveQueuedTurn(s.sid, a.QueueID, a.TargetID, a.Before); err != nil {
			reply.Error = err.Error()
		}
	case "steer":
		s.steer(a.QueueID, "", &reply)
	case "steer_key":
		key := strings.TrimSpace(a.Key)
		queueID := ""
		for _, qt := range s.svc.QueuedTurns(s.sid) {
			if qt.ClientMessageID == key {
				queueID = qt.ID
				break
			}
		}
		s.steer(queueID, key, &reply)
	case "drain":
		s.drain(&reply)
	case "set_busy":
		if _, err := s.svc.UpdateSession(s.sid, func(st *agentproto.Session) {
			st.Status = "running"
		}); err != nil {
			reply.Error = err.Error()
		}
	case "advance":
		if a.MS > 0 {
			s.nowOff.Add(a.MS * int64(time.Millisecond))
		}
	default:
		return response{ID: req.ID, OK: false, Error: "unknown op " + req.Op}
	}
	reply.Snapshot = s.snapshot()
	return response{ID: req.ID, OK: true, Result: reply}
}

// drain makes the session look idle, clears the mock turn tracking, and runs
// the real queue drain synchronously. The mock driver starts the drained turn
// in-process, so the dedup record upgrade happens before the reply.
func (s *queueServer) drain(reply *queueReply) {
	before := s.svc.QueuedTurns(s.sid)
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
	s.svc.DrainNextQueuedTurn(s.sid)

	after := s.svc.QueuedTurns(s.sid)
	stillQueued := make(map[string]bool, len(after))
	for _, qt := range after {
		stillQueued[qt.ID] = true
	}
	for _, qt := range before {
		if stillQueued[qt.ID] {
			continue
		}
		reply.DrainedID = qt.ID
		reply.DrainedKey = qt.ClientMessageID
		if qt.ClientMessageID != "" {
			if res, ok := s.existing(qt.ClientMessageID); ok {
				reply.DrainedTurn = res.TurnID
			}
		}
		break
	}
}

func (s *queueServer) steer(queueID, key string, reply *queueReply) {
	if key == "" && queueID != "" {
		for _, qt := range s.svc.QueuedTurns(s.sid) {
			if qt.ID == queueID {
				key = qt.ClientMessageID
				break
			}
		}
	}
	reply.SteerKey = key
	if queueID == "" {
		reply.Error = "queued message not found"
		return
	}
	res, err := s.svc.SteerQueuedTurn(context.Background(), s.sid, queueID)
	if err != nil {
		reply.Error = err.Error()
		return
	}
	reply.Steered = true
	reply.SteerLive = res.Steered
	reply.SteerQueueID = queueID
	reply.SteerTurnID = res.TurnID
	if key != "" {
		if existing, ok := s.existing(key); ok {
			reply.SteerExistingFound = true
			reply.SteerExistingTurnID = existing.TurnID
			if existing.Queued != nil {
				reply.SteerExistingQueueID = existing.Queued.ID
			}
		}
	}
}

func (s *queueServer) concurrent(a queueAction) []queueOutcome {
	count := a.Count
	if count < 2 {
		count = 2
	}
	out := make([]queueOutcome, count)
	var wg sync.WaitGroup
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			out[i] = s.enqueue(a.Key, fmt.Sprintf("%s-%d", a.Prompt, i), a.Priority)
		}(i)
	}
	wg.Wait()
	return out
}

// stress runs many rounds of same-key concurrent retries and reports how many
// queue entries each key produced. Every round must coalesce to exactly one.
func (s *queueServer) stress(a queueAction) []stressRound {
	_, _ = s.svc.UpdateSession(s.sid, func(st *agentproto.Session) {
		st.Status = "running"
	})
	rounds := a.Count
	if rounds <= 0 {
		rounds = 12
	}
	const retries = 8
	out := make([]stressRound, 0, rounds)
	for i := 0; i < rounds; i++ {
		s.stressSeq++
		key := fmt.Sprintf("stress-%d", s.stressSeq)
		results := make([]queueOutcome, retries)
		var wg sync.WaitGroup
		for j := 0; j < retries; j++ {
			wg.Add(1)
			go func(j int) {
				defer wg.Done()
				results[j] = s.enqueue(key, fmt.Sprintf("stress-%d", j), false)
			}(j)
		}
		wg.Wait()

		ids := map[string]bool{}
		var errs []string
		for _, res := range results {
			if res.Error != "" {
				errs = append(errs, res.Error)
				continue
			}
			if res.QueuedID != "" {
				ids[res.QueuedID] = true
			}
		}
		count := 0
		for _, qt := range s.svc.QueuedTurns(s.sid) {
			if qt.ClientMessageID == key {
				count++
			}
		}
		out = append(out, stressRound{Key: key, QueueCount: count, DistinctIDs: len(ids), Errors: errs})

		// Restore the queue shape for the model's own bookkeeping.
		for _, qt := range s.svc.QueuedTurns(s.sid) {
			if qt.ClientMessageID == key {
				_, _, _, _ = s.svc.RemoveQueuedTurn(s.sid, qt.ID)
			}
		}
	}
	return out
}

// tearMockDriver is a minimal ProviderDriver that opens in-memory sessions and
// starts turns synchronously. It exists so queue drains complete without a
// real provider binary.
type tearMockDriver struct {
	mu             sync.Mutex
	live           map[string]*tearMockSession
	starts         int
	err            error
	startLog       []tearMockStart
	beforeErrStart func()
}

type tearMockStart struct {
	turnID string
	prompt string
}

func (d *tearMockDriver) setErr(err error) {
	d.mu.Lock()
	d.err = err
	d.mu.Unlock()
}

func (d *tearMockDriver) setBeforeErrStart(fn func()) {
	d.mu.Lock()
	d.beforeErrStart = fn
	d.mu.Unlock()
}

func (d *tearMockDriver) clearErr() {
	d.setErr(nil)
}

func (d *tearMockDriver) startCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.startLog)
}

func (d *tearMockDriver) startsSince(n int) []tearMockStart {
	d.mu.Lock()
	defer d.mu.Unlock()
	if n < 0 || n > len(d.startLog) {
		n = len(d.startLog)
	}
	out := make([]tearMockStart, len(d.startLog)-n)
	copy(out, d.startLog[n:])
	return out
}

func newTearMockDriver() *tearMockDriver {
	return &tearMockDriver{live: map[string]*tearMockSession{}}
}

func (d *tearMockDriver) Name() string { return agentproto.DriverClaude }

func (d *tearMockDriver) OpenSession(_ context.Context, cfg agentsvc.ProviderSessionConfig) (agentsvc.ProviderSession, error) {
	s := &tearMockSession{cfg: cfg, drv: d, alive: true}
	d.mu.Lock()
	d.live[cfg.SessionID] = s
	d.mu.Unlock()
	return s, nil
}

func (d *tearMockDriver) ListModels(context.Context, string) ([]agentproto.ModelOption, error) {
	return nil, nil
}

func (d *tearMockDriver) ListSkills(context.Context, string) ([]agentproto.SkillMeta, error) {
	return nil, nil
}

func (d *tearMockDriver) Close() error { return nil }

type tearMockSession struct {
	cfg   agentsvc.ProviderSessionConfig
	drv   *tearMockDriver
	mu    sync.Mutex
	alive bool
	seq   int
}

func (s *tearMockSession) Driver() string             { return s.drv.Name() }
func (s *tearMockSession) ProviderInstanceID() string { return s.cfg.ProviderInstanceID }
func (s *tearMockSession) ServerID() string           { return s.cfg.ServerID }
func (s *tearMockSession) NativeThreadID() string {
	return "tear-thread-" + s.cfg.SessionID
}
func (s *tearMockSession) Cwd() string           { return s.cfg.Cwd }
func (s *tearMockSession) RuntimeMode() string   { return s.cfg.RuntimeMode }
func (s *tearMockSession) CurrentModel() string  { return s.cfg.Profile.Model }
func (s *tearMockSession) CurrentEffort() string { return s.cfg.Profile.Effort }

func (s *tearMockSession) Alive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.alive
}

func (s *tearMockSession) SwitchModelInSession(context.Context, string, string, string) error {
	return nil
}

func (s *tearMockSession) AttachMCP(context.Context, string, string) error { return nil }

func (s *tearMockSession) StartTurn(_ context.Context, req agentsvc.ProviderTurnRequest) (string, error) {
	s.drv.mu.Lock()
	if s.drv.err != nil {
		err := s.drv.err
		hook := s.drv.beforeErrStart
		s.drv.mu.Unlock()
		if hook != nil {
			hook()
		}
		return "", err
	}
	s.drv.starts++
	turnID := fmt.Sprintf("tear-turn-%d", s.drv.starts)
	s.drv.startLog = append(s.drv.startLog, tearMockStart{turnID: turnID, prompt: req.Prompt})
	s.drv.mu.Unlock()

	s.mu.Lock()
	s.seq++
	s.mu.Unlock()

	if s.cfg.OnEvent != nil {
		s.cfg.OnEvent(agentproto.SessionEvent{
			Type:      "turn_started",
			SessionID: s.cfg.SessionID,
			ThreadID:  s.NativeThreadID(),
			TurnID:    turnID,
		})
	}
	return turnID, nil
}

func (s *tearMockSession) SteerTurn(_ context.Context, req agentsvc.ProviderTurnRequest) (string, bool, error) {
	// Live sessions steer into the turn that is already running. The service
	// only calls SteerTurn after confirming the session is running with an
	// active turn, so reporting the hinted turn matches the real driver.
	if strings.TrimSpace(req.TurnIDHint) == "" {
		return "", false, errors.New("tear mock has no active turn to steer")
	}
	return req.TurnIDHint, true, nil
}

func (s *tearMockSession) InterruptTurn(context.Context, string) error { return nil }

func (s *tearMockSession) ForkSession(context.Context, agentsvc.ProviderForkOptions) (string, error) {
	return "", agentsvc.ErrUnsupportedCapability
}

func (s *tearMockSession) Close() error {
	s.mu.Lock()
	s.alive = false
	s.mu.Unlock()
	return nil
}
