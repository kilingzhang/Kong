package main

import (
	chat "kong/internal/ui/chat"
	"context"
	"image/png"
	"kong/internal/client/prefs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/testpreview"

	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
)

type sandboxIntegrationHarness struct {
	t      *testing.T
	app    *app
	svc    *agentsvc.Service
	wsDir  string
	projID string
	uiCh   chan func()
}

func newSandboxIntegrationHarness(t *testing.T, lang string) *sandboxIntegrationHarness {
	t.Helper()
	stateDir := t.TempDir()
	wsDir := t.TempDir()
	uiCh := make(chan func(), 1024)
	post := func(fn func()) {
		select {
		case uiCh <- fn:
		default:
			t.Errorf("sandbox test event queue overflow")
		}
	}

	var a *app
	svc, err := agentsvc.New(agentsvc.Options{
		StateDir: stateDir,
		OnIndexChanged: func(snap agentproto.IndexSnapshot) {
			post(func() {
				if a != nil {
					a.gwMgr().RecordLocalAgentIndex(snap)
					a.gwMgr().SyncLocalServerActiveTurnsFromIndex()
					a.chatCtrl().PruneStaleBlockSessions()
					a.chatCtrl().SyncAgentAttachments()
					a.invalidateAllWindows()
				}
			})
		},
		OnSessionEvent: func(ev agentproto.SessionEvent) {
			post(func() {
				if a != nil {
					a.chatCtrl().ApplyAgentSessionEvent(ev)
					if a.chatCtrl().AgentSessionEventRequiresRedraw(ev) {
						a.invalidateAllWindows()
					}
				}
			})
		},
		OnTitleEvent: func(tev agentproto.TitleEvent) {
			post(func() {
				if a != nil {
					a.chatCtrl().HandleAgentTitleEvent(tev)
					a.invalidateAllWindows()
				}
			})
		},
		OnProviderStatusChanged: func(snap agentproto.ProviderStatusSnapshot) {
			post(func() {
				if a != nil && a.chatCtrl().ApplyProviderStatusSnapshot(localServerID, snap) {
					a.invalidateAllWindows()
				}
			})
		},
		OnRateLimitsUpdated: func(acct kongproto.ProviderAccountLimits) {
			post(func() {
				if a != nil {
					a.usage.ApplyRateLimitsEvent(localServerID, acct)
					a.invalidateAllWindows()
				}
			})
		},
	})
	if err != nil {
		t.Fatalf("agentsvc.New: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	proj, _, err := svc.AddProject("Sandbox Project", wsDir)
	if err != nil {
		t.Fatalf("svc.AddProject: %v", err)
	}

	a = newApp()
	a.prefs.Interface.Language = lang
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(svc)
	for _, lim := range svc.CachedDriverUsageLimits() {
		a.usage.ApplyRateLimitsEvent(localServerID, lim)
	}

	return &sandboxIntegrationHarness{
		t:      t,
		app:    a,
		svc:    svc,
		wsDir:  wsDir,
		projID: proj.ID,
		uiCh:   uiCh,
	}
}

func (h *sandboxIntegrationHarness) drainEvents() bool {
	drained := false
	for {
		select {
		case fn := <-h.uiCh:
			fn()
			drained = true
		default:
			return drained
		}
	}
}

func (h *sandboxIntegrationHarness) pumpUntil(tt *testpreview.Tester, desc string, cond func() bool) {
	h.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		h.drainEvents()
		tt.Frame()
		if cond() {
			return
		}
		timer := time.NewTimer(10 * time.Millisecond)
		select {
		case fn := <-h.uiCh:
			timer.Stop()
			fn()
		case <-timer.C:
			tt.Advance(20 * time.Millisecond)
		}
	}
	h.t.Fatalf("timed out waiting for %s, texts=%v", desc, tt.Texts())
}

func (h *sandboxIntegrationHarness) pumpUntilIdle(tt *testpreview.Tester, sessID string) {
	h.t.Helper()
	sawActive := false
	h.pumpUntil(tt, "idle turn completion", func() bool {
		sv := h.app.chatCtrl().State.Sessions[sessID]
		if sv != nil && (sv.Status == "running" || sv.ActiveTurnID != "") {
			sawActive = true
		}
		return sv != nil && sv.Status != "running" && sv.ActiveTurnID == "" && (sawActive || len(sv.Items) > 1)
	})
}

func (h *sandboxIntegrationHarness) createFakeSession(title string) string {
	h.t.Helper()
	sess, snap, err := h.svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:   h.projID,
		Title:       title,
		Engine:      agentproto.EngineFake,
		RuntimeMode: agentproto.RuntimeModeFullAccess,
	})
	if err != nil {
		h.t.Fatalf("CreateSessionWithOptions: %v", err)
	}
	h.app.chatCtrl().ApplyAgentIndex(snap)
	return sess.ID
}

func (h *sandboxIntegrationHarness) enableSandboxAndRefresh(tt *testpreview.Tester) {
	h.t.Helper()
	h.app.prefs.Developer.FakeAgentSandbox = true
	h.app.chatCtrl().RefreshFakeProviderStatusForServerAsync(localServerID)
	h.pumpUntil(tt, "Fake provider catalog populated", func() bool {
		return len(h.app.settingsCtrl().ModelsForEngine(localServerID, agentproto.EngineFake)) >= 2
	})
}

func saveSandboxSnapshot(t *testing.T, tt *testpreview.Tester, filename string) {
	t.Helper()
	dir := os.Getenv("KONG_RENDER_DIR")
	if strings.TrimSpace(dir) == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir KONG_RENDER_DIR: %v", err)
	}
	f, err := os.Create(filepath.Join(dir, filename))
	if err != nil {
		t.Fatalf("create snapshot %s: %v", filename, err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatalf("encode snapshot %s: %v", filename, err)
	}
}

