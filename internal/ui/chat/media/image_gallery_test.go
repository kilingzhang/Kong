package media

import (
	"strconv"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
)

type galleryFixture struct {
	ctr     *Controller
	tt      *ui.Tester
	opts    []ImagePreviewOpenOpts
	loading map[int]bool
}

func newGalleryFixture(t *testing.T, sizes ...[2]int) *galleryFixture {
	t.Helper()
	f := &galleryFixture{ctr: New(newFakeHost()), loading: map[int]bool{}}
	for i, size := range sizes {
		f.opts = append(f.opts, ImagePreviewOpenOpts{
			Label:  "picture-" + strconv.Itoa(i+1) + ".png",
			Src:    ui.NewBitmap(makeTestRGBA(size[0], size[1])),
			Width:  size[0],
			Height: size[1],
		})
	}
	f.tt = ui.NewTester(func() {
		f.ctr.RenderImagePreviewOverlayForWindow(kit.Palette{}, false)
	}, 1120, 760)
	open := func(i int) (ImagePreviewOpenOpts, PictureState) {
		if f.loading[i] {
			return ImagePreviewOpenOpts{}, PictureLoading
		}
		if f.opts[i].Src == nil {
			return ImagePreviewOpenOpts{}, PictureUnavailable
		}
		return f.opts[i], PictureReady
	}
	first := f.opts[0]
	first.Gallery = &ImageGallery{Count: len(f.opts), Open: open}
	f.ctr.OpenImagePreview(first)
	f.tt.Frame()
	t.Cleanup(f.ctr.CloseImagePreview)
	return f
}

func (f *galleryFixture) want(t *testing.T, picture int, after string) {
	t.Helper()
	label := "picture-" + strconv.Itoa(picture) + ".png"
	if st := &f.ctr.ImagePreview; !st.Open || st.Label != label {
		t.Fatalf("after %s: open %v showing %q, want %q", after, st.Open, st.Label, label)
	}
}

// swipe scrolls a touchpad over the dimmed surroundings, with momentum.
func (f *galleryFixture) swipe(dy float32) { f.swipeAlong(0, dy) }

func (f *galleryFixture) swipeAlong(dx, dy float32) {
	f.tt.Advance(time.Second)
	scroll := func(ev ui.ScrollEvent) {
		ev.Precise = true
		f.tt.SendScroll(ui.Point{X: 40, Y: 380}, ev)
	}
	scroll(ui.ScrollEvent{Phase: ui.ScrollBegan})
	for range 6 {
		scroll(ui.ScrollEvent{DX: dx, DY: dy, Phase: ui.ScrollMoved})
	}
	scroll(ui.ScrollEvent{Phase: ui.ScrollEnded})
	for _, momentum := range [...]float32{1, 4, 0} {
		scroll(ui.ScrollEvent{DX: dx * momentum, DY: dy * momentum, Momentum: true})
	}
}

func TestImagePreviewGalleryScrollsThroughPictures(t *testing.T) {
	f := newGalleryFixture(t, [2]int{400, 900}, [2]int{900, 300}, [2]int{600, 600})
	f.tt.Advance(time.Second) // the picture grows as it comes in
	for _, label := range []string{"Previous Image", "Next Image"} {
		if _, ok := f.tt.AccessByRole(ui.RoleButton, label); !ok {
			t.Fatalf("no %q button", label)
		}
	}
	previous, _ := f.tt.AccessByRole(ui.RoleButton, "Previous Image")
	next, _ := f.tt.AccessByRole(ui.RoleButton, "Next Image")
	picture, ok := f.tt.AccessByRole(ui.RoleImage, "picture-1.png")
	if !ok {
		t.Fatal("no picture")
	}
	before := picture.Bounds.X - (previous.Bounds.X + previous.Bounds.W)
	after := next.Bounds.X - (picture.Bounds.X + picture.Bounds.W)
	if before < 11 || before > 13 || after < 11 || after > 13 || previous.Bounds.Y+previous.Bounds.H/2 != 380 {
		t.Fatalf("the arrows are not beside the picture: %+v %+v %+v", previous.Bounds, picture.Bounds, next.Bounds)
	}

	f.swipe(30)
	f.want(t, 2, "one long swipe with momentum")
	// Over the picture itself, too.
	f.tt.Advance(time.Second)
	f.tt.Wheel(ui.Point{X: 560, Y: 380}, 0, 100, false, 0)
	f.want(t, 3, "a wheel notch over the picture")
	f.tt.Advance(time.Second)
	f.tt.Wheel(ui.Point{X: 40, Y: 380}, 0, 100, false, 0)
	f.want(t, 3, "scrolling past the last picture")
	f.swipe(-30)
	f.want(t, 2, "a swipe back")
	f.tt.Key(0, ui.KeyUp)
	f.want(t, 1, "the up arrow")
	f.tt.Key(0, ui.KeyRight)
	f.want(t, 2, "the right arrow")
	if err := f.tt.Click("Previous Image"); err != nil {
		t.Fatal(err)
	}
	f.want(t, 1, "the previous button")
	// At the first picture the button does nothing, and does not close.
	f.tt.Click("Previous Image")
	f.tt.Frame()
	f.want(t, 1, "the previous button at the start")
	f.swipeAlong(30, 0)
	f.want(t, 2, "a swipe sideways")
	if err := f.tt.Click("Next Image"); err != nil {
		t.Fatal(err)
	}
	f.want(t, 3, "the next button")
	if _, ok := f.tt.Find("3 / 3"); !ok {
		t.Fatal("the position in the gallery is not shown")
	}
}

