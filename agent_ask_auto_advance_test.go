package main

import (
	chat "kong/internal/ui/chat"
	"image/png"
	"kong/internal/agentproto"
	approvalsui "kong/internal/ui/chat/approvals"
	"kong/internal/ui/kit"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestAgentInlineAskAutoAdvance(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionNatural)
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("Auto-Advance", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Auto advance", "", "")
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
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "Configure the deploy."},
	}
	sv.PendingRequests = []agentproto.PendingRequest{{
		ID:        "req-auto",
		SessionID: sess.ID,
		TurnID:    "t1",
		Kind:      agentproto.PendingRequestUserInput,
		Questions: []agentproto.PendingQuestion{
			{
				ID:       "q1",
				Header:   "Target",
				Question: "Select environment",
				Options: []agentproto.PendingQuestionOption{
					{Label: "Staging"},
					{Label: "Prod"},
				},
			},
			{
				ID:       "q2",
				Header:   "Secret",
				Question: "Provide signing secret",
				IsSecret: true,
			},
		},
	}}
	sv.ContentSeq++
	tt.Frame()
	tt.Advance(260 * time.Millisecond)
	tt.Frame()

	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	if !tt.HasText("Select environment") {
		t.Fatalf("missing first question, texts=%v", tt.Texts())
	}
	r, ok := tt.Find("Staging")
	if !ok {
		t.Fatalf("missing Staging option, texts=%v", tt.Texts())
	}
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
	if pv.ReqDeck.ReqQuestionIdx != 0 {
		t.Fatalf("advanced before the 200ms cadence, idx=%d", pv.ReqDeck.ReqQuestionIdx)
	}
	tt.Advance(240 * time.Millisecond)
	tt.Frame()
	if pv.ReqDeck.ReqQuestionIdx != 1 {
		t.Fatalf("expected auto-advance to question 2, idx=%d", pv.ReqDeck.ReqQuestionIdx)
	}
	if !tt.HasText("Provide signing secret") || !tt.HasText("2 of 2") {
		t.Fatalf("expected second question, texts=%v", tt.Texts())
	}
	if !slices.Equal(pv.ReqDeck.ReqDraftAnswers["q1"], []string{"Staging"}) {
		t.Fatalf("answer lost across auto-advance: %+v", pv.ReqDeck.ReqDraftAnswers)
	}

	// The question card docks directly above the composer without a separate
	// waiting banner, and stays visible even when the transcript scrolls up.
	if tt.HasText(a.msg().AgentReqWaitingAnswer()) {
		t.Fatalf("did not expect waiting banner when question card is docked above composer, texts=%v", tt.Texts())
	}
	qRect, ok := tt.Find("Provide signing secret")
	if !ok {
		t.Fatalf("missing docked question text, texts=%v", tt.Texts())
	}
	inRect, ok := tt.Find(a.msg().AgentComposerPlaceholder())
	if !ok {
		t.Fatalf("missing composer placeholder, texts=%v", tt.Texts())
	}
	if qRect.Y+qRect.H > inRect.Y {
		t.Fatalf("expected question card docked above composer: q=%+v composer=%+v", qRect, inRect)
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err == nil {
			if f, err := os.Create(filepath.Join(dir, "ask-01-waiting-prompt.png")); err == nil {
				_ = png.Encode(f, tt.Image())
				_ = f.Close()
			}
		}
	}
	pv.Creating.PinnedBottom = false
	pv.ScrollAnchor.HoldScrollFrames = 0
	pv.Scroll.Y = 0
	tt.Frame()
	if !tt.HasText("Provide signing secret") {
		t.Fatalf("expected docked question card to stay visible when scrolled up, texts=%v", tt.Texts())
	}
}

func TestAgentUserInputMultiSelectAnswers(t *testing.T) {
	req := agentproto.PendingRequest{
		Kind: agentproto.PendingRequestUserInput,
		Questions: []agentproto.PendingQuestion{{
			ID:            "q1",
			Question:      "Which environments?",
			IsMultiSelect: true,
			Options: []agentproto.PendingQuestionOption{
				{Label: "Staging"},
				{Label: "Prod"},
			},
			IsOther: true,
		}},
	}
	pv := &chat.PaneView{
		ReqDeck: chat.PaneReqDeckInputState{
			ReqDraftAnswers:  map[string][]string{"q1": {"Staging", "Prod"}},
			ReqOtherSelected: map[string]bool{"q1": true},
			ReqOtherText:     map[string]string{"q1": "Canary"},
		},
	}
	answers := approvalsui.BuildUserInputAnswers(req, pv.ReqDeck.ApprovalDraft())
	if !slices.Equal(answers["q1"], []string{"Staging", "Prod", "Canary"}) {
		t.Fatalf("multi-select answers = %v", answers["q1"])
	}

	pv.ReqDeck.ReqMultiSelect = map[string]bool{"q1": false}
	answers = approvalsui.BuildUserInputAnswers(req, pv.ReqDeck.ApprovalDraft())
	if !slices.Equal(answers["q1"], []string{"Canary"}) {
		t.Fatalf("single-select answers = %v", answers["q1"])
	}
}
