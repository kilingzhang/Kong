package agentproto

// SessionSchedulers holds the orthogonal built-in scheduler states plus
// provider-owned schedule mirrors. When all built-in pointers are nil (default),
// the session runs in standard single-model mode.
type SessionSchedulers struct {
	Goal         *GoalState         `json:"goal,omitempty"`
	Orchestrator *OrchestratorState `json:"orchestrator,omitempty"`
	Room         *RoomBinding       `json:"room,omitempty"`
	ClaudeCron   *ClaudeCronState   `json:"claude_cron,omitempty"`
	// Flow marks the session that does a node of a Workflow run.
	Flow *FlowSeat `json:"flow,omitempty"`
}

// Clone returns a deep copy of SessionSchedulers.
func (sc SessionSchedulers) Clone() SessionSchedulers {
	return SessionSchedulers{
		Goal:         sc.Goal.Clone(),
		Orchestrator: sc.Orchestrator.Clone(),
		Room:         sc.Room.Clone(),
		ClaudeCron:   sc.ClaudeCron.Clone(),
		Flow:         sc.Flow.Clone(),
	}
}
