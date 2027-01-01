package agentproto

// A Workflow (docs/specs/workflows.md) is nodes and wires on a canvas. What is
// kept under a name is a template; one run of it is a flow. A flow is its
// records, in order; everything else is worked out from them. The computer
// that has its folder is its only writer.

// Kinds of nodes (docs/specs/workflows.md 3.1).
const (
	FlowNodeStart  = "start"
	FlowNodeAgent  = "agent"
	FlowNodeCheck  = "check"
	FlowNodeReview = "review"
	FlowNodeAsk    = "ask"
	FlowNodeWait   = "wait"
	FlowNodeBranch = "branch"
	FlowNodeJoin   = "join"
	FlowNodeEach   = "each"
	FlowNodeFlow   = "flow"
	FlowNodeScript = "script"
	FlowNodeEnd    = "end"
)

// FlowNodeKinds lists the kinds in the order the menu shows them.
var FlowNodeKinds = []string{
	FlowNodeAgent, FlowNodeCheck, FlowNodeReview, FlowNodeAsk, FlowNodeWait, FlowNodeBranch,
	FlowNodeJoin, FlowNodeEach, FlowNodeFlow, FlowNodeScript, FlowNodeEnd, FlowNodeStart,
}

// The exits every kind knows. An Ask, a Branch, and a Script node may name
// others (FlowNode.Exits).
const (
	// FlowExitOK: it holds, is done, came, or the user said yes.
	FlowExitOK = "ok"
	// FlowExitNo: it does not hold: findings, "change it", one way did not.
	FlowExitNo = "no"
	// FlowExitStuck: the node's own session says it cannot be done this way.
	FlowExitStuck = "stuck"
)

// Kinds of conditions (docs/specs/workflows.md 3.4). All are facts, judged by
// Kong at no model cost. Another session judges as a Review node, the user
// as an Ask node.
const (
	FlowFactCommand = "command"
	FlowFactItems   = "items"
	FlowFactRequest = "request"
	FlowFactFiles   = "files"
	FlowFactTime    = "time"
	FlowFactEvent   = "event"
	FlowFactRule    = "rule"
)

// What a request condition waits for.
const (
	FlowRequestChecks   = "checks"
	FlowRequestApproved = "approved"
	FlowRequestMerged   = "merged"
)

// How a files condition holds.
const (
	FlowFilesExist     = "exist"
	FlowFilesChanged   = "changed"
	FlowFilesUntouched = "untouched"
)

// FlowCondition is one fact a node holds on, or is needed on.
type FlowCondition struct {
	Kind string `json:"kind"`
	// Words is the sentence the condition was written from. A rule's code
	// stands under it.
	Words string `json:"words,omitempty"`
	// Command runs in the flow's folder and holds when it ends well.
	Command string `json:"command,omitempty"`
	// Once says a command a restart cut off must not be run again without
	// asking, such as a deployment.
	Once bool `json:"once,omitempty"`
	// Request is what is waited for on the flow's pull or merge request.
	Request string `json:"request,omitempty"`
	// Files are patterns in the flow's folder, and How says what holds.
	Files []string `json:"files,omitempty"`
	How   string   `json:"how,omitempty"`
	// AfterMs holds once the node has stood that long; AtMs, at that time.
	AfterMs int64 `json:"after_ms,omitempty"`
	AtMs    int64 `json:"at_ms,omitempty"`
	// Sense is what has to happen, and Shows a regular expression that has to
	// match what it brings. A page or an app that shows it already holds.
	Sense *BotTrigger `json:"sense,omitempty"`
	Shows string      `json:"shows,omitempty"`
	// Rule is an expression that gives true or false.
	Rule string `json:"rule,omitempty"`
}

// FlowAgent is an agent a node may run on.
type FlowAgent struct {
	Agent  string `json:"agent,omitempty"`
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
	// ServiceTier is "fast" where the model has a fast mode and it is wanted.
	ServiceTier string `json:"service_tier,omitempty"`
	// Computer is the device that runs it, empty for the flow's own.
	Computer string `json:"computer,omitempty"`
}

// FlowWorker says who does a node (docs/specs/workflows.md 3.3).
type FlowWorker struct {
	FlowAgent
	// Others are agents Kong may change to, in order.
	Others []FlowAgent `json:"others,omitempty"`
	// Same is the node whose session goes on here, such as Merge in the
	// session that built it.
	Same string `json:"same,omitempty"`
	// Hive are the agents that do the node together with the one above, as a
	// hive that it leads (docs/specs/hive.md). One that names no agent is
	// another of the lead's own, and FlowRunAgent is that of the run.
	Hive []FlowAgent `json:"hive,omitempty"`
	// Names are what the agents of the hive are called, the one that leads
	// first; Team fills in what they leave out.
	Names []string `json:"names,omitempty"`
}

// FlowExit is an exit a node names itself: an answer of an Ask or a Branch,
// an exit of a script.
type FlowExit struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// FlowScript is the code of a Script node, under the words it was written
// from, with what it may use (docs/specs/workflows.md 3.6).
type FlowScript struct {
	Words  string     `json:"words,omitempty"`
	Code   string     `json:"code,omitempty"`
	Grants FlowGrants `json:"grants,omitzero"`
}

