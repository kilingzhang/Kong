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
	snapshot       bool
}

type rdDecodeJob struct {
	svc      remoteview.Service
	data     []byte
	keyframe bool
	pts      int64
	barrier  chan struct{}
}

func (r *Controller) startRDTelemetryTicker(h rdReadLoopHandle, loopDone <-chan struct{}, frameCounter *atomic.Int64) {
	if h.snapshot {
		return
	}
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
				if h.telemetryFlags != nil {
					flags = h.telemetryFlags.Load()
				}
				hudOrInfoOpen := flags&rdTelemetryFlagHUDOrInfo != 0
				debugHUD := flags&rdTelemetryFlagDebugHUD != 0
				var stats remoteview.FrameStats
				hasStats := false
				if (hudOrInfoOpen || debugHUD) && h.activeSvcPtr != nil {
					if p := h.activeSvcPtr.Load(); p != nil && *p != nil {
						stats = (*p).Stats()
						hasStats = true
					}
				}
				transport := h.stream.Transport()
				pathKind := ""
				var reportedRTTMs int64
				if h.client != nil {
					if pi, ok := h.client.IrohPathInfo(); ok {
						pathKind = pi.PathKind
						reportedRTTMs = pi.RTTMs
						if pi.RTTMs > 0 {
							h.stream.UpdateRTT(time.Duration(pi.RTTMs) * time.Millisecond)
						}
					}
				}
				if debugHUD || (reportedRTTMs <= 0 && pingTicks%3 == 1) {
					go func() { _ = h.stream.Ping(time.Now().UnixMicro()) }()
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
					if shownInt := int(stats.ShownFPS + 0.5); shownInt != lastShownFPSInt {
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
				r.host.PostHubUIUpdate(func() {
					st := r.remoteDesktopState()
					if !st.open || st.gen != h.gen || st.stream != h.stream {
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
						r.invalidateRemoteDesktopWindow()
					}
				})
			}
		}
	}()
}

func startRDDecodeWorker(stream *kongrpc.RemoteHostStream, keyframeMisses *atomic.Int32) (chan rdDecodeJob, <-chan struct{}) {
	decodeQ := make(chan rdDecodeJob, 4)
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
	return decodeQ, decodeDone
}

func (r *Controller) handleRDStreamReadError(h rdReadLoopHandle, err error) {
	r.remoteDesktopApply(h.gen, func(st *remoteDesktopState) {
		if st.stream != h.stream {
			return
		}
		st.stream = nil
		st.sessionID = ""
		st.decoder.measuredFPS = 0
		st.localLeaseClear()
		if h.snapshot && st.decoder.jpeg != nil {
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
		if !h.snapshot && st.targetValid() {
			if delay, ok := st.nextAutoRecoverDelay(); ok {
				if st.surface != nil || st.decoder.videoBitmap != nil || st.decoder.jpeg != nil {
					st.switching = true
				} else {
					st.phase = remoteDesktopConnecting
				}
				st.detail = ""
				go r.remoteDesktopAutoRecoverAsync(h.gen, h.client, delay)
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
		if !errors.Is(err, kongrpc.ErrRemoteHostStreamEnded) {
			st.detail = err.Error()
		} else {
			st.detail = ""
		}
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
			go func() { _ = stream.RequestKeyframe() }()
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
		st := r.remoteDesktopState()
		if !st.open || st.gen != h.gen || st.stream != h.stream {
			return
		}
		if tr := h.stream.Transport(); tr != "" {
			st.decoder.transportName = tr
		}
		res.configured, res.decoded = r.applyRemoteDesktopFrame(st, h.client, h.stream, out)
		r.invalidateRemoteDesktopWindow()
	})
	res := <-done
	if res.configured && res.decoded {
		*svcConfigured = true
		keyframeMisses.Store(0)
	} else if !res.decoded && codec != kongproto.RemoteHostCodecJPEG {
		if keyframeMisses.Add(1) >= 2 {
			go func() { _ = h.stream.RequestKeyframeReliable() }()
		}
	}
}
