//go:build !ios && !android

package claude

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"mime"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"kong/internal/agentsvc"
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
	CommandName        string // Optional wire slash-command name when namespaced by a plugin (e.g. "ryugi:artifacts").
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
	mu           sync.Mutex
	usedPages    int
	usedBytes    int64
	compacting   *AttachmentBudgetSnapshot
	pending      map[string]pdfBudgetReservation
	committed    map[string]pdfBudgetReservation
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

	isDelim := func(b byte) bool {
		switch b {
		case ' ', '\t', '\r', '\n', '\f', 0, '(', ')', '<', '>', '[', ']', '{', '}', '/', '%':
			return true
		}
		return false
	}
	skipWSAndComments := func(i int) int {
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
	readToken := func(i int) (tok string, next int, ok bool) {
		i = skipWSAndComments(i)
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
			for i < len(data) && !isDelim(data[i]) {
				i++
			}
			return string(data[start:i]), i, true
		}
		start := i
		for i < len(data) && !isDelim(data[i]) {
			i++
		}
		return string(data[start:i]), i, true
	}

	pageCount := 0
	declaredRootCount := -1
	hasCatalog := false
	hasPages := false
	prevTok := ""
	i := 0
	for i < len(data) {
		tok, next, ok := readToken(i)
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
			peek1, p1Next, ok1 := readToken(i)
			if ok1 {
				if _, errGen := strconv.Atoi(peek1); errGen == nil {
					if peek2, _, ok2 := readToken(p1Next); ok2 && peek2 == "R" {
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
func buildClaudeUserContent(req agentsvc.ProviderTurnRequest, skillTargets map[string]SkillTarget) any {
	return buildClaudeUserContentWithBudget(req, skillTargets, nil, "")
}

func readBoundedFile(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("file exceeded %d byte limit", maxBytes)
	}
	return data, nil
}

// buildClaudeUserContentWithBudget constructs the `message.content` value for Claude stream-json
// user frames: reserves text + images BEFORE PDFs against the session-wide 28 MiB / 100-page budget,
// extracts Office/Notebook .txt sidecars, always includes saved path references, appends file refs
// before skill dispatch, and places media blocks before text (matching T3 Code ClaudeAdapterV2).
func buildClaudeUserContentWithBudget(req agentsvc.ProviderTurnRequest, skillTargets map[string]SkillTarget, budget *AttachmentBudget, reservationKey string) any {
	baseText, mentionsFrom := buildClaudePromptTextWithOffset(req)

	var (
		mediaBlocks      []map[string]any
		fileRefs         []string
		totalBase64Bytes int64
	)

	// Reserve prompt text bytes in session budget first.
	textBytes := int64(len(baseText))
	if textBytes > 0 {
		totalBase64Bytes += textBytes
		if budget != nil {
			_ = budget.ReserveBytes(reservationKey, textBytes)
		}
	}

	type imageCandidate struct {
		path string
		mime string
	}
	var imageCandidates []imageCandidate
	var pdfCandidates []string
	var otherFileCandidates []string
	seenPaths := make(map[string]bool)

	for _, m := range req.Media {
		p := strings.TrimSpace(m.Path)
		if p != "" {
			seenPaths[p] = true
		}
		switch m.Kind {
		case agentsvc.MediaKindLocalImage:
			if p != "" {
				imageCandidates = append(imageCandidates, imageCandidate{path: p, mime: m.MimeType})
			}
		case agentsvc.MediaKindFile:
			if strings.EqualFold(filepath.Ext(p), ".pdf") || strings.EqualFold(m.MimeType, "application/pdf") {
				if p != "" {
					pdfCandidates = append(pdfCandidates, p)
				}
			} else if p != "" {
				otherFileCandidates = append(otherFileCandidates, p)
			}
		default:
			if p != "" {
				otherFileCandidates = append(otherFileCandidates, p)
			} else if u := strings.TrimSpace(m.URL); u != "" {
				fileRefs = append(fileRefs, u)
			}
		}
	}
	for _, att := range req.Attachments {
		p := strings.TrimSpace(att)
		if p == "" || seenPaths[p] {
			continue
		}
		seenPaths[p] = true
		if normalizeClaudeImageMime("", p) != "" {
			imageCandidates = append(imageCandidates, imageCandidate{path: p})
		} else if strings.EqualFold(filepath.Ext(p), ".pdf") {
			pdfCandidates = append(pdfCandidates, p)
		} else {
			otherFileCandidates = append(otherFileCandidates, p)
		}
	}

	appendImage := func(path, explicitMime string) bool {
		clean := strings.TrimSpace(path)
		if clean == "" {
			return false
		}
		info, err := os.Stat(clean)
		if err != nil || info.IsDir() || info.Size() <= 0 {
			return false
		}
		estB64 := base64EncodedBlockBytes(info.Size())
		if totalBase64Bytes+estB64 > claudeMaxAttachmentBase64Bytes {
			return false
		}
		mt := normalizeClaudeImageMime(explicitMime, clean)
		if mt == "" {
			return false
		}
		data, err := readBoundedFile(clean, claudeMaxAttachmentBase64Bytes)
		if err != nil || len(data) == 0 {
			return false
		}
		actualB64 := base64EncodedBlockBytes(int64(len(data)))
		if totalBase64Bytes+actualB64 > claudeMaxAttachmentBase64Bytes {
			return false
		}
		if budget != nil && !budget.ReserveBytes(reservationKey, actualB64) {
			return false
		}
		totalBase64Bytes += actualB64
		mediaBlocks = append(mediaBlocks, map[string]any{
			"type": "image",
			"source": map[string]any{
				"type":       "base64",
				"media_type": mt,
				"data":       base64.StdEncoding.EncodeToString(data),
			},
		})
		return true
	}

	appendPDF := func(path string) bool {
		clean := strings.TrimSpace(path)
		if clean == "" {
			return false
		}
		info, err := os.Stat(clean)
		if err != nil || info.IsDir() || info.Size() <= 0 || info.Size() > claudeMaxPDFBytes {
			return false
		}
		estB64 := base64EncodedBlockBytes(info.Size())
		if totalBase64Bytes+estB64 > claudeMaxAttachmentBase64Bytes {
			return false
		}
		data, err := readBoundedFile(clean, claudeMaxPDFBytes)
		if err != nil || len(data) == 0 {
			return false
		}
		pages, okPages := EstimateClaudePDFPages(data)
		if !okPages || pages <= 0 {
			return false
		}
		actualB64 := base64EncodedBlockBytes(int64(len(data)))
		if totalBase64Bytes+actualB64 > claudeMaxAttachmentBase64Bytes {
			return false
		}
		if budget != nil && !budget.ReservePDF(reservationKey, pages, actualB64) {
			return false
		}
		if budget == nil && pages > claudeMaxSessionPDFPages {
			return false
		}
		totalBase64Bytes += actualB64
		mediaBlocks = append(mediaBlocks, map[string]any{
			"type": "document",
			"source": map[string]any{
				"type":       "base64",
				"media_type": "application/pdf",
				"data":       base64.StdEncoding.EncodeToString(data),
			},
		})
		return true
	}

	// Pass 1: Process all images before PDFs so PDFs never crowd out images.
	for _, img := range imageCandidates {
		if appendImage(img.path, img.mime) {
			fileRefs = append(fileRefs, fmt.Sprintf("[Attached image is saved at: %s]", img.path))
		} else {
			fileRefs = append(fileRefs, img.path)
		}
	}
	// Pass 2: Process PDFs with remaining budget.
	for _, pdfPath := range pdfCandidates {
		if appendPDF(pdfPath) {
			fileRefs = append(fileRefs, fmt.Sprintf("[Attached PDF is saved at: %s]", pdfPath))
		} else {
			fileRefs = append(fileRefs, pdfPath)
		}
	}
	// Pass 3: Process other files + extract Office/Notebook .txt sidecars when supported.
	for _, fp := range otherFileCandidates {
		if sidecar := ExtractDocumentTextSidecar(fp); sidecar != "" {
			fileRefs = append(fileRefs, fmt.Sprintf("%s (extracted text saved at: %s)", fp, sidecar))
		} else {
			fileRefs = append(fileRefs, fp)
		}
	}

	var fileRefBlock string
	if len(fileRefs) > 0 {
		var refBuf strings.Builder
		refBuf.WriteString("Attached files:\n")
		for _, p := range fileRefs {
			refBuf.WriteString("- ")
			refBuf.WriteString(p)
			refBuf.WriteByte('\n')
		}
		fileRefBlock = strings.TrimRight(refBuf.String(), "\n")
	}

	if len(req.Skills) > 0 {
		merged := make(map[string]SkillTarget, len(skillTargets)+len(req.Skills))
		for k, v := range skillTargets {
			merged[k] = v
		}
		var chipNames []string
		for _, sk := range req.Skills {
			name := strings.TrimSpace(sk.Name)
			if name == "" {
				continue
			}
			pth := strings.TrimSpace(sk.Path)
			if existing, exists := merged[name]; !exists {
				merged[name] = SkillTarget{
					Path:               pth,
					UserInvocationOnly: sk.UserInvocationOnly,
					CommandName:        inferClaudePluginCommandName(name, pth),
				}
			} else {
				if sk.UserInvocationOnly && !existing.UserInvocationOnly {
					existing.UserInvocationOnly = true
				}
				if existing.Path == "" && pth != "" {
					existing.Path = pth
				}
				if existing.CommandName == "" {
					existing.CommandName = inferClaudePluginCommandName(name, existing.Path)
				}
				merged[name] = existing
			}
			chipNames = append(chipNames, name)
		}
		skillTargets = merged
		baseText = injectUnmentionedClaudeChipSkills(baseText, mentionsFrom, chipNames, skillTargets)
	}

	dispatch := PlanSkillDispatchFrom(baseText, mentionsFrom, skillTargets)
	if fileRefBlock != "" {
		if dispatch != nil {
			if dispatch.LeadingText != "" {
				dispatch.LeadingText = dispatch.LeadingText + "\n\n" + fileRefBlock
			} else if dispatch.CommandText != "" {
				dispatch.CommandText = dispatch.CommandText + "\n\n" + fileRefBlock
			} else {
				dispatch.LeadingText = fileRefBlock
			}
		} else if strings.TrimSpace(baseText) == "" {
			baseText = fileRefBlock
		} else {
			baseText = baseText + "\n\n" + fileRefBlock
		}
	}

	if len(mediaBlocks) == 0 && (dispatch == nil || dispatch.LeadingText == "") {
		if dispatch != nil && dispatch.CommandText != "" {
			return dispatch.CommandText
		}
		return baseText
	}

	// Place media blocks BEFORE text blocks (matching T3 Code ClaudeAdapterV2:3445-3473).
	blocks := make([]map[string]any, 0, len(mediaBlocks)+2)
	blocks = append(blocks, mediaBlocks...)
	if dispatch != nil {
		if dispatch.LeadingText != "" {
			blocks = append(blocks, map[string]any{"type": "text", "text": dispatch.LeadingText})
		}
		if dispatch.CommandText != "" {
			blocks = append(blocks, map[string]any{"type": "text", "text": dispatch.CommandText})
		}
	} else if baseText != "" {
		blocks = append(blocks, map[string]any{"type": "text", "text": baseText})
	}
	return blocks
}

func normalizeClaudeImageMime(explicit, path string) string {
	mt := strings.ToLower(strings.TrimSpace(explicit))
	if mt == "" {
		mt = strings.ToLower(strings.TrimSpace(mime.TypeByExtension(filepath.Ext(path))))
	}
	if idx := strings.IndexByte(mt, ';'); idx >= 0 {
		mt = strings.TrimSpace(mt[:idx])
	}
	switch mt {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return mt
	case "image/jpg":
		return "image/jpeg"
	default:
		return ""
	}
}

// ModelLedgerEntry captures cumulative token totals for one model inside one Claude CLI process.
type ModelLedgerEntry struct {
	Input         int64
	Output        int64
	ContextWindow int64
}

// ModelLedger maps model ID -> cumulative process-wide token usage from SDK result.modelUsage.
type ModelLedger map[string]ModelLedgerEntry

// LedgerDeltaUsage holds the process-wide incremental token growth between two result frames.
type LedgerDeltaUsage struct {
	InputTokens  int64
	OutputTokens int64
}

// ParseModelLedger decodes `result.modelUsage` from a Claude stream-json result frame.
func ParseModelLedger(raw json.RawMessage) (ModelLedger, map[string]int64) {
	if len(raw) == 0 {
		return nil, nil
	}
	var decoded map[string]struct {
		InputTokens              *float64 `json:"inputTokens"`
		OutputTokens             *float64 `json:"outputTokens"`
		CacheReadInputTokens     *float64 `json:"cacheReadInputTokens"`
		CacheCreationInputTokens *float64 `json:"cacheCreationInputTokens"`
		ContextWindow            *float64 `json:"contextWindow"`
	}
	if json.Unmarshal(raw, &decoded) != nil || len(decoded) == 0 {
		return nil, nil
	}
	ledger := make(ModelLedger, len(decoded))
	windows := make(map[string]int64, len(decoded))
	validLedger := true
	for model, entry := range decoded {
		if cw, ok := finiteNonNegativeInt64(entry.ContextWindow); ok && cw > 0 {
			windows[model] = cw
		}
		inTok, okIn := finiteNonNegativeInt64(entry.InputTokens)
		outTok, okOut := finiteNonNegativeInt64(entry.OutputTokens)
		if !okIn || !okOut {
			validLedger = false
			continue
		}
		cacheRead, _ := finiteNonNegativeInt64(entry.CacheReadInputTokens)
		cacheWrite, _ := finiteNonNegativeInt64(entry.CacheCreationInputTokens)
		cw, _ := finiteNonNegativeInt64(entry.ContextWindow)
		ledger[model] = ModelLedgerEntry{
			Input:         inTok + cacheRead + cacheWrite,
			Output:        outTok,
			ContextWindow: cw,
		}
	}
	if !validLedger || len(ledger) == 0 {
		return nil, windows
	}
	return ledger, windows
}

// ComputeLedgerDelta returns the positive token growth between previous and current ledgers.
// Matches T3 Code's claudeLedgerDelta: requires explicit non-nil prev baseline (initialized to
// an empty map at process start) and returns nil if any counter decreased or inputs are nil.
func ComputeLedgerDelta(prev, cur ModelLedger) *LedgerDeltaUsage {
	if prev == nil || cur == nil {
		return nil
	}
	var inDelta, outDelta int64
	for model, before := range prev {
		after, ok := cur[model]
		if !ok || after.Input < before.Input || after.Output < before.Output {
			return nil
		}
	}
	for model, after := range cur {
		before := prev[model]
		inDelta += after.Input - before.Input
		outDelta += after.Output - before.Output
	}
	return &LedgerDeltaUsage{
		InputTokens:  inDelta,
		OutputTokens: outDelta,
	}
}

func finiteNonNegativeInt64(v *float64) (int64, bool) {
	if v == nil || math.IsNaN(*v) || math.IsInf(*v, 0) || *v < 0 {
		return 0, false
	}
	return int64(math.Round(*v)), true
}

var (
	gateway503CooldownRE      = regexp.MustCompile(`^API Error: 503 \[[^\]\r\n]+\] \[429\]: \{"type":"error","error":\{"type":"rate_limit_error",[^\r\n]*\} \(reset after (?:(\d+)h ?)?(?:(\d+)m ?)?(?:(\d+)s)?\)`)
	gatewayCLIProxyOuter429RE = regexp.MustCompile(`\(reset after (?:(\d+)h ?)?(?:(\d+)m ?)?(?:(\d+)s)?\)\s*$`)
	gateway429CooldownRE      = regexp.MustCompile(`\(reset after (?:(\d+)h ?)?(?:(\d+)m ?)?(?:(\d+)s)?\)`)
	claudeContextFullText     = "Claude stopped: the prompt exceeds the model's context window. Run /compact or start a new thread."
)

func parseGatewayCooldownResetAt(re *regexp.Regexp, resultText string, now time.Time) string {
	m := re.FindStringSubmatch(strings.TrimSpace(resultText))
	if len(m) < 4 {
		return ""
	}
	var secs int64
	if m[1] != "" {
		if h, err := strconv.ParseInt(m[1], 10, 64); err == nil {
			secs += h * 3600
		}
	}
	if m[2] != "" {
		if mn, err := strconv.ParseInt(m[2], 10, 64); err == nil {
			secs += mn * 60
		}
	}
	if m[3] != "" {
		if s, err := strconv.ParseInt(m[3], 10, 64); err == nil {
			secs += s
		}
	}
	if secs <= 0 {
		return ""
	}
	return now.UTC().Add(time.Duration(secs) * time.Second).Format(time.RFC3339)
}

// truncateUTF8Runes trims s to at most maxRunes Unicode code points without splitting multi-byte UTF-8 (#40075).
func truncateUTF8Runes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes])
}

