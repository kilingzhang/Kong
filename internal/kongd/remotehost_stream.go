//go:build !ios && !android

package kongd

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/meshconn"
	"kong/internal/transport/remotertp"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const remoteHostStreamQueueFrames = 24
const remoteHostStreamQueueBytes = 16 << 20

func remoteHostClipboardImageDigest(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

type remoteHostFastMove struct {
	seq uint32
	ev  kongproto.RemoteHostInputEvent
}

// remoteHostViewer is one media connection for one viewer session.
type remoteHostViewer struct {
	mgr             *RemoteHostManager
	sessionID       string
	subject         remoteHostSubject
	ws              *kongrpc.WSConn
	wsWriteMu       sync.Mutex
	rtp             *remotertp.RemoteHostRTPSender
	q               chan kongproto.RemoteHostFrame
	audioQ          chan kongproto.RemoteHostFrame
	closed          chan struct{}
	once            sync.Once
	mu              sync.Mutex
	qBytes          int64
	waitIDR         bool
	frameID         uint64
	lastClipPushed  string
	lastClipImgHash string
	lastCursorShape string
	lastCursorQX    int
	lastCursorQY    int
	lastCursorVis   bool
	lastClipCount   int64
	lastInputErrLog time.Time
	lastKeyframeReq time.Time
	kfPending       bool
	lastDec         remotertp.StreamProtectionDecision
	lastCaptureUs   int64
	lastEncodeUs    int64
	fastMove        viewerFastMoveQueue
	controlWork     viewerControlWork
	diag            viewerDiagState
}

type viewerFastMoveQueue struct {
	fastMoveMu  sync.Mutex
	fastMoveSeq uint32
	hasFastSeq  bool
	fastMoveCh  chan remoteHostFastMove
}

func newRemoteHostViewer(mgr *RemoteHostManager, sessionID string, subj remoteHostSubject, ws *kongrpc.WSConn) *remoteHostViewer {
	return &remoteHostViewer{
		mgr:           mgr,
		sessionID:     sessionID,
		subject:       subj,
		ws:            ws,
		q:             make(chan kongproto.RemoteHostFrame, remoteHostStreamQueueFrames),
		audioQ:        make(chan kongproto.RemoteHostFrame, 16),
		closed:        make(chan struct{}),
		lastClipCount: -1,
		controlWork:   newViewerControlWork(),
	}
}

func (v *remoteHostViewer) writeText(payload []byte) error {
	if v.ws == nil {
		return nil
	}
	v.wsWriteMu.Lock()
	defer v.wsWriteMu.Unlock()
	return v.ws.WriteText(payload)
}

func (v *remoteHostViewer) writeBinary(payload []byte) error {
	if v.ws == nil {
		return nil
	}
	v.wsWriteMu.Lock()
	defer v.wsWriteMu.Unlock()
	return v.ws.WriteBinary(payload)
}

func (v *remoteHostViewer) writePing() error {
	if v.ws == nil {
		return nil
	}
	v.wsWriteMu.Lock()
	defer v.wsWriteMu.Unlock()
	return v.ws.Ping()
}

// SendFrame enqueues one frame without ever blocking capture.
func (v *remoteHostViewer) SendFrame(frame kongproto.RemoteHostFrame) {
	select {
	case <-v.closed:
		return
	default:
	}
	if frame.Codec.IsAudio() {
		select {
		case v.audioQ <- frame:
		default:
			select {
			case <-v.audioQ:
			default:
			}
			select {
			case v.audioQ <- frame:
			default:
			}
		}
		return
	}
	v.mu.Lock()
	if frame.Keyframe {
		v.waitIDR = false
	} else if v.waitIDR && frame.Codec.IsVideo() {
		v.mu.Unlock()
		return
	}
	if frame.Timing.CaptureDelayUs > 0 {
		v.lastCaptureUs = frame.Timing.CaptureDelayUs
	}
	if frame.Timing.EncodeDelayUs > 0 {
		v.lastEncodeUs = frame.Timing.EncodeDelayUs
	}
	var (
		emitDrop  bool
		dropTotal uint64
	)
	noteDrop := func() {
		logIt, total := v.noteQueueDropLocked(time.Now())
		if logIt {
			emitDrop = true
			dropTotal = total
		}
	}
	var needKeyframe bool
	purged := 0
	fits := len(v.q) < cap(v.q) && v.qBytes+int64(len(frame.Data)) <= remoteHostStreamQueueBytes
	if !fits {
		// The viewer fell behind, so the client can no longer decode anything
		// already queued. Purge the queue instead of spending encoder time and
		// bandwidth on stale frames ahead of the next IDR.
		purgedVideo := false
		for len(v.q) > 0 {
			old := <-v.q
			v.qBytes -= int64(len(old.Data))
			purgedVideo = purgedVideo || old.Codec.IsVideo()
			purged++
			noteDrop()
		}
		if purged > 0 {
			v.diag.qPurged += uint64(purged)
		}
		if frame.Codec.IsVideo() && !frame.Keyframe {
			v.waitIDR = true
			needKeyframe = true
			noteDrop()
		} else if purgedVideo && !frame.Keyframe {
			v.waitIDR = true
			needKeyframe = true
		}
	}
	dropped := needKeyframe && frame.Codec.IsVideo() && !frame.Keyframe
	if !dropped {
		select {
		case v.q <- frame:
			v.qBytes += int64(len(frame.Data))
			if n := len(v.q); n > v.diag.qMaxLen {
				v.diag.qMaxLen = n
			}
			if v.qBytes > v.diag.qMaxBytes {
				v.diag.qMaxBytes = v.qBytes
			}
		default:
			if frame.Codec.IsVideo() {
				v.waitIDR = true
				needKeyframe = true
			}
			noteDrop()
		}
	}
	if emitDrop {
		v.emitQueueDrop(len(v.q), v.qBytes, v.waitIDR, dropTotal, purged)
	}
	v.mu.Unlock()
	if needKeyframe {
		v.requestKeyframe("qdrop")
	}
}

// keyframeLeftQueue clears the in-flight keyframe marker once a keyframe has
// been handed to the transport, so later loss requests are honored again.
func (v *remoteHostViewer) keyframeLeftQueue(frame kongproto.RemoteHostFrame) {
	if !frame.Keyframe {
		return
	}
	v.mu.Lock()
	v.kfPending = false
	if !v.diag.kfWaitStart.IsZero() {
		if waitUs := time.Since(v.diag.kfWaitStart).Microseconds(); waitUs > v.diag.kfWaitUsMax {
			v.diag.kfWaitUsMax = waitUs
		}
		v.diag.kfWaitStart = time.Time{}
	}
	v.mu.Unlock()
}

// remoteHostKeyframePendingLimit bounds how long one honored keyframe request
// stays in flight. Asking again before that IDR has left the queue only stacks
// redundant IDRs, but a stalled encoder must not block recovery forever.
func remoteHostKeyframePendingLimit(rttMs int64) time.Duration {
	limit := 3 * time.Duration(rttMs) * time.Millisecond
	if limit < time.Second {
		limit = time.Second
	}
	if limit > 2500*time.Millisecond {
		limit = 2500 * time.Millisecond
	}
	return limit
}

func (v *remoteHostViewer) requestKeyframe(source string) {
	v.mu.Lock()
	rtpSender := v.rtp
	v.mu.Unlock()

	throttle := 300 * time.Millisecond
	var rttMs int64
	if rtpSender != nil {
		if rttMs = rtpSender.LastRTTMs(); rttMs > 0 {
			rttDur := time.Duration(rttMs) * time.Millisecond
			if rttDur > throttle {
				throttle = rttDur
			}
			if throttle > 900*time.Millisecond {
				throttle = 900 * time.Millisecond
			}
		}
	}

	v.mu.Lock()
	now := time.Now()
	if v.kfPending && now.Sub(v.lastKeyframeReq) < remoteHostKeyframePendingLimit(rttMs) {
		v.diag.kfReqSuppressed++
		v.mu.Unlock()
		return
	}
	if !v.lastKeyframeReq.IsZero() && now.Sub(v.lastKeyframeReq) < throttle {
		v.mu.Unlock()
		return
	}
	v.lastKeyframeReq = now
	v.kfPending = true
	v.diag.kfWaitStart = now
	v.noteKeyframeReqLocked(source)
	v.mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = v.mgr.RequestKeyframe(ctx, v.sessionID)
	}()
}

