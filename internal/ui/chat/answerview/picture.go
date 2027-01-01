package answerview

import (
	"context"
	"os"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/netimage"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// avatarSide bounds an avatar's bitmap, in pixels: the largest avatar on the
// densest screen.
const avatarSide = 256

// picture is one picture of a block.
type picture struct {
	now func() netimage.Picture
	// show shows the one that came, covering what it is given.
	show func() ui.Element
}

// picture returns the picture at src, which starts to load the first time it
// is asked for. An https address loads from the web on this device; anything
// else is a file, which the conversation's loader finds. side bounds a web
// picture's bitmap in pixels, 0 for netimage's own bound.
func (v View) picture(src string, side int) picture {
	var pic picture
	if kit.IsWebAddress(src) {
		opt := netimage.Options{MaxSide: side, NoFade: v.Pictures != nil}
		pic.now = netimage.Follow(src, opt).Get
		pic.show = func() ui.Element { return netimage.Image(src, opt) }
	} else {
		pic.now = live.Of(v.State.file(src, v.loadFile, v.Host.Invalidate).now)
		pic.show = func() ui.Element {
			came := ui.Untrack(pic.now).Source
			return ui.Image(func() ui.ImageSource { return came }).Fit(ui.Cover).Element
		}
	}
	if v.Pictures != nil {
		ui.WatchFunc(pic.now, func(now, _ netimage.Picture) { v.Pictures(src, &now) },
			func(a, b netimage.Picture) bool { return stageOf(a) == stageOf(b) })
		ui.OnCleanup(func() { v.Pictures(src, nil) })
	}
	return pic
}

func (v View) loadFile(src string) (ui.ImageSource, error) {
	if v.MdOpts == nil || v.MdOpts.LoadImage == nil {
		return nil, os.ErrNotExist
	}
	return v.MdOpts.LoadImage(context.Background(), src)
}
