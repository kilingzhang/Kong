package main

import (
	"context"
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/client/prefs"
	"kong/internal/kongproto"
	settingsui "kong/internal/ui/settings"
	"math"
	"os"
	"strings"
	"sync"
	"time"
)

const (
	updatePillID            = "kong-app-update"
	updateInitialCheckDelay = 8 * time.Second
	updateCheckTimeout      = 30 * time.Second
	updateInstallTimeout    = 10 * time.Minute
)

type updatePhase int

const (
	updatePhaseIdle updatePhase = iota
	updatePhaseChecking
	updatePhaseAvailable
	updatePhaseDownloading
	updatePhaseReady
	updatePhaseUpToDate
	updatePhaseError
)

type updateErrKind string

const (
	updateErrNone     updateErrKind = ""
	updateErrDisabled updateErrKind = "disabled"
	updateErrCheck    updateErrKind = "check"
	updateErrInstall  updateErrKind = "install"
)

type updateCandidate struct {
	Version string
	Notes   string
	Date    time.Time
	install func(ctx context.Context, progress func(downloaded, total int64)) error
}

type updaterBackend interface {
	Enabled() bool
	SetPrereleases(on bool)
	Check(ctx context.Context) (*updateCandidate, error)
	Install(ctx context.Context, cand *updateCandidate, progress func(downloaded, total int64)) error
	Relaunch()
}

type mygoUpdaterBackend struct{}

func (mygoUpdaterBackend) Enabled() bool {
	return mygo.Updater.Enabled()
}

func (mygoUpdaterBackend) SetPrereleases(on bool) {
	mygo.Updater.SetPrereleases(on)
}

func (mygoUpdaterBackend) Check(ctx context.Context) (*updateCandidate, error) {
	up, err := mygo.Updater.Check(ctx)
	if err != nil {
		return nil, err
	}
	if up == nil {
		return nil, nil
	}
	return &updateCandidate{
		Version: up.Version,
		Notes:   up.Notes,
		Date:    up.Date,
		install: up.Install,
	}, nil
}

func (mygoUpdaterBackend) Install(ctx context.Context, cand *updateCandidate, progress func(downloaded, total int64)) error {
	if cand == nil || cand.install == nil {
		return fmt.Errorf("no update package to install")
	}
	return cand.install(ctx, progress)
}

func (mygoUpdaterBackend) Relaunch() {
	mygo.App.Relaunch()
}

type appUpdaterState struct {
	backend          updaterBackend
	dispatchMain     func(func())
	phase            updatePhase
	errKind          updateErrKind
	errDetail        string
	candidate        *updateCandidate
	availableVersion string
	releaseNotes     string
	releaseDate      time.Time
	stagedVersion    string
	progressPct      int
	applyWhenIdle    bool
	gen              uint64
	opCancel         context.CancelFunc
	timer            *time.Timer
	resumeOff        func()
	lastCheck        time.Time
	startupCheck     bool
	mdOptsLight      *markdown.Options
	mdOptsDark       *markdown.Options
	menuItem         *mygo.MenuItem
}

func (a *app) updateBackend() updaterBackend {
	if a.subsystems.updater.backend != nil {
		return a.subsystems.updater.backend
	}
	return mygoUpdaterBackend{}
}

func (a *app) runOnUpdaterMain(fn func()) {
	if a.subsystems.updater.dispatchMain != nil {
		a.subsystems.updater.dispatchMain(fn)
		return
	}
	if a.winLifecycle.runtimeReady {
		mygo.RunOnMain(fn)
		return
	}
	fn()
}

// appVersion returns the packaged bundle version when embedded, falling back
// to kongd.Version in local development or unit-test builds.
func (a *app) appVersion() string {
	if v := strings.TrimSpace(mygo.App.Version()); v != "" && v != "0.0.0" {
		return v
	}
	return kongproto.Version
}

