package main

import (
	chat "kong/internal/ui/chat"
	"os"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestAgentCitationSettledFallbackSelection(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("kong-repo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Citation", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	tt := newTester(t, a)
	if os.Getenv("KONG_RENDER_DIR") != "" {
		tt.SetScale(2)
	}
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	const text = "The fix is already applied. The remaining step is to rerun the citation regression."
	commentary := &chat.AgentRenderItem{
		ID: "commentary-1", TurnID: "t1", Kind: "commentary", Phase: "commentary",
		Completed: true, Status: "completed", Text: text,
	}
	command := &chat.AgentRenderItem{
		ID: "cmd-1", TurnID: "t1", Kind: "command", Completed: true, Status: "completed",
		Command: "go test .",
	}
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Status, sv.ActiveTurnID = "idle", ""
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "Explain this."},
		commentary,
		command,
	}
	sv.RebuildItemIndexes()
	sv.ContentSeq++
	sv.TurnCache.CachedDisplayTurns = [][]chat.AgentTurnSegment{{
		{TurnID: "t1", TraceItems: []*chat.AgentRenderItem{commentary, command}},
	}}
	sv.TurnCache.CachedTurnsSeq = sv.ContentSeq
	sv.TurnCache.CachedTurnsLen = len(sv.Items)
	sv.TurnCache.CachedTurnsFirst = sv.Items[0]
	sv.TurnCache.CachedTurnsLast = sv.Items[len(sv.Items)-1]
	sv.TurnCache.CachedTurnsActiveID = ""
	sv.TurnCache.CachedTurnsAnsweredLen = len(sv.Disclosures.AnsweredUserInputs)
	tt.Frame()

	var bounds ui.Rect
	found := false
	for _, info := range tt.AccessAll() {
		if strings.Contains(info.Name, "citation regression") {
			bounds, found = info.Bounds, true
			break
		}
	}
	if !found {
		var names []string
		for _, info := range tt.AccessAll() {
			if info.Name != "" {
				names = append(names, info.Name)
			}
		}
		t.Fatalf("settled fallback text not found: %v", names)
	}
	tt.Press(bounds.X+4, bounds.Y+4)
	tt.Move(bounds.X+bounds.W-4, bounds.Y+bounds.H-4)
	tt.Release(bounds.X+bounds.W-4, bounds.Y+bounds.H-4)
	tt.Frame()

	blockID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.Panes[blockID]
	sel := chat.CitationSelectionFor(pv)
	if sel == nil {
		t.Fatal("selection did not produce a citation")
	}
	if sel.Citation.MessageID != commentary.ID {
		t.Fatalf("citation source = %q, want %q", sel.Citation.MessageID, commentary.ID)
	}
	click(t, tt, a.msg().AgentCiteSelection())
	tt.Frame()
	tt.Frame()
	if !strings.Contains(pv.Draft, "[Assistant quote](kong-citation://v1/") {
		t.Fatalf("composer draft has no citation link: %q", pv.Draft)
	}
	if strings.HasPrefix(strings.TrimSpace(pv.Draft), ">") {
		t.Fatalf("quote fell back to a plain blockquote: %q", pv.Draft)
	}
	if _, ok := tt.AccessByRole(ui.RolePopup, a.msg().AgentCitationComment()); !ok {
		t.Fatal("cite action did not open the comment popover")
	}
	saveCitationSnapshot(t, tt, "settled-fallback")
}
