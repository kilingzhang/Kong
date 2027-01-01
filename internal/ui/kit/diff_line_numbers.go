package kit

import (
	"strconv"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// DiffLineNumberSize is the font size of a diff's line numbers.
const DiffLineNumberSize float32 = 10.5

// DiffLineNumberWidth is how wide a diff's line number column must be to
// hold maxLine in the mono font on one line: a fixed column too narrow for
// five digits broke "10000" in two.
func DiffLineNumberWidth(monoFont string, maxLine int) float32 {
	if maxLine <= 0 {
		return 0
	}
	return ui.ShapeText(strconv.Itoa(maxLine), s.Of(s.Font(monoFont), s.FontSize(DiffLineNumberSize)), 0).Width + 1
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

// DiffRowText tells a list of a diff's rows, by their number, what each says,
// for a selection that goes beyond the rows on screen (ui.List's RowText).
func DiffRowText(rows []DiffRow) func(i int) []string {
	return func(i int) []string {
		if rows[i].Kind == "hunk" {
			return []string{PatchHunkLabel(rows[i].Raw)}
		}
		return []string{rows[i].Raw}
	}
}

// WidestDiffRow is how wide the longest of rows is where none of them wraps, in
// look, the font and size of their text.
func WidestDiffRow(rows []DiffRow, look s.Attr) float32 {
	columns := func(line string) (n int) {
		for _, c := range line {
			switch {
			case c == '\t':
				n += 8
			case c >= 0x1100: // Chinese and other wide letters
				n += 2
			default:
				n++
			}
		}
		return n
	}
	longest, most := "", 0
	for _, row := range rows {
		// No letter takes more than two columns, nor a tab more than eight.
		if row.Kind == "hunk" || len(row.Raw)*8 <= most {
			continue
		}
		if n := columns(row.Raw); n > most {
			longest, most = row.Raw, n
		}
	}
	return ui.ShapeText(longest, look, 0).Width + 1
}
