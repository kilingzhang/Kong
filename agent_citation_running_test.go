package main

import (
	chat "kong/internal/ui/chat"
	"os"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestAgentCitationRunningCommentarySelection(t *testing.T) {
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

	const text = "你说得对，v26.12.10 是旧的日期 tag 规则，不是现在的语义版本。当前稳定版从 0.1.0 起已经改用 0.6.0 这种格式，而且更新器明确不跨这两种格式比较。我马上从同一提交补发正确的 0.7.0。"
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Status, sv.ActiveTurnID = "running", "t1"
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "Explain this."},
		{ID: "c1", TurnID: "t1", Kind: "commentary", Phase: "commentary", Completed: true, Status: "completed", Text: text},
		{ID: "cmd-1", TurnID: "t1", Kind: "command", Status: "running", Command: "go test ."},
	}
	sv.RebuildItemIndexes()
	sv.ContentSeq++
	tt.Frame()

	var bounds ui.Rect
	found := false
	for _, info := range tt.AccessAll() {
		if strings.Contains(info.Name, "v26.12.10") {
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
		t.Fatalf("assistant text not found: %v", names)
	}
	tt.Press(bounds.X+4, bounds.Y+4)
	tt.Move(bounds.X+bounds.W-4, bounds.Y+bounds.H-4)
	tt.Release(bounds.X+bounds.W-4, bounds.Y+bounds.H-4)
	tt.Frame()

	blockID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.Panes[blockID]
	if sel := chat.CitationSelectionFor(pv); sel == nil {
		t.Fatal("selection did not produce a citation")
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
	saveCitationSnapshot(t, tt, "running-commentary")
	click(t, tt, a.msg().AgentCitationSave())
	tt.Frame()
	if pv.Citations.CitationComment != nil || len(pv.Citations.ComposerCitationRects) == 0 {
		t.Fatal("saving the comment did not leave a rendered citation chip")
	}
	saveCitationSnapshot(t, tt, "running-commentary-saved")
}
