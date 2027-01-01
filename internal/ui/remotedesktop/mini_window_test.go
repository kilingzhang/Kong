package remotedesktop

import (
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/remoteview"
)

// fakeRDWindow behaves as a macOS window does: full screen changes finish later,
// and resizing or hiding while full screen is recorded as the bug it is.
type fakeRDWindow struct {
	bounds, screen             mygo.Rectangle
	fullScreen, hidden, onTop  bool
	pending                    *bool
	minW, minH                 int
	aspect                     float64
	enterFS, leaveFS, shown    func()
	resizedOrHiddenFullScreen  bool
	visibleEverywhere, canZoom bool
}

func (w *fakeRDWindow) IsDestroyed() bool                 { return false }
func (w *fakeRDWindow) IsFullScreen() bool                { return w.fullScreen }
func (w *fakeRDWindow) SetFullScreen(v bool)              { w.pending = &v }
func (w *fakeRDWindow) OnEnterFullScreen(f func()) func() { w.enterFS = f; return func() {} }
func (w *fakeRDWindow) OnLeaveFullScreen(f func()) func() { w.leaveFS = f; return func() {} }
func (w *fakeRDWindow) OnShow(f func()) func()            { w.shown = f; return func() {} }
func (w *fakeRDWindow) Bounds() mygo.Rectangle            { return w.bounds }
func (w *fakeRDWindow) SetMinimumSize(width, height int)  { w.minW, w.minH = width, height }
func (w *fakeRDWindow) SetAspectRatio(r float64)          { w.aspect = r }
func (w *fakeRDWindow) IsAlwaysOnTop() bool               { return w.onTop }
func (w *fakeRDWindow) SetAlwaysOnTop(v bool)             { w.onTop = v }
func (w *fakeRDWindow) SetVisibleOnAllWorkspaces(v bool)  { w.visibleEverywhere = v }
func (w *fakeRDWindow) SetMaximizable(v bool)             { w.canZoom = v }

func (w *fakeRDWindow) Hide() {
	w.resizedOrHiddenFullScreen = w.resizedOrHiddenFullScreen || w.fullScreen
	w.hidden = true
}

func (w *fakeRDWindow) SetBounds(r mygo.Rectangle) {
	w.resizedOrHiddenFullScreen = w.resizedOrHiddenFullScreen || w.fullScreen
	w.bounds = r
}

func (w *fakeRDWindow) show() {
	w.hidden = false
	w.shown()
}

// settle finishes the full screen changes asked for.
func (w *fakeRDWindow) settle() {
	for w.pending != nil {
		v := *w.pending
		w.pending, w.fullScreen = nil, v
		if v {
			w.enterFS()
		} else {
			w.leaveFS()
		}
	}
}

var rdTestWork = mygo.Rectangle{X: 0, Y: 25, Width: 1920, Height: 1055}

func newRDTestWindow() (*rdMiniWindow, *fakeRDWindow) {
	m := &rdMiniWindow{workArea: func(mygo.Rectangle) mygo.Rectangle { return rdTestWork }}
	w := &fakeRDWindow{bounds: mygo.Rectangle{X: 300, Y: 120, Width: 1240, Height: 780}, canZoom: true}
	return m, w
}

func TestMiniMonitorLeavesFullScreenBeforeShrinking(t *testing.T) {
	m, w := newRDTestWindow()
	normal := w.bounds
	w.fullScreen = true

	m.enter(w, 1920, 1080)
	if w.bounds != normal {
		t.Fatalf("resized before leaving full screen: %+v", w.bounds)
	}
	w.settle()
	want := mygo.Rectangle{X: 1920 - 400 - 16, Y: 25 + 16, Width: 400, Height: 225}
	if w.fullScreen || w.bounds != want || !w.onTop || !w.visibleEverywhere || w.canZoom {
		t.Fatalf("mini from full screen: %+v", w)
	}

	m.exit()
	w.settle()
	if !w.fullScreen || w.bounds != normal || w.onTop || w.visibleEverywhere || !w.canZoom || w.aspect != 0 || w.minW != WindowMinWidth {
		t.Fatalf("expected the full screen window back: %+v", w)
	}
	if w.resizedOrHiddenFullScreen {
		t.Fatal("a full screen window was resized")
	}
}

