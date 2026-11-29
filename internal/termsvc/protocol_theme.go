//go:build !ios && !android

package termsvc

import (
	"kong/internal/kongproto"

	"github.com/egoist/mygo/plugins/terminal"
)

func wireToTheme(w kongproto.WireTheme) *terminal.Theme {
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