// SendError tells the client why the stream stopped.
func (v *remoteHostViewer) SendError(apiErr *kongproto.APIError) {
	if apiErr == nil || v.ws == nil {
		return
	}
	payload, _ := json.Marshal(map[string]string{
		"type": "stream.error", "code": apiErr.Code, "message": apiErr.Message,
	})
	_ = v.writeText(payload)
}

// SendControlReleased informs the client that its control lease ended (e.g.
// idle timeout or revocation) without tearing down the video stream.
func (v *remoteHostViewer) SendControlReleased(leaseID, reason string) {
	if v == nil || v.ws == nil {
		return
	}
	payload, _ := json.Marshal(map[string]string{
		"type": "control.released", "session_id": v.sessionID, "lease_id": leaseID, "reason": reason,
	})
	_ = v.writeText(payload)
}

// Close stops the viewer. Safe to call from any goroutine.
func (v *remoteHostViewer) Close(reason string) {
	v.once.Do(func() {
		v.logStreamDetached(reason)
		close(v.closed)
		if v.rtp != nil {
			v.rtp.Close()
		}
		if v.ws == nil {
			return
		}
		payload, _ := json.Marshal(map[string]string{"type": "stream.end", "session_id": v.sessionID, "reason": reason})
		_ = v.writeText(payload)
		_ = v.ws.CloseWithStatus(kongproto.WSCloseNormal, "session ended")
	})
}

