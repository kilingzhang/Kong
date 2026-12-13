package remotedesktop

import (
	"context"
	"errors"
	"kong/internal/client/gateway"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/remoteview"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

func (r *Controller) startRemoteDesktopHostSession(rec kongproto.HostRecord, inSettings bool, embeddedRPBlockID, embeddedSurfID string, openWindow bool) {
	rec = r.enrichRemoteDesktopHostRecord(rec)
	st, key, alreadyOpen := r.activatePoolKey(rec)
	if alreadyOpen && (st.phase == remoteDesktopConnecting || st.phase == remoteDesktopStreaming || st.phase == remoteDesktopReady) {
		prev := st.panelTab()
		st.connMeta.openInSettings = inSettings
		st.connMeta.embeddedRPBlockID = embeddedRPBlockID
		st.connMeta.embeddedSurfaceID = embeddedSurfID
		if embeddedRPBlockID == "" {
			r.dropPanelTab(prev)
		}
		st.pickerOpen = false
		st.connMeta.pickerTargetBlockID = ""
		st.clearOcclusion()
		st.setParked(rdParkNone)
		if st.appLib.miniMonitor.active {
			r.exitRDFloatingPiP(st)
		}
		if openWindow {
			_ = r.host.OpenDedicatedWindow(r.WindowTitle())
			if dw := r.host.DedicatedWindow(); dw != nil && !dw.IsDestroyed() {
				dw.Show()
				dw.Focus()
			}
		}
		r.bindRemoteDesktopLifecycle()
		r.applySessionResidencyTier(st)
		r.syncRemoteDesktopNativeInteraction()
		r.NotifyNetworkOrHostReady(st.hostID)
		r.host.InvalidateAllWindows()
		return
	}
	prev := st.panelTab()
	st.connMeta.embeddedRPBlockID = ""
	st.connMeta.embeddedSurfaceID = ""
	if embeddedRPBlockID == "" {
		r.dropPanelTab(prev)
	}
	r.disconnectSessionWith(st, true, false)
	st, key, _ = r.activatePoolKey(rec)
	gen := r.allocateGen()
	st.gen = gen
	st.connMeta.sessionKey = key
	st.open = true
	st.connMeta.openInSettings = inSettings
	st.pickerOpen = false
	st.connMeta.pickerTargetBlockID = ""
	st.connMeta.embeddedRPBlockID = embeddedRPBlockID
	st.connMeta.embeddedSurfaceID = embeddedSurfID
	st.residency = rdResidencyState{}
	st.hostID = rec.HostID
	if st.hostID == "" {
		st.hostID = rec.ID
	}
	st.recordID = rec.ID
	if st.recordID == "" {
		st.recordID = st.hostID
	}
	st.label = remoteDesktopRecordDisplayLabel(rec)
	st.endpoints = append([]string(nil), rec.Endpoints...)
	st.phase = remoteDesktopConnecting
	st.quality = rdQualityHigh
	st.decoder.targetFPS = remoteDesktopEffectiveMaxFPS(r.host.MaxFPS())
	st.avDisplay.audioEnabled = true
	st.softKB.modifiers = map[string]bool{}
	st.softKB.modLocked = map[string]bool{}
	st.softKB.modLastTap = map[string]time.Time{}
	st.softKB.modHoldStart = map[string]time.Time{}
	st.softKB.modHolding = map[string]bool{}
	st.cursorClip.trackpadMode = runtime.GOOS == "ios" || !r.host.IsDesktopPlatform()
	st.cursorClip.cursorNX, st.cursorClip.cursorNY = 0.5, 0.5
	st.zoom, st.softKB.panX, st.softKB.panY = 1, 0, 0
	st.viewportHUD.scaleActual = false
	st.viewportHUD.hudMode = ""
	st.viewportHUD.resetTelemetry()
	st.appLib.miniMonitor = rdMiniMonitorState{}
	st.cursorClip.touch.reset()
	if openWindow {
		// On desktop, open a dedicated native resizable & full-screenable OS window
		// just like Apple Screen Sharing / Parsec / Jump Desktop.
		_ = r.host.OpenDedicatedWindow(r.WindowTitle())
	}
	pref := kongproto.NormalizeRemoteDesktopMode(rec.RemoteDesktopMode)
	if pref == kongproto.RemoteDesktopModeAppleShare && !remoteDesktopHostRecordSupportsAppleShare(rec) {
		pref = kongproto.RemoteDesktopModeKong
	}
	as := st.ensureApple()
	as.preferredMode = pref
	r.bindRemoteDesktopLifecycle()
	switch pref {
	case kongproto.RemoteDesktopModeAppleShare:
		as.mode = kongproto.RemoteDesktopModeAppleShare
		r.startAppleShareConnect(st, true)
		return
	case kongproto.RemoteDesktopModeAuto:
		r.startRemoteDesktopAutoConnect(st, rec)
		return
	}
	as.mode = kongproto.RemoteDesktopModeKong
	r.host.InvalidateAllWindows()
	go r.remoteDesktopConnectAsync(gen, "", rec, r.host.StateDir(), r.host.ClientLabelLookup())
}

func (r *Controller) handleRemoteDesktopWindowBlur() {
	cur := r.remoteDesktopState()
	// Release any held sticky modifiers when switching away so no key sticks.
	if cur.leaseID != "" && len(cur.softKB.modifiers) > 0 {
		releaseRemoteKeys(cur.client, cur.sessionID, cur.leaseID, cur.softKB.modifiers, cur.target.DisplayID)
	}
	cur.cursorClip.pointerLock.release()
	cur.viewportHUD.pointerLocked = false
	cur.viewportHUD.pointerLockHintUntil = time.Time{}
	// Keep mobile/desktop streams resident across focus shifts; when mobile
	// goes to background, downgrade tier (or keep PiP tier if armed/active)
	// instead of tearing down capture.
	if !r.host.IsDesktopPlatform() {
		if !cur.residency.parkedInBackground && !cur.appShot.pipActive && !cur.avDisplay.pipArmed && !cur.appLib.miniMonitor.active {
			cur.setParked(rdParkOSBackground)
		}
		r.applySessionResidencyTier(cur)
	}
}

func (r *Controller) handleRemoteDesktopWindowHide() {
	cur := r.remoteDesktopState()
	r.releaseRemoteDesktopPointerLock()
	if !cur.residency.parkedInBackground && !cur.appShot.pipActive && !cur.appLib.miniMonitor.active {
		cur.setParked(rdParkOSBackground)
	}
	r.applySessionResidencyTier(cur)
}

func (r *Controller) handleRemoteDesktopWindowFocus() {
	cur := r.remoteDesktopState()
	cur.avDisplay.pipArmed = false
	if cur.connMeta.embeddedRPBlockID != "" && !r.isEmbeddedRemoteDesktopVisible() {
		return
	}
	wasOccluded := cur.residency.occluded || cur.appShot.occluded
	cur.clearOcclusion()
	if wasOccluded {
		r.recordRDOcclusionChanged(false, "window_focus", r.desiredSessionResidencyTier(cur).String())
	}
	if cur.residency.parkMode == rdParkOSBackground {
		cur.setParked(rdParkNone)
		r.resumeRemoteDesktopSession(cur)
	} else if !cur.residency.parkedInBackground {
		r.resumeRemoteDesktopSession(cur)
	}
	r.applySessionResidencyTier(cur)
	if !cur.residency.parkedInBackground && cur.leaseID == "" && r.remoteDesktopCanAutoAcquire(cur) && !cur.leaseInput.acquiringLease && !cur.busy {
		r.remoteDesktopAcquireControl()
	}
	r.NotifyNetworkOrHostReady(cur.hostID)
}

func (r *Controller) bindRemoteDesktopLifecycle() {
	st := r.remoteDesktopState()
	r.unbindSessionLifecycle(st)
	w := r.remoteDesktopWindow()
	if w == nil {
		return
	}
	st.softKB.windowOff = append(st.softKB.windowOff,
		w.OnBlur(r.handleRemoteDesktopWindowBlur),
		w.OnHide(r.handleRemoteDesktopWindowHide),
		w.OnFocus(r.handleRemoteDesktopWindowFocus),
		w.OnShow(r.handleRemoteDesktopWindowFocus),
	)
}

func (r *Controller) unbindRemoteDesktopLifecycle() {
	r.unbindSessionLifecycle(r.remoteDesktopState())
}

func (r *Controller) unbindSessionLifecycle(st *remoteDesktopState) {
	if st == nil {
		return
	}
	for _, off := range st.softKB.windowOff {
		if off != nil {
			off()
		}
	}
	st.softKB.windowOff = nil
}

// resumeRemoteDesktop restores the session from background residency to full active tier.
func (r *Controller) resumeRemoteDesktop() {
	r.resumeRemoteDesktopSession(r.remoteDesktopState())
}

func (r *Controller) resumeRemoteDesktopSession(st *remoteDesktopState) {
	if st == nil || !st.open {
		return
	}
	st.softKB.pausedAt = time.Time{}
	st.softKB.pausedForBackground = false
	st.setParked(rdParkNone)
	st.clearOcclusion()
	if st.residency.reconnecting {
		r.NotifyNetworkOrHostReady(st.hostID)
	}
	r.applySessionResidencyTier(st)
	if r.isActiveSession(st) {
		r.syncRemoteDesktopNativeInteraction()
		r.host.InvalidateAllWindows()
	}
}

func (st *remoteDesktopState) targetValid() bool {
	switch st.target.Kind {
	case "display":
		return st.target.DisplayID != 0
	case "window":
		return st.target.WindowID != 0
	}
	return false
}

func (r *Controller) closeRemoteDesktop(notifyHost bool) {
	st := r.remoteDesktopState()
	r.disconnectSessionWith(st, notifyHost, true)
	r.closeOwnWindow()
	r.host.MarkVisibleActiveSessionRead()
}

func (r *Controller) closeRemoteDesktopWith(notifyHost, invalidate bool) {
	r.disconnectSessionWith(r.remoteDesktopState(), notifyHost, invalidate)
}

func (r *Controller) remoteDesktopConnectAsync(gen uint64, primaryEndpoint string, rec kongproto.HostRecord, stateDir string, clientLabel func(context.Context) string) {
	rec = r.enrichRemoteDesktopHostRecord(rec)
	if primaryEndpoint == "" {
		primaryEndpoint = r.desktopEndpointFor(rec)
	}
	if strings.TrimSpace(rec.Token) == "" && !r.host.IsDesktopPlatform() {
		// Peer hosts from hosts.list arrive without tokens on mobile; refresh
		// same-account iCloud Mesh NodeCards once before prompting for a PIN.
		syncCtx, syncCancel := context.WithTimeout(context.Background(), 6*time.Second)
		r.host.FetchICloudPeerHosts(syncCtx)
		syncCancel()
		rec = r.enrichRemoteDesktopHostRecord(rec)
	}
	hadToken := strings.TrimSpace(rec.Token) != ""
	if strings.TrimSpace(rec.Token) == "" {
		// A host pairs this device over its device link only when the device
		// already holds a credential there, or reaches it through the owner's
		// iCloud account. A computer that holds nothing there, a Windows
		// machine without that account included, pairs once by code or PIN.
		if autoRec, ok := r.remoteDesktopAutoPair(rec); ok {
			rec = autoRec
		}
	}
	ctx := context.Background()
	dial := func() (*kongrpc.Client, error) {
		device, _ := gateway.PairingDeviceProof(kongproto.PairingProofConnection, rec.Token)
		return dialRemoteDesktopControl(ctx, remoteDesktopDialOptions{
			Record:          rec,
			PrimaryEndpoint: primaryEndpoint,
			StateDir:        stateDir,
			ViaServer:       r.host.IsDesktopPlatform(),
			ClientLabel:     clientLabel(ctx),
			PairingDevice:   device,
		})
	}
	client, err := dial()
	handleDialFailure := func(dialErr error) bool {
		switch {
		case errors.Is(dialErr, errRemoteDesktopNoEncryptedRoute):
			r.remoteDesktopApply(gen, func(st *remoteDesktopState) {
				st.residency.reconnecting = false
				st.phase = remoteDesktopNeedsEncryption
			})
		case errors.Is(dialErr, errRemoteDesktopNeedsPairing):
			r.remoteDesktopApply(gen, func(st *remoteDesktopState) {
				st.residency.reconnecting = false
				st.phase = remoteDesktopNeedsPairing
			})
		case remoteDesktopCredentialRejected(dialErr):
			r.remoteDesktopApply(gen, func(st *remoteDesktopState) {
				st.residency.reconnecting = false
				st.phase = remoteDesktopNeedsPairing
			})
		case dialErr != nil:
			r.remoteDesktopApply(gen, func(st *remoteDesktopState) {
				r.scheduleSessionReconnect(st, dialErr)
			})
		default:
			return false
		}
		return true
	}
	triedAutoPair := false
	var (
		status     kongproto.RemoteHostStatus
		displays   []kongproto.RemoteHostDisplay
		failPhase  remoteDesktopPhase
		failDetail string
		ok         bool
	)
	for {
		if err != nil && !triedAutoPair {
			if autoRec, repaired := r.remoteDesktopRepairCredential(rec, hadToken, triedAutoPair, err); repaired {
				rec = autoRec
				hadToken = true
				triedAutoPair = true
				client, err = dial()
				continue
			}
		}
		if err != nil {
			handleDialFailure(err)
			return
		}
		if !client.SupportsFeature(kongproto.FeatureRemoteHostV1) {
			client.Close(context.Background())
			r.remoteDesktopApply(gen, func(st *remoteDesktopState) {
				st.residency.reconnecting = false
				st.phase = remoteDesktopUnsupported
			})
			return
		}
		probeCtx, probeCancel := context.WithTimeout(context.Background(), 12*time.Second)
		status, displays, failPhase, failDetail, ok = remoteDesktopProbeHostCapabilities(probeCtx, client)
		probeCancel()
		if !ok && failPhase == remoteDesktopNeedsPairing && !triedAutoPair {
			// The credential reached the host but could not prove this
			// physical device, which is how a shared iCloud credential and a
			// revoked device token behave. Replace it once over the link.
			client.Close(context.Background())
			if autoRec, repaired := r.remoteDesktopAutoPair(rec); repaired {
				rec = autoRec
				hadToken = true
				triedAutoPair = true
				client, err = dial()
				continue
			}
		}
		break
	}
	if !ok {
		client.Close(context.Background())
		r.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			if failPhase == remoteDesktopError {
				r.scheduleSessionReconnect(st, errors.New(failDetail))
				return
			}
			st.residency.reconnecting = false
			st.phase = failPhase
			if failDetail != "" {
				st.detail = failDetail
			}
		})
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	var windows struct {
		Windows []kongproto.RemoteHostWindow `json:"windows"`
	}
	var defaultTarget kongproto.RemoteHostTarget
	if len(displays) > 0 {
		if pref, ok := pickPreferredPhysicalDisplay(displays, 0); ok {
			defaultTarget = kongproto.RemoteHostTarget{Kind: "display", DisplayID: pref.ID}
		} else {
			defaultTarget = kongproto.RemoteHostTarget{Kind: "display", DisplayID: displays[0].ID}
		}
	} else {
		_ = client.Call(ctx, "remotehost.windows", map[string]any{"on_screen_only": false}, &windows)
		if len(windows.Windows) > 0 {
			win := windows.Windows[0]
			defaultTarget = kongproto.RemoteHostTarget{Kind: "window", WindowID: win.ID, PID: win.PID}
		}
	}
	r.remoteDesktopApplyConnectedHostState(gen, client, status, displays, windows.Windows, defaultTarget)
}