func sendSandboxPrompt(t *testing.T, wsTester *testpreview.Tester, placeholder, prompt string) {
	t.Helper()
	rIn, ok := wsTester.Find(placeholder)
	if !ok {
		t.Fatalf("missing composer input before sending %q, texts=%v", prompt, wsTester.Texts())
	}
	wsTester.ClickAt(rIn.X+20, rIn.Y+rIn.H/2)
	wsTester.Type(prompt)
	wsTester.Frame()
	wsTester.Key(0, ui.KeyEnter)
	if strings.HasPrefix(strings.TrimSpace(prompt), "/") && !strings.HasSuffix(prompt, " ") {
		wsTester.Frame()
		wsTester.Key(0, ui.KeyEnter)
	}
}

func hasComposerAgent(agents []chat.ComposerAgentSpec, id string) bool {
	for _, ag := range agents {
		if ag.ID == id {
			return true
		}
	}
	return false
}

func toggleSandboxSwitchInSettings(t *testing.T, h *sandboxIntegrationHarness, stTester *testpreview.Tester, want bool) {
	t.Helper()
	sw, ok := stTester.AccessByRole(ui.RoleSwitch, h.app.msg().DevSandboxTitle())
	if !ok {
		t.Fatalf("missing %q switch in Developer Tools, access=%v", h.app.msg().DevSandboxTitle(), stTester.AccessAll())
	}
	stTester.ClickAt(sw.Bounds.X+sw.Bounds.W/2, sw.Bounds.Y+sw.Bounds.H/2)
	h.pumpUntil(stTester, "FakeAgentSandbox switch state", func() bool {
		return h.app.prefs.Developer.FakeAgentSandbox == want
	})
}

func selectFakeAgentInComposer(t *testing.T, a *app, wsTester *testpreview.Tester) {
	t.Helper()
	var pillBtn ui.AccessInfo
	foundPill := false
	for _, info := range wsTester.AccessAll() {
		if info.Role == ui.RoleButton && strings.HasPrefix(info.Name, a.msg().AgentModelDefault()) {
			pillBtn = info
			foundPill = true
			break
		}
	}
	if !foundPill {
		t.Fatalf("missing %q composer model button, access=%v", a.msg().AgentModelDefault(), wsTester.AccessAll())
	}
	wsTester.ClickAt(pillBtn.Bounds.X+pillBtn.Bounds.W/2, pillBtn.Bounds.Y+pillBtn.Bounds.H/2)
	wsTester.Frame()
	drill, ok := wsTester.AccessByRole(ui.RoleButton, a.msg().AgentModelDefault())
	if !ok {
		t.Fatalf("missing model drill-down button, access=%v", wsTester.AccessAll())
	}
	wsTester.ClickAt(drill.Bounds.X+drill.Bounds.W/2, drill.Bounds.Y+drill.Bounds.H/2)
	wsTester.Frame()
	click(t, wsTester, a.msg().ComposerEngineFake())
	wsTester.Frame()
	click(t, wsTester, "Fake Pro")
	wsTester.Frame()
}

func assertSandboxSettingsEntry(t *testing.T, h *sandboxIntegrationHarness, stTester, wsTester *testpreview.Tester) {
	t.Helper()
	a := h.app
	if hasComposerAgent(a.chatCtrl().AvailableComposerAgents(a.msg(), localServerID), agentproto.EngineFake) {
		t.Fatal("expected EngineFake hidden from composer agents when FakeAgentSandbox is false")
	}

	click(t, stTester, a.msg().CatAdvanced())
	if !strings.Contains(strings.ToLower(a.msg().SystemDebugRowHint()), "sandbox") {
		t.Fatalf("expected Developer row hint to mention sandbox mode, got %q", a.msg().SystemDebugRowHint())
	}
	click(t, stTester, a.msg().SystemDebugRowTitle())
	if !stTester.HasText(a.msg().DevSandboxHeading()) || !stTester.HasText(a.msg().DevSandboxTitle()) {
		t.Fatalf("expected Sandbox mode switch row in Developer Tools, texts=%v", stTester.Texts())
	}
	stTester.SetDark(true)
	stTester.Frame()
	saveSandboxSnapshot(t, stTester, "dev-tools-sandbox-en-dark.png")

	a.setLanguage("zh-Hans")
	stTester.SetDark(false)
	stTester.Frame()
	if !stTester.HasText("沙盒模式") || !stTester.HasText("在输入框中启用 Fake Agent") {
		t.Fatalf("expected localized Chinese Developer Tools sandbox toggle, texts=%v", stTester.Texts())
	}
	saveSandboxSnapshot(t, stTester, "dev-tools-sandbox-zh-light.png")

	a.setLanguage("en")
	stTester.Frame()
	toggleSandboxSwitchInSettings(t, h, stTester, true)
	h.pumpUntil(stTester, "Fake Agent catalog ready", func() bool {
		return hasComposerAgent(a.chatCtrl().AvailableComposerAgents(a.msg(), localServerID), agentproto.EngineFake) &&
			len(a.settingsCtrl().ModelsForEngine(localServerID, agentproto.EngineFake)) >= 2
	})
	wsTester.Frame()
}

