package main

import (
	"bufio"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"io"
	"kong/locales"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
)

//go:embed resources/ui/source/themes.json
var bundledThemesJSON []byte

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
	if err := json.Unmarshal(bundledThemesJSON, &themes); err != nil {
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
	appliedPalette    uiPalette
	appliedMetrics    UIMetrics
	paletteCacheKey   paletteCacheKey
	paletteCacheVal   uiPalette
	sortedLightCache  []AppTheme
	sortedDarkCache   []AppTheme
	sortedCacheGen    uint64
	sortedCustomCount int
}

func (a *app) invalidateThemeCache() {
	if a == nil {
		return
	}
	a.themes.cacheGen++
	a.themes.appliedKey = appliedThemeCacheKey{}
	a.themes.appliedTheme = nil
	a.themes.paletteCacheKey = paletteCacheKey{}
	a.themes.sortedLightCache = nil
	a.themes.sortedDarkCache = nil
}

func (a *app) sortedThemesForAppearance(dark bool) []AppTheme {
	if a.themes.builtin == nil {
		a.themes.builtin, _ = bundledThemes()
	}
	if a.themes.sortedCacheGen == a.themes.cacheGen && a.themes.sortedCustomCount == len(a.prefs.Themes.Custom) {
		if dark && a.themes.sortedDarkCache != nil {
			return a.themes.sortedDarkCache
		}
		if !dark && a.themes.sortedLightCache != nil {
			return a.themes.sortedLightCache
		}
	}
	appearance := "light"
	defaultID := "starlight-mist"
	if dark {
		appearance = "dark"
		defaultID = "obsidian-dusk"
	}
	themes := make([]AppTheme, 0, len(a.themes.builtin)+len(a.prefs.Themes.Custom))
	for _, th := range a.themes.builtin {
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
	a.themes.sortedCacheGen = a.themes.cacheGen
	a.themes.sortedCustomCount = len(a.prefs.Themes.Custom)
	if dark {
		a.themes.sortedDarkCache = themes
	} else {
		a.themes.sortedLightCache = themes
	}
	return themes
}

func (a *app) themeEditorOpen() bool {
	return a.themes.inWindowOpen || (a.themes.editor != nil && !a.themes.editor.IsDestroyed())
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

func (a *app) allThemes() []AppTheme {
	if a.themes.builtin == nil {
		a.themes.builtin, _ = bundledThemes()
	}
	return append(slices.Clone(a.themes.builtin), a.prefs.Themes.Custom...)
}
func (a *app) findTheme(id string) (AppTheme, bool) {
	id = normalizeThemeID(id)
	if a.themes.builtin == nil {
		a.themes.builtin, _ = bundledThemes()
	}
	for i := range a.themes.builtin {
		if a.themes.builtin[i].ID == id {
			return a.themes.builtin[i], true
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
func newThemeID() string            { var b [16]byte; _, _ = rand.Read(b[:]); return fmt.Sprintf("custom-%x", b) }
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
func (a *app) themePalette(dark bool, p uiPalette) uiPalette {
	return a.themePaletteWithPreview(dark, p, true)
}

func (a *app) themePaletteWithPreview(dark bool, p uiPalette, preview bool) uiPalette {
	themeID := selectedThemeID(a.prefs.Themes, dark)
	extended := a.prefs.Themes.LightExtended
	if dark {
		extended = a.prefs.Themes.DarkExtended
	}
	livePreview := preview && a.themeEditorOpen() && a.themes.preview &&
		(a.themes.draft.Appearance == "dark") == dark
	if !livePreview {
		key := paletteCacheKey{
			valid:       true,
			cacheGen:    a.themes.cacheGen,
			dark:        dark,
			themeID:     themeID,
			extended:    extended,
			customCount: len(a.prefs.Themes.Custom),
		}
		if a.themes.paletteCacheKey == key {
			return a.themes.paletteCacheVal
		}
		res := a.computeThemePalette(dark, p, themeID, extended, false)
		a.themes.paletteCacheKey = key
		a.themes.paletteCacheVal = res
		return res
	}
	return a.computeThemePalette(dark, p, themeID, extended, true)
}

func (a *app) computeThemePalette(dark bool, p uiPalette, themeID string, extended bool, livePreview bool) uiPalette {
	t, ok := a.findTheme(themeID)
	if !ok {
		return p
	}
	if livePreview {
		t = a.themes.draft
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
	optics := uiColors(dark)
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

func (a *app) themesSingleStripSection(c *ui.Context, p uiPalette, card ui.Color) {
	t := c.Theme()
	tx := a.tx(c)
	showDark := t.Dark
	switch a.settings.themeStripMode {
	case "light":
		showDark = false
	case "dark":
		showDark = true
	default:
		switch a.prefs.Interface.Scheme {
		case 1:
			showDark = false
		case 2:
			showDark = true
		}
	}
	modeIdx := 0
	if showDark {
		modeIdx = 1
	}
	settingsHeadingRow(c, p, tx.AppearanceThemeHeading(), func() {
		ui.Box(c).Grow(1)
		a.segmented(c.Key("themes-strip-mode"), &modeIdx, tx.SchemeLight(), tx.SchemeDark()).
			Label(tx.AppearanceThemeHeading()).
			MinWidth(120).
			OnChange(func() {
				if modeIdx == 0 {
					a.settings.themeStripMode = "light"
				} else {
					a.settings.themeStripMode = "dark"
				}
			})
	}, false)
	appearance := "light"
	if showDark {
		appearance = "dark"
	}
	settingsCard(c, card, func() {
		ui.ScrollHorizontal(c.Key("themes-" + appearance)).Height(120).Children(func() {
			ui.Row(c).Gap(10).Padding(10, 4, 10, 4).Children(func() {
				for _, theme := range a.sortedThemesForAppearance(showDark) {
					a.themeTile(c, theme, p)
				}
			})
		})
	})
}

func (a *app) themesPickersSection(c *ui.Context, p uiPalette, card ui.Color) {
	t := c.Theme()
	tx := a.tx(c)
	for _, dark := range []bool{false, true} {
		appearance := "light"
		title := tx.ThemesLightMode()
		if dark {
			appearance = "dark"
			title = tx.ThemesDarkMode()
		}
		settingsHeadingRow(c, p, title, func() {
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
		}, false)
		settingsCard(c, card, func() {
			ui.ScrollHorizontal(c.Key("themes-" + appearance)).Height(120).Children(func() {
				ui.Row(c).Gap(10).Padding(10, 4, 10, 4).Children(func() {
					for _, theme := range a.sortedThemesForAppearance(dark) {
						a.themeTile(c, theme, p)
					}
				})
			})
		})
	}
}

func (a *app) renderCustomThemesAdvancedCard(c *ui.Context, p uiPalette, card ui.Color) {
	tx := a.tx(c)
	openNewTheme := func(dark bool) {
		appearance := "light"
		baseID := "starlight-mist"
		if dark {
			appearance = "dark"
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
		a.themes.defaultName = true
	}
	settingsCard(c, card, func() {
		settingsRow(c, p, tx.AppearanceCustomThemesTitle(), tx.AppearanceCustomThemesDesc(), func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
				settingsButton(c, "new-light", p, tx.ThemesNewLight()).OnClick(func() { openNewTheme(false) })
				settingsButton(c, "new-dark", p, tx.ThemesNewDark()).OnClick(func() { openNewTheme(true) })
				settingsButton(c, "themes-import", p, tx.ThemesImportButton()).OnClick(a.importThemeFile)
			})
		})
	})
}

func (a *app) themesSettings(c *ui.Context, p uiPalette, card ui.Color) {
	a.themesSections(c, p, card, true)
}

func (a *app) themesSections(c *ui.Context, p uiPalette, card ui.Color, firstLight bool) {
	t := c.Theme()
	_, _, _, _, _, trackColor, _, _ := settingsSurfacesFor(t)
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
			a.themes.defaultName = true
		}
		settingsHeadingRow(c, p, title, func() {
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
			settingsButton(c, "new-"+appearance, p, tx.ThemesNew()).Label(newLabel).Height(24).Radius(6).Padding(0, 10).OnClick(onNew)
		}, firstLight && !dark)
		settingsCard(c, card, func() {
			ui.ScrollHorizontal(c.Key("themes-" + appearance)).Height(120).Children(func() {
				ui.Row(c).Gap(10).Padding(10, 4, 10, 4).Children(func() {
					for _, theme := range a.sortedThemesForAppearance(dark) {
						a.themeTile(c, theme, p)
					}
				})
			})
			settingsRule(c, p)
			settingsRow(c, p, tx.ThemesUseExtended(), "", func() {
				settingsSwitch(c.Key("extended-"+appearance), extended).Label(tx.ThemesUseExtended()).OnChange(onChange)
			})
		})
	}
	settingsHeading(c, p, tx.ThemesImportHeading())
	settingsCard(c, card, func() {
		settingsRow(c, p, tx.ThemesImportRowTitle(), tx.ThemesImportRowDesc(), func() {
			settingsButton(c, "themes-import", p, tx.ThemesImportButton()).OnClick(a.importThemeFile)
		})
	})
	_ = trackColor
}

func (a *app) themeTile(c *ui.Context, th AppTheme, p uiPalette) {
	t := c.Theme()
	tx := a.tx(c)
	selected := selectedThemeID(a.prefs.Themes, th.Appearance == "dark") == th.ID
	ui.Column(c.Key(th.ID)).Width(120).Gap(6).AlignItems(ui.Center).Children(func() {
		b := ui.ButtonBase(c.Key("select")).Size(120, 74).Radius(8).Clip().Padding(8, 10).Background(ui.Hex(th.Source.Background)).Label(tx.ThemesSelectLabel(th.Name)).AccessSelected(selected)
		borderCol := t.Text.Alpha(.14)
		if b.Hovered() && !selected {
			borderCol = t.Text.Alpha(.26)
		}
		b.Border(1, borderCol)
		if selected {
			b.DrawOver(func(painter *ui.Painter, r ui.Rect) {
				r = ui.Rect{X: r.X - 2, Y: r.Y - 2, W: r.W + 4, H: r.H + 4}
				painter.Stroke(r, p.Accent, 10, 2)
			})
		}
		b.Children(func() {
			ui.Column(c).Fill().Justify(ui.SpaceBetween).Children(func() {
				ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
					ui.Text(c, "Aa").FontSize(20).TextColor(ui.Hex(th.Source.Foreground))
					ui.Box(c).Grow(1)
					ui.Text(c, "~/").FontSize(13).Padding(3).Radius(3).Background(ui.Hex(th.Source.Foreground).Alpha(.2)).TextColor(ui.Hex(th.Source.Foreground))
					ui.Box(c).Size(10, 22).Radius(3).Background(ui.Hex(th.Source.Cursor))
				})
				ui.Row(c).Gap(-3).Children(func() {
					for _, hex := range th.Source.ANSI[:min(8, len(th.Source.ANSI))] {
						ui.Box(c).Size(14, 14).Radius(7).Background(ui.Hex(hex))
					}
				})
			})
		})
		b.OnClick(func() { a.selectTheme(th) })
		thCopy := th
		a.attachAdaptiveContextMenuLazy(c, p, b, "theme-card-actions-"+th.ID, th.Name, func() []phoneActionSheetItem {
			dupIc := copyIcon
			editIc := wsEditIcon
			delIc := agentTrashIcon
			themeItems := []phoneActionSheetItem{{
				label: tx.ThemesDuplicate(),
				icon:  &dupIc,
				run: func() {
					copy := cloneTheme(thCopy)
					copy.ID = ""
					copy.Name = tx.ThemesCopySuffix(copy.Name)
					a.openThemeEditor(copy)
				},
			}}
			if isCustomTheme(thCopy) {
				themeItems = append(themeItems,
					phoneActionSheetItem{
						label: tx.ThemesEdit(),
						icon:  &editIc,
						run:   func() { a.openThemeEditor(thCopy) },
					},
					phoneActionSheetItem{separator: true},
					phoneActionSheetItem{
						label:       tx.ThemesDelete(),
						icon:        &delIc,
						destructive: true,
						run:         func() { a.deleteTheme(thCopy.ID) },
					},
				)
			}
			return themeItems
		})
		nameTxt := ui.Text(c, th.Name).FontSize(11.5).SingleLine().MaxWidth(120).TextColor(p.Muted)
		if selected {
			nameTxt.FontWeight(600).TextColor(p.Text)
		}
	})
}

func (a *app) importThemeFile() {
	m := a.msg()
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: a.settingsWin, Title: m.ThemesDialogImportTitle(), ButtonLabel: m.ThemesDialogImportButton(), Filters: []mygo.FileFilter{{Name: m.ThemesDialogFilterName(), Extensions: []string{"itermcolors", "ghostty", "conf", "theme", "*"}}}})
	if err != nil {
		a.themeError(err)
		return
	}
	if len(paths) == 0 {
		return
	}
	data, err := os.ReadFile(paths[0])
	if err != nil {
		a.themeError(err)
		return
	}
	var t AppTheme
	if strings.EqualFold(filepath.Ext(paths[0]), ".itermcolors") {
		if strings.HasPrefix(string(data), "bplist") {
			if runtime.GOOS != "darwin" {
				a.themeError(fmt.Errorf("binary plist .itermcolors files require macOS plutil; export as XML plist first"))
				return
			}
			data, err = exec.Command("/usr/bin/plutil", "-convert", "xml1", "-o", "-", paths[0]).Output()
			if err != nil {
				a.themeError(err)
				return
			}
		}
		t, err = importITermTheme(paths[0], data)
	} else {
		t, err = importGhosttyTheme(paths[0], data)
	}
	if err != nil {
		a.themeError(err)
		return
	}
	a.clearSettingsError(errImportTheme)
	a.openThemeEditor(t)
}
func (a *app) themeError(err error) {
	m := a.msg()
	a.setSettingsError(errImportTheme, err)
	if a.settingsWin != nil {
		a.settingsWin.Invalidate()
	}
	_, _ = mygo.Dialog.Message(mygo.MessageOptions{Parent: a.settingsWin, Type: mygo.MessageError, Title: m.ThemesWindowTitle(), Message: m.ErrImportTheme(err.Error()), Buttons: []string{m.DialogOK()}})
}

