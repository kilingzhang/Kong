package main

import (
	"context"
	"errors"
	"kong/internal/kongd"
	"kong/internal/remoteview"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

func (a *app) startRemoteDesktopHostSession(rec kongd.HostRecord, inSettings bool, embeddedRPBlockID, embeddedSurfID string, openWindow bool) {
	rec = a.enrichRemoteDesktopHostRecord(rec)
	st := a.remoteDesktopState()
	if embeddedRPBlockID == "" && st.connMeta.embeddedRPBlockID != "" && st.connMeta.embeddedSurfaceID != "" {
		a.detachEmbeddedRemoteDesktopTab(st.connMeta.embeddedRPBlockID, st.connMeta.embeddedSurfaceID)
	}
	// Preserve the target embedded tab during reset so closeRemoteDesktopKeepWindow doesn't remove it.
	st.connMeta.embeddedRPBlockID = ""
	st.connMeta.embeddedSurfaceID = ""
	a.closeRemoteDesktopKeepWindow(false)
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
	st.label = displayHostLabel(rec.Label)
	st.endpoints = append([]string(nil), rec.Endpoints...)
	st.phase = remoteDesktopConnecting
	st.quality = rdQualityHigh
	st.decoder.targetFPS = remoteDesktopEffectiveMaxFPS(a.prefs.RemoteDesktop.MaxFPS)
	st.avDisplay.audioEnabled = true
	st.softKB.modifiers = map[string]bool{}
	st.softKB.modLocked = map[string]bool{}
	st.softKB.modLastTap = map[string]time.Time{}
	st.softKB.modHoldStart = map[string]time.Time{}
	st.softKB.modHolding = map[string]bool{}
	st.cursorClip.trackpadMode = runtime.GOOS == "ios" || !a.isDesktopPlatform()
	st.cursorClip.cursorNX, st.cursorClip.cursorNY = 0.5, 0.5
	st.zoom, st.softKB.panX, st.softKB.panY = 1, 0, 0
	st.viewportHUD.scaleActual = false
	gen := st.gen
	if openWindow {
		// On desktop, open a dedicated native resizable & full-screenable OS window
		// just like Apple Screen Sharing / Parsec / Jump Desktop.
		_ = a.openRemoteDesktopWindow()
	}
	a.bindRemoteDesktopLifecycle()
	a.invalidateAllWindows()
	go a.remoteDesktopConnectAsync(gen, "", rec, a.server.cfg.StateDir)
}

func (a *app) bindRemoteDesktopLifecycle() {
	st := a.remoteDesktopState()
	a.unbindRemoteDesktopLifecycle()
	w := a.remoteDesktopWindow()
	if w == nil {
		return
	}
	st.softKB.windowOff = append(st.softKB.windowOff,
		w.OnBlur(func() {
			cur := a.remoteDesktopState()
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
			if !a.isDesktopPlatform() {
				a.pauseRemoteDesktop(true)
			}
		}),
		w.OnHide(func() {
			a.releaseRemoteDesktopPointerLock()
			a.pauseRemoteDesktop(true)
		}),
		w.OnFocus(func() { a.resumeRemoteDesktop() }),
		w.OnShow(func() { a.resumeRemoteDesktop() }),
	)
}

func (a *app) unbindRemoteDesktopLifecycle() {
	st := a.remoteDesktopState()
	for _, off := range st.softKB.windowOff {
		if off != nil {
			off()
		}
	}
	st.softKB.windowOff = nil
}

// pauseRemoteDesktop stops pixels and input when Kong leaves the foreground or
// the desktop window is hidden, releasing control cleanly.
func (a *app) pauseRemoteDesktop(forBackground bool) {
	st := a.remoteDesktopState()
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
	a.invalidateAllWindows()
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
func (a *app) resumeRemoteDesktop() {
	st := a.remoteDesktopState()
	if !st.open || st.softKB.pausedAt.IsZero() || !st.softKB.pausedForBackground {
		return
	}
	st.softKB.pausedAt = time.Time{}
	st.softKB.pausedForBackground = false
	if !st.targetValid() || st.client == nil {
		a.invalidateAllWindows()
		return
	}
	a.startRemoteDesktopTarget(st.target, false)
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

func (a *app) closeRemoteDesktop(notifyHost bool) {
	a.closeRemoteDesktopWith(notifyHost, true)
	a.closeRemoteDesktopWindow()
}

func (a *app) closeRemoteDesktopKeepWindow(notifyHost bool) {
	a.closeRemoteDesktopWith(notifyHost, true)
}

func (a *app) closeRemoteDesktopWith(notifyHost, invalidate bool) {
	st := a.remoteDesktopState()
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
	a.unbindRemoteDesktopLifecycle()
	st.teardownLocalWith(!shouldNotify)
	st.reset()
	if prevRPID != "" && prevSurfID != "" {
		a.detachEmbeddedRemoteDesktopTab(prevRPID, prevSurfID)
	}
	if invalidate {
		a.invalidateAllWindows()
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

func (a *app) remoteDesktopConnectAsync(gen uint64, primaryEndpoint string, rec kongd.HostRecord, stateDir string) {
	rec = a.enrichRemoteDesktopHostRecord(rec)
	if primaryEndpoint == "" {
		primaryEndpoint = a.desktopEndpointFor(rec)
	}
	if strings.TrimSpace(rec.Token) == "" && !a.isDesktopPlatform() {
		// Peer hosts from hosts.list arrive without tokens on mobile; refresh
		// same-account iCloud Mesh NodeCards once before prompting for a PIN.
		syncCtx, syncCancel := context.WithTimeout(context.Background(), 6*time.Second)
		_ = a.fetchICloudPeerHosts(syncCtx)
		syncCancel()
		rec = a.enrichRemoteDesktopHostRecord(rec)
	}
	client, err := dialRemoteDesktopControl(context.Background(), remoteDesktopDialOptions{
		Record:          rec,
		PrimaryEndpoint: primaryEndpoint,
		StateDir:        stateDir,
		AllowSSH:        a.isDesktopPlatform(),
		LocalNet:        a.remoteDesktopLocalNetSnapshot(),
		ClientLabel:     a.remoteClientLabel(),
		AskpassHandler:  a.subsystems.sshPrompts.HandlerForHost(rec.ID, rec.Label),
		P2PDialFor:      a.hostTransportDialer,
	})
	if errors.Is(err, errRemoteDesktopNoEncryptedRoute) {
		a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.phase = remoteDesktopNeedsEncryption
		})
		return
	}
	if errors.Is(err, errRemoteDesktopNeedsPairing) {
		a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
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
		a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.phase = phase
			st.detail = detail
		})
		return
	}
	if !client.SupportsFeature(kongd.FeatureRemoteHostV1) {
		client.Close(context.Background())
		a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.phase = remoteDesktopUnsupported
		})
		return
	}
	// Fetch status and displays in parallel (1 RTT instead of 2), and defer
	// expensive SCShareableContent window enumeration to the background once
	// the primary display stream is already launching.
	var (
		status    kongd.RemoteHostStatus
		statusErr error
		displays  struct {
			Displays []kongd.RemoteHostDisplay `json:"displays"`
		}
		displaysErr error
		bootWG      sync.WaitGroup
	)
	bootWG.Add(2)
	go func() {
		defer bootWG.Done()
		_, statusErr = client.Call(ctx, "remotehost.status", map[string]any{}, &status)
	}()
	go func() {
		defer bootWG.Done()
		_, displaysErr = client.Call(ctx, "remotehost.displays", map[string]any{}, &displays)
	}()
	bootWG.Wait()
	if statusErr != nil {
		client.Close(context.Background())
		phase, detail := remoteDesktopPhaseForError(statusErr)
		a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.phase = phase
			st.detail = detail
		})
		return
	}
	if status.DesktopDeviceID == "" && !status.RemoteScreenView {
		if displaysErr != nil {
			client.Close(context.Background())
			phase, detail := remoteDesktopPhaseForError(displaysErr)
			a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
				st.phase = phase
				st.detail = detail
			})
			return
		}
	} else if !status.RemoteScreenView {
		client.Close(context.Background())
		a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.phase = remoteDesktopRemoteDisabled
		})
		return
	}
	if status.NeedsRestart {
		client.Close(context.Background())
		a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.phase = remoteDesktopNeedsRestart
		})
		return
	}
	if status.ScreenRecording != kongd.RemoteHostPermissionGranted {
		client.Close(context.Background())
		a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.phase = remoteDesktopPermissionNeeded
		})
		return
	}
	var windows struct {
		Windows []kongd.RemoteHostWindow `json:"windows"`
	}
	var defaultTarget kongd.RemoteHostTarget
	if len(displays.Displays) > 0 {
		defaultTarget = kongd.RemoteHostTarget{Kind: "display", DisplayID: displays.Displays[0].ID}
	} else {
		_, _ = client.Call(ctx, "remotehost.windows", map[string]any{"on_screen_only": false}, &windows)
		if len(windows.Windows) > 0 {
			win := windows.Windows[0]
			defaultTarget = kongd.RemoteHostTarget{Kind: "window", WindowID: win.ID, PID: win.PID}
		}
	}
	a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
		st.client = client
		st.status = status
		st.displays = displays.Displays
		st.windows = windows.Windows
		st.phase = remoteDesktopReady
		st.detail = ""
		if status.ScreenLocked && status.AutoUnlockEnabled && status.AutoUnlockPasswordSet && !st.unlockUI.autoUnlocking {
			st.unlockUI.autoUnlocking = true
			go a.remoteDesktopAutoUnlockAsync(gen, client)
		}
		wantAppMode := !a.isDesktopPlatform() && (st.appLib.viewMode == rdViewModeApp || (st.appLib.viewMode == "" && a.remoteDesktopDefaultViewMode(nil) == rdViewModeApp))
		if wantAppMode {
			if st.appLib.viewMode == "" {
				st.appLib.viewMode = rdViewModeApp
				st.cursorClip.trackpadMode = false
				if st.appLib.appTab == "" {
					st.appLib.appTab = "running"
				}
				st.appLib.appModeHome = true
			}
			// In mobile App Mode, immediately create and stream the mobile-proportioned
			// virtual display (Snug ScreenPlan) instead of starting on the Mac's 16:9 monitor.
			if status.RemoteDesktopControl && status.AccessibilityReady && !st.avDisplay.virtualDisplayOn && !st.appStage.appVirtualEnsuring {
				if !st.targetValid() && defaultTarget.Kind != "" {
					st.target = defaultTarget
				}
				a.remoteDesktopEnsureAppModeVirtualDisplayAsync(gen)
			} else {
				if !st.targetValid() && defaultTarget.Kind != "" {
					st.target = defaultTarget
				}
				if st.targetValid() && st.stream == nil && !st.busy {
					a.startRemoteDesktopTarget(st.target, false)
				}
			}
			a.remoteDesktopOpenAppLibrary(st)
			return
		}
		if !st.targetValid() && defaultTarget.Kind != "" {
			st.target = defaultTarget
		}
		if st.targetValid() && st.stream == nil && !st.busy {
			a.startRemoteDesktopTarget(st.target, false)
		}
		if !a.isDesktopPlatform() {
			a.remoteDesktopRefreshAppLibrary()
		}
	})
	if len(displays.Displays) > 0 {
		go func() {
			wCtx, wCancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer wCancel()
			var bgWins struct {
				Windows []kongd.RemoteHostWindow `json:"windows"`
			}
			if _, wErr := client.Call(wCtx, "remotehost.windows", map[string]any{"on_screen_only": false}, &bgWins); wErr == nil {
				a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
					if st.client == client && !a.remoteDesktopIsAppMode(st) {
						st.windows = bgWins.Windows
					}
				})
			}
		}()
	}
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

