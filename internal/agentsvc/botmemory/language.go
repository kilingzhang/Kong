package botmemory

import (
	"strings"
	"unicode"
)

// Language is the language text is written in, "" for English and any other
// that needs no word about it.
//
// Paths, URLs, identifiers and fenced code are not words the user writes
// in: a Chinese question about ~/Library/Application Support/ChatMemo
// counted every letter of the path as English and came out an English
// memory beside Chinese ones. Only their CJK
// characters count.
func Language(text string) string {
	var han, kana, hangul, latin int
	for i, part := range strings.Split(text, "```") {
		code := i%2 == 1
		for _, tok := range strings.Fields(part) {
			codeish := code || strings.ContainsAny(tok, "/\\._`~=$@{}<>[]|#")
			for _, r := range tok {
				switch {
				case unicode.Is(unicode.Hiragana, r), unicode.Is(unicode.Katakana, r):
					kana++
				case unicode.Is(unicode.Hangul, r):
					hangul++
				case unicode.Is(unicode.Han, r):
					han++
				case !codeish && r < 0x80 && unicode.IsLetter(r):
					latin++
				}
			}
		}
	}
	// One CJK character carries about a word: a Chinese sentence with a
	// few product names in it is still Chinese.
	cjk := han + kana + hangul
	if cjk < 4 || cjk*4 < latin {
		return ""
	}
	switch {
	case kana >= 2:
		return "Japanese"
	case hangul > han:
		return "Korean"
	}
	return "Chinese"
}

// languageLine has memories written in lang.
func languageLine(lang string) string {
	if lang == "" {
		return ""
	}
	return "\n\nLANGUAGE: The user writes in " + lang + ". Write every memory's \"content\" in " + lang + ", not English, keeping names, code, file paths and product names as they are."
}
