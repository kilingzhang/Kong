package main

import (
	"kong/internal/agentproto"
	worktreeui "kong/internal/ui/chat/worktree"
	"os"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
)

func clickButtonLabel(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	info, ok := tt.AccessByRole(ui.RoleButton, label)
	if !ok {
		t.Fatalf("missing button with label %q (texts=%v)", label, tt.Texts())
	}
	tt.ClickAt(info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2)
	tt.Frame()
}

func TestComposerWorktreeModeAndBasePickerUI(t *testing.T) {
	a := newApp()
	a.motion = int(kit.MotionOff)
	tx := locales.In("en")

	proj := agentproto.Project{
		ID:       "proj-1",
		Name:     "Kong",
		RootPath: "/tmp/kong-repo",
	}
	a.chatCtrl().State.Index.Projects = []agentproto.Project{proj}
	a.worktreeUI().RecordLastForProject(proj.ID, "/tmp/wt/kong/feat-prev", "feat/prev")

	blk := &UIBlock{ID: "blk-wt-1", ProjectID: proj.ID}
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	td := a.paneTD(blk.ID, true)
	td.wsGitA.Branches = []kongrpc.FSGitBranchItem{
		{Name: "main", Current: true},
		{Name: "develop"},
		{Name: "origin/main", Remote: true},
	}

	tt := ui.NewTester(func(c *ui.Context) {
		theme := c.Theme()
		p := a.previewPalette(theme.Dark)
		tones := a.agentChatTones(theme, p)
		surf := a.agentSurfaces(theme, p)
		ui.Column(c).Fill().Background(p.Canvas).Padding(16).Gap(12).Children(func() {
			a.worktreeUI().RenderComposerControls(c, worktreeui.ControlsArgs{Theme: theme, Palette: p, Tones: kit.AgentTones(tones), Surface: surf, Tx: tx, BlockID: blk.ID, SessionID: blk.SessionID, Picker: &pv.WtPicker, Project: proj, CurrentBranch: "main", MetaCtrlH: 26, AvailableWidth: 900})
		})
	}, 900, 340)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})

	// 1. Default mode is Current checkout ("local")
	if pv.WtPicker.EffectiveStrategy(a.worktreeUI().ResolvedSettingsForProject(proj.ID)).Type != agentproto.WorkspaceStrategyLocal {
		t.Fatalf("expected default strategy local, got %+v", pv.WtPicker.EffectiveStrategy(a.worktreeUI().ResolvedSettingsForProject(proj.ID)))
	}
	if !tt.HasText(tx.WtModeLocal()) {
		t.Fatalf("expected default mode chip text %q", tx.WtModeLocal())
	}

	// 2. Open workspace mode menu and pick "New worktree"
	clickButtonLabel(t, tt, tx.WtModeLocal())
	if !pv.WtPicker.ModeMenuOpen {
		t.Fatalf("expected wtModeMenuOpen after clicking mode chip")
	}
	if !tt.HasText(tx.WtModeNew()) {
		t.Fatalf("expected %q option in mode menu", tx.WtModeNew())
	}
	if !tt.HasText(tx.WtModePreviousFmt("feat/prev")) {
		t.Fatalf("expected previous worktree option %q in mode menu", tx.WtModePreviousFmt("feat/prev"))
	}
	clickButtonLabel(t, tt, tx.WtModeNew())
	if pv.WtPicker.Mode != agentproto.WorkspaceStrategyWorktree {
		t.Fatalf("expected wtMode=%q, got %q", agentproto.WorkspaceStrategyWorktree, pv.WtPicker.Mode)
	}

	// 3. Base branch chip appears with "From main"; opening base picker shows "Start from remote"
	if !tt.HasText(tx.WtBaseFromFmt("main")) {
		t.Fatalf("expected base chip %q", tx.WtBaseFromFmt("main"))
	}
	clickButtonLabel(t, tt, tx.WtBaseFromFmt("main"))
	if !pv.WtPicker.BaseMenuOpen {
		t.Fatalf("expected wtBaseMenuOpen after clicking base chip")
	}
	clickButtonLabel(t, tt, tx.WtStartFromRemote())
	if pv.WtPicker.StartFromRemote == nil || !*pv.WtPicker.StartFromRemote {
		t.Fatalf("expected wtStartFromRemote toggled to true")
	}
	pv.WtPicker.BaseMenuOpen = false
	tt.Frame()
	if !tt.HasText(tx.WtBaseFromRemoteFmt("main")) {
		t.Fatalf("expected remote base chip %q", tx.WtBaseFromRemoteFmt("main"))
	}

	// 4. Switch to Previous worktree option and verify strategy fields
	clickButtonLabel(t, tt, tx.WtModeNew())
	clickButtonLabel(t, tt, tx.WtModePreviousFmt("feat/prev"))
	strat := pv.WtPicker.EffectiveStrategy(a.worktreeUI().ResolvedSettingsForProject(proj.ID))
	if strat.Type != agentproto.WorkspaceStrategyExistingWorktree || strat.WorktreePath != "/tmp/wt/kong/feat-prev" || strat.Branch != "feat/prev" {
		t.Fatalf("unexpected existing worktree strategy: %+v", strat)
	}

	// 5. Narrow width collapses New worktree + Base into single summary chip
	pv.WtPicker.Mode = agentproto.WorkspaceStrategyWorktree
	pv.WtPicker.BaseBranch = "develop"
	ttNarrow := ui.NewTester(func(c *ui.Context) {
		theme := c.Theme()
		p := a.previewPalette(theme.Dark)
		tones := a.agentChatTones(theme, p)
		surf := a.agentSurfaces(theme, p)
		ui.Column(c).Fill().Background(p.Canvas).Padding(12).Children(func() {
			a.worktreeUI().RenderComposerControls(c, worktreeui.ControlsArgs{Theme: theme, Palette: p, Tones: kit.AgentTones(tones), Surface: surf, Tx: tx, BlockID: blk.ID, SessionID: blk.SessionID, Picker: &pv.WtPicker, Project: proj, CurrentBranch: "main", MetaCtrlH: 26, AvailableWidth: 520})
		})
	}, 520, 120)
	ttNarrow.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
	if !ttNarrow.HasText(tx.WtNewWorktreeSummaryFmt("develop")) {
		t.Fatalf("expected collapsed narrow summary chip %q (texts=%v)", tx.WtNewWorktreeSummaryFmt("develop"), ttNarrow.Texts())
	}
}

