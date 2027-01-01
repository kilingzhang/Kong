package shell

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/client/hostsys"
	"kong/internal/ui/kit"
)

// ServerUpdateState tracks local bundle server-domain comparison and graceful
// server restart prompts when an updated app bundle ships a new daemon domain.
type ServerUpdateState struct {
	LocalDomain      string
	LocalDomainReady bool
	RunningDomain    string
	UpdatePending    bool
	UpdatePrompted   bool
	UpdatePromptOpen bool
	UpdateManual     bool
	UpdateRestarting bool
	UpdateRestartAt  time.Time
	StopHook         func(force bool) // nil uses Host.StopServerForUpdate
}

type serverUpdateAction int

const (
	serverUpdateHold serverUpdateAction = iota
	serverUpdateRestart
	serverUpdateAsk
)

// AppServerDomain returns the server source domain embedded in this app
// bundle. It identifies the server inputs the bundle was built from, so a
// running server with the same domain does not need a restart for a UI-only
// update. Builds without a bundle Info.plist carry it in the binary instead.
// Older bundles and dev builds carry no domain and disable detection.
func (ctl *Controller) AppServerDomain() string {
	u := &ctl.ServerUpdate
	if u.LocalDomainReady {
		return u.LocalDomain
	}
	u.LocalDomainReady = true
	domain := strings.TrimSpace(ctl.host.ServerDomain())
	if domain == "" {
		domain = bundleServerDomainFromExecutable()
	}
	u.LocalDomain = domain
	return domain
}

// bundleServerDomainFromExecutable reads the server build domain from the
// Info.plist of the macOS app bundle holding this executable. Other platforms
// have no bundle and inject the domain into the binary instead.
func bundleServerDomainFromExecutable() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	macOSDir := filepath.Dir(exe)
	if filepath.Base(macOSDir) != "MacOS" {
		return ""
	}
	return bundleServerDomain(filepath.Join(filepath.Dir(macOSDir), "Info.plist"))
}

// bundleServerDomain reads the server build domain from a bundle's Info.plist.
func bundleServerDomain(plistPath string) string {
	out, err := exec.Command("/usr/bin/plutil", "-extract", "KongServerDomainSHA256", "raw", plistPath).Output()
	if err != nil {
		return ""
	}
	domain := strings.TrimSpace(string(out))
	if domain == "" || strings.ContainsAny(domain, " \n\t") {
		return ""
	}
	return domain
}

// ResetServerUpdateRestarting clears active domain-update restart tracking after a conflict.
func (ctl *Controller) ResetServerUpdateRestarting() {
	if ctl == nil {
		return
	}
	ctl.ServerUpdate.UpdateRestarting = false
	ctl.ServerUpdate.UpdateRestartAt = time.Time{}
}

// NoteServerUpdateStatus reconciles this app's server build with the running
// server and drives the graceful update policy: an idle server restarts on its
// own, a busy one asks first, and a UI-only update leaves it untouched.
func (ctl *Controller) NoteServerUpdateStatus(runningDomain string) {
	u := &ctl.ServerUpdate
	local := strings.TrimSpace(ctl.AppServerDomain())
	running := strings.TrimSpace(runningDomain)
	u.RunningDomain = running
	if local == "" {
		// This app cannot identify its server build (dev run or a bundle built
		// before build domains existed), so it must not restart anything.
		u.UpdatePending = false
		u.UpdatePromptOpen = false
		u.UpdateRestarting = false
		u.UpdateRestartAt = time.Time{}
		return
	}
	// A running server that reports no domain predates build-domain reporting;
	// restart it once so the comparison can take over from then on.
	pending := running == "" || local != running
	if pending && !u.UpdatePending {
		// A freshly installed bundle re-arms the prompt and idle policy.
		u.UpdatePrompted = false
		u.UpdateManual = false
		u.UpdateRestartAt = time.Time{}
	}
	if !pending && u.UpdatePending && u.UpdateRestarting {
		u.UpdateRestarting = false
		u.UpdateRestartAt = time.Time{}
		tx := ctl.host.Messages(nil)
		ctl.QueueToast("success", tx.ServerUpdateAppliedTitle(), tx.ServerUpdateAppliedBody())
	}
	if !pending {
		u.UpdateRestarting = false
		u.UpdatePromptOpen = false
		u.UpdatePrompted = false
		u.UpdateManual = false
		u.UpdateRestartAt = time.Time{}
	}
	u.UpdatePending = pending
	ctl.MaybeAdvanceServerUpdate()
}

