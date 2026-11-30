package remotedesktop

import (
	"context"
	"errors"
	"kong/internal/client/gateway"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/remoteview"
	"kong/internal/ui/kit"
	"runtime"
	"strings"
	"sync/atomic"
	"time"
)

func (r *Controller) startRemoteDesktopHostSession(rec kongproto.HostRecord, inSettings bool, embeddedRPBlockID, embeddedSurfID string, openWindow bool) {
	rec = r.enrichRemoteDesktopHostRecord(rec)
	st := r.remoteDesktopState()
	if embeddedRPBlockID == "" && st.connMeta.embeddedRPBlockID != "" && st.connMeta.embeddedSurfaceID != "" {
		r.host.DetachEmbeddedTab(st.connMeta.embeddedRPBlockID, st.connMeta.embeddedSurfaceID)
	}
	// Preserve the target embedded tab during reset so closeRemoteDesktopKeepWindow doesn't remove it.
	st.connMeta.embeddedRPBlockID = ""
	st.connMeta.embeddedSurfaceID = ""
	r.closeRemoteDesktopKeepWindow(false)
	st.open = true
	st.connMeta.openInSettings = inSettings
	st.pickerOpen = false
	st.connMeta.pickerTargetBlockID = ""
	st.connMeta.embeddedRPBlockID = embeddedRPBlockID
	st.connMeta.embeddedSurfaceID = embeddedSurfID
	st.gen++
	st.hostID = rec.HostID
	if st.hostID == "" {
		st.hostID = rec.ID
	}
	st.recordID = rec.ID
	if st.recordID == "" {
		st.recordID = st.hostID
	}
	st.connMeta.tlsFingerprint = rec.TLSFingerprint
	st.label = kit.DisplayHostLabel(rec.Label)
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
	gen := st.gen
	if openWindow {
		// On desktop, open a dedicated native resizable & full-screenable OS window
		// just like Apple Screen Sharing / Parsec / Jump Desktop.
		_ = r.host.OpenDedicatedWindow(r.WindowTitle())
	}
	r.bindRemoteDesktopLifecycle()
	r.host.InvalidateAllWindows()
	go r.remoteDesktopConnectAsync(gen, "", rec, r.host.StateDir(), r.host.ClientLabelLookup())
}

func (r *Controller) bindRemoteDesktopLifecycle() {
	st := r.remoteDesktopState()
	r.unbindRemoteDesktopLifecycle()
	w := r.remoteDesktopWindow()
	if w == nil {
		return
	}
	st.softKB.windowOff = append(st.softKB.windowOff,
		w.OnBlur(func() {
			cur := r.remoteDesktopState()
			// Release any held sticky modifiers when switching away so no key sticks.
			if cur.leaseID != "" && len(cur.softKB.modifiers) > 0 {
				releaseRemoteKeys(cur.client, cur.sessionID, cur.leaseID, cur.softKB.modifiers, cur.target.DisplayID)
			}
			cur.cursorClip.pointerLock.release()
			cur.viewportHUD.pointerLocked = false
			cur.viewportHUD.pointerLockHintUntil = time.Time{}
			// Keep desktop streams live across focus shifts (dedicated window,
			// embedded split pane, and settings dialog); only pause on hide or
			// mobile background so resizing/blurring never drops the stream.
			if !r.host.IsDesktopPlatform() {
				r.pauseRemoteDesktop(true)
			}
		}),
		w.OnHide(func() {
			r.releaseRemoteDesktopPointerLock()
			r.pauseRemoteDesktop(true)
		}),
		w.OnFocus(func() { r.resumeRemoteDesktop() }),
		w.OnShow(func() { r.resumeRemoteDesktop() }),
	)
}

func (r *Controller) unbindRemoteDesktopLifecycle() {
	st := r.remoteDesktopState()
	for _, off := range st.softKB.windowOff {
		if off != nil {
			off()
		}
	}
	st.softKB.windowOff = nil
}

