package main

import (
	"kong/internal/agentproto"
	worktreeui "kong/internal/ui/chat/worktree"
	"kong/internal/ui/live"
	"os"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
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
	tt.ClickAt(ui.Point{X: info.Bounds.X + info.Bounds.W/2, Y: info.Bounds.Y + info.Bounds.H/2})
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
	td.wsGitA.BranchesRoot = proj.RootPath
	td.wsGitA.Branches = []kongrpc.FSGitBranchItem{
		{Name: "main", Current: true},
		{Name: "develop"},
		{Name: "origin/main", Remote: true},
	}
	for _, name := range []string{"feat/a", "feat/b", "feat/c", "feat/d", "feat/e", "feat/f"} {
		td.wsGitA.Branches = append(td.wsGitA.Branches, kongrpc.FSGitBranchItem{Name: name})
	}

	tt := newClockTester(t, func() {
		c := ui.Current()
		theme := c.Theme()
		p := a.previewPalette(theme.Dark)
		tones := a.agentChatTones(theme, p)
		surf := a.agentSurfaces(theme, p)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Canvas), s.Padding(16), s.Gap(12)).Children(func() {
			a.worktreeUI().RenderComposerControls(worktreeui.ControlsArgs{Theme: theme, Palette: p, Tones: kit.AgentTones(tones), Surface: surf, Tx: tx, BlockID: blk.ID, SessionID: blk.SessionID, Picker: &pv.WtPicker, Project: proj, CurrentBranch: live.Just("main"), MetaCtrlH: live.Just(float32(26)), AvailableWidth: live.Just(float32(900)), CompactDocked: live.Just(false)})
		})
	}, 900, 640)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})

	// 1. Default mode is Current checkout ("local")
	if pv.WtPicker.EffectiveStrategy(a.worktreeUI().ResolvedSettingsForProject(proj.ID)).Type != agentproto.WorkspaceStrategyLocal {
		t.Fatalf("expected default strategy local, got %+v", pv.WtPicker.EffectiveStrategy(a.worktreeUI().ResolvedSettingsForProject(proj.ID)))
	}
	render := func(name string, tt *ui.Tester) {
		if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
			writeRender(t, dir, name, tt)
		}
	}
	render("worktree-check-off.png", tt)

	press := func(tt *ui.Tester, role ui.AccessRole, label string) {
		t.Helper()
		info, ok := tt.AccessByRole(role, label)
		if !ok {
			t.Fatalf("missing %q (texts=%v)", label, tt.Texts())
		}
		tt.ClickAt(ui.Point{X: info.Bounds.X + info.Bounds.W/2, Y: info.Bounds.Y + info.Bounds.H/2})
		tt.Frame()
	}

	// 2. The control names the current branch and opens the picker. Looking
	// changes nothing; the switch starts in a new worktree and stays in reach.
	press(tt, ui.RolePopUpButton, "main")
	if !pv.WtPicker.BaseMenuOpen || pv.WtPicker.Mode != "" {
		t.Fatalf("expected only the picker to open, got %+v", pv.WtPicker)
	}
	press(tt, ui.RoleSwitch, tx.WtModeReuse())
	if pv.WtPicker.Mode != agentproto.WorkspaceStrategyWorktree || pv.WtPicker.BaseBranch != "main" || !pv.WtPicker.BaseMenuOpen {
		t.Fatalf("the switch picked %+v", pv.WtPicker)
	}
	press(tt, ui.RoleSwitch, tx.WtModeReuse())
	if pv.WtPicker.Mode != agentproto.WorkspaceStrategyLocal || !pv.WtPicker.BaseMenuOpen {
		t.Fatalf("the switch went back to %+v", pv.WtPicker)
	}

	// 3. The remote setting is there before a worktree is chosen.
	render("worktree-check-on-menu.png", tt)
	press(tt, ui.RoleSwitch, tx.WtStartFromRemote())
	if pv.WtPicker.StartFromRemote == nil || !*pv.WtPicker.StartFromRemote {
		t.Fatalf("expected the switch to turn StartFromRemote on")
	}
	clickButtonLabel(t, tt, tx.WtStartFromRemote())
	if *pv.WtPicker.StartFromRemote {
		t.Fatalf("expected the switch's words to turn it off again")
	}
	press(tt, ui.RoleSwitch, tx.WtStartFromRemote())

	// 4. Typing filters, and Return picks, without the mouse.
	tt.Type("dev")
	tt.Frame()
	if tt.HasText(tx.WtPickerContinue()) {
		t.Fatalf("the last worktree does not match the search (texts=%v)", tt.Texts())
	}
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if pv.WtPicker.Mode != agentproto.WorkspaceStrategyWorktree || pv.WtPicker.BaseBranch != "develop" || pv.WtPicker.BaseMenuOpen {
		t.Fatalf("Return picked %+v", pv.WtPicker)
	}

	// The picker offers the last worktree, and a branch goes back to a new one.
	press(tt, ui.RolePopUpButton, tx.WtBaseFromRemoteFmt("develop"))
	clickButtonLabel(t, tt, tx.WtModePreviousFmt("feat/prev"))
	strat := pv.WtPicker.EffectiveStrategy(a.worktreeUI().ResolvedSettingsForProject(proj.ID))
	if strat.Type != agentproto.WorkspaceStrategyExistingWorktree || strat.WorktreePath != "/tmp/wt/kong/feat-prev" || strat.Branch != "feat/prev" {
		t.Fatalf("unexpected existing worktree strategy: %+v", strat)
	}
	render("worktree-check-previous.png", tt)
	press(tt, ui.RolePopUpButton, tx.WtModeExistingFmt("feat/prev"))
	clickButtonLabel(t, tt, "develop")
	if pv.WtPicker.Mode != agentproto.WorkspaceStrategyWorktree || pv.WtPicker.BaseBranch != "develop" || pv.WtPicker.BaseMenuOpen {
		t.Fatalf("picking a branch left %+v", pv.WtPicker)
	}

	// 5. A narrow pane drops the label for the base, and the picker still opens.
	ttNarrow := newClockTester(t, func() {
		c := ui.Current()
		theme := c.Theme()
		p := a.previewPalette(theme.Dark)
		tones := a.agentChatTones(theme, p)
		surf := a.agentSurfaces(theme, p)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Canvas), s.Padding(12)).Children(func() {
			a.worktreeUI().RenderComposerControls(worktreeui.ControlsArgs{Theme: theme, Palette: p, Tones: kit.AgentTones(tones), Surface: surf, Tx: tx, BlockID: blk.ID, SessionID: blk.SessionID, Picker: &pv.WtPicker, Project: proj, CurrentBranch: live.Just("main"), MetaCtrlH: live.Just(float32(26)), AvailableWidth: live.Just(float32(520)), CompactDocked: live.Just(false)})
		})
	}, 620, 640)
	ttNarrow.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
	if ttNarrow.HasText(tx.WtModeNew()) || !ttNarrow.HasText("origin/develop") {
		t.Fatalf("expected the base to stay readable (texts=%v)", ttNarrow.Texts())
	}
	render("worktree-check-narrow.png", ttNarrow)
	press(ttNarrow, ui.RolePopUpButton, tx.WtBaseFromRemoteFmt("develop"))
	if !pv.WtPicker.BaseMenuOpen {
		t.Fatalf("expected the branch picker to open in a narrow pane")
	}

	// 6. The switch goes back to the current checkout, which the control names.
	press(ttNarrow, ui.RoleSwitch, tx.WtModeReuse())
	pv.WtPicker.BaseMenuOpen = false
	ttNarrow.Frame()
	if _, ok := ttNarrow.AccessByRole(ui.RolePopUpButton, "main"); !ok || pv.WtPicker.Mode != agentproto.WorkspaceStrategyLocal {
		t.Fatalf("switched off left %+v (texts=%v)", pv.WtPicker, ttNarrow.Texts())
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
	tt := newClockTester(t, func() {
		c := ui.Current()
		theme := c.Theme()
		p := a.previewPalette(theme.Dark)
		tones := a.agentChatTones(theme, p)
		surf := a.agentSurfaces(theme, p)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Canvas), s.Padding(16)).Children(func() {
			a.worktreeUI().RenderSetupCard(worktreeui.SetupCardArgs{Theme: theme, Palette: p, Tones: kit.AgentTones(tones), Surface: surf, Tx: tx, BlockID: blk.ID, Picker: live.Just(&pv.WtPicker), Session: live.Just(sess), Snap: func() *agentproto.WorktreeSetupSnapshot { return activeSnap }})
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
