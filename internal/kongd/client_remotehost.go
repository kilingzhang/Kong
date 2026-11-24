package kongd

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// ErrRemoteHostStreamEnded is returned by ReadFrame when the server ends the
// media stream normally, which is how a snapshot capture finishes. It is
// deliberately not an error condition for the viewer.
var ErrRemoteHostStreamEnded = errors.New("remotehost: stream ended")

// RemoteHostStream is one authenticated media connection from a client to a host
// session. Over Iroh QUIC connections, live video frames arrive over unreliable
// QUIC datagrams via Pion RTP/NACK/TWCC while this WebSocket BiStream carries
// control messages and low-latency mouse/keyboard input with zero head-of-line
// blocking. On non-Iroh routes (LAN/Tailscale/Relay) or JPEG snapshots, it
// transparently falls back to WebSocket frame delivery.
type RemoteHostStream struct {
	ws        *WSConn
	wsWriteMu sync.Mutex
	hub       *irohDatagramHub
	sessionID string

	mu                sync.Mutex
	config            RemoteHostStreamConfigMessage
	rtp               *remoteHostRTPReceiver
	preTag            uint32
	preUnreg          func()
	preDgrams         []remoteHostBufferedDatagram
	pendingPreConfig  []RemoteHostFrame
	lastWSKeyframeReq time.Time
	termErr           error
	cursorShape       string
	onCursor          func(shape string)
	onCursorState     func(state RemoteHostCursorState)
	onClipboard       func(text string)
	onClipboardImage  func(png []byte)
	onAudio           func(data []byte, ptsMicros int64)
	onPong            func(rttMs int64)
	onPongMicros      func(rttUs int64)
	onControlReleased func(leaseID, reason string)

	reasm       *RemoteHostFrameReassembler
	frames      chan RemoteHostFrame
	dropWaitIDR atomic.Bool
	done        chan struct{}
	once   sync.Once

	inputMu          sync.Mutex
	inputWake        chan struct{}
	inputQueue       []remoteHostInputBatch
	pendingMove      *RemoteHostInputEvent
	pendingMoveLease string
	inputSeq         atomic.Uint32
}

type remoteHostBufferedDatagram struct {
	kind    byte
	payload []byte
}

type remoteHostInputBatch struct {
	leaseID       string
	events        []RemoteHostInputEvent
	clipboardText *string
	clipboardPNG  []byte
}