// pauseRemoteDesktop stops pixels and input when Kong leaves the foreground or
// the desktop window is hidden, releasing control cleanly.
func (r *Controller) pauseRemoteDesktop(forBackground bool) {
	st := r.remoteDesktopState()
	if !st.open || st.phase != remoteDesktopStreaming {
		return
	}
	// Keep the live video stream running when iOS Picture-in-Picture is armed
	// or active so the floating PiP window stays live while switching apps.
	if forBackground && runtime.GOOS == "ios" && (st.appShot.pipActive || st.avDisplay.pipArmed) {
		return
	}
	if !st.softKB.pausedAt.IsZero() {
		return
	}
	st.softKB.pausedAt = time.Now()
	st.softKB.pausedForBackground = forBackground
	sessionID := st.sessionID
	leaseID := st.leaseID
	stream := st.stream
	svc := st.svc
	client := st.client
	st.stream = nil
	st.svc = nil
	st.surface = nil
	st.decoder.videoBitmap = nil
	st.decoder.jpeg = nil
	st.leaseID = ""
	st.sessionID = ""
	st.cursorClip.pointerLock.release()
	st.viewportHUD.pointerLocked = false
	st.viewportHUD.pointerLockHintUntil = time.Time{}
	st.phase = remoteDesktopReady
	closeRemoteHostStreamAsync(stream)
	if svc != nil {
		if st.decoder.audioSvc != nil {
			st.decoder.audioSvc.Store(nil)
		}
		_ = svc.SetAudioEnabled(false)
		_ = svc.SetVisible(false)
		_ = svc.Reset()
		_ = svc.Close()
	}
	st.decoder.svcVisible = false
	st.decoder.decoderConfigured = false
	st.decoder.hasDecodedFrame = false
	r.host.InvalidateAllWindows()
	if client == nil || sessionID == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if leaseID != "" {
			_, _ = client.Call(ctx, "remotehost.control.release", map[string]any{
				"session_id": sessionID,
				"lease_id":   leaseID,
			}, nil)
		}
		_, _ = client.Call(ctx, "remotehost.capture.stop", map[string]any{"session_id": sessionID}, nil)
	}()
}

// resumeRemoteDesktop reopens the live stream whenever the occluded or
// backgrounded remote desktop window returns to the foreground.
func (r *Controller) resumeRemoteDesktop() {
	st := r.remoteDesktopState()
	if !st.open || st.softKB.pausedAt.IsZero() || !st.softKB.pausedForBackground {
		return
	}
	st.softKB.pausedAt = time.Time{}
	st.softKB.pausedForBackground = false
	if !st.targetValid() || st.client == nil {
		r.host.InvalidateAllWindows()
		return
	}
	r.startRemoteDesktopTarget(st.target, false)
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
	r.closeRemoteDesktopWith(notifyHost, true)
	r.host.CloseDedicatedWindow()
	r.host.MarkVisibleActiveSessionRead()
}

func (r *Controller) closeRemoteDesktopKeepWindow(notifyHost bool) {
	r.closeRemoteDesktopWith(notifyHost, true)
}

