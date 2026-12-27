//go:build !ios && !android

package flow

import (
	"kong/internal/agentproto"
)

// IDs of the Workflows that come with Kong (docs/specs/workflows.md 4.1).
const (
	BuiltInDevelopment = "builtin:development"
	BuiltInSmallFix    = "builtin:small-fix"
	BuiltInResearch    = "builtin:research"
	BuiltInWriting     = "builtin:writing"
	BuiltInReport      = "builtin:report"
)

// interfaceFiles are the files that make a change one of the interface, for
// "look" in Development. A project's own version of the Workflow names its
// own.
var interfaceFiles = []string{
	"**/ui/**", "**/views/**", "**/components/**", "**/*.css", "**/*.scss", "**/*.tsx", "**/*.jsx", "**/*.vue", "**/*.svelte",
	"**/*.html", "**/*.swift", "**/*.kt", "**/*.xib", "**/*.storyboard",
}

// BuiltIn are the Workflows that come with Kong. A template is a default,
// nothing more: every node can be left out, changed, or moved.
func BuiltIn() []agentproto.FlowTemplate {
	return []agentproto.FlowTemplate{development(), smallFix(), research(), writing(), report()}
}

// draft builds a drawing node by node. The nodes get no places: the canvas
// lays out a drawing whose nodes all lie at one point, so what comes with
// Kong always looks tidy, whatever the size of its nodes there.
type draft struct {
	d agentproto.FlowDrawing
}

func (b *draft) node(n agentproto.FlowNode) string {
	b.d.Nodes = append(b.d.Nodes, n)
	return n.ID
}

func (b *draft) wire(from, exit, to string, why ...string) {
	w := agentproto.FlowWire{ID: from + "-" + exit + "-" + to, From: from, Exit: exit, To: to}
	if len(why) > 0 {
		w.Why = why[0]
	}
	b.d.Wires = append(b.d.Wires, w)
}

func (b *draft) chain(ids ...string) {
	for i := 1; i < len(ids); i++ {
		b.wire(ids[i-1], agentproto.FlowExitOK, ids[i])
	}
}

func agent(id, name, work, stage string) agentproto.FlowNode {
	return agentproto.FlowNode{ID: id, Kind: agentproto.FlowNodeAgent, Name: name, Work: work, Stage: stage}
}

func ask(id, name, work, stage string) agentproto.FlowNode {
	return agentproto.FlowNode{ID: id, Kind: agentproto.FlowNodeAsk, Name: name, Work: work, Stage: stage}
}

func review(id, name, work, stage string) agentproto.FlowNode {
	return agentproto.FlowNode{ID: id, Kind: agentproto.FlowNodeReview, Name: name, Work: work, Stage: stage}
}

var (
	startNode = agentproto.FlowNode{ID: "start", Kind: agentproto.FlowNodeStart, Name: "Start"}
	endNode   = agentproto.FlowNode{ID: "end", Kind: agentproto.FlowNodeEnd, Name: "Done"}
	itemsDone = agentproto.FlowCondition{Kind: agentproto.FlowFactItems, Words: "Every item of the plan is done"}
)

func development() agentproto.FlowTemplate {
	var b draft
	const plan, build, test, deploy = agentproto.IssueStagePlan, agentproto.IssueStageBuild, agentproto.IssueStageTest, agentproto.IssueStageDeploy
	b.node(startNode)
	planN := agent("plan", "Plan", "Read what is wanted and the code it touches. Write the plan as a short list of items, and for each item say how it will be proven: a command that has to pass, or something to look at. Fit the nodes of this run to the work: add the commands to Check, and leave out what this piece of work does not need.", plan)
	planN.Plans = true
	b.node(planN)
	b.node(ask("agree", "You agree", "Is this the plan?", plan))
	b.node(agent("build", "Build", "Do the items of the plan, one after another, and tick each when it is done. When the plan cannot work as it is, say so instead of working around it.", build))
	check := agentproto.FlowNode{ID: "check", Kind: agentproto.FlowNodeCheck, Name: "Check", Stage: test, Holds: []agentproto.FlowCondition{itemsDone}}
	b.node(check)
	b.node(review("review", "Review", "Judge the change against what was agreed: does it do what was wanted, is something broken, was each item proven? Change nothing.", test))
	look := review("look", "Look", "Run the interface this change touches and look at it as its user would. Say what is wrong, with a picture.", test)
	look.Needed = &agentproto.FlowCondition{Kind: agentproto.FlowFactFiles, How: agentproto.FlowFilesChanged, Files: interfaceFiles, Words: "Files of the interface changed"}
	b.node(look)
	b.node(agentproto.FlowNode{ID: "join", Kind: agentproto.FlowNodeJoin, Name: "Both", Stage: test})
	b.node(ask("accept", "You accept", "Is this what you wanted?", test))
	merge := agent("merge", "Merge", "Merge the change into the project's branch, and deploy it where the project says how.", deploy)
	merge.Reaches, merge.Who = true, &agentproto.FlowWorker{Same: "build"}
	b.node(merge)
	b.node(endNode)

	b.chain("start", "plan", "agree", "build", "check")
	b.wire("agree", agentproto.FlowExitNo, "plan")
	b.wire("build", agentproto.FlowExitStuck, "plan")
	b.wire("check", agentproto.FlowExitNo, "build")
	b.wire("check", agentproto.FlowExitOK, "review")
	b.wire("check", agentproto.FlowExitOK, "look")
	b.wire("review", agentproto.FlowExitOK, "join")
	b.wire("review", agentproto.FlowExitNo, "build")
	b.wire("review", agentproto.FlowExitNo, "plan", "The plan itself is wrong")
	b.wire("look", agentproto.FlowExitOK, "join")
	b.wire("join", agentproto.FlowExitNo, "build")
	b.chain("join", "accept", "merge", "end")
	b.wire("accept", agentproto.FlowExitNo, "build")
	return agentproto.FlowTemplate{ID: BuiltInDevelopment, Name: "Development", About: "Plan, build, check, review, and merge, with your yes to the plan and to the result.", Version: 1, Drawing: b.d, BuiltIn: true}
}

