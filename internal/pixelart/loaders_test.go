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
	if len(loaders) < 3 {
		t.Fatalf("expected at least 3 session loaders (orbit + 2 matrix), got %d", len(loaders))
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
	for _, want := range []LoaderKind{LoaderOrbit, LoaderMatrixRipple, LoaderMatrixSynapse} {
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

	// Distinct session IDs distribute across every loader in the library.
	counts := make(map[LoaderKind]int, len(loaders))
	const totalSessions = 300
	for i := 0; i < totalSessions; i++ {
		kind := SessionLoaderForID(fmt.Sprintf("sess-%04d", i))
		counts[kind]++
	}
	for _, kind := range loaders {
		// Expect roughly 100 each out of 300; allow generous chi-square headroom.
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
