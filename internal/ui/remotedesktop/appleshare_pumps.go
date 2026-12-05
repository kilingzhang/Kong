package remotedesktop

import (
	"errors"
	"image"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/remoteview"
	"kong/internal/transport/appleshare"
)

func (r *Controller) runAppleShareFramePump(
	gen uint64,
	sess *appleshare.Session,
	svc remoteview.Service,
	hasSurface bool,
	fc *atomic.Int64,
	signal <-chan struct{},
	done chan<- struct{},
) {
	defer close(done)
	var (
		rgbaBuf  []byte
		lastW    int
		lastH    int
		hasFrame bool
	)
	for range signal {
		if sess.HPStatus().Active {
			continue
		}
		w, h, nextBuf := sess.CopyFrame(rgbaBuf)
		if w <= 0 || h <= 0 || len(nextBuf) < w*h*4 {
			continue
		}
		rgbaBuf = nextBuf
		fc.Add(1)

		useBitmapFallback := !hasSurface
		if svc != nil {
			if err := svc.PresentRGBA(w, h, rgbaBuf, time.Now().UnixMicro()); err != nil {
				useBitmapFallback = true
			}
		}
		var fallbackBmp *ui.Bitmap
		if useBitmapFallback {
			cp := make([]byte, w*h*4)
			copy(cp, rgbaBuf[:w*h*4])
			fallbackBmp = ui.NewBitmap(&image.RGBA{Pix: cp, Stride: w * 4, Rect: image.Rect(0, 0, w, h)})
		}
		dimChanged := !hasFrame || w != lastW || h != lastH
		lastW, lastH, hasFrame = w, h, true
		if dimChanged || fallbackBmp != nil {
			bmp := fallbackBmp
			r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				if cur.apple == nil || cur.apple.session != sess {
					return
				}
				cur.decoder.frameW = w
				cur.decoder.frameH = h
				cur.decoder.hasDecodedFrame = true
				if cur.svc != nil && !cur.decoder.svcVisible && !cur.residency.occluded && !cur.residency.parkedInBackground {
					cur.decoder.svcVisible = true
					_ = cur.svc.SetVisible(true)
				}
				if bmp != nil {
					cur.decoder.videoBitmap = bmp
				}
			})
		}
	}
}

func (r *Controller) runAppleShareStripePump(
	gen uint64,
	sess *appleshare.Session,
	svc remoteview.Service,
	fc *atomic.Int64,
	stripes <-chan appleshare.HPStripeFrame,
	done chan<- struct{},
) {
	defer close(done)
	var (
		lastW    int
		lastH    int
		hasFrame bool
	)
	for frame := range stripes {
		if svc == nil {
			continue
		}
		present := len(stripes) == 0
		err := svc.DecodeStriped(remoteview.StripedFrame{
			Codec:        string(frame.Codec),
			CanvasWidth:  frame.CanvasWidth,
			CanvasHeight: frame.CanvasHeight,
			Stripes:      frame.Stripes,
			Stripe:       frame.Stripe,
			Data:         frame.AnnexB,
			Keyframe:     frame.Keyframe,
			Present:      present,
			PTSMicros:    frame.PTSMicros,
		})
		if err != nil {
			if errors.Is(err, remoteview.ErrKeyframeRequired) {
				sess.RequestHPKeyframe()
			}
			continue
		}
		if present {
			fc.Add(1)
		}
		w := frame.CanvasWidth
		h := frame.CanvasHeight
		dimChanged := !hasFrame || (w > 0 && w != lastW) || (h > 0 && h != lastH)
		if w > 0 && h > 0 {
			lastW, lastH = w, h
		}
		if dimChanged {
			hasFrame = true
			fw, fh := lastW, lastH
			r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				if cur.apple == nil || cur.apple.session != sess {
					return
				}
				if fw > 0 && fh > 0 {
					cur.decoder.frameW = fw
					cur.decoder.frameH = fh
				}
				cur.decoder.hasDecodedFrame = true
				cur.decoder.videoBitmap = nil
				if cur.svc != nil && !cur.decoder.svcVisible && !cur.residency.occluded && !cur.residency.parkedInBackground {
					cur.decoder.svcVisible = true
					_ = cur.svc.SetVisible(true)
				}
			})
		}
	}
}

func (r *Controller) runAppleShareAudioPump(
	svc remoteview.Service,
	packets <-chan appleshare.HPAudioPacket,
	done chan<- struct{},
) {
	defer close(done)
	for pkt := range packets {
		if svc != nil {
			_ = svc.DecodeAudioFormat(pkt.Codec, pkt.Data, pkt.PTSMicros)
		}
	}
}

func (r *Controller) applyAppleShareHPStatus(gen uint64, sess *appleshare.Session, hs appleshare.HPStatus) {
	r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
		if cur.apple == nil || cur.apple.session != sess {
			return
		}
		cur.apple.hpStatus = hs
		if hs.Active {
			cur.codec = kongproto.RemoteHostCodec(hs.Codec)
			cur.decoder.transportName = "appleshare_hp"
			if hs.Width > 0 && hs.Height > 0 {
				cur.decoder.frameW = hs.Width
				cur.decoder.frameH = hs.Height
			}
			if cur.svc != nil {
				_ = cur.svc.SetAudioEnabled(cur.avDisplay.audioEnabled)
			}
		} else {
			cur.codec = ""
			cur.decoder.transportName = "appleshare"
			if cur.svc != nil {
				_ = cur.svc.SetAudioEnabled(false)
			}
		}
	})
}

func (r *Controller) runAppleShareTelemetryTicker(
	gen uint64,
	sess *appleshare.Session,
	svc remoteview.Service,
	fc *atomic.Int64,
	stop <-chan struct{},
) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-stop:
			return
		case <-tick.C:
			fps := int(fc.Swap(0))
			var stats remoteview.FrameStats
			hasStats := false
			if svc != nil {
				stats = svc.Stats()
				hasStats = true
			}
			r.host.PostHubUIUpdate(func() {
				cur := r.sessionByGen(gen)
				if cur == nil || !cur.open || cur.gen != gen || cur.apple == nil || cur.apple.session != sess {
					return
				}
				changed := cur.decoder.measuredFPS != fps
				cur.decoder.measuredFPS = fps
				if hasStats {
					cur.viewportHUD.frameDecoded = stats.Decoded
					cur.viewportHUD.frameDrops = stats.Dropped
					cur.viewportHUD.shownFPS = stats.ShownFPS
					cur.viewportHUD.decodeMs = stats.DecodeMs
					cur.viewportHUD.bitrateBps = stats.BitrateBps
					if stats.BitrateBps > 0 {
						cur.viewportHUD.rxBytes += uint64(stats.BitrateBps / 8.0)
					}
					cur.viewportHUD.stutters = stats.Stutters
					cur.viewportHUD.stutterTimeline = stats.Timeline
				}
				if (changed || cur.unlockUI.showDebugHUD || cur.menusA.infoMenuOpen) && r.isActiveSession(cur) {
					r.invalidateRemoteDesktopWindow()
				}
			})
		}
	}
}

func (r *Controller) applyAppleShareClipboardFromHost(gen uint64, text string) {
	r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
		if text == "" {
			return
		}
		cur.cursorClip.lastClipboard = text
		if cur.cursorClip.writeClipboard != nil {
			cur.cursorClip.writeClipboard(text)
		}
		r.remoteDesktopShowToastSession(cur, r.host.Msg().RemoteDesktopToastClipboardPulled())
	})
}
