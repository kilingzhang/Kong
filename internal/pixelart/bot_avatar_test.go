package pixelart

import "testing"

// TestBotAvatarsAreWholeDrawings: every shape is a full 9x9 drawing of its
// own with two eyes, and every color has an ink for light and dark.
func TestBotAvatarsAreWholeDrawings(t *testing.T) {
	seen := map[[9]string]string{}
	for name, grid := range botShapes {
		if other := seen[grid]; other != "" {
			t.Fatalf("%q and %q share a drawing", name, other)
		}
		seen[grid] = name
		eyes := 0
		for row, line := range grid {
			if len(line) != 9 {
				t.Fatalf("%s row %d has %d cells", name, row, len(line))
			}
			for _, cell := range line {
				switch cell {
				case 'o', 'O':
					eyes++
				case '.', '#', '+', '-':
				default:
					t.Fatalf("%s row %d has an unknown cell %q", name, row, cell)
				}
			}
		}
		if eyes < 2 {
			t.Fatalf("%s has no eyes", name)
		}
	}
	for name := range botInks {
		if BotInk(name, false) == BotInk(name, true) {
			t.Fatalf("%s has one ink for light and dark", name)
		}
	}
}
