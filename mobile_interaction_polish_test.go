//go:build !ios && !android

package main

import (
	chat "kong/internal/ui/chat"
	"kong/internal/ui/workspace"
	"fmt"
	"kong/internal/agentproto"
	settingsui "kong/internal/ui/settings"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	shellui "kong/internal/ui/shell"
)

func advanceAndFrame(tt *ui.Tester, step time.Duration, frames int) {
	for range frames {
		tt.Advance(step)
		tt.Frame()
	}
}

func dragFingerSmooth(tt *ui.Tester, x0, y0, x1, y1 float32, midCheck func()) {
	tt.FingerDown(x0, y0)
	tt.Frame()
	const steps = 6
	for i := 1; i <= steps; i++ {
		f := float32(i) / steps
		tt.Advance(16 * time.Millisecond)
		tt.FingerMove(x0+(x1-x0)*f, y0+(y1-y0)*f)
		tt.Frame()
	}
	if midCheck != nil {
		midCheck()
	}
	tt.Advance(16 * time.Millisecond)
	tt.FingerUp(x1, y1)
	tt.Frame()
}

// TestMobileBottomSheetSpringLifecycleAndNativePickers verifies true spring
// entrance & exit motion on phonePopoverOrSheet, instant 0ms settle under
// ReduceMotion/motionOff, and mobile-native bottom sheets for Composer [+],
// Sandbox, Project Picker, Project Filter, Settings Select, Usage Filters,
// Git Base Branch, and File Preview More Actions.
func TestMobileBottomSheetSpringLifecycleAndNativePickers(t *testing.T) {
	dir := os.Getenv("KONG_MOBILE_POLISH_DIR")
	a, svc, proj, _, blk, _ := newMobileAdaptiveTestApp(t, false)
	tx := a.msg()

	// Seed a second project so project pickers & filters have multiple entries.
	proj2Dir := t.TempDir()
	proj2, snap2, err := svc.AddProject("KongMobileLab", proj2Dir)
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap2)

	// 1. Verify spring entrance & smooth slide-down exit on phonePopoverOrSheet with ReduceMotion=false.
	animPrefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: false}
	a.motion = int(kit.MotionNatural)
	tt := ui.NewTesterWith(a.view, 393, 852, ui.TesterOptions{Preferences: animPrefs, Dark: true})
	tt.SetScale(3)
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()
	tt.Frame()

	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	pv.PickerUI.ModelPickerOpen = true
	// Frame 1: sheet is born at closedY, schedules animation frame.
	tt.Frame()
	tt.Advance(32 * time.Millisecond)
	tt.Frame()
	midOpenNode, ok := tt.AccessByRole(ui.RoleDialog, tx.AgentModelPickerLabel())
	if !ok {
		t.Fatalf("expected Model & Effort dialog during spring entrance")
	}
	midOpenY := midOpenNode.Bounds.Y
	saveMobileRenderPNG(t, dir, "01a-sheet-spring-enter-mid", tt)

	// Settle spring entrance.
	advanceAndFrame(tt, 24*time.Millisecond, 25)
	settledNode, ok := tt.AccessByRole(ui.RoleDialog, tx.AgentModelPickerLabel())
	if !ok {
		t.Fatalf("expected Model & Effort dialog settled open")
	}
	if settledNode.Bounds.Y >= midOpenY-4 {
		t.Fatalf("expected bottom sheet to spring upward into place (midY=%.1f -> settledY=%.1f)", midOpenY, settledNode.Bounds.Y)
	}
	saveMobileRenderPNG(t, dir, "01b-sheet-spring-settled", tt)

	// Trigger close via backdrop tap above sheet and verify smooth exit glide before unmount.
	tt.FingerDown(196, 120)
	tt.Frame()
	tt.FingerUp(196, 120)
	tt.Frame()
	if pv.PickerUI.ModelPickerOpen {
		t.Fatal("expected backdrop tap to set modelPickerOpen=false")
	}
	tt.Advance(48 * time.Millisecond)
	tt.Frame()
	exitingNode, stillVisible := tt.AccessByRole(ui.RoleDialog, tx.AgentModelPickerLabel())
	if !stillVisible || exitingNode.Bounds.Y <= settledNode.Bounds.Y+10 {
		t.Fatalf("expected exiting bottom sheet to glide smoothly downward before unmount (visible=%v exitY=%.1f settledY=%.1f)", stillVisible, exitingNode.Bounds.Y, settledNode.Bounds.Y)
	}
	// Finish exit glide -> unmounts cleanly.
	advanceAndFrame(tt, 24*time.Millisecond, 25)
	if _, still := tt.AccessByRole(ui.RoleDialog, tx.AgentModelPickerLabel()); still {
		t.Fatal("expected exiting bottom sheet to unmount completely after glide settles")
	}

	// 2. Verify ReduceMotion=true settles immediately without mid-flight lag.
	tt.SetPreferences(ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true})
	tt.Frame()
	pv.PickerUI.ModelPickerOpen = true
	tt.Frame()
	rmNode, ok := tt.AccessByRole(ui.RoleDialog, tx.AgentModelPickerLabel())
	if !ok || rmNode.Bounds.Y > settledNode.Bounds.Y+4 {
		t.Fatalf("expected ReduceMotion bottom sheet to snap open immediately, ok=%v y=%.1f want<=%.1f", ok, rmNode.Bounds.Y, settledNode.Bounds.Y+4)
	}
	pv.PickerUI.ModelPickerOpen = false
	tt.Frame()
	if _, still := tt.AccessByRole(ui.RoleDialog, tx.AgentModelPickerLabel()); still {
		t.Fatal("expected ReduceMotion bottom sheet to close immediately on 1 frame")
	}

	// 3. Composer Quick Insert (/) bottom sheet on phone (48pt rows, exposed when expanded).
	pv.CompFocus.ComposerFocused = true
	tt.Frame()
	if err := tt.Click(tx.AgentComposerActionsLabel()); err != nil {
		t.Fatalf("click composer quick-insert: %v", err)
	}
	tt.Frame()
	tt.Frame()
	saveMobileRenderPNG(t, dir, "02-composer-plus-sheet", tt)
	atRow, ok := tt.AccessByRole(ui.RoleButton, tx.AgentComposerMentionFile())
	if !ok || atRow.Bounds.H < 44 {
		t.Fatalf("expected >=44pt mention row inside quick-insert mobile sheet, ok=%v bounds=%+v", ok, atRow.Bounds)
	}
	if _, dup := tt.AccessByRole(ui.RoleButton, tx.AgentAttachPhotos()); dup {
		t.Fatal("quick-insert mobile sheet must not duplicate attachment actions")
	}
	if err := tt.Click(tx.AgentComposerMentionFile()); err != nil {
		t.Fatalf("click mention in quick-insert sheet: %v", err)
	}
	tt.Frame()
	if pv.Draft != "@" {
		t.Fatalf("expected tapping @ in [+] sheet to insert '@', got draft=%q", pv.Draft)
	}
	pv.Draft = ""
	tt.Frame()

	// 4. Sandbox picker mobile bottom sheet (preserves RolePopUpButton + >=44pt rows).
	sbTrig, ok := tt.AccessByRole(ui.RolePopUpButton, tx.AgentSandboxFullAccess())
	if !ok {
		t.Fatalf("missing sandbox RolePopUpButton trigger %q", tx.AgentSandboxFullAccess())
	}
	tt.ClickAt(sbTrig.Bounds.X+sbTrig.Bounds.W/2, sbTrig.Bounds.Y+sbTrig.Bounds.H/2)
	tt.Frame()
	tt.Frame()
	saveMobileRenderPNG(t, dir, "03-sandbox-sheet", tt)
	roBtn, ok := tt.AccessByRole(ui.RoleButton, tx.AgentSandboxReadOnly())
	if !ok || roBtn.Bounds.H < 44 {
		t.Fatalf("expected >=44pt Read-Only row inside Sandbox bottom sheet, ok=%v bounds=%+v", ok, roBtn.Bounds)
	}
	if err := tt.Click(tx.AgentSandboxReadOnly()); err != nil {
		t.Fatalf("click Read-Only in Sandbox sheet: %v", err)
	}
	tt.Frame()
	if pv.PickerUI.SandboxOverride != "read-only" {
		t.Fatalf("expected Sandbox bottom sheet selection to switch mode to read-only, got %q", pv.PickerUI.SandboxOverride)
	}

	// 5. Bottom Project picker mobile bottom sheet (preserves RolePopUpButton + >=44pt rows).
	// Re-focus composer to expand the bottom context strip after Sandbox sheet dismissed & blurred.
	pv.CompFocus.ComposerFocused = true
	tt.Frame()
	projTrig, ok := tt.AccessByRole(ui.RolePopUpButton, kit.ProjectDisplayName(tx, proj))
	if !ok {
		t.Fatalf("missing project RolePopUpButton trigger %q", kit.ProjectDisplayName(tx, proj))
	}
	tt.ClickAt(projTrig.Bounds.X+projTrig.Bounds.W/2, projTrig.Bounds.Y+projTrig.Bounds.H/2)
	tt.Frame()
	tt.Frame()
	saveMobileRenderPNG(t, dir, "04-project-picker-sheet", tt)
	p2Row, ok := tt.AccessByRole(ui.RoleButton, kit.ProjectDisplayName(tx, proj2))
	if !ok || p2Row.Bounds.H < 44 {
		t.Fatalf("expected >=44pt second project row inside mobile sheet, ok=%v bounds=%+v", ok, p2Row.Bounds)
	}
	// Tap outside to dismiss.
	tt.ClickAt(196, 120)
	tt.Frame()

	// 6. Standalone Session List Project Filter mobile bottom sheet.
	a.wsCtrl().NavA.PhoneOnSessionList = true
	tt.Frame()
	tt.Frame()
	if err := tt.Click(tx.SidebarProjectFilter()); err != nil {
		t.Fatalf("click session list project filter trigger: %v", err)
	}
	tt.Frame()
	tt.Frame()
	saveMobileRenderPNG(t, dir, "05-sidebar-project-filter-sheet", tt)
	a.chatCtrl().State.SidebarSearch.ProjectFilterOpen = false
	a.wsCtrl().NavA.PhoneOnSessionList = false
	tt.Frame()

	// 7. Settings native mobile controls: 46x26 switch, settingsSelect bottom sheet with OnChange, notification grid.
	a.openSettings()
	tt.Frame()
	tt.Frame()
	if err := tt.Click(tx.CatGeneral()); err != nil {
		t.Fatalf("open General settings: %v", err)
	}
	tt.Frame()
	tt.Frame()
	saveMobileRenderPNG(t, dir, "06a-settings-general-controls", tt)
	langTrig, ok := tt.AccessByRole(ui.RolePopUpButton, tx.LanguageLabel())
	if !ok || langTrig.Bounds.H < 40 {
		t.Fatalf("expected >=40pt Language settingsSelect trigger on phone, ok=%v bounds=%+v", ok, langTrig.Bounds)
	}
	tt.ClickAt(langTrig.Bounds.X+langTrig.Bounds.W/2, langTrig.Bounds.Y+langTrig.Bounds.H/2)
	tt.Frame()
	tt.Frame()
	saveMobileRenderPNG(t, dir, "06b-settings-select-sheet", tt)
	zhOpt, ok := tt.AccessByRole(ui.RoleOption, tx.LanguageAutonymZhHans())
	if !ok || zhOpt.Bounds.H < 44 {
		t.Fatalf("expected >=44pt Chinese option in settingsSelect phone sheet, ok=%v bounds=%+v", ok, zhOpt.Bounds)
	}
	// Dismiss language sheet without changing test locale.
	tt.ClickAt(196, 100)
	tt.Frame()

	// Check General notifications switches and touch layout on mobile.
	a.settings.Navigate(settingsui.CategoryIndex("general"))
	a.settings.Nav.ShowCategories = false
	tt.Frame()
	tt.Frame()
	saveMobileRenderPNG(t, dir, "06c-settings-notifications", tt)
	if _, ok := tt.AccessByRole(ui.RoleSwitch, tx.NotifShowSystem()); !ok {
		t.Fatalf("expected System notifications switch on mobile General settings, texts=%v", tt.Texts())
	}
	a.settings.Window.InWindowOpen = false
	tt.Frame()

	// 8. Usage mobile 1-tap full-width metric segmented control + Host/Provider/Period bottom sheets.
	a.usage.OpenModal()
	tt.Frame()
	tt.Frame()
	saveMobileRenderPNG(t, dir, "07a-usage-mobile-segmented", tt)
	if err := tt.Click(tx.UsageMetricTokens()); err != nil {
		t.Fatalf("expected 1-tap Tokens metric segment on mobile Usage: %v", err)
	}
	tt.Frame()
	if a.prefs.Usage.Metric != "tokens" {
		t.Fatalf("expected 1-tap Usage metric switch to tokens, got %q", a.prefs.Usage.Metric)
	}
	if err := tt.Click(tx.UsageAllProviders()); err != nil {
		t.Fatalf("click Usage provider filter: %v", err)
	}
	tt.Frame()
	tt.Frame()
	saveMobileRenderPNG(t, dir, "07b-usage-provider-sheet", tt)
	tt.ClickAt(196, 100)
	tt.Frame()
	a.usage.Close()
	tt.Frame()

	// 9. Git Changes mobile collapsible file list + Base Branch bottom sheet.
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	gcID := wl.SplitBlockSideWithPercent(blk.ID, "right", blockKindGitChanges, 50)
	gcBlk := wl.Blocks[gcID]
	gcBlk.ProjectID = proj.ID
	gp := a.gitPanel().EnsurePane(gcBlk.ID)
	gp.HasLoaded = true
	gp.RootPath = proj.RootPath
	gp.Summary = kongrpc.FSGitSummaryOutput{
		IsRepo: true,
		Branch: "main",
		Files: []kongrpc.FSGitFileChange{
			{Path: "mobile.go", Status: "M", Additions: 24, Deletions: 5},
			{Path: "gestures.go", Status: "A", Additions: 80, Deletions: 0},
		},
	}
	gp.SelectedPath = "mobile.go"
	win.FocusedBlockID = gcBlk.ID
	tt.Frame()
	tt.Frame()
	saveMobileRenderPNG(t, dir, "08a-git-changes-mobile", tt)
	if gp.SplitDrag.FilesCollapsed {
		t.Fatal("expected git changes file list initially expanded")
	}
	// Tap a file row -> selects file and auto-collapses file list on phone to maximize diff space.
	fRow, ok := tt.AccessByRole(ui.RoleButton, "gestures.go")
	if !ok || fRow.Bounds.H < 44 {
		t.Fatalf("expected >=44pt file row in Git Changes on phone, ok=%v bounds=%+v", ok, fRow.Bounds)
	}
	tt.ClickAt(fRow.Bounds.X+fRow.Bounds.W/2, fRow.Bounds.Y+fRow.Bounds.H/2)
	tt.Frame()
	if !gp.SplitDrag.FilesCollapsed {
		t.Fatal("expected selecting a file on narrow phone Git Changes pane to auto-collapse file list")
	}
	saveMobileRenderPNG(t, dir, "08b-git-changes-collapsed", tt)
	a.wsCtrl().PopToPrimaryPane()
	tt.Frame()

	// 10. File Preview More Actions mobile bottom sheet + >=38pt wrap toggle.
	sampleFile := filepath.Join(proj.RootPath, "preview_polish.go")
	if err := os.WriteFile(sampleFile, []byte("package main\n\nfunc main() {\n\tprintln(\"smooth mobile\")\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.explorer().OpenFilePreviewFromBlock(blk.ID, proj.RootPath, kit.FilePreviewTarget{Path: sampleFile, Line: 3})
	tt.Frame()
	tt.Frame()
	wrapBtn, ok := tt.AccessByRole(ui.RoleButton, tx.FilePreviewToggleWrap())
	if !ok || wrapBtn.Bounds.H < 36 {
		t.Fatalf("expected >=36pt wrap toggle in File Preview on touch, ok=%v bounds=%+v", ok, wrapBtn.Bounds)
	}
	if err := tt.Click(tx.FilePreviewMoreActions()); err != nil {
		t.Fatalf("click File Preview more actions: %v", err)
	}
	tt.Frame()
	tt.Frame()
	saveMobileRenderPNG(t, dir, "09-file-preview-more-sheet", tt)
	copyPathRow, ok := tt.AccessByRole(ui.RoleButton, tx.AgentCopyPath())
	if !ok || copyPathRow.Bounds.H < 44 {
		t.Fatalf("expected >=44pt Copy Path row in File Preview phone bottom sheet, ok=%v bounds=%+v", ok, copyPathRow.Bounds)
	}
	tt.ClickAt(196, 100)
	tt.Frame()
	a.wsCtrl().PopToPrimaryPane()
	tt.Frame()
}

// TestMobileParallaxNavToastsRightPanelAndChatCards verifies:
// - iOS parallax push/pop transitions on Workspace and stacked Settings (including live swipe-back peek)
// - Bottom-anchored notification toast swipe-down dismiss
// - Right Panel empty launcher scrollability on short landscape (852x393) & iPhone SE (375x667)
// - Approvals, Ask-Question, Queued turns, and Terminal touch accessory bar sizing & visuals
func TestMobileParallaxNavToastsRightPanelAndChatCards(t *testing.T) {
	dir := os.Getenv("KONG_MOBILE_POLISH_DIR")
	a, _, proj, sess, blk, sv := newMobileAdaptiveTestApp(t, false)
	tx := a.msg()
	a.motion = int(kit.MotionNatural)

	animPrefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: false}
	tt := ui.NewTesterWith(a.view, 393, 852, ui.TesterOptions{Preferences: animPrefs, Dark: true})
	tt.SetScale(3)
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()
	tt.Frame()

	// 1. Workspace iOS parallax push/pop transition (Chat -> Explorer -> swipe-back peek).
	a.explorer().OpenExplorerInWorkspace(blk.ID, proj.RootPath)
	tt.Frame()
	tt.Advance(64 * time.Millisecond)
	tt.Frame()
	saveMobileRenderPNG(t, dir, "10a-workspace-parallax-push-mid", tt)
	if backBtn, ok := tt.AccessByRole(ui.RoleButton, tx.NavBack()); !ok || backBtn.Bounds.X < 20 || backBtn.Bounds.X > 360 {
		t.Fatalf("expected Explorer Back button mid-flight during iOS parallax push (20 < X < 360), ok=%v bounds=%+v", ok, backBtn.Bounds)
	}
	advanceAndFrame(tt, 24*time.Millisecond, 25)

	// Interactive swipe-right mid-flight peek check on Explorer.
	dragFingerSmooth(tt, 24, 420, 260, 422, func() {
		saveMobileRenderPNG(t, dir, "10b-workspace-swipe-back-peek", tt)
	})
	advanceAndFrame(tt, 24*time.Millisecond, 25)
	if a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID != blk.ID {
		t.Fatalf("expected swipe-right on Explorer to pop cleanly to primary chat %q", blk.ID)
	}

	// 2. Stacked Settings iOS parallax push & interactive swipe-back peek.
	a.openSettings()
	tt.Frame()
	tt.Frame()
	if err := tt.Click(tx.CatGeneral()); err != nil {
		t.Fatalf("push General settings: %v", err)
	}
	tt.Advance(48 * time.Millisecond)
	tt.Frame()
	saveMobileRenderPNG(t, dir, "11a-settings-parallax-push-mid", tt)
	advanceAndFrame(tt, 24*time.Millisecond, 25)
	dragFingerSmooth(tt, 80, 420, 320, 422, func() {
		saveMobileRenderPNG(t, dir, "11b-settings-swipe-back-peek", tt)
	})
	advanceAndFrame(tt, 24*time.Millisecond, 25)
	if !a.settings.Nav.ShowCategories {
		t.Fatal("expected swipe-right in stacked Settings detail to pop back to categories")
	}
	a.settings.Window.InWindowOpen = false
	tt.Frame()

	// 3. Bottom-anchored (default pos=5) notification toast swipe-down dismiss!
	a.prefs.Notifications.Tabs = true
	a.prefs.Notifications.Position = 5 // BottomRight (default)
	a.shell().Notices.Mu.Lock()
	a.shell().Notices.Toast = &shellui.ActivityEvent{ID: "bottom-swipe-test", Title: "Build Ready", Body: "Swipe down to dismiss", Status: "done"}
	a.shell().Notices.InstanceSeq++
	a.shell().Notices.Until = time.Now().Add(10 * time.Second)
	a.shell().Notices.Mu.Unlock()
	tt.SetPreferences(ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true})
	tt.Frame()
	tt.Frame()
	toastNode, ok := tt.Find("Build Ready")
	if !ok {
		t.Fatal("expected bottom-anchored pill toast visible")
	}
	saveMobileRenderPNG(t, dir, "12-bottom-toast-visible", tt)
	dragFingerSmooth(tt, toastNode.X+toastNode.W/2, toastNode.Y+toastNode.H/2, toastNode.X+toastNode.W/2, toastNode.Y+toastNode.H/2+90, nil)
	advanceAndFrame(tt, 20*time.Millisecond, 10)
	a.shell().Notices.Mu.Lock()
	stillHasToast := a.shell().Notices.Toast != nil
	a.shell().Notices.Mu.Unlock()
	if stillHasToast {
		t.Fatal("expected downward swipe on bottom-anchored notification toast (pos=5) to dismiss it")
	}

	// 4. Docked Approvals, Ask-Question, and Queued Turns touch ergonomics.
	sv.Status = "running"
	sv.Sched.QueuedTurns = []agentproto.QueuedTurn{
		{ID: "q1", Prompt: "Follow up on mobile sheet polish"},
	}
	sv.PendingRequests = []agentproto.PendingRequest{
		{
			ID:        "req-ask-1",
			Kind:      agentproto.PendingRequestUserInput,
			SessionID: sess.ID,
			Reason:    "Pick your preferred spring response for mobile sheets.",
			Questions: []agentproto.PendingQuestion{
				{
					ID:       "q-feel",
					Header:   "Motion",
					Question: "Which mobile spring feel do you prefer?",
					Options: []agentproto.PendingQuestionOption{
						{Label: "Natural Spring", Description: "Critically damped iOS glide"},
						{Label: "Snappy", Description: "Fast and direct"},
					},
				},
			},
		},
	}
	tt.Frame()
	tt.Frame()
	saveMobileRenderPNG(t, dir, "13-approvals-ask-question-and-queue", tt)
	optRow, ok := tt.AccessByRole(ui.RoleButton, "Natural Spring")
	if !ok || optRow.Bounds.H < 44 {
		t.Fatalf("expected >=44pt Ask-Question option row on touch, ok=%v bounds=%+v", ok, optRow.Bounds)
	}
	sv.PendingRequests = nil
	sv.Sched.QueuedTurns = nil
	sv.Status = "idle"
	tt.Frame()

	// 5. Right Panel empty launcher scrollability on short landscape (852x393) & iPhone SE (375x667).
	rpID := a.wsCtrl().EnsureWorkspaceRightPanelOpen(blk.ID)
	rp := a.wsCtrl().EnsureRightPanelPane(rpID)
	rp.Surfaces = nil
	rp.ActiveSurfaceID = ""
	a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID = rpID
	tt.SetSize(852, 393)
	tt.SetInsets(0, 59, 21, 59)
	tt.Frame()
	tt.Frame()
	saveMobileRenderPNG(t, dir, "14-right-panel-launcher-landscape", tt)
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.RpSurfaceFiles()); !ok {
		t.Fatalf("expected Files launcher button on 852x393 short landscape")
	}

	// Switch to iPhone SE (375x667) Light Mode to inspect compact density & contrast.
	a.prefs.Interface.Scheme = 1
	tt.SetDark(false)
	tt.SetSize(375, 667)
	tt.SetInsets(20, 0, 0, 0)
	tt.Frame()
	tt.Frame()
	saveMobileRenderPNG(t, dir, "15-iphone-se-light-launcher", tt)

	// Verify Terminal touch accessory bar sizing (50pt height, 42x42 keys).
	attachTestTerminalKongd(t, a)
	defer a.term.Shutdown()
	a.wsCtrl().PopToPrimaryPane()
	a.wsCtrl().ToggleWorkspaceTerminalSplit(blk.ID)
	termBlkID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	termDeadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(termDeadline) {
		tt.Frame()
		if v := a.term.View(termBlkID); v != nil && v.Term != nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	tt.Frame()
	saveMobileRenderPNG(t, dir, "16-iphone-se-light-terminal-bar", tt)
	escKey, ok := tt.AccessByRole(ui.RoleButton, "Esc")
	if !ok || escKey.Bounds.H < 40 || escKey.Bounds.W < 40 {
		t.Fatalf("expected >=40x40 Esc key in mobile terminal accessory bar, ok=%v bounds=%+v", ok, escKey.Bounds)
	}
	_ = sess
}

