package main

import (
	"bufio"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"io"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	settingsui "kong/internal/ui/settings"
	"kong/locales"
	uiresources "kong/resources/ui"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
)

func bundledThemes() ([]prefs.AppTheme, error) {
	var themes []prefs.AppTheme
	if err := json.Unmarshal(uiresources.BundledThemesJSON, &themes); err != nil {
		return nil, err
	}
	return append(defaultBuiltinThemes(), themes...), nil
}

func setThemeDerivedColor(t *prefs.AppTheme, semantic, css string, fullColor bool, c ui.Color) {
	alpha := float64(c.A) / 255
	t.Semantic[semantic] = prefs.ThemeColor{ColorSpace: "srgb", Red: float64(c.R) / 255, Green: float64(c.G) / 255, Blue: float64(c.B) / 255, Alpha: alpha}
	rgb := fmt.Sprintf("%d %d %d", c.R, c.G, c.B)
	if c.A < 255 {
		t.CSSVariables[css] = fmt.Sprintf("rgb(%s / %.6f)", rgb, alpha)
	} else if fullColor {
		t.CSSVariables[css] = "rgb(" + rgb + ")"
	} else {
		t.CSSVariables[css] = rgb
	}
	t.DisplayP3Variables[css] = settingsui.ThemeP3CSS(c)
}

func defaultBuiltinThemes() []prefs.AppTheme {
	light := prefs.AppTheme{
		ID:         "starlight-mist",
		Name:       "Starlight Mist",
		Appearance: "light",
		Source: prefs.ThemeSource{
			Background:          "#f6f7fb",
			Foreground:          "#171926",
			Cursor:              "#cc5f43",
			CursorText:          "#ffffff",
			SelectionBackground: "#cc5f43",
			SelectionForeground: "#ffffff",
			ANSI: []string{
				"#171926", "#cc4b56", "#2f855a", "#b07822", "#3178c6", "#7c4dff", "#1f8a9c", "#dfe2ee",
				"#686d85", "#de626d", "#429e6d", "#c78e36", "#488fdb", "#946bff", "#33a3b5", "#f6f7fb",
			},
			PaletteGenerate:   true,
			PaletteHarmonious: true,
			PaletteBase:       map[string]json.RawMessage{},
			PaletteOverrides:  map[string]json.RawMessage{},
		},
	}
	settingsui.RebuildThemeDerivedColors(&light)
	settingsui.RegenerateThemePalette(&light)
	setThemeDerivedColor(&light, "surfaceSubtle", "--super-sidebar", false, ui.Hex("#eef0f7"))
	setThemeDerivedColor(&light, "surface", "--super-pane", false, ui.Hex("#ebedf6"))
	setThemeDerivedColor(&light, "surfaceRaised", "--super-raised", false, ui.Hex("#ffffff"))
	setThemeDerivedColor(&light, "strokeSubtle", "--super-border", false, ui.Hex("#dfe2ee"))
	setThemeDerivedColor(&light, "stroke", "--super-border-strong", false, ui.Hex("#c6cbde"))
	setThemeDerivedColor(&light, "contentSecondary", "--super-text-secondary", false, ui.Hex("#555970"))
	setThemeDerivedColor(&light, "contentTertiary", "--super-text-tertiary", false, ui.Hex("#82879e"))
	setThemeDerivedColor(&light, "accentContainer", "--super-accent-container", true, ui.Hex("#f8e4de"))
	setThemeDerivedColor(&light, "accentOnContainer", "--super-accent-on-container", false, ui.Hex("#b84e33"))
	setThemeDerivedColor(&light, "accentOnSolid", "--super-accent-on-solid", false, ui.Hex("#ffffff"))

	dark := prefs.AppTheme{
		ID:         "obsidian-dusk",
		Name:       "Obsidian Dusk",
		Appearance: "dark",
		Source: prefs.ThemeSource{
			Background:          "#10131e",
			Foreground:          "#eef0f8",
			Cursor:              "#e07a5f",
			CursorText:          "#ffffff",
			SelectionBackground: "#e07a5f",
			SelectionForeground: "#ffffff",
			ANSI: []string{
				"#10131e", "#ef6b73", "#5ec28f", "#e5ad5b", "#5eb8f7", "#b084f7", "#5fd7e8", "#d8dce9",
				"#4a5068", "#f7888f", "#7ad8a7", "#f2c278", "#7ecaff", "#c6a3ff", "#82e6f5", "#eef0f8",
			},
			PaletteGenerate:   true,
			PaletteHarmonious: false,
			PaletteBase:       map[string]json.RawMessage{},
			PaletteOverrides:  map[string]json.RawMessage{},
		},
	}
	settingsui.RebuildThemeDerivedColors(&dark)
	settingsui.RegenerateThemePalette(&dark)
	setThemeDerivedColor(&dark, "surfaceSubtle", "--super-sidebar", false, ui.Hex("#161a28"))
	setThemeDerivedColor(&dark, "surface", "--super-pane", false, ui.Hex("#131724"))
	setThemeDerivedColor(&dark, "surfaceRaised", "--super-raised", false, ui.Hex("#1c2030"))
	setThemeDerivedColor(&dark, "strokeSubtle", "--super-border", false, ui.Hex("#24293d"))
	setThemeDerivedColor(&dark, "stroke", "--super-border-strong", false, ui.Hex("#343b57"))
	setThemeDerivedColor(&dark, "contentSecondary", "--super-text-secondary", false, ui.Hex("#9ca3bd"))
	setThemeDerivedColor(&dark, "contentTertiary", "--super-text-tertiary", false, ui.Hex("#6c738f"))
	setThemeDerivedColor(&dark, "accentContainer", "--super-accent-container", true, ui.Hex("#2b1e26"))
	setThemeDerivedColor(&dark, "accentOnContainer", "--super-accent-on-container", false, ui.Hex("#f29a80"))
	setThemeDerivedColor(&dark, "accentOnSolid", "--super-accent-on-solid", false, ui.Hex("#ffffff"))

	return []prefs.AppTheme{light, dark}
}

