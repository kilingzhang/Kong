//go:build !ios && !android

package agentsvc

import (
	"context"
	"sync"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
)

// The Workflows and their runs whose home is this computer
// (docs/specs/workflows.md). The rules and the records are in package flow;
// the engine that moves the runs is a scheduler module, installed here once
// the scheduling runtime is up.

// FlowEngine moves the runs of this computer.
type FlowEngine interface {
	// Begin starts a run.
	Begin(ctx context.Context, by agentproto.IssueAuthor, said *agentproto.IssueQuote, in agentproto.FlowBegin) (agentproto.Flow, error)
	// Act does one thing to a run by hand.
	Act(ctx context.Context, by agentproto.IssueAuthor, said *agentproto.IssueQuote, in agentproto.FlowAct) (agentproto.Flow, error)
	// Say takes what the session of a node says about its node, and
	// returns what the session is told.
	Say(ctx context.Context, by agentproto.IssueAuthor, sessionID string, in agentproto.FlowSay) (string, error)
	// SeatOf is the run a session does a node of, and the node it does now.
	SeatOf(sessionID string) (flowID, node string, ok bool)
	// Sharing lists the runs that work in the same folder as a run, when
	// that folder is not its own.
	Sharing(id string) []agentproto.FlowSummary
	// Remove removes a run that is over, with what Kong kept for it.
	Remove(ctx context.Context, id string) error
	// Try says what a rule or a script would do, and changes no run.
	Try(ctx context.Context, in agentproto.FlowTry) (agentproto.FlowTried, error)
	// CheckScript says what is wrong with the code of a script, without
	// running it, and CheckRule with the code of a rule.
	CheckScript(code string, fields bool) error
	CheckRule(code string) error
	// RuleGives is what a rule gives for what it is handed.
	RuleGives(ctx context.Context, code string, knows map[string]any) (any, error)
	// Sensed takes what happened for a condition of a run that waits for it,
	// or why Kong cannot tell now.
	Sensed(ctx context.Context, l flow.Listen, got agentproto.FlowSensed)
	// Call takes a request that came to the address of a run, and returns the
	// HTTP status to answer with. found is false when there is no such run.
	Call(ctx context.Context, id, key, text string) (status int, found bool)

	// NodeTurn is a run's part of a turn that a chat on the computer from
	// begins, TakeReport hears what a turn of such a chat came to, and
	// ChatGone, that the chat is archived or deleted.
	NodeTurn(ctx context.Context, from string, sess *agentproto.Session) (*agentproto.FlowTurn, error)
	TakeReport(ctx context.Context, from string, report agentproto.FlowReport) error
	ChatGone(ctx context.Context, from, sessionID string)
	// TakeNews does what a run on the computer from has for a chat here, and
	// ReportRestart tells such runs that this computer started.
	TakeNews(ctx context.Context, from string, news agentproto.FlowNews) error
	ReportRestart(chats []agentproto.Session)
}

type flowDesk struct {
	mod *flow.Module

	mu        sync.Mutex
	onChanged func(agentproto.FlowSummary, []agentproto.FlowRecord)
	onShelf   func()
	engine    FlowEngine
	// told is what the chat of each run was told last (flow_news.go), and
	// wakeChat wakes such a chat; nil wakes it as the scheduler does.
	told map[string]string
	// listed is what the list of chats shows of each run of a chat here.
	listed   map[string]string
	wakeChat func(ctx context.Context, sessionID, prompt string) error
	// said are the messages of scripts that were passed on to a chat, by
	// their change (flow_script.go).
	said map[string]bool
	// stood is how the runs here stood that belong to a chat or a Bot on
	// another computer, as that one was told last, and followed what this one
	// was told of runs on others, by their IDs (flow_follow.go).
	stood    map[string]string
	followed map[string]agentproto.FlowStands
	doing    nodeWords
	// filing is held while findings become tasks, so that one becomes one task.
	filing sync.Mutex
	// notices are what the user was told of runs that no chat follows.
	notices map[string]*flowNotice
}

// openFlows reads the Workflows and runs of this computer.
func (s *Service) openFlows() error {
	if s.db == nil {
		return nil
	}
	mod, err := flow.New(flow.Options{
		DB: s.db, Device: s.thisComputer, Now: s.currentTime,
		OnChanged: func(sum agentproto.FlowSummary, records []agentproto.FlowRecord) {
			s.flowChanged(sum, records)
			s.flowHasNews(sum, records)
			s.botFlowMoved(sum)
			s.flowStartsListening(records)
			s.flowEnds(records)
			s.sched.flows.mu.Lock()
			tell := s.sched.flows.onChanged
			s.sched.flows.mu.Unlock()
			if tell != nil {
				tell(sum, records)
			}
		},
		OnTemplates: func() {
			s.sched.flows.mu.Lock()
			tell := s.sched.flows.onShelf
			s.sched.flows.mu.Unlock()
			if tell != nil {
				tell()
			}
		},
		ProjectName: func(id string) string {
			p, _ := s.store.FindProject(id)
			return p.Name
		},
		Address: s.FlowAddress,
	})
	if err != nil {
		return err
	}
	s.sched.flows.mod = mod
	return s.readFollowedFlows()
}

// SetFlowListener installs what hears every run here that changed, with the
// records that changed it, and what hears that the Workflows or the user's
// own kinds of nodes changed. Neither may block or call back.
func (s *Service) SetFlowListener(changed func(agentproto.FlowSummary, []agentproto.FlowRecord), shelf func()) {
	s.sched.flows.mu.Lock()
	s.sched.flows.onChanged, s.sched.flows.onShelf = changed, shelf
	s.sched.flows.mu.Unlock()
}

// Flows are the Workflows and runs whose home is this computer, or nil
// without a database.
func (s *Service) Flows() *flow.Module { return s.sched.flows.mod }

// SetFlowEngine installs the engine that moves the runs here.
func (s *Service) SetFlowEngine(e FlowEngine) {
	s.sched.flows.mu.Lock()
	s.sched.flows.engine = e
	s.sched.flows.mu.Unlock()
	s.wakeBotEngine() // runs may wait for what happens
}

// FlowEngine is the engine that moves the runs here, or nil before the
// scheduling runtime is up.
func (s *Service) FlowEngine() FlowEngine {
	s.sched.flows.mu.Lock()
	defer s.sched.flows.mu.Unlock()
	return s.sched.flows.engine
}
