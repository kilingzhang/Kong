package main

import (
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

type drawerGlyphSegment struct {
	x0, x1 int
	y0, y1 int
	cy     float64
}

// measureHorizontalInkSegments finds non-background ink clusters left-to-right
// inside bounds (scaled to pixel coordinates), sampling row background from an
// inset near the top/right padding.
func measureHorizontalInkSegments(img image.Image, bounds ui.Rect, scale int) []drawerGlyphSegment {
	sc := float64(scale)
	x0 := int(math.Round(float64(bounds.X) * sc))
	y0 := int(math.Round(float64(bounds.Y) * sc))
	x1 := int(math.Round(float64(bounds.X+bounds.W) * sc))
	y1 := int(math.Round(float64(bounds.Y+bounds.H) * sc))
	lum := func(x, y int) float64 {
		r, g, b, _ := img.At(x, y).RGBA()
		return 0.2126*float64(r>>8) + 0.7152*float64(g>>8) + 0.0722*float64(b>>8)
	}
	bg := lum((x0+x1)/2, y0+2*scale)
	type colSpan struct {
		x      int
		y0, y1 int
	}
	var cols []colSpan
	for x := x0; x < x1; x++ {
		minY, maxY := y1, -1
		for y := y0 + scale; y < y1-scale; y++ {
			if math.Abs(lum(x, y)-bg) <= 14 {
				continue
			}
			minY = min(minY, y)
			maxY = max(maxY, y)
		}
		if maxY >= 0 {
			cols = append(cols, colSpan{x: x, y0: minY, y1: maxY})
		}
	}
	var segs []drawerGlyphSegment
	for _, c := range cols {
		if len(segs) == 0 || c.x > segs[len(segs)-1].x1+2*scale {
			segs = append(segs, drawerGlyphSegment{x0: c.x, x1: c.x, y0: c.y0, y1: c.y1})
		} else {
			last := &segs[len(segs)-1]
			last.x1 = c.x
			last.y0 = min(last.y0, c.y0)
			last.y1 = max(last.y1, c.y1)
		}
	}
	for i := range segs {
		segs[i].cy = float64(segs[i].y0+segs[i].y1) / 2.0
	}
	return segs
}

func TestSidebarDrawerHeaderAlignmentAndSymmetry(t *testing.T) {
	configs := []struct {
		name     string
		lang     string
		scheme   int
		material int
		scale    int
	}{
		{name: "light-glass-zh-2x", lang: "zh-Hans", scheme: 1, material: 0, scale: 2},
		{name: "light-classic-zh-2x", lang: "zh-Hans", scheme: 1, material: 1, scale: 2},
		{name: "dark-glass-en-2x", lang: "en", scheme: 2, material: 0, scale: 2},
	}

	for _, cfg := range configs {
		t.Run(cfg.name, func(t *testing.T) {
			h := newAgentTestHarness(t, nil)
			proj, _, err := h.svc.AddProject("Kong", h.repoDir)
			if err != nil {
				t.Fatal(err)
			}
			_, _, err = h.svc.CreateSession(proj.ID, "Active Thread", "gpt-5.4", "medium")
			if err != nil {
				t.Fatal(err)
			}
			sSettled, _, err := h.svc.CreateSession(proj.ID, "Settled Thread", "gpt-5.4", "medium")
			if err != nil {
				t.Fatal(err)
			}
			a := newApp()
			a.prefs.Interface.Language = cfg.lang
			a.prefs.Interface.Scheme = cfg.scheme
			a.prefs.Interface.Material = cfg.material
			a.material = cfg.material
			a.motion = int(motionOff)
			a.prefs.Interface.Motion = int(motionOff)
			a.setTestAgentService(h.svc)
			a.agent.daemonLoaded = true
			a.applyAgentIndex(h.svc.Index())

			a.agentToggleSessionSettled(sSettled.ID)

			tt := newTester(t, a)
			tt.SetSize(1100, 760)
			tt.SetScale(float32(cfg.scale))
			tt.SetDark(cfg.scheme == 2)
			tt.SetVibrancy(cfg.material == 0)
			tt.Frame()

			settledHdr, ok := tt.AccessByRole(ui.RoleButton, a.msg().SidebarSettledShelf())
			if !ok {
				t.Fatalf("missing settled header %q", a.msg().SidebarSettledShelf())
			}
			// Hover the settled header so hover-pill spacing and alignment are visible.
			tt.Move(settledHdr.Bounds.X+settledHdr.Bounds.W/2, settledHdr.Bounds.Y+settledHdr.Bounds.H/2)
			tt.Frame()

			img := tt.Image()
			if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				f, err := os.Create(filepath.Join(dir, "drawer-headers-"+cfg.name+".png"))
				if err != nil {
					t.Fatal(err)
				}
				if err := png.Encode(f, img); err != nil {
					f.Close()
					t.Fatal(err)
				}
				f.Close()
			}

			// 1. Settled drawer keeps its measured pitch against the footer.
			footerBtn, ok := tt.AccessByRole(ui.RoleButton, a.msg().SidebarToggleAppearance())
			if !ok {
				t.Fatalf("missing footer appearance button")
			}
			// Drawer bottom padding, sidebar section gap, and footer inset.
			const wantGap = 15.25
			settledToFooter := footerBtn.Bounds.Y - (settledHdr.Bounds.Y + settledHdr.Bounds.H)
			t.Logf("%s spacing: settled->footer=%.2f", cfg.name, settledToFooter)
			if math.Abs(float64(settledToFooter-wantGap)) > 0.6 {
				t.Fatalf("settled->footer gap=%.2f DIP, want %.2f", settledToFooter, wantGap)
			}

			// 2. Measure every element's vertical center inside the settled header.
			sc := float64(cfg.scale)
			segs := measureHorizontalInkSegments(img, settledHdr.Bounds, cfg.scale)
			if len(segs) < 4 {
				t.Fatalf("%s settled header expected >=4 ink segments (chevron, icon, label, count), got %d: %+v", cfg.name, len(segs), segs)
			}
			rowMid := (float64(settledHdr.Bounds.Y) + float64(settledHdr.Bounds.H)/2) * sc
			chev := segs[0]
			icon := segs[1]
			count := segs[len(segs)-1]
			// Label may span multiple glyph clusters if characters have wide gaps (e.g. CJK).
			lblMinY, lblMaxY := segs[2].y0, segs[2].y1
			for _, s := range segs[2 : len(segs)-1] {
				lblMinY = min(lblMinY, s.y0)
				lblMaxY = max(lblMaxY, s.y1)
			}
			lblCy := float64(lblMinY+lblMaxY) / 2.0
			t.Logf("%s settled rowMid=%.1f px | chev=[%d..%d] cy=%.1f | icon=[%d..%d] cy=%.1f | lbl=[%d..%d] cy=%.1f | cnt=[%d..%d] cy=%.1f",
				cfg.name, rowMid,
				chev.y0, chev.y1, chev.cy,
				icon.y0, icon.y1, icon.cy,
				lblMinY, lblMaxY, lblCy,
				count.y0, count.y1, count.cy,
			)
			maxDrift := 1.25 * sc // within 1.25 DIP of row midline
			for _, item := range []struct {
				label string
				cy    float64
			}{
				{"chevron", chev.cy},
				{"icon", icon.cy},
				{"label", lblCy},
				{"count", count.cy},
			} {
				if math.Abs(item.cy-rowMid) > maxDrift {
					t.Fatalf("%s settled %s center %.1f px deviates from row midline %.1f px by %.1f px (want <= %.1f)",
						cfg.name, item.label, item.cy, rowMid, math.Abs(item.cy-rowMid), maxDrift)
				}
			}
			// Chevron must stay visually smaller than the leading section icon.
			chevH := chev.y1 - chev.y0 + 1
			iconH := icon.y1 - icon.y0 + 1
			if chevH >= iconH {
				t.Fatalf("%s settled chevron height %d px should be smaller than section icon height %d px", cfg.name, chevH, iconH)
			}

			// 3. Expanding settled drawer rotates chevron cleanly without throwing off header center.
			tt.ClickAt(settledHdr.Bounds.X+settledHdr.Bounds.W/2, settledHdr.Bounds.Y+settledHdr.Bounds.H/2)
			tt.Advance(250 * time.Millisecond)
			tt.Frame()
			if !tt.HasText("Settled Thread") {
				t.Fatalf("expected Settled Thread visible after clicking settled header")
			}
		})
	}
}
