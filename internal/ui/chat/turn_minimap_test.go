package chat

import (
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
)

type minimapTestHost struct {
	*fakeChatHost
	touchUI bool
}

func (h *minimapTestHost) UseTouchUI(*ui.Context) bool { return h.touchUI }
func (h *minimapTestHost) AgentScrollGlideAnim() ui.Animation {
	return ui.Animation{Duration: 150 * time.Millisecond}
}

func TestResolveTurnMinimapLayoutAcrossSizes(t *testing.T) {
	cases := []struct {
		name        string
		viewW       float32
		viewH       float32
		colMaxW     float32
		lane        kit.ChatCanvasLane
		wantOK      bool
		wantCenterX float32
		wantCompact bool
		wantMaxDots int
	}{
		{
			name:        "ultrawide monitor caps rail at 148pt from column",
			viewW:       2200,
			viewH:       900,
			colMaxW:     840,
			lane:        kit.ChatCanvasLane{Left: 680, Width: 840, InsetStart: 34, InsetEnd: 34},
			wantOK:      true,
			wantCenterX: 532,
			wantCompact: false,
			wantMaxDots: 20,
		},
		{
			name:        "wide collapsed sidebar sits 148pt left of column",
			viewW:       1481,
			viewH:       900,
			colMaxW:     1040,
			lane:        kit.ChatCanvasLane{Left: 220.5, Width: 1040, InsetStart: 34, InsetEnd: 34},
			wantOK:      true,
			wantCenterX: 72.5,
			wantCompact: false,
			wantMaxDots: 20,
		},
		{
			name:        "regular desktop with sidebar mirrors outer edge at 20pt",
			viewW:       1438,
			viewH:       900,
			colMaxW:     1200,
			lane:        kit.ChatCanvasLane{Left: 119, Width: 1200, InsetStart: 34, InsetEnd: 34},
			wantOK:      true,
			wantCenterX: 20,
			wantCompact: false,
			wantMaxDots: 20,
		},
		{
			name:        "medium margin keeps stable 20pt outer anchor",
			viewW:       992,
			viewH:       800,
			colMaxW:     840,
			lane:        kit.ChatCanvasLane{Left: 76, Width: 840, InsetStart: 34, InsetEnd: 34},
			wantOK:      true,
			wantCenterX: 20,
			wantCompact: false,
			wantMaxDots: 20,
		},
		{
			name:        "small desktop window uses compact mode centered inside free gutter",
			viewW:       700,
			viewH:       800,
			colMaxW:     1040,
			lane:        kit.ChatCanvasLane{Left: 34, Width: 632, InsetStart: 34, InsetEnd: 34},
			wantOK:      true,
			wantCenterX: 12,
			wantCompact: true,
			wantMaxDots: 20,
		},
		{
			name:        "compact 600px desktop window stays clear of column gutter",
			viewW:       600,
			viewH:       760,
			colMaxW:     840,
			lane:        kit.ChatCanvasLane{Left: 30, Width: 540, InsetStart: 30, InsetEnd: 30},
			wantOK:      true,
			wantCenterX: 10,
			wantCompact: true,
			wantMaxDots: 20,
		},
		{
			name:        "split pane at 480px uses compact low-noise rail",
			viewW:       480,
			viewH:       720,
			colMaxW:     840,
			lane:        kit.ChatCanvasLane{Left: 24, Width: 432, InsetStart: 24, InsetEnd: 24},
			wantOK:      true,
			wantCenterX: 10,
			wantCompact: true,
			wantMaxDots: 20,
		},
		{
			name:        "full width mode shows compact rail inside 34pt padding",
			viewW:       1280,
			viewH:       800,
			colMaxW:     4096,
			lane:        kit.ChatCanvasLane{Left: 34, Width: 1212, InsetStart: 34, InsetEnd: 34},
			wantOK:      true,
			wantCenterX: 12,
			wantCompact: true,
			wantMaxDots: 20,
		},
		{
			name:        "off-center lane anchors relative to shifted lane left",
			viewW:       1350,
			viewH:       800,
			colMaxW:     840,
			lane:        kit.ChatCanvasLane{Left: 186, Width: 840, InsetStart: 34, InsetEnd: 324},
			wantOK:      true,
			wantCenterX: 38,
			wantCompact: false,
			wantMaxDots: 20,
		},
		{
			name:        "short horizontal split dynamically lowers maxDots",
			viewW:       1100,
			viewH:       260,
			colMaxW:     840,
			lane:        kit.ChatCanvasLane{Left: 130, Width: 840, InsetStart: 34, InsetEnd: 34},
			wantOK:      true,
			wantCenterX: 20,
			wantCompact: false,
			wantMaxDots: 10,
		},
		{
			name:        "very short viewport below 140pt hides rail",
			viewW:       1100,
			viewH:       120,
			colMaxW:     840,
			lane:        kit.ChatCanvasLane{Left: 130, Width: 840, InsetStart: 34, InsetEnd: 34},
			wantOK:      false,
		},
		{
			name:        "narrow auxiliary pane under 20pt left margin hides rail",
			viewW:       360,
			viewH:       700,
			colMaxW:     840,
			lane:        kit.ChatCanvasLane{Left: 18, Width: 324, InsetStart: 18, InsetEnd: 18},
			wantOK:      false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := resolveTurnMinimapLayout(tc.viewW, tc.viewH, tc.colMaxW, tc.lane)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v (layout=%+v)", ok, tc.wantOK, got)
			}
			if !ok {
				return
			}
			if math.Abs(float64(got.dotCenterX-tc.wantCenterX)) > 0.05 {
				t.Fatalf("dotCenterX = %.2f, want %.2f (layout=%+v)", got.dotCenterX, tc.wantCenterX, got)
			}
			if got.compact != tc.wantCompact {
				t.Fatalf("compact = %v, want %v", got.compact, tc.wantCompact)
			}
			if got.maxDots != tc.wantMaxDots {
				t.Fatalf("maxDots = %d, want %d", got.maxDots, tc.wantMaxDots)
			}
			if got.railLeft < 2 {
				t.Fatalf("railLeft = %.2f must stay clear of left edge", got.railLeft)
			}
		})
	}
}

