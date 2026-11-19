package main

import (
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
)

// TestSidebarFooterIconRhythm guards the sidebar footer action row: one
// leftmost theme toggle and a right-aligned action cluster, all sharing one
// optical icon size inside 32pt pills with symmetric edge insets, so the row
// reads like a native macOS action bar instead of clustered glyphs.
func TestSidebarFooterIconRhythm(t *testing.T) {
	configs := []struct {
		name     string
		scheme   int
		material int
	}{
		{name: "light-classic", scheme: 1, material: 1},
		{name: "dark-glass", scheme: 2, material: 0},
	}

	for _, cfg := range configs {
		t.Run(cfg.name, func(t *testing.T) {
			h := newAgentTestHarness(t, nil)
			a := newApp()
			a.prefs.Interface.Language = "en"
			a.prefs.Interface.Scheme = cfg.scheme
			a.prefs.Interface.Material = cfg.material
			a.material = cfg.material
			a.motion = int(motionOff)
			a.prefs.Interface.Motion = int(motionOff)
			a.setTestAgentService(h.svc)
			a.agent.daemonLoaded = true

			tt := newTester(t, a)
			tt.SetSize(1100, 760)
			tt.SetScale(2)
			tt.SetDark(cfg.scheme == 2)
			tt.Frame()

			img := tt.Image()
			all := tt.AccessAll()
			labels := []string{"Toggle Appearance", "Open Usage", "Enter Creation Mode", "Open Settings"}
			metrics := make([]inkMetrics, 0, len(labels))
			for _, label := range labels {
				m := mustMeasureAction(t, all, img, label, 2, -1)
				metrics = append(metrics, m)
				t.Logf("%s %-18s: button=%.0fx%.0f at (%.0f,%.0f) ink=%dx%d (%.1fx%.1f DIP) margins L=%d R=%d T=%d B=%d lit=%d",
					cfg.name, label, m.bounds.W, m.bounds.H, m.bounds.X, m.bounds.Y,
					m.inkW, m.inkH, float64(m.inkW)/2, float64(m.inkH)/2,
					m.leftMargin, m.rightMargin, m.topMargin, m.bottomMargin, m.litPixels)
			}
			saveActionStripSnapshot(t, img, metrics, "sidebar-footer-"+cfg.name, 2)
			saveFooterFullFrame(t, img, "sidebar-footer-full-"+cfg.name+".png")

			toggle, usage, edit, settings := metrics[0], metrics[1], metrics[2], metrics[3]
			for i, m := range metrics {
				if m.bounds.W != 32 || m.bounds.H != 32 {
					t.Fatalf("%q pill=%.0fx%.0f, want 32x32", labels[i], m.bounds.W, m.bounds.H)
				}
				if math.Abs(float64(m.bounds.Y-toggle.bounds.Y)) > 0.01 {
					t.Fatalf("%q is not aligned with the row: y=%.2f vs %.2f", labels[i], m.bounds.Y, toggle.bounds.Y)
				}
			}
			// One aligned action cluster on the right with a 4pt gap.
			if pitch := edit.bounds.X - usage.bounds.X; math.Abs(float64(pitch-36)) > 0.01 {
				t.Fatalf("usage/edit pitch=%.2f, want 36", pitch)
			}
			if pitch := settings.bounds.X - edit.bounds.X; math.Abs(float64(pitch-36)) > 0.01 {
				t.Fatalf("right cluster pitch=%.2f, want 36", pitch)
			}
			// Symmetric 8pt inner inset inside the sidebar body, and 11pt of
			// air below the pills (5pt row padding + 6pt body padding).
			if got := toggle.bounds.X; math.Abs(float64(got-8)) > 1 {
				t.Fatalf("toggle left inset=%.2f, want 8", got)
			}
			if got := a.sidebarWidth - (settings.bounds.X + settings.bounds.W); math.Abs(float64(got-8)) > 1 {
				t.Fatalf("settings right inset=%.2f, want 8 (sidebar %.1f)", got, a.sidebarWidth)
			}
			if got := float32(760) - (toggle.bounds.Y + toggle.bounds.H); math.Abs(float64(got-11)) > 1 {
				t.Fatalf("row bottom air=%.2f, want 11", got)
			}
			// Optical glyph sizes: the theme, usage, Creation Mode wand, and settings
			// glyphs all sit in the same square optical band (~11-13 DIP).
			for i, m := range []inkMetrics{toggle, usage, edit, settings} {
				if m.inkH < 22 || m.inkH > 28 || m.inkW < 22 || m.inkW > 28 {
					t.Fatalf("%q ink=%dx%d px, want [22..28] square", []string{"toggle", "usage", "edit", "settings"}[i], m.inkW, m.inkH)
				}
			}
			for _, m := range []inkMetrics{toggle, usage, edit, settings} {
				if diff := absInt(toggle.inkH - m.inkH); diff > 3 {
					t.Fatalf("footer glyph ink heights differ by %d px (want <= 3)", diff)
				}
			}

			// Hovering paints the 32pt pill without moving or resizing the row.
			cx, cy := edit.bounds.X+edit.bounds.W/2, edit.bounds.Y+edit.bounds.H/2
			tt.Move(cx, cy)
			tt.Frame()
			hoverImg := tt.Image()
			hoverAll := tt.AccessAll()
			hoverEdit := mustMeasureAction(t, hoverAll, hoverImg, "Enter Creation Mode", 2, -1)
			if hoverEdit.bounds != edit.bounds {
				t.Fatalf("hover moved the button: %+v -> %+v", edit.bounds, hoverEdit.bounds)
			}
			pill := rgbaAt(hoverImg, int(edit.bounds.X*2)+2, int(cy*2))
			rowBg := rgbaAt(hoverImg, int(edit.bounds.X*2)-6, int(cy*2))
			if pill == rowBg {
				t.Fatalf("hover pill background is unchanged: %v", pill)
			}
			saveActionStripSnapshot(t, hoverImg, metrics, "sidebar-footer-hover-"+cfg.name, 2)

			// The transient update pill joins the same 32pt cluster at the same pitch.
			tt.Move(140, 400)
			a.updater.phase = updatePhaseAvailable
			a.updater.availableVersion = "0.2.3"
			tt.Frame()
			updImg := tt.Image()
			updBtn, ok := tt.AccessByRole(ui.RoleButton, "Kong 0.2.3 available — Click to download")
			if !ok {
				t.Fatal("missing sidebar update pill")
			}
			upd := inkMetrics{bounds: updBtn.Bounds}
			if upd.bounds.W != 32 || upd.bounds.H != 32 || upd.bounds.Y != edit.bounds.Y {
				t.Fatalf("update pill=%+v, want 32x32 aligned at y=%.0f", upd.bounds, edit.bounds.Y)
			}
			if pitch := usage.bounds.X - upd.bounds.X; math.Abs(float64(pitch-36)) > 0.01 {
				t.Fatalf("update/usage pitch=%.2f, want 36", pitch)
			}
			saveFooterFullFrame(t, updImg, "sidebar-footer-update-full-"+cfg.name+".png")
			upd.inkW, upd.inkH = measureTintedInk(upd.bounds, updImg, 2)
			if upd.inkW < 22 || upd.inkW > 32 || upd.inkH < 22 || upd.inkH > 32 {
				t.Fatalf("update glyph ink=%dx%d px, want [22..32] square", upd.inkW, upd.inkH)
			}
			saveActionStripSnapshot(t, updImg, []inkMetrics{upd, usage, edit, settings}, "sidebar-footer-update-"+cfg.name, 2)
		})
	}
}

