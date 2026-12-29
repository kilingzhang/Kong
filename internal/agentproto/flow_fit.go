package agentproto

// How a node of a run differs from the Workflow the run began as.
const (
	// FlowFitAdded: the Workflow has no such node.
	FlowFitAdded = "added"
	// FlowFitOut: left out, switched off or taken out of the drawing.
	FlowFitOut = "out"
	// FlowFitOn: the Workflow leaves it out, and this run does it.
	FlowFitOn = "on"
	// FlowFitChanged: what it is told, who does it, or how it is judged.
	FlowFitChanged = "changed"
	// FlowFitWays: only where its exits lead.
	FlowFitWays = "ways"
)

// FlowFit is one node in which a run differs from the Workflow it began
// as, with the last change that made it so.
type FlowFit struct {
	Node string `json:"node"`
	Name string `json:"name"`
	Kind string `json:"kind"`
	How  string `json:"how"`
	// Gone says a node that was left out is no longer in the drawing.
	Gone bool        `json:"gone,omitempty"`
	By   IssueAuthor `json:"by"`
	Why  string      `json:"why,omitempty"`
	AtMs int64       `json:"at_ms,omitempty"`
	// Kept says the Workflow has it too by now.
	Kept bool `json:"kept,omitempty"`
	// Runs is how many runs of the Workflow made this change, this one
	// counted, where that is enough for Kong to offer it to the Workflow:
	// the Workflow has it not, and the user did not say no to it.
	Runs int `json:"runs,omitempty"`
}

// What a version of a Workflow says it changed when it took what a run did
// to a node, with the node's name. The app reads them back to say so in the
// reader's language.
const (
	FlowChangedRunAdded   = "From a run: added %s."
	FlowChangedRunOut     = "From a run: left out %s."
	FlowChangedRunOn      = "From a run: switched on %s."
	FlowChangedRunChanged = "From a run: changed %s."
	FlowChangedRunWays    = "From a run: new ways from %s."
)
