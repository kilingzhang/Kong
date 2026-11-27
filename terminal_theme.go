//go:build !ios && !android

package main

import (
	"github.com/egoist/mygo/plugins/terminal"
)

func (a *app) terminalPaddingFromPrefs() terminal.Padding {
	return terminal.Padding{
		X: max(float32(0), float32(a.prefs.Interface.PaddingX)),
		Y: max(float32(0), float32(a.prefs.Interface.PaddingY)),
	}
}

func (a *app) terminalPaddingColorFromPrefs() terminal.PaddingColor {
	switch a.prefs.Interface.FillProgram {
	case "Always":
		return terminal.PaddingExtendAlways
	case "Never":
		return terminal.PaddingBackground
	default:
		return terminal.PaddingExtend
	}
}

func (a *app) terminalCursorStyleFromPrefs() terminal.CursorStyle {
	switch a.prefs.Terminal.CursorStyle {
	case "bar":
		return terminal.CursorBar
	case "underline":
		return terminal.CursorUnderline
	default:
		return terminal.CursorBlock
	}
}

func (a *app) terminalCopyOnSelectFromPrefs() terminal.CopyOnSelect {
	if a.prefs.Terminal.CopyOnSelect {
		return terminal.CopyOnSelectClipboard
	}
	return terminal.CopyOnSelectNone
}

func (a *app) terminalRightClickFromPrefs() terminal.RightClickAction {
	switch a.prefs.Terminal.RightClick {
	case "copy-or-paste":
		return terminal.RightClickCopyOrPaste
	case "paste":
		return terminal.RightClickPaste
	default:
		return terminal.RightClickContextMenu
	}
}

func (a *app) terminalScrollMultiplierFromPrefs() terminal.ScrollMultiplier {
	s := float32(a.prefs.Terminal.ScrollSpeed)
	if s <= 0 {
		s = 1.0
	}
	return terminal.ScrollMultiplier{
		Precision: s,
		Discrete:  3 * s,
	}
}

type terminalAppliedStructuralOpts struct {
	transparent  bool
	paddingX     float32
	paddingY     float32
	paddingColor terminal.PaddingColor
	cursor       terminal.CursorStyle
	noBlink      bool
	optionAsAlt  bool
	rightClick   terminal.RightClickAction
	scrollback   int
}

func (a *app) currentTerminalStructuralOpts() terminalAppliedStructuralOpts {
	pad := a.terminalPaddingFromPrefs()
	return terminalAppliedStructuralOpts{
		transparent:  a.terminalTransparentFromPrefs(),
		paddingX:     pad.X,
		paddingY:     pad.Y,
		paddingColor: a.terminalPaddingColorFromPrefs(),
		cursor:       a.terminalCursorStyleFromPrefs(),
		noBlink:      !a.prefs.Terminal.CursorBlink,
		optionAsAlt:  a.prefs.Terminal.OptionAsAlt,
		rightClick:   a.terminalRightClickFromPrefs(),
		scrollback:   a.terminalScrollbackBytesFromPrefs(),
	}
}

func (a *app) applyTerminalSettingsLive() {
	if len(a.term.views) == 0 {
		return
	}
	light, dark := a.resolvedTerminalThemes()
	font := a.terminalFontFromPrefs()
	cos := a.terminalCopyOnSelectFromPrefs()
	scrollMult := a.terminalScrollMultiplierFromPrefs()
	minContrast := float32(a.prefs.Terminal.MinContrast)
	if minContrast < 1 {
		minContrast = 1
	}
	wantStruct := a.currentTerminalStructuralOpts()

	for blockID, v := range a.term.views {
		if v == nil || v.term == nil {
			continue
		}
		if v.chrome.appliedStruct != wantStruct {
			a.reattachTerminalView(blockID, v)
			continue
		}
		v.term.SetTheme(light, dark)
		v.term.SetFont(font)
		v.term.SetCopyOnSelect(cos)
		v.term.SetScrollMultiplier(scrollMult)
		v.term.SetMinimumContrast(minContrast)
	}
}