func assertSandboxCapsAndApprovals(t *testing.T, h *sandboxIntegrationHarness, wsTester *testpreview.Tester, qSessID string) {
	t.Helper()
	a := h.app
	sendSandboxPrompt(t, wsTester, a.msg().AgentComposerPlaceholder(), "Next")
	h.pumpUntil(wsTester, "AskUserQuestion card", func() bool {
		sv := a.chatCtrl().State.Sessions[qSessID]
		return sv != nil && len(sv.PendingRequests) > 0
	})
	wsTester.Advance(250 * time.Millisecond)
	wsTester.Frame()
	if !wsTester.HasText("Choose the capability preset to apply live in this conversation:") || !wsTester.HasText("Basic capabilities") {
		t.Fatalf("expected conversational capability switch AskUserQuestion card, texts=%v", wsTester.Texts())
	}
	saveSandboxSnapshot(t, wsTester, "sandbox-chat-question-card.png")

	click(t, wsTester, "Basic capabilities")
	wsTester.Advance(250 * time.Millisecond)
	wsTester.Frame()
	if !wsTester.HasText("Which interactions would you like to inspect next?") {
		t.Fatalf("expected single-select Q1 click to advance to Q2, texts=%v", wsTester.Texts())
	}
	click(t, wsTester, "Approvals")
	click(t, wsTester, a.msg().AgentSubmit())

	h.pumpUntil(wsTester, "Basic capability update", func() bool {
		sv := a.chatCtrl().State.Sessions[qSessID]
		return sv != nil && sv.Status != "running" && sv.ActiveTurnID == "" &&
			!a.settingsCtrl().ProviderCapabilitiesForServer(localServerID, agentproto.EngineFake).SupportsPromptUltrathink
	})
	wsTester.Advance(400 * time.Millisecond)
	wsTester.Frame()

	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	pv.PickerUI.ModelPickerOpen = true
	wsTester.Frame()
	if wsTester.HasText(a.msg().ClaudeOption1MContext()) || wsTester.HasText(a.msg().AgentFastMode()) {
		t.Fatalf("expected 1M/Fast composer pills hidden under Basic capabilities, texts=%v", wsTester.Texts())
	}
	pv.PickerUI.ModelPickerOpen = false
	wsTester.Frame()

	rIn, ok := wsTester.Find(a.msg().AgentComposerPlaceholder())
	if !ok {
		t.Fatal("missing composer before checking / popup in Basic mode")
	}
	wsTester.ClickAt(rIn.X+20, rIn.Y+rIn.H/2)
	wsTester.Type("/")
	wsTester.Frame()
	if wsTester.HasText(a.msg().AgentSlashCompactDesc()) || !wsTester.HasText("/demo-all") {
		t.Fatalf("expected /compact hidden and /demo-all present in Basic mode, texts=%v", wsTester.Texts())
	}
	wsTester.Key(0, ui.KeyEscape)
	pv.ClearDraftAll()
	wsTester.Frame()

	// Restore full capabilities via plain chat.
	sendSandboxPrompt(t, wsTester, a.msg().AgentComposerPlaceholder(), "Switch to full capabilities")
	h.pumpUntil(wsTester, "Full capability restore", func() bool {
		sv := a.chatCtrl().State.Sessions[qSessID]
		return sv != nil && sv.Status != "running" && sv.ActiveTurnID == "" &&
			a.settingsCtrl().ProviderCapabilitiesForServer(localServerID, agentproto.EngineFake).SupportsManualCompact
	})
	wsTester.Advance(400 * time.Millisecond)
	wsTester.Frame()
	rIn, _ = wsTester.Find(a.msg().AgentComposerPlaceholder())
	wsTester.ClickAt(rIn.X+20, rIn.Y+rIn.H/2)
	wsTester.Type("/")
	wsTester.Frame()
	if !wsTester.HasText(a.msg().AgentSlashCompactDesc()) {
		t.Fatalf("expected /compact restored in / popup under Full capabilities, texts=%v", wsTester.Texts())
	}
	wsTester.Key(0, ui.KeyEscape)
	pv.ClearDraftAll()
	wsTester.Frame()

	// Approvals must pause even in full-access runtime mode (BypassOverride).
	sendSandboxPrompt(t, wsTester, a.msg().AgentComposerPlaceholder(), "Let's test approvals")
	h.pumpUntil(wsTester, "command approval request", func() bool {
		sv := a.chatCtrl().State.Sessions[qSessID]
		return sv != nil && len(sv.PendingRequests) > 0 && wsTester.HasText(a.msg().AgentReqAllowOnce())
	})
	click(t, wsTester, a.msg().AgentReqAllowOnce())

	h.pumpUntil(wsTester, "file diff approval request", func() bool {
		sv := a.chatCtrl().State.Sessions[qSessID]
		return sv != nil && len(sv.PendingRequests) > 0 && wsTester.HasText("src/theme.go") && wsTester.HasText(a.msg().AgentReqAllowOnce())
	})
	click(t, wsTester, a.msg().AgentReqAllowOnce())

	h.pumpUntilIdle(wsTester, qSessID)
	wsTester.Advance(400 * time.Millisecond)
	wsTester.Frame()
	if !strings.Contains(strings.Join(wsTester.Texts(), " "), "Approval decisions recorded") {
		t.Fatalf("expected approval decisions recorded in reply, texts=%v", wsTester.Texts())
	}
}

