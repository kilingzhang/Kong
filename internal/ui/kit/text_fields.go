package kit

import (
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"kong/internal/ui/live"
)

// keyboardHelp is a text field whose on-screen keyboard can change what is typed.
type keyboardHelp[F any] interface {
	Capitalize(ui.CapitalizeKind) F
	Autocorrect(bool) F
}

// AsTyped has a phone's keyboard leave alone what is typed into field: an
// address, a path, a branch, a command or a key. It would make "Ls" of "ls".
func AsTyped[F keyboardHelp[F]](field F) F {
	return field.Capitalize(ui.CapitalizeNone).Autocorrect(false)
}

// Sentences has a phone's keyboard help with the words typed into field.
func Sentences[F keyboardHelp[F]](field F) F {
	return field.Capitalize(ui.CapitalizeSentences).Autocorrect(true)
}

// FocusWanted focuses field once *wanted is set, with value, its text, selected
// for the first key to replace.
func FocusWanted(field *ui.TextInputElement, wanted *bool, value func() string) {
	live.Sync(func() {
		if *wanted {
			*wanted = false
			field.Focus()
			field.SetTextSelection(0, utf8.RuneCountInString(value()))
		}
	})
}
