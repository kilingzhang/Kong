//go:build !ios && !android

package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
	"kong/internal/agentsvc/flow/script"
)

// Trials (docs/specs/workflows.md 3.6): a rule is tried on what earlier
// decisions at its node were handed, which their records keep, and a script
// is run once in the folder of a run. A trial changes no run.

const (
	// triedRuns is how many runs of a Workflow a rule is tried on, and
	// triedCases how many decisions it shows.
	triedRuns  = 6
	triedCases = 20
	// maxGives bounds what a case shows of what the rule gave.
	maxGives = 400
	// trialCalls ends a script that is tried: nothing waits in a trial, so a
	// loop that waits for something would run on.
	trialCalls = 500
)

// CheckScript says what is wrong with the code of a script, without running
// it. fields says that its node has fields that somebody fills in.
func (m *Module) CheckScript(code string, fields bool) error {
	rules := m.rulesNow()
	if rules == nil {
		return errors.New("This Kong runs no scripts.")
	}
	if err := rules.Check(code); err != nil {
		return err
	}
	if uncalled(code) {
		return errors.New("It is one function that nothing calls, so nothing in it would run. A script is the body alone")
	}
	names := scriptNames
	if !fields {
		names = slices.DeleteFunc(slices.Clone(names), func(name string) bool { return name == "fields" })
	}
	return rules.CheckNames(code, names)
}

// wrapped finds the head of a function that a script begins with.
var wrapped = regexp.MustCompile(`^(?:async\s+)?(?:function\b\s*(\w*)\s*\(|(?:\([^()]*\)|\w+)\s*=>\s*\{)`)

// uncalled reports whether a script is a function around its body, which
// would end well at once and have done nothing.
func uncalled(code string) bool {
	code = strings.TrimRight(strings.TrimSpace(code), "; \t\r\n")
	head := wrapped.FindStringSubmatch(code)
	if head == nil || !strings.HasSuffix(code, "}") {
		return false
	}
	name := head[1]
	return name == "" || len(regexp.MustCompile(`\b`+name+`\b`).FindAllStringIndex(code, 2)) == 1
}

// ruleNames are the names a rule reads (Module.knows).
var ruleNames = []string{"changes", "files", "findings", "item", "nodes", "round", "wanted"}

// scriptNames are the names a script reads (Module.handed).
var scriptNames = append([]string{"address", "before", "fields", "since"}, ruleNames...)

// ruleReads finds one of ruleNames in the code of a rule.
var ruleReads = regexp.MustCompile(`\b(` + strings.Join(ruleNames, "|") + `)\b`)

// CheckRule says what is wrong with the code of a rule, without working it
// out. One that reads nothing gives the same whatever happens, which only a list
// may.
func (m *Module) CheckRule(code string) error {
	rules := m.rulesNow()
	if rules == nil {
		return errors.New("This Kong runs no scripts.")
	}
	if err := rules.CheckRule(code, ruleNames); err != nil {
		return err
	}
	if !ruleReads.MatchString(code) && !strings.HasPrefix(strings.TrimSpace(code), "[") {
		return fmt.Errorf("It gives the same whatever happens. A rule reads one of %s. What none of them tells is no rule: a command, or a review that judges it", strings.Join(ruleNames, ", "))
	}
	return nil
}

// RuleGives is what a rule gives for what it is handed. What it is not handed is
// as in a run where nothing has happened yet.
func (m *Module) RuleGives(ctx context.Context, code string, knows map[string]any) (any, error) {
	rules := m.rulesNow()
	if rules == nil {
		return nil, errors.New("This Kong works out no rules.")
	}
	all := map[string]any{"round": 1, "wanted": "", "item": "", "files": []any{}, "changes": []any{}, "findings": []any{}, "nodes": map[string]any{}}
	for _, name := range ruleNames {
		if v, ok := knows[name]; ok && v != nil {
			all[name] = v
		}
	}
	return rules.Rule(ctx, strings.TrimSpace(code), all)
}