// remoteDesktopRepairCredential replaces a saved token the host refused. A
// desktop host has the same device-link membership as a phone, so the repair
// must not depend on which platform is viewing.
func (r *Controller) remoteDesktopRepairCredential(rec kongproto.HostRecord, hadToken, triedAuto bool, err error) (kongproto.HostRecord, bool) {
	if triedAuto || !hadToken || !remoteDesktopCredentialRejected(err) {
		return rec, false
	}
	return r.remoteDesktopAutoPair(rec)
}

// remoteDesktopAutoPair asks the host for a credential over the current Kong
// device link, presenting the credential this device already holds on the
// host when it has one. It is used both for a fresh record and for a saved
// token that the host no longer accepts.
func (r *Controller) remoteDesktopAutoPair(rec kongproto.HostRecord) (kongproto.HostRecord, bool) {
	autoCtx, autoCancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer autoCancel()
	autoRec, ok := r.host.EnsureRemoteDesktopAutoPair(autoCtx, rec)
	if !ok {
		return rec, false
	}
	r.persistRemoteDesktopPairedHost(autoRec)
	return autoRec, true
}

func remoteDesktopLooksUnauthorized(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "401") || strings.Contains(text, "403") ||
		strings.Contains(text, "pair this client") || strings.Contains(text, "unauthorized")
}

