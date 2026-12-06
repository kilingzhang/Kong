package remotedesktop

import (
	"bytes"
	"context"
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
	"math"
	"time"
)

func (r *Controller) remoteDesktopRunWindowAction(pid int, windowID uint32, action string) {
	st := r.remoteDesktopState()
	st.appLib.appConfirmKind = ""
	st.appLib.appConfirmKey = ""
	remoteDesktopClearAppNotice(st)
	tx := r.host.Msg()

	appName := ""
	wasOnScreen := false
	for _, w := range st.windows {
		if (windowID != 0 && w.ID == windowID) || (windowID == 0 && w.PID == pid) {
			if appName == "" {
				appName = w.AppName
			}
			if windowID != 0 && w.ID == windowID {
				wasOnScreen = w.IsOnScreen
			}
		}
	}
	if appName == "" {
		for _, ap := range st.appLib.remoteApps {
			if ap.PID == pid {
				appName = ap.Name
				break
			}
		}
	}
	if appName == "" {
		appName = "App"
	}

	meta := rdWindowActionMeta{
		gen: st.gen, pid: pid, windowID: windowID, action: action,
		appName: appName, wasOnScreen: wasOnScreen, tx: tx, client: st.client,
		prevActive: st.appLib.activeAppWindow, prevZoom: st.appStage.activeAppZoom,
		prevZoomable: st.appStage.activeAppZoomable, prevWidth: st.appStage.activeAppWidth,
	}
	applyOptimisticRDWindowAction(st, pid, windowID, action)
	r.host.InvalidateAllWindows()
	if st.client == nil || pid <= 0 {
		r.finishOfflineRDWindowAction(st, pid, windowID, action, tx)
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		_, err := meta.client.Call(ctx, "remotehost.window.action", map[string]any{
			"pid": pid, "window_id": windowID, "action": action,
		}, nil)
		cancel()
		if err != nil {
			r.rollbackFailedRDWindowAction(meta, err)
			return
		}
		switch action {
		case "close":
			r.watchRDWindowCloseDialog(meta)
		case "quit":
			r.watchRDAppQuitDialog(meta)
		case "force_quit":
			time.Sleep(350 * time.Millisecond)
			r.remoteDesktopApply(meta.gen, func(cur *remoteDesktopState) {
				delete(cur.appStage.appQuittingPIDs, pid)
				if cur.appStage.appNoticeKind == "quit_stalled" && cur.appStage.appNoticePID == pid {
					remoteDesktopClearAppNotice(cur)
				}
				remoteDesktopForgetApp(cur, pid)
				r.remoteDesktopRefreshAppLibrarySession(cur)
			})
		case "put_back":
			r.remoteDesktopApply(meta.gen, func(cur *remoteDesktopState) {
				r.remoteDesktopShowToastSession(cur, tx.RemoteDesktopAppToastRestored())
				if cur.avDisplay.virtualDisplayOn && cur.avDisplay.virtualDisplayID != 0 && cur.client != nil &&
					cur.avDisplay.virtualBaseW > 0 && cur.avDisplay.virtualBaseH > 0 &&
					(absInt(cur.avDisplay.virtualDisplayW-cur.avDisplay.virtualBaseW) > 8 || absInt(cur.avDisplay.virtualDisplayH-cur.avDisplay.virtualBaseH) > 8) {
					cur.avDisplay.virtualResizeGen++
					r.remoteDesktopResizeVirtualDisplay(cur.gen, cur.avDisplay.virtualResizeGen, cur.avDisplay.virtualBaseW, cur.avDisplay.virtualBaseH)
				}
			})
			time.Sleep(350 * time.Millisecond)
			r.remoteDesktopApply(meta.gen, func(cur *remoteDesktopState) {
				r.remoteDesktopRefreshAppLibrarySession(cur)
			})
		}
	}()
}

func (r *Controller) remoteDesktopRestoreAppWindows(showToast bool) {
	st := r.remoteDesktopState()
	st.appLib.appModeUsed = false
	st.appLib.activeAppWindow = nil
	if showToast {
		r.remoteDesktopShowToast(r.host.Msg().RemoteDesktopAppToastRestored())
	}
	if st.client == nil {
		r.host.InvalidateAllWindows()
		return
	}
	client := st.client
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = client.Call(ctx, "remotehost.window.restore", map[string]any{}, nil)
	}()
}

// Snug CropGeometry (1:1 port of SnugCore/Screens/CropGeometry.swift):
// normalized 0..1 selection rect, 8 interactive handles (4 corners + 4 edges),
// aspect-fitted preview calculation, and lossless PNG cropping.
type rdCropHandle int

const (
	rdCropHandleNone rdCropHandle = iota
	rdCropHandleTopLeft
	rdCropHandleTop
	rdCropHandleTopRight
	rdCropHandleLeft
	rdCropHandleRight
	rdCropHandleBottomLeft
	rdCropHandleBottom
	rdCropHandleBottomRight
)

