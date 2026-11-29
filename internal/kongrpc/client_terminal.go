package kongrpc

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"runtime"
	"strings"

	"kong/internal/kongproto"
	"kong/internal/termsvc"
	"kong/internal/transport/meshconn"
)

// DialTerminalStream opens a binary `kong.terminal.v1` WebSocket stream for
// terminalID and adapts it into a *termsvc.StreamConn.
func (c *Client) DialTerminalStream(ctx context.Context, terminalID string, onMeta func(termsvc.SessionInfo)) (*termsvc.StreamConn, error) {
	return c.DialNodeTerminalStream(ctx, "", terminalID, onMeta)
}

// DialNodeTerminalStream opens a binary `kong.terminal.v1` WebSocket stream for
// terminalID on target nodeID (empty or ingress hostID targets this server directly;
// any other nodeID tunnels transparently through `/api/mesh/node/<nodeID>/api/data`).
func (c *Client) DialNodeTerminalStream(ctx context.Context, nodeID, terminalID string, onMeta func(termsvc.SessionInfo)) (*termsvc.StreamConn, error) {
	terminalID = strings.TrimSpace(terminalID)
	if terminalID == "" {
		return nil, errors.New("terminal_id is required")
	}
	nodeID = strings.TrimSpace(nodeID)
	path := "/api/data?terminal_id=" + url.QueryEscape(terminalID)
	if nodeID == "" || strings.EqualFold(nodeID, "local") || strings.EqualFold(nodeID, "self") || (c.ServerHostID() != "" && strings.EqualFold(nodeID, c.ServerHostID())) {
		if tok := c.takeDataTicket(terminalID); tok != "" {
			path += "&ticket=" + url.QueryEscape(tok)
		}
	} else {
		path = "/api/mesh/node/" + url.PathEscape(nodeID) + path
	}
	dialOpts := c.buildWSDialOptions(kongproto.TerminalDataSubprotocol)
	ws, err := DialWebSocketWithOptions(ctx, func(dCtx context.Context) (net.Conn, error) {
		return c.dialTransportWithPriority(dCtx, meshconn.IrohStreamPriorityInteractive)
	}, path, dialOpts)
	if err != nil {
		return nil, err
	}
	if ws.Subprotocol() != kongproto.TerminalDataSubprotocol {
		_ = ws.CloseWithStatus(kongproto.WSCloseProtocolError, "unexpected subprotocol")
		return nil, fmt.Errorf("unexpected subprotocol %q", ws.Subprotocol())
	}
	return termsvc.NewClientStreamConn(&WsFrameRWC{WS: ws, ServerSide: false}, onMeta), nil
}

type WsFrameRWC struct {
	WS         *WSConn
	ServerSide bool
}

func (w *WsFrameRWC) ReadFrame() ([]byte, error) {
	op, payload, err := w.WS.ReadMessage()
	if err != nil {
		return nil, err
	}
	if op != wsOpBinary {
		_ = w.WS.CloseWithStatus(kongproto.WSCloseUnsupportedData, "binary frame required")
		return nil, errors.New("unexpected non-binary websocket frame")
	}
	return payload, nil
}

func (w *WsFrameRWC) WriteFrame(data []byte) error {
	return w.WS.WriteBinary(data)
}

func (w *WsFrameRWC) Close() error {
	if w.ServerSide {
		return w.WS.CloseWithStatus(kongproto.WSCloseBlockClosed, "terminal closed")
	}
	if runtime.GOOS == "ios" || runtime.GOOS == "android" {
		// Detaching a pane must cancel a stalled stream write immediately.
		return w.WS.ForceClose()
	}
	return w.WS.CloseWithStatus(kongproto.WSCloseNormal, "")
}
