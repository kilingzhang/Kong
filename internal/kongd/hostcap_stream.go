//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const hostCapStreamQueueFrames = 8
const hostCapStreamQueueBytes = 6 << 20

// hostCapViewer is one media connection for one viewer session.
type hostCapViewer struct {
	mgr       *HostCapManager
	sessionID string
	subject   hostCapSubject
	ws        *WSConn
	wsWriteMu sync.Mutex
	rtp       *hostCapRTPSender

	q      chan HostCapFrame
	audioQ chan HostCapFrame
	closed chan struct{}
	once   sync.Once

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
}

func newHostCapViewer(mgr *HostCapManager, sessionID string, subj hostCapSubject, ws *WSConn) *hostCapViewer {
	return &hostCapViewer{
		mgr:           mgr,
		sessionID:     sessionID,
		subject:       subj,
		ws:            ws,
		q:             make(chan HostCapFrame, hostCapStreamQueueFrames),
		audioQ:        make(chan HostCapFrame, 16),
		closed:        make(chan struct{}),
		lastClipCount: -1,
	}
}

func (v *hostCapViewer) writeText(payload []byte) error {
	if v.ws == nil {
		return nil
	}
	v.wsWriteMu.Lock()
	defer v.wsWriteMu.Unlock()
	return v.ws.WriteText(payload)
}

func (v *hostCapViewer) writeBinary(payload []byte) error {
	if v.ws == nil {
		return nil
	}
	v.wsWriteMu.Lock()
	defer v.wsWriteMu.Unlock()
	return v.ws.WriteBinary(payload)
}

func (v *hostCapViewer) writePing() error {
	if v.ws == nil {
		return nil
	}
	v.wsWriteMu.Lock()
	defer v.wsWriteMu.Unlock()
	return v.ws.Ping()
}

// SendFrame enqueues one frame without ever blocking capture.
func (v *hostCapViewer) SendFrame(frame HostCapFrame) {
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
	if v.waitIDR && frame.Codec.IsVideo() && !frame.Keyframe {
		v.mu.Unlock()
		return
	}
	if frame.Keyframe {
		v.waitIDR = false
	}
	needKeyframe := false
	for {
		if len(v.q) < cap(v.q) && v.qBytes+int64(len(frame.Data)) <= hostCapStreamQueueBytes {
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
		}
		if len(v.q) == 0 {
			break
		}
	}
	if v.waitIDR && frame.Codec.IsVideo() && !frame.Keyframe {
		v.mu.Unlock()
		return
	}
	v.qBytes += int64(len(frame.Data))
	v.mu.Unlock()
	select {
	case v.q <- frame:
	default:
	}
	if needKeyframe {
		v.requestKeyframe()
	}
}

func (v *hostCapViewer) requestKeyframe() {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = v.mgr.RequestKeyframe(ctx, v.sessionID)
	}()
}

// SendError tells the client why the stream stopped.
func (v *hostCapViewer) SendError(apiErr *APIError) {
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
func (v *hostCapViewer) SendControlReleased(leaseID, reason string) {
	if v == nil || v.ws == nil {
		return
	}
	payload, _ := json.Marshal(map[string]string{
		"type": "control.released", "session_id": v.sessionID, "lease_id": leaseID, "reason": reason,
	})
	_ = v.writeText(payload)
}

// Close stops the viewer. Safe to call from any goroutine.
func (v *hostCapViewer) Close(reason string) {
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
		_ = v.ws.CloseWithStatus(WSCloseNormal, "session ended")
	})
}

