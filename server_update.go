package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/client/hostsys"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
)

// appServerDomain returns the server source domain embedded in this app
// bundle. It identifies the server inputs the bundle was built from, so a
// running server with the same domain does not need a restart for a UI-only
// update. Older bundles and dev builds carry no domain and disable detection.
func (a *app) appServerDomain() string {
	if a.server.domainUpd.localDomainReady {
		return a.server.domainUpd.localDomain
	}
	a.server.domainUpd.localDomainReady = true
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	macOSDir := filepath.Dir(exe)
	if filepath.Base(macOSDir) != "MacOS" {
		return ""
	}
	domain := bundleServerDomain(filepath.Join(filepath.Dir(macOSDir), "Info.plist"))
	if domain == "" {
		return ""
	}
	a.server.domainUpd.localDomain = domain
	return domain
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

// noteServerUpdateStatus reconciles this app's server build with the running
// server and drives the graceful update policy: an idle server restarts on its
// own, a busy one asks first, and a UI-only update leaves it untouched.
func (a *app) noteServerUpdateStatus(st kongproto.ServerStatus) {
	s := &a.server
	local := strings.TrimSpace(a.appServerDomain())
	running := strings.TrimSpace(st.ServerDomain)
	s.domainUpd.runningDomain = running
	if local == "" {
		// This app cannot identify its server build (dev run or a bundle built
		// before build domains existed), so it must not restart anything.
		s.domainUpd.updatePending = false
		s.domainUpd.updatePromptOpen = false
		s.domainUpd.updateRestarting = false
		s.domainUpd.updateRestartAt = time.Time{}
		return
	}
	// A running server that reports no domain predates build-domain reporting;
	// restart it once so the comparison can take over from then on.
	pending := running == "" || local != running
	if pending && !s.domainUpd.updatePending {
		// A freshly installed bundle re-arms the prompt and idle policy.
		s.domainUpd.updatePrompted = false
		s.domainUpd.updateManual = false
		s.domainUpd.updateRestartAt = time.Time{}
	}
	if !pending && s.domainUpd.updatePending && s.domainUpd.updateRestarting {
		s.domainUpd.updateRestarting = false
		s.domainUpd.updateRestartAt = time.Time{}
		a.shell().QueueToast("success", a.msg().ServerUpdateAppliedTitle(), a.msg().ServerUpdateAppliedBody())
	}
	if !pending {
		s.domainUpd.updateRestarting = false
		s.domainUpd.updatePromptOpen = false
		s.domainUpd.updatePrompted = false
		s.domainUpd.updateManual = false
		s.domainUpd.updateRestartAt = time.Time{}
	}
	s.domainUpd.updatePending = pending
	a.maybeAdvanceServerUpdate()
}

// maybeAdvanceServerUpdate restarts an idle server or asks the user when
// running turns would be cut. A restart that never reports the new domain is
// treated as failed instead of retrying forever.
func (a *app) maybeAdvanceServerUpdate() {
	s := &a.server
	if !s.domainUpd.updatePending || a.allowQuit {
		return
	}
	if s.domainUpd.updateRestarting {
		if !s.domainUpd.updateRestartAt.IsZero() && time.Since(s.domainUpd.updateRestartAt) < 25*time.Second {
			return
		}
		s.domainUpd.updateRestarting = false
		s.domainUpd.updateRestartAt = time.Time{}
		s.domainUpd.updateManual = true
		s.domainUpd.updatePromptOpen = false
		s.lastErrScope = serverErrScopeServer
		s.lastErr = a.msg().ServerUpdateFailed()
		a.invalidateAllWindows()
		return
	}
	if s.ops.stopping || s.connecting || !s.connected {
		return
	}
	active, known := a.serverUpdateTurns()
	if !known {
		// Cold start: the codex index has not arrived yet, so the local
		// session list cannot confirm idleness. Hold the automatic restart
		// until it does instead of cutting turns we cannot see.
		return
	}
	switch s.updateAction(active) {
	case serverUpdateRestart:
		s.domainUpd.updatePromptOpen = false
		a.applyServerUpdateAutomatically()
	case serverUpdateAsk:
		s.domainUpd.updatePrompted = true
		s.domainUpd.updatePromptOpen = true
		a.invalidateAllWindows()
	}
}

type serverUpdateAction int

const (
	serverUpdateHold serverUpdateAction = iota
	serverUpdateRestart
	serverUpdateAsk
)

// serverUpdateTurns returns how much a restart would interrupt on the local
// device: local running turns plus an active desktop share. The server's
// ActiveTurns is used during cold start before the local index arrives; once
// local index updates flow in, ActiveTurns stays synchronized with the live
// local session count so completed turns never remain latched. A live screen
// share counts as one busy unit so the update asks instead of silently cutting
// it.
func (a *app) serverUpdateTurns() (int, bool) {
	if a.server.status.ActiveTurns == 0 && !a.agent.indexLoaded {
		return 0, false
	}
	active := a.localServerActiveTurns()
	if a.server.status.ScreenViewers > 0 || a.server.status.ControlLeases > 0 {
		active++
	}
	return active, true
}

// updateAction decides what a pending server update does at the given number
// of running turns: restart when idle, ask when work would be interrupted,
// and stay quiet once the user chose Later.
func (s *serverRuntime) updateAction(activeTurns int) serverUpdateAction {
	if !s.domainUpd.updatePending || s.domainUpd.updateManual {
		return serverUpdateHold
	}
	if activeTurns == 0 {
		return serverUpdateRestart
	}
	if !s.domainUpd.updatePrompted {
		return serverUpdateAsk
	}
	return serverUpdateHold
}

// applyServerUpdateNow restarts the server even while sessions are running;
// their turns are interrupted and resume from their threads afterwards.
func (a *app) applyServerUpdateNow() {
	s := &a.server
	if !s.domainUpd.updatePending || !s.connected || s.ops.stopping {
		return
	}
	s.domainUpd.updatePromptOpen = false
	s.domainUpd.updatePrompted = true
	s.domainUpd.updateManual = false
	s.domainUpd.updateRestarting = true
	s.domainUpd.updateRestartAt = time.Now()
	serverUpdateStop(a, true)
	a.invalidateAllWindows()
}

// applyServerUpdateAutomatically restarts only while the server is still idle.
// It deliberately does not force: a screen share or a turn that starts after
// the status poll makes server.stop answer 409, and the idle watcher retries
// instead of cutting the work.
func (a *app) applyServerUpdateAutomatically() {
	s := &a.server
	if !s.domainUpd.updatePending || !s.connected || s.ops.stopping {
		return
	}
	s.domainUpd.updatePromptOpen = false
	s.domainUpd.updatePrompted = true
	s.domainUpd.updateManual = false
	s.domainUpd.updateRestarting = true
	s.domainUpd.updateRestartAt = time.Now()
	s.ops.restartRequested = true
	serverUpdateStop(a, false)
	a.invalidateAllWindows()
}

// serverUpdateStop is a seam so tests can observe whether a restart was
// allowed to interrupt live work. An automatic update never forces.
var serverUpdateStop func(a *app, force bool)

func init() {
	serverUpdateStop = func(a *app, force bool) {
		if force {
			a.restartServerAsync()
			return
		}
		a.stopServerAsyncWithForce(false)
	}
}

// applyServerUpdateWhenIdle keeps the automatic policy armed so the restart
// happens as soon as the last running turn finishes.
func (a *app) applyServerUpdateWhenIdle() {
	s := &a.server
	s.domainUpd.updateManual = false
	s.domainUpd.updatePromptOpen = false
	a.invalidateAllWindows()
	a.maybeAdvanceServerUpdate()
}

// deferServerUpdate keeps the update pending but stops the automatic prompt
// and idle restart; Settings and the tray menu keep an explicit entry.
func (a *app) deferServerUpdate() {
	s := &a.server
	s.domainUpd.updateManual = true
	s.domainUpd.updatePrompted = true
	s.domainUpd.updatePromptOpen = false
	a.invalidateAllWindows()
}

// showServerUpdatePrompt opens the main window and surfaces the pending server
// update, for the tray menu and the Settings card.
func (a *app) showServerUpdatePrompt() {
	if a.win == nil || !a.win.IsVisible() {
		a.openMainWindow()
	}
	a.openServerUpdatePrompt()
}

func (a *app) openServerUpdatePrompt() {
	s := &a.server
	if !s.domainUpd.updatePending {
		return
	}
	s.domainUpd.updatePrompted = true
	s.domainUpd.updateManual = false
	s.domainUpd.updatePromptOpen = true
	a.refreshServerStatus()
	a.invalidateAllWindows()
}

var (
	relaunchQuitFn            = func() { mygo.App.Quit() }
	relaunchFallbackFn        = func() { mygo.App.Relaunch() }
	relaunchInstalledBundleFn = hostsys.RelaunchInstalledBundleAfterExit
)

// relaunchForInstall restarts the app into the bundle that was just installed
// while the server keeps running across the relaunch.
func (a *app) relaunchForInstall() {
	a.shell().StopUpdaterRuntime()
	a.allowQuit = true
	if relaunchInstalledBundleFn() {
		relaunchQuitFn()
		return
	}
	relaunchFallbackFn()
}

// serverUpdateOverlay asks how to apply a server update when running turns
// would be interrupted.
func (a *app) serverUpdateOverlay(c *ui.Context, p kit.Palette) {
	s := &a.server
	if !s.domainUpd.updatePromptOpen || !s.domainUpd.updatePending {
		return
	}
	tx := a.tx(c)
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(t)
	active := a.localServerActiveTurns()
	detail := tx.ServerUpdatePendingDetail()
	if active > 0 {
		detail = tx.ServerUpdateDetailFmt(active)
	}
	if n := s.status.ScreenViewers; n > 0 {
		detail = tx.ServerStopDetailSharing(n)
	} else if n := s.status.ControlLeases; n > 0 {
		detail = tx.ServerStopDetailSharing(n)
	}
	ui.DialogBase(c.Key("server-update-prompt"), &s.domainUpd.updatePromptOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.28)
		shadowAlpha := float32(.24)
		borderAlpha := float32(.12)
		if t.Dark {
			scrimAlpha = .56
			shadowAlpha = .52
			borderAlpha = .16
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, _ := a.configureAdaptiveDialog(c, backdrop, panel, 396)
		panel.Background(popupColor).Shadow(0, 18, 48, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(14).Clip()
		a.styleAdaptiveDialogPanel(c, panel, adaptiveDialogPanelOpts{sheet: sheet, borderColor: t.Text.Alpha(borderAlpha), desktopRadius: 10, topPad: 18, horizPad: 18, bottomPad: 18})
		if a.bindAdaptiveSheetGesture(c, backdrop, panel, adaptiveSheetGestureArgs{key: "server-update-prompt", sheet: sheet, open: &s.domainUpd.updatePromptOpen, onDismiss: a.deferServerUpdate, baseAlpha: scrimAlpha, borderColor: t.Text.Alpha(borderAlpha)}) {
			return
		}
		btnH := a.touchControlSize(c, 30)
		panel.Children(func() {
			ui.Column(c).Gap(6).Children(func() {
				ui.Text(c, tx.ServerUpdateTitle()).FontSize(14).FontWeight(600).TextColor(p.Text)
				ui.Text(c, detail).FontSize(12.5).TextColor(p.Muted)
			})
			ui.Row(c).Gap(8).FillWidth().Wrap().AlignItems(ui.Center).Children(func() {
				kit.SettingsButton(c, "server-update-later", p, tx.ServerUpdateLater()).
					Grow(1).MinHeight(btnH).OnClick(a.deferServerUpdate)
				kit.SettingsButton(c, "server-update-idle", p, tx.ServerUpdateWhenIdle()).
					Grow(1).MinHeight(btnH).OnClick(a.applyServerUpdateWhenIdle)
				kit.SettingsDangerButton(c, "server-update-now", p, tx.ServerUpdateNow()).
					Grow(1).MinHeight(btnH).OnClick(a.applyServerUpdateNow)
			})
		})
	})
}

func (a *app) restartServerAsync() {
	a.server.ops.restartRequested = true
	a.stopServerAsync()
}

func (a *app) runningSessionCount() int {
	n := 0
	for _, s := range a.agent.index.Sessions {
		if sid, _ := splitServerEntityID(s.ID); sid != localServerID {
			continue
		}
		if agentSessionHasActiveWork(s) {
			n++
		}
	}
	return n
}

// localServerActiveTurns returns the number of active sessions on the local
// device that a local Kong Server stop/restart would interrupt.
func (a *app) localServerActiveTurns() int {
	return max(a.runningSessionCount(), a.server.status.ActiveTurns)
}

// syncLocalServerActiveTurnsFromIndex reconciles the cached ServerStatus
// ActiveTurns snapshot with the live local session index after post-bootstrap
// local session updates, preventing completed turns from staying latched.
func (a *app) syncLocalServerActiveTurnsFromIndex() {
	if !a.agent.indexLoaded {
		return
	}
	a.server.status.ActiveTurns = a.runningSessionCount()
}

// serverStopDetail warns how many live sessions the stop will interrupt.
func (a *app) serverStopDetail() string {
	tx := a.msg()
	if n := a.server.status.ScreenViewers; n > 0 {
		return tx.ServerStopDetailSharing(n)
	}
	if n := a.server.status.ControlLeases; n > 0 {
		return tx.ServerStopDetailSharing(n)
	}
	if n := a.localServerActiveTurns(); n > 0 {
		return tx.ServerStopDetailActive(n)
	}
	return tx.ServerStopDetail()
}

func (a *app) confirmStopServer() {
	tx := a.msg()
	a.refreshServerStatus()
	a.subsystems.devices.ConfirmServerAction(tx.ServerStopTitle(), a.serverStopDetail(), tx.ServerStopConfirm(), a.stopServerAsync)
}

func (a *app) confirmRestartServer() {
	tx := a.msg()
	a.refreshServerStatus()
	a.subsystems.devices.ConfirmServerAction(tx.ServerRestartTitle(), a.serverStopDetail(), tx.ServerRestartConfirm(), a.restartServerAsync)
}

func (a *app) runServerMain(fn func()) {
	if a.winLifecycle.runtimeReady {
		mygo.RunOnMain(fn)
	} else {
		fn()
	}
}

func (a *app) openServerExternalURL(rawURL string) error {
	if a.subsystems.devices != nil && a.subsystems.devices.Tailscale.OpenExternalURL != nil {
		return a.subsystems.devices.Tailscale.OpenExternalURL(rawURL)
	}
	return mygo.Shell.OpenExternal(rawURL)
}
