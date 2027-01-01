package workspace

import (
	"math"
	"slices"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

// On a phone a screen leads to others: a task to its run, a run to its task or
// to the chat of a node. Going back leads to the screen the user came from,
// and from the first one to the list. The screens slide as from the list.

// PhoneScreen names what a phone shows over its list: a side, and the task,
// run, or chat that shows there.
type PhoneScreen struct{ Side, Name string }

// PhoneStep is a screen that led to another one.
type PhoneStep struct {
	From, To PhoneScreen
	// Back shows From again. It reports whether that was still there.
	Back func() bool
}

// phoneSlide is a change from one screen to another while it moves: other is
// the one that does not show at its end, and lies below while pushing.
type phoneSlide struct {
	other   PhoneScreen
	pushing bool
	fresh   bool
}

// LedTo hears that a screen led to another one. A screen the user came through
// before is gone back to.
func (w *Controller) LedTo(from, to PhoneScreen, back func() bool) {
	way := w.PhoneShell.Way
	if n := len(way); n > 0 && way[n-1].To != from {
		way = nil // the user left the way in between
	}
	if i := slices.IndexFunc(way, func(s PhoneStep) bool { return s.From == to }); i >= 0 {
		w.PhoneShell.Way, w.PhoneShell.slide = way[:i], phoneSlide{other: from, fresh: true}
		return
	}
	w.PhoneShell.Way = append(way, PhoneStep{From: from, To: to, Back: back})
	w.PhoneShell.slide = phoneSlide{other: from, pushing: true, fresh: true}
}

// phoneUnder is the screen that going back leads to, if that is not the list.
func (w *Controller) phoneUnder() (PhoneStep, bool) {
	n := len(w.PhoneShell.Way)
	if n == 0 || w.PhoneShell.Way[n-1].To != w.host.PhoneScreen() {
		return PhoneStep{}, false
	}
	return w.PhoneShell.Way[n-1], true
}

// PopPhoneScreen goes back from what a phone shows: to the screen that led
// there, else to the list.
func (w *Controller) PopPhoneScreen(c *ui.Context) {
	if step, ok := w.phoneUnder(); ok {
		if c != nil {
			w.BlurFocusedInputs(c)
		}
		way := w.PhoneShell.Way[:len(w.PhoneShell.Way)-1]
		if step.Back() {
			w.PhoneShell.Way = way
			w.PhoneShell.slide = phoneSlide{other: step.To, fresh: !w.NavA.PhoneRootSkipAnim}
			w.NavA.PhoneRootSkipAnim = false
			w.NavB.PhoneRootPopOffset = ui.Point{}
			w.host.InvalidateAllWindows()
			return
		}
	}
	w.ReturnToPhoneSessionList(c)
}

// drawsPhoneScreen reports whether a screen that is not in front can be drawn:
// its side still shows it, and is not the side in front.
func (w *Controller) drawsPhoneScreen(s PhoneScreen) bool {
	return s.Side != "" && s.Side != w.EnsureLayout().Side() && w.host.KeepsPhoneScreen(s)
}

// renderPhoneScreen draws a screen that is not in front as a page of its own:
// its bar and what its side shows. Where that cannot be drawn it is an empty
// page.
func (w *Controller) renderPhoneScreen(c *ui.Context, tr phoneRootThreadHostArgs, s PhoneScreen) ui.Element {
	page := ui.Column(c.Key("phone-step-host")).Absolute().
		Top(-tr.bleedTop).Right(-tr.bleedRight).Bottom(-tr.bleedBottom).Left(-tr.bleedLeft).
		Background(tr.threadBg).Clip().IgnoreInput(true)
	if !w.drawsPhoneScreen(s) {
		return page
	}
	page.Children(func() {
		ui.Column(c.Key("body")).Grow(1).FillWidth().MinHeight(0).MinWidth(0).Cache().Background(tr.threadBg).
			Padding(0, tr.vp.SafeRight, tr.botPad, tr.vp.SafeLeft).Children(func() {
			nav, _ := w.phoneNavRow(c, tr.bar, tr.t, tr.p, tr.h, false)
			nav.Children(func() {
				w.phoneNavHairline(c, tr.p)
				w.renderPhoneThreadNavBackButton(c, tr.p, w.host.Tx(c), true)
				w.renderPhoneSideTitle(c, tr.t, tr.p, s.Side)
			})
			width, height := tr.windowW-tr.vp.SafeLeft-tr.vp.SafeRight, tr.vp.UsableH-(tr.navTotalH-tr.bleedTop)
			ui.Column(c.Key("pane")).Grow(1).FillWidth().MinHeight(0).Children(func() {
				switch s.Side {
				case kit.WindowKindTasks:
					w.host.RenderTasksPane(c, tr.t, tr.p, TasksPaneArgs{Width: width, Height: height, Back: tr.threadBg})
				case kit.WindowKindWorkflows:
					w.host.RenderWorkflowsPane(c, tr.t, tr.p, WorkflowsPaneArgs{Width: width, Height: height, Back: tr.threadBg})
				}
			})
		})
	})
	return page
}

// renderPhoneBelow draws the page that going back leads to.
func (w *Controller) renderPhoneBelow(c *ui.Context, tr phoneRootThreadHostArgs) ui.Element {
	if step, ok := w.phoneUnder(); ok {
		return w.renderPhoneScreen(c, tr, step.From)
	}
	return w.renderPhoneSessionListPage(c, tr.t, tr.p, tr.m, tr.h)
}

// renderPhoneSlide draws the change from one screen to another. It reports
// whether there is one.
func (w *Controller) renderPhoneSlide(c *ui.Context, shell ui.Element, tr phoneRootThreadHostArgs) bool {
	sl := &w.PhoneShell.slide
	if *sl == (phoneSlide{}) {
		return false
	}
	if still := kit.MotionDisabled(w.host.Motion(), c) || c.Instant(); still || !w.drawsPhoneScreen(sl.other) {
		*sl = phoneSlide{}
		return false
	}
	end := float32(0)
	if sl.pushing {
		end = 1
	}
	if sl.fresh {
		sl.fresh = false
		shell.Jump("phone-step-pos", 1-end)
	}
	pos := max(0, min(1, shell.AnimateTo("phone-step-pos", end, w.phoneNavProgressAnim(c))))
	if math.Abs(float64(pos-end)) <= 0.004 {
		*sl = phoneSlide{}
		return false
	}
	over := func(page ui.Element) {
		page.ZIndex(2).BorderWidth(0, 0, 0, 0.5).BorderColor(tr.p.Border.Alpha(0.75)).
			Translate(tr.windowW*(1-pos), 0).Shadow(-12, 0, 28, 0, ui.RGBA(0, 0, 0, 0.26*pos))
	}
	under := func(page ui.Element) { page.ZIndex(0).Translate(-tr.windowW*kit.PageBelowShift*pos, 0) }
	front, other := over, under
	if !sl.pushing {
		front, other = under, over
	}
	other(w.renderPhoneScreen(c, tr, sl.other))
	w.phoneScrim(c, tr, pos)
	page := ui.Column(c.Key("phone-thread-host")).Absolute().
		Top(-tr.bleedTop).Right(-tr.bleedRight).Bottom(-tr.bleedBottom).Left(-tr.bleedLeft).
		Background(tr.threadBg).Clip()
	front(page)
	page.Children(func() {
		body := ui.Column(c.Key("phone-thread-page-body")).Grow(1).MinHeight(0).FillWidth().Background(tr.threadBg).Clip().Cache()
		tr.renderThread(body)
	})
	return true
}

// phoneScrim darkens the page below one that lies over it as far as pos.
func (w *Controller) phoneScrim(c *ui.Context, tr phoneRootThreadHostArgs, pos float32) {
	ui.Box(c.Key("phone-root-scrim")).Absolute().
		Top(-tr.bleedTop).Right(-tr.bleedRight).Bottom(-tr.bleedBottom).Left(-tr.bleedLeft).ZIndex(1).
		Background(ui.RGBA(0, 0, 0, 0.18*pos)).IgnoreInput(true)
}