// DetectClaudeRootRefusal checks stderr for Claude CLI's root/sudo `--dangerously-skip-permissions` refusal.
func DetectClaudeRootRefusal(stderr string) bool {
	return strings.Contains(stderr, ClaudeRootRefusalMarker)
}

// DetectClaudeConversationMissing checks stderr/result for missing resume conversation ID errors.
func DetectClaudeConversationMissing(msg string) bool {
	return strings.Contains(msg, ClaudeConversationMissingError)
}

// FormatTurnError formats a clear user-facing error for Claude result errors and startup exits.
func FormatTurnError(subtype, resultText string, errList []string, terminalReason string) (status string, msg string) {
	status, msg, _ = FormatTurnErrorDetailed(subtype, resultText, errList, terminalReason, 0, time.Now())
	return status, msg
}

func formatClaudeErrorTerminalReason(tr, trimmedResult string) (string, bool) {
	switch tr {
	case "api_error":
		if strings.HasPrefix(trimmedResult, "API Error:") {
			return truncateUTF8Runes(trimmedResult, 500), true
		}
		return "Claude gave up after repeated API errors.", true
	case "malformed_tool_use_exhausted":
		return "Claude gave up after repeated malformed tool calls.", true
	case "budget_exhausted":
		return "Claude stopped: the turn's token budget was exhausted.", true
	case "structured_output_retry_exhausted":
		return "Claude could not produce the requested structured output.", true
	case "tool_deferred_unavailable":
		return "Claude could not resume a deferred tool call: the tool is no longer available.", true
	case "turn_setup_failed":
		return "Claude could not start the turn.", true
	case "blocking_limit", "prompt_too_long":
		return claudeContextFullText, true
	case "rapid_refill_breaker", "compaction_refill_too_fast":
		return "Claude stopped: the context refilled too quickly after compaction.", true
	case "image_error":
		return "Claude stopped: an image in the conversation could not be processed.", true
	case "model_error":
		return "Claude stopped: the model returned an error.", true
	default:
		return "", false
	}
}

