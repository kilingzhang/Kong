package remotedesktop

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
)

// The remote screen is in one place at a time: a side panel tab, or its own
// window beside the main one. It stays where the user put it, and moving it
// keeps the connection.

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

// isAwayTab reports whether a side panel tab is standing in for the screen
// while its own window shows it.
func (r *Controller) isAwayTab(rpID, surfID string) bool {
	return r.away == (rdPanelTab{rpID: rpID, surfID: surfID}) && r.screenInOwnWindow()
}

func (r *Controller) setAwayTab(tab rdPanelTab) {
	if r.away != tab {
		r.detachEmbeddedRemoteDesktopTab(r.away.rpID, r.away.surfID)
	}
	r.away = tab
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
		title = r.host.Msg().RpSurfaceRemoteDesktop()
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

func (r *Controller) popOutRemoteDesktopToWindow() {
	st := r.remoteDesktopState()
	if !st.open {
		return
	}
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
	r.takeAwayTab(rdPanelTab{})
	r.host.CloseDedicatedWindow()
}

// renderRDAwayTab is the side panel tab while the screen is in its own window.
func (r *Controller) renderRDAwayTab(c *ui.Context, opts EmbeddedSurfaceOpts) {
	p, tx := opts.Palette, opts.Tx
	st := r.remoteDesktopState()
	title := strings.TrimSpace(st.label)
	if title == "" {
		title = tx.RpSurfaceRemoteDesktop()
	}
	kit.RenderFilePreviewEmptyCard(c, p, kit.WSRemoteDesktopIcon, title, tx.RemoteDesktopInWindowDetail(), func() {
		kit.SettingsButton(c, "rd-away-show", p, tx.RemoteDesktopShowWindow()).OnClick(func() {
			r.restoreSessionVisibility(st)
		})
		kit.SettingsPrimaryButton(c, "rd-away-dock", p, tx.RemoteDesktopBringBack()).OnClick(r.dockRemoteDesktopToRightPanel)
	})
}
