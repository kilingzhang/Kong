package kit

import (
	"strconv"

	"github.com/egoist/mygo/ui"
)

// Picture is a picture as far as it is there: Src is nil while it is read, and
// Gone says that there is none to show.
type Picture struct {
	Name string
	Src  ui.ImageSource
	W, H float32
	Gone bool
}

const (
	pictureStripH    = float32(132)
	pictureStripGap  = float32(8)
	pictureStripMore = float32(56)
)

// PictureStrip shows pictures in one line, as many as find room, and how many
// more there are. A press on one opens it, by its place in all.
func PictureStrip(c *ui.Context, p Palette, all []Picture, room float32, open func(i int)) {
	if len(all) == 0 {
		return
	}
	width := func(pic Picture) float32 {
		if pic.Src != nil && pic.H > 0 {
			return max(36, min(pictureStripH*pic.W/pic.H, room))
		}
		return pictureStripH * 4 / 3
	}
	used, count := float32(0), 0
	for i, pic := range all {
		need := width(pic)
		if i > 0 {
			need += pictureStripGap
		}
		rest := float32(0)
		if i < len(all)-1 {
			rest = pictureStripGap + pictureStripMore
		}
		if i > 0 && used+need+rest > room {
			break
		}
		used, count = used+need, i+1
	}
	ui.Row(c.Key("pictures")).FillWidth().Gap(pictureStripGap).Shrink(0).Children(func() {
		for i, pic := range all[:count] {
			tile := ui.ButtonBase(c.Key(i)).Size(width(pic), pictureStripH).Radius(8).Clip().Shrink(0).KeepFocus().FocusRing(false).Label(pic.Name).Tooltip(pic.Name).
				Background(p.Text.Alpha(.05)).Border(.5, p.Text.Alpha(.16))
			tile.OnClick(func() { open(i) }).Children(func() {
				if pic.Src != nil {
					ui.Image(c, pic.Src).Fill().Radius(8).Fit(ui.Cover)
				}
			})
		}
		if more := len(all) - count; more > 0 {
			words := "+" + strconv.Itoa(more)
			tile := ui.ButtonBase(c.Key("more")).Size(pictureStripMore, pictureStripH).Radius(8).Center().Shrink(0).KeepFocus().FocusRing(false).Label(words).Background(p.Text.Alpha(.05))
			if TouchHover(c, tile) {
				tile.Background(p.Text.Alpha(.09))
			}
			tile.OnClick(func() { open(count) }).Children(func() {
				ui.Text(c, words).FontSize(FontLabel).FontWeight(WeightMedium).TextColor(p.Muted)
			})
		}
	})
}
