package botvoice

import (
	"strings"
	"unicode"
)

// Language guesses what language a message is in: "zh", "ja", "ko", "ru", or one
// written in Latin letters, "" for one it cannot tell.
func Language(words string) string {
	var han, kana, hangul, cyrillic, latin int
	for _, r := range words {
		switch {
		case unicode.In(r, unicode.Hiragana, unicode.Katakana):
			kana++
		case unicode.Is(unicode.Han, r):
			han++
		case unicode.Is(unicode.Hangul, r):
			hangul++
		case unicode.Is(unicode.Cyrillic, r):
			cyrillic++
		case unicode.IsLetter(r):
			latin++
		}
	}
	// A Chinese voice reads English words well, and an English one skips Chinese.
	switch {
	case kana > 0 && kana*4 >= han:
		return "ja"
	case hangul > 0:
		return "ko"
	case han > 0:
		return "zh"
	case cyrillic > latin:
		return "ru"
	case latin == 0:
		return ""
	}
	best, most := "", 0
	seen := map[string]int{}
	for _, w := range strings.FieldsFunc(strings.ToLower(words), func(r rune) bool { return !unicode.IsLetter(r) }) {
		for lang, known := range commonWords {
			if strings.Contains(known, " "+w+" ") {
				seen[lang]++
			}
		}
	}
	for _, lang := range latinLanguages {
		if seen[lang] > most {
			best, most = lang, seen[lang]
		}
	}
	return best
}

// latinLanguages is in the order that settles a tie.
var latinLanguages = []string{"en", "es", "fr", "de", "it", "pt", "nl"}

var commonWords = map[string]string{
	"en": " the and you is are it to of in that i my was for on with have this not be done what your me so just it's i'm okay yes good hey hi morning night ",
	"es": " el la los las que de y en un una es por con para no se lo como más pero está muy bien hola ya te mi buenos noches gracias ",
	"fr": " le la les des et est que un une je tu il pas pour dans ce qui sur avec très bien mais oui bonjour merci c'est ça mon ton nuit ",
	"de": " der die das und ist ich du nicht ein eine es zu mit auf für den dem sich auch wie war gut ja hallo danke noch schon wir morgen nacht ",
	"it": " il lo gli che di e un una è per con non sono ho come più ma molto bene ciao grazie questo mi ti anche sì notte ",
	"pt": " o os as que de e um uma é por com para não se como mais mas muito bem olá obrigado você eu está já noite ",
	"nl": " de het een en is ik je niet van dat in op te met voor zijn ook goed ja hallo dank wel maar nog naar nacht ",
}
