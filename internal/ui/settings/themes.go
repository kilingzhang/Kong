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
	"github.com/egoist/mygo/ui"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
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
	ColorValues  [22]ui.Color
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

func (s *Controller) themesSingleStripSection(c *ui.Context, p kit.Palette, card ui.Color) {
	t := c.Theme()
	tx := s.host.Tx(c)
	prefDoc := s.host.Prefs()
	_, _, _, mMotion, _ := s.host.AppearanceMirrors()
	showDark := t.Dark
	switch s.Window.ThemeStripMode {
	case "light":
		showDark = false
	case "dark":
		showDark = true
	default:
		switch prefDoc.Interface.Scheme {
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
	kit.SettingsHeadingRow(c, p, tx.AppearanceThemeHeading(), func() {
		ui.Box(c).Grow(1)
		kit.SettingsSegmented(c, c.Key("themes-strip-mode"), kit.MotionMode(*mMotion), &modeIdx, tx.SchemeLight(), tx.SchemeDark()).
			Label(tx.AppearanceThemeHeading()).
			MinWidth(120).
			OnChange(func() {
				if modeIdx == 0 {
					s.Window.ThemeStripMode = "light"
				} else {
					s.Window.ThemeStripMode = "dark"
				}
			})
	}, false)
	appearance := "light"
	if showDark {
		appearance = "dark"
	}
	kit.SettingsBleedCard(c, card, func() {
		ui.ScrollHorizontal(c.Key("themes-"+appearance)).FillWidth().Height(120).ScrollbarAxes(false, false).Children(func() {
			ui.Row(c).Gap(10).Padding(10, 16, 10, 16).Children(func() {
				for _, theme := range s.host.SortedThemesForAppearance(showDark) {
					s.themeTile(c, theme, p)
				}
			})
		})
	})
}

func (s *Controller) renderCustomThemesAdvancedCard(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := s.host.Tx(c)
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
	kit.SettingsCard(c, card, func() {
		kit.SettingsRow(c, p, tx.AppearanceCustomThemesTitle(), tx.AppearanceCustomThemesDesc(), func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
				kit.SettingsButton(c, "new-light", p, tx.ThemesNewLight()).OnClick(func() { openNewTheme(false) })
				kit.SettingsButton(c, "new-dark", p, tx.ThemesNewDark()).OnClick(func() { openNewTheme(true) })
				kit.SettingsButton(c, "themes-import", p, tx.ThemesImportButton()).OnClick(func() {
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

func (s *Controller) themeTile(c *ui.Context, th prefs.AppTheme, p kit.Palette) {
	t := c.Theme()
	tx := s.host.Tx(c)
	prefDoc := s.host.Prefs()
	selected := SelectedThemeID(prefDoc.Themes, th.Appearance == "dark") == th.ID
	ui.Column(c.Key(th.ID)).Width(120).Gap(6).AlignItems(ui.Center).Children(func() {
		b := ui.ButtonBase(c.Key("select")).Size(120, 74).Radius(8).Clip().Padding(8, 10).
			Background(ui.Hex(th.Source.Background)).Label(tx.ThemesSelectLabel(th.Name)).AccessSelected(selected)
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
					ui.Text(c, "Aa").FontSize(kit.FontDisplay).TextColor(ui.Hex(th.Source.Foreground))
					ui.Box(c).Grow(1)
					ui.Text(c, "~/").FontSize(kit.FontBody).Padding(3).Radius(3).Background(ui.Hex(th.Source.Foreground).Alpha(.2)).TextColor(ui.Hex(th.Source.Foreground))
					ui.Box(c).Size(10, 22).Radius(3).Background(ui.Hex(th.Source.Cursor))
				})
				ui.Row(c).Gap(-3).Children(func() {
					for _, hex := range th.Source.ANSI[:min(8, len(th.Source.ANSI))] {
						ui.Box(c).Size(14, 14).Radius(7).Background(ui.Hex(hex))
					}
				})
			})
		})
		b.OnClick(func() { s.host.SelectTheme(th) })
		thCopy := th
		s.host.AttachContextMenuLazy(c, p, b, "theme-card-actions-"+th.ID, th.Name, func() []ContextActionItem {
			dupIc := kit.CopyIcon
			editIc := kit.WSEditIcon
			delIc := kit.AgentTrashIcon
			themeItems := []ContextActionItem{{
				Label: tx.ThemesDuplicate(),
				Icon:  &dupIc,
				Run: func() {
					cp := prefs.CloneTheme(thCopy)
					cp.ID = ""
					cp.Name = tx.ThemesCopySuffix(cp.Name)
					s.OpenThemeEditor(cp)
				},
			}}
			if isCustomTheme(thCopy) {
				themeItems = append(themeItems,
					ContextActionItem{
						Label: tx.ThemesEdit(),
						Icon:  &editIc,
						Run:   func() { s.OpenThemeEditor(thCopy) },
					},
					ContextActionItem{Separator: true},
					ContextActionItem{
						Label:       tx.ThemesDelete(),
						Icon:        &delIc,
						Destructive: true,
						Run:         func() { s.host.DeleteTheme(thCopy.ID) },
					},
				)
			}
			return themeItems
		})
		nameTxt := ui.Text(c, th.Name).FontSize(kit.FontLabel).SingleLine().MaxWidth(120).TextColor(p.Muted)
		if selected {
			nameTxt.FontWeight(kit.WeightStrong).TextColor(p.Text)
		}
	})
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
		te.ColorValues[i] = ui.Hex(*f)
		te.ColorText[i] = *f
	}
}

func (s *Controller) OpenThemeEditor(t prefs.AppTheme) {
	te := &s.ThemeEditor
	if te.InWindowOpen {
		s.host.InvalidateAllWindows()
		return
	}
	if te.Editor != nil && !te.Editor.IsDestroyed() {
		te.Editor.Focus()
		return
	}
	te.Draft = prefs.CloneTheme(t)
	te.Original = prefs.CloneTheme(t)
	te.DefaultName = false
	te.Preview = false
	te.ShowPalette = false
	te.SyncColors()
	if te.Editor != nil && !te.Editor.IsDestroyed() {
		te.Editor.Focus()
		te.Editor.Invalidate()
		return
	}
	if !s.host.PlatformDesktop() || s.Window.InWindowOpen {
		te.InWindowOpen = true
		s.host.InvalidateAllWindows()
		return
	}
	te.Editor = s.host.OpenThemeEditorWindow(s.ThemeEditorView, func(w *mygo.Window) {
		if te.Editor == w {
			te.Editor = nil
			te.DefaultName = false
			te.Preview = false
			s.host.RefreshMain()
			s.host.InvalidateSettingsWindow()
		}
	})
}

func (s *Controller) CloseThemeEditor() {
	te := &s.ThemeEditor
	if te.InWindowOpen {
		te.InWindowOpen = false
		te.DefaultName = false
		te.Preview = false
		s.host.InvalidateAllWindows()
	}
	if te.Editor != nil {
		te.Editor.Close()
	}
}

func (s *Controller) renderThemeEditorDialog(c *ui.Context) {
	te := &s.ThemeEditor
	if !te.InWindowOpen {
		return
	}
	t, p, m := s.host.ApplyTheme(c)
	_, contentBg, _, _, _, _, _, _ := kit.SettingsSurfacesFor(t)
	vp := s.host.Viewport()
	dialog := kit.DialogBase(c.Key("theme-editor-in-window"), &te.InWindowOpen, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, .48))
		sheet, _ := s.host.ConfigureAdaptiveDialog(c, backdrop, panel, 744)
		panel.Height(min(float32(520), max(float32(280), vp.WindowH-vp.SafeTop-vp.SafeBottom-16))).
			Clip().Background(contentBg)
		if sheet {
			s.host.StyleAdaptiveDialogPanel(c, panel, AdaptiveDialogPanelOpts{Sheet: true, BorderColor: p.Border, DesktopRadius: m.WindowRadius})
			if s.host.BindAdaptiveSheetGesture(c, backdrop, panel, AdaptiveSheetGestureOpts{
				Key: "theme-editor-in-window", Sheet: true, Open: &te.InWindowOpen,
				OnDismiss: func() {
					te.InWindowOpen = false
					te.DefaultName = false
					te.Preview = false
					s.host.InvalidateAllWindows()
				},
				BaseAlpha: 0.48, BorderColor: p.Border,
			}) {
				return
			}
		} else {
			panel.Radius(m.WindowRadius)
		}
		panel.Children(func() {
			s.renderThemeEditorBody(c, t, p, true)
		})
	})
	if dialog.Dismissed() {
		te.DefaultName = false
		te.Preview = false
		s.host.InvalidateAllWindows()
	}
}

