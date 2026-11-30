package pixelart

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestStatusSpritesRepaintWithoutRebuilding(t *testing.T) {
	p := testPixelPalette()
	for _, tc := range []struct {
		name     string
		interval time.Duration
		render   func(*ui.Context, bool)
	}{
		{"orbit", 75 * time.Millisecond, func(c *ui.Context, off bool) {
			RenderOrbitSpinner(c, 28, true, p, off)
		}},
		{"kong mark", 260 * time.Millisecond, func(c *ui.Context, off bool) {
			RenderKongMark(c, 28, true, p, true, off)
		}},
		{"state dot", 240 * time.Millisecond, func(c *ui.Context, off bool) {
			RenderStateDot(c, 28, p.Primary, p.Secondary, true, off)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			builds := 0
			tt := ui.NewTesterWith(func(c *ui.Context) {
				builds++
				ui.Box(c).Fill().Background(p.Canvas).Center().Children(func() {
					tc.render(c, c.Preferences().ReduceMotion)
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
			if builds != initialBuilds || !imagesEqual(before, tt.Image()) || tt.FramePending() {
				t.Fatal("expected the sprite to stay still with Reduce Motion enabled")
			}
		})
	}
}
