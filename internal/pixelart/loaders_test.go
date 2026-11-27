package pixelart

import (
	"fmt"
	"image"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func testPixelPalette() Palette {
	return Palette{
		Primary:       ui.Hex("#e07a5f"),
		Secondary:     ui.Hex("#a78bfa"),
		Tertiary:      ui.Hex("#67e8f9"),
		Warning:       ui.Hex("#f59e0b"),
		Danger:        ui.Hex("#ef4444"),
		Success:       ui.Hex("#22c55e"),
		Text:          ui.Hex("#eef0f8"),
		BorderStrong:  ui.Hex("#3b4252"),
		Canvas:        ui.Hex("#10131e"),
		SurfaceSubtle: ui.Hex("#161a28"),
	}
}

func TestSessionLoaderLibraryRegistryAndDeterministicSelection(t *testing.T) {
	loaders := SessionLoaders()
	if len(loaders) != 11 {
		t.Fatalf("expected 11 session loaders (orbit + 10 matrix), got %d", len(loaders))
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

	// Distinct session IDs distribute uniformly across every loader in the library.
	counts := make(map[LoaderKind]int, len(loaders))
	totalSessions := len(loaders) * 100
	for i := 0; i < totalSessions; i++ {
		kind := SessionLoaderForID(fmt.Sprintf("sess-%04d", i))
		counts[kind]++
	}
	for _, kind := range loaders {
		// Expect roughly 100 each out of len(loaders)*100; allow generous chi-square headroom.
		if counts[kind] < 60 || counts[kind] > 140 {
			t.Fatalf("skewed distribution for %v: got %d/%d (all=%v)", kind, counts[kind], totalSessions, counts)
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
			// Motion enabled: schedules frames and renders distinct frames over time.
			tt := ui.NewTester(func(c *ui.Context) {
				ui.Box(c).Fill().Background(p.Canvas).Center().Children(func() {
					RenderLoader(c, kind, 28, true, p, false)
				})
			}, 64, 64)
			tt.Frame()
			if kind != LoaderOrbit && !tt.FramePending() {
				t.Fatalf("%v should schedule animation frames when motion is enabled", kind)
			}
			img1 := tt.Image()
			tt.Advance(320 * time.Millisecond)
			tt.Frame()
			img2 := tt.Image()
			if imagesEqual(img1, img2) {
				t.Fatalf("%v produced identical frames after 320ms advance", kind)
			}

			// Window hidden: must not schedule new animation frames.
			tt.SetWindowHidden(true)
			tt.Frame()
			if tt.FramePending() {
				t.Fatalf("%v must schedule zero frames when window is hidden", kind)
			}

			// Motion disabled: zero pending frames and identical static render.
			ttOff := ui.NewTester(func(c *ui.Context) {
				ui.Box(c).Fill().Background(p.Canvas).Center().Children(func() {
					RenderLoader(c, kind, 28, true, p, true)
				})
			}, 64, 64)
			ttOff.Frame()
			if ttOff.FramePending() {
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
