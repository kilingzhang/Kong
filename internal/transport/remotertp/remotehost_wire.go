package remotertp

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/kongproto"
	"strconv"
)

// Media frame envelope limits (spec §12.2).
const (
	RemoteHostStreamVersion      = 1
	RemoteHostStreamTypeVideo    = 1
	RemoteHostStreamTypeAudio    = 2
	RemoteHostStreamTypeControl  = 3
	RemoteHostStreamCodecJPEG    = 1
	RemoteHostStreamCodecH264    = 2
	RemoteHostStreamCodecHEVC    = 3
	RemoteHostStreamCodecAAC     = 4
	RemoteHostStreamFlagKeyframe = 1 << 0
	RemoteHostStreamFlagConfig   = 1 << 1

	RemoteHostStreamMaxChunkBytes  = 64 << 10
	RemoteHostStreamSendChunkBytes = 60 << 10
	RemoteHostStreamMaxHeaderBytes = 8 << 10
	RemoteHostStreamMaxFrameBytes  = 4 << 20
)

// ErrRemoteHostFrameTooLarge reports a frame or header over the protocol limit.
var ErrRemoteHostFrameTooLarge = errors.New("remotehost: media frame exceeds the protocol limit")

// RemoteHostStreamConfigMessage is the text message sent before the first video
// frame of a connection. AVCC holds base64-encoded AVCDecoderConfigurationRecord
// (H.264) or HEVCDecoderConfigurationRecord (HEVC) on the wire.
type RemoteHostStreamConfigMessage struct {
	Type        string `json:"type"`
	SessionID   string `json:"session_id"`
	DisplayID   uint32 `json:"display_id,omitempty"` // the display that is shown, unless it is a window
	Codec       string `json:"codec"`
	Width       int    `json:"width"`
	Height      int    `json:"height"`
	FPS         int    `json:"fps"`
	AVCC        string `json:"avcc,omitempty"`
	Preset      string `json:"preset,omitempty"`
	Transport   string `json:"transport,omitempty"` // "" / "ws_frames" | "iroh_rtp"
	SessionTag  uint32 `json:"session_tag,omitempty"`
	SSRC        uint32 `json:"ssrc,omitempty"`
	MaxDatagram int    `json:"max_datagram,omitempty"`
}

// NewRemoteHostStreamConfig builds the stream.config message for a session.
func NewRemoteHostStreamConfig(sessionID string, codec kongproto.RemoteHostCodec, width, height, fps int, avcc []byte, preset string) RemoteHostStreamConfigMessage {
	msg := RemoteHostStreamConfigMessage{
		Type:      "stream.config",
		SessionID: sessionID,
		Codec:     string(codec),
		Width:     width,
		Height:    height,
		FPS:       fps,
		Preset:    preset,
	}
	if len(avcc) > 0 {
		msg.AVCC = base64.StdEncoding.EncodeToString(avcc)
	}
	return msg
}

// appendRemoteHostFrameHeaderJSON serializes RemoteHostFrameHeader directly
// without reflection (exact wire parity with encoding/json).
func appendRemoteHostFrameHeaderJSON(dst []byte, h kongproto.RemoteHostFrameHeader) ([]byte, error) {
	if h.Scale != 0 {
		raw, err := json.Marshal(h)
		if err != nil {
			return nil, err
		}
		return append(dst, raw...), nil
	}
	// Fall back to encoding/json only if session_id contains characters needing JSON escaping.
	for i := 0; i < len(h.SessionID); i++ {
		c := h.SessionID[i]
		if c < 0x20 || c == '"' || c == '\\' || c >= 0x7f {
			raw, err := json.Marshal(h)
			if err != nil {
				return nil, err
			}
			return append(dst, raw...), nil
		}
	}
	dst = append(dst, `{"session_id":"`...)
	dst = append(dst, h.SessionID...)
	dst = append(dst, `","frame_id":`...)
	dst = strconv.AppendUint(dst, h.FrameID, 10)
	dst = append(dst, `,"chunk_index":`...)
	dst = strconv.AppendInt(dst, int64(h.ChunkIndex), 10)
	dst = append(dst, `,"chunk_count":`...)
	dst = strconv.AppendInt(dst, int64(h.ChunkCount), 10)
	dst = append(dst, `,"pts_us":`...)
	dst = strconv.AppendInt(dst, h.PTSMicros, 10)
	dst = append(dst, `,"width":`...)
	dst = strconv.AppendInt(dst, int64(h.Width), 10)
	dst = append(dst, `,"height":`...)
	dst = strconv.AppendInt(dst, int64(h.Height), 10)
	dst = append(dst, '}')
	return dst, nil
}

