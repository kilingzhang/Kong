package main

import (
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/chat"
)

// messagesAt is where the messages of a chat stand in the window, nowhere before
// they are shown.
func messagesAt(pv *chat.PaneView) ui.Rect {
	if !pv.Messages.Valid() {
		return ui.Rect{}
	}
	return pv.Messages.LayoutBounds()
}

// chatColumn is where the messages of a chat stand in it, next to its gutters.
func chatColumn(pv *chat.PaneView) ui.Rect {
	at := messagesAt(pv)
	w := ui.Untrack(pv.Column.Get)
	return ui.Rect{X: at.X + (at.W-w)/2, Y: at.Y, W: w, H: at.H}
}
