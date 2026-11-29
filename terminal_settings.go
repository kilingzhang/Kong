package main

import (
	"kong/internal/client/prefs"
	"runtime"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
)

func (a *app) terminalSummaryText(tx locales.Messages) string {
	target := a.effectiveSettingsTarget()
	nc, _ := a.nodeConfigFor(target)
	shellMode := nc.Terminal.ShellMode
	if shellMode == "" && target == localServerID {
		shellMode = a.prefs.Terminal.ShellMode
	}
	shellLabel := tx.FollowSystem()
	switch shellMode {
	case "zsh":
		shellLabel = tx.TerminalShellZsh()
	case "bash":
		shellLabel = tx.TerminalShellBash()
	case "powershell":
		shellLabel = "PowerShell"
	case "cmd":
		shellLabel = "Command Prompt"
	case "custom":
		shellLabel = tx.TerminalShellCustom()
	}
	fontSize := a.prefs.Terminal.FontSize
	if fontSize <= 0 {
		fontSize = 13
	}
	return shellLabel + " · " + strconv.FormatFloat(fontSize, 'f', -1, 64) + "pt"
}

func (a *app) terminalMainSection(c *ui.Context, p kit.Palette, card ui.Color, first bool) {
	tx := a.tx(c)
	target := a.effectiveSettingsTarget()
	nc, _ := a.nodeConfigFor(target)
	shellMode := nc.Terminal.ShellMode
	customShell := nc.Terminal.CustomShell
	if shellMode == "" && target == localServerID {
		shellMode = a.prefs.Terminal.ShellMode
		customShell = a.prefs.Terminal.CustomShell
	}
	if shellMode == "" {
		shellMode = "system"
	}
	saveShell := func() {
		next, _ := a.nodeConfigFor(target)
		next.Terminal.ShellMode = shellMode
		next.Terminal.CustomShell = customShell
		a.storeNodeConfig(target, next)
		if target == localServerID {
			a.prefs.Terminal.ShellMode = shellMode
			a.prefs.Terminal.CustomShell = customShell
		}
		a.pushNodeConfigToGatewayAsync(target, next, nil, false, nil)
	}

	if !first {
		kit.SettingsHeading(c, p, tx.CatTerminal(), first)
	}
	kit.SettingsCard(c, card, func() {
		shellOpts := []kit.SelectOption{
			{Value: "system", Label: tx.FollowSystem()},
			{Value: "zsh", Label: tx.TerminalShellZsh()},
			{Value: "bash", Label: tx.TerminalShellBash()},
			{Value: "custom", Label: tx.TerminalShellCustom()},
		}
		customPlaceholder := "/opt/homebrew/bin/fish -l"
		if a.targetNodeCapabilities(target).OS == "windows" {
			shellOpts = []kit.SelectOption{
				{Value: "system", Label: tx.FollowSystem()},
				{Value: "powershell", Label: "PowerShell"},
				{Value: "cmd", Label: "Command Prompt"},
				{Value: "custom", Label: tx.TerminalShellCustom()},
			}
			customPlaceholder = "pwsh.exe"
		}
		kit.SettingsRow(c, p, tx.TerminalDefaultShell(), "", func() {
			kit.SettingsSelect(c.Key("term-shell-mode-"+target), &shellMode, shellOpts).
				MinWidth(180).Label(tx.TerminalDefaultShell()).OnChange(saveShell)
		})
		if shellMode == "custom" {
			kit.SettingsRule(c, p)
			kit.SettingsRow(c, p, tx.TerminalCustomShell(), tx.TerminalCustomShellDesc(), func() {
				kit.SettingsTextField(c, "term-custom-shell-"+target, &customShell, tx.TerminalCustomShell(), customPlaceholder, 220).
					OnChange(saveShell)
			})
		}
	})
}