// startUpdaterRuntime syncs the update channel preference, arms the single-shot
// background check timer when automatic updates are enabled, and listens for
// system wake events to resume overdue checks with zero idle overhead.
func (a *app) startUpdaterRuntime() {
	b := a.updateBackend()
	b.SetPrereleases(a.prefs.Updates.Channel == "beta")
	if t, err := time.Parse(time.RFC3339, strings.TrimSpace(a.prefs.Updates.LastCheckedAt)); err == nil {
		a.subsystems.updater.lastCheck = t
	}
	if a.subsystems.updater.resumeOff == nil {
		a.subsystems.updater.resumeOff = mygo.Power.OnResume(func() {
			a.runOnUpdaterMain(func() {
				a.autoCheckCLIRuntimesAsync()
				if a.prefs.Updates.Automation == "manual" || !a.updateBackend().Enabled() {
					return
				}
				if time.Since(a.subsystems.updater.lastCheck) >= a.updateInterval() {
					a.runUpdateCheck(false)
				}
			})
		})
	}
	// Every application launch performs a check shortly after startup, even if
	// the previous check was recent.
	a.subsystems.updater.startupCheck = true
	a.rescheduleAutoUpdateTimer()
}

// stopUpdaterRuntime tears down any scheduled update timer, wake subscription,
// and in-flight network request before application exit.
func (a *app) stopUpdaterRuntime() {
	if a.subsystems.updater.timer != nil {
		a.subsystems.updater.timer.Stop()
		a.subsystems.updater.timer = nil
	}
	if a.subsystems.updater.opCancel != nil {
		a.subsystems.updater.opCancel()
		a.subsystems.updater.opCancel = nil
	}
	if a.subsystems.updater.resumeOff != nil {
		a.subsystems.updater.resumeOff()
		a.subsystems.updater.resumeOff = nil
	}
}

func (a *app) rescheduleAutoUpdateTimer() {
	if a.subsystems.updater.timer != nil {
		a.subsystems.updater.timer.Stop()
		a.subsystems.updater.timer = nil
	}
	if os.Getenv("KONG_DISABLE_AUTO_UPDATE_CHECK") == "1" {
		return
	}
	if a.prefs.Updates.Automation == "manual" || !a.updateBackend().Enabled() {
		return
	}
	a.subsystems.updater.timer = time.AfterFunc(a.autoUpdateDelay(), func() {
		a.runOnUpdaterMain(func() {
			a.subsystems.updater.startupCheck = false
			if a.prefs.Updates.Automation == "manual" || !a.updateBackend().Enabled() {
				return
			}
			if a.subsystems.updater.phase == updatePhaseIdle || a.subsystems.updater.phase == updatePhaseUpToDate || a.subsystems.updater.phase == updatePhaseError {
				a.runUpdateCheck(false)
			}
			a.rescheduleAutoUpdateTimer()
		})
	})
}

// updateInterval is the user-configured gap between automatic checks.
func (a *app) updateInterval() time.Duration {
	hours := a.prefs.Updates.IntervalHours
	if hours <= 0 {
		hours = prefs.DefaultUpdateIntervalHours
	}
	hours = max(1, min(24, math.Round(hours)))
	return time.Duration(hours * float64(time.Hour))
}

// autoUpdateDelay returns how long the next automatic check should wait. The
// first check after launch runs shortly after startup regardless of the last
// check time; every later check honors the configured interval.
func (a *app) autoUpdateDelay() time.Duration {
	if a.subsystems.updater.startupCheck || a.subsystems.updater.lastCheck.IsZero() {
		return updateInitialCheckDelay
	}
	interval := a.updateInterval()
	if elapsed := time.Since(a.subsystems.updater.lastCheck); elapsed < interval {
		return max(updateInitialCheckDelay, interval-elapsed)
	}
	return updateInitialCheckDelay
}

