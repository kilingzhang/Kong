//go:build !ios && !android

package ctrlmcp

import (
	"encoding/json"

	"kong/internal/agentproto"
)

// ToolFlow works with Workflows and their runs (docs/specs/workflows.md 9).
// It is one tool with an action, so that a chat which never touches one
// carries little for it. `kong flow <action>` is the same.
const ToolFlow = agentproto.CtrlMCPToolFlow

// schemaFlowWire is a wire between two nodes.
const schemaFlowWire = `{"type":"object","properties":{"id":{"type":"string"},"from":{"type":"string"},"exit":{"type":"string","description":"ok, no, stuck, or an exit the node names."},"to":{"type":"string"},"why":{"type":"string","description":"What this way back is for, when the exit has several."},"default":{"type":"boolean"}},"required":["from","exit","to"]}`

// schemaFlowNode is a node with the fields one mostly has. They are named one
// by one: a model that is told of an object without fields writes one, {}.
const schemaFlowNode = schemaFlowNodeFields + `,"required":["id","kind","name"]}`

// schemaFlowNodeChange is a node in a change, which may say only what is to be
// different.
const schemaFlowNodeChange = schemaFlowNodeFields + `,"required":["id"]}`

const schemaFlowNodeFields = `{"type":"object","properties":{"id":{"type":"string","description":"A short word the wires use."},"kind":{"type":"string","enum":["start","agent","check","review","ask","wait","branch","join","each","script","end"]},"name":{"type":"string","description":"What the person reads on the canvas: two or three words."},"work":{"type":"string","description":"agent: the piece of work. review: what it judges. ask: the question."},"who":{"type":"object","properties":{"same":{"type":"string"},"agent":{"type":"string"},"model":{"type":"string"},"effort":{"type":"string"},"computer":{"type":"string"},"hive":{"type":"array","items":{"type":"object","properties":{"agent":{"type":"string"},"model":{"type":"string"},"effort":{"type":"string"},"computer":{"type":"string"}}}},"names":{"type":"array","items":{"type":"string"}}}},"holds":{"type":"array","items":` + schemaFlowFact + `},"needed":` + schemaFlowFact + `,"reaches":{"type":"boolean"},"exits":{"type":"array","items":{"type":"object","properties":{"id":{"type":"string"},"name":{"type":"string"}},"required":["id","name"]}},"rule":` + schemaFlowFact + `,"script":{"type":"object","properties":{"words":{"type":"string"},"code":{"type":"string"},"grants":{"type":"object"}}},"own":{"type":"string"},"fields":{"type":"object","additionalProperties":{"type":"string"}},"body":{"type":"object","description":"each: {nodes, wires} done for every entry."}}`

// schemaFlowFact is a fact a node holds on, is needed by, or picks a way by.
const schemaFlowFact = `{"type":"object","properties":{"kind":{"type":"string","description":"command, rule, or one that action guide names."},"words":{"type":"string","description":"The fact as the person reads it."},"command":{"type":"string"},"rule":{"type":"string"}},"required":["kind"]}`

