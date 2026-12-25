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
	waitIDRSince    time.Time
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
	kfLeftAt        time.Time     // when the last full picture had gone to the link
	newLimits       chan struct{} // the road is good for something else now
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
		newLimits:     make(chan struct{}, 1),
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
	if v.isClosed() {
		return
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
	now := time.Now()
	v.mu.Lock()
	if frame.Timing.CaptureDelayUs > 0 {
		v.lastCaptureUs = frame.Timing.CaptureDelayUs
	}
	if frame.Timing.EncodeDelayUs > 0 {
		v.lastEncodeUs = frame.Timing.EncodeDelayUs
	}
	if frame.Keyframe {
		// Nobody needs the pictures that still wait before a full one.
		v.purgeLocked()
		v.waitIDR = false
		v.waitIDRSince = time.Time{}
	} else if v.waitIDR {
		v.mu.Unlock()
		v.maybeRetryWaitIDR(now)
		return
	}
	if v.qBytes+int64(len(frame.Data)) <= remoteHostStreamQueueBytes {
		select {
		case v.q <- frame:
			v.qBytes += int64(len(frame.Data))
			v.diag.qMaxLen = max(v.diag.qMaxLen, len(v.q))
			v.diag.qMaxBytes = max(v.diag.qMaxBytes, v.qBytes)
			v.mu.Unlock()
			return
		default:
		}
	}
	// The viewer fell far behind. This picture is no use without those that
	// wait before it, and they are old: go on from a full one.
	purged, hadKeyframe := v.purgeLocked()
	if hadKeyframe {
		// It will never leave the queue, so the next request must pass.
		v.kfPending = false
		v.diag.kfWaitStart = time.Time{}
	}
	v.waitIDR = true
	v.waitIDRSince = now
	logIt, total := v.noteQueueDropLocked(now, purged+1)
	v.mu.Unlock()
	if logIt {
		v.emitQueueDrop(purged, total)
	}
	v.requestKeyframe("qdrop")
}

// purgeLocked empties the queue of pictures and reports whether a full one was
// among them.
func (v *remoteHostViewer) purgeLocked() (purged int, hadKeyframe bool) {
	for {
		select {
		case old := <-v.q:
			v.qBytes -= int64(len(old.Data))
			v.diag.qPurged++
			purged++
			hadKeyframe = hadKeyframe || (old.Keyframe && old.Codec.IsVideo())
		default:
			return purged, hadKeyframe
		}
	}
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

// Close stops the viewer. Safe to call from any goroutine, including under the
// manager lock: the goodbye is written in the background because a dead
// connection takes many seconds to refuse it.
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
		go func() {
			_ = v.writeText(payload)
			_ = v.ws.CloseWithStatus(kongproto.WSCloseNormal, "session ended")
		}()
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
		// On a link, pictures go as datagrams, so a lost packet holds up
		// neither input nor the pictures after it.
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
			if v.mgr.takesOnePicture(v.sessionID) {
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

	// Sound does not wait for a picture that waits for the road.
	go func() {
		for {
			select {
			case <-v.closed:
				return
			case frame := <-v.audioQ:
				if !sendAudio(frame) {
					v.Close("write_failed")
					return
				}
			}
		}
	}()
	for {
		select {
		case <-v.closed:
			return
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
			v.maybeRetryWaitIDR(time.Now())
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

// takesOnePicture reports whether a session ends with its first picture.
func (m *RemoteHostManager) takesOnePicture(sessionID string) bool {
	sess := m.session(sessionID)
	return sess != nil && sess.mode == kongproto.RemoteHostCaptureSnapshot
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
	case kongproto.ErrCodeRemoteDisabled, kongproto.ErrCodeNotInDevices, kongproto.ErrCodeSessionExpired, kongproto.ErrCodeInvalidTicket:
		return true
	default:
		return false
	}
}

// handleHostStream authenticates, consumes the one-time ticket and attaches one
// viewer to its session. On a link the pictures go as datagrams, while this
// WebSocket carries what must arrive, input and the state of the stream.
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
	wantIrohRTP := strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("media")), "iroh_rtp")
	var clientSessionTag uint32
	if rawTag := strings.TrimSpace(r.URL.Query().Get("tag")); rawTag != "" {
		if parsed, pErr := strconv.ParseUint(rawTag, 16, 32); pErr == nil && parsed != 0 {
			clientSessionTag = uint32(parsed)
		}
	}
	// Before anything begins: a web page of another site must not get here.
	if !kongrpc.CheckRequestOrigin(r, s.cfg.WebSocketOriginPatterns) {
		http.Error(w, "forbidden websocket origin", http.StatusForbidden)
		return
	}
	subj := mgr.Subject(principalFromContext(r.Context()))
	sessionID, replaces, err := mgr.sessionForStream(r.Context(), r.URL.Query(), subj)
	// The session this one takes the place of ends in any case, but not before
	// the new stream has its encoder, which may be the same one.
	stopReplaced := sync.OnceFunc(func() {
		if replaces != "" {
			go func() { _ = mgr.StopCapture(subj, replaces) }()
		}
	})
	defer stopReplaced()
	if err != nil {
		writeAPIError(w, err)
		return
	}
	meshconn.SetRequestLane(r.Context(), kongproto.LaneInteractive)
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
	hub := meshconn.RequestDatagrams(r.Context())
	if !wantIrohRTP || mgr.takesOnePicture(sessionID) {
		hub = nil
	}
	var look *remotertp.RoadLook
	if hub != nil {
		// The road is looked at while the encoder starts.
		look = remotertp.LookAtRoad(hub)
		defer look.Stop()
	}
	cfg, _ := mgr.EncoderConfig(sessionID)
	if hub != nil && kongproto.RemoteHostCodec(cfg.Codec).IsVideo() {
		if err := viewer.startDatagrams(hub, look, clientSessionTag, &cfg); err != nil && mgr.logger != nil {
			mgr.logger.Printf("remotehost datagrams unavailable: session=%s err=%v", sessionID, err)
		}
	}
	// The encoder starts here, with what the road is good for.
	if err := mgr.AttachViewer(viewer); err != nil {
		viewer.SendError(err.(*kongproto.APIError))
		_ = ws.CloseWithStatus(kongproto.WSClosePolicyViolation, "remotehost session rejected")
		viewer.closeAfterError()
		return
	}
	stopReplaced()
	viewer.logStreamAttached(cfg)
	go viewer.readLoop()
	viewer.writeLoop(cfg)
	mgr.DetachViewer(viewer)
}

