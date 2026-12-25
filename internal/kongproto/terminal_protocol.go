package kongproto

import (
	"encoding/binary"
	"encoding/json"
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
	OpInView byte = 8 // client -> server: [OpInView][0 or 1], whether anybody can see the terminal there
)

const MaxInputChunkBytes = 512 << 10

type SessionInfo struct {
	ID             string `json:"id"`
	ProjectID      string `json:"project_id,omitempty"`
	AgentSessionID string `json:"agent_session_id,omitempty"`
	// AgentSessionHost is the computer that keeps that chat, when it is not the
	// one with the terminal.
	AgentSessionHost string    `json:"agent_session_host,omitempty"`
	Title            string    `json:"title"`
	Cwd              string    `json:"cwd"`
	InitialCwd       string    `json:"initial_cwd"`
	Shell            string    `json:"shell"`
	Cols             int       `json:"cols"`
	Rows             int       `json:"rows"`
	Exited           bool      `json:"exited"`
	ExitCode         int       `json:"exit_code"`
	BellSeq          uint64    `json:"bell_seq,omitempty"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

type CreateParams struct {
	ID               string   `json:"id,omitempty"`
	ProjectID        string   `json:"project_id,omitempty"`
	AgentSessionID   string   `json:"agent_session_id,omitempty"`
	AgentSessionHost string   `json:"agent_session_host,omitempty"`
	Cwd              string   `json:"cwd,omitempty"`
	Command          []string `json:"command,omitempty"`
	Env              []string `json:"env,omitempty"`
	Cols             int      `json:"cols,omitempty"`
	Rows             int      `json:"rows,omitempty"`
	Scrollback       int      `json:"scrollback,omitempty"`
	Cursor           string   `json:"cursor,omitempty"` // "block"|"bar"|"underline"
	NoBlink          bool     `json:"no_blink,omitempty"`
}

// BindSessionParams binds an existing PTY terminal to an owning Agent Session.
type BindSessionParams struct {
	TerminalID       string `json:"terminal_id"`
	AgentSessionID   string `json:"agent_session_id"`
	AgentSessionHost string `json:"agent_session_host,omitempty"`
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

func EncodeFrameMsg(cols, rows int, vt []byte) []byte {
	buf := make([]byte, 5+len(vt))
	buf[0] = OpFrame
	binary.BigEndian.PutUint16(buf[1:3], clampProtoUint16(max(cols, 1)))
	binary.BigEndian.PutUint16(buf[3:5], clampProtoUint16(max(rows, 1)))
	copy(buf[5:], vt)
	return buf
}

func EncodeMetaMsg(info SessionInfo) []byte {
	raw, _ := json.Marshal(info)
	buf := make([]byte, 1+len(raw))
	buf[0] = OpMeta
	copy(buf[1:], raw)
	return buf
}

func EncodeInputMsg(p []byte) []byte {
	buf := make([]byte, 1+len(p))
	buf[0] = OpInput
	copy(buf[1:], p)
	return buf
}

func EncodeInViewMsg(inView bool) []byte {
	if inView {
		return []byte{OpInView, 1}
	}
	return []byte{OpInView, 0}
}

func EncodeResizeMsg(cols, rows, cellW, cellH int) []byte {
	var buf [9]byte
	buf[0] = OpResize
	binary.BigEndian.PutUint16(buf[1:3], clampProtoUint16(max(cols, 1)))
	binary.BigEndian.PutUint16(buf[3:5], clampProtoUint16(max(rows, 1)))
	binary.BigEndian.PutUint16(buf[5:7], clampProtoUint16(cellW))
	binary.BigEndian.PutUint16(buf[7:9], clampProtoUint16(cellH))
	return buf[:]
}

type WireColor struct {
	R uint8 `json:"r"`
	G uint8 `json:"g"`
	B uint8 `json:"b"`
	A uint8 `json:"a"`
}

type WireTheme struct {
	Foreground         WireColor     `json:"foreground"`
	Background         WireColor     `json:"background"`
	Cursor             WireColor     `json:"cursor"`
	CursorText         WireColor     `json:"cursor_text"`
	Selection          WireColor     `json:"selection"`
	SelectionText      WireColor     `json:"selection_text"`
	Search             WireColor     `json:"search"`
	SearchText         WireColor     `json:"search_text"`
	SearchSelected     WireColor     `json:"search_selected"`
	SearchSelectedText WireColor     `json:"search_selected_text"`
	Palette            [16]WireColor `json:"palette"`
}

func EncodeWireThemeMsg(w WireTheme) ([]byte, error) {
	raw, err := json.Marshal(w)
	if err != nil {
		return nil, err
	}
	msg := make([]byte, 1+len(raw))
	msg[0] = OpTheme
	copy(msg[1:], raw)
	return msg, nil
}