// FlowGrants is what a script may use. Without a grant there is none of it.
type FlowGrants struct {
	Commands  []string `json:"commands,omitempty"`
	Files     bool     `json:"files,omitempty"`
	Addresses []string `json:"addresses,omitempty"`
	Task      bool     `json:"task,omitempty"`
	// Sessions are the computers it may start sessions on; "*" is any.
	Sessions []string `json:"sessions,omitempty"`
	Tell     bool     `json:"tell,omitempty"`
}

// Any reports whether a script may use anything beyond computing, waiting,
// and asking.
func (g FlowGrants) Any() bool {
	return len(g.Commands) > 0 || g.Files || len(g.Addresses) > 0 || g.Task || len(g.Sessions) > 0 || g.Tell
}

// FlowNode is one place on the way.
type FlowNode struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	Name string `json:"name"`
	// Work is what the node's worker is told: the piece of work, what a
	// reviewer judges, the question an Ask node puts.
	Work string      `json:"work,omitempty"`
	Who  *FlowWorker `json:"who,omitempty"`
	// Holds are the facts the node holds on; all have to.
	Holds []FlowCondition `json:"holds,omitempty"`
	// Needed is the fact without which the node is passed over.
	Needed *FlowCondition `json:"needed,omitempty"`
	// Plans marks the node whose session plans: it fits the nodes to the
	// work, and "another way" leads back to it.
	Plans bool `json:"plans,omitempty"`
	// Reaches says the node does what reaches others or cannot be undone:
	// the user is asked before it works.
	Reaches bool `json:"reaches,omitempty"`
	// Exits are the answers of an Ask or a Branch, or what a script names.
	Exits []FlowExit `json:"exits,omitempty"`
	// Rule picks the exit of a Branch, or gives the list of an Each.
	Rule   *FlowCondition `json:"rule,omitempty"`
	Script *FlowScript    `json:"script,omitempty"`
	// Own is the user's own kind this node was made from, with its fields.
	Own    string            `json:"own,omitempty"`
	Fields map[string]string `json:"fields,omitempty"`
	// Template is the Workflow a Flow node runs.
	Template string `json:"template,omitempty"`
	// Body are the nodes inside an Each, done once for every entry.
	Body *FlowDrawing `json:"body,omitempty"`
	// Abreast has an Each do its entries side by side.
	Abreast bool `json:"abreast,omitempty"`
	// Off leaves the node out: a flow passes it over and says so.
	Off bool `json:"off,omitempty"`
	// Stage is the task stage this node counts for.
	Stage string `json:"stage,omitempty"`
	// X and Y are where the node's top left corner lies on the canvas. A
	// drawing whose nodes all lie at one point has no places yet, and the
	// canvas lays it out.
	X float64 `json:"x,omitempty"`
	Y float64 `json:"y,omitempty"`
}

// FlowWire leads from an exit of a node to another node.
type FlowWire struct {
	ID   string `json:"id"`
	From string `json:"from"`
	Exit string `json:"exit"`
	To   string `json:"to"`
	// Why is the reason this way back is for, in words, when its exit has
	// several.
	Why string `json:"why,omitempty"`
	// Default marks the way an exit with several takes when no reason fits.
	Default bool `json:"default,omitempty"`
}

// FlowNote lies on the canvas and changes nothing in a run.
type FlowNote struct {
	ID   string  `json:"id"`
	Text string  `json:"text"`
	X    float64 `json:"x,omitempty"`
	Y    float64 `json:"y,omitempty"`
}

// FlowDrawing is the nodes and wires of a Workflow.
type FlowDrawing struct {
	Nodes []FlowNode `json:"nodes"`
	Wires []FlowWire `json:"wires,omitempty"`
	Notes []FlowNote `json:"notes,omitempty"`
}

// Node returns the node with an ID.
func (d FlowDrawing) Node(id string) (FlowNode, bool) {
	for _, n := range d.Nodes {
		if n.ID == id {
			return n, true
		}
	}
	return FlowNode{}, false
}

// Clone returns a copy that shares nothing with d.
func (d FlowDrawing) Clone() FlowDrawing {
	out := FlowDrawing{Nodes: make([]FlowNode, len(d.Nodes)), Wires: append([]FlowWire(nil), d.Wires...), Notes: append([]FlowNote(nil), d.Notes...)}
	for i, n := range d.Nodes {
		out.Nodes[i] = n.Clone()
	}
	return out
}

