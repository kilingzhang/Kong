package workspace

import (
	"math"
	"testing"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
)

type splitShieldTestHost struct {
	Host
	vp kit.ViewportProfile
}

func (h *splitShieldTestHost) Viewport() kit.ViewportProfile     { return h.vp }
func (h *splitShieldTestHost) Tx(*ui.Context) locales.Messages { return locales.In("en") }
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
