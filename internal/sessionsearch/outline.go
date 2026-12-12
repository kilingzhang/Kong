package sessionsearch

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// MaxTurns bounds the per-session outline used for search and semantic state.
	MaxTurns = 12
	// PromptHeadRunes keeps the beginning of a dictated prompt.
	PromptHeadRunes = 40
	// PromptTailRunes keeps the end of a long prompt.
	PromptTailRunes = 20
	// ReplyPreviewRunes bounds the assistant reply line.
	ReplyPreviewRunes = 40
	// SignalLineLimit bounds extra error-like lines copied from pasted logs.
	SignalLineLimit = 2
	// SignalLineRunes bounds each copied signal line.
	SignalLineRunes = 60
	// SignalPromptMinRunes enables signal extraction only for real pasted logs.
	SignalPromptMinRunes = 100
)

var (
	whitespaceRE = regexp.MustCompile(`\s+`)
	signalRE     = regexp.MustCompile(`(?i)error|fail|fatal|exception|panic|denied|refused|timeout|timed out|crash|invalid|not found|no such|cannot|unable|报错|失败|异常|超时|不允许|拒绝|连不上|起不来|找不到|不支持`)
	ackStripRE   = regexp.MustCompile(`[\s。．.．,，!！?？~～、:：;；"'“”‘’]+`)
)

var ackPhrases = map[string]struct{}{
	"ok": {}, "okay": {}, "yes": {}, "yeah": {}, "y": {}, "go": {}, "goon": {},
	"continue": {}, "next": {}, "proceed": {}, "start": {}, "doit": {}, "sure": {},
	"soundsgood": {}, "好": {}, "好的": {}, "好吧": {}, "嗯": {}, "嗯嗯": {}, "行": {},
	"可以": {}, "继续": {}, "继续吧": {}, "往下走": {}, "往下": {}, "下一步": {}, "接着": {},
	"接着来": {}, "开始": {}, "开始吧": {}, "去做": {}, "执行": {}, "按这个来": {},
	"没问题": {}, "好的继续": {}, "嗯继续": {}, "继续执行": {}, "可以的": {}, "可以了": {},
	"好继续": {}, "你继续": {}, "请继续": {},
}

// Turn is one searchable user/assistant exchange.
type Turn struct {
	TurnID string `json:"turn_id,omitempty"`
	User   string `json:"user,omitempty"`
	Reply  string `json:"reply,omitempty"`
}

// Segment records how far one rollout file has been indexed.
type Segment struct {
	Path         string `json:"path"`
	Offset       int64  `json:"offset,omitempty"`
	FileSize     int64  `json:"file_size,omitempty"`
	ModTimeMs    int64  `json:"mod_time_ms,omitempty"`
	Compressed   bool   `json:"compressed,omitempty"`
	CursorTurnID string `json:"cursor_turn_id,omitempty"`
	// CursorTurnSeq counts user prompts already seen in CursorTurnID, and
	// CursorLocalSeq counts prompts seen before any turn_context. Both are
	// needed to resume duplicate-prompt numbering exactly where it left off.
	CursorTurnSeq  int `json:"cursor_turn_seq,omitempty"`
	CursorLocalSeq int `json:"cursor_local_seq,omitempty"`
}

// Outline is the persisted, bounded search representation of one session.
type Outline struct {
	SessionID      string    `json:"session_id"`
	ThreadID       string    `json:"thread_id,omitempty"`
	Segments       []Segment `json:"segments,omitempty"`
	Turns          []Turn    `json:"turns,omitempty"`
	BackfilledAtMs int64     `json:"backfilled_at_ms,omitempty"`
	UpdatedAtMs    int64     `json:"updated_at_ms,omitempty"`
}

// Normalize collapses every run of whitespace to one space and trims the result.
func Normalize(text string) string {
	return strings.TrimSpace(whitespaceRE.ReplaceAllString(text, " "))
}

// TruncateRunes returns at most n runes without splitting UTF-8.
func TruncateRunes(text string, n int) string {
	text = strings.TrimSpace(text)
	if n <= 0 || utf8.RuneCountInString(text) <= n {
		return text
	}
	var b strings.Builder
	count := 0
	for _, r := range text {
		if count >= n {
			break
		}
		b.WriteRune(r)
		count++
	}
	return strings.TrimSpace(b.String())
}

