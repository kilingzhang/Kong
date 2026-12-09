package remotedesktop

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
)

const (
	rdPiPLimitFPS        = 24
	rdPiPLimitBitrateBps = 4_000_000
	rdPiPLimitScale      = 0.75
	rdBgLimitFPS         = 5
	rdBgLimitBitrateBps  = 1_200_000
	rdBgLimitScale       = 0.5
)

func (r *Controller) desiredSessionResidencyTier(st *remoteDesktopState) rdResidencyTier {
	if st == nil || !st.open {
		return rdTierBackground
	}
	if st.appLib.miniMonitor.active || st.appShot.pipActive {
		return rdTierPiP
	}
	if st.residency.parkedInBackground || st.residency.occluded || !r.isActiveSession(st) {
		return rdTierBackground
	}
	return rdTierActive
}

func (r *Controller) effectiveLimitsForTier(tier rdResidencyTier) (maxFPS, maxBps int, scale float64) {
	switch tier {
	case rdTierPiP:
		return rdPiPLimitFPS, rdPiPLimitBitrateBps, rdPiPLimitScale
	case rdTierBackground:
		if r.host.KeepBackgroundFullFPS() {
			return 0, 0, 0
		}
		return rdBgLimitFPS, rdBgLimitBitrateBps, rdBgLimitScale
	default:
		return 0, 0, 0
	}
}

func (r *Controller) applySessionResidencyTier(st *remoteDesktopState) {
	if st == nil || !st.open {
		return
	}
	prevTier := st.residency.appliedTier
	hadTier := st.residency.tierApplied
	tier := r.desiredSessionResidencyTier(st)
	st.residency.tier = tier
	st.syncTelemetryFlags()
	maxFPS, maxBps, scale := r.effectiveLimitsForTier(tier)
	becameVisible := r.syncSessionAudioAndVisibility(st, tier)

	sameLimits := hadTier &&
		st.residency.appliedTier == tier &&
		st.residency.appliedFPS == maxFPS &&
		st.residency.appliedBps == maxBps &&
		st.residency.appliedScale == scale
	if st.stream == nil {
		if becameVisible && st.apple != nil && st.apple.session != nil && st.apple.hpStatus.Active {
			sess := st.apple.session
			go sess.RequestHPKeyframe()
		}
		return
	}
	if sameLimits {
		if becameVisible {
			stream := st.stream
			go func() {
				_ = stream.RequestKeyframe()
				_ = stream.RequestKeyframeReliable()
				_ = stream.ProbeLiveness()
			}()
		}
		return
	}
	st.residency.appliedTier = tier
	st.residency.appliedFPS = maxFPS
	st.residency.appliedBps = maxBps
	st.residency.appliedScale = scale
	st.residency.tierApplied = true

	stream := st.stream
	wantKeyframe := becameVisible || (tier == rdTierActive && hadTier && prevTier != rdTierActive)
	go func() {
		if err := stream.SetStreamLimits(maxFPS, maxBps, scale); err != nil {
			if !errors.Is(err, kongrpc.ErrRemoteHostStreamEnded) {
				stream.AbortStalled(err)
			}
			return
		}
		if wantKeyframe {
			_ = stream.RequestKeyframe()
			_ = stream.RequestKeyframeReliable()
			_ = stream.ProbeLiveness()
		}
	}()
}

func (r *Controller) syncSessionAudioAndVisibility(st *remoteDesktopState, tier rdResidencyTier) bool {
	if st == nil {
		return false
	}
	wantVisible := tier == rdTierActive || st.appLib.miniMonitor.active || st.appShot.pipActive
	if st.stream != nil {
		st.stream.SetBackground(!wantVisible)
	}
	if st.svc == nil {
		return false
	}
	becameVisible := false
	if st.decoder.svcVisible != wantVisible {
		if err := st.svc.SetVisible(wantVisible); err == nil {
			becameVisible = !st.decoder.svcVisible && wantVisible
			st.decoder.svcVisible = wantVisible
		}
	}
	wantAudio := st.avDisplay.audioEnabled && st.phase == remoteDesktopStreaming &&
		(tier != rdTierBackground || r.host.KeepBackgroundFullFPS()) &&
		(!st.isAppleShare() || st.appleShareSupportsAudio())
	_ = st.svc.SetAudioEnabled(wantAudio)
	return becameVisible
}

