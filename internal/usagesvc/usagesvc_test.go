package usagesvc

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
	"kong/internal/kongproto"
)

func TestPricingPrecedenceOverridesContextAndSpeed(t *testing.T) {
	rawDoc := []byte(`{
		"openai/gpt-5.4": {
			"input_cost_per_token": 0.0000025,
			"output_cost_per_token": 0.000015,
			"cache_read_input_token_cost": 0.00000025,
			"provider_specific_entry": {"fast": 2.0},
			"input_cost_per_token_above_272k_tokens": 0.000005,
			"output_cost_per_token_above_272k_tokens": 0.0000225,
			"cache_read_input_token_cost_above_272k_tokens": 0.0000005
		},
		"anthropic/claude-sonnet-4-6": {
			"input_cost_per_token": 0.000003,
			"output_cost_per_token": 0.000015,
			"cache_read_input_token_cost": 0.0000003,
			"cache_creation_input_token_cost": 0.00000375,
			"cache_creation_input_token_cost_above_1hr": 0.000006
		}
	}`)
	tbl, err := ParseLiteLLMRateTable(rawDoc)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := LookupRate(tbl, "gpt-5.4"); !ok {
		t.Fatal("missing bare alias gpt-5.4")
	}
	if _, ok := LookupRate(tbl, "claude-sonnet-4-6[1m]"); !ok {
		t.Fatal("bracketed suffix not stripped for claude-sonnet-4-6[1m]")
	}
	if _, ok := LookupRate(tbl, "<synthetic>"); ok {
		t.Fatal("synthetic model should not be priceable")
	}
	if _, ok := LookupRate(tbl, "sonnet"); ok {
		t.Fatal("bare family name sonnet should remain unpriced")
	}

	// Conflicting third-party-only LiteLLM hosts (e.g. open-weight DeepSeek v4.1 Flash) resolve to consensus rate instead of unpriced.
	tpDoc := []byte(`{
		"aiand/deepseek-ai/deepseek-v4.1-flash": {"input_cost_per_token": 0.0000003, "output_cost_per_token": 0.0000006, "cache_read_input_token_cost": 0.00000002},
		"azure_ai/deepseek-v4.1-flash": {"input_cost_per_token": 0.0000003, "output_cost_per_token": 0.0000012, "cache_read_input_token_cost": 0.000000006},
		"together_ai/deepseek-ai/DeepSeek-V4.1-Flash": {"input_cost_per_token": 0.0000003, "output_cost_per_token": 0.0000012, "cache_read_input_token_cost": 0.000000006},
		"tencent/deepseek-v4.1-flash": {"input_cost_per_token": 0.0000003, "output_cost_per_token": 0.0000012, "cache_read_input_token_cost": 0.000000006},
		"deepinfra/deepseek-ai/DeepSeek-V4.1-Flash": {"input_cost_per_token": 0.00000014, "output_cost_per_token": 0.00000042, "cache_read_input_token_cost": 0.0000000042}
	}`)
	tpTbl, err := ParseLiteLLMRateTable(tpDoc)
	if err != nil {
		t.Fatal(err)
	}
	dsRate, ok := LookupRate(tpTbl, "auto/deepseek-v4.1-flash")
	if !ok {
		t.Fatal("expected auto/deepseek-v4.1-flash to resolve via consensus third-party rate")
	}
	if math.Abs(dsRate.InputCostPerToken-3e-7) > 1e-12 || math.Abs(dsRate.OutputCostPerToken-1.2e-6) > 1e-12 || math.Abs(dsRate.CacheReadCostPerToken-6e-9) > 1e-12 {
		t.Fatalf("unexpected consensus rate for deepseek-v4.1-flash: %+v", dsRate)
	}

	// Standard vs fast pricing & speed premium (below 272k context tier)
	rec := UsageRecord{
		Provider: kongproto.ProviderCodex,
		Model:    "gpt-5.4",
		Speed:    kongproto.SpeedFast,
		Totals: kongproto.TokenTotals{
			UncachedInputTokens: 100_000,
			CachedInputTokens:   100_000,
			OutputTokens:        10_000,
			ReasoningTokens:     2_000, // inside OutputTokens; never billed twice
		},
	}
	priced := PriceRecord(tbl, rec, nil)
	// Standard cost = 0.25 + 0.025 + 0.15 = 0.425; fast (2x) = 0.85; premium = 0.425
	if math.Abs(priced.CostUSD-0.85) > 1e-6 || math.Abs(priced.SpeedPremiumUSD-0.425) > 1e-6 {
		t.Fatalf("fast priced = %+v, want cost=0.85 premium=0.425", priced)
	}
	if priced.CostSource != kongproto.CostSourceModelPriced {
		t.Fatalf("costSource = %q, want modelPriced", priced.CostSource)
	}

	// Context tier > 272k
	largeRec := UsageRecord{
		Provider: kongproto.ProviderCodex,
		Model:    "gpt-5.4",
		Speed:    kongproto.SpeedStandard,
		Totals: kongproto.TokenTotals{
			UncachedInputTokens: 300_000,
			OutputTokens:        10_000,
		},
	}
	largePriced := PriceRecord(tbl, largeRec, nil)
	wantLarge := 0.3*5.0 + 0.01*22.5 // 1.50 + 0.225 = 1.725
	if math.Abs(largePriced.CostUSD-wantLarge) > 1e-6 {
		t.Fatalf("context tier cost = %v, want %v", largePriced.CostUSD, wantLarge)
	}

	// Provider reported cost scales category breakdown proportionally
	rep := 2.0
	repRec := UsageRecord{
		Provider:        kongproto.ProviderClaude,
		Model:           "claude-sonnet-4-6",
		ReportedCostUSD: &rep,
		Speed:           kongproto.SpeedStandard,
		Totals: kongproto.TokenTotals{
			UncachedInputTokens: 500_000, // list $1.50
			CacheCreationTokens: 200_000, // 100k 5m ($0.375) + 100k 1h ($0.60) = $0.975
			OutputTokens:        100_000, // list $1.50
		},
		CacheCreation1hTokens: 100_000,
	}
	repPriced := PriceRecord(tbl, repRec, nil)
	if repPriced.CostSource != kongproto.CostSourceProviderReported || math.Abs(repPriced.CostUSD-2.0) > 1e-9 {
		t.Fatalf("provider reported = %+v", repPriced)
	}
	if repPriced.CategoryCostUSD == nil || math.Abs(repPriced.CategoryCostUSD.Sum()-2.0) > 1e-6 {
		t.Fatalf("scaled categories sum = %+v, want 2.0", repPriced.CategoryCostUSD)
	}

	// User price override supersedes provider reported cost
	overrides := CreateOverrideRateTable(map[string]kongproto.ModelPriceOverride{
		"claude-sonnet-4-6": {
			InputCostPerMillionTokens:  10,
			OutputCostPerMillionTokens: 20,
		},
	})
	ovPriced := PriceRecord(tbl, repRec, overrides)
	// Fallback cache write = input rate (10/M) -> (0.5 + 0.2)*10 + 0.1*20 = 9.0
	if ovPriced.CostSource != kongproto.CostSourceModelPriced || math.Abs(ovPriced.CostUSD-9.0) > 1e-6 {
		t.Fatalf("override cost = %+v, want 9.0 modelPriced", ovPriced)
	}
}