// closeAfterError tears down viewer loops and transport immediately after
// stream.error has already been written, avoiding synchronous close frames inside
// locks or on unbuffered pipes.
func (v *remoteHostViewer) closeAfterError() {
	v.once.Do(func() {
		v.logStreamDetached("error")
		close(v.closed)
		if v.rtp != nil {
			v.rtp.Close()
		}
		if v.ws != nil {
			_ = v.ws.ForceClose()
		}
	})
}

func (v *remoteHostViewer) writeLoop(cfg remotertp.RemoteHostStreamConfigMessage) {
	defer v.Close("write_failed")
	raw, _ := json.Marshal(cfg)
	if err := v.writeText(raw); err != nil {
		return
	}
	lastCfg := cfg
	ready, _ := json.Marshal(map[string]string{"type": "stream.ready", "session_id": v.sessionID})
	if err := v.writeText(ready); err != nil {
		return
	}
	idle := time.NewTicker(20 * time.Second)
	defer idle.Stop()

	// Run cursor and clipboard polling on a dedicated goroutine so host MainActor
	// RPCs never stall video frame transmission or overflow the video queue.
	if kongproto.RemoteHostCodec(cfg.Codec).IsVideo() {
		go v.metaLoop()
	}

	sendVideo := func(frame kongproto.RemoteHostFrame) bool {
		v.mu.Lock()
		v.qBytes -= int64(len(frame.Data))
		v.frameID++
		frameID := v.frameID
		v.diag.framesSent++
		v.diag.bytesSent += uint64(len(frame.Data))
		if frame.Keyframe {
			v.diag.keyframesSent++
		}
		v.mu.Unlock()
		if nextCfg, ok := remoteHostNextStreamConfig(lastCfg, v.sessionID, frame); ok {
			cfgRaw, _ := json.Marshal(nextCfg)
			if err := v.writeText(cfgRaw); err != nil {
				return false
			}
			lastCfg = nextCfg
		}
		// On Iroh QUIC connections, video frames fly over unreliable QUIC
		// datagrams through Pion RTP + GCC/TWCC/NACK so they never block
		// input events or suffer TCP/WebSocket head-of-line stalls.
		if v.rtp != nil && frame.Codec.IsVideo() {
			if err := v.rtp.SendFrame(frame); err != nil {
				return false
			}
			v.keyframeLeftQueue(frame)
			return true
		}
		chunks, err := remotertp.SplitRemoteHostFrame(remotertp.RemoteHostFrameSpec{
			SessionID: v.sessionID,
			FrameID:   frameID,
			Codec:     frame.Codec,
			Keyframe:  frame.Keyframe,
			Width:     frame.Width,
			Height:    frame.Height,
			PTSMicros: frame.PTSMicros,
		}, frame.Data)
		if err != nil {
			v.SendError(kongproto.RemoteHostAPIError(kongproto.ErrCodeTargetNotFound, "The frame could not be encoded for this connection."))
			return false
		}
		for _, chunk := range chunks {
			if err := v.writeBinary(chunk); err != nil {
				return false
			}
		}
		v.keyframeLeftQueue(frame)
		if frame.Codec == kongproto.RemoteHostCodecJPEG {
			// Snapshot sessions deliver exactly one frame.
			if sess := v.mgr.session(v.sessionID); sess != nil && sess.mode == kongproto.RemoteHostCaptureSnapshot {
				return false
			}
		}
		return true
	}

	sendAudio := func(aFrame kongproto.RemoteHostFrame) bool {
		if v.rtp != nil && v.rtp.SendAudio(aFrame) == nil {
			return true
		}
		v.mu.Lock()
		v.frameID++
		frameID := v.frameID
		v.mu.Unlock()
		chunks, err := remotertp.SplitRemoteHostFrame(remotertp.RemoteHostFrameSpec{
			SessionID: v.sessionID,
			FrameID:   frameID,
			Codec:     aFrame.Codec,
			Keyframe:  true,
			Width:     aFrame.Width,
			Height:    aFrame.Height,
			PTSMicros: aFrame.PTSMicros,
		}, aFrame.Data)
		if err != nil {
			return true
		}
		for _, chunk := range chunks {
			if err := v.writeBinary(chunk); err != nil {
				return false
			}
		}
		return true
	}

	for {
		// Prioritize low-rate audio packets ahead of queued video frames so
		// video backpressure never delays or starves audio playback.
		select {
		case <-v.closed:
			return
		case aFrame := <-v.audioQ:
			if !sendAudio(aFrame) {
				return
			}
			continue
		default:
		}

		select {
		case <-v.closed:
			return
		case aFrame := <-v.audioQ:
			if !sendAudio(aFrame) {
				return
			}
		case frame := <-v.q:
			if !sendVideo(frame) {
				return
			}
		case <-idle.C:
			if err := v.writePing(); err != nil {
				return
			}
		}
	}
}

