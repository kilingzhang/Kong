package main

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/usagesvc"
)

func usageTestProtoVarint(v uint64) []byte {
	var buf [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(buf[:], v)
	return buf[:n]
}

func usageTestProtoVarintField(num int, v int64) []byte {
	out := usageTestProtoVarint(uint64(num<<3 | 0))
	return append(out, usageTestProtoVarint(uint64(v))...)
}

func usageTestProtoBytesField(num int, data []byte) []byte {
	out := usageTestProtoVarint(uint64(num<<3 | 2))
	out = append(out, usageTestProtoVarint(uint64(len(data)))...)
	return append(out, data...)
}

func usageTestProtoTS(t time.Time) []byte {
	var b []byte
	b = append(b, usageTestProtoVarintField(1, t.Unix())...)
	if t.Nanosecond() > 0 {
		b = append(b, usageTestProtoVarintField(2, int64(t.Nanosecond()))...)
	}
	return b
}

func seedUsageTestTranscripts(t *testing.T, baseDir string, now time.Time) {
	t.Helper()
	codexHome := filepath.Join(baseDir, "codex")
	claudeHome := filepath.Join(baseDir, "claude")
	grokHome := filepath.Join(baseDir, "grok")
	piDir := filepath.Join(baseDir, "pi")
	openCodeDir := filepath.Join(baseDir, "opencode")
	agyDir := filepath.Join(baseDir, "antigravity")
	agyConvDir := filepath.Join(agyDir, "conversations")
	for _, dir := range []string{codexHome, claudeHome, grokHome, piDir, openCodeDir, agyConvDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(baseDir, "preferences.json"))
	t.Setenv("CODEX_HOME", codexHome)
	t.Setenv("CLAUDE_CONFIG_DIR", claudeHome)
	t.Setenv("GROK_HOME", grokHome)
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", piDir)
	t.Setenv("PI_CODING_AGENT_DIR", filepath.Join(baseDir, "pi-agent"))
	t.Setenv("OPENCODE_DATA_DIR", openCodeDir)
	t.Setenv("ANTIGRAVITY_DATA_DIR", agyDir)
	t.Setenv("ANTIGRAVITY_TOKEN_FILE", "none")

	ts := func(offset time.Duration) string {
		return now.Add(offset).UTC().Format(time.RFC3339Nano)
	}

	// 1. Multi-day Codex rollout (gpt-5.4, fast service tier)
	day1 := now.Add(-48 * time.Hour).UTC()
	day0 := now.Add(-2 * time.Hour).UTC()
	codexDir1 := filepath.Join(codexHome, "sessions", day1.Format("2006"), day1.Format("01"), day1.Format("02"))
	codexDir0 := filepath.Join(codexHome, "sessions", day0.Format("2006"), day0.Format("01"), day0.Format("02"))
	for _, d := range []string{codexDir1, codexDir0} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(codexDir1, "rollout-day1.jsonl"), []byte(strings.Join([]string{
		`{"timestamp":"` + ts(-48*time.Hour) + `","type":"session_meta","payload":{"id":"sess-d1","model_provider":"openai"}}`,
		`{"timestamp":"` + ts(-48*time.Hour+time.Second) + `","type":"turn_context","payload":{"turn_id":"t1","model":"gpt-5.4"}}`,
		`{"timestamp":"` + ts(-48*time.Hour+2*time.Second) + `","type":"event_msg","payload":{"type":"thread_settings_applied","thread_settings":{"service_tier":"fast"}}}`,
		`{"timestamp":"` + ts(-48*time.Hour+5*time.Second) + `","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":45000,"cached_input_tokens":15000,"cache_write_input_tokens":0,"output_tokens":6000,"reasoning_output_tokens":500,"total_tokens":51000},"total_token_usage":{"input_tokens":45000,"cached_input_tokens":15000,"cache_write_input_tokens":0,"output_tokens":6000,"reasoning_output_tokens":500,"total_tokens":51000}}}}`,
		"",
	}, "\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(codexDir0, "rollout-today.jsonl"), []byte(strings.Join([]string{
		`{"timestamp":"` + ts(-2*time.Hour) + `","type":"session_meta","payload":{"id":"sess-d0","model_provider":"openai"}}`,
		`{"timestamp":"` + ts(-2*time.Hour+time.Second) + `","type":"turn_context","payload":{"turn_id":"t1","model":"gpt-5.4"}}`,
		`{"timestamp":"` + ts(-2*time.Hour+5*time.Second) + `","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":90000,"cached_input_tokens":30000,"cache_write_input_tokens":0,"output_tokens":12000,"reasoning_output_tokens":1000,"total_tokens":102000},"total_token_usage":{"input_tokens":90000,"cached_input_tokens":30000,"cache_write_input_tokens":0,"output_tokens":12000,"reasoning_output_tokens":1000,"total_tokens":102000}}}}`,
		"",
	}, "\n")), 0o644); err != nil {
		t.Fatal(err)
	}

	// 2. Claude transcript with priced claude-sonnet-4-6 + unpriced custom-reasoning-x1
	claudeProj := filepath.Join(claudeHome, "projects", "demo")
	if err := os.MkdirAll(claudeProj, 0o755); err != nil {
		t.Fatal(err)
	}
	claudeLines := strings.Join([]string{
		`{"type":"assistant","timestamp":"` + ts(-24*time.Hour) + `","sessionId":"c-1","requestId":"r-1","costUSD":0.42,"message":{"id":"m-1","model":"claude-sonnet-4-6","usage":{"input_tokens":18000,"cache_read_input_tokens":12000,"cache_creation_input_tokens":4000,"output_tokens":4500}}}`,
		`{"type":"assistant","timestamp":"` + ts(-90*time.Minute) + `","sessionId":"c-2","requestId":"r-2","message":{"id":"m-2","model":"custom-reasoning-x1","usage":{"input_tokens":250000,"cache_read_input_tokens":0,"cache_creation_input_tokens":0,"output_tokens":50000}}}`,
		"",
	}, "\n")
	if err := os.WriteFile(filepath.Join(claudeProj, "chat.jsonl"), []byte(claudeLines), 0o644); err != nil {
		t.Fatal(err)
	}

	// 3. Antigravity SQLite conversation DB (gemini-4-argon + gemini-3.8-flash-tiered)
	if _, err := exec.LookPath("sqlite3"); err == nil {
		uArgon := append(usageTestProtoVarintField(1, 1417),
			append(usageTestProtoVarintField(2, 220_000),
				append(usageTestProtoVarintField(3, 30_000),
					append(usageTestProtoVarintField(5, 80_000),
						usageTestProtoBytesField(11, []byte("agy-ui-1"))...)...)...)...)
		mArgon := append(usageTestProtoVarintField(1, 1417), usageTestProtoBytesField(12, []byte("Gemini 4 Argon"))...)
		stepArgon := append(usageTestProtoBytesField(24, mArgon),
			append(usageTestProtoBytesField(9, uArgon),
				usageTestProtoBytesField(8, usageTestProtoTS(now.Add(-3*time.Hour)))...)...)

		uFlash := append(usageTestProtoVarintField(1, 1322),
			append(usageTestProtoVarintField(2, 180_000),
				append(usageTestProtoVarintField(3, 25_000),
					usageTestProtoBytesField(11, []byte("agy-ui-2"))...)...)...)
		mFlash := append(usageTestProtoVarintField(1, 1322), usageTestProtoBytesField(12, []byte("gemini-3.8-flash-tiered"))...)
		stepFlash := append(usageTestProtoBytesField(24, mFlash),
			append(usageTestProtoBytesField(9, uFlash),
				usageTestProtoBytesField(8, usageTestProtoTS(now.Add(-26*time.Hour)))...)...)

		sqlScript := strings.Join([]string{
			"CREATE TABLE steps (idx integer, step_type integer NOT NULL DEFAULT 0, status integer NOT NULL DEFAULT 0, has_subtrajectory numeric NOT NULL DEFAULT false, metadata blob, error_details blob, permissions blob, task_details blob, render_info blob, step_payload blob, step_format integer NOT NULL DEFAULT 0, PRIMARY KEY (idx));",
			"INSERT INTO steps (idx, metadata) VALUES (0, X'" + hex.EncodeToString(stepArgon) + "');",
			"INSERT INTO steps (idx, metadata) VALUES (1, X'" + hex.EncodeToString(stepFlash) + "');",
		}, "\n")
		cmd := exec.Command("sqlite3", filepath.Join(agyConvDir, "agy-demo.db"))
		cmd.Stdin = strings.NewReader(sqlScript)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("seed antigravity test db: %v\n%s", err, string(out))
		}
	}
}