type rdCropRect struct {
	X, Y, W, H float64
}

func rdCropFittedRect(imgW, imgH float64, area rdCropRect) rdCropRect {
	if imgW <= 0 || imgH <= 0 || area.W <= 0 || area.H <= 0 {
		return rdCropRect{}
	}
	scale := math.Min(area.W/imgW, area.H/imgH)
	w := imgW * scale
	h := imgH * scale
	return rdCropRect{
		X: area.X + (area.W-w)*0.5,
		Y: area.Y + (area.H-h)*0.5,
		W: w,
		H: h,
	}
}

func rdCropUnitRect(r, shown rdCropRect) rdCropRect {
	if shown.W <= 0 || shown.H <= 0 {
		return rdCropRect{X: 0, Y: 0, W: 1, H: 1}
	}
	return rdCropRect{
		X: (r.X - shown.X) / shown.W,
		Y: (r.Y - shown.Y) / shown.H,
		W: r.W / shown.W,
		H: r.H / shown.H,
	}
}

func rdCropViewRect(unit, shown rdCropRect) rdCropRect {
	return rdCropRect{
		X: shown.X + unit.X*shown.W,
		Y: shown.Y + unit.Y*shown.H,
		W: unit.W * shown.W,
		H: unit.H * shown.H,
	}
}

func rdCropPixelRect(unit rdCropRect, imgW, imgH int) image.Rectangle {
	if imgW <= 0 || imgH <= 0 {
		return image.Rectangle{}
	}
	x0 := math.Max(0, math.Min(1, unit.X))
	y0 := math.Max(0, math.Min(1, unit.Y))
	x1 := math.Max(0, math.Min(1, unit.X+unit.W))
	y1 := math.Max(0, math.Min(1, unit.Y+unit.H))
	if x1 <= x0 || y1 <= y0 {
		return image.Rectangle{}
	}
	minX := int(math.Round(x0 * float64(imgW)))
	minY := int(math.Round(y0 * float64(imgH)))
	maxX := int(math.Round(x1 * float64(imgW)))
	maxY := int(math.Round(y1 * float64(imgH)))
	if maxX > imgW {
		maxX = imgW
	}
	if maxY > imgH {
		maxY = imgH
	}
	if maxX <= minX || maxY <= minY {
		return image.Rectangle{}
	}
	return image.Rect(minX, minY, maxX, maxY)
}

func rdCropHitHandle(px, py float64, sel rdCropRect, radius float64) rdCropHandle {
	if px < sel.X-radius || px > sel.X+sel.W+radius || py < sel.Y-radius || py > sel.Y+sel.H+radius {
		return rdCropHandleNone
	}
	nearer := func(v, lo, hi float64) int {
		dLo := math.Abs(v - lo)
		dHi := math.Abs(v - hi)
		if math.Min(dLo, dHi) > radius {
			return 0
		}
		if dLo <= dHi {
			return -1
		}
		return 1
	}
	hx := nearer(px, sel.X, sel.X+sel.W)
	hy := nearer(py, sel.Y, sel.Y+sel.H)
	switch {
	case hx == -1 && hy == -1:
		return rdCropHandleTopLeft
	case hx == 1 && hy == -1:
		return rdCropHandleTopRight
	case hx == -1 && hy == 1:
		return rdCropHandleBottomLeft
	case hx == 1 && hy == 1:
		return rdCropHandleBottomRight
	case hx == -1 && hy == 0:
		return rdCropHandleLeft
	case hx == 1 && hy == 0:
		return rdCropHandleRight
	case hx == 0 && hy == -1:
		return rdCropHandleTop
	case hx == 0 && hy == 1:
		return rdCropHandleBottom
	default:
		return rdCropHandleNone
	}
}

func rdCropResize(start rdCropRect, handle rdCropHandle, dx, dy float64, bounds rdCropRect, minSide float64) rdCropRect {
	minX := start.X
	maxX := start.X + start.W
	minY := start.Y
	maxY := start.Y + start.H
	if minSide > bounds.W {
		minSide = bounds.W
	}
	if minSide > bounds.H {
		minSide = bounds.H
	}
	switch handle {
	case rdCropHandleTopLeft, rdCropHandleLeft, rdCropHandleBottomLeft:
		minX = math.Min(math.Max(start.X+dx, bounds.X), maxX-minSide)
	case rdCropHandleTopRight, rdCropHandleRight, rdCropHandleBottomRight:
		maxX = math.Max(math.Min(start.X+start.W+dx, bounds.X+bounds.W), minX+minSide)
	}
	switch handle {
	case rdCropHandleTopLeft, rdCropHandleTop, rdCropHandleTopRight:
		minY = math.Min(math.Max(start.Y+dy, bounds.Y), maxY-minSide)
	case rdCropHandleBottomLeft, rdCropHandleBottom, rdCropHandleBottomRight:
		maxY = math.Max(math.Min(start.Y+start.H+dy, bounds.Y+bounds.H), minY+minSide)
	}
	return rdCropRect{X: minX, Y: minY, W: maxX - minX, H: maxY - minY}
}

