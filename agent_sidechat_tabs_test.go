package main

import (
	chat "kong/internal/ui/chat"
	"kong/internal/agentproto"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/testpreview"
)

func TestThreadDetailsSideChatListSwitchesAndReopensWithDrafts(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)
	project, _, err := h.svc.AddProject("Side tabs", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	parent, _, err := h.svc.CreateSession(project.ID, "Main", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	first, _, err := h.svc.CreateSideChat(agentproto.CreateSideChatOptions{ParentSessionID: parent.ID, Title: "First tab"})
	if err != nil {
		t.Fatal(err)
	}
	second, snap, err := h.svc.CreateSideChat(agentproto.CreateSideChatOptions{ParentSessionID: parent.ID, Title: "Second tab"})
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	wl := a.wsCtrl().EnsureLayout()
	parentBlock := wl.Blocks[wl.ActiveWindow().FocusedBlockID]
	parentBlock.SessionID = parent.ID
	a.chatCtrl().State.EnsureSessionView(parent.ID).Items = []*chat.AgentRenderItem{{Kind: "user", Text: "Start here"}}
	a.prefs.Interface.ThreadDetailsOpen = true

	// Wide enough that chat pane stays >= 980px (inline ThreadDetails) even with Right Panel open.
	tt := testpreview.NewTester(t, a.view, 1920, 790)
	tt.Frame()

	activeSideChat := func(t *testing.T) (*UIBlock, *rightPanelSurface, *chat.PaneView) {
		t.Helper()
		rpBlk := a.wsCtrl().FindOwnedRightPanelBlock(wl.ActiveWindow(), parentBlock)
		if rpBlk == nil {
			t.Fatal("right panel did not open for the side chat")
		}
		rp := a.wsCtrl().EnsureRightPanelPane(rpBlk.ID)
		var surf *rightPanelSurface
		for _, s := range rp.Surfaces {
			if s.ID == rp.ActiveSurfaceID {
				surf = s
				break
			}
		}
		if surf == nil || surf.Kind != rpKindSideChat {
			t.Fatalf("active right panel surface is not a side chat: %+v", surf)
		}
		sub := wl.Blocks[surf.SubBlockID]
		if sub == nil {
			t.Fatal("missing side chat sub block")
		}
		return sub, surf, a.chatCtrl().State.EnsurePaneView(sub.ID)
	}

	if _, ok := tt.AccessByRole(ui.RoleButton, first.Title); !ok {
		t.Fatal("first side chat row is missing from ThreadDetails")
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, second.Title); !ok {
		t.Fatal("second side chat row is missing from ThreadDetails")
	}

	click(t, tt, first.Title)
	tt.Frame()
	firstBlk, firstSurf, firstPV := activeSideChat(t)
	if firstBlk.SessionID != first.ID {
		t.Fatalf("first row opened %q, want %q", firstBlk.SessionID, first.ID)
	}
	firstPV.Draft = "First draft"

	click(t, tt, second.Title)
	tt.Frame()
	secondBlk, secondSurf, secondPV := activeSideChat(t)
	if secondBlk.SessionID != second.ID {
		t.Fatalf("second row opened %q, want %q", secondBlk.SessionID, second.ID)
	}
	if secondSurf.ID == firstSurf.ID {
		t.Fatal("second side chat reused the first side chat surface")
	}
	if secondPV.Draft != "" {
		t.Fatalf("first draft leaked into second side chat: %q", secondPV.Draft)
	}
	secondPV.Draft = "Second draft"

	click(t, tt, first.Title)
	tt.Frame()
	againBlk, againSurf, againPV := activeSideChat(t)
	if againBlk.ID != firstBlk.ID || againSurf.ID != firstSurf.ID || againPV.Draft != "First draft" {
		t.Fatalf("first side chat did not restore its surface/draft: blk=%q surf=%q draft=%q",
			againBlk.ID, againSurf.ID, againPV.Draft)
	}

	// Closing the right panel keeps the side chat session and its draft for
	// the next open.
	a.wsCtrl().ToggleWorkspaceRightPanel(parentBlock.ID)
	tt.Frame()
	if a.wsCtrl().FindOwnedRightPanelBlock(wl.ActiveWindow(), parentBlock) != nil {
		t.Fatal("right panel stayed open after closing")
	}
	click(t, tt, first.Title)
	tt.Frame()
	reopenedBlk, _, reopenedPV := activeSideChat(t)
	if reopenedBlk.SessionID != first.ID || reopenedPV.Draft != "First draft" {
		t.Fatalf("reopening first side chat lost its draft: session=%q draft=%q",
			reopenedBlk.SessionID, reopenedPV.Draft)
	}
}