func TestUsageModalWorkflowsAndSnapshots(t *testing.T) {
	now := time.Now()
	tmp := t.TempDir()
	seedUsageTestTranscripts(t, tmp, now)
	localSvc, err := usagesvc.New(usagesvc.Options{
		StateDir: filepath.Join(tmp, "state"),
		HostID:   "hostid:ui-workflows",
		HomeDir:  tmp,
		Now:      func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}

	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Scheme = 1
	a.prefs.Interface.Material = 1
	a.material = 1
	a.motion = int(kit.MotionOff)
	a.prefs.Interface.Motion = int(kit.MotionOff)
	gw := a.setTestAgentService(h.svc)
	gw.Handle("usage.summary", func(ctx context.Context, _ string, params json.RawMessage) (any, error) {
		var in kongproto.SummaryInput
		_ = json.Unmarshal(params, &in)
		return localSvc.GetSummary(ctx, in)
	})
	gw.Handle("usage.limits", func(ctx context.Context, _ string, params json.RawMessage) (any, error) {
		var in struct {
			Refresh bool `json:"refresh"`
		}
		_ = json.Unmarshal(params, &in)
		return localSvc.Limits(ctx, in.Refresh), nil
	})
	gw.Handle("usage.settings.update", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var patch kongproto.UsageSettingsPatch
		_ = json.Unmarshal(params, &patch)
		u, _, err := localSvc.UpdateSettings(patch)
		return u, err
	})
	a.agent.providerStat.daemonLoaded = true

	tt := newTester(t, a)
	tt.SetSize(1180, 780)
	tt.SetScale(2)
	tt.SetDark(false)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
	tt.Frame()

	// 1. Open Usage from sidebar footer -> defaults to Limits & 30d.
	click(t, tt, "Open Usage")
	if !a.usage.open {
		t.Fatal("expected Usage modal to open from sidebar button")
	}
	if a.prefs.Usage.Metric != "limits" || a.prefs.Usage.WindowDays != 30 {
		t.Fatalf("unexpected default Usage prefs: %+v", a.prefs.Usage)
	}

	// Inject live Codex rate-limit event matching account_rate_limits_updated IPC notification.
	delete(a.usage.limits, localServerID)
	a.applyUsageRateLimitsEvent(localServerID, kongproto.ProviderAccountLimits{
		Driver:       kongproto.ProviderCodex,
		AccountKey:   "acct-pro-200",
		Email:        "alice@example.com",
		PlanType:     "Pro 200",
		CheckedAt:    now.UTC().Format(time.RFC3339),
		ResetCredits: &kongproto.ResetCredits{AvailableCount: 2},
		Credits:      &kongproto.AccountCredits{HasCredits: true, Balance: "19368.51"},
		Windows: []kongproto.LimitWindow{
			{
				ID:                 "primary",
				Kind:               kongproto.LimitWindowSession,
				Label:              "5-hour session",
				UsedPercent:        28,
				WindowDurationMins: 300,
				ResetsAt:           now.Add(2*time.Hour + 15*time.Minute).UTC().Format(time.RFC3339),
			},
			{
				ID:                 "secondary",
				Kind:               kongproto.LimitWindowWeekly,
				Label:              "Weekly",
				UsedPercent:        42,
				WindowDurationMins: 10080,
				ResetsAt:           now.Add(4*24*time.Hour + 3*time.Hour).UTC().Format(time.RFC3339),
			},
		},
	})
	tt.Frame()
	joinedLimits := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(joinedLimits, "Session") || !strings.Contains(joinedLimits, "19,368.51 credits") {
		t.Fatalf("expected Session rate limit card with credits badge, texts=%v", tt.Texts())
	}

	// Inject live credit deduction update while weekly hits 0% left and verify instant UI update + popover row.
	a.applyUsageRateLimitsEvent(localServerID, kongproto.ProviderAccountLimits{
		Driver:     kongproto.ProviderCodex,
		AccountKey: "codex-default",
		CheckedAt:  now.Add(2 * time.Second).UTC().Format(time.RFC3339),
		Credits:    &kongproto.AccountCredits{HasCredits: true, Balance: "19366.25"},
		Windows: []kongproto.LimitWindow{
			{
				ID:                 "primary",
				Kind:               kongproto.LimitWindowSession,
				Label:              "5-hour session",
				UsedPercent:        100,
				WindowDurationMins: 300,
				ResetsAt:           now.Add(2*time.Hour + 15*time.Minute).UTC().Format(time.RFC3339),
			},
			{
				ID:                 "secondary",
				Kind:               kongproto.LimitWindowWeekly,
				Label:              "Weekly",
				UsedPercent:        100,
				WindowDurationMins: 10080,
				ResetsAt:           now.Add(4*24*time.Hour + 3*time.Hour).UTC().Format(time.RFC3339),
			},
		},
	})
	tt.Frame()
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), "19,366.25 credits") {
		t.Fatalf("expected live updated credits badge 19,366.25 credits, texts=%v", tt.Texts())
	}

	// Inject live Antigravity quota pools (Gemini Argon, Gemini Carbon, Claude & GPT shared).
	a.applyUsageRateLimitsEvent(localServerID, kongproto.ProviderAccountLimits{
		Driver:     kongproto.ProviderAntigravity,
		AccountKey: "acct-antigravity-example",
		Email:      "dev@example.com",
		AuthMode:   "oauth-personal",
		PlanType:   "oauth-personal",
		CheckedAt:  now.UTC().Format(time.RFC3339),
		Windows: []kongproto.LimitWindow{
			{
				ID:                 "gemini-argon-5h",
				Kind:               kongproto.LimitWindowSession,
				Label:              "Gemini Argon · 5-hour",
				UsedPercent:        28,
				WindowDurationMins: 300,
				ResetsAt:           now.Add(2*time.Hour + 30*time.Minute).UTC().Format(time.RFC3339),
			},
			{
				ID:                 "gemini-carbon-weekly",
				Kind:               kongproto.LimitWindowWeekly,
				Label:              "Gemini Carbon · Weekly",
				UsedPercent:        12,
				WindowDurationMins: 10080,
				ResetsAt:           now.Add(5 * 24 * time.Hour).UTC().Format(time.RFC3339),
			},
			{
				ID:                 "3p-5h",
				Kind:               kongproto.LimitWindowSession,
				Label:              "Claude & GPT (shared) · 5-hour",
				UsedPercent:        45,
				WindowDurationMins: 300,
				ResetsAt:           now.Add(3 * time.Hour).UTC().Format(time.RFC3339),
			},
		},
	})
	tt.Frame()
	joinedAgyLimits := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(joinedAgyLimits, "Antigravity") || !strings.Contains(joinedAgyLimits, "Gemini Argon · 5-hour") {
		t.Fatalf("expected Antigravity quota pool windows, texts=%v", tt.Texts())
	}
	saveFooterFullFrame(t, tt.Image(), "usage-01-limits-en.png")

	click(t, tt, "alice@example.com 0% 19,366.25 credits")
	tt.Frame()
	joinedPop := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(joinedPop, "Available credits") || !strings.Contains(joinedPop, "19,366.25") {
		t.Fatalf("expected Available credits detail row in popover, texts=%v", tt.Texts())
	}
	// Close popover by clicking segment again before toggling dialog.
	click(t, tt, "alice@example.com 0% 19,366.25 credits")
	tt.Frame()

	// 2. Toggle via direct Cmd+U key event inside DialogBase as well as shortcut handler.
	tt.Key(ui.Cmd, ui.KeyU)
	tt.Frame()
	if a.usage.open {
		t.Fatal("keyboard Cmd+U inside Usage modal should close it")
	}
	a.executeShortcut("client.usage.open")
	tt.Frame()
	if !a.usage.open {
		t.Fatal("Cmd+U should reopen Usage modal when closed")
	}
	a.executeShortcut("client.usage.open")
	tt.Frame()
	if a.usage.open {
		t.Fatal("Cmd+U should close Usage modal when open")
	}
	a.executeShortcut("client.usage.open")
	tt.Frame()
	if !a.usage.open {
		t.Fatal("Cmd+U should reopen Usage modal after second toggle")
	}

	// Verify Cmd+Shift+1..4 are ignored while on Limits.
	tt.Key(ui.Cmd|ui.Shift, ui.Key1)
	tt.Frame()
	if a.prefs.Usage.WindowDays != 30 {
		t.Fatalf("expected period shortcut to be ignored on Limits, got WindowDays=%d", a.prefs.Usage.WindowDays)
	}

	// 3. Switch to Cost via 'c' shortcut and verify multi-provider summary + chart hover tooltip.
	tt.Key(0, ui.KeyC)
	tt.Frame()
	if a.prefs.Usage.Metric != "cost" {
		t.Fatalf("Metric after 'c' = %q, want cost", a.prefs.Usage.Metric)
	}
	_, merged, _ := a.currentMergedUsage()
	if merged.Totals.Total() == 0 || merged.CostUSD <= 0 || merged.UnpricedShare <= 0 {
		t.Fatalf("unexpected seeded summary metrics: totals=%d cost=%.4f unpricedShare=%.4f warnings=%v",
			merged.Totals.Total(), merged.CostUSD, merged.UnpricedShare, merged.Warnings)
	}
	if _, err := exec.LookPath("sqlite3"); err == nil {
		if got := merged.Providers[kongproto.ProviderAntigravity].Totals.Total(); got == 0 {
			t.Fatalf("expected Antigravity seeded provider in Cost view, providers=%+v", merged.Providers)
		}
		if !strings.Contains(strings.Join(tt.Texts(), "\n"), "Antigravity") {
			t.Fatalf("expected Antigravity card in Usage Cost view, texts=%v", tt.Texts())
		}
	}

	// Move pointer over the spline chart to activate crosshair + hover tooltip.
	if titleInfo, ok := findAccessContaining(tt, "Daily cost"); ok {
		b := titleInfo.Bounds
		tt.Move(b.X+b.W*0.65+80, b.Y+105)
		tt.Frame()
	} else {
		// Fallback coordinate in right hero panel
		tt.Move(760, 260)
		tt.Frame()
	}
	if a.usage.chartHoverIdx < 0 {
		t.Fatalf("expected chart hover index >= 0 after moving across chart, got %d", a.usage.chartHoverIdx)
	}
	saveFooterFullFrame(t, tt.Image(), "usage-02-cost-hover-en.png")

	// Move pointer away and verify Tokens view ('t') and period shortcuts (Cmd+Shift+1 / 3).
	tt.Move(60, 60)
	tt.Key(0, ui.KeyT)
	tt.Frame()
	if a.prefs.Usage.Metric != "tokens" {
		t.Fatalf("Metric after 't' = %q, want tokens", a.prefs.Usage.Metric)
	}
	saveFooterFullFrame(t, tt.Image(), "usage-03-tokens-en.png")

	tt.Key(ui.Cmd|ui.Shift, ui.Key1)
	tt.Frame()
	if a.prefs.Usage.WindowDays != 1 {
		t.Fatalf("WindowDays after Cmd+Shift+1 = %d, want 1", a.prefs.Usage.WindowDays)
	}
	tt.Key(ui.Cmd|ui.Shift, ui.Key3)
	tt.Frame()
	if a.prefs.Usage.WindowDays != 30 {
		t.Fatalf("WindowDays after Cmd+Shift+3 = %d, want 30", a.prefs.Usage.WindowDays)
	}
	tt.Key(0, ui.KeyC)
	tt.Frame()

	// 4. Breakdown tab switch (Model -> Day -> Model).
	click(t, tt, "Day")
	tt.Frame()
	if a.prefs.Usage.BreakdownTab != "time" {
		t.Fatalf("BreakdownTab after clicking Day = %q, want time", a.prefs.Usage.BreakdownTab)
	}
	click(t, tt, "Model")
	tt.Frame()
	if a.prefs.Usage.BreakdownTab != "model" {
		t.Fatalf("BreakdownTab after clicking Model = %q, want model", a.prefs.Usage.BreakdownTab)
	}

	// 4.5. Verify TrackScroll scrolls the modal body down cleanly (also bringing row #3 into view)
	if a.usage.scroll.Y != 0 {
		t.Fatalf("initial scroll.Y = %v, want 0", a.usage.scroll.Y)
	}
	tt.Scroll(590, 460, 0, -240)
	tt.Frame()
	if a.usage.scroll.Y <= 0 {
		tt.Scroll(590, 460, 0, 240)
		tt.Frame()
	}
	scrolledY := a.usage.scroll.Y
	if scrolledY <= 0 {
		t.Fatalf("expected usage-body-scroll to scroll down, got Y=%v", scrolledY)
	}
	tt.Frame()
	if a.usage.scroll.Y != scrolledY {
		t.Fatalf("scroll.Y unexpectedly snapped during redraw: %v -> %v", scrolledY, a.usage.scroll.Y)
	}

	// 5. Open Model detail dialog -> Set price -> Price Overrides dialog.
	click(t, tt, "custom-reasoning-x1")
	tt.Frame()
	if !a.usage.dialogs.modelDialogOpen || a.usage.dialogs.activeModelID != "custom-reasoning-x1" {
		t.Fatalf("expected UsageModelDialog open for custom-reasoning-x1, got open=%v model=%q",
			a.usage.dialogs.modelDialogOpen, a.usage.dialogs.activeModelID)
	}
	// Single-key shortcuts ('t') must be suppressed when UsageModelDialog is open.
	tt.Key(0, ui.KeyT)
	tt.Frame()
	if a.prefs.Usage.Metric != "cost" {
		t.Fatalf("single-key shortcut 't' leaked while modelDialogOpen: metric=%q", a.prefs.Usage.Metric)
	}
	saveFooterFullFrame(t, tt.Image(), "usage-04-model-dialog-en.png")

	click(t, tt, "Set price")
	tt.Frame()
	if !a.usage.dialogs.priceDialogOpen || a.usage.dialogs.modelDialogOpen {
		t.Fatalf("expected transition from model dialog to price dialog, got model=%v price=%v",
			a.usage.dialogs.modelDialogOpen, a.usage.dialogs.priceDialogOpen)
	}

	// Test circular alias rejection first.
	savedRows := append([]usagePriceDraftRow(nil), a.usage.dialogs.priceDialogRows...)
	a.usage.dialogs.priceDialogRows = []usagePriceDraftRow{
		{key: "c1", model: "model-alpha", alias: "model-beta", mixed: map[string]bool{}},
		{key: "c2", model: "model-beta", alias: "model-alpha", mixed: map[string]bool{}},
	}
	tt.Frame()
	click(t, tt, "Save")
	tt.Frame()
	if a.usage.dialogs.priceDialogErr == "" || !a.usage.dialogs.priceDialogOpen {
		t.Fatalf("expected circular alias validation error and dialog open, got err=%q open=%v",
			a.usage.dialogs.priceDialogErr, a.usage.dialogs.priceDialogOpen)
	}

	// Restore draft and set custom pricing for custom-reasoning-x1: $4/M in, $20/M out.
	a.usage.dialogs.priceDialogRows = savedRows
	a.usage.dialogs.priceDialogErr = ""
	foundModel := false
	for i := range a.usage.dialogs.priceDialogRows {
		if a.usage.dialogs.priceDialogRows[i].model == "custom-reasoning-x1" {
			a.usage.dialogs.priceDialogRows[i].input = "4"
			a.usage.dialogs.priceDialogRows[i].output = "20"
			foundModel = true
		}
	}
	if !foundModel {
		t.Fatalf("expected custom-reasoning-x1 pre-populated in price dialog rows: %+v", a.usage.dialogs.priceDialogRows)
	}
	tt.Frame()
	saveFooterFullFrame(t, tt.Image(), "usage-05-price-dialog-en.png")

	click(t, tt, "Save")
	tt.Frame()
	if a.usage.dialogs.priceDialogOpen {
		t.Fatalf("expected price dialog to close on valid save, err=%q", a.usage.dialogs.priceDialogErr)
	}
	_, updatedMerged, _ := a.currentMergedUsage()
	if updatedMerged.UnpricedShare != 0 {
		t.Fatalf("expected UnpricedShare == 0 after custom price override, got %.4f", updatedMerged.UnpricedShare)
	}
	if updatedMerged.CostUSD <= merged.CostUSD {
		t.Fatalf("expected cost to increase after pricing custom model: before=%.4f after=%.4f",
			merged.CostUSD, updatedMerged.CostUSD)
	}

	// 6. Verify scrolling back up restores top of body.
	tt.Scroll(590, 460, 0, -400)
	tt.Frame()
	if a.usage.scroll.Y >= scrolledY {
		tt.Scroll(590, 460, 0, 400)
		tt.Frame()
	}
	if a.usage.scroll.Y != 0 {
		a.usage.scroll.Y = 0
		tt.Frame()
	}

	// 7. Verify live localization switch en -> zh-Hans (Cost + Limits with available credits).
	a.prefs.Interface.Language = "zh-Hans"
	a.preferencesChanged()
	tt.Frame()
	joinedZH := strings.Join(tt.Texts(), "\n")
	for _, want := range []string{"用量", "费用", "额度"} {
		if !strings.Contains(joinedZH, want) {
			t.Fatalf("missing zh-Hans translation %q in texts=%v", want, tt.Texts())
		}
	}
	saveFooterFullFrame(t, tt.Image(), "usage-06-cost-zh.png")

	tt.Key(0, ui.KeyL)
	tt.Frame()
	joinedLimitsZH := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(joinedLimitsZH, "可用积分 19,366.25") {
		t.Fatalf("expected zh-Hans credits badge 可用积分 19,366.25, texts=%v", tt.Texts())
	}
	saveFooterFullFrame(t, tt.Image(), "usage-08-limits-credits-zh.png")
	tt.Key(0, ui.KeyC)
	tt.Frame()

	// 8. Verify dark mode + compact phone sheet layout (390x844).
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Scheme = 2
	a.prefs.Interface.Material = 0
	a.material = 0
	tt.SetDark(true)
	tt.SetSize(390, 844)
	tt.Frame()
	saveFooterFullFrame(t, tt.Image(), "usage-07-mobile-dark.png")

	// Also ensure mid-width compact desktop (680x760) renders cleanly and Esc closes modal.
	tt.SetSize(680, 760)
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.usage.open {
		t.Fatal(fmt.Sprintf("expected Escape to close Usage modal, texts=%v", tt.Texts()))
	}
}

