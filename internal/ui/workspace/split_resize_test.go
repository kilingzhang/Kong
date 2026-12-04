package workspace

import (
	"math"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	"kong/locales"
)

type splitShieldTestHost struct {
	Host
	vp kit.ViewportProfile
}

func (h *splitShieldTestHost) Viewport() kit.ViewportProfile        { return h.vp }
func (h *splitShieldTestHost) Tx(*ui.Context) locales.Messages      { return locales.In("en") }
func (h *splitShieldTestHost) InterfacePrefs() prefs.InterfacePreferences {
	return prefs.DefaultInterfacePreferences()
}
func (h *splitShieldTestHost) Material() int          { return 1 }
func (h *splitShieldTestHost) IsDesktopPlatform() bool { return true }
func (h *splitShieldTestHost) UseTouchUI(*ui.Context) bool { return false }
func (h *splitShieldTestHost) AgentSurfaces(t *ui.Theme, p kit.Palette) kit.AgentSurfaceSpec {
	return kit.AgentSurfaces(1, t, p)
}
func (h *splitShieldTestHost) SplitDividerColor(bool, kit.Palette) ui.Color {
	return ui.RGB(210, 210, 210)
}

func TestRenderWorkspaceSplitShieldsWebViewAcrossPointerLeave(t *testing.T) {
	host := &splitShieldTestHost{vp: kit.ViewportProfile{WindowW: 1000, WindowH: 600}}
	ctrl := New(host)
	wv := &mygo.WebView{}
	node := &kit.SplitNode{ID: "split-root", Direction: "horizontal", Percent: 50}
	spec := leafPaneRenderSpec{
		t:      ui.LightTheme(),
		p:      kit.Colors(false),
		availW: 1000,
	}

	tt := ui.NewTesterWith(func(c *ui.Context) {
		kit.BeginWorkspaceResizeFrame(c)
		spec.t = c.Theme()
		ctrl.renderWorkspaceSplit(c, spec, node, func(float32) {
			ui.Box(c.Key("left-pane")).Fill().Label("Left Pane")
		}, func(float32) {
			kit.RenderResizeSmoothWebView(c, "right-wv", wv, kit.ResizeSmoothWebViewOpts{
				Background: spec.p.Canvas,
			})
		}, 50)
		phase := kit.FinishWorkspaceResizeFrame(c)
		if !phase.Active && ctrl.SplitResize.Active {
			ctrl.SplitResize = WorkspaceResizeState{}
		}
		if phase.Active {
			ui.Box(c.Key("workspace-resize-shield")).Absolute().Fill().ZIndex(9999).Cursor(phase.Axis.Cursor())
		}
	}, 1000, 600, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})

	tt.Frame()
	if got := tt.WebViewAt(750, 300); got != wv {
		t.Fatalf("expected WebView hit before drag, got %v", got)
	}

	leftRect, ok := tt.Find("Left Pane")
	if !ok {
		t.Fatal("missing Left Pane")
	}
	divX := leftRect.X + leftRect.W
	tt.Press(divX, 300)

	// Immediately after press, the full-window shield must cover the WebView so AppKit
	// never routes drag motion into WKWebView or fires spurious mouseExited.
	if got := tt.WebViewAt(750, 300); got != nil {
		t.Fatalf("expected resize shield to cover WebView while divider pressed, got %v", got)
	}

	// Drag rapidly far onto the WebView (+200 DIPs), then overshoot (> 85%) and recover 1:1.
	tt.Move(divX+200, 300)
	if !ctrl.SplitResize.Active || !ctrl.SplitResize.Moving {
		t.Fatalf("expected active+moving resize state during drag, got %+v", ctrl.SplitResize)
	}
	leftDuring, _ := tt.Find("Left Pane")
	if math.Abs(float64((leftDuring.X+leftDuring.W)-(divX+200))) > 2 {
		t.Fatalf("divider detached from cursor over WebView: want ~%v got %v", divX+200, leftDuring.X+leftDuring.W)
	}

	tt.Move(980, 300)
	if node.Percent != 85 {
		t.Fatalf("expected overshoot clamp at 85, got %v", node.Percent)
	}
	tt.Move(930, 300)
	if node.Percent != 85 {
		t.Fatalf("expected overshoot margin preserved until returning inside 85%%, got %v", node.Percent)
	}
	tt.Move(600, 300)
	if math.Abs(float64(node.Percent-60)) > 1 {
		t.Fatalf("expected 1:1 recovery to ~60%% at x=600, got %v", node.Percent)
	}

	tt.Release(600, 300)
	if ctrl.SplitResize.Active || ctrl.SplitResize.Moving {
		t.Fatalf("expected resize state cleared after release, got %+v", ctrl.SplitResize)
	}
	if got := tt.WebViewAt(750, 300); got != wv {
		t.Fatalf("expected WebView hit-testing restored after release, got %v", got)
	}
	if tt.FramePending() {
		t.Fatal("expected zero idle pending frames after release")
	}
}

