//go:build !ios && !android

package main

import (
	chat "kong/internal/ui/chat"
	"context"
	"kong/internal/client/prefs"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/kongd"
	"kong/internal/testpreview"

	"github.com/egoist/mygo/ui"
	"github.com/kilingzhang/fake-agent-sdk-go/fakeagent"
	"kong/internal/ui/kit"
)

func testFakeModelsFull() []fakeagent.ModelInfo {
	return []fakeagent.ModelInfo{
		{
			ID:                     "fake-pro",
			Model:                  "fake-pro",
			DisplayName:            "Fake Pro",
			IsDefault:              true,
			DefaultEffort:          "medium",
			SupportedEfforts:       []string{"low", "medium", "high"},
			ContextWindows:         []string{"200k", "1m"},
			DefaultContextWindow:   "200k",
			ServiceTiers:           []string{"standard", "fast"},
			InputModalities:        []string{"text", "image"},
			SupportsThinkingToggle: true,
			SupportsUltracode:      true,
		},
	}
}

func joinedTexts(texts []string) string {
	return strings.Join(texts, " ")
}

func submitComposerPrompt(t *testing.T, a *app, tt *testpreview.Tester, prompt string) {
	t.Helper()
	rIn, ok := tt.Find(a.msg().AgentComposerPlaceholder())
	if !ok {
		t.Fatalf("missing composer input placeholder %q", a.msg().AgentComposerPlaceholder())
	}
	tt.ClickAt(rIn.X+20, rIn.Y+rIn.H/2)
	tt.Type(prompt)
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
}

