package main

import (
	chat "kong/internal/ui/chat"
	"image/png"
	"kong/internal/agentproto"
	shellui "kong/internal/ui/shell"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
)

func savePillSnap(t *testing.T, tt *testpreview.Tester, name string) {
	t.Helper()
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}

func assertSettledZeroDiff(t *testing.T, tt *testpreview.Tester, wait time.Duration, label string) {
	t.Helper()
	tt.Frame()
	if wait > 0 {
		tt.Advance(wait)
	}
	tt.Frame()
	img0 := tt.Image()
	tt.Advance(100 * time.Millisecond)
	tt.Frame()
	if diff := imageDiffCount(img0, tt.Image()); diff != 0 {
		t.Fatalf("%s did not settle to zero pixel diff (diff=%d)", label, diff)
	}
}

func bindStaticSessionForPillTest(t *testing.T, a *app) {
	t.Helper()
	h := newAgentTestHarness(t, nil)
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("Pill-Repo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Settled Session", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Text: "Ping"},
		{ID: "a1", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", Text: "Pong"},
	}
	sv.ContentSeq++
	a.chatCtrl().BindActivePaneToSession(sess.ID)
}

func TestPillUpdateWorkflowGeometryAndMotion(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Notifications.Position = 4 // BottomCenter
	a.prefs.Notifications.Sounds = false
	a.prefs.Notifications.System = false

	bindStaticSessionForPillTest(t, a)
	tt := newTester(t, a)
	tt.SetSize(960, 620)
	tt.SetDark(false)
	tt.SetVibrancy(false)
	tt.Frame()

	// Stage 1: Working (8-spoke radial spinner, 40pt capsule, animates across frames).
	a.shell().HandleActivity(shellui.ActivityEvent{
		ID:      "pill-wf",
		Title:   a.msg().PillDemoChecking(),
		Status:  "working",
		Persist: true,
	})
	tt.Advance(220 * time.Millisecond)
	tt.Frame()
	if !tt.HasText(a.msg().PillDemoChecking()) {
		t.Fatal("expected checking title in pill toast")
	}
	chkRect, ok := tt.Find(a.msg().PillDemoChecking())
	if !ok || chkRect.W <= 0 || chkRect.H <= 0 {
		t.Fatalf("expected checking title bounds, got ok=%v rect=%+v", ok, chkRect)
	}
	sp0 := tt.Image()
	tt.Advance(80 * time.Millisecond)
	tt.Frame()
	if diff := imageDiffCount(sp0, tt.Image()); diff == 0 {
		t.Fatal("expected radial spinner to animate while working")
	}
	savePillSnap(t, tt, "pill-workflow-01-checking-light.png")

	// Stage 2: Morph same ID -> Available (spring resize + PillSwap + action pill + close button).
	downloadClicked := false
	a.shell().HandleActivity(shellui.ActivityEvent{
		ID:               "pill-wf",
		Title:            a.msg().PillDemoAvailable(),
		Status:           "available",
		ActionLabel:      a.msg().PillDemoDownload(),
		KeepOpenOnAction: true,
		OnAction:         func() { downloadClicked = true },
		Persist:          true,
	})
	tt.Frame()
	av0 := tt.Image()
	tt.Advance(60 * time.Millisecond)
	tt.Frame()
	if diff := imageDiffCount(av0, tt.Image()); diff == 0 {
		t.Fatal("expected width spring and PillSwap transition when morphing to available")
	}
	assertSettledZeroDiff(t, tt, 360*time.Millisecond, "available pill")

	actRect, ok := tt.Find(a.msg().PillDemoDownload())
	if !ok {
		t.Fatalf("expected action pill %q", a.msg().PillDemoDownload())
	}
	clsRect, ok := tt.Find(a.msg().NotifDismiss())
	if !ok {
		t.Fatalf("expected close control %q", a.msg().NotifDismiss())
	}
	if math.Abs(float64(clsRect.W-kit.PillCloseSize)) > 0.6 || math.Abs(float64(clsRect.H-kit.PillCloseSize)) > 0.6 {
		t.Fatalf("expected 24x24 close circle, got %.2fx%.2f", clsRect.W, clsRect.H)
	}
	if math.Abs(float64(actRect.H-kit.PillControlHeight)) > 0.6 {
		t.Fatalf("expected 24pt action pill height, got %.2f", actRect.H)
	}
	gapPx := clsRect.X - (actRect.X + actRect.W)
	wantGap := kit.PillGap + kit.PillCloseJoinMargin
	if math.Abs(float64(gapPx-wantGap)) > 0.8 {
		t.Fatalf("expected joined control gap %.1fpt, got %.2fpt", wantGap, gapPx)
	}
	actCy := actRect.Y + actRect.H/2
	clsCy := clsRect.Y + clsRect.H/2
	if math.Abs(float64(actCy-clsCy)) > 0.8 {
		t.Fatalf("expected action & close vertically centered, actionY=%.2f closeY=%.2f", actCy, clsCy)
	}
	savePillSnap(t, tt, "pill-workflow-02-available-light.png")

	// Verify 0.94 press feedback on Download pill before activating click.
	cx, cy := actRect.X+actRect.W/2, actRect.Y+actRect.H/2
	idleAct := tt.Image()
	tt.Press(cx, cy)
	tt.Advance(60 * time.Millisecond)
	tt.Frame()
	if diff := imageDiffCount(idleAct, tt.Image()); diff == 0 {
		t.Fatal("expected press scale/tint visual feedback on pill action control")
	}
	tt.Release(cx, cy)
	tt.Advance(180 * time.Millisecond)
	tt.Frame()
	if !downloadClicked {
		t.Fatal("expected Download pill OnAction to fire on click")
	}

	// Stage 3: Progress ring + rolling PillNumber digits (0 -> 48 -> 100).
	pct := 0.0
	a.shell().HandleActivity(shellui.ActivityEvent{
		ID:       "pill-wf",
		Title:    a.msg().PillDemoDownloading(),
		Status:   "progress",
		Progress: &pct,
		Persist:  true,
	})
	tt.Advance(80 * time.Millisecond)
	tt.Frame()
	pct = 48.0
	a.shell().HandleActivity(shellui.ActivityEvent{
		ID:       "pill-wf",
		Title:    a.msg().PillDemoDownloading(),
		Status:   "progress",
		Progress: &pct,
		Persist:  true,
	})
	tt.Frame()
	p48Start := tt.Image()
	tt.Advance(60 * time.Millisecond)
	tt.Frame()
	if diff := imageDiffCount(p48Start, tt.Image()); diff == 0 {
		t.Fatal("expected progress ring and rolling number animation at 48%")
	}
	assertSettledZeroDiff(t, tt, 360*time.Millisecond, "progress 48%")
	if !tt.HasText("4") || !tt.HasText("8") || !tt.HasText("%") {
		t.Fatalf("expected rolling digits 48%%, texts=%v", tt.Texts())
	}
	savePillSnap(t, tt, "pill-workflow-03-progress48-light.png")

	pct = 100.0
	a.shell().HandleActivity(shellui.ActivityEvent{
		ID:       "pill-wf",
		Title:    a.msg().PillDemoDownloading(),
		Status:   "progress",
		Progress: &pct,
		Persist:  true,
	})
	assertSettledZeroDiff(t, tt, 380*time.Millisecond, "progress 100%")
	if !tt.HasText("1") || !tt.HasText("0") || !tt.HasText("%") {
		t.Fatalf("expected 100%% rolling digits, texts=%v", tt.Texts())
	}
	savePillSnap(t, tt, "pill-workflow-04-progress100-light.png")

	// Stage 4: Done with overflowing Title + Body (ping-pong marquee) + Disclosure Expand/Collapse + Close.
	longTitle := "Kong 2.4 installed"
	longBody := "Optical rim lighting, physical spring sizing, circular progress, and smooth collapsible details."
	a.shell().HandleActivity(shellui.ActivityEvent{
		ID:          "pill-wf",
		Title:       longTitle,
		Body:        longBody,
		Status:      "done",
		ActionLabel: a.msg().PillDemoRelaunch(),
		Persist:     true,
	})
	tt.Advance(420 * time.Millisecond)
	tt.Frame()
	if !tt.HasText(longTitle) {
		t.Fatalf("expected done title %q", longTitle)
	}
	// Ping-pong marquee starts moving after the 1200ms pause window.
	tt.Advance(1350 * time.Millisecond)
	tt.Frame()
	mq0 := tt.Image()
	tt.Advance(90 * time.Millisecond)
	tt.Frame()
	if diff := imageDiffCount(mq0, tt.Image()); diff == 0 {
		t.Fatal("expected overflowing pill text marquee to scroll after initial pause")
	}

	// Click disclosure trigger to expand details (Radius 20 -> 16, height 40 -> expanded).
	relaunchBefore, ok := tt.Find(a.msg().PillDemoRelaunch())
	if !ok {
		t.Fatal("expected Relaunch action pill before expand")
	}
	disclLabel := longTitle + ". " + longBody
	disclBtn, ok := tt.AccessByRole(ui.RoleButton, disclLabel)
	if !ok {
		t.Fatalf("expected disclosure trigger %q", disclLabel)
	}
	tt.ClickAt(disclBtn.Bounds.X+disclBtn.Bounds.W/2, disclBtn.Bounds.Y+disclBtn.Bounds.H/2)
	tt.Advance(360 * time.Millisecond)
	tt.Frame()
	relaunchAfter, ok := tt.Find(a.msg().PillDemoRelaunch())
	if !ok || relaunchAfter.Y >= relaunchBefore.Y-20 {
		t.Fatalf("expected bottom-anchored pill top row to shift up on expand, before=%+v after=%+v ok=%v", relaunchBefore, relaunchAfter, ok)
	}
	bodyRect, ok := tt.Find(longBody)
	if !ok || bodyRect.Y <= relaunchAfter.Y+20 {
		t.Fatalf("expected expanded disclosure details below row, body ok=%v body=%+v topRow=%+v", ok, bodyRect, relaunchAfter)
	}
	assertSettledZeroDiff(t, tt, 120*time.Millisecond, "done expanded disclosure")
	savePillSnap(t, tt, "pill-workflow-05-done-expanded-light.png")

	// Collapse back cleanly (smooth clip/fade back to 40pt capsule) and close.
	disclBtn, ok = tt.AccessByRole(ui.RoleButton, disclLabel)
	if !ok {
		t.Fatalf("expected disclosure trigger while expanded %q", disclLabel)
	}
	tt.ClickAt(disclBtn.Bounds.X+disclBtn.Bounds.W/2, disclBtn.Bounds.Y+disclBtn.Bounds.H/2)
	tt.Advance(60 * time.Millisecond)
	tt.Frame()
	assertSettledZeroDiff(t, tt, 360*time.Millisecond, "done collapsed")
	savePillSnap(t, tt, "pill-workflow-06-done-collapsed-light.png")

	click(t, tt, a.msg().NotifDismiss())
	tt.Frame()
	if tt.HasText(longTitle) || a.shell().Notices.Toast != nil {
		t.Fatal("expected pill toast to dismiss and clear activity on close")
	}
}