// remoteDesktopCredentialRejected reports a saved credential the host refused,
// rather than a reachable host with sharing turned off (403). Only the former
// is worth replacing by asking the host again.
func remoteDesktopCredentialRejected(err error) bool {
	if err == nil {
		return false
	}
	var apiErr *kongproto.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.Code {
		case kongproto.ErrCodeDesktopIdentityRequired, kongproto.ErrCodeInvalidTicket:
			return true
		case kongproto.ErrCodeRemoteDisabled, kongproto.ErrCodePermissionRequired,
			kongproto.ErrCodePermissionDenied, kongproto.ErrCodePermissionNeedsRestart,
			kongproto.ErrCodeRemoteHostUnsupported:
			return false
		}
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "401") || strings.Contains(text, "unauthorized") ||
		strings.Contains(text, "pair this client")
}

const (
	rdFPS60      = 60
	rdFPS120     = 120
	rdFPS144     = 144
	rdFPSDefault = rdFPS60
)

func remoteDesktopEffectiveMaxFPS(fps int) int {
	switch fps {
	case rdFPS60, rdFPS120, rdFPS144:
		return fps
	default:
		return rdFPSDefault
	}
}

func remoteDesktopCaptureOptionsForQuality(client *kongrpc.Client, target kongproto.RemoteHostTarget, quality string, maxFPS int, preferJPEG bool) kongproto.RemoteHostCaptureOptions {
	opts := kongproto.RemoteHostCaptureOptions{Target: target}
	if preferJPEG {
		opts.Mode = kongproto.RemoteHostCaptureSnapshot
		opts.Codec = kongproto.RemoteHostCodecJPEG
		opts.Preset = "snapshot"
		return opts
	}
	opts.Mode = kongproto.RemoteHostCaptureLive
	useHEVC := client != nil && client.SupportsFeature(kongproto.FeatureRemoteHostHEVCV1) && remoteview.SupportsHEVC()
	if useHEVC {
		opts.Codec = kongproto.RemoteHostCodecHEVC
	} else {
		opts.Codec = kongproto.RemoteHostCodecH264
	}
	effFPS := remoteDesktopEffectiveMaxFPS(maxFPS)
	relayTransport := client != nil && client.ResolvedTransport() == "relay"
	if relayTransport && effFPS > rdFPS60 {
		effFPS = rdFPS60
	}
	switch quality {
	case rdQualityLow:
		opts.Preset = "standard"
		opts.MaxWidth = 1280
		opts.MaxHeight = 720
		opts.FPS = 30
	case rdQualityBalanced:
		opts.Preset = "standard"
		opts.MaxWidth = 1920
		opts.MaxHeight = 1920
		opts.FPS = effFPS
	default:
		// MaxWidth/MaxHeight form a bounding box: the host keeps the display's
		// aspect ratio, so 1920 caps any orientation at roughly 1080p-class
		// output instead of requesting a 2560-class stream by default.
		opts.Preset = "high"
		opts.MaxWidth = 1920
		opts.MaxHeight = 1920
		opts.FPS = effFPS
	}
	return opts
}

