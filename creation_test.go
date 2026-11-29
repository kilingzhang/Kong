package main

import (
	"context"
	"encoding/json"
	"fmt"
	"image/png"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/internal/creation"
	"kong/internal/kongd"
	"kong/internal/testpreview"
	"kong/locales"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
	creationui "kong/internal/ui/creation"
	"kong/internal/ui/kit"
	settingsui "kong/internal/ui/settings"
	"kong/internal/workshopslot"
)

func appendTestCreationTurn(a *app, sessID, turnID, userText, assistantText string) {
	sv := a.chatCtrl().State.EnsureSessionView(sessID)
	sv.Hydration.Hydrated = true
	uID := turnID + "-u"
	aID := turnID + "-a"
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "turn_started", SessionID: sessID, TurnID: turnID})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "item_started", SessionID: sessID, TurnID: turnID, ItemID: uID, Status: "user", Text: userText})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "item_started", SessionID: sessID, TurnID: turnID, ItemID: aID, Status: "assistant"})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "item_completed", SessionID: sessID, TurnID: turnID, ItemID: aID, Status: "assistant", DurationMs: 900, Text: assistantText})
	a.chatCtrl().ApplyAgentSessionEvent(agentproto.SessionEvent{Type: "turn_completed", SessionID: sessID, TurnID: turnID, Status: "completed"})
}

func seedCreationIsolationFixtures(t *testing.T) (*app, *agentsvc.Service, agentproto.Project, agentproto.Session, agentproto.Project, agentproto.Session) {
	t.Helper()
	stateDir := filepath.Join(t.TempDir(), "state")
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "Kong", "preferences.json"))

	svc, err := agentsvc.New(agentsvc.Options{StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	userProjDir := t.TempDir()
	selfRepoDir := workshopslot.RepoDir(stateDir)
	if err := os.MkdirAll(selfRepoDir, 0o700); err != nil {
		t.Fatal(err)
	}

	regProj, _, err := svc.AddProject("RegularProj", userProjDir)
	if err != nil {
		t.Fatal(err)
	}
	regSess, _, err := svc.CreateSession(regProj.ID, "Regular Chat", "", "")
	if err != nil {
		t.Fatal(err)
	}

	sysProj, sysSess, idx, err := svc.EnsureCreationSession(agentproto.CreationProjectName, selfRepoDir, "Creation Mode", false)
	if err != nil {
		t.Fatal(err)
	}

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.server.Cfg = daemonctl.Config{StateDir: stateDir}
	a.setTestAgentService(svc)
	a.chatCtrl().ApplyAgentIndex(idx)
	return a, svc, regProj, regSess, sysProj, sysSess
}

func TestCreationKongProjectSelectorAndMultiSession(t *testing.T) {
	// Before the built-in Creation Mode project is initialized on disk, Project Filter
	// still surfaces the Creation Mode project while codexUserProjects() only
	// reports added folders.
	t.Run("virtual_kong_in_selectors_before_init", func(t *testing.T) {
		stateDir := filepath.Join(t.TempDir(), "state")
		t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "Kong", "preferences.json"))
		svc, err := agentsvc.New(agentsvc.Options{StateDir: stateDir})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = svc.Close() })
		regProj, idx, err := svc.AddProject("RegularProj", t.TempDir())
		if err != nil {
			t.Fatal(err)
		}

		a := newApp()
		a.prefs.Interface.Language = "en"
		a.motion = int(kit.MotionOff)
		a.setTestAgentService(svc)
		a.chatCtrl().ApplyAgentIndex(idx)

		if a.chatCtrl().HasCreationProject() {
			t.Fatal("expected hasCreationProject() == false before initialization")
		}
		if got := a.chatCtrl().AgentUserProjects(); len(got) != 1 || got[0].ID != regProj.ID {
			t.Fatalf("expected codexUserProjects() == [%s], got %+v", regProj.ID, got)
		}
		filtered := a.chatCtrl().AgentFilteredProjects("")
		foundVirtual := false
		for _, p := range filtered {
			if p.ID == creationui.VirtualProjectID && p.Name == agentproto.CreationProjectName && p.IsCreation() {
				foundVirtual = true
			}
		}
		if !foundVirtual {
			t.Fatalf("expected virtual Kong entry in codexFilteredProjects before init, got %+v", filtered)
		}

		tt := newTester(t, a)
		tt.Frame()
		click(t, tt, a.msg().SidebarProjectFilter())
		tt.Frame()
		if !tt.HasText(a.msg().CreationSessionTitle()) {
			t.Fatal("expected Creation Mode in sidebar Projects popover before first creation open")
		}
		a.chatCtrl().State.SidebarSearch.ProjectFilterOpen = false
		tt.Frame()

		// Open the bottom composer project selector popup and verify Creation Mode is listed.
		blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
		_ = blkID
		projBtn, ok := tt.AccessByRole(ui.RolePopUpButton, "RegularProj")
		if !ok {
			t.Fatal("expected bottom composer project selector popup button labeled RegularProj")
		}
		cx, cy := projBtn.Bounds.X+projBtn.Bounds.W/2, projBtn.Bounds.Y+projBtn.Bounds.H/2
		tt.Press(cx, cy)
		tt.Release(cx, cy)
		tt.Frame()
		if !tt.HasText(a.msg().CreationSessionTitle()) {
			t.Fatal("expected Creation Mode in bottom composer project selector before first creation open")
		}
	})

	a, svc, regProj, regSess, sysProj, sysSess := seedCreationIsolationFixtures(t)
	if !sysProj.IsCreation() || !sysSess.IsCreation() || sysProj.Name != agentproto.CreationProjectName {
		t.Fatalf("expected system project (%q) & session to be flagged IsCreation: proj=%+v sess=%+v", agentproto.CreationProjectName, sysProj, sysSess)
	}
	if kit.ProjectMonogram(sysProj.Name) != "KO" {
		t.Fatalf("expected KO monogram for %q, got %q", sysProj.Name, kit.ProjectMonogram(sysProj.Name))
	}

	userProjs := a.chatCtrl().AgentUserProjects()
	if len(userProjs) != 2 || userProjs[0].ID != regProj.ID || userProjs[1].ID != sysProj.ID {
		t.Fatalf("codexUserProjects() = %+v, want [%s, %s]", userProjs, regProj.ID, sysProj.ID)
	}

	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(regSess.ID)
	tt.Frame()

	// Both regular session and Kong creation session appear in the sidebar.
	if !tt.HasText("Regular Chat") || !tt.HasText("Creation Mode") {
		t.Fatal("expected both Regular Chat and Creation Mode sessions in sidebar")
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "Creation Mode"); !ok {
		t.Fatal("expected Creation Mode button in sidebar")
	}

	// Focusing the Kong session sets selectedProjectID to Kong, shows the
	// [KO] Creation Mode header, and exposes interactive bottom project selector.
	a.chatCtrl().BindActivePaneToSession(sysSess.ID)
	tt.Frame()
	if a.chatCtrl().State.SidebarSearch.SelectedProjectID != sysProj.ID {
		t.Fatalf("selectedProjectID = %q, want %q", a.chatCtrl().State.SidebarSearch.SelectedProjectID, sysProj.ID)
	}
	if !tt.HasText("KO") || !tt.HasText("Creation Mode") || !tt.HasText("Open Creative Workshop") || !tt.HasText("Vanilla") {
		t.Fatal("expected [KO] Creation Mode header, Open Creative Workshop CTA, and Vanilla status pill inside active creation session")
	}
	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	if info, ok := tt.AccessByRole(ui.RolePopUpButton, a.msg().CreationSessionTitle()); !ok || info.Bounds.W <= 0 {
		t.Fatalf("expected interactive bottom composer project selector labeled Creation Mode, got ok=%v info=%+v", ok, info)
	}

	// Triggering New chat while inside Kong opens a new unbound draft pane under Kong with header customization controls.
	a.chatCtrl().TriggerShortcutNewSession()
	tt.Frame()
	if a.wsCtrl().EnsureLayout().Blocks[blkID].SessionID != "" {
		t.Fatalf("expected unbound draft pane after New chat, got SessionID=%q", a.wsCtrl().EnsureLayout().Blocks[blkID].SessionID)
	}
	if !tt.HasText("KO") || !tt.HasText("Creation Mode") || !tt.HasText("Vanilla") || !tt.HasText("Open Creative Workshop") {
		t.Fatal("expected [KO] Creation Mode header controls on unbound New Session pane under Kong project")
	}

	// Creating a second session under Kong produces an IsCreation session visible alongside the first in sidebar & palette.
	sess2, idx2, err := svc.CreateSession(sysProj.ID, "Second Creation Mode Session", "", "")
	if err != nil {
		t.Fatalf("CreateSession under Kong: %v", err)
	}
	if !sess2.IsCreation() || sess2.ID == sysSess.ID {
		t.Fatalf("expected distinct second IsCreation session, got %+v", sess2)
	}
	a.chatCtrl().ApplyAgentIndex(idx2)
	a.chatCtrl().BindActivePaneToSession(sess2.ID)
	tt.Frame()
	if !tt.HasText("Creation Mode") || !tt.HasText("Second Creation Mode Session") {
		t.Fatal("expected multiple Kong sessions visible in sidebar for switching")
	}

	// Quick Palette exposes both Creation Mode commands and Kong sessions.
	tt.Key(ui.Super, ui.KeyK)
	tt.Frame()
	if !tt.HasText("Enter Creation Mode") || !tt.HasText("Open Creative Workshop") || !tt.HasText("Second Creation Mode Session") {
		t.Fatal("expected Creation Mode commands and Kong sessions in Quick Palette")
	}
}

