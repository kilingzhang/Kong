package usagesvc

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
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
			"MAGPIE_USAGE_DISABLE":        "1",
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