// Clone returns a copy that shares nothing with n.
func (n FlowNode) Clone() FlowNode {
	n.Holds = append([]FlowCondition(nil), n.Holds...)
	for i := range n.Holds {
		n.Holds[i] = n.Holds[i].clone()
	}
	n.Exits = append([]FlowExit(nil), n.Exits...)
	if n.Who != nil {
		who := *n.Who
		who.Others = append([]FlowAgent(nil), who.Others...)
		who.Hive = append([]FlowAgent(nil), who.Hive...)
		who.Names = append([]string(nil), who.Names...)
		n.Who = &who
	}
	if n.Needed != nil {
		c := n.Needed.clone()
		n.Needed = &c
	}
	if n.Rule != nil {
		c := n.Rule.clone()
		n.Rule = &c
	}
	if n.Script != nil {
		sc := *n.Script
		n.Script = &sc
	}
	if n.Fields != nil {
		f := make(map[string]string, len(n.Fields))
		for k, v := range n.Fields {
			f[k] = v
		}
		n.Fields = f
	}
	if n.Body != nil {
		b := n.Body.Clone()
		n.Body = &b
	}
	return n
}

// FlowMark is what does not add up at one node of a drawing.
type FlowMark struct {
	Node string `json:"node,omitempty"`
	Wire string `json:"wire,omitempty"`
	// Code names the fault; Text says it in words.
	Code string `json:"code"`
	Text string `json:"text"`
}

// What a flow belongs to.
const (
	FlowOwnerTask     = "task"
	FlowOwnerChat     = "chat"
	FlowOwnerSchedule = "schedule"
	FlowOwnerBot      = "bot"
	// FlowOwnerNode is a node of another flow: a Workflow as a node, or one
	// entry of an Each.
	FlowOwnerNode = "node"
	// FlowOwnerTrial is no owner: the run of an agent that works for no task and
	// no chat, and older runs that were started on the canvas.
	FlowOwnerTrial = "trial"
)

// FlowOwner is what a flow belongs to: exactly one thing.
type FlowOwner struct {
	Kind   string `json:"kind"`
	Device string `json:"device,omitempty"`
	ID     string `json:"id,omitempty"`
	// Title is what the owner was called when the flow started.
	Title string `json:"title,omitempty"`
	// Visit and Item say which visit of the owning flow's node, and which
	// entry of its list, a flow of a node is.
	Visit string `json:"visit,omitempty"`
	Item  string `json:"item,omitempty"`
	// Own says that a Bot began the run by itself: nobody waits for it, and
	// the Bot judges what the user hears of it. Routine is the routine of the
	// Bot that it is a run of.
	Own     bool   `json:"own,omitempty"`
	Routine string `json:"routine,omitempty"`
	// Task is the task that the chat or the Bot of the run works on. The run
	// counts for that task as one of its own does.
	Task IssueRef `json:"task,omitzero"`
}

// HasChat reports whether the owner has a chat that hears of the run and tells
// the user. Of any other run the user hears from Kong.
func (o FlowOwner) HasChat() bool {
	return o.ID != "" && (o.Kind == FlowOwnerChat || o.Kind == FlowOwnerBot)
}

// ForTask is the task a run counts for: the one it belongs to, or the one that
// its chat works on.
func (o FlowOwner) ForTask() (IssueRef, bool) {
	ref := o.Task
	if o.Kind == FlowOwnerTask {
		ref = IssueRef{Device: o.Device, ID: o.ID, Title: o.Title}
	}
	return ref, ref.ID != ""
}

// FlowFinding is one thing that does not hold.
type FlowFinding struct {
	// Key tells the same finding in a later round: a failed fact has its
	// condition and what failed, a reviewer's finding the ID it gave.
	Key string `json:"key"`
	// Node is the judge that found it.
	Node string `json:"node,omitempty"`
	Text string `json:"text"`
	// Where is the file or place, and Output what shows it.
	Where  string `json:"where,omitempty"`
	Output string `json:"output,omitempty"`
	// Remark marks a matter of taste: it goes to the user and holds
	// nothing up.
	Remark bool `json:"remark,omitempty"`
	// Unsure marks what could be neither proven nor disproven: it stands open,
	// and nobody settles it unless the user picks it.
	Unsure bool `json:"unsure,omitempty"`
	// ByUser marks what the user said.
	ByUser bool `json:"by_user,omitempty"`
	// Fact marks the finding of a condition of the judge that does not hold,
	// and Cond says which of its conditions: who shows it can say so in the
	// reader's language.
	Fact bool `json:"fact,omitempty"`
	Cond int  `json:"cond,omitempty"`
}

// Kinds of flow records (docs/specs/workflows.md 11.1).
const (
	FlowRecordStart    = "start"
	FlowRecordNodes    = "nodes"
	FlowRecordEnter    = "enter"
	FlowRecordWork     = "work"
	FlowRecordFact     = "fact"
	FlowRecordStep     = "step"
	FlowRecordVerdict  = "verdict"
	FlowRecordAnswer   = "answer"
	FlowRecordMove     = "move"
	FlowRecordOverrule = "overrule"
	FlowRecordSnapshot = "snapshot"
	FlowRecordCopy     = "copy"
	FlowRecordWait     = "wait"
	FlowRecordPause    = "pause"
	FlowRecordResume   = "resume"
	FlowRecordEnd      = "end"
	FlowRecordCall     = "call"
	FlowRecordSpent    = "spent"
	FlowRecordLimit    = "limit"
)

