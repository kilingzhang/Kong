package kongd

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"sync"
	"time"
)

// ErrHostCapStreamEnded is returned by ReadFrame when the server ends the
// media stream normally, which is how a snapshot capture finishes. It is
// deliberately not an error condition for the viewer.
var ErrHostCapStreamEnded = errors.New("hostcap: stream ended")

// HostCapStream is one authenticated media connection from a client to a host
// session. Over Iroh QUIC connections, live video frames arrive over unreliable
// QUIC datagrams via Pion RTP/NACK/TWCC while this WebSocket BiStream carries
// control messages and low-latency mouse/keyboard input with zero head-of-line
// blocking. On non-Iroh routes (LAN/Tailscale/Relay) or JPEG snapshots, it
// transparently falls back to WebSocket frame delivery.
type HostCapStream struct {
	ws        *WSConn
	wsWriteMu sync.Mutex
	hub       *irohDatagramHub
	sessionID string

	mu          sync.Mutex
	config      HostCapStreamConfigMessage
	rtp         *hostCapRTPReceiver
	preTag      uint32
	preUnreg    func()
	preRTP      [][]byte
	termErr           error
	cursorShape       string
	onCursor          func(shape string)
	onCursorState     func(state HostCapCursorState)
	onClipboard       func(text string)
	onClipboardImage  func(png []byte)
	onAudio           func(data []byte, ptsMicros int64)
	onPong            func(rttMs int64)
	onControlReleased func(leaseID, reason string)

	reasm  *HostCapFrameReassembler
	frames chan HostCapFrame
	done   chan struct{}
	once   sync.Once
}

// DialHostStream opens /api/host/stream with the client's own credential and a
// fresh one-time ticket. The media connection is authenticated independently
// from the control connection.
func (c *Client) DialHostStream(ctx context.Context, sessionID, ticket string) (*HostCapStream, error) {
	if sessionID == "" || ticket == "" {
		return nil, errors.New("hostcap: session id and ticket are required")
	}
	opts := c.buildWSDialOptions(HostCapProtocol)
	opts.DisableCompression = true
	q := url.Values{}
	q.Set("session_id", sessionID)
	q.Set("ticket", ticket)

	hub := c.irohDatagramHub()
	var (
		preTag   uint32
		preUnreg func()
		preMu    sync.Mutex
		preBuf   [][]byte
	)
	if hub != nil && hub.MaxPayloadSize() >= hostCapRTPMinDatagramMTU {
		preTag = randomUint32NonZero()
		// Register before the HTTP upgrade completes so the very first RTP
		// keyframe datagrams cannot race ahead of stream.config and get dropped.
		preUnreg = hub.Register(preTag, func(kind byte, payload []byte) {
			if kind != irohDgramKindRTP || len(payload) == 0 {
				return
			}
			preMu.Lock()
			if len(preBuf) < 512 {
				preBuf = append(preBuf, append([]byte(nil), payload...))
			}
			preMu.Unlock()
		})
		q.Set("media", "iroh_rtp")
		q.Set("tag", strconv.FormatUint(uint64(preTag), 16))
	}

	ws, err := dialWebSocketWithOptions(ctx, c.dialTransport, "/api/host/stream?"+q.Encode(), opts)
	if err != nil {
		if preUnreg != nil {
			preUnreg()
		}
		return nil, err
	}
	if ws.Subprotocol() != HostCapProtocol {
		if preUnreg != nil {
			preUnreg()
		}
		_ = ws.CloseWithStatus(WSCloseProtocolError, "hostcap subprotocol required")
		return nil, errors.New("hostcap: server did not negotiate kong.hostcap.v1")
	}
	// Clear dial handshake deadline so static screens never time out waiting
	// for frames; connection ping keepalive proves liveness instead.
	_ = ws.SetReadDeadline(time.Time{})

	s := &HostCapStream{
		ws:        ws,
		hub:       hub,
		sessionID: sessionID,
		preTag:    preTag,
		reasm:     NewHostCapFrameReassembler(sessionID),
		frames:    make(chan HostCapFrame, 8),
		done:      make(chan struct{}),
	}
	if preTag != 0 && hub != nil {
		// Rebind the pre-registered tag directly to s so applyConfig can drain
		// every buffered datagram atomically into hostCapRTPReceiver.
		s.preUnreg = hub.Register(preTag, func(kind byte, payload []byte) {
			if kind != irohDgramKindRTP || len(payload) == 0 {
				return
			}
			s.mu.Lock()
			if s.rtp == nil && len(s.preRTP) < 512 {
				s.preRTP = append(s.preRTP, append([]byte(nil), payload...))
			}
			s.mu.Unlock()
		})
		preMu.Lock()
		if len(preBuf) > 0 {
			s.mu.Lock()
			s.preRTP = append(preBuf, s.preRTP...)
			s.mu.Unlock()
		}
		preMu.Unlock()
	}
	go s.wsReadLoop()
	return s, nil
}