func themeSourceFields(s *ThemeSource) []*string {
	fields := []*string{&s.Background, &s.Foreground, &s.Cursor, &s.CursorText, &s.SelectionBackground, &s.SelectionForeground}
	for i := range s.ANSI {
		fields = append(fields, &s.ANSI[i])
	}
	return fields
}
func (s *themeState) syncColors() {
	for i, f := range themeSourceFields(&s.draft.Source) {
		if i >= 22 {
			break
		}
		s.colorValues[i] = ui.Hex(*f)
		s.colorText[i] = *f
	}
}
func (a *app) openThemeEditor(t AppTheme) {
	if a.themes.inWindowOpen {
		a.invalidateAllWindows()
		return
	}
	if a.themes.editor != nil && !a.themes.editor.IsDestroyed() {
		a.themes.editor.Focus()
		return
	}
	a.themes.draft = cloneTheme(t)
	a.themes.original = cloneTheme(t)
	a.themes.defaultName = false
	a.themes.preview = false
	a.themes.showPalette = false
	a.themes.syncColors()
	if a.themes.editor != nil && !a.themes.editor.IsDestroyed() {
		a.themes.editor.Focus()
		a.themes.editor.Invalidate()
		return
	}
	if !a.isDesktopPlatform() || a.settings.inWindowOpen {
		a.themes.inWindowOpen = true
		a.invalidateAllWindows()
		return
	}
	w := mygo.NewWindow(mygo.WindowOptions{Parent: a.settingsWin, Modal: true, Title: a.msg().ThemesWindowTitle(), Width: 744, Height: 460, MinWidth: 614, MinHeight: 380, TitleBarStyle: mygo.TitleBarHidden, Content: ui.View(a.themeEditorView)})
	a.themes.editor = w
	if a.metalHUDWanted() {
		a.syncMetalHUDWindow(w, false)
	}
	w.OnClosed(func() {
		if a.themes.editor == w {
			a.themes.editor = nil
			a.themes.defaultName = false
			a.themes.preview = false
			a.refreshMain()
			if a.settingsWin != nil {
				a.settingsWin.Invalidate()
			}
		}
	})
	w.Focus()
}
func (a *app) closeThemeEditor() {
	if a.themes.inWindowOpen {
		a.themes.inWindowOpen = false
		a.themes.defaultName = false
		a.themes.preview = false
		a.invalidateAllWindows()
	}
	if a.themes.editor != nil {
		a.themes.editor.Close()
	}
}