func rdCropPNG(src image.Image, unit rdCropRect) ([]byte, error) {
	if src == nil {
		return nil, fmt.Errorf("no source image")
	}
	b := src.Bounds()
	rect := rdCropPixelRect(unit, b.Dx(), b.Dy())
	if rect.Empty() {
		return nil, fmt.Errorf("empty crop selection")
	}
	rect = rect.Add(b.Min)
	dst := image.NewRGBA(image.Rect(0, 0, rect.Dx(), rect.Dy()))
	draw.Draw(dst, dst.Bounds(), src, rect.Min, draw.Src)
	var buf bytes.Buffer
	if err := png.Encode(&buf, dst); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func remoteDesktopDismissAppScreenshot(st *remoteDesktopState) {
	if st == nil {
		return
	}
	st.appShot.appShotGen++
	st.appShot.appShotPNG = nil
	st.appShot.appShotImg = nil
	st.appShot.appShotBmp = nil
	st.appShot.appShotW = 0
	st.appShot.appShotH = 0
	st.appShot.appShotCropping = false
	st.appShot.appShotNotice = ""
	st.appShot.appShotNoticeIsErr = false
	st.appShot.appShotDragHandle = rdCropHandleNone
}

func (r *Controller) remoteDesktopScheduleShotExpire(gen, shotGen uint64, dur time.Duration) {
	go func() {
		time.Sleep(dur)
		r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
			if cur.appShot.appShotGen != shotGen || cur.appShot.appShotCropping {
				return
			}
			remoteDesktopDismissAppScreenshot(cur)
		})
	}()
}

// remoteDesktopTakeLosslessSnapshot implements Snug Screenshots.take:
// captures the placed window at native Retina resolution via remotehost.window.snapshot
// (copying the full PNG to Mac pasteboard immediately), then floats Snug's 5-second
// thumbnail preview ("Tap to crop") above the Home Bar.
func (r *Controller) remoteDesktopTakeLosslessSnapshot() {
	st := r.remoteDesktopState()
	if st.appShot.appShotCropping {
		return
	}
	tx := r.host.Msg()
	if r.remoteDesktopIsAppMode(st) && st.appLib.activeAppWindow != nil && st.appLib.activeAppWindow.PID > 0 && st.appLib.activeAppWindow.ID != 0 && st.client != nil {
		client := st.client
		gen := st.gen
		pid := st.appLib.activeAppWindow.PID
		wid := st.appLib.activeAppWindow.ID
		st.appShot.appShotGen++
		shotGen := st.appShot.appShotGen
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			var out struct {
				PNG []byte `json:"png"`
			}
			_, err := client.Call(ctx, "remotehost.window.snapshot", map[string]any{
				"window_id": wid,
			}, &out)
			if err != nil {
				// Graceful fallback for older hosts without remotehost.window.snapshot.
				_, fbErr := client.Call(ctx, "remotehost.window.action", map[string]any{
					"pid":       pid,
					"window_id": wid,
					"action":    "snapshot",
				}, nil)
				r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
					if cur.appShot.appShotGen != shotGen || cur.appShot.appShotCropping {
						return
					}
					if fbErr != nil {
						cur.appShot.appShotNotice = tx.RemoteDesktopAppSnapshotFailed()
						cur.appShot.appShotNoticeIsErr = true
						r.remoteDesktopScheduleShotExpire(gen, shotGen, 3*time.Second)
						return
					}
					cur.appShot.appShotNotice = tx.RemoteDesktopAppSnapshotCopied()
					cur.appShot.appShotNoticeIsErr = false
					r.remoteDesktopScheduleShotExpire(gen, shotGen, 3*time.Second)
				})
				return
			}
			img, decErr := png.Decode(bytes.NewReader(out.PNG))
			r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				if cur.appShot.appShotGen != shotGen || cur.appShot.appShotCropping {
					return
				}
				if decErr != nil || img == nil {
					cur.appShot.appShotNotice = tx.RemoteDesktopAppSnapshotCopied()
					cur.appShot.appShotNoticeIsErr = false
					r.remoteDesktopScheduleShotExpire(gen, shotGen, 3*time.Second)
					return
				}
				cur.appShot.appShotPNG = out.PNG
				cur.appShot.appShotImg = img
				cur.appShot.appShotBmp = ui.NewBitmap(img)
				cur.appShot.appShotW = img.Bounds().Dx()
				cur.appShot.appShotH = img.Bounds().Dy()
				cur.appShot.appShotCropRect = rdCropRect{X: 0, Y: 0, W: 1, H: 1}
				cur.appShot.appShotCropping = false
				cur.appShot.appShotNotice = ""
				cur.appShot.appShotNoticeIsErr = false
				r.remoteDesktopScheduleShotExpire(gen, shotGen, 5*time.Second)
			})
		}()
		return
	}
	if st.phase == remoteDesktopStreaming && st.leaseID != "" && st.target.Kind == "display" {
		r.remoteDesktopSendKeyTap("3", "cmd", "ctrl", "shift")
	}
	r.remoteDesktopShowToast(tx.RemoteDesktopAppSnapshotCopied())
}