// FlowRecord is one record of a flow. Kind says which body is set; exactly
// one is. Seq is its position in the flow, from 1, with no gaps.
type FlowRecord struct {
	Seq    int64       `json:"seq"`
	AtMs   int64       `json:"at_ms"`
	By     IssueAuthor `json:"by"`
	Change string      `json:"change,omitempty"`
	Kind   string      `json:"kind"`
	// Said are the user's words an agent acts on, when it does for them
	// what only they may do: answer, send the flow back, overrule a judge,
	// pause, or end it.
	Said *IssueQuote `json:"said,omitempty"`

	Start    *FlowStart    `json:"start,omitempty"`
	Nodes    *FlowNodes    `json:"nodes,omitempty"`
	Enter    *FlowEnter    `json:"enter,omitempty"`
	Work     *FlowWork     `json:"work,omitempty"`
	Fact     *FlowFact     `json:"fact,omitempty"`
	Step     *FlowStep     `json:"step,omitempty"`
	Verdict  *FlowVerdict  `json:"verdict,omitempty"`
	Answer   *FlowAnswer   `json:"answer,omitempty"`
	Move     *FlowMove     `json:"move,omitempty"`
	Overrule *FlowOverrule `json:"overrule,omitempty"`
	Snapshot *FlowSnapshot `json:"snapshot,omitempty"`
	Copy     *FlowCopy     `json:"copy,omitempty"`
	Wait     *FlowWait     `json:"wait,omitempty"`
	Pause    *FlowPause    `json:"pause,omitempty"`
	Resume   *FlowResume   `json:"resume,omitempty"`
	End      *FlowEnd      `json:"end,omitempty"`
	Call     *FlowCall     `json:"call,omitempty"`
	Spent    *FlowSpent    `json:"spent,omitempty"`
	Limit    *FlowLimit    `json:"limit,omitempty"`
	Task     *FlowTask     `json:"task,omitempty"`
	Filed    *FlowFiled    `json:"filed,omitempty"`
}

// FlowStart is a flow's first record: a whole copy of what it runs.
type FlowStart struct {
	Owner FlowOwner `json:"owner"`
	Name  string    `json:"name"`
	// Template and Version say what the drawing was copied from, and
	// TemplateHome the computer that keeps it, empty for this one.
	Template     string      `json:"template,omitempty"`
	TemplateHome string      `json:"template_home,omitempty"`
	Version      int         `json:"version,omitempty"`
	Drawing      FlowDrawing `json:"drawing"`
	// Wanted is what the work is to reach, in the owner's words.
	Wanted  string        `json:"wanted,omitempty"`
	Project *IssueProject `json:"project,omitempty"`
	// Folder is where the flow works; Worktree says it is a copy of its own
	// on Branch, and Base the branch or commit that copy was made from.
	// Since is the commit the folder stood at when the flow began: what
	// differs from it is what the flow changed.
	Folder   string `json:"folder,omitempty"`
	Worktree bool   `json:"worktree,omitempty"`
	Branch   string `json:"branch,omitempty"`
	Base     string `json:"base,omitempty"`
	Since    string `json:"since,omitempty"`
	// Beside says others change the folder while the flow runs.
	Beside bool `json:"beside,omitempty"`
	// Keeps is the name under which Kong keeps the snapshots of the folder
	// for this flow, so that they go when the flow is removed.
	Keeps string `json:"keeps,omitempty"`
	// Mode is the permission mode it was started with; no node's session
	// gets a looser one.
	Mode string `json:"mode,omitempty"`
	// Who is the agent of nodes that name none.
	Who FlowAgent `json:"who,omitzero"`
	// Allowed are the nodes that reach others the user said yes to when
	// the flow was set up.
	Allowed []string `json:"allowed,omitempty"`
	// Files are what the user attached, on the computer of the owner's chat.
	Files []string `json:"files,omitempty"`
	// Chosen says why Kong picked this Workflow, when the user left that to it.
	Chosen string `json:"chosen,omitempty"`
	// Hook is the key of the run's address, for calls from outside.
	Hook string `json:"hook,omitempty"`
}

// Changes to the drawing of a flow.
const (
	FlowOpAdd    = "add"    // Node
	FlowOpSet    = "set"    // Node, whole
	FlowOpRemove = "remove" // ID of a node, with its wires
	FlowOpOff    = "off"    // ID of a node
	FlowOpOn     = "on"     // ID of a node
	FlowOpWire   = "wire"   // Wire, new or changed
	FlowOpUnwire = "unwire" // ID of a wire
	FlowOpNote   = "note"   // Note, new or changed; empty text removes it
)

// FlowOp is one change to a drawing.
type FlowOp struct {
	Op   string    `json:"op"`
	ID   string    `json:"id,omitempty"`
	Node *FlowNode `json:"node,omitempty"`
	Wire *FlowWire `json:"wire,omitempty"`
	Note *FlowNote `json:"note,omitempty"`
}