func TestFakeSDKPureUIChronologicalThoughtAndSingleToolInterleaving(t *testing.T) {
	h := newFakeChatHarness(t, fakeagent.DefaultCapabilities(), testFakeModelsFull())
	h.sdk.EnqueueTurn(func(_ context.Context, ctrl *fakeagent.TurnController) {
		ctrl.EmitThoughtDelta("th-1", "Read layout tree", "Inspecting bounds")
		ctrl.CompleteThought("th-1", "Read layout tree", "Checked **layout** details", 2000)

		exitZero := int32(0)
		ctrl.EmitCommand(fakeagent.CommandEvent{
			TurnID:   ctrl.TurnID(),
			ItemID:   "cmd-1",
			Command:  "go test ./ui",
			Output:   "ok",
			ExitCode: &exitZero,
			Status:   "completed",
		})

		ctrl.EmitThoughtDelta("th-2", "Draft reply", "Composing summary")
		ctrl.CompleteThought("th-2", "Draft reply", "Ready to **respond** carefully", 3000)
		ctrl.EmitTextDelta("msg-1", "", "Implemented chronological ")
		ctrl.CompleteText("msg-1", "", "Implemented chronological timeline cleanly.")
		ctrl.Complete()
	})

	sess := h.CreateSession("Chronological Fake", fakeagent.SessionConfig{Model: "fake-pro", Effort: "medium"})
	tt := newTester(t, h.app)
	tt.SetSize(1100, 780)
	h.BindSession(tt, sess.ID)

	submitComposerPrompt(t, h.app, tt, "Check timeline order")
	select {
	case <-h.turnRPCCh:
	case <-time.After(fakeChatTestTimeout):
		t.Fatal("timed out waiting for agent.turn.start RPC")
	}
	h.WaitForTurnDone(tt)
	tt.Advance(600 * time.Millisecond)
	tt.Frame()

	tx := h.app.msg()
	workedLabel := tx.AgentWorkedFor(chat.FormatAgentWorkDuration(5000))
	if !tt.HasText(workedLabel) {
		t.Fatalf("expected collapsed turn summary %q before expanding work trace, texts=%v", workedLabel, tt.Texts())
	}
	click(t, tt, workedLabel)
	tt.Advance(250 * time.Millisecond)
	tt.Frame()

	rUser, okUser := tt.Find("Check timeline order")
	rTh1, okTh1 := tt.Find(tx.AgentThoughtFor(chat.FormatAgentWorkDuration(2000)))
	rCmd, okCmd := tt.Find("Ran go test ./ui")
	rTh2, okTh2 := tt.Find(tx.AgentThoughtFor(chat.FormatAgentWorkDuration(3000)))
	rAsst, okAsst := tt.Find("Implemented chronological timeline cleanly.")
	if !okUser || !okTh1 || !okCmd || !okTh2 || !okAsst {
		t.Fatalf("missing expected chronological items in UI (user=%v th1=%v cmd=%v th2=%v asst=%v), texts=%v",
			okUser, okTh1, okCmd, okTh2, okAsst, tt.Texts())
	}
	if !(rUser.Y < rTh1.Y && rTh1.Y < rCmd.Y && rCmd.Y < rTh2.Y && rTh2.Y < rAsst.Y) {
		t.Fatalf("expected strict vertical chronological order user<th1<cmd<th2<asst, got Y=(%.1f, %.1f, %.1f, %.1f, %.1f)",
			rUser.Y, rTh1.Y, rCmd.Y, rTh2.Y, rAsst.Y)
	}
	if strings.Count(joinedTexts(tt.Texts()), workedLabel) != 1 {
		t.Fatalf("single-tool turn must flatten chronological work items without a nested tool-group header, texts=%v", tt.Texts())
	}

	// Both completed thoughts begin collapsed.
	joinedInitial := joinedTexts(tt.Texts())
	if strings.Contains(joinedInitial, "layout") || strings.Contains(joinedInitial, "respond") {
		t.Fatalf("expected completed thoughts collapsed initially, texts=%v", tt.Texts())
	}

	// Expanding Thought 1 leaves Thought 2 collapsed.
	click(t, tt, tx.AgentThoughtFor(chat.FormatAgentWorkDuration(2000)))
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	joinedAfter1 := joinedTexts(tt.Texts())
	if !strings.Contains(joinedAfter1, "layout") || strings.Contains(joinedAfter1, "respond") {
		t.Fatalf("expanding Thought 1 should reveal only Thought 1 body, texts=%v", tt.Texts())
	}

	// Expanding Thought 2 reveals Thought 2 while Thought 1 stays open.
	click(t, tt, tx.AgentThoughtFor(chat.FormatAgentWorkDuration(3000)))
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	joinedAfter2 := joinedTexts(tt.Texts())
	if !strings.Contains(joinedAfter2, "layout") || !strings.Contains(joinedAfter2, "respond") {
		t.Fatalf("expanding Thought 2 should keep Thought 1 expanded too, texts=%v", tt.Texts())
	}

	// Collapsing Thought 1 leaves Thought 2 expanded.
	click(t, tt, tx.AgentThoughtFor(chat.FormatAgentWorkDuration(2000)))
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	joinedAfterCollapse1 := joinedTexts(tt.Texts())
	if strings.Contains(joinedAfterCollapse1, "layout") || !strings.Contains(joinedAfterCollapse1, "respond") {
		t.Fatalf("collapsing Thought 1 must preserve Thought 2 expanded state, texts=%v", tt.Texts())
	}

	recorded := h.sdk.RecordedTurns()
	if len(recorded) != 1 || recorded[0].Prompt != "Check timeline order" {
		t.Fatalf("unexpected RecordedTurns: %+v", recorded)
	}
}

