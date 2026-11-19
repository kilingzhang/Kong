package agentsvc

import (
	"errors"
	"strings"
	"unicode/utf8"
)

// MaxThreadGoalObjectiveRunes mirrors Codex's thread goal objective limit.
const MaxThreadGoalObjectiveRunes = 4000

// ErrNoGoal is returned by control commands that need an existing goal.
var ErrNoGoal = errors.New("no goal is set")

// GoalCommandType identifies a native /goal subcommand.
type GoalCommandType string

const (
	GoalCommandShow   GoalCommandType = "show"
	GoalCommandClear  GoalCommandType = "clear"
	GoalCommandPause  GoalCommandType = "pause"
	GoalCommandResume GoalCommandType = "resume"
	GoalCommandSet    GoalCommandType = "set"
)

// GoalCommand is one native /goal control message.
type GoalCommand struct {
	Type      GoalCommandType
	Objective string
}

// ParseGoalCommand reads /goal control syntax from a prompt. A prompt carrying
// any non-text input is an ordinary turn, matching T3 Code's command boundary.
func ParseGoalCommand(prompt string, hasNonTextInput bool) *GoalCommand {
	if hasNonTextInput {
		return nil
	}
	text := strings.TrimSpace(prompt)
	if !strings.HasPrefix(strings.ToLower(text), "/goal") {
		return nil
	}
	rest := text[len("/goal"):]
	if rest != "" && rest[0] != ' ' && rest[0] != '\t' && rest[0] != '\n' && rest[0] != '\r' {
		return nil
	}
	argument := strings.TrimSpace(rest)
	switch strings.ToLower(argument) {
	case "", "edit":
		return &GoalCommand{Type: GoalCommandShow}
	case "clear":
		return &GoalCommand{Type: GoalCommandClear}
	case "pause":
		return &GoalCommand{Type: GoalCommandPause}
	case "resume":
		return &GoalCommand{Type: GoalCommandResume}
	default:
		return &GoalCommand{Type: GoalCommandSet, Objective: argument}
	}
}

// GoalCommandStopsActiveRun reports whether the command should preempt the
// active turn instead of steering into it.
func GoalCommandStopsActiveRun(command *GoalCommand, status string) bool {
	if command == nil {
		return false
	}
	switch command.Type {
	case GoalCommandSet, GoalCommandResume:
		return true
	case GoalCommandClear, GoalCommandPause:
		return normalizeThreadGoalStatus(status) == "active"
	default:
		return false
	}
}

func normalizeThreadGoalStatus(status string) string {
	switch strings.TrimSpace(status) {
	case "usageLimited", "usage_limited":
		return "usage_limited"
	case "budgetLimited", "budget_limited":
		return "budget_limited"
	default:
		return strings.ToLower(strings.TrimSpace(status))
	}
}

// NormalizeThreadGoalStatus maps Codex's camelCase goal statuses onto the
// stable snake_case values used by the UI.
func NormalizeThreadGoalStatus(status string) string {
	return normalizeThreadGoalStatus(status)
}

func validateGoalObjective(objective string) error {
	if utf8.RuneCountInString(objective) > MaxThreadGoalObjectiveRunes {
		return errors.New("goal objective must be at most 4000 characters")
	}
	return nil
}

func goalStartPrompt(objective string) string {
	return "This thread's goal is already set. Do not call create_goal. Start working on it now: " + objective
}
