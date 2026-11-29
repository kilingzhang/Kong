package main

import (
	chat "kong/internal/ui/chat"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"strings"
)

import (
	"fmt"
	"testing"

	"kong/internal/agentsvc"
)

func TestWireInspectorSplitPaneAndSnapshots(t *testing.T) {
	t.Setenv("KONG_SERVER_SOCK", "")
	t.Setenv("KONG_SERVER", "")
	t.Setenv("KONG_STATE_DIR", "")

	h, a, tt, _, sess, blkID := newM2AppHarness(t, func(h *agentTestHarness, tr *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		return agentsvc.MockJSONRPCResponse{}, false, nil
	})
	_ = h

	threadID := "01a1f806-1283-77f1-8712-7e62886c82b0"
	a.chatCtrl().State.Index.Sessions = append([]agentproto.Session(nil), a.chatCtrl().State.Index.Sessions...)
	for i := range a.chatCtrl().State.Index.Sessions {
		if a.chatCtrl().State.Index.Sessions[i].ID == sess.ID {
			a.chatCtrl().State.Index.Sessions[i].BindProviderThread(agentproto.DriverCodex, "codex:default", "local", threadID, 0)
		}
	}

	tt.SetSize(1360, 860)
	tt.Frame()

	// 1. Verify closed state: MaybeScheduleRefresh must be a strict no-op when pane is closed.
	a.wireInspector().MaybeScheduleRefresh(sess.ID, "item_completed")
	if stCur := a.wireInspector().State(sess.ID); stCur != nil && stCur.LoadedOnce {
		t.Fatalf("expected wire inspector NOT to load when split pane is closed")
	}

	// 2. Open Wire Inspector split pane via toggleWireInspectorSplit.
	a.toggleWireInspectorSplit(blkID, sess.ID)
	tt.Frame()

	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	wireBlk := a.findWireInspectorBlockInWindow(win, sess.ID)
	if wireBlk == nil {
		t.Fatalf("expected blockKindWireInspector split pane to open")
	}

	// Seed realistic multi-turn, multi-model snapshot matching a real heavy Codex session.
	st := a.wireInspector().EnsureState(sess.ID)
	st.LoadedOnce = true
	st.LoadErr = ""
	st.Snapshot = agentproto.CodexWireTraceSnapshot{
		SessionID:       sess.ID,
		ThreadID:        threadID,
		RolloutPath:     "/Users/dev/.codex/sessions/2026/11/20/rollout-" + threadID + ".jsonl",
		ContextWindow:   258400,
		CurrentTokens:   186300,
		CompactionCount: 59,
		TotalCostUSD:    99.98,
		TotalCacheSaved: 534.38,
		TotalTurns:      8,
		ModelStats: []agentproto.CodexWireModelStats{
			{
				Model:               "gpt-6.2-astra",
				Calls:               478,
				InputTokens:         76210000,
				UncachedInputTokens: 8300000,
				CachedInputTokens:   67910000,
				OutputTokens:        113300,
				CacheHitRate:        0.891,
				CostUSD:             98.08,
				CacheSavingsUSD:     516.15,
				CostSource:          "builtin",
			},
			{
				Model:               "auto/deepseek-v4.1-flash",
				Calls:               2548,
				InputTokens:         412420000,
				UncachedInputTokens: 24910000,
				CachedInputTokens:   387510000,
				OutputTokens:        1450000,
				CacheHitRate:        0.940,
				CostUSD:             0,
				CacheSavingsUSD:     0,
				CostSource:          "unpriced",
			},
			{
				Model:               "gpt-6.2-sol",
				Calls:               63,
				InputTokens:         9951700,
				UncachedInputTokens: 351700,
				CachedInputTokens:   9600000,
				OutputTokens:        24100,
				CacheHitRate:        0.965,
				CostUSD:             1.90,
				CacheSavingsUSD:     18.23,
				CostSource:          "builtin",
			},
		},
		Turns: []agentproto.CodexWireTurnSummary{
			{
				Index: 146, TurnID: "turn-146", StartedAt: "2026-11-21T03:20:00Z", EndedAt: "2026-11-21T03:26:14Z",
				Model: "gpt-6.2-sol", Models: []string{"gpt-6.2-astra", "gpt-6.2-sol"}, Effort: "medium",
				PromptPreview: "Execute the approved plan and verify your changes.",
				Calls:         32, ToolCalls: 31, DeveloperCount: 2,
				InputTokens: 840000, CachedTokens: 831600, OutputTokens: 5400,
				NetDeltaTokens: 61200, PeakDeltaTokens: 61200, CacheHitRate: 0.99, HasCacheRate: true, CostUSD: 0.944, CostSource: "builtin",
			},
			{
				Index: 147, TurnID: "turn-147", StartedAt: "2026-11-21T03:27:00Z", EndedAt: "2026-11-21T03:28:22Z",
				Model: "gpt-6.2-astra", Models: []string{"gpt-6.2-sol", "gpt-6.2-astra"}, Effort: "high",
				PromptPreview: "uu远程",
				Calls:         4, ToolCalls: 3, DeveloperCount: 2,
				InputTokens: 310000, CachedTokens: 282100, OutputTokens: 1900,
				NetDeltaTokens: 16400, PeakDeltaTokens: 16400, CacheHitRate: 0.91, HasCacheRate: true, CostUSD: 1.000, CostSource: "builtin",
			},
			{
				Index: 148, TurnID: "turn-148", StartedAt: "2026-11-21T03:29:00Z", EndedAt: "2026-11-21T03:30:15Z",
				Model: "gpt-6.2-sol", Models: []string{"gpt-6.2-astra", "gpt-6.2-sol"}, Effort: "medium",
				PromptPreview: "Execute the approved plan and verify your changes.",
				Calls:         14, ToolCalls: 14, DeveloperCount: 2, CompactionCount: 1, CompactionPreTok: 245100, CompactionPostTok: 110000,
				InputTokens: 520000, CachedTokens: 478400, OutputTokens: 4200,
				NetDeltaTokens: -121500, CacheHitRate: 0.92, HasCacheRate: true, CostUSD: 0.436, CostSource: "builtin",
				Entries: []agentproto.CodexWireTraceEntry{
					{
						ID: "t148-cmp", Seq: 11500, Line: 21200, Timestamp: "2026-11-21T03:29:40Z",
						Kind: "compaction", Direction: "sys", Model: "gpt-6.2-astra",
						Title: "Compaction #59 (3 retained items)", Preview: "245.1K → 110.0K tokens",
						Content: "replacement_history breakdown (3 items, 2600 bytes)", RawBytes: 2600,
						DeltaInputTokens: -121500, CompactionPreTok: 245100, CompactionPostTok: 110000,
						CompactionSummary: []agentproto.CodexCompactionBucket{
							{Label: "compaction_encrypted", Count: 1, Bytes: 2400, EstTokens: 101530, SharePct: 92.3},
							{Label: "kong_scheduler_context (developer)", Count: 1, Bytes: 110, EstTokens: 4620, SharePct: 4.2},
							{Label: "AGENTS.md (user)", Count: 1, Bytes: 90, EstTokens: 3850, SharePct: 3.5},
						},
					},
				},
			},
			{
				Index: 149, TurnID: "turn-149", StartedAt: "2026-11-21T03:31:00Z", EndedAt: "2026-11-21T03:33:04Z",
				Model: "gpt-6.2-astra", Models: []string{"gpt-6.2-sol", "gpt-6.2-astra"}, Effort: "high",
				PromptPreview: "继续",
				Calls:         22, ToolCalls: 21, DeveloperCount: 3, RPCCount: 2,
				InputTokens: 910000, CachedTokens: 864500, OutputTokens: 3900,
				NetDeltaTokens: 18800, PeakDeltaTokens: 18800, CacheHitRate: 0.95, HasCacheRate: true, CostUSD: 2.18, CostSource: "builtin",
			},
			{
				Index: 150, TurnID: "turn-150", StartedAt: "2026-11-21T03:34:00Z", EndedAt: "2026-11-21T03:35:33Z",
				Model: "gpt-6.2-astra", Effort: "high",
				PromptPreview: "你给我命令 我帮你去执行吧",
				Calls:         6, ToolCalls: 5, DeveloperCount: 1, RPCCount: 1,
				InputTokens: 420000, CachedTokens: 415800, OutputTokens: 1200,
				NetDeltaTokens: 12400, PeakDeltaTokens: 12400, CacheHitRate: 0.99, HasCacheRate: true, CostUSD: 0.427, CostSource: "builtin",
			},
			{
				Index: 151, TurnID: "turn-151", StartedAt: "2026-11-21T03:36:00Z", EndedAt: "2026-11-21T03:36:50Z",
				Model: "auto/deepseek-v4.1-flash", Effort: "medium",
				PromptPreview: `{"host_id":"hostid:d3a49483b041a1963293253f83f9bd99","pid":38284,"version":"0.2.14"}`,
				Calls:         4, ToolCalls: 3, RPCCount: 1,
				InputTokens: 340000, CachedTokens: 336600, OutputTokens: 900,
				NetDeltaTokens: 3960, CacheHitRate: 0.99, HasCacheRate: true, CostUSD: 0, CostSource: "unpriced",
			},
			{
				Index: 152, TurnID: "turn-152", StartedAt: "2026-11-21T03:38:00Z", EndedAt: "2026-11-21T03:41:38Z",
				Model: "gpt-6.2-astra", Effort: "high",
				PromptPreview: "example-user .../utility-x-cli develop v1.25.7 sudo /usr/sbin/tcpdump",
				Calls:         32, ToolCalls: 31, RPCCount: 2,
				InputTokens: 1240000, CachedTokens: 1240000, OutputTokens: 4800,
				NetDeltaTokens: 14000, PeakDeltaTokens: 14000, CacheHitRate: 1.0, HasCacheRate: true, CostUSD: 2.28, CostSource: "builtin",
			},
			{
				Index: 153, TurnID: "turn-153", StartedAt: "2026-11-21T03:43:35Z", EndedAt: "2026-11-21T03:45:01Z",
				Model: "gpt-6.2-astra", Effort: "high",
				PromptPreview: "按截图里的设备 ID 查这条记录，核对本机是否收到了配对密钥",
				Calls:         17, ToolCalls: 17, ReasoningCount: 2, DeveloperCount: 1, RPCCount: 1,
				InputTokens: 880000, CachedTokens: 871200, OutputTokens: 1850,
				NetDeltaTokens: 29600, PeakDeltaTokens: 29600, CacheHitRate: 0.99, HasCacheRate: true, CostUSD: 1.70, CostSource: "builtin",
				Entries: []agentproto.CodexWireTraceEntry{
					{
						ID: "t153-rpc", Seq: 11591, Timestamp: "2026-11-21T03:43:35Z",
						Kind: "rpc", Direction: "out", Role: "kong", Model: "gpt-6.2-astra", Effort: "high",
						Title: "turn/start", Preview: "按截图里的设备 ID 查这条记录，核对本机是否收到了配对密钥",
						Content: "按截图里的设备 ID 查这条记录，核对本机是否收到了配对密钥", RawBytes: 88,
					},
					{
						ID: "t153-dev", Seq: 11592, Line: 22810, Timestamp: "2026-11-21T03:43:35Z",
						Kind: "developer", Direction: "out", Role: "developer", Model: "gpt-6.2-astra",
						Title: "developer · kong_scheduler_context", Preview: "<kong_scheduler_context> <plan> Verify P2P pairing...",
						Content: "<kong_scheduler_context>\n<plan>Verify P2P pairing</plan>\n</kong_scheduler_context>", RawBytes: 82,
					},
					{
						ID: "t153-user", Seq: 11593, Line: 22811, Timestamp: "2026-11-21T03:43:35Z",
						Kind: "user", Direction: "out", Role: "user", Model: "gpt-6.2-astra",
						Title: "user", Preview: "按截图里的设备 ID 查这条记录，核对本机是否收到了配对密钥",
						Content: "按截图里的设备 ID 查这条记录，核对本机是否收到了配对密钥", RawBytes: 88,
					},
					{
						ID: "t153-think-1", Seq: 11594, Line: 22812, Timestamp: "2026-11-21T03:43:44Z",
						Kind: "reasoning", Direction: "in", Role: "assistant", Model: "gpt-6.2-astra",
						Title: "reasoning", Preview: "Inspecting source status and server_hub.go",
						Content: "Inspecting source status and server_hub.go to locate remoteStatusWaitingKeychain.", RawBytes: 80,
					},
					{
						ID: "t153-call-1", Seq: 11595, Line: 22813, Timestamp: "2026-11-21T03:43:52Z",
						Kind: "tool_call", Direction: "in", Role: "assistant", CallID: "call_rg_1", ToolName: "exec_command",
						Title: "exec_command", Preview: `{"cmd":"rg -n 'remoteStatusWaitingKeychain' devices_remote_ui.go"}`,
						Content: `{"cmd":"rg -n 'remoteStatusWaitingKeychain' devices_remote_ui.go"}`, RawBytes: 68,
					},
					{
						ID: "t153-out-1", Seq: 11596, Line: 22814, Timestamp: "2026-11-21T03:43:52Z",
						Kind: "tool_output", Direction: "out", Role: "tool", CallID: "call_rg_1", ToolName: "call_rg_1",
						Title: "tool_output", Preview: `devices_remote_ui.go:1286: case conn.lastErr != "":`,
						Content: `devices_remote_ui.go:1286: case conn.lastErr != "":`, RawBytes: 520,
						InputTokens: 172000, CachedInputTokens: 170280, OutputTokens: 420,
						DeltaInputTokens: 1850, CacheHitRate: 0.99, HasCacheRate: true, CostUSD: 0.098,
					},
					{
						ID: "t153-think-2", Seq: 11597, Line: 22815, Timestamp: "2026-11-21T03:44:10Z",
						Kind: "reasoning", Direction: "in", Role: "assistant", Model: "gpt-6.2-astra",
						Title: "reasoning", Preview: "Checking screenshot timestamps",
						Content: "Checking screenshot timestamps against keychain pairing logs.", RawBytes: 61,
					},
					{
						ID: "t153-call-2", Seq: 11598, Line: 22816, Timestamp: "2026-11-21T03:44:22Z",
						Kind: "tool_call", Direction: "in", Role: "assistant", CallID: "call_py_2", ToolName: "exec_command",
						Title: "exec_command", Preview: `{"cmd":"python3 check_pairing.py"}`,
						Content: `{"cmd":"python3 check_pairing.py"}`, RawBytes: 35,
					},
					{
						ID: "t153-out-2", Seq: 11599, Line: 22817, Timestamp: "2026-11-21T03:44:22Z",
						Kind: "tool_output", Direction: "out", Role: "tool", CallID: "call_py_2", ToolName: "call_py_2",
						Title: "tool_output", Preview: `keychain_entry=missing`,
						Content: `keychain_entry=missing`, RawBytes: 205,
						InputTokens: 175700, CachedInputTokens: 172186, OutputTokens: 310,
						DeltaInputTokens: 2480, CacheHitRate: 0.98, HasCacheRate: true, CostUSD: 0.097,
					},
					{
						ID: "t153-asst", Seq: 11600, Line: 22818, Timestamp: "2026-11-21T03:45:01Z",
						Kind: "assistant", Direction: "in", Role: "assistant", Model: "gpt-6.2-astra",
						Title: "assistant", Preview: "截图时，Kong 已经通过 iCloud 发现了这台设备，但本机还没收到它的配对密钥。",
						Content: "截图时，Kong 已经通过 iCloud 发现了这台设备，但本机还没收到它的配对密钥。P2P 在开始打洞前就停了，所以出现了这条红字。", RawBytes: 180,
						DeltaInputTokens: 243, CacheHitRate: 1.0, HasCacheRate: true, CostUSD: 0.081,
					},
				},
			},
		},
	}

	// --- LIGHT MODE (Starlight Mist) Snapshots ---
	a.prefs.Interface.Scheme = 1
	tt.SetDark(false)
	a.prefs.Interface.Language = "zh-Hans"
	tt.Frame()
	txZh := a.msg()
	if _, found := tt.Find("#153"); !found {
		t.Fatalf("expected #153 row in Level 1 turn list")
	}
	if _, found := tt.Find("gpt-6.2-astra"); !found {
		t.Fatalf("expected gpt-6.2-astra model row")
	}
	if _, found := tt.Find("deepseek-v4.1-flash"); !found {
		t.Fatalf("expected unpriced deepseek model row")
	}
	saveSchedulingRenderSnapshot(t, tt, "wire-v3-01-light-collapsed-zh")

	// Level 2 (Light): expand Turn #153 (tools folded by default)
	t153Key := fmt.Sprintf("t-%d-%s", st.Snapshot.Turns[7].Index, st.Snapshot.Turns[7].TurnID)
	st.ExpandedTurns[t153Key] = true
	tt.Frame()
	expectedGroupLbl := txZh.WireInspectorToolGroupFmt("2", "2")
	if _, found := tt.Find(expectedGroupLbl); !found {
		t.Fatalf("expected folded tool+thinking group %q inside expanded Turn #153", expectedGroupLbl)
	}
	if _, found := tt.Find("exec_command"); found {
		t.Fatalf("expected exec_command to stay hidden inside folded execution group")
	}
	saveSchedulingRenderSnapshot(t, tt, "wire-v3-02-light-expanded-zh")

	// Level 3 & Level 4 (Light): expand execution group + first paired tool + compaction turn #148
	grpID := fmt.Sprintf("%s-grp-1", t153Key)
	st.ExpandedGroups[grpID] = true
	st.ExpandedEntries["t153-call-1"] = true
	tt.Frame()
	if _, found := tt.Find(txZh.WireInspectorToolInputLabel()); !found {
		t.Fatalf("expected paired tool Input section to render")
	}
	if _, found := tt.Find(txZh.WireInspectorToolOutputLabel()); !found {
		t.Fatalf("expected paired tool Output section to render")
	}
	saveSchedulingRenderSnapshot(t, tt, "wire-v3-03-light-drilldown-zh")

	// Compaction breakdown snapshot (Light)
	delete(st.ExpandedTurns, t153Key)
	t148Key := fmt.Sprintf("t-%d-%s", st.Snapshot.Turns[2].Index, st.Snapshot.Turns[2].TurnID)
	st.ExpandedTurns[t148Key] = true
	st.ExpandedEntries["t148-cmp"] = true
	tt.Frame()
	if _, found := tt.Find(txZh.WireInspectorCompactionBreakdownTitle()); !found {
		t.Fatalf("expected compaction breakdown inside expanded Turn #148")
	}
	saveSchedulingRenderSnapshot(t, tt, "wire-v3-04-light-compaction-zh")

	// --- DARK MODE (Obsidian Dusk) Snapshots ---
	a.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	delete(st.ExpandedTurns, t148Key)
	tt.Frame()
	saveSchedulingRenderSnapshot(t, tt, "wire-v3-05-dark-collapsed-zh")

	st.ExpandedTurns[t153Key] = true
	st.ExpandedGroups[grpID] = true
	st.ExpandedEntries["t153-call-1"] = true
	tt.Frame()
	saveSchedulingRenderSnapshot(t, tt, "wire-v3-06-dark-drilldown-zh")

	// Filter to "compaction" turns only
	st.FilterMode = "compaction"
	tt.Frame()
	if _, found := tt.Find("#153"); found {
		t.Fatalf("expected non-compacted #153 to be hidden under compaction filter")
	}
	if _, found := tt.Find("#148"); !found {
		t.Fatalf("expected compacted #148 to be visible under compaction filter")
	}

	// Verify passive TrackScroll invariant with overflowing turns
	st.FilterMode = ""
	delete(st.ExpandedTurns, t153Key)
	for i := 1; i <= 25; i++ {
		st.Snapshot.Turns = append(st.Snapshot.Turns, agentproto.CodexWireTurnSummary{
			Index:         i,
			TurnID:        fmt.Sprintf("turn-pad-%d", i),
			Model:         "gpt-6.2-astra",
			PromptPreview: fmt.Sprintf("Turn %d summary", i),
			Calls:         2,
			ToolCalls:     1,
		})
	}
	tt.Frame()
	if st.Scroll.MaxY <= 0 {
		t.Fatalf("expected overflowing turn list to have MaxY > 0, got %v", st.Scroll.MaxY)
	}
	st.Scroll.Y = 54
	tt.Frame()
	if st.Scroll.Y != 54 {
		t.Fatalf("expected TrackScroll Y to remain 54 across render frames, got %v", st.Scroll.Y)
	}

	// Toggle closed cleanly
	a.toggleWireInspectorSplit(blkID, sess.ID)
	tt.Frame()
	if a.findWireInspectorBlockInWindow(win, sess.ID) != nil {
		t.Fatalf("expected blockKindWireInspector to close on second toggle")
	}
}

