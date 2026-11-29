package main

import (
	"github.com/egoist/mygo/ui"
	"image/png"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	"os"
	"path/filepath"
	"testing"
)

func TestBundledThemesSchema(t *testing.T) {
	t.Parallel()
	themes, err := bundledThemes()
	if err != nil {
		t.Fatal(err)
	}
	if len(themes) < 2 {
		t.Fatalf("expected bundled light and dark themes, got %d", len(themes))
	}
	seen := map[string]prefs.AppTheme{}
	appearances := map[string]int{}
	for _, theme := range themes {
		if theme.ID == "" {
			t.Fatalf("empty theme ID in %+v", theme.Name)
		}
		if _, dup := seen[theme.ID]; dup {
			t.Fatalf("duplicate theme ID %q", theme.ID)
		}
		seen[theme.ID] = theme
		if len(theme.Palette) != 256 || len(theme.Source.ANSI) != 16 || len(theme.Semantic) != 73 {
			t.Fatalf("invalid schema for %s", theme.ID)
		}
		if len(theme.CSSVariables) != 73 || len(theme.DisplayP3Variables) != 73 {
			t.Fatalf("missing color variables for %s", theme.ID)
		}
		if theme.Appearance != "dark" && theme.Appearance != "light" {
			t.Fatalf("unexpected appearance %q for %s", theme.Appearance, theme.ID)
		}
		appearances[theme.Appearance]++
	}
	if appearances["dark"] == 0 || appearances["light"] == 0 {
		t.Fatalf("expected both dark and light bundled themes, got %v", appearances)
	}
	defs := prefs.DefaultThemePreferences()
	if th, ok := seen[defs.DarkID]; !ok || th.Appearance != "dark" {
		t.Fatalf("default dark theme %q missing or not dark: ok=%v", defs.DarkID, ok)
	}
	if th, ok := seen[defs.LightID]; !ok || th.Appearance != "light" {
		t.Fatalf("default light theme %q missing or not light: ok=%v", defs.LightID, ok)
	}
}
func TestImportGhosttyTheme(t *testing.T) {
	t.Parallel()
	theme, err := importGhosttyTheme("Example.ghostty", []byte("# Comment\nbackground = #fefefe\nforeground = 123456\npalette = 2=#aBc\npalette = 255=#010203\nfont-size=12\n"))
	if err != nil {
		t.Fatal(err)
	}
	if theme.Name != "Example" || theme.Appearance != "light" || theme.Source.Foreground != "#123456" || theme.Source.ANSI[2] != "#aabbcc" || string(theme.Source.PaletteOverrides["255"]) != "\"#010203\"" {
		t.Fatalf("unexpected import: %#v", theme)
	}
	for _, data := range []string{"font-size=12", "palette=256=#ffffff", "background=garbage", "palette=x=#123456"} {
		if _, err := importGhosttyTheme("x", []byte(data)); err == nil {
			t.Errorf("accepted invalid theme %q", data)
		}
	}
}
func TestImportITermTheme(t *testing.T) {
	t.Parallel()
	data := `<?xml version="1.0"?><plist version="1.0"><dict><key>Background Color</key><dict><key>Red Component</key><real>1</real><key>Green Component</key><real>0.5</real><key>Blue Component</key><real>0</real><key>Color Space</key><string>sRGB</string></dict><key>Ansi 3 Color</key><dict><key>Red Component</key><real>0</real><key>Green Component</key><real>1</real><key>Blue Component</key><real>0</real></dict></dict></plist>`
	theme, err := importITermTheme("Example.itermcolors", []byte(data))
	if err != nil {
		t.Fatal(err)
	}
	if theme.Source.Background != "#ff8000" || theme.Source.ANSI[3] != "#00ff00" {
		t.Fatalf("incorrect colors: %#v", theme.Source)
	}
	for _, data := range []string{"broken", `<plist><dict><key>Background Color</key><dict><key>Red Component</key><real>2</real></dict></dict></plist>`, `<plist><dict><key>Background Color</key><dict></dict></dict></plist>`} {
		if _, err := importITermTheme("x", []byte(data)); err == nil {
			t.Errorf("accepted invalid plist %q", data)
		}
	}
}