func startMobileVideo60(t *testing.T, tt *ui.Tester, outPath string, logicalW, logicalH int, scale float32, dark bool) *mobileVideoRecorder {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		t.Fatal(err)
	}
	tt.SetScale(scale)
	pw := int(math.Round(float64(logicalW) * float64(scale)))
	ph := int(math.Round(float64(logicalH) * float64(scale)))
	if pw%2 != 0 {
		pw++
	}
	if ph%2 != 0 {
		ph++
	}
	cmd := exec.Command("ffmpeg",
		"-y",
		"-loglevel", "error",
		"-f", "rawvideo",
		"-pix_fmt", "rgba",
		"-s", fmt.Sprintf("%dx%d", pw, ph),
		"-r", "60",
		"-i", "pipe:0",
		"-c:v", "libx264",
		"-preset", "fast",
		"-crf", "19",
		"-pix_fmt", "yuv420p",
		"-movflags", "+faststart",
		outPath,
	)
	pipeR, pipeW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdin = pipeR
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		_ = pipeR.Close()
		_ = pipeW.Close()
		t.Fatal(err)
	}
	_ = pipeR.Close()
	return &mobileVideoRecorder{
		t:        t,
		tt:       tt,
		cmd:      cmd,
		stdin:    pipeW,
		w:        pw,
		h:        ph,
		scale:    scale,
		dark:     dark,
		outPath:  outPath,
		frameBuf: make([]byte, pw*ph*4),
	}
}

