package kit

import "github.com/egoist/mygo/ui"

// Fold is a long text that shows its beginning until the user opens it. Keep
// one for each place a text stands in: it remembers how tall the text was, so
// a page that is shown again has its height at once.
type Fold struct {
	Open bool
	tall float32
}

const (
	// foldSlack is how much more than its beginning a text has to have to be
	// folded. To hide less is not worth a press.
	foldSlack = float32(80)
	foldFade  = float32(56)
)

// Render draws a text. One that is much taller than low shows no more than
// that, and runs out softly into back, the colour it stands on. It reports
// whether the text can be folded and so needs a button that turns Open.
func (f *Fold) Render(c *ui.Context, key any, low float32, back ui.Color, still bool, text func()) bool {
	clip := ui.Column(c.Key(key)).FillWidth().MinWidth(0).Shrink(0)
	open := float32(1)
	clip.Children(func() {
		in := ui.Column(c.Key("in")).FillWidth().MinWidth(0).Shrink(0)
		in.Children(text)
		if h := in.LayoutBounds().H; h > 0 {
			f.tall = h
		}
		tall := f.tall
		in.Draw(func(_ *ui.Painter, r ui.Rect) {
			if off := r.H - tall; off < -.5 || off > .5 {
				// It changed: the next frame knows how tall it is.
				c.Invalidate()
			}
		})
		if tall == 0 {
			clip.MaxHeight(low).ClipY()
			if asked := ui.Local(clip, "asked", func() bool { return false }); !*asked {
				*asked = true
				c.AnimationFrame()
			}
			return
		}
		if tall < low+foldSlack {
			return
		}
		if !f.Open {
			open = 0
		}
		if still || c.Instant() {
			clip.Jump("open", open)
		} else {
			open = clip.AnimateTo("open", open, MotionControlAnim(MotionContextMode(c)))
		}
		if open < .999 {
			clip.Height(low + (tall-low)*max(0, open)).ClipY()
			ui.Box(c.Key("fade")).Absolute().Left(0).Right(0).Bottom(0).Height(foldFade).PassThrough().Opacity(min(1, 1-open)).
				LinearGradient(ui.LinearGradient{Angle: 180, Stops: []ui.GradientStop{{Color: back.Alpha(0), At: 0}, {Color: back, At: 1}}})
		}
	})
	return f.tall >= low+foldSlack
}
