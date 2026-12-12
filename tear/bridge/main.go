// Command kong-tear-bridge exposes selected Kong state machines to Tear model
// tests over a line-delimited JSON protocol: one request object per line on
// stdin, one reply object per line on stdout.
//
// Targets:
//
//	--target batcher  agentsvc.DeltaBatcher
//	--target binop    agentsvc.BinaryOpTracker
//	--target screen   agentproto.TerminalOutputScreenState
//	--target queue    agentsvc queue and client-turn dedup
//	--target stream   agentsvc session event replay runtime
//	--target sysev    agentsvc system event queue and unified drain
//	--target drafts   agentsvc composer draft store
//	--target citation citation codec and provider block round-trips
//	--target sessionsearch Codex rollout outline indexing across appends
//	--target agentproto system event prompt envelope round-trips
//	--target portfwd  portfwd.ListenerManager rules and stream accounting
//	--target clientcache client mirror cache save/load/delete and LRU eviction
//	--target profilesync gateway.ProfileSync mesh profile reconciliation
//	--target worktree  agentsvc/worktree lease lifecycle and reclamation
//	--target termsvc   termsvc terminal session lifecycle and closed history
//	--target gitpanel  gitpanel controller pane refresh, stale-callback guards, invalidation
//	--target orchestrator orchestrator planner/executor phase machine and soft gates
//	--target goal      goal scheduler lifecycle, budgets, and turn accounting
//	--target outbox    outbox offline queue ordering, retries, and persistence
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"sync"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

type request struct {
	ID     int             `json:"id"`
	Op     string          `json:"op"`
	Action json.RawMessage `json:"action"`
}

type response struct {
	ID     int    `json:"id"`
	OK     bool   `json:"ok"`
	Result any    `json:"result,omitempty"`
	Error  string `json:"error,omitempty"`
}

func main() {
	target := flag.String("target", "", "batcher or binop")
	flag.Parse()
	enc := json.NewEncoder(os.Stdout)
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 1<<20), 256<<20)

	var handle func(request) response
	switch *target {
	case "batcher":
		handle = newBatcherServer().handle
	case "binop":
		handle = newBinopServer().handle
	case "screen":
		handle = newScreenServer().handle
	case "queue":
		handle = newQueueServer().handle
	case "stream":
		handle = newStreamServer().handle
	case "sysev":
		handle = newSysevServer().handle
	case "drafts":
		handle = newDraftsServer().handle
	case "citation":
		handle = handleCitation
	case "sessionsearch":
		handle = handleSessionSearch
	case "agentproto":
		handle = handleAgentproto
	case "portfwd":
		handle = newPortfwdServer().handle
	case "clientcache":
		handle = newClientCacheServer().handle
	case "profilesync":
		handle = newProfileSyncServer().handle
	case "worktree":
		handle = newWorktreeServer().handle
	case "termsvc":
		handle = newTermsvcServer().handle
	case "gitpanel":
		handle = newGitpanelServer().handle
	case "orchestrator":
		handle = newOrcServer().handle
	case "goal":
		handle = newGoalServer().handle
	case "outbox":
		handle = newObServer().handle
	default:
		fmt.Fprintf(os.Stderr, "unknown target %q\n", *target)
		os.Exit(2)
	}

	for in.Scan() {
		line := in.Bytes()
		if len(line) == 0 {
			continue
		}
		var req request
		if err := json.Unmarshal(line, &req); err != nil {
			_ = enc.Encode(response{OK: false, Error: "bad request: " + err.Error()})
			continue
		}
		_ = enc.Encode(handle(req))
	}
}

// ---------------------------------------------------------------- batcher

type emittedDelta struct {
	Session    string `json:"session"`
	Turn       string `json:"turn"`
	Item       string `json:"item"`
	Type       string `json:"type"`
	Phase      string `json:"phase,omitempty"`
	Status     string `json:"status,omitempty"`
	Summary    int64  `json:"summary"`
	Delta      string `json:"delta"`
	ChunkIndex int    `json:"chunkIndex"`
	ChunkTotal int    `json:"chunkTotal"`
}

type batcherAction struct {
	Op      string `json:"op"`
	Session string `json:"session"`
	Turn    string `json:"turn"`
	Item    string `json:"item"`
	Type    string `json:"type"`
	Phase   string `json:"phase"`
	Status  string `json:"status"`
	Summary int64  `json:"summary"`
	Delta   string `json:"delta"`
	Count   int    `json:"count"`
}

