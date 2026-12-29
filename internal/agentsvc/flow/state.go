//go:build !ios && !android

// Package flow holds the rules of Workflows (docs/specs/workflows.md): plain
// functions from records to state, from state to what comes next, and the
// moves somebody makes by hand. Nothing here knows the time, the network, or
// what kind of work a flow does, and nothing here calls a model.
package flow

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"kong/internal/agentproto"
)

var (
	// ErrRefused says a record or a move is against the rules.
	ErrRefused = errors.New("refused")
	// ErrNoFlow says there is no such flow.
	ErrNoFlow = errors.New("no such workflow run")
)

func refuse(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrRefused, fmt.Sprintf(format, args...))
}

// State is a flow worked out from its records.
type State struct {
	id      string
	start   agentproto.FlowStart
	drawing agentproto.FlowDrawing
	graph   *agentproto.FlowGraph

	visits []*visit
	byID   map[string]*visit
	visitN int

	phase     string // FlowRunning, FlowPaused, FlowOver
	pausedWhy string
	end       *agentproto.FlowEnd
	// stuck is the visit after which the flow stopped for the user: it
	// made no progress, or had nowhere to go back to.
	stuck string

	lastSeq, startedMs, updatedMs, endedMs int64
	changes                                []agentproto.FlowChange
	made                                   map[string]bool // change IDs

	// covered are nodes that reach others whose next visit the user said
	// yes to with an earlier answer.
	covered map[string]bool
	// signs are what stood open after each round so far; idle counts the
	// rounds in a row that brought nothing new.
	signs map[string]bool
	idle  int
	// backs are the moves back, for what has to be judged again.
	backs   []backMove
	wireUse map[string]int
	remarks []agentproto.FlowFinding
	// trusted are the commands and scripts Kong may run by itself, and the
	// looks it may take at what is the user's own: those the run was started
	// with, those the user put in, and those that stood in the drawing when
	// the user said yes to something (10). A condition is known by
	// conditionKey, a script by ScriptKey.
	trusted map[string]bool

	// fits are the nodes in which the drawing differs from the one the run
	// began as, each with the change that made it so; fitSigns tell when a
	// later change made a difference another one.
	fits     []agentproto.FlowFit
	fitSigns map[string]string
	// held are the nodes the user put into this run themselves: added,
	// switched on, or brought back. An agent leaves none of them out
	// without the user's words (4.3).
	held map[string]bool
	// calls are the requests that came to the run's address.
	calls []agentproto.FlowCall
	// use is what all turns used, and limit at how many tokens the user
	// wants to be asked.
	use   agentproto.ModelUse
	limit int64
	// filed are the findings that are tasks of their own now, and taskSeq the
	// record that said which task the run counts for.
	filed   []agentproto.FlowFiled
	taskSeq int64
}

type backMove struct {
	seq    int64
	target string
	over   bool
	// by is the visit whose judgement sent the flow back.
	by string
}

// entry is how a visit was entered: gone back to, from what is there or
// starting over, with a fresh session, by the user's hand and in their words.
type entry struct {
	back  bool
	how   string
	fresh bool
	hand  bool
	say   string
}

// visit is one pass through a node.
type visit struct {
	id, node   string
	round      int
	from, wire string
	entry
	given []agentproto.FlowFinding

	enterSeq, leftSeq int64
	enteredMs, leftMs int64

	// needed is what the node's "needed when" gave, once it is known.
	needed *bool
	// first says the user allowed a node that reaches others to begin.
	first    bool
	work     string
	nudges   int
	head     int
	session  *agentproto.SessionRef
	agent    string
	flows    []string
	hive     string
	text     string
	results  map[string]string
	shown    *agentproto.FlowShown
	workExit string
	facts    map[int]agentproto.FlowFact
	scripted
	verdict *agentproto.FlowVerdict
	answer  *agentproto.FlowAnswer
	wait    *agentproto.FlowWait

	left     bool
	exit     string
	findings []agentproto.FlowFinding
	off      bool
	passed   bool
	passedBy *agentproto.IssueAuthor
	skipped  bool
	why      string
	try      string
	with     []string
	into     string

	before, after, kept string
	copy                *agentproto.FlowCopy
	cost
}

