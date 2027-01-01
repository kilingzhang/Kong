package explorer

import (
	"cmp"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"kong/internal/ui/live"
)

// reading is where the reader is in a document that can be translated, and which
// of its texts are made.
type reading struct {
	*preview
	tr   *docTranslation
	list *ui.ListElement[mdRowKey, mdRowKey]
	opts *markdown.Options
	look docLook
	// row is the one that leaves are being made in.
	row    ui.ListRow
	leaves []*docLeaf

	// place is the leaf that the reader is at, found while its row stood at
	// placeTop.
	place    *docLeaf
	placeTop float32
	// restY is where the reader was at restAt, and up whether they came there
	// from below.
	restY  float32
	restAt time.Time
	up     bool
	// asksLater takes back the look at what to ask for once the reader stays.
	asksLater func()
}

// starts has the views that opts are for show a translation, and asks for it as
// the reader comes to the text.
func (rd *reading) starts(d *preview, opts *markdown.Options) {
	rd.preview, rd.tr, rd.opts = d, &d.fp.translation, opts
	rd.look = docLook{pen: d.pen, tones: d.tones, base: opts}
	opts.Around = rd.leaf
	live.Show(rd.tr.active, func() {
		ui.AfterFrame(rd.asks)
		ui.OnCleanup(rd.stopAsking)
	})
}

func (rd *reading) keep(l *docLeaf) {
	rd.leaves = append(rd.leaves, l)
	ui.OnCleanup(func() {
		l.gone = true
		rd.leaves = slices.DeleteFunc(rd.leaves, func(other *docLeaf) bool { return other == l })
	})
}

func (l *docLeaf) rowTop() float32 { return l.row.Element().LayoutBounds().Y }

// rowAt is where l's row stands in the view.
func (rd *reading) rowAt(l *docLeaf) float32 { return l.rowTop() - rd.list.LayoutBounds().Y }

// holds tells the list which point stays where it is as translations come and
// go above it: the top of the leaf that the reader is at.
func (rd *reading) holds() (row int, y float32, ok bool) {
	if rd.place == nil || rd.place.gone || rd.rowAt(rd.place) != rd.placeTop {
		// They scrolled since.
		rd.place = nil
		top, at := rd.list.LayoutBounds().Y, float32(0)
		for _, l := range rd.leaves {
			if b := l.el.LayoutBounds(); b.H > 0 && b.Y+b.H > top && (rd.place == nil || b.Y < at) {
				rd.place, at = l, b.Y
			}
		}
		if rd.place == nil {
			return 0, 0, false
		}
		rd.placeTop = rd.rowAt(rd.place)
	}
	l := rd.place
	return l.row.Index(), l.el.LayoutBounds().Y - l.rowTop(), true
}

func (rd *reading) stopAsking() {
	if rd.asksLater != nil {
		rd.asksLater()
		rd.asksLater = nil
	}
}

// asks asks for what is on screen without a translation, once a frame showed it,
// and for the headings in view of the outline.
func (rd *reading) asks() {
	live.Quiet()
	tr := rd.tr
	if tr.errText != "" || tr.asking >= docRequestsAtOnce {
		return
	}
	view := rd.list.LayoutBounds()
	var wants []docWant
	if rd.stays(view.H) {
		wants = rd.wanted(view)
	}
	if tr.headings != nil && rd.ex.translationOnly(rd.fp.serverID) {
		for _, item := range tr.headings() {
			known := tr.pieces[item.piece] != nil || slices.ContainsFunc(wants, func(w docWant) bool { return w.text == item.piece })
			if !known && tr.target.Wants(item.piece) {
				wants = append(wants, docWant{text: item.piece, order: len(wants)})
			}
		}
		nearestFirst(wants)
	}
	before := tr.asking
	rd.ex.requestDocTranslation(tr, wants, view.H)
	if tr.asking != before {
		live.Changed()
	}
}

func nearestFirst(wants []docWant) {
	slices.SortStableFunc(wants, func(a, b docWant) int { return cmp.Compare(a.distance, b.distance) })
}

// stays reports whether the reader stays about where they are, or moves slowly
// enough to read, rather than passes by.
func (rd *reading) stays(viewH float32) bool {
	c, y := ui.Current(), rd.fp.mdView.mdScroll.Y()
	if moved := y - rd.restY; moved > viewH*docPassScreens || moved < -viewH*docPassScreens {
		rd.up, rd.restY, rd.restAt = moved < 0, y, c.Now()
	}
	left := docPassTime - c.Now().Sub(rd.restAt)
	if left <= 0 {
		return true
	}
	rd.stopAsking()
	rd.asksLater = c.After(left, func() {
		rd.asksLater = nil
		rd.asks()
	})
	return false
}

// wanted returns the pieces without a translation that the reader sees or comes
// to next, nearest first.
func (rd *reading) wanted(view ui.Rect) []docWant {
	type placed struct {
		*docLeaf
		y, h float32 // from the top of the view
	}
	var leaves []placed
	for _, l := range rd.leaves {
		if b := l.el.LayoutBounds(); b.H > 0 {
			leaves = append(leaves, placed{l, b.Y - view.Y, b.H})
		}
	}
	slices.SortStableFunc(leaves, func(a, b placed) int { return cmp.Compare(a.y, b.y) })

	var wants []docWant
	up := rd.up && rd.fp.mdView.mdScroll.Y() > 0
	seen := map[string]bool{}
	want := func(piece string, y, h float32) {
		var distance float32
		switch {
		case y > view.H && !up:
			distance = y - view.H
		case y+h < 0 && up:
			distance = -(y + h)
		case y > view.H || y+h < 0:
			return
		}
		if distance <= view.H*docScreensAhead && rd.tr.pieces[piece] == nil && !seen[piece] {
			seen[piece] = true
			wants = append(wants, docWant{text: piece, order: len(wants), distance: distance})
		}
	}
	for _, l := range leaves {
		if l.table == nil {
			want(l.text, l.y, l.h)
			continue
		}
		if l.view == nil {
			continue
		}
		for r, at := range l.view.TableRows(1) {
			for _, cell := range l.table.rows[r] {
				if cell.wants {
					want(cell.text, at.Y-view.Y, at.H)
				}
			}
		}
	}
	nearestFirst(wants)
	return wants
}
