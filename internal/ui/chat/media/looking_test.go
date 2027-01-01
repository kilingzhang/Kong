package media

import (
	"image"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/imageeditor"
	"kong/internal/ui/kit"
)

// opened is a picture alone in the preview.
func opened(t *testing.T, w, h int, prefs ui.Preferences) (*Controller, *ui.Tester) {
	t.Helper()
	ctr := New(newFakeHost())
	ctr.OpenImagePreview(ImagePreviewOpenOpts{Label: "one.png", Src: ui.NewBitmap(makeTestRGBA(w, h)), Width: w, Height: h})
	t.Cleanup(ctr.CloseImagePreview)
	tt := ui.NewTesterWith(func() { ctr.RenderImagePreviewOverlayForWindow(kit.Palette{}, false) }, 1120, 760, ui.TesterOptions{Preferences: prefs})
	tt.Frame()
	return ctr, tt
}

func drag(tt *ui.Tester, from, to ui.Point) {
	tt.PressButton(from, 0, 0)
	for i := 1; i <= 8; i++ {
		tt.Advance(16 * time.Millisecond)
		part := float32(i) / 8
		tt.MoveTo(ui.Point{X: from.X + (to.X-from.X)*part, Y: from.Y + (to.Y-from.Y)*part})
	}
	tt.Advance(100 * time.Millisecond)
	tt.Release(to)
	tt.Advance(time.Second)
	tt.Frame()
}

func TestImagePreviewDraggedAway(t *testing.T) {
	for name, prefs := range map[string]ui.Preferences{"moving": {}, "still": {ReduceMotion: true}} {
		t.Run(name, func(t *testing.T) {
			ctr, tt := opened(t, 600, 400, prefs)
			at := ui.Point{X: 560, Y: 380}
			drag(tt, at, ui.Point{X: 560, Y: 400})
			if !ctr.ImagePreview.Open {
				t.Fatal("a short drag took the picture away")
			}
			ctr.ImagePreview.look.zoom.Set(2)
			tt.Frame()
			drag(tt, at, ui.Point{X: 560, Y: 560})
			if !ctr.ImagePreview.Open {
				t.Fatal("a drag over a zoomed picture took it away")
			}
			ctr.ImagePreview.look.zoom.Set(1)
			tt.Frame()
			drag(tt, at, ui.Point{X: 560, Y: 560})
			if ctr.ImagePreview.Open {
				t.Fatal("a long drag left the picture")
			}
		})
	}
}

func TestImagePreviewZoomsWhereThePointerIs(t *testing.T) {
	ctr, tt := opened(t, 1000, 600, ui.Preferences{})
	look := func() *pictureLook { return ctr.ImagePreview.look }
	twice := func(p ui.Point) {
		tt.Advance(time.Second)
		tt.ClickCount(p, 1)
		tt.ClickCount(p, 2)
		tt.Frame()
		tt.Frame()
	}
	twice(ui.Point{X: 200, Y: 380})
	if look().zoom.Peek() != 2 {
		t.Fatalf("a double click zoomed to %v", look().zoom.Peek())
	}
	x := look().scroll.X()
	twice(ui.Point{X: 200, Y: 380})
	if look().zoom.Peek() != 1 {
		t.Fatalf("another double click left it at %v", look().zoom.Peek())
	}
	twice(ui.Point{X: 900, Y: 380})
	if further := look().scroll.X(); x >= further || further == 0 {
		t.Fatalf("double clicks at the left and right scrolled to %v and %v", x, further)
	}
	twice(ui.Point{X: 900, Y: 380})
	tt.Pinch(ui.Point{X: 560, Y: 380}, 1.5)
	tt.Frame()
	if z := look().zoom.Peek(); z < 1.49 || z > 1.51 {
		t.Fatalf("a pinch zoomed to %v", z)
	}
	if err := tt.Click("Zoom In"); err != nil {
		t.Fatal(err)
	}
	if z := look().zoom.Peek(); z < 1.87 || z > 1.88 {
		t.Fatalf("the button zoomed to %v", z)
	}
}

// editing is the editor with a plain picture of 400 by 300, and where its parts
// stand.
func editing(t *testing.T, opts ui.TesterOptions, vp *kit.ViewportProfile) (*Controller, *ui.Tester, func() editorRoom) {
	t.Helper()
	h := newFakeHost()
	h.viewport = vp
	ctr := New(h)
	st := &ctr.Editor
	st.Open, st.label, st.baseRGBA, st.Crop, st.Tool = true, "one.png", makeTestRGBA(400, 300), imageeditor.FullNormRect(), imageeditor.ToolBrush
	st.rebuildWorkingImage()
	w, hh := float32(1120), float32(760)
	look := func() {}
	if vp != nil {
		w, hh = vp.WindowW, vp.WindowH
		look = func() { kit.SetWorkspacePresentation(true, false, false) }
	}
	var c *ui.Context
	tt := ui.NewTesterWith(func() {
		c = ui.Current()
		kit.InLook(look, func() { ctr.RenderEditorOverlayForWindow(kit.Colors(true), false) })
	}, w, hh, opts)
	tt.Frame()
	return ctr, tt, func() (r editorRoom) {
		c.Do(func() { r = ctr.editorRoom() })
		return r
	}
}

