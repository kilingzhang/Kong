package main

import (
	chat "kong/internal/ui/chat"
	"kong/internal/cosmos"
	"kong/internal/kongproto"
	sidebarui "kong/internal/ui/chat/sidebar"
	toolcards "kong/internal/ui/chat/toolcards"
	"kong/internal/ui/kit"
	"kong/locales"
)

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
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
	"kong/internal/testpreview"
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
	tt.Frame()

	leftPane, rightPane := splitPaneBounds(t, tt, "Content Pane")

	// Focus left pane and bind Session A; then focus right pane and bind Session B.
	tt.ClickAt(leftPane.X+30, leftPane.Y+120)
	tt.Frame()
	click(t, tt, "Session A")

	tt.ClickAt(rightPane.X+30, rightPane.Y+120)
	tt.Frame()
	click(t, tt, "Session B")

	// Emit a message event belonging exclusively to Session A.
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

func TestAgentComposerShiftEnterSendStopAndEscInterrupt(t *testing.T) {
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
	rIn, ok := tt.Find(a.msg().AgentComposerPlaceholder())
	if !ok {
		t.Fatal("missing composer input")
	}
	tt.ClickAt(rIn.X+20, rIn.Y+rIn.H/2)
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

	// Plain Enter submits and clears draft.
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

	// Re-focus composer and press Escape to interrupt the running turn.
	rIn, _ = tt.Find(a.msg().AgentComposerPlaceholder())
	tt.ClickAt(rIn.X+20, rIn.Y+rIn.H/2)
	tt.Key(0, ui.KeyEscape)
	harness.waitForEvent(t, a, tt, "turn_completed")

	mu.Lock()
	if interruptCalls != 1 {
		t.Fatalf("Escape did not invoke turn/interrupt, got %d", interruptCalls)
	}
	mu.Unlock()
	if !tt.HasText("Interrupted") {
		t.Fatal("expected Interrupted badge after Escape interrupt")
	}
	_, hasSendBtn := tt.AccessByRole(ui.RoleButton, "Send")
	if !tt.HasText("Continue") || hasSendBtn {
		t.Fatalf("expected Continue button (not Send) on empty composer after interrupt, texts=%v", tt.Texts())
	}
	rIn, _ = tt.Find(a.msg().AgentComposerPlaceholder())
	tt.ClickAt(rIn.X+20, rIn.Y+rIn.H/2)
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

	// Allow markdown stream reveal animation (90ms + 80ms) to finish completely.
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

	if _, hasCopy := tt.AccessByRole(ui.RoleButton, a.msg().AgentCopyMessage()); !tt.HasText("Implemented cleanly.") || !hasCopy {
		t.Fatal("expected revealed assistant message and Copy action")
	}
	click(t, tt, "Copy")
	if tt.Clipboard() != "Implemented cleanly." {
		t.Fatalf("clipboard mismatch: got %q", tt.Clipboard())
	}

	// Preserve non-empty composer draft and chat timeline across live EN -> ZH switch.
	a.chatCtrl().State.EnsurePaneView(blkID).Draft = "follow-up"
	a.setLanguage("zh-Hans")
	tt.Frame()

	if !tt.HasText("已思考 2s") || !tt.HasText("已复制") || !tt.HasText("发送") {
		t.Fatal("live switch to zh-Hans did not localize thought header, Copied, or Send")
	}
	// Rely strictly on idle c.After timer (no manual tt.Frame()) to revert Copied -> Copy.
	tt.Advance(1600 * time.Millisecond)
	if !tt.HasText("复制") || tt.HasText("已复制") {
		t.Fatal("expected Copied badge to revert to localized Copy automatically via idle timer")
	}
	if a.chatCtrl().State.EnsurePaneView(blkID).Draft != "follow-up" {
		t.Fatal("language switch discarded composer draft")
	}
}

func TestAgentSidebarCollapseContextMenuRenameAndArchive(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("alpha-proj", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := h.svc.CreateSession(proj.ID, "Initial Talk", "", "")
	if err != nil {
		t.Fatal(err)
	}
	sess2, snap, err := h.svc.CreateSession(proj.ID, "Sibling Talk", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	// Working starts collapsed and its rows remain visible during the close animation.
	a.chatCtrl().SetAgentSessionStatus(sess2.ID, "running", "")
	tt.Frame()
	if !tt.HasText(a.msg().SidebarWorkingShelf()) || tt.HasText("Sibling Talk") {
		t.Fatal("expected Working header with the running session hidden by default")
	}
	click(t, tt, a.msg().SidebarWorkingShelf())
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("Sibling Talk") {
		t.Fatal("expected Working to reveal the running session")
	}
	click(t, tt, a.msg().SidebarWorkingShelf())
	tt.Advance(60 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("Sibling Talk") {
		t.Fatal("expected Sibling Talk to still animate out mid-collapse")
	}
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	if tt.HasText("Sibling Talk") {
		t.Fatal("expected collapsing Working shelf to hide running session once settled")
	}
	click(t, tt, a.msg().SidebarWorkingShelf())
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("Sibling Talk") {
		t.Fatal("expected expanding Working shelf to restore running session")
	}
	a.chatCtrl().SetAgentSessionStatus(sess2.ID, "idle", "")
	tt.Frame()

	rightClickSidebarSession := func(name string) {
		t.Helper()
		for _, info := range tt.AccessAll() {
			if info.Role == ui.RoleButton && info.Name == name &&
				info.Bounds.X+info.Bounds.W <= kit.Metrics(false).SidebarWidth {
				tt.RightClickAt(info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2)
				tt.Frame()
				return
			}
		}
		t.Fatalf("missing sidebar session button %q", name)
	}

	// Right-click session -> Regenerate Title stays clickable before a Codex
	// thread exists and explains why it cannot run instead of sitting greyed out.
	rightClickSidebarSession("Initial Talk")
	if err := tt.ChooseMenuItem(a.msg().AgentRegenerateTitle()); err != nil {
		t.Fatalf("expected Regenerate Title to stay clickable without a thread, got %v", err)
	}
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	if !tt.HasText(a.msg().AgentTitleRegenBlockedNoThread()) {
		t.Fatalf("expected a toast explaining the blocked title regeneration, texts=%v", tt.Texts())
	}
	if dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR")); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, "blocked-title-toast.png"))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, tt.Image()); err != nil {
			f.Close()
			t.Fatal(err)
		}
		f.Close()
	}
	tt.CloseMenu()
	tt.Frame()
	rightClickSidebarSession("Initial Talk")
	for _, label := range tt.Menu() {
		if label == a.msg().AgentSideChatNew() {
			t.Fatalf("sidebar session menu offers side chat creation, labels=%v", tt.Menu())
		}
		if strings.Contains(label, "Placeholder") || strings.Contains(label, "placeholder") {
			t.Fatalf("session menu must not offer a project-wide title pass, labels=%v", tt.Menu())
		}
	}
	tt.CloseMenu()
	tt.Frame()

	// Blurring an unmodified title exits the editor. Blurring a changed
	// title persists it through the server.
	rightClickSidebarSession("Initial Talk")
	if err := tt.ChooseMenuItem("Rename…"); err != nil {
		t.Fatalf("ChooseMenuItem Rename… failed: %v", err)
	}
	tt.Frame()
	click(t, tt, a.msg().SidebarSearchLabel())
	if _, ok := tt.AccessByRole(ui.RoleTextField, a.msg().AgentRenamePlaceholder()); ok || !tt.HasText("Initial Talk") {
		t.Fatal("expected blur to close the unchanged editor")
	}

	rightClickSidebarSession("Initial Talk")
	if err := tt.ChooseMenuItem("Rename…"); err != nil {
		t.Fatalf("ChooseMenuItem Rename… failed on second open: %v", err)
	}
	tt.Frame()
	if inInfo, ok := tt.AccessByRole(ui.RoleTextField, a.msg().AgentRenamePlaceholder()); !ok || inInfo.Bounds.W < 40 {
		t.Fatalf("inline rename TextField too narrow or missing: ok=%v bounds=%+v", ok, inInfo.Bounds)
	}
	tt.Key(ui.Super, ui.KeyA)
	tt.Type("Refined Title")
	click(t, tt, a.msg().SidebarSearchLabel())
	h.pump(a, tt)
	if !tt.HasText("Refined Title") {
		t.Fatal("expected renamed session title in sidebar")
	}

	// Right-click session -> Archive Session removes session and resets bound pane.
	rightClickSidebarSession("Refined Title")
	if err := tt.ChooseMenuItem("Archive Session"); err != nil {
		t.Fatalf("ChooseMenuItem Archive Session failed: %v", err)
	}
	h.pump(a, tt)
	if tt.HasText("Refined Title") || !tt.HasText(a.msg().AgentEmptySessionReady()) {
		t.Fatal("expected archived session removed and pane reverted to New Session hero")
	}

	// Right-click project inside Projects popover -> Remove Project archives project and returns to Open a Project.
	click(t, tt, a.msg().SidebarProjectFilter())
	tt.Frame()
	var alphaPop ui.AccessInfo
	foundAlpha := false
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == "alpha-proj" {
			alphaPop = info
			foundAlpha = true
			break
		}
	}
	if !foundAlpha {
		t.Fatal("missing alpha-proj in Projects popover")
	}
	tt.RightClickAt(alphaPop.Bounds.X+alphaPop.Bounds.W/2, alphaPop.Bounds.Y+alphaPop.Bounds.H/2)
	tt.Frame()
	if err := tt.ChooseMenuItem("Remove Project"); err != nil {
		t.Fatalf("ChooseMenuItem Remove Project failed: %v", err)
	}
	h.pump(a, tt)
	if tt.HasText("alpha-proj") || !tt.HasText("Open a Project") {
		t.Fatal("expected removed project to disappear and pane to show Open a Project")
	}
}

func TestAgentRunningSessionHidesSettleAndArchiveAffordances(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("alpha-proj", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Streaming Talk", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt := newTester(t, a)
	tt.Frame()

	findCard := func() ui.Rect {
		t.Helper()
		rect, ok := tt.Find("Streaming Talk")
		if !ok {
			t.Fatal("missing Streaming Talk session card in sidebar")
		}
		return rect
	}
	hoverThenFindSettle := func() (ui.AccessInfo, bool) {
		t.Helper()
		rect := findCard()
		tt.Move(rect.X+rect.W/2, rect.Y+rect.H/2)
		tt.Frame()
		for _, info := range tt.AccessAll() {
			if info.Role == ui.RoleButton && info.Name == a.msg().AgentSettleSession() {
				return info, true
			}
		}
		return ui.AccessInfo{}, false
	}
	openMenu := func() map[string]bool {
		t.Helper()
		rect := findCard()
		tt.RightClickAt(rect.X+rect.W/2, rect.Y+rect.H/2)
		tt.Frame()
		labels := map[string]bool{}
		for _, lbl := range tt.Menu() {
			labels[lbl] = true
		}
		return labels
	}

	// While the turn is running the session offers no settle or archive
	// interaction: no menu items. Session rows never carry an inline Settle
	// chip; both actions live in the context menu.
	a.chatCtrl().SetAgentSessionStatus(sess.ID, "running", "")
	tt.Frame()
	if info, ok := hoverThenFindSettle(); ok {
		t.Fatalf("running session must not show an inline Settle button, got %+v", info)
	}
	labels := openMenu()
	if labels[a.msg().AgentMarkSessionUnread()] || labels[a.msg().AgentMarkSessionRead()] {
		t.Fatalf("running session context menu must not list unread actions, got %v", labels)
	}
	if labels[a.msg().AgentSettleSession()] {
		t.Fatalf("running session context menu must not list Settle Session, got %v", labels)
	}
	if labels[a.msg().AgentArchiveSession()] {
		t.Fatalf("running session context menu must not list Archive Session, got %v", labels)
	}
	tt.CloseMenu()
	tt.Frame()

	// Once the turn stops, the same affordances return (hover shows inline Settle and context menu lists Unread + Settle + Archive).
	a.chatCtrl().SetAgentSessionStatus(sess.ID, "idle", "")
	tt.Frame()
	if _, ok := hoverThenFindSettle(); !ok {
		t.Fatalf("idle session should show an inline Settle button on hover")
	}
	labels = openMenu()
	if !labels[a.msg().AgentMarkSessionUnread()] || !labels[a.msg().AgentSettleSession()] || !labels[a.msg().AgentArchiveSession()] {
		t.Fatalf("idle session context menu must list Mark as Unread, Settle, and Archive, got %v", labels)
	}
	tt.CloseMenu()
}

func TestAgentSettleActiveSessionReturnsPaneToNewSession(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("alpha-proj", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sessActive, _, err := h.svc.CreateSession(proj.ID, "Active Talk", "", "")
	if err != nil {
		t.Fatal(err)
	}
	sessBack, snap, err := h.svc.CreateSession(proj.ID, "Background Talk", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(sessActive.ID)
	tt.Frame()
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "turn_started", SessionID: sessActive.ID, TurnID: "t1"})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "item_started", SessionID: sessActive.ID, TurnID: "t1", ItemID: "u1", Status: "user", Text: "hello"})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "item_completed", SessionID: sessActive.ID, TurnID: "t1", ItemID: "a1", Status: "assistant", Text: "hi there"})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "turn_completed", SessionID: sessActive.ID, TurnID: "t1", Status: "completed"})
	tt.Frame()
	if tt.HasText(a.msg().AgentEmptySessionReady()) {
		t.Fatal("expected bound session to show its timeline, not the New Session hero")
	}

	// Settling a session that is not on screen keeps the open pane untouched.
	a.chatCtrl().AgentToggleSessionSettled(sessBack.ID)
	tt.Frame()
	blk := a.wsCtrl().EnsureLayout().Blocks[a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID]
	if blk == nil || blk.SessionID != sessActive.ID {
		t.Fatalf("settling a background session must not release the open pane, got %+v", blk)
	}

	// Settling the active session from its context menu releases the pane back
	// to the project's New Session screen.
	rowRect, ok := tt.Find("Active Talk")
	if !ok {
		t.Fatal("missing Active Talk session card")
	}
	tt.RightClickAt(rowRect.X+rowRect.W/2, rowRect.Y+rowRect.H/2)
	tt.Frame()
	if err := tt.ChooseMenuItem(a.msg().AgentSettleSession()); err != nil {
		t.Fatalf("settle active session via context menu failed: %v", err)
	}
	tt.Frame()

	if sess, ok := a.chatCtrl().AgentFindSession(sessActive.ID); !ok || sess.SettledAt == nil {
		t.Fatalf("expected active session settled, got %+v ok=%v", sess, ok)
	}
	if blk.SessionID != "" {
		t.Fatalf("expected settled pane to release its session, got %q", blk.SessionID)
	}
	if !tt.HasText(a.msg().AgentEmptySessionReady()) {
		t.Fatalf("expected content area back on New Session hero after settling, texts=%v", tt.Texts())
	}
	if proj2, ok := a.chatCtrl().AgentPaneProject(blk); !ok || proj2.ID != proj.ID {
		t.Fatalf("expected New Session pane to keep project %s, got %+v", proj.ID, proj2)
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

	// Default model has DefaultReasoningEffort "low"; unified Model · Effort trigger sits in the bottom-right strip.
	meTrigger, ok := tt.AccessByRole(ui.RoleButton, "GPT-6.1-Sol · Low")
	if !ok {
		t.Fatal("expected unified model·effort trigger to display 'GPT-6.1-Sol · Low'")
	}
	sandTrigger, hasSand := tt.AccessByRole(ui.RolePopUpButton, a.msg().AgentSandboxFullAccess())
	if !hasSand || math.Abs(float64(meTrigger.Bounds.Y-sandTrigger.Bounds.Y)) > 0.5 || meTrigger.Bounds.X >= sandTrigger.Bounds.X {
		t.Fatalf("expected Model · Effort left of Sandbox on bottom strip: me=%+v sand=%+v", meTrigger.Bounds, sandTrigger.Bounds)
	}
	tt.ClickAt(meTrigger.Bounds.X+meTrigger.Bounds.W/2, meTrigger.Bounds.Y+meTrigger.Bounds.H/2)
	tt.Frame()

	seenEffortLabels := map[string]int{}
	effortOpts := a.settingsCtrl().EffortSelectOptionsForEngine(a.msg(), localServerID, agentproto.EngineFake, "")
	for _, opt := range effortOpts {
		seenEffortLabels[opt.Label]++
		if seenEffortLabels[opt.Label] > 1 {
			t.Fatalf("duplicate effort option label %q in codexEffortSelectOptions", opt.Label)
		}
	}
	sliderInfo, ok := tt.AccessByRole(ui.RoleSlider, a.msg().AgentEffortGroupLabel())
	if !ok {
		t.Fatal("expected RoleSlider inside Effort popover")
	}
	for _, want := range []string{a.msg().AgentEffortFaster(), a.msg().AgentEffortSmarter(), a.msg().AgentEffortRecommended()} {
		if !tt.HasText(want) {
			t.Fatalf("missing effort slider label %q in popover, texts=%v", want, tt.Texts())
		}
	}

	// Click "high" stop (index 2 out of 6: low, medium, high, xhigh, max, ultra).
	highFrac := float32(2) / float32(len(effortOpts)-1)
	highX := sliderInfo.Bounds.X + chat.EffortStopInset + (sliderInfo.Bounds.W-2*chat.EffortStopInset)*highFrac
	tt.ClickAt(highX, sliderInfo.Bounds.Y+sliderInfo.Bounds.H/2)
	tt.Advance(450 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("High") {
		t.Fatalf("expected active effort title 'High' after slider click, texts=%v", tt.Texts())
	}

	// Drill down into model selection list via "Default Model" button, verify discovered models, and select GPT-6.1-Sol.
	drillBtn, ok := tt.AccessByRole(ui.RoleButton, "Default Model")
	if !ok {
		t.Fatal("missing model drill-down button inside Effort popover")
	}
	tt.ClickAt(drillBtn.Bounds.X+drillBtn.Bounds.W/2, drillBtn.Bounds.Y+drillBtn.Bounds.H/2)
	tt.Frame()
	if !tt.HasText("GPT-6.1-Sol") || !tt.HasText("GPT-5.4") {
		t.Fatal("expected discovered models inside Model list drill-down")
	}
	solOpt, ok := tt.AccessByRole(ui.RoleOption, "GPT-6.1-Sol")
	if !ok {
		t.Fatal("missing RoleOption GPT-6.1-Sol inside Model list drill-down")
	}
	tt.ClickAt(solOpt.Bounds.X+solOpt.Bounds.W/2, solOpt.Bounds.Y+solOpt.Bounds.H/2)
	tt.Advance(200 * time.Millisecond)
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	// Type prompt and press Enter to verify model + effort reach turn/start.
	click(t, tt, a.msg().AgentComposerPlaceholder())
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

	// Scroll up inside the chat timeline -> pinnedBottom unlocks -> floating Jump pill appears.
	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	if pv.Scroll.MaxY <= 40 {
		t.Fatalf("expected timeline overflow MaxY > 40, got %.1f", pv.Scroll.MaxY)
	}
	tt.Scroll(560, 260, 0, -200)
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	if pv.Creating.PinnedBottom {
		t.Fatal("expected upward scroll to disengage pinnedBottom")
	}
	if !hasJumpLatest(tt, a) {
		t.Fatal("expected floating '↓ Jump to latest' pill after scrolling up")
	}
	click(t, tt, a.msg().AgentJumpToLatest())
	tt.Advance(50 * time.Millisecond)
	tt.Frame()
	tt.Advance(500 * time.Millisecond)
	tt.Frame()
	if !pv.Creating.PinnedBottom {
		t.Fatal("clicking '↓ Jump to latest' did not re-pin bottom")
	}
}

func TestAgentStatusBannersAndNarrowGeometry(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)
	a.chatCtrl().State.ProviderStat.DaemonLoaded = true
	a.chatCtrl().State.ProviderStat.Daemon = agentproto.DaemonStatus{Running: false, CodexPath: ""}

	proj, _, err := h.svc.AddProject("banner-proj", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Banner Checks", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Truncated = true
	sv.TurnError = "rate limit reached"
	tt.Frame()

	if !tt.HasText("Codex CLI not found in PATH") ||
		!tt.HasText("Load earlier turns") ||
		!tt.HasText("rate limit reached") {
		t.Fatal("expected missing binary, truncation, and turn error banners in EN")
	}

	// Switch to auth required state + narrow 720x480 geometry + live ZH switch.
	a.chatCtrl().State.ProviderStat.Daemon.CodexPath = "/opt/homebrew/bin/codex"
	a.chatCtrl().State.ProviderStat.Daemon.Account = agentproto.AccountStatus{RequiresOpenaiAuth: true, SignedIn: false}
	tt.SetSize(720, 480)
	a.setLanguage("zh-Hans")
	tt.Frame()

	if !tt.HasText("请先登录 Codex CLI") || !tt.HasText("加载更早的轮次") {
		t.Fatal("expected localized auth banner and truncation notice in ZH")
	}
	for _, ctrl := range []string{"发送", "中"} {
		r, ok := tt.Find(ctrl)
		if !ok || r.W <= 0 || r.H <= 0 || r.X+r.W > 720 || r.Y+r.H > 480 {
			t.Fatalf("narrow 720x480 control %q clipped or missing: ok=%v bounds=%+v", ctrl, ok, r)
		}
	}
}

func TestAgentSessionHydrateLoadingRetryAndFailureBanner(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("hydrate-proj", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Hydrate States", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	a.winLifecycle.runtimeReady = true
	for i := range a.chatCtrl().State.Index.Sessions {
		if a.chatCtrl().State.Index.Sessions[i].ID == sess.ID {
			a.chatCtrl().State.Index.Sessions[i].SetActiveNativeThreadID("thr-hydrate-states")
		}
	}

	tt := newTester(t, a)
	renderDir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR"))
	writePNG := func(name string) {
		if renderDir == "" {
			return
		}
		if err := os.MkdirAll(renderDir, 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(renderDir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = false
	sv.Hydration.Hydrating = true
	tt.Frame()
	writePNG("hydrate-01-loading-en")
	if !tt.HasText("Loading conversation…") {
		t.Fatal("expected first-load loading state")
	}

	sv.Hydration.HydrateAttempt = 1
	tt.Frame()
	writePNG("hydrate-02-retrying-en")
	if !tt.HasText("Loading conversation… retrying (2/3)") {
		t.Fatal("expected retry progress in the loading state")
	}

	sv.Hydration.Hydrating = false
	sv.Hydration.HydrateError = true
	sv.TurnError = "context deadline exceeded"
	tt.Frame()
	writePNG("hydrate-03-failed-en")
	if !tt.HasText("Couldn't load this conversation. Try again, or restart Kong if it keeps failing.") {
		t.Fatal("expected friendly load-failure message")
	}
	if _, ok := tt.Find("Retry"); !ok {
		t.Fatal("expected a retry action in the failure banner")
	}

	a.setLanguage("zh-Hans")
	tt.Frame()
	writePNG("hydrate-04-failed-zh")
	if !tt.HasText("会话加载失败，请重试；如果一直失败，可以重启 Kong。") || !tt.HasText("重试") {
		t.Fatal("expected localized load-failure message and retry action")
	}
	tt.SetDark(true)
	tt.Frame()
	writePNG("hydrate-05-failed-zh-dark")
	tt.SetDark(false)
	a.setLanguage("en")
	tt.Frame()

	a.winLifecycle.runtimeReady = false
	click(t, tt, "Retry")
	if sv.Hydration.HydrateError || sv.TurnError != "" {
		t.Fatalf("retry did not clear the failure state: hydrateError=%v turnError=%q", sv.Hydration.HydrateError, sv.TurnError)
	}
}

func TestAgentHydrateFailureRetriesThenSurfacesBanner(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("hydrate-retry-proj", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Hydrate Retry", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	a.chatCtrl().State.Attached[sess.ID] = true
	timeoutErr := errors.New("context deadline exceeded")

	a.chatCtrl().AgentAttachFailed(sess.ID, true, timeoutErr)
	if sv.Hydration.HydrateAttempt != 1 || sv.Hydration.HydrateError || sv.TurnError != "" {
		t.Fatalf("first failure should schedule a retry: attempt=%d hydrateError=%v turnError=%q", sv.Hydration.HydrateAttempt, sv.Hydration.HydrateError, sv.TurnError)
	}
	a.chatCtrl().AgentAttachFailed(sess.ID, true, timeoutErr)
	if sv.Hydration.HydrateAttempt != 2 || sv.Hydration.HydrateError || sv.TurnError != "" {
		t.Fatalf("second failure should still retry: attempt=%d hydrateError=%v turnError=%q", sv.Hydration.HydrateAttempt, sv.Hydration.HydrateError, sv.TurnError)
	}
	a.chatCtrl().AgentAttachFailed(sess.ID, true, timeoutErr)
	if sv.Hydration.HydrateAttempt != chat.AgentAttachMaxAttempts || !sv.Hydration.HydrateError || sv.Hydration.Hydrating {
		t.Fatalf("last failure should surface the banner: attempt=%d hydrateError=%v hydrating=%v", sv.Hydration.HydrateAttempt, sv.Hydration.HydrateError, sv.Hydration.Hydrating)
	}
	if sv.TurnError != timeoutErr.Error() {
		t.Fatalf("expected raw timeout error kept for diagnostics, got %q", sv.TurnError)
	}
}

func TestAgentHydratedReattachFailureRetriesThenSurfacesRetryableBanner(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("reattach-retry-proj", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Reattach Retry", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	a.chatCtrl().State.Attached[sess.ID] = true

	// Transient timeout on an already-hydrated session should retry instead of
	// immediately surfacing a bare "context deadline exceeded" turn error.
	a.chatCtrl().AgentAttachFailed(sess.ID, false, context.DeadlineExceeded)
	if sv.Hydration.HydrateAttempt != 1 || sv.Hydration.HydrateError || sv.TurnError != "" || sv.Hydration.Hydrating || !a.chatCtrl().State.Attached[sess.ID] {
		t.Fatalf("first re-attach failure should retry quietly: attempt=%d hydrateError=%v turnError=%q hydrating=%v attached=%v",
			sv.Hydration.HydrateAttempt, sv.Hydration.HydrateError, sv.TurnError, sv.Hydration.Hydrating, a.chatCtrl().State.Attached[sess.ID])
	}
	a.chatCtrl().AgentAttachFailed(sess.ID, false, context.DeadlineExceeded)
	if sv.Hydration.HydrateAttempt != 2 || sv.Hydration.HydrateError || sv.TurnError != "" || !a.chatCtrl().State.Attached[sess.ID] {
		t.Fatalf("second re-attach failure should still retry: attempt=%d hydrateError=%v turnError=%q attached=%v",
			sv.Hydration.HydrateAttempt, sv.Hydration.HydrateError, sv.TurnError, a.chatCtrl().State.Attached[sess.ID])
	}
	a.chatCtrl().AgentAttachFailed(sess.ID, false, context.DeadlineExceeded)
	if sv.Hydration.HydrateAttempt != chat.AgentAttachMaxAttempts || !sv.Hydration.HydrateError || sv.Hydration.Hydrating {
		t.Fatalf("final re-attach failure should show retryable banner: attempt=%d hydrateError=%v hydrating=%v",
			sv.Hydration.HydrateAttempt, sv.Hydration.HydrateError, sv.Hydration.Hydrating)
	}
	if sv.TurnError != context.DeadlineExceeded.Error() {
		t.Fatalf("expected diagnostic detail %q, got %q", context.DeadlineExceeded.Error(), sv.TurnError)
	}

	// Permanent 404 skips retry attempts and surfaces immediately.
	sv.Hydration.HydrateAttempt = 0
	sv.Hydration.HydrateError = false
	sv.TurnError = ""
	a.chatCtrl().AgentAttachFailed(sess.ID, false, kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, "session not found"))
	if !sv.Hydration.HydrateError || sv.Hydration.HydrateAttempt != chat.AgentAttachMaxAttempts {
		t.Fatalf("permanent 404 should fail fast: attempt=%d hydrateError=%v", sv.Hydration.HydrateAttempt, sv.Hydration.HydrateError)
	}

	// Offline remote host clears attachment without polluting turnError; reconnect re-attaches.
	remoteSessID := qualifyServerEntityID("host:remote-offline", "sess-remote-1")
	rsv := a.chatCtrl().State.EnsureSessionView(remoteSessID)
	rsv.Hydration.Hydrated = true
	a.chatCtrl().State.Attached[remoteSessID] = true
	a.chatCtrl().AgentAttachFailed(remoteSessID, false, context.DeadlineExceeded)
	if a.chatCtrl().State.Attached[remoteSessID] || rsv.TurnError != "" || rsv.Hydration.HydrateError {
		t.Fatalf("offline remote attach failure should defer to host banner: attached=%v turnError=%q hydrateError=%v",
			a.chatCtrl().State.Attached[remoteSessID], rsv.TurnError, rsv.Hydration.HydrateError)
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

	// 1. Failed turn with empty composer -> Retry button resumes with Continue prompt.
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
	if p1 != a.msg().AgentContinuePrompt() {
		t.Fatalf("expected Retry on failed turn to send %q, got %q", a.msg().AgentContinuePrompt(), p1)
	}

	// 2. While running, Retry button must not appear.
	sv.Status = "running"
	sv.TurnError = "transient warning"
	tt.Frame()
	if _, ok := tt.Find("Retry"); ok {
		t.Fatal("did not expect Retry button while turn is actively running")
	}

	// 3. Failed turn start with restored composer draft -> Retry resubmits the draft.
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

func TestAgentSystemNoticesCenteredBetweenDividers(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("truncated-proj", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Truncated Session", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Truncated = true
	sv.Interrupted = true
	sv.Hydration.RetryNotice = "Reconnecting..."
	sv.Hydration.RetryAttempt = 3
	sv.Hydration.RetryMax = 5
	tt.Frame()

	notices := []string{
		a.msg().AgentHistoryLoadEarlier(),
		a.msg().AgentTurnInterrupted(),
		a.msg().AgentReconnectingProgressFmt("3", "5"),
	}
	for _, size := range [][2]int{{1100, 760}, {720, 480}} {
		tt.SetSize(size[0], size[1])
		tt.Frame()
		pane, ok := tt.Find(a.msg().ContentPaneLabel())
		if !ok {
			t.Fatalf("%dx%d: missing content pane", size[0], size[1])
		}
		for _, notice := range notices {
			label, ok := tt.Find(notice)
			if !ok {
				t.Fatalf("%dx%d: missing system notice %q", size[0], size[1], notice)
			}
			center, want := label.X+label.W/2, pane.X+pane.W/2
			if math.Abs(float64(center-want)) > 1 {
				t.Fatalf("%dx%d: system notice %q off-center: center=%.1f paneCenter=%.1f", size[0], size[1], notice, center, want)
			}
			for _, side := range []struct {
				name string
				x    float32
			}{
				{"left", label.X - 30},
				{"right", label.X + label.W + 30},
			} {
				if !systemNoticeRuleVisible(tt, side.x, label.Y+label.H/2) {
					img := tt.Image()
					px, py := int(side.x+0.5), int(label.Y+label.H/2+0.5)
					var rows []int
					for dy := -2; dy <= 2; dy++ {
						r, g, b, _ := img.At(px, py+dy).RGBA()
						rows = append(rows, int(r>>8)+int(g>>8)+int(b>>8))
					}
					t.Fatalf("%dx%d: system notice %q missing %s rule (label=%+v px=%d py=%d rows=%v)", size[0], size[1], notice, side.name, label, px, py, rows)
				}
			}
		}
	}
}

// systemNoticeRuleVisible samples the rendered frame at (x, y) and 6 DIPs
// above it, reporting whether the rule row differs from the canvas there.
func systemNoticeRuleVisible(tt *testpreview.Tester, x, y float32) bool {
	img := tt.Image()
	px, py := int(x+0.5), int(y+0.5)
	if px < 0 || py < 6 || px >= img.Bounds().Dx() || py >= img.Bounds().Dy() {
		return false
	}
	brightness := func(at int) int {
		r, g, b, _ := img.At(px, at).RGBA()
		return int(r>>8) + int(g>>8) + int(b>>8)
	}
	bg := brightness(py - 6)
	for at := py - 1; at <= py+1; at++ {
		diff := brightness(at) - bg
		if diff < 0 {
			diff = -diff
		}
		if diff > 20 {
			return true
		}
	}
	return false
}

// TestCodexRenderArtifacts saves software-rendered PNG snapshots when KONG_RENDER_DIR
// is set for headless visual layout and typography auditing.
func TestAgentRenderArtifacts(t *testing.T) {
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		t.Skip("KONG_RENDER_DIR not set")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	save := func(tt *testpreview.Tester, name string) {
		t.Helper()
		tt.Frame()
		f, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Empty project workspace in Dark mode & Light mode empty session.
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Scheme = 2
	a.setTestAgentService(h.svc)
	a.chatCtrl().State.ProviderStat.DaemonLoaded = true
	a.chatCtrl().State.ProviderStat.Daemon = agentproto.DaemonStatus{
		Running:   true,
		CodexPath: "/usr/local/bin/codex",
		Account:   agentproto.AccountStatus{SignedIn: true},
		Models: []agentproto.ModelOption{
			{
				ID:                     "gpt-6.1-sol",
				Model:                  "gpt-6.1-sol",
				DisplayName:            "GPT-6.1-Sol",
				IsDefault:              true,
				DefaultReasoningEffort: "low",
				SupportedEfforts:       []string{"low", "medium", "high", "xhigh", "max", "ultra"},
			},
		},
	}

	tt := newTester(t, a)
	tt.SetSize(1024, 680)
	tt.SetDark(true)
	save(tt, "01-empty-project-dark")

	if err := os.MkdirAll(filepath.Join(h.repoDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.repoDir, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	proj, snap, err := h.svc.AddProject("Kong-QA", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	a.chatCtrl().State.CosmosSeedOverride = 42
	a.material = 0
	a.prefs.Interface.Material = 0
	a.prefs.Interface.Scheme = 1
	tt.SetDark(false)
	save(tt, "02-new-session-light-glass")

	a.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	save(tt, "02b-new-session-dark-glass")
	tt.Advance(3500 * time.Millisecond)
	save(tt, "02d-new-session-dark-glass-swim")

	a.material = 1
	a.prefs.Interface.Material = 1
	a.prefs.Interface.Scheme = 1
	tt.SetDark(false)
	a.setLanguage("zh-Hans")
	tt.SetSize(720, 480)
	save(tt, "02c-new-session-zh-classic-narrow")
	a.chatCtrl().State.CosmosSeedOverride = 0

	a.setLanguage("en")
	a.material = 0
	a.prefs.Interface.Material = 0
	tt.SetSize(1024, 680)

	// 2. Active session: live thought streaming + completed thought rail expanded + effort popup.
	sess, snap, err := h.svc.CreateSession(proj.ID, "Refactor scroll & composer", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	a.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.EnsurePaneView(blkID)

	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "turn_started", SessionID: sess.ID, TurnID: "t1"})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "item_started", SessionID: sess.ID, TurnID: "t1", ItemID: "u1", Status: "user", Text: "Inspect main.go and explain how the smart scroll-lock works."})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "item_started", SessionID: sess.ID, TurnID: "t1", ItemID: "r1", Status: "thought"})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "reasoning_summary_delta", SessionID: sess.ID, TurnID: "t1", ItemID: "r1", Delta: "Reading codex_ui.go scroll bounds and TrackScroll interaction"})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "item_started", SessionID: sess.ID, TurnID: "t1", ItemID: "a1", Status: "assistant"})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "agent_delta", SessionID: sess.ID, TurnID: "t1", ItemID: "a1", Delta: "Smart Scroll-Lock checks whether the viewport is pinned near the bottom edge:\n\n- Stays pinned during streaming while scrolling follows `MaxY`."})
	tt.Frame()
	tt.Advance(350 * time.Millisecond)
	save(tt, "03-streaming-live-dark")

	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "item_completed", SessionID: sess.ID, TurnID: "t1", ItemID: "r1", Status: "thought", DurationMs: 2400, ThoughtSummary: "Reading codex_ui.go scroll bounds", ThoughtText: "Checked renderCodexChatBlock and verified pinnedBottom threshold at 28pt with re-pin at 12pt."})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type: "item_completed", SessionID: sess.ID, TurnID: "t1", ItemID: "a1", Status: "assistant", DurationMs: 3200,
		Text: "Smart Scroll-Lock tracks `pv.scroll.MaxY - pv.scroll.Y` inside `renderCodexChatBlock`:\n\n```go\nif pv.pinnedBottom && distFromBottom > 28 {\n    pv.pinnedBottom = false\n}\n```\n\n1. When you scroll up more than `28pt`, auto-follow unlocks.\n2. Clicking **↓ Jump to latest** smoothly glides back to the end.",
	})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "turn_completed", SessionID: sess.ID, TurnID: "t1", Status: "completed"})
	tt.Advance(600 * time.Millisecond)
	tt.Frame()
	click(t, tt, "Thought for 2s")
	tt.Advance(250 * time.Millisecond)
	save(tt, "04-completed-thought-expanded-dark")

	// Open unified Model · Effort popup to audit popup contrast, spacing, and deduped options.
	effortBtn, ok := tt.AccessByRole(ui.RoleButton, "Default Model · Low")
	if !ok {
		t.Fatal("missing Default Model · Low popup trigger in render test")
	}
	tt.ClickAt(effortBtn.Bounds.X+effortBtn.Bounds.W/2, effortBtn.Bounds.Y+effortBtn.Bounds.H/2)
	save(tt, "05-effort-popup-open-dark")
	tt.Key(0, ui.KeyEscape)

	// Long overflow content scrolled up to inspect floating Jump to latest pill.
	var longBuf strings.Builder
	longBuf.WriteString("Longer multi-section output to verify vertical scrolling and the floating Jump pill:\n\n")
	for i := 1; i <= 36; i++ {
		fmt.Fprintf(&longBuf, "%d. Verification row covering Markdown list spacing and scroll bounds.\n", i)
	}
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "turn_started", SessionID: sess.ID, TurnID: "t2"})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "item_started", SessionID: sess.ID, TurnID: "t2", ItemID: "u2", Status: "user", Text: "Show a long numbered checklist so I can test scroll lock."})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "item_started", SessionID: sess.ID, TurnID: "t2", ItemID: "a2", Status: "assistant"})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "item_completed", SessionID: sess.ID, TurnID: "t2", ItemID: "a2", Status: "assistant", DurationMs: 1800, Text: longBuf.String()})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "turn_completed", SessionID: sess.ID, TurnID: "t2", Status: "completed"})
	tt.Advance(600 * time.Millisecond)
	tt.Frame()
	tt.Scroll(560, 260, 0, -240)
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	save(tt, "06-scroll-jump-to-latest-dark")
	pv.Creating.PinnedBottom = true

	// Split panes in Light Classic + zh-Hans with second active session.
	sess2, snap, err := h.svc.CreateSession(proj.ID, "多窗口分屏对话", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	a.executeShortcut("pane.split.right")
	tt.Frame()
	a.chatCtrl().BindActivePaneToSession(sess2.ID)
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "item_started", SessionID: sess2.ID, TurnID: "t3", ItemID: "u3", Status: "user", Text: "右侧分屏独立会话测试"})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "item_completed", SessionID: sess2.ID, TurnID: "t3", ItemID: "a3", Status: "assistant", DurationMs: 1100, Text: "左右分屏各自持有独立的流式状态、滚动位置与输入草稿。"})
	a.prefs.Interface.Scheme = 1
	a.material = 1
	tt.SetDark(false)
	a.setLanguage("zh-Hans")
	tt.Move(16, 16)
	tt.Advance(600 * time.Millisecond)
	save(tt, "07-split-panes-zh-light-classic")

	// Narrow 720x480 layout with active Chinese session + draft.
	_ = sv
	a.material = 0
	tt.SetSize(720, 480)
	tt.Move(16, 16)
	save(tt, "08-narrow-720x480-zh")

	// Expanded M1 unified micro-trace rail in Dark Glass + English with command output & colored diff.
	if win := a.wsCtrl().EnsureLayout().ActiveWindow(); win != nil && win.FocusedBlockID != "" {
		a.wsCtrl().EnsureLayout().CloseBlock(win.FocusedBlockID)
	}
	sess3, snap, err := h.svc.CreateSession(proj.ID, "Unified Trace M1", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	a.chatCtrl().BindActivePaneToSession(sess3.ID)
	a.prefs.Interface.Scheme = 2
	a.material = 0
	tt.SetDark(true)
	a.setLanguage("en")
	tt.SetSize(1100, 760)
	tt.Move(16, 16)
	sv3 := a.chatCtrl().State.EnsureSessionView(sess3.ID)
	exitZero := int32(0)
	sv3.Items = []*chat.AgentRenderItem{
		{
			ID: "u4", TurnID: "t4", Kind: "user", Completed: true, Status: "completed",
			Text: "Inspect codex_ui.go trace grouping and wire up the unified micro-trace rail.",
		},
		{
			ID: "r4", TurnID: "t4", Kind: "thought", Completed: true, Status: "completed", DurationMs: 1200,
		},
		{
			ID: "c4", TurnID: "t4", Kind: "assistant", Phase: "commentary", Completed: true, Status: "completed", DurationMs: 400,
			Text: "Inspecting scroll pinning and applying bounded preview lines in codex_ui.go.",
		},
		{
			ID: "cmd4r", TurnID: "t4", Kind: "command", Completed: true, Status: "completed", DurationMs: 300,
			Command: "sed -n '1,6p' codex_ui.go",
			Actions: []agentproto.CommandActionMeta{{Kind: "read", Path: filepath.Join(h.repoDir, "codex_ui.go"), Name: "codex_ui.go"}},
			Output:  "1: package main\n2: import (\n3: \t\"path/filepath\"\n4: )",
		},
		{
			ID: "fc4", TurnID: "t4", Kind: "file_change", Completed: true, Status: "completed", DurationMs: 500,
			Changes: []agentproto.FileChangeMeta{{
				Path: filepath.Join(h.repoDir, "codex_ui.go"), Kind: "update", Additions: 2, Deletions: 1,
				Diff: "--- a/codex_ui.go\n+++ b/codex_ui.go\n@@ -356,3 +356,4 @@\n-\ta.renderCodexThoughtItem(c, p, tx, sv, item)\n+\ta.renderCodexTurnTrace(c, p, tx, sv, proj.RootPath, traceKey, seg)\n+\t// Unified micro-trace rail",
			}},
		},
		{
			ID: "cmd4t", TurnID: "t4", Kind: "command", Completed: true, Status: "completed", DurationMs: 1400,
			ExitCode: &exitZero,
			Command:  "go test ./internal/codexsvc/...",
			Output:   "ok  \tkong/internal/codexsvc\t0.18s",
		},
		{
			ID: "a4", TurnID: "t4", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", DurationMs: 3800,
			Text: "Unified the turn micro-trace so commentary and tool calls stay calm inside a single disclosure rail.",
		},
	}
	sv3.Disclosures.TurnDurationMs["t4"] = 3800
	sv3.Disclosures.ExpandedThoughts["t4"] = true
	sv3.Disclosures.ExpandedTools["cmd4r"] = true
	sv3.Disclosures.ExpandedTools["fc4"] = true
	sv3.ContentSeq++
	tt.Frame()
	tt.Advance(600 * time.Millisecond)
	tt.Frame()
	save(tt, "09-tool-trace-expanded-dark")

	// 10. Glass Dark Markdown commentary + long command truncation + $ cmd divider inside expanded trace.
	exitTwo := int32(2)
	longCmd := "go test -v -count=1 -run TestVeryLongCommandTruncationBehaviorAcrossNarrowAndWideSplitLayouts ./internal/codexsvc/... ./internal/kongd/... -- --verbose=true --timeout=30s --extra-flag=codex-m1-polish"
	sv3.Disclosures.ExpandedThoughts["t4"] = false
	sv3.Items = append(sv3.Items,
		&chat.AgentRenderItem{
			ID: "u5", TurnID: "t5", Kind: "user", Completed: true, Status: "completed",
			Text: "Verify Markdown rendering inside trace rail and long command overflow clamping.",
		},
		&chat.AgentRenderItem{
			ID: "c5", TurnID: "t5", Kind: "assistant", Phase: "commentary", Completed: true, Status: "completed", DurationMs: 900,
			Text: "**Setting temporary cache**\n\n1. Inspect `trace-step-toggle` width bounds\n2. Verify `$ cmd` divider and clean Markdown",
		},
		&chat.AgentRenderItem{
			ID: "cmd5", TurnID: "t5", Kind: "command", Completed: true, Status: "failed", DurationMs: 1800,
			ExitCode: &exitTwo,
			Command:  longCmd,
			Output:   "--- FAIL: TestVeryLongCommandTruncationBehavior\n    overflow_test.go:42: clamped cleanly inside 700pt column",
		},
		&chat.AgentRenderItem{
			ID: "a5", TurnID: "t5", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", DurationMs: 2700,
			Text: "Markdown inside trace rails and long command headers now stay strictly inside the column.",
		},
	)
	sv3.Disclosures.TurnDurationMs["t5"] = 2700
	sv3.Disclosures.ExpandedThoughts["t5"] = true
	sv3.Disclosures.ExpandedTools["cmd5"] = true
	sv3.ContentSeq++
	a.material = 1
	tt.SetDark(true)
	tt.SetSize(1100, 760)
	tt.Move(16, 16)
	tt.Frame()
	tt.Advance(600 * time.Millisecond)
	tt.Frame()
	save(tt, "10-long-cmd-markdown-trace-dark")

	// 11. History truncation and interrupted hints centered between hairlines.
	sv3.Truncated = true
	sv3.Interrupted = true
	sv3.ContentSeq++
	tt.Frame()
	tt.Scroll(560, 260, 0, -4000)
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	save(tt, "11-history-truncated-divider-dark")
	tt.Scroll(560, 260, 0, 4000)
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	save(tt, "11b-interrupted-divider-dark")

	a.prefs.Interface.Scheme = 1
	a.material = 1
	tt.SetDark(false)
	a.setLanguage("zh-Hans")
	tt.Frame()
	tt.Scroll(560, 260, 0, -4000)
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	save(tt, "12-history-truncated-divider-light-zh")
}

