package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/chat"
	"kong/internal/ui/kit"
)

func TestUserMessageMarkdownAndComposerListContinuation(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("Markdown", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Check the markdown", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status = "running"
	sv.Items = []*chat.AgentRenderItem{
		{ID: "user", TurnID: "turn", Kind: "user", Completed: true,
			Text: "1. **Align** the composer\n2. `go test` passes\n\n- one\n- two"},
		{ID: "answer", TurnID: "turn", Kind: "assistant", Completed: true, Text: "Done."},
	}
	sv.RebuildItemIndexes()
	sv.ContentSeq++
	tt.Frame()
	saveWorkspaceSnapshot(t, tt, "user-markdown-list")

	if _, ok := tt.Find("Align the composer"); !ok {
		t.Fatalf("missing rendered markdown text; texts=%v", tt.Texts())
	}
	for _, text := range tt.Texts() {
		if strings.Contains(text, "**") || strings.Contains(text, "`go test`") {
			t.Fatalf("user message still shows raw markdown: %q", text)
		}
	}

	win := a.wsCtrl().EnsureLayout().ActiveWindow()
	blk := a.wsCtrl().EnsureLayout().Blocks[win.FocusedBlockID]
	tt.Frame()
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	in, ok := tt.Find(a.tx().AgentComposerPlaceholder())
	if !ok {
		t.Fatalf("missing composer input; texts=%v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: in.X + 20, Y: in.Y + in.H/2})
	tt.Type("1. first")
	tt.Frame()
	tt.Key(ui.Shift, ui.KeyEnter)
	tt.Frame()
	if got, want := pv.Draft, "1. first\n2. "; got != want {
		t.Fatalf("draft after Shift+Enter = %q, want %q", got, want)
	}

	pv.Draft = ""
	tt.Frame()
	tt.Type("-")
	tt.Frame()
	if got, want := pv.Draft, "- "; got != want {
		t.Fatalf("draft after typing a bullet = %q, want %q", got, want)
	}
	tt.Type("one")
	tt.Frame()
	if got, want := pv.Draft, "- one"; got != want {
		t.Fatalf("draft after typing a bullet item = %q, want %q", got, want)
	}

	pv.Draft = ""
	tt.Frame()
	tt.Type("1")
	tt.Frame()
	tt.Type(".")
	tt.Frame()
	if got, want := pv.Draft, "1. "; got != want {
		t.Fatalf("draft after typing a number marker = %q, want %q", got, want)
	}
	tt.Type("first")
	tt.Frame()
	if got, want := pv.Draft, "1. first"; got != want {
		t.Fatalf("draft after typing a number item = %q, want %q", got, want)
	}
}
