package main

import (
	chat "kong/internal/ui/chat"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	terminalui "kong/internal/ui/terminal"
)

func TestMotionTokensModesAndDisableGate(t *testing.T) {
	a := newApp()

	// Usage segmented anim must never return a zero ui.Animation{} (which MyGo treats as 500ms Smooth spring).
	for _, mode := range []kit.MotionMode{kit.MotionSnappy, kit.MotionNatural, kit.MotionOverdrive, kit.MotionOff} {
		anim := kit.MotionControlAnim(mode)
		if anim.Duration == 0 && anim.Spring == (ui.SpringOptions{}) {
			t.Fatalf("MotionControlAnim(%v) returned zero ui.Animation{} (Smooth spring trap)", mode)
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

func TestRemoteTerminalSettingsUsesTargetTerminalConfig(t *testing.T) {
	local := prefs.TerminalPreferences{FontFamily: "SF Mono", FontSize: 13, LineHeight: 1.15}
	remote := prefs.TerminalPreferences{FontFamily: "JetBrains Mono", FontSize: 16, LineHeight: 1.4, FontThicken: true}
	lf := terminalui.FontFromConfig(local)
	rf := terminalui.FontFromConfig(remote)
	if lf.Family != "SF Mono" || rf.Family != "JetBrains Mono" || rf.Size != 16 || !rf.Thicken {
		t.Fatalf("unexpected terminal font configs: local=%+v remote=%+v", lf, rf)
	}
}

func TestDraftSlashCommandsFilterSessionOnlyAndDeduplicateOrc(t *testing.T) {
	a := newApp()
	draftBlk := &UIBlock{ID: "blk-draft", Kind: blockKindAgentChat, SessionID: ""}
	items := a.chatCtrl().BuildAgentComposerPopupItems(chat.AgentComposerTriggerArgs{Blk: draftBlk, Pv: &chat.PaneView{}, HasProj: true, EffModel: "o3", ShownEffort: "high", Tx: a.msg(), Trig: chat.AgentComposerTrigger{
		Kind: "/",
	}})
	for _, it := range items {
		switch it.SlashID {
		case chat.AgentSlashCompact, chat.AgentSlashReview, chat.AgentSlashFork, chat.AgentSlashRollback, chat.AgentSlashOrc:
			t.Fatalf("unexpected slash command %q shown on unsent draft pane", it.SlashID)
		}
	}
	foundOrch := false
	for _, it := range items {
		if it.SlashID == chat.AgentSlashOrchestrator {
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
	a.chatCtrl().State.Index.Projects = []agentproto.Project{{ID: "proj-1", Name: "Repo", RootPath: "/tmp/repo"}}
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	blk := wl.Blocks[win.FocusedBlockID]
	blk.Kind = blockKindGitChanges
	blk.ProjectID = "proj-1"
	gp := a.gitPanel().EnsurePane(blk.ID)
	gp.ServerID = localServerID
	gp.RootPath = "/tmp/repo"
	gp.BaseRef = "HEAD"
	gp.SummaryErr = "git status failed"
	gp.HasLoaded = false
	gp.SummaryLoading = false

	tt := ui.NewTester(func(c *ui.Context) {
		tTheme, p, m := a.applyTheme(c)
		a.gitPanel().RenderBlock(c, tTheme, p, m, blk.ID, false, 640)
	}, 720, 480)
	tt.Frame()
	if gp.SummaryLoading {
		t.Fatalf("rendering error card must not trigger summary refresh during layout")
	}
	if _, ok := tt.Find(a.msg().RemoteRetry()); !ok {
		t.Fatalf("expected clickable Retry button on Git Changes error card")
	}
}