func (r *Controller) closeRemoteDesktopWith(notifyHost, invalidate bool) {
	st := r.remoteDesktopState()
	if !st.needsCleanup() {
		return
	}
	sessionID := st.sessionID
	leaseID := st.leaseID
	virtualDispID := st.avDisplay.virtualDisplayID
	restoreWins := st.appLib.appModeUsed
	client := st.client
	prevRPID := st.connMeta.embeddedRPBlockID
	prevSurfID := st.connMeta.embeddedSurfaceID
	shouldNotify := notifyHost && client != nil && (sessionID != "" || virtualDispID != 0 || restoreWins)
	st.softKB.pausedAt = time.Time{}
	r.unbindRemoteDesktopLifecycle()
	st.teardownLocalWith(!shouldNotify)
	st.reset()
	if prevRPID != "" && prevSurfID != "" {
		r.host.DetachEmbeddedTab(prevRPID, prevSurfID)
	}
	if invalidate {
		r.host.InvalidateAllWindows()
	}
	if !shouldNotify {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		defer client.Close(ctx)
		if leaseID != "" && sessionID != "" {
			_, _ = client.Call(ctx, "remotehost.control.release", map[string]any{
				"session_id": sessionID,
				"lease_id":   leaseID,
			}, nil)
		}
		if sessionID != "" {
			_, _ = client.Call(ctx, "remotehost.capture.stop", map[string]any{"session_id": sessionID}, nil)
		}
		if restoreWins {
			_, _ = client.Call(ctx, "remotehost.window.restore", map[string]any{}, nil)
		}
		if virtualDispID != 0 {
			_, _ = client.Call(ctx, "remotehost.display.virtual.destroy", map[string]any{}, nil)
		}
	}()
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
	ctx := context.Background()
	device, _ := gateway.PairingDeviceProof(kongproto.PairingProofConnection, rec.Token)
	client, err := dialRemoteDesktopControl(ctx, remoteDesktopDialOptions{
		Record:          rec,
		PrimaryEndpoint: primaryEndpoint,
		StateDir:        stateDir,
		AllowSSH:        r.host.IsDesktopPlatform(),
		LocalNet:        r.host.LocalNetSnapshot(),
		ClientLabel:     clientLabel(ctx),
		PairingDevice:   device,
		AskpassHandler:  r.host.AskpassHandlerForHost(rec.ID, rec.Label),
		P2PDialFor:      r.host.P2PDialFor,
	})
	if errors.Is(err, errRemoteDesktopNoEncryptedRoute) {
		r.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.phase = remoteDesktopNeedsEncryption
		})
		return
	}
	if errors.Is(err, errRemoteDesktopNeedsPairing) {
		r.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.phase = remoteDesktopNeedsPairing
		})
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	if err != nil {
		phase, detail := remoteDesktopPhaseForError(err)
		if phase == remoteDesktopError && remoteDesktopLooksUnauthorized(err) {
			phase = remoteDesktopNeedsPairing
		}
		r.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.phase = phase
			st.detail = detail
		})
		return
	}
	if !client.SupportsFeature(kongproto.FeatureRemoteHostV1) {
		client.Close(context.Background())
		r.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.phase = remoteDesktopUnsupported
		})
		return
	}
	status, displays, failPhase, failDetail, ok := remoteDesktopProbeHostCapabilities(ctx, client)
	if !ok {
		client.Close(context.Background())
		r.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.phase = failPhase
			if failDetail != "" {
				st.detail = failDetail
			}
		})
		return
	}
	var windows struct {
		Windows []kongproto.RemoteHostWindow `json:"windows"`
	}
	var defaultTarget kongproto.RemoteHostTarget
	if len(displays) > 0 {
		defaultTarget = kongproto.RemoteHostTarget{Kind: "display", DisplayID: displays[0].ID}
	} else {
		_, _ = client.Call(ctx, "remotehost.windows", map[string]any{"on_screen_only": false}, &windows)
		if len(windows.Windows) > 0 {
			win := windows.Windows[0]
			defaultTarget = kongproto.RemoteHostTarget{Kind: "window", WindowID: win.ID, PID: win.PID}
		}
	}
	r.remoteDesktopApplyConnectedHostState(gen, client, status, displays, windows.Windows, defaultTarget)
}

func remoteDesktopLooksUnauthorized(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "401") || strings.Contains(text, "403") ||
		strings.Contains(text, "pair this client") || strings.Contains(text, "unauthorized")
}

const (
	rdFPS60      = 60
	rdFPS120     = 120
	rdFPS144     = 144
	rdFPSDefault = rdFPS120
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
		opts.Preset = "high"
		opts.MaxWidth = 2560
		opts.MaxHeight = 2560
		if relayTransport {
			opts.MaxWidth = 1920
			opts.MaxHeight = 1920
		}
		opts.FPS = effFPS
	}
	return opts
}

