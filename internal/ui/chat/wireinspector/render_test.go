package wireinspector

import (
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

func wireRenderSnapshot(sessionID string) agentproto.CodexWireTraceSnapshot {
	return agentproto.CodexWireTraceSnapshot{
		SessionID:       sessionID,
		ThreadID:        "0199ab12-3456-7890-abcd-ef1234567890",
		RolloutPath:     "/Users/demo/.codex/sessions/2026/12/11/rollout-2026-12-11T10-42-07-0199ab12.jsonl",
		FileOffset:      182_442,
		FileSize:        182_442,
		ContextWindow:   258_400,
		CurrentTokens:   132_000,
		CompactionCount: 1,
		TotalCostUSD:    1.2345,
		TotalCacheSaved: 0.4231,
		TotalTurns:      3,
		TotalEntries:    21,
		ModelStats: []agentproto.CodexWireModelStats{
			{Model: "auto/gpt-6.2-astra", Calls: 6, InputTokens: 412_000, UncachedInputTokens: 61_000, CachedInputTokens: 351_000, OutputTokens: 8_400, ReasoningTokens: 3_100, CacheHitRate: 0.852, CostUSD: 0.9812, CacheSavingsUSD: 0.3102, CostSource: "priced"},
			{Model: "auto/gpt-6.2-sol", Calls: 2, InputTokens: 96_000, UncachedInputTokens: 38_400, CachedInputTokens: 57_600, OutputTokens: 2_100, ReasoningTokens: 900, CacheHitRate: 0.60, CostUSD: 0.2533, CacheSavingsUSD: 0.1129, CostSource: "priced"},
		},
		Diagnostics: agentproto.CodexWireDiagnostics{
			PricedTokenShare:   1,
			ModelSwitchCount:   1,
			SwitchCacheDrops:   1,
			LowCacheTurnCount:  1,
			SwitchedTurnCount:  1,
			AvgCallsPerTurn:    2.7,
			AvgCostPerTurnUSD:  0.4115,
			EffectiveCostPer1M: 2.18,
		},
		SingleModelEstimates: []agentproto.CodexWireSingleModelEstimate{
			{Model: "auto/gpt-6.2-astra", InSession: true, EstCostUSD: 1.0842, EstCacheSavedUSD: 0.3721, CostPer1MTokens: 1.92, DeltaUSD: -0.1503, DeltaPct: -12.18, HasDelta: true},
			{Model: "auto/gpt-6.2-sol", InSession: true, EstCostUSD: 1.6103, EstCacheSavedUSD: 0.2944, CostPer1MTokens: 2.85, DeltaUSD: 0.3758, DeltaPct: 23.33, HasDelta: true},
		},
		Turns: []agentproto.CodexWireTurnSummary{
			{
				Index: 0, TurnID: "turn-init", StartedAt: "2026-12-11T10:42:07+08:00", EndedAt: "2026-12-11T10:42:08+08:00",
				Model: "auto/gpt-6.2-astra", Models: []string{"auto/gpt-6.2-astra"}, Effort: "high",
				PromptPreview: "Session init", Calls: 1, DeveloperCount: 1, InputTokens: 24_800, UncachedTokens: 24_800, CachedTokens: 0,
				OutputTokens: 320, CostUSD: 0.0704, HasCacheRate: true, CacheHitRate: 0,
				Entries: []agentproto.CodexWireTraceEntry{
					{ID: "tc-1", Kind: "turn_context", Timestamp: "2026-12-11T10:42:07+08:00", Title: "turn_context", Preview: "model=auto/gpt-6.2-astra effort=high", Content: "model=auto/gpt-6.2-astra effort=high", RawBytes: 88},
					{ID: "dev-1", Kind: "developer", Timestamp: "2026-12-11T10:42:07+08:00", Title: "developer · skills_instructions", Preview: "<skills_instructions>…", Content: "<skills_instructions>\nUse the plain-language skill for user-facing copy.\n</skills_instructions>", RawBytes: 512},
				},
			},
			{
				Index: 1, TurnID: "turn-1", StartedAt: "2026-12-11T10:43:02+08:00", EndedAt: "2026-12-11T10:44:26+08:00",
				Model: "auto/gpt-6.2-astra", Models: []string{"auto/gpt-6.2-astra"}, Effort: "high",
				PromptPreview: "Fix the login bug and add a regression test", Calls: 3, ToolCalls: 2, ReasoningCount: 1,
				InputTokens: 148_000, UncachedTokens: 18_200, CachedTokens: 129_800, OutputTokens: 4_200,
				NetDeltaTokens: 14_200, PeakDeltaTokens: 22_600, HasCacheRate: true, CacheHitRate: 0.877, CostUSD: 0.5112,
				CacheSavingsUSD: 0.1855, CostSource: "priced",
				Entries: []agentproto.CodexWireTraceEntry{
					{ID: "u-1", Kind: "user", Timestamp: "2026-12-11T10:43:02+08:00", Title: "user", Preview: "Fix the login bug and add a regression test", Content: "Fix the login bug and add a regression test", RawBytes: 186},
					{ID: "th-1", Kind: "reasoning", Timestamp: "2026-12-11T10:43:04+08:00", Title: "reasoning", Preview: "I should inspect the auth helper and the existing tests before changing the token refresh path…", Content: "I should inspect the auth helper and the existing tests before changing the token refresh path. The failure only happens when the refresh token is rotated during a retry, so I will reproduce that first.", RawBytes: 214, DeltaInputTokens: 22_600, CostUSD: 0.1421, HasCacheRate: true, CacheHitRate: 0.91},
					{ID: "c-1", Kind: "tool_call", CallID: "call-1", Timestamp: "2026-12-11T10:43:09+08:00", ToolName: "shell", Title: "shell", Preview: `{"command":["rg","-n","refreshToken","internal/auth"]}`, Content: `{"command":["rg","-n","refreshToken","internal/auth"]}`, RawBytes: 96, DeltaInputTokens: 8_400, CostUSD: 0.0402, HasCacheRate: true, CacheHitRate: 0.94},
					{ID: "o-1", Kind: "tool_output", CallID: "call-1", Timestamp: "2026-12-11T10:43:10+08:00", ToolName: "shell", Title: "shell", Preview: "internal/auth/refresh.go:88: func (c *Client) refreshAccessToken(ctx context.Context) error {", Content: "internal/auth/refresh.go:88: func (c *Client) refreshAccessToken(ctx context.Context) error {\ninternal/auth/refresh.go:104:\treturn c.persistTokens(next)", RawBytes: 342, DeltaInputTokens: 8_400, CostUSD: 0.0402, HasCacheRate: true, CacheHitRate: 0.94},
					{ID: "c-2", Kind: "tool_call", CallID: "call-2", Timestamp: "2026-12-11T10:43:16+08:00", ToolName: "apply_patch", Title: "apply_patch", Preview: "*** Begin Patch\n*** Update File: internal/auth/refresh.go", Content: "*** Begin Patch\n*** Update File: internal/auth/refresh.go\n@@\n-\tif err := c.persistTokens(next); err != nil {\n+\tif err := c.persistTokens(ctx, next); err != nil {\n*** End Patch", RawBytes: 268, DeltaInputTokens: 7_100, CostUSD: 0.0388, HasCacheRate: true, CacheHitRate: 0.95},
					{ID: "o-2", Kind: "tool_output", CallID: "call-2", Timestamp: "2026-12-11T10:43:17+08:00", ToolName: "apply_patch", Title: "apply_patch", Preview: "Done", Content: "Done", RawBytes: 4, DeltaInputTokens: 7_100, CostUSD: 0.0388, HasCacheRate: true, CacheHitRate: 0.95},
					{ID: "a-1", Kind: "assistant", Timestamp: "2026-12-11T10:44:26+08:00", Title: "assistant", Preview: "Fixed the refresh race and added a regression test. The new test rotates the refresh token while a retry is in flight and asserts the old token is not reused.", Content: "Fixed the refresh race and added a regression test. The new test rotates the refresh token while a retry is in flight and asserts the old token is not reused.", RawBytes: 178, DeltaInputTokens: 14_200, OutputTokens: 4_200, CostUSD: 0.2489, HasCacheRate: true, CacheHitRate: 0.88},
				},
			},
			{
				Index: 2, TurnID: "turn-2", StartedAt: "2026-12-11T10:45:10+08:00", EndedAt: "2026-12-11T10:46:02+08:00",
				Model: "auto/gpt-6.2-sol", Models: []string{"auto/gpt-6.2-astra", "auto/gpt-6.2-sol"}, ModelSwitched: true, Effort: "medium",
				CompactionCount: 1, CompactionPreTok: 196_000, CompactionPostTok: 48_000,
				Calls: 2, RPCCount: 1, InputTokens: 86_000, UncachedTokens: 19_600, CachedTokens: 66_400, OutputTokens: 1_100,
				NetDeltaTokens: -8_400, HasCacheRate: true, CacheHitRate: 0.772, CostUSD: 0.1209, CostSource: "priced",
				Entries: []agentproto.CodexWireTraceEntry{
					{ID: "cmp-1", Kind: "compaction", Timestamp: "2026-12-11T10:45:10+08:00", Title: "Compaction #1 (9 retained items)", Preview: "196K → 48K tokens", Content: "replacement_history breakdown (9 items, 84212 bytes):\n- kong_scheduler_context (developer)  2x  41200 B  (48.9%)\n- Memory (developer)                 1x  18840 B  (22.4%)\n- AGENTS.md (user)                   1x  12300 B  (14.6%)\n- other user                         3x   8100 B  (9.6%)\n- other developer                    2x   3772 B  (4.5%)", RawBytes: 91_204, CompactionPreTok: 196_000, CompactionPostTok: 48_000,
						CompactionSummary: []agentproto.CodexCompactionBucket{
							{Label: "kong_scheduler_context (developer)", Count: 2, Bytes: 41200, SharePct: 48.9, EstTokens: 23472},
							{Label: "Memory (developer)", Count: 1, Bytes: 18840, SharePct: 22.4, EstTokens: 10752},
							{Label: "AGENTS.md (user)", Count: 1, Bytes: 12300, SharePct: 14.6, EstTokens: 7008},
							{Label: "other user", Count: 3, Bytes: 8100, SharePct: 9.6, EstTokens: 4608},
							{Label: "other developer", Count: 2, Bytes: 3772, SharePct: 4.5, EstTokens: 2160},
						}},
					{ID: "rpc-1", Kind: "rpc", Timestamp: "2026-12-11T10:45:12+08:00", Title: "thread/compact/start", Preview: `{"threadId":"0199ab12"}`, Content: `{"threadId":"0199ab12-3456-7890-abcd-ef1234567890"}`, RawBytes: 58},
					{ID: "a-2", Kind: "assistant", Timestamp: "2026-12-11T10:46:02+08:00", Title: "assistant", Preview: "Compaction finished. I kept the scheduler context and the current task state, and dropped the stale tool output.", Content: "Compaction finished. I kept the scheduler context and the current task state, and dropped the stale tool output.", RawBytes: 152, DeltaInputTokens: 8_400, OutputTokens: 1_100, CostUSD: 0.1209, HasCacheRate: true, CacheHitRate: 0.772},
				},
			},
		},
	}
}

type wireRenderHarness struct {
	tt    *ui.Tester
	ctrl  *Controller
	host  *fakeHost
	state *SessionState
}

func newWireRenderHarness(t *testing.T, paneW, height int, dark bool, locale string, mutate func(st *SessionState)) wireRenderHarness {
	t.Helper()
	host := newFakeHost()
	if locale != "" {
		host.locale = locale
	}
	host.engines["s1"] = agentproto.EngineCodex
	host.openSessions["s1"] = true
	ctrl := New(host)
	st := ctrl.EnsureState("s1")
	st.LoadedOnce = true
	st.LoadErr = ""
	st.Snapshot = wireRenderSnapshot("s1")
	if mutate != nil {
		mutate(st)
	}

	p := kit.Colors(dark)
	th := &ui.Theme{Dark: dark, Accent: p.Accent}
	render := func() {
		ui.Current().Root().Style(s.Background(p.Canvas))
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Box().Style(s.Width(float32(paneW)), s.Height(s.Fill)).Children(func() {
				ctrl.RenderBlock(th, p, live.Just(BlockRef{ID: "rp-wire", SessionID: "s1", OwnerSessionID: "s1"}), live.Just(float32(paneW)))
			})
		})
	}
	tt := ui.NewTesterWith(render, float32(paneW), float32(height), ui.TesterOptions{Dark: dark, Preferences: ui.Preferences{ReduceMotion: true}})
	tt.Frame()
	tt.Frame()
	return wireRenderHarness{tt: tt, ctrl: ctrl, host: host, state: st}
}