func TestFakeSDKPureUIBlockingApprovalAndUserQuestionFlow(t *testing.T) {
	h := newFakeChatHarness(t, fakeagent.DefaultCapabilities(), testFakeModelsFull())

	var (
		mu     sync.Mutex
		cmdDec fakeagent.InteractionDecision
		askDec fakeagent.InteractionDecision
		cmdErr error
		askErr error
	)
	h.sdk.EnqueueTurn(func(ctx context.Context, ctrl *fakeagent.TurnController) {
		ctrl.EmitCommand(fakeagent.CommandEvent{
			TurnID:  ctrl.TurnID(),
			ItemID:  "cmd-clean",
			Command: "rm -rf build/cache",
			Status:  "running",
		})
		d1, err1 := ctrl.RequestInteraction(ctx, fakeagent.InteractionRequest{
			ID:      "req-cmd-1",
			TurnID:  ctrl.TurnID(),
			ItemID:  "cmd-clean",
			Kind:    fakeagent.InteractionCommandExecution,
			Command: "rm -rf build/cache",
			Reason:  "Clean stale cache",
		})
		mu.Lock()
		cmdDec, cmdErr = d1, err1
		mu.Unlock()
		if err1 != nil || d1.Action != "accept" {
			ctrl.Fail("command rejected")
			return
		}
		exitZero := int32(0)
		ctrl.EmitCommand(fakeagent.CommandEvent{
			TurnID:   ctrl.TurnID(),
			ItemID:   "cmd-clean",
			Command:  "rm -rf build/cache",
			Output:   "cleaned",
			ExitCode: &exitZero,
			Status:   "completed",
		})

		d2, err2 := ctrl.RequestInteraction(ctx, fakeagent.InteractionRequest{
			ID:     "req-ask-1",
			TurnID: ctrl.TurnID(),
			ItemID: "ask-1",
			Kind:   fakeagent.InteractionUserInput,
			Questions: []fakeagent.Question{
				{
					ID:       "env",
					Header:   "Target",
					Question: "Which environment should I deploy to?",
					Options: []fakeagent.QuestionOption{
						{Label: "Staging", Description: "Preview cluster"},
						{Label: "Production", Description: "Live cluster"},
					},
				},
			},
		})
		mu.Lock()
		askDec, askErr = d2, err2
		mu.Unlock()
		if err2 != nil || d2.Action != "accept" {
			ctrl.Fail("question cancelled")
			return
		}
		ctrl.CompleteText("msg-deploy", "", "Deployed cleanly to Production.")
		ctrl.Complete()
	})

	sess := h.CreateSession("Blocking Flow", fakeagent.SessionConfig{Model: "fake-pro"})
	tt := newTester(t, h.app)
	tt.SetSize(1100, 780)
	h.BindSession(tt, sess.ID)

	submitComposerPrompt(t, h.app, tt, "Deploy build")
	select {
	case <-h.turnRPCCh:
	case <-time.After(fakeChatTestTimeout):
		t.Fatal("timed out waiting for turn start RPC")
	}

	tx := h.app.msg()
	h.WaitForPendingRequest(tt)
	if !tt.HasText(tx.AgentReqAllowOnce()) || !tt.HasText("rm -rf build/cache") {
		t.Fatalf("expected command approval prompt, texts=%v", tt.Texts())
	}
	if tt.HasText("Deployed cleanly to Production.") {
		t.Fatal("turn completed before blocking command approval")
	}

	click(t, tt, tx.AgentReqAllowOnce())
	h.WaitForPendingRequest(tt)
	if !tt.HasText("Which environment should I deploy to?") || !tt.HasText("Production") {
		t.Fatalf("expected docked AskUserQuestion card, texts=%v", tt.Texts())
	}

	click(t, tt, "Production")
	tt.Frame()
	click(t, tt, tx.AgentSubmit())
	h.WaitForTurnDone(tt)
	tt.Advance(600 * time.Millisecond)
	tt.Frame()

	if !tt.HasText("Deployed cleanly to Production.") {
		t.Fatalf("expected final assistant text after interactive approval + answer, texts=%v", tt.Texts())
	}
	cardNode, okCard := tt.Find("Which environment should I deploy to?")
	ansNode, okAns := tt.Find("Deployed cleanly to Production.")
	if !okCard || !okAns {
		t.Fatalf("expected answered question card and final answer (card=%v ans=%v), texts=%v", okCard, okAns, tt.Texts())
	}
	if !(cardNode.Y < ansNode.Y) {
		t.Fatalf("expected answered question card above final answer, got cardY=%.1f ansY=%.1f", cardNode.Y, ansNode.Y)
	}
	count := 0
	for _, s := range tt.Texts() {
		if s == "Which environment should I deploy to?" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("expected exactly 1 answered question card, got %d", count)
	}

	mu.Lock()
	defer mu.Unlock()
	if cmdErr != nil || cmdDec.Action != "accept" {
		t.Fatalf("expected accept command decision, got %+v err=%v", cmdDec, cmdErr)
	}
	if askErr != nil || askDec.Action != "accept" || !slices.Contains(askDec.Answers["env"], "Production") {
		t.Fatalf("expected Production answer in AskUserQuestion decision, got %+v err=%v", askDec, askErr)
	}
}

