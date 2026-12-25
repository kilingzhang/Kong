package kongrpc

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"strconv"
	"sync"
	"time"

	"kong/internal/kongproto"
	"kong/internal/transport/remotertp"
)

// StartHostStream starts a capture and opens its media stream in one request,
// so the first picture needs one round trip. Config tells what the host began.
func (c *Client) StartHostStream(ctx context.Context, opts kongproto.RemoteHostCaptureOptions) (*RemoteHostStream, error) {
	start, err := json.Marshal(opts)
	if err != nil {
		return nil, err
	}
	s, err := c.dialHostStream(ctx, url.Values{"start": {string(start)}})
	if !withoutCombinedStart(err) {
		return s, err
	}
	if opts.Replaces != "" {
		_ = c.Call(ctx, "remotehost.capture.stop", map[string]any{"session_id": opts.Replaces}, nil)
	}
	var res kongproto.RemoteHostStartResult
	if err := c.Call(ctx, "remotehost.capture.start", opts, &res); err != nil {
		return nil, err
	}
	s, err = c.dialHostStream(ctx, url.Values{"session_id": {res.SessionID}, "ticket": {res.Ticket}})
	if err != nil {
		go func() {
			stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			_ = c.Call(stopCtx, "remotehost.capture.stop", map[string]any{"session_id": res.SessionID}, nil)
		}()
	}
	return s, err
}

// withoutCombinedStart reports whether err is the answer of a host of version
// 0.2.69-beta.6 or older, which wants a ticket for every media stream.
func withoutCombinedStart(err error) bool {
	apiErr, ok := kongproto.AsAPIError(err)
	return ok && apiErr.Code == kongproto.ErrCodeInvalidTicket
}

// dialHostStream opens /api/host/stream with the client's own credential and
// its name, by which a node client's server bridges its media. It returns once
// the host has described the stream.
func (c *Client) dialHostStream(ctx context.Context, q url.Values) (*RemoteHostStream, error) {
	opts := c.buildWSDialOptions(kongproto.RemoteHostProtocol)
	opts.DisableCompression = true
	opts.Headers.Set(kongproto.HeaderClient, c.id)

	// The connection first: with it the link is up, also one that is just being
	// made anew, and it is known whether it carries datagrams.
	conn, err := c.dialLane(ctx, kongproto.LaneInteractive)
	if err != nil {
		return nil, err
	}
	hub := c.mediaDatagrams(ctx)
	var (
		preTag   uint32
		preUnreg func()
		preMu    sync.Mutex
		preBuf   []remotertp.RemoteHostBufferedDatagram
	)
	if hub != nil && hub.MaxPayloadSize() >= remotertp.RemoteHostRTPMinDatagramMTU {
		preTag = remotertp.RandomUint32NonZero()
		// Register before the connection is up, so that the very first pictures
		// cannot come before anyone listens.
		preUnreg = hub.Register(preTag, func(kind byte, payload []byte) {
			if (kind != kongproto.IrohDgramKindRTP && kind != kongproto.IrohDgramKindParity && kind != kongproto.IrohDgramKindAudio) || len(payload) == 0 {
				return
			}
			preMu.Lock()
			if len(preBuf) < 640 {
				preBuf = append(preBuf, remotertp.RemoteHostBufferedDatagram{
					Kind:    kind,
					Payload: append([]byte(nil), payload...),
				})
			}
			preMu.Unlock()
		})
		q.Set("media", "iroh_rtp")
		q.Set("tag", strconv.FormatUint(uint64(preTag), 16))
	}

	ws, err := DialWebSocketWithOptions(ctx, func(context.Context) (net.Conn, error) {
		return conn, nil
	}, c.nodePathPrefix("")+"/api/host/stream?"+q.Encode(), opts)
	if err != nil {
		if preUnreg != nil {
			preUnreg()
		}
		return nil, err
	}
	if ws.Subprotocol() != kongproto.RemoteHostProtocol {
		if preUnreg != nil {
			preUnreg()
		}
		_ = ws.CloseWithStatus(kongproto.WSCloseProtocolError, "remotehost subprotocol required")
		return nil, errors.New("remotehost: server did not negotiate kong.remotehost.v1")
	}
	// Clear dial handshake deadline so static screens never time out waiting
	// for frames; connection ping keepalive proves liveness instead.
	_ = ws.SetReadDeadline(time.Time{})

	// Re-read the hub after the dial in case the client's link was replaced
	// meanwhile and the earlier hub closed with it.
	liveHub := c.currentMediaDatagrams()
	needsKF := false
	if liveHub != hub {
		if preUnreg != nil {
			preUnreg()
			preUnreg = nil
		}
		preMu.Lock()
		preBuf = nil
		preMu.Unlock()
		hub = liveHub
		if hub != nil && preTag != 0 && hub.MaxPayloadSize() >= remotertp.RemoteHostRTPMinDatagramMTU {
			needsKF = true
		} else {
			preTag = 0
		}
	}

	var hubBaseTx, hubBaseRx uint64
	if hub != nil {
		hubBaseTx, hubBaseRx = hub.WireBytes()
	}
	s := &RemoteHostStream{
		ws:            ws,
		hub:           hub,
		hubBaseTx:     hubBaseTx,
		hubBaseRx:     hubBaseRx,
		preTag:        preTag,
		needsKeyframe: needsKF,
		reasm:         remotertp.NewRemoteHostFrameReassembler(""),
		frames:        make(chan kongproto.RemoteHostFrame, 32),
		done:          make(chan struct{}),
		configured:    make(chan struct{}),
		inputSender: RemoteHostInputSender{
			inputWake: make(chan struct{}, 1),
		},
	}
	nowUnix := time.Now().UnixNano()
	s.lastWSReadUnix.Store(nowUnix)
	s.lastPongUnix.Store(nowUnix)
	if preTag != 0 && hub != nil {
		// From here on the stream itself keeps them, until applyConfig hands
		// them to the receiver.
		s.preUnreg = hub.Register(preTag, func(kind byte, payload []byte) {
			if (kind != kongproto.IrohDgramKindRTP && kind != kongproto.IrohDgramKindParity && kind != kongproto.IrohDgramKindAudio) || len(payload) == 0 {
				return
			}
			s.mu.Lock()
			rtpRecv := s.rtp
			if rtpRecv == nil && len(s.preDgrams) < 640 {
				s.preDgrams = append(s.preDgrams, remotertp.RemoteHostBufferedDatagram{
					Kind:    kind,
					Payload: append([]byte(nil), payload...),
				})
			}
			s.mu.Unlock()
			if rtpRecv != nil {
				rtpRecv.IngestDatagram(kind, payload)
			}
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
	select {
	case <-s.configured:
		return s, nil
	case <-s.done:
		_ = s.Close()
		return nil, s.endError()
	case <-ctx.Done():
		_ = s.Close()
		return nil, ctx.Err()
	}
}
