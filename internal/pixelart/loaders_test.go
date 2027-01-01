package pixelart

import (
	"fmt"
	"image"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func testPixelPalette() Palette {
	return Palette{
		Primary:       s.Hex("#e07a5f"),
		Secondary:     s.Hex("#a78bfa"),
		Tertiary:      s.Hex("#67e8f9"),
		Warning:       s.Hex("#f59e0b"),
		Danger:        s.Hex("#ef4444"),
		Success:       s.Hex("#22c55e"),
		Text:          s.Hex("#eef0f8"),
		BorderStrong:  s.Hex("#3b4252"),
		Canvas:        s.Hex("#10131e"),
		SurfaceSubtle: s.Hex("#161a28"),
	}
}

func TestSessionLoaderLibraryRegistryAndDeterministicSelection(t *testing.T) {
	loaders := SessionLoaders()
	if len(loaders) != 16 {
		t.Fatalf("expected 16 session loaders (orbit + 15 matrix), got %d", len(loaders))
	}
	seen := make(map[LoaderKind]bool)
	seenNames := make(map[string]bool)
	for _, kind := range loaders {
		if seen[kind] {
			t.Fatalf("duplicate loader kind %v in SessionLoaders()", kind)
		}
		seen[kind] = true
		name := kind.String()
		if name == "" || seenNames[name] {
			t.Fatalf("invalid or duplicate loader name %q for kind %v", name, kind)
		}
		seenNames[name] = true
	}
	wantAll := []LoaderKind{
		LoaderOrbit,
		LoaderMatrixRipple,
		LoaderMatrixSynapse,
		LoaderMatrixEmbers,
		LoaderMatrixDiamond,
		LoaderMatrixBreath,
		LoaderMatrixArcs,
		LoaderMatrixPerimeter,
		LoaderMatrixArrow,
		LoaderMatrixFigure8,
		LoaderMatrixGlider,
		LoaderMatrixConstellation,
		LoaderMatrixRadar,
		LoaderMatrixTranslate,
		LoaderMatrixSort,
		LoaderMatrixLaunch,
	}
	for _, want := range wantAll {
		if !seen[want] {
			t.Fatalf("expected %v in SessionLoaders()", want)
		}
	}

	// Empty session ID falls back deterministically.
	if got := SessionLoaderForID(""); got != LoaderOrbit {
		t.Fatalf("SessionLoaderForID(\"\") = %v, want LoaderOrbit", got)
	}

	// Same session ID always returns the exact same loader.
	for _, sid := range []string{"sess-alpha", "sess-beta", "sess-690a061333e0cf46", "thread-42"} {
		first := SessionLoaderForID(sid)
		for i := 0; i < 16; i++ {
			if got := SessionLoaderForID(sid); got != first {
				t.Fatalf("SessionLoaderForID(%q) changed from %v to %v", sid, first, got)
			}
		}
	}

	// Primary loader (LoaderOrbit) keeps a fixed 1/3 probability while the
	// remaining 2/3 distributes uniformly across the other loaders.
	counts := make(map[LoaderKind]int, len(loaders))
	const totalSessions = 4500
	for i := 0; i < totalSessions; i++ {
		kind := SessionLoaderForID(fmt.Sprintf("sess-%04d", i))
		counts[kind]++
	}
	if counts[loaders[0]] < 1350 || counts[loaders[0]] > 1650 {
		t.Fatalf("primary loader %v count = %d/%d, want ~1500 (1/3)", loaders[0], counts[loaders[0]], totalSessions)
	}
	for _, kind := range loaders[1:] {
		// Expect ~200 each (2/45 of 4500); allow generous chi-square headroom.
		if counts[kind] < 140 || counts[kind] > 260 {
			t.Fatalf("skewed distribution for %v: got %d/%d (all=%v)", kind, counts[kind], totalSessions, counts)
		}
	}
}

func TestSessionLoaderPrimaryStaysOneThirdAtAnyLibrarySize(t *testing.T) {
	const total = 9000
	for _, n := range []int{2, 4, 16, 31, 100} {
		lib := make([]LoaderKind, n)
		for i := 0; i < n; i++ {
			lib[i] = LoaderKind(i)
		}
		counts := make([]int, n)
		for i := 0; i < total; i++ {
			x := sessionHash64(fmt.Sprintf("scale-%d-sess-%04d", n, i))
			picked := selectSessionLoader(x, lib)
			counts[int(picked)]++
		}
		if counts[0] < 2730 || counts[0] > 3270 {
			t.Fatalf("n=%d: primary loader count = %d/%d, want ~3000 (1/3)", n, counts[0], total)
		}
		expEach := float64(total) * (2.0 / 3.0) / float64(n-1)
		maxDev := max(28.0, expEach*0.25)
		for idx := 1; idx < n; idx++ {
			diff := float64(counts[idx]) - expEach
			if diff < 0 {
				diff = -diff
			}
			if diff > maxDev {
				t.Fatalf("n=%d idx=%d: count = %d, want %.1f±%.1f", n, idx, counts[idx], expEach, maxDev)
			}
		}
	}
}

func TestSynapseWalkerPathsAreClosedOrthogonalLoops(t *testing.T) {
	for wi, w := range synapseWalkers {
		if len(w.path) < 8 {
			t.Fatalf("walker %d path too short: %d", wi, len(w.path))
		}
		for i, pt := range w.path {
			if pt[0] < 0 || pt[0] >= 7 || pt[1] < 0 || pt[1] >= 7 {
				t.Fatalf("walker %d step %d out of 7x7 bounds: %v", wi, i, pt)
			}
			next := w.path[(i+1)%len(w.path)]
			dx := next[0] - pt[0]
			if dx < 0 {
				dx = -dx
			}
			dy := next[1] - pt[1]
			if dy < 0 {
				dy = -dy
			}
			if dx+dy != 1 {
				t.Fatalf("walker %d step %d->%d is not orthogonal: %v -> %v", wi, i, (i+1)%len(w.path), pt, next)
			}
		}
	}
}

func TestMatrixRippleWaveExpandsRadially(t *testing.T) {
	atCenter, centerEnergy := matrixRippleLevels(0.0)
	if centerEnergy < 0.9 || atCenter[3][3] < 0.9 {
		t.Fatalf("expected center ignition at phase=0, got level=%.3f energy=%.3f", atCenter[3][3], centerEnergy)
	}
	if atCenter[3][3] <= atCenter[3][1] {
		t.Fatalf("expected center (%.3f) brighter than r=2 ring (%.3f) at phase=0", atCenter[3][3], atCenter[3][1])
	}

	atMid, _ := matrixRippleLevels(0.45) // waveR = 2.25
	if atMid[3][1] <= atMid[3][3] {
		t.Fatalf("expected r=2 ring (%.3f) brighter than center (%.3f) at phase=0.45", atMid[3][1], atMid[3][3])
	}

	atOuter, _ := matrixRippleLevels(0.76) // waveR = 3.8
	if atOuter[0][0] <= atOuter[3][2] {
		t.Fatalf("expected outer corner (%.3f) brighter than inner ring (%.3f) at phase=0.76", atOuter[0][0], atOuter[3][2])
	}
}

func TestLoadersAnimateAndRespectDisableMotion(t *testing.T) {
	p := testPixelPalette()
	for _, kind := range SessionLoaders() {
		t.Run(kind.String(), func(t *testing.T) {
			// Motion enabled: repaint the animation without rebuilding the view.
			builds := 0
			tt := ui.NewTesterWith(func() {
				builds++
				ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Canvas), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					RenderLoader(kind, 28, true, p, false)
				})
			}, 64, 64, ui.TesterOptions{Now: time.Unix(0, 0)})
			img1 := tt.Image()
			initialBuilds := builds
			tt.Advance(320 * time.Millisecond)
			if builds != initialBuilds {
				t.Fatalf("%v rebuilt the view %d times during animation", kind, builds-initialBuilds)
			}
			img2 := tt.Image()
			if imagesEqual(img1, img2) {
				t.Fatalf("%v produced identical frames after 320ms advance", kind)
			}

			// Window hidden: must not schedule new animation frames.
			tt.SetWindowHidden(true)
			tt.Frame()
			if tt.FrameRequested() {
				t.Fatalf("%v must schedule zero frames when window is hidden", kind)
			}
			tt.SetWindowHidden(false)
			visible := tt.Image()
			tt.Advance(320 * time.Millisecond)
			if imagesEqual(visible, tt.Image()) {
				t.Fatalf("%v did not resume after the window was shown", kind)
			}

			// Motion disabled: zero pending frames and identical static render.
			ttOff := ui.NewTester(func() {
				ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Canvas), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
					RenderLoader(kind, 28, true, p, true)
				})
			}, 64, 64)
			ttOff.Frame()
			if ttOff.FrameRequested() {
				t.Fatalf("%v must schedule zero frames when disableMotion=true", kind)
			}
			off1 := ttOff.Image()
			ttOff.Advance(320 * time.Millisecond)
			ttOff.Frame()
			off2 := ttOff.Image()
			if !imagesEqual(off1, off2) {
				t.Fatalf("%v must stay frozen when disableMotion=true", kind)
			}
		})
	}
}