func (r *Controller) restoreSessionVisibility(st *remoteDesktopState) {
	if st == nil || !st.open {
		return
	}
	wasOccluded := st.residency.occluded || st.appShot.occluded
	st.setParked(rdParkNone)
	st.clearOcclusion()
	if wasOccluded {
		r.recordRDOcclusionChanged(false, "restore_visibility", r.desiredSessionResidencyTier(st).String())
	}
	st.softKB.pausedAt = time.Time{}
	st.softKB.pausedForBackground = false
	// A screen with no place here but a window of its own gets its own app.
	if st.connMeta.embeddedRPBlockID == "" && !st.appLib.miniMonitor.active && r.host.ScreenAppsAvailable() {
		if rec, ok := r.sessionRecord(st); ok && r.openScreenApp(rec) {
			return
		}
	}
	if st.connMeta.embeddedRPBlockID != "" && !r.host.HasDedicatedWindow() && r.embedInPanel(st) {
		r.showMainWindow()
	} else {
		r.leavePanel(st)
		_ = r.host.OpenDedicatedWindow(r.WindowTitle())
	}
	r.bindRemoteDesktopLifecycle()
	r.applySessionResidencyTier(st)
	if r.isActiveSession(st) && st.leaseID == "" && r.remoteDesktopCanAutoAcquire(st) && !st.leaseInput.acquiringLease && !st.busy {
		r.remoteDesktopAcquireControl()
	}
	r.syncRemoteDesktopNativeInteraction()
	r.NotifyNetworkOrHostReady(st.hostID)
	r.host.InvalidateAllWindows()
}

// ParkActiveToBackground hides the dedicated Remote Desktop window (if any) and
// moves the active session into low-bandwidth background residency without disconnecting.
func (r *Controller) ParkActiveToBackground() {
	if r == nil {
		return
	}
	st := r.remoteDesktopState()
	if !st.open {
		return
	}
	if st.leaseID != "" && len(st.softKB.modifiers) > 0 {
		releaseRemoteKeys(st.client, curSessionID(st), st.leaseID, st.softKB.modifiers, st.target.DisplayID)
	}
	st.cursorClip.pointerLock.release()
	st.viewportHUD.pointerLocked = false
	st.viewportHUD.pointerLockHintUntil = time.Time{}
	// Before leaving the mini monitor, which would otherwise take a window
	// that came from full screen back there just to hide it.
	if dw := r.host.DedicatedWindow(); dw != nil && !dw.IsDestroyed() {
		r.mini.hide(dw)
	}
	if st.appLib.miniMonitor.active {
		r.exitRDFloatingPiPStateOnly(st)
	}
	st.setParked(rdParkUser)
	r.applySessionResidencyTier(st)
	r.syncRemoteDesktopNativeInteraction()
	r.host.InvalidateAllWindows()
}

func curSessionID(st *remoteDesktopState) string {
	if st == nil {
		return ""
	}
	return st.sessionID
}

// HandleDedicatedWindowCloseRequest handles closing the dedicated Remote Desktop
// window (red X): by default keeps the session live in background and hides the window.
// Returns true when the native close event should be prevented (window hidden or PiP entered).
func (r *Controller) HandleDedicatedWindowCloseRequest() bool {
	if r == nil {
		return false
	}
	if r.host.AppQuitting() {
		// The app is quitting or relaunching: the session ends with it
		// instead of being parked in a process that is going away.
		r.mini.beforeClose()
		return false
	}
	st := r.remoteDesktopState()
	if !st.open {
		return false
	}
	switch r.host.CloseWindowAction() {
	case "disconnect":
		r.DisconnectSession(st.connMeta.sessionKey, true)
		return false
	case "pip":
		if !st.appLib.miniMonitor.active {
			r.enterRDMiniMonitor(st)
		}
		return true
	default:
		r.ParkActiveToBackground()
		if !st.residency.closeToastShown {
			st.residency.closeToastShown = true
			tx := r.host.Msg()
			r.host.QueueToast("info", tx.RemoteDesktopToastBackgroundedTitle(), tx.RemoteDesktopToastBackgroundedDetail())
		}
		return true
	}
}

