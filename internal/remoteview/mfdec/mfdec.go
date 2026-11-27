// Package mfdec wraps Windows Media Foundation hardware-accelerated and software
// H.264/HEVC video decoding for Kong's remote desktop client.
package mfdec

import "github.com/egoist/mygo/native"

var (
	ErrInvalidConfig    = native.NewError("invalid_config")
	ErrKeyframeRequired = native.NewError("keyframe_required")
	ErrNeedMoreInput    = native.NewError("need_more_input")
	ErrBufferTooSmall   = native.NewError("buffer_too_small")
)

// FrameInfo describes an NV12 frame written into the caller-supplied native.Buffer.
type FrameInfo struct {
	Width     int
	Height    int
	Stride    int
	UVOffset  int
	TotalSize int
	FullRange bool
	Matrix    int // 0=BT601, 1=BT709, 2=BT2020
}

// PosterFrame describes an RGBA still frame decoded from a video path or URL.
type PosterFrame struct {
	Width  int
	Height int
	RGBA   []byte
}

// Decoder decodes Annex-B H.264/HEVC access units into NV12 frames and video posters.
//
//mygo:native
type Decoder interface {
	SupportsCodec(codec string) bool
	Configure(codec string, width, height int) error
	Decode(annexB []byte, keyframe bool, ptsMicros int64, outBuf *native.Buffer) (FrameInfo, error)
	ExtractPoster(source string, maxWidth, maxHeight int) (PosterFrame, error)
	Reset() error
	Close() error
}
