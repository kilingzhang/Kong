package agentchat

import "kong/internal/agentproto"

// A run of a Workflow that a message starts (docs/specs/workflows.md 4.7).

// FlowPlace is where a message would start a run: a project, on the computer
// that has it.
type FlowPlace struct {
	ServerID  string
	ProjectID string
}

// FlowPick names a Workflow and the computer that keeps it. Exact has just that
// one run, and not the version that stands in for it in the project.
type FlowPick struct {
	ServerID string
	ID       string
	Exact    bool
}

// FlowOffer is a Workflow that a message can start.
type FlowOffer struct {
	FlowPick
	Name, About string
	// Steps lead from its start to its end.
	Steps []FlowStep
	// Broken says what keeps it from being started, "" for nothing.
	Broken string
}

// FlowStep is a node on the way through a Workflow. Yours says that the user
// decides there.
type FlowStep struct {
	Name  string
	Yours bool
}

// FlowTurn is the Workflow that a message starts: what the computer of the
// chat is asked for, and where the message box had it from.
type FlowTurn struct {
	Begin agentproto.FlowBegin
	Place FlowPlace
	Pick  FlowPick
	// Page says that the message box stands on the Workflow page, which goes on
	// to the run.
	Page bool
}
