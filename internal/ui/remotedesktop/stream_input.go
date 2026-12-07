package remotedesktop

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"github.com/egoist/mygo/ui"
	"image"
	"image/jpeg"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/remoteview"
	"kong/internal/transport/remotertp"
	"kong/internal/ui/kit"
	"runtime"
	"sync/atomic"
	"time"
)

func (r *Controller) remoteDesktopReadLoop(gen uint64, client *kongrpc.Client, stream *kongrpc.RemoteHostStream, activeSvcPtr *atomic.Pointer[remoteview.Service], telemetryFlags *atomic.Uint32, snapshot bool) {
	loopDone := make(chan struct{})
	defer close(loopDone)
	var frameCounter atomic.Int64
	var stageTiming remoteview.StageTelemetryTracker
	var keyframeDiagUnixMs atomic.Int64
	h := rdReadLoopHandle{
		gen: gen, client: client, stream: stream,
		activeSvcPtr: activeSvcPtr, telemetryFlags: telemetryFlags, lastKFDiagMs: &keyframeDiagUnixMs, stageTiming: &stageTiming, snapshot: snapshot,
	}
	r.startRDTelemetryTicker(h, loopDone, &frameCounter)

	var keyframeMisses atomic.Int32
	decodeQ, decodeDone := startRDDecodeWorker(stream, &keyframeMisses)
	decodeQ <- rdDecodeJob{
		timing: &stageTiming,
		onKFReq: func(reason string, reliable bool) {
			r.recordRDKeyframeRequest(&keyframeDiagUnixMs, reason, reliable)
		},
	}
	defer func() {
		close(decodeQ)
		<-decodeDone
	}()
	flushDecodeQ := func() {
		ch := make(chan struct{})
		decodeQ <- rdDecodeJob{barrier: ch}
		<-ch
	}

	var lastCodec, lastAVCC string
	var lastW, lastH int
	var cfg remotertp.RemoteHostStreamConfigMessage
	var lastConfigGen uint64
	var svcConfigured, readerDropWaitIDR bool
	for {
		frame, err := stream.ReadFrame(context.Background())
		if err != nil {
			r.handleRDStreamReadError(h, err)
			return
		}
		frameCounter.Add(1)
		if curGen := stream.ConfigGen(); curGen != lastConfigGen || !svcConfigured {
			cfg = stream.Config()
			lastConfigGen = curGen
		}
		out := remoteDesktopFrame{
			codec: frame.Codec, data: frame.Data, keyframe: frame.Keyframe, pts: frame.PTSMicros,
		}
		if frame.Codec == kongproto.RemoteHostCodecJPEG {
			if img, derr := jpeg.Decode(bytes.NewReader(frame.Data)); derr == nil {
				out.bitmap = ui.NewBitmap(img)
				b := img.Bounds()
				out.bitmapW, out.bitmapH = b.Dx(), b.Dy()
			}
		} else if !svcConfigured || cfg.Codec != lastCodec || cfg.Width != lastW || cfg.Height != lastH || cfg.AVCC != lastAVCC {
			out.configure = true
			out.width, out.height, out.fps = cfg.Width, cfg.Height, cfg.FPS
			out.avcc, _ = base64.StdEncoding.DecodeString(cfg.AVCC)
			if len(out.avcc) > 0 {
				lastCodec, lastW, lastH, lastAVCC = cfg.Codec, cfg.Width, cfg.Height, cfg.AVCC
			}
		}
		if frame.Codec != kongproto.RemoteHostCodecJPEG && !out.configure && svcConfigured && activeSvcPtr != nil {
			if p := activeSvcPtr.Load(); p != nil && *p != nil {
				wasDrop := readerDropWaitIDR
				enqueueRDFastPathDecode(*p, decodeQ, stream, out, &readerDropWaitIDR)
				if !wasDrop && readerDropWaitIDR {
					r.recordRDKeyframeRequest(&keyframeDiagUnixMs, "decode_queue_drop", false)
				}
				continue
			}
		}
		flushDecodeQ()
		readerDropWaitIDR = false
		r.applyRDSlowPathFrame(h, out, frame.Codec, &keyframeMisses, &svcConfigured)
	}
}

