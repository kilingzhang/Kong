package main

import (
	chat "kong/internal/ui/chat"
	"image/png"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestApprovalTextRenderCommandAndMiddleOmissionUI(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("Approval-Proj", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Approval Card", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	tt := newTester(t, a)
	tt.SetSize(1100, 760)
	tt.SetDark(true)
	a.chatCtrl().BindActivePaneToSession(sess.ID)

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Items = []*chat.AgentRenderItem{{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "Run build"}}
	sv.PendingRequests = []agentproto.PendingRequest{{
		ID:        "req-cmd-hidden",
		SessionID: sess.ID,
		TurnID:    "t1",
		Kind:      agentproto.PendingRequestCommandExecution,
		Command:   "printf 'ok\r\u202E' && echo 👨‍👩‍👧‍👦",
		Cwd:       h.repoDir,
	}}
	sv.ContentSeq++
	tt.Frame()
	tt.Advance(240 * time.Millisecond)
	tt.Frame()

	texts := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(texts, `\r`) || !strings.Contains(texts, "U+202E") {
		t.Fatalf("expected named undrawn tokens in rendered command box, texts=%q", texts)
	}

	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		_ = os.MkdirAll(dir, 0o755)
		if f, err := os.Create(filepath.Join(dir, "approval-text-dark.png")); err == nil {
			_ = png.Encode(f, tt.Image())
			_ = f.Close()
		}
		tt.SetDark(false)
		tt.Frame()
		if f, err := os.Create(filepath.Join(dir, "approval-text-light.png")); err == nil {
			_ = png.Encode(f, tt.Image())
			_ = f.Close()
		}
	}
}