func TestNewMatrixLoadersGeometryAndDynamics(t *testing.T) {
	// Diamond pulse ignites at center, expands to diamond ring, and rests calmly.
	dStart, _, _, _ := matrixDiamondLevels(90)
	if dStart[3][3] < 0.85 {
		t.Fatalf("diamond should ignite at center (3,3), got %.3f", dStart[3][3])
	}
	dMid, _, _, _ := matrixDiamondLevels(620)
	if dMid[1][3] <= dMid[3][3] || dMid[2][2] <= dMid[3][3] {
		t.Fatalf("diamond mid-wave should light radius-2 diamond brighter than center: top=%.3f diag=%.3f center=%.3f",
			dMid[1][3], dMid[2][2], dMid[3][3])
	}
	dRest, _, _, _ := matrixDiamondLevels(1680)
	if dRest[3][3] != 0 || dRest[0][0] != 0 {
		t.Fatalf("diamond should rest cleanly during pause, got center=%.3f corner=%.3f", dRest[3][3], dRest[0][0])
	}

	// Breath expands from center core to full outer ring and contracts back.
	bCore, _, _, _ := matrixBreathLevels(0)
	if bCore[3][3] <= bCore[0][3] {
		t.Fatalf("breath at t=0 should focus at center (%.3f) over outer edge (%.3f)", bCore[3][3], bCore[0][3])
	}
	bRing, _, _, _ := matrixBreathLevels(1100)
	if bRing[0][3] <= bRing[3][3] {
		t.Fatalf("breath at peak should light outer ring (%.3f) over center (%.3f)", bRing[0][3], bRing[3][3])
	}

	// Twin arcs alternate top arch, side brackets + center pivot, and bottom arch.
	aTop, _, _, _ := matrixArcsLevels(0)
	if aTop[1][3] <= aTop[5][3] {
		t.Fatalf("arcs at t=0 should form top arch (%.3f) over bottom (%.3f)", aTop[1][3], aTop[5][3])
	}
	aSide, _, _, _ := matrixArcsLevels(375)
	if aSide[3][1] <= aSide[1][3] || aSide[3][5] <= aSide[5][3] || aSide[3][3] < 0.8 {
		t.Fatalf("arcs at quarter-cycle should light left/right brackets + pivot: L=%.3f R=%.3f C=%.3f T=%.3f",
			aSide[3][1], aSide[3][5], aSide[3][3], aSide[1][3])
	}
	aBot, _, _, _ := matrixArcsLevels(750)
	if aBot[5][3] <= aBot[1][3] {
		t.Fatalf("arcs at half-cycle should form bottom arch (%.3f) over top (%.3f)", aBot[5][3], aBot[1][3])
	}

	// Perimeter loop is a closed 24-cell orthogonal border path.
	for i, pt := range perimeterLoop7x7 {
		if pt[0] != 0 && pt[0] != 6 && pt[1] != 0 && pt[1] != 6 {
			t.Fatalf("perimeter step %d not on outer border: %v", i, pt)
		}
		next := perimeterLoop7x7[(i+1)%len(perimeterLoop7x7)]
		dx := next[0] - pt[0]
		if dx < 0 {
			dx = -dx
		}
		dy := next[1] - pt[1]
		if dy < 0 {
			dy = -dy
		}
		if dx+dy != 1 {
			t.Fatalf("perimeter step %d->%d not orthogonal: %v -> %v", i, (i+1)%len(perimeterLoop7x7), pt, next)
		}
	}

	// Arrow sweeps shaft then lights arrowhead wings while keeping non-arrow corners off.
	arrStart, _, _, _ := matrixArrowLevels(220)
	if arrStart[3][0] <= arrStart[3][6] {
		t.Fatalf("arrow early pulse should light left shaft (%.3f) before right tip (%.3f)", arrStart[3][0], arrStart[3][6])
	}
	arrHead, _, _, _ := matrixArrowLevels(960)
	if arrHead[1][4] < 0.5 || arrHead[5][4] < 0.5 || arrHead[3][6] < 0.8 {
		t.Fatalf("arrow head should light vertical barb and tip: topBarb=%.3f botBarb=%.3f tip=%.3f",
			arrHead[1][4], arrHead[5][4], arrHead[3][6])
	}
	if arrHead[0][0] != 0 || arrHead[6][6] != 0 {
		t.Fatalf("arrow corners outside mask must stay unlit: (0,0)=%.3f (6,6)=%.3f", arrHead[0][0], arrHead[6][6])
	}

	// Glider preserves exact 5 live cells per generation and translates (+1,+1) every 4 generations.
	for g := 0; g < 28; g++ {
		m := gliderMaskAtGen(g)
		count := 0
		for r := 0; r < 7; r++ {
			for c := 0; c < 7; c++ {
				if m[r][c] {
					count++
				}
			}
		}
		if count != 5 {
			t.Fatalf("glider generation %d live cells = %d, want 5", g, count)
		}
	}
	m0 := gliderMaskAtGen(0)
	m4 := gliderMaskAtGen(4)
	for r := 0; r < 7; r++ {
		for c := 0; c < 7; c++ {
			if m0[r][c] != m4[(r+1)%7][(c+1)%7] {
				t.Fatalf("glider generation 4 did not translate (+1,+1) at (%d,%d)", c, r)
			}
		}
	}
}