func TestPillOpticalRimLightAndDark(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))

	checkMode := func(dark bool, snapName string) {
		a := newApp()
		a.prefs.Interface.Language = "en"
		a.prefs.Notifications.Position = 4 // BottomCenter
		a.prefs.Notifications.Sounds = false
		a.prefs.Notifications.System = false

		bindStaticSessionForPillTest(t, a)
		tt := newTester(t, a)
		tt.SetSize(560, 200)
		tt.SetDark(dark)
		tt.SetVibrancy(false)
		tt.Frame()

		a.shell().HandleActivity(shellui.ActivityEvent{
			ID:          "rim-check",
			Title:       "Build verified cleanly",
			Status:      "done",
			ActionLabel: "Open",
			Persist:     true,
		})
		assertSettledZeroDiff(t, tt, 320*time.Millisecond, snapName)
		savePillSnap(t, tt, snapName)

		clsRect, ok := tt.Find(a.msg().NotifDismiss())
		if !ok {
			t.Fatalf("%s: expected close control bounds", snapName)
		}
		img := tt.Image()
		// Close control sits centered inside the 40pt pill row (8pt from top crest of the pill).
		pillTopY := int(math.Round(float64(clsRect.Y - 8)))
		sampleX := int(math.Round(float64(clsRect.X - 30)))
		lumAt := func(y int) float64 {
			r, g, b, _ := img.At(sampleX, y).RGBA()
			return (0.2126*float64(r>>8) + 0.7152*float64(g>>8) + 0.0722*float64(b>>8))
		}
		// Find peak crest luminance near pillTopY..pillTopY+2 and interior luminance ~8px inside.
		peakRim := 0.0
		for dy := -2; dy <= 3; dy++ {
			if l := lumAt(pillTopY + dy); l > peakRim {
				peakRim = l
			}
		}
		interior := lumAt(pillTopY + 10)
		above := lumAt(pillTopY - 6)
		if !dark {
			if peakRim < 232 || interior < 220 {
				t.Fatalf("light optical pill expects bright upper crest & frosted body (peakRim=%.1f interior=%.1f above=%.1f)", peakRim, interior, above)
			}
		} else {
			if peakRim <= interior+4 {
				t.Fatalf("dark optical pill expects specular upper crest brighter than body (peakRim=%.1f interior=%.1f above=%.1f)", peakRim, interior, above)
			}
		}
	}

	checkMode(false, "pill-optical-light.png")
	checkMode(true, "pill-optical-dark.png")
}