// scripted is what the script of a visit came to. steps are its calls, by
// their number; heard counts those the script heard back from. input is what
// the script is handed, and log what it printed.
type scripted struct {
	steps      []agentproto.FlowStep
	heard      int
	input, log string
}

func (v *visit) active() bool { return !v.left }

// counts reports whether the visit is a pass through its node that shows:
// not one that was called off, and not a way a Join took in with another.
func (v *visit) counts() bool { return !v.off && v.into == "" }

// NewState returns a flow without records.
func NewState(id string) *State {
	return &State{id: id, byID: map[string]*visit{}, made: map[string]bool{}, covered: map[string]bool{}, signs: map[string]bool{}, wireUse: map[string]int{}, trusted: map[string]bool{}}
}

// Replay works a flow out from its records.
func Replay(id string, records []agentproto.FlowRecord) (*State, error) {
	s := NewState(id)
	for _, rec := range records {
		if err := s.Apply(rec); err != nil {
			return nil, fmt.Errorf("workflow run %s: record %d: %w", id, rec.Seq, err)
		}
	}
	return s, nil
}

// Clone returns a copy that shares nothing that changes with s.
func (s *State) Clone() *State {
	c := *s
	c.drawing = s.drawing.Clone()
	c.graph = c.drawing.Graph()
	c.visits = make([]*visit, len(s.visits))
	c.byID = make(map[string]*visit, len(s.visits))
	for i, v := range s.visits {
		cp := *v
		cp.given = slices.Clone(v.given)
		cp.findings = slices.Clone(v.findings)
		cp.flows = slices.Clone(v.flows)
		cp.steps = slices.Clone(v.steps)
		cp.with = slices.Clone(v.with)
		cp.facts = cloneMap(v.facts)
		cp.results = cloneMap(v.results)
		c.visits[i] = &cp
		c.byID[cp.id] = &cp
	}
	c.changes = slices.Clone(s.changes)
	c.made = cloneMap(s.made)
	c.covered = cloneMap(s.covered)
	c.signs = cloneMap(s.signs)
	c.wireUse = cloneMap(s.wireUse)
	c.trusted = cloneMap(s.trusted)
	c.fits = slices.Clone(s.fits)
	c.fitSigns = cloneMap(s.fitSigns)
	c.held = cloneMap(s.held)
	c.backs = slices.Clone(s.backs)
	c.remarks = slices.Clone(s.remarks)
	c.calls = slices.Clone(s.calls)
	c.filed = slices.Clone(s.filed)
	if s.end != nil {
		end := *s.end
		c.end = &end
	}
	return &c
}