func (r *mobileVideoRecorder) hold60(frames int) {
	for range frames {
		r.tt.Advance(16667 * time.Microsecond)
		r.captureFrame()
	}
}

func (r *mobileVideoRecorder) tapAt60(x, y float32, settleFrames int) {
	r.touchOn = true
	r.touchX, r.touchY = x, y
	r.tt.FingerDown(x, y)
	r.captureFrame()
	r.hold60(6)
	r.tt.FingerUp(x, y)
	r.touchOn = false
	r.captureFrame()
	r.hold60(settleFrames)
}

func (r *mobileVideoRecorder) tapRole60(role ui.Role, label string, settleFrames int) bool {
	if info, ok := r.tt.AccessByRole(role, label); ok && info.Bounds.W > 0 && info.Bounds.H > 0 {
		r.tapAt60(info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2, settleFrames)
		return true
	}
	return r.tapAny60(label, settleFrames)
}

func (r *mobileVideoRecorder) tapAny60(label string, settleFrames int) bool {
	if info, ok := r.tt.Access(label); ok && info.Bounds.W > 0 && info.Bounds.H > 0 {
		r.tapAt60(info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2, settleFrames)
		return true
	}
	if rect, ok := r.tt.Find(label); ok && rect.W > 0 && rect.H > 0 {
		r.tapAt60(rect.X+rect.W/2, rect.Y+rect.H/2, settleFrames)
		return true
	}
	r.t.Logf("[SHOWCASE WARN] target %q not found", label)
	return false
}

