package settings

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

type ThemeEditorState struct {
	Editor       *mygo.Window
	InWindowOpen bool
	Draft        prefs.AppTheme
	Original     prefs.AppTheme
	DefaultName  bool
	Preview      bool
	ShowPalette  bool
	ColorValues  [22]style.Color
	ColorText    [22]string
}

func isCustomTheme(t prefs.AppTheme) bool { return strings.HasPrefix(t.ID, "custom-") }

func newThemeID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("custom-%x", b)
}

func SelectedThemeID(p prefs.ThemePreferences, dark bool) string {
	if dark {
		if p.DarkID != "" {
			return prefs.NormalizeThemeID(p.DarkID)
		}
		return "obsidian-dusk"
	}
	if p.LightID != "" {
		return prefs.NormalizeThemeID(p.LightID)
	}
	return "starlight-mist"
}

func NormalizeThemeHex(value string) (string, error) {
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

// stripDark reports whether the strip of themes shows those for dark windows:
// what the user last looked at there, or else what the windows are.
func (s *Controller) stripDark() bool {
	switch s.Window.ThemeStripMode {
	case "light":
		return false
	case "dark":
		return true
	}
	return s.TargetPreviewDark()
}

// themeStrip are all themes for light or dark windows, side by side.
func (s *page) themeStrip(p kit.Palette, card style.Color) {
	tx := s.host.Tx()
	kit.SettingsHeadingRow(p, tx.AppearanceThemeHeading(), func() {
		ui.Box().Style(style.Grow(1))
		segments("themes-strip-mode", tx.AppearanceThemeHeading(), func() int { return int(kit.BoolToFloat(s.stripDark())) }, func(i int) {
			s.Window.ThemeStripMode = []string{"light", "dark"}[i]
		}, tx.SchemeLight(), tx.SchemeDark()).Style(style.MinWidth(120))
	}, false)
	kit.SettingsBleedCard(card, func() {
		ui.DynamicOn(live.Of(s.stripDark), func(dark bool) {
			ui.ScrollView().Key("themes").Style(style.Direction(style.Horizontal), style.Overflow(style.ScrollX), style.Width(style.Fill), style.Height(120)).ScrollbarAxes(false, false).Children(func() {
				ui.Row().Style(style.Gap(10), style.Padding(10, 16)).Children(func() {
					live.Each(func() []prefs.AppTheme { return s.host.SortedThemesForAppearance(dark) }, func(th prefs.AppTheme) string { return th.ID }, func(_ string, th func() prefs.AppTheme) {
						s.themeTile(live.Read(th), p)
					})
				})
			})
		})
	})
}

func (s *Controller) renderCustomThemesAdvancedCard(p kit.Palette, card style.Color) {
	tx := s.host.Tx()
	openNewTheme := func(dark bool) {
		appearance := "light"
		baseID := "starlight-mist"
		if dark {
			appearance = "dark"
			baseID = "obsidian-dusk"
		}
		th, ok := s.host.FindTheme(baseID)
		if !ok {
			th = newImportedThemePlaceholder(tx.ThemesUntitled())
		}
		th.ID = ""
		th.Name = tx.ThemesUntitled()
		th.Appearance = appearance
		s.OpenThemeEditor(th)
		s.ThemeEditor.DefaultName = true
	}
	kit.SettingsCard(card, func() {
		kit.SettingsRow(p, tx.AppearanceCustomThemesTitle(), tx.AppearanceCustomThemesDesc(), func() {
			ui.Row().Style(style.Gap(6), style.Align(style.Center), style.Wrap(true)).Children(func() {
				kit.SettingsButton("new-light", p, tx.ThemesNewLight()).OnClick(func() { openNewTheme(false) })
				kit.SettingsButton("new-dark", p, tx.ThemesNewDark()).OnClick(func() { openNewTheme(true) })
				kit.SettingsButton("themes-import", p, tx.ThemesImportButton()).OnClick(func() {
					if imported, ok := s.host.ImportThemeFile(); ok {
						s.OpenThemeEditor(imported)
					}
				})
			})
		})
	})
}

func newImportedThemePlaceholder(name string) prefs.AppTheme {
	return prefs.AppTheme{
		Name: name, Appearance: "dark",
		Source: prefs.ThemeSource{
			Background: "#000000", Foreground: "#ffffff", Cursor: "#ffffff", CursorText: "#000000",
			SelectionBackground: "#444444", SelectionForeground: "#ffffff",
			ANSI: []string{
				"#000000", "#800000", "#008000", "#808000", "#000080", "#800080", "#008080", "#c0c0c0",
				"#808080", "#ff0000", "#00ff00", "#ffff00", "#0000ff", "#ff00ff", "#00ffff", "#ffffff",
			},
			PaletteGenerate:   true,
			PaletteHarmonious: true,
			PaletteBase:       map[string]json.RawMessage{},
			PaletteOverrides:  map[string]json.RawMessage{},
		},
	}
}

func (s *page) themeTile(th prefs.AppTheme, p kit.Palette) {
	tx := s.host.Tx()
	chosen := live.Of(func() bool { return SelectedThemeID(s.host.Prefs().Themes, th.Appearance == "dark") == th.ID })
	fg := style.Hex(th.Source.Foreground)
	ui.Column().Style(style.Width(120), style.Gap(6), style.Align(style.Center)).Children(func() {
		b := ui.ButtonBase().Key("select").Group().Label(tx.ThemesSelectLabel(th.Name)).AccessSelected(chosen).
			Style(style.Width(120), style.Height(74), style.Radius(8), style.Padding(8, 10), style.Direction(style.Vertical), style.Align(style.Stretch), style.Justify(style.SpaceBetween),
				style.Background(style.Hex(th.Source.Background)), style.BorderWidth(1), style.BorderColor(p.Text.Alpha(.14)), hoverEdge(chosen, p.Text.Alpha(.26)))
		b.Children(func() {
			ui.Row().Style(style.Gap(5)).Children(func() {
				ui.Text("Aa").Style(style.FontSize(kit.FontDisplay), style.TextColor(fg))
				ui.Box().Style(style.Grow(1))
				ui.Text("~/").Style(style.FontSize(kit.FontBody), style.Padding(3), style.Radius(3), style.Background(fg.Alpha(.2)), style.TextColor(fg))
				ui.Box().Style(style.Width(10), style.Height(22), style.Radius(3), style.Background(style.Hex(th.Source.Cursor)))
			})
			ui.Row().Style(style.Gap(-3)).Children(func() {
				for _, hex := range th.Source.ANSI[:min(8, len(th.Source.ANSI))] {
					ui.Box().Style(style.Width(14), style.Height(14), style.Radius(7), style.Background(style.Hex(hex)))
				}
			})
			chosenRing(p.Accent, chosen, 3, 10)
		})
		b.OnClick(func() { s.host.SelectTheme(th) })
		s.host.AttachAdaptiveContextMenuLazy(p, b, "theme-card-actions-"+th.ID, th.Name, func() []kit.ActionSheetItem { return s.themeActions(tx, th) })
		ui.Text(th.Name).Style(style.FontSize(kit.FontLabel), style.SingleLine(true), style.MaxWidth(120), style.TextColor(p.Muted), kit.Holds(chosen, style.FontWeight(kit.WeightStrong), style.TextColor(p.Text)))
	})
}

func (s *Controller) themeActions(tx locales.Messages, th prefs.AppTheme) []kit.ActionSheetItem {
	items := []kit.ActionSheetItem{{Label: tx.ThemesDuplicate(), Icon: &kit.CopyIcon, Run: func() {
		cp := prefs.CloneTheme(th)
		cp.ID = ""
		cp.Name = tx.ThemesCopySuffix(cp.Name)
		s.OpenThemeEditor(cp)
	}}}
	if isCustomTheme(th) {
		items = append(items,
			kit.ActionSheetItem{Label: tx.ThemesEdit(), Icon: &kit.WSEditIcon, Run: func() { s.OpenThemeEditor(th) }},
			kit.ActionSheetItem{Separator: true},
			kit.ActionSheetItem{Label: tx.ThemesDelete(), Icon: &kit.AgentTrashIcon, Destructive: true, Run: func() { s.host.DeleteTheme(th.ID) }},
		)
	}
	return items
}

func themeSourceFields(s *prefs.ThemeSource) []*string {
	fields := []*string{&s.Background, &s.Foreground, &s.Cursor, &s.CursorText, &s.SelectionBackground, &s.SelectionForeground}
	for i := range s.ANSI {
		fields = append(fields, &s.ANSI[i])
	}
	return fields
}

func (te *ThemeEditorState) SyncColors() {
	for i, f := range themeSourceFields(&te.Draft.Source) {
		if i >= 22 {
			break
		}
		te.ColorValues[i] = style.Hex(*f)
		te.ColorText[i] = *f
	}
}

func (s *Controller) OpenThemeEditor(t prefs.AppTheme) {
	te := &s.ThemeEditor
	if te.InWindowOpen {
		return
	}
	if te.Editor != nil && !te.Editor.IsDestroyed() {
		te.Editor.Focus()
		return
	}
	te.Draft = prefs.CloneTheme(t)
	te.Original = prefs.CloneTheme(t)
	te.ShowPalette = false
	te.closed()
	te.SyncColors()
	if !s.host.PlatformDesktop() || s.Window.InWindowOpen {
		te.InWindowOpen = true
		return
	}
	te.Editor = s.host.OpenThemeEditorWindow(s.ThemeEditorView, func(w *mygo.Window) {
		if te.Editor == w {
			te.Editor = nil
			te.closed()
			s.host.InvalidateAllWindows()
		}
	})
}

func (s *Controller) CloseThemeEditor() {
	te := &s.ThemeEditor
	if te.InWindowOpen {
		te.InWindowOpen = false
		te.closed()
	}
	if te.Editor != nil {
		te.Editor.Close()
	}
}

// closed forgets what counts only while the editor is open. The windows go back
// from the draft to the theme that is chosen.
func (te *ThemeEditorState) closed() { te.DefaultName, te.Preview = false, false }

// renderThemeEditorDialog is the editor where it has no window of its own.
func (s *Controller) renderThemeEditorDialog(p kit.Palette) {
	_, ground, _, _, _, _, _, _ := kit.SettingsSurfacesFor(kit.Theme())
	height := live.Of(func() float32 {
		vp := s.host.Viewport()
		return min(520, max(280, vp.WindowH-vp.SafeTop-vp.SafeBottom-16))
	})
	kit.Dialog(live.Field(func() *bool { return &s.ThemeEditor.InWindowOpen }), kit.DialogOpts{
		Key: "theme-editor-in-window", Title: s.host.Tx().ThemesWindowTitle(), Width: 744, Radius: kit.Metrics(false).WindowRadius,
		Ground: ground, Edge: p.Border, Shade: .48, Shut: s.CloseThemeEditor,
	}, func(panel ui.Element, _ kit.DialogRoom) {
		panel.Style(style.Height(height))
		s.renderThemeEditorBody(p, true)
	})
}

// ThemeEditorView shows the editor in a window of its own.
func (s *Controller) ThemeEditorView() {
	t, p, _ := s.host.WindowTheme()
	_, ground, _, _, _, _, _, _ := kit.SettingsSurfacesFor(t)
	ui.Current().Root().Style(style.Background(ground))
	ui.Shortcut(0, ui.KeyEscape, s.CloseThemeEditor)
	s.renderThemeEditorBody(p, false)
}

func (s *Controller) renderThemeEditorBody(p kit.Palette, inWindow bool) {
	bar, _, card, _, _, _, _, _ := kit.SettingsSurfacesFor(kit.Theme())
	line := func() {
		ui.Box().Style(style.Height(1), style.Width(style.Fill), style.NoShrink(true), style.Background(p.Text.Alpha(.08)))
	}
	ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
		s.themeEditorHeader(p, bar, inWindow)
		line()
		ui.ScrollView().Key("theme-editor-scroll").Style(style.Grow(1), style.MinHeight(0)).Children(func() {
			ui.Column().Style(style.Padding(18, 24, 24, 24)).Children(func() {
				s.themeEditorColors(p, card, inWindow)
				s.themeEditorPalette(p, card)
			})
		})
		line()
		s.themeEditorFooter(p, bar)
	})
}