func TestMiniMonitorRestoresBoundsAndRemembersItsPlace(t *testing.T) {
	m, w := newRDTestWindow()
	normal := w.bounds
	m.enter(w, 1920, 1080)
	moved := mygo.Rectangle{X: 40, Y: 700, Width: 320, Height: 180}
	w.bounds = moved

	m.exit()
	if w.bounds != normal {
		t.Fatalf("restore = %+v, want %+v", w.bounds, normal)
	}
	m.enter(w, 1920, 1080)
	if w.bounds != moved {
		t.Fatalf("reopened at %+v, want where the user left it %+v", w.bounds, moved)
	}
	// A stream scaled down keeps the shape; a rotated screen reshapes the window.
	m.fit(1440, 810)
	if w.bounds != moved {
		t.Fatalf("a scaled stream moved the mini monitor: %+v", w.bounds)
	}
	m.fit(1080, 1920)
	if w.bounds.Width != moved.Width || w.bounds.Height <= moved.Height {
		t.Fatalf("a portrait screen should reshape the mini monitor: %+v", w.bounds)
	}
	m.beforeClose()
	if w.bounds != normal || !w.hidden {
		t.Fatalf("closing must keep the normal bounds, not the mini ones: %+v", w)
	}
}

func TestParkingAFullScreenWindowLeavesFullScreenFirst(t *testing.T) {
	m, w := newRDTestWindow()
	w.fullScreen = true

	m.hide(w)
	if w.hidden {
		t.Fatal("hidden while full screen")
	}
	w.settle()
	if !w.hidden || w.fullScreen {
		t.Fatalf("expected a hidden normal window: %+v", w)
	}
	w.show()
	w.settle()
	if !w.fullScreen || w.resizedOrHiddenFullScreen {
		t.Fatalf("expected full screen again when shown: %+v", w)
	}
}

func TestMiniAndAspectFramesStayOnScreen(t *testing.T) {
	inside := func(r mygo.Rectangle) bool {
		return r.X >= rdTestWork.X && r.Y >= rdTestWork.Y &&
			r.X+r.Width <= rdTestWork.X+rdTestWork.Width && r.Y+r.Height <= rdTestWork.Y+rdTestWork.Height
	}
	// A portrait screen is capped by height; an old spot off screen comes back.
	tall := rdMiniFrame(1080, 1920, rdTestWork, mygo.Rectangle{})
	if tall.Height != rdMiniMaxHeight || tall.Width != rdMiniMinWidth || !inside(tall) {
		t.Fatalf("portrait mini frame: %+v", tall)
	}
	if off := rdMiniFrame(1920, 1080, rdTestWork, mygo.Rectangle{X: 5000, Y: 5000, Width: 400, Height: 225}); !inside(off) {
		t.Fatalf("mini frame off screen: %+v", off)
	}

	cur := mygo.Rectangle{X: 600, Y: 200, Width: 1240, Height: 780}
	next, ok := AspectWindowFrame(cur, rdTestWork, 1920, 1080)
	if !ok || next.Width != 1240 || next.Height != 698+rdToolbarHeight || !inside(next) {
		t.Fatalf("aspect frame: %+v ok=%v", next, ok)
	}
	if next, ok = AspectWindowFrame(cur, rdTestWork, 1080, 1920); !ok || next.Width < WindowMinWidth || !inside(next) {
		t.Fatalf("portrait aspect frame: %+v ok=%v", next, ok)
	}
	if _, ok = AspectWindowFrame(cur, rdTestWork, 5120, 1080); ok {
		t.Fatal("an extremely wide screen should not reshape the window")
	}
}

