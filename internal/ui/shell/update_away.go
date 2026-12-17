package shell

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/egoist/mygo"
	"kong/internal/pathfmt"
)

const (
	// updateAwayTime is how long nobody has to touch the computer before a
	// downloaded update restarts Kong by itself. A locked screen counts at once.
	updateAwayTime = 5 * time.Minute
	// updateHeldRecheck is how soon Kong looks again while work holds the restart.
	updateHeldRecheck = time.Minute
)

// installsWhileAway reports whether the downloaded update needs no click:
// updates are automatic, and this version did not already fail to install.
func (ctl *Controller) installsWhileAway() bool {
	u := &ctl.Updater
	return ctl.host.Prefs().Updates.Automation == "auto" && (u.FailedVersion == "" || u.FailedVersion != u.StagedVersion)
}

// MaybeApplyUpdateWhenIdle restarts into a downloaded update once nothing holds
// it. Sessions call it whenever their work ends.
func (ctl *Controller) MaybeApplyUpdateWhenIdle() { ctl.applyStagedUpdate() }

// applyStagedUpdate restarts into the downloaded update if it may now, and
// otherwise looks again later. An update the user asked to apply when idle
// waits only for running work; an automatic one also waits until they are away.
func (ctl *Controller) applyStagedUpdate() bool {
	u := &ctl.Updater
	if u.RestartTimer != nil {
		u.RestartTimer.Stop()
		u.RestartTimer = nil
	}
	if u.Phase != UpdatePhaseReady || !u.ApplyWhenIdle && !ctl.installsWhileAway() {
		return false
	}
	wait := time.Duration(0)
	if !u.ApplyWhenIdle && !u.ScreenLocked {
		wait = updateAwayTime - ctl.userIdleTime()
	}
	if wait <= 0 && !ctl.restartInterrupts() {
		ctl.relaunchForUpdate()
		return true
	}
	if wait <= 0 {
		wait = updateHeldRecheck
	}
	u.RestartTimer = time.AfterFunc(wait, func() {
		ctl.runOnUpdaterMain(ctl.MaybeApplyUpdateWhenIdle)
	})
	return false
}

// restartInterrupts reports whether restarting Kong would cut something off: a
// running session, somebody on this computer's screen, or an open screen of
// another computer, which closes with Kong.
func (ctl *Controller) restartInterrupts() bool {
	snap := ctl.host.ServerUpdateSnapshot()
	return ctl.host.HasActiveLocalAgentTurn() || snap.ScreenViewers > 0 || snap.ControlLeases > 0 ||
		len(ctl.host.ResidentRemoteDesktops()) > 0
}

func (ctl *Controller) userIdleTime() time.Duration {
	if ctl.Updater.IdleTime != nil {
		return ctl.Updater.IdleTime()
	}
	if !ctl.host.RuntimeReady() {
		return 0
	}
	return mygo.Power.IdleTime()
}

// watchScreenLock lets a waiting update install as soon as the screen is locked.
func (ctl *Controller) watchScreenLock() {
	u := &ctl.Updater
	if u.LockOff != nil {
		return
	}
	lock := mygo.Power.OnLockScreen(func() {
		ctl.runOnUpdaterMain(func() {
			u.ScreenLocked = true
			ctl.MaybeApplyUpdateWhenIdle()
		})
	})
	unlock := mygo.Power.OnUnlockScreen(func() {
		ctl.runOnUpdaterMain(func() { u.ScreenLocked = false })
	})
	u.LockOff = func() { lock(); unlock() }
}

// UpdateReturn is what Kong leaves for its next start when it restarts into an
// update, so that it comes back the way it was.
type UpdateReturn struct {
	Version     string `json:"version"`
	Window      bool   `json:"window"`
	Screensaver bool   `json:"screensaver,omitempty"`
}

func (ctl *Controller) updateReturnPath() string {
	dir := ctl.host.ServerStateDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "update-return.json")
}

func (ctl *Controller) saveUpdateReturn() {
	path := ctl.updateReturnPath()
	if path == "" {
		return
	}
	data, err := json.Marshal(UpdateReturn{
		Version: ctl.Updater.StagedVersion, Window: !ctl.host.IsBackgrounded(), Screensaver: ctl.Screensaver.Open,
	})
	if err == nil {
		err = pathfmt.WriteFileAtomic(path, data, 0o600)
	}
	if err != nil {
		log.Printf("Update: remember how Kong was: %v", err)
	}
}

// TakeUpdateReturn reports how Kong was when it restarted into an update, once.
// A version that is not the running one now did not install: it waits for a
// click from then on, rather than restarting Kong again and again.
func (ctl *Controller) TakeUpdateReturn() (UpdateReturn, bool) {
	path := ctl.updateReturnPath()
	if path == "" {
		return UpdateReturn{}, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return UpdateReturn{}, false
	}
	_ = os.Remove(path)
	var back UpdateReturn
	if json.Unmarshal(data, &back) != nil {
		return UpdateReturn{}, false
	}
	if back.Version != ctl.AppVersion() {
		ctl.Updater.FailedVersion = back.Version
	}
	return back, true
}
