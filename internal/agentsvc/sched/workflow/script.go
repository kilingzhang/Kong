//go:build !ios && !android

package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
	"kong/internal/agentsvc/flow/script"
)

// jobScript is the place of a visit's script among its jobs. No condition
// has this number.
const jobScript = -100

// A script has no limit on how many calls it makes, nor on how long it runs.
// One that makes more than stepBurst calls within stepWindow does not wait
// for anything in between: it is a loop that looks again without a pause,
// and every call of it is kept. It is stopped and says so.
const (
	stepBurst  = 600
	stepWindow = time.Minute
)

// errLeft says the node a script runs for was left, or its run stands. It
// says nothing about the script.
var errLeft = errors.New("the node of the script was left, or its run stands")

// newsLocked tells everything that waits inside the scripts of a run to look
// again. m.mu is held.
func (m *Module) newsLocked(r *run) {
	if r.news != nil {
		close(r.news)
		r.news = nil
	}
}

func (m *Module) tell(r *run) {
	m.mu.Lock()
	m.newsLocked(r)
	m.mu.Unlock()
}

// newsOf is closed the next time the run is changed or looked at. It is
// taken before the run is read, so that no change is missed in between.
func (m *Module) newsOf(r *run) <-chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r.news == nil {
		r.news = make(chan struct{})
	}
	return r.news
}

func (m *Module) rulesNow() Rules {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.rules
}

// scriptOf is the script a node runs, with the exits it may name. A node of
// the user's own kind carries the script of its kind as it was when the node
// came into the run (flow.Module.Own).
func scriptOf(node agentproto.FlowNode) (agentproto.FlowScript, []string, error) {
	if node.Script == nil || strings.TrimSpace(node.Script.Code) == "" {
		return agentproto.FlowScript{}, nil, errors.New("The node has no script yet.")
	}
	return *node.Script, agentproto.FlowExitsOf(node), nil
}

// handed is what a script is given as its one argument: what a rule can
// read, what the node before left in words, the fields of a node of the user's
// own kind, where calls to the run come in, and the commit its folder stood at
// when it began: what differs from that is what the run changed.
func (m *Module) handed(ctx context.Context, st *flow.State, node agentproto.FlowNode, v agentproto.FlowVisit) map[string]any {
	knows := m.knows(ctx, st, v)
	fields := map[string]any{}
	for name, value := range node.Fields {
		fields[name] = value
	}
	var before []string
	for _, l := range leftBefore(st, v) {
		before = append(before, l.text)
	}
	knows["before"] = strings.Join(before, "\n\n")
	knows["fields"] = fields
	knows["address"] = m.address(st)
	knows["since"] = st.Start().Since
	return knows
}

// startScript begins the work of a Script node: what the script is handed is
// kept, so it reads the same each time it runs, and the script itself is
// started by tend, as after a restart.
func (m *Module) startScript(ctx context.Context, st *flow.State, node agentproto.FlowNode, v agentproto.FlowVisit) bool {
	fail := func(text string) bool {
		return m.step(ctx, st, workRec(agentproto.FlowWork{Visit: v.ID, State: agentproto.FlowWorkFailed, Text: text}))
	}
	rules := m.rulesNow()
	if rules == nil {
		return fail("This Kong runs no scripts.")
	}
	sc, _, err := scriptOf(node)
	if err != nil {
		return fail(err.Error())
	}
	if err := rules.Check(sc.Code); err != nil {
		return fail(err.Error())
	}
	input, err := json.Marshal(m.handed(ctx, st, node, v))
	if err != nil {
		return fail("What the script is handed cannot be written: " + err.Error())
	}
	return m.step(ctx, st, workRec(agentproto.FlowWork{Visit: v.ID, State: agentproto.FlowWorkStarted, Input: string(input)}))
}

