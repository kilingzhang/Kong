package pixelart

import (
	"math"
	"testing"
)

// A loader is played as a loop, so it has to be at the end of its period where
// it began, without a jump.
func TestLoadersEndWhereTheyBegin(t *testing.T) {
	for name, l := range map[string]matrixLoader{
		"synapse": matrixSynapse, "embers": matrixEmbers, "diamond": matrixDiamond, "breath": matrixBreath,
		"arcs": matrixArcs, "perimeter": matrixPerimeter, "arrow": matrixArrow, "figure 8": matrixFigure8,
		"glider": matrixGlider, "constellation": matrixConstellation, "radar": matrixRadar,
		"translate": matrixTranslate, "sort": matrixSort, "launch": matrixLaunch,
	} {
		for _, ms := range []int64{0, 37, 410, l.periodMs / 2, l.periodMs - 33} {
			a, ax, ay, as := l.at(ms)
			b, bx, by, bs := l.at(ms + l.periodMs)
			for row := range a {
				for col := range a[row] {
					if d := math.Abs(float64(a[row][col] - b[row][col])); d > 0.01 {
						t.Fatalf("%s: a light at %d ms is %.2f, and a period later %.2f", name, ms, a[row][col], b[row][col])
					}
				}
			}
			if math.Abs(float64(ax-bx))+math.Abs(float64(ay-by))+math.Abs(float64(as-bs)) > 0.02 {
				t.Fatalf("%s: its glow at %d ms is not where it is a period later", name, ms)
			}
		}
	}
}
