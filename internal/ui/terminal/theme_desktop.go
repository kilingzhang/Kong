//go:build !ios && !android

package terminal

import (
	"github.com/egoist/mygo/plugins/terminal"
)

func (c *Controller) paddingFromPrefs() terminal.Padding {
	ip := c.host.InterfacePrefs()
	return terminal.Padding{
		X: max(float32(0), float32(ip.PaddingX)),
		Y: max(float32(0), float32(ip.PaddingY)),
	}
}

func (c *Controller) paddingColorFromPrefs() terminal.PaddingColor {
	switch c.host.InterfacePrefs().FillProgram {
	case "Always":
		return terminal.PaddingExtendAlways
	case "Never":
		return terminal.PaddingBackground
	default:
		return terminal.PaddingExtend
	}
}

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

func (c *Controller) scrollMultiplierFromPrefs() terminal.ScrollMultiplier {
	s := float32(c.host.TerminalPrefs().ScrollSpeed)
	if s <= 0 {
		s = 1.0
	}
	return terminal.ScrollMultiplier{
		Precision: s,
		Discrete:  3 * s,
	}
}

type appliedStructuralOpts struct {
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

func (c *Controller) currentStructuralOpts() appliedStructuralOpts {
	tp := c.host.TerminalPrefs()
	pad := c.paddingFromPrefs()
	return appliedStructuralOpts{
		transparent:  c.TransparentFromPrefs(),
		paddingX:     pad.X,
		paddingY:     pad.Y,
		paddingColor: c.paddingColorFromPrefs(),
		cursor:       c.cursorStyleFromPrefs(),
		noBlink:      !tp.CursorBlink,
		optionAsAlt:  tp.OptionAsAlt,
		rightClick:   c.rightClickFromPrefs(),
		scrollback:   c.ScrollbackBytesFromPrefs(),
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
	scrollMult := c.scrollMultiplierFromPrefs()
	minContrast := float32(c.host.TerminalPrefs().MinContrast)
	if minContrast < 1 {
		minContrast = 1
	}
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
		v.Term.SetScrollMultiplier(scrollMult)
		v.Term.SetMinimumContrast(minContrast)
	}
}
