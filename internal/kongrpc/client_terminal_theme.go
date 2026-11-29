//go:build !ios && !android

package kongrpc

import (
	"kong/internal/kongproto"

	"github.com/egoist/mygo/plugins/terminal"
)

func themeToWire(th *terminal.Theme) kongproto.WireTheme {
	var w kongproto.WireTheme
	w.Foreground = kongproto.WireColor{R: th.Foreground.R, G: th.Foreground.G, B: th.Foreground.B, A: th.Foreground.A}
	w.Background = kongproto.WireColor{R: th.Background.R, G: th.Background.G, B: th.Background.B, A: th.Background.A}
	w.Cursor = kongproto.WireColor{R: th.Cursor.R, G: th.Cursor.G, B: th.Cursor.B, A: th.Cursor.A}
	w.CursorText = kongproto.WireColor{R: th.CursorText.R, G: th.CursorText.G, B: th.CursorText.B, A: th.CursorText.A}
	w.Selection = kongproto.WireColor{R: th.Selection.R, G: th.Selection.G, B: th.Selection.B, A: th.Selection.A}
	w.SelectionText = kongproto.WireColor{R: th.SelectionText.R, G: th.SelectionText.G, B: th.SelectionText.B, A: th.SelectionText.A}
	w.Search = kongproto.WireColor{R: th.Search.R, G: th.Search.G, B: th.Search.B, A: th.Search.A}
	w.SearchText = kongproto.WireColor{R: th.SearchText.R, G: th.SearchText.G, B: th.SearchText.B, A: th.SearchText.A}
	w.SearchSelected = kongproto.WireColor{R: th.SearchSelected.R, G: th.SearchSelected.G, B: th.SearchSelected.B, A: th.SearchSelected.A}
	w.SearchSelectedText = kongproto.WireColor{R: th.SearchSelectedText.R, G: th.SearchSelectedText.G, B: th.SearchSelectedText.B, A: th.SearchSelectedText.A}
	for i, c := range th.Palette {
		w.Palette[i] = kongproto.WireColor{R: c.R, G: c.G, B: c.B, A: c.A}
	}
	return w
}

func (c *StreamConn) UseTheme(th *terminal.Theme) error {
	if th == nil {
		return nil
	}
	msg, err := kongproto.EncodeWireThemeMsg(themeToWire(th))
	if err != nil {
		return err
	}
	return c.writeFrame(msg)
}
