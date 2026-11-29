package main

import (
	chat "kong/internal/ui/chat"
	"kong/internal/ui/kit"
	"testing"
	"time"
)

func TestAgentUserBubbleClampMeasuresAndClickExpands(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("Bubble", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Bubble clamp", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	tt := newTester(t, a)
	tt.SetSize(1100, 780)
	a.chatCtrl().BindActivePaneToSession(sess.ID)

	long := "Deploy the new build to staging first, verify the migration report, check the latency budget, compare the error rate against the previous release, then promote to production only after the canary window closes without regressions.\n\nSecond paragraph with the rollback plan.\n\nThird paragraph with the verification commands.\n\nFourth paragraph with the monitoring links.\n\nFifth paragraph with the release note draft.\n\nSixth paragraph that should stay behind the fold."
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u-long", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: long},
	}
	sv.ContentSeq++
	tt.Frame()
	tt.Advance(80 * time.Millisecond)
	tt.Frame()
	tt.Frame()

	if !sv.Disclosures.UserMsgMeasured["u-long"] {
		t.Fatal("expected the long user message to be measured")
	}
	if !sv.Disclosures.UserMsgOverflow["u-long"] {
		t.Fatal("expected the long user message to overflow the 9em clamp")
	}
	if _, ok := tt.Find("Show more"); !ok {
		t.Fatalf("expected Show more on the clamped message, texts=%v", tt.Texts())
	}
	more, ok := tt.Find("Show more")
	if !ok {
		t.Fatalf("missing Show more, texts=%v", tt.Texts())
	}
	// Find returns the button wrapping the clamped text; click its first line
	// to prove the bubble body expands, not only the small toggle below.
	tt.ClickAt(more.X+60, more.Y+30)
	tt.Frame()
	if !sv.Disclosures.ExpandedUserMsgs["u-long"] {
		t.Fatal("expected clicking the bubble text to expand the message")
	}
	if _, ok := tt.Find("Show less"); !ok {
		t.Fatalf("expected Show less after expanding, texts=%v", tt.Texts())
	}

	// A short message is never clamped and adds no toggle.
	sv.Items = append(sv.Items, &chat.AgentRenderItem{
		ID: "u-short", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "Short follow-up.",
	})
	sv.ContentSeq++
	tt.Frame()
	if sv.Disclosures.UserMsgMeasured["u-short"] {
		t.Fatal("a short message should skip measurement")
	}
	if _, ok := tt.Find("Show more"); ok {
		t.Fatal("a short message should not offer Show more")
	}
}