func (a *app) renderThemeEditorDialog(c *ui.Context) {
	if !a.themes.inWindowOpen {
		return
	}
	t, p, m := a.applyTheme(c)
	_, contentBg, _, _, _, _, _, _ := settingsSurfacesFor(t)
	dialog := ui.DialogBase(c.Key("theme-editor-in-window"), &a.themes.inWindowOpen, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, .48))
		sheet, _ := a.configureAdaptiveDialog(c, backdrop, panel, 744)
		panel.Height(min(float32(520), max(float32(280), a.viewport.WindowH-a.viewport.SafeTop-a.viewport.SafeBottom-16))).
			Clip().Background(contentBg)
		if sheet {
			a.styleAdaptiveDialogPanel(c, panel, true, p.Border, m.WindowRadius, 0, 0, 0)
			if a.bindAdaptiveSheetGesture(c, "theme-editor-in-window", true, &a.themes.inWindowOpen, func() {
				a.themes.inWindowOpen = false
				a.themes.defaultName = false
				a.themes.preview = false
				a.invalidateAllWindows()
			}, backdrop, panel, 0.48, p.Border) {
				return
			}
		} else {
			panel.Radius(m.WindowRadius)
		}
		panel.Children(func() {
			a.renderThemeEditorBody(c, t, p, true)
		})
	})
	if dialog.Dismissed() {
		a.themes.defaultName = false
		a.themes.preview = false
		a.invalidateAllWindows()
	}
}

