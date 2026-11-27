package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"github.com/egoist/mygo/ui"
	"image"
	"image/jpeg"
	"kong/internal/kongd"
	"kong/internal/remoteview"
	"runtime"
	"sync/atomic"
	"time"
)

func (a *app) remoteDesktopReadLoop(gen uint64, client *kongd.Client, stream *kongd.RemoteHostStream, activeSvcPtr *atomic.Pointer[remoteview.Service], telemetryFlags *atomic.Uint32, snapshot bool) {
	loopDone := make(chan struct{})
	defer close(loopDone)
	var frameCounter atomic.Int64
	if !snapshot {
		// Periodic 1s telemetry/path refresh strictly bound to this active stream
		// so RTT ping, Iroh direct/relay upgrade, and FPS stay live even when the
		// remote screen is static (ScreenCaptureKit emits 0 frames while idle).
		// All FFI/network queries stay off the main thread, and main-thread updates
		// are posted only when a visible telemetry value actually changed.
		go func() {
			tick := time.NewTicker(time.Second)
			defer tick.Stop()
			lastReportedFPS := -1
			lastTransport := ""
			lastPathKind := ""
			lastShownFPSInt := -1
			var lastHUDStats remoteview.FrameStats
			hasLastHUDStats := false
			pingTicks := 0
			for {
				select {
				case <-loopDone:
					return
				case <-tick.C:
					pingTicks++
					fps := int(frameCounter.Swap(0))
					var flags uint32
					if telemetryFlags != nil {
						flags = telemetryFlags.Load()
					}
					hudOrInfoOpen := flags&rdTelemetryFlagHUDOrInfo != 0
					debugHUD := flags&rdTelemetryFlagDebugHUD != 0
					var stats remoteview.FrameStats
					hasStats := false
					if (hudOrInfoOpen || debugHUD) && activeSvcPtr != nil {
						if p := activeSvcPtr.Load(); p != nil && *p != nil {
							stats = (*p).Stats()
							hasStats = true
						}
					}
					transport := stream.Transport()
					pathKind := ""
					var reportedRTTMs int64
					if client != nil {
						if pi, ok := client.IrohPathInfo(); ok {
							pathKind = pi.PathKind
							reportedRTTMs = pi.RTTMs
							if pi.RTTMs > 0 {
								stream.UpdateRTT(time.Duration(pi.RTTMs) * time.Millisecond)
							}
						}
					}
					// Keep RTP reassembler RTT accurate even when Debug HUD is closed
					// (e.g. initial relay state or iOS/WS where Iroh RTTMs == 0).
					if debugHUD || (reportedRTTMs <= 0 && pingTicks%3 == 1) {
						go func() { _ = stream.Ping(time.Now().UnixMicro()) }()
					}

					changed := false
					if fps != lastReportedFPS {
						lastReportedFPS = fps
						changed = true
					}
					if transport != "" && transport != lastTransport {
						lastTransport = transport
						changed = true
					}
					if pathKind != "" && pathKind != lastPathKind {
						lastPathKind = pathKind
						changed = true
					}
					if hasStats {
						shownInt := int(stats.ShownFPS + 0.5)
						if shownInt != lastShownFPSInt {
							lastShownFPSInt = shownInt
							changed = true
						}
						if hudOrInfoOpen && (!hasLastHUDStats ||
							lastHUDStats.Decoded != stats.Decoded ||
							lastHUDStats.Dropped != stats.Dropped ||
							lastHUDStats.ShownFPS != stats.ShownFPS ||
							lastHUDStats.Stutters != stats.Stutters ||
							lastHUDStats.BitrateBps != stats.BitrateBps) {
							lastHUDStats = stats
							hasLastHUDStats = true
							changed = true
						}
					}
					if !changed && !debugHUD {
						continue
					}
					a.postHubUIUpdate(func() {
						st := a.remoteDesktopState()
						if !st.open || st.gen != gen || st.stream != stream {
							return
						}
						uiChanged := false
						if st.decoder.measuredFPS != fps {
							st.decoder.measuredFPS = fps
							uiChanged = true
						}
						if transport != "" && st.decoder.transportName != transport {
							st.decoder.transportName = transport
							uiChanged = true
						}
						if pathKind != "" && st.decoder.irohPathKind != pathKind {
							st.decoder.irohPathKind = pathKind
							uiChanged = true
						}
						if hasStats {
							if int(st.viewportHUD.shownFPS+0.5) != int(stats.ShownFPS+0.5) {
								uiChanged = true
							}
							if (st.unlockUI.showDebugHUD || st.menusA.infoMenuOpen) &&
								(st.viewportHUD.frameDecoded != stats.Decoded || st.viewportHUD.frameDrops != stats.Dropped ||
									st.viewportHUD.shownFPS != stats.ShownFPS || st.viewportHUD.stutters != stats.Stutters ||
									st.viewportHUD.bitrateBps != stats.BitrateBps) {
								uiChanged = true
							}
							st.viewportHUD.frameDecoded = stats.Decoded
							st.viewportHUD.frameDrops = stats.Dropped
							st.viewportHUD.shownFPS = stats.ShownFPS
							st.viewportHUD.decodeMs = stats.DecodeMs
							st.viewportHUD.bitrateBps = stats.BitrateBps
							st.viewportHUD.stutters = stats.Stutters
							st.viewportHUD.stutterTimeline = stats.Timeline
						}
						if uiChanged || st.unlockUI.showDebugHUD {
							a.invalidateRemoteDesktopWindow()
						}
					})
				}
			}
		}()
	}

	// Decouple network frame reads from hardware VideoToolbox decoding via a
	// dedicated decode worker goroutine so RTP/WS reads never stall during
	// decode and decode never stalls waiting for the next network packet.
	type decodeJob struct {
		svc      remoteview.Service
		data     []byte
		keyframe bool
		pts      int64
		barrier  chan struct{}
	}
	var keyframeMisses atomic.Int32
	decodeQ := make(chan decodeJob, 4)
	decodeDone := make(chan struct{})
	go func() {
		defer close(decodeDone)
		for job := range decodeQ {
			if job.barrier != nil {
				close(job.barrier)
				continue
			}
			if job.svc == nil {
				continue
			}
			if derr := job.svc.Decode(job.data, job.keyframe, job.pts); derr != nil {
				if errors.Is(derr, remoteview.ErrKeyframeRequired) {
					misses := keyframeMisses.Add(1)
					go func() {
						_ = stream.RequestKeyframe()
						if misses >= 2 {
							_ = stream.RequestKeyframeReliable()
						}
					}()
				}
			} else {
				keyframeMisses.Store(0)
			}
		}
	}()
	defer func() {
		close(decodeQ)
		<-decodeDone
	}()
	flushDecodeQ := func() {
		ch := make(chan struct{})
		decodeQ <- decodeJob{barrier: ch}
		<-ch
	}

	var lastCodec string
	var lastW, lastH int
	var lastAVCC string
	var cfg kongd.RemoteHostStreamConfigMessage
	var lastConfigGen uint64
	var svcConfigured bool
	var readerDropWaitIDR bool
	for {
		frame, err := stream.ReadFrame(context.Background())
		if err != nil {
			a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
				if st.stream != stream {
					return
				}
				st.stream = nil
				st.sessionID = ""
				st.decoder.measuredFPS = 0
				st.localLeaseClear()
				if snapshot && st.decoder.jpeg != nil {
					st.phase = remoteDesktopReady
					st.detail = ""
					return
				}
				if remoteDesktopErrorIsTerminal(err) {
					phase, detail := remoteDesktopPhaseForError(err)
					st.clearVideoSurface()
					st.decoder.jpeg = nil
					st.switching = false
					st.phase = phase
					st.detail = detail
					return
				}
				if !snapshot && st.targetValid() {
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
					phase, detail := remoteDesktopPhaseForError(err)
					st.switching = false
					st.phase = phase
					st.detail = detail
					return
				}
				st.phase = remoteDesktopReady
				st.switching = false
				st.clearVideoSurface()
				st.decoder.jpeg = nil
				if !errors.Is(err, kongd.ErrRemoteHostStreamEnded) {
					st.detail = err.Error()
				} else {
					st.detail = ""
				}
			})
			return
		}
		frameCounter.Add(1)
		if curGen := stream.ConfigGen(); curGen != lastConfigGen || !svcConfigured {
			cfg = stream.Config()
			lastConfigGen = curGen
		}
		out := remoteDesktopFrame{
			codec:    frame.Codec,
			data:     frame.Data,
			keyframe: frame.Keyframe,
			pts:      frame.PTSMicros,
		}
		if frame.Codec == kongd.RemoteHostCodecJPEG {
			if img, derr := jpeg.Decode(bytes.NewReader(frame.Data)); derr == nil {
				out.bitmap = ui.NewBitmap(img)
				b := img.Bounds()
				out.bitmapW, out.bitmapH = b.Dx(), b.Dy()
			}
		} else {
			if !svcConfigured || cfg.Codec != lastCodec || cfg.Width != lastW || cfg.Height != lastH || cfg.AVCC != lastAVCC {
				out.configure = true
				out.width, out.height, out.fps = cfg.Width, cfg.Height, cfg.FPS
				out.avcc, _ = base64.StdEncoding.DecodeString(cfg.AVCC)
				if len(out.avcc) > 0 {
					lastCodec, lastW, lastH, lastAVCC = cfg.Codec, cfg.Width, cfg.Height, cfg.AVCC
				}
			}
		}

		// Fast path (60fps steady-state video): hand off immediately to the
		// dedicated decode worker goroutine so network reads and VideoToolbox
		// hardware decoding run fully overlapped with ZERO main-thread hops.
		if frame.Codec != kongd.RemoteHostCodecJPEG && !out.configure && svcConfigured && activeSvcPtr != nil {
			if p := activeSvcPtr.Load(); p != nil && *p != nil {
				svc := *p
				if readerDropWaitIDR && !out.keyframe {
					continue
				}
				if out.keyframe && readerDropWaitIDR {
					readerDropWaitIDR = false
					// Drain stale pre-IDR backlog so the fresh keyframe plays immediately.
					for {
						select {
						case old := <-decodeQ:
							if old.barrier != nil {
								close(old.barrier)
							}
						default:
							goto sendJob
						}
					}
				}
			sendJob:
				job := decodeJob{svc: svc, data: out.data, keyframe: out.keyframe, pts: out.pts}
				select {
				case decodeQ <- job:
				default:
					if out.keyframe {
						for {
							select {
							case old := <-decodeQ:
								if old.barrier != nil {
									close(old.barrier)
								}
							default:
								goto sendKFJob
							}
						}
					sendKFJob:
						decodeQ <- job
					} else {
						readerDropWaitIDR = true
						go func() { _ = stream.RequestKeyframe() }()
					}
				}
				continue
			}
		}

		// Slow path: JPEG frame, initial decoder creation, or codec/resolution reconfiguration.
		// Drain any pending fast-path decode jobs first so configureCodec never races Decode.
		flushDecodeQ()
		readerDropWaitIDR = false
		type frameApplyResult struct {
			configured bool
			decoded    bool
		}
		done := make(chan frameApplyResult, 1)
		a.runHubUIUpdate(func() {
			var res frameApplyResult
			defer func() { done <- res }()
			st := a.remoteDesktopState()
			if !st.open || st.gen != gen || st.stream != stream {
				return
			}
			if tr := stream.Transport(); tr != "" {
				st.decoder.transportName = tr
			}
			res.configured, res.decoded = a.applyRemoteDesktopFrame(st, client, stream, out)
			a.invalidateRemoteDesktopWindow()
		})
		res := <-done
		if res.configured && res.decoded {
			svcConfigured = true
			keyframeMisses.Store(0)
		} else if !res.decoded && frame.Codec != kongd.RemoteHostCodecJPEG {
			if keyframeMisses.Add(1) >= 2 {
				go func() { _ = stream.RequestKeyframeReliable() }()
			}
		}
	}
}

