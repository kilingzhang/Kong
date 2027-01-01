package main

import (
	chat "kong/internal/ui/chat"

	"kong/internal/ui/kit"
	"kong/locales"
)

import (
	"context"

	"fmt"
	"image"

	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/kilingzhang/fake-agent-sdk-go/fakeagent"
	"kong/internal/agentproto"
)

func TestAgentMultiSessionSplitPaneIsolation(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("kong-repo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sessA, _, err := h.svc.CreateSession(proj.ID, "Session A", "", "")
	if err != nil {
		t.Fatal(err)
	}
	sessB, snap, err := h.svc.CreateSession(proj.ID, "Session B", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	a.executeShortcut("pane.split.right")
	panesSettle(tt)

	leftPane, rightPane := splitPaneBounds(t, tt, "Content Pane")

	tt.ClickAt(ui.Point{X: leftPane.X + 30, Y: leftPane.Y + 120})
	tt.Frame()
	click(t, tt, "Session A")

	tt.ClickAt(ui.Point{X: rightPane.X + 30, Y: rightPane.Y + 120})
	tt.Frame()
	click(t, tt, "Session B")

	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		SessionID: sessA.ID,
		TurnID:    "t1",
		ItemID:    "msg-a1",
		Type:      "item_started",
		Status:    "assistant",
	})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		SessionID: sessA.ID,
		TurnID:    "t1",
		ItemID:    "msg-a1",
		Type:      "agent_delta",
		Delta:     "Hello from Alpha only",
	})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		SessionID:  sessA.ID,
		TurnID:     "t1",
		ItemID:     "msg-a1",
		Type:       "item_completed",
		Status:     "assistant",
		Text:       "Hello from Alpha only",
		DurationMs: 400,
	})
	tt.Advance(500 * time.Millisecond)
	tt.Frame()

	rMsg, ok := tt.Find("Hello from Alpha only")
	if !ok {
		t.Fatal("expected Session A message rendered in left pane")
	}
	if rMsg.X+rMsg.W > rightPane.X {
		t.Fatalf("Session A message spilled into right pane: msg=%+v rightPane=%+v", rMsg, rightPane)
	}
	if len(a.chatCtrl().State.EnsureSessionView(sessB.ID).Items) != 0 {
		t.Fatal("Session B view unexpectedly received items from Session A")
	}
}

