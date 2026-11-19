//go:build !ios && !android

package orchestrator

import (
	"errors"
	"fmt"
	"strings"
)

// ErrInvalidCommand indicates a malformed /orchestrator (/orc) command.
var ErrInvalidCommand = errors.New("invalid orchestrator command")

// CommandType identifies a /orchestrator (/orc) control action.
type CommandType string

const (
	CommandShow        CommandType = "show"
	CommandEnable      CommandType = "enable"
	CommandDisable     CommandType = "disable"
	CommandForceReview CommandType = "review"
)

// Command holds a parsed /orchestrator or /orc slash command.
type Command struct {
	Type         CommandType
	PlannerSlot  string
	ExecutorSlot string
}

// ParseCommand parses /orchestrator or /orc slash commands:
//   - /orchestrator | /orc | /orc show | /orc status
//   - /orc on | /orc enable [--planner <slot>] [--executor <slot>]
//   - /orc off | /orc disable
//   - /orc review | /orc force-review
//
// Prompts carrying non-text input or not starting with /orchestrator or /orc return (nil, nil).
func ParseCommand(prompt string, hasNonTextInput bool) (*Command, error) {
	if hasNonTextInput {
		return nil, nil
	}
	text := strings.TrimSpace(prompt)
	low := strings.ToLower(text)

	var rest string
	switch {
	case strings.HasPrefix(low, "/orchestrator"):
		rest = text[len("/orchestrator"):]
	case strings.HasPrefix(low, "/orc"):
		rest = text[len("/orc"):]
	default:
		return nil, nil
	}
	if rest != "" && rest[0] != ' ' && rest[0] != '\t' && rest[0] != '\n' && rest[0] != '\r' {
		return nil, nil
	}

	fields := strings.Fields(rest)
	if len(fields) == 0 {
		return &Command{Type: CommandShow}, nil
	}

	action := strings.ToLower(fields[0])
	args := fields[1:]
	switch action {
	case "show", "status":
		if len(args) > 0 {
			return nil, fmt.Errorf("%w: unexpected arguments for %s", ErrInvalidCommand, action)
		}
		return &Command{Type: CommandShow}, nil
	case "off", "disable":
		if len(args) > 0 {
			return nil, fmt.Errorf("%w: unexpected arguments for %s", ErrInvalidCommand, action)
		}
		return &Command{Type: CommandDisable}, nil
	case "review", "force-review":
		if len(args) > 0 {
			return nil, fmt.Errorf("%w: unexpected arguments for %s", ErrInvalidCommand, action)
		}
		return &Command{Type: CommandForceReview}, nil
	case "on", "enable":
		plannerSlot, executorSlot, err := parseSlotFlags(args)
		if err != nil {
			return nil, err
		}
		return &Command{
			Type:         CommandEnable,
			PlannerSlot:  plannerSlot,
			ExecutorSlot: executorSlot,
		}, nil
	default:
		// Allow `/orc --planner ... --executor ...` as shorthand for enable.
		if strings.HasPrefix(action, "--") {
			plannerSlot, executorSlot, err := parseSlotFlags(fields)
			if err != nil {
				return nil, err
			}
			return &Command{
				Type:         CommandEnable,
				PlannerSlot:  plannerSlot,
				ExecutorSlot: executorSlot,
			}, nil
		}
		return nil, fmt.Errorf("%w: unknown subcommand %q (expected on, off, review, or show)", ErrInvalidCommand, fields[0])
	}
}

func parseSlotFlags(tokens []string) (plannerSlot, executorSlot string, err error) {
	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		low := strings.ToLower(tok)
		switch {
		case low == "--planner":
			if i+1 >= len(tokens) {
				return "", "", fmt.Errorf("%w: --planner requires a slot or profile ID", ErrInvalidCommand)
			}
			i++
			plannerSlot = strings.TrimSpace(tokens[i])
		case strings.HasPrefix(low, "--planner="):
			plannerSlot = strings.TrimSpace(tok[len("--planner="):])
		case low == "--executor":
			if i+1 >= len(tokens) {
				return "", "", fmt.Errorf("%w: --executor requires a slot or profile ID", ErrInvalidCommand)
			}
			i++
			executorSlot = strings.TrimSpace(tokens[i])
		case strings.HasPrefix(low, "--executor="):
			executorSlot = strings.TrimSpace(tok[len("--executor="):])
		default:
			return "", "", fmt.Errorf("%w: unknown flag %q", ErrInvalidCommand, tok)
		}
	}
	return plannerSlot, executorSlot, nil
}