func (s *Controller) themeEditorHeader(p kit.Palette, bar style.Color, inWindow bool) {
	tx, te := s.host.Tx(), &s.ThemeEditor
	_, _, _, _, _, track, _, _ := kit.SettingsSurfacesFor(kit.Theme())
	hdr := ui.Row().Style(style.MinHeight(56), style.NoShrink(true), style.Padding(8, 20), style.Gap(10), style.Wrap(true), style.AlignContent(style.Center), style.Background(bar))
	if !inWindow && s.host.PlatformDesktop() {
		c := ui.Current()
		hdr.DragWindow().Style(style.PaddingRight(func() float32 {
			if buttons := float32(c.TitleBar().Get().Right); buttons > 0 {
				return max(20, buttons+12)
			}
			return 20
		}))
	}
	hdr.Children(func() {
		ui.Text(tx.ThemeEditorNameLabel()).Style(style.FontSize(kit.FontBody), style.FontWeight(kit.WeightMedium), style.TextColor(p.Text))
		kit.SettingsTextField("theme-name", live.Field(func() *string { return &te.Draft.Name }), tx.ThemeEditorNameAcc(), "", 220).
			OnChange(func() { te.DefaultName = false }).Style(style.FontSize(kit.FontBody))
		ui.Box().Style(style.Grow(1))
		ui.Row().Style(style.Height(22), style.Radius(6), style.Padding(0, 9), style.Background(track), style.BorderWidth(1), style.BorderColor(p.Text.Alpha(.10))).Children(func() {
			ui.Text(live.Of(func() string {
				if te.Draft.Appearance == "dark" {
					return tx.ThemeEditorDark()
				}
				return tx.ThemeEditorLight()
			})).Style(style.FontSize(kit.FontLabel), style.FontWeight(kit.WeightMedium), style.TextColor(p.Muted), style.SingleLine(true))
		})
	})
}