func TestCreationIdleProjectHiddenFromSidebar(t *testing.T) {
	a, svc, _, regSess, _, sysSess := seedCreationIsolationFixtures(t)
	if _, err := svc.ArchiveSession(context.Background(), sysSess.ID); err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(svc.Index())

	host := kongproto.HostRecord{ID: "remote", Label: "Remote Mac"}
	a.gw.Hosts = []kongproto.HostRecord{host}
	a.gw.Nodes[host.ID] = &meshNodeState{ServerConnState: serverConnState{Record: host, Connected: true, TransportKind: "ssh"}}
	a.server.Connected = true

	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(regSess.ID)
	tt.Frame()

	if _, ok := tt.AccessByRole(ui.RoleButton, a.msg().CreationSessionTitle()); ok {
		t.Fatal("expected the idle Creation Mode project row to stay out of the sidebar")
	}

	click(t, tt, a.msg().SidebarProjectFilter())
	tt.Frame()
	if !tt.HasText(a.msg().CreationSessionTitle()) {
		t.Fatal("expected Creation Mode to remain selectable from the project filter")
	}
}

// TestCreationHeaderBreadcrumbModeThenSessionName pins the Creation Mode pane
// header to "Creation Mode / <session name>": the mode leads, the session's own
// title follows, and an unopened draft keeps the untitled session placeholder.
func TestCreationHeaderBreadcrumbModeThenSessionName(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "state")
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "Kong", "preferences.json"))
	svc, err := agentsvc.New(agentsvc.Options{StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	selfRepoDir := workshopslot.RepoDir(stateDir)
	if err := os.MkdirAll(selfRepoDir, 0o700); err != nil {
		t.Fatal(err)
	}
	// The session title is unique so "Creation Mode" can only come from the
	// header's leading crumb, never from the sidebar row.
	sysProj, sysSess, idx, err := svc.EnsureCreationSession(agentproto.CreationProjectName, selfRepoDir, "Breadcrumb Session Name", false)
	if err != nil {
		t.Fatal(err)
	}

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.server.Cfg = daemonctl.Config{StateDir: stateDir}
	a.setTestAgentService(svc)
	a.chatCtrl().ApplyAgentIndex(idx)
	// Add a second project for the sidebar scope below.
	otherProj, otherIdx, err := svc.AddProject("Other", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(otherIdx)

	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(sysSess.ID)
	// Scope the sidebar to the other project after binding (binding reveals the
	// session's project and clears any filter), so the Creation Mode session row
	// whose project sublabel now reads "Creation Mode" too stays out of the label
	// list and the header crumb is the first match.
	a.chatCtrl().State.SidebarSearch.ProjectFilterIDs = map[string]bool{otherProj.ID: true}
	tt.Frame()

	headerCrumb := func(label string) ui.Rect {
		t.Helper()
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("missing %q in header, texts=%v", label, tt.Texts())
		}
		if r.Y < 0 || r.Y+r.H > 40 {
			t.Fatalf("expected %q inside the 36pt pane header band, got %+v", label, r)
		}
		return r
	}

	// The opened session leads with the mode crumb instead of the project name;
	// the session's own title (present in the sidebar row, so only checked for
	// presence) is what follows it.
	headerCrumb(a.msg().CreationSessionTitle())
	if !tt.HasText("Breadcrumb Session Name") {
		t.Fatalf("expected the real session name in the opened Creation Mode pane, texts=%v", tt.Texts())
	}
	// The workspace project presents itself under the mode name too; the stored
	// project name stays internal.
	if got := kit.ProjectDisplayName(a.msg(), sysProj); got != a.msg().CreationSessionTitle() {
		t.Fatalf("expected the Creation Mode project to display as %q, got %q", a.msg().CreationSessionTitle(), got)
	}
	if info, ok := tt.AccessByRole(ui.RolePopUpButton, a.msg().CreationSessionTitle()); !ok || info.Bounds.W <= 0 {
		t.Fatalf("expected the bottom composer project selector to show %q, got ok=%v info=%+v", a.msg().CreationSessionTitle(), ok, info)
	}
	saveHeader := func(name string) {
		dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR"))
		if dir == "" {
			return
		}
		t.Helper()
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		tt.Frame()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}
	saveHeader("creation-breadcrumb-01-session")

	// A fresh draft under Creation Mode keeps the mode crumb and falls back to
	// the untitled session placeholder until its first prompt names the session.
	a.chatCtrl().AgentCreateSession(sysProj.ID, "")
	// Creating a session reveals its project and clears the filter; scope the
	// sidebar back to the other project so the hidden session row keeps the
	// header crumb the first "Creation Mode" label again.
	a.chatCtrl().State.SidebarSearch.ProjectFilterIDs = map[string]bool{otherProj.ID: true}
	tt.Frame()
	if blk := a.wsCtrl().EnsureLayout().Blocks[a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID]; blk == nil || blk.SessionID != "" {
		t.Fatalf("expected an unbound draft pane under Creation Mode")
	}
	scope := headerCrumb(a.msg().CreationSessionTitle())
	draftTitle := headerCrumb(a.msg().AgentUntitledSession())
	if !(scope.X+scope.W < draftTitle.X) {
		t.Fatalf("expected mode crumb %q left of session title %q, scope=%+v title=%+v", a.msg().CreationSessionTitle(), a.msg().AgentUntitledSession(), scope, draftTitle)
	}
	saveHeader("creation-breadcrumb-02-draft")
}

func TestCreationSessionBannerStatesAndBilingualMigration(t *testing.T) {
	a, _, _, _, _, sysSess := seedCreationIsolationFixtures(t)
	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(sysSess.ID)
	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID

	findRect := func(label string) ui.Rect {
		t.Helper()
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("missing %q in texts=%v", label, tt.Texts())
		}
		return r
	}

	// State 1: Toolchain missing -> controls live cleanly in the 36pt top pane header, leaving canvas clean.
	a.creation.Status = kongproto.StatusSnapshot{
		ActiveSlot:     kongproto.SlotFactory,
		CoreBuildID:    "factory",
		BundleVersion:  "0.1.0",
		RepoReady:      true,
		ToolchainReady: false,
	}
	a.creation.Loaded = true
	tt.Frame()
	if !tt.HasText("Prepare Creation Tools") || !tt.HasText("Vanilla") || !tt.HasText("Open Creative Workshop") {
		t.Fatalf("expected header status pill and actions, got texts=%v", tt.Texts())
	}
	if tt.HasText("Describe the Kong you want and it gets built · loads once checks pass") {
		t.Fatal("expected center canvas banner to be removed when header popover is closed")
	}
	statusR := findRect("Vanilla")
	timelineR := findRect("Open Creative Workshop")
	setupR := findRect("Prepare Creation Tools")
	for name, r := range map[string]ui.Rect{"Vanilla": statusR, "Open Creative Workshop": timelineR, "Prepare Creation Tools": setupR} {
		if r.Y < 0 || r.Y+r.H > 40 {
			t.Fatalf("expected %s inside top 36pt pane header band, got %+v", name, r)
		}
	}
	if !(statusR.X+statusR.W < timelineR.X && timelineR.X+timelineR.W < setupR.X) {
		t.Fatalf("expected left->right header distribution Vanilla < Open Creative Workshop < Prepare Creation Tools, got %+v %+v %+v", statusR, timelineR, setupR)
	}

	// State 2: Toolchain installing progress -> concise progress in header pill, full readout inside popover.
	a.creation.Status.ToolchainInstalling = true
	a.creation.Status.ToolchainStage = "downloading"
	a.creation.Status.ToolchainProgress = 0.45
	tt.Frame()
	if !tt.HasText("Toolchain 45%") {
		t.Fatalf("expected Toolchain 45%% header status pill, got %v", tt.Texts())
	}
	if tt.HasText("Preparing build tools (downloading) · 45%") {
		t.Fatal("expected detailed toolchain installing text to stay inside popover while closed")
	}
	click(t, tt, "Toolchain 45%")
	tt.Frame()
	if !tt.HasText("Preparing build tools (downloading) · 45%") {
		t.Fatalf("expected detailed progress inside open popover, got %v", tt.Texts())
	}

	// Dismiss popover with Escape.
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if a.chatCtrl().State.EnsurePaneView(blkID).ReqDeck.CreationPopoverOpen || tt.HasText("Preparing build tools (downloading) · 45%") {
		t.Fatal("expected Escape to close creation header popover")
	}

	// State 3: Build running + collapsible build log + fallback + upgrade migration banner + pending hot-swap CTA.
	a.creation.Status = kongproto.StatusSnapshot{
		ActiveSlot:            kongproto.SlotA,
		CoreBuildID:           "b-custom42",
		BundleVersion:         "0.2.0",
		RepoReady:             true,
		ToolchainReady:        true,
		BuildRunning:          true,
		BuildStage:            "gate1_tests",
		BuildProgress:         0.48,
		BuildDetail:           "TestCreationProgress",
		BuildLog:              "[gate1] running go test ./...\nok kong 0.25s",
		PendingReady:          true,
		PendingServerChanged:  false,
		LastReceipt:           &kongproto.GateReceipt{BuildID: "b-next99"},
		UpgradeFallbackReason: "app_upgraded",
		UpgradedFromSlot:      kongproto.SlotA,
		NeedsAdaptationCount:  1,
		Features: []kongproto.FeaturePatch{{
			ID:     "fp-1",
			Title:  "Custom Status Pill",
			Status: kongproto.FeatureStatusNeedsAdaptation,
		}},
	}
	tt.Frame()
	if !tt.HasText("1 item(s) to adapt") || !tt.HasText("Inspect & Build") || !tt.HasText("Load This Version (~1s)") || !tt.HasText("Open Creative Workshop") {
		t.Fatalf("missing expected header pills in build/apply state, got %v", tt.Texts())
	}
	if tt.HasText("Creating · Running related tests") {
		t.Fatal("expected build detail text to remain collapsed into popover while closed")
	}

	// Open popover via status pill and verify full details + build log toggle.
	click(t, tt, "1 item(s) to adapt")
	tt.Frame()
	if !tt.HasText("Creating · Running related tests") ||
		!tt.HasText("48%") ||
		!tt.HasText("Back to Vanilla") ||
		!tt.HasText("Adapt with AI") ||
		!tt.HasText("Copy Logs") ||
		!tt.HasText("Show Build Logs") {
		t.Fatalf("missing expected EN creation popover elements, got %v", tt.Texts())
	}
	if tt.HasText("gate1_tests") {
		t.Fatalf("raw internal stage id gate1_tests must not be shown in UI, got %v", tt.Texts())
	}

	click(t, tt, "Show Build Logs")
	tt.Frame()
	if !tt.HasText("ok kong 0.25s") || !tt.HasText("Hide Build Logs") {
		t.Fatal("expected expanded build logs")
	}
	click(t, tt, "Hide Build Logs")
	tt.Frame()
	if tt.HasText("ok kong 0.25s") {
		t.Fatal("expected build logs to collapse")
	}

	// Verify serverChanged updates header CTA label.
	a.creation.Status.PendingServerChanged = true
	tt.Frame()
	if !tt.HasText("Restart Kong Server & Load (~2s)") {
		t.Fatal("expected Restart Kong Server & Load (~2s) CTA when PendingServerChanged is true")
	}

	// Live switch to zh-Hans verifies full bilingual catalog across header & open popover.
	a.setLanguage("zh-Hans")
	a.creation.Status.PendingServerChanged = false
	tt.Frame()
	if !tt.HasText("1 件物品待适配") ||
		!tt.HasText("创造模式") ||
		!tt.HasText("描述你想要的 Kong，它会做出来 · 检查通过后可载入") ||
		!tt.HasText("正在生成 · 运行关联测试") ||
		!tt.HasText("复制日志") ||
		!tt.HasText("载入此版本 (~1s)") ||
		!tt.HasText("打开创意工坊") ||
		!tt.HasText("检查并生成") ||
		!tt.HasText("AI 自动适配新版") ||
		!tt.HasText("回到官方原版") {
		t.Fatalf("expected live zh-Hans translation in Creation Mode header & popover, got %v", tt.Texts())
	}
	allTexts := strings.Join(tt.Texts(), "\n")
	if strings.Contains(allTexts, "门"+"禁") || strings.Contains(allTexts, "底"+"座") {
		t.Fatalf("unexpected jargon in zh-Hans Creation Mode UI: %s", allTexts)
	}

	// Verify Build Failed header badge and narrow split overflow (< 360pt) moving actions into popover.
	a.creation.Status.BuildRunning = false
	a.creation.Status.NeedsAdaptationCount = 0
	a.creation.Status.BuildError = "gate 2 build libKongCore.dylib failed"
	tt.Frame()
	if !tt.HasText("生成失败") || !tt.HasText("gate 2 build libKongCore.dylib failed") {
		t.Fatalf("expected Build Failed header pill and error notice inside popover, got %v", tt.Texts())
	}
	a.wsCtrl().EnsureLayout().SplitBlock(blkID, "horizontal", blockKindAgentChat)
	tt.SetSize(1024, 678)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	tt.Frame()
	if !tt.HasText("打开创意工坊") || !tt.HasText("检查并生成") || !tt.HasText("载入此版本 (~1s)") {
		t.Fatalf("expected 50/50 split overflow to expose Open Creative Workshop, Build, and Load inside popover, got %v", tt.Texts())
	}
	var statusLeft, statusRight *ui.AccessInfo
	for i := range tt.AccessAll() {
		ai := tt.AccessAll()[i]
		if ai.Role != ui.RoleButton || ai.Bounds.Y >= 40 {
			continue
		}
		if ai.Name == "打开创意工坊" {
			t.Fatalf("expected Open Creative Workshop header pill to hide inside 374px split pane, got %+v", ai.Bounds)
		}
		if ai.Bounds.X > 650 && (ai.Name == "检查并生成" || ai.Name == "载入此版本 (~1s)") {
			t.Fatalf("expected focused 374px split pane with 7 icons to move %q into popover, got %+v", ai.Name, ai.Bounds)
		}
		if ai.Name == "生成失败" {
			cp := ai
			if ai.Bounds.X < 650 {
				statusLeft = &cp
			} else {
				statusRight = &cp
			}
		}
	}
	if statusLeft == nil || statusLeft.Bounds.W < 60 {
		t.Fatalf("expected unclipped status pill on 374px unfocused split pane, got %+v", statusLeft)
	}
	if statusRight == nil || statusRight.Bounds.W >= 55 {
		t.Fatalf("expected compact dot+chevron pill on focused 374px split pane, got %+v", statusRight)
	}
	tt.SetSize(640, 620)
	tt.Frame()
	if !tt.HasText("打开创意工坊") || !tt.HasText("检查并生成") || !tt.HasText("载入此版本 (~1s)") {
		t.Fatalf("expected narrow split overflow to expose Open Creative Workshop, Build, and Load inside popover, got %v", tt.Texts())
	}
}

