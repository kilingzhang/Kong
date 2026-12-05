package remotedesktop

import (
	"errors"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/remoteview"
	"sync/atomic"
	"time"
)

type rdReadLoopHandle struct {
	gen            uint64
	client         *kongrpc.Client
	stream         *kongrpc.RemoteHostStream
	activeSvcPtr   *atomic.Pointer[remoteview.Service]
	telemetryFlags *atomic.Uint32
	lastKFDiagMs   *atomic.Int64
	stageTiming    *remoteview.StageTelemetryTracker
	snapshot       bool
}

type rdTickerTelemetrySample struct {
	hasStats      bool
	stats         remoteview.FrameStats
	hasStage      bool
	stage         remoteview.StageTelemetrySnapshot
	netStats      kongproto.RemoteHostReceiverNetStats
	srvTel        kongproto.RemoteHostStreamTelemetry
	pipeTiming    kongproto.RemoteHostPipelineTiming
	reportedRTTMs int64
	txBytes       uint64
	rxBytes       uint64
	hasWireBytes  bool
}

func collectRDTelemetrySample(h rdReadLoopHandle, hudOrInfoOpen, debugHUD bool) rdTickerTelemetrySample {
	var sample rdTickerTelemetrySample
	// Decoder, receiver and host telemetry stays on even with the HUD closed:
	// the stream summary logs it once per ten seconds so a stall can be
	// diagnosed after the fact. Stage timings stay debug-only because they are
	// only meaningful in the rendered HUD.
	if h.activeSvcPtr != nil {
		if p := h.activeSvcPtr.Load(); p != nil && *p != nil {
			sample.stats = (*p).Stats()
			sample.hasStats = true
		}
	}
	if h.stream != nil {
		sample.txBytes, sample.rxBytes = h.stream.WireBytes()
		sample.hasWireBytes = true
	}
	if h.client != nil {
		if pi, ok := h.client.IrohPathInfo(); ok {
			sample.reportedRTTMs = pi.RTTMs
			if pi.RTTMs > 0 && h.stream != nil {
				h.stream.UpdateRTT(time.Duration(pi.RTTMs) * time.Millisecond)
			}
		}
	}
	if h.stream != nil {
		sample.netStats = h.stream.NetworkStats()
		sample.srvTel = h.stream.ServerTelemetry()
		sample.pipeTiming = h.stream.PipelineTiming()
	}
	if debugHUD && h.stageTiming != nil {
		sample.stage = h.stageTiming.Snapshot()
		sample.hasStage = true
	}
	return sample
}

func applyRDDebugTelemetry(st *remoteDesktopState, sample rdTickerTelemetrySample) {
	capMs := float64(sample.srvTel.CaptureDelayUs) / 1000.0
	encMs := float64(sample.srvTel.EncodeDelayUs) / 1000.0
	paceMs := float64(sample.srvTel.PacerDelayUs) / 1000.0
	asmMs := float64(sample.pipeTiming.AssemblyDelayUs) / 1000.0
	decodeMs := sample.stats.DecodeMs
	var renderMs float64
	if sample.hasStage {
		if decodeMs <= 0 {
			decodeMs = sample.stage.DecodeMs
		}
		renderMs = sample.stage.RenderMs
	}
	decodeRenderMs := decodeMs + renderMs
	rttUs := st.viewportHUD.rttUs
	if rttUs <= 0 && sample.reportedRTTMs > 0 {
		rttUs = sample.reportedRTTMs * 1000
	} else if rttUs <= 0 && st.viewportHUD.rttMs > 0 {
		rttUs = st.viewportHUD.rttMs * 1000
	}
	halfRTTMs := float64(rttUs) / 2000.0
	st.viewportHUD.frameLatencyMs = capMs + encMs + paceMs + halfRTTMs + asmMs + decodeRenderMs
	st.viewportHUD.link = rdHUDLinkTelemetry{
		capDelayMs:        capMs,
		encodeDelayMs:     encMs,
		pacerDelayMs:      paceMs,
		halfRTTMs:         halfRTTMs,
		assemblyDelayMs:   asmMs,
		decodeRenderMs:    decodeRenderMs,
		rawLossPct:        sample.netStats.RawLossPct,
		effectiveLossPct:  sample.netStats.EffectiveLossPct,
		fecRecoveredPkts:  sample.netStats.FECRecoveredPkts,
		nackRecoveredPkts: sample.netStats.NACKRecoveredPkts,
		windowPackets:     sample.netStats.WindowPackets,
		senderLossPct:     sample.srvTel.SenderLossPct,
		fecOverheadPct:    sample.srvTel.FECOverheadPct,
		targetBitrateBps:  sample.srvTel.TargetBitrateBps,
		targetFPS:         sample.srvTel.TargetFPS,
		targetScale:       sample.srvTel.TargetScale,
		congestionState:   sample.srvTel.CongestionState,
	}
}