func (s *Controller) themeEditorColors(p kit.Palette, card style.Color, inWindow bool) {
	tx, te := s.host.Tx(), &s.ThemeEditor
	kit.SettingsHeadingRow(p, tx.ThemeEditorColors(), func() {
		ui.Text(tx.ThemeEditorPreview()).Style(style.FontSize(kit.FontBody), style.TextColor(p.Text))
		kit.SettingsSwitch(live.Field(func() *bool { return &te.Preview })).Key("theme-preview").Label(tx.ThemeEditorPreview())
	}, true)
	group := func(title string, first int, names ...string) {
		ui.Column().Style(style.Gap(8)).Children(func() {
			ui.Text(title).Style(style.FontSize(kit.FontLabel), style.FontWeight(kit.WeightMedium), style.TextColor(p.Muted))
			ui.Row().Style(style.Wrap(true), style.Gap(6)).Children(func() {
				for i, name := range names {
					s.themeColorField(p, card, first+i, name)
					if first == 0 && !inWindow && (i == 1 || i == 3) {
						ui.Box().Style(style.Width(12), style.NoShrink(true))
					}
				}
			})
		})
	}
	ansi := []string{tx.ThemeEditorAnsiBlack(), tx.ThemeEditorAnsiRed(), tx.ThemeEditorAnsiGreen(), tx.ThemeEditorAnsiYellow(), tx.ThemeEditorAnsiBlue(), tx.ThemeEditorAnsiMagenta(), tx.ThemeEditorAnsiCyan(), tx.ThemeEditorAnsiWhite()}
	kit.SettingsCard(card, func() {
		ui.Column().Style(style.Padding(14, 0), style.Gap(14)).Children(func() {
			group(tx.ThemeEditorTerminal(), 0, tx.ThemeEditorBackground(), tx.ThemeEditorText(), tx.ThemeEditorCursor(), tx.ThemeEditorCursorText(), tx.ThemeEditorSelection(), tx.ThemeEditorSelectedText())
			group(tx.ThemeEditorAnsiStandard(), 6, ansi...)
			group(tx.ThemeEditorAnsiBright(), 14, ansi...)
		})
	})
}

