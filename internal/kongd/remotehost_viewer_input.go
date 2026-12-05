//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"kong/internal/kongproto"
	"sync/atomic"
	"time"
)

type remoteHostViewerWorkItem struct {
	kind        string
	leaseID     string
	text        string
	imagePNGB64 string
	events      []kongproto.RemoteHostInputEvent
	// enqueuedAt marks when the viewer accepted an input batch, so the summary
	// can separate queue wait from injection time.
	enqueuedAt time.Time
}

type remoteHostViewerLimitsReq struct {
	maxFPS        int
	maxBitrateBps int
	scale         float64
}

type viewerControlWork struct {
	workCh      chan remoteHostViewerWorkItem
	limitsCh    chan remoteHostViewerLimitsReq
	clipGetBusy atomic.Bool
}

func newViewerControlWork() viewerControlWork {
	return viewerControlWork{
		workCh:   make(chan remoteHostViewerWorkItem, 128),
		limitsCh: make(chan remoteHostViewerLimitsReq, 1),
	}
}

func (v *remoteHostViewer) startControlLoops() {
	if v.controlWork.workCh != nil {
		go v.controlWorkLoop()
	}
	if v.controlWork.limitsCh != nil {
		go v.limitsWorkLoop()
	}
}

func (v *remoteHostViewer) controlWorkLoop() {
	for {
		select {
		case <-v.closed:
			return
		case item := <-v.controlWork.workCh:
			switch item.kind {
			case "clipboard.set":
				v.handleClipboardSetWork(item)
			case "input":
				v.handleInputWork(item)
			}
		}
	}
}

func (v *remoteHostViewer) limitsWorkLoop() {
	for {
		select {
		case <-v.closed:
			return
		case req := <-v.controlWork.limitsCh:
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = v.mgr.SetViewerPreferenceLimits(ctx, v.sessionID, req.maxFPS, req.maxBitrateBps, req.scale)
			cancel()
		}
	}
}

func (v *remoteHostViewer) enqueueLimits(maxFPS, maxBitrateBps int, scale float64) {
	ch := v.controlWork.limitsCh
	if ch == nil {
		return
	}
	req := remoteHostViewerLimitsReq{
		maxFPS:        maxFPS,
		maxBitrateBps: maxBitrateBps,
		scale:         scale,
	}
	// Replace any stale pending limits request so the latest viewer tier wins.
	select {
	case <-ch:
	default:
	}
	select {
	case ch <- req:
	default:
	}
}

func (v *remoteHostViewer) enqueueWork(item remoteHostViewerWorkItem) {
	ch := v.controlWork.workCh
	if ch == nil {
		return
	}
	if item.kind == "input" && item.enqueuedAt.IsZero() {
		item.enqueuedAt = time.Now()
	}
	select {
	case ch <- item:
	case <-v.closed:
	}
}

func (v *remoteHostViewer) triggerClipboardGet() {
	if !v.controlWork.clipGetBusy.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer v.controlWork.clipGetBusy.Store(false)
		select {
		case <-v.closed:
			return
		default:
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		snap, err := v.mgr.GetClipboard(ctx, v.subject, v.sessionID, -1)
		cancel()
		if err != nil || (snap.Text == "" && len(snap.ImagePNG) == 0) {
			return
		}
		outPayload := map[string]string{
			"type": "clipboard.update", "session_id": v.sessionID,
		}
		v.mu.Lock()
		v.lastClipCount = snap.ChangeCount
		if snap.Text != "" {
			v.lastClipPushed = snap.Text
			outPayload["text"] = snap.Text
		}
		if len(snap.ImagePNG) > 0 && len(snap.ImagePNG) <= 700*1024 {
			v.lastClipImgHash = remoteHostClipboardImageDigest(snap.ImagePNG)
			outPayload["image_png_b64"] = base64.StdEncoding.EncodeToString(snap.ImagePNG)
		}
		v.mu.Unlock()
		out, _ := json.Marshal(outPayload)
		_ = v.writeText(out)
	}()
}

