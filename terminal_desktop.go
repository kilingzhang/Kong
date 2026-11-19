//go:build !ios && !android

package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	"kong/internal/termsvc"
)

type paneTerminal = terminal.Terminal
type paneTerminalTheme = terminal.Theme
type paneTerminalFont = terminal.Font
type paneTerminalSearchStatus = terminal.SearchStatus

func platformTerminalTheme(dark bool) *paneTerminalTheme {
	if dark {
		return terminal.DarkTheme()
	}
	return terminal.LightTheme()
}

func (*app) startPlatformTerminal(string, *paneTerminal) {}

func (*app) renderTerminalSurface(c *ui.Context, _ uiPalette, v *terminalBlockView) ui.Element {
	return terminal.View(c, v.term).Bind(&v.viewHandle).Fill()
}

func terminalCurrentText(term *paneTerminal) string {
	if term == nil {
		return ""
	}
	return term.Text()
}

func terminalReadyForStagedInput(term *paneTerminal, shell, staleText string, waited time.Duration) bool {
	if term == nil {
		return false
	}
	curText := term.Text()
	if staleText != "" && curText == staleText {
		return waited >= 6*time.Second
	}
	snap := term.Snapshot()
	hasPrompt := strings.TrimSpace(curText) != "" || bytes.Contains(snap, []byte("\x1b]133;B"))
	if bytes.Contains(snap, []byte("\x1b[?2004h")) && hasPrompt {
		return true
	}
	switch filepath.Base(strings.TrimSpace(shell)) {
	case "zsh", "fish":
		return waited >= 6*time.Second
	}
	if hasPrompt && waited >= 60*time.Millisecond {
		return true
	}
	return waited >= 1200*time.Millisecond
}

func (a *app) ensureLocalTerminalService() localTerminalService {
	a.term.mu.Lock()
	defer a.term.mu.Unlock()
	if a.term.localSvc != nil {
		return a.term.localSvc
	}
	svc := termsvc.NewService(
		func(list []termsvc.SessionInfo) {
			a.agentRunOnMain(func() {
				a.applyTerminalSessionIndex(list)
			})
		},
		func(ev termsvc.Event) {
			a.agentRunOnMain(func() {
				a.handleTerminalEvent(ev)
			})
		},
	)
	a.term.localSvc = svc
	return svc
}

func (a *app) newClientTerminal(blockID string, conn *termsvc.StreamConn, terminalID string, remote bool) (*terminal.Terminal, terminalAppliedStructuralOpts, error) {
	light, dark := a.resolvedTerminalThemes()
	structOpts := a.currentTerminalStructuralOpts()
	minContrast := float32(a.prefs.Terminal.MinContrast)
	if minContrast < 1 {
		minContrast = 1
	}

	opts := terminal.Options{
		Conn:             conn,
		ResizeByConn:     true,
		Font:             a.terminalFontFromPrefs(),
		Theme:            light,
		DarkTheme:        dark,
		Cursor:           structOpts.cursor,
		NoBlink:          structOpts.noBlink,
		Scrollback:       structOpts.scrollback,
		ScrollMultiplier: a.terminalScrollMultiplierFromPrefs(),
		OptionAsAlt:      structOpts.optionAsAlt,
		CopyOnSelect:     a.terminalCopyOnSelectFromPrefs(),
		RightClick:       structOpts.rightClick,
		Transparent:      structOpts.transparent,
		Padding:          terminal.Padding{X: structOpts.paddingX, Y: structOpts.paddingY},
		PaddingColor:     structOpts.paddingColor,
		MinimumContrast:  minContrast,
		Keybinds:         a.terminalCustomKeybinds(),
		OnTitle: func(title string) {
			a.agentRunOnMain(func() {
				a.applyTerminalTitle(blockID, title)
			})
		},
		OnSearch: func(st terminal.SearchStatus) {
			a.agentRunOnMain(func() {
				if v := a.term.views[blockID]; v != nil {
					v.findStatus = st
					a.invalidateAllWindows()
				}
			})
		},
		OnZoom: func(z terminal.Zoom) bool {
			if z.Reset {
				a.prefs.Terminal.FontSize = 13
			} else {
				a.prefs.Terminal.FontSize += float64(z.Steps)
			}
			a.prefs.Terminal.normalize()
			a.preferencesChanged()
			return true
		},
		OnClear: func(_ terminal.Clear) bool {
			a.clearTerminalBlock(blockID, terminalID, remote)
			return true
		},
		OpenLink: func(link string) bool {
			return a.openTerminalLink(blockID, link)
		},
	}

	term, err := terminal.New(opts)
	return term, structOpts, err
}

func (a *app) terminalCustomKeybinds() []terminal.Keybind {
	var out []terminal.Keybind
	rebind := func(actionID string, act terminal.Action, defMods ui.Modifiers, defKey ui.Key, performable bool) {
		bound := a.prefs.Shortcuts.key(actionID)
		if bound == "" {
			return
		}
		mods, k, ok := parseShortcut(bound)
		if !ok {
			return
		}
		if defKey != ui.KeyUnknown && (mods != defMods || k != defKey) {
			out = append(out, terminal.Keybind{Mods: defMods, Key: defKey, Action: terminal.ActionNone})
		}
		out = append(out, terminal.Keybind{Mods: mods, Key: k, Action: act, Performable: performable})
	}
	rebind("pane.copy", terminal.ActionCopy, ui.Super, ui.KeyC, false)
	rebind("pane.paste", terminal.ActionPaste, ui.Super, ui.KeyV, false)
	rebind("pane.select_all", terminal.ActionSelectAll, ui.Super, ui.KeyA, false)
	rebind("client.font.increase", terminal.ActionIncreaseFontSize, ui.Super|ui.Shift, ui.KeyEqual, false)
	rebind("client.font.decrease", terminal.ActionDecreaseFontSize, ui.Super, ui.KeyMinus, false)
	rebind("client.font.reset", terminal.ActionResetFontSize, ui.Super, ui.Key0, false)
	return out
}