func (v *remoteHostViewer) metaLoop() {
	isDisplay := true
	if sess := v.mgr.session(v.sessionID); sess != nil && sess.target.Kind != "display" {
		isDisplay = false
	}
	var cursorCh <-chan time.Time
	if isDisplay {
		cursorTick := time.NewTicker(120 * time.Millisecond)
		defer cursorTick.Stop()
		cursorCh = cursorTick.C
	}
	clipTick := time.NewTicker(900 * time.Millisecond)
	defer clipTick.Stop()
	summaryTick := time.NewTicker(10 * time.Second)
	defer summaryTick.Stop()

	for {
		select {
		case <-v.closed:
			return
		case <-summaryTick.C:
			v.logStreamSummary()
			v.logCaptureDiag()
		case <-cursorCh:
			ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			cur, err := v.mgr.CursorState(ctx, v.sessionID)
			cancel()
			if err != nil || cur.Shape == "" {
				continue
			}
			qx := int(cur.X * 1000)
			qy := int(cur.Y * 1000)
			v.mu.Lock()
			changed := cur.Shape != v.lastCursorShape || qx != v.lastCursorQX || qy != v.lastCursorQY || cur.Visible != v.lastCursorVis
			if changed {
				v.lastCursorShape = cur.Shape
				v.lastCursorQX = qx
				v.lastCursorQY = qy
				v.lastCursorVis = cur.Visible
			}
			v.mu.Unlock()
			if changed {
				msg, _ := json.Marshal(map[string]any{
					"type": "cursor.shape", "session_id": v.sessionID,
					"shape": cur.Shape, "x": cur.X, "y": cur.Y, "visible": cur.Visible,
				})
				if err := v.writeText(msg); err != nil {
					return
				}
			}
		case <-clipTick.C:
			v.mu.Lock()
			lastCount := v.lastClipCount
			v.mu.Unlock()
			ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
			snap, err := v.mgr.GetClipboard(ctx, v.subject, v.sessionID, lastCount)
			cancel()
			if err != nil {
				continue
			}
			if !snap.Changed {
				if snap.ChangeCount >= 0 {
					v.mu.Lock()
					v.lastClipCount = snap.ChangeCount
					v.mu.Unlock()
				}
				continue
			}
			const remoteHostMaxInlineClipboardPNGBytes = 700 * 1024
			imgDigest := ""
			if lastCount >= 0 && len(snap.ImagePNG) > 0 && len(snap.ImagePNG) <= remoteHostMaxInlineClipboardPNGBytes {
				imgDigest = remoteHostClipboardImageDigest(snap.ImagePNG)
			}
			v.mu.Lock()
			v.lastClipCount = snap.ChangeCount
			sendText := lastCount >= 0 && snap.Text != "" && snap.Text != v.lastClipPushed
			sendImg := imgDigest != "" && imgDigest != v.lastClipImgHash
			if sendText {
				v.lastClipPushed = snap.Text
			}
			if sendImg {
				v.lastClipImgHash = imgDigest
			}
			v.mu.Unlock()
			imgB64 := ""
			if sendImg {
				imgB64 = base64.StdEncoding.EncodeToString(snap.ImagePNG)
			}
			if sendText || sendImg {
				payload := map[string]string{
					"type": "clipboard.update", "session_id": v.sessionID,
				}
				if sendText {
					payload["text"] = snap.Text
				}
				if sendImg {
					payload["image_png_b64"] = imgB64
				}
				msg, _ := json.Marshal(payload)
				if err := v.writeText(msg); err != nil {
					return
				}
			}
		}
	}
}