func TestAgentAnimationsMotionModesAndIdleTimers(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionSnappy)
	a.setTestAgentService(h.svc)
	a.chatCtrl().State.ProviderStat.DaemonLoaded = true
	a.chatCtrl().State.ProviderStat.Daemon = agentproto.DaemonStatus{Running: true, CodexPath: "/opt/homebrew/bin/codex"}

	proj, _, err := h.svc.AddProject("anim-proj", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Motion Specs", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.EnsurePaneView(blkID)

	// 1. Live thinking spinner schedules idle frames while running and stops once completed.
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "turn_started", SessionID: sess.ID, TurnID: "tm1"})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "item_started", SessionID: sess.ID, TurnID: "tm1", ItemID: "u1", Status: "user", Text: "Check animations"})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "item_started", SessionID: sess.ID, TurnID: "tm1", ItemID: "r1", Status: "thought"})
	tt.Frame()
	if !tt.HasText("Working") {
		t.Fatal("expected live working indicator")
	}
	tt.Advance(190 * time.Millisecond)
	tt.Frame()

	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "item_completed", SessionID: sess.ID, TurnID: "tm1", ItemID: "r1", Status: "thought", DurationMs: 2100, ThoughtSummary: "Plan", ThoughtText: "Verified disclosure animation steps across frames cleanly."})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "item_started", SessionID: sess.ID, TurnID: "tm1", ItemID: "a1", Status: "assistant"})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "item_completed", SessionID: sess.ID, TurnID: "tm1", ItemID: "a1", Status: "assistant", DurationMs: 1200, Text: "Reply body marker."})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "turn_completed", SessionID: sess.ID, TurnID: "tm1", Status: "completed"})
	tt.Advance(600 * time.Millisecond)
	tt.Frame()

	// 2. Completed Thought disclosure interpolates height under Snappy and Natural, and jumps under MotionOff/ReduceMotion.
	rCollapsed, ok := tt.Find("Reply body marker.")
	if !ok {
		t.Fatal("missing completed reply text")
	}
	click(t, tt, "Thought for 2s")
	tt.Advance(60 * time.Millisecond)
	tt.Frame()
	rMid, _ := tt.Find("Reply body marker.")
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	rExpanded, _ := tt.Find("Reply body marker.")
	if !(rCollapsed.Y < rMid.Y && rMid.Y < rExpanded.Y) {
		t.Fatalf("expected smooth thought disclosure interpolation: collapsed=%.1f mid=%.1f expanded=%.1f", rCollapsed.Y, rMid.Y, rExpanded.Y)
	}

	click(t, tt, "Thought for 2s")
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	rBack, _ := tt.Find("Reply body marker.")
	if rBack.Y != rCollapsed.Y {
		t.Fatalf("expected thought collapse to return to Y=%.1f, got %.1f", rCollapsed.Y, rBack.Y)
	}

	a.motion = int(kit.MotionNatural)
	click(t, tt, "Thought for 2s")
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	rNat, _ := tt.Find("Reply body marker.")
	if rNat.Y != rExpanded.Y {
		t.Fatalf("expected Natural spring disclosure to settle at %.1f, got %.1f", rExpanded.Y, rNat.Y)
	}

	// MotionOff jumps immediately in 1 frame with zero clip delay.
	a.motion = int(kit.MotionOff)
	click(t, tt, "Thought for 2s")
	rOffCollapsed, _ := tt.Find("Reply body marker.")
	if rOffCollapsed.Y != rCollapsed.Y || tt.HasText("Verified disclosure animation") {
		t.Fatalf("expected MotionOff collapse in 1 frame (Y=%.1f want %.1f)", rOffCollapsed.Y, rCollapsed.Y)
	}

	// OS ReduceMotion also bypasses disclosure animation even when app motion is Snappy.
	a.motion = int(kit.MotionSnappy)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	click(t, tt, "Thought for 2s")
	rReduceOpen, _ := tt.Find("Reply body marker.")
	if rReduceOpen.Y != rExpanded.Y {
		t.Fatalf("expected ReduceMotion expand in 1 frame (Y=%.1f want %.1f)", rReduceOpen.Y, rExpanded.Y)
	}
	tt.SetPreferences(ui.Preferences{})
	click(t, tt, "Thought for 2s")
	tt.Advance(250 * time.Millisecond)
	tt.Frame()

	// 3. Copy -> Copied -> Copy reverts strictly via idle c.After timer with zero extra input.
	click(t, tt, "Copy")
	if !tt.HasText("Copied") {
		t.Fatal("expected Copied label immediately after Copy click")
	}
	tt.Advance(1600 * time.Millisecond)
	if _, hasCopy := tt.AccessByRole(ui.RoleButton, a.msg().AgentCopyMessage()); !hasCopy || tt.HasText("Copied") {
		t.Fatal("expected Copied to auto-revert to Copy via c.After timer without user input")
	}

	// 4. Jump to latest smooth scroll glide vs MotionOff instant scroll jump.
	var list strings.Builder
	for i := 1; i <= 40; i++ {
		fmt.Fprintf(&list, "%d. Animated scroll verification line item.\n", i)
	}
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "turn_started", SessionID: sess.ID, TurnID: "tm2"})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "item_started", SessionID: sess.ID, TurnID: "tm2", ItemID: "a2", Status: "assistant"})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "item_completed", SessionID: sess.ID, TurnID: "tm2", ItemID: "a2", Status: "assistant", DurationMs: 900, Text: list.String()})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "turn_completed", SessionID: sess.ID, TurnID: "tm2", Status: "completed"})
	tt.Advance(600 * time.Millisecond)
	tt.Frame()

	// Incremental mouse wheel ticks at 60Hz (<= 28pt on first frame) must smoothly escape bottom lock.
	tt.Wheel(560, 260, 0, -90)
	for range 12 {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	if pv.Creating.PinnedBottom || pv.Scroll.MaxY-pv.Scroll.Y < 40 || !hasJumpLatest(tt, a) {
		t.Fatalf("expected incremental Wheel to escape bottom lock and show Jump pill (pinned=%v dist=%.1f)", pv.Creating.PinnedBottom, pv.Scroll.MaxY-pv.Scroll.Y)
	}
	click(t, tt, a.msg().AgentJumpToLatest())
	tt.Advance(600 * time.Millisecond)
	tt.Frame()
	if !pv.Creating.PinnedBottom || pv.Scroll.Scrolling() {
		t.Fatal("expected Wheel-unlocked Jump to latest glide to finish pinned at bottom")
	}

	tt.Scroll(560, 260, 0, -240)
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	if pv.Creating.PinnedBottom || !hasJumpLatest(tt, a) {
		t.Fatal("expected Jump to latest pill after scrolling up")
	}
	click(t, tt, a.msg().AgentJumpToLatest())
	tt.Advance(50 * time.Millisecond)
	tt.Frame()
	if !pv.Scroll.Scrolling() {
		t.Fatal("expected smooth scroll glide to remain active mid-flight at 50ms")
	}
	tt.Advance(500 * time.Millisecond)
	tt.Frame()
	if !pv.Creating.PinnedBottom || pv.Scroll.Scrolling() {
		t.Fatal("expected smooth scroll glide to finish pinned at bottom")
	}

	a.motion = int(kit.MotionOff)
	tt.Scroll(560, 260, 0, -240)
	tt.Frame()
	click(t, tt, a.msg().AgentJumpToLatest())
	if pv.Scroll.Scrolling() || !pv.Creating.PinnedBottom {
		t.Fatal("expected MotionOff Jump to latest to snap instantly without glide")
	}

	// 5. Animation Style: Off renders streaming Markdown deltas at once with no reveal delay.
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "turn_started", SessionID: sess.ID, TurnID: "tm3"})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "item_started", SessionID: sess.ID, TurnID: "tm3", ItemID: "a3", Status: "assistant"})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "agent_delta", SessionID: sess.ID, TurnID: "tm3", ItemID: "a3", Delta: "Immediate reveal line"})
	tt.Frame()
	if !tt.HasText("Immediate reveal line") {
		t.Fatal("expected MotionOff stream delta to reveal immediately in 1 frame")
	}
}

func TestAgentSidebarProjectSessionsCapsuleStyleAndNoTopDuplicate(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Scheme = 1
	a.setTestAgentService(h.svc)
	a.chatCtrl().State.ProviderStat.DaemonLoaded = true
	a.chatCtrl().State.ProviderStat.Daemon = agentproto.DaemonStatus{
		Running:   true,
		CodexPath: "/usr/local/bin/codex",
		Account:   agentproto.AccountStatus{SignedIn: true},
		Models: []agentproto.ModelOption{
			{
				ID:                     "gpt-6.1-sol",
				Model:                  "gpt-6.1-sol",
				DisplayName:            "GPT-6.1-Sol",
				IsDefault:              true,
				DefaultReasoningEffort: "medium",
				SupportedEfforts:       []string{"low", "medium", "high"},
			},
			{
				ID:                     "gpt-5.4",
				Model:                  "gpt-5.4",
				DisplayName:            "GPT-5.4",
				DefaultReasoningEffort: "medium",
				SupportedEfforts:       []string{"low", "medium", "high"},
			},
		},
	}

	proj, _, err := h.svc.AddProject("Kong", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	s1, _, err := h.svc.CreateSession(proj.ID, "理解下当前项目", "", "")
	if err != nil {
		t.Fatal(err)
	}
	s2, snap, err := h.svc.CreateSession(proj.ID, "跟进改动", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetDark(false)
	a.chatCtrl().BindActivePaneToSession(s1.ID)
	tt.Frame()

	sidebarW := kit.Metrics(false).SidebarWidth

	// 1. Verify no top duplicate session tab, no "Window 1", no "New Tab" in Left & Right sidebars.
	for _, layout := range []int{1, 2} {
		a.prefs.Interface.Layout = layout
		tt.Frame()
		if tt.HasText("Window 1") || tt.HasText("窗口 1") {
			t.Fatalf("layout=%d unexpectedly rendered Window 1 tab in vertical sidebar", layout)
		}
		if _, ok := tt.Access(a.msg().LayoutNewTab()); ok {
			t.Fatalf("layout=%d unexpectedly rendered New Tab button in vertical sidebar", layout)
		}

		recentsHdr, ok := tt.Find(a.msg().SidebarRecentsShelf())
		if !ok {
			t.Fatalf("layout=%d missing Recents shelf header", layout)
		}
		var sidebarSessBtns []ui.AccessInfo
		for _, info := range tt.AccessAll() {
			if info.Role == ui.RoleButton && info.Name == "理解下当前项目" {
				if (layout == 1 && info.Bounds.X < sidebarW) || (layout == 2 && info.Bounds.X >= 1100-sidebarW) {
					sidebarSessBtns = append(sidebarSessBtns, info)
				}
			}
		}
		if len(sidebarSessBtns) != 1 {
			t.Fatalf("layout=%d expected exactly 1 sidebar button for session, got %d (%+v)", layout, len(sidebarSessBtns), sidebarSessBtns)
		}
		sb := sidebarSessBtns[0].Bounds
		if sb.Y <= recentsHdr.Y {
			t.Fatalf("layout=%d expected session below Recents shelf (sessY=%.1f <= recentsY=%.1f)", layout, sb.Y, recentsHdr.Y)
		}
		wantSessH := sidebarui.SessionCardHeight(kit.Metrics(false))
		if sb.H != wantSessH {
			t.Fatalf("layout=%d expected compact two-line card height %.1f, got %.1f", layout, wantSessH, sb.H)
		}
		if !sidebarSessBtns[0].Checked {
			t.Fatalf("layout=%d expected active session button Checked=true (AccessSelected), got %+v", layout, sidebarSessBtns[0])
		}
		for _, info := range tt.AccessAll() {
			if info.Role == ui.RoleButton && info.Name == "跟进改动" {
				if ((layout == 1 && info.Bounds.X < sidebarW) || (layout == 2 && info.Bounds.X >= 1100-sidebarW)) && info.Checked {
					t.Fatalf("layout=%d expected inactive session button Checked=false, got %+v", layout, info)
				}
			}
		}
	}
	a.prefs.Interface.Layout = 1
	tt.Frame()

	// 2. Verify monogram chip tint (active vs inactive), TabIcons safety, TabColor, session status,
	// and Glass vs Classic active capsule rendering.
	findSidebarButton := func(name string) ui.Rect {
		t.Helper()
		for _, info := range tt.AccessAll() {
			if info.Role == ui.RoleButton && info.Name == name && info.Bounds.X < sidebarW {
				return info.Bounds
			}
		}
		t.Fatalf("missing sidebar button %q", name)
		return ui.Rect{}
	}

	s1Rect := findSidebarButton("理解下当前项目")
	s2ChipRect := findSidebarButton("跟进改动")
	sampleChipPatch := func(r ui.Rect) [][4]uint8 {
		var out [][4]uint8
		for y := int(r.Y + r.H/2 - 9); y < int(r.Y+r.H/2+9); y += 2 {
			for x := int(r.X + 10); x < int(r.X+30); x += 2 {
				c := tt.Image().RGBAAt(x, y)
				out = append(out, [4]uint8{c.R, c.G, c.B, c.A})
			}
		}
		return out
	}
	activeChipPatch := sampleChipPatch(s1Rect)
	inactiveChipPatch := sampleChipPatch(s2ChipRect)
	chipDiffers := false
	for i := range activeChipPatch {
		if activeChipPatch[i] != inactiveChipPatch[i] {
			chipDiffers = true
			break
		}
	}
	if !chipDiffers {
		t.Fatal("expected active session monogram chip pixels distinct from inactive session chip")
	}
	a.prefs.Interface.TabIcons = 0
	tt.Frame()
	a.prefs.Interface.TabIcons = 1
	tt.Frame()

	// Sample pixels inside active capsule vs inactive row vs badge center.
	sample := func(x, y int) [4]uint8 {
		c := tt.Image().RGBAAt(x, y)
		return [4]uint8{c.R, c.G, c.B, c.A}
	}
	activeGlassCapsulePx := sample(int(s1Rect.X+s1Rect.W-20), int(s1Rect.Y+s1Rect.H/2))
	s2Rect := findSidebarButton("跟进改动")
	inactiveGlassRowPx := sample(int(s2Rect.X+s2Rect.W-20), int(s2Rect.Y+s2Rect.H/2))
	if activeGlassCapsulePx == inactiveGlassRowPx {
		t.Fatalf("expected active glass capsule pixel %v distinct from inactive row %v", activeGlassCapsulePx, inactiveGlassRowPx)
	}

	// Classic material uses selectedSurface background.
	a.material = 1
	tt.Frame()
	activeClassicCapsulePx := sample(int(s1Rect.X+s1Rect.W-20), int(s1Rect.Y+s1Rect.H/2))
	inactiveClassicRowPx := sample(int(s2Rect.X+s2Rect.W-20), int(s2Rect.Y+s2Rect.H/2))
	if activeClassicCapsulePx == inactiveClassicRowPx {
		t.Fatalf("expected active classic capsule pixel %v distinct from inactive row %v", activeClassicCapsulePx, inactiveClassicRowPx)
	}
	a.material = 0

	// Exercise TabColor & status badge glyph color variants without breaking layout.
	for _, tabColor := range []string{"When active", "Always", "Never"} {
		a.prefs.Interface.TabColor = tabColor
		for _, status := range []string{"idle", "running", "error"} {
			a.chatCtrl().SetAgentSessionStatus(s1.ID, status, "")
			a.chatCtrl().SetAgentSessionStatus(s2.ID, status, "")
			tt.Frame()
		}
	}
	a.chatCtrl().SetAgentSessionStatus(s1.ID, "idle", "")
	a.chatCtrl().SetAgentSessionStatus(s2.ID, "idle", "")
	a.prefs.Interface.TabColor = "When active"
	tt.Frame()

	// 3. Per-session draft, modelOverride, effortOverride, and scroll isolation across clicks.
	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	pv.Draft = "draft-for-s1"
	pv.PickerUI.ModelOverride = "gpt-5.4"
	pv.PickerUI.EffortOverride = "high"

	var longBuf strings.Builder
	for i := 1; i <= 40; i++ {
		fmt.Fprintf(&longBuf, "%d. Long timeline entry for scroll isolation check.\n", i)
	}
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "turn_started", SessionID: s1.ID, TurnID: "ts1"})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "item_completed", SessionID: s1.ID, TurnID: "ts1", ItemID: "as1", Status: "assistant", DurationMs: 500, Text: longBuf.String()})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "turn_completed", SessionID: s1.ID, TurnID: "ts1", Status: "completed"})
	tt.Advance(600 * time.Millisecond)
	tt.Frame()
	tt.Scroll(560, 260, 0, -180)
	tt.Frame()
	savedY := pv.Scroll.Y
	savedPinned := pv.Creating.PinnedBottom
	if savedPinned {
		t.Fatal("expected s1 upward scroll to unpin bottom before switching")
	}

	click(t, tt, "跟进改动")
	if pv.Draft != "" || pv.PickerUI.ModelOverride != "" || pv.PickerUI.EffortOverride != "" {
		t.Fatalf("switching to s2 leaked s1 composer state: draft=%q model=%q effort=%q", pv.Draft, pv.PickerUI.ModelOverride, pv.PickerUI.EffortOverride)
	}
	pv.Draft = "draft-for-s2"
	pv.PickerUI.ModelOverride = "gpt-6.1-sol"
	pv.PickerUI.EffortOverride = "low"

	click(t, tt, "理解下当前项目")
	if pv.Draft != "draft-for-s1" || pv.PickerUI.ModelOverride != "gpt-5.4" || pv.PickerUI.EffortOverride != "high" {
		t.Fatalf("did not restore s1 composer state: draft=%q model=%q effort=%q", pv.Draft, pv.PickerUI.ModelOverride, pv.PickerUI.EffortOverride)
	}
	if pv.Creating.PinnedBottom != savedPinned || pv.Scroll.Y != savedY {
		t.Fatalf("did not restore s1 scroll state: got (pinned=%v, y=%.1f), want (pinned=%v, y=%.1f)", pv.Creating.PinnedBottom, pv.Scroll.Y, savedPinned, savedY)
	}

	click(t, tt, "跟进改动")
	if pv.Draft != "draft-for-s2" || pv.PickerUI.ModelOverride != "gpt-6.1-sol" || pv.PickerUI.EffortOverride != "low" {
		t.Fatalf("did not restore s2 composer state: draft=%q model=%q effort=%q", pv.Draft, pv.PickerUI.ModelOverride, pv.PickerUI.EffortOverride)
	}

	// 4. Split-pane click-to-focus: bind left=s1, right=s2, then click s1 in sidebar -> focuses left without overwriting right.
	splitLayout := a.wsCtrl().EnsureLayout()
	if id := splitLayout.SplitBlockWithPercent(blkID, "horizontal", blockKindAgentChat, 50); id == "" {
		t.Fatal("failed to split the active chat pane")
	}
	tt.Frame()
	win := splitLayout.ActiveWindow()
	var leafIDs []string
	kit.CollectLeafBlockIDs(win.Layers[0].Layout, &leafIDs)
	if len(leafIDs) != 2 {
		t.Fatalf("expected 2 split panes, got %d", len(leafIDs))
	}
	leftID, rightID := leafIDs[0], leafIDs[1]
	a.wsCtrl().EnsureLayout().Blocks[leftID].SessionID = s1.ID
	a.wsCtrl().EnsureLayout().Blocks[rightID].SessionID = s2.ID
	win.FocusedBlockID = rightID
	tt.Frame()

	// Zoom right pane, then click s1 in sidebar: should focus left pane, clear zoom, and keep right=s2.
	win.ZoomedBlockID = rightID
	tt.Frame()
	click(t, tt, "理解下当前项目")
	if win.FocusedBlockID != leftID {
		t.Fatalf("expected clicking s1 to focus left pane %q, got %q", leftID, win.FocusedBlockID)
	}
	if win.ZoomedBlockID != "" {
		t.Fatalf("expected clicking s1 in hidden split pane to clear zoom, got %q", win.ZoomedBlockID)
	}
	if a.wsCtrl().EnsureLayout().Blocks[rightID].SessionID != s2.ID {
		t.Fatalf("right pane session was overwritten: got %q", a.wsCtrl().EnsureLayout().Blocks[rightID].SessionID)
	}

	// 4b. Focusing a file-preview split pane preserves the active chat session highlight in the sidebar.
	previewID := a.wsCtrl().EnsureLayout().SplitBlock(leftID, "horizontal", blockKindFilePreview)
	if previewID == "" {
		t.Fatal("failed to create file-preview split block")
	}
	win.FocusedBlockID = previewID
	tt.Frame()
	previewActiveFound := false
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == "理解下当前项目" && info.Bounds.X < sidebarW {
			previewActiveFound = true
			if !info.Checked {
				t.Fatalf("expected session s1 to stay active in sidebar when file-preview split is focused: %+v", info)
			}
		}
	}
	if !previewActiveFound {
		t.Fatal("missing session s1 button in sidebar while file-preview split focused")
	}
	a.wsCtrl().EnsureLayout().CloseBlock(previewID)
	tt.Frame()

	// 5. Working shelf disclosure collapse/expand across Snappy, Natural, MotionOff, and ReduceMotion.
	a.chatCtrl().SetAgentSessionStatus(s2.ID, "running", "")
	a.chatCtrl().State.SidebarShelves.WorkingExpanded = true
	tt.Frame()
	hasSidebarSession := func(name string) bool {
		for _, info := range tt.AccessAll() {
			if info.Role == ui.RoleButton && info.Name == name && info.Bounds.X < sidebarW {
				return true
			}
		}
		return false
	}
	for _, mode := range []kit.MotionMode{kit.MotionSnappy, kit.MotionNatural, kit.MotionOff} {
		a.motion = int(mode)
		click(t, tt, a.msg().SidebarWorkingShelf())
		if mode != kit.MotionOff {
			tt.Advance(250 * time.Millisecond)
			tt.Frame()
		}
		if hasSidebarSession("跟进改动") {
			t.Fatalf("mode=%d collapse did not hide Working session row", mode)
		}
		click(t, tt, a.msg().SidebarWorkingShelf())
		if mode != kit.MotionOff {
			tt.Advance(250 * time.Millisecond)
			tt.Frame()
		}
		if !hasSidebarSession("跟进改动") {
			t.Fatalf("mode=%d expand did not restore Working session row", mode)
		}
	}
	a.motion = int(kit.MotionSnappy)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	click(t, tt, a.msg().SidebarWorkingShelf())
	if hasSidebarSession("跟进改动") {
		t.Fatal("ReduceMotion Working collapse did not settle in 1 frame")
	}
	click(t, tt, a.msg().SidebarWorkingShelf())
	if !hasSidebarSession("跟进改动") {
		t.Fatal("ReduceMotion Working expand did not settle in 1 frame")
	}
}

