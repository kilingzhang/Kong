package agentproto

// SessionSchedulers holds the three orthogonal built-in scheduler states plus
// provider-owned schedule mirrors. When all built-in pointers are nil (default),
// the session runs in standard single-model mode.
type SessionSchedulers struct {
	Goal         *GoalState         `json:"goal,omitempty"`
	Orchestrator *OrchestratorState `json:"orchestrator,omitempty"`
	Swarm        *SwarmBinding      `json:"swarm,omitempty"`
	ClaudeCron   *ClaudeCronState   `json:"claude_cron,omitempty"`
}

// Clone returns a deep copy of SessionSchedulers.
func (sc SessionSchedulers) Clone() SessionSchedulers {
	return SessionSchedulers{
		Goal:         sc.Goal.Clone(),
		Orchestrator: sc.Orchestrator.Clone(),
		Swarm:        sc.Swarm.Clone(),
		ClaudeCron:   sc.ClaudeCron.Clone(),
	}
}