func assertSandboxBGStopAndReset(t *testing.T, h *sandboxIntegrationHarness, stTester, wsTester *testpreview.Tester, qSessID string) {
	t.Helper()
	a := h.app
	collectStopButtons := func() []ui.Rect {
		var rects []ui.Rect
		for _, info := range wsTester.AccessAll() {
			if info.Role == ui.RoleButton && info.Name == a.msg().AgentStop() {
				rects = append(rects, info.Bounds)
			}
		}
		return rects
	}
	waitBGActive := func() {
		h.pumpUntil(wsTester, "active background command", func() bool {
			sv := a.chatCtrl().State.Sessions[qSessID]
			sess, ok := a.chatCtrl().AgentFindSession(qSessID)
			return ok && sv != nil && sv.ActiveTurnID == "" && sess.BackgroundTaskCount == 1 && len(collectStopButtons()) >= 2
		})
		wsTester.Advance(250 * time.Millisecond)
		wsTester.Frame()
	}
	waitBGStopped := func() {
		h.pumpUntil(wsTester, "background command stopped", func() bool {
			sess, ok := a.chatCtrl().AgentFindSession(qSessID)
			return ok && sess.BackgroundTaskCount == 0 && !sess.HasActiveWork()
		})
		wsTester.Advance(250 * time.Millisecond)
		wsTester.Frame()
	}

	// Banner Stop path.
	sendSandboxPrompt(t, wsTester, a.msg().AgentComposerPlaceholder(), "/demo-bg")
	waitBGActive()
	if !wsTester.HasText(a.msg().AgentBackgroundTasksRunning(1)) {
		t.Fatalf("expected running background tasks banner %q, texts=%v", a.msg().AgentBackgroundTasksRunning(1), wsTester.Texts())
	}
	var cmdStepRect ui.Rect
	foundCmdStep := false
	for _, info := range wsTester.AccessAll() {
		if info.Role == ui.RoleButton && strings.Contains(info.Name, "npm run dev -- --port 4310") {
			if !foundCmdStep || info.Bounds.Y > cmdStepRect.Y {
				cmdStepRect = info.Bounds
				foundCmdStep = true
			}
		}
	}
	if !foundCmdStep {
		t.Fatalf("expected background command toggle button, access=%v", wsTester.AccessAll())
	}
	wsTester.ClickAt(cmdStepRect.X+cmdStepRect.W/2, cmdStepRect.Y+cmdStepRect.H/2)
	wsTester.Advance(250 * time.Millisecond)
	wsTester.Frame()
	if !strings.Contains(strings.Join(wsTester.Texts(), " "), "VITE v6.2.0") {
		t.Fatalf("expected live background output when card is expanded, texts=%v", wsTester.Texts())
	}
	saveSandboxSnapshot(t, wsTester, "sandbox-chat-bg-expanded-output-zh.png")

	btns := collectStopButtons()
	bannerBtn := btns[0]
	for _, b := range btns[1:] {
		if b.Y > bannerBtn.Y {
			bannerBtn = b
		}
	}
	wsTester.ClickAt(bannerBtn.X+bannerBtn.W/2, bannerBtn.Y+bannerBtn.H/2)
	waitBGStopped()
	if !strings.Contains(strings.Join(wsTester.Texts(), " "), "Stopped from UI.") {
		t.Fatalf("expected settled card to preserve Stopped from UI., texts=%v", wsTester.Texts())
	}

	// Two-step per-card Stop path.
	sendSandboxPrompt(t, wsTester, a.msg().AgentComposerPlaceholder(), "/demo-bg")
	waitBGActive()
	btns = collectStopButtons()
	cardBtn := btns[0]
	for _, b := range btns[1:] {
		if b.Y < cardBtn.Y {
			cardBtn = b
		}
	}
	wsTester.ClickAt(cardBtn.X+cardBtn.W/2, cardBtn.Y+cardBtn.H/2)
	wsTester.Frame()
	click(t, wsTester, a.msg().AgentStopTaskConfirmAction())
	waitBGStopped()

	// Clear Fake Agent sessions and toggle Sandbox mode OFF.
	stTester.Frame()
	if !stTester.HasText(a.msg().DevSandboxActiveFmt(1)) || !stTester.HasText(a.msg().DevSandboxResetAction()) {
		t.Fatalf("expected active Fake Agent session count and clear action in Settings, texts=%v", stTester.Texts())
	}
	click(t, stTester, a.msg().DevSandboxResetAction())
	h.pumpUntil(stTester, "Fake Agent sessions deleted", func() bool {
		return len(a.fakeAgentSessionIDs()) == 0
	})
	stTester.Frame()

	// Re-stage draft EngineFake override, then turn OFF sandbox mode and verify cleanup.
	_, draftBlk := a.chatCtrl().EnsureChatTargetInActiveWindow()
	if draftBlk == nil {
		t.Fatal("expected active chat block to test draft engineOverride cleanup")
	}
	a.chatCtrl().SwitchChatBlockToDraft(draftBlk, h.projID)
	pv := a.chatCtrl().State.EnsurePaneView(draftBlk.ID)
	pv.PickerUI.EngineOverride = agentproto.EngineFake
	pv.PickerUI.ModelOverride = "fake-pro"
	toggleSandboxSwitchInSettings(t, h, stTester, false)
	if hasComposerAgent(a.chatCtrl().AvailableComposerAgents(a.msg(), localServerID), agentproto.EngineFake) {
		t.Fatal("expected EngineFake removed from availableComposerAgents after switch OFF")
	}
	if pv.PickerUI.EngineOverride != "" {
		t.Fatalf("expected draft engineOverride cleared when disabling FakeAgentSandbox, got %q", pv.PickerUI.EngineOverride)
	}
	a.prefs.Developer.FakeAgentSandbox = true
	mp := prefs.PrefsToMeshProfile(a.prefs, kongproto.DefaultMeshProfile())
	if !mp.Developer.FakeAgentSandbox {
		t.Fatal("expected prefs.PrefsToMeshProfile to carry FakeAgentSandbox")
	}
	roundTrip := prefs.Default()
	prefs.ApplyMeshAuxiliaryToPrefs(&roundTrip, mp)
	if !roundTrip.Developer.FakeAgentSandbox {
		t.Fatal("expected prefs.ApplyMeshAuxiliaryToPrefs to restore FakeAgentSandbox")
	}
	a.prefs.Developer.FakeAgentSandbox = false
}

