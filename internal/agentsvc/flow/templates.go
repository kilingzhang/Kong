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
	BuiltInCodeReview  = "builtin:code-review"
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
	return []agentproto.FlowTemplate{development(), smallFix(), codeReview(), research(), writing(), report()}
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

// look is the review of an interface, for a change that has one.
func look(stage string) agentproto.FlowNode {
	n := review("look", "Look", "Run the interface this change touches and look at it as its user would. Say what is wrong, with a picture.", stage)
	n.Needed = &agentproto.FlowCondition{Kind: agentproto.FlowFactFiles, How: agentproto.FlowFilesChanged, Files: interfaceFiles, Words: "Files of the interface changed"}
	return n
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
	b.node(look(test))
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

// codeReview reads a change that is there already: several sessions side by
// side, each with one eye, then one that tries to disprove what they found, so
// that the user decides on few findings that hold.
func codeReview() agentproto.FlowTemplate {
	var b draft
	b.node(startNode)
	scope := agent("scope", "Take in the change", "Find out what is to be reviewed: the pull or merge request, the branch or the commits that were named, else what is not committed yet. Bring it into the run's folder and change nothing else. Say which files changed, what the change is for, which written rules of the project apply to it, and where it is risky. Fit the nodes of this run to it: leave out the readers it does not need, add one for what needs a special look, and add the project's own commands to Check. When there is nothing to review, say so.", "")
	scope.Plans = true
	b.node(scope)
	b.node(review("read", "Read it through", "Read every changed file, and for each change say what it does differently now. Then search who relies on that: the callers, the other side of a format, what has to be undone or cleaned up. A finding names what sets it off and what goes wrong, and this change brought it in. Do not stop at the first one. No style, nothing a linter says, no could or might. Finding nothing is a good answer. Name the files you read and those you did not. Change nothing.", ""))
	b.node(review("asked", "Against what was asked", "Does the change do what was asked for, all of it and nothing beside it? Does it keep the written rules of the project, and does a test or a try prove what is new? Each finding names the request or the rule it rests on. Change nothing.", ""))
	b.node(review("safety", "Safety", "Look for what an attacker or an accident could do with this change: who may do what, input from outside, secrets, money, data that is lost or mixed up, work that runs twice or at the same time. Each finding tells how it happens in this project. More caution for its own sake is no finding. Change nothing.", ""))
	b.node(look(""))
	b.node(agentproto.FlowNode{ID: "join", Kind: agentproto.FlowNodeJoin, Name: "All read"})
	b.node(review("verify", "Try to disprove", "You found none of these. Take each finding and try to prove it wrong in the code: can it be reached, does something else prevent it, is it meant to be so, was it there before? Put together what is the same. Drop one only with the line that disproves it, and say which you dropped and why. What you can neither prove nor disprove stays and is unsure. The worst comes first, and what should not hold the change up is a remark. Change nothing.", ""))
	decide := ask("decide", "You decide", "Which of these should be fixed?", "")
	decide.Exits = []agentproto.FlowExit{{ID: agentproto.FlowExitOK, Name: "Fix these"}, {ID: "post", Name: "Post as comments"}, {ID: "enough", Name: "That is all"}}
	b.node(decide)
	b.node(agent("fix", "Fix", "Settle the findings the user chose, one after another. Look at each in the code first: when it is wrong after all, say so with the reason and change nothing for it. Prove each with a test or a try. Change nothing else.", ""))
	b.node(agentproto.FlowNode{ID: "check", Kind: agentproto.FlowNodeCheck, Name: "Check", Holds: []agentproto.FlowCondition{
		{Kind: agentproto.FlowFactFiles, How: agentproto.FlowFilesChanged, Files: []string{"**"}, Words: "Something was changed"},
	}})
	again := review("again", "Check the fixes", "Is every finding that was to be fixed settled, and did a fix break something else? Look only at those findings and at what changed since. Change nothing.", "")
	again.Who = &agentproto.FlowWorker{Same: "verify"}
	b.node(again)
	b.node(ask("accept", "You accept", "Is this what you wanted?", ""))
	back := agent("back", "Bring it back", "Take the fixes to where the change came from: the branch of the request, or the user's own folder when it was not committed. Merge nothing.", "")
	back.Reaches, back.Who = true, &agentproto.FlowWorker{Same: "fix"}
	b.node(back)
	post := agent("post", "Post comments", "Post the findings the user chose on the pull or merge request, one comment each, at its line, with what goes wrong and when. No praise and no summary. Where a comment already says the same, add none.", "")
	post.Reaches = true
	b.node(post)
	b.node(agentproto.FlowNode{ID: "clean", Kind: agentproto.FlowNodeEnd, Name: "Nothing to fix"})
	b.node(agentproto.FlowNode{ID: "told", Kind: agentproto.FlowNodeEnd, Name: "Reviewed"})
	b.node(endNode)

	b.chain("start", "scope")
	for _, id := range []string{"read", "asked", "safety", "look"} {
		b.chain("scope", id, "join")
	}
	b.wire("join", agentproto.FlowExitOK, "clean")
	b.wire("join", agentproto.FlowExitNo, "verify")
	b.wire("verify", agentproto.FlowExitOK, "clean")
	b.wire("verify", agentproto.FlowExitNo, "decide")
	b.wire("decide", agentproto.FlowExitOK, "fix")
	b.wire("decide", "post", "post")
	b.wire("decide", "enough", "told")
	b.chain("fix", "check", "again", "accept", "back", "end")
	b.wire("fix", agentproto.FlowExitStuck, "decide")
	b.wire("check", agentproto.FlowExitNo, "fix")
	b.wire("again", agentproto.FlowExitNo, "fix")
	b.wire("accept", agentproto.FlowExitNo, "fix")
	b.chain("post", "told")
	return agentproto.FlowTemplate{ID: BuiltInCodeReview, Name: "Code review", About: "Several sessions read a change, another tries to disprove what they found, and you decide what is fixed or posted.", Version: 1, Drawing: b.d, BuiltIn: true}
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
