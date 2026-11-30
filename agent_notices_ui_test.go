//go:build !ios && !android

package main

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/kilingzhang/fake-agent-sdk-go/fakeagent"

	"kong/internal/agentproto"
	"kong/internal/ui/chat"
)

func TestAgentConversationNoticesDismissIndependently(t *testing.T) {
	h := newFakeChatHarness(t, fakeagent.DefaultCapabilities(), nil)
	a := h.app
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Scheme = 1
	sess := h.CreateSession("Notice dismissal", fakeagent.SessionConfig{})
	tt := newTester(t, a)
	h.BindSession(tt, sess.ID)
	ctrl := a.chatCtrl()
	sv := ctrl.State.EnsureSessionView(sess.ID)
	tx := a.msg()
	const failure = "API Error: 402 OpenAI: You have no credits remaining. Add credits to continue using the API at https://platform.openai.com/settings/organization/billing/."
	const prompt = "Show the current status."
	sv.Items = []*chat.AgentRenderItem{{ID: "prompt", TurnID: "failed-turn", Kind: "user", Text: prompt, Completed: true}}
	sv.ContentSeq++
	ctrl.ApplyAgentSessionEvent(agentproto.SessionEvent{
		SessionID: sess.ID, TurnID: "failed-turn", Type: "turn_completed", Status: "failed", Error: failure, BackgroundTaskCount: 2,
	})
	tt.Frame()

	backgroundLabel := tx.AgentBackgroundTasksRunning(2)
	if !tt.HasText(failure) || !tt.HasText(backgroundLabel) {
		t.Fatal("expected both the turn error and background task notices")
	}
	saveSnapshot(t, tt, "chat-notices-open")
	closeBeside := func(action string) ui.Rect {
		t.Helper()
		ref, ok := tt.AccessByRole(ui.RoleButton, action)
		if !ok {
			t.Fatalf("missing notice action %q", action)
		}
		for _, node := range tt.AccessAll() {
			if node.Role == ui.RoleButton && node.Name == tx.AgentDismissNotice() &&
				node.Bounds.X >= ref.Bounds.X+ref.Bounds.W &&
				node.Bounds.Y < ref.Bounds.Y+ref.Bounds.H && ref.Bounds.Y < node.Bounds.Y+node.Bounds.H {
				return node.Bounds
			}
		}
		t.Fatalf("missing close button beside %q", action)
		return ui.Rect{}
	}

	closeError := closeBeside(tx.AgentCopyError())
	click(t, tt, tx.AgentCopyError())
	if tt.Clipboard() != failure {
		t.Fatal("the copy action should still copy the full error")
	}
	tt.ClickAt(closeError.X+closeError.W/2, closeError.Y+closeError.H/2)
	tt.Frame()
	if tt.HasText(failure) || !tt.HasText(backgroundLabel) || !tt.HasText(prompt) || sv.TurnError != failure {
		t.Fatal("closing the error should only hide its banner")
	}

	closeTasks := closeBeside(tx.AgentStop())
	tt.ClickAt(closeTasks.X+closeTasks.W/2, closeTasks.Y+closeTasks.H/2)
	tt.Frame()
	if tt.HasText(backgroundLabel) {
		t.Fatal("the background task notice is still visible")
	}
	current, ok := ctrl.AgentFindSession(sess.ID)
	if !ok || current.BackgroundTaskCount != 2 || current.LastError != failure {
		t.Fatal("closing the notices should preserve the session error and background work")
	}
	saveSnapshot(t, tt, "chat-notices-dismissed")

	snapshot := h.indexSnapshot()
	snapshot.Sessions[0] = current
	ctrl.ApplyAgentIndex(snapshot)
	tt.Frame()
	if tt.HasText(failure) || tt.HasText(backgroundLabel) {
		t.Fatal("refreshing the same session state should keep its notices closed")
	}

	ctrl.ApplyAgentSessionEvent(agentproto.SessionEvent{
		SessionID: sess.ID, TurnID: "new-failed-turn", Type: "turn_completed", Status: "failed", Error: failure, BackgroundTaskCount: 3,
	})
	tt.Frame()
	newBackgroundLabel := tx.AgentBackgroundTasksRunning(3)
	if !tt.HasText(failure) || !tt.HasText(newBackgroundLabel) {
		t.Fatal("a later turn failure and an updated task notice should be visible")
	}

	sv.Items = nil
	sv.ContentSeq++
	tt.Frame()
	closeError = closeBeside(tx.AgentCopyError())
	tt.ClickAt(closeError.X+closeError.W/2, closeError.Y+closeError.H/2)
	tt.Frame()
	if !tt.HasText(newBackgroundLabel) {
		t.Fatal("closing an error in an empty session should leave its background task notice visible")
	}
}
