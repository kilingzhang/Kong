package labelmotion

import (
	"strings"
	"time"
)

type Token struct {
	text   string
	digits bool
}

// splitCodexLabelTokens cuts a changed label segment into runs of digits and
// everything else, so digits can roll while words beside them crossfade.
func SplitTokens(s string) []Token {
	if s == "" {
		return nil
	}
	var out []Token
	var b strings.Builder
	digits := false
	started := false
	flush := func() {
		if !started {
			return
		}
		out = append(out, Token{text: b.String(), digits: digits})
		b.Reset()
		started = false
	}
	for _, r := range s {
		d := r >= '0' && r <= '9'
		if started && d != digits {
			flush()
		}
		started = true
		digits = d
		b.WriteRune(r)
	}
	flush()
	return out
}

// codexLabelParts separates the shared prefix and suffix of two labels from
// the run that changed. Only that run is animated, as the source app does.
func agentLabelParts(prev, cur string) (prefix, suffix, oldMid, newMid string, ok bool) {
	if prev == "" || prev == cur {
		return
	}
	p, c := []rune(prev), []rune(cur)
	if len(p) > 96 || len(c) > 96 {
		return
	}
	i := 0
	for i < len(p) && i < len(c) && p[i] == c[i] {
		i++
	}
	j := 0
	for j < len(p)-i && j < len(c)-i && p[len(p)-1-j] == c[len(c)-1-j] {
		j++
	}
	oldMid = string(p[i : len(p)-j])
	newMid = string(c[i : len(c)-j])
	if oldMid == "" && newMid == "" {
		return
	}
	return string(p[:i]), string(p[len(p)-j:]), oldMid, newMid, true
}

func isAlphabeticWordRune(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '_' || r == '-' || r == '/' || (r >= 0x00C0 && r < 0x2E80)
}

// codexSnapLabelWordBounds expands oldMid/newMid outward to alphabetic word
// boundaries so morphs never split an English word or path mid-token (e.g.
// "Th" + "inking"/"ought") while still keeping digit runs ("3" + "s") intact.
func agentSnapLabelWordBounds(prefix, suffix, oldMid, newMid string) (string, string, string, string) {
	pr := []rune(prefix)
	sr := []rune(suffix)
	or := []rune(oldMid)
	nr := []rune(newMid)

	firstMidAlpha := func() bool {
		return (len(or) > 0 && isAlphabeticWordRune(or[0])) || (len(nr) > 0 && isAlphabeticWordRune(nr[0]))
	}
	for len(pr) > 0 && isAlphabeticWordRune(pr[len(pr)-1]) && firstMidAlpha() {
		r := pr[len(pr)-1]
		pr = pr[:len(pr)-1]
		or = append([]rune{r}, or...)
		nr = append([]rune{r}, nr...)
	}

	lastMidAlpha := func() bool {
		return (len(or) > 0 && isAlphabeticWordRune(or[len(or)-1])) || (len(nr) > 0 && isAlphabeticWordRune(nr[len(nr)-1]))
	}
	for len(sr) > 0 && isAlphabeticWordRune(sr[0]) && lastMidAlpha() {
		r := sr[0]
		sr = sr[1:]
		or = append(or, r)
		nr = append(nr, r)
	}
	return string(pr), string(sr), string(or), string(nr)
}

func MorphEase(p float32) float32 {
	p = clamp01(p)
	inv := 1 - p
	return 1 - inv*inv*inv
}

// How a piece of a label shows a change.
const (
	stays = iota
	rolls // a digit, up as it grows, down as it shrinks
	fades // words
)

// piece is a run of a changing label: what it said and what it says.
type piece struct {
	how      int
	old, new string
	delay    time.Duration
	oldW, w  float32
}

// changePieces cuts a change of a label from prev to cur into its pieces, and
// returns how long it takes: none for a label that shows its text at once.
func changePieces(prev, cur string) ([]piece, time.Duration) {
	prefix, suffix, oldMid, newMid, ok := agentLabelParts(prev, cur)
	if !ok {
		return nil, 0
	}
	prefix, suffix, oldMid, newMid = agentSnapLabelWordBounds(prefix, suffix, oldMid, newMid)
	var out []piece
	still := func(s string) {
		if s != "" {
			out = append(out, piece{how: stays, new: s})
		}
	}
	still(prefix)
	units := 0
	moves := func(how int, old, new string) {
		out = append(out, piece{how: how, old: old, new: new, delay: time.Duration(units) * DigitStagger})
		units++
	}
	was, is := SplitTokens(oldMid), SplitTokens(newMid)
	if len(was) != len(is) || len(is) == 0 {
		moves(fades, oldMid, newMid)
	} else {
		for i := range was {
			o, n := []rune(was[i].text), []rune(is[i].text)
			switch {
			case was[i].text == is[i].text:
				still(is[i].text)
			case was[i].digits && is[i].digits && len(o) == len(n):
				for k := range o {
					if o[k] == n[k] {
						still(string(n[k]))
					} else {
						moves(rolls, string(o[k]), string(n[k]))
					}
				}
			default:
				moves(fades, was[i].text, is[i].text)
			}
		}
	}
	still(suffix)
	if units == 0 {
		return nil, 0
	}
	return out, MorphDur + time.Duration(units-1)*DigitStagger
}

func clamp01(v float32) float32 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}
