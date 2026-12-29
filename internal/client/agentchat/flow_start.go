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

// FlowOffer is a Workflow that a message can start. The one without an ID is
// Auto: what the message says picks the Workflow.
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

// Auto reports whether the words of the message pick the Workflow.
func (o FlowOffer) Auto() bool { return o.ID == "" }

// FlowFit is the Workflow that Auto picks for what stands in a message box. One
// without an ID is none yet.
type FlowFit struct {
	FlowOffer
	// Why it fits, in a few words of the language the user writes in. It is
	// empty where nobody could say, and the usual Workflow stands in.
	Why string
	// Known says that it is picked for the words as they stand now, and not for
	// what stood there before.
	Known bool
	// Go says that the message was sent before that, and that it goes now.
	Go bool
}

// FlowTurn is the Workflow that a message starts: what the computer of the
// chat is asked for, and where the message box had it from.
type FlowTurn struct {
	Begin agentproto.FlowBegin
	Place FlowPlace
	Pick  FlowPick
}

// FlowAsk is a question of a run that the next message of a chat answers.
type FlowAsk struct {
	Run string
	// Placeholder is what stands in the empty message box.
	Placeholder string
	// Go says that the message was sent before its words were read, and that
	// they are now: it goes.
	Go bool
}

// FlowReply is what a message does that is sent under such a question.
type FlowReply struct {
	// ToChat has it go to the agent of the chat as any other message.
	ToChat bool
	// Act is what it does to the run, which ServerID keeps. With neither of
	// them the message stays in the box.
	Act      *agentproto.FlowAct
	ServerID string
}
