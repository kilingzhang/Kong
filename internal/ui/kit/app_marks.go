package kit

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/resources/appmarks"
)

type appMark struct {
	svg   *ui.SVG
	color s.Color
}

// appMarks are the bundled marks by the app's ID in Kong's own list.
var appMarks = sync.OnceValue(func() map[string]appMark {
	var doc struct {
		Marks map[string]struct{ Color, Path string } `json:"marks"`
	}
	if err := json.Unmarshal(appmarks.JSON, &doc); err != nil {
		panic("app marks: " + err.Error())
	}
	out := make(map[string]appMark, len(doc.Marks))
	for id, m := range doc.Marks {
		svg := fmt.Sprintf(`<svg viewBox="0 0 24 24" xmlns="http://www.w3.org/2000/svg"><path fill="currentColor" d="%s"/></svg>`, m.Path)
		out[id] = appMark{svg: ui.MustParseSVG([]byte(svg)), color: s.Hex(m.Color)}
	}
	return out
})

// RenderAppTile draws an app's mark on a tile, or the first letter of its
// name for an app Kong has no mark of.
func RenderAppTile(catalogID, name string, size float32) {
	t := Theme()
	appTile(size, func() {
		if m, ok := appMarks()[catalogID]; ok {
			IconRef{SVG: m.svg}.DrawView(size*.54, readableMark(m.color, t), 0, true)
			return
		}
		r, _ := utf8.DecodeRuneInString(strings.ToUpper(strings.TrimSpace(name)))
		if r == utf8.RuneError {
			r = '?'
		}
		ui.Text(string(r)).Style(s.FontSize(size*.44), s.FontWeight(s.Weight(WeightStrong)), s.TextColor(s.Palette.Text.Alpha(.62)), s.SingleLine(true))
	})
}

func appTile(size float32, mark func()) {
	ui.Box().Style(s.Width(size), s.Height(size), s.Radius(size*.24), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Background(s.Palette.Text.Alpha(.045)), s.BorderWidth(.5), s.BorderColor(s.Palette.Text.Alpha(.08))).AccessHidden(true).Children(mark)
}

// readableMark keeps a mark's own color unless it would vanish on the tile,
// as a black mark does in the dark.
func readableMark(mark s.Color, t *ui.Theme) s.Color {
	light := (float32(mark.R)*.299 + float32(mark.G)*.587 + float32(mark.B)*.114) / 255
	if t.Dark && light < .36 || !t.Dark && light > .86 {
		return t.Text
	}
	return mark
}
