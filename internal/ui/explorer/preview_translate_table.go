package explorer

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/ui/markdown/parser"

	"kong/internal/translate"
)

// docTable is a table whose cells are translated in place, so that both
// languages share its columns.
type docTable struct {
	align []parser.Align
	rows  [][]docCell
}

type docCell struct {
	text  string
	wants bool
}

func newDocTable(d *parser.Document, i int, target translate.DocumentTarget) *docTable {
	t := &docTable{align: d.Block(i).Align}
	for r := range d.Children(i) {
		var row []docCell
		for cell := range d.Children(r) {
			text := docPieceText(d, cell)
			row = append(row, docCell{text: text, wants: docHasProse(d.Inlines(cell)) && target.Wants(text)})
		}
		t.rows = append(t.rows, row)
	}
	return t
}

func (t *docTable) wants() bool {
	return slices.ContainsFunc(t.rows, func(row []docCell) bool {
		return slices.ContainsFunc(row, func(cell docCell) bool { return cell.wants })
	})
}

// markdown is the table's source, each cell that wants a translation as show
// has it; show nil is the original.
func (t *docTable) markdown(show func(text string) string) string {
	var b strings.Builder
	for r, row := range t.rows {
		for k := range t.align {
			text := ""
			if k < len(row) {
				if text = row[k].text; row[k].wants && show != nil {
					text = show(text)
				}
			}
			b.WriteString("| " + text + " ")
		}
		b.WriteString("|\n")
		if r > 0 {
			continue
		}
		for _, align := range t.align {
			switch align {
			case parser.AlignLeft:
				b.WriteString("| :-- ")
			case parser.AlignCenter:
				b.WriteString("| :-: ")
			case parser.AlignRight:
				b.WriteString("| --: ")
			default:
				b.WriteString("| --- ")
			}
		}
		b.WriteString("|\n")
	}
	return b.String()
}

// docCellText escapes what would end a cell.
func docCellText(text string) string {
	var b strings.Builder
	escaped := false
	for _, r := range text {
		if r == '|' && !escaped {
			b.WriteByte('\\')
		}
		escaped = r == '\\' && !escaped
		b.WriteRune(r)
	}
	return b.String()
}
