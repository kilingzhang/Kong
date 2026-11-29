package usagesvc

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
	"kong/internal/kongproto"
)

func TestAllProvidersOrderAndModelFilter(t *testing.T) {
	wantOrder := []kongproto.ProviderKind{
		kongproto.ProviderCodex,
		kongproto.ProviderClaude,
		kongproto.ProviderGrok,
		kongproto.ProviderCursor,
		kongproto.ProviderOpenCode,
		kongproto.ProviderAntigravity,
		kongproto.ProviderPi,
		kongproto.ProviderMuse,
	}
	if !slices.Equal(kongproto.AllProviders, wantOrder) {
		t.Fatalf("AllProviders = %v, want %v", kongproto.AllProviders, wantOrder)
	}

	tmp := t.TempDir()
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)

	codexDir := filepath.Join(tmp, "codex", "sessions", "2026", "11", "18")
	museDir := filepath.Join(tmp, "muse", "sessions", "2026", "11", "18", "s-filter")
	if err := os.MkdirAll(codexDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(museDir, 0o755); err != nil {
		t.Fatal(err)
	}

	tsISO := now.Add(-10 * time.Minute).Format(time.RFC3339)
	agentLines := `{"timestamp":"` + tsISO + `","type":"turn_context","payload":{"turn_id":"t1","model":"gpt-5.4"}}` + "\n" +
		`{"timestamp":"` + tsISO + `","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":100,"output_tokens":20,"total_tokens":120}}}}` + "\n"
	if err := os.WriteFile(filepath.Join(codexDir, "rollout-1.jsonl"), []byte(agentLines), 0o644); err != nil {
		t.Fatal(err)
	}

	us := now.Add(-5 * time.Minute).UnixMicro()
	museLines := fmt.Sprintf(
		`{"schema_version":1,"record_type":"event","payload_type":"runtime.session","payload_schema_version":1,"id":"e1","recorded_at":%d,"stream":{"kind":"session","id":"ms-1"},"payload":{"event":{"kind":"model_completed","model":"gpt-5.4","usage":{"input_tokens":200,"output_tokens":50}}}}`+"\n"+
			`{"schema_version":1,"record_type":"event","payload_type":"runtime.session","payload_schema_version":1,"id":"e2","recorded_at":%d,"stream":{"kind":"session","id":"ms-1"},"payload":{"event":{"kind":"model_completed","model":"muse-secret-1","usage":{"input_tokens":400,"output_tokens":50}}}}`+"\n",
		us, us+1000,
	)
	if err := os.WriteFile(filepath.Join(museDir, "session.jsonl"), []byte(museLines), 0o644); err != nil {
		t.Fatal(err)
	}

	svc, err := New(Options{
		StateDir: filepath.Join(tmp, "state"),
		HostID:   "hostid:filter",
		HomeDir:  tmp,
		Env: map[string]string{
			"CODEX_HOME":           filepath.Join(tmp, "codex"),
			"CLAUDE_CONFIG_DIR":    filepath.Join(tmp, "claude-none"),
			"GROK_HOME":            filepath.Join(tmp, "grok-none"),
			"OPENCODE_DATA_DIR":    filepath.Join(tmp, "oc-none"),
			"MUSE_HOME":            filepath.Join(tmp, "muse"),
			"CURSOR_STATE_DB":      "off",
			"CURSOR_USAGE_DISABLE": "1",
			"ANTIGRAVITY_DATA_DIR": filepath.Join(tmp, "agy-none"),
			"PI_CODING_AGENT_DIR":  filepath.Join(tmp, "pi-none"),
		},
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}

	alias := "aliased-gpt"
	_, _, err = svc.UpdateSettings(kongproto.UsageSettingsPatch{
		ModelAliases: map[string]*string{"muse-secret-1": &alias},
	})
	if err != nil {
		t.Fatal(err)
	}

	w := kongproto.MakeWindow(7, now, time.UTC)

	// Exclude applies to raw model ID BEFORE ModelAliases rewrites "muse-secret-1" -> "aliased-gpt".
	inExcl := w.ToInput(false)
	inExcl.ModelFilter = &kongproto.UsageModelFilter{
		Exclude: []kongproto.UsageModelSelector{{Provider: "muse", Model: "muse-secret-1"}},
	}
	sumExcl, err := svc.GetSummary(context.Background(), inExcl)
	if err != nil {
		t.Fatal(err)
	}
	mergedExcl := kongproto.MergeSummaries([]kongproto.EnvSummaryInput{{ServerID: "local", ServerLabel: "Local", Summary: sumExcl}}, nil)
	if mergedExcl.Totals.Total() != 120+250 {
		t.Fatalf("expected Exclude to drop raw muse-secret-1 leaving 370 tokens, got %d", mergedExcl.Totals.Total())
	}

	// Include scoped to muse + gpt-5.4 excludes codex's gpt-5.4.
	inIncl := w.ToInput(false)
	inIncl.ModelFilter = &kongproto.UsageModelFilter{
		Include: []kongproto.UsageModelSelector{{Provider: "muse", Model: "gpt-5.4"}},
	}
	sumIncl, err := svc.GetSummary(context.Background(), inIncl)
	if err != nil {
		t.Fatal(err)
	}
	mergedIncl := kongproto.MergeSummaries([]kongproto.EnvSummaryInput{{ServerID: "local", ServerLabel: "Local", Summary: sumIncl}}, nil)
	if mergedIncl.Totals.Total() != 250 || mergedIncl.Providers[kongproto.ProviderCodex].Totals.Total() != 0 {
		t.Fatalf("expected provider-scoped Include to isolate 250 muse tokens, got %+v", mergedIncl.Providers)
	}
}

func TestMuseReaderAndIncrementalCache(t *testing.T) {
	tmp := t.TempDir()
	now := time.Date(2026, 11, 18, 14, 0, 0, 0, time.UTC)
	sessDir := filepath.Join(tmp, "muse", "sessions", "2026", "11", "18", "sess-1")
	if err := os.MkdirAll(sessDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sessFile := filepath.Join(sessDir, "session.jsonl")
	us := now.Add(-20 * time.Minute).UnixMicro()
	initial := strings.Join([]string{
		fmt.Sprintf(`{"schema_version":1,"record_type":"event","payload_type":"runtime.session","payload_schema_version":1,"id":"dup-1","recorded_at":%d,"stream":{"kind":"session","id":"s1"},"payload":{"source_run_record_id":"run-1","event":{"kind":"model_completed","model":"claude-sonnet-4-6","usage":{"input_tokens":100,"cache_read_tokens":20,"output_tokens":40}}}}`, us),
		fmt.Sprintf(`{"schema_version":1,"record_type":"event","payload_type":"runtime.session","payload_schema_version":1,"id":"dup-2","recorded_at":%d,"stream":{"kind":"session","id":"s1"},"payload":{"source_run_record_id":"run-1","event":{"kind":"model_completed","model":"claude-sonnet-4-6","usage":{"input_tokens":200,"cache_read_tokens":50,"output_tokens":80}}}}`, us+1000),
		fmt.Sprintf(`{"schema_version":1,"record_type":"event","payload_type":"runtime.session","payload_schema_version":3,"id":"rev-1","recorded_at":%d,"stream":{"kind":"session","id":"s1"},"payload":{"event":{"kind":"automated_review_completed","model":{"model_id":"gpt-5.4"},"usage":{"input_tokens":300,"cache_write_tokens":40,"output_tokens":100}}}}`, us+2000),
		fmt.Sprintf(`{"schema_version":1,"record_type":"event","payload_type":"runtime.session","payload_schema_version":1,"id":"skip-1","recorded_at":%d,"stream":{"kind":"session","id":"s1"},"payload":{"event":{"kind":"session_started"}}}`, us+3000),
	}, "\n") + "\n"
	if err := os.WriteFile(sessFile, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}

	svc, err := New(Options{
		StateDir: filepath.Join(tmp, "state"),
		HostID:   "hostid:muse",
		HomeDir:  tmp,
		Env: map[string]string{
			"CODEX_HOME":           filepath.Join(tmp, "none"),
			"CLAUDE_CONFIG_DIR":    filepath.Join(tmp, "none"),
			"GROK_HOME":            filepath.Join(tmp, "none"),
			"OPENCODE_DATA_DIR":    filepath.Join(tmp, "none"),
			"MUSE_HOME":            filepath.Join(tmp, "muse"),
			"CURSOR_STATE_DB":      "off",
			"CURSOR_USAGE_DISABLE": "1",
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
	m1 := kongproto.MergeSummaries([]kongproto.EnvSummaryInput{{ServerID: "local", ServerLabel: "Local", Summary: sum1}}, nil)
	// run-1 keeps 200 in (50 cached, 150 uncached) + 80 out = 280; rev-1 has 300 in (40 write, 260 uncached) + 100 out = 400 -> 680 total
	if m1.Providers[kongproto.ProviderMuse].Totals.Total() != 680 {
		t.Fatalf("expected 680 Muse tokens after run dedup, got %+v", m1.Providers[kongproto.ProviderMuse])
	}

	// Append a new completed event and verify incremental resume updates totals.
	f, err := os.OpenFile(sessFile, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(fmt.Sprintf(`{"schema_version":1,"record_type":"event","payload_type":"runtime.session","payload_schema_version":1,"id":"ev-4","recorded_at":%d,"stream":{"kind":"session","id":"s1"},"payload":{"event":{"kind":"model_completed","model":"gpt-5.4","usage":{"input_tokens":100,"output_tokens":20}}}}`+"\n", us+4000))
	_ = f.Close()

	sum2, err := svc.GetSummary(context.Background(), w.ToInput(false))
	if err != nil {
		t.Fatal(err)
	}
	m2 := kongproto.MergeSummaries([]kongproto.EnvSummaryInput{{ServerID: "local", ServerLabel: "Local", Summary: sum2}}, nil)
	if m2.Providers[kongproto.ProviderMuse].Totals.Total() != 800 {
		t.Fatalf("expected 800 Muse tokens after incremental append, got %d", m2.Providers[kongproto.ProviderMuse].Totals.Total())
	}
}

func TestOpenCodeSQLiteWALForkBoundaryAndFreePricing(t *testing.T) {
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 CLI required")
	}

	tmp := t.TempDir()
	ocDir := filepath.Join(tmp, "opencode")
	legDir := filepath.Join(ocDir, "storage", "message", "sess-leg")
	if err := os.MkdirAll(legDir, 0o755); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 11, 18, 16, 0, 0, 0, time.UTC)
	tsMs := now.Add(-30 * time.Minute).UnixMilli()

	// Build WAL SQLite database in staging dir so -wal frames remain uncommitted in WAL.
	walStage := filepath.Join(tmp, "wal-stage")
	_ = os.MkdirAll(walStage, 0o755)
	stageDB := filepath.Join(walStage, "opencode.db")
	targetDB := filepath.Join(ocDir, "opencode.db")

	sql := fmt.Sprintf(`
PRAGMA journal_mode=WAL;
CREATE TABLE session_v2 (
	id TEXT PRIMARY KEY,
	fork_session_id TEXT,
	time_created INTEGER,
	fork_boundary TEXT
);
CREATE TABLE session_message (
	id TEXT PRIMARY KEY,
	session_id TEXT,
	type TEXT,
	time_created INTEGER,
	time_updated INTEGER,
	data TEXT,
	seq INTEGER
);
INSERT INTO session_v2 VALUES ('sess-parent', NULL, %d, NULL);
INSERT INTO session_v2 VALUES ('sess-fork', 'sess-parent', %d, '{"type":"through","messageID":"m2"}');
INSERT INTO session_message VALUES ('m1', 'sess-parent', 'assistant', %d, %d, '{"role":"assistant","providerID":"opencode","modelID":"big-pickle-free","cost":0,"tokens":{"input":500,"output":100}}', 1);
INSERT INTO session_message VALUES ('m2', 'sess-parent', 'assistant', %d, %d, '{"role":"assistant","providerID":"opencode-go","modelID":"claude-sonnet-4-6","tokens":{"input":100,"output":50}}', 2);
INSERT INTO session_message VALUES ('m3', 'sess-parent', 'assistant', %d, %d, '{"role":"assistant","providerID":"opencode","modelID":"claude-sonnet-4-6","tokens":{"input":50,"output":10}}', 3);
INSERT INTO session_message VALUES ('mf1', 'sess-fork', 'assistant', %d, %d, '{"role":"assistant","providerID":"opencode","modelID":"big-pickle-free","cost":0,"tokens":{"input":500,"output":100}}', 1);
INSERT INTO session_message VALUES ('mf2', 'sess-fork', 'assistant', %d, %d, '{"role":"assistant","providerID":"opencode-go","modelID":"claude-sonnet-4-6","tokens":{"input":100,"output":50}}', 2);
INSERT INTO session_message VALUES ('mf4', 'sess-fork', 'assistant', %d, %d, '{"role":"assistant","providerID":"opencode","modelID":"gpt-5.4","tokens":{"input":200,"output":25}}', 4);
`, tsMs, tsMs+1000, tsMs, tsMs, tsMs+100, tsMs+100, tsMs+200, tsMs+200, tsMs, tsMs, tsMs+100, tsMs+100, tsMs+300, tsMs+300)

	cmd := exec.Command("sqlite3", stageDB)
	cmd.Stdin = strings.NewReader(sql)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("sqlite3 failed: %v\n%s", err, string(out))
	}
	// Stage uncommitted WAL frame in stageDB-wal.
	walCmd := exec.Command("sqlite3", stageDB, fmt.Sprintf(
		`PRAGMA wal_autocheckpoint=0; INSERT INTO session_message VALUES ('m-wal', 'sess-parent', 'assistant', %d, %d, '{"role":"assistant","providerID":"opencode","modelID":"gpt-5.4","tokens":{"input":300,"output":40}}', 5);`,
		tsMs+400, tsMs+400,
	))
	if out, err := walCmd.CombinedOutput(); err != nil {
		t.Fatalf("sqlite3 wal insert failed: %v\n%s", err, string(out))
	}
	for _, suf := range []string{"", "-wal"} {
		if raw, err := os.ReadFile(stageDB + suf); err == nil {
			if wErr := os.WriteFile(targetDB+suf, raw, 0o644); wErr != nil {
				t.Fatal(wErr)
			}
		}
	}

	// Legacy JSON: one duplicate of DB message 'm1' and one distinct legacy message 'leg-1'.
	dupLeg := fmt.Sprintf(`{"id":"m1","sessionID":"sess-parent","role":"assistant","modelID":"big-pickle-free","providerID":"opencode","time":{"created":%d},"tokens":{"input":500,"output":100}}`, tsMs)
	uniqLeg := fmt.Sprintf(`{"id":"leg-1","sessionID":"sess-leg","role":"assistant","modelID":"gpt-5.4","providerID":"opencode","time":{"created":%d},"tokens":{"input":70,"output":30}}`, tsMs+500)
	_ = os.WriteFile(filepath.Join(legDir, "m1.json"), []byte(dupLeg), 0o644)
	_ = os.WriteFile(filepath.Join(legDir, "leg-1.json"), []byte(uniqLeg), 0o644)

	svc, err := New(Options{
		StateDir: filepath.Join(tmp, "state"),
		HostID:   "hostid:oc",
		HomeDir:  tmp,
		Env: map[string]string{
			"CODEX_HOME":           filepath.Join(tmp, "none"),
			"CLAUDE_CONFIG_DIR":    filepath.Join(tmp, "none"),
			"GROK_HOME":            filepath.Join(tmp, "none"),
			"OPENCODE_DATA_DIR":    ocDir,
			"MUSE_HOME":            filepath.Join(tmp, "none"),
			"CURSOR_STATE_DB":      "off",
			"CURSOR_USAGE_DISABLE": "1",
		},
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}

	sum, err := svc.GetSummary(context.Background(), kongproto.MakeWindow(7, now, time.UTC).ToInput(false))
	if err != nil {
		t.Fatal(err)
	}
	merged := kongproto.MergeSummaries([]kongproto.EnvSummaryInput{{ServerID: "local", ServerLabel: "Local", Summary: sum}}, nil)
	oc := merged.Providers[kongproto.ProviderOpenCode]
	// Unique messages: m1(600) + m2(150) + m3(60) + mf4(225) + m-wal(340) + leg-1(100) = 1475 tokens
	// (mf1 & mf2 are pre-fork boundary duplicates; legacy m1 duplicates DB m1).
	if oc.Totals.Total() != 1475 {
		t.Fatalf("expected 1475 OpenCode tokens (fork_boundary + WAL + legacy dedup), got %+v", oc)
	}
	for _, m := range merged.Models {
		if m.Provider == kongproto.ProviderOpenCode && m.Model == "big-pickle-free" {
			if m.CostUSD != 0 || m.IsCostUnknown() {
				t.Fatalf("expected -free model cost to resolve to known $0, got %+v", m)
			}
		}
	}
}

func TestCursorScannerAndLimitsProbeAndDupSuppression(t *testing.T) {
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 CLI required")
	}

	tmp := t.TempDir()
	now := time.Date(2026, 11, 18, 17, 0, 0, 0, time.UTC)
	tsMs := now.Add(-20 * time.Minute).UnixMilli()

	// Build unencrypted SQLite ItemTable as Cursor state.vscdb.
	stateDB := filepath.Join(tmp, "state.vscdb")
	cmd := exec.Command("sqlite3", stateDB, `
CREATE TABLE ItemTable (key TEXT UNIQUE ON CONFLICT REPLACE, value BLOB);
INSERT INTO ItemTable VALUES ('cursorAuth/accessToken', 'cursor-tok-1');
INSERT INTO ItemTable VALUES ('cursorAuth/cachedEmail', 'cursor@example.com');
INSERT INTO ItemTable VALUES ('cursorAuth/stripeMembershipType', 'pro');
`)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("sqlite3 state.vscdb failed: %v\n%s", err, string(out))
	}

	cursorCfg := filepath.Join(tmp, "cursor-cfg")
	_ = os.MkdirAll(cursorCfg, 0o755)
	_ = os.WriteFile(filepath.Join(cursorCfg, "cli-config.json"), []byte(`{"authInfo":{"email":"cursor@example.com"}}`), 0o644)

	var periodMode string = "three"
	var apiHits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiHits++
		if r.Header.Get("Authorization") != "Bearer cursor-tok-1" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/GetTeams"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"teams": []map[string]any{{"id": 42}},
			})
		case strings.HasSuffix(r.URL.Path, "/GetMe"):
			_ = json.NewEncoder(w).Encode(map[string]any{"userId": 7})
		case strings.HasSuffix(r.URL.Path, "/GetFilteredUsageEvents"):
			var req struct {
				TeamID *int64 `json:"teamId"`
				Page   int    `json:"page"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.TeamID != nil {
				// Team scope: 1000 items on page 1 + overlapping item 999 repeated + item 1000 on page 2.
				makeEv := func(idx int) map[string]any {
					return map[string]any{
						"timestamp":      tsMs + int64(idx),
						"model":          "cursor-small",
						"conversationId": fmt.Sprintf("conv-%d", idx),
						"tokenUsage": map[string]any{
							"inputTokens":  10,
							"outputTokens": 5,
							"totalCents":   0.5,
						},
					}
				}
				if req.Page == 1 {
					evs := make([]map[string]any, 0, cursorPageSize)
					for i := 0; i < cursorPageSize; i++ {
						evs = append(evs, makeEv(i))
					}
					_ = json.NewEncoder(w).Encode(map[string]any{
						"totalUsageEventsCount": cursorPageSize + 1,
						"usageEventsDisplay":    evs,
					})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"totalUsageEventsCount": cursorPageSize + 1,
					"usageEventsDisplay":    []map[string]any{makeEv(cursorPageSize - 1), makeEv(cursorPageSize)},
				})
				return
			}
			// Personal scope: 1 event.
			_ = json.NewEncoder(w).Encode(map[string]any{
				"totalUsageEventsCount": 1,
				"usageEventsDisplay": []map[string]any{{
					"timestamp":      tsMs,
					"model":          "grok-code-fast-1",
					"conversationId": "pers-1",
					"tokenUsage": map[string]any{
						"inputTokens":  100,
						"outputTokens": 25,
						"totalCents":   1.5,
					},
				}},
			})
		case strings.HasSuffix(r.URL.Path, "/GetCurrentPeriodUsage"):
			resetMs := now.Add(10 * 24 * time.Hour).UnixMilli()
			startMs := now.Add(-20 * 24 * time.Hour).UnixMilli()
			pu := map[string]any{}
			switch periodMode {
			case "three":
				pu["totalPercentUsed"] = 45.0
				pu["autoPercentUsed"] = 40.0
				pu["apiPercentUsed"] = 50.0
			case "dupTotal":
				pu["totalPercentUsed"] = 40.0
				pu["autoPercentUsed"] = 40.0
			case "soleTotal":
				pu["totalPercentUsed"] = 42.0
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"billingCycleStart": startMs,
				"billingCycleEnd":   resetMs,
				"planUsage":         pu,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	stateDir := filepath.Join(tmp, "state")
	svc, err := New(Options{
		StateDir:          stateDir,
		HostID:            "hostid:cursor",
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
			"MUSE_HOME":                   filepath.Join(tmp, "none"),
			"CURSOR_API_ENDPOINT":         srv.URL,
			"CURSOR_STATE_DB":             stateDB,
			"CURSOR_CONFIG_DIR":           cursorCfg,
		},
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}

	if got := cursorRateModel("grok-code-fast-1-thinking-high-fast"); got != "xai/grok-code-fast-1" {
		t.Fatalf("cursorRateModel = %q", got)
	}
	if ov := cursorBoundaryOverlap([]string{"a", "b", "c"}, []string{"b", "c", "d"}); ov != 2 {
		t.Fatalf("cursorBoundaryOverlap = %d, want 2", ov)
	}

	sum, err := svc.GetSummary(context.Background(), kongproto.MakeWindow(7, now, time.UTC).ToInput(false))
	if err != nil {
		t.Fatal(err)
	}
	merged := kongproto.MergeSummaries([]kongproto.EnvSummaryInput{{ServerID: "local", ServerLabel: "Local", Summary: sum}}, nil)
	// Team scope: 1001 events * 15 tokens = 15015; Personal scope: 125 tokens => 15140 total.
	if merged.Providers[kongproto.ProviderCursor].Totals.Total() != 15140 {
		t.Fatalf("expected 15140 Cursor tokens across team KMP overlap + personal scope, got %+v", merged.Providers[kongproto.ProviderCursor])
	}
	if _, err := os.Stat(filepath.Join(stateDir, cursorAccountCacheFile)); err != nil {
		t.Fatalf("expected cursor account cache file written: %v", err)
	}

	// Verify cached Cursor summary read hits cache without another HTTP burst.
	hitsBefore := apiHits
	_, err = svc.GetSummary(context.Background(), kongproto.MakeWindow(7, now, time.UTC).ToInput(false))
	if err != nil || apiHits != hitsBefore {
		t.Fatalf("expected cached Cursor summary to reuse disk/mem cache (before=%d after=%d err=%v)", hitsBefore, apiHits, err)
	}

	// Verify 3-window duplicate total hiding, 2-window duplicate hiding, and sole total preservation.
	assertCursorPools := func(mode string, wantIDs []string) {
		t.Helper()
		periodMode = mode
		snap := svc.Limits(context.Background(), true)
		var hosts []kongproto.HostLimitAccount
		for _, a := range snap.Accounts {
			if a.Driver == kongproto.ProviderCursor {
				hosts = append(hosts, kongproto.HostLimitAccount{ServerID: "local", ServerLabel: "Local", Account: a})
			}
		}
		pools := kongproto.CollectLimitPools(hosts, now)
		if len(pools) != 1 {
			t.Fatalf("mode %s: expected 1 pool, got %+v", mode, pools)
		}
		var gotIDs []string
		for _, pw := range pools[0].Windows {
			gotIDs = append(gotIDs, pw.ID)
		}
		if !slices.Equal(gotIDs, wantIDs) {
			t.Fatalf("mode %s: pool window IDs = %v, want %v", mode, gotIDs, wantIDs)
		}
	}
	assertCursorPools("three", []string{"autoPercentUsed", "apiPercentUsed"})
	assertCursorPools("dupTotal", []string{"autoPercentUsed"})
	assertCursorPools("soleTotal", []string{"totalPercentUsed"})
}

func TestClaudeOAuthCedarEmberCLIProbeAndRedeem(t *testing.T) {
	tmp := t.TempDir()
	now := time.Date(2026, 11, 18, 18, 0, 0, 0, time.UTC)
	claudeDir := filepath.Join(tmp, "claude")
	_ = os.MkdirAll(claudeDir, 0o755)
	_ = os.WriteFile(filepath.Join(claudeDir, ".claude.json"), []byte(`{
		"oauthAccount": {
			"emailAddress": "claude@example.com",
			"organizationUuid": "org-uuid-1",
			"billingType": "max"
		}
	}`), 0o600)

	var resetResult = "reset"
	futureExp := now.Add(48 * time.Hour).Format(time.RFC3339)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer oauth-tok-1" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/oauth/usage":
			resp := map[string]any{
				"five_hour": map[string]any{"utilization": 85.0, "resets_at": now.Add(2 * time.Hour).Format(time.RFC3339)},
				"seven_day": map[string]any{"utilization": 30.0, "resets_at": now.Add(72 * time.Hour).Format(time.RFC3339)},
				"model_scoped": []map[string]any{{
					"display_name": "Sonnet",
					"utilization":  20.0,
					"resets_at":    now.Add(72 * time.Hour).Format(time.RFC3339),
				}},
			}
			if r.URL.Query().Get("cedar_ember") == "1" {
				resp["cedar_ember"] = map[string]any{
					"eligible":      true,
					"next_grant_id": "grant-session-1",
					"grants": []map[string]any{
						{
							"id":          "grant-session-1",
							"usable_now":  true,
							"resets_left": 2,
							"ends_at":     futureExp,
							"type":        "session",
							"clears":      []string{"five_hour"},
						},
						{
							"id":          "grant-full-1",
							"usable_now":  true,
							"resets_left": 1,
							"ends_at":     futureExp,
							"type":        "full",
							"clears":      []string{"five_hour", "seven_day"},
						},
					},
				}
			}
			_ = json.NewEncoder(w).Encode(resp)
		case "/api/organizations/org-uuid-1/reset_rate_limits":
			var body struct {
				Program string `json:"program"`
				GrantID string `json:"grant_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body.Program != "cedar_ember" || body.GrantID != "grant-session-1" {
				http.Error(w, "bad grant", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"result": resetResult})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	svc, err := New(Options{
		StateDir:          filepath.Join(tmp, "state1"),
		HostID:            "hostid:claude1",
		HomeDir:           tmp,
		HTTPClient:        srv.Client(),
		AllowNetworkFetch: true,
		Env: map[string]string{
			"CODEX_HOME":                  filepath.Join(tmp, "none"),
			"CLAUDE_CONFIG_DIR":           claudeDir,
			"CLAUDE_CODE_OAUTH_TOKEN":     "oauth-tok-1",
			"CLAUDE_OAUTH_USAGE_BASE_URL": srv.URL,
			"GROK_HOME":                   filepath.Join(tmp, "none"),
			"GROK_LIMITS_DISABLE":         "1",
			"OPENCODE_DATA_DIR":           filepath.Join(tmp, "none"),
			"OPENCODE_LIMITS_DISABLE":     "1",
			"MUSE_HOME":                   filepath.Join(tmp, "none"),
			"CURSOR_STATE_DB":             "off",
			"CURSOR_USAGE_DISABLE":        "1",
		},
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}

	snap := svc.Limits(context.Background(), true)
	if len(snap.Accounts) != 1 || snap.Accounts[0].Driver != kongproto.ProviderClaude {
		t.Fatalf("expected 1 Claude account, got %+v", snap.Accounts)
	}
	acc := snap.Accounts[0]
	if acc.ResetCredits == nil || acc.ResetCredits.AvailableCount != 3 || len(acc.ResetCredits.Options) < 2 || !acc.Redeemable {
		t.Fatalf("expected cedar_ember reset credits & options, got %+v", acc.ResetCredits)
	}

	res1, err := svc.ConsumeResetCredit(context.Background(), kongproto.ConsumeResetCreditInput{
		Driver:    kongproto.ProviderClaude,
		CreditID:  "grant-session-1",
		RequestID: "req-1",
	})
	if err != nil || res1.Outcome != "reset" {
		t.Fatalf("ConsumeResetCredit reset = (%+v, %v)", res1, err)
	}
	resetResult = "already_used"
	res2, err := svc.ConsumeResetCredit(context.Background(), kongproto.ConsumeResetCreditInput{
		Driver:    kongproto.ProviderClaude,
		CreditID:  "grant-session-1",
		RequestID: "req-2",
	})
	if err != nil || res2.Outcome != "alreadyRedeemed" {
		t.Fatalf("ConsumeResetCredit alreadyRedeemed = (%+v, %v)", res2, err)
	}

	// Test fake CLI stream-json fallback when OAuth token is absent (zero Keychain usage).
	stdinCapture := filepath.Join(tmp, "cli-stdin.log")
	binDir := filepath.Join(tmp, "bin")
	_ = os.MkdirAll(binDir, 0o755)
	fakeCLI := filepath.Join(binDir, "claude")
	script := fmt.Sprintf(`#!/usr/bin/env python3
import sys, json
with open(%q, "a") as log:
    for line in sys.stdin:
        log.write(line)
        log.flush()
        msg = json.loads(line)
        req = msg.get("request", {})
        sub = req.get("subtype")
        rid = msg.get("request_id")
        if sub == "initialize":
            print(json.dumps({"type":"control_response","response":{"subtype":"success","request_id":rid,"response":{"account":{"email":"cli@example.com","subscriptionType":"ultra","tokenSource":"oauth_cli","apiProvider":"firstParty"}}}}), flush=True)
        elif sub == "get_usage":
            print(json.dumps({"type":"control_response","response":{"subtype":"success","request_id":rid,"response":{"rate_limits_available":True,"subscription_type":"ultra","rate_limits":{"five_hour":{"utilization":62.0}}}}}), flush=True)
`, stdinCapture)
	if err := os.WriteFile(fakeCLI, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	svcCLI, err := New(Options{
		StateDir:          filepath.Join(tmp, "state2"),
		HostID:            "hostid:claude-cli",
		HomeDir:           tmp,
		ClaudeBinaryPath:  fakeCLI,
		AllowNetworkFetch: true,
		Env: map[string]string{
			"CODEX_HOME":              filepath.Join(tmp, "none"),
			"CLAUDE_CONFIG_DIR":       filepath.Join(tmp, "claude-empty"),
			"GROK_HOME":               filepath.Join(tmp, "none"),
			"GROK_LIMITS_DISABLE":     "1",
			"OPENCODE_DATA_DIR":       filepath.Join(tmp, "none"),
			"OPENCODE_LIMITS_DISABLE": "1",
			"MUSE_HOME":               filepath.Join(tmp, "none"),
			"CURSOR_STATE_DB":         "off",
			"CURSOR_USAGE_DISABLE":    "1",
		},
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	snapCLI := svcCLI.Limits(context.Background(), true)
	if len(snapCLI.Accounts) != 1 || snapCLI.Accounts[0].PlanType != "Ultra" || len(snapCLI.Accounts[0].Windows) != 1 {
		t.Fatalf("expected Claude CLI probe fallback Ultra account, got %+v", snapCLI.Accounts)
	}
	captured, _ := os.ReadFile(stdinCapture)
	if !strings.Contains(string(captured), `"skipBehaviors":true`) || !strings.Contains(string(captured), `"skip_behaviors":true`) {
		t.Fatalf("expected both skipBehaviors and skip_behaviors in CLI control_request, got %s", string(captured))
	}
}

func TestGrokAndOpenCodeGoLimits(t *testing.T) {
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 CLI required")
	}

	tmp := t.TempDir()
	now := time.Date(2026, 11, 18, 19, 0, 0, 0, time.UTC)

	grokMode := "ok"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/grok/billing":
			if grokMode == "privacy403" {
				w.WriteHeader(http.StatusForbidden)
				_, _ = io.WriteString(w, `{"error":"WKE=privacy-mode: privacy mode required"}`)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"config": map[string]any{
					"creditUsagePercent": 33.5,
					"currentPeriod": map[string]any{
						"type":  "monthly",
						"start": now.Add(-15 * 24 * time.Hour).Format(time.RFC3339),
						"end":   now.Add(15 * 24 * time.Hour).Format(time.RFC3339),
					},
				},
			})
		case "/zen/go/v1/usage":
			if r.Header.Get("Authorization") != "Bearer oc-go-key-1" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"usage": map[string]any{
					"rolling": map[string]any{"percent": 15.0, "resetsAt": now.Add(3 * time.Hour).Format(time.RFC3339)},
					"weekly":  map[string]any{"percent": 25.0, "resetsAt": now.Add(48 * time.Hour).Format(time.RFC3339)},
					"monthly": map[string]any{"percent": 40.0, "resetsAt": now.Add(15 * 24 * time.Hour).Format(time.RFC3339)},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	grokHome := filepath.Join(tmp, "grok")
	_ = os.MkdirAll(grokHome, 0o700)
	_ = os.WriteFile(filepath.Join(grokHome, "auth.json"), []byte(`{
		"https://accounts.x.ai/sign-in": {
			"key": "grok-oauth-1",
			"auth_mode": "oauth",
			"email": "grok@example.com"
		}
	}`), 0o600)

	ocDir := filepath.Join(tmp, "opencode")
	_ = os.MkdirAll(ocDir, 0o755)
	ocDB := filepath.Join(ocDir, "opencode.db")
	cmd := exec.Command("sqlite3", ocDB, `
CREATE TABLE credential (id TEXT, integration_id TEXT, active INTEGER, time_created INTEGER, value TEXT);
INSERT INTO credential VALUES ('cred-1', 'opencode-go', 1, 1000, '{"type":"key","key":"oc-go-key-1","metadata":{"server":"https://opencode.ai/console"}}');
`)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("sqlite3 opencode credential failed: %v\n%s", err, string(out))
	}

	svc, err := New(Options{
		StateDir:          filepath.Join(tmp, "state"),
		HostID:            "hostid:grok-oc",
		HomeDir:           tmp,
		HTTPClient:        srv.Client(),
		AllowNetworkFetch: true,
		Env: map[string]string{
			"CODEX_HOME":                  filepath.Join(tmp, "none"),
			"CLAUDE_CONFIG_DIR":           filepath.Join(tmp, "none"),
			"CLAUDE_USAGE_LIMITS_DISABLE": "1",
			"GROK_HOME":                   grokHome,
			"GROK_USAGE_URL":              srv.URL + "/grok/billing",
			"OPENCODE_DATA_DIR":           ocDir,
			"OPENCODE_DB":                 ocDB,
			"OPENCODE_GO_USAGE_URL":       srv.URL + "/zen/go/v1/usage",
			"MUSE_HOME":                   filepath.Join(tmp, "none"),
			"CURSOR_STATE_DB":             "off",
			"CURSOR_USAGE_DISABLE":        "1",
		},
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}

	snap := svc.Limits(context.Background(), true)
	var gotGrok, gotOC *kongproto.ProviderAccountLimits
	for i := range snap.Accounts {
		switch snap.Accounts[i].Driver {
		case kongproto.ProviderGrok:
			gotGrok = &snap.Accounts[i]
		case kongproto.ProviderOpenCode:
			gotOC = &snap.Accounts[i]
		}
	}
	if gotGrok == nil || len(gotGrok.Windows) != 1 || math.Abs(gotGrok.Windows[0].UsedPercent-33.5) > 0.01 {
		t.Fatalf("expected Grok 33.5%% monthly window, got %+v", gotGrok)
	}
	if gotOC == nil || len(gotOC.Windows) != 3 || gotOC.Windows[0].ID != "go_rolling" {
		t.Fatalf("expected 3 OpenCode Go windows, got %+v", gotOC)
	}

	grokMode = "privacy403"
	snap403 := svc.Limits(context.Background(), true)
	var errGrok *kongproto.ProviderAccountLimits
	for i := range snap403.Accounts {
		if snap403.Accounts[i].Driver == kongproto.ProviderGrok {
			errGrok = &snap403.Accounts[i]
		}
	}
	if errGrok == nil || errGrok.UnavailableReason != "probeFailed" || !strings.Contains(errGrok.Message, "Privacy Mode") {
		t.Fatalf("expected Grok Privacy Mode 403 message, got %+v", errGrok)
	}
}

func TestCLIProxyHubsProbingLastGoodAndRedeem(t *testing.T) {
	tmp := t.TempDir()
	now := time.Date(2026, 11, 18, 20, 0, 0, 0, time.UTC)
	futureExp := now.Add(48 * time.Hour).Format(time.RFC3339)

	hubUp := true
	apiCallDown := false
	var gotRedeemReqID string
	var resetQuotaAuthIdx string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !hubUp {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		if r.Header.Get("Authorization") != "Bearer hub-key-1" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v0/management/auth-files":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"files": []map[string]any{
					{
						"id":         "f-codex",
						"auth_index": "idx-codex",
						"provider":   "codex",
						"email":      "hub-codex@example.com",
						"id_token":   map[string]any{"chatgpt_account_id": "hub-acc-1", "chatgpt_plan_type": "pro"},
					},
					{
						"id":         "f-claude",
						"auth_index": "idx-claude",
						"provider":   "claude",
						"email":      "hub-claude@example.com",
					},
					{
						"id":         "f-grok",
						"auth_index": "idx-grok",
						"provider":   "xai",
						"email":      "hub-grok@example.com",
					},
					{
						"id":         "f-agy",
						"auth_index": "idx-agy",
						"provider":   "antigravity",
						"project_id": "proj-hub-1",
						"email":      "hub-agy@example.com",
					},
				},
			})
		case "/v0/management/api-call":
			if apiCallDown {
				http.Error(w, "upstream down", http.StatusServiceUnavailable)
				return
			}
			var req struct {
				AuthIndex string `json:"auth_index"`
				URL       string `json:"url"`
				Data      string `json:"data"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			switch {
			case strings.Contains(req.URL, "/wham/usage"):
				_ = json.NewEncoder(w).Encode(map[string]any{
					"status_code": 200,
					"body":        `{"plan_type":"pro","rate_limit":{"primary_window":{"used_percent":22,"limit_window_seconds":18000}}}`,
				})
			case strings.HasSuffix(req.URL, "/rate-limit-reset-credits"):
				body, _ := json.Marshal(map[string]any{
					"credits": []map[string]any{{
						"id": "cr-hub-1", "status": "available", "reset_type": "codex_rate_limits", "expires_at": futureExp,
					}},
				})
				_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 200, "body": string(body)})
			case strings.HasSuffix(req.URL, "/rate-limit-reset-credits/consume"):
				var consumeBody struct {
					RedeemRequestID string `json:"redeem_request_id"`
				}
				_ = json.Unmarshal([]byte(req.Data), &consumeBody)
				gotRedeemReqID = consumeBody.RedeemRequestID
				_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 200, "body": `{"code":"reset"}`})
			case strings.Contains(req.URL, "/api/oauth/usage"):
				_ = json.NewEncoder(w).Encode(map[string]any{
					"status_code": 200,
					"body":        `{"five_hour":{"utilization":55}}`,
				})
			case strings.Contains(req.URL, "/v1/billing"):
				body, _ := json.Marshal(map[string]any{
					"config": map[string]any{
						"creditUsagePercent": 12.0,
						"currentPeriod":      map[string]any{"type": "monthly", "start": now.Add(-24 * time.Hour).Format(time.RFC3339), "end": futureExp},
					},
				})
				_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 200, "body": string(body)})
			case strings.Contains(req.URL, "retrieveUserQuotaSummary"), strings.Contains(req.URL, "userinfo"):
				t.Fatalf("unexpected hub upstream call to internal Antigravity API: %s", req.URL)
			default:
				http.NotFound(w, r)
			}
		case "/v0/management/reset-quota":
			var body struct {
				AuthIndex string `json:"auth_index"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			resetQuotaAuthIdx = body.AuthIndex
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	svc, err := New(Options{
		StateDir:          filepath.Join(tmp, "state"),
		HostID:            "hostid:hub",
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
			"MUSE_HOME":                   filepath.Join(tmp, "none"),
			"CURSOR_STATE_DB":             "off",
			"CURSOR_USAGE_DISABLE":        "1",
		},
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}

	settings, _, err := svc.UpdateSettings(kongproto.UsageSettingsPatch{
		LimitSources: map[string]*kongproto.LimitSourceConfig{
			"hub-a": {
				Kind:          "cliproxy",
				Label:         "Cluster Alpha",
				URL:           srv.URL,
				ManagementKey: "hub-key-1",
				Enabled:       true,
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if settings.LimitSources["hub-a"].ManagementKey != "" || !settings.LimitSources["hub-a"].HasKey {
		t.Fatalf("expected Redacted() hub settings, got %+v", settings.LimitSources["hub-a"])
	}

	snap := svc.Limits(context.Background(), true)
	seen := make(map[kongproto.ProviderKind]bool)
	for _, a := range snap.Accounts {
		if a.SourceID == "hub-a" {
			seen[a.Driver] = true
			if a.SourceLabel != "Cluster Alpha" {
				t.Fatalf("unexpected SourceLabel: %+v", a)
			}
		}
	}
	for _, d := range []kongproto.ProviderKind{kongproto.ProviderCodex, kongproto.ProviderClaude, kongproto.ProviderGrok} {
		if !seen[d] {
			t.Fatalf("missing hub provider %s in %+v (errs=%v)", d, snap.Accounts, snap.SourceErrors)
		}
	}
	if seen[kongproto.ProviderAntigravity] {
		t.Fatalf("antigravity must not be probed via hub internal quota APIs: %+v", snap.Accounts)
	}

	// Simulate upstream api-call failure: keepLastGoodHubReadings preserves last good accounts.
	apiCallDown = true
	snapCached := svc.Limits(context.Background(), true)
	if len(snapCached.Accounts) != 3 {
		t.Fatalf("expected 3 cached accounts retained via keepLastGoodHubReadings, got %d (%+v)",
			len(snapCached.Accounts), snapCached.Accounts)
	}
	for _, a := range snapCached.Accounts {
		if len(a.Windows) == 0 || a.UnavailableReason != "" {
			t.Fatalf("expected preserved healthy windows after api-call failure, got %+v", a)
		}
	}
	apiCallDown = false

	// Simulate auth-files hub outage: SourceErrors reports the HTTP 503 error.
	hubUp = false
	snapDown := svc.Limits(context.Background(), true)
	if len(snapDown.SourceErrors) == 0 {
		t.Fatalf("expected SourceErrors on auth-files outage, got accs=%d errs=%v",
			len(snapDown.Accounts), snapDown.SourceErrors)
	}
	hubUp = true

	res, err := svc.ConsumeResetCredit(context.Background(), kongproto.ConsumeResetCreditInput{
		Driver:    kongproto.ProviderCodex,
		SourceID:  "hub-a",
		AccountID: "f-codex",
		CreditID:  "cr-hub-1",
	})
	if err != nil || res.Outcome != "reset" {
		t.Fatalf("expected hub credit reset outcome, got (%+v, %v)", res, err)
	}
	if len(gotRedeemReqID) != 36 || gotRedeemReqID[14] != '5' {
		t.Fatalf("expected UUIDv5 idempotency key, got %q", gotRedeemReqID)
	}
	if resetQuotaAuthIdx != "idx-codex" {
		t.Fatalf("expected reset-quota auth_index idx-codex, got %q", resetQuotaAuthIdx)
	}
}

func TestTypedReadersCompactionZstdCacheAnd90dConcurrency(t *testing.T) {
	now := time.Date(2026, 11, 19, 12, 0, 0, 0, time.UTC)
	ts := func(d time.Duration) string {
		return now.Add(d).UTC().Format(time.RFC3339Nano)
	}

	home := t.TempDir()
	stateDir := t.TempDir()
	emptyDir := t.TempDir()

	// 1. Claude JSONL with giant user tool_result line containing "usage", giant assistant content,
	//    streaming duplicate messageId:requestId, and one 45-day-old historical assistant record.
	claudeProj := filepath.Join(home, ".claude", "projects", "demo")
	if err := os.MkdirAll(claudeProj, 0o755); err != nil {
		t.Fatal(err)
	}
	giantUserPayload := strings.Repeat("u", 2*1024*1024)
	giantAssistantText := strings.Repeat("a", 512*1024)
	claudePath := filepath.Join(claudeProj, "session.jsonl")
	claudeLines := strings.Join([]string{
		fmt.Sprintf(`{"type":"user","timestamp":%q,"sessionId":"c-sess","message":{"role":"user","content":[{"type":"tool_result","content":"%s {\"usage\":{\"input_tokens\":999999,\"output_tokens\":999999}}"}]}}`, ts(-2*time.Hour), giantUserPayload),
		fmt.Sprintf(`{"type":"assistant","timestamp":%q,"sessionId":"c-sess","requestId":"req-1","message":{"id":"msg-1","model":"claude-sonnet-4-5","content":[{"type":"text","text":%q}],"usage":{"input_tokens":100,"output_tokens":10}}}`, ts(-2*time.Hour+time.Second), giantAssistantText),
		fmt.Sprintf(`{"type":"assistant","timestamp":%q,"sessionId":"c-sess","requestId":"req-1","message":{"id":"msg-1","model":"claude-sonnet-4-5","content":[{"type":"text","text":"done"}],"usage":{"input_tokens":100,"output_tokens":40}}}`, ts(-2*time.Hour+2*time.Second)),
		fmt.Sprintf(`{"type":"assistant","timestamp":%q,"sessionId":"c-old","requestId":"req-old","message":{"id":"msg-old","model":"claude-sonnet-4-5","usage":{"input_tokens":300,"output_tokens":100}}}`, ts(-45*24*time.Hour)),
		"",
	}, "\n")
	if err := os.WriteFile(claudePath, []byte(claudeLines), 0o644); err != nil {
		t.Fatal(err)
	}

	// 2. Codex CLI string source ("cli") + forked subagent nested parent_thread_id burst suppression.
	agentSessDir := filepath.Join(home, ".codex", "sessions", "2026", "11", "18")
	if err := os.MkdirAll(agentSessDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cliLines := strings.Join([]string{
		`{"timestamp":"` + ts(-3*time.Hour) + `","type":"session_meta","payload":{"id":"sess-cli","source":"cli","model_provider":"openai"}}`,
		`{"timestamp":"` + ts(-3*time.Hour+time.Second) + `","type":"turn_context","payload":{"turn_id":"t-1","model":"gpt-5.4"}}`,
		`{"timestamp":"` + ts(-3*time.Hour+2*time.Second) + `","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":500,"cached_input_tokens":100,"cache_write_input_tokens":0,"output_tokens":50,"reasoning_output_tokens":0,"total_tokens":550},"total_token_usage":{"input_tokens":500,"cached_input_tokens":100,"cache_write_input_tokens":0,"output_tokens":50,"reasoning_output_tokens":0,"total_tokens":550}}}}`,
		"",
	}, "\n")
	if err := os.WriteFile(filepath.Join(agentSessDir, "rollout-cli.jsonl"), []byte(cliLines), 0o644); err != nil {
		t.Fatal(err)
	}
	forkLines := strings.Join([]string{
		`{"timestamp":"` + ts(-2*time.Hour) + `","type":"session_meta","payload":{"id":"sess-sub","source":{"subagent":{"thread_spawn":{"parent_thread_id":"sess-cli"}}}}}`,
		`{"timestamp":"` + ts(-2*time.Hour+10*time.Millisecond) + `","type":"turn_context","payload":{"turn_id":"t-sub-0","model":"gpt-5.4"}}`,
		`{"timestamp":"` + ts(-2*time.Hour+20*time.Millisecond) + `","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":500,"cached_input_tokens":100,"cache_write_input_tokens":0,"output_tokens":50,"reasoning_output_tokens":0,"total_tokens":550},"total_token_usage":{"input_tokens":500,"cached_input_tokens":100,"cache_write_input_tokens":0,"output_tokens":50,"reasoning_output_tokens":0,"total_tokens":550}}}}`,
		`{"timestamp":"` + ts(-2*time.Hour+10*time.Second) + `","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":200,"cached_input_tokens":0,"cache_write_input_tokens":0,"output_tokens":50,"reasoning_output_tokens":0,"total_tokens":250},"total_token_usage":{"input_tokens":700,"cached_input_tokens":100,"cache_write_input_tokens":0,"output_tokens":100,"reasoning_output_tokens":0,"total_tokens":800}}}}`,
		"",
	}, "\n")
	if err := os.WriteFile(filepath.Join(agentSessDir, "rollout-subagent.jsonl"), []byte(forkLines), 0o644); err != nil {
		t.Fatal(err)
	}

	svc, err := New(Options{
		StateDir:          stateDir,
		HostID:            "hostid:typed-compaction",
		HomeDir:           home,
		AllowNetworkFetch: false,
		Env: map[string]string{
			"GROK_HOME":                   emptyDir,
			"MUSE_HOME":                   emptyDir,
			"PI_CODING_AGENT_DIR":         emptyDir,
			"PI_CODING_AGENT_SESSION_DIR": emptyDir,
			"ANTIGRAVITY_DATA_DIR":        emptyDir,
			"ANTIGRAVITY_TOKEN_FILE":      "none",
			"XDG_DATA_HOME":               emptyDir,
			"CURSOR_STATE_DB":             "off",
			"CURSOR_USAGE_DISABLE":        "1",
		},
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.caches.asyncCacheThreshold = -1
	defer svc.FlushCache()

	// Run 30d and 90d concurrently (including ForceRefresh) to exercise s.scanMu + zstd writer races.
	var wg sync.WaitGroup
	errs := make(chan error, 6)
	for i := 0; i < 6; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			days := 30
			want := int64(940) // 140 Claude recent + 550 Codex CLI + 250 Codex subagent delta
			if i%2 == 1 {
				days = 90
				want = 1340 // +400 Claude 45d-old record
			}
			force := i%3 == 0
			sum, gErr := svc.GetSummary(context.Background(), kongproto.MakeWindow(days, now, time.UTC).ToInput(force))
			if gErr != nil {
				errs <- fmt.Errorf("goroutine %d (%dd, force=%v): %w", i, days, force, gErr)
				return
			}
			m := kongproto.MergeSummaries([]kongproto.EnvSummaryInput{{ServerID: "local", ServerLabel: "Local", Summary: sum}}, nil)
			if m.Totals.Total() != want {
				errs <- fmt.Errorf("goroutine %d (%dd, force=%v): got tokens=%d want=%d", i, days, force, m.Totals.Total(), want)
			}
		}()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Fatal(e)
	}

	svc.FlushCache()
	zstPath := filepath.Join(stateDir, scanCacheFilename)
	zf, err := os.Open(zstPath)
	if err != nil {
		t.Fatalf("expected zstd scan cache at %s: %v", zstPath, err)
	}
	zr, err := zstd.NewReader(bufio.NewReader(zf))
	if err != nil {
		_ = zf.Close()
		t.Fatalf("zstd reader: %v", err)
	}
	var disk scanCacheDisk
	decErr := json.NewDecoder(zr).Decode(&disk)
	zr.Close()
	_ = zf.Close()
	if decErr != nil {
		t.Fatalf("decode v4 zst cache: %v", decErr)
	}
	if disk.Version != scanCacheVersion {
		t.Fatalf("cache version = %d, want %d", disk.Version, scanCacheVersion)
	}
	if entry := disk.Files[claudePath]; entry == nil || len(entry.Records) != 2 {
		t.Fatalf("expected compacted Claude records length 2 (deduped msg-1 + msg-old), got %+v", entry)
	}

	// 3. Migrate legacy usage_scan_cache_v3.json -> usage_scan_cache_v4.json.zst and remove v3 on FlushCache.
	migHome := t.TempDir()
	migState := t.TempDir()
	migProj := filepath.Join(migHome, ".claude", "projects", "mig")
	if err := os.MkdirAll(migProj, 0o755); err != nil {
		t.Fatal(err)
	}
	migFile := filepath.Join(migProj, "cached.jsonl")
	if err := os.WriteFile(migFile, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(migFile)
	if err != nil {
		t.Fatal(err)
	}
	recBase := UsageRecord{
		Provider:    kongproto.ProviderClaude,
		DedupeKey:   "msg-mig:req-mig",
		TimestampMs: now.Add(-1 * time.Hour).UnixMilli(),
		SessionID:   "mig-sess",
		Model:       "claude-sonnet-4-5",
		Totals: kongproto.TokenTotals{
			UncachedInputTokens: 777,
			OutputTokens:        10,
		},
	}
	recDup := recBase
	recDup.Totals.OutputTokens = 50
	v3Bytes, err := json.Marshal(scanCacheDisk{
		Version: 3,
		Files: map[string]*cachedTranscriptFile{
			migFile: {
				Provider:  kongproto.ProviderClaude,
				Size:      info.Size(),
				MtimeNano: info.ModTime().UnixNano(),
				Records:   []UsageRecord{recBase, recDup},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	v3Path := filepath.Join(migState, "usage_scan_cache_v3.json")
	if err := os.WriteFile(v3Path, v3Bytes, 0o600); err != nil {
		t.Fatal(err)
	}
	migSvc, err := New(Options{
		StateDir:          migState,
		HostID:            "hostid:mig",
		HomeDir:           migHome,
		AllowNetworkFetch: false,
		Env: map[string]string{
			"CODEX_HOME":                  emptyDir,
			"GROK_HOME":                   emptyDir,
			"MUSE_HOME":                   emptyDir,
			"PI_CODING_AGENT_DIR":         emptyDir,
			"PI_CODING_AGENT_SESSION_DIR": emptyDir,
			"ANTIGRAVITY_DATA_DIR":        emptyDir,
			"ANTIGRAVITY_TOKEN_FILE":      "none",
			"XDG_DATA_HOME":               emptyDir,
			"CURSOR_STATE_DB":             "off",
			"CURSOR_USAGE_DISABLE":        "1",
		},
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	migSum, err := migSvc.GetSummary(context.Background(), kongproto.MakeWindow(30, now, time.UTC).ToInput(true))
	if err != nil {
		t.Fatal(err)
	}
	migMerged := kongproto.MergeSummaries([]kongproto.EnvSummaryInput{{ServerID: "local", ServerLabel: "Local", Summary: migSum}}, nil)
	if migMerged.Totals.Total() != 827 {
		t.Fatalf("migrated v3 tokens = %d, want 827", migMerged.Totals.Total())
	}
	migSvc.FlushCache()
	if _, err := os.Stat(v3Path); !os.IsNotExist(err) {
		t.Fatalf("expected legacy v3 cache %s to be deleted after FlushCache, stat err=%v", v3Path, err)
	}
	migZst := filepath.Join(migState, scanCacheFilename)
	mzf, err := os.Open(migZst)
	if err != nil {
		t.Fatalf("expected migrated v4 zst cache %s: %v", migZst, err)
	}
	mzr, err := zstd.NewReader(bufio.NewReader(mzf))
	if err != nil {
		_ = mzf.Close()
		t.Fatal(err)
	}
	var migDisk scanCacheDisk
	mDecErr := json.NewDecoder(mzr).Decode(&migDisk)
	mzr.Close()
	_ = mzf.Close()
	if mDecErr != nil {
		t.Fatalf("decode migrated v4 cache: %v", mDecErr)
	}
	if ent := migDisk.Files[migFile]; ent == nil || len(ent.Records) != 1 || ent.Records[0].Totals.Total() != 827 {
		t.Fatalf("expected compacted migrated v4 entry with 1 record / 827 tokens, got %+v", ent)
	}
}

func TestVerifyHostAllUsage(t *testing.T) {
	if os.Getenv("KONG_VERIFY_HOST_ALL_USAGE") != "1" {
		t.Skip("set KONG_VERIFY_HOST_ALL_USAGE=1 to verify real local host providers & limits")
	}
	home, _ := os.UserHomeDir()
	now := time.Now()

	// 1. Measure isolated real opencode.db (cold 30d < 3s + 365d non-zero historical tokens).
	emptyDir := t.TempDir()
	ocSvc, err := New(Options{
		StateDir:          t.TempDir(),
		HostID:            "hostid:verify-oc-only",
		HomeDir:           home,
		AllowNetworkFetch: false,
		Env: map[string]string{
			"CODEX_HOME":                  emptyDir,
			"CLAUDE_CONFIG_DIR":           emptyDir,
			"GROK_HOME":                   emptyDir,
			"MUSE_HOME":                   emptyDir,
			"PI_CODING_AGENT_DIR":         emptyDir,
			"PI_CODING_AGENT_SESSION_DIR": emptyDir,
			"ANTIGRAVITY_DATA_DIR":        emptyDir,
			"ANTIGRAVITY_TOKEN_FILE":      "none",
			"CURSOR_STATE_DB":             "off",
			"CURSOR_USAGE_DISABLE":        "1",
		},
		Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	ocStart := time.Now()
	ocSum30, err := ocSvc.GetSummary(context.Background(), kongproto.MakeWindow(30, now, time.Local).ToInput(true))
	ocDur30 := time.Since(ocStart)
	if err != nil {
		t.Fatal(err)
	}
	oc365Start := time.Now()
	ocSum365, err := ocSvc.GetSummary(context.Background(), kongproto.MakeWindow(365, now, time.Local).ToInput(true))
	ocDur365 := time.Since(oc365Start)
	if err != nil {
		t.Fatal(err)
	}
	m365 := kongproto.MergeSummaries([]kongproto.EnvSummaryInput{{ServerID: "local", ServerLabel: "Local", Summary: ocSum365}}, nil)
	ocStats365 := m365.Providers[kongproto.ProviderOpenCode]
	t.Logf("Isolated OpenCode real DB: 30d=%v 365d=%v sessions=%d tokens=%d cost=$%.2f",
		ocDur30, ocDur365, ocStats365.Sessions, ocStats365.Totals.Total(), ocStats365.CostUSD)
	_ = ocSum30
	if ocDur30 > 3*time.Second {
		t.Fatalf("isolated opencode.db 30d cold scan exceeded 3s: %v", ocDur30)
	}
	if _, statErr := os.Stat(filepath.Join(home, ".local", "share", "opencode", "opencode.db")); statErr == nil && ocStats365.Totals.Total() == 0 {
		t.Fatalf("expected non-zero 365d OpenCode tokens from host opencode.db")
	}

	// 2. Full-host 30d cold scan, warm cache scan, and live Limits() probe.
	svc, err := New(Options{
		StateDir:          t.TempDir(),
		HostID:            "hostid:verify-all",
		HomeDir:           home,
		AllowNetworkFetch: true,
		Now:               func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}

	w := kongproto.MakeWindow(30, now, time.Local)
	t0 := time.Now()
	sum, err := svc.GetSummary(context.Background(), w.ToInput(true))
	coldDur := time.Since(t0)
	if err != nil {
		t.Fatal(err)
	}
	merged := kongproto.MergeSummaries([]kongproto.EnvSummaryInput{{ServerID: "local", ServerLabel: "Local", Summary: sum}}, nil)
	t.Logf("Cold 30d full-host scan: %v, totalTokens=%d, totalCost=$%.2f", coldDur, merged.Totals.Total(), merged.CostUSD)
	for _, src := range sum.Sources {
		provStats := merged.Providers[src.Fingerprint.Provider]
		t.Logf("  provider=%s status=%s dir=%s scanned=%d skipped=%d malformed=%d sessions=%d tokens=%d cost=$%.2f msg=%q",
			src.Fingerprint.Provider, src.Status, src.Fingerprint.ResolvedHomePath,
			src.ScannedFiles, src.SkippedFiles, src.MalformedRecords,
			provStats.Sessions, provStats.Totals.Total(), provStats.CostUSD, src.Message)
		if src.Status == kongproto.SourceStatusFailed {
			t.Fatalf("provider %s failed: %s", src.Fingerprint.Provider, src.Message)
		}
	}
	if coldDur > 25*time.Second {
		t.Fatalf("cold full-host scan exceeded 25s: %v", coldDur)
	}

	t1 := time.Now()
	sumWarm, err := svc.GetSummary(context.Background(), w.ToInput(false))
	warmDur := time.Since(t1)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("Warm 30d full-host scan: %v (scanDurationMs=%d)", warmDur, sumWarm.ScanDurationMs)
	if warmDur > 2*time.Second {
		t.Fatalf("warm full-host scan exceeded 2s: %v", warmDur)
	}

	// 3. Fresh-StateDir 90-day cold scan (< 15s), warm scan (< 1.5s), ForceRefresh (< 1.5s), and zstd cache size.
	state90 := t.TempDir()
	svc90, err := New(Options{
		StateDir:          state90,
		HostID:            "hostid:verify-90d",
		HomeDir:           home,
		AllowNetworkFetch: false,
		Now:               func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	w90 := kongproto.MakeWindow(90, now, time.Local)
	t90Cold := time.Now()
	sum90Cold, err := svc90.GetSummary(context.Background(), w90.ToInput(true))
	cold90Dur := time.Since(t90Cold)
	if err != nil {
		t.Fatal(err)
	}
	m90 := kongproto.MergeSummaries([]kongproto.EnvSummaryInput{{ServerID: "local", ServerLabel: "Local", Summary: sum90Cold}}, nil)
	t.Logf("Cold 90d full-host scan: %v, totalTokens=%d, totalCost=$%.2f", cold90Dur, m90.Totals.Total(), m90.CostUSD)
	for _, src := range sum90Cold.Sources {
		if src.Status == kongproto.SourceStatusFailed {
			t.Fatalf("90d provider %s failed: %s", src.Fingerprint.Provider, src.Message)
		}
	}
	if cold90Dur > 15*time.Second {
		t.Fatalf("cold 90d full-host scan exceeded 15s: %v", cold90Dur)
	}
	if m90.Totals.Total() < merged.Totals.Total() {
		t.Fatalf("90d tokens (%d) < 30d tokens (%d)", m90.Totals.Total(), merged.Totals.Total())
	}

	t90Warm := time.Now()
	sum90Warm, err := svc90.GetSummary(context.Background(), w90.ToInput(false))
	warm90Dur := time.Since(t90Warm)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("Warm 90d full-host scan: %v (scanDurationMs=%d)", warm90Dur, sum90Warm.ScanDurationMs)
	if warm90Dur > 1500*time.Millisecond {
		t.Fatalf("warm 90d full-host scan exceeded 1.5s: %v", warm90Dur)
	}

	t90Refresh := time.Now()
	sum90Refresh, err := svc90.GetSummary(context.Background(), w90.ToInput(true))
	refresh90Dur := time.Since(t90Refresh)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("ForceRefresh 90d full-host scan: %v (scanDurationMs=%d)", refresh90Dur, sum90Refresh.ScanDurationMs)
	if refresh90Dur > 1500*time.Millisecond {
		t.Fatalf("ForceRefresh 90d full-host scan exceeded 1.5s: %v", refresh90Dur)
	}

	svc90.FlushCache()
	zstInfo, err := os.Stat(filepath.Join(state90, scanCacheFilename))
	if err != nil {
		t.Fatalf("stat 90d zstd cache: %v", err)
	}
	t.Logf("Persisted %s size: %.2f MB (%d bytes)", scanCacheFilename, float64(zstInfo.Size())/(1024*1024), zstInfo.Size())

	lim0 := time.Now()
	snap := svc.Limits(context.Background(), true)
	t.Logf("Limits probe: dur=%v accounts=%d sourceErrors=%v", time.Since(lim0), len(snap.Accounts), snap.SourceErrors)
	for _, acc := range snap.Accounts {
		t.Logf("  limit driver=%s plan=%q email=%q unavailable=%q msg=%q windows=%d",
			acc.Driver, acc.PlanType, acc.Email, acc.UnavailableReason, acc.Message, len(acc.Windows))
		for _, lw := range acc.Windows {
			t.Logf("    win id=%s label=%q kind=%s used=%.1f%% resetsAt=%s",
				lw.ID, lw.Label, lw.Kind, lw.UsedPercent, lw.ResetsAt)
		}
	}
}