func (a *app) hasVisibleUpdateSurface() bool {
	// Settings can show update feedback on General or its Updates subpage; a main
	// window behind Settings does not count, or the pill would appear where
	// the user cannot see it.
	if a.winLifecycle.settingsWin != nil && !a.winLifecycle.settingsWin.IsDestroyed() && mygo.FocusedWindow() == a.winLifecycle.settingsWin {
		return a.effectiveSettingsTarget() == localServerID &&
			a.settings.Nav.Selected >= 0 && a.settings.Nav.Selected < len(settingsui.Categories) &&
			settingsui.Categories[a.settings.Nav.Selected].ID == "general" &&
			(a.settings.Nav.Subpage == "" || a.settings.Nav.Subpage == "updates")
	}
	return a.win != nil && !a.win.IsDestroyed() && a.win.IsVisible()
}

// ensureUpdateSurface opens or navigates to the Updates card when no surface
// the user can see would report the result.
func (a *app) ensureUpdateSurface() {
	if !a.hasVisibleUpdateSurface() {
		a.openUpdateSettings()
	}
}

// openUpdateSettings focuses Settings directly on General -> Updates so
// menu, tray, and shortcut update checks always have a visible surface.
func (a *app) openUpdateSettings() {
	a.backgrounded = false
	a.updateDockVisibility()
	a.selectSettingsTargetDevice(localServerID)
	a.settings.Navigate(settingsui.CategoryIndex("general"))
	a.settings.NavigateSubpage("updates")
	a.shortcutSettingsDidNavigate()
	if a.winLifecycle.runtimeReady {
		a.openSettings()
	}
	a.invalidateAllWindows()
}

// triggerTrayUpdateAction handles "Check for Updates…" / "Restart to Update…"
// clicks from the menu bar tray panel and fallback native tray menu.
func (a *app) triggerTrayUpdateAction() {
	if a.subsystems.updater.phase == updatePhaseReady {
		a.relaunchForUpdate()
		return
	}
	a.ensureUpdateSurface()
	a.checkForUpdatesInteractive(a.focusedOrMainWindow())
}

func (a *app) focusedOrMainWindow() *mygo.Window {
	if w := mygo.FocusedWindow(); w != nil && !w.IsDestroyed() {
		return w
	}
	if a.win != nil && !a.win.IsDestroyed() {
		return a.win
	}
	if a.winLifecycle.settingsWin != nil && !a.winLifecycle.settingsWin.IsDestroyed() {
		return a.winLifecycle.settingsWin
	}
	return nil
}

// checkForUpdatesInteractive runs a user-initiated check, ensuring feedback is
// shown via the active pill toast, Settings Updates card, or both.
func (a *app) checkForUpdatesInteractive(parent *mygo.Window) {
	a.ensureUpdateSurface()
	if a.subsystems.updater.phase == updatePhaseReady {
		a.relaunchForUpdate()
		return
	}
	if a.subsystems.updater.phase == updatePhaseDownloading {
		a.postUpdatePillForPhase()
		return
	}
	b := a.updateBackend()
	if !b.Enabled() {
		a.subsystems.updater.phase = updatePhaseError
		a.subsystems.updater.errKind = updateErrDisabled
		a.subsystems.updater.errDetail = ""
		a.refreshUpdaterChrome()
		a.postUpdatePillForPhase()
		return
	}
	a.runUpdateCheck(true)
}