// importGhosttyTheme accepts Ghostty color assignments without executing config directives.
func importGhosttyTheme(name string, data []byte) (prefs.AppTheme, error) {
	t := newImportedTheme(name)
	count := 0
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		if index := strings.Index(value, " #"); index >= 0 {
			value = strings.TrimSpace(value[:index])
		}
		if key == "palette" {
			index, color, ok := strings.Cut(value, "=")
			if !ok {
				return prefs.AppTheme{}, fmt.Errorf("invalid palette assignment %q", value)
			}
			n, err := strconv.Atoi(strings.TrimSpace(index))
			if err != nil || n < 0 || n > 255 {
				return prefs.AppTheme{}, fmt.Errorf("invalid palette index %q", index)
			}
			hex, err := settingsui.NormalizeThemeHex(color)
			if err != nil {
				return prefs.AppTheme{}, err
			}
			if n < 16 {
				t.Source.ANSI[n] = hex
			} else {
				t.Source.PaletteOverrides[strconv.Itoa(n)] = json.RawMessage(strconv.Quote(hex))
			}
			count++
			continue
		}
		var dest *string
		switch key {
		case "background":
			dest = &t.Source.Background
		case "foreground":
			dest = &t.Source.Foreground
		case "cursor-color":
			dest = &t.Source.Cursor
		case "cursor-text":
			dest = &t.Source.CursorText
		case "selection-background":
			dest = &t.Source.SelectionBackground
		case "selection-foreground":
			dest = &t.Source.SelectionForeground
		default:
			continue
		}
		hex, err := settingsui.NormalizeThemeHex(value)
		if err != nil {
			return prefs.AppTheme{}, err
		}
		*dest = hex
		count++
	}
	if err := scanner.Err(); err != nil {
		return prefs.AppTheme{}, err
	}
	if count == 0 {
		return prefs.AppTheme{}, fmt.Errorf("no supported Ghostty colors found")
	}
	finishImportedTheme(&t)
	return t, nil
}