// HandleDedicatedWindowMinimize switches to Floating PiP if configured, or
// drops the stream to background tier while minimized.
func (r *Controller) HandleDedicatedWindowMinimize() {
	if r == nil {
		return
	}
	st := r.remoteDesktopState()
	if !st.open {
		return
	}
	if r.host.AutoPiPOnMinimize() && !st.appLib.miniMonitor.active {
		if dw := r.host.DedicatedWindow(); dw != nil && !dw.IsDestroyed() {
			dw.Show()
		}
		r.enterRDMiniMonitor(st)
		return
	}
	st.setParked(rdParkOSBackground)
	r.applySessionResidencyTier(st)
	r.host.InvalidateAllWindows()
}

func rdReconnectBackoff(attempt int) time.Duration {
	switch {
	case attempt <= 1:
		return 300 * time.Millisecond
	case attempt == 2:
		return 800 * time.Millisecond
	case attempt == 3:
		return 1500 * time.Millisecond
	case attempt == 4:
		return 3 * time.Second
	case attempt == 5:
		return 6 * time.Second
	case attempt == 6:
		return 10 * time.Second
	default:
		return 15 * time.Second
	}
}

type rdReconnectWaitArgs struct {
	key         string
	gen         uint64
	seq         uint64
	delay       time.Duration
	wakeCh      <-chan struct{}
	rec         kongproto.HostRecord
	stateDir    string
	clientLabel func(context.Context) string
}

func (r *Controller) scheduleSessionReconnect(st *remoteDesktopState, err error) {
	if r == nil || st == nil || !st.open || st.gen == 0 {
		return
	}
	if remoteDesktopLooksPermanentError(err) {
		st.residency.reconnecting = false
		st.residency.reconnectNextAt = time.Time{}
		phase, detail := remoteDesktopPhaseForError(err)
		switch {
		case errors.Is(err, errRemoteDesktopNoEncryptedRoute):
			phase = remoteDesktopNeedsEncryption
		case errors.Is(err, errRemoteDesktopNeedsPairing), phase == remoteDesktopError && remoteDesktopLooksUnauthorized(err):
			phase = remoteDesktopNeedsPairing
		}
		st.switching = false
		st.phase = phase
		st.detail = detail
		return
	}
	st.residency.reconnecting = true
	st.residency.reconnectAttempt++
	st.residency.reconnectSeq++
	if err != nil {
		st.residency.lastDisconnectErr = err.Error()
	}
	st.switching = false
	if st.surface == nil && st.decoder.videoBitmap == nil && st.decoder.jpeg == nil {
		st.phase = remoteDesktopConnecting
	}
	st.detail = ""
	if st.residency.reconnectWake == nil {
		st.residency.reconnectWake = make(chan struct{}, 1)
	}
	delay := rdReconnectBackoff(st.residency.reconnectAttempt)
	st.residency.reconnectNextAt = time.Now().Add(delay)
	rec := r.remoteHostRecord(st.recordID)
	args := rdReconnectWaitArgs{
		key:         st.connMeta.sessionKey,
		gen:         st.gen,
		seq:         st.residency.reconnectSeq,
		delay:       delay,
		wakeCh:      st.residency.reconnectWake,
		rec:         rec,
		stateDir:    r.host.StateDir(),
		clientLabel: r.host.ClientLabelLookup(),
	}
	go r.runSessionReconnectWait(args)
}