func TestPillStandaloneControlsWindowToastsAndNoticeBanners(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))

	// 1. Settings window ui.ToastViewportBase renders Lenso pill toast + action + history capsule press feedback.
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Notifications.Position = 5 // BottomRight
	a.settings.Navigate(1)
	fireToast := true
	undone := false
	ttSettings := testpreview.NewTester(t, func(c *ui.Context) {
		a.settingsView(c)
		if fireToast {
			fireToast = false
			c.ToastAction("prefs.Preferences saved", "Undo", func() { undone = true })
		}
	}, 900, 620)
	ttSettings.SetDark(false)
	ttSettings.SetVibrancy(false)
	ttSettings.Frame()
	ttSettings.Advance(220 * time.Millisecond)
	ttSettings.Frame()
	if !ttSettings.HasText("prefs.Preferences saved") || !ttSettings.HasText("Undo") {
		t.Fatalf("expected Lenso pill inside settings ToastViewportBase, texts=%v", ttSettings.Texts())
	}
	savePillSnap(t, ttSettings, "pill-window-toast-settings.png")
	click(t, ttSettings, "Undo")
	ttSettings.Frame()
	if !undone {
		t.Fatal("expected Undo action inside Lenso window toast to trigger")
	}
	if backRect, ok := ttSettings.Find(a.msg().SettingsBack()); ok {
		bx, by := backRect.X+backRect.W/2, backRect.Y+backRect.H/2
		idleBack := ttSettings.Image()
		ttSettings.Press(bx, by)
		ttSettings.Advance(60 * time.Millisecond)
		ttSettings.Frame()
		if diff := imageDiffCount(idleBack, ttSettings.Image()); diff == 0 {
			t.Fatal("expected 0.94 press feedback on settings history capsule button")
		}
		ttSettings.Release(bx, by)
		ttSettings.Advance(160 * time.Millisecond)
		ttSettings.Frame()
	} else {
		t.Fatal("expected enabled settings history Back button")
	}

	// 2. Main window ui.ToastViewportBase renders Lenso pill toast.
	fireMain := true
	aMain := newApp()
	aMain.prefs.Interface.Language = "en"
	ttMainToast := testpreview.NewTester(t, func(c *ui.Context) {
		aMain.view(c)
		if fireMain {
			fireMain = false
			c.AddToast(ui.Toast{Title: "Workspace synchronized", Type: "success"})
		}
	}, 960, 620)
	ttMainToast.SetDark(true)
	ttMainToast.SetVibrancy(false)
	ttMainToast.Frame()
	ttMainToast.Advance(220 * time.Millisecond)
	ttMainToast.Frame()
	if !ttMainToast.HasText("Workspace synchronized") {
		t.Fatalf("expected Lenso window toast in main view, texts=%v", ttMainToast.Texts())
	}
	savePillSnap(t, ttMainToast, "pill-window-toast-main-dark.png")

	// 3. Codex notice banners (warning + danger tones).
	h := newAgentTestHarness(t, nil)
	aAgent := newApp()
	aAgent.prefs.Interface.Language = "en"
	aAgent.setTestAgentService(h.svc)
	aAgent.chatCtrl().State.ProviderStat.DaemonLoaded = true
	aAgent.chatCtrl().State.ProviderStat.Daemon = agentproto.DaemonStatus{Running: true, CodexPath: ""}
	aAgent.chatCtrl().State.ProviderStat.DaemonErr = "Connection to daemon timed out"
	proj, _, err := h.svc.AddProject("PillBannerRepo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Banner Session", "gpt-5.4", "medium")
	if err != nil {
		t.Fatal(err)
	}
	aAgent.chatCtrl().ApplyAgentIndex(snap)
	aAgent.chatCtrl().BindActivePaneToSession(sess.ID)
	ttBanner := newTester(t, aAgent)
	ttBanner.SetSize(1020, 680)
	ttBanner.SetDark(false)
	ttBanner.SetVibrancy(false)
	ttBanner.Frame()
	ttBanner.Advance(250 * time.Millisecond)
	ttBanner.Frame()
	if !ttBanner.HasText(aAgent.msg().CodexStatusMissingBinary()) || !ttBanner.HasText("Connection to daemon timed out") {
		t.Fatalf("expected Codex pill notice banners to render, texts=%v", ttBanner.Texts())
	}
	savePillSnap(t, ttBanner, "pill-codex-notice-banners.png")

	// 4. FilePreview jump pill (L349) and large-file external open pill.
	serviceGoPath, _, _, _ := setupFilePreviewFixtures(t, h.repoDir)
	largePad := strings.Repeat("// padding comment line for large preview truncation fixture\n", 42000)
	if origBytes, err := os.ReadFile(serviceGoPath); err == nil {
		_ = os.WriteFile(serviceGoPath, append(origBytes, []byte("\n"+largePad)...), 0o644)
	}
	aFP := newApp()
	aFP.prefs.Interface.Language = "en"
	aFP.setTestAgentService(h.svc)
	ttFP := newTester(t, aFP)
	ttFP.SetSize(1020, 680)
	ttFP.SetDark(false)
	ttFP.SetVibrancy(false)
	ttFP.Frame()
	chatID := aFP.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	aFP.explorer().OpenFilePreviewFromBlock(chatID, h.repoDir, kit.FilePreviewTarget{
		Path: serviceGoPath,
		Line: 349,
	})
	ttFP.Frame()
	rightBlk := findTiledBlockByKind(aFP.wsCtrl().EnsureLayout(), aFP.wsCtrl().EnsureLayout().ActiveWindow(), blockKindFilePreview)
	if rightBlk == nil {
		t.Fatal("expected file preview block to open")
	}
	openExtLabel := aFP.msg().FilePreviewOpenExternal()
	ttFP.Frame()
	ttFP.Advance(240 * time.Millisecond)
	ttFP.Frame()
	if !ttFP.HasText("L349") || !ttFP.HasText(openExtLabel) {
		t.Fatalf("expected file preview jump pill L349 and external open pill, texts=%v", ttFP.Texts())
	}
	if jRect, ok := ttFP.Find("L349"); ok {
		jx, jy := jRect.X+jRect.W/2, jRect.Y+jRect.H/2
		idleJ := ttFP.Image()
		ttFP.Press(jx, jy)
		ttFP.Advance(60 * time.Millisecond)
		ttFP.Frame()
		if diff := imageDiffCount(idleJ, ttFP.Image()); diff == 0 {
			t.Fatal("expected press scale/tint feedback on fp-jump pill")
		}
		ttFP.Release(jx, jy)
	}
	savePillSnap(t, ttFP, "pill-file-preview-pills.png")

	// 5. Tray panel copied capsule pill.
	aTray := newApp()
	aTray.prefs.Interface.Language = "en"
	aTray.shell().TrayPanel.Copied.CopiedVersionsUntil = time.Now().Add(2 * time.Second)
	ttTray := ui.NewTester(aTray.shell().TrayPanelView, shellui.TrayPanelWidth, shellui.TrayPanelRootHeight)
	ttTray.Frame()
	if !ttTray.HasText(aTray.msg().ServerCopied()) {
		t.Fatalf("expected tray panel copied capsule pill %q, texts=%v", aTray.msg().ServerCopied(), ttTray.Texts())
	}

	// 6. Onboarding capsule hero pills in Dark mode.
	aOnb := newApp()
	aOnb.prefs.Interface.Language = "en"
	aOnb.shell().Onboarding.Open = true
	ttOnb := newTester(t, aOnb)
	ttOnb.SetSize(960, 640)
	ttOnb.SetDark(true)
	ttOnb.SetVibrancy(false)
	ttOnb.Frame()
	ttOnb.Advance(260 * time.Millisecond)
	ttOnb.Frame()
	if !ttOnb.HasText(aOnb.msg().OnboardingPillParallel()) {
		t.Fatalf("expected onboarding hero pill %q", aOnb.msg().OnboardingPillParallel())
	}
	savePillSnap(t, ttOnb, "pill-onboarding-dark.png")
}

