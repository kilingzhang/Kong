package chat

import (
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	citpkg "kong/internal/citation"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// quoteText is the text of a part of a chat as a quote counts in it: its
// paragraphs, a line each.
type quoteText struct {
	parts []ui.SelectedText
	text  string
}

func quoteTextOf(el ui.Element) quoteText {
	q := quoteText{parts: el.SelectableTexts()}
	lines := make([]string, len(q.parts))
	for i, part := range q.parts {
		lines[i] = part.Text
	}
	q.text = strings.Join(lines, "\n")
	return q
}

// stands reports whether what was read is still on screen.
func (q quoteText) stands() bool {
	return len(q.parts) > 0 && !slices.ContainsFunc(q.parts, func(part ui.SelectedText) bool { return !part.Element.Valid() })
}

// rangeOf is where in the text a selection is. It has to be within it.
func (q quoteText) rangeOf(selected []ui.SelectedText) (start, end int, ok bool) {
	if len(selected) == 0 {
		return 0, 0, false
	}
	first, last := selected[0], selected[len(selected)-1]
	start, end = -1, -1
	at := 0
	for _, part := range q.parts {
		if part.Element == first.Element {
			start = at + first.Start
		}
		if part.Element == last.Element {
			end = at + last.End
		}
		at += citpkg.RuneLen(part.Text) + 1
	}
	return start, end, start >= 0 && end > start
}

// cut is the part of each paragraph between two places of the text.
func (q quoteText) cut(start, end int) []ui.SelectedText {
	var out []ui.SelectedText
	at := 0
	for _, part := range q.parts {
		n := citpkg.RuneLen(part.Text)
		part.Start, part.End = max(0, start-at), min(n, end-at)
		if part.Start < part.End {
			out = append(out, part)
		}
		at += n + 1
	}
	return out
}

// find is where the text has a passage.
func (q quoteText) find(cits ...*citpkg.Citation) []ui.SelectedText {
	for _, cit := range cits {
		if cit == nil {
			continue
		}
		for _, one := range citpkg.RevealCandidates(*cit) {
			if start, end, ok := citpkg.FindRange(q.text, one); ok {
				return q.cut(start, end)
			}
		}
	}
	return nil
}

// rectsOf is where parts of texts are in the window.
func rectsOf(parts []ui.SelectedText) []ui.Rect {
	var out []ui.Rect
	for _, part := range parts {
		out = append(out, part.Rects()...)
	}
	return out
}

func shownRectsOf(parts []ui.SelectedText) []ui.Rect {
	var out []ui.Rect
	for _, part := range parts {
		out = append(out, part.ShownRects()...)
	}
	return out
}

// around is the box that holds rects.
func around(rects []ui.Rect) ui.Rect {
	if len(rects) == 0 {
		return ui.Rect{}
	}
	left, top, right, bottom := rects[0].X, rects[0].Y, rects[0].X+rects[0].W, rects[0].Y+rects[0].H
	for _, r := range rects[1:] {
		left, top, right, bottom = min(left, r.X), min(top, r.Y), max(right, r.X+r.W), max(bottom, r.Y+r.H)
	}
	return ui.Rect{X: left, Y: top, W: right - left, H: bottom - top}
}

// stands notes that el shows item, for as long as el is there: a quote or a
// banner leads to it, and a text of it can be quoted.
func (pv *PaneView) stands(item *AgentRenderItem, el ui.Element) {
	if pv == nil || item == nil {
		return
	}
	if pv.Places == nil {
		pv.Places = map[string][]ui.Element{}
	}
	keys := []string{agentchat.ItemKey(item)}
	if item.ID != "" && item.ID != keys[0] {
		keys = append(keys, item.ID)
	}
	for _, key := range keys {
		pv.Places[key] = append(pv.Places[key], el)
	}
	ui.OnCleanup(func() {
		for _, key := range keys {
			pv.Places[key] = slices.DeleteFunc(pv.Places[key], func(one ui.Element) bool { return one == el })
			if len(pv.Places[key]) == 0 {
				delete(pv.Places, key)
			}
		}
	})
}

// passage is the one to mark in the text of an item.
type passage struct {
	cit, alt *citpkg.Citation
	// at is when the pane came to it, zero for a passage that a comment is being
	// written on: that one stays marked.
	at time.Time
	// own says that the passage was just selected here, so that its place
	// tells it from others with the same words.
	own bool
}

func (pv *PaneView) passageIn(itemID string) passage {
	if note := pv.Citations.CitationComment; note != nil && note.Citation.MessageID == itemID &&
		(note.Citation.ThreadID == "" || note.Citation.ThreadID == pv.Shown) {
		return passage{cit: &note.Citation, own: note.removeOnCancel}
	}
	if rv := &pv.Reveal; rv.Cit != nil && !rv.Pending && rv.Cit.MessageID == itemID {
		return passage{cit: rv.Cit, alt: rv.Alt, at: rv.at}
	}
	return passage{}
}

// quotable lets what el says be quoted as words of item, and marks the passage
// that a quote of them leads to.
func (cp chatPane) quotable(item *AgentRenderItem, el ui.Element) {
	pv := cp.Pv
	if pv == nil || item.ID == "" {
		return
	}
	pv.stands(item, el)
	if pv.quotable == nil {
		pv.quotable = map[ui.Element]string{}
	}
	pv.quotable[el] = item.ID
	ui.OnCleanup(func() { delete(pv.quotable, el) })

	still, accent := kit.MotionContextDisabled(), cp.P.Accent
	marked := live.Memo(func() passage { return pv.passageIn(item.ID) })
	ui.WatchFunc(marked, func(_, _ passage) { el.Repaint() }, func(a, b passage) bool { return a == b })
	var words quoteText
	var found []ui.SelectedText
	var of passage
	el.Draw(func(pt *ui.Painter, _ ui.Rect) {
		now := marked()
		if now.cit == nil {
			of, found = passage{}, nil
			return
		}
		alpha := float32(highlightAlpha)
		if !now.at.IsZero() {
			var done bool
			if alpha, done = highlightFrame(pt, pt.Now().Sub(now.at), still); done {
				return
			}
		}
		if now != of || !words.stands() {
			of, words = now, quoteTextOf(el)
			found = words.find(now.cit, now.alt)
			if now.own {
				if runes := []rune(words.text); now.cit.End <= len(runes) && now.cit.Start < now.cit.End &&
					string(runes[now.cit.Start:now.cit.End]) == now.cit.Text {
					found = words.cut(now.cit.Start, now.cit.End)
				}
			}
		}
		for _, r := range rectsOf(found) {
			pt.Fill(ui.Rect{X: r.X, Y: r.Y + 1, W: r.W, H: max(0, r.H-2)}, accent.Alpha(alpha), 3)
		}
	})
}

const (
	highlightAlpha = 0.22
	highlightPulse = 975 * time.Millisecond
	highlightHold  = 2550 * time.Millisecond
	// highlightTime is how long the place a jump led to stays marked.
	highlightTime = 3 * time.Second
)

// highlightFrame is how strongly to mark a place that was come to a while ago,
// and has the next frame of it painted. Done is true once the mark is gone.
func highlightFrame(pt *ui.Painter, elapsed time.Duration, still bool) (alpha float32, done bool) {
	switch {
	case elapsed >= highlightTime:
		return 0, true
	case still:
		pt.RepaintAfter(highlightTime - elapsed)
		return highlightAlpha, false
	case elapsed < highlightPulse:
		const half = 325 * time.Millisecond
		phase := elapsed % (2 * half)
		if phase > half {
			phase = 2*half - phase
		}
		f := float32(phase) / float32(half)
		pt.AnimationFrame()
		return highlightAlpha * (0.3 + 0.7*f*f*(3-2*f)), false
	case elapsed < highlightHold:
		pt.RepaintAfter(highlightHold - elapsed)
		return highlightAlpha, false
	}
	pt.AnimationFrame()
	return highlightAlpha * float32(highlightTime-elapsed) / float32(highlightTime-highlightHold), false
}