func TestThemeSelectionAndCustomRemoval(t *testing.T) {
	a := newApp()
	a.prefs.Themes = prefs.DefaultThemePreferences()
	tt := ui.NewTester(func(c *ui.Context) { a.themesSettings(c, kit.Colors(false), ui.Hex("#eae6ef")) }, 525, 900)
	tt.Frame()
	if err := tt.Click("Paper Harbor theme"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.prefs.Themes.LightID != "paper-harbor" {
		t.Fatal("theme selection was not saved")
	}
	source, ok := a.findTheme("paper-harbor")
	if !ok {
		t.Fatal("missing selected theme")
	}
	copy := prefs.CloneTheme(source)
	copy.ID = newThemeID()
	copy.Name = "Custom Test"
	copy.Source.Background = "#102030"
	a.prefs.Themes.Custom = append(a.prefs.Themes.Custom, copy)
	a.selectTheme(copy)
	before := a.themePalette(false, kit.Colors(false))
	if before.Canvas == kit.Colors(false).Canvas {
		t.Fatal("theme did not affect application palette")
	}
	a.deleteTheme(copy.ID)
	if a.prefs.Themes.LightID != "starlight-mist" || len(a.prefs.Themes.Custom) != 0 {
		t.Fatal("deleting selected custom theme did not restore default")
	}
	if source.Source.Background == copy.Source.Background {
		t.Fatal("editing clone changed builtin")
	}
}
func TestThemeEditorRenderArtifacts(t *testing.T) {
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		t.Skip("KONG_RENDER_DIR not set")
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	a := newApp()
	themes, err := bundledThemes()
	if err != nil {
		t.Fatal(err)
	}
	a.subsystems.themes.draft = prefs.CloneTheme(themes[0])
	a.subsystems.themes.original = prefs.CloneTheme(themes[0])
	a.subsystems.themes.syncColors()
	for _, dark := range []bool{false, true} {
		tt := ui.NewTester(a.themeEditorView, 614, 704)
		tt.SetDark(dark)
		tt.Frame()
		name := "theme-editor-light.png"
		if dark {
			name = "theme-editor-dark.png"
		}
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, tt.Image()); err != nil {
			f.Close()
			t.Fatal(err)
		}
		f.Close()
	}
}

