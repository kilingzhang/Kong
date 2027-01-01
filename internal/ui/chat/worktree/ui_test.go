package worktree

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/kongrpc"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// screen shows a part of the interface in a window of its own.
func screen(w, h float32, view func(kit.Palette, kit.AgentTones, kit.AgentSurfaceSpec)) *ui.Tester {
	return ui.NewTesterWith(func() {
		kit.InLook(nil, func() {
			p := kit.Colors(kit.IsDark())
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Canvas), s.Padding(16), s.Gap(12)).Children(func() {
				view(p, kit.AgentTones{Secondary: p.Muted, Tertiary: p.Muted}, kit.AgentSurfaces(0, kit.Theme(), p))
			})
		})
	}, w, h, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
}

func TestComposerWorktreeModeAndBasePickerUI(t *testing.T) {
	host := &stubHost{}
	ctrl, tx := NewController(host), locales.In("en")

	proj := agentproto.Project{
		ID:       "proj-1",
		Name:     "Kong",
		RootPath: "/tmp/kong-repo",
	}
	ctrl.RecordLastForProject(proj.ID, "/tmp/wt/kong/feat-prev", "feat/prev")

	pv := &PickerState{}
	host.branches.Branches = []kongrpc.FSGitBranchItem{{Name: "main", Current: true}, {Name: "develop"}}
	for _, name := range []string{"feat/a", "feat/b", "feat/c", "feat/d", "feat/e", "feat/f"} {
		host.branches.Branches = append(host.branches.Branches, kongrpc.FSGitBranchItem{Name: name})
	}

	controls := func(width float32) *ui.Tester {
		return screen(900*min(width/600, 1), 640, func(p kit.Palette, tones kit.AgentTones, surf kit.AgentSurfaceSpec) {
			ctrl.RenderComposerControls(ControlsArgs{
				Palette: p, Tones: tones, Surface: surf, Tx: tx, BlockID: "pane", Picker: pv, Project: proj,
				CurrentBranch: live.Just("main"), MetaCtrlH: live.Just[float32](26), AvailableWidth: live.Just(width), CompactDocked: live.Just(false),
			})
		})
	}
	tt := controls(900)

	// 1. Default mode is Current checkout ("local")
	if pv.EffectiveStrategy(ctrl.ResolvedSettingsForProject(proj.ID)).Type != agentproto.WorkspaceStrategyLocal {
		t.Fatalf("expected default strategy local, got %+v", pv.EffectiveStrategy(ctrl.ResolvedSettingsForProject(proj.ID)))
	}
	testpreview.Save(t, "worktree-check-off.png", tt)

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
	if !pv.BaseMenuOpen || pv.Mode != "" {
		t.Fatalf("expected only the picker to open, got %+v", *pv)
	}
	press(tt, ui.RoleSwitch, tx.WtModeReuse())
	if pv.Mode != agentproto.WorkspaceStrategyWorktree || pv.BaseBranch != "main" || !pv.BaseMenuOpen {
		t.Fatalf("the switch picked %+v", *pv)
	}
	press(tt, ui.RoleSwitch, tx.WtModeReuse())
	if pv.Mode != agentproto.WorkspaceStrategyLocal || !pv.BaseMenuOpen {
		t.Fatalf("the switch went back to %+v", *pv)
	}

	// 3. The remote setting is there before a worktree is chosen.
	testpreview.Save(t, "worktree-check-on-menu.png", tt)
	press(tt, ui.RoleSwitch, tx.WtStartFromRemote())
	if pv.StartFromRemote == nil || !*pv.StartFromRemote {
		t.Fatalf("expected the switch to turn StartFromRemote on")
	}
	clickWorktreeButtonLabel(t, tt, tx.WtStartFromRemote())
	if *pv.StartFromRemote {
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
	if pv.Mode != agentproto.WorkspaceStrategyWorktree || pv.BaseBranch != "develop" || pv.BaseMenuOpen {
		t.Fatalf("Return picked %+v", *pv)
	}

	// The picker offers the last worktree, and a branch goes back to a new one.
	press(tt, ui.RolePopUpButton, tx.WtBaseFromRemoteFmt("develop"))
	clickWorktreeButtonLabel(t, tt, tx.WtModePreviousFmt("feat/prev"))
	strat := pv.EffectiveStrategy(ctrl.ResolvedSettingsForProject(proj.ID))
	if strat.Type != agentproto.WorkspaceStrategyExistingWorktree || strat.WorktreePath != "/tmp/wt/kong/feat-prev" || strat.Branch != "feat/prev" {
		t.Fatalf("unexpected existing worktree strategy: %+v", strat)
	}
	testpreview.Save(t, "worktree-check-previous.png", tt)
	press(tt, ui.RolePopUpButton, tx.WtModeExistingFmt("feat/prev"))
	clickWorktreeButtonLabel(t, tt, "develop")
	if pv.Mode != agentproto.WorkspaceStrategyWorktree || pv.BaseBranch != "develop" || pv.BaseMenuOpen {
		t.Fatalf("picking a branch left %+v", *pv)
	}

	// 5. A narrow pane drops the label for the base, and the picker still opens.
	ttNarrow := controls(520)
	if ttNarrow.HasText(tx.WtModeNew()) || !ttNarrow.HasText("origin/develop") {
		t.Fatalf("expected the base to stay readable (texts=%v)", ttNarrow.Texts())
	}
	testpreview.Save(t, "worktree-check-narrow.png", ttNarrow)
	press(ttNarrow, ui.RolePopUpButton, tx.WtBaseFromRemoteFmt("develop"))
	if !pv.BaseMenuOpen {
		t.Fatalf("expected the branch picker to open in a narrow pane")
	}

	// 6. The switch goes back to the current checkout, which the control names.
	press(ttNarrow, ui.RoleSwitch, tx.WtModeReuse())
	pv.BaseMenuOpen = false
	live.Changed()
	ttNarrow.Frame()
	if _, ok := ttNarrow.AccessByRole(ui.RolePopUpButton, "main"); !ok || pv.Mode != agentproto.WorkspaceStrategyLocal {
		t.Fatalf("switched off left %+v (texts=%v)", *pv, ttNarrow.Texts())
	}
}

func TestWorktreeSetupCardStatesAndActionsUI(t *testing.T) {
	host := &stubHost{}
	ctrl, tx := NewController(host), locales.In("en")

	var (
		cancelCalled      string
		workLocallyCalled string
		retryCalled       string
		continueCalled    string
		openTermCalled    string
	)
	host.draft.ActionHooks = &ActionHooks{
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
	pv := &PickerState{}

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
	tt := screen(640, 420, func(p kit.Palette, tones kit.AgentTones, surf kit.AgentSurfaceSpec) {
		ctrl.RenderSetupCard(SetupCardArgs{
			Palette: p, Tones: tones, Surface: surf, Tx: tx, BlockID: "pane", Picker: live.Just(pv), Session: live.Just(sess),
			Snap: func() *agentproto.WorktreeSetupSnapshot { return activeSnap },
		})
	})

	if !tt.HasText(tx.WtSetupTitlePreparing()) {
		t.Fatalf("expected preparing header %q", tx.WtSetupTitlePreparing())
	}
	if !tt.HasText("linked 142 modules") {
		t.Fatalf("expected setup output tail line visible")
	}
	testpreview.Save(t, "worktree-setup-running.png", tt)

	clickWorktreeButtonLabel(t, tt, tx.WtSetupActionOpenTerminal())
	if openTermCalled != "wt-setup-abc" {
		t.Fatalf("expected openTermCalled=wt-setup-abc, got %q", openTermCalled)
	}
	clickWorktreeButtonLabel(t, tt, tx.WtSetupActionWorkLocally())
	if workLocallyCalled != sess.ID {
		t.Fatalf("expected workLocallyCalled=%q, got %q", sess.ID, workLocallyCalled)
	}
	clickWorktreeButtonLabel(t, tt, tx.WtSetupActionCancel())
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
	live.Changed()
	tt.Frame()
	if !tt.HasText(tx.WtSetupTitleFailed()) {
		t.Fatalf("expected failed header %q", tx.WtSetupTitleFailed())
	}
	clickWorktreeButtonLabel(t, tt, tx.WtSetupActionRetry())
	if retryCalled != sess.ID {
		t.Fatalf("expected retryCalled=%q, got %q", sess.ID, retryCalled)
	}
	clickWorktreeButtonLabel(t, tt, tx.WtSetupActionStartAnyway())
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
	pv.SetupDetailsOpen = false
	live.Changed()
	tt.Frame()
	if !tt.HasText(tx.WtSetupActionDetails()) {
		t.Fatalf("expected collapsed done bar with Details toggle")
	}
	clickWorktreeButtonLabel(t, tt, tx.WtSetupActionDetails())
	if !pv.SetupDetailsOpen || !tt.HasText(tx.WtSetupDetailBranch()) || !tt.HasText("/tmp/wt/demo/feat-setup-ui") {
		t.Fatalf("expected expanded metadata details (texts=%v)", tt.Texts())
	}
	testpreview.Save(t, "worktree-setup-done-details.png", tt)
}