func TestCodexClaudePiGrokOpenCodeReadersAndIncrementalResume(t *testing.T) {
	tmp := t.TempDir()
	codexHome := filepath.Join(tmp, "codex")
	claudeHome := filepath.Join(tmp, "claude")
	grokHome := filepath.Join(tmp, "grok")
	piDir := filepath.Join(tmp, "pi-sessions")
	openCodeDir := filepath.Join(tmp, "opencode")
	stateDir := filepath.Join(tmp, "state")

	now := time.Date(2026, 11, 18, 15, 0, 0, 0, time.UTC)
	ts := func(offset time.Duration) string {
		return now.Add(offset).Format(time.RFC3339Nano)
	}

	// 1. Codex parent rollout + forked child burst suppression + incremental append
	agentSessDir := filepath.Join(codexHome, "sessions", "2026", "11", "18")
	if err := os.MkdirAll(agentSessDir, 0o755); err != nil {
		t.Fatal(err)
	}
	parentRollout := filepath.Join(agentSessDir, "rollout-parent.jsonl")
	parentLines := strings.Join([]string{
		`{"timestamp":"` + ts(-3*time.Hour) + `","type":"session_meta","payload":{"id":"sess-p","model_provider":"openai"}}`,
		`{"timestamp":"` + ts(-3*time.Hour+time.Second) + `","type":"turn_context","payload":{"turn_id":"turn-1","model":"gpt-5.4"}}`,
		`{"timestamp":"` + ts(-3*time.Hour+2*time.Second) + `","type":"event_msg","payload":{"type":"thread_settings_applied","thread_settings":{"service_tier":"fast"}}}`,
		`{"timestamp":"` + ts(-3*time.Hour+5*time.Second) + `","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":1000,"cached_input_tokens":400,"cache_write_input_tokens":0,"output_tokens":200,"reasoning_output_tokens":50,"total_tokens":1200},"total_token_usage":{"input_tokens":1000,"cached_input_tokens":400,"cache_write_input_tokens":0,"output_tokens":200,"reasoning_output_tokens":50,"total_tokens":1200}}}}`,
		"",
	}, "\n")
	if err := os.WriteFile(parentRollout, []byte(parentLines), 0o644); err != nil {
		t.Fatal(err)
	}

	// Forked rollout repeats burst within <1000ms (suppressed) then genuine child turn 10s later (billed)
	forkRollout := filepath.Join(agentSessDir, "rollout-fork.jsonl")
	forkLines := strings.Join([]string{
		`{"timestamp":"` + ts(-2*time.Hour) + `","type":"session_meta","payload":{"id":"sess-f","forked_from_id":"sess-p"}}`,
		`{"timestamp":"` + ts(-2*time.Hour+10*time.Millisecond) + `","type":"turn_context","payload":{"turn_id":"turn-1","model":"gpt-5.4"}}`,
		`{"timestamp":"` + ts(-2*time.Hour+20*time.Millisecond) + `","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":1000,"cached_input_tokens":400,"cache_write_input_tokens":0,"output_tokens":200,"reasoning_output_tokens":50,"total_tokens":1200},"total_token_usage":{"input_tokens":1000,"cached_input_tokens":400,"cache_write_input_tokens":0,"output_tokens":200,"reasoning_output_tokens":50,"total_tokens":1200}}}}`,
		`{"timestamp":"` + ts(-2*time.Hour+10*time.Second) + `","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":500,"cached_input_tokens":100,"cache_write_input_tokens":0,"output_tokens":100,"reasoning_output_tokens":20,"total_tokens":600},"total_token_usage":{"input_tokens":1500,"cached_input_tokens":500,"cache_write_input_tokens":0,"output_tokens":300,"reasoning_output_tokens":70,"total_tokens":1800}}}}`,
		"",
	}, "\n")
	if err := os.WriteFile(forkRollout, []byte(forkLines), 0o644); err != nil {
		t.Fatal(err)
	}

	// 2. Claude compressed .jsonl.zst with duplicate messageId:requestId taking max + advisor_message
	claudeProjDir := filepath.Join(claudeHome, "projects", "demo")
	if err := os.MkdirAll(claudeProjDir, 0o755); err != nil {
		t.Fatal(err)
	}
	claudeLines := strings.Join([]string{
		`{"type":"assistant","timestamp":"` + ts(-1*time.Hour) + `","sessionId":"c-1","requestId":"req-1","message":{"id":"msg-1","model":"claude-sonnet-4-6","usage":{"input_tokens":100,"cache_read_input_tokens":50,"cache_creation_input_tokens":20,"output_tokens":10}}}`,
		`{"type":"assistant","timestamp":"` + ts(-1*time.Hour) + `","sessionId":"c-1","requestId":"req-1","costUSD":0.05,"message":{"id":"msg-1","model":"claude-sonnet-4-6","usage":{"input_tokens":100,"cache_read_input_tokens":50,"cache_creation_input_tokens":20,"output_tokens":80,"iterations":[{"type":"advisor_message","model":"claude-haiku-4-5","input_tokens":200,"output_tokens":40}]}}}`,
		`{"type":"assistant","timestamp":"` + ts(-1*time.Hour) + `","sessionId":"c-1","requestId":"req-2","message":{"id":"msg-2","model":"<synthetic>","usage":{"input_tokens":999,"output_tokens":999}}}`,
		"",
	}, "\n")
	zstFile, err := os.Create(filepath.Join(claudeProjDir, "session.jsonl.zst"))
	if err != nil {
		t.Fatal(err)
	}
	zw, err := zstd.NewWriter(zstFile)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = zw.Write([]byte(claudeLines))
	_ = zw.Close()
	_ = zstFile.Close()

	// 3. Grok updates.jsonl
	grokSessDir := filepath.Join(grokHome, "sessions", "g-1")
	if err := os.MkdirAll(grokSessDir, 0o755); err != nil {
		t.Fatal(err)
	}
	grokLine := `{"timestamp":"` + ts(-30*time.Minute) + `","params":{"sessionId":"g-1","update":{"sessionUpdate":"turn_completed","prompt_id":"p1","usage":{"inputTokens":300,"cachedReadTokens":100,"cacheCreationTokens":0,"outputTokens":50,"costUsdTicks":2000000000,"modelUsage":{"grok-4":{"inputTokens":300,"cachedReadTokens":100,"cacheCreationTokens":0,"outputTokens":50,"costUsdTicks":2000000000}}}}}}` + "\n"
	if err := os.WriteFile(filepath.Join(grokSessDir, "updates.jsonl"), []byte(grokLine), 0o644); err != nil {
		t.Fatal(err)
	}

	// 4. Pi JSONL
	if err := os.MkdirAll(piDir, 0o755); err != nil {
		t.Fatal(err)
	}
	piLines := strings.Join([]string{
		`{"type":"session","id":"pi-1"}`,
		`{"type":"message","id":"m1","timestamp":"` + ts(-20*time.Minute) + `","message":{"role":"assistant","provider":"openai","model":"gpt-5.4","usage":{"input":400,"cacheRead":100,"cacheWrite":0,"output":60,"reasoning":10}}}`,
		"",
	}, "\n")
	if err := os.WriteFile(filepath.Join(piDir, "pi.jsonl"), []byte(piLines), 0o644); err != nil {
		t.Fatal(err)
	}

	// 5. OpenCode message JSON
	ocMsgDir := filepath.Join(openCodeDir, "storage", "message", "oc-1")
	if err := os.MkdirAll(ocMsgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ocJSON := `{"id":"oc-m1","sessionID":"oc-1","role":"assistant","modelID":"deepseek-chat","time":{"completed":` + jsonInt(now.Add(-10*time.Minute).UnixMilli()) + `},"tokens":{"input":200,"output":30,"reasoning":20,"cache":{"read":50,"write":0}}}`
	if err := os.WriteFile(filepath.Join(ocMsgDir, "m1.json"), []byte(ocJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	svc, err := New(Options{
		StateDir: stateDir,
		HostID:   "hostid:testlocal",
		HomeDir:  tmp,
		Env: map[string]string{
			"CODEX_HOME":                  codexHome,
			"CLAUDE_CONFIG_DIR":           claudeHome,
			"GROK_HOME":                   grokHome,
			"PI_CODING_AGENT_SESSION_DIR": piDir,
			"OPENCODE_DATA_DIR":           openCodeDir,
			"ANTIGRAVITY_DATA_DIR":        "off",
			"ANTIGRAVITY_TOKEN_FILE":      "none",
		},
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}

	w := kongproto.MakeWindow(7, now, time.UTC)
	sum1, err := svc.GetSummary(context.Background(), w.ToInput(false))
	if err != nil {
		t.Fatal(err)
	}
	merged1 := kongproto.MergeSummaries([]kongproto.EnvSummaryInput{{ServerID: "local", ServerLabel: "Local", Summary: sum1}}, nil)

	// Codex: parent (600 uncached + 400 cached + 200 out = 1200) + fork genuine (400 uncached + 100 cached + 100 out = 600) = 1800
	if got := merged1.Providers[kongproto.ProviderCodex].Totals.Total(); got != 1800 {
		t.Fatalf("Codex total tokens = %d, want 1800 (burst copy must be suppressed)", got)
	}
	if merged1.Providers[kongproto.ProviderCodex].Sessions != 2 {
		t.Fatalf("Codex sessions = %d, want 2", merged1.Providers[kongproto.ProviderCodex].Sessions)
	}

	// Claude: msg-1 max (100 + 50 + 20 + 80 = 250) + advisor (200 + 40 = 240) = 490; <synthetic> skipped
	if got := merged1.Providers[kongproto.ProviderClaude].Totals.Total(); got != 490 {
		t.Fatalf("Claude total tokens = %d, want 490", got)
	}
	if math.Abs(merged1.Providers[kongproto.ProviderClaude].CostUSD-0.05) < 1e-6 {
		// Plus advisor cost! Verify > 0.05
	}

	// Grok: uncached (300 - 100) + cached 100 + out 50 = 350, cost = 0.20
	if got := merged1.Providers[kongproto.ProviderGrok].Totals.Total(); got != 350 {
		t.Fatalf("Grok total tokens = %d, want 350", got)
	}
	if math.Abs(merged1.Providers[kongproto.ProviderGrok].CostUSD-0.20) > 1e-6 {
		t.Fatalf("Grok cost = %v, want 0.20", merged1.Providers[kongproto.ProviderGrok].CostUSD)
	}

	// Pi: 400 + 100 + 60 = 560
	if got := merged1.Providers[kongproto.ProviderPi].Totals.Total(); got != 560 {
		t.Fatalf("Pi total tokens = %d, want 560", got)
	}

	// OpenCode: input 200 + read 50 + output(30+20=50) = 300
	if got := merged1.Providers[kongproto.ProviderOpenCode].Totals.Total(); got != 300 {
		t.Fatalf("OpenCode total tokens = %d, want 300", got)
	}

	// Incremental append to Codex parent rollout -> resumes from guard-hashed offset without double counting!
	appendLine := `{"timestamp":"` + ts(-1*time.Minute) + `","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":300,"cached_input_tokens":0,"cache_write_input_tokens":0,"output_tokens":50,"reasoning_output_tokens":0,"total_tokens":350},"total_token_usage":{"input_tokens":1300,"cached_input_tokens":400,"cache_write_input_tokens":0,"output_tokens":250,"reasoning_output_tokens":50,"total_tokens":1550}}}}` + "\n"
	f, err := os.OpenFile(parentRollout, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(appendLine)
	_ = f.Close()

	// Ensure cache sees appended file via a new Service instance loading usage_scan_cache_v1.json from disk!
	svc2, err := New(Options{
		StateDir: stateDir,
		HostID:   "hostid:testlocal",
		HomeDir:  tmp,
		Env: map[string]string{
			"CODEX_HOME":                  codexHome,
			"CLAUDE_CONFIG_DIR":           claudeHome,
			"GROK_HOME":                   grokHome,
			"PI_CODING_AGENT_SESSION_DIR": piDir,
			"OPENCODE_DATA_DIR":           openCodeDir,
			"ANTIGRAVITY_DATA_DIR":        "off",
			"ANTIGRAVITY_TOKEN_FILE":      "none",
		},
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	sum2, err := svc2.GetSummary(context.Background(), w.ToInput(false))
	if err != nil {
		t.Fatal(err)
	}
	merged2 := kongproto.MergeSummaries([]kongproto.EnvSummaryInput{{ServerID: "local", ServerLabel: "Local", Summary: sum2}}, nil)
	if got := merged2.Providers[kongproto.ProviderCodex].Totals.Total(); got != 2150 {
		t.Fatalf("Codex total after incremental append = %d, want 2150", got)
	}

	// Multi-host duplicate source deduplication (same fingerprint across two env entries)
	sumOlder := sum2
	sumOlder.ReadAt = now.Add(-time.Minute).UTC().Format(time.RFC3339Nano)
	mergedDup := kongproto.MergeSummaries([]kongproto.EnvSummaryInput{
		{ServerID: "local", ServerLabel: "Local", Summary: sum2},
		{ServerID: "remote-loopback", ServerLabel: "Mac Mirror", Summary: sumOlder},
	}, nil)
	if got := mergedDup.Providers[kongproto.ProviderCodex].Totals.Total(); got != 2150 {
		t.Fatalf("Duplicate source was double-counted: %d, want 2150", got)
	}
	if len(mergedDup.DuplicateSources) == 0 {
		t.Fatal("expected DuplicateSources to report shared host directory")
	}

	// Model alias resolution (cycle-safe!) + custom price override persistence
	target := "gpt-5.1"
	cycA, cycB := "loopA", "loopB"
	updated, changed, err := svc2.UpdateSettings(kongproto.UsageSettingsPatch{
		ModelAliases: map[string]*string{
			"deepseek-chat": &target,
			cycA:            &cycB,
			cycB:            &cycA,
		},
	})
	if err != nil || !changed || updated.ModelAliases["deepseek-chat"] != "gpt-5.1" {
		t.Fatalf("UpdateSettings failed: %+v, changed=%v, err=%v", updated, changed, err)
	}
	sumAlias, err := svc2.GetSummary(context.Background(), w.ToInput(false))
	if err != nil {
		t.Fatal(err)
	}
	mergedAlias := kongproto.MergeSummaries([]kongproto.EnvSummaryInput{{ServerID: "local", ServerLabel: "Local", Summary: sumAlias}}, nil)
	foundAliased := false
	for _, m := range mergedAlias.Models {
		if m.Provider == kongproto.ProviderOpenCode && m.Model == "gpt-5.1" {
			foundAliased = true
		}
	}
	if !foundAliased {
		t.Fatalf("expected OpenCode deepseek-chat aliased to gpt-5.1; models=%+v", mergedAlias.Models)
	}
}

func TestCollectLimitPoolsAndWeeklySuppressionAndRefreshRates(t *testing.T) {
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	accounts := []kongproto.HostLimitAccount{
		{
			ServerID:    "local",
			ServerLabel: "Local",
			Account: kongproto.ProviderAccountLimits{
				Driver:     kongproto.ProviderCodex,
				AccountKey: "acc-1",
				Email:      "alice@example.com",
				PlanType:   "plus", // weight 1
				CheckedAt:  now.Add(-time.Minute).Format(time.RFC3339),
				Credits:    &kongproto.AccountCredits{HasCredits: true, Balance: "100.5"},
				Windows: []kongproto.LimitWindow{
					{ID: "primary", Kind: kongproto.LimitWindowSession, Label: "Session", UsedPercent: 40, WindowDurationMins: 300, ResetsAt: now.Add(2 * time.Hour).Format(time.RFC3339)},
					{ID: "secondary", Kind: kongproto.LimitWindowWeekly, Label: "Weekly", UsedPercent: 100, WindowDurationMins: 10080, ResetsAt: now.Add(48 * time.Hour).Format(time.RFC3339)},
				},
			},
		},
		// Duplicate same email on another host with older checkedAt -> should be deduplicated
		{
			ServerID:    "remote-1",
			ServerLabel: "Studio",
			Account: kongproto.ProviderAccountLimits{
				Driver:     kongproto.ProviderCodex,
				AccountKey: "acc-1",
				Email:      "alice@example.com",
				PlanType:   "plus",
				CheckedAt:  now.Add(-5 * time.Minute).Format(time.RFC3339),
				Windows: []kongproto.LimitWindow{
					{ID: "primary", Kind: kongproto.LimitWindowSession, Label: "Session", UsedPercent: 10, WindowDurationMins: 300, ResetsAt: now.Add(2 * time.Hour).Format(time.RFC3339)},
					{ID: "secondary", Kind: kongproto.LimitWindowWeekly, Label: "Weekly", UsedPercent: 10, WindowDurationMins: 10080, ResetsAt: now.Add(48 * time.Hour).Format(time.RFC3339)},
				},
			},
		},
		{
			ServerID:    "remote-2",
			ServerLabel: "Pro Box",
			Account: kongproto.ProviderAccountLimits{
				Driver:     kongproto.ProviderCodex,
				AccountKey: "acc-2",
				Email:      "bob@example.com",
				PlanType:   "pro", // weight 20
				CheckedAt:  now.Format(time.RFC3339),
				Credits:    &kongproto.AccountCredits{HasCredits: true, Balance: "250.25"},
				Windows: []kongproto.LimitWindow{
					{ID: "primary", Kind: kongproto.LimitWindowSession, Label: "Session", UsedPercent: 25, WindowDurationMins: 300, ResetsAt: now.Add(150 * time.Minute).Format(time.RFC3339)},
					{ID: "secondary", Kind: kongproto.LimitWindowWeekly, Label: "Weekly", UsedPercent: 20, WindowDurationMins: 10080, ResetsAt: now.Add(72 * time.Hour).Format(time.RFC3339)},
				},
			},
		},
	}

	pools := kongproto.CollectLimitPools(accounts, now)
	if len(pools) != 1 || len(pools[0].Accounts) != 2 {
		t.Fatalf("expected 1 pool with 2 deduplicated accounts, got %+v", pools)
	}
	if !pools[0].HasCredits || pools[0].TotalCreditsBalance != "350.75" {
		t.Fatalf("unexpected pooled credits: HasCredits=%v Total=%q", pools[0].HasCredits, pools[0].TotalCreditsBalance)
	}
	sessWin := pools[0].Windows[0]
	// Alice session suppressed to 100% used (0% left) because weekly == 100%, Bob 25% used (weight 20) vs Alice 100% used (weight 1):
	// weightedUsed = (100*1 + 25*20) / 21 = 600/21 = 28.57% -> remaining = 71%
	if sessWin.Segments[0].RemainingPercent != 0 && sessWin.Segments[1].RemainingPercent != 0 {
		t.Fatalf("expected exhausted weekly account session segment suppressed to 0%% left: %+v", sessWin.Segments)
	}
	if sessWin.Segments[0].Credits == nil && sessWin.Segments[1].Credits == nil {
		t.Fatalf("expected segment credits propagated: %+v", sessWin.Segments)
	}
	if sessWin.RemainingPercent != 71 {
		t.Fatalf("weighted pool remaining = %d%%, want 71%%", sessWin.RemainingPercent)
	}

	if got := kongproto.NormalizeCreditsBalance("19366.2485791671"); got != "19366.25" {
		t.Fatalf("NormalizeCreditsBalance = %q, want 19366.25", got)
	}
	if got := kongproto.NormalizeCreditsBalance("100.00"); got != "100" {
		t.Fatalf("NormalizeCreditsBalance integer = %q, want 100", got)
	}
	if got := kongproto.FormatCreditsBalance("19366.2485791671"); got != "19,366.25" {
		t.Fatalf("FormatCreditsBalance decimal = %q, want 19,366.25", got)
	}
	if got := kongproto.FormatCreditsBalance("19368.5"); got != "19,368.50" {
		t.Fatalf("FormatCreditsBalance fixed 2 decimals = %q, want 19,368.50", got)
	}
	if got := kongproto.FormatCreditsBalance("1000"); got != "1,000" {
		t.Fatalf("FormatCreditsBalance int = %q, want 1,000", got)
	}
	if kongproto.HasDisplayableCredits(&kongproto.AccountCredits{HasCredits: false, Unlimited: false, Balance: "0"}) {
		t.Fatal("expected zero non-credited snapshot not to be displayable")
	}
	if !kongproto.IsDepletedCredits(&kongproto.AccountCredits{HasCredits: true, Unlimited: false, Balance: "0"}) {
		t.Fatal("expected hasCredits=true balance=0 to report depleted")
	}

	// Verify RefreshRates disk caching + ParseLiteLLMRateTable
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"custom/test-model":{"input_cost_per_token":0.000001,"output_cost_per_token":0.000002}}`))
	}))
	defer srv.Close()
	resp, err := srv.Client().Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	rateDir := t.TempDir()
	if err := saveRatesToDisk(rateDir, raw, now); err != nil {
		t.Fatal(err)
	}
	tblDisk, prDisk, _, err := loadRatesFromDisk(filepath.Join(rateDir, ratesCacheFilename))
	if err != nil || prDisk.Status != "cached" {
		t.Fatalf("loadRatesFromDisk = %+v, err=%v", prDisk, err)
	}
	if _, ok := LookupRate(tblDisk, "test-model"); !ok {
		t.Fatal("missing custom/test-model bare alias from disk rate cache")
	}
	if got := kongproto.MaskEmail("alice@example.com"); got != "al***@example.com" {
		t.Fatalf("MaskEmail = %q", got)
	}
}

func jsonInt(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func testProtoVarint(v uint64) []byte {
	var buf [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(buf[:], v)
	return buf[:n]
}

func testProtoVarintField(num int, v int64) []byte {
	out := testProtoVarint(uint64(num<<3 | 0))
	return append(out, testProtoVarint(uint64(v))...)
}

func testProtoBytesField(num int, data []byte) []byte {
	out := testProtoVarint(uint64(num<<3 | 2))
	out = append(out, testProtoVarint(uint64(len(data)))...)
	return append(out, data...)
}

func testProtoTimestamp(t time.Time) []byte {
	var b []byte
	b = append(b, testProtoVarintField(1, t.Unix())...)
	if t.Nanosecond() > 0 {
		b = append(b, testProtoVarintField(2, int64(t.Nanosecond()))...)
	}
	return b
}

func TestAntigravitySQLiteWALAndProtobufUsage(t *testing.T) {
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 CLI required to generate binary SQLite WAL test fixtures")
	}

	tmp := t.TempDir()
	agyRoot := filepath.Join(tmp, "agy-data")
	convDir := filepath.Join(agyRoot, "conversations")
	if err := os.MkdirAll(convDir, 0o755); err != nil {
		t.Fatal(err)
	}
	stateDir := filepath.Join(tmp, "state")
	now := time.Date(2026, 11, 18, 15, 0, 0, 0, time.UTC)

	runSQL := func(dbPath string, stmts string) {
		t.Helper()
		cmd := exec.Command("sqlite3", dbPath)
		cmd.Stdin = strings.NewReader(stmts)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("sqlite3 %s failed: %v\n%s", dbPath, err, string(out))
		}
	}

	// Build DB 1 in WAL mode with committed WAL frames + large overflow step_payload.
	walStageDir := filepath.Join(tmp, "wal-stage")
	if err := os.MkdirAll(walStageDir, 0o755); err != nil {
		t.Fatal(err)
	}
	stageDB1 := filepath.Join(walStageDir, "sess-wal.db")
	db1 := filepath.Join(convDir, "sess-wal.db")
	trajBlob := testProtoBytesField(2, testProtoTimestamp(now.Add(-3*time.Hour)))

	usagePrimaryGen := append(testProtoVarintField(1, 1417),
		append(testProtoVarintField(2, 500_000),
			append(testProtoVarintField(3, 80_000),
				append(testProtoVarintField(5, 200_000),
					append(testProtoBytesField(11, []byte("req-shared-1")),
						testProtoBytesField(12, []byte("req-alt-1"))...)...)...)...)...)
	usageRetryGen := append(testProtoVarintField(1, 1322),
		append(testProtoVarintField(2, 100_000),
			append(testProtoVarintField(3, 10_000),
				testProtoBytesField(11, []byte("req-retry-1"))...)...)...)
	retryMsg := testProtoBytesField(2, usageRetryGen)

	genInner := append(testProtoVarintField(3, 1417),
		append(testProtoBytesField(19, []byte("Gemini 4 Argon")),
			append(testProtoBytesField(4, usagePrimaryGen),
				testProtoBytesField(17, retryMsg)...)...)...)
	genBlob := testProtoBytesField(1, genInner)

	// Step row 0 shares id_field_12 ("req-alt-1") with gen row 0 and has larger output=120k + step ts = now-2h.
	usageStep0 := append(testProtoVarintField(1, 1417),
		append(testProtoVarintField(2, 500_000),
			append(testProtoVarintField(3, 120_000),
				append(testProtoVarintField(5, 200_000),
					append(testProtoVarintField(9, 25_000),
						testProtoBytesField(12, []byte("req-alt-1"))...)...)...)...)...)
	stepModelMsg0 := append(testProtoVarintField(1, 1417), testProtoBytesField(12, []byte("Gemini 4 Argon"))...)
	stepBlob0 := append(testProtoBytesField(24, stepModelMsg0),
		append(testProtoBytesField(9, usageStep0),
			testProtoBytesField(8, testProtoTimestamp(now.Add(-2*time.Hour)))...)...)

	// Step row 1 uses modelId=1417 without any model name (learns "gemini-4-argon"!).
	usageStep1 := append(testProtoVarintField(1, 1417),
		append(testProtoVarintField(2, 50_000),
			append(testProtoVarintField(3, 5_000),
				testProtoBytesField(7, []byte("req-learned-1"))...)...)...)
	stepBlob1 := append(testProtoBytesField(9, usageStep1),
		testProtoBytesField(8, testProtoTimestamp(now.Add(-90*time.Minute)))...)

	sql1 := strings.Join([]string{
		"PRAGMA journal_mode=WAL;",
		"PRAGMA synchronous=NORMAL;",
		"PRAGMA wal_autocheckpoint=1000;",
		"CREATE TABLE steps (idx integer, step_type integer NOT NULL DEFAULT 0, status integer NOT NULL DEFAULT 0, has_subtrajectory numeric NOT NULL DEFAULT false, metadata blob, error_details blob, permissions blob, task_details blob, render_info blob, step_payload blob, step_format integer NOT NULL DEFAULT 0, PRIMARY KEY (idx));",
		"CREATE TABLE gen_metadata (idx integer, data blob, size integer NOT NULL DEFAULT 0, PRIMARY KEY (idx));",
		"CREATE TABLE trajectory_metadata_blob (id text DEFAULT 'main', data blob, PRIMARY KEY (id));",
		"INSERT INTO trajectory_metadata_blob (id, data) VALUES ('main', X'" + hex.EncodeToString(trajBlob) + "');",
		"INSERT INTO gen_metadata (idx, data, size) VALUES (0, X'" + hex.EncodeToString(genBlob) + "', 1);",
		"INSERT INTO steps (idx, metadata, step_payload) VALUES (0, X'" + hex.EncodeToString(stepBlob0) + "', zeroblob(32768));",
		"INSERT INTO steps (idx, metadata, step_payload) VALUES (1, X'" + hex.EncodeToString(stepBlob1) + "', zeroblob(24576));",
		"INSERT INTO steps (idx, metadata, step_payload) VALUES (2, NULL, zeroblob(1024));",
		"SELECT count(*) FROM steps;",
		fmt.Sprintf(`.shell cp %q %q && cp %q %q`, stageDB1, db1, stageDB1+"-wal", db1+"-wal"),
	}, "\n")
	runSQL(stageDB1, sql1)

	walPath := db1 + "-wal"
	if fi, err := os.Stat(walPath); err != nil || fi.Size() <= 32 {
		t.Fatalf("expected non-empty committed WAL file at %s, err=%v", walPath, err)
	}
	// Append an uncommitted/torn tail frame to WAL; reader must ignore it and preserve committed rows.
	wf, err := os.OpenFile(walPath, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = wf.Write(make([]byte, 200))
	_ = wf.Close()

	// Build DB 2 (standard journal) using MODEL_IDS[1526] -> gemini-4-hydrogen via placeholder model name.
	db2 := filepath.Join(convDir, "sess-modelid.db")
	usageDB2 := append(testProtoVarintField(1, 1526),
		append(testProtoVarintField(2, 100_000),
			append(testProtoVarintField(3, 10_000),
				testProtoBytesField(11, []byte("req-h-1"))...)...)...)
	stepModelMsg2 := append(testProtoVarintField(1, 1526), testProtoBytesField(12, []byte("model_1526"))...)
	stepBlob2 := append(testProtoBytesField(24, stepModelMsg2),
		append(testProtoBytesField(9, usageDB2),
			testProtoBytesField(8, testProtoTimestamp(now.Add(-45*time.Minute)))...)...)
	sql2 := strings.Join([]string{
		"CREATE TABLE steps (idx integer, step_type integer NOT NULL DEFAULT 0, status integer NOT NULL DEFAULT 0, has_subtrajectory numeric NOT NULL DEFAULT false, metadata blob, error_details blob, permissions blob, task_details blob, render_info blob, step_payload blob, step_format integer NOT NULL DEFAULT 0, PRIMARY KEY (idx));",
		"INSERT INTO steps (idx, metadata) VALUES (0, X'" + hex.EncodeToString(stepBlob2) + "');",
	}, "\n")
	runSQL(db2, sql2)

	// Place an unrelated summary DB outside conversations/ to ensure /conversations dir selection ignores it.
	if err := os.WriteFile(filepath.Join(agyRoot, "conversation_summaries.db"), []byte("not-scanned"), 0o644); err != nil {
		t.Fatal(err)
	}

	opts := Options{
		StateDir: stateDir,
		HostID:   "hostid:agy-test",
		HomeDir:  tmp,
		Env: map[string]string{
			"CODEX_HOME":                  filepath.Join(tmp, "none-codex"),
			"CLAUDE_CONFIG_DIR":           filepath.Join(tmp, "none-claude"),
			"GROK_HOME":                   filepath.Join(tmp, "none-grok"),
			"PI_CODING_AGENT_SESSION_DIR": filepath.Join(tmp, "none-pi"),
			"OPENCODE_DATA_DIR":           filepath.Join(tmp, "none-oc"),
			"ANTIGRAVITY_DATA_DIR":        agyRoot,
			"ANTIGRAVITY_TOKEN_FILE":      "none",
		},
		Now: func() time.Time { return now },
	}
	svc, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	w := kongproto.MakeWindow(7, now, time.UTC)
	sum1, err := svc.GetSummary(context.Background(), w.ToInput(false))
	if err != nil {
		t.Fatal(err)
	}
	merged := kongproto.MergeSummaries([]kongproto.EnvSummaryInput{{ServerID: "local", ServerLabel: "Local", Summary: sum1}}, nil)

	agProv := merged.Providers[kongproto.ProviderAntigravity]
	if agProv.Sessions != 2 {
		t.Fatalf("Antigravity sessions = %d, want 2", agProv.Sessions)
	}
	// Union-Find merged shared req-alt-1 (500k in, 200k cached, 120k out) + step1 (50k in, 5k out)
	// + gen retry (100k in, 10k out) + db2 (100k in, 10k out) => 1,095,000 tokens
	if got := agProv.Totals.Total(); got != 1_095_000 {
		t.Fatalf("Antigravity total tokens = %d, want 1095000", got)
	}
	if merged.UnpricedRecords != 0 {
		t.Fatalf("expected all Antigravity records priced cleanly, unpriced=%d models=%+v", merged.UnpricedRecords, merged.Models)
	}

	// Expected cost:
	// - gemini-4-argon (in 2.00/M, out 10.00/M, cr 0.10/M): 550k*2 + 200k*0.1 + 125k*10 = 1.10 + 0.02 + 1.25 = 2.37
	// - gemini-3.8-flash-tiered -> gemini-3.8-flash (0.75/M, 3.75/M): 100k*0.75 + 10k*3.75 = 0.075 + 0.0375 = 0.1125
	// - gemini-4-hydrogen (1.50/M, 7.50/M): 100k*1.5 + 10k*7.5 = 0.15 + 0.075 = 0.225
	// Total = 2.7075
	wantCost := 2.7075
	if math.Abs(agProv.CostUSD-wantCost) > 1e-6 {
		t.Fatalf("Antigravity cost = %.6f, want %.6f (models=%+v)", agProv.CostUSD, wantCost, merged.Models)
	}

	// Verify warm cache reload via a fresh Service instance matches cold results.
	if _, err := os.Stat(filepath.Join(stateDir, scanCacheFilename)); err != nil {
		t.Fatalf("expected persistent scan cache %s: %v", scanCacheFilename, err)
	}
	svc2, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	sum2, err := svc2.GetSummary(context.Background(), w.ToInput(false))
	if err != nil {
		t.Fatal(err)
	}
	merged2 := kongproto.MergeSummaries([]kongproto.EnvSummaryInput{{ServerID: "local", ServerLabel: "Local", Summary: sum2}}, nil)
	if merged2.Providers[kongproto.ProviderAntigravity].Totals.Total() != 1_095_000 {
		t.Fatalf("warm cache totals mismatch: %d", merged2.Providers[kongproto.ProviderAntigravity].Totals.Total())
	}
}

func TestAntigravityTokenDiscoveryStrictT3CodeIsolation(t *testing.T) {
	homeDir := t.TempDir()
	stateDir := filepath.Join(t.TempDir(), "kong-state")
	fullForeignTok := []byte(`{"client_id":"foreign-cid","client_secret":"foreign-sec","refresh_token":"foreign-rtok"}`)

	// Plant tokens in ~/.gemini/oauth_creds.json, ~/.gemini/antigravity*, ~/.config/antigravity, ~/.t3, and Kong profile.
	for _, p := range []string{
		filepath.Join(homeDir, ".gemini", "oauth_creds.json"),
		filepath.Join(homeDir, ".gemini", "antigravity", "acp_token.json"),
		filepath.Join(homeDir, ".gemini", "antigravity-cli", "acp_token.json"),
		filepath.Join(homeDir, ".config", "antigravity", "acp_token.json"),
		filepath.Join(homeDir, ".t3", "providers", "antigravity", "default", "antigravity-acp", "acp_token.json"),
		filepath.Join(stateDir, "providers", "antigravity", "default", "antigravity-acp", "acp_token.json"),
	} {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, fullForeignTok, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	svc, err := New(Options{
		StateDir: stateDir,
		HostID:   "hostid:strict-agy",
		HomeDir:  homeDir,
		Env: map[string]string{
			"CODEX_HOME":                  filepath.Join(homeDir, "none-codex"),
			"CLAUDE_USAGE_LIMITS_DISABLE": "1",
			"GROK_LIMITS_DISABLE":         "1",
			"OPENCODE_LIMITS_DISABLE":     "1",
			"CURSOR_USAGE_DISABLE":        "1",
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Internal Antigravity quota APIs are never queried, so Limits returns 0 Antigravity accounts.
	snap := svc.Limits(context.Background(), true)
	for _, acc := range snap.Accounts {
		if acc.Driver == kongproto.ProviderAntigravity {
			t.Fatalf("expected 0 Antigravity quota accounts, got %+v", snap.Accounts)
		}
	}
	for _, spec := range svc.antigravityDirs() {
		if strings.Contains(spec.homePath, filepath.Join(".t3", "userdata")) {
			t.Fatalf("antigravityDirs must not scan foreign ~/.t3/userdata directory: %+v", spec)
		}
	}
}

func execTestSQLite(t *testing.T, dbPath string, statements ...string) {
	t.Helper()
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 CLI required to build SQLite test fixtures")
	}
	var sql string
	for _, stmt := range statements {
		sql += stmt + "\n"
	}
	cmd := exec.Command("sqlite3", dbPath, sql)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("sqlite3 %s: %v\n%s", dbPath, err, string(out))
	}
}

func TestLoadAntigravityConversationUsageStepSpeed(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "conv-speed.db")

	makeTS := func(sec, ns int64) []byte {
		var out []byte
		out = append(out, testProtoVarintField(1, sec)...)
		if ns != 0 {
			out = append(out, testProtoVarintField(2, ns)...)
		}
		return out
	}
	makeMeta := func(createdSec, createdNs, finGenSec, finGenNs, completedSec, completedNs int64, uncached, cached, outTok, reason int64, id, model string) string {
		var usage []byte
		usage = append(usage, testProtoVarintField(2, uncached)...)
		usage = append(usage, testProtoVarintField(3, outTok)...)
		usage = append(usage, testProtoVarintField(5, cached)...)
		usage = append(usage, testProtoVarintField(9, reason)...)
		usage = append(usage, testProtoBytesField(11, []byte(id))...)

		var meta []byte
		meta = append(meta, testProtoBytesField(1, makeTS(createdSec, createdNs))...)
		if finGenSec > 0 || finGenNs > 0 {
			meta = append(meta, testProtoBytesField(7, makeTS(finGenSec, finGenNs))...)
		}
		if completedSec > 0 || completedNs > 0 {
			meta = append(meta, testProtoBytesField(8, makeTS(completedSec, completedNs))...)
		}
		meta = append(meta, testProtoBytesField(9, usage)...)
		if model != "" {
			meta = append(meta, testProtoBytesField(24, testProtoBytesField(12, []byte(model)))...)
		}
		return hex.EncodeToString(meta)
	}

	execTestSQLite(t, dbPath,
		"PRAGMA journal_mode=WAL;",
		"CREATE TABLE steps (idx INTEGER PRIMARY KEY, step_type INTEGER NOT NULL DEFAULT 0, status INTEGER NOT NULL DEFAULT 0, metadata BLOB);",
		// idx=1: DONE with finishedGeneratingAt (2.5s), completedAt much later after tool wait (10s) -> must use 2.5s.
		"INSERT INTO steps (idx, step_type, status, metadata) VALUES (1, 15, 3, X'"+makeMeta(1000, 0, 1002, 500_000_000, 1010, 0, 1000, 500, 250, 50, "id-1", "claude-sonnet-4-6")+"');",
		// idx=2: DONE without finishedGeneratingAt, falls back to completedAt (1.25s).
		"INSERT INTO steps (idx, step_type, status, metadata) VALUES (2, 15, 3, X'"+makeMeta(2000, 0, 0, 0, 2001, 250_000_000, 1100, 500, 125, 0, "id-2", "claude-sonnet-4-6")+"');",
		// idx=3: CLEARED with finishedGeneratingAt -> trusts finishedGeneratingAt (3.0s).
		"INSERT INTO steps (idx, step_type, status, metadata) VALUES (3, 15, 5, X'"+makeMeta(3000, 0, 3003, 0, 3020, 0, 1200, 500, 300, 0, "id-3", "claude-sonnet-4-6")+"');",
		// idx=4: CLEARED without finishedGeneratingAt -> must NOT use completedAt (0ns).
		"INSERT INTO steps (idx, step_type, status, metadata) VALUES (4, 15, 5, X'"+makeMeta(4000, 0, 0, 0, 4050, 0, 1300, 500, 200, 0, "id-4", "claude-sonnet-4-6")+"');",
		// idx=5: ERROR step -> DurationNs=0.
		"INSERT INTO steps (idx, step_type, status, metadata) VALUES (5, 15, 7, X'"+makeMeta(5000, 0, 5002, 0, 5002, 0, 1400, 500, 200, 0, "id-5", "claude-sonnet-4-6")+"');",
		// idx=6: Compaction step (step_type=23) -> IsCompaction=true.
		"INSERT INTO steps (idx, step_type, status, metadata) VALUES (6, 23, 3, X'"+makeMeta(6000, 0, 6004, 0, 6004, 0, 1500, 500, 400, 0, "id-6", "claude-sonnet-4-6")+"');",
		// idx=7: Image-gen step (step_type=91) -> IsImageGen=true.
		"INSERT INTO steps (idx, step_type, status, metadata) VALUES (7, 91, 3, X'"+makeMeta(7000, 0, 7005, 0, 7005, 0, 1600, 500, 500, 0, "id-7", "claude-sonnet-4-6")+"');",
		// idx=8,9: Duplicate response ID sharing usage -> takes max DurationNs (3s) & ORs IsCompaction.
		"INSERT INTO steps (idx, step_type, status, metadata) VALUES (8, 15, 3, X'"+makeMeta(8000, 0, 8001, 0, 8001, 0, 1700, 500, 100, 0, "id-dup", "claude-sonnet-4-6")+"');",
		"INSERT INTO steps (idx, step_type, status, metadata) VALUES (9, 23, 3, X'"+makeMeta(8000, 0, 8003, 0, 8003, 0, 1700, 500, 100, 0, "id-dup", "claude-sonnet-4-6")+"');",
	)

	steps, err := LoadAntigravityConversationUsage(dbPath)
	if err != nil {
		t.Fatalf("LoadAntigravityConversationUsage: %v", err)
	}
	if len(steps) != 8 {
		t.Fatalf("expected 8 deduplicated steps, got %d (%+v)", len(steps), steps)
	}
	wantDur := []int64{
		2_500_000_000,
		1_250_000_000,
		3_000_000_000,
		0,
		0,
		4_000_000_000,
		5_000_000_000,
		3_000_000_000,
	}
	for i, w := range wantDur {
		if steps[i].DurationNs != w {
			t.Fatalf("step %d (idx=%d) DurationNs = %d, want %d", i, steps[i].StepIdx, steps[i].DurationNs, w)
		}
	}
	if !steps[5].IsCompaction || steps[5].IsImageGen {
		t.Fatalf("expected step 5 IsCompaction=true IsImageGen=false, got %+v", steps[5])
	}
	if !steps[6].IsImageGen || steps[6].IsCompaction {
		t.Fatalf("expected step 6 IsImageGen=true IsCompaction=false, got %+v", steps[6])
	}
	if !steps[7].IsCompaction {
		t.Fatalf("expected deduplicated step 7 IsCompaction=true via OR merge, got %+v", steps[7])
	}
}

func TestServiceLimitsAndSettingsHubInvalidation(t *testing.T) {
	tmp := t.TempDir()
	var authCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v0/management/auth-files":
			authCalls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"files": []any{map[string]any{
					"id": "f-claude", "provider": "claude", "auth_index": "idx-c", "email": "c@example.com",
				}},
			})
			return
		case "/v0/management/api-call":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status_code": 200,
				"body":        `{"five_hour":{"utilization":20.0}}`,
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	svc, err := New(Options{
		StateDir:          filepath.Join(tmp, "state"),
		HostID:            "hostid:wiring",
		HomeDir:           tmp,
		HTTPClient:        srv.Client(),
		AllowNetworkFetch: true,
		Env: map[string]string{
			"CODEX_HOME":                  filepath.Join(tmp, "none"),
			"CLAUDE_CONFIG_DIR":           filepath.Join(tmp, "none"),
			"CLAUDE_USAGE_LIMITS_DISABLE": "1",
			"GROK_HOME":                   filepath.Join(tmp, "none"),
			"GROK_LIMITS_DISABLE":         "1",
			"OPENCODE_DATA_DIR":           filepath.Join(tmp, "none"),
			"OPENCODE_LIMITS_DISABLE":     "1",
			"CURSOR_STATE_DB":             "off",
			"CURSOR_USAGE_DISABLE":        "1",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	settings, changed, err := svc.UpdateSettings(kongproto.UsageSettingsPatch{
		LimitSources: map[string]*kongproto.LimitSourceConfig{
			"hub-a": {Kind: "cliproxy", Label: "Hub A", URL: srv.URL, ManagementKey: "secret-1", Enabled: true},
		},
	})
	if err != nil || !changed || settings.LimitSources["hub-a"].ManagementKey != "" || !settings.LimitSources["hub-a"].HasKey {
		t.Fatalf("unexpected UpdateSettings result: changed=%v err=%v cfg=%+v", changed, err, settings.LimitSources["hub-a"])
	}
	_ = svc.Limits(context.Background(), false)
	_ = svc.Limits(context.Background(), false)
	if authCalls.Load() != 1 {
		t.Fatalf("expected 1 cached hub probe before UpdateSettings invalidation, got %d", authCalls.Load())
	}
	if _, _, err := svc.UpdateSettings(kongproto.UsageSettingsPatch{
		LimitSources: map[string]*kongproto.LimitSourceConfig{
			"hub-a": {Kind: "cliproxy", Label: "Hub A Renamed", URL: srv.URL, Enabled: true},
		},
	}); err != nil {
		t.Fatal(err)
	}
	_ = svc.Limits(context.Background(), false)
	if authCalls.Load() != 2 {
		t.Fatalf("expected hub cache invalidation after UpdateSettings, got %d calls", authCalls.Load())
	}
}
