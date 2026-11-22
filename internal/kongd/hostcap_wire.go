package kongd

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
)

// Media frame envelope limits (spec §12.2).
const (
	HostCapStreamVersion      = 1
	HostCapStreamTypeVideo    = 1
	HostCapStreamTypeAudio    = 2
	HostCapStreamTypeControl  = 3
	HostCapStreamCodecJPEG    = 1
	HostCapStreamCodecH264    = 2
	HostCapStreamCodecHEVC    = 3
	HostCapStreamCodecAAC     = 4
	HostCapStreamFlagKeyframe = 1 << 0
	HostCapStreamFlagConfig   = 1 << 1

	HostCapStreamMaxChunkBytes  = 64 << 10
	HostCapStreamMaxHeaderBytes = 8 << 10
	HostCapStreamMaxFrameBytes  = 4 << 20
)

// ErrHostCapFrameTooLarge reports a frame or header over the protocol limit.
var ErrHostCapFrameTooLarge = errors.New("hostcap: media frame exceeds the protocol limit")

// HostCapStreamConfigMessage is the text message sent before the first video
// frame of a connection. AVCC holds base64-encoded AVCDecoderConfigurationRecord
// (H.264) or HEVCDecoderConfigurationRecord (HEVC) on the wire.
type HostCapStreamConfigMessage struct {
	Type        string `json:"type"`
	SessionID   string `json:"session_id"`
	Codec       string `json:"codec"`
	Width       int    `json:"width"`
	Height      int    `json:"height"`
	FPS         int    `json:"fps"`
	AVCC        string `json:"avcc,omitempty"`
	Preset      string `json:"preset,omitempty"`
	Transport   string `json:"transport,omitempty"` // "" / "ws_frames" | "iroh_rtp"
	SessionTag  uint32 `json:"session_tag,omitempty"`
	SSRC        uint32 `json:"ssrc,omitempty"`
	PayloadType uint8  `json:"payload_type,omitempty"`
	MaxDatagram int    `json:"max_datagram,omitempty"`
}

