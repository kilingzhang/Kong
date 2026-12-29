package agentproto

// FlowNotice tells the user that a run needs them which no chat follows: one a
// schedule or a task started, or whose chat is gone (docs/specs/workflows.md 7.3).
type FlowNotice struct {
	Flow string `json:"flow"`
	// Title is what the run is called.
	Title string `json:"title,omitempty"`
	// Says is what the question is about, in the words of the agent or of the
	// user's own Workflow. Empty, it says only that the run waits.
	Says string `json:"says,omitempty"`
	// Paused says that the run stands still and asks nothing.
	Paused bool  `json:"paused,omitempty"`
	AtMs   int64 `json:"at_ms,omitempty"`
	// Clear takes back what was told of the run: it goes on, or is over.
	Clear bool `json:"clear,omitempty"`
	// ClientIDs are the apps that show it. The others ignore it.
	ClientIDs []string `json:"client_ids,omitempty"`
}