func (r *Controller) ensureRemoteDesktopVideoService(st *remoteDesktopState) error {
	if st.svc == nil {
		var (
			svc remoteview.Service
			err error
		)
		if st.decoder.newSvc != nil {
			svc, err = st.decoder.newSvc()
		} else {
			svc, err = remoteview.New()
		}
		if err != nil {
			return err
		}
		st.svc = svc
		if st.decoder.audioSvc == nil {
			st.decoder.audioSvc = &atomic.Pointer[remoteview.Service]{}
		}
		svcCopy := svc
		st.decoder.audioSvc.Store(&svcCopy)
		_ = svc.SetAudioEnabled(st.avDisplay.audioEnabled && st.phase == remoteDesktopStreaming)
		st.softKB.hasLastInteraction = false
		r.bindRemoteDesktopNativeInput(st.gen, svc)
		if sink, ok := svc.(remoteview.FrameSink); ok {
			var pendingPresent atomic.Bool
			gen := st.gen
			sink.AttachFrameSink(func() {
				if !pendingPresent.CompareAndSwap(false, true) {
					return
				}
				r.host.PostHubUIUpdate(func() {
					pendingPresent.Store(false)
					cur := r.sessionByGen(gen)
					if cur == nil || !cur.open || cur.gen != gen || cur.svc != svc {
						return
					}
					if r.presentRemoteDesktopSinkFrame(cur, sink) && r.isActiveSession(cur) {
						r.invalidateRemoteDesktopWindow()
					}
				})
			})
		}
		if surface, err := svc.Surface(); err == nil {
			st.surface = surface
		}
		r.syncRemoteDesktopNativeInteraction()
	}
	if st.surface == nil {
		if surface, err := st.svc.Surface(); err == nil {
			st.surface = surface
		}
	}
	wantVisible := r.desiredSessionResidencyTier(st) == rdTierActive || st.appLib.miniMonitor.active || st.appShot.pipActive
	if wantVisible && !st.decoder.svcVisible {
		if err := st.svc.SetVisible(true); err != nil {
			st.detail = err.Error()
		} else {
			st.decoder.svcVisible = true
		}
	}
	return nil
}

func (r *Controller) applyRemoteDesktopFrame(st *remoteDesktopState, client *kongrpc.Client, stream *kongrpc.RemoteHostStream, frame remoteDesktopFrame) (configuredOK bool, decodedOK bool) {
	if frame.codec == kongproto.RemoteHostCodecJPEG {
		if frame.bitmap != nil {
			st.decoder.jpeg = frame.bitmap
			st.decoder.frameW, st.decoder.frameH = frame.bitmapW, frame.bitmapH
			st.decoder.hasDecodedFrame = true
			return false, true
		}
		return false, false
	}
	if err := r.ensureRemoteDesktopVideoService(st); err != nil {
		st.decoder.preferJPEG = true
		r.startRemoteDesktopTarget(st.target, false)
		return false, false
	}
	st.decoder.jpeg = nil
	allowKF := st.decoder.svcVisible || r.desiredSessionResidencyTier(st) != rdTierBackground
	if frame.configure {
		if len(frame.avcc) == 0 {
			st.decoder.decoderConfigured = false
			if stream != nil && allowKF {
				go func() {
					_ = stream.RequestKeyframe()
					_ = stream.RequestKeyframeReliable()
				}()
			}
			return false, false
		}
		if err := st.svc.ConfigureCodec(string(frame.codec), frame.width, frame.height, frame.avcc); err != nil {
			st.decoder.decoderConfigured = false
			st.detail = err.Error()
			return false, false
		}
		st.decoder.decoderConfigured = true
		st.decoder.frameW, st.decoder.frameH = frame.width, frame.height
	}
	if !st.decoder.decoderConfigured {
		if stream != nil && allowKF {
			go func() {
				_ = stream.RequestKeyframe()
				_ = stream.RequestKeyframeReliable()
			}()
		}
		return false, false
	}
	if err := st.svc.Decode(frame.data, frame.keyframe, frame.pts); err != nil {
		if errors.Is(err, remoteview.ErrKeyframeRequired) {
			if stream != nil && allowKF {
				go func() {
					_ = stream.RequestKeyframe()
					if frame.configure {
						_ = stream.RequestKeyframeReliable()
					}
				}()
			}
			return st.decoder.decoderConfigured && st.decoder.svcVisible, false
		}
		st.detail = err.Error()
		return st.decoder.decoderConfigured && st.decoder.svcVisible, false
	}
	if sink, ok := st.svc.(remoteview.FrameSink); ok {
		r.presentRemoteDesktopSinkFrame(st, sink)
	}
	st.decoder.hasDecodedFrame = true
	if !st.decoder.preferJPEG && st.stream != nil && st.viewportHUD.streamConnectedAt.IsZero() {
		st.viewportHUD.streamConnectedAt = time.Now()
	}
	if st.detail != "" && st.detail != "control_lease_conflict" && st.detail != "accessibility_required" && st.detail != "needs_restart" && st.detail != "window" {
		st.detail = ""
	}
	_ = client
	return st.decoder.decoderConfigured && st.decoder.svcVisible, true
}

func (r *Controller) presentRemoteDesktopSinkFrame(st *remoteDesktopState, sink remoteview.FrameSink) bool {
	if st == nil || sink == nil {
		return false
	}
	if st.decoder.videoBitmap == nil {
		st.decoder.videoBitmap = ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 1, 1)))
	}
	w, h, updated := sink.ApplyLatestFrame(st.decoder.videoBitmap)
	if !updated {
		return false
	}
	st.decoder.frameW, st.decoder.frameH = w, h
	st.decoder.hasDecodedFrame = true
	if !st.decoder.preferJPEG && st.stream != nil && st.viewportHUD.streamConnectedAt.IsZero() {
		st.viewportHUD.streamConnectedAt = time.Now()
	}
	if st.detail != "" && st.detail != "control_lease_conflict" && st.detail != "accessibility_required" && st.detail != "needs_restart" && st.detail != "window" {
		st.detail = ""
	}
	return true
}