// NewHostCapStreamConfig builds the stream.config message for a session.
func NewHostCapStreamConfig(sessionID string, codec HostCapCodec, width, height, fps int, avcc []byte, preset string) HostCapStreamConfigMessage {
	msg := HostCapStreamConfigMessage{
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

// EncodeHostCapFrame serializes one media envelope chunk.
func EncodeHostCapFrame(codec HostCapCodec, keyframe bool, header HostCapFrameHeader, payload []byte) ([]byte, error) {
	if len(payload) > HostCapStreamMaxChunkBytes {
		return nil, fmt.Errorf("%w: chunk %d bytes", ErrHostCapFrameTooLarge, len(payload))
	}
	rawHeader, err := json.Marshal(header)
	if err != nil {
		return nil, err
	}
	if len(rawHeader) > HostCapStreamMaxHeaderBytes {
		return nil, fmt.Errorf("%w: header %d bytes", ErrHostCapFrameTooLarge, len(rawHeader))
	}
	mediaType := byte(HostCapStreamTypeVideo)
	codecByte := byte(HostCapStreamCodecJPEG)
	switch codec {
	case HostCapCodecH264:
		codecByte = HostCapStreamCodecH264
	case HostCapCodecHEVC:
		codecByte = HostCapStreamCodecHEVC
	case HostCapCodecAAC:
		mediaType = HostCapStreamTypeAudio
		codecByte = HostCapStreamCodecAAC
	}
	flags := byte(0)
	if keyframe {
		flags |= HostCapStreamFlagKeyframe
	}
	out := make([]byte, 6+len(rawHeader)+len(payload))
	out[0] = HostCapStreamVersion
	out[1] = mediaType
	out[2] = codecByte
	out[3] = flags
	binary.BigEndian.PutUint16(out[4:6], uint16(len(rawHeader)))
	copy(out[6:], rawHeader)
	copy(out[6+len(rawHeader):], payload)
	return out, nil
}

// DecodeHostCapFrame parses one media envelope chunk.
func DecodeHostCapFrame(raw []byte) (HostCapFrameHeader, HostCapCodec, bool, []byte, error) {
	var header HostCapFrameHeader
	if len(raw) < 6 {
		return header, "", false, nil, errors.New("hostcap: media frame is too short")
	}
	if raw[0] != HostCapStreamVersion {
		return header, "", false, nil, fmt.Errorf("hostcap: unsupported media version %d", raw[0])
	}
	if raw[1] != HostCapStreamTypeVideo && raw[1] != HostCapStreamTypeAudio {
		return header, "", false, nil, fmt.Errorf("hostcap: unsupported media type %d", raw[1])
	}
	var codec HostCapCodec
	switch raw[2] {
	case HostCapStreamCodecJPEG:
		codec = HostCapCodecJPEG
	case HostCapStreamCodecH264:
		codec = HostCapCodecH264
	case HostCapStreamCodecHEVC:
		codec = HostCapCodecHEVC
	case HostCapStreamCodecAAC:
		codec = HostCapCodecAAC
	default:
		return header, "", false, nil, fmt.Errorf("hostcap: unsupported codec %d", raw[2])
	}
	keyframe := raw[3]&HostCapStreamFlagKeyframe != 0
	headerLen := int(binary.BigEndian.Uint16(raw[4:6]))
	if headerLen > HostCapStreamMaxHeaderBytes || len(raw) < 6+headerLen {
		return header, "", false, nil, errors.New("hostcap: media header is invalid")
	}
	if err := json.Unmarshal(raw[6:6+headerLen], &header); err != nil {
		return header, "", false, nil, fmt.Errorf("hostcap: media header is invalid: %w", err)
	}
	payload := raw[6+headerLen:]
	if len(payload) > HostCapStreamMaxChunkBytes {
		return header, "", false, nil, ErrHostCapFrameTooLarge
	}
	return header, codec, keyframe, payload, nil
}

// SplitHostCapFrame chunks one encoded frame into protocol-sized envelopes.
func SplitHostCapFrame(sessionID string, frameID uint64, codec HostCapCodec, keyframe bool, width, height int, ptsMicros int64, data []byte) ([][]byte, error) {
	if len(data) > HostCapStreamMaxFrameBytes {
		return nil, fmt.Errorf("%w: frame %d bytes", ErrHostCapFrameTooLarge, len(data))
	}
	chunkCount := (len(data) + HostCapStreamMaxChunkBytes - 1) / HostCapStreamMaxChunkBytes
	if chunkCount == 0 {
		chunkCount = 1
	}
	out := make([][]byte, 0, chunkCount)
	for i := 0; i < chunkCount; i++ {
		start := i * HostCapStreamMaxChunkBytes
		end := start + HostCapStreamMaxChunkBytes
		if end > len(data) {
			end = len(data)
		}
		header := HostCapFrameHeader{
			SessionID:  sessionID,
			FrameID:    frameID,
			ChunkIndex: i,
			ChunkCount: chunkCount,
			PTSMicros:  ptsMicros,
			Width:      width,
			Height:     height,
		}
		chunk, err := EncodeHostCapFrame(codec, keyframe, header, data[start:end])
		if err != nil {
			return nil, err
		}
		out = append(out, chunk)
	}
	return out, nil
}

// HostCapFrameReassembler rebuilds whole frames from chunked envelopes.
type HostCapFrameReassembler struct {
	sessionID string

	frameID    uint64
	chunkCount int
	codec      HostCapCodec
	keyframe   bool
	width      int
	height     int
	ptsMicros  int64
	chunks     [][]byte
	have       int
	total      int
	open       bool
}

// NewHostCapFrameReassembler bounds one viewer connection.
func NewHostCapFrameReassembler(sessionID string) *HostCapFrameReassembler {
	return &HostCapFrameReassembler{sessionID: sessionID}
}

// Reset drops any partially assembled frame.
func (r *HostCapFrameReassembler) Reset() {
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
func (r *HostCapFrameReassembler) Push(raw []byte) (HostCapFrame, bool, error) {
	header, codec, keyframe, payload, err := DecodeHostCapFrame(raw)
	if err != nil {
		return HostCapFrame{}, false, err
	}
	if r.sessionID != "" && header.SessionID != r.sessionID {
		return HostCapFrame{}, false, fmt.Errorf("hostcap: frame belongs to session %q", header.SessionID)
	}
	if header.ChunkCount <= 0 || header.ChunkIndex < 0 || header.ChunkIndex >= header.ChunkCount {
		return HostCapFrame{}, false, errors.New("hostcap: frame chunk indexes are invalid")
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
		return HostCapFrame{}, false, errors.New("hostcap: frame chunk count changed mid-frame")
	}
	if r.chunks[header.ChunkIndex] == nil {
		r.chunks[header.ChunkIndex] = payload
		r.have++
		r.total += len(payload)
		if r.total > HostCapStreamMaxFrameBytes {
			r.Reset()
			return HostCapFrame{}, false, ErrHostCapFrameTooLarge
		}
	}
	if r.have < r.chunkCount {
		return HostCapFrame{}, false, nil
	}
	data := make([]byte, 0, r.total)
	for _, chunk := range r.chunks {
		if chunk == nil {
			r.Reset()
			return HostCapFrame{}, false, errors.New("hostcap: frame is missing a chunk")
		}
		data = append(data, chunk...)
	}
	frame := HostCapFrame{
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
