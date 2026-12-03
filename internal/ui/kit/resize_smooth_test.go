package kit

import (
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func TestWorkspaceResizePhaseLifecycleAndShieldWebView(t *testing.T) {
	wv := &mygo.WebView{}
	var active bool
	var moving bool
	var lastMove time.Time
	var parentW float32 = 500
	var freezeState webViewResizeFreeze
	var wrapBounds ui.Rect

	tt := ui.NewTesterWith(func(c *ui.Context) {
		BeginWorkspaceResizeFrame(c)
		if active {
			if moving && c.Now().Sub(lastMove) >= ResizePauseSettleDelay {
				moving = false
			}
			SetWorkspaceResizePhase(c, ResizeAxisHorizontal, moving, lastMove)
		}
		ui.Row(c).Fill().Children(func() {
			ui.Box(c).Grow(1).FillHeight()
			pane := ui.Box(c.Key("wv-host")).Width(parentW).FillHeight().Shrink(0).Clip()
			pane.Children(func() {
				wrap := RenderResizeSmoothWebView(c, "wv-smooth", wv, ResizeSmoothWebViewOpts{
					Radius:     8,
					Background: ui.RGB(255, 255, 255),
				})
				wrap.Draw(func(_ *ui.Painter, r ui.Rect) {
					wrapBounds = r
				})
				freezeState = *ui.Local(wrap, "wv-resize-freeze", func() webViewResizeFreeze {
					return webViewResizeFreeze{}
				})
			})
		})
		phase := FinishWorkspaceResizeFrame(c)
		if phase.Active {
			ui.Box(c.Key("workspace-resize-shield")).Absolute().Fill().ZIndex(9999).Cursor(phase.Axis.Cursor())
			if phase.Moving {
				if rem := ResizePauseSettleDelay - c.Now().Sub(phase.LastMoveAt); rem > 0 {
					c.After(rem)
				} else {
					c.Invalidate()
				}
			}
		}
	}, 900, 600, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})

	tt.Frame()
	if tt.WebViewAt(650, 300) != wv {
		t.Fatalf("expected WebView hit at rest, got %v", tt.WebViewAt(650, 300))
	}
	if freezeState.frozen {
		t.Fatal("expected WebView unfrozen at rest")
	}
	if tt.FramePending() {
		t.Fatal("expected zero pending frames at rest")
	}

	// Start active moving drag and shrink parent container from 500 to 320.
	active = true
	moving = true
	lastMove = tt.Now()
	parentW = 320
	tt.Frame()
	if tt.WebViewAt(750, 300) != nil {
		t.Fatal("expected active resize shield to block WebView hit-testing during drag")
	}
	if !freezeState.frozen || freezeState.frozenW != 500 || wrapBounds.W != 320 {
		t.Fatalf("expected frozen WebView width=500 while wrapper shrank to 320, got frozen=%v frozenW=%v wrapW=%v",
			freezeState.frozen, freezeState.frozenW, wrapBounds.W)
	}

	// Advance past ResizePauseSettleDelay while still held: moving must settle.
	tt.Advance(ResizePauseSettleDelay + 20*time.Millisecond)
	tt.Frame()
	moving = false
	if freezeState.frozen {
		t.Fatal("expected WebView freeze to settle after ResizePauseSettleDelay pause")
	}

	// End drag: shield clears, WebView resumes hit-testing at 320 width, 0 idle frames.
	active = false
	tt.Frame()
	if tt.WebViewAt(750, 300) != wv {
		t.Fatalf("expected WebView hit-testing restored after drag end, got %v", tt.WebViewAt(750, 300))
	}
	if tt.FramePending() {
		t.Fatal("expected zero pending frames after drag release")
	}
}
