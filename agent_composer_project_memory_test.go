package main

import (
	chat "kong/internal/ui/chat"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/ui/kit"
)

func TestComposerProjectSelectionMemory(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	a.chatCtrl().State.ProviderStat.DaemonLoaded = true
	a.chatCtrl().State.ProviderStat.Daemon = agentproto.DaemonStatus{
		Running:   true,
		CodexPath: "/usr/local/bin/codex",
		Models: []agentproto.ModelOption{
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
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.Frame()

	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	if pv.ComposerSelProject != projA.ID {
		t.Fatalf("expected draft composer bound to first project %q, got %q", projA.ID, pv.ComposerSelProject)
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
	if pv.PickerUI.ModelOverride != "gpt-6.1-sol" {
		t.Fatalf("expected model gpt-6.1-sol after shortcut pick, got %q", pv.PickerUI.ModelOverride)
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
	highX := sliderInfo.Bounds.X + sliderInfo.Bounds.W - chat.EffortStopInset
	tt.ClickAt(highX, sliderInfo.Bounds.Y+sliderInfo.Bounds.H/2)
	tt.Advance(450 * time.Millisecond)
	tt.Frame()
	if pv.PickerUI.EffortOverride != "high" {
		t.Fatalf("expected effort high, got %q", pv.PickerUI.EffortOverride)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	// Pick Read only for this draft.
	click(t, tt, a.msg().AgentSandboxFullAccess())
	tt.Frame()
	chooseOption(a.msg().AgentSandboxReadOnly())
	if pv.PickerUI.SandboxOverride != agentproto.RuntimeModeReadOnly {
		t.Fatalf("expected read-only sandbox, got %q", pv.PickerUI.SandboxOverride)
	}

	sel, ok := a.gwMgr().ComposerSelectionForProject(projA.ID)
	if !ok || sel.Model != "gpt-6.1-sol" || sel.Effort != "high" {
		t.Fatalf("expected project A selection remembered, got %+v (ok=%v)", sel, ok)
	}

	// Switch project: model and effort follow the project, access follows the draft.
	projTrigger, ok := tt.AccessByRole(ui.RolePopUpButton, projA.Name)
	if !ok {
		t.Fatalf("missing project selector %q", projA.Name)
	}
	tt.ClickAt(projTrigger.Bounds.X+projTrigger.Bounds.W/2, projTrigger.Bounds.Y+projTrigger.Bounds.H/2)
	tt.Frame()
	chooseOption(projB.Name)
	if pv.ComposerSelProject != projB.ID {
		t.Fatalf("expected composer bound to project B %q, got %q", projB.ID, pv.ComposerSelProject)
	}
	if pv.PickerUI.ModelOverride != "" || pv.PickerUI.EffortOverride != "" || pv.PickerUI.SandboxOverride != agentproto.RuntimeModeReadOnly {
		t.Fatalf("project B must not inherit project A selection: model=%q effort=%q sandbox=%q", pv.PickerUI.ModelOverride, pv.PickerUI.EffortOverride, pv.PickerUI.SandboxOverride)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "Default Model · Low"); !ok {
		t.Fatalf("expected project B default Model·Effort label: %v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RolePopUpButton, a.msg().AgentSandboxReadOnly()); !ok {
		t.Fatalf("expected draft's read-only sandbox label: %v", tt.Texts())
	}

	// Switch back: project A's remembered selection returns.
	projTrigger, ok = tt.AccessByRole(ui.RolePopUpButton, projB.Name)
	if !ok {
		t.Fatalf("missing project selector %q after switch", projB.Name)
	}
	tt.ClickAt(projTrigger.Bounds.X+projTrigger.Bounds.W/2, projTrigger.Bounds.Y+projTrigger.Bounds.H/2)
	tt.Frame()
	chooseOption(projA.Name)
	if pv.ComposerSelProject != projA.ID {
		t.Fatalf("expected composer bound back to project A, got %q", pv.ComposerSelProject)
	}
	if pv.PickerUI.ModelOverride != "gpt-6.1-sol" || pv.PickerUI.EffortOverride != "high" || pv.PickerUI.SandboxOverride != agentproto.RuntimeModeReadOnly {
		t.Fatalf("expected project A selection restored, got model=%q effort=%q sandbox=%q", pv.PickerUI.ModelOverride, pv.PickerUI.EffortOverride, pv.PickerUI.SandboxOverride)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "GPT-6.1-Sol · High"); !ok {
		t.Fatalf("expected restored GPT-6.1-Sol · High label: %v", tt.Texts())
	}
	// A fresh New Session keeps the model and effort and defaults to Full access.
	a.chatCtrl().AgentCreateSession(projA.ID, "")
	tt.Frame()
	if pv.PickerUI.ModelOverride != "gpt-6.1-sol" || pv.PickerUI.EffortOverride != "high" || pv.PickerUI.SandboxOverride != "" {
		t.Fatalf("expected new session command to restore project selection, got model=%q effort=%q sandbox=%q", pv.PickerUI.ModelOverride, pv.PickerUI.EffortOverride, pv.PickerUI.SandboxOverride)
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "GPT-6.1-Sol · High"); !ok {
		t.Fatalf("expected new session to show GPT-6.1-Sol · High: %v", tt.Texts())
	}
	if _, ok := tt.AccessByRole(ui.RolePopUpButton, a.msg().AgentSandboxFullAccess()); !ok {
		t.Fatalf("expected new session to show Full access: %v", tt.Texts())
	}
}

func TestComposerProjectSelectionPersistsAcrossRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "Kong", "preferences.json")
	t.Setenv("KONG_PREFERENCES_PATH", path)

	gw := newFakeGateway("host:composer-proj-mem")
	a := newApp()
	if err := a.loadPreferences(); err != nil {
		t.Fatal(err)
	}
	a.setTestGateway(gw)
	a.setComposerSelectionForProject("proj-1", "", "gpt-6.1-sol", "high")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("stateless client must not write preferences.json: err=%v", err)
	}

	b := newApp()
	if err := b.loadPreferences(); err != nil {
		t.Fatal(err)
	}
	b.setTestGateway(gw)
	sel, ok := b.gwMgr().ComposerSelectionForProject("proj-1")
	if !ok || sel.Model != "gpt-6.1-sol" || sel.Effort != "high" {
		t.Fatalf("expected project selection restored from MeshProfile, got %+v (ok=%v)", sel, ok)
	}

	b.setComposerSelectionForProject("proj-1", "", "", "")
	c := newApp()
	if err := c.loadPreferences(); err != nil {
		t.Fatal(err)
	}
	c.setTestGateway(gw)
	if _, ok := c.gwMgr().ComposerSelectionForProject("proj-1"); ok {
		t.Fatal("expected cleared project selection to be dropped from MeshProfile")
	}
}

func TestComposerBottomContextStripCompact(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.material = 1
	a.prefs.Interface.Material = 1
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	a.chatCtrl().State.ProviderStat.DaemonLoaded = true
	a.chatCtrl().State.ProviderStat.Daemon = agentproto.DaemonStatus{
		Running:   true,
		CodexPath: "/usr/local/bin/codex",
		Models: []agentproto.ModelOption{
			{Model: "gpt-5.4", DisplayName: "DeepSeek V4.1 Flash 1017 · CodeMaker", IsDefault: true, DefaultReasoningEffort: "xhigh", SupportedEfforts: []string{"low", "medium", "high", "xhigh"}},
		},
	}

	proj, snap, err := h.svc.AddProject("utility-x-cli", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	a.chatCtrl().State.StatCaches.GitBranchCache[qualifyServerEntityID(localServerID, filepath.Clean(proj.RootPath))] = &chat.AgentGitBranchEntry{
		Branch:    "develop",
		IsRepo:    true,
		CheckedAt: time.Now(),
	}

	tt := newTester(t, a)
	tt.Frame()

	projBtn, ok := tt.AccessByRole(ui.RolePopUpButton, proj.Name)
	if !ok {
		t.Fatalf("missing project selector button %q, texts=%v", proj.Name, tt.Texts())
	}
	wtModeLabel := a.msg().WtModeLocal()
	branchBtn, ok := tt.AccessByRole(ui.RoleButton, wtModeLabel)
	if !ok {
		branch, isRepo := a.chatCtrl().AgentGitBranchForProject(proj)
		t.Fatalf("missing workspace mode button %q, proj=%+v branch=%q isRepo=%v cache=%+v texts=%v", wtModeLabel, proj, branch, isRepo, a.chatCtrl().State.StatCaches.GitBranchCache, tt.Texts())
	}
	dotR, ok := tt.Find("·")
	if !ok {
		t.Fatalf("missing separator dot, texts=%v", tt.Texts())
	}

	saveMMRenderSnapshot(t, tt, "composer_bottom_context_strip.png")

	leftGapToDot := dotR.X - (projBtn.Bounds.X + projBtn.Bounds.W)
	rightGapFromDot := branchBtn.Bounds.X - (dotR.X + dotR.W)
	if leftGapToDot < -0.5 || leftGapToDot > 1 {
		t.Fatalf("expected compact gap between project selector and dot, got %.2f (proj=%+v dot=%+v)", leftGapToDot, projBtn.Bounds, dotR)
	}
	if rightGapFromDot < -0.5 || rightGapFromDot > 1 {
		t.Fatalf("expected compact gap between dot and branch selector, got %.2f (dot=%+v branch=%+v)", rightGapFromDot, dotR, branchBtn.Bounds)
	}
}

func TestNewSessionProjectRemembersLastSelectionAndDefaultsToLocal(t *testing.T) {
	prefsPath := filepath.Join(t.TempDir(), "Kong", "preferences.json")
	t.Setenv("KONG_PREFERENCES_PATH", prefsPath)

	gw := newFakeGateway("host:new-sess-proj-mem")
	a := newApp()
	if err := a.loadPreferences(); err != nil {
		t.Fatal(err)
	}
	a.setTestGateway(gw)
	a.motion = int(kit.MotionOff)

	host := kongproto.HostRecord{ID: "lab-pc-01", Label: "lab-pc-01"}
	a.gw.Hosts = []kongproto.HostRecord{host}
	a.gw.Nodes[host.ID] = &meshNodeState{ServerConnState: serverConnState{Record: host, Connected: true}}

	remoteSnap := agentproto.IndexSnapshot{
		Projects: []agentproto.Project{
			{ID: "proj-sampledata", Name: "sampledata", RootPath: "/srv/sampledata"},
		},
		Sessions: []agentproto.Session{
			{ID: "sess-remote", ProjectID: "proj-sampledata", Title: "Remote Work", Status: "running"},
		},
	}
	localSnap := agentproto.IndexSnapshot{
		Projects: []agentproto.Project{
			{ID: "proj-kong", Name: "Kong", RootPath: "/Users/dev/Kong"},
			{ID: "proj-mygo", Name: "mygo-kong", RootPath: "/Users/dev/mygo-kong"},
		},
		Sessions: []agentproto.Session{
			{ID: "sess-local", ProjectID: "proj-kong", Title: "Local Work"},
		},
	}
	remoteProjID := qualifyServerEntityID(host.ID, "proj-sampledata")
	remoteSessID := qualifyServerEntityID(host.ID, "sess-remote")

	// 1. Remote cache arrives before local index: default upgrades to local once local arrives.
	a.gwMgr().RecordServerAgentIndex(host.ID, remoteSnap)
	if a.chatCtrl().State.SidebarSearch.SelectedProjectID != remoteProjID {
		t.Fatalf("expected temporary fallback to only available remote project %q, got %q", remoteProjID, a.chatCtrl().State.SidebarSearch.SelectedProjectID)
	}
	a.gwMgr().RecordLocalAgentIndex(localSnap)
	if a.chatCtrl().State.SidebarSearch.SelectedProjectID != "proj-kong" {
		t.Fatalf("expected default project to upgrade to local proj-kong once local index arrives, got %q", a.chatCtrl().State.SidebarSearch.SelectedProjectID)
	}

	// 2. Viewing a remote session with no remembered choice still defaults New Session to a local project.
	a.chatCtrl().BindActivePaneToSession(remoteSessID)
	a.chatCtrl().TriggerShortcutNewSession()
	blk := a.wsCtrl().EnsureLayout().Blocks[a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID]
	if proj, ok := a.chatCtrl().AgentPaneProject(blk); !ok || proj.ID != "proj-kong" {
		t.Fatalf("expected New Session without remembered choice to default to local proj-kong, got ok=%v proj=%+v", ok, proj)
	}

	// 3. Changing project in New Session remembers the choice even after viewing a remote session.
	a.chatCtrl().AgentSelectProjectForPane(blk.ID, "proj-mygo")
	if got := a.gwMgr().RememberedNewSessionProjectID(); got != "proj-mygo" {
		t.Fatalf("expected remembered project proj-mygo, got %q", got)
	}
	a.chatCtrl().BindActivePaneToSession(remoteSessID)
	a.chatCtrl().TriggerShortcutNewSession()
	if proj, ok := a.chatCtrl().AgentPaneProject(blk); !ok || proj.ID != "proj-mygo" {
		t.Fatalf("expected New Session after viewing remote session to keep remembered proj-mygo, got ok=%v proj=%+v", ok, proj)
	}

	// 4. Explicitly choosing a remote project is remembered across restart even if local loads first.
	a.chatCtrl().AgentSelectProjectForPane(blk.ID, remoteProjID)
	a.chatCtrl().BindActivePaneToSession("sess-local")
	a.chatCtrl().TriggerShortcutNewSession()
	if proj, ok := a.chatCtrl().AgentPaneProject(blk); !ok || proj.ID != remoteProjID {
		t.Fatalf("expected explicitly chosen remote project %q to be remembered, got ok=%v proj=%+v", remoteProjID, ok, proj)
	}

	b := newApp()
	if err := b.loadPreferences(); err != nil {
		t.Fatal(err)
	}
	b.setTestGateway(gw)
	if got := b.gwMgr().RememberedNewSessionProjectID(); got != remoteProjID {
		t.Fatalf("expected persisted LastProjectID %q after restart, got %q", remoteProjID, got)
	}
	if prefs.DifferFromDefaults(b.prefs) {
		t.Fatal("composer last project memory should not count as modified settings")
	}
	b.gw.Hosts = []kongproto.HostRecord{host}
	b.gw.Nodes[host.ID] = &meshNodeState{ServerConnState: serverConnState{Record: host, Connected: true}}
	b.gwMgr().RecordLocalAgentIndex(localSnap)
	if b.chatCtrl().State.SidebarSearch.SelectedProjectID != "proj-kong" {
		t.Fatalf("expected temporary local default before remembered remote host connects, got %q", b.chatCtrl().State.SidebarSearch.SelectedProjectID)
	}
	b.gwMgr().RecordServerAgentIndex(host.ID, remoteSnap)
	if b.chatCtrl().State.SidebarSearch.SelectedProjectID != remoteProjID {
		t.Fatalf("expected remembered remote project %q restored once remote index arrives, got %q", remoteProjID, b.chatCtrl().State.SidebarSearch.SelectedProjectID)
	}

	// 5. If the remembered project disappears, New Session falls back to a local project.
	b.gwMgr().RecordServerAgentIndex(host.ID, agentproto.IndexSnapshot{})
	b.chatCtrl().TriggerShortcutNewSession()
	blkB := b.wsCtrl().EnsureLayout().Blocks[b.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID]
	if proj, ok := b.chatCtrl().AgentPaneProject(blkB); !ok || proj.ID != "proj-kong" {
		t.Fatalf("expected missing remembered project to fall back to local proj-kong, got ok=%v proj=%+v", ok, proj)
	}

	// 6. Resetting all settings preserves LastProjectID memory.
	b.gwMgr().SetRememberedNewSessionProjectID("proj-mygo")
	b.resetAllSettings(time.Now())
	if got := b.gwMgr().RememberedNewSessionProjectID(); got != "proj-mygo" {
		t.Fatalf("expected resetAllSettings to preserve LastProjectID proj-mygo, got %q", got)
	}
}