type batcherSnap struct {
	Events     []emittedDelta `json:"events"`
	Closed     bool           `json:"closed"`
	AfterClose int            `json:"afterClose"`
}

type batcherServer struct {
	mu            sync.Mutex
	batcher       *agentsvc.DeltaBatcher
	events        []emittedDelta
	closed        bool
	afterClose    int
	closeReturned bool
}

func newBatcherServer() *batcherServer {
	s := &batcherServer{}
	s.reset()
	return s
}

func (s *batcherServer) reset() {
	s.mu.Lock()
	s.events = nil
	s.closed = false
	s.afterClose = 0
	s.closeReturned = false
	s.mu.Unlock()
	s.batcher = agentsvc.NewDeltaBatcher(func(ev agentproto.SessionEvent) {
		s.mu.Lock()
		if s.closeReturned {
			s.afterClose++
		}
		s.events = append(s.events, emittedDelta{
			Session:    ev.SessionID,
			Turn:       ev.TurnID,
			Item:       ev.ItemID,
			Type:       ev.Type,
			Phase:      ev.Phase,
			Status:     ev.Status,
			Summary:    ev.SummaryIndex,
			Delta:      ev.Delta,
			ChunkIndex: ev.ChunkIndex,
			ChunkTotal: ev.ChunkTotal,
		})
		s.mu.Unlock()
	})
}

func (s *batcherServer) event(a batcherAction) agentproto.SessionEvent {
	return agentproto.SessionEvent{
		SessionID:    a.Session,
		TurnID:       a.Turn,
		ItemID:       a.Item,
		Type:         a.Type,
		Phase:        a.Phase,
		Status:       a.Status,
		SummaryIndex: a.Summary,
		Delta:        a.Delta,
	}
}

func (s *batcherServer) snapshot() batcherSnap {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]emittedDelta, len(s.events))
	copy(out, s.events)
	return batcherSnap{Events: out, Closed: s.closed, AfterClose: s.afterClose}
}

func (s *batcherServer) handle(req request) response {
	var a batcherAction
	if len(req.Action) > 0 {
		if err := json.Unmarshal(req.Action, &a); err != nil {
			return response{ID: req.ID, OK: false, Error: "bad action: " + err.Error()}
		}
	}
	switch req.Op {
	case "reset":
		s.reset()
		return response{ID: req.ID, OK: true, Result: map[string]any{"done": true}}
	case "add", "add_big":
		s.batcher.Add(s.event(a))
		return response{ID: req.ID, OK: true, Result: map[string]any{"done": true}}
	case "add_burst":
		s.burst(a)
		return response{ID: req.ID, OK: true, Result: map[string]any{"done": true}}
	case "flush_item":
		s.batcher.FlushItem(a.Session, a.Turn, a.Item)
		return response{ID: req.ID, OK: true, Result: map[string]any{"done": true}}
	case "flush_turn":
		s.batcher.FlushTurn(a.Session, a.Turn)
		return response{ID: req.ID, OK: true, Result: map[string]any{"done": true}}
	case "flush_session":
		s.batcher.FlushSession(a.Session)
		return response{ID: req.ID, OK: true, Result: map[string]any{"done": true}}
	case "discard":
		s.batcher.DiscardItem(a.Session, a.Turn, a.Item)
		return response{ID: req.ID, OK: true, Result: map[string]any{"done": true}}
	case "emit_ordered":
		s.batcher.EmitOrdered(s.event(a))
		return response{ID: req.ID, OK: true, Result: map[string]any{"done": true}}
	case "close":
		s.batcher.Close()
		s.mu.Lock()
		s.closed = true
		s.closeReturned = true
		s.mu.Unlock()
		return response{ID: req.ID, OK: true, Result: map[string]any{"done": true}}
	case "snapshot":
		return response{ID: req.ID, OK: true, Result: s.snapshot()}
	default:
		return response{ID: req.ID, OK: false, Error: "unknown op " + req.Op}
	}
}

// burst adds distinct keys from several goroutines at once, so the race
// detector and the no-loss invariant exercise Add's locking.
func (s *batcherServer) burst(a batcherAction) {
	n := a.Count
	if n <= 0 {
		n = 4
	}
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			s.batcher.Add(agentproto.SessionEvent{
				SessionID:    fmt.Sprintf("%s-%d", a.Session, i),
				TurnID:       a.Turn,
				ItemID:       fmt.Sprintf("%s-%d", a.Item, i),
				Type:         a.Type,
				SummaryIndex: a.Summary,
				Delta:        fmt.Sprintf("%s-%d", a.Delta, i),
			})
		}(i)
	}
	wg.Wait()
}