func newImportedTheme(name string) prefs.AppTheme {
	name = strings.TrimSpace(strings.TrimSuffix(filepath.Base(name), filepath.Ext(name)))
	if name == "" {
		name = "Imported Theme"
	}
	return prefs.AppTheme{Name: name, Appearance: "dark", Source: prefs.ThemeSource{Background: "#000000", Foreground: "#ffffff", Cursor: "#ffffff", CursorText: "#000000", SelectionBackground: "#444444", SelectionForeground: "#ffffff", ANSI: []string{"#000000", "#800000", "#008000", "#808000", "#000080", "#800080", "#008080", "#c0c0c0", "#808080", "#ff0000", "#00ff00", "#ffff00", "#0000ff", "#ff00ff", "#00ffff", "#ffffff"}, PaletteGenerate: true, PaletteHarmonious: true, PaletteBase: map[string]json.RawMessage{}, PaletteOverrides: map[string]json.RawMessage{}}}
}

func finishImportedTheme(t *prefs.AppTheme) {
	rgb, _ := strconv.ParseUint(strings.TrimPrefix(t.Source.Background, "#"), 16, 24)
	if .2126*float64((rgb>>16)&255)+.7152*float64((rgb>>8)&255)+.0722*float64(rgb&255) > 128 {
		t.Appearance = "light"
	}
	settingsui.RebuildThemeDerivedColors(t)
	settingsui.RegenerateThemePalette(t)
}

// importITermTheme reads XML plist color dictionaries. Binary plists must be converted by the native file importer.
func importITermTheme(name string, data []byte) (prefs.AppTheme, error) {
	dec := xml.NewDecoder(strings.NewReader(string(data)))
	t := newImportedTheme(name)
	count := 0
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return prefs.AppTheme{}, err
		}
		start, ok := tok.(xml.StartElement)
		if !ok || start.Name.Local != "key" {
			continue
		}
		var key string
		if err := dec.DecodeElement(&key, &start); err != nil {
			return prefs.AppTheme{}, err
		}
		var dest *string
		switch key {
		case "Background Color":
			dest = &t.Source.Background
		case "Foreground Color":
			dest = &t.Source.Foreground
		case "Cursor Color":
			dest = &t.Source.Cursor
		case "Cursor Text Color":
			dest = &t.Source.CursorText
		case "Selection Color":
			dest = &t.Source.SelectionBackground
		case "Selected Text Color":
			dest = &t.Source.SelectionForeground
		default:
			if strings.HasPrefix(key, "Ansi ") && strings.HasSuffix(key, " Color") {
				n, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(key, "Ansi "), " Color"))
				if err == nil && n >= 0 && n < 16 {
					dest = &t.Source.ANSI[n]
				}
			}
		}
		if dest == nil {
			continue
		}
		components := map[string]float64{}
		for {
			tok, err = dec.Token()
			if err != nil {
				return prefs.AppTheme{}, err
			}
			if s, ok := tok.(xml.StartElement); ok {
				if s.Name.Local != "dict" {
					return prefs.AppTheme{}, fmt.Errorf("expected color dictionary for %s", key)
				}
				break
			}
		}
		for {
			tok, err = dec.Token()
			if err != nil {
				return prefs.AppTheme{}, err
			}
			if end, ok := tok.(xml.EndElement); ok && end.Name.Local == "dict" {
				break
			}
			s, ok := tok.(xml.StartElement)
			if !ok || s.Name.Local != "key" {
				continue
			}
			var component string
			if err := dec.DecodeElement(&component, &s); err != nil {
				return prefs.AppTheme{}, err
			}
			for {
				tok, err = dec.Token()
				if err != nil {
					return prefs.AppTheme{}, err
				}
				if value, ok := tok.(xml.StartElement); ok {
					var text string
					if err := dec.DecodeElement(&text, &value); err != nil {
						return prefs.AppTheme{}, err
					}
					if strings.HasSuffix(component, " Component") {
						n, err := strconv.ParseFloat(text, 64)
						if err != nil || n < 0 || n > 1 {
							return prefs.AppTheme{}, fmt.Errorf("invalid %s", component)
						}
						components[component] = n
					}
					break
				}
			}
		}
		for _, c := range []string{"Red Component", "Green Component", "Blue Component"} {
			if _, ok := components[c]; !ok {
				return prefs.AppTheme{}, fmt.Errorf("missing %s in %s", c, key)
			}
		}
		*dest = fmt.Sprintf("#%02x%02x%02x", int(components["Red Component"]*255+.5), int(components["Green Component"]*255+.5), int(components["Blue Component"]*255+.5))
		count++
	}
	if count == 0 {
		return prefs.AppTheme{}, fmt.Errorf("no iTerm color dictionaries found")
	}
	finishImportedTheme(&t)
	return t, nil
}

