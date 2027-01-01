package shell

import (
	"slices"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// screen is a window with one view of the shell, over a button that has the
// focus.
type screen struct {
	*ui.Tester
	t   *testing.T
	c   *ui.Context
	h   *fakeHost
	ctl *Controller
	// behind counts the presses of the button, with the pointer and with keys.
	behind int
}

func newScreen(t *testing.T, w, h float32, view func(sc *screen, p kit.Palette)) *screen {
	t.Helper()
	sc := &screen{t: t, h: newFakeHost()}
	sc.ctl = New(sc.h)
	sc.Tester = ui.NewTesterWith(func() {
		sc.c = ui.Current()
		sc.h.InWindowLook(func(p kit.Palette) {
			ui.Box().Style(s.Position(s.Absolute), s.Insets(0), s.Background(p.Canvas)).Children(func() {
				ui.ButtonBase().Label("Behind").AutoFocus().Style(s.Position(s.Absolute), s.Insets(0)).OnClick(func() { sc.behind++ })
				view(sc, p)
			})
		})
	}, w, h, ui.TesterOptions{Now: time.Now()})
	t.Cleanup(sc.Close)
	return sc
}

func (sc *screen) do(fn func()) {
	sc.t.Helper()
	sc.c.Do(func() {
		fn()
		live.Changed()
	})
	sc.settle()
}

func (sc *screen) settle() {
	sc.Advance(300 * time.Millisecond)
	sc.Advance(300 * time.Millisecond)
}

func (sc *screen) press(label string) {
	sc.t.Helper()
	for _, role := range []ui.AccessRole{ui.RoleButton, ui.RoleSwitch, ui.RoleRadio, ui.RoleTab} {
		if at, ok := sc.AccessByRole(role, label); ok {
			sc.ClickAt(ui.Point{X: at.Bounds.X + at.Bounds.W/2, Y: at.Bounds.Y + at.Bounds.H/2})
			sc.settle()
			return
		}
	}
	sc.t.Fatalf("no button %q among %q", label, sc.names())
}

func (sc *screen) names() []string {
	var out []string
	for _, at := range sc.AccessAll() {
		if at.Role != ui.RoleText && at.Name != "" {
			out = append(out, at.Name)
		}
	}
	return out
}

func (sc *screen) says(want bool, texts ...string) {
	sc.t.Helper()
	for _, text := range texts {
		if sc.HasText(text) != want {
			sc.t.Fatalf("shows %q: %v, want %v, in %q", text, !want, want, sc.Texts())
		}
	}
}

func overlayFrame(p kit.Palette) OverlayFrame {
	return OverlayFrame{
		Theme: kit.Theme(), Palette: p, Radius: live.Just[float32](0), BarH: live.Just[float32](38),
		TitleBar: func() ui.TitleBar { return ui.TitleBar{} },
	}
}

func TestOnboardingGoesWithTheKeysAndLeaves(t *testing.T) {
	sc := newScreen(t, 1200, 760, func(sc *screen, p kit.Palette) {
		sc.ctl.RenderOnboarding(overlayFrame(p), sc.ctl.OnboardingProgress().Get)
	})
	sc.do(func() { sc.ctl.StartOnboarding(false) })
	at := func(step int) {
		t.Helper()
		if got := sc.ctl.Onboarding.Step; got != step {
			t.Fatalf("on step %d, want %d", got, step)
		}
	}
	sc.Key(0, ui.KeyRight)
	at(OnboardStepAppearance)
	sc.Key(0, ui.KeyLeft)
	at(OnboardStepWelcome)
	sc.Key(0, ui.KeyLeft)
	at(OnboardStepWelcome)
	sc.settle()
	sc.press("Skip")
	if sc.ctl.Onboarding.Open || !sc.h.prefs.Interface.OnboardingCompleted {
		t.Fatal("Skip did not end the guide for good")
	}
	sc.settle()
	sc.says(false, "Skip")
	if sc.behind != 0 {
		t.Fatalf("the window behind took %d presses", sc.behind)
	}
	sc.do(sc.ctl.ReopenOnboarding)
	sc.Key(0, ui.KeyEscape)
	if sc.ctl.Onboarding.Open {
		t.Fatal("Escape did not close the guide")
	}
}

func TestOnboardingFollowsAFinger(t *testing.T) {
	sc := newScreen(t, 393, 852, func(sc *screen, p kit.Palette) {
		sc.ctl.RenderOnboarding(overlayFrame(p), sc.ctl.OnboardingProgress().Get)
	})
	sc.h.desktop = false
	sc.SetPreferences(ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true})
	sc.do(func() { sc.ctl.StartOnboarding(false) })
	swipe := func(from, to float32, step int) {
		t.Helper()
		y := float32(200)
		sc.FingerDown(ui.Point{X: from, Y: y})
		for i := range 8 {
			sc.Advance(8 * time.Millisecond)
			sc.FingerMove(ui.Point{X: from + (to-from)*float32(i+1)/8, Y: y})
		}
		sc.FingerUp(ui.Point{X: to, Y: y})
		sc.settle()
		if got := sc.ctl.Onboarding.Step; got != step {
			t.Fatalf("a swipe from %v to %v leads to step %d, want %d", from, to, got, step)
		}
	}
	swipe(340, 60, OnboardStepAppearance)
	swipe(60, 340, OnboardStepWelcome)
	swipe(60, 340, OnboardStepWelcome)
}