func (r *Controller) runSessionReconnectWait(args rdReconnectWaitArgs) {
	delay := args.delay
	if delay <= 0 {
		delay = 300 * time.Millisecond
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-args.wakeCh:
	}

	var (
		existingClient *kongrpc.Client
		proceed        bool
		latestRec      kongproto.HostRecord
	)
	checkDone := make(chan struct{})
	r.host.RunHubUIUpdate(func() {
		defer close(checkDone)
		st := r.sessionByGen(args.gen)
		if st == nil || !st.open || st.gen != args.gen || st.residency.reconnectSeq != args.seq || st.stream != nil || st.busy {
			return
		}
		existingClient = st.client
		latestRec = r.remoteHostRecord(kit.FirstNonEmptyString(st.recordID, st.hostID))
		if latestRec.ID == "" && latestRec.HostID == "" {
			latestRec = args.rec
		}
		proceed = true
	})
	<-checkDone
	if !proceed {
		return
	}

	if existingClient != nil {
		if remoteDesktopClientSatisfiesRoutePolicy(latestRec, existingClient) && r.tryFastStreamRecover(args.gen, args.seq, existingClient) {
			return
		}
		r.host.RunHubUIUpdate(func() {
			if st := r.sessionByGen(args.gen); st != nil && st.client == existingClient && st.gen == args.gen {
				st.client = nil
			}
		})
		existingClient.Close(context.Background())
	}

	var (
		canDial   bool
		dialRec   kongproto.HostRecord
		primaryEP string
	)
	dialDone := make(chan struct{})
	r.host.RunHubUIUpdate(func() {
		defer close(dialDone)
		st := r.sessionByGen(args.gen)
		if st == nil || !st.open || st.gen != args.gen || st.residency.reconnectSeq != args.seq || st.stream != nil {
			return
		}
		dialRec = r.remoteHostRecord(kit.FirstNonEmptyString(st.recordID, st.hostID))
		if dialRec.ID == "" && dialRec.HostID == "" {
			dialRec = args.rec
		}
		primaryEP = r.desktopEndpointFor(dialRec)
		canDial = true
	})
	<-dialDone
	if canDial {
		r.remoteDesktopConnectAsync(args.gen, primaryEP, dialRec, args.stateDir, args.clientLabel)
	}
}

func (r *Controller) tryFastStreamRecover(gen, seq uint64, client *kongrpc.Client) bool {
	pCtx, pCancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	var probe kongproto.RemoteHostStatus
	_, pErr := client.Call(pCtx, "remotehost.status", map[string]any{}, &probe)
	pCancel()
	if pErr != nil {
		return false
	}

	var (
		prevSessionID string
		prevCodec     kongproto.RemoteHostCodec
		prevFPS       int
		target        kongproto.RemoteHostTarget
		params        remoteHostStreamAttachParams
		canReattach   bool
		stillValid    bool
	)
	doneCh := make(chan struct{})
	r.host.RunHubUIUpdate(func() {
		defer close(doneCh)
		st := r.sessionByGen(gen)
		if st == nil || !st.open || st.gen != gen || st.residency.reconnectSeq != seq || st.stream != nil || st.busy || st.client != client || !st.targetValid() {
			return
		}
		stillValid = true
		target = st.target
		if st.leaseInput.lastSessionID != "" && !st.decoder.preferJPEG {
			canReattach = true
			prevSessionID = st.leaseInput.lastSessionID
			prevCodec = st.codec
			prevFPS = st.decoder.streamFPS
			st.streamGen++
			params = remoteHostStreamAttachParams{
				gen:            gen,
				streamGen:      st.streamGen,
				client:         client,
				sessionID:      prevSessionID,
				codec:          prevCodec,
				streamFPS:      prevFPS,
				audioSvcPtr:    st.ensureAudioSvcPtr(),
				telemetryFlags: st.ensureTelemetryFlags(),
				target:         target,
			}
		}
	})
	<-doneCh
	if !stillValid {
		return true
	}

	if canReattach {
		rCtx, rCancel := context.WithTimeout(context.Background(), 4*time.Second)
		var tRes struct {
			Ticket string `json:"ticket"`
		}
		_, tErr := client.Call(rCtx, "remotehost.ticket", map[string]any{"session_id": prevSessionID}, &tRes)
		if tErr == nil && tRes.Ticket != "" {
			if stream, dErr := client.DialHostStream(rCtx, prevSessionID, tRes.Ticket); dErr == nil {
				rCancel()
				params.stream = stream
				r.attachRemoteHostStream(params)
				return true
			}
		}
		rCancel()
	}

	var refreshedDisplays []kongproto.RemoteHostDisplay
	if target.Kind == "display" {
		dCtx, dCancel := context.WithTimeout(context.Background(), 2*time.Second)
		var dOut struct {
			Displays []kongproto.RemoteHostDisplay `json:"displays"`
		}
		if _, dErr := client.Call(dCtx, "remotehost.displays", map[string]any{}, &dOut); dErr == nil && len(dOut.Displays) > 0 {
			refreshedDisplays = dOut.Displays
		}
		dCancel()
	}

	resCh := make(chan bool, 1)
	r.host.PostHubUIUpdate(func() {
		st := r.sessionByGen(gen)
		if st == nil || !st.open || st.gen != gen || st.residency.reconnectSeq != seq || st.stream != nil || st.client != client {
			resCh <- true
			return
		}
		if canReattach {
			st.leaseInput.lastSessionID = ""
		}
		if len(refreshedDisplays) > 0 {
			if !r.remoteDesktopIsAppMode(st) && !st.avDisplay.virtualDisplayOn {
				filtered := make([]kongproto.RemoteHostDisplay, 0, len(refreshedDisplays))
				for _, d := range refreshedDisplays {
					if !isKongVirtualDisplay(d) {
						filtered = append(filtered, d)
					}
				}
				if len(filtered) > 0 {
					st.displays = filtered
				} else {
					st.displays = refreshedDisplays
				}
			} else {
				st.displays = refreshedDisplays
			}
		}
		if st.target.Kind == "display" && len(st.displays) > 0 {
			found := false
			for _, d := range st.displays {
				if d.ID == st.target.DisplayID {
					found = true
					break
				}
			}
			if !found {
				if phys, ok := pickPreferredPhysicalDisplay(st.displays, 0); ok {
					st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: phys.ID}
				}
			}
		}
		if st.busy || !st.targetValid() {
			resCh <- false
			return
		}
		st.status = probe
		r.startRemoteDesktopTargetSession(st, st.target, false)
		resCh <- true
	})
	return <-resCh
}

