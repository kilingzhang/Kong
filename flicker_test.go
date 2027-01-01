package main

import (
	"fmt"
	"image"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/testpreview"
	"kong/internal/ui/live"
)

// frameTape keeps every frame a window would have shown. The Tester settles
// before a test can look at it, so a frame that is wrong for one refresh
// passes unseen otherwise.
type frameTape struct {
	tt     *testpreview.Tester
	on     bool
	frames []*image.RGBA
}

// newFrameTape shows view in a window of w by h, recorded frame by frame.
func newFrameTape(t *testing.T, view func(), w, h float32) *frameTape {
	ft := &frameTape{}
	ft.tt = testpreview.NewTester(t, filmed(view, ft.grab), w, h)
	return ft
}

// filmed is view with look called after every frame, those a settled test skips
// too.
func filmed(view, look func()) func() {
	return func() {
		ui.AfterFrame(func() {
			live.Quiet()
			look()
		})
		view()
	}
}

func (ft *frameTape) grab() {
	if !ft.on || ft.tt == nil {
		return
	}
	src := ft.tt.Image()
	if n := len(ft.frames); n > 0 && slices.Equal(ft.frames[n-1].Pix, src.Pix) {
		return
	}
	ft.frames = append(ft.frames, &image.RGBA{Pix: slices.Clone(src.Pix), Stride: src.Stride, Rect: src.Rect})
}

// record returns the frames shown while fn runs and for a second after it.
func (ft *frameTape) record(fn func()) []*image.RGBA {
	ft.frames, ft.on = nil, true
	ft.grab()
	fn()
	ft.tt.Frame()
	ft.tt.Advance(time.Second)
	ft.grab()
	ft.on = false
	return ft.frames
}

// strayPixels counts the pixels of f in area that show neither the first
// frame, nor the last, nor anything between them: what flashes on the way.
func strayPixels(first, f, last *image.RGBA, area image.Rectangle) int {
	n := 0
	area = area.Intersect(f.Rect)
	for y := area.Min.Y; y < area.Max.Y; y++ {
		for x := area.Min.X; x < area.Max.X; x++ {
			i := f.PixOffset(x, y)
			for ch := range 3 {
				a, b, v := int(first.Pix[i+ch]), int(last.Pix[i+ch]), int(f.Pix[i+ch])
				if v < min(a, b)-24 || v > max(a, b)+24 {
					n++
					break
				}
			}
		}
	}
	return n
}

// TestSwitchingChatsDoesNotFlash checks that the highlight gliding to another
// chat in the sidebar passes behind the text of the rows on its way.
func TestSwitchingChatsDoesNotFlash(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = 0
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("Flicker", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for i := range 3 {
		s, snap, err := h.svc.CreateSession(proj.ID, fmt.Sprintf("Thread %d", i), "", "")
		if err != nil {
			t.Fatal(err)
		}
		a.chatCtrl().ApplyAgentIndex(snap)
		ids = append(ids, s.ID)
	}
	ft := newFrameTape(t, a.inWindow(), 1180, 780)
	for i, turns := range []int{12, 5, 9} {
		a.chatCtrl().BindActivePaneToSession(ids[i])
		seedLongScrollSession(t, a, ids[i], h.repoDir, turns)
		ft.tt.Frame()
		ft.tt.Advance(time.Second)
	}
	sidebar := image.Rect(0, 80, 290, 700)
	for _, id := range []string{ids[0], ids[2], ids[1], ids[0]} {
		frames := ft.record(func() { a.chatCtrl().BindActivePaneToSession(id) })
		if len(frames) < 4 {
			t.Fatalf("the highlight did not glide: %d frames", len(frames))
		}
		first, last := frames[0], frames[len(frames)-1]
		for i, f := range frames[1 : len(frames)-1] {
			if n := strayPixels(first, f, last, sidebar); n > 60 {
				t.Errorf("to %s: frame %d of %d flashes %d pixels of the sidebar", id, i+1, len(frames), n)
			}
		}
	}
}
