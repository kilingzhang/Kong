package shell

import (
	"context"
	"fmt"
	"math"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/client/prefs"
	"kong/internal/silence"
)

const (
	UpdatePillID            = "kong-app-update"
	updateInitialCheckDelay = 8 * time.Second
	updateCheckTimeout      = 30 * time.Second
	// updateInstallSilence is how long an update may go without data before
	// it fails. It also covers unpacking and checking what was downloaded.
	updateInstallSilence = 5 * time.Minute
)

type UpdatePhase int

const (
	UpdatePhaseIdle UpdatePhase = iota
	UpdatePhaseChecking
	UpdatePhaseAvailable
	UpdatePhaseDownloading
	UpdatePhaseReady
	UpdatePhaseUpToDate
	UpdatePhaseError
)

type UpdateErrKind string

const (
	UpdateErrNone     UpdateErrKind = ""
	UpdateErrDisabled UpdateErrKind = "disabled"
	UpdateErrCheck    UpdateErrKind = "check"
	UpdateErrInstall  UpdateErrKind = "install"
)

type UpdateCandidate struct {
	Version string
	Notes   string
	Date    time.Time
	Install func(ctx context.Context, progress func(downloaded, total int64)) error
}

type UpdaterBackend interface {
	Enabled() bool
	SetPrereleases(on bool)
	Check(ctx context.Context) (*UpdateCandidate, error)
	Install(ctx context.Context, cand *UpdateCandidate, progress func(downloaded, total int64)) error
	Relaunch()
}

type mygoUpdaterBackend struct{}

func (mygoUpdaterBackend) Enabled() bool {
	return mygo.Updater.Enabled()
}

func (mygoUpdaterBackend) SetPrereleases(on bool) {
	mygo.Updater.SetPrereleases(on)
}

func (mygoUpdaterBackend) Check(ctx context.Context) (*UpdateCandidate, error) {
	up, err := mygo.Updater.Check(ctx)
	if err != nil {
		return nil, err
	}
	if up == nil {
		return nil, nil
	}
	return &UpdateCandidate{
		Version: up.Version,
		Notes:   up.Notes,
		Date:    up.Date,
		Install: up.Install,
	}, nil
}

func (mygoUpdaterBackend) Install(ctx context.Context, cand *UpdateCandidate, progress func(downloaded, total int64)) error {
	if cand == nil || cand.Install == nil {
		return fmt.Errorf("no update package to install")
	}
	return cand.Install(ctx, progress)
}

func (mygoUpdaterBackend) Relaunch() {
	mygo.App.Relaunch()
}

type UpdaterState struct {
	Backend          UpdaterBackend
	DispatchMain     func(func())
	Phase            UpdatePhase
	ErrKind          UpdateErrKind
	ErrDetail        string
	Candidate        *UpdateCandidate
	AvailableVersion string
	ReleaseNotes     string
	ReleaseDate      time.Time
	StagedVersion    string
	ProgressPct      int
	ApplyWhenIdle    bool
	Gen              uint64
	OpCancel         context.CancelFunc
	Timer            *time.Timer
	RestartTimer     *time.Timer
	ResumeOff        func()
	LockOff          func()
	ScreenLocked     bool
	IdleTime         func() time.Duration // nil asks the system
	FailedVersion    string
	LastCheck        time.Time
	StartupCheck     bool
	MdOptsLight      *markdown.Options
	MdOptsDark       *markdown.Options
	MenuItem         *mygo.MenuItem
}

func (ctl *Controller) updateBackend() UpdaterBackend {
	if ctl.Updater.Backend != nil {
		return ctl.Updater.Backend
	}
	return mygoUpdaterBackend{}
}

func (ctl *Controller) runOnUpdaterMain(fn func()) {
	if ctl.Updater.DispatchMain != nil {
		ctl.Updater.DispatchMain(fn)
		return
	}
	if ctl.host.RuntimeReady() {
		mygo.RunOnMain(fn)
		return
	}
	fn()
}

