package overview

import (
	"fmt"
	"math"
	"slices"
	"testing"
)

func wallIDs(n int) []string {
	ids := make([]string, n)
	for i := range ids {
		ids[i] = fmt.Sprintf("s%d", i)
	}
	return ids
}

func placed(n *wallNode, w, h float32) (map[string]wallRect, []wallSeamAt) {
	rects, seams := map[string]wallRect{}, []wallSeamAt(nil)
	n.place(wallRect{0, 0, w, h}, rects, &seams)
	return rects, seams
}

// checkWall fails unless the tiles cover the window, and nothing else.
func checkWall(t *testing.T, name string, n *wallNode, ids []string, w, h float32) map[string]wallRect {
	t.Helper()
	rects, seams := placed(n, w, h)
	if len(rects) != len(ids) {
		t.Fatalf("%s: %d tiles placed, want %d", name, len(rects), len(ids))
	}
	area := float64(0)
	for id, r := range rects {
		if r.X < -0.1 || r.Y < -0.1 || r.X+r.W > w+0.1 || r.Y+r.H > h+0.1 {
			t.Fatalf("%s: tile %s is cut off by the window: %+v", name, id, r)
		}
		for other, o := range rects {
			if id != other && r.X < o.X+o.W-0.1 && o.X < r.X+r.W-0.1 && r.Y < o.Y+o.H-0.1 && o.Y < r.Y+r.H-0.1 {
				t.Fatalf("%s: tiles %s and %s overlap: %+v %+v", name, id, other, r, o)
			}
		}
		area += float64(r.W) * float64(r.H)
	}
	for _, s := range seams {
		area += float64(s.Line.W) * float64(s.Line.H)
	}
	if want := float64(w) * float64(h); math.Abs(area-want) > want*0.002 {
		t.Fatalf("%s: tiles and seams cover %.0f of %.0f", name, area, want)
	}
	return rects
}

var wallWindows = [][2]float32{
	{2560, 1440}, {1921, 1071}, {1728, 1117}, {1512, 945}, {1440, 900}, {1360, 840},
	{1280, 720}, {1100, 760}, {960, 640}, {900, 1400}, {720, 500}, {1280, 400}, {480, 700},
}

func TestWallFillsEveryWindow(t *testing.T) {
	t.Parallel()
	for _, win := range wallWindows {
		w, h := win[0], win[1]
		for n := 1; n <= 20; n++ {
			rows, page := wallShape(w, h, n)
			ids := wallIDs(min(n, page))
			name := fmt.Sprintf("%vx%v with %d", w, h, n)
			for id, r := range checkWall(t, name, wallDeal(ids, rows), ids, w, h) {
				if len(ids) > 1 && (r.W < wallMinTileW-1 || r.H < wallMinTileH-1) {
					t.Fatalf("%s: tile %s is too small to read: %+v", name, id, r)
				}
			}
		}
	}
}

func TestWallShowsSevenAtOnceOnALaptop(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ w, h, page, rows float32 }{
		{1921, 1071, 7, 2}, {1440, 900, 7, 2}, {1360, 840, 7, 2}, {1280, 720, 7, 2},
	} {
		rows, page := wallShape(tc.w, tc.h, 7)
		if rows != int(tc.rows) || page != int(tc.page) {
			t.Fatalf("%vx%v: %d rows with %d a page, want %v and %v", tc.w, tc.h, rows, page, tc.rows, tc.page)
		}
	}
}

func TestWallTileLeavesOnlyNeighborsMove(t *testing.T) {
	t.Parallel()
	ids := wallIDs(7)
	n := wallDeal(ids, 2)
	before, _ := placed(n, 1920, 1080)
	n = n.without("s5")
	left := slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return id == "s5" })
	after := checkWall(t, "one less", n, left, 1920, 1080)
	for _, id := range ids[:4] {
		if before[id] != after[id] {
			t.Fatalf("%s moved although its row is whole: %+v to %+v", id, before[id], after[id])
		}
	}
	if after["s4"].W <= before["s4"].W+100 {
		t.Fatalf("the neighbor did not grow: %+v to %+v", before["s4"], after["s4"])
	}

	n = n.with("new", 1920, 1080)
	back := checkWall(t, "one more", n, append(left, "new"), 1920, 1080)
	for _, id := range ids[:4] {
		if back[id] != after[id] {
			t.Fatalf("%s moved for a new tile", id)
		}
	}
}

// Whatever comes and goes, the wall stays whole.
func TestWallStaysWholeAsSessionsComeAndGo(t *testing.T) {
	t.Parallel()
	const w, h = 1440, 900
	n, ids := wallDeal(wallIDs(5), 2), wallIDs(5)
	for i := range 60 {
		switch {
		case i%7 == 3 && len(ids) > 2:
			n = n.stand(ids[len(ids)/2], i%2 == 0)
		case i%7 == 5 && len(ids) > 2:
			n.swap(ids[0], ids[len(ids)-1])
		case (i%3 == 0 || len(ids) >= 8) && len(ids) > 1:
			ids = slices.Delete(ids, i%len(ids), i%len(ids)+1)
		default:
			ids = append(ids, fmt.Sprintf("n%d", i))
		}
		n = n.keep(ids, w, h)
		checkWall(t, fmt.Sprintf("step %d", i), n, ids, w, h)
	}
	if n = n.keep(nil, w, h); n != nil {
		t.Fatalf("an empty wall still has %v", n.ids())
	}
}

func TestWallStandGivesFullHeight(t *testing.T) {
	t.Parallel()
	ids := wallIDs(7)
	n := wallDeal(ids, 2).stand("s5", false)
	r := checkWall(t, "at the left", n, ids, 1920, 1080)["s5"]
	if r.X != 0 || r.H != 1080 {
		t.Fatalf("the tile does not stand at the left: %+v", r)
	}
	n = n.stand("s5", true)
	r = checkWall(t, "at the right", n, ids, 1920, 1080)["s5"]
	if r.X+r.W < 1919 || r.H != 1080 {
		t.Fatalf("the tile does not stand at the right: %+v", r)
	}
}

func TestWallSeamKeepsBothSidesUsable(t *testing.T) {
	t.Parallel()
	ids := wallIDs(7)
	// With one tile at full height, its seam has three columns on the other side.
	for name, n := range map[string]*wallNode{
		"even": wallDeal(ids, 2), "focus": wallDeal(ids[1:], 2).with1st(ids[0]),
	} {
		_, seams := placed(n, 1920, 1080)
		for i := range seams {
			for _, at := range []float32{-500, 5000, 700} {
				_, now := placed(n, 1920, 1080)
				now[i].pull(at, at)
				for id, r := range checkWall(t, name, n, ids, 1920, 1080) {
					if r.W < wallLeastTileW-1 || r.H < wallLeastTileH-1 {
						t.Fatalf("%s: seam %d at %v squeezed %s: %+v", name, i, at, id, r)
					}
				}
				if !n.fits(1920, 1080) {
					t.Fatalf("%s: seam %d at %v makes an arrangement that is dealt anew", name, i, at)
				}
			}
		}
	}
}
