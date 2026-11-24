package main

import (
	"runtime"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/locales"
)

type terminalFontPreset struct {
	value string
	label string
}

func (a *app) terminalSettings(c *ui.Context, p uiPalette, card ui.Color) {
	tx := a.tx(c)
	target, prefs := a.targetSettingsPrefs()
	tp := &prefs.Terminal
	cursorSeg := a.targetSettingsTermCursor(target)
	onChange := a.settingsPrefsOnChange()

	a.terminalSettingsPreviewCard(c, p, card, tx, tp)

	settingsHeading(c, p, tx.TerminalShellHeading())
	settingsCard(c, card, func() {
		shellOpts := []selectOption{
			{Value: "system", Label: tx.FollowSystem()},
			{Value: "zsh", Label: tx.TerminalShellZsh()},
			{Value: "bash", Label: tx.TerminalShellBash()},
			{Value: "custom", Label: tx.TerminalShellCustom()},
		}
		customPlaceholder := "/opt/homebrew/bin/fish -l"
		if runtime.GOOS == "windows" {
			shellOpts = []selectOption{
				{Value: "system", Label: tx.FollowSystem()},
				{Value: "powershell", Label: "PowerShell"},
				{Value: "cmd", Label: "Command Prompt"},
				{Value: "custom", Label: tx.TerminalShellCustom()},
			}
			customPlaceholder = "pwsh.exe"
		}
		a.selectSetting(c, p, "term-shell-mode", tx.TerminalDefaultShell(), &tp.ShellMode, shellOpts)
		if tp.ShellMode == "custom" {
			settingsRule(c, p)
			settingsRow(c, p, tx.TerminalCustomShell(), tx.TerminalCustomShellDesc(), func() {
				settingsTextField(c, "term-custom-shell", &tp.CustomShell, tx.TerminalCustomShell(), customPlaceholder, 220).
					OnChange(onChange)
			})
		}
		settingsRule(c, p)
		a.selectSetting(c, p, "term-exit-behavior", tx.TerminalExitBehavior(), &tp.ExitBehavior, []selectOption{
			{Value: "keep", Label: tx.TerminalExitKeep()},
			{Value: "close-clean", Label: tx.TerminalExitCloseClean()},
			{Value: "close-always", Label: tx.TerminalExitCloseAlways()},
		})
	})

	settingsHeading(c, p, tx.TerminalTypographyHeading())
	settingsCard(c, card, func() {
		fontChoice := terminalFontChoiceValueFor(tp.FontFamily)
		fontOpts := []selectOption{
			{Value: "", Label: tx.TerminalFontMonospace()},
			{Value: "SF Mono", Label: "SF Mono"},
			{Value: "Menlo", Label: "Menlo"},
			{Value: "JetBrains Mono", Label: "JetBrains Mono"},
			{Value: "__custom__", Label: tx.TerminalFontCustom()},
		}
		if runtime.GOOS == "windows" {
			fontOpts = []selectOption{
				{Value: "", Label: tx.TerminalFontMonospace()},
				{Value: "Cascadia Mono", Label: "Cascadia Mono"},
				{Value: "Consolas", Label: "Consolas"},
				{Value: "JetBrains Mono", Label: "JetBrains Mono"},
				{Value: "__custom__", Label: tx.TerminalFontCustom()},
			}
		}
		settingsRow(c, p, tx.TerminalFontFamily(), tx.TerminalFontDesc(), func() {
			settingsSelect(c.Key("term-font-family"), &fontChoice, fontOpts).
				Label(tx.TerminalFontFamily()).Width(180).OnChange(func() {
				if fontChoice == "__custom__" {
					if strings.TrimSpace(tp.FontFamily) == "" || tp.FontFamily == "SF Mono" || tp.FontFamily == "Menlo" || tp.FontFamily == "JetBrains Mono" || tp.FontFamily == "Cascadia Mono" || tp.FontFamily == "Consolas" {
						if runtime.GOOS == "windows" {
							tp.FontFamily = "Consolas"
						} else {
							tp.FontFamily = "Monaco"
						}
					}
				} else {
					tp.FontFamily = fontChoice
				}
				onChange()
			})
		})
		if fontChoice == "__custom__" {
			settingsRule(c, p)
			settingsRow(c, p, tx.TerminalCustomFontFamily(), tx.TerminalCustomFontFamilyDesc(), func() {
				settingsTextField(c, "term-custom-font", &tp.FontFamily, tx.TerminalCustomFontFamily(), "Fira Code, monospace", 200).
					OnChange(onChange)
			})
		}
		settingsRule(c, p)
		settingsRow(c, p, tx.TerminalFontSize(), tx.TerminalFontSizeDesc(), func() {
			ui.NumberInput(c.Key("term-font-size"), &tp.FontSize, 9, 32, 1).
				Width(104).Label(tx.TerminalFontSize()).OnChange(onChange)
		})
		settingsRule(c, p)
		settingsRow(c, p, tx.TerminalLineHeight(), tx.TerminalLineHeightDesc(), func() {
			ui.NumberInput(c.Key("term-line-height"), &tp.LineHeight, 0.9, 2.0, 0.05).
				Width(104).Label(tx.TerminalLineHeight()).OnChange(onChange)
		})
		settingsRule(c, p)
		a.switchSetting(c, p, "term-font-thicken", tx.TerminalFontThicken(), tx.TerminalFontThickenDesc(), &tp.FontThicken)
		settingsRule(c, p)
		*cursorSeg = 0
		switch tp.CursorStyle {
		case "bar":
			*cursorSeg = 1
		case "underline":
			*cursorSeg = 2
		}
		settingsRow(c, p, tx.TerminalCursor(), tx.TerminalCursorDesc(), func() {
			a.segmented(c.Key("term-cursor-style"), cursorSeg,
				tx.TerminalCursorBlock(), tx.TerminalCursorBar(), tx.TerminalCursorUnderline()).
				Label(tx.TerminalCursor()).MinWidth(270).
				OnChange(func() {
					switch *cursorSeg {
					case 1:
						tp.CursorStyle = "bar"
					case 2:
						tp.CursorStyle = "underline"
					default:
						tp.CursorStyle = "block"
					}
					onChange()
				})
		})
		settingsRule(c, p)
		a.switchSetting(c, p, "term-cursor-blink", tx.TerminalCursorBlink(), tx.TerminalCursorBlinkDesc(), &tp.CursorBlink)
	})

	settingsHeading(c, p, tx.TerminalInteractionHeading())
	settingsCard(c, card, func() {
		if runtime.GOOS == "darwin" {
			a.switchSetting(c, p, "term-option-alt", tx.TerminalOptionAsAlt(), tx.TerminalOptionAsAltDesc(), &tp.OptionAsAlt)
			settingsRule(c, p)
		}
		a.switchSetting(c, p, "term-copy-select", tx.TerminalCopyOnSelect(), tx.TerminalCopyOnSelectDesc(), &tp.CopyOnSelect)
		settingsRule(c, p)
		a.selectSetting(c, p, "term-right-click", tx.TerminalRightClick(), &tp.RightClick, []selectOption{
			{Value: "menu", Label: tx.TerminalRightClickMenu()},
			{Value: "copy-or-paste", Label: tx.TerminalRightClickCopyOrPaste()},
			{Value: "paste", Label: tx.TerminalRightClickPaste()},
		})
		settingsRule(c, p)
		settingsRow(c, p, tx.TerminalScrollbackMB(), tx.TerminalScrollbackDesc(), func() {
			ui.NumberInput(c.Key("term-scrollback-mb"), &tp.ScrollbackMB, 1, 256, 5).
				Width(104).Label(tx.TerminalScrollbackMB()).OnChange(onChange)
		})
		settingsRule(c, p)
		settingsRow(c, p, tx.TerminalMinContrast(), tx.TerminalMinContrastDesc(), func() {
			ui.NumberInput(c.Key("term-min-contrast"), &tp.MinContrast, 1.0, 21.0, 0.5).
				Width(104).Label(tx.TerminalMinContrast()).OnChange(onChange)
		})
	})
}

