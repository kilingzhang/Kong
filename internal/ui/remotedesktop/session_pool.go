package remotedesktop

import (
	"context"
	"slices"
	"strings"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
)

func canonicalSessionKey(rec kongproto.HostRecord) string {
	return kit.FirstNonEmptyString(
		strings.TrimSpace(rec.ID),
		strings.TrimSpace(rec.HostID),
		strings.TrimSpace(rec.Label),
	)
}

func remoteDesktopRecordDisplayLabel(rec kongproto.HostRecord) string {
	var cardLabel, cardHostname string
	if rec.Card != nil {
		cardLabel = rec.Card.Label
		cardHostname = rec.Card.Capabilities.Hostname
	}
	return kit.FirstDisplayHostLabel(rec.Label, cardLabel, cardHostname)
}

func (r *Controller) remoteDesktopHostLabelFromSnapshots(st *remoteDesktopState) string {
	if r == nil || st == nil {
		return ""
	}
	for _, rec := range r.host.RemoteHostsSnapshot() {
		idMatch := st.recordID != "" && strings.EqualFold(strings.TrimSpace(st.recordID), strings.TrimSpace(rec.ID))
		hostMatch := st.hostID != "" && strings.EqualFold(strings.TrimSpace(st.hostID), strings.TrimSpace(rec.HostID))
		if !idMatch && !hostMatch {
			continue
		}
		if lbl := remoteDesktopRecordDisplayLabel(rec); lbl != "" {
			return lbl
		}
	}
	snap := r.host.IngressHostSnapshot()
	var cardLabel, cardHostname string
	if snap.ServerNodeCard != nil {
		cardLabel = snap.ServerNodeCard.Label
		cardHostname = snap.ServerNodeCard.Capabilities.Hostname
	}
	return kit.FirstDisplayHostLabel(snap.ActiveLabel, cardLabel, cardHostname)
}

func (r *Controller) ensurePool() {
	if r.sessions == nil {
		r.sessions = make(map[string]*remoteDesktopState)
	}
}

func (r *Controller) allocateGen() uint64 {
	r.nextGen++
	return r.nextGen
}

func (r *Controller) isActiveSession(st *remoteDesktopState) bool {
	if r == nil || st == nil {
		return false
	}
	if r.activeKey != "" && r.sessions != nil && r.sessions[r.activeKey] == st {
		return true
	}
	return st == &r.idle && r.activeKey == ""
}

func (r *Controller) sessionByKey(key string) *remoteDesktopState {
	if r == nil || r.sessions == nil {
		return nil
	}
	return r.sessions[strings.TrimSpace(key)]
}

func (r *Controller) sessionByGen(gen uint64) *remoteDesktopState {
	if r == nil || gen == 0 {
		return nil
	}
	for _, st := range r.sessions {
		if st != nil && st.gen == gen {
			return st
		}
	}
	if r.idle.open && r.idle.gen == gen {
		return &r.idle
	}
	return nil
}

func (r *Controller) findSessionForRecord(rec kongproto.HostRecord) (*remoteDesktopState, string) {
	if r == nil || r.sessions == nil {
		return nil, ""
	}
	key := canonicalSessionKey(rec)
	if key != "" {
		if st := r.sessions[key]; st != nil && st.open {
			return st, key
		}
	}
	recID := strings.TrimSpace(rec.ID)
	hostID := strings.TrimSpace(rec.HostID)
	for k, st := range r.sessions {
		if st == nil || !st.open {
			continue
		}
		if (recID != "" && st.recordID == recID) || (hostID != "" && st.hostID == hostID) {
			return st, k
		}
	}
	return nil, ""
}

func (r *Controller) activatePoolKey(rec kongproto.HostRecord) (*remoteDesktopState, string, bool) {
	r.ensurePool()
	if existing, existKey, ok := r.reusePoolMatch(rec); ok {
		return existing, existKey, true
	}
	key := canonicalSessionKey(rec)
	if key == "" {
		key = "host"
	}
	if r.activeKey != "" && r.activeKey != key {
		r.parkActiveSessionForSwitch()
	}
	st := r.sessions[key]
	if st == nil {
		st = &remoteDesktopState{}
		r.sessions[key] = st
		r.appendSessionOrder(key)
	}
	st.connMeta.sessionKey = key
	r.activeKey = key
	return st, key, false
}