// EncodeRemoteHostFrame serializes one media envelope chunk.
func EncodeRemoteHostFrame(codec kongproto.RemoteHostCodec, keyframe bool, header kongproto.RemoteHostFrameHeader, payload []byte) ([]byte, error) {
	if len(payload) > RemoteHostStreamMaxChunkBytes {
		return nil, fmt.Errorf("%w: chunk %d bytes", ErrRemoteHostFrameTooLarge, len(payload))
	}
	var hdrStack [256]byte
	rawHeader, err := appendRemoteHostFrameHeaderJSON(hdrStack[:0], header)
	if err != nil {
		return nil, err
	}
	if len(rawHeader) > RemoteHostStreamMaxHeaderBytes {
		return nil, fmt.Errorf("%w: header %d bytes", ErrRemoteHostFrameTooLarge, len(rawHeader))
	}
	mediaType := byte(RemoteHostStreamTypeVideo)
	codecByte := byte(RemoteHostStreamCodecJPEG)
	switch codec {
	case kongproto.RemoteHostCodecH264:
		codecByte = RemoteHostStreamCodecH264
	case kongproto.RemoteHostCodecHEVC:
		codecByte = RemoteHostStreamCodecHEVC
	case kongproto.RemoteHostCodecAAC:
		mediaType = RemoteHostStreamTypeAudio
		codecByte = RemoteHostStreamCodecAAC
	}
	flags := byte(0)
	if keyframe {
		flags |= RemoteHostStreamFlagKeyframe
	}
	out := make([]byte, 6+len(rawHeader)+len(payload))
	out[0] = RemoteHostStreamVersion
	out[1] = mediaType
	out[2] = codecByte
	out[3] = flags
	binary.BigEndian.PutUint16(out[4:6], uint16(len(rawHeader)))
	copy(out[6:], rawHeader)
	copy(out[6+len(rawHeader):], payload)
	return out, nil
}

// DecodeRemoteHostFrame parses one media envelope chunk.
func DecodeRemoteHostFrame(raw []byte) (kongproto.RemoteHostFrameHeader, kongproto.RemoteHostCodec, bool, []byte, error) {
	var header kongproto.RemoteHostFrameHeader
	if len(raw) < 6 {
		return header, "", false, nil, errors.New("remotehost: media frame is too short")
	}
	if raw[0] != RemoteHostStreamVersion {
		return header, "", false, nil, fmt.Errorf("remotehost: unsupported media version %d", raw[0])
	}
	if raw[1] != RemoteHostStreamTypeVideo && raw[1] != RemoteHostStreamTypeAudio {
		return header, "", false, nil, fmt.Errorf("remotehost: unsupported media type %d", raw[1])
	}
	var codec kongproto.RemoteHostCodec
	switch raw[2] {
	case RemoteHostStreamCodecJPEG:
		codec = kongproto.RemoteHostCodecJPEG
	case RemoteHostStreamCodecH264:
		codec = kongproto.RemoteHostCodecH264
	case RemoteHostStreamCodecHEVC:
		codec = kongproto.RemoteHostCodecHEVC
	case RemoteHostStreamCodecAAC:
		codec = kongproto.RemoteHostCodecAAC
	default:
		return header, "", false, nil, fmt.Errorf("remotehost: unsupported codec %d", raw[2])
	}
	keyframe := raw[3]&RemoteHostStreamFlagKeyframe != 0
	headerLen := int(binary.BigEndian.Uint16(raw[4:6]))
	if headerLen > RemoteHostStreamMaxHeaderBytes || len(raw) < 6+headerLen {
		return header, "", false, nil, errors.New("remotehost: media header is invalid")
	}
	if err := json.Unmarshal(raw[6:6+headerLen], &header); err != nil {
		return header, "", false, nil, fmt.Errorf("remotehost: media header is invalid: %w", err)
	}
	payload := raw[6+headerLen:]
	if len(payload) > RemoteHostStreamMaxChunkBytes {
		return header, "", false, nil, ErrRemoteHostFrameTooLarge
	}
	return header, codec, keyframe, payload, nil
}

// RemoteHostFrameSpec describes the header metadata for SplitRemoteHostFrame.
type RemoteHostFrameSpec struct {
	SessionID string
	FrameID   uint64
	Codec     kongproto.RemoteHostCodec
	Keyframe  bool
	Width     int
	Height    int
	PTSMicros int64
}