// FormatTurnErrorDetailed mirrors T3 Code ClaudeAdapterV2's full terminal_reason, 429/529/403,
// CLIProxyAPI outer gateway cooldown parsing (#37692, #39695), UTF-8-safe truncation (#40075),
// and [ede_diagnostic] filtering.
func FormatTurnErrorDetailed(
	subtype, resultText string,
	errList []string,
	terminalReason string,
	apiErrorStatus int,
	receivedAt time.Time,
) (status string, msg string, resetAt string) {
	tr := strings.ToLower(strings.TrimSpace(terminalReason))
	if tr == "aborted_tools" || tr == "aborted_streaming" {
		return "interrupted", "", ""
	}
	trimmedResult := strings.TrimSpace(resultText)
	if receivedAt.IsZero() {
		receivedAt = time.Now()
	}

	// Match T3 Code ClaudeAdapterV2:12445-12447: on 403 permission denial, preserve Claude's actual
	// API error text rather than mislabeling it as an authentication failure (re-signing in cannot fix 403).
	if apiErrorStatus == 403 && trimmedResult != "" {
		return "failed", truncateUTF8Runes(trimmedResult, 500), ""
	}
	// Detect API proxy rewriting Claude Code version on 400 error (matching T3 Code claudeRewrittenVersion).
	if apiErrorStatus == 400 && strings.Contains(strings.ToLower(trimmedResult), "claude-code") && strings.Contains(strings.ToLower(trimmedResult), "version") {
		return "failed", truncateUTF8Runes(trimmedResult, 500), ""
	}

	// Gateway 503 wrapping upstream 429 cooldown.
	if apiErrorStatus == 503 && tr == "api_error" {
		if ra := parseGatewayCooldownResetAt(gateway503CooldownRE, trimmedResult, receivedAt); ra != "" {
			return "failed", "Claude API rate limit reached. Try again later.", ra
		}
	}
	if apiErrorStatus == 529 {
		return "failed", "Claude API is overloaded (529). Try again shortly.", ""
	}
	if apiErrorStatus == 429 {
		ra := ""
		if strings.HasPrefix(trimmedResult, "API Error: Request rejected (429) · All credentials for model ") {
			// Match T3 Code #37692: for CLIProxyAPI outer 429, ONLY parse the trailing outer cooldown;
			// never fall back to a nested upstream `(reset after ...)` inside the body.
			ra = parseGatewayCooldownResetAt(gatewayCLIProxyOuter429RE, trimmedResult, receivedAt)
		} else if strings.HasPrefix(trimmedResult, "API Error:") {
			ra = parseGatewayCooldownResetAt(gateway429CooldownRE, trimmedResult, receivedAt)
		}
		return "failed", "Claude API rate limit reached. Try again later.", ra
	}

	if msg, ok := formatClaudeErrorTerminalReason(tr, trimmedResult); ok {
		return "failed", msg, ""
	}

	sub := strings.ToLower(strings.TrimSpace(subtype))
	if strings.Contains(sub, "interrupt") {
		return "interrupted", "", ""
	}
	var parts []string
	for _, e := range errList {
		t := strings.TrimSpace(e)
		if t == "" || strings.HasPrefix(t, "[ede_diagnostic]") {
			continue
		}
		parts = append(parts, t)
	}
	if len(parts) > 0 {
		joined := strings.Join(parts, "; ")
		if strings.Contains(strings.ToLower(joined), "interrupt") {
			return "interrupted", "", ""
		}
		if strings.Contains(strings.ToLower(joined), "cancel") {
			return "cancelled", "", ""
		}
		return "failed", truncateUTF8Runes(joined, 500), ""
	}
	if trimmedResult != "" {
		if strings.Contains(strings.ToLower(trimmedResult), "interrupt") {
			return "interrupted", "", ""
		}
		return "failed", truncateUTF8Runes(trimmedResult, 500), ""
	}
	if sub != "" && sub != "success" {
		return "failed", fmt.Sprintf("claude turn failed: %s", subtype), ""
	}
	return "failed", "claude turn failed", ""
}

