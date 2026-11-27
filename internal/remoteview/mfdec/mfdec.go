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

// Decoder decodes Annex-B H.264/HEVC access units into NV12 frames.
//
//mygo:native
type Decoder interface {
	SupportsCodec(codec string) bool
	Configure(codec string, width, height int) error
	Decode(annexB []byte, keyframe bool, ptsMicros int64, outBuf *native.Buffer) (FrameInfo, error)
	Reset() error
	Close() error
}
