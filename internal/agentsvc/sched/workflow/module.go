//go:build !ios && !android

// Package workflow is the engine of Workflows (docs/specs/workflows.md 6): it
// does what the rules of package flow ask for. It starts the sessions of
// nodes and wakes them, runs the commands Kong judges by, looks at facts and
// times, and stops what a move back calls off. It decides nothing itself
// and calls no model.
package workflow

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/flow"
)

// ModuleID is the engine's ID as a scheduler module.
const ModuleID = "workflow"

var (
	_ agentsvc.SchedulerModule = (*Module)(nil)
	_ agentsvc.IdleObserver    = (*Module)(nil)
)

// Options sets up the engine. Flows is needed; what else is left out is not
// there: without Chats no node gets a session, without Shell no command
// runs, without Rules no rule is worked out and no script runs, and the run
// says so at the node that needs it.
type Options struct {
	Flows   *flow.Module
	Now     func() time.Time
	Chats   Chats
	Shell   Shell
	Folders Folders
	World   World
	Rules   Rules
	Desk    Desk
	Hives   Hives
	// Link reaches the user's other computers; without it every session of a
	// node is on this one.
	Link Link
	// Web sends what a script fetches.
	Web http.RoundTripper
}

// Module moves the runs kept on this computer.
type Module struct {
	host    agentsvc.SchedulerHost
	flows   *flow.Module
	now     func() time.Time
	chats   Chats
	shell   Shell
	folders Folders
	world   World
	rules   Rules
	desk    Desk
	hives   Hives
	link    Link
	web     http.RoundTripper

	// starting holds while a run is given its folder and made, so that a
	// start that comes twice makes one folder.
	starting sync.Mutex

	mu      sync.Mutex
	started bool
	runs    map[string]*run
	seats   map[string]seat   // session -> the run it does a node of
	led     map[string]string // hive -> the run it does a node of
	// spends are the visits the turns under way count for, by session.
	spends map[string]spender
	// awaySince is since when Kong has seen a computer out of reach, and gone
	// are the sessions on others that do not exist any more.
	awaySince map[string]time.Time
	gone      map[string]bool
	// dropped counts how often a run elsewhere stopped a session here.
	dropped map[string]int
	inUse   folderUse
	// ctx ends when Kong stops; commands and timers live as long.
	ctx context.Context
}

// run is what the engine keeps in memory about one run.
type run struct {
	// looking says somebody looks at the run now; again, that something
	// changed meanwhile and it has to be looked at once more.
	looking, again bool
	// jobs are the commands and scripts that run, by visit and condition.
	jobs map[string]*job
	// woken marks sessions a wake is on its way to; inTurn, sessions whose
	// turn has started and not ended; briefed, the visits a session was
	// told in full; asked, sessions a script woke whose turn Kong has not
	// looked at yet; unsure, sessions on other computers that may be in a
	// turn from before this Kong started.
	woken, inTurn map[string]bool
	briefed       map[string]bool
	asked         map[string]bool
	unsure        map[string]bool
	timer         *time.Timer
	due           time.Time
	// news is closed the next time the run is changed or looked at: what a
	// script waits for looks again then.
	news chan struct{}
}

// New returns the engine for host.
func New(host agentsvc.SchedulerHost, opts Options) (*Module, error) {
	if opts.Flows == nil {
		return nil, errors.New("workflow: the runs are not open")
	}
	m := &Module{
		host: host, flows: opts.Flows, now: opts.Now, chats: opts.Chats, shell: opts.Shell, folders: opts.Folders,
		world: opts.World, rules: opts.Rules, desk: opts.Desk, hives: opts.Hives, link: opts.Link, web: opts.Web,
		runs: map[string]*run{}, seats: map[string]seat{}, led: map[string]string{}, spends: map[string]spender{},
		awaySince: map[string]time.Time{}, gone: map[string]bool{}, dropped: map[string]int{},
		inUse: folderUse{commands: map[string]int{}, locks: map[string]*sync.Mutex{}}, ctx: context.Background(),
	}
	if m.now == nil {
		m.now = time.Now
	}
	return m, nil
}

// SetRules gives the engine what works out rules and scripts.
func (m *Module) SetRules(r Rules) {
	m.mu.Lock()
	m.rules = r
	m.mu.Unlock()
}

// ID returns "workflow".
func (m *Module) ID() string { return ModuleID }

