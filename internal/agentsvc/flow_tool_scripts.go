//go:build !ios && !android

package agentsvc

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/flow"
)

// Rules and scripts in the flow tool (docs/specs/workflows.md 3.6, 9): how
// they are written, trying one before it is put in, and the nodes of the
// user's own.

// flowGuide is what an agent reads before it writes a rule or a script. It
// is an answer of the tool and not part of its description, so a chat that
// writes none carries nothing for it.
const flowGuide = `Conditions, rules, and scripts of a Workflow

A CONDITION is what a node holds on (holds, all of them), or is needed on (needed). Kong judges each itself. words says it to the person. Kinds:
- command: command ends well in the run's folder. once: never run a second time by itself.
- items: every item of the task or the plan is ticked.
- request: request is checks (green), approved, or merged, for the pull or merge request of the run's branch.
- files: files are patterns, how is exist, changed, or untouched.
- time: after_ms since the node was entered, or at_ms.
- event: something happened. sense says what, shows is a regular expression that has to match it. One of these for sense:
  - {type: "kong_event", events: [session_finished, session_failed, session_waiting, device_online, device_offline], session, project, device}. A session or a computer that is named holds at once when it stands like that already; without a name it has to happen while the node waits.
  - {type: "webhook"}: a request to the run's own address, which read shows as hook and the nodes before are told. One that comes early waits for the node; each is taken once.
  - {type: "watch", url, in_browser, every_minutes, pattern} or {type: "watch", app, app_account, app_tool, app_input}: a page, or what an app answers, such as a mailbox. With shows it holds once that matches, else when something changed. pattern keeps only the parts worth comparing. in_browser and app use what is the person's: put in by an agent, they need the person's yes.
  What it brought is left for the nodes after it as text and as the result heard.
- rule: see below.
A node of the kind wait or check has conditions and no work. A wait goes on when they hold.

A RULE is one JavaScript expression. It reads and answers, and reaches nothing.
It reads: round (number), wanted (text), item (the entry of an each), files (the paths the run changed), findings ([{text, where, node, by_user}]), nodes (by node id: {text, exit, and its named results}).
Where it stands, as a condition {kind: "rule", words, rule}:
- needed: true or false. The node is passed over when it is false.
- among holds: true or false.
- rule of a branch: the id of one of its exits; true picks the first, false the last.
- rule of an each: a list. The body runs once for each entry.
words is the sentence the rule was written from. The person reads that, and the code stands under it.

A SCRIPT is the body of an async function, in a node of the kind script: script {words, code, grants}. It is given flow and kong and returns {exit, text, results}.
exit: "" for the way that holds, "no" for the one that does not, or the id of one of the node's exits. text: a few lines for the next node. results: named texts later nodes read.
flow: round, wanted, item, files, findings, nodes as above, fields (of a node of the person's own kind), and address (where calls from outside to this run come in, when a node listens for one).
kong, every call awaited:
- kong.run(command, {once}) gives {ok, output, error, ms}. It runs in the run's folder. once: never run a second time by itself.
- kong.files.read(path), kong.files.write(path, text), kong.files.list(path), kong.files.exists(path). Inside the run's folder.
- kong.fetch(address, {method, headers, body}) gives {status, ok, headers, text}.
- kong.task({comment}) gives the run's task: {name, title, description, stage, state, labels, items, comments}. A comment is written first.
- kong.agent(work) or kong.agent({work, name, agent, model, effort, computer, judge, same}) starts a session and waits for it, however long. It gives {done, text, results, session}; for a judge {done, holds, findings, text}; {done: false, why, text} when the session did not finish.
- kong.ask(question, answers) asks the person and gives {answer, text, yes}. answers are words or {id, name}; left out, yes and no.
- kong.tell(text) is a message to the person.
- kong.devices() gives [{id, name, online, this}].
- kong.wait(ms), kong.now().
console.log goes to the node's log. There is no network, file, or timer but these.

GRANTS. What a script may use is granted to its node, in script.grants: commands (each by its exact text, by a beginning that ends in *, or "*"), files (true), addresses (hosts, "*.name", or "*"), task (true), sessions (computers by name, "this", or "*"), tell (true). A call without its grant fails and says what to grant. Grant what the script needs and no more: the person reads the list.
A script an agent puts into a run runs only after the person's yes when it has any grant. A node of the person's own kind an agent puts in always asks.
A loop that looks again waits first with kong.wait: more than 600 calls within a minute end the script. There is no limit on how long it runs.

TRY IT FIRST. Action try, with the node it stands at or is to stand at:
- with rule (and where: rule, needed, or the index among holds): what it gives over what the run knows now, and over what earlier decisions at that node were handed, beside what was decided then.
- with script: one run in the run's folder; with a workflow in place of a run, in the folder of the run of that Workflow that began last. What stays in the folder is done. A question, a message, a comment, a session, a wait, a command with once, and a request that changes something are left out and answer as if they had gone well. A script with grants is tried when the person asked for it (said), or after their yes in the run.

A NODE OF THE PERSON'S OWN is a script kept under a name for every Workflow: action save_node with kind {id, name, about, mark, fields: [{id, label, kind, options, default}], script, exits: [{id, name}]}. A node uses it with own: its id, and fields. find lists them, read with own shows one.
- about is one short line the menu of kinds shows beside the name. mark is the small picture of its nodes, one of: code, bolt, tag, box, doc, globe, link, key, bell, clock, flask, send.
- A field is what whoever uses a node of the kind fills in; the script reads it as the string flow.fields.<id>. kind is text (one line, also when left out), lines, choice (options says what can be chosen), or switch ("true" when on, empty when off). default is what it holds at first.
- Saving a kind again with its id makes its next version. A Workflow takes the new version the next time it is saved; a run keeps the one it began with.`