func TestDeveloperToolsFakeAgentSandboxToggleAndMultiTurnWalkthrough(t *testing.T) {
	h := newSandboxIntegrationHarness(t, "en")
	a := h.app

	stTester := testpreview.NewTester(t, a.settingsView, 920, 820)
	wsTester := newTester(t, a)
	wsTester.SetSize(1140, 800)

	assertSandboxSettingsEntry(t, h, stTester, wsTester)

	a.section = sectionWorkspace
	wsTester.Frame()
	selectFakeAgentInComposer(t, a, wsTester)

	// Sending Turn 1 in a normal workspace project creates an EngineFake session via kongd.
	sendSandboxPrompt(t, wsTester, a.msg().AgentComposerPlaceholder(), "Hello, start walkthrough")
	var qSessID string
	h.pumpUntil(wsTester, "created Fake Agent session Turn 1 idle", func() bool {
		for _, s := range a.chatCtrl().State.Index.Sessions {
			if !s.IsSubagent() && s.EffectiveEngine() == agentproto.EngineFake {
				qSessID = s.ID
			}
		}
		if qSessID == "" {
			return false
		}
		sv := a.chatCtrl().State.Sessions[qSessID]
		return sv != nil && sv.Status != "running" && sv.ActiveTurnID == "" && len(sv.Items) > 1
	})
	wsTester.Advance(400 * time.Millisecond)
	wsTester.Frame()

	sess, ok := a.chatCtrl().AgentFindSession(qSessID)
	if !ok || sess.ProjectID != h.projID {
		t.Fatalf("expected created Fake Agent session in %q, got %+v (ok=%v)", h.projID, sess, ok)
	}
	if all := strings.Join(wsTester.Texts(), " "); !strings.Contains(all, "Turn #1") || !strings.Contains(all, "Timeline & Surface Overview") {
		t.Fatalf("expected Stage 1 overview on Turn #1, texts=%v", wsTester.Texts())
	}
	saveSandboxSnapshot(t, wsTester, "sandbox-chat-stage1-overview.png")

	assertSandboxCapsAndApprovals(t, h, wsTester, qSessID)

	// Switch language to zh-Hans -> slash catalog updates cleanly for /de -> /demo-slow.
	a.setLanguage("zh-Hans")
	h.pumpUntil(wsTester, "Chinese Fake slash commands", func() bool {
		for _, cmd := range a.chatCtrl().State.ProviderStat.Catalog.SlashCommands(localServerID, agentproto.EngineFake) {
			if strings.TrimPrefix(cmd.Name, "/") == "demo-bg" && strings.Contains(cmd.Description, "启动带实时日志流的常驻后台任务") {
				return true
			}
		}
		return false
	})
	rIn, ok := wsTester.Find(a.msg().AgentComposerPlaceholder())
	if !ok {
		t.Fatal("missing composer before checking /de popup")
	}
	wsTester.ClickAt(rIn.X+20, rIn.Y+rIn.H/2)
	wsTester.Type("/de")
	wsTester.Frame()
	for _, want := range []string{"/demo-all", "/demo-slow", "/demo-bg", "启动带实时日志流的常驻后台任务（测试停止）"} {
		if !wsTester.HasText(want) {
			t.Fatalf("expected %q in /de slash popup, texts=%v", want, wsTester.Texts())
		}
	}
	saveSandboxSnapshot(t, wsTester, "sandbox-chat-slash-demo-popup-zh.png")
	blkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	pv := a.chatCtrl().State.EnsurePaneView(blkID)
	wsTester.Key(0, ui.KeyEscape)
	pv.ClearDraftAll()
	wsTester.Frame()

	sendSandboxPrompt(t, wsTester, a.msg().AgentComposerPlaceholder(), "/demo-slow")
	h.pumpUntilIdle(wsTester, qSessID)
	wsTester.Advance(400 * time.Millisecond)
	wsTester.Frame()
	for _, want := range []string{"流式排版与滚动跟随巡检", "shouldPinBottom", "分层职责对照表"} {
		if !strings.Contains(strings.Join(wsTester.Texts(), " "), want) {
			t.Fatalf("expected rich structured Markdown %q in /demo-slow render, texts=%v", want, wsTester.Texts())
		}
	}
	saveSandboxSnapshot(t, wsTester, "sandbox-chat-slow-stream-zh.png")

	assertSandboxBGStopAndReset(t, h, stTester, wsTester, qSessID)
}

