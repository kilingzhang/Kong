//go:build !ios && !android

package goal

import (
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// ErrInvalidCommand indicates a malformed /goal command or budget flag.
var ErrInvalidCommand = errors.New("invalid goal command")

// CommandType identifies a cross-engine /goal subcommand.
type CommandType string

const (
	CommandShow   CommandType = "show"
	CommandClear  CommandType = "clear"
	CommandPause  CommandType = "pause"
	CommandResume CommandType = "resume"
	CommandSet    CommandType = "set"
)

// Command holds a parsed /goal command and any optional budget flags.
type Command struct {
	Type      CommandType
	Objective string
	MaxTurns  int
	MaxTokens int64
	Minutes   int
}

// ParseCommand parses all-engine /goal control syntax from prompt:
//   - /goal | /goal show | /goal edit
//   - /goal pause
//   - /goal resume [--max-turns N] [--max-tokens N] [--minutes M]
//   - /goal clear
//   - /goal set <objective> [--max-turns N] [--max-tokens N] [--minutes M]
//   - /goal <objective> [--max-turns N] [--max-tokens N] [--minutes M]
//
// Turn-starting commands (/goal <objective>, /goal set <objective>, /goal resume)
// are parsed even when non-text inputs (@ mentions, $ skills, media, attachments)
// are present so those inputs are forwarded to the started turn. Control-only
// subcommands (/goal, /goal show, /goal edit, /goal pause, /goal clear) return
// (nil, nil) when hasNonTextInput is true so non-text payloads are not dropped.
func ParseCommand(prompt string, hasNonTextInput bool) (*Command, error) {
	text := strings.TrimSpace(prompt)
	if !strings.HasPrefix(strings.ToLower(text), "/goal") {
		return nil, nil
	}
	rest := text[len("/goal"):]
	if rest != "" && rest[0] != ' ' && rest[0] != '\t' && rest[0] != '\n' && rest[0] != '\r' {
		return nil, nil
	}
	arg := strings.TrimSpace(rest)
	low := strings.ToLower(arg)

	switch low {
	case "", "show", "edit":
		if hasNonTextInput {
			return nil, nil
		}
		return &Command{Type: CommandShow}, nil
	case "clear":
		if hasNonTextInput {
			return nil, nil
		}
		return &Command{Type: CommandClear}, nil
	case "pause":
		if hasNonTextInput {
			return nil, nil
		}
		return &Command{Type: CommandPause}, nil
	case "resume":
		return &Command{Type: CommandResume}, nil
	}

	// Support `/goal resume --max-turns N ...` when only budget flags follow `resume`.
	if strings.HasPrefix(low, "resume") && len(arg) > len("resume") && isASCIIWhitespace(arg[len("resume")]) {
		afterResume := strings.TrimSpace(arg[len("resume"):])
		rem, maxTurns, maxTokens, minutes, err := extractBudgetFlags(afterResume)
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(rem) == "" {
			return &Command{
				Type:      CommandResume,
				MaxTurns:  maxTurns,
				MaxTokens: maxTokens,
				Minutes:   minutes,
			}, nil
		}
		// Non-flag words after "resume" (e.g. "/goal resume the migration") are treated as an objective.
	}

	// Explicit `/goal set ...` subcommand.
	explicitSet := false
	if low == "set" {
		return nil, fmt.Errorf("%w: objective is required", ErrInvalidCommand)
	}
	if strings.HasPrefix(low, "set") && len(arg) > len("set") && isASCIIWhitespace(arg[len("set")]) {
		explicitSet = true
		arg = strings.TrimSpace(arg[len("set"):])
	}

	objective, maxTurns, maxTokens, minutes, err := extractBudgetFlags(arg)
	if err != nil {
		return nil, err
	}
	objective = strings.TrimSpace(objective)
	if objective == "" {
		if explicitSet {
			return nil, fmt.Errorf("%w: objective is required", ErrInvalidCommand)
		}
		return nil, fmt.Errorf("%w: objective is required alongside budget flags", ErrInvalidCommand)
	}
	if err := ValidateObjective(objective); err != nil {
		return nil, err
	}
	return &Command{
		Type:      CommandSet,
		Objective: objective,
		MaxTurns:  maxTurns,
		MaxTokens: maxTokens,
		Minutes:   minutes,
	}, nil
}

// CommandStopsActiveRun reports whether cmd should preempt an active turn instead of queueing behind it.
func CommandStopsActiveRun(cmd *Command, status string) bool {
	if cmd == nil {
		return false
	}
	switch cmd.Type {
	case CommandSet, CommandResume:
		return true
	case CommandClear, CommandPause:
		return agentproto.NormalizeThreadGoalStatus(status) == StatusActive
	default:
		return false
	}
}

// ValidateObjective enforces non-empty objective and the MaxThreadGoalObjectiveRunes code-point ceiling.
func ValidateObjective(objective string) error {
	trimmed := strings.TrimSpace(objective)
	if trimmed == "" {
		return fmt.Errorf("%w: goal objective is required", ErrInvalidCommand)
	}
	if utf8.RuneCountInString(trimmed) > agentproto.MaxThreadGoalObjectiveRunes {
		return fmt.Errorf("%w: goal objective must be at most %d characters", ErrInvalidCommand, agentproto.MaxThreadGoalObjectiveRunes)
	}
	return nil
}

// FormatStatus formats a concise human-readable summary of GoalState for /goal show.
func FormatStatus(g *agentproto.GoalState, now time.Time) string {
	if g == nil {
		return "No goal is set."
	}
	var parts []string
	parts = append(parts, fmt.Sprintf("Status: %s", g.Status))
	if g.MaxTurns > 0 {
		parts = append(parts, fmt.Sprintf("Turns: %d/%d", g.UsedTurns, g.MaxTurns))
	} else {
		parts = append(parts, fmt.Sprintf("Turns: %d", g.UsedTurns))
	}
	if g.MaxTokens > 0 {
		parts = append(parts, fmt.Sprintf("Tokens: %d/%d", g.UsedTokens, g.MaxTokens))
	} else if g.UsedTokens > 0 {
		parts = append(parts, fmt.Sprintf("Tokens: %d", g.UsedTokens))
	}
	if g.DeadlineUnix > 0 {
		rem := time.Unix(g.DeadlineUnix, 0).Sub(now)
		if rem <= 0 {
			parts = append(parts, "Time: expired")
		} else {
			parts = append(parts, fmt.Sprintf("Remaining: %s", formatShortDuration(rem)))
		}
	}
	return fmt.Sprintf("Goal (%s): %s", strings.Join(parts, " | "), citation.PromptDisplayText(g.Objective))
}

func formatShortDuration(d time.Duration) string {
	if d <= 0 {
		return "0s"
	}
	d = d.Round(time.Second)
	if d >= time.Minute {
		mins := int(d / time.Minute)
		secs := int((d % time.Minute) / time.Second)
		if secs == 0 {
			return fmt.Sprintf("%dm", mins)
		}
		return fmt.Sprintf("%dm%ds", mins, secs)
	}
	return fmt.Sprintf("%ds", int(d/time.Second))
}

func isASCIIWhitespace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r'
}

