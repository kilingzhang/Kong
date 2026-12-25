package botmemory

import (
	"cmp"
	"math"
	"slices"
	"strings"
	"unicode"
)

// Finding memories by their words, as Alma does where it has no embedding
// model. Kong has none.

const (
	wordsThreshold = 0.05 // the least score a memory needs
	wordsEnough    = 4.0  // a long text is not expected to share more than this
	wordsShared    = 0.5  // the least a memory has to share: one character is chance
	cjkCharWeight  = 0.3  // one shared character says little next to a pair
)

// stopWords carry no subject. "user" and 用户 open nearly every memory.
var stopWords = func() map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(`the a an and or but of to in on at by for from with without as is are was were be been being am do does did
		done have has had this that these those it its he she they them his her their we us our you your my me mine what which who whom how why
		when where there here can could will would should may might must shall not no yes if then than so too very just also about into over
		user users please ok okay
		用户 什么 怎么 这个 那个 一个 我们 你们 他们 可以 没有 不是 就是 还是 但是 因为 所以 如果 一下 知道 现在 时候
		ユーザー する です ます した して いる こと これ それ`) {
		m[w] = true
	}
	return m
}()

// stopChars never count on their own, nor does a pair made of two of them.
var stopChars = func() map[rune]bool {
	m := map[rune]bool{}
	for _, r := range "的了是在我你他她它们和与及或就都而也很不有这那个一上下来去到说要会着没好吗呢吧啊呀么什怎请把被让给对从为以用户のはがをにでとてもしたすいるんだなかられ" {
		m[r] = true
	}
	return m
}()

func isCJK(r rune) bool {
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul)
}

// textWords is text's words, each with how much sharing it says: words of
// other scripts whole, runs of Chinese, Japanese and Korean by character
// pair, and by character for a little.
func textWords(text string) map[string]float64 {
	out := map[string]float64{}
	var run []rune
	cjk := false
	flush := func() {
		if len(run) == 0 {
			return
		}
		if !cjk {
			w := string(run)
			if !stopWords[w] && (len(run) > 1 || unicode.IsDigit(run[0])) {
				// A plural finds its singular.
				if n := len(w); n > 3 && w[n-1] == 's' && w[n-2] != 's' {
					w = w[:n-1]
				}
				out[w] = 1
			}
		} else if !stopWords[string(run)] {
			for i, r := range run {
				if !stopChars[r] {
					out[string(r)] = max(out[string(r)], cjkCharWeight)
				}
				if i == 0 {
					continue
				}
				pair := string(run[i-1 : i+1])
				switch a, b := stopChars[run[i-1]], stopChars[r]; {
				case stopWords[pair], a && b:
				case a, b:
					out[pair] = max(out[pair], 0.5)
				default:
					out[pair] = 1
				}
			}
		}
		run = run[:0]
	}
	for _, r := range strings.ToLower(text) {
		switch {
		case isCJK(r):
			if !cjk {
				flush()
			}
			cjk = true
			run = append(run, r)
		case unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r):
			if cjk {
				flush()
			}
			cjk = false
			run = append(run, r)
		default:
			flush()
		}
	}
	flush()
	return out
}

// Rank returns the memories that share words with query, best first. A word
// few memories hold counts for more. Of two equal ones the earlier in ms comes
// first.
func Rank(query string, ms []Memory) []Memory {
	q := textWords(query)
	if len(q) == 0 || len(ms) == 0 {
		return nil
	}
	held := make([]map[string]float64, len(ms))
	in := map[string]int{}
	for i, m := range ms {
		held[i] = textWords(m.Content)
		for w := range held[i] {
			if _, ok := q[w]; ok {
				in[w]++
			}
		}
	}
	least, total := 0.0, 0.0
	weight := make(map[string]float64, len(q))
	for w, base := range q {
		least += base
		weight[w] = base * rarity(in[w], len(ms))
		total += weight[w]
	}
	least, total = min(least, wordsShared), min(total, wordsEnough)
	type hit struct {
		m     Memory
		score float64
	}
	var hits []hit
	for i, m := range ms {
		sum, shared := 0.0, 0.0
		for w := range held[i] {
			sum += weight[w]
			shared += q[w]
		}
		if score := min(sum/total, 1); shared >= least && score >= wordsThreshold {
			hits = append(hits, hit{m, score})
		}
	}
	slices.SortStableFunc(hits, func(a, b hit) int { return cmp.Compare(b.score, a.score) })
	out := make([]Memory, len(hits))
	for i, h := range hits {
		out[i] = h.m
	}
	return out
}

// rarity is how much a word says that held of n memories have.
func rarity(held, n int) float64 {
	if held == 0 || n == 0 {
		return 1
	}
	return math.Log(1+float64(n)/float64(held)) / math.Log(1+float64(n))
}