func remoteDesktopMergeModifiers(st *remoteDesktopState, nativeMods []string) []string {
	if len(nativeMods) == 0 && len(st.softKB.modifiers) == 0 {
		return nil
	}
	out := make([]string, 0, len(nativeMods)+len(st.softKB.modifiers))
	seen := make(map[string]bool, len(nativeMods)+len(st.softKB.modifiers))
	for _, m := range nativeMods {
		if m != "" && !seen[m] {
			seen[m] = true
			out = append(out, m)
		}
	}
	for _, name := range []string{"cmd", "ctrl", "alt", "shift"} {
		if st.softKB.modifiers[name] && !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	return out
}

func (r *Controller) remoteDesktopCanAutoAcquire(st *remoteDesktopState) bool {
	return st != nil &&
		st.open &&
		st.phase == remoteDesktopStreaming &&
		!st.decoder.userViewOnly &&
		st.target.Kind == "display" &&
		st.status.RemoteDesktopControl &&
		st.status.AccessibilityReady &&
		st.sessionID != "" &&
		(st.client != nil || st.isAppleShare())
}

func (r *Controller) remoteDesktopQueuePendingInput(st *remoteDesktopState, events []kongproto.RemoteHostInputEvent) bool {
	if !r.remoteDesktopCanAutoAcquire(st) {
		return false
	}
	now := time.Now()
	if len(st.leaseInput.pendingInputs) > 0 && now.Sub(st.leaseInput.pendingInputAt) > 3*time.Second {
		st.leaseInput.pendingInputs = st.leaseInput.pendingInputs[:0]
	}
	if len(events) > 0 {
		cp := append([]kongproto.RemoteHostInputEvent(nil), events...)
		// Coalesce consecutive pure mouse_move updates while re-acquiring lease.
		if len(cp) == 1 && cp[0].Kind == "mouse_move" && len(st.leaseInput.pendingInputs) > 0 {
			last := st.leaseInput.pendingInputs[len(st.leaseInput.pendingInputs)-1]
			if len(last) == 1 && last[0].Kind == "mouse_move" {
				st.leaseInput.pendingInputs[len(st.leaseInput.pendingInputs)-1] = cp
				st.leaseInput.pendingInputAt = now
				goto trigger
			}
		}
		if len(st.leaseInput.pendingInputs) < 32 {
			st.leaseInput.pendingInputs = append(st.leaseInput.pendingInputs, cp)
			st.leaseInput.pendingInputAt = now
		}
	}
trigger:
	if !st.leaseInput.acquiringLease && !st.busy && now.Sub(st.leaseInput.lastAutoAcquireAt) >= 300*time.Millisecond {
		st.leaseInput.lastAutoAcquireAt = now
		r.remoteDesktopAcquireControl()
	}
	return true
}

func (r *Controller) syncRemoteDesktopNativeInteraction() {
	st := r.remoteDesktopState()
	st.syncTelemetryFlags()
	embeddedUnfocused := r.isEmbeddedRemoteDesktop() && !r.IsEmbeddedFocused()
	activelyControlling := st.phase == remoteDesktopStreaming && st.leaseID != "" && st.target.Kind == "display"
	if !activelyControlling && st.cursorClip.touch.phase != rdTouchPhaseIdle {
		st.cursorClip.touch.reset()
	}
	canAutoAcquire := r.remoteDesktopCanAutoAcquire(st) && !st.appLib.miniMonitor.active
	isAppMode := r.remoteDesktopIsAppMode(st)
	ps := r.privacyUIState()
	ps.mu.Lock()
	privOpen := ps.menuOpen
	ps.mu.Unlock()
	chromeBlocking := st.menusA.infoMenuOpen || st.menusA.targetMenuOpen || st.menusA.clipMenuOpen ||
		st.menusA.cmdMenuOpen || st.menusA.mobileSheetOpen || st.menusA.mobileToolbarExpanded ||
		st.unlockUI.unlockModalOpen || st.appShot.appShotCropping || st.pickerOpen ||
		privOpen || embeddedUnfocused || (isAppMode && st.appLib.appModeHome)
	pointerLockDesired := st.viewportHUD.pointerLockDesired && !embeddedUnfocused && !(isAppMode && st.appLib.appModeHome)
	r.syncRemoteDesktopWindowsPointerLock(st, activelyControlling, pointerLockDesired, chromeBlocking)
	if st.svc == nil {
		return
	}
	cursorScale := remoteDesktopEffectiveCursorScale(st.cursorClip.cursorScale)
	if st.appLib.miniMonitor.active {
		cursorScale = rdMiniCursorScale // a full size pointer dwarfs the small picture
	}
	next := remoteview.InteractionState{
		Controlling:       activelyControlling,
		ObserveOnly:       !activelyControlling && !canAutoAcquire,
		ZoomMode:          st.viewportHUD.zoomMode,
		PointerLock:       pointerLockDesired,
		TrackpadMode:      st.cursorClip.trackpadMode,
		AppMode:           isAppMode,
		CursorShape:       st.cursorClip.cursorShape,
		ChromeBlocking:    chromeBlocking,
		NaturalScrolling:  true,
		LocalIME:          st.cursorClip.localIME,
		ShowCursorOverlay: runtime.GOOS == "ios" || !r.host.IsDesktopPlatform() || st.leaseID == "",
		CursorScale:       cursorScale,
		MiniMonitor:       st.appLib.miniMonitor.active && r.host.IsDesktopPlatform() && !r.host.PhoneWorkspace(),
	}
	if st.softKB.hasLastInteraction && st.softKB.lastInteraction == next {
		return
	}
	st.softKB.lastInteraction = next
	st.softKB.hasLastInteraction = true
	_ = st.svc.SetInteraction(next)
}

func (r *Controller) handleRemoteDesktopViewportAction(st *remoteDesktopState, gen uint64, act remoteview.InputAction) {
	changed := false
	if act.Zoom >= 0.99 && kit.AbsF(float32(st.zoom-act.Zoom)) > 0.005 {
		wasZoomed := st.zoom > 1.01
		wasMax := st.zoom >= 3.99
		st.zoom = act.Zoom
		isZoomed := st.zoom > 1.01
		isMax := st.zoom >= 3.99
		if st.surface == nil || !st.usesNativeVideoSurface() ||
			wasZoomed != isZoomed || wasMax != isMax ||
			st.menusA.infoMenuOpen || st.unlockUI.showDebugHUD {
			changed = true
		}
	}
	if st.viewportHUD.scaleActual != act.ScaleActual {
		st.viewportHUD.scaleActual = act.ScaleActual
		changed = true
	}
	ll, lt := float32(act.LetterLeft), float32(act.LetterTop)
	if kit.AbsF(st.viewportHUD.nativeLetterLeft-ll) > 0.5 || kit.AbsF(st.viewportHUD.nativeLetterTop-lt) > 0.5 {
		st.viewportHUD.nativeLetterLeft, st.viewportHUD.nativeLetterTop = ll, lt
		changed = true
	}
	if act.ViewWidth > 0 && act.ViewHeight > 0 && !st.appLib.miniMonitor.active && !st.appShot.pipActive && !st.residency.parkedInBackground {
		st.viewportHUD.lastCanvasW, st.viewportHUD.lastCanvasH = float32(act.ViewWidth), float32(act.ViewHeight)
		if r.remoteDesktopIsAppMode(st) {
			st.appStage.appStageW, st.appStage.appStageH = float32(act.ViewWidth), float32(act.ViewHeight)
		}
		if st.isAppleShare() &&
			!st.appShot.appShotCropping && !st.menusA.mobileSheetOpen && !st.softKB.keyboardOpen && !st.unlockUI.unlockModalOpen {
			r.handleAppleShareViewportResize(st, gen, act.ViewWidth, act.ViewHeight)
		}
		if st.avDisplay.virtualDisplayOn && st.avDisplay.virtualDisplayID != 0 &&
			st.target.Kind == "display" && st.target.DisplayID == st.avDisplay.virtualDisplayID && st.client != nil &&
			!st.appShot.appShotCropping && !st.menusA.mobileSheetOpen && !st.softKB.keyboardOpen && !st.unlockUI.unlockModalOpen {
			var desiredW, desiredH int
			if r.remoteDesktopIsAppMode(st) {
				desiredW, desiredH = rdAppModeVirtualSize(act.ViewWidth, act.ViewHeight, r.host.PhoneWorkspace())
			} else {
				desiredW, desiredH = remoteDesktopVirtualDisplayLogicalSize(act.ViewWidth, act.ViewHeight)
			}
			orientChanged := (desiredW > desiredH) != (st.avDisplay.virtualBaseW > st.avDisplay.virtualBaseH)
			baseChanged := orientChanged || absInt(desiredW-st.avDisplay.virtualBaseW) >= 48 || absInt(desiredH-st.avDisplay.virtualBaseH) >= 48
			if baseChanged {
				st.avDisplay.virtualBaseW, st.avDisplay.virtualBaseH = desiredW, desiredH
			}
			// Keep stepped-up min-width sizes intact while viewing an active wide window
			// unless the client's base viewport itself changed significantly (e.g. phone rotation).
			if (baseChanged || st.appLib.appModeHome || st.appLib.activeAppWindow == nil) &&
				(orientChanged || absInt(desiredW-st.avDisplay.virtualDisplayW) >= 48 || absInt(desiredH-st.avDisplay.virtualDisplayH) >= 48) {
				st.avDisplay.virtualResizeGen++
				resizeGen := st.avDisplay.virtualResizeGen
				refitAfter := r.remoteDesktopIsAppMode(st) && baseChanged && !st.appLib.appModeHome && st.appLib.activeAppWindow != nil
				var refitWin kongproto.RemoteHostWindow
				if refitAfter {
					refitWin = *st.appLib.activeAppWindow
				}
				if st.avDisplay.virtualResizeTimer != nil {
					st.avDisplay.virtualResizeTimer.Stop()
				}
				targetW, targetH := desiredW, desiredH
				st.avDisplay.virtualResizeTimer = time.AfterFunc(450*time.Millisecond, func() {
					r.remoteDesktopResizeVirtualDisplay(gen, resizeGen, targetW, targetH)
					if refitAfter {
						time.Sleep(450 * time.Millisecond)
						r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
							if cur.avDisplay.virtualResizeGen == resizeGen && !cur.appLib.appModeHome && cur.appLib.activeAppWindow != nil && cur.appLib.activeAppWindow.ID == refitWin.ID {
								cur.appStage.activeAppWidth = 0
								r.remoteDesktopFocusAppWindow(refitWin)
							}
						})
					}
				})
			}
		}
	}
	if changed {
		r.invalidateRemoteDesktopWindow()
	}
}