func TestPillReduceMotionAndLocaleSwitch(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))

	checkZeroMotion := func(name string, configure func(a *app, tt *testpreview.Tester)) {
		t.Helper()
		a := newApp()
		a.prefs.Interface.Language = "en"
		a.prefs.Notifications.Position = 4
		a.prefs.Notifications.Sounds = false
		a.prefs.Notifications.System = false
		tt := newTester(t, a)
		tt.SetSize(720, 320)
		tt.SetDark(true)
		tt.SetVibrancy(false)
		configure(a, tt)
		tt.Frame()

		// Working spinner stays static when motion is disabled.
		a.shell().HandleActivity(shellui.ActivityEvent{ID: "rm", Title: a.msg().PillDemoChecking(), Status: "working", Persist: true})
		tt.Frame()
		f0 := tt.Image()
		tt.Advance(140 * time.Millisecond)
		tt.Frame()
		if diff := imageDiffCount(f0, tt.Image()); diff != 0 {
			t.Fatalf("%s: expected 0 diff on working spinner, got %d", name, diff)
		}

		// Progress jumps immediately to 48% on frame 1 with 0 follow-up frame diffs.
		pct := 48.0
		a.shell().HandleActivity(shellui.ActivityEvent{ID: "rm", Title: a.msg().PillDemoDownloading(), Status: "progress", Progress: &pct, Persist: true})
		tt.Frame()
		if !tt.HasText("4") || !tt.HasText("8") || !tt.HasText("%") {
			t.Fatalf("%s: expected instant 48%% on first frame, texts=%v", name, tt.Texts())
		}
		p0 := tt.Image()
		tt.Advance(140 * time.Millisecond)
		tt.Frame()
		if diff := imageDiffCount(p0, tt.Image()); diff != 0 {
			t.Fatalf("%s: expected 0 diff after instant progress jump, got %d", name, diff)
		}

		// Long inline text freezes marquee (ellipsis, zero frame diffs).
		a.shell().HandleActivity(shellui.ActivityEvent{
			ID:      "rm",
			Title:   "Long title under reduced motion",
			Body:    "Very long descriptive subtitle that would marquee horizontally when motion is active.",
			Status:  "done",
			Persist: true,
		})
		tt.Frame()
		d0 := tt.Image()
		tt.Advance(1500 * time.Millisecond)
		tt.Frame()
		if diff := imageDiffCount(d0, tt.Image()); diff != 0 {
			t.Fatalf("%s: expected 0 diff for disabled marquee, got %d", name, diff)
		}
	}

	checkZeroMotion("AnimationStyleOff", func(a *app, tt *testpreview.Tester) {
		a.motion = int(kit.MotionOff)
	})
	checkZeroMotion("ReduceMotionOS", func(a *app, tt *testpreview.Tester) {
		a.motion = int(kit.MotionSnappy)
		tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	})

	// Bilingual live locale switch on localized pill demo strings + error tone.
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Notifications.Position = 4
	a.prefs.Notifications.Sounds = false
	a.prefs.Notifications.System = false
	bindStaticSessionForPillTest(t, a)
	tt := newTester(t, a)
	tt.SetSize(720, 320)
	tt.SetDark(true)
	tt.SetVibrancy(false)
	a.setLanguage("zh-Hans")
	a.shell().HandleActivity(shellui.ActivityEvent{
		ID:          "zh-pill",
		Title:       a.msg().PillDemoInstalled(),
		Body:        a.msg().PillDemoInstalledBody(),
		Status:      "done",
		ActionLabel: a.msg().PillDemoRelaunch(),
		Persist:     true,
	})
	assertSettledZeroDiff(t, tt, 320*time.Millisecond, "zh-Hans done pill")
	if !tt.HasText(a.msg().PillDemoInstalled()) || !tt.HasText(a.msg().PillDemoRelaunch()) {
		t.Fatalf("expected zh-Hans localized pill strings, texts=%v", tt.Texts())
	}
	savePillSnap(t, tt, "pill-workflow-zh-dark.png")
}