// ---------------------------------------------------------------- screen

type screenAction struct {
	Op   string `json:"op"`
	Text string `json:"text"`
}

type screenSnap struct {
	Text       string `json:"text"`
	FreshText  string `json:"freshText"`
	Lines      int    `json:"lines"`
	MaxWidth   int    `json:"maxWidth"`
	TotalRunes int    `json:"totalRunes"`
	InputBytes int    `json:"inputBytes"`
}

type screenServer struct {
	st    agentproto.TerminalOutputScreenState
	input string
}

func newScreenServer() *screenServer { return &screenServer{} }

func screenStats(text string) (lines, maxWidth, total int) {
	if text == "" {
		return 0, 0, 0
	}
	lines = 1
	width := 0
	for _, r := range text {
		if r == '\n' {
			lines++
			width = 0
			continue
		}
		total++
		width++
		if width > maxWidth {
			maxWidth = width
		}
	}
	return lines, maxWidth, total
}

func (s *screenServer) snap() screenSnap {
	text := s.st.String()
	var fresh agentproto.TerminalOutputScreenState
	fresh.Write(s.input)
	freshText := fresh.String()
	lines, width, total := screenStats(text)
	return screenSnap{
		Text:       text,
		FreshText:  freshText,
		Lines:      lines,
		MaxWidth:   width,
		TotalRunes: total,
		InputBytes: len(s.input),
	}
}

func (s *screenServer) handle(req request) response {
	var a screenAction
	if len(req.Action) > 0 {
		if err := json.Unmarshal(req.Action, &a); err != nil {
			return response{ID: req.ID, OK: false, Error: "bad action: " + err.Error()}
		}
	}
	switch req.Op {
	case "reset":
		s.st = agentproto.TerminalOutputScreenState{}
		s.input = ""
	case "write":
		s.st.Write(a.Text)
		s.input += a.Text
	case "snapshot":
	default:
		return response{ID: req.ID, OK: false, Error: "unknown op " + req.Op}
	}
	return response{ID: req.ID, OK: true, Result: s.snap()}
}

type binopAction struct {
	Op            string `json:"op"`
	OpID          string `json:"opID"`
	Phase         string `json:"phase"`
	Target        string `json:"target"`
	Total         int64  `json:"total"`
	Downloaded    int64  `json:"downloaded"`
	FinalBytes    int64  `json:"finalBytes"`
	Variant       string `json:"variant"`
	Kind          string `json:"kind"`
	Detail        string `json:"detail"`
	TimeoutDetail string `json:"timeoutDetail"`
	CancelDetail  string `json:"cancelDetail"`
}

type trackerSnap struct {
	Phase          string `json:"phase"`
	EffectivePhase string `json:"effectivePhase"`
	OperationID    string `json:"operationID"`
	TargetVersion  string `json:"targetVersion"`
	Downloaded     int64  `json:"downloaded"`
	TotalBytes     int64  `json:"totalBytes"`
	ProgressLine   string `json:"progressLine"`
	ErrorKind      string `json:"errorKind"`
	ErrorDetail    string `json:"errorDetail"`
	HasCancel      bool   `json:"hasCancel"`
	IsActive       bool   `json:"isActive"`
}

type binopServer struct {
	tracker  agentsvc.BinaryOpTracker
	cancels  map[string]context.CancelFunc
	lastOpID string
}

func newBinopServer() *binopServer {
	return &binopServer{cancels: map[string]context.CancelFunc{}}
}

func (s *binopServer) snap() trackerSnap {
	opID := s.tracker.OperationID
	if opID != "" {
		opID = "op"
	}
	return trackerSnap{
		Phase:          s.tracker.Phase,
		EffectivePhase: s.tracker.EffectivePhase(),
		OperationID:    opID,
		TargetVersion:  s.tracker.TargetVersion,
		Downloaded:     s.tracker.Downloaded,
		TotalBytes:     s.tracker.TotalBytes,
		ProgressLine:   s.tracker.ProgressLine,
		ErrorKind:      s.tracker.ErrorKind,
		ErrorDetail:    s.tracker.ErrorDetail,
		HasCancel:      s.tracker.OpCancel != nil,
		IsActive:       s.tracker.IsActive(),
	}
}

