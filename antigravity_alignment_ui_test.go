package main

import (
	"slices"
	"strings"
	"testing"

	"kong/internal/agentsvc"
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
	sess, snap, err := h.svc.CreateSessionWithOptions(agentsvc.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Agy Alignment UI",
		Engine:    agentsvc.EngineAntigravity,
	})
	if err != nil {
		t.Fatal(err)
	}
	a.applyAgentIndex(snap)

	a.agent.daemonLoaded = true
	a.agent.daemon.Models = []agentsvc.ModelOption{
		{Model: "gpt-5.3-codex", DisplayName: "GPT-5.3 Codex", IsDefault: true, SupportedEfforts: []string{"low", "high"}, InputModalities: []string{"text", "image"}},
	}
	a.applyAntigravityStatus(localServerID, agentsvc.AntigravityStatus{
		Installed: true,
		Account:   agentsvc.AccountStatus{SignedIn: true, AccountLabel: "dev@example.com"},
		Models: []agentsvc.ModelOption{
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
	a.bindActivePaneToSession(sess.ID)
	blkID := a.ensureLayout().activeWindow().FocusedBlockID
	blk := a.ensureLayout().Blocks[blkID]
	pv := a.agent.ensurePaneView(blkID)

	// 1. Slash menu hides Codex-only /compact, /review, /fast and surfaces native Antigravity commands.
	items := a.buildAgentComposerPopupItems(blk, pv, proj, true, "gemini-3-pro", "", tx, agentComposerTrigger{kind: "/", query: ""})
	var titles []string
	for _, it := range items {
		titles = append(titles, it.title)
	}
	for _, forbidden := range []string{"/compact", "/review", "/fast"} {
		if slices.Contains(titles, forbidden) {
			t.Fatalf("expected %s to be hidden for Antigravity, got %v", forbidden, titles)
		}
	}
	if !slices.Contains(titles, "/brainstorm") || !slices.Contains(titles, "/plan-review") {
		t.Fatalf("expected Antigravity native slash commands in menu, got %v", titles)
	}

	// 2. /effort cycles Antigravity model efforts rather than Codex efforts.
	nextEffort := a.agentCycleReasoningEffortForEngine(tx, localServerID, agentsvc.EngineAntigravity, "gemini-3-pro", "medium")
	if nextEffort != "max" {
		t.Fatalf("expected Antigravity effort cycle medium -> max, got %q", nextEffort)
	}
	wrapEffort := a.agentCycleReasoningEffortForEngine(tx, localServerID, agentsvc.EngineAntigravity, "gemini-3-pro", "max")
	if wrapEffort != "minimal" {
		t.Fatalf("expected Antigravity effort cycle max -> minimal, got %q", wrapEffort)
	}

	// 3. Modality check uses Antigravity model modalities instead of Codex.
	pv.media = []agentsvc.MediaInput{{Kind: agentsvc.MediaKindLocalAudio, Path: "/tmp/voice.wav"}}
	if unsup := a.agentDraftUnsupportedModalityForEngine(localServerID, agentsvc.EngineAntigravity, pv, "gemini-3-pro"); unsup != "" {
		t.Fatalf("expected gemini-3-pro to support audio, got unsupported=%q", unsup)
	}
	if unsup := a.agentDraftUnsupportedModalityForEngine(localServerID, agentsvc.EngineAntigravity, pv, "gemini-3-text-only"); unsup != "audio" {
		t.Fatalf("expected gemini-3-text-only to flag unsupported audio, got %q", unsup)
	}
	pv.media = nil

	// 4. Send block reason checks unavailable model / signed-out / missing catalog.
	if reason := a.agentAntigravitySendBlockReason(tx, localServerID, agentsvc.EngineAntigravity, "gemini-3-pro"); reason != "" {
		t.Fatalf("expected available Antigravity model to be sendable, got %q", reason)
	}
	if reason := a.agentAntigravitySendBlockReason(tx, localServerID, agentsvc.EngineAntigravity, "retired-model"); reason != tx.AgySendBlockModelUnavailable() {
		t.Fatalf("expected unavailable model block reason, got %q", reason)
	}

	// 5. Context ring popover hides manual Compact button and omits auto-managed filler text for Antigravity.
	sv := a.agent.ensureSessionView(sess.ID)
	sv.hydrated = true
	winSize := int64(200000)
	sv.tokenUsage = &agentsvc.TokenUsageSnapshot{
		TotalTokens:         42000,
		InputTokens:         42000,
		LastTurnTotalTokens: 42000,
		LastInputTokens:     42000,
		ModelContextWindow:  &winSize,
	}
	pv.contextPopoverOpen = true
	sv.contentSeq++
	tt.Frame()
	if slices.Contains(tt.Texts(), tx.AgentCompactAction()) {
		t.Fatalf("expected manual Compact button to be hidden for Antigravity, texts=%v", tt.Texts())
	}
	for _, forbidden := range []string{"Context is managed automatically", "上下文由引擎自动管理"} {
		if slices.Contains(tt.Texts(), forbidden) {
			t.Fatalf("expected Antigravity context popover to omit %q, texts=%v", forbidden, tt.Texts())
		}
	}
	pv.contextPopoverOpen = false

	// 6. Checklist plan and approval security warning render cleanly.
	sv.items = []*agentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "Plan the work"},
		{ID: "t1-plan", TurnID: "t1", Kind: "plan", Source: "checklist", Completed: true, Status: "completed", Text: "- [x] Audit code\n- [-] Apply patch"},
	}
	sv.pendingRequests = []agentsvc.PendingRequest{{
		ID:                  "req-warn-1",
		SessionID:           sess.ID,
		TurnID:              "t1",
		Kind:                agentsvc.PendingRequestCommandExecution,
		Command:             "rm -rf build",
		AllowSessionScope:   true,
		SessionScopeWarning: "Allows shell commands without prompting for this thread.",
	}}
	sv.contentSeq++
	tt.Frame()
	if !slices.Contains(tt.Texts(), "Allows shell commands without prompting for this thread.") {
		t.Fatalf("expected approval security warning row to render, texts=%v", tt.Texts())
	}
	if label := agentToolStepLabel(tx, h.repoDir, sv.items[1]); strings.Contains(strings.ToLower(label), "proposed") {
		t.Fatalf("expected checklist plan title rather than proposed plan, got %q", label)
	}

	// 7. Antigravity subagent resolution and engine fallback work without Codex hardcoding.
	if eng := agentSubagentEffectiveEngine(agentsvc.SubagentStateMeta{SubagentID: "antigravity:conv-99"}, nil); eng != agentsvc.EngineAntigravity {
		t.Fatalf("expected antigravity subagent engine fallback, got %q", eng)
	}
	childSess, snap2, _, err := h.svc.UpsertSubagentSession(agentsvc.UpsertSubagentSessionOptions{
		ParentSessionID: sess.ID,
		ThreadID:        "conv-99",
		SubagentID:      "antigravity:conv-99",
		Role:            "Reviewer",
		Title:           "Reviewer",
		Origin:          agentsvc.SubagentOriginProviderNative,
		Status:          agentsvc.SubagentStatusRunning,
	})
	if err != nil {
		t.Fatal(err)
	}
	a.applyAgentIndex(snap2)
	resolved, ok := a.agentResolveSubagentSession("", "conv-99")
	if !ok || resolved.ID != childSess.ID {
		t.Fatalf("expected agentResolveSubagentSession to match antigravity child session, ok=%v resolved=%+v", ok, resolved)
	}

	// 8. turn_plan_updated preserves running status until completed.
	a.applyAgentSessionEvent(agentsvc.SessionEvent{
		Type:      "turn_plan_updated",
		SessionID: sess.ID,
		TurnID:    "t2",
		ItemID:    "t2-plan",
		Status:    "running",
		Text:      "- [-] Running step",
		Item: &agentsvc.TurnItem{
			ID:     "t2-plan",
			Kind:   "plan",
			Source: "checklist",
			Status: "running",
			Text:   "- [-] Running step",
		},
	})
	planItem := sv.itemByID["t2-plan"]
	if planItem == nil || planItem.Completed || planItem.Status != "running" || planItem.Source != "checklist" {
		t.Fatalf("expected running checklist plan item, got %+v", planItem)
	}
	a.applyAgentSessionEvent(agentsvc.SessionEvent{
		Type:      "turn_plan_updated",
		SessionID: sess.ID,
		TurnID:    "t2",
		ItemID:    "t2-plan",
		Status:    "completed",
		Text:      "- [x] Running step",
		Item: &agentsvc.TurnItem{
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

	// 9. Antigravity remembered model & effort are preserved when signed out / catalog empty.
	a.setComposerSelectionForProject(proj.ID, agentsvc.EngineAntigravity, "gemini-3-pro", "max")
	a.applyAntigravityStatus(localServerID, agentsvc.AntigravityStatus{
		Installed: true,
		Account:   agentsvc.AccountStatus{SignedIn: false},
		Models:    nil,
	})
	draftPV := &agentPaneView{}
	a.applyComposerSelectionFromProject(draftPV, proj.ID)
	if draftPV.engineOverride != agentsvc.EngineAntigravity || draftPV.modelOverride != "gemini-3-pro" || draftPV.effortOverride != "max" {
		t.Fatalf("expected remembered Antigravity model/effort to survive sign-out, got engine=%q model=%q effort=%q", draftPV.engineOverride, draftPV.modelOverride, draftPV.effortOverride)
	}
}
