package settings

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
)

// WindowThemeKey is all that the theme of a window comes from.
type WindowThemeKey struct {
	Dark, Compact bool
	Font          string
	// Desktop are the settings of the desktop, and Palette the colors of the
	// chosen theme.
	Desktop ui.Preferences
	Palette kit.Palette
}

// WindowTheme is the theme of a window with its colors and sizes.
type WindowTheme struct {
	Theme   *ui.Theme
	Palette kit.Palette
	Metrics kit.UIMetrics
}

// builtTheme is a theme that a window asked for.
type builtTheme struct {
	key WindowThemeKey
	WindowTheme
}

// paletteCache holds the colors of the light or the dark theme that is chosen.
type paletteCache struct {
	valid       bool
	cacheGen    uint64
	themeID     string
	customCount int
	palette     kit.Palette
}

// ThemeCache holds lazily decoded bundled themes and derived UI theme/palette caches.
type ThemeCache struct {
	Builtin []prefs.AppTheme

	CacheGen          uint64
	built             []builtTheme // the last asked for first
	palettes          [2]paletteCache
	sortedLightCache  []prefs.AppTheme
	sortedDarkCache   []prefs.AppTheme
	sortedCacheGen    uint64
	sortedCustomCount int
}

// Invalidate clears cached theme lists, palettes, and applied UI themes.
func (tc *ThemeCache) Invalidate() {
	if tc == nil {
		return
	}
	tc.CacheGen++
	tc.palettes = [2]paletteCache{}
	tc.sortedLightCache = nil
	tc.sortedDarkCache = nil
}

func (tc *ThemeCache) ensureBuiltin() []prefs.AppTheme {
	if tc.Builtin == nil {
		tc.Builtin, _ = BundledThemes()
	}
	return tc.Builtin
}

