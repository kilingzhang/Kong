//go:build !ios && !android

package main

import (
	"image/color"
	settingsui "kong/internal/ui/settings"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

func TestMobileLiquidGlassMaterialAndFallbacks(t *testing.T) {
	a, _, proj, _, blk, _ := newMobileAdaptiveTestApp(t, false)
	a.material = 0 // Glass
	a.prefs.Interface.Material = 0

	// 1. Mobile phone Glass mode activates mobileLiquidGlassActive, while
	// ReduceTransparency, HighContrast, Classic, and Desktop disable it.
	var gotActive bool
	tt := ui.NewTesterWith(func(c *ui.Context) {
		a.view(c)
		gotActive = kit.MobileLiquidGlassActive(c, a.wsCtrl().IsDesktopPlatform(), a.material == 0)
	}, 393, 852, ui.TesterOptions{
		Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true},
		Dark:        true,
	})
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()
	tt.Frame()
	if !gotActive {
		t.Fatal("expected mobileLiquidGlassActive=true on mobile Glass mode")
	}

	// Open mobile bottom sheet with Liquid Glass active and verify clean render.
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	pv.PickerUI.ModelPickerOpen = true
	tt.Frame()
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleDialog, a.msg().AgentModelPickerLabel()); !ok {
		t.Fatal("expected Model Picker bottom sheet open in mobile Glass mode")
	}

	// ReduceTransparency forces opaque fallback.
	tt.SetPreferences(ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true, ReduceTransparency: true})
	tt.Frame()
	if gotActive {
		t.Fatal("expected mobileLiquidGlassActive=false under ReduceTransparency")
	}

	// HighContrast forces opaque fallback.
	tt.SetPreferences(ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true, HighContrast: true})
	tt.Frame()
	if gotActive {
		t.Fatal("expected mobileLiquidGlassActive=false under HighContrast")
	}

	// Classic material forces opaque fallback.
	tt.SetPreferences(ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true})
	a.material = 1
	tt.Frame()
	if gotActive {
		t.Fatal("expected mobileLiquidGlassActive=false under Classic material")
	}

	// Re-enable Glass and exercise iPad overlay drawer + Slide-Over Inspector.
	pv.PickerUI.ModelPickerOpen = false
	a.material = 0
	sampleFile := filepath.Join(proj.RootPath, "glass_check.go")
	if err := os.WriteFile(sampleFile, []byte("package main\nfunc glassOK() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.explorer().OpenFilePreviewFromBlock(blk.ID, proj.RootPath, kit.FilePreviewTarget{Path: sampleFile})
	tt.SetSize(820, 1180)
	tt.SetInsets(24, 0, 20, 0)
	a.wsCtrl().NavA.CompactSidebarOpen = true
	tt.Frame()
	tt.Advance(240 * time.Millisecond)
	tt.Frame()
	if !gotActive {
		t.Fatal("expected mobileLiquidGlassActive=true on iPad Medium Glass mode")
	}

	// Desktop platform never activates mobileLiquidGlassActive.
	desk := true
	a.wsCtrl().NavB.PlatformDesktopOverride = &desk
	tt.Frame()
	if gotActive {
		t.Fatal("expected mobileLiquidGlassActive=false on desktop platform")
	}

	// Mobile Settings Appearance must expose the Classic / Glass style toggle.
	mob := false
	a.wsCtrl().NavB.PlatformDesktopOverride = &mob
	a.settings.Window.InWindowOpen = true
	a.settings.Nav.WasStacked = true
	a.settings.Nav.ShowCategories = false
	a.settings.Nav.Selected = settingsui.CategoryIndex("appearance")
	a.settings.NavigateSubpage("appearance_advanced")
	tt.SetSize(393, 852)
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()
	tt.Frame()
	if _, ok := tt.Find(a.msg().MaterialGlass()); !ok {
		t.Fatalf("expected Glass material option visible in mobile Settings Appearance, label=%q", a.msg().MaterialGlass())
	}
}

func TestMobileSafeAreaMatchesCanvasWithoutBottomSeam(t *testing.T) {
	renderDir := os.Getenv("KONG_RENDER_DIR")
	rgbDiff := func(a, b color.RGBA) int {
		abs := func(v int) int {
			if v < 0 {
				return -v
			}
			return v
		}
		return max(abs(int(a.R)-int(b.R)), max(abs(int(a.G)-int(b.G)), abs(int(a.B)-int(b.B))))
	}
	sample := func(tt *ui.Tester, x, y int) color.RGBA {
		return color.RGBAModel.Convert(tt.Image().At(x, y)).(color.RGBA)
	}

	for _, tc := range []struct {
		name   string
		scheme int
		dark   bool
	}{
		{name: "light", scheme: 1, dark: false},
		{name: "dark", scheme: 2, dark: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, _, _, _, _, _ := newMobileAdaptiveTestApp(t, false)
			a.material = 0
			a.prefs.Interface.Material = 0
			a.prefs.Interface.GlassPanes = true
			a.prefs.Interface.Tint = true
			a.prefs.Interface.Scheme = tc.scheme

			prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
			tt := ui.NewTesterWith(a.view, 393, 852, ui.TesterOptions{Preferences: prefs, Dark: tc.dark})
			tt.SetInsets(59, 0, 34, 0)

			wantCanvas := a.themePalette(tc.dark, kit.Colors(tc.dark)).Canvas
			wantRGBA := color.RGBA{R: wantCanvas.R, G: wantCanvas.G, B: wantCanvas.B, A: 255}

			for _, viewCase := range []struct {
				name       string
				onSessList bool
			}{
				{name: "session-list", onSessList: true},
				{name: "chat-thread", onSessList: false},
			} {
				a.wsCtrl().NavA.PhoneOnSessionList = viewCase.onSessList
				a.wsCtrl().NavA.PhoneRootSkipAnim = true
				tt.Frame()
				tt.Frame()
				saveMobileRenderPNG(t, renderDir, "mobile-safe-area-"+tc.name+"-"+viewCase.name, tt)

				topSafe := sample(tt, 8, 10)
				botSafe := sample(tt, 8, 852-10)
				botSafeMid := sample(tt, 196, 852-10)
				aboveBotLeft := sample(tt, 8, 852-36)
				aboveBotMid := sample(tt, 196, 852-36)

				if d := rgbDiff(topSafe, wantRGBA); d > 2 {
					t.Fatalf("%s/%s: top safe area %v diverged from canvas %v (diff=%d)", tc.name, viewCase.name, topSafe, wantRGBA, d)
				}
				if d := rgbDiff(botSafe, wantRGBA); d > 2 {
					t.Fatalf("%s/%s: bottom safe area %v diverged from canvas %v (diff=%d)", tc.name, viewCase.name, botSafe, wantRGBA, d)
				}
				if d := rgbDiff(aboveBotLeft, botSafe); d > 2 {
					t.Fatalf("%s/%s: visible seam across bottom safe-area edge: above=%v below=%v (diff=%d)", tc.name, viewCase.name, aboveBotLeft, botSafe, d)
				}
				if d := rgbDiff(aboveBotMid, botSafeMid); d > 3 {
					t.Fatalf("%s/%s: clipped composer shadow seam across bottom safe-area edge: above=%v below=%v (diff=%d)", tc.name, viewCase.name, aboveBotMid, botSafeMid, d)
				}
			}
		})
	}
}
