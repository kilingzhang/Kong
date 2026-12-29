package agentproto

// A sentence of the user changes a drawing (docs/specs/workflows.md 4.5). The
// app sends the drawing as its canvas has it and what the words are about, and
// a model answers with the change. Nothing is kept by the call: the app puts
// the change on the canvas, where the user sees it and takes it back at a
// press.

// What FlowDraw is asked for.
const (
	// FlowDrawChange: the words say what is to be otherwise.
	FlowDrawChange = "change"
	// FlowDrawStep: they say what is to happen besides, and Node or Wire where.
	FlowDrawStep = "step"
	// FlowDrawHolds: they say what has to hold for Node.
	FlowDrawHolds = "holds"
	// FlowDrawNeeded: they say when Node is needed at all.
	FlowDrawNeeded = "needed"
	// FlowDrawJudge: they are what the rule or the script of Node was to tell,
	// and no code can. A node that can comes in its place.
	FlowDrawJudge = "judge"
	// FlowDrawMend: there may be no words. What does not add up is put right.
	FlowDrawMend = "mend"
	// FlowDrawKeep: the drawing is how one run went, and becomes a Workflow for
	// work like it, with a name.
	FlowDrawKeep = "keep"
)

// FlowDraw asks for a change to a drawing.
type FlowDraw struct {
	For   string `json:"for"`
	Words string `json:"words,omitempty"`
	// Name and About are what the Workflow is called and what is said about it.
	Name  string `json:"name,omitempty"`
	About string `json:"about,omitempty"`
	// Drawing is the drawing with what the canvas has and nobody kept yet, its
	// texts as the user reads them.
	Drawing FlowDrawing `json:"drawing"`
	// Node is the node that the words are about, or that a new one goes behind,
	// and Wire the wire that a new one goes into.
	Node string `json:"node,omitempty"`
	Wire string `json:"wire,omitempty"`
	// Passed are the nodes that a run is through with or works on.
	Passed []string `json:"passed,omitempty"`
	// Language is the tag of the language the app speaks.
	Language string `json:"language,omitempty"`
	// Keeps says that the computer that is asked keeps the Workflow: the user's
	// own kinds of nodes are there. ProjectID is a project there that the next
	// run works in, whose commands a condition can name, and Everywhere says
	// that the Workflow is for every project.
	Keeps      bool   `json:"keeps,omitempty"`
	ProjectID  string `json:"project_id,omitempty"`
	Everywhere bool   `json:"everywhere,omitempty"`
}

// FlowDrawn is the change: Ops, and the drawing with them in it. Without Ops
// the model did nothing, and Say asks for what it has to know.
type FlowDrawn struct {
	Ops     []FlowOp    `json:"ops,omitempty"`
	Drawing FlowDrawing `json:"drawing"`
	// Say says in a sentence what happens now that did not before, in the
	// language of the user.
	Say string `json:"say,omitempty"`
	// Name and About are new ones, where the words gave the Workflow others.
	Name  string `json:"name,omitempty"`
	About string `json:"about,omitempty"`
}
