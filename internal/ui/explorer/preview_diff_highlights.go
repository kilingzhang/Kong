package explorer

import (
	"sort"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"kong/internal/ui/kit"
)

const (
	diffHighlightCacheRows  = 256
	diffHighlightMaxSpans   = 96
	diffLexCheckpointStride = 64
)

type diffHighlightColors struct {
	dark                      bool
	text, secondary, add, del ui.Color
}

type diffLexState struct{ old, new uint64 }

// A hunk has two independent source streams. A context row advances both;
// an insertion or deletion can only change the state of its own side.
type diffLexHunk struct {
	first, next int
	state       diffLexState
	checkpoints []diffLexState
}

func (h *diffLexHunk) advance(row int, state diffLexState) {
	if row != h.next {
		return
	}
	h.next++
	h.state = state
	if (h.next-h.first)%diffLexCheckpointStride == 0 {
		h.checkpoints = append(h.checkpoints, state)
	}
}

type diffHighlightEntry struct {
	row   int
	spans []ui.Span
}

type diffHighlights struct {
	lang       *editor.Language
	theme      *editor.Theme
	colors     diffHighlightColors
	hunks      []diffLexHunk
	entries    []diffHighlightEntry
	scratch    []editor.Token
	wrapSpans  [][2]ui.Span
	wrapStyles map[int][]ui.Span
}

func (h *diffHighlights) prepare(path string, rows []kit.DiffRow, t *ui.Theme, p kit.Palette, tones kit.PreviewTones) {
	if h.hunks == nil {
		h.lang = editor.LanguageFor(kit.RemotePathBase(path))
		h.hunks = append(h.hunks, diffLexHunk{})
		for i, row := range rows {
			if row.Kind == "hunk" {
				h.hunks = append(h.hunks, diffLexHunk{first: i + 1, next: i + 1})
			}
		}
	}
	colors := diffHighlightColors{t.Dark, p.Text, tones.Secondary, p.Success, p.Danger}
	if h.theme == nil || h.colors != colors {
		h.colors = colors
		h.theme = kit.AppEditorTheme(t, p)
		clear(h.entries)
	}
}

func isDiffCode(row kit.DiffRow) bool {
	return len(row.Raw) > 0 && (row.Kind == "add" || row.Kind == "del" || row.Raw[0] == ' ')
}

func (h *diffHighlights) stateOnly(row kit.DiffRow, state uint64) uint64 {
	if h.lang == nil || h.lang.Tokenizer == nil {
		return state
	}
	tokens, next := h.lang.Tokenizer.Tokenize(row.Raw[1:], state, h.scratch[:0])
	if cap(tokens) <= diffHighlightMaxSpans*2 {
		h.scratch = tokens
	}
	return next
}

func (h *diffHighlights) stateBefore(rows []kit.DiffRow, row int) (*diffLexHunk, diffLexState) {
	idx := sort.Search(len(h.hunks), func(i int) bool { return h.hunks[i].first > row }) - 1
	hunk := &h.hunks[idx]
	start, state := hunk.next, hunk.state
	if start > row {
		block := (row - hunk.first) / diffLexCheckpointStride
		start, state = hunk.first+block*diffLexCheckpointStride, diffLexState{}
		if block > 0 {
			state = hunk.checkpoints[block-1]
		}
	}
	for i := start; i < row; i++ {
		r := rows[i]
		if isDiffCode(r) {
			if r.Kind == "ctx" && state.old == state.new {
				state.new = h.stateOnly(r, state.new)
				state.old = state.new
			} else {
				if r.Kind != "add" {
					state.old = h.stateOnly(r, state.old)
				}
				if r.Kind != "del" {
					state.new = h.stateOnly(r, state.new)
				}
			}
		}
		hunk.advance(i, state)
	}
	return hunk, state
}

func (h *diffHighlights) spans(rows []kit.DiffRow, row int) []ui.Span {
	if !isDiffCode(rows[row]) {
		return nil
	}
	if h.entries == nil {
		h.entries = make([]diffHighlightEntry, min(len(rows), diffHighlightCacheRows))
	}
	entry := &h.entries[row%len(h.entries)]
	if entry.row == row && entry.spans != nil {
		return entry.spans
	}
	spans := h.decorate(rows, row)
	if cap(spans) <= diffHighlightMaxSpans {
		*entry = diffHighlightEntry{row: row, spans: spans}
	}
	return spans
}

func (h *diffHighlights) decorate(rows []kit.DiffRow, row int) []ui.Span {
	r := rows[row]
	hunk, state := h.stateBefore(rows, row)
	var prefix ui.Color
	base, prev := h.colors.secondary, state.new
	switch r.Kind {
	case "add":
		prefix, base = h.colors.add, h.colors.text
	case "del":
		prefix, base, prev = h.colors.del, h.colors.text.Mix(h.colors.del, 0.2), state.old
	}
	code, next := kit.TokenizeLine(h.lang, h.theme, prev, r.Raw[1:], base)
	if row == hunk.next {
		if r.Kind == "ctx" {
			if state.old == state.new {
				state.old = next
			} else {
				state.old = h.stateOnly(r, state.old)
			}
		}
		if r.Kind == "del" {
			state.old = next
		} else {
			state.new = next
		}
		hunk.advance(row, state)
	}

	if len(r.Raw) == 1 {
		code = nil
	}
	spans := make([]ui.Span, 1+len(code))
	spans[0] = ui.Span{Text: r.Raw[:1], Color: prefix, Weight: kit.WeightStrong}
	copy(spans[1:], code)
	return spans
}

// Keep the same text and bold prefix in the wrapped layout outside the viewport.
// The built-in code lexers only change glyph colors, except Markdown where the
// heading and emphasis spans must be laid out with their weight or italic face.
func (h *diffHighlights) wrappedSpans(rows []kit.DiffRow, row int, visible bool) []ui.Span {
	r := rows[row]
	if !isDiffCode(r) {
		return nil
	}
	if visible {
		return h.spans(rows, row)
	}
	if h.wrapSpans == nil {
		h.wrapSpans = make([][2]ui.Span, len(rows))
	}
	layout := &h.wrapSpans[row]
	if layout[0].Text == "" {
		layout[0] = ui.Span{Text: r.Raw[:1], Weight: kit.WeightStrong}
		layout[1] = ui.Span{Text: r.Raw[1:]}
		if h.lang != nil && h.lang.Name == "Markdown" {
			h.keepWrapStyles(rows, row)
		}
	}
	if styled := h.wrapStyles[row]; styled != nil {
		return styled
	}
	if len(r.Raw) == 1 {
		return layout[:1]
	}
	return layout[:]
}

func (h *diffHighlights) keepWrapStyles(rows []kit.DiffRow, row int) {
	spans := h.decorate(rows, row)
	for _, span := range spans[1:] {
		if span.Weight == 0 && !span.Italic {
			continue
		}
		if h.wrapStyles == nil {
			h.wrapStyles = make(map[int][]ui.Span)
		}
		for i := range spans {
			spans[i].Color = ui.Color{}
		}
		h.wrapStyles[row] = spans
		return
	}
}
