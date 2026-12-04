//go:build !ios && !android

package terminal

import (
	"bytes"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
)

// Desktop terminal type aliases wrap mygo/plugins/terminal directly.
type (
	PaneTerminal = terminal.Terminal
	Theme        = terminal.Theme
	Font         = terminal.Font
	SearchStatus = terminal.SearchStatus
)

func platformTheme(dark bool) *Theme {
	if dark {
		return terminal.DarkTheme()
	}
	return terminal.LightTheme()
}

func (*Controller) startPlatform(string, *PaneTerminal) {}

func (*Controller) renderSurface(c *ui.Context, _ kit.Palette, v *BlockView) ui.Element {
	var termEl ui.Element
	kit.RenderResizeSmoothSurface(c, "term-surf", true, kit.ResizeSmoothWebViewOpts{}, func() ui.Element {
		termEl = terminal.View(c.Key("term-surface-inner"), v.Term).Bind(&v.viewHandle)
		return termEl
	})
	return termEl
}

// CurrentText reads visible viewport text from a live desktop terminal.
func CurrentText(term *PaneTerminal) string {
	if term == nil {
		return ""
	}
	return term.Text()
}

func readyForStagedInput(term *PaneTerminal, shell, staleText string, waited time.Duration) bool {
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

func (c *Controller) newClientTerminal(blockID string, conn *kongrpc.StreamConn, terminalID string, remote bool) (*terminal.Terminal, appliedStructuralOpts, error) {
	light, dark := c.ResolvedThemes()
	structOpts := c.currentStructuralOpts()
	minContrast := float32(c.host.TerminalPrefs().MinContrast)
	if minContrast < 1 {
		minContrast = 1
	}

	opts := terminal.Options{
		Conn:             conn,
		ResizeByConn:     true,
		Font:             c.fontFromPrefs(),
		Theme:            light,
		DarkTheme:        dark,
		Cursor:           structOpts.cursor,
		NoBlink:          structOpts.noBlink,
		Scrollback:       structOpts.scrollback,
		ScrollMultiplier: c.scrollMultiplierFromPrefs(),
		OptionAsAlt:      structOpts.optionAsAlt,
		CopyOnSelect:     c.copyOnSelectFromPrefs(),
		RightClick:       structOpts.rightClick,
		Transparent:      structOpts.transparent,
		Padding:          terminal.Padding{X: structOpts.paddingX, Y: structOpts.paddingY},
		PaddingColor:     structOpts.paddingColor,
		MinimumContrast:  minContrast,
		Keybinds:         c.customKeybinds(),
		OnTitle: func(title string) {
			c.host.RunOnMain(func() {
				c.applyTitle(blockID, title)
			})
		},
		OnSearch: func(st terminal.SearchStatus) {
			c.host.RunOnMain(func() {
				if v := c.View(blockID); v != nil {
					v.Staging.FindStatus = st
					c.host.InvalidateAllWindows()
				}
			})
		},
		OnZoom: func(z terminal.Zoom) bool {
			c.host.ApplyFontZoom(z.Reset, z.Steps)
			return true
		},
		OnClear: func(_ terminal.Clear) bool {
			c.ClearBlock(blockID, terminalID)
			return true
		},
		OpenLink: func(link string) bool {
			return c.OpenLink(blockID, link)
		},
	}

	term, err := terminal.New(opts)
	return term, structOpts, err
}

func (c *Controller) customKeybinds() []terminal.Keybind {
	var out []terminal.Keybind
	rebind := func(actionID string, act terminal.Action, defMods ui.Modifiers, defKey ui.Key, performable bool) {
		mods, k, ok := c.host.ShortcutBinding(actionID)
		if !ok {
			return
		}
		if defKey != ui.KeyUnknown && (mods != defMods || k != defKey) {
			out = append(out, terminal.Keybind{Mods: defMods, Key: defKey, Action: terminal.ActionNone})
		}
		out = append(out, terminal.Keybind{Mods: mods, Key: k, Action: act, Performable: performable})
	}
	rebind("pane.copy", terminal.ActionCopy, ui.Cmd, ui.KeyC, false)
	rebind("pane.paste", terminal.ActionPaste, ui.Cmd, ui.KeyV, false)
	rebind("pane.select_all", terminal.ActionSelectAll, ui.Cmd, ui.KeyA, false)
	rebind("client.font.increase", terminal.ActionIncreaseFontSize, ui.Cmd|ui.Shift, ui.KeyEqual, false)
	rebind("client.font.decrease", terminal.ActionDecreaseFontSize, ui.Cmd, ui.KeyMinus, false)
	rebind("client.font.reset", terminal.ActionResetFontSize, ui.Cmd, ui.Key0, false)
	return out
}
