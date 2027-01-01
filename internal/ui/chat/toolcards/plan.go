package toolcards

import (
	"strconv"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

type planStep struct {
	state string // "done", "doing", "todo"
	label string
}

func stripPlanStepListPrefix(s string) string {
	if len(s) >= 2 && (s[0] == '-' || s[0] == '*' || s[0] == '+') && (s[1] == ' ' || s[1] == '\t') {
		return strings.TrimSpace(s[2:])
	}
	digits := 0
	for digits < len(s) && s[digits] >= '0' && s[digits] <= '9' {
		digits++
	}
	if digits > 0 && digits+1 < len(s) && (s[digits] == '.' || s[digits] == ')') && (s[digits+1] == ' ' || s[digits+1] == '\t') {
		return strings.TrimSpace(s[digits+2:])
	}
	return s
}

func parsePlanBody(body string) (notes string, steps []planStep) {
	var noteLines []string
	markers := []struct {
		prefix string
		state  string
	}{
		{"[x] ", "done"},
		{"[X] ", "done"},
		{"[-] ", "doing"},
		{"[›] ", "doing"},
		{"[>] ", "doing"},
		{"[~] ", "doing"},
		{"[ ] ", "todo"},
	}
	for _, raw := range kit.SplitLines(body) {
		cleaned := stripPlanStepListPrefix(strings.TrimSpace(raw))
		matched := false
		for _, m := range markers {
			if rest, ok := strings.CutPrefix(cleaned, m.prefix); ok {
				steps = append(steps, planStep{state: m.state, label: strings.TrimSpace(rest)})
				matched = true
				break
			}
		}
		if !matched {
			noteLines = append(noteLines, raw)
		}
	}
	return strings.TrimSpace(strings.Join(noteLines, "\n")), steps
}

// ChecklistSummary counts done/total checklist items and returns the first active or pending label.
func ChecklistSummary(body string) (done, total int, current string) {
	if strings.TrimSpace(body) == "" {
		return 0, 0, ""
	}
	_, steps := parsePlanBody(body)
	total = len(steps)
	firstTodo := ""
	for _, st := range steps {
		switch st.state {
		case "done":
			done++
		case "doing":
			if current == "" {
				current = firstSingleLine(agentproto.CleanSubagentResultPreview(st.label, 120))
			}
		case "todo":
			if firstTodo == "" {
				firstTodo = firstSingleLine(agentproto.CleanSubagentResultPreview(st.label, 120))
			}
		}
	}
	if current == "" {
		current = firstTodo
	}
	return done, total, current
}

func matchMarkdownFenceLine(line string) (marker, info string, ok bool) {
	i := 0
	for i < len(line) && i < 3 && line[i] == ' ' {
		i++
	}
	if i >= len(line) || (line[i] != '`' && line[i] != '~') {
		return "", "", false
	}
	ch := line[i]
	start := i
	for i < len(line) && line[i] == ch {
		i++
	}
	if i-start < 3 {
		return "", "", false
	}
	return line[start:i], line[i:], true
}

func parseMarkdownHeadingLine(line string) (text string, empty bool, ok bool) {
	i := 0
	for i < len(line) && i < 3 && line[i] == ' ' {
		i++
	}
	hashes := 0
	for i+hashes < len(line) && hashes < 7 && line[i+hashes] == '#' {
		hashes++
	}
	if hashes < 1 || hashes > 6 {
		return "", false, false
	}
	pos := i + hashes
	if pos == len(line) {
		return "", true, true
	}
	if line[pos] != ' ' && line[pos] != '\t' {
		return "", false, false
	}
	rest := strings.TrimSpace(line[pos:])
	return rest, rest == "", true
}

// ProposedPlanTitle extracts the first markdown heading outside code fences.
func ProposedPlanTitle(planMarkdown string) string {
	fence := ""
	for _, raw := range kit.SplitLines(planMarkdown) {
		marker, info, isFence := matchMarkdownFenceLine(raw)
		if fence != "" {
			if isFence && marker[0] == fence[0] && len(marker) >= len(fence) && strings.TrimSpace(info) == "" {
				fence = ""
			}
			continue
		}
		if isFence && (marker[0] != '`' || !strings.ContainsRune(info, '`')) {
			fence = marker
			continue
		}
		if heading, empty, ok := parseMarkdownHeadingLine(raw); ok && !empty {
			return heading
		}
	}
	return ""
}

// StripDisplayedPlanMarkdown strips the leading title heading and optional Summary heading from proposed plan markdown.
func StripDisplayedPlanMarkdown(planMarkdown string) string {
	trimmed := strings.TrimRight(planMarkdown, " \t\r\n")
	if trimmed == "" {
		return ""
	}
	lines := strings.Split(trimmed, "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], "\r")
	}
	start := 0
	for start < len(lines) {
		if strings.TrimSpace(lines[start]) == "" {
			start++
			continue
		}
		if _, empty, ok := parseMarkdownHeadingLine(lines[start]); ok && empty {
			start++
			continue
		}
		break
	}
	if start < len(lines) {
		if _, empty, ok := parseMarkdownHeadingLine(lines[start]); ok && !empty {
			start++
		}
	}
	for start < len(lines) && strings.TrimSpace(lines[start]) == "" {
		start++
	}
	if start < len(lines) {
		if heading, empty, ok := parseMarkdownHeadingLine(lines[start]); ok && !empty && strings.EqualFold(heading, "summary") {
			start++
			for start < len(lines) && strings.TrimSpace(lines[start]) == "" {
				start++
			}
		}
	}
	return strings.TrimSpace(strings.Join(lines[start:], "\n"))
}

// PlanStepLabel returns the localized timeline label for a plan item.
func PlanStepLabel(tx locales.Messages, item Item) string {
	if item.Source == "proposed" {
		if title := ProposedPlanTitle(item.Text); title != "" {
			return title
		}
		if !item.Completed || item.Status == "running" {
			return tx.AgentToolRunningProposedPlan()
		}
		return tx.AgentToolProposedPlan()
	}
	done, total, current := ChecklistSummary(item.Text)
	if total > 0 && current != "" {
		return tx.AgentToolTasksCurrent(strconv.Itoa(done), strconv.Itoa(total), current)
	}
	if total > 0 {
		return tx.AgentToolTasksDone(strconv.Itoa(done), strconv.Itoa(total))
	}
	return tx.AgentToolPlan()
}
