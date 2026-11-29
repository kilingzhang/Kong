package main

import (
	"kong/internal/agentproto"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

func TestMotionTokensModesAndDisableGate(t *testing.T) {
	a := newApp()

	// Usage segmented anim must never return a zero ui.Animation{} (which MyGo treats as 500ms Smooth spring).
	for _, mode := range []kit.MotionMode{kit.MotionSnappy, kit.MotionNatural, kit.MotionOverdrive, kit.MotionOff} {
		a.motion = int(mode)
		anim := a.usageSegmentedAnim()
		if anim.Duration == 0 && anim.Spring == (ui.SpringOptions{}) {
			t.Fatalf("usageSegmentedAnim(%v) returned zero ui.Animation{} (Smooth spring trap)", mode)
		}
	}

	// Overdrive must produce distinct spring bounce for disclosures and control motion.
	a.motion = int(kit.MotionOverdrive)
	if a.agentDisclosureAnim().Spring.Bounce <= 0 {
		t.Fatalf("expected Overdrive disclosure anim to have positive spring bounce, got %+v", a.agentDisclosureAnim())
	}

	// Desktop press scale helper stays subtle and strictly inside (0, 1).
	if sc := kit.DesktopPressScaleFromTouch(0.92); sc <= 0.92 || sc >= 1 {
		t.Fatalf("expected restrained desktop press scale for touch 0.92, got %v", sc)
	}

	// Adaptive scrim alpha differs between Light and Dark modes.
	if light, dark := kit.AdaptiveDialogScrimAlpha(false), kit.AdaptiveDialogScrimAlpha(true); !(light < dark && light > 0.2 && dark < 0.7) {
		t.Fatalf("unexpected adaptive scrim alphas: light=%v dark=%v", light, dark)
	}

	// Verify motionContextDisabled honors both Animation Style: Off and system ReduceMotion.
	a.motion = int(kit.MotionOff)
	var disabledOff bool
	tt := ui.NewTester(func(c *ui.Context) {
		a.applyTheme(c)
		disabledOff = kit.MotionContextDisabled(c)
	}, 640, 480)
	tt.Frame()
	if !disabledOff {
		t.Fatalf("expected motionContextDisabled=true when Animation Style is Off")
	}

	a.motion = int(kit.MotionSnappy)
	var disabledSnappy bool
	tt2 := ui.NewTester(func(c *ui.Context) {
		a.applyTheme(c)
		disabledSnappy = kit.MotionContextDisabled(c)
	}, 640, 480)
	tt2.Frame()
	if disabledSnappy {
		t.Fatalf("expected motionContextDisabled=false when Animation Style is Snappy and ReduceMotion is off")
	}
}

func TestDesktopInteractivePressScaleAnimatesAndSettlesIdle(t *testing.T) {
	a := newApp()
	a.motion = int(kit.MotionSnappy)
	tt := ui.NewTester(func(c *ui.Context) {
		a.applyTheme(c)
		btn := ui.ButtonBase(c.Key("press-test-btn")).Size(100, 32).Label("Press Me")
		kit.ApplyTouchPressScale(c, btn, 0.94, false)
	}, 400, 200)
	tt.Frame()
	// At rest, zero animation frames should be pending.
	if tt.FramePending() {
		t.Fatalf("expected zero idle animation frames at rest")
	}
	r, ok := tt.Find("Press Me")
	if !ok {
		t.Fatalf("press test button not found")
	}
	tt.Press(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
	if !tt.FramePending() {
		t.Fatalf("expected desktop pointer-down to trigger press scale animation")
	}
	tt.Advance(20 * time.Millisecond)
	tt.Frame()
	tt.Release(r.X+r.W/2, r.Y+r.H/2)
	tt.Frame()
	tt.Advance(500 * time.Millisecond)
	tt.Frame()
	if tt.FramePending() {
		t.Fatalf("expected press scale animation to settle to zero idle frames after release")
	}
}

func TestExplorerHeaderChromeVisibleInDotfilesOnlyDirectory(t *testing.T) {
	a := newApp()
	blk := &UIBlock{ID: "exp-1", Kind: blockKindExplorer, ExplorerShowHidden: false}
	ep := a.ensureExplorerPane(blk.ID)
	ep.dirs["/tmp/dotfiles"] = &explorerDirData{
		Entries: []explorerEntry{
			{Name: ".env", Path: "/tmp/dotfiles/.env"},
			{Name: ".gitignore", Path: "/tmp/dotfiles/.gitignore"},
		},
	}
	if !a.explorerHeaderChromeVisible(blk, "/tmp/dotfiles") {
		t.Fatalf("expected explorer header chrome (including hidden-files toggle) to remain visible in dotfiles-only folder")
	}
	ep.dirs["/tmp/empty"] = &explorerDirData{Entries: nil}
	if a.explorerHeaderChromeVisible(blk, "/tmp/empty") {
		t.Fatalf("expected explorer header chrome to remain hidden in truly empty folder")
	}
}

func TestRemoteTerminalSettingsUsesTargetTerminalConfig(t *testing.T) {
	local := terminalPreferences{FontFamily: "SF Mono", FontSize: 13, LineHeight: 1.15}
	remote := terminalPreferences{FontFamily: "JetBrains Mono", FontSize: 16, LineHeight: 1.4, FontThicken: true}
	if got := terminalFontChoiceValueFor(remote.FontFamily); got != "JetBrains Mono" {
		t.Fatalf("expected JetBrains Mono for remote font, got %q", got)
	}
	if got := terminalFontChoiceValueFor(local.FontFamily); got != "SF Mono" {
		t.Fatalf("expected SF Mono for local font, got %q", got)
	}
	rf := terminalFontFromConfig(remote)
	if rf.Family != "JetBrains Mono" || rf.Size != 16 || !rf.Thicken {
		t.Fatalf("unexpected remote terminal font config: %+v", rf)
	}
}

func TestDraftSlashCommandsFilterSessionOnlyAndDeduplicateOrc(t *testing.T) {
	a := newApp()
	draftBlk := &UIBlock{ID: "blk-draft", Kind: blockKindAgentChat, SessionID: ""}
	items := a.buildAgentComposerPopupItems(agentComposerTriggerArgs{blk: draftBlk, pv: &agentPaneView{}, hasProj: true, effModel: "o3", shownEffort: "high", tx: a.msg(), trig: agentComposerTrigger{
		kind: "/",
	}})
	for _, it := range items {
		switch it.slashID {
		case agentSlashCompact, agentSlashReview, agentSlashFork, agentSlashRollback, agentSlashOrc:
			t.Fatalf("unexpected slash command %q shown on unsent draft pane", it.slashID)
		}
	}
	foundOrch := false
	for _, it := range items {
		if it.slashID == agentSlashOrchestrator {
			foundOrch = true
			break
		}
	}
	if !foundOrch {
		t.Fatalf("expected /orchestrator command to remain available on root draft pane")
	}
}

func TestGitChangesErrorCardDoesNotFireRefreshDuringRender(t *testing.T) {
	a := newApp()
	a.agent.index.Projects = []agentproto.Project{{ID: "proj-1", Name: "Repo", RootPath: "/tmp/repo"}}
	wl := a.ensureLayout()
	win := wl.activeWindow()
	blk := wl.Blocks[win.FocusedBlockID]
	blk.Kind = blockKindGitChanges
	blk.ProjectID = "proj-1"
	gp := a.ensureGitChangesPane(blk.ID)
	gp.serverID = localServerID
	gp.rootPath = "/tmp/repo"
	gp.baseRef = "HEAD"
	gp.summaryErr = "git status failed"
	gp.hasLoaded = false
	gp.summaryLoading = false

	tt := ui.NewTester(func(c *ui.Context) {
		tTheme, p, m := a.applyTheme(c)
		a.renderGitChangesBlock(c, tTheme, p, m, blk, false, 640)
	}, 720, 480)
	tt.Frame()
	if gp.summaryLoading {
		t.Fatalf("rendering error card must not trigger summary refresh during layout")
	}
	if _, ok := tt.Find(a.msg().RemoteRetry()); !ok {
		t.Fatalf("expected clickable Retry button on Git Changes error card")
	}
}