func TestFakeSDKTimelineThoughtQuestionAnswerOrder(t *testing.T) {
	h := newFakeChatHarness(t, fakeagent.DefaultCapabilities(), testFakeModelsFull())
	h.sdk.EnqueueTurn(func(ctx context.Context, ctrl *fakeagent.TurnController) {
		ctrl.CompleteThought("th-cap", "Prepare interactive card", "Preparing capability choices.", 1000)
		dec, err := ctrl.RequestInteraction(ctx, fakeagent.InteractionRequest{
			ID:     "req-cap-1",
			TurnID: ctrl.TurnID(),
			ItemID: "ask-cap-1",
			Kind:   fakeagent.InteractionUserInput,
			Questions: []fakeagent.Question{
				{
					ID:       "preset",
					Header:   "Capability",
					Question: "Choose preset to test:",
					Options: []fakeagent.QuestionOption{
						{Label: "Full capability", Description: "All tools enabled"},
						{Label: "Basic capability", Description: "Core tools only"},
					},
				},
			},
		})
		if err != nil || dec.Action != "accept" {
			ctrl.Fail("question cancelled")
			return
		}
		ctrl.CompleteText("msg-cap", "", "Capability result applied.")
		ctrl.Complete()
	})

	sess := h.CreateSession("Thought Ask Answer Flow", fakeagent.SessionConfig{Model: "fake-pro"})
	tt := newTester(t, h.app)
	tt.SetSize(1100, 780)
	h.BindSession(tt, sess.ID)

	submitComposerPrompt(t, h.app, tt, "Continue")
	select {
	case <-h.turnRPCCh:
	case <-time.After(fakeChatTestTimeout):
		t.Fatal("timed out waiting for turn start RPC")
	}

	tx := h.app.msg()
	h.WaitForPendingRequest(tt)
	click(t, tt, "Full capability")
	tt.Frame()
	click(t, tt, tx.AgentSubmit())
	h.WaitForTurnDone(tt)
	tt.Advance(400 * time.Millisecond)
	tt.Frame()

	thoughtNode, okTh := tt.Find(tx.AgentThoughtFor(chat.FormatAgentWorkDuration(1000)))
	cardNode, okCard := tt.Find("Choose preset to test:")
	ansNode, okAns := tt.Find("Capability result applied.")
	if !okTh || !okCard || !okAns {
		t.Fatalf("missing timeline nodes (thought=%v card=%v ans=%v), texts=%v", okTh, okCard, okAns, tt.Texts())
	}
	if !(thoughtNode.Y < cardNode.Y && cardNode.Y < ansNode.Y) {
		t.Fatalf("expected thought < answered card < answer, got thoughtY=%.1f cardY=%.1f ansY=%.1f",
			thoughtNode.Y, cardNode.Y, ansNode.Y)
	}
	count := 0
	for _, s := range tt.Texts() {
		if s == "Choose preset to test:" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("expected single answered question card, got %d", count)
	}
}