// startRemoteDesktopTarget stops the previous capture before starting the new
// one, so switching displays or quality never leaves an orphan stream running.
func (r *Controller) startRemoteDesktopTarget(target kongproto.RemoteHostTarget, snapshot bool) {
	r.startRemoteDesktopTargetSession(r.remoteDesktopState(), target, snapshot)
}

func (r *Controller) startRemoteDesktopTargetSession(st *remoteDesktopState, target kongproto.RemoteHostTarget, snapshot bool) {
	if st == nil || !st.open || st.client == nil {
		return
	}
	gen := st.gen
	client := st.client
	oldSession := st.sessionID
	oldLease := st.leaseID
	hadFrame := (st.phase == remoteDesktopStreaming || st.residency.reconnecting) && (st.decoder.jpeg != nil || st.surface != nil || st.decoder.videoBitmap != nil)
	closeRemoteHostStreamAsync(st.stream)
	if !hadFrame {
		if st.svc != nil {
			_ = st.svc.SetVisible(false)
			_ = st.svc.Reset()
		}
		st.decoder.svcVisible = false
		st.decoder.decoderConfigured = false
		st.decoder.hasDecodedFrame = false
		st.surface = nil
		st.decoder.videoBitmap = nil
		st.decoder.jpeg = nil
		st.phase = remoteDesktopConnecting
		st.switching = false
	} else if !st.residency.reconnecting {
		// Keep the previous frame subtly dimmed underneath while switching
		// display or quality so there is never a jarring black flash.
		st.switching = true
	}
	st.stream = nil
	st.sessionID = ""
	st.streamGen++
	streamGen := st.streamGen
	st.leaseInput.lastSessionID = ""
	st.localLeaseClear()
	if target.Kind != "display" || target.DisplayID != st.displayModesID {
		st.displayModes = nil
		st.displayModesID = 0
	}
	st.target = target
	st.busy = true
	st.detail = ""
	st.decoder.measuredFPS = 0
	preferJPEG := st.decoder.preferJPEG || snapshot
	quality := st.quality
	if quality == "" {
		quality = rdQualityHigh
		st.quality = quality
	}
	effFPS := remoteDesktopEffectiveMaxFPS(st.decoder.targetFPS)
	st.decoder.targetFPS = effFPS
	if r.isActiveSession(st) {
		r.invalidateRemoteDesktopWindow()
	} else {
		r.host.InvalidateAllWindows()
	}

	opts := remoteDesktopCaptureOptionsForQuality(client, target, quality, effFPS, preferJPEG)
	if st.appLib.miniMonitor.active && opts.Mode == kongproto.RemoteHostCaptureLive {
		opts.FPS = rdMiniMonitorFPS
	}
	if opts.Mode == kongproto.RemoteHostCaptureLive && target.Kind == "display" {
		// Suppress baked-in cursor in live display video so macOS uses native
		// 120Hz NSCursor / CursorOverlayLayer and iOS uses CursorOverlayLayer +
		// PointerLoupeView with zero double-cursors.
		opts.ShowCursor = false
		opts.CaptureAudio = st.avDisplay.audioEnabled
		opts.HDR = st.avDisplay.hdrEnabled
		opts.Chroma444 = st.avDisplay.chroma444Enabled && !st.avDisplay.hdrEnabled
	} else {
		opts.ShowCursor = true
	}
	st.avDisplay.audioCaptured = opts.CaptureAudio
	if !st.avDisplay.virtualDisplayOn {
		st.appShot.aspectSized = false
	}
	if st.decoder.audioSvc == nil {
		st.decoder.audioSvc = &atomic.Pointer[remoteview.Service]{}
	}
	audioSvcPtr := st.decoder.audioSvc
	telemetryFlags := st.ensureTelemetryFlags()
	st.syncTelemetryFlags()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if oldSession != "" {
			if oldLease != "" {
				_ = client.Call(ctx, "remotehost.control.release", map[string]any{
					"session_id": oldSession, "lease_id": oldLease,
				}, nil)
			}
			_ = client.Call(ctx, "remotehost.capture.stop", map[string]any{"session_id": oldSession}, nil)
		}
		var res kongproto.RemoteHostStartResult
		if err := client.Call(ctx, "remotehost.capture.start", opts, &res); err != nil {
			r.handleRemoteDesktopStartFailure(gen, streamGen, client, snapshot, err)
			return
		}
		stream, err := client.DialHostStream(ctx, res.SessionID, res.Ticket)
		if err != nil {
			if res.SessionID != "" {
				go func(sid string) {
					_ = client.Call(context.Background(), "remotehost.capture.stop", map[string]any{"session_id": sid}, nil)
				}(res.SessionID)
			}
			r.handleRemoteDesktopStartFailure(gen, streamGen, client, snapshot, err)
			return
		}
		r.attachRemoteHostStream(remoteHostStreamAttachParams{
			gen:            gen,
			streamGen:      streamGen,
			client:         client,
			stream:         stream,
			sessionID:      res.SessionID,
			codec:          res.Codec,
			streamFPS:      res.FPS,
			snapshot:       snapshot,
			audioSvcPtr:    audioSvcPtr,
			telemetryFlags: telemetryFlags,
			target:         opts.Target,
		})
	}()
}

