package kit

import (
	"strconv"

	"github.com/egoist/mygo/ui"
)

// DiffLineNumberSize is the font size of a diff's line numbers.
const DiffLineNumberSize float32 = 10.5

// DiffLineNumberWidth is how wide a diff's line number column must be to
// hold maxLine in the mono font on one line: a fixed column too narrow for
// five digits broke "10000" in two.
func DiffLineNumberWidth(c *ui.Context, monoFont string, maxLine int) float32 {
	if maxLine <= 0 {
		return 0
	}
	w, _ := c.MeasureText(0, ui.Span{Text: strconv.Itoa(maxLine), Font: monoFont, Size: DiffLineNumberSize})
	return w + 1
}

// PatchMaxLine is the largest line number of a file's patch rows. Each
// side's numbers only grow down a file, so the last numbered rows hold it.
func PatchMaxLine(f PatchFilePreview) int {
	oldMax, newMax := 0, 0
	for i := len(f.Rows) - 1; i >= 0 && (oldMax == 0 || newMax == 0); i-- {
		r := f.Rows[i]
		if oldMax == 0 && r.OldLine > 0 {
			oldMax = r.OldLine
		}
		if newMax == 0 && r.NewLine > 0 {
			newMax = r.NewLine
		}
	}
	return max(oldMax, newMax)
}
