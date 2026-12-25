package agentproto

import (
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// BotRepeatWindow is how long after a reply another that says the same is a
// repeat. The rule and its limits are Alma's, except that a new number is
// always news: "4 of 5 done" does not repeat "3 of 5 done".
const BotRepeatWindow = 10 * time.Minute

// RepeatsReply reports that later mostly says what earlier said: 70% of its
// pairs of letters are there already, and it adds little of its own.
func RepeatsReply(earlier, later string) bool {
	const minChars = 12
	a, b := lettersOnly(earlier), lettersOnly(later)
	if len(a) < minChars || len(b) < minChars {
		return false
	}
	known := numbersIn(earlier)
	if slices.ContainsFunc(numbersIn(later), func(n string) bool { return !slices.Contains(known, n) }) {
		return false
	}
	pairs := map[[2]rune]int{}
	for i := 0; i+1 < len(a); i++ {
		pairs[[2]rune{a[i], a[i+1]}]++
	}
	total, shared := len(b)-1, 0
	for i := 0; i+1 < len(b); i++ {
		if p := [2]rune{b[i], b[i+1]}; pairs[p] > 0 {
			pairs[p]--
			shared++
		}
	}
	return shared*10 >= total*7 && float64(total-shared) <= max(20, float64(total)*.3)
}

func numbersIn(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsDigit(r) })
}

func lettersOnly(s string) []rune {
	var out []rune
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			out = append(out, r)
		}
	}
	return out
}

const maxReactionRunes = 16

// IsReactionEmoji reports one short emoji, which may carry a skin tone or be
// joined from several.
func IsReactionEmoji(s string) bool {
	if s == "" || utf8.RuneCountInString(s) > maxReactionRunes {
		return false
	}
	pictured := false
	for _, r := range s {
		switch {
		case unicode.Is(unicode.So, r), r >= 0x1F1E6 && r <= 0x1F1FF, r == 0x203C, r == 0x2049:
			pictured = true
		case unicode.Is(unicode.Sk, r), r == 0x200D, r == 0xFE0F, r >= 0xE0020 && r <= 0xE007F: // skin tones, joiners, flag tags
		default:
			return false
		}
	}
	return pictured
}
