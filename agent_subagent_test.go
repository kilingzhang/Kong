package main

import (
	"fmt"
	"kong/internal/agentproto"
	chat "kong/internal/ui/chat"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
)

func seedSubagentUIApp(t *testing.T, motion int, language string) (*agentTestHarness, *app, agentproto.Project, agentproto.Session, agentproto.Session, agentproto.Session, agentproto.Session, agentproto.Session) {
	t.Helper()
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = language
	a.motion = motion
	a.prefs.Interface.Motion = motion
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("Subagents UI", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	parent, _, err := h.svc.CreateSession(proj.ID, "Refactor Markdown Cards", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	subAlpha, _, _, err := h.svc.UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
		ParentSessionID: parent.ID,
		ParentThreadID:  "th-parent",
		ParentTurnID:    "turn-1",
		ThreadID:        "th-alpha",
		SubagentID:      "codex:th-alpha",
		AgentPath:       "/root/shared_markup_entry",
		Role:            "explorer",
		Origin:          agentproto.SubagentOriginProviderNative,
		Status:          agentproto.SubagentStatusCompleted,
		Model:           "gpt-5.4-mini",
		ReasoningEffort: "low",
		Result:          "Audited markdown entry points and updated card styling in codex_ui.go.",
		StartedAtMs:     now - 14000,
		CompletedAtMs:   now - 2000,
		Branch:          "feat/shared-markup",
	})
	if err != nil {
		t.Fatal(err)
	}
	subBeta, _, _, err := h.svc.UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
		ParentSessionID: parent.ID,
		ParentThreadID:  "th-parent",
		ParentTurnID:    "turn-2",
		ThreadID:        "th-beta",
		SubagentID:      "codex:th-beta",
		AgentPath:       "/root/layout_pass",
		Role:            "worker",
		Origin:          agentproto.SubagentOriginProviderNative,
		Status:          agentproto.SubagentStatusRunning,
		Model:           "gpt-5.4",
		ReasoningEffort: "medium",
		StartedAtMs:     now - 8000,
	})
	if err != nil {
		t.Fatal(err)
	}
	subGamma, _, _, err := h.svc.UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
		ParentSessionID: parent.ID,
		ParentThreadID:  "th-parent",
		ParentTurnID:    "turn-2",
		ThreadID:        "th-gamma",
		SubagentID:      "codex:th-gamma",
		AgentPath:       "/root/i18n_audit",
		Role:            "reviewer",
		Origin:          agentproto.SubagentOriginProviderNative,
		Status:          agentproto.SubagentStatusCompleted,
		Model:           "gpt-5.4-mini",
		ReasoningEffort: "low",
		Result:          "All localization keys match cleanly.",
		StartedAtMs:     now - 7000,
		CompletedAtMs:   now - 3000,
	})
	if err != nil {
		t.Fatal(err)
	}
	sideChat, snap, err := h.svc.CreateSideChat(agentproto.CreateSideChatOptions{
		ParentSessionID: parent.ID,
		Title:           "Side note",
	})
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	sv := a.chatCtrl().State.EnsureSessionView(parent.ID)
	sv.Hydration.Hydrated = true
	sv.Status = "idle"
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "turn-1", Kind: "user", Completed: true, Status: "completed", SentAtMs: now - 15000, Text: "Review shared markup entry and check layout."},
		{
			ID: "subagent:th-alpha", TurnID: "turn-1", Kind: "subagent", Completed: true, Status: agentproto.SubagentStatusCompleted,
			StartedAtMs: now - 14000, CompletedAtMs: now - 2000, DurationMs: 12000,
			Text: "Audited markdown entry points and updated card styling in codex_ui.go.",
			Subagents: []agentproto.SubagentStateMeta{{
				SubagentID: subAlpha.ProviderSubagent.SubagentID, SessionID: subAlpha.ID, ThreadID: "th-alpha",
				AgentPath: "/root/shared_markup_entry", Role: "explorer", Title: "Shared Markup Entry",
				Origin: agentproto.SubagentOriginProviderNative, Model: "gpt-5.4-mini", ReasoningEffort: "low",
				Status: agentproto.SubagentStatusCompleted,
				Result: "Audited markdown entry points and updated card styling in codex_ui.go.",
				Branch: "feat/shared-markup", StartedAtMs: now - 14000, CompletedAtMs: now - 2000,
			}},
		},
		{ID: "a1", TurnID: "turn-1", Kind: "assistant", Completed: true, Status: "completed", SentAtMs: now - 1500, Text: "Single subagent completed cleanly."},
		{ID: "u2", TurnID: "turn-2", Kind: "user", Completed: true, Status: "completed", SentAtMs: now - 9000, Text: "Run layout pass and i18n audit in parallel."},
		{
			ID: "subagent:th-beta", TurnID: "turn-2", Kind: "subagent", Completed: false, Status: agentproto.SubagentStatusRunning,
			StartedAtMs: now - 8000, Text: "Reading codex_ui.go",
			Subagents: []agentproto.SubagentStateMeta{{
				SubagentID: subBeta.ProviderSubagent.SubagentID, SessionID: subBeta.ID, ThreadID: "th-beta",
				AgentPath: "/root/layout_pass", Role: "worker", Title: "Layout Pass",
				Origin: agentproto.SubagentOriginProviderNative, Model: "gpt-5.4", ReasoningEffort: "medium",
				Status: agentproto.SubagentStatusRunning, Progress: "Reading codex_ui.go",
				StartedAtMs: now - 8000,
			}},
		},
		{
			ID: "subagent:th-gamma", TurnID: "turn-2", Kind: "subagent", Completed: true, Status: agentproto.SubagentStatusCompleted,
			StartedAtMs: now - 7000, CompletedAtMs: now - 3000, DurationMs: 4000,
			Text: "All localization keys match cleanly.",
			Subagents: []agentproto.SubagentStateMeta{{
				SubagentID: subGamma.ProviderSubagent.SubagentID, SessionID: subGamma.ID, ThreadID: "th-gamma",
				AgentPath: "/root/i18n_audit", Role: "reviewer", Title: "I18n Audit",
				Origin: agentproto.SubagentOriginProviderNative, Model: "gpt-5.4-mini", ReasoningEffort: "low",
				Status:      agentproto.SubagentStatusCompleted,
				Result:      "All localization keys match cleanly.",
				StartedAtMs: now - 7000, CompletedAtMs: now - 3000,
			}},
		},
	}
	for _, it := range sv.Items {
		sv.IndexRenderItem(it)
	}
	sv.ContentSeq++

	subAlphaView := a.chatCtrl().State.EnsureSessionView(subAlpha.ID)
	subAlphaView.Hydration.Hydrated = true
	subAlphaView.Status = "idle"
	subAlphaView.Items = []*chat.AgentRenderItem{
		{ID: "sa-u1", TurnID: "t-sa", Kind: "user", Completed: true, Status: "completed", Text: "Inspect shared markup entry points"},
		{ID: "sa-cmd1", TurnID: "t-sa", Kind: "command", Completed: true, Status: "completed", DurationMs: 450, Command: "grep -rn renderCodexChat .", Output: "codex_ui.go:2280"},
		{ID: "sa-a1", TurnID: "t-sa", Kind: "assistant", Completed: true, Status: "completed", Text: "Audited markdown entry points and updated card styling in codex_ui.go."},
	}
	for _, it := range subAlphaView.Items {
		subAlphaView.IndexRenderItem(it)
	}
	subAlphaView.ContentSeq++

	return h, a, proj, parent, subAlpha, subBeta, subGamma, sideChat
}

