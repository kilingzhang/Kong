package kit

import "strings"

// IsSchedulerHandoffPromptPrefix reports whether trimmed starts with an internal scheduler prompt.
func IsSchedulerHandoffPromptPrefix(trimmed string) bool {
	return strings.HasPrefix(trimmed, "Execute the approved plan and verify your changes.") ||
		strings.HasPrefix(trimmed, "Executor handed back for planner review. Reason:") ||
		strings.HasPrefix(trimmed, "[plan review]") ||
		strings.HasPrefix(trimmed, "[plan review due]") ||
		strings.HasPrefix(trimmed, "Review the executor's changes") ||
		strings.HasPrefix(trimmed, "<kong_scheduler_context>") ||
		strings.HasPrefix(trimmed, "<kong_handoff_bundle>") ||
		strings.HasPrefix(trimmed, "Coordinate the Swarm collaboration for this goal:") ||
		strings.HasPrefix(trimmed, "Continue working on the active goal (") ||
		strings.HasPrefix(trimmed, "Goal review required (") ||
		strings.HasPrefix(trimmed, "Resume working on the active goal and call goal_complete(")
}
