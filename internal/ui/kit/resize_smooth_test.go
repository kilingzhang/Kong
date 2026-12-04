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
				freezeState = *ui.Local(wrap, "surf-resize-freeze", func() webViewResizeFreeze {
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

func TestObserveWindowLiveResizeAndSetPointerDragShield(t *testing.T) {
	wv := &mygo.WebView{}
	var movingDuringFrame bool
	var grabDragActive bool
	var wrapBounds ui.Rect
	var freezeState webViewResizeFreeze

	tt := ui.NewTesterWith(func(c *ui.Context) {
		BeginWorkspaceResizeFrame(c)
		ObserveWindowLiveResize(c)
		if grabDragActive {
			SetPointerDragShield(c, ResizeAxisGrab)
		}
		ui.Row(c).Fill().Children(func() {
			wrap := RenderResizeSmoothWebView(c, "win-wv", wv, ResizeSmoothWebViewOpts{
				Background: ui.RGB(255, 255, 255),
			}).FillHeight()
			wrap.Draw(func(_ *ui.Painter, r ui.Rect) {
				wrapBounds = r
			})
			freezeState = *ui.Local(wrap, "surf-resize-freeze", func() webViewResizeFreeze {
				return webViewResizeFreeze{}
			})
		})
		movingDuringFrame = WorkspaceResizeMoving(c)
		RenderWorkspaceResizeOverlay(c)
	}, 900, 600, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})

	tt.Frame()
	if movingDuringFrame || freezeState.frozen {
		t.Fatalf("expected idle window on initial frame: moving=%v frozen=%v", movingDuringFrame, freezeState.frozen)
	}

	// Single discrete jump with zero dt must reflow immediately without freezing.
	tt.SetSize(720, 600)
	if movingDuringFrame || freezeState.frozen || wrapBounds.W != 720 {
		t.Fatalf("single SetSize jump must not freeze: moving=%v frozen=%v wrapW=%v", movingDuringFrame, freezeState.frozen, wrapBounds.W)
	}

	// Continuous multi-frame resize burst within windowLiveResizeBurstWindow triggers Moving freeze.
	tt.Advance(16 * time.Millisecond)
	tt.SetSize(660, 600)
	if !movingDuringFrame || !freezeState.frozen || freezeState.frozenW != 720 || wrapBounds.W != 660 {
		t.Fatalf("expected live-resize freeze from 720->660: moving=%v frozen=%v frozenW=%v wrapW=%v",
			movingDuringFrame, freezeState.frozen, freezeState.frozenW, wrapBounds.W)
	}
	// Window-edge resize must NOT block WebView hit-testing with a shield box.
	if tt.WebViewAt(300, 300) != wv {
		t.Fatalf("expected window live resize not to mount pointer shield, got WebViewAt=%v", tt.WebViewAt(300, 300))
	}

	// Pausing past ResizePauseSettleDelay settles Moving back to false and leaves 0 idle timers.
	tt.Advance(ResizePauseSettleDelay + 20*time.Millisecond)
	tt.Frame()
	if movingDuringFrame || freezeState.frozen || wrapBounds.W != 660 {
		t.Fatalf("expected live-resize to settle after pause: moving=%v frozen=%v wrapW=%v",
			movingDuringFrame, freezeState.frozen, wrapBounds.W)
	}
	if tt.FramePending() {
		t.Fatal("expected zero idle pending frames after window resize settles")
	}

	// SetPointerDragShield mounts shield without setting Moving=true.
	grabDragActive = true
	tt.Frame()
	tt.Move(300, 300)
	if movingDuringFrame || freezeState.frozen {
		t.Fatalf("SetPointerDragShield must not freeze panes: moving=%v frozen=%v", movingDuringFrame, freezeState.frozen)
	}
	if tt.WebViewAt(300, 300) != nil || tt.Cursor() != ui.CursorGrabbing {
		t.Fatalf("expected active grab shield over WebView with CursorGrabbing, got wv=%v cursor=%v",
			tt.WebViewAt(300, 300), tt.Cursor())
	}
	grabDragActive = false
	tt.Frame()
	if tt.WebViewAt(300, 300) != wv || tt.FramePending() {
		t.Fatalf("expected shield cleared and zero idle frames")
	}
}

func TestBindScrubberDragShieldsWebViewAndTracksVerticalDrift(t *testing.T) {
	wv := &mygo.WebView{}
	var gotFrac float64 = -1
	var seeks int

	tt := ui.NewTesterWith(func(c *ui.Context) {
		BeginWorkspaceResizeFrame(c)
		ui.Column(c).Fill().Children(func() {
			ui.Box(c.Key("top-wv")).Height(200).FillWidth().Children(func() {
				ui.WebView(c.Key("wv"), wv).Fill()
			})
			ui.Row(c.Key("ctrl-bar")).Height(40).FillWidth().Children(func() {
				scrub := ui.ButtonBase(c.Key("scrub")).Width(400).Height(20).Label("Seek")
				_ = BindScrubberDrag(c, scrub, true, func(frac float64) {
					gotFrac = frac
					seeks++
				})
			})
		})
		RenderWorkspaceResizeOverlay(c)
	}, 400, 300, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})

	tt.Frame()
	if tt.WebViewAt(200, 100) != wv {
		t.Fatalf("expected WebView hit before scrubbing, got %v", tt.WebViewAt(200, 100))
	}

	tt.Press(100, 210)
	if tt.WebViewAt(200, 100) != nil {
		t.Fatalf("expected drag shield over WebView while scrubbing")
	}
	if gotFrac < 0.24 || gotFrac > 0.26 {
		t.Fatalf("expected initial press frac ~0.25, got %v", gotFrac)
	}

	// Drift vertically far above into the WebView area (Y=60) and horizontally to X=300:
	// scrubber must still track X=300 (frac=0.75) instead of aborting on !over.
	tt.Move(300, 60)
	if gotFrac < 0.74 || gotFrac > 0.76 {
		t.Fatalf("expected vertical-drift scrub frac ~0.75 at X=300 Y=60, got %v (seeks=%d)", gotFrac, seeks)
	}

	// Past right edge clamps to 1.0.
	tt.Move(500, 60)
	if gotFrac != 1.0 {
		t.Fatalf("expected right-overshoot clamp 1.0, got %v", gotFrac)
	}

	tt.Release(500, 60)
	if tt.WebViewAt(200, 100) != wv || tt.FramePending() {
		t.Fatalf("expected WebView restored and zero idle frames after scrub release")
	}
}