func (r *Controller) reusePoolMatch(rec kongproto.HostRecord) (*remoteDesktopState, string, bool) {
	existing, existKey := r.findSessionForRecord(rec)
	if existing == nil || !existing.open {
		return nil, "", false
	}
	if r.activeKey != "" && r.activeKey != existKey {
		r.parkActiveSessionForSwitch()
	}
	r.activeKey = existKey
	existing.connMeta.sessionKey = existKey
	return existing, existKey, true
}

func (r *Controller) appendSessionOrder(key string) {
	for _, k := range r.sessionOrder {
		if k == key {
			return
		}
	}
	r.sessionOrder = append(r.sessionOrder, key)
}

func (r *Controller) removeSessionFromPool(key string) {
	if r.sessions != nil {
		delete(r.sessions, key)
	}
	out := r.sessionOrder[:0]
	for _, k := range r.sessionOrder {
		if k != key {
			out = append(out, k)
		}
	}
	r.sessionOrder = out
	if r.activeKey == key {
		r.activeKey = ""
	}
}

func (r *Controller) parkActiveSessionForSwitch() {
	cur := r.remoteDesktopState()
	if cur == nil || !cur.open || cur == &r.idle {
		return
	}
	if cur.leaseID != "" && len(cur.softKB.modifiers) > 0 {
		releaseRemoteKeys(cur.client, cur.sessionID, cur.leaseID, cur.softKB.modifiers, cur.target.DisplayID)
	}
	cur.cursorClip.pointerLock.release()
	cur.viewportHUD.pointerLocked = false
	cur.viewportHUD.pointerLockHintUntil = time.Time{}
	if cur.appLib.miniMonitor.active {
		r.exitRDFloatingPiPStateOnly(cur)
	}
	r.unbindSessionLifecycle(cur)
	cur.setParked(rdParkPoolSwitch)
	r.applySessionResidencyTier(cur)
}

// ResidentSessions returns a snapshot of all live, connecting, or reconnecting
// Remote Desktop sessions in deterministic open order.
func (r *Controller) ResidentSessions() []ResidentSessionSummary {
	if r == nil || len(r.sessions)+len(r.apps.order) == 0 {
		return nil
	}
	var fallbackLabels map[string]string
	resolveLabel := func(st *remoteDesktopState) string {
		if lbl := kit.DisplayHostLabel(st.label); lbl != "" {
			return lbl
		}
		if fallbackLabels == nil {
			fallbackLabels = make(map[string]string)
			for _, rec := range r.host.RemoteHostsSnapshot() {
				lbl := remoteDesktopRecordDisplayLabel(rec)
				if lbl == "" {
					continue
				}
				for _, key := range []string{rec.ID, rec.HostID} {
					if key = strings.ToLower(strings.TrimSpace(key)); key != "" {
						fallbackLabels[key] = lbl
					}
				}
			}
			snap := r.host.IngressHostSnapshot()
			var cardLabel, cardHostname string
			if snap.ServerNodeCard != nil {
				cardLabel = snap.ServerNodeCard.Label
				cardHostname = snap.ServerNodeCard.Capabilities.Hostname
			}
			lbl := kit.FirstDisplayHostLabel(snap.ActiveLabel, cardLabel, cardHostname)
			for _, key := range []string{snap.ActiveID, snap.ServerHostID} {
				if key = strings.ToLower(strings.TrimSpace(key)); key != "" && lbl != "" {
					fallbackLabels[key] = lbl
				}
			}
		}
		for _, key := range []string{st.hostID, st.recordID} {
			if lbl := fallbackLabels[strings.ToLower(strings.TrimSpace(key))]; lbl != "" {
				return lbl
			}
		}
		return ""
	}
	out := make([]ResidentSessionSummary, 0, len(r.sessionOrder))
	seen := make(map[string]bool, len(r.sessionOrder))
	collect := func(key string, st *remoteDesktopState) {
		if st == nil || !st.open {
			return
		}
		phase := "live"
		switch {
		case st.residency.reconnecting:
			phase = "reconnecting"
		case st.phase == remoteDesktopConnecting || st.phase == remoteDesktopReady:
			phase = "connecting"
		}
		lbl := resolveLabel(st)
		tier := st.residency.tier
		if !st.residency.tierApplied {
			tier = r.desiredSessionResidencyTier(st)
		}
		out = append(out, ResidentSessionSummary{
			Key:              key,
			HostID:           st.hostID,
			RecordID:         st.recordID,
			Label:            lbl,
			Phase:            phase,
			Tier:             tier.String(),
			Controlling:      st.leaseID != "" && st.phase == remoteDesktopStreaming,
			ReconnectAttempt: st.residency.reconnectAttempt,
			Active:           r.isActiveSession(st) && !st.residency.parkedInBackground,
			PiP:              st.appLib.miniMonitor.active || st.appShot.pipActive,
		})
	}
	for _, key := range r.sessionOrder {
		seen[key] = true
		collect(key, r.sessions[key])
	}
	for key, st := range r.sessions {
		if !seen[key] {
			collect(key, st)
		}
	}
	return append(out, r.screenAppSessions()...)
}