func (a *app) themeEditorView(c *ui.Context) {
	t, p, _ := a.applyTheme(c)
	_, contentBg, _, _, _, _, _, _ := settingsSurfacesFor(t)
	c.Root().Background(contentBg)
	c.OnShortcut(0, ui.KeyEscape, a.closeThemeEditor)
	a.renderThemeEditorBody(c, t, p, false)
}

func (a *app) renderThemeEditorBody(c *ui.Context, t *ui.Theme, p uiPalette, inWindow bool) {
	tx := a.tx(c)
	s := &a.themes
	sidebarBg, _, card, searchBg, _, trackColor, _, _ := settingsSurfacesFor(t)
	fieldBg := searchBg
	if !t.Dark {
		fieldBg = card.Mix(t.Text, .028)
	}
	btnMinH := workspaceControlSize(c, 0)
	ui.Column(c).Fill().Children(func() {
		hdrPadRight := float32(20)
		if !inWindow && a.isDesktopPlatform() {
			if barR := float32(c.TitleBar().Right); barR > 0 {
				hdrPadRight = max(hdrPadRight, barR+12)
			}
		}
		hdr := ui.Row(c).MinHeight(56).Shrink(0).Padding(8, hdrPadRight, 8, 20).Gap(10).Wrap().AlignItems(ui.Center).Background(sidebarBg)
		if !inWindow && a.isDesktopPlatform() {
			hdr.DragWindow()
		}
		hdr.Children(func() {
			ui.Text(c, tx.ThemeEditorNameLabel()).FontSize(13).FontWeight(500).TextColor(p.Text)
			settingsTextField(c, "theme-name", &s.draft.Name, tx.ThemeEditorNameAcc(), "", 220).MinHeight(btnMinH).FontSize(13).OnChange(func() { s.defaultName = false })
			ui.Box(c).Grow(1)
			label := tx.ThemeEditorLight()
			if s.draft.Appearance == "dark" {
				label = tx.ThemeEditorDark()
			}
			ui.Box(c).Height(22).Radius(6).Padding(0, 9).Background(trackColor).Border(1, t.Text.Alpha(.10)).Center().Children(func() {
				ui.Text(c, label).FontSize(11.5).FontWeight(500).TextColor(p.Muted).SingleLine()
			})
		})
		ui.Box(c).Height(1).FillWidth().Background(t.Text.Alpha(.08))
		ui.Scroll(c.Key("theme-editor-scroll")).Grow(1).MinHeight(0).Clip().Children(func() {
			ui.Column(c).Padding(18, 24, 24, 24).Gap(0).Children(func() {
				settingsHeadingRow(c, p, tx.ThemeEditorColors(), func() {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, tx.ThemeEditorPreview()).FontSize(12.5).TextColor(p.Text)
						settingsSwitch(c.Key("theme-preview"), &s.preview).Label(tx.ThemeEditorPreview()).OnChange(func() {
							a.refreshMain()
							if a.settingsWin != nil {
								a.settingsWin.Invalidate()
							}
						})
					})
				}, true)
				settingsCard(c, card, func() {
					ui.Column(c).Padding(14, 0).Gap(14).Children(func() {
						ui.Column(c).Gap(8).Children(func() {
							ui.Text(c, tx.ThemeEditorTerminal()).FontSize(12).FontWeight(500).TextColor(p.Muted)
							ui.Row(c).Wrap().Gap(6).Children(func() {
								for i, name := range []string{tx.ThemeEditorBackground(), tx.ThemeEditorText(), tx.ThemeEditorCursor(), tx.ThemeEditorCursorText(), tx.ThemeEditorSelection(), tx.ThemeEditorSelectedText()} {
									a.themeColorField(c, tx, i, name, p, fieldBg)
									if !inWindow && (i == 1 || i == 3) {
										ui.Box(c).Width(12).Shrink(0)
									}
								}
							})
						})
						for row, title := range []string{tx.ThemeEditorAnsiStandard(), tx.ThemeEditorAnsiBright()} {
							ui.Column(c).Gap(8).Children(func() {
								ui.Text(c, title).FontSize(12).FontWeight(500).TextColor(p.Muted)
								ui.Row(c).Wrap().Gap(6).Children(func() {
									for i, name := range []string{tx.ThemeEditorAnsiBlack(), tx.ThemeEditorAnsiRed(), tx.ThemeEditorAnsiGreen(), tx.ThemeEditorAnsiYellow(), tx.ThemeEditorAnsiBlue(), tx.ThemeEditorAnsiMagenta(), tx.ThemeEditorAnsiCyan(), tx.ThemeEditorAnsiWhite()} {
										a.themeColorField(c, tx, 6+row*8+i, name, p, fieldBg)
									}
								})
							})
						}
					})
				})
				settingsHeading(c, p, tx.ThemeEditorExtendedPalette())
				settingsCard(c, card, func() {
					settingsRow(c, p, tx.ThemeEditorAutoRegenerate(), tx.ThemeEditorAutoRegenerateDesc(), func() {
						settingsSwitch(c.Key("theme-auto-regen"), &s.draft.Source.PaletteGenerate).Label(tx.ThemeEditorAutoRegenerate()).OnChange(func() {
							if s.draft.Source.PaletteGenerate {
								regenerateThemePalette(&s.draft)
							}
						})
					})
					settingsRule(c, p)
					reverse := !s.draft.Source.PaletteHarmonious
					settingsRow(c, p, tx.ThemeEditorReversePalette(), tx.ThemeEditorReversePaletteDesc(), func() {
						settingsSwitchKeyed(c.Key("theme-reverse-palette"), &reverse).Label(tx.ThemeEditorReversePalette()).OnChange(func() { s.draft.Source.PaletteHarmonious = !reverse; regenerateThemePalette(&s.draft) })
					})
					settingsRule(c, p)
					ui.Column(c).Padding(10, 0).Gap(10).Children(func() {
						ui.Row(c).Justify(ui.Start).Children(func() {
							settingsButton(c, "theme-show-palette", p, tx.ThemeEditorShowPalette()).OnClick(func() { s.showPalette = !s.showPalette })
						})
						if s.showPalette {
							themePaletteGrid(c, &s.draft, p)
						}
					})
				})
			})
		})
		ui.Box(c).Height(1).FillWidth().Background(t.Text.Alpha(.08))
		ui.Row(c).MinHeight(54).Shrink(0).Padding(6, 20).Gap(8).Wrap().AlignItems(ui.Center).Background(sidebarBg).Children(func() {
			settingsButton(c, "theme-revert", p, tx.ThemeEditorRevert()).MinHeight(btnMinH).OnClick(func() {
				s.draft = cloneTheme(s.original)
				s.syncColors()
				a.refreshMain()
			})
			ui.Box(c).Grow(1)
			settingsButton(c, "theme-cancel", p, tx.ThemeEditorCancel()).MinHeight(btnMinH).OnClick(a.closeThemeEditor)
			settingsPrimaryButton(c, "theme-save-apply", p, tx.ThemeEditorSaveApply()).MinHeight(btnMinH).Disabled(!s.validDraft()).OnClick(func() {
				saved := cloneTheme(s.draft)
				saved.Name = strings.TrimSpace(saved.Name)
				if saved.ID == "" || !isCustomTheme(saved) {
					saved.ID = newThemeID()
				}
				index := slices.IndexFunc(a.prefs.Themes.Custom, func(t AppTheme) bool { return t.ID == saved.ID })
				if index < 0 {
					a.prefs.Themes.Custom = append(a.prefs.Themes.Custom, saved)
				} else {
					a.prefs.Themes.Custom[index] = saved
				}
				a.selectTheme(saved)
				a.closeThemeEditor()
			})
		})
	})
}
func (a *app) themeColorField(c *ui.Context, tx locales.Messages, index int, name string, p uiPalette, fieldBg ui.Color) {
	t := c.Theme()
	s := &a.themes
	ui.Column(c.Key(fmt.Sprint("color-", index))).Grow(1).Basis(68).MinWidth(68).Gap(5).Children(func() {
		ui.Text(c, name).FontSize(11).SingleLine().TextColor(p.Muted)
		ui.ColorWell(c, &s.colorValues[index]).Padding(0).FillWidth().Height(26).Radius(6).Clip().
			Background(s.colorValues[index]).Border(1, t.Text.Alpha(.20)).Label(name).OnChange(func() {
			v := s.colorValues[index]
			s.colorText[index] = fmt.Sprintf("#%02x%02x%02x", v.R, v.G, v.B)
			a.themeColorChanged(index)
		})
		ui.TextInput(c, &s.colorText[index]).Label(tx.ThemeEditorHexAcc(name, index)).Height(24).FontSize(10.5).
			Padding(0, 6).Radius(5).Background(fieldBg).Border(1, t.Text.Alpha(.18)).FillWidth().OnChange(func() {
			if hex, err := normalizeThemeHex(s.colorText[index]); err == nil {
				s.colorValues[index] = ui.Hex(hex)
				a.themeColorChanged(index)
			}
		})
	})
}
func (a *app) themeColorChanged(index int) {
	s := &a.themes
	fields := themeSourceFields(&s.draft.Source)
	hex, err := normalizeThemeHex(s.colorText[index])
	if err != nil {
		return
	}
	*fields[index] = hex
	rebuildThemeDerivedColors(&s.draft)
	if s.draft.Source.PaletteGenerate {
		regenerateThemePalette(&s.draft)
	} else if index >= 6 && len(s.draft.Palette) == 256 {
		c := ui.Hex(hex)
		s.draft.Palette[index-6] = ThemeColor{ColorSpace: "srgb", Red: float64(c.R) / 255, Green: float64(c.G) / 255, Blue: float64(c.B) / 255, Alpha: 1}
	}
	if s.preview {
		a.refreshMain()
		if a.settingsWin != nil {
			a.settingsWin.Invalidate()
		}
	}
}