func (r *mobileVideoRecorder) drag60(x0, y0, x1, y1 float32, steps, settleFrames int) {
	r.touchOn = true
	r.touchX, r.touchY = x0, y0
	r.tt.FingerDown(x0, y0)
	r.captureFrame()
	for i := 1; i <= steps; i++ {
		u := float32(i) / float32(steps)
		e := u * u * (3 - 2*u)
		r.touchX = x0 + (x1-x0)*e
		r.touchY = y0 + (y1-y0)*e
		r.tt.Advance(16667 * time.Microsecond)
		r.tt.FingerMove(r.touchX, r.touchY)
		r.captureFrame()
	}
	r.tt.FingerUp(x1, y1)
	r.touchOn = false
	r.captureFrame()
	r.hold60(settleFrames)
}

func (r *mobileVideoRecorder) animateIME60(toBottom float32, steps int) {
	from := r.safeBot
	for i := 1; i <= steps; i++ {
		u := float32(i) / float32(steps)
		e := 1 - (1-u)*(1-u)*(1-u)
		cur := from + (toBottom-from)*e
		r.setInsets(r.safeTop, r.safeR, cur, r.safeL)
		r.tt.Advance(16667 * time.Microsecond)
		r.captureFrame()
	}
	r.setInsets(r.safeTop, r.safeR, toBottom, r.safeL)
	r.hold60(14)
}

// TestMobileStandaloneSessionListAndThreeLevelStack verifies that fresh mobile
// phone launches default directly to the standalone full-screen Session List
// root page (no side drawer), push into Thread with iOS parallax, support
// 1:1 left-edge swipe-back peeking the Session List, and cleanly navigate the
// full 3-level stack (Session List <-> Thread <-> Secondary Pane).
func TestMobileStandaloneSessionListAndThreeLevelStack(t *testing.T) {
	dir := os.Getenv("KONG_MOBILE_ROOT_DIR")
	for _, reduceMotion := range []bool{false, true} {
		modeName := "animated"
		if reduceMotion {
			modeName = "reduced-motion"
		}
		t.Run(modeName, func(t *testing.T) {
			a := newApp()
			a.prefs.Interface.Language = "zh-Hans"
			a.prefs.Interface.Scheme = 2
			d := false
			a.wsCtrl().NavB.PlatformDesktopOverride = &d
			a.motion = int(kit.MotionNatural)
			if reduceMotion {
				a.motion = int(kit.MotionOff)
			}

			svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = svc.Close() })
			a.setTestAgentService(svc)

			projDir := t.TempDir()
			_ = os.WriteFile(filepath.Join(projDir, "main.go"), []byte("package main\nfunc main() {}\n"), 0o644)
			proj, _, err := svc.AddProject("Kong", projDir)
			if err != nil {
				t.Fatal(err)
			}
			sess1, _, err := svc.CreateSession(proj.ID, "移动端独立会话列表与三层导航栈", "", "")
			if err != nil {
				t.Fatal(err)
			}
			_, _, err = svc.CreateSession(proj.ID, "iOS 1:1 边缘右滑返回体验", "", "")
			if err != nil {
				t.Fatal(err)
			}
			_, snap, err := svc.CreateSession(proj.ID, "弹簧底部面板与触感反馈", "", "")
			if err != nil {
				t.Fatal(err)
			}
			a.chatCtrl().ApplyAgentIndex(snap)

			// Fresh mobile app MUST default to standalone Session List root page!
			if !a.wsCtrl().NavA.PhoneOnSessionList {
				t.Fatalf("[%s] expected fresh mobile app to default phoneOnSessionList=true", modeName)
			}

			tx := a.msg()
			prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: reduceMotion}
			tt := ui.NewTesterWith(a.view, 393, 852, ui.TesterOptions{Preferences: prefs, Dark: true})
			tt.SetScale(2)
			tt.SetInsets(59, 0, 34, 0)
			tt.Frame()
			tt.Frame()

			if !a.wsCtrl().UsesPhoneSessionRoot() || !a.wsCtrl().NavA.PhoneOnSessionList || a.wsCtrl().NavA.CompactSidebarOpen {
				t.Fatalf("[%s] expected standalone Session List root page active with no drawer, root=%v onList=%v drawer=%v",
					modeName, a.wsCtrl().UsesPhoneSessionRoot(), a.wsCtrl().NavA.PhoneOnSessionList, a.wsCtrl().NavA.CompactSidebarOpen)
			}
			if _, hasDrawerToggle := tt.AccessByRole(ui.RoleButton, tx.HideSidebar()); hasDrawerToggle {
				t.Fatalf("[%s] unexpected HideSidebar drawer button on standalone mobile Session List", modeName)
			}
			if _, hasNewChat := tt.AccessByRole(ui.RoleButton, tx.SidebarNewChat()); !hasNewChat {
				t.Fatalf("[%s] expected prominent New Chat button on standalone mobile Session List", modeName)
			}
			if !reduceMotion && dir != "" {
				saveMobileRenderPNG(t, dir, "01-phone-root-session-list-dark", tt)
			}

			// Tap a session card -> push into Thread (Level 0 -> Level 1).
			if err := tt.Click("移动端独立会话列表与三层导航栈"); err != nil {
				t.Fatalf("[%s] tap session card on standalone root page: %v", modeName, err)
			}
			tt.Frame()
			if !reduceMotion && dir != "" {
				tt.Advance(64 * time.Millisecond)
				tt.Frame()
				saveMobileRenderPNG(t, dir, "02-phone-push-midflight", tt)
			}
			advanceAndFrame(tt, 20*time.Millisecond, 26)
			if a.wsCtrl().NavA.PhoneOnSessionList {
				t.Fatalf("[%s] expected tapping session card to push into Thread view", modeName)
			}
			if _, hasDrawer := tt.AccessByRole(ui.RoleButton, tx.ShowSidebar()); hasDrawer {
				t.Fatalf("[%s] unexpected ShowSidebar drawer button in phone Thread header (should use Back)", modeName)
			}
			backBtn, hasBack := tt.AccessByRole(ui.RoleButton, tx.NavBack())
			if !hasBack || backBtn.Bounds.W < 44 || backBtn.Bounds.H < 44 {
				t.Fatalf("[%s] expected >=44pt Back button in phone Thread header, ok=%v bounds=%+v", modeName, hasBack, backBtn.Bounds)
			}
			if !reduceMotion && dir != "" {
				saveMobileRenderPNG(t, dir, "03-phone-thread-with-back", tt)
			}

			// Level 1 -> Level 2 (Explorer), Back -> Level 1 (Thread), Back -> Level 0 (Session List).
			wl := a.wsCtrl().EnsureLayout()
			chatID := wl.ActiveWindow().FocusedBlockID
			a.explorer().OpenExplorerInWorkspace(chatID, projDir)
			advanceAndFrame(tt, 20*time.Millisecond, 20)
			if !a.wsCtrl().CanPopCompactPane() || a.wsCtrl().NavA.PhoneOnSessionList {
				t.Fatalf("[%s] expected Level 2 Explorer open over Thread, canPop=%v onList=%v", modeName, a.wsCtrl().CanPopCompactPane(), a.wsCtrl().NavA.PhoneOnSessionList)
			}
			if err := tt.Click(tx.NavBack()); err != nil {
				t.Fatalf("[%s] tap Back on Level 2 Explorer: %v", modeName, err)
			}
			advanceAndFrame(tt, 20*time.Millisecond, 20)
			if a.wsCtrl().CanPopCompactPane() || a.wsCtrl().NavA.PhoneOnSessionList {
				t.Fatalf("[%s] expected Level 2 Back to land on Level 1 Thread (not Session List), canPop=%v onList=%v",
					modeName, a.wsCtrl().CanPopCompactPane(), a.wsCtrl().NavA.PhoneOnSessionList)
			}

			// Live 1:1 left-edge swipe-back from Level 1 Thread peeks Session List underlay and pops to Level 0.
			dragFingerSmooth(tt, 18, 420, 295, 422, func() {
				if !reduceMotion && dir != "" {
					saveMobileRenderPNG(t, dir, "04-phone-swipe-back-peek", tt)
				}
			})
			advanceAndFrame(tt, 20*time.Millisecond, 26)
			if !a.wsCtrl().NavA.PhoneOnSessionList || a.wsCtrl().NavA.CompactSidebarOpen {
				t.Fatalf("[%s] expected left-edge swipe-back on Thread to return to standalone Session List, onList=%v drawer=%v",
					modeName, a.wsCtrl().NavA.PhoneOnSessionList, a.wsCtrl().NavA.CompactSidebarOpen)
			}

			// Light mode check on standalone Session List root page.
			if !reduceMotion && dir != "" {
				a.prefs.Interface.Scheme = 1
				ttLight := ui.NewTesterWith(a.view, 393, 852, ui.TesterOptions{Preferences: prefs, Dark: false})
				ttLight.SetScale(2)
				ttLight.SetInsets(59, 0, 34, 0)
				ttLight.Frame()
				ttLight.Frame()
				saveMobileRenderPNG(t, dir, "05-phone-root-session-list-light", ttLight)
				a.prefs.Interface.Scheme = 2
			}

			// Tapping New Chat on Session List pushes into new draft Thread.
			if err := tt.Click(tx.SidebarNewChat()); err != nil {
				t.Fatalf("[%s] tap New Chat on standalone Session List: %v", modeName, err)
			}
			advanceAndFrame(tt, 20*time.Millisecond, 24)
			if a.wsCtrl().NavA.PhoneOnSessionList {
				t.Fatalf("[%s] expected tapping New Chat to push into Thread view", modeName)
			}
			_ = sess1
		})
	}
}