func TestAgentTurnMicroTraceCommentaryToolsDiffAndLocaleSwitch(t *testing.T) {
	stepCh := make(chan func(*fakeagent.TurnController))
	doneCh := make(chan struct{})
	var closeStepsOnce sync.Once
	closeSteps := func() { closeStepsOnce.Do(func() { close(stepCh) }) }
	t.Cleanup(closeSteps)

	h := newFakeAgentServiceHarness(t, fakeagent.ClientConfig{})
	h.sdk.EnqueueTurn(func(ctx context.Context, ctrl *fakeagent.TurnController) {
		defer close(doneCh)
		for {
			select {
			case <-ctx.Done():
				ctrl.CompleteInterrupted()
				return
			case fn, ok := <-stepCh:
				if !ok {
					ctrl.Complete()
					return
				}
				fn(ctrl)
			}
		}
	})
	sendStep := func(fn func(*fakeagent.TurnController)) {
		select {
		case stepCh <- fn:
		case <-doneCh:
			t.Fatal("turn finished before receiving next script step")
		case <-time.After(3 * time.Second):
			t.Fatal("timed out delivering fake turn step")
		}
	}

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionSnappy)
	h.bindApp(t, a)

	proj, _, err := h.svc.AddProject("M1Repo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap := h.createSession(t, proj.ID, "M1 Trace Session", "", "")
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetSize(1160, 960)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	// Submit user prompt via composer input just like real user interaction.
	rIn, ok := tt.Find(a.msg().AgentComposerPlaceholder())
	if !ok {
		t.Fatal("missing composer input")
	}
	tt.ClickAt(rIn.X+20, rIn.Y+rIn.H/2)
	tt.Type("Check main.go and fix the bug.")
	tt.Frame()
	tt.Key(0, ui.KeyEnter)
	h.waitForEvent(t, a, tt, "turn_started")
	if !tt.HasText("Working") {
		t.Fatalf("expected live Working indicator right after turn_started, texts=%v", tt.Texts())
	}

	// 1. Empty reasoning contributes duration later, never renders an empty line.
	sendStep(func(ctrl *fakeagent.TurnController) {
		ctrl.CompleteThought("r-m1", "", "", 1500)
	})
	h.waitForEvent(t, a, tt, "item_completed")

	// 2. Interim commentary streams inside the trace row, never as a copyable top-level answer.
	sendStep(func(ctrl *fakeagent.TurnController) {
		ctrl.EmitTextDelta("c-m1", "commentary", "Checking main.go before applying fix.")
	})
	h.waitForEvent(t, a, tt, "agent_delta")
	if !tt.HasText("Checking main.go before applying fix.") {
		t.Fatalf("expected live commentary subtitle in trace row, texts=%v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentCopyMessage()); ok {
		t.Fatalf("interim commentary must not render a top-level Copy button")
	}
	sendStep(func(ctrl *fakeagent.TurnController) {
		ctrl.CompleteText("c-m1", "commentary", "Checking main.go before applying fix.")
	})
	h.waitForEvent(t, a, tt, "item_completed")
	if _, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentCopyMessage()); ok {
		t.Fatalf("completed commentary must not render a top-level Copy button")
	}

	// 3. Running Read command + live output delta + live peek disclosure.
	mainPath := filepath.Join(h.repoDir, "main.go")
	sendStep(func(ctrl *fakeagent.TurnController) {
		ctrl.EmitCommand(fakeagent.CommandEvent{
			ItemID:  "cmd-read",
			Command: "/bin/zsh -lc 'cat main.go'",
			Cwd:     h.repoDir,
			Status:  "running",
			Actions: []fakeagent.CommandAction{{Kind: "read", Command: "cat main.go", Name: "main.go", Path: mainPath}},
		})
	})
	h.waitForEvent(t, a, tt, "item_started")
	sendStep(func(ctrl *fakeagent.TurnController) {
		ctrl.EmitCommandOutputDelta("cmd-read", "package main\nfunc helper() {}\n")
	})
	h.waitForEvent(t, a, tt, "command_output_delta")
	if !tt.HasText("Reading main.go") {
		t.Fatalf("expected live Reading main.go trace, texts=%v", tt.Texts())
	}
	// Click to peek live while still running, then collapse again.
	click(t, tt, "Reading main.go")
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("helper()") {
		t.Fatalf("expected live peek to reveal the read body, texts=%v", tt.Texts())
	}
	click(t, tt, "Reading main.go")
	tt.Advance(250 * time.Millisecond)
	tt.Frame()

	sendStep(func(ctrl *fakeagent.TurnController) {
		zero := int32(0)
		ctrl.EmitCommand(fakeagent.CommandEvent{
			ItemID:     "cmd-read",
			Command:    "/bin/zsh -lc 'cat main.go'",
			Cwd:        h.repoDir,
			Output:     "package main\nfunc helper() {}\n",
			Status:     "completed",
			ExitCode:   &zero,
			DurationMs: 400,
			Actions:    []fakeagent.CommandAction{{Kind: "read", Command: "cat main.go", Name: "main.go", Path: mainPath}},
		})
	})
	h.waitForEvent(t, a, tt, "item_completed")

	// 4. File change (+2 -1 diff), failing command with >32-line output & exit 2, mcpToolCall, webSearch, plan, compaction.
	sendStep(func(ctrl *fakeagent.TurnController) {
		ctrl.EmitFileChange(fakeagent.FileChangeEvent{
			ItemID: "fc-m1",
			Status: "completed",
			Changes: []fakeagent.FileDiff{{
				Path:      mainPath,
				Kind:      "update",
				Additions: 2,
				Deletions: 1,
				Diff:      "--- a/main.go\n+++ b/main.go\n@@ -1,2 +1,3 @@\n-old()\n+newA()\n+newB()\n",
			}},
		})
	})
	h.waitForEvent(t, a, tt, "item_completed")

	var longOut strings.Builder
	for i := 1; i <= 40; i++ {
		fmt.Fprintf(&longOut, "FAIL line %d: assertion failed\n", i)
	}
	sendStep(func(ctrl *fakeagent.TurnController) {
		two := int32(2)
		ctrl.EmitCommand(fakeagent.CommandEvent{
			ItemID:     "cmd-fail",
			Command:    "/bin/zsh -lc 'go test ./...'",
			Cwd:        h.repoDir,
			Output:     longOut.String(),
			Status:     "failed",
			ExitCode:   &two,
			DurationMs: 700,
		})
	})
	h.waitForEvent(t, a, tt, "item_completed")

	sendStep(func(ctrl *fakeagent.TurnController) {
		ctrl.EmitMCPTool(fakeagent.MCPToolEvent{
			ItemID:     "mcp-m1",
			Server:     "docs",
			Tool:       "search",
			Query:      "{\"q\":\"mygo\"}",
			Output:     "Found API docs",
			Status:     "completed",
			DurationMs: 400,
		})
	})
	h.waitForEvent(t, a, tt, "item_completed")

	sendStep(func(ctrl *fakeagent.TurnController) {
		ctrl.EmitWebSearch("ws-m1", "codex go sdk", "", "completed", 0)
	})
	h.waitForEvent(t, a, tt, "item_completed")

	sendStep(func(ctrl *fakeagent.TurnController) {
		ctrl.EmitProposedPlan("pl-m1", "1. Read\n2. Edit", "completed")
	})
	h.waitForEvent(t, a, tt, "item_completed")

	sendStep(func(ctrl *fakeagent.TurnController) {
		ctrl.EmitCompaction("cmp-m1", 0, 0)
	})
	h.waitForEvent(t, a, tt, "item_completed")

	// Still no final_answer yet -> no assistant Copy button.
	if _, hasCopy := tt.AccessByRole(ui.RoleButton, a.msg().AgentCopyMessage()); hasCopy {
		t.Fatalf("expected no Copy button before final_answer begins, texts=%v", tt.Texts())
	}

	// 5. Final answer + turn completion settles trace cleanly.
	sendStep(func(ctrl *fakeagent.TurnController) {
		ctrl.EmitTextDelta("a-m1", "final_answer", "")
		ctrl.CompleteText("a-m1", "final_answer", "Applied the fix to main.go.")
	})
	h.waitForEvent(t, a, tt, "item_completed")
	closeSteps()
	h.waitForEvent(t, a, tt, "turn_completed")
	tt.Advance(600 * time.Millisecond)
	tt.Frame()

	// Settled trace shows the Worked for row; the humanized Read/Edited summary
	// and step count stay on its accessibility label (compaction renders as its
	// own centered notice row below the trace).
	traceLabel := "Read 1, edited 1 · 6 steps"
	if _, ok := tt.AccessByRole(ui.RoleButton, traceLabel); !ok {
		t.Fatalf("expected settled trace summary %q, texts=%v", traceLabel, tt.Texts())
	}
	if !tt.HasText("Worked for 3s") {
		t.Fatalf("expected Worked for row, texts=%v", tt.Texts())
	}
	if tt.HasText("Checking main.go before applying fix.") {
		t.Fatalf("expected commentary to stay hidden when settled trace is collapsed")
	}
	if !tt.HasText("Applied the fix to main.go.") {
		t.Fatalf("missing final answer prose, texts=%v", tt.Texts())
	}

	// Copy button copies final answer only and resets after 1500ms.
	click(t, tt, "Copy")
	if tt.Clipboard() != "Applied the fix to main.go." {
		t.Fatalf("clipboard mismatch: got %q", tt.Clipboard())
	}
	if !tt.HasText("Copied") {
		t.Fatal("expected Copy -> Copied feedback immediately after click")
	}
	tt.Advance(1600 * time.Millisecond)
	tt.Frame()
	if _, hasCopy := tt.AccessByRole(ui.RoleButton, a.msg().AgentCopyMessage()); !hasCopy {
		t.Fatal("expected Copied -> Copy revert after 1500ms")
	}

	// 6. Toggle trace disclosure across Snappy, Natural, MotionOff, and ReduceMotion.
	for _, mode := range []kit.MotionMode{kit.MotionSnappy, kit.MotionNatural, kit.MotionOff} {
		a.motion = int(mode)
		click(t, tt, traceLabel)
		if mode != kit.MotionOff {
			tt.Advance(250 * time.Millisecond)
			tt.Frame()
		}
		if !tt.HasText("Checking main.go before applying fix.") || !tt.HasText("Edited main.go") {
			t.Fatalf("mode=%d trace expand failed, texts=%v", mode, tt.Texts())
		}
		click(t, tt, traceLabel)
		if mode != kit.MotionOff {
			tt.Advance(250 * time.Millisecond)
			tt.Frame()
		}
		if tt.HasText("Checking main.go before applying fix.") {
			t.Fatalf("mode=%d trace collapse failed, texts=%v", mode, tt.Texts())
		}
	}
	a.motion = int(kit.MotionSnappy)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	click(t, tt, traceLabel)
	if !tt.HasText("Checking main.go before applying fix.") {
		t.Fatal("ReduceMotion trace expand did not settle in 1 frame")
	}

	// Verify all tool labels + no blank empty-thought line + detailed cards.
	for _, want := range []string{
		"Read main.go", "Edited main.go", "+2", "-1",
		"Ran go test ./...", "exit 2",
		"Called docs.search", "Searched web: codex go sdk", "Proposed plan", "Compacted context",
	} {
		if !tt.HasText(want) {
			t.Fatalf("expected expanded trace to contain %q, texts=%v", want, tt.Texts())
		}
	}

	// Expand Edited main.go diff card + collapse cleanly.
	click(t, tt, "Edited main.go")
	if !tt.HasText("+newA()") || !tt.HasText("-old()") {
		t.Fatalf("expected colored diff card lines, texts=%v", tt.Texts())
	}
	click(t, tt, "Edited main.go")

	// Expand failing command card -> terminal header plus full output in a scrollable body.
	click(t, tt, "Ran go test ./...")
	if !tt.HasText("$ go test ./...") || !tt.HasText("FAIL line 40: assertion failed") {
		t.Fatalf("expected shell command header and full scrollable output, texts=%v", tt.Texts())
	}
	click(t, tt, "Ran go test ./...")

	// 7. Live language switch to zh-Hans keeps disclosures open and re-translates every row.
	tt.SetPreferences(ui.Preferences{})
	a.setLanguage("zh-Hans")
	tt.Frame()
	for _, want := range []string{
		"读取 1 个、编辑 1 个", "· 6 步", "已读取 main.go", "已修改 main.go", "已执行 go test ./...", "退出码 2",
		"已调用 docs.search", "已搜索网页：codex go sdk", "已生成计划", "已压缩上下文", "复制",
	} {
		if !tt.HasText(want) {
			t.Fatalf("expected zh-Hans live re-translation %q, texts=%v", want, tt.Texts())
		}
	}
}

