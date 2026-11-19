package main

import (
	"context"
	"testing"

	"kong/internal/agentsvc"
)

func TestAgentWarningDismissClearsServiceState(t *testing.T) {
	h, a, tt, _, sess, _ := newM2AppHarness(t, nil)
	const warning = "Combined user instructions use 35287 bytes, above the 32768-byte `project_doc_max_bytes` setting. The total includes global and thread instructions. The limit applies only to project files."
	if live, ok := a.agentFindSession(sess.ID); ok {
		sess = live
	}
	if sess.ActiveNativeThreadID() == "" {
		t.Fatal("harness session has no thread id")
	}

	h.tr.emitNotify(context.Background(), "warning", map[string]any{
		"threadId": sess.ActiveNativeThreadID(),
		"message":  warning,
	})
	h.waitForEvent(t, a, tt, "warning")
	tt.Frame()

	dismiss, ok := tt.Find(a.msg().AgentDismissNotice())
	if !ok {
		t.Fatalf("expected the warning dismiss button to render, texts=%v", tt.Texts())
	}
	tt.ClickAt(dismiss.X+dismiss.W/2, dismiss.Y+dismiss.H/2)
	tt.Frame()

	sv := a.agent.ensureSessionView(sess.ID)
	if len(sv.warnings) != 0 {
		t.Fatalf("dismiss should clear the rendered warning, got %v", sv.warnings)
	}
	hyd, err := h.svc.HydrateSession(context.Background(), sess.ID)
	if err != nil {
		t.Fatalf("HydrateSession: %v", err)
	}
	if len(hyd.Warnings) != 0 {
		t.Fatalf("dismiss should clear the service warning list, got %v", hyd.Warnings)
	}

	const refreshed = "Combined user instructions use 35320 bytes, above the 32768-byte `project_doc_max_bytes` setting. The total includes global and thread instructions. The limit applies only to project files."
	h.tr.emitNotify(context.Background(), "warning", map[string]any{
		"threadId": sess.ActiveNativeThreadID(),
		"message":  refreshed,
	})
	tt.Frame()
	if len(sv.warnings) != 0 {
		t.Fatalf("dismissed warning class should not reappear after the byte count changes, got %v", sv.warnings)
	}
}

func TestAgentWarningDismissedEventClearsOtherSessionView(t *testing.T) {
	_, a, _, _, _, _ := newM2AppHarness(t, nil)
	const warning = "Combined user instructions use 35287 bytes, above the 32768-byte `project_doc_max_bytes` setting. The total includes global and thread instructions. The limit applies only to project files."
	const otherSession = "sess-other-window"
	sv := a.agent.ensureSessionView(otherSession)
	sv.warnings = []string{warning}

	a.applyAgentSessionEvent(agentsvc.SessionEvent{
		Type:       "warning_dismissed",
		SessionID:  otherSession,
		WarningKey: agentsvc.SessionWarningKey(warning),
	})
	if len(sv.warnings) != 0 {
		t.Fatalf("warning_dismissed should clear the same warning class in another session view, got %v", sv.warnings)
	}
}