func (s *binopServer) errSpec(a binopAction) agentsvc.BinaryOpErrSpec {
	spec := agentsvc.BinaryOpErrSpec{
		ErrKind:       a.Kind,
		ErrDetail:     a.Detail,
		TimeoutDetail: a.TimeoutDetail,
		CancelDetail:  a.CancelDetail,
	}
	switch a.Variant {
	case "plain":
		spec.Err = errors.New(a.Detail)
	case "cancel_ctx":
		spec.CtxErr = context.Canceled
		spec.Err = context.Canceled
	case "deadline_no_detail":
		spec.CtxErr = context.DeadlineExceeded
		spec.Err = context.DeadlineExceeded
	case "deadline_with_detail":
		spec.CtxErr = context.DeadlineExceeded
		spec.Err = context.DeadlineExceeded
	case "err_canceled":
		spec.Err = context.Canceled
	}
	return spec
}

// resolve maps the test's stable label "op" back to the real id Begin
// generated, so snapshots and replays stay deterministic while actions still
// behave like a worker holding the id it was given.
func (s *binopServer) resolve(id string) string {
	if id == "op" {
		return s.lastOpID
	}
	return id
}

func (s *binopServer) handle(req request) response {
	var a binopAction
	if len(req.Action) > 0 {
		if err := json.Unmarshal(req.Action, &a); err != nil {
			return response{ID: req.ID, OK: false, Error: "bad action: " + err.Error()}
		}
	}
	result := map[string]any{}
	switch req.Op {
	case "reset":
		s.tracker = agentsvc.BinaryOpTracker{}
		s.cancels = map[string]context.CancelFunc{}
		s.lastOpID = ""
		return response{ID: req.ID, OK: true, Result: result}
	case "begin":
		_, cancel := context.WithCancel(context.Background())
		opID := s.tracker.Begin(a.Phase, a.Target, a.Detail, a.Total, cancel)
		s.cancels[opID] = cancel
		s.lastOpID = opID
		result["opID"] = "op"
	case "begin_sync":
		s.tracker.BeginSync(a.Phase, a.Detail)
	case "update_phase":
		result["ok"] = s.tracker.UpdatePhase(s.resolve(a.OpID), a.Phase, a.Detail)
	case "update_total":
		s.tracker.UpdateTotalBytes(s.resolve(a.OpID), a.Total)
	case "update_progress":
		result["ok"] = s.tracker.UpdateDownloadProgress(s.resolve(a.OpID), a.Downloaded, a.Total)
	case "finish_success":
		result["ok"] = s.tracker.FinishSuccess(s.resolve(a.OpID), a.FinalBytes)
	case "finish_err":
		result["ok"] = s.tracker.FinishErr(s.resolve(a.OpID), s.errSpec(a))
	case "mark_adopted":
		s.tracker.MarkAdoptedSucceeded()
	case "complete_check":
		s.tracker.CompleteCheck()
	case "fail":
		s.tracker.Fail(a.Kind, a.Detail)
	case "clear_cancel":
		s.tracker.ClearCancelIfCurrent(s.resolve(a.OpID))
	case "take_cancel":
		cancel := s.tracker.TakeCancel()
		result["returned"] = cancel != nil
		if cancel != nil {
			cancel()
		}
	case "cancel":
		cancel, opErr := s.tracker.Cancel(s.resolve(a.OpID), a.CancelDetail)
		result["returned"] = cancel != nil
		if cancel != nil {
			if stored := s.cancels[s.tracker.OperationID]; stored != nil {
				delete(s.cancels, s.tracker.OperationID)
			}
			cancel()
		}
		result["error"] = nil
		if opErr != nil {
			result["error"] = map[string]any{"kind": opErr.Kind, "detail": opErr.Detail}
		}
	case "reset_idle":
		s.tracker.ResetIdle()
	case "reset_failed_to_idle":
		s.tracker.ResetFailedToIdle()
	case "sleep":
		time.Sleep(time.Duration(a.Total) * time.Millisecond)
	case "snapshot":
	default:
		return response{ID: req.ID, OK: false, Error: "unknown op " + req.Op}
	}
	result["snapshot"] = s.snap()
	return response{ID: req.ID, OK: true, Result: result}
}