func (c flowCall) guide() (any, error) {
	return map[string]string{"guide": flowGuide}, nil
}

// flowKindShown is a node of the user's own in a list.
type flowKindShown struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	About  string   `json:"about,omitempty"`
	Fields []string `json:"fields,omitempty"`
	Exits  []string `json:"exits,omitempty"`
	// Computer keeps it, when that is another one.
	Computer string `json:"computer,omitempty"`
}

func kindShown(k agentproto.FlowKind) flowKindShown {
	out := flowKindShown{ID: k.ID, Name: k.Name, About: k.About}
	for _, f := range k.Fields {
		out.Fields = append(out.Fields, f.ID)
	}
	for _, e := range k.Exits {
		out.Exits = append(out.Exits, e.ID)
	}
	return out
}

// kind finds a node of the user's own by its ID or its name.
func (c flowCall) kind(text string) (agentproto.FlowKind, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return agentproto.FlowKind{}, errors.New("say which node of the person's own, by its id or its name. Action find lists them")
	}
	all := c.sched.flows.mod.Kinds()
	var found []agentproto.FlowKind
	for _, k := range all {
		if k.ID == text {
			return k, nil
		}
		if strings.EqualFold(k.Name, text) {
			found = append(found, k)
		}
	}
	switch len(found) {
	case 0:
		return agentproto.FlowKind{}, fmt.Errorf("there is no node of the person's own %q. Action find lists them", text)
	case 1:
		return found[0], nil
	}
	return agentproto.FlowKind{}, fmt.Errorf("%d nodes of the person's own are called %q. Name it by its id", len(found), text)
}

// SaveFlowKind keeps a node of the user's own, once its script can be read.
func (s *Service) SaveFlowKind(k agentproto.FlowKind) (agentproto.FlowKind, error) {
	mod, engine := s.sched.flows.mod, s.FlowEngine()
	if mod == nil || engine == nil {
		return k, errors.New("Workflows are not running on this computer")
	}
	if strings.TrimSpace(k.Script.Code) != "" {
		if err := engine.CheckScript(k.Script.Code); err != nil {
			return k, fmt.Errorf("%w: %s", flow.ErrRefused, err.Error())
		}
	}
	return mod.SaveKind(k)
}

// saveNode keeps a node of the user's own: a new one, or the next version of
// the one it names.
func (c flowCall) saveNode() (any, error) {
	if c.inNode() {
		return nil, fmt.Errorf("%w: this chat does a node of a run. It changes its run with action change", ErrCapabilityDenied)
	}
	if _, err := c.quote("save a node of their own"); err != nil {
		return nil, err
	}
	if c.in.Kind == nil {
		return nil, errors.New("give the node in kind: {name, about, mark, fields, script: {words, code, grants}, exits}. Action guide says how a script is written")
	}
	k := *c.in.Kind
	if id := strings.TrimSpace(k.ID); id != "" {
		old, err := c.kind(id)
		if err != nil {
			return nil, fmt.Errorf("%w. Leave the id out for a new one", err)
		}
		k.ID = old.ID
	}
	saved, err := c.SaveFlowKind(k)
	if err != nil {
		return nil, err
	}
	return struct {
		flowKindShown
		Version int `json:"version"`
	}{kindShown(saved), saved.Version}, nil
}

// deleteNode takes a node of the user's own out of the menu. The runs and
// the Workflows that use it keep their copy.
func (c flowCall) deleteNode() (any, error) {
	if c.inNode() {
		return nil, fmt.Errorf("%w: this chat does a node of a run. It changes its run with action change", ErrCapabilityDenied)
	}
	if _, err := c.quote("delete a node of their own"); err != nil {
		return nil, err
	}
	k, err := c.kind(c.in.Own)
	if err != nil {
		return nil, err
	}
	if err := c.sched.flows.mod.DeleteKind(k.ID); err != nil {
		return nil, err
	}
	return map[string]string{"deleted": k.ID, "note": "Runs and Workflows that use it keep their copy."}, nil
}

// flowCaseShown is one time a rule was tried on, as an agent reads it.
type flowCaseShown struct {
	Run   string `json:"run,omitempty"`
	Name  string `json:"name,omitempty"`
	Round int    `json:"round,omitempty"`
	Now   bool   `json:"now,omitempty"`
	Gives string `json:"gives,omitempty"`
	Error string `json:"error,omitempty"`
	Was   string `json:"was,omitempty"`
}

