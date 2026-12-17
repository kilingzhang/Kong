package shell

import (
	"context"
	"testing"
	"time"
)

// awayRig is a Kong with a downloaded update, on a computer left alone for idle.
func awayRig(t *testing.T, idle time.Duration) (*fakeHost, *Controller, *fakeShellUpdaterBackend) {
	t.Helper()
	fh := newFakeHost()
	fh.appVersion = "0.3.0"
	fh.stateDir = t.TempDir()
	fh.prefs.Updates.Automation = "auto"
	ctl := New(fh)
	fb := &fakeShellUpdaterBackend{enabled: true}
	ctl.Updater.Backend = fb
	ctl.Updater.DispatchMain = func(fn func()) { fn() }
	ctl.Updater.IdleTime = func() time.Duration { return idle }
	ctl.Updater.Phase, ctl.Updater.StagedVersion = UpdatePhaseReady, "0.3.1"
	t.Cleanup(ctl.StopUpdaterRuntime)
	return fh, ctl, fb
}

// An automatic update installs by itself once the user is away, and never cuts
// anything off.
func TestAutomaticUpdateInstallsWhileAway(t *testing.T) {
	const away, here = updateAwayTime, time.Minute
	cases := []struct {
		name     string
		idle     time.Duration
		set      func(fh *fakeHost, ctl *Controller)
		restarts bool
	}{
		{"away", away, nil, true},
		{"at the computer", here, nil, false},
		{"screen locked", here, func(_ *fakeHost, ctl *Controller) { ctl.Updater.ScreenLocked = true }, true},
		{"session running", away, func(fh *fakeHost, _ *Controller) { fh.activeTurn = true }, false},
		{"screen watched from elsewhere", away, func(fh *fakeHost, _ *Controller) { fh.updateSnap.ScreenViewers = 1 }, false},
		{"computer controlled from elsewhere", away, func(fh *fakeHost, _ *Controller) { fh.updateSnap.ControlLeases = 1 }, false},
		{"another computer's screen open", away, func(fh *fakeHost, _ *Controller) { fh.residentRD = []TrayRemoteDesktopItem{{Key: "a"}} }, false},
		{"only notify", away, func(fh *fakeHost, _ *Controller) { fh.prefs.Updates.Automation = "check" }, false},
		{"checked by hand", away, func(fh *fakeHost, _ *Controller) { fh.prefs.Updates.Automation = "manual" }, false},
		{"still downloading", away, func(_ *fakeHost, ctl *Controller) { ctl.Updater.Phase = UpdatePhaseDownloading }, false},
		{"this version failed before", away, func(_ *fakeHost, ctl *Controller) { ctl.Updater.FailedVersion = "0.3.1" }, false},
		{"another version failed before", away, func(_ *fakeHost, ctl *Controller) { ctl.Updater.FailedVersion = "0.3.0" }, true},
		{"asked to apply when idle", here, func(fh *fakeHost, ctl *Controller) {
			fh.prefs.Updates.Automation, ctl.Updater.ApplyWhenIdle = "check", true
		}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fh, ctl, fb := awayRig(t, tc.idle)
			if tc.set != nil {
				tc.set(fh, ctl)
			}
			ctl.MaybeApplyUpdateWhenIdle()
			if restarted := fb.relaunched == 1; restarted != tc.restarts {
				t.Fatalf("restarted %d times, want a restart: %v", fb.relaunched, tc.restarts)
			}
			// What waits looks again by itself; what needs a click does not.
			waits := !tc.restarts && ctl.Updater.Phase == UpdatePhaseReady && ctl.installsWhileAway()
			if armed := ctl.Updater.RestartTimer != nil; armed != waits {
				t.Fatalf("looks again = %v, want %v", armed, waits)
			}
		})
	}
}

// A download that finishes while nobody is there needs no session event and no
// click to install.
func TestDownloadFinishedWhileAwayInstalls(t *testing.T) {
	_, ctl, fb := awayRig(t, time.Hour)
	ctl.Updater.Phase, ctl.Updater.StagedVersion = UpdatePhaseIdle, ""
	done := make(chan func(), 8)
	ctl.Updater.DispatchMain = func(fn func()) { done <- fn }
	fb.checkFn = func(context.Context) (*UpdateCandidate, error) { return &UpdateCandidate{Version: "0.3.1"}, nil }
	ctl.runUpdateCheck(false)
	for fb.relaunched == 0 {
		select {
		case fn := <-done:
			fn()
		case <-time.After(5 * time.Second):
			t.Fatalf("the update waits for a click, phase %v", ctl.Updater.Phase)
		}
	}
}

// Waiting work lets the update through when it ends, without the timer.
func TestUpdateInstallsWhenTheSessionEnds(t *testing.T) {
	fh, ctl, fb := awayRig(t, time.Hour)
	fh.activeTurn = true
	ctl.MaybeApplyUpdateWhenIdle()
	fh.activeTurn = false
	ctl.MaybeApplyUpdateWhenIdle()
	if fb.relaunched != 1 {
		t.Fatalf("restarted %d times after the session ended", fb.relaunched)
	}
}

// Kong comes back from an update the way it was, once, and a version that did
// not install waits for a click.
func TestKongReturnsFromAnUpdateTheWayItWas(t *testing.T) {
	fh, ctl, _ := awayRig(t, time.Hour)
	if _, updated := ctl.TakeUpdateReturn(); updated {
		t.Fatal("a normal start looks like a return from an update")
	}
	fh.backgrounded = true
	ctl.MaybeApplyUpdateWhenIdle()

	next := New(fh)
	fh.appVersion = "0.3.1"
	back, updated := next.TakeUpdateReturn()
	if !updated || back.Window || back.Screensaver || next.Updater.FailedVersion != "" {
		t.Fatalf("came back as %+v (updated %v, failed %q)", back, updated, next.Updater.FailedVersion)
	}
	if _, again := next.TakeUpdateReturn(); again {
		t.Fatal("the start after that still looks like a return from an update")
	}

	fh.backgrounded, ctl.Screensaver.Open = false, true
	ctl.relaunchForUpdate()
	fh.appVersion = "0.3.0"
	back, updated = next.TakeUpdateReturn()
	if !updated || !back.Window || !back.Screensaver || next.Updater.FailedVersion != "0.3.1" {
		t.Fatalf("came back as %+v (updated %v, failed %q)", back, updated, next.Updater.FailedVersion)
	}
}

// The texts promise what will happen, and the notice only stays when it needs a
// click.
func TestReadyUpdateSaysHowItInstalls(t *testing.T) {
	fh, ctl, _ := awayRig(t, time.Minute)
	tx := fh.Messages(nil)
	ctl.postUpdatePillForPhase()
	if toast := ctl.Notices.Toast; toast == nil || toast.Body != tx.UpdatesPillAway() || toast.Persist || toast.OnAction == nil {
		t.Fatalf("notice of an automatic update: %+v", toast)
	}
	if got := ctl.UpdateStatusDetail(tx); got != tx.UpdatesStatusReadyAway("0.3.1") {
		t.Fatalf("settings say %q", got)
	}
	ctl.ClearActivity(UpdatePillID)
	fh.prefs.Updates.Automation = "check"
	ctl.postUpdatePillForPhase()
	if toast := ctl.Notices.Toast; toast == nil || toast.Body != tx.UpdatesPillReadyBody() || !toast.Persist {
		t.Fatalf("notice of an update that needs a click: %+v", toast)
	}
}
