package cosmos

import (
	"image"
	"math"
	"sync"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var (
	hd2dGlowMu sync.RWMutex
	//archlint:allow ARCH-GLOBAL-MAP bounded <=96 bitmap cache for optical glow
	hd2dGlowCache = make(map[int]*ui.Bitmap)
)

// drawHD2DGlow paints a cached soft radial optical bloom halo centered at (cx, cy).
// Never schedules animation timers on its own.
func DrawGlow(pt *ui.Painter, cx, cy, r float32, c s.Color, a float32) {
	if pt == nil || r <= 0 || a <= 0 {
		return
	}
	step := int(clamp01f(a)*28 + 0.5)
	if step <= 0 {
		return
	}
	key := step<<24 | int(c.R)<<16 | int(c.G)<<8 | int(c.B)
	hd2dGlowMu.RLock()
	bmp := hd2dGlowCache[key]
	hd2dGlowMu.RUnlock()
	if bmp == nil {
		hd2dGlowMu.Lock()
		bmp = hd2dGlowCache[key]
		if bmp == nil {
			if len(hd2dGlowCache) > 96 {
				clear(hd2dGlowCache)
			}
			const n = 64
			img := image.NewRGBA(image.Rect(0, 0, n, n))
			alpha := float64(step) / 28.0
			for y := range n {
				for x := range n {
					dx, dy := (float64(x)+0.5)/n*2-1, (float64(y)+0.5)/n*2-1
					d2 := dx*dx + dy*dy
					v := alpha * math.Exp(-d2*4.5) * math.Max(0, 1-d2)
					i := img.PixOffset(x, y)
					img.Pix[i] = uint8(float64(c.R)*v + 0.5)
					img.Pix[i+1] = uint8(float64(c.G)*v + 0.5)
					img.Pix[i+2] = uint8(float64(c.B)*v + 0.5)
					img.Pix[i+3] = uint8(255*v + 0.5)
				}
			}
			bmp = ui.NewBitmap(img)
			hd2dGlowCache[key] = bmp
		}
		hd2dGlowMu.Unlock()
	}
	pt.Image(bmp, ui.Rect{X: cx - r, Y: cy - r, W: 2 * r, H: 2 * r}, ui.FillBox)
}

func clamp01f(v float32) float32 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}