// --- Structured Workflow Progress State Machine (Matching T3 Code claudeWorkflowProgress.ts) ---

type WorkflowProgressEntry struct {
	Type           string `json:"type"`
	ID             string `json:"id,omitempty"`
	AgentID        string `json:"agentId,omitempty"`
	Index          *int   `json:"index,omitempty"`
	Title          string `json:"title,omitempty"`
	Label          string `json:"label,omitempty"`
	State          string `json:"state,omitempty"`
	PhaseTitle     string `json:"phaseTitle,omitempty"`
	Model          string `json:"model,omitempty"`
	Attempt        int    `json:"attempt,omitempty"`
	ToolCalls      int    `json:"toolCalls,omitempty"`
	Tokens         int64  `json:"tokens,omitempty"`
	TotalTokens    int64  `json:"totalTokens,omitempty"`
	DurationMs     int64  `json:"durationMs,omitempty"`
	StartedAt      *int64 `json:"startedAt,omitempty"`
	LastProgressAt *int64 `json:"lastProgressAt,omitempty"`
	CompletedAt    *int64 `json:"completedAt,omitempty"`
	PromptPreview  string `json:"promptPreview,omitempty"`
	ResultPreview  string `json:"resultPreview,omitempty"`
}

func (e WorkflowProgressEntry) effectiveKey() string {
	if k := strings.TrimSpace(e.AgentID); k != "" {
		return k
	}
	if k := strings.TrimSpace(e.ID); k != "" {
		return k
	}
	if e.Index != nil {
		return fmt.Sprintf("agent-%d", *e.Index)
	}
	return strings.TrimSpace(e.Label)
}