type remoteHostStreamAttachParams struct {
	gen            uint64
	streamGen      uint64
	client         *kongrpc.Client
	stream         *kongrpc.RemoteHostStream
	sessionID      string
	codec          kongproto.RemoteHostCodec
	streamFPS      int
	snapshot       bool
	audioSvcPtr    *atomic.Pointer[remoteview.Service]
	telemetryFlags *atomic.Uint32
	target         kongproto.RemoteHostTarget
}

func (r *Controller) handleRemoteDesktopStartFailure(gen, streamGen uint64, client *kongrpc.Client, snapshot bool, err error) {
	r.remoteDesktopApply(gen, func(st *remoteDesktopState) {
		if st.streamGen != streamGen || st.client != client {
			return
		}
		st.busy = false
		if !snapshot && st.targetValid() {
			r.scheduleSessionReconnect(st, err)
			return
		}
		phase, detail := remoteDesktopPhaseForError(err)
		st.switching = false
		st.phase = phase
		st.detail = detail
	})
}

func startRemoteDesktopAudioPump(stream *kongrpc.RemoteHostStream, audioSvcPtr *atomic.Pointer[remoteview.Service]) func() {
	type audioPkt struct {
		data      []byte
		ptsMicros int64
	}
	audioQ := make(chan audioPkt, 12)
	audioDone := make(chan struct{})
	var audioStopOnce sync.Once
	stopAudio := func() { audioStopOnce.Do(func() { close(audioDone) }) }
	go func() {
		for {
			select {
			case <-audioDone:
				return
			case pkt := <-audioQ:
				if ptr := audioSvcPtr.Load(); ptr != nil && *ptr != nil {
					_ = (*ptr).DecodeAudio(pkt.data, pkt.ptsMicros)
				}
			}
		}
	}()
	stream.OnAudio(func(data []byte, ptsMicros int64) {
		pkt := audioPkt{data: append([]byte(nil), data...), ptsMicros: ptsMicros}
		select {
		case audioQ <- pkt:
		default:
			select {
			case <-audioQ:
			default:
			}
			select {
			case audioQ <- pkt:
			default:
			}
		}
	})
	return stopAudio
}

