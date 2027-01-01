package kit

import (
	"strconv"

	s "github.com/egoist/mygo/style"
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
func PictureStrip(p Palette, all []Picture, room float32, open func(i int)) {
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
	ui.Row().Key("pictures").Style(s.Width(s.Fill), s.Gap(pictureStripGap), s.NoShrink(true)).Children(func() {
		for i, pic := range all[:count] {
			tile := ui.ButtonBase().Key(i).Style(s.Radius(8), s.Overflow(s.Clip), s.NoShrink(true), s.Background(p.Text.Alpha(.05)), s.BorderWidth(.5), s.BorderColor(p.Text.Alpha(.16)), s.Width(width(pic)), s.Height(pictureStripH)).KeepFocus().FocusRing(false).Label(pic.Name).Tooltip(pic.Name)
			tile.OnClick(func() { open(i) }).Children(func() {
				if pic.Src != nil {
					ui.Image(shown(pic.Src)).Fit(ui.Cover).Style(s.Width(s.Fill), s.Height(s.Fill), s.Radius(8))
				}
			})
		}
		if more := len(all) - count; more > 0 {
			words := "+" + strconv.Itoa(more)
			tile := ui.ButtonBase().Key("more").Style(s.Width(pictureStripMore), s.Height(pictureStripH), s.Radius(8), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Background(p.Text.Alpha(.05))).KeepFocus().FocusRing(false).Label(words)
			tile.Style(s.Hover(s.Background(p.Text.Alpha(.09))))
			tile.OnClick(func() { open(count) }).Children(func() {
				ui.Text(words).Style(s.FontSize(FontLabel), s.FontWeight(s.Weight(WeightMedium)), s.TextColor(p.Muted))
			})
		}
	})
}