func TestAgentSubagentFilteringCompanionSplitAndApprovalBadge(t *testing.T) {
	h, a, _, parent, subAlpha, subBeta, subGamma, sideChat := seedSubagentUIApp(t, int(kit.MotionOff), "en")
	// Settle beta too so zero background timers remain once checked.
	_ = subBeta
	_ = subGamma

	// 1. Subagent child threads must NEVER appear in sidebar shelves, palette/search results.
	working, pinned, recents, settled, _ := a.agentSidebarShelfBuckets()
	for _, s := range append(append(append(working, pinned...), recents...), settled...) {
		if s.IsHiddenChild() {
			t.Fatalf("hidden child session leaked into sidebar bucket: %+v", s)
		}
	}
	matches := a.chatCtrl().AgentMatchingSessions("shared")
	for _, s := range matches {
		if s.IsHiddenChild() {
			t.Fatalf("hidden child session leaked into search/palette matches: %+v", s)
		}
	}

	// Verify nested grandchild resolves root parent cleanly without extra splits.
	grandChild, snap, _, err := h.svc.UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
		ParentSessionID: subAlpha.ID,
		ParentThreadID:  subAlpha.ActiveNativeThreadID(),
		ThreadID:        "th-nested",
		AgentPath:       "/root/shared_markup_entry/nested_check",
		Origin:          agentproto.SubagentOriginProviderNative,
		Status:          agentproto.SubagentStatusCompleted,
	})
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	if gotRoot := a.companion().RootCompanionParentID(grandChild.ID); gotRoot != parent.ID {
		t.Fatalf("expected root companion parent %q, got %q", parent.ID, gotRoot)
	}

	tt := testpreview.NewTester(t, a.inWindow(), 1440, 820)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
	a.chatCtrl().BindActivePaneToSession(parent.ID)
	tt.Frame()
	tt.Frame()

	// Must show formatted title "Shared Markup Entry" and stacked group "2 subagents" / "1 working · 1 done".
	if !tt.HasText("Shared Markup Entry") {
		t.Fatalf("expected formatted subagent title in parent timeline, texts=%v", tt.Texts())
	}
	if !tt.HasText("2 subagents") {
		t.Fatalf("expected stacked multi-subagent group summary, texts=%v", tt.Texts())
	}

	// Open side chat in Right Panel, then click Shared Markup Entry -> opens subagent in its companion split.
	wl := a.wsCtrl().EnsureLayout()
	parentBlockID := wl.ActiveWindow().FocusedBlockID
	sideSubBlockID := a.companion().OpenSideChatPane(sideChat.ID, parentBlockID)
	if sideSubBlockID == "" {
		t.Fatal("failed to open side chat in Right Panel")
	}
	tt.Frame()

	rowR, ok := tt.Find("Shared Markup Entry · Completed")
	if !ok {
		t.Fatalf("expected clickable subagent row access label, texts=%v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: rowR.X + rowR.W/2, Y: rowR.Y + rowR.H/2})
	tt.Frame()

	compBlkID := a.companion().FindCompanionSplitInWindow(wl.ActiveWindow().ID, parentBlockID, parent.ID)
	compBlk := wl.Blocks[compBlkID]
	if compBlk == nil || compBlk.SessionID != subAlpha.ID || len(compBlk.SideChatTabs) != 1 {
		t.Fatalf("expected subagent companion split active for subAlpha, got blk=%+v", compBlk)
	}
	companionBlockID := compBlk.ID
	// Verify subagent companion pane chrome: Spawned by + ProviderSubagentBar ("Runs on its own") + no regular composer.
	if !tt.HasText(a.tx().AgentSubagentSpawnedBy()) {
		t.Fatalf("expected Spawned by banner in companion pane, texts=%v", tt.Texts())
	}
	if !tt.HasText(a.tx().AgentSubagentRunsOnItsOwn()) {
		t.Fatalf("expected ProviderSubagentBar read-only copy, texts=%v", tt.Texts())
	}
	composerCount := 0
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleTextField && info.Name == a.tx().AgentComposerPlaceholder() {
			composerCount++
		}
	}
	if composerCount != 1 {
		t.Fatalf("expected only parent pane to expose an editable composer, got %d", composerCount)
	}

	// Opening nested grandchild reuses the SAME companion block (no extra nested split).
	blocksBeforeGrandchild := len(wl.Blocks)
	nestedBlock := a.companion().OpenSubagentPane(grandChild.ID, companionBlockID)
	if nestedBlock != companionBlockID || len(wl.Blocks) != blocksBeforeGrandchild {
		t.Fatalf("expected nested subagent to reuse companion block %q, got %q (blocks=%d want %d)", companionBlockID, nestedBlock, len(wl.Blocks), blocksBeforeGrandchild)
	}

	// Closing a subagent tab removes it from SideChatTabs without triggering sideChatDeleteConfirm.
	a.companion().CloseCompanionTab(compBlk.ID, grandChild.ID)
	if a.chatCtrl().State.MediaModals.SideChatDeleteConfirm.Open {
		t.Fatal("closing a subagent tab must never open side-chat delete confirmation")
	}
	if compBlk.SessionID != subAlpha.ID || len(compBlk.SideChatTabs) != 1 {
		t.Fatalf("unexpected companion state after closing grandchild tab: %+v", compBlk)
	}

	// Bubbled pending approval attribution badge renders on parent and opens target subagent on click.
	psv := a.chatCtrl().State.EnsureSessionView(parent.ID)
	psv.PendingRequests = []agentproto.PendingRequest{{
		ID:                "req-sub-1",
		Kind:              agentproto.PendingRequestCommandExecution,
		SessionID:         parent.ID,
		Command:           "go test ./...",
		SubagentSessionID: subBeta.ID,
		SubagentTitle:     "Layout Pass",
	}}
	psv.ContentSeq++
	tt.Frame()
	tt.Advance(200 * time.Millisecond)
	tt.Frame()

	badgeLabel := a.tx().AgentSubagentAttributionBadge("Layout Pass")
	if !tt.HasText(badgeLabel) {
		t.Fatalf("expected bubbled approval attribution badge %q, texts=%v", badgeLabel, tt.Texts())
	}
	if err := tt.Click(badgeLabel); err != nil {
		t.Fatalf("failed to click approval attribution badge: %v", err)
	}
	tt.Frame()
	if compBlk.SessionID != subBeta.ID {
		t.Fatalf("clicking approval attribution badge did not switch companion split to %q, got %q", subBeta.ID, compBlk.SessionID)
	}
}

