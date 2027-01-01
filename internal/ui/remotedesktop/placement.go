package remotedesktop

import (
	"strings"

	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// The remote screen is in one place at a time: a side panel tab, its own app
// (screen_apps.go), or, for the mini monitor and where there are no screen
// apps, a window of this process beside the main one. Moving between the panel
// and such a window keeps the connection; an app makes its own.

type rdPanelTab struct{ rpID, surfID string }

func (st *remoteDesktopState) panelTab() rdPanelTab {
	return rdPanelTab{rpID: st.connMeta.embeddedRPBlockID, surfID: st.connMeta.embeddedSurfaceID}
}

// dropPanelTab removes a side panel tab a session has let go of, unless the
// window or the session on screen is using it.
func (r *Controller) dropPanelTab(tab rdPanelTab) {
	if cur := r.remoteDesktopState(); tab == r.away || (cur.open && tab == cur.panelTab()) {
		return
	}
	r.detachEmbeddedRemoteDesktopTab(tab.rpID, tab.surfID)
}

// screenInOwnWindow reports whether the screen was put in its own window.
func (r *Controller) screenInOwnWindow() bool {
	st := r.remoteDesktopState()
	return st.open && st.connMeta.embeddedRPBlockID == "" && r.host.HasDedicatedWindow()
}

// isAwayTab reports whether a side panel tab is standing in for a screen that
// its own app or window shows.
func (r *Controller) isAwayTab(rpID, surfID string) bool {
	return rpID != "" && r.away == (rdPanelTab{rpID: rpID, surfID: surfID}) &&
		(r.apps.away != "" || r.screenInOwnWindow())
}

// awayScreen is the name and record ID of the screen the way back tab stands for.
func (r *Controller) awayScreen() (label, recordID string) {
	if a := r.apps.byKey[r.apps.away]; a != nil {
		return remoteDesktopRecordDisplayLabel(a.rec), kit.FirstNonEmptyString(a.rec.ID, a.rec.HostID)
	}
	st := r.remoteDesktopState()
	return strings.TrimSpace(st.label), kit.FirstNonEmptyString(st.recordID, st.hostID)
}

func (r *Controller) setAwayTab(tab rdPanelTab) {
	if r.away != tab {
		r.detachEmbeddedRemoteDesktopTab(r.away.rpID, r.away.surfID)
	}
	r.away = tab
	r.apps.away = ""
}

// takeAwayTab readies tab to show the screen itself again.
func (r *Controller) takeAwayTab(tab rdPanelTab) {
	r.setAwayTab(tab)
	r.away = rdPanelTab{}
}

// leavePanel keeps st's side panel tab as the way back from its own window.
func (r *Controller) leavePanel(st *remoteDesktopState) {
	if st.connMeta.embeddedRPBlockID == "" {
		return
	}
	r.setAwayTab(st.panelTab())
	st.connMeta.embeddedRPBlockID = ""
	st.connMeta.embeddedSurfaceID = ""
}

// embedInPanel gives st a tab in the side panel the user is looking at.
func (r *Controller) embedInPanel(st *remoteDesktopState) bool {
	anchorID := r.remoteDesktopWorkspaceAnchorBlockID()
	if anchorID == "" {
		return false
	}
	title := strings.TrimSpace(st.label)
	if title == "" {
		title = r.host.Tx().RpSurfaceRemoteDesktop()
	}
	rpID, surfID, ok := r.host.EnsureEmbeddedTab(anchorID, title)
	if !ok {
		return false
	}
	if st.connMeta.embeddedRPBlockID != rpID {
		r.detachEmbeddedRemoteDesktopTab(st.connMeta.embeddedRPBlockID, st.connMeta.embeddedSurfaceID)
	}
	r.takeAwayTab(rdPanelTab{rpID: rpID, surfID: surfID})
	st.connMeta.embeddedRPBlockID = rpID
	st.connMeta.embeddedSurfaceID = surfID
	st.connMeta.openInSettings = false
	return true
}

// sessionRecord is the host record st connects to.
func (r *Controller) sessionRecord(st *remoteDesktopState) (kongproto.HostRecord, bool) {
	for _, rec := range r.enabledRemoteHosts() {
		if (st.recordID != "" && strings.EqualFold(rec.ID, st.recordID)) ||
			(st.hostID != "" && strings.EqualFold(rec.HostID, st.hostID)) {
			return rec, true
		}
	}
	return kongproto.HostRecord{}, false
}

// popOutRemoteDesktopToWindow gives the screen its own app, and the computer
// keeps opening that way.
func (r *Controller) popOutRemoteDesktopToWindow() {
	st := r.remoteDesktopState()
	if !st.open {
		return
	}
	if rec, ok := r.sessionRecord(st); ok && r.host.ScreenAppsAvailable() {
		r.host.SetOpensInPanel(canonicalSessionKey(rec), false)
		if r.openScreenApp(rec) {
			return
		}
	}
	r.moveToOwnWindow(st)
}

// moveToOwnWindow moves the screen to a window of this process, keeping the
// connection.
func (r *Controller) moveToOwnWindow(st *remoteDesktopState) {
	r.leavePanel(st)
	st.setParked(rdParkNone)
	st.clearOcclusion()
	_ = r.host.OpenDedicatedWindow(r.WindowTitle())
	r.bindRemoteDesktopLifecycle()
	r.applySessionResidencyTier(st)
	r.syncRemoteDesktopNativeInteraction()
	r.host.InvalidateAllWindows()
}

func (r *Controller) dockRemoteDesktopToRightPanel() {
	st := r.remoteDesktopState()
	if !st.open || !r.embedInPanel(st) {
		return
	}
	if st.appLib.miniMonitor.active {
		// First, or a window shrunk from full screen would head back there.
		r.mini.beforeClose()
		r.exitRDFloatingPiP(st)
	}
	st.setParked(rdParkNone)
	st.clearOcclusion()
	r.host.CloseDedicatedWindow()
	r.bindRemoteDesktopLifecycle()
	r.applySessionResidencyTier(st)
	r.syncRemoteDesktopNativeInteraction()
	r.showMainWindow()
	r.host.InvalidateAllWindows()
}

func (r *Controller) showMainWindow() {
	if mw := r.host.MainWindow(); mw != nil && !mw.IsDestroyed() {
		mw.Show()
		mw.Focus()
	}
}

// closeOwnWindow closes the screen's window for good, with the side panel tab
// that stood for it.
func (r *Controller) closeOwnWindow() {
	if r.apps.away == "" {
		r.takeAwayTab(rdPanelTab{})
	}
	r.host.CloseDedicatedWindow()
}

// renderRDAwayTab is the side panel tab while the screen is somewhere of its own.
func (r *Controller) renderRDAwayTab(opts EmbeddedSurfaceOpts) {
	p, tx := opts.Palette, opts.Tx
	app := func() *rdScreenApp { return r.apps.byKey[r.apps.away] }
	title := func() string {
		title, _ := r.awayScreen()
		return kit.FirstNonEmptyString(title, tx.RpSurfaceRemoteDesktop())
	}
	live.From(title, func(title string) {
		kit.RenderFilePreviewEmptyCard(p, kit.WSRemoteDesktopIcon, title, tx.RemoteDesktopInWindowDetail(), func() {
			kit.SettingsButton("rd-away-show", p, tx.RemoteDesktopShowWindow()).OnClick(func() {
				if a := app(); a != nil {
					a.app.Show()
				} else {
					r.restoreSessionVisibility(r.remoteDesktopState())
				}
			})
			kit.SettingsPrimaryButton("rd-away-dock", p, tx.RemoteDesktopBringBack()).OnClick(func() {
				if a := app(); a != nil {
					r.TakeIntoPanel(a.app)
				} else {
					r.dockRemoteDesktopToRightPanel()
				}
			})
		})
	})
}