func TestAgentContextPopoverModelFilterAndCost(t *testing.T) {
	t.Setenv("KONG_SERVER_SOCK", "")
	t.Setenv("KONG_SERVER", "")
	t.Setenv("KONG_STATE_DIR", "")

	_, a, tt, _, sess, blkID := newM2AppHarness(t, func(h *agentTestHarness, tr *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		return agentsvc.MockJSONRPCResponse{}, false, nil
	})
	a.motion = int(kit.MotionOff)

	tt.SetSize(720, 680)
	win258k := int64(258400)
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Items = append(sv.Items, &chat.AgentRenderItem{
		ID: "ctx-model-user-1", TurnID: "turn-1", Kind: "user",
		Text: "排查 P2P 发现与多线路组网", Status: "completed", Completed: true,
	})
	sv.ContentSeq++
	sv.TokenUsage = &agentproto.TokenUsageSnapshot{
		TotalTokens:               505_320_000,
		InputTokens:               503_730_000,
		CachedInputTokens:         470_150_000,
		OutputTokens:              1_590_000,
		LastTurnTotalTokens:       208_700,
		LastInputTokens:           207_581,
		LastCachedInputTokens:     207_110,
		LastOutputTokens:          911,
		LastReasoningOutputTokens: 208,
		TokensPerSecond:           110,
		ModelContextWindow:        &win258k,
	}

	st := a.wireInspector().EnsureState(sess.ID)
	st.LoadedOnce = true
	st.Snapshot = agentproto.CodexWireTraceSnapshot{
		SessionID:       sess.ID,
		ThreadID:        "01a1f806-1283-77f1-8712-7e62886c82b0",
		ContextWindow:   258400,
		CurrentTokens:   208700,
		CompactionCount: 59,
		TotalCostUSD:    102.66,
		TotalCacheSaved: 573.40,
		ModelStats: []agentproto.CodexWireModelStats{
			{
				Model: "gpt-6.2-astra", Calls: 504,
				InputTokens: 81_370_000, UncachedInputTokens: 8_320_000, CachedInputTokens: 73_050_000, OutputTokens: 123_900,
				CacheHitRate: 0.89775, CostUSD: 100.75, CacheSavingsUSD: 555.16, CostSource: "builtin",
			},
			{
				Model: "auto/deepseek-v4.1-flash", Calls: 2548,
				InputTokens: 412_410_000, UncachedInputTokens: 24_910_000, CachedInputTokens: 387_500_000, OutputTokens: 1_450_000,
				CacheHitRate: 0.9396, CostUSD: 0, CacheSavingsUSD: 0, CostSource: "unpriced",
			},
			{
				Model: "gpt-6.2-sol", Calls: 63,
				InputTokens: 9_951_700, UncachedInputTokens: 351_700, CachedInputTokens: 9_600_000, OutputTokens: 24_100,
				CacheHitRate: 0.9647, CostUSD: 1.90, CacheSavingsUSD: 18.23, CostSource: "builtin",
			},
		},
	}

	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	pv.ReqDeck.ContextPopoverOpen = true

	// --- LIGHT MODE (zh-Hans) ---
	a.prefs.Interface.Scheme = 1
	tt.SetDark(false)
	a.prefs.Interface.Language = "zh-Hans"
	tt.Frame()
	txZh := a.msg()

	for _, want := range []string{
		txZh.AgentContextFilterAll(),
		"gpt-6.2-astra",
		"deepseek-v4.1-flash",
		"gpt-6.2-sol",
		"$102.66",
		"93.3%",
		txZh.AgentContextCallsFmt("3115"),
		txZh.AgentContextSessionTotal(),
		txZh.AgentCompactAction(),
	} {
		if !tt.HasText(want) {
			t.Fatalf("expected All-models popover text %q, texts=%v", want, tt.Texts())
		}
	}
	if tt.HasText("$573.40") {
		t.Fatalf("expected cache-saved badge to be removed from context popover")
	}
	saveSchedulingRenderSnapshot(t, tt, "ctx-popover-01-light-all-zh")

	// Click gpt-6.2-astra chip -> filters cost, cache rate, calls, and cumulative breakdown.
	astraRect, ok := tt.Find("gpt-6.2-astra")
	if !ok {
		t.Fatalf("expected gpt-6.2-astra chip")
	}
	tt.ClickAt(astraRect.X+astraRect.W/2, astraRect.Y+astraRect.H/2)
	tt.Frame()
	for _, want := range []string{
		"$100.75",
		"89.8%",
		txZh.AgentContextCallsFmt("504"),
		txZh.AgentContextModelTotal(),
	} {
		if !tt.HasText(want) {
			t.Fatalf("expected gpt-6.2-astra filtered text %q, texts=%v", want, tt.Texts())
		}
	}
	if tt.HasText("$102.66") {
		t.Fatalf("expected aggregate cost $102.66 to be replaced by filtered model cost")
	}
	saveSchedulingRenderSnapshot(t, tt, "ctx-popover-02-light-astra-zh")

	// Click unpriced deepseek-v4.1-flash chip -> displays Unpriced label cleanly.
	dsRect, ok := tt.Find("deepseek-v4.1-flash")
	if !ok {
		t.Fatalf("expected deepseek-v4.1-flash chip")
	}
	tt.ClickAt(dsRect.X+dsRect.W/2, dsRect.Y+dsRect.H/2)
	tt.Frame()
	for _, want := range []string{
		txZh.AgentContextCostUnpriced(),
		"94.0%",
		txZh.AgentContextCallsFmt("2548"),
		txZh.AgentContextModelTotal(),
	} {
		if !tt.HasText(want) {
			t.Fatalf("expected unpriced deepseek text %q, texts=%v", want, tt.Texts())
		}
	}
	saveSchedulingRenderSnapshot(t, tt, "ctx-popover-03-light-unpriced-zh")

	// Click active deepseek chip again -> toggles back to All.
	dsRect, ok = tt.Find("deepseek-v4.1-flash")
	if !ok {
		t.Fatalf("expected deepseek-v4.1-flash chip on toggle back")
	}
	tt.ClickAt(dsRect.X+dsRect.W/2, dsRect.Y+dsRect.H/2)
	tt.Frame()
	if !tt.HasText("$102.66") || !tt.HasText(txZh.AgentContextSessionTotal()) {
		t.Fatalf("expected clicking active chip to toggle back to All ($102.66), texts=%v", tt.Texts())
	}

	// --- DARK MODE (zh-Hans) ---
	a.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	tt.Frame()
	saveSchedulingRenderSnapshot(t, tt, "ctx-popover-04-dark-all-zh")

	astraRect, ok = tt.Find("gpt-6.2-astra")
	if !ok {
		t.Fatalf("expected gpt-6.2-astra chip in dark mode")
	}
	tt.ClickAt(astraRect.X+astraRect.W/2, astraRect.Y+astraRect.H/2)
	tt.Frame()
	saveSchedulingRenderSnapshot(t, tt, "ctx-popover-05-dark-astra-zh")

	// --- ENGLISH (Light) ---
	a.prefs.Interface.Scheme = 1
	tt.SetDark(false)
	a.prefs.Interface.Language = "en"
	tt.Frame()
	txEn := a.msg()
	for _, want := range []string{
		"$100.75",
		"89.8%",
		txEn.AgentContextCallsFmt("504"),
		txEn.AgentContextModelTotal(),
		txEn.AgentContextInput(),
		txEn.AgentContextCached(),
		txEn.AgentContextOutput(),
		"81.4M",
		"73M",
		"124K",
	} {
		if !tt.HasText(want) {
			t.Fatalf("expected English filtered text %q, texts=%v", want, tt.Texts())
		}
	}
	saveSchedulingRenderSnapshot(t, tt, "ctx-popover-06-light-astra-en")

	// --- DARK MODE (English, Antigravity: no Compact button, no auto-managed copy) ---
	a.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	a.prefs.Interface.Language = "en"
	for i := range a.chatCtrl().State.Index.Sessions {
		if a.chatCtrl().State.Index.Sessions[i].ID == sess.ID {
			a.chatCtrl().State.Index.Sessions[i].UserSelection = agentproto.ExecutionProfile{
				Driver:             agentproto.DriverACP,
				ProviderInstanceID: "acp:antigravity",
			}
		}
	}
	a.chatCtrl().ApplyAgentIndex(a.chatCtrl().State.Index)
	astraRect, ok = tt.Find("gpt-6.2-astra")
	if !ok {
		t.Fatalf("expected gpt-6.2-astra chip to toggle back to All")
	}
	tt.ClickAt(astraRect.X+astraRect.W/2, astraRect.Y+astraRect.H/2)
	tt.Frame()
	if tt.HasText(txEn.AgentCompactAction()) || tt.HasText("Context is managed automatically") {
		t.Fatalf("expected Antigravity footer to omit compact action and auto-managed notice, texts=%v", tt.Texts())
	}
	saveSchedulingRenderSnapshot(t, tt, "ctx-popover-07-dark-all-en-agy")
}