func TestAgentSubagentCompanionScrollAndZeroIdleTimers(t *testing.T) {
	for _, motionName := range []string{"smooth", "off"} {
		t.Run(motionName, func(t *testing.T) {
			m := int(kit.MotionNatural)
			reduce := false
			if motionName == "off" {
				m = int(kit.MotionOff)
				reduce = true
			}
			h, a, _, parent, subAlpha, subBeta, _, _ := seedSubagentUIApp(t, m, "en")
			// Settle all subagents so we also verify zero idle timers when settled.
			_, snap, _, err := h.svc.UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
				ParentSessionID: parent.ID,
				ParentThreadID:  "th-parent",
				ThreadID:        subBeta.ActiveNativeThreadID(),
				Status:          agentproto.SubagentStatusCompleted,
				CompletedAtMs:   time.Now().UnixMilli(),
			})
			if err != nil {
				t.Fatal(err)
			}
			a.chatCtrl().ApplyAgentIndex(snap)
			psv := a.chatCtrl().State.EnsureSessionView(parent.ID)
			for _, it := range psv.Items {
				if it.ID == "subagent:th-beta" {
					it.Status = agentproto.SubagentStatusCompleted
					it.Completed = true
				}
			}
			psv.ContentSeq++

			// Seed long child subagent transcript to exercise TrackScroll 3 inputs.
			ssv := a.chatCtrl().State.EnsureSessionView(subAlpha.ID)
			baseMs := time.Now().Add(-time.Minute).UnixMilli()
			var longItems []*chat.AgentRenderItem
			for i := range 22 {
				tid := fmt.Sprintf("sa-turn-%02d", i)
				longItems = append(longItems,
					&chat.AgentRenderItem{ID: fmt.Sprintf("sau-%02d", i), TurnID: tid, Kind: "command", Completed: true, Status: "completed", DurationMs: 200, Command: fmt.Sprintf("grep -n step_%02d codex_ui.go", i), Output: strings.Repeat("match line\n", 10)},
					&chat.AgentRenderItem{ID: fmt.Sprintf("saa-%02d", i), TurnID: tid, Kind: "assistant", Completed: true, Status: "completed", SentAtMs: baseMs + int64(i)*1000, Text: fmt.Sprintf("Step %02d analysis complete across companion view.", i)},
				)
			}
			ssv.Items = longItems
			for _, it := range ssv.Items {
				ssv.IndexRenderItem(it)
			}
			ssv.ContentSeq++

			tt := testpreview.NewTester(t, a.inWindow(), 1380, 780)
			tt.SetPreferences(ui.Preferences{ReduceMotion: reduce, TextScale: 1})
			a.chatCtrl().BindActivePaneToSession(parent.ID)
			tt.Frame()
			parentBlockID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
			compID := a.companion().OpenSubagentPane(subAlpha.ID, parentBlockID)
			if compID == "" {
				t.Fatal("failed to open subagent companion pane")
			}
			tt.Frame()
			tt.Advance(400 * time.Millisecond)
			tt.Frame()

			// With all subagents settled and disclosures settled, there must be ZERO idle redraw timers.
			if tt.FrameRequested() {
				t.Fatalf("%s: expected 0 pending timers/frames when all subagents are settled", motionName)
			}

			pv := a.chatCtrl().State.EnsurePaneView(compID)
			if !pv.Follows() || pv.Scroll.MaxY() < 600 {
				t.Fatalf("%s: expected tall pinned subagent pane, pinned=%v maxY=%v", motionName, pv.Follows(), pv.Scroll.MaxY())
			}
			vp := messagesAt(pv)
			cx, cy := vp.X+vp.W*0.5, vp.Y+vp.H*0.45

			// 1. Mouse wheel up unpins cleanly, wheel down re-pins.
			tt.MoveTo(ui.Point{X: cx, Y: cy})
			tt.Wheel(ui.Point{X: cx, Y: cy}, 0, -140, false, 0)
			tt.Advance(220 * time.Millisecond)
			if pv.Follows() {
				t.Fatalf("%s: wheel up did not unpin subagent pane", motionName)
			}
			savedY := pv.Scroll.Y()
			ssv.ContentSeq++
			tt.Frame()
			if math.Abs(float64(pv.Scroll.Y()-savedY)) > 1 {
				t.Fatalf("%s: unpinned subagent pane snapped from %v to %v", motionName, savedY, pv.Scroll.Y())
			}
			tt.Wheel(ui.Point{X: cx, Y: cy}, 0, 500, false, 0)
			tt.Advance(250 * time.Millisecond)
			if !pv.Follows() {
				t.Fatalf("%s: wheel down did not re-pin subagent pane", motionName)
			}

			// 2. Phased trackpad swipe up unpins cleanly, swipe down re-pins.
			tt.SendScroll(ui.Point{X: cx, Y: cy}, ui.ScrollEvent{DX: 0, DY: 0, Precise: true, Phase: ui.ScrollBegan})
			for range 5 {
				tt.SendScroll(ui.Point{X: cx, Y: cy}, ui.ScrollEvent{DX: 0, DY: -12, Precise: true, Phase: ui.ScrollMoved})
			}
			tt.SendScroll(ui.Point{X: cx, Y: cy}, ui.ScrollEvent{DX: 0, DY: 0, Precise: true, Phase: ui.ScrollEnded})
			tt.SendScroll(ui.Point{X: cx, Y: cy}, ui.ScrollEvent{DX: 0, DY: 0, Precise: true, Phase: ui.ScrollNoPhase, Momentum: true})
			tt.Frame()
			if pv.Follows() {
				t.Fatalf("%s: trackpad swipe up did not unpin subagent pane", motionName)
			}
			tt.SendScroll(ui.Point{X: cx, Y: cy}, ui.ScrollEvent{DX: 0, DY: 260, Precise: true, Phase: ui.ScrollBegan})
			tt.SendScroll(ui.Point{X: cx, Y: cy}, ui.ScrollEvent{DX: 0, DY: 0, Precise: true, Phase: ui.ScrollEnded})
			tt.SendScroll(ui.Point{X: cx, Y: cy}, ui.ScrollEvent{DX: 0, DY: 0, Precise: true, Phase: ui.ScrollNoPhase, Momentum: true})
			tt.Frame()
			if !pv.Follows() {
				t.Fatalf("%s: trackpad swipe down did not re-pin subagent pane", motionName)
			}

			// 3. Scrollbar thumb drag up unpins.
			barX := vp.X + vp.W - 7
			thumbY := vp.Y + vp.H - 42
			tt.MoveTo(ui.Point{X: barX, Y: thumbY})
			tt.Frame()
			tt.Press(ui.Point{X: barX, Y: thumbY}, 0)
			tt.Frame()
			tt.MoveTo(ui.Point{X: barX, Y: thumbY - 110})
			tt.Frame()
			tt.Release(ui.Point{X: barX, Y: thumbY - 110})
			tt.Frame()
			if pv.Follows() || pv.Scroll.Y() >= pv.Scroll.MaxY()-40 {
				t.Fatalf("%s: scrollbar drag up did not unpin subagent pane: Y=%v MaxY=%v", motionName, pv.Scroll.Y(), pv.Scroll.MaxY())
			}
		})
	}
}

func TestRenderAgentSubagentSnapshots(t *testing.T) {
	dir := os.Getenv("KONG_RENDER_DIR")
	_, a, _, parent, subAlpha, _, _, sideChat := seedSubagentUIApp(t, int(kit.MotionOff), "en")
	tt := testpreview.NewTester(t, a.inWindow(), 1440, 820)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
	a.chatCtrl().BindActivePaneToSession(parent.ID)
	tt.Frame()
	tt.Frame()

	if dir != "" {
		writeRender(t, dir, "subagent-single-and-group-collapsed.png", tt)
	}

	// Hover single subagent row to capture lazy TooltipBase popover.
	if rowR, ok := tt.Find("Shared Markup Entry · Completed"); ok {
		tt.MoveTo(ui.Point{X: rowR.X + rowR.W/2, Y: rowR.Y + rowR.H/2})
		tt.Advance(700 * time.Millisecond)
		tt.Frame()
		if !tt.HasText("gpt-5.4-mini") {
			t.Fatalf("expected hover tooltip with model metadata, texts=%v", tt.Texts())
		}
		if dir != "" {
			writeRender(t, dir, "subagent-tooltip.png", tt)
		}
		tt.MoveTo(ui.Point{X: 4, Y: 4})
		tt.Frame()
	}

	// Expand multi-subagent group ("2 subagents").
	grpR, ok := tt.Find("2 subagents · 1 working · 1 done")
	if !ok {
		t.Fatalf("expected multi-subagent group header, texts=%v", tt.Texts())
	}
	tt.ClickAt(ui.Point{X: grpR.X + grpR.W/2, Y: grpR.Y + grpR.H/2})
	tt.Frame()
	if !tt.HasText("Layout Pass") || !tt.HasText("I18n Audit") {
		t.Fatalf("expected expanded subagent rows, texts=%v", tt.Texts())
	}
	if dir != "" {
		writeRender(t, dir, "subagent-group-expanded.png", tt)
	}

	// Open side chat + subagent in right 62:38 companion split.
	parentBlockID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	_ = a.companion().OpenSideChatPane(sideChat.ID, parentBlockID)
	_ = a.companion().OpenSubagentPane(subAlpha.ID, parentBlockID)
	tt.Frame()
	tt.Frame()
	if dir != "" {
		writeRender(t, dir, "subagent-companion-split.png", tt)
	}
}

