//go:build !ios && !android

package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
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
		gotActive = a.mobileLiquidGlassActive(c)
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
	pv := a.agent.ensurePaneView(blk.ID)
	pv.pickerUI.modelPickerOpen = true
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
	pv.pickerUI.modelPickerOpen = false
	a.material = 0
	sampleFile := filepath.Join(proj.RootPath, "glass_check.go")
	if err := os.WriteFile(sampleFile, []byte("package main\nfunc glassOK() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.openFilePreviewFromBlock(blk.ID, proj.RootPath, filePreviewTarget{Path: sampleFile})
	tt.SetSize(820, 1180)
	tt.SetInsets(24, 0, 20, 0)
	a.compactNavA.compactSidebarOpen = true
	tt.Frame()
	tt.Advance(240 * time.Millisecond)
	tt.Frame()
	if !gotActive {
		t.Fatal("expected mobileLiquidGlassActive=true on iPad Medium Glass mode")
	}

	// Desktop platform never activates mobileLiquidGlassActive.
	desk := true
	a.compactNavB.platformDesktopOverride = &desk
	tt.Frame()
	if gotActive {
		t.Fatal("expected mobileLiquidGlassActive=false on desktop platform")
	}

	// Mobile Settings Appearance must expose the Classic / Glass style toggle.
	mob := false
	a.compactNavB.platformDesktopOverride = &mob
	a.settings.inWindowOpen = true
	a.settings.wasStacked = true
	a.settings.showCategories = false
	a.settings.selected = settingsCategoryIndex("appearance")
	a.settings.navigateSubpage("appearance_advanced")
	tt.SetSize(393, 852)
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()
	tt.Frame()
	if _, ok := tt.Find(a.msg().MaterialGlass()); !ok {
		t.Fatalf("expected Glass material option visible in mobile Settings Appearance, label=%q", a.msg().MaterialGlass())
	}
}