func TestActivityMatrixLoadersGeometryAndDynamics(t *testing.T) {
	// Constellation keeps hubs lit, outer corner (0,0) dim, and animates across time.
	c1, _, _, _ := matrixConstellationLevels(420)
	c2, _, _, _ := matrixConstellationLevels(780)
	for _, hub := range constellationHubs {
		if c1[hub[1]][hub[0]] < 0.30 {
			t.Fatalf("constellation hub (%d,%d) should be lit, got %.3f", hub[0], hub[1], c1[hub[1]][hub[0]])
		}
	}
	if c1[0][0] >= 0.15 {
		t.Fatalf("constellation corner (0,0) should stay dim, got %.3f", c1[0][0])
	}
	if c1 == c2 {
		t.Fatalf("constellation levels should change across time")
	}

	// Radar sweeps clockwise around center (3,3) and ignites target blips on pass.
	rTop, _, _, _ := matrixRadarLevels(0)
	if rTop[3][3] < 0.65 || rTop[1][3] <= rTop[5][3] {
		t.Fatalf("radar at t=0 should light center (%.3f) and top beam (%.3f > %.3f)", rTop[3][3], rTop[1][3], rTop[5][3])
	}
	rRight, _, _, _ := matrixRadarLevels(438)
	if rRight[3][5] <= rRight[3][1] {
		t.Fatalf("radar at quarter period should point right: right=%.3f left=%.3f", rRight[3][5], rRight[3][1])
	}
	rBot, _, _, _ := matrixRadarLevels(875)
	if rBot[5][3] <= rBot[1][3] {
		t.Fatalf("radar at half period should point down: bot=%.3f top=%.3f", rBot[5][3], rBot[1][3])
	}
	rBlip, _, _, _ := matrixRadarLevels(340)
	if rBlip[2][5] < 0.80 {
		t.Fatalf("radar blip (5,2) should glow brightly right after sweep pass, got %.3f", rBlip[2][5])
	}

	// Translate holds "A", sweeps vertical laser beam across all rows, then holds "文".
	tHoldA, _, _, _ := matrixTranslateLevels(100)
	if tHoldA[4][3] < 0.60 || tHoldA[1][0] != 0 {
		t.Fatalf("translate hold A mismatch: crossbar=%.3f (0,1)=%.3f", tHoldA[4][3], tHoldA[1][0])
	}
	tWipe, _, _, _ := matrixTranslateLevels(735)
	for row := 0; row < 7; row++ {
		if tWipe[row][3] <= 0.85 {
			t.Fatalf("translate mid-wipe should light laser column 3 at row %d, got %.3f", row, tWipe[row][3])
		}
	}
	tHoldWen, _, _, _ := matrixTranslateLevels(1400)
	if tHoldWen[1][0] < 0.60 || tHoldWen[1][6] < 0.60 || tHoldWen[4][3] < 0.60 || tHoldWen[4][1] != 0 {
		t.Fatalf("translate hold 文 mismatch: (0,1)=%.3f (6,1)=%.3f (3,4)=%.3f (1,4)=%.3f",
			tHoldWen[1][0], tHoldWen[1][6], tHoldWen[4][3], tHoldWen[4][1])
	}

	// Sort traces authentic adjacent out-of-order Bubble Sort swaps ending at [1..7].
	wantInit := [7]int{5, 2, 7, 1, 6, 3, 4}
	wantSorted := [7]int{1, 2, 3, 4, 5, 6, 7}
	if sortStates[0] != wantInit {
		t.Fatalf("sort initial state = %v, want %v", sortStates[0], wantInit)
	}
	for i, idx := range sortSwapIndices {
		if sortStates[i][idx] <= sortStates[i][idx+1] {
			t.Fatalf("sort step %d swaps already-ordered pair at %d: %v", i, idx, sortStates[i])
		}
	}
	if sortStates[len(sortStates)-1] != wantSorted {
		t.Fatalf("sort final state = %v, want %v", sortStates[len(sortStates)-1], wantSorted)
	}
	sSwap, _, _, _ := matrixSortLevels(60)
	if sSwap[6][0] <= 0.90 || sSwap[6][1] <= 0.90 || sSwap[6][4] >= 0.70 {
		t.Fatalf("sort active pair should glow white-hot over inactive col: c0=%.3f c1=%.3f c4=%.3f",
			sSwap[6][0], sSwap[6][1], sSwap[6][4])
	}
	sSweep, _, _, _ := matrixSortLevels(2100)
	if sSweep[0][6] <= 0.40 || sSweep[0][0] != 0 {
		t.Fatalf("sort verification sweep should reach top at col 6 (%.3f) with col 0 top 0 (%.3f)",
			sSweep[0][6], sSweep[0][0])
	}

	// Launch keeps launchpad lit while payload rises from lower center to upper sky, then rests.
	lEarly, _, _, _ := matrixLaunchLevels(520)
	lLate, _, _, _ := matrixLaunchLevels(1150)
	lRest, _, _, _ := matrixLaunchLevels(1600)
	if lEarly[6][3] < 0.30 || lEarly[4][3] <= lEarly[0][3] {
		t.Fatalf("launch early ascent mismatch: pad=%.3f lower=%.3f top=%.3f", lEarly[6][3], lEarly[4][3], lEarly[0][3])
	}
	if lLate[6][3] < 0.30 || lLate[1][3] <= lLate[4][3] {
		t.Fatalf("launch late ascent mismatch: pad=%.3f upper=%.3f lower=%.3f", lLate[6][3], lLate[1][3], lLate[4][3])
	}
	if lRest[6][3] <= 0.30 {
		t.Fatalf("launch rest pad should stay lit, got %.3f", lRest[6][3])
	}
	for row := 0; row <= 3; row++ {
		if lRest[row][3] != 0 {
			t.Fatalf("launch rest sky row %d col 3 should be 0, got %.3f", row, lRest[row][3])
		}
	}
}

func imagesEqual(a, b *image.RGBA) bool {
	if a == nil || b == nil || a.Bounds() != b.Bounds() {
		return false
	}
	for i := range a.Pix {
		if a.Pix[i] != b.Pix[i] {
			return false
		}
	}
	return true
}