func (r *Controller) handleRemoteDesktopStateAction(st *remoteDesktopState, gen uint64, act remoteview.InputAction) bool {
	switch act.Kind {
	case "pip":
		if !act.Active {
			st.avDisplay.pipArmed = false
		}
		if st.appShot.pipActive != act.Active {
			st.appShot.pipActive = act.Active
			r.applySessionResidencyTier(st)
			r.invalidateRemoteDesktopWindow()
		}
	case "pip_restore":
		r.FocusSession(st.connMeta.sessionKey)
	case "pointer_lock":
		if st.viewportHUD.pointerLocked != act.Active {
			st.viewportHUD.pointerLocked = act.Active
			if act.Active {
				until := time.Now().Add(3 * time.Second)
				st.viewportHUD.pointerLockHintUntil = until
				go func() {
					time.Sleep(3050 * time.Millisecond)
					r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
						if cur.viewportHUD.pointerLockHintUntil.Equal(until) {
							cur.viewportHUD.pointerLockHintUntil = time.Time{}
						}
					})
				}()
			} else {
				st.viewportHUD.pointerLockHintUntil = time.Time{}
			}
			r.invalidateRemoteDesktopWindow()
		}
	case "keyboard":
		if st.softKB.keyboardOpen != act.Active {
			st.softKB.keyboardOpen = act.Active
			r.invalidateRemoteDesktopWindow()
		}
	case "occlusion":
		st.appShot.occlusionGen++
		occGen := st.appShot.occlusionGen
		if act.Active {
			st.appShot.occluded = true
			go func() {
				time.Sleep(1500 * time.Millisecond)
				r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
					if cur.appShot.occluded && cur.appShot.occlusionGen == occGen && !cur.appShot.pipActive && !cur.appLib.miniMonitor.active {
						wasOccluded := cur.residency.occluded
						cur.residency.occluded = true
						r.applySessionResidencyTier(cur)
						if !wasOccluded {
							r.recordRDOcclusionChanged(true, "background_grace", cur.residency.tier.String())
						}
					}
				})
			}()
		} else {
			wasOccluded := st.residency.occluded
			st.appShot.occluded = false
			st.residency.occluded = false
			r.applySessionResidencyTier(st)
			if wasOccluded {
				r.recordRDOcclusionChanged(false, "window_notification", st.residency.tier.String())
			}
		}
	case "aspect_size":
		if r.isActiveSession(st) && !st.appShot.aspectSized && !st.appLib.miniMonitor.active && act.ViewWidth > 0 && act.ViewHeight > 0 {
			st.appShot.aspectSized = true
			r.host.ResizeDedicatedWindowToAspect(int(act.ViewWidth), int(act.ViewHeight))
		}
	case "hover":
		if st.appLib.miniMonitor.pointerInside != act.Active {
			st.appLib.miniMonitor.pointerInside = act.Active
			if st.appLib.miniMonitor.active {
				r.invalidateRemoteDesktopWindow()
			}
		}
	case "mini_restore":
		r.exitRDMiniMonitor(st)
	case "drop_hover":
		if st.cursorClip.dropHover != act.Active {
			st.cursorClip.dropHover = act.Active
			r.host.InvalidateAllWindows()
		}
	case "drop_files":
		st.cursorClip.dropHover = false
		r.host.InvalidateAllWindows()
		var paths []string
		if err := json.Unmarshal([]byte(act.Text), &paths); err == nil && len(paths) > 0 {
			r.remoteDesktopUploadDroppedFiles(paths)
		}
	case "dismiss_chrome":
		changed := false
		if st.menusA.infoMenuOpen || st.menusA.targetMenuOpen || st.menusA.clipMenuOpen || st.menusA.cmdMenuOpen || st.menusA.mobileSheetOpen {
			st.closeMenus()
			changed = true
		}
		ps := r.privacyUIState()
		ps.mu.Lock()
		if ps.menuOpen {
			ps.menuOpen = false
			changed = true
		}
		ps.mu.Unlock()
		if st.menusA.mobileToolbarExpanded {
			st.menusA.mobileToolbarExpanded = false
			changed = true
		}
		if r.isEmbeddedRemoteDesktop() {
			r.focusEmbeddedRemoteDesktop()
		}
		if changed {
			r.syncRemoteDesktopNativeInteraction()
			r.host.InvalidateAllWindows()
		}
	case "app_home":
		if r.remoteDesktopIsAppMode(st) && !st.appLib.appModeHome {
			r.remoteDesktopOpenAppLibrary(st)
			r.syncRemoteDesktopNativeInteraction()
			r.host.InvalidateAllWindows()
		}
	case "focus_request":
		if r.isEmbeddedRemoteDesktop() {
			r.focusEmbeddedRemoteDesktop()
		}
		if st.leaseID == "" {
			r.remoteDesktopQueuePendingInput(st, nil)
		}
	case "clipboard_paste":
		if !st.cursorClip.clipboardSyncDisabled {
			if st.leaseID == "" {
				if r.remoteDesktopQueuePendingInput(st, nil) {
					st.leaseInput.pendingClipboardSync = true
				}
			} else {
				r.remoteDesktopSyncClipboardToHost()
			}
		}
	case "clipboard_copy":
		if !st.cursorClip.clipboardSyncDisabled {
			go func() {
				time.Sleep(150 * time.Millisecond)
				r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
					r.remoteDesktopPullClipboardSession(cur)
				})
			}()
		}
	case "release_keys":
		if st.leaseID != "" && len(st.softKB.modifiers) > 0 {
			releaseRemoteKeys(st.client, st.sessionID, st.leaseID, st.softKB.modifiers, st.target.DisplayID)
		}
	case "request_keyframe":
		if st.stream != nil {
			s := st.stream
			go func() {
				_ = s.RequestKeyframe()
				_ = s.RequestKeyframeReliable()
			}()
		}
	default:
		return false
	}
	return true
}