func writeWireInspectorPNG(t *testing.T, name string, tt *ui.Tester) {
	t.Helper()
	dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR"))
	if dir == "" {
		return
	}
	if !filepath.IsAbs(dir) {
		root, err := repoRoot()
		if err != nil {
			t.Fatal(err)
		}
		dir = filepath.Join(root, dir)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}

// repoRoot resolves the module root so a relative KONG_RENDER_DIR works from
// the package directory that go test uses as its working directory.
func repoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", os.ErrNotExist
		}
		dir = parent
	}
}

func TestWireInspectorRenderSnapshot(t *testing.T) {
	if strings.TrimSpace(os.Getenv("KONG_RENDER_DIR")) == "" {
		t.Skip("set KONG_RENDER_DIR to render wire inspector snapshots")
	}
	cases := []struct {
		name   string
		paneW  int
		dark   bool
		locale string
		mutate func(st *SessionState)
	}{
		{name: "wire-light-wide-collapsed", paneW: 620},
		{name: "wire-light-wide-expanded", paneW: 620, mutate: func(st *SessionState) { st.ExpandedTurns["t-1-turn-1"] = true }},
		{name: "wire-light-wide-compaction", paneW: 620, mutate: func(st *SessionState) { st.ExpandedTurns["t-2-turn-2"] = true }},
		{name: "wire-light-wide-init", paneW: 620, mutate: func(st *SessionState) {
			st.ExpandedTurns["t-0-turn-init"] = true
			st.ExpandedEntries["dev-1"] = true
		}},
		{name: "wire-light-wide-tool", paneW: 620, mutate: func(st *SessionState) {
			st.ExpandedTurns["t-1-turn-1"] = true
			st.ExpandedGroups["t-1-turn-1-grp-1"] = true
			st.ExpandedEntries["c-1"] = true
		}},
		{name: "wire-light-wide-compaction-entry", paneW: 620, mutate: func(st *SessionState) {
			st.ExpandedTurns["t-2-turn-2"] = true
			st.ExpandedEntries["cmp-1"] = true
		}},
		{name: "wire-light-mid-collapsed", paneW: 440},
		{name: "wire-light-460-collapsed", paneW: 460},
		{name: "wire-light-480-collapsed", paneW: 480},
		{name: "wire-light-500-collapsed", paneW: 500},
		{name: "wire-light-480-dense-chips", paneW: 480, mutate: func(st *SessionState) {
			st.Snapshot.CompactionCount = 12
			st.Snapshot.Diagnostics.ModelSwitchCount = 8
			st.Snapshot.Diagnostics.LowCacheTurnCount = 12
		}},
		{name: "wire-light-500-dense-chips", paneW: 500, mutate: func(st *SessionState) {
			st.Snapshot.CompactionCount = 12
			st.Snapshot.Diagnostics.ModelSwitchCount = 8
			st.Snapshot.Diagnostics.LowCacheTurnCount = 12
		}},
		{name: "wire-light-420-collapsed", paneW: 420},
		{name: "wire-light-400-collapsed", paneW: 400},
		{name: "wire-light-320-collapsed", paneW: 320},
		{name: "wire-light-narrow-collapsed", paneW: 351},
		{name: "wire-light-zh-narrow-collapsed", paneW: 351, locale: "zh-Hans"},
		{name: "wire-light-zh-480-dense-chips", paneW: 480, locale: "zh-Hans", mutate: func(st *SessionState) {
			st.Snapshot.CompactionCount = 12
			st.Snapshot.Diagnostics.ModelSwitchCount = 8
			st.Snapshot.Diagnostics.LowCacheTurnCount = 12
		}},
		{name: "wire-light-narrow-compaction", paneW: 351, mutate: func(st *SessionState) { st.ExpandedTurns["t-2-turn-2"] = true }},
		{name: "wire-light-narrow-compaction-entry", paneW: 351, mutate: func(st *SessionState) {
			st.ExpandedTurns["t-2-turn-2"] = true
			st.ExpandedEntries["cmp-1"] = true
		}},
		{name: "wire-light-narrow-tool", paneW: 351, mutate: func(st *SessionState) {
			st.ExpandedTurns["t-1-turn-1"] = true
			st.ExpandedGroups["t-1-turn-1-grp-1"] = true
			st.ExpandedEntries["a-1"] = true
		}},
		{name: "wire-dark-wide-expanded", paneW: 620, dark: true, mutate: func(st *SessionState) { st.ExpandedTurns["t-1-turn-1"] = true }},
		{name: "wire-dark-wide-compaction-entry", paneW: 620, dark: true, mutate: func(st *SessionState) {
			st.ExpandedTurns["t-2-turn-2"] = true
			st.ExpandedEntries["cmp-1"] = true
			st.ExpandedEntries["cmp-1::raw"] = true
		}},
		{name: "wire-dark-narrow-collapsed", paneW: 351, dark: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newWireRenderHarness(t, tc.paneW, 1000, tc.dark, tc.locale, tc.mutate)
			writeWireInspectorPNG(t, tc.name, h.tt)
			texts := h.tt.Texts()
			joined := strings.Join(texts, "\n")
			for _, want := range []string{"gpt-6.2-astra", "Session init"} {
				if !strings.Contains(joined, want) {
					t.Fatalf("missing %q in rendered texts", want)
				}
			}
		})
	}
}

