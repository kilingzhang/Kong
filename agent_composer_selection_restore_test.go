package main

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
)

func newComposerMemoryTestApp(t *testing.T, h *agentTestHarness) *app {
	t.Helper()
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
		},
	}
	return a
}

// A selection stored in preferences for the current project must show up on
// the New Session pane as soon as the app renders it.
func TestComposerSelectionRestoresOnFirstRender(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newComposerMemoryTestApp(t, h)
	proj, snap, err := h.svc.AddProject("Alpha", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	a.applyAgentIndex(snap)

	a.prefs.Composer.Projects = map[string]composerProjectSelection{
		proj.ID: {Model: "gpt-6.1-sol", Effort: "high", Sandbox: agentsvc.RuntimeModeFullAccess},
	}

	tt := newTester(t, a)
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, "GPT-6.1-Sol · High"); !ok {
		t.Fatalf("expected restored model label, texts=%v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RolePopUpButton, a.msg().AgentSandboxFullAccess()); !ok {
		t.Fatalf("expected restored Full access label, texts=%v", tt.Texts())
	}
}

// Pick model, effort, and access mode in the New Session pane, open an
// existing session from the sidebar, then return with the sidebar New chat
// button. The remembered selection must come back.
func TestComposerSelectionSurvivesSessionRoundTrip(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newComposerMemoryTestApp(t, h)
	proj, _, err := h.svc.AddProject("Alpha", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, sessSnap, err := h.svc.CreateSession(proj.ID, "Existing", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.applyAgentIndex(sessSnap)

	tt := newTester(t, a)
	tt.Frame()
	blkID := a.ensureLayout().activeWindow().FocusedBlockID
	pv := a.agent.ensurePaneView(blkID)

	click := func(label string) {
		t.Helper()
		var found bool
		for _, role := range []ui.Role{ui.RoleButton, ui.RolePopUpButton, ui.RoleOption, ui.RoleMenuItem} {
			if el, ok := tt.AccessByRole(role, label); ok {
				tt.ClickAt(el.Bounds.X+el.Bounds.W/2, el.Bounds.Y+el.Bounds.H/2)
				tt.Frame()
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("missing clickable %q: %v", label, tt.Texts())
		}
	}

	// Pick GPT-6.1-Sol through the Model·Effort popover.
	click("Default Model · Low")
	click("Default Model")
	tt.Key(ui.Super, ui.Key3)
	tt.Frame()
	// Pick High effort on the slider.
	click("GPT-6.1-Sol · Medium")
	sliderInfo, ok := tt.AccessByRole(ui.RoleSlider, a.msg().AgentEffortGroupLabel())
	if !ok {
		t.Fatal("missing effort slider")
	}
	tt.ClickAt(sliderInfo.Bounds.X+sliderInfo.Bounds.W-effortStopInset, sliderInfo.Bounds.Y+sliderInfo.Bounds.H/2)
	tt.Advance(450 * time.Millisecond)
	tt.Frame()
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	// Pick Workspace write (non-default over Schema v2 Full access default).
	click(a.msg().AgentSandboxFullAccess())
	click(a.msg().AgentSandboxWorkspaceWrite())

	if pv.modelOverride != "gpt-6.1-sol" || pv.effortOverride != "high" || pv.sandboxOverride != agentsvc.RuntimeModeWorkspaceWrite {
		t.Fatalf("selection not applied in draft: model=%q effort=%q sandbox=%q", pv.modelOverride, pv.effortOverride, pv.sandboxOverride)
	}
	if sel, ok := a.composerSelectionForProject(proj.ID); !ok || sel.Model != "gpt-6.1-sol" {
		t.Fatalf("expected prefs to hold the selection, got %+v ok=%v", sel, ok)
	}

	// Open the existing session from the sidebar.
	click("Existing")
	if blk := a.ensureLayout().Blocks[blkID]; blk == nil || blk.SessionID != sess.ID {
		t.Fatalf("expected block bound to session %q", sess.ID)
	}

	// Back to New Session.
	click(a.msg().SidebarNewChat())
	if blk := a.ensureLayout().Blocks[blkID]; blk == nil || blk.SessionID != "" {
		t.Fatalf("expected draft pane after New chat")
	}
	if pv.modelOverride != "gpt-6.1-sol" || pv.effortOverride != "high" || pv.sandboxOverride != agentsvc.RuntimeModeWorkspaceWrite {
		t.Fatalf("selection lost after session round trip: model=%q effort=%q sandbox=%q", pv.modelOverride, pv.effortOverride, pv.sandboxOverride)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "GPT-6.1-Sol · High"); !ok {
		t.Fatalf("expected restored model label after round trip, texts=%v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RolePopUpButton, a.msg().AgentSandboxWorkspaceWrite()); !ok {
		t.Fatalf("expected restored Workspace write label after round trip, texts=%v", tt.Texts())
	}
}

// An untouched empty session shows the same New Session surface, so it must
// start from the project's remembered selection and keep it across switches.
func TestComposerSelectionInEmptySession(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newComposerMemoryTestApp(t, h)
	proj, _, err := h.svc.AddProject("Alpha", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	empty, _, err := h.svc.CreateSession(proj.ID, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	other, snap3, err := h.svc.CreateSession(proj.ID, "Other", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.applyAgentIndex(snap3)
	a.prefs.Composer.Projects = map[string]composerProjectSelection{
		proj.ID: {Model: "gpt-6.1-sol", Effort: "high", Sandbox: agentsvc.RuntimeModeFullAccess},
	}

	tt := newTester(t, a)
	tt.Frame()
	blkID := a.ensureLayout().activeWindow().FocusedBlockID
	blk := a.ensureLayout().Blocks[blkID]
	pv := a.agent.ensurePaneView(blkID)

	// Open the untouched empty session, as the sidebar does.
	a.switchBlockSession(blk, empty.ID)
	tt.Frame()
	if pv.modelOverride != "gpt-6.1-sol" || pv.effortOverride != "high" || pv.sandboxOverride != agentsvc.RuntimeModeFullAccess {
		t.Fatalf("empty session did not start from the remembered selection: model=%q effort=%q sandbox=%q", pv.modelOverride, pv.effortOverride, pv.sandboxOverride)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "GPT-6.1-Sol · High"); !ok {
		t.Fatalf("expected model label in empty session, texts=%v", tt.Texts())
	}

	// Switch to another session and back.
	a.switchBlockSession(blk, other.ID)
	tt.Frame()
	a.switchBlockSession(blk, empty.ID)
	tt.Frame()
	if pv.modelOverride != "gpt-6.1-sol" || pv.effortOverride != "high" || pv.sandboxOverride != agentsvc.RuntimeModeFullAccess {
		t.Fatalf("empty session lost selection: model=%q effort=%q sandbox=%q", pv.modelOverride, pv.effortOverride, pv.sandboxOverride)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "GPT-6.1-Sol · High"); !ok {
		t.Fatalf("expected restored model label in empty session, texts=%v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RolePopUpButton, a.msg().AgentSandboxFullAccess()); !ok {
		t.Fatalf("expected restored Full access label in empty session, texts=%v", tt.Texts())
	}
}

// A model/effort/access change made inside a session must become the project's
// remembered selection, so the next New Session starts from it.
func TestComposerSelectionRememberedFromSession(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newComposerMemoryTestApp(t, h)
	proj, _, err := h.svc.AddProject("Alpha", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSessionWithSandbox(proj.ID, "Existing", "gpt-5.4", "medium", agentsvc.RuntimeModeReadOnly)
	if err != nil {
		t.Fatal(err)
	}
	a.applyAgentIndex(snap)

	tt := newTester(t, a)
	tt.Frame()
	blkID := a.ensureLayout().activeWindow().FocusedBlockID
	blk := a.ensureLayout().Blocks[blkID]
	pv := a.agent.ensurePaneView(blkID)

	a.switchBlockSession(blk, sess.ID)
	tt.Frame()

	// Change only the access mode; the session's own model and effort must be
	// remembered together with it.
	pv.sandboxOverride = agentsvc.RuntimeModeFullAccess
	a.agentRememberComposerSelection(blk, pv)
	sel, ok := a.composerSelectionForProject(proj.ID)
	if !ok || sel.Model != "gpt-5.4" || sel.Effort != "medium" || sel.Sandbox != agentsvc.RuntimeModeFullAccess {
		t.Fatalf("expected session selection remembered, got %+v ok=%v", sel, ok)
	}

	// The next New Session starts from that selection.
	a.agentCreateSession(proj.ID, "")
	tt.Frame()
	if pv.modelOverride != "gpt-5.4" || pv.effortOverride != "medium" || pv.sandboxOverride != agentsvc.RuntimeModeFullAccess {
		t.Fatalf("new session did not inherit the last selection: model=%q effort=%q sandbox=%q", pv.modelOverride, pv.effortOverride, pv.sandboxOverride)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "GPT-5.4 · Medium"); !ok {
		t.Fatalf("expected GPT-5.4 · Medium label, texts=%v", tt.Texts())
	}
}

// A remembered model that is missing from a partial model list at startup must
// come back once the full list arrives.
func TestComposerSelectionHealsWhenModelListLoads(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newComposerMemoryTestApp(t, h)
	proj, snap, err := h.svc.AddProject("Alpha", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	a.applyAgentIndex(snap)
	a.prefs.Composer.Projects = map[string]composerProjectSelection{
		proj.ID: {Model: "auto/deepseek-v4.1-flash", Sandbox: agentsvc.RuntimeModeFullAccess},
	}

	// Startup sees a partial list that does not include the remembered model.
	a.agent.daemon.Models = []agentsvc.ModelOption{
		{Model: "gpt-5.4", DisplayName: "GPT-5.4", IsDefault: true, DefaultReasoningEffort: "low", SupportedEfforts: []string{"low", "medium", "high"}},
	}
	tt := newTester(t, a)
	tt.Frame()
	pv := a.agent.ensurePaneView(a.ensureLayout().activeWindow().FocusedBlockID)
	if pv.modelOverride != "" {
		t.Fatalf("expected the unknown model to be held back, got %q", pv.modelOverride)
	}
	if pv.sandboxOverride != agentsvc.RuntimeModeFullAccess {
		t.Fatalf("expected the access mode to apply regardless of the model, got %q", pv.sandboxOverride)
	}

	// The full catalog arrives later.
	a.agent.daemon.Models = append(a.agent.daemon.Models, agentsvc.ModelOption{
		Model: "auto/deepseek-v4.1-flash", DisplayName: "DeepSeek V4.1 Flash · routing group",
		DefaultReasoningEffort: "low", SupportedEfforts: []string{"low", "medium", "high"},
	})
	a.invalidateAllWindows()
	tt.Frame()
	if pv.modelOverride != "auto/deepseek-v4.1-flash" || pv.sandboxOverride != agentsvc.RuntimeModeFullAccess {
		t.Fatalf("expected the remembered selection to heal, model=%q sandbox=%q", pv.modelOverride, pv.sandboxOverride)
	}
}

// When a pane's session disappears from the index, the pane falls back to New
// Session and must restore the project's remembered selection.
func TestComposerSelectionRestoresAfterStaleSession(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newComposerMemoryTestApp(t, h)
	proj, _, err := h.svc.AddProject("Alpha", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Existing", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.applyAgentIndex(snap)
	a.prefs.Composer.Projects = map[string]composerProjectSelection{
		proj.ID: {Model: "gpt-6.1-sol", Effort: "high", Sandbox: agentsvc.RuntimeModeFullAccess},
	}

	tt := newTester(t, a)
	tt.Frame()
	blkID := a.ensureLayout().activeWindow().FocusedBlockID
	blk := a.ensureLayout().Blocks[blkID]
	pv := a.agent.ensurePaneView(blkID)
	a.switchBlockSession(blk, sess.ID)
	tt.Frame()

	// The session vanishes from the index without going through the normal
	// unbind path.
	a.applyAgentIndex(agentsvc.IndexSnapshot{Projects: snap.Projects})
	a.pruneStaleBlockSessions()
	tt.Frame()

	if blk.SessionID != "" {
		t.Fatalf("expected the pane to fall back to a draft")
	}
	if pv.modelOverride != "gpt-6.1-sol" || pv.effortOverride != "high" || pv.sandboxOverride != agentsvc.RuntimeModeFullAccess {
		t.Fatalf("expected the remembered selection after the stale session, model=%q effort=%q sandbox=%q", pv.modelOverride, pv.effortOverride, pv.sandboxOverride)
	}
}