// regenerateThemePalette interpolates the edited ANSI colors into the 256-color
// palette. Bundled palettes are preserved exactly until a source color is edited.
func regenerateThemePalette(t *AppTheme) {
	palette := make([]ThemeColor, 256)
	color := func(hex string) ThemeColor {
		c := ui.Hex(hex)
		return ThemeColor{ColorSpace: "srgb", Red: float64(c.R) / 255, Green: float64(c.G) / 255, Blue: float64(c.B) / 255, Alpha: 1}
	}
	for i, hex := range t.Source.ANSI {
		palette[i] = color(hex)
	}
	bg := ui.Hex(t.Source.Background)
	fg := ui.Hex(t.Source.Foreground)
	for i := 16; i < 232; i++ {
		n := i - 16
		r, g, b := n/36, (n/6)%6, n%6
		red := ui.Hex(t.Source.ANSI[1]).Mix(ui.Hex(t.Source.ANSI[9]), float32(r)/5)
		green := ui.Hex(t.Source.ANSI[2]).Mix(ui.Hex(t.Source.ANSI[10]), float32(g)/5)
		blue := ui.Hex(t.Source.ANSI[4]).Mix(ui.Hex(t.Source.ANSI[12]), float32(b)/5)
		// Blend the three channel families into a background-to-foreground ramp.
		c := ui.RGB(red.R, green.G, blue.B).Mix(bg, .16).Mix(fg, float32(r+g+b)/150)
		palette[i] = color(fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B))
	}
	for i := 232; i < 256; i++ {
		f := float32(i-232) / 23
		if t.Source.PaletteHarmonious {
			if t.Appearance == "light" {
				f = 1 - f
			}
		}
		c := bg.Mix(fg, f)
		palette[i] = color(fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B))
	}
	for key, value := range t.Source.PaletteOverrides {
		index, err := strconv.Atoi(key)
		var hex string
		if err == nil && index >= 0 && index < 256 && json.Unmarshal(value, &hex) == nil {
			if hex, err = normalizeThemeHex(hex); err == nil {
				palette[index] = color(hex)
			}
		}
	}
	t.Palette = palette
}
func themePaletteGrid(c *ui.Context, t *AppTheme, p uiPalette) {
	if len(t.Palette) != 256 {
		regenerateThemePalette(t)
	}
	ui.Column(c).Gap(2).Children(func() {
		for row := 0; row < 16; row++ {
			ui.Row(c).Gap(2).Children(func() {
				for col := 0; col < 16; col++ {
					v := t.Palette[row*16+col]
					ui.Box(c).Height(16).Grow(1).Background(ui.RGBA(uint8(v.Red*255), uint8(v.Green*255), uint8(v.Blue*255), float32(v.Alpha))).Tooltip(fmt.Sprint(row*16 + col))
				}
			})
		}
	})
}