// MaybeAdvanceServerUpdate restarts an idle server or asks the user when
// running turns would be cut. A restart that never reports the new domain is
// treated as failed instead of retrying forever.
func (ctl *Controller) MaybeAdvanceServerUpdate() {
	u := &ctl.ServerUpdate
	if !u.UpdatePending || ctl.host.AllowQuit() {
		return
	}
	if u.UpdateRestarting {
		if !u.UpdateRestartAt.IsZero() && time.Since(u.UpdateRestartAt) < 25*time.Second {
			return
		}
		u.UpdateRestarting = false
		u.UpdateRestartAt = time.Time{}
		u.UpdateManual = true
		u.UpdatePromptOpen = false
		ctl.host.MarkServerUpdateFailed()
		ctl.host.InvalidateAllWindows()
		return
	}
	snap := ctl.host.ServerUpdateSnapshot()
	if snap.Stopping || snap.Connecting || !(snap.Connected || snap.Outdated) {
		return
	}
	active, known := ctl.ServerUpdateTurns()
	if !known {
		// Cold start: the codex index has not arrived yet, so the local
		// session list cannot confirm idleness. Hold the automatic restart
		// until it does instead of cutting turns we cannot see.
		return
	}
	switch u.action(active) {
	case serverUpdateRestart:
		u.UpdatePromptOpen = false
		ctl.applyServerUpdateAutomatically()
	case serverUpdateAsk:
		u.UpdatePrompted = true
		u.UpdatePromptOpen = true
		ctl.host.InvalidateAllWindows()
	}
}

// ServerUpdateTurns returns how much a restart would interrupt on the local
// device: local running turns plus an active desktop share. The server's
// ActiveTurns is used during cold start before the local index arrives; once
// local index updates flow in, ActiveTurns stays synchronized with the live
// local session count so completed turns never remain latched. A live screen
// share counts as one busy unit so the update asks instead of silently cutting
// it.
func (ctl *Controller) ServerUpdateTurns() (int, bool) {
	snap := ctl.host.ServerUpdateSnapshot()
	if snap.Outdated {
		// An older server sends this app no sessions; its status page
		// still counts what a restart would interrupt.
		active := snap.ActiveTurns
		if snap.ScreenViewers > 0 || snap.ControlLeases > 0 {
			active++
		}
		return active, true
	}
	if snap.ActiveTurns == 0 && !snap.IndexLoaded {
		return 0, false
	}
	active := ctl.host.LocalServerActiveTurns()
	if snap.ScreenViewers > 0 || snap.ControlLeases > 0 {
		active++
	}
	return active, true
}

func (u *ServerUpdateState) action(activeTurns int) serverUpdateAction {
	if !u.UpdatePending || u.UpdateManual {
		return serverUpdateHold
	}
	if activeTurns == 0 {
		return serverUpdateRestart
	}
	if !u.UpdatePrompted {
		return serverUpdateAsk
	}
	return serverUpdateHold
}

func (ctl *Controller) stopServerForUpdate(force bool) {
	if ctl.ServerUpdate.StopHook != nil {
		ctl.ServerUpdate.StopHook(force)
		return
	}
	ctl.host.StopServerForUpdate(force)
}

// applyServerUpdateNow restarts the server even while sessions are running;
// their turns are interrupted and resume from their threads afterwards.
func (ctl *Controller) applyServerUpdateNow() {
	u := &ctl.ServerUpdate
	snap := ctl.host.ServerUpdateSnapshot()
	if !u.UpdatePending || !(snap.Connected || snap.Outdated) || snap.Stopping {
		return
	}
	u.UpdatePromptOpen = false
	u.UpdatePrompted = true
	u.UpdateManual = false
	u.UpdateRestarting = true
	u.UpdateRestartAt = time.Now()
	ctl.stopServerForUpdate(true)
	ctl.host.InvalidateAllWindows()
}

// applyServerUpdateAutomatically restarts only while the server is still idle.
// It deliberately does not force: a screen share or a turn that starts after
// the status poll makes server.stop answer 409, and the idle watcher retries
// instead of cutting the work.
func (ctl *Controller) applyServerUpdateAutomatically() {
	u := &ctl.ServerUpdate
	snap := ctl.host.ServerUpdateSnapshot()
	if !u.UpdatePending || !(snap.Connected || snap.Outdated) || snap.Stopping {
		return
	}
	u.UpdatePromptOpen = false
	u.UpdatePrompted = true
	u.UpdateManual = false
	u.UpdateRestarting = true
	u.UpdateRestartAt = time.Now()
	ctl.stopServerForUpdate(false)
	ctl.host.InvalidateAllWindows()
}

// ApplyServerUpdateWhenIdle keeps the automatic policy armed so the restart
// happens as soon as the last running turn finishes.
func (ctl *Controller) ApplyServerUpdateWhenIdle() {
	u := &ctl.ServerUpdate
	u.UpdateManual = false
	u.UpdatePromptOpen = false
	ctl.host.InvalidateAllWindows()
	ctl.MaybeAdvanceServerUpdate()
}

