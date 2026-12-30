package answerview

import (
	"errors"
	"os"
	"sync"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/netimage"

	"kong/internal/ui/kit"
)

// avatarSide bounds an avatar's bitmap, in pixels: the largest avatar on the
// densest screen.
const avatarSide = 256

// picture is one picture of a block as it is now: src once it came, err when
// it did not, neither while it is on its way.
type picture struct {
	src ui.ImageSource
	err error
	// draw draws src, covering what it is given.
	draw func(c *ui.Context) ui.Element
}

// picture returns the picture at src, which starts to load the first time it
// is asked for. An https address loads from the web on this device; anything
// else is a file, which the conversation's loader finds. side bounds a web
// picture's bitmap in pixels, 0 for netimage's own bound.
func (v View) picture(c *ui.Context, src string, side int) picture {
	var pic picture
	if kit.IsWebAddress(src) {
		opt := netimage.Options{MaxSide: side, NoFade: v.Pictures != nil}
		pic.src, pic.err = netimage.Load(c, src, opt)
		pic.draw = func(c *ui.Context) ui.Element { return netimage.Image(c, src, opt) }
	} else {
		pic.src, pic.err = v.filePicture(src)
		pic.draw = func(c *ui.Context) ui.Element { return ui.Image(c, pic.src).Fit(ui.Cover) }
	}
	if v.Pictures != nil {
		v.Pictures(src, pic.src != nil, pic.err)
	}
	return pic
}

func (v View) filePicture(src string) (ui.ImageSource, error) {
	if v.MdOpts == nil || v.MdOpts.LoadImage == nil {
		return nil, os.ErrNotExist
	}
	return v.State.filePicture(src, v.MdOpts.LoadImage, v.Host.Invalidate)
}

// fileEntry is a picture file loading or loaded.
type fileEntry struct {
	once sync.Once
	mu   sync.Mutex
	src  ui.ImageSource
	err  error
}

// filePicture returns the picture file at src once loaded, starting to load
// it with load on first ask; invalidate runs when it arrives.
func (s *State) filePicture(src string, load func(string) (ui.ImageSource, error), invalidate func()) (ui.ImageSource, error) {
	got, _ := s.files.LoadOrStore(src, &fileEntry{})
	e := got.(*fileEntry)
	e.once.Do(func() {
		go func() {
			img, err := load(src)
			if err == nil && img == nil {
				err = errors.New("no picture")
			}
			e.mu.Lock()
			e.src, e.err = img, err
			e.mu.Unlock()
			invalidate()
		}()
	})
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.src, e.err
}

// retryPicture forgets how loading src went, so its next showing asks again.
func (s *State) retryPicture(src string) {
	if kit.IsWebAddress(src) {
		netimage.Forget(src)
		return
	}
	s.files.Delete(src)
}
