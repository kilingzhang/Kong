package main

import (
	"encoding/json"
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

func newComposerMemoryTestApp(t *testing.T, h *agentTestHarness) *app {
	t.Helper()
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	a.agent.providerStat.DaemonLoaded = true
	a.agent.providerStat.Daemon = agentproto.DaemonStatus{
		Running:   true,
		CodexPath: "/usr/local/bin/codex",
		Models: []agentproto.ModelOption{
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

	// prefs.Preferences from an older version can contain a project access mode.
	legacy := fmt.Sprintf(`{"projects":{%q:{"model":"gpt-6.1-sol","effort":"high","sandbox":"read-only"}}}`, proj.ID)
	if err := json.Unmarshal([]byte(legacy), &a.prefs.Composer); err != nil {
		t.Fatal(err)
	}

	tt := newTester(t, a)
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, "GPT-6.1-Sol · High"); !ok {
		t.Fatalf("expected restored model label, texts=%v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RolePopUpButton, a.msg().AgentSandboxFullAccess()); !ok {
		t.Fatalf("expected default Full access label, texts=%v", tt.Texts())
	}
}

// Pick model, effort, and access mode in the New Session pane, open an
// existing session from the sidebar, then return with the sidebar New chat
// button. Model and effort are remembered while access starts at its default.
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
	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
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
	// Pick Read only for this draft.
	click(a.msg().AgentSandboxFullAccess())
	click(a.msg().AgentSandboxReadOnly())

	if pv.pickerUI.modelOverride != "gpt-6.1-sol" || pv.pickerUI.effortOverride != "high" || pv.pickerUI.sandboxOverride != agentproto.RuntimeModeReadOnly {
		t.Fatalf("selection not applied in draft: model=%q effort=%q sandbox=%q", pv.pickerUI.modelOverride, pv.pickerUI.effortOverride, pv.pickerUI.sandboxOverride)
	}
	if sel, ok := a.gwMgr().ComposerSelectionForProject(proj.ID); !ok || sel.Model != "gpt-6.1-sol" {
		t.Fatalf("expected prefs to hold the selection, got %+v ok=%v", sel, ok)
	}

	// Open the existing session from the sidebar.
	click("Existing")
	if blk := a.wsCtrl().EnsureLayout().Blocks[blkID]; blk == nil || blk.SessionID != sess.ID {
		t.Fatalf("expected block bound to session %q", sess.ID)
	}

	// Back to New Session.
	click(a.msg().SidebarNewChat())
	if blk := a.wsCtrl().EnsureLayout().Blocks[blkID]; blk == nil || blk.SessionID != "" {
		t.Fatalf("expected draft pane after New chat")
	}
	if pv.pickerUI.modelOverride != "gpt-6.1-sol" || pv.pickerUI.effortOverride != "high" || pv.pickerUI.sandboxOverride != "" {
		t.Fatalf("selection lost after session round trip: model=%q effort=%q sandbox=%q", pv.pickerUI.modelOverride, pv.pickerUI.effortOverride, pv.pickerUI.sandboxOverride)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "GPT-6.1-Sol · High"); !ok {
		t.Fatalf("expected restored model label after round trip, texts=%v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RolePopUpButton, a.msg().AgentSandboxFullAccess()); !ok {
		t.Fatalf("expected default Full access label after round trip, texts=%v", tt.Texts())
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
	a.prefs.Composer.Projects = map[string]prefs.ComposerProjectSelection{
		proj.ID: {Model: "gpt-6.1-sol", Effort: "high"},
	}

	tt := newTester(t, a)
	tt.Frame()
	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	blk := a.wsCtrl().EnsureLayout().Blocks[blkID]
	pv := a.agent.ensurePaneView(blkID)

	// Open the untouched empty session, as the sidebar does.
	a.switchBlockSession(blk, empty.ID)
	tt.Frame()
	if pv.pickerUI.modelOverride != "gpt-6.1-sol" || pv.pickerUI.effortOverride != "high" || pv.pickerUI.sandboxOverride != "" {
		t.Fatalf("empty session did not start from the remembered selection: model=%q effort=%q sandbox=%q", pv.pickerUI.modelOverride, pv.pickerUI.effortOverride, pv.pickerUI.sandboxOverride)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "GPT-6.1-Sol · High"); !ok {
		t.Fatalf("expected model label in empty session, texts=%v", tt.Texts())
	}

	// Switch to another session and back.
	a.switchBlockSession(blk, other.ID)
	tt.Frame()
	a.switchBlockSession(blk, empty.ID)
	tt.Frame()
	if pv.pickerUI.modelOverride != "gpt-6.1-sol" || pv.pickerUI.effortOverride != "high" || pv.pickerUI.sandboxOverride != "" {
		t.Fatalf("empty session lost selection: model=%q effort=%q sandbox=%q", pv.pickerUI.modelOverride, pv.pickerUI.effortOverride, pv.pickerUI.sandboxOverride)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "GPT-6.1-Sol · High"); !ok {
		t.Fatalf("expected restored model label in empty session, texts=%v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RolePopUpButton, a.msg().AgentSandboxFullAccess()); !ok {
		t.Fatalf("expected default Full access label in empty session, texts=%v", tt.Texts())
	}
}

// A change in an existing session keeps the effective model and effort
// available to the next New Session.
func TestComposerSelectionRememberedFromSession(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newComposerMemoryTestApp(t, h)
	proj, _, err := h.svc.AddProject("Alpha", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSessionWithSandbox(proj.ID, "Existing", "gpt-5.4", "medium", agentproto.RuntimeModeReadOnly)
	if err != nil {
		t.Fatal(err)
	}
	a.applyAgentIndex(snap)

	tt := newTester(t, a)
	tt.Frame()
	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	blk := a.wsCtrl().EnsureLayout().Blocks[blkID]
	pv := a.agent.ensurePaneView(blkID)

	a.switchBlockSession(blk, sess.ID)
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RolePopUpButton, a.msg().AgentSandboxReadOnly()); !ok {
		t.Fatalf("expected existing session to show its saved Read only mode: %v", tt.Texts())
	}

	// Change only the access mode; the session's own model and effort must be
	// remembered together with it.
	pv.pickerUI.sandboxOverride = agentproto.RuntimeModeFullAccess
	a.agentRememberComposerSelection(blk, pv)
	sel, ok := a.gwMgr().ComposerSelectionForProject(proj.ID)
	if !ok || sel.Model != "gpt-5.4" || sel.Effort != "medium" {
		t.Fatalf("expected session selection remembered, got %+v ok=%v", sel, ok)
	}

	// The next New Session starts from that selection.
	a.agentCreateSession(proj.ID, "")
	tt.Frame()
	if pv.pickerUI.modelOverride != "gpt-5.4" || pv.pickerUI.effortOverride != "medium" || pv.pickerUI.sandboxOverride != "" {
		t.Fatalf("new session did not inherit the last selection: model=%q effort=%q sandbox=%q", pv.pickerUI.modelOverride, pv.pickerUI.effortOverride, pv.pickerUI.sandboxOverride)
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
	a.prefs.Composer.Projects = map[string]prefs.ComposerProjectSelection{
		proj.ID: {Model: "auto/deepseek-v4.1-flash"},
	}

	// Startup sees a partial list that does not include the remembered model.
	a.agent.providerStat.Daemon.Models = []agentproto.ModelOption{
		{Model: "gpt-5.4", DisplayName: "GPT-5.4", IsDefault: true, DefaultReasoningEffort: "low", SupportedEfforts: []string{"low", "medium", "high"}},
	}
	tt := newTester(t, a)
	tt.Frame()
	pv := a.agent.ensurePaneView(a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID)
	if pv.pickerUI.modelOverride != "" {
		t.Fatalf("expected the unknown model to be held back, got %q", pv.pickerUI.modelOverride)
	}
	if _, ok := tt.AccessByRole(ui.RolePopUpButton, a.msg().AgentSandboxFullAccess()); !ok {
		t.Fatalf("expected Full access while the model list is incomplete: %v", tt.Texts())
	}

	// The full catalog arrives later.
	a.agent.providerStat.Daemon.Models = append(a.agent.providerStat.Daemon.Models, agentproto.ModelOption{
		Model: "auto/deepseek-v4.1-flash", DisplayName: "DeepSeek V4.1 Flash · routing group",
		DefaultReasoningEffort: "low", SupportedEfforts: []string{"low", "medium", "high"},
	})
	a.invalidateAllWindows()
	tt.Frame()
	if pv.pickerUI.modelOverride != "auto/deepseek-v4.1-flash" || pv.pickerUI.sandboxOverride != "" {
		t.Fatalf("expected the remembered selection to heal, model=%q sandbox=%q", pv.pickerUI.modelOverride, pv.pickerUI.sandboxOverride)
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
	a.prefs.Composer.Projects = map[string]prefs.ComposerProjectSelection{
		proj.ID: {Model: "gpt-6.1-sol", Effort: "high"},
	}

	tt := newTester(t, a)
	tt.Frame()
	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	blk := a.wsCtrl().EnsureLayout().Blocks[blkID]
	pv := a.agent.ensurePaneView(blkID)
	a.switchBlockSession(blk, sess.ID)
	tt.Frame()

	// The session vanishes from the index without going through the normal
	// unbind path.
	a.applyAgentIndex(agentproto.IndexSnapshot{Projects: snap.Projects})
	a.pruneStaleBlockSessions()
	tt.Frame()

	if blk.SessionID != "" {
		t.Fatalf("expected the pane to fall back to a draft")
	}
	if pv.pickerUI.modelOverride != "gpt-6.1-sol" || pv.pickerUI.effortOverride != "high" || pv.pickerUI.sandboxOverride != "" {
		t.Fatalf("expected the remembered selection after the stale session, model=%q effort=%q sandbox=%q", pv.pickerUI.modelOverride, pv.pickerUI.effortOverride, pv.pickerUI.sandboxOverride)
	}
}
