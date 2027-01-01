package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/ui/kit"

	"github.com/egoist/mygo/ui"
)

// TestFastModeStaysInItsChat turns fast mode on in one chat with the real
// button and then looks at the other chats.
func TestFastModeStaysInItsChat(t *testing.T) {
	sent := make(chan string, 4)
	var h *agentTestHarness
	h = newAgentTestHarness(t, func(_ *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		result := map[string]any{}
		switch req.Method {
		case "thread/start", "thread/resume":
			result = map[string]any{
				"approvalPolicy": "on-request", "approvalsReviewer": "user", "cwd": h.repoDir,
				"model": "gpt-6.2-sol", "modelProvider": "openai",
				"sandbox": map[string]any{"type": "workspaceWrite"},
				"thread":  mockThreadPayload("thr-fast", h.repoDir),
			}
		case "turn/start":
			sent <- string(req.Params)
			result["turn"] = map[string]any{"id": "turn-fast", "status": "inProgress", "items": []any{}}
		}
		b, err := json.Marshal(result)
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, err
	})
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	a.chatCtrl().State.ProviderStat.DaemonLoaded = true
	a.chatCtrl().State.ProviderStat.Daemon = agentproto.DaemonStatus{
		Running:   true,
		CodexPath: "/usr/local/bin/codex",
		Models: []agentproto.ModelOption{{
			ID: "gpt-6.2-sol", Model: "gpt-6.2-sol", DisplayName: "GPT-6.2-Sol", IsDefault: true,
			DefaultReasoningEffort: "medium", SupportedEfforts: []string{"low", "medium", "high"},
			ServiceTiers: []string{"priority"},
		}},
	}

	proj, _, err := h.svc.AddProject("Fast", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	other, _, err := h.svc.AddProject("Other", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	newChat := func(title string) string {
		sess, _, err := h.svc.CreateSession(proj.ID, title, "", "")
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := h.svc.UpdateSessionAny(sess.ID, false, func(st *agentproto.Session) bool {
			st.MessageCount = 2
			return true
		}); err != nil {
			t.Fatal(err)
		}
		return sess.ID
	}
	first, second := newChat("First chat"), newChat("Second chat")
	a.chatCtrl().ApplyAgentIndex(h.svc.Index())

	tt := newTester(t, a)
	tt.Frame()
	open := func(sessionID string) {
		t.Helper()
		a.chatCtrl().BindActivePaneToSession(sessionID)
		tt.Frame()
		tt.Frame()
	}
	// fastButton opens the model popover of the chat on screen and returns its
	// fast mode button.
	fastButton := func() ui.AccessInfo {
		t.Helper()
		click(t, tt, "Default Model · Medium")
		tt.Frame()
		btn, ok := tt.AccessByRole(ui.RoleButton, a.tx().AgentFastMode())
		if !ok {
			t.Fatalf("missing the fast mode button, texts=%v", tt.Texts())
		}
		return btn
	}
	closePopover := func() {
		tt.Key(0, ui.KeyEscape)
		tt.Frame()
	}
	savedTier := func(sessionID string) string {
		t.Helper()
		sess, _, ok := h.svc.FindSession(sessionID)
		if !ok {
			t.Fatal("the chat is gone")
		}
		return sess.EffectiveUserSelection().ServiceTier
	}
	nextTurnTier := func(sessionID string) string {
		return a.chatCtrl().AgentResolveTurnSelection(sessionID, "", "", "", "", "", "").ServiceTier
	}

	open(first)
	btn := fastButton()
	if btn.Selected {
		t.Fatal("fast mode is on in a new chat")
	}
	tt.ClickAt(ui.Point{X: btn.Bounds.X + btn.Bounds.W/2, Y: btn.Bounds.Y + btn.Bounds.H/2})
	deadline := time.Now().Add(5 * time.Second)
	for savedTier(first) != "fast" && time.Now().Before(deadline) {
		h.pump(a, tt)
		tt.Frame()
		time.Sleep(5 * time.Millisecond)
	}
	if got := savedTier(first); got != "fast" {
		t.Fatalf("the chat did not keep fast mode: %q", got)
	}
	closePopover()

	open(second)
	if fastButton().Selected {
		t.Error("fast mode of one chat shows in another")
	}
	saveMobileRenderPNG(t, os.Getenv("KONG_RENDER_DIR"), "fast-mode-other-chat", tt.Tester)
	closePopover()
	if got := nextTurnTier(second); got == "fast" {
		t.Error("the other chat would send its next message in fast mode")
	}

	open(first)
	if !fastButton().Selected {
		t.Error("the chat lost its fast mode after a look at another one")
	}
	saveMobileRenderPNG(t, os.Getenv("KONG_RENDER_DIR"), "fast-mode-own-chat", tt.Tester)
	closePopover()
	if got := nextTurnTier(first); got != "fast" {
		t.Errorf("the chat would send its next message with %q", got)
	}
	// No pane shows it any more, as for a message that waited.
	open(second)
	if got := nextTurnTier(first); got != "fast" {
		t.Errorf("without a pane the chat would send its next message with %q", got)
	}
	if got := savedTier(second); got == "fast" {
		t.Error("the other chat was saved in fast mode")
	}

	// A new chat starts like the last choice in its project, as with the model.
	draft := func(projectID string) bool {
		t.Helper()
		a.chatCtrl().AgentCreateSession(projectID, "")
		tt.Frame()
		tt.Frame()
		on := fastButton().Selected
		closePopover()
		return on
	}
	if !draft(proj.ID) {
		t.Error("a new chat does not start with the last choice of its project")
	}
	if draft(other.ID) {
		t.Error("fast mode reached a new chat of another project")
	}

	// The first message makes the chat, which keeps the choice.
	draft(proj.ID)
	layout := a.wsCtrl().EnsureLayout()
	blk := layout.Blocks[layout.ActiveWindow().FocusedBlockID]
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	a.chatCtrl().AgentSubmitOrSteer(blk.ID, "hello")
	var turn string
	deadline = time.Now().Add(5 * time.Second)
	for (turn == "" || blk.SessionID == "") && time.Now().Before(deadline) {
		h.pump(a, tt)
		select {
		case turn = <-sent:
		case <-time.After(5 * time.Millisecond):
		}
	}
	if turn == "" || blk.SessionID == "" {
		t.Fatalf("the first message did not make a chat: %+v", pv.Creating.Failure)
	}
	if !strings.Contains(turn, `"serviceTier":"fast"`) {
		t.Errorf("the first message was not sent in fast mode: %s", turn)
	}
	if got := savedTier(blk.SessionID); got != "fast" {
		t.Errorf("the new chat was saved with %q", got)
	}
	if !a.chatCtrl().AgentPaneFastMode(blk, pv) {
		t.Error("the new chat lost its fast mode with the first message")
	}
}