// TestScreensaverKeepsWhatIsBehindFromTheUser has the keys and presses end in
// the water, but for those that leave it.
func TestScreensaverKeepsWhatIsBehindFromTheUser(t *testing.T) {
	outside := 0
	sc := newScreen(t, 1200, 760, func(sc *screen, p kit.Palette) {
		ui.Shortcut(ui.Super, ui.KeyK, func() { outside++ })
		sc.ctl.RenderScreensaver(overlayFrame(p), sc.ctl.ScreensaverProgress().Get)
	})
	sc.Key(0, ui.KeyEnter)
	if sc.behind != 1 {
		t.Fatalf("the button behind has the focus: %d presses, want 1", sc.behind)
	}
	sc.do(sc.ctl.StartScreensaver)
	for _, key := range []ui.Key{ui.KeyEnter, ui.KeySpace, ui.KeyTab, ui.KeyA} {
		sc.Key(0, key)
	}
	sc.Key(ui.Super, ui.KeyK)
	sc.ClickAt(ui.Point{X: 600, Y: 300})
	sc.settle()
	if sc.behind != 1 || outside != 0 || !sc.ctl.Screensaver.Open {
		t.Fatalf("behind the screensaver %d presses and %d shortcuts came, open %v", sc.behind-1, outside, sc.ctl.Screensaver.Open)
	}
	sc.Key(0, ui.KeyEscape)
	sc.settle()
	if sc.ctl.Screensaver.Open {
		t.Fatal("Escape did not close the screensaver")
	}
	sc.Key(ui.Super, ui.KeyK)
	if outside != 1 {
		t.Fatal("the shortcuts of the window do not work again")
	}
}

func TestScreensaverSaysWhatTheChatsDo(t *testing.T) {
	sc := newScreen(t, 1200, 760, func(sc *screen, p kit.Palette) {
		sc.ctl.RenderScreensaver(overlayFrame(p), sc.ctl.ScreensaverProgress().Get)
	})
	tx := sc.h.Tx()
	sc.ctl.Screensaver.ClockOverride = "14:32"
	sc.do(func() {
		sc.h.summary = ScreensaverSummary{RunningCount: 2}
		sc.ctl.StartScreensaver()
	})
	sc.says(true, "14:32", tx.ScreensaverRunningSessions(2))
	sc.do(func() { sc.h.summary = ScreensaverSummary{} })
	sc.says(true, tx.ScreensaverTasksCompleted())
	sc.do(func() { sc.h.summary = ScreensaverSummary{PendingTotal: 1, FirstPendingSessionID: "s1"} })
	sc.press(tx.ScreensaverPendingApprovals(1))
	if sc.ctl.Screensaver.Open || !slices.Contains(sc.h.did, "BindActivePaneToSession s1") {
		t.Fatalf("a press on what waits: open %v, did %q", sc.ctl.Screensaver.Open, sc.h.did)
	}
}

