package main

import (
	"bufio"
	"crypto/rand"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"io"
	"kong/internal/ui/kit"
	uiresources "kong/resources/ui"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// AppTheme preserves the original theme schema, including wide-gamut values.
type AppTheme struct {
	ID                 string                `json:"id"`
	Name               string                `json:"name"`
	Appearance         string                `json:"appearance"`
	Source             ThemeSource           `json:"source"`
	Palette            []ThemeColor          `json:"palette"`
	Semantic           map[string]ThemeColor `json:"semantic"`
	CSSVariables       map[string]string     `json:"cssVariables"`
	DisplayP3Variables map[string]string     `json:"displayP3Variables"`
}

type ThemeColor struct {
	ColorSpace string  `json:"colorSpace"`
	Red        float64 `json:"red"`
	Green      float64 `json:"green"`
	Blue       float64 `json:"blue"`
	Alpha      float64 `json:"alpha"`
}

type ThemeSource struct {
	Background          string                     `json:"background"`
	Foreground          string                     `json:"foreground"`
	Cursor              string                     `json:"cursor"`
	CursorText          string                     `json:"cursorText"`
	SelectionBackground string                     `json:"selectionBackground"`
	SelectionForeground string                     `json:"selectionForeground"`
	ANSI                []string                   `json:"ansi"`
	PaletteGenerate     bool                       `json:"paletteGenerate"`
	PaletteHarmonious   bool                       `json:"paletteHarmonious"`
	PaletteBase         map[string]json.RawMessage `json:"paletteBase"`
	PaletteOverrides    map[string]json.RawMessage `json:"paletteOverrides"`
	DisplayP3           map[string]json.RawMessage `json:"displayP3,omitempty"`
}

// themePreferences is serializable independently of the application window state.
type themePreferences struct {
	LightExtended bool       `json:"lightExtended"`
	DarkExtended  bool       `json:"darkExtended"`
	LightID       string     `json:"lightID"`
	DarkID        string     `json:"darkID"`
	Custom        []AppTheme `json:"custom,omitempty"`
}

func bundledThemes() ([]AppTheme, error) {
	var themes []AppTheme
	if err := json.Unmarshal(uiresources.BundledThemesJSON, &themes); err != nil {
		return nil, err
	}
	return append(defaultBuiltinThemes(), themes...), nil
}

func setThemeDerivedColor(t *AppTheme, semantic, css string, fullColor bool, c ui.Color) {
	alpha := float64(c.A) / 255
	t.Semantic[semantic] = ThemeColor{ColorSpace: "srgb", Red: float64(c.R) / 255, Green: float64(c.G) / 255, Blue: float64(c.B) / 255, Alpha: alpha}
	rgb := fmt.Sprintf("%d %d %d", c.R, c.G, c.B)
	if c.A < 255 {
		t.CSSVariables[css] = fmt.Sprintf("rgb(%s / %.6f)", rgb, alpha)
	} else if fullColor {
		t.CSSVariables[css] = "rgb(" + rgb + ")"
	} else {
		t.CSSVariables[css] = rgb
	}
	t.DisplayP3Variables[css] = themeP3CSS(c)
}

func defaultBuiltinThemes() []AppTheme {
	light := AppTheme{
		ID:         "starlight-mist",
		Name:       "Starlight Mist",
		Appearance: "light",
		Source: ThemeSource{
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
	rebuildThemeDerivedColors(&light)
	regenerateThemePalette(&light)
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

	dark := AppTheme{
		ID:         "obsidian-dusk",
		Name:       "Obsidian Dusk",
		Appearance: "dark",
		Source: ThemeSource{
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
	rebuildThemeDerivedColors(&dark)
	regenerateThemePalette(&dark)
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

	return []AppTheme{light, dark}
}

func normalizeThemeHex(value string) (string, error) {
	value = strings.TrimSpace(value)
	value = strings.TrimPrefix(value, "#")
	if len(value) == 3 {
		value = string([]byte{value[0], value[0], value[1], value[1], value[2], value[2]})
	}
	if len(value) != 6 {
		return "", fmt.Errorf("invalid RGB color %q", value)
	}
	if _, err := strconv.ParseUint(value, 16, 24); err != nil {
		return "", fmt.Errorf("invalid RGB color %q", value)
	}
	return "#" + strings.ToLower(value), nil
}

// importGhosttyTheme accepts Ghostty color assignments without executing config directives.
func importGhosttyTheme(name string, data []byte) (AppTheme, error) {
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
				return AppTheme{}, fmt.Errorf("invalid palette assignment %q", value)
			}
			n, err := strconv.Atoi(strings.TrimSpace(index))
			if err != nil || n < 0 || n > 255 {
				return AppTheme{}, fmt.Errorf("invalid palette index %q", index)
			}
			hex, err := normalizeThemeHex(color)
			if err != nil {
				return AppTheme{}, err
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
		hex, err := normalizeThemeHex(value)
		if err != nil {
			return AppTheme{}, err
		}
		*dest = hex
		count++
	}
	if err := scanner.Err(); err != nil {
		return AppTheme{}, err
	}
	if count == 0 {
		return AppTheme{}, fmt.Errorf("no supported Ghostty colors found")
	}
	finishImportedTheme(&t)
	return t, nil
}

func newImportedTheme(name string) AppTheme {
	name = strings.TrimSpace(strings.TrimSuffix(filepath.Base(name), filepath.Ext(name)))
	if name == "" {
		name = "Imported Theme"
	}
	return AppTheme{Name: name, Appearance: "dark", Source: ThemeSource{Background: "#000000", Foreground: "#ffffff", Cursor: "#ffffff", CursorText: "#000000", SelectionBackground: "#444444", SelectionForeground: "#ffffff", ANSI: []string{"#000000", "#800000", "#008000", "#808000", "#000080", "#800080", "#008080", "#c0c0c0", "#808080", "#ff0000", "#00ff00", "#ffff00", "#0000ff", "#ff00ff", "#00ffff", "#ffffff"}, PaletteGenerate: true, PaletteHarmonious: true, PaletteBase: map[string]json.RawMessage{}, PaletteOverrides: map[string]json.RawMessage{}}}
}

func finishImportedTheme(t *AppTheme) {
	rgb, _ := strconv.ParseUint(strings.TrimPrefix(t.Source.Background, "#"), 16, 24)
	if .2126*float64((rgb>>16)&255)+.7152*float64((rgb>>8)&255)+.0722*float64(rgb&255) > 128 {
		t.Appearance = "light"
	}
	rebuildThemeDerivedColors(t)
	regenerateThemePalette(t)
}

// importITermTheme reads XML plist color dictionaries. Binary plists must be converted by the native file importer.
func importITermTheme(name string, data []byte) (AppTheme, error) {
	dec := xml.NewDecoder(strings.NewReader(string(data)))
	t := newImportedTheme(name)
	count := 0
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return AppTheme{}, err
		}
		start, ok := tok.(xml.StartElement)
		if !ok || start.Name.Local != "key" {
			continue
		}
		var key string
		if err := dec.DecodeElement(&key, &start); err != nil {
			return AppTheme{}, err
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
				return AppTheme{}, err
			}
			if s, ok := tok.(xml.StartElement); ok {
				if s.Name.Local != "dict" {
					return AppTheme{}, fmt.Errorf("expected color dictionary for %s", key)
				}
				break
			}
		}
		for {
			tok, err = dec.Token()
			if err != nil {
				return AppTheme{}, err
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
				return AppTheme{}, err
			}
			for {
				tok, err = dec.Token()
				if err != nil {
					return AppTheme{}, err
				}
				if value, ok := tok.(xml.StartElement); ok {
					var text string
					if err := dec.DecodeElement(&text, &value); err != nil {
						return AppTheme{}, err
					}
					if strings.HasSuffix(component, " Component") {
						n, err := strconv.ParseFloat(text, 64)
						if err != nil || n < 0 || n > 1 {
							return AppTheme{}, fmt.Errorf("invalid %s", component)
						}
						components[component] = n
					}
					break
				}
			}
		}
		for _, c := range []string{"Red Component", "Green Component", "Blue Component"} {
			if _, ok := components[c]; !ok {
				return AppTheme{}, fmt.Errorf("missing %s in %s", c, key)
			}
		}
		*dest = fmt.Sprintf("#%02x%02x%02x", int(components["Red Component"]*255+.5), int(components["Green Component"]*255+.5), int(components["Blue Component"]*255+.5))
		count++
	}
	if count == 0 {
		return AppTheme{}, fmt.Errorf("no iTerm color dictionaries found")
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
	builtin      []AppTheme
	editor       *mygo.Window
	inWindowOpen bool
	draft        AppTheme
	original     AppTheme
	defaultName  bool
	preview      bool
	showPalette  bool
	colorValues  [22]ui.Color
	colorText    [22]string

	cacheGen          uint64
	appliedKey        appliedThemeCacheKey
	appliedTheme      *ui.Theme
	appliedPalette    kit.Palette
	appliedMetrics    kit.UIMetrics
	paletteCacheKey   paletteCacheKey
	paletteCacheVal   kit.Palette
	sortedLightCache  []AppTheme
	sortedDarkCache   []AppTheme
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

func (a *app) sortedThemesForAppearance(dark bool) []AppTheme {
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
	themes := make([]AppTheme, 0, len(a.subsystems.themes.builtin)+len(a.prefs.Themes.Custom))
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
	slices.SortStableFunc(themes, func(a, b AppTheme) int {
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
	return a.subsystems.themes.inWindowOpen || (a.subsystems.themes.editor != nil && !a.subsystems.themes.editor.IsDestroyed())
}

func defaultThemePreferences() themePreferences {
	return themePreferences{LightID: "starlight-mist", DarkID: "obsidian-dusk", LightExtended: true, DarkExtended: true}
}

func normalizeThemeID(id string) string {
	switch id {
	case "galactic-pixel-light":
		return "starlight-mist"
	case "galactic-pixel-dark":
		return "obsidian-dusk"
	default:
		return id
	}
}

func (a *app) findTheme(id string) (AppTheme, bool) {
	id = normalizeThemeID(id)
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
	return AppTheme{}, false
}

func cloneTheme(t AppTheme) AppTheme {
	b, _ := json.Marshal(t)
	var out AppTheme
	_ = json.Unmarshal(b, &out)
	return out
}

func isCustomTheme(t AppTheme) bool { return strings.HasPrefix(t.ID, "custom-") }

func newThemeID() string { var b [16]byte; _, _ = rand.Read(b[:]); return fmt.Sprintf("custom-%x", b) }

func selectedThemeID(p themePreferences, dark bool) string {
	if dark {
		if p.DarkID != "" {
			return normalizeThemeID(p.DarkID)
		}
		return "obsidian-dusk"
	}
	if p.LightID != "" {
		return normalizeThemeID(p.LightID)
	}
	return "starlight-mist"
}

func (a *app) selectTheme(t AppTheme) {
	if t.Appearance == "dark" {
		a.prefs.Themes.DarkID = t.ID
	} else {
		a.prefs.Themes.LightID = t.ID
	}
	a.preferencesChanged()
}

func (a *app) deleteTheme(id string) {
	a.prefs.Themes.Custom = slices.DeleteFunc(a.prefs.Themes.Custom, func(t AppTheme) bool { return t.ID == id })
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

func themeCSSColor(t AppTheme, key string, fallback ui.Color) ui.Color {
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
	themeID := selectedThemeID(a.prefs.Themes, dark)
	extended := a.prefs.Themes.LightExtended
	if dark {
		extended = a.prefs.Themes.DarkExtended
	}
	livePreview := preview && a.themeEditorOpen() && a.subsystems.themes.preview &&
		(a.subsystems.themes.draft.Appearance == "dark") == dark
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
		t = a.subsystems.themes.draft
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