func TestMiniMonitorControlsHideUntilThePointerComes(t *testing.T) {
	r, h := newTestController(t)
	st := r.remoteDesktopState()
	st.open, st.gen, st.label = true, 1, "Mac mini"
	st.phase, st.sessionID = remoteDesktopStreaming, "rhs_mini"
	st.decoder.frameW, st.decoder.frameH = 1920, 1080
	st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}
	r.enterRDMiniMonitor(st)

	tt := ui.NewTesterWith(func() { r.WindowView() }, 400, 225, ui.TesterOptions{Now: time.Now()})
	tt.Frame()
	exit := h.Tx().RemoteDesktopMiniMonitorExit()
	if !tt.HasText(exit) || h.windowControlsHidden {
		t.Fatalf("controls should greet a new mini monitor; texts=%v", tt.Texts())
	}
	tt.Advance(rdMiniControlsIntro + time.Second)
	if tt.HasText(exit) || !h.windowControlsHidden {
		t.Fatalf("controls should hide when idle; hidden=%v texts=%v", h.windowControlsHidden, tt.Texts())
	}

	// The native video view reports the pointer, which mygo cannot see over it.
	r.handleRemoteDesktopStateAction(st, st.gen, remoteview.InputAction{Kind: "hover", Active: true})
	tt.Frame()
	tt.Advance(time.Second)
	if !tt.HasText(exit) || h.windowControlsHidden {
		t.Fatalf("controls should return under the pointer; texts=%v", tt.Texts())
	}

	r.handleRemoteDesktopStateAction(st, st.gen, remoteview.InputAction{Kind: "mini_restore"})
	if st.appLib.miniMonitor.active || h.windowControlsHidden {
		t.Fatalf("double click should restore the full window: active=%v hidden=%v", st.appLib.miniMonitor.active, h.windowControlsHidden)
	}
}

// The video is a native view: whatever the app paints over it takes the pointer
// there, and the picture must keep the rest to drag and double click.
func TestMiniMonitorControlsSitAboveTheVideo(t *testing.T) {
	r, h := newTestController(t)
	st := r.remoteDesktopState()
	st.open, st.gen, st.label = true, 1, "Mac mini"
	st.phase, st.sessionID, st.codec = remoteDesktopStreaming, "rhs_mini", kongproto.RemoteHostCodecHEVC
	st.decoder.frameW, st.decoder.frameH, st.decoder.hasDecodedFrame = 1920, 1080, true
	st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}
	st.surface = fakeRemoteSurface{h: 12}
	st.svc = &fakeRemoteViewService{surf: st.surface}
	r.enterRDMiniMonitor(st)

	tt := ui.NewTesterWith(func() { r.WindowView() }, 400, 225, ui.TesterOptions{Now: time.Now()})
	tt.EmbedNativeViews()
	video := func(x, y float32) bool { return tt.WebViewAt(ui.Point{X: x, Y: y}) != nil }
	exit := h.Tx().RemoteDesktopMiniMonitorExit()
	button, ok := tt.Find(exit)
	if !ok || video(button.X+button.W/2, button.Y+button.H/2) {
		t.Fatalf("the restore button must take the pointer; found=%v at %+v", ok, button)
	}
	if !video(200, 150) || !video(90, 22) {
		t.Fatal("the picture beside the controls must stay the video's")
	}
	tt.Advance(rdMiniControlsIntro + time.Second)
	if !video(378, 22) {
		t.Fatal("hidden controls must not block the picture")
	}

	// While controlling, only the dot is the app's, and it opens the controls.
	st.leaseID = "lease"
	tt.Frame()
	tt.Advance(time.Second)
	if video(378, 22) || !video(340, 22) {
		t.Fatalf("expected only the corner dot above the video; texts=%v", tt.Texts())
	}
	tt.MoveTo(ui.Point{X: 378, Y: 22})
	tt.Advance(time.Second)
	if !tt.HasText(exit) {
		t.Fatalf("the dot should open the controls; texts=%v", tt.Texts())
	}
	for _, label := range []string{exit, h.Tx().RemoteDesktopDisconnect()} {
		if b, ok := tt.Find(label); !ok || (b.X <= 378 && 378 < b.X+b.W) {
			t.Fatalf("%q must not open under the pointer on the dot: found=%v at %+v", label, ok, b)
		}
	}
}