func TestAgentComposerShiftEnterSendAndConfirmedStop(t *testing.T) {
	var (
		mu             sync.Mutex
		turnStarts     int
		interruptCalls int
		startedCh      = make(chan struct{}, 2)
	)
	harness := newFakeAgentServiceHarness(t, fakeagent.ClientConfig{})
	harness.sdk.EnqueueTurn(func(ctx context.Context, ctrl *fakeagent.TurnController) {
		mu.Lock()
		turnStarts++
		mu.Unlock()
		startedCh <- struct{}{}
		_ = ctrl.AwaitInterrupt(ctx)
		mu.Lock()
		interruptCalls++
		mu.Unlock()
		ctrl.CompleteInterrupted()
	})

	a := newApp()
	a.prefs.Interface.Language = "en"
	harness.bindApp(t, a)
	proj, _, err := harness.svc.AddProject("cmp-proj", harness.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap := harness.createSession(t, proj.ID, "Composer Session", "", "")
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	rIn, ok := tt.Find(a.tx().AgentComposerPlaceholder())
	if !ok {
		t.Fatal("missing composer input")
	}
	tt.ClickAt(ui.Point{X: rIn.X + 20, Y: rIn.Y + rIn.H/2})
	tt.Type("line1")
	tt.Key(ui.Shift, ui.KeyEnter)
	tt.Type("line2")
	tt.Frame()

	mu.Lock()
	if turnStarts != 0 {
		t.Fatalf("Shift+Enter triggered turn start (%d)", turnStarts)
	}
	mu.Unlock()
	if got := a.chatCtrl().State.EnsurePaneView(blkID).Draft; !strings.Contains(got, "line1\nline2") {
		t.Fatalf("expected newline in draft after Shift+Enter, got %q", got)
	}

	tt.Key(0, ui.KeyEnter)
	<-startedCh
	harness.waitForEvent(t, a, tt, "turn_started")

	mu.Lock()
	if turnStarts != 1 {
		t.Fatalf("Enter did not start turn, turnStarts=%d", turnStarts)
	}
	mu.Unlock()
	if got := a.chatCtrl().State.EnsurePaneView(blkID).Draft; got != "" {
		t.Fatalf("expected cleared draft after send, got %q", got)
	}
	if !tt.HasText("Stop") {
		t.Fatal("expected Stop button while turn is running")
	}

	rIn, _ = tt.Find(a.tx().AgentComposerPlaceholder())
	tt.ClickAt(ui.Point{X: rIn.X + 20, Y: rIn.Y + rIn.H/2})
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	mu.Lock()
	escInterrupts := interruptCalls
	mu.Unlock()
	if escInterrupts != 0 {
		t.Fatalf("Escape must not interrupt a running turn, got %d", escInterrupts)
	}
	if a.chatCtrl().State.MediaModals.StopConfirm.Open {
		t.Fatal("Escape opened the Stop confirmation")
	}
	if !tt.HasText("Stop") {
		t.Fatalf("expected Stop button to remain after Escape, texts=%v", tt.Texts())
	}

	tx := a.tx()
	click(t, tt, tx.AgentStop())
	tt.Frame()
	if !tt.HasText(tx.AgentStopConfirmTitle()) {
		t.Fatalf("missing Stop confirmation after clicking Stop, texts=%v", tt.Texts())
	}
	click(t, tt, tx.AgentStopConfirmAction())
	harness.waitForEvent(t, a, tt, "turn_completed")

	mu.Lock()
	if interruptCalls != 1 {
		t.Fatalf("confirmed Stop did not invoke turn/interrupt once, got %d", interruptCalls)
	}
	mu.Unlock()
	if !tt.HasText("Interrupted") {
		t.Fatal("expected Interrupted badge after confirmed Stop")
	}
	_, hasSendBtn := tt.AccessByRole(ui.RoleButton, "Send")
	if !tt.HasText("Continue") || hasSendBtn {
		t.Fatalf("expected Continue button (not Send) on empty composer after interrupt, texts=%v", tt.Texts())
	}
	rIn, _ = tt.Find(a.tx().AgentComposerPlaceholder())
	tt.ClickAt(ui.Point{X: rIn.X + 20, Y: rIn.Y + rIn.H/2})
	tt.Type("follow up")
	tt.Frame()
	_, hasSendBtn = tt.AccessByRole(ui.RoleButton, "Send")
	if !hasSendBtn || tt.HasText("Continue") {
		t.Fatalf("expected Send button once text is entered after interrupt, texts=%v", tt.Texts())
	}
}

func TestAgentThoughtRailToggleMarkdownRevealCopyAndLiveLocaleSwitch(t *testing.T) {
	harness := newFakeAgentServiceHarness(t, fakeagent.ClientConfig{})
	harness.sdk.EnqueueTurn(func(ctx context.Context, ctrl *fakeagent.TurnController) {
		ctrl.EmitThoughtDelta("rs-1", "Checked layout bounds", "")
		ctrl.CompleteThought("rs-1", "Checked layout bounds", "", 2100)
		ctrl.EmitTextDelta("msg-1", "final_answer", "Implemented cleanly.")
		ctrl.CompleteText("msg-1", "final_answer", "Implemented cleanly.")
		ctrl.Complete()
	})

	a := newApp()
	a.prefs.Interface.Language = "en"
	harness.bindApp(t, a)
	proj, _, err := harness.svc.AddProject("ui-proj", harness.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap := harness.createSession(t, proj.ID, "Feature Talk", "", "")
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	a.agentStartTurn(sess.ID, blkID, "Please review layout", "", "")
	harness.waitForEvent(t, a, tt, "turn_completed")

	tt.Advance(600 * time.Millisecond)
	tt.Frame()

	if !tt.HasText("Thought for 2s") {
		t.Fatal("expected collapsed thought duration header")
	}
	if tt.HasText("Checked layout bounds") {
		t.Fatal("expected completed thought details collapsed by default")
	}

	click(t, tt, "Thought for 2s")
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("Checked layout bounds") {
		t.Fatal("clicking Thought toggle did not expand thought rail")
	}

	if _, hasCopy := tt.AccessByRole(ui.RoleButton, a.tx().AgentCopyMessage()); !tt.HasText("Implemented cleanly.") || !hasCopy {
		t.Fatal("expected revealed assistant message and Copy action")
	}
	click(t, tt, "Copy")
	if tt.Clipboard() != "Implemented cleanly." {
		t.Fatalf("clipboard mismatch: got %q", tt.Clipboard())
	}

	a.chatCtrl().State.EnsurePaneView(blkID).Draft = "follow-up"
	a.setLanguage("zh-Hans")
	tt.Frame()

	if !tt.HasText("已思考 2s") || !tt.HasText("发送") {
		t.Fatal("live switch to zh-Hans did not localize thought header or Send")
	}
	click(t, tt, "复制")
	if !tt.HasText("已复制") {
		t.Fatal("expected the localized Copied badge")
	}

	tt.Advance(1600 * time.Millisecond)
	if !tt.HasText("复制") || tt.HasText("已复制") {
		t.Fatal("expected Copied badge to revert to localized Copy automatically via idle timer")
	}
	if a.chatCtrl().State.EnsurePaneView(blkID).Draft != "follow-up" {
		t.Fatal("language switch discarded composer draft")
	}
}

func TestAgentModelAndEffortPopupsAndScrollLockJumpToLatest(t *testing.T) {
	harness := newFakeAgentServiceHarness(t, fakeagent.ClientConfig{
		Capabilities: fakeagent.DefaultCapabilities(),
		Models: []fakeagent.ModelInfo{
			{
				ID:               "gpt-6.1-sol",
				Model:            "gpt-6.1-sol",
				DisplayName:      "GPT-6.1-Sol",
				IsDefault:        true,
				DefaultEffort:    "low",
				SupportedEfforts: []string{"low", "medium", "high", "xhigh", "max", "ultra"},
			},
			{
				ID:               "gpt-5.4",
				Model:            "gpt-5.4",
				DisplayName:      "GPT-5.4",
				DefaultEffort:    "medium",
				SupportedEfforts: []string{"low", "medium", "high"},
			},
		},
	})
	harness.sdk.EnqueueTurn(func(ctx context.Context, ctrl *fakeagent.TurnController) {
		var sb strings.Builder
		for i := 1; i <= 48; i++ {
			fmt.Fprintf(&sb, "- Line %02d: detailed streaming verification entry to exceed viewport height.\n", i)
		}
		body := sb.String()
		ctrl.EmitTextDelta("msg-pop-1", "final_answer", body)
		ctrl.CompleteText("msg-pop-1", "final_answer", body)
		ctrl.Complete()
	})

	a := newApp()
	a.prefs.Interface.Language = "en"
	harness.bindApp(t, a)

	proj, _, err := harness.svc.AddProject("pop-proj", harness.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap := harness.createSession(t, proj.ID, "Model & Scroll", "", "")
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	meTrigger, ok := tt.AccessByRole(ui.RoleButton, "GPT-6.1-Sol · Low")
	if !ok {
		t.Fatal("expected unified model·effort trigger to display 'GPT-6.1-Sol · Low'")
	}
	sandTrigger, hasSand := tt.AccessByRole(ui.RolePopUpButton, a.tx().AgentSandboxFullAccess())
	if !hasSand || math.Abs(float64(meTrigger.Bounds.Y-sandTrigger.Bounds.Y)) > 0.5 || meTrigger.Bounds.X >= sandTrigger.Bounds.X {
		t.Fatalf("expected Model · Effort left of Sandbox on bottom strip: me=%+v sand=%+v", meTrigger.Bounds, sandTrigger.Bounds)
	}
	tt.ClickAt(ui.Point{X: meTrigger.Bounds.X + meTrigger.Bounds.W/2, Y: meTrigger.Bounds.Y + meTrigger.Bounds.H/2})
	tt.Frame()

	seenEffortLabels := map[string]int{}
	effortOpts := a.settingsCtrl().EffortSelectOptionsForEngine(a.tx(), localServerID, agentproto.EngineFake, "")
	for _, opt := range effortOpts {
		seenEffortLabels[opt.Label]++
		if seenEffortLabels[opt.Label] > 1 {
			t.Fatalf("duplicate effort option label %q in codexEffortSelectOptions", opt.Label)
		}
	}
	sliderInfo, ok := tt.AccessByRole(ui.RoleSlider, a.tx().AgentEffortGroupLabel())
	if !ok {
		t.Fatal("expected RoleSlider inside Effort popover")
	}
	for _, want := range []string{a.tx().AgentEffortFaster(), a.tx().AgentEffortSmarter(), a.tx().AgentEffortRecommended()} {
		if !tt.HasText(want) {
			t.Fatalf("missing effort slider label %q in popover, texts=%v", want, tt.Texts())
		}
	}

	highFrac := float32(2) / float32(len(effortOpts)-1)
	highX := sliderInfo.Bounds.X + chat.EffortStopInset + (sliderInfo.Bounds.W-2*chat.EffortStopInset)*highFrac
	tt.ClickAt(ui.Point{X: highX, Y: sliderInfo.Bounds.Y + sliderInfo.Bounds.H/2})
	tt.Advance(450 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("High") {
		t.Fatalf("expected active effort title 'High' after slider click, texts=%v", tt.Texts())
	}

	drillBtn, ok := tt.AccessByRole(ui.RoleButton, "Default Model")
	if !ok {
		t.Fatal("missing model drill-down button inside Effort popover")
	}
	tt.ClickAt(ui.Point{X: drillBtn.Bounds.X + drillBtn.Bounds.W/2, Y: drillBtn.Bounds.Y + drillBtn.Bounds.H/2})
	tt.Frame()
	if !tt.HasText("GPT-6.1-Sol") || !tt.HasText("GPT-5.4") {
		t.Fatal("expected discovered models inside Model list drill-down")
	}
	solOpt, ok := tt.AccessByRole(ui.RoleListItem, "GPT-6.1-Sol")
	if !ok {
		t.Fatal("missing RoleOption GPT-6.1-Sol inside Model list drill-down")
	}
	tt.ClickAt(ui.Point{X: solOpt.Bounds.X + solOpt.Bounds.W/2, Y: solOpt.Bounds.Y + solOpt.Bounds.H/2})
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	click(t, tt, a.tx().AgentComposerPlaceholder())
	tt.Type("Generate a long checklist")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	harness.waitForEvent(t, a, tt, "turn_completed")
	tt.Advance(600 * time.Millisecond)
	tt.Frame()

	turns := harness.sdk.RecordedTurns()
	if len(turns) != 1 || turns[0].Model != "gpt-6.1-sol" || turns[0].Effort != "high" {
		t.Fatalf("unexpected turn/start params: %+v", turns)
	}

	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	if pv.Scroll.MaxY() <= 40 {
		t.Fatalf("expected timeline overflow MaxY > 40, got %.1f", pv.Scroll.MaxY())
	}
	tt.Scroll(ui.Point{X: 560, Y: 260}, 0, -200)
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	if pv.Follows() && pv.Reading.Held == "" {
		t.Fatal("expected the view to stand by the question, not at the answer's end")
	}
	if !hasJumpLatest(tt, a) {
		t.Fatal("expected floating '↓ Jump to latest' pill after scrolling up")
	}
	click(t, tt, a.tx().AgentJumpToLatest())
	tt.Advance(50 * time.Millisecond)
	tt.Frame()
	tt.Advance(500 * time.Millisecond)
	tt.Frame()
	if !pv.Follows() {
		t.Fatal("clicking '↓ Jump to latest' did not re-pin bottom")
	}
}

func TestAgentTurnErrorBannerShowsRetryForFailedTurnAndRestoredDraft(t *testing.T) {
	turn1Prompt := make(chan string, 1)
	failTurn1 := make(chan struct{})
	var failOnce sync.Once
	closeFailTurn1 := func() { failOnce.Do(func() { close(failTurn1) }) }
	t.Cleanup(closeFailTurn1)
	turn2Prompt := make(chan string, 1)

	h := newFakeAgentServiceHarness(t, fakeagent.ClientConfig{})
	h.sdk.EnqueueTurn(func(ctx context.Context, ctrl *fakeagent.TurnController) {
		turn1Prompt <- ctrl.Input().Prompt
		select {
		case <-failTurn1:
			ctrl.Fail("context deadline exceeded")
		case <-ctx.Done():
			ctrl.CompleteInterrupted()
		}
	})
	h.sdk.EnqueueTurn(func(ctx context.Context, ctrl *fakeagent.TurnController) {
		turn2Prompt <- ctrl.Input().Prompt
		ctrl.Complete()
	})
	a := newApp()
	a.prefs.Interface.Language = "en"
	h.bindApp(t, a)

	proj, _, err := h.svc.AddProject("turn-err-retry-proj", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap := h.createSession(t, proj.ID, "Turn Error Retry", "", "")
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	pv := a.chatCtrl().State.EnsurePaneView(blkID)

	sv.Hydration.Hydrated = true
	sv.Status = "error"
	sv.TurnError = "context deadline exceeded"
	tt.Frame()
	if _, ok := tt.Find("Retry"); !ok {
		t.Fatal("expected Retry button on failed turn error banner")
	}
	click(t, tt, "Retry")
	if sv.TurnError != "" {
		t.Fatalf("expected Retry to clear turnError, got %q", sv.TurnError)
	}
	var p1 string
	select {
	case p1 = <-turn1Prompt:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for first Retry turn")
	}
	h.waitForEvent(t, a, tt, "turn_started")
	if p1 != a.tx().AgentContinuePrompt() {
		t.Fatalf("expected Retry on failed turn to send %q, got %q", a.tx().AgentContinuePrompt(), p1)
	}

	sv.Status = "running"
	sv.TurnError = "transient warning"
	tt.Frame()
	if _, ok := tt.Find("Retry"); ok {
		t.Fatal("did not expect Retry button while turn is actively running")
	}

	closeFailTurn1()
	h.waitForEvent(t, a, tt, "turn_completed")
	sv.Status = "error"
	sv.ActiveTurnID = ""
	sv.TurnError = "context deadline exceeded"
	a.chatCtrl().SetAgentSessionStatus(sess.ID, "error", sv.TurnError)
	pv.Draft = "retry my restored prompt"
	tt.Frame()
	if _, ok := tt.Find("Retry"); !ok {
		t.Fatal("expected Retry button when composer has restored draft")
	}
	click(t, tt, "Retry")
	if pv.Draft != "" || sv.TurnError != "" {
		t.Fatalf("expected Retry to submit draft and clear error: draft=%q turnError=%q", pv.Draft, sv.TurnError)
	}
	var p2 string
	select {
	case p2 = <-turn2Prompt:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for second Retry turn")
	}
	h.waitForEvent(t, a, tt, "turn_completed")
	if p2 != "retry my restored prompt" {
		t.Fatalf("expected Retry with restored draft to resubmit prompt, got %q", p2)
	}
}

func TestAgentDisclosuresExpandDownwardKeepingOriginFixed(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	mainPath := filepath.Join(h.repoDir, "main.go")
	if err := os.WriteFile(mainPath, []byte("package main\nfunc Add(a, b int) int { return a + b }\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionSnappy)
	a.setTestAgentService(h.svc)
	a.chatCtrl().State.ProviderStat.DaemonLoaded = true
	a.chatCtrl().State.ProviderStat.Daemon = agentproto.DaemonStatus{Running: true, CodexPath: "/opt/homebrew/bin/codex"}

	proj, _, err := h.svc.AddProject("proj-alpha", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	dirBeta := t.TempDir()
	projBeta, _, err := h.svc.AddProject("proj-beta", dirBeta)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Downward Expand", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true

	var hist strings.Builder
	hist.WriteString("Baseline history.\n\n")
	for i := 1; i <= 26; i++ {
		fmt.Fprintf(&hist, "%d. Prior message line to create timeline overflow.\n", i)
	}
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u0", TurnID: "td0", Kind: "user", Completed: true, Status: "completed", Text: "Show prior history."},
		{ID: "a0", TurnID: "td0", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", DurationMs: 500, Text: hist.String()},
		{ID: "u1", TurnID: "td1", Kind: "user", Completed: true, Status: "completed", Text: "Run checks and fix Add."},
		{ID: "th1", TurnID: "td1", Kind: "thought", Completed: true, Status: "completed", DurationMs: 2100, ThoughtText: "Checked Add implementation and test cases."},
		{ID: "cmd1", TurnID: "td1", Kind: "command", Completed: true, Status: "completed", DurationMs: 400, Command: "go test ./internal/codexsvc/...", Output: "ok  kong/internal/codexsvc 0.1s"},
		{ID: "fc1", TurnID: "td1", Kind: "file_change", Completed: true, Status: "completed", DurationMs: 300, Changes: []agentproto.FileChangeMeta{{
			Path:      mainPath,
			Kind:      "update",
			Additions: 1,
			Deletions: 1,
			Diff:      "--- a/main.go\n+++ b/main.go\n@@ -1,2 +1,2 @@\n-func Add(a, b int) int { return a - b }\n+func Add(a, b int) int { return a + b }",
		}}},
		{ID: "cmd2", TurnID: "td1", Kind: "command", Completed: true, Status: "completed", DurationMs: 200, Command: "git status --short", Output: " M main.go"},
		{ID: "a1", TurnID: "td1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", DurationMs: 1200, Text: "Fixed Add.\n\n1. Verified addition.\n2. Re-ran suite."},
	}
	sv.Disclosures.TurnDurationMs["td1"] = 3000
	sv.ContentSeq++
	tt.Frame()

	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	if !pv.Follows() || pv.Scroll.MaxY() <= 100 || pv.Scroll.Y() != pv.Scroll.MaxY() {
		t.Fatalf("expected pinned overflowing timeline: pinned=%v y=%.1f maxY=%.1f", pv.Follows(), pv.Scroll.Y(), pv.Scroll.MaxY())
	}

	traceBtn, ok := tt.AccessByRole(ui.RoleButton, "Worked for 3s · Edited 1 file · 3 steps")
	if !ok {
		t.Fatal("missing Edited 1 file · 3 steps button")
	}
	hdrBefore := traceBtn.Bounds.Y
	scrollBefore := pv.Scroll.Y()
	maxYBefore := pv.Scroll.MaxY()

	assertHeaderLockedFrames := func(label string, btnName string, origY float32, origScroll float32, frames int) {
		t.Helper()
		for i := range frames {
			tt.Advance(16 * time.Millisecond)
			tt.Frame()
			nowBtn, ok := tt.AccessByRole(ui.RoleButton, btnName)
			if !ok {
				t.Fatalf("%s frame %d: missing button %q", label, i, btnName)
			}
			if math.Abs(float64(nowBtn.Bounds.Y-origY)) > 0.5 {
				t.Fatalf("%s frame %d: header shifted vertically from %.1f to %.1f (scrollY=%.1f want %.1f)", label, i, origY, nowBtn.Bounds.Y, pv.Scroll.Y(), origScroll)
			}
			if origScroll >= 0 && math.Abs(float64(pv.Scroll.Y()-origScroll)) > 0.5 {
				t.Fatalf("%s frame %d: scroll.Y moved from %.1f to %.1f", label, i, origScroll, pv.Scroll.Y())
			}
		}
	}

	click(t, tt, "Worked for 3s · Edited 1 file · 3 steps")
	assertHeaderLockedFrames("snappy-trace-expand", "Worked for 3s · Edited 1 file · 3 steps", hdrBefore, scrollBefore, 16)
	// The disclosure hold keeps the clicked header stationary for about half a
	// second; the jump-to-latest pill fades in once that settle window ends.
	for range 90 {
		if hasJumpLatest(tt, a) {
			break
		}
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	if pv.Follows() || pv.Scroll.MaxY() <= maxYBefore+60 || !hasJumpLatest(tt, a) {
		t.Fatalf("expected downward trace expand to grow MaxY without chasing bottom: pinned=%v maxY=%.1f->%.1f", pv.Follows(), maxYBefore, pv.Scroll.MaxY())
	}

	click(t, tt, "Worked for 3s · Edited 1 file · 3 steps")
	assertHeaderLockedFrames("snappy-trace-collapse", "Worked for 3s · Edited 1 file · 3 steps", hdrBefore, scrollBefore, 16)
	if !pv.Follows() {
		t.Fatalf("expected collapse back to original scroll position to re-engage pinnedBottom: dist=%.1f", pv.Scroll.MaxY()-pv.Scroll.Y())
	}

	click(t, tt, "Worked for 3s · Edited 1 file · 3 steps")
	assertHeaderLockedFrames("reopen-trace-for-step", "Worked for 3s · Edited 1 file · 3 steps", hdrBefore, scrollBefore, 16)
	for range 90 {
		if hasJumpLatest(tt, a) {
			break
		}
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	click(t, tt, a.tx().AgentJumpToLatest())
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	if !pv.Follows() {
		t.Fatal("expected Jump to latest to re-pin bottom with expanded trace")
	}
	editBtn, ok := tt.AccessByRole(ui.RoleButton, "Edited main.go")
	if !ok {
		t.Fatal("missing Edited main.go button")
	}
	cmdBelowBtn, ok := tt.AccessByRole(ui.RoleButton, "Ran git status --short")
	if !ok {
		t.Fatal("missing sibling Ran git status --short button below Edited main.go")
	}
	stepBeforeY := editBtn.Bounds.Y
	belowInitY := cmdBelowBtn.Bounds.Y
	stepScrollBefore := pv.Scroll.Y()

	click(t, tt, "Edited main.go")
	prevBelowY := belowInitY
	for i := range 16 {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
		editNow, ok := tt.AccessByRole(ui.RoleButton, "Edited main.go")
		if !ok {
			t.Fatalf("step frame %d: missing Edited main.go", i)
		}
		if math.Abs(float64(editNow.Bounds.Y-stepBeforeY)) > 0.5 {
			t.Fatalf("step frame %d: Edited main.go header shifted from %.1f to %.1f", i, stepBeforeY, editNow.Bounds.Y)
		}
		if math.Abs(float64(pv.Scroll.Y()-stepScrollBefore)) > 0.5 {
			t.Fatalf("step frame %d: scroll.Y shifted from %.1f to %.1f", i, stepScrollBefore, pv.Scroll.Y())
		}
		belowNow, ok := tt.AccessByRole(ui.RoleButton, "Ran git status --short")
		if ok {
			if belowNow.Bounds.Y < prevBelowY-0.1 {
				t.Fatalf("step frame %d: sibling below moved upward from %.1f to %.1f", i, prevBelowY, belowNow.Bounds.Y)
			}
			prevBelowY = belowNow.Bounds.Y
		}
	}
	if prevBelowY <= belowInitY+30 {
		t.Fatalf("expected sibling below Edited main.go to be pushed down >30pt, got %.1f -> %.1f", belowInitY, prevBelowY)
	}

	click(t, tt, "Edited main.go")
	tt.Advance(260 * time.Millisecond)
	tt.Frame()
	click(t, tt, "Worked for 3s · Edited 1 file · 3 steps")
	tt.Advance(260 * time.Millisecond)
	tt.Frame()
	if hasJumpLatest(tt, a) {
		click(t, tt, a.tx().AgentJumpToLatest())
		tt.Advance(400 * time.Millisecond)
		tt.Frame()
	}

	traceBtn, _ = tt.AccessByRole(ui.RoleButton, "Worked for 3s · Edited 1 file · 3 steps")
	hdrBefore = traceBtn.Bounds.Y
	scrollBefore = pv.Scroll.Y()

	a.motion = int(kit.MotionNatural)
	click(t, tt, "Worked for 3s · Edited 1 file · 3 steps")
	assertHeaderLockedFrames("natural-trace-expand", "Worked for 3s · Edited 1 file · 3 steps", hdrBefore, scrollBefore, 25)

	click(t, tt, "Worked for 3s · Edited 1 file · 3 steps")
	tt.Advance(400 * time.Millisecond)
	tt.Frame()

	a.motion = int(kit.MotionOff)
	click(t, tt, "Worked for 3s · Edited 1 file · 3 steps")
	hdrImmediate, _ := tt.AccessByRole(ui.RoleButton, "Worked for 3s · Edited 1 file · 3 steps")
	if math.Abs(float64(hdrImmediate.Bounds.Y-hdrBefore)) > 0.5 || pv.Scroll.MaxY() <= maxYBefore+60 || pv.Follows() {
		t.Fatalf("MotionOff immediate expand failed: hdrY=%.1f want %.1f pinned=%v maxY=%.1f->%.1f", hdrImmediate.Bounds.Y, hdrBefore, pv.Follows(), maxYBefore, pv.Scroll.MaxY())
	}
	tt.Advance(2 * time.Millisecond)
	tt.Frame()
	if !hasJumpLatest(tt, a) {
		t.Fatalf("expected MotionOff idle refresh to reveal ↓ Jump to latest pill")
	}
	click(t, tt, "Worked for 3s · Edited 1 file · 3 steps")
	tt.Advance(4 * time.Millisecond)
	tt.Frame()
	if hasJumpLatest(tt, a) || !pv.Follows() {
		t.Fatalf("expected MotionOff collapse back to hide Jump pill and restore pinnedBottom (pinned=%v)", pv.Follows())
	}

	a.motion = int(kit.MotionSnappy)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	click(t, tt, "Worked for 3s · Edited 1 file · 3 steps")
	hdrReduce, _ := tt.AccessByRole(ui.RoleButton, "Worked for 3s · Edited 1 file · 3 steps")
	if math.Abs(float64(hdrReduce.Bounds.Y-hdrBefore)) > 0.5 || pv.Follows() {
		t.Fatalf("ReduceMotion expand failed: hdrY=%.1f want %.1f pinned=%v", hdrReduce.Bounds.Y, hdrBefore, pv.Follows())
	}
	tt.Advance(2 * time.Millisecond)
	tt.Frame()
	if !hasJumpLatest(tt, a) {
		t.Fatal("expected ReduceMotion idle refresh to reveal ↓ Jump to latest pill")
	}
	click(t, tt, "Worked for 3s · Edited 1 file · 3 steps")
	tt.Advance(4 * time.Millisecond)
	tt.SetPreferences(ui.Preferences{})
	tt.Frame()

	// Live history disclosure belongs to the default focused timeline.
	sv.ActiveTurnID = "td-live"
	sv.Items = append(sv.Items,
		&chat.AgentRenderItem{ID: "lr1", TurnID: "td-live", Kind: "thought", Completed: false, Status: "running", ThoughtSummary: "Inspecting live stream downward anchor"},
		&chat.AgentRenderItem{ID: "lc1", TurnID: "td-live", Kind: "command", Completed: true, Status: "completed", DurationMs: 200, Command: "git diff --stat", Output: "main.go | 2 +-"},
		&chat.AgentRenderItem{ID: "lc2", TurnID: "td-live", Kind: "command", Completed: true, Status: "completed", DurationMs: 150, Command: "git status --short", Output: " M main.go"},
		&chat.AgentRenderItem{ID: "lc3", TurnID: "td-live", Kind: "command", Completed: false, Status: "running", Command: "go vet ."},
	)
	sv.ContentSeq++
	tt.Frame()

	liveBtnName := "Running go vet . · 3 steps"
	liveBtn, ok := tt.AccessByRole(ui.RoleButton, liveBtnName)
	if !ok {
		t.Fatalf("missing active live trace button %q, access=%+v texts=%v", liveBtnName, tt.AccessAll(), tt.Texts())
	}
	liveBeforeY := liveBtn.Bounds.Y
	click(t, tt, liveBtnName)
	for range 8 {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	liveNow, ok := tt.AccessByRole(ui.RoleButton, liveBtnName)
	if !ok {
		t.Fatalf("missing live trace button after toggle")
	}

	// Expanding a focused running trace lifts the card toward the reveal inset
	// as its history opens below, so the header may move up but never down.
	if liveNow.Bounds.Y > liveBeforeY+0.5 {
		t.Fatalf("live trace header moved downward from %.1f to %.1f", liveBeforeY, liveNow.Bounds.Y)
	}

	runSess, runSnap, err := h.svc.CreateSession(projBeta.ID, "Active Build", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(runSnap)
	a.chatCtrl().SetAgentSessionStatus(runSess.ID, "running", "")
	tt.Frame()

	workingY := func() float32 {
		t.Helper()
		hdr, ok := tt.AccessByRole(ui.RoleButton, a.tx().SidebarWorkingShelf())
		if !ok {
			t.Fatal("missing Working drawer button")
		}
		return hdr.Bounds.Y
	}
	recentsY := func() float32 {
		t.Helper()
		hdr, ok := tt.Find(a.tx().SidebarRecentsShelf())
		if !ok {
			t.Fatal("missing Recents shelf header")
		}
		return hdr.Y
	}
	collapsedY, initialRecentsY := workingY(), recentsY()
	if collapsedY <= initialRecentsY {
		t.Fatal("Working must appear below Recents")
	}

	for _, opening := range []bool{true, false} {
		lastY := workingY()
		click(t, tt, a.tx().SidebarWorkingShelf())
		for i := range 20 {
			tt.Advance(16 * time.Millisecond)
			tt.Frame()
			gotY := workingY()
			if math.Abs(float64(recentsY()-initialRecentsY)) > 0.5 {
				t.Fatalf("frame %d: Working disclosure shifted Recents", i)
			}
			if opening && gotY > lastY+0.5 || !opening && gotY < lastY-0.5 {
				t.Fatalf("frame %d: Working moved in the wrong direction from %.1f to %.1f", i, lastY, gotY)
			}
			lastY = gotY
		}
		if opening && lastY >= collapsedY-20 || !opening && math.Abs(float64(lastY-collapsedY)) > 0.5 {
			t.Fatalf("unexpected Working drawer position %.1f, collapsed at %.1f", lastY, collapsedY)
		}
	}
}

func TestAgentSessionAttachmentIsolationDraftPreservationAndInterruptedHydrate(t *testing.T) {
	h := newFakeAgentServiceHarness(t, fakeagent.ClientConfig{})
	h.sdk.EnqueueTurn(func(ctx context.Context, ctrl *fakeagent.TurnController) {
		<-ctx.Done()
		ctrl.CompleteInterrupted()
	})
	a := newApp()
	a.prefs.Interface.Language = "en"
	h.bindApp(t, a)

	proj, _, err := h.svc.AddProject("IsoRepo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	s1, _ := h.createSession(t, proj.ID, "Session One", "", "")
	s2, snap := h.createSession(t, proj.ID, "Session Two", "", "")
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.Resize(1100, 760)
	win := a.wsCtrl().EnsureLayout().ActiveWindow()
	blk := a.wsCtrl().EnsureLayout().Blocks[win.FocusedBlockID]

	a.chatCtrl().SwitchBlockSession(blk, s1.ID)
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	pv.Attachments = []string{filepath.Join(h.repoDir, "note.txt")}
	tt.Frame()
	if !tt.HasText("note.txt") {
		t.Fatalf("expected attachment chip note.txt in Session 1, texts=%v", tt.Texts())
	}

	a.chatCtrl().SwitchBlockSession(blk, s2.ID)
	tt.Frame()
	if len(pv.Attachments) != 0 || tt.HasText("note.txt") {
		t.Fatalf("expected switching to Session 2 to clear Session 1 attachments, got %v", pv.Attachments)
	}

	a.chatCtrl().SwitchBlockSession(blk, s1.ID)
	tt.Frame()
	if len(pv.Attachments) != 1 || filepath.Base(pv.Attachments[0]) != "note.txt" || !tt.HasText("note.txt") {
		t.Fatalf("expected Session 1 attachment restored on switch back, got %v", pv.Attachments)
	}

	a.chatCtrl().SwitchBlockSession(blk, "")
	tt.Frame()
	if len(pv.Attachments) != 0 || tt.HasText("note.txt") {
		t.Fatalf("expected unbound draft pane to clear attachments, got %v", pv.Attachments)
	}

	createdSess, createdSnap := h.createSession(t, proj.ID, "Async Created", "", "")
	pv.Creating.CreatingSession = true
	pv.Draft = "Queued follow up text"
	tt.Frame()
	pv.Creating.CreatingSession = false
	a.bindCreatedAgentSessionAndStartTurn(proj.ID, blk.ID, "Initial message", "", "", agentproto.RuntimeModeWorkspaceWrite, "", nil, createdSess, createdSnap)
	tt.Frame()
	if pv.Draft != "Queued follow up text" {
		t.Fatalf("expected follow-up draft typed during session creation to survive bind, got %q", pv.Draft)
	}

	a.chatCtrl().ApplyAgentHydrateResult(agentproto.HydrateResult{
		Session: agentproto.Session{ID: s2.ID, ProjectID: proj.ID, Status: "interrupted"},
		Turns: []agentproto.HydrateTurn{
			{
				TurnID:     "turn-int-hyd",
				Status:     "interrupted",
				DurationMs: 4200,
				Items: []agentproto.TurnItem{
					{ID: "u-int", Kind: "user", Text: "Explain the build graph", Status: "completed"},
					{ID: "th-int", Kind: "thought", ThoughtText: "Checked go.mod targets.", Status: "completed", DurationMs: 0},
					{ID: "a-int", Kind: "assistant", Phase: "final_answer", Text: "Partial response before cancel", Status: "completed"},
				},
			},
		},
	})
	a.chatCtrl().SwitchBlockSession(blk, s2.ID)
	tt.Frame()
	if !tt.HasText("Thought for 4s") {
		t.Fatalf("expected trace duration fallback to show 'Thought for 4s', texts=%v", tt.Texts())
	}
	if !tt.HasText(a.tx().AgentTurnInterrupted()) {
		t.Fatalf("expected hydrated interrupted turn badge %q, texts=%v", a.tx().AgentTurnInterrupted(), tt.Texts())
	}

	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "item_started",
		SessionID: s1.ID,
		TurnID:    "turn-stream-int",
		ItemID:    "a-stream-int",
		Item:      &agentproto.TurnItem{ID: "a-stream-int", Kind: "assistant", Phase: "final_answer", Text: "Working on"},
	})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "item_completed",
		SessionID: s1.ID,
		TurnID:    "turn-stream-int",
		ItemID:    "a-stream-int",
		Text:      "Working on step 1...",
	})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "turn_completed",
		SessionID: s1.ID,
		TurnID:    "turn-stream-int",
		Status:    "interrupted",
	})
	a.chatCtrl().SwitchBlockSession(blk, s1.ID)
	tt.Frame()
	var intBadges int
	for _, info := range tt.AccessAll() {
		if info.Name == a.tx().AgentTurnInterrupted() {
			intBadges++
		}
	}
	if intBadges != 1 {
		t.Fatalf("expected exactly 1 inline %q badge on interrupted stream reply, got %d", a.tx().AgentTurnInterrupted(), intBadges)
	}
}

// TestCodexUserMetaStaysAboveTraceRow guards the user turn meta row (sent time /
// worked duration / copy / rollback): it belongs to the bubble and stays on its
// own line above any trace row, so long trace labels can never reach it.
func TestAgentUserMetaStaysAboveTraceRow(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Scheme = 2
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	a.chatCtrl().State.ProviderStat.DaemonLoaded = true
	a.chatCtrl().State.ProviderStat.Daemon = agentproto.DaemonStatus{
		Running:   true,
		CodexPath: "/usr/local/bin/codex",
		Account:   agentproto.AccountStatus{SignedIn: true},
	}

	proj, _, err := h.svc.AddProject("MetaRepo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Meta Session", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	a.chatCtrl().BindActivePaneToSession(sess.ID)

	tt := newTester(t, a)
	tt.Resize(1100, 760)
	tt.Frame()

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status = "running"
	sv.ActiveTurnID = "tm1"
	longCmd := "cd /Users/example/dev/codesandbox/web/src && mkdir -p /tmp/meta-row-probe && npm run build --if-present"
	sentAt := time.Now().Add(-95 * time.Second)
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "tm1", Kind: "user", Completed: true, Status: "completed", Text: "Keep fixing the remaining input differences.", SentAtMs: sentAt.UnixMilli()},
		{ID: "c1", TurnID: "tm1", Kind: "command", Completed: true, Status: "completed", DurationMs: 200, Command: "git diff --stat", Output: "main.go | 2 +-"},
		{ID: "c2", TurnID: "tm1", Kind: "command", Completed: false, Status: "running", Command: longCmd},
	}
	sv.ContentSeq++
	tt.Frame()

	findButtonContaining := func(substr string) (ui.AccessInfo, bool) {
		for _, info := range tt.AccessAll() {
			if info.Role == ui.RoleButton && strings.Contains(info.Name, substr) {
				return info, true
			}
		}
		return ui.AccessInfo{}, false
	}
	traceBtn, ok := findButtonContaining("meta-row-probe")
	if !ok {
		t.Fatalf("missing running trace header button, texts=%v", tt.Texts())
	}
	tt.MoveTo(ui.Point{X: traceBtn.Bounds.X + 14, Y: traceBtn.Bounds.Y + traceBtn.Bounds.H/2})
	tt.Frame()
	traceBtn, ok = findButtonContaining("meta-row-probe")
	if !ok {
		t.Fatal("running trace header disappeared while hovered")
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, a.tx().AgentCopyUserMessage()); !ok {
		t.Fatalf("missing user meta copy button above the trace row, texts=%v", tt.Texts())
	}
	timeLabel := sentAt.Format("15:04")
	metaTime, ok := tt.AccessByRole(ui.RoleText, timeLabel)
	if !ok {
		t.Fatalf("missing user meta sent-time %q above the trace row, texts=%v", timeLabel, tt.Texts())
	}

	meta := metaTime.Bounds
	trace := traceBtn.Bounds
	if meta.Y+meta.H > trace.Y+0.5 {
		t.Fatalf("user meta ran onto the trace header line: metaBottom=%.1f traceTop=%.1f (meta=%+v trace=%+v)",
			meta.Y+meta.H, trace.Y, meta, trace)
	}
	overlaps := meta.X < trace.X+trace.W && trace.X < meta.X+meta.W &&
		meta.Y < trace.Y+trace.H && trace.Y < meta.Y+meta.H
	if overlaps {
		t.Fatalf("user meta overlaps the trace header: meta=%+v trace=%+v", meta, trace)
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err == nil {
			if f, err := os.Create(filepath.Join(dir, "user-meta-own-line.png")); err == nil {
				_ = png.Encode(f, tt.Image())
				_ = f.Close()
			}
		}
	}
}

// TestCodexJumpLatestPillHoverStaysOpaque guards the floating ↓ Jump to latest
// chip: hovering it must keep its pill face solid so message text behind the
// capsule never shows through the label.
func TestAgentJumpLatestPillHoverStaysOpaque(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Scheme = 1
	a.prefs.Interface.Material = 0
	a.material = 0
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	a.chatCtrl().State.ProviderStat.DaemonLoaded = true
	a.chatCtrl().State.ProviderStat.Daemon = agentproto.DaemonStatus{
		Running:   true,
		CodexPath: "/usr/local/bin/codex",
		Account:   agentproto.AccountStatus{SignedIn: true},
	}

	proj, _, err := h.svc.AddProject("PillRepo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Pill Session", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	a.chatCtrl().BindActivePaneToSession(sess.ID)

	tt := newTester(t, a)
	tt.Resize(1100, 760)
	tt.SetDark(false)
	tt.Frame()

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	var body strings.Builder
	body.WriteString("Scrollable verification body.\n\n")
	for range 36 {
		body.WriteString(strings.Repeat("█", 60))
		body.WriteString("\n")
	}
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "tj1", Kind: "user", Completed: true, Status: "completed", Text: "Show long output."},
		{ID: "a1", TurnID: "tj1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", DurationMs: 900, Text: body.String()},
	}
	sv.ContentSeq++
	tt.Frame()

	tt.Scroll(ui.Point{X: 560, Y: 260}, 0, -240)
	tt.Frame()
	jp, ok := tt.AccessByRole(ui.RoleButton, a.tx().AgentJumpToLatest())
	if !ok {
		t.Fatalf("missing ↓ Jump to latest pill after scrolling up, texts=%v", tt.Texts())
	}

	minLuminance := func(img *image.RGBA, r ui.Rect) int {
		midY := int(r.Y + r.H/2)
		best := 255

		for y := midY - 3; y <= midY+3; y++ {
			for x := int(r.X) + 3; x <= int(r.X)+6; x++ {
				px := img.RGBAAt(x, y)
				if lum := (299*int(px.R) + 587*int(px.G) + 114*int(px.B)) / 1000; lum < best {
					best = lum
				}
			}
		}
		return best
	}
	rest := minLuminance(tt.Image(), jp.Bounds)
	tt.MoveTo(ui.Point{X: jp.Bounds.X + jp.Bounds.W/2, Y: jp.Bounds.Y + jp.Bounds.H/2})
	tt.Frame()
	jp, ok = tt.AccessByRole(ui.RoleButton, a.tx().AgentJumpToLatest())
	if !ok {
		t.Fatal("↓ Jump to latest pill disappeared while hovered")
	}
	hover := minLuminance(tt.Image(), jp.Bounds)
	if hover < 190 {
		t.Fatalf("jump pill face turned translucent on hover: restMinLuminance=%d hoverMinLuminance=%d", rest, hover)
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err == nil {
			if f, err := os.Create(filepath.Join(dir, "jump-pill-hover.png")); err == nil {
				_ = png.Encode(f, tt.Image())
				_ = f.Close()
			}
		}
	}
}

func (a *app) agentSidebarShelfBuckets() (working, pinned, recents, settled []agentproto.Session, anyRunning bool) {
	wf, pf, rf, _, sf, anyRunning := a.sidebarUI().ShelfFamilyBucketsFull()
	flatten := func(families []agentproto.SessionFamily) []agentproto.Session {
		var out []agentproto.Session
		for _, fam := range families {
			out = append(out, fam.Parent)
			out = append(out, fam.Children...)
		}
		return out
	}
	return flatten(wf), flatten(pf), flatten(rf), flatten(sf), anyRunning
}

func (a *app) agentApplyModelOverride(tx locales.Messages, pv *chat.PaneView, modelID string) {
	if pv == nil {
		return
	}
	pv.PickerUI.ModelOverride = modelID
	if pv.PickerUI.EffortOverride != "" {
		valid := false
		for _, opt := range a.agentEffortSelectOptions(tx, modelID) {
			if opt.Value == pv.PickerUI.EffortOverride {
				valid = true
				break
			}
		}
		if !valid {
			pv.PickerUI.EffortOverride = ""
		}
	}
}

func (a *app) agentDefaultEffortForModel(modelID string) string {
	if m, ok := a.agentModelOption(modelID); ok && strings.TrimSpace(m.DefaultReasoningEffort) != "" {
		return strings.TrimSpace(m.DefaultReasoningEffort)
	}
	return "medium"
}

func (a *app) agentEffortSelectOptions(tx locales.Messages, modelID string) []kit.SelectOption {
	efforts := []string{"low", "medium", "high", "xhigh"}
	var customLabels map[string]string
	if m, ok := a.agentModelOption(modelID); ok {
		if len(m.SupportedEfforts) > 0 {
			efforts = m.SupportedEfforts
		}
		customLabels = m.EffortLabels
	}
	seen := make(map[string]bool, len(efforts))
	out := make([]kit.SelectOption, 0, len(efforts))
	for _, raw := range efforts {
		e := strings.TrimSpace(raw)
		if e == "" || seen[e] {
			continue
		}
		seen[e] = true
		lbl := kit.AgentEffortLabel(tx, e)
		if customLabels != nil {
			if cl := strings.TrimSpace(customLabels[e]); cl != "" {
				lbl = cl
			}
		}
		out = append(out, kit.SelectOption{Value: e, Label: lbl})
	}
	return out
}

func (a *app) agentModelOption(modelID string) (agentproto.ModelOption, bool) {
	return agentproto.FindModelOption(a.chatCtrl().State.ProviderStat.Daemon.Models, modelID)
}