// Config is the latest stream configuration announced by the host.
func (s *HostCapStream) Config() HostCapStreamConfigMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.config
}

// CursorShape returns the latest remote cursor shape reported by the host.
func (s *HostCapStream) CursorShape() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cursorShape
}

// OnCursorShape registers a callback invoked whenever the host cursor shape changes.
func (s *HostCapStream) OnCursorShape(fn func(shape string)) {
	s.mu.Lock()
	s.onCursor = fn
	s.mu.Unlock()
}

// OnCursorState registers a callback invoked whenever host cursor shape or position updates.
func (s *HostCapStream) OnCursorState(fn func(state HostCapCursorState)) {
	s.mu.Lock()
	s.onCursorState = fn
	s.mu.Unlock()
}

// OnClipboard registers a callback invoked when the host pushes updated clipboard text.
func (s *HostCapStream) OnClipboard(fn func(text string)) {
	s.mu.Lock()
	s.onClipboard = fn
	s.mu.Unlock()
}

// OnClipboardImage registers a callback invoked when the host pushes an updated PNG image clipboard.
func (s *HostCapStream) OnClipboardImage(fn func(png []byte)) {
	s.mu.Lock()
	s.onClipboardImage = fn
	s.mu.Unlock()
}

// OnAudio registers a callback invoked for each received AAC-LC audio packet.
func (s *HostCapStream) OnAudio(fn func(data []byte, ptsMicros int64)) {
	s.mu.Lock()
	s.onAudio = fn
	s.mu.Unlock()
}

// OnPong registers a callback invoked with the measured round-trip latency in ms.
func (s *HostCapStream) OnPong(fn func(rttMs int64)) {
	s.mu.Lock()
	s.onPong = fn
	s.mu.Unlock()
}

// Ping sends a lightweight timestamped ping to measure true stream RTT.
func (s *HostCapStream) Ping(nowMs int64) error {
	if s == nil || s.ws == nil {
		return ErrHostCapStreamEnded
	}
	raw, _ := json.Marshal(map[string]any{
		"type": "stream.ping", "session_id": s.sessionID, "t": nowMs,
	})
	s.wsWriteMu.Lock()
	defer s.wsWriteMu.Unlock()
	return s.ws.WriteText(raw)
}

// SetClipboardImage sends a PNG image to the host pasteboard under an active control lease.
func (s *HostCapStream) SetClipboardImage(leaseID string, png []byte) error {
	if len(png) == 0 || len(png) > 4<<20 {
		return nil
	}
	raw, _ := json.Marshal(map[string]string{
		"type": "clipboard.set", "session_id": s.sessionID, "lease_id": leaseID,
		"image_png_b64": base64.StdEncoding.EncodeToString(png),
	})
	s.wsWriteMu.Lock()
	defer s.wsWriteMu.Unlock()
	return s.ws.WriteText(raw)
}

// OnControlReleased registers a callback invoked when the host releases or
// expires the viewer's control lease while keeping the video stream open.
func (s *HostCapStream) OnControlReleased(fn func(leaseID, reason string)) {
	s.mu.Lock()
	s.onControlReleased = fn
	s.mu.Unlock()
}

// SetClipboard sends UTF-8 clipboard text to the host under an active control lease.
func (s *HostCapStream) SetClipboard(leaseID, text string) error {
	raw, _ := json.Marshal(map[string]string{
		"type": "clipboard.set", "session_id": s.sessionID, "lease_id": leaseID, "text": text,
	})
	s.wsWriteMu.Lock()
	defer s.wsWriteMu.Unlock()
	return s.ws.WriteText(raw)
}

// RequestClipboard asks the host to send its current clipboard text immediately.
func (s *HostCapStream) RequestClipboard() error {
	raw, _ := json.Marshal(map[string]string{
		"type": "clipboard.get", "session_id": s.sessionID,
	})
	s.wsWriteMu.Lock()
	defer s.wsWriteMu.Unlock()
	return s.ws.WriteText(raw)
}

// Transport reports the active video delivery mode ("iroh_rtp" or "ws_frames").
func (s *HostCapStream) Transport() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.rtp != nil || s.config.Transport == "iroh_rtp" {
		return "iroh_rtp"
	}
	return "ws_frames"
}

