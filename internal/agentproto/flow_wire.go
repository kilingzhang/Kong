package agentproto

// What the app, the CLI, and the agents' flow tool send to the engine of
// Workflows (docs/specs/workflows.md 9). Who does it, and the user's words
// behind it, are filled in by the computer that takes the call.

// Where a run works.
const (
	// FlowFolderOwn is a worktree of the run's own on its own branch.
	FlowFolderOwn = "own"
	// FlowFolderProject is the project's folder, which others change too.
	FlowFolderProject = "project"
)

// FlowBegin starts a run.
type FlowBegin struct {
	// Change is the ID the sender gave this, so that it happens once.
	Change string    `json:"change"`
	Owner  FlowOwner `json:"owner"`
	// Template is the Workflow to run, in its newest version or in Version;
	// Drawing runs nodes and wires that are kept under no name instead.
	Template string       `json:"template,omitempty"`
	Version  int          `json:"version,omitempty"`
	Drawing  *FlowDrawing `json:"drawing,omitempty"`
	// TemplateHome is the computer that keeps Template when that is not the
	// one of the run. Drawing is then that Workflow, whole (Whole of
	// FlowTemplateGetInput).
	TemplateHome string `json:"template_home,omitempty"`
	Name         string `json:"name,omitempty"`
	// Wanted is what the work is to reach.
	Wanted string `json:"wanted,omitempty"`
	// ProjectID is the project on the computer that keeps the run.
	ProjectID string `json:"project_id,omitempty"`
	// From is the chat it is started from: its folder, permission mode, and
	// agent count where nothing else is said.
	From string `json:"from,omitempty"`
	// Folder is FlowFolderOwn or FlowFolderProject; left out, a project
	// with Git gets a folder of the run's own.
	Folder string `json:"folder,omitempty"`
	// Base is what a folder of its own starts from; left out, that is what
	// the chat From or the project works on. Checkout is another folder with
	// the project's code, to work in as the project's own.
	Base     *FlowBase `json:"base,omitempty"`
	Checkout string    `json:"checkout,omitempty"`
	Mode     string    `json:"mode,omitempty"`
	Who      FlowAgent `json:"who,omitzero"`
	// Allowed are the nodes that reach others the user says yes to now.
	Allowed []string `json:"allowed,omitempty"`
	// Files are what the user attached, on the computer of the owner's chat.
	Files []string `json:"files,omitempty"`
	// Chosen says why Kong picked this Workflow, when the user left that to it.
	Chosen string `json:"chosen,omitempty"`
}

// FlowMessage is a message of the user that started a run in a chat, as the
// chat shows it. The agent of the chat got no turn for it.
type FlowMessage struct {
	TurnID string   `json:"turn_id"`
	Item   TurnItem `json:"item"`
}

// FlowChatOutput is a run that was started with a message in a chat.
type FlowChatOutput struct {
	Session Session     `json:"session"`
	Flow    Flow        `json:"flow"`
	Message FlowMessage `json:"message"`
}

// FlowBase is the branch the folder of a run starts from.
type FlowBase struct {
	// Ref is that branch, "" for the main one of the project.
	Ref string `json:"ref,omitempty"`
	// FromOrigin takes it as it is on the server, not as it is here.
	FromOrigin bool `json:"from_origin,omitempty"`
}

// What somebody does to a run by hand.
const (
	FlowDoPause  = "pause"
	FlowDoResume = "resume"
	FlowDoEnd    = "end"
	// FlowDoBack sends it back to Node, going on (How empty) or starting
	// over (FlowStartOver), with Text as the finding.
	FlowDoBack = "back"
	// FlowDoAgain runs Node once more; FlowDoPass counts it as passed.
	FlowDoAgain = "again"
	FlowDoPass  = "pass"
	FlowDoSkip  = "skip"
	// FlowDoGive has Who do Node from now on. When the run stands at it, the
	// session that does it now is taken off it, and a new one goes on.
	FlowDoGive = "give"
	// FlowDoAnswer answers what Node asks with Exit.
	FlowDoAnswer = "answer"
	// FlowDoChange changes the drawing with Ops.
	FlowDoChange = "change"
	// FlowDoRestore puts Node back to what the run began with: one that was
	// left out comes back, one that was added goes, one that was changed is
	// as it was, with the wires that changed for it.
	FlowDoRestore = "restore"
	// FlowDoLimit has the run ask the user once it used Tokens, 0 for never.
	FlowDoLimit = "limit"
)