// Try says what a rule or a script would do.
func (m *Module) Try(ctx context.Context, in agentproto.FlowTry) (agentproto.FlowTried, error) {
	in.Flow, in.Template, in.Node = strings.TrimSpace(in.Flow), strings.TrimSpace(in.Template), strings.TrimSpace(in.Node)
	rules := m.rulesNow()
	if rules == nil {
		return agentproto.FlowTried{}, errors.New("This Kong works out no rules and runs no scripts.")
	}
	if in.Node == "" {
		return agentproto.FlowTried{}, errors.New("A trial names the node the rule or the script stands at.")
	}
	if strings.TrimSpace(in.Rule) != "" {
		return m.tryRule(ctx, rules, in)
	}
	return m.tryScript(ctx, rules, in)
}

// standsAt is the visit a trial takes for "now": the node's newest, or one
// that has not begun when the run never reached the node.
func standsAt(st *flow.State, node string) agentproto.FlowVisit {
	if v, ok := st.Visit(st.NodeState(node).Visit); ok {
		return v
	}
	return agentproto.FlowVisit{Node: node, Round: max(1, st.Summary().Round)}
}

// gives writes what a rule came to as a case shows it.
func gives(value any, err error) (string, string) {
	if err != nil {
		return "", err.Error()
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return "", "What the rule gave cannot be shown: " + err.Error()
	}
	return cut(string(raw), maxGives), ""
}

func (m *Module) tryRule(ctx context.Context, rules Rules, in agentproto.FlowTry) (agentproto.FlowTried, error) {
	var out agentproto.FlowTried
	code := strings.TrimSpace(in.Rule)
	ids := []string{}
	if in.Flow != "" {
		st, err := m.flows.State(in.Flow)
		if err != nil {
			return out, err
		}
		if in.Template == "" {
			in.Template = st.Start().Template
		}
		v := standsAt(st, in.Node)
		c := agentproto.FlowTriedCase{Flow: in.Flow, Name: st.Start().Name, Round: v.Round, AtMs: m.now().UnixMilli(), Now: true}
		c.Gives, c.Err = gives(rules.Rule(ctx, code, m.knows(ctx, st, v)))
		out.Cases = append(out.Cases, c)
		ids = append(ids, in.Flow)
	}
	if in.Template != "" {
		runs := m.flows.Flows()
		slices.SortFunc(runs, func(a, b agentproto.FlowSummary) int { return int(b.StartedAtMs - a.StartedAtMs) })
		for _, sum := range runs {
			if sum.Template == in.Template && !slices.Contains(ids, sum.ID) && len(ids) < triedRuns {
				ids = append(ids, sum.ID)
			}
		}
	}
	if len(ids) == 0 {
		if in.Template == "" && in.ProjectID == "" {
			return out, errors.New("A rule is tried on a run, or on the runs of a Workflow: say which.")
		}
		return out, nil // nothing was decided there yet
	}
	// What earlier decisions at the node were handed: those at the same place
	// of the node, else whatever a rule was handed there.
	type kept struct {
		agentproto.FlowTriedCase
		input string
	}
	var same, other []kept
	for _, id := range ids {
		st, err := m.flows.State(id)
		if err != nil {
			continue
		}
		recs, err := m.flows.Records(id, 0)
		if err != nil {
			continue
		}
		for _, r := range recs {
			f := r.Fact
			if r.Kind != agentproto.FlowRecordFact || f == nil || f.Input == "" {
				continue
			}
			v, ok := st.Visit(f.Visit)
			if !ok || v.Node != in.Node {
				continue
			}
			k := kept{FlowTriedCase: agentproto.FlowTriedCase{Flow: id, Name: st.Start().Name, Round: v.Round, AtMs: r.AtMs}, input: f.Input}
			if f.Cond != in.Cond {
				other = append(other, k)
				continue
			}
			if k.Was = f.Value; k.Was == "" {
				k.Was = strconv.FormatBool(f.OK)
			}
			same = append(same, k)
		}
	}
	if len(same) == 0 {
		same = other
	}
	slices.SortStableFunc(same, func(a, b kept) int { return int(b.AtMs - a.AtMs) })
	for _, k := range same {
		if len(out.Cases) >= triedCases || ctx.Err() != nil {
			break
		}
		var knows map[string]any
		if err := json.Unmarshal([]byte(k.input), &knows); err != nil {
			continue
		}
		c := k.FlowTriedCase
		c.Gives, c.Err = gives(rules.Rule(ctx, code, knows))
		out.Cases = append(out.Cases, c)
	}
	return out, ctx.Err()
}