func TestScreensaverIsPulledUpToLeave(t *testing.T) {
	sc := newScreen(t, 393, 852, func(sc *screen, p kit.Palette) {
		sc.ctl.RenderScreensaver(overlayFrame(p), sc.ctl.ScreensaverProgress().Get)
	})
	sc.h.desktop = false
	sc.SetPreferences(ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true})
	sc.do(func() { kit.SetWorkspacePresentation(true, false, false) })
	sc.do(sc.ctl.StartScreensaver)
	pull := func(far float32) {
		sc.FingerDown(ui.Point{X: 200, Y: 600})
		for i := range 10 {
			sc.Advance(8 * time.Millisecond)
			sc.FingerMove(ui.Point{X: 200, Y: 600 - far*float32(i+1)/10})
		}
		sc.Advance(200 * time.Millisecond)
		sc.FingerUp(ui.Point{X: 200, Y: 600 - far})
		sc.Advance(2 * time.Second)
		sc.settle()
	}
	pull(40)
	if !sc.ctl.Screensaver.Open {
		t.Fatal("a small pull closed the screensaver")
	}
	pull(240)
	if sc.ctl.Screensaver.Open {
		t.Fatal("a pull up did not close the screensaver")
	}
}

// The notices are laid over the whole window and let the pointer through
// beside them: a web page under them still takes clicks and scrolling.
func TestToastsLeaveWebPagesAlone(t *testing.T) {
	page := &ui.TestWebView{}
	sc := newScreen(t, 1200, 760, func(sc *screen, p kit.Palette) {
		ui.WebView(page).Style(s.Width(s.Fill), s.Height(s.Fill))
		sc.ctl.RenderToasts(p)
	})
	middle := ui.Point{X: 600, Y: 380}
	if sc.WebViewAt(middle) != page {
		t.Fatal("without a notice, the page does not take the pointer")
	}
	sc.do(func() { sc.ctl.QueueToast("info", "Copied", "The link is on the clipboard") })
	sc.says(true, "Copied")
	at, _ := sc.Find("Copied")
	if sc.WebViewAt(middle) != page {
		t.Error("beside a notice, the page does not take the pointer")
	}
	if sc.WebViewAt(ui.Point{X: at.X + at.W/2, Y: at.Y + at.H/2}) != nil {
		t.Error("the page takes the pointer under a notice")
	}
}

func TestToastsShowRunTheirActionAndGo(t *testing.T) {
	sc := newScreen(t, 1200, 760, func(sc *screen, p kit.Palette) { sc.ctl.RenderToasts(p) })
	sc.do(func() { sc.ctl.QueueToast("info", "Copied", "The link is on the clipboard") })
	sc.says(true, "Copied")
	sc.Advance(5 * time.Second)
	sc.settle()
	sc.says(false, "Copied")

	undone := 0
	sc.do(func() {
		sc.ctl.QueueToastSpec(ui.Toast{ID: "gone", Title: "Chat deleted", Timeout: time.Minute, Action: "Undo", OnAction: func() { undone++ }})
	})
	sc.press("Undo")
	if undone != 1 {
		t.Fatalf("Undo ran %d times", undone)
	}
	sc.settle()
	sc.says(false, "Chat deleted")

	sc.do(func() { sc.ctl.QueueToastID("load", "progress", "Loading 1 of 9", "", -1) })
	before, _ := sc.Find("Loading 1 of 9")
	sc.do(func() { sc.ctl.QueueToastID("load", "progress", "Loading 2 of 9", "", -1) })
	after, ok := sc.Find("Loading 2 of 9")
	if !ok || before.Y != after.Y {
		t.Fatalf("a notice that changes went from %+v to %+v", before, after)
	}
	sc.do(func() { sc.ctl.CloseToastID("load") })
	sc.says(false, "Loading 2 of 9")
}

// TestNoticeWaitsWhileThePointerIsOnIt has one notice go by itself, and one that
// the pointer is on stay.
func TestNoticeWaitsWhileThePointerIsOnIt(t *testing.T) {
	for _, held := range []bool{false, true} {
		sc := newScreen(t, 1200, 760, func(sc *screen, p kit.Palette) { sc.ctl.NotificationOverlay(p) })
		sc.do(func() {
			sc.ctl.HandleActivity(ActivityEvent{ID: "tests", Title: "Tests", Body: "All passed", Status: "done"})
		})
		at, ok := sc.Find("Tests")
		if !ok {
			t.Fatalf("no notice in %q", sc.Texts())
		}
		if held {
			sc.MoveTo(ui.Point{X: at.X + 4, Y: at.Y + 4})
		}
		sc.Advance(30 * time.Second)
		sc.settle()
		sc.says(held, "Tests")
		sc.do(func() { sc.ctl.ClearActivity("tests") })
		sc.says(false, "Tests")
	}
}

