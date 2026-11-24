package main

import (
	"context"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/kongd"
	"kong/internal/workbench"
	"kong/locales"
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
	if a.updater.backend != nil {
		return a.updater.backend
	}
	return mygoUpdaterBackend{}
}

func (a *app) runOnUpdaterMain(fn func()) {
	if a.updater.dispatchMain != nil {
		a.updater.dispatchMain(fn)
		return
	}
	if a.runtimeReady {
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
	return kongd.Version
}

// startUpdaterRuntime syncs the update channel preference, arms the single-shot
// background check timer when automatic updates are enabled, and listens for
// system wake events to resume overdue checks with zero idle overhead.
func (a *app) startUpdaterRuntime() {
	b := a.updateBackend()
	b.SetPrereleases(a.prefs.Updates.Channel == "beta")
	if t, err := time.Parse(time.RFC3339, strings.TrimSpace(a.prefs.Updates.LastCheckedAt)); err == nil {
		a.updater.lastCheck = t
	}
	if a.updater.resumeOff == nil {
		a.updater.resumeOff = mygo.Power.OnResume(func() {
			a.runOnUpdaterMain(func() {
				a.autoCheckCLIRuntimesAsync()
				if a.prefs.Updates.Automation == "manual" || !a.updateBackend().Enabled() {
					return
				}
				if time.Since(a.updater.lastCheck) >= a.updateInterval() {
					a.runUpdateCheck(false)
				}
			})
		})
	}
	// Every application launch performs a check shortly after startup, even if
	// the previous check was recent.
	a.updater.startupCheck = true
	a.rescheduleAutoUpdateTimer()
}

// stopUpdaterRuntime tears down any scheduled update timer, wake subscription,
// and in-flight network request before application exit.
func (a *app) stopUpdaterRuntime() {
	if a.updater.timer != nil {
		a.updater.timer.Stop()
		a.updater.timer = nil
	}
	if a.updater.opCancel != nil {
		a.updater.opCancel()
		a.updater.opCancel = nil
	}
	if a.updater.resumeOff != nil {
		a.updater.resumeOff()
		a.updater.resumeOff = nil
	}
}

func (a *app) rescheduleAutoUpdateTimer() {
	if a.updater.timer != nil {
		a.updater.timer.Stop()
		a.updater.timer = nil
	}
	if os.Getenv("KONG_DISABLE_AUTO_UPDATE_CHECK") == "1" {
		return
	}
	if a.prefs.Updates.Automation == "manual" || !a.updateBackend().Enabled() {
		return
	}
	a.updater.timer = time.AfterFunc(a.autoUpdateDelay(), func() {
		a.runOnUpdaterMain(func() {
			a.updater.startupCheck = false
			if a.prefs.Updates.Automation == "manual" || !a.updateBackend().Enabled() {
				return
			}
			if a.updater.phase == updatePhaseIdle || a.updater.phase == updatePhaseUpToDate || a.updater.phase == updatePhaseError {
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
		hours = defaultUpdateIntervalHours
	}
	hours = max(1, min(24, math.Round(hours)))
	return time.Duration(hours * float64(time.Hour))
}

// autoUpdateDelay returns how long the next automatic check should wait. The
// first check after launch runs shortly after startup regardless of the last
// check time; every later check honors the configured interval.
func (a *app) autoUpdateDelay() time.Duration {
	if a.updater.startupCheck || a.updater.lastCheck.IsZero() {
		return updateInitialCheckDelay
	}
	interval := a.updateInterval()
	if elapsed := time.Since(a.updater.lastCheck); elapsed < interval {
		return max(updateInitialCheckDelay, interval-elapsed)
	}
	return updateInitialCheckDelay
}

func (a *app) hasVisibleUpdateSurface() bool {
	// Settings can only show update feedback on its Updates page; a main
	// window behind Settings does not count, or the pill would appear where
	// the user cannot see it.
	if a.settingsWin != nil && !a.settingsWin.IsDestroyed() && mygo.FocusedWindow() == a.settingsWin {
		return a.effectiveSettingsTarget() == localServerID &&
			a.settings.selected >= 0 && a.settings.selected < len(settingsCategories) &&
			settingsCategories[a.settings.selected].id == "general" && a.settings.subpage == "updates"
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
	a.settings.navigate(settingsCategoryIndex("general"))
	a.settings.navigateSubpage("updates")
	a.shortcutSettingsDidNavigate()
	if a.runtimeReady {
		a.openSettings()
	}
	a.invalidateAllWindows()
}

// triggerTrayUpdateAction handles "Check for Updates…" / "Restart to Update…"
// clicks from the menu bar tray panel and fallback native tray menu.
func (a *app) triggerTrayUpdateAction() {
	if a.updater.phase == updatePhaseReady {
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
	if a.settingsWin != nil && !a.settingsWin.IsDestroyed() {
		return a.settingsWin
	}
	return nil
}

// checkForUpdatesInteractive runs a user-initiated check, ensuring feedback is
// shown via the active pill toast, Settings Updates card, or both.
func (a *app) checkForUpdatesInteractive(parent *mygo.Window) {
	a.ensureUpdateSurface()
	if a.updater.phase == updatePhaseReady {
		a.relaunchForUpdate()
		return
	}
	if a.updater.phase == updatePhaseDownloading {
		a.postUpdatePillForPhase()
		return
	}
	b := a.updateBackend()
	if !b.Enabled() {
		a.updater.phase = updatePhaseError
		a.updater.errKind = updateErrDisabled
		a.updater.errDetail = ""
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
			a.updater.phase = updatePhaseError
			a.updater.errKind = updateErrDisabled
			a.updater.errDetail = ""
			a.refreshUpdaterChrome()
			a.postUpdatePillForPhase()
		}
		return
	}
	if a.updater.phase == updatePhaseDownloading || a.updater.phase == updatePhaseReady {
		return
	}
	if a.updater.opCancel != nil {
		a.updater.opCancel()
		a.updater.opCancel = nil
	}
	a.updater.startupCheck = false
	a.updater.gen++
	gen := a.updater.gen
	ctx, cancel := context.WithTimeout(context.Background(), updateCheckTimeout)
	a.updater.opCancel = cancel

	b.SetPrereleases(a.prefs.Updates.Channel == "beta")
	a.updater.phase = updatePhaseChecking
	a.updater.errKind = updateErrNone
	a.updater.errDetail = ""
	a.refreshUpdaterChrome()
	if manual {
		a.postUpdatePillForPhase()
	}

	go func() {
		defer cancel()
		cand, err := b.Check(ctx)
		now := time.Now().UTC()
		a.runOnUpdaterMain(func() {
			if a.updater.gen != gen {
				return
			}
			a.updater.opCancel = nil
			a.updater.lastCheck = now
			a.prefs.Updates.LastCheckedAt = now.Format(time.RFC3339)
			a.preferencesChanged()

			if err != nil {
				a.updater.phase = updatePhaseError
				a.updater.errKind = updateErrCheck
				a.updater.errDetail = err.Error()
				a.refreshUpdaterChrome()
				if manual {
					a.postUpdatePillForPhase()
				}
				return
			}

			if cand == nil {
				a.updater.candidate = nil
				a.updater.availableVersion = ""
				a.updater.releaseNotes = ""
				a.updater.releaseDate = time.Time{}
				a.updater.phase = updatePhaseUpToDate
				a.refreshUpdaterChrome()
				if manual {
					a.postUpdatePillForPhase()
				}
				return
			}

			if !manual && a.prefs.Updates.SkippedVersion != "" && a.prefs.Updates.SkippedVersion == cand.Version {
				a.updater.candidate = cand
				a.updater.availableVersion = cand.Version
				a.updater.releaseNotes = cand.Notes
				a.updater.releaseDate = cand.Date
				a.updater.phase = updatePhaseIdle
				a.refreshUpdaterChrome()
				return
			}

			a.updater.candidate = cand
			a.updater.availableVersion = cand.Version
			a.updater.releaseNotes = cand.Notes
			a.updater.releaseDate = cand.Date
			a.updater.phase = updatePhaseAvailable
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
	cand := a.updater.candidate
	if cand == nil {
		a.checkForUpdatesInteractive(a.focusedOrMainWindow())
		return
	}
	if a.updater.phase == updatePhaseReady {
		a.relaunchForUpdate()
		return
	}
	if a.updater.phase == updatePhaseDownloading {
		return
	}
	if a.updater.opCancel != nil {
		a.updater.opCancel()
		a.updater.opCancel = nil
	}
	a.updater.gen++
	gen := a.updater.gen
	ctx, cancel := context.WithTimeout(context.Background(), updateInstallTimeout)
	a.updater.opCancel = cancel

	a.updater.phase = updatePhaseDownloading
	a.updater.progressPct = 0
	a.updater.errKind = updateErrNone
	a.updater.errDetail = ""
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
				if a.updater.gen != gen || a.updater.phase != updatePhaseDownloading {
					return
				}
				if a.updater.progressPct == pct {
					return
				}
				a.updater.progressPct = pct
				a.postUpdatePillForPhase()
				a.invalidateAllWindows()
			})
		})
		a.runOnUpdaterMain(func() {
			if a.updater.gen != gen {
				return
			}
			a.updater.opCancel = nil
			if err != nil {
				a.updater.phase = updatePhaseError
				a.updater.errKind = updateErrInstall
				a.updater.errDetail = err.Error()
				a.updater.applyWhenIdle = false
				a.refreshUpdaterChrome()
				a.postUpdatePillForPhase()
				return
			}
			a.updater.phase = updatePhaseReady
			a.updater.stagedVersion = cand.Version
			a.updater.progressPct = 100
			a.refreshUpdaterChrome()
			if a.updater.applyWhenIdle && !a.hasActiveAgentTurn() {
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
	if a.updater.phase != updatePhaseReady {
		return
	}
	a.flushComposerDraftsNow()
	a.stopUpdaterRuntime()
	a.allowQuit = true
	a.updateBackend().Relaunch()
}

func (a *app) skipAvailableUpdate() {
	ver := strings.TrimSpace(a.updater.availableVersion)
	if ver == "" {
		return
	}
	a.prefs.Updates.SkippedVersion = ver
	a.updater.phase = updatePhaseIdle
	a.preferencesChanged()
	a.ClearActivity(updatePillID)
	a.refreshUpdaterChrome()
	// Skipping clears the update pill and the sidebar icon; the toast confirms
	// which version was skipped so the disappearance is not ambiguous.
	a.queueToast("success", a.msg().UpdatesVersionSkippedFmt(ver), "")
}

func (a *app) acceptOrInstallUpdate(parent *mygo.Window) {
	switch a.updater.phase {
	case updatePhaseReady:
		a.relaunchForUpdate()
	case updatePhaseAvailable:
		a.downloadAndStageUpdate()
	default:
		a.checkForUpdatesInteractive(parent)
	}
}

func (a *app) acceptUpdateWhenIdle(parent *mygo.Window) {
	switch a.updater.phase {
	case updatePhaseReady:
		if !a.hasActiveAgentTurn() {
			a.relaunchForUpdate()
			return
		}
		a.updater.applyWhenIdle = true
		a.refreshUpdaterChrome()
		a.postUpdatePillForPhase()
	case updatePhaseAvailable:
		a.updater.applyWhenIdle = true
		a.downloadAndStageUpdate()
	case updatePhaseDownloading:
		a.updater.applyWhenIdle = true
		a.refreshUpdaterChrome()
	default:
		a.checkForUpdatesInteractive(parent)
	}
}

func (a *app) showUpdateStatus() {
	a.openUpdateSettings()
	a.postUpdatePillForPhase()
}

func (a *app) hasActiveAgentTurn() bool {
	if a.server.status.ActiveTurns > 0 {
		return true
	}
	for _, sess := range a.agent.index.Sessions {
		if agentSessionHasActiveWork(sess) {
			return true
		}
	}
	for _, sv := range a.agent.sessions {
		if sv != nil && (sv.status == "running" || sv.activeTurnID != "" || sv.isCompacting()) {
			return true
		}
	}
	return false
}

// maybeApplyUpdateWhenIdle relaunches an armed update once every coding
// session leaves the running/compacting state.
func (a *app) maybeApplyUpdateWhenIdle() {
	if !a.updater.applyWhenIdle || a.updater.phase != updatePhaseReady {
		return
	}
	if a.hasActiveAgentTurn() {
		return
	}
	a.relaunchForUpdate()
}

func (a *app) updatePreferencesChanged() {
	a.prefs.Updates.normalize()
	a.preferencesChanged()
	if a.settings.editingRemotePrefsID != "" {
		return
	}
	a.rescheduleAutoUpdateTimer()
	a.refreshUpdaterChrome()
}

func (a *app) updateChannelChanged() {
	a.prefs.Updates.normalize()
	a.prefs.Updates.SkippedVersion = ""
	if a.settings.editingRemotePrefsID != "" {
		a.preferencesChanged()
		return
	}
	a.updateBackend().SetPrereleases(a.prefs.Updates.Channel == "beta")
	if a.updater.phase == updatePhaseAvailable || a.updater.phase == updatePhaseUpToDate || a.updater.phase == updatePhaseError {
		a.updater.phase = updatePhaseIdle
		a.updater.errKind = updateErrNone
		a.updater.errDetail = ""
	}
	a.preferencesChanged()
	a.rescheduleAutoUpdateTimer()
	a.refreshUpdaterChrome()
	if a.runtimeReady {
		a.checkForUpdatesInteractive(a.settingsWin)
	}
}

func (a *app) refreshUpdaterChrome() {
	a.syncUpdateMenuItemLabel()
	a.syncTrayMenu()
	a.invalidateAllWindows()
}

func (a *app) syncUpdateMenuItemLabel() {
	item := a.updater.menuItem
	if item == nil {
		return
	}
	m := a.msg()
	if a.updater.phase == updatePhaseReady {
		item.SetLabel(m.MenuRestartToUpdate())
	} else {
		item.SetLabel(m.MenuCheckUpdates())
	}
}

func (a *app) checkUpdatesMenuItem() *mygo.MenuItem {
	m := a.msg()
	label := m.MenuCheckUpdates()
	if a.updater.phase == updatePhaseReady {
		label = m.MenuRestartToUpdate()
	}
	item := &mygo.MenuItem{
		ID:          "check-updates",
		Label:       label,
		Accelerator: a.shortcutMenuAccelerator("client.update.check"),
		Click: func(_ *mygo.MenuItem, w *mygo.Window) {
			if a.updater.phase == updatePhaseReady {
				a.relaunchForUpdate()
				return
			}
			a.checkForUpdatesInteractive(w)
		},
	}
	a.updater.menuItem = item
	return item
}

func (a *app) hasActiveUpdateToast() bool {
	a.notices.mu.Lock()
	defer a.notices.mu.Unlock()
	if a.notices.toast == nil || a.notices.toast.ID != updatePillID {
		return false
	}
	return a.notices.toast.Persist || !time.Now().After(a.notices.until)
}

func (a *app) syncUpdateActivityPill() {
	if !a.hasActiveUpdateToast() {
		return
	}
	a.postUpdatePillForPhase()
}

func (a *app) postUpdatePillForPhase() {
	tx := a.msg()
	switch a.updater.phase {
	case updatePhaseChecking:
		a.HandleActivity(ActivityEvent{
			ID:      updatePillID,
			Title:   tx.UpdatesPillChecking(),
			Status:  "loading",
			Persist: true,
		})
	case updatePhaseUpToDate:
		a.HandleActivity(ActivityEvent{
			ID:      updatePillID,
			Title:   tx.UpdatesPillUpToDate(),
			Body:    tx.UpdatesPillUpToDateBody(a.appVersion()),
			Status:  "success",
			Persist: false,
		})
	case updatePhaseAvailable:
		a.HandleActivity(ActivityEvent{
			ID:               updatePillID,
			Title:            tx.UpdatesPillAvailable(a.updater.availableVersion),
			Body:             plainUpdateNotesSummary(a.updater.releaseNotes),
			Status:           "available",
			ActionLabel:      tx.UpdatesActionDownload(),
			KeepOpenOnAction: true,
			OnAction:         a.downloadAndStageUpdate,
			Persist:          true,
		})
	case updatePhaseDownloading:
		pct := float64(a.updater.progressPct)
		a.HandleActivity(ActivityEvent{
			ID:       updatePillID,
			Title:    tx.UpdatesPillDownloading(a.updater.availableVersion),
			Status:   "progress",
			Progress: &pct,
			Persist:  true,
		})
	case updatePhaseReady:
		ver := a.updater.stagedVersion
		if ver == "" {
			ver = a.updater.availableVersion
		}
		body := tx.UpdatesPillReadyBody()
		if a.updater.applyWhenIdle {
			body = tx.UpdatesPillIdleArmed()
		}
		a.HandleActivity(ActivityEvent{
			ID:          updatePillID,
			Title:       tx.UpdatesPillReady(ver),
			Body:        body,
			Status:      "success",
			ActionLabel: tx.UpdatesActionRelaunch(),
			OnAction:    a.relaunchForUpdate,
			Persist:     true,
		})
	case updatePhaseError:
		switch a.updater.errKind {
		case updateErrDisabled:
			a.HandleActivity(ActivityEvent{
				ID:      updatePillID,
				Title:   tx.UpdatesPillDevTitle(),
				Body:    tx.UpdatesStatusDevDisabled(),
				Status:  "danger",
				Persist: false,
			})
		case updateErrCheck:
			a.HandleActivity(ActivityEvent{
				ID:               updatePillID,
				Title:            tx.UpdatesPillErrorTitle(),
				Body:             a.updateErrorDetail(tx),
				Status:           "danger",
				ActionLabel:      tx.UpdatesActionRetry(),
				KeepOpenOnAction: true,
				OnAction:         func() { a.checkForUpdatesInteractive(a.focusedOrMainWindow()) },
				Persist:          true,
			})
		case updateErrInstall:
			a.HandleActivity(ActivityEvent{
				ID:               updatePillID,
				Title:            tx.UpdatesPillErrorTitle(),
				Body:             a.updateErrorDetail(tx),
				Status:           "danger",
				ActionLabel:      tx.UpdatesActionRetry(),
				KeepOpenOnAction: true,
				OnAction:         a.downloadAndStageUpdate,
				Persist:          true,
			})
		}
	}
}

func (a *app) updateErrorDetail(tx locales.Messages) string {
	switch a.updater.errKind {
	case updateErrDisabled:
		return tx.UpdatesStatusDevDisabled()
	case updateErrCheck:
		return displayHomeText(tx.UpdatesStatusErrorCheck(a.updater.errDetail))
	case updateErrInstall:
		return displayHomeText(tx.UpdatesStatusErrorInstall(a.updater.errDetail))
	default:
		return displayHomeText(a.updater.errDetail)
	}
}

func (a *app) updateStatusDetail(tx locales.Messages) string {
	switch a.updater.phase {
	case updatePhaseChecking:
		return tx.UpdatesStatusChecking()
	case updatePhaseAvailable:
		return tx.UpdatesStatusAvailable(a.updater.availableVersion)
	case updatePhaseDownloading:
		return tx.UpdatesStatusDownloading(a.updater.availableVersion, a.updater.progressPct)
	case updatePhaseReady:
		ver := a.updater.stagedVersion
		if ver == "" {
			ver = a.updater.availableVersion
		}
		if a.updater.applyWhenIdle {
			return tx.UpdatesStatusReadyIdle(ver)
		}
		return tx.UpdatesStatusReady(ver)
	case updatePhaseError:
		return a.updateErrorDetail(tx)
	case updatePhaseUpToDate:
		if ts := a.formattedLastChecked(); ts != "" {
			return tx.UpdatesStatusLastChecked(ts)
		}
		return tx.UpdatesStatusUpToDate()
	default:
		if !a.updateBackend().Enabled() {
			return tx.UpdatesStatusDevDisabled()
		}
		if ts := a.formattedLastChecked(); ts != "" {
			return tx.UpdatesStatusLastChecked(ts)
		}
		if a.prefs.Updates.Automation == "manual" {
			return tx.UpdatesStatusManualIdle()
		}
		return tx.UpdatesStatusNeverChecked()
	}
}

func (a *app) formattedLastChecked() string {
	t := a.updater.lastCheck
	if t.IsZero() && a.prefs.Updates.LastCheckedAt != "" {
		if parsed, err := time.Parse(time.RFC3339, a.prefs.Updates.LastCheckedAt); err == nil {
			t = parsed
		}
	}
	if t.IsZero() {
		return ""
	}
	return t.Local().Format("2006-01-02 15:04")
}

func updateAutomationOptions(tx locales.Messages) []selectOption {
	return []selectOption{
		{Value: "auto", Label: tx.UpdatesAutoDownload()},
		{Value: "check", Label: tx.UpdatesAutoNotify()},
		{Value: "manual", Label: tx.UpdatesAutoManual()},
	}
}

func updateChannelOptions(tx locales.Messages) []selectOption {
	return []selectOption{
		{Value: "stable", Label: tx.UpdatesChannelStable()},
		{Value: "beta", Label: tx.UpdatesChannelBeta()},
	}
}

func (a *app) updatesSubpageSettings(c *ui.Context, p uiPalette, card ui.Color) {
	tx := a.tx(c)
	settingsHeading(c, p, tx.UpdatesHeading(), true)
	a.renderUpdatesSettingsCard(c, p, card)
}

func (a *app) updaterMarkdownOptions(c *ui.Context, p uiPalette) *markdown.Options {
	dark := c.Theme().Dark
	slot := &a.updater.mdOptsLight
	if dark {
		slot = &a.updater.mdOptsDark
	}
	if *slot == nil {
		*slot = &markdown.Options{
			Reveal:         agentInstantReveal,
			ShareSelection: false,
		}
	}
	opts := *slot
	updServices := c.Services()
	updTx := a.tx(c)
	a.configureMarkdownRichTokens(opts, func() ui.Services { return updServices }, func() locales.Messages { return updTx }, dark, p)
	opts.Reveal = agentInstantReveal
	tones := a.agentChatTones(c.Theme(), p)
	opts.Theme = &markdown.Theme{
		Font:                a.uiFontFamily(),
		CodeFont:            a.monoFontFamily(),
		FontSize:            12,
		LineHeight:          1.45,
		CodeLineHeight:      1.4,
		CodeSize:            0.9,
		Text:                tones.Secondary,
		Strong:              p.Text,
		Muted:               p.Muted,
		Link:                p.Accent,
		Code:                p.Text,
		CodeBackground:      tones.CardBg,
		CodeBlockBackground: tones.CardBg,
		CodeBlockBorder:     tones.CardBorder,
		CodeBlockRadius:     8,
		CodeBlockPadding:    0.7,
		BlockSpacing:        0.45,
		ItemSpacing:         0.2,
		ListIndent:          1.25,
		QuoteBar:            p.Accent.Alpha(0.55),
		QuoteText:           p.Muted,
	}
	return opts
}

func (a *app) renderUpdatesSettingsCard(c *ui.Context, p uiPalette, card ui.Color) {
	tx := a.tx(c)
	target, prefs := a.targetSettingsPrefs()
	u := &prefs.Updates
	commitUpdates := func() {
		a.withTargetSettingsAction(target, a.updatePreferencesChanged)
	}
	settingsCard(c, card, func() {
		if target != localServerID {
			a.refreshRemoteDeviceStatusAsync(target, false)
			devLabel := a.serverLabel(target)
			remoteVer := ""
			if r := a.remoteDeviceSettings(target); r != nil && strings.TrimSpace(r.status.Version) != "" {
				remoteVer = strings.TrimSpace(r.status.Version)
			}
			title := devLabel
			if remoteVer != "" {
				title = tx.UpdatesCurrentVersion(remoteVer)
			}
			settingsRow(c, p, title, tx.SettingsTargetLocalMacOnly(devLabel), nil)
		} else {
			settingsRow(c, p, tx.UpdatesCurrentVersion(a.appVersion()), a.updateStatusDetail(tx), func() {
				ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
					switch a.updater.phase {
					case updatePhaseChecking:
						renderPixelOrbitSpinner(c, 13, c.Theme().Dark, p, a.agentMotionDisabled(c))
						settingsButton(c, "updates-primary-action", p, tx.UpdatesActionChecking()).Disabled(true)
					case updatePhaseDownloading:
						settingsButton(c, "updates-primary-action", p, tx.UpdatesActionDownloading()).Disabled(true)
					case updatePhaseAvailable:
						if a.prefs.Updates.SkippedVersion != a.updater.availableVersion && a.updater.availableVersion != "" {
							settingsButton(c, "updates-skip-version", p, tx.UpdatesActionSkip()).OnClick(a.skipAvailableUpdate)
						}
						settingsPrimaryButton(c, "updates-primary-action", p, tx.UpdatesActionDownload()).OnClick(a.downloadAndStageUpdate)
					case updatePhaseReady:
						if a.hasActiveAgentTurn() && !a.updater.applyWhenIdle {
							settingsButton(c, "updates-relaunch-now", p, tx.UpdatesActionRelaunch()).OnClick(a.relaunchForUpdate)
							settingsPrimaryButton(c, "updates-primary-action", p, tx.UpdatesActionWhenIdle()).OnClick(func() {
								a.acceptUpdateWhenIdle(a.settingsWin)
							})
						} else {
							settingsPrimaryButton(c, "updates-primary-action", p, tx.UpdatesActionRelaunch()).OnClick(a.relaunchForUpdate)
						}
					case updatePhaseError:
						switch a.updater.errKind {
						case updateErrInstall:
							settingsButton(c, "updates-primary-action", p, tx.UpdatesActionRetry()).OnClick(a.downloadAndStageUpdate)
						case updateErrCheck:
							settingsButton(c, "updates-primary-action", p, tx.UpdatesActionRetry()).OnClick(func() { a.checkForUpdatesInteractive(a.settingsWin) })
						default:
							settingsButton(c, "updates-primary-action", p, tx.UpdatesActionCheck()).OnClick(func() { a.checkForUpdatesInteractive(a.settingsWin) })
						}
					default:
						settingsButton(c, "updates-primary-action", p, tx.UpdatesActionCheck()).OnClick(func() { a.checkForUpdatesInteractive(a.settingsWin) })
					}
				})
			})
			if a.updater.phase == updatePhaseDownloading {
				applyCollapseTransition(c, ui.Box(c.Key("updates-download-bar-wrap")).FillWidth().Padding(0, 0, 10, 0)).Children(func() {
					pct := float32(max(2, min(100, a.updater.progressPct))) / 100.0
					renderHD2DDitherProgressBar(c, "updates-download-bar", 7, pct, c.Theme().Dark, p, ui.Color{}, a.agentMotionDisabled(c))
				})
			}
			if (a.updater.phase == updatePhaseAvailable || a.updater.phase == updatePhaseReady) && strings.TrimSpace(a.updater.releaseNotes) != "" {
				notesVer := a.updater.availableVersion
				if notesVer == "" {
					notesVer = a.updater.stagedVersion
				}
				_, _, _, _, _, trackColor, _, _ := settingsSurfacesFor(c.Theme())
				settingsRule(c, p)
				applyCollapseTransition(c, ui.Column(c.Key("updates-release-notes")).Padding(10, 0).Gap(6)).Children(func() {
					ui.Text(c, tx.UpdatesReleaseNotesHeading(notesVer)).FontSize(12).FontWeight(600).TextColor(p.Text)
					ui.Box(c).FillWidth().MaxHeight(160).Radius(8).Padding(8, 10).Background(trackColor).Border(1, c.Theme().Text.Alpha(.08)).Children(func() {
						ui.Scroll(c.Key("updates-release-notes-scroll")).FillWidth().MaxHeight(144).Children(func() {
							workbench.RenderMarkdown(c, strings.TrimSpace(a.updater.releaseNotes), a.updaterMarkdownOptions(c, p), false)
						})
					})
				})
			}
		}
		settingsRule(c, p)
		settingsRow(c, p, tx.UpdatesAutoLabel(), tx.UpdatesAutoDesc(), func() {
			settingsSelect(c.Key("updates-automation"), &u.Automation, updateAutomationOptions(tx)).
				MinWidth(190).Label(tx.UpdatesAutoLabel()).OnChange(commitUpdates)
		})
		if u.Automation != "manual" {
			settingsRule(c, p)
			settingsRow(c, p, tx.UpdatesIntervalLabel(), tx.UpdatesIntervalDesc(), func() {
				numW := float32(104)
				numH := workspaceControlSize(c, 28)
				if usesTouchControls(c) {
					numW = 136
					numH = max(numH, 40)
				}
				ui.NumberInput(c.Key("updates-interval-hours"), &u.IntervalHours, 1, 24, 1).
					Width(numW).Height(numH).Label(tx.UpdatesIntervalLabel()).OnChange(func() {
					a.touchHapticSelection(c)
					commitUpdates()
				})
			})
		}
		settingsRule(c, p)
		settingsRow(c, p, tx.UpdatesChannelLabel(), tx.UpdatesChannelDesc(), func() {
			settingsSelect(c.Key("updates-channel"), &u.Channel, updateChannelOptions(tx)).
				MinWidth(160).Label(tx.UpdatesChannelLabel()).OnChange(func() {
				a.withTargetSettingsAction(target, a.updateChannelChanged)
			})
		})
	})
}

func plainUpdateNotesSummary(notes string) string {
	notes = strings.TrimSpace(notes)
	if notes == "" {
		return ""
	}
	repl := strings.NewReplacer("**", "", "__", "", "`", "")
	var parts []string
	for _, line := range strings.Split(notes, "\n") {
		line = strings.TrimSpace(line)
		line = strings.TrimLeft(line, "#*-• ")
		line = strings.TrimSpace(repl.Replace(line))
		if line != "" {
			parts = append(parts, line)
		}
	}
	return strings.Join(parts, " · ")
}

func (a *app) renderSidebarUpdateButton(c *ui.Context, t *ui.Theme, p uiPalette, tx locales.Messages) {
	phase := a.updater.phase
	var label string
	var onClick func()
	switch phase {
	case updatePhaseAvailable:
		ver := strings.TrimSpace(a.updater.availableVersion)
		if ver == "" {
			return
		}
		label = tx.SidebarUpdateAvailable(ver)
		onClick = a.downloadAndStageUpdate
	case updatePhaseDownloading:
		ver := strings.TrimSpace(a.updater.availableVersion)
		pct := max(0, min(100, a.updater.progressPct))
		label = tx.SidebarUpdateDownloading(ver, strconv.Itoa(pct))
		onClick = a.showUpdateStatus
	case updatePhaseReady:
		ver := strings.TrimSpace(a.updater.stagedVersion)
		if ver == "" {
			ver = strings.TrimSpace(a.updater.availableVersion)
		}
		if a.updater.applyWhenIdle {
			label = tx.SidebarUpdateReadyIdle(ver)
			onClick = a.relaunchForUpdate
		} else if a.hasActiveAgentTurn() {
			label = tx.SidebarUpdateReady(ver)
			onClick = func() { a.acceptUpdateWhenIdle(a.focusedOrMainWindow()) }
		} else {
			label = tx.SidebarUpdateReady(ver)
			onClick = a.relaunchForUpdate
		}
	case updatePhaseError:
		if a.updater.errKind != updateErrInstall || a.updater.candidate == nil {
			return
		}
		ver := strings.TrimSpace(a.updater.availableVersion)
		if ver == "" {
			ver = strings.TrimSpace(a.updater.candidate.Version)
		}
		label = tx.SidebarUpdateRetry(ver)
		onClick = a.downloadAndStageUpdate
	default:
		return
	}

	disableMotion := a.agentMotionDisabled(c)
	btn := ui.ButtonBase(c.Key("sidebar-update-btn")).Size(32, 32).Radius(8).Center().
		Label(label).Tooltip(label)
	if !disableMotion {
		btn.Transition(ui.ElementTransition{
			Colors:       true,
			Duration:     160 * time.Millisecond,
			ExitDuration: 120 * time.Millisecond,
			Ease:         motionEaseOut,
			Enter:        &ui.Motion{Scale: 0.86, Opacity: 0},
			Exit:         &ui.Motion{Scale: 0.86, Opacity: 0},
		})
	}

	switch phase {
	case updatePhaseReady:
		if btn.Pressed() {
			btn.Background(p.Success.Alpha(0.26))
		} else if btn.Hovered() {
			btn.Background(p.Success.Alpha(0.20))
		} else {
			btn.Background(p.Success.Alpha(0.12))
		}
	case updatePhaseAvailable:
		if btn.Pressed() {
			btn.Background(p.Pressed)
		} else if btn.Hovered() {
			btn.Background(p.Hover)
		} else {
			btn.Background(p.Accent.Alpha(0.08))
		}
	case updatePhaseError:
		if btn.Pressed() {
			btn.Background(p.Pressed)
		} else if btn.Hovered() {
			btn.Background(p.Hover)
		} else {
			btn.Background(p.Warning.Alpha(0.10))
		}
	case updatePhaseDownloading:
		if btn.Pressed() {
			btn.Background(p.Pressed)
		} else if btn.Hovered() {
			btn.Background(p.Hover)
		}
	}

	applyInteractivePressScale(c, btn, 0.95, 0.92, disableMotion)
	btn.OnClick(onClick)

	btn.Children(func() {
		glyphBox := ui.Box(c.Key("sidebar-update-glyph")).Size(20, 20).Center().Shrink(0)
		if phase == updatePhaseReady {
			glyphBox.Draw(func(pt *ui.Painter, r ui.Rect) {
				drawHD2DGlow(pt, r.X+r.W*0.5, r.Y+r.H*0.5, r.W*0.72, p.Success, mapBoolFloat(t.Dark, 0.30, 0.20))
			})
		}
		glyphBox.Children(func() {
			switch phase {
			case updatePhaseAvailable:
				availCol := p.Accent.Alpha(0.88)
				if btn.Hovered() || btn.Pressed() {
					availCol = p.Accent
				}
				renderPixelStatusGlyph(c, "available", 14, availCol, t.Dark, p, true)
			case updatePhaseDownloading:
				targetPct := float32(max(4, min(100, a.updater.progressPct)))
				renderPixelProgressRing(c, "sidebar-update-pct", 15, targetPct, p.Accent, disableMotion)
			case updatePhaseReady:
				renderPixelStatusGlyph(c, "ready", 14, p.Success, t.Dark, p, true)
			case updatePhaseError:
				renderPixelStatusGlyph(c, "blocked", 14, p.Warning, t.Dark, p, true)
			}
		})
	})
}