func (r *Controller) handleRemoteDesktopPointerOrKeyAction(st *remoteDesktopState, act remoteview.InputAction) {
	switch act.Kind {
	case "mouse_move", "mouse_down", "mouse_up", "scroll":
		if st.target.Kind != "display" {
			return
		}
		st.cursorClip.cursorNX, st.cursorClip.cursorNY = act.X, act.Y
		if act.Kind == "mouse_down" {
			st.leaseInput.lastClickAt = time.Now()
		}
		ev := []kongproto.RemoteHostInputEvent{{
			Kind:        act.Kind,
			DisplayID:   st.target.DisplayID,
			X:           act.X,
			Y:           act.Y,
			Button:      act.Button,
			Clicks:      act.Clicks,
			DeltaX:      act.DeltaX,
			DeltaY:      act.DeltaY,
			Modifiers:   remoteDesktopMergeModifiers(st, act.Modifiers),
			Precise:     act.Precise,
			ScrollPhase: act.ScrollPhase,
		}}
		if st.leaseID == "" {
			r.remoteDesktopQueuePendingInput(st, ev)
			return
		}
		r.sendRemoteDesktopInput(ev)
		if act.Kind == "mouse_up" {
			r.remoteDesktopConsumeStickyModifiers()
		}
	case "key_down", "key_up":
		if st.target.Kind != "display" {
			return
		}
		ev := []kongproto.RemoteHostInputEvent{{
			Kind:       act.Kind,
			DisplayID:  st.target.DisplayID,
			Key:        act.Key,
			HasKeyCode: act.HasKeyCode,
			KeyCode:    act.KeyCode,
			Modifiers:  remoteDesktopMergeModifiers(st, act.Modifiers),
		}}
		if st.leaseID == "" {
			r.remoteDesktopQueuePendingInput(st, ev)
			return
		}
		r.sendRemoteDesktopInput(ev)
		if act.Kind == "key_up" {
			r.remoteDesktopConsumeStickyModifiers()
		}
	case "text":
		if st.target.Kind != "display" || act.Text == "" {
			return
		}
		if st.leaseID == "" {
			r.remoteDesktopQueuePendingInput(st, []kongproto.RemoteHostInputEvent{{
				Kind:      "text",
				DisplayID: st.target.DisplayID,
				Text:      act.Text,
			}})
			return
		}
		r.remoteDesktopDispatchVirtualText(act.Text)
	}
}