func startCreationTestDaemon(t *testing.T, stateDir string) (daemonctl.Config, *kongrpc.Client, <-chan string) {
	t.Helper()
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "Kong", "preferences.json"))
	cfg, err := daemonctl.ResolveConfig(daemonctl.Config{StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := kongd.NewServer(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = srv.Run(ctx) }()

	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if st, err := daemonctl.ProbeStatus(ctx, cfg.SocketPath); err == nil && st.Running {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	evCh := make(chan string, 16)
	client, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:      cfg,
		ClientLabel: "creation-ui-test",
		AutoStart:   false,
		OnEvent: func(ev kongrpc.SequencedEvent) {
			if ev.Type == "creation_changed" {
				evCh <- string(ev.Data)
			}
		},
	})
	if err != nil {
		t.Fatalf("connect kongd: %v", err)
	}
	t.Cleanup(func() {
		cctx, ccancel := context.WithTimeout(context.Background(), time.Second)
		client.Close(cctx)
		ccancel()
	})
	return cfg, client, evCh
}

func seedTestFeaturePatch(t *testing.T, stateDir, id, title, status string, enabled bool) {
	t.Helper()
	srcV1 := filepath.Join(t.TempDir(), "src-v1")
	archiveV1 := filepath.Join(t.TempDir(), "v1.tar.zst")
	if err := os.MkdirAll(srcV1, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcV1, "go.mod"), []byte("module kong\n\ngo 1.27\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcV1, "main.go"), []byte("package main\nfunc marker() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	shaV1, err := creation.PackSourceTarZst(srcV1, archiveV1)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := creation.BootstrapBaselineFromArchive(stateDir, "0.1.0", shaV1, archiveV1); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workshopslot.RepoDir(stateDir), "main.go"), []byte("package main\nfunc marker() {}\n// "+id+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fp, err := creation.RecordFeatureFromWorktree(stateDir, creation.RecordFeatureRequest{
		Title:         title,
		PromptSummary: "Custom UI polish",
		Receipt:       &kongproto.GateReceipt{V: 1, BuildID: "b-" + id, BaseVersion: "0.1.0"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !enabled {
		if _, err := creation.ToggleFeature(stateDir, fp.ID, false); err != nil {
			t.Fatal(err)
		}
	}
	_ = status
}

func TestCreationTimelineDiffToggleExportAndReducedMotion(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "state")
	seedTestFeaturePatch(t, stateDir, "fp-badge", "Custom Footer Pill", kongproto.FeatureStatusActive, true)
	cfg, client, _ := startCreationTestDaemon(t, stateDir)

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)
	a.server.Cfg = cfg
	a.server.Client = client
	a.server.Connected = true

	a.settings.Navigate(settingsui.CategoryIndex("advanced"))
	tt := testpreview.NewTester(t, a.settingsView, 893, 572)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	a.creation.RefreshStatus()

	// Wait briefly for initial creation.status RPC to hydrate UI.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if a.creation.Loaded && len(a.creation.Status.Features) == 1 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !tt.HasText("Creative Workshop") || !tt.HasText("1 items enabled · 1 total") {
		t.Fatalf("expected 1 active item summary in Creation settings; loaded=%v err=%q texts=%v", a.creation.Loaded, a.creation.LastErr, tt.Texts())
	}

	// Open Creative Workshop subpage.
	click(t, tt, "Creative Workshop")
	tt.Frame()
	if !tt.HasText("Custom Footer Pill") {
		t.Fatal("expected workshop item card on Creative Workshop subpage")
	}
	ovR, okOv := tt.Find("Overview")
	itR, okIt := tt.Find("Workshop Items")
	coR, okCo := tt.Find("Collections")
	if !okOv || !okIt || !okCo || !(ovR.Y < itR.Y && itR.Y < coR.Y) {
		t.Fatalf("expected Overview -> Workshop Items -> Collections section order, got ov=%v(%v) it=%v(%v) co=%v(%v)", ovR, okOv, itR, okIt, coR, okCo)
	}
	if !tt.HasText("Vanilla · 0 items") {
		t.Fatalf("expected pinned Vanilla card in Collections section, got %v", tt.Texts())
	}

	// Diff disclosure respects Reduced Motion (instant expand & collapse).
	click(t, tt, "Diff (1 files)")
	tt.Frame()
	if !tt.HasText("+// fp-badge") || !tt.HasText("Hide Diff") {
		t.Fatal("expected inline unified diff lines after clicking Diff")
	}
	click(t, tt, "Hide Diff")
	tt.Frame()
	if tt.HasText("+// fp-badge") {
		t.Fatal("expected inline diff to collapse immediately under Reduced Motion")
	}

	// Submit to Official copies .patch diff to clipboard and shows 2s feedback timer.
	click(t, tt, "Submit to Official")
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if a.creation.CopiedExportPath != "" && tt.HasText("Copied .patch") {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !tt.HasText("Copied .patch") {
		t.Fatalf("expected Copied .patch confirmation label; path=%q err=%q", a.creation.CopiedExportPath, a.creation.LastErr)
	}
	if clip := tt.Clipboard(); !strings.Contains(clip, "+// fp-badge") {
		t.Fatalf("expected sanitized .patch diff in clipboard, got %q", clip)
	}
	if _, err := os.Stat(a.creation.CopiedExportPath); err != nil {
		t.Fatalf("expected exported patch file on disk: %v", err)
	}
	// Advance clock past 2s feedback timer to confirm automatic reset.
	tt.Advance(2100 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("Submit to Official") || tt.HasText("Copied .patch") {
		t.Fatal("expected Copied .patch label to reset after 2s")
	}

	// Toggle FeaturePatch enabled switch via kongd RPC & verify persistence on disk.
	swInfo, ok := tt.AccessByRole(ui.RoleSwitch, "")
	if !ok {
		t.Fatal("missing RoleSwitch for FeaturePatch enable toggle")
	}
	tt.ClickAt(swInfo.Bounds.X+swInfo.Bounds.W/2, swInfo.Bounds.Y+swInfo.Bounds.H/2)
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		tt.Frame()
		if len(a.creation.Status.Features) == 1 && !a.creation.Status.Features[0].Enabled {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if len(a.creation.Status.Features) == 0 || a.creation.Status.Features[0].Enabled {
		t.Fatal("expected FeaturePatch toggle RPC to disable fp-badge")
	}
}

func TestCreationHotSwapContinuityAndServerLifecycle(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "state")
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "Kong", "preferences.json"))

	a := newApp()
	a.server.Cfg = daemonctl.Config{StateDir: stateDir}
	a.settings.Navigate(settingsui.CategoryIndex("advanced"))
	a.settings.NavigateSubpage("creative_workshop")
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	splitBlkID := wl.SplitBlock(win.FocusedBlockID, "horizontal", blockKindAgentChat)
	if blk := wl.Blocks[splitBlkID]; blk != nil {
		blk.SessionID = "sess-self-1"
	}
	pv := a.chatCtrl().State.EnsurePaneView(splitBlkID)
	pv.Draft = "keep my unsaved draft"
	pv.PickerUI.ModelOverride = "gpt-5"

	var plans []creationui.SwitchPlan
	a.creation.SlotSwitchHook = func(p creationui.SwitchPlan) error {
		plans = append(plans, p)
		return nil
	}

	// Case A: UI-only edit keeps kongd running (ServerStopped == false).
	if err := a.creation.SwitchSlot(kongproto.SlotA, "b-ui1", "creation", false); err != nil {
		t.Fatal(err)
	}
	if len(plans) != 1 {
		t.Fatalf("expected 1 plan, got %d", len(plans))
	}
	pA := plans[0]
	if pA.ServerStopped {
		t.Fatal("UI-only slot swap must NOT stop kongd")
	}
	if !strings.Contains(strings.Join(pA.Args, " "), "--slot=slot-a") || !strings.Contains(strings.Join(pA.Args, " "), "--restore-snapshot="+pA.SnapshotPath) {
		t.Fatalf("unexpected respawn args: %v", pA.Args)
	}
	st, err := workshopslot.ReadActiveSlotState(stateDir)
	if err != nil || st.ActiveSlot != kongproto.SlotA || st.BuildID != "b-ui1" {
		t.Fatalf("unexpected active.json after switch: st=%+v err=%v", st, err)
	}

	// Restore into fresh app and confirm full layout, drafts, and unique nextID.
	b := newApp()
	b.restoreCreationUISnapshot(pA.SnapshotPath)
	if _, statErr := os.Stat(pA.SnapshotPath); !os.IsNotExist(statErr) {
		t.Fatalf("expected one-shot ui_snapshot.json to be removed after restore, err=%v", statErr)
	}
	restoredBlk := b.layout.Blocks[splitBlkID]
	if restoredBlk == nil || restoredBlk.SessionID != "sess-self-1" {
		t.Fatalf("expected restored block %s sessionID=sess-self-1, got %+v", splitBlkID, restoredBlk)
	}
	if b.chatCtrl().State.Panes[splitBlkID] == nil || b.chatCtrl().State.Panes[splitBlkID].Draft != "keep my unsaved draft" || b.chatCtrl().State.Panes[splitBlkID].PickerUI.ModelOverride != "gpt-5" {
		t.Fatalf("unsaved draft/model override not restored: %+v", b.chatCtrl().State.Panes[splitBlkID])
	}
	if b.settings.Nav.Selected != settingsui.CategoryIndex("advanced") || b.settings.Nav.Subpage != "creative_workshop" {
		t.Fatalf("settings route not restored: selected=%d subpage=%q", b.settings.Nav.Selected, b.settings.Nav.Subpage)
	}
	thirdID := b.layout.SplitBlock(splitBlkID, "vertical", blockKindAgentChat)
	if thirdID == "" || thirdID == splitBlkID || thirdID == win.FocusedBlockID {
		t.Fatalf("nextID collision after snapshot restore: got %q", thirdID)
	}

	// Case B: Server-domain edit stops kongd so host boots new kong binary.
	if err := a.creation.SwitchSlot(kongproto.SlotB, "b-srv2", "creation", true); err != nil {
		t.Fatal(err)
	}
	if len(plans) != 2 || !plans[1].ServerStopped {
		t.Fatalf("serverChanged=true swap must stop kongd: %+v", plans)
	}
}

func TestCreationChatTrackScrollThreeInputPaths(t *testing.T) {
	a, svc, _, _, _, sysSess := seedCreationIsolationFixtures(t)
	a.chatCtrl().ApplyAgentIndex(svc.Index())
	for i := 0; i < 16; i++ {
		appendTestCreationTurn(
			a,
			sysSess.ID,
			fmt.Sprintf("se-scroll-%d", i+1),
			fmt.Sprintf("Self-edit prompt step %d", i+1),
			fmt.Sprintf("Modified codex_ui.go section %d with clean padding and layout guards so the timeline overflows smoothly.", i+1),
		)
	}

	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(sysSess.ID)
	a.creation.Status = kongproto.StatusSnapshot{
		ActiveSlot:     kongproto.SlotFactory,
		ToolchainReady: true,
		RepoReady:      true,
	}
	a.creation.Loaded = true
	tt.Frame()
	tt.Frame()

	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	if pv.Scroll.MaxY <= 120 || !pv.Creating.PinnedBottom {
		t.Fatalf("expected overflowing pinned creation chat timeline, maxY=%.1f pinned=%v", pv.Scroll.MaxY, pv.Creating.PinnedBottom)
	}

	// 1. Mouse wheel upward unpins, downward re-pins.
	tt.Scroll(640, 320, 0, -240)
	tt.Frame()
	if pv.Creating.PinnedBottom {
		t.Fatal("mouse wheel upward did not unpin Creation Mode chat TrackScroll")
	}
	tt.Scroll(640, 320, 0, 480)
	tt.Frame()
	if !pv.Creating.PinnedBottom {
		t.Fatal("mouse wheel back to bottom did not re-pin Creation Mode chat TrackScroll")
	}

	// 2. Small-step trackpad swipes unpin away from bottom, and small steps down re-pin at bottom.
	for i := 0; i < 6; i++ {
		tt.Scroll(640, 320, 0, -12)
		tt.Frame()
	}
	if pv.Creating.PinnedBottom {
		t.Fatal("small-step trackpad swipe upward did not unpin Creation Mode chat TrackScroll")
	}
	for i := 0; i < 10; i++ {
		tt.Scroll(640, 320, 0, 18)
		tt.Frame()
	}
	if !pv.Creating.PinnedBottom {
		t.Fatal("small-step trackpad swipe back to bottom did not re-pin Creation Mode chat TrackScroll")
	}

	// 3. Scrollbar thumb drag upward unpins, drag downward re-pins.
	var scrollBox ui.Rect
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleScroll && info.Bounds.X > scrollBox.X && info.Bounds.W > 200 {
			scrollBox = info.Bounds
		}
	}
	if scrollBox.W == 0 {
		scrollBox = ui.Rect{X: 250, Y: 44, W: 850, H: 600}
	}
	thumbBar := ui.Scrollbar{Box: scrollBox, View: scrollBox.H, Content: scrollBox.H + pv.Scroll.MaxY, Offset: pv.Scroll.Y}
	start, span := thumbBar.Thumb()
	thumbX := scrollBox.X + scrollBox.W - 4
	thumbY := start + span/2
	tt.Move(thumbX, thumbY)
	tt.Frame()
	tt.Press(thumbX, thumbY)
	tt.Move(thumbX, scrollBox.Y+24)
	tt.Release(thumbX, scrollBox.Y+24)
	tt.Frame()
	if pv.Creating.PinnedBottom {
		t.Fatal("scrollbar thumb drag upward did not unpin Creation Mode chat TrackScroll")
	}
	thumbBar.Offset = pv.Scroll.Y
	start, span = thumbBar.Thumb()
	tt.Press(thumbX, start+span/2)
	tt.Move(thumbX, scrollBox.Y+scrollBox.H-8)
	tt.Release(thumbX, scrollBox.Y+scrollBox.H-8)
	tt.Frame()
	if !pv.Creating.PinnedBottom {
		t.Fatal("scrollbar thumb drag back to bottom did not re-pin Creation Mode chat TrackScroll")
	}
}