func assertAutoRuntimeModeLimits(t *testing.T, h *sandboxIntegrationHarness, wsTester *testpreview.Tester, qSessID string) {
	t.Helper()
	a := h.app
	hasAuto := func(opts []kit.SelectOption) bool {
		for _, o := range opts {
			if o.Value == agentproto.RuntimeModeAuto {
				return true
			}
		}
		return false
	}

	click(t, wsTester, a.msg().AgentSandboxFullAccess())
	wsTester.Frame()
	if !wsTester.HasText(a.msg().AgentSandboxAuto()) {
		t.Fatalf("expected Auto runtime mode option visible under ProfileFull, texts=%v", wsTester.Texts())
	}
	wsTester.Key(0, ui.KeyEscape)
	wsTester.Frame()

	sendSandboxPrompt(t, wsTester, a.msg().AgentComposerPlaceholder(), "/demo-caps-basic")
	h.pumpUntil(wsTester, "ProfileBasic catalog update", func() bool {
		sv := a.chatCtrl().State.Sessions[qSessID]
		opts, _ := a.chatCtrl().SandboxModesAndLimitsFor(a.msg(), localServerID, agentproto.EngineFake, h.wsDir, "")
		return sv != nil && sv.Status != "running" && sv.ActiveTurnID == "" && !hasAuto(opts)
	})
	click(t, wsTester, a.msg().AgentSandboxFullAccess())
	wsTester.Frame()
	if wsTester.HasText(a.msg().AgentSandboxAuto()) {
		t.Fatalf("expected Auto runtime mode hidden under ProfileBasic, texts=%v", wsTester.Texts())
	}
	wsTester.Key(0, ui.KeyEscape)
	wsTester.Frame()

	sendSandboxPrompt(t, wsTester, a.msg().AgentComposerPlaceholder(), "/demo-caps-full")
	h.pumpUntil(wsTester, "ProfileFull catalog restore", func() bool {
		sv := a.chatCtrl().State.Sessions[qSessID]
		opts, _ := a.chatCtrl().SandboxModesAndLimitsFor(a.msg(), localServerID, agentproto.EngineFake, h.wsDir, "")
		return sv != nil && sv.Status != "running" && sv.ActiveTurnID == "" && hasAuto(opts)
	})
	click(t, wsTester, a.msg().AgentSandboxFullAccess())
	wsTester.Frame()
	if !wsTester.HasText(a.msg().AgentSandboxAuto()) {
		t.Fatalf("expected Auto runtime mode restored under ProfileFull, texts=%v", wsTester.Texts())
	}
	wsTester.Key(0, ui.KeyEscape)
	wsTester.Frame()
}

func assertMCPFormAndMediaCitations(t *testing.T, h *sandboxIntegrationHarness, wsTester *testpreview.Tester, qSessID string) {
	t.Helper()
	a := h.app

	// /demo-mcp opens dynamic 4-field mcpElicitation form first, then mounts linear OAuth banner after submit.
	sendSandboxPrompt(t, wsTester, a.msg().AgentComposerPlaceholder(), "/demo-mcp")
	h.pumpUntil(wsTester, "linear mcpElicitation form", func() bool {
		sv := a.chatCtrl().State.Sessions[qSessID]
		return sv != nil && len(sv.PendingRequests) > 0 && wsTester.HasText("目标团队")
	})
	wsTester.Advance(250 * time.Millisecond)
	wsTester.Frame()
	if wsTester.HasText(a.msg().ClaudeBannerMCPAuthFmt("linear")) {
		t.Fatalf("did not expect linear OAuth banner above active mcpElicitation form, texts=%v", wsTester.Texts())
	}
	for _, want := range []string{"目标团队", "Kong Core", "环境标识", "授权权限范围", "https://linear.app/settings/api"} {
		if !wsTester.HasText(want) {
			t.Fatalf("expected %q in /demo-mcp elicitation UI, texts=%v", want, wsTester.Texts())
		}
	}
	saveSandboxSnapshot(t, wsTester, "sandbox-chat-mcp-elicitation-zh.png")

	click(t, wsTester, "Kong Core")
	envInput, ok := wsTester.AccessByRole(ui.RoleTextField, "环境标识")
	if !ok {
		t.Fatalf("missing 环境标识 textbox in mcpElicitation form, access=%v", wsTester.AccessAll())
	}
	wsTester.ClickAt(envInput.Bounds.X+envInput.Bounds.W/2, envInput.Bounds.Y+envInput.Bounds.H/2)
	wsTester.Type("prod")
	wsTester.Frame()
	click(t, wsTester, a.msg().AgentReqSubmit())
	h.pumpUntilIdle(wsTester, qSessID)
	wsTester.Advance(250 * time.Millisecond)
	wsTester.Frame()
	for _, want := range []string{a.msg().ClaudeBannerMCPAuthFmt("linear"), a.msg().ClaudeBannerMCPAuthSignIn()} {
		if !wsTester.HasText(want) {
			t.Fatalf("expected %q in /demo-mcp post-submit OAuth banner, texts=%v", want, wsTester.Texts())
		}
	}
	saveSandboxSnapshot(t, wsTester, "sandbox-chat-mcp-oauth-banner-zh.png")

	click(t, wsTester, a.msg().ClaudeBannerMCPAuthSignIn())
	h.pumpUntil(wsTester, "MCP OAuth auth_url populated", func() bool {
		for _, p := range a.chatCtrl().ClaudeMCPAuthPromptsForSession(qSessID) {
			if p.ServerName == "linear" && p.AuthURL != "" {
				return true
			}
		}
		return false
	})

	// /demo-media renders isolated preview PNG + Citations while leaving user's workspace clean.
	sendSandboxPrompt(t, wsTester, a.msg().AgentComposerPlaceholder(), "/demo-media")
	h.pumpUntilIdle(wsTester, qSessID)
	wsTester.Advance(250 * time.Millisecond)
	wsTester.Frame()

	entries, err := os.ReadDir(h.wsDir)
	if err != nil {
		t.Fatalf("ReadDir(wsDir): %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected user workspace %q to remain untouched by /demo-media, found %v", h.wsDir, entries)
	}

	var thumbTooltip string
	for _, info := range wsTester.AccessAll() {
		if info.Role == ui.RoleButton && strings.Contains(info.Name, "ui-preview.png") {
			thumbTooltip = info.Name
			break
		}
	}
	if thumbTooltip == "" {
		var traceBtn ui.AccessInfo
		foundTrace := false
		exploredLbl := a.msg().AgentGroupExplored(1)
		for _, info := range wsTester.AccessAll() {
			if info.Role == ui.RoleButton && (strings.Contains(info.Name, exploredLbl) || strings.Contains(info.Name, "工作了") || strings.Contains(info.Name, "1 步")) {
				if !foundTrace || info.Bounds.Y > traceBtn.Bounds.Y {
					traceBtn = info
					foundTrace = true
				}
			}
		}
		if !foundTrace {
			t.Fatalf("missing /demo-media trace toggle before expanding image_view, access=%v", wsTester.AccessAll())
		}
		wsTester.ClickAt(traceBtn.Bounds.X+traceBtn.Bounds.W/2, traceBtn.Bounds.Y+traceBtn.Bounds.H/2)
		wsTester.Advance(250 * time.Millisecond)
		wsTester.Frame()
		if blk := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID; blk != "" {
			a.chatCtrl().State.EnsurePaneView(blk).Scroll.Y = 1e9
		}
		wsTester.Frame()
	}

	h.pumpUntil(wsTester, "decoded image_view thumbnail", func() bool {
		for _, info := range wsTester.AccessAll() {
			if info.Role == ui.RoleButton && strings.Contains(info.Name, "ui-preview.png") && info.Bounds.W > 0 && info.Bounds.H > 0 {
				return true
			}
		}
		return false
	})
	click(t, wsTester, a.msg().AgentCitationsCount(2))
	h.pumpUntil(wsTester, "Citations popover source excerpt", func() bool {
		return strings.Contains(strings.Join(wsTester.Texts(), " "), "Kong separates conversation UI components")
	})
	saveSandboxSnapshot(t, wsTester, "sandbox-chat-media-citations-zh.png")
	wsTester.Key(0, ui.KeyEscape)
	wsTester.Frame()
}