func (r *Controller) bindRemoteDesktopNativeInput(gen uint64, svc remoteview.Service) {
	_ = svc.OnInput(func(act remoteview.InputAction) {
		st := r.sessionByGen(gen)
		if st == nil || !st.open || st.gen != gen || st.svc != svc {
			return
		}
		if act.Kind == "viewport" {
			r.handleRemoteDesktopViewportAction(st, gen, act)
			return
		}
		if r.handleRemoteDesktopStateAction(st, gen, act) {
			return
		}
		r.handleRemoteDesktopPointerOrKeyAction(st, act)
	})
}

func (r *Controller) remoteDesktopAcquireControl() {
	st := r.remoteDesktopState()
	if !st.open || st.sessionID == "" || st.busy || st.leaseInput.acquiringLease {
		return
	}
	if st.target.Kind != "display" {
		st.detail = "window"
		r.host.InvalidateAllWindows()
		return
	}
	if st.isAppleShare() {
		st.decoder.userViewOnly = false
		st.leaseID = "appleshare"
		st.detail = ""
		st.cursorClip.canvasPendingFocus = true
		pending := st.leaseInput.pendingInputs
		st.leaseInput.pendingInputs = nil
		st.leaseInput.pendingInputAt = time.Time{}
		if st.leaseInput.pendingClipboardSync {
			st.leaseInput.pendingClipboardSync = false
			r.remoteDesktopSyncClipboardToHost()
		}
		for _, batch := range pending {
			if len(batch) > 0 {
				r.sendRemoteDesktopInput(batch)
			}
		}
		r.syncRemoteDesktopNativeInteraction()
		r.host.InvalidateAllWindows()
		return
	}
	if st.client == nil {
		return
	}
	st.decoder.userViewOnly = false
	gen := st.gen
	client := st.client
	sessionID := st.sessionID
	st.leaseInput.acquiringLease = true
	r.syncRemoteDesktopNativeInteraction()
	r.host.InvalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		var out struct {
			LeaseID string `json:"lease_id"`
		}
		_, err := client.Call(ctx, "remotehost.control.acquire", map[string]any{"session_id": sessionID}, &out)
		r.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.leaseInput.acquiringLease = false
			if err != nil {
				st.leaseInput.pendingInputs = nil
				st.leaseInput.pendingClipboardSync = false
				if st.stream != nil && st.client == client &&
					(errors.Is(err, context.DeadlineExceeded) || errors.Is(err, kongrpc.ErrControlClosed) || errors.Is(err, kongrpc.ErrNotConnected)) {
					st.stream.AbortStalled(err)
					return
				}
				if apiErr, ok := err.(*kongproto.APIError); ok {
					switch apiErr.Code {
					case kongproto.ErrCodeControlLeaseConflict:
						st.detail = "control_lease_conflict"
					case kongproto.ErrCodePermissionRequired, kongproto.ErrCodePermissionDenied:
						st.detail = "accessibility_required"
					case kongproto.ErrCodePermissionNeedsRestart:
						st.detail = "needs_restart"
					default:
						st.detail = apiErr.Message
					}
				} else {
					st.detail = err.Error()
				}
				return
			}
			st.leaseID = out.LeaseID
			st.detail = ""
			st.cursorClip.canvasPendingFocus = true
			if st.leaseInput.pendingClipboardSync {
				st.leaseInput.pendingClipboardSync = false
				if !st.cursorClip.clipboardSyncDisabled {
					r.remoteDesktopSyncClipboardToHost()
				}
			}
			if len(st.leaseInput.pendingInputs) > 0 {
				queued := st.leaseInput.pendingInputs
				queuedAt := st.leaseInput.pendingInputAt
				st.leaseInput.pendingInputs = nil
				if time.Since(queuedAt) <= 3*time.Second {
					for _, batch := range queued {
						r.sendRemoteDesktopInput(batch)
					}
				}
			}
		})
	}()
}

