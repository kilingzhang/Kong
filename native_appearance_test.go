package main

import (
	"testing"

	"github.com/egoist/mygo"
)

func TestNativeAppearanceSchemeTransitions(t *testing.T) {
	current := mygo.ThemeSystem
	calls := 0
	apply := func(source mygo.ThemeSource) { current = source; calls++ }
	// A saved dark preference is applied before startup, then live changes
	// restore light, dark and the system appearance without rebuilding glass.
	for _, tc := range []struct {
		scheme int
		source mygo.ThemeSource
	}{
		{2, mygo.ThemeDark},
		{1, mygo.ThemeLight},
		{2, mygo.ThemeDark},
		{0, mygo.ThemeSystem},
	} {
		before := calls
		applyNativeAppearance(tc.scheme, current, apply)
		if current != tc.source || calls != before+1 {
			t.Fatalf("scheme %d: source=%q calls=%d want=%q and one call", tc.scheme, current, calls-before, tc.source)
		}
		applyNativeAppearance(tc.scheme, current, apply)
		if calls != before+1 {
			t.Fatalf("unchanged appearance applied again for scheme %d", tc.scheme)
		}
	}
}