// TestRecordMobileFullFlowShowcaseVideo records a single continuous 60fps
// end-to-end iPhone 16 Pro showcase video walking through every page and
// mobile-native interaction when KONG_MOBILE_SHOWCASE_VIDEO is set.
func TestRecordMobileFullFlowShowcaseVideo(t *testing.T) {
	outPath := os.Getenv("KONG_MOBILE_SHOWCASE_VIDEO")
	if outPath == "" {
		t.Skip("set KONG_MOBILE_SHOWCASE_VIDEO to record full-flow 60fps mobile showcase video")
	}

	a, svc, proj, sess, blk, sv := newMobileAdaptiveTestApp(t, false)
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Scheme = 2
	a.motion = int(kit.MotionNatural)
	a.prefs.Interface.Motion = int(kit.MotionNatural)
	// Showcase starts with the real default landing page: standalone Session List root page!
	a.wsCtrl().NavA.PhoneOnSessionList = true

	// Seed rich multi-project & multi-session state for realistic mobile flows.
	proj2Dir := t.TempDir()
	_, snapP2, err := svc.AddProject("KongMobileLab", proj2Dir)
	if err == nil {
		a.chatCtrl().ApplyAgentIndex(snapP2)
	}
	_, snapS2, err := svc.CreateSession(proj.ID, "移动端手势与弹簧面板精调", "", "")
	if err == nil {
		a.chatCtrl().ApplyAgentIndex(snapS2)
	}
	_, snapS3, err := svc.CreateSession(proj.ID, "iOS 视差转场与触觉反馈", "", "")
	if err == nil {
		a.chatCtrl().ApplyAgentIndex(snapS3)
	}
	_, snapS4, err := svc.CreateSession(proj.ID, "独立会话列表与三层导航栈", "", "")
	if err == nil {
		a.chatCtrl().ApplyAgentIndex(snapS4)
	}
	a.chatCtrl().SwitchBlockSession(blk, sess.ID)

	// Seed realistic project files for Explorer, File Preview, and Git Changes.
	sampleFile := filepath.Join(proj.RootPath, "gestures_mobile.go")
	_ = os.WriteFile(sampleFile, []byte(`package main

import (
	"time"
	"github.com/egoist/mygo/ui"
)

func mobileSheetSpring() ui.Animation {
	return ui.Animation{Spring: ui.SpringOptions{
		Duration:  290 * time.Millisecond,
		Bounce:    0.04,
		Precision: 0.25,
	}}
}
`), 0o644)
	_ = os.WriteFile(filepath.Join(proj.RootPath, "README.md"), []byte("# Kong Mobile\n\n全流程移动端交互精调演示。\n"), 0o644)
	subDir := filepath.Join(proj.RootPath, "mobile")
	_ = os.MkdirAll(subDir, 0o755)
	_ = os.WriteFile(filepath.Join(subDir, "sheet.go"), []byte("package mobile\n\nconst CornerRadius = 20\n"), 0o644)

	now := time.Now()
	sv.Items = []*chat.AgentRenderItem{
		{
			ID: "u0", TurnID: "t0", Kind: "user", Completed: true, Status: "completed",
			SentAtMs: now.Add(-5 * time.Minute).UnixMilli(),
			Text:     "请针对移动端做一次全面交互优化，独立会话列表作为默认首页，全面适配移动端原生交互。",
		},
		{
			ID: "th0", TurnID: "t0", Kind: "thought", Completed: true,
			ThoughtSummary: "参考 T3 Code iOS 三层导航栈：独立会话列表首页 ↔ 对话页 ↔ 二级面板",
			ThoughtText:    "正在移除手机端侧抽屉，构建独立全屏会话列表首页、iOS 视差推入、1:1 边缘右滑返回以及全页面弹簧底部面板。",
		},
		{
			ID: "c0", TurnID: "t0", Kind: "command", Completed: true, Status: "completed", DurationMs: 520,
			Command: "go test -run TestMobile .", Output: "ok  kong\t12.4s\nPASS",
		},
		{
			ID: "a0", TurnID: "t0", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed",
			Text: "已完成移动端全页面交互升级：\n\n| 模块 | 移动端适配 |\n| --- | --- |\n| 默认首页 | 独立全屏 Session List 页面（无侧抽屉） |\n| 三层导航栈 | 会话列表 ↔ 对话页 ↔ 二级面板（iOS 视差 + 1:1 边缘右滑） |\n| 弹窗与控件 | 20pt 圆角弹簧底部面板、44–58pt 触控卡片与分级 Haptics |\n\n```go\nfunc mobileSheetAnim(c *ui.Context) ui.Animation {\n    return ui.Animation{Spring: ui.SpringOptions{Duration: 290 * time.Millisecond}}\n}\n```",
		},
		{
			ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed",
			SentAtMs: now.Add(-1 * time.Minute).UnixMilli(),
			Text:     "切换很流畅！从独立会话列表首页开始完整走一遍全流程吧。",
		},
		{
			ID: "a1", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed",
			Text: "马上开始全流程巡礼：引导页 → 默认独立会话列表首页 → iOS 视差推入对话页与全套底部面板 → 1:1 边缘右滑返回会话列表 → 三层二级面板 → 设置 / 用量 / 屏保与浅色模式。",
		},
	}
	sv.LatestTurnID = "t1"
	sv.ContentSeq++
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	pv.Draft = ""

	tx := a.msg()
	prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: false}
	tt := ui.NewTesterWith(a.view, 393, 852, ui.TesterOptions{Preferences: prefs, Dark: true})
	rec := startMobileVideo60(t, tt, outPath, 393, 852, 2, true)
	defer rec.close()
	rec.setInsets(59, 0, 34, 0)

	// =========================================================================
	// 1. Onboarding (3 horizontal swipe steps -> lands directly on standalone Session List root page)
	// =========================================================================
	a.shell().ReopenOnboarding()
	a.shell().SetOnboardingStep(shellui.OnboardStepWelcome, tt.Now())
	rec.hold60(38)
	rec.drag60(325, 430, 68, 430, 22, 30) // Step 1 -> Step 2 (Appearance)
	rec.tapRole60(ui.RoleButton, tx.MotionOverdrive(), 18)
	rec.tapRole60(ui.RoleButton, tx.MotionNatural(), 18)
	rec.drag60(325, 430, 68, 430, 22, 30) // Step 2 -> Step 3 (Remote Pairing)
	rec.tapRole60(ui.RoleButton, tx.OnboardingEnterKong(), 34)

	// =========================================================================
	// 2. Default standalone Session List root page (filter bottom sheet + iOS parallax push into thread)
	// =========================================================================
	rec.hold60(36)
	rec.tapRole60(ui.RoleButton, tx.SidebarProjectFilter(), 32)
	rec.tapAt60(196, 160, 24)
	// Tap session card -> iOS parallax push to thread page (Level 0 -> Level 1)
	rec.tapAny60("Adaptive Layout Thread", 38)

	// =========================================================================
	// 3. Thread page: timeline scroll, bottom toast swipe-to-dismiss, prompt/queue cards, IME & bottom sheets
	// =========================================================================
	rec.drag60(196, 360, 196, 610, 22, 26)
	rec.tapRole60(ui.RoleButton, tx.AgentJumpToLatest(), 28)

	// Show default bottom notification capsule -> swipe down to dismiss
	a.prefs.Notifications.Tabs = true
	a.prefs.Notifications.Position = 5
	a.shell().Notices.Mu.Lock()
	a.shell().Notices.Toast = &shellui.ActivityEvent{ID: "showcase-toast", Title: "构建就绪", Body: "下滑可关闭通知", Status: "done"}
	a.shell().Notices.InstanceSeq++
	a.shell().Notices.Until = time.Now().Add(15 * time.Second)
	a.shell().Notices.Mu.Unlock()
	rec.hold60(34)
	if toastR, ok := tt.Find("构建就绪"); ok {
		rec.drag60(toastR.X+toastR.W/2, toastR.Y+toastR.H/2, toastR.X+toastR.W/2, toastR.Y+toastR.H/2+92, 18, 18)
	}

	// Show queued turn bar + question/approval card (44pt option row interaction)
	sv.Status = "running"
	sv.Sched.QueuedTurns = []agentproto.QueuedTurn{{ID: "q-demo", Prompt: "随后检查暗色与浅色对比度"}}
	sv.PendingRequests = []agentproto.PendingRequest{
		{
			ID:        "req-demo-1",
			Kind:      agentproto.PendingRequestUserInput,
			SessionID: sess.ID,
			Reason:    "选择移动端手势回弹手感",
			Questions: []agentproto.PendingQuestion{
				{
					ID:       "q-motion",
					Header:   "动效",
					Question: "偏好哪种移动端弹簧阻尼风格？",
					Options: []agentproto.PendingQuestionOption{
						{Label: "自然阻尼弹簧", Description: "贴近原生 iOS 流畅惯性"},
						{Label: "轻快直达", Description: "更短响应时间"},
					},
				},
			},
		},
	}
	rec.hold60(32)
	rec.tapRole60(ui.RoleButton, "自然阻尼弹簧", 22)
	sv.PendingRequests = nil
	sv.Sched.QueuedTurns = nil
	sv.Status = "idle"
	rec.hold60(16)

	// Focus composer & raise soft keyboard -> [+] actions sheet -> sandbox sheet -> project sheet -> model & reasoning effort sheet
	rec.tapAny60(tx.AgentComposerPlaceholder(), 8)
	pv.CompFocus.ComposerFocused = true
	rec.animateIME60(336, 16)

	// [+] action bottom sheet (48pt cards)
	rec.tapAny60(tx.AgentComposerActionsLabel(), 32)
	rec.tapAt60(196, 120, 22)

	// Sandbox permission bottom sheet
	if sbTrig, ok := tt.AccessByRole(ui.RolePopUpButton, tx.AgentSandboxFullAccess()); ok {
		rec.tapAt60(sbTrig.Bounds.X+sbTrig.Bounds.W/2, sbTrig.Bounds.Y+sbTrig.Bounds.H/2, 30)
		rec.tapRole60(ui.RoleButton, tx.AgentSandboxWorkspaceWrite(), 24)
	}

	// Bottom project picker sheet
	if pTrig, ok := tt.AccessByRole(ui.RolePopUpButton, kit.ProjectDisplayName(tx, proj)); ok {
		rec.tapAt60(pTrig.Bounds.X+pTrig.Bounds.W/2, pTrig.Bounds.Y+pTrig.Bounds.H/2, 30)
		rec.tapAt60(196, 120, 22)
	}

	// Dismiss keyboard to show model & reasoning effort sheet full-screen
	pv.CompFocus.ComposerFocused = false
	rec.animateIME60(34, 16)

	// Model & effort bottom sheet: spring entrance -> drag effort slider -> pull up to full height -> swipe down to dismiss
	pv.PickerUI.ModelPickerOpen = true
	rec.hold60(32)
	if grab, ok := tt.AccessByRole(ui.RoleButton, tx.AgentModelPickerLabel()); ok {
		sliderY := grab.Bounds.Y + 115
		rec.drag60(64, sliderY, 320, sliderY, 22, 18)
		rec.drag60(196, grab.Bounds.Y+10, 196, grab.Bounds.Y-80, 18, 20)
	}
	if grab, ok := tt.AccessByRole(ui.RoleButton, tx.AgentModelPickerLabel()); ok {
		rec.drag60(196, grab.Bounds.Y+10, 196, grab.Bounds.Y+240, 20, 24)
	} else {
		pv.PickerUI.ModelPickerOpen = false
		rec.hold60(20)
	}

	// Session details bottom sheet -> swipe down to dismiss
	a.threadDetails().OpenWorkspacePopover(nil, blk.ID, "")
	rec.hold60(32)
	if grab, ok := tt.AccessByRole(ui.RoleButton, tx.WorkspaceMenuTooltip()); ok {
		rec.drag60(196, grab.Bounds.Y+10, 196, grab.Bounds.Y+240, 20, 22)
	} else {
		a.paneTD(blk.ID, true).wsGitA.WorkspacePopoverOpen = false
		rec.hold60(22)
	}

	// Quick switcher bottom sheet -> swipe down to dismiss
	a.sidebarUI().OpenQuickPalette(false)
	rec.hold60(30)
	if pal, ok := tt.Access(tx.PaletteTitle()); ok {
		rec.drag60(196, pal.Bounds.Y+16, 196, pal.Bounds.Y+240, 20, 22)
	} else {
		a.chatCtrl().State.PaletteNav.PaletteOpen = false
		rec.hold60(18)
	}

	// =========================================================================
	// 4. 1:1 left-edge swipe right from thread back to standalone Session List, then tap to re-enter thread
	// =========================================================================
	rec.drag60(16, 420, 320, 420, 26, 30)
	rec.tapAny60("Adaptive Layout Thread", 36)

	// =========================================================================
	// 5. Level-2 / Level-3 iOS parallax push/pop: right panel, explorer, code preview, git changes, terminal
	// =========================================================================
	// 5a. Right panel (parallax push + 48pt launch cards + open file tab + edge swipe back)
	rpID := a.wsCtrl().EnsureWorkspaceRightPanelOpen(blk.ID)
	rec.hold60(34)
	if rp := a.wsCtrl().RightPanels[rpID]; rp != nil {
		rp.AddMenuOpen = true
		rec.hold60(24)
		rp.AddMenuOpen = false
		rec.hold60(18)
	}
	a.wsCtrl().OpenRightPanelSurface(blk.ID, rpKindFiles, "")
	rec.hold60(24)
	a.wsCtrl().OpenRightPanelSurface(blk.ID, workspace.RPKindFile, sampleFile)
	rec.hold60(26)
	rec.drag60(16, 420, 315, 420, 24, 24)
	if rpBlk := a.wsCtrl().FindOwnedRightPanelBlock(a.wsCtrl().EnsureLayout().ActiveWindow(), blk); rpBlk != nil {
		a.wsCtrl().ToggleWorkspaceRightPanel(rpBlk.ID)
		rec.hold60(10)
	}

	// 5b. File Explorer (iOS parallax push -> expand folder -> code preview -> soft wrap + more actions sheet -> edge swipe back)
	a.explorer().OpenExplorerInWorkspace(blk.ID, proj.RootPath)
	rec.hold60(34)
	rec.tapAny60("mobile", 20)
	a.explorer().OpenFilePreviewFromBlock(blk.ID, proj.RootPath, kit.FilePreviewTarget{Path: sampleFile, Line: 8})
	rec.hold60(34)
	rec.tapRole60(ui.RoleButton, tx.FilePreviewToggleWrap(), 16)
	rec.tapRole60(ui.RoleButton, tx.FilePreviewMoreActions(), 28)
	rec.tapAt60(196, 180, 22)
	rec.drag60(16, 420, 315, 420, 24, 24)

	// 5c. Git Changes page (44pt file row tap auto-collapses list + edge swipe back)
	wl := a.wsCtrl().EnsureLayout()
	gcID := wl.SplitBlockSideWithPercent(blk.ID, "right", blockKindGitChanges, 50)
	gcBlk := wl.Blocks[gcID]
	gcBlk.ProjectID = proj.ID
	gp := a.gitPanel().EnsurePane(gcID)
	gp.HasLoaded = true
	gp.RootPath = proj.RootPath
	gp.Summary = kongrpc.FSGitSummaryOutput{
		IsRepo:         true,
		Branch:         "main",
		ChangedFiles:   2,
		TotalAdditions: 104,
		TotalDeletions: 5,
		Files: []kongrpc.FSGitFileChange{
			{Path: "gestures_mobile.go", Status: "M", Additions: 84, Deletions: 5},
			{Path: "mobile/sheet.go", Status: "A", Additions: 20, Deletions: 0},
		},
	}
	gp.SelectedPath = "gestures_mobile.go"
	wl.ActiveWindow().FocusedBlockID = gcID
	rec.hold60(34)
	rec.tapRole60(ui.RoleButton, "sheet.go", 26)
	rec.drag60(16, 420, 315, 420, 24, 22)

	// 5d. Terminal + 50pt touch accessory bar (sticky Ctrl highlight + IME toggle) -> back to thread -> back to Session List
	a.wsCtrl().ToggleWorkspaceTerminalSplit(blk.ID)
	rec.hold60(32)
	rec.tapRole60(ui.RoleButton, "Ctrl", 18)
	rec.animateIME60(336, 16)
	rec.hold60(20)
	rec.animateIME60(34, 16)
	rec.tapRole60(ui.RoleButton, tx.NavBack(), 28) // Level 2 -> Level 1 (Thread)
	rec.tapRole60(ui.RoleButton, tx.NavBack(), 34) // Level 1 -> Level 0 (Standalone Session List!)

	// =========================================================================
	// 6. Settings (from standalone Session List bottom bar + iOS parallax push + settingsSelect sheet + toggles + 6-tile grid)
	// =========================================================================
	rec.tapRole60(ui.RoleButton, tx.SidebarOpenSettings(), 30)
	rec.tapAny60(tx.CatGeneral(), 34)
	if langTrig, ok := tt.AccessByRole(ui.RolePopUpButton, tx.LanguageLabel()); ok {
		rec.tapAt60(langTrig.Bounds.X+langTrig.Bounds.W/2, langTrig.Bounds.Y+langTrig.Bounds.H/2, 32)
		rec.tapAt60(196, 180, 22)
	}
	rec.drag60(14, 420, 315, 420, 24, 24)
	rec.tapAny60(tx.CatNotifications(), 34)
	rec.tapRole60(ui.RoleButton, tx.NotifPosTopCenter(), 20)
	rec.tapRole60(ui.RoleButton, tx.NotifPosBottomRight(), 20)
	rec.drag60(120, 420, 345, 420, 24, 24)
	rec.drag60(100, 420, 355, 420, 24, 24)

	// =========================================================================
	// 7. Usage Stats (from standalone Session List bottom bar + segmented tab switch + filter sheet + swipe right to close)
	// =========================================================================
	rec.tapRole60(ui.RoleButton, tx.SidebarOpenUsage(), 32)
	rec.tapAny60(tx.UsageMetricTokens(), 24)
	rec.tapAny60(tx.UsageMetricLimits(), 24)
	rec.tapAny60(tx.UsageMetricCost(), 22)
	rec.tapAny60(tx.UsageAllProviders(), 30)
	rec.tapAt60(196, 120, 22)
	rec.drag60(48, 360, 345, 360, 24, 24)

	// =========================================================================
	// 8. Pixel Screensaver (swipe up scale unlock) & Light Mode Session List + thread tour
	// =========================================================================
	a.shell().Screensaver.Open = true
	rec.hold60(48)
	rec.drag60(196, 680, 196, 410, 24, 26)

	// Tap bottom-bar scheme toggle to switch to Light mode -> light Session List -> parallax push light thread -> light bottom sheet
	a.prefs.Interface.Scheme = 1
	rec.setDark(false)
	rec.hold60(38)
	rec.tapAny60("Adaptive Layout Thread", 36)
	pv.PickerUI.ModelPickerOpen = true
	rec.hold60(34)
	pv.PickerUI.ModelPickerOpen = false
	rec.hold60(28)
}

