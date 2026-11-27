package kongproto

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
)

type APIError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Status  int    `json:"status"`
}

func (e *APIError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("%s (%d): %s", e.Code, e.Status, e.Message)
}

func NewAPIError(code string, status int, msg string) *APIError {
	return &APIError{Code: code, Message: msg, Status: status}
}

// Principal describes how the server authenticated a caller on a transport.
type Principal struct {
	Kind           string `json:"kind"` // "peer", "local", "external", "anonymous", "internal"
	Admission      string `json:"admission,omitempty"`
	Transport      string `json:"transport"`      // "unix", "lan", "tsnet", "tailnet", "tailnet-serve", "p2p", "relay", "tcp", "internal"
	Path           string `json:"path,omitempty"` // "unix", "lan", "tailscale", "tailnet", "tailnet-serve", "p2p", "relay", "tcp", "internal"
	Display        string `json:"display"`
	RemoteAddr     string `json:"remote_addr,omitempty"`
	UID            *int   `json:"uid,omitempty"`
	GID            *int   `json:"gid,omitempty"`
	PID            *int   `json:"pid,omitempty"`
	TailnetLogin   string `json:"tailnet_login,omitempty"`
	TailnetUserID  int64  `json:"tailnet_user_id,omitempty"`
	TailnetNode    string `json:"tailnet_node,omitempty"`
	PairedClientID string `json:"paired_client_id,omitempty"`
}

// ListenerInfo describes an active server endpoint and its admission rule.
type ListenerInfo struct {
	Endpoint  string   `json:"endpoint"`
	Addresses []string `json:"addresses,omitempty"`
	Transport string   `json:"transport"`
	Admission string   `json:"admission,omitempty"`
	Primary   bool     `json:"primary,omitempty"`
}

// --- Control Connection Wire Protocol (`kong.control.v1`) ---

type ClientSelfInfo struct {
	RemoteControl bool     `json:"remote_control,omitempty"`
	Kind          string   `json:"kind,omitempty"`     // "app", "cli", "agent", "other"
	Platform      string   `json:"platform,omitempty"` // "macos", "linux", "windows", "web", "ios"
	Name          string   `json:"name,omitempty"`
	Version       string   `json:"version,omitempty"`
	Label         string   `json:"label,omitempty"`
	Actions       []string `json:"actions,omitempty"`
}

type HelloMessage struct {
	Type           string          `json:"type"` // "hello"
	Protocol       string          `json:"protocol"`
	APIRevision    *int            `json:"api_revision,omitempty"`
	APIMinRevision *int            `json:"api_min_revision,omitempty"`
	ReconnectToken string          `json:"reconnect_token,omitempty"`
	Features       []string        `json:"features,omitempty"`
	ClientInfo     *ClientSelfInfo `json:"client_info,omitempty"`
}

type ConnectionLimits struct {
	MaxMessageBytes int `json:"max_message_bytes"`
}

type WelcomeClient struct {
	ID             string `json:"id"`
	ReconnectToken string `json:"reconnect_token"`
	Resumed        bool   `json:"resumed"`
}

type WelcomeMessage struct {
	Type              string           `json:"type"` // "welcome"
	Protocol          string           `json:"protocol"`
	Limits            ConnectionLimits `json:"limits"`
	Client            *WelcomeClient   `json:"client,omitempty"`
	Features          []string         `json:"features,omitempty"`
	APIRevision       int              `json:"api_revision"`
	APIServerRevision int              `json:"api_server_revision"`
	APIMinRevision    int              `json:"api_min_revision"`
}

type RequestMessage struct {
	Type      string          `json:"type"` // "request"
	ID        string          `json:"id"`
	Method    string          `json:"method"`
	NodeID    string          `json:"node_id,omitempty"`
	Forwarded bool            `json:"forwarded,omitempty"`
	OmitIndex bool            `json:"omit_index,omitempty"`
	Payload   json.RawMessage `json:"payload,omitempty"`
}

type ResponseMessage struct {
	Type    string          `json:"type"` // "response"
	ID      string          `json:"id"`
	Seq     uint64          `json:"seq"`
	Payload json.RawMessage `json:"payload,omitempty"`
	Error   *APIError       `json:"error,omitempty"`
}

