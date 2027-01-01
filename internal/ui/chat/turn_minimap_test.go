package chat

import (
	"math"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
)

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
			name:    "very short viewport below 140pt hides rail",
			viewW:   1100,
			viewH:   120,
			colMaxW: 840,
			lane:    kit.ChatCanvasLane{Left: 130, Width: 840, InsetStart: 34, InsetEnd: 34},
			wantOK:  false,
		},
		{
			name:    "narrow auxiliary pane under 20pt left margin hides rail",
			viewW:   360,
			viewH:   700,
			colMaxW: 840,
			lane:    kit.ChatCanvasLane{Left: 18, Width: 324, InsetStart: 18, InsetEnd: 18},
			wantOK:  false,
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

func TestTurnRailLeadsToTheTurns(t *testing.T) {
	a := newChatWindow(t, 1480, 800, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}}, askedIn("t01", "Question 1"), answeredIn("t01", "Short."), askedIn("t02", "Question 2"))
	dots := func() (found []ui.AccessInfo) {
		for _, info := range a.AccessAll() {
			if info.Role == ui.RoleButton && info.Bounds.H == turnMinimapSlotH && strings.HasPrefix(info.Name, "Question ") {
				found = append(found, info)
			}
		}
		return found
	}
	if got := dots(); len(got) != 0 {
		t.Fatalf("a chat that does not scroll has dots: %+v", got)
	}

	a = newChatWindow(t, 1480, 800, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}}, longChat(9)...)
	found := dots()
	if len(found) != 9 {
		t.Fatalf("%d dots for 9 turns; access=%v", len(found), a.AccessAll())
	}
	// The column is 760 wide in the middle of 1480, and the dots 148 left of it.
	for i, d := range found {
		if center := d.Bounds.X + d.Bounds.W/2; math.Abs(float64(center-212)) > .5 {
			t.Fatalf("dot %q stands at %.1f, want 212", d.Name, center)
		}
		if i > 0 {
			if gap := d.Bounds.Y - found[i-1].Bounds.Y - found[i-1].Bounds.H; math.Abs(float64(gap)) > .5 {
				t.Fatalf("there is a gap of %.1f between two dots", gap)
			}
		}
	}
	at := ui.Point{X: 212, Y: found[3].Bounds.Y + found[3].Bounds.H/2}
	a.MoveTo(at)
	a.Frame()
	a.ClickAt(at)
	a.settles()
	if y := a.top("Question 4"); y < 0 || y > 60 {
		t.Fatalf("the dot of the fourth turn left it at %.1f", y)
	}

	// A low window has room for fewer dots, which then stand for several turns.
	a = newChatWindow(t, 1100, 260, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}}, longChat(40)...)
	if got := dots(); len(got) != 10 {
		t.Fatalf("%d dots in a low window, want 10", len(got))
	}
}