// Order returns agentsvc.OrderWorkflow.
func (m *Module) Order() int { return agentsvc.OrderWorkflow }

// Start takes up every run that is not over, so runs go on after a restart
// (docs/specs/workflows.md 8.3).
func (m *Module) Start(ctx context.Context) {
	unfinished := m.flows.Unfinished()
	m.mu.Lock()
	m.ctx = ctx
	for _, sum := range unfinished {
		st, err := m.flows.State(sum.ID)
		if err != nil {
			continue
		}
		r := m.runLocked(sum.ID)
		take := func(ref *agentproto.SessionRef, live bool) {
			if ref == nil {
				return
			}
			m.seats[ref.SessionID] = seat{sum.ID, ref.Device}
			if live && ref.Device != "" {
				r.unsure[ref.SessionID] = true
			}
		}
		for _, v := range st.Visits() {
			live := v.LeftMs == 0 && !v.Off
			take(v.Session, live)
			if v.Hive != "" && v.LeftMs == 0 {
				m.led[v.Hive] = sum.ID
			}
			for _, step := range v.Steps {
				take(step.Session, live)
			}
		}
	}
	m.started = true // from now on sessions elsewhere are heard
	m.mu.Unlock()
	for _, sum := range unfinished {
		m.Look(ctx, sum.ID)
	}
}

func (m *Module) runOf(id string) *run {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.runLocked(id)
}

func (m *Module) runLocked(id string) *run {
	r := m.runs[id]
	if r == nil {
		r = &run{jobs: map[string]*job{}, woken: map[string]bool{}, inTurn: map[string]bool{}, briefed: map[string]bool{}, asked: map[string]bool{}, unsure: map[string]bool{}}
		m.runs[id] = r
	}
	return r
}

// SeatOf is the run a session does a node of, and the node it does now.
func (m *Module) SeatOf(sessionID string) (flowID, node string, ok bool) {
	m.mu.Lock()
	at, ok := m.seats[sessionID]
	m.mu.Unlock()
	if !ok {
		return "", "", false
	}
	flowID = at.flow
	st, err := m.flows.State(flowID)
	if err != nil {
		return "", "", false
	}
	if v, found := seatVisit(st, sessionID); found {
		node = v.Node
	} else if v, _, found := seatStep(st, sessionID); found {
		node = v.Node
	}
	return flowID, node, true
}

// seatVisit is the visit under way that a session does the work of.
func seatVisit(st *flow.State, sessionID string) (agentproto.FlowVisit, bool) {
	for _, v := range st.Active() {
		if sameChat(v.Session, sessionID) {
			return v, true
		}
	}
	return agentproto.FlowVisit{}, false
}

// BeforeTurnStart gives the turn of a node's session what the node is given
// (docs/specs/workflows.md 5). Put together when the turn starts, it is
// never stale.
func (m *Module) BeforeTurnStart(ctx context.Context, s *agentproto.Session, plan *agentsvc.TurnPlan) error {
	if s == nil {
		return nil
	}
	if home := runElsewhere(s); home != "" {
		return m.joinTurn(ctx, home, s, plan)
	}
	if text := m.turnStarts(ctx, s); text != "" {
		plan.UserTurnContext = append(plan.UserTurnContext, text)
	}
	return nil
}

// turnStarts notes that a session of a run begins a turn, and returns what the
// run has to say to it, "" for nothing.
func (m *Module) turnStarts(ctx context.Context, s *agentproto.Session) string {
	m.turnBegins(s)
	m.mu.Lock()
	at, ok := m.seats[s.ID]
	var r *run
	if ok {
		r = m.runLocked(at.flow)
		r.woken[s.ID] = false
		r.inTurn[s.ID] = true
		delete(r.unsure, s.ID)
	}
	m.mu.Unlock()
	if !ok {
		return ""
	}
	st, err := m.flows.State(at.flow)
	if err != nil {
		return ""
	}
	return m.turnBrief(ctx, st, r, s.ID)
}