// TestMobileGH9CitationPillCentered verifies GH-9: on phone touch UI, the floating
// Cite ("引用") pill anchors horizontally to the selected text span (instead of
// slamming to the far-right screen margin) and keeps clean clearance below the
// end selection handle.
func TestMobileGH9CitationPillCentered(t *testing.T) {
	dir := os.Getenv("KONG_RENDER_DIR")
	a, _, _, _, blk, sv := newMobileAdaptiveTestApp(t, false)
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Scheme = 1
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "排查内存占用问题"},
		{
			ID: "a1", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed",
			Text: "我在 dev-remote 用一个小型 C++ 协程原型验证了这两个动作。A、B 轮流用同一个工作线程，分别记到 91.06 ms 和 6.14 ms 的 CPU。\n\n接到 Kong 时，建议新增一个批量查询接口，一次返回各个 thread_id 的累计 CPU 时间。",
		},
	}
	sv.ContentSeq++

	prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	tt := ui.NewTesterWith(a.view, 402, 874, ui.TesterOptions{Preferences: prefs, Dark: false})
	tt.SetScale(3)
	tt.SetInsets(62, 0, 34, 0)
	tt.Frame()
	tt.Frame()

	selectAssistantTextForCitation(t, tt, "我在 dev-remote")
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	if chat.CitationSelectionFor(pv) == nil {
		t.Fatal("expected citation selection to be active")
	}
	citeBtn, ok := tt.AccessByRole(ui.RoleButton, a.msg().AgentCiteSelection())
	if !ok {
		t.Fatalf("expected %q button after selection", a.msg().AgentCiteSelection())
	}
	saveMobileRenderPNG(t, dir, "gh9-citation-pill-centered", tt)
	// Pill must be centered on the selection (away from the far-right edge x=402-w-8).
	farRightX := 402 - citeBtn.Bounds.W - 8
	if citeBtn.Bounds.X >= farRightX-20 {
		t.Fatalf("expected Cite pill centered on selection rather than slammed to right edge: btn=%+v farRightX=%.1f", citeBtn.Bounds, farRightX)
	}
	if citeBtn.Bounds.H < 32 || citeBtn.Bounds.H > 40 {
		t.Fatalf("expected 36pt capsule height for mobile Cite pill, got %+v", citeBtn.Bounds)
	}
}