type rdDecodeJob struct {
	svc      remoteview.Service
	data     []byte
	keyframe bool
	pts      int64
	timing   *remoteview.StageTelemetryTracker
	onKFReq  func(reason string, reliable bool)
	barrier  chan struct{}
}

var (
	rdActivePingInterval  = 3 * time.Second
	rdActiveStallTimeout  = 6500 * time.Millisecond
	rdResumeStallTimeout  = 4 * time.Second
	rdTelemetryTickPeriod = time.Second
)

var errRemoteHostStreamStalled = errors.New("remotehost: stream stalled")

func sendStreamPingAsync(stream *kongrpc.RemoteHostStream) {
	if stream == nil {
		return
	}
	go func() {
		if err := stream.Ping(time.Now().UnixMicro()); err != nil && !errors.Is(err, kongrpc.ErrRemoteHostStreamEnded) {
			stream.AbortStalled(err)
		}
	}()
}

type rdLivenessState struct {
	pendingPingSince time.Time
	lastPingSentAt   time.Time
	pingTicks        int
}

// tickRDStreamLiveness sends keepalive pings when streaming and aborts
// stalled streams when resume probes or active pings time out. Returns true
// when the stream was aborted and the ticker goroutine should exit.
func (r *Controller) tickRDStreamLiveness(
	h rdReadLoopHandle,
	activeStream bool,
	debugHUD bool,
	transport string,
	pathKind string,
	st *rdLivenessState,
) bool {
	st.pingTicks++
	if h.stream == nil {
		return false
	}
	// Host telemetry rides on the periodic ping, so ask for it on every stream
	// rather than only while the debug HUD is open; the ten-second summary then
	// records the host's capture, encode and pacer delays.
	h.stream.SetTelemetryEnabled(true)
	if !activeStream {
		st.pendingPingSince = time.Time{}
		h.stream.ClearResumeProbe()
		if debugHUD && st.pingTicks%3 == 1 {
			sendStreamPingAsync(h.stream)
		}
		return false
	}
	now := time.Now()
	lastPong := h.stream.LastPongAt()
	if !st.pendingPingSince.IsZero() && !lastPong.Before(st.pendingPingSince) {
		st.pendingPingSince = time.Time{}
	}
	if resumeProbeAt := h.stream.ResumeProbeAt(); !resumeProbeAt.IsZero() {
		if !lastPong.Before(resumeProbeAt) {
			h.stream.ClearResumeProbe()
		} else if now.Sub(resumeProbeAt) >= rdResumeStallTimeout {
			r.recordRDStallDetected(rdStallDiagInput{
				kind: "resume_probe", stalledMs: now.Sub(resumeProbeAt).Milliseconds(),
				lastPongAgeMs: rdLastPongAgeMs(h.stream, now), transport: transport, pathKind: pathKind,
			})
			h.stream.AbortStalled(errRemoteHostStreamStalled)
			return true
		} else if now.Sub(resumeProbeAt) >= rdResumeStallTimeout/2 && now.Sub(st.lastPingSentAt) >= time.Second {
			st.lastPingSentAt = now
			sendStreamPingAsync(h.stream)
		}
	}
	if debugHUD || st.lastPingSentAt.IsZero() || now.Sub(st.lastPingSentAt) >= rdActivePingInterval {
		st.lastPingSentAt = now
		if st.pendingPingSince.IsZero() {
			st.pendingPingSince = now
		}
		sendStreamPingAsync(h.stream)
	}
	if !st.pendingPingSince.IsZero() && lastPong.Before(st.pendingPingSince) && now.Sub(st.pendingPingSince) >= rdActiveStallTimeout {
		r.recordRDStallDetected(rdStallDiagInput{
			kind: "active_ping", stalledMs: now.Sub(st.pendingPingSince).Milliseconds(),
			lastPongAgeMs: rdLastPongAgeMs(h.stream, now), transport: transport, pathKind: pathKind,
		})
		h.stream.AbortStalled(errRemoteHostStreamStalled)
		return true
	}
	return false
}