// NotifyNetworkOrHostReady immediately wakes reconnecting sessions matching hostID
// (or all reconnecting sessions when hostID is empty).
func (r *Controller) NotifyNetworkOrHostReady(hostID string) {
	if r == nil {
		return
	}
	target := strings.TrimSpace(hostID)
	wakeSession := func(st *remoteDesktopState) {
		if st == nil || !st.open || !st.residency.reconnecting || st.residency.reconnectWake == nil {
			return
		}
		if target != "" && !strings.EqualFold(st.hostID, target) && !strings.EqualFold(st.recordID, target) && !strings.EqualFold(st.connMeta.sessionKey, target) {
			return
		}
		select {
		case st.residency.reconnectWake <- struct{}{}:
		default:
		}
	}
	for _, st := range r.sessions {
		wakeSession(st)
	}
	wakeSession(&r.idle)
}

func remoteDesktopSessionMatchesHost(st *remoteDesktopState, recordID, hostID string) bool {
	if st == nil || !st.open {
		return false
	}
	stRecID := strings.TrimSpace(st.recordID)
	stHostID := strings.TrimSpace(st.hostID)
	wantRecID := strings.TrimSpace(recordID)
	wantHostID := strings.TrimSpace(hostID)
	if wantRecID != "" && (strings.EqualFold(stRecID, wantRecID) || strings.EqualFold(stHostID, wantRecID)) {
		return true
	}
	if wantHostID != "" && (strings.EqualFold(stHostID, wantHostID) || strings.EqualFold(stRecID, wantHostID)) {
		return true
	}
	return false
}

func (r *Controller) matchingOpenSessions(recordID, hostID string) []*remoteDesktopState {
	if r == nil {
		return nil
	}
	var out []*remoteDesktopState
	addIfMatch := func(st *remoteDesktopState) {
		if !remoteDesktopSessionMatchesHost(st, recordID, hostID) {
			return
		}
		for _, existing := range out {
			if existing == st {
				return
			}
		}
		out = append(out, st)
	}
	for _, st := range r.sessions {
		addIfMatch(st)
	}
	addIfMatch(&r.idle)
	return out
}

