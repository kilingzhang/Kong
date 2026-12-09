package agentproto

import "slices"

// ClaudeCronJob describes one session-scoped Claude Code cron job created by /loop.
// Claude stores these jobs in its session transcript and restores unexpired jobs on
// --resume; Kong mirrors them here for display and process-lifecycle decisions.
type ClaudeCronJob struct {
	ID            string `json:"id"`
	Cron          string `json:"cron,omitempty"`
	HumanSchedule string `json:"human_schedule,omitempty"`
	Prompt        string `json:"prompt,omitempty"`
	Recurring     bool   `json:"recurring,omitempty"`
	Durable       bool   `json:"durable,omitempty"`
	NextFireAt    int64  `json:"next_fire_at,omitempty"` // Unix milliseconds.
	CreatedAt     int64  `json:"created_at,omitempty"`   // Unix milliseconds.
	LastFiredAt   int64  `json:"last_fired_at,omitempty"`
	ExpiresAt     int64  `json:"expires_at,omitempty"` // Unix milliseconds.
}

// ClaudeCronState mirrors the live Claude Code cron jobs for one session.
type ClaudeCronState struct {
	Jobs []ClaudeCronJob `json:"jobs,omitempty"`
}

// Clone returns a deep copy of ClaudeCronState.
func (c *ClaudeCronState) Clone() *ClaudeCronState {
	if c == nil {
		return nil
	}
	return &ClaudeCronState{Jobs: slices.Clone(c.Jobs)}
}

// Empty reports whether the state holds no jobs.
func (c *ClaudeCronState) Empty() bool {
	return c == nil || len(c.Jobs) == 0
}

// Equal compares two cron states by value.
func (c *ClaudeCronState) Equal(other *ClaudeCronState) bool {
	if c.Empty() && other.Empty() {
		return true
	}
	if c == nil || other == nil || len(c.Jobs) != len(other.Jobs) {
		return false
	}
	for i := range c.Jobs {
		if c.Jobs[i] != other.Jobs[i] {
			return false
		}
	}
	return true
}