func TestSubagentTooltipStaysCompactForLongPrompt(t *testing.T) {
	_, a, _, parent, _, _, _, _ := seedSubagentUIApp(t, int(kit.MotionOff), "en")
	tt := testpreview.NewTester(t, a.inWindow(), 1440, 820)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})

	promptLines := []string{
		"You are an independent read-only code reviewer. Review the cross-language refactor task E03:",
		"the old Go service at /Users/dev/projects/orders-api (baseline 1a2b3c4d) is being migrated to",
		"/Users/dev/projects/orders-api-rs.",
		"",
		"Strictly read-only: do not modify files, do not start or stop services, do not change config,",
		"and do not send network requests. Only read source and run local read-only commands.",
		"",
		"The old implementation is the only contract. Check each item:",
	}
	for i := 1; i <= 12; i++ {
		promptLines = append(promptLines, fmt.Sprintf("%d. handler/handler_orders.go:%d ListHandler: query parsing, validator, pagination, default options, auth coverage, buildResponse, logError and writeResponse.", i, 250+i*31))
	}
	longPrompt := strings.Join(promptLines, "\n")

	sv := a.chatCtrl().State.EnsureSessionView(parent.ID)
	var longItem *chat.AgentRenderItem
	for _, it := range sv.Items {
		if it != nil && it.ID == "subagent:th-alpha" {
			longItem = it
			break
		}
	}
	if longItem == nil || len(longItem.Subagents) == 0 {
		t.Fatal("expected the seeded completed subagent row")
	}
	longItem.Subagents[0].Message = longPrompt
	sv.IndexRenderItem(longItem)
	sv.ContentSeq++
	a.chatCtrl().BindActivePaneToSession(parent.ID)
	tt.Frame()
	tt.Frame()

	row, ok := tt.Find("Shared Markup Entry · Completed")
	if !ok {
		t.Fatalf("expected long-prompt subagent row, texts=%v", tt.Texts())
	}
	tt.MoveTo(ui.Point{X: row.X + row.W/2, Y: row.Y + row.H/2})
	tt.Advance(700 * time.Millisecond)
	tt.Frame()

	tip, ok := tt.AccessByRole(ui.RolePopup, "Shared Markup Entry")
	if !ok {
		t.Fatalf("expected subagent hover card, texts=%v", tt.Texts())
	}
	if tip.Bounds.H > 360 {
		t.Fatalf("card height %.1f exceeds the compact bound", tip.Bounds.H)
	}
	if tip.Bounds.W > 320.5 {
		t.Fatalf("card width %.1f exceeds the compact bound", tip.Bounds.W)
	}
	if tip.Bounds.Y < 0 || tip.Bounds.Y+tip.Bounds.H > 820 {
		t.Fatalf("card escapes the window: %+v", tip.Bounds)
	}
	if !tt.HasText("handler/handler_orders.go") {
		t.Fatalf("expected bounded prompt preview in the card, texts=%v", tt.Texts())
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		writeRender(t, dir, "subagent-tooltip-long.png", tt)
	}

	// "Show full text" expands the same card in place: the rest of the prompt
	// becomes readable and the parent session stays where it was.
	if !tt.HasText("Show full text") {
		t.Fatalf("expected the expand action, texts=%v", tt.Texts())
	}
	tt.Click("Show full text")
	tt.Frame()
	tt.Frame()
	expandedCard, ok := tt.AccessByRole(ui.RolePopup, "Shared Markup Entry")
	if !ok {
		t.Fatalf("expected the expanded card, texts=%v", tt.Texts())
	}
	if expandedCard.Bounds.H <= tip.Bounds.H+40 {
		t.Fatalf("expected the card to grow in place, compact=%.1f expanded=%.1f", tip.Bounds.H, expandedCard.Bounds.H)
	}
	if expandedCard.Bounds.Y < 0 || expandedCard.Bounds.Y+expandedCard.Bounds.H > 820 {
		t.Fatalf("expanded card escapes the window: %+v", expandedCard.Bounds)
	}
	if !tt.HasText("auth coverage") {
		t.Fatalf("expected the full prompt in the expanded card, texts=%v", tt.Texts())
	}
	wl := a.wsCtrl().EnsureLayout()
	if got := wl.Blocks[wl.ActiveWindow().FocusedBlockID].SessionID; got != parent.ID {
		t.Fatalf("expanding the card navigated away: focused session %q, want %q", got, parent.ID)
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		writeRender(t, dir, "subagent-card-expanded.png", tt)
	}

	// The long body stops at the card's height cap and scrolls inside it.
	if expandedCard.Bounds.H < 500 || expandedCard.Bounds.H > 620 {
		t.Fatalf("expected the expanded card to sit between its scroll cap and the window, got %.1f", expandedCard.Bounds.H)
	}
	tt.Scroll(ui.Point{X: expandedCard.Bounds.X + expandedCard.Bounds.W/2, Y: expandedCard.Bounds.Y + expandedCard.Bounds.H/2}, 0, 600)
	tt.Frame()
	tt.Frame()
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		writeRender(t, dir, "subagent-card-expanded-scrolled.png", tt)
	}

	tt.Click("Collapse")
	tt.Frame()
	tt.Frame()
	collapsed, ok := tt.AccessByRole(ui.RolePopup, "Shared Markup Entry")
	if !ok {
		t.Fatalf("expected the card to collapse in place, texts=%v", tt.Texts())
	}
	if collapsed.Bounds.H >= expandedCard.Bounds.H-40 {
		t.Fatalf("expected the card to shrink back, expanded=%.1f collapsed=%.1f", expandedCard.Bounds.H, collapsed.Bounds.H)
	}
	tt.MoveTo(ui.Point{X: 4, Y: 4})
	tt.Frame()
	tt.Advance(400 * time.Millisecond)
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RolePopup, "Shared Markup Entry"); ok {
		t.Fatalf("expected the card to close after the pointer left, texts=%v", tt.Texts())
	}

	tt.SetDark(true)
	tt.Frame()
	row, ok = tt.Find("Shared Markup Entry · Completed")
	if !ok {
		t.Fatalf("expected the subagent row in dark mode, texts=%v", tt.Texts())
	}
	tt.MoveTo(ui.Point{X: row.X + row.W/2, Y: row.Y + row.H/2})
	tt.Advance(700 * time.Millisecond)
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RolePopup, "Shared Markup Entry"); !ok {
		t.Fatalf("expected subagent hover card in dark mode, texts=%v", tt.Texts())
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		writeRender(t, dir, "subagent-tooltip-long-dark.png", tt)
	}
}

func TestSubagentCompanionPaneFollowsParentSessionSwitch(t *testing.T) {
	h, a, proj, parentA, subAlpha, subBeta, subGamma, sideChat := seedSubagentUIApp(t, int(kit.MotionOff), "en")
	tt := newTester(t, a)
	tt.Resize(1280, 800)

	parentB, _, err := h.svc.CreateSession(proj.ID, "Session Beta", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	peer, snap, err := h.svc.CreateSession(proj.ID, "Independent Peer", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	grandChild, snap, _, err := h.svc.UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
		ParentSessionID: subAlpha.ID,
		ParentThreadID:  subAlpha.ActiveNativeThreadID(),
		ThreadID:        "th-nested-follow",
		AgentPath:       "/root/shared_markup_entry/nested_follow",
		Origin:          agentproto.SubagentOriginProviderNative,
		Status:          agentproto.SubagentStatusCompleted,
	})
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	a.chatCtrl().BindActivePaneToSession(parentA.ID)
	tt.Frame()
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	parentBlock := wl.Blocks[win.FocusedBlockID]
	if parentBlock == nil || parentBlock.SessionID != parentA.ID {
		t.Fatalf("expected active block bound to %q, got %+v", parentA.ID, parentBlock)
	}

	peerBlockID := wl.SplitBlockSideWithPercent(parentBlock.ID, "left", blockKindAgentChat, 65)
	if peerBlockID == "" {
		t.Fatal("independent peer chat pane did not open")
	}
	wl.Blocks[peerBlockID].SessionID = peer.ID

	compBlockID := a.companion().OpenSubagentPane(subAlpha.ID, parentBlock.ID)
	if compBlockID == "" {
		t.Fatal("subagent companion split did not open")
	}
	if got := a.companion().OpenSubagentPane(grandChild.ID, compBlockID); got != compBlockID {
		t.Fatalf("expected nested subagent to share companion block %q, got %q", compBlockID, got)
	}
	tt.Frame()

	split := kit.FindSplitParent(win.Layers[0].Layout, parentBlock.ID)
	if split == nil || split.Direction != "horizontal" || split.First.BlockID != parentBlock.ID || split.Second.BlockID != compBlockID || split.Percent != 62 {
		t.Fatalf("expected 62:38 right companion split, got %+v", split)
	}
	compPane := a.chatCtrl().State.EnsurePaneView(compBlockID)
	compPane.Scroll.ScrollTo(0, 42)

	// Switch to Session Beta even while focus is inside the right companion pane.
	win.FocusedBlockID = compBlockID
	a.chatCtrl().BindActivePaneToSession(parentB.ID)
	tt.Frame()

	key := kit.SessionPaneOwnerKey(parentA.ID, "", "")
	parked := a.wsCtrl().SessionLayouts[key]
	if parentBlock.SessionID != parentB.ID || wl.Blocks[compBlockID] != nil || parked == nil || parked.Blocks[compBlockID] == nil {
		t.Fatalf("switching away from %q did not park subagent companion pane: live=%v parked=%+v", parentA.ID, kit.LeafBlockIDsInWindow(win), parked)
	}
	if win.FocusedBlockID != parentBlock.ID {
		t.Fatalf("expected focus back on %q after parking companion pane, got %q", parentBlock.ID, win.FocusedBlockID)
	}
	if wl.Blocks[peerBlockID].SessionID != peer.ID {
		t.Fatal("switching from companion split modified unrelated peer chat pane")
	}

	// Switching to a draft (New chat) must keep Session Beta clean and keep parentA's split parked.
	a.chatCtrl().SwitchChatBlockToDraft(parentBlock, proj.ID)
	tt.Frame()
	if parentBlock.SessionID != "" || wl.Blocks[compBlockID] != nil || a.wsCtrl().SessionLayouts[key] == nil {
		t.Fatalf("switching to draft lost or leaked parked companion split: session=%q compLive=%v parked=%v", parentBlock.SessionID, wl.Blocks[compBlockID] != nil, a.wsCtrl().SessionLayouts[key] != nil)
	}

	// Switching back to parentA restores the exact 62:38 right companion split and SideChatTabs.
	a.chatCtrl().BindActivePaneToSession(parentA.ID)
	tt.Frame()
	restored := wl.Blocks[compBlockID]
	if parentBlock.SessionID != parentA.ID || restored == nil || restored.SessionID != grandChild.ID || len(restored.SideChatTabs) != 2 {
		t.Fatalf("switching back did not restore companion split and SideChatTabs: parent=%q restored=%+v", parentBlock.SessionID, restored)
	}
	_ = sideChat
	restoredSplit := kit.FindSplitParent(win.Layers[0].Layout, parentBlock.ID)
	if restoredSplit == nil || restoredSplit.Percent != 62 || restoredSplit.Second.BlockID != compBlockID {
		t.Fatalf("subagent companion split ratio/position was not restored: %+v", restoredSplit)
	}

	// Switching away and removing companion sessions from index prunes parked companion layout.
	a.chatCtrl().BindActivePaneToSession(parentB.ID)
	tt.Frame()
	a.chatCtrl().ApplyAgentIndex(agentproto.IndexSnapshot{
		Projects: []agentproto.Project{proj},
		Sessions: []agentproto.Session{parentA, parentB, peer, subBeta, subGamma},
	})
	a.chatCtrl().PruneStaleBlockSessions()
	if a.wsCtrl().SessionLayouts[key] != nil {
		t.Fatalf("removing parked subagent and side chat left sessionLayouts entry intact: %+v", a.wsCtrl().SessionLayouts[key])
	}
	a.chatCtrl().BindActivePaneToSession(parentA.ID)
	tt.Frame()
	if wl.Blocks[compBlockID] != nil {
		t.Fatal("switching back restored deleted companion pane")
	}
}

