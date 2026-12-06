package agentproto

import "slices"

// UsageLimitRecoveryState tracks persisted automatic cooldown continuation for
// rate-limited Claude or Codex sessions across daemon restarts.
type UsageLimitRecoveryState struct {
	Engine             string `json:"engine,omitempty"`
	ProviderInstanceID string `json:"provider_instance_id,omitempty"`
	Model              string `json:"model,omitempty"`
	ResetAt            string `json:"reset_at,omitempty"`
	Attempt            int    `json:"attempt,omitempty"`
	ArmedAtMs          int64  `json:"armed_at_ms,omitempty"`
	LastError          string `json:"last_error,omitempty"`
	Generation         uint64 `json:"generation,omitempty"`
}

// PersistedBackgroundTask records a background task or subagent checkpointed
// across a server shutdown or restart.
type PersistedBackgroundTask struct {
	ID          string `json:"id,omitempty"`
	Kind        string `json:"kind,omitempty"`
	Label       string `json:"label,omitempty"`
	Command     string `json:"command,omitempty"`
	TurnID      string `json:"turn_id,omitempty"`
	Awaited     bool   `json:"awaited,omitempty"`
	StartedAtMs int64  `json:"started_at_ms,omitempty"`
}

// RestartRecoveryState stores durable shutdown/restart continuation state so
// interrupted foreground turns and awaited background tasks recover cleanly.
type RestartRecoveryState struct {
	ActiveAtShutdown       bool                      `json:"active_at_shutdown,omitempty"`
	AwaitedBackgroundTasks []PersistedBackgroundTask `json:"awaited_background_tasks,omitempty"`
	ContinuationChain      int                       `json:"continuation_chain,omitempty"`
	PendingRestartNote     string                    `json:"pending_restart_note,omitempty"`
	LastRestartAtMs        int64                     `json:"last_restart_at_ms,omitempty"`
	SettledOverride        string                    `json:"settled_override,omitempty"`
}

// CloneUsageLimitRecoveryState returns a shallow copy of st (all scalar fields).
func CloneUsageLimitRecoveryState(st *UsageLimitRecoveryState) *UsageLimitRecoveryState {
	if st == nil {
		return nil
	}
	cp := *st
	return &cp
}

// CloneRestartRecoveryState returns a deep copy of st.
func CloneRestartRecoveryState(st *RestartRecoveryState) *RestartRecoveryState {
	if st == nil {
		return nil
	}
	cp := *st
	cp.AwaitedBackgroundTasks = slices.Clone(st.AwaitedBackgroundTasks)
	return &cp
}