func TestFloatingLayerDragSinglePassAndShieldsWebView(t *testing.T) {
	host := &splitShieldTestHost{vp: kit.ViewportProfile{WindowW: 1000, WindowH: 600}}
	ctrl := New(host)
	wl := kit.NewWorkspaceLayout()
	win := wl.ActiveWindow()
	fl := &kit.WindowLayer{
		ID:     "float-1",
		Kind:   "floating",
		Bounds: [4]float32{0.05, 0.05, 0.30, 0.30},
		Layout: &kit.SplitNode{ID: "float-root", BlockID: "missing-float-blk"},
	}
	win.Layers = append(win.Layers, fl)

	wv := &mygo.WebView{}
	var floatRect ui.Rect
	tt := ui.NewTesterWith(func(c *ui.Context) {
		kit.BeginWorkspaceResizeFrame(c)
		c.Theme()
		canvas := ui.Box(c.Key("canvas")).Bind(&win.CanvasHandle).Fill()
		canvas.Draw(func(_ *ui.Painter, _ ui.Rect) {
			floatRect = fl.FloatHandle.Bounds(c)
		})
		canvas.Children(func() {
			ui.Box(c.Key("bg-pane")).Fill().Children(func() {
				kit.RenderResizeSmoothWebView(c, "float-bg-wv", wv, kit.ResizeSmoothWebViewOpts{
					Background: kit.Colors(c.Theme().Dark).Canvas,
				}).Fill()
			})
			ctrl.renderFloatingLayer(c, FloatingLayerRenderArgs{
				Theme:  c.Theme(),
				Pal:    kit.Colors(c.Theme().Dark),
				Met:    kit.Metrics(false),
				Layout: wl,
				Win:    win,
				Layer:  fl,
				Z:      20,
			})
		})
		kit.RenderWorkspaceResizeOverlay(c)
	}, 1000, 600, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})

	tt.Frame()
	if tt.WebViewAt(800, 450) != wv {
		t.Fatalf("expected WebView hit before floating layer drag, got %v", tt.WebViewAt(800, 450))
	}

	// Grab the floating layer title bar (at x=150, y=45) and drag onto the WebView at (450, 245).
	startBounds := fl.Bounds
	startBoxX := floatRect.X
	tt.Press(150, 45)
	if tt.WebViewAt(800, 450) != nil || tt.Cursor() != ui.CursorGrabbing {
		t.Fatalf("expected active grab shield over WebView with CursorGrabbing, got wv=%v cursor=%v",
			tt.WebViewAt(800, 450), tt.Cursor())
	}

	tt.Move(450, 245)
	wantX := startBounds[0] + 300.0/1000.0
	wantY := startBounds[1] + 200.0/600.0
	if math.Abs(float64(fl.Bounds[0]-wantX)) > 0.005 || math.Abs(float64(fl.Bounds[1]-wantY)) > 0.005 {
		t.Fatalf("expected 1:1 floating bounds (%v,%v), got (%v,%v)", wantX, wantY, fl.Bounds[0], fl.Bounds[1])
	}
	if math.Abs(float64(floatRect.X-(startBoxX+300))) > 2 {
		t.Fatalf("expected single-pass rendered float box X ~%v, got %v", startBoxX+300, floatRect.X)
	}
	// Moving a floating layer must NOT set WorkspaceResizeMoving (no pane-width freeze).
	tt.Release(450, 245)
	if tt.WebViewAt(800, 450) != wv || tt.FramePending() {
		t.Fatalf("expected WebView hit restored and zero pending frames after release")
	}
}

func TestWorkspaceSplitTouchGripWidensHitTarget(t *testing.T) {
	newTuned := func(t *testing.T, pointer ui.PointerAccuracy) (*ui.Tester, *Controller, *kit.SplitNode, float32) {
		t.Helper()
		host := &splitShieldTestHost{vp: kit.ViewportProfile{WindowW: 1000, WindowH: 600}}
		ctrl := New(host)
		node := &kit.SplitNode{ID: "split-root", Direction: "horizontal", Percent: 50}
		spec := leafPaneRenderSpec{t: ui.LightTheme(), p: kit.Colors(false), availW: 1000}
		tt := ui.NewTesterWith(func(c *ui.Context) {
			kit.BeginWorkspaceResizeFrame(c)
			spec.t = c.Theme()
			ctrl.renderWorkspaceSplit(c, spec, node, func(float32) {
				ui.Box(c.Key("left-pane")).Fill().Label("Left Pane")
			}, func(float32) {
				ui.Box(c.Key("right-pane")).Fill().Label("Right Pane")
			}, 50)
			phase := kit.FinishWorkspaceResizeFrame(c)
			if !phase.Active && ctrl.SplitResize.Active {
				ctrl.SplitResize = WorkspaceResizeState{}
			}
		}, 1000, 600, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true, Pointer: pointer}})
		tt.Frame()
		left, ok := tt.Find("Left Pane")
		if !ok {
			t.Fatal("missing Left Pane")
		}
		return tt, ctrl, node, left.X + left.W
	}

	t.Run("touch", func(t *testing.T) {
		tt, ctrl, node, divX := newTuned(t, ui.PointerCoarse)
		// A finger 8 DIPs off the 1 DIP line still grabs the widened handle.
		tt.Press(divX-8, 300)
		if !ctrl.SplitResize.Active {
			t.Fatalf("expected the touch grip to grab 8 DIPs from the divider, state %+v", ctrl.SplitResize)
		}
		tt.Move(divX+92, 300)
		if math.Abs(float64(node.Percent-60)) > 1 {
			t.Fatalf("expected a 1:1 drag to 60%%, got %v", node.Percent)
		}
		tt.Release(divX+92, 300)
		if ctrl.SplitResize.Active {
			t.Fatalf("expected resize state cleared after release, got %+v", ctrl.SplitResize)
		}
	})

	t.Run("mouse", func(t *testing.T) {
		tt, ctrl, _, divX := newTuned(t, ui.PointerFine)
		tt.Press(divX-8, 300)
		if ctrl.SplitResize.Active {
			t.Fatalf("expected the narrow mouse grip to ignore a press 8 DIPs off the line, state %+v", ctrl.SplitResize)
		}
	})
}
