package protocol

import (
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// SkillTarget describes a discovered Claude skill or command for `$skill` -> `/command` dispatch.
type SkillTarget struct {
	Path               string
	UserInvocationOnly bool
	CommandName        string
}

// SkillDispatch holds the split text blocks for Claude Code's single-leading-slash expansion rule.
type SkillDispatch struct {
	LeadingText string
	CommandText string
}

type skillMatchHit struct {
	name  string
	skill SkillTarget
	start int
	end   int
}

// EffectiveSkillCommandName returns CommandName when set, otherwise matchedName.
func EffectiveSkillCommandName(matchedName string, sk SkillTarget) string {
	if cmd := strings.TrimSpace(sk.CommandName); cmd != "" {
		return cmd
	}
	return matchedName
}

// InferPluginCommandName derives a `<plugin>:<skill>` command name from an extension/plugin SKILL.md path.
func InferPluginCommandName(name, path string) string {
	if name == "" || strings.Contains(name, ":") || path == "" {
		return ""
	}
	slash := filepath.ToSlash(path)
	if idx := strings.Index(slash, "/extensions/"); idx >= 0 {
		rest := slash[idx+len("/extensions/"):]
		if s := strings.IndexByte(rest, '/'); s > 0 {
			return strings.ToLower(rest[:s]) + ":" + name
		}
	}
	if idx := strings.Index(slash, "/claude-plugin-view/"); idx >= 0 {
		rest := slash[idx+len("/claude-plugin-view/"):]
		if s := strings.IndexByte(rest, '/'); s > 0 {
			seg := rest[:s]
			if d := strings.IndexByte(seg, '-'); d > 0 {
				seg = seg[:d]
			}
			if seg != "" {
				return strings.ToLower(seg) + ":" + name
			}
		}
	}
	if strings.Contains(slash, "/.agents/skills/") || strings.Contains(slash, "/claude-agents-view/") {
		return "agents-skills:" + name
	}
	return ""
}

// InjectUnmentionedChipSkills ensures skill chips attached outside the prompt body are prepended as
// `$name` mentions (or appended inside `/goal ...` prompts) without duplicating already-mentioned targets.
func InjectUnmentionedChipSkills(baseText string, mentionsFrom int, chipNames []string, skillTargets map[string]SkillTarget) string {
	if len(chipNames) == 0 {
		return baseText
	}
	if mentionsFrom < 0 {
		mentionsFrom = 0
	}
	if mentionsFrom > len(baseText) {
		mentionsFrom = len(baseText)
	}
	userSuffix := baseText[mentionsFrom:]
	var missing []string
	seen := make(map[string]bool, len(chipNames))
	for _, name := range chipNames {
		target := skillTargets[name]
		cmd := EffectiveSkillCommandName(name, target)
		canon := strings.ToLower(cmd)
		if seen[canon] {
			continue
		}
		if hasInlineSkillMentionForTarget(userSuffix, name, cmd, target.Path, skillTargets) {
			seen[canon] = true
			continue
		}
		seen[canon] = true
		missing = append(missing, "$"+name)
	}
	if len(missing) == 0 {
		return baseText
	}
	prefixTokens := strings.Join(missing, " ")
	trimmed := strings.TrimSpace(userSuffix)
	if trimmed == "" {
		return baseText[:mentionsFrom] + prefixTokens
	}
	trimmedLead := strings.TrimLeft(userSuffix, " \t\r\n")
	if strings.HasPrefix(strings.ToLower(trimmedLead), "/goal ") || strings.EqualFold(trimmedLead, "/goal") {
		return strings.TrimRight(baseText, " \t\r\n") + " " + prefixTokens
	}
	return baseText[:mentionsFrom] + prefixTokens + " " + strings.TrimLeft(userSuffix, " ")
}

func hasInlineSkillMentionForTarget(text, name, cmd, targetPath string, skills map[string]SkillTarget) bool {
	if !strings.Contains(text, "$") {
		return false
	}
	cleanTargetPath := ""
	if strings.TrimSpace(targetPath) != "" {
		cleanTargetPath = filepath.Clean(strings.TrimSpace(targetPath))
	}
	for i := 0; i < len(text); i++ {
		if text[i] != '$' {
			continue
		}
		if i > 0 {
			prevRune, _ := utf8.DecodeLastRuneInString(text[:i])
			if !unicode.IsSpace(prevRune) {
				continue
			}
		}
		j := scanSkillTokenEnd(text, i+1)
		if j < 0 {
			continue
		}
		tok := text[i+1 : j]
		if strings.EqualFold(tok, name) || (cmd != "" && strings.EqualFold(tok, cmd)) {
			return true
		}
		if hit, ok := skills[tok]; ok {
			hitCmd := EffectiveSkillCommandName(tok, hit)
			if cmd != "" && strings.EqualFold(hitCmd, cmd) {
				return true
			}
			if cleanTargetPath != "" && strings.TrimSpace(hit.Path) != "" && filepath.Clean(strings.TrimSpace(hit.Path)) == cleanTargetPath {
				return true
			}
		}
	}
	return false
}

// PlanSkillDispatch splits prompts containing `$skill` mentions into leading text plus a trailing `/skill` block.
func PlanSkillDispatch(prompt string, skills map[string]SkillTarget) *SkillDispatch {
	return PlanSkillDispatchFrom(prompt, 0, skills)
}

// PlanSkillDispatchFrom scans `$skill` mentions starting at byte offset mentionsFrom so injected context
// headers are not re-rewritten, handling adjacent `$a $b` mentions and `/goal` prompts cleanly.
func PlanSkillDispatchFrom(prompt string, mentionsFrom int, skills map[string]SkillTarget) *SkillDispatch {
	if len(skills) == 0 || !strings.Contains(prompt, "$") {
		return nil
	}
	if mentionsFrom < 0 {
		mentionsFrom = 0
	}
	if mentionsFrom >= len(prompt) {
		return nil
	}
	hits := scanSkillMentionHits(prompt, mentionsFrom, skills)
	if len(hits) == 0 {
		return nil
	}
	trimmedLead := strings.TrimLeft(prompt[mentionsFrom:], " \t\r\n")
	isGoalPrompt := strings.HasPrefix(strings.ToLower(trimmedLead), "/goal ") || strings.EqualFold(trimmedLead, "/goal")
	if isGoalPrompt {
		return formatGoalSkillDispatch(prompt, hits)
	}
	return formatStandardSkillDispatch(prompt, hits)
}

func scanSkillMentionHits(prompt string, mentionsFrom int, skills map[string]SkillTarget) []skillMatchHit {
	var hits []skillMatchHit
	for i := mentionsFrom; i < len(prompt); i++ {
		if prompt[i] != '$' {
			continue
		}
		if i > 0 {
			prevRune, _ := utf8.DecodeLastRuneInString(prompt[:i])
			if !unicode.IsSpace(prevRune) {
				continue
			}
		}
		j := scanSkillTokenEnd(prompt, i+1)
		if j < 0 {
			continue
		}
		name := prompt[i+1 : j]
		if isNumericToken(name) {
			continue
		}
		sk, ok := skills[name]
		if !ok {
			sk, ok = skills[strings.ToLower(name)]
			if !ok {
				continue
			}
		}
		hits = append(hits, skillMatchHit{name: name, skill: sk, start: i, end: j})
	}
	return hits
}

func scanSkillTokenEnd(text string, start int) int {
	if start >= len(text) || !isSkillNameStartByte(text[start]) {
		return -1
	}
	j := start + 1
	for j < len(text) && isSkillNameContByte(text[j]) {
		j++
	}
	if j < len(text) {
		nextRune, _ := utf8.DecodeRuneInString(text[j:])
		if !unicode.IsSpace(nextRune) {
			return -1
		}
	}
	return j
}

func formatGoalSkillDispatch(prompt string, hits []skillMatchHit) *SkillDispatch {
	annotated := make(map[string]bool)
	var out strings.Builder
	cursor := 0
	for _, h := range hits {
		cmdName := EffectiveSkillCommandName(h.name, h.skill)
		out.WriteString(prompt[cursor:h.start])
		out.WriteByte('/')
		out.WriteString(cmdName)
		if h.skill.UserInvocationOnly && !annotated[cmdName] && strings.TrimSpace(h.skill.Path) != "" {
			out.WriteString(" [The user invoked this skill. Follow the instructions at: ")
			out.WriteString(h.skill.Path)
			out.WriteByte(']')
			annotated[cmdName] = true
		}
		cursor = h.end
	}
	out.WriteString(prompt[cursor:])
	return &SkillDispatch{
		LeadingText: "",
		CommandText: strings.TrimRight(out.String(), " \t\r\n"),
	}
}

func formatStandardSkillDispatch(prompt string, hits []skillMatchHit) *SkillDispatch {
	last := hits[len(hits)-1]
	lastCmd := EffectiveSkillCommandName(last.name, last.skill)
	annotated := map[string]bool{lastCmd: true}
	var leading strings.Builder
	cursor := 0
	for _, h := range hits[:len(hits)-1] {
		cmdName := EffectiveSkillCommandName(h.name, h.skill)
		leading.WriteString(prompt[cursor:h.start])
		leading.WriteByte('/')
		leading.WriteString(cmdName)
		if h.skill.UserInvocationOnly && !annotated[cmdName] && strings.TrimSpace(h.skill.Path) != "" {
			leading.WriteString(" [The user invoked this skill. Follow the instructions at: ")
			leading.WriteString(h.skill.Path)
			leading.WriteByte(']')
			annotated[cmdName] = true
		}
		cursor = h.end
	}
	leading.WriteString(prompt[cursor:last.start])

	leadingStr := ""
	if strings.TrimSpace(prompt[:last.start]) != "" {
		leadingStr = strings.TrimRight(leading.String(), " \t\r\n")
	}
	commandStr := strings.TrimRight("/"+lastCmd+prompt[last.end:], " \t\r\n")
	return &SkillDispatch{
		LeadingText: leadingStr,
		CommandText: commandStr,
	}
}

func isSkillNameStartByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func isSkillNameContByte(b byte) bool {
	return isSkillNameStartByte(b) || b == ':' || b == '_' || b == '-'
}

var scientificNumRE = regexp.MustCompile(`^[0-9][0-9_]*[eE][+-]?[0-9]+$`)

func isNumericToken(s string) bool {
	if s == "" {
		return false
	}
	if scientificNumRE.MatchString(s) {
		return true
	}
	hasAlpha := false
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			hasAlpha = true
			break
		}
	}
	if !hasAlpha {
		return true
	}
	if len(s) >= 2 {
		last := s[len(s)-1]
		if last == 'k' || last == 'K' || last == 'm' || last == 'M' || last == 'b' || last == 'B' || last == 't' || last == 'T' {
			allDigits := true
			for _, r := range s[:len(s)-1] {
				if (r < '0' || r > '9') && r != '_' {
					allDigits = false
					break
				}
			}
			if allDigits {
				return true
			}
		}
	}
	return false
}
