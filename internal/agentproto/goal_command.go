package agentproto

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

// ParseGoalCommand reads /goal control syntax from a prompt. Turn-starting
// commands (/goal <objective>, /goal set <objective>, /goal resume) are parsed
// even when non-text inputs (@ mentions, $ skills, media, attachments) are
// present so those inputs are forwarded to the started turn. Control-only
// subcommands (/goal, /goal show, /goal edit, /goal pause, /goal clear) return
// nil when hasNonTextInput is true so non-text payloads are not dropped.
func ParseGoalCommand(prompt string, hasNonTextInput bool) *GoalCommand {
	text := strings.TrimSpace(prompt)
	if !strings.HasPrefix(strings.ToLower(text), "/goal") {
		return nil
	}
	rest := text[len("/goal"):]
	if rest != "" && rest[0] != ' ' && rest[0] != '\t' && rest[0] != '\n' && rest[0] != '\r' {
		return nil
	}
	argument := strings.TrimSpace(rest)
	low := strings.ToLower(argument)
	switch low {
	case "", "show", "edit":
		if hasNonTextInput {
			return nil
		}
		return &GoalCommand{Type: GoalCommandShow}
	case "clear":
		if hasNonTextInput {
			return nil
		}
		return &GoalCommand{Type: GoalCommandClear}
	case "pause":
		if hasNonTextInput {
			return nil
		}
		return &GoalCommand{Type: GoalCommandPause}
	case "resume":
		return &GoalCommand{Type: GoalCommandResume}
	}
	if strings.HasPrefix(low, "resume") && len(argument) > len("resume") && isGoalCommandWhitespace(argument[len("resume")]) {
		after := strings.TrimSpace(argument[len("resume"):])
		if goalCommandIsOnlyBudgetFlags(after) {
			return &GoalCommand{Type: GoalCommandResume}
		}
	}
	if low == "set" {
		return &GoalCommand{Type: GoalCommandSet, Objective: ""}
	}
	if strings.HasPrefix(low, "set") && len(argument) > len("set") && isGoalCommandWhitespace(argument[len("set")]) {
		argument = strings.TrimSpace(argument[len("set"):])
	}
	return &GoalCommand{Type: GoalCommandSet, Objective: argument}
}

func isGoalCommandWhitespace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r'
}

func goalCommandIsOnlyBudgetFlags(s string) bool {
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return true
	}
	for i := 0; i < len(fields); i++ {
		low := strings.ToLower(fields[i])
		switch {
		case low == "--max-turns", low == "--max-tokens", low == "--minutes":
			if i+1 >= len(fields) {
				return false
			}
			i++
		case strings.HasPrefix(low, "--max-turns="),
			strings.HasPrefix(low, "--max-tokens="),
			strings.HasPrefix(low, "--minutes="):
			continue
		default:
			return false
		}
	}
	return true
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

func ValidateGoalObjective(objective string) error {
	if utf8.RuneCountInString(objective) > MaxThreadGoalObjectiveRunes {
		return errors.New("goal objective must be at most 4000 characters")
	}
	return nil
}

func GoalStartPrompt(objective string) string {
	return "This thread's goal is already set. Do not call create_goal. Start working on it now: " + objective
}