// pictureAt is where the plain picture shows in the window.
func pictureAt(tt *ui.Tester) image.Rectangle {
	img := tt.Image()
	var box image.Rectangle
	for y := range img.Bounds().Dy() {
		for x := range img.Bounds().Dx() {
			if r, g, b, _ := img.At(x, y).RGBA(); r>>8 == 48 && g>>8 == 52 && b>>8 == 64 {
				box = box.Union(image.Rect(x, y, x+1, y+1))
			}
		}
	}
	return box
}

func TestEditorDrawsMovesAndTypes(t *testing.T) {
	ctr, tt, room := editing(t, ui.TesterOptions{}, nil)
	st := &ctr.Editor
	r := room()
	box := pictureAt(tt)
	stage := func(x, y float32) ui.Point {
		return ui.Point{X: float32(box.Min.X) + x*r.shownW, Y: float32(box.Min.Y) + y*r.shownH}
	}
	if r.shownW != 400 || r.shownH != 300 {
		t.Fatalf("the picture shows %v by %v", r.shownW, r.shownH)
	}
	before := tt.Image()
	from := stage(0.2, 0.5)
	tt.PressButton(from, 0, 0)
	for x := float32(0.2); x < 0.8; x += 0.1 {
		tt.MoveTo(stage(x, 0.5))
	}
	if at := stage(0.4, 0.5); before.At(int(at.X), int(at.Y)) == tt.Image().At(int(at.X), int(at.Y)) {
		t.Fatal("a line does not show while it is drawn")
	}
	tt.Release(stage(0.8, 0.5))
	if len(st.Annotations) != 1 || len(st.Annotations[0].Points) < 6 || st.dragging {
		t.Fatalf("the brush left %+v", st.Annotations)
	}

	if err := tt.Click("Text"); err != nil {
		t.Fatal(err)
	}
	tt.ClickAt(stage(0.5, 0.2))
	tt.Type("Hello")
	tt.Key(0, ui.KeyEnter)
	if len(st.Annotations) != 2 || st.Annotations[1].Text != "Hello" || st.TextEdit.EditingText {
		t.Fatalf("typing left %+v", st.Annotations)
	}
	was := st.Annotations[1].Start
	at := stage(was[0], was[1])
	drag(tt, at, ui.Point{X: at.X, Y: at.Y + 60})
	if now := st.Annotations[1].Start; now[1] < was[1]+0.15 || kit.AbsF(now[0]-was[0]) > 0.001 {
		t.Fatalf("the text went from %v to %v", was, now)
	}

	tt.Advance(time.Second)
	tt.ClickAt(stage(0.5, 0.8))
	tt.Type("Gone")
	tt.Key(0, ui.KeyEscape)
	if len(st.Annotations) != 2 || st.TextEdit.EditingText || !st.Open {
		t.Fatalf("Escape while typing: open %v, %+v", st.Open, st.Annotations)
	}
	tt.Key(ui.Cmd, ui.KeyZ)
	tt.Key(ui.Cmd, ui.KeyZ)
	if len(st.Annotations) != 1 {
		t.Fatalf("undoing the move and the text left %+v", st.Annotations)
	}
	tt.Key(0, ui.KeyEscape)
	if st.Open {
		t.Fatal("Escape left the editor open")
	}
}

func TestEditorCropsByTheHandles(t *testing.T) {
	ctr, tt, room := editing(t, ui.TesterOptions{}, nil)
	st := &ctr.Editor
	if err := tt.Click("Crop"); err != nil {
		t.Fatal(err)
	}
	r, box := room(), pictureAt(tt)
	corner := ui.Point{X: float32(box.Max.X), Y: float32(box.Max.Y)}
	drag(tt, corner, ui.Point{X: corner.X - r.shownW/2, Y: corner.Y - r.shownH/2})
	if px := st.Crop.PixelBounds(400, 300); px.Dx() < 198 || px.Dx() > 202 || px.Dy() < 148 || px.Dy() > 152 {
		t.Fatalf("dragging a corner to the middle left %v", px)
	}
	if !tt.HasText("200") {
		t.Fatalf("the size as cropped is not shown: %v", tt.Texts())
	}
	if err := tt.Click("Reset Crop"); err != nil {
		t.Fatal(err)
	}
	if !st.Crop.IsFull() {
		t.Fatal("the crop was not taken back")
	}
}