func TestDeveloperToolsFakeAgentSandboxRichCardsAndPortIntegration(t *testing.T) {
	h := newSandboxIntegrationHarness(t, "zh-Hans")
	a := h.app

	wsTester := newTester(t, a)
	wsTester.SetSize(1140, 800)
	h.enableSandboxAndRefresh(wsTester)

	qSessID := h.createFakeSession("Rich Cards Session")
	a.chatCtrl().BindActivePaneToSession(qSessID)
	wsTester.Advance(200 * time.Millisecond)
	wsTester.Frame()

	assertAutoRuntimeModeLimits(t, h, wsTester, qSessID)

	// /demo-plan renders standalone Proposed Plan card.
	sendSandboxPrompt(t, wsTester, a.msg().AgentComposerPlaceholder(), "/demo-plan")
	h.pumpUntilIdle(wsTester, qSessID)
	wsTester.Advance(250 * time.Millisecond)
	wsTester.Frame()
	if !wsTester.HasText("实施方案：对话面板解耦与 Fake Agent 对接") {
		t.Fatalf("expected Proposed Plan deliverable card title, texts=%v", wsTester.Texts())
	}
	click(t, wsTester, "实施方案：对话面板解耦与 Fake Agent 对接")
	wsTester.Advance(250 * time.Millisecond)
	wsTester.Frame()
	if blk := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID; blk != "" {
		a.chatCtrl().State.EnsurePaneView(blk).Scroll.Y = 1e9
	}
	wsTester.Advance(200 * time.Millisecond)
	wsTester.Frame()
	if !wsTester.HasText("执行清单") {
		t.Fatalf("expected expanded Proposed Plan body with checklist header, texts=%v", wsTester.Texts())
	}
	saveSandboxSnapshot(t, wsTester, "sandbox-chat-proposed-plan-zh.png")

	assertMCPFormAndMediaCitations(t, h, wsTester, qSessID)

	// /demo-subagents populates ThreadDetails lineage + 18% limits and opens real child companion split.
	a.prefs.Interface.ThreadDetailsItems = map[string]bool{"usageLimits": true, "contextWindow": true}
	sendSandboxPrompt(t, wsTester, a.msg().AgentComposerPlaceholder(), "/demo-subagents")
	h.pumpUntilIdle(wsTester, qSessID)
	wsTester.Advance(250 * time.Millisecond)
	wsTester.Frame()

	if subs := a.companion().SubagentsFor(qSessID); len(subs) < 2 {
		t.Fatalf("expected >= 2 child subagents for session, got %d (%+v)", len(subs), subs)
	}
	wsTester.SetSize(1440, 860)
	wsTester.Frame()
	if !wsTester.HasText(a.msg().TdLineagePreviousAgents()) {
		click(t, wsTester, "切换会话详情")
		wsTester.Advance(200 * time.Millisecond)
		wsTester.Frame()
	}
	if !wsTester.HasText(a.msg().TdLineagePreviousAgents()) || wsTester.HasText(a.msg().TdUsageNoLimits()) || !wsTester.HasText("18%") {
		t.Fatalf("expected previous subagents and 18%% usage limit in ThreadDetailsCard, texts=%v", wsTester.Texts())
	}
	click(t, wsTester, a.msg().TdLineagePreviousAgents())
	wsTester.Advance(200 * time.Millisecond)
	wsTester.Frame()
	if !wsTester.HasText("布局巡检代理") || !wsTester.HasText("交互检查代理") {
		t.Fatalf("expected localized subagent rows inside ThreadDetailsCard, texts=%v", wsTester.Texts())
	}

	click(t, wsTester, "布局巡检代理")
	h.pumpUntil(wsTester, "subagent companion split with child report", func() bool {
		return wsTester.HasText(a.msg().AgentSubagentRunsOnItsOwn()) && wsTester.HasText("布局巡检代理报告")
	})
	wsTester.Advance(250 * time.Millisecond)
	wsTester.Frame()
	for _, want := range []string{"布局巡检代理报告", "pinAutoFollow", "读取 2 个文件", "派生自"} {
		if !wsTester.HasText(want) {
			t.Fatalf("expected child subagent companion view to show %q, texts=%v", want, wsTester.Texts())
		}
	}
	saveSandboxSnapshot(t, wsTester, "sandbox-chat-subagent-companion-zh.png")

	// Switch focus back to parent session and run /demo-alerts -> error verification URL + 82% limits.
	a.chatCtrl().BindActivePaneToSession(qSessID)
	wsTester.Frame()
	sendSandboxPrompt(t, wsTester, a.msg().AgentComposerPlaceholder(), "/demo-alerts")
	h.pumpUntil(wsTester, "failed turn with Google verification button and 82% limit", func() bool {
		sv := a.chatCtrl().State.Sessions[qSessID]
		return sv != nil && sv.Status == "error" && wsTester.HasText(a.msg().AgentVerifyGoogleAccount()) && wsTester.HasText("82%")
	})
}

