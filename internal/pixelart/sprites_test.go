package pixelart

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestStatusSpritesRepaintWithoutRebuilding(t *testing.T) {
	p := testPixelPalette()
	for _, tc := range []struct {
		name     string
		interval time.Duration
		render   func(bool)
	}{
		{"orbit", 75 * time.Millisecond, func(off bool) {
			RenderOrbitSpinner(28, true, p, off)
		}},
		{"kong mark", 260 * time.Millisecond, func(off bool) {
			RenderKongMark(28, true, p, func() bool { return true }, off)
		}},
		{"state dot", 240 * time.Millisecond, func(off bool) {
			RenderStateDot(28, p.Primary, p.Secondary, true, off)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			builds := 0
			tt := ui.NewTesterWith(func() {
				c := ui.Current()
				ui.DynamicOn(func() bool { return c.Preferences().ReduceMotion }, func(still bool) {
					builds++
					ui.Box().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Canvas), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
						tc.render(still)
					})
				})
			}, 64, 64, ui.TesterOptions{Now: time.Unix(0, 0)})
			before := tt.Image()
			initialBuilds := builds
			tt.Advance(tc.interval)
			if builds != initialBuilds {
				t.Fatalf("animation rebuilt the view %d times", builds-initialBuilds)
			}
			if imagesEqual(before, tt.Image()) {
				t.Fatal("expected the animation to repaint at the next step")
			}

			tt.SetPreferences(ui.Preferences{ReduceMotion: true})
			before = tt.Image()
			initialBuilds = builds
			tt.Advance(3 * tc.interval)
			if builds != initialBuilds || !imagesEqual(before, tt.Image()) || tt.FrameRequested() {
				t.Fatal("expected the sprite to stay still with Reduce Motion enabled")
			}
		})
	}
}