func (a *app) runUpdateCheck(manual bool) {
	b := a.updateBackend()
	if !b.Enabled() {
		if manual {
			a.subsystems.updater.phase = updatePhaseError
			a.subsystems.updater.errKind = updateErrDisabled
			a.subsystems.updater.errDetail = ""
			a.refreshUpdaterChrome()
			a.postUpdatePillForPhase()
		}
		return
	}
	if a.subsystems.updater.phase == updatePhaseDownloading || a.subsystems.updater.phase == updatePhaseReady {
		return
	}
	if a.subsystems.updater.opCancel != nil {
		a.subsystems.updater.opCancel()
		a.subsystems.updater.opCancel = nil
	}
	a.subsystems.updater.startupCheck = false
	a.subsystems.updater.gen++
	gen := a.subsystems.updater.gen
	ctx, cancel := context.WithTimeout(context.Background(), updateCheckTimeout)
	a.subsystems.updater.opCancel = cancel

	b.SetPrereleases(a.prefs.Updates.Channel == "beta")
	a.subsystems.updater.phase = updatePhaseChecking
	a.subsystems.updater.errKind = updateErrNone
	a.subsystems.updater.errDetail = ""
	a.refreshUpdaterChrome()
	if manual {
		a.postUpdatePillForPhase()
	}

	go func() {
		defer cancel()
		cand, err := b.Check(ctx)
		now := time.Now().UTC()
		a.runOnUpdaterMain(func() {
			if a.subsystems.updater.gen != gen {
				return
			}
			a.subsystems.updater.opCancel = nil
			a.subsystems.updater.lastCheck = now
			a.prefs.Updates.LastCheckedAt = now.Format(time.RFC3339)

			if err != nil {
				a.subsystems.updater.phase = updatePhaseError
				a.subsystems.updater.errKind = updateErrCheck
				a.subsystems.updater.errDetail = err.Error()
				a.refreshUpdaterChrome()
				if manual {
					a.postUpdatePillForPhase()
				}
				return
			}

			if cand == nil {
				a.subsystems.updater.candidate = nil
				a.subsystems.updater.availableVersion = ""
				a.subsystems.updater.releaseNotes = ""
				a.subsystems.updater.releaseDate = time.Time{}
				a.subsystems.updater.phase = updatePhaseUpToDate
				a.refreshUpdaterChrome()
				if manual {
					a.postUpdatePillForPhase()
				}
				return
			}

			if !manual && a.prefs.Updates.SkippedVersion != "" && a.prefs.Updates.SkippedVersion == cand.Version {
				a.subsystems.updater.candidate = cand
				a.subsystems.updater.availableVersion = cand.Version
				a.subsystems.updater.releaseNotes = cand.Notes
				a.subsystems.updater.releaseDate = cand.Date
				a.subsystems.updater.phase = updatePhaseIdle
				a.refreshUpdaterChrome()
				return
			}

			a.subsystems.updater.candidate = cand
			a.subsystems.updater.availableVersion = cand.Version
			a.subsystems.updater.releaseNotes = cand.Notes
			a.subsystems.updater.releaseDate = cand.Date
			a.subsystems.updater.phase = updatePhaseAvailable
			a.refreshUpdaterChrome()

			if a.prefs.Updates.Automation == "auto" {
				a.downloadAndStageUpdate()
				return
			}
			a.postUpdatePillForPhase()
		})
	}()
}