// AppVersion returns the packaged bundle version when embedded, falling back
// to DefaultAppVersion in local development or unit-test builds.
func (ctl *Controller) AppVersion() string {
	if v := strings.TrimSpace(mygo.App.Version()); v != "" && v != "0.0.0" {
		return v
	}
	return ctl.host.DefaultAppVersion()
}

// StartUpdaterRuntime syncs the update channel preference, arms the single-shot
// background check timer when automatic updates are enabled, and listens for
// system wake events to resume overdue checks with zero idle overhead.
func (ctl *Controller) StartUpdaterRuntime() {
	b := ctl.updateBackend()
	upPrefs := &ctl.host.Prefs().Updates
	b.SetPrereleases(upPrefs.Channel == "beta")
	if t, err := time.Parse(time.RFC3339, strings.TrimSpace(upPrefs.LastCheckedAt)); err == nil {
		ctl.Updater.LastCheck = t
	}
	if ctl.Updater.ResumeOff == nil {
		ctl.Updater.ResumeOff = mygo.Power.OnResume(func() {
			ctl.runOnUpdaterMain(func() {
				ctl.host.OnPowerResumeCLICheck()
				if upPrefs.Automation == "manual" || !ctl.updateBackend().Enabled() {
					return
				}
				if time.Since(ctl.Updater.LastCheck) >= ctl.updateInterval() {
					ctl.runUpdateCheck(false)
				}
			})
		})
	}
	ctl.watchScreenLock()
	ctl.Updater.StartupCheck = true
	ctl.rescheduleAutoUpdateTimer()
}

// StopUpdaterRuntime tears down any scheduled update timer, wake subscription,
// and in-flight network request before application exit.
func (ctl *Controller) StopUpdaterRuntime() {
	if ctl.Updater.Timer != nil {
		ctl.Updater.Timer.Stop()
		ctl.Updater.Timer = nil
	}
	if ctl.Updater.OpCancel != nil {
		ctl.Updater.OpCancel()
		ctl.Updater.OpCancel = nil
	}
	if ctl.Updater.RestartTimer != nil {
		ctl.Updater.RestartTimer.Stop()
		ctl.Updater.RestartTimer = nil
	}
	if ctl.Updater.ResumeOff != nil {
		ctl.Updater.ResumeOff()
		ctl.Updater.ResumeOff = nil
	}
	if ctl.Updater.LockOff != nil {
		ctl.Updater.LockOff()
		ctl.Updater.LockOff = nil
	}
}

func (ctl *Controller) rescheduleAutoUpdateTimer() {
	if ctl.Updater.Timer != nil {
		ctl.Updater.Timer.Stop()
		ctl.Updater.Timer = nil
	}
	if os.Getenv("KONG_DISABLE_AUTO_UPDATE_CHECK") == "1" {
		return
	}
	if ctl.host.Prefs().Updates.Automation == "manual" || !ctl.updateBackend().Enabled() {
		return
	}
	ctl.Updater.Timer = time.AfterFunc(ctl.autoUpdateDelay(), func() {
		ctl.runOnUpdaterMain(func() {
			ctl.Updater.StartupCheck = false
			if ctl.host.Prefs().Updates.Automation == "manual" || !ctl.updateBackend().Enabled() {
				return
			}
			if ctl.Updater.Phase == UpdatePhaseIdle || ctl.Updater.Phase == UpdatePhaseUpToDate || ctl.Updater.Phase == UpdatePhaseError {
				ctl.runUpdateCheck(false)
			}
			ctl.rescheduleAutoUpdateTimer()
		})
	})
}

func (ctl *Controller) updateInterval() time.Duration {
	hours := ctl.host.Prefs().Updates.IntervalHours
	if hours <= 0 {
		hours = prefs.DefaultUpdateIntervalHours
	}
	hours = max(1, min(24, math.Round(hours)))
	return time.Duration(hours * float64(time.Hour))
}

