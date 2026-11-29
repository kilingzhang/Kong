package main

import (
	chat "kong/internal/ui/chat"
	"kong/internal/agentproto"
	companionui "kong/internal/ui/chat/companion"
	toolcards "kong/internal/ui/chat/toolcards"
	"slices"
	"testing"

	"kong/locales"
)

func TestAntigravityUIAlignmentSlashCompactEffortModalityAndSendBlock(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)
	tx := locales.In("en")

	proj, _, err := h.svc.AddProject("AlignUI", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Agy Alignment UI",
		Engine:    agentproto.EngineAntigravity,
	})
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	a.chatCtrl().State.ProviderStat.DaemonLoaded = true
	a.chatCtrl().State.ProviderStat.Daemon.Models = []agentproto.ModelOption{
		{Model: "gpt-5.3-codex", DisplayName: "GPT-5.3 Codex", IsDefault: true, SupportedEfforts: []string{"low", "high"}, InputModalities: []string{"text", "image"}},
	}
	a.chatCtrl().ApplyAntigravityStatus(localServerID, agentproto.AntigravityStatus{
		Installed: true,
		Account:   agentproto.AccountStatus{SignedIn: true, AccountLabel: "dev@example.com"},
		Models: []agentproto.ModelOption{
			{
				Model:                  "gemini-3-pro",
				DisplayName:            "Gemini 3 Pro",
				IsDefault:              true,
				DefaultReasoningEffort: "medium",
				SupportedEfforts:       []string{"minimal", "medium", "max"},
				InputModalities:        []string{"text", "image", "audio"},
			},
			{
				Model:           "gemini-3-text-only",
				DisplayName:     "Gemini 3 Text",
				InputModalities: []string{"text"},
			},
		},
		SlashCommands: []string{"clear", "compact", "brainstorm", "/plan-review"},
	})

	tt := newTester(t, a)
	tt.SetSize(1100, 780)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	blk := a.wsCtrl().EnsureLayout().Blocks[blkID]
	pv := a.chatCtrl().State.EnsurePaneView(blkID)

	// 1. Slash menu hides Codex-only /review and /fast, surfaces native Antigravity commands,
	// and exposes /compact only when the Antigravity server advertises it.
	items := a.chatCtrl().BuildAgentComposerPopupItems(chat.AgentComposerTriggerArgs{Blk: blk, Pv: pv, Proj: proj, HasProj: true, EffModel: "gemini-3-pro", Tx: tx, Trig: chat.AgentComposerTrigger{Kind: "/", Query: ""}})
	var titles []string
	compactCount := 0
	for _, it := range items {
		titles = append(titles, it.Title)
		if it.Title == "/compact" {
			compactCount++
		}
	}
	for _, forbidden := range []string{"/review", "/fast"} {
		if slices.Contains(titles, forbidden) {
			t.Fatalf("expected %s to be hidden for Antigravity, got %v", forbidden, titles)
		}
	}
	if compactCount != 1 {
		t.Fatalf("expected /compact once when advertised by Antigravity SlashCommands, got count=%d titles=%v", compactCount, titles)
	}
	if !slices.Contains(titles, "/brainstorm") || !slices.Contains(titles, "/plan-review") {
		t.Fatalf("expected Antigravity native slash commands in menu, got %v", titles)
	}
	stNoCompact := a.chatCtrl().State.ProviderStat.Antigravity
	stNoCompact.SlashCommands = []string{"clear", "brainstorm", "/plan-review"}
	a.chatCtrl().ApplyAntigravityStatus(localServerID, stNoCompact)
	noCompactItems := a.chatCtrl().BuildAgentComposerPopupItems(chat.AgentComposerTriggerArgs{Blk: blk, Pv: pv, Proj: proj, HasProj: true, EffModel: "gemini-3-pro", Tx: tx, Trig: chat.AgentComposerTrigger{Kind: "/", Query: ""}})
	for _, it := range noCompactItems {
		if it.Title == "/compact" {
			t.Fatalf("expected /compact to stay hidden when Antigravity does not advertise it, got %+v", noCompactItems)
		}
	}
	stWithCompact := a.chatCtrl().State.ProviderStat.Antigravity
	stWithCompact.SlashCommands = []string{"clear", "compact", "brainstorm", "/plan-review"}
	a.chatCtrl().ApplyAntigravityStatus(localServerID, stWithCompact)

	// 2. /effort cycles Antigravity model efforts rather than Codex efforts.
	nextEffort := a.chatCtrl().AgentCycleReasoningEffortForEngine(tx, localServerID, agentproto.EngineAntigravity, "gemini-3-pro", "medium")
	if nextEffort != "max" {
		t.Fatalf("expected Antigravity effort cycle medium -> max, got %q", nextEffort)
	}
	wrapEffort := a.chatCtrl().AgentCycleReasoningEffortForEngine(tx, localServerID, agentproto.EngineAntigravity, "gemini-3-pro", "max")
	if wrapEffort != "minimal" {
		t.Fatalf("expected Antigravity effort cycle max -> minimal, got %q", wrapEffort)
	}

	// 3. Modality check uses Antigravity model modalities instead of Codex.
	pv.Media = []agentproto.MediaInput{{Kind: agentproto.MediaKindLocalAudio, Path: "/tmp/voice.wav"}}
	if unsup := a.chatCtrl().AgentDraftUnsupportedModalityForEngine(localServerID, agentproto.EngineAntigravity, pv, "gemini-3-pro"); unsup != "" {
		t.Fatalf("expected gemini-3-pro to support audio, got unsupported=%q", unsup)
	}
	if unsup := a.chatCtrl().AgentDraftUnsupportedModalityForEngine(localServerID, agentproto.EngineAntigravity, pv, "gemini-3-text-only"); unsup != "audio" {
		t.Fatalf("expected gemini-3-text-only to flag unsupported audio, got %q", unsup)
	}
	pv.Media = nil

	// 4. Send block reason checks unavailable model / signed-out / missing catalog.
	if reason := a.settingsCtrl().AntigravitySendBlockReason(tx, localServerID, agentproto.EngineAntigravity, "gemini-3-pro"); reason != "" {
		t.Fatalf("expected available Antigravity model to be sendable, got %q", reason)
	}
	if reason := a.settingsCtrl().AntigravitySendBlockReason(tx, localServerID, agentproto.EngineAntigravity, "retired-model"); reason != tx.AgySendBlockModelUnavailable() {
		t.Fatalf("expected unavailable model block reason, got %q", reason)
	}

	// 5. Context ring popover shows manual Compact button when Antigravity advertises /compact,
	// hides it when /compact is not advertised, and omits auto-managed filler text.
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	winSize := int64(200000)
	sv.TokenUsage = &agentproto.TokenUsageSnapshot{
		TotalTokens:         42000,
		InputTokens:         42000,
		LastTurnTotalTokens: 42000,
		LastInputTokens:     42000,
		ModelContextWindow:  &winSize,
	}
	pv.ReqDeck.ContextPopoverOpen = true
	sv.ContentSeq++
	tt.Frame()
	if !slices.Contains(tt.Texts(), tx.AgentCompactAction()) {
		t.Fatalf("expected manual Compact button when Antigravity advertises /compact, texts=%v", tt.Texts())
	}
	stNoCompact.SlashCommands = []string{"clear", "brainstorm", "/plan-review"}
	a.chatCtrl().ApplyAntigravityStatus(localServerID, stNoCompact)
	sv.ContentSeq++
	tt.Frame()
	if slices.Contains(tt.Texts(), tx.AgentCompactAction()) {
		t.Fatalf("expected manual Compact button to be hidden when Antigravity omits /compact, texts=%v", tt.Texts())
	}
	stWithCompact.SlashCommands = []string{"clear", "compact", "brainstorm", "/plan-review"}
	a.chatCtrl().ApplyAntigravityStatus(localServerID, stWithCompact)
	for _, forbidden := range []string{"Context is managed automatically", "上下文由引擎自动管理"} {
		if slices.Contains(tt.Texts(), forbidden) {
			t.Fatalf("expected Antigravity context popover to omit %q, texts=%v", forbidden, tt.Texts())
		}
	}
	pv.ReqDeck.ContextPopoverOpen = false

	// 6. Checklist plan and approval security warning render cleanly.
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "Plan the work"},
		{ID: "t1-plan", TurnID: "t1", Kind: "plan", Source: "checklist", Completed: true, Status: "completed", Text: "- [x] Audit code\n- [-] Apply patch"},
	}
	sv.PendingRequests = []agentproto.PendingRequest{{
		ID:                  "req-warn-1",
		SessionID:           sess.ID,
		TurnID:              "t1",
		Kind:                agentproto.PendingRequestCommandExecution,
		Command:             "rm -rf build",
		AllowSessionScope:   true,
		SessionScopeWarning: "Allows shell commands without prompting for this thread.",
	}}
	sv.ContentSeq++
	tt.Frame()
	if !slices.Contains(tt.Texts(), "Allows shell commands without prompting for this thread.") {
		t.Fatalf("expected approval security warning row to render, texts=%v", tt.Texts())
	}
	if label := chat.AgentToolStepLabel(tx, h.repoDir, sv.Items[1]); label != "Tasks 1/2 · Apply patch" {
		t.Fatalf("expected T3-aligned checklist label %q, got %q", "Tasks 1/2 · Apply patch", label)
	}

	// 7. Antigravity subagent resolution and engine fallback work without Codex hardcoding.
	if eng := companionui.SubagentEffectiveEngine(agentproto.SubagentStateMeta{SubagentID: "antigravity:conv-99"}, nil); eng != agentproto.EngineAntigravity {
		t.Fatalf("expected antigravity subagent engine fallback, got %q", eng)
	}
	childSess, snap2, _, err := h.svc.UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
		ParentSessionID: sess.ID,
		ThreadID:        "conv-99",
		SubagentID:      "antigravity:conv-99",
		Role:            "Reviewer",
		Title:           "Reviewer",
		Origin:          agentproto.SubagentOriginProviderNative,
		Status:          agentproto.SubagentStatusRunning,
	})
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap2)
	resolved, ok := a.companion().ResolveSubagentSession("", "conv-99")
	if !ok || resolved.ID != childSess.ID {
		t.Fatalf("expected agentResolveSubagentSession to match antigravity child session, ok=%v resolved=%+v", ok, resolved)
	}

	// 8. turn_plan_updated settles immediately, updates task progress, isolates from tool groups, and extracts proposed plan title.
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "turn_plan_updated",
		SessionID: sess.ID,
		TurnID:    "t2",
		ItemID:    "t2-plan",
		Status:    "running",
		Text:      "- [-] Running step",
		Item: &agentproto.TurnItem{
			ID:     "t2-plan",
			Kind:   "plan",
			Source: "checklist",
			Status: "running",
			Text:   "- [-] Running step",
		},
	})
	planItem := sv.ItemByID["t2-plan"]
	if planItem == nil || !planItem.Completed || planItem.Status != "completed" || planItem.Source != "checklist" {
		t.Fatalf("expected checklist turn_plan_updated to settle immediately, got %+v", planItem)
	}
	if label := chat.AgentToolStepLabel(tx, h.repoDir, planItem); label != "Tasks 0/1 · Running step" {
		t.Fatalf("expected running step checklist label, got %q", label)
	}
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type:      "turn_plan_updated",
		SessionID: sess.ID,
		TurnID:    "t2",
		ItemID:    "t2-plan",
		Status:    "completed",
		Text:      "- [x] Running step",
		Item: &agentproto.TurnItem{
			ID:     "t2-plan",
			Kind:   "plan",
			Source: "checklist",
			Status: "completed",
			Text:   "- [x] Running step",
		},
	})
	if !planItem.Completed || planItem.Status != "completed" {
		t.Fatalf("expected completed checklist plan item, got %+v", planItem)
	}
	if label := chat.AgentToolStepLabel(tx, h.repoDir, planItem); label != "Tasks 1/1" {
		t.Fatalf("expected all-done checklist label %q, got %q", "Tasks 1/1", label)
	}
	groups := chat.BuildAgentTimelineGroups([]*chat.AgentRenderItem{
		{ID: "c1", TurnID: "t2", Kind: "command", Completed: true, Status: "completed", Command: "pwd"},
		planItem,
		{ID: "c2", TurnID: "t2", Kind: "command", Completed: true, Status: "completed", Command: "ls"},
	})
	if len(groups) != 3 || len(groups[1].Items) != 1 || groups[1].Items[0] != planItem || groups[1].Running {
		t.Fatalf("expected checklist plan to split into its own non-running group, got %+v", groups)
	}
	proposed := &chat.AgentRenderItem{
		ID: "p-prop", TurnID: "t2", Kind: "plan", Source: "proposed", Completed: true, Status: "completed",
		Text: "# Rollout Plan\n\n## Summary\n\n1. Step one",
	}
	if got := chat.AgentToolStepLabel(tx, h.repoDir, proposed); got != "Rollout Plan" {
		t.Fatalf("expected proposed plan heading %q, got %q", "Rollout Plan", got)
	}
	if stripped := toolcards.StripDisplayedPlanMarkdown(proposed.Text); stripped != "1. Step one" {
		t.Fatalf("expected stripped proposed plan body %q, got %q", "1. Step one", stripped)
	}

	// 9. Antigravity remembered model & effort are preserved when signed out / catalog empty.
	a.setComposerSelectionForProject(proj.ID, agentproto.EngineAntigravity, "gemini-3-pro", "max")
	a.chatCtrl().ApplyAntigravityStatus(localServerID, agentproto.AntigravityStatus{
		Installed: true,
		Account:   agentproto.AccountStatus{SignedIn: false},
		Models:    nil,
	})
	draftPV := &chat.PaneView{}
	a.chatCtrl().ApplyComposerSelectionFromProject(draftPV, proj.ID)
	if draftPV.PickerUI.EngineOverride != agentproto.EngineAntigravity || draftPV.PickerUI.ModelOverride != "gemini-3-pro" || draftPV.PickerUI.EffortOverride != "max" {
		t.Fatalf("expected remembered Antigravity model/effort to survive sign-out, got engine=%q model=%q effort=%q", draftPV.PickerUI.EngineOverride, draftPV.PickerUI.ModelOverride, draftPV.PickerUI.EffortOverride)
	}
}
