//go:build !ios && !android

package terminal

import (
	"github.com/egoist/mygo/plugins/terminal"
)

func (c *Controller) cursorStyleFromPrefs() terminal.CursorStyle {
	switch c.host.TerminalPrefs().CursorStyle {
	case "bar":
		return terminal.CursorBar
	case "underline":
		return terminal.CursorUnderline
	default:
		return terminal.CursorBlock
	}
}

func (c *Controller) copyOnSelectFromPrefs() terminal.CopyOnSelect {
	if c.host.TerminalPrefs().CopyOnSelect {
		return terminal.CopyOnSelectClipboard
	}
	return terminal.CopyOnSelectNone
}

func (c *Controller) rightClickFromPrefs() terminal.RightClickAction {
	switch c.host.TerminalPrefs().RightClick {
	case "copy-or-paste":
		return terminal.RightClickCopyOrPaste
	case "paste":
		return terminal.RightClickPaste
	default:
		return terminal.RightClickContextMenu
	}
}

type appliedStructuralOpts struct {
	transparent bool
	cursor      terminal.CursorStyle
	noBlink     bool
	optionAsAlt bool
	rightClick  terminal.RightClickAction
	scrollback  int
}

func (c *Controller) currentStructuralOpts() appliedStructuralOpts {
	tp := c.host.TerminalPrefs()
	return appliedStructuralOpts{
		transparent: c.TransparentFromPrefs(),
		cursor:      c.cursorStyleFromPrefs(),
		noBlink:     !tp.CursorBlink,
		optionAsAlt: tp.OptionAsAlt,
		rightClick:  c.rightClickFromPrefs(),
		scrollback:  c.ScrollbackBytesFromPrefs(),
	}
}

// ApplySettingsLive pushes preference changes to open desktop terminal views,
// reattaching cleanly when structural options changed.
func (c *Controller) ApplySettingsLive() {
	if c == nil || c.host == nil || c.ViewCount() == 0 {
		return
	}
	light, dark := c.ResolvedThemes()
	font := c.fontFromPrefs()
	cos := c.copyOnSelectFromPrefs()
	wantStruct := c.currentStructuralOpts()

	c.mu.Lock()
	views := make(map[string]*BlockView, len(c.views))
	for k, v := range c.views {
		views[k] = v
	}
	c.mu.Unlock()

	for blockID, v := range views {
		if v == nil || v.Term == nil {
			continue
		}
		if v.chrome.appliedStruct != wantStruct {
			c.ReattachView(blockID, v)
			continue
		}
		v.Term.SetTheme(light, dark)
		v.Term.SetFont(font)
		v.Term.SetCopyOnSelect(cos)
	}
}