// FlowNodes changes the drawing of a flow, with the reason.
type FlowNodes struct {
	Ops []FlowOp `json:"ops"`
	Why string   `json:"why,omitempty"`
	// Places marks a change that only moved nodes on the canvas.
	Places bool `json:"places,omitempty"`
}

// How a node is entered.
const (
	// FlowGoOn: from what is there. Files stay, its session goes on.
	FlowGoOn = ""
	// FlowStartOver: the folder is put back to how it was when the node
	// began, and a fresh session does it.
	FlowStartOver = "over"
	// FlowAgain: the same node once more, and nothing else moves. It is no
	// new round.
	FlowAgain = "again"
)

// FlowEnter starts a visit of a node. Every way that comes into a Join is a
// visit of its own, and they leave together.
type FlowEnter struct {
	Visit string `json:"visit"`
	Node  string `json:"node"`
	Round int    `json:"round"`
	// From is the visit the flow came from, and Wire the wire it took.
	From string `json:"from,omitempty"`
	Wire string `json:"wire,omitempty"`
	// Back says the node was gone back to, with the findings.
	Back     bool          `json:"back,omitempty"`
	Findings []FlowFinding `json:"findings,omitempty"`
	How      string        `json:"how,omitempty"`
	// Fresh has a new session do it: another head (6.2), or starting over.
	Fresh bool `json:"fresh,omitempty"`
	// First says that the user's yes to begin the node was given before.
	First bool `json:"first,omitempty"`
	// Hand says the user sent it here, and Say their sentence.
	Hand bool   `json:"hand,omitempty"`
	Say  string `json:"say,omitempty"`
}

// States of a node's work.
const (
	FlowWorkStarted = "started" // a session, a script, or flows of its own run
	FlowWorkDone    = "done"
	FlowWorkStuck   = "stuck"
	FlowWorkFailed  = "failed" // a script that did not hold, a flow not finished
)

// FlowWork says how the work of a visit stands.
type FlowWork struct {
	Visit string `json:"visit"`
	State string `json:"state"`
	// Session does the work; Flows are the flows a node of another Workflow
	// or an Each started.
	Session *SessionRef `json:"session,omitempty"`
	Flows   []string    `json:"flows,omitempty"`
	// Hive is the hive the session leads, while the work is its members'.
	Hive string `json:"hive,omitempty"`
	// Agent is the agent the session runs on, when the one that writes the
	// record knows it.
	Agent string `json:"agent,omitempty"`
	// Text is the few lines the node leaves for the next, or why it is
	// stuck; Results are what it leaves under a name.
	Text    string            `json:"text,omitempty"`
	Results map[string]string `json:"results,omitempty"`
	// Shown is what it leaves for the user to read.
	Shown *FlowShown `json:"shown,omitempty"`
	// Exit is the exit a script named.
	Exit string `json:"exit,omitempty"`
	// Input is what a script is handed, as JSON. It is kept when the work
	// starts, so the script reads the same each time it runs. Log is the end
	// of what it printed.
	Input string `json:"input,omitempty"`
	Log   string `json:"log,omitempty"`
	// Nudges counts the turns in a row that ended without saying done and
	// without changing anything.
	Nudges int `json:"nudges,omitempty"`
	// Head counts the fresh sessions Kong changed to within the visit
	// because the one before went on without getting anywhere.
	Head int `json:"head,omitempty"`
}

// FlowCondNeeded is the Cond of the fact that says whether a node is needed.
const FlowCondNeeded = -1

// FlowFact is the outcome of one condition of a visit.
type FlowFact struct {
	Visit string `json:"visit"`
	// Cond is the index among the node's conditions, FlowCondNeeded for
	// "needed when", and FlowCondRule for the rule of a Branch or an Each.
	Cond int  `json:"cond"`
	OK   bool `json:"ok"`
	// Value is what a rule gave when it is more than yes or no: the exit
	// of a Branch, the list of an Each as JSON.
	// For something that happened it is what that brought, as it came.
	Value string `json:"value,omitempty"`
	// Output is the end of what a command printed, cut.
	Output     string `json:"output,omitempty"`
	DurationMs int64  `json:"duration_ms,omitempty"`
	// Pending says the fact is not true yet and is looked at again.
	Pending bool `json:"pending,omitempty"`
	// Call is the call from outside that made it hold.
	Call string `json:"call,omitempty"`
	// Input is what a rule was handed, as JSON. It stays in the record, so
	// that another rule can be tried on what this one decided over.
	Input string `json:"input,omitempty"`
}

// FlowCondRule is the Cond of the fact a Branch or an Each gets from its rule.
const FlowCondRule = -2