func (ctl *Controller) autoUpdateDelay() time.Duration {
	if ctl.Updater.StartupCheck || ctl.Updater.LastCheck.IsZero() {
		return updateInitialCheckDelay
	}
	interval := ctl.updateInterval()
	if elapsed := time.Since(ctl.Updater.LastCheck); elapsed < interval {
		return max(updateInitialCheckDelay, interval-elapsed)
	}
	return updateInitialCheckDelay
}

func (ctl *Controller) HasVisibleUpdateSurface() bool {
	settingsWin := ctl.host.SettingsWindow()
	if settingsWin != nil && !settingsWin.IsDestroyed() && mygo.FocusedWindow() == settingsWin {
		return ctl.host.IsGeneralUpdateSettingsVisible()
	}
	mainWin := ctl.host.MainWindow()
	return mainWin != nil && !mainWin.IsDestroyed() && mainWin.IsVisible()
}

func (ctl *Controller) ensureUpdateSurface() {
	if !ctl.HasVisibleUpdateSurface() {
		ctl.OpenUpdateSettings()
	}
}

// OpenUpdateSettings focuses Settings directly on General -> Updates so
// menu, tray, and shortcut update checks always have a visible surface.
func (ctl *Controller) OpenUpdateSettings() {
	ctl.host.UnhideForSettings()
	ctl.host.NavigateToUpdateSettings()
	if ctl.host.RuntimeReady() {
		ctl.host.OpenSettingsOnPage()
	}
	ctl.host.InvalidateAllWindows()
}

// TriggerTrayUpdateAction handles "Check for Updates…" / "Restart to Update…"
// clicks from the menu bar tray panel and fallback native tray menu.
func (ctl *Controller) TriggerTrayUpdateAction() {
	if ctl.Updater.Phase == UpdatePhaseReady {
		ctl.relaunchForUpdate()
		return
	}
	ctl.ensureUpdateSurface()
	ctl.CheckForUpdatesInteractive(ctl.focusedOrMainWindow())
}

func (ctl *Controller) focusedOrMainWindow() *mygo.Window {
	if w := mygo.FocusedWindow(); w != nil && !w.IsDestroyed() {
		return w
	}
	if w := ctl.host.MainWindow(); w != nil && !w.IsDestroyed() {
		return w
	}
	if w := ctl.host.SettingsWindow(); w != nil && !w.IsDestroyed() {
		return w
	}
	return nil
}

// CheckForUpdatesInteractive runs a user-initiated check, ensuring feedback is
// shown via the active pill toast, Settings Updates card, or both.
func (ctl *Controller) CheckForUpdatesInteractive(_ *mygo.Window) {
	ctl.ensureUpdateSurface()
	if ctl.Updater.Phase == UpdatePhaseReady {
		ctl.relaunchForUpdate()
		return
	}
	if ctl.Updater.Phase == UpdatePhaseDownloading {
		ctl.postUpdatePillForPhase()
		return
	}
	b := ctl.updateBackend()
	if !b.Enabled() {
		ctl.Updater.Phase = UpdatePhaseError
		ctl.Updater.ErrKind = UpdateErrDisabled
		ctl.Updater.ErrDetail = ""
		ctl.refreshUpdaterChrome()
		ctl.postUpdatePillForPhase()
		return
	}
	ctl.runUpdateCheck(true)
}