// remoteHostNextStreamConfig decides whether a frame needs a fresh stream.config
// first. A viewer joins before the encoder has produced its first AVCC/HVCC,
// and subsequent non-keyframes carry none, so the config must be re-sent when
// a keyframe finally supplies a decoder configuration or the encoded size
// changes. The returned config is always written before the frame it belongs
// to, preserving any negotiated media transport metadata.
func remoteHostNextStreamConfig(last remotertp.RemoteHostStreamConfigMessage, sessionID string, frame kongproto.RemoteHostFrame) (remotertp.RemoteHostStreamConfigMessage, bool) {
	if !frame.Codec.IsVideo() {
		return remotertp.RemoteHostStreamConfigMessage{}, false
	}
	avccB64 := last.AVCC
	if len(frame.AVCC) > 0 {
		avccB64 = base64.StdEncoding.EncodeToString(frame.AVCC)
	}
	if avccB64 == "" {
		// No decoder configuration yet: sending frames early is harmless, the
		// client drops them until the first keyframe brings one.
		return remotertp.RemoteHostStreamConfigMessage{}, false
	}
	w, h := frame.Width, frame.Height
	if w <= 0 {
		w = last.Width
	}
	if h <= 0 {
		h = last.Height
	}
	if avccB64 == last.AVCC && w == last.Width && h == last.Height && string(frame.Codec) == last.Codec {
		return remotertp.RemoteHostStreamConfigMessage{}, false
	}
	next := last
	next.Type = "stream.config"
	next.SessionID = sessionID
	next.Codec = string(frame.Codec)
	next.Width = w
	next.Height = h
	next.AVCC = avccB64
	return next, true
}