func TestFeedbackAsksForWordsAndKeepsThem(t *testing.T) {
	sc := newScreen(t, 1200, 760, func(sc *screen, p kit.Palette) { sc.ctl.RenderFeedbackOverlay(p, false) })
	tx, f := sc.h.Tx(), &sc.ctl.Feedback
	sc.do(func() { sc.ctl.OpenFeedbackDialog(false, false) })
	sc.press(tx.FeedbackSendAction())
	sc.says(true, tx.FeedbackErrMessageRequired())
	words, _ := sc.AccessByRole(ui.RoleTextField, tx.FeedbackMessageLabel())
	sc.ClickAt(ui.Point{X: words.Bounds.X + 20, Y: words.Bounds.Y + 12})
	sc.Type("The sidebar jumps")
	sc.settle()
	sc.says(false, tx.FeedbackErrMessageRequired())
	if f.Message != "The sidebar jumps" {
		t.Fatalf("the message is %q", f.Message)
	}
	sc.press(tx.FeedbackCopyAction())
	if !strings.Contains(sc.Clipboard(), "The sidebar jumps") {
		t.Fatalf("the copied report is %q", sc.Clipboard())
	}
	sc.Key(0, ui.KeyEscape)
	sc.settle()
	if f.Open || f.Message != "The sidebar jumps" {
		t.Fatalf("after Escape the form is open %v with the message %q", f.Open, f.Message)
	}
}

func TestUpdatesPageFollowsTheUpdate(t *testing.T) {
	sc := newScreen(t, 720, 760, func(sc *screen, p kit.Palette) {
		ui.Column().Style(s.Width(s.Fill), s.Padding(20)).Children(func() {
			sc.ctl.UpdatesSubpageSettings(p, p.SurfaceRaised)
			sc.ctl.RenderSidebarUpdateButton(p)
		})
	})
	tx, u := sc.h.Tx(), &sc.ctl.Updater
	u.Backend = &fakeShellUpdaterBackend{enabled: true}
	badge := func(label string) bool {
		_, ok := sc.AccessByRole(ui.RoleButton, label)
		return ok
	}
	sc.do(func() {})
	sc.says(true, tx.UpdatesActionCheck(), tx.UpdatesPrereleaseOnStable())
	sc.do(func() {
		u.Phase, u.AvailableVersion, u.ReleaseNotes = UpdatePhaseAvailable, "0.3.0", "- Faster **lists**"
	})
	sc.says(true, tx.UpdatesActionDownload(), "Faster lists")
	if !badge(tx.SidebarUpdateAvailable("0.3.0")) {
		t.Fatalf("the sidebar does not offer the update: %q", sc.names())
	}
	sc.do(func() { u.Phase, u.ProgressPct = UpdatePhaseDownloading, 10 })
	sc.do(func() { u.ProgressPct = 60 })
	sc.says(true, tx.UpdatesActionDownloading())
	if !badge(tx.SidebarUpdateDownloading("0.3.0", "60")) {
		t.Fatalf("the sidebar does not say how far the download is: %q", sc.names())
	}
	sc.do(func() { u.Phase = UpdatePhaseAvailable })
	sc.press(tx.UpdatesActionSkip())
	if sc.h.prefs.Updates.SkippedVersion != "0.3.0" || badge(tx.SidebarUpdateAvailable("0.3.0")) {
		t.Fatalf("skipped %q, and the sidebar has %q", sc.h.prefs.Updates.SkippedVersion, sc.names())
	}
	sc.press(tx.UpdatesSwitchToBeta())
	if sc.h.prefs.Updates.Channel != "beta" {
		t.Fatalf("the channel is %q", sc.h.prefs.Updates.Channel)
	}
	sc.says(false, tx.UpdatesPrereleaseOnStable())
}

