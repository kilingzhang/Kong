//go:build !ios && !android

package termsvc

import (
	"encoding/json"

	"github.com/egoist/mygo/plugins/terminal"
)

type wireColor struct {
	R uint8 `json:"r"`
	G uint8 `json:"g"`
	B uint8 `json:"b"`
	A uint8 `json:"a"`
}

type wireTheme struct {
	Foreground         wireColor     `json:"foreground"`
	Background         wireColor     `json:"background"`
	Cursor             wireColor     `json:"cursor"`
	CursorText         wireColor     `json:"cursor_text"`
	Selection          wireColor     `json:"selection"`
	SelectionText      wireColor     `json:"selection_text"`
	Search             wireColor     `json:"search"`
	SearchText         wireColor     `json:"search_text"`
	SearchSelected     wireColor     `json:"search_selected"`
	SearchSelectedText wireColor     `json:"search_selected_text"`
	Palette            [16]wireColor `json:"palette"`
}

func themeToWire(th *terminal.Theme) wireTheme {
	var w wireTheme
	w.Foreground = wireColor{R: th.Foreground.R, G: th.Foreground.G, B: th.Foreground.B, A: th.Foreground.A}
	w.Background = wireColor{R: th.Background.R, G: th.Background.G, B: th.Background.B, A: th.Background.A}
	w.Cursor = wireColor{R: th.Cursor.R, G: th.Cursor.G, B: th.Cursor.B, A: th.Cursor.A}
	w.CursorText = wireColor{R: th.CursorText.R, G: th.CursorText.G, B: th.CursorText.B, A: th.CursorText.A}
	w.Selection = wireColor{R: th.Selection.R, G: th.Selection.G, B: th.Selection.B, A: th.Selection.A}
	w.SelectionText = wireColor{R: th.SelectionText.R, G: th.SelectionText.G, B: th.SelectionText.B, A: th.SelectionText.A}
	w.Search = wireColor{R: th.Search.R, G: th.Search.G, B: th.Search.B, A: th.Search.A}
	w.SearchText = wireColor{R: th.SearchText.R, G: th.SearchText.G, B: th.SearchText.B, A: th.SearchText.A}
	w.SearchSelected = wireColor{R: th.SearchSelected.R, G: th.SearchSelected.G, B: th.SearchSelected.B, A: th.SearchSelected.A}
	w.SearchSelectedText = wireColor{R: th.SearchSelectedText.R, G: th.SearchSelectedText.G, B: th.SearchSelectedText.B, A: th.SearchSelectedText.A}
	for i, c := range th.Palette {
		w.Palette[i] = wireColor{R: c.R, G: c.G, B: c.B, A: c.A}
	}
	return w
}

func wireToTheme(w wireTheme) *terminal.Theme {
	th := &terminal.Theme{}
	th.Foreground.R, th.Foreground.G, th.Foreground.B, th.Foreground.A = w.Foreground.R, w.Foreground.G, w.Foreground.B, w.Foreground.A
	th.Background.R, th.Background.G, th.Background.B, th.Background.A = w.Background.R, w.Background.G, w.Background.B, w.Background.A
	th.Cursor.R, th.Cursor.G, th.Cursor.B, th.Cursor.A = w.Cursor.R, w.Cursor.G, w.Cursor.B, w.Cursor.A
	th.CursorText.R, th.CursorText.G, th.CursorText.B, th.CursorText.A = w.CursorText.R, w.CursorText.G, w.CursorText.B, w.CursorText.A
	th.Selection.R, th.Selection.G, th.Selection.B, th.Selection.A = w.Selection.R, w.Selection.G, w.Selection.B, w.Selection.A
	th.SelectionText.R, th.SelectionText.G, th.SelectionText.B, th.SelectionText.A = w.SelectionText.R, w.SelectionText.G, w.SelectionText.B, w.SelectionText.A
	th.Search.R, th.Search.G, th.Search.B, th.Search.A = w.Search.R, w.Search.G, w.Search.B, w.Search.A
	th.SearchText.R, th.SearchText.G, th.SearchText.B, th.SearchText.A = w.SearchText.R, w.SearchText.G, w.SearchText.B, w.SearchText.A
	th.SearchSelected.R, th.SearchSelected.G, th.SearchSelected.B, th.SearchSelected.A = w.SearchSelected.R, w.SearchSelected.G, w.SearchSelected.B, w.SearchSelected.A
	th.SearchSelectedText.R, th.SearchSelectedText.G, th.SearchSelectedText.B, th.SearchSelectedText.A = w.SearchSelectedText.R, w.SearchSelectedText.G, w.SearchSelectedText.B, w.SearchSelectedText.A
	for i, c := range w.Palette {
		th.Palette[i].R, th.Palette[i].G, th.Palette[i].B, th.Palette[i].A = c.R, c.G, c.B, c.A
	}
	return th
}

func encodeThemeMsg(th *terminal.Theme) ([]byte, error) {
	raw, err := json.Marshal(themeToWire(th))
	if err != nil {
		return nil, err
	}
	buf := make([]byte, 1+len(raw))
	buf[0] = OpTheme
	copy(buf[1:], raw)
	return buf, nil
}

func (c *StreamConn) UseTheme(th *terminal.Theme) error {
	if th == nil {
		return nil
	}
	msg, err := encodeThemeMsg(th)
	if err != nil {
		return err
	}
	return c.writeFrame(msg)
}
