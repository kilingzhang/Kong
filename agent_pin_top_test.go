package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	chat "kong/internal/ui/chat"
	"kong/internal/ui/kit"
)

func newPinTopTestHarness(t *testing.T) *agentTestHarness {
	t.Helper()
	return newAgentTestHarness(t, func(_ *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		switch req.Method {
		case "thread/start", "thread/resume":
			b, _ := json.Marshal(map[string]any{
				"approvalPolicy":    "on-request",
				"approvalsReviewer": "user",
				"cwd":               t.TempDir(),
				"model":             "gpt-5.4",
				"modelProvider":     "openai",
				"sandbox":           map[string]any{"type": "workspaceWrite"},
				"thread":            mockThreadPayload("thr-pintop", t.TempDir()),
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "turn/start":
			b, _ := json.Marshal(map[string]any{
				"turn": map[string]any{
					"id":     "turn-pintop",
					"status": "inProgress",
					"items":  []any{},
				},
			})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		case "turn/steer":
			b, _ := json.Marshal(map[string]any{"turnId": "turn-pintop"})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
		}
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
	})
}

func TestSendFollowUpPinsSentMessageToTopOfViewport(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newPinTopTestHarness(t)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("PinTop", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "PinTop Thread", "", "")
	if err != nil {
		t.Fatal(err)
	}
	sess2, snap2, err := h.svc.CreateSession(proj.ID, "Other Thread", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	a.chatCtrl().ApplyAgentIndex(snap2)

	tt := newTester(t, a)
	tt.SetSize(1120, 760)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	sv, pv := seedLongScrollSession(t, a, sess.ID, h.repoDir, 6)
	tt.Frame()
	tt.Frame()

	const sentPrompt = "Pin this prompt to the top"
	a.chatCtrl().SubmitAgentTurn(chat.AgentTurnSubmitRequest{
		SessionID: sess.ID,
		BlockID:   blkID,
		Prompt:    sentPrompt,
	})
	tt.Frame()
	tt.Frame()

	vp := pv.MdLayout.ChatViewportBounds
	msgRect, ok := tt.Find(sentPrompt)
	if !ok {
		t.Fatalf("expected sent message %q visible (scrollY=%.1f maxY=%.1f turnErr=%q texts=%v)", sentPrompt, pv.Scroll.Y, pv.Scroll.MaxY, sv.TurnError, tt.Texts())
	}
	if topOff := msgRect.Y - vp.Y; topOff < 8 || topOff > 36 {
		t.Fatalf("expected sent message pinned near top of viewport (8..36pt), got %.1f (msgY=%.1f vpY=%.1f scrollY=%.1f maxY=%.1f)",
			topOff, msgRect.Y, vp.Y, pv.Scroll.Y, pv.Scroll.MaxY)
	}
	if prevRect, prevOK := tt.Find("Turn 05 answer referencing sample.go and docs."); prevOK && prevRect.Y+prevRect.H > vp.Y+1 {
		t.Fatalf("expected previous turn scrolled above viewport top (vpY=%.1f, prevBottom=%.1f)", vp.Y, prevRect.Y+prevRect.H)
	}

	// Short completed reply must keep the sent message pinned at the top (no snap-back drop).
	liveAns := &chat.AgentRenderItem{
		ID: "a-pin-short", UIKey: "a-pin-short", TurnID: sv.ActiveTurnID,
		Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed",
		Text: "Short reply stays below pinned prompt.",
	}
	sv.Items = append(sv.Items, liveAns)
	sv.IndexRenderItem(liveAns)
	sv.Status = "idle"
	sv.ActiveTurnID = ""
	a.chatCtrl().SetAgentSessionStatus(sess.ID, "idle", "")
	sv.ContentSeq++
	tt.Frame()
	tt.Frame()

	msgRect, ok = tt.Find(sentPrompt)
	if !ok {
		t.Fatalf("expected sent message %q still visible after short completion", sentPrompt)
	}
	if topOff := msgRect.Y - vp.Y; topOff < 8 || topOff > 36 {
		t.Fatalf("expected sent message still pinned near top after short reply settled, got %.1f", topOff)
	}

	// A stopped turn says so right below itself, not below the empty room that keeps the message at the top.
	sv.Items = sv.Items[:len(sv.Items)-1]
	sv.Interrupted = true
	sv.ContentSeq++
	tt.Frame()
	tt.Frame()
	stopped, ok := tt.Find(a.msg().AgentTurnInterrupted())
	if !ok || stopped.Y+stopped.H > vp.Y+vp.H/2 {
		t.Fatalf("the stopped turn's notice is at %+v (found=%v) in %+v", stopped, ok, vp)
	}
	sv.Items = append(sv.Items, liveAns)
	sv.Interrupted = false
	sv.ContentSeq++

	// A warning of the engine stands in view above the composer, and the message stays where it is.
	const warning = "Model metadata not found. Defaulting to fallback metadata"
	sv.Warnings = []string{warning}
	tt.Frame()
	tt.Frame()
	tt.Frame()
	warned, ok := tt.Find(warning)
	if msg, _ := tt.Find(sentPrompt); !ok || warned.Y+warned.H > vp.Y+vp.H || msg.Y != msgRect.Y {
		t.Fatalf("the warning is at %+v (found=%v) in %+v, the message at %.1f, was %.1f", warned, ok, vp, msg.Y, msgRect.Y)
	}
	sv.Warnings = nil
	tt.Frame()
	tt.Frame()

	// Streaming > 1 viewport of output keeps the sent message pinned at the top instead of scrolling it off-screen.
	liveAns.Completed = false
	liveAns.Status = "running"
	liveAns.Text = strings.Repeat("Long streamed reply paragraph filling multiple lines below the pinned prompt.\n\n", 30)
	sv.Status = "running"
	sv.ActiveTurnID = "turn-pin-long"
	liveAns.TurnID = "turn-pin-long"
	a.chatCtrl().SetAgentSessionStatus(sess.ID, "running", "")
	sv.ContentSeq++
	for range 4 {
		tt.Advance(100 * time.Millisecond)
		tt.Frame()
	}

	msgRect, ok = tt.Find(sentPrompt)
	if !ok {
		t.Fatalf("expected sent message %q still visible at top during long reply", sentPrompt)
	}
	if topOff := msgRect.Y - vp.Y; topOff < 8 || topOff > 36 {
		t.Fatalf("expected sent message to stay pinned at top when reply exceeds viewport, got %.1f (scrollY=%.1f maxY=%.1f)",
			topOff, pv.Scroll.Y, pv.Scroll.MaxY)
	}
	if pv.Creating.PinnedBottom {
		t.Fatal("expected PinnedBottom=false while prompt remains pinned at top")
	}

	// Clicking Jump to Latest unpins top and jumps to the bottom.
	click(t, tt, "Streaming")
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	if !pv.Creating.PinnedBottom {
		t.Fatalf("expected Jump to Latest click to follow bottom (scrollY=%.1f maxY=%.1f)", pv.Scroll.Y, pv.Scroll.MaxY)
	}

	// Queuing then clicking Steer promotes the queued message into the timeline and pins it to the top.
	const secondPrompt = "Second prompt also pins to top"
	a.chatCtrl().SubmitAgentTurn(chat.AgentTurnSubmitRequest{
		SessionID: sess.ID,
		BlockID:   blkID,
		Prompt:    secondPrompt,
	})
	tt.Frame()
	click(t, tt, "Steer")
	tt.Frame()
	tt.Frame()
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "pin-top-desktop-followup", tt.Tester)
	msgRect2, ok := tt.Find(secondPrompt)
	if !ok {
		t.Fatalf("expected second prompt %q visible", secondPrompt)
	}
	if topOff := msgRect2.Y - vp.Y; topOff < 8 || topOff > 48 {
		t.Fatalf("expected second prompt pinned near top of viewport, got %.1f (vp=%+v msg=%+v scrollY=%.1f maxY=%.1f)",
			topOff, vp, msgRect2, pv.Scroll.Y, pv.Scroll.MaxY)
	}
	if prevRect, prevOK := tt.Find("Long streamed reply paragraph filling multiple lines below the pinned prompt."); prevOK && prevRect.Y+prevRect.H > vp.Y+1 {
		t.Fatalf("expected previous reply scrolled completely above viewport top (vpY=%.1f prevBottom=%.1f)", vp.Y, prevRect.Y+prevRect.H)
	}

	// Manual wheel scroll up must not snap back to the pinned prompt.
	cx, cy := vp.X+vp.W*0.5, vp.Y+vp.H*0.45
	beforeWheelY := pv.Scroll.Y
	tt.Move(cx, cy)
	tt.Wheel(cx, cy, 0, -180)
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	if pv.Scroll.Y >= beforeWheelY-10 {
		t.Fatalf("expected wheel up to scroll freely away from top pin (before=%.1f after=%.1f)", beforeWheelY, pv.Scroll.Y)
	}

	// Switching to another session clears the pin-top stage and opens at bottom.
	seedLongScrollSession(t, a, sess2.ID, h.repoDir, 10)
	a.chatCtrl().BindActivePaneToSession(sess2.ID)
	tt.Frame()
	tt.Frame()
	if !pv.Creating.PinnedBottom {
		t.Fatalf("expected switched session to open pinned at bottom (scrollY=%.1f maxY=%.1f)", pv.Scroll.Y, pv.Scroll.MaxY)
	}
}

func TestMidTurnSteerPinsSteerMessageToTopOfViewport(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newPinTopTestHarness(t)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("SteerPin", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Steer Pin Thread", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetSize(1120, 760)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	sv, pv := seedLongScrollSession(t, a, sess.ID, h.repoDir, 4)

	const firstInTurn = "First message in active turn"
	sv.Status = "running"
	sv.ActiveTurnID = "turn-active"
	sv.Items = append(sv.Items,
		&chat.AgentRenderItem{ID: "u-act", TurnID: "turn-active", Kind: "user", Completed: true, Status: "completed", Text: firstInTurn},
		&chat.AgentRenderItem{ID: "c-act", TurnID: "turn-active", Kind: "command", Completed: true, Status: "completed", Command: "pwd", Output: "/tmp", DurationMs: 900},
	)
	for _, it := range sv.Items[len(sv.Items)-2:] {
		sv.IndexRenderItem(it)
	}
	sv.ContentSeq++
	a.chatCtrl().SetAgentSessionStatus(sess.ID, "running", "")
	tt.Frame()
	tt.Frame()

	const steerPrompt = "Mid-turn steer should be pinned at top"
	a.chatCtrl().AgentSubmitOrSteerMode(blkID, steerPrompt, true)
	tt.Frame()
	tt.Frame()
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "pin-top-desktop-steer", tt.Tester)

	vp := pv.MdLayout.ChatViewportBounds
	steerRect, ok := tt.Find(steerPrompt)
	if !ok {
		t.Fatalf("expected steer message %q visible (scrollY=%.1f maxY=%.1f turnErr=%q texts=%v)", steerPrompt, pv.Scroll.Y, pv.Scroll.MaxY, sv.TurnError, tt.Texts())
	}
	if topOff := steerRect.Y - vp.Y; topOff < 8 || topOff > 36 {
		t.Fatalf("expected steer message pinned near top of viewport (8..36pt), got %.1f (steerY=%.1f vpY=%.1f scrollY=%.1f maxY=%.1f)",
			topOff, steerRect.Y, vp.Y, pv.Scroll.Y, pv.Scroll.MaxY)
	}
	if firstRect, firstOK := tt.Find(firstInTurn); firstOK && firstRect.Y+firstRect.H > vp.Y+1 {
		t.Fatalf("expected earlier user message in same turn scrolled above viewport top (vpY=%.1f, firstBottom=%.1f)", vp.Y, firstRect.Y+firstRect.H)
	}
}

func TestMobileSendFollowUpPinsSentMessageToTopOfViewport(t *testing.T) {
	a, _, _, sess, blk, _ := newMobileAdaptiveTestApp(t, false)
	a.motion = int(kit.MotionOff)
	a.prefs.Interface.Motion = int(kit.MotionOff)
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	seedLongScrollSession(t, a, sess.ID, t.TempDir(), 5)

	tt := newTester(t, a)
	tt.SetSize(390, 844)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
	tt.Frame()
	tt.Frame()

	const mobilePrompt = "Mobile pinned prompt"
	a.chatCtrl().SubmitAgentTurn(chat.AgentTurnSubmitRequest{
		SessionID: sess.ID,
		BlockID:   blk.ID,
		Prompt:    mobilePrompt,
	})
	tt.Frame()
	tt.Frame()
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "pin-top-mobile-followup", tt.Tester)

	vp := pv.MdLayout.ChatViewportBounds
	msgRect, ok := tt.Find(mobilePrompt)
	if !ok {
		t.Fatalf("expected mobile sent message %q visible", mobilePrompt)
	}
	if topOff := msgRect.Y - vp.Y; topOff < 8 || topOff > 36 {
		t.Fatalf("expected mobile sent message pinned near top of viewport (8..36pt), got %.1f (msgY=%.1f vpY=%.1f scrollY=%.1f maxY=%.1f)",
			topOff, msgRect.Y, vp.Y, pv.Scroll.Y, pv.Scroll.MaxY)
	}
}

func TestQueuedTurnDispatchedPinsMessageToTopOfViewport(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newPinTopTestHarness(t)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("QueueDispatchPin", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Queue Dispatch Thread", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetSize(1120, 760)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	seedLongScrollSession(t, a, sess.ID, h.repoDir, 5)
	tt.Frame()
	tt.Frame()

	const dispatchedPrompt = "Auto-dispatched queued turn pins to top"
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		SessionID: sess.ID,
		Type:      "queued_turn_dispatched",
		ItemID:    "qd-item-1",
		Text:      dispatchedPrompt,
	})
	tt.Frame()
	tt.Frame()

	vp := pv.MdLayout.ChatViewportBounds
	msgRect, ok := tt.Find(dispatchedPrompt)
	if !ok {
		t.Fatalf("expected dispatched queued prompt %q visible", dispatchedPrompt)
	}
	if topOff := msgRect.Y - vp.Y; topOff < 8 || topOff > 36 {
		t.Fatalf("expected dispatched queued prompt pinned near top of viewport (8..36pt), got %.1f", topOff)
	}
	if prevRect, prevOK := tt.Find("Turn 04 answer referencing sample.go and docs."); prevOK && prevRect.Y+prevRect.H > vp.Y+1 {
		t.Fatalf("expected previous turn scrolled above viewport top (vpY=%.1f, prevBottom=%.1f)", vp.Y, prevRect.Y+prevRect.H)
	}
}

