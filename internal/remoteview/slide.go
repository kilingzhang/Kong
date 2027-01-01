package remoteview

// A finger that slides over the phone's space bar presses an arrow key each time
// it has come this far, in points: a letter is narrower than a line is high.
const (
	slideLetter = 10
	slideLine   = 24
)

// Slide turns the way of a finger on the phone's space bar into arrow keys.
type Slide struct{ x, y float64 }

// Arrows returns the keys to press after the finger moved on by dx and dy. A
// step to one side forgets the way to the other, so that a finger that drifts
// while it goes along a line stays on that line.
func (s *Slide) Arrows(dx, dy float64) []string {
	s.x, s.y = s.x+dx, s.y+dy
	var keys []string
	for {
		switch {
		case s.x >= slideLetter:
			keys, s.x, s.y = append(keys, "arrowright"), s.x-slideLetter, 0
		case s.x <= -slideLetter:
			keys, s.x, s.y = append(keys, "arrowleft"), s.x+slideLetter, 0
		case s.y >= slideLine:
			keys, s.x, s.y = append(keys, "arrowdown"), 0, s.y-slideLine
		case s.y <= -slideLine:
			keys, s.x, s.y = append(keys, "arrowup"), 0, s.y+slideLine
		default:
			return keys
		}
	}
}