func (s *Controller) themeEditorPalette(p kit.Palette, card style.Color) {
	tx, te := s.host.Tx(), &s.ThemeEditor
	kit.SettingsHeading(p, tx.ThemeEditorExtendedPalette())
	kit.SettingsCard(card, func() {
		kit.SettingsRow(p, tx.ThemeEditorAutoRegenerate(), tx.ThemeEditorAutoRegenerateDesc(), func() {
			kit.SettingsSwitch(live.Field(func() *bool { return &te.Draft.Source.PaletteGenerate })).Key("theme-auto-regen").Label(tx.ThemeEditorAutoRegenerate()).OnChange(func() {
				if te.Draft.Source.PaletteGenerate {
					RegenerateThemePalette(&te.Draft)
				}
			})
		})
		kit.SettingsRule(p)
		reverse := live.Via(func() bool { return !te.Draft.Source.PaletteHarmonious }, func(on bool) {
			te.Draft.Source.PaletteHarmonious = !on
			RegenerateThemePalette(&te.Draft)
		})
		kit.SettingsRow(p, tx.ThemeEditorReversePalette(), tx.ThemeEditorReversePaletteDesc(), func() {
			kit.SettingsSwitch(reverse).Key("theme-reverse-palette").Label(tx.ThemeEditorReversePalette())
		})
		kit.SettingsRule(p)
		ui.Column().Style(style.Padding(10, 0), style.Gap(10)).Children(func() {
			ui.Row().Children(func() {
				kit.SettingsButton("theme-show-palette", p, tx.ThemeEditorShowPalette()).OnClick(func() { te.ShowPalette = !te.ShowPalette })
			})
			live.Show(func() bool { return te.ShowPalette }, func() { themePaletteGrid(&te.Draft) })
		})
	})
}