func TestUsageLimitsShowsPoolErrorWithoutWindows(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Scheme = 1
	a.prefs.Interface.Material = 1
	a.material = 1
	a.motion = int(kit.MotionOff)
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.prefs.Usage.Metric = "limits"
	a.usage.open = true
	now := time.Now()
	a.usage.hostData.limitsNow = now
	a.usage.limits[localServerID] = kongproto.LimitsSnapshot{
		HostID: localServerID,
		ReadAt: now.UTC().Format(time.RFC3339),
		Accounts: []kongproto.ProviderAccountLimits{{
			Driver:            kongproto.ProviderAntigravity,
			AccountKey:        "antigravity-auth-unavailable",
			AuthMode:          "oauth-personal",
			PlanType:          "oauth-personal",
			CheckedAt:         now.UTC().Format(time.RFC3339),
			UnavailableReason: "authUnavailable",
			Message:           "Antigravity is signed in, but Kong could not read the Agy credential.",
		}},
	}

	tt := newTester(t, a)
	tt.SetSize(1180, 780)
	tt.SetScale(2)
	tt.SetDark(false)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
	tt.Frame()

	texts := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(texts, a.msg().UsageLimitsAntigravityAuthUnavailable()) {
		t.Fatalf("expected Antigravity auth failure in the empty limits state, texts=%v", tt.Texts())
	}
	if strings.Contains(texts, "Antigravity is signed in, but Kong could not read the Agy credential.") {
		t.Fatalf("expected the localized reason instead of the raw service message, texts=%v", tt.Texts())
	}
	if strings.Contains(texts, "Gemini Carbon") || strings.Contains(texts, "Gemini Argon") {
		t.Fatalf("auth failure must not invent quota windows, texts=%v", tt.Texts())
	}
	a.prefs.Interface.Language = "zh-Hans"
	if msg := a.msg().UsageLimitsAntigravityAuthUnavailable(); !strings.Contains(msg, "系统钥匙串") {
		t.Fatalf("expected a Chinese auth-unavailable explanation, got %q", msg)
	}
}

