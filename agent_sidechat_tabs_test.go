package main

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/internal/testpreview"
)

func TestSideChatParentListSwitchesAndReopensWithDrafts(t *testing.T) {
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
	first, _, err := h.svc.CreateSideChat(agentsvc.CreateSideChatOptions{ParentSessionID: parent.ID, Title: "First tab"})
	if err != nil {
		t.Fatal(err)
	}
	second, snap, err := h.svc.CreateSideChat(agentsvc.CreateSideChatOptions{ParentSessionID: parent.ID, Title: "Second tab"})
	if err != nil {
		t.Fatal(err)
	}
	a.applyAgentIndex(snap)
	wl := a.ensureLayout()
	parentBlock := wl.Blocks[wl.activeWindow().FocusedBlockID]
	parentBlock.SessionID = parent.ID
	a.agent.ensureSessionView(parent.ID).items = []*agentRenderItem{{Kind: "user", Text: "Start here"}}
	blockID := a.agentOpenSideChatPane(first.ID, parentBlock.ID)
	if blockID == "" {
		t.Fatal("first side chat did not open")
	}
	pv := a.agent.ensurePaneView(blockID)
	pv.draft = "First draft"
	if id := a.agentOpenSideChatPane(second.ID, parentBlock.ID); id != blockID || len(wl.Blocks) != 2 {
		t.Fatalf("second side chat opened another split: %q, blocks=%d", id, len(wl.Blocks))
	}
	if pv.draft != "" {
		t.Fatalf("first draft leaked into second tab: %q", pv.draft)
	}
	pv.draft = "Second draft"
	tt := testpreview.NewTester(t, a.view, 1440, 790)
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleTabList, a.msg().AgentSideChatRowLabel()); ok {
		t.Fatal("side chat pane still has its own tab strip")
	}
	firstChip, ok := tt.AccessByRole(ui.RoleButton, first.Title)
	if !ok || firstChip.Current != ui.CurrentNone {
		t.Fatal("first side chat should be listed and inactive")
	}
	secondChip, ok := tt.AccessByRole(ui.RoleButton, second.Title)
	if !ok || secondChip.Current != ui.CurrentItem {
		t.Fatal("second side chat should be selected in the parent list")
	}
	if composer, ok := tt.Access(a.msg().AgentSideChatComposerPlaceholder()); !ok || composer.Value != "Second draft" {
		t.Fatal("second tab's draft is missing")
	}
	tt.ClickAt(firstChip.Bounds.X+firstChip.Bounds.W/2, firstChip.Bounds.Y+firstChip.Bounds.H/2)
	tt.Frame()
	if blk := wl.Blocks[blockID]; blk.SessionID != first.ID || pv.draft != "First draft" {
		t.Fatalf("first side tab did not restore its draft: %q, draft %q", blk.SessionID, pv.draft)
	}
	citation := assistantCitation{
		Version:       assistantCitationVersion,
		EnvironmentID: localServerID,
		ThreadID:      parent.ID,
		MessageID:     "parent-reply",
		Text:          "Parent answer",
		End:           len("Parent answer"),
	}
	parentView := a.agent.ensureSessionView(parent.ID)
	parentView.items = append(parentView.items, &agentRenderItem{
		ID: citation.MessageID, Kind: "assistant", Text: citation.Text, Completed: true, Status: "completed",
	})
	parentView.contentSeq++
	firstView := a.agent.ensureSessionView(first.ID)
	firstView.items = []*agentRenderItem{{
		ID: "cite-parent", Kind: "assistant", Text: serializeAssistantCitation(citation), Completed: true, Status: "completed",
	}}
	firstView.contentSeq++
	tt.Frame()
	if err := tt.Click(a.msg().AgentCitationCardLabel()); err != nil {
		t.Fatal(err)
	}
	if wl.activeWindow().FocusedBlockID != parentBlock.ID || wl.Blocks[blockID].SessionID != first.ID {
		t.Fatal("opening the parent citation replaced the side chat pane")
	}
	if err := tt.Click(a.msg().MenuClosePane()); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if wl.Blocks[blockID] != nil {
		t.Fatal("close pane did not dismiss the entire split")
	}
	for _, entry := range []struct {
		session agentsvc.Session
		draft   string
	}{{first, "First draft"}, {second, "Second draft"}} {
		if _, ok := a.agentFindSession(entry.session.ID); !ok {
			t.Fatalf("closing the split discarded %q", entry.session.Title)
		}
		if err := tt.Click(entry.session.Title); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		newID := a.agentSideChatBlockFor(entry.session.ID)
		if newID == "" || a.agent.ensurePaneView(newID).draft != entry.draft {
			t.Fatalf("reopening %q from the parent list lost its draft", entry.session.Title)
		}
		if !a.closeFocusedPane() || wl.Blocks[newID] != nil {
			t.Fatalf("close shortcut did not dismiss the split for %q", entry.session.Title)
		}
		tt.Frame()
		if _, ok := a.agentFindSession(entry.session.ID); !ok {
			t.Fatalf("close shortcut discarded %q", entry.session.Title)
		}
	}
}