func (s *Controller) themeEditorFooter(p kit.Palette, bar style.Color) {
	tx, te := s.host.Tx(), &s.ThemeEditor
	ui.Row().Style(style.MinHeight(54), style.NoShrink(true), style.Padding(6, 20), style.Gap(8), style.Wrap(true), style.AlignContent(style.Center), style.Background(bar)).Children(func() {
		kit.SettingsButton("theme-revert", p, tx.ThemeEditorRevert()).OnClick(func() {
			te.Draft = prefs.CloneTheme(te.Original)
			te.SyncColors()
		})
		ui.Box().Style(style.Grow(1))
		kit.SettingsButton("theme-cancel", p, tx.ThemeEditorCancel()).OnClick(s.CloseThemeEditor)
		kit.SettingsPrimaryButton("theme-save-apply", p, tx.ThemeEditorSaveApply()).Disabled(live.Of(func() bool { return !te.validDraft() })).OnClick(s.saveThemeDraft)
	})
}

// saveThemeDraft keeps the draft as a theme of the user's, and has the windows
// take it on.
func (s *Controller) saveThemeDraft() {
	themes := &s.host.Prefs().Themes
	saved := prefs.CloneTheme(s.ThemeEditor.Draft)
	saved.Name = strings.TrimSpace(saved.Name)
	if !isCustomTheme(saved) {
		saved.ID = newThemeID()
	}
	if at := slices.IndexFunc(themes.Custom, func(t prefs.AppTheme) bool { return t.ID == saved.ID }); at < 0 {
		themes.Custom = append(themes.Custom, saved)
	} else {
		themes.Custom[at] = saved
	}
	if themes.DeletedIDs != nil {
		delete(themes.DeletedIDs, saved.ID)
		if len(themes.DeletedIDs) == 0 {
			themes.DeletedIDs = nil
		}
	}
	s.host.SelectTheme(saved)
	s.CloseThemeEditor()
}