// startRemoteDesktopTarget stops the previous capture before starting the new
// one, so switching displays or quality never leaves an orphan stream running.
func (r *Controller) startRemoteDesktopTarget(target kongproto.RemoteHostTarget, snapshot bool) {
	st := r.remoteDesktopState()
	if !st.open || st.client == nil {
		return
	}
	gen := st.gen
	client := st.client
	oldSession := st.sessionID
	oldLease := st.leaseID
	hadFrame := st.phase == remoteDesktopStreaming && (st.decoder.jpeg != nil || st.surface != nil || st.decoder.videoBitmap != nil)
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
	} else {
		// Keep the previous frame subtly dimmed underneath while switching
		// display or quality so there is never a jarring black flash.
		st.switching = true
	}
	st.stream = nil
	st.sessionID = ""
	st.leaseInput.lastSessionID = ""
	st.localLeaseClear()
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
	r.invalidateRemoteDesktopWindow()

	opts := remoteDesktopCaptureOptionsForQuality(client, target, quality, effFPS, preferJPEG)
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
				_, _ = client.Call(ctx, "remotehost.control.release", map[string]any{
					"session_id": oldSession, "lease_id": oldLease,
				}, nil)
			}
			_, _ = client.Call(ctx, "remotehost.capture.stop", map[string]any{"session_id": oldSession}, nil)
		}
		var res kongproto.RemoteHostStartResult
		if _, err := client.Call(ctx, "remotehost.capture.start", opts, &res); err != nil {
			r.handleRemoteDesktopStartFailure(gen, client, snapshot, err)
			return
		}
		stream, err := client.DialHostStream(ctx, res.SessionID, res.Ticket)
		if err != nil {
			r.handleRemoteDesktopStartFailure(gen, client, snapshot, err)
			return
		}
		r.attachRemoteHostStream(remoteHostStreamAttachParams{
			gen:            gen,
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

func (r *Controller) handleRemoteDesktopStartFailure(gen uint64, client *kongrpc.Client, snapshot bool, err error) {
	r.remoteDesktopApply(gen, func(st *remoteDesktopState) {
		st.busy = false
		if !snapshot && !remoteDesktopErrorIsTerminal(err) && st.targetValid() {
			if delay, ok := st.nextAutoRecoverDelay(); ok {
				if st.surface != nil || st.decoder.videoBitmap != nil || st.decoder.jpeg != nil {
					st.switching = true
				} else {
					st.phase = remoteDesktopConnecting
				}
				st.detail = ""
				go r.remoteDesktopAutoRecoverAsync(gen, client, delay)
				return
			}
		}
		phase, detail := remoteDesktopPhaseForError(err)
		st.switching = false
		st.phase = phase
		st.detail = detail
	})
}

func (r *Controller) attachRemoteHostStream(p remoteHostStreamAttachParams) {
	gen, client, stream := p.gen, p.client, p.stream
	sessionID, codec, streamFPS, snapshot := p.sessionID, p.codec, p.streamFPS, p.snapshot
	audioSvcPtr, telemetryFlags, target := p.audioSvcPtr, p.telemetryFlags, p.target
	stream.OnAudio(func(data []byte, ptsMicros int64) {
		if p := audioSvcPtr.Load(); p != nil && *p != nil {
			_ = (*p).DecodeAudio(data, ptsMicros)
		}
	})
	stream.OnCursorShape(func(shape string) {
		r.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			if st.stream == stream && st.cursorClip.cursorShape != shape {
				st.cursorClip.cursorShape = shape
			}
		})
	})
	stream.OnCursorState(func(cs kongproto.RemoteHostCursorState) {
		r.host.PostHubUIUpdate(func() {
			st := r.remoteDesktopState()
			if !st.open || st.gen != gen || st.stream != stream {
				return
			}
			shapeChanged := cs.Shape != "" && st.cursorClip.cursorShape != cs.Shape
			if shapeChanged {
				st.cursorClip.cursorShape = cs.Shape
			}
			if st.svc != nil {
				_ = st.svc.SetRemoteCursor(cs.X, cs.Y, cs.Shape, cs.Visible)
			}
			if shapeChanged {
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
			r.remoteDesktopShowToast(r.host.Msg().RemoteDesktopToastClipboardPulled())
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
			if wrote {
				r.remoteDesktopShowToast(r.host.Msg().RemoteDesktopToastClipboardImagePulled())
			}
		})
	})
	stream.OnPongMicros(func(rttUs int64) {
		r.host.PostHubUIUpdate(func() {
			st := r.remoteDesktopState()
			if !st.open || st.gen != gen || st.stream != stream || !st.unlockUI.showDebugHUD {
				return
			}
			rttMs := (rttUs + 500) / 1000
			if !st.viewportHUD.hasRTT || st.viewportHUD.rttUs != rttUs || st.viewportHUD.rttMs != rttMs {
				st.viewportHUD.hasRTT = true
				st.viewportHUD.rttUs = rttUs
				st.viewportHUD.rttMs = rttMs
				r.invalidateRemoteDesktopWindow()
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
				if reason != "revoked" && r.remoteDesktopCanAutoAcquire(st) && !st.leaseInput.acquiringLease && !st.busy {
					r.remoteDesktopAcquireControl()
				}
			}
		})
	})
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
	r.remoteDesktopApply(gen, func(st *remoteDesktopState) {
		st.busy = false
		st.switching = false
		st.leaseInput.autoRecoverAttempts = 0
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
		st.zoom, st.softKB.panX, st.softKB.panY = 1, 0, 0
		st.viewportHUD.scaleActual = false
		st.phase = remoteDesktopStreaming
		st.softKB.pausedAt = time.Time{}
		st.cursorClip.canvasPendingFocus = true
		// Auto-acquire control like Parsec / Apple Screen Sharing when the
		// host already granted control AND Accessibility is ready, and the
		// user hasn't explicitly opted into View-Only mode.
		if !snapshot && st.target.Kind == "display" && st.status.RemoteDesktopControl && st.status.AccessibilityReady && !st.decoder.userViewOnly &&
			st.leaseID == "" && !st.busy {
			r.remoteDesktopAcquireControl()
		}
	})
	go r.remoteDesktopReadLoop(gen, client, stream, audioSvcPtr, telemetryFlags, snapshot)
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

const rdMaxAutoRecoverAttempts = 6

func (st *remoteDesktopState) nextAutoRecoverDelay() (time.Duration, bool) {
	if st.leaseInput.autoRecoverAttempts >= rdMaxAutoRecoverAttempts {
		return 0, false
	}
	st.leaseInput.lastAutoRecoverAt = time.Now()
	st.leaseInput.autoRecoverAttempts++
	switch {
	case st.leaseInput.autoRecoverAttempts <= 1:
		return 350 * time.Millisecond, true
	case st.leaseInput.autoRecoverAttempts == 2:
		return 800 * time.Millisecond, true
	case st.leaseInput.autoRecoverAttempts == 3:
		return 1500 * time.Millisecond, true
	default:
		return 3 * time.Second, true
	}
}

func (r *Controller) remoteDesktopAutoRecoverAsync(gen uint64, client *kongrpc.Client, delay time.Duration) {
	if delay <= 0 {
		delay = 350 * time.Millisecond
	}
	time.Sleep(delay)
	pCtx, pCancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	var probe kongproto.RemoteHostStatus
	_, pErr := client.Call(pCtx, "remotehost.status", map[string]any{}, &probe)
	pCancel()

	var (
		prevSessionID  string
		prevCodec      kongproto.RemoteHostCodec
		prevFPS        int
		target         kongproto.RemoteHostTarget
		audioSvcPtr    *atomic.Pointer[remoteview.Service]
		telemetryFlags *atomic.Uint32
		canReattach    bool
	)
	doneCh := make(chan struct{})
	r.host.RunHubUIUpdate(func() {
		defer close(doneCh)
		st := r.remoteDesktopState()
		if !st.open || st.gen != gen || st.stream != nil || st.busy || pErr != nil || st.client != client || !st.targetValid() {
			return
		}
		if st.leaseInput.lastSessionID != "" && !st.decoder.preferJPEG {
			canReattach = true
			prevSessionID = st.leaseInput.lastSessionID
			prevCodec = st.codec
			prevFPS = st.decoder.streamFPS
			target = st.target
			if st.decoder.audioSvc == nil {
				st.decoder.audioSvc = &atomic.Pointer[remoteview.Service]{}
			}
			audioSvcPtr = st.decoder.audioSvc
			telemetryFlags = st.ensureTelemetryFlags()
		}
	})
	<-doneCh

	if canReattach {
		rCtx, rCancel := context.WithTimeout(context.Background(), 4*time.Second)
		var tRes struct {
			Ticket string `json:"ticket"`
		}
		_, tErr := client.Call(rCtx, "remotehost.ticket", map[string]any{"session_id": prevSessionID}, &tRes)
		if tErr == nil && tRes.Ticket != "" {
			if stream, dErr := client.DialHostStream(rCtx, prevSessionID, tRes.Ticket); dErr == nil {
				rCancel()
				r.attachRemoteHostStream(remoteHostStreamAttachParams{
					gen:            gen,
					client:         client,
					stream:         stream,
					sessionID:      prevSessionID,
					codec:          prevCodec,
					streamFPS:      prevFPS,
					audioSvcPtr:    audioSvcPtr,
					telemetryFlags: telemetryFlags,
					target:         target,
				})
				return
			}
		}
		rCancel()
	}

	r.remoteDesktopApply(gen, func(st *remoteDesktopState) {
		if st.stream != nil || st.busy {
			return
		}
		if canReattach {
			st.leaseInput.lastSessionID = ""
		}
		if pErr == nil && st.client == client && st.targetValid() {
			st.status = probe
			r.startRemoteDesktopTarget(st.target, false)
			return
		}
		r.remoteDesktopRetryConnect()
	})
}