func TestResolveTurnMinimapLayoutMonotonicContinuity(t *testing.T) {
	var prevCenter float32
	for colLeft := 20; colLeft <= 600; colLeft++ {
		cl := float32(colLeft)
		lane := kit.ChatCanvasLane{Left: cl, Width: 840, InsetStart: 34, InsetEnd: 34}
		got, ok := resolveTurnMinimapLayout(840+2*cl, 800, 840, lane)
		if !ok {
			t.Fatalf("colLeft=%d: expected visible layout", colLeft)
		}
		if colLeft > 20 {
			delta := got.dotCenterX - prevCenter
			if delta < -0.01 || delta > 1.05 {
				t.Fatalf("colLeft=%d: non-smooth jump prev=%.2f cur=%.2f delta=%.2f", colLeft, prevCenter, got.dotCenterX, delta)
			}
		}
		if colLeft >= 24 && got.dotCenterX > cl-14+0.01 {
			t.Fatalf("colLeft=%d: dotCenterX=%.2f intruded into 14pt content gutter (limit=%.2f)", colLeft, got.dotCenterX, cl-14)
		}
		prevCenter = got.dotCenterX
	}
}

func TestSampleTurnMinimapIndices(t *testing.T) {
	var buf [20]int
	got := sampleTurnMinimapIndices(40, 10, buf[:0])
	if len(got) != 10 {
		t.Fatalf("len = %d, want 10 (%v)", len(got), got)
	}
	if got[0] != 0 || got[len(got)-1] != 39 {
		t.Fatalf("endpoints = (%d, %d), want (0, 39)", got[0], got[len(got)-1])
	}
	for i := 1; i < len(got); i++ {
		if got[i] <= got[i-1] {
			t.Fatalf("non-increasing indices: %v", got)
		}
	}
}

func TestTurnMinimapDotVisualCompactQuietAndHoverWake(t *testing.T) {
	p := kit.Colors(false)
	cSize, cCol := turnMinimapDotVisual(true, false, true, false, p)
	sSize, sCol := turnMinimapDotVisual(false, false, true, false, p)
	hSize, hCol := turnMinimapDotVisual(true, true, true, false, p)
	if !(cSize < sSize && cCol.A < sCol.A) {
		t.Fatalf("expected compact resting dot quieter than standard: compact=(%.1f,a=%d) standard=(%.1f,a=%d)", cSize, cCol.A, sSize, sCol.A)
	}
	if !(hSize > sSize && hCol.A > sCol.A) {
		t.Fatalf("expected rail hover to brighten and enlarge active dot: hover=(%.1f,a=%d) standard=(%.1f,a=%d)", hSize, hCol.A, sSize, sCol.A)
	}
}