// remoteDesktopFinishAppCrop implements Snug Screenshots.finishCrop: crops the
// lossless PNG by the normalized selection rect, replaces the Mac pasteboard
// image via the live stream, and shows Snug's 3-second "Selection copied" pill.
func (r *Controller) remoteDesktopFinishAppCrop() {
	st := r.remoteDesktopState()
	if !st.appShot.appShotCropping || st.appShot.appShotImg == nil {
		return
	}
	tx := r.host.Msg()
	img := st.appShot.appShotImg
	cropRect := st.appShot.appShotCropRect
	stream := st.stream
	hasLiveHost := st.client != nil || stream != nil
	leaseID := st.leaseID
	gen := st.gen
	st.appShot.appShotGen++
	shotGen := st.appShot.appShotGen
	st.appShot.appShotCropping = false
	st.appShot.appShotPNG = nil
	st.appShot.appShotImg = nil
	st.appShot.appShotBmp = nil
	st.appShot.appShotDragHandle = rdCropHandleNone
	if r.host != nil && gen != 0 && mygo.App.IsReady() {
		r.host.InvalidateAllWindows()
		go func() {
			cropped, err := rdCropPNG(img, cropRect)
			clipboardOK := !hasLiveHost
			if err == nil && len(cropped) > 0 && hasLiveHost && stream != nil && leaseID != "" {
				clipboardOK = stream.SetClipboardImage(leaseID, cropped) == nil
			}
			r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				if err != nil || len(cropped) == 0 || !clipboardOK {
					cur.appShot.appShotNotice = tx.RemoteDesktopAppSnapshotFailed()
					cur.appShot.appShotNoticeIsErr = true
				} else {
					cur.appShot.appShotNotice = tx.RemoteDesktopAppSnapshotCropped()
					cur.appShot.appShotNoticeIsErr = false
				}
				r.remoteDesktopScheduleShotExpire(gen, shotGen, 3*time.Second)
			})
		}()
		return
	}
	cropped, err := rdCropPNG(img, cropRect)
	if err != nil || len(cropped) == 0 || (hasLiveHost && (leaseID == "" || stream == nil)) {
		st.appShot.appShotNotice = tx.RemoteDesktopAppSnapshotFailed()
		st.appShot.appShotNoticeIsErr = true
		r.remoteDesktopScheduleShotExpire(st.gen, shotGen, 3*time.Second)
		r.host.InvalidateAllWindows()
		return
	}
	if stream != nil && leaseID != "" {
		go func() {
			clipErr := stream.SetClipboardImage(leaseID, cropped)
			if clipErr != nil {
				r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
					cur.appShot.appShotNotice = tx.RemoteDesktopAppSnapshotFailed()
					cur.appShot.appShotNoticeIsErr = true
					r.remoteDesktopScheduleShotExpire(gen, shotGen, 3*time.Second)
				})
			}
		}()
	}
	st.appShot.appShotNotice = tx.RemoteDesktopAppSnapshotCropped()
	st.appShot.appShotNoticeIsErr = false
	r.remoteDesktopScheduleShotExpire(st.gen, shotGen, 3*time.Second)
	r.host.InvalidateAllWindows()
}

func encodeImageToPNGBytes(img image.Image) []byte {
	if img == nil {
		return nil
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil
	}
	return buf.Bytes()
}

func rdSyntheticFramePNG(w, h int) []byte {
	if w <= 0 || h <= 0 {
		w, h = 160, 100
	}
	if w > 320 {
		h = max(20, h*320/w)
		w = 320
	}
	if h > 320 {
		w = max(32, w*320/h)
		h = 320
	}
	w = max(32, w)
	h = max(20, h)
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	bg := color.RGBA{R: 20, G: 26, B: 38, A: 255}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, bg)
		}
	}
	return encodeImageToPNGBytes(img)
}

func rdEncodeCurrentFramePNG(st *remoteDesktopState) []byte {
	if st == nil {
		return nil
	}
	if len(st.appShot.appShotPNG) > 0 {
		return append([]byte(nil), st.appShot.appShotPNG...)
	}
	if pngBytes := encodeImageToPNGBytes(st.appShot.appShotImg); len(pngBytes) > 0 {
		return pngBytes
	}
	var w, h int
	switch {
	case st.decoder.videoBitmap != nil:
		w, h = st.decoder.videoBitmap.Size()
	case st.decoder.jpeg != nil:
		w, h = st.decoder.jpeg.Size()
	case st.appShot.appShotBmp != nil:
		w, h = st.appShot.appShotBmp.Size()
	default:
		w, h = st.decoder.frameW, st.decoder.frameH
	}
	return rdSyntheticFramePNG(w, h)
}