// flowTriedShown is a trial as an agent reads it.
type flowTriedShown struct {
	Cases   []flowCaseShown   `json:"cases,omitempty"`
	Exit    string            `json:"exit,omitempty"`
	Text    string            `json:"text,omitempty"`
	Results map[string]string `json:"results,omitempty"`
	Log     string            `json:"log,omitempty"`
	// Steps are the calls of the script, each as "call args -> result".
	Steps  []string `json:"steps,omitempty"`
	Failed string   `json:"failed,omitempty"`
	Note   string   `json:"note,omitempty"`
}

// condOf is where a rule stands at its node, from the word an agent gives:
// rule, needed, or the index among what the node holds on. Without a word it
// is the place the node has a rule at.
func condOf(where string, n agentproto.FlowNode) (int, error) {
	switch where = strings.TrimSpace(where); where {
	case "rule":
		return agentproto.FlowCondRule, nil
	case "needed":
		return agentproto.FlowCondNeeded, nil
	case "":
		switch {
		case n.Kind == agentproto.FlowNodeBranch || n.Kind == agentproto.FlowNodeEach:
			return agentproto.FlowCondRule, nil
		case n.Needed != nil && n.Needed.Kind == agentproto.FlowFactRule:
			return agentproto.FlowCondNeeded, nil
		}
		for i, c := range n.Holds {
			if c.Kind == agentproto.FlowFactRule {
				return i, nil
			}
		}
		return agentproto.FlowCondRule, nil
	}
	i, err := strconv.Atoi(where)
	if err != nil || i < 0 {
		return 0, errors.New("where is rule, needed, or the index among what the node holds on")
	}
	return i, nil
}

// try says what a rule or a script would do, without changing a run.
func (c flowCall) try() (any, error) {
	in := agentproto.FlowTry{Node: strings.TrimSpace(c.in.Node), Rule: strings.TrimSpace(c.in.Rule), Script: c.in.Script, Fields: c.in.Fields}
	if in.Node == "" {
		return nil, errors.New("say which node the rule or the script stands at, or is to stand at, in node")
	}
	var node agentproto.FlowNode
	var st *flow.State
	if strings.TrimSpace(c.in.Workflow) != "" && strings.TrimSpace(c.in.Run) == "" {
		tpl, err := c.template(c.in.Workflow)
		if err != nil {
			return nil, err
		}
		in.Template = tpl.ID
		if id, err := nodeCalled(tpl.Drawing, in.Node); err == nil {
			in.Node = id
			node, _ = tpl.Drawing.Node(id)
		}
	} else {
		id, err := c.meant()
		if err != nil {
			return nil, err
		}
		if err := c.ownRun(id); err != nil {
			return nil, err
		}
		if st, err = c.sched.flows.mod.State(id); err != nil {
			return nil, err
		}
		in.Flow = id
		if id, err := nodeCalled(st.Drawing(), in.Node); err == nil {
			in.Node = id
			node, _ = st.Drawing().Node(id)
		}
	}
	if in.Rule != "" {
		cond, err := condOf(c.in.Where, node)
		if err != nil {
			return nil, err
		}
		in.Cond = cond
	} else {
		// Kong runs a script that may use something only with the user's
		// yes. A trial runs it too.
		tried := node
		tried.Kind = agentproto.FlowNodeScript
		if in.Script != nil {
			tried.Script = in.Script
		}
		if in.Fields != nil {
			tried.Fields = in.Fields
		}
		trusted := flow.ScriptKey(tried) == "" || st != nil && st.ScriptTrusted(tried)
		if c.caller != nil && !trusted {
			if _, err := c.quote("try a script that may use more than its own head"); err != nil {
				return nil, err
			}
		}
	}
	tried, err := c.engine.Try(c.ctx, in)
	if err != nil {
		return nil, err
	}
	out := flowTriedShown{Exit: tried.Exit, Text: tried.Text, Results: tried.Results, Log: tried.Log, Failed: tried.Failed}
	earlier := 0
	for _, t := range tried.Cases {
		out.Cases = append(out.Cases, flowCaseShown{Run: t.Flow, Name: t.Name, Round: t.Round, Now: t.Now, Gives: t.Gives, Error: t.Err, Was: t.Was})
		if !t.Now {
			earlier++
		}
	}
	left := false
	for _, s := range tried.Steps {
		line := s.Call + " " + s.Args
		switch {
		case s.Err != "":
			line += " !! " + s.Err
		case s.Left:
			line += " (left out) -> " + s.Result
			left = true
		case s.Ended:
			line += " -> " + s.Result
		}
		out.Steps = append(out.Steps, line)
	}
	switch {
	case in.Rule != "" && earlier == 0:
		out.Note = "No earlier decision at this node is kept, so there is nothing to hold the rule against."
	case left:
		out.Note = "Calls marked (left out) reach further than the run's folder, or wait. The trial answered them as if they had gone well. What the script wrote into the folder is there."
	}
	return out, nil
}
