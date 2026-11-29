package main

import (
	"encoding/json"
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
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

func (a *app) themesSingleStripSection(c *ui.Context, p kit.Palette, card ui.Color) {
	t := c.Theme()
	tx := a.tx(c)
	showDark := t.Dark
	switch a.settings.Window.ThemeStripMode {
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
	kit.SettingsHeadingRow(c, p, tx.AppearanceThemeHeading(), func() {
		ui.Box(c).Grow(1)
		kit.SettingsSegmented(c, c.Key("themes-strip-mode"), kit.MotionMode(a.motion), &modeIdx, tx.SchemeLight(), tx.SchemeDark()).
			Label(tx.AppearanceThemeHeading()).
			MinWidth(120).
			OnChange(func() {
				if modeIdx == 0 {
					a.settings.Window.ThemeStripMode = "light"
				} else {
					a.settings.Window.ThemeStripMode = "dark"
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
				for _, theme := range a.sortedThemesForAppearance(showDark) {
					a.themeTile(c, theme, p)
				}
			})
		})
	})
}

func (a *app) renderCustomThemesAdvancedCard(c *ui.Context, p kit.Palette, card ui.Color) {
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
		a.subsystems.themes.defaultName = true
	}
	kit.SettingsCard(c, card, func() {
		kit.SettingsRow(c, p, tx.AppearanceCustomThemesTitle(), tx.AppearanceCustomThemesDesc(), func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
				kit.SettingsButton(c, "new-light", p, tx.ThemesNewLight()).OnClick(func() { openNewTheme(false) })
				kit.SettingsButton(c, "new-dark", p, tx.ThemesNewDark()).OnClick(func() { openNewTheme(true) })
				kit.SettingsButton(c, "themes-import", p, tx.ThemesImportButton()).OnClick(a.importThemeFile)
			})
		})
	})
}

