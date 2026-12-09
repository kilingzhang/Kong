package sidebar

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

func TestSidebarHoverCardFollowsMovingHover(t *testing.T) {
	now := time.Now()
	const firstTitle = "First Hover Row"
	const secondTitle = "Second Hover Row"

	host := &testHost{
		motion:   int(kit.MotionOff),
		projects: []agentproto.Project{{ID: "proj-1", Name: "Kong"}},
		sessions: []agentproto.Session{
			{ID: "sess-hover-a", ProjectID: "proj-1", Title: firstTitle, Status: "idle", UpdatedAt: now.Add(-1 * time.Minute).UnixMilli()},
			{ID: "sess-hover-b", ProjectID: "proj-1", Title: secondTitle, Status: "idle", UpdatedAt: now.Add(-2 * time.Minute).UnixMilli()},
		},
	}

	shelves := ShelfState{}
	ctrl := New(host, &SearchState{ProjectFilterIDs: map[string]bool{}, MachineFilterIDs: map[string]bool{}}, &shelves, &PaletteState{}, new(string))

	tt := ui.NewTester(func(c *ui.Context) {
		tTheme := &ui.Theme{Dark: false}
		p := kit.Colors(false)
		m := kit.Metrics(false)
		ui.Row(c).Fill().Background(p.Canvas).Children(func() {
			ui.Box(c).Width(288).FillHeight().Background(p.SurfaceSubtle).Children(func() {
				ctrl.RenderBody(c, tTheme, p, m, 10)
			})
			ui.Box(c).Grow(1).FillHeight().Background(p.Canvas)
		})
	}, 720, 760)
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

	tt.Move(first.Bounds.X+first.Bounds.W/2, first.Bounds.Y+first.Bounds.H/2)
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

	tt.Move(second.Bounds.X+second.Bounds.W/2, second.Bounds.Y+second.Bounds.H/2)
	tt.Frame()
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RolePopup, secondTitle); !ok {
		t.Fatalf("missing hover card for %q after moving between rows; texts=%v", secondTitle, tt.Texts())
	}

	tt.Move(first.Bounds.X+first.Bounds.W/2, first.Bounds.Y+first.Bounds.H/2)
	tt.Frame()
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RolePopup, firstTitle); !ok {
		t.Fatalf("missing hover card for %q after moving back; texts=%v", firstTitle, tt.Texts())
	}
}

func TestSidebarHoverAnchorBindsOnlyTheOwningRowOncePerBuild(t *testing.T) {
	shelves := ShelfState{}
	ctrl := New(&testHost{}, &SearchState{ProjectFilterIDs: map[string]bool{}, MachineFilterIDs: map[string]bool{}}, &shelves, &PaletteState{}, new(string))

	var ownerElement, otherElement, resolved ui.Element
	var resolvedValid bool
	tt := ui.NewTester(func(c *ui.Context) {
		previews := sidebarPreviewRequests{}
		otherElement = ui.Column(c.Key("hover-row-other"))
		ownerElement = ui.Column(c.Key("hover-row-owner"))
		ctrl.shelves.HoverCard.SessionID = "owner"
		previews.bindHoverAnchor(ctrl, "other", otherElement)
		previews.bindHoverAnchor(ctrl, "owner", ownerElement)
		previews.bindHoverAnchor(ctrl, "owner", otherElement)
		resolved = c.Resolve(ctrl.shelves.HoverCard.Anchor)
		resolvedValid = resolved.Valid()
	}, 240, 120)
	tt.Frame()

	if !resolvedValid || resolved != ownerElement {
		t.Fatalf("expected hover anchor bound only to the owning row, resolved=%v owner=%v other=%v", resolved, ownerElement, otherElement)
	}
}