func TestFakeSDKPureUICapabilityDrivenControls(t *testing.T) {
	fullCaps := fakeagent.DefaultCapabilities()
	fullModels := testFakeModelsFull()
	h := newFakeChatHarness(t, fullCaps, fullModels)

	sess := h.CreateSession("Capability Session", fakeagent.SessionConfig{
		Model:  "fake-pro",
		Effort: "medium",
	})
	tt := newTester(t, h.app)
	tt.SetSize(1100, 780)
	h.BindSession(tt, sess.ID)
	tx := h.app.msg()

	// Seed one running background task so stop-task button gating reacts to capabilities.
	sv := h.app.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status = "running"
	sv.ActiveTurnID = "t-bg"
	sv.Items = []*chat.AgentRenderItem{{
		ID: "cmd-bg-1", TurnID: "t-bg", Kind: "command",
		Command: "sleep 30", Status: "running", Background: true,
	}}
	sv.IndexRenderItem(sv.Items[0])
	h.app.invalidateAllWindows()
	tt.Frame()

	// 1. Rich capabilities: model popover shows 1M / Thinking / Ultracode / Fast;
	// slash menu shows /compact, /fast, /review; background Stop button is shown.
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentStopTaskAction()); !ok {
		t.Fatalf("expected background Stop button when SupportsStopBackgroundTask is enabled, texts=%v", tt.Texts())
	}

	blkID := h.app.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := h.app.chatCtrl().State.EnsurePaneView(blkID)
	pv.PickerUI.ModelPickerOpen = true
	tt.Frame()
	for _, want := range []string{tx.ClaudeOption1MContext(), tx.ClaudeOptionThinking(), tx.ClaudeOptionUltracode(), tx.AgentFastMode()} {
		if !tt.HasText(want) {
			t.Fatalf("expected capability toggle %q on EngineFake with full capabilities, texts=%v", want, tt.Texts())
		}
	}
	pv.PickerUI.ModelPickerOpen = false
	tt.Frame()

	rIn, _ := tt.Find(tx.AgentComposerPlaceholder())
	tt.ClickAt(rIn.X+20, rIn.Y+rIn.H/2)
	tt.Type("/")
	tt.Frame()
	for _, want := range []string{tx.AgentSlashCompactDesc(), tx.AgentSlashFastDesc(), tx.AgentSlashReviewDesc()} {
		if !tt.HasText(want) {
			t.Fatalf("expected slash item %q on EngineFake with full capabilities, texts=%v", want, tt.Texts())
		}
	}

	if err := h.Port().CompactSession(context.Background(), localServerID, sess.ID); err != nil {
		t.Fatalf("GatewayPort.CompactSession failed: %v", err)
	}
	if !slices.Contains(h.sdk.CompactedSessions(), sess.ID) {
		t.Fatalf("expected %q recorded in CompactedSessions, got %v", sess.ID, h.sdk.CompactedSessions())
	}

	// 2. Strip capabilities on EngineFake and verify UI controls follow dynamically.
	restrictedCaps := fakeagent.Capabilities{}
	restrictedModels := []fakeagent.ModelInfo{{
		ID:               "fake-basic",
		Model:            "fake-basic",
		DisplayName:      "Fake Basic",
		IsDefault:        true,
		DefaultEffort:    "medium",
		SupportedEfforts: []string{"medium"},
	}}
	h.UpdateProvider(restrictedCaps, restrictedModels)
	tt.Frame()

	if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentStopTaskAction()); ok {
		t.Fatalf("expected background Stop button hidden when SupportsStopBackgroundTask is false, texts=%v", tt.Texts())
	}
	for _, forbidden := range []string{tx.AgentSlashCompactDesc(), tx.AgentSlashFastDesc(), tx.AgentSlashReviewDesc()} {
		if tt.HasText(forbidden) {
			t.Fatalf("expected slash item %q hidden after disabling capabilities, texts=%v", forbidden, tt.Texts())
		}
	}

	pv.Draft = ""
	pv.TriggerUI.ComposerTriggerKind = ""
	pv.PickerUI.ModelPickerOpen = true
	tt.Frame()
	for _, forbidden := range []string{tx.ClaudeOption1MContext(), tx.ClaudeOptionThinking(), tx.ClaudeOptionUltracode(), tx.AgentFastMode()} {
		if tt.HasText(forbidden) {
			t.Fatalf("expected model capability pill %q hidden on basic model/caps, texts=%v", forbidden, tt.Texts())
		}
	}
}