func TestDeveloperToolsFakeAgentSandboxBackgroundFallbackAndLiveSteer(t *testing.T) {
	h := newSandboxIntegrationHarness(t, "zh-Hans")
	a := h.app
	a.prefs.Interface.FollowUpBehavior = prefs.FollowUpBehaviorSteer

	wsTester := newTester(t, a)
	wsTester.SetSize(1140, 800)
	h.enableSandboxAndRefresh(wsTester)

	qSessID := h.createFakeSession("Steer And Background Session")
	a.chatCtrl().BindActivePaneToSession(qSessID)
	wsTester.Advance(200 * time.Millisecond)
	wsTester.Frame()

	// 1. /demo-bg leaves a background task active after turn completes; /demo-all must run as normal turn.
	sendSandboxPrompt(t, wsTester, a.msg().AgentComposerPlaceholder(), "/demo-bg")
	h.pumpUntil(wsTester, "background task active after /demo-bg", func() bool {
		sv := a.chatCtrl().State.Sessions[qSessID]
		sess, ok := a.chatCtrl().AgentFindSession(qSessID)
		return ok && sv != nil && sv.ActiveTurnID == "" && sess.BackgroundTaskCount == 1 &&
			wsTester.HasText(a.msg().AgentBackgroundTasksRunning(1))
	})

	sendSandboxPrompt(t, wsTester, a.msg().AgentComposerPlaceholder(), "/demo-all")
	h.pumpUntil(wsTester, "/demo-all completion while background running", func() bool {
		sv := a.chatCtrl().State.Sessions[qSessID]
		return sv != nil && sv.ActiveTurnID == "" && strings.Contains(strings.Join(wsTester.Texts(), " "), "时间线与富文本总览")
	})
	wsTester.Advance(250 * time.Millisecond)
	wsTester.Frame()

	if wsTester.HasText(a.msg().AgentSteeredBadge()) {
		t.Fatalf("expected /demo-all after settled /demo-bg without %q badge, texts=%v", a.msg().AgentSteeredBadge(), wsTester.Texts())
	}
	if !wsTester.HasText(a.msg().AgentBackgroundTasksRunning(1)) {
		t.Fatalf("expected running background task banner preserved after /demo-all, texts=%v", wsTester.Texts())
	}

	var bannerStop ui.Rect
	foundBannerStop := false
	for _, info := range wsTester.AccessAll() {
		if info.Role == ui.RoleButton && info.Name == a.msg().AgentStop() {
			if !foundBannerStop || info.Bounds.Y > bannerStop.Y {
				bannerStop = info.Bounds
				foundBannerStop = true
			}
		}
	}
	if !foundBannerStop {
		t.Fatalf("missing Stop button for running background task, access=%v", wsTester.AccessAll())
	}
	wsTester.ClickAt(bannerStop.X+bannerStop.W/2, bannerStop.Y+bannerStop.H/2)
	h.pumpUntil(wsTester, "background task cleared via banner Stop", func() bool {
		sess, ok := a.chatCtrl().AgentFindSession(qSessID)
		return ok && sess.BackgroundTaskCount == 0 && !sess.HasActiveWork()
	})

	// 2. Pace streaming via provider.configure and steer /demo-slow -> /demo-plan mid-turn.
	_, err := a.gwMgr().CallServerNode(context.Background(), localServerID, "provider.configure", map[string]any{
		"driver": agentproto.EngineFake,
		"config": map[string]any{
			"stream_tick_ms": 8,
		},
	}, nil)
	if err != nil {
		t.Fatalf("provider.configure stream_tick_ms: %v", err)
	}

	sendSandboxPrompt(t, wsTester, a.msg().AgentComposerPlaceholder(), "/demo-slow")
	h.pumpUntil(wsTester, "/demo-slow active stream before steer", func() bool {
		sv := a.chatCtrl().State.Sessions[qSessID]
		return sv != nil && sv.ActiveTurnID != "" &&
			strings.Contains(strings.Join(wsTester.Texts(), " "), "流式排版与滚动跟随巡检")
	})

	sendSandboxPrompt(t, wsTester, a.msg().AgentComposerPlaceholder(), "/demo-plan")
	h.pumpUntilIdle(wsTester, qSessID)
	wsTester.Advance(250 * time.Millisecond)
	wsTester.Frame()

	joined := strings.Join(wsTester.Texts(), " ")
	if !wsTester.HasText(a.msg().AgentSteeredBadge()) {
		t.Fatalf("expected %q badge on live mid-turn steer, texts=%v", a.msg().AgentSteeredBadge(), wsTester.Texts())
	}
	for _, want := range []string{"流式排版与滚动跟随巡检", "实施方案：对话面板解耦与 Fake Agent 对接"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected settled pre-steer output and steered /demo-plan %q, texts=%v", want, wsTester.Texts())
		}
	}
	if sv := a.chatCtrl().State.Sessions[qSessID]; sv != nil {
		for _, it := range sv.Items {
			if it.Status == "running" {
				t.Fatalf("expected all timeline items settled after steered turn completion, found running item %+v", *it)
			}
		}
	}
}
