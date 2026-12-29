package botpersona

import (
	"strings"
	"unicode/utf8"
)

// Reword asks for a saved instruction in today's words, where it names a tool
// that is gone. Everything else stays as the user knows it.
func Reword(instruction, gone string) string {
	return `Below is a saved instruction that you follow on your own, at set times or when something happens. It names the tool ` + gone + `, which no longer exists. The tool say took its place: it takes a decision, which is nothing (the user hears nothing), now (the user gets text at once), or later (Kong holds text for a better moment), and for now and later the text itself.

Change only what names ` + gone + ` or its parameters, so that it says the same with say. A quiet end is decision nothing; a message is decision now with the text. Keep every other word, line, sign, and rule exactly as it is, in the language it is written in. Do not improve, shorten, or explain anything.

Answer with the whole instruction and nothing else.

--- the instruction ---
` + instruction
}

// Reworded reports whether text can stand for the instruction: whole, and
// without the tool that is gone.
func Reworded(instruction, text, gone string) bool {
	was, is := utf8.RuneCountInString(instruction), utf8.RuneCountInString(text)
	lines := func(s string) int { return len(strings.Split(strings.TrimSpace(s), "\n")) }
	return !strings.Contains(text, gone) && strings.Contains(text, "say") &&
		is*10 >= was*8 && is <= was*12/10+200 && strings.HasPrefix(text, "```") == strings.HasPrefix(instruction, "```") &&
		lines(text) >= lines(instruction)
}