// NotifyHostRoutePolicyChanged reconciles open Remote Desktop sessions with an
// updated RoutePolicy or P2PPolicy so host and desktop sessions switch channels together.
func (r *Controller) NotifyHostRoutePolicyChanged(recordID, hostID string, prevRoute, nextRoute kongproto.HostRoutePolicy, prevP2P, nextP2P kongproto.HostP2PPolicy) {
	if r == nil {
		return
	}
	prevRoute = kongproto.NormalizeHostRoutePolicy(prevRoute)
	nextRoute = kongproto.NormalizeHostRoutePolicy(nextRoute)
	prevP2P = kongproto.NormalizeHostP2PPolicy(prevP2P)
	nextP2P = kongproto.NormalizeHostP2PPolicy(nextP2P)
	if prevRoute == nextRoute && prevP2P == nextP2P {
		return
	}
	nextFixed := nextRoute.FixedChannel()
	prevFixed := prevRoute.FixedChannel()
	p2pChanged := prevP2P != nextP2P
	for _, st := range r.matchingOpenSessions(recordID, hostID) {
		if st.phase == remoteDesktopNeedsPairing || st.phase == remoteDesktopAppleShareAuth {
			continue
		}
		rec := r.remoteHostRecord(kit.FirstNonEmptyString(st.recordID, st.hostID))
		if rec.ID == "" {
			rec.ID = kit.FirstNonEmptyString(st.recordID, recordID)
		}
		if rec.HostID == "" {
			rec.HostID = kit.FirstNonEmptyString(st.hostID, hostID)
		}
		rec.RoutePolicy = nextRoute
		rec.P2PPolicy = nextP2P

		shouldReconnect := false
		switch {
		case st.isAppleShare():
			if st.applePreferredMode() == kongproto.RemoteDesktopModeAuto &&
				(nextFixed == kongproto.HostRouteChannelP2P || nextFixed == kongproto.HostRouteChannelRelay || nextFixed == kongproto.HostRouteChannelSSH) {
				shouldReconnect = true
			} else if strings.TrimSpace(rec.AppleShareAddr) == "" &&
				(nextFixed == kongproto.HostRouteChannelLAN || nextFixed == kongproto.HostRouteChannelTailscale) {
				if nextAddr := deriveAppleShareAddr(rec); nextAddr != "" && !strings.EqualFold(nextAddr, strings.TrimSpace(st.apple.addr)) {
					shouldReconnect = true
				}
			}
		case st.residency.reconnecting || st.phase == remoteDesktopConnecting || st.phase == remoteDesktopError || st.phase == remoteDesktopNeedsEncryption:
			shouldReconnect = true
		case st.client != nil:
			activeCh := remoteDesktopClientChannel(rec, st.client)
			if nextFixed != "" {
				shouldReconnect = activeCh != nextFixed || (nextFixed == kongproto.HostRouteChannelP2P && p2pChanged)
			} else if p2pChanged && activeCh == kongproto.HostRouteChannelP2P {
				shouldReconnect = true
			} else if prevFixed != "" {
				conn, ok := r.host.HostConnSnapshot(kit.FirstNonEmptyString(rec.ID, st.recordID))
				if !ok && st.hostID != "" {
					conn, ok = r.host.HostConnSnapshot(st.hostID)
				}
				if ok && conn.Connected {
					hostCh := remoteDesktopEndpointChannel(rec, conn.ActiveEndpoint)
					if hostCh != "" && hostCh != activeCh {
						shouldReconnect = true
					}
				}
			}
		}
		if shouldReconnect {
			r.recordRDDiag("rd_route_policy_switch", map[string]any{
				"record_id":    st.recordID,
				"host_id":      st.hostID,
				"prev_route":   string(prevRoute.Mode),
				"next_route":   string(nextRoute.Mode),
				"next_channel": nextFixed,
				"p2p_changed":  p2pChanged,
			})
			r.remoteDesktopRetryConnectSession(st)
		}
	}
}

// NotifyHostActiveRouteChanged moves active auto-mode Remote Desktop sessions to
// follow when the underlying host connection switches to a different channel.
func (r *Controller) NotifyHostActiveRouteChanged(recordID, hostID, activeChannel, activeEndpoint string) {
	if r == nil {
		return
	}
	targetCh := normalizeRemoteDesktopRouteChannel(activeChannel)
	if !kongproto.IsHostRouteChannel(targetCh) {
		return
	}
	cleanEP := strings.TrimSpace(activeEndpoint)
	for _, st := range r.matchingOpenSessions(recordID, hostID) {
		if st.isAppleShare() || st.client == nil || st.residency.reconnecting {
			continue
		}
		if st.phase != remoteDesktopStreaming && st.phase != remoteDesktopReady {
			continue
		}
		rec := r.remoteHostRecord(kit.FirstNonEmptyString(st.recordID, st.hostID))
		if kongproto.NormalizeHostRoutePolicy(rec.RoutePolicy).FixedChannel() != "" {
			continue
		}
		activeCh := remoteDesktopClientChannel(rec, st.client)
		if activeCh != "" && activeCh != targetCh {
			r.recordRDDiag("rd_host_route_follow", map[string]any{
				"record_id": st.recordID,
				"host_id":   st.hostID,
				"from":      activeCh,
				"to":        targetCh,
				"endpoint":  cleanEP,
			})
			r.remoteDesktopRetryConnectSessionWithEndpoint(st, cleanEP)
		}
	}
}