// A message whose turn could not start because the project's computer did not
// answer goes back to the queue. That is no error of the chat.
func TestQueuedMessageThatWaitsAgainShowsNoError(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newPinTopTestHarness(t)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("WaitsAgain", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Waits Again Thread", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	const prompt = "Please look at the folder"
	for _, ev := range []agentproto.SessionEvent{
		{Type: "queued_turn_dispatched", ItemID: "qd-1", Text: prompt},
		{Type: "queued_turn_failed", ItemID: "qd-1", QueuedTurns: []agentproto.QueuedTurn{{ID: "q1", Prompt: prompt}}},
	} {
		ev.SessionID = sess.ID
		a.chatCtrl().ApplyAgentSessionEvent(ev)
	}
	if sv.Status != "idle" || len(sv.Sched.QueuedTurns) != 1 || sv.LookupRenderItem("", "qd-1") != nil {
		t.Fatalf("status %q, queue %+v", sv.Status, sv.Sched.QueuedTurns)
	}
}

func TestMobileOfflineOutboxPinsMessageToTopOfViewport(t *testing.T) {
	a, _, _, sess, blk, _ := newMobileAdaptiveTestApp(t, false)
	a.chatCtrl().State.StateDir = t.TempDir()
	a.motion = int(kit.MotionOff)
	a.prefs.Interface.Motion = int(kit.MotionOff)
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	seedLongScrollSession(t, a, sess.ID, t.TempDir(), 5)

	a.setTestGateway(nil)
	a.server.Connected = false
	a.server.Client = nil

	tt := newTester(t, a)
	tt.SetSize(390, 844)
	tt.SetPreferences(ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true, TextScale: 1})
	tt.Frame()
	tt.Frame()

	const offlinePrompt = "Offline outbox prompt pins to top"
	a.chatCtrl().AgentSubmitPrompt(blk.ID, offlinePrompt, false)
	for f := range 3 {
		tt.Frame()
		t.Logf("frame %d: scrollY=%.1f maxY=%.1f spacer=%.1f pinKey=%q follow=%v",
			f, pv.Scroll.Y, pv.Scroll.MaxY, pv.ScrollAnchor.PinnedTopOutboxSpacerH,
			pv.ScrollAnchor.PinnedTopStageKey, pv.ScrollAnchor.PinnedTopFollow)
	}

	vp := pv.MdLayout.ChatViewportBounds
	msgRect, ok := tt.Find(offlinePrompt)
	if !ok {
		t.Fatalf("expected offline outbox prompt %q visible", offlinePrompt)
	}
	if topOff := msgRect.Y - vp.Y; topOff < 8 || topOff > 36 {
		t.Fatalf("expected offline outbox prompt pinned near top of viewport (8..36pt), got %.1f (msgY=%.1f vpY=%.1f scrollY=%.1f maxY=%.1f spacer=%.1f)",
			topOff, msgRect.Y, vp.Y, pv.Scroll.Y, pv.Scroll.MaxY, pv.ScrollAnchor.PinnedTopOutboxSpacerH)
	}
	savePhoneSnapshotPNG(t, os.Getenv("KONG_RENDER_DIR"), "pin-top-mobile-outbox", tt.Tester)
}