func terminalFontChoiceValueFor(fontFamily string) string {
	switch strings.TrimSpace(fontFamily) {
	case "":
		return ""
	case "SF Mono":
		if runtime.GOOS == "windows" {
			return "__custom__"
		}
		return "SF Mono"
	case "Menlo":
		if runtime.GOOS == "windows" {
			return "__custom__"
		}
		return "Menlo"
	case "Cascadia Mono":
		if runtime.GOOS == "windows" {
			return "Cascadia Mono"
		}
		return "__custom__"
	case "Consolas":
		if runtime.GOOS == "windows" {
			return "Consolas"
		}
		return "__custom__"
	case "JetBrains Mono":
		return "JetBrains Mono"
	default:
		return "__custom__"
	}
}

func (a *app) terminalFontChoiceValue() string {
	return terminalFontChoiceValueFor(a.prefs.Terminal.FontFamily)
}

func (a *app) terminalSettingsPreviewCard(c *ui.Context, p uiPalette, _ ui.Color, tx locales.Messages, tp *terminalPreferences) {
	light, dark := a.resolvedTerminalThemes()
	shellDark := a.resolvedShellDark(a.targetPreviewDark(c))
	th := light
	if shellDark {
		th = dark
	}
	if tp == nil {
		tp = &a.prefs.Terminal
	}
	f := terminalFontFromConfig(*tp)
	family := f.Family
	if family == "" {
		family = "monospace"
	}
	weight := 400
	if f.Thicken {
		weight = 500
	}
	lineH := max(float32(16), f.Size*f.LineHeight)

	bg := th.Background
	if a.terminalTransparentFromPrefs() {
		bg = bg.Alpha(0.78)
	}

	// Keep the live preview in view while the typography rows are edited further
	// down the page; without sticking it scrolls away and changes look inert.
	ui.Column(c.Key("terminal-settings-preview")).
		FillWidth().Radius(12).Padding(14, 16).Gap(10).
		Background(bg).Border(1, p.BorderStrong).Sticky().Top(0).ZIndex(2).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			terminalIcon.standardView(c, th.Foreground.Alpha(0.7)).Shrink(0)
			ui.Text(c, tx.TerminalPreviewTitle()).FontSize(11.5).FontWeight(500).TextColor(th.Foreground.Alpha(0.7)).Grow(1).SingleLine()
			themeMode := tx.SchemeLight()
			if shellDark {
				themeMode = tx.SchemeDark()
			}
			ui.Text(c, themeMode).FontSize(11).TextColor(th.Foreground.Alpha(0.55)).SingleLine().Shrink(0)
		})

		ui.Column(c).FillWidth().Gap(3).Children(func() {
			ui.Row(c).FillWidth().Height(lineH).AlignItems(ui.Center).Gap(6).Children(func() {
				ui.Text(c, "~/Kong").Font(family).FontSize(f.Size).FontWeight(weight).TextColor(th.Palette[4]).SingleLine()
				ui.Text(c, "❯").Font(family).FontSize(f.Size).FontWeight(weight).TextColor(th.Palette[2]).SingleLine()
				ui.Text(c, "go test ./...").Font(family).FontSize(f.Size).FontWeight(weight).TextColor(th.Foreground).SingleLine()
				cursorCol := th.Cursor
				if cursorCol.A == 0 {
					cursorCol = th.Foreground
				}
				switch tp.CursorStyle {
				case "bar":
					ui.Box(c.Key("term-preview-cursor")).Size(2.5, max(12, f.Size*1.05)).Radius(1).Background(cursorCol)
				case "underline":
					ui.Box(c.Key("term-preview-cursor")).Size(max(7, f.Size*0.58), max(12, f.Size*1.05)).Children(func() {
						ui.Box(c).Absolute().Left(0).Right(0).Bottom(0).Height(2.5).Background(cursorCol)
					})
				default:
					ui.Box(c.Key("term-preview-cursor")).Size(max(7, f.Size*0.58), max(12, f.Size*1.05)).Radius(1.5).Background(cursorCol)
				}
			})
			ui.Row(c).FillWidth().Height(lineH).AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Text(c, "ok").Font(family).FontSize(f.Size).FontWeight(weight).TextColor(th.Palette[2]).SingleLine()
				ui.Text(c, "kong/terminal").Font(family).FontSize(f.Size).FontWeight(weight).TextColor(th.Foreground).SingleLine()
			})
		})

		ui.Row(c.Key("term-preview-ansi")).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
			for i := 0; i < 16; i++ {
				ui.Box(c.Key("term-preview-ansi-"+strconv.Itoa(i))).
					Size(14, 14).Radius(3.5).Shrink(0).
					Background(th.Palette[i]).Border(0.5, th.Foreground.Alpha(0.18))
			}
		})
	})
}
