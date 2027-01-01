//go:build ios || android

package explorer

import (
	"errors"
	"time"

	"github.com/egoist/mygo/plugins/videoplayer"
	s "github.com/egoist/mygo/style"

	"kong/internal/ui/kit"
)

// systemMovie is the player of a phone's system.
type systemMovie struct {
	*videoplayer.Player
	// told is the state that the views know of.
	told videoplayer.State
}

// openMovie opens the video at source, which stands still at its start. There
// is neither a player nor an error while the window is not there to show it.
func (ex *Controller) openMovie(source string, muted, loop bool) (moviePlayer, error) {
	window := ex.host.MainWindow()
	if window == nil || window.IsDestroyed() {
		return nil, nil
	}
	player, err := videoplayer.New(window, source, videoplayer.Options{Loop: loop, Muted: muted})
	if err != nil {
		return nil, err
	}
	m := &systemMovie{Player: player, told: player.State()}
	player.OnState(func(now videoplayer.State) {
		if was := m.told; now != was {
			moved := (now.Position - was.Position).Abs()
			was.Position = now.Position
			// While it plays, a few steps a second are enough to see it go on.
			if now == was && (moved == 0 || now.Playing && moved < 200*time.Millisecond) {
				return
			}
		}
		m.told = now
		ex.host.InvalidateAllWindows()
	})
	return m, nil
}

func (m *systemMovie) Play() {
	if m.State().Ended {
		m.Seek(0)
	}
	m.Player.Play()
}

func (m *systemMovie) Close()                  { m.Destroy() }
func (m *systemMovie) IsPlaying() bool         { return m.State().Playing }
func (m *systemMovie) Ready() bool             { return m.State().Ready }
func (m *systemMovie) Buffering() bool         { return false }
func (m *systemMovie) Position() time.Duration { return m.State().Position }
func (m *systemMovie) Duration() time.Duration { return m.State().Duration }
func (m *systemMovie) Size() (w, h int)        { return m.State().Width, m.State().Height }

func (m *systemMovie) Err() error {
	if why := m.State().Error; why != "" {
		return errors.New(why)
	}
	return nil
}

func drawMovie(movie moviePlayer, key string, backdrop s.Color) {
	kit.RenderResizeSmoothWebView(key, movie.(*systemMovie).Player, kit.ResizeSmoothWebViewOpts{Radius: 10, Background: backdrop}).
		Style(s.Grow(1), s.MinHeight(0), s.MinWidth(0))
}

func muteMovie(movie moviePlayer, on bool) { movie.(*systemMovie).SetVolume(pick[float64](on, 0, 1)) }
func loopMovie(moviePlayer, bool)          {}
