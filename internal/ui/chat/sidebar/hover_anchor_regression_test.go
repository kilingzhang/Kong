package sidebar

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
)

func TestSidebarHoverCardFollowsMovingHover(t *testing.T) {
	now := time.Now()
	const firstTitle = "First Hover Row"
	const secondTitle = "Second Hover Row"

	host := &testHost{
		projects: []agentproto.Project{{ID: "proj-1", Name: "Kong"}},
		sessions: []agentproto.Session{
			{ID: "sess-hover-a", ProjectID: "proj-1", Title: firstTitle, Status: "idle", UpdatedAt: now.Add(-1 * time.Minute).UnixMilli()},
			{ID: "sess-hover-b", ProjectID: "proj-1", Title: secondTitle, Status: "idle", UpdatedAt: now.Add(-2 * time.Minute).UnixMilli()},
		},
	}

	shelves := ShelfState{}
	ctrl := New(host, &SearchState{ProjectFilterIDs: map[string]bool{}, MachineFilterIDs: map[string]bool{}}, &shelves, &PaletteState{}, new(string))

	tt := window(besideChat(ctrl), 720, 760)
	tt.Frame()

	first, ok := tt.AccessByRole(ui.RoleButton, firstTitle)
	if !ok {
		t.Fatalf("missing first session row %q; texts=%v", firstTitle, tt.Texts())
	}
	second, ok := tt.AccessByRole(ui.RoleButton, secondTitle)
	if !ok {
		t.Fatalf("missing second session row %q; texts=%v", secondTitle, tt.Texts())
	}
	if first.Bounds.Y >= second.Bounds.Y {
		t.Fatalf("expected %q above %q, got %.1f >= %.1f", firstTitle, secondTitle, first.Bounds.Y, second.Bounds.Y)
	}

	tt.MoveTo(ui.Point{X: first.Bounds.X + first.Bounds.W/2, Y: first.Bounds.Y + first.Bounds.H/2})
	tt.Frame()
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	card, ok := tt.AccessByRole(ui.RolePopup, firstTitle)
	if !ok {
		t.Fatalf("missing hover card for %q; texts=%v", firstTitle, tt.Texts())
	}
	if card.Bounds.W <= 0 || card.Bounds.H <= 0 {
		t.Fatalf("expected visible hover card for %q", firstTitle)
	}

	tt.MoveTo(ui.Point{X: second.Bounds.X + second.Bounds.W/2, Y: second.Bounds.Y + second.Bounds.H/2})
	tt.Frame()
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RolePopup, secondTitle); !ok {
		t.Fatalf("missing hover card for %q after moving between rows; texts=%v", secondTitle, tt.Texts())
	}

	tt.MoveTo(ui.Point{X: first.Bounds.X + first.Bounds.W/2, Y: first.Bounds.Y + first.Bounds.H/2})
	tt.Frame()
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RolePopup, firstTitle); !ok {
		t.Fatalf("missing hover card for %q after moving back; texts=%v", firstTitle, tt.Texts())
	}
}