func TestCompanionPaneHeaderAlignmentAndTruncation(t *testing.T) {
	dir := os.Getenv("KONG_RENDER_DIR")
	configs := []struct {
		name     string
		material int
		snapName string
	}{
		{name: "light-glass", material: 0, snapName: "companion-header-glass.png"},
		{name: "light-classic", material: 1, snapName: "companion-header-classic.png"},
	}

	for _, cfg := range configs {
		t.Run(cfg.name, func(t *testing.T) {
			t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
			h := newAgentTestHarness(t, nil)
			a := newApp()
			a.prefs.Interface.Language = "en"
			a.prefs.Interface.Scheme = 1
			a.prefs.Interface.Material = cfg.material
			a.material = cfg.material
			a.motion = int(kit.MotionOff)
			a.prefs.Interface.Motion = int(kit.MotionOff)
			a.setTestAgentService(h.svc)

			proj, _, err := h.svc.AddProject("qishui-go", h.repoDir)
			if err != nil {
				t.Fatal(err)
			}
			parent, _, err := h.svc.CreateSession(proj.ID, "测试 Codex 会话环境", "gpt-5.4", "medium")
			if err != nil {
				t.Fatal(err)
			}
			now := time.Now().UnixMilli()
			subProbe, _, _, err := h.svc.UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
				ParentSessionID: parent.ID,
				ParentThreadID:  "th-parent",
				ParentTurnID:    "turn-1",
				ThreadID:        "th-probe",
				SubagentID:      "codex:th-probe",
				Title:           "Probe qishui-go",
				Origin:          agentproto.SubagentOriginProviderNative,
				Status:          agentproto.SubagentStatusCompleted,
				Model:           "mistral/deepseek-v4-1-flash-1017",
				Result:          "go vet ./... exited with 0",
				StartedAtMs:     now - 3000,
				CompletedAtMs:   now - 1000,
			})
			if err != nil {
				t.Fatal(err)
			}
			sideChat, snap, err := h.svc.CreateSideChat(agentproto.CreateSideChatOptions{
				ParentSessionID: parent.ID,
				Title:           "Side note check",
			})
			if err != nil {
				t.Fatal(err)
			}
			a.chatCtrl().ApplyAgentIndex(snap)

			psv := a.chatCtrl().State.EnsureSessionView(parent.ID)
			psv.Hydration.Hydrated = true
			psv.Items = []*chat.AgentRenderItem{
				{ID: "u1", TurnID: "turn-1", Kind: "user", Completed: true, Status: "completed", Text: "随便派个子代理我看看"},
				{
					ID: "subagent:th-probe", TurnID: "turn-1", Kind: "subagent", Completed: true, Status: agentproto.SubagentStatusCompleted,
					DurationMs: 1000, Text: "go vet ./... exited with 0",
					Subagents: []agentproto.SubagentStateMeta{{
						SubagentID: subProbe.ProviderSubagent.SubagentID, SessionID: subProbe.ID, ThreadID: "th-probe",
						Title: "Probe qishui-go", Origin: agentproto.SubagentOriginProviderNative,
						Model: "mistral/deepseek-v4-1-flash-1017", Status: agentproto.SubagentStatusCompleted,
					}},
				},
			}
			for _, it := range psv.Items {
				psv.IndexRenderItem(it)
			}
			psv.ContentSeq++

			ssv := a.chatCtrl().State.EnsureSessionView(subProbe.ID)
			ssv.Hydration.Hydrated = true
			ssv.Items = []*chat.AgentRenderItem{
				{ID: "sa-a1", TurnID: "t-sa", Kind: "assistant", Completed: true, Status: "completed", Text: "go vet ./... exited with 0"},
			}
			for _, it := range ssv.Items {
				ssv.IndexRenderItem(it)
			}
			ssv.ContentSeq++

			tt := testpreview.NewTester(t, a.inWindow(), 1360, 840)
			tt.SetScale(2)
			tt.SetVibrancy(cfg.material == 0)
			tt.SetPreferences(ui.Preferences{NoHover: true, ReduceMotion: true, TextScale: 1})
			tt.SetTitleBar(ui.TitleBar{Height: 38, Left: 74, Bottom: 38})
			a.chatCtrl().BindActivePaneToSession(parent.ID)
			tt.Frame()

			wl := a.wsCtrl().EnsureLayout()
			parentBlockID := wl.ActiveWindow().FocusedBlockID
			compID := a.companion().OpenSubagentPane(subProbe.ID, parentBlockID)
			if compID == "" {
				t.Fatal("failed to open subagent companion pane")
			}
			tt.Frame()
			tt.Frame()

			if tt.FrameRequested() {
				t.Fatalf("%s: expected 0 pending frames when settled with ReduceMotion", cfg.name)
			}
			if dir != "" {
				writeRender(t, dir, cfg.snapName, tt)
			}

			leftClose, ok := tt.AccessByRole(ui.RoleButton, a.tx().LayoutClosePane())
			if !ok {
				t.Fatalf("%s: missing left pane close button", cfg.name)
			}
			rightClose, ok := tt.AccessByRole(ui.RoleButton, a.tx().MenuClosePane())
			if !ok {
				t.Fatalf("%s: missing right companion close button", cfg.name)
			}
			leftCloseCenterY := leftClose.Bounds.Y + leftClose.Bounds.H/2
			rightCloseCenterY := rightClose.Bounds.Y + rightClose.Bounds.H/2
			if math.Abs(float64(leftCloseCenterY-rightCloseCenterY)) > 0.5 {
				t.Fatalf("%s: close buttons misaligned vertically: leftY=%.2f rightY=%.2f", cfg.name, leftCloseCenterY, rightCloseCenterY)
			}

			badgeR, ok := tt.Find(a.tx().AgentSubagentLabel())
			if !ok {
				t.Fatalf("%s: missing Subagent badge", cfg.name)
			}
			if badgeR.Y >= 16 {
				t.Fatalf("%s: Subagent badge pushed down (likely 10pt spacer returned): Y=%.2f", cfg.name, badgeR.Y)
			}
			badgeCenterY := badgeR.Y + badgeR.H/2
			if math.Abs(float64(badgeCenterY-leftCloseCenterY)) > 1.5 {
				t.Fatalf("%s: Subagent badge not centered on top header line: badgeY=%.2f hdrCenterY=%.2f", cfg.name, badgeCenterY, leftCloseCenterY)
			}

			if !tt.HasText("Probe qishui-go") {
				t.Fatalf("%s: expected full subagent title \"Probe qishui-go\" preserved next to long model slug, texts=%v", cfg.name, tt.Texts())
			}

			// In Glass single-tab mode, verify the strip above the Subagent badge has no horizontal top border line.
			if cfg.material == 0 {
				img := tt.Image()
				compBlk := wl.Blocks[compID]
				midX := int((compBlk.LastBounds.X + compBlk.LastBounds.W*0.5) * 2)
				maxY := int(badgeR.Y*2) - 2
				if maxY > 3 {
					base := img.RGBAAt(midX, 2)
					for py := 3; py <= maxY; py++ {
						px := img.RGBAAt(midX, py)
						dr := int(px.R) - int(base.R)
						dg := int(px.G) - int(base.G)
						db := int(px.B) - int(base.B)
						if dr < 0 {
							dr = -dr
						}
						if dg < 0 {
							dg = -dg
						}
						if db < 0 {
							db = -db
						}
						if max(dr, max(dg, db)) > 3 {
							t.Fatalf("%s: unexpected border/stroke above Subagent header at (%d,%d): px=%v base=%v", cfg.name, midX, py, px, base)
						}
					}
				}
			}

			// Open single SideChat in Right Panel and verify side chat header renders inside the tab.
			if err := tt.Click(a.tx().MenuClosePane()); err != nil {
				t.Fatalf("%s: close subagent split: %v", cfg.name, err)
			}
			tt.Frame()
			sideCompID := a.companion().OpenSideChatPane(sideChat.ID, parentBlockID)
			if sideCompID == "" {
				t.Fatalf("%s: failed to open side chat in Right Panel", cfg.name)
			}
			tt.Frame()
			tt.Frame()

			// A side chat in the Right Panel names the session it came from
			// instead of showing the standalone Side chat badge.
			if _, ok := tt.Find(a.tx().AgentSideChatFromParent(parent.Title)); !ok {
				t.Fatalf("%s: missing Side chat parent context in Right Panel header; texts=%v", cfg.name, tt.Texts())
			}
			for _, label := range []string{a.tx().AgentSideChatBringBack(), a.tx().AgentSideChatDelete(), a.tx().AgentSideChatPromote()} {
				if !tt.HasText(label) {
					t.Fatalf("%s: missing Side chat action %q in Right Panel header", cfg.name, label)
				}
			}
			a.wsCtrl().ToggleWorkspaceRightPanel(parentBlockID)
			tt.Frame()

			// Re-open subagent, collapse sidebar, zoom companion pane -> clears traffic lights & offers Restore.
			compID = a.companion().OpenSubagentPane(subProbe.ID, parentBlockID)
			a.collapsed = true
			wl.ToggleZoom(compID)
			tt.Frame()
			tt.Frame()

			zoomBadgeR, ok := tt.Find(a.tx().AgentSubagentLabel())
			if !ok {
				t.Fatalf("%s: missing Subagent badge while zoomed", cfg.name)
			}
			if zoomBadgeR.X < 74+8 {
				t.Fatalf("%s: zoomed Subagent badge X=%.2f overlaps macOS traffic lights (< 82)", cfg.name, zoomBadgeR.X)
			}
			restoreBtn, ok := tt.AccessByRole(ui.RoleButton, a.tx().LayoutUnzoom())
			if !ok {
				t.Fatalf("%s: missing Restore (unzoom) button on zoomed companion pane", cfg.name)
			}
			tt.ClickAt(ui.Point{X: restoreBtn.Bounds.X + restoreBtn.Bounds.W/2, Y: restoreBtn.Bounds.Y + restoreBtn.Bounds.H/2})
			tt.Frame()
			if wl.ActiveWindow().ZoomedBlockID != "" || len(wl.Blocks) != 2 {
				t.Fatalf("%s: Restore did not unzoom back to 2-pane split: zoomed=%q blocks=%d", cfg.name, wl.ActiveWindow().ZoomedBlockID, len(wl.Blocks))
			}

			// Floating single companion pane omits duplicate inner MenuClosePane button.
			floatID := a.wsCtrl().FloatBlockToNewLayer(wl, wl.Blocks[compID])
			if floatID == "" {
				t.Fatalf("%s: failed to float companion pane", cfg.name)
			}
			wl.Blocks[floatID].SessionID = subProbe.ID
			wl.Blocks[floatID].Companion = true
			wl.CloseBlock(compID)
			tt.Frame()
			tt.Frame()
			if openParentBtn, ok := tt.AccessByRole(ui.RoleButton, a.tx().AgentSubagentOpenParent()); !ok {
				t.Fatalf("%s: floating single companion pane lost Open parent action", cfg.name)
			} else if badgeFloatR, ok := tt.Find(a.tx().AgentSubagentLabel()); !ok {
				t.Fatalf("%s: floating single companion pane lost Subagent badge", cfg.name)
			} else if math.Abs(float64((openParentBtn.Bounds.Y+openParentBtn.Bounds.H/2)-(badgeFloatR.Y+badgeFloatR.H/2))) > 2.0 {
				t.Fatalf("%s: floating companion header Open parent not aligned with Subagent badge: btn=%+v badge=%+v", cfg.name, openParentBtn.Bounds, badgeFloatR)
			}
			if _, ok := tt.AccessByRole(ui.RoleButton, a.tx().MenuClosePane()); ok {
				t.Fatalf("%s: floating single companion pane rendered duplicate inner close button", cfg.name)
			}
		})
	}
}