// TriggerImmediateReconnect resets wait delay for key (or active session) immediately.
func (r *Controller) TriggerImmediateReconnect(key string) {
	if r == nil {
		return
	}
	st := r.sessionByKey(key)
	if st == nil {
		st = r.remoteDesktopState()
	}
	if st == nil || !st.open {
		return
	}
	if st.residency.reconnecting && st.residency.reconnectWake != nil {
		select {
		case st.residency.reconnectWake <- struct{}{}:
			return
		default:
		}
	}
	r.remoteDesktopRetryConnectSession(st)
}

func (r *Controller) renderRDReconnectingPill(c *ui.Context, ch rdChromePalette, tx locales.Messages, st *remoteDesktopState) {
	if st == nil || !st.residency.reconnecting {
		return
	}
	n := max(1, st.residency.reconnectAttempt)
	msg := tx.RemoteDesktopReconnectingAttempt(strconv.Itoa(n))
	mini := st.appLib.miniMonitor.active
	wrap := ui.Row(c.Key("rd-reconnecting-pill-wrap")).Absolute().Left(12).Right(12)
	if mini {
		wrap.Bottom(10).Justify(ui.Center)
	} else {
		wrap.Top(12).Justify(ui.End)
	}
	wrap.PassThrough().Children(func() {
		ui.Row(c.Key("rd-reconnecting-pill")).Padding(6, 10).Gap(8).Radius(16).AlignItems(ui.Center).
			Background(ui.RGBA(17, 19, 27, 0.88)).Border(0.5, ch.amber.Alpha(0.5)).
			Shadow(0, 4, 16, 0, ui.RGBA(0, 0, 0, 0.35)).Children(func() {
			ui.Box(c).Size(7, 7).Radius(3.5).Background(ch.amber).Shrink(0)
			ui.Text(c, msg).FontSize(11.5).FontWeight(500).TextColor(ui.Hex("#FFFFFF")).SingleLine()

			retryBtn := ui.ButtonBase(c.Key("rd-reconnect-now-btn")).Height(22).Padding(0, 8).Radius(11).Center().
				Background(ch.accent).Label(tx.RemoteDesktopRetryNow())
			retryBtn.Children(func() {
				ui.Text(c, tx.RemoteDesktopRetryNow()).FontSize(11).FontWeight(600).TextColor(ui.Hex("#FFFFFF")).SingleLine()
			})
			retryBtn.OnClick(func() {
				r.TriggerImmediateReconnect(st.connMeta.sessionKey)
			})
			if mini {
				return
			}

			discBtn := ui.ButtonBase(c.Key("rd-reconnect-disconnect-btn")).Height(22).Padding(0, 8).Radius(11).Center().
				Background(ch.pillBg).Border(0.5, ch.pillBorder).Label(tx.RemoteDesktopDisconnect())
			if discBtn.Hovered() {
				discBtn.Background(ch.dangerBg).Border(0.5, ch.dangerBorder)
			}
			discBtn.Children(func() {
				fg := ui.Hex("#FFFFFF").Alpha(0.85)
				if discBtn.Hovered() {
					fg = ch.danger
				}
				ui.Text(c, tx.RemoteDesktopDisconnect()).FontSize(11).FontWeight(500).TextColor(fg).SingleLine()
			})
			discBtn.OnClick(func() {
				r.DisconnectSession(st.connMeta.sessionKey, true)
			})
		})
	})
}

func remoteDesktopLooksPermanentError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, errRemoteDesktopNoEncryptedRoute) || errors.Is(err, errRemoteDesktopNeedsPairing) {
		return true
	}
	return remoteDesktopErrorIsTerminal(err) || remoteDesktopLooksUnauthorized(err)
}
