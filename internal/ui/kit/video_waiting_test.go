package kit

import (
	"image"
	"image/draw"
	"image/png"
	"io"
	"os"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/locales"
)

// oneWhiteFrame is a video of a single white frame.
type oneWhiteFrame struct{ sent bool }

func (d *oneWhiteFrame) Next() (ui.VideoFrame, error) {
	if d.sent {
		return ui.VideoFrame{}, io.EOF
	}
	d.sent = true
	img := image.NewRGBA(image.Rect(0, 0, 480, 270))
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)
	return ui.VideoFrame{Image: img, Duration: time.Minute}, nil
}

func (d *oneWhiteFrame) Rewind() error { d.sent = false; return nil }

// TestVideoWaitingKeepsThePictureInPlace checks that a video that stops to
// buffer shows the same picture at the same place, with the notice over its
// middle, and that a wait too short to notice shows nothing.
func TestVideoWaitingKeepsThePictureInPlace(t *testing.T) {
	player, err := ui.NewVideoPlayer(&oneWhiteFrame{})
	if err != nil {
		t.Fatal(err)
	}
	defer player.Close()
	player.Pause()

	const width, height = 480, 600
	buffering := ui.NewSignal(false)
	tx := locales.In("en")
	tt := ui.NewTester(func() {
		ui.Box().Key("stage").Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.RGB(0, 0, 0))).Children(func() {
			ui.Video(player).Fit(ui.Contain).Style(s.Width(s.Fill), s.Height(s.Fill))
			ui.Show(buffering.Get, func() { RenderVideoWaiting(tx, buffering.Get, nil) })
		})
	}, width, height)
	tt.Frame()
	playing := tt.Image()

	buffering.Set(true)
	tt.Frame()
	if n := changedPixels(playing, tt.Image(), image.Rectangle{}); n != 0 {
		t.Fatalf("a wait that just began changed %d pixels", n)
	}

	tt.Advance(time.Second)
	waiting := tt.Image()
	if path := os.Getenv("KONG_VIDEO_WAITING_PNG"); path != "" {
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, waiting); err != nil {
			t.Fatal(err)
		}
	}
	middle := image.Rect(width/2-100, height/2-24, width/2+100, height/2+24)
	if n := changedPixels(playing, waiting, middle); n != 0 {
		t.Fatalf("the notice changed %d pixels away from the middle of the picture", n)
	}
	if changedPixels(playing, waiting, image.Rectangle{}) == 0 {
		t.Fatal("a buffering video says nothing")
	}
}

// changedPixels counts the pixels that differ between a and b outside except.
func changedPixels(a, b *image.RGBA, except image.Rectangle) int {
	n := 0
	for y := a.Rect.Min.Y; y < a.Rect.Max.Y; y++ {
		for x := a.Rect.Min.X; x < a.Rect.Max.X; x++ {
			if (image.Point{X: x, Y: y}).In(except) {
				continue
			}
			if a.RGBAAt(x, y) != b.RGBAAt(x, y) {
				n++
			}
		}
	}
	return n
}