// downloadAndStageUpdate downloads, signature-verifies, and stages an
// available update bundle on disk, throttling progress updates to whole %.
func (a *app) downloadAndStageUpdate() {
	cand := a.subsystems.updater.candidate
	if cand == nil {
		a.checkForUpdatesInteractive(a.focusedOrMainWindow())
		return
	}
	if a.subsystems.updater.phase == updatePhaseReady {
		a.relaunchForUpdate()
		return
	}
	if a.subsystems.updater.phase == updatePhaseDownloading {
		return
	}
	if a.subsystems.updater.opCancel != nil {
		a.subsystems.updater.opCancel()
		a.subsystems.updater.opCancel = nil
	}
	a.subsystems.updater.gen++
	gen := a.subsystems.updater.gen
	ctx, cancel := context.WithTimeout(context.Background(), updateInstallTimeout)
	a.subsystems.updater.opCancel = cancel

	a.subsystems.updater.phase = updatePhaseDownloading
	a.subsystems.updater.progressPct = 0
	a.subsystems.updater.errKind = updateErrNone
	a.subsystems.updater.errDetail = ""
	a.refreshUpdaterChrome()
	a.postUpdatePillForPhase()

	b := a.updateBackend()
	var progressMu sync.Mutex
	lastPct := -1

	go func() {
		defer cancel()
		err := b.Install(ctx, cand, func(downloaded, total int64) {
			pct := 0
			if total > 0 {
				pct = int(math.Round(float64(downloaded) * 100 / float64(total)))
				pct = max(0, min(100, pct))
			}
			progressMu.Lock()
			changed := pct != lastPct
			if changed {
				lastPct = pct
			}
			progressMu.Unlock()
			if !changed {
				return
			}
			a.runOnUpdaterMain(func() {
				if a.subsystems.updater.gen != gen || a.subsystems.updater.phase != updatePhaseDownloading {
					return
				}
				if a.subsystems.updater.progressPct == pct {
					return
				}
				a.subsystems.updater.progressPct = pct
				a.postUpdatePillForPhase()
				a.invalidateAllWindows()
			})
		})
		a.runOnUpdaterMain(func() {
			if a.subsystems.updater.gen != gen {
				return
			}
			a.subsystems.updater.opCancel = nil
			if err != nil {
				a.subsystems.updater.phase = updatePhaseError
				a.subsystems.updater.errKind = updateErrInstall
				a.subsystems.updater.errDetail = err.Error()
				a.subsystems.updater.applyWhenIdle = false
				a.refreshUpdaterChrome()
				a.postUpdatePillForPhase()
				return
			}
			a.subsystems.updater.phase = updatePhaseReady
			a.subsystems.updater.stagedVersion = cand.Version
			a.subsystems.updater.progressPct = 100
			a.refreshUpdaterChrome()
			if a.subsystems.updater.applyWhenIdle && !a.hasActiveAgentTurn() {
				a.relaunchForUpdate()
				return
			}
			a.postUpdatePillForPhase()
		})
	}()
}

// relaunchForUpdate permits OnBeforeQuit to exit the tray-hosted app and
// relaunches into the staged update bundle.
func (a *app) relaunchForUpdate() {
	if a.subsystems.updater.phase != updatePhaseReady {
		return
	}
	a.flushComposerDraftsNow()
	a.stopUpdaterRuntime()
	a.allowQuit = true
	a.updateBackend().Relaunch()
}

func (a *app) skipAvailableUpdate() {
	ver := strings.TrimSpace(a.subsystems.updater.availableVersion)
	if ver == "" {
		return
	}
	a.prefs.Updates.SkippedVersion = ver
	a.subsystems.updater.phase = updatePhaseIdle
	a.preferencesChanged()
	a.ClearActivity(updatePillID)
	a.refreshUpdaterChrome()
	// Skipping clears the update pill and the sidebar icon; the toast confirms
	// which version was skipped so the disappearance is not ambiguous.
	a.queueToast("success", a.msg().UpdatesVersionSkippedFmt(ver), "")
}

func (a *app) acceptOrInstallUpdate(parent *mygo.Window) {
	switch a.subsystems.updater.phase {
	case updatePhaseReady:
		a.relaunchForUpdate()
	case updatePhaseAvailable:
		a.downloadAndStageUpdate()
	default:
		a.checkForUpdatesInteractive(parent)
	}
}

func (a *app) acceptUpdateWhenIdle(parent *mygo.Window) {
	switch a.subsystems.updater.phase {
	case updatePhaseReady:
		if !a.hasActiveAgentTurn() {
			a.relaunchForUpdate()
			return
		}
		a.subsystems.updater.applyWhenIdle = true
		a.refreshUpdaterChrome()
		a.postUpdatePillForPhase()
	case updatePhaseAvailable:
		a.subsystems.updater.applyWhenIdle = true
		a.downloadAndStageUpdate()
	case updatePhaseDownloading:
		a.subsystems.updater.applyWhenIdle = true
		a.refreshUpdaterChrome()
	default:
		a.checkForUpdatesInteractive(parent)
	}
}
