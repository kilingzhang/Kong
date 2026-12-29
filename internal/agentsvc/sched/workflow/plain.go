//go:build !ios && !android

package workflow

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// The sentence the user decides by is read on a small card, often on a phone
// and by somebody who does not read code. Sessions write it as they write to
// each other, so Kong hands such a sentence back (docs/specs/workflows.md 7.1).

// longestShort is room for one full sentence in any language.
const longestShort = 200

// technical finds what only somebody who writes code reads: words marked as
// code, names of files, calls, names with underscores, and command lines.
var technical = []*regexp.Regexp{
	regexp.MustCompile("`[^`]*`"),
	regexp.MustCompile(`(?i)[\w./~-]*\w\.(?:go|py|js|ts|tsx|jsx|mjs|vue|svelte|swift|kt|java|rs|cc|cpp|cs|rb|php|sh|sql|css|scss|json|ya?ml|toml|lock|md|txt|xml|plist)\b`),
	regexp.MustCompile(`[A-Za-z_][\w.]*\(\)`),
	regexp.MustCompile(`\b[A-Za-z0-9]+(?:_[A-Za-z0-9]+)+\b`),
	regexp.MustCompile(`[A-Za-z][\w.]* --?[A-Za-z][\w-]*(?: \w+)?`),
}

// jsName is a name such as Node.js, which is no file.
var jsName = regexp.MustCompile(`^[A-Z]\w*\.js$`)

// notPlain says what keeps a sentence from being read by the user as it
// stands, "" for nothing. What the user wrote themselves is no foreign word to
// them.
func notPlain(short, wanted string) string {
	for _, re := range technical {
		for _, word := range re.FindAllString(short, -1) {
			if bare := strings.Trim(word, "`"); bare != "" && !strings.Contains(wanted, bare) && !jsName.MatchString(bare) {
				return "it names " + word + ", which means nothing to them"
			}
		}
	}
	if utf8.RuneCountInString(short) > longestShort {
		return "it is longer than a sentence"
	}
	return ""
}