func smallFix() agentproto.FlowTemplate {
	var b draft
	b.node(startNode)
	b.node(agent("build", "Build", "Make the change. Say in a few lines what you changed and how you made sure of it.", agentproto.IssueStageBuild))
	b.node(agentproto.FlowNode{ID: "check", Kind: agentproto.FlowNodeCheck, Name: "Check", Stage: agentproto.IssueStageTest, Holds: []agentproto.FlowCondition{
		{Kind: agentproto.FlowFactFiles, How: agentproto.FlowFilesChanged, Files: []string{"**"}, Words: "Something was changed"},
	}})
	b.node(ask("accept", "You accept", "Is this what you wanted?", agentproto.IssueStageTest))
	merge := agent("merge", "Merge", "Merge the change into the project's branch.", agentproto.IssueStageDeploy)
	merge.Reaches, merge.Who = true, &agentproto.FlowWorker{Same: "build"}
	b.node(merge)
	b.node(endNode)
	b.chain("start", "build", "check", "accept", "merge", "end")
	b.wire("check", agentproto.FlowExitNo, "build")
	b.wire("accept", agentproto.FlowExitNo, "build")
	return agentproto.FlowTemplate{ID: BuiltInSmallFix, Name: "Small fix", About: "Build, check, and merge when you accept it.", Version: 1, Drawing: b.d, BuiltIn: true}
}

func research() agentproto.FlowTemplate {
	var b draft
	b.node(startNode)
	plan := agent("questions", "Questions", "Turn what is wanted into the questions that have to be answered, and say for each what would count as an answer.", agentproto.IssueStagePlan)
	plan.Plans = true
	b.node(plan)
	b.node(ask("agree", "You agree", "Are these the questions?", agentproto.IssueStagePlan))
	b.node(agent("look-into", "Look into it", "Answer the questions. Give the source of every claim: a file and line, a link, a command and what it printed.", agentproto.IssueStageBuild))
	b.node(review("verify", "Verify", "Check every claim against the source it names. A claim without a source, or one its source does not carry, is a finding. Change nothing.", agentproto.IssueStageTest))
	b.node(ask("accept", "You accept", "Does this answer it?", agentproto.IssueStageTest))
	b.node(endNode)
	b.chain("start", "questions", "agree", "look-into", "verify", "accept", "end")
	b.wire("agree", agentproto.FlowExitNo, "questions")
	b.wire("look-into", agentproto.FlowExitStuck, "questions")
	b.wire("verify", agentproto.FlowExitNo, "look-into")
	b.wire("accept", agentproto.FlowExitNo, "look-into")
	return agentproto.FlowTemplate{ID: BuiltInResearch, Name: "Research", About: "Questions, answers with their sources, and a second session that checks the claims.", Version: 1, Drawing: b.d, BuiltIn: true}
}

func writing() agentproto.FlowTemplate {
	var b draft
	b.node(startNode)
	plan := agent("outline", "Outline", "Write the outline: who reads it, what they should know afterwards, and the parts in order.", agentproto.IssueStagePlan)
	plan.Plans = true
	b.node(plan)
	b.node(ask("agree", "You agree", "Is this the outline?", agentproto.IssueStagePlan))
	b.node(agent("write", "Write", "Write the text along the outline.", agentproto.IssueStageBuild))
	b.node(review("read", "Read", "Read the text as its reader would. What is unclear, wrong, or missing against the outline is a finding; what is a matter of taste is a remark. Change nothing.", agentproto.IssueStageTest))
	b.node(ask("accept", "You accept", "Is the text good?", agentproto.IssueStageTest))
	b.node(endNode)
	b.chain("start", "outline", "agree", "write", "read", "accept", "end")
	b.wire("agree", agentproto.FlowExitNo, "outline")
	b.wire("write", agentproto.FlowExitStuck, "outline")
	b.wire("read", agentproto.FlowExitNo, "write")
	b.wire("accept", agentproto.FlowExitNo, "write")
	return agentproto.FlowTemplate{ID: BuiltInWriting, Name: "Writing", About: "Outline, text, and a second session that reads it.", Version: 1, Drawing: b.d, BuiltIn: true}
}

func report() agentproto.FlowTemplate {
	var b draft
	b.node(startNode)
	b.node(agent("collect", "Collect", "Collect what the report needs from its sources, each with where it came from.", agentproto.IssueStageBuild))
	b.node(agent("compose", "Put together", "Put the report together from what was collected.", agentproto.IssueStageBuild))
	b.node(review("verify", "Verify", "Check every number and claim of the report against what was collected. Change nothing.", agentproto.IssueStageTest))
	send := agent("send", "Send", "Send the report to whom it is for.", agentproto.IssueStageDeploy)
	send.Reaches, send.Who = true, &agentproto.FlowWorker{Same: "compose"}
	b.node(send)
	b.node(endNode)
	b.chain("start", "collect", "compose", "verify", "send", "end")
	b.wire("verify", agentproto.FlowExitNo, "compose")
	return agentproto.FlowTemplate{ID: BuiltInReport, Name: "Regular report", About: "Collect, put together, verify, and send.", Version: 1, Drawing: b.d, BuiltIn: true}
}