// IsFiller reports whether a user turn is an acknowledgement with no topic.
func IsFiller(text string) bool {
	raw := strings.TrimSpace(text)
	clean := strings.ToLower(ackStripRE.ReplaceAllString(raw, ""))
	if _, ok := ackPhrases[clean]; ok {
		return true
	}
	if utf8.RuneCountInString(raw) >= 6 {
		return false
	}
	for _, r := range raw {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

// BuildTurn condenses one exchange into its searchable outline lines.
func BuildTurn(turnID, userRaw, replyRaw string) Turn {
	user := CutPrompt(userRaw)
	if user == "" {
		return Turn{}
	}
	return Turn{
		TurnID: strings.TrimSpace(turnID),
		User:   user,
		Reply:  TruncateRunes(Normalize(replyRaw), ReplyPreviewRunes),
	}
}

// CutPrompt keeps the prompt head, error-like pasted lines, and the prompt tail.
func CutPrompt(raw string) string {
	text := Normalize(raw)
	if text == "" {
		return ""
	}
	if utf8.RuneCountInString(text) <= PromptHeadRunes+PromptTailRunes+1 {
		return text
	}
	first := firstRunes(text, PromptHeadRunes)
	mid := ""
	if utf8.RuneCountInString(text) > SignalPromptMinRunes {
		seen := 0
		for _, line := range strings.Split(raw, "\n") {
			line = Normalize(line)
			if line == "" || strings.HasPrefix(line, "$") || !signalRE.MatchString(line) {
				continue
			}
			mid += " … " + firstRunes(line, SignalLineRunes)
			seen++
			if seen >= SignalLineLimit {
				break
			}
		}
	}
	return first + mid + "…" + lastRunes(text, PromptTailRunes)
}

func firstRunes(text string, n int) string {
	if n <= 0 {
		return ""
	}
	count := 0
	for i := range text {
		if count == n {
			return text[:i]
		}
		count++
	}
	return text
}

func lastRunes(text string, n int) string {
	if n <= 0 {
		return ""
	}
	count := 0
	for i := len(text); i > 0; {
		_, size := utf8.DecodeLastRuneInString(text[:i])
		i -= size
		count++
		if count == n {
			return text[i:]
		}
	}
	return text
}

// MergeTurn appends turn to outline, replacing an open turn with the same ID.
func MergeTurn(outline Outline, turn Turn) Outline {
	if strings.TrimSpace(turn.User) == "" {
		return outline
	}
	turns := append([]Turn(nil), outline.Turns...)
	if len(turns) > 0 {
		last := &turns[len(turns)-1]
		sameID := turn.TurnID != "" && last.TurnID == turn.TurnID
		sameOpen := turn.TurnID == "" && last.User == turn.User && last.Reply == ""
		if sameID || sameOpen {
			if last.User == "" {
				last.User = turn.User
			}
			if turn.Reply != "" {
				last.Reply = turn.Reply
			}
			if last.TurnID == "" {
				last.TurnID = turn.TurnID
			}
			outline.Turns = SelectTurns(turns)
			return outline
		}
	}
	for i := range turns {
		if turn.TurnID != "" && turns[i].TurnID == turn.TurnID {
			if turns[i].User == "" {
				turns[i].User = turn.User
			}
			if turn.Reply != "" {
				turns[i].Reply = turn.Reply
			}
			outline.Turns = SelectTurns(turns)
			return outline
		}
	}
	turns = append(turns, turn)
	outline.Turns = SelectTurns(turns)
	return outline
}

// MergeReply attaches an assistant reply to the newest turn without one.
func MergeReply(outline Outline, turnID, reply string) Outline {
	reply = TruncateRunes(Normalize(reply), ReplyPreviewRunes)
	if reply == "" {
		return outline
	}
	turns := append([]Turn(nil), outline.Turns...)
	for i := len(turns) - 1; i >= 0; i-- {
		sameTurn := turnID != "" && (turns[i].TurnID == turnID || strings.HasPrefix(turns[i].TurnID, turnID+"~"))
		if turnID != "" && turns[i].TurnID != "" && !sameTurn {
			continue
		}
		if turnID == "" && turns[i].Reply != "" {
			continue
		}
		turns[i].Reply = reply
		outline.Turns = turns
		return outline
	}
	return outline
}

// SelectTurns keeps chapter openers, the last two turns, and at most MaxTurns.
func SelectTurns(turns []Turn) []Turn {
	nonEmpty := make([]Turn, 0, len(turns))
	for _, turn := range turns {
		if strings.TrimSpace(turn.User) != "" {
			nonEmpty = append(nonEmpty, turn)
		}
	}
	if len(nonEmpty) == 0 {
		return nil
	}
	filtered := make([]Turn, 0, len(nonEmpty))
	for _, turn := range nonEmpty {
		if !IsFiller(turn.User) {
			filtered = append(filtered, turn)
		}
	}
	if len(filtered) == 0 {
		filtered = nonEmpty
	}

	keep := make([]Turn, 0, len(filtered))
	var prev map[string]struct{}
	for _, turn := range filtered {
		grams := Trigrams(turn.User)
		duplicate := false
		if prev != nil {
			shared := sharedGramCount(grams, prev)
			duplicate = shared >= 3 && float64(shared)/float64(max(1, min(len(grams), len(prev)))) >= 0.30
		}
		if !duplicate {
			keep = append(keep, turn)
		}
		prev = grams
	}
	for _, turn := range filtered[max(0, len(filtered)-2):] {
		found := false
		for _, kept := range keep {
			if kept == turn {
				found = true
				break
			}
		}
		if !found {
			keep = append(keep, turn)
		}
	}
	if len(keep) <= MaxTurns {
		return keep
	}
	selected := make([]Turn, 0, MaxTurns)
	for i := 0; i < MaxTurns; i++ {
		idx := 0
		if MaxTurns > 1 {
			idx = (i*(len(keep)-1) + (MaxTurns-1)/2) / (MaxTurns - 1)
		}
		if idx < 0 {
			idx = 0
		}
		if idx >= len(keep) {
			idx = len(keep) - 1
		}
		turn := keep[idx]
		if len(selected) > 0 && selected[len(selected)-1] == turn {
			continue
		}
		selected = append(selected, turn)
	}
	return selected
}

// Trigrams returns ASCII words of length >= 3 and CJK trigrams.
func Trigrams(text string) map[string]struct{} {
	out := make(map[string]struct{})
	lower := strings.ToLower(text)
	var ascii strings.Builder
	flushASCII := func() {
		if ascii.Len() >= 3 {
			out[ascii.String()] = struct{}{}
		}
		ascii.Reset()
	}
	var cjk []rune
	flushCJK := func() {
		if len(cjk) == 0 {
			return
		}
		if len(cjk) < 3 {
			out[string(cjk)] = struct{}{}
		}
		for i := 0; i+2 < len(cjk); i++ {
			out[string(cjk[i:i+3])] = struct{}{}
		}
		cjk = cjk[:0]
	}
	for _, r := range lower {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			flushCJK()
			ascii.WriteRune(r)
			continue
		}
		flushASCII()
		if unicode.Is(unicode.Han, r) {
			cjk = append(cjk, r)
			continue
		}
		flushCJK()
	}
	flushASCII()
	flushCJK()
	return out
}

func sharedGramCount(a, b map[string]struct{}) int {
	count := 0
	for gram := range a {
		if _, ok := b[gram]; ok {
			count++
		}
	}
	return count
}

// Digest renders the semantic state line for one session.
func Digest(sessionID, title string, turns []Turn, fallback string) string {
	head := strings.TrimSpace(sessionID) + "| " + strings.TrimSpace(title)
	if len(turns) == 0 {
		if fallback = Normalize(fallback); fallback != "" {
			return head + " :: " + fallback
		}
		return head
	}
	lines := make([]string, 0, len(turns))
	for _, turn := range turns {
		line := turn.User
		if turn.Reply != "" {
			line += "‹" + turn.Reply
		}
		lines = append(lines, line)
	}
	return head + " :: " + strings.Join(lines, " / ")
}
