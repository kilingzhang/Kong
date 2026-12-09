package remotedesktop

import (
	"slices"
	"strings"
	"time"

	"kong/internal/client/screenapp"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
)

// On a desktop each computer's screen runs as an app of its own, with its own
// window and Dock icon, so that Cmd+Tab moves between computers and any number
// stay connected. A computer is in one place at a time: its own app, or the
// side panel for one the user moved there.

// ScreenApp is one computer's screen running as its own app.
type ScreenApp interface {
	// Show brings the app and its window forward.
	Show()
	ToggleMiniMonitor()
	// Close disconnects and quits it.
	Close()
	// Report is the latest the app said about its session.
	Report() screenapp.Report
}

type rdScreenApp struct {
	app ScreenApp
	rec kongproto.HostRecord
}

type rdScreenApps struct {
	byKey map[string]*rdScreenApp
	order []string
	// away is the app the way back tab stands for, "" for a window of this
	// process.
	away string
}

func (r *Controller) screenAppFor(rec kongproto.HostRecord) (string, *rdScreenApp) {
	recID, hostID := strings.TrimSpace(rec.ID), strings.TrimSpace(rec.HostID)
	for _, key := range r.apps.order {
		a := r.apps.byKey[key]
		if key == canonicalSessionKey(rec) ||
			(recID != "" && strings.EqualFold(a.rec.ID, recID)) ||
			(hostID != "" && strings.EqualFold(a.rec.HostID, hostID)) {
			return key, a
		}
	}
	return "", nil
}

// opensInOwnApp reports whether rec, connected to nowhere yet, belongs in an
// app of its own.
func (r *Controller) opensInOwnApp(rec kongproto.HostRecord) bool {
	if !r.host.ScreenAppsAvailable() || r.host.OpensInPanel(canonicalSessionKey(rec)) {
		return false
	}
	st, _ := r.findSessionForRecord(rec)
	return st == nil || st.connMeta.embeddedRPBlockID == ""
}

// openScreenApp shows rec's screen in an app of its own, starting it if need
// be. It reports false where screens stay in this process.
func (r *Controller) openScreenApp(rec kongproto.HostRecord) bool {
	if !r.host.ScreenAppsAvailable() {
		return false
	}
	rec = r.enrichRemoteDesktopHostRecord(rec)
	if _, a := r.screenAppFor(rec); a != nil {
		a.app.Show()
		return true
	}
	key := canonicalSessionKey(rec)
	started := &rdScreenApp{rec: rec}
	app, err := r.host.StartScreenApp(rec, func() { r.forgetScreenApp(key, started) })
	if err != nil {
		tx := r.host.Msg()
		r.host.QueueToast("error", tx.RemoteDesktopScreenAppFailed(), err.Error())
		return false
	}
	started.app = app
	if st, _ := r.findSessionForRecord(rec); st != nil {
		r.handOverToScreenApp(st, key)
	}
	if r.apps.byKey == nil {
		r.apps.byKey = map[string]*rdScreenApp{}
	}
	r.apps.byKey[key] = started
	r.apps.order = append(r.apps.order, key)
	r.host.InvalidateAllWindows()
	return true
}

// handOverToScreenApp ends this process's session for a computer that now has
// its own app, leaving its side panel tab as the way back.
func (r *Controller) handOverToScreenApp(st *remoteDesktopState, key string) {
	wasActive := r.isActiveSession(st)
	tab := st.panelTab()
	// A screen already in a window of this process left its tab behind.
	if tab.rpID == "" && wasActive && r.screenInOwnWindow() {
		tab = r.away
	}
	if tab.rpID != "" {
		r.setAwayTab(tab)
		r.apps.away = key
		st.connMeta.embeddedRPBlockID = ""
		st.connMeta.embeddedSurfaceID = ""
	}
	r.disconnectSessionWith(st, true, false)
	if wasActive {
		r.host.CloseDedicatedWindow()
	}
}

// forgetScreenApp drops an app that has quit or is quitting.
func (r *Controller) forgetScreenApp(key string, a *rdScreenApp) {
	if r.apps.byKey[key] != a {
		return
	}
	delete(r.apps.byKey, key)
	r.apps.order = slices.DeleteFunc(r.apps.order, func(k string) bool { return k == key })
	if r.apps.away == key {
		r.takeAwayTab(rdPanelTab{})
	}
	r.host.InvalidateAllWindows()
}

func (r *Controller) closeScreenApp(key string) bool {
	a := r.apps.byKey[key]
	if a == nil {
		return false
	}
	a.app.Close()
	r.forgetScreenApp(key, a)
	return true
}

// TakeIntoPanel quits a computer's app and shows it in the side panel, where
// the computer then keeps opening.
func (r *Controller) TakeIntoPanel(app ScreenApp) {
	i := slices.IndexFunc(r.apps.order, func(key string) bool { return r.apps.byKey[key].app == app })
	anchorID := r.remoteDesktopWorkspaceAnchorBlockID()
	if i < 0 || anchorID == "" {
		return
	}
	key := r.apps.order[i]
	a := r.apps.byKey[key]
	r.host.SetOpensInPanel(key, true)
	// Kept for the embedding below to reuse.
	if r.apps.away == key {
		r.apps.away = ""
	}
	r.closeScreenApp(key)
	r.host.CloseInWindowSettings()
	r.openRemoteDesktopHostEmbedded(a.rec, anchorID)
	r.showMainWindow()
}

