package kit

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"kong/resources/appmarks"
)

type appMark struct {
	svg   *ui.SVG
	color ui.Color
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
		out[id] = appMark{svg: ui.MustParseSVG([]byte(svg)), color: ui.Hex(m.Color)}
	}
	return out
})

// RenderAppTile draws an app's mark on a tile, or the first letter of its
// name for an app Kong has no mark of.
func RenderAppTile(c *ui.Context, catalogID, name string, size float32) {
	t := c.Theme()
	appTile(c, size, func() {
		if m, ok := appMarks()[catalogID]; ok {
			IconRef{SVG: m.svg}.DrawView(c, size*.54, readableMark(m.color, t), 0, true)
			return
		}
		r, _ := utf8.DecodeRuneInString(strings.ToUpper(strings.TrimSpace(name)))
		if r == utf8.RuneError {
			r = '?'
		}
		ui.Text(c, string(r)).FontSize(size * .44).FontWeight(WeightStrong).TextColor(t.Text.Alpha(.62)).SingleLine()
	})
}

func appTile(c *ui.Context, size float32, mark func()) {
	t := c.Theme()
	ui.Box(c).Size(size, size).Radius(size*.24).Center().Shrink(0).Background(t.Text.Alpha(.045)).Border(.5, t.Text.Alpha(.08)).AccessHidden(true).Children(mark)
}

// readableMark keeps a mark's own color unless it would vanish on the tile,
// as a black mark does in the dark.
func readableMark(mark ui.Color, t *ui.Theme) ui.Color {
	light := (float32(mark.R)*.299 + float32(mark.G)*.587 + float32(mark.B)*.114) / 255
	if t.Dark && light < .36 || !t.Dark && light > .86 {
		return t.Text
	}
	return mark
}
