package agentproto

// What a run costs (docs/specs/workflows.md 8.5).

// FlowSpent is what one turn that worked for a visit used: a turn of its
// session, of a member of its hive, of a session its script started, or of a
// run inside its node.
type FlowSpent struct {
	Visit string   `json:"visit"`
	Use   ModelUse `json:"use,omitzero"`
	// WorkMs is how long the turn took.
	WorkMs int64 `json:"work_ms,omitempty"`
}

// The calls of a script that wait for somebody or for the clock: that time is
// not worked (FlowStep.Call).
const (
	FlowCallAgent = "agent"
	FlowCallAsk   = "ask"
	FlowCallWait  = "wait"
)

// FlowLimit is how many tokens a run may use before it asks the user, 0 for
// as many as it takes.
type FlowLimit struct {
	Tokens int64 `json:"tokens"`
}