func TestCreationRenderArtifacts(t *testing.T) {
	dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR"))
	if dir == "" {
		t.Skip("KONG_RENDER_DIR not set")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	save := func(tt *testpreview.Tester, name string) {
		t.Helper()
		tt.Frame()
		f, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}

	a, svc, _, _, _, sysSess := seedCreationIsolationFixtures(t)
	a.chatCtrl().ApplyAgentIndex(svc.Index())
	appendTestCreationTurn(
		a,
		sysSess.ID,
		"se-render-1",
		"Add an active slot badge in the sidebar footer",
		"Updated `codex_ui.go` and regenerated locales. Verification Gates 0–2 passed cleanly into `builds/pending/`.",
	)

	a.creation.Status = kongproto.StatusSnapshot{
		ActiveSlot:           kongproto.SlotFactory,
		CoreBuildID:          "factory",
		BundleVersion:        "0.1.0",
		RepoReady:            true,
		ToolchainReady:       true,
		PendingReady:         true,
		PendingServerChanged: false,
		LastReceipt:          &kongproto.GateReceipt{BuildID: "b-8f2a10"},
		BuildLog:             "gate0: policy passed\ngate1: go test ./...\ngate2: libKongCore.dylib built",
		Features: []kongproto.FeaturePatch{
			{
				ID:            "fp-pill",
				Title:         "Sidebar Footer Slot Badge",
				PromptSummary: "Shows active slot in sidebar",
				BaseVersion:   "0.1.0",
				Enabled:       true,
				Status:        kongproto.FeatureStatusActive,
				Files: []kongproto.FileDelta{{
					Path: "codex_ui.go",
					Diff: "--- a/codex_ui.go\n+++ b/codex_ui.go\n@@ -680,3 +680,4 @@\n+// creation pill\n",
				}},
			},
			{
				ID:                  "fp-up",
				Title:               "Compact Search Hint",
				BaseVersion:         "0.0.9",
				Enabled:             false,
				Status:              kongproto.FeatureStatusUpstreamed,
				UpstreamedInVersion: "0.1.0",
			},
		},
	}
	a.creation.Loaded = true

	// 1. Main Creation Mode header controls EN Light (popover closed, clean active chat canvas).
	ttMain := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(sysSess.ID)
	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	ttMain.Frame()
	save(ttMain, "creation-01-banner-en-light")

	// 2. Main Creation Mode open header popover ZH Dark with upgrade migration banner + logs expanded.
	a.setLanguage("zh-Hans")
	a.prefs.Interface.Scheme = 2
	ttMain.SetDark(true)
	a.creation.Status.ActiveSlot = kongproto.SlotA
	a.creation.Status.CoreBuildID = "b-8f2a10"
	a.creation.Status.UpgradedFromSlot = kongproto.SlotA
	a.creation.Status.NeedsAdaptationCount = 1
	a.creation.Status.Features[0].Status = kongproto.FeatureStatusNeedsAdaptation
	a.creation.BannerLogExpanded = true
	a.chatCtrl().State.EnsurePaneView(blkID).ReqDeck.CreationPopoverOpen = true
	ttMain.Frame()
	save(ttMain, "creation-02-banner-zh-dark")
	a.chatCtrl().State.EnsurePaneView(blkID).ReqDeck.CreationPopoverOpen = false

	// 3. Settings -> Evolution Timeline EN Light with expanded diff.
	a.setLanguage("en")
	a.prefs.Interface.Scheme = 1
	a.settings.Navigate(settingsui.CategoryIndex("advanced"))
	a.settings.NavigateSubpage("creative_workshop")
	a.creation.ExpandedDiffs["fp-pill"] = true
	ttSettings := testpreview.NewTester(t, a.settingsView, 893, 572)
	ttSettings.SetDark(false)
	save(ttSettings, "creation-03-timeline-en-light")

	// 4. Settings -> Evolution Timeline ZH Dark Narrow + ReduceMotion.
	a.setLanguage("zh-Hans")
	a.prefs.Interface.Scheme = 2
	ttSettings.SetDark(true)
	ttSettings.SetSize(760, 520)
	ttSettings.SetPreferences(ui.Preferences{ReduceMotion: true})
	// Check localized empty string accessor didn't get accidentally omitted.
	_ = locales.In("zh-Hans").CreationSubpageWorkshop()
	save(ttSettings, "creation-04-timeline-zh-dark-narrow")

	// Serialize sanity check on StatusSnapshot.
	if b, err := json.Marshal(a.creation.Status); err != nil || len(b) == 0 {
		t.Fatalf("failed status marshal: %v", err)
	}
}

func TestCreationSidebarButtonErrorFeedbackAndOpenSession(t *testing.T) {
	triggerCreationFromPalette := func(t *testing.T, tt *testpreview.Tester) {
		t.Helper()
		tt.Frame()
		tt.Key(ui.Super, ui.KeyK)
		tt.Frame()
		tt.Type("Enter Creation Mode")
		tt.Frame()
		click(t, tt, "Enter Creation Mode")
	}

	// Case A: Disconnected server (client == nil) surfaces toast + opens Settings -> Developer.
	t.Run("disconnected_surfaces_error", func(t *testing.T) {
		t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "Kong", "preferences.json"))
		svc, err := agentsvc.New(agentsvc.Options{StateDir: filepath.Join(t.TempDir(), "state")})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = svc.Close() })

		proj, _, err := svc.AddProject("RegularProj", t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		sess, idx, err := svc.CreateSession(proj.ID, "Regular Chat", "", "")
		if err != nil {
			t.Fatal(err)
		}

		a := newApp()
		a.prefs.Interface.Language = "en"
		a.motion = int(kit.MotionOff)
		a.setTestAgentService(svc)
		a.chatCtrl().ApplyAgentIndex(idx)

		tt := newTester(t, a)
		a.chatCtrl().BindActivePaneToSession(sess.ID)
		tt.Frame()

		triggerCreationFromPalette(t, tt)
		tt.Frame()

		if a.creation.LastErr == "" {
			t.Fatal("expected lastErr when clicking Enter Creation Mode while disconnected")
		}
		if a.shell().Notices.Toast == nil || a.shell().Notices.Toast.ID != "creation-open-error" || a.shell().Notices.Toast.Body != a.creation.LastErr {
			t.Fatalf("expected creation-open-error toast, got %+v", a.shell().Notices.Toast)
		}
		if a.settings.Nav.Selected != settingsui.CategoryIndex("advanced") {
			t.Fatalf("expected navigation to Developer settings (%d), got %d", settingsui.CategoryIndex("advanced"), a.settings.Nav.Selected)
		}
		ttSettings := testpreview.NewTester(t, a.settingsView, 893, 572)
		ttSettings.Frame()
		if !ttSettings.HasText(a.creation.LastErr) {
			t.Fatalf("expected error notice %q inside Developer settings", a.creation.LastErr)
		}
	})

	// Case B: Connected daemon with missing src.tar.zst surfaces 409 error notice & opens Developer settings.
	t.Run("missing_archive_surfaces_error", func(t *testing.T) {
		stateDir := filepath.Join(t.TempDir(), "state")
		cfg, client, _ := startCreationTestDaemon(t, stateDir)
		missingArc := filepath.Join(t.TempDir(), "missing-src.tar.zst")
		t.Setenv("KONG_CREATION_ARCHIVE_PATH", missingArc)

		a := newApp()
		a.prefs.Interface.Language = "en"
		a.motion = int(kit.MotionOff)
		a.server.Cfg = cfg
		a.server.Client = client
		a.server.Connected = true

		tt := newTester(t, a)
		triggerCreationFromPalette(t, tt)

		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			tt.Frame()
			if !a.creation.Opening && a.creation.LastErr != "" {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		if a.creation.Opening || a.creation.LastErr == "" {
			t.Fatalf("expected visible error after clicking Enter Creation Mode with missing archive; opening=%v err=%q", a.creation.Opening, a.creation.LastErr)
		}
		if a.shell().Notices.Toast == nil || a.shell().Notices.Toast.ID != "creation-open-error" {
			t.Fatalf("expected in-app error toast, got %+v", a.shell().Notices.Toast)
		}
		if a.settings.Nav.Selected != settingsui.CategoryIndex("advanced") {
			t.Fatalf("expected Developer settings selected (%d), got %d", settingsui.CategoryIndex("advanced"), a.settings.Nav.Selected)
		}
		ttSettings := testpreview.NewTester(t, a.settingsView, 893, 572)
		ttSettings.Frame()
		if !ttSettings.HasText(pathfmt.ShortenHomeInText(a.creation.LastErr)) {
			t.Fatalf("expected Developer settings banner for %q", pathfmt.ShortenHomeInText(a.creation.LastErr))
		}
	})

	// Case C: Connected daemon with valid src.tar.zst and NO prior creation.status opens Creation Mode session on first click.
	t.Run("valid_archive_opens_directly_without_prior_status", func(t *testing.T) {
		srcDir := filepath.Join(t.TempDir(), "src")
		if err := os.MkdirAll(srcDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(srcDir, "go.mod"), []byte("module kong\n\ngo 1.27\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(srcDir, "main.go"), []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		arcPath := filepath.Join(t.TempDir(), "src.tar.zst")
		sha, err := creation.PackSourceTarZst(srcDir, arcPath)
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv("KONG_CREATION_ARCHIVE_PATH", arcPath)
		t.Setenv("KONG_CREATION_BUNDLE_SRC_SHA", sha)

		stateDir := filepath.Join(t.TempDir(), "state")
		cfg, client, _ := startCreationTestDaemon(t, stateDir)

		a := newApp()
		a.prefs.Interface.Language = "en"
		a.motion = int(kit.MotionOff)
		a.server.Cfg = cfg
		a.server.Client = client
		a.server.Connected = true

		tt := newTester(t, a)
		triggerCreationFromPalette(t, tt)

		deadline := time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			tt.Frame()
			if a.creation.Loaded && !a.creation.Opening && tt.HasText("Vanilla") && tt.HasText("Prepare Creation Tools") {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		if a.creation.LastErr != "" {
			t.Fatalf("unexpected error opening creation session: %q", a.creation.LastErr)
		}
		if !a.creation.Status.RepoReady || !tt.HasText("Vanilla") || !tt.HasText("Prepare Creation Tools") {
			t.Fatalf("expected RepoReady=true and Kong header controls; status=%+v texts=%v", a.creation.Status, tt.Texts())
		}
	})

	// Case D: Slim bundle with NO embedded src.tar.zst still opens [KO] Kong immediately and shows on-demand CTA.
	t.Run("slim_bundle_opens_immediately_without_src_archive", func(t *testing.T) {
		stateDir := filepath.Join(t.TempDir(), "state")
		cfg, client, _ := startCreationTestDaemon(t, stateDir)
		t.Setenv("KONG_CREATION_ARCHIVE_PATH", "")
		t.Setenv("KONG_CREATION_SOURCE_URL", "https://example.invalid/kong-0.2.2-src.tar.zst")

		a := newApp()
		a.prefs.Interface.Language = "en"
		a.motion = int(kit.MotionOff)
		a.server.Cfg = cfg
		a.server.Client = client
		a.server.Connected = true

		tt := newTester(t, a)
		triggerCreationFromPalette(t, tt)

		deadline := time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			tt.Frame()
			if a.creation.Loaded && !a.creation.Opening && tt.HasText("Prepare Source & Toolchain") {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		if a.creation.LastErr != "" {
			t.Fatalf("slim bundle open unexpectedly errored: %q", a.creation.LastErr)
		}
		if a.creation.Status.RepoReady {
			t.Fatalf("expected RepoReady=false before on-demand source download, got %+v", a.creation.Status)
		}
		if !tt.HasText("Prepare Source & Toolchain") || !tt.HasText("Vanilla") {
			t.Fatalf("expected unified on-demand CTA in opened slim session header; texts=%v", tt.Texts())
		}
		click(t, tt, "Vanilla")
		tt.Frame()
		if !tt.HasText("Creation Mode") {
			t.Fatalf("expected Creation Mode popover on Vanilla pill click; texts=%v", tt.Texts())
		}
	})
}

func TestCreationOnDemandSourceStatesAndSnapshots(t *testing.T) {
	a, _, _, _, _, sysSess := seedCreationIsolationFixtures(t)
	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(sysSess.ID)
	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	a.creation.Loaded = true

	// 1. Neither source nor toolchain installed -> unified on-demand CTA in header + detail in popover.
	a.creation.Status = kongproto.StatusSnapshot{
		ActiveSlot:     kongproto.SlotFactory,
		CoreBuildID:    "factory",
		BundleVersion:  "0.2.2",
		RepoReady:      false,
		ToolchainReady: false,
	}
	tt.Frame()
	if !tt.HasText("Prepare Source & Toolchain") || !tt.HasText("Vanilla") {
		t.Fatalf("expected unified Prepare Source & Toolchain button in header, got %v", tt.Texts())
	}
	click(t, tt, "Vanilla")
	tt.Frame()
	if !tt.HasText("The first creation needs the release source archive and local Go + Zig toolchain on demand (~158 MB)") {
		t.Fatalf("expected unified setup prompt inside open popover, got %v", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	// 2. Toolchain ready, source not yet downloaded -> source-only CTA (and Inspect & Build stays hidden).
	a.creation.Status.ToolchainReady = true
	tt.Frame()
	if !tt.HasText("Download Source") || tt.HasText("Inspect & Build") {
		t.Fatalf("expected Download Source CTA without Inspect & Build, got %v", tt.Texts())
	}

	// 3. Upgrade source needed while ToolchainReady -> Download Source in header + upgrade prompt in popover.
	a.creation.Status.RepoReady = true
	a.creation.Status.SourceUpdateNeeded = true
	tt.Frame()
	if !tt.HasText("Download Source") {
		t.Fatalf("expected Download Source CTA in header, got %v", tt.Texts())
	}
	click(t, tt, "Vanilla")
	tt.Frame()
	if !tt.HasText("Newer release detected; download matching source archive and migrate your items (~14 MB)") {
		t.Fatalf("expected source upgrade prompt inside popover, got %v", tt.Texts())
	}

	// 4. Downloading source progress in zh-Hans with Reduced Motion off/on.
	a.setLanguage("zh-Hans")
	a.creation.Status.RepoReady = false
	a.creation.Status.SourceUpdateNeeded = false
	a.creation.Status.SourceInstalling = true
	a.creation.Status.SourceStage = "downloading_source"
	a.creation.Status.SourceProgress = 0.64
	tt.Frame()
	if !tt.HasText("源码 64%") || !tt.HasText("正在准备创造环境 (downloading_source) · 64%") {
		t.Fatalf("expected zh-Hans source download progress pill and popover text, got %v", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	if dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR")); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		writePNG := func(name string) {
			t.Helper()
			tt.Frame()
			f, err := os.Create(filepath.Join(dir, name+".png"))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if err := png.Encode(f, tt.Image()); err != nil {
				t.Fatal(err)
			}
		}
		a.setLanguage("en")
		a.chatCtrl().State.EnsurePaneView(blkID).ReqDeck.CreationPopoverOpen = false
		a.creation.Status = kongproto.StatusSnapshot{
			ActiveSlot:     kongproto.SlotFactory,
			CoreBuildID:    "factory",
			BundleVersion:  "0.2.2",
			RepoReady:      false,
			ToolchainReady: false,
		}
		writePNG("creation-05-ondemand-all-en-light")

		a.setLanguage("zh-Hans")
		a.creation.Status = kongproto.StatusSnapshot{
			ActiveSlot:       kongproto.SlotFactory,
			CoreBuildID:      "factory",
			BundleVersion:    "0.2.2",
			RepoReady:        false,
			ToolchainReady:   true,
			SourceInstalling: true,
			SourceStage:      "downloading_source",
			SourceProgress:   0.64,
		}
		a.motion = int(kit.MotionOff)
		tt.SetPreferences(ui.Preferences{ReduceMotion: true})
		a.chatCtrl().State.EnsurePaneView(blkID).ReqDeck.CreationPopoverOpen = true
		writePNG("creation-06-ondemand-downloading-zh-reduced")
	}
}

func TestCreationBuildProgressAndCopyLogsUI(t *testing.T) {
	a, _, _, _, _, sysSess := seedCreationIsolationFixtures(t)
	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(sysSess.ID)
	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	a.creation.Loaded = true
	a.creation.Status = kongproto.StatusSnapshot{
		ActiveSlot:     kongproto.SlotFactory,
		CoreBuildID:    "factory",
		BundleVersion:  "0.2.2",
		RepoReady:      true,
		ToolchainReady: true,
		BuildRunning:   true,
		BuildStage:     "gate2_build",
		BuildProgress:  0.64,
		BuildDetail:    "kong/internal/creation",
		BuildLog:       "== Gate 0: Boundary check ==\nRunning targeted root tests...\n--- PASS: TestCreationBuildProgressAndCopyLogsUI (0.12s)\n",
	}

	// 1. Top header capsule shows Creating 64% in EN.
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	tt.Frame()
	if !tt.HasText("Creating 64%") {
		t.Fatalf("expected header capsule Creating 64%%, got %v", tt.Texts())
	}

	// 2. Open header popover -> localized stage + 64% + mono sub-detail + Copy Logs; no raw stage IDs.
	click(t, tt, "Creating 64%")
	tt.Frame()
	if !tt.HasText("Creating · Compiling core library") ||
		!tt.HasText("64%") ||
		!tt.HasText("kong/internal/creation") ||
		!tt.HasText("Copy Logs") {
		t.Fatalf("expected localized build progress inside popover, got %v", tt.Texts())
	}
	if tt.HasText("gate2_build") || tt.HasText("gate1_tests") {
		t.Fatalf("raw stage identifier must not appear in UI, got %v", tt.Texts())
	}

	// 3. Verify Animation Style Natural vs ReduceMotion renders cleanly without leftover timers when finished.
	a.motion = int(kit.MotionNatural)
	tt.SetPreferences(ui.Preferences{ReduceMotion: false})
	a.creation.Status.BuildProgress = 0.86
	tt.Frame()
	tt.Advance(250 * time.Millisecond)
	tt.Frame()
	if !tt.HasText("Creating 86%") || !tt.HasText("86%") {
		t.Fatalf("expected animated progress update to 86%%, got %v", tt.Texts())
	}

	// 4. Switch to zh-Hans and test Copy Logs + timer reset.
	a.setLanguage("zh-Hans")
	tt.Frame()
	if !tt.HasText("生成中 86%") ||
		!tt.HasText("正在生成 · 编译核心动态库") ||
		!tt.HasText("复制日志") {
		t.Fatalf("expected zh-Hans build progress and Copy Logs, got %v", tt.Texts())
	}

	if dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR")); dir != "" {
		_ = os.MkdirAll(dir, 0o755)
		tt.Frame()
		if f, err := os.Create(filepath.Join(dir, "creation-07-build-progress-zh-light.png")); err == nil {
			_ = png.Encode(f, tt.Image())
			_ = f.Close()
		}
	}

	click(t, tt, "复制日志")
	tt.Frame()
	if !tt.HasText("已复制") {
		t.Fatalf("expected 已复制 confirmation label after clicking Copy Logs, got %v", tt.Texts())
	}
	if clip := tt.Clipboard(); !strings.Contains(clip, "TestCreationBuildProgressAndCopyLogsUI") {
		t.Fatalf("expected build log in clipboard, got %q", clip)
	}
	tt.Advance(2 * time.Second)
	tt.Frame()
	if !tt.HasText("复制日志") || tt.HasText("已复制") {
		t.Fatalf("expected Copy Logs button to reset after 2s, got %v", tt.Texts())
	}

	// 5. Failure state copies error + log together even with Motion Off, and renders log viewer.
	a.motion = int(kit.MotionOff)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	a.creation.Status.BuildRunning = false
	a.creation.Status.BuildProgress = 0.52
	a.creation.Status.BuildDetail = ""
	a.creation.Status.BuildError = "gate 1 tests failed: exit status 1"
	a.creation.Status.BuildLog = "FAIL\tkong/internal/termsvc\t5.416s"
	a.creation.BannerLogExpanded = true
	a.chatCtrl().State.EnsurePaneView(blkID).ReqDeck.CreationPopoverOpen = true
	tt.SetDark(true)
	tt.Frame()
	if !tt.HasText("生成失败") || !tt.HasText("gate 1 tests failed: exit status 1") || !tt.HasText("复制日志") {
		t.Fatalf("expected failure banner + copy button in dark mode, got %v", tt.Texts())
	}
	if dir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR")); dir != "" {
		if f, err := os.Create(filepath.Join(dir, "creation-08-build-failed-copy-zh-dark.png")); err == nil {
			_ = png.Encode(f, tt.Image())
			_ = f.Close()
		}
	}
	click(t, tt, "复制日志")
	tt.Frame()
	clip := tt.Clipboard()
	if !strings.Contains(clip, "gate 1 tests failed: exit status 1") || !strings.Contains(clip, "kong/internal/termsvc") {
		t.Fatalf("expected combined error + build log in clipboard, got %q", clip)
	}
}

func TestCreationApplyFailedPillShortIDAndHostSlotResolution(t *testing.T) {
	t.Setenv("KONG_ACTIVE_SLOT", "factory")
	t.Setenv("KONG_BOOT_FALLBACK_REASON", "verify_failed_host_key")
	opts := parseLaunchOptions(
		[]string{"Kong", "--slot=pending", "--canary"},
		LaunchOptions{Slot: "factory", BootFallbackReason: "verify_failed_host_key", HostResolvedSlot: true},
	)
	if opts.Slot != "factory" || opts.BootFallbackReason != "verify_failed_host_key" || !opts.Canary {
		t.Fatalf("expected authoritative kong-host factory fallback to override --slot=pending, got %+v", opts)
	}

	a, _, _, _, _, sysSess := seedCreationIsolationFixtures(t)
	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(sysSess.ID)
	a.creation.Loaded = true
	a.creation.ApplyErr = `canary fell back to "factory" (reason: verify_failed_host_key)`
	a.creation.Status = kongproto.StatusSnapshot{
		ActiveSlot:     kongproto.SlotFactory,
		RepoReady:      true,
		ToolchainReady: true,
		PendingReady:   true,
		LastReceipt:    &kongproto.GateReceipt{BuildID: "sd-20261116-061415-146f5f30"},
	}

	tt.Frame()
	if !tt.HasText("Load Failed") {
		t.Fatalf("expected header pill Load Failed in EN when applyErr is set, got %v", tt.Texts())
	}

	a.setLanguage("zh-Hans")
	tt.Frame()
	if !tt.HasText("载入失败") {
		t.Fatalf("expected header pill 载入失败 in zh-Hans when applyErr is set, got %v", tt.Texts())
	}

	click(t, tt, "载入失败")
	tt.Frame()
	if !tt.HasText("版本 sd-146f5f30 已通过检查，可载入") {
		t.Fatalf("expected compact sd-146f5f30 build ID inside popover, got %v", tt.Texts())
	}
}

func TestCreationNamedVersionsHeaderPopoverAndTimelineUI(t *testing.T) {
	a, _, _, _, _, sysSess := seedCreationIsolationFixtures(t)
	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(sysSess.ID)
	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	a.creation.Loaded = true
	a.creation.Status = kongproto.StatusSnapshot{
		ActiveSlot:         kongproto.SlotA,
		CoreBuildID:        "sd-20261116-150400-a1b2c3d4",
		ActiveVersionID:    "ver-1",
		ActiveVersionName:  "极简侧边栏",
		WorkingVersionID:   "ver-1",
		WorkingVersionName: "极简侧边栏",
		WorktreeDirty:      true,
		BundleVersion:      "0.2.2",
		RepoReady:          true,
		ToolchainReady:     true,
		PendingReady:       true,
		LastReceipt:        &kongproto.GateReceipt{BuildID: "sd-20261116-152200-deadbeef"},
		Versions: []kongproto.SavedVersion{
			{
				ID:             "ver-1",
				Name:           "极简侧边栏",
				BuildID:        "sd-20261116-150400-a1b2c3d4",
				BaseVersion:    "0.2.2",
				ArtifactCached: true,
				Items:          []kongproto.CollectionItem{{ID: "fp-compact", Title: "极简侧边栏条目"}},
				Files: []kongproto.FileDelta{
					{
						Path: "codex_ui.go",
						Diff: "--- a/codex_ui.go\n+++ b/codex_ui.go\n@@ -10,2 +10,3 @@\n+const sidebarCompact = true\n",
					},
				},
			},
			{
				ID:             "ver-2",
				Name:           "暖色护眼版",
				BuildID:        "sd-20261116-143000-cafe1234",
				BaseVersion:    "0.2.2",
				ArtifactCached: true,
				Files: []kongproto.FileDelta{
					{
						Path: "themes.go",
						Diff: "--- a/themes.go\n+++ b/themes.go\n@@ -4,1 +4,2 @@\n+const warmTint = true\n",
					},
				},
			},
		},
	}

	// 1. Header capsule displays active Collection name in EN and zh-Hans.
	a.setLanguage("zh-Hans")
	tt.SetDark(true)
	tt.SetPreferences(ui.Preferences{ReduceMotion: false})
	tt.Frame()
	if !tt.HasText("极简侧边栏") {
		t.Fatalf("expected active version name in top header pill, got %v", tt.Texts())
	}

	// 2. Open header popover -> shows current collection base, Start Creating From Vanilla, pending name input, and Collections.
	click(t, tt, "极简侧边栏")
	tt.Frame()
	if !tt.HasText("当前合集基于：极简侧边栏（有未保存改动）") ||
		!tt.HasText("从官方原版开始创作") ||
		!tt.HasText("仅保存") ||
		!tt.HasText("合集") ||
		!tt.HasText("暖色护眼版") ||
		!tt.HasText("载入") {
		t.Fatalf("expected collections popover controls in zh-Hans, got %v", tt.Texts())
	}

	// Capture screenshot 09 (popover dark zh-Hans) if KONG_RENDER_DIR is set.
	renderDir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR"))
	savePNG := func(tester *testpreview.Tester, name string) {
		if renderDir == "" {
			return
		}
		_ = os.MkdirAll(renderDir, 0o755)
		tester.Frame()
		if f, err := os.Create(filepath.Join(renderDir, name+".png")); err == nil {
			_ = png.Encode(f, tester.Image())
			_ = f.Close()
		}
	}
	savePNG(tt, "creation-09-named-versions-popover-zh-dark")

	// 3. Test 2-step delete confirmation & inline rename input inside popover.
	click(t, tt, "删除")
	tt.Frame()
	if !tt.HasText("确认删除") {
		t.Fatalf("expected inline delete confirmation inside popover, got %v", tt.Texts())
	}
	click(t, tt, "取消")
	tt.Frame()

	click(t, tt, "重命名")
	tt.Frame()
	if a.creation.Modals.RenamingVersionID != "ver-1" || !tt.HasText("保存") {
		t.Fatalf("expected inline rename bar opened for active version, got renaming=%q texts=%v", a.creation.Modals.RenamingVersionID, tt.Texts())
	}
	click(t, tt, "取消")
	tt.Frame()

	// 4. Open Creative Workshop subpage ("创意工坊") and inspect Overview -> Workshop Items -> Collections + Vanilla card + items + diff + ReduceMotion.
	a.chatCtrl().State.EnsurePaneView(blkID).ReqDeck.CreationPopoverOpen = false
	a.settings.Navigate(settingsui.CategoryIndex("advanced"))
	a.settings.NavigateSubpage("creative_workshop")
	a.creation.ExpandedVersionIDs["ver-1"] = true
	a.creation.ExpandedCollectionItems["ver-1"] = true

	ttSettings := testpreview.NewTester(t, a.settingsView, 893, 572)
	ttSettings.SetDark(false)
	ttSettings.Frame()
	if !ttSettings.HasText("概览") ||
		!ttSettings.HasText("工坊物品") ||
		!ttSettings.HasText("合集") ||
		!ttSettings.HasText("官方原版 · 0 件物品") ||
		!ttSettings.HasText("极简侧边栏") ||
		!ttSettings.HasText("极简侧边栏条目") ||
		!ttSettings.HasText("暖色护眼版") ||
		!ttSettings.HasText("基于此合集继续创作") ||
		!ttSettings.HasText("codex_ui.go") ||
		!ttSettings.HasText("当前启用") {
		t.Fatalf("expected full Creative Workshop sections & collection cards in zh-Hans subpage, got %v", ttSettings.Texts())
	}
	savePNG(ttSettings, "creation-10-saved-versions-subpage-zh-light")

	// Switch live to English + Animation Style Off / ReduceMotion.
	a.setLanguage("en")
	a.motion = int(kit.MotionOff)
	ttSettings.SetPreferences(ui.Preferences{ReduceMotion: true})
	ttSettings.Frame()
	if !ttSettings.HasText("Overview") ||
		!ttSettings.HasText("Workshop Items") ||
		!ttSettings.HasText("Collections") ||
		!ttSettings.HasText("Vanilla · 0 items") ||
		!ttSettings.HasText("Continue From This Collection") ||
		!ttSettings.HasText("Start Creating From Vanilla") ||
		!ttSettings.HasText("Load") {
		t.Fatalf("expected live EN translation in Creative Workshop subpage, got %v", ttSettings.Texts())
	}
	savePNG(ttSettings, "creation-11-saved-versions-en-reduced")
}