func (s *HostCapStream) finish(err error) {
	s.once.Do(func() {
		s.mu.Lock()
		if err == nil {
			err = ErrHostCapStreamEnded
		}
		s.termErr = err
		rtpRecv := s.rtp
		s.rtp = nil
		preUnreg := s.preUnreg
		s.preUnreg = nil
		s.preRTP = nil
		s.mu.Unlock()
		if preUnreg != nil {
			preUnreg()
		}
		if rtpRecv != nil {
			rtpRecv.Close()
		}
		close(s.done)
	})
}

func (s *HostCapStream) wsReadLoop() {
	for {
		op, payload, err := s.ws.ReadMessage()
		if err != nil {
			s.finish(err)
			return
		}
		if op == wsOpText {
			var msg map[string]any
			if json.Unmarshal(payload, &msg) != nil {
				continue
			}
			switch msg["type"] {
			case "stream.config":
				var cfg HostCapStreamConfigMessage
				if json.Unmarshal(payload, &cfg) == nil {
					s.applyConfig(cfg)
				}
			case "cursor.shape":
				shape, _ := msg["shape"].(string)
				x, _ := msg["x"].(float64)
				y, _ := msg["y"].(float64)
				vis, hasVis := msg["visible"].(bool)
				if shape != "" {
					s.mu.Lock()
					changed := shape != s.cursorShape
					s.cursorShape = shape
					cb := s.onCursor
					cbState := s.onCursorState
					s.mu.Unlock()
					if changed && cb != nil {
						cb(shape)
					}
					if cbState != nil {
						cbState(HostCapCursorState{Shape: shape, X: x, Y: y, Visible: !hasVis || vis})
					}
				}
			case "stream.pong":
				if tf, ok := msg["t"].(float64); ok && tf > 0 {
					rtt := time.Now().UnixMilli() - int64(tf)
					if rtt < 0 {
						rtt = 0
					}
					s.mu.Lock()
					cb := s.onPong
					s.mu.Unlock()
					if cb != nil {
						cb(rtt)
					}
				}
			case "clipboard.update":
				text, _ := msg["text"].(string)
				imgB64, _ := msg["image_png_b64"].(string)
				if text != "" {
					s.mu.Lock()
					cb := s.onClipboard
					s.mu.Unlock()
					if cb != nil {
						cb(text)
					}
				}
				if imgB64 != "" {
					if rawImg, dErr := base64.StdEncoding.DecodeString(imgB64); dErr == nil && len(rawImg) > 0 {
						s.mu.Lock()
						cb := s.onClipboardImage
						s.mu.Unlock()
						if cb != nil {
							cb(rawImg)
						}
					}
				}
			case "control.released":
				leaseID, _ := msg["lease_id"].(string)
				reason, _ := msg["reason"].(string)
				s.mu.Lock()
				cb := s.onControlReleased
				s.mu.Unlock()
				if cb != nil {
					cb(leaseID, reason)
				}
			case "stream.error":
				code, _ := msg["code"].(string)
				text, _ := msg["message"].(string)
				s.finish(HostCapAPIError(code, text))
				return
			case "stream.end":
				s.finish(ErrHostCapStreamEnded)
				return
			}
			continue
		}
		if op != wsOpBinary {
			continue
		}
		frame, complete, err := s.reasm.Push(payload)
		if err != nil {
			s.reasm.Reset()
			s.finish(err)
			return
		}
		if complete {
			if frame.Codec.IsAudio() {
				s.mu.Lock()
				cb := s.onAudio
				s.mu.Unlock()
				if cb != nil {
					cb(frame.Data, frame.PTSMicros)
				}
			} else {
				s.deliverFrame(frame)
			}
		}
	}
}