// runScript has the script of a visit run beside the engine, unless it runs
// already. It reports whether the run changed.
func (m *Module) runScript(ctx context.Context, st *flow.State, r *run, node agentproto.FlowNode, v agentproto.FlowVisit) bool {
	if w := v.Wait; w != nil && w.For == agentproto.FlowWaitStuck {
		return false // the user decides
	}
	key := jobKey(v.ID, jobScript)
	m.mu.Lock()
	rules, base := m.rules, m.ctx
	if _, running := r.jobs[key]; running {
		m.mu.Unlock()
		return false
	}
	if rules == nil {
		m.mu.Unlock()
		return m.step(ctx, st, workRec(agentproto.FlowWork{Visit: v.ID, State: agentproto.FlowWorkFailed, Text: "This Kong runs no scripts."}))
	}
	jobCtx, cancel := context.WithCancel(base)
	j := &job{cancel: cancel}
	r.jobs[key] = j
	m.mu.Unlock()
	id := st.ID()
	go func() {
		work, stuck := m.script(jobCtx, rules, r, id, v, node)
		stopped := jobCtx.Err() != nil
		cancel()
		// The script counts as running until what it came to is recorded.
		release := func() {
			m.mu.Lock()
			if r.jobs[key] == j {
				delete(r.jobs, key)
			}
			m.mu.Unlock()
		}
		if !stopped && (work != nil || stuck != "") {
			_, _, _ = m.write(base, id, "", kong, func(cur *flow.State) ([]agentproto.FlowRecord, error) {
				if cv, ok := cur.Visit(v.ID); !ok || cv.LeftMs != 0 || cv.Work != agentproto.FlowWorkStarted || cur.Phase() != agentproto.FlowRunning {
					return nil, nil
				}
				if work != nil {
					return []agentproto.FlowRecord{workRec(*work)}, nil
				}
				return []agentproto.FlowRecord{waitRec(v.ID, agentproto.FlowWaitStuck, stuck, 0)}, nil
			})
		}
		release()
		// A script that was stopped while its run went on is taken up again.
		if base.Err() == nil {
			m.Look(base, id)
		}
	}()
	return false
}

// script runs the script of a visit over the calls it made before. It gives
// the work the visit comes to, or why the script cannot go on; neither when
// it was stopped.
func (m *Module) script(ctx context.Context, rules Rules, r *run, id string, v agentproto.FlowVisit, node agentproto.FlowNode) (work *agentproto.FlowWork, stuck string) {
	failed := func(text string) *agentproto.FlowWork {
		return &agentproto.FlowWork{Visit: v.ID, State: agentproto.FlowWorkFailed, Text: text}
	}
	st, err := m.flows.State(id)
	if err != nil {
		return nil, ""
	}
	sc, exits, err := scriptOf(node)
	if err != nil {
		return failed(err.Error()), ""
	}
	knows := map[string]any{}
	if input := st.Input(v.ID); input != "" {
		if err := json.Unmarshal([]byte(input), &knows); err != nil {
			return failed("What the script was handed cannot be read: " + err.Error()), ""
		}
	}
	kept := st.Steps(v.ID)
	steps := make([]script.Step, len(kept))
	for i, s := range kept {
		steps[i] = script.Step{N: s.N, Call: s.Call, Args: s.Args, Result: s.Result, Err: s.Err, Done: s.Done}
	}
	h := &scriptHost{m: m, r: r, id: id, visit: v.ID, node: node, grants: sc.Grants}
	out, err := rules.Run(ctx, script.Job{
		Code: sc.Code, Knows: knows, Seed: id + "/" + v.ID, Now: time.UnixMilli(v.EnteredMs), Steps: steps, Host: h,
	})
	var f *script.Failure
	switch {
	case errors.As(err, &f):
		return failed(f.Why), ""
	case ctx.Err() != nil || errors.Is(err, errLeft):
		return nil, ""
	case err != nil:
		return nil, "The script could not go on: " + err.Error()
	}
	exit, problem := exitNamed(out.Exit, exits)
	if problem != "" {
		return failed(problem), ""
	}
	return &agentproto.FlowWork{Visit: v.ID, State: agentproto.FlowWorkDone, Exit: exit, Text: out.Text, Results: out.Results, Log: out.Log}, ""
}

// exitNamed is the exit a script leaves its node by, "" for the one that
// holds, or what is wrong with the one it named.
func exitNamed(exit string, exits []string) (string, string) {
	if exit == agentproto.FlowExitOK {
		exit = ""
	}
	if exit != "" && !slices.Contains(exits, exit) {
		return "", fmt.Sprintf("The script named the exit %q, which the node does not have. It has: %s.", cut(exit, 60), strings.Join(exits, ", "))
	}
	return exit, ""
}

// scriptHost does what the script of one visit calls for, and keeps every
// call with what came back as a step of the visit.
type scriptHost struct {
	m      *Module
	r      *run
	id     string // the run
	visit  string
	node   agentproto.FlowNode
	grants agentproto.FlowGrants
}

var _ script.Host = (*scriptHost)(nil)

