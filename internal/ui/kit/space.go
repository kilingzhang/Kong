package kit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Space tells how large the box is that it is made in, in the very frame that lays
// the box out, so that what stands in it can be placed by it. It is zero before.
func Space() func() ui.Size {
	space := ui.NewSignal(ui.Size{})
	ui.Box().Style(s.Position(s.Absolute), s.Insets(0)).IgnoreInput(true).AccessHidden(true).Placer(spaceTeller{space})
	return space.Get
}

type spaceTeller struct{ space *ui.Signal[ui.Size] }

func (t spaceTeller) ContentSize() (w, h float32) { return 0, 0 }

func (t spaceTeller) Place(w, h float32) {
	t.space.Set(ui.Size{Width: w, Height: h})
}
