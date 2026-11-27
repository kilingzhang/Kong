//go:build !ios && !android

package claude

import (
	"bytes"
	"kong/internal/agentsvc"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

const (
	claudeMaxPDFBytes              = 20 * 1024 * 1024
	claudeMaxAttachmentBase64Bytes = 28 * 1024 * 1024 // 4 MiB headroom under Anthropic's 32 MiB API limit
	claudeMaxSessionPDFPages       = 100
)

// SkillTarget describes a Claude skill candidate used when rewriting inline $skill mentions.
type SkillTarget struct {
	Path               string
	UserInvocationOnly bool
	CommandName        string // Optional wire slash-command name when namespaced by a plugin (e.g. "artideck:artifacts").
}

func effectiveSkillCommandName(matchedName string, sk SkillTarget) string {
	if cmd := strings.TrimSpace(sk.CommandName); cmd != "" {
		return cmd
	}
	return matchedName
}

func inferClaudePluginCommandName(name, path string) string {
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

func injectUnmentionedClaudeChipSkills(baseText string, mentionsFrom int, chipNames []string, skillTargets map[string]SkillTarget) string {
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
		cmd := effectiveSkillCommandName(name, target)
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
		j := i + 1
		if j >= len(text) || !isSkillNameStartByte(text[j]) {
			continue
		}
		j++
		for j < len(text) && isSkillNameContByte(text[j]) {
			j++
		}
		if j < len(text) {
			nextRune, _ := utf8.DecodeRuneInString(text[j:])
			if !unicode.IsSpace(nextRune) {
				continue
			}
		}
		tok := text[i+1 : j]
		if strings.EqualFold(tok, name) || (cmd != "" && strings.EqualFold(tok, cmd)) {
			return true
		}
		if hit, ok := skills[tok]; ok {
			hitCmd := effectiveSkillCommandName(tok, hit)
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

// SkillDispatch holds the split text blocks for Claude's single-leading-skill expansion rule.
type SkillDispatch struct {
	LeadingText string
	CommandText string
}

// PlanSkillDispatch aligns with T3 Code's planClaudeSkillDispatch:
// Claude Code expands only one `/skill` at the start of a text block, treating everything after
// it as ARGUMENTS. Move the last matched `$skill` into its own trailing `/name ...` block and
// annotate earlier user-invocation-only skills with their file path.
func PlanSkillDispatch(prompt string, skills map[string]SkillTarget) *SkillDispatch {
	return PlanSkillDispatchFrom(prompt, 0, skills)
}

// PlanSkillDispatchFrom matches `$skill` mentions starting at byte offset `mentionsFrom`
// (so inline handoff history / scheduler context prefixes aren't re-dispatched as skills) and handles
// adjacent mentions (`$a $b`) without consuming separating whitespace. For `/goal` prompts, rewrites
// `$skill` mentions while preserving a single text block (matching T3 Code ClaudeAdapterV2:3174-3194).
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

	type matchHit struct {
		name  string
		skill SkillTarget
		start int
		end   int
	}
	var hits []matchHit
	for i := mentionsFrom; i < len(prompt); i++ {
		if prompt[i] != '$' {
			continue
		}
		// Must be at start of string or immediately preceded by whitespace (including at mentionsFrom > 0).
		if i > 0 {
			prevRune, _ := utf8.DecodeLastRuneInString(prompt[:i])
			if !unicode.IsSpace(prevRune) {
				continue
			}
		}
		// Parse `[a-zA-Z0-9][a-zA-Z0-9:_-]*`.
		j := i + 1
		if j >= len(prompt) || !isSkillNameStartByte(prompt[j]) {
			continue
		}
		j++
		for j < len(prompt) && isSkillNameContByte(prompt[j]) {
			j++
		}
		// Must end at end-of-string or be followed by whitespace (zero-width lookahead: does NOT consume space).
		if j < len(prompt) {
			nextRune, _ := utf8.DecodeRuneInString(prompt[j:])
			if !unicode.IsSpace(nextRune) {
				continue
			}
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
		hits = append(hits, matchHit{
			name:  name,
			skill: sk,
			start: i,
			end:   j,
		})
	}
	if len(hits) == 0 {
		return nil
	}

	// For `/goal` prompts, keep everything as one single text block while still rewriting `$skill` -> `/skill`
	// and annotating user-invocation-only skills with their paths.
	trimmedLead := strings.TrimLeft(prompt[mentionsFrom:], " \t\r\n")
	isGoalPrompt := strings.HasPrefix(strings.ToLower(trimmedLead), "/goal ") || strings.EqualFold(trimmedLead, "/goal")
	if isGoalPrompt {
		annotated := make(map[string]bool)
		var out strings.Builder
		cursor := 0
		for _, h := range hits {
			cmdName := effectiveSkillCommandName(h.name, h.skill)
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

	last := hits[len(hits)-1]
	lastCmd := effectiveSkillCommandName(last.name, last.skill)
	annotated := map[string]bool{lastCmd: true}
	var leading strings.Builder
	cursor := 0
	for _, h := range hits[:len(hits)-1] {
		cmdName := effectiveSkillCommandName(h.name, h.skill)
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

// --- Session-Wide PDF & Base64 Attachment Budget (Matching T3 Code ClaudeAdapterV2) ---

type pdfBudgetReservation struct {
	pages int
	bytes int64
}

// AttachmentBudgetSnapshot holds serializable session attachment budget state for fork inheritance.
type AttachmentBudgetSnapshot struct {
	UsedPages int
	UsedBytes int64
}

// AttachmentBudget tracks session-wide PDF page (max 100) and base64/text byte (max 28 MiB) budgets
// with pending reservation, commit, refund (including committed rollback), compaction snapshot, and clone.
type AttachmentBudget struct {
	mu         sync.Mutex
	usedPages  int
	usedBytes  int64
	compacting *AttachmentBudgetSnapshot
	pending    map[string]pdfBudgetReservation
	committed  map[string]pdfBudgetReservation
}

func NewAttachmentBudget() *AttachmentBudget {
	return &AttachmentBudget{
		pending:   make(map[string]pdfBudgetReservation),
		committed: make(map[string]pdfBudgetReservation),
	}
}

func (b *AttachmentBudget) Snapshot() AttachmentBudgetSnapshot {
	if b == nil {
		return AttachmentBudgetSnapshot{}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return AttachmentBudgetSnapshot{UsedPages: b.usedPages, UsedBytes: b.usedBytes}
}

func (b *AttachmentBudget) Clone() *AttachmentBudget {
	nb := NewAttachmentBudget()
	if b == nil {
		return nb
	}
	snap := b.Snapshot()
	nb.usedPages = snap.UsedPages
	nb.usedBytes = snap.UsedBytes
	return nb
}

func (b *AttachmentBudget) ReserveBytes(key string, payloadBytes int64) bool {
	if payloadBytes <= 0 {
		return true
	}
	if b == nil {
		return payloadBytes <= claudeMaxAttachmentBase64Bytes
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	var pendBytes int64
	for _, r := range b.pending {
		pendBytes += r.bytes
	}
	if b.usedBytes+pendBytes+payloadBytes > claudeMaxAttachmentBase64Bytes {
		return false
	}
	if key != "" {
		cur := b.pending[key]
		cur.bytes += payloadBytes
		b.pending[key] = cur
	} else {
		b.usedBytes += payloadBytes
	}
	return true
}

func (b *AttachmentBudget) ReservePDF(key string, pages int, base64Bytes int64) bool {
	if b == nil {
		return pages <= claudeMaxSessionPDFPages && base64Bytes <= claudeMaxAttachmentBase64Bytes
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	pendPages := 0
	var pendBytes int64
	for _, r := range b.pending {
		pendPages += r.pages
		pendBytes += r.bytes
	}
	if b.usedPages+pendPages+pages > claudeMaxSessionPDFPages {
		return false
	}
	if b.usedBytes+pendBytes+base64Bytes > claudeMaxAttachmentBase64Bytes {
		return false
	}
	if key != "" {
		cur := b.pending[key]
		cur.pages += pages
		cur.bytes += base64Bytes
		b.pending[key] = cur
	} else {
		b.usedPages += pages
		b.usedBytes += base64Bytes
	}
	return true
}

func (b *AttachmentBudget) Commit(key string) {
	if b == nil || key == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if r, ok := b.pending[key]; ok {
		b.usedPages += r.pages
		b.usedBytes += r.bytes
		if b.committed == nil {
			b.committed = make(map[string]pdfBudgetReservation)
		}
		prev := b.committed[key]
		prev.pages += r.pages
		prev.bytes += r.bytes
		b.committed[key] = prev
		delete(b.pending, key)
	}
}

func (b *AttachmentBudget) Refund(key string) {
	if b == nil || key == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.pending, key)
	if r, ok := b.committed[key]; ok {
		b.usedPages = max(0, b.usedPages-r.pages)
		b.usedBytes = max(0, b.usedBytes-r.bytes)
		delete(b.committed, key)
	}
}

// BeginCompaction snapshots currently committed usage when compaction starts so attachments
// added mid-compaction are preserved when OnFullCompaction completes.
func (b *AttachmentBudget) BeginCompaction() {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.compacting = &AttachmentBudgetSnapshot{UsedPages: b.usedPages, UsedBytes: b.usedBytes}
}

func (b *AttachmentBudget) CancelCompaction() {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.compacting = nil
}

func (b *AttachmentBudget) OnFullCompaction() {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.compacting != nil {
		b.usedPages = max(0, b.usedPages-b.compacting.UsedPages)
		b.usedBytes = max(0, b.usedBytes-b.compacting.UsedBytes)
		b.compacting = nil
	} else {
		b.usedPages = 0
		b.usedBytes = 0
	}
	b.committed = make(map[string]pdfBudgetReservation)
}

// EstimateClaudePDFPages tokenizes an uncompressed PDF (skipping comments, literal/hex strings,
// and binary streams) and validates %%EOF, /Encrypt, /ObjStm, /XRef, /Prev, #-escaped names,
// /Catalog, /Pages, and /Count === page count (matching T3 Code ClaudeAdapterV2:3203-3289).
// Returns (0, false) on any ambiguity so the caller falls back to path-only references.
func isPDFDelimiterByte(b byte) bool {
	switch b {
	case ' ', '\t', '\r', '\n', '\f', 0, '(', ')', '<', '>', '[', ']', '{', '}', '/', '%':
		return true
	}
	return false
}

func skipPDFWhitespaceAndComments(data []byte, i int) int {
	for i < len(data) {
		c := data[i]
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '\f' || c == 0 {
			i++
			continue
		}
		if c == '%' {
			for i < len(data) && data[i] != '\n' && data[i] != '\r' {
				i++
			}
			continue
		}
		break
	}
	return i
}

func readPDFToken(data []byte, i int) (tok string, next int, ok bool) {
	i = skipPDFWhitespaceAndComments(data, i)
	if i >= len(data) {
		return "", i, false
	}
	c := data[i]
	if c == '(' {
		// Skip nested literal string `(...)`.
		depth := 1
		i++
		for i < len(data) && depth > 0 {
			if data[i] == '\\' && i+1 < len(data) {
				i += 2
				continue
			}
			if data[i] == '(' {
				depth++
			} else if data[i] == ')' {
				depth--
			}
			i++
		}
		return "()", i, true
	}
	if c == '<' {
		if i+1 < len(data) && data[i+1] == '<' {
			return "<<", i + 2, true
		}
		// Hex string `<...>`.
		i++
		for i < len(data) && data[i] != '>' {
			i++
		}
		if i < len(data) {
			i++
		}
		return "<>", i, true
	}
	if c == '>' && i+1 < len(data) && data[i+1] == '>' {
		return ">>", i + 2, true
	}
	if c == '[' || c == ']' || c == '{' || c == '}' {
		return string(c), i + 1, true
	}
	if c == '/' {
		start := i
		i++
		for i < len(data) && !isPDFDelimiterByte(data[i]) {
			i++
		}
		return string(data[start:i]), i, true
	}
	start := i
	for i < len(data) && !isPDFDelimiterByte(data[i]) {
		i++
	}
	return string(data[start:i]), i, true
}

func EstimateClaudePDFPages(data []byte) (int, bool) {
	if len(data) < 8 || !bytes.HasPrefix(data, []byte("%PDF-")) {
		return 0, false
	}
	// Require %%EOF near the end of the file (within last 2048 bytes).
	tail := data
	if len(tail) > 2048 {
		tail = tail[len(tail)-2048:]
	}
	if !bytes.Contains(tail, []byte("%%EOF")) {
		return 0, false
	}

	pageCount := 0
	declaredRootCount := -1
	hasCatalog := false
	hasPages := false
	prevTok := ""
	i := 0
	for i < len(data) {
		tok, next, ok := readPDFToken(data, i)
		if !ok {
			break
		}
		i = next

		// Skip binary stream bodies so bytes inside streams cannot create false matches.
		if tok == "stream" {
			if i < len(data) && data[i] == '\r' {
				i++
			}
			if i < len(data) && data[i] == '\n' {
				i++
			}
			endIdx := bytes.Index(data[i:], []byte("endstream"))
			if endIdx < 0 {
				return 0, false
			}
			i += endIdx + len("endstream")
			prevTok = "endstream"
			continue
		}

		// Reject #-escaped PDF names (could obfuscate /Encrypt, /ObjStm, /XRef, /Page).
		if strings.HasPrefix(tok, "/") && strings.ContainsRune(tok, '#') {
			return 0, false
		}

		switch tok {
		case "/Encrypt", "/ObjStm", "/XRef", "/Prev":
			return 0, false
		}

		if prevTok == "/Type" {
			switch tok {
			case "/Page":
				pageCount++
				if pageCount > claudeMaxSessionPDFPages+1 {
					return pageCount, true
				}
			case "/Pages":
				hasPages = true
			case "/Catalog":
				hasCatalog = true
			case "/ObjStm", "/XRef":
				return 0, false
			}
		}
		if prevTok == "/Count" {
			// Verify /Count is a direct integer (not an indirect `N 0 R` reference).
			n, err := strconv.Atoi(tok)
			if err != nil || n < 0 {
				return 0, false
			}
			peek1, p1Next, ok1 := readPDFToken(data, i)
			if ok1 {
				if _, errGen := strconv.Atoi(peek1); errGen == nil {
					if peek2, _, ok2 := readPDFToken(data, p1Next); ok2 && peek2 == "R" {
						return 0, false
					}
				}
			}
			if n > declaredRootCount {
				declaredRootCount = n
			}
		}
		if prevTok == "/Kids" && tok != "[" {
			// Indirect /Kids array reference: ambiguous page tree.
			return 0, false
		}
		prevTok = tok
	}

	if pageCount <= 0 {
		return 0, false
	}
	if hasPages && declaredRootCount >= 0 && declaredRootCount != pageCount {
		return 0, false
	}
	// If the PDF declares a catalog or pages tree, require both; otherwise tolerate minimal test PDFs with /Type /Page.
	if (hasCatalog && !hasPages) || (!hasCatalog && hasPages && declaredRootCount < 0) {
		return 0, false
	}
	return pageCount, true
}

func base64EncodedBlockBytes(rawLen int64) int64 {
	return 4*((rawLen+2)/3) + 128
}

// buildClaudeUserContent constructs the `message.content` value for Claude stream-json user frames.
// Counts base64-expanded bytes against a 28 MiB per-turn budget (leaving 4 MiB headroom under
// Anthropic's 32 MiB API limit) and enforces the 100-page session PDF budget.
//
//archlint:keep platform-specific helper invoked by package tests
func buildClaudeUserContent(req agentsvc.ProviderTurnRequest, skillTargets map[string]SkillTarget) any {
	return buildClaudeUserContentWithBudget(req, skillTargets, nil, "")
}