// extractBudgetFlags strips recognized --max-turns, --max-tokens, and --minutes flags from input
// while preserving the remaining objective text (including unknown flags like --race or multiline content).
func extractBudgetFlags(input string) (remaining string, maxTurns int, maxTokens int64, minutes int, err error) {
	var out strings.Builder
	i := 0
	n := len(input)

	writeSep := func(sep string) {
		if out.Len() == 0 {
			return
		}
		out.WriteString(sep)
	}

	pendingSep := ""
	for i < n {
		// Capture whitespace separator before next token.
		wsStart := i
		for i < n && isASCIIWhitespace(input[i]) {
			i++
		}
		ws := input[wsStart:i]
		if i >= n {
			break
		}

		// Capture next whitespace-delimited token.
		tokStart := i
		for i < n && !isASCIIWhitespace(input[i]) {
			i++
		}
		tok := input[tokStart:i]

		flagName, inlineVal, hasInline, recognized := parseBudgetFlagToken(tok)
		if !recognized {
			if pendingSep != "" {
				writeSep(pendingSep)
				pendingSep = ""
			} else if ws != "" {
				writeSep(ws)
			}
			out.WriteString(tok)
			continue
		}

		valStr := inlineVal
		if !hasInline {
			// Consume whitespace and value token.
			for i < n && isASCIIWhitespace(input[i]) {
				i++
			}
			if i >= n {
				return "", 0, 0, 0, fmt.Errorf("%w: %s requires a value", ErrInvalidCommand, flagName)
			}
			valStart := i
			for i < n && !isASCIIWhitespace(input[i]) {
				i++
			}
			valStr = input[valStart:i]
		}

		switch flagName {
		case "--max-turns":
			v, parseErr := parsePositiveInt(valStr)
			if parseErr != nil {
				return "", 0, 0, 0, fmt.Errorf("%w: --max-turns: %v", ErrInvalidCommand, parseErr)
			}
			maxTurns = v
		case "--max-tokens":
			v, parseErr := parsePositiveTokens(valStr)
			if parseErr != nil {
				return "", 0, 0, 0, fmt.Errorf("%w: --max-tokens: %v", ErrInvalidCommand, parseErr)
			}
			maxTokens = v
		case "--minutes":
			v, parseErr := parsePositiveInt(valStr)
			if parseErr != nil {
				return "", 0, 0, 0, fmt.Errorf("%w: --minutes: %v", ErrInvalidCommand, parseErr)
			}
			minutes = v
		}
		if ws != "" && out.Len() > 0 && pendingSep == "" {
			pendingSep = " "
		}
	}

	return strings.TrimSpace(out.String()), maxTurns, maxTokens, minutes, nil
}

func parseBudgetFlagToken(tok string) (flagName, inlineVal string, hasInline, recognized bool) {
	low := strings.ToLower(tok)
	for _, name := range []string{"--max-turns", "--max-tokens", "--minutes"} {
		if low == name {
			return name, "", false, true
		}
		if strings.HasPrefix(low, name+"=") {
			return name, tok[len(name)+1:], true, true
		}
	}
	return "", "", false, false
}

func parsePositiveInt(raw string) (int, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, errors.New("value is empty")
	}
	v, err := strconv.Atoi(s)
	if err != nil || v <= 0 {
		return 0, fmt.Errorf("expected positive integer, got %q", raw)
	}
	return v, nil
}

func parsePositiveTokens(raw string) (int64, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, errors.New("value is empty")
	}
	var mult int64 = 1
	low := strings.ToLower(s)
	switch {
	case strings.HasSuffix(low, "k"):
		mult = 1000
		s = s[:len(s)-1]
	case strings.HasSuffix(low, "m"):
		mult = 1000 * 1000
		s = s[:len(s)-1]
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil || v <= 0 {
		return 0, fmt.Errorf("expected positive token count, got %q", raw)
	}
	if mult > 1 && v > (1<<63-1)/mult {
		return 0, fmt.Errorf("token count overflows int64: %q", raw)
	}
	return v * mult, nil
}