type appliedThemeCacheKey struct {
	valid        bool
	cacheGen     uint64
	dark         bool
	themeID      string
	extended     bool
	customCount  int
	density      int
	uiFont       string
	prefAccent   ui.Color
	highContrast bool
	textScale    float32
}

type paletteCacheKey struct {
	valid       bool
	cacheGen    uint64
	dark        bool
	themeID     string
	extended    bool
	customCount int
}

type themeState struct {
	builtin []prefs.AppTheme

	cacheGen          uint64
	appliedKey        appliedThemeCacheKey
	appliedTheme      *ui.Theme
	appliedPalette    kit.Palette
	appliedMetrics    kit.UIMetrics
	paletteCacheKey   paletteCacheKey
	paletteCacheVal   kit.Palette
	sortedLightCache  []prefs.AppTheme
	sortedDarkCache   []prefs.AppTheme
	sortedCacheGen    uint64
	sortedCustomCount int
}

func (a *app) invalidateThemeCache() {
	if a == nil {
		return
	}
	a.subsystems.themes.cacheGen++
	a.subsystems.themes.appliedKey = appliedThemeCacheKey{}
	a.subsystems.themes.appliedTheme = nil
	a.subsystems.themes.paletteCacheKey = paletteCacheKey{}
	a.subsystems.themes.sortedLightCache = nil
	a.subsystems.themes.sortedDarkCache = nil
}

func (a *app) sortedThemesForAppearance(dark bool) []prefs.AppTheme {
	if a.subsystems.themes.builtin == nil {
		a.subsystems.themes.builtin, _ = bundledThemes()
	}
	if a.subsystems.themes.sortedCacheGen == a.subsystems.themes.cacheGen && a.subsystems.themes.sortedCustomCount == len(a.prefs.Themes.Custom) {
		if dark && a.subsystems.themes.sortedDarkCache != nil {
			return a.subsystems.themes.sortedDarkCache
		}
		if !dark && a.subsystems.themes.sortedLightCache != nil {
			return a.subsystems.themes.sortedLightCache
		}
	}
	appearance := "light"
	defaultID := "starlight-mist"
	if dark {
		appearance = "dark"
		defaultID = "obsidian-dusk"
	}
	themes := make([]prefs.AppTheme, 0, len(a.subsystems.themes.builtin)+len(a.prefs.Themes.Custom))
	for _, th := range a.subsystems.themes.builtin {
		if th.Appearance == appearance {
			themes = append(themes, th)
		}
	}
	for _, th := range a.prefs.Themes.Custom {
		if th.Appearance == appearance {
			themes = append(themes, th)
		}
	}
	slices.SortStableFunc(themes, func(a, b prefs.AppTheme) int {
		if a.ID == defaultID {
			return -1
		}
		if b.ID == defaultID {
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	a.subsystems.themes.sortedCacheGen = a.subsystems.themes.cacheGen
	a.subsystems.themes.sortedCustomCount = len(a.prefs.Themes.Custom)
	if dark {
		a.subsystems.themes.sortedDarkCache = themes
	} else {
		a.subsystems.themes.sortedLightCache = themes
	}
	return themes
}

func (a *app) themeEditorOpen() bool {
	return a.settings.ThemeEditor.InWindowOpen || (a.settings.ThemeEditor.Editor != nil && !a.settings.ThemeEditor.Editor.IsDestroyed())
}

func (a *app) findTheme(id string) (prefs.AppTheme, bool) {
	id = prefs.NormalizeThemeID(id)
	if a.subsystems.themes.builtin == nil {
		a.subsystems.themes.builtin, _ = bundledThemes()
	}
	for i := range a.subsystems.themes.builtin {
		if a.subsystems.themes.builtin[i].ID == id {
			return a.subsystems.themes.builtin[i], true
		}
	}
	for i := range a.prefs.Themes.Custom {
		if a.prefs.Themes.Custom[i].ID == id {
			return a.prefs.Themes.Custom[i], true
		}
	}
	return prefs.AppTheme{}, false
}

func (a *app) selectTheme(t prefs.AppTheme) {
	if t.Appearance == "dark" {
		a.prefs.Themes.DarkID = t.ID
	} else {
		a.prefs.Themes.LightID = t.ID
	}
	a.preferencesChanged()
}

func (a *app) deleteTheme(id string) {
	a.prefs.Themes.Custom = slices.DeleteFunc(a.prefs.Themes.Custom, func(t prefs.AppTheme) bool { return t.ID == id })
	if a.prefs.Themes.LightID == id {
		a.prefs.Themes.LightID = "starlight-mist"
	}
	if a.prefs.Themes.DarkID == id {
		a.prefs.Themes.DarkID = "obsidian-dusk"
	}
	a.preferencesChanged()
}

func scanIntASCII(s string) (val int, rest string, ok bool) {
	i := 0
	for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	if i >= len(s) || s[i] < '0' || s[i] > '9' {
		return 0, "", false
	}
	v := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		v = v*10 + int(s[i]-'0')
		i++
	}
	return v, s[i:], true
}

func themeCSSColor(t prefs.AppTheme, key string, fallback ui.Color) ui.Color {
	value, ok := t.CSSVariables[key]
	if !ok {
		return fallback
	}
	value = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(value, "rgb("), ")"))
	rgbPart := value
	alphaPart := ""
	hasSlash := false
	if slash := strings.IndexByte(value, '/'); slash >= 0 {
		rgbPart = value[:slash]
		alphaPart = value[slash+1:]
		hasSlash = true
	}
	r, rest, ok := scanIntASCII(rgbPart)
	if !ok {
		return fallback
	}
	g, rest, ok := scanIntASCII(rest)
	if !ok {
		return fallback
	}
	b, _, ok := scanIntASCII(rest)
	if !ok {
		return fallback
	}
	var alpha float32 = 1
	if hasSlash {
		alphaStr := strings.TrimSpace(alphaPart)
		if alphaStr != "" {
			if f, err := strconv.ParseFloat(alphaStr, 32); err == nil {
				alpha = float32(f)
			}
		}
	}
	return ui.RGBA(uint8(r), uint8(g), uint8(b), alpha)
}