var schemaFlow = json.RawMessage(`{"type":"object","properties":{` +
	`"action":{"type":"string","enum":["find","read","start","change","guide","try","pause","resume","back","again","pass","skip","give","end","answer","restore","limit","done","stuck","verdict","save_template","delete_template","decline","make_tasks","save_node","delete_node"],"description":"find: the Workflows and the runs that are not over, on all of the person's computers. What is on another one says so in computer.\nread: one run, or one Workflow, with its nodes and wires. A run lists under differs_from_workflow the nodes that were added, left out, or changed in it, by whom, and why. Where one has runs, that many runs of the Workflow did the same and Kong offers the person to write it into the Workflow: tell them, then save_template with run and node on their yes, decline on their no.\nstart: run a Workflow, when the person asked for it.\nchange: fit the nodes and wires of a run to the work with ops, and the reason in text. With workflow in place of run it changes that Workflow, as save_template does.\nguide: how a drawing, a rule, and a script are written, with an example. Read it before you write one.\ntry: what a rule or a script would do, before it is put in. It changes no run.\npause: stop the whole run where it is.\nresume: let a paused run go on.\nend: end the whole run.\nback: send it back to a node, going on from what is there, or starting over. A node that was just added where the run has been already is reached that way too.\nagain: run one node once more.\npass: count a node as passed.\nskip: pass a node over.\ngive: have another agent, or an agent on another computer, do a node from now on, named in who. When the run stands at the node, the session that does it is taken off it and a new one goes on from what is there. Use it too when a node waits for a computer that is off.\nanswer: what the person answered to a node that asks. read says in in_words what can be answered.\nrestore: put a node back to what the run began with: one that was left out comes back, one that was added goes, one that was changed is as it was.\nlimit: at how many tokens the run pauses and asks the person, with tokens; 0 takes the limit away. A run has none unless they want one. read shows what it used, by node and round.\ndone: your node is finished. Only the session of a node says this.\nstuck: your node cannot be done this way. Only the session of a node says this.\nverdict: what you found as the judge of a node. Only the session of a node says this.\nsave_template: keep a Workflow under a name. With run and node: put what that run did to that node into the Workflow it began as, from now on; of a Workflow that comes with Kong that is the own version of the run's project. With project_id: that project's own version of workflow, which runs there in its place, or without workflow a Workflow of that project alone. With everywhere: the version of workflow for all projects. With ops and workflow: that Workflow with these changes, as its next version; when it comes with Kong, give project_id or everywhere too.\ndelete_template: take a Workflow of the person's own out of the list.\ndecline: the person does not want what run did to node in the Workflow. Kong offers it no more.\nmake_tasks: keep findings of the run as tasks of their own, named in pick by their keys: what is worth doing and not in this run. The run settles them no more.\nsave_node: keep a script under a name, as a node of the person's own for every Workflow.\ndelete_node: take a node of the person's own out of the menu."},` +
	`"run":{"type":"string","description":"Which run, by its id. Leave out for the run this chat belongs to."},` +
	`"computer":{"type":"string","description":"The computer that has the run, Workflow, or node of the person's own, as find names it; left out for this one and for the runs of this chat. start: the computer the run starts on, with project_id a project of that one; left out, the computer of the project."},` +
	`"workflow":{"type":"string","description":"A Workflow, by its id or name. read, start, save_template, delete_template; try: a rule on the runs of this Workflow, or a script where it ran last."},` +
	`"query":{"type":"string","description":"find: words."},` +
	`"over":{"type":"boolean","description":"find: runs that are over too."},` +
	`"name":{"type":"string","description":"start: what the run is called. save_template: the Workflow's name."},` +
	`"about":{"type":"string","description":"save_template: one line on what it is for."},` +
	`"wanted":{"type":"string","description":"start: what the work is to reach, in the person's words."},` +
	`"task":{"type":"string","description":"start: the task the run is for, by its name such as T-128 dev-remote. Left out: this chat, and the task it works on."},` +
	`"project_id":{"type":"string","description":"start: the project it works in, on any computer; this chat's by default. save_template: the project the Workflow is for."},` +
	`"everywhere":{"type":"boolean","description":"save_template with workflow: it counts in every project from now on. Of a Workflow that comes with Kong that is a version that runs in its place."},` +
	`"folder":{"type":"string","enum":["own","project"],"description":"start: own is a worktree of the run's own, which a project with Git gets by default; project is the project's folder."},` +
	`"grants_ok":{"type":"boolean","description":"start: the person agreed to what the scripts of a Workflow from another computer may use. The first try says what that is."},` +
	`"yes":{"type":"array","items":{"type":"string"},"description":"start, answer: ids of nodes that reach others or cannot be undone, which the person said yes to already, such as the merge when they said to accept and merge."},` +
	`"node":{"type":"string","description":"back, again, pass, skip, give, answer, restore: the node, by its id or name. save_template with run, decline: the node whose change goes into the Workflow, or is not wanted there. try: the node the rule or script stands at, or is to stand at."},` +
	`"stage":{"type":"string","description":"back, in place of node: a stage of the run's task. The run goes back to its first node of that stage."},` +
	`"start_over":{"type":"boolean","description":"back: put the folder back to how it was when the node first began (of a node beside others, only its own work), with a fresh session. What that drops is kept. Only when the person asked for it."},` +
	`"tokens":{"type":"integer","description":"limit: the number of tokens, more than the run has used."},` +
	`"exit":{"type":"string","description":"answer: the exit the person chose: ok or no, or one the node names. When read shows answers, the question takes only those."},` +
	`"text":{"type":"string","description":"change: the reason. back: what has to change, as the finding the node gets. pass, skip, give, pause, end: why. done: a few lines for the next node. save_template: what this version changes, as a short line for the person. stuck: why it cannot be done this way. verdict: the reason in a line."},` +
	`"said":{"type":"string","description":"The person's own words that ask for this, exactly as they wrote them in this chat. Needed for start, pause, resume, back, again, pass, skip, give, end, answer, restore, limit, save_template, delete_template, decline, save_node, delete_node, to try a script that has grants the person has not said yes to, and for a change that leaves out a node the person put into the run themselves."},` +
	`"ops":{"type":"array","items":{"type":"object","properties":{"op":{"type":"string","enum":["add","set","remove","off","on","wire","unwire"]},"id":{"type":"string"},"node":` + schemaFlowNodeChange + `,"wire":` + schemaFlowWire + `},"required":["op"]},"description":"change, save_template with workflow. add a node {id, kind, name, work, holds, needed, who, reaches, exits, rule, script, own, fields}; set {id} with the fields that change: what you leave out stays, null takes a field away, and a list comes whole; remove, off, on a node by id; wire {from, exit, to, why} connects an exit (ok, no, stuck, or a named one) to a node; unwire by id. Kinds: agent, check, review, ask, wait, branch, join, each, script, end. holds is a list of {kind: command, command} and the like. who is {agent, model, effort, computer} for the agent that does the node and the computer it runs on, the run's own by default, or {same: id} to go on in the chat of an earlier node; for an agent node, hive in it lists the agents that do it together with that one, which leads them: [{agent, model, effort, computer}, {}], where {} is one more of the leading agent and {agent: run} the run's own where another one leads; names are what the person calls them, the lead first, and Kong gives them when left out. For rule, script, own, and fields see action guide."},` +
	`"who":{"type":"object","properties":{"agent":{"type":"string"},"model":{"type":"string"},"effort":{"type":"string"},"computer":{"type":"string","description":"One of the person's computers, by its name."}},"description":"give: who does the node from now on. What is left out stays as it is."},` +
	`"drawing":{"type":"object","properties":{"nodes":{"type":"array","items":` + schemaFlowNode + `},"wires":{"type":"array","items":` + schemaFlowWire + `}},"required":["nodes","wires"],"description":"save_template: the whole Workflow, each node as in ops, with one start and an end. Action guide shows one. Left out, the drawing of run is taken."},` +
	`"results":{"type":"object","additionalProperties":{"type":"string"},"description":"done: named results later nodes use, such as the branch or the address of a pull request."},` +
	`"rule":{"type":"string","description":"try: the rule, a JavaScript expression."},` +
	`"where":{"type":"string","description":"try: where the rule stands at its node: rule (a branch or an each), needed, or the index among holds. Left out, where the node has a rule."},` +
	`"script":{"type":"object","description":"try: the script {code, grants}. Left out, the node's own."},` +
	`"fields":{"type":"object","additionalProperties":{"type":"string"},"description":"try: the fields a script of the person's own kind is handed."},` +
	`"own":{"type":"string","description":"read, delete_node: a node of the person's own, by its id or name."},` +
	`"kind":{"type":"object","description":"save_node: {id, name, about, mark, fields, script, exits}. Without an id it is a new one."},` +
	`"version":{"type":"integer","description":"read: an earlier version of a Workflow of the person's own, as it was; read lists them under versions. save_template with workflow: bring that version back as the next version."},` +
	`"short":{"type":"string","description":"done, verdict: one plain sentence for the person, in their language, without file names or technical words. Kong says when a node needs it."},` +
	`"items":{"type":"array","items":{"type":"object","properties":{"text":{"type":"string"},"proof":{"type":"string","description":"How one can tell that it is done, or what showed it."},"done":{"type":"boolean"}},"required":["text"]},"description":"done: the pieces of the plan for the person to read, or, after a plan, which of its pieces are done."},` +
	`"leaves":{"type":"string","description":"done: one sentence for the person on what the work leaves alone and how large it is."},` +
	`"pictures":{"type":"array","items":{"type":"string"},"description":"done, verdict: paths of screenshots that show the person what came of it."},` +
	`"pick":{"type":"array","items":{"type":"string"},"description":"answer: the keys of the findings the person means, when they do not mean all of them. make_tasks: the keys of the findings that become tasks."},` +
	`"holds":{"type":"boolean","description":"verdict: true when nothing has to change."},` +
	`"findings":{"type":"array","items":{"type":"object","properties":{"text":{"type":"string"},"where":{"type":"string","description":"file:line"},"remark":{"type":"boolean","description":"A matter of taste: it goes to the person and holds nothing up."},"unsure":{"type":"boolean","description":"Neither proven nor disproven."}},"required":["text"]},"description":"verdict: what does not hold, one finding each."}` +
	`},"required":["action"],"additionalProperties":false}`)