func TestSubagentV2InputRenderedInCompanionPaneAndTooltip(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	tmp := t.TempDir()
	childRollout := filepath.Join(tmp, "rollout-child-v2.jsonl")
	childRolloutContent := strings.Join([]string{
		`{"timestamp":"2026-11-18T18:49:41.000Z","type":"turn_context","payload":{"turn_id":"turn-child-1"}}`,
		`{"timestamp":"2026-11-18T18:49:41.725Z","type":"response_item","payload":{"type":"agent_message","id":"amsg-child-1","author":"/root","recipient":"/root/probe_check","content":[{"type":"input_text","text":"Message Type: NEW_TASK\nTask name: /root/probe_check\nSender: /root\nPayload:\nInspect qishui-go and report exit code."}],"internal_chat_message_metadata_passthrough":{"turn_id":"turn-child-1","create_time":1795027781.725}}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(childRollout, []byte(childRolloutContent), 0o600); err != nil {
		t.Fatal(err)
	}

	h := newAgentTestHarness(t, func(_ *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
		switch req.Method {
		case "thread/read", "thread/resume":
			// Mimic Codex multi-agent V2: child turns omit UserMessageThreadItem and
			// carry only assistant/command items alongside Thread.Path rollout.
			body := fmt.Sprintf(`{"thread":{"id":"th-probe-ui","projectId":null,"sessionId":"sess-wire-probe","cliVersion":"0.156.0","createdAt":1795027780,"updatedAt":1795027787,"cwd":%q,"path":%q,"model":"mistral/deepseek-v4-1-flash-1017","modelProvider":"openai","preview":"","source":"exec","ephemeral":false,"status":{"type":"idle"},"turns":[{"id":"turn-child-1","status":"completed","startedAt":1795027781,"items":[{"type":"commandExecution","id":"cmd-1","command":"go vet ./...","commandActions":[],"cwd":%q,"status":"completed","aggregatedOutput":"EXIT=0\n"},{"type":"agentMessage","id":"msg-1","text":"Audited routes cleanly.","phase":"final_answer"}]}]}}`, tmp, childRollout, tmp)
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: []byte(body)}, nil
		}
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: []byte(`{}`)}, nil
	})

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("V2InputProj", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	parent, _, err := h.svc.CreateSession(proj.ID, "Parent Session", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	subProbe, _, _, err := h.svc.UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
		ParentSessionID: parent.ID,
		ParentThreadID:  "th-parent-ui",
		ParentTurnID:    "turn-p-1",
		ThreadID:        "th-probe-ui",
		SubagentID:      "codex:th-probe-ui",
		AgentPath:       "/root/probe_check",
		Origin:          agentproto.SubagentOriginProviderNative,
		Status:          agentproto.SubagentStatusCompleted,
		Model:           "mistral/deepseek-v4-1-flash-1017",
		Result:          "Audited routes cleanly.",
		StartedAtMs:     now - 5000,
		CompletedAtMs:   now - 1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	subActive, snap, _, err := h.svc.UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
		ParentSessionID: parent.ID,
		ParentThreadID:  "th-parent-ui",
		ParentTurnID:    "turn-p-1",
		ThreadID:        "th-active-ui",
		SubagentID:      "codex:th-active-ui",
		AgentPath:       "/root/active_worker",
		Origin:          agentproto.SubagentOriginProviderNative,
		Status:          agentproto.SubagentStatusRunning,
		Model:           "gpt-5.4-mini",
		Prompt:          "Check API health endpoints carefully.",
		StartedAtMs:     now - 2000,
	})
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := testpreview.NewTester(t, a.inWindow(), 1360, 840)
	a.chatCtrl().BindActivePaneToSession(parent.ID)
	tt.Frame()

	// Verify active subagent row shows its prompt preview before progress/result arrives.
	psv := a.chatCtrl().State.EnsureSessionView(parent.ID)
	psv.Hydration.Hydrated = true
	psv.Items = []*chat.AgentRenderItem{{
		ID: "subagent:th-active-ui", TurnID: "turn-p-1", Kind: "subagent", Status: agentproto.SubagentStatusRunning,
		Subagents: []agentproto.SubagentStateMeta{{
			SubagentID: "codex:th-active-ui", SessionID: subActive.ID, ThreadID: "th-active-ui",
			AgentPath: "/root/active_worker", Title: "Active Worker", Status: agentproto.SubagentStatusRunning,
			Message: "Check API health endpoints carefully.",
		}},
	}}
	psv.IndexRenderItem(psv.Items[0])
	psv.ContentSeq++
	tt.Frame()
	if !hasTextFragment(tt, "Active Worker") || !hasTextFragment(tt, "Running") {
		t.Fatalf("expected active subagent card to display title and running status, texts=%v", tt.Texts())
	}

	// Open completed V2 subagent companion pane and hydrate from Service (rollout -> user turn item).
	wl := a.wsCtrl().EnsureLayout()
	parentBlkID := wl.ActiveWindow().FocusedBlockID
	compID := a.companion().OpenSubagentPane(subProbe.ID, parentBlkID)
	if compID == "" {
		t.Fatal("failed to open V2 subagent companion pane")
	}
	hyd, err := h.svc.HydrateSession(t.Context(), subProbe.ID)
	if err != nil {
		t.Fatalf("HydrateSession V2 subagent: %v", err)
	}
	a.chatCtrl().ApplyAgentHydrateResult(hyd)
	tt.Frame()
	tt.Frame()

	promptLoc, okPrompt := tt.Find("Inspect qishui-go and report exit code.")
	if !okPrompt {
		t.Fatalf("expected subagent input prompt rendered in companion pane, texts=%v", tt.Texts())
	}
	replyLoc, okReply := tt.Find("Audited routes cleanly.")
	if !okReply {
		t.Fatalf("expected subagent output rendered in companion pane, texts=%v", tt.Texts())
	}
	if promptLoc.Y >= replyLoc.Y {
		t.Fatalf("expected subagent input prompt (Y=%.1f) above reply output (Y=%.1f)", promptLoc.Y, replyLoc.Y)
	}
	if hasTextFragment(tt, "Message Type: NEW_TASK") {
		t.Fatalf("envelope metadata leaked into rendered subagent prompt, texts=%v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, a.tx().AgentCopyUserMessage()); !ok {
		t.Fatal("expected Copy message button on subagent input bubble")
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, a.tx().AgentTurnRollbackAction()); ok {
		t.Fatal("subagent input bubble should not expose interactive Rollback action")
	}

	// Verify out-of-order live followup turn item insertion puts user input above commentary/assistant.
	ssv := a.chatCtrl().State.EnsureSessionView(subProbe.ID)
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type: "item_completed", SessionID: subProbe.ID, ThreadID: subProbe.ActiveNativeThreadID(), TurnID: "turn-child-2",
		ItemID: "msg-live-2", Status: "completed",
		Item: &agentproto.TurnItem{ID: "msg-live-2", Kind: "assistant", Text: "Followup done."},
	})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{
		Type: "item_completed", SessionID: subProbe.ID, ThreadID: subProbe.ActiveNativeThreadID(), TurnID: "turn-child-2",
		ItemID: "amsg-live-2", Status: "completed", Text: "Check tests too.",
		Item: &agentproto.TurnItem{ID: "amsg-live-2", Kind: "user", Text: "Check tests too.", StartedAtMs: now},
	})
	tt.Frame()
	var turn2Kinds []string
	for _, it := range ssv.Items {
		if it.TurnID == "turn-child-2" {
			turn2Kinds = append(turn2Kinds, it.Kind)
		}
	}
	if len(turn2Kinds) != 2 || turn2Kinds[0] != "user" || turn2Kinds[1] != "assistant" {
		t.Fatalf("expected out-of-order user item inserted before assistant, got kinds=%v", turn2Kinds)
	}
}

func TestAgentTimelineTraceAndSubagentCardSpacing(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("TraceSpacingProj", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Trace Spacing", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UnixMilli()
	snap.Sessions = append(snap.Sessions,
		agentproto.Session{
			ID:        "sess-sub-s1",
			ProjectID: proj.ID,
			Title:     "Keepalive25",
			Status:    "error",
			Lineage:   agentproto.SessionLineage{ParentSessionID: sess.ID, Kind: "subagent"},
			ProviderSubagent: &agentproto.ProviderSubagentMeta{
				SubagentID: "codex:th-s1",
				AgentPath:  "/root/keepalive25",
				Status:     agentproto.SubagentStatusFailed,
			},
		},
		agentproto.Session{
			ID:        "sess-sub-s2",
			ProjectID: proj.ID,
			Title:     "Keepalive25b",
			Status:    "interrupted",
			Lineage:   agentproto.SessionLineage{ParentSessionID: sess.ID, Kind: "subagent"},
			ProviderSubagent: &agentproto.ProviderSubagentMeta{
				SubagentID: "codex:th-s2",
				AgentPath:  "/root/keepalive25b",
				Status:     agentproto.SubagentStatusInterrupted,
			},
		},
		agentproto.Session{
			ID:        "sess-sub-s3",
			ProjectID: proj.ID,
			Title:     "Explore",
			Status:    "running",
			Lineage:   agentproto.SessionLineage{ParentSessionID: sess.ID, Kind: "subagent"},
			ProviderSubagent: &agentproto.ProviderSubagentMeta{
				SubagentID: "claude:th-s3",
				AgentPath:  "/root/explore",
				Role:       "Explore",
				Prompt:     "Inspect trace disclosure gutter alignment",
				Status:     agentproto.SubagentStatusRunning,
			},
		},
	)
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := testpreview.NewTester(t, a.inWindow(), 1360, 840)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Status = "running"
	sv.ActiveTurnID = "turn-1"
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u-1", TurnID: "turn-1", Kind: "user", Text: "Run workers", StartedAtMs: now - 12000},
		{ID: "cmd-1", TurnID: "turn-1", Kind: "command", Command: "echo step1", Status: "completed", Completed: true, StartedAtMs: now - 11000, CompletedAtMs: now - 10000},
		{
			ID: "subagent:s1", TurnID: "turn-1", Kind: "subagent", Status: agentproto.SubagentStatusFailed, Completed: true, StartedAtMs: now - 9000, CompletedAtMs: now - 8000,
			Subagents: []agentproto.SubagentStateMeta{{
				SessionID: "sess-sub-s1", SubagentID: "codex:th-s1", ThreadID: "th-s1", AgentPath: "/root/keepalive25",
				Title: "Keepalive25", Status: agentproto.SubagentStatusFailed,
				Message: "The model is not supported.", StartedAtMs: now - 9000, CompletedAtMs: now - 8000,
			}},
		},
		{ID: "cmd-2", TurnID: "turn-1", Kind: "command", Command: "probe_live --check", Status: "running", Completed: false, StartedAtMs: now - 7000},
		{
			ID: "subagent:s2", TurnID: "turn-1", Kind: "subagent", Status: agentproto.SubagentStatusInterrupted, Completed: true, StartedAtMs: now - 6000, CompletedAtMs: now - 5000,
			Subagents: []agentproto.SubagentStateMeta{{
				SessionID: "sess-sub-s2", SubagentID: "codex:th-s2", ThreadID: "th-s2", AgentPath: "/root/keepalive25b",
				Title: "Keepalive25b", Status: agentproto.SubagentStatusInterrupted,
				Message: "Stopped cleanly.", StartedAtMs: now - 6000, CompletedAtMs: now - 5000,
			}},
		},
		{
			ID: "subagent:s3", TurnID: "turn-1", Kind: "subagent", Status: agentproto.SubagentStatusRunning, Completed: false, StartedAtMs: now - 4000,
			Subagents: []agentproto.SubagentStateMeta{{
				SessionID: "sess-sub-s3", SubagentID: "claude:th-s3", ThreadID: "th-s3", AgentPath: "/root/explore",
				Role: "Explore", Title: "Explore", Status: agentproto.SubagentStatusRunning,
				Message: "Inspect trace disclosure gutter alignment", StartedAtMs: now - 4000,
			}},
		},
	}
	for _, it := range sv.Items {
		sv.IndexRenderItem(it)
	}
	sv.ContentSeq++
	tt.Frame()
	tt.Frame()

	// Default focused A3 mode hides settled subagents inside unified history and surfaces active subagent with prompt-derived title below the focus row.
	if tt.HasText("Keepalive25") || tt.HasText("Keepalive25b") {
		t.Fatalf("expected settled subagents folded inside focused running history, texts=%v", tt.Texts())
	}
	ephBtn, okEph := tt.AccessByRole(ui.RoleButton, "Running probe_live --check · 5 steps")
	if !okEph {
		t.Fatalf("expected single focused main row with step count, access=%+v", tt.AccessAll())
	}
	activeSubBtn, okActiveSub := findAccessContaining(tt, "Inspect trace disclosure gutter alignment")
	if !okActiveSub || !tt.HasText("Explore") {
		t.Fatalf("expected active subagent to show concrete prompt title + role badge, ok=%v texts=%v access=%+v", okActiveSub, tt.Texts(), tt.AccessAll())
	}
	if activeSubBtn.Bounds.H < 26 {
		t.Fatalf("expected standalone subagent row min height >= 26pt, got %.1f", activeSubBtn.Bounds.H)
	}
	if gap := activeSubBtn.Bounds.Y - (ephBtn.Bounds.Y + ephBtn.Bounds.H); gap < 4 {
		t.Fatalf("expected vertical gap between focus row and active subagent, got %.1f", gap)
	}

	// Detailed expanded mode renders every chronological step and subagent card with >= 5pt gaps.
	a.prefs.Developer.ExpandDetailedSteps = true
	sv.ContentSeq++
	tt.Frame()
	cmd1Btn, okB1 := tt.Find("Ran echo step1")
	cmd2Btn, okB2 := tt.Find("Running probe_live --check")
	s1Chron, okS1 := tt.Find("Keepalive25 · Failed")
	if !okB1 || !okB2 || !okS1 {
		t.Fatalf("expected chronological steps and subagent card, okB1=%v okB2=%v okS1=%v texts=%v", okB1, okB2, okS1, tt.Texts())
	}
	if gap := s1Chron.Y - (cmd1Btn.Y + cmd1Btn.H); gap < 5 {
		t.Fatalf("expected >= 5pt gap between cmd1 and Keepalive25, got %.1f", gap)
	}
	if gap := cmd2Btn.Y - (s1Chron.Y + s1Chron.H); gap < 5 {
		t.Fatalf("expected >= 5pt gap between Keepalive25 and cmd2, got %.1f", gap)
	}

	// Settle turn in default focused mode with a final answer -> Keepalive25/25b and s3 fold cleanly into "Worked for ..., 3 subagents".
	a.prefs.Developer.ExpandDetailedSteps = false
	sv.Status = "idle"
	sv.ActiveTurnID = ""
	sv.Items[3].Status = "completed"
	sv.Items[3].Completed = true
	sv.Items[3].CompletedAtMs = now - 3500
	sv.Items[5].Status = agentproto.SubagentStatusCompleted
	sv.Items[5].Completed = true
	sv.Items[5].CompletedAtMs = now - 3000
	sv.Items[5].DurationMs = 1000
	sv.Items[5].Subagents[0].Status = agentproto.SubagentStatusCompleted
	sv.Items[5].Subagents[0].CompletedAtMs = now - 3000
	_, snap2, _, _ := h.svc.UpsertSubagentSession(agentproto.UpsertSubagentSessionOptions{
		ParentSessionID: sess.ID, ThreadID: "th-s3", Title: "Explore", Status: agentproto.SubagentStatusCompleted,
		Role: "Explore", Prompt: "Inspect trace disclosure gutter alignment",
		StartedAtMs: now - 4000, CompletedAtMs: now - 3000,
	})
	a.chatCtrl().ApplyAgentIndex(snap2)
	sv.Items = append(sv.Items, &chat.AgentRenderItem{
		ID: "a-1", TurnID: "turn-1", Kind: "assistant", Phase: "final_answer",
		Text: "Done auditing workers.", Completed: true, DurationMs: 9000, StartedAtMs: now - 2500, CompletedAtMs: now - 2000,
	})
	for _, it := range sv.Items {
		sv.IndexRenderItem(it)
	}
	sv.ContentSeq++
	tt.Frame()
	tt.Frame()

	if tt.HasText("Keepalive25") || tt.HasText("Inspect trace disclosure gutter alignment") {
		t.Fatalf("settled turn in focused mode must fold completed subagents inside Worked for, texts=%v", tt.Texts())
	}
	workedBtn, okWorked := findAccessContaining(tt, "3 subagents")
	if !okWorked {
		t.Fatalf("expected settled Worked for label with 3 subagents, access=%+v texts=%v", tt.AccessAll(), tt.Texts())
	}

	tt.ClickAt(ui.Point{X: workedBtn.Bounds.X + workedBtn.Bounds.W/2, Y: workedBtn.Bounds.Y + workedBtn.Bounds.H/2})
	tt.Advance(250 * time.Millisecond)
	tt.Frame()

	cmd1Loc, okC1 := tt.Find("Ran echo step1")
	s1Exp, okS1Exp := tt.AccessNamed("Keepalive25")
	cmd2Loc, okC2 := tt.Find("Ran probe_live --check")
	if !okC1 || !okS1Exp || !okC2 {
		t.Fatalf("expected expanded worked-for steps and subagents visible, ok1=%v s1=%v ok2=%v texts=%v", okC1, okS1Exp, okC2, tt.Texts())
	}
	if !(cmd1Loc.Y < s1Exp.Bounds.Y && s1Exp.Bounds.Y < cmd2Loc.Y) {
		t.Fatalf("expected chronological subagent interleaved inside expanded Worked for, cmd1=%.1f s1=%.1f cmd2=%.1f", cmd1Loc.Y, s1Exp.Bounds.Y, cmd2Loc.Y)
	}
	if headerGap := cmd1Loc.Y - (workedBtn.Bounds.Y + workedBtn.Bounds.H); headerGap < 0 || headerGap > 12 {
		t.Fatalf("expected tight coupling between worked-for header and expanded body (0..12pt), got %.1f", headerGap)
	}
}
