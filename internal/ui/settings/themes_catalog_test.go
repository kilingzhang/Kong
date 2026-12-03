package settings

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
)

func TestBundledThemesAndCatalog(t *testing.T) {
	t.Parallel()
	themes, err := BundledThemes()
	if err != nil {
		t.Fatal(err)
	}
	if len(themes) < 2 {
		t.Fatalf("expected light and dark bundled themes, got %d", len(themes))
	}
	var tc ThemeCache
	def := prefs.DefaultThemePreferences()
	if th, ok := tc.FindTheme(def, "starlight-mist"); !ok || th.Appearance != "light" {
		t.Fatalf("expected starlight-mist built-in theme, ok=%v", ok)
	}
	light := tc.SortedForAppearance(def, false)
	if len(light) == 0 || light[0].ID != "starlight-mist" {
		t.Fatalf("expected starlight-mist first in light themes, got %+v", light)
	}
	dark := tc.SortedForAppearance(def, true)
	if len(dark) == 0 || dark[0].ID != "obsidian-dusk" {
		t.Fatalf("expected obsidian-dusk first in dark themes, got %+v", dark)
	}
}

func TestThemeCacheSelectionDeletionAndPalette(t *testing.T) {
	t.Parallel()
	var tc ThemeCache
	tp := prefs.DefaultThemePreferences()
	src, ok := tc.FindTheme(tp, "paper-harbor")
	if !ok {
		t.Fatal("missing paper-harbor")
	}
	custom := prefs.CloneTheme(src)
	custom.ID = "custom-unit"
	custom.Name = "Custom Unit"
	custom.Source.Background = "#102030"
	tp.Custom = append(tp.Custom, custom)
	SelectTheme(&tp, custom)
	if tp.LightID != custom.ID {
		t.Fatalf("LightID = %q, want %q", tp.LightID, custom.ID)
	}
	pal := tc.Palette(tp, nil, false, kit.Colors(false))
	if pal.Canvas == kit.Colors(false).Canvas {
		t.Fatal("expected custom theme canvas color override")
	}
	DeleteTheme(&tp, custom.ID)
	if tp.LightID != "starlight-mist" || len(tp.Custom) != 0 {
		t.Fatalf("DeleteTheme did not restore default light theme: %+v", tp)
	}
	if tp.DeletedIDs[custom.ID] <= 0 {
		t.Fatalf("DeleteTheme did not record tombstone for %q: %+v", custom.ID, tp.DeletedIDs)
	}
	if got := ThemeCSSColor(prefs.AppTheme{CSSVariables: map[string]string{"--super-bg": "rgb(17 34 51)"}}, "--super-bg", ui.Color{}); got != ui.Hex("#112233") {
		t.Fatalf("ThemeCSSColor mismatch: got %v", got)
	}
}