func (r *Controller) remoteDesktopReleaseControl() {
	st := r.remoteDesktopState()
	if !st.open || st.sessionID == "" || st.leaseID == "" {
		return
	}
	if st.isAppleShare() {
		if cancelled := st.cursorClip.touch.cancel(rdTouchPointArgs{
			nx: st.cursorClip.cursorNX, ny: st.cursorClip.cursorNY, displayID: st.target.DisplayID,
		}); len(cancelled) > 0 {
			r.sendRemoteDesktopInput(cancelled)
		}
		st.decoder.userViewOnly = true
		st.leaseID = ""
		st.leaseInput.pressActive = false
		st.leaseInput.pressDragged = false
		st.leaseInput.trackpadDrag = false
		st.appStage.pressAppScroll = false
		r.releaseAppleShareAllKeys(st)
		for name := range st.softKB.modifiers {
			delete(st.softKB.modifiers, name)
		}
		r.syncRemoteDesktopNativeInteraction()
		r.host.InvalidateAllWindows()
		return
	}
	if st.client == nil {
		return
	}
	if cancelled := st.cursorClip.touch.cancel(rdTouchPointArgs{
		nx: st.cursorClip.cursorNX, ny: st.cursorClip.cursorNY, displayID: st.target.DisplayID,
	}); len(cancelled) > 0 {
		r.sendRemoteDesktopInput(cancelled)
	}
	st.decoder.userViewOnly = true
	st.leaseInput.pendingInputs = nil
	st.leaseInput.pendingClipboardSync = false
	gen := st.gen
	client := st.client
	sessionID := st.sessionID
	leaseID := st.leaseID
	st.leaseID = ""
	r.closeMobileSoftKeyboard(nil, st)
	releaseRemoteKeys(client, sessionID, leaseID, st.softKB.modifiers, st.target.DisplayID)
	r.syncRemoteDesktopNativeInteraction()
	r.host.InvalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		_, _ = client.Call(ctx, "remotehost.control.release", map[string]any{
			"session_id": sessionID, "lease_id": leaseID,
		}, nil)
		r.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.detail = ""
		})
	}()
}

