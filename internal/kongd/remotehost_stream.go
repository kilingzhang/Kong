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

const remoteHostStreamQueueFrames = 6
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
	lastDec         remotertp.StreamProtectionDecision
	lastCaptureUs   int64
	lastEncodeUs    int64
	fastMove        viewerFastMoveQueue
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
	if frame.Timing.CaptureDelayUs > 0 {
		v.lastCaptureUs = frame.Timing.CaptureDelayUs
	}
	if frame.Timing.EncodeDelayUs > 0 {
		v.lastEncodeUs = frame.Timing.EncodeDelayUs
	}
	if v.waitIDR && frame.Codec.IsVideo() && !frame.Keyframe {
		v.mu.Unlock()
		return
	}
	if frame.Keyframe {
		v.waitIDR = false
	}
	needKeyframe := false
	for {
		if len(v.q) < cap(v.q) && v.qBytes+int64(len(frame.Data)) <= remoteHostStreamQueueBytes {
			break
		}
		select {
		case old := <-v.q:
			v.qBytes -= int64(len(old.Data))
			if old.Codec.IsVideo() {
				v.waitIDR = true
				needKeyframe = true
			}
		default:
			if frame.Codec.IsVideo() && !frame.Keyframe {
				v.waitIDR = true
				needKeyframe = true
				v.mu.Unlock()
				v.requestKeyframe()
				return
			}
			goto enqueueCheck
		}
		if len(v.q) == 0 {
			break
		}
	}
enqueueCheck:
	if v.waitIDR && frame.Codec.IsVideo() && !frame.Keyframe {
		v.mu.Unlock()
		if needKeyframe {
			v.requestKeyframe()
		}
		return
	}
	select {
	case v.q <- frame:
		v.qBytes += int64(len(frame.Data))
	default:
		if frame.Codec.IsVideo() {
			v.waitIDR = true
			needKeyframe = true
		}
	}
	v.mu.Unlock()
	if needKeyframe {
		v.requestKeyframe()
	}
}