// under reports whether the visit of the script is still under way in a run
// that runs.
func (h *scriptHost) under(cur *flow.State) bool {
	v, ok := cur.Visit(h.visit)
	return ok && v.LeftMs == 0 && v.Work == agentproto.FlowWorkStarted && cur.Phase() == agentproto.FlowRunning
}

// put adds to the steps of the visit. check may refuse with what the run
// shows at that moment.
func (h *scriptHost) put(ctx context.Context, s agentproto.FlowStep, check func(cur *flow.State) error) error {
	s.Visit = h.visit
	_, _, err := h.m.write(ctx, h.id, "", kong, func(cur *flow.State) ([]agentproto.FlowRecord, error) {
		// A script that was called off writes nothing more, also when
		// another has taken its place.
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !h.under(cur) {
			return nil, errLeft
		}
		if check != nil {
			if err := check(cur); err != nil {
				return nil, err
			}
		}
		return []agentproto.FlowRecord{{Kind: agentproto.FlowRecordStep, Step: &s}}, nil
	})
	return err
}

// Begin keeps that a call was made.
func (h *scriptHost) Begin(ctx context.Context, s script.Step) error {
	now := h.m.now().UnixMilli()
	return h.put(ctx, agentproto.FlowStep{N: s.N, Call: s.Call, Args: s.Args}, func(cur *flow.State) error {
		if old, ok := cur.Step(h.visit, s.N-stepBurst); ok && now-old.AtMs < stepWindow.Milliseconds() {
			return &script.Failure{Why: fmt.Sprintf("The script made more than %d calls within a minute, without waiting in between. A loop that looks again waits first: await kong.wait(ms).", stepBurst)}
		}
		return nil
	})
}

// End keeps what came back.
func (h *scriptHost) End(ctx context.Context, s script.Step) error {
	return h.put(ctx, agentproto.FlowStep{N: s.N, Ended: true, Result: s.Result, Err: s.Err}, nil)
}

// change names what a call does outside the run, so that it is done once.
func (h *scriptHost) change(n int) string {
	return fmt.Sprintf("flow-%s-%s-step-%d", h.id, h.visit, n)
}

// Do does a call. What a call may do is granted to the node; a call without
// its grant fails and says what to grant.
func (h *scriptHost) Do(ctx context.Context, s script.Step, again bool) (json.RawMessage, error) {
	var args []json.RawMessage
	if err := json.Unmarshal([]byte(s.Args), &args); err != nil {
		return nil, errors.New("What the call was given cannot be read.")
	}
	var out any
	var err error
	switch s.Call {
	case script.CallNow:
		out = h.m.now().UnixMilli()
	case script.CallWait:
		err = h.wait(ctx, s.N, args)
	case script.CallDevices:
		out = h.devices(ctx)
	case script.CallAsk:
		out, err = h.ask(ctx, s.N, args)
	case script.CallRun:
		out, err = h.run(ctx, args, again)
	case script.CallFilesRead, script.CallFilesWrite, script.CallFilesList, script.CallFilesExists:
		out, err = h.files(ctx, s.Call, args)
	case script.CallFetch:
		out, err = h.fetch(ctx, args, again)
	case script.CallTask:
		out, err = h.task(ctx, s.N, args)
	case script.CallTell:
		err = h.say(ctx, s.N, args)
	case script.CallAgent:
		out, err = h.agent(ctx, s.N, args)
	default:
		err = fmt.Errorf("kong has no %s.", s.Call)
	}
	if err != nil {
		return nil, err
	}
	if raw, ok := out.(json.RawMessage); ok {
		return raw, nil
	}
	return json.Marshal(out)
}

// arg reads the argument at a place of a call, when it was given.
func arg(args []json.RawMessage, at int, into any) error {
	if at >= len(args) || string(args[at]) == "null" {
		return nil
	}
	return json.Unmarshal(args[at], into)
}

// flowNow is the run as it is shown, for what lies outside it.
func (h *scriptHost) flowNow() (agentproto.Flow, error) {
	return h.m.flows.Flow(h.id)
}