// FlowStep is one call a script made, and what came back
// (docs/specs/workflows.md 3.6). The first record with a number begins the
// step; later ones add to it, and the one with Ended ends it.
type FlowStep struct {
	Visit string `json:"visit"`
	// N counts the calls of a visit's script in the order it made them,
	// from 1.
	N    int    `json:"n"`
	Call string `json:"call,omitempty"`
	// Args is the JSON array of what the call was given.
	Args string `json:"args,omitempty"`
	// Got is what came in for the call from outside before the script heard
	// of it: the user's answer, what a session said. It is JSON.
	Got string `json:"got,omitempty"`
	// Ended says the script heard what came back: Result as JSON, or Err.
	Ended  bool   `json:"ended,omitempty"`
	Result string `json:"result,omitempty"`
	Err    string `json:"err,omitempty"`
	// Session is the session a call started.
	Session *SessionRef `json:"session,omitempty"`
	// Nudges counts the turns in a row that session ended without saying
	// that it is finished.
	Nudges int `json:"nudges,omitempty"`

	// What follows is worked out from the records. Done is the place of the
	// step among those the script heard back from, from 1. AtMs is when it
	// began and EndedMs when it ended. Cut says Args, Got, or Result are
	// shown shortened.
	Done int `json:"done,omitempty"`
	// Left says a trial left the call out: it reaches further than the
	// run's folder, or waits.
	Left    bool  `json:"left,omitempty"`
	AtMs    int64 `json:"at_ms,omitempty"`
	EndedMs int64 `json:"ended_ms,omitempty"`
	Cut     bool  `json:"cut,omitempty"`
}

// FlowVerdict is what a judging session found.
type FlowVerdict struct {
	Visit string `json:"visit"`
	Holds bool   `json:"holds"`
	// Reason names which way back the findings are for, when the node has
	// several.
	Reason   string        `json:"reason,omitempty"`
	Findings []FlowFinding `json:"findings,omitempty"`
	Text     string        `json:"text,omitempty"`
}

// FlowAnswer is what the user answered a visit that asked.
type FlowAnswer struct {
	Visit string `json:"visit"`
	// Step is the call of a script the answer is for, when a script asked.
	Step int `json:"step,omitempty"`
	// Exit is the answer: FlowExitOK, FlowExitNo, or one the node names.
	Exit string `json:"exit"`
	Text string `json:"text,omitempty"`
	// First says the answer lets a node that reaches others begin.
	First bool `json:"first,omitempty"`
	// Covers are later nodes that reach others this yes is for as well.
	Covers []string `json:"covers,omitempty"`
	// Pick are the findings the answer is about, by their keys, where the user
	// left some out. Those are not taken along.
	Pick []string `json:"pick,omitempty"`
}

// What is done about a flow that makes no progress (6.2).
const (
	FlowTryHead = "head" // a fresh session
	FlowTryWay  = "way"  // back to the plan
	FlowTryUser = "user" // the user
)

// FlowMove leaves a visit by an exit. The visits it enters follow in the
// same change. A move made by hand may leave no visit: Target says where the
// flow is sent.
type FlowMove struct {
	Visit string `json:"visit,omitempty"`
	Exit  string `json:"exit,omitempty"`
	// Back says the flow goes back, and Target to which node.
	Back   bool   `json:"back,omitempty"`
	Target string `json:"target,omitempty"`
	Hand   bool   `json:"hand,omitempty"`
	How    string `json:"how,omitempty"`
	// Findings travel with the move; Sign is what stood open after this
	// round, by which going in circles is noticed.
	Findings []FlowFinding `json:"findings,omitempty"`
	Sign     string        `json:"sign,omitempty"`
	// Try is what Kong changed for lack of progress.
	Try string `json:"try,omitempty"`
	// Skipped says the node was passed over, and Why the reason.
	Skipped bool   `json:"skipped,omitempty"`
	Why     string `json:"why,omitempty"`
	// Off are the visits this move called off: what ran behind the node
	// gone back to, or what a judgement taken back had started.
	Off []string `json:"off,omitempty"`
	// With are the other ways that waited at a Join and leave with this
	// one.
	With []string `json:"with,omitempty"`
	// Past are nodes that reached others and lie behind the node gone back
	// to. They stay as they are.
	Past []string `json:"past,omitempty"`
}

// FlowOverrule counts a judged visit as passed, by the user's word.
type FlowOverrule struct {
	Visit string `json:"visit"`
	Why   string `json:"why,omitempty"`
}

// FlowSnapshot is the flow's folder as a visit was entered or left.
type FlowSnapshot struct {
	Visit string `json:"visit"`
	// Left says the visit was left; else it was entered.
	Left bool `json:"left,omitempty"`
	// Ref is the commit that holds the folder.
	Ref string `json:"ref"`
	// Kept marks the snapshot of what starting over dropped.
	Kept bool `json:"kept,omitempty"`
}

// What a visit waits for.
const (
	FlowWaitUser  = "user"  // an answer
	FlowWaitFirst = "first" // the user's yes before a node that reaches others
	FlowWaitFact  = "fact"  // a fact that is not true yet
	FlowWaitAway  = "away"  // a computer that is out of reach
	FlowWaitLimit = "limit" // an agent's usage limit
	FlowWaitStuck = "stuck" // no progress: the user decides
	FlowWaitHive  = "hive"  // its hive, which waits for the user
	// FlowWaitFolder is for the run's folder to take its work: with a time
	// while somebody is in a turn there, else for the user.
	FlowWaitFolder = "folder"
)

