package kongrpc

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"kong/internal/kongproto"
	"kong/internal/transport/meshconn"
	"kong/internal/transport/remotertp"
	"sync"
	"sync/atomic"
	"time"
)

// RemoteHostMaxClipboardImageBytes caps outbound and inbound inline PNG
// clipboard payloads so base64 JSON stays strictly under kongproto.MaxMessageBytes.
const RemoteHostMaxClipboardImageBytes = 700 * 1024

// ErrRemoteHostStreamEnded is returned by ReadFrame when the server ends the
// media stream normally, which is how a snapshot capture finishes. It is
// deliberately not an error condition for the viewer.
var ErrRemoteHostStreamEnded = errors.New("remotehost: stream ended")

type recentVideoKeyframe struct {
	frame kongproto.RemoteHostFrame
	at    time.Time
}

// RemoteHostStream is one authenticated media connection from a client to a host
// session. Over a device link the pictures and the sound arrive as datagrams
// (remotertp.RemoteHostRTPReceiver), and this WebSocket carries control
// messages, clicks and keys. Without a link, and for snapshots, the WebSocket
// carries the pictures too.
type RemoteHostStream struct {
	ws                *WSConn
	wsWriteMu         sync.Mutex
	hub               *meshconn.DatagramHub
	hubBaseTx         uint64
	hubBaseRx         uint64
	sessionID         string
	mu                sync.Mutex
	config            remotertp.RemoteHostStreamConfigMessage
	configGen         atomic.Uint64
	rtp               *remotertp.RemoteHostRTPReceiver
	preTag            uint32
	preUnreg          func()
	preDgrams         []remotertp.RemoteHostBufferedDatagram
	needsKeyframe     bool
	pendingPreConfig  []kongproto.RemoteHostFrame
	recentKF          recentVideoKeyframe
	lastWSKeyframeReq time.Time
	termErr           error
	cursorShape       string
	onCursor          func(shape string)
	onCursorState     func(state kongproto.RemoteHostCursorState)
	onClipboard       func(text string)
	onClipboardImage  func(png []byte)
	onAudio           func(data []byte, ptsMicros int64)
	onPong            func(rttMs int64)
	onPongMicros      func(rttUs int64)
	onControlReleased func(leaseID, reason string)
	reasm             *remotertp.RemoteHostFrameReassembler
	frames            chan kongproto.RemoteHostFrame
	dropWaitIDR       atomic.Bool
	telemetryEnabled  atomic.Bool
	background        atomic.Bool
	lastTelemetry     kongproto.RemoteHostStreamTelemetry
	done              chan struct{}
	configured        chan struct{} // closed when the host has described the stream
	configuredOnce    sync.Once
	once              sync.Once
	lastWSReadUnix    atomic.Int64
	lastPongUnix      atomic.Int64
	resumeProbeUnix   atomic.Int64
	inputSender       RemoteHostInputSender
}

// Config is the latest stream configuration announced by the host.
func (s *RemoteHostStream) Config() remotertp.RemoteHostStreamConfigMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.config
}