func (v *remoteHostViewer) advanceFastMoveSeq(seq int64) {
	if seq <= 0 {
		return
	}
	// Advance fastMoveSeq immediately as the reliable WS input arrives so older
	// in-flight QUIC datagrams (seq <= wsSeq) never overtake clicks/drags.
	wsSeq := uint32(seq)
	v.fastMove.fastMoveMu.Lock()
	if !v.fastMove.hasFastSeq || int32(wsSeq-v.fastMove.fastMoveSeq) > 0 {
		v.fastMove.fastMoveSeq = wsSeq
		v.fastMove.hasFastSeq = true
	}
	fch := v.fastMove.fastMoveCh
	v.fastMove.fastMoveMu.Unlock()
	if fch != nil {
		select {
		case item := <-fch:
			if int32(item.seq-wsSeq) > 0 {
				select {
				case fch <- item:
				default:
				}
			}
		default:
		}
	}
}

func (v *remoteHostViewer) handleClipboardSetWork(item remoteHostViewerWorkItem) {
	if item.imagePNGB64 != "" {
		if rawImg, dErr := base64.StdEncoding.DecodeString(item.imagePNGB64); dErr == nil && len(rawImg) > 0 {
			imgDigest := remoteHostClipboardImageDigest(rawImg)
			v.mu.Lock()
			v.lastClipImgHash = imgDigest
			v.mu.Unlock()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			err := v.mgr.SetClipboardImage(ctx, v.subject, v.sessionID, item.leaseID, rawImg)
			cancel()
			if err != nil {
				if apiErr, ok := err.(*kongproto.APIError); ok && apiErr.Code == kongproto.ErrCodeControlLeaseRequired {
					v.SendControlReleased(item.leaseID, "expired")
				}
			}
		}
		return
	}
	v.mu.Lock()
	v.lastClipPushed = item.text
	v.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	err := v.mgr.SetClipboard(ctx, v.subject, v.sessionID, item.leaseID, item.text)
	cancel()
	if err != nil {
		if apiErr, ok := err.(*kongproto.APIError); ok {
			if apiErr.Code == kongproto.ErrCodeControlLeaseRequired {
				v.SendControlReleased(item.leaseID, "expired")
			} else if remoteHostInputErrorIsFatal(apiErr.Code) {
				v.SendError(apiErr)
			}
		}
	}
}

func (v *remoteHostViewer) handleInputWork(item remoteHostViewerWorkItem) {
	inStart := time.Now()
	if !item.enqueuedAt.IsZero() {
		queueUs := inStart.Sub(item.enqueuedAt).Microseconds()
		v.mu.Lock()
		if queueUs > v.diag.inputQueueUsMax {
			v.diag.inputQueueUsMax = queueUs
		}
		v.mu.Unlock()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	err := v.mgr.SendInput(ctx, v.subject, v.sessionID, item.leaseID, item.events)
	cancel()
	v.logSlowInput(time.Since(inStart), len(item.events), remoteHostInputFirstKind(item.events))
	if err == nil {
		return
	}
	v.mu.Lock()
	shouldLog := time.Since(v.lastInputErrLog) >= time.Second
	if shouldLog {
		v.lastInputErrLog = time.Now()
	}
	v.mu.Unlock()
	if apiErr, ok := err.(*kongproto.APIError); ok {
		if shouldLog && v.mgr.logger != nil {
			v.mgr.logger.Printf("input rejected: session=%s code=%s message=%s", v.sessionID, apiErr.Code, apiErr.Message)
		}
		if apiErr.Code == kongproto.ErrCodeControlLeaseRequired {
			v.SendControlReleased(item.leaseID, "expired")
		} else if remoteHostInputErrorIsFatal(apiErr.Code) {
			v.SendError(apiErr)
		}
	} else if shouldLog && v.mgr.logger != nil {
		v.mgr.logger.Printf("input rejected: session=%s err=%v", v.sessionID, err)
	}
}