func (ctl *Controller) runUpdateCheck(manual bool) {
	b := ctl.updateBackend()
	if !b.Enabled() {
		if manual {
			ctl.Updater.Phase = UpdatePhaseError
			ctl.Updater.ErrKind = UpdateErrDisabled
			ctl.Updater.ErrDetail = ""
			ctl.refreshUpdaterChrome()
			ctl.postUpdatePillForPhase()
		}
		return
	}
	if ctl.Updater.Phase == UpdatePhaseDownloading || ctl.Updater.Phase == UpdatePhaseReady {
		return
	}
	if ctl.Updater.OpCancel != nil {
		ctl.Updater.OpCancel()
		ctl.Updater.OpCancel = nil
	}
	ctl.Updater.StartupCheck = false
	ctl.Updater.Gen++
	gen := ctl.Updater.Gen
	ctx, cancel := context.WithTimeout(context.Background(), updateCheckTimeout)
	ctl.Updater.OpCancel = cancel

	upPrefs := &ctl.host.Prefs().Updates
	b.SetPrereleases(upPrefs.Channel == "beta")
	ctl.Updater.Phase = UpdatePhaseChecking
	ctl.Updater.ErrKind = UpdateErrNone
	ctl.Updater.ErrDetail = ""
	ctl.refreshUpdaterChrome()
	if manual {
		ctl.postUpdatePillForPhase()
	}

	go func() {
		defer cancel()
		cand, err := b.Check(ctx)
		now := time.Now().UTC()
		ctl.runOnUpdaterMain(func() {
			if ctl.Updater.Gen != gen {
				return
			}
			ctl.Updater.OpCancel = nil
			ctl.Updater.LastCheck = now
			upPrefs.LastCheckedAt = now.Format(time.RFC3339)
			ctl.host.PreferencesChanged()

			if err != nil {
				ctl.Updater.Phase = UpdatePhaseError
				ctl.Updater.ErrKind = UpdateErrCheck
				ctl.Updater.ErrDetail = err.Error()
				ctl.refreshUpdaterChrome()
				if manual {
					ctl.postUpdatePillForPhase()
				}
				return
			}

			if cand == nil {
				ctl.Updater.Candidate = nil
				ctl.Updater.AvailableVersion = ""
				ctl.Updater.ReleaseNotes = ""
				ctl.Updater.ReleaseDate = time.Time{}
				ctl.Updater.Phase = UpdatePhaseUpToDate
				ctl.refreshUpdaterChrome()
				if manual {
					ctl.postUpdatePillForPhase()
				}
				return
			}

			if !manual && upPrefs.SkippedVersion != "" && upPrefs.SkippedVersion == cand.Version {
				ctl.Updater.Candidate = cand
				ctl.Updater.AvailableVersion = cand.Version
				ctl.Updater.ReleaseNotes = cand.Notes
				ctl.Updater.ReleaseDate = cand.Date
				ctl.Updater.Phase = UpdatePhaseIdle
				ctl.refreshUpdaterChrome()
				return
			}

			ctl.Updater.Candidate = cand
			ctl.Updater.AvailableVersion = cand.Version
			ctl.Updater.ReleaseNotes = cand.Notes
			ctl.Updater.ReleaseDate = cand.Date
			ctl.Updater.Phase = UpdatePhaseAvailable
			ctl.refreshUpdaterChrome()

			if upPrefs.Automation == "auto" {
				ctl.downloadAndStageUpdate()
				return
			}
			ctl.postUpdatePillForPhase()
		})
	}()
}

