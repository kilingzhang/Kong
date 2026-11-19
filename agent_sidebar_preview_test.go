package main

import (
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
)

func TestSidebarHoverCardAppearsForAnySession(t *testing.T) {
	env := setupSidebarTestWorkspace(t, "en")
	a, tt := env.a, env.tt

	snap := env.svc.Index()
	for i := range snap.Sessions {
		if snap.Sessions[i].ID == env.s3.ID {
			snap.Sessions[i].Branch = "main"
		}
	}
	a.applyAgentIndex(snap)
	tt.Frame()

	for _, sess := range []agentsvc.Session{env.s2, env.s3} {
		row, ok := findSidebarButton(tt, sess.Title)
		if !ok {
			t.Fatalf("missing session row %q", sess.Title)
		}
		tt.Move(row.X+row.W/2, row.Y+row.H/2)
		tt.Frame()
		tt.Advance(agentSidebarHoverCardDelay + 40*time.Millisecond)
		tt.Frame()

		card, ok := tt.AccessByRole(ui.RolePopup, sess.Title)
		if !ok || card.Offscreen || card.Bounds.W <= 0 || card.Bounds.H <= 0 {
			t.Fatalf("hovering %q should open a preview card, got %+v", sess.Title, card)
		}
		if math.Abs(float64(card.Bounds.X-(row.X+row.W+4))) > 1 {
			t.Fatalf("preview for %q should sit 4pt right of the row: row=%+v card=%+v", sess.Title, row, card.Bounds)
		}
		if math.Abs(float64(card.Bounds.Y-row.Y)) > 1 {
			t.Fatalf("preview for %q should align to the row top: row=%+v card=%+v", sess.Title, row, card.Bounds)
		}
		if card.Bounds.W != 300 {
			t.Fatalf("preview for %q should be 300pt wide, got %.1f", sess.Title, card.Bounds.W)
		}
		if _, ok := findInPopup(tt, ui.RoleText, sess.Title); !ok {
			t.Fatalf("preview for %q is missing its title", sess.Title)
		}
		project := env.proj1.Name
		if sess.ProjectID == env.proj2.ID {
			project = env.proj2.Name
		}
		if _, ok := findInPopup(tt, ui.RoleText, project); !ok {
			t.Fatalf("preview for %q is missing project %q", sess.Title, project)
		}
		if sess.ID == env.s3.ID {
			if _, ok := findInPopup(tt, ui.RoleText, "main"); !ok {
				t.Fatalf("preview for %q is missing its branch", sess.Title)
			}
		}

		tt.Move(uiMetrics(false).SidebarWidth/2, 600)
		tt.Frame()
		if _, ok := tt.AccessByRole(ui.RolePopup, sess.Title); ok {
			t.Fatalf("preview for %q stayed open after the pointer left", sess.Title)
		}
	}

	sv := a.agent.ensureSessionView(env.s2.ID)
	sv.items = append(sv.items, &agentRenderItem{ID: "first-message", Kind: "user", Text: "FIRST MESSAGE SHOULD NOT BE INLINE"})
	row, ok := findSidebarButton(tt, env.s2.Title)
	if !ok {
		t.Fatalf("missing session row %q", env.s2.Title)
	}
	tt.Move(row.X+row.W/2, row.Y+row.H/2)
	tt.Frame()
	tt.Advance(agentSidebarHoverCardDelay + 40*time.Millisecond)
	tt.Frame()
	if tt.HasText("FIRST MESSAGE SHOULD NOT BE INLINE") {
		t.Fatal("the session row rendered a first-message preview instead of using the hover card")
	}
	if _, ok := findInPopup(tt, ui.RoleText, "FIRST MESSAGE SHOULD NOT BE INLINE"); ok {
		t.Fatal("the hover card should show thread metadata, not the first message")
	}
}

func TestSidebarHoverCardCoversRunningSessions(t *testing.T) {
	env := setupSidebarTestWorkspace(t, "en")
	a, tt := env.a, env.tt
	a.agent.workingExpanded = true
	a.setAgentSessionStatus(env.s2.ID, "running", "")
	tt.Frame()

	row, ok := findSidebarButton(tt, env.s2.Title)
	if !ok {
		t.Fatalf("missing running session row %q", env.s2.Title)
	}
	tt.Move(row.X+row.W/2, row.Y+row.H/2)
	tt.Frame()
	tt.Advance(agentSidebarHoverCardDelay + 40*time.Millisecond)
	tt.Frame()

	card, ok := tt.AccessByRole(ui.RolePopup, env.s2.Title)
	if !ok || card.Offscreen {
		t.Fatalf("hovering a running session should open its preview card, got %+v", card)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentSettleSession()); ok {
		t.Fatal("a running session should not offer Settle before it stops")
	}
}

func TestSidebarHoverActionStaysInsideCardAndSettles(t *testing.T) {
	env := setupSidebarTestWorkspace(t, "en")
	a, tt := env.a, env.tt
	a.bindActivePaneToSession(env.s3.ID)
	tt.Frame()

	row, ok := findSidebarButton(tt, env.s1.Title)
	if !ok {
		t.Fatalf("missing session row %q", env.s1.Title)
	}
	tt.Move(row.X+row.W/2, row.Y+row.H/2)
	tt.Frame()
	tt.Advance(agentSidebarHoverCardDelay + 40*time.Millisecond)
	tt.Frame()
	saveSnapshot(t, tt, "sidebar-hover-action")
	action, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentSettleSession())
	if !ok || action.Offscreen {
		t.Fatalf("missing Settle action on hovered row: %+v", action)
	}
	if action.Bounds.X < row.X || action.Bounds.X+action.Bounds.W > row.X+row.W ||
		action.Bounds.Y < row.Y || action.Bounds.Y+action.Bounds.H > row.Y+30 {
		t.Fatalf("Settle action should stay inside the card's top-right slot: row=%+v action=%+v", row, action.Bounds)
	}
	if action.Bounds.H > 20.5 || action.Bounds.W > row.W*0.6 {
		t.Fatalf("Settle action should hug its icon and label, got %+v", action.Bounds)
	}

	tt.ClickAt(action.Bounds.X+action.Bounds.W/2, action.Bounds.Y+action.Bounds.H/2)
	tt.Frame()
	sess, ok := a.agentFindSession(env.s1.ID)
	if !ok || sess.SettledAt == nil {
		t.Fatalf("clicking Settle should settle the session, got %+v", sess)
	}
}
