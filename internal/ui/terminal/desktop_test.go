//go:build !ios && !android

package terminal

import "testing"

func TestDesktopScrollMultiplierFromPrefs(t *testing.T) {
	fh := newFakeHost()
	ctrl := New(fh)
	mult := ctrl.scrollMultiplierFromPrefs()
	if mult.Precision != 1 || mult.Discrete != 3 {
		t.Fatalf("default terminal scroll multiplier = %+v, want {Precision:1 Discrete:3}", mult)
	}
}
