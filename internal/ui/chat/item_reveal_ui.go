package chat

import (
	"slices"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	citpkg "kong/internal/citation"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// revealPatience is how long a jump waits for the place it leads to, which may
// have to be loaded or unfolded first.
const revealPatience = 3 * time.Second

// paneReveal is a place in the chat that the pane is led to: a step, from a
// notice by the message box, or a passage of what the agent said, from a quote.
// Once there it is marked for a moment.
type paneReveal struct {
	// Item is the step or the message, by its key or ID.
	Item string
	// Cit is the passage, nil for the whole of the item, and Alt the same one in
	// the message's other language.
	Cit, Alt *citpkg.Citation
	// Pending says that the pane is on its way.
	Pending bool
	// at is when the pane came to it.
	at time.Time
}

// waitsFor reports whether the way leads to one of items. Whoever hides them
// unfolds: what is not there can not be come to. A place that was come to and
// is still marked may be folded away again.
func (rv *paneReveal) waitsFor(items []*AgentRenderItem) bool {
	return rv.Pending && rv.Item != "" && holdsItem(items, rv.Item)
}

// holdsItem reports whether the item named, by its ID or key, is one of items.
func holdsItem(items []*AgentRenderItem, name string) bool {
	return slices.ContainsFunc(items, func(it *AgentRenderItem) bool {
		return it != nil && (it.ID == name || agentchat.ItemKey(it) == name)
	})
}

// agentRevealTimelineItem leads to a step, and opens it.
func (a *Controller) agentRevealTimelineItem(pv *PaneView, sv *SessionView, item *AgentRenderItem) {
	if pv == nil || sv == nil || item == nil {
		return
	}
	sv.setToolExpanded(item, true)
	pv.Reveal = paneReveal{Item: agentchat.ItemKey(item), Pending: true}
	kit.PlayTouchHapticLight()
}

// marked has el stand for a step, and marks it for a moment once a jump led there.
func (cp chatPane) marked(item *AgentRenderItem, el ui.Element) {
	pv := cp.Pv
	if pv == nil {
		return
	}
	pv.stands(item, el)
	still, accent := kit.MotionContextDisabled(), cp.P.Accent
	at := live.Memo(func() time.Time {
		if rv := &pv.Reveal; rv.Cit == nil && !rv.Pending && rv.Item != "" && (rv.Item == item.ID || rv.Item == agentchat.ItemKey(item)) {
			return rv.at
		}
		return time.Time{}
	})
	ui.Watch(at, func(_, _ time.Time) { el.Repaint() })
	el.Draw(func(pt *ui.Painter, r ui.Rect) {
		if at().IsZero() || r.H <= 0 {
			return
		}
		if alpha, done := highlightFrame(pt, pt.Now().Sub(at()), still); !done {
			pt.Fill(ui.Rect{X: r.X - 6, Y: r.Y - 2, W: r.W + 12, H: r.H + 4}, accent.Alpha(alpha), 8)
		}
	})
}

// place is where the item named stands, if it is there.
func (pv *PaneView) place(name string) (ui.Element, bool) {
	for _, el := range pv.Places[name] {
		if el.Valid() && el.LayoutBounds().H > 0 {
			return el, true
		}
	}
	return ui.Element{}, false
}

// passageBelowTop is how far below the top of the view a passage stands that a
// quote led to.
const passageBelowTop = float32(120)

// unfoldsFor is how long the list keeps its height once nothing in it unfolds.
const unfoldsFor = 80 * time.Millisecond

// reveals leads the list to what the pane is to show: to its row, which then
// gets made, and from there, in steps the eye can follow, to the place itself.
func (m *messageList) reveals() {
	pv, c, still := m.Pv, ui.Current(), kit.MotionContextDisabled()
	var to paneReveal
	var began time.Time
	var asked, glides bool
	tries := 0
	var end float32 // how far down the list goes, and since when it does
	var ends time.Time
	done := func() bool {
		pv.Reveal.Pending, pv.Reveal.at = false, c.Now()
		live.Changed()
		return false
	}
	way := ui.OnFrame(func(f ui.Frame) bool {
		rv := &pv.Reveal
		switch {
		case !rv.Pending:
			return false
		case rv.Item != to.Item || rv.Cit != to.Cit:
			to, began, asked, glides, tries = *rv, f.Now, false, false, 0
		case f.Now.Sub(began) > revealPatience:
			pv.Reveal = paneReveal{}
			live.Changed()
			return false
		}
		m.keepsUntil = f.Now.Add(keepsFor)
		if glides && ui.Untrack(pv.Scroll.Scrolling) {
			return true
		}
		glides = false
		el, ok := pv.place(rv.Item)
		if !ok {
			if i := slices.IndexFunc(m.rows.List, func(r chatRow) bool { return r.shows(rv.Item) }); i >= 0 && !asked {
				asked = true
				m.list.ScrollTo(i, s.Start)
			}
			return true
		}
		at, below := el.LayoutBounds(), m.shownBelowTop()
		if rv.Cit != nil {
			if words := around(rectsOf(quoteTextOf(el).find(rv.Cit, rv.Alt))); words.H > 0 {
				at, below = words, passageBelowTop
			}
		}
		if box := pv.boxOf(rv.Item); box != nil && box.el.Valid() && tries == 0 {
			view := box.el.LayoutBounds()
			y := ui.Untrack(box.scroll.Y)
			in := y
			if at.Y < view.Y || at.Y+at.H > view.Y+view.H {
				in = max(0, min(ui.Untrack(box.scroll.MaxY), y+at.Y-view.Y-24))
			}
			tries++
			// Also where it stands already: a box that just opened is about to go
			// to its end.
			box.scroll.ScrollTo(0, in)
			if in != y {
				return true // it stands there in the next frame
			}
		}
		y, most := ui.Untrack(pv.Scroll.Y), ui.Untrack(pv.Scroll.MaxY)
		if most != end {
			end, ends = most, f.Now
		}
		goal := y + at.Y - m.list.LayoutBounds().Y - below
		if goal > most && f.Now.Sub(ends) < unfoldsFor {
			return true // what holds it still unfolds: soon there is more to scroll
		}
		goal = max(0, min(most, goal))
		if d := goal - y; d > -1 && d < 1 || tries > 4 {
			return done()
		}
		tries++
		glides = true
		if still {
			pv.Scroll.ScrollTo(0, goal)
		} else {
			pv.Scroll.ScrollTo(0, goal, kit.MotionScrollGlideAnimForMode(kit.MotionContextMode()))
		}
		return true
	})
	live.Sync(func() {
		if pv.Reveal.Pending {
			way.Start()
		}
	})
}
