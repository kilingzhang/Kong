package agentproto

// What a chat beside the canvas is about (docs/specs/workflows.md 4.8).
const (
	// FlowTalkNew: the chat makes a Workflow that is not there yet.
	FlowTalkNew = "new"
	// FlowTalkWorkflow: what the user says there changes a Workflow.
	FlowTalkWorkflow = "workflow"
	// FlowTalkRun: what the user says there changes a run that no chat
	// started, such as one of a schedule.
	FlowTalkRun = "run"
)

// FlowTalk marks a chat as the one in which the user says how a Workflow or a
// run is to be.
type FlowTalk struct {
	// About is one of FlowTalkNew, FlowTalkWorkflow, and FlowTalkRun, empty for
	// any other chat.
	About string `json:"about,omitempty"`
	// ID is the Workflow or the run, and Home the device that keeps it, empty
	// for the one that keeps the chat.
	ID   string `json:"id,omitempty"`
	Home string `json:"home,omitempty"`
	// Project is the project a new Workflow is for, empty for every one.
	Project string `json:"project,omitempty"`
}

// HasPlaces reports whether the nodes of a drawing were given places. One
// whose nodes all lie at the same point was not: the canvas lays it out.
func (d FlowDrawing) HasPlaces() bool {
	for _, n := range d.Nodes[min(1, len(d.Nodes)):] {
		if n.X != d.Nodes[0].X || n.Y != d.Nodes[0].Y {
			return true
		}
	}
	return false
}
