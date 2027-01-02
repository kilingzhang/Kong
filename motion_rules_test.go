package main

import (
	"fmt"
	"image"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

// motionStage plays a window at 60 frames a second and looks at what the
// screen shows on the way, as the eye does. It holds the app to the rules in
// DESIGN.md, section 6: what comes and goes does so where one can follow it.
type motionStage struct {
	t     *testing.T
	a     *app
	tt    *ui.Tester
	touch bool
}

func newMotionDesk(t *testing.T, mode kit.MotionMode) *motionStage {
	t.Helper()
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language, a.prefs.Interface.Scheme = "en", 1
	a.motion, a.prefs.Interface.Motion = int(mode), int(mode)
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("Kong", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	s := &motionStage{t: t, a: a}
	var ids []string
	for i := range 3 {
		sess, snap, err := h.svc.CreateSession(proj.ID, fmt.Sprintf("Thread %d", i), "", "")
		if err != nil {
			t.Fatal(err)
		}
		a.chatCtrl().ApplyAgentIndex(snap)
		ids = append(ids, sess.ID)
	}
	s.tt = newClockTester(t, a.inWindow(), 1280, 800)
	s.tt.SetWindowActive(true)
	for _, id := range ids {
		a.chatCtrl().BindActivePaneToSession(id)
		seedLongScrollSession(t, a, id, h.repoDir, 4)
		s.rest()
	}
	return s
}

func newMotionPhone(t *testing.T, mode kit.MotionMode) *motionStage {
	t.Helper()
	a, _, _, _ := newMobileHomeTestApp(t)
	a.prefs.Interface.Language = "en"
	a.motion, a.prefs.Interface.Motion = int(mode), int(mode)
	// The helper's own view sets the phone up twice a frame, which hides what
	// the page behind a sheet does.
	tt := ui.NewTesterWith(func() { a.view() }, 390, 844, ui.TesterOptions{Now: time.Now()})
	t.Cleanup(tt.Close)
	tt.SetInsets(59, 0, 34, 0)
	tt.SetPreferences(ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true})
	s := &motionStage{t: t, a: a, tt: tt, touch: true}
	s.rest()
	return s
}

// newMotionPhoneChat is a phone with one chat in its list.
func newMotionPhoneChat(t *testing.T, mode kit.MotionMode) *motionStage {
	t.Helper()
	a, finger, _ := newChatFinger(t)
	a.prefs.Interface.Language = "en"
	a.motion, a.prefs.Interface.Motion = int(mode), int(mode)
	s := &motionStage{t: t, a: a, tt: finger.tt, touch: true}
	s.rest()
	s.press("Back")
	s.rest()
	s.press("All")
	s.rest()
	return s
}

func (s *motionStage) rest() {
	s.tt.Frame()
	s.tt.Advance(700 * time.Millisecond)
	s.tt.Frame()
}

func (s *motionStage) press(name string) {
	s.t.Helper()
	for _, info := range s.tt.AccessAll() {
		if info.Name != name || info.Offscreen || info.Bounds.W <= 0 {
			continue
		}
		x, y := info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2
		if s.touch {
			s.tt.FingerDown(ui.Point{X: x, Y: y})
			s.tt.FingerUp(ui.Point{X: x, Y: y})
			return
		}
		s.tt.MoveTo(ui.Point{X: x, Y: y})
		s.tt.Press(ui.Point{X: x, Y: y}, 0)
		s.tt.Release(ui.Point{X: x, Y: y})
		return
	}
	s.t.Fatalf("no %q on the screen: %v", name, s.tt.Texts())
}

// changed is the share of the picture that differs between two frames.
func changed(a, b *image.RGBA) float64 {
	n, all := 0, 0
	for y := 0; y < a.Rect.Dy(); y += 4 {
		for x := 0; x < a.Rect.Dx(); x += 4 {
			i := y*a.Stride + x*4
			all++
			for c := range 3 {
				if d := int(a.Pix[i+c]) - int(b.Pix[i+c]); d > 6 || d < -6 {
					n++
					break
				}
			}
		}
	}
	return float64(n) / float64(all)
}

// plays does something and returns how much of the picture each of the next
// frames changed, and how much changed in all.
func (s *motionStage) plays(do func()) (steps []float64, total float64) {
	picture := func() *image.RGBA {
		im := s.tt.Image()
		return &image.RGBA{Pix: slices.Clone(im.Pix), Stride: im.Stride, Rect: im.Rect}
	}
	first := picture()
	do()
	last := first
	for range 32 {
		now := picture()
		steps = append(steps, changed(last, now))
		last = now
		s.tt.Frame()
	}
	s.rest()
	return steps, changed(first, last)
}

// moment is one thing a person does and what it takes to do it.
type moment struct {
	name string
	do   func(s *motionStage)
}

func presses(name string) func(*motionStage) {
	return func(s *motionStage) { s.press(name) }
}

func runs(shortcut string) func(*motionStage) {
	return func(s *motionStage) { s.a.shortcuts().Execute(shortcut); s.tt.Frame() }
}

func escapes(s *motionStage) { s.tt.Key(0, ui.KeyEscape) }

var deskMoments = []moment{
	{"the side panel opens", presses("Toggle right panel")},
	{"the side panel closes", presses("Toggle right panel")},
	{"the terminal opens", presses("Toggle terminal")},
	{"the terminal closes", presses("Toggle terminal")},
	{"a pane opens beside", runs("pane.split.right")},
	{"the panes are shared out anew", func(s *motionStage) {
		s.a.layout.ActiveWindow().Layers[0].Layout.Percent = 70
		s.tt.Frame()
	}},
	{"a pane fills the window", runs("pane.zoom")},
	{"its neighbour comes back", runs("pane.zoom")},
	{"a third pane opens", runs("pane.split.down")},
	{"a pane among three fills the window", runs("pane.zoom")},
	{"both neighbours come back", runs("pane.zoom")},
	{"a third pane closes", runs("pane.close")},
	{"a pane closes", runs("pane.close")},
	{"the sidebar folds", runs("client.sidebar.toggle")},
	{"the sidebar unfolds", runs("client.sidebar.toggle")},
	{"a menu opens", presses("Filter Sessions")},
	{"a menu closes", escapes},
	{"a dialog opens", presses("Send Feedback")},
	{"a dialog closes", escapes},
}

var phoneMoments = []moment{
	{"a sheet comes up", presses("Filter Sessions")},
	{"a sheet goes down", func(s *motionStage) { s.tt.FingerDown(ui.Point{X: 195, Y: 90}); s.tt.FingerUp(ui.Point{X: 195, Y: 90}) }},
	{"the settings come in", presses("Open Settings")},
	{"a page of the settings comes in", presses("General")},
	{"a page of the settings goes back", presses("Back")},
	{"the settings go", presses("Done")},
}

var phoneChatMoments = []moment{
	{"a chat comes in", presses("Adaptive Layout Thread")},
	{"the workspace comes in", presses("Workspace")},
	{"the workspace goes back", presses("Back")},
	{"the chat goes back", presses("Back")},
}

// TestWhatComesAndGoesCanBeFollowed holds every way in and out to the same
// rule: it is on its way for several frames, no single frame does it all, and
// it is over within half a second.
func TestWhatComesAndGoesCanBeFollowed(t *testing.T) {
	play := func(t *testing.T, s *motionStage, moments []moment) {
		for _, m := range moments {
			steps, total := s.plays(func() { m.do(s) })
			if total < 0.01 {
				t.Errorf("%s: nothing happened", m.name)
				continue
			}
			moving, all, most := 0, 0.0, 0.0
			for _, step := range steps {
				all += step
				most = max(most, step)
				if step > 0.0005 {
					moving++
				}
			}
			// The last of a fade is too faint for changed to count.
			if moving < 3 || most > 0.62*all {
				t.Errorf("%s in %d frames, %.0f%% of it in one of them: %.3f", m.name, moving, 100*most/all, steps)
			}
			if late := steps[30]; late > 0.01 {
				t.Errorf("%s: still on its way after half a second: %.3f", m.name, steps)
			}
		}
	}
	t.Run("mac", func(t *testing.T) { play(t, newMotionDesk(t, kit.MotionSnappy), deskMoments) })
	t.Run("phone", func(t *testing.T) { play(t, newMotionPhone(t, kit.MotionSnappy), phoneMoments) })
	t.Run("phone chat", func(t *testing.T) { play(t, newMotionPhoneChat(t, kit.MotionSnappy), phoneChatMoments) })
}

// TestWithoutMotionEverythingIsThereAtOnce plays the same with the animations
// turned off.
func TestWithoutMotionEverythingIsThereAtOnce(t *testing.T) {
	play := func(t *testing.T, s *motionStage, moments []moment) {
		for _, m := range moments {
			steps, _ := s.plays(func() { m.do(s) })
			for i, step := range steps[1:] {
				if step > 0.01 {
					t.Errorf("%s: frame %d still changes %.1f%% of the window", m.name, i+2, 100*step)
					break
				}
			}
		}
	}
	t.Run("mac", func(t *testing.T) { play(t, newMotionDesk(t, kit.MotionOff), deskMoments) })
	t.Run("phone", func(t *testing.T) { play(t, newMotionPhone(t, kit.MotionOff), phoneMoments) })
	t.Run("phone chat", func(t *testing.T) { play(t, newMotionPhoneChat(t, kit.MotionOff), phoneChatMoments) })
}

// TestAPressedRowShowsNoCard: the card about a chat is for looking. Once its
// row was pressed the chat itself is on the screen, and the card stays away
// until the pointer comes back.
func TestAPressedRowShowsNoCard(t *testing.T) {
	s := newMotionDesk(t, kit.MotionSnappy)
	row, ok := s.tt.Find("Thread 1")
	if !ok {
		t.Fatalf("no row: %v", s.tt.Texts())
	}
	x, y := row.X+row.W/2, row.Y+row.H/2
	later := func(do func()) float64 {
		do()
		s.tt.Frame()
		before := slices.Clone(s.tt.Image().Pix)
		was := &image.RGBA{Pix: before, Stride: s.tt.Image().Stride, Rect: s.tt.Image().Rect}
		s.tt.Advance(2 * time.Second)
		s.tt.Frame()
		return changed(was, s.tt.Image())
	}
	s.tt.MoveTo(ui.Point{X: x, Y: y})
	s.tt.Press(ui.Point{X: x, Y: y}, 0)
	s.tt.Release(ui.Point{X: x, Y: y})
	s.rest()
	if card := later(func() {}); card > 0.005 {
		t.Errorf("a card covers %.1f%% of the window after the press", 100*card)
	}
	s.tt.MoveTo(ui.Point{X: 800, Y: 300})
	s.rest()
	if card := later(func() { s.tt.MoveTo(ui.Point{X: x, Y: y}) }); card < 0.005 {
		t.Error("the pointer back on the row shows no card")
	}
}
