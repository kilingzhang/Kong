package chat

import "github.com/egoist/mygo/ui"

// clipDisclosure shows prog of a body that opens or closes, inner, through
// clip. It moves through the part of the body that fits in the view: a list of
// thousands of steps is hundreds of windows tall, and moving through all of it
// would show it at once when it opens, and leave the view still until the last
// moment when it closes.
func (pv *PaneView) clipDisclosure(clip, inner ui.Element, prog float32) ui.Element {
	reach := inner.LayoutBounds().H
	if pv != nil {
		reach = disclosureReach(reach, clip.Bounds().Y, pv.MdLayout.ChatViewportBounds)
	}
	return clip.ClipY().Height(max(0, prog) * reach)
}

// disclosureReach is how much of a body of height h that begins at top the
// view can show at most, and what is above the view.
func disclosureReach(h, top float32, view ui.Rect) float32 {
	if view.H <= 0 {
		return h
	}
	return min(h, view.H+max(0, view.Y-top))
}
