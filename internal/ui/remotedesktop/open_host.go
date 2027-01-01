package remotedesktop

import (
	"strings"

	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

func (r *Controller) enabledRemoteHosts() []kongproto.HostRecord {
	var out []kongproto.HostRecord
	seenID := make(map[string]bool)
	seenHostID := make(map[string]bool)
	records := r.host.RemoteHostsSnapshot()
	if ingress, ok := r.mobileIngressRemoteDesktopHost(); ok {
		if lbl := remoteDesktopRecordDisplayLabel(ingress); lbl == "" {
			for _, rec := range records {
				idMatch := ingress.ID != "" && strings.EqualFold(strings.TrimSpace(ingress.ID), strings.TrimSpace(rec.ID))
				hostMatch := ingress.HostID != "" && strings.EqualFold(strings.TrimSpace(ingress.HostID), strings.TrimSpace(rec.HostID))
				if idMatch || hostMatch {
					var cardLabel, cardHostname string
					if rec.Card != nil {
						cardLabel = rec.Card.Label
						cardHostname = rec.Card.Capabilities.Hostname
					}
					if lbl := kit.FirstDisplayHostLabel(rec.Label, cardLabel, cardHostname); lbl != "" {
						ingress.Label = lbl
						break
					}
				}
			}
		}
		out = append(out, ingress)
		if id := strings.ToLower(strings.TrimSpace(ingress.ID)); id != "" {
			seenID[id] = true
		}
		if hid := strings.ToLower(strings.TrimSpace(ingress.HostID)); hid != "" {
			seenHostID[hid] = true
		}
	}
	for _, rec := range records {
		if rec.Disabled {
			continue
		}
		if id := strings.ToLower(strings.TrimSpace(rec.ID)); id != "" && seenID[id] {
			continue
		}
		if hid := strings.ToLower(strings.TrimSpace(rec.HostID)); hid != "" && seenHostID[hid] {
			continue
		}
		out = append(out, r.enrichRemoteDesktopHostRecord(rec))
	}
	return out
}

func (r *Controller) sessionRemoteDesktopHost(blockID string) (kongproto.HostRecord, bool) {
	if r == nil || blockID == "" {
		return kongproto.HostRecord{}, false
	}
	sid := kit.NormalizeServerID(r.host.BlockServerID(blockID))
	if sid == "" || sid == kit.LocalServerID {
		return r.mobileIngressRemoteDesktopHost()
	}
	for _, rec := range r.host.RemoteHostsSnapshot() {
		if rec.Disabled {
			continue
		}
		if rec.ID == sid || rec.HostID == sid {
			return r.enrichRemoteDesktopHostRecord(rec), true
		}
	}
	return kongproto.HostRecord{}, false
}

func (r *Controller) canQuickOpenRemoteDesktop(blockID string) bool {
	if _, ok := r.sessionRemoteDesktopHost(blockID); ok {
		return true
	}
	return len(r.enabledRemoteHosts()) > 0
}

func (r *Controller) isRemoteDesktopActiveForBlock(blockID string) bool {
	if rec, ok := r.sessionRemoteDesktopHost(blockID); ok {
		if _, a := r.screenAppFor(rec); a != nil {
			return true
		}
	}
	st := r.remoteDesktopState()
	if !st.open {
		return false
	}
	if rec, ok := r.sessionRemoteDesktopHost(blockID); ok {
		return st.recordID == rec.ID || (rec.HostID != "" && st.hostID == rec.HostID)
	}
	return true
}

func (r *Controller) remoteDesktopTooltipForBlock(tx locales.Messages, blockID string) string {
	if rec, ok := r.sessionRemoteDesktopHost(blockID); ok {
		lbl := remoteDesktopRecordDisplayLabel(rec)
		if lbl != "" {
			return tx.RemoteDesktopSessionHostTooltip(lbl)
		}
	}
	return tx.RemoteDesktopSessionTooltip()
}

func (r *Controller) remoteDesktopWorkspaceAnchorBlockID() string {
	if r == nil {
		return ""
	}
	return r.host.WorkspaceAnchorBlockID()
}

func (r *Controller) openRemoteDesktopForBlock(blockID string) {
	anchorID := blockID
	if anchorID == "" {
		anchorID = r.remoteDesktopWorkspaceAnchorBlockID()
	}
	if r.screenInOwnWindow() {
		// Opening again from the main window shows that window; a host picked
		// by hand switches it.
		if rec, ok := r.sessionRemoteDesktopHost(blockID); ok {
			if st, _ := r.findSessionForRecord(rec); st != nil && r.isActiveSession(st) {
				r.restoreSessionVisibility(st)
				return
			}
			r.openRemoteDesktopHostInWindow(rec, false)
			return
		}
		if len(r.enabledRemoteHosts()) < 2 {
			r.restoreSessionVisibility(r.remoteDesktopState())
			return
		}
	}
	if rec, ok := r.sessionRemoteDesktopHost(blockID); ok {
		r.openComputer(rec, anchorID)
		return
	}
	hosts := r.enabledRemoteHosts()
	switch len(hosts) {
	case 0:
		r.host.OpenSettingsCategory("devices")
	case 1:
		r.openComputer(hosts[0], anchorID)
	default:
		r.openHostPicker(anchorID, false)
	}
}

// openComputer shows rec's screen where it is, or else where it belongs: its
// own app, or the side panel of anchorID.
func (r *Controller) openComputer(rec kongproto.HostRecord, anchorID string) {
	if _, a := r.screenAppFor(rec); a != nil {
		a.app.Show()
		return
	}
	if r.host.IsDesktopPlatform() && anchorID != "" && !r.opensInOwnApp(rec) {
		r.openRemoteDesktopHostEmbedded(rec, anchorID)
		return
	}
	r.openRemoteDesktopHostInWindow(rec, false)
}

func (r *Controller) openRemoteDesktopHost(rec kongproto.HostRecord) {
	if _, a := r.screenAppFor(rec); a != nil {
		a.app.Show()
		return
	}
	if r.host.IsDesktopPlatform() && !r.screenInOwnWindow() && !r.opensInOwnApp(rec) {
		if anchorID := r.remoteDesktopWorkspaceAnchorBlockID(); anchorID != "" {
			r.host.CloseInWindowSettings()
			r.openRemoteDesktopHostEmbedded(rec, anchorID)
			if mw := r.host.MainWindow(); mw != nil && !mw.IsDestroyed() {
				mw.Show()
				mw.Focus()
			}
			return
		}
	}
	sw := r.host.SettingsWindow()
	inSettings := sw != nil && !sw.IsDestroyed() && sw.IsVisible()
	r.openRemoteDesktopHostInWindow(rec, inSettings)
}

func (r *Controller) openRemoteDesktopHostEmbedded(rec kongproto.HostRecord, anchorBlockID string) string {
	title := remoteDesktopRecordDisplayLabel(rec)
	if title == "" {
		title = r.host.Tx().RpSurfaceRemoteDesktop()
	}
	rpID, surfID, ok := r.host.EnsureEmbeddedTab(anchorBlockID, title)
	if !ok {
		r.openRemoteDesktopHostInWindow(rec, false)
		return ""
	}
	if key, a := r.screenAppFor(rec); a != nil {
		r.setAwayTab(rdPanelTab{rpID: rpID, surfID: surfID})
		r.apps.away = key
		a.app.Show()
		return surfID
	}
	if r.screenInOwnWindow() && !r.host.ScreenAppsAvailable() {
		r.setAwayTab(rdPanelTab{rpID: rpID, surfID: surfID})
		r.openRemoteDesktopHostInWindow(rec, false)
		return surfID
	}
	r.takeAwayTab(rdPanelTab{rpID: rpID, surfID: surfID})
	if existing, existKey, ok := r.reusePoolMatch(rec); ok {
		prevRP := existing.connMeta.embeddedRPBlockID
		prevSurf := existing.connMeta.embeddedSurfaceID
		if prevRP != "" && prevRP != rpID && prevSurf != "" {
			r.detachEmbeddedRemoteDesktopTab(prevRP, prevSurf)
		}
		if existing.appLib.miniMonitor.active {
			r.mini.beforeClose()
			r.exitRDFloatingPiPStateOnly(existing)
		}
		existing.connMeta.sessionKey = existKey
		existing.connMeta.embeddedRPBlockID = rpID
		existing.connMeta.embeddedSurfaceID = surfID
		existing.connMeta.pickerTargetBlockID = ""
		existing.pickerOpen = false
		existing.setParked(rdParkNone)
		if existing.phase == remoteDesktopConnecting || existing.phase == remoteDesktopStreaming || existing.phase == remoteDesktopReady {
			r.host.CloseDedicatedWindow()
			r.bindRemoteDesktopLifecycle()
			r.applySessionResidencyTier(existing)
			r.syncRemoteDesktopNativeInteraction()
			r.host.InvalidateAllWindows()
			return surfID
		}
	}

	r.host.CloseDedicatedWindow()
	r.startRemoteDesktopHostSession(rec, false, rpID, surfID, false)
	return surfID
}

func (r *Controller) openRemoteDesktopHostInWindow(rec kongproto.HostRecord, inSettings bool) {
	if r.openScreenApp(rec) {
		return
	}
	r.startRemoteDesktopHostSession(rec, inSettings, "", "", true)
}