func (s *themeState) validDraft() bool {
	if strings.TrimSpace(s.draft.Name) == "" {
		return false
	}
	for _, hex := range s.colorText {
		if _, err := normalizeThemeHex(hex); err != nil {
			return false
		}
	}
	return true
}

// themeDerivedTokens follows the original semantic/CSS key correspondence.
var themeDerivedTokens = []struct {
	semantic, css string
	fullColor     bool
}{
	{"canvas", "--super-bg", false},
	{"surfaceSubtle", "--super-sidebar", false},
	{"surfaceRaised", "--super-raised", false},
	{"surface", "--super-pane", false},
	{"terminalBackground", "--super-term-bg", false},
	{"strokeSubtle", "--super-border", false},
	{"stroke", "--super-border-strong", false},
	{"scrollbarHover", "--super-scrollbar-hover", false},
	{"controlHover", "--super-hover", true},
	{"control", "--super-control", true},
	{"controlOnOverlay", "--super-control-on-overlay", false},
	{"controlPressed", "--super-selected", true},
	{"content", "--super-text", false},
	{"contentSecondary", "--super-text-secondary", false},
	{"contentTertiary", "--super-text-tertiary", false},
	{"accent", "--super-accent", true},
	{"accentSolid", "--super-accent-solid", false},
	{"accentOnSolid", "--super-accent-on-solid", false},
	{"accentContainer", "--super-accent-container", true},
	{"accentOnContainer", "--super-accent-on-container", false},
	{"accentBorder", "--super-accent-border", false},
	{"accentRgb", "--super-accent-rgb", false},
	{"accentDim", "--super-accent-dim", true},
	{"accentDimSubtle", "--super-accent-dim-subtle", true},
	{"accentLine", "--super-accent-line", true},
	{"accentRingOuter", "--super-accent-ring-outer", true},
	{"selection", "--super-selection", true},
	{"selectionForeground", "--super-selection-foreground", true},
	{"danger", "--super-danger", false},
	{"dangerSolid", "--super-danger-solid", false},
	{"dangerOnSolid", "--super-danger-on-solid", false},
	{"dangerContainer", "--super-danger-container", true},
	{"dangerOnContainer", "--super-danger-on-container", false},
	{"dangerBorder", "--super-danger-border", false},
	{"dangerBg", "--super-danger-bg", true},
	{"success", "--super-success", false},
	{"successSolid", "--super-success-solid", false},
	{"successOnSolid", "--super-success-on-solid", false},
	{"successContainer", "--super-success-container", true},
	{"successOnContainer", "--super-success-on-container", false},
	{"successBorder", "--super-success-border", false},
	{"warning", "--super-warning", false},
	{"warningSolid", "--super-warning-solid", false},
	{"warningOnSolid", "--super-warning-on-solid", false},
	{"warningContainer", "--super-warning-container", true},
	{"warningOnContainer", "--super-warning-on-container", false},
	{"warningBorder", "--super-warning-border", false},
	{"info", "--super-info", false},
	{"infoSolid", "--super-info-solid", false},
	{"infoOnSolid", "--super-info-on-solid", false},
	{"infoContainer", "--super-info-container", true},
	{"infoOnContainer", "--super-info-on-container", false},
	{"infoBorder", "--super-info-border", false},
	{"terminalForeground", "--super-tt-fg", false},
	{"terminalCursor", "--super-tt-cursor", false},
	{"terminalSelection", "--super-tt-selection", false},
	{"terminalSelectionForeground", "--super-tt-selection-foreground", false},
	{"terminalAnsi0", "--super-tt-0", false},
	{"terminalAnsi1", "--super-tt-1", false},
	{"terminalAnsi2", "--super-tt-2", false},
	{"terminalAnsi3", "--super-tt-3", false},
	{"terminalAnsi4", "--super-tt-4", false},
	{"terminalAnsi5", "--super-tt-5", false},
	{"terminalAnsi6", "--super-tt-6", false},
	{"terminalAnsi7", "--super-tt-7", false},
	{"terminalAnsi8", "--super-tt-8", false},
	{"terminalAnsi9", "--super-tt-9", false},
	{"terminalAnsi10", "--super-tt-10", false},
	{"terminalAnsi11", "--super-tt-11", false},
	{"terminalAnsi12", "--super-tt-12", false},
	{"terminalAnsi13", "--super-tt-13", false},
	{"terminalAnsi14", "--super-tt-14", false},
	{"terminalAnsi15", "--super-tt-15", false},
}