func (a *app) themePalette(dark bool, p kit.Palette) kit.Palette {
	return a.themePaletteWithPreview(dark, p, true)
}

func (a *app) themePaletteWithPreview(dark bool, p kit.Palette, preview bool) kit.Palette {
	themeID := settingsui.SelectedThemeID(a.prefs.Themes, dark)
	extended := a.prefs.Themes.LightExtended
	if dark {
		extended = a.prefs.Themes.DarkExtended
	}
	livePreview := preview && a.themeEditorOpen() && a.settings.ThemeEditor.Preview &&
		(a.settings.ThemeEditor.Draft.Appearance == "dark") == dark
	if !livePreview {
		key := paletteCacheKey{
			valid:       true,
			cacheGen:    a.subsystems.themes.cacheGen,
			dark:        dark,
			themeID:     themeID,
			extended:    extended,
			customCount: len(a.prefs.Themes.Custom),
		}
		if a.subsystems.themes.paletteCacheKey == key {
			return a.subsystems.themes.paletteCacheVal
		}
		res := a.computeThemePalette(dark, p, themeID, extended, false)
		a.subsystems.themes.paletteCacheKey = key
		a.subsystems.themes.paletteCacheVal = res
		return res
	}
	return a.computeThemePalette(dark, p, themeID, extended, true)
}

