//go:build !ios && !android

package main

import (
	chat "kong/internal/ui/chat"
	"context"
	"encoding/json"
	"image/png"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/testpreview"
	approvalsui "kong/internal/ui/chat/approvals"
	"kong/internal/ui/kit"
	settingsui "kong/internal/ui/settings"
)

func writeAlignmentRenderPNG(t *testing.T, tt *testpreview.Tester, name string) {
	t.Helper()
	dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR"))
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, tt.Image()); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	_ = f.Close()
}

func TestProviderAlignmentSandbox4ModeAndLimits(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)

	var limitCalls atomic.Int32
	callbacks := make(chan func(), 16)
	a.chatCtrl().State.BinCodex.BinaryDispatchMain = func(fn func()) { callbacks <- fn }

	gw := newFakeGateway("")
	gw.Handle("provider.runtime_mode_limits", func(_ context.Context, _ string, _ json.RawMessage) (any, error) {
		limitCalls.Add(1)
		return agentproto.RuntimeModeLimitsResponse{
			Driver: agentproto.EngineClaude,
			Cwd:    "/tmp/proj-auto-limit",
			SupportedModes: []string{
				agentproto.RuntimeModeFullAccess,
				agentproto.RuntimeModeAuto,
				agentproto.RuntimeModeWorkspaceWrite,
				agentproto.RuntimeModeReadOnly,
			},
			Limits: []agentproto.RuntimeModeLimit{{
				Mode:     agentproto.RuntimeModeAuto,
				Disabled: true,
				Reason:   "Disabled by project settings",
				Source:   agentproto.RuntimeModeLimitProjectSettings,
			}},
		}, nil
	})
	a.setTestGateway(gw)

	// Antigravity omits Auto unless advertised in SupportedRuntimeModes; Codex shows 3 modes.
	a.chatCtrl().State.ProviderStat.AntigravityLoaded = true
	a.chatCtrl().State.ProviderStat.Antigravity = agentproto.AntigravityStatus{Installed: true}
	agyOpts, _ := a.chatCtrl().SandboxModesAndLimitsFor(a.msg(), localServerID, agentproto.EngineAntigravity, "/tmp/agy", agentproto.RuntimeModeFullAccess)
	for _, opt := range agyOpts {
		if opt.Value == agentproto.RuntimeModeAuto {
			t.Fatalf("expected Antigravity without SupportedRuntimeModes to omit auto, got %+v", agyOpts)
		}
	}
	a.chatCtrl().State.ProviderStat.Antigravity.SupportedRuntimeModes = []string{
		agentproto.RuntimeModeFullAccess, agentproto.RuntimeModeAuto, agentproto.RuntimeModeWorkspaceWrite, agentproto.RuntimeModeReadOnly,
	}
	agyOpts, _ = a.chatCtrl().SandboxModesAndLimitsFor(a.msg(), localServerID, agentproto.EngineAntigravity, "/tmp/agy", agentproto.RuntimeModeFullAccess)
	if len(agyOpts) != 4 || agyOpts[1].Value != agentproto.RuntimeModeAuto {
		t.Fatalf("expected Antigravity with SupportedRuntimeModes to show 4 modes with auto, got %+v", agyOpts)
	}
	codexOpts, _ := a.chatCtrl().SandboxModesAndLimitsFor(a.msg(), localServerID, agentproto.EngineCodex, "/tmp/codex", agentproto.RuntimeModeFullAccess)
	if len(codexOpts) != 3 {
		t.Fatalf("expected Codex to show 3 modes, got %+v", codexOpts)
	}

	selected := agentproto.RuntimeModeWorkspaceWrite
	tt := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(c.Theme().Dark)
		tones := a.agentChatTones(c.Theme(), p)
		tx := a.tx(c)
		ui.Row(c).Padding(16).Children(func() {
			a.chatCtrl().AgentSandboxSelect(c.Key("test-sandbox-sel"), c.Theme(), p, tones, tx, chat.AgentSandboxSelectProps{
				ServerID:  localServerID,
				Engine:    agentproto.EngineClaude,
				Cwd:       "/tmp/proj-auto-limit",
				Selected:  &selected,
				Effective: selected,
			})
		})
	}, 640, 420)
	tt.Frame()

	// Opening the popup triggers a lazy provider.runtime_mode_limits fetch.
	r, ok := tt.Find(a.msg().AgentSandboxWorkspaceWrite())
	if !ok {
		t.Fatalf("missing sandbox trigger %q, texts=%v", a.msg().AgentSandboxWorkspaceWrite(), tt.Texts())
	}
	tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()

	select {
	case cb := <-callbacks:
		cb()
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for provider.runtime_mode_limits callback")
	}
	tt.Frame()

	if limitCalls.Load() != 1 {
		t.Fatalf("expected exactly 1 lazy runtime_mode_limits call, got %d", limitCalls.Load())
	}
	texts := strings.Join(tt.Texts(), "\n")
	if !strings.Contains(texts, a.msg().AgentSandboxAuto()) {
		t.Fatalf("expected Auto option in Claude sandbox menu, texts=%q", texts)
	}
	if !strings.Contains(texts, "Disabled by project settings") {
		t.Fatalf("expected limit reason in Claude sandbox menu, texts=%q", texts)
	}

	// agentCycleSandboxMode skips disabled auto mode and advances to workspace-write / read-only.
	nextMode := a.chatCtrl().AgentCycleSandboxMode(a.msg(), localServerID, agentproto.EngineClaude, "/tmp/proj-auto-limit", agentproto.RuntimeModeFullAccess)
	if nextMode != agentproto.RuntimeModeWorkspaceWrite {
		t.Fatalf("agentCycleSandboxMode skipped past restricted auto = %q, want %q", nextMode, agentproto.RuntimeModeWorkspaceWrite)
	}
}