func remoteDesktopCaptureOptionsForQuality(client *kongd.Client, target kongd.RemoteHostTarget, quality string, maxFPS int, preferJPEG bool) kongd.RemoteHostCaptureOptions {
	opts := kongd.RemoteHostCaptureOptions{Target: target}
	if preferJPEG {
		opts.Mode = kongd.RemoteHostCaptureSnapshot
		opts.Codec = kongd.RemoteHostCodecJPEG
		opts.Preset = "snapshot"
		return opts
	}
	opts.Mode = kongd.RemoteHostCaptureLive
	useHEVC := client != nil && client.SupportsFeature(kongd.FeatureRemoteHostHEVCV1) && remoteview.SupportsHEVC()
	if useHEVC {
		opts.Codec = kongd.RemoteHostCodecHEVC
	} else {
		opts.Codec = kongd.RemoteHostCodecH264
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
func (a *app) startRemoteDesktopTarget(target kongd.RemoteHostTarget, snapshot bool) {
	st := a.remoteDesktopState()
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
	a.invalidateRemoteDesktopWindow()

	opts := remoteDesktopCaptureOptionsForQuality(client, target, quality, effFPS, preferJPEG)
	if opts.Mode == kongd.RemoteHostCaptureLive && target.Kind == "display" {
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
		var res kongd.RemoteHostStartResult
		if _, err := client.Call(ctx, "remotehost.capture.start", opts, &res); err != nil {
			a.handleRemoteDesktopStartFailure(gen, client, snapshot, err)
			return
		}
		stream, err := client.DialHostStream(ctx, res.SessionID, res.Ticket)
		if err != nil {
			a.handleRemoteDesktopStartFailure(gen, client, snapshot, err)
			return
		}
		a.attachRemoteHostStream(remoteHostStreamAttachParams{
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
	client         *kongd.Client
	stream         *kongd.RemoteHostStream
	sessionID      string
	codec          kongd.RemoteHostCodec
	streamFPS      int
	snapshot       bool
	audioSvcPtr    *atomic.Pointer[remoteview.Service]
	telemetryFlags *atomic.Uint32
	target         kongd.RemoteHostTarget
}

func (a *app) handleRemoteDesktopStartFailure(gen uint64, client *kongd.Client, snapshot bool, err error) {
	a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
		st.busy = false
		if !snapshot && !remoteDesktopErrorIsTerminal(err) && st.targetValid() {
			if delay, ok := st.nextAutoRecoverDelay(); ok {
				if st.surface != nil || st.decoder.videoBitmap != nil || st.decoder.jpeg != nil {
					st.switching = true
				} else {
					st.phase = remoteDesktopConnecting
				}
				st.detail = ""
				go a.remoteDesktopAutoRecoverAsync(gen, client, delay)
				return
			}
		}
		phase, detail := remoteDesktopPhaseForError(err)
		st.switching = false
		st.phase = phase
		st.detail = detail
	})
}

func (a *app) attachRemoteHostStream(p remoteHostStreamAttachParams) {
	gen, client, stream := p.gen, p.client, p.stream
	sessionID, codec, streamFPS, snapshot := p.sessionID, p.codec, p.streamFPS, p.snapshot
	audioSvcPtr, telemetryFlags, target := p.audioSvcPtr, p.telemetryFlags, p.target
	stream.OnAudio(func(data []byte, ptsMicros int64) {
		if p := audioSvcPtr.Load(); p != nil && *p != nil {
			_ = (*p).DecodeAudio(data, ptsMicros)
		}
	})
	stream.OnCursorShape(func(shape string) {
		a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			if st.stream == stream && st.cursorClip.cursorShape != shape {
				st.cursorClip.cursorShape = shape
			}
		})
	})
	stream.OnCursorState(func(cs kongd.RemoteHostCursorState) {
		a.postHubUIUpdate(func() {
			st := a.remoteDesktopState()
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
				a.syncRemoteDesktopNativeInteraction()
				a.invalidateRemoteDesktopWindow()
			}
		})
	})
	stream.OnClipboard(func(text string) {
		a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			if st.stream != stream || st.cursorClip.clipboardSyncDisabled || text == "" || text == st.cursorClip.lastClipboard {
				return
			}
			st.cursorClip.lastClipboard = text
			if st.cursorClip.writeClipboard != nil {
				st.cursorClip.writeClipboard(text)
			}
			a.remoteDesktopShowToast(a.msg().RemoteDesktopToastClipboardPulled())
		})
	})
	stream.OnClipboardImage(func(png []byte) {
		a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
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
				a.remoteDesktopShowToast(a.msg().RemoteDesktopToastClipboardImagePulled())
			}
		})
	})
	stream.OnPongMicros(func(rttUs int64) {
		a.postHubUIUpdate(func() {
			st := a.remoteDesktopState()
			if !st.open || st.gen != gen || st.stream != stream || !st.unlockUI.showDebugHUD {
				return
			}
			rttMs := (rttUs + 500) / 1000
			if !st.viewportHUD.hasRTT || st.viewportHUD.rttUs != rttUs || st.viewportHUD.rttMs != rttMs {
				st.viewportHUD.hasRTT = true
				st.viewportHUD.rttUs = rttUs
				st.viewportHUD.rttMs = rttMs
				a.invalidateRemoteDesktopWindow()
			}
		})
	})
	stream.OnControlReleased(func(leaseID, reason string) {
		a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			if st.stream != stream {
				return
			}
			if st.leaseID != "" && (leaseID == "" || st.leaseID == leaseID) {
				st.localLeaseClear()
				// If an older server released control due to idle timeout,
				// immediately re-acquire so control is never interrupted.
				if reason != "revoked" && a.remoteDesktopCanAutoAcquire(st) && !st.leaseInput.acquiringLease && !st.busy {
					a.remoteDesktopAcquireControl()
				}
			}
		})
	})
	if target.Kind == "display" && target.DisplayID != 0 {
		go a.remoteDesktopFetchDisplayModes(gen, client, target.DisplayID)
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
	a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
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
			_ = a.ensureRemoteDesktopVideoService(st)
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
			a.remoteDesktopAcquireControl()
		}
	})
	go a.remoteDesktopReadLoop(gen, client, stream, audioSvcPtr, telemetryFlags, snapshot)
}

