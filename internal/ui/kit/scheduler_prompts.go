package kit

import "strings"

// IsSchedulerHandoffPromptPrefix reports whether trimmed starts with an internal scheduler prompt.
func IsSchedulerHandoffPromptPrefix(trimmed string) bool {
	return strings.HasPrefix(trimmed, "<kong_scheduler_context>") ||
		strings.HasPrefix(trimmed, "<kong_handoff_bundle>") ||
		strings.HasPrefix(trimmed, "Continue working on the active goal (") ||
		strings.HasPrefix(trimmed, "Resume working on the active goal and call goal_complete(")
}