func TestProviderAlignmentOptionalQuestionDeselectAndSkip(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("OptQ-Proj", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Optional Q", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	tt := newTester(t, a)
	tt.SetSize(1100, 760)
	tt.SetDark(true)
	a.chatCtrl().BindActivePaneToSession(sess.ID)

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Items = []*chat.AgentRenderItem{{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "Ask optional"}}
	req := agentproto.PendingRequest{
		ID:        "req-opt-q",
		SessionID: sess.ID,
		TurnID:    "t1",
		Kind:      agentproto.PendingRequestUserInput,
		Questions: []agentproto.PendingQuestion{
			{
				ID:       "q_opt",
				Header:   "Question 1",
				Question: "Pick a deployment tag (optional)",
				Optional: true,
				Options: []agentproto.PendingQuestionOption{
					{Label: "canary"},
					{Label: "stable"},
				},
			},
			{
				ID:       "q_req",
				Header:   "Question 2",
				Question: "Pick required mode",
				Optional: false,
				Options: []agentproto.PendingQuestionOption{
					{Label: "fast"},
					{Label: "safe"},
				},
			},
		},
	}
	sv.PendingRequests = []agentproto.PendingRequest{req}
	sv.ContentSeq++
	tt.Frame()
	tt.Advance(240 * time.Millisecond)
	tt.Frame()

	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	if !tt.HasText(a.msg().AgentReqOptionalBadge()) {
		t.Fatalf("expected Optional badge for optional question, texts=%v", tt.Texts())
	}

	// With motionOff, selecting an option normally auto-advances; select via state and tap again to test toggle-off!
	pv.ReqDeck.ReqDraftAnswers["q_opt"] = []string{"canary"}
	tt.Frame()
	click(t, tt, "canary")
	tt.Frame()
	if pv.ReqDeck.ReqQuestionIdx != 0 {
		t.Fatalf("deselecting an already-selected optional option should stay on question 0, idx=%d", pv.ReqDeck.ReqQuestionIdx)
	}
	if len(pv.ReqDeck.ReqDraftAnswers["q_opt"]) != 0 {
		t.Fatalf("expected optional answer cleared on deselect, got %v", pv.ReqDeck.ReqDraftAnswers["q_opt"])
	}

	// Continue should stay enabled even when nothing is selected on an optional question.
	click(t, tt, a.msg().AgentContinue())
	tt.Frame()
	if pv.ReqDeck.ReqQuestionIdx != 1 {
		t.Fatalf("expected Continue on blank optional question to advance to idx 1, idx=%d", pv.ReqDeck.ReqQuestionIdx)
	}

	// buildAgentUserInputAnswers omits unanswered optional keys while keeping unanswered required keys.
	pv.ReqDeck.ReqDraftAnswers["q_req"] = []string{"fast"}
	answers := approvalsui.BuildUserInputAnswers(req, pv.ReqDeck.ApprovalDraft())
	if _, exists := answers["q_opt"]; exists {
		t.Fatalf("expected unanswered optional key q_opt omitted from answers map, got %+v", answers)
	}
	if !slices.Equal(answers["q_req"], []string{"fast"}) {
		t.Fatalf("expected q_req answer = [fast], got %+v", answers)
	}
}

func TestProviderAlignmentTurnErrorGoogleVerificationURL(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("Verify-Proj", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Verify URL", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	tt := newTester(t, a)
	tt.SetSize(1100, 740)
	tt.SetDark(true)
	a.chatCtrl().BindActivePaneToSession(sess.ID)

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.SetTurnError("Verify your Google account to continue.", "", "https://accounts.google.com/signin/continue?sarp=1")
	tt.Frame()

	if !tt.HasText(a.msg().AgentVerifyGoogleAccount()) {
		t.Fatalf("expected %q button for trusted Google verification URL, texts=%v", a.msg().AgentVerifyGoogleAccount(), tt.Texts())
	}
	writeAlignmentRenderPNG(t, tt, "turn-error-verify-dark")
	tt.SetDark(false)
	tt.Frame()
	writeAlignmentRenderPNG(t, tt, "turn-error-verify-light")

	// Untrusted verification URLs must NOT render the Verify button.
	sv.SetTurnError("Some error", "", "https://evil.example.com/phish")
	tt.Frame()
	if tt.HasText(a.msg().AgentVerifyGoogleAccount()) {
		t.Fatalf("unexpected verify button for untrusted URL")
	}

	// Clearing turnError also clears turnErrorActionURL.
	sv.ClearTurnError()
	if sv.TurnErrorActionURL != "" {
		t.Fatalf("expected clearTurnError to reset turnErrorActionURL, got %q", sv.TurnErrorActionURL)
	}
}

func TestProviderAlignmentAntigravityLeftoverCredsAndManualCompact(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.chatCtrl().State.ProviderStat.AntigravityLoaded = true
	a.chatCtrl().State.ProviderStat.Antigravity = agentproto.AntigravityStatus{
		Installed: true,
		Account:   agentproto.AccountStatus{SignedIn: true, AccountLabel: "Google AI"},
		AuthConfig: agentproto.AntigravityAuthConfig{
			Method:      agentproto.AntigravityAuthOAuthPersonal,
			HasAPIKey:   true,
			GCPProject:  "legacy-gcp-proj",
			GCPLocation: "us-central1",
		},
	}

	// Verify manual compact helper only enables when "compact" / "/compact" is advertised.
	if a.settingsCtrl().SupportsManualCompactionForServer(localServerID, agentproto.EngineAntigravity) {
		t.Fatal("expected manual compaction disabled for Antigravity before /compact is advertised")
	}
	a.chatCtrl().State.ProviderStat.Antigravity.SlashCommands = []string{"plan", "/compact"}
	if !a.settingsCtrl().SupportsManualCompactionForServer(localServerID, agentproto.EngineAntigravity) {
		t.Fatal("expected manual compaction enabled for Antigravity when /compact is advertised")
	}

	a.settingsCtrl().Navigate(settingsui.CategoryIndex("agents"))
	a.settingsCtrl().Nav.Subpage = "agent_antigravity"
	tt := ui.NewTester(func(c *ui.Context) {
		_, card, _, _, _, _, _, _ := kit.SettingsSurfacesFor(c.Theme())
		ui.Scroll(c.Key("agy-test-scroll")).Fill().Children(func() {
			ui.Column(c).FillWidth().Padding(16).Children(func() {
				a.settingsCtrl().RenderBody(c, kit.Colors(c.Theme().Dark), card)
			})
		})
	}, 900, 760)
	tt.Frame()

	texts := strings.Join(tt.Texts(), "\n")
	for _, want := range []string{
		a.msg().AgyAccountApiKeyTitle(),
		a.msg().AgyAccountClearKeyAction(),
		a.msg().AgyAccountGcpProjectTitle(),
		a.msg().AgyAccountGcpLocationTitle(),
	} {
		if !strings.Contains(texts, want) {
			t.Fatalf("expected leftover credential control %q in OAuth personal mode, texts=%q", want, texts)
		}
	}
}

func TestProviderAlignmentClaudeUltrathinkAccentAndEffortLock(t *testing.T) {
	if got := chat.ReadPromptUltrathink("ultrathink refactor auth"); got != "prefix" {
		t.Fatalf("prefix prompt readPromptUltrathink = %q, want prefix", got)
	}
	if got := chat.ReadPromptUltrathink("  \nultrathink: check this"); got != "prefix" {
		t.Fatalf("leading-ws prefix readPromptUltrathink = %q, want prefix", got)
	}
	if got := chat.ReadPromptUltrathink("please ultrathink about this"); got != "body" {
		t.Fatalf("body prompt readPromptUltrathink = %q, want body", got)
	}
	if got := chat.ReadPromptUltrathink("ultrathinker"); got != "none" {
		t.Fatalf("substring word readPromptUltrathink = %q, want none", got)
	}

	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	a.settingsCtrl().ApplyClaudeStatus(localServerID, agentproto.ClaudeStatus{
		Installed: true,
		Probed:    true,
		Models: []agentproto.ModelOption{{
			ID:                     "claude-opus-4-6",
			DisplayName:            "Claude Opus 4.6",
			DefaultReasoningEffort: "high",
			SupportedEfforts:       []string{"low", "medium", "high", "ultrathink"},
			IsDefault:              true,
		}},
	})
	proj, _, err := h.svc.AddProject("Ultra-Proj", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Claude Ultrathink",
		Engine:    agentproto.EngineClaude,
		Model:     "claude-opus-4-6",
	})
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetSize(1100, 740)
	tt.SetDark(true)
	a.chatCtrl().BindActivePaneToSession(sess.ID)

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	pv.PickerUI.EngineOverride = agentproto.EngineClaude
	pv.PickerUI.ModelOverride = "claude-opus-4-6"
	pv.PickerUI.EffortOverride = "high"
	pv.Draft = "please ultrathink through edge cases"
	pv.PickerUI.ModelPickerOpen = true
	pv.PickerUI.ModelPickerOpenedAt = time.Now()
	tt.Frame()

	if !tt.HasText(a.msg().ClaudeEffortLockedByUltrathink()) {
		t.Fatalf("expected effort lock notice %q when ultrathink is in body, texts=%v", a.msg().ClaudeEffortLockedByUltrathink(), tt.Texts())
	}
	// Slider should be disabled and effortOverride should remain "high" even if clicked.
	sliderInfo, ok := tt.AccessByRole(ui.RoleSlider, a.msg().AgentEffortGroupLabel())
	if !ok {
		t.Fatalf("expected RoleSlider in effort popover")
	}
	tt.ClickAt(sliderInfo.Bounds.X+chat.EffortStopInset, sliderInfo.Bounds.Y+sliderInfo.Bounds.H/2)
	tt.Frame()
	if pv.PickerUI.EffortOverride != "high" {
		t.Fatalf("expected locked slider not to change effortOverride, got %q", pv.PickerUI.EffortOverride)
	}

	writeAlignmentRenderPNG(t, tt, "composer-ultrathink-dark")
	tt.SetDark(false)
	tt.Frame()
	writeAlignmentRenderPNG(t, tt, "composer-ultrathink-light")
}
