//go:build !ios && !android

package kongdb

import (
	"sort"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

func genCacheKey() *rapid.Generator[string] {
	return rapid.SampledFrom([]string{"k1", "k2", "k3", "k4", "k5", " k1", "k2\n", "K1", "", "  "})
}

func genCacheRow() *rapid.Generator[TranslationCacheRow] {
	jsonish := rapid.OneOf(rapid.SampledFrom([]string{"", " ", "[]", `[{"a":1}]`}), genEdgeText())
	return rapid.Custom(func(t *rapid.T) TranslationCacheRow {
		return TranslationCacheRow{
			CacheKey:     genCacheKey().Draw(t, "key"),
			Op:           rapid.SampledFrom([]string{"to_english", " analyze_chinese ", ""}).Draw(t, "op"),
			Learning:     rapid.Bool().Draw(t, "learning"),
			Translated:   genEdgeText().Draw(t, "translated"),
			ReadingText:  genEdgeText().Draw(t, "reading"),
			PhrasesJSON:  jsonish.Draw(t, "phrases"),
			BatchJSON:    jsonish.Draw(t, "items"),
			ProviderKey:  genEdgeText().Draw(t, "provider"),
			Model:        genEdgeText().Draw(t, "model"),
			CreatedAtMs:  genStampMs().Draw(t, "created"),
			LastUsedAtMs: genTieMs().Draw(t, "last_used"),
		}
	})
}

// cacheModel is the reference LRU: a map plus "drop the least recently used
// entries, ties by key in byte order, until at most max remain".
type cacheModel struct {
	rows map[string]TranslationCacheRow
}

func (m *cacheModel) put(in TranslationCacheRow, maxEntries int) {
	r := in
	r.CacheKey = strings.TrimSpace(r.CacheKey)
	r.Op = strings.TrimSpace(r.Op)
	if strings.TrimSpace(r.PhrasesJSON) == "" {
		r.PhrasesJSON = "[]"
	}
	if strings.TrimSpace(r.BatchJSON) == "" {
		r.BatchJSON = "[]"
	}
	if old, ok := m.rows[r.CacheKey]; ok {
		r.CreatedAtMs = old.CreatedAtMs
	}
	m.rows[r.CacheKey] = r
	if maxEntries <= 0 || len(m.rows) <= maxEntries {
		return
	}
	keys := sortedKeys(m.rows)
	sort.SliceStable(keys, func(i, j int) bool { return m.rows[keys[i]].LastUsedAtMs < m.rows[keys[j]].LastUsedAtMs })
	for _, key := range keys[:len(m.rows)-maxEntries] {
		delete(m.rows, key)
	}
}

func translationCacheActions(db *DB, model *cacheModel) map[string]func(*rapid.T) {
	return map[string]func(*rapid.T){
		"put": func(rt *rapid.T) {
			row := genCacheRow().Draw(rt, "row")
			maxEntries := rapid.IntRange(-1, 4).Draw(rt, "max_entries")
			err := db.PutTranslationCache(row, maxEntries)
			if strings.TrimSpace(row.CacheKey) == "" {
				expectError(rt, err, "PutTranslationCache with a blank key")
				return
			}
			expectOK(rt, err, "PutTranslationCache")
			model.put(row, maxEntries)
			if maxEntries > 0 && len(model.rows) > maxEntries {
				rt.Fatalf("model kept %d entries above the limit %d", len(model.rows), maxEntries)
			}
		},
		"touch": func(rt *rapid.T) {
			key := genCacheKey().Draw(rt, "key")
			at := genStampMs().Draw(rt, "at")
			expectOK(rt, db.TouchTranslationCache(key, at), "TouchTranslationCache")
			if r, ok := model.rows[strings.TrimSpace(key)]; ok {
				r.LastUsedAtMs = at
				model.rows[r.CacheKey] = r
			}
		},
		"clear": func(rt *rapid.T) {
			n, err := db.ClearTranslationCache()
			expectOK(rt, err, "ClearTranslationCache")
			if int(n) != len(model.rows) {
				rt.Fatalf("ClearTranslationCache removed %d entries, want %d", n, len(model.rows))
			}
			model.rows = map[string]TranslationCacheRow{}
		},
	}
}

// TestProp_TranslationCacheMatchesLRUModel: the cache is a map from trimmed key
// to the last entry put, with the first creation time kept. A put with a
// positive limit leaves at most that many entries and evicts exactly the least
// recently used ones (ties by key); a non-positive limit never evicts; touch
// only moves an existing entry's recency; a blank key is never stored or found;
// keys that differ after trimming never return each other's translation.
func TestProp_TranslationCacheMatchesLRUModel(t *testing.T) {
	db := openPropDB(t)
	rapid.Check(t, func(rt *rapid.T) {
		resetPropDB(rt, db)
		model := &cacheModel{rows: map[string]TranslationCacheRow{}}
		actions := translationCacheActions(db, model)
		actions[""] = func(rt *rapid.T) {
			n, err := db.CountTranslationCache()
			expectOK(rt, err, "CountTranslationCache")
			if int(n) != len(model.rows) {
				rt.Fatalf("CountTranslationCache = %d, model holds %d: %v", n, len(model.rows), sortedKeys(model.rows))
			}
			for _, key := range []string{"k1", "k2", "k3", "k4", "k5", " k1", "K1", "", "  ", "missing"} {
				got, ok, gErr := db.GetTranslationCache(key)
				expectOK(rt, gErr, "GetTranslationCache")
				want, wantOK := model.rows[strings.TrimSpace(key)]
				if ok != wantOK || got != want {
					rt.Fatalf("GetTranslationCache(%q) = (%+v, %v), want (%+v, %v)", key, got, ok, want, wantOK)
				}
			}
		}
		rt.Repeat(actions)
	})
}
