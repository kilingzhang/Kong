package main

import (
	chat "kong/internal/ui/chat"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/testpreview"
)

func TestAgentComposerCitationKeyboardEditing(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("kong-repo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Citation keyboard", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()
	click(t, tt, a.msg().AgentComposerPlaceholder())

	pv := a.chatCtrl().State.EnsurePaneView(a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID)
	citation := citation.Serialize(citation.Citation{
		Version: citation.Version, EnvironmentID: "local", ThreadID: sess.ID,
		MessageID: "a1", Text: "原文", Start: 0, End: 2,
	})
	pv.TriggerUI.PendingTextReplace = &chat.AgentPendingReplace{Text: "前置 " + citation}
	tt.Frame()
	tt.Frame()

	tt.Key(0, ui.KeyLeft)
	tt.Type("!")
	if want := "前置 !" + citation; pv.Draft != want {
		t.Fatalf("Left then typing = %q, want %q", pv.Draft, want)
	}
	tt.Key(0, ui.KeyRight)
	tt.Key(0, ui.KeyBackspace)
	if pv.Draft != "前置 !" {
		t.Fatalf("Right then Backspace = %q, want the whole citation removed", pv.Draft)
	}
	tt.Key(ui.Cmd, ui.KeyZ)
	if want := "前置 !" + citation; pv.Draft != want {
		t.Fatalf("undo = %q, want %q", pv.Draft, want)
	}
}

func TestAgentComposerCitationStaysInsideSideChatPane(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("repo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	parent, _, err := h.svc.CreateSession(proj.ID, "Parent", "", "")
	if err != nil {
		t.Fatal(err)
	}
	side, snap, err := h.svc.CreateSideChat(agentproto.CreateSideChatOptions{ParentSessionID: parent.ID})
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	a.chatCtrl().BindActivePaneToSession(parent.ID)
	parentBlock := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	sideBlock := a.companion().OpenSideChatPane(side.ID, parentBlock)
	if sideBlock == "" {
		t.Fatal("side chat did not open")
	}
	pv := a.chatCtrl().State.EnsurePaneView(sideBlock)
	const quote = "QA parent reply"
	pv.Draft = "Look at " + citation.Serialize(citation.Citation{
		Version: citation.Version, EnvironmentID: "local", ThreadID: parent.ID,
		MessageID: "a1", Text: quote, Start: 0, End: len(quote),
	})

	tt := testpreview.NewTester(t, func(c *ui.Context) {
		ui.Column(c).Size(1100, 760).Translate(200, 0).Children(func() { a.view(c) })
	}, 1360, 760)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	for _, focused := range []string{sideBlock, parentBlock} {
		a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID = focused
		tt.Frame()
		tt.Frame()
		link, ok := tt.AccessByRole(ui.RoleLink, quote)
		if !ok {
			t.Fatal("rendered citation link is missing")
		}
		input, ok := tt.AccessByRole(ui.RoleTextField, a.msg().AgentSideChatComposerPlaceholder())
		if !ok {
			t.Fatal("side chat composer is missing")
		}
		if link.Offscreen || link.Bounds.X < input.Bounds.X || link.Bounds.X+link.Bounds.W > input.Bounds.X+input.Bounds.W ||
			link.Bounds.Y < input.Bounds.Y || link.Bounds.Y+link.Bounds.H > input.Bounds.Y+input.Bounds.H {
			t.Fatalf("citation link lies outside its side chat composer while %s is focused: link %+v, input %+v",
				focused, link.Bounds, input.Bounds)
		}
	}
}
