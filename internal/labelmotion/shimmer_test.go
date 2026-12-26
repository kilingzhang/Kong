package labelmotion

import "testing"

// While an agent works this is often the only motion in the window: at 30 a
// second all of Kong looked slow.
func TestShimmerMovesAtSixtyFramesASecond(t *testing.T) {
	if shimmerRate < 60 {
		t.Errorf("the highlight moves %d times a second, want 60", shimmerRate)
	}
}