func TestWireInspectorRenderEdgeStates(t *testing.T) {
	if strings.TrimSpace(os.Getenv("KONG_RENDER_DIR")) == "" {
		t.Skip("set KONG_RENDER_DIR to render wire inspector snapshots")
	}
	cases := []struct {
		name    string
		paneW   int
		dark    bool
		locale  string
		mutate  func(st *SessionState)
		want    []string
		notWant []string
	}{
		{
			name:  "wire-light-wide-loading",
			paneW: 620,
			mutate: func(st *SessionState) {
				st.LoadedOnce = false
				st.Loading = true
			},
			want: []string{"Loading wire trace…"},
		},
		{
			name:  "wire-light-wide-retry-loading",
			paneW: 620,
			mutate: func(st *SessionState) {
				st.Snapshot.Turns = nil
				st.LoadedOnce = true
				st.Loading = true
			},
			want:    []string{"Loading wire trace…"},
			notWant: []string{"Send a message in this session to inspect raw protocol traffic."},
		},
		{
			name:  "wire-light-wide-empty",
			paneW: 620,
			mutate: func(st *SessionState) {
				st.Snapshot.Turns = nil
				st.LoadedOnce = true
			},
			want: []string{"Send a message in this session to inspect raw protocol traffic."},
		},
		{
			name:  "wire-light-wide-filtered-empty",
			paneW: 620,
			mutate: func(st *SessionState) {
				st.ModelFilter = "missing-model"
			},
			want: []string{"No wire entries match the current filter."},
		},
		{
			name:  "wire-light-wide-think-group",
			paneW: 620,
			mutate: func(st *SessionState) {
				entries := st.Snapshot.Turns[1].Entries[:0]
				for _, entry := range st.Snapshot.Turns[1].Entries {
					if entry.Kind != "tool_call" && entry.Kind != "tool_output" {
						entries = append(entries, entry)
					}
				}
				st.Snapshot.Turns[1].Entries = entries
				st.ExpandedTurns["t-1-turn-1"] = true
			},
			want: []string{"THINK", "1 thought"},
		},
		{
			name:  "wire-light-narrow-long-raw",
			paneW: 351,
			mutate: func(st *SessionState) {
				for i := range st.Snapshot.Turns[1].Entries {
					if st.Snapshot.Turns[1].Entries[i].ID == "th-1" {
						st.Snapshot.Turns[1].Entries[i].Content = "prefix " + strings.Repeat("x", 500)
					}
				}
				st.ExpandedTurns["t-1-turn-1"] = true
				st.ExpandedGroups["t-1-turn-1-grp-1"] = true
				st.ExpandedEntries["th-1"] = true
			},
			want: []string{"prefix xxxx"},
		},
		{
			name:  "wire-light-wide-truncated-copy",
			paneW: 620,
			mutate: func(st *SessionState) {
				for i := range st.Snapshot.Turns[1].Entries {
					entry := &st.Snapshot.Turns[1].Entries[i]
					if entry.ID == "a-1" {
						entry.Truncated = true
						entry.Content = "Preview only"
					}
				}
				st.ExpandedTurns["t-1-turn-1"] = true
				st.ExpandedEntries["a-1"] = true
			},
			want: []string{"Copy preview", "Preview only"},
		},
		{
			name:   "wire-light-zh-wide-raw",
			paneW:  620,
			locale: "zh-Hans",
			mutate: func(st *SessionState) {
				st.ExpandedTurns["t-1-turn-1"] = true
				st.ExpandedEntries["a-1"] = true
			},
			want: []string{"已压缩 196K → 48K", "输入 0 · 缓存 0 · 输出 4.2K", "复制原文"},
		},
		{
			name:  "wire-light-wide-error",
			paneW: 620,
			mutate: func(st *SessionState) {
				st.Snapshot.Turns = nil
				st.LoadErr = "connection reset by peer"
			},
			want: []string{"Couldn't refresh the wire trace.", "connection reset by peer", "Retry"},
		},
		{
			name:  "wire-light-wide-error-banner",
			paneW: 620,
			mutate: func(st *SessionState) {
				st.LoadErr = "connection reset by peer"
			},
			want: []string{"Couldn't refresh the wire trace.", "Session init", "Retry"},
		},
		{
			name:  "wire-light-wide-error-filtered-empty",
			paneW: 620,
			mutate: func(st *SessionState) {
				st.LoadErr = "connection reset by peer"
				st.ModelFilter = "missing-model"
			},
			want: []string{
				"Couldn't refresh the wire trace.",
				"connection reset by peer",
				"Retry",
				"No wire entries match the current filter.",
			},
		},
		{
			name:  "wire-light-wide-partial-pricing",
			paneW: 620,
			mutate: func(st *SessionState) {
				st.Snapshot.ModelStats[1].CostUSD = 0
				st.Snapshot.ModelStats[1].CostSource = "unpriced"
			},
			want: []string{"81% priced", "Actual excludes unpriced"},
		},
		{
			name:  "wire-light-wide-context-overflow",
			paneW: 620,
			mutate: func(st *SessionState) {
				st.Snapshot.CurrentTokens = 310_080
			},
			want: []string{"120%"},
		},
		{
			name:  "wire-light-narrow-error-filtered-empty",
			paneW: 351,
			mutate: func(st *SessionState) {
				st.LoadErr = "connection reset by peer"
				st.ModelFilter = "missing-model"
			},
			want: []string{"Couldn't refresh the wire trace.", "Retry", "No wire entries match the current filter."},
		},
		{
			name:  "wire-light-wide-turn-loading",
			paneW: 620,
			mutate: func(st *SessionState) {
				st.Snapshot.Turns[1].Entries = nil
				st.Snapshot.Turns[1].EntriesTrimmed = true
				st.ExpandedTurns["t-1-turn-1"] = true
				st.loadingTurns[1] = true
			},
			want: []string{"Loading turn detail…"},
		},
		{
			name:  "wire-light-wide-turn-error",
			paneW: 620,
			mutate: func(st *SessionState) {
				st.Snapshot.Turns[1].Entries = nil
				st.Snapshot.Turns[1].EntriesTrimmed = true
				st.ExpandedTurns["t-1-turn-1"] = true
				st.turnErrs[1] = "temporary failure"
			},
			want: []string{"Couldn't load this turn's wire entries.", "temporary failure", "Retry"},
		},
		{
			name:  "wire-light-narrow-turn-error",
			paneW: 351,
			mutate: func(st *SessionState) {
				st.Snapshot.Turns[1].Entries = nil
				st.Snapshot.Turns[1].EntriesTrimmed = true
				st.ExpandedTurns["t-1-turn-1"] = true
				st.turnErrs[1] = "temporary failure"
			},
			want: []string{"Couldn't load this turn's wire entries.", "temporary failure", "Retry"},
		},
		{
			name:  "wire-light-wide-turn-error-with-entries",
			paneW: 620,
			mutate: func(st *SessionState) {
				st.ExpandedTurns["t-1-turn-1"] = true
				st.turnErrs[1] = "temporary failure"
			},
			want: []string{"Couldn't load this turn's wire entries.", "temporary failure", "Retry", "USER"},
		},
		{
			name:  "wire-light-narrow-turn-error-with-entries",
			paneW: 351,
			mutate: func(st *SessionState) {
				st.ExpandedTurns["t-1-turn-1"] = true
				st.turnErrs[1] = "temporary failure"
			},
			want: []string{"Couldn't load this turn's wire entries.", "temporary failure", "Retry", "USER"},
		},
		{
			name:  "wire-light-narrow-model-chip",
			paneW: 351,
			mutate: func(st *SessionState) {
				st.ModelFilter = "auto/gpt-6.2-sol"
			},
			want: []string{"gpt-6.2-sol ×", "Compacted 196K"},
		},
		{
			name:  "wire-light-320-model-chip",
			paneW: 320,
			mutate: func(st *SessionState) {
				st.ModelFilter = "auto/gpt-6.2-sol"
				st.SortMode = "low_cache"
			},
			want: []string{"gpt-6.2-sol ×"},
		},
		{
			name:  "wire-dark-narrow-error",
			paneW: 351,
			dark:  true,
			mutate: func(st *SessionState) {
				st.Snapshot.Turns = nil
				st.LoadErr = "connection reset by peer"
			},
			want: []string{"Couldn't refresh the wire trace.", "Retry"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newWireRenderHarness(t, tc.paneW, 1000, tc.dark, tc.locale, tc.mutate)
			writeWireInspectorPNG(t, tc.name, h.tt)
			joined := strings.Join(h.tt.Texts(), "\n")
			for _, unwanted := range tc.notWant {
				if strings.Contains(joined, unwanted) {
					t.Fatalf("unexpected %q in rendered texts:\n%s", unwanted, joined)
				}
			}
			for _, want := range tc.want {
				if !strings.Contains(joined, want) {
					t.Fatalf("missing %q in rendered texts:\n%s", want, joined)
				}
			}
		})
	}
}