func (r *Controller) sendMobilePiPSnapshot(st *remoteDesktopState, hostLabel string) {
	if r == nil || st == nil {
		return
	}
	if len(st.appShot.appShotPNG) > 0 {
		r.host.SendSnapshotToActiveSession(append([]byte(nil), st.appShot.appShotPNG...), hostLabel)
		return
	}
	if pngBytes := encodeImageToPNGBytes(st.appShot.appShotImg); len(pngBytes) > 0 {
		r.host.SendSnapshotToActiveSession(pngBytes, hostLabel)
		return
	}
	if st.client == nil {
		r.host.SendSnapshotToActiveSession(rdEncodeCurrentFramePNG(st), hostLabel)
		return
	}
	client := st.client
	gen := st.gen
	target := st.target
	var winID uint32
	if r.remoteDesktopIsAppMode(st) && st.appLib.activeAppWindow != nil && st.appLib.activeAppWindow.ID != 0 {
		winID = st.appLib.activeAppWindow.ID
	}
	tx := r.host.Msg()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var pngBytes []byte
		if winID != 0 {
			var out struct {
				PNG []byte `json:"png"`
			}
			if _, err := client.Call(ctx, "remotehost.window.snapshot", map[string]any{"window_id": winID}, &out); err == nil {
				pngBytes = out.PNG
			}
		} else if target.Kind != "" {
			opts := kongproto.RemoteHostCaptureOptions{
				Target: target,
				Mode:   kongproto.RemoteHostCaptureSnapshot,
				Codec:  kongproto.RemoteHostCodecJPEG,
				Preset: "snapshot",
			}
			var res kongproto.RemoteHostStartResult
			if _, err := client.Call(ctx, "remotehost.capture.start", opts, &res); err == nil && res.SessionID != "" {
				defer func() {
					sCtx, sCancel := context.WithTimeout(context.Background(), 2*time.Second)
					_, _ = client.Call(sCtx, "remotehost.capture.stop", map[string]any{"session_id": res.SessionID}, nil)
					sCancel()
				}()
				if stream, dErr := client.DialHostStream(ctx, res.SessionID, res.Ticket); dErr == nil {
					frame, fErr := stream.ReadFrame(ctx)
					_ = stream.Close()
					if fErr == nil && len(frame.Data) > 0 {
						if img, decErr := jpeg.Decode(bytes.NewReader(frame.Data)); decErr == nil {
							pngBytes = encodeImageToPNGBytes(img)
						}
					}
				}
			}
		}
		r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
			if len(pngBytes) > 0 {
				r.host.SendSnapshotToActiveSession(pngBytes, hostLabel)
			} else {
				r.remoteDesktopShowToastSession(cur, tx.RemoteDesktopAppSnapshotFailed())
			}
		})
	}()
}

func rdActiveSnapshotTitle(st *remoteDesktopState, tx locales.Messages) string {
	if st != nil && st.appLib.activeAppWindow != nil {
		if lbl := remoteDesktopWindowLabel(*st.appLib.activeAppWindow, ""); lbl != "" {
			return lbl
		}
	}
	if st != nil {
		if label := kit.FirstDisplayHostLabel(st.label); label != "" {
			return label
		}
	}
	return tx.RemoteDesktopTitle()
}

func (r *Controller) dispatchAppSnapshotToAgent(st *remoteDesktopState, tx locales.Messages, fromCrop bool) {
	if r == nil || st == nil {
		return
	}
	winTitle := rdActiveSnapshotTitle(st, tx)
	if r.host != nil && st.gen != 0 && mygo.App.IsReady() {
		cropImg := st.appShot.appShotImg
		cropRect := st.appShot.appShotCropRect
		pngCopy := append([]byte(nil), st.appShot.appShotPNG...)
		var fw, fh int
		switch {
		case st.decoder.videoBitmap != nil:
			fw, fh = st.decoder.videoBitmap.Size()
		case st.decoder.jpeg != nil:
			fw, fh = st.decoder.jpeg.Size()
		case st.appShot.appShotBmp != nil:
			fw, fh = st.appShot.appShotBmp.Size()
		default:
			fw, fh = st.decoder.frameW, st.decoder.frameH
		}
		remoteDesktopDismissAppScreenshot(st)
		r.enterRDFloatingPiP(st)
		go func() {
			var pngBytes []byte
			if fromCrop && cropImg != nil {
				if cropped, err := rdCropPNG(cropImg, cropRect); err == nil && len(cropped) > 0 {
					pngBytes = cropped
				}
			}
			if len(pngBytes) == 0 && len(pngCopy) > 0 {
				pngBytes = pngCopy
			}
			if len(pngBytes) == 0 && cropImg != nil {
				pngBytes = encodeImageToPNGBytes(cropImg)
			}
			if len(pngBytes) == 0 {
				pngBytes = rdSyntheticFramePNG(fw, fh)
			}
			r.host.PostHubUIUpdate(func() {
				r.host.SendSnapshotToActiveSession(pngBytes, winTitle)
			})
		}()
		return
	}
	var pngBytes []byte
	if fromCrop && st.appShot.appShotImg != nil {
		if cropped, err := rdCropPNG(st.appShot.appShotImg, st.appShot.appShotCropRect); err == nil && len(cropped) > 0 {
			pngBytes = cropped
		}
	}
	if len(pngBytes) == 0 {
		pngBytes = rdEncodeCurrentFramePNG(st)
	}
	remoteDesktopDismissAppScreenshot(st)
	r.host.SendSnapshotToActiveSession(pngBytes, winTitle)
	r.enterRDFloatingPiP(st)
}