// FlowWait says a visit waits, for what, and until when where that is known.
type FlowWait struct {
	Visit   string `json:"visit"`
	For     string `json:"for"`
	Text    string `json:"text,omitempty"`
	UntilMs int64  `json:"until_ms,omitempty"`
	// Step is the call of a script that asks, and Answers what the user can
	// say to it. A node that asks has its own exits as answers.
	Step    int        `json:"step,omitempty"`
	Answers []FlowExit `json:"answers,omitempty"`
}

// FlowPause stops a flow until it is resumed.
type FlowPause struct {
	Why string `json:"why,omitempty"`
}

// FlowResume lets a paused flow go on.
type FlowResume struct{}

// How a flow ended.
const (
	FlowEnded   = "ended"   // it reached an End node
	FlowStopped = "stopped" // somebody ended it
)

// FlowEnd ends a flow.
type FlowEnd struct {
	How string `json:"how"`
	// Node is the End node it reached, and Name what that end is called.
	Node string `json:"node,omitempty"`
	Name string `json:"name,omitempty"`
	Why  string `json:"why,omitempty"`
}

// States of a flow.
const (
	FlowRunning = "running"
	FlowWaiting = "waiting" // for the user
	FlowPaused  = "paused"
	FlowOver    = "over"
)

// States of a node in a run.
const (
	FlowNodeTodo    = ""        // not reached
	FlowNodeRunning = "running" // its work runs, or Kong judges it
	FlowNodeAsking  = "asking"  // it waits for the user
	FlowNodeIdle    = "waiting" // it waits for a fact, a computer, or other ways
	FlowNodeDone    = "done"
	FlowNodeFailed  = "failed"  // it did not hold, and sent the flow back
	FlowNodeStale   = "stale"   // done before the flow went back; to be judged again
	FlowNodeKept    = "kept"    // it reached others, and going back did not undo it
	FlowNodePassed  = "skipped" // passed over
	FlowNodeOff     = "off"     // left out
)

// FlowVisit is one pass through a node, as a run shows it.
type FlowVisit struct {
	ID    string `json:"id"`
	Node  string `json:"node"`
	Round int    `json:"round"`
	From  string `json:"from,omitempty"`
	// State is one of the FlowNode* states.
	State string `json:"state"`
	// Exit is the exit it left by.
	Exit    string      `json:"exit,omitempty"`
	Back    bool        `json:"back,omitempty"`
	How     string      `json:"how,omitempty"`
	Fresh   bool        `json:"fresh,omitempty"`
	Hand    bool        `json:"hand,omitempty"`
	Say     string      `json:"say,omitempty"`
	Session *SessionRef `json:"session,omitempty"`
	Flows   []string    `json:"flows,omitempty"`
	// Hive is the hive its session leads or led for it.
	Hive string `json:"hive,omitempty"`
	// Copy is the folder of its own it works in.
	Copy *FlowCopy `json:"copy,omitempty"`
	// Agent is the agent its session runs on.
	Agent string `json:"agent,omitempty"`
	// Work is how its work stands (FlowWork*), and Nudges how many of its
	// turns ended without saying so.
	Work string `json:"work,omitempty"`
	// Use is what its turns used, and WorkMs how long they took together, or
	// its commands or its script.
	Use       ModelUse          `json:"use,omitzero"`
	WorkMs    int64             `json:"work_ms,omitempty"`
	Nudges    int               `json:"nudges,omitempty"`
	Head      int               `json:"head,omitempty"`
	EnteredMs int64             `json:"entered_ms"`
	LeftMs    int64             `json:"left_ms,omitempty"`
	Text      string            `json:"text,omitempty"`
	Results   map[string]string `json:"results,omitempty"`
	Shown     *FlowShown        `json:"shown,omitempty"`
	Facts     []FlowFact        `json:"facts,omitempty"`
	// Steps are the calls its script made, shortened; Log, the end of what
	// the script printed.
	Steps []FlowStep `json:"steps,omitempty"`
	Log   string     `json:"log,omitempty"`
	// Given are the findings it was entered with, Findings those it found.
	Given    []FlowFinding `json:"given,omitempty"`
	Findings []FlowFinding `json:"findings,omitempty"`
	// Wait says what it waits for.
	Wait *FlowWait `json:"wait,omitempty"`
	// Off says the visit was called off; Passed, that the user counted it
	// as passed, and PassedBy who said so.
	Off      bool         `json:"off,omitempty"`
	Passed   bool         `json:"passed,omitempty"`
	PassedBy *IssueAuthor `json:"passed_by,omitempty"`
	Skipped  bool         `json:"skipped,omitempty"`
	Why      string       `json:"why,omitempty"`
	Try      string       `json:"try,omitempty"`
	// With are the other ways that came into a Join and left with this
	// visit; Into is the visit a way that waited at a Join left with.
	With []string `json:"with,omitempty"`
	Into string   `json:"into,omitempty"`
	// Before and After are the snapshots of the folder as the visit was
	// entered and left; Kept, of what starting over from here dropped.
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
	Kept   string `json:"kept,omitempty"`
}

