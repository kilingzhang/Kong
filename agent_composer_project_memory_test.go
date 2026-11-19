package main

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
)

func TestComposerProjectSelectionMemory(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(motionOff)
	a.setTestAgentService(h.svc)
	a.agent.daemonLoaded = true
	a.agent.daemon = agentsvc.DaemonStatus{
		Running:   true,
		CodexPath: "/usr/local/bin/codex",
		Models: []agentsvc.ModelOption{
			{Model: "gpt-5.4", DisplayName: "GPT-5.4", IsDefault: true, DefaultReasoningEffort: "low", SupportedEfforts: []string{"low", "medium", "high"}},
			{Model: "gpt-6.1-sol", DisplayName: "GPT-6.1-Sol", DefaultReasoningEffort: "medium", SupportedEfforts: []string{"low", "medium", "high"}},
			{Model: "o4-mini", DisplayName: "o4-mini", DefaultReasoningEffort: "high", SupportedEfforts: []string{"low", "medium", "high"}},
		},
	}

	projA, _, err := h.svc.AddProject("Alpha", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	projB, snap, err := h.svc.AddProject("Beta", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a.applyAgentIndex(snap)

	tt := newTester(t, a)
	tt.Frame()

	blkID := a.ensureLayout().activeWindow().FocusedBlockID
	pv := a.agent.ensurePaneView(blkID)
	if pv.composerSelProject != projA.ID {
		t.Fatalf("expected draft composer bound to first project %q, got %q", projA.ID, pv.composerSelProject)
	}

	chooseOption := func(label string) {
		t.Helper()
		opt, ok := tt.AccessByRole(ui.RoleOption, label)
		if !ok {
			t.Fatalf("missing popup option %q", label)
		}
		tt.ClickAt(opt.Bounds.X+opt.Bounds.W/2, opt.Bounds.Y+opt.Bounds.H/2)
		tt.Frame()
	}

	// Pick model through the Model·Effort popover, exactly as a user does.
	meBtn, ok := tt.AccessByRole(ui.RoleButton, "Default Model · Low")
	if !ok {
		t.Fatalf("missing Model·Effort trigger: %v", tt.Texts())
	}
	tt.ClickAt(meBtn.Bounds.X+meBtn.Bounds.W/2, meBtn.Bounds.Y+meBtn.Bounds.H/2)
	tt.Frame()
	drillBtn, ok := tt.AccessByRole(ui.RoleButton, "Default Model")
	if !ok {
		t.Fatal("missing model drill-down button")
	}
	tt.ClickAt(drillBtn.Bounds.X+drillBtn.Bounds.W/2, drillBtn.Bounds.Y+drillBtn.Bounds.H/2)
	tt.Frame()
	tt.Key(ui.Super, ui.Key3)
	tt.Frame()
	if pv.modelOverride != "gpt-6.1-sol" {
		t.Fatalf("expected model gpt-6.1-sol after shortcut pick, got %q", pv.modelOverride)
	}

	// Pick High effort on the slider.
	meBtn, ok = tt.AccessByRole(ui.RoleButton, "GPT-6.1-Sol · Medium")
	if !ok {
		t.Fatalf("missing Model·Effort trigger after model pick: %v", tt.Texts())
	}
	tt.ClickAt(meBtn.Bounds.X+meBtn.Bounds.W/2, meBtn.Bounds.Y+meBtn.Bounds.H/2)
	tt.Frame()
	sliderInfo, ok := tt.AccessByRole(ui.RoleSlider, a.msg().AgentEffortGroupLabel())
	if !ok {
		t.Fatal("missing effort slider")
	}
	highX := sliderInfo.Bounds.X + sliderInfo.Bounds.W - effortStopInset
	tt.ClickAt(highX, sliderInfo.Bounds.Y+sliderInfo.Bounds.H/2)
	tt.Advance(450 * time.Millisecond)
	tt.Frame()
	if pv.effortOverride != "high" {
		t.Fatalf("expected effort high, got %q", pv.effortOverride)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	// Pick Full access.
	click(t, tt, a.msg().AgentSandboxWorkspaceWrite())
	tt.Frame()
	chooseOption(a.msg().AgentSandboxFullAccess())
	if pv.sandboxOverride != agentsvc.SandboxModeFullAccess {
		t.Fatalf("expected full access sandbox, got %q", pv.sandboxOverride)
	}

	sel, ok := a.composerSelectionForProject(projA.ID)
	if !ok || sel.Model != "gpt-6.1-sol" || sel.Effort != "high" || sel.Sandbox != agentsvc.SandboxModeFullAccess {
		t.Fatalf("expected project A selection remembered, got %+v (ok=%v)", sel, ok)
	}

	// Switch project: the composer shows the other project's own defaults.
	projTrigger, ok := tt.AccessByRole(ui.RolePopUpButton, projA.Name)
	if !ok {
		t.Fatalf("missing project selector %q", projA.Name)
	}
	tt.ClickAt(projTrigger.Bounds.X+projTrigger.Bounds.W/2, projTrigger.Bounds.Y+projTrigger.Bounds.H/2)
	tt.Frame()
	chooseOption(projB.Name)
	if pv.composerSelProject != projB.ID {
		t.Fatalf("expected composer bound to project B %q, got %q", projB.ID, pv.composerSelProject)
	}
	if pv.modelOverride != "" || pv.effortOverride != "" || pv.sandboxOverride != "" {
		t.Fatalf("project B must not inherit project A selection: model=%q effort=%q sandbox=%q", pv.modelOverride, pv.effortOverride, pv.sandboxOverride)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "Default Model · Low"); !ok {
		t.Fatalf("expected project B default Model·Effort label: %v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RolePopUpButton, a.msg().AgentSandboxWorkspaceWrite()); !ok {
		t.Fatalf("expected project B default sandbox label: %v", tt.Texts())
	}

	// Switch back: project A's remembered selection returns.
	projTrigger, ok = tt.AccessByRole(ui.RolePopUpButton, projB.Name)
	if !ok {
		t.Fatalf("missing project selector %q after switch", projB.Name)
	}
	tt.ClickAt(projTrigger.Bounds.X+projTrigger.Bounds.W/2, projTrigger.Bounds.Y+projTrigger.Bounds.H/2)
	tt.Frame()
	chooseOption(projA.Name)
	if pv.composerSelProject != projA.ID {
		t.Fatalf("expected composer bound back to project A, got %q", pv.composerSelProject)
	}
	if pv.modelOverride != "gpt-6.1-sol" || pv.effortOverride != "high" || pv.sandboxOverride != agentsvc.SandboxModeFullAccess {
		t.Fatalf("expected project A selection restored, got model=%q effort=%q sandbox=%q", pv.modelOverride, pv.effortOverride, pv.sandboxOverride)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "GPT-6.1-Sol · High"); !ok {
		t.Fatalf("expected restored GPT-6.1-Sol · High label: %v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RolePopUpButton, a.msg().AgentSandboxFullAccess()); !ok {
		t.Fatalf("expected restored Full access label: %v", tt.Texts())
	}

	// A fresh new-session command in the same project keeps that selection.
	a.agentCreateSession(projA.ID, "")
	tt.Frame()
	if pv.modelOverride != "gpt-6.1-sol" || pv.effortOverride != "high" || pv.sandboxOverride != agentsvc.SandboxModeFullAccess {
		t.Fatalf("expected new session command to restore project selection, got model=%q effort=%q sandbox=%q", pv.modelOverride, pv.effortOverride, pv.sandboxOverride)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "GPT-6.1-Sol · High"); !ok {
		t.Fatalf("expected new session to show GPT-6.1-Sol · High: %v", tt.Texts())
	}
}

func TestComposerProjectSelectionPersistsAcrossRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Kong", "preferences.json")
	t.Setenv("KONG_PREFERENCES_PATH", path)

	a := newApp()
	if err := a.loadPreferences(); err != nil {
		t.Fatal(err)
	}
	a.setComposerSelectionForProject("proj-1", "gpt-6.1-sol", "high", agentsvc.SandboxModeFullAccess)

	b := newApp()
	if err := b.loadPreferences(); err != nil {
		t.Fatal(err)
	}
	sel, ok := b.composerSelectionForProject("proj-1")
	if !ok || sel.Model != "gpt-6.1-sol" || sel.Effort != "high" || sel.Sandbox != agentsvc.SandboxModeFullAccess {
		t.Fatalf("expected project selection restored from disk, got %+v (ok=%v)", sel, ok)
	}

	b.setComposerSelectionForProject("proj-1", "", "", "")
	c := newApp()
	if err := c.loadPreferences(); err != nil {
		t.Fatal(err)
	}
	if _, ok := c.composerSelectionForProject("proj-1"); ok {
		t.Fatal("expected cleared project selection to be dropped from preferences")
	}
}