func flowToolDecls() []ToolDecl {
	return []ToolDecl{{
		Name:          ToolFlow,
		Domain:        "flow",
		Description:   "Workflows: work that Kong takes through nodes and judges at each one, going back until it holds. Use it when the person asks to run, follow, or change one, and when Kong tells this chat that it does a node of a run. Do not start one on your own.",
		Risk:          agentproto.CapabilityRiskWrite,
		CLIExposed:    true,
		InputSchema:   schemaFlow,
		ExposeToModel: exposeFlow,
		TargetCheck:   TargetCallerSelf,
		// Kong keeps to who may do what in the run's own rules: what only the
		// person may do needs their words, looked up in the chat.
		NoEnginePrompt: true,
		NoBotCheck:     true,
		ResolveRisk:    flowRisk,
	}}
}

// exposeFlow offers Workflows to every chat a person reads and to the chats
// of nodes. Side chats and the members of a hive can only read.
func exposeFlow(sess *agentproto.Session) bool {
	return exposeRootSessionCapability(sess) || exposeInBotChat(sess) || sess != nil && (sess.IsSideChat() || roomOf(sess) != "" || sess.Schedulers.Flow != nil)
}

func flowRisk(_ *agentproto.Session, args json.RawMessage) agentproto.CapabilityRisk {
	var in struct {
		Action string `json:"action"`
	}
	_ = json.Unmarshal(args, &in)
	switch in.Action {
	case "find", "read", "guide":
		return agentproto.CapabilityRiskRead
	}
	return agentproto.CapabilityRiskWrite
}