func (m *RemoteHostManager) session(sessionID string) *remoteHostSession {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sessions[sessionID]
}

func (v *remoteHostViewer) readLoop() {
	defer v.Close("read_end")
	v.startControlLoops()
	for {
		op, payload, err := v.ws.ReadMessage()
		if err != nil {
			return
		}
		if op != kongrpc.WsOpText {
			continue
		}
		var msg struct {
			Type          string                           `json:"type"`
			SessionID     string                           `json:"session_id"`
			LeaseID       string                           `json:"lease_id"`
			Seq           int64                            `json:"seq"`
			T             int64                            `json:"t"`
			Telemetry     bool                             `json:"telemetry"`
			MaxFPS        int                              `json:"max_fps"`
			MaxBitrateBps int                              `json:"max_bitrate_bps"`
			Scale         float64                          `json:"scale"`
			Text          string                           `json:"text"`
			ImagePNGB64   string                           `json:"image_png_b64"`
			Events        []kongproto.RemoteHostInputEvent `json:"events"`
		}
		if json.Unmarshal(payload, &msg) != nil {
			continue
		}
		switch msg.Type {
		case "stream.ping":
			pong := map[string]any{
				"type": "stream.pong", "session_id": v.sessionID, "t": msg.T,
			}
			if msg.Telemetry {
				pong["telemetry"] = v.telemetrySnapshot()
			}
			out, _ := json.Marshal(pong)
			_ = v.writeText(out)
		case "stream.limits":
			if msg.SessionID != v.sessionID {
				continue
			}
			v.enqueueLimits(msg.MaxFPS, msg.MaxBitrateBps, msg.Scale)
		case "stream.request_keyframe":
			if msg.SessionID != v.sessionID {
				continue
			}
			v.requestKeyframe("ws")
		case "clipboard.set":
			if msg.SessionID != v.sessionID {
				continue
			}
			v.enqueueWork(remoteHostViewerWorkItem{
				kind:        "clipboard.set",
				leaseID:     msg.LeaseID,
				text:        msg.Text,
				imagePNGB64: msg.ImagePNGB64,
			})
		case "clipboard.get":
			if msg.SessionID != v.sessionID {
				continue
			}
			v.triggerClipboardGet()
		case "input":
			if msg.SessionID != v.sessionID {
				continue
			}
			v.advanceFastMoveSeq(msg.Seq)
			v.enqueueWork(remoteHostViewerWorkItem{
				kind:    "input",
				leaseID: msg.LeaseID,
				events:  msg.Events,
			})
		}
	}
}

// remoteHostInputErrorIsFatal distinguishes explicit auth/session revocation from
// transient per-event input rejections, which must never tear down the video stream.
func remoteHostInputErrorIsFatal(code string) bool {
	switch code {
	case kongproto.ErrCodeRemoteDisabled, kongproto.ErrCodeDesktopIdentityRequired, kongproto.ErrCodeSessionExpired, kongproto.ErrCodeInvalidTicket:
		return true
	default:
		return false
	}
}

