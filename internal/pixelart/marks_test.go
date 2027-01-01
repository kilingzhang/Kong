package pixelart

import "testing"

// A ring says at a glance whether something began and whether it is through.
func TestRingFillsAsTheWorkGoesOn(t *testing.T) {
	all := len(ringCells)
	for _, one := range []struct{ step, of, lit int }{
		{0, 4, 0}, {1, 4, all / 4}, {2, 4, all / 2}, {4, 4, all}, {5, 4, all}, {0, 0, 0},
		{1, 200, 1}, {199, 200, all - 1},
	} {
		if got := ringLit(one.step, one.of); got != one.lit {
			t.Errorf("%d of %d fills %d cells, want %d", one.step, one.of, got, one.lit)
		}
	}
	for step := 1; step < 9; step++ {
		if ringLit(step, 9) <= ringLit(step-1, 9) {
			t.Errorf("step %d of 9 looks like the one before it", step)
		}
	}
}