// FlowAct is one thing done to a run by hand.
type FlowAct struct {
	Flow   string `json:"flow"`
	Change string `json:"change,omitempty"`
	Do     string `json:"do"`
	Node   string `json:"node,omitempty"`
	// Stage is a stage of the run's task, in place of Node: the run goes back
	// to the first node of it.
	Stage string `json:"stage,omitempty"`
	How   string `json:"how,omitempty"`
	Exit  string `json:"exit,omitempty"`
	// Text is the reason, the sentence that becomes the finding, or what
	// the user wrote with an answer.
	Text string `json:"text,omitempty"`
	// Covers are later nodes that reach others an answer is a yes for too.
	Covers []string `json:"covers,omitempty"`
	// Pick are the findings an answer is about, by their keys; none is all.
	Pick []string `json:"pick,omitempty"`
	Ops  []FlowOp `json:"ops,omitempty"`
	// Places marks a change that only moved nodes on the canvas.
	Places bool `json:"places,omitempty"`
	// Tokens is the limit of FlowDoLimit.
	Tokens int64 `json:"tokens,omitempty"`
	// Who does the node after FlowDoGive. What it leaves out stays as it is.
	Who *FlowAgent `json:"who,omitempty"`
}

// What the session of a node says about its node.
const (
	FlowSayDone    = "done"
	FlowSayStuck   = "stuck"
	FlowSayVerdict = "verdict"
)

// FlowSay is what the session of a node says: its node is finished, it
// cannot be done this way, or what it found as a judge.
type FlowSay struct {
	Say string `json:"say"`
	// Text is the few lines for the next node, or why it is stuck.
	Text    string            `json:"text,omitempty"`
	Results map[string]string `json:"results,omitempty"`
	// Shown is what it gives the user to read.
	Shown *FlowShown `json:"shown,omitempty"`
	// Of a verdict.
	Holds    bool          `json:"holds,omitempty"`
	Reason   string        `json:"reason,omitempty"`
	Findings []FlowFinding `json:"findings,omitempty"`
}

// What the app reads and writes of the Workflows and runs of a computer
// (the agent.flow.* calls).

// FlowListOutput lists the runs whose home is a computer, the last changed
// first.
type FlowListOutput struct {
	Flows []FlowSummary `json:"flows"`
}

// FlowGetInput names a run.
type FlowGetInput struct {
	ID string `json:"id"`
}

// FlowOutput is a whole run. Sharing are the other runs that work in the same
// folder, when that folder is not the run's own.
type FlowOutput struct {
	Flow    Flow          `json:"flow"`
	Sharing []FlowSummary `json:"sharing,omitempty"`
}

// FlowRecordsInput asks for the records of a run after a sequence.
type FlowRecordsInput struct {
	ID    string `json:"id"`
	After int64  `json:"after,omitempty"`
}

// FlowRecordsOutput are records of a run, in order.
type FlowRecordsOutput struct {
	Records []FlowRecord `json:"records"`
}

// FlowTry asks what a rule or a script would do. It changes no run
// (docs/specs/workflows.md 3.6).
type FlowTry struct {
	// Flow is the run it is tried in. Template names a Workflow instead: a
	// rule is tried on its runs, a script in the folder of the run that began
	// last.
	Flow     string `json:"flow,omitempty"`
	Template string `json:"template,omitempty"`
	// Node is the node it stands at, or is to stand at.
	Node string `json:"node"`
	// Rule is the expression to try, and Cond where it stands at its node:
	// an index among what the node holds on, FlowCondNeeded, or FlowCondRule.
	Rule string `json:"rule,omitempty"`
	Cond int    `json:"cond,omitempty"`
	// Script is tried when no rule is given: this one, else the node's own.
	// Fields are the fields it is handed and Exits the exits it may name,
	// else the node's.
	Script *FlowScript       `json:"script,omitempty"`
	Fields map[string]string `json:"fields,omitempty"`
	Exits  []FlowExit        `json:"exits,omitempty"`
	// ProjectID is the project whose files a rule is held against.
	ProjectID string `json:"project_id,omitempty"`
}

// FlowTried is what a trial came to.
type FlowTried struct {
	// Cases are what a rule gives: over what the run knows now, and over
	// what earlier decisions at its node were handed, newest first.
	Cases []FlowTriedCase `json:"cases,omitempty"`
	// What a script left in a trial run in the run's folder. Steps are its
	// calls; those a trial leaves out are marked.
	Exit    string            `json:"exit,omitempty"`
	Text    string            `json:"text,omitempty"`
	Results map[string]string `json:"results,omitempty"`
	Log     string            `json:"log,omitempty"`
	Steps   []FlowStep        `json:"steps,omitempty"`
	// Failed says why the script did not hold up.
	Failed string `json:"failed,omitempty"`
	// Picks says which files a rule looks at, nil for one that does not tell
	// files apart.
	Picks *FlowPicks `json:"picks,omitempty"`
}

// FlowPicks are the files of a project that make a difference to a rule: how
// many, and where the most of them lie, folders with a slash behind them. More
// says that there are other places.
type FlowPicks struct {
	Project string   `json:"project"`
	Files   int      `json:"files"`
	Places  []string `json:"places,omitempty"`
	More    bool     `json:"more,omitempty"`
}