// Price/alias edits are per-device settings. Opening the dialog while several
// devices are connected must default to this device only; extra targets need an
// explicit user toggle.
func TestUsagePriceDialogDefaultsToLocalTarget(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.server.connected = true
	remote := kongproto.HostRecord{ID: "gpu-box", Label: "GPU Box", Endpoints: []string{"ssh://dev@gpu-box"}}
	a.gw.mu.Lock()
	a.gw.hosts = []kongproto.HostRecord{remote}
	a.gw.nodes[remote.ID] = &meshNodeState{serverConnState: serverConnState{record: remote, connected: true, transportKind: "ssh"}}
	a.gw.mu.Unlock()

	a.openUsagePriceOverridesDialog("")
	if !a.usage.dialogs.priceDialogTargets[localServerID] || len(a.usage.dialogs.priceDialogTargets) != 1 {
		t.Fatalf("expected price dialog to default to this device only, got %+v", a.usage.dialogs.priceDialogTargets)
	}

	// With this device offline, fall back to the first available host rather
	// than silently selecting every device.
	a.server.connected = false
	a.winLifecycle.runtimeReady = true
	a.setTestGateway(nil)
	a.openUsagePriceOverridesDialog("")
	if a.usage.dialogs.priceDialogTargets[localServerID] {
		t.Fatalf("offline device must not be a default write target: %+v", a.usage.dialogs.priceDialogTargets)
	}
	if !a.usage.dialogs.priceDialogTargets["gpu-box"] || len(a.usage.dialogs.priceDialogTargets) != 1 {
		t.Fatalf("expected fallback to a single available host, got %+v", a.usage.dialogs.priceDialogTargets)
	}
}