func (a *app) ensureRemoteDesktopVideoService(st *remoteDesktopState) error {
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
		a.bindRemoteDesktopNativeInput(st.gen, svc)
		if sink, ok := svc.(remoteview.FrameSink); ok {
			var pendingPresent atomic.Bool
			gen := st.gen
			sink.AttachFrameSink(func() {
				if !pendingPresent.CompareAndSwap(false, true) {
					return
				}
				a.postHubUIUpdate(func() {
					pendingPresent.Store(false)
					cur := a.remoteDesktopState()
					if !cur.open || cur.gen != gen || cur.svc != svc {
						return
					}
					if a.presentRemoteDesktopSinkFrame(cur, sink) {
						a.invalidateRemoteDesktopWindow()
					}
				})
			})
		}
		if surface, err := svc.Surface(); err == nil {
			st.surface = surface
		}
		a.syncRemoteDesktopNativeInteraction()
	}
	if st.surface == nil {
		if surface, err := st.svc.Surface(); err == nil {
			st.surface = surface
		}
	}
	if !st.decoder.svcVisible {
		if err := st.svc.SetVisible(true); err != nil {
			st.detail = err.Error()
		} else {
			st.decoder.svcVisible = true
		}
	}
	return nil
}

func (a *app) applyRemoteDesktopFrame(st *remoteDesktopState, client *kongd.Client, stream *kongd.RemoteHostStream, frame remoteDesktopFrame) (configuredOK bool, decodedOK bool) {
	if frame.codec == kongd.RemoteHostCodecJPEG {
		if frame.bitmap != nil {
			st.decoder.jpeg = frame.bitmap
			st.decoder.frameW, st.decoder.frameH = frame.bitmapW, frame.bitmapH
			st.decoder.hasDecodedFrame = true
			return false, true
		}
		return false, false
	}
	if err := a.ensureRemoteDesktopVideoService(st); err != nil {
		st.decoder.preferJPEG = true
		a.startRemoteDesktopTarget(st.target, false)
		return false, false
	}
	st.decoder.jpeg = nil
	if frame.configure {
		if len(frame.avcc) == 0 {
			st.decoder.decoderConfigured = false
			if stream != nil {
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
		if stream != nil {
			go func() {
				_ = stream.RequestKeyframe()
				_ = stream.RequestKeyframeReliable()
			}()
		}
		return false, false
	}
	if err := st.svc.Decode(frame.data, frame.keyframe, frame.pts); err != nil {
		if errors.Is(err, remoteview.ErrKeyframeRequired) {
			if stream != nil {
				go func() { _ = stream.RequestKeyframe() }()
			}
			return st.decoder.decoderConfigured && st.decoder.svcVisible, false
		}
		st.detail = err.Error()
		return st.decoder.decoderConfigured && st.decoder.svcVisible, false
	}
	if sink, ok := st.svc.(remoteview.FrameSink); ok {
		a.presentRemoteDesktopSinkFrame(st, sink)
	}
	st.decoder.hasDecodedFrame = true
	if st.detail != "" && st.detail != "control_lease_conflict" && st.detail != "accessibility_required" && st.detail != "needs_restart" && st.detail != "window" {
		st.detail = ""
	}
	_ = client
	return st.decoder.decoderConfigured && st.decoder.svcVisible, true
}

func (a *app) presentRemoteDesktopSinkFrame(st *remoteDesktopState, sink remoteview.FrameSink) bool {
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

func (a *app) remoteDesktopCanAutoAcquire(st *remoteDesktopState) bool {
	return st != nil &&
		st.open &&
		st.phase == remoteDesktopStreaming &&
		!st.decoder.userViewOnly &&
		st.target.Kind == "display" &&
		st.status.RemoteDesktopControl &&
		st.status.AccessibilityReady &&
		st.sessionID != "" &&
		st.client != nil
}

func (a *app) remoteDesktopQueuePendingInput(st *remoteDesktopState, events []kongd.RemoteHostInputEvent) bool {
	if !a.remoteDesktopCanAutoAcquire(st) {
		return false
	}
	now := time.Now()
	if len(st.leaseInput.pendingInputs) > 0 && now.Sub(st.leaseInput.pendingInputAt) > 2*time.Second {
		st.leaseInput.pendingInputs = st.leaseInput.pendingInputs[:0]
	}
	if len(events) > 0 {
		cp := append([]kongd.RemoteHostInputEvent(nil), events...)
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
		a.remoteDesktopAcquireControl()
	}
	return true
}

func (a *app) syncRemoteDesktopNativeInteraction() {
	st := a.remoteDesktopState()
	st.syncTelemetryFlags()
	embeddedUnfocused := a.isEmbeddedRemoteDesktop() && !a.isEmbeddedRemoteDesktopFocused()
	activelyControlling := st.phase == remoteDesktopStreaming && st.leaseID != "" && st.target.Kind == "display"
	canAutoAcquire := a.remoteDesktopCanAutoAcquire(st)
	isAppMode := a.remoteDesktopIsAppMode(st)
	chromeBlocking := st.menusA.infoMenuOpen || st.menusA.targetMenuOpen || st.menusA.clipMenuOpen || st.menusA.cmdMenuOpen || st.menusA.mobileSheetOpen || st.unlockUI.unlockModalOpen || embeddedUnfocused || (isAppMode && st.appLib.appModeHome)
	pointerLockDesired := st.viewportHUD.pointerLockDesired && !embeddedUnfocused && !(isAppMode && st.appLib.appModeHome)
	a.syncRemoteDesktopWindowsPointerLock(st, activelyControlling, pointerLockDesired, chromeBlocking)
	if st.svc == nil {
		return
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
		ShowCursorOverlay: runtime.GOOS == "ios" || !a.isDesktopPlatform() || st.leaseID == "",
		CursorScale:       remoteDesktopEffectiveCursorScale(st.cursorClip.cursorScale),
	}
	if st.softKB.hasLastInteraction && st.softKB.lastInteraction == next {
		return
	}
	st.softKB.lastInteraction = next
	st.softKB.hasLastInteraction = true
	_ = st.svc.SetInteraction(next)
}

func (a *app) bindRemoteDesktopNativeInput(gen uint64, svc remoteview.Service) {
	_ = svc.OnInput(func(act remoteview.InputAction) {
		st := a.remoteDesktopState()
		if !st.open || st.gen != gen || st.svc != svc {
			return
		}
		switch act.Kind {
		case "viewport":
			changed := false
			if act.Zoom >= 0.99 && absF(float32(st.zoom-act.Zoom)) > 0.005 {
				st.zoom = act.Zoom
				changed = true
			}
			if st.viewportHUD.scaleActual != act.ScaleActual {
				st.viewportHUD.scaleActual = act.ScaleActual
				changed = true
			}
			ll, lt := float32(act.LetterLeft), float32(act.LetterTop)
			if absF(st.viewportHUD.nativeLetterLeft-ll) > 0.5 || absF(st.viewportHUD.nativeLetterTop-lt) > 0.5 {
				st.viewportHUD.nativeLetterLeft, st.viewportHUD.nativeLetterTop = ll, lt
				changed = true
			}
			if act.ViewWidth > 0 && act.ViewHeight > 0 {
				st.viewportHUD.lastCanvasW, st.viewportHUD.lastCanvasH = float32(act.ViewWidth), float32(act.ViewHeight)
				if a.remoteDesktopIsAppMode(st) {
					st.appStage.appStageW, st.appStage.appStageH = float32(act.ViewWidth), float32(act.ViewHeight)
				}
				if st.avDisplay.virtualDisplayOn && st.avDisplay.virtualDisplayID != 0 && st.client != nil {
					var desiredW, desiredH int
					if a.remoteDesktopIsAppMode(st) {
						desiredW, desiredH = rdAppModeVirtualSize(act.ViewWidth, act.ViewHeight, a.compactNavA.phoneWorkspace)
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
						refitAfter := a.remoteDesktopIsAppMode(st) && baseChanged && !st.appLib.appModeHome && st.appLib.activeAppWindow != nil
						var refitWin kongd.RemoteHostWindow
						if refitAfter {
							refitWin = *st.appLib.activeAppWindow
						}
						if st.avDisplay.virtualResizeTimer != nil {
							st.avDisplay.virtualResizeTimer.Stop()
						}
						targetW, targetH := desiredW, desiredH
						st.avDisplay.virtualResizeTimer = time.AfterFunc(450*time.Millisecond, func() {
							a.remoteDesktopResizeVirtualDisplay(gen, resizeGen, targetW, targetH)
							if refitAfter {
								time.Sleep(450 * time.Millisecond)
								a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
									if cur.avDisplay.virtualResizeGen == resizeGen && !cur.appLib.appModeHome && cur.appLib.activeAppWindow != nil && cur.appLib.activeAppWindow.ID == refitWin.ID {
										cur.appStage.activeAppWidth = 0
										a.remoteDesktopFocusAppWindow(refitWin)
									}
								})
							}
						})
					}
				}
			}
			if changed {
				a.invalidateRemoteDesktopWindow()
			}
		case "pip":
			if st.appShot.pipActive != act.Active {
				st.appShot.pipActive = act.Active
				a.invalidateRemoteDesktopWindow()
			}
		case "pointer_lock":
			if st.viewportHUD.pointerLocked != act.Active {
				st.viewportHUD.pointerLocked = act.Active
				if act.Active {
					until := time.Now().Add(3 * time.Second)
					st.viewportHUD.pointerLockHintUntil = until
					go func() {
						time.Sleep(3050 * time.Millisecond)
						a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
							if cur.viewportHUD.pointerLockHintUntil.Equal(until) {
								cur.viewportHUD.pointerLockHintUntil = time.Time{}
							}
						})
					}()
				} else {
					st.viewportHUD.pointerLockHintUntil = time.Time{}
				}
				a.invalidateRemoteDesktopWindow()
			}
		case "keyboard":
			if st.softKB.keyboardOpen != act.Active {
				st.softKB.keyboardOpen = act.Active
				a.invalidateRemoteDesktopWindow()
			}
		case "occlusion":
			st.appShot.occlusionGen++
			occGen := st.appShot.occlusionGen
			if act.Active {
				st.appShot.occluded = true
				go func() {
					time.Sleep(1500 * time.Millisecond)
					a.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
						if cur.appShot.occluded && cur.appShot.occlusionGen == occGen {
							a.pauseRemoteDesktop(true)
						}
					})
				}()
			} else {
				st.appShot.occluded = false
				a.resumeRemoteDesktop()
			}
		case "aspect_size":
			if !st.appShot.aspectSized && act.ViewWidth > 0 && act.ViewHeight > 0 {
				st.appShot.aspectSized = true
				a.resizeRemoteDesktopWindowToAspect(int(act.ViewWidth), int(act.ViewHeight))
			}
		case "drop_hover":
			if st.cursorClip.dropHover != act.Active {
				st.cursorClip.dropHover = act.Active
				a.invalidateAllWindows()
			}
		case "drop_files":
			st.cursorClip.dropHover = false
			a.invalidateAllWindows()
			var paths []string
			if err := json.Unmarshal([]byte(act.Text), &paths); err == nil && len(paths) > 0 {
				a.remoteDesktopUploadDroppedFiles(paths)
			}
		case "dismiss_chrome":
			changed := false
			if st.menusA.infoMenuOpen || st.menusA.targetMenuOpen || st.menusA.clipMenuOpen || st.menusA.cmdMenuOpen {
				st.closeMenus()
				changed = true
			}
			if st.menusA.mobileToolbarExpanded {
				st.menusA.mobileToolbarExpanded = false
				changed = true
			}
			if a.isEmbeddedRemoteDesktop() {
				a.focusEmbeddedRemoteDesktop()
			}
			if changed {
				a.syncRemoteDesktopNativeInteraction()
				a.invalidateAllWindows()
			}
		case "app_home":
			if a.remoteDesktopIsAppMode(st) && !st.appLib.appModeHome {
				a.remoteDesktopOpenAppLibrary(st)
				a.syncRemoteDesktopNativeInteraction()
				a.invalidateAllWindows()
			}
		case "focus_request":
			if a.isEmbeddedRemoteDesktop() {
				a.focusEmbeddedRemoteDesktop()
			}
			if st.leaseID == "" {
				a.remoteDesktopQueuePendingInput(st, nil)
			}
		case "clipboard_paste":
			if !st.cursorClip.clipboardSyncDisabled {
				if st.leaseID == "" {
					if a.remoteDesktopQueuePendingInput(st, nil) {
						st.leaseInput.pendingClipboardSync = true
					}
				} else {
					a.remoteDesktopSyncClipboardToHost()
				}
			}
		case "clipboard_copy":
			if !st.cursorClip.clipboardSyncDisabled {
				go func() {
					time.Sleep(150 * time.Millisecond)
					a.remoteDesktopPullClipboardFromHost()
				}()
			}
		case "release_keys":
			if st.leaseID != "" && len(st.softKB.modifiers) > 0 {
				releaseRemoteKeys(st.client, st.sessionID, st.leaseID, st.softKB.modifiers, st.target.DisplayID)
			}
		case "mouse_move", "mouse_down", "mouse_up", "scroll":
			if st.target.Kind != "display" {
				return
			}
			st.cursorClip.cursorNX, st.cursorClip.cursorNY = act.X, act.Y
			if act.Kind == "mouse_down" {
				st.leaseInput.lastClickAt = time.Now()
			}
			ev := []kongd.RemoteHostInputEvent{{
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
				a.remoteDesktopQueuePendingInput(st, ev)
				return
			}
			a.sendRemoteDesktopInput(ev)
			if act.Kind == "mouse_up" {
				a.remoteDesktopConsumeStickyModifiers()
			}
		case "key_down", "key_up":
			if st.target.Kind != "display" {
				return
			}
			ev := []kongd.RemoteHostInputEvent{{
				Kind:       act.Kind,
				DisplayID:  st.target.DisplayID,
				Key:        act.Key,
				HasKeyCode: act.HasKeyCode,
				KeyCode:    act.KeyCode,
				Modifiers:  remoteDesktopMergeModifiers(st, act.Modifiers),
			}}
			if st.leaseID == "" {
				a.remoteDesktopQueuePendingInput(st, ev)
				return
			}
			a.sendRemoteDesktopInput(ev)
			if act.Kind == "key_up" {
				a.remoteDesktopConsumeStickyModifiers()
			}
		case "text":
			if st.target.Kind != "display" || act.Text == "" {
				return
			}
			if st.leaseID == "" {
				a.remoteDesktopQueuePendingInput(st, []kongd.RemoteHostInputEvent{{
					Kind:      "text",
					DisplayID: st.target.DisplayID,
					Text:      act.Text,
				}})
				return
			}
			a.remoteDesktopDispatchVirtualText(act.Text)
		}
	})
}