// A message the provider refuses leaves its prompt and the error with Retry
// in view, not an empty page with the error below it.
func TestFailedTurnShowsItsErrorInView(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newPinTopTestHarness(t)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("FailedTurn", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Failed Turn Thread", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	tt := newTester(t, a)
	tt.SetSize(1120, 760)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	seedLongScrollSession(t, a, sess.ID, h.repoDir, 5)
	tt.Frame()
	tt.Frame()

	const prompt, failure = "Please read this picture", "unexpected status 402 Payment Required"
	for _, ev := range []agentproto.SessionEvent{
		{Type: "queued_turn_dispatched", ItemID: "qd-1", Text: prompt},
		{Type: "turn_started", TurnID: "t-failed"},
		{Type: "turn_completed", TurnID: "t-failed", Status: "failed", Error: failure},
	} {
		ev.SessionID = sess.ID
		a.chatCtrl().ApplyAgentSessionEvent(ev)
		for range 3 {
			tt.Frame()
		}
	}
	vp := pv.MdLayout.ChatViewportBounds
	msg, ok := tt.Find(prompt)
	if !ok || msg.Y < vp.Y {
		t.Fatalf("the prompt is out of view: %+v in %+v", msg, vp)
	}
	retry, ok := tt.Find(a.msg().AgentRetryAction())
	if !ok || retry.Y+retry.H > vp.Y+vp.H {
		t.Fatalf("the error is out of view: %+v in %+v, pin %q, bottom %v, y %.0f of %.0f", retry, vp, pv.ScrollAnchor.PinnedTopStageKey, pv.Creating.PinnedBottom, pv.Scroll.Y, pv.Scroll.MaxY)
	}
}