func (r *Controller) remoteDesktopToggleTouchDragMode() string {
	st := r.remoteDesktopState()
	if cancelled := st.cursorClip.touch.cancel(rdTouchPointArgs{
		nx: st.cursorClip.cursorNX, ny: st.cursorClip.cursorNY, displayID: st.target.DisplayID,
	}); len(cancelled) > 0 {
		r.sendRemoteDesktopInput(cancelled)
	}
	mode := st.cursorClip.touch.toggleMode()
	st.leaseInput.pressActive = false
	st.leaseInput.pressDragged = false
	st.appStage.pressAppScroll = false
	r.host.InvalidateAllWindows()
	return mode
}

func (r *Controller) remoteDesktopHandleTouchInput(ev ui.InputEvent, view ui.Rect) bool {
	if ev.Pointer != ui.PointerTouch {
		return false
	}
	st := r.remoteDesktopState()
	if st.phase != remoteDesktopStreaming || (st.stream == nil && !st.isAppleShare()) || st.target.Kind != "display" {
		return false
	}
	if st.cursorClip.trackpadMode || st.viewportHUD.zoomMode || st.leaseID == "" {
		return false
	}
	if ev.Kind != ui.InputPointerDown && ev.Kind != ui.InputPointerMove && ev.Kind != ui.InputPointerUp {
		return false
	}
	vp := rdViewportTransform{
		view: view, frameW: st.decoder.frameW, frameH: st.decoder.frameH,
		zoom: max(1.0, st.zoom), panX: st.softKB.panX, panY: st.softKB.panY,
	}
	mods := remoteDesktopEventModifiers(st, ev.Mods)
	switch ev.Kind {
	case ui.InputPointerDown:
		nx, ny, ok := remoteDesktopNormalizedPointWithViewport(ev.X, ev.Y, vp)
		if !ok {
			return false
		}
		st.cursorClip.cursorNX, st.cursorClip.cursorNY = nx, ny
		st.leaseInput.pressActive = true
		st.leaseInput.pressTouch = true
		st.leaseInput.pressX, st.leaseInput.pressY = ev.X, ev.Y
		st.leaseInput.lastDragX, st.leaseInput.lastDragY = ev.X, ev.Y
		st.leaseInput.pressNX, st.leaseInput.pressNY = nx, ny
		st.leaseInput.pressAt = ev.Time
		st.leaseInput.pressDragged = false
		st.cursorClip.touch.begin(rdTouchPointArgs{
			x: ev.X, y: ev.Y, nx: nx, ny: ny,
			displayID: st.target.DisplayID, clicks: max(1, ev.Clicks), mods: mods, now: ev.Time,
		})
		return true
	case ui.InputPointerMove:
		if st.cursorClip.touch.phase == rdTouchPhaseIdle {
			return false
		}
		nx, ny, ok := remoteDesktopNormalizedPointClamped(ev.X, ev.Y, vp)
		if !ok {
			return true
		}
		st.cursorClip.cursorNX, st.cursorClip.cursorNY = nx, ny
		st.leaseInput.lastDragX, st.leaseInput.lastDragY = ev.X, ev.Y
		events := st.cursorClip.touch.move(rdTouchPointArgs{
			x: ev.X, y: ev.Y, nx: nx, ny: ny,
			displayID: st.target.DisplayID, mods: mods, now: ev.Time,
		})
		if st.cursorClip.touch.phase != rdTouchPhasePending {
			st.leaseInput.pressDragged = true
			st.appStage.pressAppScroll = st.cursorClip.touch.phase == rdTouchPhaseScroll
		}
		if len(events) > 0 {
			r.sendRemoteDesktopInput(events)
		}
		return true
	case ui.InputPointerUp:
		if st.cursorClip.touch.phase == rdTouchPhaseIdle {
			return false
		}
		nx, ny, ok := remoteDesktopNormalizedPointClamped(ev.X, ev.Y, vp)
		if !ok {
			nx, ny = st.cursorClip.cursorNX, st.cursorClip.cursorNY
		}
		st.leaseInput.pressActive = false
		st.leaseInput.pressDragged = false
		st.appStage.pressAppScroll = false
		events := st.cursorClip.touch.end(rdTouchPointArgs{
			x: ev.X, y: ev.Y, nx: nx, ny: ny,
			displayID: st.target.DisplayID, mods: mods, now: ev.Time,
		})
		if len(events) > 0 {
			hasMouseUp := false
			for _, item := range events {
				if item.Kind == "mouse_up" {
					hasMouseUp = true
					st.leaseInput.lastClickAt = time.Now()
				}
			}
			r.sendRemoteDesktopInput(events)
			if hasMouseUp {
				r.remoteDesktopConsumeStickyModifiers()
			}
		}
		return true
	}
	return false
}