// newestRun is the run of a Workflow that began last, "" for none.
func (m *Module) newestRun(template string) string {
	id, at := "", int64(-1)
	for _, sum := range m.flows.Flows() {
		if sum.Template == template && sum.StartedAtMs > at {
			id, at = sum.ID, sum.StartedAtMs
		}
	}
	return id
}

func (m *Module) tryScript(ctx context.Context, rules Rules, in agentproto.FlowTry) (agentproto.FlowTried, error) {
	var out agentproto.FlowTried
	node, known := agentproto.FlowNode{}, false
	if in.Flow == "" && in.Template != "" {
		// A script of a Workflow is tried where the Workflow ran last, as the
		// Workflow has it now.
		tpl, err := m.flows.Template(in.Template, 0)
		if err != nil {
			return out, err
		}
		if in.Flow = m.newestRun(tpl.ID); in.Flow == "" {
			return out, errors.New("A script is tried in the folder of a run, and this Workflow has not run yet. Run it once first.")
		}
		if err := m.flows.Own(&tpl.Drawing); err != nil {
			return out, err
		}
		node, known = tpl.Drawing.Node(in.Node)
	}
	if in.Flow == "" {
		return out, errors.New("A script is tried in the folder of a run: say which run.")
	}
	st, err := m.flows.State(in.Flow)
	if err != nil {
		return out, err
	}
	if !known {
		node, known = st.Graph().Node(in.Node)
	}
	if !known {
		node = agentproto.FlowNode{ID: in.Node, Kind: agentproto.FlowNodeScript, Name: in.Node}
	}
	if in.Script != nil {
		sc := *in.Script
		node.Kind, node.Script = agentproto.FlowNodeScript, &sc
	}
	if in.Fields != nil {
		node.Fields = in.Fields
	}
	if in.Exits != nil {
		node.Exits = in.Exits
	}
	sc, exits, err := scriptOf(node)
	if err != nil {
		return out, err
	}
	if err := rules.Check(sc.Code); err != nil {
		out.Failed = err.Error()
		return out, nil
	}
	// It is handed what a run hands it, read back as a run reads it.
	var knows map[string]any
	raw, err := json.Marshal(m.handed(ctx, st, node, standsAt(st, node.ID)))
	if err == nil {
		err = json.Unmarshal(raw, &knows)
	}
	if err != nil {
		return out, fmt.Errorf("What the script is handed cannot be written: %v", err)
	}
	h := &trialHost{scriptHost: scriptHost{m: m, id: in.Flow, node: node, grants: sc.Grants}}
	left, err := rules.Run(ctx, script.Job{Code: sc.Code, Knows: knows, Seed: "trial/" + in.Flow + "/" + node.ID, Now: m.now(), Host: h})
	out.Steps = h.shown()
	var f *script.Failure
	switch {
	case errors.As(err, &f):
		out.Failed = f.Why
		return out, nil
	case err != nil:
		return out, err
	}
	exit, problem := exitNamed(left.Exit, exits)
	if problem != "" {
		out.Failed = problem
		return out, nil
	}
	out.Exit, out.Text, out.Results, out.Log = exit, left.Text, left.Results, left.Log
	return out, nil
}

