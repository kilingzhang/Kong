package main

import (
	chat "kong/internal/ui/chat"
	"kong/internal/agentproto"
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	sidebarui "kong/internal/ui/chat/sidebar"
	"kong/internal/ui/kit"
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
	a.chatCtrl().ApplyAgentIndex(snap)
	tt.Frame()

	for _, sess := range []agentproto.Session{env.s2, env.s3} {
		row, ok := findSidebarButton(tt, sess.Title)
		if !ok {
			t.Fatalf("missing session row %q", sess.Title)
		}
		if sess.ID == env.s3.ID {
			branch, ok := tt.Find("main")
			if !ok {
				t.Fatalf("session row %q is missing its branch text", sess.Title)
			}
			projText, projOK := tt.Find(env.proj2.Name)
			if !projOK {
				t.Fatalf("session row %q is missing its project text", sess.Title)
			}
			if branch.X <= projText.X+projText.W || math.Abs(float64((branch.Y+branch.H/2)-(projText.Y+projText.H/2))) > 1.0 {
				t.Fatalf("session row %q should show branch inline after project without extra row: row=%+v proj=%+v branch=%+v", sess.Title, row, projText, branch)
			}
			saveSnapshot(t, tt, "sidebar-session-branch-text-only")
		}
		tt.Move(row.X+row.W/2, row.Y+row.H/2)
		tt.Frame()
		tt.Advance(sidebarui.HoverCardDelay + 40*time.Millisecond)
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
		if card.Bounds.W < sidebarui.HoverCardMinWidth || card.Bounds.W > sidebarui.HoverCardMaxWidth {
			t.Fatalf("preview for %q should fit its content within the width bounds, got %.1f", sess.Title, card.Bounds.W)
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
		defaultModel := a.msg().AgentModelDefault()
		engineLabel := a.settingsCtrl().EngineDisplayLabel(a.msg(), agentproto.EngineCodex)
		if _, ok := findInPopup(tt, ui.RoleText, defaultModel+" · "+engineLabel); ok {
			t.Fatalf("preview for %q should show the engine mark without repeating its name", sess.Title)
		}
		if _, ok := findInPopup(tt, ui.RoleText, defaultModel); !ok {
			t.Fatalf("preview for %q is missing its model label", sess.Title)
		}

		tt.Move(kit.Metrics(false).SidebarWidth/2, 600)
		tt.Frame()
		if _, ok := tt.AccessByRole(ui.RolePopup, sess.Title); ok {
			t.Fatalf("preview for %q stayed open after the pointer left", sess.Title)
		}
	}

	sv := a.chatCtrl().State.EnsureSessionView(env.s2.ID)
	sv.Items = append(sv.Items, &chat.AgentRenderItem{ID: "first-message", Kind: "user", Text: "FIRST MESSAGE SHOULD NOT BE INLINE"})
	row, ok := findSidebarButton(tt, env.s2.Title)
	if !ok {
		t.Fatalf("missing session row %q", env.s2.Title)
	}
	tt.Move(row.X+row.W/2, row.Y+row.H/2)
	tt.Frame()
	tt.Advance(sidebarui.HoverCardDelay + 40*time.Millisecond)
	tt.Frame()
	if tt.HasText("FIRST MESSAGE SHOULD NOT BE INLINE") {
		t.Fatal("the session row rendered a first-message preview instead of using the hover card")
	}
	if _, ok := findInPopup(tt, ui.RoleText, "FIRST MESSAGE SHOULD NOT BE INLINE"); ok {
		t.Fatal("the hover card should show thread metadata, not the first message")
	}
}

func TestSidebarHoverCardWidthAdaptsToContent(t *testing.T) {
	env := setupSidebarTestWorkspace(t, "en")
	a, tt := env.a, env.tt

	applySession := func(title, model string) {
		snap := env.svc.Index()
		for i := range snap.Sessions {
			if snap.Sessions[i].ID != env.s1.ID {
				continue
			}
			snap.Sessions[i].Title = title
			snap.Sessions[i].UserSelection.Model = model
		}
		a.chatCtrl().ApplyAgentIndex(snap)
		tt.Frame()
	}
	hoverWidth := func(title, snapshot string) float32 {
		row, ok := findSidebarButton(tt, title)
		if !ok {
			t.Fatalf("missing session row %q", title)
		}
		tt.Move(row.X+row.W/2, row.Y+row.H/2)
		tt.Frame()
		tt.Advance(sidebarui.HoverCardDelay + 40*time.Millisecond)
		tt.Frame()
		card, ok := tt.AccessByRole(ui.RolePopup, title)
		if !ok || card.Offscreen {
			t.Fatalf("hovering %q should open its preview card, got %+v", title, card)
		}
		saveSnapshot(t, tt, snapshot)
		tt.Move(kit.Metrics(false).SidebarWidth/2, 600)
		tt.Frame()
		return card.Bounds.W
	}

	applySession("Hi", "m")
	shortWidth := hoverWidth("Hi", "sidebar-hover-card-width-short")

	const longTitle = "A session title long enough to widen the hover card"
	const longModel = "provider/models/very-long-model-name-for-width-test"
	applySession(longTitle, longModel)
	longWidth := hoverWidth(longTitle, "sidebar-hover-card-width-long")

	if shortWidth < sidebarui.HoverCardMinWidth {
		t.Fatalf("short content should keep the card at least %.1fpt wide, got %.1f", sidebarui.HoverCardMinWidth, shortWidth)
	}
	if longWidth <= shortWidth {
		t.Fatalf("longer content should widen the card: short=%.1f long=%.1f", shortWidth, longWidth)
	}
	if longWidth > sidebarui.HoverCardMaxWidth {
		t.Fatalf("long content should stop at %.1fpt, got %.1f", sidebarui.HoverCardMaxWidth, longWidth)
	}
}

func TestSidebarHoverCardCoversRunningSessions(t *testing.T) {
	env := setupSidebarTestWorkspace(t, "en")
	a, tt := env.a, env.tt
	a.chatCtrl().State.SidebarShelves.WorkingExpanded = true
	a.chatCtrl().SetAgentSessionStatus(env.s2.ID, "running", "")
	tt.Frame()

	row, ok := findSidebarButton(tt, env.s2.Title)
	if !ok {
		t.Fatalf("missing running session row %q", env.s2.Title)
	}
	tt.Move(row.X+row.W/2, row.Y+row.H/2)
	tt.Frame()
	tt.Advance(sidebarui.HoverCardDelay + 40*time.Millisecond)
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
	a.chatCtrl().BindActivePaneToSession(env.s3.ID)
	tt.Frame()

	row, ok := findSidebarButton(tt, env.s1.Title)
	if !ok {
		t.Fatalf("missing session row %q", env.s1.Title)
	}
	tt.Move(row.X+row.W/2, row.Y+row.H/2)
	tt.Frame()
	tt.Advance(sidebarui.HoverCardDelay + 40*time.Millisecond)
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
	sess, ok := a.chatCtrl().AgentFindSession(env.s1.ID)
	if !ok || sess.SettledAt == nil {
		t.Fatalf("clicking Settle should settle the session, got %+v", sess)
	}
}