func TestThemeEditorHexSaveAndRevert(t *testing.T) {
	a := newApp()
	a.prefs.Themes = prefs.DefaultThemePreferences()
	source, ok := a.findTheme("sample-dark")
	if !ok {
		t.Fatal("missing source")
	}
	source.ID = ""
	source.Name = "Edited Theme"
	a.subsystems.themes.draft = prefs.CloneTheme(source)
	a.subsystems.themes.original = prefs.CloneTheme(source)
	a.subsystems.themes.syncColors()
	tt := ui.NewTester(a.themeEditorView, 614, 704)
	tt.Frame()
	if err := tt.Click("Background Hex 0"); err != nil {
		t.Fatal(err)
	}
	tt.Key(ui.Super, ui.KeyA)
	tt.Type("#123456")
	tt.Frame()
	if a.subsystems.themes.draft.Source.Background != "#123456" {
		t.Fatal("hex input did not update source")
	}
	if err := tt.Click("Revert"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.subsystems.themes.draft.Source.Background != source.Source.Background {
		t.Fatal("revert did not restore original")
	}
	if err := tt.Click("Save & Apply"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(a.prefs.Themes.Custom) != 1 || a.prefs.Themes.DarkID != a.prefs.Themes.Custom[0].ID {
		t.Fatal("save did not persist and apply custom theme")
	}
}

func TestThemeSelectionPreservesGlassOptics(t *testing.T) {
	t.Parallel()
	a := newApp()
	a.prefs.Themes = prefs.DefaultThemePreferences()
	for _, dark := range []bool{false, true} {
		baseline := kit.Colors(dark)
		actual := a.themePalette(dark, baseline)
		if actual.ShellTint != baseline.ShellTint || actual.PaneTint != baseline.PaneTint || actual.NavigationGlassTint != baseline.NavigationGlassTint {
			t.Fatalf("default theme changed accepted glass optics, dark=%v", dark)
		}
		ids := []string{"paper-harbor", "ivory-gallery"}
		if dark {
			ids = []string{"ink-harbor"}
		}
		for _, id := range ids {
			theme, ok := a.findTheme(id)
			if !ok {
				t.Fatal(id)
			}
			a.selectTheme(theme)
			actual = a.themePalette(dark, baseline)
			if actual.ShellTint.A != baseline.ShellTint.A || actual.PaneTint.A != baseline.PaneTint.A || actual.NavigationGlassTint != baseline.NavigationGlassTint {
				t.Fatalf("selecting theme changed glass transmission or navigation optics, dark=%v id=%q", dark, id)
			}
			if !dark && (actual.ShellTint.R > 254 || actual.ShellTint.G > 254 || actual.ShellTint.B > 254) {
				t.Fatalf("bright light theme %q left untempered ShellTint=%v that would clip glass highlights", id, actual.ShellTint)
			}
		}
	}
}

func (a *app) themesSettings(c *ui.Context, p kit.Palette, card ui.Color) {
	a.themesSections(c, p, card, true)
}

func (a *app) themesSections(c *ui.Context, p kit.Palette, card ui.Color, firstLight bool) {
	t := c.Theme()
	_, _, _, _, _, trackColor, _, _ := kit.SettingsSurfacesFor(t)
	tx := a.tx(c)
	prefs := &a.prefs
	onChange := a.preferencesChanged
	for _, dark := range []bool{false, true} {
		appearance := "light"
		title := tx.ThemesLightMode()
		extended := &prefs.Themes.LightExtended
		if dark {
			appearance = "dark"
			title = tx.ThemesDarkMode()
			extended = &prefs.Themes.DarkExtended
		}
		newLabel := tx.ThemesNewLight()
		if dark {
			newLabel = tx.ThemesNewDark()
		}
		onNew := func() {
			baseID := "starlight-mist"
			if dark {
				baseID = "obsidian-dusk"
			}
			th, ok := a.findTheme(baseID)
			if !ok {
				th = newImportedTheme(tx.ThemesUntitled())
			}
			th.ID = ""
			th.Name = tx.ThemesUntitled()
			th.Appearance = appearance
			a.openThemeEditor(th)
			a.subsystems.themes.defaultName = true
		}
		kit.SettingsHeadingRow(c, p, title, func() {
			showActive := false
			switch a.prefs.Interface.Scheme {
			case 1:
				showActive = !dark
			case 2:
				showActive = dark
			default:
				showActive = t.Dark == dark
			}
			if showActive {
				ui.Box(c).Height(22).Radius(6).Padding(0, 8).Background(p.Accent.Alpha(.14)).Border(1, p.Accent.Alpha(.28)).Center().Children(func() {
					ui.Text(c, tx.ThemesActiveBadge()).FontSize(11).FontWeight(500).TextColor(p.Accent).SingleLine()
				})
			}
			ui.Box(c).Grow(1)
			kit.SettingsButton(c, "new-"+appearance, p, tx.ThemesNew()).Label(newLabel).Height(24).Radius(6).Padding(0, 10).OnClick(onNew)
		}, firstLight && !dark)
		kit.SettingsCard(c, card, func() {
			ui.ScrollHorizontal(c.Key("themes-" + appearance)).Height(120).Children(func() {
				ui.Row(c).Gap(10).Padding(10, 4, 10, 4).Children(func() {
					for _, theme := range a.sortedThemesForAppearance(dark) {
						a.themeTile(c, theme, p)
					}
				})
			})
			kit.SettingsRule(c, p)
			kit.SettingsRow(c, p, tx.ThemesUseExtended(), "", func() {
				kit.SettingsSwitch(c.Key("extended-"+appearance), extended).Label(tx.ThemesUseExtended()).OnChange(onChange)
			})
		})
	}
	kit.SettingsHeading(c, p, tx.ThemesImportHeading())
	kit.SettingsCard(c, card, func() {
		kit.SettingsRow(c, p, tx.ThemesImportRowTitle(), tx.ThemesImportRowDesc(), func() {
			kit.SettingsButton(c, "themes-import", p, tx.ThemesImportButton()).OnClick(a.importThemeFile)
		})
	})
	_ = trackColor
}