// handleHostStream authenticates, consumes the one-time ticket and attaches one
// viewer to its session. Over Iroh QUIC connections, video is automatically
// upgraded to Pion RTP/GCC/TWCC/NACK over unreliable QUIC datagrams while this
// WebSocket stream serves isolated reliable control and input events.
func (s *Server) handleHostStream(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", 405)
		return
	}
	mgr := s.remoteHost
	if mgr == nil {
		writeJSON(w, 501, map[string]string{"error": "remote host desktop is not available"})
		return
	}
	sessionID := strings.TrimSpace(r.URL.Query().Get("session_id"))
	ticket := strings.TrimSpace(r.URL.Query().Get("ticket"))
	wantIrohRTP := strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("media")), "iroh_rtp")
	var clientSessionTag uint32
	if rawTag := strings.TrimSpace(r.URL.Query().Get("tag")); rawTag != "" {
		if parsed, pErr := strconv.ParseUint(rawTag, 16, 32); pErr == nil && parsed != 0 {
			clientSessionTag = uint32(parsed)
		}
	}
	subj := mgr.Subject(principalFromContext(r.Context()))
	if err := mgr.ConsumeTicket(sessionID, ticket, subj); err != nil {
		writeAPIError(w, err)
		return
	}
	meshconn.SetIrohStreamPriorityFromContext(r.Context(), meshconn.IrohStreamPriorityInteractive)
	ws, err := kongrpc.UpgradeWebSocketWithOptions(w, r, kongrpc.WsUpgradeOptions{
		AllowedSubprotocols: []string{kongproto.RemoteHostProtocol},
		AllowedOrigins:      s.cfg.WebSocketOriginPatterns,
		Principal:           principalFromContext(r.Context()),
		DisableCompression:  true,
	})
	if err != nil {
		return
	}
	if ws.Subprotocol() != kongproto.RemoteHostProtocol {
		_ = ws.CloseWithStatus(kongproto.WSCloseProtocolError, "subprotocol kong.remotehost.v1 required")
		return
	}
	viewer := newRemoteHostViewer(mgr, sessionID, subj, ws)
	if err := mgr.AttachViewer(viewer); err != nil {
		viewer.SendError(err.(*kongproto.APIError))
		_ = ws.CloseWithStatus(kongproto.WSClosePolicyViolation, "remotehost session rejected")
		return
	}
	cfg, _ := mgr.EncoderConfig(sessionID)
	initialRelay := false
	initialRTTMs := int64(0)
	initialBitrate := 0
	if wantIrohRTP && kongproto.RemoteHostCodec(cfg.Codec).IsVideo() {
		if hub := meshconn.IrohDatagramHubFromContext(r.Context()); hub != nil {
			if maxPayload := hub.MaxPayloadSize(); maxPayload >= remotertp.RemoteHostRTPMinDatagramMTU {
				if pi, ok := hub.PathInfo(); ok {
					initialRelay = pi.PathKind == "relay"
					initialRTTMs = pi.RTTMs
					initialBitrate = remotertp.RemoteHostInitialBitrateForPath(pi.RTTMs, initialRelay)
				}
				fastMoveCh := make(chan remoteHostFastMove, 1)
				viewer.fastMove.fastMoveMu.Lock()
				viewer.fastMove.fastMoveCh = fastMoveCh
				viewer.fastMove.fastMoveMu.Unlock()
				go func() {
					for {
						select {
						case <-viewer.closed:
							return
						case item := <-fastMoveCh:
							viewer.fastMove.fastMoveMu.Lock()
							stale := viewer.fastMove.hasFastSeq && int32(item.seq-viewer.fastMove.fastMoveSeq) < 0
							viewer.fastMove.fastMoveMu.Unlock()
							if stale {
								continue
							}
							inStart := time.Now()
							ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
							_ = mgr.SendInputFastMouseMove(ctx, subj, sessionID, item.ev)
							cancel()
							viewer.logSlowInput(time.Since(inStart), 1, "mouse_move")
						}
					}
				}()
				rtpSender, rErr := remotertp.NewRemoteHostRTPSender(remotertp.RemoteHostRTPSenderConfig{
					SessionID:      sessionID,
					Codec:          kongproto.RemoteHostCodec(cfg.Codec),
					Hub:            hub,
					SessionTag:     clientSessionTag,
					MaxPayload:     maxPayload,
					InitialBitrate: initialBitrate,
					IsRelay:        initialRelay,
					OnPLI:          func() { viewer.requestKeyframe("pli") },
					OnAdapt: func(dec remotertp.StreamProtectionDecision) {
						viewer.setLastDecision(dec)
						viewer.logAdaptDecision(dec)
						ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
						defer cancel()
						_ = mgr.SetStreamLimits(ctx, sessionID, dec)
					},
					OnInput: func(payload []byte) {
						seq, ev, ok := remotertp.DecodeFastMouseMoveDatagram(payload)
						if !ok {
							return
						}
						viewer.fastMove.fastMoveMu.Lock()
						if viewer.fastMove.hasFastSeq && int32(seq-viewer.fastMove.fastMoveSeq) <= 0 {
							viewer.fastMove.fastMoveMu.Unlock()
							return
						}
						viewer.fastMove.fastMoveSeq = seq
						viewer.fastMove.hasFastSeq = true
						viewer.fastMove.fastMoveMu.Unlock()
						// Coalesce to newest pointer coordinate without ever blocking datagram read.
						select {
						case <-fastMoveCh:
						default:
						}
						select {
						case fastMoveCh <- remoteHostFastMove{seq: seq, ev: ev}:
						default:
						}
					},
				})
				if rErr == nil {
					viewer.rtp = rtpSender
					// Push the RTT-aware starting budget to the encoder before the
					// first keyframe so a slow link never sees the full-quality
					// default burst while waiting for congestion feedback.
					initDec := rtpSender.InitialDecision()
					initialBitrate = initDec.VideoBitrateBps
					viewer.setLastDecision(initDec)
					initCtx, initCancel := context.WithTimeout(context.Background(), 2*time.Second)
					_ = mgr.SetStreamLimits(initCtx, sessionID, initDec)
					initCancel()
					cfg.Transport = "iroh_rtp"
					cfg.SessionTag = rtpSender.SessionTag()
					cfg.SSRC = rtpSender.SSRC()
					cfg.PayloadType = rtpSender.PayloadType()
					cfg.MaxDatagram = maxPayload
				}
			}
		}
	}
	viewer.logStreamAttached(cfg, initialRelay, initialRTTMs, initialBitrate)
	go viewer.readLoop()
	viewer.writeLoop(cfg)
	mgr.DetachViewer(viewer)
}