func (s *Controller) ThemeEditorView(c *ui.Context) {
	t, p, _ := s.host.ApplyTheme(c)
	_, contentBg, _, _, _, _, _, _ := kit.SettingsSurfacesFor(t)
	c.Root().Background(contentBg)
	c.OnShortcut(0, ui.KeyEscape, s.CloseThemeEditor)
	s.renderThemeEditorBody(c, t, p, false)
}

func (s *Controller) renderThemeEditorBody(c *ui.Context, t *ui.Theme, p kit.Palette, inWindow bool) {
	tx := s.host.Tx(c)
	te := &s.ThemeEditor
	prefDoc := s.host.Prefs()
	sidebarBg, _, card, searchBg, _, trackColor, _, _ := kit.SettingsSurfacesFor(t)
	fieldBg := searchBg
	if !t.Dark {
		fieldBg = card.Mix(t.Text, .028)
	}
	btnMinH := kit.WorkspaceControlSize(c, 0)
	ui.Column(c).Fill().Children(func() {
		hdrPadRight := float32(20)
		if !inWindow && s.host.PlatformDesktop() {
			if barR := float32(c.TitleBar().Right); barR > 0 {
				hdrPadRight = max(hdrPadRight, barR+12)
			}
		}
		hdr := ui.Row(c).MinHeight(56).Shrink(0).Padding(8, hdrPadRight, 8, 20).Gap(10).Wrap().AlignItems(ui.Center).Background(sidebarBg)
		if !inWindow && s.host.PlatformDesktop() {
			hdr.DragWindow()
		}
		hdr.Children(func() {
			ui.Text(c, tx.ThemeEditorNameLabel()).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text)
			kit.SettingsTextField(c, "theme-name", &te.Draft.Name, tx.ThemeEditorNameAcc(), "", 220).MinHeight(btnMinH).FontSize(kit.FontBody).OnChange(func() { te.DefaultName = false })
			ui.Box(c).Grow(1)
			label := tx.ThemeEditorLight()
			if te.Draft.Appearance == "dark" {
				label = tx.ThemeEditorDark()
			}
			ui.Box(c).Height(22).Radius(6).Padding(0, 9).Background(trackColor).Border(1, t.Text.Alpha(.10)).Center().Children(func() {
				ui.Text(c, label).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Muted).SingleLine()
			})
		})
		ui.Box(c).Height(1).FillWidth().Background(t.Text.Alpha(.08))
		ui.Scroll(c.Key("theme-editor-scroll")).Grow(1).MinHeight(0).Clip().Children(func() {
			ui.Column(c).Padding(18, 24, 24, 24).Gap(0).Children(func() {
				kit.SettingsHeadingRow(c, p, tx.ThemeEditorColors(), func() {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, tx.ThemeEditorPreview()).FontSize(kit.FontBody).TextColor(p.Text)
						kit.SettingsSwitch(c.Key("theme-preview"), &te.Preview).Label(tx.ThemeEditorPreview()).OnChange(func() {
							s.host.RefreshMain()
							s.host.InvalidateSettingsWindow()
						})
					})
				}, true)
				kit.SettingsCard(c, card, func() {
					ui.Column(c).Padding(14, 0).Gap(14).Children(func() {
						ui.Column(c).Gap(8).Children(func() {
							ui.Text(c, tx.ThemeEditorTerminal()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Muted)
							ui.Row(c).Wrap().Gap(6).Children(func() {
								for i, name := range []string{tx.ThemeEditorBackground(), tx.ThemeEditorText(), tx.ThemeEditorCursor(), tx.ThemeEditorCursorText(), tx.ThemeEditorSelection(), tx.ThemeEditorSelectedText()} {
									s.themeColorField(c, tx, i, name, p, fieldBg)
									if !inWindow && (i == 1 || i == 3) {
										ui.Box(c).Width(12).Shrink(0)
									}
								}
							})
						})
						for row, title := range []string{tx.ThemeEditorAnsiStandard(), tx.ThemeEditorAnsiBright()} {
							ui.Column(c).Gap(8).Children(func() {
								ui.Text(c, title).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Muted)
								ui.Row(c).Wrap().Gap(6).Children(func() {
									for i, name := range []string{tx.ThemeEditorAnsiBlack(), tx.ThemeEditorAnsiRed(), tx.ThemeEditorAnsiGreen(), tx.ThemeEditorAnsiYellow(), tx.ThemeEditorAnsiBlue(), tx.ThemeEditorAnsiMagenta(), tx.ThemeEditorAnsiCyan(), tx.ThemeEditorAnsiWhite()} {
										s.themeColorField(c, tx, 6+row*8+i, name, p, fieldBg)
									}
								})
							})
						}
					})
				})
				kit.SettingsHeading(c, p, tx.ThemeEditorExtendedPalette())
				kit.SettingsCard(c, card, func() {
					kit.SettingsRow(c, p, tx.ThemeEditorAutoRegenerate(), tx.ThemeEditorAutoRegenerateDesc(), func() {
						kit.SettingsSwitch(c.Key("theme-auto-regen"), &te.Draft.Source.PaletteGenerate).Label(tx.ThemeEditorAutoRegenerate()).OnChange(func() {
							if te.Draft.Source.PaletteGenerate {
								RegenerateThemePalette(&te.Draft)
							}
						})
					})
					kit.SettingsRule(c, p)
					reverse := !te.Draft.Source.PaletteHarmonious
					kit.SettingsRow(c, p, tx.ThemeEditorReversePalette(), tx.ThemeEditorReversePaletteDesc(), func() {
						kit.SettingsSwitchKeyed(c.Key("theme-reverse-palette"), &reverse).Label(tx.ThemeEditorReversePalette()).OnChange(func() { te.Draft.Source.PaletteHarmonious = !reverse; RegenerateThemePalette(&te.Draft) })
					})
					kit.SettingsRule(c, p)
					ui.Column(c).Padding(10, 0).Gap(10).Children(func() {
						ui.Row(c).Justify(ui.Start).Children(func() {
							kit.SettingsButton(c, "theme-show-palette", p, tx.ThemeEditorShowPalette()).OnClick(func() { te.ShowPalette = !te.ShowPalette })
						})
						if te.ShowPalette {
							themePaletteGrid(c, &te.Draft, p)
						}
					})
				})
			})
		})
		ui.Box(c).Height(1).FillWidth().Background(t.Text.Alpha(.08))
		ui.Row(c).MinHeight(54).Shrink(0).Padding(6, 20).Gap(8).Wrap().AlignItems(ui.Center).Background(sidebarBg).Children(func() {
			kit.SettingsButton(c, "theme-revert", p, tx.ThemeEditorRevert()).MinHeight(btnMinH).OnClick(func() {
				te.Draft = prefs.CloneTheme(te.Original)
				te.SyncColors()
				s.host.RefreshMain()
				s.host.InvalidateSettingsWindow()
			})
			ui.Box(c).Grow(1)
			kit.SettingsButton(c, "theme-cancel", p, tx.ThemeEditorCancel()).MinHeight(btnMinH).OnClick(s.CloseThemeEditor)
			kit.SettingsPrimaryButton(c, "theme-save-apply", p, tx.ThemeEditorSaveApply()).MinHeight(btnMinH).Disabled(!te.validDraft()).OnClick(func() {
				saved := prefs.CloneTheme(te.Draft)
				saved.Name = strings.TrimSpace(saved.Name)
				if saved.ID == "" || !isCustomTheme(saved) {
					saved.ID = newThemeID()
				}
				index := slices.IndexFunc(prefDoc.Themes.Custom, func(t prefs.AppTheme) bool { return t.ID == saved.ID })
				if index < 0 {
					prefDoc.Themes.Custom = append(prefDoc.Themes.Custom, saved)
				} else {
					prefDoc.Themes.Custom[index] = saved
				}
				if prefDoc.Themes.DeletedIDs != nil {
					delete(prefDoc.Themes.DeletedIDs, saved.ID)
					if len(prefDoc.Themes.DeletedIDs) == 0 {
						prefDoc.Themes.DeletedIDs = nil
					}
				}
				s.host.SelectTheme(saved)
				s.CloseThemeEditor()
			})
		})
	})
}