func (s *HostCapStream) applyConfig(cfg HostCapStreamConfigMessage) {
	s.mu.Lock()
	s.config = cfg
	existing := s.rtp
	hub := s.hub
	s.mu.Unlock()

	if existing != nil {
		existing.UpdateDimensions(HostCapCodec(cfg.Codec), cfg.Width, cfg.Height)
		return
	}
	if cfg.Transport != "iroh_rtp" || cfg.SessionTag == 0 || cfg.SSRC == 0 || hub == nil {
		// Server fell back to WebSocket frames; release any pre-registered tag.
		s.mu.Lock()
		preUnreg := s.preUnreg
		s.preUnreg = nil
		s.preRTP = nil
		s.mu.Unlock()
		if preUnreg != nil {
			preUnreg()
		}
		return
	}
	recv, err := newHostCapRTPReceiver(hostCapRTPReceiverConfig{
		SessionID:   s.sessionID,
		Codec:       HostCapCodec(cfg.Codec),
		Hub:         hub,
		SessionTag:  cfg.SessionTag,
		SSRC:        cfg.SSRC,
		PayloadType: cfg.PayloadType,
		Width:       cfg.Width,
		Height:      cfg.Height,
	})
	if err != nil {
		return
	}
	s.mu.Lock()
	// Drain any early datagrams captured before hub.Register overwrote preTag;
	// hostCapRTPReassembler orders them by RTP sequence number.
	buffered := s.preRTP
	s.preRTP = nil
	s.preUnreg = nil
	s.mu.Unlock()
	for _, raw := range buffered {
		select {
		case recv.inRTP <- raw:
		default:
		}
	}
	s.mu.Lock()
	select {
	case <-s.done:
		s.mu.Unlock()
		recv.Close()
		return
	default:
	}
	if s.rtp != nil {
		s.mu.Unlock()
		recv.Close()
		return
	}
	s.rtp = recv
	s.mu.Unlock()

	go s.rtpPumpLoop(recv)
}

func (s *HostCapStream) rtpPumpLoop(recv *hostCapRTPReceiver) {
	for {
		select {
		case <-s.done:
			return
		case frame := <-recv.Frames():
			s.deliverFrame(frame)
		}
	}
}

func (s *HostCapStream) deliverFrame(frame HostCapFrame) {
	select {
	case <-s.done:
		return
	case s.frames <- frame:
	default:
		// Never block the control/RTP reader if the UI thread is briefly busy;
		// keep the newest frame for video streams.
		if frame.Codec.IsVideo() {
			select {
			case <-s.frames:
			default:
			}
			select {
			case s.frames <- frame:
			case <-s.done:
			}
		} else {
			select {
			case s.frames <- frame:
			case <-s.done:
			}
		}
	}
}

// ReadFrame returns one complete encoded frame (from Iroh RTP datagrams when
// negotiated, or from the WebSocket fallback otherwise).
func (s *HostCapStream) ReadFrame(ctx context.Context) (HostCapFrame, error) {
	select {
	case frame := <-s.frames:
		return frame, nil
	default:
	}
	select {
	case frame := <-s.frames:
		return frame, nil
	case <-s.done:
		// Drain any buffered frame (e.g., final JPEG snapshot before stream.end).
		select {
		case frame := <-s.frames:
			return frame, nil
		default:
		}
		s.mu.Lock()
		err := s.termErr
		s.mu.Unlock()
		if err == nil {
			return HostCapFrame{}, ErrHostCapStreamEnded
		}
		return HostCapFrame{}, err
	case <-ctx.Done():
		return HostCapFrame{}, ctx.Err()
	}
}

// RequestKeyframe asks the server to send a fresh IDR frame. Over Iroh RTP it
// sends an RTCP PLI datagram directly (zero head-of-line blocking) and falls
// back to the WebSocket control message otherwise.
func (s *HostCapStream) RequestKeyframe() error {
	if s == nil {
		return ErrHostCapStreamEnded
	}
	s.mu.Lock()
	rtpRecv := s.rtp
	s.mu.Unlock()
	if rtpRecv != nil {
		if err := rtpRecv.SendPLI(); err == nil {
			return nil
		}
	}
	if s.ws == nil {
		return ErrHostCapStreamEnded
	}
	raw, _ := json.Marshal(map[string]string{"type": "stream.request_keyframe", "session_id": s.sessionID})
	s.wsWriteMu.Lock()
	defer s.wsWriteMu.Unlock()
	return s.ws.WriteText(raw)
}

// SendInput forwards one control batch over this media connection's isolated
// reliable control stream.
func (s *HostCapStream) SendInput(leaseID string, events []HostCapInputEvent) error {
	if s == nil || s.ws == nil {
		return ErrHostCapStreamEnded
	}
	raw, _ := json.Marshal(map[string]any{
		"type": "input", "session_id": s.sessionID, "lease_id": leaseID, "events": events,
	})
	s.wsWriteMu.Lock()
	defer s.wsWriteMu.Unlock()
	return s.ws.WriteText(raw)
}

// Close releases the media connection and stops any RTP/NACK/TWCC receiver.
func (s *HostCapStream) Close() error {
	if s == nil {
		return nil
	}
	s.finish(ErrHostCapStreamEnded)
	if s.ws == nil {
		return nil
	}
	return s.ws.CloseWithStatus(WSCloseNormal, "")
}