func cloneMap[K comparable, V any](m map[K]V) map[K]V {
	if m == nil {
		return nil
	}
	out := make(map[K]V, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// ID returns the flow's ID.
func (s *State) ID() string { return s.id }

// LastSeq is the number of the flow's last record.
func (s *State) LastSeq() int64 { return s.lastSeq }

// Has reports whether a change is part of the flow already.
func (s *State) Has(change string) bool { return change != "" && s.made[change] }

// Phase is FlowRunning, FlowPaused, or FlowOver.
func (s *State) Phase() string { return s.phase }

// Start is the flow's first record.
func (s *State) Start() agentproto.FlowStart { return s.start }

// Drawing is the nodes and wires the flow runs now.
func (s *State) Drawing() agentproto.FlowDrawing { return s.drawing }

// Began is the drawing the run began as: its Workflow at that time.
func (s *State) Began() agentproto.FlowDrawing { return s.start.Drawing }

// Fits are the nodes in which the run differs from what it began as.
func (s *State) Fits() []agentproto.FlowFit { return slices.Clone(s.fits) }

// Graph is the drawing with its wires sorted out.
func (s *State) Graph() *agentproto.FlowGraph { return s.graph }

// Apply adds a record. The record has the next sequence number, and fits
// where the flow stands.
func (s *State) Apply(rec agentproto.FlowRecord) error {
	if rec.Seq != s.lastSeq+1 {
		return refuse("record %d follows %d", rec.Seq, s.lastSeq)
	}
	if err := checkBody(rec); err != nil {
		return err
	}
	if rec.Kind != agentproto.FlowRecordStart && s.lastSeq == 0 {
		return refuse("a run begins with its start")
	}
	var err error
	switch rec.Kind {
	case agentproto.FlowRecordStart:
		err = s.applyStart(rec)
	case agentproto.FlowRecordNodes:
		err = s.applyNodes(rec)
	case agentproto.FlowRecordEnter:
		err = s.applyEnter(rec)
	case agentproto.FlowRecordWork:
		err = s.applyWork(*rec.Work)
	case agentproto.FlowRecordFact:
		err = s.applyFact(*rec.Fact)
	case agentproto.FlowRecordStep:
		err = s.applyStep(rec)
	case agentproto.FlowRecordVerdict:
		err = s.onActive(rec.Verdict.Visit, func(v *visit) error {
			verdict := *rec.Verdict
			v.verdict = &verdict
			s.leaveRemarks(v.node, verdict.Findings)
			return nil
		})
	case agentproto.FlowRecordAnswer:
		err = s.applyAnswer(*rec.Answer)
	case agentproto.FlowRecordMove:
		err = s.applyMove(rec)
	case agentproto.FlowRecordOverrule:
		err = s.applyOverrule(rec)
	case agentproto.FlowRecordSnapshot:
		err = s.applySnapshot(*rec.Snapshot)
	case agentproto.FlowRecordCopy:
		err = s.applyCopy(*rec.Copy)
	case agentproto.FlowRecordCall:
		err = s.applyCall(rec)
	case agentproto.FlowRecordSpent:
		err = s.applySpent(*rec.Spent)
	case agentproto.FlowRecordLimit:
		err = s.applyLimit(*rec.Limit)
	case agentproto.FlowRecordTask:
		err = s.applyTask(rec)
	case agentproto.FlowRecordFiled:
		err = s.applyFiled(*rec.Filed)
	case agentproto.FlowRecordWait:
		err = s.onActive(rec.Wait.Visit, func(v *visit) error {
			wait := *rec.Wait
			v.wait = &wait
			return nil
		})
	case agentproto.FlowRecordPause:
		if s.phase != agentproto.FlowRunning {
			return refuse("only a run that runs can be paused")
		}
		s.phase, s.pausedWhy = agentproto.FlowPaused, rec.Pause.Why
	case agentproto.FlowRecordResume:
		if s.phase != agentproto.FlowPaused {
			return refuse("the run is not paused")
		}
		s.phase, s.pausedWhy = agentproto.FlowRunning, ""
		if s.overLimit(agentproto.ModelUse{}) {
			s.limit = 0 // the user was asked and lets it go on
		}
	case agentproto.FlowRecordEnd:
		if s.phase == agentproto.FlowOver {
			return refuse("the run is over already")
		}
		end := *rec.End
		s.phase, s.end, s.endedMs, s.pausedWhy, s.stuck = agentproto.FlowOver, &end, rec.AtMs, "", ""
		for _, v := range s.visits {
			if v.active() {
				s.leave(v, rec)
				v.off = v.node != end.Node || end.How != agentproto.FlowEnded
			}
		}
	}
	if err != nil {
		return err
	}
	switch {
	case rec.Kind == agentproto.FlowRecordStart,
		rec.Kind == agentproto.FlowRecordNodes && rec.By.Kind == agentproto.IssueByPerson,
		// A yes to the question a script put is an answer to that question,
		// not a yes to the drawing.
		rec.Kind == agentproto.FlowRecordAnswer && rec.Answer.Exit == agentproto.FlowExitOK && rec.Answer.Step == 0:
		s.trust(s.drawing)
	}
	s.lastSeq = rec.Seq
	s.updatedMs = max(s.updatedMs, rec.AtMs)
	if rec.Change != "" {
		s.made[rec.Change] = true
	}
	return nil
}

// trust lets Kong run the commands and the scripts of a drawing by itself.
func (s *State) trust(d agentproto.FlowDrawing) {
	for _, n := range d.Nodes {
		for _, c := range n.Conditions() {
			if key := conditionKey(c); key != "" {
				s.trusted[key] = true
			}
		}
		if key := ScriptKey(n); key != "" {
			s.trusted[key] = true
		}
		if n.Body != nil {
			s.trust(*n.Body)
		}
	}
}

// conditionKey names what of a condition the user's yes covers: a command
// Kong runs, or a look with their sign-ins or into one of their apps. It is
// "" for a condition that needs no yes.
func conditionKey(c agentproto.FlowCondition) string {
	switch {
	case c.Command != "":
		return c.Command
	case c.UsesUser():
		raw, _ := json.Marshal(c.Sense)
		return "sense\x00" + string(raw)
	}
	return ""
}

// Trusted reports whether Kong may run a command by itself: it came with
// the run, from the user, or stood in the drawing when the user said yes. In a
// run with full access its agents run any command as it is, so Kong does too.
func (s *State) Trusted(command string) bool { return s.trusted[command] || s.fullAccess() }

// ScriptTrusted reports whether Kong may run the script of a node by itself:
// it needs no yes, it stood in the drawing when the user said yes, or the run
// has full access.
func (s *State) ScriptTrusted(n agentproto.FlowNode) bool {
	key := ScriptKey(n)
	return key == "" || s.trusted[key] || s.fullAccess()
}

// fullAccess reports whether the sessions of the run may do on their computer
// what they want. What is the user's own, their sign-ins and their apps, is
// not part of that.
func (s *State) fullAccess() bool {
	return agentproto.NormalizeRuntimeMode(s.start.Mode) == agentproto.RuntimeModeFullAccess
}

// conditionTrusted reports whether Kong may judge a condition by itself.
func (s *State) conditionTrusted(c agentproto.FlowCondition) bool {
	key := conditionKey(c)
	return key == "" || s.trusted[key] || c.Command != "" && s.fullAccess()
}

// ScriptKey names the script of a node as the user's yes covers it: the code
// with what it may use, and for a node of the user's own kind its fields too.
// It is "" for a node whose script needs no yes: one that may use nothing,
// which can only compute, wait, and ask. A node of the user's own kind always
// has one: what it does depends on its fields.
func ScriptKey(n agentproto.FlowNode) string {
	if n.Kind != agentproto.FlowNodeScript {
		return ""
	}
	code := ""
	if n.Script != nil {
		grants, _ := json.Marshal(n.Script.Grants)
		code = Digest(n.Script.Code + "\x00" + string(grants))
	}
	if n.Own != "" {
		fields, _ := json.Marshal(n.Fields)
		return "own\x00" + n.Own + "\x00" + string(fields) + "\x00" + code
	}
	if n.Script == nil || !n.Script.Grants.Any() {
		return ""
	}
	return "script\x00" + code
}

// applyStep begins a call of a visit's script, adds to it, or ends it.
func (s *State) applyStep(rec agentproto.FlowRecord) error {
	step := *rec.Step
	return s.onActive(step.Visit, func(v *visit) error {
		if step.N < 1 || step.N > len(v.steps)+1 {
			return refuse("step %d does not follow the %d steps there are", step.N, len(v.steps))
		}
		if step.N == len(v.steps)+1 {
			if step.Call == "" {
				return refuse("a step names its call")
			}
			step.AtMs, step.Done, step.EndedMs, step.Cut = rec.AtMs, 0, 0, false
			v.steps = append(v.steps, step)
		}
		cur := &v.steps[step.N-1]
		if cur.Done > 0 {
			return refuse("step %d has its answer", step.N)
		}
		if step.Session != nil {
			session := *step.Session
			cur.Session = &session
		}
		if step.Got != "" {
			cur.Got = step.Got
		}
		cur.Nudges = step.Nudges
		if step.Ended {
			v.heard++
			cur.Ended, cur.Result, cur.Err, cur.Done, cur.EndedMs = true, step.Result, step.Err, v.heard, rec.AtMs
		}
		return nil
	})
}

func (s *State) applyStart(rec agentproto.FlowRecord) error {
	if s.lastSeq != 0 {
		return refuse("a run starts once")
	}
	start := *rec.Start
	if strings.TrimSpace(start.Owner.Kind) == "" {
		return refuse("a run belongs to something")
	}
	if marks := start.Drawing.Marks(); len(marks) > 0 {
		return refuse("the Workflow does not add up: %s", start.Drawing.MarkWords(marks[0]))
	}
	s.start = start
	s.drawing = start.Drawing.Clone()
	s.graph = s.drawing.Graph()
	s.phase, s.startedMs = agentproto.FlowRunning, rec.AtMs
	return nil
}

func (s *State) applyNodes(rec agentproto.FlowRecord) error {
	next, err := Edit(s.drawing, rec.Nodes.Ops)
	if err != nil {
		return err
	}
	s.drawing, s.graph = next, next.Graph()
	// A visit of a node that was taken out is called off.
	for _, v := range s.visits {
		if _, ok := s.graph.Node(v.node); !ok && v.active() {
			s.leave(v, rec)
			v.off = true
		}
	}
	if !rec.Nodes.Places {
		s.changes = append(s.changes, agentproto.FlowChange{Seq: rec.Seq, AtMs: rec.AtMs, By: rec.By, Why: rec.Nodes.Why, Ops: rec.Nodes.Ops})
	}
	s.hold(rec)
	s.refit(rec)
	return nil
}

// usersOwn reports whether a record is the user's doing: made by them, or
// by an agent that quotes the words in which they asked for it.
func usersOwn(rec agentproto.FlowRecord) bool {
	return rec.By.Kind == agentproto.IssueByPerson || rec.By.IsAgent() && rec.Said != nil && rec.Said.Text != "" && rec.Said.SessionID != ""
}

// leftOut is the node a change leaves out of a drawing, or "".
func leftOut(d agentproto.FlowDrawing, op agentproto.FlowOp) string {
	switch op.Op {
	case agentproto.FlowOpRemove, agentproto.FlowOpOff:
		return op.ID
	case agentproto.FlowOpSet:
		if op.Node != nil && op.Node.Off {
			if n, ok := d.Node(op.Node.ID); ok && !n.Off {
				return n.ID
			}
		}
	}
	return ""
}

// hold notes the nodes the user put into the run with a change, and
// forgets those they left out again. The drawing is the one after it.
func (s *State) hold(rec agentproto.FlowRecord) {
	if usersOwn(rec) {
		for _, op := range rec.Nodes.Ops {
			switch {
			case op.Op == agentproto.FlowOpAdd && op.Node != nil, op.Op == agentproto.FlowOpSet && op.Node != nil && !op.Node.Off && s.held[op.Node.ID]:
			case op.Op == agentproto.FlowOpAdd, op.Op == agentproto.FlowOpSet:
				continue
			}
			switch op.Op {
			case agentproto.FlowOpAdd:
				s.held = put(s.held, op.Node.ID)
			case agentproto.FlowOpOn:
				s.held = put(s.held, op.ID)
			case agentproto.FlowOpRemove, agentproto.FlowOpOff:
				delete(s.held, op.ID)
			case agentproto.FlowOpSet:
				if op.Node != nil && op.Node.Off {
					delete(s.held, op.Node.ID)
				}
			}
		}
	}
	for id := range s.held {
		if _, ok := s.drawing.Node(id); !ok {
			delete(s.held, id)
		}
	}
}

func put(m map[string]bool, id string) map[string]bool {
	if m == nil {
		m = map[string]bool{}
	}
	m[id] = true
	return m
}

// allows refuses what an agent may not do to this run as it stands. It is
// asked when a record is made, not when a kept one is read again.
func (s *State) allows(rec agentproto.FlowRecord) error {
	if rec.Kind != agentproto.FlowRecordNodes || rec.Nodes == nil || !rec.By.IsAgent() || usersOwn(rec) {
		return nil
	}
	for _, op := range rec.Nodes.Ops {
		if id := leftOut(s.drawing, op); id != "" && s.held[id] {
			n, _ := s.drawing.Node(id)
			return refuse("the person put %q into this run themselves; it is left out when they say so, with their words in said", n.Name)
		}
	}
	return nil
}

// refit works out anew in which nodes the run differs from what it began
// as. A difference that is as it was keeps the change that made it; one
// that is new, or another one now, is the doing of rec.
func (s *State) refit(rec agentproto.FlowRecord) {
	fits := Fit(s.start.Drawing, s.drawing)
	old := make(map[string]agentproto.FlowFit, len(s.fits))
	for _, f := range s.fits {
		old[f.Node] = f
	}
	signs := make(map[string]string, len(fits))
	for i, f := range fits {
		sign := fitSign(s.drawing, f)
		signs[f.Node] = sign
		if was, ok := old[f.Node]; ok && s.fitSigns[f.Node] == sign {
			fits[i].By, fits[i].Why, fits[i].AtMs = was.By, was.Why, was.AtMs
		} else {
			fits[i].By, fits[i].Why, fits[i].AtMs = rec.By, rec.Nodes.Why, rec.AtMs
		}
	}
	s.fits, s.fitSigns = fits, signs
}

func (s *State) applyEnter(rec agentproto.FlowRecord) error {
	e := *rec.Enter
	if s.phase == agentproto.FlowOver {
		return refuse("the run is over")
	}
	if e.Visit == "" || s.byID[e.Visit] != nil {
		return refuse("a visit has an ID of its own")
	}
	node, ok := s.graph.Node(e.Node)
	if !ok {
		return refuse("there is no node %q", e.Node)
	}
	v := &visit{
		id: e.Visit, node: e.Node, round: max(e.Round, 1), from: e.From, wire: e.Wire,
		entry: entry{back: e.Back, how: e.How, fresh: e.Fresh, hand: e.Hand, say: e.Say}, given: slices.Clone(e.Findings),
		enterSeq: rec.Seq, enteredMs: rec.AtMs,
	}
	if e.First {
		v.first = true
	} else if node.Reaches && (slices.Contains(s.start.Allowed, node.ID) || s.covered[node.ID]) {
		v.first = true
		delete(s.covered, node.ID)
	}
	s.visits = append(s.visits, v)
	s.byID[v.id] = v
	s.stuck = ""
	if n, err := strconv.Atoi(strings.TrimPrefix(v.id, "v")); err == nil && n > s.visitN {
		s.visitN = n
	}
	if e.Wire != "" {
		s.wireUse[e.Wire]++
	}
	return nil
}

// onActive changes a visit that has not been left.
func (s *State) onActive(id string, change func(*visit) error) error {
	v := s.byID[id]
	if v == nil {
		return refuse("there is no visit %q", id)
	}
	if !v.active() {
		return refuse("the visit %q is over", id)
	}
	return change(v)
}

func (s *State) applyWork(w agentproto.FlowWork) error {
	return s.onActive(w.Visit, func(v *visit) error {
		switch w.State {
		case agentproto.FlowWorkStarted:
			if w.Session != nil {
				session := *w.Session
				v.session = &session
			}
			if w.Agent != "" {
				v.agent = w.Agent
			}
			if len(w.Flows) > 0 {
				v.flows = slices.Clone(w.Flows)
			}
			if w.Hive != "" {
				v.hive = w.Hive
			}
			v.nudges, v.head = w.Nudges, max(v.head, w.Head)
			if w.Input != "" && v.input == "" {
				v.input = w.Input
			}
			// Work that runs again waits for nothing: not for a computer
			// that was away, a limit, or the user's word.
			v.wait = nil
			if v.work == "" {
				v.work = agentproto.FlowWorkStarted
			}
		case agentproto.FlowWorkDone, agentproto.FlowWorkStuck, agentproto.FlowWorkFailed:
			v.work, v.text, v.workExit, v.log = w.State, w.Text, w.Exit, w.Log
			if len(w.Results) > 0 {
				v.results = cloneMap(w.Results)
			}
			v.shown = w.Shown.Clone()
			v.wait = nil
		default:
			return refuse("unknown state of work %q", w.State)
		}
		return nil
	})
}

func (s *State) applyFact(f agentproto.FlowFact) error {
	return s.onActive(f.Visit, func(v *visit) error {
		node, _ := s.graph.Node(v.node)
		switch {
		case f.Cond == agentproto.FlowCondNeeded:
			if !f.Pending {
				ok := f.OK
				v.needed = &ok
			}
		case f.Cond == agentproto.FlowCondRule:
		case f.Cond < 0 || f.Cond >= len(node.Holds):
			return refuse("the node has no condition %d", f.Cond)
		}
		if f.Call != "" {
			i := slices.IndexFunc(s.calls, func(c agentproto.FlowCall) bool { return c.ID == f.Call })
			if i < 0 || s.calls[i].Visit != "" {
				return refuse("there is no call %q to take", f.Call)
			}
			s.calls[i].Visit = v.id
		}
		// What happened is what a node without work of its own leaves.
		if c, ok := ConditionAt(node, f.Cond); ok && c.Kind == agentproto.FlowFactEvent && f.OK && !f.Pending && !hasWork(node) {
			v.text = strings.TrimSpace(v.text + "\n" + agentproto.FlowHappened(c, f))
			if f.Value != "" && f.Cond >= 0 {
				if v.results == nil {
					v.results = map[string]string{}
				}
				v.results[resultHeard] = f.Value
			}
		}
		// What a rule was handed stays in the record: a trial reads it there.
		f.Input = ""
		if v.facts == nil {
			v.facts = map[int]agentproto.FlowFact{}
		}
		v.facts[f.Cond] = f
		if !f.Pending && v.wait != nil && v.wait.For == agentproto.FlowWaitFact {
			v.wait = nil
		}
		return nil
	})
}

// resultHeard is the name under which a node leaves what it waited for, as it
// came: the body of a call, the new lines of a page.
const resultHeard = "heard"

// maxUntakenCalls bounds the calls that wait for a node to take them.
const maxUntakenCalls = 50

// ErrTooManyCalls says that calls come in faster than nodes take them.
var ErrTooManyCalls = errors.New("too many calls wait to be taken")

func (s *State) applyCall(rec agentproto.FlowRecord) error {
	if s.phase == agentproto.FlowOver {
		return refuse("the run is over")
	}
	call := *rec.Call
	if call.ID == "" || slices.ContainsFunc(s.calls, func(c agentproto.FlowCall) bool { return c.ID == call.ID }) {
		return refuse("a call has an ID of its own")
	}
	if len(s.Untaken()) >= maxUntakenCalls {
		return ErrTooManyCalls
	}
	call.Visit, call.AtMs = "", rec.AtMs
	s.calls = append(s.calls, call)
	return nil
}

// Untaken are the calls from outside no node has taken yet, the first one
// first. One that came before its node was entered waits for it here.
func (s *State) Untaken() []agentproto.FlowCall {
	var out []agentproto.FlowCall
	for _, c := range s.calls {
		if c.Visit == "" {
			out = append(out, c)
		}
	}
	return out
}

// ConditionAt is a condition of a node by the Cond of its fact.
func ConditionAt(n agentproto.FlowNode, cond int) (agentproto.FlowCondition, bool) {
	switch {
	case cond == agentproto.FlowCondNeeded && n.Needed != nil:
		return *n.Needed, true
	case cond == agentproto.FlowCondRule && n.Rule != nil:
		return *n.Rule, true
	case cond >= 0 && cond < len(n.Holds):
		return n.Holds[cond], true
	}
	return agentproto.FlowCondition{}, false
}

func (s *State) applyAnswer(a agentproto.FlowAnswer) error {
	return s.onActive(a.Visit, func(v *visit) error {
		node, _ := s.graph.Node(v.node)
		switch {
		case a.First:
			if a.Exit != agentproto.FlowExitOK {
				return refuse("only a yes lets the node begin")
			}
			v.first = true
		case a.Step > 0:
			// A script asked: the answer is kept at its call until the script
			// hears it.
			if a.Step > len(v.steps) || v.steps[a.Step-1].Done > 0 {
				return refuse("step %d asks nothing", a.Step)
			}
			got, _ := json.Marshal(map[string]string{"answer": a.Exit, "text": a.Text})
			v.steps[a.Step-1].Got = string(got)
		default:
			if !slices.Contains(agentproto.FlowExitsOf(node), a.Exit) {
				return refuse("%q is not an answer of this node", a.Exit)
			}
			answer := a
			v.answer = &answer
		}
		v.wait = nil
		for _, id := range a.Covers {
			if n, ok := s.graph.Node(id); ok && n.Reaches {
				s.covered[id] = true
			}
		}
		return nil
	})
}

// leave ends a visit with the record that ended it.
func (s *State) leave(v *visit, rec agentproto.FlowRecord) {
	v.left, v.leftSeq, v.leftMs, v.wait = true, rec.Seq, rec.AtMs, nil
}

func (s *State) applyMove(rec agentproto.FlowRecord) error {
	m := *rec.Move
	if s.phase == agentproto.FlowOver && !m.Hand {
		return refuse("the run is over")
	}
	var leaving *visit
	if m.Visit != "" {
		leaving = s.byID[m.Visit]
		if leaving == nil || !leaving.active() {
			return refuse("the visit %q is not under way", m.Visit)
		}
	}
	for _, id := range append(slices.Clone(m.Off), m.With...) {
		if v := s.byID[id]; v == nil || !v.active() {
			return refuse("the visit %q is not under way", id)
		}
	}
	if m.Back || m.Target != "" {
		if _, ok := s.graph.Node(m.Target); !ok {
			return refuse("there is no node %q to go back to", m.Target)
		}
	}
	if leaving != nil {
		s.leave(leaving, rec)
		leaving.exit, leaving.findings, leaving.skipped, leaving.why, leaving.try = m.Exit, slices.Clone(m.Findings), m.Skipped, m.Why, m.Try
		leaving.with = slices.Clone(m.With)
	}
	for _, id := range m.With {
		v := s.byID[id]
		s.leave(v, rec)
		v.exit, v.into = m.Exit, m.Visit
	}
	for _, id := range m.Off {
		v := s.byID[id]
		s.leave(v, rec)
		v.off = true
	}
	if m.Back {
		s.backs = append(s.backs, backMove{seq: rec.Seq, target: m.Target, over: m.How == agentproto.FlowStartOver, by: m.Visit})
	}
	if m.How == agentproto.FlowAgain {
		// The judgement is taken back, and with it the move back it made.
		if v := s.last(m.Target); v != nil {
			s.forgetBack(v.id)
		}
	}
	if m.Try == agentproto.FlowTryUser {
		s.stuck = m.Visit
	}
	switch {
	case m.Hand:
		s.idle = 0
		if s.phase == agentproto.FlowOver {
			// A run that is over is gone back into: it runs again, in its
			// next round, with its history.
			s.phase, s.end, s.endedMs = agentproto.FlowRunning, nil, 0
		}
	case m.Sign != "":
		if s.signs[m.Sign] {
			s.idle++
		} else {
			s.idle = 0
		}
		s.signs[m.Sign] = true
	}
	return nil
}

func (s *State) applyOverrule(rec agentproto.FlowRecord) error {
	v := s.byID[rec.Overrule.Visit]
	if v == nil || v.active() || !agentproto.FlowExitFails(v.exit) || v.passed {
		return refuse("only a node that did not hold can be counted as passed")
	}
	by := rec.By
	v.passed, v.passedBy, v.why = true, &by, rec.Overrule.Why
	s.forgetBack(v.id)
	for _, f := range v.findings {
		f.Remark = true
		s.remarks = append(s.remarks, f)
	}
	s.idle = 0
	return nil
}

func (s *State) applySnapshot(snap agentproto.FlowSnapshot) error {
	v := s.byID[snap.Visit]
	if v == nil {
		return refuse("there is no visit %q", snap.Visit)
	}
	switch {
	case snap.Kept:
		v.kept = snap.Ref
	case snap.Left:
		v.after = snap.Ref
	default:
		v.before = snap.Ref
	}
	return nil
}

// forgetBack drops the move back a visit's judgement made, when that
// judgement is taken back: nothing behind it is old any more.
func (s *State) forgetBack(by string) {
	s.backs = slices.DeleteFunc(s.backs, func(b backMove) bool { return b.by == by && by != "" })
}

// actives are the visits under way, in the order they were entered.
func (s *State) actives() []*visit {
	var out []*visit
	for _, v := range s.visits {
		if v.active() {
			out = append(out, v)
		}
	}
	return out
}

// last is the last visit of a node that counts, or nil.
func (s *State) last(node string) *visit {
	for i := len(s.visits) - 1; i >= 0; i-- {
		if v := s.visits[i]; v.node == node && v.counts() {
			return v
		}
	}
	return nil
}

// descendants are the visits under way that came, step by step, from a
// visit.
func (s *State) descendants(of string) []*visit {
	from := map[string]bool{of: true}
	var out []*visit
	for _, v := range s.visits {
		if from[v.from] {
			from[v.id] = true
			if v.active() {
				out = append(out, v)
			}
		}
	}
	return out
}

// nextVisit is the ID of the visit after the last one, n further on.
func (s *State) nextVisit(n int) string { return "v" + strconv.Itoa(s.visitN+1+n) }