// DialHostStream opens /api/host/stream with the client's own credential and a
// fresh one-time ticket. The media connection is authenticated independently
// from the control connection.
func (c *Client) DialHostStream(ctx context.Context, sessionID, ticket string) (*RemoteHostStream, error) {
	if sessionID == "" || ticket == "" {
		return nil, errors.New("remotehost: session id and ticket are required")
	}
	opts := c.buildWSDialOptions(RemoteHostProtocol)
	opts.DisableCompression = true
	q := url.Values{}
	q.Set("session_id", sessionID)
	q.Set("ticket", ticket)

	hub := c.irohDatagramHub()
	var (
		preTag   uint32
		preUnreg func()
		preMu    sync.Mutex
		preBuf   []remoteHostBufferedDatagram
	)
	if hub != nil && hub.MaxPayloadSize() >= remoteHostRTPMinDatagramMTU {
		preTag = randomUint32NonZero()
		// Register before the HTTP upgrade completes so the very first RTP + FEC
		// keyframe datagrams cannot race ahead of stream.config and get dropped.
		preUnreg = hub.Register(preTag, func(kind byte, payload []byte) {
			if (kind != irohDgramKindRTP && kind != irohDgramKindFEC && kind != irohDgramKindAudio) || len(payload) == 0 {
				return
			}
			preMu.Lock()
			if len(preBuf) < 640 {
				preBuf = append(preBuf, remoteHostBufferedDatagram{
					kind:    kind,
					payload: append([]byte(nil), payload...),
				})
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
	if ws.Subprotocol() != RemoteHostProtocol {
		if preUnreg != nil {
			preUnreg()
		}
		_ = ws.CloseWithStatus(WSCloseProtocolError, "remotehost subprotocol required")
		return nil, errors.New("remotehost: server did not negotiate kong.remotehost.v1")
	}
	// Clear dial handshake deadline so static screens never time out waiting
	// for frames; connection ping keepalive proves liveness instead.
	_ = ws.SetReadDeadline(time.Time{})

	s := &RemoteHostStream{
		ws:        ws,
		hub:       hub,
		sessionID: sessionID,
		preTag:    preTag,
		reasm:     NewRemoteHostFrameReassembler(sessionID),
		frames:    make(chan RemoteHostFrame, 24),
		done:      make(chan struct{}),
		inputWake: make(chan struct{}, 1),
	}
	if preTag != 0 && hub != nil {
		// Rebind the pre-registered tag directly to s so applyConfig can drain
		// every buffered RTP and FEC datagram atomically into remoteHostRTPReceiver.
		s.preUnreg = hub.Register(preTag, func(kind byte, payload []byte) {
			if (kind != irohDgramKindRTP && kind != irohDgramKindFEC && kind != irohDgramKindAudio) || len(payload) == 0 {
				return
			}
			s.mu.Lock()
			if s.rtp == nil && len(s.preDgrams) < 640 {
				s.preDgrams = append(s.preDgrams, remoteHostBufferedDatagram{
					kind:    kind,
					payload: append([]byte(nil), payload...),
				})
			}
			s.mu.Unlock()
		})
		preMu.Lock()
		if len(preBuf) > 0 {
			s.mu.Lock()
			s.preDgrams = append(preBuf, s.preDgrams...)
			s.mu.Unlock()
		}
		preMu.Unlock()
	}
	go s.wsReadLoop()
	go s.inputLoop()
	return s, nil
}

// Config is the latest stream configuration announced by the host.
func (s *RemoteHostStream) Config() RemoteHostStreamConfigMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.config
}

// CursorShape returns the latest remote cursor shape reported by the host.
func (s *RemoteHostStream) CursorShape() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cursorShape
}

// OnCursorShape registers a callback invoked whenever the host cursor shape changes.
func (s *RemoteHostStream) OnCursorShape(fn func(shape string)) {
	s.mu.Lock()
	s.onCursor = fn
	s.mu.Unlock()
}

// OnCursorState registers a callback invoked whenever host cursor shape or position updates.
func (s *RemoteHostStream) OnCursorState(fn func(state RemoteHostCursorState)) {
	s.mu.Lock()
	s.onCursorState = fn
	s.mu.Unlock()
}

// OnClipboard registers a callback invoked when the host pushes updated clipboard text.
func (s *RemoteHostStream) OnClipboard(fn func(text string)) {
	s.mu.Lock()
	s.onClipboard = fn
	s.mu.Unlock()
}

// OnClipboardImage registers a callback invoked when the host pushes an updated PNG image clipboard.
func (s *RemoteHostStream) OnClipboardImage(fn func(png []byte)) {
	s.mu.Lock()
	s.onClipboardImage = fn
	s.mu.Unlock()
}

// OnAudio registers a callback invoked for each received AAC-LC audio packet.
func (s *RemoteHostStream) OnAudio(fn func(data []byte, ptsMicros int64)) {
	s.mu.Lock()
	s.onAudio = fn
	s.mu.Unlock()
}

// OnPong registers a callback invoked with the measured round-trip latency in ms.
func (s *RemoteHostStream) OnPong(fn func(rttMs int64)) {
	s.mu.Lock()
	s.onPong = fn
	s.mu.Unlock()
}

// OnPongMicros registers a callback invoked with the measured round-trip latency in microseconds.
func (s *RemoteHostStream) OnPongMicros(fn func(rttUs int64)) {
	s.mu.Lock()
	s.onPongMicros = fn
	s.mu.Unlock()
}

// Ping sends a lightweight timestamped ping to measure true stream RTT.
func (s *RemoteHostStream) Ping(nowMs int64) error {
	if s == nil || s.ws == nil {
		return ErrRemoteHostStreamEnded
	}
	raw, _ := json.Marshal(map[string]any{
		"type": "stream.ping", "session_id": s.sessionID, "t": nowMs,
	})
	s.wsWriteMu.Lock()
	defer s.wsWriteMu.Unlock()
	return s.ws.WriteText(raw)
}

// SetClipboardImage sends a PNG image to the host pasteboard under an active control lease.
func (s *RemoteHostStream) SetClipboardImage(leaseID string, png []byte) error {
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
func (s *RemoteHostStream) OnControlReleased(fn func(leaseID, reason string)) {
	s.mu.Lock()
	s.onControlReleased = fn
	s.mu.Unlock()
}

// SetClipboard sends UTF-8 clipboard text to the host under an active control lease.
func (s *RemoteHostStream) SetClipboard(leaseID, text string) error {
	raw, _ := json.Marshal(map[string]string{
		"type": "clipboard.set", "session_id": s.sessionID, "lease_id": leaseID, "text": text,
	})
	s.wsWriteMu.Lock()
	defer s.wsWriteMu.Unlock()
	return s.ws.WriteText(raw)
}

// RequestClipboard asks the host to send its current clipboard text immediately.
func (s *RemoteHostStream) RequestClipboard() error {
	raw, _ := json.Marshal(map[string]string{
		"type": "clipboard.get", "session_id": s.sessionID,
	})
	s.wsWriteMu.Lock()
	defer s.wsWriteMu.Unlock()
	return s.ws.WriteText(raw)
}

// Transport reports the active video delivery mode ("iroh_rtp" or "ws_frames").
func (s *RemoteHostStream) Transport() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.rtp != nil || s.config.Transport == "iroh_rtp" {
		return "iroh_rtp"
	}
	return "ws_frames"
}

func (s *RemoteHostStream) finish(err error) {
	s.once.Do(func() {
		s.mu.Lock()
		if err == nil {
			err = ErrRemoteHostStreamEnded
		}
		s.termErr = err
		rtpRecv := s.rtp
		s.rtp = nil
		preUnreg := s.preUnreg
		s.preUnreg = nil
		s.preDgrams = nil
		s.pendingPreConfig = nil
		s.mu.Unlock()
		if preUnreg != nil {
			preUnreg()
		}
		if rtpRecv != nil {
			rtpRecv.Close()
		}
		if s.done != nil {
			close(s.done)
		}
	})
}

func (s *RemoteHostStream) wsReadLoop() {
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
				var cfg RemoteHostStreamConfigMessage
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
						cbState(RemoteHostCursorState{Shape: shape, X: x, Y: y, Visible: !hasVis || vis})
					}
				}
			case "stream.pong":
				if tf, ok := msg["t"].(float64); ok && tf > 0 {
					sent := int64(tf)
					var rttUs int64
					if sent >= 1e14 {
						rttUs = time.Now().UnixMicro() - sent
					} else {
						rttUs = (time.Now().UnixMilli() - sent) * 1000
					}
					if rttUs < 0 {
						rttUs = 0
					}
					s.UpdateRTT(time.Duration(rttUs) * time.Microsecond)
					s.mu.Lock()
					cb := s.onPong
					cbUs := s.onPongMicros
					s.mu.Unlock()
					if cb != nil {
						cb(rttUs / 1000)
					}
					if cbUs != nil {
						cbUs(rttUs)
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
				s.finish(RemoteHostAPIError(code, text))
				return
			case "stream.end":
				s.finish(ErrRemoteHostStreamEnded)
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

func (s *RemoteHostStream) applyConfig(cfg RemoteHostStreamConfigMessage) {
	s.mu.Lock()
	s.config = cfg
	existing := s.rtp
	hub := s.hub
	var pending []RemoteHostFrame
	if cfg.AVCC != "" && len(s.pendingPreConfig) > 0 {
		pending = s.pendingPreConfig
		s.pendingPreConfig = nil
	}
	s.mu.Unlock()

	for _, f := range pending {
		if f.Width <= 0 && cfg.Width > 0 {
			f.Width = cfg.Width
		}
		if f.Height <= 0 && cfg.Height > 0 {
			f.Height = cfg.Height
		}
		s.enqueueFrame(f)
	}

	if existing != nil {
		existing.UpdateDimensions(RemoteHostCodec(cfg.Codec), cfg.Width, cfg.Height)
		return
	}
	if cfg.Transport != "iroh_rtp" || cfg.SessionTag == 0 || cfg.SSRC == 0 || hub == nil {
		// Server fell back to WebSocket frames; release any pre-registered tag.
		s.mu.Lock()
		preUnreg := s.preUnreg
		s.preUnreg = nil
		s.preDgrams = nil
		s.mu.Unlock()
		if preUnreg != nil {
			preUnreg()
		}
		return
	}
	recv, err := newRemoteHostRTPReceiver(remoteHostRTPReceiverConfig{
		SessionID:   s.sessionID,
		Codec:       RemoteHostCodec(cfg.Codec),
		Hub:         hub,
		SessionTag:  cfg.SessionTag,
		SSRC:        cfg.SSRC,
		PayloadType: cfg.PayloadType,
		Width:       cfg.Width,
		Height:      cfg.Height,
		OnAudio: func(data []byte, ptsMicros int64) {
			s.mu.Lock()
			cb := s.onAudio
			s.mu.Unlock()
			if cb != nil {
				cb(data, ptsMicros)
			}
		},
	})
	if err != nil {
		return
	}
	if pi, ok := hub.PathInfo(); ok && pi.RTTMs > 0 {
		recv.SetRTT(time.Duration(pi.RTTMs) * time.Millisecond)
	}
	s.mu.Lock()
	// Drain any early RTP + FEC datagrams captured before hub.Register overwrote preTag;
	// IngestDatagram runs XOR FEC recovery and feeds Pion RTP in sequence order.
	buffered := s.preDgrams
	s.preDgrams = nil
	s.preUnreg = nil
	s.mu.Unlock()
	for _, dg := range buffered {
		recv.IngestDatagram(dg.kind, dg.payload)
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

func (s *RemoteHostStream) rtpPumpLoop(recv *remoteHostRTPReceiver) {
	for {
		select {
		case <-s.done:
			return
		case frame := <-recv.Frames():
			s.deliverFrame(frame)
		}
	}
}

func (s *RemoteHostStream) deliverFrame(frame RemoteHostFrame) {
	if frame.Codec.IsVideo() {
		s.mu.Lock()
		if s.config.AVCC == "" {
			// Over Iroh QUIC, initial RTP keyframe datagrams can arrive before
			// the WebSocket stream.config carrying AVCC/HVCC parameter sets.
			// Buffer from the newest keyframe so applyConfig delivers Frame 1
			// as soon as AVCC arrives instead of dropping it before decode.
			if frame.Keyframe {
				s.pendingPreConfig = []RemoteHostFrame{frame}
			} else if len(s.pendingPreConfig) == 0 {
				s.pendingPreConfig = []RemoteHostFrame{frame}
			} else if len(s.pendingPreConfig) < 4 {
				s.pendingPreConfig = append(s.pendingPreConfig, frame)
			}
			s.mu.Unlock()
			return
		}
		if frame.Width <= 0 && s.config.Width > 0 {
			frame.Width = s.config.Width
		}
		if frame.Height <= 0 && s.config.Height > 0 {
			frame.Height = s.config.Height
		}
		s.mu.Unlock()
	}
	s.enqueueFrame(frame)
}

func (s *RemoteHostStream) enqueueFrame(frame RemoteHostFrame) {
	if frame.Codec.IsVideo() {
		if s.dropWaitIDR.Load() && !frame.Keyframe {
			return
		}
		if frame.Keyframe && s.dropWaitIDR.Swap(false) {
			// Drain superseded pre-IDR backlog so the fresh keyframe plays immediately.
			for {
				select {
				case <-s.frames:
				default:
					goto trySend
				}
			}
		}
	}
trySend:
	select {
	case <-s.done:
		return
	case s.frames <- frame:
	default:
		// Never block the control/RTP reader if the decoder is briefly behind.
		if frame.Codec.IsVideo() {
			if frame.Keyframe {
				for {
					select {
					case <-s.frames:
					default:
						goto sendKF
					}
				}
			sendKF:
				select {
				case s.frames <- frame:
				case <-s.done:
				}
				return
			}
			// Never drop a single mid-GOP P-frame and corrupt VideoToolbox's
			// reference buffer; cleanly wait for the next IDR keyframe instead.
			s.dropWaitIDR.Store(true)
			go func() { _ = s.RequestKeyframe() }()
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
func (s *RemoteHostStream) ReadFrame(ctx context.Context) (RemoteHostFrame, error) {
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
			return RemoteHostFrame{}, ErrRemoteHostStreamEnded
		}
		return RemoteHostFrame{}, err
	case <-ctx.Done():
		return RemoteHostFrame{}, ctx.Err()
	}
}

// RequestKeyframe asks the server to send a fresh IDR frame. Over Iroh RTP it
// sends an RTCP PLI datagram directly (zero head-of-line blocking) and falls
// back to the WebSocket control message otherwise.
func (s *RemoteHostStream) RequestKeyframe() error {
	if s == nil {
		return ErrRemoteHostStreamEnded
	}
	s.mu.Lock()
	rtpRecv := s.rtp
	s.mu.Unlock()
	if rtpRecv != nil {
		if err := rtpRecv.SendPLI(); err == nil {
			return nil
		}
	}
	return s.sendWSKeyframeRequest()
}

// RequestKeyframeReliable sends a reliable WebSocket keyframe request
// (throttled to 500ms) for recovery when unreliable RTCP PLI datagrams are lost
// over high-RTT or congested relay links.
func (s *RemoteHostStream) RequestKeyframeReliable() error {
	if s == nil || s.ws == nil {
		return ErrRemoteHostStreamEnded
	}
	now := time.Now()
	s.mu.Lock()
	if !s.lastWSKeyframeReq.IsZero() && now.Sub(s.lastWSKeyframeReq) < 500*time.Millisecond {
		s.mu.Unlock()
		return nil
	}
	s.lastWSKeyframeReq = now
	s.mu.Unlock()
	return s.sendWSKeyframeRequest()
}

func (s *RemoteHostStream) sendWSKeyframeRequest() error {
	if s == nil || s.ws == nil {
		return ErrRemoteHostStreamEnded
	}
	raw, _ := json.Marshal(map[string]string{"type": "stream.request_keyframe", "session_id": s.sessionID})
	s.wsWriteMu.Lock()
	defer s.wsWriteMu.Unlock()
	return s.ws.WriteText(raw)
}

// PipelineTiming returns the latest measured 6-stage frame pipeline timings.
func (s *RemoteHostStream) PipelineTiming() RemoteHostPipelineTiming {
	if s == nil {
		return RemoteHostPipelineTiming{}
	}
	s.mu.Lock()
	rtpRecv := s.rtp
	s.mu.Unlock()
	if rtpRecv != nil {
		return rtpRecv.LatestTiming()
	}
	return RemoteHostPipelineTiming{}
}

// UpdateRTT informs the RTP reassembler of the latest measured network RTT so
// NACK wait budgets adapt automatically across LAN and high-latency relays.
func (s *RemoteHostStream) UpdateRTT(rtt time.Duration) {
	if s == nil || rtt <= 0 {
		return
	}
	s.mu.Lock()
	rtpRecv := s.rtp
	s.mu.Unlock()
	if rtpRecv != nil {
		rtpRecv.SetRTT(rtt)
	}
}

// SendInputAsync enqueues one control batch onto this stream's single ordered
// input sender without ever blocking the UI thread with FFI/network I/O.
// Pure mouse_move events coalesce to the newest coordinate and flush via
// zero-HOL 25-byte QUIC datagrams on Iroh (or reliable WS fallback otherwise).
func (s *RemoteHostStream) SendInputAsync(leaseID string, events []RemoteHostInputEvent) {
	if s == nil || leaseID == "" || len(events) == 0 {
		return
	}
	if len(events) == 1 && events[0].Kind == "mouse_move" {
		evCopy := events[0]
		s.inputMu.Lock()
		s.pendingMove = &evCopy
		s.pendingMoveLease = leaseID
		s.inputMu.Unlock()
		s.wakeInputLoop()
		return
	}
	batchEvents := append([]RemoteHostInputEvent(nil), events...)
	s.inputMu.Lock()
	if s.pendingMove != nil && s.pendingMoveLease == leaseID {
		// Flush latest coalesced pointer position immediately ahead of clicks/scrolls.
		batchEvents = append([]RemoteHostInputEvent{*s.pendingMove}, batchEvents...)
		s.pendingMove = nil
	}
	if len(s.inputQueue) < 64 {
		s.inputQueue = append(s.inputQueue, remoteHostInputBatch{leaseID: leaseID, events: batchEvents})
	}
	s.inputMu.Unlock()
	s.wakeInputLoop()
}

// SendClipboardAsync enqueues a clipboard update onto the same ordered input
// queue as keyboard/pointer events so Cmd+V never races ahead of clipboard.set.
func (s *RemoteHostStream) SendClipboardAsync(leaseID string, text *string, png []byte) {
	if s == nil || leaseID == "" || (text == nil && len(png) == 0) {
		return
	}
	var textCopy *string
	if text != nil {
		v := *text
		textCopy = &v
	}
	var pngCopy []byte
	if len(png) > 0 && len(png) <= 4<<20 {
		pngCopy = append([]byte(nil), png...)
	}
	if textCopy == nil && len(pngCopy) == 0 {
		return
	}
	s.inputMu.Lock()
	if len(s.inputQueue) < 64 {
		s.inputQueue = append(s.inputQueue, remoteHostInputBatch{
			leaseID:       leaseID,
			clipboardText: textCopy,
			clipboardPNG:  pngCopy,
		})
	}
	s.inputMu.Unlock()
	s.wakeInputLoop()
}

func (s *RemoteHostStream) wakeInputLoop() {
	if s.inputWake == nil {
		return
	}
	select {
	case s.inputWake <- struct{}{}:
	default:
	}
}

func (s *RemoteHostStream) inputLoop() {
	for {
		select {
		case <-s.done:
			return
		case <-s.inputWake:
		}
		for {
			select {
			case <-s.done:
				return
			default:
			}
			s.inputMu.Lock()
			var batch remoteHostInputBatch
			hasBatch := false
			isPureMove := false
			if len(s.inputQueue) > 0 {
				batch = s.inputQueue[0]
				s.inputQueue = s.inputQueue[1:]
				hasBatch = true
			} else if s.pendingMove != nil {
				batch = remoteHostInputBatch{
					leaseID: s.pendingMoveLease,
					events:  []RemoteHostInputEvent{*s.pendingMove},
				}
				s.pendingMove = nil
				hasBatch = true
				isPureMove = true
			}
			s.inputMu.Unlock()
			if !hasBatch {
				break
			}
			if batch.clipboardText != nil {
				_ = s.SetClipboard(batch.leaseID, *batch.clipboardText)
			}
			if len(batch.clipboardPNG) > 0 {
				_ = s.SetClipboardImage(batch.leaseID, batch.clipboardPNG)
			}
			if len(batch.events) == 0 {
				continue
			}
			var seq uint32
			if isPureMove && len(batch.events) == 1 {
				seq = s.inputSeq.Add(1)
				s.mu.Lock()
				hub := s.hub
				rtpRecv := s.rtp
				tag := s.config.SessionTag
				s.mu.Unlock()
				if hub != nil && rtpRecv != nil && tag != 0 {
					ev := batch.events[0]
					pkt := encodeFastMouseMoveDatagram(seq, ev.DisplayID, ev.X, ev.Y, ev.Modifiers)
					if hub.Send(tag, irohDgramKindInput, pkt) == nil {
						continue
					}
				}
			} else if remoteHostEventsHavePointerPosition(batch.events) {
				seq = s.inputSeq.Add(1)
			}
			if err := s.sendInputWithSeq(batch.leaseID, batch.events, seq); err != nil {
				select {
				case <-s.done:
					return
				default:
				}
			}
		}
	}
}

func remoteHostEventsHavePointerPosition(events []RemoteHostInputEvent) bool {
	for i := range events {
		switch events[i].Kind {
		case "mouse_move", "mouse_down", "mouse_up":
			return true
		}
	}
	return false
}

// SendInput forwards one control batch over this media connection's isolated
// reliable control stream.
func (s *RemoteHostStream) SendInput(leaseID string, events []RemoteHostInputEvent) error {
	var seq uint32
	if s != nil && remoteHostEventsHavePointerPosition(events) {
		seq = s.inputSeq.Add(1)
	}
	return s.sendInputWithSeq(leaseID, events, seq)
}

func (s *RemoteHostStream) sendInputWithSeq(leaseID string, events []RemoteHostInputEvent, seq uint32) error {
	if s == nil || s.ws == nil {
		return ErrRemoteHostStreamEnded
	}
	msg := map[string]any{
		"type": "input", "session_id": s.sessionID, "lease_id": leaseID, "events": events,
	}
	if seq != 0 {
		msg["seq"] = seq
	}
	raw, _ := json.Marshal(msg)
	s.wsWriteMu.Lock()
	defer s.wsWriteMu.Unlock()
	return s.ws.WriteText(raw)
}

// Close releases the media connection and stops any RTP/NACK/TWCC receiver.
func (s *RemoteHostStream) Close() error {
	if s == nil {
		return nil
	}
	s.finish(ErrRemoteHostStreamEnded)
	if s.ws == nil {
		return nil
	}
	return s.ws.CloseWithStatus(WSCloseNormal, "")
}