// wait rests until so many milliseconds after the call was made. The time is
// counted from the step's record, so a restart does not start it anew.
func (h *scriptHost) wait(ctx context.Context, n int, args []json.RawMessage) error {
	var ms float64
	if err := arg(args, 0, &ms); err != nil {
		return errors.New("kong.wait takes a number of milliseconds.")
	}
	for {
		news := h.m.newsOf(h.r)
		st, err := h.m.flows.State(h.id)
		if err != nil {
			return err
		}
		step, ok := st.Step(h.visit, n)
		if !ok {
			return errLeft
		}
		left := step.AtMs + int64(ms) - h.m.now().UnixMilli()
		if left <= 0 {
			return nil
		}
		t := time.NewTimer(time.Duration(left) * time.Millisecond)
		select {
		case <-t.C:
		case <-news:
			t.Stop()
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		}
	}
}

// devices lists the user's computers.
func (h *scriptHost) devices(ctx context.Context) []Device {
	if h.m.desk == nil {
		return []Device{}
	}
	if list := h.m.desk.Devices(ctx); list != nil {
		return list
	}
	return []Device{}
}

// askOf reads what kong.ask was given: the question, and the answers it
// takes, which are yes and no when it names none.
func askOf(args []json.RawMessage) (string, []agentproto.FlowExit, error) {
	var question string
	var given []json.RawMessage
	if arg(args, 0, &question) != nil || strings.TrimSpace(question) == "" {
		return "", nil, errors.New("kong.ask takes the question as its first argument.")
	}
	if arg(args, 1, &given) != nil {
		return "", nil, errors.New("The answers of kong.ask are a list of words.")
	}
	answers := []agentproto.FlowExit{{ID: agentproto.FlowExitOK}, {ID: agentproto.FlowExitNo}}
	if len(given) > 0 {
		answers = nil
		for _, raw := range given {
			var e agentproto.FlowExit
			if json.Unmarshal(raw, &e.Name) != nil && json.Unmarshal(raw, &e) != nil {
				return "", nil, errors.New("The answers of kong.ask are a list of words.")
			}
			e.Name = strings.TrimSpace(e.Name)
			if e.ID = strings.TrimSpace(e.ID); e.ID == "" {
				e.ID = e.Name
			}
			if e.ID == "" || slices.ContainsFunc(answers, func(o agentproto.FlowExit) bool { return o.ID == e.ID }) {
				return "", nil, errors.New("Every answer of kong.ask has a word of its own.")
			}
			answers = append(answers, e)
		}
	}
	return question, answers, nil
}

