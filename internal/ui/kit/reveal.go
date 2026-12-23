package kit

import (
	"time"

	"github.com/egoist/mygo/ui"
)

// Reveal is a place in a column for content that comes and goes, nil while
// there is none. It opens up to the content's height, follows it as it changes,
// and closes behind it, and what stands around it moves along: with
// ApplyCollapseTransition the layout has its final size at once. Build it
// whether or not there is content. It reports whether it is on its way.
func Reveal(c *ui.Context, key any, still bool, content func()) bool {
	still = still || c.Instant()
	slot := ui.Column(c.Key(key)).FillWidth().MinWidth(0).Shrink(0)
	tall := float32(0)
	slot.Children(func() {
		in := ui.Column(c.Key("in")).FillWidth().MinWidth(0).Shrink(0)
		in.Children(func() {
			if content != nil {
				content()
			}
		})
		if content == nil || still {
			return
		}
		if tall = in.LayoutBounds().H; tall == 0 {
			// Not laid out yet: the next frame knows how tall it is.
			c.AnimationFrame()
			return
		}
		in.Draw(func(_ *ui.Painter, r ui.Rect) {
			if off := r.H - tall; off < -.5 || off > .5 {
				// It changed: the next frame goes on to its new height.
				c.Invalidate()
			}
		})
	})
	// What is there as the place first shows does not open up.
	there := ui.Local(slot, "there", func() bool { return content != nil })
	if still {
		// Without motion for now, as while the window is resized: what comes
		// after goes on from here.
		if tall = 0; content != nil {
			tall = slot.LayoutBounds().H
		}
		*there = content != nil && tall == 0
		slot.Jump("tall", tall)
		return false
	}
	if *there {
		if *there = content != nil && tall == 0; !*there {
			slot.Jump("tall", tall)
		}
		return false
	}
	at := max(0, slot.AnimateTo("tall", tall, MotionDisclosureAnimForMode(MotionContextMode(c))))
	slot.Height(at)
	if off := at - tall; off < -.5 || off > .5 || tall == 0 {
		slot.ClipY()
	}
	return at != tall || tall == 0 && content != nil
}

// FadesOut lets el go softly in a Reveal that closes behind it.
func FadesOut(c *ui.Context, el ui.Element, still bool) {
	if still {
		return
	}
	el.Transition(ui.ElementTransition{Duration: -1, ExitDuration: 120 * time.Millisecond, Exit: &ui.Motion{Opacity: 0}})
}