func TestWireInspectorStrategyComparisonSnapshots(t *testing.T) {
	t.Setenv("KONG_SERVER_SOCK", "")
	t.Setenv("KONG_SERVER", "")
	t.Setenv("KONG_STATE_DIR", "")

	_, a, tt, _, sess, blkID := newM2AppHarness(t, func(h *agentTestHarness, tr *testMockTransport, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		return agentsvc.MockJSONRPCResponse{}, false, nil
	})
	a.motion = int(kit.MotionOff)

	threadID := "01a1fa52-4120-7c10-9100-abcdef123456"
	a.chatCtrl().State.Index.Sessions = append([]agentproto.Session(nil), a.chatCtrl().State.Index.Sessions...)
	for i := range a.chatCtrl().State.Index.Sessions {
		if a.chatCtrl().State.Index.Sessions[i].ID == sess.ID {
			a.chatCtrl().State.Index.Sessions[i].BindProviderThread(agentproto.DriverCodex, "codex:default", "local", threadID, 0)
		}
	}

	tt.SetSize(1360, 860)
	tt.Frame()
	a.toggleWireInspectorSplit(blkID, sess.ID)
	tt.Frame()

	st := a.wireInspector().EnsureState(sess.ID)
	st.LoadedOnce = true

	// Case A: Fully-priced mixed orchestration session (exact Mix vs Solo delta comparison + diagnostic badges + model filter + cost sort).
	st.Snapshot = agentproto.CodexWireTraceSnapshot{
		SessionID:       sess.ID,
		ThreadID:        threadID,
		ContextWindow:   258400,
		CurrentTokens:   186300,
		CompactionCount: 5,
		TotalCostUSD:    18.42,
		TotalCacheSaved: 94.10,
		TotalTurns:      24,
		Diagnostics: agentproto.CodexWireDiagnostics{
			PricedTokenShare:   1.0,
			ModelSwitchCount:   19,
			SwitchCacheDrops:   2,
			LowCacheCallCount:  4,
			LowCacheTurnCount:  2,
			SwitchedTurnCount:  11,
			AvgCallsPerTurn:    8.5,
			AvgCostPerTurnUSD:  0.77,
			EffectiveCostPer1M: 0.24,
		},
		ModelStats: []agentproto.CodexWireModelStats{
			{
				Model: "gpt-6.2-astra", Calls: 42,
				InputTokens: 9_200_000, UncachedInputTokens: 920_000, CachedInputTokens: 8_280_000, OutputTokens: 32_000,
				CacheHitRate: 0.90, CostUSD: 14.12, CacheSavingsUSD: 74.52, CostSource: "builtin",
			},
			{
				Model: "gpt-6.2-sol", Calls: 162,
				InputTokens: 67_000_000, UncachedInputTokens: 1_400_000, CachedInputTokens: 65_600_000, OutputTokens: 185_000,
				CacheHitRate: 0.979, CostUSD: 4.30, CacheSavingsUSD: 19.58, CostSource: "builtin",
			},
		},
		SingleModelEstimates: []agentproto.CodexWireSingleModelEstimate{
			{Model: "gpt-6.2-astra", InSession: true, EstCostUSD: 108.15, EstCacheSavedUSD: 664.92, CostPer1MTokens: 1.42, DeltaUSD: 89.73, DeltaPct: 83.0, HasDelta: true},
			{Model: "gpt-6.2-sol", InSession: true, EstCostUSD: 14.20, EstCacheSavedUSD: 140.37, CostPer1MTokens: 0.19, DeltaUSD: -4.22, DeltaPct: -22.9, HasDelta: true},
		},
		Turns: []agentproto.CodexWireTurnSummary{
			{
				Index: 22, TurnID: "t22", EndedAt: "2026-11-21T04:12:00Z",
				Model: "gpt-6.2-astra", Models: []string{"gpt-6.2-sol", "gpt-6.2-astra"}, ModelSwitched: true,
				PromptPreview: "重构多线路路由状态机并补充单元测试",
				Calls:         14, ToolCalls: 12, InputTokens: 820_000, CachedTokens: 480_000, OutputTokens: 4_200,
				NetDeltaTokens: 18_400, CacheHitRate: 0.585, HasCacheRate: true, CostUSD: 4.85, CostSource: "builtin",
			},
			{
				Index: 23, TurnID: "t23", EndedAt: "2026-11-21T04:18:00Z",
				Model: "gpt-6.2-sol", PromptPreview: "运行测试并核对输出",
				Calls: 6, ToolCalls: 5, InputTokens: 640_000, CachedTokens: 632_000, OutputTokens: 1_200,
				NetDeltaTokens: 3_100, CacheHitRate: 0.987, HasCacheRate: true, CostUSD: 0.18, CostSource: "builtin",
			},
			{
				Index: 24, TurnID: "t24", EndedAt: "2026-11-21T04:25:00Z",
				Model: "gpt-6.2-astra", PromptPreview: "最终检查提交变更",
				Calls: 4, ToolCalls: 3, InputTokens: 420_000, CachedTokens: 412_000, OutputTokens: 900,
				NetDeltaTokens: 1_400, CacheHitRate: 0.981, HasCacheRate: true, CostUSD: 0.62, CostSource: "builtin",
			},
		},
	}

	a.prefs.Interface.Scheme = 1
	tt.SetDark(false)
	a.prefs.Interface.Language = "zh-Hans"
	tt.Frame()
	txZh := a.msg()
	for _, want := range []string{
		txZh.WireInspectorWhatIfTitle(),
		"$108.15",
		txZh.WireInspectorWhatIfMixSavedFmt("83"),
		txZh.WireInspectorWhatIfSoloCheaperFmt("23"),
		txZh.WireInspectorSwitchesFmt("19"),
		txZh.WireInspectorLowCacheFmt("2"),
	} {
		if !tt.HasText(want) {
			t.Fatalf("expected mixed strategy comparison text %q, texts=%v", want, tt.Texts())
		}
	}
	saveSchedulingRenderSnapshot(t, tt, "wire-eval-01-light-mixed-zh")

	// Dark mode snapshot of mixed strategy comparison.
	a.prefs.Interface.Scheme = 2
	tt.SetDark(true)
	tt.Frame()
	saveSchedulingRenderSnapshot(t, tt, "wire-eval-02-dark-mixed-zh")

	// Verify sorting by cost puts #22 ($4.85) above #24 ($0.62), and model row click filters turns!
	st.SortMode = "cost"
	st.ModelFilter = "gpt-6.2-sol"
	tt.Frame()
	if _, found := tt.Find("#24"); found {
		t.Fatalf("expected #24 (astra only) to be hidden when filtering model gpt-6.2-sol")
	}
	if _, found := tt.Find("#23"); !found {
		t.Fatalf("expected #23 (sol) to remain visible when filtering model gpt-6.2-sol")
	}
	if _, found := tt.Find("gpt-6.2-sol ×"); !found {
		t.Fatalf("expected active model filter dismiss chip")
	}

	// Case B: 100% unpriced single-model session (like deepseek-v4.1-flash in 01a1fa52) -> displays "— 未定价" instead of "$0.00" + reference benchmarks!
	st.ModelFilter = ""
	st.SortMode = ""
	st.Snapshot = agentproto.CodexWireTraceSnapshot{
		SessionID:       sess.ID,
		ThreadID:        threadID,
		ContextWindow:   996000,
		CurrentTokens:   128000,
		CompactionCount: 5,
		TotalCostUSD:    0,
		TotalCacheSaved: 0,
		TotalTurns:      48,
		Diagnostics: agentproto.CodexWireDiagnostics{
			PricedTokenShare:  0,
			HasUnpricedModels: true,
			AllUnpriced:       true,
			AvgCallsPerTurn:   7.8,
		},
		ModelStats: []agentproto.CodexWireModelStats{
			{
				Model: "auto/deepseek-v4.1-flash", Calls: 374,
				InputTokens: 54_800_000, UncachedInputTokens: 1_600_000, CachedInputTokens: 53_200_000, OutputTokens: 295_000,
				CacheHitRate: 0.971, CostUSD: 0, CacheSavingsUSD: 0, CostSource: "unpriced",
			},
		},
		SingleModelEstimates: nil,
		Turns:                st.Snapshot.Turns,
	}
	a.prefs.Interface.Scheme = 1
	tt.SetDark(false)
	tt.Frame()
	if tt.HasText("$0.00") {
		t.Fatalf("expected all-unpriced session NOT to show misleading $0.00")
	}
	if !tt.HasText(txZh.WireInspectorUnpricedAll()) {
		t.Fatalf("expected unpriced label, texts=%v", tt.Texts())
	}
	if tt.HasText(txZh.WireInspectorWhatIfTitle()) {
		t.Fatalf("expected single-model unpriced session NOT to render unrelated benchmark models")
	}
	saveSchedulingRenderSnapshot(t, tt, "wire-eval-03-light-unpriced-zh")
}