// postRDTelemetryUIUpdate applies sampled FPS, path, frame stats, and debug
// telemetry onto the hub UI state when visible values changed.
func (r *Controller) postRDTelemetryUIUpdate(
	h rdReadLoopHandle,
	fps int,
	transport string,
	pathKind string,
	debugHUD bool,
	sample rdTickerTelemetrySample,
) {
	r.host.PostHubUIUpdate(func() {
		st := r.sessionByGen(h.gen)
		if st == nil || !st.open || st.gen != h.gen || st.stream != h.stream {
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
		if sample.hasStats {
			stats := sample.stats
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
		if sample.hasWireBytes && (st.viewportHUD.txBytes != sample.txBytes || st.viewportHUD.rxBytes != sample.rxBytes) {
			st.viewportHUD.txBytes = sample.txBytes
			st.viewportHUD.rxBytes = sample.rxBytes
			if st.unlockUI.showDebugHUD || st.menusA.infoMenuOpen {
				uiChanged = true
			}
		}
		if debugHUD && st.unlockUI.showDebugHUD {
			applyRDDebugTelemetry(st, sample)
		}
		if uiChanged || st.unlockUI.showDebugHUD {
			r.invalidateRemoteDesktopWindow()
		}
	})
}

func (r *Controller) startRDTelemetryTicker(h rdReadLoopHandle, loopDone <-chan struct{}, frameCounter *atomic.Int64) {
	if h.snapshot {
		return
	}
	go func() {
		tick := time.NewTicker(rdTelemetryTickPeriod)
		defer tick.Stop()
		lastReportedFPS := -1
		lastTransport := ""
		lastPathKind := ""
		hadPathObs := false
		lastShownFPSInt := -1
		var lastHUDStats remoteview.FrameStats
		hasLastHUDStats := false
		diagSummaryTicks := 0
		var lastPLISent uint64
		var lastDecoded, lastDropped int64
		hasLastDecoded := false
		var liveness rdLivenessState
		for {
			select {
			case <-loopDone:
				return
			case <-tick.C:
				fps := int(frameCounter.Swap(0))
				var flags uint32
				if h.telemetryFlags != nil {
					flags = h.telemetryFlags.Load()
				}
				hudOrInfoOpen := flags&rdTelemetryFlagHUDOrInfo != 0
				debugHUD := flags&rdTelemetryFlagDebugHUD != 0
				activeStream := flags&rdTelemetryFlagActive != 0
				sample := collectRDTelemetrySample(h, hudOrInfoOpen, debugHUD)
				stats, hasStats := sample.stats, sample.hasStats
				transport := ""
				if h.stream != nil {
					transport = h.stream.Transport()
				}
				pathKind := ""
				if h.client != nil {
					if pi, ok := h.client.IrohPathInfo(); ok {
						pathKind = pi.PathKind
					}
				}
				if r.tickRDStreamLiveness(h, activeStream, debugHUD, transport, pathKind, &liveness) {
					return
				}

				changed := false
				if fps != lastReportedFPS {
					// On quiet mobile/embedded streaming without Info/Debug HUD open,
					// skip +/-1-3fps micro-jitter invalidations unless streaming starts,
					// stalls, or changes materially.
					significantFPS := hudOrInfoOpen || debugHUD || fps == 0 || lastReportedFPS <= 0 || absInt(fps-lastReportedFPS) >= 5
					lastReportedFPS = fps
					if significantFPS {
						changed = true
					}
				}
				prevTransport, prevPathKind := lastTransport, lastPathKind
				pathTransition := false
				if transport != "" && transport != lastTransport {
					lastTransport = transport
					changed = true
					pathTransition = true
				}
				if pathKind != "" && pathKind != lastPathKind {
					lastPathKind = pathKind
					changed = true
					pathTransition = true
				}
				if pathTransition {
					if hadPathObs {
						r.recordRDPathChanged(rdPathChangeInput{
							transport: lastTransport, prevTransport: prevTransport,
							pathKind: lastPathKind, prevPathKind: prevPathKind,
							rttMs: sample.reportedRTTMs,
						})
					} else if lastTransport != "" || lastPathKind != "" {
						hadPathObs = true
					}
				}
				if activeStream {
					diagSummaryTicks++
					if diagSummaryTicks >= 10 {
						diagSummaryTicks = 0
						var statsPtr *remoteview.FrameStats
						var decodedDelta, droppedDelta int64
						if hasStats {
							statsPtr = &stats
							if hasLastDecoded && stats.Decoded >= lastDecoded {
								decodedDelta = stats.Decoded - lastDecoded
							}
							if hasLastDecoded && stats.Dropped >= lastDropped {
								droppedDelta = stats.Dropped - lastDropped
							}
							lastDecoded, lastDropped = stats.Decoded, stats.Dropped
							hasLastDecoded = true
						}
						var curPLI, pliDelta uint64
						if h.stream != nil {
							curPLI = h.stream.PLISentCount()
						}
						if curPLI >= lastPLISent {
							pliDelta = curPLI - lastPLISent
						}
						lastPLISent = curPLI
						r.recordRDStreamSummary(rdStreamSummaryInput{
							h: h, fps: fps, transport: transport, pathKind: pathKind,
							rttMs: sample.reportedRTTMs, stats: statsPtr, pliSent: pliDelta,
							decodedDelta: decodedDelta, droppedDelta: droppedDelta,
						})
					}
				} else {
					diagSummaryTicks = 0
					hasLastDecoded = false
				}
				if hasStats {
					if hudOrInfoOpen {
						if shownInt := int(stats.ShownFPS + 0.5); shownInt != lastShownFPSInt {
							lastShownFPSInt = shownInt
							changed = true
						}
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
				r.postRDTelemetryUIUpdate(h, fps, transport, pathKind, debugHUD, sample)
			}
		}
	}()
}

const (
	rdDecodeQueueCapacity  = 64
	rdMaxDecodeBatchFrames = 8
	rdMaxDecodeBatchWindow = 4 * time.Millisecond
)

func runRDDecodeJob(
	stream *kongrpc.RemoteHostStream,
	keyframeMisses *atomic.Int32,
	timing *remoteview.StageTelemetryTracker,
	onKFReq func(reason string, reliable bool),
	job rdDecodeJob,
	present bool,
) {
	start := time.Now()
	var derr error
	if !present {
		if refDec, ok := job.svc.(remoteview.ReferenceDecoder); ok {
			derr = refDec.DecodeReference(job.data, job.keyframe, job.pts)
		} else {
			derr = job.svc.Decode(job.data, job.keyframe, job.pts)
		}
	} else {
		derr = job.svc.Decode(job.data, job.keyframe, job.pts)
	}
	elapsedMs := float64(time.Since(start).Microseconds()) / 1000.0
	if derr != nil {
		if errors.Is(derr, remoteview.ErrKeyframeRequired) {
			misses := keyframeMisses.Add(1)
			if onKFReq != nil {
				onKFReq("decode_keyframe_miss", misses >= 2)
			}
			if stream != nil {
				go func() {
					_ = stream.RequestKeyframe()
					if misses >= 2 {
						_ = stream.RequestKeyframeReliable()
					}
				}()
			}
		}
		return
	}
	keyframeMisses.Store(0)
	if timing != nil {
		if present {
			timing.RecordRender(elapsedMs, 0)
		} else {
			timing.RecordDecodeOnly(elapsedMs)
		}
	}
}

func startRDDecodeWorker(stream *kongrpc.RemoteHostStream, keyframeMisses *atomic.Int32) (chan rdDecodeJob, <-chan struct{}) {
	decodeQ := make(chan rdDecodeJob, rdDecodeQueueCapacity)
	decodeDone := make(chan struct{})
	go func() {
		defer close(decodeDone)
		timing := &remoteview.StageTelemetryTracker{}
		var onKFReq func(reason string, reliable bool)
		var pending *rdDecodeJob
		for {
			var cur rdDecodeJob
			if pending != nil {
				cur = *pending
				pending = nil
			} else {
				job, ok := <-decodeQ
				if !ok {
					return
				}
				cur = job
			}
			if cur.barrier != nil {
				close(cur.barrier)
				continue
			}
			if cur.svc == nil {
				if cur.timing != nil {
					timing = cur.timing
				}
				if cur.onKFReq != nil {
					onKFReq = cur.onKFReq
				}
				continue
			}
			batchStart := time.Now()
			processed := 0
			for {
				var next rdDecodeJob
				hasNext := false
				channelClosed := false
				if processed+1 < rdMaxDecodeBatchFrames && time.Since(batchStart) < rdMaxDecodeBatchWindow {
					select {
					case job, ok := <-decodeQ:
						if !ok {
							channelClosed = true
						} else {
							next = job
							hasNext = true
						}
					default:
					}
				}
				if !hasNext || next.barrier != nil || next.svc != cur.svc {
					runRDDecodeJob(stream, keyframeMisses, timing, onKFReq, cur, true)
					if hasNext {
						if next.barrier != nil {
							close(next.barrier)
						} else {
							pending = &next
						}
					}
					if channelClosed {
						return
					}
					break
				}
				// Preserve reference chain in strict FIFO order without presenting
				// superseded catch-up frames.
				runRDDecodeJob(stream, keyframeMisses, timing, onKFReq, cur, false)
				processed++
				cur = next
			}
		}
	}()
	return decodeQ, decodeDone
}

func (r *Controller) handleRDStreamReadError(h rdReadLoopHandle, err error) {
	r.remoteDesktopApply(h.gen, func(st *remoteDesktopState) {
		if st.stream != h.stream {
			return
		}
		sessID := st.sessionID
		tr := ""
		if h.stream != nil {
			tr = h.stream.Transport()
		}
		closeRemoteHostStreamAsync(h.stream)
		st.stream = nil
		st.sessionID = ""
		st.decoder.measuredFPS = 0
		st.viewportHUD.resetTelemetry()
		st.cursorClip.touch.reset()
		st.localLeaseClear()
		var apiErr *kongproto.APIError
		if errors.As(err, &apiErr) && apiErr.Code == kongproto.ErrCodeTargetNotFound {
			st.leaseInput.lastSessionID = ""
		}
		if h.snapshot && st.decoder.jpeg != nil {
			st.phase = remoteDesktopReady
			st.detail = ""
			r.recordRDStreamError(sessID, tr, err, false, true)
			return
		}
		if !h.snapshot && st.targetValid() {
			r.scheduleSessionReconnect(st, err)
			r.recordRDStreamError(sessID, tr, err, st.residency.reconnecting, false)
			return
		}
		phase, detail := remoteDesktopPhaseForError(err)
		st.switching = false
		st.clearVideoSurface()
		st.decoder.jpeg = nil
		st.phase = phase
		st.detail = detail
		r.recordRDStreamError(sessID, tr, err, false, h.snapshot)
	})
}

func enqueueRDFastPathDecode(
	svc remoteview.Service,
	decodeQ chan rdDecodeJob,
	stream *kongrpc.RemoteHostStream,
	out remoteDesktopFrame,
	readerDropWaitIDR *bool,
) {
	if *readerDropWaitIDR && !out.keyframe {
		return
	}
	if out.keyframe && *readerDropWaitIDR {
		*readerDropWaitIDR = false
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
	job := rdDecodeJob{svc: svc, data: out.data, keyframe: out.keyframe, pts: out.pts}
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
			*readerDropWaitIDR = true
			if stream != nil {
				go func() { _ = stream.RequestKeyframe() }()
			}
		}
	}
}

func (r *Controller) applyRDSlowPathFrame(
	h rdReadLoopHandle,
	out remoteDesktopFrame,
	codec kongproto.RemoteHostCodec,
	keyframeMisses *atomic.Int32,
	svcConfigured *bool,
) {
	type frameApplyResult struct {
		configured bool
		decoded    bool
	}
	done := make(chan frameApplyResult, 1)
	r.host.RunHubUIUpdate(func() {
		var res frameApplyResult
		defer func() { done <- res }()
		st := r.sessionByGen(h.gen)
		if st == nil || !st.open || st.gen != h.gen || st.stream != h.stream {
			return
		}
		if tr := h.stream.Transport(); tr != "" {
			st.decoder.transportName = tr
		}
		res.configured, res.decoded = r.applyRemoteDesktopFrame(st, h.client, h.stream, out)
		if r.isActiveSession(st) {
			r.invalidateRemoteDesktopWindow()
		}
	})
	res := <-done
	if res.configured && res.decoded {
		*svcConfigured = true
		keyframeMisses.Store(0)
	} else if !res.decoded && codec != kongproto.RemoteHostCodecJPEG {
		if keyframeMisses.Add(1) >= 2 {
			r.recordRDKeyframeRequest(h.lastKFDiagMs, "slow_path_miss", true)
			go func() { _ = h.stream.RequestKeyframeReliable() }()
		}
	}
}