func (v *remoteHostViewer) requestKeyframe() {
	v.mu.Lock()
	now := time.Now()
	if now.Sub(v.lastKeyframeReq) < 300*time.Millisecond {
		v.mu.Unlock()
		return
	}
	v.lastKeyframeReq = now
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
		if frame.Codec == kongproto.RemoteHostCodecJPEG {
			// Snapshot sessions deliver exactly one frame.
			if sess := v.mgr.session(v.sessionID); sess != nil && sess.mode == kongproto.RemoteHostCaptureSnapshot {
				return false
			}
		}
		return true
	}

	for {
		// Always prioritize pending video frames before draining audio packets.
		select {
		case <-v.closed:
			return
		case frame := <-v.q:
			if !sendVideo(frame) {
				return
			}
			continue
		default:
		}

		select {
		case <-v.closed:
			return
		case frame := <-v.q:
			if !sendVideo(frame) {
				return
			}
		case aFrame := <-v.audioQ:
			if v.rtp != nil && v.rtp.SendAudio(aFrame) == nil {
				continue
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
				continue
			}
			for _, chunk := range chunks {
				if err := v.writeBinary(chunk); err != nil {
					return
				}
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

	for {
		select {
		case <-v.closed:
			return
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
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = v.mgr.SetViewerPreferenceLimits(ctx, v.sessionID, msg.MaxFPS, msg.MaxBitrateBps, msg.Scale)
			cancel()
		case "stream.request_keyframe":
			if msg.SessionID != v.sessionID {
				continue
			}
			v.requestKeyframe()
		case "clipboard.set":
			if msg.SessionID != v.sessionID {
				continue
			}
			if msg.ImagePNGB64 != "" {
				if rawImg, dErr := base64.StdEncoding.DecodeString(msg.ImagePNGB64); dErr == nil && len(rawImg) > 0 {
					imgDigest := remoteHostClipboardImageDigest(rawImg)
					v.mu.Lock()
					v.lastClipImgHash = imgDigest
					v.mu.Unlock()
					ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
					err := v.mgr.SetClipboardImage(ctx, v.subject, v.sessionID, msg.LeaseID, rawImg)
					cancel()
					if err != nil {
						if apiErr, ok := err.(*kongproto.APIError); ok && apiErr.Code == kongproto.ErrCodeControlLeaseRequired {
							v.SendControlReleased(msg.LeaseID, "expired")
						}
					}
				}
				continue
			}
			v.mu.Lock()
			v.lastClipPushed = msg.Text
			v.mu.Unlock()
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			err := v.mgr.SetClipboard(ctx, v.subject, v.sessionID, msg.LeaseID, msg.Text)
			cancel()
			if err != nil {
				if apiErr, ok := err.(*kongproto.APIError); ok {
					if apiErr.Code == kongproto.ErrCodeControlLeaseRequired {
						v.SendControlReleased(msg.LeaseID, "expired")
					} else if remoteHostInputErrorIsFatal(apiErr.Code) {
						v.SendError(apiErr)
					}
				}
			}
		case "clipboard.get":
			if msg.SessionID != v.sessionID {
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			snap, err := v.mgr.GetClipboard(ctx, v.subject, v.sessionID, -1)
			cancel()
			if err == nil && (snap.Text != "" || len(snap.ImagePNG) > 0) {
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
			}
		case "input":
			if msg.SessionID != v.sessionID {
				continue
			}
			// Causal pointer ordering: when a reliable WS batch carries pointer
			// coordinates (msg.Seq > 0), advance fastMoveSeq so any older in-flight
			// QUIC datagram move (seq <= wsSeq) is rejected without ever holding off
			// newer post-click drag datagrams or concurrent scroll/key movements.
			if msg.Seq > 0 {
				wsSeq := uint32(msg.Seq)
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
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			err := v.mgr.SendInput(ctx, v.subject, v.sessionID, msg.LeaseID, msg.Events)
			cancel()
			if err != nil {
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
						v.SendControlReleased(msg.LeaseID, "expired")
					} else if remoteHostInputErrorIsFatal(apiErr.Code) {
						v.SendError(apiErr)
					}
				} else if shouldLog && v.mgr.logger != nil {
					v.mgr.logger.Printf("input rejected: session=%s err=%v", v.sessionID, err)
				}
			}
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
	if wantIrohRTP && kongproto.RemoteHostCodec(cfg.Codec).IsVideo() {
		if hub := meshconn.IrohDatagramHubFromContext(r.Context()); hub != nil {
			if maxPayload := hub.MaxPayloadSize(); maxPayload >= remotertp.RemoteHostRTPMinDatagramMTU {
				isRelay := false
				initialBitrate := 0
				if pi, ok := hub.PathInfo(); ok {
					isRelay = pi.PathKind == "relay"
					if !isRelay && pi.RTTMs >= 60 {
						initialBitrate = 8_000_000
					}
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
							ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
							_ = mgr.SendInputFastMouseMove(ctx, subj, sessionID, item.ev)
							cancel()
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
					IsRelay:        isRelay,
					OnPLI:          viewer.requestKeyframe,
					OnAdapt: func(dec remotertp.StreamProtectionDecision) {
						viewer.setLastDecision(dec)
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
					cfg.Transport = "iroh_rtp"
					cfg.SessionTag = rtpSender.SessionTag()
					cfg.SSRC = rtpSender.SSRC()
					cfg.PayloadType = rtpSender.PayloadType()
					cfg.MaxDatagram = maxPayload
				}
			}
		}
	}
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

func remoteHostAggregateLimitsLocked(enc *remoteHostEncoder) (bps, maxFPS int, scale float64) {
	for _, limitMap := range [2]map[*remoteHostViewer]remoteHostStreamLimit{enc.viewerLimits, enc.viewerPrefLimits} {
		for _, lim := range limitMap {
			if lim.bps > 0 && (bps == 0 || lim.bps < bps) {
				bps = lim.bps
			}
			if lim.maxFPS > 0 && (maxFPS == 0 || lim.maxFPS < maxFPS) {
				maxFPS = lim.maxFPS
			}
			if lim.scale > 0 && (scale == 0 || lim.scale < scale) {
				scale = lim.scale
			}
		}
	}
	for _, vBps := range enc.viewerBitrates {
		if vBps > 0 && (bps == 0 || vBps < bps) {
			bps = vBps
		}
	}
	if maxFPS == 0 {
		maxFPS = enc.opts.FPS
	}
	if scale == 0 {
		scale = 1.0
	}
	return bps, maxFPS, scale
}

func remoteHostClampLimit(maxFPS, maxBitrateBps int, scale float64, encoderFPS int) (int, int, float64) {
	if maxFPS > 0 {
		if maxFPS < 5 {
			maxFPS = 5
		}
		if encoderFPS > 0 && maxFPS > encoderFPS {
			maxFPS = encoderFPS
		}
	} else {
		maxFPS = 0
	}
	if maxBitrateBps > 0 {
		maxBitrateBps = min(max(maxBitrateBps, remotertp.RemoteHostRelayBitrateMinBps), remotertp.RemoteHostBitrateMaxBps)
	} else {
		maxBitrateBps = 0
	}
	if scale > 0 {
		scale = min(max(scale, 0.25), 1.0)
	} else {
		scale = 0
	}
	return maxFPS, maxBitrateBps, scale
}

// SetViewerPreferenceLimits applies explicit client residency-tier caps (e.g.
// active, PiP, or background) immediately without the 2s network debounce.
// Passing zero for any limit clears that preference constraint.
func (m *RemoteHostManager) SetViewerPreferenceLimits(ctx context.Context, sessionID string, maxFPS, maxBitrateBps int, scale float64) error {
	m.mu.Lock()
	sess := m.sessions[sessionID]
	if sess == nil || sess.viewer == nil {
		m.mu.Unlock()
		return nil
	}
	enc := m.encoders[sess.encoderKey]
	if enc == nil {
		m.mu.Unlock()
		return nil
	}
	maxFPS, maxBitrateBps, scale = remoteHostClampLimit(maxFPS, maxBitrateBps, scale, enc.opts.FPS)
	if maxFPS == 0 && maxBitrateBps == 0 && scale == 0 {
		delete(enc.viewerPrefLimits, sess.viewer)
	} else {
		if enc.viewerPrefLimits == nil {
			enc.viewerPrefLimits = make(map[*remoteHostViewer]remoteHostStreamLimit)
		}
		enc.viewerPrefLimits[sess.viewer] = remoteHostStreamLimit{
			bps:    maxBitrateBps,
			maxFPS: maxFPS,
			scale:  scale,
		}
	}
	applyBps, applyFPS, applyScale := remoteHostAggregateLimitsLocked(enc)
	if applyBps == 0 && enc.lastBitrate > 0 {
		applyBps = remotertp.RemoteHostBitrateMaxBps
	}
	if applyBps == enc.lastBitrate && applyFPS == enc.lastMaxFPS && applyScale == enc.lastScale {
		m.mu.Unlock()
		return nil
	}
	if applyBps > 0 {
		enc.lastBitrate = applyBps
	}
	enc.lastMaxFPS = applyFPS
	enc.lastScale = applyScale
	enc.lastLimitAt = m.now()
	key := sess.encoderKey
	backend := m.env.Backend
	m.mu.Unlock()

	if setter, ok := backend.(kongproto.RemoteHostStreamLimitsSetter); ok {
		return setter.SetStreamLimits(ctx, key, applyBps, applyFPS, applyScale)
	}
	if applyBps > 0 {
		if setter, ok := backend.(remoteHostBitrateSetter); ok {
			return setter.SetBitrate(ctx, key, applyBps)
		}
	}
	return nil
}