func TestAgentPolishEdgeCasesMarkdownOverflowContextMenuAndNarrowBar(t *testing.T) {
	if got := chat.FirstSingleLine("  grep -rn \"*.go\" # comment\nnext"); got != "grep -rn \"*.go\" # comment" {
		t.Fatalf("firstSingleLine altered literal tokens: got %q", got)
	}

	h := newAgentTestHarness(t, nil)
	mainPath := filepath.Join(h.repoDir, "main.go")
	var mainSrc strings.Builder
	mainSrc.WriteString("package main\n\nfunc helper() {}\n")
	for i := 4; i <= 20; i++ {
		fmt.Fprintf(&mainSrc, "func line%d() {}\n", i)
	}
	if err := os.WriteFile(mainPath, []byte(mainSrc.String()), 0o644); err != nil {
		t.Fatal(err)
	}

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

	proj, _, err := h.svc.AddProject("PolishRepo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Polish Session", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	a.chatCtrl().BindActivePaneToSession(sess.ID)

	tt := newTester(t, a)
	tt.SetSize(1100, 760)
	tt.Frame()

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.EnsurePaneView(blkID)

	// 1. Live running Markdown commentary strips ** in collapsed subtitle and renders Markdown cleanly when expanded.
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "turn_started", SessionID: sess.ID, TurnID: "tp1"})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "item_started", SessionID: sess.ID, TurnID: "tp1", ItemID: "u1", Status: "user", Text: "Run a polish check."})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "item_started", SessionID: sess.ID, TurnID: "tp1", ItemID: "c1", Status: "assistant", Phase: "commentary"})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "item_completed", SessionID: sess.ID, TurnID: "tp1", ItemID: "c1", Status: "assistant", Phase: "commentary", Text: "**Bold step**\nDetails inside trace"})
	tt.Frame()

	if !hasAccessContaining(tt, "Bold step") || tt.HasText("**Bold step**") {
		t.Fatalf("expected rendered Bold step without raw ** in commentary, texts=%v", tt.Texts())
	}
	if !hasAccessContaining(tt, "Details inside trace") || tt.HasText("**Bold step**") {
		t.Fatalf("expected rendered commentary body without raw **, texts=%v", tt.Texts())
	}

	// 2. Settled turn with 240-char command (exit 2), Edited main.go at line 12, and bare duration suppression.
	exitTwo := int32(2)
	longCmd := "go test -run TestVeryLongName " + strings.Repeat("arg-", 52) + "tail"
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "tp1", Kind: "user", Completed: true, Status: "completed", Text: "Run a polish check."},
		{ID: "r1", TurnID: "tp1", Kind: "thought", Completed: true, Status: "completed", DurationMs: 1900, ThoughtSummary: "**Bold step**", ThoughtText: "Details inside trace"},
		{ID: "cmd-long", TurnID: "tp1", Kind: "command", Completed: true, Status: "failed", DurationMs: 500, ExitCode: &exitTwo, Command: longCmd, Output: "FAIL detail line 1\nFAIL detail line 2"},
		{ID: "cmd-short", TurnID: "tp1", Kind: "command", Completed: true, Status: "completed", DurationMs: 400, Command: "go test ./...", Output: "ok  kong 0.1s"},
		{ID: "fc-main", TurnID: "tp1", Kind: "file_change", Completed: true, Status: "completed", DurationMs: 200, Changes: []agentproto.FileChangeMeta{{
			Path:      mainPath,
			Kind:      "update",
			Additions: 1,
			Deletions: 1,
			Diff:      "--- a/main.go\n+++ b/main.go\n@@ -11,3 +12,4 @@\n func line11() {}\n+func addedAt12() {}\n func line13() {}",
		}}},
		{ID: "a1", TurnID: "tp1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", DurationMs: 2400, Text: "Completed verification."},
	}
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "turn_completed", SessionID: sess.ID, TurnID: "tp1", Status: "completed"})
	sv.Disclosures.TurnDurationMs["tp1"] = 3000
	sv.ActiveTurnID = ""
	sv.ContentSeq++
	tt.Frame()

	// No bare "2s" duration beside Copy footer when trace summary is shown.
	if _, hasCopy := tt.AccessByRole(ui.RoleButton, a.msg().AgentCopyMessage()); !hasCopy || !tt.HasText("Edited 1 file") {
		t.Fatalf("expected Copy footer and Edited 1 file trace, texts=%v", tt.Texts())
	}
	for _, txt := range tt.Texts() {
		if txt == "2s" {
			t.Fatalf("did not expect duplicate bare 2s duration in assistant footer, texts=%v", tt.Texts())
		}
	}

	// 3. Long 240-char command step stays strictly inside pane width at both 1100x760 and 720x480.
	click(t, tt, "Edited 1 file · 3 steps")
	longCmdLabel := "Ran " + longCmd
	cmdBtn, ok := tt.AccessByRole(ui.RoleButton, longCmdLabel)
	if !ok {
		t.Fatalf("missing long command button %q", longCmdLabel)
	}
	if cmdBtn.Bounds.X+cmdBtn.Bounds.W > 1090 {
		t.Fatalf("long command button overflowed 1100pt width: right=%.1f bounds=%+v", cmdBtn.Bounds.X+cmdBtn.Bounds.W, cmdBtn.Bounds)
	}

	// 4. Right-click context menu on Edited main.go -> Preview in Split opens main.go at line 12.
	editBtn, ok := tt.AccessByRole(ui.RoleButton, "Edited main.go")
	if !ok {
		t.Fatal("missing Edited main.go step button")
	}
	tt.RightClickAt(editBtn.Bounds.X+16, editBtn.Bounds.Y+editBtn.Bounds.H/2)
	if err := tt.ChooseMenuItem("Preview in Split"); err != nil {
		t.Fatalf("ChooseMenuItem Preview in Split failed: %v", err)
	}
	tt.Frame()
	var previewBlkID string
	for id, blk := range a.wsCtrl().EnsureLayout().Blocks {
		if blk != nil && blk.Kind == blockKindFilePreview {
			previewBlkID = id
			break
		}
	}
	if previewBlkID == "" {
		t.Fatal("expected Preview in Split from context menu to open a file preview pane")
	}
	if snap, ok := a.explorer().PreviewSnapshot(previewBlkID); !ok || snap.Path != mainPath || snap.TargetLine != 12 {
		t.Fatalf("expected split preview path=%q line=12, got path=%q line=%d ok=%v", mainPath, snap.Path, snap.TargetLine, ok)
	}
	a.wsCtrl().EnsureLayout().CloseBlock(previewBlkID)
	tt.Frame()

	// Clicking file header inside expanded Edited main.go card also opens split preview.
	click(t, tt, "Edited main.go")
	click(t, tt, "main.go")
	var previewBlkID2 string
	for id, blk := range a.wsCtrl().EnsureLayout().Blocks {
		if blk != nil && blk.Kind == blockKindFilePreview {
			previewBlkID2 = id
			break
		}
	}
	if previewBlkID2 == "" {
		t.Fatal("expected clicking main.go inside diff card to open split preview")
	}
	a.wsCtrl().EnsureLayout().CloseBlock(previewBlkID2)
	click(t, tt, "Edited main.go")
	tt.Frame()

	// 5. Right-click Ran go test ./... -> Copy Command and Copy Output write exact strings.
	shortCmdBtn, ok := tt.AccessByRole(ui.RoleButton, "Ran go test ./...")
	if !ok {
		t.Fatal("missing Ran go test ./... button")
	}
	tt.RightClickAt(shortCmdBtn.Bounds.X+16, shortCmdBtn.Bounds.Y+shortCmdBtn.Bounds.H/2)
	if err := tt.ChooseMenuItem("Copy Command"); err != nil {
		t.Fatalf("ChooseMenuItem Copy Command failed: %v", err)
	}
	if got := tt.Clipboard(); got != "go test ./..." {
		t.Fatalf("Copy Command clipboard mismatch: got %q", got)
	}
	tt.RightClickAt(shortCmdBtn.Bounds.X+16, shortCmdBtn.Bounds.Y+shortCmdBtn.Bounds.H/2)
	if err := tt.ChooseMenuItem("Copy Output"); err != nil {
		t.Fatalf("ChooseMenuItem Copy Output failed: %v", err)
	}
	if got := tt.Clipboard(); got != "ok  kong 0.1s" {
		t.Fatalf("Copy Output clipboard mismatch: got %q", got)
	}

	// 6. Narrow 720x480 in zh-Hans keeps composer Attach/Send on one row & Model/Effort + Sandbox aligned in bottom-right strip.
	a.setLanguage("zh-Hans")
	tt.SetSize(720, 480)
	tt.Frame()

	cmdNarrowBtn, ok := tt.AccessByRole(ui.RoleButton, "已执行 "+longCmd)
	if !ok {
		t.Fatalf("missing zh-Hans long command button, texts=%v", tt.Texts())
	}
	if cmdNarrowBtn.Bounds.X+cmdNarrowBtn.Bounds.W > 712 {
		t.Fatalf("long command overflowed narrow 720pt width: right=%.1f bounds=%+v", cmdNarrowBtn.Bounds.X+cmdNarrowBtn.Bounds.W, cmdNarrowBtn.Bounds)
	}
	meZhBtn, ok := tt.AccessByRole(ui.RoleButton, "默认模型 · 中")
	if !ok {
		t.Fatal("missing zh-Hans 默认模型 · 中 unified trigger")
	}
	sendZhBtn, ok := tt.AccessByRole(ui.RoleButton, "发送")
	if !ok {
		t.Fatal("missing zh-Hans 发送 button")
	}
	attachZhBtn, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentAttachFiles())
	if !ok {
		t.Fatal("missing zh-Hans attach files button")
	}
	if math.Abs(float64(attachZhBtn.Bounds.Y-sendZhBtn.Bounds.Y)) >= 4 {
		t.Fatalf("expected single-row composer bar in 720x480 zh-Hans: attachY=%.1f sendY=%.1f",
			attachZhBtn.Bounds.Y, sendZhBtn.Bounds.Y)
	}
	sandboxZhBtn, ok := tt.AccessByRole(ui.RolePopUpButton, a.msg().AgentSandboxFullAccess())
	if !ok {
		t.Fatal("missing zh-Hans sandbox popup button")
	}
	if meZhBtn.Bounds.Y <= sendZhBtn.Bounds.Y || math.Abs(float64(meZhBtn.Bounds.Y-sandboxZhBtn.Bounds.Y)) >= 4 {
		t.Fatalf("expected bottom-right model+effort trigger below composer and aligned with sandbox in 720x480 zh-Hans: me=%+v send=%+v sandbox=%+v",
			meZhBtn.Bounds, sendZhBtn.Bounds, sandboxZhBtn.Bounds)
	}
	if sendZhBtn.Bounds.X+sendZhBtn.Bounds.W > 712 || sandboxZhBtn.Bounds.X+sandboxZhBtn.Bounds.W > 712 {
		t.Fatalf("720pt narrow composer/strip overflowed: send=%+v sandbox=%+v", sendZhBtn.Bounds, sandboxZhBtn.Bounds)
	}

	// 7. Scrolled-up ↓ Jump to latest pill is centered horizontally above composer.
	a.setLanguage("en")
	tt.SetSize(1100, 760)
	var longAnswer strings.Builder
	longAnswer.WriteString("Long timeline verification.\n\n")
	for i := 1; i <= 45; i++ {
		fmt.Fprintf(&longAnswer, "%d. Scrollable summary line for jump-pill centering verification.\n", i)
	}
	sv.Items = append(sv.Items,
		&chat.AgentRenderItem{ID: "u2", TurnID: "tp2", Kind: "user", Completed: true, Status: "completed", Text: "Show scrollable output."},
		&chat.AgentRenderItem{ID: "a2", TurnID: "tp2", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", DurationMs: 1100, Text: longAnswer.String()},
	)
	sv.ContentSeq++
	tt.Frame()

	tt.Scroll(560, 260, 0, -240)
	tt.Frame()
	if pv.Creating.PinnedBottom {
		t.Fatal("expected scrolling up to unpin timeline")
	}
	jpBtn, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentJumpToLatest())
	if !ok {
		t.Fatal("missing ↓ Jump to latest pill")
	}
	attachEnBtn, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentAttachFiles())
	if !ok {
		t.Fatal("missing Attach files button")
	}
	sendEnBtn, ok := tt.AccessByRole(ui.RoleButton, "Send")
	if !ok {
		t.Fatal("missing Send button")
	}
	composerCenterX := (attachEnBtn.Bounds.X + (sendEnBtn.Bounds.X + sendEnBtn.Bounds.W)) / 2
	jpCenterX := jpBtn.Bounds.X + jpBtn.Bounds.W/2
	if math.Abs(float64(jpCenterX-composerCenterX)) > 12 {
		t.Fatalf("expected Jump pill centered near %.1f, got %.1f (bounds=%+v)", composerCenterX, jpCenterX, jpBtn.Bounds)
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
	if !pv.Creating.PinnedBottom || pv.Scroll.MaxY <= 100 || pv.Scroll.Y != pv.Scroll.MaxY {
		t.Fatalf("expected pinned overflowing timeline: pinned=%v y=%.1f maxY=%.1f", pv.Creating.PinnedBottom, pv.Scroll.Y, pv.Scroll.MaxY)
	}

	traceBtn, ok := tt.AccessByRole(ui.RoleButton, "Edited 1 file · 3 steps")
	if !ok {
		t.Fatal("missing Edited 1 file · 3 steps button")
	}
	hdrBefore := traceBtn.Bounds.Y
	scrollBefore := pv.Scroll.Y
	maxYBefore := pv.Scroll.MaxY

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
				t.Fatalf("%s frame %d: header shifted vertically from %.1f to %.1f (scrollY=%.1f want %.1f)", label, i, origY, nowBtn.Bounds.Y, pv.Scroll.Y, origScroll)
			}
			if origScroll >= 0 && math.Abs(float64(pv.Scroll.Y-origScroll)) > 0.5 {
				t.Fatalf("%s frame %d: scroll.Y moved from %.1f to %.1f", label, i, origScroll, pv.Scroll.Y)
			}
		}
	}

	// 1. Snappy trace expand & collapse keep clicked header fixed and grow strictly downward.
	click(t, tt, "Edited 1 file · 3 steps")
	assertHeaderLockedFrames("snappy-trace-expand", "Edited 1 file · 3 steps", hdrBefore, scrollBefore, 16)
	if pv.Creating.PinnedBottom || pv.Scroll.MaxY <= maxYBefore+60 || !hasJumpLatest(tt, a) {
		t.Fatalf("expected downward trace expand to grow MaxY without chasing bottom: pinned=%v maxY=%.1f->%.1f", pv.Creating.PinnedBottom, maxYBefore, pv.Scroll.MaxY)
	}

	click(t, tt, "Edited 1 file · 3 steps")
	assertHeaderLockedFrames("snappy-trace-collapse", "Edited 1 file · 3 steps", hdrBefore, scrollBefore, 16)
	if !pv.Creating.PinnedBottom {
		t.Fatalf("expected collapse back to original scroll position to re-engage pinnedBottom: dist=%.1f", pv.Scroll.MaxY-pv.Scroll.Y)
	}

	// 2. Nested tool step (Edited main.go) expands downward under pinnedBottom without shifting itself up.
	click(t, tt, "Edited 1 file · 3 steps")
	assertHeaderLockedFrames("reopen-trace-for-step", "Edited 1 file · 3 steps", hdrBefore, scrollBefore, 16)
	click(t, tt, a.msg().AgentJumpToLatest())
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	if !pv.Creating.PinnedBottom {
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
	stepScrollBefore := pv.Scroll.Y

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
		if math.Abs(float64(pv.Scroll.Y-stepScrollBefore)) > 0.5 {
			t.Fatalf("step frame %d: scroll.Y shifted from %.1f to %.1f", i, stepScrollBefore, pv.Scroll.Y)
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

	// Collapse both back cleanly and jump to bottom.
	click(t, tt, "Edited main.go")
	tt.Advance(260 * time.Millisecond)
	tt.Frame()
	click(t, tt, "Edited 1 file · 3 steps")
	tt.Advance(260 * time.Millisecond)
	tt.Frame()
	if hasJumpLatest(tt, a) {
		click(t, tt, a.msg().AgentJumpToLatest())
		tt.Advance(400 * time.Millisecond)
		tt.Frame()
	}

	// 3. Natural spring, MotionOff, and ReduceMotion preserve exact header origin lock.
	traceBtn, _ = tt.AccessByRole(ui.RoleButton, "Edited 1 file · 3 steps")
	hdrBefore = traceBtn.Bounds.Y
	scrollBefore = pv.Scroll.Y

	a.motion = int(kit.MotionNatural)
	click(t, tt, "Edited 1 file · 3 steps")
	assertHeaderLockedFrames("natural-trace-expand", "Edited 1 file · 3 steps", hdrBefore, scrollBefore, 25)

	click(t, tt, "Edited 1 file · 3 steps")
	tt.Advance(400 * time.Millisecond)
	tt.Frame()

	a.motion = int(kit.MotionOff)
	click(t, tt, "Edited 1 file · 3 steps")
	hdrImmediate, _ := tt.AccessByRole(ui.RoleButton, "Edited 1 file · 3 steps")
	if math.Abs(float64(hdrImmediate.Bounds.Y-hdrBefore)) > 0.5 || pv.Scroll.MaxY <= maxYBefore+60 || pv.Creating.PinnedBottom {
		t.Fatalf("MotionOff immediate expand failed: hdrY=%.1f want %.1f pinned=%v maxY=%.1f->%.1f", hdrImmediate.Bounds.Y, hdrBefore, pv.Creating.PinnedBottom, maxYBefore, pv.Scroll.MaxY)
	}
	tt.Advance(2 * time.Millisecond)
	tt.Frame()
	if !hasJumpLatest(tt, a) {
		t.Fatalf("expected MotionOff idle refresh to reveal ↓ Jump to latest pill")
	}
	click(t, tt, "Edited 1 file · 3 steps")
	tt.Advance(4 * time.Millisecond)
	tt.Frame()
	if hasJumpLatest(tt, a) || !pv.Creating.PinnedBottom {
		t.Fatalf("expected MotionOff collapse back to hide Jump pill and restore pinnedBottom (pinned=%v)", pv.Creating.PinnedBottom)
	}

	a.motion = int(kit.MotionSnappy)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	click(t, tt, "Edited 1 file · 3 steps")
	hdrReduce, _ := tt.AccessByRole(ui.RoleButton, "Edited 1 file · 3 steps")
	if math.Abs(float64(hdrReduce.Bounds.Y-hdrBefore)) > 0.5 || pv.Creating.PinnedBottom {
		t.Fatalf("ReduceMotion expand failed: hdrY=%.1f want %.1f pinned=%v", hdrReduce.Bounds.Y, hdrBefore, pv.Creating.PinnedBottom)
	}
	tt.Advance(2 * time.Millisecond)
	tt.Frame()
	if !hasJumpLatest(tt, a) {
		t.Fatal("expected ReduceMotion idle refresh to reveal ↓ Jump to latest pill")
	}
	click(t, tt, "Edited 1 file · 3 steps")
	tt.Advance(4 * time.Millisecond)
	tt.SetPreferences(ui.Preferences{})
	tt.Frame()

	// 4. Live active streaming turn disclosure keeps its header fixed when expanded.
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
		t.Fatalf("missing active live trace button %q, texts=%v", liveBtnName, tt.Texts())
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
	// Collapsing the last live group at the bottom clamps the scroll to the new
	// content height, so only assert the header never moves upward.
	if liveNow.Bounds.Y < liveBeforeY-0.5 {
		t.Fatalf("live trace header moved upward from %.1f to %.1f", liveBeforeY, liveNow.Bounds.Y)
	}
	// The live group sits at the very bottom, so the pinned flag may re-engage
	// after the collapse clamps the scroll; the header must not move upward.

	// 5. The bottom-aligned Working drawer expands upward while Recents stays put.
	runSess, runSnap, err := h.svc.CreateSession(projBeta.ID, "Active Build", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(runSnap)
	a.chatCtrl().SetAgentSessionStatus(runSess.ID, "running", "")
	tt.Frame()

	workingY := func() float32 {
		t.Helper()
		hdr, ok := tt.AccessByRole(ui.RoleButton, a.msg().SidebarWorkingShelf())
		if !ok {
			t.Fatal("missing Working drawer button")
		}
		return hdr.Bounds.Y
	}
	recentsY := func() float32 {
		t.Helper()
		hdr, ok := tt.Find(a.msg().SidebarRecentsShelf())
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
		click(t, tt, a.msg().SidebarWorkingShelf())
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

func writeToolCardsTestRepoFiles(t *testing.T, repoDir string) (mainPath, svcPath, srvPath, imgPath string) {
	t.Helper()
	mainPath = filepath.Join(repoDir, "main.go")
	svcPath = filepath.Join(repoDir, "internal", "codexsvc", "service.go")
	srvPath = filepath.Join(repoDir, "internal", "kongd", "server.go")
	imgPath = filepath.Join(repoDir, "preview.png")

	if err := os.MkdirAll(filepath.Dir(svcPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(srvPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repoDir, "dirA"), 0o755); err != nil {
		t.Fatal(err)
	}

	mainSrc := strings.Join([]string{
		"package main",
		"",
		"import \"fmt\"",
		"",
		"func main() {",
		"\tfmt.Println(\"hello kong\")",
		"}",
		"",
		"func alpha() int { return 1 }",
		"func beta() int { return 2 }",
		"func gamma() int { return 3 }",
		"func delta() int { return 4 }",
		"func epsilon() int { return 5 }",
		"// end of main.go",
	}, "\n") + "\n"
	if err := os.WriteFile(mainPath, []byte(mainSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	var svcBuf strings.Builder
	for i := 1; i <= 360; i++ {
		if i == 1 {
			svcBuf.WriteString("package codexsvc\n")
		} else if i == 71 {
			svcBuf.WriteString("func New(opts Options) (*Service, error) {\n")
		} else {
			fmt.Fprintf(&svcBuf, "// service line %d\n", i)
		}
	}
	if err := os.WriteFile(svcPath, []byte(svcBuf.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	var srvBuf strings.Builder
	for i := 1; i <= 960; i++ {
		switch i {
		case 1:
			srvBuf.WriteString("package kongd\n")
		case 792:
			srvBuf.WriteString("func (s *Server) serveWS() { cleanClose := false; _ = cleanClose }\n")
		case 888:
			srvBuf.WriteString("\t\ts.triggerShutdown()\n")
		default:
			fmt.Fprintf(&srvBuf, "// server line %d\n", i)
		}
	}
	if err := os.WriteFile(srvPath, []byte(srvBuf.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	var ccBuf strings.Builder
	for i := 1; i <= 955; i++ {
		switch i {
		case 1:
			ccBuf.WriteString("package main\n")
		case 923:
			ccBuf.WriteString("\tif svc := a.ensureLocalCodexSvc(); svc != nil {\n")
		case 939:
			ccBuf.WriteString("\t\ta.codex.ensureSessionView(sessionID).TurnError = err.Error()\n")
		default:
			fmt.Fprintf(&ccBuf, "// codex client line %d\n", i)
		}
	}
	if err := os.WriteFile(filepath.Join(repoDir, "codex_client.go"), []byte(ccBuf.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	var typesBuf strings.Builder
	for i := 1; i <= 180; i++ {
		if i == 1 {
			typesBuf.WriteString("package codexsvc\n")
		} else {
			fmt.Fprintf(&typesBuf, "// types line %d\n", i)
		}
	}
	if err := os.WriteFile(filepath.Join(repoDir, "internal", "codexsvc", "types.go"), []byte(typesBuf.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	var lcBuf strings.Builder
	for i := 1; i <= 260; i++ {
		switch i {
		case 1:
			lcBuf.WriteString("package kongd\n")
		case 43:
			lcBuf.WriteString("\tdefer resp.Body.Close()\n")
		case 93:
			lcBuf.WriteString("\tdefer lock.Close()\n")
		case 205:
			lcBuf.WriteString("\tdefer f.Close()\n")
		case 242:
			lcBuf.WriteString("\tc.Close(ctx)\n")
		default:
			fmt.Fprintf(&lcBuf, "// lifecycle line %d\n", i)
		}
	}
	if err := os.WriteFile(filepath.Join(repoDir, "internal", "kongd", "lifecycle.go"), []byte(lcBuf.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "file12.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	img := image.NewRGBA(image.Rect(0, 0, 24, 16))
	for y := 0; y < 16; y++ {
		for x := 0; x < 24; x++ {
			img.Set(x, y, color.RGBA{R: uint8(40 + x*6), G: uint8(110 + y*5), B: 230, A: 255})
		}
	}
	f, err := os.Create(imgPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, img); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	_ = f.Close()
	return mainPath, svcPath, srvPath, imgPath
}

func buildToolCardsQAItems(repoDir string) []*chat.AgentRenderItem {
	mainPath := filepath.Join(repoDir, "main.go")
	svcPath := filepath.Join(repoDir, "internal", "codexsvc", "service.go")
	agentClientPath := filepath.Join(repoDir, "codex_client.go")
	srvPath := filepath.Join(repoDir, "internal", "kongd", "server.go")

	var hist strings.Builder
	hist.WriteString("Previous architecture notes.\n\n")
	for i := 1; i <= 26; i++ {
		fmt.Fprintf(&hist, "%d. Prior timeline entry to ensure timeline overflow for disclosure lock verification.\n", i)
	}

	// Build 46-line compound search output: 28 service.go matches + non-match sed line +
	// separator + 2 unprefixed codex_client.go matches + 4 lifecycle.go + 10 server.go matches.
	var srchOut strings.Builder
	srchLines := []string{
		"71:func New(opts Options) (*Service, error) {",
		"101:func (s *Service) Index() IndexSnapshot {",
		"106:func (s *Service) AddProject(name, rootPath string) (Project, IndexSnapshot, error) {",
		"118:func (s *Service) RemoveProject(projectID string) (IndexSnapshot, error) {",
		"128:func (s *Service) CreateSession(projectID, title, model, effort string) (Session, IndexSnapshot, error) {",
	}
	for i := 0; i < 23; i++ {
		srchLines = append(srchLines, fmt.Sprintf("%d:if sess.ThreadID != \"\" { _ = sess.ThreadID }", 140+i*7))
	}
	srchLines = append(srchLines,
		"package codexsvc",
		"...",
		"923:\tif svc := a.ensureLocalCodexSvc(); svc != nil {",
		"939:\t\ta.codex.ensureSessionView(sessionID).TurnError = err.Error()",
		"internal/kongd/lifecycle.go:43:\tdefer resp.Body.Close()",
		"internal/kongd/lifecycle.go:93:\tdefer lock.Close()",
		"internal/kongd/lifecycle.go:205:\tdefer f.Close()",
		"internal/kongd/lifecycle.go:242:\tc.Close(ctx)",
		"internal/kongd/server.go:792: cleanClose := false",
		"internal/kongd/server.go:796: var ce *WSCloseError",
		"internal/kongd/server.go:797: if errors.As(err, &ce) && ce.Code == WSCloseNormal {",
		"internal/kongd/server.go:798: cleanClose = true",
		"internal/kongd/server.go:803: _ = cc.ws.CloseWithStatus(WSCloseUnsupportedData, \"protocol error\")",
		"internal/kongd/server.go:837: s.onControlConnExit(cc, cleanClose)",
		"internal/kongd/server.go:850: func (s *Server) onControlConnExit(cc *controlConn, cleanClose bool) {",
		"internal/kongd/server.go:863: if cleanClose {",
		"internal/kongd/server.go:888: s.triggerShutdown()",
		"internal/kongd/server.go:941: go s.triggerShutdown()",
	)
	srchOut.WriteString(strings.Join(srchLines, "\n"))

	var readOut strings.Builder
	for i := 1; i <= 14; i++ {
		if i > 1 {
			readOut.WriteByte('\n')
		}
		if i == 1 {
			readOut.WriteString("1: package main")
		} else if i == 14 {
			readOut.WriteString("14: // end of main.go")
		} else {
			fmt.Fprintf(&readOut, "%d: func helper%d() int { return %d }", i, i, i)
		}
	}

	lsEntries := []string{
		"main.go", "dirA/", "file03.go", "file04.go", "file05.go", "file06.go", "file07.go",
		"file08.go", "file09.go", "file10.go", "file11.go", "file12.go", "go.mod", "README.md",
	}

	var shOut strings.Builder
	shLines := []string{"FAIL\tkong/cmd [build failed]", "error: assertion failed in tool card test"}
	for i := 3; i <= 12; i++ {
		shLines = append(shLines, fmt.Sprintf("detail line %02d: diagnostic stack frame", i))
	}
	shOut.WriteString(strings.Join(shLines, "\n"))

	longDiff := strings.Join([]string{
		"--- a/main.go",
		"+++ b/main.go",
		"@@ -5,6 +5,8 @@",
		" func main() {",
		"-\tfmt.Println(\"old\")",
		"+\tfmt.Println(\"hello kong\")",
		"+\t// updated greeting",
		" }",
		"@@ -10,4 +12,6 @@",
		"-func beta() int { return 0 }",
		"+func beta() int { return 2 }",
		"+func gamma() int { return 3 }",
		"+func delta() int { return 4 }",
		" // keep footer",
		"+// added line 14",
	}, "\n")

	clientDiff := strings.Join([]string{
		"@@ -920,6 +920,8 @@",
		" func (a *app) syncCodex() {",
		"-\t// legacy ensure",
		"+\tif svc := a.ensureLocalCodexSvc(); svc != nil {",
		"+\t\tsvc.Ping()",
		" \t}",
		"@@ -936,4 +938,6 @@",
		"-\tsv.TurnError = \"\"",
		"+\ta.codex.ensureSessionView(sessionID).TurnError = err.Error()",
		"+\ta.markDirty()",
		"+\treturn",
		" // end client chunk",
		"+// sticky nav sync",
	}, "\n")

	serverDiff := strings.Join([]string{
		"@@ -790,6 +790,8 @@",
		" func (s *Server) serveWS() {",
		"-\tcleanClose := true",
		"+\tcleanClose := false",
		"+\t_ = cleanClose",
		" }",
		"@@ -884,4 +886,6 @@",
		"-\t// noop shutdown",
		"+\ts.triggerShutdown()",
		"+\ts.log.Info(\"closing\")",
		"+\ts.flush()",
		" // keep tail",
		"+// end server chunk",
	}, "\n")

	mcpArgs := "{\n  \"query\": \"tool card\",\n  \"repo\": \"kong\",\n  \"state\": \"open\",\n  \"limit\": 20,\n  \"labels\": [\"ui\", \"codex\"],\n  \"sort\": \"updated\"\n}"
	mcpOut := "{\n  \"total\": 2,\n  \"items\": [\n    {\"id\": 101, \"title\": \"Specialized tool cards\"},\n    {\"id\": 102, \"title\": \"Compact preview\"},\n    {\"id\": 103, \"title\": \"More button\"},\n    {\"id\": 104, \"title\": \"Click to preview\"},\n    {\"id\": 105, \"title\": \"Done\"}\n  ]\n}"

	wsOut := strings.Join([]string{
		"1. https://example.com/mygo/scroll-physics — Scroll anchoring patterns",
		"2. https://example.com/mygo/disclosure — Progressive height transition",
		"3. https://example.com/reference/tokens — Light and dark surface palette",
		"4. https://example.com/codex/tools — Specialized tool cards",
		"5. https://example.com/ui/richtext — Tokenized code spans",
		"6. https://example.com/ui/motion — Reduce motion handling",
		"7. https://example.com/codex/diff — Unified hunk parsing",
		"8. https://example.com/codex/mcp — Structured JSON preview",
		"9. https://example.com/codex/plan — Checklist progress badges",
	}, "\n")

	planText := strings.Join([]string{
		"Implementation plan:",
		"- [x] Enrich codexsvc tool metadata",
		"- [x] Sync en/zh-Hans i18n catalog",
		"- [x] Build specialized the reference app card renderers",
		"- [>] Verify progressive More disclosure",
		"- [ ] Audit Stage 1 headless PNG snapshots",
		"- [ ] Verify Search jump to split preview",
		"- [ ] Run Stage 2 remote-mac cua-pool pass",
		"- [ ] Verify ReduceMotion instant settle",
		"- [ ] Install final local bundle",
	}, "\n")

	collabPrompt := strings.Join([]string{
		"Inspect search card layout",
		"Check compact 5+2 windowing",
		"Verify downward scroll anchor lock",
		"Confirm diff syntax tokenization",
		"Check live locale toggle",
		"Verify narrow 720x480 geometry",
	}, "\n")
	collabOut := strings.Join([]string{
		"agent-1 [completed]: Verified search grouping",
		"agent-2 [completed]: Verified compact footer",
		"agent-3 [completed]: Verified diff hunk gutter",
		"agent-4 [completed]: Verified image thumbnail badge",
		"agent-5 [completed]: Verified MCP JSON colors",
		"agent-6 [completed]: All checks green",
	}, "\n")

	_, _, _, _ = agentClientPath, srvPath, clientDiff, serverDiff
	exitTwo := int32(2)
	return []*chat.AgentRenderItem{
		{ID: "u0", TurnID: "tc0", Kind: "user", Completed: true, Status: "completed", Text: "Show prior history."},
		{ID: "a0", TurnID: "tc0", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", DurationMs: 400, Text: hist.String()},
		{ID: "u1", TurnID: "tc1", Kind: "user", Completed: true, Status: "completed", Text: "Understand this project."},
		{ID: "th1", TurnID: "tc1", Kind: "thought", Completed: true, Status: "completed", DurationMs: 1200, ThoughtText: "Inspecting lifecycle and diffs."},
		{
			ID: "srch1", TurnID: "tc1", Kind: "command", Completed: true, Status: "completed", DurationMs: 300,
			Command: "rg -n 'func .*|Approval|approval|ServerRequest|RequestApproval|ThreadID|context.Background|interrupt|Interrupt' internal/codexsvc/service.go | head -110; sed -n '1,3p' internal/codexsvc/types.go; rg -n 'localSvc|ensureLocalCodexSvc|Disconnected|turnError|optimistic' codex_client.go; rg -n 'codex|Close|Shutdown' internal/kongd/lifecycle.go internal/kongd/server.go",
			Actions: []agentproto.CommandActionMeta{{
				Kind:  "search",
				Query: "func .*|Approval|ThreadID|interrupt|Interrupt",
				Path:  svcPath,
			}},
			Output: srchOut.String(),
		},
		{
			ID: "read1", TurnID: "tc1", Kind: "command", Completed: true, Status: "completed", DurationMs: 120,
			Command: "sed -n '1,14p' main.go",
			Actions: []agentproto.CommandActionMeta{{Kind: "read", Path: mainPath, Name: "main.go"}},
			Output:  readOut.String(),
		},
		{
			ID: "ls1", TurnID: "tc1", Kind: "command", Completed: true, Status: "completed", DurationMs: 90,
			Command: "ls -la",
			Actions: []agentproto.CommandActionMeta{{Kind: "list_files", Path: repoDir, Name: "."}},
			Output:  strings.Join(lsEntries, "\n"),
		},
		{
			ID: "sh1", TurnID: "tc1", Kind: "command", Completed: true, Status: "failed", DurationMs: 1100,
			ExitCode: &exitTwo,
			Command:  "go test ./internal/codexsvc/...",
			Output:   shOut.String(),
		},
		{
			ID: "fc1", TurnID: "tc1", Kind: "file_change", Completed: true, Status: "completed", DurationMs: 250,
			Changes: []agentproto.FileChangeMeta{{
				Path: mainPath, Kind: "update", Additions: 7, Deletions: 2, Diff: longDiff,
			}},
		},
		{
			ID: "mcp1", TurnID: "tc1", Kind: "mcp_tool", Completed: true, Status: "completed", DurationMs: 420,
			ToolServer: "github", ToolName: "search_issues", Query: mcpArgs, Output: mcpOut,
		},
		{
			ID: "ws1", TurnID: "tc1", Kind: "web_search", Completed: true, Status: "completed", DurationMs: 310,
			Query: "mygo scrollable disclosure physics", Output: wsOut,
		},
		{
			ID: "img1", TurnID: "tc1", Kind: "image_view", Completed: true, Status: "completed", DurationMs: 80,
			Query: "preview.png",
		},
		{
			ID: "plan1", TurnID: "tc1", Kind: "plan", Completed: true, Status: "completed", DurationMs: 110,
			Text: planText,
		},
		{
			ID: "collab1", TurnID: "tc1", Kind: "collab", Completed: true, Status: "completed", DurationMs: 180,
			ToolName: "explorer", Query: "gpt-6.1-mini", Text: collabPrompt, Output: collabOut,
		},
		{
			ID: "fc_multi", TurnID: "tc1", Kind: "file_change", Completed: true, Status: "completed", DurationMs: 280,
			Changes: []agentproto.FileChangeMeta{
				{Path: mainPath, Kind: "update", Additions: 7, Deletions: 2, Diff: longDiff},
				{Path: agentClientPath, Kind: "update", Additions: 5, Deletions: 2, Diff: clientDiff},
				{Path: srvPath, Kind: "update", Additions: 5, Deletions: 2, Diff: serverDiff},
			},
		},
		{ID: "a1", TurnID: "tc1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", DurationMs: 2600, Text: "Verified all tool card renderers cleanly."},
	}
}

func TestAgentToolCardsSpecializedRenderingAndProgressiveMore(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	_, _, srvPath, _ := writeToolCardsTestRepoFiles(t, h.repoDir)

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionSnappy)
	a.setTestAgentService(h.svc)
	a.chatCtrl().State.ProviderStat.DaemonLoaded = true
	a.chatCtrl().State.ProviderStat.Daemon = agentproto.DaemonStatus{Running: true, CodexPath: "/opt/homebrew/bin/codex"}

	proj, _, err := h.svc.AddProject("Kong-Tools", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Tool Cards QA", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	winW, winH := 1100, 760
	tt := newTester(t, a)
	tt.SetSize(winW, winH)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Items = buildToolCardsQAItems(h.repoDir)
	sv.Disclosures.TurnDurationMs["tc1"] = 2600
	sv.ContentSeq++
	tt.Frame()

	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	if !pv.Creating.PinnedBottom || pv.Scroll.MaxY <= 100 {
		t.Fatalf("expected overflowing pinned timeline: pinned=%v maxY=%.1f", pv.Creating.PinnedBottom, pv.Scroll.MaxY)
	}

	revealBtn := func(label string) ui.AccessInfo {
		t.Helper()
		sx := float32(winW) * 0.65
		sy := float32(winH) * 0.45
		for attempt := 0; attempt < 28; attempt++ {
			if info, ok := tt.AccessByRole(ui.RoleButton, label); ok {
				if info.Bounds.Y >= 56 && info.Bounds.Y+info.Bounds.H <= float32(winH)-170 {
					return info
				}
				if info.Bounds.Y < 56 {
					tt.Scroll(sx, sy, 0, -140)
				} else {
					tt.Scroll(sx, sy, 0, 140)
				}
			} else {
				tt.Scroll(sx, sy, 0, 160)
			}
			tt.Frame()
			tt.Advance(40 * time.Millisecond)
			tt.Frame()
		}
		info, ok := tt.AccessByRole(ui.RoleButton, label)
		if !ok {
			t.Fatalf("missing button %q, texts=%v", label, tt.Texts())
		}
		return info
	}
	clickBtn := func(label string) {
		t.Helper()
		b := revealBtn(label)
		cx := b.Bounds.X + b.Bounds.W/2
		if b.Bounds.W > 140 {
			cx = b.Bounds.X + 48
		}
		tt.ClickAt(cx, b.Bounds.Y+b.Bounds.H/2)
		tt.Frame()
	}
	findPopupBtn := func(name string) (ui.Rect, bool) {
		all := tt.AccessAll()
		var pop ui.Rect
		hasPop := false
		for _, info := range all {
			if info.Role == ui.RolePopup {
				pop = info.Bounds
				hasPop = true
				break
			}
		}
		if !hasPop {
			return ui.Rect{}, false
		}
		for _, info := range all {
			if info.Role == ui.RoleButton && info.Name == name &&
				info.Bounds.X >= pop.X-1 && info.Bounds.X+info.Bounds.W <= pop.X+pop.W+1 &&
				info.Bounds.Y >= pop.Y-1 && info.Bounds.Y+info.Bounds.H <= pop.Y+pop.H+1 {
				return info.Bounds, true
			}
		}
		return ui.Rect{}, false
	}

	// Open the trace rail (settled -> click Read 1, edited 4 · 11 steps).
	var traceLabel string
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && strings.HasPrefix(info.Name, "Read 1, edited 4") {
			traceLabel = info.Name
			break
		}
	}
	if traceLabel == "" {
		t.Fatalf("missing turn trace toggle button, texts=%v", tt.Texts())
	}
	clickBtn(traceLabel)
	tt.Advance(260 * time.Millisecond)
	tt.Frame()

	// 1. Search card: compact first expand -> 44 matches + Show 39 more lines + downward anchor on More.
	srchLabel := "Searched func .*|Approval|ThreadID|interrupt|Interrupt"
	clickBtn(srchLabel)
	tt.Advance(260 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("44 matches") || !tt.HasText("Show 39 more lines") {
		t.Fatalf("expected compact Search card badge & footer, texts=%v", tt.Texts())
	}
	if tt.HasText("cleanClose := false") {
		t.Fatal("expected middle line cleanClose := false to stay hidden in compact Search preview")
	}

	// Verify downward scroll anchoring while expanding Search More under Snappy motion.
	moreBtn := revealBtn("Show 39 more lines")
	srchHdrBefore, ok := tt.AccessByRole(ui.RoleButton, srchLabel)
	if !ok {
		t.Fatal("missing search step header before More click")
	}
	hdrYBefore := srchHdrBefore.Bounds.Y
	scrollYBefore := pv.Scroll.Y
	maxYCompact := pv.Scroll.MaxY
	tt.ClickAt(moreBtn.Bounds.X+moreBtn.Bounds.W/2, moreBtn.Bounds.Y+moreBtn.Bounds.H/2)
	sawIntermediateGrowth := false
	for frame := 0; frame < 16; frame++ {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
		srchNow, ok := tt.AccessByRole(ui.RoleButton, srchLabel)
		if !ok {
			t.Fatalf("frame %d: missing search step header", frame)
		}
		if math.Abs(float64(srchNow.Bounds.Y-hdrYBefore)) > 0.5 {
			t.Fatalf("frame %d: search step header shifted from %.1f to %.1f", frame, hdrYBefore, srchNow.Bounds.Y)
		}
		if math.Abs(float64(pv.Scroll.Y-scrollYBefore)) > 0.5 {
			t.Fatalf("frame %d: scroll.Y shifted from %.1f to %.1f", frame, scrollYBefore, pv.Scroll.Y)
		}
		if pv.Scroll.MaxY > maxYCompact+20 {
			sawIntermediateGrowth = true
		}
	}
	if !sawIntermediateGrowth && sv.ToolScrollState("srch1").MaxY <= 200 {
		t.Fatalf("expected expanding More to grow the tool body from %.1f, got timeline=%.1f inner=%.1f", maxYCompact, pv.Scroll.MaxY, sv.ToolScrollState("srch1").MaxY)
	}
	if !tt.HasText("cleanClose := false") || !tt.HasText("Show less") {
		t.Fatalf("expected full Search view with middle match and Show less footer, texts=%v", tt.Texts())
	}

	// Verify the expanded Search card stays capped (~240pt viewport), pins sticky headers, and scrolls internally.
	srchScroll := sv.ToolScrollState("srch1")
	if srchScroll.MaxY <= 200 || srchScroll.Y != 0 {
		t.Fatalf("expected overflowing inner scroll at Y=0 MaxY>200, got %+v", *srchScroll)
	}
	jumpBtn, ok := tt.AccessByRole(ui.RoleButton, "Jump to file 1/4")
	if !ok {
		t.Fatalf("missing sticky Jump to file 1/4 button, texts=%v", tt.Texts())
	}
	stickyTopY := jumpBtn.Bounds.Y
	lessBtn := revealBtn("Show less")
	srchHdrAfter, _ := tt.AccessByRole(ui.RoleButton, srchLabel)
	cardHeight := lessBtn.Bounds.Y + lessBtn.Bounds.H - srchHdrAfter.Bounds.Y
	if cardHeight > 380 {
		t.Fatalf("expected capped Search card height <= 380pt, got %.1f", cardHeight)
	}

	// Touchpad + wheel inside the Search scroll viewport move only srchScroll, keeping sticky header pinned and pv.scroll locked.
	outerBeforeInner := pv.Scroll.Y
	cardMidX := lessBtn.Bounds.X + lessBtn.Bounds.W*0.5
	cardMidY := lessBtn.Bounds.Y - 70
	tt.Move(cardMidX, cardMidY)
	tt.Scroll(cardMidX, cardMidY, 0, 120)
	tt.Frame()
	if srchScroll.Y < 80 {
		t.Fatalf("expected touchpad scroll inside card to advance inner Y>=80, got %.1f (maxY=%.1f)", srchScroll.Y, srchScroll.MaxY)
	}
	if math.Abs(float64(pv.Scroll.Y-outerBeforeInner)) > 0.5 {
		t.Fatalf("expected outer scroll Y=%.1f unchanged during inner scroll, got %.1f", outerBeforeInner, pv.Scroll.Y)
	}
	jumpBtnMid, ok := tt.AccessByRole(ui.RoleButton, "Jump to file 1/4")
	if !ok || jumpBtnMid.Bounds.Y > stickyTopY+1.0 || jumpBtnMid.Bounds.Y < srchHdrAfter.Bounds.Y-1.0 {
		t.Fatalf("expected sticky Jump to file 1/4 to stay inside the card header, initial=%.1f header=%.1f ok=%v got=%+v", stickyTopY, srchHdrAfter.Bounds.Y, ok, jumpBtnMid.Bounds)
	}
	yAfterTouch := srchScroll.Y
	tt.Wheel(cardMidX, cardMidY, 0, 120)
	tt.Advance(260 * time.Millisecond)
	tt.Frame()
	if srchScroll.Y <= yAfterTouch {
		t.Fatalf("expected mouse wheel inside card to scroll past %.1f, got %.1f", yAfterTouch, srchScroll.Y)
	}
	if math.Abs(float64(pv.Scroll.Y-outerBeforeInner)) > 0.5 {
		t.Fatalf("expected outer scroll Y=%.1f unchanged during inner wheel glide, got %.1f", outerBeforeInner, pv.Scroll.Y)
	}

	// Popover quick-jump with smooth animation glide (Snappy) to internal/kongd/server.go (4/4).
	curJumpBtn, ok := tt.AccessByRole(ui.RoleButton, "Jump to file 1/4")
	if !ok {
		t.Fatal("missing Jump to file 1/4 before popover open")
	}
	tt.ClickAt(curJumpBtn.Bounds.X+curJumpBtn.Bounds.W/2, curJumpBtn.Bounds.Y+curJumpBtn.Bounds.H/2)
	tt.Frame()
	srvOpt, ok := findPopupBtn("internal/kongd/server.go")
	if !ok {
		t.Fatalf("missing internal/kongd/server.go option inside quick-jump popover, texts=%v", tt.Texts())
	}
	tt.ClickAt(srvOpt.X+srvOpt.W/2, srvOpt.Y+srvOpt.H/2)
	for i := 0; i < 20; i++ {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	if _, stillOpen := tt.AccessByRole(ui.RolePopup, "Jump to file"); stillOpen {
		t.Fatal("expected quick-jump popover to close after selection")
	}
	jump4, ok := tt.AccessByRole(ui.RoleButton, "Jump to file 4/4")
	cardTop := srchHdrAfter.Bounds.Y
	if !ok || jump4.Bounds.Y < cardTop-1.5 || jump4.Bounds.Y > cardTop+120 {
		t.Fatalf("expected Jump to file 4/4 inside the card header band near Y=%.1f, ok=%v got=%+v", cardTop, ok, jump4.Bounds)
	}
	if jump4.Bounds.Y > cardTop+1.5 {
		if jump3, ok3 := tt.AccessByRole(ui.RoleButton, "Jump to file 3/4"); !ok3 || jump3.Bounds.Y < cardTop-1.5 || jump3.Bounds.Y > cardTop+120 {
			t.Fatalf("expected preceding Jump to file 3/4 inside the card header band near Y=%.1f, ok=%v got=%+v", cardTop, ok3, jump3.Bounds)
		}
	}
	if math.Abs(float64(pv.Scroll.Y-outerBeforeInner)) > 0.5 {
		t.Fatalf("expected outer scroll Y=%.1f unchanged during quick-jump glide, got %.1f", outerBeforeInner, pv.Scroll.Y)
	}
	srvMatchBtn, ok := tt.AccessByRole(ui.RoleButton, "internal/kongd/server.go:792")
	if !ok {
		t.Fatal("missing internal/kongd/server.go:792 button inside jumped Search card")
	}
	if srvMatchBtn.Bounds.Y+srvMatchBtn.Bounds.H > lessBtn.Bounds.Y+1 || srvMatchBtn.Bounds.Y < srchHdrAfter.Bounds.Y+40 {
		t.Fatalf("expected server.go:792 within card scroll viewport [%.1f..%.1f], got %+v", srchHdrAfter.Bounds.Y+40, lessBtn.Bounds.Y, srvMatchBtn.Bounds)
	}
	tt.ClickAt(srvMatchBtn.Bounds.X+srvMatchBtn.Bounds.W*0.4, srvMatchBtn.Bounds.Y+srvMatchBtn.Bounds.H*0.5)
	tt.Frame()
	var previewBlkID string
	for id, blk := range a.wsCtrl().EnsureLayout().Blocks {
		if blk != nil && blk.Kind == blockKindFilePreview {
			previewBlkID = id
			break
		}
	}
	if previewBlkID == "" {
		t.Fatal("expected clicking search match row to open split filePreview")
	}
	wantSrvPath, _ := filepath.EvalSymlinks(srvPath)
	if snap, ok := a.explorer().PreviewSnapshot(previewBlkID); !ok || (snap.Path != wantSrvPath && snap.Path != srvPath) || snap.TargetLine != 792 {
		t.Fatalf("expected split preview path=%q line=792, got path=%q line=%d ok=%v", wantSrvPath, snap.Path, snap.TargetLine, ok)
	}
	a.wsCtrl().EnsureLayout().CloseBlock(previewBlkID)
	tt.Frame()

	// Animation Style: Off -> instant 1-frame jump to compound-attributed codex_client.go (2/4) & click line 923.
	a.motion = int(kit.MotionOff)
	jump4Now, ok := tt.AccessByRole(ui.RoleButton, "Jump to file 4/4")
	if !ok {
		t.Fatal("missing Jump to file 4/4 before Animation Off jump")
	}
	tt.ClickAt(jump4Now.Bounds.X+jump4Now.Bounds.W/2, jump4Now.Bounds.Y+jump4Now.Bounds.H/2)
	tt.Frame()
	ccOpt, ok := findPopupBtn("codex_client.go")
	if !ok {
		t.Fatalf("missing codex_client.go option inside quick-jump popover, texts=%v", tt.Texts())
	}
	tt.ClickAt(ccOpt.X+ccOpt.W/2, ccOpt.Y+ccOpt.H/2)
	tt.Frame()
	if _, stillOpen := tt.AccessByRole(ui.RolePopup, "Jump to file"); stillOpen {
		t.Fatal("expected quick-jump popover to close in 1 frame under Animation Off")
	}
	jump2, ok := tt.AccessByRole(ui.RoleButton, "Jump to file 2/4")
	cardTop2 := srchHdrAfter.Bounds.Y
	if !ok || jump2.Bounds.Y < cardTop2-1.5 || jump2.Bounds.Y > cardTop2+120 {
		t.Fatalf("expected Animation Off jump to Jump to file 2/4 inside the card header band near Y=%.1f, ok=%v got=%+v", cardTop2, ok, jump2.Bounds)
	}
	ccMatchBtn, ok := tt.AccessByRole(ui.RoleButton, "codex_client.go:923")
	if !ok {
		t.Fatal("missing compound-attributed codex_client.go:923 button")
	}
	tt.ClickAt(ccMatchBtn.Bounds.X+ccMatchBtn.Bounds.W*0.4, ccMatchBtn.Bounds.Y+ccMatchBtn.Bounds.H*0.5)
	tt.Frame()
	agentClientPath := filepath.Join(h.repoDir, "codex_client.go")
	wantCCPath, _ := filepath.EvalSymlinks(agentClientPath)
	ccPreviewID := ""
	for id, blk := range a.wsCtrl().EnsureLayout().Blocks {
		if blk != nil && blk.Kind == blockKindFilePreview {
			ccPreviewID = id
			break
		}
	}
	if ccPreviewID == "" {
		t.Fatal("expected clicking codex_client.go:923 to open split filePreview")
	}
	if snap, ok := a.explorer().PreviewSnapshot(ccPreviewID); !ok || (snap.Path != wantCCPath && snap.Path != agentClientPath) || snap.TargetLine != 923 {
		t.Fatalf("expected split preview path=%q line=923, got path=%q line=%d ok=%v", wantCCPath, snap.Path, snap.TargetLine, ok)
	}
	a.wsCtrl().EnsureLayout().CloseBlock(ccPreviewID)
	tt.Frame()
	a.motion = int(kit.MotionSnappy)

	// Click Show less -> returns to compact view cleanly and resets inner scroll Y back to 0.
	clickBtn("Show less")
	tt.Advance(260 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("Show 39 more lines") || tt.HasText("cleanClose := false") {
		t.Fatalf("expected Show less to collapse back to compact Search preview, texts=%v", tt.Texts())
	}
	if srchScroll.Y != 0 {
		t.Fatalf("expected Show less collapse to reset inner scroll Y=0, got %.1f", srchScroll.Y)
	}

	// Natural spring & MotionOff/ReduceMotion checks on More.
	a.motion = int(kit.MotionNatural)
	clickBtn("Show 39 more lines")
	tt.Frame()
	if !pv.ScrollAnchor.DisclosureAnimating {
		// Advance once if needed; Natural is multi-frame (>16ms settle).
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	tt.Advance(450 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("Show less") {
		t.Fatal("expected Natural spring More expansion to complete")
	}
	clickBtn("Show less")
	tt.Advance(450 * time.Millisecond)
	tt.Frame()

	a.motion = int(kit.MotionOff)
	clickBtn("Show 39 more lines")
	if !tt.HasText("cleanClose := false") || !tt.HasText("Show less") {
		t.Fatal("MotionOff More expand did not settle in 1 frame")
	}

	// Closing and re-opening outer step resets More state & inner scroll back to compact preview.
	clickBtn(srchLabel)
	clickBtn(srchLabel)
	if !tt.HasText("Show 39 more lines") || tt.HasText("cleanClose := false") {
		t.Fatal("expected re-opening outer search step to start in compact preview")
	}
	clickBtn(srchLabel)

	// 2. Read card -> Go badge, line gutter, Show 7 more lines, clickable header.
	clickBtn("Read main.go")
	if !tt.HasText("Go") || !tt.HasText("Show 7 more lines") {
		t.Fatalf("expected Read card Go badge & Show 7 more lines, texts=%v", tt.Texts())
	}
	clickBtn("Show 7 more lines")
	if !tt.HasText("Show less") || !tt.HasText("func helper13() int { return 13 }") {
		t.Fatalf("expected expanded Read card full lines, texts=%v", tt.Texts())
	}
	clickBtn("main.go")
	for id, blk := range a.wsCtrl().EnsureLayout().Blocks {
		if blk != nil && blk.Kind == blockKindFilePreview {
			a.wsCtrl().EnsureLayout().CloseBlock(id)
			tt.Frame()
		}
	}
	clickBtn("Read main.go")

	// 3. List files card -> 14 items badge + Show 6 more lines + clickable file entry.
	clickBtn("Listed .")
	if !tt.HasText("14 items") || !tt.HasText("Show 6 more lines") {
		t.Fatalf("expected ListFiles badge & Show 6 more lines, texts=%v", tt.Texts())
	}
	clickBtn("Show 6 more lines")
	if !tt.HasText("file12.go") || !tt.HasText("Show less") {
		t.Fatalf("expected full ListFiles items, texts=%v", tt.Texts())
	}
	lsScroll := sv.ToolScrollState("ls1")
	if lsScroll.MaxY <= 0 {
		t.Fatalf("expected overflowing ListFiles scroll MaxY>0, got %+v", *lsScroll)
	}
	lsScroll.Y = lsScroll.MaxY
	tt.Frame()
	clickBtn("file12.go")
	foundListPreview := false
	for id, blk := range a.wsCtrl().EnsureLayout().Blocks {
		if blk != nil && blk.Kind == blockKindFilePreview {
			foundListPreview = true
			a.wsCtrl().EnsureLayout().CloseBlock(id)
			tt.Frame()
		}
	}
	if !foundListPreview {
		t.Fatal("expected clicking ListFiles file entry to open split filePreview")
	}
	clickBtn("Listed .")

	// 4. Shell card -> exit 2 + direct scrollable output + ~/dir $ cmd header + Copy Output 1500ms timer.
	clickBtn("Ran go test ./internal/codexsvc/...")
	if !tt.HasText("exit 2") || !tt.HasText("detail line 08: diagnostic stack frame") {
		t.Fatalf("expected Shell card exit 2 & direct scrollable output, texts=%v", tt.Texts())
	}
	clickBtn("Copy Output")
	if !strings.Contains(tt.Clipboard(), "FAIL\tkong/cmd [build failed]") {
		t.Fatalf("unexpected shell Copy Output clipboard: %q", tt.Clipboard())
	}
	tt.Advance(1600 * time.Millisecond)
	tt.Frame()
	clickBtn("Ran go test ./internal/codexsvc/...")

	// 5. File change diff card -> +7/-2, Show 5 more lines, More -> full diff.
	clickBtn("Edited main.go")
	if !tt.HasText("+7") || !tt.HasText("-2") || !tt.HasText("Show 5 more lines") {
		t.Fatalf("expected FileChange compact diff card, texts=%v", tt.Texts())
	}
	clickBtn("Show 5 more lines")
	if !tt.HasText("// added line 14") || !tt.HasText("Show less") {
		t.Fatalf("expected FileChange full diff lines after More, texts=%v", tt.Texts())
	}
	clickBtn("Edited main.go")

	// 6. MCP card -> github server badge, Parameters + Output sections, Show 8 more lines.
	clickBtn("Called github.search_issues")
	if !tt.HasText("github") || !tt.HasText("Parameters") || !tt.HasText("Output") || !tt.HasText("Show 8 more lines") {
		t.Fatalf("expected MCP specialized card sections, texts=%v", tt.Texts())
	}
	clickBtn("Show 8 more lines")
	if !tt.HasText("Click to preview") || !tt.HasText("Show less") {
		t.Fatalf("expected full MCP JSON output, texts=%v", tt.Texts())
	}
	clickBtn("Called github.search_issues")

	// 7. Web search card -> query + URL list + Show 4 more lines.
	clickBtn("Searched web: mygo scrollable disclosure physics")
	if !tt.HasText("Show 4 more lines") {
		t.Fatalf("expected WebSearch compact Show 4 more lines, texts=%v", tt.Texts())
	}
	clickBtn("Show 4 more lines")
	if !tt.HasText("https://example.com/codex/plan") || !tt.HasText("Checklist progress badges") {
		t.Fatalf("expected full WebSearch results, texts=%v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleLink, "https://example.com/codex/plan"); !ok {
		t.Fatalf("expected rendered WebSearch link node for https://example.com/codex/plan")
	}
	clickBtn("Searched web: mygo scrollable disclosure physics")

	// 8. The image is visible without expanding its step and opens a lightbox.
	imageButton := a.msg().AgentPreviewFileTooltip("preview.png")
	if !tt.HasText("24×16") {
		t.Fatalf("expected ImageView card dimension badge, texts=%v", tt.Texts())
	}
	clickBtn(imageButton)
	if preview := a.media().ImagePreview; !preview.Open || preview.Label != "preview.png" || preview.Width != 24 || preview.Height != 16 {
		t.Fatalf("expected the viewed image in the lightbox, got open=%v name=%q size=%dx%d", preview.Open, preview.Label, preview.Width, preview.Height)
	}
	for _, blk := range a.wsCtrl().EnsureLayout().Blocks {
		if blk != nil && blk.Kind == blockKindFilePreview {
			t.Fatal("clicking the viewed image thumbnail opened a split")
		}
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.media().ImagePreview.Open {
		t.Fatal("expected Escape to close the viewed image lightbox")
	}
	clickBtn("Viewed image preview.png")
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, imageButton); ok {
		t.Fatal("expected the thumbnail to hide after collapsing its step")
	}
	clickBtn("Viewed image preview.png")
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, imageButton); !ok {
		t.Fatal("expected the thumbnail after reopening its step")
	}
	clickBtn("Viewed image preview.png")

	// 9. Plan card -> Tasks 3/9 · Verify progressive More disclosure + Show 3 more lines.
	planStepLabel := "Tasks 3/9 · Verify progressive More disclosure"
	clickBtn(planStepLabel)
	if !tt.HasText("Show 3 more lines") {
		t.Fatalf("expected Plan card Show 3 more lines, texts=%v", tt.Texts())
	}
	clickBtn("Show 3 more lines")
	if !tt.HasText("Install final local bundle") || !tt.HasText("Show less") {
		t.Fatalf("expected expanded Plan card steps, texts=%v", tt.Texts())
	}
	clickBtn(planStepLabel)

	// 10. Collab card -> explorer + gpt-6.1-mini badge + Task + Output + Show 4 more lines.
	clickBtn("Agent: explorer")
	if !tt.HasText("gpt-6.1-mini") || !tt.HasText("Task") || !tt.HasText("Output") || !tt.HasText("Show 4 more lines") {
		t.Fatalf("expected Collab card badges & sections, texts=%v", tt.Texts())
	}
	clickBtn("Show 4 more lines")
	if !tt.HasText("agent-6 [completed]: All checks green") {
		t.Fatalf("expected full Collab output after More, texts=%v", tt.Texts())
	}
	clickBtn("Agent: explorer")

	// 10b. Multi-file Diff card -> sticky section headers & 1/3 -> 3/3 quick-jump without shifting timeline.
	a.motion = int(kit.MotionSnappy)
	clickBtn("Edited 3 files")
	if !tt.HasText("Show 31 more lines") {
		t.Fatalf("expected Multi-file Diff compact Show 31 more lines, texts=%v", tt.Texts())
	}
	clickBtn("Show 31 more lines")
	tt.Advance(260 * time.Millisecond)
	tt.Frame()
	fcJump1 := revealBtn("Jump to file 1/3")
	fcStickyY := fcJump1.Bounds.Y
	outerFcBefore := pv.Scroll.Y
	tt.ClickAt(fcJump1.Bounds.X+fcJump1.Bounds.W/2, fcJump1.Bounds.Y+fcJump1.Bounds.H/2)
	tt.Frame()
	fcSrvOpt, ok := findPopupBtn("internal/kongd/server.go")
	if !ok {
		t.Fatalf("missing internal/kongd/server.go in multi-file Diff popover, texts=%v", tt.Texts())
	}
	tt.ClickAt(fcSrvOpt.X+fcSrvOpt.W/2, fcSrvOpt.Y+fcSrvOpt.H/2)
	tt.Advance(260 * time.Millisecond)
	tt.Frame()
	fcJump3, ok := tt.AccessByRole(ui.RoleButton, "Jump to file 3/3")
	fcJump2Dbg, ok2Dbg := tt.AccessByRole(ui.RoleButton, "Jump to file 2/3")
	fcScDbg := sv.ToolScrollState("fc_multi")
	if math.Abs(float64(pv.Scroll.Y-outerFcBefore)) > 0.5 {
		t.Fatalf("expected outer scroll Y=%.1f unchanged during multi-file Diff jump, got %.1f (fcScroll=%+v j1=%+v j2=%v:%+v j3=%v:%+v)", outerFcBefore, pv.Scroll.Y, *fcScDbg, fcJump1.Bounds, ok2Dbg, fcJump2Dbg.Bounds, ok, fcJump3.Bounds)
	}
	if !ok || fcJump3.Bounds.Y < fcStickyY-1.5 || fcJump3.Bounds.Y > fcStickyY+80 {
		t.Fatalf("expected multi-file Diff Jump to file 3/3 scrolled into viewport near Y=%.1f, ok=%v got=%+v (fcScroll=%+v j2=%v:%+v)", fcStickyY, ok, fcJump3.Bounds, *fcScDbg, ok2Dbg, fcJump2Dbg.Bounds)
	}
	if gap := fcJump3.Bounds.Y - fcStickyY; gap > 1.5 {
		if !ok2Dbg {
			t.Fatalf("expected preceding Jump to file 2/3 present above 3/3 (gap=%.1f)", gap)
		}
		if gap >= 26.5 {
			if math.Abs(float64(fcJump2Dbg.Bounds.Y-fcStickyY)) > 1.5 {
				t.Fatalf("expected preceding Jump to file 2/3 sticky-pinned near Y=%.1f when gap=%.1f, got=%+v", fcStickyY, gap, fcJump2Dbg.Bounds)
			}
		} else {
			// The top of the outgoing button may be clipped during push-off.
			visibleGap := fcJump3.Bounds.Y - (fcJump2Dbg.Bounds.Y + fcJump2Dbg.Bounds.H)
			wantGap := 27 - fcJump3.Bounds.H
			if fcJump2Dbg.Bounds.H <= 0 || math.Abs(float64(visibleGap-wantGap)) > 1.5 {
				t.Fatalf("expected visible push-off gap %.1fpt, got %.1fpt (j2=%+v j3=%+v)", wantGap, visibleGap, fcJump2Dbg.Bounds, fcJump3.Bounds)
			}
		}
	}
	clickBtn("Edited 3 files")

	// 11. Live zh-Hans switch + ReduceMotion + narrow 720x480 Glass/Classic Light/Dark bounds audit.
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	a.motion = int(kit.MotionSnappy)
	// Expand search card + mcp card alongside plan for multi-locale assertion.
	sv.Disclosures.ExpandedTools["srch1"] = true
	sv.Disclosures.ExpandedTools["plan1"] = true
	sv.Disclosures.ExpandedTools["mcp1"] = true
	delete(sv.Disclosures.ExpandedToolFull, "srch1")
	delete(sv.Disclosures.ExpandedToolFull, "plan1")
	delete(sv.Disclosures.ExpandedToolFull, "mcp1")
	a.setLanguage("zh-Hans")
	tt.Frame()
	for _, want := range []string{"展开其余 39 行", "44 处匹配", "任务 3/9 · Verify progressive More disclosure", "调用参数", "返回结果", "收起"} {
		if !tt.HasText(want) {
			t.Fatalf("expected live zh-Hans translation %q, texts=%v", want, tt.Texts())
		}
	}

	for _, mat := range []int{0, 1} {
		for _, dark := range []bool{false, true} {
			a.material = mat
			a.prefs.Interface.Material = mat
			tt.SetDark(dark)
			winW, winH = 720, 480
			tt.SetSize(winW, winH)
			tt.Frame()
			for _, label := range []string{"展开其余 39 行", "收起"} {
				if info, ok := tt.AccessByRole(ui.RoleButton, label); ok {
					if info.Bounds.X < 0 || info.Bounds.X+info.Bounds.W > 720 {
						t.Fatalf("mat=%d dark=%v button %q overflowed 720pt width: %+v", mat, dark, label, info.Bounds)
					}
				}
			}
		}
	}
}

// TestCodexToolCardsRenderArtifacts saves software-rendered PNG snapshots of
// specialized tool cards and progressive More disclosures when KONG_RENDER_DIR is set.
func TestAgentToolCardsRenderArtifacts(t *testing.T) {
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		t.Skip("KONG_RENDER_DIR not set")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	save := func(tt *testpreview.Tester, name string) {
		t.Helper()
		tt.Frame()
		f, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}

	h := newAgentTestHarness(t, nil)
	writeToolCardsTestRepoFiles(t, h.repoDir)
	a := newApp()
	a.motion = int(kit.MotionOff)
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Scheme = 1
	a.prefs.Interface.Material = 0
	a.setTestAgentService(h.svc)
	a.chatCtrl().State.ProviderStat.DaemonLoaded = true
	a.chatCtrl().State.ProviderStat.Daemon = agentproto.DaemonStatus{Running: true, CodexPath: "/opt/homebrew/bin/codex"}

	proj, _, err := h.svc.AddProject("Kong", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "理解下当前项目", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetScale(2)
	tt.SetDark(false)
	tt.SetSize(1120, 760)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	// Omit long prior history in artifact snapshots so tool cards sit cleanly centered in view.
	sv.Items = buildToolCardsQAItems(h.repoDir)[2:]
	sv.Disclosures.TurnDurationMs["tc1"] = 2600
	sv.Disclosures.ExpandedThoughts["tc1"] = true
	sv.Disclosures.ExpandedTools["srch1"] = true
	sv.ContentSeq++
	tt.Frame()
	save(tt, "tc-01-search-compact-zh-light-glass")

	sv.Disclosures.ExpandedToolFull["srch1"] = true
	sv.ContentSeq++
	tt.Frame()
	tt.Frame()
	tt.Scroll(720, 320, 0, -240)
	tt.Frame()
	sv.ToolScrollState("srch1").Y = 120
	tt.Frame()
	save(tt, "tc-02-search-sticky-pinned-mid-zh-light-glass")

	pushOffY := sv.GetToolSectionOffset("srch1", 2) - 12
	if pushOffY < 0 {
		pushOffY = 0
	}
	sv.ToolScrollState("srch1").Y = pushOffY
	tt.Frame()
	save(tt, "tc-02b-search-sticky-pushoff-zh-light-glass")

	sv.ToolScrollState("srch1").Y = 120
	tt.Frame()
	if popBtn, ok := tt.AccessByRole(ui.RoleButton, "跳转到文件 1/4"); ok {
		tt.ClickAt(popBtn.Bounds.X+popBtn.Bounds.W/2, popBtn.Bounds.Y+popBtn.Bounds.H/2)
		tt.Frame()
	}
	save(tt, "tc-02c-search-sticky-popover-zh-light-glass")
	sv.CloseToolNavsForItem("srch1")
	tt.Frame()

	// Dark Glass: multi-file Diff sticky header + navigation badge.
	sv.Disclosures.ExpandedTools["srch1"] = false
	sv.Disclosures.ExpandedTools["fc_multi"] = true
	sv.Disclosures.ExpandedToolFull["fc_multi"] = true
	a.setLanguage("en")
	a.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	sv.ContentSeq++
	tt.Frame()
	tt.Frame()
	tt.Scroll(720, 320, 0, 240)
	tt.Frame()
	sv.ToolScrollState("fc_multi").Y = 90
	tt.Frame()
	save(tt, "tc-03-multidiff-sticky-dark-glass")

	// Narrow 720x480 zh-Hans Light Glass with sticky Search header pinned.
	a.setLanguage("zh-Hans")
	a.material = 0
	a.prefs.Interface.Material = 0
	a.prefs.Interface.Scheme = 1
	tt.SetDark(false)
	tt.SetSize(720, 480)
	sv.Disclosures.ExpandedTools["fc_multi"] = false
	sv.Disclosures.ExpandedTools["srch1"] = true
	sv.Disclosures.ExpandedToolFull["srch1"] = true
	sv.ContentSeq++
	tt.Frame()
	tt.Frame()
	tt.Scroll(460, 220, 0, -480)
	tt.Frame()
	sv.ToolScrollState("srch1").Y = 120
	tt.Frame()
	save(tt, "tc-04-narrow-720x480-zh")

	// Read, single-file Diff, and Plan compact cards in Dark Glass (no duplicate card headers + inline step metadata).
	tt.SetSize(1120, 760)
	a.setLanguage("en")
	a.material = 0
	a.prefs.Interface.Material = 0
	a.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	sv.Disclosures.ExpandedTools["srch1"] = false
	sv.Disclosures.ExpandedToolFull["srch1"] = false
	sv.Disclosures.ExpandedTools["read1"] = true
	sv.Disclosures.ExpandedTools["fc1"] = true
	sv.Disclosures.ExpandedTools["plan1"] = true
	sv.ContentSeq++
	tt.Frame()
	save(tt, "tc-05-read-diff-plan-dark-glass")

	// User Case 1 (Glass Dark, zh-Hans): 3 expanded bash steps (/bin/zsh -lc ...) + composer well contrast.
	sessUser1, snapUser1, err := h.svc.CreateSession(proj.ID, "随便思考点啥", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snapUser1)
	a.chatCtrl().BindActivePaneToSession(sessUser1.ID)
	svUser1 := a.chatCtrl().State.EnsureSessionView(sessUser1.ID)
	svUser1.Hydration.Hydrated = true
	svUser1.Items = []*chat.AgentRenderItem{
		{ID: "u_prior", TurnID: "tu0", Kind: "user", Completed: true, Status: "completed", Text: "说说你的想法"},
		{ID: "a_prior", TurnID: "tu0", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", DurationMs: 900, Text: "效率工具最常被忽略的，是能让人知道什么时候可以结束。"},
		{ID: "u_bash", TurnID: "tu1", Kind: "user", Completed: true, Status: "completed", Text: "随便调用几个 bash 我看看"},
		{ID: "c_bash", TurnID: "tu1", Kind: "assistant", Phase: "commentary", Completed: true, Status: "completed", Text: "我跑几个只读命令，看看当前目录、时间和 Git 分支。"},
		{ID: "sh_pwd", TurnID: "tu1", Kind: "command", Completed: true, Status: "completed", DurationMs: 40, Command: "/bin/zsh -lc pwd", Output: "/Users/example/Kong"},
		{ID: "sh_date", TurnID: "tu1", Kind: "command", Completed: true, Status: "completed", DurationMs: 35, Command: `/bin/zsh -lc "date '+%Y-%m-%d %H:%M:%S %Z'"`, Output: "2026-11-16 01:01:20 UTC"},
		{ID: "sh_git", TurnID: "tu1", Kind: "command", Completed: true, Status: "completed", DurationMs: 55, Command: "/bin/zsh -lc 'git branch --show-current'", Output: "main"},
		{ID: "a_bash", TurnID: "tu1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", DurationMs: 1100, Text: "执行了 3 个只读命令，均成功：\n\n- `pwd`: `/Users/example/Kong`\n- `date`: `2026-11-16 01:01:20 UTC`\n- `git branch --show-current`: `main`\n\n没有修改文件。"},
	}
	svUser1.Disclosures.TurnDurationMs["tu1"] = 1100
	svUser1.Disclosures.ExpandedThoughts["tu1"] = true
	svUser1.Disclosures.ExpandedTools["sh_pwd"] = true
	svUser1.Disclosures.ExpandedTools["sh_date"] = true
	svUser1.Disclosures.ExpandedTools["sh_git"] = true
	svUser1.ContentSeq++
	a.setLanguage("zh-Hans")
	a.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	tt.SetSize(1160, 760)
	tt.Frame()
	save(tt, "tc-06-user-case1-bash3-zh-dark-glass")

	// Hover the /Users/example/Kong 1-line bash card to inspect the floating top-right copy pill.
	if outBtn, ok := tt.AccessByRole(ui.RoleButton, "已执行 pwd"); ok {
		tt.Move(outBtn.Bounds.X+120, outBtn.Bounds.Y+outBtn.Bounds.H+16)
		tt.Frame()
		save(tt, "tc-06b-user-case1-bash3-hover-zh-dark-glass")
	}

	// User Case 2 (Glass Light, zh-Hans): expanded web_search in 收起 (More-open) state with zero duplicate header.
	sessUser2, snapUser2, err := h.svc.CreateSession(proj.ID, "Today's news", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snapUser2)
	a.chatCtrl().BindActivePaneToSession(sessUser2.ID)
	svUser2 := a.chatCtrl().State.EnsureSessionView(sessUser2.ID)
	svUser2.Hydration.Hydrated = true
	svUser2.Items = []*chat.AgentRenderItem{
		{ID: "u_ws", TurnID: "tw0", Kind: "user", Completed: true, Status: "completed", Text: "Show me today's news."},
		{ID: "c_ws", TurnID: "tw0", Kind: "assistant", Phase: "commentary", Completed: true, Status: "completed", Text: "I'll check today's news and verify the report dates and event times."},
		{
			ID: "ws_news", TurnID: "tw0", Kind: "web_search", Completed: true, Status: "completed", DurationMs: 2100,
			Query: "Today's news November 16, 2026 headlines ...",
			Output: strings.Join([]string{
				"1. https://example.com/news/global — Global headlines roundup for November 2026",
				"2. https://www.lemonde.fr/en/opinion/article/2026/11/11/sample.html — European capitals statement",
				"3. Product launch — https://example.com/news/product",
				"  Introduces new version features and follow-up plans.",
				"4. Protesters gather at data center construction site — https://www.tomshardware.com/tech-industry/sample",
				"  According to local reports, demonstrations are scheduled across several cities.",
				"5. https://example.com/news/tech — Semiconductor supply chain update",
				"6. https://example.com/news/economy — Central bank policy summary",
				"7. https://example.com/news/climate — Energy grid resilience report",
				"8. https://example.com/news/science — Observatory survey release",
			}, "\n"),
		},
		{ID: "a_ws", TurnID: "tw0", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", DurationMs: 10200, Text: "Checking three source pages"},
	}
	svUser2.Disclosures.TurnDurationMs["tw0"] = 10200
	svUser2.Disclosures.ExpandedThoughts["tw0"] = true
	svUser2.Disclosures.ExpandedTools["ws_news"] = true
	svUser2.Disclosures.ExpandedToolFull["ws_news"] = true
	svUser2.ContentSeq++
	a.prefs.Interface.Scheme = 1
	tt.SetDark(false)
	tt.SetSize(980, 620)
	tt.Frame()
	if st := svUser2.ToolScrollState("ws_news"); st != nil {
		st.Y = 36
	}
	tt.Frame()
	save(tt, "tc-07-user-case2-websearch-more-zh-light-glass")

	// Comprehensive All-Categories & States Showcase (Glass Dark + Glass Light Retina @2x & @1x):
	// Covers trace header + all step icons (terminal, read, search, list_files, file_change, web_search,
	// mcp_tool, plan, collab, compaction, running spinner, failed badge, declined, ApprovalOutcome) plus
	// expanded Read with [↗][❐] hover pill, Bash with green [✓] copied pill, MCP, Plan 3-state checklist,
	// and assistant Copy pill.
	sessShow, snapShow, err := h.svc.CreateSession(proj.ID, "All Icons Showcase", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snapShow)
	a.chatCtrl().BindActivePaneToSession(sessShow.ID)
	svShow := a.chatCtrl().State.EnsureSessionView(sessShow.ID)
	svShow.Hydration.Hydrated = true
	mainPath := filepath.Join(h.repoDir, "main.go")
	exitFail := int32(1)
	svShow.Items = []*chat.AgentRenderItem{
		{ID: "th_all", TurnID: "ta1", Kind: "thought", Completed: true, Status: "completed", DurationMs: 2400, ThoughtText: "Reviewing every tool step icon and card chrome state."},
		{ID: "sh_ok", TurnID: "ta1", Kind: "command", Completed: true, Status: "completed", DurationMs: 40, Command: "/bin/zsh -lc pwd", Output: "/Users/example/Kong", ApprovalOutcome: "accepted", HandlerAttribution: "user"},
		{ID: "rd_ok", TurnID: "ta1", Kind: "command", Completed: true, Status: "completed", DurationMs: 50, Command: "sed -n '1,10p' main.go", Actions: []agentproto.CommandActionMeta{{Kind: "read", Path: mainPath, Name: "main.go"}}, Output: "1: package main\n2: import \"fmt\"\n3: func main() {\n4: \tfmt.Println(\"hello\")\n5: }"},
		{ID: "sr_ok", TurnID: "ta1", Kind: "command", Completed: true, Status: "completed", DurationMs: 60, Command: "rg renderCodex codex_ui.go", Actions: []agentproto.CommandActionMeta{{Kind: "search", Query: "renderCodex", Path: mainPath}}},
		{ID: "ls_ok", TurnID: "ta1", Kind: "command", Completed: true, Status: "completed", DurationMs: 30, Command: "ls -la", Actions: []agentproto.CommandActionMeta{{Kind: "list_files", Path: h.repoDir, Name: "."}}},
		{ID: "fc_ok", TurnID: "ta1", Kind: "file_change", Completed: true, Status: "completed", DurationMs: 90, Changes: []agentproto.FileChangeMeta{{Path: mainPath, Kind: "update", Additions: 3, Deletions: 1, Diff: "--- a/main.go\n+++ b/main.go\n@@ -1,2 +1,2 @@\n-old\n+new"}}},
		{ID: "ws_ok", TurnID: "ta1", Kind: "web_search", Completed: true, Status: "completed", DurationMs: 800, Query: "Apple SF Symbols optical alignment"},
		{ID: "mcp_ok", TurnID: "ta1", Kind: "mcp_tool", Completed: true, Status: "completed", DurationMs: 420, ToolServer: "github", ToolName: "get_issue", Query: "{\"issue\": 42}", Output: "{\"state\": \"open\"}"},
		{ID: "pl_ok", TurnID: "ta1", Kind: "plan", Completed: true, Status: "completed", DurationMs: 110, Text: "- [x] Calibrate SF Symbol optical box\n- [>] Capture Retina screenshots\n- [ ] Ship verified bundle"},
		{ID: "co_ok", TurnID: "ta1", Kind: "collab", Completed: true, Status: "completed", DurationMs: 220, ToolName: "reviewer", Query: "gpt-6.1-mini"},
		{ID: "img_ok", TurnID: "ta1", Kind: "image_view", Completed: true, Status: "completed", DurationMs: 40, Query: "preview.png"},
		{
			ID:         "cmp_ok",
			TurnID:     "ta1",
			Kind:       "compaction",
			Completed:  true,
			Status:     "completed",
			DurationMs: 26000,
			DetailMeta: chat.AgentRenderDetailMeta{
				CompactedFromTokens: 242300,
				CompactedToTokens:   42700,
			},
		},
		{ID: "fail_ok", TurnID: "ta1", Kind: "command", Completed: true, Status: "failed", ExitCode: &exitFail, DurationMs: 1200, Command: "go test ./...", Output: "FAIL"},
		{ID: "dec_ok", TurnID: "ta1", Kind: "command", Completed: true, Status: "declined", DurationMs: 100, Command: "rm -rf build"},
		{ID: "run_ok", TurnID: "ta1", Kind: "command", Completed: false, Status: "running", Command: "git status"},
		{ID: "a_all", TurnID: "ta1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", DurationMs: 2400, Text: "All tool icons, trace rows, and card actions aligned."},
	}
	svShow.Disclosures.TurnDurationMs["ta1"] = 2400
	svShow.Disclosures.ExpandedThoughts["ta1"] = true
	svShow.Disclosures.ExpandedThoughts["ta1-1"] = true
	svShow.Disclosures.ExpandedTools["sh_ok"] = true
	svShow.Disclosures.ExpandedTools["rd_ok"] = true
	svShow.Disclosures.ExpandedTools["mcp_ok"] = true
	svShow.Disclosures.ExpandedTools["pl_ok"] = true
	svShow.Disclosures.CopiedToolKey = "sh-sh_ok"
	svShow.Disclosures.CopiedToolAt = tt.Now()
	svShow.ContentSeq++

	renderShowcase := func(name string, dark bool, scale float32) {
		a.setLanguage("zh-Hans")
		a.material = 0
		a.prefs.Interface.Material = 0
		if dark {
			a.prefs.Interface.Scheme = 2
		} else {
			a.prefs.Interface.Scheme = 1
		}
		tt.SetScale(scale)
		tt.SetDark(dark)
		tt.SetSize(1160, 1060)
		tt.Frame()
		// Hover the expanded Read card so its top-right [↗][❐] floating pill is visible alongside the copied [✓] pill on sh_ok.
		if rdBtn, ok := tt.AccessByRole(ui.RoleButton, "已读取 main.go"); ok {
			tt.Move(rdBtn.Bounds.X+120, rdBtn.Bounds.Y+rdBtn.Bounds.H+18)
			tt.Frame()
		}
		save(tt, name)
	}
	renderShowcase("tc-08-all-icons-showcase-dark-glass", true, 2)
	renderShowcase("tc-09-all-icons-showcase-light-glass", false, 2)
	renderShowcase("tc-08b-all-icons-showcase-dark-glass-1x", true, 1)
}

func TestAgentSidebarProjectIconScaleAndTreeAlignment(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Scheme = 1
	a.material = 1
	a.prefs.Interface.Material = 1
	a.setTestAgentService(h.svc)

	proj1, _, err := h.svc.AddProject("Kong", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	proj2Dir := t.TempDir()
	proj2, _, err := h.svc.AddProject("07", proj2Dir)
	if err != nil {
		t.Fatal(err)
	}
	s1, _, err := h.svc.CreateSession(proj1.ID, "Understand Repo", "", "")
	if err != nil {
		t.Fatal(err)
	}
	_, snap, err := h.svc.CreateSession(proj2.ID, "New Thread", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetDark(false)
	a.chatCtrl().BindActivePaneToSession(s1.ID)
	tt.Move(600, 300)
	tt.Frame()

	findSidebarBtn := func(name string, layout, winW int) ui.Rect {
		t.Helper()
		sw := a.sidebarWidth
		for _, info := range tt.AccessAll() {
			if info.Role == ui.RoleButton && info.Name == name {
				if (layout == 1 && info.Bounds.X+info.Bounds.W <= sw+1) ||
					(layout == 2 && info.Bounds.X >= float32(winW)-sw-1) {
					return info.Bounds
				}
			}
		}
		t.Fatalf("layout=%d missing sidebar button %q", layout, name)
		return ui.Rect{}
	}

	findMonogramChip := func(cardRect ui.Rect) ui.Rect {
		return ui.Rect{
			X: cardRect.X + 8,
			Y: cardRect.Y + 23,
			W: 14,
			H: 14,
		}
	}

	inkBoundsInRect := func(rect ui.Rect, bgX, bgY int) (minX, minY, maxX, maxY int, ok bool) {
		img := tt.Image()
		bg := img.RGBAAt(bgX, bgY)
		absDiff := func(a, b uint8) int {
			if a > b {
				return int(a - b)
			}
			return int(b - a)
		}
		minX, minY = int(rect.X+rect.W)+1, int(rect.Y+rect.H)+1
		maxX, maxY = -1, -1
		for y := int(math.Floor(float64(rect.Y))); y < int(math.Ceil(float64(rect.Y+rect.H))); y++ {
			for x := int(math.Floor(float64(rect.X))); x < int(math.Ceil(float64(rect.X+rect.W))); x++ {
				px := img.RGBAAt(x, y)
				if absDiff(px.R, bg.R) > 10 || absDiff(px.G, bg.G) > 10 || absDiff(px.B, bg.B) > 10 {
					if x < minX {
						minX = x
					}
					if x > maxX {
						maxX = x
					}
					if y < minY {
						minY = y
					}
					if y > maxY {
						maxY = y
					}
				}
			}
		}
		return minX, minY, maxX, maxY, maxX >= minX && maxY >= minY
	}

	// 1. Default SidebarText=13: verify compact two-line session card height, 14x14 monogram chip ink, and alignment in Left & Right layouts.
	wantSessH := sidebarui.SessionCardHeight(kit.Metrics(false))
	for _, layout := range []int{1, 2} {
		a.prefs.Interface.Layout = layout
		tt.Move(600, 300)
		tt.Frame()

		s1Rect := findSidebarBtn("Understand Repo", layout, 1100)
		s2Rect := findSidebarBtn("New Thread", layout, 1100)
		if s2Rect.H != wantSessH {
			t.Fatalf("layout=%d session card height = %.1f, want %.1f", layout, s2Rect.H, wantSessH)
		}
		if math.Abs(float64(s2Rect.X-s1Rect.X)) > 0.5 {
			t.Fatalf("layout=%d expected aligned two-line session cards (s1X=%.1f s2X=%.1f)", layout, s1Rect.X, s2Rect.X)
		}

		activeChipRect := findMonogramChip(s1Rect)
		aMinX, aMinY, aMaxX, aMaxY, okActiveChip := inkBoundsInRect(activeChipRect, int(s1Rect.X+s1Rect.W-8), int(s1Rect.Y+2))
		if !okActiveChip || (aMaxX-aMinX+1) < 12 || (aMaxY-aMinY+1) < 12 {
			t.Fatalf("layout=%d active monogram chip box ink too small (%dx%d ok=%v), want >=12x12", layout, aMaxX-aMinX+1, aMaxY-aMinY+1, okActiveChip)
		}
		chipRect := findMonogramChip(s2Rect)
		bgX, bgY := int(s2Rect.X+s2Rect.W-8), int(s2Rect.Y+2)
		minX, minY, maxX, maxY, ok := inkBoundsInRect(chipRect, bgX, bgY)
		if !ok {
			t.Fatalf("layout=%d failed to detect monogram glyph ink in %+v", layout, chipRect)
		}
		if (maxX-minX+1) < 9 || (maxY-minY+1) < 6 {
			t.Fatalf("layout=%d monogram glyph ink too small (%dx%d), want >=9x6", layout, maxX-minX+1, maxY-minY+1)
		}

		sessTitleScan := ui.Rect{
			X: s2Rect.X + 8,
			Y: s2Rect.Y + 4,
			W: (s2Rect.X + s2Rect.W - 8) - (s2Rect.X + 8),
			H: 18,
		}
		s1TitleScan := sessTitleScan
		s1TitleScan.Y = s1Rect.Y + 4
		s1TitleX, _, _, _, ok1 := inkBoundsInRect(s1TitleScan, int(s1Rect.X+s1Rect.W-8), int(s1Rect.Y+2))
		s2TitleX, _, _, _, ok2 := inkBoundsInRect(sessTitleScan, bgX, bgY)
		if !ok1 || !ok2 {
			t.Fatalf("layout=%d failed to locate session title ink (s1=%v s2=%v)", layout, ok1, ok2)
		}
		if math.Abs(float64(s1TitleX-s2TitleX)) > 3.0 {
			t.Fatalf("layout=%d session titles misaligned X (%d vs %d)", layout, s1TitleX, s2TitleX)
		}
	}

	// 2. Scaling with SidebarText=20 grows card height smoothly without overflowing sidebar bounds.
	a.prefs.Interface.Layout = 1
	a.prefs.Interface.SidebarText = 20
	tt.Frame()
	s2Large := findSidebarBtn("New Thread", 1, 1100)
	largeMetrics := kit.Metrics(false)
	largeMetrics.FontSize = 20
	if wantLarge := sidebarui.SessionCardHeight(largeMetrics); s2Large.H != wantLarge {
		t.Fatalf("SidebarText=20 expected compact two-line session card height %.1f, got %.1f", wantLarge, s2Large.H)
	}
	if s2Large.X+s2Large.W > a.sidebarWidth+1 {
		t.Fatalf("SidebarText=20 card=%+v overflowed sidebar=%.1f", s2Large, a.sidebarWidth)
	}
	saveSnapshot(t, tt, "sidebar-session-card-text-20")
	a.prefs.Interface.SidebarText = 13

	// 3. Working shelf disclosure collapse/expand across Snappy, Natural, MotionOff, and ReduceMotion.
	a.setLanguage("en")
	a.prefs.Interface.Layout = 1
	a.sidebarWidth = kit.Metrics(false).SidebarWidth
	tt.SetSize(1100, 760)
	for _, sess := range a.chatCtrl().State.Index.Sessions {
		if sess.Title == "New Thread" {
			a.chatCtrl().SetAgentSessionStatus(sess.ID, "running", "")
			break
		}
	}
	a.chatCtrl().State.SidebarShelves.WorkingExpanded = true
	tt.Move(600, 300)
	tt.Frame()

	for _, mode := range []kit.MotionMode{kit.MotionSnappy, kit.MotionNatural} {
		a.motion = int(mode)
		tt.SetPreferences(ui.Preferences{})
		click(t, tt, a.msg().SidebarWorkingShelf())
		tt.Advance(60 * time.Millisecond)
		tt.Frame()
		if !tt.HasText("New Thread") {
			t.Fatalf("mode=%d expected mid-collapse Working session still visible", mode)
		}
		tt.Advance(260 * time.Millisecond)
		tt.Frame()
		if tt.HasText("New Thread") {
			t.Fatalf("mode=%d expected Working session hidden once collapsed", mode)
		}
		click(t, tt, a.msg().SidebarWorkingShelf())
		tt.Advance(260 * time.Millisecond)
		tt.Frame()
		if !tt.HasText("New Thread") {
			t.Fatalf("mode=%d expected Working session visible after expand", mode)
		}
	}

	// MotionOff and ReduceMotion jump immediately on click.
	a.motion = int(kit.MotionOff)
	tt.Frame()
	click(t, tt, a.msg().SidebarWorkingShelf())
	if tt.HasText("New Thread") {
		t.Fatal("motionOff expected immediate collapse on click")
	}
	click(t, tt, a.msg().SidebarWorkingShelf())
	if !tt.HasText("New Thread") {
		t.Fatal("motionOff expected immediate expand on click")
	}

	a.motion = int(kit.MotionSnappy)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	tt.Frame()
	click(t, tt, a.msg().SidebarWorkingShelf())
	if tt.HasText("New Thread") {
		t.Fatal("ReduceMotion expected immediate collapse on click")
	}
	click(t, tt, a.msg().SidebarWorkingShelf())
	if !tt.HasText("New Thread") {
		t.Fatal("ReduceMotion expected immediate expand on click")
	}
}

func revealAgentTimelineControl(t *testing.T, tt *testpreview.Tester, pv *chat.PaneView, label string, height float32) ui.Rect {
	t.Helper()
	pv.Creating.PinnedBottom = false
	for offset := float32(0); ; offset += 100 {
		pv.Scroll.Y = min(offset, pv.Scroll.MaxY)
		tt.Frame()
		for _, info := range tt.AccessAll() {
			if info.Name == label && info.Bounds.W > 0 && info.Bounds.H >= height-0.5 {
				return info.Bounds
			}
		}
		if offset >= pv.Scroll.MaxY {
			t.Fatalf("could not reveal %q at its expected height %.1f in the timeline", label, height)
		}
	}
}

func TestWholeAppIconScaleAndOpticalBalance(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	if err := os.MkdirAll(filepath.Join(h.repoDir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.repoDir, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mainPath, _, _, _ := writeToolCardsTestRepoFiles(t, h.repoDir)

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)
	proj, snap, err := h.svc.AddProject("Kong-Repo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := testpreview.NewTester(t, a.view, 1120, 740)
	tt.SetTitleBar(ui.TitleBar{Height: defaultTitleBarHeight, Left: 74, Bottom: 32})
	tt.Frame()

	assertExactAll := func(st *testing.T, label string, wantW, wantH float32) {
		st.Helper()
		found := false
		visible := 0
		for _, info := range tt.AccessAll() {
			if info.Name != label {
				continue
			}
			found = true
			if info.Bounds.W == 0 && info.Bounds.H == 0 {
				continue
			}
			visible++
			if wantW > 0 && math.Abs(float64(info.Bounds.W-wantW)) > 0.5 {
				st.Fatalf("label %q expected W=%.0f, got %.1f (%+v)", label, wantW, info.Bounds.W, info.Bounds)
			}
			if wantH > 0 && math.Abs(float64(info.Bounds.H-wantH)) > 0.5 {
				st.Fatalf("label %q expected H=%.0f, got %.1f (%+v)", label, wantH, info.Bounds.H, info.Bounds)
			}
		}
		if !found {
			st.Fatalf("missing accessibility element %q", label)
		}
		if visible == 0 {
			st.Fatalf("all accessibility elements for %q are clipped off-screen", label)
		}
	}

	assertSidebarToggleInk := func(st *testing.T) {
		st.Helper()
		m := a.msg()
		toggleLabel := m.HideSidebar()
		if a.wsCtrl().NavA.CompactWorkspace {
			// The compact sidebar stays closed as a drawer until opened.
			toggleLabel = m.ShowSidebar()
		}
		sb, ok := tt.Access(toggleLabel)
		if !ok {
			st.Fatalf("missing sidebar toggle %q", toggleLabel)
		}
		if math.Abs(float64(sb.Bounds.W-28)) > 0.5 || sb.Bounds.H < 25.5 {
			st.Fatalf("expected sidebar-toggle W==28 and H>=26, got %.1fx%.1f", sb.Bounds.W, sb.Bounds.H)
		}
		img := tt.Image()
		bg := img.RGBAAt(int(sb.Bounds.X)+2, int(sb.Bounds.Y)+2)
		absDiff := func(u, v uint8) int {
			if u > v {
				return int(u - v)
			}
			return int(v - u)
		}
		minX, minY := int(sb.Bounds.X+sb.Bounds.W), int(sb.Bounds.Y+sb.Bounds.H)
		maxX, maxY := -1, -1
		for y := int(sb.Bounds.Y) + 2; y < int(sb.Bounds.Y+sb.Bounds.H)-2; y++ {
			for x := int(sb.Bounds.X) + 2; x < int(sb.Bounds.X+sb.Bounds.W)-2; x++ {
				px := img.RGBAAt(x, y)
				if absDiff(px.R, bg.R) > 8 || absDiff(px.G, bg.G) > 8 || absDiff(px.B, bg.B) > 8 {
					if x < minX {
						minX = x
					}
					if x > maxX {
						maxX = x
					}
					if y < minY {
						minY = y
					}
					if y > maxY {
						maxY = y
					}
				}
			}
		}
		inkW, inkH := maxX-minX+1, maxY-minY+1
		if maxX < 0 || inkW < 13 || inkH < 10 {
			st.Fatalf("sidebar-toggle ink box too small: %dx%d (want >= 13x10 px inside %+v)", inkW, inkH, sb.Bounds)
		}
	}

	// Stage A: New Session + Pane/Preview Chrome across all 4 Theme/Material modes.
	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	a.chatCtrl().State.EnsurePaneView(blkID).PickerUI.EffortOverride = "medium"

	modes := []struct {
		name     string
		dark     bool
		material int
	}{
		{"light-glass", false, 0},
		{"dark-glass", true, 0},
		{"light-classic", false, 1},
		{"dark-classic", true, 1},
	}

	for _, md := range modes {
		t.Run(md.name, func(st *testing.T) {
			a.prefs.Interface.Material = md.material
			a.material = md.material
			a.prefs.Interface.Scheme = 1
			if md.dark {
				a.prefs.Interface.Scheme = 2
			}
			tt.SetDark(md.dark)
			tt.SetVibrancy(md.material == 0)
			tt.Move(600, 400)
			tt.Frame()

			m := a.msg()
			assertSidebarToggleInk(st)

			// New Session metadata pills, selects, and circular Send button.
			if projPill, ok := tt.AccessByRole(ui.RolePopUpButton, proj.Name); !ok || math.Abs(float64(projPill.Bounds.H-26)) > 0.5 {
				st.Fatalf("bottom project pill expected ok=true H==26, got ok=%v bounds=%+v", ok, projPill.Bounds)
			}
			brInfo, ok := tt.AccessByRole(ui.RoleButton, m.WtModeLocal())
			if !ok || math.Abs(float64(brInfo.Bounds.H-26)) > 0.5 {
				st.Fatalf("workspace mode pill expected ok=true H==26, got ok=%v bounds=%+v", ok, brInfo.Bounds)
			}
			assertExactAll(st, m.AgentSandboxFullAccess(), 0, 26)
			assertExactAll(st, m.AgentModelDefault()+" · "+m.AgentEffortMedium(), 0, 26)
			assertExactAll(st, m.AgentSend(), 30, 30)

			// Pane header 24x24 actions (regular Agent Chat uses the 3 T3 Code buttons).
			assertExactAll(st, m.WorkspaceMenuTooltip(), 24, 24)
			assertExactAll(st, m.WorkspaceToggleTerminalTooltip(), 24, 24)
			assertExactAll(st, m.WorkspaceToggleChangesTooltip(), 24, 24)

			// Open File Preview in split pane at line 3 and verify jump pill, actions, and find bar.
			a.explorer().OpenFilePreviewFromBlock(blkID, h.repoDir, kit.FilePreviewTarget{Path: mainPath, Line: 3})
			tt.Advance(300 * time.Millisecond)
			tt.Frame()

			assertExactAll(st, m.FilePreviewJumpTarget("3"), 0, 22)
			assertExactAll(st, m.FilePreviewToggleWrap(), 24, 24)
			assertExactAll(st, m.FilePreviewFind(), 24, 24)
			assertExactAll(st, m.AgentCopyPath(), 24, 24)
			assertExactAll(st, m.FilePreviewRevealInFinder(), 24, 24)
			assertExactAll(st, m.FilePreviewOpenExternal(), 24, 24)
			assertExactAll(st, m.LayoutSwapNext(), 24, 24)
			assertExactAll(st, m.LayoutZoom(), 24, 24)
			assertExactAll(st, m.LayoutClosePane(), 24, 24)

			click(st, tt, m.FilePreviewFind())
			assertExactAll(st, m.FilePreviewFindPrev(), 24, 24)
			assertExactAll(st, m.FilePreviewFindNext(), 24, 24)

			// Close only the split preview pane (top-right pane header Close button has highest X and lowest Y).
			var paneClose *ui.AccessInfo
			for _, info := range tt.AccessAll() {
				info := info
				if info.Name == m.LayoutClosePane() {
					if paneClose == nil || info.Bounds.Y < paneClose.Bounds.Y || (info.Bounds.Y == paneClose.Bounds.Y && info.Bounds.X > paneClose.Bounds.X) {
						paneClose = &info
					}
				}
			}
			if paneClose == nil {
				st.Fatal("missing preview pane close button")
			}
			tt.ClickAt(paneClose.Bounds.X+paneClose.Bounds.W/2, paneClose.Bounds.Y+paneClose.Bounds.H/2)
			tt.Advance(300 * time.Millisecond)
			tt.Frame()
		})
	}

	// Stage B: Active Chat Session (trace, tool card copy, message copy, composer Stop/Send, EN/ZH, 720x480, MotionOff/ReduceMotion).
	a.prefs.Interface.Material = 0
	a.material = 0
	a.prefs.Interface.Scheme = 1
	tt.SetDark(false)
	tt.SetVibrancy(true)

	s1, snap, err := h.svc.CreateSession(proj.ID, "Whole App Icons", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	a.chatCtrl().BindActivePaneToSession(s1.ID)
	a.chatCtrl().State.EnsurePaneView(blkID).PickerUI.EffortOverride = "medium"

	sv := a.chatCtrl().State.EnsureSessionView(s1.ID)
	sv.Disclosures.ExpandedTools["fc1"] = true
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Text: "Audit all icon sizes"},
		{ID: "r1", TurnID: "t1", Kind: "thought", Completed: true, Status: "completed", DurationMs: 2000, ThoughtSummary: "Inspecting layout metrics.", ThoughtText: "Inspecting layout metrics."},
		{ID: "cmd1", TurnID: "t1", Kind: "command", Completed: true, Status: "completed", DurationMs: 300, Command: "go test ./...", Output: "ok kong"},
		{
			ID: "fc1", TurnID: "t1", Kind: "file_change", Completed: true, Status: "completed", DurationMs: 250,
			Changes: []agentproto.FileChangeMeta{{
				Path: mainPath, Kind: "update", Additions: 1, Deletions: 1,
				Diff: "--- a/main.go\n+++ b/main.go\n@@ -1,3 +1,3 @@\n package main\n-var x = 1\n+var x = 2",
			}},
		},
		{ID: "a1", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", DurationMs: 1200, Text: "All icons calibrated cleanly."},
	}
	sv.ContentSeq++
	tt.Advance(600 * time.Millisecond)
	tt.Frame()

	findLabelContaining := func(substr string) ui.AccessInfo {
		t.Helper()
		for _, info := range tt.AccessAll() {
			if strings.Contains(info.Name, substr) {
				return info
			}
		}
		t.Fatalf("missing accessibility element containing %q", substr)
		return ui.AccessInfo{}
	}

	// Expand trace segment to expose trace-step-toggle row and expanded diff card.
	m := a.msg()
	traceHdr := findLabelContaining(m.AgentTraceSteps(2))
	tt.ClickAt(traceHdr.Bounds.X+traceHdr.Bounds.W/2, traceHdr.Bounds.Y+traceHdr.Bounds.H/2)
	tt.Advance(300 * time.Millisecond)
	tt.Frame()

	verifyChatChrome := func() {
		t.Helper()
		cur := a.msg()
		assertSidebarToggleInk(t)
		assertExactAll(t, cur.AgentSend(), 30, 30)
		assertExactAll(t, cur.AgentModelDefault()+" · "+cur.AgentEffortMedium(), 0, 26)
	}
	verifyChatGeometry := func() {
		t.Helper()
		cur := a.msg()
		verifyChatChrome()
		assertExactAll(t, cur.AgentCopyMessage(), 0, 22)
		assertExactAll(t, cur.AgentCopyDiff(), 22, 22)
		step := findLabelContaining("go test")
		wantStepH := float64(26)
		if math.Abs(float64(step.Bounds.H)-wantStepH) > 0.5 {
			t.Fatalf("expected tool step H==%.1f, got %.1f (%+v)", wantStepH, step.Bounds.H, step.Bounds)
		}
	}

	verifyChatGeometry()

	// Running turn -> Composer Stop 30x30 circular button.
	runningSnap := snap
	runningSnap.Sessions = append([]agentproto.Session(nil), snap.Sessions...)
	runningSnap.Sessions[0].Status = "running"
	a.chatCtrl().ApplyAgentIndex(runningSnap)
	tt.Frame()
	assertExactAll(t, a.msg().AgentStop(), 30, 30)
	a.chatCtrl().ApplyAgentIndex(snap)
	tt.Frame()

	// Live language switch to zh-Hans preserves calibrated dimensions.
	a.setLanguage("zh-Hans")
	tt.Frame()
	verifyChatGeometry()

	// Verify Stop button size in zh-Hans as well.
	a.chatCtrl().ApplyAgentIndex(runningSnap)
	tt.Frame()
	assertExactAll(t, a.msg().AgentStop(), 30, 30)
	a.chatCtrl().ApplyAgentIndex(snap)
	tt.Frame()

	// Compact 720x480 window geometry check.
	stepLabel := findLabelContaining("go test").Name
	tt.SetSize(720, 480)
	tt.Frame()
	verifyChatChrome()
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	for _, control := range []struct {
		label         string
		width, height float32
	}{
		{a.msg().AgentCopyMessage(), 0, 22},
		{a.msg().AgentCopyDiff(), 22, 22},
		{stepLabel, 0, 26},
	} {
		bounds := revealAgentTimelineControl(t, tt, pv, control.label, control.height)
		if math.Abs(float64(bounds.H-control.height)) > 0.5 ||
			(control.width > 0 && math.Abs(float64(bounds.W-control.width)) > 0.5) {
			t.Fatalf("720x480 control %q expected W=%.1f (0 means any) H=%.1f, got %+v", control.label, control.width, control.height, bounds)
		}
	}
	// The compact header keeps only the drawer toggle; pane actions such as
	// splitting live in the pane header, which is hidden at this size.
	for _, label := range []string{a.msg().ShowSidebar(), a.msg().AgentSend()} {
		info, ok := tt.Access(label)
		if !ok {
			t.Fatalf("720x480 missing %q", label)
		}
		if info.Bounds.X < 0 || info.Bounds.X+info.Bounds.W > 721 {
			t.Fatalf("720x480 horizontal overflow on %q: %+v", label, info.Bounds)
		}
	}

	// MotionOff + ReduceMotion toggle trace step disclosure instantaneously in 1 frame.
	a.motion = int(kit.MotionOff)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	tt.Frame()

	collapseTarget := findLabelContaining(a.msg().AgentTraceSteps(2))
	tt.ClickAt(collapseTarget.Bounds.X+collapseTarget.Bounds.W/2, collapseTarget.Bounds.Y+collapseTarget.Bounds.H/2)
	for _, info := range tt.AccessAll() {
		if strings.Contains(info.Name, "go test") {
			t.Fatal("MotionOff/ReduceMotion expected trace steps collapsed immediately on click")
		}
	}
	expandTarget := findLabelContaining(a.msg().AgentTraceSteps(2))
	tt.ClickAt(expandTarget.Bounds.X+expandTarget.Bounds.W/2, expandTarget.Bounds.Y+expandTarget.Bounds.H/2)
	stepReopened := findLabelContaining("go test")
	wantReopenedH := float64(26)
	if math.Abs(float64(stepReopened.Bounds.H)-wantReopenedH) > 0.5 {
		t.Fatalf("MotionOff/ReduceMotion reopened tool step expected H==%.1f, got %.1f", wantReopenedH, stepReopened.Bounds.H)
	}
}

func cloneTestRGBA(src *image.RGBA) *image.RGBA {
	dup := image.NewRGBA(src.Bounds())
	copy(dup.Pix, src.Pix)
	return dup
}

func countCosmosRegionDiffPixels(a, b *image.RGBA, x0, y0, x1, y1 int) int {
	rect := a.Bounds()
	minX := max(rect.Min.X, x0)
	minY := max(rect.Min.Y, y0)
	maxX := min(rect.Max.X, x1)
	maxY := min(rect.Max.Y, y1)
	diffs := 0
	for y := minY; y < maxY; y++ {
		for x := minX; x < maxX; x++ {
			offA := a.PixOffset(x, y)
			offB := b.PixOffset(x, y)
			if a.Pix[offA] != b.Pix[offB] || a.Pix[offA+1] != b.Pix[offB+1] || a.Pix[offA+2] != b.Pix[offB+2] {
				diffs++
			}
		}
	}
	return diffs
}

func countCosmosOpenSkyDiffPixels(a, b *image.RGBA) int {
	rect := a.Bounds()
	h := rect.Dy()
	w := rect.Dx()
	upper := countCosmosRegionDiffPixels(a, b, 260, 0, w, int(float64(h)*0.30))
	lower := countCosmosRegionDiffPixels(a, b, 260, int(float64(h)*0.72), w, h)
	return upper + lower
}

func TestAgentNewSessionCosmosRandomnessInteractionsAndReducedMotion(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	_, snap, err := h.svc.AddProject("Kong-Cosmos", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}

	makeApp := func(seedOverride uint64) (*app, *testpreview.Tester) {
		a := newApp()
		a.prefs.Interface.Language = "en"
		a.motion = int(kit.MotionSnappy)
		a.chatCtrl().State.CosmosSeedOverride = seedOverride
		a.setTestAgentService(h.svc)
		a.chatCtrl().ApplyAgentIndex(snap)
		tt := newTester(t, a)
		tt.SetDark(true)
		tt.SetSize(1024, 680)
		tt.Frame()
		return a, tt
	}

	// 1. Default unseeded instances generate genuinely distinct cosmic scenes & stardust.
	a1, tt1 := makeApp(0)
	_, tt2 := makeApp(0)
	if tt1.FramePending() {
		t.Fatal("expected pt.After timer scheduling to not leave immediate FramePending")
	}
	if skyDiff := countCosmosOpenSkyDiffPixels(tt1.Image(), tt2.Image()); skyDiff <= 80 {
		t.Fatalf("expected stochastic per-instance seed differences in open sky (diffPixels=%d <= 80)", skyDiff)
	}

	// 2. Snappy motion evolves over short and multi-second spans without repeating static tracks.
	img0 := cloneTestRGBA(tt1.Image())
	tt1.Advance(900 * time.Millisecond)
	if diff := countCosmosOpenSkyDiffPixels(img0, tt1.Image()); diff <= 60 {
		t.Fatalf("expected cosmic motion in Snappy mode (diffPixels=%d <= 60)", diff)
	}
	tt1.Advance(6 * time.Second)
	blkID1 := a1.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv1 := a1.chatCtrl().State.EnsurePaneView(blkID1)
	if pv1.Cosmos.Elapsed() <= 5.0 {
		t.Fatalf("expected director elapsed to advance across multi-second run, got %.2fs", pv1.Cosmos.Elapsed())
	}

	// 3. Natural motion also animates cleanly.
	a1.motion = int(kit.MotionNatural)
	tt1.Frame()
	nat0 := cloneTestRGBA(tt1.Image())
	tt1.Advance(900 * time.Millisecond)
	if diff := countCosmosOpenSkyDiffPixels(nat0, tt1.Image()); diff <= 50 {
		t.Fatalf("expected cosmic motion in Natural mode (diffPixels=%d <= 50)", diff)
	}

	// 4. Micro-interaction: moving pointer across open sky spawns bioluminescent halftone wake ripples.
	const fixedSeed = uint64(0x20261115)
	_, ttBasePtr := makeApp(fixedSeed)
	ttBasePtr.Advance(90 * time.Millisecond)
	basePtrImg := cloneTestRGBA(ttBasePtr.Image())

	_, ttMovedPtr := makeApp(fixedSeed)
	ttMovedPtr.Move(330, 84)
	ttMovedPtr.Move(368, 96)
	ttMovedPtr.Advance(90 * time.Millisecond)
	if wakeDiff := countCosmosRegionDiffPixels(basePtrImg, ttMovedPtr.Image(), 290, 40, 440, 160); wakeDiff <= 25 {
		t.Fatalf("expected pointer wake ripple to illuminate local open sky (diffPixels=%d <= 25)", wakeDiff)
	}

	// 5. Micro-interaction: typing in composer triggers outward breathing wave around composer perimeter.
	_, ttBaseKey := makeApp(fixedSeed)
	ttBaseKey.Advance(140 * time.Millisecond)
	baseKeyImg := cloneTestRGBA(ttBaseKey.Image())

	aKey, ttTypedKey := makeApp(fixedSeed)
	blkKey := aKey.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pvKey := aKey.chatCtrl().State.EnsurePaneView(blkKey)
	pvKey.Draft = "design a quantum cosmos"
	ttTypedKey.Frame()
	ttTypedKey.Advance(140 * time.Millisecond)
	if !pvKey.Cosmos.PulseActive(0) && pvKey.Cosmos.PulseHead() == 0 {
		t.Fatal("expected draft change to emit composer breathing pulse")
	}
	if pulseDiff := countCosmosRegionDiffPixels(baseKeyImg, ttTypedKey.Image(), 260, 120, 460, 250); pulseDiff <= 15 {
		t.Fatalf("expected typing breathing pulse to illuminate peripheral stardust/wave (diffPixels=%d <= 15)", pulseDiff)
	}

	// 6. Animation Style: Off freezes cosmic scene completely across time, pointer movement, AND open-sky clicks.
	a1.motion = int(kit.MotionOff)
	tt1.Frame()
	off0 := cloneTestRGBA(tt1.Image())
	tt1.ClickAt(380, 115)
	tt1.Move(350, 90)
	tt1.Move(395, 110)
	tt1.Advance(2 * time.Second)
	if !bytes.Equal(off0.Pix, tt1.Image().Pix) {
		t.Fatal("expected zero pixel change in cosmos background under Animation Style: Off")
	}

	// 7. System ReduceMotion also freezes cosmos across click, pointer move, and time.
	a1.motion = int(kit.MotionSnappy)
	tt1.SetPreferences(ui.Preferences{ReduceMotion: true})
	tt1.Frame()
	rm0 := cloneTestRGBA(tt1.Image())
	tt1.ClickAt(380, 115)
	tt1.Move(340, 100)
	tt1.Advance(2 * time.Second)
	if !bytes.Equal(rm0.Pix, tt1.Image().Pix) {
		t.Fatal("expected zero pixel change in cosmos background under system ReduceMotion")
	}

	// 8. Terraria Starfury & Star Wrath: ambient weights, click-to-summon ("指哪落哪"), composer isolation, submit volley, and impact burst.
	var sawStarfury, sawWrath bool
	var probe cosmos.DirectorState
	probe.Init(0x51a4f00d, time.Now())
	for i := 0; i < 200; i++ {
		k := probe.PickKindAndAdvance()
		if k == cosmos.KindStarfury {
			sawStarfury = true
		}
		if k == cosmos.KindMeteorTrio {
			sawWrath = true
		}
	}
	if !sawStarfury || !sawWrath {
		t.Fatalf("expected ambient pickKind to emit both Starfury (%v) and Star Wrath (%v)", sawStarfury, sawWrath)
	}

	// Click in blank upper-left sky summons a Starfury strike right onto the clicked coordinate.
	const strikeSeed = uint64(0x9e3779b9)
	aBaseClick, ttBaseClick := makeApp(strikeSeed)
	_ = aBaseClick
	ttBaseClick.Advance(300 * time.Millisecond)
	baseFlightImg := cloneTestRGBA(ttBaseClick.Image())
	ttBaseClick.Advance(380 * time.Millisecond)
	baseBurstImg := cloneTestRGBA(ttBaseClick.Image())

	aClick, ttClick := makeApp(strikeSeed)
	blkClick := aClick.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pvClick := aClick.chatCtrl().State.EnsurePaneView(blkClick)
	beforeHead := pvClick.Cosmos.StrikeHead()
	ttClick.ClickAt(380, 175)
	if pvClick.Cosmos.StrikeHead() <= beforeHead {
		t.Fatalf("expected clicking open sky to summon a Starfury strike (head stayed %d)", pvClick.Cosmos.StrikeHead())
	}
	ttClick.Advance(300 * time.Millisecond)
	if flightDiff := countCosmosRegionDiffPixels(baseFlightImg, ttClick.Image(), 280, 44, 520, 210); flightDiff <= 35 {
		t.Fatalf("expected Starfury diagonal flight streak above clicked point (diffPixels=%d <= 35)", flightDiff)
	}
	renderDir := os.Getenv("KONG_RENDER_DIR")
	saveCosmosSnap := func(tt *testpreview.Tester, name string) {
		if renderDir == "" {
			return
		}
		if err := os.MkdirAll(renderDir, 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(renderDir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}
	saveCosmosSnap(ttClick, "starfury-flight-dark")

	ttClick.Advance(380 * time.Millisecond)
	if burstDiff := countCosmosRegionDiffPixels(baseBurstImg, ttClick.Image(), 310, 110, 460, 240); burstDiff <= 30 {
		t.Fatalf("expected Starfury impact starburst around clicked point (diffPixels=%d <= 30)", burstDiff)
	}
	saveCosmosSnap(ttClick, "starfury-burst-dark")

	// Clicking inside central composer card must NOT summon an intrusive sky strike.
	headBeforeComposer := pvClick.Cosmos.StrikeHead()
	ttClick.ClickAt(620, 355)
	if pvClick.Cosmos.StrikeHead() != headBeforeComposer {
		t.Fatalf("expected click inside central composer to not summon Starfury strike (before=%d after=%d)", headBeforeComposer, pvClick.Cosmos.StrikeHead())
	}

	// Prompt submit pulse summons a 3-star Star Wrath celebratory volley.
	headBeforeSubmit := pvClick.Cosmos.StrikeHead()
	pvClick.Cosmos.TriggerSubmitPulse(ttClick.Now())
	if pvClick.Cosmos.StrikeHead() != headBeforeSubmit+3 {
		t.Fatalf("expected triggerSubmitPulse to summon 3-star Star Wrath volley (got +%d)", pvClick.Cosmos.StrikeHead()-headBeforeSubmit)
	}

	// Render a crisp 3-star Star Wrath volley frame on Light theme for visual audit when KONG_RENDER_DIR is set.
	if renderDir != "" {
		aLight, ttLight := makeApp(strikeSeed)
		aLight.prefs.Interface.Scheme = 1
		aLight.prefs.Interface.Material = 1
		aLight.material = 1
		ttLight.SetDark(false)
		ttLight.SetVibrancy(false)
		ttLight.Frame()
		blkL := aLight.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
		pvL := aLight.chatCtrl().State.EnsurePaneView(blkL)
		pvL.Cosmos.TriggerSubmitPulse(ttLight.Now())
		ttLight.Advance(360 * time.Millisecond)
		saveCosmosSnap(ttLight, "starwrath-volley-light")
	}
}

func TestAgentNewSessionSweepAcrossComposerFeel(t *testing.T) {
	renderDir := os.Getenv("KONG_RENDER_DIR")
	if renderDir != "" {
		if err := os.MkdirAll(renderDir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	saveSnap := func(tt *testpreview.Tester, name string) {
		t.Helper()
		if renderDir == "" {
			return
		}
		f, err := os.Create(filepath.Join(renderDir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}
	cloneRGBA := func(src *image.RGBA) *image.RGBA {
		cp := image.NewRGBA(src.Bounds())
		copy(cp.Pix, src.Pix)
		return cp
	}
	countDiffBox := func(aImg, bImg *image.RGBA, rx, ry, halfW, halfH float32) int {
		b := aImg.Bounds()
		x0 := max(b.Min.X, int(rx-halfW))
		x1 := min(b.Max.X, int(rx+halfW))
		y0 := max(b.Min.Y, int(ry-halfH))
		y1 := min(b.Max.Y, int(ry+halfH))
		diff := 0
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				if aImg.RGBAAt(x, y) != bImg.RGBAAt(x, y) {
					diff++
				}
			}
		}
		return diff
	}

	makeSweepApp := func(dark bool, mode kit.MotionMode) (*app, *testpreview.Tester, *chat.PaneView) {
		t.Helper()
		h := newAgentTestHarness(t, nil)
		a := newApp()
		a.chatCtrl().State.CosmosSeedOverride = 0x51a7f00d
		a.prefs.Interface.Language = "en"
		if dark {
			a.prefs.Interface.Scheme = 2
		} else {
			a.prefs.Interface.Scheme = 1
		}
		a.prefs.Interface.Material = 1
		a.prefs.Interface.Motion = int(mode)
		a.material = 1
		a.motion = int(mode)
		a.setTestAgentService(h.svc)
		_, snap, err := h.svc.AddProject("Kong-Repo", h.repoDir)
		if err != nil {
			t.Fatal(err)
		}
		a.chatCtrl().ApplyAgentIndex(snap)

		tt := testpreview.NewTester(t, a.view, 1024, 680)
		tt.SetDark(dark)
		tt.SetVibrancy(false)
		tt.Frame()
		blk := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
		return a, tt, a.chatCtrl().State.EnsurePaneView(blk)
	}

	for _, tc := range []struct {
		name string
		dark bool
		snap string
	}{
		{name: "light-cosmos", dark: false, snap: "sweep-light-cosmos"},
		{name: "dark-cosmos", dark: true, snap: "sweep-dark-cosmos"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, tt, pv := makeSweepApp(tc.dark, kit.MotionNatural)
			if tt.FramePending() {
				t.Fatal("initial new-session frame should not arm AnimationFrame before interaction")
			}
			_, ttBase, _ := makeSweepApp(tc.dark, kit.MotionNatural)

			inRect, ok := tt.Find(a.msg().AgentComposerPlaceholder())
			if !ok {
				t.Fatal("missing composer placeholder")
			}
			attachBtn, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentAttachFiles())
			if !ok {
				t.Fatal("missing attach button")
			}
			sendBtn, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentSend())
			if !ok {
				t.Fatal("missing send button")
			}

			startX := inRect.X + inRect.W*0.82
			startY := sendBtn.Bounds.Y + sendBtn.Bounds.H + 88
			endX := inRect.X + inRect.W*0.20
			endY := inRect.Y - 122

			const steps = 10
			sawPending := false
			for i := 0; i < steps; i++ {
				u := float32(i) / float32(steps-1)
				px := startX + (endX-startX)*u
				py := startY + (endY-startY)*u
				tt.Move(px, py)
				if cur := tt.Cursor(); cur != ui.CursorDefault {
					t.Fatalf("step %d at (%.1f, %.1f): expected CursorDefault during rapid bottom-to-top sweep, got %v", i, px, py, cur)
				}
				tt.Advance(12 * time.Millisecond)
				ttBase.Advance(12 * time.Millisecond)
				if tt.FramePending() {
					sawPending = true
				}
			}
			if !sawPending {
				t.Fatal("expected AnimationFrame pending while wake ripples are active")
			}
			if pv.Cosmos.RippleHead() < 6 {
				t.Fatalf("expected high-density unbroken wake trail (>=6 ripples), got %d", pv.Cosmos.RippleHead())
			}

			tt.Advance(16 * time.Millisecond)
			ttBase.Advance(16 * time.Millisecond)
			saveSnap(tt, tc.snap)

			sweepImg := cloneRGBA(tt.Image())
			baseImg := cloneRGBA(ttBase.Image())
			belowDiff := countDiffBox(sweepImg, baseImg, startX, startY, 55, 55)
			aboveDiff := countDiffBox(sweepImg, baseImg, endX, endY, 55, 55)
			if belowDiff == 0 || aboveDiff == 0 {
				t.Fatalf("%s expected visible wake/stardust response both below and above composer (belowDiff=%d aboveDiff=%d)", tc.name, belowDiff, aboveDiff)
			}

			// Allow wakes/ripples to expire cleanly and confirm idle drop back from AnimationFrame.
			tt.Advance(1100 * time.Millisecond)
			if tt.FramePending() {
				t.Fatal("expected AnimationFrame to disarm once all ripples/pulses expire")
			}

			// Dwell settle on composer input: stays CursorDefault during initial entry & micro-jitter, then becomes CursorText after 65ms.
			inX := inRect.X + inRect.W*0.5
			inY := inRect.Y + inRect.H*0.5
			tt.Move(inX, inY)
			if cur := tt.Cursor(); cur != ui.CursorDefault {
				t.Fatalf("expected CursorDefault immediately on entering input, got %v", cur)
			}
			tt.Advance(25 * time.Millisecond)
			tt.Move(inX+2, inY)
			tt.Advance(15 * time.Millisecond)
			if cur := tt.Cursor(); cur != ui.CursorDefault {
				t.Fatalf("expected CursorDefault before 65ms dwell completes, got %v", cur)
			}
			tt.Advance(35 * time.Millisecond)
			if cur := tt.Cursor(); cur != ui.CursorText {
				t.Fatalf("expected CursorText after 65ms dwell, got %v", cur)
			}

			// Buttons inside composer-card must preserve CursorDefault even after card settled.
			tt.Move(attachBtn.Bounds.X+attachBtn.Bounds.W*0.5, attachBtn.Bounds.Y+attachBtn.Bounds.H*0.5)
			if cur := tt.Cursor(); cur != ui.CursorDefault {
				t.Fatalf("expected CursorDefault on attach button, got %v", cur)
			}
			tt.Move(sendBtn.Bounds.X+sendBtn.Bounds.W*0.5, sendBtn.Bounds.Y+sendBtn.Bounds.H*0.5)
			if cur := tt.Cursor(); cur != ui.CursorDefault {
				t.Fatalf("expected CursorDefault on send button, got %v", cur)
			}

			// Leaving card resets settle state; immediate Press on input settles at 0ms.
			tt.Move(endX, endY)
			if cur := tt.Cursor(); cur != ui.CursorDefault {
				t.Fatalf("expected CursorDefault outside card, got %v", cur)
			}
			tt.Move(inX, inY)
			tt.Press(inX, inY)
			if cur := tt.Cursor(); cur != ui.CursorText {
				t.Fatalf("expected CursorText immediately on Press inside input, got %v", cur)
			}
			tt.Release(inX, inY)

			// Click outside then click blank toolbar area inside composer-card to verify unified click-to-focus without spawning Starfury.
			tt.ClickAt(endX, inRect.Y-140)
			if tt.Focused(a.msg().AgentComposerPlaceholder()) {
				t.Fatal("expected click outside composer card to blur input")
			}
			strikesBefore := pv.Cosmos.StrikeHead()
			blankX := (attachBtn.Bounds.X + attachBtn.Bounds.W + sendBtn.Bounds.X) * 0.5
			blankY := attachBtn.Bounds.Y + attachBtn.Bounds.H*0.5
			tt.ClickAt(blankX, blankY)
			if !tt.Focused(a.msg().AgentComposerPlaceholder()) {
				t.Fatal("expected clicking blank space inside composer-card to focus input")
			}
			if cur := tt.Cursor(); cur != ui.CursorText {
				t.Fatalf("expected CursorText after clicking blank composer card, got %v", cur)
			}
			tt.Type("hello cosmos")
			tt.Frame()
			if pv.Draft != "hello cosmos" {
				t.Fatalf("expected typed draft after blank card click, got %q", pv.Draft)
			}
			if pv.Cosmos.StrikeHead() != strikesBefore {
				t.Fatalf("expected blank composer-card click not to spawn cosmos strike (%d -> %d)", strikesBefore, pv.Cosmos.StrikeHead())
			}
		})
	}

	t.Run("motion-off-and-reduce-motion", func(t *testing.T) {
		for _, useReduce := range []bool{false, true} {
			mode := kit.MotionOff
			if useReduce {
				mode = kit.MotionNatural
			}
			a, tt, pv := makeSweepApp(false, mode)
			if useReduce {
				tt.SetPreferences(ui.Preferences{ReduceMotion: true})
				tt.Frame()
			}
			inRect, ok := tt.Find(a.msg().AgentComposerPlaceholder())
			if !ok {
				t.Fatal("missing placeholder")
			}
			attachBtn, _ := tt.AccessByRole(ui.RoleButton, a.msg().AgentAttachFiles())
			sendBtn, _ := tt.AccessByRole(ui.RoleButton, a.msg().AgentSend())

			for i := 0; i < 6; i++ {
				py := (sendBtn.Bounds.Y + 60) - float32(i)*38
				tt.Move(inRect.X+inRect.W*0.5, py)
				if cur := tt.Cursor(); cur != ui.CursorDefault {
					t.Fatalf("reduce=%v step %d: expected CursorDefault on sweep, got %v", useReduce, i, cur)
				}
				tt.Advance(12 * time.Millisecond)
			}
			if tt.FramePending() {
				t.Fatalf("reduce=%v: expected no pending AnimationFrame when motion disabled", useReduce)
			}
			if pv.Cosmos.RippleHead() != 0 {
				t.Fatalf("reduce=%v: expected 0 cosmos wake ripples when motion disabled, got %d", useReduce, pv.Cosmos.RippleHead())
			}

			blankX := (attachBtn.Bounds.X + attachBtn.Bounds.W + sendBtn.Bounds.X) * 0.5
			blankY := attachBtn.Bounds.Y + attachBtn.Bounds.H*0.5
			tt.ClickAt(blankX, blankY)
			if !tt.Focused(a.msg().AgentComposerPlaceholder()) {
				t.Fatalf("reduce=%v: expected blank card click to focus input", useReduce)
			}
		}
	})
}

func TestAgentSessionRunningTimerStaysAtRightEdge(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)
	a.chatCtrl().State.SidebarShelves.WorkingExpanded = true
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("Kong", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Align running session status with the sidebar edge", "", "")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now().Add(-130*time.Minute - 10*time.Second).UnixMilli()
	sess.Status = "running"
	sess.TurnStartedAt = &start
	snap.Sessions = []agentproto.Session{sess}
	a.chatCtrl().ApplyAgentIndex(snap)
	tt := newTester(t, a)
	clock := kit.FormatSidebarDuration(a.msg(), 130*time.Minute)
	measure := func() (ui.Rect, float32) {
		t.Helper()
		row, ok := tt.AccessByRole(ui.RoleButton, sess.Title)
		if !ok || row.Offscreen {
			t.Fatalf("running session row missing: %v", tt.Texts())
		}
		timer, ok := tt.Find(clock)
		if !ok || timer.X < row.Bounds.X || timer.Y < row.Bounds.Y || timer.Y+timer.H > row.Bounds.Y+row.Bounds.H {
			t.Fatalf("timer %q missing in running session row: row=%+v timer=%+v", clock, row.Bounds, timer)
		}
		return timer, row.Bounds.X + row.Bounds.W - timer.X - timer.W
	}
	_, baseline := measure()
	pinned, _, err := h.svc.SetSessionPinned(sess.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	sess.PinnedAt = pinned.PinnedAt
	sess.Lineage.ForkedFromID = "parent-session"
	snap.Sessions = []agentproto.Session{sess}
	a.chatCtrl().ApplyAgentIndex(snap)
	tt.Frame()
	timer, inset := measure()
	if math.Abs(float64(inset-baseline)) > 1 {
		t.Fatalf("pin and fork must leave the status at the same right inset: plain=%.1f pinned/forked=%.1f", baseline, inset)
	}
	pin, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentUnpinSession())
	if !ok || pin.Offscreen || pin.Bounds.X+pin.Bounds.W > timer.X {
		t.Fatalf("unpin button must be before the running status: pin=%+v timer=%+v", pin.Bounds, timer)
	}
	saveWorkspaceSnapshot(t, tt, "session-row-running-status")
	click(t, tt, a.msg().AgentUnpinSession())
	if pinned := h.svc.Index().Sessions[0].PinnedAt; pinned != nil {
		t.Fatal("clicking the pin in the running row should unpin the session")
	}
}

func TestAgentSessionRowHoverShowsInlineSettleAction(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Material = 0
	a.material = 0
	a.prefs.Interface.Scheme = 1
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("Kong", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Session One", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	a.chatCtrl().BindActivePaneToSession(sess.ID)

	tt := newTester(t, a)
	tt.Frame()
	rect, ok := tt.Find("Session One")
	if !ok {
		t.Fatal("missing Session One card")
	}
	tt.Move(rect.X+rect.W/2, rect.Y+rect.H/2)
	tt.Frame()
	action, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentSettleSession())
	if !ok || action.Offscreen {
		t.Fatal("session row hover should expose the T3 Settle action")
	}
	if action.Bounds.X < rect.X || action.Bounds.X+action.Bounds.W > rect.X+rect.W ||
		action.Bounds.Y < rect.Y || action.Bounds.Y+action.Bounds.H > rect.Y+30 {
		t.Fatalf("Settle action should stay in the card's top-right slot: row=%+v action=%+v", rect, action.Bounds)
	}
	if dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR")); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, "session-row-hover-settle.png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAgentPixelEffortSliderGalaxyAndMotionOff(t *testing.T) {
	renderDir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR"))
	if renderDir != "" {
		if err := os.MkdirAll(renderDir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	saveSnap := func(tt *testpreview.Tester, name string) {
		t.Helper()
		if renderDir == "" {
			return
		}
		tt.Frame()
		f, err := os.Create(filepath.Join(renderDir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}

	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Material = 1
	a.material = 1
	a.prefs.Interface.Scheme = 1
	a.motion = int(kit.MotionSnappy)
	a.setTestAgentService(h.svc)
	a.chatCtrl().State.ProviderStat.DaemonLoaded = true
	a.chatCtrl().State.ProviderStat.Daemon = agentproto.DaemonStatus{
		Running:   true,
		CodexPath: "/opt/homebrew/bin/codex",
		Models: []agentproto.ModelOption{
			{
				Model:                  "gpt-6-astra",
				DisplayName:            "GPT-6 Astra",
				IsDefault:              true,
				DefaultReasoningEffort: "medium",
				SupportedEfforts:       []string{"none", "low", "medium", "high", "xhigh", "max"},
			},
			{
				Model:                  "gpt-6.1-sol",
				DisplayName:            "GPT-6.1-Sol",
				DefaultReasoningEffort: "high",
				SupportedEfforts:       []string{"low", "medium", "high", "xhigh"},
			},
		},
	}

	proj, snap, err := h.svc.AddProject("Kong", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	_ = proj

	tt := newTester(t, a)
	tt.SetDark(false)
	tt.SetVibrancy(false)
	tt.Frame()

	saveSnap(tt, "effort-slider-01-strip-light")

	meBtn, ok := tt.AccessByRole(ui.RoleButton, "Default Model · Medium")
	if !ok {
		t.Fatal("missing bottom-right Default Model · Medium trigger")
	}
	tt.ClickAt(meBtn.Bounds.X+meBtn.Bounds.W/2, meBtn.Bounds.Y+meBtn.Bounds.H/2)
	tt.Frame()

	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	sInfo, ok := tt.AccessByRole(ui.RoleSlider, a.msg().AgentEffortGroupLabel())
	if !ok {
		t.Fatal("missing pixel effort RoleSlider")
	}

	stopX := func(pos float32) float32 {
		return sInfo.Bounds.X + chat.EffortStopInset + (sInfo.Bounds.W-2*chat.EffortStopInset)*(pos/5.0)
	}
	cy := sInfo.Bounds.Y + sInfo.Bounds.H/2

	// 1. Continuous pointer drag tracks 1:1 while held and eases cleanly on release.
	tt.Press(stopX(2), cy)
	tt.Move(stopX(3.35), cy)
	if heldPos, _ := pv.EffortSlider.Thumb(tt.Now(), false); math.Abs(heldPos-3.35) > 0.15 || pv.EffortSlider.Level != 3 {
		t.Fatalf("expected 1:1 held thumb near 3.35 level 3 ('high'), got pos=%.2f level=%d effort=%q", heldPos, pv.EffortSlider.Level, pv.PickerUI.EffortOverride)
	}
	saveSnap(tt, "effort-slider-02-card-high-light")
	tt.Release(stopX(3.35), cy)
	tt.Advance(chat.EffortMoveDur + 40*time.Millisecond)
	tt.Frame()
	if easedPos, moving := pv.EffortSlider.Thumb(tt.Now(), false); math.Abs(easedPos-3) > 0.01 || moving || pv.PickerUI.EffortOverride != "high" {
		t.Fatalf("expected eased settle at level 3 ('high'), got pos=%.2f moving=%v effort=%q", easedPos, moving, pv.PickerUI.EffortOverride)
	}

	// 2. Step to highest stop (End) -> activates Galaxy pixel burst & starfield in Dark mode.
	a.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	tt.Frame()
	tt.Key(0, ui.KeyEnd)
	if pv.EffortSlider.Level != 5 || pv.PickerUI.EffortOverride != "max" {
		t.Fatalf("expected KeyEnd to reach top Galaxy stop 5 ('max'), got level=%d effort=%q", pv.EffortSlider.Level, pv.PickerUI.EffortOverride)
	}
	tt.Advance(190 * time.Millisecond)
	tt.Frame()
	if g := pv.EffortSlider.GalaxyLevel(tt.Now(), false); g < 0.9 {
		t.Fatalf("expected active Galaxy level >= 0.9 at top stop, got %.2f", g)
	}
	saveSnap(tt, "effort-slider-03-galaxy-dark")

	// 3. Fast mode toggle & model drill-down view & Reset button.
	fastBtn, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentFastMode())
	if !ok {
		t.Fatal("missing Fast mode button in effort popover")
	}
	tt.ClickAt(fastBtn.Bounds.X+fastBtn.Bounds.W/2, fastBtn.Bounds.Y+fastBtn.Bounds.H/2)
	tt.Frame()
	if !a.prefs.Interface.FastMode {
		t.Fatal("expected Fast mode button click to toggle FastMode=true")
	}

	drillBtn, ok := tt.AccessByRole(ui.RoleButton, "Default Model")
	if !ok {
		t.Fatal("missing model drill-down button")
	}
	tt.ClickAt(drillBtn.Bounds.X+drillBtn.Bounds.W/2, drillBtn.Bounds.Y+drillBtn.Bounds.H/2)
	tt.Frame()
	if !pv.PickerUI.ModelListOpen || !tt.HasText("GPT-6.1-Sol") {
		t.Fatalf("expected model list drill-down open with GPT-6.1-Sol, open=%v texts=%v", pv.PickerUI.ModelListOpen, tt.Texts())
	}
	saveSnap(tt, "effort-slider-04-model-list-dark")

	if _, ok := tt.AccessByRole(ui.RoleButton, "Reasoning effort"); ok {
		t.Fatal("model list drill-down should not render a back button")
	}
	tt.ClickAt(meBtn.Bounds.X+meBtn.Bounds.W/2, meBtn.Bounds.Y+meBtn.Bounds.H/2)
	tt.Frame()
	if pv.PickerUI.ModelPickerOpen || pv.PickerUI.ModelListOpen {
		t.Fatal("expected trigger click to close the model picker")
	}
	tt.ClickAt(meBtn.Bounds.X+meBtn.Bounds.W/2, meBtn.Bounds.Y+meBtn.Bounds.H/2)
	tt.Frame()
	if !pv.PickerUI.ModelPickerOpen || pv.PickerUI.ModelListOpen {
		t.Fatalf("expected reopening the picker to show the Effort slider view, open=%v listOpen=%v", pv.PickerUI.ModelPickerOpen, pv.PickerUI.ModelListOpen)
	}

	resetBtn, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentResetModelEffort())
	if !ok {
		t.Fatal("missing Reset button in Effort slider view")
	}
	tt.ClickAt(resetBtn.Bounds.X+resetBtn.Bounds.W/2, resetBtn.Bounds.Y+resetBtn.Bounds.H/2)
	tt.Advance(chat.EffortMoveDur)
	tt.Frame()
	if pv.PickerUI.ModelOverride != "" || pv.PickerUI.EffortOverride != "" || pv.EffortSlider.Level != 2 {
		t.Fatalf("expected Reset to clear overrides and restore default stop 2, got model=%q effort=%q level=%d", pv.PickerUI.ModelOverride, pv.PickerUI.EffortOverride, pv.EffortSlider.Level)
	}

	// 4. Live zh-Hans localization switch & Animation Style: Off (zero shimmer/shake pixel diffs).
	a.setLanguage("zh-Hans")
	a.prefs.Interface.Scheme = 1
	tt.SetDark(false)
	tt.Frame()
	if !tt.HasText(a.msg().AgentEffortFaster()) || !tt.HasText(a.msg().AgentEffortSmarter()) || !tt.HasText(a.msg().AgentEffortRecommended()) {
		t.Fatalf("expected localized zh-Hans effort slider hints, texts=%v", tt.Texts())
	}
	saveSnap(tt, "effort-slider-05-zh-light")

	a.motion = int(kit.MotionOff)
	tt.Frame()
	tt.ClickAt(stopX(5), cy)
	tt.Frame()
	imgA := tt.Image()
	tt.Advance(350 * time.Millisecond)
	tt.Frame()
	imgB := tt.Image()
	if diff := countCosmosRegionDiffPixels(imgA, imgB, 0, 0, imgA.Bounds().Dx(), imgA.Bounds().Dy()); diff != 0 {
		t.Fatalf("expected Animation Style: Off to freeze shimmer/blur/shake at Galaxy stop (diffPixels=%d)", diff)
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
	tt.SetSize(1100, 760)
	win := a.wsCtrl().EnsureLayout().ActiveWindow()
	blk := a.wsCtrl().EnsureLayout().Blocks[win.FocusedBlockID]

	// 1. Per-session attachment isolation across Session 1 -> Session 2 -> Draft -> Session 1.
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

	// 2. Typing follow-up text during async creatingSession survives bindCreated.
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

	// 3. Turn duration fallback in trace header + mid-stream Interrupted item + Hydrate restoration.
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
	if !tt.HasText(a.msg().AgentTurnInterrupted()) {
		t.Fatalf("expected hydrated interrupted turn badge %q, texts=%v", a.msg().AgentTurnInterrupted(), tt.Texts())
	}

	// Simulate streaming assistant item completed right before turn_completed(interrupted).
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
		if info.Name == a.msg().AgentTurnInterrupted() {
			intBadges++
		}
	}
	if intBadges != 1 {
		t.Fatalf("expected exactly 1 inline %q badge on interrupted stream reply, got %d", a.msg().AgentTurnInterrupted(), intBadges)
	}
}

func TestAgentWebSearchAndToolCardMarkdownRendering(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.motion = int(kit.MotionSnappy)
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Scheme = 1
	a.prefs.Interface.Material = 0
	a.setTestAgentService(h.svc)
	a.chatCtrl().State.ProviderStat.DaemonLoaded = true
	a.chatCtrl().State.ProviderStat.Daemon = agentproto.DaemonStatus{Running: true, CodexPath: "/opt/homebrew/bin/codex"}

	proj, _, err := h.svc.AddProject("Kong", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Today's news summary", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetDark(false)
	winW, winH := 1040, 740
	tt.SetSize(winW, winH)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	pv := a.chatCtrl().State.EnsurePaneView(a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID)
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true

	wsOut := strings.Join([]string{
		"Top Stories — https://news.example.com/headlines/2026-11-15",
		"  [16:31] International cooperation: open cities and regional growth [15:30] Connecting the Asia-Pacific through three stories [14:40] Dialogue and shared development [12:01] High-quality growth through better governance [10:07] Public services expand across the region",
		"Evening_News_Digest _ Example News — https://news.example.com/digest/2026-11-15",
		"  Evening news digest ... ### Today's Brief ... Organizers said the 2026 Global Business Summit will take place on November 17-18 in the host city, and preparations are complete.",
		"Daily news analysis · 2026-11-15 — Daily — https://reports.example.com/dailies/evening-2026-11-15/",
		"  > Published: November 15, 2026 (Sunday) | Items: 11 | Source: Example News transcript ... ## Top Stories ... The official bulletin is available at [Official bulletin](https://example.com/bulletin) and `inline_code`.",
		"News at eight - Newsroom - Example Regional News — https://regional.example.com/news/2026/11/14/story",
		"  Briefs ... ● November 13: The regional policy forum opened online. ... ● November 12: An emergency communications drill was held in the western region.",
		"World_News_K24 — https://world.example.com/k24?id=978078",
		"  According to the summit press office, the first briefing will be held at 17:30 on November 16 in the main press room. Journalists should arrive early.",
	}, "\n")

	mcpMdOut := strings.Join([]string{
		"### Search Notes",
		"- Reviewed [Release Spec](https://example.com/release) and `markdown.View`",
		"> Ready for review.",
	}, "\n")
	collabMdOut := strings.Join([]string{
		"#### Worker Summary",
		"- Checked **bold** formatting",
		"- Opened [Report](https://example.com/report)",
	}, "\n")

	sv.Items = []*chat.AgentRenderItem{
		{ID: "u-md", TurnID: "tm1", Kind: "user", Completed: true, Status: "completed", Text: "Let me check today's news"},
		{ID: "th-md", TurnID: "tm1", Kind: "thought", Completed: true, Status: "completed", DurationMs: 2000, ThoughtText: "Searching recent headlines and formatting results."},
		{
			ID: "ws-md", TurnID: "tm1", Kind: "web_search", Completed: true, Status: "completed", DurationMs: 2000,
			Query:  "Today's news November 16, 2026 headlines",
			Output: wsOut,
		},
		{
			ID: "mcp-md", TurnID: "tm1", Kind: "mcp_tool", Completed: true, Status: "completed", DurationMs: 120,
			ToolServer: "docs", ToolName: "fetch_summary", Query: `{"topic":"release"}`, Output: mcpMdOut,
		},
		{
			ID: "collab-md", TurnID: "tm1", Kind: "collab", Completed: true, Status: "completed", DurationMs: 150,
			ToolName: "explorer", Query: "gpt-6.1-mini", Text: "Inspect **Markdown** links in [Docs](https://example.com/collab)", Output: collabMdOut,
		},
		{ID: "a-md", TurnID: "tm1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", DurationMs: 100, Text: "Search summary complete."},
	}
	sv.Disclosures.TurnDurationMs["tm1"] = 4000
	sv.Disclosures.ExpandedThoughts["tm1"] = true
	sv.Disclosures.ExpandedTools["ws-md"] = true
	sv.ContentSeq++
	tt.Frame()
	tt.Advance(280 * time.Millisecond)
	tt.Frame()

	findBtn := func(prefix string) ui.AccessInfo {
		t.Helper()
		for _, info := range tt.AccessAll() {
			if info.Role == ui.RoleButton && strings.HasPrefix(info.Name, prefix) {
				return info
			}
		}
		t.Fatalf("missing button with prefix %q, texts=%v", prefix, tt.Texts())
		return ui.AccessInfo{}
	}
	scrollAndFind := func(prefix string) ui.AccessInfo {
		t.Helper()
		for i := 0; i < 12; i++ {
			for _, info := range tt.AccessAll() {
				if info.Role == ui.RoleButton && strings.HasPrefix(info.Name, prefix) &&
					info.Bounds.Y >= 56 && info.Bounds.Y+info.Bounds.H <= float32(winH)-180 {
					return info
				}
			}
			tt.Scroll(float32(winW)*0.65, float32(winH)*0.45, 0, 140)
			tt.Frame()
		}
		return findBtn(prefix)
	}

	// Compact WebSearch card stays under 240pt, renders clickable links, and shows footer button.
	compactH := sv.Disclosures.ToolCompactHeights["ws-md"]
	if compactH <= 0 || compactH >= toolcards.ScrollMaxHeight {
		t.Fatalf("expected compact WebSearch height in (0, 240), got %.1f", compactH)
	}
	if _, ok := tt.AccessByRole(ui.RoleLink, "https://news.example.com/headlines/2026-11-15"); !ok {
		t.Fatalf("expected clickable headline link in compact WebSearch card, access=%v", tt.AccessAll())
	}

	moreBtn := findBtn("Show 5 more lines")
	wsHdrBefore := findBtn("Searched web: Today's news November 16, 2026 headlines")
	hdrYBefore := wsHdrBefore.Bounds.Y
	outerScrollBefore := pv.Scroll.Y

	// Snappy animated expand keeps header anchored and smoothly reveals full Markdown content.
	tt.ClickAt(moreBtn.Bounds.X+moreBtn.Bounds.W/2, moreBtn.Bounds.Y+moreBtn.Bounds.H/2)
	for frame := 0; frame < 18; frame++ {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
		wsHdrNow := findBtn("Searched web: Today's news November 16, 2026 headlines")
		if math.Abs(float64(wsHdrNow.Bounds.Y-hdrYBefore)) > 1.5 {
			t.Fatalf("frame %d: WebSearch step header shifted from %.1f to %.1f", frame, hdrYBefore, wsHdrNow.Bounds.Y)
		}
		if math.Abs(float64(pv.Scroll.Y-outerScrollBefore)) > 0.5 {
			t.Fatalf("frame %d: outer scroll shifted from %.1f to %.1f", frame, outerScrollBefore, pv.Scroll.Y)
		}
	}

	// Verify rendered Markdown headings, links, preserved underscores, and absence of raw ### / > prefixes.
	for _, hName := range []string{"Today's Brief", "Top Stories"} {
		if _, ok := tt.AccessByRole(ui.RoleHeading, hName); !ok {
			t.Fatalf("expected rendered heading role %q in WebSearch card, access=%v", hName, tt.AccessAll())
		}
	}
	if tt.HasText("### Today's Brief") || tt.HasText("## Top Stories") {
		t.Fatalf("expected raw Markdown heading markers to be stripped after rendering, texts=%v", tt.Texts())
	}
	for _, rawText := range tt.Texts() {
		if strings.HasPrefix(strings.TrimSpace(rawText), "> Published:") {
			t.Fatalf("expected blockquote marker '>' to be rendered, not literal in %q", rawText)
		}
	}
	if !tt.HasText("Evening_News_Digest _ Example News") || !tt.HasText("World_News_K24") {
		t.Fatalf("expected literal underscores preserved in WebSearch titles, texts=%v", tt.Texts())
	}
	for _, linkName := range []string{
		"https://news.example.com/headlines/2026-11-15",
		"https://news.example.com/digest/2026-11-15",
		"https://reports.example.com/dailies/evening-2026-11-15/",
		"Official bulletin",
		"https://world.example.com/k24?id=978078",
	} {
		if _, ok := tt.AccessByRole(ui.RoleLink, linkName); !ok {
			t.Fatalf("expected rendered link %q in expanded WebSearch card", linkName)
		}
	}

	// Right-click a rendered link -> context menu offers Open Link & Copy Link -> Copy Link writes URL.
	pplLink, _ := tt.AccessByRole(ui.RoleLink, "https://news.example.com/headlines/2026-11-15")
	tt.RightClickAt(pplLink.Bounds.X+min(40, pplLink.Bounds.W*0.3), pplLink.Bounds.Y+pplLink.Bounds.H*0.5)
	if err := tt.ChooseMenuItem("Copy Link"); err != nil {
		t.Fatalf("expected Copy Link context menu on WebSearch URL (menu=%v): %v", tt.Menu(), err)
	}
	if tt.Clipboard() != "https://news.example.com/headlines/2026-11-15" {
		t.Fatalf("expected copied URL in clipboard, got %q", tt.Clipboard())
	}

	// Copy Output floating action copies raw WebSearch output and resets after 1500ms.
	wsHdr := findBtn("Searched web: Today's news November 16, 2026 headlines")
	lessBtn := findBtn("Show less")
	cardHoverX := lessBtn.Bounds.X + lessBtn.Bounds.W*0.5
	cardHoverY := wsHdr.Bounds.Y + wsHdr.Bounds.H + 20
	tt.Move(cardHoverX, cardHoverY)
	tt.Frame()
	copyBtn := findBtn("Copy Output")
	tt.ClickAt(copyBtn.Bounds.X+copyBtn.Bounds.W/2, copyBtn.Bounds.Y+copyBtn.Bounds.H/2)
	tt.Frame()
	if !strings.Contains(tt.Clipboard(), "Top Stories — https://news.example.com/headlines/2026-11-15") {
		t.Fatalf("unexpected WebSearch Copy Output payload: %q", tt.Clipboard())
	}
	tt.Advance(1600 * time.Millisecond)
	tt.Frame()

	// 3-input inner scroll check on expanded WebSearch card: Wheel, touchpad Scroll, and scrollbar drag.
	wsScroll := sv.ToolScrollState("ws-md")
	if wsScroll.MaxY <= 20 {
		t.Fatalf("expected expanded WebSearch Markdown card to overflow 240pt viewport (MaxY=%v)", wsScroll.MaxY)
	}
	innerMidX := lessBtn.Bounds.X + lessBtn.Bounds.W*0.45
	innerMidY := lessBtn.Bounds.Y - 80
	outerLockedY := pv.Scroll.Y
	tt.Move(innerMidX, innerMidY)
	tt.Scroll(innerMidX, innerMidY, 0, 90)
	tt.Frame()
	if wsScroll.Y <= 0 {
		t.Fatalf("expected touchpad Scroll to advance WebSearch inner Y>0, got %.1f", wsScroll.Y)
	}
	yAfterTouch := wsScroll.Y
	tt.Wheel(innerMidX, innerMidY, 0, 90)
	tt.Advance(240 * time.Millisecond)
	tt.Frame()
	if wsScroll.Y <= yAfterTouch {
		t.Fatalf("expected mouse Wheel to scroll WebSearch inner Y past %.1f, got %.1f", yAfterTouch, wsScroll.Y)
	}
	if math.Abs(float64(pv.Scroll.Y-outerLockedY)) > 0.5 {
		t.Fatalf("expected outer timeline scroll locked at %.1f during WebSearch inner scroll, got %.1f", outerLockedY, pv.Scroll.Y)
	}
	// Reset to top, then test scrollbar thumb drag down and back up.
	wsScroll.Y = 0
	tt.Frame()
	sbX := lessBtn.Bounds.X + lessBtn.Bounds.W - 5.5
	sbTopY := wsHdr.Bounds.Y + wsHdr.Bounds.H + 14
	tt.Press(sbX, sbTopY+14)
	tt.Frame()
	tt.Move(sbX, sbTopY+140)
	tt.Frame()
	tt.Release(sbX, sbTopY+140)
	tt.Frame()
	if wsScroll.Y <= 10 {
		t.Fatalf("expected scrollbar thumb drag to advance WebSearch inner Y>10, got %.1f", wsScroll.Y)
	}
	wsScroll.Y = 0
	tt.Frame()

	// Animation Style tests: Natural multi-frame & MotionOff + ReduceMotion 1-frame collapse/expand.
	tt.ClickAt(lessBtn.Bounds.X+lessBtn.Bounds.W/2, lessBtn.Bounds.Y+lessBtn.Bounds.H/2)
	tt.Advance(280 * time.Millisecond)
	tt.Frame()
	a.motion = int(kit.MotionNatural)
	moreBtn = findBtn("Show 5 more lines")
	tt.ClickAt(moreBtn.Bounds.X+moreBtn.Bounds.W/2, moreBtn.Bounds.Y+moreBtn.Bounds.H/2)
	tt.Frame()
	if !pv.ScrollAnchor.DisclosureAnimating {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
	tt.Advance(450 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("Show less") {
		t.Fatal("expected Natural motion WebSearch expansion to complete")
	}

	a.motion = int(kit.MotionOff)
	lessBtn = findBtn("Show less")
	tt.ClickAt(lessBtn.Bounds.X+lessBtn.Bounds.W/2, lessBtn.Bounds.Y+lessBtn.Bounds.H/2)
	if !tt.HasText("Show 5 more lines") {
		t.Fatal("expected MotionOff WebSearch collapse to settle in 1 frame")
	}
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	a.motion = int(kit.MotionSnappy)
	moreBtn = findBtn("Show 5 more lines")
	tt.ClickAt(moreBtn.Bounds.X+moreBtn.Bounds.W/2, moreBtn.Bounds.Y+moreBtn.Bounds.H/2)
	if !tt.HasText("Show less") {
		t.Fatal("expected ReduceMotion WebSearch expand to settle in 1 frame")
	}

	// Render PNG snapshots across Glass/Classic x Light/Dark when KONG_RENDER_DIR is set.
	if dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR")); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, spec := range []struct {
			name string
			mat  int
			dark bool
		}{
			{"ws-md-glass-light", 0, false},
			{"ws-md-glass-dark", 0, true},
			{"ws-md-classic-light", 1, false},
			{"ws-md-classic-dark", 1, true},
		} {
			a.material = spec.mat
			a.prefs.Interface.Material = spec.mat
			if spec.dark {
				a.prefs.Interface.Scheme = 2
			} else {
				a.prefs.Interface.Scheme = 1
			}
			tt.SetDark(spec.dark)
			tt.Frame()
			f, err := os.Create(filepath.Join(dir, spec.name+".png"))
			if err != nil {
				t.Fatal(err)
			}
			if err := png.Encode(f, tt.Image()); err != nil {
				f.Close()
				t.Fatal(err)
			}
			f.Close()
		}
		a.material = 0
		a.prefs.Interface.Material = 0
		a.prefs.Interface.Scheme = 1
		tt.SetDark(false)
		tt.Frame()
	}

	// Verify non-JSON Markdown rendering in MCP tool Result and Collab card.
	mcpStep := scrollAndFind("Called docs.fetch_summary")
	tt.ClickAt(mcpStep.Bounds.X+min(60, mcpStep.Bounds.W*0.5), mcpStep.Bounds.Y+mcpStep.Bounds.H*0.5)
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleHeading, "Search Notes"); !ok {
		t.Fatalf("expected MCP non-JSON Result Markdown heading 'Search Notes', access=%v", tt.AccessAll())
	}
	if _, ok := tt.AccessByRole(ui.RoleLink, "Release Spec"); !ok {
		t.Fatalf("expected MCP non-JSON Result Markdown link 'Release Spec', access=%v", tt.AccessAll())
	}

	collabStep := scrollAndFind("Agent: explorer")
	tt.ClickAt(collabStep.Bounds.X+min(60, collabStep.Bounds.W*0.5), collabStep.Bounds.Y+collabStep.Bounds.H*0.5)
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleHeading, "Worker Summary"); !ok {
		t.Fatalf("expected Collab Output Markdown heading 'Worker Summary', access=%v", tt.AccessAll())
	}
	if _, ok := tt.AccessByRole(ui.RoleLink, "Docs"); !ok {
		t.Fatalf("expected Collab Prompt Markdown link 'Docs', access=%v", tt.AccessAll())
	}

	// Live locale switch en <-> zh-Hans + narrow 720x480 bounds audit.
	a.setLanguage("zh-Hans")
	tt.Frame()
	if !tt.HasText("收起") {
		t.Fatalf("expected zh-Hans '收起' on WebSearch footer, texts=%v", tt.Texts())
	}
	winW, winH = 720, 480
	tt.SetSize(winW, winH)
	tt.Frame()
	footer := revealAgentTimelineControl(t, tt, pv, a.msg().AgentToolShowLess(), lessBtn.Bounds.H)
	if footer.X < 0 || footer.X+footer.W > float32(winW) {
		t.Fatalf("narrow 720x480 WebSearch footer overflows window: %+v", footer)
	}
	a.setLanguage("en")
	tt.Frame()
}

func TestAgentToolCardShellUnwrapDeduplicationAndFloatingActions(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	mainPath, _, _, _ := writeToolCardsTestRepoFiles(t, h.repoDir)

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionSnappy)
	a.setTestAgentService(h.svc)
	a.chatCtrl().State.ProviderStat.DaemonLoaded = true
	a.chatCtrl().State.ProviderStat.Daemon = agentproto.DaemonStatus{Running: true, CodexPath: "/opt/homebrew/bin/codex"}

	proj, _, err := h.svc.AddProject("Kong-Dedup", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Dedup QA", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	winW, winH := 1120, 760
	tt := newTester(t, a)
	tt.SetSize(winW, winH)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true

	longShellInner := "go test -count=1 ./internal/codexsvc/... -run TestUnwrapShellCommandWithLongArgumentsFlag --verbose=true"
	longWebQuery := strings.Repeat("mygo scrollable disclosure verification query ", 3) + "end"
	longDiff := strings.Join([]string{
		"--- a/main.go",
		"+++ b/main.go",
		"@@ -1,4 +1,5 @@",
		" package main",
		"-var oldVal = 1",
		"+var newVal = 2",
		"+var extra = 3",
	}, "\n")

	sv.Items = []*chat.AgentRenderItem{
		{ID: "u_d1", TurnID: "td1", Kind: "user", Completed: true, Status: "completed", Text: "Run read-only shell checks and search news."},
		{ID: "th_d1", TurnID: "td1", Kind: "thought", Completed: true, Status: "completed", DurationMs: 900, ThoughtText: "Running shell checks."},
		{ID: "sh_pwd", TurnID: "td1", Kind: "command", Completed: true, Status: "completed", DurationMs: 30, Command: "/bin/zsh -lc pwd", Output: "/Users/example/Kong"},
		{ID: "sh_date", TurnID: "td1", Kind: "command", Completed: true, Status: "completed", DurationMs: 30, Command: `/bin/zsh -lc "date '+%Y-%m-%d %H:%M:%S %Z'"`, Output: "2026-11-16 01:01:20 UTC"},
		{ID: "sh_git", TurnID: "td1", Kind: "command", Completed: true, Status: "completed", DurationMs: 30, Command: "/bin/zsh -lc 'git branch --show-current'", Output: "main"},
		{ID: "sh_long", TurnID: "td1", Kind: "command", Completed: true, Status: "completed", DurationMs: 120, Command: "/bin/zsh -lc '" + longShellInner + "'", Output: "PASS\nok  kong/internal/codexsvc 0.2s"},
		{
			ID: "read_d1", TurnID: "td1", Kind: "command", Completed: true, Status: "completed", DurationMs: 40,
			Command: "sed -n '1,10p' main.go",
			Actions: []agentproto.CommandActionMeta{{Kind: "read", Path: mainPath, Name: "main.go"}},
			Output:  "1: package main\n2: func main() {}",
		},
		{
			ID: "fc_d1", TurnID: "td1", Kind: "file_change", Completed: true, Status: "completed", DurationMs: 50,
			Changes: []agentproto.FileChangeMeta{{Path: mainPath, Kind: "update", Additions: 2, Deletions: 1, Diff: longDiff}},
		},
		{
			ID: "ws_short", TurnID: "td1", Kind: "web_search", Completed: true, Status: "completed", DurationMs: 500,
			Query: "Today's news November 16, 2026 headlines ...",
			Output: strings.Join([]string{
				"1. https://example.com/1 — Headline one",
				"2. https://example.com/2 — Headline two",
				"3. https://example.com/3 — Headline three",
				"4. https://example.com/4 — Headline four",
				"5. https://example.com/5 — Headline five",
				"6. https://example.com/6 — Headline six",
				"7. https://example.com/7 — Headline seven",
				"8. https://example.com/8 — Headline eight",
			}, "\n"),
		},
		{
			ID: "ws_long", TurnID: "td1", Kind: "web_search", Completed: true, Status: "completed", DurationMs: 500,
			Query:  longWebQuery,
			Output: "1. https://example.com/long — Result line",
		},
		{ID: "a_d1", TurnID: "td1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", DurationMs: 900, Text: "Done."},
	}
	sv.Disclosures.TurnDurationMs["td1"] = 900
	sv.Disclosures.ExpandedThoughts["td1"] = true
	sv.ContentSeq++
	tt.Frame()

	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.EnsurePaneView(blkID)

	countExact := func(texts []string, target string) int {
		n := 0
		for _, s := range texts {
			if s == target {
				n++
			}
		}
		return n
	}

	scrollToBtn := func(label string) ui.AccessInfo {
		t.Helper()
		sx := float32(winW) * 0.65
		sy := float32(winH) * 0.45
		for attempt := 0; attempt < 28; attempt++ {
			if info, ok := tt.AccessByRole(ui.RoleButton, label); ok {
				if info.Bounds.Y >= 56 && info.Bounds.Y+info.Bounds.H <= float32(winH)-180 {
					return info
				}
				if info.Bounds.Y < 56 {
					tt.Scroll(sx, sy, 0, -140)
				} else {
					tt.Scroll(sx, sy, 0, 140)
				}
			} else {
				tt.Scroll(sx, sy, 0, -160)
			}
			tt.Frame()
			tt.Advance(30 * time.Millisecond)
			tt.Frame()
		}
		info, ok := tt.AccessByRole(ui.RoleButton, label)
		if !ok {
			t.Fatalf("missing button %q, texts=%v", label, tt.Texts())
		}
		return info
	}

	// 1. Verify /bin/zsh -lc is stripped from outer step rows, context-menu Copy Command, and live zh-Hans labels.
	if tt.HasText("/bin/zsh") {
		t.Fatalf("did not expect raw /bin/zsh wrapper in timeline, texts=%v", tt.Texts())
	}
	pwdBtn := scrollToBtn("Ran pwd")
	scrollToBtn("Ran date '+%Y-%m-%d %H:%M:%S %Z'")
	scrollToBtn("Ran git branch --show-current")

	tt.RightClickAt(pwdBtn.Bounds.X+16, pwdBtn.Bounds.Y+pwdBtn.Bounds.H/2)
	if err := tt.ChooseMenuItem("Copy Command"); err != nil {
		t.Fatalf("ChooseMenuItem Copy Command failed: %v", err)
	}
	if got := tt.Clipboard(); got != "pwd" {
		t.Fatalf("expected unwrapped Copy Command clipboard %q, got %q", "pwd", got)
	}

	// Expand short shell commands -> each card shows its terminal header once.
	for _, lbl := range []string{"Ran pwd", "Ran date '+%Y-%m-%d %H:%M:%S %Z'", "Ran git branch --show-current"} {
		b := scrollToBtn(lbl)
		tt.ClickAt(b.Bounds.X+b.Bounds.W/2, b.Bounds.Y+b.Bounds.H/2)
		tt.Advance(260 * time.Millisecond)
		tt.Frame()
	}
	for _, wantOut := range []string{"/Users/example/Kong", "2026-11-16 01:01:20 UTC", "main"} {
		if !tt.HasText(wantOut) {
			t.Fatalf("expected expanded shell output %q, texts=%v", wantOut, tt.Texts())
		}
	}
	for _, hdr := range []string{"$ pwd", "$ git branch --show-current"} {
		if !tt.HasText(hdr) {
			t.Fatalf("expected terminal header %q inside card, texts=%v", hdr, tt.Texts())
		}
	}
	if tt.HasText("/bin/zsh") {
		t.Fatalf("did not expect raw /bin/zsh wrapper inside card, texts=%v", tt.Texts())
	}

	// 2. Hover the /Users/example/Kong shell card -> floating Copy Output button copies output & keeps 1500ms feedback timer.
	pwdBtn = scrollToBtn("Ran pwd")
	cardX := pwdBtn.Bounds.X + 80
	cardY := pwdBtn.Bounds.Y + pwdBtn.Bounds.H + 16
	tt.Move(cardX, cardY)
	tt.Frame()
	var copyBtn ui.AccessInfo
	foundCopy := false
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == "Copy Output" && info.Bounds.Y >= pwdBtn.Bounds.Y && info.Bounds.Y <= cardY+40 {
			copyBtn = info
			foundCopy = true
			break
		}
	}
	if !foundCopy {
		t.Fatalf("expected floating Copy Output button near expanded pwd card, access=%v", tt.AccessAll())
	}
	tt.ClickAt(copyBtn.Bounds.X+copyBtn.Bounds.W/2, copyBtn.Bounds.Y+copyBtn.Bounds.H/2)
	tt.Frame()
	if got := tt.Clipboard(); got != "/Users/example/Kong" {
		t.Fatalf("expected floating Copy Output clipboard %q, got %q", "/Users/example/Kong", got)
	}
	if sv.Disclosures.CopiedToolKey != "sh-sh_pwd" {
		t.Fatalf("expected active copiedToolKey sh-sh_pwd, got %q", sv.Disclosures.CopiedToolKey)
	}
	if countExact(tt.Texts(), "checkmark") != 1 {
		t.Fatalf("expected copied checkmark icon after click, texts=%v", tt.Texts())
	}
	tt.Move(10, 10)
	tt.Advance(800 * time.Millisecond)
	tt.Frame()
	if countExact(tt.Texts(), "checkmark") != 1 {
		t.Fatalf("expected copied checkmark icon to stay visible at 800ms (<1500ms), texts=%v", tt.Texts())
	}
	tt.Advance(800 * time.Millisecond)
	tt.Frame()
	if countExact(tt.Texts(), "checkmark") != 0 {
		t.Fatalf("expected copied checkmark icon to clear after 1600ms (>1500ms), texts=%v", tt.Texts())
	}

	// 3. Clamped (>90-rune) shell command reveals full unwrapped command inside card on Show more (never /bin/zsh).
	longShellBtn := scrollToBtn("Ran " + longShellInner)
	tt.ClickAt(longShellBtn.Bounds.X+longShellBtn.Bounds.W/2, longShellBtn.Bounds.Y+longShellBtn.Bounds.H/2)
	tt.Advance(260 * time.Millisecond)
	tt.Frame()
	if !tt.HasText(longShellInner) || tt.HasText("/bin/zsh") {
		t.Fatalf("expected clamped shell command to show unwrapped command without /bin/zsh, texts=%v", tt.Texts())
	}

	// 4. Read + single-file Diff: zero duplicate inner card headers (only the 22x22 floating open icon carries "main.go" label), inline language badge on outer Read row.
	readBtn := scrollToBtn("Read main.go")
	tt.ClickAt(readBtn.Bounds.X+readBtn.Bounds.W/2, readBtn.Bounds.Y+readBtn.Bounds.H/2)
	tt.Advance(260 * time.Millisecond)
	tt.Frame()
	if n := countExact(tt.Texts(), "main.go"); n != 1 {
		t.Fatalf("expected only the 1 floating open button label for main.go (got count=%d), texts=%v", n, tt.Texts())
	}
	if openBtn, ok := tt.AccessByRole(ui.RoleButton, "main.go"); !ok || openBtn.Bounds.W > 24 || openBtn.Bounds.H > 24 {
		t.Fatalf("expected compact 22x22 floating open button for main.go instead of header row, ok=%v bounds=%+v", ok, openBtn.Bounds)
	}
	if !tt.HasText("Go") {
		t.Fatalf("expected inline Go language badge on outer Read step row, texts=%v", tt.Texts())
	}

	diffBtn := scrollToBtn("Edited main.go")
	tt.ClickAt(diffBtn.Bounds.X+diffBtn.Bounds.W/2, diffBtn.Bounds.Y+diffBtn.Bounds.H/2)
	tt.Advance(260 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("+var newVal = 2") {
		t.Fatalf("expected single-file diff body to render cleanly, texts=%v", tt.Texts())
	}

	// 5. WebSearch in zh-Hans: compact + 收起 (More open) render zero duplicate query header for short queries;
	// clamped >90-rune query DOES reveal full query inside card when More is expanded.
	a.setLanguage("zh-Hans")
	tt.Frame()
	// Let the live label morph settle: during the crossfade the accessibility
	// tree carries the old and new label fragments as separate text elements.
	tt.Advance(600 * time.Millisecond)
	tt.Frame()
	wsBtn := scrollToBtn("已搜索网页：Today's news November 16, 2026 headlines ...")
	tt.ClickAt(wsBtn.Bounds.X+wsBtn.Bounds.W/2, wsBtn.Bounds.Y+wsBtn.Bounds.H/2)
	tt.Advance(260 * time.Millisecond)
	tt.Frame()
	if countExact(tt.Texts(), "Today's news November 16, 2026 headlines ...") != 0 {
		t.Fatalf("did not expect duplicate query header in compact web_search card, texts=%v", tt.Texts())
	}
	moreWs := scrollToBtn("展开其余 3 行")
	tt.ClickAt(moreWs.Bounds.X+moreWs.Bounds.W/2, moreWs.Bounds.Y+moreWs.Bounds.H/2)
	tt.Advance(260 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("收起") {
		t.Fatalf("expected zh-Hans '收起' button on expanded web_search, texts=%v", tt.Texts())
	}
	if countExact(tt.Texts(), "Today's news November 16, 2026 headlines ...") != 0 {
		t.Fatalf("did not expect duplicate query header in expanded 收起 web_search card, texts=%v", tt.Texts())
	}

	// Clamped >90-rune web_search query expands to full query text when More is clicked under Animation Style: Off.
	a.motion = int(kit.MotionOff)
	wsLongBtn := scrollToBtn("已搜索网页：" + longWebQuery)
	tt.ClickAt(wsLongBtn.Bounds.X+wsLongBtn.Bounds.W/2, wsLongBtn.Bounds.Y+wsLongBtn.Bounds.H/2)
	tt.Frame()
	if pv.ScrollAnchor.DisclosureAnimating {
		t.Fatal("expected Animation Style: Off web_search expand to settle in 1 frame without animating")
	}
	moreLongWs := scrollToBtn("展开全部")
	tt.ClickAt(moreLongWs.Bounds.X+moreLongWs.Bounds.W/2, moreLongWs.Bounds.Y+moreLongWs.Bounds.H/2)
	tt.Frame()
	if !tt.HasText(longWebQuery) {
		t.Fatalf("expected expanded >90-rune web_search query bar, texts=%v", tt.Texts())
	}

	// 6. Harmonized global icon vocabulary across tool step rows and card actions.
	if kit.CopyIcon.Symbol != "square.on.square" || kit.CopyIcon.SVG == nil {
		t.Fatalf("expected clean outline copyIcon square.on.square with SVG fallback, got %+v", kit.CopyIcon)
	}
	if agentPromptTraceIcon.Symbol != "list.bullet.indent" || agentPromptTraceIcon.SVG == nil {
		t.Fatalf("expected harmonized trace icon list.bullet.indent with SVG fallback, got %+v", agentPromptTraceIcon)
	}
	if kit.GlobeIcon.Symbol != "globe" || kit.GlobeIcon.SVG == nil {
		t.Fatalf("expected clean globeIcon without badge-plus blotch, got %+v", kit.GlobeIcon)
	}
	darkTheme := &ui.Theme{Dark: true, Text: kit.Colors(true).Text}
	pal := kit.Colors(true)
	tones := a.agentChatTones(darkTheme, pal)
	iconCases := []struct {
		name   string
		item   *chat.AgentRenderItem
		want   string
		active bool
	}{
		{
			name: "command",
			item: &chat.AgentRenderItem{Kind: "command", Completed: true, Status: "completed", Command: "pwd"},
			want: "terminal",
		},
		{
			name: "read-code",
			item: &chat.AgentRenderItem{
				Kind: "command", Completed: true, Status: "completed", Command: "sed -n '1,10p' main.go",
				Actions: []agentproto.CommandActionMeta{{Kind: "read", Name: "main.go", Path: filepath.Join(proj.RootPath, "main.go")}},
			},
			want: "doc.text",
		},
		{
			name: "single-file-change",
			item: &chat.AgentRenderItem{
				Kind: "file_change", Completed: true, Status: "completed",
				Changes: []agentproto.FileChangeMeta{{Path: filepath.Join(proj.RootPath, "main.go"), Kind: "update", Additions: 1}},
			},
			want:   "square.and.pencil",
			active: true,
		},
		{
			name: "multi-file-change",
			item: &chat.AgentRenderItem{
				Kind: "file_change", Completed: true, Status: "completed",
				Changes: []agentproto.FileChangeMeta{
					{Path: filepath.Join(proj.RootPath, "main.go"), Kind: "update"},
					{Path: filepath.Join(proj.RootPath, "other.go"), Kind: "add"},
				},
			},
			want: "square.and.pencil",
		},
		{
			name: "web-search",
			item: &chat.AgentRenderItem{Kind: "web_search", Completed: true, Status: "completed", Query: "go"},
			want: "globe",
		},
		{
			name: "mcp-tool",
			item: &chat.AgentRenderItem{Kind: "mcp_tool", Completed: true, Status: "completed", ToolName: "lookup"},
			want: "puzzlepiece.extension",
		},
		{
			name: "plan",
			item: &chat.AgentRenderItem{Kind: "plan", Completed: true, Status: "completed", Text: "[x] 1. Verify icons"},
			want: "checklist",
		},
	}
	for _, tc := range iconCases {
		ic, col := agentToolStepIcon(tc.item, pal, tones, tc.active, false, false, false)
		if ic.Symbol != tc.want || ic.Symbol == "" || ic.SVG == nil {
			t.Fatalf("%s: codexToolStepIcon symbol=%q svgNil=%v, want %q with SVG fallback", tc.name, ic.Symbol, ic.SVG == nil, tc.want)
		}
		if ic.Symbol == "chevron.left.forwardslash.chevron.right" {
			t.Fatalf("%s: tool step should not reuse jagged </> creation symbol", tc.name)
		}
		wantCol := tones.Tertiary
		if tc.active {
			wantCol = tones.Secondary
		}
		if col != wantCol {
			t.Fatalf("%s: calm monochrome icon color = %+v, want %+v", tc.name, col, wantCol)
		}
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
	tt.SetSize(1100, 760)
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
	tt.Move(traceBtn.Bounds.X+14, traceBtn.Bounds.Y+traceBtn.Bounds.H/2)
	tt.Frame()
	traceBtn, ok = findButtonContaining("meta-row-probe")
	if !ok {
		t.Fatal("running trace header disappeared while hovered")
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentCopyUserMessage()); !ok {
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

// TestCodexUserMetaAlignsToBubbleBottomRight guards the user turn meta row
// placement: it renders on its own line beneath the bubble and its trailing
// edge lines up with the bubble's trailing edge instead of sitting to the left
// of the bubble.
func TestAgentUserMetaAlignsToBubbleBottomRight(t *testing.T) {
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

	proj, _, err := h.svc.AddProject("MetaAlignRepo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Meta Align Session", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	a.chatCtrl().BindActivePaneToSession(sess.ID)

	tt := newTester(t, a)
	tt.SetSize(1100, 760)
	tt.Frame()

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status = "running"
	sv.ActiveTurnID = "tm2"
	const userText = "Hi there"
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "tm2", Kind: "user", Completed: true, Status: "completed", Text: userText, SentAtMs: time.Now().Add(-42 * time.Second).UnixMilli()},
		{ID: "c1", TurnID: "tm2", Kind: "command", Completed: false, Status: "running", Command: "sleep 30"},
	}
	sv.ContentSeq++
	tt.Frame()

	var traceBtn ui.AccessInfo
	foundTrace := false
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton && strings.Contains(info.Name, "sleep 30") {
			traceBtn = info
			foundTrace = true
			break
		}
	}
	if !foundTrace {
		t.Fatalf("missing running trace header button, texts=%v", tt.Texts())
	}
	tt.Move(traceBtn.Bounds.X+14, traceBtn.Bounds.Y+traceBtn.Bounds.H/2)
	tt.Frame()

	bubbleText, ok := tt.AccessByRole(ui.RoleText, userText)
	if !ok {
		t.Fatalf("missing user bubble text %q, texts=%v", userText, tt.Texts())
	}
	copyBtn, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentCopyUserMessage())
	if !ok {
		t.Fatalf("missing user meta copy button, texts=%v", tt.Texts())
	}

	if copyBtn.Bounds.Y < bubbleText.Bounds.Y+bubbleText.Bounds.H {
		t.Fatalf("user meta must sit below the bubble: metaTop=%.1f bubbleBottom=%.1f (meta=%+v bubble=%+v)",
			copyBtn.Bounds.Y, bubbleText.Bounds.Y+bubbleText.Bounds.H, copyBtn.Bounds, bubbleText.Bounds)
	}
	// The bubble hugs its text with 16pt horizontal padding, so its trailing
	// edge sits just past the text glyph box.
	bubbleRight := bubbleText.Bounds.X + bubbleText.Bounds.W + 16
	metaRight := copyBtn.Bounds.X + copyBtn.Bounds.W
	if delta := metaRight - bubbleRight; delta < -4 || delta > 4 {
		t.Fatalf("user meta trailing edge must line up with the bubble right edge: metaRight=%.1f bubbleRight=%.1f delta=%.1f (meta=%+v bubble=%+v)",
			metaRight, bubbleRight, delta, copyBtn.Bounds, bubbleText.Bounds)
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
	tt.SetSize(1100, 760)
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

	tt.Scroll(560, 260, 0, -240)
	tt.Frame()
	jp, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentJumpToLatest())
	if !ok {
		t.Fatalf("missing ↓ Jump to latest pill after scrolling up, texts=%v", tt.Texts())
	}

	minLuminance := func(img *image.RGBA, r ui.Rect) int {
		midY := int(r.Y + r.H/2)
		best := 255
		// Sample the pill face clear of the centered 16x16 chevron icon and outer border.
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
	tt.Move(jp.Bounds.X+jp.Bounds.W/2, jp.Bounds.Y+jp.Bounds.H/2)
	tt.Frame()
	jp, ok = tt.AccessByRole(ui.RoleButton, a.msg().AgentJumpToLatest())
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
	working, pinned, recents, _, settled, anyRunning = a.sidebarUI().ShelfBucketsFull()
	return working, pinned, recents, settled, anyRunning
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