func (r *Controller) bindRemoteDesktopStreamCallbacks(gen uint64, client *kongrpc.Client, stream *kongrpc.RemoteHostStream) {
	stream.OnCursorShape(func(shape string) {
		r.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			if st.stream == stream && st.cursorClip.cursorShape != shape {
				st.cursorClip.cursorShape = shape
			}
		})
	})
	stream.OnCursorState(func(cs kongproto.RemoteHostCursorState) {
		r.host.PostHubUIUpdate(func() {
			st := r.sessionByGen(gen)
			if st == nil || !st.open || st.gen != gen || st.stream != stream {
				return
			}
			shapeChanged := cs.Shape != "" && st.cursorClip.cursorShape != cs.Shape
			if shapeChanged {
				st.cursorClip.cursorShape = cs.Shape
			}
			if st.svc != nil {
				_ = st.svc.SetRemoteCursor(cs.X, cs.Y, cs.Shape, cs.Visible)
			}
			if shapeChanged && r.isActiveSession(st) {
				r.syncRemoteDesktopNativeInteraction()
				r.invalidateRemoteDesktopWindow()
			}
		})
	})
	stream.OnClipboard(func(text string) {
		r.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			if st.stream != stream || st.cursorClip.clipboardSyncDisabled || text == "" || text == st.cursorClip.lastClipboard {
				return
			}
			st.cursorClip.lastClipboard = text
			if st.cursorClip.writeClipboard != nil {
				st.cursorClip.writeClipboard(text)
			}
			r.remoteDesktopShowToastSession(st, r.host.Msg().RemoteDesktopToastClipboardPulled())
		})
	})
	stream.OnClipboardImage(func(png []byte) {
		r.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			if st.stream != stream || st.cursorClip.clipboardSyncDisabled || len(png) == 0 {
				return
			}
			wrote := false
			if st.svc != nil {
				if err := st.svc.WriteClipboardImage(png); err == nil {
					wrote = true
				}
			}
			if !wrote && st.cursorClip.writeClipboardImage != nil {
				st.cursorClip.writeClipboardImage(png)
				wrote = true
			}
			if wrote && st.appShot.appShotBmp == nil && !st.appShot.appShotCropping {
				r.remoteDesktopShowToastSession(st, r.host.Msg().RemoteDesktopToastClipboardImagePulled())
			}
		})
	})
	stream.OnPongMicros(func(rttUs int64) {
		r.host.PostHubUIUpdate(func() {
			st := r.sessionByGen(gen)
			if st == nil || !st.open || st.gen != gen || st.stream != stream || !st.unlockUI.showDebugHUD {
				return
			}
			rttMs := (rttUs + 500) / 1000
			if !st.viewportHUD.hasRTT || st.viewportHUD.rttUs != rttUs || st.viewportHUD.rttMs != rttMs {
				st.viewportHUD.hasRTT = true
				st.viewportHUD.rttUs = rttUs
				st.viewportHUD.rttMs = rttMs
				st.viewportHUD.recomputeFrameLatency()
				if r.isActiveSession(st) {
					r.invalidateRemoteDesktopWindow()
				}
			}
		})
	})
	stream.OnControlReleased(func(leaseID, reason string) {
		r.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			if st.stream != stream {
				return
			}
			if st.leaseID != "" && (leaseID == "" || st.leaseID == leaseID) {
				st.localLeaseClear()
				// If an older server released control due to idle timeout,
				// immediately re-acquire so control is never interrupted.
				if reason != "revoked" && r.isActiveSession(st) && r.remoteDesktopCanAutoAcquire(st) && !st.leaseInput.acquiringLease && !st.busy {
					r.remoteDesktopAcquireControl()
				}
			}
		})
	})
}