func (a *app) themeTile(c *ui.Context, th prefs.AppTheme, p kit.Palette) {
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
			dupIc := kit.CopyIcon
			editIc := kit.WSEditIcon
			delIc := agentTrashIcon
			themeItems := []phoneActionSheetItem{{
				label: tx.ThemesDuplicate(),
				icon:  &dupIc,
				run: func() {
					copy := prefs.CloneTheme(thCopy)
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
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: a.winLifecycle.settingsWin, Title: m.ThemesDialogImportTitle(), ButtonLabel: m.ThemesDialogImportButton(), Filters: []mygo.FileFilter{{Name: m.ThemesDialogFilterName(), Extensions: []string{"itermcolors", "ghostty", "conf", "theme", "*"}}}})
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
	var t prefs.AppTheme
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
	if a.winLifecycle.settingsWin != nil {
		a.winLifecycle.settingsWin.Invalidate()
	}
	_, _ = mygo.Dialog.Message(mygo.MessageOptions{Parent: a.winLifecycle.settingsWin, Type: mygo.MessageError, Title: m.ThemesWindowTitle(), Message: m.ErrImportTheme(err.Error()), Buttons: []string{m.DialogOK()}})
}

func themeSourceFields(s *prefs.ThemeSource) []*string {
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

func (a *app) openThemeEditor(t prefs.AppTheme) {
	if a.subsystems.themes.inWindowOpen {
		a.invalidateAllWindows()
		return
	}
	if a.subsystems.themes.editor != nil && !a.subsystems.themes.editor.IsDestroyed() {
		a.subsystems.themes.editor.Focus()
		return
	}
	a.subsystems.themes.draft = prefs.CloneTheme(t)
	a.subsystems.themes.original = prefs.CloneTheme(t)
	a.subsystems.themes.defaultName = false
	a.subsystems.themes.preview = false
	a.subsystems.themes.showPalette = false
	a.subsystems.themes.syncColors()
	if a.subsystems.themes.editor != nil && !a.subsystems.themes.editor.IsDestroyed() {
		a.subsystems.themes.editor.Focus()
		a.subsystems.themes.editor.Invalidate()
		return
	}
	if !a.isDesktopPlatform() || a.settings.Window.InWindowOpen {
		a.subsystems.themes.inWindowOpen = true
		a.invalidateAllWindows()
		return
	}
	w := mygo.NewWindow(mygo.WindowOptions{Parent: a.winLifecycle.settingsWin, Modal: true, Title: a.msg().ThemesWindowTitle(), Width: 744, Height: 460, MinWidth: 614, MinHeight: 380, TitleBarStyle: mygo.TitleBarHidden, Content: ui.View(a.themeEditorView)})
	a.subsystems.themes.editor = w
	if a.metalHUDWanted() {
		a.syncMetalHUDWindow(w, false)
	}
	w.OnClosed(func() {
		if a.subsystems.themes.editor == w {
			a.subsystems.themes.editor = nil
			a.subsystems.themes.defaultName = false
			a.subsystems.themes.preview = false
			a.refreshMain()
			if a.winLifecycle.settingsWin != nil {
				a.winLifecycle.settingsWin.Invalidate()
			}
		}
	})
	w.Focus()
}

func (a *app) closeThemeEditor() {
	if a.subsystems.themes.inWindowOpen {
		a.subsystems.themes.inWindowOpen = false
		a.subsystems.themes.defaultName = false
		a.subsystems.themes.preview = false
		a.invalidateAllWindows()
	}
	if a.subsystems.themes.editor != nil {
		a.subsystems.themes.editor.Close()
	}
}

func (a *app) renderThemeEditorDialog(c *ui.Context) {
	if !a.subsystems.themes.inWindowOpen {
		return
	}
	t, p, m := a.applyTheme(c)
	_, contentBg, _, _, _, _, _, _ := kit.SettingsSurfacesFor(t)
	dialog := ui.DialogBase(c.Key("theme-editor-in-window"), &a.subsystems.themes.inWindowOpen, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.RGBA(0, 0, 0, .48))
		sheet, _ := a.configureAdaptiveDialog(c, backdrop, panel, 744)
		panel.Height(min(float32(520), max(float32(280), a.viewport.WindowH-a.viewport.SafeTop-a.viewport.SafeBottom-16))).
			Clip().Background(contentBg)
		if sheet {
			a.styleAdaptiveDialogPanel(c, panel, adaptiveDialogPanelOpts{sheet: true, borderColor: p.Border, desktopRadius: m.WindowRadius})
			if a.bindAdaptiveSheetGesture(c, backdrop, panel, adaptiveSheetGestureArgs{key: "theme-editor-in-window", sheet: true, open: &a.subsystems.themes.inWindowOpen, onDismiss: func() {
				a.subsystems.themes.inWindowOpen = false
				a.subsystems.themes.defaultName = false
				a.subsystems.themes.preview = false
				a.invalidateAllWindows()
			}, baseAlpha: 0.48, borderColor: p.Border}) {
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
		a.subsystems.themes.defaultName = false
		a.subsystems.themes.preview = false
		a.invalidateAllWindows()
	}
}

func (a *app) themeEditorView(c *ui.Context) {
	t, p, _ := a.applyTheme(c)
	_, contentBg, _, _, _, _, _, _ := kit.SettingsSurfacesFor(t)
	c.Root().Background(contentBg)
	c.OnShortcut(0, ui.KeyEscape, a.closeThemeEditor)
	a.renderThemeEditorBody(c, t, p, false)
}

func (a *app) renderThemeEditorBody(c *ui.Context, t *ui.Theme, p kit.Palette, inWindow bool) {
	tx := a.tx(c)
	s := &a.subsystems.themes
	sidebarBg, _, card, searchBg, _, trackColor, _, _ := kit.SettingsSurfacesFor(t)
	fieldBg := searchBg
	if !t.Dark {
		fieldBg = card.Mix(t.Text, .028)
	}
	btnMinH := kit.WorkspaceControlSize(c, 0)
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
			kit.SettingsTextField(c, "theme-name", &s.draft.Name, tx.ThemeEditorNameAcc(), "", 220).MinHeight(btnMinH).FontSize(13).OnChange(func() { s.defaultName = false })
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
				kit.SettingsHeadingRow(c, p, tx.ThemeEditorColors(), func() {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, tx.ThemeEditorPreview()).FontSize(12.5).TextColor(p.Text)
						kit.SettingsSwitch(c.Key("theme-preview"), &s.preview).Label(tx.ThemeEditorPreview()).OnChange(func() {
							a.refreshMain()
							if a.winLifecycle.settingsWin != nil {
								a.winLifecycle.settingsWin.Invalidate()
							}
						})
					})
				}, true)
				kit.SettingsCard(c, card, func() {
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
				kit.SettingsHeading(c, p, tx.ThemeEditorExtendedPalette())
				kit.SettingsCard(c, card, func() {
					kit.SettingsRow(c, p, tx.ThemeEditorAutoRegenerate(), tx.ThemeEditorAutoRegenerateDesc(), func() {
						kit.SettingsSwitch(c.Key("theme-auto-regen"), &s.draft.Source.PaletteGenerate).Label(tx.ThemeEditorAutoRegenerate()).OnChange(func() {
							if s.draft.Source.PaletteGenerate {
								regenerateThemePalette(&s.draft)
							}
						})
					})
					kit.SettingsRule(c, p)
					reverse := !s.draft.Source.PaletteHarmonious
					kit.SettingsRow(c, p, tx.ThemeEditorReversePalette(), tx.ThemeEditorReversePaletteDesc(), func() {
						kit.SettingsSwitchKeyed(c.Key("theme-reverse-palette"), &reverse).Label(tx.ThemeEditorReversePalette()).OnChange(func() { s.draft.Source.PaletteHarmonious = !reverse; regenerateThemePalette(&s.draft) })
					})
					kit.SettingsRule(c, p)
					ui.Column(c).Padding(10, 0).Gap(10).Children(func() {
						ui.Row(c).Justify(ui.Start).Children(func() {
							kit.SettingsButton(c, "theme-show-palette", p, tx.ThemeEditorShowPalette()).OnClick(func() { s.showPalette = !s.showPalette })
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
			kit.SettingsButton(c, "theme-revert", p, tx.ThemeEditorRevert()).MinHeight(btnMinH).OnClick(func() {
				s.draft = prefs.CloneTheme(s.original)
				s.syncColors()
				a.refreshMain()
			})
			ui.Box(c).Grow(1)
			kit.SettingsButton(c, "theme-cancel", p, tx.ThemeEditorCancel()).MinHeight(btnMinH).OnClick(a.closeThemeEditor)
			kit.SettingsPrimaryButton(c, "theme-save-apply", p, tx.ThemeEditorSaveApply()).MinHeight(btnMinH).Disabled(!s.validDraft()).OnClick(func() {
				saved := prefs.CloneTheme(s.draft)
				saved.Name = strings.TrimSpace(saved.Name)
				if saved.ID == "" || !isCustomTheme(saved) {
					saved.ID = newThemeID()
				}
				index := slices.IndexFunc(a.prefs.Themes.Custom, func(t prefs.AppTheme) bool { return t.ID == saved.ID })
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

func (a *app) themeColorField(c *ui.Context, tx locales.Messages, index int, name string, p kit.Palette, fieldBg ui.Color) {
	t := c.Theme()
	s := &a.subsystems.themes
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
	s := &a.subsystems.themes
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
		s.draft.Palette[index-6] = prefs.ThemeColor{ColorSpace: "srgb", Red: float64(c.R) / 255, Green: float64(c.G) / 255, Blue: float64(c.B) / 255, Alpha: 1}
	}
	if s.preview {
		a.refreshMain()
		if a.winLifecycle.settingsWin != nil {
			a.winLifecycle.settingsWin.Invalidate()
		}
	}
}

// regenerateThemePalette interpolates the edited ANSI colors into the 256-color
// palette. Bundled palettes are preserved exactly until a source color is edited.
func regenerateThemePalette(t *prefs.AppTheme) {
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
			if hex, err = normalizeThemeHex(hex); err == nil {
				palette[index] = color(hex)
			}
		}
	}
	t.Palette = palette
}

func themePaletteGrid(c *ui.Context, t *prefs.AppTheme, p kit.Palette) {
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
func rebuildThemeDerivedColors(t *prefs.AppTheme) {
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