func (a *app) terminalAdvancedSection(c *ui.Context, p kit.Palette, card ui.Color, first bool) {
	tx := a.tx(c)
	prefs := &a.prefs
	tp := &prefs.Terminal
	cursorSeg := &a.term.settingsCursor
	onChange := a.preferencesChanged

	kit.SettingsHeading(c, p, tx.ToolsTerminalAdvancedHeading(), first)
	a.terminalSettingsPreviewCardInline(c, p, card, tx, tp)
	kit.SettingsCardGap(c)
	kit.SettingsCard(c, card, func() {
		fontChoice := terminalFontChoiceValueFor(tp.FontFamily)
		fontOpts := []kit.SelectOption{
			{Value: "", Label: tx.TerminalFontMonospace()},
			{Value: "SF Mono", Label: "SF Mono"},
			{Value: "Menlo", Label: "Menlo"},
			{Value: "JetBrains Mono", Label: "JetBrains Mono"},
			{Value: "__custom__", Label: tx.TerminalFontCustom()},
		}
		if runtime.GOOS == "windows" {
			fontOpts = []kit.SelectOption{
				{Value: "", Label: tx.TerminalFontMonospace()},
				{Value: "Cascadia Mono", Label: "Cascadia Mono"},
				{Value: "Consolas", Label: "Consolas"},
				{Value: "JetBrains Mono", Label: "JetBrains Mono"},
				{Value: "__custom__", Label: tx.TerminalFontCustom()},
			}
		}
		kit.SettingsRow(c, p, tx.TerminalFontFamily(), tx.TerminalFontDesc(), func() {
			kit.SettingsSelect(c.Key("term-font-family"), &fontChoice, fontOpts).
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
			kit.SettingsRule(c, p)
			kit.SettingsRow(c, p, tx.TerminalCustomFontFamily(), tx.TerminalCustomFontFamilyDesc(), func() {
				kit.SettingsTextField(c, "term-custom-font", &tp.FontFamily, tx.TerminalCustomFontFamily(), "Fira Code, monospace", 200).
					OnChange(onChange)
			})
		}
		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.TerminalFontSize(), tx.TerminalFontSizeDesc(), func() {
			ui.NumberInput(c.Key("term-font-size"), &tp.FontSize, 9, 32, 1).
				Width(104).Label(tx.TerminalFontSize()).OnChange(onChange)
		})
		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.TerminalLineHeight(), tx.TerminalLineHeightDesc(), func() {
			ui.NumberInput(c.Key("term-line-height"), &tp.LineHeight, 0.9, 2.0, 0.05).
				Width(104).Label(tx.TerminalLineHeight()).OnChange(onChange)
		})
		kit.SettingsRule(c, p)
		*cursorSeg = 0
		switch tp.CursorStyle {
		case "bar":
			*cursorSeg = 1
		case "underline":
			*cursorSeg = 2
		}
		kit.SettingsRow(c, p, tx.TerminalCursor(), tx.TerminalCursorDesc(), func() {
			kit.SettingsSegmented(c, c.Key("term-cursor-style"), kit.MotionMode(a.motion), cursorSeg,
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
		kit.SettingsRule(c, p)
		a.settings.SwitchSetting(c, p, "term-cursor-blink", tx.TerminalCursorBlink(), tx.TerminalCursorBlinkDesc(), &tp.CursorBlink)
		kit.SettingsRule(c, p)
		a.settings.SelectSetting(c, p, "term-exit-behavior", tx.TerminalExitBehavior(), &tp.ExitBehavior, []kit.SelectOption{
			{Value: "keep", Label: tx.TerminalExitKeep()},
			{Value: "close-clean", Label: tx.TerminalExitCloseClean()},
			{Value: "close-always", Label: tx.TerminalExitCloseAlways()},
		})
		if runtime.GOOS == "darwin" {
			kit.SettingsRule(c, p)
			a.settings.SwitchSetting(c, p, "term-option-alt", tx.TerminalOptionAsAlt(), tx.TerminalOptionAsAltDesc(), &tp.OptionAsAlt)
		}
		kit.SettingsRule(c, p)
		a.settings.SwitchSetting(c, p, "term-copy-select", tx.TerminalCopyOnSelect(), tx.TerminalCopyOnSelectDesc(), &tp.CopyOnSelect)
		kit.SettingsRule(c, p)
		a.settings.SelectSetting(c, p, "term-right-click", tx.TerminalRightClick(), &tp.RightClick, []kit.SelectOption{
			{Value: "menu", Label: tx.TerminalRightClickMenu()},
			{Value: "copy-or-paste", Label: tx.TerminalRightClickCopyOrPaste()},
			{Value: "paste", Label: tx.TerminalRightClickPaste()},
		})
		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.TerminalScrollbackMB(), tx.TerminalScrollbackDesc(), func() {
			ui.NumberInput(c.Key("term-scrollback-mb"), &tp.ScrollbackMB, 1, 256, 5).
				Width(104).Label(tx.TerminalScrollbackMB()).OnChange(onChange)
		})
	})
}

func (a *app) terminalSettingsPreviewCardInline(c *ui.Context, p kit.Palette, card ui.Color, tx locales.Messages, tp *prefs.TerminalPreferences) {
	a.renderTerminalSettingsPreview(c, p, card, tx, tp, false)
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

func (a *app) renderTerminalSettingsPreview(c *ui.Context, p kit.Palette, _ ui.Color, tx locales.Messages, tp *prefs.TerminalPreferences, sticky bool) {
	light, dark := a.resolvedTerminalThemes()
	shellDark := a.resolvedShellDark(a.settings.TargetPreviewDark(c))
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

	t := c.Theme()
	previewBorder := t.Text.Alpha(.075)
	if t.Dark {
		previewBorder = t.Text.Alpha(.085)
	}
	if c.Preferences().HighContrast {
		previewBorder = t.Border
	}
	col := ui.Column(c.Key("terminal-settings-preview")).
		FillWidth().Radius(13).Padding(14, 16).Gap(10).
		Background(bg).Border(1, previewBorder)
	if sticky {
		col.Sticky().Top(0).ZIndex(2)
	}
	col.Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			kit.TerminalIcon.StandardView(c, th.Foreground.Alpha(0.7)).Shrink(0)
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