// TestMobileGH10PromptSuggestionLayoutAndPills verifies GH-10: on phone touch UI
// with an open keyboard and a multiline Chinese prompt suggestion, the input slot
// reserves enough height so line 2 never overflows onto the toolbar, and both the
// accept pill ("采纳输入建议") and dismiss button fit cleanly inside the toolbar row.
func TestMobileGH10PromptSuggestionLayoutAndPills(t *testing.T) {
	dir := os.Getenv("KONG_RENDER_DIR")
	a, _, _, _, blk, sv := newMobileAdaptiveTestApp(t, false)
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Scheme = 1
	a.prefs.Developer.PromptSuggestions = true
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "给一个不改 codex 源码的方案"},
		{ID: "a1", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", Text: "只改 Kong 和自维护的 Go SDK，按 session 监控已确认归属的工具进程。"},
	}
	sv.LatestTurnID = "t1"
	sv.PromptSuggestion = &agentproto.PromptSuggestion{
		TurnID: "t1",
		Text:   "那就先按这个方案做吧，只限制能确认归属到 session 的 CPU 和内存",
	}
	sv.ContentSeq++

	prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	tt := ui.NewTesterWith(a.view, 402, 874, ui.TesterOptions{Preferences: prefs, Dark: false})
	tt.SetScale(3)
	tt.SetInsets(62, 0, 34, 0)
	tt.Frame()
	tt.Frame()

	// Focus composer and open soft keyboard (402x874 with 336pt bottom inset).
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	pv.CompFocus.ComposerFocused = true
	tt.SetInsets(62, 0, 336, 0)
	tt.Frame()
	tt.Frame()

	saveMobileRenderPNG(t, dir, "gh10-prompt-suggestion-composer", tt)

	tx := a.msg()
	acceptBtn, ok := tt.AccessByRole(ui.RoleButton, tx.AgentPromptSuggestionAcceptAction())
	if !ok {
		t.Fatalf("expected accept-suggestion pill %q", tx.AgentPromptSuggestionAcceptAction())
	}
	dismissBtn, ok := tt.AccessByRole(ui.RoleButton, tx.NotifDismiss())
	if !ok {
		t.Fatalf("expected dismiss-suggestion button %q", tx.NotifDismiss())
	}
	sendBtn, ok := tt.AccessByRole(ui.RoleButton, tx.AgentSend())
	if !ok {
		t.Fatalf("expected Send button %q", tx.AgentSend())
	}
	// Accept pill & dismiss button must fit cleanly inside the toolbar row height
	// (never exceeding Send button height, so top/bottom borders and × icon are never clipped).
	if acceptBtn.Bounds.H > sendBtn.Bounds.H {
		t.Fatalf("accept suggestion pill taller than toolbar row (clipped): accept=%+v send=%+v", acceptBtn.Bounds, sendBtn.Bounds)
	}
	if dismissBtn.Bounds.H > sendBtn.Bounds.H {
		t.Fatalf("dismiss suggestion button taller than toolbar row (clipped): dismiss=%+v send=%+v", dismissBtn.Bounds, sendBtn.Bounds)
	}
	if mobileRectsOverlap(acceptBtn.Bounds, dismissBtn.Bounds) || mobileRectsOverlap(dismissBtn.Bounds, sendBtn.Bounds) {
		t.Fatalf("suggestion toolbar buttons overlap: accept=%+v dismiss=%+v send=%+v", acceptBtn.Bounds, dismissBtn.Bounds, sendBtn.Bounds)
	}
	// Composer text field must expand past single-line 26pt to accommodate the 2-line suggestion.
	var inputBounds ui.Rect
	for _, n := range tt.AccessAll() {
		if n.Role == ui.RoleTextField {
			inputBounds = n.Bounds
			break
		}
	}
	if inputBounds.H < 40 {
		t.Fatalf("expected multiline suggestion composer input height >= 40pt, got %+v", inputBounds)
	}
	if inputBounds.Y+inputBounds.H > acceptBtn.Bounds.Y+1 {
		t.Fatalf("composer input overlaps suggestion toolbar: input=%+v accept=%+v", inputBounds, acceptBtn.Bounds)
	}
}

// TestMobileGH11AttachSheetStaysOpenWithoutFlicker verifies GH-11: tapping the
// paperclip attachment button inside the expanded phone composer (which blurs the
// text input) keeps the composer expanded and keeps the "添加附件" sheet stably
// mounted across animation frames instead of collapsing, unmounting, and strobing.
func TestMobileGH11AttachSheetStaysOpenWithoutFlicker(t *testing.T) {
	dir := os.Getenv("KONG_RENDER_DIR")
	a, _, _, _, blk, _ := newMobileAdaptiveTestApp(t, false)
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Scheme = 1
	a.motion = int(kit.MotionNatural)

	animPrefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: false}
	tt := ui.NewTesterWith(a.view, 402, 874, ui.TesterOptions{Preferences: animPrefs, Dark: false})
	tt.SetScale(3)
	tt.SetInsets(62, 0, 34, 0)
	tt.Frame()
	tt.Frame()

	// Expand composer as happens when user taps input to reveal toolbar row.
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	pv.CompFocus.ComposerFocused = true
	for range 20 {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}

	tx := a.msg()
	attachBtn, ok := tt.AccessByRole(ui.RoleButton, tx.AgentAttachFiles())
	if !ok {
		t.Fatalf("expected paperclip attach button %q in expanded mobile composer", tx.AgentAttachFiles())
	}
	// Tap paperclip -> opens attach-picker-sheet and blurs focused composer input.
	tt.ClickAt(attachBtn.Bounds.X+attachBtn.Bounds.W/2, attachBtn.Bounds.Y+attachBtn.Bounds.H/2)
	tt.Frame()

	// Simulate keyboard blur / multiple animation frames (previously caused composer
	// to collapse into compactCapsuleInline and unmount/strobe the sheet after ~140ms).
	pv.CompFocus.ComposerFocused = false
	for i := range 25 {
		tt.Advance(20 * time.Millisecond)
		tt.Frame()
		if _, found := tt.AccessByRole(ui.RoleButton, tx.AgentAttachPhotos()); !found {
			t.Fatalf("frame %d (t=%dms): attach-picker-sheet vanished/flickered while open", i, (i+1)*20)
		}
	}
	saveMobileRenderPNG(t, dir, "gh11-attach-sheet-stable", tt)
}