func TestWorktreeSetupCardStatesAndActionsUI(t *testing.T) {
	a := newApp()
	a.motion = int(kit.MotionOff)
	tx := locales.In("en")

	var (
		cancelCalled      string
		workLocallyCalled string
		retryCalled       string
		continueCalled    string
		openTermCalled    string
	)
	a.chatCtrl().State.WtPrefsA.ActionHooks = &worktreeui.ActionHooks{
		OnCancel:       func(sid string) { cancelCalled = sid },
		OnWorkLocally:  func(sid string) { workLocallyCalled = sid },
		OnRetry:        func(sid string) { retryCalled = sid },
		OnContinue:     func(sid string) { continueCalled = sid },
		OnOpenTerminal: func(termID string) { openTermCalled = termID },
	}

	sess := agentproto.Session{
		ID:        "sess-wt-card",
		ProjectID: "proj-1",
		Branch:    "feat/setup-ui",
	}
	blk := &UIBlock{ID: "blk-wt-card", SessionID: sess.ID, ProjectID: sess.ProjectID}
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)

	pct64 := 64
	runningSnap := &agentproto.WorktreeSetupSnapshot{
		SessionID:   sess.ID,
		Phase:       agentproto.WorktreeSetupPhaseRunning,
		Branch:      "feat/setup-ui",
		BaseRef:     "main",
		StartedAtMs: time.Now().Add(-3 * time.Second).UnixMilli(),
		Cancellable: true,
		SetupScript: &agentproto.WorktreeSetupScriptMeta{
			Name:       "Install deps",
			Command:    "npm install",
			TerminalID: "wt-setup-abc",
		},
		Stages: []agentproto.WorktreeSetupStage{
			{ID: agentproto.WorktreeSetupStageFetch, Status: agentproto.WorktreeSetupStatusDone},
			{ID: agentproto.WorktreeSetupStageCheckout, Status: agentproto.WorktreeSetupStatusDone, Percent: &pct64},
			{ID: agentproto.WorktreeSetupStageSubmodules, Status: agentproto.WorktreeSetupStatusSkipped},
			{ID: agentproto.WorktreeSetupStageSetupScript, Status: agentproto.WorktreeSetupStatusRunning, Tail: []string{"installing packages...", "linked 142 modules"}},
			{ID: agentproto.WorktreeSetupStageAgent, Status: agentproto.WorktreeSetupStatusPending},
		},
	}

	activeSnap := runningSnap
	tt := ui.NewTester(func(c *ui.Context) {
		theme := c.Theme()
		p := a.previewPalette(theme.Dark)
		tones := a.agentChatTones(theme, p)
		surf := a.agentSurfaces(theme, p)
		ui.Column(c).Fill().Background(p.Canvas).Padding(16).Children(func() {
			a.worktreeUI().RenderSetupCard(c, worktreeui.SetupCardArgs{Theme: theme, Palette: p, Tones: kit.AgentTones(tones), Surface: surf, Tx: tx, BlockID: blk.ID, Picker: &pv.WtPicker, Session: sess, Snap: activeSnap})
		})
	}, 640, 420)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})

	if !tt.HasText(tx.WtSetupTitlePreparing()) {
		t.Fatalf("expected preparing header %q", tx.WtSetupTitlePreparing())
	}
	if !tt.HasText("linked 142 modules") {
		t.Fatalf("expected setup output tail line visible")
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		writeRender(t, dir, "worktree-setup-running.png", tt)
	}

	clickButtonLabel(t, tt, tx.WtSetupActionOpenTerminal())
	if openTermCalled != "wt-setup-abc" {
		t.Fatalf("expected openTermCalled=wt-setup-abc, got %q", openTermCalled)
	}
	clickButtonLabel(t, tt, tx.WtSetupActionWorkLocally())
	if workLocallyCalled != sess.ID {
		t.Fatalf("expected workLocallyCalled=%q, got %q", sess.ID, workLocallyCalled)
	}
	clickButtonLabel(t, tt, tx.WtSetupActionCancel())
	if cancelCalled != sess.ID {
		t.Fatalf("expected cancelCalled=%q, got %q", sess.ID, cancelCalled)
	}

	// Failed state: shows Retry setup + Start agent anyway
	activeSnap = &agentproto.WorktreeSetupSnapshot{
		SessionID: sess.ID,
		Phase:     agentproto.WorktreeSetupPhaseFailed,
		Branch:    "feat/setup-ui",
		Error:     "setup script exited with code 1",
		SetupScript: &agentproto.WorktreeSetupScriptMeta{
			Name:       "Install deps",
			Command:    "npm install",
			TerminalID: "wt-setup-abc",
		},
		Stages: []agentproto.WorktreeSetupStage{
			{ID: agentproto.WorktreeSetupStageCheckout, Status: agentproto.WorktreeSetupStatusDone},
			{ID: agentproto.WorktreeSetupStageSetupScript, Status: agentproto.WorktreeSetupStatusFailed, Detail: "exit 1", Tail: []string{"ERR! missing env var"}},
		},
	}
	tt.Frame()
	if !tt.HasText(tx.WtSetupTitleFailed()) {
		t.Fatalf("expected failed header %q", tx.WtSetupTitleFailed())
	}
	clickButtonLabel(t, tt, tx.WtSetupActionRetry())
	if retryCalled != sess.ID {
		t.Fatalf("expected retryCalled=%q, got %q", sess.ID, retryCalled)
	}
	clickButtonLabel(t, tt, tx.WtSetupActionStartAnyway())
	if continueCalled != sess.ID {
		t.Fatalf("expected continueCalled=%q, got %q", sess.ID, continueCalled)
	}

	// Done state: auto-collapsed quiet WorkLog summary row; clicking Details expands Branch/Base/Path metadata
	nowMs := time.Now().UnixMilli()
	activeSnap = &agentproto.WorktreeSetupSnapshot{
		SessionID:    sess.ID,
		Phase:        agentproto.WorktreeSetupPhaseDone,
		Branch:       "feat/setup-ui",
		BaseRef:      "main",
		WorktreePath: "/tmp/wt/demo/feat-setup-ui",
		StartedAtMs:  nowMs - 2400,
		EndedAtMs:    nowMs,
		Stages: []agentproto.WorktreeSetupStage{
			{ID: agentproto.WorktreeSetupStageCheckout, Status: agentproto.WorktreeSetupStatusDone},
			{ID: agentproto.WorktreeSetupStageAgent, Status: agentproto.WorktreeSetupStatusDone},
		},
	}
	pv.WtPicker.SetupDetailsOpen = false
	tt.Frame()
	if !tt.HasText(tx.WtSetupActionDetails()) {
		t.Fatalf("expected collapsed done bar with Details toggle")
	}
	clickButtonLabel(t, tt, tx.WtSetupActionDetails())
	if !pv.WtPicker.SetupDetailsOpen || !tt.HasText(tx.WtSetupDetailBranch()) || !tt.HasText("/tmp/wt/demo/feat-setup-ui") {
		t.Fatalf("expected expanded metadata details (texts=%v)", tt.Texts())
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		writeRender(t, dir, "worktree-setup-done-details.png", tt)
	}
}
