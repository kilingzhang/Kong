package main

import (
	chat "kong/internal/ui/chat"
	"image"
	"image/png"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRenderAntigravityAskCard(t *testing.T) {
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		t.Skip("KONG_RENDER_DIR not set")
	}
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("Deploy-QA", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Ask card preview", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetSize(1100, 780)
	tt.SetDark(true)
	a.chatCtrl().BindActivePaneToSession(sess.ID)

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "Configure the deploy target."},
	}
	sv.PendingRequests = []agentproto.PendingRequest{{
		ID:        "req-ask-preview",
		SessionID: sess.ID,
		TurnID:    "t1",
		Kind:      agentproto.PendingRequestUserInput,
		Questions: []agentproto.PendingQuestion{
			{
				ID:       "q1",
				Header:   "Deploy target",
				Question: "Select environment",
				IsOther:  true,
				Options: []agentproto.PendingQuestionOption{
					{Label: "Staging", Description: "Safe pre-prod"},
					{Label: "Prod", Description: "Live traffic"},
				},
			},
			{
				ID:       "q2",
				Header:   "API Secret",
				Question: "Provide signing secret",
				IsSecret: true,
			},
		},
	}}
	sv.ContentSeq++
	tt.Frame()
	tt.Advance(260 * time.Millisecond)
	tt.Frame()
	writeRender(t, dir, "ag-ask-card-single.png", tt)

	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	pv.ReqDeck.ReqQuestionIdx = 1
	sv.ContentSeq++
	tt.Frame()
	tt.Advance(260 * time.Millisecond)
	tt.Frame()
	writeRender(t, dir, "ag-ask-card-secret.png", tt)

	sv.PendingRequests = nil
	sv.Disclosures.AnsweredUserInputs = map[string]chat.AgentAnsweredUserInput{"req-ask-preview": {
		Questions: []agentproto.PendingQuestion{
			{ID: "q1", Question: "Select environment"},
			{ID: "q2", Question: "Provide signing secret", IsSecret: true},
		},
		Answers: map[string][]string{
			"q1": {"Staging"},
			"q2": {"top-secret-token"},
		},
		TurnID: "t1",
		At:     time.Now(),
	}}
	sv.ContentSeq++
	tt.Frame()
	tt.Advance(260 * time.Millisecond)
	tt.Frame()
	writeRender(t, dir, "ag-ask-card-answered.png", tt)

	sv.Items = append(sv.Items,
		&chat.AgentRenderItem{
			ID: "th-ask-timeline", TurnID: "t1", Kind: "thought", Completed: true, Status: "completed",
			DurationMs: 1200, ThoughtText: "Preparing deployment targets.",
		},
		&chat.AgentRenderItem{
			ID: "ans-ask-timeline", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed",
			Text: "Deployment target updated to **Staging** with your secret stored.",
		},
	)
	sv.ContentSeq++
	tt.Frame()
	tt.Advance(260 * time.Millisecond)
	tt.Frame()
	writeRender(t, dir, "ag-ask-card-timeline.png", tt)

	sv.Items = sv.Items[:1]
	sv.Disclosures.AnsweredUserInputs = nil
	sv.PendingRequests = []agentproto.PendingRequest{{
		ID:        "req-ask-multi",
		SessionID: sess.ID,
		TurnID:    "t1",
		Kind:      agentproto.PendingRequestUserInput,
		Questions: []agentproto.PendingQuestion{{
			ID:            "q1",
			Header:        "Targets",
			Question:      "Which environments should deploy?",
			IsOther:       true,
			IsMultiSelect: true,
			Options: []agentproto.PendingQuestionOption{
				{Label: "Staging", Description: "Safe pre-prod"},
				{Label: "Prod", Description: "Live traffic"},
				{Label: "Canary", Description: "1% of traffic"},
			},
		}},
	}}
	pv.ReqDeck.ReqActiveID = "req-ask-multi"
	pv.ReqDeck.ReqDraftAnswers = nil
	pv.ReqDeck.ReqOtherSelected = nil
	pv.ReqDeck.ReqOtherText = nil
	pv.ReqDeck.ReqQuestionIdx = 0
	pv.ReqDeck.ReqMultiSelect = nil
	pv.ReqDeck.ReqDraftAnswers = map[string][]string{"q1": {"Staging", "Canary"}}
	sv.ContentSeq++
	tt.Frame()
	tt.Advance(260 * time.Millisecond)
	tt.Frame()
	writeRender(t, dir, "ag-ask-card-multi.png", tt)

	sv.PendingRequests = nil
	sv.Items = append(sv.Items, &chat.AgentRenderItem{
		ID: "u2", TurnID: "t2", Kind: "user", Completed: true, Status: "completed",
		Text: "Deploy the new build to staging first, verify the migration report, check the latency budget, compare the error rate against the previous release, then promote to production only after the canary window closes without regressions.\n\nSecond paragraph with the rollback plan and the owner list.\n\nThird paragraph with the exact verification commands and the expected output.\n\nFourth paragraph with the monitoring dashboard links.\n\nFifth paragraph with the release note draft.\n\nSixth paragraph that should stay behind the fold until expanded.",
	})
	sv.Disclosures.ExpandedUserMsgs = nil
	sv.ContentSeq++
	tt.Frame()
	tt.Advance(260 * time.Millisecond)
	tt.Frame()
	writeRender(t, dir, "ag-user-clamp.png", tt)

	sv.Disclosures.ExpandedUserMsgs = map[string]bool{"u2": true}
	sv.ContentSeq++
	tt.Frame()
	tt.Advance(260 * time.Millisecond)
	tt.Frame()
	writeRender(t, dir, "ag-user-expanded.png", tt)
}

func TestRenderAgentLabelMotion(t *testing.T) {
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		t.Skip("KONG_RENDER_DIR not set")
	}
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("Label-Motion", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Label motion", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	tt := newTester(t, a)
	tt.SetSize(1100, 780)
	tt.SetDark(true)
	a.chatCtrl().BindActivePaneToSession(sess.ID)

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "Check the deploy."},
		{
			ID: "th1", TurnID: "t1", Kind: "thought", Completed: false, Status: "running",
			SentAtMs:    tt.Now().Add(-1000 * time.Millisecond).UnixMilli(),
			ThoughtText: "Inspecting the deployment configuration and the migration order.",
		},
	}
	sv.ContentSeq++
	tt.Frame()
	wroteRoll := false
	for i := 0; i < 24 && !wroteRoll; i++ {
		tt.Advance(120 * time.Millisecond)
		tt.Frame()
		if agentLabelMorphElapsedValue() >= 70*time.Millisecond && agentLabelMorphElapsedValue() <= 240*time.Millisecond {
			writeRender(t, dir, "ag-label-roll.png", tt)
			wroteRoll = true
		}
	}
	tt.Advance(700 * time.Millisecond)
	tt.Frame()
	writeRender(t, dir, "ag-label-roll-late.png", tt)

	sv.Items[1].Completed = true
	sv.Items[1].Status = "completed"
	sv.ContentSeq++
	tt.Frame()
	tt.Advance(120 * time.Millisecond)
	tt.Frame()
	writeRender(t, dir, "ag-label-blur.png", tt)
}

func writeRender(t *testing.T, dir, name string, tt interface{ Image() *image.RGBA }) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}