func TestEditorOnAPhone(t *testing.T) {
	vp := &kit.ViewportProfile{WindowW: 390, WindowH: 844, UsableW: 390, UsableH: 844, SafeTop: 47, SafeBottom: 34, WidthClass: kit.ViewportWidthCompact, PhoneLayout: true, SinglePane: true}
	ctr, tt, room := editing(t, ui.TesterOptions{Preferences: fingers}, vp)
	st := &ctr.Editor
	if err := tt.Click("Text"); err != nil {
		t.Fatal(err)
	}
	tt.ClickAt(ui.Point{X: 195, Y: 380})
	if !st.TextEdit.EditingText || !room().docked {
		t.Fatal("a tap did not start a text in the bar over the keyboard")
	}
	tt.Type("Hi")
	if err := tt.Click("Confirm Text"); err != nil {
		t.Fatal(err)
	}
	if len(st.Annotations) != 1 || st.Annotations[0].Text != "Hi" {
		t.Fatalf("typing left %+v", st.Annotations)
	}
}

func fingerDrag(tt *ui.Tester, from, to ui.Point) {
	tt.Advance(time.Second)
	tt.FingerDown(from)
	for i := 1; i <= 10; i++ {
		tt.Advance(16 * time.Millisecond)
		part := float32(i) / 10
		tt.FingerMove(ui.Point{X: from.X + (to.X-from.X)*part, Y: from.Y + (to.Y-from.Y)*part})
	}
	tt.FingerUp(to)
	tt.Advance(time.Second)
	tt.Frame()
}

// A finger's swipe down takes a picture away in a gallery too, whose pictures
// follow a swipe aside.
func TestGalleryPictureSwipedDown(t *testing.T) {
	ctr := New(newFakeHost())
	picture := ImagePreviewOpenOpts{Label: "one.png", Src: ui.NewBitmap(makeTestRGBA(600, 600)), Width: 600, Height: 600}
	first := picture
	first.Gallery = &ImageGallery{Count: 2, Open: func(int) (ImagePreviewOpenOpts, PictureState) { return picture, PictureReady }}
	ctr.OpenImagePreview(first)
	t.Cleanup(ctr.CloseImagePreview)
	tt := ui.NewTesterWith(func() { ctr.RenderImagePreviewOverlayForWindow(kit.Palette{}, false) }, 1120, 760, ui.TesterOptions{Preferences: fingers})
	tt.Frame()
	tt.ClickCount(ui.Point{X: 560, Y: 380}, 2)
	tt.Frame()
	if z := ctr.ImagePreview.Zoom(); z != 2 {
		t.Fatalf("a double tap zoomed to %v", z)
	}
	ctr.ImagePreview.look.zoom.Set(1)
	tt.Frame()
	fingerDrag(tt, ui.Point{X: 560, Y: 380}, ui.Point{X: 560, Y: 600})
	if ctr.ImagePreview.Open {
		t.Fatal("a swipe down left the picture")
	}
}

// watching is the video viewer with a moving picture for a video.
func watching(t *testing.T, prefs ui.Preferences) (*Controller, *ui.Tester) {
	t.Helper()
	ctr := New(newFakeHost())
	player := newImagePreviewGIFPlayer(movingPicture(t, 320, 180))
	if player == nil {
		t.Fatal("no player")
	}
	ctr.OpenVideoPreview(VideoPreviewOpenOpts{Title: "clip.mp4", Path: "/tmp/clip.mp4", Size: 4096, Borrowed: player, BorrowedReturn: func(bool, bool) {}})
	t.Cleanup(ctr.CloseVideoPreview)
	tt := ui.NewTesterWith(func() { ctr.RenderVideoPreviewOverlay(kit.Colors(true)) }, 1120, 760, ui.TesterOptions{Preferences: prefs})
	tt.Frame()
	return ctr, tt
}

func TestVideoPreviewByMouseKeysAndFinger(t *testing.T) {
	ctr, tt := watching(t, ui.Preferences{ReduceMotion: true})
	st := &ctr.VideoPreview
	middle := ui.Point{X: 560, Y: 380}
	if !st.Player.Playing() {
		t.Fatal("the video does not play")
	}
	tt.ClickAt(middle)
	if st.Player.Playing() {
		t.Fatal("a click did not stop it")
	}
	tt.Advance(time.Second)
	tt.ClickCount(middle, 1)
	tt.ClickCount(middle, 2)
	tt.Frame()
	if !st.Fullscreen {
		t.Fatal("a double click did not fill the window")
	}
	if err := tt.Click("Exit full screen"); err != nil || st.Fullscreen {
		t.Fatalf("the button: %v, full %v", err, st.Fullscreen)
	}
	if err := tt.Click("Mute"); err != nil || !st.Player.Muted() {
		t.Fatalf("muting: %v", err)
	}
	if err := tt.Click("Unmute"); err != nil || st.Player.Muted() {
		t.Fatalf("unmuting: %v", err)
	}
	tt.Key(0, ui.KeyEscape)
	if st.Open {
		t.Fatal("Escape left the video")
	}

	ctr, tt = watching(t, fingers)
	fingerDrag(tt, ui.Point{X: 200, Y: 380}, ui.Point{X: 800, Y: 380})
	if ctr.VideoPreview.Open {
		t.Fatal("a swipe back over the video left it")
	}
}