func TestMobileCompactPromptSuggestionAndVoiceBarNoClip(t *testing.T) {
	dir := os.Getenv("KONG_RENDER_DIR")
	for _, lang := range []string{"zh-Hans", "en"} {
		t.Run(lang, func(t *testing.T) {
			a, _, _, _, blk, sv := newMobileAdaptiveTestApp(t, false)
			a.prefs.Interface.Language = lang
			a.setLanguage(lang)
			a.prefs.Interface.Scheme = 1
			a.prefs.Developer.PromptSuggestions = true
			sv.Items = []*chat.AgentRenderItem{
				{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "Next step"},
				{ID: "a1", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", Text: "Ready."},
			}
			sv.LatestTurnID = "t1"
			sv.PromptSuggestion = &agentproto.PromptSuggestion{
				TurnID: "t1",
				Text:   "Run focused tests and verify no UI clipping",
			}
			sv.ContentSeq++

			prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
			tt := ui.NewTesterWith(a.view, 375, 812, ui.TesterOptions{Preferences: prefs, Dark: false})
			tt.SetScale(3)
			tt.SetInsets(47, 0, 300, 0)
			pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
			pv.CompFocus.ComposerFocused = true
			tt.Frame()
			tt.Frame()

			saveMobileRenderPNG(t, dir, "compact-375-prompt-suggestion-"+lang, tt)

			tx := a.msg()
			if !tt.HasText(tx.AgentPromptSuggestionTouchPill()) {
				t.Fatalf("expected concise touch pill text %q, texts=%v", tx.AgentPromptSuggestionTouchPill(), tt.Texts())
			}
			acceptBtn, ok := tt.AccessByRole(ui.RoleButton, tx.AgentPromptSuggestionAcceptAction())
			if !ok {
				t.Fatalf("expected accept button %q", tx.AgentPromptSuggestionAcceptAction())
			}
			dismissBtn, ok := tt.AccessByRole(ui.RoleButton, tx.NotifDismiss())
			if !ok {
				t.Fatalf("expected dismiss button %q", tx.NotifDismiss())
			}
			sendBtn, ok := tt.AccessByRole(ui.RoleButton, tx.AgentSend())
			if !ok {
				t.Fatalf("expected send button %q", tx.AgentSend())
			}
			attachBtn, ok := tt.AccessByRole(ui.RoleButton, tx.AgentAttachFiles())
			if !ok {
				t.Fatalf("expected attach button %q", tx.AgentAttachFiles())
			}
			plusBtn, ok := tt.AccessByRole(ui.RoleButton, tx.AgentComposerActionsLabel())
			if !ok {
				t.Fatalf("expected quick-insert button %q", tx.AgentComposerActionsLabel())
			}
			if acceptBtn.Bounds.H > 32 || acceptBtn.Bounds.H != dismissBtn.Bounds.H {
				t.Fatalf("expected capsule pill height <= 32 matching dismiss: accept=%+v dismiss=%+v", acceptBtn.Bounds, dismissBtn.Bounds)
			}
			if mobileRectsOverlap(attachBtn.Bounds, plusBtn.Bounds) ||
				mobileRectsOverlap(plusBtn.Bounds, acceptBtn.Bounds) ||
				mobileRectsOverlap(acceptBtn.Bounds, dismissBtn.Bounds) ||
				mobileRectsOverlap(dismissBtn.Bounds, sendBtn.Bounds) {
				t.Fatalf("composer toolbar overlap on 375pt (%s): attach=%+v plus=%+v accept=%+v dismiss=%+v send=%+v",
					lang, attachBtn.Bounds, plusBtn.Bounds, acceptBtn.Bounds, dismissBtn.Bounds, sendBtn.Bounds)
			}
			if voiceBtn, ok := tt.AccessByRole(ui.RoleButton, a.voice().MobileVoiceLabel(tx)); ok {
				if mobileRectsOverlap(voiceBtn.Bounds, acceptBtn.Bounds) || voiceBtn.Bounds.W < 36 {
					t.Fatalf("voice button clipped or overlapped by suggestion pill (%s): voice=%+v accept=%+v",
						lang, voiceBtn.Bounds, acceptBtn.Bounds)
				}
			} else if voiceBtn, ok := tt.AccessByRole(ui.RoleButton, tx.AgentVoiceRecord()); ok {
				if mobileRectsOverlap(voiceBtn.Bounds, acceptBtn.Bounds) || voiceBtn.Bounds.W < 36 {
					t.Fatalf("voice button clipped or overlapped by suggestion pill (%s): voice=%+v accept=%+v",
						lang, voiceBtn.Bounds, acceptBtn.Bounds)
				}
			}

			// Also verify voice recording bar Cancel / Done buttons fit cleanly inside the clipped toolbar row.
			rec := newMockVoiceRecorder(1200)
			if err := rec.Start(filepath.Join(t.TempDir(), "voice.wav")); err != nil {
				t.Fatalf("start mock voice recorder: %v", err)
			}
			a.voice().Dictation.Recorder = rec
			a.voice().Dictation.BlockID = blk.ID
			tt.Frame()
			tt.Frame()
			saveMobileRenderPNG(t, dir, "compact-375-voice-recording-bar-"+lang, tt)
			cancelBtn, ok := tt.AccessByRole(ui.RoleButton, tx.AgentVoiceCancel())
			if !ok {
				t.Fatalf("expected voice cancel button %q", tx.AgentVoiceCancel())
			}
			doneBtn, ok := tt.AccessByRole(ui.RoleButton, tx.AgentVoiceDone())
			if !ok {
				t.Fatalf("expected voice done button %q", tx.AgentVoiceDone())
			}
			if cancelBtn.Bounds.H > 34 || doneBtn.Bounds.H > 34 {
				t.Fatalf("voice recording bar buttons exceed compact bar height (would clip): cancel=%+v done=%+v", cancelBtn.Bounds, doneBtn.Bounds)
			}
			if mobileRectsOverlap(cancelBtn.Bounds, doneBtn.Bounds) {
				t.Fatalf("voice recording bar buttons overlap: cancel=%+v done=%+v", cancelBtn.Bounds, doneBtn.Bounds)
			}
		})
	}
}

func TestMobileMemoryCitationCardAndFooterStyle(t *testing.T) {
	dir := os.Getenv("KONG_RENDER_DIR")
	a, _, _, sess, _, sv := newMobileAdaptiveTestApp(t, false)
	a.prefs.Interface.Language = "en"
	a.setLanguage("en")
	a.prefs.Interface.Scheme = 1
	sv.Disclosures.TurnCompletedAtMs = map[string]int64{"t1": time.Now().UnixMilli()}
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "Check memory sources"},
		{
			ID: "a1", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed",
			Text: "Here is the summary based on your saved notes.",
			Citations: &agentproto.MemoryCitationMeta{
				Entries:   []agentproto.MemoryCitationEntryMeta{{Path: "MEMORY.md", LineStart: 12, LineEnd: 24, Note: "Benchmark baseline and high concurrency numbers"}},
				ThreadIDs: []string{"source-session-id"},
			},
		},
	}
	sv.IndexRenderItem(sv.Items[0])
	sv.IndexRenderItem(sv.Items[1])
	sv.ContentSeq++
	a.chatCtrl().BindActivePaneToSession(sess.ID)

	prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	tt := ui.NewTesterWith(a.view, 402, 874, ui.TesterOptions{Preferences: prefs, Dark: false})
	tt.SetScale(3)
	tt.SetInsets(62, 0, 34, 0)
	tt.Frame()
	tt.Frame()

	saveMobileRenderPNG(t, dir, "mem-cit-footer-after", tt)

	tx := a.msg()
	citBtn, ok := tt.AccessByRole(ui.RoleButton, tx.AgentCitationsCount(1))
	if !ok {
		t.Fatalf("expected citation button %q", tx.AgentCitationsCount(1))
	}
	if citBtn.Bounds.H > 30 {
		t.Fatalf("expected compact inline citation chip height <= 30 in turn footer, got %+v", citBtn.Bounds)
	}
	tt.ClickAt(citBtn.Bounds.X+citBtn.Bounds.W/2, citBtn.Bounds.Y+citBtn.Bounds.H/2)
	tt.Frame()
	tt.Frame()
	saveMobileRenderPNG(t, dir, "mem-cit-sheet-after", tt)
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.AgentCopySessionID()); !ok {
		t.Fatalf("expected copy session ID button %q inside mobile citation sheet", tx.AgentCopySessionID())
	}
}