type rdSnugOverlayArgs struct {
	p          kit.Palette
	ch         rdChromePalette
	tx         locales.Messages
	st         *remoteDesktopState
	safeTop    float32
	safeRight  float32
	safeBottom float32
	safeLeft   float32
}

// renderRDSnugScreenshotOverlays renders Snug's floating screenshot thumbnail
// (above left of Home Bar), 3s result pill, or full-screen 8-handle CropView.
func (r *Controller) renderRDSnugScreenshotOverlays(c *ui.Context, args rdSnugOverlayArgs) {
	p, tx, safeRight, safeBottom, safeLeft :=
		args.p, args.tx, args.safeRight, args.safeBottom, args.safeLeft
	st := r.remoteDesktopState()
	if st.appShot.appShotCropping && st.appShot.appShotBmp != nil {
		args.st = st
		r.renderRDSnugCropView(c, args)
		return
	}
	botOffset := max(float32(52), safeBottom+48)
	if st.appShot.appShotBmp != nil {
		leftInset := max(float32(12), safeLeft+12)
		rightInset := max(float32(12), safeRight+12)
		viewW, _ := c.Size()
		// Snug ScreenshotThumbnail: floating dark rounded card above left of Home Bar (5s)
		// paired with a 1-tap Send to Agent action that dispatches the PNG and enters PiP.
		card := ui.Row(c.Key("rd-snug-shot-card")).Absolute().
			Left(leftInset).Bottom(botOffset).
			Padding(6, 8, 6, 6).Gap(8).Radius(14).AlignItems(ui.Center).
			Background(ui.RGBA(18, 20, 26, 0.88)).Border(0.5, ui.RGBA(255, 255, 255, 0.16)).
			Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, 0.5))
		if viewW > 0 {
			card.MaxWidth(max(float32(220), viewW-leftInset-rightInset))
		}
		card.Children(func() {
			thumbBtn := ui.ButtonBase(c.Key("rd-snug-shot-thumb")).Shrink(1).MinWidth(0).Padding(2, 4).Radius(10).
				Label(tx.RemoteDesktopAppSnapshotTapToCrop())
			thumbBtn.Children(func() {
				ui.Row(c).Shrink(1).MinWidth(0).Gap(10).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Size(44, 44).Radius(8).Clip().Background(ui.Hex("#000000")).Shrink(0).Children(func() {
						ui.Image(c, st.appShot.appShotBmp).Fill().Fit(ui.Cover)
					})
					ui.Column(c).Shrink(1).MinWidth(0).Gap(2).AlignItems(ui.Start).Children(func() {
						ui.Text(c, tx.RemoteDesktopAppSnapshotCopied()).FontSize(13).FontWeight(600).TextColor(ui.Hex("#FFFFFF")).SingleLine().Ellipsis("…")
						ui.Text(c, tx.RemoteDesktopAppSnapshotTapToCrop()).FontSize(11.5).FontWeight(500).TextColor(ui.RGBA(255, 255, 255, 0.72)).SingleLine().Ellipsis("…")
					})
				})
			})
			thumbBtn.OnClick(func() {
				kit.PlayTouchHapticSelection(c)
				st.appShot.appShotGen++ // stop 5s auto-expire while cropping
				st.appShot.appShotCropping = true
				st.appShot.appShotCropRect = rdCropRect{X: 0, Y: 0, W: 1, H: 1}
				st.appShot.appShotDragHandle = rdCropHandleNone
				r.host.InvalidateAllWindows()
			})

			sendBtn := ui.ButtonBase(c.Key("rd-snug-shot-send-agent")).Height(34).Padding(0, 12).Radius(10).
				Center().Shrink(0).Background(p.Accent).Label(tx.MobileRDSnapshotSendToAgent())
			sendBtn.Children(func() {
				ui.Text(c, tx.MobileRDSnapshotSendToAgent()).FontSize(12.5).FontWeight(600).TextColor(p.AccentOnSolid).SingleLine()
			})
			sendBtn.OnClick(func() {
				kit.PlayTouchHapticSelection(c)
				r.dispatchAppSnapshotToAgent(st, tx, false)
			})
		})
		return
	}
	if st.appShot.appShotNotice != "" {
		ui.Row(c.Key("rd-snug-shot-notice")).Absolute().IgnoreInput(true).Left(16).Right(16).Bottom(botOffset).Justify(ui.Center).Children(func() {
			dotCol := p.Success
			if st.appShot.appShotNoticeIsErr {
				dotCol = p.Danger
			}
			ui.Row(c).Padding(9, 14).Gap(8).Radius(14).AlignItems(ui.Center).
				Background(ui.RGBA(18, 20, 26, 0.88)).Border(0.5, ui.RGBA(255, 255, 255, 0.16)).
				Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, 0.5)).Children(func() {
				ui.Box(c).Size(8, 8).Radius(4).Background(dotCol).Shrink(0)
				ui.Text(c, st.appShot.appShotNotice).FontSize(13).FontWeight(600).TextColor(ui.Hex("#FFFFFF")).SingleLine()
			})
		})
	}
}

