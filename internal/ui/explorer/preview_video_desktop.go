//go:build !ios && !android

package explorer

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
)

// openMovie opens the video at source, which stands still at its start. There
// is neither a player nor an error while the window is not there to show it.
func (ex *Controller) openMovie(source string, muted, loop bool) (moviePlayer, error) {
	player, err := kit.OpenVideo(source)
	if err != nil {
		return nil, err
	}
	player.SetMuted(muted).SetLoop(loop).Pause()
	return player, nil
}

func drawMovie(movie moviePlayer, key string, _ s.Color) {
	ui.Video(movie.(*ui.VideoPlayer)).Fit(ui.Contain).Key(key).Style(s.Grow(1), s.MinHeight(0), s.MinWidth(0))
}

func muteMovie(movie moviePlayer, on bool) { movie.(*ui.VideoPlayer).SetMuted(on) }
func loopMovie(movie moviePlayer, on bool) { movie.(*ui.VideoPlayer).SetLoop(on) }