// FocusSession brings a backgrounded or pooled Remote Desktop session back into
// the foreground window and switches it to active streaming limits.
func (r *Controller) FocusSession(key string) {
	if r == nil {
		return
	}
	if a := r.apps.byKey[key]; a != nil {
		a.app.Show()
		return
	}
	st := r.sessionByKey(key)
	if st == nil || !st.open {
		return
	}
	if r.activeKey != key {
		r.parkActiveSessionForSwitch()
		r.activeKey = key
	}
	r.restoreSessionVisibility(st)
}

// ToggleFloatingPiPForSession focuses key (if needed) and toggles Floating PiP.
func (r *Controller) ToggleFloatingPiPForSession(key string) {
	if r == nil {
		return
	}
	if a := r.apps.byKey[key]; a != nil {
		a.app.ToggleMiniMonitor()
		return
	}
	st := r.sessionByKey(key)
	if st == nil || !st.open {
		return
	}
	if r.activeKey == key && st.appLib.miniMonitor.active {
		r.exitRDMiniMonitor(st)
		r.host.InvalidateAllWindows()
		return
	}
	if r.activeKey != key {
		r.parkActiveSessionForSwitch()
		r.activeKey = key
	}
	if !r.host.HasDedicatedWindow() {
		r.restoreSessionVisibility(st)
		r.enterRDMiniMonitor(st)
	} else {
		// Shrink first: a window put away from full screen would otherwise
		// show full screen for a moment.
		r.enterRDMiniMonitor(st)
		r.restoreSessionVisibility(st)
	}
	r.host.InvalidateAllWindows()
}

// DisconnectSession explicitly tears down one pooled Remote Desktop session,
// notifies the remote host to release control & stop capture, and closes the
// dedicated window if it was active.
func (r *Controller) DisconnectSession(key string, notifyHost bool) {
	if r == nil || r.closeScreenApp(key) {
		return
	}
	st := r.sessionByKey(key)
	if st == nil {
		if key == "" || key == r.activeKey {
			r.closeRemoteDesktop(notifyHost)
		}
		return
	}
	wasActive := r.isActiveSession(st)
	r.disconnectSessionWith(st, notifyHost, true)
	if wasActive {
		r.closeOwnWindow()
		r.host.MarkVisibleActiveSessionRead()
	}
}

// CloseAll explicitly disconnects every active or backgrounded Remote Desktop session.
func (r *Controller) CloseAll(notifyHost bool) {
	if r == nil {
		return
	}
	for _, key := range slices.Clone(r.apps.order) {
		r.closeScreenApp(key)
	}
	keys := make([]string, 0, len(r.sessions))
	for key := range r.sessions {
		keys = append(keys, key)
	}
	for _, key := range keys {
		if st := r.sessions[key]; st != nil {
			r.disconnectSessionWith(st, notifyHost, false)
		}
	}
	if r.idle.needsCleanup() {
		r.disconnectSessionWith(&r.idle, notifyHost, false)
	}
	r.activeKey = ""
	r.closeOwnWindow()
	r.host.InvalidateAllWindows()
}

func (r *Controller) disconnectSessionWith(st *remoteDesktopState, notifyHost, invalidate bool) {
	if st == nil {
		return
	}
	key := st.connMeta.sessionKey
	if !st.needsCleanup() {
		if key != "" {
			r.removeSessionFromPool(key)
		}
		return
	}
	sessionID := st.sessionID
	virtualDispID := st.avDisplay.virtualDisplayID
	restoreWins := st.appLib.appModeUsed || len(st.appStage.desktopBroughtWinIDs) > 0
	destroyVD := virtualDispID != 0 || st.avDisplay.virtualDisplayOn || st.appStage.appVirtualEnsuring || hasKongVirtualDisplay(st.displays)
	client := st.client
	prevTab := st.panelTab()
	shouldNotify := notifyHost && client != nil && (sessionID != "" || destroyVD || restoreWins)
	st.softKB.pausedAt = time.Time{}
	if r.isActiveSession(st) {
		r.unbindRemoteDesktopLifecycle()
		if st.appLib.miniMonitor.active {
			r.mini.beforeClose()
			r.host.SetDedicatedWindowControlsHidden(false)
		}
	} else {
		r.unbindSessionLifecycle(st)
	}
	st.teardownLocalWith(!shouldNotify)
	st.reset()
	if key != "" {
		r.removeSessionFromPool(key)
	}
	r.dropPanelTab(prevTab)
	if invalidate {
		r.host.InvalidateAllWindows()
	}
	if !shouldNotify {
		return
	}
	r.releases.Add(1)
	go func() {
		defer r.releases.Done()
		leaveRemoteHost(client, sessionID, destroyVD, restoreWins)
	}()
}