// DialableHosts are the computers that can be opened, each with what is known
// about reaching it.
func (r *Controller) DialableHosts() []kongproto.HostRecord {
	hosts := r.enabledRemoteHosts()
	for i := range hosts {
		hosts[i] = r.enrichRemoteDesktopHostRecord(hosts[i])
	}
	return hosts
}

// FollowRoute applies what changed about reaching a computer: its route
// settings, or the main app's connection moving to another endpoint.
func (r *Controller) FollowRoute(prev, next kongproto.HostRecord, prevEndpoint, endpoint string) {
	r.NotifyHostRoutePolicyChanged(next.ID, next.HostID, prev.RoutePolicy, next.RoutePolicy, prev.P2PPolicy, next.P2PPolicy)
	if prevEndpoint != "" && endpoint != "" && endpoint != prevEndpoint {
		r.NotifyHostActiveRouteChanged(next.ID, next.HostID, remoteDesktopEndpointChannel(next, endpoint), endpoint)
	}
}

// OpenInWindow connects to rec in this process's own window.
func (r *Controller) OpenInWindow(rec kongproto.HostRecord) {
	r.openRemoteDesktopHostInWindow(rec, false)
}

// ShowWindow brings the active session's window back, from the background too.
func (r *Controller) ShowWindow() {
	r.restoreSessionVisibility(r.remoteDesktopState())
}

// ToggleMiniMonitor shrinks the active session to the mini monitor and back.
func (r *Controller) ToggleMiniMonitor() {
	r.ToggleFloatingPiPForSession(r.activeKey)
}

// ScreenReport describes the active session for the main app.
func (r *Controller) ScreenReport() (screenapp.Report, bool) {
	var report screenapp.Report
	sessions := r.ResidentSessions()
	i := slices.IndexFunc(sessions, func(s ResidentSessionSummary) bool { return s.Key == r.activeKey })
	if i < 0 {
		return report, false
	}
	s := sessions[i]
	report.Label, report.Phase, report.Tier = s.Label, s.Phase, s.Tier
	report.Controlling, report.ReconnectAttempt, report.MiniMonitor = s.Controlling, s.ReconnectAttempt, s.PiP
	for _, m := range r.ActiveMediaLinks() {
		if m.Key != s.Key {
			continue
		}
		report.TransportKind, report.PathKind, report.Codec = m.TransportKind, m.PathKind, m.Codec
		report.RTTMs, report.BitrateBps, report.LossPct = m.RTTMs, m.BitrateBps, m.LossPct
		report.TxBytes, report.RxBytes = m.TxBytes, m.RxBytes
		report.FPS, report.Width, report.Height = m.FPS, m.Width, m.Height
	}
	return report, true
}

// WaitForReleases waits for disconnected computers to be told, so that quitting
// right after does not leave one holding control or a virtual display.
func (r *Controller) WaitForReleases(timeout time.Duration) {
	done := make(chan struct{})
	go func() {
		r.releases.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(timeout):
	}
}

func (r *Controller) screenAppSessions() []ResidentSessionSummary {
	out := make([]ResidentSessionSummary, 0, len(r.apps.order))
	for _, key := range r.apps.order {
		a := r.apps.byKey[key]
		report := a.app.Report()
		out = append(out, ResidentSessionSummary{
			Key:              key,
			HostID:           a.rec.HostID,
			RecordID:         a.rec.ID,
			Label:            kit.FirstNonEmptyString(report.Label, remoteDesktopRecordDisplayLabel(a.rec)),
			Phase:            kit.FirstNonEmptyString(report.Phase, "connecting"),
			Tier:             kit.FirstNonEmptyString(report.Tier, rdTierActive.String()),
			Controlling:      report.Controlling,
			ReconnectAttempt: report.ReconnectAttempt,
			Active:           report.Tier == rdTierActive.String(),
			PiP:              report.MiniMonitor,
		})
	}
	return out
}

func (r *Controller) screenAppMediaLinks() []ActiveMediaLinkSummary {
	var out []ActiveMediaLinkSummary
	for _, key := range r.apps.order {
		a := r.apps.byKey[key]
		report := a.app.Report()
		if report.Phase == "" {
			continue
		}
		out = append(out, ActiveMediaLinkSummary{
			Key:           key,
			RecordID:      a.rec.ID,
			HostID:        a.rec.HostID,
			Label:         report.Label,
			TransportKind: report.TransportKind,
			PathKind:      report.PathKind,
			RTTMs:         report.RTTMs,
			BitrateBps:    report.BitrateBps,
			TxBytes:       report.TxBytes,
			RxBytes:       report.RxBytes,
			Codec:         report.Codec,
			FPS:           report.FPS,
			Width:         report.Width,
			Height:        report.Height,
			LossPct:       report.LossPct,
		})
	}
	return out
}