// ConfigGen returns a monotonically increasing counter bumped whenever stream.config changes.
func (s *RemoteHostStream) ConfigGen() uint64 {
	if s == nil {
		return 0
	}
	return s.configGen.Load()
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
func (s *RemoteHostStream) OnCursorState(fn func(state kongproto.RemoteHostCursorState)) {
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

// SetTelemetryEnabled toggles piggybacked host telemetry requests on stream.ping.
func (s *RemoteHostStream) SetTelemetryEnabled(enabled bool) {
	if s == nil {
		return
	}
	s.telemetryEnabled.Store(enabled)
}

// Ping sends a lightweight timestamped ping to measure true stream RTT.
func (s *RemoteHostStream) Ping(nowMs int64) error {
	if s == nil {
		return ErrRemoteHostStreamEnded
	}
	return s.ping(nowMs, s.telemetryEnabled.Load())
}

// PingWithTelemetry sends stream.ping explicitly requesting host telemetry on pong.
func (s *RemoteHostStream) PingWithTelemetry(nowMs int64) error {
	return s.ping(nowMs, true)
}

func (s *RemoteHostStream) ping(nowMs int64, telemetry bool) error {
	if s == nil || s.ws == nil {
		return ErrRemoteHostStreamEnded
	}
	msg := map[string]any{
		"type": "stream.ping", "session_id": s.sessionID, "t": nowMs,
	}
	if telemetry {
		msg["telemetry"] = true
	}
	raw, _ := json.Marshal(msg)
	s.wsWriteMu.Lock()
	defer s.wsWriteMu.Unlock()
	return s.ws.WriteText(raw)
}

// SetClipboardImage sends a PNG image to the host pasteboard under an active control lease.
func (s *RemoteHostStream) SetClipboardImage(leaseID string, png []byte) error {
	if len(png) == 0 || len(png) > RemoteHostMaxClipboardImageBytes {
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

// SetStreamLimits dynamically updates encoder FPS, bitrate, and capture scale
// caps for this viewer session without restarting capture.
func (s *RemoteHostStream) SetStreamLimits(maxFPS, maxBitrateBps int, scale float64) error {
	if s == nil || s.ws == nil {
		return ErrRemoteHostStreamEnded
	}
	raw, _ := json.Marshal(map[string]any{
		"type":            "stream.limits",
		"session_id":      s.sessionID,
		"max_fps":         maxFPS,
		"max_bitrate_bps": maxBitrateBps,
		"scale":           scale,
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

// endError returns why the stream ended.
func (s *RemoteHostStream) endError() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.termErr == nil {
		return ErrRemoteHostStreamEnded
	}
	return s.termErr
}

func (s *RemoteHostStream) wsReadLoop() {
	for {
		op, payload, err := s.ws.ReadMessage()
		if err != nil {
			s.finish(err)
			return
		}
		s.lastWSReadUnix.Store(time.Now().UnixNano())
		if op == WsOpText {
			var msg map[string]any
			if json.Unmarshal(payload, &msg) != nil {
				continue
			}
			switch msg["type"] {
			case "stream.config":
				var cfg remotertp.RemoteHostStreamConfigMessage
				if json.Unmarshal(payload, &cfg) == nil {
					s.applyConfig(cfg)
					s.configuredOnce.Do(func() { close(s.configured) })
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
						cbState(kongproto.RemoteHostCursorState{Shape: shape, X: x, Y: y, Visible: !hasVis || vis})
					}
				}
			case "stream.pong":
				s.recordPongTimestamp()
				if _, hasTel := msg["telemetry"]; hasTel {
					var env struct {
						Telemetry *kongproto.RemoteHostStreamTelemetry `json:"telemetry"`
					}
					if json.Unmarshal(payload, &env) == nil && env.Telemetry != nil {
						s.mu.Lock()
						s.lastTelemetry = *env.Telemetry
						s.mu.Unlock()
					}
				}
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
				s.finish(kongproto.RemoteHostAPIError(code, text))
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

func (s *RemoteHostStream) applyConfig(cfg remotertp.RemoteHostStreamConfigMessage) {
	s.mu.Lock()
	if s.sessionID == "" {
		s.sessionID = cfg.SessionID
	}
	prevCfg := s.config
	s.config = cfg
	s.configGen.Add(1)
	existing := s.rtp
	hub := s.hub
	var pending []kongproto.RemoteHostFrame
	if cfg.AVCC != "" && len(s.pendingPreConfig) > 0 {
		pending = s.pendingPreConfig
		s.pendingPreConfig = nil
	}
	var replayKF *kongproto.RemoteHostFrame
	configChanged := cfg.AVCC != "" && prevCfg.AVCC != "" &&
		(cfg.AVCC != prevCfg.AVCC || cfg.Width != prevCfg.Width || cfg.Height != prevCfg.Height || cfg.Codec != prevCfg.Codec)
	if configChanged && len(pending) == 0 && s.recentKF.frame.Keyframe && len(s.recentKF.frame.Data) > 0 && time.Since(s.recentKF.at) <= 500*time.Millisecond {
		cp := s.recentKF.frame
		cp.Data = append([]byte(nil), cp.Data...)
		if cfg.Width > 0 {
			cp.Width = cfg.Width
		}
		if cfg.Height > 0 {
			cp.Height = cfg.Height
		}
		replayKF = &cp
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
		existing.SetSize(cfg.Width, cfg.Height)
		if replayKF != nil {
			s.dropWaitIDR.Store(false)
			s.enqueueFrame(*replayKF)
		}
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
		if replayKF != nil {
			s.dropWaitIDR.Store(false)
			s.enqueueFrame(*replayKF)
		}
		return
	}
	recv, err := remotertp.NewRemoteHostRTPReceiver(remotertp.RemoteHostRTPReceiverConfig{
		Hub:           hub,
		SessionTag:    cfg.SessionTag,
		SSRC:          cfg.SSRC,
		Width:         cfg.Width,
		Height:        cfg.Height,
		DeferRegister: true,
		OnAudio: func(data []byte, ptsMicros int64) {
			s.mu.Lock()
			cb := s.onAudio
			s.mu.Unlock()
			if cb != nil {
				cb(data, ptsMicros)
			}
		},
		OnPLIRequested: func() {
			_ = s.RequestKeyframeReliable()
		},
	})
	if err != nil {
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
	if pi, ok := hub.PathInfo(); ok && pi.RTTMs > 0 {
		recv.SetRTT(time.Duration(pi.RTTMs) * time.Millisecond)
	}
	recv.SetBackground(s.background.Load())
	s.mu.Lock()
	select {
	case <-s.done:
		preUnreg := s.preUnreg
		s.preUnreg = nil
		s.preDgrams = nil
		s.mu.Unlock()
		if preUnreg != nil {
			preUnreg()
		}
		recv.Close()
		return
	default:
	}
	if s.rtp != nil {
		s.mu.Unlock()
		recv.Close()
		return
	}
	// The datagrams that came before go first, under the lock that the handler
	// registered early takes too, so none is lost or overtaken.
	for _, dg := range s.preDgrams {
		recv.IngestDatagram(dg.Kind, dg.Payload)
	}
	s.preDgrams = nil
	preUnreg := s.preUnreg
	s.preUnreg = nil
	preTag := s.preTag
	askKF := s.needsKeyframe
	s.needsKeyframe = false
	s.rtp = recv
	s.mu.Unlock()

	if preUnreg != nil && cfg.SessionTag != preTag {
		preUnreg()
	}
	recv.RegisterHub()

	if askKF {
		go func() {
			_ = recv.SendPLI()
			_ = s.RequestKeyframe()
		}()
	}

	go s.rtpPumpLoop(recv)
}

func (s *RemoteHostStream) rtpPumpLoop(recv *remotertp.RemoteHostRTPReceiver) {
	for {
		select {
		case <-s.done:
			return
		case frame := <-recv.Frames():
			s.deliverFrame(frame)
		}
	}
}

func (s *RemoteHostStream) deliverFrame(frame kongproto.RemoteHostFrame) {
	if frame.Codec.IsVideo() {
		s.mu.Lock()
		if frame.Keyframe && len(frame.Data) > 0 {
			kfCopy := frame
			kfCopy.Data = append([]byte(nil), frame.Data...)
			s.recentKF = recentVideoKeyframe{
				frame: kfCopy,
				at:    time.Now(),
			}
		}
		if s.config.AVCC == "" {
			// The first pictures can overtake the message that tells how to
			// decode them, so they wait for it, from the newest full one on.
			tooMany := false
			switch {
			case frame.Keyframe:
				s.pendingPreConfig = []kongproto.RemoteHostFrame{frame}
			case len(s.pendingPreConfig) == 0:
			case len(s.pendingPreConfig) < cap(s.frames):
				s.pendingPreConfig = append(s.pendingPreConfig, frame)
			default:
				// Those after a picture that is left out are of no use.
				s.pendingPreConfig = nil
				s.dropWaitIDR.Store(true)
				tooMany = true
			}
			s.mu.Unlock()
			if tooMany {
				go func() { _ = s.RequestKeyframe() }()
			}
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

func (s *RemoteHostStream) enqueueFrame(frame kongproto.RemoteHostFrame) {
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
func (s *RemoteHostStream) ReadFrame(ctx context.Context) (kongproto.RemoteHostFrame, error) {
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
		return kongproto.RemoteHostFrame{}, s.endError()
	case <-ctx.Done():
		return kongproto.RemoteHostFrame{}, ctx.Err()
	}
}

// RequestKeyframe asks the host for a full picture, by a datagram if the
// pictures come that way.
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

// RequestKeyframeReliable asks for a full picture over the WebSocket, where the
// request cannot get lost, at most twice a second.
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
func (s *RemoteHostStream) PipelineTiming() kongproto.RemoteHostPipelineTiming {
	if s == nil {
		return kongproto.RemoteHostPipelineTiming{}
	}
	s.mu.Lock()
	rtpRecv := s.rtp
	s.mu.Unlock()
	if rtpRecv != nil {
		return rtpRecv.LatestTiming()
	}
	return kongproto.RemoteHostPipelineTiming{}
}

// ServerTelemetry returns the latest host-side telemetry piggybacked on stream.pong.
func (s *RemoteHostStream) ServerTelemetry() kongproto.RemoteHostStreamTelemetry {
	if s == nil {
		return kongproto.RemoteHostStreamTelemetry{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastTelemetry
}

// NetworkStats says what became of the packets of the last two seconds.
func (s *RemoteHostStream) NetworkStats() kongproto.RemoteHostReceiverNetStats {
	if s == nil {
		return kongproto.RemoteHostReceiverNetStats{}
	}
	s.mu.Lock()
	rtpRecv := s.rtp
	s.mu.Unlock()
	if rtpRecv != nil {
		return rtpRecv.NetworkStats()
	}
	return kongproto.RemoteHostReceiverNetStats{}
}

// SetBackground tells whether anyone sees the stream. While nobody does, it
// asks for no full pictures by itself.
func (s *RemoteHostStream) SetBackground(bg bool) {
	if s == nil {
		return
	}
	s.background.Store(bg)
	s.mu.Lock()
	rtpRecv := s.rtp
	s.mu.Unlock()
	if rtpRecv != nil {
		rtpRecv.SetBackground(bg)
	}
}

// PLISentCount returns how often a full picture was asked for by datagram.
func (s *RemoteHostStream) PLISentCount() uint64 {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	rtpRecv := s.rtp
	s.mu.Unlock()
	if rtpRecv != nil {
		return rtpRecv.PLISentCount()
	}
	return 0
}

// UpdateRTT takes in the newest round trip of the road, which decides how long
// the viewer waits before it asks for a missing packet again.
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

// WireBytes returns the cumulative WebSocket and datagram wire bytes sent
// and received by this media stream since DialHostStream succeeded.
func (s *RemoteHostStream) WireBytes() (tx, rx uint64) {
	if s == nil {
		return 0, 0
	}
	if s.ws != nil {
		tx, rx = s.ws.WireBytes()
	}
	if s.hub != nil {
		hubTx, hubRx := s.hub.WireBytes()
		if hubTx > s.hubBaseTx {
			tx += hubTx - s.hubBaseTx
		}
		if hubRx > s.hubBaseRx {
			rx += hubRx - s.hubBaseRx
		}
	}
	return tx, rx
}

// Close ends the stream.
func (s *RemoteHostStream) Close() error {
	if s == nil {
		return nil
	}
	s.finish(ErrRemoteHostStreamEnded)
	if s.ws == nil {
		return nil
	}
	return s.ws.CloseWithStatus(kongproto.WSCloseNormal, "")
}