func rgbaAt(img image.Image, x, y int) [4]uint32 {
	r, g, b, a := img.At(x, y).RGBA()
	return [4]uint32{r, g, b, a}
}

// measureTintedInk measures glyph ink inside a pill that paints its own
// background, sampling the unlit fill from the button's top edge.
func measureTintedInk(bounds ui.Rect, img image.Image, scale int) (int, int) {
	sc := float64(scale)
	x0 := int(math.Round(float64(bounds.X) * sc))
	y0 := int(math.Round(float64(bounds.Y) * sc))
	x1 := int(math.Round(float64(bounds.X+bounds.W) * sc))
	y1 := int(math.Round(float64(bounds.Y+bounds.H) * sc))
	lum := func(x, y int) float64 {
		r, g, b, _ := img.At(x, y).RGBA()
		return 0.2126*float64(r>>8) + 0.7152*float64(g>>8) + 0.0722*float64(b>>8)
	}
	bg := lum((x0+x1)/2, y0+3)
	minX, minY, maxX, maxY := x1, y1, -1, -1
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			if math.Abs(lum(x, y)-bg) <= 20 {
				continue
			}
			minX, minY = min(minX, x), min(minY, y)
			maxX, maxY = max(maxX, x), max(maxY, y)
		}
	}
	if maxX < 0 {
		return 0, 0
	}
	return maxX - minX + 1, maxY - minY + 1
}

func saveFooterFullFrame(t *testing.T, img image.Image, name string) {
	t.Helper()
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}
