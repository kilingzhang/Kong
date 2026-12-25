package botmemory

import (
	"cmp"
	"encoding/json"
	"slices"
	"strings"
	"time"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// The nightly run: exact copies go, temporary memories nobody used go, and what
// is about the same subject is merged by a model.

const (
	// TemporaryFor is how long a temporary memory stays that was never used.
	TemporaryFor = 30 * 24 * time.Hour
	// maxCluster is how many memories a model is shown at once.
	maxCluster = 20
	// alike is how much of the shorter of two memories the other has to share
	// for a model to look at both.
	alike = 0.25
)

func normalized(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(norm.NFC.String(s)), " "))
}

// Copies returns the memories that say word for word what another one says, by
// their ID, with the ID of the one that stays.
func Copies(ms []Memory) map[string]string {
	byText := map[string][]Memory{}
	for _, m := range ms {
		key := normalized(m.Content)
		if m.Temporary {
			key += "\x00" + m.SaidAt.Format("2006-01-02") // the same words may be about another day
		}
		byText[key] = append(byText[key], m)
	}
	gone := map[string]string{}
	for _, same := range byText {
		slices.SortStableFunc(same, better)
		for _, m := range same[1:] {
			gone[m.ID] = same[0].ID
		}
	}
	return gone
}

// better orders memories by which of two should stay: the more used, then the
// newer one.
func better(a, b Memory) int {
	if a.Temporary != b.Temporary {
		if b.Temporary {
			return -1
		}
		return 1
	}
	return cmp.Or(cmp.Compare(b.Uses, a.Uses), b.SaidAt.Compare(a.SaidAt))
}

// IsExpired reports a temporary memory that nobody needed.
func IsExpired(m Memory, now time.Time) bool {
	return m.Temporary && m.Uses == 0 && now.Sub(m.SaidAt) > TemporaryFor
}

// Clusters groups the memories that are about the same subject, by their words,
// closest first and at most maxCluster in one. One alone is in none.
func Clusters(ms []Memory) [][]Memory {
	words := make([]map[string]float64, len(ms))
	held := map[string]int{}
	for i, m := range ms {
		words[i] = textWords(m.Content)
		for w := range words[i] {
			held[w]++
		}
	}
	size := make([]float64, len(ms))
	for i := range ms {
		for w, base := range words[i] {
			words[i][w] = base * rarity(held[w], len(ms))
			size[i] += words[i][w]
		}
	}
	type pair struct {
		a, b int
		sim  float64
	}
	var pairs []pair
	for a := range ms {
		for b := a + 1; b < len(ms); b++ {
			shared := 0.0
			for w, x := range words[a] {
				if _, ok := words[b][w]; ok {
					shared += x
				}
			}
			if least := min(size[a], size[b]); least > 0 && shared/least >= alike {
				pairs = append(pairs, pair{a, b, shared / least})
			}
		}
	}
	slices.SortStableFunc(pairs, func(a, b pair) int { return cmp.Compare(b.sim, a.sim) })
	in := make([]int, len(ms)) // the group a memory is in, 0 for none
	groups := [][]int{nil}
	for _, p := range pairs {
		ga, gb := in[p.a], in[p.b]
		switch {
		case ga == 0 && gb == 0:
			in[p.a], in[p.b] = len(groups), len(groups)
			groups = append(groups, []int{p.a, p.b})
		case ga == gb:
		case ga == 0 || gb == 0:
			g, x := max(ga, gb), p.a
			if ga != 0 {
				x = p.b
			}
			if len(groups[g]) < maxCluster {
				groups[g], in[x] = append(groups[g], x), g
			}
		case len(groups[ga])+len(groups[gb]) <= maxCluster:
			for _, x := range groups[gb] {
				in[x] = ga
			}
			groups[ga], groups[gb] = append(groups[ga], groups[gb]...), nil
		}
	}
	var out [][]Memory
	for _, g := range groups {
		if len(g) > 1 {
			slices.Sort(g)
			cluster := make([]Memory, len(g))
			for i, x := range g {
				cluster[i] = ms[x]
			}
			out = append(out, cluster)
		}
	}
	return out
}

// MergePrompt asks how to put a cluster into fewer memories.
func MergePrompt(cluster []Memory) string {
	var sb, all strings.Builder
	sb.WriteString(mergeRules + "\n\nCluster of related memories:")
	for _, m := range cluster {
		id, _ := json.Marshal(m.ID)
		text, _ := json.Marshal(m.Content)
		sb.WriteString("\n- id: " + string(id) + ", content: " + string(text) + " (")
		if m.Temporary {
			sb.WriteString("temporary, ")
		}
		sb.WriteString("said " + m.SaidAt.Format("2006-01-02") + ")")
		all.WriteString(m.Content + "\n")
	}
	sb.WriteString(languageLine(Language(all.String())))
	return sb.String()
}

// Merge is what a cluster becomes: the memories to archive and those to add.
type Merge struct {
	Delete []string
	Add    []Memory
}

// ParseMerge reads the answer to MergePrompt. ok is false when it cannot be
// read or would lose something: a memory that goes has every name and number of
// its own in what stays.
func ParseMerge(out string, cluster []Memory) (m Merge, ok bool) {
	var raw struct {
		Delete     []string `json:"delete"`
		Synthesize []struct {
			Content    string `json:"content"`
			Durability string `json:"durability"`
		} `json:"synthesize"`
	}
	if json.Unmarshal([]byte(jsonObject.FindString(out)), &raw) != nil {
		return m, false
	}
	var stays strings.Builder
	latest := time.Time{}
	for _, c := range cluster {
		if slices.Contains(raw.Delete, c.ID) {
			m.Delete = append(m.Delete, c.ID)
			if c.SaidAt.After(latest) {
				latest = c.SaidAt
			}
		} else {
			stays.WriteString(c.Content + "\n")
		}
	}
	if len(m.Delete) == 0 {
		return Merge{}, true // a synthesis beside its originals would say all twice
	}
	for _, s := range raw.Synthesize {
		text := strings.Join(strings.Fields(s.Content), " ")
		if text == "" {
			continue
		}
		m.Add = append(m.Add, Memory{Content: text, Temporary: s.Durability == "temporary", SaidAt: latest})
		stays.WriteString(text + "\n")
	}
	kept := normalized(stays.String())
	if kept == "" {
		return Merge{}, false
	}
	for _, c := range cluster {
		if slices.Contains(m.Delete, c.ID) && !holds(kept, c.Content) {
			return Merge{}, false
		}
	}
	return m, true
}

// holds reports that text, normalized, has every name and number of memory.
func holds(text, memory string) bool {
	for i, w := range strings.FieldsFunc(memory, func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune(`,;:!?()[]"'、，。；：！？（）「」`, r) || isCJK(r)
	}) {
		w = strings.Trim(w, ".-")
		first := []rune(w + " ")[0]
		telling := strings.ContainsAny(w, "0123456789@_") || i > 0 && unicode.IsUpper(first)
		if telling && !strings.Contains(text, normalized(w)) {
			return false
		}
	}
	return true
}