// rebuildThemeDerivedColors synchronizes custom theme data using Kong's sRGB
// mixing rules. It does not reproduce the reference app's palette-generation algorithm.
func rebuildThemeDerivedColors(t *AppTheme) {
	bg, fg, accent := ui.Hex(t.Source.Background), ui.Hex(t.Source.Foreground), ui.Hex(t.Source.Cursor)
	colors := map[string]ui.Color{
		"canvas": bg, "terminalBackground": bg, "surfaceSubtle": bg.Mix(fg, .02), "surfaceRaised": bg.Mix(fg, .05), "surface": bg.Mix(fg, .025),
		"strokeSubtle": fg.Alpha(.14), "stroke": fg.Alpha(.22), "scrollbarHover": fg.Alpha(.3),
		"controlHover": fg.Alpha(.048), "control": fg.Alpha(.023), "controlOnOverlay": fg.Alpha(.10), "controlPressed": fg.Alpha(.085),
		"content": fg, "contentSecondary": fg.Mix(bg, .45), "contentTertiary": fg.Mix(bg, .6),
		"selection": ui.Hex(t.Source.SelectionBackground), "selectionForeground": ui.Hex(t.Source.SelectionForeground),
		"terminalForeground": fg, "terminalCursor": accent, "terminalSelection": ui.Hex(t.Source.SelectionBackground), "terminalSelectionForeground": ui.Hex(t.Source.SelectionForeground),
	}
	family := func(name string, c ui.Color) {
		colors[name] = c
		colors[name+"Solid"] = c
		colors[name+"OnSolid"] = bg
		colors[name+"Container"] = bg.Mix(c, .14)
		colors[name+"OnContainer"] = c
		colors[name+"Border"] = c
	}
	family("accent", accent)
	colors["accentRgb"] = accent
	colors["accentDim"] = accent.Alpha(.092)
	colors["accentDimSubtle"] = accent.Alpha(.048)
	colors["accentLine"] = accent
	colors["accentRingOuter"] = accent.Alpha(.18)
	for name, index := range map[string]int{"danger": 1, "success": 2, "warning": 3, "info": 4} {
		family(name, ui.Hex(t.Source.ANSI[index]))
	}
	colors["dangerBg"] = bg.Mix(ui.Hex(t.Source.ANSI[1]), .1)
	for i, hex := range t.Source.ANSI {
		colors["terminalAnsi"+strconv.Itoa(i)] = ui.Hex(hex)
	}
	t.Semantic = make(map[string]ThemeColor, len(themeDerivedTokens))
	t.CSSVariables = make(map[string]string, len(themeDerivedTokens))
	t.DisplayP3Variables = make(map[string]string, len(themeDerivedTokens))
	for _, token := range themeDerivedTokens {
		c := colors[token.semantic]
		alpha := float64(c.A) / 255
		t.Semantic[token.semantic] = ThemeColor{ColorSpace: "srgb", Red: float64(c.R) / 255, Green: float64(c.G) / 255, Blue: float64(c.B) / 255, Alpha: alpha}
		rgb := fmt.Sprintf("%d %d %d", c.R, c.G, c.B)
		if c.A < 255 {
			t.CSSVariables[token.css] = fmt.Sprintf("rgb(%s / %.6f)", rgb, alpha)
		} else if token.fullColor {
			t.CSSVariables[token.css] = "rgb(" + rgb + ")"
		} else {
			t.CSSVariables[token.css] = rgb
		}
		t.DisplayP3Variables[token.css] = themeP3CSS(c)
	}
	t.Source.DisplayP3 = make(map[string]json.RawMessage, 7)
	for key, hex := range map[string]string{"background": t.Source.Background, "foreground": t.Source.Foreground, "cursor": t.Source.Cursor, "cursorText": t.Source.CursorText, "selectionBackground": t.Source.SelectionBackground, "selectionForeground": t.Source.SelectionForeground} {
		value, _ := json.Marshal(themeP3CSS(ui.Hex(hex)))
		t.Source.DisplayP3[key] = value
	}
	ansi := make(map[string]string, len(t.Source.ANSI))
	for i, hex := range t.Source.ANSI {
		ansi[strconv.Itoa(i)] = themeP3CSS(ui.Hex(hex))
	}
	value, _ := json.Marshal(ansi)
	t.Source.DisplayP3["ansi"] = value
}

// themeP3CSS converts the same physical sRGB color into Display P3 coordinates.
// The transfer functions and matrix match MyGo v0.9.0 internal/gamut/gamut.go.
func themeP3CSS(c ui.Color) string {
	decode := func(v float64) float64 {
		if v <= .04045 {
			return v / 12.92
		}
		return math.Pow((v+.055)/1.055, 2.4)
	}
	encode := func(v float64) float64 {
		if v <= .0031308 {
			return v * 12.92
		}
		return 1.055*math.Pow(v, 1/2.4) - .055
	}
	r, g, b := decode(float64(c.R)/255), decode(float64(c.G)/255), decode(float64(c.B)/255)
	pr, pg, pb := encode(.8224621*r+.1775380*g), encode(.0331941*r+.9668058*g), encode(.0170827*r+.0723974*g+.9105199*b)
	if c.A == 255 {
		return fmt.Sprintf("color(display-p3 %.6f %.6f %.6f)", pr, pg, pb)
	}
	return fmt.Sprintf("color(display-p3 %.6f %.6f %.6f / %.6f)", pr, pg, pb, float64(c.A)/255)
}