// deferServerUpdate keeps the update pending but stops the automatic prompt
// and idle restart; Settings and the tray menu keep an explicit entry.
func (ctl *Controller) deferServerUpdate() {
	u := &ctl.ServerUpdate
	u.UpdateManual = true
	u.UpdatePrompted = true
	u.UpdatePromptOpen = false
	ctl.host.InvalidateAllWindows()
}

// ShowServerUpdatePrompt opens the main window and surfaces the pending server
// update, for the tray menu and the Settings card.
func (ctl *Controller) ShowServerUpdatePrompt() {
	w := ctl.host.MainWindow()
	if w == nil || !w.IsVisible() {
		ctl.host.OpenMainWindow()
	}
	ctl.OpenServerUpdatePrompt()
}

// OpenServerUpdatePrompt surfaces the pending server-domain update prompt if an update is pending.
func (ctl *Controller) OpenServerUpdatePrompt() {
	u := &ctl.ServerUpdate
	if !u.UpdatePending {
		return
	}
	u.UpdatePrompted = true
	u.UpdateManual = false
	u.UpdatePromptOpen = true
	ctl.host.RefreshServerStatus()
	ctl.host.InvalidateAllWindows()
}

var (
	relaunchQuitFn            = func() { mygo.App.Quit() }
	relaunchFallbackFn        = func() { mygo.App.Relaunch() }
	relaunchInstalledBundleFn = hostsys.RelaunchInstalledBundleAfterExit
)

// RelaunchForInstall restarts the app into the bundle that was just installed
// while the server keeps running across the relaunch.
func (ctl *Controller) RelaunchForInstall() {
	ctl.StopUpdaterRuntime()
	ctl.host.AllowQuitBeforeRelaunch()
	if relaunchInstalledBundleFn() {
		relaunchQuitFn()
		return
	}
	relaunchFallbackFn()
}

// RenderServerUpdateOverlay asks how to apply a server update when running turns
// would be interrupted.
func (ctl *Controller) RenderServerUpdateOverlay(c *ui.Context, p kit.Palette) {
	u := &ctl.ServerUpdate
	if !u.UpdatePromptOpen || !u.UpdatePending {
		return
	}
	tx := ctl.host.Messages(c)
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(t)
	snap := ctl.host.ServerUpdateSnapshot()
	active := ctl.host.LocalServerActiveTurns()
	detail := tx.ServerUpdatePendingDetail()
	if active > 0 {
		detail = tx.ServerUpdateDetailFmt(active)
	}
	if snap.ScreenViewers > 0 {
		detail = tx.ServerStopDetailSharing(snap.ScreenViewers)
	} else if snap.ControlLeases > 0 {
		detail = tx.ServerStopDetailSharing(snap.ControlLeases)
	}
	kit.DialogBase(c.Key("server-update-prompt"), &u.UpdatePromptOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.28)
		shadowAlpha := float32(.24)
		borderAlpha := float32(.12)
		if t.Dark {
			scrimAlpha = .56
			shadowAlpha = .52
			borderAlpha = .16
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, _ := ctl.host.ConfigureAdaptiveDialog(c, backdrop, panel, 396)
		panel.Background(popupColor).Shadow(0, 18, 48, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(14).Clip()
		ctl.host.StyleAdaptiveDialogPanel(c, panel, AdaptiveDialogPanelOpts{Sheet: sheet, BorderColor: t.Text.Alpha(borderAlpha), DesktopRadius: 10, TopPad: 18, HorizPad: 18, BottomPad: 18})
		if ctl.host.BindAdaptiveSheetGesture(c, backdrop, panel, AdaptiveSheetGestureOpts{Key: "server-update-prompt", Sheet: sheet, Open: &u.UpdatePromptOpen, OnDismiss: ctl.deferServerUpdate, BaseAlpha: scrimAlpha, BorderColor: t.Text.Alpha(borderAlpha)}) {
			return
		}
		btnH := ctl.host.TouchControlSize(c, 30)
		panel.Children(func() {
			ui.Column(c).Gap(6).Children(func() {
				ui.Text(c, tx.ServerUpdateTitle()).FontSize(kit.FontReading).FontWeight(kit.WeightStrong).TextColor(p.Text)
				ui.Text(c, detail).FontSize(kit.FontBody).TextColor(p.Muted)
			})
			ui.Row(c).Gap(8).FillWidth().Wrap().AlignItems(ui.Center).Children(func() {
				kit.SettingsButton(c, "server-update-later", p, tx.ServerUpdateLater()).
					Grow(1).MinHeight(btnH).OnClick(ctl.deferServerUpdate)
				kit.SettingsButton(c, "server-update-idle", p, tx.ServerUpdateWhenIdle()).
					Grow(1).MinHeight(btnH).OnClick(ctl.ApplyServerUpdateWhenIdle)
				kit.SettingsDangerButton(c, "server-update-now", p, tx.ServerUpdateNow()).
					Grow(1).MinHeight(btnH).OnClick(ctl.applyServerUpdateNow)
			})
		})
	})
}
