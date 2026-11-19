package termsvc

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"time"
)

// Binary stream opcodes over /api/data (subprotocol kong.terminal.v1) and AttachInMemory.
const (
	OpFrame  byte = 1 // server -> client: [OpFrame][uint16BE cols][uint16BE rows][VT bytes...]
	OpMeta   byte = 2 // server -> client: [OpMeta][JSON SessionInfo]
	OpInput  byte = 3 // client -> server: [OpInput][raw bytes...]
	OpResize byte = 4 // client -> server: [OpResize][uint16BE cols][uint16BE rows][uint16BE cellW][uint16BE cellH]
	OpClear  byte = 5 // client -> server: [OpClear]
	OpTheme  byte = 6 // client -> server: [OpTheme][JSON wireTheme]
	OpReset  byte = 7 // client -> server: [OpReset]
)

const maxInputChunkBytes = 512 << 10

type SessionInfo struct {
	ID             string    `json:"id"`
	ProjectID      string    `json:"project_id,omitempty"`
	AgentSessionID string    `json:"agent_session_id,omitempty"`
	Title          string    `json:"title"`
	Cwd            string    `json:"cwd"`
	InitialCwd     string    `json:"initial_cwd"`
	Shell          string    `json:"shell"`
	Cols           int       `json:"cols"`
	Rows           int       `json:"rows"`
	Exited         bool      `json:"exited"`
	ExitCode       int       `json:"exit_code"`
	BellSeq        uint64    `json:"bell_seq,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

type CreateParams struct {
	ID             string   `json:"id,omitempty"`
	ProjectID      string   `json:"project_id,omitempty"`
	AgentSessionID string   `json:"agent_session_id,omitempty"`
	Cwd            string   `json:"cwd,omitempty"`
	Command        []string `json:"command,omitempty"`
	Env            []string `json:"env,omitempty"`
	Cols           int      `json:"cols,omitempty"`
	Rows           int      `json:"rows,omitempty"`
	Scrollback     int      `json:"scrollback,omitempty"`
	Cursor         string   `json:"cursor,omitempty"` // "block"|"bar"|"underline"
	NoBlink        bool     `json:"no_blink,omitempty"`
}

// BindSessionParams binds an existing PTY terminal to an owning Agent Session.
type BindSessionParams struct {
	TerminalID     string `json:"terminal_id"`
	AgentSessionID string `json:"agent_session_id"`
}

type ResizeParams struct {
	TerminalID string `json:"terminal_id"`
	Cols       int    `json:"cols"`
	Rows       int    `json:"rows"`
	CellWidth  int    `json:"cell_width,omitempty"`
	CellHeight int    `json:"cell_height,omitempty"`
}

type RestartParams struct {
	TerminalID string   `json:"terminal_id"`
	Cwd        string   `json:"cwd,omitempty"`
	Command    []string `json:"command,omitempty"`
}

type Event struct {
	TerminalID string `json:"terminal_id"`
	Kind       string `json:"kind"` // "title"|"cwd"|"bell"|"notify"|"exited"
	Title      string `json:"title,omitempty"`
	Body       string `json:"body,omitempty"`
	Cwd        string `json:"cwd,omitempty"`
	ExitCode   int    `json:"exit_code,omitempty"`
}

type FrameReadWriteCloser interface {
	ReadFrame() ([]byte, error)
	WriteFrame([]byte) error
	Close() error
}

func clampProtoUint16(v int) uint16 {
	return uint16(max(0, min(v, 0xFFFF)))
}

func encodeFrameMsg(cols, rows int, vt []byte) []byte {
	buf := make([]byte, 5+len(vt))
	buf[0] = OpFrame
	binary.BigEndian.PutUint16(buf[1:3], clampProtoUint16(max(cols, 1)))
	binary.BigEndian.PutUint16(buf[3:5], clampProtoUint16(max(rows, 1)))
	copy(buf[5:], vt)
	return buf
}

func encodeMetaMsg(info SessionInfo) []byte {
	raw, _ := json.Marshal(info)
	buf := make([]byte, 1+len(raw))
	buf[0] = OpMeta
	copy(buf[1:], raw)
	return buf
}

func encodeInputMsg(p []byte) []byte {
	buf := make([]byte, 1+len(p))
	buf[0] = OpInput
	copy(buf[1:], p)
	return buf
}

func encodeResizeMsg(cols, rows, cellW, cellH int) []byte {
	var buf [9]byte
	buf[0] = OpResize
	binary.BigEndian.PutUint16(buf[1:3], clampProtoUint16(max(cols, 1)))
	binary.BigEndian.PutUint16(buf[3:5], clampProtoUint16(max(rows, 1)))
	binary.BigEndian.PutUint16(buf[5:7], clampProtoUint16(cellW))
	binary.BigEndian.PutUint16(buf[7:9], clampProtoUint16(cellH))
	return buf[:]
}

// StreamConn adapts a binary FrameReadWriteCloser into an io.ReadWriteCloser +
// ResizePixels/ClearScreen/UseTheme connection suitable for terminal.Options{Conn, ResizeByConn}.
type terminalGrid interface {
	Size() (cols, rows int)
	Resize(cols, rows int)
}

type StreamConn struct {
	rwc    FrameReadWriteCloser
	onMeta func(SessionInfo)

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

func NewClientStreamConn(rwc FrameReadWriteCloser, onMeta func(SessionInfo)) *StreamConn {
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
		_ = c.writeFrame([]byte{OpReset})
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
		case OpMeta:
			var info SessionInfo
			if json.Unmarshal(frame[1:], &info) == nil && c.onMeta != nil {
				c.onMeta(info)
			}

		case OpFrame:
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
		if len(chunk) > maxInputChunkBytes {
			chunk = p[:maxInputChunkBytes]
		}
		if err := c.writeFrame(encodeInputMsg(chunk)); err != nil {
			return written, err
		}
		written += len(chunk)
		p = p[len(chunk):]
	}
	return written, nil
}

func (c *StreamConn) ResizePixels(cols, rows, cellW, cellH int) error {
	return c.writeFrame(encodeResizeMsg(cols, rows, cellW, cellH))
}

func (c *StreamConn) ClearScreen() error {
	return c.writeFrame([]byte{OpClear})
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