func (s *Controller) themeColorField(p kit.Palette, card style.Color, index int, name string) {
	te := &s.ThemeEditor
	_, _, _, ground, _, _, _, _ := kit.SettingsSurfacesFor(kit.Theme())
	if !kit.IsDark() {
		ground = card.Mix(p.Text, .028)
	}
	value := live.Field(func() *style.Color { return &te.ColorValues[index] })
	ui.Column().Key(fmt.Sprint("color-", index)).Style(style.Grow(1), style.Basis(68), style.MinWidth(68), style.Gap(5)).Children(func() {
		ui.Text(name).Style(style.FontSize(kit.FontCaption), style.SingleLine(true), style.TextColor(p.Muted))
		ui.ColorWell(value).Label(name).Style(style.Padding(0), style.Width(style.Fill), style.Height(26), style.Radius(6), style.Overflow(style.Clip),
			style.Background(value), style.BorderWidth(1), style.BorderColor(p.Text.Alpha(.20))).OnChange(func() {
			v := te.ColorValues[index]
			te.ColorText[index] = fmt.Sprintf("#%02x%02x%02x", v.R, v.G, v.B)
			s.ThemeColorChanged(index)
		})
		ui.TextInput(live.Field(func() *string { return &te.ColorText[index] })).OnChange(func() {
			if hex, err := NormalizeThemeHex(te.ColorText[index]); err == nil {
				te.ColorValues[index] = style.Hex(hex)
				s.ThemeColorChanged(index)
			}
		}).Label(s.host.Tx().ThemeEditorHexAcc(name, index)).Style(style.Width(style.Fill), style.MinWidth(0), style.Height(24), style.FontSize(kit.FontCaption), style.Padding(0, 6), style.Radius(5),
			style.Background(ground), style.BorderWidth(1), style.BorderColor(p.Text.Alpha(.18)))
	})
}

func (s *Controller) ThemeColorChanged(index int) {
	te := &s.ThemeEditor
	fields := themeSourceFields(&te.Draft.Source)
	hex, err := NormalizeThemeHex(te.ColorText[index])
	if err != nil {
		return
	}
	*fields[index] = hex
	RebuildThemeDerivedColors(&te.Draft)
	if te.Draft.Source.PaletteGenerate {
		RegenerateThemePalette(&te.Draft)
	} else if index >= 6 && len(te.Draft.Palette) == 256 {
		c := style.Hex(hex)
		te.Draft.Palette[index-6] = prefs.ThemeColor{ColorSpace: "srgb", Red: float64(c.R) / 255, Green: float64(c.G) / 255, Blue: float64(c.B) / 255, Alpha: 1}
	}
}

// RegenerateThemePalette interpolates the edited ANSI colors into the 256-color
// palette. Bundled palettes are preserved exactly until a source color is edited.
func RegenerateThemePalette(t *prefs.AppTheme) {
	palette := make([]prefs.ThemeColor, 256)
	color := func(hex string) prefs.ThemeColor {
		c := style.Hex(hex)
		return prefs.ThemeColor{ColorSpace: "srgb", Red: float64(c.R) / 255, Green: float64(c.G) / 255, Blue: float64(c.B) / 255, Alpha: 1}
	}
	for i, hex := range t.Source.ANSI {
		palette[i] = color(hex)
	}
	bg := style.Hex(t.Source.Background)
	fg := style.Hex(t.Source.Foreground)
	for i := 16; i < 232; i++ {
		n := i - 16
		r, g, b := n/36, (n/6)%6, n%6
		red := style.Hex(t.Source.ANSI[1]).Mix(style.Hex(t.Source.ANSI[9]), float32(r)/5)
		green := style.Hex(t.Source.ANSI[2]).Mix(style.Hex(t.Source.ANSI[10]), float32(g)/5)
		blue := style.Hex(t.Source.ANSI[4]).Mix(style.Hex(t.Source.ANSI[12]), float32(b)/5)
		// Blend the three channel families into a background-to-foreground ramp.
		c := style.RGB(red.R, green.G, blue.B).Mix(bg, .16).Mix(fg, float32(r+g+b)/150)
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
			if hex, err = NormalizeThemeHex(hex); err == nil {
				palette[index] = color(hex)
			}
		}
	}
	t.Palette = palette
}

// themePaletteGrid shows the 256 colors of t.
func themePaletteGrid(t *prefs.AppTheme) {
	live.Sync(func() {
		if len(t.Palette) != 256 {
			RegenerateThemePalette(t)
		}
	})
	ui.Column().Style(style.Gap(2)).Children(func() {
		for row := range 16 {
			ui.Row().Style(style.Gap(2)).Children(func() {
				for col := range 16 {
					at := row*16 + col
					ui.Box().Style(style.Height(16), style.Grow(1), style.Background(live.Of(func() style.Color {
						v := t.Palette[at]
						return style.RGBA(uint8(v.Red*255), uint8(v.Green*255), uint8(v.Blue*255), float32(v.Alpha))
					}))).Tooltip(fmt.Sprint(at))
				}
			})
		}
	})
}

