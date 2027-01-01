package chat

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/chat/voice"
	"kong/internal/ui/kit"
	"kong/locales"
)

// proposalHost keeps what comes back from the computer until the test takes it.
type proposalHost struct {
	*nativeCardTestHost
	updates chan func()
}

func (h *proposalHost) PostHubUIUpdate(fn func())                           { h.updates <- fn }
func (*proposalHost) EnterPhoneThreadView()                                 {}
func (*proposalHost) ChatBlockOwnerKey(*kit.UIBlock, string, string) string { return "" }
func (*proposalHost) ResetTDTransientState(string)                          {}
func (*proposalHost) Voice() *voice.Controller                              { return nil }
func (*proposalHost) StashSessionPanesForChatBlock(*kit.WorkspaceWindow, *kit.UIBlock, string, string) {
}
func (*proposalHost) RestoreSessionPanesForChatBlock(*kit.WorkspaceWindow, *kit.UIBlock, string) {}
func (*proposalHost) RecordWorkspaceNav()                                                        {}
func (*proposalHost) ParkActiveWorkbenchForSessionSwitch(*kit.WorkspaceWindow) bool {
	return false
}
func (*proposalHost) ModelWords(_ locales.Messages, _, _, model, _ string) string { return model }

// proposalCards draws the cards of proposals one below the other, in the chat of
// a session that asked for them.
func proposalCards(t *testing.T, w, h float32, proposals ...*agentproto.SessionProposalMeta) (*ui.Tester, *Controller, *kit.UIBlock, chan string) {
	t.Helper()
	ctrl, inner, backend := newHistoryTestController(t)
	asked := make(chan string, 4)
	backend.call = func(method string, _, _ any) error {
		asked <- method
		return nil
	}
	native := newNativeCardTestHost(inner.fakeChatHost, true, w, h)
	native.layout = inner.layout
	ctrl.Host = &proposalHost{nativeCardTestHost: native, updates: make(chan func(), 8)}
	blk := inner.layout.Blocks[inner.layout.ShowSessions().FocusedBlockID]
	blk.SessionID = "sess-proposal"
	ctrl.State.Index.Sessions = []agentproto.Session{{ID: blk.SessionID}}
	tester := ui.NewTester(func() {
		cp := testPane(ctrl, blk, w)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16), s.Gap(12), s.Background(cp.P.Canvas)).Children(func() {
			for _, prop := range proposals {
				cp.sessionProposal(&AgentRenderItem{ID: prop.ProposalID, SessionProposal: prop})
			}
		})
	}, w, h)
	t.Cleanup(tester.Close)
	tester.Frame()
	return tester, ctrl, blk, asked
}

func TestSessionProposalCardRendersTLDRThroughMarkdown(t *testing.T) {
	tester, _, _, _ := proposalCards(t, 520, 300, &agentproto.SessionProposalMeta{
		ProposalID: "proposal-1",
		Status:     agentproto.SessionProposalPending,
		Title:      "**Plan** title",
		TLDR:       "**Bold token** and `code token`",
	})
	for _, want := range []string{"Plan title", "Bold token and code token"} {
		if !tester.HasText(want) {
			t.Fatalf("%q is missing; texts=%v", want, tester.Texts())
		}
	}
	if tester.HasText("**") || tester.HasText("`") {
		t.Fatalf("the marks of the Markdown still show; texts=%v", tester.Texts())
	}
}

func TestSessionProposalCardHidesSessionReferenceWireText(t *testing.T) {
	tester, _, _, _ := proposalCards(t, 520, 300, &agentproto.SessionProposalMeta{
		ProposalID: "proposal-ref",
		Status:     agentproto.SessionProposalPending,
		Title:      "排查 " + testSessionReferenceWire,
		TLDR:       "对比 " + testSessionReferenceWire + " 的日志",
	})
	if tester.HasText("session_") {
		t.Fatalf("proposal card leaked wire text; texts=%v", tester.Texts())
	}
	if !tester.HasText("排查 排查设备卡死") || !tester.HasText("对比 排查设备卡死 的日志") {
		t.Fatalf("proposal card does not show the referenced session titles; texts=%v", tester.Texts())
	}
}

