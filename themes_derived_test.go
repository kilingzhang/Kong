package main

import (
	"encoding/json"
	"fmt"
	"github.com/egoist/mygo/ui"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	settingsui "kong/internal/ui/settings"
	"math"
	"strings"
	"testing"
)

func TestEditedThemeDerivedColorsAndDraftIsolation(t *testing.T) {
	t.Parallel()
	a := newApp()
	a.prefs.Themes = prefs.DefaultThemePreferences()
	original, ok := a.findTheme("sample-light")
	if !ok {
		t.Fatal("missing original")
	}
	original.ID = "custom-existing"
	a.prefs.Themes.Custom = []prefs.AppTheme{prefs.CloneTheme(original)}
	before, _ := json.Marshal(a.prefs.Themes)
	a.settings.ThemeEditor.Draft = prefs.CloneTheme(a.prefs.Themes.Custom[0])
	a.settings.ThemeEditor.Original = prefs.CloneTheme(a.settings.ThemeEditor.Draft)
	a.settings.ThemeEditor.SyncColors()
	for index, hex := range map[int]string{0: "#112233", 1: "#ddeeff", 2: "#445566", 4: "#123456", 6: "#ff0000", 21: "#999999"} {
		a.settings.ThemeEditor.ColorText[index] = hex
		a.settings.ThemeColorChanged(index)
	}
	draft := a.settings.ThemeEditor.Draft
	if len(draft.Semantic) != 73 || len(draft.CSSVariables) != 73 || len(draft.DisplayP3Variables) != 73 || len(draft.Source.DisplayP3) != 7 || len(draft.Palette) != 256 {
		t.Fatal("derived schema incomplete")
	}
	for _, pair := range [][2]string{
		{"background", "--super-bg"},
		{"content", "--super-text"},
		{"accent", "--super-accent"},
		{"selection", "--super-selection"},
		{"terminalAnsi0", "--super-tt-0"},
	} {
		if _, ok := draft.Semantic[pair[0]]; !ok {
			t.Fatal(pair[0])
		}
		if draft.DisplayP3Variables[pair[1]] == "" {
			t.Fatal(pair[1])
		}
	}
	if got := themeCSSColor(draft, "--super-bg", ui.Color{}); got != ui.Hex("#112233") {
		t.Fatal(got)
	}
	if got := themeCSSColor(draft, "--super-text", ui.Color{}); got != ui.Hex("#ddeeff") {
		t.Fatal(got)
	}
	if got := themeCSSColor(draft, "--super-tt-0", ui.Color{}); got != ui.Hex("#ff0000") {
		t.Fatal(got)
	}
	if draft.Semantic["terminalAnsi0"].Red != 1 || draft.Semantic["terminalAnsi0"].Green != 0 {
		t.Fatal("stale semantic ANSI")
	}
	after, _ := json.Marshal(a.prefs.Themes)
	if string(before) != string(after) {
		t.Fatal("draft mutation leaked into preferences before Save")
	}
	originalJSON, _ := json.Marshal(a.settings.ThemeEditor.Original)
	prefsJSON, _ := json.Marshal(a.prefs.Themes.Custom[0])
	if string(originalJSON) != string(prefsJSON) {
		t.Fatal("original changed")
	}
	a.settings.ThemeEditor.Draft = prefs.CloneTheme(a.settings.ThemeEditor.Original)
	a.settings.ThemeEditor.SyncColors()
	after, _ = json.Marshal(a.prefs.Themes)
	if string(before) != string(after) {
		t.Fatal("discarding draft changed preferences")
	}
	a.prefs.Themes.Custom[0] = draft
	a.prefs.Themes.LightID = draft.ID
	applied := a.themePalette(false, kit.Colors(false))
	if applied.Selection != ui.Hex("#123456") {
		t.Fatal("edited selection color did not reach application text selection")
	}

}
func TestManualPaletteRetainsExtendedColors(t *testing.T) {
	t.Parallel()
	a := newApp()
	theme, _ := a.findTheme("sample-light")
	a.settings.ThemeEditor.Draft = prefs.CloneTheme(theme)
	a.settings.ThemeEditor.Draft.Source.PaletteGenerate = false
	a.settings.ThemeEditor.SyncColors()
	extended := a.settings.ThemeEditor.Draft.Palette[100]
	a.settings.ThemeEditor.ColorText[6] = "#abcdef"
	a.settings.ThemeColorChanged(6)
	if a.settings.ThemeEditor.Draft.Palette[100] != extended {
		t.Fatal("disabled generation changed extended colors")
	}
	c := a.settings.ThemeEditor.Draft.Palette[0]
	if math.Abs(c.Red-float64(0xab)/255) > .000001 {
		t.Fatal("standard ANSI palette was stale")
	}
}
func TestImportedThemeDerivedColorsAndP3Conversion(t *testing.T) {
	t.Parallel()
	theme, err := importGhosttyTheme("test.conf", []byte("background=#ff0000\nforeground=#ffffff\npalette=255=#123456"))
	if err != nil {
		t.Fatal(err)
	}
	if len(theme.Semantic) != 73 || len(theme.CSSVariables) != 73 || len(theme.Palette) != 256 {
		t.Fatal("import left incomplete derived values")
	}
	p3 := theme.DisplayP3Variables["--super-bg"]
	var r, g, b float64
	if _, err := fmt.Sscanf(p3, "color(display-p3 %f %f %f)", &r, &g, &b); err != nil {
		t.Fatal(err)
	}
	if r == 1 && g == 0 && b == 0 {
		t.Fatal("sRGB components mislabeled as P3")
	}
	decode := func(v float64) float64 {
		if v <= .04045 {
			return v / 12.92
		}
		return math.Pow((v+.055)/1.055, 2.4)
	}
	lr, lg, lb := decode(r), decode(g), decode(b)
	if math.Abs(1.2249401*lr-.2249404*lg-1) > .00001 || math.Abs(-.0420569*lr+1.0420571*lg) > .00001 || math.Abs(-.0196376*lr-.0786361*lg+1.0982735*lb) > .00001 {
		t.Fatal("P3 roundtrip changed source color")
	}
	for _, input := range []string{"palette=300=#ffffff", "background=not-a-color", "font-size=12"} {
		if _, err := importGhosttyTheme("bad", []byte(input)); err == nil {
			t.Fatal("invalid import silently accepted")
		}
	}
	if !strings.Contains(settingsui.ThemeP3CSS(ui.RGBA(255, 0, 0, .5)), " / ") {
		t.Fatal("P3 alpha lost")
	}
}