func (a *app) computeThemePalette(dark bool, p kit.Palette, themeID string, extended bool, livePreview bool) kit.Palette {
	t, ok := a.findTheme(themeID)
	if !ok {
		return p
	}
	if livePreview {
		t = a.settings.ThemeEditor.Draft
	}
	if !extended {
		t.CSSVariables = nil
	}
	bg := ui.Hex(t.Source.Background)
	fg := ui.Hex(t.Source.Foreground)
	accent := ui.Hex(t.Source.Cursor)
	p.Canvas = themeCSSColor(t, "--super-bg", bg)
	p.Pane = themeCSSColor(t, "--super-pane", bg.Mix(fg, .025))
	p.SurfaceRaised = themeCSSColor(t, "--super-raised", bg.Mix(fg, .05))
	p.SurfaceSubtle = themeCSSColor(t, "--super-sidebar", bg.Mix(fg, .035))
	p.Text = themeCSSColor(t, "--super-text", fg)
	p.Muted = themeCSSColor(t, "--super-text-secondary", fg.Mix(bg, .45))
	p.Tertiary = themeCSSColor(t, "--super-text-tertiary", fg.Mix(bg, .6))
	p.Accent = themeCSSColor(t, "--super-accent", accent)
	p.AccentContainer = themeCSSColor(t, "--super-accent-container", p.Accent.Mix(p.Canvas, .86))
	p.AccentOnContainer = themeCSSColor(t, "--super-accent-on-container", p.Accent)
	p.AccentOnSolid = themeCSSColor(t, "--super-accent-on-solid", ui.Hex("#ffffff"))
	p.Selection = themeCSSColor(t, "--super-selection", ui.Hex(t.Source.SelectionBackground))
	p.SelectionForeground = themeCSSColor(t, "--super-selection-foreground", ui.Hex(t.Source.SelectionForeground))
	p.Border = themeCSSColor(t, "--super-border", fg.Alpha(.14))
	p.BorderStrong = themeCSSColor(t, "--super-border-strong", fg.Alpha(.24))
	p.Hover = themeCSSColor(t, "--super-hover", fg.Alpha(.048))
	p.Pressed = themeCSSColor(t, "--super-selected", fg.Alpha(.085))
	p.Selected = themeCSSColor(t, "--super-control-on-overlay", fg.Alpha(.10))
	p.SelectedInactive = themeCSSColor(t, "--super-control", fg.Alpha(.04))
	p.Danger = themeCSSColor(t, "--super-danger", ui.Hex("#c04e56"))
	p.DangerContainer = themeCSSColor(t, "--super-danger-container", p.Danger.Mix(p.Canvas, .86))
	p.DangerOnContainer = themeCSSColor(t, "--super-danger-on-container", p.Danger)
	p.Success = themeCSSColor(t, "--super-success", ui.Hex("#4a8f56"))
	p.SuccessContainer = themeCSSColor(t, "--super-success-container", p.Success.Mix(p.Canvas, .86))
	p.SuccessOnContainer = themeCSSColor(t, "--super-success-on-container", p.Success)
	p.Warning = themeCSSColor(t, "--super-warning", ui.Hex("#a67e28"))
	p.WarningContainer = themeCSSColor(t, "--super-warning-container", p.Warning.Mix(p.Canvas, .86))
	p.WarningOnContainer = themeCSSColor(t, "--super-warning-on-container", p.Warning)
	p.Info = themeCSSColor(t, "--super-info", ui.Hex("#4a6fc0"))
	p.InfoContainer = themeCSSColor(t, "--super-info-container", p.Info.Mix(p.Canvas, .86))
	p.InfoOnContainer = themeCSSColor(t, "--super-info-on-container", p.Info)
	switch t.ID {
	case "starlight-mist":
		p.PixelSecondary = ui.Hex("#7c4dff")
		p.PixelTertiary = ui.Hex("#2589bd")
	case "obsidian-dusk":
		p.PixelSecondary = ui.Hex("#a78bfa")
		p.PixelTertiary = ui.Hex("#67e8f9")
	default:
		if len(t.Source.ANSI) >= 15 {
			if dark {
				p.PixelSecondary = ui.Hex(t.Source.ANSI[13]).Mix(p.Accent, 0.18)
				p.PixelTertiary = ui.Hex(t.Source.ANSI[14]).Mix(p.Info, 0.22)
			} else {
				p.PixelSecondary = ui.Hex(t.Source.ANSI[5]).Mix(p.Accent, 0.18)
				p.PixelTertiary = ui.Hex(t.Source.ANSI[6]).Mix(p.Info, 0.25)
			}
		} else {
			p.PixelSecondary = p.Accent.Mix(p.Info, 0.50)
			p.PixelTertiary = p.Info
		}
	}
	optics := kit.Colors(dark)
	p.ShellTint, p.PaneTint, p.NavigationGlassTint = optics.ShellTint, optics.PaneTint, optics.NavigationGlassTint
	if t.ID != "lilac-study" && t.ID != "sample-dark" && t.ID != "warm-clay-light" && t.ID != "warm-clay-dark" && t.ID != "starlight-mist" && t.ID != "obsidian-dusk" {
		shellBase := p.Canvas
		paneBase := p.Pane
		if !dark {
			shellBase = shellBase.Mix(ui.Hex("#ffffff"), .50)
			shellBase.R = min(uint8(254), shellBase.R)
			shellBase.G = min(uint8(254), shellBase.G)
			shellBase.B = min(uint8(254), shellBase.B)
			paneBase = paneBase.Mix(ui.Hex("#ffffff"), .35)
		}
		p.ShellTint = ui.RGBA(shellBase.R, shellBase.G, shellBase.B, float32(optics.ShellTint.A)/255)
		p.PaneTint = ui.RGBA(paneBase.R, paneBase.G, paneBase.B, float32(optics.PaneTint.A)/255)
	}
	return p
}

