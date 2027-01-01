package chat

import (
	"cmp"
	"slices"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/live"
)

// paneHold is how the list of messages keeps or changes its place for what is in
// it. The pane that shows the messages sets it, for as long as it does.
type paneHold struct {
	// hold keeps what is on the screen where it is while something beneath a
	// pressed line opens or closes.
	hold func()
	// lift brings a row that stands low near the top, so that what opens
	// beneath it shows.
	lift func(row ui.Element)
	// holds says that the list does so now.
	holds func() bool
}

// holdPlace is called before something in the messages opens or closes: the line
// that was pressed stays where it is, also in a chat that follows its end.
func (pv *PaneView) holdPlace() {
	if pv != nil && pv.Hold.hold != nil {
		pv.Hold.hold()
	}
}

// liftRow is holdPlace for a line with much beneath it.
func (pv *PaneView) liftRow(row ui.Element) {
	if pv != nil && pv.Hold.lift != nil {
		pv.Hold.lift(row)
	}
}

// showsSteps notes that row stands for steps for as long as it is there. Those
// that arrived closed load once the row is on the screen.
func (pv *PaneView) showsSteps(row ui.Element, steps func() []*AgentRenderItem) {
	if pv == nil {
		return
	}
	if pv.stepRows == nil {
		pv.stepRows = map[ui.Element]func() []*AgentRenderItem{}
	}
	pv.stepRows[row] = steps
	ui.OnCleanup(func() { delete(pv.stepRows, row) })
}

// stepList is a list of steps. at picks the step y below its top, and tells where
// that step is from then on, as others come and go.
type stepList struct {
	at func(y float32) func() (y float32, ok bool)
}

// listsSteps notes that list shows steps for as long as it is there.
func listsSteps[T any, K comparable](pv *PaneView, list *ui.ListElement[K, K], items func() []T, key func(T) K) {
	if pv == nil {
		return
	}
	if pv.stepLists == nil {
		pv.stepLists = map[ui.Element]stepList{}
	}
	pv.stepLists[list.Element] = stepList{func(y float32) func() (float32, bool) {
		steps := items()
		i := list.RowAt(y)
		if i == 0 {
			i = 1 // Those that come above the first may become one with it.
		}
		if i < 0 || i >= len(steps) {
			return nil
		}
		k := key(steps[i])
		return func() (float32, bool) {
			i := slices.IndexFunc(items(), func(step T) bool { return key(step) == k })
			return list.RowTop(i), i >= 0
		}
	}}
	ui.OnCleanup(func() { delete(pv.stepLists, list.Element) })
}

// loadStepsUnder notes that earlier steps come in under line.
func (pv *PaneView) loadStepsUnder(line ui.Element) {
	if pv.loadsUnder == nil {
		pv.loadsUnder = map[ui.Element]bool{}
	}
	pv.loadsUnder[line] = true
	ui.OnCleanup(func() { delete(pv.loadsUnder, line) })
}

// stepRead is the first step in view that earlier ones may come in above: the
// list it is in, and where in that it is.
func (pv *PaneView) stepRead(view ui.Rect) (list ui.Element, top func() (float32, bool)) {
	above := false
	for line := range pv.loadsUnder {
		at := line.LayoutBounds()
		above = above || at.W > 0 && at.Y < view.Y+view.H
	}
	if !above {
		return list, nil
	}
	var first ui.Rect
	for el := range pv.stepLists {
		at := el.LayoutBounds()
		if at.W > 0 && at.Y < view.Y+view.H && at.Y+at.H > view.Y && (!list.Valid() || at.Y < first.Y) {
			list, first = el, at
		}
	}
	if list.Valid() {
		top = pv.stepLists[list].at(view.Y - first.Y)
	}
	return list, top
}

// closedStepsIn is the steps whose rows show in view and that load ahead, from
// the top down.
func (pv *PaneView) closedStepsIn(view ui.Rect) []*AgentRenderItem {
	type shown struct {
		y     float32
		steps []*AgentRenderItem
	}
	var rows []shown
	for row, of := range pv.stepRows {
		steps := of()
		if !slices.ContainsFunc(steps, loadsAhead) {
			continue
		}
		if at := row.LayoutBounds(); at.W > 0 && at.Y+at.H >= view.Y && at.Y <= view.Y+view.H {
			rows = append(rows, shown{at.Y, steps})
		}
	}
	slices.SortFunc(rows, func(a, b shown) int { return cmp.Compare(a.y, b.y) })
	var out []*AgentRenderItem
	for _, row := range rows {
		out = append(out, row.steps...)
	}
	return out
}

// textBox is a part of the messages that scrolls on its own, such as a long
// thought.
type textBox struct {
	el     ui.Element
	scroll *ui.ScrollState
	items  func() []*AgentRenderItem
}

// scrolls notes that what el shows of items scrolls on its own, for as long as it
// is there.
func (pv *PaneView) scrolls(el ui.Element, scroll *ui.ScrollState, items func() []*AgentRenderItem) {
	box := &textBox{el, scroll, items}
	pv.boxes = append(pv.boxes, box)
	ui.OnCleanup(func() {
		pv.boxes = slices.DeleteFunc(pv.boxes, func(one *textBox) bool { return one == box })
	})
}

// boxOf is the part that scrolls on its own and has the item, nil if none does.
func (pv *PaneView) boxOf(itemID string) *textBox {
	for _, box := range pv.boxes {
		if holdsItem(box.items(), itemID) {
			return box
		}
	}
	return nil
}

// scrolledUpTo calls load when the person scrolls up through the messages and row
// is in view.
func (pv *PaneView) scrolledUpTo(row ui.Element, load func()) {
	was := float32(-1)
	ui.AfterFrame(func() {
		live.Quiet()
		y := pv.Scroll.Y()
		up := y < was-0.5
		was = y
		if !up || y >= pv.Scroll.MaxY()-1 || pv.Hold.holds != nil && pv.Hold.holds() {
			return
		}
		at, view := row.LayoutBounds(), pv.Messages.LayoutBounds()
		if view.H > 0 && at.Y+at.H >= view.Y && at.Y <= view.Y+view.H {
			load()
		}
	})
}