func TestRenderAgentTurnMinimapContinuousHitTargetsHoverAndScrollGuard(t *testing.T) {
	fake := newFakeChatHost()
	ctrl, _ := newTestChatController(fake)
	host := &minimapTestHost{fakeChatHost: fake}
	ctrl.Host = host
	pv := ctrl.State.EnsurePaneView("b-mini")
	pv.MdLayout.ChatViewportBounds = ui.Rect{W: 1480, H: 800}
	pv.turnMinimapY = []float32{0, 420, 960}
	pv.turnMinimapLabels = []string{"First turn", "Second turn", "Third turn"}
	pv.Scroll.MaxY = 0
	pv.Scroll.Y = 0

	view := func(c *ui.Context) {
		p := kit.Colors(false)
		tx := host.Tx(c)
		ui.Box(c).Fill().Children(func() {
			ctrl.renderAgentTurnMinimap(c, agentTurnMinimapArgs{
				P:       p,
				Tones:   host.AgentChatTones(c.Theme(), p),
				Tx:      tx,
				BlockID: "b-mini",
				Pv:      pv,
				ColMaxW: 1040,
				lane:    kit.ChatCanvasLane{Left: 220, Width: 1040, InsetStart: 34, InsetEnd: 34},
			})
		})
	}

	tt := ui.NewTesterWith(view, 1480, 800, ui.TesterOptions{
		Preferences: ui.Preferences{ReduceMotion: true},
	})
	tt.Frame()

	// Non-scrollable short conversation must not render inert minimap dots.
	for _, info := range tt.AccessAll() {
		if info.Name == "First turn" {
			t.Fatalf("expected minimap hidden when conversation does not scroll (MaxY=0), got %+v", info)
		}
	}

	// Once scrollable, render continuous zero-gap dot targets at dotCenterX = 220 - 148 = 72.
	pv.Scroll.MaxY = 1200
	pv.Scroll.Y = 900
	tt.Frame()

	var dots []ui.AccessInfo
	for _, info := range tt.AccessAll() {
		if info.Name == "First turn" || info.Name == "Second turn" || info.Name == "Third turn" {
			dots = append(dots, info)
		}
	}
	if len(dots) != 3 {
		t.Fatalf("expected 3 minimap dots, got %d; access=%v", len(dots), tt.AccessAll())
	}
	for i, d := range dots {
		centerX := d.Bounds.X + d.Bounds.W/2
		if math.Abs(float64(centerX-72)) > 0.5 || d.Bounds.H != turnMinimapSlotH {
			t.Fatalf("dot %q bounds = %+v, want centerX=72 H=%.0f", d.Name, d.Bounds, turnMinimapSlotH)
		}
		if i > 0 {
			prevBottom := dots[i-1].Bounds.Y + dots[i-1].Bounds.H
			if math.Abs(float64(d.Bounds.Y-prevBottom)) > 0.5 {
				t.Fatalf("expected zero dead-zone vertical gap between dot %d (bottom=%.1f) and dot %d (top=%.1f)", i-1, prevBottom, i, d.Bounds.Y)
			}
		}
	}

	// Hovering over the rail and clicking the second turn jumps scroll to 420 - 18 = 402.
	targetX := dots[1].Bounds.X + dots[1].Bounds.W/2
	targetY := dots[1].Bounds.Y + dots[1].Bounds.H/2
	tt.Move(targetX, targetY)
	tt.Frame()
	tt.ClickAt(targetX, targetY)
	tt.Frame()
	if pv.Scroll.Y != 402 {
		t.Fatalf("expected click on Second turn to scroll to 402 (420-18), got %.1f", pv.Scroll.Y)
	}

	// Short viewport (260pt) with 40 turns must cap rendered dots to 10.
	pv.MdLayout.ChatViewportBounds = ui.Rect{W: 1100, H: 260}
	pv.turnMinimapY = make([]float32, 40)
	pv.turnMinimapLabels = make([]string, 40)
	for i := range pv.turnMinimapY {
		pv.turnMinimapY[i] = float32(i) * 180
		pv.turnMinimapLabels[i] = fmt.Sprintf("Turn %d", i+1)
	}
	tt.SetSize(1100, 260)
	tt.Frame()
	shortDots := 0
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton {
			shortDots++
		}
	}
	if shortDots != 10 {
		t.Fatalf("expected 10 sampled dots at viewH=260, got %d", shortDots)
	}
}
