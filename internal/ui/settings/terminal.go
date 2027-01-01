package settings

import (
	"runtime"
	"slices"
	"strconv"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

func (s *Controller) terminalSummaryText(tx locales.Messages) string {
	target := s.EffectiveSettingsTarget()
	prefDoc := s.host.Prefs()
	nc, _ := s.host.NodeConfigFor(target)
	shellMode := nc.Terminal.ShellMode
	if shellMode == "" && target == kit.LocalServerID {
		shellMode = prefDoc.Terminal.ShellMode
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
	fontSize := prefDoc.Terminal.FontSize
	if fontSize <= 0 {
		fontSize = 13
	}
	return shellLabel + " · " + strconv.FormatFloat(fontSize, 'f', -1, 64) + "pt"
}

// shellChoice is the shell that terminals on a device start with, and the
// command of the user's own for "custom".
type shellChoice struct{ mode, custom string }

func (s *page) shellChoice() shellChoice {
	t := s.nodeConfig().Terminal
	shell := shellChoice{t.ShellMode, t.CustomShell}
	if shell.mode == "" && s.target == kit.LocalServerID {
		t := s.host.Prefs().Terminal
		shell = shellChoice{t.ShellMode, t.CustomShell}
	}
	if shell.mode == "" {
		shell.mode = "system"
	}
	return shell
}

func (s *page) terminalMainSection(p kit.Palette, card style.Color) {
	tx := s.host.Tx()
	mode, custom := live.Copy(func() string { return s.shellChoice().mode }), live.Copy(func() string { return s.shellChoice().custom })
	save := func() { s.host.SaveTerminalNodeShell(s.target, mode.Peek(), custom.Peek()) }
	windows := live.Of(func() bool { return s.host.TargetNodeOS(s.target) == "windows" })

	kit.SettingsCard(card, func() {
		kit.SettingsRow(p, tx.TerminalDefaultShell(), "", func() {
			kit.SettingsSelect(mode, func() []kit.SelectOption {
				shells := []kit.SelectOption{{Value: "zsh", Label: tx.TerminalShellZsh()}, {Value: "bash", Label: tx.TerminalShellBash()}}
				if windows() {
					shells = []kit.SelectOption{{Value: "powershell", Label: "PowerShell"}, {Value: "cmd", Label: "Command Prompt"}}
				}
				return append(append([]kit.SelectOption{{Value: "system", Label: tx.FollowSystem()}}, shells...), kit.SelectOption{Value: "custom", Label: tx.TerminalShellCustom()})
			}).Key("term-shell-mode").Style(style.MinWidth(180)).Label(tx.TerminalDefaultShell()).OnChange(save)
		})
		ui.Show(func() bool { return mode.Get() == "custom" }, func() {
			kit.SettingsRule(p)
			kit.SettingsRow(p, tx.TerminalCustomShell(), tx.TerminalCustomShellDesc(), func() {
				kit.SettingsTextField("term-custom-shell", custom, tx.TerminalCustomShell(), "", 220).Placeholder(func() string {
					if windows() {
						return "pwsh.exe"
					}
					return "/opt/homebrew/bin/fish -l"
				}).OnChange(save)
			})
		})
	})
}

func (s *page) terminalAdvancedSection(p kit.Palette, card style.Color) {
	tx := s.host.Tx()
	tp := &s.host.Prefs().Terminal
	number := func(key, title, detail string, value *float64, least, most, step float64) {
		kit.SettingsRow(p, title, detail, func() {
			ui.NumberInput(live.Field(func() *float64 { return value }), least, most, step).Key(key).
				Style(style.Width(numberFieldWidth)).Label(title).OnChange(s.host.PreferencesChanged)
		})
	}
	cursors := []string{"block", "bar", "underline"}

	kit.SettingsHeading(p, tx.ToolsTerminalAdvancedHeading())
	s.renderTerminalSettingsPreview(tx, tp)
	kit.SettingsCardGap()
	kit.SettingsCard(card, func() {
		s.fontRowSetting(p, fontPicker{
			key: "term-font-family", title: tx.TerminalFontFamily(), detail: tx.TerminalFontDesc(), choice: &tp.FontFamily, onChange: s.host.PreferencesChanged, code: true,
			lead: []kit.SelectOption{{Value: "", Label: tx.FontSameAsCode()}, {Value: kit.SystemCodeFont, Label: tx.FontSystem()}},
		})
		kit.SettingsRule(p)
		number("term-font-size", tx.TerminalFontSize(), tx.TerminalFontSizeDesc(), &tp.FontSize, 9, 32, 1)
		kit.SettingsRule(p)
		number("term-line-height", tx.TerminalLineHeight(), tx.TerminalLineHeightDesc(), &tp.LineHeight, 0.9, 2.0, 0.05)
		kit.SettingsRule(p)
		kit.SettingsRow(p, tx.TerminalCursor(), tx.TerminalCursorDesc(), func() {
			segments("term-cursor-style", tx.TerminalCursor(), func() int { return max(0, slices.Index(cursors, tp.CursorStyle)) }, func(i int) {
				tp.CursorStyle = cursors[i]
				s.host.PreferencesChanged()
			}, tx.TerminalCursorBlock(), tx.TerminalCursorBar(), tx.TerminalCursorUnderline()).Style(style.MinWidth(270))
		})
		kit.SettingsRule(p)
		s.SwitchSetting(p, "term-cursor-blink", tx.TerminalCursorBlink(), tx.TerminalCursorBlinkDesc(), &tp.CursorBlink)
		kit.SettingsRule(p)
		s.SelectSetting(p, "term-exit-behavior", tx.TerminalExitBehavior(), &tp.ExitBehavior, []kit.SelectOption{
			{Value: "keep", Label: tx.TerminalExitKeep()},
			{Value: "close-clean", Label: tx.TerminalExitCloseClean()},
			{Value: "close-always", Label: tx.TerminalExitCloseAlways()},
		})
		if runtime.GOOS == "darwin" {
			kit.SettingsRule(p)
			s.SwitchSetting(p, "term-option-alt", tx.TerminalOptionAsAlt(), tx.TerminalOptionAsAltDesc(), &tp.OptionAsAlt)
		}
		kit.SettingsRule(p)
		s.SwitchSetting(p, "term-copy-select", tx.TerminalCopyOnSelect(), tx.TerminalCopyOnSelectDesc(), &tp.CopyOnSelect)
		kit.SettingsRule(p)
		s.SelectSetting(p, "term-right-click", tx.TerminalRightClick(), &tp.RightClick, []kit.SelectOption{
			{Value: "menu", Label: tx.TerminalRightClickMenu()},
			{Value: "copy-or-paste", Label: tx.TerminalRightClickCopyOrPaste()},
			{Value: "paste", Label: tx.TerminalRightClickPaste()},
		})
		kit.SettingsRule(p)
		number("term-scrollback-mb", tx.TerminalScrollbackMB(), tx.TerminalScrollbackDesc(), &tp.ScrollbackMB, 1, 256, 5)
	})
}

// renderTerminalSettingsPreview is a small terminal that looks as tp says.
func (s *Controller) renderTerminalSettingsPreview(tx locales.Messages, tp *prefs.TerminalPreferences) {
	th := live.Memo(func() TerminalPreviewTheme { return s.host.TerminalPreviewTheme(tp, s.TargetPreviewDark()) })
	ink := func(alpha float32) func() style.Color {
		return func() style.Color { return th().Foreground.Alpha(alpha) }
	}
	hue := func(i int) func() style.Color { return func() style.Color { return th().Palette[i] } }
	lineH := func() float32 { return max(float32(16), th().FontSize*th().LineHeight) }
	word := func(text string, color func() style.Color) {
		ui.Text(text).Style(style.Font(func() string { return th().FontFamily }), style.FontSize(func() float32 { return th().FontSize }),
			style.FontWeight(kit.WeightRegular), style.TextColor(color), style.SingleLine(true))
	}
	cursor := live.Of(func() string { return tp.CursorStyle })

	edge := style.Palette.Text.Alpha(.075)
	if kit.IsDark() {
		edge = style.Palette.Text.Alpha(.085)
	}
	if kit.HighContrast() {
		edge = style.Palette.Border
	}
	ui.Column().Key("terminal-settings-preview").
		Style(style.Width(style.Fill), style.Radius(13), style.Padding(14, 16), style.Gap(10), style.BorderWidth(1), style.BorderColor(edge),
			style.Background(func() style.Color {
				if th().Transparent {
					return th().Background.Alpha(0.78)
				}
				return th().Background
			})).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Gap(8)).Children(func() {
			kit.TerminalIcon.StandardView(ink(0.7)).Style(style.NoShrink(true))
			ui.Text(tx.TerminalPreviewTitle()).Style(style.FontSize(kit.FontLabel), style.FontWeight(kit.WeightMedium), style.TextColor(ink(0.7)), style.Grow(1), style.SingleLine(true))
			ui.Text(func() string {
				if th().ShellDark {
					return tx.SchemeDark()
				}
				return tx.SchemeLight()
			}).Style(style.FontSize(kit.FontCaption), style.TextColor(ink(0.55)), style.SingleLine(true), style.NoShrink(true))
		})

		ui.Column().Style(style.Width(style.Fill), style.Gap(3)).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Height(lineH), style.Gap(6)).Children(func() {
				word("~/Kong", hue(4))
				word("❯", hue(2))
				word("go test ./...", ink(1))
				// An underline is as wide as a block, and stands at its foot.
				ui.Box().Key("term-preview-cursor").Style(
					style.Width(func() float32 {
						if cursor() == "bar" {
							return 2.5
						}
						return max(7, th().FontSize*0.58)
					}),
					style.Height(func() float32 { return max(12, th().FontSize*1.05) }), style.Justify(style.End)).Children(func() {
					ui.Box().Style(style.Width(style.Fill),
						style.Height(func() float32 {
							if cursor() == "underline" {
								return 2.5
							}
							return max(12, th().FontSize*1.05)
						}),
						style.Radius(func() float32 {
							switch cursor() {
							case "bar":
								return 1
							case "underline":
								return 0
							}
							return 1.5
						}),
						style.Background(func() style.Color {
							if th().Cursor.A == 0 {
								return th().Foreground
							}
							return th().Cursor
						}))
				})
			})
			ui.Row().Style(style.Width(style.Fill), style.Height(lineH), style.Gap(8)).Children(func() {
				word("ok", hue(2))
				word("kong/terminal", ink(1))
			})
		})

		ui.Row().Key("term-preview-ansi").Style(style.Width(style.Fill), style.Gap(4)).Children(func() {
			for i := range 16 {
				ui.Box().Style(style.Width(14), style.Height(14), style.Radius(3.5), style.NoShrink(true), style.Background(hue(i)), style.BorderWidth(0.5), style.BorderColor(ink(0.18)))
			}
		})
	})
}