func (e WorkflowProgressEntry) effectiveTokens() int64 {
	if e.Tokens > 0 {
		return e.Tokens
	}
	return e.TotalTokens
}

type WorkflowProgressState struct {
	Phases []string
	Agents map[string]WorkflowProgressEntry
	Order  []string
}

func normalizeWorkflowState(st string, startedAt *int64) string {
	switch strings.ToLower(strings.TrimSpace(st)) {
	case "queued":
		return "queued"
	case "start":
		if startedAt == nil {
			return "queued"
		}
		return "running"
	case "", "running":
		return "running"
	case "done", "completed":
		return "completed"
	case "error", "failed":
		return "failed"
	case "cancelled", "canceled":
		return "cancelled"
	default:
		return strings.ToLower(strings.TrimSpace(st))
	}
}

func workflowStateRank(st string) int {
	switch st {
	case "queued":
		return 1
	case "running":
		return 2
	case "completed", "failed", "cancelled":
		return 3
	default:
		return 0
	}
}

// MergeWorkflowProgress merges incoming workflow_progress frames with regression guards
// (preventing out-of-order attempt/state rollbacks) and returns formatted delta lines.
func MergeWorkflowProgress(state *WorkflowProgressState, entries []WorkflowProgressEntry) string {
	if state == nil || len(entries) == 0 {
		return ""
	}
	if state.Agents == nil {
		state.Agents = make(map[string]WorkflowProgressEntry)
	}
	var lines []string
	for _, e := range entries {
		switch e.Type {
		case "workflow_phase":
			title := strings.TrimSpace(e.Title)
			if title == "" {
				continue
			}
			dup := false
			for _, p := range state.Phases {
				if p == title {
					dup = true
					break
				}
			}
			if !dup {
				state.Phases = append(state.Phases, title)
				lines = append(lines, "Phase: "+title)
			}
		case "workflow_agent":
			key := e.effectiveKey()
			if key == "" {
				continue
			}
			e.State = normalizeWorkflowState(e.State, e.StartedAt)
			e.TotalTokens = e.effectiveTokens()
			if prev, exists := state.Agents[key]; exists {
				// Guard against attempt or state regression (including attempt=0 against prev.Attempt>0 and terminal flip).
				if prev.Attempt > 0 && e.Attempt < prev.Attempt {
					continue
				}
				if e.Attempt == prev.Attempt {
					curRank := workflowStateRank(e.State)
					prevRank := workflowStateRank(prev.State)
					if curRank < prevRank {
						continue
					}
					if curRank == 3 && prevRank == 3 && e.State != prev.State {
						continue
					}
				}
				if prev.State == e.State &&
					prev.ToolCalls == e.ToolCalls &&
					prev.TotalTokens == e.TotalTokens &&
					prev.DurationMs == e.DurationMs &&
					prev.ResultPreview == e.ResultPreview &&
					prev.Model == e.Model &&
					prev.PhaseTitle == e.PhaseTitle {
					continue
				}
			} else {
				state.Order = append(state.Order, key)
			}
			state.Agents[key] = e
			lbl := strings.TrimSpace(e.Label)
			if lbl == "" {
				lbl = key
			}
			var meta []string
			if e.ToolCalls > 0 {
				meta = append(meta, fmt.Sprintf("%d tools", e.ToolCalls))
			}
			if e.TotalTokens > 0 {
				meta = append(meta, fmt.Sprintf("%d tok", e.TotalTokens))
			}
			if e.DurationMs > 0 {
				meta = append(meta, fmt.Sprintf("%.1fs", float64(e.DurationMs)/1000.0))
			}
			if len(meta) > 0 {
				lines = append(lines, fmt.Sprintf("- %s [%s] (%s)", lbl, e.State, strings.Join(meta, ", ")))
			} else {
				lines = append(lines, fmt.Sprintf("- %s [%s]", lbl, e.State))
			}
		}
	}
	if len(lines) == 0 {
		return ""
	}
	return strings.Join(lines, "\n") + "\n"
}