func (r *Controller) renderRDSnugCropView(c *ui.Context, args rdSnugOverlayArgs) {
	p, tx, st, safeTop, safeRight, safeBottom, safeLeft :=
		args.p, args.tx, args.st, args.safeTop, args.safeRight, args.safeBottom, args.safeLeft
	viewW, viewH := c.Size()
	if viewW <= 0 || viewH <= 0 {
		return
	}
	topBarH := max(float32(52), safeTop+44)
	margin := float32(22)
	area := rdCropRect{
		X: float64(max(margin, safeLeft+margin)),
		Y: float64(topBarH + 8),
		W: float64(max(40, viewW-max(margin, safeLeft+margin)-max(margin, safeRight+margin))),
		H: float64(max(40, viewH-topBarH-8-max(margin, safeBottom+margin))),
	}
	shown := rdCropFittedRect(float64(st.appShot.appShotW), float64(st.appShot.appShotH), area)
	st.appShot.appShotShownRect = shown
	sel := rdCropViewRect(st.appShot.appShotCropRect, shown)

	ui.Box(c.Key("rd-snug-crop-root")).Absolute().Fill().Background(ui.Hex("#000000")).Children(func() {
		// Fitted full screenshot image (input-ignored so rd-crop-gesture handles all drags above).
		ui.Box(c.Key("rd-crop-img")).Absolute().IgnoreInput(true).
			Left(float32(shown.X)).Top(float32(shown.Y)).
			Size(float32(shown.W), float32(shown.H)).Children(func() {
			ui.Image(c, st.appShot.appShotBmp).Fill().Fit(ui.FillBox)
		})

		// 4 dimmed surround masks outside selection rect (Snug CropView 0.55 black).
		dim := ui.RGBA(0, 0, 0, 0.56)
		sx, sy, sw, sh := float32(sel.X), float32(sel.Y), float32(sel.W), float32(sel.H)
		if sy > 0 {
			ui.Box(c).Absolute().IgnoreInput(true).Left(0).Top(0).Size(viewW, sy).Background(dim)
		}
		if botY := sy + sh; botY < viewH {
			ui.Box(c).Absolute().IgnoreInput(true).Left(0).Top(botY).Size(viewW, viewH-botY).Background(dim)
		}
		if sx > 0 {
			ui.Box(c).Absolute().IgnoreInput(true).Left(0).Top(sy).Size(sx, sh).Background(dim)
		}
		if rightX := sx + sw; rightX < viewW {
			ui.Box(c).Absolute().IgnoreInput(true).Left(rightX).Top(sy).Size(viewW-rightX, sh).Background(dim)
		}

		// Crisp white selection outline + 8 corner/edge drag handles (Snug CropView.handles).
		ui.Box(c.Key("rd-crop-border")).Absolute().IgnoreInput(true).Left(sx).Top(sy).Size(sw, sh).
			Border(1.5, ui.RGBA(255, 255, 255, 0.92)).Shadow(0, 0, 2, 0, ui.RGBA(0, 0, 0, 0.45))

		arm := min(float32(20), min(sw/3, sh/3))
		thick := float32(3.5)
		white := ui.Hex("#FFFFFF")
		handleShadow := ui.RGBA(0, 0, 0, 0.55)
		drawHandle := func(x, y, w, h float32) {
			ui.Box(c).Absolute().IgnoreInput(true).Left(x).Top(y).Size(w, h).Radius(1.5).Background(white).Shadow(0, 0, 2, 0, handleShadow)
		}
		// 4 L-shaped corners.
		drawHandle(sx-1, sy-1, arm, thick)
		drawHandle(sx-1, sy-1, thick, arm)
		drawHandle(sx+sw-arm+1, sy-1, arm, thick)
		drawHandle(sx+sw-thick+1, sy-1, thick, arm)
		drawHandle(sx-1, sy+sh-thick+1, arm, thick)
		drawHandle(sx-1, sy+sh-arm+1, thick, arm)
		drawHandle(sx+sw-arm+1, sy+sh-thick+1, arm, thick)
		drawHandle(sx+sw-thick+1, sy+sh-arm+1, thick, arm)
		// 4 edge midpoint ticks.
		tick := min(float32(20), sw/4)
		drawHandle(sx+(sw-tick)/2, sy-1, tick, thick)
		drawHandle(sx+(sw-tick)/2, sy+sh-thick+1, tick, thick)
		tickV := min(float32(20), sh/4)
		drawHandle(sx-1, sy+(sh-tickV)/2, thick, tickV)
		drawHandle(sx+sw-thick+1, sy+(sh-tickV)/2, thick, tickV)

		// Drag-handle & background input sink sits above the image/masks and behind the top bar.
		gesture := ui.Box(c.Key("rd-crop-gesture")).Absolute().Fill().HandleInput(func(ev ui.InputEvent) bool {
			switch ev.Kind {
			case ui.InputPointerDown:
				h := rdCropHitHandle(float64(ev.X), float64(ev.Y), sel, 34)
				if h != rdCropHandleNone {
					st.appShot.appShotDragHandle = h
					st.appShot.appShotDragStart = sel
					st.appShot.appShotDragOriginX = ev.X
					st.appShot.appShotDragOriginY = ev.Y
					return true
				}
				return true
			case ui.InputPointerMove:
				if st.appShot.appShotDragHandle == rdCropHandleNone {
					return false
				}
				dx := float64(ev.X - st.appShot.appShotDragOriginX)
				dy := float64(ev.Y - st.appShot.appShotDragOriginY)
				moved := rdCropResize(st.appShot.appShotDragStart, st.appShot.appShotDragHandle, dx, dy, st.appShot.appShotShownRect, 44)
				st.appShot.appShotCropRect = rdCropUnitRect(moved, st.appShot.appShotShownRect)
				r.host.InvalidateAllWindows()
				return true
			case ui.InputPointerUp:
				if st.appShot.appShotDragHandle != rdCropHandleNone {
					st.appShot.appShotDragHandle = rdCropHandleNone
					return true
				}
			}
			return false
		})
		// Request pointer tracking so MyGo touch pan recognizer keeps crop handle drags past touchSlop.
		_, _, _ = gesture.PressedPointer()

		// Top bar: Cancel (left), Done & Send to Agent (right).
		ui.Row(c.Key("rd-crop-topbar")).Absolute().Left(0).Right(0).Top(0).Height(topBarH).
			Padding(max(8, safeTop+4), max(16, safeRight+16), 4, max(16, safeLeft+16)).
			Gap(8).AlignItems(ui.Center).Background(ui.RGBA(0, 0, 0, 0.65)).Children(func() {
			cancelBtn := ui.ButtonBase(c.Key("rd-crop-cancel")).Height(36).Padding(0, 12).Radius(10).Center().
				Label(tx.RemoteDesktopAppConfirmCancel())
			cancelBtn.Children(func() {
				ui.Text(c, tx.RemoteDesktopAppConfirmCancel()).FontSize(15).FontWeight(500).TextColor(white).SingleLine()
			})
			cancelBtn.OnClick(func() {
				kit.PlayTouchHapticLight(c)
				st.appShot.appShotCropping = false
				st.appShot.appShotGen++
				r.remoteDesktopScheduleShotExpire(st.gen, st.appShot.appShotGen, 5*time.Second)
				r.host.InvalidateAllWindows()
			})

			ui.Box(c).Grow(1)

			doneBtn := ui.ButtonBase(c.Key("rd-crop-done")).Height(36).Padding(0, 12).Radius(10).Center().
				Background(ui.RGBA(255, 255, 255, 0.18)).Border(0.5, ui.RGBA(255, 255, 255, 0.24)).
				Label(tx.RemoteDesktopAppSnapshotCropDone())
			doneBtn.Children(func() {
				ui.Text(c, tx.RemoteDesktopAppSnapshotCropDone()).FontSize(14).FontWeight(600).TextColor(white).SingleLine()
			})
			doneBtn.OnClick(func() {
				kit.PlayTouchHapticSelection(c)
				r.remoteDesktopFinishAppCrop()
			})

			sendBtn := ui.ButtonBase(c.Key("rd-crop-send-agent")).Height(36).Padding(0, 14).Radius(10).Center().
				Background(p.Accent).Label(tx.MobileRDSnapshotSendToAgent())
			sendBtn.Children(func() {
				ui.Text(c, tx.MobileRDSnapshotSendToAgent()).FontSize(14).FontWeight(600).TextColor(p.AccentOnSolid).SingleLine()
			})
			sendBtn.OnClick(func() {
				kit.PlayTouchHapticSelection(c)
				r.dispatchAppSnapshotToAgent(st, tx, true)
			})
		})
	})
}