// SplitRemoteHostFrame chunks one encoded frame into protocol-sized envelopes.
func SplitRemoteHostFrame(spec RemoteHostFrameSpec, data []byte) ([][]byte, error) {
	if len(data) > RemoteHostStreamMaxFrameBytes {
		return nil, fmt.Errorf("%w: frame %d bytes", ErrRemoteHostFrameTooLarge, len(data))
	}
	chunkSize := RemoteHostStreamSendChunkBytes
	chunkCount := (len(data) + chunkSize - 1) / chunkSize
	if chunkCount == 0 {
		chunkCount = 1
	}
	out := make([][]byte, 0, chunkCount)
	for i := 0; i < chunkCount; i++ {
		start := i * chunkSize
		end := start + chunkSize
		if end > len(data) {
			end = len(data)
		}
		header := kongproto.RemoteHostFrameHeader{
			SessionID:  spec.SessionID,
			FrameID:    spec.FrameID,
			ChunkIndex: i,
			ChunkCount: chunkCount,
			PTSMicros:  spec.PTSMicros,
			Width:      spec.Width,
			Height:     spec.Height,
		}
		chunk, err := EncodeRemoteHostFrame(spec.Codec, spec.Keyframe, header, data[start:end])
		if err != nil {
			return nil, err
		}
		out = append(out, chunk)
	}
	return out, nil
}

// RemoteHostFrameReassembler rebuilds whole frames from chunked envelopes.
type RemoteHostFrameReassembler struct {
	sessionID string

	frameID    uint64
	chunkCount int
	codec      kongproto.RemoteHostCodec
	keyframe   bool
	width      int
	height     int
	ptsMicros  int64
	chunks     [][]byte
	have       int
	total      int
	open       bool
}

// NewRemoteHostFrameReassembler bounds one viewer connection.
func NewRemoteHostFrameReassembler(sessionID string) *RemoteHostFrameReassembler {
	return &RemoteHostFrameReassembler{sessionID: sessionID}
}

// Reset drops any partially assembled frame.
func (r *RemoteHostFrameReassembler) Reset() {
	r.frameID = 0
	r.chunkCount = 0
	r.codec = ""
	r.keyframe = false
	r.width = 0
	r.height = 0
	r.ptsMicros = 0
	r.chunks = nil
	r.have = 0
	r.total = 0
	r.open = false
}

// Push consumes one envelope. It returns a complete frame when the last chunk
// of a frame arrives, and a decode error when the connection must restart with
// a fresh stream.config.
func (r *RemoteHostFrameReassembler) Push(raw []byte) (kongproto.RemoteHostFrame, bool, error) {
	header, codec, keyframe, payload, err := DecodeRemoteHostFrame(raw)
	if err != nil {
		return kongproto.RemoteHostFrame{}, false, err
	}
	if r.sessionID != "" && header.SessionID != r.sessionID {
		return kongproto.RemoteHostFrame{}, false, fmt.Errorf("remotehost: frame belongs to session %q", header.SessionID)
	}
	if header.ChunkCount <= 0 || header.ChunkIndex < 0 || header.ChunkIndex >= header.ChunkCount {
		return kongproto.RemoteHostFrame{}, false, errors.New("remotehost: frame chunk indexes are invalid")
	}
	if !r.open || r.frameID != header.FrameID {
		r.Reset()
		r.open = true
		r.frameID = header.FrameID
		r.chunkCount = header.ChunkCount
		r.codec = codec
		r.keyframe = keyframe
		r.width = header.Width
		r.height = header.Height
		r.ptsMicros = header.PTSMicros
		r.chunks = make([][]byte, header.ChunkCount)
	}
	if header.ChunkCount != r.chunkCount {
		r.Reset()
		return kongproto.RemoteHostFrame{}, false, errors.New("remotehost: frame chunk count changed mid-frame")
	}
	if r.chunks[header.ChunkIndex] == nil {
		r.chunks[header.ChunkIndex] = payload
		r.have++
		r.total += len(payload)
		if r.total > RemoteHostStreamMaxFrameBytes {
			r.Reset()
			return kongproto.RemoteHostFrame{}, false, ErrRemoteHostFrameTooLarge
		}
	}
	if r.have < r.chunkCount {
		return kongproto.RemoteHostFrame{}, false, nil
	}
	data := make([]byte, 0, r.total)
	for _, chunk := range r.chunks {
		if chunk == nil {
			r.Reset()
			return kongproto.RemoteHostFrame{}, false, errors.New("remotehost: frame is missing a chunk")
		}
		data = append(data, chunk...)
	}
	frame := kongproto.RemoteHostFrame{
		Data:      data,
		Codec:     r.codec,
		Keyframe:  r.keyframe,
		Width:     r.width,
		Height:    r.height,
		PTSMicros: r.ptsMicros,
	}
	r.Reset()
	return frame, true, nil
}
