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

// flowCodeGuide is what an agent reads before it writes a rule or a script. It
// is an answer of the tool and not part of its description, so a chat that
// writes none carries nothing for it.
const flowCodeGuide = "Conditions, rules, and scripts of a Workflow\n\n" + flowConditionGuide + "\n\n" + flowScriptGuide + `

TRY IT FIRST. Action try, with the node it stands at or is to stand at:
- with rule (and where: rule, needed, or the index among holds): what it gives over what the run knows now, and over what earlier decisions at that node were handed, beside what was decided then.
- with script: one run in the run's folder; with a workflow in place of a run, in the folder of the run of that Workflow that began last. What stays in the folder is done. A question, a message, a comment, a session, a wait, a command with once, and a request that changes something are left out and answer as if they had gone well. A script with grants is tried when the person asked for it (said), or after their yes in the run.

A NODE OF THE PERSON'S OWN is a script kept under a name for every Workflow: action save_node with kind {id, name, about, mark, fields: [{id, label, kind, options, default}], script, exits: [{id, name}]}. A node uses it with own: its id, and fields. find lists them, read with own shows one.
- about is one short line the menu of kinds shows beside the name. mark is the small picture of its nodes, one of: code, bolt, tag, box, doc, globe, link, key, bell, clock, flask, send.
- A field is what whoever uses a node of the kind fills in; the script reads it as the string flow.fields.<id>. kind is text (one line, also when left out), lines, choice (options says what can be chosen), or switch ("true" when on, empty when off). default is what it holds at first.
- Saving a kind again with its id makes its next version. A Workflow takes the new version the next time it is saved; a run keeps the one it began with.`

// flowConditionGuide says how conditions and rules are written, to an agent
// and to the model that changes a drawing (flow_draw.go).
const flowConditionGuide = `A CONDITION is what a node holds on (holds, all of them), or is needed on (needed). Kong judges each itself. words says it to the person. Kinds:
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
It reads: round (number), wanted (text), item (the entry of an each), files (the paths the run changed, each a string), changes ([{path, added, removed, new}], the same files with how many lines came and went, new files counted too), findings ([{text, where, node, by_user}]), nodes (by node id: {text, exit, and its named results}).
Where it stands, as a condition {kind: "rule", words, rule}:
- needed: true or false. The node is passed over when it is false.
- among holds: true or false.
- rule of a branch: the id of one of its exits; true picks the first, false the last.
- rule of an each: a list. The body runs once for each entry.
words is the sentence the rule was written from. The person reads that, and the code stands under it.
THE RULE DECIDES EXACTLY WHAT THE WORDS SAY, every part of them. What the words name is named in the code: a rule about some files looks at the paths, and one that only counts files does not say which they are. Think of the run that changed no file: every() of an empty list is true.
Words and their rules, as examples:
- "only documentation changed", exits docs and code: files.length > 0 && files.every(f => /\.(md|mdx|txt|rst|adoc)$/i.test(f) || /(^|\/)docs?\//i.test(f)) ? "docs" : "code"
- "each changed style sheet", an each: files.filter(f => /\.(css|scss|sass|less)$/i.test(f))
- "more than 80 lines of Go changed": changes.filter(c => c.path.endsWith(".go")).reduce((n, c) => n + c.added + c.removed, 0) > 80
- "it came back twice or more", true or false: round >= 3 (round is 1 the first time, 2 after it came back once)
- "the tests failed", a node tests that ran before: nodes.tests.exit === "no"
wanted is the text of what was asked for, and the text of a node is what its agent wrote: neither is searched for the words of the rule.

WHAT NO RULE CAN TELL. A rule sees round, wanted, item, files, changes, findings and nodes, and nothing else. It does not see what stands in a file, how long something took, or whether something is good, right, finished or risky. Never write a rule that only looks as if it did. A review judges how good something is, and a script or a command measures.`