func TestFakeSDKAgentServiceIntegrationSteerAndInterrupt(t *testing.T) {
	sdk := fakeagent.NewClient(fakeagent.ClientConfig{
		Capabilities: fakeagent.DefaultCapabilities(),
		Models:       testFakeModelsFull(),
	})

	awaitingSteer := make(chan struct{})
	steerHandled := make(chan string, 1)
	awaitingInterrupt := make(chan struct{})
	sdk.EnqueueTurn(func(ctx context.Context, ctrl *fakeagent.TurnController) {
		ctrl.EmitTextDelta("msg-t1", "", "Starting initial plan...")
		close(awaitingSteer)
		steeredIn, err := ctrl.AwaitSteer(ctx)
		if err != nil {
			ctrl.Fail(err.Error())
			return
		}
		steerHandled <- steeredIn.Prompt
		ctrl.CompleteText("msg-t1", "", "Steered to: "+steeredIn.Prompt)
		ctrl.Complete()
	})
	sdk.EnqueueTurn(func(ctx context.Context, ctrl *fakeagent.TurnController) {
		ctrl.EmitTextDelta("msg-t2", "", "Running long task...")
		close(awaitingInterrupt)
		if err := ctrl.AwaitInterrupt(ctx); err != nil {
			ctrl.CompleteInterrupted()
			return
		}
		ctrl.CompleteInterrupted()
	})

	evCh := make(chan agentproto.SessionEvent, 128)
	svc, err := agentsvc.New(agentsvc.Options{
		StateDir: t.TempDir(),
		OnSessionEvent: func(ev agentproto.SessionEvent) {
			evCh <- ev
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	dispatcher := kongd.NewInMemoryAgentDispatcher(svc)
	dispatcher.AttachFakeClient(sdk)

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.FollowUpBehavior = prefs.FollowUpBehaviorSteer
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(svc)
	if st, err := svc.ProviderStatus(context.Background(), agentproto.EngineFake, agentproto.ProviderStatusOptions{}); err == nil {
		a.chatCtrl().ApplyProviderStatusSnapshot(localServerID, st)
	}

	proj, _, err := svc.AddProject("fake-svc-proj", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Fake Steer Interrupt",
		Engine:    agentproto.EngineFake,
		Model:     "fake-pro",
	})
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetSize(1100, 780)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	waitSvcEvent := func(wantType string) {
		t.Helper()
		timer := time.NewTimer(fakeChatTestTimeout)
		defer timer.Stop()
		for {
			select {
			case ev := <-evCh:
				a.chatCtrl().ApplyAgentSessionEvent(ev)
				tt.Frame()
				if ev.Type == wantType {
					return
				}
			case <-timer.C:
				t.Fatalf("timed out waiting for %q event", wantType)
			}
		}
	}

	// 1. Start Turn 1 from UI, wait until fake session turn awaits steer, then steer from UI composer.
	submitComposerPrompt(t, a, tt, "First task")
	waitSvcEvent("turn_started")
	select {
	case <-awaitingSteer:
	case <-time.After(fakeChatTestTimeout):
		t.Fatal("timed out waiting for Turn 1 to reach AwaitSteer")
	}

	submitComposerPrompt(t, a, tt, "Pivot to Plan B")
	select {
	case gotSteer := <-steerHandled:
		if gotSteer != "Pivot to Plan B" {
			t.Fatalf("unexpected steered prompt %q", gotSteer)
		}
	case <-time.After(fakeChatTestTimeout):
		t.Fatal("timed out waiting for fake session to receive steer")
	}
	waitSvcEvent("turn_completed")
	tt.Advance(600 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("Steered to: Pivot to Plan B") {
		t.Fatalf("expected steered completion message in UI, texts=%v", tt.Texts())
	}

	// 2. Start Turn 2 from UI and interrupt it via Stop / Escape.
	submitComposerPrompt(t, a, tt, "Long task")
	waitSvcEvent("turn_started")
	select {
	case <-awaitingInterrupt:
	case <-time.After(fakeChatTestTimeout):
		t.Fatal("timed out waiting for Turn 2 to reach AwaitInterrupt")
	}
	if !tt.HasText("Stop") {
		t.Fatalf("expected Stop button while Turn 2 is running, texts=%v", tt.Texts())
	}
	click(t, tt, "Stop")
	waitSvcEvent("turn_completed")
	tt.Advance(600 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("Interrupted") {
		t.Fatalf("expected Interrupted badge after interrupting Turn 2, texts=%v", tt.Texts())
	}
}
