package kit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/live"
)

// Fold is a long text that shows its beginning until the user opens it. Keep
// one for each place a text stands in: it remembers how tall the text was, so
// a page that is shown again has its height at once.
type Fold struct {
	Open bool
	tall ui.Signal[float32]
}

const (
	// foldSlack is how much more than its beginning a text has to have to be
	// folded. To hide less is not worth a press.
	foldSlack = float32(80)
	foldFade  = float32(56)
)

// Render draws a text. One that is much taller than low shows no more than
// that, and runs out softly into back, the colour it stands on. It returns
// whether the text can be folded and so needs a button that turns Open.
func (f *Fold) Render(key any, low float32, back s.Color, still bool, text func()) func() bool {
	folds := func() bool { return f.tall.Get() >= low+foldSlack }
	open := Moving(func() float32 { return BoolToFloat(f.Open) }, MotionControlAnim(MotionContextMode()), still)
	clip := ui.Column().Key(key).Style(s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true), s.Dynamic(func() s.Attr {
		tall := f.tall.Get()
		switch {
		case tall == 0: // not laid out yet
			return s.Of(s.MaxHeight(low), s.Overflow(s.ClipY))
		case !folds() || open.Get() >= .999:
			return s.Of()
		}
		return s.Of(s.Height(low+(tall-low)*max(0, open.Get())), s.Overflow(s.ClipY))
	}))
	clip.Children(func() {
		in := ui.Column().Key("in").Style(s.Width(s.Fill), s.MinWidth(0), s.NoShrink(true)).Children(text)
		ui.Watch(in.Size().Get, func(is, _ ui.Size) {
			if is.Height > 0 {
				f.tall.Set(is.Height)
			}
		})
		live.Show(func() bool { return folds() && open.Get() < .999 }, func() {
			ui.Box().Key("fade").PassThrough(true).Style(s.Position(s.Absolute), s.Left(0), s.Right(0), s.Bottom(0), s.Height(foldFade),
				s.Opacity(func() float32 { return min(1, 1-open.Get()) }),
				ui.GradientFill(ui.LinearGradient{Angle: 180, Stops: []ui.GradientStop{{Color: back.Alpha(0), At: 0}, {Color: back, At: 1}}}))
		})
	})
	return live.Of(folds)
}
