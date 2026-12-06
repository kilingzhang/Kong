package agentchat

import "strings"

// BackgroundCommandIDMarker is the line Claude and Codex print when a command
// moves to the background. The launcher step keeps only that line in the
// timeline while the process keeps running elsewhere.
const BackgroundCommandIDMarker = "background with id:"

// IsBackgroundCommandLauncher reports whether it is the completed step that
// started a background command, which no longer looks running by itself.
func IsBackgroundCommandLauncher(it *RenderItem) bool {
	return it != nil && it.Kind == "command" &&
		strings.Contains(strings.ToLower(it.Output), BackgroundCommandIDMarker)
}

// IsRevealableStepKind reports whether a timeline item renders as a tool step
// card that a reveal can scroll to and highlight. Subagent rows render through
// their own surface and have no highlightable step card.
func IsRevealableStepKind(kind string) bool {
	switch kind {
	case "command", "file_change", "mcp_tool", "web_search", "image_view", "plan", "collab",
		"review_entered", "review_exited", "image_gen", "hook_prompt", "hook", "sleep",
		"tool_output", "unknown_item":
		return true
	}
	return false
}

// BackgroundTaskRevealItem returns the timeline step a background banner
// reveals. itemID comes from the server and names the step exactly, so an ID
// that misses is never replaced by a guess. Without an ID, the newest step that
// still looks like running background work is the best available match. It
// returns nil when nothing can be revealed.
func BackgroundTaskRevealItem(sv *SessionCore, itemID string) *RenderItem {
	if sv == nil {
		return nil
	}
	if itemID = strings.TrimSpace(itemID); itemID != "" {
		it := sv.ItemByID[itemID]
		if it == nil || !IsRevealableStepKind(it.Kind) {
			return nil
		}
		return it
	}
	for i := len(sv.Items) - 1; i >= 0; i-- {
		it := sv.Items[i]
		if it == nil || !IsRevealableStepKind(it.Kind) {
			continue
		}
		if ItemBackgroundRunning(it) || IsBackgroundCommandLauncher(it) {
			return it
		}
	}
	return nil
}