// FlowTriedCase is one time a rule was tried on.
type FlowTriedCase struct {
	Flow  string `json:"flow,omitempty"`
	Name  string `json:"name,omitempty"`
	Round int    `json:"round,omitempty"`
	AtMs  int64  `json:"at_ms,omitempty"`
	// Now marks what the run knows now.
	Now bool `json:"now,omitempty"`
	// Gives is what the rule comes to, as JSON, or Err why it could not be
	// worked out.
	Gives string `json:"gives,omitempty"`
	Err   string `json:"err,omitempty"`
	// Was is what was decided then, at the same place of the node.
	Was string `json:"was,omitempty"`
}

// FlowWrite asks for the code of a rule or of a script, written from the
// words it stands under.
type FlowWrite struct {
	// Flow or Template is the drawing the node stands in.
	Flow     string `json:"flow,omitempty"`
	Template string `json:"template,omitempty"`
	// Node is the node as it stands, with the words. Script says its script
	// is wanted; else the rule at Cond: an index among what the node holds
	// on, FlowCondNeeded, or FlowCondRule.
	Node   FlowNode `json:"node"`
	Script bool     `json:"script,omitempty"`
	Cond   int      `json:"cond,omitempty"`
	// Fields are the fields of the kind of the user's own the script is
	// written for, as the kind names them.
	Fields []FlowField `json:"fields,omitempty"`
	// Words ask for a whole node of the user's own instead: what it is called,
	// what is filled in, its exits, and its script. Own is the one that the
	// words change, where there is one.
	Words string    `json:"words,omitempty"`
	Own   *FlowKind `json:"own,omitempty"`
	// Language is the tag of the language the app speaks.
	Language string `json:"language,omitempty"`
	// ProjectID is the project the code works in next, whose folders a rule can
	// name; Everywhere says it goes with others too.
	ProjectID  string `json:"project_id,omitempty"`
	Everywhere bool   `json:"everywhere,omitempty"`
}

// FlowWritten is what was written from the words: a rule, a script with what
// it has to be granted, or a whole node of the user's own.
type FlowWritten struct {
	Rule   string      `json:"rule,omitempty"`
	Script *FlowScript `json:"script,omitempty"`
	Kind   *FlowKind   `json:"kind,omitempty"`
	// Cannot says instead why no code can do what the words ask for, and what
	// does: whether work is good is for a review, not for a rule.
	Cannot string `json:"cannot,omitempty"`
}

// FlowWriteOutput carries what was written.
type FlowWriteOutput struct {
	Written FlowWritten `json:"written"`
}

// FlowKindInput keeps a node of the user's own: a new one without an ID,
// else its next version.
type FlowKindInput struct {
	Kind FlowKind `json:"kind"`
}

// FlowKindOutput is a node of the user's own as it was kept.
type FlowKindOutput struct {
	Kind FlowKind `json:"kind"`
}

// FlowTryOutput answers a trial.
type FlowTryOutput struct {
	Tried FlowTried `json:"tried"`
}

// FlowShelfOutput is what a computer has to draw runs from: the Workflows,
// those that come with Kong included, and the user's own kinds of nodes.
type FlowShelfOutput struct {
	Templates []FlowTemplate `json:"templates"`
	Kinds     []FlowKind     `json:"kinds,omitempty"`
	// Chooses says that the computer has a model that tells which choice the
	// words of the user mean (FlowChoose).
	Chooses bool `json:"chooses,omitempty"`
}

// FlowTemplateGetInput names a Workflow: its newest version, or Version.
// Versions asks for all of its versions too.
type FlowTemplateGetInput struct {
	ID       string `json:"id"`
	Version  int    `json:"version,omitempty"`
	Versions bool   `json:"versions,omitempty"`
	// Whole asks for it with everything it needs to run on another computer:
	// the scripts of the user's own nodes and the Workflows inside it.
	Whole bool `json:"whole,omitempty"`
}

// FlowTemplateOutput is a Workflow with what does not add up in it.
type FlowTemplateOutput struct {
	Template FlowTemplate   `json:"template"`
	Marks    []FlowMark     `json:"marks,omitempty"`
	Versions []FlowTemplate `json:"versions,omitempty"`
}

// FlowTakeInput names what a run did to one node: to put it into the
// Workflow the run began as, from now on, or to say that it is not wanted
// there.
type FlowTakeInput struct {
	Flow string `json:"flow"`
	Node string `json:"node"`
}

// FlowTemplateSaveInput keeps a Workflow: a new one without an ID or with
// the ID of one that comes with Kong, else its next version.
type FlowTemplateSaveInput struct {
	Template FlowTemplate `json:"template"`
	// Changed says what this version changed.
	Changed string `json:"changed,omitempty"`
	// Place has one of the user's own count for the project of Template from
	// now on, or for every project where that names none. Else it stays where
	// it is.
	Place bool `json:"place,omitempty"`
}