func (a *app) importThemeFile() (prefs.AppTheme, bool) {
	m := a.msg()
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{
		Parent:      a.winLifecycle.settingsWin,
		Title:       m.ThemesDialogImportTitle(),
		ButtonLabel: m.ThemesDialogImportButton(),
		Filters:     []mygo.FileFilter{{Name: m.ThemesDialogFilterName(), Extensions: []string{"itermcolors", "ghostty", "conf", "theme", "*"}}},
	})
	if err != nil {
		a.themeError(err)
		return prefs.AppTheme{}, false
	}
	if len(paths) == 0 {
		return prefs.AppTheme{}, false
	}
	data, err := os.ReadFile(paths[0])
	if err != nil {
		a.themeError(err)
		return prefs.AppTheme{}, false
	}
	var t prefs.AppTheme
	if strings.EqualFold(filepath.Ext(paths[0]), ".itermcolors") {
		if strings.HasPrefix(string(data), "bplist") {
			if runtime.GOOS != "darwin" {
				a.themeError(fmt.Errorf("binary plist .itermcolors files require macOS plutil; export as XML plist first"))
				return prefs.AppTheme{}, false
			}
			data, err = exec.Command("/usr/bin/plutil", "-convert", "xml1", "-o", "-", paths[0]).Output()
			if err != nil {
				a.themeError(err)
				return prefs.AppTheme{}, false
			}
		}
		t, err = importITermTheme(paths[0], data)
	} else {
		t, err = importGhosttyTheme(paths[0], data)
	}
	if err != nil {
		a.themeError(err)
		return prefs.AppTheme{}, false
	}
	a.clearSettingsError(errImportTheme)
	return t, true
}

func (a *app) themeError(err error) {
	m := a.msg()
	a.setSettingsError(errImportTheme, err)
	if a.winLifecycle.settingsWin != nil {
		a.winLifecycle.settingsWin.Invalidate()
	}
	_, _ = mygo.Dialog.Message(mygo.MessageOptions{Parent: a.winLifecycle.settingsWin, Type: mygo.MessageError, Title: m.ThemesWindowTitle(), Message: m.ErrImportTheme(err.Error()), Buttons: []string{m.DialogOK()}})
}

func (a *app) splitDividerColor(dark bool, p kit.Palette) ui.Color {
	return kit.SplitDividerColor(a.material, a.prefs.Interface.GlassPanes, a.prefs.Interface.Tint, dark, p)
}

func (a *app) sidebarEdgeColor(dark bool, p kit.Palette) (ui.Color, float32) {
	return kit.SidebarEdgeColor(a.material, a.prefs.Interface.Tint, dark, p)
}

func (a *app) mainSurfaces(t *ui.Theme, p kit.Palette) (sidebar, active, inactive, selected ui.Color) {
	return kit.MainSurfaces(a.material, a.isDesktopPlatform(), a.prefs.Interface.GlassPanes, a.prefs.Interface.Tint, t, p)
}

func (a *app) agentSurfaces(t *ui.Theme, p kit.Palette) kit.AgentSurfaceSpec {
	return kit.AgentSurfaces(a.material, t, p)
}