// toggleWireInspectorSplit opens or closes the Codex Wire Inspector companion split pane beside chatBlockID.
func (a *app) toggleWireInspectorSplit(chatBlockID, sessionID string) {
	if strings.TrimSpace(sessionID) == "" {
		return
	}
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	if chatBlockID != "" {
		for _, w := range wl.Windows {
			var wIDs []string
			for _, l := range w.Layers {
				kit.CollectLeafBlockIDs(l.Layout, &wIDs)
			}
			for _, id := range wIDs {
				if id == chatBlockID {
					win = w
					break
				}
			}
		}
	}
	if win != nil {
		if existing := a.findWireInspectorBlockInWindow(win, sessionID); existing != nil {
			a.closeWireInspectorBlock(existing)
			wl.CloseBlock(existing.ID)
			a.chatCtrl().SyncAgentAttachments()
			a.chatCtrl().RecordWorkspaceNav()
			a.invalidateAllWindows()
			return
		}
	}
	a.ensureWireInspectorSplitOpen(chatBlockID, sessionID)
}

// ensureWireInspectorSplitOpen opens a blockKindWireInspector beside chatBlockID and triggers an immediate load.
func (a *app) ensureWireInspectorSplitOpen(chatBlockID, sessionID string) string {
	if strings.TrimSpace(sessionID) == "" {
		return ""
	}
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	if chatBlockID != "" {
		for _, w := range wl.Windows {
			var wIDs []string
			for _, l := range w.Layers {
				kit.CollectLeafBlockIDs(l.Layout, &wIDs)
			}
			for _, id := range wIDs {
				if id == chatBlockID {
					win = w
					break
				}
			}
		}
	}
	if win == nil {
		return ""
	}
	if existing := a.findWireInspectorBlockInWindow(win, sessionID); existing != nil {
		win.FocusedBlockID = existing.ID
		a.wireInspector().FetchTrace(sessionID, false)
		a.invalidateAllWindows()
		return existing.ID
	}
	targetChatID := chatBlockID
	if targetChatID == "" {
		var ids []string
		for _, layer := range win.Layers {
			kit.CollectLeafBlockIDs(layer.Layout, &ids)
		}
		for _, id := range ids {
			if blk := wl.Blocks[id]; blk != nil && blk.Kind == blockKindAgentChat && blk.SessionID == sessionID {
				targetChatID = blk.ID
				break
			}
		}
	}
	if targetChatID == "" {
		return ""
	}
	const wireInspectorSplitPct float32 = 55.0
	newID := wl.SplitBlockSideWithPercent(targetChatID, "right", blockKindWireInspector, wireInspectorSplitPct)
	if newID == "" {
		return ""
	}
	if newBlk := wl.Blocks[newID]; newBlk != nil {
		newBlk.Companion = true
		newBlk.SessionID = sessionID
		newBlk.OwnerSessionID = sessionID
		newBlk.OwnerChatBlockID = targetChatID
		if chatBlk := wl.Blocks[targetChatID]; chatBlk != nil {
			newBlk.ServerID = chatBlk.ServerID
			newBlk.ProjectID = chatBlk.ProjectID
		}
	}
	a.wireInspector().FetchTrace(sessionID, true)
	a.invalidateAllWindows()
	return newID
}