func TestPillNewSessionButtonsLightDarkAndMotion(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))

	// 1. Sidebar header compact New chat icon button across Light/Dark, Glass/Classic, HighContrast, and locale switch.
	h := newAgentTestHarness(t, nil)
	proj, _, err := h.svc.AddProject("PillSidebarProj", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Existing Session", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)
	a.chatCtrl().ApplyAgentIndex(snap)
	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Hydration.Hydrated = true
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Text: "Ping"},
		{ID: "a1", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed", Text: "Pong"},
	}
	sv.ContentSeq++
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt := newTester(t, a)
	if os.Getenv("KONG_RENDER_DIR") != "" {
		tt.SetSize(1020, 680)
	} else {
		tt.SetSize(880, 500)
	}
	tt.SetVibrancy(false)

	findSidebarNewBtn := func() ui.Rect {
		t.Helper()
		lbl := a.msg().SidebarNewChat()
		for _, info := range tt.AccessAll() {
			if info.Role == ui.RoleButton && info.Name == lbl && info.Bounds.X < a.sidebarWidth && info.Bounds.Y < 240 {
				return info.Bounds
			}
		}
		t.Fatalf("missing sidebar New Session button %q", lbl)
		return ui.Rect{}
	}

	modes := []struct {
		name         string
		dark         bool
		material     int
		highContrast bool
		lang         string
		snap         string
	}{
		{name: "light-glass-en", dark: false, material: 0, lang: "en", snap: "pill-new-session-sidebar-light.png"},
		{name: "light-classic-en", dark: false, material: 1, lang: "en"},
		{name: "dark-glass-en", dark: true, material: 0, lang: "en"},
		{name: "dark-classic-zh", dark: true, material: 1, lang: "zh-Hans", snap: "pill-new-session-sidebar-dark-zh.png"},
		{name: "light-high-contrast-en", dark: false, material: 1, highContrast: true, lang: "en"},
	}
	for _, tc := range modes {
		a.material = tc.material
		a.setLanguage(tc.lang)
		if tc.dark {
			a.prefs.Interface.Scheme = 2
		} else {
			a.prefs.Interface.Scheme = 1
		}
		tt.SetDark(tc.dark)
		tt.SetPreferences(ui.Preferences{HighContrast: tc.highContrast})
		tt.Frame()

		rect := findSidebarNewBtn()
		if math.Abs(float64(rect.W-28)) > 0.1 || math.Abs(float64(rect.H-28)) > 0.1 {
			t.Fatalf("%s: expected 28x28 icon button on sidebar-new-session, got %.2fx%.2f (%+v)", tc.name, rect.W, rect.H, rect)
		}
		if rect.X < 0 || rect.X+rect.W > a.sidebarWidth {
			t.Fatalf("%s: expected sidebar-new-session inside sidebar %.1f, got %+v", tc.name, a.sidebarWidth, rect)
		}
		if tc.snap != "" {
			savePillSnap(t, tt, tc.snap)
		}
	}

	// 2. Idle 0-FPS invariant, hover highlight, press feedback, cancel on drag-off, click -> New Session hero,
	// and MotionOff/ReduceMotion jump behavior on sidebar-new-session.
	a.material = 0
	a.prefs.Interface.Scheme = 2
	a.setLanguage("zh-Hans")
	a.motion = int(kit.MotionSnappy)
	tt.SetDark(true)
	tt.SetPreferences(ui.Preferences{})
	tt.Frame()

	newBtn := findSidebarNewBtn()
	cx, cy := newBtn.X+newBtn.W/2, newBtn.Y+newBtn.H/2
	tt.Move(4, 4)
	tt.Frame()
	if tt.FramePending() {
		t.Fatal("idle sidebar-new-session must not request AnimationFrame when unhovered")
	}
	idleDarkImg := tt.Image()
	tt.Advance(120 * time.Millisecond)
	tt.Frame()
	if diff := imageDiffCount(idleDarkImg, tt.Image()); diff != 0 {
		t.Fatalf("idle unhovered sidebar-new-session expected 0 diff over 120ms, got %d", diff)
	}

	tt.Move(cx, cy)
	tt.Frame()
	hoverDarkImg := tt.Image()
	if diff := imageDiffCount(idleDarkImg, hoverDarkImg); diff == 0 {
		t.Fatal("expected hover surface feedback on Dark sidebar-new-session button")
	}
	savePillSnap(t, tt, "pill-new-session-sidebar-hover-dark.png")

	tt.Press(cx, cy)
	tt.Frame()
	if diff := imageDiffCount(hoverDarkImg, tt.Image()); diff == 0 {
		t.Fatal("expected press scale/tint feedback on Dark sidebar-new-session button")
	}
	tt.Move(4, 4)
	tt.Release(4, 4)
	tt.Frame()
	if tt.HasText(a.msg().AgentEmptySessionReady()) {
		t.Fatal("moving pointer off sidebar-new-session before releasing should cancel New Session navigation")
	}

	// Light Glass (en): verify hover highlight, press feedback, and release -> New Session hero.
	a.prefs.Interface.Scheme = 1
	a.setLanguage("en")
	tt.SetDark(false)
	tt.Frame()

	newBtn = findSidebarNewBtn()
	cx, cy = newBtn.X+newBtn.W/2, newBtn.Y+newBtn.H/2
	idleImg := tt.Image()

	tt.Move(cx, cy)
	tt.Frame()
	hoverImg := tt.Image()
	if diff := imageDiffCount(idleImg, hoverImg); diff == 0 {
		t.Fatal("expected hover surface feedback on Light sidebar-new-session button")
	}
	savePillSnap(t, tt, "pill-new-session-sidebar-hover-light.png")

	tt.Press(cx, cy)
	tt.Frame()
	pressImg := tt.Image()
	if diff := imageDiffCount(hoverImg, pressImg); diff == 0 {
		t.Fatal("expected press scale/tint feedback on Light sidebar-new-session button")
	}
	tt.Release(cx, cy)
	tt.Frame()
	if !tt.HasText(a.msg().AgentEmptySessionReady()) {
		t.Fatalf("expected clicking sidebar-new-session to open New Session screen %q", a.msg().AgentEmptySessionReady())
	}

	// MotionOff and OS ReduceMotion must jump hover/press/release immediately with zero trailing frames.
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	for _, rmCase := range []struct {
		name         string
		motion       int
		reduceMotion bool
	}{
		{name: "AnimationStyleOff", motion: int(kit.MotionOff)},
		{name: "ReduceMotionOS", motion: int(kit.MotionSnappy), reduceMotion: true},
	} {
		a.motion = rmCase.motion
		tt.SetPreferences(ui.Preferences{ReduceMotion: rmCase.reduceMotion})
		tt.Move(4, 4)
		tt.Frame()
		btn := findSidebarNewBtn()
		bx, by := btn.X+btn.W/2, btn.Y+btn.H/2
		tt.Move(bx, by)
		tt.Frame()
		hover0 := tt.Image()
		tt.Advance(120 * time.Millisecond)
		tt.Frame()
		if diff := imageDiffCount(hover0, tt.Image()); diff != 0 {
			t.Fatalf("%s: expected 0 hover animation diffs when motion is disabled, diff=%d", rmCase.name, diff)
		}
		tt.Press(bx, by)
		tt.Frame()
		pressed0 := tt.Image()
		tt.Advance(80 * time.Millisecond)
		tt.Frame()
		if diff := imageDiffCount(pressed0, tt.Image()); diff != 0 {
			t.Fatalf("%s: expected immediate press jump with zero trailing frames, diff=%d", rmCase.name, diff)
		}
		tt.Release(bx, by)
		tt.Frame()
		released0 := tt.Image()
		tt.Advance(80 * time.Millisecond)
		tt.Frame()
		if diff := imageDiffCount(released0, tt.Image()); diff != 0 {
			t.Fatalf("%s: expected immediate release jump with zero trailing frames, diff=%d", rmCase.name, diff)
		}
		tt.Move(4, 4)
		tt.Frame()
		a.chatCtrl().BindActivePaneToSession(sess.ID)
	}

	// 3. Empty-pane New Session pill (empty-new-session-<blkID>): 32pt height, Y+H < 210, hover Starship Warp streaks,
	// 0.94 press feedback, long-press overdrive, click creates draft target.
	aEmpty := newApp()
	aEmpty.prefs.Interface.Language = "en"
	aEmpty.material = 0
	aEmpty.setTestAgentService(h.svc)
	aEmpty.chatCtrl().ApplyAgentIndex(snap)
	aEmpty.chatCtrl().State.SidebarSearch.SelectedProjectID = ""
	emptyBlk := &UIBlock{ID: "empty-blk", Kind: blockKindAgentChat}
	aEmpty.wsCtrl().EnsureLayout().Blocks[emptyBlk.ID] = emptyBlk
	emptyPV := aEmpty.chatCtrl().State.EnsurePaneView(emptyBlk.ID)

	ttEmpty := testpreview.NewTester(t, func(c *ui.Context) {
		th := c.Theme()
		p := aEmpty.themePalette(th.Dark, kit.Colors(th.Dark))
		tones := aEmpty.agentChatTones(th, p)
		m := kit.Metrics(aEmpty.density == 1)
		tx := aEmpty.tx(c)
		ui.Column(c).Fill().Background(p.Pane).Children(func() {
			aEmpty.chatCtrl().RenderAgentEmptyPane(c, chat.AgentEmptyPaneArgs{T: th, Tones: tones, P: p, M: m, Tx: tx, Blk: emptyBlk, Pv: emptyPV})
		})
	}, 640, 320)
	ttEmpty.SetDark(false)
	ttEmpty.SetVibrancy(false)
	ttEmpty.Frame()

	emptyBtn, ok := ttEmpty.AccessByRole(ui.RoleButton, aEmpty.msg().AgentNewSession())
	if !ok {
		t.Fatalf("missing empty-pane New Session pill button %q", aEmpty.msg().AgentNewSession())
	}
	if math.Abs(float64(emptyBtn.Bounds.H-32)) > 0.1 {
		t.Fatalf("expected 32pt height on empty-new-session pill, got %.2f (%+v)", emptyBtn.Bounds.H, emptyBtn.Bounds)
	}
	if emptyBtn.Bounds.Y+emptyBtn.Bounds.H >= 210 {
		t.Fatalf("expected compact empty-pane card staying above Y=210, got bottom=%.2f", emptyBtn.Bounds.Y+emptyBtn.Bounds.H)
	}
	savePillSnap(t, ttEmpty, "pill-new-session-empty-pane.png")

	ex, ey := emptyBtn.Bounds.X+emptyBtn.Bounds.W/2, emptyBtn.Bounds.Y+emptyBtn.Bounds.H/2
	ttEmpty.Move(ex, ey)
	ttEmpty.Frame()
	ttEmpty.Advance(80 * time.Millisecond)
	ttEmpty.Frame()
	emptyWarp1 := ttEmpty.Image()
	ttEmpty.Advance(80 * time.Millisecond)
	ttEmpty.Frame()
	if diff := imageDiffCount(emptyWarp1, ttEmpty.Image()); diff == 0 {
		t.Fatal("hovered empty-new-session Starship Warp pill expected live rightward warp streak motion between 80ms frames")
	}
	savePillSnap(t, ttEmpty, "pill-new-session-empty-warp-hover-light.png")

	ttEmpty.Move(4, 4)
	ttEmpty.Frame()
	assertSettledZeroDiff(t, ttEmpty, 900*time.Millisecond, "empty-new-session starship warp leave decay")

	emptyIdle := ttEmpty.Image()
	ttEmpty.Press(ex, ey)
	ttEmpty.Advance(60 * time.Millisecond)
	ttEmpty.Frame()
	if diff := imageDiffCount(emptyIdle, ttEmpty.Image()); diff == 0 {
		t.Fatal("expected press scale/tint feedback on empty-new-session pill")
	}
	ttEmpty.Advance(240 * time.Millisecond)
	ttEmpty.Frame()
	emptyHold1 := ttEmpty.Image()
	ttEmpty.Advance(450 * time.Millisecond)
	ttEmpty.Frame()
	emptyHold2 := ttEmpty.Image()
	if diff := imageDiffCount(emptyHold1, emptyHold2); diff == 0 {
		t.Fatal("expected long-press overdrive frames advancing on empty-new-session pill")
	}
	savePillSnap(t, ttEmpty, "pill-new-session-empty-longpress-overdrive.png")
	ttEmpty.Release(ex, ey)
	ttEmpty.Frame()
	if aEmpty.chatCtrl().State.SidebarSearch.SelectedProjectID != proj.ID || emptyPV.TargetProjectID != proj.ID {
		t.Fatalf("expected clicking empty-new-session pill to target project %s, got selected=%q pv=%q", proj.ID, aEmpty.chatCtrl().State.SidebarSearch.SelectedProjectID, emptyPV.TargetProjectID)
	}
}
