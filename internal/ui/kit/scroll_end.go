package kit

import (
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/live"
)

// FollowsEnd has a box that scrolls show its end as more comes in, while comes
// says that more does and until the reader scrolls away from it. It goes on so
// with what still changes after the last of it came.
func FollowsEnd(scroll *ui.ScrollState, comes func() bool) {
	type place struct{ y, end float32 }
	came := false
	live.Sync(func() { came = came || comes() })
	ui.Watch(func() place { return place{scroll.Y(), scroll.MaxY()} }, func(now, was place) {
		scrolledAway := now.y < was.y-0.5
		if came && now.end > now.y && now.end != was.end && was.y >= was.end-1 && !scrolledAway {
			scroll.ScrollTo(0, now.end)
		}
	})
}