// leaveRemoteHost ends a session and what was set up for it, then closes the
// client.
func leaveRemoteHost(client *kongrpc.Client, sessionID string, destroyVD, restoreWins bool) {
	ctx := context.Background()
	stopped := stopRemoteCapture(client, sessionID)
	if restoreWins {
		_ = client.Call(ctx, "remotehost.window.restore", map[string]any{}, nil)
	}
	if destroyVD {
		_ = client.Call(ctx, "remotehost.display.virtual.destroy", map[string]any{}, nil)
	}
	<-stopped
	client.Close(ctx)
}

// stopRemoteCapture ends a session on its computer, which gives back the
// control it had too. The returned channel closes once the computer answered.
func stopRemoteCapture(client *kongrpc.Client, sessionID string) <-chan struct{} {
	done := make(chan struct{})
	if sessionID == "" {
		close(done)
		return done
	}
	go func() {
		defer close(done)
		_ = client.Call(context.Background(), "remotehost.capture.stop", map[string]any{"session_id": sessionID}, nil)
	}()
	return done
}

// ActiveMediaLinkSummary describes one live or connecting Remote Desktop media
// stream for display in the Connections Monitor.
type ActiveMediaLinkSummary struct {
	Key           string
	RecordID      string
	HostID        string
	Label         string
	TransportKind string
	PathKind      string
	RTTMs         int64
	BitrateBps    float64
	TxBytes       uint64
	RxBytes       uint64
	Codec         string
	FPS           int
	Width         int
	Height        int
	LossPct       float64
}

// ActiveMediaLinks returns telemetry for every open Remote Desktop session.
func (r *Controller) ActiveMediaLinks() []ActiveMediaLinkSummary {
	if r == nil {
		return nil
	}
	var out []ActiveMediaLinkSummary
	seen := make(map[string]bool, len(r.sessionOrder))
	collect := func(key string, st *remoteDesktopState) {
		if st == nil || !st.open {
			return
		}
		tk := r.remoteDesktopTransportKindFor(st)
		// Every remote desktop runs on the one link to that computer, so
		// its path is the link's.
		pk := r.remoteDesktopLinkPath(st)
		rttMs := st.viewportHUD.rttMs
		if rttMs <= 0 && st.viewportHUD.rttUs > 0 {
			rttMs = st.viewportHUD.rttUs / 1000
		}
		fps := st.decoder.measuredFPS
		if fps <= 0 {
			fps = st.decoder.streamFPS
		}
		codec := strings.ToUpper(string(st.codec))
		if codec == "" && st.isAppleShare() {
			codec = "RFB"
		}
		out = append(out, ActiveMediaLinkSummary{
			Key:           key,
			RecordID:      st.recordID,
			HostID:        st.hostID,
			Label:         kit.FirstDisplayHostLabel(st.label, r.remoteDesktopHostLabelFromSnapshots(st)),
			TransportKind: tk,
			PathKind:      pk,
			RTTMs:         rttMs,
			BitrateBps:    st.viewportHUD.bitrateBps,
			TxBytes:       st.viewportHUD.txBytes,
			RxBytes:       st.viewportHUD.rxBytes,
			Codec:         codec,
			FPS:           fps,
			Width:         st.decoder.frameW,
			Height:        st.decoder.frameH,
			LossPct:       max(0.0, st.viewportHUD.link.effectiveLossPct),
		})
	}
	for _, key := range r.sessionOrder {
		seen[key] = true
		collect(key, r.sessions[key])
	}
	for key, st := range r.sessions {
		if !seen[key] {
			collect(key, st)
		}
	}
	return append(out, r.screenAppMediaLinks()...)
}