func (v *hostCapViewer) writeLoop(cfg HostCapStreamConfigMessage) {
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
	if HostCapCodec(cfg.Codec).IsVideo() {
		go v.metaLoop()
	}

	sendVideo := func(frame HostCapFrame) bool {
		v.mu.Lock()
		v.qBytes -= int64(len(frame.Data))
		v.frameID++
		frameID := v.frameID
		v.mu.Unlock()
		if nextCfg, ok := hostCapNextStreamConfig(lastCfg, v.sessionID, frame); ok {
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
		chunks, err := SplitHostCapFrame(v.sessionID, frameID, frame.Codec, frame.Keyframe, frame.Width, frame.Height, frame.PTSMicros, frame.Data)
		if err != nil {
			v.SendError(HostCapAPIError(ErrCodeTargetNotFound, "The frame could not be encoded for this connection."))
			return false
		}
		for _, chunk := range chunks {
			if err := v.writeBinary(chunk); err != nil {
				return false
			}
		}
		if frame.Codec == HostCapCodecJPEG {
			// Snapshot sessions deliver exactly one frame.
			if sess := v.mgr.session(v.sessionID); sess != nil && sess.mode == HostCapCaptureSnapshot {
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
			v.mu.Lock()
			v.frameID++
			frameID := v.frameID
			v.mu.Unlock()
			chunks, err := SplitHostCapFrame(v.sessionID, frameID, aFrame.Codec, true, aFrame.Width, aFrame.Height, aFrame.PTSMicros, aFrame.Data)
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

func (v *hostCapViewer) metaLoop() {
	cursorTick := time.NewTicker(120 * time.Millisecond)
	defer cursorTick.Stop()
	clipTick := time.NewTicker(900 * time.Millisecond)
	defer clipTick.Stop()

	for {
		select {
		case <-v.closed:
			return
		case <-cursorTick.C:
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
			if err != nil || !snap.Changed {
				continue
			}
			v.mu.Lock()
			v.lastClipCount = snap.ChangeCount
			sendText := lastCount >= 0 && snap.Text != "" && snap.Text != v.lastClipPushed
			imgB64 := ""
			if lastCount >= 0 && len(snap.ImagePNG) > 0 {
				imgB64 = base64.StdEncoding.EncodeToString(snap.ImagePNG)
			}
			sendImg := imgB64 != "" && imgB64 != v.lastClipImgHash
			if sendText {
				v.lastClipPushed = snap.Text
			}
			if sendImg {
				v.lastClipImgHash = imgB64
			}
			v.mu.Unlock()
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

// hostCapNextStreamConfig decides whether a frame needs a fresh stream.config
// first. A viewer joins before the encoder has produced its first AVCC/HVCC,
// and subsequent non-keyframes carry none, so the config must be re-sent when
// a keyframe finally supplies a decoder configuration or the encoded size
// changes. The returned config is always written before the frame it belongs
// to, preserving any negotiated media transport metadata.
func hostCapNextStreamConfig(last HostCapStreamConfigMessage, sessionID string, frame HostCapFrame) (HostCapStreamConfigMessage, bool) {
	if !frame.Codec.IsVideo() {
		return HostCapStreamConfigMessage{}, false
	}
	avccB64 := last.AVCC
	if len(frame.AVCC) > 0 {
		avccB64 = base64.StdEncoding.EncodeToString(frame.AVCC)
	}
	if avccB64 == "" {
		// No decoder configuration yet: sending frames early is harmless, the
		// client drops them until the first keyframe brings one.
		return HostCapStreamConfigMessage{}, false
	}
	w, h := frame.Width, frame.Height
	if w <= 0 {
		w = last.Width
	}
	if h <= 0 {
		h = last.Height
	}
	if avccB64 == last.AVCC && w == last.Width && h == last.Height && string(frame.Codec) == last.Codec {
		return HostCapStreamConfigMessage{}, false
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

func (m *HostCapManager) session(sessionID string) *hostCapSession {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.sessions[sessionID]
}

func (v *hostCapViewer) readLoop() {
	defer v.Close("read_end")
	for {
		op, payload, err := v.ws.ReadMessage()
		if err != nil {
			return
		}
		if op != wsOpText {
			continue
		}
		var msg struct {
			Type        string              `json:"type"`
			SessionID   string              `json:"session_id"`
			LeaseID     string              `json:"lease_id"`
			Seq         int64               `json:"seq"`
			T           int64               `json:"t"`
			Text        string              `json:"text"`
			ImagePNGB64 string              `json:"image_png_b64"`
			Events      []HostCapInputEvent `json:"events"`
		}
		if json.Unmarshal(payload, &msg) != nil {
			continue
		}
		switch msg.Type {
		case "stream.ping":
			out, _ := json.Marshal(map[string]any{
				"type": "stream.pong", "session_id": v.sessionID, "t": msg.T,
			})
			_ = v.writeText(out)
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
					v.mu.Lock()
					v.lastClipImgHash = msg.ImagePNGB64
					v.mu.Unlock()
					ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
					err := v.mgr.SetClipboardImage(ctx, v.subject, v.sessionID, msg.LeaseID, rawImg)
					cancel()
					if err != nil {
						if apiErr, ok := err.(*APIError); ok && apiErr.Code == ErrCodeControlLeaseRequired {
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
				if apiErr, ok := err.(*APIError); ok {
					if apiErr.Code == ErrCodeControlLeaseRequired {
						v.SendControlReleased(msg.LeaseID, "expired")
					} else if hostCapInputErrorIsFatal(apiErr.Code) {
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
				if len(snap.ImagePNG) > 0 {
					b64 := base64.StdEncoding.EncodeToString(snap.ImagePNG)
					v.lastClipImgHash = b64
					outPayload["image_png_b64"] = b64
				}
				v.mu.Unlock()
				out, _ := json.Marshal(outPayload)
				_ = v.writeText(out)
			}
		case "input":
			if msg.SessionID != v.sessionID {
				continue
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
				if apiErr, ok := err.(*APIError); ok {
					if shouldLog && v.mgr.logger != nil {
						v.mgr.logger.Printf("input rejected: session=%s code=%s message=%s", v.sessionID, apiErr.Code, apiErr.Message)
					}
					if apiErr.Code == ErrCodeControlLeaseRequired {
						v.SendControlReleased(msg.LeaseID, "expired")
					} else if hostCapInputErrorIsFatal(apiErr.Code) {
						v.SendError(apiErr)
					}
				} else if shouldLog && v.mgr.logger != nil {
					v.mgr.logger.Printf("input rejected: session=%s err=%v", v.sessionID, err)
				}
			}
		}
	}
}

// hostCapInputErrorIsFatal distinguishes session-ending errors from normal
// per-event rejections (e.g. hovering over a protected system window) which
// must never tear down the video stream.
func hostCapInputErrorIsFatal(code string) bool {
	switch code {
	case ErrCodeTargetReadOnly, ErrCodeTargetNotFound, ErrCodeControlLeaseRequired, ErrCodeBadRequest:
		return false
	default:
		return true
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
	mgr := s.hostcap
	if mgr == nil {
		writeJSON(w, 501, map[string]string{"error": "host capabilities are not available"})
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
	ws, err := upgradeWebSocketWithOptions(w, r, wsUpgradeOptions{
		AllowedSubprotocols: []string{HostCapProtocol},
		AllowedOrigins:      s.cfg.WebSocketOriginPatterns,
		Principal:           principalFromContext(r.Context()),
		DisableCompression:  true,
	})
	if err != nil {
		return
	}
	if ws.Subprotocol() != HostCapProtocol {
		_ = ws.CloseWithStatus(WSCloseProtocolError, "subprotocol kong.hostcap.v1 required")
		return
	}
	viewer := newHostCapViewer(mgr, sessionID, subj, ws)
	if err := mgr.AttachViewer(viewer); err != nil {
		viewer.SendError(err.(*APIError))
		_ = ws.CloseWithStatus(WSClosePolicyViolation, "hostcap session rejected")
		return
	}
	cfg, _ := mgr.EncoderConfig(sessionID)
	if wantIrohRTP && HostCapCodec(cfg.Codec).IsVideo() {
		if hub := irohDatagramHubFromContext(r.Context()); hub != nil {
			if maxPayload := hub.MaxPayloadSize(); maxPayload >= hostCapRTPMinDatagramMTU {
				rtpSender, rErr := newHostCapRTPSender(hostCapRTPSenderConfig{
					SessionID:  sessionID,
					Codec:      HostCapCodec(cfg.Codec),
					Hub:        hub,
					SessionTag: clientSessionTag,
					MaxPayload: maxPayload,
					OnPLI:      viewer.requestKeyframe,
					OnBitrate: func(bps int) {
						ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
						defer cancel()
						_ = mgr.SetBitrate(ctx, sessionID, bps)
					},
				})
				if rErr == nil {
					viewer.rtp = rtpSender
					cfg.Transport = "iroh_rtp"
					cfg.SessionTag = rtpSender.sessionTag
					cfg.SSRC = rtpSender.ssrc
					cfg.PayloadType = rtpSender.pt
					cfg.MaxDatagram = maxPayload
				}
			}
		}
	}
	go viewer.readLoop()
	viewer.writeLoop(cfg)
	mgr.DetachViewer(viewer)
}

func writeAPIError(w http.ResponseWriter, err error) {
	if apiErr, ok := err.(*APIError); ok {
		writeJSON(w, apiErr.Status, map[string]any{
			"code": apiErr.Code, "message": apiErr.Message,
		})
		return
	}
	writeJSON(w, 500, map[string]any{"code": ErrCodeInternal, "message": err.Error()})
}