func TestImagePreviewGalleryWaitsAndPassesOver(t *testing.T) {
	f := newGalleryFixture(t, [2]int{400, 400}, [2]int{400, 400}, [2]int{400, 400}, [2]int{400, 400})
	f.opts[1].Src = nil
	f.loading[2] = true

	f.tt.Key(0, ui.KeyDown)
	f.want(t, 1, "a step to a picture still loading, past a broken one")
	f.loading[2] = false
	f.tt.Frame()
	f.want(t, 3, "the picture loading")
}

func TestImagePreviewGalleryPansAZoomedPicture(t *testing.T) {
	f := newGalleryFixture(t, [2]int{400, 900}, [2]int{400, 900})
	f.ctr.ImagePreview.look.zoom.Set(3)
	f.tt.Frame()
	f.tt.Frame()

	f.tt.Advance(time.Second)
	f.tt.Wheel(ui.Point{X: 560, Y: 380}, 0, 100, false, 0)
	f.tt.Advance(time.Second)
	f.want(t, 1, "scrolling over a zoomed picture")
	if f.ctr.ImagePreview.look.scroll.Y() <= 0 {
		t.Fatal("the zoomed picture did not pan")
	}
	f.tt.Wheel(ui.Point{X: 40, Y: 380}, 0, 100, false, 0)
	f.want(t, 2, "scrolling beside a zoomed picture")
	if f.ctr.ImagePreview.Zoom() != 1 || f.ctr.ImagePreview.look.scroll.Y() != 0 {
		t.Fatal("the next picture should open fitted")
	}
}

func TestImagePreviewGalleryClosesFromTheSurroundings(t *testing.T) {
	for name, at := range map[string][2]float32{
		"beside":              {40, 200},
		"above a low picture": {560, 140},
	} {
		t.Run(name, func(t *testing.T) {
			f := newGalleryFixture(t, [2]int{900, 100}, [2]int{900, 100})
			f.tt.Press(ui.Point{X: at[0], Y: at[1]}, 0)
			f.tt.Release(ui.Point{X: at[0], Y: at[1]})
			f.tt.Frame()
			if f.ctr.ImagePreview.Open {
				t.Fatal("a click outside the picture left the preview open")
			}
		})
	}
}

// fingers is the preferences of a device with a touch screen alone.
var fingers = ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}

func TestImagePreviewGalleryFollowsAFinger(t *testing.T) {
	ctr := New(newFakeHost())
	t.Cleanup(ctr.CloseImagePreview)
	pictures := make([]ImagePreviewOpenOpts, 3)
	for i := range pictures {
		pictures[i] = ImagePreviewOpenOpts{Label: strconv.Itoa(i), Src: ui.NewBitmap(makeTestRGBA(600, 600))}
	}
	first := pictures[0]
	first.Gallery = &ImageGallery{Count: len(pictures), Open: func(i int) (ImagePreviewOpenOpts, PictureState) {
		return pictures[i], PictureReady
	}}
	ctr.OpenImagePreview(first)
	tt := ui.NewTesterWith(func() { ctr.RenderImagePreviewOverlayForWindow(kit.Palette{}, false) }, 1120, 760, ui.TesterOptions{Preferences: fingers})
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, "Next Image"); ok {
		t.Fatal("a touch screen has side buttons over the picture")
	}

	swipe := func(from, to float32, want string) {
		t.Helper()
		tt.Advance(time.Second)
		tt.FingerDown(ui.Point{X: from, Y: 380})
		for i := 1; i <= 10; i++ {
			tt.Advance(16 * time.Millisecond)
			tt.FingerMove(ui.Point{X: from + (to-from)*float32(i)/10, Y: 380})
			tt.Frame()
		}
		tt.FingerUp(ui.Point{X: to, Y: 380})
		tt.Advance(time.Second)
		tt.Frame()
		if st := &ctr.ImagePreview; !st.Open || st.Label != want {
			t.Fatalf("after a swipe from %v to %v: open %v showing %q, want %q", from, to, st.Open, st.Label, want)
		}
	}
	swipe(680, 440, "1")
	swipe(680, 440, "2")
	swipe(680, 440, "2")
	swipe(440, 680, "1")
}