// SortedForAppearance returns built-in and custom themes matching the requested dark/light mode.
func (tc *ThemeCache) SortedForAppearance(themePrefs prefs.ThemePreferences, dark bool) []prefs.AppTheme {
	builtin := tc.ensureBuiltin()
	if tc.sortedCacheGen == tc.CacheGen && tc.sortedCustomCount == len(themePrefs.Custom) {
		if dark && tc.sortedDarkCache != nil {
			return tc.sortedDarkCache
		}
		if !dark && tc.sortedLightCache != nil {
			return tc.sortedLightCache
		}
	}
	appearance := "light"
	defaultID := "starlight-mist"
	if dark {
		appearance = "dark"
		defaultID = "obsidian-dusk"
	}
	themes := make([]prefs.AppTheme, 0, len(builtin)+len(themePrefs.Custom))
	for _, th := range builtin {
		if th.Appearance == appearance {
			themes = append(themes, th)
		}
	}
	for _, th := range themePrefs.Custom {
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
	tc.sortedCacheGen = tc.CacheGen
	tc.sortedCustomCount = len(themePrefs.Custom)
	if dark {
		tc.sortedDarkCache = themes
	} else {
		tc.sortedLightCache = themes
	}
	return themes
}

// FindTheme locates a built-in or custom theme by normalized ID.
func (tc *ThemeCache) FindTheme(themePrefs prefs.ThemePreferences, id string) (prefs.AppTheme, bool) {
	id = prefs.NormalizeThemeID(id)
	builtin := tc.ensureBuiltin()
	for i := range builtin {
		if builtin[i].ID == id {
			return builtin[i], true
		}
	}
	for i := range themePrefs.Custom {
		if themePrefs.Custom[i].ID == id {
			return themePrefs.Custom[i], true
		}
	}
	return prefs.AppTheme{}, false
}

// SelectTheme records the active theme ID for the theme's appearance.
func SelectTheme(themePrefs *prefs.ThemePreferences, t prefs.AppTheme) {
	if themePrefs == nil {
		return
	}
	if t.Appearance == "dark" {
		themePrefs.DarkID = t.ID
	} else {
		themePrefs.LightID = t.ID
	}
}

// DeleteTheme removes a custom theme ID, records a tombstone, and restores defaults if it was selected.
func DeleteTheme(themePrefs *prefs.ThemePreferences, id string) {
	if themePrefs == nil {
		return
	}
	id = prefs.NormalizeThemeID(id)
	themePrefs.Custom = slices.DeleteFunc(themePrefs.Custom, func(t prefs.AppTheme) bool { return t.ID == id })
	if strings.HasPrefix(id, "custom-") {
		if themePrefs.DeletedIDs == nil {
			themePrefs.DeletedIDs = make(map[string]int64)
		}
		themePrefs.DeletedIDs[id] = time.Now().UnixMilli()
	}
	if themePrefs.LightID == id {
		themePrefs.LightID = "starlight-mist"
	}
	if themePrefs.DarkID == id {
		themePrefs.DarkID = "obsidian-dusk"
	}
}

// IsOpen reports whether the theme editor modal or standalone window is active.
func (te *ThemeEditorState) IsOpen() bool {
	if te == nil {
		return false
	}
	return te.InWindowOpen || (te.Editor != nil && !te.Editor.IsDestroyed())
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

// ThemeCSSColor parses an `rgb(...)` CSS variable entry from a theme, returning fallback on miss.
func ThemeCSSColor(t prefs.AppTheme, key string, fallback style.Color) style.Color {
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
	return style.RGBA(uint8(r), uint8(g), uint8(b), alpha)
}

// Palette returns the resolved application palette, incorporating live editor preview when enabled.
func (tc *ThemeCache) Palette(themePrefs prefs.ThemePreferences, te *ThemeEditorState, dark bool, base kit.Palette) kit.Palette {
	return tc.PaletteWithPreview(themePrefs, te, dark, base, true)
}

// PaletteWithPreview resolves and caches the theme palette, optionally applying live theme editor draft colors.
func (tc *ThemeCache) PaletteWithPreview(themePrefs prefs.ThemePreferences, te *ThemeEditorState, dark bool, base kit.Palette, preview bool) kit.Palette {
	themeID := SelectedThemeID(themePrefs, dark)
	if preview && te != nil && te.IsOpen() && te.Preview && (te.Draft.Appearance == "dark") == dark {
		return tc.computePalette(themePrefs, te, dark, base, themeID, true)
	}
	last := &tc.palettes[lightOrDark(dark)]
	if !last.valid || last.cacheGen != tc.CacheGen || last.themeID != themeID || last.customCount != len(themePrefs.Custom) {
		*last = paletteCache{true, tc.CacheGen, themeID, len(themePrefs.Custom), tc.computePalette(themePrefs, te, dark, base, themeID, false)}
	}
	return last.palette
}

func lightOrDark(dark bool) int {
	if dark {
		return 1
	}
	return 0
}

// keptThemes is how many themes ThemeCache.Window keeps: the light and the dark
// one of some windows that stand on desktops with different settings.
const keptThemes = 8

// Window is the theme that comes from key, the same one as long as key is.
func (tc *ThemeCache) Window(key WindowThemeKey) WindowTheme {
	at := slices.IndexFunc(tc.built, func(b builtTheme) bool { return b.key == key })
	if at < 0 {
		tc.built = slices.Insert(tc.built, 0, builtTheme{key, newWindowTheme(key)})
		tc.built = tc.built[:min(len(tc.built), keptThemes)]
		return tc.built[0].WindowTheme
	}
	b := tc.built[at]
	copy(tc.built[1:at+1], tc.built[:at])
	tc.built[0] = b
	return b.WindowTheme
}

func newWindowTheme(key WindowThemeKey) WindowTheme {
	base, p := ui.LightTheme(), key.Palette
	if key.Dark {
		base = ui.DarkTheme()
	}
	t := *base
	t.Dark = key.Dark
	t.Background, t.Surface = p.Canvas, p.Pane
	t.SurfaceHover, t.SurfacePressed = p.Hover, p.Pressed
	t.Text, t.TextMuted = p.Text, p.Muted
	t.Selection, t.Border = p.Selection, p.Border
	t.Font, t.FontSize = key.Font, kit.FontBody
	t.Radius, t.Spacing = 7, 4
	accents := func(t *ui.Theme) {
		t.Accent, t.AccentHover, t.AccentPressed = p.Accent, p.Accent, p.Accent
		t.AccentText, t.Focus, t.Caret = p.AccentOnSolid, p.Accent, p.Accent
	}
	accents(&t)
	// The accent of the desktop is not that of the theme.
	out := t.WithPreferences(key.Desktop)
	accents(out)
	// What Kong draws itself has the stronger borders and texts too.
	if key.Desktop.HighContrast {
		p.Muted, p.Border, p.Rim = out.TextMuted, out.Border, out.Border
	}
	return WindowTheme{Theme: out, Palette: p, Metrics: kit.Metrics(key.Compact)}
}

func (tc *ThemeCache) computePalette(themePrefs prefs.ThemePreferences, te *ThemeEditorState, dark bool, p kit.Palette, themeID string, livePreview bool) kit.Palette {
	t, ok := tc.FindTheme(themePrefs, themeID)
	if !ok {
		return p
	}
	if livePreview && te != nil {
		t = te.Draft
	}
	bg := style.Hex(t.Source.Background)
	fg := style.Hex(t.Source.Foreground)
	accent := style.Hex(t.Source.Cursor)
	p.Canvas = ThemeCSSColor(t, "--super-bg", bg)
	p.Pane = ThemeCSSColor(t, "--super-pane", bg.Mix(fg, .025))
	p.SurfaceRaised = ThemeCSSColor(t, "--super-raised", bg.Mix(fg, .05))
	p.SurfaceSubtle = ThemeCSSColor(t, "--super-sidebar", bg.Mix(fg, .035))
	p.Text = ThemeCSSColor(t, "--super-text", fg)
	p.Muted = ThemeCSSColor(t, "--super-text-secondary", fg.Mix(bg, .45))
	p.Tertiary = ThemeCSSColor(t, "--super-text-tertiary", fg.Mix(bg, .6))
	p.Accent = ThemeCSSColor(t, "--super-accent", accent)
	p.AccentContainer = ThemeCSSColor(t, "--super-accent-container", p.Accent.Mix(p.Canvas, .86))
	p.AccentOnContainer = ThemeCSSColor(t, "--super-accent-on-container", p.Accent)
	p.AccentOnSolid = ThemeCSSColor(t, "--super-accent-on-solid", style.Hex("#ffffff"))
	p.Selection = ThemeCSSColor(t, "--super-selection", style.Hex(t.Source.SelectionBackground))
	p.SelectionForeground = ThemeCSSColor(t, "--super-selection-foreground", style.Hex(t.Source.SelectionForeground))
	p.Border = ThemeCSSColor(t, "--super-border", fg.Alpha(.14))
	p.BorderStrong = ThemeCSSColor(t, "--super-border-strong", fg.Alpha(.24))
	p.Hover = ThemeCSSColor(t, "--super-hover", fg.Alpha(.048))
	p.Pressed = ThemeCSSColor(t, "--super-selected", fg.Alpha(.085))
	p.Selected = ThemeCSSColor(t, "--super-control-on-overlay", fg.Alpha(.10))
	p.SelectedInactive = ThemeCSSColor(t, "--super-control", fg.Alpha(.04))
	p.Danger = ThemeCSSColor(t, "--super-danger", style.Hex("#c04e56"))
	p.DangerContainer = ThemeCSSColor(t, "--super-danger-container", p.Danger.Mix(p.Canvas, .86))
	p.DangerOnContainer = ThemeCSSColor(t, "--super-danger-on-container", p.Danger)
	p.Success = ThemeCSSColor(t, "--super-success", style.Hex("#4a8f56"))
	p.SuccessContainer = ThemeCSSColor(t, "--super-success-container", p.Success.Mix(p.Canvas, .86))
	p.SuccessOnContainer = ThemeCSSColor(t, "--super-success-on-container", p.Success)
	p.Warning = ThemeCSSColor(t, "--super-warning", style.Hex("#a67e28"))
	p.WarningContainer = ThemeCSSColor(t, "--super-warning-container", p.Warning.Mix(p.Canvas, .86))
	p.WarningOnContainer = ThemeCSSColor(t, "--super-warning-on-container", p.Warning)
	p.Info = ThemeCSSColor(t, "--super-info", style.Hex("#4a6fc0"))
	p.InfoContainer = ThemeCSSColor(t, "--super-info-container", p.Info.Mix(p.Canvas, .86))
	p.InfoOnContainer = ThemeCSSColor(t, "--super-info-on-container", p.Info)
	switch t.ID {
	case "starlight-mist":
		p.PixelSecondary = style.Hex("#7c4dff")
		p.PixelTertiary = style.Hex("#2589bd")
	case "obsidian-dusk":
		p.PixelSecondary = style.Hex("#a78bfa")
		p.PixelTertiary = style.Hex("#67e8f9")
	default:
		if len(t.Source.ANSI) >= 15 {
			if dark {
				p.PixelSecondary = style.Hex(t.Source.ANSI[13]).Mix(p.Accent, 0.18)
				p.PixelTertiary = style.Hex(t.Source.ANSI[14]).Mix(p.Info, 0.22)
			} else {
				p.PixelSecondary = style.Hex(t.Source.ANSI[5]).Mix(p.Accent, 0.18)
				p.PixelTertiary = style.Hex(t.Source.ANSI[6]).Mix(p.Info, 0.25)
			}
		} else {
			p.PixelSecondary = p.Accent.Mix(p.Info, 0.50)
			p.PixelTertiary = p.Info
		}
	}
	optics := kit.Colors(dark)
	p.ShellTint, p.PaneTint, p.NavigationGlassTint = optics.ShellTint, optics.PaneTint, optics.NavigationGlassTint
	if t.ID != "warm-clay-light" && t.ID != "warm-clay-dark" && t.ID != "starlight-mist" && t.ID != "obsidian-dusk" {
		shellBase := p.Canvas
		paneBase := p.Pane
		if !dark {
			shellBase = shellBase.Mix(style.Hex("#ffffff"), .50)
			shellBase.R = min(uint8(254), shellBase.R)
			shellBase.G = min(uint8(254), shellBase.G)
			shellBase.B = min(uint8(254), shellBase.B)
			paneBase = paneBase.Mix(style.Hex("#ffffff"), .35)
		}
		p.ShellTint = style.RGBA(shellBase.R, shellBase.G, shellBase.B, float32(optics.ShellTint.A)/255)
		p.PaneTint = style.RGBA(paneBase.R, paneBase.G, paneBase.B, float32(optics.PaneTint.A)/255)
	}
	return p
}