func TestSessionProposalCardStatesAndClicks(t *testing.T) {
	tx := locales.In("en")

	pending := &agentproto.SessionProposalMeta{
		ProposalID:  "prop-1",
		Title:       "Fix flaky worktree test",
		TLDR:        "Noticed an intermittent timeout in worktree setup tests; spin up a dedicated session to isolate and fix it.",
		ProjectRoot: "/Users/dev/Kong",
		UseWorktree: true,
		BranchName:  "fix/worktree-flake",
		Status:      agentproto.SessionProposalPending,
	}
	started := &agentproto.SessionProposalMeta{
		ProposalID:       "prop-2",
		Title:            "Audit dead RPC handlers",
		TLDR:             "Check unused handlers flagged by archlint.",
		Status:           agentproto.SessionProposalStarted,
		CreatedSessionID: "sess-created-99",
	}
	dismissed := &agentproto.SessionProposalMeta{
		ProposalID: "prop-3",
		Title:      "Refactor old script",
		TLDR:       "No longer needed after cleanup.",
		Status:     agentproto.SessionProposalDismissed,
	}

	tester, ctrl, blk, asked := proposalCards(t, 640, 440, pending, started, dismissed)

	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			name string
			dark bool
		}{
			{"session_proposal_cards_light.png", false},
			{"session_proposal_cards_dark.png", true},
		} {
			tester.SetDark(tc.dark)
			tester.Frame()
			f, err := os.Create(filepath.Join(dir, tc.name))
			if err != nil {
				t.Fatal(err)
			}
			if err := png.Encode(f, tester.Image()); err != nil {
				_ = f.Close()
				t.Fatal(err)
			}
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
		}
	}

	for _, answer := range []struct{ press, method, busy string }{
		{tx.SessionProposalStart(), "agent.session.start_proposal", tx.SessionProposalStarting()},
		{tx.SessionProposalDismiss(), "agent.session.dismiss_proposal", ""},
	} {
		if err := tester.Click(answer.press); err != nil {
			t.Fatalf("failed to press %q: %v", answer.press, err)
		}
		if got := <-asked; got != answer.method {
			t.Fatalf("%q asked for %q, want %q", answer.press, got, answer.method)
		}
		tester.Frame()
		if answer.busy != "" && !tester.HasText(answer.busy) {
			t.Fatalf("expected %q meanwhile, got %v", answer.busy, tester.Texts())
		}
		// The card takes nothing else until the computer answered.
		_ = tester.Click(tx.SessionProposalStarting())
		_ = tester.Click(tx.SessionProposalDismiss())
		if len(asked) != 0 {
			t.Fatalf("the card asked for %q while it was busy", <-asked)
		}
		(<-ctrl.Host.(*proposalHost).updates)()
		tells()
		tester.Frame()
	}
	if err := tester.Click(tx.SessionProposalOpen()); err != nil {
		t.Fatalf("failed to click Open session button: %v", err)
	}
	if blk.SessionID != "sess-created-99" {
		t.Fatalf("the pane shows %q, want the session that was made", blk.SessionID)
	}
}

func TestIsUntouchedEmptySessionPreservesSpawnedChild(t *testing.T) {
	emptyRoot := agentproto.Session{
		ID:      "sess-empty",
		Status:  "idle",
		Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindRoot},
	}
	if !IsUntouchedEmptySession(emptyRoot) {
		t.Fatalf("expected bare empty idle session to be treated as untouched")
	}
	for _, tc := range []struct {
		name    string
		lineage agentproto.SessionLineage
	}{
		{"spawned", agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, SpawnedBySessionID: "sess-parent"}},
		{"forked", agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, ForkedFromID: "sess-parent"}},
		{"wake", agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, WakeParentSessionID: "sess-parent"}},
	} {
		sess := emptyRoot
		sess.Lineage = tc.lineage
		if IsUntouchedEmptySession(sess) {
			t.Fatalf("%s child with empty title should not be hidden by IsUntouchedEmptySession", tc.name)
		}
	}
}
