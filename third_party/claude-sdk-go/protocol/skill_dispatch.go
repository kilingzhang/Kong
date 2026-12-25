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

// AgentsPluginCommandPrefix is the Claude Code plugin namespace for the
// universal .agents/skills view synthesized by Kong. Keep it in sync with
// the "agents" plugin manifest written by EnsureClaudeAgentsPluginView.
const AgentsPluginCommandPrefix = "agents:"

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

// InferPluginCommandName derives a `<plugin>:<skill>` command name from a synthesized plugin view SKILL.md path.
func InferPluginCommandName(name, path string) string {
	if name == "" || strings.Contains(name, ":") || path == "" {
		return ""
	}
	slash := filepath.ToSlash(path)
	if strings.Contains(slash, "/.agents/skills/") || strings.Contains(slash, "/claude-agents-view/") {
		return AgentsPluginCommandPrefix + name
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
	if isLoopPrompt(trimmedLead) {
		return insertLoopSkillMentions(baseText[:mentionsFrom], userSuffix, prefixTokens)
	}
	if strings.HasPrefix(strings.ToLower(trimmedLead), "/goal ") || strings.EqualFold(trimmedLead, "/goal") {
		return strings.TrimRight(baseText, " \t\r\n") + " " + prefixTokens
	}
	if strings.HasPrefix(trimmedLead, "/") {
		// Claude Code expands only the leading slash command. Hoisting a chip
		// skill in front of an explicit command silently replaces that command.
		return baseText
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
	if isLoopPrompt(trimmedLead) {
		return formatLoopSkillDispatch(prompt, hits)
	}
	isGoalPrompt := strings.HasPrefix(strings.ToLower(trimmedLead), "/goal ") || strings.EqualFold(trimmedLead, "/goal")
	if isGoalPrompt {
		return formatGoalSkillDispatch(prompt, hits)
	}
	if strings.HasPrefix(trimmedLead, "/") {
		// Preserve explicitly typed slash commands. This includes command
		// arguments that happen to be $skill mentions.
		return nil
	}
	return formatStandardSkillDispatch(prompt, hits)
}

func leadingSlashCommand(text string) string {
	trimmed := strings.TrimLeft(text, " \t\r\n")
	if !strings.HasPrefix(trimmed, "/") {
		return ""
	}
	end := 1
	for end < len(trimmed) {
		switch trimmed[end] {
		case ' ', '\t', '\r', '\n':
			return trimmed[:end]
		}
		end++
	}
	return trimmed
}

func isLoopPrompt(text string) bool {
	switch strings.ToLower(leadingSlashCommand(text)) {
	case "/loop", "/proactive":
		return true
	default:
		return false
	}
}

func isLoopIntervalToken(token string) bool {
	return loopIntervalRE.MatchString(token)
}

func insertLoopSkillMentions(prefix, suffix, skillTokens string) string {
	lead := strings.TrimLeft(suffix, " \t\r\n")
	base := prefix + suffix[:len(suffix)-len(lead)]
	commandEnd := 0
	for commandEnd < len(lead) && !isSkillDispatchSpace(lead[commandEnd]) {
		commandEnd++
	}
	tokenStart := commandEnd
	for tokenStart < len(lead) && isSkillDispatchSpace(lead[tokenStart]) {
		tokenStart++
	}
	tokenEnd := tokenStart
	for tokenEnd < len(lead) && !isSkillDispatchSpace(lead[tokenEnd]) {
		tokenEnd++
	}
	if tokenEnd > tokenStart && isLoopIntervalToken(lead[tokenStart:tokenEnd]) {
		return base + lead[:tokenEnd] + " " + skillTokens + lead[tokenEnd:]
	}
	return base + lead[:commandEnd] + " " + skillTokens + lead[commandEnd:]
}

func isSkillDispatchSpace(b byte) bool {
	switch b {
	case ' ', '\t', '\r', '\n':
		return true
	default:
		return false
	}
}

// MentionsSkill reports whether prompt names something as `$name`, which is how
// a skill is named. Whether there is such a skill is for PlanSkillDispatch.
func MentionsSkill(prompt string) bool {
	named := false
	eachSkillMention(prompt, 0, func(string, int, int) bool {
		named = true
		return false
	})
	return named
}

func scanSkillMentionHits(prompt string, mentionsFrom int, skills map[string]SkillTarget) []skillMatchHit {
	var hits []skillMatchHit
	eachSkillMention(prompt, mentionsFrom, func(name string, start, end int) bool {
		sk, ok := skills[name]
		if !ok {
			sk, ok = skills[strings.ToLower(name)]
		}
		if ok {
			hits = append(hits, skillMatchHit{name: name, skill: sk, start: start, end: end})
		}
		return true
	})
	return hits
}

// eachSkillMention calls visit for each `$name` in prompt from byte offset
// mentionsFrom on, until visit returns false.
func eachSkillMention(prompt string, mentionsFrom int, visit func(name string, start, end int) bool) {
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
		if !visit(name, i, j) {
			return
		}
	}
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

// formatLoopSkillDispatch keeps /loop as the leading slash command and rewrites
// chip mentions in place. Promoting a chip to the leading command would make
// Claude run the skill once and pass "/loop ..." to it as arguments.
func formatLoopSkillDispatch(prompt string, hits []skillMatchHit) *SkillDispatch {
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
		LeadingText: strings.TrimRight(out.String(), " \t\r\n"),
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
var loopIntervalRE = regexp.MustCompile(`^[0-9]+[smhdSMHD]$`)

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