func (s *Controller) themeColorField(c *ui.Context, tx locales.Messages, index int, name string, p kit.Palette, fieldBg ui.Color) {
	t := c.Theme()
	te := &s.ThemeEditor
	ui.Column(c.Key(fmt.Sprint("color-", index))).Grow(1).Basis(68).MinWidth(68).Gap(5).Children(func() {
		ui.Text(c, name).FontSize(kit.FontCaption).SingleLine().TextColor(p.Muted)
		ui.ColorWell(c, &te.ColorValues[index]).Padding(0).FillWidth().Height(26).Radius(6).Clip().
			Background(te.ColorValues[index]).Border(1, t.Text.Alpha(.20)).Label(name).OnChange(func() {
			v := te.ColorValues[index]
			te.ColorText[index] = fmt.Sprintf("#%02x%02x%02x", v.R, v.G, v.B)
			s.ThemeColorChanged(index)
		})
		ui.TextInput(c, &te.ColorText[index]).Label(tx.ThemeEditorHexAcc(name, index)).Height(24).FontSize(kit.FontCaption).
			Padding(0, 6).Radius(5).Background(fieldBg).Border(1, t.Text.Alpha(.18)).FillWidth().OnChange(func() {
			if hex, err := NormalizeThemeHex(te.ColorText[index]); err == nil {
				te.ColorValues[index] = ui.Hex(hex)
				s.ThemeColorChanged(index)
			}
		})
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
		c := ui.Hex(hex)
		te.Draft.Palette[index-6] = prefs.ThemeColor{ColorSpace: "srgb", Red: float64(c.R) / 255, Green: float64(c.G) / 255, Blue: float64(c.B) / 255, Alpha: 1}
	}
	if te.Preview {
		s.host.RefreshMain()
		s.host.InvalidateSettingsWindow()
	}
}

// RegenerateThemePalette interpolates the edited ANSI colors into the 256-color
// palette. Bundled palettes are preserved exactly until a source color is edited.
func RegenerateThemePalette(t *prefs.AppTheme) {
	palette := make([]prefs.ThemeColor, 256)
	color := func(hex string) prefs.ThemeColor {
		c := ui.Hex(hex)
		return prefs.ThemeColor{ColorSpace: "srgb", Red: float64(c.R) / 255, Green: float64(c.G) / 255, Blue: float64(c.B) / 255, Alpha: 1}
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
			if hex, err = NormalizeThemeHex(hex); err == nil {
				palette[index] = color(hex)
			}
		}
	}
	t.Palette = palette
}

func themePaletteGrid(c *ui.Context, t *prefs.AppTheme, _ kit.Palette) {
	if len(t.Palette) != 256 {
		RegenerateThemePalette(t)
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
		value, _ := json.Marshal(ThemeP3CSS(ui.Hex(hex)))
		t.Source.DisplayP3[key] = value
	}
	ansi := make(map[string]string, len(t.Source.ANSI))
	for i, hex := range t.Source.ANSI {
		ansi[strconv.Itoa(i)] = ThemeP3CSS(ui.Hex(hex))
	}
	value, _ := json.Marshal(ansi)
	t.Source.DisplayP3["ansi"] = value
}

// ThemeP3CSS converts the same physical sRGB color into Display P3 coordinates.
// The transfer functions and matrix match MyGo v0.9.0 internal/gamut/gamut.go.
func ThemeP3CSS(c ui.Color) string {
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