func (st *remoteDesktopState) localLeaseClear() {
	st.leaseID = ""
	st.leaseInput.pressActive = false
	st.leaseInput.pressDragged = false
	st.leaseInput.trackpadDrag = false
	st.cursorClip.cursorShape = ""
}

func remoteDesktopErrorIsTerminal(err error) bool {
	var apiErr *kongd.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.Code {
		case kongd.ErrCodePermissionRequired, kongd.ErrCodePermissionDenied,
			kongd.ErrCodePermissionNeedsRestart, kongd.ErrCodeRemoteDisabled,
			kongd.ErrCodeDesktopIdentityRequired, kongd.ErrCodeRemoteHostUnsupported:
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

func (a *app) remoteDesktopAutoRecoverAsync(gen uint64, client *kongd.Client, delay time.Duration) {
	if delay <= 0 {
		delay = 350 * time.Millisecond
	}
	time.Sleep(delay)
	pCtx, pCancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	var probe kongd.RemoteHostStatus
	_, pErr := client.Call(pCtx, "remotehost.status", map[string]any{}, &probe)
	pCancel()

	var (
		prevSessionID  string
		prevCodec      kongd.RemoteHostCodec
		prevFPS        int
		target         kongd.RemoteHostTarget
		audioSvcPtr    *atomic.Pointer[remoteview.Service]
		telemetryFlags *atomic.Uint32
		canReattach    bool
	)
	doneCh := make(chan struct{})
	a.runHubUIUpdate(func() {
		defer close(doneCh)
		st := a.remoteDesktopState()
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
				a.attachRemoteHostStream(remoteHostStreamAttachParams{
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

	a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
		if st.stream != nil || st.busy {
			return
		}
		if canReattach {
			st.leaseInput.lastSessionID = ""
		}
		if pErr == nil && st.client == client && st.targetValid() {
			st.status = probe
			a.startRemoteDesktopTarget(st.target, false)
			return
		}
		a.remoteDesktopRetryConnect()
	})
}