type ControlEvent struct {
	Type    string          `json:"type"`
	NodeID  string          `json:"node_id,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

type EventMessage struct {
	Type    string       `json:"type"` // "event"
	Seq     uint64       `json:"seq"`
	Payload ControlEvent `json:"payload"`
}

// ChunkMessage carries one base64-encoded slice of a control JSON message
// whose serialized length exceeded MaxMessageBytes.
type ChunkMessage struct {
	Type  string `json:"type"` // "chunk"
	ID    string `json:"id"`
	Index int    `json:"index"`
	Total int    `json:"total"`
	Data  string `json:"data"`
}

var ErrChunkedMessageTooLarge = errors.New("chunked message exceeds MaxChunkedMessageBytes")

// EncodeChunkedFrames splits an oversized serialized JSON control message into
// ChunkMessage envelopes whose encoded sizes each stay well below MaxMessageBytes.
func EncodeChunkedFrames(id string, encoded []byte) ([][]byte, error) {
	if len(encoded) == 0 {
		return nil, errors.New("empty chunked payload")
	}
	if len(encoded) > MaxChunkedMessageBytes {
		return nil, ErrChunkedMessageTooLarge
	}
	total := (len(encoded) + ChunkRawSliceBytes - 1) / ChunkRawSliceBytes
	if total < 2 {
		total = 2
	}
	sliceLen := (len(encoded) + total - 1) / total
	if sliceLen > ChunkRawSliceBytes {
		sliceLen = ChunkRawSliceBytes
		total = (len(encoded) + sliceLen - 1) / sliceLen
	}
	frames := make([][]byte, 0, total)
	for i := 0; i < total; i++ {
		start := i * sliceLen
		end := min(start+sliceLen, len(encoded))
		chunk := ChunkMessage{
			Type:  "chunk",
			ID:    id,
			Index: i,
			Total: total,
			Data:  base64.StdEncoding.EncodeToString(encoded[start:end]),
		}
		raw, err := json.Marshal(chunk)
		if err != nil {
			return nil, err
		}
		if len(raw) > MaxMessageBytes {
			return nil, fmt.Errorf("encoded chunk %d/%d (%d bytes) exceeds MaxMessageBytes", i, total, len(raw))
		}
		frames = append(frames, raw)
	}
	return frames, nil
}

type chunkAssembly struct {
	total     int
	received  int
	totalSize int
	parts     [][]byte
}

// ChunkReassembler reassembles inbound ChunkMessage frames on a single control
// connection read loop.
type ChunkReassembler struct {
	inflight   map[string]*chunkAssembly
	totalBytes int
}

func (r *ChunkReassembler) Add(msg ChunkMessage) ([]byte, bool, error) {
	if msg.ID == "" || msg.Total < 2 || msg.Index < 0 || msg.Index >= msg.Total {
		return nil, false, errors.New("invalid chunk metadata")
	}
	maxChunks := (MaxChunkedMessageBytes+ChunkRawSliceBytes-1)/ChunkRawSliceBytes + 2
	if msg.Total > maxChunks {
		return nil, false, ErrChunkedMessageTooLarge
	}
	decoded, err := base64.StdEncoding.DecodeString(msg.Data)
	if err != nil {
		return nil, false, fmt.Errorf("invalid chunk base64: %w", err)
	}
	if r.inflight == nil {
		r.inflight = make(map[string]*chunkAssembly)
	}
	asm, exists := r.inflight[msg.ID]
	if !exists {
		if len(r.inflight) >= MaxConcurrentChunkAssemblies {
			return nil, false, errors.New("too many concurrent chunked messages")
		}
		asm = &chunkAssembly{
			total: msg.Total,
			parts: make([][]byte, msg.Total),
		}
		r.inflight[msg.ID] = asm
	} else if asm.total != msg.Total {
		r.drop(msg.ID)
		return nil, false, errors.New("mismatched chunk total")
	}

	if asm.parts[msg.Index] != nil {
		r.drop(msg.ID)
		return nil, false, errors.New("duplicate chunk index")
	}
	if asm.totalSize+len(decoded) > MaxChunkedMessageBytes || r.totalBytes+len(decoded) > MaxChunkedMessageBytes*2 {
		r.drop(msg.ID)
		return nil, false, ErrChunkedMessageTooLarge
	}
	asm.parts[msg.Index] = decoded
	asm.received++
	asm.totalSize += len(decoded)
	r.totalBytes += len(decoded)

	if asm.received < asm.total {
		return nil, false, nil
	}

	out := make([]byte, 0, asm.totalSize)
	for _, p := range asm.parts {
		out = append(out, p...)
	}
	r.drop(msg.ID)
	return out, true, nil
}

func (r *ChunkReassembler) drop(id string) {
	if r.inflight == nil {
		return
	}
	if asm, ok := r.inflight[id]; ok {
		r.totalBytes -= asm.totalSize
		if r.totalBytes < 0 {
			r.totalBytes = 0
		}
		delete(r.inflight, id)
	}
}
