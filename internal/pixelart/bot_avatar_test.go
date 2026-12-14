package pixelart

import "testing"

func TestBotAvatarIsMirroredStableAndHasEyes(t *testing.T) {
	distinct := map[BotAvatarGrid]bool{}
	for seed := uint64(1); seed <= 400; seed++ {
		g := BotAvatarFor(seed)
		if g != BotAvatarFor(seed) {
			t.Fatalf("seed %d: face changed between calls", seed)
		}
		body := 0
		for row := 0; row < 9; row++ {
			for col := 0; col < 9; col++ {
				if g[row][col] != g[row][8-col] {
					t.Fatalf("seed %d: row %d is not mirrored: %v", seed, row, g[row])
				}
				if g[row][col] != BotCellEmpty {
					body++
				}
			}
		}
		if body < 20 {
			t.Fatalf("seed %d: face too sparse (%d cells)", seed, body)
		}
		// Eyes: some row has a hole or an accent inside the head on both sides.
		eyes := false
		for row := 1; row < 6 && !eyes; row++ {
			for col := 1; col < 4; col++ {
				if g[row][col] != BotCellBody && g[row][col-1] == BotCellBody && g[row][col+1] != BotCellEmpty {
					eyes = true
				}
			}
		}
		if !eyes {
			t.Fatalf("seed %d: face has no eyes: %v", seed, g)
		}
		distinct[g] = true
	}
	if len(distinct) < 300 {
		t.Fatalf("only %d distinct faces in 400 seeds", len(distinct))
	}
}

func TestBotAvatarColorsDiffer(t *testing.T) {
	p := Palette{}
	p.Primary.R, p.Secondary.G, p.Tertiary.B = 255, 255, 255
	for seed := uint64(0); seed < 100; seed++ {
		c := BotAvatarColors(seed, p)
		if c.Body == c.Accent {
			t.Fatalf("seed %d: body and accent share a color", seed)
		}
	}
}