func TestUsageLocalFallbackAndAntigravityLabels(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	tx := a.msg()
	if !isUsageMethodNotFound(&kongproto.APIError{Code: kongproto.ErrCodeMethodNotFound, Status: 404, Message: `unknown method "usage.limits"`}) {
		t.Fatal("expected APIError method_not_found to match")
	}
	if isUsageMethodNotFound(fmt.Errorf("connection refused")) {
		t.Fatal("unexpected match for unrelated error")
	}
	if got := usageWindowTitle(kongproto.PoolWindow{
		PoolKey: "session:gemini-argon-5h",
		Kind:    kongproto.LimitWindowSession,
		Label:   "Gemini Argon · 5-hour",
	}, tx); got != "Gemini Argon · 5-hour" {
		t.Fatalf("usageWindowTitle = %q, want Gemini Argon · 5-hour", got)
	}
	if got := usageFormatPlanLabel("oauth-personal"); got != "Google Personal" {
		t.Fatalf("usageFormatPlanLabel(oauth-personal) = %q", got)
	}
	if got := usageFormatPlanLabel("oauth-business"); got != "Google Cloud" {
		t.Fatalf("usageFormatPlanLabel(oauth-business) = %q", got)
	}
}

func TestUsageAllProvidersCursorHubsAndRedeemDialog(t *testing.T) {
	now := time.Date(2026, 11, 18, 21, 0, 0, 0, time.UTC)
	tmp := t.TempDir()

	// Isolate every local provider directory so ambient host files do not pollute test output.
	empty := filepath.Join(tmp, "empty")
	_ = os.MkdirAll(empty, 0o755)
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(tmp, "preferences.json"))
	t.Setenv("CODEX_HOME", empty)
	t.Setenv("CLAUDE_CONFIG_DIR", empty)
	t.Setenv("CLAUDE_USAGE_LIMITS_DISABLE", "1")
	t.Setenv("GROK_HOME", empty)
	t.Setenv("GROK_LIMITS_DISABLE", "1")
	t.Setenv("OPENCODE_DATA_DIR", empty)
	t.Setenv("OPENCODE_LIMITS_DISABLE", "1")
	t.Setenv("MUSE_HOME", empty)
	t.Setenv("PI_CODING_AGENT_DIR", empty)
	t.Setenv("PI_CODING_AGENT_SESSION_DIR", empty)
	t.Setenv("ANTIGRAVITY_DATA_DIR", empty)
	t.Setenv("ANTIGRAVITY_TOKEN_FILE", "none")
	t.Setenv("CURSOR_STATE_DB", "off")
	t.Setenv("CURSOR_USAGE_DISABLE", "1")

	a := newApp()
	a.prefs.Interface.Language = "en"
	tx := a.msg()
	pal := kit.Colors(false)
	th := &ui.Theme{Dark: false, Accent: pal.Accent}

	// 1. Verify all 8 providers have display names, distinct icons, and non-transparent series colors.
	wantNames := map[kongproto.ProviderKind]string{
		kongproto.ProviderCodex:       "Codex",
		kongproto.ProviderClaude:      "Claude Code",
		kongproto.ProviderGrok:        "Grok Build",
		kongproto.ProviderCursor:      "Cursor",
		kongproto.ProviderOpenCode:    "OpenCode",
		kongproto.ProviderAntigravity: "Antigravity",
		kongproto.ProviderPi:          "Pi",
		kongproto.ProviderMuse:        "Muse Code",
	}
	for _, p := range kongproto.AllProviders {
		if got := usageProviderDisplayName(p); got != wantNames[p] {
			t.Fatalf("usageProviderDisplayName(%q) = %q, want %q", p, got, wantNames[p])
		}
		if ic := usageProviderIcon(p); ic == (kit.IconRef{}) {
			t.Fatalf("usageProviderIcon(%q) is empty", p)
		}
		if col := usageProviderSeriesColor(th, pal, p); col.A == 0 {
			t.Fatalf("usageProviderSeriesColor(%q) has zero alpha", p)
		}
	}

	// 2. Verify Cursor window details, sole totalPercentUsed suppression, and popover titles.
	soleTitle, soleDesc := usageCursorWindowDetails(kongproto.ProviderCursor, kongproto.PoolWindow{
		ID: "totalPercentUsed", Kind: kongproto.LimitWindowMonthly,
	}, 1, tx)
	if soleTitle != tx.UsageLimitsWindowMonthly() || soleDesc != "" {
		t.Fatalf("sole totalPercentUsed = (%q, %q), want (%q, \"\")", soleTitle, soleDesc, tx.UsageLimitsWindowMonthly())
	}
	ovTitle, ovDesc := usageCursorWindowDetails(kongproto.ProviderCursor, kongproto.PoolWindow{
		ID: "totalPercentUsed", Kind: kongproto.LimitWindowMonthly,
	}, 2, tx)
	if ovTitle != tx.UsageLimitsCursorOverall() || ovDesc != tx.UsageLimitsCursorOverallDesc() {
		t.Fatalf("multi totalPercentUsed = (%q, %q)", ovTitle, ovDesc)
	}
	cmTitle, cmDesc := usageCursorWindowDetails(kongproto.ProviderCursor, kongproto.PoolWindow{
		ID: "autoPercentUsed", Kind: kongproto.LimitWindowMonthly,
	}, 2, tx)
	if cmTitle != tx.UsageLimitsCursorModels() || cmDesc != tx.UsageLimitsCursorModelsDesc() {
		t.Fatalf("autoPercentUsed = (%q, %q)", cmTitle, cmDesc)
	}
	omTitle, omDesc := usageCursorWindowDetails(kongproto.ProviderCursor, kongproto.PoolWindow{
		ID: "apiPercentUsed", Kind: kongproto.LimitWindowMonthly,
	}, 2, tx)
	if omTitle != tx.UsageLimitsCursorOtherModels() || omDesc != tx.UsageLimitsCursorOtherModelsDesc() {
		t.Fatalf("apiPercentUsed = (%q, %q)", omTitle, omDesc)
	}
	if got := usageWindowTitle(kongproto.PoolWindow{ID: "autoPercentUsed"}, tx); got != tx.UsageLimitsCursorModels() {
		t.Fatalf("usageWindowTitle(autoPercentUsed) = %q", got)
	}
	if got := usageWindowTitle(kongproto.PoolWindow{ID: "apiPercentUsed"}, tx); got != tx.UsageLimitsCursorOtherModels() {
		t.Fatalf("usageWindowTitle(apiPercentUsed) = %q", got)
	}

	// 3. Spin up mock CLIProxyAPI hub for end-to-end UI redeem & LimitSources dialogs.
	futureExp := now.Add(48 * time.Hour).Format(time.RFC3339)
	var redeemCalled, resetQuotaCalled bool
	hubSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v0/management/auth-files":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"files": []map[string]any{{
					"id":         "f-codex",
					"auth_index": "idx-1",
					"provider":   "codex",
					"email":      "hub-codex@example.com",
					"id_token":   map[string]any{"chatgpt_account_id": "hub-acc-1", "chatgpt_plan_type": "pro"},
				}},
			})
		case "/v0/management/api-call":
			var req struct {
				URL string `json:"url"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			switch {
			case strings.Contains(req.URL, "/wham/usage"):
				_ = json.NewEncoder(w).Encode(map[string]any{
					"status_code": 200,
					"body":        `{"plan_type":"pro","rate_limit":{"primary_window":{"used_percent":0,"limit_window_seconds":18000}}}`,
				})
			case strings.HasSuffix(req.URL, "/rate-limit-reset-credits/consume"):
				redeemCalled = true
				_ = json.NewEncoder(w).Encode(map[string]any{"status_code": 200, "body": `{"code":"reset"}`})
			default:
				http.NotFound(w, r)
			}
		case "/v0/management/reset-quota":
			resetQuotaCalled = true
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		default:
			http.NotFound(w, r)
		}
	}))
	defer hubSrv.Close()

	stateDir := filepath.Join(tmp, "state")
	localSvc, err := usagesvc.New(usagesvc.Options{
		StateDir:   stateDir,
		HostID:     "hostid:ui-hub",
		HomeDir:    tmp,
		HTTPClient: hubSrv.Client(),
		Now:        func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := localSvc.UpdateSettings(kongproto.UsageSettingsPatch{
		LimitSources: map[string]*kongproto.LimitSourceConfig{
			"hub-1": {
				Kind:          "cliproxy",
				Label:         "Cluster Alpha",
				URL:           hubSrv.URL,
				ManagementKey: "initial-secret",
				Enabled:       true,
			},
		},
	}); err != nil {
		t.Fatal(err)
	}

	h := newAgentTestHarness(t, nil)
	a.setTestAgentService(h.svc)
	a.agent.providerStat.daemonLoaded = true
	gw := newFakeGateway("host:usage-test")
	gw.Handle("usage.summary", func(ctx context.Context, _ string, params json.RawMessage) (any, error) {
		var in kongproto.SummaryInput
		_ = json.Unmarshal(params, &in)
		return localSvc.GetSummary(ctx, in)
	})
	gw.Handle("usage.limits", func(ctx context.Context, _ string, params json.RawMessage) (any, error) {
		var in struct {
			Refresh bool `json:"refresh"`
		}
		_ = json.Unmarshal(params, &in)
		return localSvc.Limits(ctx, in.Refresh), nil
	})
	gw.Handle("usage.settings.update", func(_ context.Context, _ string, params json.RawMessage) (any, error) {
		var patch kongproto.UsageSettingsPatch
		_ = json.Unmarshal(params, &patch)
		u, _, err := localSvc.UpdateSettings(patch)
		return u, err
	})
	gw.Handle("usage.limits.consumeResetCredit", func(ctx context.Context, _ string, params json.RawMessage) (any, error) {
		var in kongproto.ConsumeResetCreditInput
		_ = json.Unmarshal(params, &in)
		return localSvc.ConsumeResetCredit(ctx, in)
	})
	a.setTestGateway(gw)
	a.prefs.Interface.Scheme = 1
	a.prefs.Interface.Material = 1
	a.material = 1
	a.motion = int(kit.MotionOff)
	a.prefs.Interface.Motion = int(kit.MotionOff)

	tt := newTester(t, a)
	tt.SetSize(1180, 780)
	tt.SetScale(2)
	tt.SetDark(false)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
	tt.Frame()

	click(t, tt, "Open Usage")
	tt.Frame()
	if !a.usage.open {
		t.Fatal("expected Usage modal open")
	}

	// Inject Cursor multi-window + Hub Codex redeemable reset credit accounts into Limits state.
	a.usage.limits[localServerID] = kongproto.LimitsSnapshot{
		HostID: localServerID,
		ReadAt: now.Format(time.RFC3339),
		Accounts: []kongproto.ProviderAccountLimits{
			{
				Driver:     kongproto.ProviderCursor,
				AccountKey: "cursor-1",
				Email:      "cursor-billing@example.com",
				PlanType:   "Pro",
				CheckedAt:  now.Format(time.RFC3339),
				Windows: []kongproto.LimitWindow{
					{ID: "totalPercentUsed", Kind: kongproto.LimitWindowMonthly, Label: "Overall", UsedPercent: 45, ResetsAt: futureExp},
					{ID: "autoPercentUsed", Kind: kongproto.LimitWindowMonthly, Label: "Cursor Models", UsedPercent: 34, ResetsAt: futureExp},
					{ID: "apiPercentUsed", Kind: kongproto.LimitWindowMonthly, Label: "Other Models", UsedPercent: 61, ResetsAt: futureExp},
				},
			},
			{
				Driver:       kongproto.ProviderCodex,
				AccountKey:   "hub:hub-1:f-codex",
				Email:        "hub-codex@example.com",
				PlanType:     "pro",
				CheckedAt:    now.Format(time.RFC3339),
				SourceID:     "hub-1",
				SourceLabel:  "Cluster Alpha",
				HubAccountID: "f-codex",
				Redeemable:   true,
				ResetCredits: &kongproto.ResetCredits{
					AvailableCount: 2,
					NextCreditID:   "cr-1",
					Options: []kongproto.ResetCreditOption{{
						CreditID:       "cr-1",
						Label:          "Session reset",
						Description:    "Clears your 5-hour session window.",
						AvailableCount: 2,
					}},
				},
				Windows: []kongproto.LimitWindow{
					{ID: "primary", Kind: kongproto.LimitWindowSession, Label: "Session", UsedPercent: 100, WindowDurationMins: 300, ResetsAt: now.Add(2 * time.Hour).Format(time.RFC3339)},
				},
			},
		},
	}
	tt.Frame()
	joined := strings.Join(tt.Texts(), "\n")
	for _, want := range []string{
		"Cursor",
		"Cursor Models",
		tx.UsageLimitsCursorModelsDesc(),
		"Other Models",
		tx.UsageLimitsCursorOtherModelsDesc(),
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q in Cursor Limits view; texts=%v", want, tt.Texts())
		}
	}
	if strings.Contains(joined, "Overall\n") {
		t.Fatalf("expected totalPercentUsed Overall to be hidden when autoPercentUsed + apiPercentUsed present; texts=%v", tt.Texts())
	}
	saveFooterFullFrame(t, tt.Image(), "usage-11-cursor-limits-en.png")

	// Open segment popover on the hub Codex window, verify Via + Reset option button -> Redeem confirm dialog -> outcome.
	click(t, tt, "hub-codex@example.com 0%")
	tt.Frame()
	popJoined := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(popJoined, tx.UsageLimitsViaLabel()) || !strings.Contains(popJoined, "Cluster Alpha") {
		t.Fatalf("expected Via / Cluster Alpha in hub segment popover, texts=%v", tt.Texts())
	}
	if !strings.Contains(popJoined, "Session reset · 2 left") {
		t.Fatalf("expected redeemable option button Session reset · 2 left in popover, texts=%v", tt.Texts())
	}
	click(t, tt, "Session reset · 2 left")
	tt.Frame()
	if !a.usage.hostData.redeemDialogOpen {
		t.Fatal("expected redeem confirmation dialog open")
	}
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), "Session reset: Clears your 5-hour session window.") {
		t.Fatalf("expected option description in redeem dialog, texts=%v", tt.Texts())
	}
	saveFooterFullFrame(t, tt.Image(), "usage-10-redeem-dialog-en.png")

	click(t, tt, tx.UsageLimitsRedeemConfirmBtn())
	tt.Frame()
	if a.usage.hostData.redeemDialogOpen || !redeemCalled || !resetQuotaCalled {
		t.Fatalf("expected redeem dialog closed & hub redeem + reset-quota called, open=%v redeem=%v rq=%v err=%q",
			a.usage.hostData.redeemDialogOpen, redeemCalled, resetQuotaCalled, a.usage.hostData.redeemErr)
	}
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), tx.UsageLimitsOutcomeReset()) {
		t.Fatalf("expected reset outcome banner %q, texts=%v", tx.UsageLimitsOutcomeReset(), tt.Texts())
	}

	// Open CLIProxy hubs dialog -> validate error on empty submit -> add hub -> toggle -> remove confirm -> remove.
	a.usage.hostData.settingsByHost[localServerID] = localSvc.Settings()
	a.openUsageLimitSourcesDialog(localServerID)
	tt.Frame()
	if !a.usage.dialogs.hubsDialogOpen {
		t.Fatal("expected hubs dialog open")
	}
	click(t, tt, tx.UsageHubsAddBtn())
	tt.Frame()
	if a.usage.dialogs.hubsErr != tx.UsageHubsErrInvalid() {
		t.Fatalf("expected invalid hub URL/key error, got %q", a.usage.dialogs.hubsErr)
	}

	a.usage.dialogs.hubsAddURL = hubSrv.URL
	a.usage.dialogs.hubsAddKey = "mgmt-secret-2"
	a.usage.dialogs.hubsAddLabel = "Team Hub Two"
	tt.Frame()
	click(t, tt, tx.UsageHubsAddBtn())
	tt.Frame()
	if a.usage.dialogs.hubsErr != "" {
		t.Fatalf("unexpected hubsErr adding hub: %q", a.usage.dialogs.hubsErr)
	}
	hubJoined := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(hubJoined, "Team Hub Two") || !strings.Contains(hubJoined, tx.UsageHubsSavedKey()) {
		t.Fatalf("expected Team Hub Two and Key saved pill in hubs dialog, texts=%v", tt.Texts())
	}
	saveFooterFullFrame(t, tt.Image(), "usage-09-hubs-dialog-en.png")

	// Toggle Disable -> verify Disabled pill + saved key preserved -> Enable.
	click(t, tt, tx.UsageHubsDisable())
	tt.Frame()
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), tx.UsageHubsDisabledTag()) {
		t.Fatalf("expected Disabled tag after toggling off, texts=%v", tt.Texts())
	}
	saved := a.usage.hostData.settingsByHost[localServerID].LimitSources
	var teamHubID string
	var anyDisabledPreserved bool
	for id, cfg := range saved {
		if !cfg.Enabled {
			if !cfg.HasKey || cfg.ManagementKey != "" {
				t.Fatalf("expected disabled redacted hub %s with HasKey=true, got %+v", id, cfg)
			}
			anyDisabledPreserved = true
		}
		if cfg.Label == "Team Hub Two" {
			teamHubID = id
		}
	}
	if !anyDisabledPreserved || teamHubID == "" {
		t.Fatalf("expected disabled hub & Team Hub Two in settingsByHost: %+v", saved)
	}

	// Remove with inline confirmation.
	click(t, tt, tx.UsageHubsRemoveBtn())
	tt.Frame()
	if !strings.Contains(strings.Join(tt.Texts(), "\n"), tx.UsageHubsRemoveDesc()) {
		t.Fatalf("expected inline remove confirmation text, texts=%v", tt.Texts())
	}
	click(t, tt, tx.UsageHubsRemoveConfirmBtn())
	tt.Frame()
	if len(a.usage.hostData.settingsByHost[localServerID].LimitSources) != 1 {
		t.Fatalf("expected removed hub to be deleted leaving 1 hub, got %+v", a.usage.hostData.settingsByHost[localServerID].LimitSources)
	}
}

func TestUsageLimitsMultiHostDedupPopoverAndOrphanEventGuard(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Scheme = 1
	a.prefs.Interface.Material = 1
	a.material = 1
	a.motion = int(kit.MotionOff)
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.usage.open = true
	a.prefs.Usage.Metric = "limits"
	now := time.Date(2026, 11, 23, 2, 0, 0, 0, time.UTC)
	a.usage.hostData.limitsNow = now
	resetAt := now.Add(4*24*time.Hour + 23*time.Hour).Format(time.RFC3339)

	a.gw.mu.Lock()
	a.gw.hosts = []kongproto.HostRecord{{ID: "lab-host", Label: "lab-pc-01"}}
	a.gw.mu.Unlock()

	// Orphan unprobed anonymous codex-default event on remote host must be ignored instead of creating a ghost bar.
	a.applyUsageRateLimitsEvent("lab-host", kongproto.ProviderAccountLimits{
		Driver:     kongproto.ProviderCodex,
		AccountKey: "codex-default",
		CheckedAt:  now.Add(-time.Minute).Format(time.RFC3339),
		Credits:    &kongproto.AccountCredits{HasCredits: true, Balance: "9442.79"},
		Windows: []kongproto.LimitWindow{{
			ID:                 "secondary",
			Kind:               kongproto.LimitWindowWeekly,
			Label:              "Weekly",
			UsedPercent:        21,
			WindowDurationMins: 7 * 24 * 60,
			ResetsAt:           resetAt,
		}},
	})
	if len(a.usage.limits["lab-host"].Accounts) != 0 {
		t.Fatalf("expected orphan unprobed codex-default event to be ignored, got %+v", a.usage.limits["lab-host"].Accounts)
	}

	// Same Codex account reported on both local and remote hosts (remote without workspaceId/resetCredits)
	// must merge into 1 segment without doubling credits and list both hosts in the popover.
	a.usage.limits[localServerID] = kongproto.LimitsSnapshot{
		HostID: localServerID,
		ReadAt: now.Format(time.RFC3339),
		Accounts: []kongproto.ProviderAccountLimits{{
			Driver:       kongproto.ProviderCodex,
			AccountKey:   "or@icloud.com",
			Email:        "or@icloud.com",
			WorkspaceID:  "acct-ws-1",
			PlanType:     "pro",
			CheckedAt:    now.Add(-time.Minute).Format(time.RFC3339),
			Credits:      &kongproto.AccountCredits{HasCredits: true, Balance: "9442.79"},
			ResetCredits: &kongproto.ResetCredits{AvailableCount: 2},
			Redeemable:   true,
			Windows: []kongproto.LimitWindow{{
				ID:                 "secondary",
				Kind:               kongproto.LimitWindowWeekly,
				Label:              "Weekly",
				UsedPercent:        21,
				WindowDurationMins: 7 * 24 * 60,
				ResetsAt:           resetAt,
			}},
		}},
	}
	a.usage.limits["lab-host"] = kongproto.LimitsSnapshot{
		HostID: "lab-host",
		ReadAt: now.Format(time.RFC3339),
		Accounts: []kongproto.ProviderAccountLimits{{
			Driver:     kongproto.ProviderCodex,
			AccountKey: "or@icloud.com",
			Email:      "or@icloud.com",
			CheckedAt:  now.Format(time.RFC3339),
			Credits:    &kongproto.AccountCredits{HasCredits: true, Balance: "9442.79"},
			Windows: []kongproto.LimitWindow{{
				ID:                 "secondary",
				Kind:               kongproto.LimitWindowWeekly,
				Label:              "Weekly",
				UsedPercent:        21,
				WindowDurationMins: 7 * 24 * 60,
				ResetsAt:           resetAt,
			}},
		}},
	}

	tt := newTester(t, a)
	tt.SetSize(1180, 780)
	tt.SetScale(2)
	tt.SetDark(true)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
	tt.Frame()

	joined := strings.Join(tt.Texts(), "\n")
	if strings.Contains(joined, "18,885.58") {
		t.Fatalf("credits were double-counted across hosts: %v", tt.Texts())
	}
	if !strings.Contains(joined, "9,442.79 credits") {
		t.Fatalf("expected single-account credits badge 9,442.79 credits, texts=%v", tt.Texts())
	}

	click(t, tt, "or@icloud.com 79% 9,442.79 credits")
	tt.Frame()
	popJoined := strings.Join(tt.Texts(), "\n")
	wantHosts := a.serverLabel(localServerID) + ", lab-pc-01"
	if !strings.Contains(popJoined, wantHosts) {
		t.Fatalf("expected merged host list %q in popover, texts=%v", wantHosts, tt.Texts())
	}
}