func (v *remoteHostViewer) setLastDecision(dec remotertp.StreamProtectionDecision) {
	if v == nil {
		return
	}
	v.mu.Lock()
	v.lastDec = dec
	v.mu.Unlock()
}

func (v *remoteHostViewer) lastDecisionBitrate() int {
	if v == nil {
		return 0
	}
	v.mu.Lock()
	bps := v.lastDec.VideoBitrateBps
	v.mu.Unlock()
	return bps
}

func (v *remoteHostViewer) telemetrySnapshot() kongproto.RemoteHostStreamTelemetry {
	if v == nil {
		return kongproto.RemoteHostStreamTelemetry{}
	}
	v.mu.Lock()
	dec := v.lastDec
	capUs := v.lastCaptureUs
	encUs := v.lastEncodeUs
	rtpSender := v.rtp
	v.mu.Unlock()
	if rtpSender != nil {
		snap := rtpSender.TelemetrySnapshot(dec)
		if snap.CaptureDelayUs == 0 && capUs > 0 {
			snap.CaptureDelayUs = capUs
		}
		if snap.EncodeDelayUs == 0 && encUs > 0 {
			snap.EncodeDelayUs = encUs
		}
		return snap
	}
	return kongproto.RemoteHostStreamTelemetry{
		CaptureDelayUs:   capUs,
		EncodeDelayUs:    encUs,
		TargetBitrateBps: int64(dec.VideoBitrateBps),
		TargetFPS:        dec.TargetMaxFPS,
		TargetScale:      dec.TargetScale,
		CongestionState:  dec.CongestionState,
	}
}

func writeAPIError(w http.ResponseWriter, err error) {
	if apiErr, ok := err.(*kongproto.APIError); ok {
		writeJSON(w, apiErr.Status, map[string]any{
			"code": apiErr.Code, "message": apiErr.Message,
		})
		return
	}
	writeJSON(w, 500, map[string]any{"code": kongproto.ErrCodeInternal, "message": err.Error()})
}