// startDatagrams sends the pictures of this viewer as datagrams of its link,
// and tells the viewer so in cfg. look is what is known of the road by now.
func (v *remoteHostViewer) startDatagrams(hub *meshconn.DatagramHub, look *remotertp.RoadLook, tag uint32, cfg *remotertp.RemoteHostStreamConfigMessage) error {
	moves := make(chan remoteHostFastMove, 1)
	sender, err := remotertp.NewRemoteHostRTPSender(remotertp.RemoteHostRTPSenderConfig{
		Hub:        hub,
		SessionTag: tag,
		Width:      cfg.Width,
		Height:     cfg.Height,
		FPS:        cfg.FPS,
		Look:       look,
		OnPLI:      func() { v.requestKeyframe("pli") },
		OnLimits: func() {
			select {
			case v.newLimits <- struct{}{}:
			default:
			}
		},
		OnHold: func(d time.Duration) { v.mgr.HoldEncoder(context.Background(), v.sessionID, d) },
		Behind: func() int64 {
			v.mu.Lock()
			defer v.mu.Unlock()
			return v.qBytes
		},
		OnInput: func(payload []byte) { v.offerFastMove(moves, payload) },
	})
	if err != nil {
		return err
	}
	v.fastMove.fastMoveMu.Lock()
	v.fastMove.fastMoveCh = moves
	v.fastMove.fastMoveMu.Unlock()
	v.mu.Lock()
	v.rtp = sender
	v.mu.Unlock()
	go v.limitsLoop(sender)
	go v.fastMoveLoop(moves)

	cfg.Transport = "iroh_rtp"
	cfg.SessionTag = sender.SessionTag()
	cfg.SSRC = sender.SSRC()
	cfg.MaxDatagram = hub.MaxPayloadSize()
	return nil
}

// limitsLoop tells the encoder what the road is good for whenever that changes.
// It takes a moment, and the pictures must not wait for it.
func (v *remoteHostViewer) limitsLoop(sender *remotertp.RemoteHostRTPSender) {
	for {
		limits := sender.Limits()
		v.logLimits(limits)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = v.mgr.SetStreamLimits(ctx, v.sessionID, limits)
		cancel()
		select {
		case <-v.closed:
			return
		case <-v.newLimits:
		}
	}
}

// offerFastMove leaves the newest pointer position for fastMoveLoop, so reading
// datagrams never waits for the pointer to move.
func (v *remoteHostViewer) offerFastMove(moves chan remoteHostFastMove, payload []byte) {
	seq, ev, ok := remotertp.DecodeFastMouseMoveDatagram(payload)
	if !ok {
		return
	}
	v.fastMove.fastMoveMu.Lock()
	if v.fastMove.hasFastSeq && int32(seq-v.fastMove.fastMoveSeq) <= 0 {
		v.fastMove.fastMoveMu.Unlock()
		return
	}
	v.fastMove.fastMoveSeq = seq
	v.fastMove.hasFastSeq = true
	v.fastMove.fastMoveMu.Unlock()
	select {
	case <-moves:
	default:
	}
	select {
	case moves <- remoteHostFastMove{seq: seq, ev: ev}:
	default:
	}
}

func (v *remoteHostViewer) fastMoveLoop(moves chan remoteHostFastMove) {
	for {
		select {
		case <-v.closed:
			return
		case item := <-moves:
			v.fastMove.fastMoveMu.Lock()
			stale := v.fastMove.hasFastSeq && int32(item.seq-v.fastMove.fastMoveSeq) < 0
			v.fastMove.fastMoveMu.Unlock()
			if stale {
				continue
			}
			begun := time.Now()
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = v.mgr.SendInputFastMouseMove(ctx, v.subject, v.sessionID, item.ev)
			cancel()
			v.logSlowInput(time.Since(begun), 1, "mouse_move")
		}
	}
}

func (v *remoteHostViewer) telemetrySnapshot() kongproto.RemoteHostStreamTelemetry {
	v.mu.Lock()
	sender := v.rtp
	own := kongproto.RemoteHostStreamTelemetry{CaptureDelayUs: v.lastCaptureUs, EncodeDelayUs: v.lastEncodeUs}
	v.mu.Unlock()
	if sender == nil {
		return own
	}
	return sender.Stats().Telemetry()
}
