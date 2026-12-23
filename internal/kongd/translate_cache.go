//go:build !ios && !android

package kongd

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"kong/internal/agentproto"
	"sort"
	"strings"
	"sync"
	"time"

	"kong/internal/citation"
	"kong/internal/kongdb"
	"kong/internal/kongrpc"
	"kong/internal/translate"
)

const (
	defaultTranslationMemCacheMaxEntries = 512
	defaultTranslationDBCacheMaxEntries  = 10000
	translationCacheTouchIntervalMs      = int64(5 * time.Minute / time.Millisecond)
)

type translationCacheEntry struct {
	Op                string
	Learning          bool
	Translated        string
	ReadingText       string
	Phrases           []agentproto.TranslationPhrase
	BatchTranslated   []string
	ProviderKey       string
	Model             string
	LastUsedAtMs      int64
	persistedLastUsed int64
}

func (e translationCacheEntry) clone() translationCacheEntry {
	out := e
	if len(e.Phrases) > 0 {
		out.Phrases = append([]agentproto.TranslationPhrase(nil), e.Phrases...)
	}
	if len(e.BatchTranslated) > 0 {
		out.BatchTranslated = append([]string(nil), e.BatchTranslated...)
	}
	return out
}

type translationCache struct {
	mu      sync.Mutex
	entries map[string]translationCacheEntry
	maxMem  int
	maxDB   int
}

func newTranslationCache() *translationCache {
	return &translationCache{
		entries: make(map[string]translationCacheEntry),
		maxMem:  defaultTranslationMemCacheMaxEntries,
		maxDB:   defaultTranslationDBCacheMaxEntries,
	}
}

