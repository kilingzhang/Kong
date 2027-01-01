package remoteview

import (
	"slices"
	"strings"
	"testing"
)

func TestSlideOnTheSpaceBarPressesArrows(t *testing.T) {
	type way struct{ dx, dy float64 }
	for name, c := range map[string]struct {
		ways []way
		want string
	}{
		"a finger that rests":           {[]way{{4, 3}, {-3, -4}, {5, 10}}, ""},
		"three letters on":              {[]way{{12, 0}, {12, 0}, {12, 0}}, "right right right"},
		"a quick flick":                 {[]way{{-45, 0}}, "left left left left"},
		"back and forth":                {[]way{{10, 0}, {-10, 0}}, "right left"},
		"two lines up":                  {[]way{{0, -25}, {2, -25}}, "up up"},
		"a line that is not held level": {[]way{{8, 4}, {8, 4}, {8, 4}, {8, 4}, {8, 4}, {8, 4}, {8, 4}}, "right right right right right"},
		"down with a shaky finger":      {[]way{{3, 8}, {-3, 8}, {4, 8}, {-2, 8}, {3, 8}, {-3, 8}}, "down down"},
	} {
		var s Slide
		var got []string
		for _, w := range c.ways {
			got = append(got, s.Arrows(w.dx, w.dy)...)
		}
		if want := strings.Fields(strings.NewReplacer("left", "arrowleft", "right", "arrowright", "up", "arrowup", "down", "arrowdown").Replace(c.want)); !slices.Equal(got, want) {
			t.Errorf("%s: pressed %v, want %v", name, got, want)
		}
	}
}
