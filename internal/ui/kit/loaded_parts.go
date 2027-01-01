package kit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// LoadedPart is a part of a video that is on this device, as shares of its
// length.
type LoadedPart struct{ From, To float32 }

// DrawLoaded marks the loaded parts on the track of a seek bar.
func DrawLoaded(pt *ui.Painter, track ui.Rect, color s.Color, parts []LoadedPart) {
	for _, part := range parts {
		pt.Fill(ui.Rect{X: track.X + track.W*part.From, Y: track.Y, W: track.W * (part.To - part.From), H: track.H}, color, track.H/2)
	}
}
