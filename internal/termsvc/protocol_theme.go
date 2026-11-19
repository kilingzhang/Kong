//go:build !ios && !android

package termsvc

import (
	"encoding/json"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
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

func colorToWire(c ui.Color) wireColor {
	return wireColor{R: c.R, G: c.G, B: c.B, A: c.A}
}

func wireToColor(c wireColor) ui.Color {
	return ui.Color{R: c.R, G: c.G, B: c.B, A: c.A}
}

func themeToWire(th *terminal.Theme) wireTheme {
	var w wireTheme
	w.Foreground = colorToWire(th.Foreground)
	w.Background = colorToWire(th.Background)
	w.Cursor = colorToWire(th.Cursor)
	w.CursorText = colorToWire(th.CursorText)
	w.Selection = colorToWire(th.Selection)
	w.SelectionText = colorToWire(th.SelectionText)
	w.Search = colorToWire(th.Search)
	w.SearchText = colorToWire(th.SearchText)
	w.SearchSelected = colorToWire(th.SearchSelected)
	w.SearchSelectedText = colorToWire(th.SearchSelectedText)
	for i := range th.Palette {
		w.Palette[i] = colorToWire(th.Palette[i])
	}
	return w
}

func wireToTheme(w wireTheme) *terminal.Theme {
	th := &terminal.Theme{
		Foreground:         wireToColor(w.Foreground),
		Background:         wireToColor(w.Background),
		Cursor:             wireToColor(w.Cursor),
		CursorText:         wireToColor(w.CursorText),
		Selection:          wireToColor(w.Selection),
		SelectionText:      wireToColor(w.SelectionText),
		Search:             wireToColor(w.Search),
		SearchText:         wireToColor(w.SearchText),
		SearchSelected:     wireToColor(w.SearchSelected),
		SearchSelectedText: wireToColor(w.SearchSelectedText),
	}
	for i := range w.Palette {
		th.Palette[i] = wireToColor(w.Palette[i])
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
