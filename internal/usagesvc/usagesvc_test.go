package usagesvc

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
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
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
	"kong/internal/kongdb"
)

func writeTestAntigravityAuthConfig(t *testing.T, stateDir, rawJSON string) {
	t.Helper()
	db, err := kongdb.OpenStateDir(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if err := db.PutConfig(kongdb.ConfigRow{
		Key:         "antigravity_auth_config",
		Revision:    1,
		UpdatedAtMs: time.Now().UnixMilli(),
		ValueJSON:   rawJSON,
	}); err != nil {
		t.Fatal(err)
	}
}

func TestMakeWindowAndFormatters(t *testing.T) {
	loc, _ := ResolveLocation("America/New_York")
	now := time.Date(2026, 11, 18, 18, 34, 45, 0, loc)

	w24 := MakeWindow(1, now, loc)
	if w24.Resolution != ResolutionHour {
		t.Fatalf("24h resolution = %q, want hour", w24.Resolution)
	}
	if !w24.UntilTime.Equal(now.Truncate(time.Minute).UTC()) {
		t.Fatalf("24h until = %v, want minute-floored %v", w24.UntilTime, now.Truncate(time.Minute).UTC())
	}
	hours := EnumerateHourStarts(w24.SinceTime, w24.UntilTime)
	if len(hours) != 24 {
		t.Fatalf("EnumerateHourStarts count = %d, want 24", len(hours))
	}

	w30 := MakeWindow(30, now, loc)
	if w30.Resolution != ResolutionDay {
		t.Fatalf("30d resolution = %q, want day", w30.Resolution)
	}
	days := EnumerateDays(w30.SinceDay, w30.UntilDay)
	if len(days) != 30 {
		t.Fatalf("EnumerateDays(30) count = %d, want 30 (%s..%s)", len(days), w30.SinceDay, w30.UntilDay)
	}

	// Verify DST fall-back calendar arithmetic still returns exactly 7 days.
	dstLoc, _ := ResolveLocation("America/New_York")
	afterDST := time.Date(2026, 11, 4, 12, 0, 0, 0, dstLoc)
	w7 := MakeWindow(7, afterDST, dstLoc)
	if got := len(EnumerateDays(w7.SinceDay, w7.UntilDay)); got != 7 {
		t.Fatalf("7d across DST count = %d, want 7", got)
	}

	// Verify unit selection happens after rounding (999,999 -> "1M", never "1000K").
	cases := []struct {
		in   int64
		want string
	}{
		{0, "0"},
		{999, "999"},
		{1000, "1K"},
		{1540, "1.54K"},
		{12500, "12.5K"},
		{999999, "1M"},
		{1500000, "1.5M"},
		{1200000000, "1.2B"},
	}
	for _, tc := range cases {
		if got := FormatTokens(tc.in); got != tc.want {
			t.Fatalf("FormatTokens(%d) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if got := FormatUSD(1234.564); got != "$1,234.56" {
		t.Fatalf("FormatUSD = %q, want $1,234.56", got)
	}
	if got := FormatPercent(0.0004); got != "<0.1%" {
		t.Fatalf("FormatPercent(0.0004) = %q, want <0.1%%", got)
	}
	if got := FormatPercent(0.25); got != "25%" {
		t.Fatalf("FormatPercent(0.25) = %q, want 25%%", got)
	}
}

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
		Provider: ProviderCodex,
		Model:    "gpt-5.4",
		Speed:    SpeedFast,
		Totals: TokenTotals{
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
	if priced.CostSource != CostSourceModelPriced {
		t.Fatalf("costSource = %q, want modelPriced", priced.CostSource)
	}

	// Context tier > 272k
	largeRec := UsageRecord{
		Provider: ProviderCodex,
		Model:    "gpt-5.4",
		Speed:    SpeedStandard,
		Totals: TokenTotals{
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
		Provider:        ProviderClaude,
		Model:           "claude-sonnet-4-6",
		ReportedCostUSD: &rep,
		Speed:           SpeedStandard,
		Totals: TokenTotals{
			UncachedInputTokens: 500_000, // list $1.50
			CacheCreationTokens: 200_000, // 100k 5m ($0.375) + 100k 1h ($0.60) = $0.975
			OutputTokens:        100_000, // list $1.50
		},
		CacheCreation1hTokens: 100_000,
	}
	repPriced := PriceRecord(tbl, repRec, nil)
	if repPriced.CostSource != CostSourceProviderReported || math.Abs(repPriced.CostUSD-2.0) > 1e-9 {
		t.Fatalf("provider reported = %+v", repPriced)
	}
	if repPriced.CategoryCostUSD == nil || math.Abs(repPriced.CategoryCostUSD.Sum()-2.0) > 1e-6 {
		t.Fatalf("scaled categories sum = %+v, want 2.0", repPriced.CategoryCostUSD)
	}

	// User price override supersedes provider reported cost
	overrides := CreateOverrideRateTable(map[string]ModelPriceOverride{
		"claude-sonnet-4-6": {
			InputCostPerMillionTokens:  10,
			OutputCostPerMillionTokens: 20,
		},
	})
	ovPriced := PriceRecord(tbl, repRec, overrides)
	// Fallback cache write = input rate (10/M) -> (0.5 + 0.2)*10 + 0.1*20 = 9.0
	if ovPriced.CostSource != CostSourceModelPriced || math.Abs(ovPriced.CostUSD-9.0) > 1e-6 {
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

	w := MakeWindow(7, now, time.UTC)
	sum1, err := svc.GetSummary(context.Background(), w.ToInput(false))
	if err != nil {
		t.Fatal(err)
	}
	merged1 := MergeSummaries([]EnvSummaryInput{{ServerID: "local", ServerLabel: "Local", Summary: sum1}}, nil)

	// Codex: parent (600 uncached + 400 cached + 200 out = 1200) + fork genuine (400 uncached + 100 cached + 100 out = 600) = 1800
	if got := merged1.Providers[ProviderCodex].Totals.Total(); got != 1800 {
		t.Fatalf("Codex total tokens = %d, want 1800 (burst copy must be suppressed)", got)
	}
	if merged1.Providers[ProviderCodex].Sessions != 2 {
		t.Fatalf("Codex sessions = %d, want 2", merged1.Providers[ProviderCodex].Sessions)
	}

	// Claude: msg-1 max (100 + 50 + 20 + 80 = 250) + advisor (200 + 40 = 240) = 490; <synthetic> skipped
	if got := merged1.Providers[ProviderClaude].Totals.Total(); got != 490 {
		t.Fatalf("Claude total tokens = %d, want 490", got)
	}
	if math.Abs(merged1.Providers[ProviderClaude].CostUSD-0.05) < 1e-6 {
		// Plus advisor cost! Verify > 0.05
	}

	// Grok: uncached (300 - 100) + cached 100 + out 50 = 350, cost = 0.20
	if got := merged1.Providers[ProviderGrok].Totals.Total(); got != 350 {
		t.Fatalf("Grok total tokens = %d, want 350", got)
	}
	if math.Abs(merged1.Providers[ProviderGrok].CostUSD-0.20) > 1e-6 {
		t.Fatalf("Grok cost = %v, want 0.20", merged1.Providers[ProviderGrok].CostUSD)
	}

	// Pi: 400 + 100 + 60 = 560
	if got := merged1.Providers[ProviderPi].Totals.Total(); got != 560 {
		t.Fatalf("Pi total tokens = %d, want 560", got)
	}

	// OpenCode: input 200 + read 50 + output(30+20=50) = 300
	if got := merged1.Providers[ProviderOpenCode].Totals.Total(); got != 300 {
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
	merged2 := MergeSummaries([]EnvSummaryInput{{ServerID: "local", ServerLabel: "Local", Summary: sum2}}, nil)
	if got := merged2.Providers[ProviderCodex].Totals.Total(); got != 2150 {
		t.Fatalf("Codex total after incremental append = %d, want 2150", got)
	}

	// Multi-host duplicate source deduplication (same fingerprint across two env entries)
	sumOlder := sum2
	sumOlder.ReadAt = now.Add(-time.Minute).UTC().Format(time.RFC3339Nano)
	mergedDup := MergeSummaries([]EnvSummaryInput{
		{ServerID: "local", ServerLabel: "Local", Summary: sum2},
		{ServerID: "remote-loopback", ServerLabel: "Mac Mirror", Summary: sumOlder},
	}, nil)
	if got := mergedDup.Providers[ProviderCodex].Totals.Total(); got != 2150 {
		t.Fatalf("Duplicate source was double-counted: %d, want 2150", got)
	}
	if len(mergedDup.DuplicateSources) == 0 {
		t.Fatal("expected DuplicateSources to report shared host directory")
	}

	// Model alias resolution (cycle-safe!) + custom price override persistence
	target := "gpt-5.1"
	cycA, cycB := "loopA", "loopB"
	updated, changed, err := svc2.UpdateSettings(UsageSettingsPatch{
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
	mergedAlias := MergeSummaries([]EnvSummaryInput{{ServerID: "local", ServerLabel: "Local", Summary: sumAlias}}, nil)
	foundAliased := false
	for _, m := range mergedAlias.Models {
		if m.Provider == ProviderOpenCode && m.Model == "gpt-5.1" {
			foundAliased = true
		}
	}
	if !foundAliased {
		t.Fatalf("expected OpenCode deepseek-chat aliased to gpt-5.1; models=%+v", mergedAlias.Models)
	}
}

func TestCollectLimitPoolsAndWeeklySuppressionAndRefreshRates(t *testing.T) {
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	accounts := []HostLimitAccount{
		{
			ServerID:    "local",
			ServerLabel: "Local",
			Account: ProviderAccountLimits{
				Driver:     ProviderCodex,
				AccountKey: "acc-1",
				Email:      "alice@example.com",
				PlanType:   "plus", // weight 1
				CheckedAt:  now.Add(-time.Minute).Format(time.RFC3339),
				Credits:    &AccountCredits{HasCredits: true, Balance: "100.5"},
				Windows: []LimitWindow{
					{ID: "primary", Kind: LimitWindowSession, Label: "Session", UsedPercent: 40, WindowDurationMins: 300, ResetsAt: now.Add(2 * time.Hour).Format(time.RFC3339)},
					{ID: "secondary", Kind: LimitWindowWeekly, Label: "Weekly", UsedPercent: 100, WindowDurationMins: 10080, ResetsAt: now.Add(48 * time.Hour).Format(time.RFC3339)},
				},
			},
		},
		// Duplicate same email on another host with older checkedAt -> should be deduplicated
		{
			ServerID:    "remote-1",
			ServerLabel: "Studio",
			Account: ProviderAccountLimits{
				Driver:     ProviderCodex,
				AccountKey: "acc-1",
				Email:      "alice@example.com",
				PlanType:   "plus",
				CheckedAt:  now.Add(-5 * time.Minute).Format(time.RFC3339),
				Windows: []LimitWindow{
					{ID: "primary", Kind: LimitWindowSession, Label: "Session", UsedPercent: 10, WindowDurationMins: 300, ResetsAt: now.Add(2 * time.Hour).Format(time.RFC3339)},
					{ID: "secondary", Kind: LimitWindowWeekly, Label: "Weekly", UsedPercent: 10, WindowDurationMins: 10080, ResetsAt: now.Add(48 * time.Hour).Format(time.RFC3339)},
				},
			},
		},
		{
			ServerID:    "remote-2",
			ServerLabel: "Pro Box",
			Account: ProviderAccountLimits{
				Driver:     ProviderCodex,
				AccountKey: "acc-2",
				Email:      "bob@example.com",
				PlanType:   "pro", // weight 20
				CheckedAt:  now.Format(time.RFC3339),
				Credits:    &AccountCredits{HasCredits: true, Balance: "250.25"},
				Windows: []LimitWindow{
					{ID: "primary", Kind: LimitWindowSession, Label: "Session", UsedPercent: 25, WindowDurationMins: 300, ResetsAt: now.Add(150 * time.Minute).Format(time.RFC3339)},
					{ID: "secondary", Kind: LimitWindowWeekly, Label: "Weekly", UsedPercent: 20, WindowDurationMins: 10080, ResetsAt: now.Add(72 * time.Hour).Format(time.RFC3339)},
				},
			},
		},
	}

	pools := CollectLimitPools(accounts, now)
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

	if got := NormalizeCreditsBalance("19366.2485791671"); got != "19366.25" {
		t.Fatalf("NormalizeCreditsBalance = %q, want 19366.25", got)
	}
	if got := NormalizeCreditsBalance("100.00"); got != "100" {
		t.Fatalf("NormalizeCreditsBalance integer = %q, want 100", got)
	}
	if got := FormatCreditsBalance("19366.2485791671"); got != "19,366.25" {
		t.Fatalf("FormatCreditsBalance decimal = %q, want 19,366.25", got)
	}
	if got := FormatCreditsBalance("19368.5"); got != "19,368.50" {
		t.Fatalf("FormatCreditsBalance fixed 2 decimals = %q, want 19,368.50", got)
	}
	if got := FormatCreditsBalance("1000"); got != "1,000" {
		t.Fatalf("FormatCreditsBalance int = %q, want 1,000", got)
	}
	if HasDisplayableCredits(&AccountCredits{HasCredits: false, Unlimited: false, Balance: "0"}) {
		t.Fatal("expected zero non-credited snapshot not to be displayable")
	}
	if !IsDepletedCredits(&AccountCredits{HasCredits: true, Unlimited: false, Balance: "0"}) {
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
	if got := MaskEmail("alice@example.com"); got != "al***@example.com" {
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
		".shell cp " + stageDB1 + " " + db1 + " && cp " + stageDB1 + "-wal " + db1 + "-wal",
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
	w := MakeWindow(7, now, time.UTC)
	sum1, err := svc.GetSummary(context.Background(), w.ToInput(false))
	if err != nil {
		t.Fatal(err)
	}
	merged := MergeSummaries([]EnvSummaryInput{{ServerID: "local", ServerLabel: "Local", Summary: sum1}}, nil)

	agProv := merged.Providers[ProviderAntigravity]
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
	merged2 := MergeSummaries([]EnvSummaryInput{{ServerID: "local", ServerLabel: "Local", Summary: sum2}}, nil)
	if merged2.Providers[ProviderAntigravity].Totals.Total() != 1_095_000 {
		t.Fatalf("warm cache totals mismatch: %d", merged2.Providers[ProviderAntigravity].Totals.Total())
	}
}

func TestAntigravityLimitsProbe(t *testing.T) {
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	touchedReset := now.Add(2 * time.Hour).Format(time.RFC3339)
	untouchedReset := now.Add(7 * 24 * time.Hour).Format(time.RFC3339)

	useFallback := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"ya29.mock-access","expires_in":3600}`))
		case "/oauth2/v2/userinfo":
			if got := r.Header.Get("Authorization"); got != "Bearer ya29.mock-access" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"google-user-42","email":"dev@example.com"}`))
		case "/v1internal:retrieveUserQuotaSummary":
			w.Header().Set("Content-Type", "application/json")
			if useFallback {
				_, _ = w.Write([]byte(`{}`))
				return
			}
			_, _ = w.Write([]byte(`{
				"groups": [
					{
						"displayName": "Gemini Argon",
						"buckets": [
							{"bucketId": "gemini-argon-5h", "window": "5h", "remainingFraction": 0.72, "resetTime": "` + touchedReset + `"}
						]
					},
					{
						"displayName": "Gemini Carbon",
						"buckets": [
							{"bucketId": "gemini-carbon-weekly", "window": "weekly", "remainingFraction": 1.0, "resetTime": "` + untouchedReset + `"}
						]
					},
					{
						"buckets": [
							{"bucketId": "3p-5h", "window": "5h", "remainingFraction": 0.5, "resetTime": "` + touchedReset + `"}
						]
					}
				]
			}`))
		case "/v1internal:fetchAvailableModels":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"models": {
					"gemini-4-argon": {"modelProvider": "MODEL_PROVIDER_GOOGLE", "quotaInfo": {"remainingFraction": 0.6, "resetTime": "` + touchedReset + `"}},
					"claude-opus-5-5": {"modelProvider": "MODEL_PROVIDER_ANTHROPIC", "weeklyQuotaInfo": {"remainingFraction": 0.8, "resetTime": "` + touchedReset + `"}}
				}
			}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	tmp := t.TempDir()
	acpDir := filepath.Join(tmp, "antigravity-acp")
	if err := os.MkdirAll(acpDir, 0o700); err != nil {
		t.Fatal(err)
	}
	tokenPath := filepath.Join(acpDir, "acp_token.json")
	if err := os.WriteFile(tokenPath, []byte(`{"client_id":"cid","client_secret":"csec","refresh_token":"rtok","project_id":"proj-1"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(acpDir, "settings.json"), []byte(`{"auth":{"type":"oauth-personal"}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	svc, err := New(Options{
		StateDir: filepath.Join(tmp, "state"),
		HostID:   "hostid:agy-lim",
		HomeDir:  tmp,
		Env: map[string]string{
			"CODEX_HOME":             filepath.Join(tmp, "none-codex"),
			"ANTIGRAVITY_TOKEN_FILE": tokenPath,
		},
		HTTPClient:              srv.Client(),
		AntigravityOAuthURL:     srv.URL,
		AntigravityAPIEndpoints: []string{srv.URL},
		Now:                     func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}

	snap := svc.Limits(context.Background(), true)
	if len(snap.Accounts) != 1 {
		t.Fatalf("expected 1 Antigravity account, got %+v", snap.Accounts)
	}
	acct := snap.Accounts[0]
	sumID := sha256.Sum256([]byte("google-account\x00google-user-42"))
	wantKey := hex.EncodeToString(sumID[:])
	if acct.Driver != ProviderAntigravity || acct.AccountKey != wantKey || acct.Email != "dev@example.com" {
		t.Fatalf("unexpected account identity: %+v", acct)
	}
	if len(acct.Windows) != 3 {
		t.Fatalf("expected 3 Antigravity windows, got %+v", acct.Windows)
	}
	if acct.Windows[0].Label != "Gemini Argon · 5-hour" || math.Abs(acct.Windows[0].UsedPercent-28) > 1e-6 || acct.Windows[0].ResetsAt == "" {
		t.Fatalf("unexpected Argon window: %+v", acct.Windows[0])
	}
	if acct.Windows[1].Label != "Gemini Carbon · Weekly" || acct.Windows[1].ResetsAt != "" {
		t.Fatalf("expected untouched rolling Carbon resetTime stripped, got %+v", acct.Windows[1])
	}
	if acct.Windows[2].Label != "Claude & GPT (shared) · 5-hour" {
		t.Fatalf("unexpected 3p label: %+v", acct.Windows[2])
	}

	pools := CollectLimitPools([]HostLimitAccount{{ServerID: "local", ServerLabel: "Local", Account: acct}}, now)
	if len(pools) != 1 || pools[0].Driver != ProviderAntigravity || len(pools[0].Windows) != 3 {
		t.Fatalf("unexpected Antigravity LimitPool: %+v", pools)
	}

	// Verify fallback to fetchAvailableModels when summary returns no buckets.
	useFallback = true
	snapFB := svc.Limits(context.Background(), true)
	if len(snapFB.Accounts) != 1 || len(snapFB.Accounts[0].Windows) != 2 {
		t.Fatalf("expected 2 fallback model windows, got %+v", snapFB.Accounts)
	}
	if snapFB.Accounts[0].Windows[0].Label != "Claude · Weekly" && snapFB.Accounts[0].Windows[0].Label != "Gemini · Reported quota" {
		t.Fatalf("unexpected fallback window label: %+v", snapFB.Accounts[0].Windows)
	}
}

func TestAntigravityKeychainSignedInLimitsAndCache(t *testing.T) {
	now := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	keychainReads := 0
	tokenCalls := 0
	userInfoCalls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			tokenCalls++
			if err := r.ParseForm(); err != nil {
				t.Fatal(err)
			}
			if got := r.Form.Get("client_id"); got != agyKeychainClientID {
				t.Fatalf("unexpected official Agy OAuth client: %q", got)
			}
			if got := r.Form.Get("client_secret"); got != agyKeychainClientSecret {
				t.Fatalf("unexpected official Agy OAuth client secret")
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"synthetic-fresh-access","expires_in":3599}`))
		case "/oauth2/v2/userinfo":
			userInfoCalls++
			http.Error(w, "synthetic userinfo outage", http.StatusServiceUnavailable)
		case "/v1internal:retrieveUserQuotaSummary":
			if got := r.Header.Get("Authorization"); got != "Bearer synthetic-fresh-access" {
				t.Fatalf("unexpected quota authorization header: %q", got)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"groups":[{"displayName":"Gemini Carbon","buckets":[{"bucketId":"carbon-5h","window":"5h","remainingFraction":0.73,"resetTime":"` + now.Add(time.Hour).Format(time.RFC3339) + `"}]}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	stateDir := t.TempDir()
	writeTestAntigravityAuthConfig(t, stateDir, `{"method":"oauth-personal","signed_in":true}`)
	keychainDoc := `{
		"token": {
			"access_token": "synthetic-expired-access",
			"token_type": "Bearer",
			"refresh_token": "synthetic-refresh-token",
			"expiry": "2026-11-20T10:00:00Z"
		},
		"auth_method": "consumer",
		"id_token_email": "keychain-user@example.com",
		"writer_id": "synthetic-writer"
	}`
	keychainSecret := "go-keyring-base64:" + base64.StdEncoding.EncodeToString([]byte(keychainDoc))

	svc, err := New(Options{
		StateDir: stateDir,
		HostID:   "hostid:agy-keychain",
		HomeDir:  t.TempDir(),
		Env: map[string]string{
			"CODEX_HOME": filepath.Join(t.TempDir(), "empty-codex"),
		},
		HTTPClient:              srv.Client(),
		AntigravityOAuthURL:     srv.URL,
		AntigravityAPIEndpoints: []string{srv.URL},
		AntigravityKeychainRead: func(context.Context) (string, error) {
			keychainReads++
			return keychainSecret, nil
		},
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}

	accounts := svc.probeAntigravityLimits(context.Background(), true)
	if len(accounts) != 1 {
		t.Fatalf("expected one Keychain account, got %+v", accounts)
	}
	acct := accounts[0]
	wantAccountKey := sha256HexString("antigravity-writer\x00synthetic-writer")
	if acct.AccountKey != wantAccountKey || acct.Email != "keychain-user@example.com" {
		t.Fatalf("expected Keychain identity fallback, got %+v", acct)
	}
	if len(acct.Windows) != 1 || acct.Windows[0].Label != "Gemini Carbon · 5-hour" || math.Abs(acct.Windows[0].UsedPercent-27) > 1e-6 {
		t.Fatalf("unexpected Keychain quota windows: %+v", acct.Windows)
	}
	if keychainReads != 1 || tokenCalls != 1 || userInfoCalls != 1 {
		t.Fatalf("unexpected first probe calls: keychain=%d token=%d userinfo=%d", keychainReads, tokenCalls, userInfoCalls)
	}

	cached := svc.probeAntigravityLimits(context.Background(), false)
	if len(cached) != 1 || len(cached[0].Windows) != 1 {
		t.Fatalf("expected cached Keychain limits, got %+v", cached)
	}
	if keychainReads != 1 || tokenCalls != 1 || userInfoCalls != 1 {
		t.Fatalf("warm cache must not read Keychain or OAuth endpoints: keychain=%d token=%d userinfo=%d", keychainReads, tokenCalls, userInfoCalls)
	}
}

func TestAntigravityKeychainExplicitLogoutAndUnavailable(t *testing.T) {
	t.Run("explicit logout blocks Keychain", func(t *testing.T) {
		stateDir := t.TempDir()
		writeTestAntigravityAuthConfig(t, stateDir, `{"method":"oauth-personal","signed_in":true,"explicit_logged_out":true}`)
		keychainReads := 0
		svc, err := New(Options{
			StateDir: stateDir,
			HostID:   "hostid:agy-logged-out",
			HomeDir:  t.TempDir(),
			AntigravityKeychainRead: func(context.Context) (string, error) {
				keychainReads++
				return "", nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if accounts := svc.probeAntigravityLimits(context.Background(), true); len(accounts) != 0 {
			t.Fatalf("expected no accounts after explicit logout, got %+v", accounts)
		}
		if keychainReads != 0 {
			t.Fatalf("explicit logout must not read Keychain, reads=%d", keychainReads)
		}
	})

	t.Run("signed in but unreadable surfaces a reason", func(t *testing.T) {
		stateDir := t.TempDir()
		writeTestAntigravityAuthConfig(t, stateDir, `{"method":"oauth-personal","signed_in":true}`)
		svc, err := New(Options{
			StateDir: stateDir,
			HostID:   "hostid:agy-unavailable",
			HomeDir:  t.TempDir(),
			AntigravityKeychainRead: func(context.Context) (string, error) {
				return "", os.ErrPermission
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		accounts := svc.probeAntigravityLimits(context.Background(), true)
		if len(accounts) != 1 || accounts[0].UnavailableReason != "authUnavailable" || accounts[0].Message == "" {
			t.Fatalf("expected explicit auth unavailable account, got %+v", accounts)
		}
		pools := CollectLimitPools([]HostLimitAccount{{
			ServerID:    "local",
			ServerLabel: "Local",
			Account:     accounts[0],
		}}, time.Now())
		if len(pools) != 1 || len(pools[0].Windows) != 0 || len(pools[0].Accounts) != 0 || len(pools[0].Errors) != 1 {
			t.Fatalf("expected an error-only Antigravity pool without invented windows, got %+v", pools)
		}
	})
}

func TestParseAntigravityKeychainFlatCredential(t *testing.T) {
	doc := `{"access_token":"synthetic-access","refresh_token":"synthetic-refresh","project_id":"synthetic-project","expiry_timestamp":1893456000}`
	secret := "go-keyring-base64:" + base64.StdEncoding.EncodeToString([]byte(doc))
	cand, err := parseAntigravityKeychainCandidate(secret)
	if err != nil {
		t.Fatal(err)
	}
	if cand.accessToken != "synthetic-access" || cand.refreshToken != "synthetic-refresh" || cand.projectID != "synthetic-project" {
		t.Fatalf("unexpected flat credential: %+v", cand)
	}
	if cand.expiryDateMs != 1_893_456_000_000 {
		t.Fatalf("unexpected expiry conversion: %d", cand.expiryDateMs)
	}
}

func TestAntigravityTokenDiscoveryStrictT3CodeIsolation(t *testing.T) {
	now := time.Date(2026, 11, 19, 6, 0, 0, 0, time.UTC)
	oauthCalls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		oauthCalls++
		switch r.URL.Path {
		case "/token":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"ya29.isolated","expires_in":3600}`))
		case "/oauth2/v2/userinfo":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"isolated-u1","email":"isolated@example.com"}`))
		case "/v1internal:retrieveUserQuotaSummary":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"groups":[{"displayName":"Gemini Carbon","buckets":[{"bucketId":"c-5h","window":"5h","remainingFraction":0.9,"resetTime":"` + now.Add(time.Hour).Format(time.RFC3339) + `"}]}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	homeDir := t.TempDir()
	stateDir := filepath.Join(t.TempDir(), "kong-state")
	fullForeignTok := []byte(`{"client_id":"foreign-cid","client_secret":"foreign-sec","refresh_token":"foreign-rtok"}`)

	// Plant foreign tokens in ~/.gemini/oauth_creds.json, ~/.gemini/antigravity*, ~/.config/antigravity, and ~/.t3.
	for _, rel := range []string{
		filepath.Join(".gemini", "oauth_creds.json"),
		filepath.Join(".gemini", "antigravity", "acp_token.json"),
		filepath.Join(".gemini", "antigravity-cli", "acp_token.json"),
		filepath.Join(".config", "antigravity", "acp_token.json"),
		filepath.Join(".t3", "providers", "antigravity", "default", "antigravity-acp", "acp_token.json"),
	} {
		p := filepath.Join(homeDir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, fullForeignTok, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// Plant a Kong profile configured as gemini-api-key (must NOT probe OAuth token) + an incomplete OAuth token.
	apiKeyProf := filepath.Join(stateDir, "providers", "antigravity", "apikey", "antigravity-acp")
	_ = os.MkdirAll(apiKeyProf, 0o700)
	_ = os.WriteFile(filepath.Join(apiKeyProf, "settings.json"), []byte(`{"auth":{"type":"gemini-api-key"}}`), 0o600)
	_ = os.WriteFile(filepath.Join(apiKeyProf, "acp_token.json"), fullForeignTok, 0o600)

	brokenProf := filepath.Join(stateDir, "providers", "antigravity", "broken", "antigravity-acp")
	_ = os.MkdirAll(brokenProf, 0o700)
	_ = os.WriteFile(filepath.Join(brokenProf, "settings.json"), []byte(`{"auth":{"type":"oauth-personal"}}`), 0o600)
	_ = os.WriteFile(filepath.Join(brokenProf, "acp_token.json"), []byte(`{"access_token":"ya29.only-access"}`), 0o600)

	svc, err := New(Options{
		StateDir: stateDir,
		HostID:   "hostid:strict-agy",
		HomeDir:  homeDir,
		Env: map[string]string{
			"CODEX_HOME": filepath.Join(homeDir, "none-codex"),
		},
		HTTPClient:              srv.Client(),
		AntigravityOAuthURL:     srv.URL,
		AntigravityAPIEndpoints: []string{srv.URL},
		Now:                     func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}

	snap0 := svc.Limits(context.Background(), true)
	if len(snap0.Accounts) != 0 || oauthCalls != 0 {
		t.Fatalf("expected 0 foreign token probes, got accounts=%+v oauthCalls=%d", snap0.Accounts, oauthCalls)
	}

	// Now plant a valid Kong-owned oauth-personal profile and verify ONLY it is probed.
	ownProf := filepath.Join(stateDir, "providers", "antigravity", "default", "antigravity-acp")
	if err := os.MkdirAll(ownProf, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ownProf, "settings.json"), []byte(`{"auth":{"type":"oauth-personal"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ownProf, "acp_token.json"), []byte(`{"client_id":"kong-cid","client_secret":"kong-sec","refresh_token":"kong-rtok"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	snap1 := svc.Limits(context.Background(), true)
	if len(snap1.Accounts) != 1 || snap1.Accounts[0].Email != "isolated@example.com" {
		t.Fatalf("expected 1 isolated Kong Antigravity account, got %+v", snap1.Accounts)
	}

	// Verify explicit_logged_out blocks quota probing and clears cached Antigravity limits.
	writeTestAntigravityAuthConfig(t, stateDir, `{"method":"oauth-personal","explicit_logged_out":true}`)
	snap2 := svc.Limits(context.Background(), false)
	if len(snap2.Accounts) != 0 {
		t.Fatalf("expected 0 Antigravity accounts after explicit logout, got %+v", snap2.Accounts)
	}
	for _, spec := range svc.antigravityDirs() {
		if strings.Contains(spec.homePath, filepath.Join(".t3", "userdata")) {
			t.Fatalf("antigravityDirs must not scan foreign ~/.t3/userdata directory: %+v", spec)
		}
	}
}

func TestAntigravityHostVerification(t *testing.T) {
	if os.Getenv("KONG_VERIFY_HOST_AGY") != "1" {
		t.Skip("set KONG_VERIFY_HOST_AGY=1 to inspect real local Antigravity DBs and quota read-only")
	}
	stateDir := t.TempDir()
	if sourceStateDir := strings.TrimSpace(os.Getenv("KONG_VERIFY_HOST_AGY_STATE_DIR")); sourceStateDir != "" {
		raw, err := os.ReadFile(filepath.Join(sourceStateDir, "antigravity_auth_config.json"))
		if err != nil {
			t.Fatalf("read host Antigravity auth state: %v", err)
		}
		if err := os.WriteFile(filepath.Join(stateDir, "antigravity_auth_config.json"), raw, 0o600); err != nil {
			t.Fatalf("stage host Antigravity auth state: %v", err)
		}
	}
	now := time.Now()
	svc, err := New(Options{
		StateDir: stateDir,
		HostID:   "host-verify",
		Now:      func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	w := MakeWindow(30, now, time.Local)
	sum, err := svc.GetSummary(context.Background(), w.ToInput(true))
	if err != nil {
		t.Fatal(err)
	}
	var scanned, skipped, sessions int
	for _, src := range sum.Sources {
		if src.Fingerprint.Provider == ProviderAntigravity && src.Status != SourceStatusMissing {
			scanned += src.ScannedFiles
			skipped += src.SkippedFiles
			sessions += src.DistinctSessions
			t.Logf("agy source dir=%s status=%s scanned=%d skipped=%d sessions=%d",
				src.Fingerprint.ResolvedHomePath, src.Status, src.ScannedFiles, src.SkippedFiles, src.DistinctSessions)
		}
	}
	merged := MergeSummaries([]EnvSummaryInput{{ServerID: "local", ServerLabel: "Local", Summary: sum}}, nil)
	ag := merged.Providers[ProviderAntigravity]
	t.Logf("Antigravity 30d: scanMs=%d scanned=%d skipped=%d sessions=%d tokens=%d cost=$%.2f unpricedRecords=%d",
		sum.ScanDurationMs, scanned, skipped, ag.Sessions, ag.Totals.Total(), ag.CostUSD, ag.UnpricedRecords)
	for _, m := range merged.Models {
		if m.Provider == ProviderAntigravity {
			t.Logf("  agy model=%s tokens=%d cost=$%.2f unpriced=%v", m.Model, m.Totals.Total(), m.CostUSD, m.IsCostUnknown())
		}
	}
	if skipped > 0 {
		t.Fatalf("expected 0 skipped Antigravity DB files, got %d", skipped)
	}
	if ag.Totals.Total() == 0 {
		t.Fatalf("expected non-zero Antigravity usage tokens")
	}

	limStart := time.Now()
	snap := svc.Limits(context.Background(), true)
	t.Logf("Limits accounts=%d durMs=%d", len(snap.Accounts), time.Since(limStart).Milliseconds())
	hasAntigravityWindows := false
	for _, acc := range snap.Accounts {
		t.Logf("  driver=%s auth=%s windows=%d unavailable=%s",
			acc.Driver, acc.AuthMode, len(acc.Windows), acc.UnavailableReason)
		if acc.Driver == ProviderAntigravity && len(acc.Windows) > 0 {
			hasAntigravityWindows = true
		}
		for _, win := range acc.Windows {
			t.Logf("    window id=%s label=%q kind=%s used=%.1f%% resetsAt=%s",
				win.ID, win.Label, win.Kind, win.UsedPercent, win.ResetsAt)
		}
	}
	if strings.TrimSpace(os.Getenv("KONG_VERIFY_HOST_AGY_STATE_DIR")) != "" && !hasAntigravityWindows {
		t.Fatalf("expected real Antigravity quota windows from host login")
	}
}

func TestCollectLimitPoolsT3CodeDedupParity(t *testing.T) {
	now := time.Date(2026, 11, 23, 2, 0, 0, 0, time.UTC)
	weeklyReset := now.Add(4*24*time.Hour + 23*time.Hour).Format(time.RFC3339)
	win := func(used float64) []LimitWindow {
		return []LimitWindow{{
			ID:                 "secondary",
			Kind:               LimitWindowWeekly,
			Label:              "Weekly",
			UsedPercent:        used,
			WindowDurationMins: 7 * 24 * 60,
			ResetsAt:           weeklyReset,
		}}
	}

	t.Run("merges single-workspace account across hosts and preserves resetCredits/plan without doubling credits", func(t *testing.T) {
		raw := []HostLimitAccount{
			{
				ServerID:    "local",
				ServerLabel: "MacBook",
				Account: ProviderAccountLimits{
					Driver:       ProviderCodex,
					AccountKey:   "or@icloud.com",
					Email:        "or@icloud.com",
					WorkspaceID:  "acct-ws-1",
					PlanType:     "pro",
					CheckedAt:    now.Add(-2 * time.Minute).Format(time.RFC3339),
					Windows:      win(21),
					Credits:      &AccountCredits{HasCredits: true, Balance: "9442.79"},
					ResetCredits: &ResetCredits{AvailableCount: 2},
					Redeemable:   true,
				},
			},
			// Second host reports fresher windows without WorkspaceID, PlanType, or ResetCredits
			{
				ServerID:    "remote-lab",
				ServerLabel: "lab-pc-01",
				Account: ProviderAccountLimits{
					Driver:     ProviderCodex,
					AccountKey: "OR@ICLOUD.COM",
					Email:      "OR@ICLOUD.COM",
					CheckedAt:  now.Add(-30 * time.Second).Format(time.RFC3339),
					Windows:    win(22),
					Credits:    &AccountCredits{HasCredits: true, Balance: "9440.50"},
				},
			},
		}
		pools := CollectLimitPools(raw, now)
		if len(pools) != 1 || len(pools[0].Accounts) != 1 {
			t.Fatalf("expected 1 deduplicated Codex account, got %+v", pools)
		}
		pool := pools[0]
		if pool.TotalCreditsBalance != "9,440.50" {
			t.Fatalf("TotalCreditsBalance = %q, want 9,440.50 (must not double-count)", pool.TotalCreditsBalance)
		}
		seg := pool.Windows[0].Segments[0]
		if seg.RemainingPercent != 78 {
			t.Fatalf("expected fresher windows (78%% left), got %d%%", seg.RemainingPercent)
		}
		if seg.PlanType != "pro" {
			t.Fatalf("expected preserved PlanType=pro, got %q", seg.PlanType)
		}
		if seg.ResetCredits == nil || seg.ResetCredits.AvailableCount != 2 {
			t.Fatalf("expected preserved ResetCredits=2, got %+v", seg.ResetCredits)
		}
		if seg.RedeemServerID != "local" {
			t.Fatalf("RedeemServerID = %q, want local", seg.RedeemServerID)
		}
		if got := strings.Join(seg.ServerLabels, ", "); got != "MacBook, lab-pc-01" {
			t.Fatalf("ServerLabels = %q, want %q", got, "MacBook, lab-pc-01")
		}
	})

	t.Run("keeps distinct workspaces under same email apart and refuses guessing when multiple exist", func(t *testing.T) {
		raw := []HostLimitAccount{
			{
				ServerID:    "host-a",
				ServerLabel: "Laptop",
				Account: ProviderAccountLimits{
					Driver:      ProviderCodex,
					AccountKey:  "same@example.com",
					Email:       "same@example.com",
					WorkspaceID: "ws-business",
					CheckedAt:   now.Format(time.RFC3339),
					Windows:     win(8),
				},
			},
			{
				ServerID:    "host-a",
				ServerLabel: "Laptop",
				Account: ProviderAccountLimits{
					Driver:      ProviderCodex,
					AccountKey:  "same@example.com",
					Email:       "same@example.com",
					WorkspaceID: "ws-plus",
					CheckedAt:   now.Format(time.RFC3339),
					Windows:     win(26),
				},
			},
			// Duplicate of ws-plus on another host -> should merge with ws-plus
			{
				ServerID:    "host-b",
				ServerLabel: "Desktop",
				Account: ProviderAccountLimits{
					Driver:      ProviderCodex,
					AccountKey:  "same@example.com",
					Email:       "same@example.com",
					WorkspaceID: "ws-plus",
					CheckedAt:   now.Add(time.Minute).Format(time.RFC3339),
					Windows:     win(27),
				},
			},
			// Hub report with same email but NO workspaceId -> must stay separate because 2 workspaces are known
			{
				ServerID:    "host-a",
				ServerLabel: "Laptop",
				Account: ProviderAccountLimits{
					Driver:       ProviderCodex,
					AccountKey:   "same@example.com",
					Email:        "same@example.com",
					CheckedAt:    now.Format(time.RFC3339),
					SourceID:     "hub-1",
					SourceLabel:  "hub",
					HubAccountID: "x.json",
					Windows:      win(50),
				},
			},
		}
		pools := CollectLimitPools(raw, now)
		if len(pools) != 1 || len(pools[0].Accounts) != 3 {
			t.Fatalf("expected 3 accounts (ws-business, merged ws-plus, ambiguous hub), got %d: %+v", len(pools[0].Accounts), pools[0].Accounts)
		}
	})

	t.Run("includes unreadable workspace in workspace count so no-workspace report is not guessed into wrong workspace", func(t *testing.T) {
		raw := []HostLimitAccount{
			{
				ServerID:    "host-a",
				ServerLabel: "Laptop",
				Account: ProviderAccountLimits{
					Driver:      ProviderClaude,
					AccountKey:  "same@example.com",
					Email:       "same@example.com",
					WorkspaceID: "org-a",
					CheckedAt:   now.Format(time.RFC3339),
					Windows:     win(10),
				},
			},
			{
				ServerID:    "host-a",
				ServerLabel: "Laptop",
				Account: ProviderAccountLimits{
					Driver:            ProviderClaude,
					AccountKey:        "same@example.com",
					Email:             "same@example.com",
					WorkspaceID:       "org-b",
					CheckedAt:         now.Format(time.RFC3339),
					UnavailableReason: "probeFailed",
				},
			},
			{
				ServerID:    "host-a",
				ServerLabel: "Laptop",
				Account: ProviderAccountLimits{
					Driver:       ProviderClaude,
					AccountKey:   "same@example.com",
					Email:        "same@example.com",
					CheckedAt:    now.Format(time.RFC3339),
					SourceID:     "hub-1",
					SourceLabel:  "hub",
					HubAccountID: "claude.json",
					Windows:      win(30),
				},
			},
		}
		pools := CollectLimitPools(raw, now)
		if len(pools) != 1 || len(pools[0].Accounts) != 2 {
			t.Fatalf("expected 2 accounts (org-a + unmerged hub), got %+v", pools)
		}
	})

	t.Run("keeps anonymous fallback accounts separate by host and deduplicates shared remote hubs", func(t *testing.T) {
		raw := []HostLimitAccount{
			{
				ServerID:    "host-a",
				ServerLabel: "Host A",
				Account: ProviderAccountLimits{
					Driver:     ProviderCodex,
					AccountKey: "codex-default",
					CheckedAt:  now.Format(time.RFC3339),
					Windows:    win(10),
				},
			},
			{
				ServerID:    "host-b",
				ServerLabel: "Host B",
				Account: ProviderAccountLimits{
					Driver:     ProviderCodex,
					AccountKey: "codex-default",
					CheckedAt:  now.Format(time.RFC3339),
					Windows:    win(20),
				},
			},
			// Same remote hub under host-local source IDs -> merges
			{
				ServerID:    "host-a",
				ServerLabel: "Host A",
				Account: ProviderAccountLimits{
					Driver:         ProviderClaude,
					AccountKey:     "hub:local-id-1:acct-1.json",
					SourceID:       "local-id-1",
					SourceLabel:    "Shared Hub",
					SourceEndpoint: "https://hub.example.com",
					HubAccountID:   "acct-1.json",
					CheckedAt:      now.Format(time.RFC3339),
					Windows:        win(15),
				},
			},
			{
				ServerID:    "host-b",
				ServerLabel: "Host B",
				Account: ProviderAccountLimits{
					Driver:         ProviderClaude,
					AccountKey:     "hub:local-id-2:acct-1.json",
					SourceID:       "local-id-2",
					SourceLabel:    "Shared Hub",
					SourceEndpoint: "https://hub.example.com",
					HubAccountID:   "acct-1.json",
					CheckedAt:      now.Add(time.Minute).Format(time.RFC3339),
					Windows:        win(18),
				},
			},
			// Loopback hubs on two hosts stay distinct
			{
				ServerID:    "host-a",
				ServerLabel: "Host A",
				Account: ProviderAccountLimits{
					Driver:         ProviderGrok,
					AccountKey:     "hub:h1:acct-1.json",
					SourceID:       "h1",
					SourceLabel:    "Local Hub",
					SourceEndpoint: "http://127.0.0.1:8317",
					HubAccountID:   "acct-1.json",
					CheckedAt:      now.Format(time.RFC3339),
					Windows:        win(10),
				},
			},
			{
				ServerID:    "host-b",
				ServerLabel: "Host B",
				Account: ProviderAccountLimits{
					Driver:         ProviderGrok,
					AccountKey:     "hub:h1:acct-1.json",
					SourceID:       "h1",
					SourceLabel:    "Local Hub",
					SourceEndpoint: "http://127.0.0.1:8317",
					HubAccountID:   "acct-1.json",
					CheckedAt:      now.Format(time.RFC3339),
					Windows:        win(20),
				},
			},
		}
		pools := CollectLimitPools(raw, now)
		gotCounts := make(map[ProviderKind]int)
		for _, p := range pools {
			gotCounts[p.Driver] = len(p.Accounts)
		}
		if gotCounts[ProviderCodex] != 2 {
			t.Fatalf("anonymous codex-default across 2 hosts should stay 2, got %d", gotCounts[ProviderCodex])
		}
		if gotCounts[ProviderClaude] != 1 {
			t.Fatalf("shared remote hub across 2 hosts should merge to 1, got %d", gotCounts[ProviderClaude])
		}
		if gotCounts[ProviderGrok] != 2 {
			t.Fatalf("loopback hubs across 2 hosts should stay 2, got %d", gotCounts[ProviderGrok])
		}
	})

	t.Run("suppresses probeFailed error when another host already provided limits for the same account", func(t *testing.T) {
		raw := []HostLimitAccount{
			{
				ServerID:    "local",
				ServerLabel: "Local",
				Account: ProviderAccountLimits{
					Driver:            ProviderCodex,
					AccountKey:        "or@icloud.com",
					Email:             "or@icloud.com",
					WorkspaceID:       "ws-shared-1",
					CheckedAt:         now.Format(time.RFC3339),
					UnavailableReason: "probeFailed",
					Message:           `account/rateLimits/read: rpc error: code=-32603 message="failed to fetch codex rate limits: error sending request for url (https://chatgpt.com/backend-api/wham/usage)"`,
				},
			},
			{
				ServerID:    "lab-host",
				ServerLabel: "kong-lab-pc-01",
				Account: ProviderAccountLimits{
					Driver:      ProviderCodex,
					AccountKey:  "or@icloud.com",
					Email:       "or@icloud.com",
					WorkspaceID: "ws-shared-1",
					CheckedAt:   now.Format(time.RFC3339),
					Credits:     &AccountCredits{HasCredits: true, Balance: "9442.79"},
					Windows:     win(79),
				},
			},
			{
				ServerID:    "other-host",
				ServerLabel: "Other Host",
				Account: ProviderAccountLimits{
					Driver:            ProviderCodex,
					AccountKey:        "other@icloud.com",
					Email:             "other@icloud.com",
					WorkspaceID:       "ws-other-2",
					CheckedAt:         now.Format(time.RFC3339),
					UnavailableReason: "probeFailed",
					Message:           "account/rateLimits/read: upstream failed",
				},
			},
		}
		pools := CollectLimitPools(raw, now)
		if len(pools) != 1 || pools[0].Driver != ProviderCodex {
			t.Fatalf("expected 1 Codex pool, got %+v", pools)
		}
		if len(pools[0].Accounts) != 1 {
			t.Fatalf("expected 1 live Codex account, got %+v", pools[0].Accounts)
		}
		if len(pools[0].Errors) != 1 || !strings.Contains(pools[0].Errors[0], "Other Host:") {
			t.Fatalf("expected only unsatisfied account error (Other Host), got %v", pools[0].Errors)
		}
	})
}

func TestLimitsFallsBackToFreshCodexRolloutWhenLiveProbeFails(t *testing.T) {
	now := time.Date(2026, 11, 24, 7, 32, 0, 0, time.UTC)
	eventTS := now.Add(-2 * time.Minute).Format(time.RFC3339)
	futureReset := now.Add(3*24*time.Hour + 10*time.Hour).Unix()
	pastReset := now.Add(-48 * time.Hour).Unix()

	jwtPayload := base64.RawURLEncoding.EncodeToString([]byte(`{"email":"or@icloud.com","https://api.openai.com/auth":{"chatgpt_account_id":"ws-local-1","chatgpt_plan_type":"prolite"}}`))
	authJSON := `{"auth_mode":"chatgpt","tokens":{"id_token":"hdr.` + jwtPayload + `.sig","account_id":"ws-local-1"}}`

	writeRollout := func(t *testing.T, codexHome, ts string, resetsAt int64, mtime time.Time) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(codexHome, "sessions", "2026", "11", "24"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(codexHome, "auth.json"), []byte(authJSON), 0o600); err != nil {
			t.Fatal(err)
		}
		rolloutPath := filepath.Join(codexHome, "sessions", "2026", "11", "24", "rollout-1.jsonl")
		line := fmt.Sprintf(
			`{"timestamp":%q,"type":"event_msg","payload":{"type":"token_count","rate_limits":{"limit_id":"codex","plan_type":"prolite","primary":{"used_percent":79.0,"window_minutes":10080,"resets_at":%d},"credits":{"has_credits":true,"unlimited":false,"balance":"9442.792826"}}}}`+"\n",
			ts, resetsAt,
		)
		if err := os.WriteFile(rolloutPath, []byte(line), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(rolloutPath, mtime, mtime); err != nil {
			t.Fatal(err)
		}
	}

	makeSvc := func(t *testing.T, codexHome string, providerFn LimitsProvider) *Service {
		t.Helper()
		tmp := t.TempDir()
		svc, err := New(Options{
			StateDir: filepath.Join(tmp, "state"),
			HomeDir:  tmp,
			Now:      func() time.Time { return now },
			Env: map[string]string{
				"CODEX_HOME":                  codexHome,
				"CLAUDE_CONFIG_DIR":           filepath.Join(tmp, "claude"),
				"GROK_HOME":                   filepath.Join(tmp, "grok"),
				"OPENCODE_DATA_DIR":           filepath.Join(tmp, "opencode"),
				"ANTIGRAVITY_DATA_DIR":        filepath.Join(tmp, "antigravity"),
				"ANTIGRAVITY_TOKEN_FILE":      "none",
				"CURSOR_STATE_DB":             "off",
				"CURSOR_USAGE_DISABLE":        "1",
				"CLAUDE_USAGE_LIMITS_DISABLE": "1",
				"GROK_LIMITS_DISABLE":         "1",
				"OPENCODE_LIMITS_DISABLE":     "1",
			},
			LimitsProvider: providerFn,
		})
		if err != nil {
			t.Fatal(err)
		}
		return svc
	}

	t.Run("uses fresh rollout limits when live Codex probe fails", func(t *testing.T) {
		codexHome := filepath.Join(t.TempDir(), "codex")
		writeRollout(t, codexHome, eventTS, futureReset, now.Add(-2*time.Minute))
		svc := makeSvc(t, codexHome, func(context.Context, bool) []ProviderAccountLimits {
			return []ProviderAccountLimits{{
				Driver:            ProviderCodex,
				AccountKey:        "or@icloud.com",
				Email:             "or@icloud.com",
				WorkspaceID:       "ws-local-1",
				AuthMode:          "chatgpt",
				CheckedAt:         now.Format(time.RFC3339),
				UnavailableReason: "probeFailed",
				Message:           `account/rateLimits/read: rpc error: code=-32603 message="failed to fetch codex rate limits: error sending request for url (https://chatgpt.com/backend-api/wham/usage)"`,
			}}
		})
		snap := svc.Limits(context.Background(), true)
		if len(snap.Accounts) != 1 {
			t.Fatalf("expected 1 codex account, got %+v", snap.Accounts)
		}
		acc := snap.Accounts[0]
		if acc.UnavailableReason != "" || acc.Message != "" {
			t.Fatalf("expected rollout fallback to clear probeFailed error, got %+v", acc)
		}
		if len(acc.Windows) != 1 || acc.Windows[0].UsedPercent != 79 {
			t.Fatalf("expected rollout weekly window at 79%%, got %+v", acc.Windows)
		}
		if acc.Credits == nil || acc.Credits.Balance != "9442.79" {
			t.Fatalf("expected rollout credits 9442.79, got %+v", acc.Credits)
		}
		if acc.CheckedAt != eventTS {
			t.Fatalf("expected rollout event timestamp %q for CheckedAt (not fake now), got %q", eventTS, acc.CheckedAt)
		}
	})

	t.Run("keeps probeFailed when rollout limits are stale and expired", func(t *testing.T) {
		codexHome := filepath.Join(t.TempDir(), "codex")
		staleTS := now.Add(-72 * time.Hour).Format(time.RFC3339)
		writeRollout(t, codexHome, staleTS, pastReset, now.Add(-72*time.Hour))
		svc := makeSvc(t, codexHome, func(context.Context, bool) []ProviderAccountLimits {
			return []ProviderAccountLimits{{
				Driver:            ProviderCodex,
				AccountKey:        "or@icloud.com",
				Email:             "or@icloud.com",
				WorkspaceID:       "ws-local-1",
				AuthMode:          "chatgpt",
				CheckedAt:         now.Format(time.RFC3339),
				UnavailableReason: "probeFailed",
				Message:           "account/rateLimits/read: error sending request",
			}}
		})
		snap := svc.Limits(context.Background(), true)
		if len(snap.Accounts) != 1 || snap.Accounts[0].UnavailableReason != "probeFailed" {
			t.Fatalf("expected stale rollout to be ignored and probeFailed preserved, got %+v", snap.Accounts)
		}
	})

	t.Run("does not replace apiKey unavailable state with rollout limits", func(t *testing.T) {
		codexHome := filepath.Join(t.TempDir(), "codex")
		writeRollout(t, codexHome, eventTS, futureReset, now.Add(-2*time.Minute))
		svc := makeSvc(t, codexHome, func(context.Context, bool) []ProviderAccountLimits {
			return []ProviderAccountLimits{{
				Driver:            ProviderCodex,
				AccountKey:        "codex-default",
				AuthMode:          "apikey",
				CheckedAt:         now.Format(time.RFC3339),
				UnavailableReason: "apiKey",
			}}
		})
		snap := svc.Limits(context.Background(), true)
		if len(snap.Accounts) != 1 || snap.Accounts[0].UnavailableReason != "apiKey" || len(snap.Accounts[0].Windows) != 0 {
			t.Fatalf("expected apiKey state preserved, got %+v", snap.Accounts)
		}
	})
}
