package workspace

import (
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
)

// gestureDragAnim is the pace at which something settles that a finger let go.
func gestureDragAnim() ui.Animation {
	if kit.MotionContextDisabled() || ui.Current().Instant() {
		return kit.MotionInstantDrag
	}
	return kit.MotionDragSettleAnimForMode(kit.MotionContextMode())
}

// gestureNavAnim is the pace of a page or a drawer that a finger let go.
func gestureNavAnim() ui.Animation {
	if kit.MotionContextDisabled() || ui.Current().Instant() {
		return kit.MotionInstantDrag
	}
	return kit.MotionNavPushAnimForMode(kit.MotionContextMode())
}
