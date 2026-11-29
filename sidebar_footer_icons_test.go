package main

import (
	"image"
	"image/png"
	shellui "kong/internal/ui/shell"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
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
			a.motion = int(kit.MotionOff)
			a.prefs.Interface.Motion = int(kit.MotionOff)
			a.setTestAgentService(h.svc)
			a.chatCtrl().State.ProviderStat.DaemonLoaded = true

			tt := newTester(t, a)
			tt.SetSize(1100, 760)
			tt.SetScale(2)
			tt.SetDark(cfg.scheme == 2)
			tt.Frame()

			img := tt.Image()
			all := tt.AccessAll()
			if _, ok := tt.AccessByRole(ui.RoleButton, "Enter Creation Mode"); ok {
				t.Fatal("sidebar footer Creation Mode button should be hidden")
			}
			labels := []string{"Toggle Appearance", "Send Feedback", "Open Usage", "Open Settings"}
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

			toggle, feedback, usage, settings := metrics[0], metrics[1], metrics[2], metrics[3]
			for i, m := range metrics {
				if m.bounds.W != 32 || m.bounds.H != 32 {
					t.Fatalf("%q pill=%.0fx%.0f, want 32x32", labels[i], m.bounds.W, m.bounds.H)
				}
				if math.Abs(float64(m.bounds.Y-toggle.bounds.Y)) > 0.01 {
					t.Fatalf("%q is not aligned with the row: y=%.2f vs %.2f", labels[i], m.bounds.Y, toggle.bounds.Y)
				}
			}
			// One aligned action cluster on the right with a 4pt gap (36pt pitch).
			if pitch := usage.bounds.X - feedback.bounds.X; math.Abs(float64(pitch-36)) > 0.01 {
				t.Fatalf("right cluster feedback->usage pitch=%.2f, want 36", pitch)
			}
			if pitch := settings.bounds.X - usage.bounds.X; math.Abs(float64(pitch-36)) > 0.01 {
				t.Fatalf("right cluster usage->settings pitch=%.2f, want 36", pitch)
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
			// Optical glyph sizes: the theme, usage, feedback, and settings glyphs all
			// sit in the same square optical band (~11-13 DIP).
			for i, m := range metrics {
				if m.inkH < 22 || m.inkH > 28 || m.inkW < 22 || m.inkW > 28 {
					t.Fatalf("%q ink=%dx%d px, want [22..28] square", labels[i], m.inkW, m.inkH)
				}
			}
			for _, m := range metrics {
				if diff := int(math.Abs(float64(toggle.inkH - m.inkH))); diff > 3 {
					t.Fatalf("footer glyph ink heights differ by %d px (want <= 3)", diff)
				}
			}

			// Hovering paints the 32pt pill without moving or resizing the row.
			cx, cy := usage.bounds.X+usage.bounds.W/2, usage.bounds.Y+usage.bounds.H/2
			tt.Move(cx, cy)
			tt.Frame()
			hoverImg := tt.Image()
			hoverAll := tt.AccessAll()
			hoverUsage := mustMeasureAction(t, hoverAll, hoverImg, "Open Usage", 2, -1)
			if hoverUsage.bounds != usage.bounds {
				t.Fatalf("hover moved the button: %+v -> %+v", usage.bounds, hoverUsage.bounds)
			}
			pill := rgbaAt(hoverImg, int(usage.bounds.X*2)+2, int(cy*2))
			rowBg := rgbaAt(hoverImg, int(usage.bounds.X*2)-6, int(cy*2))
			if pill == rowBg {
				t.Fatalf("hover pill background is unchanged: %v", pill)
			}
			saveActionStripSnapshot(t, hoverImg, metrics, "sidebar-footer-hover-"+cfg.name, 2)

			// The transient update pill joins the same 32pt cluster at the same pitch.
			tt.Move(140, 400)
			a.shell().Updater.Phase = shellui.UpdatePhaseAvailable
			a.shell().Updater.AvailableVersion = "0.2.3"
			tt.Frame()
			updImg := tt.Image()
			updBtn, ok := tt.AccessByRole(ui.RoleButton, "Kong 0.2.3 available — Click to download")
			if !ok {
				t.Fatal("missing sidebar update pill")
			}
			upd := inkMetrics{bounds: updBtn.Bounds}
			if upd.bounds.W != 32 || upd.bounds.H != 32 || upd.bounds.Y != usage.bounds.Y {
				t.Fatalf("update pill=%+v, want 32x32 aligned at y=%.0f", upd.bounds, usage.bounds.Y)
			}
			if pitch := feedback.bounds.X - upd.bounds.X; math.Abs(float64(pitch-36)) > 0.01 {
				t.Fatalf("update/feedback pitch=%.2f, want 36", pitch)
			}
			saveFooterFullFrame(t, updImg, "sidebar-footer-update-full-"+cfg.name+".png")
			upd.inkW, upd.inkH = measureTintedInk(upd.bounds, updImg, 2)
			if upd.inkW < 22 || upd.inkW > 32 || upd.inkH < 22 || upd.inkH > 32 {
				t.Fatalf("update glyph ink=%dx%d px, want [22..32] square", upd.inkW, upd.inkH)
			}
			saveActionStripSnapshot(t, updImg, []inkMetrics{upd, feedback, usage, settings}, "sidebar-footer-update-"+cfg.name, 2)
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

// TestSettingsFallbackSVGIsContinuousGear guards the non-macOS fallback SVG
// for settingsIcon (used on Windows/Linux where SF Symbols are unavailable):
// it must draw a continuous 8-tooth outlined gear at the same optical size as
// macOS gearshape, rather than a disconnected sunburst/starburst.
func TestSettingsFallbackSVGIsContinuousGear(t *testing.T) {
	if kit.SettingsIcon.SVG == nil {
		t.Fatal("settingsIcon.svg fallback is nil")
	}
	view := func(c *ui.Context) {
		ui.Box(c).Size(32, 32).Center().Background(ui.RGB(255, 255, 255)).Children(func() {
			ui.Image(c, kit.SettingsIcon.SVG).Size(kit.UIIconSize, kit.UIIconSize).TextColor(ui.RGB(0, 0, 0))
		})
	}
	tt := ui.NewTester(view, 32, 32)
	tt.SetScale(2)
	tt.Frame()
	img := tt.Image()
	saveFooterFullFrame(t, img, "settings-fallback-svg.png")

	minX, minY, maxX, maxY := 64, 64, -1, -1
	isLit := func(x, y int) bool {
		r, g, b, _ := img.At(x, y).RGBA()
		lum := (0.2126*float64(r>>8) + 0.7152*float64(g>>8) + 0.0722*float64(b>>8))
		return lum < 220
	}
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			if isLit(x, y) {
				minX, minY = min(minX, x), min(minY, y)
				maxX, maxY = max(maxX, x), max(maxY, y)
			}
		}
	}
	if maxX < 0 {
		t.Fatal("settingsIcon.svg rendered no pixels")
	}
	inkW, inkH := maxX-minX+1, maxY-minY+1
	t.Logf("settings fallback ink=%dx%d px (%.1fx%.1f DIP)", inkW, inkH, float64(inkW)/2, float64(inkH)/2)
	if inkW < 24 || inkW > 28 || inkH < 24 || inkH > 28 {
		t.Fatalf("settings fallback ink=%dx%d px, want [24..28] square matching macOS gearshape", inkW, inkH)
	}
	if isLit(32, 32) {
		t.Fatal("settings fallback center (32,32) is lit; want hollow center ring")
	}
	// Every valley bisector between teeth (22.5deg + k*45deg) must cross the
	// continuous outer gear perimeter in [7..12] px from center.
	for k := range 8 {
		rad := (22.5 + float64(k)*45.0) * math.Pi / 180.0
		hit := false
		for r := 7.0; r <= 12.0; r += 0.5 {
			x := int(math.Round(32.0 + r*math.Cos(rad)))
			y := int(math.Round(32.0 + r*math.Sin(rad)))
			if isLit(x, y) {
				hit = true
				break
			}
		}
		if !hit {
			t.Fatalf("missing continuous gear valley at angle %.1f deg (fallback looks disconnected like a starburst)", 22.5+float64(k)*45.0)
		}
	}
}
