package agentproto

// A sentence of the user stands for a choice (docs/specs/workflows.md 4.7,
// 7.2): what they write under a question is an answer to it, and what they
// want done picks the Workflow that does it. The app lists what there is to
// choose from, and a model says which one the words mean. The app shows that
// before anything is sent.

// What FlowChoose is asked for.
const (
	// FlowChooseAnswer: what the user means with what they write under a
	// question of a run.
	FlowChooseAnswer = "answer"
	// FlowChooseWorkflow: which Workflow fits what the user wants done.
	FlowChooseWorkflow = "workflow"
)

// FlowChoose asks which of Options the words of the user mean.
type FlowChoose struct {
	For  string `json:"for"`
	Text string `json:"text"`
	// About is what the words answer to: the question with what the user sees.
	About   string       `json:"about,omitempty"`
	Options []FlowChoice `json:"options"`
}

// FlowChoice is one thing the words can mean.
type FlowChoice struct {
	Key   string `json:"key"`
	Name  string `json:"name"`
	About string `json:"about,omitempty"`
}

// FlowChosen is the choice, with a few words on why in the language the user
// writes in.
type FlowChosen struct {
	Key string `json:"key"`
	Why string `json:"why,omitempty"`
}

// FlowAnswerInChat is a message in a chat that answers a run.
type FlowAnswerInChat struct {
	// Act is an answer to a node that asks, or the way back.
	Act FlowAct `json:"act"`
	// Home is the computer that keeps the run, empty for the chat's own.
	Home string `json:"home,omitempty"`
}