// trialHost does the calls of a script that is tried. What stays in the
// run's folder is done as in a run: commands, files, reading an address,
// reading the task. What reaches further or waits is left out and answers as
// if it had gone well: a question, a message, a comment, a session, a wait, a
// command that must run only once, and a request that changes something
// where it goes. Nothing is kept in the run.
type trialHost struct {
	scriptHost
	mu    sync.Mutex
	steps []agentproto.FlowStep
}

var _ script.Host = (*trialHost)(nil)

func (h *trialHost) Begin(_ context.Context, s script.Step) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.steps) >= trialCalls {
		return &script.Failure{Why: fmt.Sprintf("The trial ended after %d calls. Nothing waits in a trial, so a loop that waits for something runs on.", trialCalls)}
	}
	h.steps = append(h.steps, agentproto.FlowStep{N: s.N, Call: s.Call, Args: s.Args, AtMs: h.m.now().UnixMilli()})
	return nil
}

func (h *trialHost) End(_ context.Context, s script.Step) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	done := 0
	for i := range h.steps {
		done = max(done, h.steps[i].Done)
	}
	for i := range h.steps {
		if h.steps[i].N == s.N {
			h.steps[i].Ended, h.steps[i].Result, h.steps[i].Err = true, s.Result, s.Err
			h.steps[i].Done, h.steps[i].EndedMs = done+1, h.m.now().UnixMilli()
		}
	}
	return nil
}

// leave marks a call as left out.
func (h *trialHost) leave(n int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for i := range h.steps {
		if h.steps[i].N == n {
			h.steps[i].Left = true
		}
	}
}

// shown are the calls of the trial as a run shows its steps.
func (h *trialHost) shown() []agentproto.FlowStep {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := slices.Clone(h.steps)
	for i := range out {
		for _, text := range []*string{&out[i].Args, &out[i].Result} {
			if len(*text) > maxGives {
				*text, out[i].Cut = cut(*text, maxGives), true
			}
		}
	}
	return out
}

func (h *trialHost) Do(ctx context.Context, s script.Step, _ bool) (json.RawMessage, error) {
	var args []json.RawMessage
	if err := json.Unmarshal([]byte(s.Args), &args); err != nil {
		return nil, errors.New("What the call was given cannot be read.")
	}
	left := func(answer any) (json.RawMessage, error) {
		h.leave(s.N)
		return json.Marshal(answer)
	}
	switch s.Call {
	case script.CallWait:
		return left(nil)
	case script.CallAsk:
		_, answers, err := askOf(args)
		if err != nil {
			return nil, err
		}
		return left(map[string]any{"answer": answers[0].ID, "text": "", "yes": answers[0].ID == agentproto.FlowExitOK})
	case script.CallTell:
		if _, err := h.messageOf(args); err != nil {
			return nil, err
		}
		return left(nil)
	case script.CallAgent:
		ask, err := h.sessionOf(ctx, args)
		if err != nil {
			return nil, err
		}
		if ask.Judge {
			return left(map[string]any{"done": true, "holds": true, "findings": []any{}, "text": "", "session": ""})
		}
		return left(map[string]any{"done": true, "text": "", "session": ""})
	case script.CallTask:
		comment, err := h.commentOf(args)
		if err != nil {
			return nil, err
		}
		if comment != "" {
			h.leave(s.N)
		}
		task, err := h.readTask(ctx, "", "")
		if err != nil {
			return nil, err
		}
		return json.Marshal(task)
	case script.CallRun:
		_, once, err := h.commandOf(args)
		if err != nil {
			return nil, err
		}
		if once {
			return left(map[string]any{"ok": true, "output": "", "error": "", "ms": 0})
		}
	case script.CallFetch:
		ask, err := h.requestOf(args)
		if err != nil {
			return nil, err
		}
		if ask.changes() {
			return left(map[string]any{"status": 200, "ok": true, "headers": map[string]string{}, "text": ""})
		}
	}
	return h.scriptHost.Do(ctx, s, false)
}
