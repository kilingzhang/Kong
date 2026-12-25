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
	"sync/atomic"
	"time"

	"kong/internal/kongproto"
)

// terminalStartLimit is how long a terminal may take to begin: the worktree it
// opens in may have to be made again first.
const terminalStartLimit = time.Minute

// OpenNodeTerminal opens a binary `kong.terminal.v1` WebSocket stream for the
// terminal start.ID on target nodeID (empty or ingress hostID targets this
// server directly; any other nodeID tunnels transparently through
// `/api/mesh/node/<nodeID>/api/data`), and returns it with what the terminal is.
// The same request begins the terminal as start describes if it does not exist.
func (c *Client) OpenNodeTerminal(ctx context.Context, nodeID string, start kongproto.CreateParams, onMeta func(kongproto.SessionInfo)) (*StreamConn, kongproto.SessionInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, terminalStartLimit)
	defer cancel()
	create, err := json.Marshal(start)
	if err != nil {
		return nil, kongproto.SessionInfo{}, err
	}
	open := func() (*StreamConn, kongproto.SessionInfo, error) {
		conn, err := c.dialTerminal(ctx, nodeID, start.ID, string(create), onMeta)
		if err != nil {
			return nil, kongproto.SessionInfo{}, err
		}
		info, err := conn.begin(ctx)
		if err != nil {
			_ = conn.Close()
			return nil, kongproto.SessionInfo{}, err
		}
		return conn, info, nil
	}
	conn, info, err := open()
	if !withoutTerminalCreate(err) {
		return conn, info, err
	}
	if err := c.CallNode(ctx, nodeID, "terminal.create", start, nil); err != nil {
		return nil, kongproto.SessionInfo{}, err
	}
	return open()
}

// withoutTerminalCreate reports whether err is the answer of a server of version
// 0.2.69-beta.6 or older, whose streams only attach to terminals that exist.
func withoutTerminalCreate(err error) bool {
	var closed *WSCloseError
	return errors.As(err, &closed) && closed.Code == kongproto.WSCloseBlockClosed
}

// DialTerminalStream opens the stream of a terminal that exists on this server.
func (c *Client) DialTerminalStream(ctx context.Context, terminalID string, onMeta func(kongproto.SessionInfo)) (*StreamConn, error) {
	return c.dialTerminal(ctx, "", terminalID, "", onMeta)
}

func (c *Client) dialTerminal(ctx context.Context, nodeID, terminalID, create string, onMeta func(kongproto.SessionInfo)) (*StreamConn, error) {
	terminalID = strings.TrimSpace(terminalID)
	if terminalID == "" {
		return nil, errors.New("terminal_id is required")
	}
	nodeID = strings.TrimSpace(nodeID)
	path := "/api/data?terminal_id=" + url.QueryEscape(terminalID)
	if create != "" {
		path += "&create=" + url.QueryEscape(create)
	}
	if nodeID == "" || strings.EqualFold(nodeID, "local") || strings.EqualFold(nodeID, "self") || (c.ServerHostID() != "" && strings.EqualFold(nodeID, c.ServerHostID())) {
		if tok := c.takeDataTicket(terminalID); tok != "" {
			path += "&ticket=" + url.QueryEscape(tok)
		}
	} else {
		path = "/api/mesh/node/" + url.PathEscape(nodeID) + path
	}
	dialOpts := c.buildWSDialOptions(kongproto.TerminalDataSubprotocol)
	ws, err := DialWebSocketWithOptions(ctx, func(dCtx context.Context) (net.Conn, error) {
		return c.dialLane(dCtx, kongproto.LaneInteractive)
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

	seen viewerSight
}

// viewerSight is whether anybody can see the terminal of a stream.
type viewerSight struct {
	unseen atomic.Bool // as the app has it
	mu     sync.Mutex
	told   bool // unseen, as the server has it
}

func NewClientStreamConn(rwc kongproto.FrameReadWriteCloser, onMeta func(kongproto.SessionInfo)) *StreamConn {
	return &StreamConn{
		rwc:    rwc,
		onMeta: onMeta,
	}
}

// begin returns what the server says of the terminal before anything else.
func (c *StreamConn) begin(ctx context.Context) (kongproto.SessionInfo, error) {
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	var info kongproto.SessionInfo
	frame, err := c.rwc.ReadFrame()
	if err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return info, err
	}
	if len(frame) == 0 || frame[0] != kongproto.OpMeta {
		return info, errors.New("the terminal's stream does not begin with what it is")
	}
	return info, json.Unmarshal(frame[1:], &info)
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

// SetInView tells the server whether anybody can see the terminal here, which
// then sends far fewer pictures of it until somebody can. It does not wait for
// the network.
func (c *StreamConn) SetInView(inView bool) {
	s := &c.seen
	if s.unseen.Swap(!inView) == !inView {
		return
	}
	go func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if unseen := s.unseen.Load(); unseen != s.told && c.writeFrame(kongproto.EncodeInViewMsg(!unseen)) == nil {
			s.told = unseen
		}
	}()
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
