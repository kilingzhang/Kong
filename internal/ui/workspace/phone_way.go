package workspace

import (
	"slices"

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

// LedTo hears that a screen led to another one. A screen the user came through
// before is gone back to.
func (w *Controller) LedTo(from, to PhoneScreen, back func() bool) {
	way := w.PhoneShell.Way
	if n := len(way); n > 0 && way[n-1].To != from {
		way = nil // the user left the way in between
	}
	w.PhoneShell.slide = from
	if i := slices.IndexFunc(way, func(s PhoneStep) bool { return s.From == to }); i >= 0 {
		w.PhoneShell.Way = way[:i]
		return
	}
	w.PhoneShell.Way = append(way, PhoneStep{From: from, To: to, Back: back})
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
func (w *Controller) PopPhoneScreen() {
	if step, ok := w.phoneUnder(); ok {
		way := w.PhoneShell.Way[:len(w.PhoneShell.Way)-1]
		if step.Back() {
			w.PhoneShell.Way, w.PhoneShell.slide = way, step.To
			w.host.InvalidateAllWindows()
			return
		}
	}
	w.ReturnToPhoneSessionList()
}

// drawsPhoneScreen reports whether a screen that is not in front can be drawn:
// its side still shows it, and is not the side in front.
func (w *Controller) drawsPhoneScreen(s PhoneScreen) bool {
	return s.Side != "" && s.Side != w.EnsureLayout().Side() && w.host.KeepsPhoneScreen(s)
}

// phonePanel is the workspace that lies over a chat as a page of a phone, and the
// pane that going back leads to, "" for none.
func (w *Controller) phonePanel() (blk *kit.UIBlock, primary string) {
	wl := w.EnsureLayout()
	win := wl.ActiveWindow()
	if win == nil || !w.UsesPhoneSessionRoot() || w.NavA.PhoneOnSessionList {
		return nil, ""
	}
	blk = wl.Blocks[win.FocusedBlockID]
	if blk == nil || blk.Kind != kit.BlockKindRightPanel {
		return nil, ""
	}
	for _, layer := range win.Layers {
		if layer == nil || layer.Kind != kit.LayerKindTiled || layer.Layout == nil || !kit.SplitNodeContainsBlock(layer.Layout, blk.ID) {
			continue
		}
		if primary = w.PhonePrimaryBlockID(win, layer); primary == blk.ID {
			primary = ""
		}
		return blk, primary
	}
	return nil, ""
}

// rightPanelTakesDrags reports whether the tab that shows is there to be
// dragged, as another computer's screen. A swipe back from it starts at the
// screen's edge alone.
func (w *Controller) rightPanelTakesDrags(rp *RightPanelPane) bool {
	if rp == nil {
		return false
	}
	return slices.ContainsFunc(rp.Surfaces, func(s *RightPanelSurface) bool {
		if s.ID != rp.ActiveSurfaceID {
			return false
		}
		return s.Kind == RPKindRemoteDesktop || s.Kind == RPKindDevice || s.Kind == RPKindBrowser && w.host.BrowserPageStreams(s.Page)
	})
}
