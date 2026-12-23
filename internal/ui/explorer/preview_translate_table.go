package explorer

import (
	"slices"
	"strings"
	"unicode"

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

// docRowPlace is where a row of a table is about, from the table's top.
type docRowPlace struct{ y, h float32 }

// docTableRows are the places of a table's rows, found for its texts as of
// version and drawn h high.
type docTableRows struct {
	version int
	only    bool
	h       float32
	places  []docRowPlace
}

// tableRows is about where the rows of l are. Only the table as a whole says
// where it is, but its height tells how many letters fit on a line of a cell,
// and that how high each row is.
func (tr *docTranslation) tableRows(l *docLeaf, h float32) []docRowPlace {
	if at := &l.rows; at.version != tr.version || at.only != tr.look.only || at.h != h || at.places == nil {
		letters := make([][]docCellLetters, len(l.table.rows))
		for r, row := range l.table.rows {
			letters[r] = make([]docCellLetters, len(row))
			for k, cell := range row {
				letters[r][k] = tr.cellLetters(cell)
			}
		}
		th := tr.look.views[docAlone][l.tone].Theme
		line, padding := th.FontSize*th.LineHeight, 2*th.FontSize*th.TableCellPadding[1]+1
		*at = docTableRows{version: tr.version, only: tr.look.only, h: h, places: make([]docRowPlace, len(letters))}
		place := func(fit int) (total float32) {
			for r, row := range letters {
				lines := 1
				for _, cell := range row {
					lines = max(lines, cell.lines(fit))
				}
				at.places[r] = docRowPlace{total, float32(lines)*line + padding}
				total += at.places[r].h
			}
			return total
		}
		least, most := 4, 512
		for least < most {
			if fit := (least + most) / 2; place(fit) > h {
				least = fit + 1
			} else {
				most = fit
			}
		}
		scale := h / place(least)
		for r := range at.places {
			at.places[r].y *= scale
			at.places[r].h *= scale
		}
	}
	return l.rows.places
}

// docCellLetters is how long the text of a cell is, and the translation under
// it.
type docCellLetters struct{ text, under int }

func (l docCellLetters) lines(fit int) int {
	return max(1, (l.text+fit-1)/fit) + (l.under+fit-1)/fit
}

func (tr *docTranslation) cellLetters(cell docCell) docCellLetters {
	// A Chinese character is as wide as two letters.
	count := func(text string) (n int) {
		for _, r := range text {
			if n++; unicode.Is(unicode.Han, r) {
				n++
			}
		}
		return n
	}
	translated := ""
	if cell.wants {
		translated = tr.translated(cell.text)
	}
	switch {
	case translated == "":
		return docCellLetters{text: count(cell.text)}
	case tr.look.only:
		return docCellLetters{text: count(translated)}
	}
	// It is set in smaller type.
	return docCellLetters{text: count(cell.text), under: count(translated) * 5 / 6}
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