func hashTranslationCacheParts(parts ...string) string {
	h := sha256.New()
	for i, part := range parts {
		if i > 0 {
			_, _ = h.Write([]byte{0})
		}
		_, _ = h.Write([]byte(part))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func translationAnalyzeChineseCacheKey(text string, learning bool) string {
	flag := "0"
	if learning {
		flag = "1"
	}
	return hashTranslationCacheParts("v1", "analyze_chinese", flag, strings.TrimSpace(text))
}

func translationAnalyzeBatchChineseCacheKey(texts []string) string {
	parts := make([]string, 0, len(texts)+2)
	parts = append(parts, "v1", "analyze_chinese_batch")
	for _, t := range texts {
		parts = append(parts, strings.TrimSpace(t))
	}
	return hashTranslationCacheParts(parts...)
}

func translationToEnglishCacheKey(text string, isQuote bool, contextHint string) string {
	qFlag := "p"
	if isQuote {
		qFlag = "q"
	}
	return hashTranslationCacheParts("v1", "to_english", qFlag, strings.TrimSpace(contextHint), strings.TrimSpace(text))
}

func translationBatchToEnglishCacheKey(segs []translate.BatchSegment, contextHint string) string {
	parts := make([]string, 0, 3+len(segs))
	parts = append(parts, "v1", "to_english_batch", strings.TrimSpace(contextHint))
	for _, seg := range segs {
		qFlag := "p"
		if seg.IsQuote {
			qFlag = "q"
		}
		parts = append(parts, qFlag+"\x1f"+strings.TrimSpace(seg.Text))
	}
	return hashTranslationCacheParts(parts...)
}

func (c *translationCache) evictMemLocked() {
	if c.maxMem <= 0 || len(c.entries) <= c.maxMem {
		return
	}
	type pair struct {
		key string
		ts  int64
	}
	all := make([]pair, 0, len(c.entries))
	for k, v := range c.entries {
		all = append(all, pair{key: k, ts: v.LastUsedAtMs})
	}
	sort.Slice(all, func(i, j int) bool {
		return all[i].ts < all[j].ts
	})
	target := max(1, c.maxMem*3/4)
	drop := len(all) - target
	for i := 0; i < drop; i++ {
		delete(c.entries, all[i].key)
	}
}

func decodeTranslationCacheRow(row kongdb.TranslationCacheRow) (translationCacheEntry, bool) {
	ent := translationCacheEntry{
		Op:                row.Op,
		Learning:          row.Learning,
		Translated:        row.Translated,
		ReadingText:       row.ReadingText,
		ProviderKey:       row.ProviderKey,
		Model:             row.Model,
		LastUsedAtMs:      row.LastUsedAtMs,
		persistedLastUsed: row.LastUsedAtMs,
	}
	if s := strings.TrimSpace(row.PhrasesJSON); s != "" && s != "[]" && s != "null" {
		_ = json.Unmarshal([]byte(s), &ent.Phrases)
	}
	if s := strings.TrimSpace(row.BatchJSON); s != "" && s != "[]" && s != "null" {
		_ = json.Unmarshal([]byte(s), &ent.BatchTranslated)
	}
	if strings.TrimSpace(ent.Translated) == "" && len(ent.BatchTranslated) == 0 {
		return translationCacheEntry{}, false
	}
	return ent, true
}

func (c *translationCache) get(db *kongdb.DB, key string) (translationCacheEntry, bool) {
	if c == nil || strings.TrimSpace(key) == "" {
		return translationCacheEntry{}, false
	}
	nowMs := time.Now().UnixMilli()
	var touchDB bool

	c.mu.Lock()
	ent, ok := c.entries[key]
	if ok {
		ent.LastUsedAtMs = nowMs
		if db != nil && nowMs-ent.persistedLastUsed >= translationCacheTouchIntervalMs {
			ent.persistedLastUsed = nowMs
			touchDB = true
		}
		c.entries[key] = ent
		c.mu.Unlock()
		if touchDB {
			_ = db.TouchTranslationCache(key, nowMs)
		}
		return ent.clone(), true
	}
	c.mu.Unlock()

	if db == nil {
		return translationCacheEntry{}, false
	}
	row, found, err := db.GetTranslationCache(key)
	if err != nil || !found {
		return translationCacheEntry{}, false
	}
	ent, valid := decodeTranslationCacheRow(row)
	if !valid {
		return translationCacheEntry{}, false
	}
	ent.LastUsedAtMs = nowMs
	if nowMs-ent.persistedLastUsed >= translationCacheTouchIntervalMs {
		ent.persistedLastUsed = nowMs
		touchDB = true
	}

	c.mu.Lock()
	if c.entries == nil {
		c.entries = make(map[string]translationCacheEntry)
	}
	c.entries[key] = ent
	c.evictMemLocked()
	c.mu.Unlock()

	if touchDB {
		_ = db.TouchTranslationCache(key, nowMs)
	}
	return ent.clone(), true
}

func (c *translationCache) put(db *kongdb.DB, key string, ent translationCacheEntry) {
	if c == nil || strings.TrimSpace(key) == "" {
		return
	}
	if strings.TrimSpace(ent.Translated) == "" && len(ent.BatchTranslated) == 0 {
		return
	}
	nowMs := time.Now().UnixMilli()
	stored := ent.clone()
	stored.LastUsedAtMs = nowMs
	stored.persistedLastUsed = nowMs

	c.mu.Lock()
	if c.entries == nil {
		c.entries = make(map[string]translationCacheEntry)
	}
	c.entries[key] = stored
	c.evictMemLocked()
	maxDB := c.maxDB
	c.mu.Unlock()

	if db == nil {
		return
	}
	phrasesBytes, _ := json.Marshal(stored.Phrases)
	if len(stored.Phrases) == 0 {
		phrasesBytes = []byte("[]")
	}
	batchBytes, _ := json.Marshal(stored.BatchTranslated)
	if len(stored.BatchTranslated) == 0 {
		batchBytes = []byte("[]")
	}
	_ = db.PutTranslationCache(kongdb.TranslationCacheRow{
		CacheKey:     key,
		Op:           stored.Op,
		Learning:     stored.Learning,
		Translated:   stored.Translated,
		ReadingText:  stored.ReadingText,
		PhrasesJSON:  string(phrasesBytes),
		BatchJSON:    string(batchBytes),
		ProviderKey:  stored.ProviderKey,
		Model:        stored.Model,
		CreatedAtMs:  nowMs,
		LastUsedAtMs: nowMs,
	}, maxDB)
}

func (c *translationCache) count(db *kongdb.DB) int64 {
	if db != nil {
		if n, err := db.CountTranslationCache(); err == nil {
			return n
		}
	}
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return int64(len(c.entries))
}

func (c *translationCache) clear(db *kongdb.DB) int64 {
	var memCleared int64
	if c != nil {
		c.mu.Lock()
		memCleared = int64(len(c.entries))
		c.entries = make(map[string]translationCacheEntry)
		c.mu.Unlock()
	}
	if db != nil {
		if n, err := db.ClearTranslationCache(); err == nil {
			return n
		}
	}
	return memCleared
}

func (tp *translatePlugin) cacheDB() *kongdb.DB {
	if tp == nil || tp.server == nil {
		return nil
	}
	return tp.server.db
}

func (tp *translatePlugin) lookupAnalyzeChinese(text string, learning bool) (translationCacheEntry, bool) {
	if tp == nil || tp.cache == nil || strings.TrimSpace(text) == "" {
		return translationCacheEntry{}, false
	}
	db := tp.cacheDB()
	if ent, ok := tp.cache.get(db, translationAnalyzeChineseCacheKey(text, learning)); ok && strings.TrimSpace(ent.Translated) != "" {
		return ent, true
	}
	if !learning {
		if ent, ok := tp.cache.get(db, translationAnalyzeChineseCacheKey(text, true)); ok && strings.TrimSpace(ent.Translated) != "" {
			ent.Phrases = nil
			ent.Learning = false
			return ent, true
		}
	}
	return translationCacheEntry{}, false
}

func (tp *translatePlugin) storeAnalyzeChinese(
	text string,
	learning bool,
	translated, readingText string,
	phrases []agentproto.TranslationPhrase,
	provKey, model string,
) {
	if tp == nil || tp.cache == nil || strings.TrimSpace(text) == "" || strings.TrimSpace(translated) == "" {
		return
	}
	rt := strings.TrimSpace(readingText)
	if rt == "" {
		rt = translate.ReadingTranslation(text, translated)
	}
	tp.cache.put(tp.cacheDB(), translationAnalyzeChineseCacheKey(text, learning), translationCacheEntry{
		Op:          "analyze_chinese",
		Learning:    learning,
		Translated:  translated,
		ReadingText: rt,
		Phrases:     phrases,
		ProviderKey: provKey,
		Model:       model,
	})
}

func (tp *translatePlugin) lookupBatchToChinese(texts []string) ([]string, string, string, bool) {
	if tp == nil || tp.cache == nil || len(texts) == 0 {
		return nil, "", "", false
	}
	if len(texts) == 1 {
		if strings.TrimSpace(texts[0]) == "" {
			return []string{""}, "", "", true
		}
		ent, ok := tp.lookupAnalyzeChinese(texts[0], false)
		if !ok {
			return nil, "", "", false
		}
		return []string{ent.Translated}, ent.ProviderKey, ent.Model, true
	}
	ent, ok := tp.cache.get(tp.cacheDB(), translationAnalyzeBatchChineseCacheKey(texts))
	if !ok || len(ent.BatchTranslated) != len(texts) {
		return nil, "", "", false
	}
	for i, src := range texts {
		if strings.TrimSpace(src) != "" && strings.TrimSpace(ent.BatchTranslated[i]) == "" {
			return nil, "", "", false
		}
	}
	return append([]string(nil), ent.BatchTranslated...), ent.ProviderKey, ent.Model, true
}

func (tp *translatePlugin) storeBatchToChinese(texts, outs []string, provKey, model string) {
	if tp == nil || tp.cache == nil || len(texts) == 0 || len(outs) != len(texts) {
		return
	}
	first := ""
	for i, src := range texts {
		if strings.TrimSpace(src) == "" {
			continue
		}
		if strings.TrimSpace(outs[i]) == "" {
			return
		}
		if first == "" {
			first = outs[i]
		}
	}
	if len(texts) == 1 {
		if strings.TrimSpace(texts[0]) != "" && first != "" {
			tp.storeAnalyzeChinese(texts[0], false, first, "", nil, provKey, model)
		}
		return
	}
	if first == "" {
		return
	}
	tp.cache.put(tp.cacheDB(), translationAnalyzeBatchChineseCacheKey(texts), translationCacheEntry{
		Op:              "analyze_chinese",
		Translated:      first,
		BatchTranslated: append([]string(nil), outs...),
		ProviderKey:     provKey,
		Model:           model,
	})
}

func translationDocumentCacheKey(op, piece string) string {
	return hashTranslationCacheParts("v1", "document", op, strings.TrimSpace(piece))
}

func (tp *translatePlugin) lookupDocumentPiece(op, piece string) (translationCacheEntry, bool) {
	if tp == nil || tp.cache == nil || strings.TrimSpace(piece) == "" {
		return translationCacheEntry{}, false
	}
	return tp.cache.get(tp.cacheDB(), translationDocumentCacheKey(op, piece))
}

func (tp *translatePlugin) lookupSegmentsToEnglish(segs []translate.BatchSegment, contextHint string) ([]string, string, string, bool) {
	if tp == nil || tp.cache == nil || len(segs) == 0 {
		return nil, "", "", false
	}
	db := tp.cacheDB()
	if len(segs) == 1 {
		if strings.TrimSpace(segs[0].Text) == "" {
			return nil, "", "", false
		}
		key := translationToEnglishCacheKey(segs[0].Text, segs[0].IsQuote, contextHint)
		ent, ok := tp.cache.get(db, key)
		if !ok || strings.TrimSpace(ent.Translated) == "" {
			return nil, "", "", false
		}
		return []string{ent.Translated}, ent.ProviderKey, ent.Model, true
	}
	key := translationBatchToEnglishCacheKey(segs, contextHint)
	ent, ok := tp.cache.get(db, key)
	if !ok || len(ent.BatchTranslated) != len(segs) {
		return nil, "", "", false
	}
	for _, out := range ent.BatchTranslated {
		if strings.TrimSpace(out) == "" {
			return nil, "", "", false
		}
	}
	return ent.BatchTranslated, ent.ProviderKey, ent.Model, true
}

func (tp *translatePlugin) storeSegmentsToEnglish(
	segs []translate.BatchSegment,
	contextHint string,
	outs []string,
	provKey, model string,
) {
	if tp == nil || tp.cache == nil || len(segs) == 0 || len(outs) != len(segs) {
		return
	}
	for i := range segs {
		if strings.TrimSpace(segs[i].Text) == "" || strings.TrimSpace(outs[i]) == "" {
			return
		}
	}
	db := tp.cacheDB()
	if len(segs) == 1 {
		key := translationToEnglishCacheKey(segs[0].Text, segs[0].IsQuote, contextHint)
		tp.cache.put(db, key, translationCacheEntry{
			Op:          "to_english",
			Translated:  outs[0],
			ProviderKey: provKey,
			Model:       model,
		})
		return
	}
	batchKey := translationBatchToEnglishCacheKey(segs, contextHint)
	tp.cache.put(db, batchKey, translationCacheEntry{
		Op:              "to_english",
		Translated:      outs[0],
		BatchTranslated: outs,
		ProviderKey:     provKey,
		Model:           model,
	})
	if strings.TrimSpace(contextHint) == "" {
		for i, seg := range segs {
			if seg.IsQuote {
				qKey := translationToEnglishCacheKey(seg.Text, true, "")
				tp.cache.put(db, qKey, translationCacheEntry{
					Op:          "to_english",
					Translated:  outs[i],
					ProviderKey: provKey,
					Model:       model,
				})
			}
		}
	}
}

func (tp *translatePlugin) lookupInvokeCache(in kongrpc.MeshTranslateInvokeInput) (kongrpc.MeshTranslateInvokeOutput, bool) {
	if tp == nil || tp.cache == nil {
		return kongrpc.MeshTranslateInvokeOutput{}, false
	}
	if in.Document {
		out := kongrpc.MeshTranslateInvokeOutput{Cached: true}
		for _, seg := range in.Batch {
			ent, ok := tp.lookupDocumentPiece(in.Op, seg.Text)
			if !ok {
				return kongrpc.MeshTranslateInvokeOutput{}, false
			}
			out.BatchTranslated = append(out.BatchTranslated, ent.Translated)
			out.ProviderKey, out.Model = ent.ProviderKey, ent.Model
		}
		return out, len(in.Batch) > 0
	}
	switch in.Op {
	case "analyze_chinese":
		if len(in.Batch) > 0 {
			texts := make([]string, len(in.Batch))
			for i, seg := range in.Batch {
				texts[i] = seg.Text
			}
			outs, pk, model, ok := tp.lookupBatchToChinese(texts)
			if !ok {
				return kongrpc.MeshTranslateInvokeOutput{}, false
			}
			first := ""
			for _, s := range outs {
				if strings.TrimSpace(s) != "" {
					first = s
					break
				}
			}
			return kongrpc.MeshTranslateInvokeOutput{
				Translated:      first,
				BatchTranslated: outs,
				ProviderKey:     pk,
				Model:           model,
				Cached:          true,
			}, true
		}
		ent, ok := tp.lookupAnalyzeChinese(in.Text, in.Learning)
		if !ok {
			return kongrpc.MeshTranslateInvokeOutput{}, false
		}
		return kongrpc.MeshTranslateInvokeOutput{
			Translated:  ent.Translated,
			ReadingText: ent.ReadingText,
			Phrases:     ent.Phrases,
			ProviderKey: ent.ProviderKey,
			Model:       ent.Model,
			Cached:      true,
		}, true
	case "to_english":
		if len(in.Batch) > 0 {
			outs, pk, model, ok := tp.lookupSegmentsToEnglish(in.Batch, in.ContextHint)
			if !ok {
				return kongrpc.MeshTranslateInvokeOutput{}, false
			}
			first := ""
			if len(outs) > 0 {
				first = outs[0]
			}
			return kongrpc.MeshTranslateInvokeOutput{
				Translated:      first,
				BatchTranslated: outs,
				ProviderKey:     pk,
				Model:           model,
				Cached:          true,
			}, true
		}
		outs, pk, model, ok := tp.lookupSegmentsToEnglish([]translate.BatchSegment{{Text: in.Text}}, in.ContextHint)
		if !ok || len(outs) != 1 {
			return kongrpc.MeshTranslateInvokeOutput{}, false
		}
		return kongrpc.MeshTranslateInvokeOutput{
			Translated:  outs[0],
			ProviderKey: pk,
			Model:       model,
			Cached:      true,
		}, true
	default:
		return kongrpc.MeshTranslateInvokeOutput{}, false
	}
}

func (tp *translatePlugin) storeInvokeCache(in kongrpc.MeshTranslateInvokeInput, out kongrpc.MeshTranslateInvokeOutput) {
	if tp == nil || tp.cache == nil {
		return
	}
	if in.Document {
		if len(out.BatchTranslated) != len(in.Batch) {
			return
		}
		for i, seg := range in.Batch {
			tp.cache.put(tp.cacheDB(), translationDocumentCacheKey(in.Op, seg.Text), translationCacheEntry{
				Op: in.Op, Translated: out.BatchTranslated[i], ProviderKey: out.ProviderKey, Model: out.Model,
			})
		}
		return
	}
	switch in.Op {
	case "analyze_chinese":
		if len(in.Batch) > 0 {
			if len(out.BatchTranslated) == len(in.Batch) {
				texts := make([]string, len(in.Batch))
				for i, seg := range in.Batch {
					texts[i] = seg.Text
				}
				tp.storeBatchToChinese(texts, out.BatchTranslated, out.ProviderKey, out.Model)
			}
			return
		}
		tp.storeAnalyzeChinese(in.Text, in.Learning, out.Translated, out.ReadingText, out.Phrases, out.ProviderKey, out.Model)
	case "to_english":
		if len(in.Batch) > 0 {
			outs := out.BatchTranslated
			if len(outs) == 0 && len(in.Batch) == 1 && strings.TrimSpace(out.Translated) != "" {
				outs = []string{out.Translated}
			}
			tp.storeSegmentsToEnglish(in.Batch, in.ContextHint, outs, out.ProviderKey, out.Model)
			return
		}
		if strings.TrimSpace(in.Text) != "" && strings.TrimSpace(out.Translated) != "" {
			tp.storeSegmentsToEnglish([]translate.BatchSegment{{Text: in.Text}}, in.ContextHint, []string{out.Translated}, out.ProviderKey, out.Model)
		}
	}
}

func (tp *translatePlugin) cacheCount() int64 {
	if tp == nil {
		return 0
	}
	return tp.cache.count(tp.cacheDB())
}

func (tp *translatePlugin) clearCache() int64 {
	if tp == nil {
		return 0
	}
	return tp.cache.clear(tp.cacheDB())
}

type citationBatchTarget struct {
	kind     string // "quote_text" | "quote_comment" | "body"
	entryIdx int
	seg      translate.BatchSegment
}

func buildCitationContextHint(entries []citation.ProviderEntry, needBody bool, needText, needComment []bool) string {
	var hintParts []string
	hintRunes := 0
	for i, entry := range entries {
		if needText[i] || (!needComment[i] && !needBody) {
			continue
		}
		q := strings.TrimSpace(entry.Citation.Text)
		if q == "" {
			continue
		}
		r := []rune(q)
		if len(r) > 600 {
			q = string(r[:600]) + "…"
			r = []rune(q)
		}
		if hintRunes+len(r) > 1800 {
			break
		}
		hintParts = append(hintParts, "["+entry.ID+"]: "+q)
		hintRunes += len(r)
	}
	return strings.Join(hintParts, "\n")
}

func buildCitationBatchPlan(body string, entries []citation.ProviderEntry, needBody bool, needText, needComment []bool) ([]citationBatchTarget, []int) {
	const maxBatchBudgetRunes = 60_000
	reservedRunes := 0
	if needBody {
		reservedRunes += len([]rune(body))
	}
	for i, entry := range entries {
		if needComment[i] && entry.Citation.Comment != nil {
			reservedRunes += len([]rune(*entry.Citation.Comment))
		}
	}

	var primary []citationBatchTarget
	var overflowQuotes []int
	usedQuoteRunes := 0
	for i, entry := range entries {
		if needText[i] {
			qLen := len([]rune(entry.Citation.Text))
			if reservedRunes+usedQuoteRunes+qLen <= maxBatchBudgetRunes {
				primary = append(primary, citationBatchTarget{
					kind:     "quote_text",
					entryIdx: i,
					seg:      translate.BatchSegment{Text: entry.Citation.Text, IsQuote: true},
				})
				usedQuoteRunes += qLen
			} else {
				overflowQuotes = append(overflowQuotes, i)
			}
		}
		if needComment[i] && entry.Citation.Comment != nil {
			primary = append(primary, citationBatchTarget{
				kind:     "quote_comment",
				entryIdx: i,
				seg:      translate.BatchSegment{Text: *entry.Citation.Comment},
			})
		}
	}
	if needBody {
		primary = append(primary, citationBatchTarget{
			kind: "body",
			seg:  translate.BatchSegment{Text: body},
		})
	}
	return primary, overflowQuotes
}

func applyCitationBatchOutputs(body string, entries []citation.ProviderEntry, primary []citationBatchTarget, outs []string) string {
	newBody := body
	for i, t := range primary {
		switch t.kind {
		case "quote_text":
			entries[t.entryIdx].Citation.Text = outs[i]
		case "quote_comment":
			val := outs[i]
			entries[t.entryIdx].Citation.Comment = &val
		case "body":
			newBody = outs[i]
		}
	}
	return newBody
}

func finalizeCitationProviderPayload(body string, entries []citation.ProviderEntry) string {
	// Strip Chinese UI disambiguation anchors from the provider payload so residual
	// Chinese context never nudges the assistant back into replying in Chinese.
	for i := range entries {
		if translate.HasHan(entries[i].Citation.Prefix) {
			entries[i].Citation.Prefix = ""
		}
		if translate.HasHan(entries[i].Citation.Suffix) {
			entries[i].Citation.Suffix = ""
		}
	}
	return citation.FormatProviderBlock(body, entries)
}

func (tp *translatePlugin) tryFullCachedCitationPrompt(
	body string,
	entries []citation.ProviderEntry,
	needBody bool,
	needText, needComment []bool,
) (string, string, bool) {
	primary, overflow := buildCitationBatchPlan(body, entries, needBody, needText, needComment)
	if len(overflow) > 0 || len(primary) == 0 {
		return "", "", false
	}
	segs := make([]translate.BatchSegment, len(primary))
	for i, t := range primary {
		segs[i] = t.seg
	}
	hint := buildCitationContextHint(entries, needBody, needText, needComment)
	outs, pk, _, ok := tp.lookupSegmentsToEnglish(segs, hint)
	if !ok || len(outs) != len(primary) {
		return "", "", false
	}
	newBody := applyCitationBatchOutputs(body, entries, primary, outs)
	return finalizeCitationProviderPayload(newBody, entries), pk, true
}