func TestDiagnosticsPageSwitchesAndSaysWhatItDid(t *testing.T) {
	stubMetalHUDSupported(t, true)
	sc := newScreen(t, 720, 900, func(sc *screen, p kit.Palette) {
		ui.Column().Style(s.Width(s.Fill), s.Padding(20)).Children(func() {
			kit.SettingsCard(p.SurfaceRaised, func() { sc.ctl.LogsSummaryRows(p) })
			sc.ctl.SystemDebugAdvancedSection(p, p.SurfaceRaised)
		})
	})
	tx, dev := sc.h.Tx(), &sc.h.prefs.Developer
	sc.press(tx.LogsClearAction())
	sc.says(true, tx.LogsClearedAction())
	sc.Advance(2 * time.Second)
	sc.settle()
	sc.says(false, tx.LogsClearedAction())

	sc.says(false, tx.MetalHudLayoutTitle())
	sc.press(tx.MetalHudTitle())
	sc.press(tx.MetalHudLayoutFPS())
	if !dev.MetalHUD || MetalHUDLayoutSegment(dev.MetalHUDLayout) != 0 {
		t.Fatalf("the display is on %v with the layout %q", dev.MetalHUD, dev.MetalHUDLayout)
	}
	sc.press(tx.LayoutGuidesTitle())
	if !dev.LayoutGuides {
		t.Fatal("the switch of the layout guides does nothing")
	}
	sc.press(tx.ShortcutActionClientDebugCopy())
	sc.says(true, tx.ServerCopied())
	if sc.Clipboard() == "" {
		t.Fatal("nothing was copied")
	}
	sc.do(func() { sc.h.localTarget = false })
	sc.says(false, tx.DevSandboxTitle(), tx.DeveloperBundleTitle())
}

func TestServerUpdateIsAskedForWhileChatsWork(t *testing.T) {
	sc := newScreen(t, 1200, 760, func(sc *screen, p kit.Palette) { sc.ctl.RenderServerUpdateOverlay(p) })
	tx := sc.h.Tx()
	sc.h.serverDomain = "app"
	sc.h.updateSnap = ServerUpdateSnapshot{Outdated: true, ServerDomain: "old", ActiveTurns: 2}
	sc.do(func() { sc.ctl.NoteServerUpdateStatus("old") })
	sc.says(true, tx.ServerUpdateTitle())
	sc.Key(0, ui.KeyEscape)
	sc.settle()
	sc.says(false, tx.ServerUpdateTitle())
	if len(sc.h.updateStops) != 0 {
		t.Fatalf("Escape stopped the server: %v", sc.h.updateStops)
	}
	sc.do(func() { sc.ctl.ServerUpdate.UpdatePromptOpen = true })
	sc.press(tx.ServerUpdateNow())
	if len(sc.h.updateStops) != 1 || !sc.h.updateStops[0] {
		t.Fatalf("Restart Now stops the server with %v", sc.h.updateStops)
	}
}

// TestCapturePromptIsThrownAway has a finger push the offer to report a
// screenshot up and away.
func TestCapturePromptIsThrownAway(t *testing.T) {
	sc := newScreen(t, 393, 852, func(sc *screen, p kit.Palette) { sc.ctl.RenderMobileCapturePromptOverlay(p) })
	tx, shot := sc.h.Tx(), &sc.ctl.Feedback.Capture
	sc.h.desktop = false
	sc.SetPreferences(ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true})
	sc.do(func() { sc.ctl.OnMobileCaptureEvent("user_screenshot", sc.Now()) })
	at, ok := sc.Find(tx.FeedbackCapturePromptDesc())
	if !ok || !shot.CapturePromptVisible {
		t.Fatalf("no offer to report the screenshot: %q", sc.Texts())
	}
	sc.FingerDown(ui.Point{X: at.X + 20, Y: at.Y + 4})
	for i := range 6 {
		sc.Advance(8 * time.Millisecond)
		sc.FingerMove(ui.Point{X: at.X + 20, Y: at.Y + 4 - 14*float32(i+1)})
	}
	sc.FingerUp(ui.Point{X: at.X + 20, Y: at.Y - 80})
	sc.settle()
	if shot.CapturePromptVisible {
		t.Fatal("it is still there")
	}
}