func (m *Module) turnBrief(ctx context.Context, st *flow.State, r *run, sessionID string) string {
	v, ok := seatVisit(st, sessionID)
	if !ok {
		// A session a script started: it is given what the script asks of it.
		if sv, step, found := seatStep(st, sessionID); found {
			return stepBrief(st, sv, step, m.firstBrief(r, fmt.Sprintf("%s/%d/%s", sv.ID, step.N, sessionID)))
		}
		return ""
	}
	if v.Work != agentproto.FlowWorkStarted {
		return ""
	}
	if _, leads := m.hiveOf(v); leads {
		// The hive tells its lead the goal and the work.
		return hiveBrief(st, v)
	}
	text := brief(st, v, m.firstBrief(r, v.ID+"/"+sessionID), m.notes(st, v))
	if v.Wait != nil {
		// It goes on: the user wrote to it, its limit was reset, or its
		// computer came back.
		_, _, _ = m.write(ctx, st.ID(), "", kong, func(*flow.State) ([]agentproto.FlowRecord, error) {
			return []agentproto.FlowRecord{workRec(agentproto.FlowWork{Visit: v.ID, State: agentproto.FlowWorkStarted, Session: v.Session, Nudges: v.Nudges, Head: v.Head})}, nil
		})
	}
	return text
}

// firstBrief reports whether a session is told of its work for the first time,
// and notes that it was.
func (m *Module) firstBrief(r *run, key string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	first := !r.briefed[key]
	r.briefed[key] = true
	return first
}

// OnApprovalRequest lets every request through: a run approves nothing for
// the user.
func (m *Module) OnApprovalRequest(context.Context, *agentproto.Session, agentsvc.ApprovalRequest) (agentsvc.ApprovalDecision, error) {
	return agentsvc.ApprovalDecision{Action: agentsvc.ApprovalPassThrough}, nil
}

// OnStepObserved watches nothing of a turn.
func (m *Module) OnStepObserved(context.Context, *agentproto.Session, agentsvc.StepEvent) error {
	return nil
}

// OnTurnSettled lets the turn rest; the engine goes on once it does.
func (m *Module) OnTurnSettled(context.Context, *agentproto.Session, agentsvc.TurnOutcome) (agentsvc.SettledAction, error) {
	return agentsvc.SettledAction{Kind: agentsvc.SettledLetRest}, nil
}

// OnSessionIdle goes on with a run when the turn of one of its sessions has
// ended (docs/specs/workflows.md 6.1).
func (m *Module) OnSessionIdle(ctx context.Context, s *agentproto.Session, outcome agentsvc.TurnOutcome) error {
	if s == nil {
		return nil
	}
	if home := runElsewhere(s); home != "" {
		m.reportTurn(home, s, outcome)
		return nil
	}
	// What the run does next outlives the call that brought the news.
	m.turnOver(context.WithoutCancel(ctx), s, outcome)
	return nil
}

// turnOver goes on with a run once the turn of one of its sessions has ended,
// or none could start.
func (m *Module) turnOver(ctx context.Context, s *agentproto.Session, outcome agentsvc.TurnOutcome) {
	m.turnSpent(ctx, s, outcome)
	m.mu.Lock()
	at, ok := m.seats[s.ID]
	m.mu.Unlock()
	var st *flow.State
	if ok {
		// How the run stood while the turn still ran. Once it does not, others
		// take what the session did in, and may give its node back to it.
		st, _ = m.flows.State(at.flow)
	}
	m.mu.Lock()
	if ok {
		r := m.runLocked(at.flow)
		r.inTurn[s.ID], r.woken[s.ID] = false, false
		delete(r.unsure, s.ID)
	}
	m.mu.Unlock()
	if !ok {
		return
	}
	if st != nil {
		m.rested(ctx, st, s.ID, outcome)
	}
	// A script that waits for the session wakes it again only now that its
	// turn was looked at.
	m.mu.Lock()
	delete(m.runLocked(at.flow).asked, s.ID)
	m.mu.Unlock()
	m.Look(ctx, at.flow)
}

// kong is the engine as the author of a record.
var kong = agentproto.IssueAuthor{Kind: agentproto.IssueByKong}

func workRec(w agentproto.FlowWork) agentproto.FlowRecord {
	return agentproto.FlowRecord{Kind: agentproto.FlowRecordWork, Work: &w}
}

func waitRec(visit, what, text string, untilMs int64) agentproto.FlowRecord {
	return agentproto.FlowRecord{Kind: agentproto.FlowRecordWait, Wait: &agentproto.FlowWait{Visit: visit, For: what, Text: text, UntilMs: untilMs}}
}

func factRec(f agentproto.FlowFact) agentproto.FlowRecord {
	return agentproto.FlowRecord{Kind: agentproto.FlowRecordFact, Fact: &f}
}
