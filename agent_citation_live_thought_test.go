package main

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/citation"
	chat "kong/internal/ui/chat"
	"kong/internal/ui/kit"
)

func TestAgentCitationRunningThoughtSelection(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("kong-repo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Running citation", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	tt := newTester(t, a)
	tt.SetSize(1120, 760)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	const thought = "Alpha beta gamma delta epsilon zeta eta theta."
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status, sv.ActiveTurnID = "running", "turn-1"
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "turn-1", Kind: "user", Completed: true, Status: "completed", Text: "Explain this."},
		{ID: "th1", TurnID: "turn-1", Kind: "thought", Status: "running", ThoughtText: thought},
	}
	sv.RebuildItemIndexes()
	sv.ContentSeq++
	tt.Frame()

	var bounds ui.Rect
	found := false
	for _, info := range tt.AccessAll() {
		if strings.Contains(info.Name, "Alpha beta gamma") {
			bounds, found = info.Bounds, true
			break
		}
	}
	if !found {
		t.Fatalf("running thinking text not found: %v", tt.Texts())
	}
	tt.Press(bounds.X+4, bounds.Y+bounds.H/2)
	tt.Move(bounds.X+bounds.W*0.55, bounds.Y+bounds.H/2)
	tt.Release(bounds.X+bounds.W*0.55, bounds.Y+bounds.H/2)
	tt.Frame()

	blockID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.Panes[blockID]
	sel := chat.CitationSelectionFor(pv)
	if sel == nil || sel.Citation.MessageID != "th1" {
		t.Fatalf("selection in running thinking did not cite its thought item: sel=%+v ids=%v elements=%v selected=%v hasSelection=%v bounds=%v",
			sel, pv.Citations.CitationMessageIDs, pv.Citations.CitationMessageElementIDs,
			tt.SelectedTexts(pv.MdLayout.ChatColID), pv.MdLayout.HasChatSelection, bounds)
	}
}

func TestAgentCitationLinkInRunningThoughtRevealsSource(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("kong-repo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Running citation", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	tt := newTester(t, a)
	tt.SetSize(1120, 760)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	cit := citation.Citation{
		Version:       citation.Version,
		EnvironmentID: "local",
		ThreadID:      sess.ID,
		MessageID:     "a0",
		Text:          "Done.",
		Start:         0,
		End:           4,
	}
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status, sv.ActiveTurnID = "running", "t1"
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u0", TurnID: "t0", Kind: "user", Completed: true, Status: "completed", Text: "First."},
		{ID: "a0", TurnID: "t0", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", Text: "Done."},
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "Explain this."},
		{ID: "th1", TurnID: "t1", Kind: "thought", Status: "running",
			ThoughtText: "Checking the earlier answer. " + citation.Serialize(cit)},
	}
	sv.RebuildItemIndexes()
	sv.ContentSeq++
	for range 3 {
		tt.Frame()
	}

	link, ok := tt.AccessByRole(ui.RoleLink, "Done.")
	if !ok {
		t.Fatalf("running thought citation link not found: %v", tt.Texts())
	}
	tt.ClickAt(link.Bounds.X+link.Bounds.W/2, link.Bounds.Y+link.Bounds.H/2)
	tt.Frame()

	blockID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.Panes[blockID]
	if pv == nil || pv.Citations.CitationHighlight.MessageID != "a0" {
		t.Fatalf("running thought citation link did not reveal its source: %+v", pv)
	}
}