func (a *app) remoteDesktopAcquireControl() {
	st := a.remoteDesktopState()
	if !st.open || st.client == nil || st.sessionID == "" || st.busy || st.leaseInput.acquiringLease {
		return
	}
	if st.target.Kind != "display" {
		st.detail = "window"
		a.invalidateAllWindows()
		return
	}
	st.decoder.userViewOnly = false
	gen := st.gen
	client := st.client
	sessionID := st.sessionID
	st.busy = true
	st.leaseInput.acquiringLease = true
	a.syncRemoteDesktopNativeInteraction()
	a.invalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out struct {
			LeaseID string `json:"lease_id"`
		}
		_, err := client.Call(ctx, "remotehost.control.acquire", map[string]any{"session_id": sessionID}, &out)
		a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.busy = false
			st.leaseInput.acquiringLease = false
			if err != nil {
				st.leaseInput.pendingInputs = nil
				st.leaseInput.pendingClipboardSync = false
				if apiErr, ok := err.(*kongd.APIError); ok {
					switch apiErr.Code {
					case kongd.ErrCodeControlLeaseConflict:
						st.detail = "control_lease_conflict"
					case kongd.ErrCodePermissionRequired, kongd.ErrCodePermissionDenied:
						st.detail = "accessibility_required"
					case kongd.ErrCodePermissionNeedsRestart:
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
					a.remoteDesktopSyncClipboardToHost()
				}
			}
			if len(st.leaseInput.pendingInputs) > 0 {
				queued := st.leaseInput.pendingInputs
				queuedAt := st.leaseInput.pendingInputAt
				st.leaseInput.pendingInputs = nil
				if time.Since(queuedAt) <= 2*time.Second {
					for _, batch := range queued {
						a.sendRemoteDesktopInput(batch)
					}
				}
			}
		})
	}()
}

func (a *app) remoteDesktopReleaseControl() {
	st := a.remoteDesktopState()
	if !st.open || st.client == nil || st.sessionID == "" || st.leaseID == "" {
		return
	}
	st.decoder.userViewOnly = true
	st.leaseInput.pendingInputs = nil
	st.leaseInput.pendingClipboardSync = false
	gen := st.gen
	client := st.client
	sessionID := st.sessionID
	leaseID := st.leaseID
	st.leaseID = ""
	st.softKB.keyboardOpen = false
	st.softKB.kbFocusBind = false
	releaseRemoteKeys(client, sessionID, leaseID, st.softKB.modifiers, st.target.DisplayID)
	a.syncRemoteDesktopNativeInteraction()
	a.invalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		_, _ = client.Call(ctx, "remotehost.control.release", map[string]any{
			"session_id": sessionID, "lease_id": leaseID,
		}, nil)
		a.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.detail = ""
		})
	}()
}