func (a *app) isOverdriveMotion(c *ui.Context) bool {
	if a == nil || a.agentMotionDisabled(c) {
		return false
	}
	return kit.MotionMode(a.motion) == kit.MotionOverdrive
}

func (a *app) hd2dEnergyScale(c *ui.Context) float32 {
	if a == nil {
		return 0
	}
	return kit.HD2DEnergyScale(kit.MotionMode(a.motion), a.agentMotionDisabled(c))
}

func (a *app) uiFontFamily() string {
	return kit.UIFontFamily(a.prefs.Interface.FontFamily)
}

func (a *app) monoFontFamily() string {
	return kit.MonoFontFamily(a.prefs.Interface.MonoFontFamily, agentCardMonoFont)
}

func (a *app) contentFontSizeFloat() float64 {
	return kit.ContentFontSizeFloat(a.prefs.Interface.FontSize)
}

func (a *app) contentFontSize() float32 {
	return float32(a.contentFontSizeFloat())
}

func (a *app) contentFontDelta() float32 {
	return a.contentFontSize() - 14
}

func (a *app) proseLineHeight() float32 {
	return kit.ProseLineHeight(a.prefs.Interface.LineHeight)
}

func (a *app) resolvedUIZoom() float32 {
	return kit.ResolvedUIZoom(a.prefs.Interface.UIScale)
}

func (a *app) contentMaxWidthSetting() float64 {
	return kit.ContentMaxWidthSetting(a.prefs.Interface.ContentMaxWidth, a.prefs.Interface.ContentWidth)
}

func (a *app) contentWidthDisplay(tx locales.Messages) string {
	return kit.ContentWidthDisplay(tx, a.prefs.Interface.ContentMaxWidth, a.prefs.Interface.ContentWidth)
}

func (a *app) stepContentWidth(delta float64) {
	a.prefs.Interface.ContentMaxWidth = max(float64(kit.MinContentMaxWidth), min(float64(kit.MaxContentMaxWidth), a.contentMaxWidthSetting()+delta))
	a.prefs.Interface.ContentWidth = ""
	a.preferencesChanged()
}

func (a *app) agentChatColumnMaxWidth(_ float32) float32 {
	return kit.AgentChatColumnMaxWidth(a.prefs.Interface.ContentMaxWidth, a.prefs.Interface.ContentWidth)
}

func (a *app) agentNewSessionMaxWidth(paneW float32) float32 {
	return kit.AgentNewSessionMaxWidth(a.prefs.Interface.ContentMaxWidth, a.prefs.Interface.ContentWidth, paneW)
}

func (a *app) agentUserBubbleMaxWidth(paneW float32) float32 {
	return kit.AgentUserBubbleMaxWidth(a.prefs.Interface.ContentMaxWidth, a.prefs.Interface.ContentWidth, paneW)
}

func (a *app) filePreviewMarkdownMaxWidth(paneW float32) float32 {
	return max(740, a.agentChatColumnMaxWidth(paneW))
}

func (a *app) scaledDocFont(base float32) float32 {
	return kit.ScaledDocFont(a.prefs.Interface.FontSize, base)
}

func (a *app) scaledCardMonoFont(base float32) float32 {
	return kit.ScaledCardMonoFont(a.prefs.Interface.FontSize, base)
}

func (a *app) hasCustomTypography() bool {
	f := a.prefs.Interface
	return strings.TrimSpace(f.FontFamily) != "" ||
		strings.TrimSpace(f.MonoFontFamily) != "" ||
		a.contentFontSize() != 14 ||
		math.Abs(float64(a.proseLineHeight()-kit.DefaultProseLineHeight)) >= 0.005 ||
		math.Abs(float64(a.resolvedUIZoom()-1)) >= 0.005 ||
		a.contentMaxWidthSetting() != kit.DefaultContentMaxWidth ||
		f.SidebarText > 13
}

func (a *app) resetTypography() {
	f := &a.prefs.Interface
	f.FontFamily = ""
	f.MonoFontFamily = ""
	f.FontSize = 14
	f.LineHeight = kit.DefaultProseLineHeight
	f.UIScale = 100
	f.ContentMaxWidth = kit.DefaultContentMaxWidth
	f.ContentWidth = ""
	f.SidebarText = 13
	a.preferencesChanged()
}
