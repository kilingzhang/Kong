package agentproto

// A Workflow run stays on the computer of its project, and the session of a
// node lives on the computer that runs its agent. This is what the two tell
// each other when they are not the same one. See docs/specs/workflows.md 8.1
// and docs/specs/chat-home.md 8.

const (
	// PeerNoteFlowNews tells the session of a node what its run has for it.
	PeerNoteFlowNews = "flow_news"
	// PeerNoteFlowReport tells a run what the session of a node did.
	PeerNoteFlowReport = "flow_report"
	// PeerNoteFlowStands tells the computer of the chat or the Bot that a run
	// belongs to how the run stands.
	PeerNoteFlowStands = "flow_stands"
)

// FlowStands is how a run stands, for the chat or the Bot it belongs to. The
// computer of that one keeps the last word of it, so it knows its runs also
// while the computer that has them is off.
type FlowStands struct {
	// Flow is the run. One that was removed has ended at -1.
	Flow FlowSummary `json:"flow"`
	// News says that the chat or the Bot is to hear of it now.
	News bool `json:"news,omitempty"`
	// Node asks the user, or waits for their yes, and takes these Answers. A
	// run that was paused takes one without a node.
	Node    string     `json:"node,omitempty"`
	Answers []FlowExit `json:"answers,omitempty"`
	Branch  string     `json:"branch,omitempty"`
	// InWords is what it asks the user, with what they need to answer it, or
	// what came of it, for the agent of the chat or the Bot.
	InWords string `json:"in_words,omitempty"`
	// Digest is what its nodes found, for a Bot that is told of it.
	Digest string `json:"digest,omitempty"`
	// Said is what a script of it has for the user.
	Said *FlowSaid `json:"said,omitempty"`
}

// FlowSaid is a message that a script of a run has for the user. Change is the
// call that said it, so that it is passed on once.
type FlowSaid struct {
	Node   string `json:"node"`
	Text   string `json:"text"`
	Change string `json:"change"`
}

// FlowChatStart has a computer start the session of a node.
type FlowChatStart struct {
	// Host is the computer that holds the run and its project.
	Host      string `json:"host"`
	ProjectID string `json:"project_id"`
	Title     string `json:"title,omitempty"`
	Mode      string `json:"mode,omitempty"`
	// Worktree, Lease and Branch are the folder of the run's own.
	Worktree string `json:"worktree,omitempty"`
	Lease    string `json:"lease,omitempty"`
	Branch   string `json:"branch,omitempty"`
	// Who is the agent the node asks for, and Like the one to take when it
	// names none and that computer has it.
	Who  FlowAgent `json:"who,omitzero"`
	Like FlowAgent `json:"like,omitzero"`
	// SpawnedBy is the chat the run was started from.
	SpawnedBy SessionRef    `json:"spawned_by,omitzero"`
	BotID     string        `json:"bot_id,omitempty"`
	BotHost   string        `json:"bot_host,omitempty"`
	Issue     *IssueBinding `json:"issue,omitempty"`
	Flow      string        `json:"flow"`
	Node      string        `json:"node"`
	Schedule  string        `json:"schedule,omitempty"`
}

// FlowNews is what a run tells the session of a node. It names the node every
// time, so a session that missed something learns where it belongs.
type FlowNews struct {
	SessionID string `json:"session_id"`
	Flow      string `json:"flow"`
	Node      string `json:"node,omitempty"`
	// Wake starts a turn with this prompt. A session in a turn is not woken:
	// the run hears how that one ends.
	Wake string `json:"wake,omitempty"`
	// Stop ends the turn the session is in for the run.
	Stop bool `json:"stop,omitempty"`
	// Over says that the run needs the session no more: it is over, or another
	// session has the node now.
	Over bool `json:"over,omitempty"`
}

// FlowReport is what a run hears of the session of a node. One of Turn,
// Failed, Lost and Gone is set.
type FlowReport struct {
	SessionID string `json:"session_id"`
	Flow      string `json:"flow"`
	// Turn is how a turn ended, or without a TurnID why none could start.
	Turn *FlowTurnEnd `json:"turn,omitempty"`
	// Lost says a wake or a turn came to nothing through no doing of the
	// session, such as when its computer restarted.
	Lost bool `json:"lost,omitempty"`
	// Gone says the session does not exist any more, or was put away.
	Gone bool `json:"gone,omitempty"`
}

// FlowTurnEnd is what a run goes by when a turn of a node's session ended.
type FlowTurnEnd struct {
	TurnID string `json:"turn_id,omitempty"`
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
	// Limited says that its agent reached its usage limit.
	Limited bool `json:"limited,omitempty"`
	// Said is what the turn said last.
	Said string `json:"said,omitempty"`
	// Changed says that the turn changed files.
	Changed bool     `json:"changed,omitempty"`
	Use     ModelUse `json:"use,omitzero"`
	WorkMs  int64    `json:"work_ms,omitempty"`
}

// FlowTurn is the run's part of a turn of the session of a node.
type FlowTurn struct {
	Brief string `json:"brief"`
}
