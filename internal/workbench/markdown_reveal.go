package workbench

import (
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
)

// MarkdownRevealed reports whether the markdown view el has revealed all the
// text it was given so far (see markdown.Revealed).
func MarkdownRevealed(el ui.Element) bool {
	return markdown.Revealed(el)
}