// ask puts a question to the user and waits for the answer, however long.
// Without answers of its own it is answered with yes or no. Questions asked
// side by side are put one at a time, in the order the script asked them.
func (h *scriptHost) ask(ctx context.Context, n int, args []json.RawMessage) (any, error) {
	question, answers, err := askOf(args)
	if err != nil {
		return nil, err
	}
	// turn reports whether this question is the one to put now: nothing is
	// asked at the node, and no question the script asked before it is open.
	turn := func(st *flow.State) bool {
		v, ok := st.Visit(h.visit)
		if !ok || !h.under(st) || v.Wait != nil {
			return false
		}
		for _, s := range st.Steps(h.visit) {
			if s.N < n && s.Call == script.CallAsk && s.Got == "" && !s.Ended {
				return false
			}
		}
		return true
	}
	for {
		news := h.m.newsOf(h.r)
		st, err := h.m.flows.State(h.id)
		if err != nil {
			return nil, err
		}
		step, ok := st.Step(h.visit, n)
		if !ok || !h.under(st) {
			return nil, errLeft
		}
		if step.Got != "" {
			var got struct{ Answer, Text string }
			_ = json.Unmarshal([]byte(step.Got), &got)
			return map[string]any{"answer": got.Answer, "text": got.Text, "yes": got.Answer == agentproto.FlowExitOK}, nil
		}
		if turn(st) {
			_, _, err := h.m.write(ctx, h.id, "", kong, func(cur *flow.State) ([]agentproto.FlowRecord, error) {
				if !turn(cur) {
					return nil, nil
				}
				return []agentproto.FlowRecord{{Kind: agentproto.FlowRecordWait, Wait: &agentproto.FlowWait{
					Visit: h.visit, For: agentproto.FlowWaitUser, Text: cut(question, 2000), Step: n, Answers: answers,
				}}}, nil
			})
			if err != nil {
				return nil, err
			}
			continue
		}
		// It is asked, or another question of the script is: one at a time.
		select {
		case <-news:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// grantedCommand reports whether a node may run a command: it was granted
// word for word, by "*", or by its beginning ("make *"). A command granted by
// its beginning runs one program: it must not go on to another.
func grantedCommand(grants []string, command string) bool {
	for _, g := range grants {
		g = strings.TrimSpace(g)
		switch {
		case g == "*", g == command:
			return true
		case strings.HasSuffix(g, "*"):
			head := strings.TrimSuffix(g, "*")
			if head != "" && strings.HasPrefix(command, head) && !strings.ContainsAny(command, ";&|<>`\n\r") && !strings.Contains(command, "$(") {
				return true
			}
		}
	}
	return false
}

// commandOf reads what kong.run was given, when its node may run it: the
// command, and whether it must run only once.
func (h *scriptHost) commandOf(args []json.RawMessage) (string, bool, error) {
	var command string
	var opts struct {
		Once bool `json:"once"`
	}
	if arg(args, 0, &command) != nil || arg(args, 1, &opts) != nil {
		return "", false, errors.New("kong.run takes a command, and options after it.")
	}
	if command = strings.TrimSpace(command); command == "" {
		return "", false, errors.New("kong.run takes a command.")
	}
	if !grantedCommand(h.grants.Commands, command) {
		return "", false, fmt.Errorf("This node may not run %q: grant the command to it.", cut(command, 160))
	}
	return command, opts.Once, nil
}

// run runs a command in the run's folder, as Kong runs the commands it
// judges by.
func (h *scriptHost) run(ctx context.Context, args []json.RawMessage, again bool) (any, error) {
	command, once, err := h.commandOf(args)
	if err != nil {
		return nil, err
	}
	if again && once {
		return nil, errors.New("Kong restarted while this command ran, and it must not run twice by itself.")
	}
	if h.m.shell == nil {
		return nil, errors.New("This Kong runs no commands.")
	}
	st, err := h.m.flows.State(h.id)
	if err != nil {
		return nil, err
	}
	folder := st.Start().Folder
	if folder == "" {
		return nil, errors.New("The run has no folder to run the command in.")
	}
	if err := h.m.there(ctx, st); err != nil {
		return nil, fmt.Errorf("The run's folder is gone and Kong could not bring it back: %v", err)
	}
	res := h.m.runIn(ctx, folder, command)
	if res.Stopped || ctx.Err() != nil {
		return nil, context.Canceled
	}
	return map[string]any{"ok": res.OK, "output": res.Output, "error": res.Err, "ms": res.DurationMs}, nil
}

// task reads the task of the run, after writing a comment on it when the
// script gives one.
func (h *scriptHost) task(ctx context.Context, n int, args []json.RawMessage) (any, error) {
	comment, err := h.commentOf(args)
	if err != nil {
		return nil, err
	}
	return h.readTask(ctx, comment, h.change(n))
}

// commentOf reads what kong.task was given, when its node may use the task:
// the comment to write, "" for none.
func (h *scriptHost) commentOf(args []json.RawMessage) (string, error) {
	var opts struct {
		Comment string `json:"comment"`
	}
	if arg(args, 0, &opts) != nil {
		return "", errors.New("kong.task takes nothing, or { comment }.")
	}
	if !h.grants.Task {
		return "", errors.New("This node may not use the task: grant the task to it.")
	}
	return strings.TrimSpace(opts.Comment), nil
}

// readTask reads the task of the run, after writing a comment on it when
// there is one.
func (h *scriptHost) readTask(ctx context.Context, comment, change string) (any, error) {
	if h.m.desk == nil {
		return nil, errors.New("This Kong has no tasks.")
	}
	f, err := h.flowNow()
	if err != nil {
		return nil, err
	}
	return h.m.desk.Task(ctx, f, comment, change)
}

// say passes a message on to the user.
func (h *scriptHost) say(ctx context.Context, n int, args []json.RawMessage) error {
	text, err := h.messageOf(args)
	if err != nil {
		return err
	}
	if h.m.desk == nil {
		return errors.New("This Kong passes no messages on.")
	}
	f, err := h.flowNow()
	if err != nil {
		return err
	}
	return h.m.desk.Tell(ctx, f, h.node.Name, text, h.change(n))
}

// messageOf reads what kong.tell was given, when its node may write to the
// user.
func (h *scriptHost) messageOf(args []json.RawMessage) (string, error) {
	var text string
	if arg(args, 0, &text) != nil || strings.TrimSpace(text) == "" {
		return "", errors.New("kong.tell takes what to say.")
	}
	if !h.grants.Tell {
		return "", errors.New("This node may not write to you: grant messages to it.")
	}
	return strings.TrimSpace(text), nil
}
