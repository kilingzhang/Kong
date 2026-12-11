package sessionsearch

import (
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Search scores literal matches across title, project, and stored outline turns.
func (idx *Index) Search(query string, metas []Meta, limit int) ([]Hit, int) {
	if idx == nil {
		return nil, 0
	}
	q := strings.ToLower(Normalize(query))
	if q == "" {
		return nil, idx.Indexed(metas)
	}
	tokens := queryTokens(q)
	idx.mu.RLock()
	defer idx.mu.RUnlock()

	indexed := 0
	updated := make(map[string]int64, len(metas))
	for _, meta := range metas {
		updated[meta.ID] = meta.UpdatedAt
	}
	hits := make([]Hit, 0, min(limit, len(metas)))
	for _, meta := range metas {
		outline, hasOutline := idx.outlines[meta.ID]
		if hasOutline && len(outline.Turns) > 0 {
			indexed++
		}
		hit, ok := literalHit(meta, outline, hasOutline, q, tokens)
		if !ok {
			continue
		}
		hits = append(hits, hit)
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		return updated[hits[i].SessionID] > updated[hits[j].SessionID]
	})
	if limit > 0 && len(hits) > limit {
		hits = hits[:limit]
	}
	return hits, indexed
}

func literalHit(meta Meta, outline Outline, hasOutline bool, q string, tokens []string) (Hit, bool) {
	type candidate struct {
		score    float64
		evidence string
		subtitle string
		turnID   string
	}
	best := candidate{}
	consider := func(score float64, evidence, subtitle, turnID string) {
		if score <= best.score {
			return
		}
		best = candidate{score: score, evidence: evidence, subtitle: subtitle, turnID: turnID}
	}
	if score, ok := textMatchScore(q, tokens, meta.Title); ok {
		consider(1.0*score, meta.Title, "", "")
	}
	if score, ok := textMatchScore(q, tokens, meta.ID); ok {
		consider(0.96*score, meta.ID, "", "")
	}
	if score, ok := textMatchScore(q, tokens, meta.NativeThreadID); ok {
		consider(0.94*score, meta.NativeThreadID, "", "")
	}
	for _, threadID := range meta.ThreadIDs {
		if score, ok := textMatchScore(q, tokens, threadID); ok {
			consider(0.93*score, threadID, "", "")
		}
	}
	if meta.ProjectName != "" {
		if score, ok := textMatchScore(q, tokens, meta.ProjectName); ok {
			consider(0.88*score, meta.ProjectName, "", "")
		}
	}
	if meta.ProjectPath != "" {
		if score, ok := textMatchScore(q, tokens, meta.ProjectPath); ok {
			consider(0.84*score, meta.ProjectPath, "", "")
		}
	}
	if hasOutline {
		for i := len(outline.Turns) - 1; i >= 0; i-- {
			turn := outline.Turns[i]
			if score, ok := textMatchScore(q, tokens, turn.User); ok {
				consider(0.80*score, turn.User, searchSubtitle(turn), turn.TurnID)
			}
			if score, ok := textMatchScore(q, tokens, turn.Reply); ok {
				consider(0.70*score, turn.Reply, replySubtitle(turn), turn.TurnID)
			}
		}
	}
	if meta.Summary != "" {
		if score, ok := textMatchScore(q, tokens, meta.Summary); ok {
			consider(0.62*score, meta.Summary, TruncateRunes(meta.Summary, 90), "")
		}
	}
	if best.score <= 0 {
		return Hit{}, false
	}
	return Hit{
		SessionID: meta.ID,
		Score:     best.score,
		Subtitle:  best.subtitle,
		TurnID:    best.turnID,
		Evidence:  best.evidence,
	}, true
}

func searchSubtitle(turn Turn) string {
	text := TruncateRunes(turn.User, 90)
	if text == "" {
		return TruncateRunes(turn.Reply, 90)
	}
	return text
}

func replySubtitle(turn Turn) string {
	user := TruncateRunes(turn.User, 34)
	reply := TruncateRunes(turn.Reply, 64)
	if user == "" {
		return reply
	}
	if reply == "" {
		return user
	}
	return user + " → " + reply
}

func textMatchScore(query string, tokens []string, text string) (float64, bool) {
	haystack := strings.ToLower(Normalize(text))
	if haystack == "" {
		return 0, false
	}
	if pos := strings.Index(haystack, query); pos >= 0 {
		// Earlier, shorter-field matches rank slightly higher.
		score := 1.0
		if pos > 0 {
			score -= min(0.12, float64(pos)/float64(max(1, len(haystack)))*0.12)
		}
		return score, true
	}
	if len(tokens) < 2 {
		return 0, false
	}
	for _, token := range tokens {
		if !strings.Contains(haystack, token) {
			return 0, false
		}
	}
	return 0.90, true
}

func queryTokens(q string) []string {
	fields := strings.Fields(q)
	out := make([]string, 0, len(fields))
	for _, field := range fields {
		field = strings.TrimSpace(field)
		if utf8.RuneCountInString(field) >= 1 {
			out = append(out, field)
		}
	}
	return out
}

// ShouldSkipSemantic is true when literal search already covers the query well
// enough that another model call is unlikely to improve the result.
func ShouldSkipSemantic(query string, hits []Hit, metas []Meta) bool {
	q := Normalize(query)
	if utf8.RuneCountInString(q) < 2 {
		return true
	}
	byID := make(map[string]Meta, len(metas))
	for _, meta := range metas {
		byID[meta.ID] = meta
	}
	for i, hit := range hits {
		if i >= 3 {
			break
		}
		meta := byID[hit.SessionID]
		if strings.Contains(strings.ToLower(meta.Title), strings.ToLower(q)) {
			return true
		}
	}
	grams := queryGrams(q)
	if len(grams) == 0 {
		return false
	}
	corpus := strings.Builder{}
	for i, hit := range hits {
		if i >= 3 {
			break
		}
		meta := byID[hit.SessionID]
		corpus.WriteString(meta.Title)
		corpus.WriteByte(' ')
		corpus.WriteString(hit.Evidence)
		corpus.WriteByte(' ')
	}
	if corpus.Len() == 0 {
		return false
	}
	covered := 0
	lower := strings.ToLower(corpus.String())
	for gram := range grams {
		if strings.Contains(lower, gram) {
			covered++
		}
	}
	return float64(covered)/float64(len(grams)) >= 0.9
}

func queryGrams(text string) map[string]struct{} {
	out := make(map[string]struct{})
	var han []rune
	var ascii strings.Builder
	flushASCII := func() {
		if ascii.Len() >= 2 {
			out[ascii.String()] = struct{}{}
		}
		ascii.Reset()
	}
	flushHan := func() {
		for i := 0; i+1 < len(han); i++ {
			out[string(han[i:i+2])] = struct{}{}
		}
		han = han[:0]
	}
	for _, r := range strings.ToLower(text) {
		if unicode.Is(unicode.Han, r) {
			flushASCII()
			han = append(han, r)
			continue
		}
		flushHan()
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			ascii.WriteRune(r)
		} else {
			flushASCII()
		}
	}
	flushASCII()
	flushHan()
	return out
}

// BestTurnForQuery picks the outline turn that overlaps the query most.
func BestTurnForQuery(query string, turns []Turn) Turn {
	grams := queryGrams(query)
	best := Turn{}
	bestScore := -1
	for i := len(turns) - 1; i >= 0; i-- {
		text := strings.ToLower(turns[i].User)
		score := 0
		for gram := range grams {
			if strings.Contains(text, gram) {
				score++
			}
		}
		if score > bestScore {
			best, bestScore = turns[i], score
		}
	}
	return best
}
