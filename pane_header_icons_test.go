package main

import (
	"bytes"
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

type inkMetrics struct {
	inkW, inkH              int
	leftMargin, rightMargin int
	topMargin, bottomMargin int
	litPixels               int
	bounds                  ui.Rect
}

// TestHeaderActionIconsShareOneOpticalSize guards the row of pane header
// actions across Dark Glass, Light Classic, Zoomed Restore, Floating drag bar,
// and AnimationStyle Off. Custom Regular SVGs fill 85% of actionIconBox (13.6
// DIP), while system SF Symbols use Natural Regular balance (with per-icon
// overrides for portrait-tall glyphs) so left and right icons match optically.
func TestHeaderActionIconsShareOneOpticalSize(t *testing.T) {
	configs := []struct {
		name     string
		scheme   int
		material int
		glass    bool
	}{
		{name: "dark-glass", scheme: 2, material: 0, glass: true},
		{name: "light-classic", scheme: 1, material: 1, glass: false},
	}

	for _, cfg := range configs {
		t.Run(cfg.name, func(t *testing.T) {
			a := newApp()
			a.prefs.Interface.Language = "en"
			a.prefs.Interface.Scheme = cfg.scheme
			a.prefs.Interface.Material = cfg.material
			a.prefs.Interface.GlassPanes = cfg.glass
			a.material = cfg.material
			a.motion = int(kit.MotionOff)
			a.prefs.Interface.Motion = int(kit.MotionOff)
			a.wsCtrl().EnsureLayout().SplitBlock("", "horizontal", blockKindAgentChat)

			tt := newTester(t, a)
			tt.SetSize(1400, 820)
			tt.SetScale(2)
			tt.SetVibrancy(cfg.material == 0)
			tt.Frame()

			img := tt.Image()
			labels := []string{
				a.msg().WorkspaceMenuTooltip(),
				a.msg().WorkspaceToggleTerminalTooltip(),
				a.msg().WorkspaceToggleChangesTooltip(),
			}
			metrics := make([]inkMetrics, 0, len(labels))
			for _, label := range labels {
				m := mustMeasureAction(t, tt.AccessAll(), img, label, 2, -1)
				metrics = append(metrics, m)
				t.Logf("%s %-24s: %dx%d px (%.2fx%.2f DIP) margins L=%d R=%d T=%d B=%d lit=%d",
					cfg.name, label, m.inkW, m.inkH, float64(m.inkW)/2, float64(m.inkH)/2,
					m.leftMargin, m.rightMargin, m.topMargin, m.bottomMargin, m.litPixels)
			}

			assertCapBandAlignment(t, labels, metrics)
			saveActionStripSnapshot(t, img, metrics, "pane-header-"+cfg.name, 2)

			// Open Floating layer via shortcut and check Minimize + Close on drag bar.
			if !a.executeShortcut("pane.float") {
				t.Fatal("expected pane.float shortcut to open floating layer")
			}
			tt.Frame()
			floatImg := tt.Image()
			minM := mustMeasureAction(t, tt.AccessAll(), floatImg, "Minimize", 2, -1)
			floatCloseM := mustMeasureAction(t, tt.AccessAll(), floatImg, "Close", 2, minM.bounds.Y)
			t.Logf("%s-float Minimize=%dx%d px lit=%d, Close=%dx%d px lit=%d",
				cfg.name, minM.inkW, minM.inkH, minM.litPixels, floatCloseM.inkW, floatCloseM.inkH, floatCloseM.litPixels)
			if minM.inkW < 17 || minM.inkW > 22 {
				t.Fatalf("floating Minimize inkW=%d px, want [17, 22]", minM.inkW)
			}
			if floatCloseM.inkW < 17 || floatCloseM.inkW > 21 || floatCloseM.inkH < 17 || floatCloseM.inkH > 21 {
				t.Fatalf("floating Close ink=%dx%d px, want [17..21]x[17..21]", floatCloseM.inkW, floatCloseM.inkH)
			}
			saveActionStripSnapshot(t, floatImg, []inkMetrics{minM, floatCloseM}, "float-bar-"+cfg.name, 2)
		})
	}
}

// TestTerminalPaneHeaderActionIconsOpticalSize verifies that the Terminal
// pane header action row (Find in Terminal, Clear Terminal, Split →, Split ↓,
// + Float, Swap, Zoom, Close) aligns in one optical cap band and mass balance.
func TestTerminalPaneHeaderActionIconsOpticalSize(t *testing.T) {
	configs := []struct {
		name     string
		scheme   int
		material int
		glass    bool
	}{
		{name: "dark-glass", scheme: 2, material: 0, glass: true},
		{name: "light-classic", scheme: 1, material: 1, glass: false},
	}

	for _, cfg := range configs {
		t.Run(cfg.name, func(t *testing.T) {
			t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
			a := newApp()
			defer a.term.Shutdown()
			a.prefs.Interface.Language = "en"
			a.prefs.Interface.Scheme = cfg.scheme
			a.prefs.Interface.Material = cfg.material
			a.prefs.Interface.GlassPanes = cfg.glass
			a.material = cfg.material
			a.motion = int(kit.MotionOff)
			a.prefs.Interface.Motion = int(kit.MotionOff)

			wl := a.wsCtrl().EnsureLayout()
			termID := wl.SplitBlock("", "horizontal", blockKindTerminal)
			if blk := wl.Blocks[termID]; blk != nil {
				blk.TerminalCommand = []string{"/bin/sh", "-c", "sleep 2"}
			}

			tt := newTester(t, a)
			tt.SetSize(1400, 820)
			tt.SetScale(2)
			tt.SetVibrancy(cfg.material == 0)
			tt.Frame()

			img := tt.Image()
			labels := []string{"Find in Terminal", "Clear Terminal", "Split →", "Split ↓", "+ Float", "Swap", "Zoom", "Close"}
			metrics := make([]inkMetrics, 0, len(labels))
			for _, label := range labels {
				m := mustMeasureAction(t, tt.AccessAll(), img, label, 2, -1)
				metrics = append(metrics, m)
				t.Logf("%s %-16s: %dx%d px (%.2fx%.2f DIP) margins L=%d R=%d T=%d B=%d lit=%d",
					cfg.name, label, m.inkW, m.inkH, float64(m.inkW)/2, float64(m.inkH)/2,
					m.leftMargin, m.rightMargin, m.topMargin, m.bottomMargin, m.litPixels)
			}
			// Find, Clear, Split →, Split ↓, + Float, Swap, Zoom share one cap-height band.
			assertCapBandAlignment(t, labels[:7], metrics[:7])
			assertCrossBalance(t, metrics[7], metrics[2])
			// Open/symbol glyphs must not outweigh boxed Split/Float glyphs.
			assertMassBalance(t, metrics[2:5], append(append([]inkMetrics{}, metrics[:2]...), metrics[5:]...))
			saveActionStripSnapshot(t, img, metrics, "terminal-pane-header-"+cfg.name, 2)
		})
	}
}

// TestFilePreviewActionIconsOpticalSize verifies that the File Preview action
// row (Toggle Word Wrap, Find in File, Copy Path, Reveal in Finder, Open in
// Default App) renders every 24x24 button centered with balanced natural sizing.
func TestFilePreviewActionIconsOpticalSize(t *testing.T) {
	tmpDir := t.TempDir()
	samplePath := filepath.Join(tmpDir, "sample.go")
	if err := os.WriteFile(samplePath, []byte("package main\n\nfunc main() {\n\tprintln(\"hello\")\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Scheme = 2
	a.prefs.Interface.Material = 0
	a.prefs.Interface.GlassPanes = true
	a.material = 0
	a.motion = int(kit.MotionOff)

	tt := newTester(t, a)
	tt.SetSize(1400, 820)
	tt.SetScale(2)
	tt.SetVibrancy(true)
	a.explorer().OpenFilePreviewFromBlock("", tmpDir, kit.FilePreviewTarget{Path: samplePath, Line: 3})
	tt.Frame()

	img := tt.Image()
	labels := []string{"Toggle Word Wrap", "Find in File", "Copy Path", "Reveal in Finder", "Open in Default App"}
	metrics := make([]inkMetrics, 0, len(labels))
	for _, label := range labels {
		m := mustMeasureAction(t, tt.AccessAll(), img, label, 2, -1)
		metrics = append(metrics, m)
		t.Logf("file-preview %-19s: %dx%d px (%.2fx%.2f DIP) margins L=%d R=%d T=%d B=%d lit=%d",
			label, m.inkW, m.inkH, float64(m.inkW)/2, float64(m.inkH)/2,
			m.leftMargin, m.rightMargin, m.topMargin, m.bottomMargin, m.litPixels)
		if m.inkH > 25 || m.inkW > 28 {
			t.Fatalf("file-preview %q ink=%dx%d px towers over 24x24 button", label, m.inkW, m.inkH)
		}
	}
	minH, maxH := 1<<30, 0
	for _, m := range metrics {
		minH = min(minH, m.inkH)
		maxH = max(maxH, m.inkH)
	}
	if maxH-minH > 7 {
		t.Fatalf("file-preview action heights vary by %d px (min=%d max=%d), want <= 7", maxH-minH, minH, maxH)
	}
	saveActionStripSnapshot(t, img, metrics, "file-preview-actions-dark-glass", 2)
}

func assertCapBandAlignment(t *testing.T, labels []string, metrics []inkMetrics) {
	t.Helper()
	minH, maxH := 1<<30, 0
	for i, m := range metrics {
		if m.inkH < 20 || m.inkH > 25 {
			t.Fatalf("%q inkH=%d px (%.2f DIP), want [20, 25] px", labels[i], m.inkH, float64(m.inkH)/2)
		}
		minH = min(minH, m.inkH)
		maxH = max(maxH, m.inkH)
	}
	if maxH-minH > 4 {
		t.Fatalf("cap-band heights %v vary by %d px (want <= 4 px)", metrics, maxH-minH)
	}
}

func assertCrossBalance(t *testing.T, closeM, splitM inkMetrics) {
	t.Helper()
	if closeM.inkW < 17 || closeM.inkW > 21 || closeM.inkH < 17 || closeM.inkH > 21 {
		t.Fatalf("Close ink=%dx%d px, want [17..21]x[17..21] px", closeM.inkW, closeM.inkH)
	}
	if closeM.inkW*100 >= splitM.inkW*85 {
		t.Fatalf("Close width %d px is not optically smaller than Split width %d px (<85%%)", closeM.inkW, splitM.inkW)
	}
}

func assertMassBalance(t *testing.T, leftMetrics, rightMetrics []inkMetrics) {
	t.Helper()
	minLeftLit := 1 << 30
	for _, m := range leftMetrics {
		minLeftLit = min(minLeftLit, m.litPixels)
	}
	for _, m := range rightMetrics {
		if m.litPixels > minLeftLit {
			t.Fatalf("right SF Symbol litPixels=%d exceeds minimum left glyph litPixels=%d", m.litPixels, minLeftLit)
		}
	}
}

func mustMeasureAction(t *testing.T, all []ui.AccessInfo, img image.Image, label string, scale int, matchY float32) inkMetrics {
	t.Helper()
	var bounds ui.Rect
	found := false
	for _, info := range all {
		if info.Name != label {
			continue
		}
		if matchY >= 0 && math.Abs(float64(info.Bounds.Y-matchY)) > 4 {
			continue
		}
		bounds, found = info.Bounds, true
		break
	}
	if !found {
		t.Fatalf("header action %q is missing", label)
	}
	m, ok := measureButtonInk(img, bounds, scale)
	if !ok {
		t.Fatalf("%q drew no ink inside %+v", label, bounds)
	}
	if paneHeaderAbsInt(m.leftMargin-m.rightMargin) > 2 || paneHeaderAbsInt(m.topMargin-m.bottomMargin) > 2 {
		t.Fatalf("%q not centered in %+v: margins L=%d R=%d T=%d B=%d",
			label, bounds, m.leftMargin, m.rightMargin, m.topMargin, m.bottomMargin)
	}
	return m
}

func paneHeaderAbsInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// measureButtonInk measures the 2D ink box, margins, and lit pixels inside a
// button relative to its top-left background corner.
func measureButtonInk(img image.Image, bounds ui.Rect, scale int) (inkMetrics, bool) {
	sc := float64(scale)
	x0 := int(math.Round(float64(bounds.X) * sc))
	y0 := int(math.Round(float64(bounds.Y) * sc))
	x1 := int(math.Round(float64(bounds.X+bounds.W) * sc))
	y1 := int(math.Round(float64(bounds.Y+bounds.H) * sc))
	if x1 <= x0 || y1 <= y0 || x1 > img.Bounds().Dx() || y1 > img.Bounds().Dy() {
		return inkMetrics{}, false
	}
	lum := func(x, y int) float64 {
		r, g, b, _ := img.At(x, y).RGBA()
		return 0.2126*float64(r>>8) + 0.7152*float64(g>>8) + 0.0722*float64(b>>8)
	}
	bg := lum(x0, y0)
	minX, minY, maxX, maxY := x1, y1, -1, -1
	lit := 0
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			if math.Abs(lum(x, y)-bg) <= 20 {
				continue
			}
			lit++
			minX, minY = min(minX, x), min(minY, y)
			maxX, maxY = max(maxX, x), max(maxY, y)
		}
	}
	if maxX < 0 {
		return inkMetrics{bounds: bounds}, false
	}
	return inkMetrics{
		inkW:         maxX - minX + 1,
		inkH:         maxY - minY + 1,
		leftMargin:   minX - x0,
		rightMargin:  (x1 - 1) - maxX,
		topMargin:    minY - y0,
		bottomMargin: (y1 - 1) - maxY,
		litPixels:    lit,
		bounds:       bounds,
	}, true
}

func saveActionStripSnapshot(t *testing.T, img image.Image, metrics []inkMetrics, name string, scale int) {
	t.Helper()
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" || len(metrics) == 0 {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	sc := float64(scale)
	minX, minY, maxX, maxY := img.Bounds().Max.X, img.Bounds().Max.Y, 0, 0
	for _, m := range metrics {
		minX = min(minX, int(math.Round(float64(m.bounds.X)*sc)))
		minY = min(minY, int(math.Round(float64(m.bounds.Y)*sc)))
		maxX = max(maxX, int(math.Round(float64(m.bounds.X+m.bounds.W)*sc)))
		maxY = max(maxY, int(math.Round(float64(m.bounds.Y+m.bounds.H)*sc)))
	}
	pad := 16 * scale
	cropRect := image.Rect(
		max(img.Bounds().Min.X, minX-pad),
		max(img.Bounds().Min.Y, minY-pad/2),
		min(img.Bounds().Max.X, maxX+pad),
		min(img.Bounds().Max.Y, maxY+pad/2),
	)
	const zoom = 3
	out := image.NewNRGBA(image.Rect(0, 0, cropRect.Dx()*zoom, cropRect.Dy()*zoom))
	for y := 0; y < cropRect.Dy(); y++ {
		for x := 0; x < cropRect.Dx(); x++ {
			c := img.At(cropRect.Min.X+x, cropRect.Min.Y+y)
			for dy := 0; dy < zoom; dy++ {
				for dx := 0; dx < zoom; dx++ {
					out.Set(x*zoom+dx, y*zoom+dy, c)
				}
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, out); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name+".png"), buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}