// FlowNodeState is where one node of a run stands.
type FlowNodeState struct {
	Node  string `json:"node"`
	State string `json:"state"`
	Round int    `json:"round,omitempty"`
	// Visit is its last visit that counts.
	Visit string `json:"visit,omitempty"`
}

// The letters of FlowSummary.Steps.
const (
	FlowStepDone = 'd'
	FlowStepNow  = 'n'
	FlowStepAsks = 'w' // the user is asked there
	FlowStepTodo = '.'
)

// FlowWireUse says how often a wire was taken.
type FlowWireUse struct {
	Wire  string `json:"wire"`
	Times int    `json:"times"`
}

// FlowChange is one change made to the drawing of a flow.
type FlowChange struct {
	Seq  int64       `json:"seq"`
	AtMs int64       `json:"at_ms"`
	By   IssueAuthor `json:"by"`
	Why  string      `json:"why,omitempty"`
	Ops  []FlowOp    `json:"ops"`
}

// FlowSummary is a flow in a list.
type FlowSummary struct {
	ID string `json:"id"`
	// Home is the device the flow lives on.
	Home     string    `json:"home,omitempty"`
	Owner    FlowOwner `json:"owner"`
	Name     string    `json:"name"`
	Template string    `json:"template,omitempty"`
	// TemplateHome is the computer that keeps Template, empty for Home.
	TemplateHome string        `json:"template_home,omitempty"`
	Version      int           `json:"version,omitempty"`
	Project      *IssueProject `json:"project,omitempty"`
	State        string        `json:"state"`
	// At are the names of the nodes it stands at, and Asks what the user
	// is asked, when it waits for them.
	At   []string `json:"at,omitempty"`
	Asks string   `json:"asks,omitempty"`
	// Answers are the answers the question takes, when a script asks and
	// names its own.
	Answers []FlowExit `json:"answers,omitempty"`
	// Why says why it is paused, when a reason was given.
	Why   string `json:"why,omitempty"`
	Round int    `json:"round,omitempty"`
	// Steps says in a letter each how far its nodes are, in the order of the
	// work.
	Steps string `json:"steps,omitempty"`
	// Stage is the task stage of the node it stands at, and Stages those it
	// can be sent back to, in the order of the work.
	Stage       string   `json:"stage,omitempty"`
	Stages      []string `json:"stages,omitempty"`
	EndedHow    string   `json:"ended_how,omitempty"`
	EndName     string   `json:"end_name,omitempty"`
	StartedAtMs int64    `json:"started_at_ms"`
	UpdatedAtMs int64    `json:"updated_at_ms"`
	EndedAtMs   int64    `json:"ended_at_ms,omitempty"`
	LastSeq     int64    `json:"last_seq"`
	// TaskSeq is the record that said which task it counts for, 0 for the
	// start.
	TaskSeq int64 `json:"task_seq,omitempty"`
	// Use is what all its turns used.
	Use ModelUse `json:"use,omitzero"`
}

// Called is what a run is called: what it belongs to, or its own name. The run
// of a Bot is one of many, so its own name says more.
func (s FlowSummary) Called() string {
	if s.Owner.Title != "" && s.Owner.Kind != FlowOwnerBot {
		return s.Owner.Title
	}
	return s.Name
}

// Flow is a whole flow, as a run is shown.
type Flow struct {
	FlowSummary
	Wanted   string    `json:"wanted,omitempty"`
	Chosen   string    `json:"chosen,omitempty"`
	Folder   string    `json:"folder,omitempty"`
	Worktree bool      `json:"worktree,omitempty"`
	Branch   string    `json:"branch,omitempty"`
	Mode     string    `json:"mode,omitempty"`
	Who      FlowAgent `json:"who,omitzero"`
	// Allowed are the nodes that reach others and need no yes of their own.
	Allowed []string `json:"allowed,omitempty"`
	// Limit is how many tokens it may use before it asks the user.
	Limit   int64           `json:"limit,omitempty"`
	Drawing FlowDrawing     `json:"drawing"`
	Marks   []FlowMark      `json:"marks,omitempty"`
	Nodes   []FlowNodeState `json:"nodes,omitempty"`
	Visits  []FlowVisit     `json:"visits,omitempty"`
	Wires   []FlowWireUse   `json:"wires,omitempty"`
	Changes []FlowChange    `json:"changes,omitempty"`
	// Fits are the nodes in which the run differs from what it began as.
	Fits []FlowFit `json:"fits,omitempty"`
	// Remarks are matters of taste the judges left for the user.
	Remarks []FlowFinding `json:"remarks,omitempty"`
	// Filed are the findings that are tasks of their own now.
	Filed []FlowFiled `json:"filed,omitempty"`
	// Hook is the address for calls from outside, where a node listens for
	// one, and Calls are those that came, shortened.
	Hook  *BotWebhook `json:"hook,omitempty"`
	Calls []FlowCall  `json:"calls,omitempty"`
}