// flowScriptGuide says the same of scripts.
const flowScriptGuide = `A SCRIPT is the body of an async function, in a node of the kind script: script {words, code, grants}. It is given flow and kong and returns {exit, text, results}.
exit: "" for the way that holds, "no" for the one that does not, or the id of one of the node's exits. text: a few lines for the next node. results: named texts later nodes read.
flow: round, wanted, item, files, changes, findings, nodes as above, before (what the node before it wrote, a text, "" when it wrote none), fields (of a node of the person's own kind), address (where calls from outside to this run come in, when a node listens for one), and since (the commit the folder stood at when the run began, "" when there is none).
kong, every call awaited:
- kong.run(command, {once}) gives {ok, output, error, ms}. It runs in the run's folder. once is for a command that must not happen twice, such as a release: a trial leaves it out. Never for one that tests, builds, or looks.
- kong.files.read(path), kong.files.write(path, text), kong.files.list(path), kong.files.exists(path). Inside the run's folder.
- kong.fetch(address, {method, headers, body}) gives {status, ok, headers, text}.
- kong.task({comment}) gives the run's task: {name, title, description, stage, state, labels, items, comments}. A comment is written first.
- kong.agent(work) or kong.agent({work, name, agent, model, effort, computer, judge, same}) starts a session and waits for it, however long. It gives {done, text, results, session}; for a judge {done, holds, findings, text}; {done: false, why, text} when the session did not finish.
- kong.ask(question, answers) asks the person and gives {answer, text, yes}. answers are words or {id, name}; left out, yes and no.
- kong.tell(text) is a message to the person.
- kong.devices() gives [{id, name, online, this}].
- kong.wait(ms), kong.now().
console.log goes to the node's log. URL is there, and nothing else of a browser or of Node: no network, file, or timer but these.

THE SCRIPT DOES FOR REAL WHAT THE WORDS SAY, every part of them, and measures the thing they name, not something near it. Lines are lines, not files.
These are ways to read what a script may need. Take the one the words ask for, and leave the others out.
- flow.files holds the paths the run changed, and flow.changes how many lines came and went in each, new files too. No command and no grant is needed for either.
- A command starts at the top of the run's folder, so a folder in it has ./ before it, such as go build ./ui for the package of ui/list.go.
- Only when the words ask what stands in the added lines: git does not show a file it does not know yet, so a new one is read:
  const added = [];
  for (const c of flow.changes) {
    if (c.new) { added.push(...(await kong.files.read(c.path)).split("\n")); continue; }
    const d = await kong.run("git diff --unified=0 " + flow.since + " -- " + JSON.stringify(c.path));
    if (!d.ok) return {exit: "no", text: d.error || d.output};
    added.push(...d.output.split("\n").filter(l => l.startsWith("+") && !l.startsWith("+++")).map(l => l.slice(1)));
  }
  Its grants are files and the command "git diff --unified=0 *".
- When a command it needs did not end well, or an answer cannot be read, it returns {exit: "no", text: why}. It never counts that as good.
- text says the outcome with its numbers, in the language of the words.

WHAT NO SCRIPT CAN DO: tell by itself whether something is good or right. It can ask a judge with kong.agent({work, judge: true}).

GRANTS. What a script may use is granted to its node, in script.grants: commands (each by its exact text, by a beginning that ends in *, or "*"), files (true), addresses (hosts, "*.name", or "*"), task (true), sessions (computers by name, "this", or "*"), tell (true). A call without its grant fails and says what to grant. Grant what the script needs and no more: the person reads the list.
A script an agent puts into a run runs only after the person's yes when it has any grant. A node of the person's own kind an agent puts in always asks.
A loop that looks again waits first with kong.wait: more than 600 calls within a minute end the script. There is no limit on how long it runs.`

func (c flowCall) guide() (any, error) {
	return map[string]string{"guide": flowDrawingGuide + "\n\n" + flowCodeGuide}, nil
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
		if err := engine.CheckScript(k.Script.Code, true); err != nil {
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
	Cases []flowCaseShown `json:"cases,omitempty"`
	// Picks says which files of the project a rule looks at.
	Picks   *agentproto.FlowPicks `json:"picks,omitempty"`
	Exit    string                `json:"exit,omitempty"`
	Text    string                `json:"text,omitempty"`
	Results map[string]string     `json:"results,omitempty"`
	Log     string                `json:"log,omitempty"`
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
		if in.Template = tpl.ID; tpl.Project != nil {
			in.ProjectID = tpl.Project.ID
		}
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
		if at := st.Start().Project; at != nil && at.Device == "" {
			in.ProjectID = at.ID
		}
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
	if in.Rule != "" {
		tried.Picks = c.flowPicks(c.ctx, in.ProjectID, in.Rule)
	}
	out := flowTriedShown{Picks: tried.Picks, Exit: tried.Exit, Text: tried.Text, Results: tried.Results, Log: tried.Log, Failed: tried.Failed}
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