func (r *Controller) attachRemoteHostStream(p remoteHostStreamAttachParams) {
	gen, client, stream := p.gen, p.client, p.stream
	sessionID, codec, streamFPS, snapshot := p.sessionID, p.codec, p.streamFPS, p.snapshot
	audioSvcPtr, telemetryFlags, target := p.audioSvcPtr, p.telemetryFlags, p.target
	stopAudio := startRemoteDesktopAudioPump(stream, audioSvcPtr)
	r.bindRemoteDesktopStreamCallbacks(gen, client, stream)
	if target.Kind == "display" && target.DisplayID != 0 {
		go r.remoteDesktopFetchDisplayModes(gen, client, target.DisplayID)
	}
	initialTransport := stream.Transport()
	initialPathKind := ""
	if client != nil {
		if pi, ok := client.IrohPathInfo(); ok {
			initialPathKind = pi.PathKind
			if pi.RTTMs > 0 {
				stream.UpdateRTT(time.Duration(pi.RTTMs) * time.Millisecond)
			}
		}
	}
	attachedCh := make(chan bool, 1)
	r.host.PostHubUIUpdate(func() {
		st := r.sessionByGen(gen)
		if st == nil || !st.open || st.gen != gen || st.client != client || st.streamGen != p.streamGen {
			attachedCh <- false
			return
		}
		wasReconnecting := st.residency.reconnecting
		st.busy = false
		st.switching = false
		st.leaseInput.autoRecoverAttempts = 0
		st.residency.reconnecting = false
		st.residency.reconnectAttempt = 0
		st.residency.reconnectSeq++
		st.residency.reconnectNextAt = time.Time{}
		st.residency.lastDisconnectErr = ""
		st.residency.tierApplied = false
		st.leaseInput.lastSessionID = sessionID
		if st.svc != nil {
			_ = st.svc.Reset()
		}
		st.decoder.decoderConfigured = false
		st.decoder.hasDecodedFrame = false
		st.stream = stream
		st.sessionID = sessionID
		st.codec = codec
		st.decoder.streamFPS = streamFPS
		if !snapshot && codec.IsVideo() {
			// Mount the native video surface eagerly so AppKit/UIKit attaches
			// and lays out AVSampleBufferDisplayLayer before Frame 1 arrives.
			_ = r.ensureRemoteDesktopVideoService(st)
		}
		st.decoder.transportName = initialTransport
		st.decoder.irohPathKind = initialPathKind
		st.cursorClip.cursorShape = ""
		st.cursorClip.touch.reset()
		if !snapshot && st.viewportHUD.streamConnectedAt.IsZero() {
			st.viewportHUD.streamConnectedAt = time.Now()
		}
		if !wasReconnecting {
			st.zoom, st.softKB.panX, st.softKB.panY = 1, 0, 0
			st.viewportHUD.scaleActual = false
		}
		st.phase = remoteDesktopStreaming
		st.softKB.pausedAt = time.Time{}
		st.cursorClip.canvasPendingFocus = r.isActiveSession(st) && !st.residency.parkedInBackground
		r.applySessionResidencyTier(st)
		st.syncTelemetryFlags()
		// Auto-acquire control like Parsec / Apple Screen Sharing when active in foreground
		// and Accessibility is ready, unless View-Only is active.
		if !snapshot && r.isActiveSession(st) && !st.residency.parkedInBackground &&
			st.target.Kind == "display" && st.status.RemoteDesktopControl && st.status.AccessibilityReady && !st.decoder.userViewOnly &&
			st.leaseID == "" && !st.busy {
			r.remoteDesktopAcquireControl()
		}
		if !snapshot {
			r.recordRDStreamConnected(rdStreamConnectDiag{
				hostID:    st.hostID,
				sessionID: sessionID,
				transport: initialTransport,
				pathKind:  initialPathKind,
				codec:     string(codec),
				fps:       streamFPS,
				reconnect: wasReconnecting,
			})
		}
		if r.isActiveSession(st) {
			r.invalidateRemoteDesktopWindow()
		} else {
			r.host.InvalidateAllWindows()
		}
		attachedCh <- true
	})
	if !<-attachedCh {
		stopAudio()
		_ = stream.Close()
		if client != nil && sessionID != "" {
			go func() {
				sCtx := context.Background()
				_ = client.Call(sCtx, "remotehost.capture.stop", map[string]any{"session_id": sessionID}, nil)
			}()
		}
		return
	}
	go func() {
		defer stopAudio()
		r.remoteDesktopReadLoop(gen, client, stream, audioSvcPtr, telemetryFlags, snapshot)
	}()
}

func (st *remoteDesktopState) localLeaseClear() {
	st.leaseID = ""
	st.leaseInput.pressActive = false
	st.leaseInput.pressDragged = false
	st.leaseInput.trackpadDrag = false
	st.cursorClip.cursorShape = ""
}

func remoteDesktopErrorIsTerminal(err error) bool {
	var apiErr *kongproto.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.Code {
		case kongproto.ErrCodePermissionRequired, kongproto.ErrCodePermissionDenied,
			kongproto.ErrCodePermissionNeedsRestart, kongproto.ErrCodeRemoteDisabled,
			kongproto.ErrCodeDesktopIdentityRequired, kongproto.ErrCodeRemoteHostUnsupported:
			return true
		}
	}
	return false
}