func (te *ThemeEditorState) validDraft() bool {
	if strings.TrimSpace(te.Draft.Name) == "" {
		return false
	}
	for _, hex := range te.ColorText {
		if _, err := NormalizeThemeHex(hex); err != nil {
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

// RebuildThemeDerivedColors synchronizes custom theme data using Kong's sRGB
// mixing rules. It does not reproduce the reference app's palette-generation algorithm.
func RebuildThemeDerivedColors(t *prefs.AppTheme) {
	bg, fg, accent := style.Hex(t.Source.Background), style.Hex(t.Source.Foreground), style.Hex(t.Source.Cursor)
	colors := map[string]style.Color{
		"canvas": bg, "terminalBackground": bg, "surfaceSubtle": bg.Mix(fg, .02), "surfaceRaised": bg.Mix(fg, .05), "surface": bg.Mix(fg, .025),
		"strokeSubtle": fg.Alpha(.14), "stroke": fg.Alpha(.22), "scrollbarHover": fg.Alpha(.3),
		"controlHover": fg.Alpha(.048), "control": fg.Alpha(.023), "controlOnOverlay": fg.Alpha(.10), "controlPressed": fg.Alpha(.085),
		"content": fg, "contentSecondary": fg.Mix(bg, .45), "contentTertiary": fg.Mix(bg, .6),
		"selection": style.Hex(t.Source.SelectionBackground), "selectionForeground": style.Hex(t.Source.SelectionForeground),
		"terminalForeground": fg, "terminalCursor": accent, "terminalSelection": style.Hex(t.Source.SelectionBackground), "terminalSelectionForeground": style.Hex(t.Source.SelectionForeground),
	}
	family := func(name string, c style.Color) {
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
		family(name, style.Hex(t.Source.ANSI[index]))
	}
	colors["dangerBg"] = bg.Mix(style.Hex(t.Source.ANSI[1]), .1)
	for i, hex := range t.Source.ANSI {
		colors["terminalAnsi"+strconv.Itoa(i)] = style.Hex(hex)
	}
	t.Semantic = make(map[string]prefs.ThemeColor, len(themeDerivedTokens))
	t.CSSVariables = make(map[string]string, len(themeDerivedTokens))
	t.DisplayP3Variables = make(map[string]string, len(themeDerivedTokens))
	for _, token := range themeDerivedTokens {
		c := colors[token.semantic]
		alpha := float64(c.A) / 255
		t.Semantic[token.semantic] = prefs.ThemeColor{ColorSpace: "srgb", Red: float64(c.R) / 255, Green: float64(c.G) / 255, Blue: float64(c.B) / 255, Alpha: alpha}
		rgb := fmt.Sprintf("%d %d %d", c.R, c.G, c.B)
		if c.A < 255 {
			t.CSSVariables[token.css] = fmt.Sprintf("rgb(%s / %.6f)", rgb, alpha)
		} else if token.fullColor {
			t.CSSVariables[token.css] = "rgb(" + rgb + ")"
		} else {
			t.CSSVariables[token.css] = rgb
		}
		t.DisplayP3Variables[token.css] = ThemeP3CSS(c)
	}
	t.Source.DisplayP3 = make(map[string]json.RawMessage, 7)
	for key, hex := range map[string]string{"background": t.Source.Background, "foreground": t.Source.Foreground, "cursor": t.Source.Cursor, "cursorText": t.Source.CursorText, "selectionBackground": t.Source.SelectionBackground, "selectionForeground": t.Source.SelectionForeground} {
		value, _ := json.Marshal(ThemeP3CSS(style.Hex(hex)))
		t.Source.DisplayP3[key] = value
	}
	ansi := make(map[string]string, len(t.Source.ANSI))
	for i, hex := range t.Source.ANSI {
		ansi[strconv.Itoa(i)] = ThemeP3CSS(style.Hex(hex))
	}
	value, _ := json.Marshal(ansi)
	t.Source.DisplayP3["ansi"] = value
}

// ThemeP3CSS converts the same physical sRGB color into Display P3 coordinates.
// The transfer functions and matrix match MyGo v0.9.0 internal/gamut/gamut.go.
func ThemeP3CSS(c style.Color) string {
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