// downloadAndStageUpdate downloads, signature-verifies, and stages an
// available update bundle on disk, throttling progress updates to whole %.
func (ctl *Controller) downloadAndStageUpdate() {
	cand := ctl.Updater.Candidate
	if cand == nil {
		ctl.CheckForUpdatesInteractive(ctl.focusedOrMainWindow())
		return
	}
	if ctl.Updater.Phase == UpdatePhaseReady {
		ctl.relaunchForUpdate()
		return
	}
	if ctl.Updater.Phase == UpdatePhaseDownloading {
		return
	}
	if ctl.Updater.OpCancel != nil {
		ctl.Updater.OpCancel()
		ctl.Updater.OpCancel = nil
	}
	ctl.Updater.Gen++
	gen := ctl.Updater.Gen
	ctx, heard, cancel := silence.Watch(context.Background(), updateInstallSilence)
	ctl.Updater.OpCancel = cancel

	ctl.Updater.Phase = UpdatePhaseDownloading
	ctl.Updater.ProgressPct = 0
	ctl.Updater.ErrKind = UpdateErrNone
	ctl.Updater.ErrDetail = ""
	ctl.refreshUpdaterChrome()
	ctl.postUpdatePillForPhase()

	b := ctl.updateBackend()
	var progressMu sync.Mutex
	lastPct := -1

	go func() {
		defer cancel()
		err := b.Install(ctx, cand, func(downloaded, total int64) {
			heard()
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
			ctl.runOnUpdaterMain(func() {
				if ctl.Updater.Gen != gen || ctl.Updater.Phase != UpdatePhaseDownloading || ctl.Updater.ProgressPct == pct {
					return
				}
				ctl.Updater.ProgressPct = pct
				ctl.postUpdatePillForPhase()
				ctl.host.InvalidateAllWindows()
			})
		})
		ctl.runOnUpdaterMain(func() {
			if ctl.Updater.Gen != gen {
				return
			}
			ctl.Updater.OpCancel = nil
			if err != nil {
				ctl.Updater.Phase = UpdatePhaseError
				ctl.Updater.ErrKind = UpdateErrInstall
				ctl.Updater.ErrDetail = err.Error()
				ctl.Updater.ApplyWhenIdle = false
				ctl.refreshUpdaterChrome()
				ctl.postUpdatePillForPhase()
				return
			}
			ctl.Updater.Phase = UpdatePhaseReady
			ctl.Updater.StagedVersion = cand.Version
			ctl.Updater.ProgressPct = 100
			ctl.refreshUpdaterChrome()
			if !ctl.applyStagedUpdate() {
				ctl.postUpdatePillForPhase()
			}
		})
	}()
}

// relaunchForUpdate permits OnBeforeQuit to exit the tray-hosted app and
// relaunches into the staged update bundle.
func (ctl *Controller) relaunchForUpdate() {
	if ctl.Updater.Phase != UpdatePhaseReady {
		return
	}
	ctl.host.FlushComposerDraftsNow()
	ctl.saveUpdateReturn()
	ctl.StopUpdaterRuntime()
	ctl.host.AllowQuitBeforeRelaunch()
	ctl.updateBackend().Relaunch()
}

func (ctl *Controller) skipAvailableUpdate() {
	ver := strings.TrimSpace(ctl.Updater.AvailableVersion)
	if ver == "" {
		return
	}
	ctl.host.Prefs().Updates.SkippedVersion = ver
	ctl.Updater.Phase = UpdatePhaseIdle
	ctl.host.PreferencesChanged()
	ctl.ClearActivity(UpdatePillID)
	ctl.refreshUpdaterChrome()
	ctl.QueueToast("success", ctl.host.Messages(nil).UpdatesVersionSkippedFmt(ver), "")
}

func (ctl *Controller) AcceptOrInstallUpdate(parent *mygo.Window) {
	switch ctl.Updater.Phase {
	case UpdatePhaseReady:
		ctl.relaunchForUpdate()
	case UpdatePhaseAvailable:
		ctl.downloadAndStageUpdate()
	default:
		ctl.CheckForUpdatesInteractive(parent)
	}
}

func (ctl *Controller) AcceptUpdateWhenIdle(parent *mygo.Window) {
	switch ctl.Updater.Phase {
	case UpdatePhaseReady:
		ctl.Updater.ApplyWhenIdle = true
		if ctl.applyStagedUpdate() {
			return
		}
		ctl.refreshUpdaterChrome()
		ctl.postUpdatePillForPhase()
	case UpdatePhaseAvailable:
		ctl.Updater.ApplyWhenIdle = true
		ctl.downloadAndStageUpdate()
	case UpdatePhaseDownloading:
		ctl.Updater.ApplyWhenIdle = true
		ctl.refreshUpdaterChrome()
	default:
		ctl.CheckForUpdatesInteractive(parent)
	}
}
