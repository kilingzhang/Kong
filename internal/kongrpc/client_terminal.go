package kongrpc

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"runtime"
	"strings"

	"sync"

	"kong/internal/kongproto"
	"kong/internal/transport/meshconn"
)

// DialTerminalStream opens a binary `kong.terminal.v1` WebSocket stream for
// terminalID and adapts it into a *StreamConn.
func (c *Client) DialTerminalStream(ctx context.Context, terminalID string, onMeta func(kongproto.SessionInfo)) (*StreamConn, error) {
	return c.DialNodeTerminalStream(ctx, "", terminalID, onMeta)
}

// DialNodeTerminalStream opens a binary `kong.terminal.v1` WebSocket stream for
// terminalID on target nodeID (empty or ingress hostID targets this server directly;
// any other nodeID tunnels transparently through `/api/mesh/node/<nodeID>/api/data`).
func (c *Client) DialNodeTerminalStream(ctx context.Context, nodeID, terminalID string, onMeta func(kongproto.SessionInfo)) (*StreamConn, error) {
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
	return NewClientStreamConn(&WsFrameRWC{WS: ws, ServerSide: false}, onMeta), nil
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

// StreamConn adapts a binary kongproto.FrameReadWriteCloser into an io.ReadWriteCloser +
// ResizePixels/ClearScreen/UseTheme connection suitable for terminal.Options{Conn, ResizeByConn}.
type terminalGrid interface {
	Size() (cols, rows int)
	Resize(cols, rows int)
}

type StreamConn struct {
	rwc    kongproto.FrameReadWriteCloser
	onMeta func(kongproto.SessionInfo)

	writeMu   sync.Mutex
	closeOnce sync.Once
	closeErr  error

	mu              sync.Mutex
	term            terminalGrid
	pending         []byte
	frameBeforeBind bool
	lastCols        int
	lastRows        int
}

func NewClientStreamConn(rwc kongproto.FrameReadWriteCloser, onMeta func(kongproto.SessionInfo)) *StreamConn {
	return &StreamConn{
		rwc:    rwc,
		onMeta: onMeta,
	}
}

func (c *StreamConn) BindTerminal(t terminalGrid) {
	c.mu.Lock()
	c.term = t
	needReset := c.frameBeforeBind
	cols, rows := c.lastCols, c.lastRows
	c.frameBeforeBind = false
	c.mu.Unlock()

	if needReset && t != nil {
		if cols > 0 && rows > 0 {
			curCols, curRows := t.Size()
			if curCols != cols || curRows != rows {
				t.Resize(cols, rows)
			}
		}
		_ = c.writeFrame([]byte{kongproto.OpReset})
	}
}

func (c *StreamConn) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}

	c.mu.Lock()
	if len(c.pending) > 0 {
		n := copy(p, c.pending)
		if n < len(c.pending) {
			c.pending = c.pending[n:]
		} else {
			c.pending = nil
		}
		c.mu.Unlock()
		return n, nil
	}
	c.mu.Unlock()

	for {
		frame, err := c.rwc.ReadFrame()
		if err != nil {
			if errors.Is(err, io.ErrClosedPipe) {
				return 0, io.EOF
			}
			return 0, err
		}
		if len(frame) == 0 {
			continue
		}
		switch frame[0] {
		case kongproto.OpMeta:
			var info kongproto.SessionInfo
			if json.Unmarshal(frame[1:], &info) == nil && c.onMeta != nil {
				c.onMeta(info)
			}

		case kongproto.OpFrame:
			if len(frame) < 5 {
				continue
			}
			cols := max(int(binary.BigEndian.Uint16(frame[1:3])), 1)
			rows := max(int(binary.BigEndian.Uint16(frame[3:5])), 1)
			vtBytes := frame[5:]

			c.mu.Lock()
			term := c.term
			if term == nil {
				c.frameBeforeBind = true
				c.lastCols = cols
				c.lastRows = rows
			}
			c.mu.Unlock()

			// Resize bound terminal in lockstep BEFORE returning VT bytes so line
			// wrapping and cursor placement match the server's Mirror layout.
			if term != nil {
				curCols, curRows := term.Size()
				if curCols != cols || curRows != rows {
					term.Resize(cols, rows)
				}
			}

			if len(vtBytes) == 0 {
				continue
			}
			n := copy(p, vtBytes)
			if n < len(vtBytes) {
				c.mu.Lock()
				c.pending = append([]byte(nil), vtBytes[n:]...)
				c.mu.Unlock()
			}
			return n, nil
		}
	}
}

func (c *StreamConn) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	written := 0
	for len(p) > 0 {
		chunk := p
		if len(chunk) > kongproto.MaxInputChunkBytes {
			chunk = p[:kongproto.MaxInputChunkBytes]
		}
		if err := c.writeFrame(kongproto.EncodeInputMsg(chunk)); err != nil {
			return written, err
		}
		written += len(chunk)
		p = p[len(chunk):]
	}
	return written, nil
}

func (c *StreamConn) ResizePixels(cols, rows, cellW, cellH int) error {
	return c.writeFrame(kongproto.EncodeResizeMsg(cols, rows, cellW, cellH))
}

func (c *StreamConn) ClearScreen() error {
	return c.writeFrame([]byte{kongproto.OpClear})
}

func (c *StreamConn) Close() error {
	c.closeOnce.Do(func() {
		c.closeErr = c.rwc.Close()
	})
	return c.closeErr
}

func (c *StreamConn) writeFrame(frame []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return c.rwc.WriteFrame(frame)
}
